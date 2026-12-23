package ppk2

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/faronov/hwlab/internal/serialio"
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

var errWriteHung = errors.New("the serial write did not finish in time")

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
	} else if o.mode == protocol.ModeSource {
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

type device struct {
	p        *Plugin
	id       string
	name     string
	port     usbserial.Port
	metadata *protocol.Metadata
	cfg      map[string]any

	wmu       sync.Mutex  // serialises command writes
	hung      atomic.Bool // a write never returned
	capturing atomic.Bool
	broken    atomic.Bool // a read/write failed; the next use reconnects
}

// newDevice takes over the port and closes it when the device does not answer.
func (p *Plugin) newDevice(id string, port usbserial.Port, name string, cfg map[string]any) (*device, error) {
	d := &device{p: p, id: id, name: name, port: port, cfg: cfg}
	if err := d.init(); err != nil {
		d.closePort()
		return nil, err
	}
	return d, nil
}

func (d *device) init() error {
	if err := d.port.SetReadTimeout(100 * time.Millisecond); err != nil {
		return err
	}
	// A previous session may have left the device streaming.
	if err := d.write(protocol.CmdAverageStop); err != nil {
		return err
	}
	drain(d.port, 200*time.Millisecond)
	if err := d.write(protocol.CmdGetMetaData); err != nil {
		return err
	}
	md, err := readMetadata(d.port, metadataTimeout)
	d.metadata = md
	return err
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

func readMetadata(p usbserial.Port, timeout time.Duration) (*protocol.Metadata, error) {
	var sb strings.Builder
	buf := make([]byte, 2048)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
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

// write sends one complete command. A write that hangs is abandoned after the
// timeout; only a new connection may write again.
func (d *device) write(b ...byte) error {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	if d.hung.Load() {
		return errWriteHung
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := serialio.WriteAll(d.port, b)
		done <- err
	}()
	timer := time.NewTimer(d.p.writeTimeout)
	defer timer.Stop()
	var err error
	select {
	case err = <-done:
	case <-timer.C:
		d.hung.Store(true)
		err = errWriteHung
	}
	if err != nil {
		d.broken.Store(true)
	}
	return err
}

// closePort closes a port that failed. Closing one with a hung write may block
// as well, so that is not waited for.
func (d *device) closePort() {
	if d.hung.Load() {
		go func() { _ = d.port.Close() }()
		return
	}
	_ = d.port.Close()
}

func (d *device) setVoltage(mv int) error {
	return d.writeCmd(protocol.CmdSetRegulator(mv))
}

func (d *device) setDUTPower(on bool) error {
	return d.writeCmd(protocol.CmdDUTPower(on))
}

func (d *device) writeCmd(b []byte) error { return d.write(b...) }

func (d *device) close() error {
	if d.capturing.Load() {
		return errors.New("capture still running")
	}
	return d.port.Close()
}

func (d *device) startCapture(ctx context.Context, req pluginsdk.CaptureRequest, sink *pluginsdk.Sink) (pluginsdk.Capture, *pluginsdk.CaptureStart, error) {
	merged := map[string]any{}
	for k, v := range d.cfg {
		merged[k] = v
	}
	for k, v := range req.Config {
		merged[k] = v
	}
	opts, err := parseOptions(merged)
	if err != nil {
		return nil, nil, err
	}
	if !d.capturing.CompareAndSwap(false, true) {
		return nil, nil, errors.New("capture already running on this device")
	}
	powered := false
	fail := func(err error) (pluginsdk.Capture, *pluginsdk.CaptureStart, error) {
		if powered {
			err = d.p.powerOffAfter(d, err)
		}
		d.capturing.Store(false)
		return nil, nil, err
	}
	if err := d.writeCmd(protocol.CmdPowerMode(opts.mode)); err != nil {
		return fail(err)
	}
	if opts.mode == protocol.ModeSource {
		if err := d.setVoltage(opts.supplyMV); err != nil {
			return fail(err)
		}
	}
	if opts.dutPower {
		powered = true // also when the command fails: it may have arrived
		if err := d.setDUTPower(true); err != nil {
			return fail(err)
		}
	}
	drain(d.port, 20*time.Millisecond)

	c := &capture{
		d: d, sink: sink, clock: req.Clock, duration: req.Duration,
		powered: opts.dutPower, keepPower: opts.keepPower,
		dec: &protocol.Decoder{Cal: d.metadata.Calibration, VddMV: float64(opts.vddMV)},
	}
	writeNs := req.Clock.Now()
	if err := d.write(protocol.CmdAverageStart); err != nil {
		return fail(err)
	}
	// Sample 0 is assumed to be taken when AVERAGE_START was issued; the
	// device provides no per-sample timestamps (see ADR 0008).
	c.t0 = req.Clock.Now()
	c.bound = newStartBound(writeNs, c.t0)
	c.wg.Add(1)
	go c.run(ctx)
	attrs := map[string]string{
		"sample_period_ns": fmt.Sprint(protocol.SamplePeriod), "mode": string(opts.mode),
		"vdd_mv": fmt.Sprint(opts.vddMV), "port": d.name,
	}
	return c, &pluginsdk.CaptureStart{Streams: []*pluginv1.StreamInfo{{StreamId: "current", Kind: "power", Attributes: attrs}}}, nil
}

type capture struct {
	d        *device
	sink     *pluginsdk.Sink
	clock    *pluginsdk.Clock
	duration time.Duration
	dec      *protocol.Decoder
	t0       int64
	bound    *startBound
	// powered: this capture switched the DUT supply on. It switches it off
	// when it ends, and with keepPower only when it fails.
	powered, keepPower bool

	wg      sync.WaitGroup
	err     error
	emitted int64 // samples emitted so far
	events  uint64
	limit   int64 // 0 = unbounded
}

func (c *capture) Wait() error { c.wg.Wait(); return c.err }

func (c *capture) Result() *pluginv1.StopCaptureResponse {
	res := &pluginv1.StopCaptureResponse{Stats: &pluginv1.CaptureStats{
		Events: c.events, Samples: uint64(c.emitted), DroppedBatches: c.sink.Dropped()},
		Clock: c.bound.clockInfo()}
	if c.err != nil {
		res.Error = c.err.Error()
	}
	return res
}

func (c *capture) run(ctx context.Context) {
	defer c.wg.Done()
	defer c.d.capturing.Store(false)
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
			c.d.broken.Store(true)
			break
		}
		arrive := c.clock.Now()
		cur, logic = c.dec.Decode(buf[:n], cur, logic)
		c.bound.observe(arrive, c.emitted+int64(len(cur)))
		for len(cur) >= batchSamples {
			c.emit(ctx, cur[:batchSamples], logic[:batchSamples], false)
			cur, logic = cur[batchSamples:], logic[batchSamples:]
		}
	}
	if err := c.d.write(protocol.CmdAverageStop); err != nil && c.err == nil {
		c.err = fmt.Errorf("ppk2 stop: %w", err)
	}
	// Only a capture that switched the supply on switches it off.
	switch {
	case c.powered && c.err != nil:
		c.err = c.d.p.powerOffAfter(c.d, c.err)
	case c.powered && !c.keepPower:
		if err := c.d.setDUTPower(false); err != nil {
			c.err = c.d.p.powerOffAfter(c.d, fmt.Errorf("ppk2 power off: %w", err))
		}
	}
	// Collect what is already in flight, then flush with a fresh context so
	// that a cancelled capture does not lose its tail.
	fctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if n, err := c.d.port.Read(buf); err == nil {
		cur, logic = c.dec.Decode(buf[:n], cur, logic)
	}
	if len(cur) > 0 {
		c.emit(fctx, cur, logic, true)
	}
	drain(c.d.port, 50*time.Millisecond)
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
	return true
}
