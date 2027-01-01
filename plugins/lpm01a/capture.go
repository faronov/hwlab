package lpm01a

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/lpm01a/protocol"
)

const (
	streamID = "current"
	// boundWindow is how long arrival times narrow down the start of the
	// acquisition; later the unknown drift of the clocks would count.
	boundWindow = 2 * time.Second
	maxMessages = 10
)

// StartCapture implements pluginsdk.Plugin.
func (p *Plugin) StartCapture(ctx context.Context, req pluginsdk.CaptureRequest, sink *pluginsdk.Sink) (pluginsdk.Capture, *pluginsdk.CaptureStart, error) {
	u := p.unit(req.DeviceID)
	if err := u.acquire(ctx); err != nil {
		return nil, nil, err
	}
	defer u.release()
	if !u.open {
		return nil, nil, fmt.Errorf("device %q is not open", req.DeviceID)
	}
	if u.cap != nil {
		return nil, nil, errors.New("a capture already runs on this board")
	}
	cfg := map[string]any{}
	maps.Copy(cfg, u.cfg)
	maps.Copy(cfg, req.Config)
	o, err := parseOptions(cfg)
	if err != nil {
		return nil, nil, err
	}
	for retried := false; ; retried = true {
		l, err := p.session(ctx, u)
		if err != nil {
			return nil, nil, err
		}
		c := newCapture(p, u, l, o, req, sink)
		supply, err := c.start(ctx)
		if err == nil {
			u.cap = c
			go c.run(ctx)
			return c, &pluginsdk.CaptureStart{Streams: []*pluginv1.StreamInfo{{StreamId: streamID, Kind: "power", Attributes: c.attributes(supply)}}}, nil
		}
		if u.out == outUncertain {
			return nil, nil, p.rollback(u, err)
		}
		// The board may have been replugged since it was opened: connect once
		// more, but never after a command that powers the target.
		if retried || l.dead == nil || ctx.Err() != nil {
			return nil, nil, err
		}
	}
}

// capture is one acquisition. After start it owns the link until finish.
type capture struct {
	p      *Plugin
	u      *unit
	l      *link
	o      options
	sink   *pluginsdk.Sink
	clock  *pluginsdk.Clock
	period int64
	limit  int64 // samples; 0 = until stopped
	batch  int

	dec protocol.Decoder
	tb  protocol.Timebase

	// Sample i is stamped t0 + i*period. The board cannot have started before
	// the command was written, nor later than latest: a sample arrives after
	// it was taken.
	written, t0, latest int64
	bounded             bool

	cur   []int32 // not emitted yet; the first one is number first
	first int64
	flush bool // the stream has ended: emitting may block now

	kept, events uint64
	buffer       int // highest fill of the board's transmit buffer, percent
	power        []bool
	messages     []string
	dropped      int // messages beyond maxMessages
	warnings     []string

	err  error
	done chan struct{}
}

func newCapture(p *Plugin, u *unit, l *link, o options, req pluginsdk.CaptureRequest, sink *pluginsdk.Sink) *capture {
	c := &capture{p: p, u: u, l: l, o: o, sink: sink, clock: req.Clock, period: int64(time.Second) / int64(o.rateHz),
		batch: min(1000, max(1, o.rateHz/20)), tb: protocol.Timebase{Rate: o.rateHz}, done: make(chan struct{})}
	if req.Duration > 0 {
		c.limit = (int64(req.Duration) + c.period - 1) / c.period
	}
	c.dec = protocol.Decoder{Sample: c.sample, Meta: c.meta}
	return c
}

func (c *capture) attributes(supply string) map[string]string {
	return map[string]string{
		"sample_period_ns": fmt.Sprint(c.period), "mode": "dynamic", "port": c.l.name, "firmware": c.l.firmware,
		"supply_mv": supply, "dut_power": fmt.Sprint(c.o.power), "range": "100 nA to 50 mA",
		"voltage": "the setting, not a measurement: the board sends no voltage (UM2269 4.4: about +/-1 %)",
	}
}

func (c *capture) warn(format string, a ...any) {
	c.warnings = append(c.warnings, fmt.Sprintf(format, a...))
}

// start configures the board and starts the acquisition. Every setting is sent,
// since the board keeps those of an earlier user. When it fails with the supply
// possibly changed, u.out is outUncertain. It returns the supply voltage as text.
func (c *capture) start(ctx context.Context) (string, error) {
	u, l := c.u, c.l
	raw, err := u.prepare(ctx, l)
	if err != nil {
		return "", err
	}
	if u.out == outUnread && !c.o.power {
		return "", fmt.Errorf("cannot tell whether the output is on (answer %q to %q), and an acquisition could switch it on", raw, protocol.CmdGetPower)
	}
	st, err := l.query(ctx, protocol.CmdStatus, nil)
	if err != nil {
		return "", err
	}
	if !statusOK(st) {
		c.warn("before the capture the board reported %q; reading it has released that error", st)
	}
	for _, cmd := range []string{
		"trigsrc sw", "trigdelay 1-3", // the default: 1 ms from power-on to the first sample
		"acqmode dyn", "funcmode optim", "output current", "format bin_hexa",
		protocol.SetRate(c.o.rateHz), "acqtime inf",
	} {
		if _, err := l.command(ctx, cmd); err != nil {
			return "", err
		}
	}
	supply := ""
	if c.o.power {
		supply, err = fmt.Sprint(c.o.mv), c.armSupply(ctx)
	} else {
		supply, err = c.holdSupply(ctx)
	}
	if err != nil {
		return "", err
	}
	c.written = c.clock.Now()
	if _, err := l.command(ctx, protocol.CmdStart); err != nil {
		if !c.o.power && l.dead == nil {
			// The board may have started; a new connection stops it.
			l.dead = err
		}
		return "", err
	}
	if c.o.power {
		u.out = outOn
	}
	return supply, nil
}

// armSupply sets the voltage and lets the acquisition switch the target on.
// With "pwr auto" and "pwrend off" the board itself switches it off when an
// acquisition ends, also when that happens because nobody reads the data any
// more (5.2.3): a net below hwlab's own switch-off.
func (c *capture) armSupply(ctx context.Context) error {
	end := "pwrend off"
	if c.o.keep {
		end = "pwrend on"
	}
	if _, err := c.l.command(ctx, end); err != nil {
		return err
	}
	if err := c.l.applyVoltage(ctx, c.o.mv); err != nil {
		if c.u.out != outOff {
			c.u.out = outUncertain
		}
		return err
	}
	c.u.out = outUncertain
	_, err := c.l.command(ctx, "pwr auto status")
	return err
}

// holdSupply keeps the output as it is: by default a board switches it on when
// an acquisition starts.
func (c *capture) holdSupply(ctx context.Context) (string, error) {
	state := protocol.CmdPowerOff
	if c.u.out == outOn {
		state = protocol.CmdPowerOn
	}
	if _, err := c.l.command(ctx, state+" status"); err != nil {
		return "", err
	}
	if c.u.out == outOff {
		c.warn("the output is off in this capture (no supply_mv): what it shows is the zero of the board")
		return "0", nil
	}
	mv, known, raw, err := c.l.readVoltage(ctx)
	if !known {
		return "unknown: " + raw, err
	}
	return fmt.Sprint(mv), err
}

func (c *capture) Wait() error { <-c.done; return c.err }

// run reads the stream until the capture ends for any reason, settles the supply
// and emits the rest.
func (c *capture) run(ctx context.Context) {
	defer close(c.done)
	stall := max(c.p.t.stall, 20*time.Duration(c.period))
	heard := time.Now()
	c.feed() // what came together with the answer to "start"
	for c.err == nil && ctx.Err() == nil && !c.dec.Ended() && !c.full() {
		n, err := c.l.read()
		if n > 0 {
			heard = time.Now()
			c.feed()
		}
		switch {
		case err != nil:
			c.err = fmt.Errorf("connection to the board lost after %d samples: %w", c.tb.Next, err)
		case time.Since(heard) > stall:
			c.err = fmt.Errorf("the board stopped sending after %d samples: nothing for %s", c.tb.Next, stall)
		}
	}
	_ = c.u.acquire(context.Background()) // calls during a capture return at once
	defer c.u.release()
	c.finish(ctx)
	c.u.cap = nil
}

func (c *capture) full() bool { return c.limit > 0 && c.tb.Next >= c.limit }

// feed decodes what has arrived.
func (c *capture) feed() {
	now := c.clock.Now()
	if !c.dec.Synced() {
		// These bytes are at most this many samples, so the acquisition began
		// at about:
		c.t0 = max(c.written, now-int64(len(c.l.rx)/2)*c.period)
	}
	err := c.dec.Feed(c.l.rx)
	c.l.rx = nil
	if err != nil && c.err == nil {
		c.err = err
	}
	if c.tb.Next > 0 && c.tb.Gaps == 0 && c.tb.Next*c.period < int64(boundWindow) {
		if at := now - (c.tb.Next-1)*c.period; !c.bounded || at < c.latest {
			c.latest, c.bounded = at, true
		}
	}
}

func (c *capture) sample(nA int32) {
	if c.full() {
		return
	}
	if len(c.cur) == 0 {
		c.first = c.tb.Next
	}
	c.cur = append(c.cur, nA)
	c.tb.Next++
	if len(c.cur) >= c.batch {
		c.emit()
	}
}

func (c *capture) meta(m protocol.Meta) {
	switch m := m.(type) {
	case protocol.Timestamp:
		c.buffer = max(c.buffer, m.BufferPct)
		if c.full() { // samples are not counted any more
			return
		}
		if missing := c.tb.Stamp(m); missing > 0 {
			c.emit() // the next batch starts after the gap
		}
	case protocol.Power:
		c.power = append(c.power, m.On)
	case protocol.Message:
		kind := "information"
		if m.Err {
			kind = "error"
		}
		c.message("%s message of the board at sample %d: %q", kind, c.tb.Next, m.Text)
	case protocol.Unknown:
		c.message("data that the manual does not describe at sample %d: % x", c.tb.Next, m.Raw[:min(len(m.Raw), 32)])
	}
}

func (c *capture) message(format string, a ...any) {
	if len(c.messages) >= maxMessages {
		c.dropped++
		return
	}
	c.messages = append(c.messages, fmt.Sprintf(format, a...))
}

// emit queues the pending samples. While the board streams this never blocks: a
// reader that stops would overflow the buffer of the board and end the
// acquisition. What does not fit is counted as dropped.
func (c *capture) emit() {
	if len(c.cur) == 0 {
		return
	}
	ev := &pluginv1.Event{TimestampNs: c.t0 + c.first*c.period, StreamId: streamID,
		Payload: &pluginv1.Event_Power{Power: &pluginv1.PowerBatch{SamplePeriodNs: c.period, CurrentNa: c.cur}}}
	n := uint64(len(c.cur))
	c.cur = nil
	if c.flush {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if c.sink.Emit(ctx, ev) != nil {
			c.warn("%d samples at the end could not be delivered", n)
			return
		}
	} else if !c.sink.TryEmit(ev) {
		return
	}
	c.events++
	c.kept += n
}

// finish ends the acquisition and settles the supply. The caller holds the unit.
func (c *capture) finish(ctx context.Context) {
	c.flush = true
	byItself := c.err == nil && c.dec.Ended()
	switch {
	case byItself:
	case c.err == nil:
		c.stop()
	case c.l.dead == nil:
		// The stream is silent or not understood: end it all the same.
		_ = c.l.write(context.Background(), protocol.Encode(protocol.CmdStop))
	}
	c.emit()
	if c.l.dead == nil {
		c.l.drain() // the summary after the end
	}
	if byItself {
		c.err = c.whyEnded()
	}
	// Somebody has to want the supply to stay on: not the owner of a start
	// that was given up, nor a core that is gone.
	wanted := ctx.Err() == nil || errors.Is(context.Cause(ctx), pluginsdk.ErrStopped)
	switch {
	case !c.o.power:
	case c.err != nil:
		c.err = c.p.rollback(c.u, c.err)
	case c.o.keep && wanted:
	default:
		note, err := c.p.switchOff(c.u)
		if c.err = err; note != "" {
			c.warn("%s", note)
		}
	}
}

// stop sends "stop" and takes the rest of the stream, which the board still has
// in its buffer.
func (c *capture) stop() {
	if err := c.l.write(context.Background(), protocol.Encode(protocol.CmdStop)); err != nil {
		c.err = fmt.Errorf("stop: %w", err)
		return
	}
	c.dec.Stopping()
	for end := time.Now().Add(c.p.t.stop); !c.dec.Ended(); {
		if time.Now().After(end) {
			c.warn("the board did not report the end of the acquisition within %s of \"stop\"", c.p.t.stop)
			return
		}
		if _, err := c.l.read(); err != nil {
			c.err = fmt.Errorf("connection to the board lost while stopping: %w", err)
			return
		}
		if c.feed(); c.err != nil {
			// The samples up to here are good, and the capture is over.
			c.warn("after \"stop\": %v", c.err)
			c.err = nil
			return
		}
	}
}

// whyEnded explains an acquisition that the board ended. An over-current has the
// same mark in the stream as a normal end (tables 41 and 42), and after an
// overflow of its buffer the board stops too (5.2.3), so the status has to tell.
func (c *capture) whyEnded() error {
	ctx, cancel := context.WithTimeout(context.Background(), c.p.t.answer)
	defer cancel()
	st, err := c.l.query(ctx, protocol.CmdStatus, nil)
	if err != nil {
		st = "not readable: " + err.Error()
	}
	said := strings.ToLower(st + " " + strings.Join(c.messages, " "))
	why := "an over-current (the protection acts from about 59 mA) and an overflow of the board's USB buffer both do that, and its data does not say which"
	switch {
	case strings.Contains(said, "overflow"), strings.Contains(said, "buffer"):
		why = "its USB buffer overflowed because the host did not read fast enough; use a lower sample_rate_hz"
	case strings.Contains(said, "current"):
		why = "over-current: the target drew more than the supply allows (50 mA; the protection acts from about 59 mA)"
	}
	return fmt.Errorf("the board ended the acquisition by itself after %d samples (%.3f s): %s; status %q, buffer at most %d %% full",
		c.tb.Next, float64(c.tb.Next*c.period)/1e9, why, st, c.buffer)
}

func (c *capture) Result() *pluginv1.StopCaptureResponse {
	return &pluginv1.StopCaptureResponse{
		Stats: &pluginv1.CaptureStats{Events: c.events, Samples: c.kept, DroppedBatches: c.sink.Dropped()},
		Clock: c.clockInfo(), Warnings: append(c.warnings, c.quality()...)}
}

// quality says what is wrong with the data.
func (c *capture) quality() []string {
	out := append([]string(nil), c.messages...)
	add := func(bad bool, format string, a ...any) {
		if bad {
			out = append(out, fmt.Sprintf(format, a...))
		}
	}
	add(c.dropped > 0, "%d more messages of the board", c.dropped)
	q, tb := c.dec.Quality, c.tb
	add(tb.Gaps > 0, "data lost at %d places, about %d samples in all: the clock of the board ran on. Later samples keep their time, nothing is filled in", tb.Gaps, tb.Lost)
	switch {
	case tb.Intervals > 2 && tb.Short > tb.Intervals/2:
		add(true, "the board sends its timestamps not every %d samples as documented, so losses of less than 2 ms cannot be seen", protocol.TimestampEvery)
	case tb.ShortBy > 0:
		add(true, "at %d of %d timestamps fewer than %d samples had arrived: at least %d are missing; less than 2 ms each, so the time axis is not corrected", tb.Short, tb.Intervals, protocol.TimestampEvery, tb.ShortBy)
	}
	add(tb.Surplus > 0, "at %d timestamps the clock of the board was behind the number of samples: the sample rate is not what was set, or the stream was misread", tb.Surplus)
	add(tb.Next > 2*protocol.TimestampEvery && tb.Intervals == 0, "the board sent no timestamps, so lost samples cannot be seen")
	add(c.buffer >= 50, "the transmit buffer of the board was up to %d %% full; when it is full the board ends the acquisition. Use a lower sample_rate_hz", c.buffer)
	add(q.Skipped > 0, "%d bytes before the first timestamp were not understood", q.Skipped)
	add(q.Clipped > 0, "%d of %d samples are beyond 2.147 A and clipped: the stream was probably misread", q.Clipped, q.Samples)
	add(q.Above > 0, "%d of %d samples are above 50 mA, where the measurement is not valid", q.Above, q.Samples)
	add(q.Below > 0, "%d of %d samples are below 100 nA, the lower end of the range: that is noise, not a measured current", q.Below, q.Samples)
	if n := len(c.power); n > 0 {
		add(c.o.power && !c.power[0], "the board reported the target as not powered at the start")
		add(!c.o.power && c.power[0] != c.power[n-1], "the board reported that the supply changed during the capture (on at the start: %v)", c.power[0])
	}
	return out
}

func (c *capture) clockInfo() *pluginv1.ClockInfo {
	ci := &pluginv1.ClockInfo{
		Source:       "sample count x sample period from the arrival of the first data",
		ResolutionNs: c.period,
		Note: "the board sends no time with a sample; the start is bounded by the write of \"start\" and by the arrival of the data, " +
			"assuming no drift over the first 2 s. The drift is not measured but assumed to stay below the given ppm",
		AssumedDriftPpm: pluginsdk.AssumedDriftPPM,
		ErrorMaxNs:      c.t0 - c.written, ErrorMaxBounded: true,
	}
	if c.bounded && c.latest >= c.written {
		ci.ErrorMinNs, ci.ErrorMinBounded = c.t0-c.latest, true
	}
	return ci
}
