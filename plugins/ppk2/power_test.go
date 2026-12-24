package ppk2

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/usbserial"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/ppk2/protocol"
)

// bench is a PPK2 behind ports that can fail. It decodes the command bytes, so
// a truncated command shows as a wrong or missing one.
type bench struct {
	mu        sync.Mutex
	rx        []byte
	lastCmd   byte
	mv        int
	power     bool
	powerMV   []int // the regulator setting at every power-on
	streaming bool
	opened    []string
	port      string // where the device is connected

	maxWrite  int  // bytes accepted per write, 0: all
	failOn    byte // the port dies once when this command arrives
	cutOn     byte // once: only the first byte of this command arrives
	lateOn    byte // once: the write of this command blocks until release, then succeeds
	failRead  bool // the port dies on the next read while streaming
	noOpen    bool // no port can be opened
	hangOpen  bool // opening blocks until release
	neverStop bool // ignores AVERAGE_STOP
	release   chan struct{}
}

type benchPort struct {
	b    *bench
	dead bool
}

var cmdLen = map[byte]int{protocol.CmdRegulatorSet: 3, protocol.CmdDeviceRunningSet: 2, protocol.CmdSetPowerMode: 2}

func (p *benchPort) Write(b []byte) (int, error) {
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	switch {
	case p.dead:
		return 0, io.ErrClosedPipe
	case p.b.failOn != 0 && b[0] == p.b.failOn:
		p.dead, p.b.failOn = true, 0
		return 0, io.ErrClosedPipe
	case p.b.cutOn != 0 && b[0] == p.b.cutOn:
		p.b.cutOn = 0
		p.b.rx = append(p.b.rx, b[0])
		return 1, errors.New("cut off")
	case p.b.lateOn != 0 && b[0] == p.b.lateOn:
		p.b.lateOn = 0
		p.b.mu.Unlock()
		<-p.b.release
		p.b.mu.Lock()
	}
	if p.b.maxWrite > 0 {
		b = b[:min(len(b), p.b.maxWrite)]
	}
	p.b.rx = append(p.b.rx, b...)
	for len(p.b.rx) > 0 {
		n := max(cmdLen[p.b.rx[0]], 1)
		if len(p.b.rx) < n {
			break
		}
		p.b.exec(p.b.rx[:n])
		p.b.rx = p.b.rx[n:]
	}
	return len(b), nil
}

func (b *bench) exec(cmd []byte) {
	b.lastCmd = cmd[0]
	switch cmd[0] {
	case protocol.CmdRegulatorSet:
		b.mv = int(cmd[1])*256 + int(cmd[2])
	case protocol.CmdDeviceRunningSet:
		b.power = cmd[1] != 0
		if b.power {
			b.powerMV = append(b.powerMV, b.mv)
		}
	case protocol.CmdAverageStart:
		b.streaming = true
	case protocol.CmdAverageStop:
		b.streaming = b.neverStop && b.streaming
	}
}

func (p *benchPort) Read(buf []byte) (int, error) {
	time.Sleep(time.Millisecond)
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	switch {
	case p.dead:
		return 0, io.ErrClosedPipe
	case p.b.lastCmd == protocol.CmdGetMetaData:
		p.b.lastCmd = 0 // answered
		return copy(buf, simMetadata), nil
	case p.b.streaming:
		if p.b.failRead {
			p.b.failRead, p.dead = false, true
			return 0, errors.New("usb reset")
		}
		return copy(buf, bytes.Repeat([]byte{0xE8, 0x03, 0x00, 0x05}, 100)), nil
	}
	return 0, nil
}

func (p *benchPort) SetReadTimeout(time.Duration) error { return nil }
func (p *benchPort) Close() error {
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	p.dead = true
	return nil
}

func (b *bench) set(f func()) { b.mu.Lock(); defer b.mu.Unlock(); f() }

func (b *bench) state() (power bool, mv []int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.power, append([]int(nil), b.powerMV...)
}

const devA, devB = "SERIAL-A", "SERIAL-B"

func newBench(t *testing.T, b *bench) *Plugin {
	t.Helper()
	b.port, b.release = "/dev/ttyACM0", make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-b.release:
		default:
			close(b.release)
		}
	})
	list := func() ([]usbserial.Info, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		return []usbserial.Info{
			{Name: b.port, VID: VID, PID: PID, SerialNumber: devA},
			{Name: "/dev/ttyACM1", VID: VID, PID: PID, SerialNumber: devB},
		}, nil
	}
	p := NewWith(list, func(name string) (usbserial.Port, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.opened = append(b.opened, name)
		if b.hangOpen {
			b.mu.Unlock()
			<-b.release
			b.mu.Lock()
		}
		if b.noOpen {
			return nil, errors.New("no such port")
		}
		return &benchPort{b: b}, nil
	})
	return p
}

func source(extra map[string]any) map[string]any {
	cfg := map[string]any{"mode": "source", "supply_mv": 1800.0}
	for k, v := range extra {
		cfg[k] = v
	}
	return cfg
}

func startCtx(ctx context.Context, p *Plugin, d time.Duration) (pluginsdk.Capture, error) {
	c, _, err := p.StartCapture(ctx, pluginsdk.CaptureRequest{DeviceID: devA, Duration: d, Clock: pluginsdk.NewClock(0)}, pluginsdk.NewTestSink(4096))
	return c, err
}

func start(p *Plugin, d time.Duration) (pluginsdk.Capture, error) {
	return startCtx(context.Background(), p, d)
}

func open(t *testing.T, p *Plugin, cfg map[string]any) {
	t.Helper()
	if err := p.OpenDevice(context.Background(), devA, cfg); err != nil {
		t.Fatal(err)
	}
}

func call(p *Plugin, method string, args map[string]any) error {
	s, err := structpb.NewStruct(args)
	if err != nil {
		return err
	}
	capability := pluginv1.CapPowerSource
	if method == "get_metadata" {
		capability = pluginv1.CapPowerMeasurement
	}
	_, err = p.Invoke(context.Background(), &pluginv1.InvokeRequest{DeviceId: devA, Capability: capability, Method: method, Args: s})
	return err
}

// Source mode is recognised in every spelling, never assumes a voltage and
// names its effects.
const forCapture, forControl = pluginv1.ConfigUse_CONFIG_USE_CAPTURE, pluginv1.ConfigUse_CONFIG_USE_CONTROL

func TestPrepareConfigNamesTheEffect(t *testing.T) {
	p := newBench(t, &bench{})
	ctx := context.Background()
	for _, mode := range []string{"source", "SOURCE", " Source_Meter ", "src", "source_mode"} {
		if _, err := p.PrepareConfig(ctx, devA, map[string]any{"mode": mode}, forCapture); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "supply_mv") {
			t.Errorf("mode %q without a voltage: %v", mode, err)
		}
		pc, err := p.PrepareConfig(ctx, devA, map[string]any{"mode": mode, "supply_mv": 1800.0, "keep_dut_power": true}, forCapture)
		if err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}
		if pc.Config["mode"] != "source" || pc.Config["supply_mv"] != 1800.0 || pc.Config["dut_power"] != true {
			t.Errorf("mode %q: effective config %v", mode, pc.Config)
		}
		var keys, text []string
		for _, d := range pc.Dangers {
			keys, text = append(keys, d.GetKey()), append(text, d.GetDescription())
		}
		if strings.Join(keys, ",") != "mode,dut_power,keep_dut_power" || !strings.Contains(strings.Join(text, ";"), "1800 mV") {
			t.Errorf("mode %q: dangers %v %v", mode, keys, text)
		}
	}
	for _, cfg := range []map[string]any{nil, {"mode": "AMPERE"}, {"mode": "ampere", "keep_dut_power": true}} {
		if pc, err := p.PrepareConfig(ctx, devA, cfg, forCapture); err != nil || len(pc.Dangers) != 0 {
			t.Errorf("%v must be harmless: %v %v", cfg, pc, err)
		}
	}
	for _, cfg := range []map[string]any{{"mode": 1.0}, source(map[string]any{"dut_power": "false"}), source(map[string]any{"keep_dut_power": 1.0}), {"port": 3.0}} {
		if _, err := p.PrepareConfig(ctx, devA, cfg, forCapture); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%v: %v, want InvalidArgument", cfg, err)
		}
	}
}

// A port that now belongs to another PPK2 must not redirect the capture.
func TestPortOfAnotherDeviceIsRefused(t *testing.T) {
	b := &bench{}
	p := newBench(t, b)
	for _, port := range []string{"/dev/ttyACM1", "/dev/ttyACM7"} {
		cfg := source(map[string]any{"port": port})
		if _, err := p.PrepareConfig(context.Background(), devA, cfg, forCapture); status.Code(err) != codes.InvalidArgument {
			t.Errorf("prepare %s: %v", port, err)
		}
		if err := p.OpenDevice(context.Background(), devA, cfg); status.Code(err) != codes.InvalidArgument {
			t.Errorf("open %s: %v", port, err)
		}
	}
	if len(b.opened) != 0 {
		t.Errorf("opened %v", b.opened)
	}
	if err := p.OpenDevice(context.Background(), devA, map[string]any{"port": "/dev/ttyACM0"}); err != nil {
		t.Errorf("the device's own port: %v", err)
	}
}

// Every command byte reaches the device before the next command: a short
// regulator write must not be followed by a power-on at the old voltage.
func TestShortWritesAreCompleted(t *testing.T) {
	b := &bench{maxWrite: 1, mv: 5000}
	p := newBench(t, b)
	open(t, p, source(nil))
	c, err := start(p, 5*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	if on, mv := b.state(); on || len(mv) != 1 || mv[0] != 1800 {
		t.Errorf("powered at %v mV, still on: %v", mv, on)
	}
}

// The CLI does not know which spelling means source mode: voltage_mv is the
// supply there, and in ampere mode a calibration value that needs no question.
func TestVoltageFollowsTheMode(t *testing.T) {
	p := newBench(t, &bench{})
	pc, err := p.PrepareConfig(context.Background(), devA, map[string]any{"mode": "SRC", "voltage_mv": 1800.0}, forCapture)
	if err != nil || pc.Config["supply_mv"] != 1800.0 || pc.Config["voltage_mv"] != nil || len(pc.Dangers) == 0 {
		t.Errorf("source: %+v %v", pc, err)
	}
	pc, err = p.PrepareConfig(context.Background(), devA, map[string]any{"mode": "Ampere", "voltage_mv": 1800.0}, forCapture)
	if err != nil || pc.Config["vdd_mv"] != 1800.0 || pc.Config["supply_mv"] != nil || len(pc.Dangers) != 0 {
		t.Errorf("ampere: %+v %v", pc, err)
	}
}

// Without a capture nothing would apply the confirmed voltage.
func TestSupplySettingsNeedACapture(t *testing.T) {
	p := newBench(t, &bench{})
	for _, cfg := range []map[string]any{source(nil), {"mode": "SOURCE"}, {"supply_mv": 1800.0}, {"dut_power": true}} {
		if _, err := p.PrepareConfig(context.Background(), devA, cfg, forControl); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "set_voltage") {
			t.Errorf("%v: %v", cfg, err)
		}
	}
	if _, err := p.PrepareConfig(context.Background(), devA, map[string]any{"mode": "ampere"}, forControl); err != nil {
		t.Error(err)
	}
}

// Whatever fails once after the power-on, the supply is switched off, over a
// new connection if necessary, it is not switched on again, and the error says
// both what failed and that the power is off.
func TestFailureAfterPowerOnSwitchesOff(t *testing.T) {
	for name, c := range map[string]struct {
		before, after func(*bench)
		keep          bool
	}{
		"start command fails":        {before: func(b *bench) { b.failOn = protocol.CmdAverageStart }},
		"start command fails, keep":  {before: func(b *bench) { b.failOn = protocol.CmdAverageStart }, keep: true},
		"power-on cut after a byte":  {before: func(b *bench) { b.cutOn = protocol.CmdDeviceRunningSet }},
		"read fails":                 {before: func(b *bench) { b.failRead = true }},
		"read fails, keep":           {before: func(b *bench) { b.failRead = true }, keep: true},
		"stop fails, keep":           {after: func(b *bench) { b.failOn = protocol.CmdAverageStop }, keep: true},
		"power-off cut after a byte": {after: func(b *bench) { b.cutOn = protocol.CmdDeviceRunningSet }},
	} {
		t.Run(name, func(t *testing.T) {
			b := &bench{}
			p := newBench(t, b)
			open(t, p, source(map[string]any{"keep_dut_power": c.keep}))
			if c.before != nil {
				b.set(func() { c.before(b) })
			}
			capt, err := start(p, 50*time.Millisecond)
			if err == nil {
				if c.after != nil {
					b.set(func() { c.after(b) })
				}
				err = capt.Wait()
			}
			on, mv := b.state()
			if on {
				t.Error("the power is on")
			}
			if name == "power-off cut after a byte" {
				if err != nil {
					t.Errorf("the power-off worked in the end: %v", err)
				}
				return
			}
			if len(mv) > 1 && name != "power-on cut after a byte" {
				t.Errorf("switched on again: %v mV", mv)
			}
			if err == nil || !strings.Contains(err.Error(), "the DUT power was switched off") {
				t.Errorf("error: %v", err)
			}
		})
	}
}

// A power-on whose write hangs may arrive at any time. Nothing is sent after
// it, the state is unknown, and the next use switches the supply off first.
func TestLatePowerOnIsNotReportedAsOff(t *testing.T) {
	b := &bench{lateOn: protocol.CmdDeviceRunningSet}
	p := newBench(t, b)
	p.writeTimeout = 100 * time.Millisecond
	open(t, p, source(nil))
	_, err := start(p, time.Second)
	if err == nil || !strings.Contains(err.Error(), "MAY STILL BE ON") {
		t.Fatalf("error: %v", err)
	}
	if len(b.opened) != 1 {
		t.Errorf("reconnected while a write was hanging: %v", b.opened)
	}
	if err := call(p, "get_metadata", nil); err == nil || !strings.Contains(err.Error(), "MAY STILL BE ON") {
		t.Errorf("a call while the write hangs: %v", err)
	}
	close(b.release)
	for i := 0; ; i++ {
		if on, _ := b.state(); on {
			break
		} else if i > 1000 {
			t.Fatal("the late write did not arrive")
		}
		time.Sleep(time.Millisecond)
	}
	if err := call(p, "get_metadata", nil); err != nil {
		t.Fatal(err)
	}
	if on, _ := b.state(); on {
		t.Error("the next call left the supply on")
	}
}

// One deadline covers everything, also an open that never returns.
func TestSwitchOffIsBounded(t *testing.T) {
	b := &bench{failOn: protocol.CmdAverageStart}
	p := newBench(t, b)
	p.offTimeout = 300 * time.Millisecond
	open(t, p, source(nil))
	b.set(func() { b.hangOpen = true })
	t0 := time.Now()
	_, err := start(p, time.Second)
	if err == nil || !strings.Contains(err.Error(), "MAY STILL BE ON") {
		t.Errorf("error: %v", err)
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Errorf("took %v", d)
	}
}

// After a USB reset the PPK2 has another port: it is found by its serial
// number, not by the configured port.
func TestSwitchOffFollowsTheDevice(t *testing.T) {
	b := &bench{}
	p := newBench(t, b)
	open(t, p, source(map[string]any{"port": "/dev/ttyACM0"}))
	c, err := start(p, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	b.set(func() { b.failRead, b.port = true, "/dev/ttyACM7" })
	if err := c.Wait(); err == nil || !strings.Contains(err.Error(), "was switched off") {
		t.Errorf("error: %v", err)
	}
	if on, _ := b.state(); on {
		t.Error("still on")
	}
}

// While the state is unknown every use, a transient call too, first switches
// off, and fails if it cannot.
func TestUnknownSupplyBlocksOtherUse(t *testing.T) {
	b := &bench{failOn: protocol.CmdAverageStart}
	p := newBench(t, b)
	p.offTimeout = 100 * time.Millisecond
	open(t, p, source(nil))
	b.set(func() { b.noOpen = true })
	if _, err := start(p, time.Second); err == nil || !strings.Contains(err.Error(), "MAY STILL BE ON") {
		t.Fatalf("error: %v", err)
	}
	if err := p.CloseDevice(context.Background(), devA); err == nil {
		t.Error("close hides the unknown supply")
	}
	for name, err := range map[string]error{"open": p.OpenDevice(context.Background(), devA, nil), "invoke": call(p, "get_metadata", nil),
		"power on": call(p, "set_dut_power", map[string]any{"on": true})} {
		if err == nil || !strings.Contains(err.Error(), "MAY STILL BE ON") {
			t.Errorf("%s: %v", name, err)
		}
	}
	b.set(func() { b.noOpen = false })
	p.offTimeout = powerOffTimeout
	if err := call(p, "set_dut_power", map[string]any{"on": true}); err != nil {
		t.Fatal(err)
	}
	if on, mv := b.state(); !on || len(mv) != 2 {
		t.Errorf("on=%v %v", on, mv)
	}
	// The recovery is over: nothing switches this deliberate power-on off.
	open(t, p, nil)
	if on, _ := b.state(); !on {
		t.Error("a later open switched the supply off")
	}
}

// keep_dut_power is a wish of the capture's owner. A start that was given up
// has none.
func TestKeepNeedsAnOwner(t *testing.T) {
	for name, c := range map[string]struct {
		cause error
		on    bool
	}{"stopped": {pluginsdk.ErrStopped, true}, "abandoned": {errors.New("sibling failed"), false}} {
		b := &bench{}
		p := newBench(t, b)
		open(t, p, source(map[string]any{"keep_dut_power": true}))
		ctx, cancel := context.WithCancelCause(context.Background())
		capt, err := startCtx(ctx, p, 0)
		if err != nil {
			t.Fatal(err)
		}
		cancel(c.cause)
		if err := capt.Wait(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if on, _ := b.state(); on != c.on {
			t.Errorf("%s: on = %v", name, on)
		}
	}
}

func TestCancelledStartDoesNotPowerOn(t *testing.T) {
	b := &bench{}
	p := newBench(t, b)
	open(t, p, source(nil))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := startCtx(ctx, p, time.Second); err == nil {
		t.Error("started")
	}
	if _, mv := b.state(); len(mv) != 0 {
		t.Errorf("powered at %v", mv)
	}
}

// An explicit power-on that fails is undone like one of a capture.
func TestFailedSetDUTPowerSwitchesOff(t *testing.T) {
	for _, opened := range []bool{false, true} {
		b := &bench{cutOn: protocol.CmdDeviceRunningSet}
		p := newBench(t, b)
		if opened {
			open(t, p, nil)
		}
		if err := call(p, "set_dut_power", map[string]any{"on": true}); err == nil || !strings.Contains(err.Error(), "the DUT power was switched off") {
			t.Errorf("open=%v: %v", opened, err)
		}
		if on, _ := b.state(); on {
			t.Errorf("open=%v: still on", opened)
		}
	}
}

// The port name moves to another PPK2 between the listing and the open: no
// command may reach that one.
func TestPortThatMovedDuringTheOpen(t *testing.T) {
	b := &bench{}
	p := newBench(t, b)
	inner := p.open
	p.open = func(name string) (usbserial.Port, error) {
		port, err := inner(name)
		b.set(func() { b.port = "/dev/ttyACM9" })
		return port, err
	}
	if err := p.OpenDevice(context.Background(), devA, nil); err == nil {
		t.Error("opened")
	}
	if b.lastCmd != 0 || len(b.rx) != 0 {
		t.Error("a command was sent")
	}
}

// A device that never stops sending must not hold up the start or the end.
func TestDrainIsBounded(t *testing.T) {
	b := &bench{neverStop: true}
	p := newBench(t, b)
	open(t, p, source(nil))
	done := make(chan error, 1)
	go func() {
		c, err := start(p, 5*time.Millisecond)
		if err == nil {
			err = c.Wait()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the capture did not end")
	}
	if on, _ := b.state(); on {
		t.Error("the supply is still on")
	}
}

// What limits a measurement is in the result, not only in the documentation.
func TestResultNamesTheLimits(t *testing.T) {
	b := &bench{}
	p := newBench(t, b)
	open(t, p, source(nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := startCtx(ctx, p, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := call(p, "set_voltage", map[string]any{"mv": 2500.0}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	cancel()
	_ = c.Wait()
	res := c.Result()
	all := strings.Join(res.GetWarnings(), "\n")
	for _, want := range []string{"not calibrated", "GS0-GS4", "from 1800 to 2500 mV", "lost samples cannot be seen"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in:\n%s", want, all)
		}
	}
	if v := c.(*capture).dec.VddMV; v != 2500 {
		t.Errorf("the calibration still uses %g mV", v)
	}
	if res.GetClock().GetAssumedDriftPpm() != pluginsdk.AssumedDriftPPM || !strings.Contains(res.GetClock().GetNote(), "assumed") {
		t.Errorf("clock: %v", res.GetClock())
	}
}
