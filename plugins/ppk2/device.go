package ppk2

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/faronov/hwlab/internal/usbserial"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/ppk2/protocol"
)

const (
	// batchSamples is the number of samples per emitted event (10 ms of data).
	batchSamples = 1000
	// writeTimeout bounds one command write; drainLimit how long pending
	// input is discarded when the device never falls silent.
	writeTimeout = 2 * time.Second
	drainLimit   = time.Second
)

var digitalNames = []string{"D0", "D1", "D2", "D3", "D4", "D5", "D6", "D7"}

// options are the per-capture settings.
type options struct {
	mode     protocol.Mode
	supplyMV int  // source mode regulator
	vddMV    int  // supply voltage used by the calibration formula
	dutPower bool // switch the DUT supply on when the capture starts
	// keepPower leaves the DUT supply on after the capture. By default a
	// capture that switched the supply on switches it off again.
	keepPower bool
}

func parseOptions(cfg map[string]any) (options, error) {
	o := options{mode: protocol.ModeAmpere, supplyMV: 3300, vddMV: 3300}
	if v, ok := cfg["mode"]; ok {
		s, isStr := v.(string)
		if !isStr {
			return o, fmt.Errorf("mode must be ampere or source, got %v", v)
		}
		if s != "" {
			m, err := protocol.ParseMode(s)
			if err != nil {
				return o, err
			}
			o.mode = m
		}
	}
	if v, ok := cfg["supply_mv"]; ok {
		mv, ok := toInt(v)
		if !ok || mv < protocol.VddMinMV || mv > protocol.VddMaxMV {
			return o, fmt.Errorf("supply_mv must be an integer in [%d,%d]", protocol.VddMinMV, protocol.VddMaxMV)
		}
		o.supplyMV = mv
	} else if _, ok := cfg["voltage_mv"]; !ok && o.mode == protocol.ModeSource {
		return o, fmt.Errorf("source mode powers the DUT and needs an explicit supply_mv in [%d,%d] (ppk2 capture: --voltage); no voltage is assumed", protocol.VddMinMV, protocol.VddMaxMV)
	}
	o.vddMV = o.supplyMV
	if v, ok := cfg["vdd_mv"]; ok {
		mv, ok := toInt(v)
		if !ok || mv <= 0 {
			return o, errors.New("vdd_mv must be a positive integer")
		}
		o.vddMV = mv
	}
	o.dutPower = o.mode == protocol.ModeSource
	if v, ok := cfg["voltage_mv"]; ok {
		mv, isInt := toInt(v)
		_, supply := cfg["supply_mv"]
		_, vdd := cfg["vdd_mv"]
		switch {
		case supply || vdd:
			return o, errors.New("give either voltage_mv or supply_mv/vdd_mv, not both")
		case !isInt || mv < protocol.VddMinMV || mv > protocol.VddMaxMV:
			return o, fmt.Errorf("voltage_mv must be an integer in [%d,%d]", protocol.VddMinMV, protocol.VddMaxMV)
		}
		o.supplyMV, o.vddMV = mv, mv
	}
	for k, dst := range map[string]*bool{"dut_power": &o.dutPower, "keep_dut_power": &o.keepPower} {
		if v, ok := cfg[k]; ok {
			b, isBool := v.(bool)
			if !isBool {
				return o, fmt.Errorf("%s must be true or false, got %v", k, v)
			}
			*dst = b
		}
	}
	return o, nil
}

// effective returns cfg with the values the capture will use spelled out.
func (o options) effective(cfg map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range cfg {
		out[k] = v
	}
	delete(out, "voltage_mv") // the supply in source mode, else the calibration voltage
	if o.mode == protocol.ModeSource {
		out["supply_mv"] = float64(o.supplyMV)
	}
	out["mode"], out["vdd_mv"] = string(o.mode), float64(o.vddMV)
	out["dut_power"], out["keep_dut_power"] = o.dutPower, o.keepPower
	return out
}

// dangers names what these options do to the DUT.
func (o options) dangers() []*pluginv1.ConfigDanger {
	var out []*pluginv1.ConfigDanger
	add := func(key, format string, a ...any) {
		out = append(out, &pluginv1.ConfigDanger{Key: key, Description: fmt.Sprintf(format, a...)})
	}
	if o.mode == protocol.ModeSource {
		add("mode", "source mode sets the supply to %d mV", o.supplyMV)
	}
	if o.dutPower {
		add("dut_power", "switches the DUT power on")
		if o.keepPower {
			add("keep_dut_power", "leaves the DUT power on after the capture")
		}
	}
	return out
}

// device is one connection to a PPK2.
type device struct {
	p         *Plugin
	u         *unit
	name      string
	port      usbserial.Port
	metadata  *protocol.Metadata
	cfg       map[string]any
	capturing bool     // guarded by the unit
	cap       *capture // the running or last capture; guarded by the unit

	wmu  sync.Mutex // serialises command writes
	lost error      // why this connection takes no more commands
}

func (d *device) init(ctx context.Context) error {
	limit, _ := ctx.Deadline()
	if err := d.port.SetReadTimeout(100 * time.Millisecond); err != nil {
		return err
	}
	// A previous session may have left the device streaming.
	if err := d.write(limit, protocol.CmdAverageStop); err != nil {
		return err
	}
	drain(d.port, 200*time.Millisecond)
	if err := d.write(limit, protocol.CmdGetMetaData); err != nil {
		return err
	}
	md, err := readMetadata(ctx, d.port, metadataTimeout)
	d.metadata = md
	return err
}

// calibration says where the calibration coefficients come from.
func calibration(md *protocol.Metadata) string {
	if len(md.Missing) == 0 {
		return "coefficients of the device"
	}
	return "not calibrated: the PPK2 reports no usable " + strings.Join(md.Missing, ", ") + "; typical values are used instead"
}

// drain discards pending input until the line is quiet, for at most
// drainLimit.
func drain(p usbserial.Port, quiet time.Duration) {
	buf := make([]byte, 4096)
	deadline := time.Now().Add(quiet)
	limit := time.Now().Add(drainLimit)
	for now := time.Now(); now.Before(deadline) && now.Before(limit); now = time.Now() {
		if n, err := p.Read(buf); err != nil {
			return
		} else if n > 0 {
			deadline = time.Now().Add(quiet)
		}
	}
}

func readMetadata(ctx context.Context, p usbserial.Port, timeout time.Duration) (*protocol.Metadata, error) {
	var sb strings.Builder
	buf := make([]byte, 2048)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		n, err := p.Read(buf)
		if err != nil {
			return nil, err
		}
		sb.Write(buf[:n])
		if md, err := protocol.ParseMetadata(sb.String()); err == nil {
			return md, nil
		} else if !errors.Is(err, protocol.ErrIncomplete) {
			return nil, err
		}
	}
	return nil, errors.New("no metadata reply (not the PPK2 command port?)")
}

// start configures the device and starts streaming. energised says that a
// command that powers the DUT was attempted; a failure after that has switched
// the supply off. The caller holds u.
func (p *Plugin) start(ctx context.Context, u *unit, d *device, req pluginsdk.CaptureRequest, sink *pluginsdk.Sink) (_ *capture, _ *pluginsdk.CaptureStart, energised bool, _ error) {
	merged := map[string]any{}
	for k, v := range d.cfg {
		merged[k] = v
	}
	for k, v := range req.Config {
		merged[k] = v
	}
	opts, err := parseOptions(merged)
	if err != nil {
		return nil, nil, false, err
	}
	if d.capturing {
		return nil, nil, false, errors.New("capture already running on this device")
	}
	source := opts.mode == protocol.ModeSource
	command := func(energising bool, b ...byte) error {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		energised = energised || energising
		return d.write(time.Time{}, b...)
	}
	c := &capture{
		d: d, sink: sink, clock: req.Clock, duration: req.Duration, powered: opts.dutPower, keepPower: opts.keepPower,
		dec: &protocol.Decoder{Cal: d.metadata.Calibration, VddMV: float64(opts.vddMV)},
	}
	var writeNs int64
	err = command(false, protocol.CmdPowerMode(opts.mode)...)
	if err == nil && source {
		// The voltage of a supply that is already on changes at once.
		err = command(u.supply != supplyOff, protocol.CmdSetRegulator(opts.supplyMV)...)
	}
	if err == nil && opts.dutPower {
		if err = command(true, protocol.CmdDUTPower(true)...); err == nil {
			u.supply = supplyOn
		}
	}
	if err == nil {
		drain(d.port, 20*time.Millisecond)
		writeNs = req.Clock.Now()
		err = command(false, protocol.CmdAverageStart)
	}
	if err != nil {
		if energised {
			err = p.rollback(u, d, err)
		}
		return nil, nil, energised, err
	}
	// Sample 0 is assumed to be taken when AVERAGE_START was issued; the
	// device provides no per-sample timestamps (see ADR 0008).
	c.t0 = req.Clock.Now()
	c.bound = newStartBound(writeNs, c.t0)
	d.capturing = true
	d.cap = c
	if len(d.metadata.Missing) > 0 {
		c.warn("%s", calibration(d.metadata))
	}
	c.source, c.supplyMV, c.followsSupply = source, opts.supplyMV, opts.vddMV == opts.supplyMV
	c.wg.Add(1)
	go c.run(ctx)
	attrs := map[string]string{
		"sample_period_ns": fmt.Sprint(protocol.SamplePeriod), "mode": string(opts.mode),
		"vdd_mv": fmt.Sprint(opts.vddMV), "port": d.name, "calibration": calibration(d.metadata),
	}
	return c, &pluginsdk.CaptureStart{Streams: []*pluginv1.StreamInfo{{StreamId: "current", Kind: "power", Attributes: attrs}}}, energised, nil
}

type capture struct {
	d        *device
	sink     *pluginsdk.Sink
	clock    *pluginsdk.Clock
	duration time.Duration
	dec      *protocol.Decoder
	t0       int64
	bound    *startBound
	// powered: this capture switched the DUT supply on and switches it off when
	// it ends. With keepPower it stays on, but only after a normal end.
	powered, keepPower bool

	wg      sync.WaitGroup
	err     error
	emitted int64  // samples decoded so far, the time base
	kept    uint64 // samples delivered to the sink
	events  uint64
	limit   int64 // 0 = unbounded

	source, followsSupply bool // see supplyChanged
	supplyMV              int
	newVddMV              atomic.Int64 // for the decoder; 0: unchanged

	wmu      sync.Mutex
	warnings []string
}

func (c *capture) warn(format string, a ...any) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.warnings = append(c.warnings, fmt.Sprintf(format, a...))
}

// supplyChanged is told about a new supply voltage while the capture runs: the
// calibration depends on it. The caller holds the unit.
func (c *capture) supplyChanged(mv int) {
	if !c.source || mv == c.supplyMV {
		return
	}
	at := c.clock.Now()
	if c.followsSupply {
		c.newVddMV.Store(int64(mv))
		c.warn("the supply changed from %d to %d mV at %.3f s of the session; the calibration follows it from about then, energy still uses the voltage given for the run", c.supplyMV, mv, float64(at)/1e9)
	} else {
		c.warn("the supply changed from %d to %d mV at %.3f s of the session; the calibration still uses vdd_mv", c.supplyMV, mv, float64(at)/1e9)
	}
	c.supplyMV = mv
}

// quality puts into words what is wrong with the samples.
func (c *capture) quality() []string {
	c.wmu.Lock()
	out := append([]string(nil), c.warnings...)
	c.wmu.Unlock()
	q := c.dec.Quality
	if q.BadRange > 0 {
		out = append(out, fmt.Sprintf("%d of %d samples have an invalid range code; their current is wrong", q.BadRange, q.Samples))
	}
	if q.Clipped > 0 {
		out = append(out, fmt.Sprintf("%d of %d samples are clipped: the current was beyond +/-2.147 A", q.Clipped, q.Samples))
	}
	switch {
	case q.Jumps == 0:
	case q.Jumps > q.Samples/2:
		out = append(out, "the sample counter of the PPK2 does not advance by one per sample, so lost samples cannot be seen")
	default:
		out = append(out, fmt.Sprintf("the sample counter of the PPK2 jumped %d times (%d or more samples may be missing); the time axis is not corrected, so later samples may be stamped too early. The counter was not checked on hardware", q.Jumps, q.MissingLB))
	}
	return out
}

func (c *capture) Wait() error { c.wg.Wait(); return c.err }

func (c *capture) Result() *pluginv1.StopCaptureResponse {
	return &pluginv1.StopCaptureResponse{Stats: &pluginv1.CaptureStats{
		Events: c.events, Samples: c.kept, DroppedBatches: c.sink.Dropped()},
		Clock: c.bound.clockInfo(), Warnings: c.quality()}
}

// finish stops streaming, settles the supply and returns what had already
// arrived.
func (c *capture) finish(ctx context.Context, buf []byte) (tail []byte) {
	d, u, p := c.d, c.d.u, c.d.p
	_ = u.acquire(context.Background()) // other calls during a capture are short
	defer u.release()
	defer func() { d.capturing = false }()
	if c.err != nil {
		d.fail(c.err)
	} else if err := d.write(time.Time{}, protocol.CmdAverageStop); err != nil {
		c.err = fmt.Errorf("ppk2 stop: %w", err)
	}
	// A cancelled start has no owner who asked to keep the supply on.
	normal := c.err == nil && (ctx.Err() == nil || errors.Is(context.Cause(ctx), pluginsdk.ErrStopped))
	switch {
	case !c.powered || c.keepPower && normal:
	case c.err != nil:
		c.err = p.rollback(u, d, c.err)
	default:
		c.err = p.switchOff(u, d)
	}
	if d.isLost() {
		return nil
	}
	n, err := d.port.Read(buf)
	if err != nil {
		return nil
	}
	drain(d.port, 50*time.Millisecond)
	return buf[:n]
}

func (c *capture) run(ctx context.Context) {
	defer c.wg.Done()
	if c.duration > 0 {
		c.limit = int64((c.duration + protocol.SamplePeriod - 1) / protocol.SamplePeriod)
	}
	buf := make([]byte, 64*1024)
	var cur []int32
	var logic []uint32
	for ctx.Err() == nil && (c.limit == 0 || c.emitted+int64(len(cur)) < c.limit) {
		n, err := c.d.port.Read(buf)
		if err != nil {
			c.err = fmt.Errorf("ppk2 read: %w", err)
			break
		}
		arrive := c.clock.Now()
		if mv := c.newVddMV.Swap(0); mv > 0 {
			c.dec.VddMV = float64(mv)
		}
		cur, logic = c.dec.Decode(buf[:n], cur, logic)
		c.bound.observe(arrive, c.emitted+int64(len(cur)))
		for len(cur) >= batchSamples {
			c.emit(ctx, cur[:batchSamples], logic[:batchSamples], false)
			cur, logic = cur[batchSamples:], logic[batchSamples:]
		}
	}
	// Collect what is already in flight, then flush with a fresh context so
	// that a cancelled capture does not lose its tail.
	cur, logic = c.dec.Decode(c.finish(ctx, buf), cur, logic)
	fctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if len(cur) > 0 {
		c.emit(fctx, cur, logic, true)
	}
}

// emit queues one batch. While streaming it never blocks (the device cannot
// be paused, and stalling the serial reader would lose data silently);
// overflow is counted as dropped batches instead. The final flush blocks.
func (c *capture) emit(ctx context.Context, cur []int32, logic []uint32, block bool) bool {
	if c.limit > 0 {
		if remain := c.limit - c.emitted; int64(len(cur)) > remain {
			cur, logic = cur[:remain], logic[:remain]
		}
	}
	if len(cur) == 0 {
		return true
	}
	ev := &pluginv1.Event{
		TimestampNs: c.t0 + c.emitted*protocol.SamplePeriod, StreamId: "current",
		Payload: &pluginv1.Event_Power{Power: &pluginv1.PowerBatch{
			SamplePeriodNs: protocol.SamplePeriod,
			CurrentNa:      append([]int32(nil), cur...),
			Digital:        append([]uint32(nil), logic...),
			DigitalNames:   digitalNames,
		}},
	}
	c.emitted += int64(len(cur)) // advances even for dropped batches so timestamps stay correct
	if block {
		if err := c.sink.Emit(ctx, ev); err != nil {
			return false
		}
	} else if !c.sink.TryEmit(ev) {
		return true
	}
	c.events++
	c.kept += uint64(len(cur))
	return true
}
