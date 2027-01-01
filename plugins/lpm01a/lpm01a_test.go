package lpm01a

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/usbserial"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/lpm01a/protocol"
	"github.com/faronov/hwlab/plugins/lpm01a/sim"
)

const dev, other = "BOARD-A", "OTHER-STM32"

// mute is another STM32 device with the same USB id. It records what it gets.
type mute struct{ got []byte }

func (m *mute) Write(b []byte) (int, error)        { m.got = append(m.got, b...); return len(b), nil }
func (m *mute) Read([]byte) (int, error)           { time.Sleep(time.Millisecond); return 0, nil }
func (m *mute) SetReadTimeout(time.Duration) error { return nil }
func (m *mute) Close() error                       { return nil }

func bench(t *testing.T) (*Plugin, *sim.Board, *mute) {
	t.Helper()
	b, m := sim.New(), &mute{}
	p := NewWith(func() ([]usbserial.Info, error) {
		return []usbserial.Info{
			{Name: "/dev/a", VID: "0483", PID: "5740", SerialNumber: dev},
			{Name: "/dev/b", VID: "0483", PID: "5740", SerialNumber: other},
			{Name: "/dev/c", VID: "1915", PID: "c00a", SerialNumber: "PPK2"},
		}, nil
	}, func(name string) (usbserial.Port, error) {
		switch name {
		case "/dev/a":
			return b.Open()
		case "/dev/b":
			return m, nil
		}
		return nil, io.ErrUnexpectedEOF
	})
	p.t = timing{write: 200 * time.Millisecond, answer: 300 * time.Millisecond, more: 100 * time.Millisecond,
		off: 3 * time.Second, stop: 500 * time.Millisecond, stall: 300 * time.Millisecond}
	return p, b, m
}

func powered(mv float64, extra map[string]any) map[string]any {
	cfg := map[string]any{"supply_mv": mv, "sample_rate_hz": 100_000.0}
	for k, v := range extra {
		cfg[k] = v
	}
	return cfg
}

func openDev(t *testing.T, p *Plugin, cfg map[string]any) {
	t.Helper()
	if err := p.OpenDevice(context.Background(), dev, cfg); err != nil {
		t.Fatal(err)
	}
}

type result struct {
	err    error
	res    *pluginv1.StopCaptureResponse
	events []*pluginv1.Event
}

func (r result) warnings() string { return strings.Join(r.res.GetWarnings(), "\n") }

func capture1(t *testing.T, ctx context.Context, p *Plugin, d time.Duration) result {
	t.Helper()
	sink := pluginsdk.NewTestSink(4096)
	c, _, err := p.StartCapture(ctx, pluginsdk.CaptureRequest{DeviceID: dev, Duration: d, Clock: pluginsdk.NewClock(0)}, sink)
	if err != nil {
		return result{err: err}
	}
	err = c.Wait()
	return result{err, c.Result(), sink.Drain()}
}

func call(p *Plugin, id, method string, args map[string]any) (map[string]any, error) {
	capability := pluginv1.CapPowerSource
	if method == "info" || method == "measure_static" {
		capability = pluginv1.CapPowerMeasurement
	}
	s, err := structpb.NewStruct(args)
	if err != nil {
		return nil, err
	}
	r, err := p.Invoke(context.Background(), &pluginv1.InvokeRequest{DeviceId: id, Capability: capability, Method: method, Args: s})
	return r.GetResult().AsMap(), err
}

func wantOff(t *testing.T, b *sim.Board, at ...int) {
	t.Helper()
	if on, mv := b.Output(); on || !slices.Equal(mv, at) {
		t.Errorf("on = %v, powered at %v mV, want off and %v", on, mv, at)
	}
}

// Whatever size the serial reads have, every sample arrives once, with its time.
func TestCapture(t *testing.T) {
	for _, maxRead := range []int{0, 7} {
		p, b, _ := bench(t)
		b.MaxRead = maxRead
		rate, n := 100_000.0, 20_000
		if maxRead > 0 { // the model answers at most one read per millisecond
			rate, n = 1000, 200
		}
		b.Load = func(i int) float64 { return float64(1+i%3) * 1e-3 }
		openDev(t, p, powered(1800, map[string]any{"sample_rate_hz": rate}))
		r := capture1(t, context.Background(), p, 200*time.Millisecond)
		if r.err != nil {
			t.Fatal(r.err)
		}
		if w := r.warnings(); w != "" {
			t.Errorf("read size %d: warnings: %s", maxRead, w)
		}
		next, i := r.events[0].GetTimestampNs(), 0
		for _, ev := range r.events {
			pb := ev.GetPower()
			if ev.GetTimestampNs() != next || pb.GetSamplePeriodNs() != int64(1e9/rate) {
				t.Fatalf("sample %d at %d ns, want %d; period %d", i, ev.GetTimestampNs(), next, pb.GetSamplePeriodNs())
			}
			for _, na := range pb.GetCurrentNa() {
				if want := int32(1+i%3) * 1_000_000; na < want-want/500 || na > want+want/500 { // 4.4.2: 0.2 %
					t.Fatalf("sample %d: %d nA, want %d", i, na, want)
				}
				i++
			}
			next += int64(len(pb.GetCurrentNa())) * pb.GetSamplePeriodNs()
		}
		if i != n || r.res.GetStats().GetSamples() != uint64(n) {
			t.Errorf("%d samples, stats %v, want %d", i, r.res.GetStats(), n)
		}
		ci := r.res.GetClock()
		if !ci.GetErrorMinBounded() || !ci.GetErrorMaxBounded() || ci.GetErrorMinNs() > ci.GetErrorMaxNs() {
			t.Errorf("clock: %v", ci)
		}
		wantOff(t, b, 1800)
		if b.Running() {
			t.Error("the acquisition still runs")
		}
	}
}

// Without the voltage setting a capture leaves the output alone: off stays off,
// although a board by default powers the target at "start", and on stays on.
func TestCaptureLeavesTheSupplyAlone(t *testing.T) {
	p, b, _ := bench(t)
	openDev(t, p, nil)
	r := capture1(t, context.Background(), p, 20*time.Millisecond)
	if r.err != nil || !strings.Contains(r.warnings(), "output is off") {
		t.Errorf("%v %q", r.err, r.warnings())
	}
	wantOff(t, b)
	if err := p.CloseDevice(context.Background(), dev); err != nil {
		t.Fatal(err)
	}
	if _, err := call(p, dev, "set_dut_power", map[string]any{"on": true, "mv": 2500.0}); err != nil {
		t.Fatal(err)
	}
	openDev(t, p, nil)
	if r := capture1(t, context.Background(), p, 20*time.Millisecond); r.err != nil {
		t.Error(r.err)
	}
	if err := p.CloseDevice(context.Background(), dev); err != nil {
		t.Fatal(err)
	}
	if on, mv := b.Output(); !on || !slices.Equal(mv, []int{2500}) {
		t.Errorf("on = %v %v: the supply was not switched on by this run", on, mv)
	}
}

// What goes wrong before the power-on leaves the target without power.
func TestNoPowerWithoutAConfirmedSetup(t *testing.T) {
	for name, c := range map[string]struct {
		f    sim.Faults
		want string
	}{
		"rate refused":             {sim.Faults{Refuse: map[string]string{"freq 100000": "out of range"}}, `refused "freq 100000": 100000 out of range`},
		"voltage refused":          {sim.Faults{Refuse: map[string]string{"volt 1800-3": "no"}}, "volt 1800-3"},
		"voltage without effect":   {sim.Faults{VoltageStuck: true}, "asked for 1800 mV and reports 3300 mV"},
		"no answer":                {sim.Faults{Silent: map[string]bool{"acqmode dyn": true}}, `no answer to "acqmode dyn"`},
		"unplugged in the setup":   {sim.Faults{UnplugOn: "format bin_hexa"}, "serial"},
		"power-off mode is broken": {sim.Faults{Refuse: map[string]string{"pwrend off": "no"}}, "pwrend off"},
	} {
		p, b, _ := bench(t)
		openDev(t, p, powered(1800, nil))
		b.Set(c.f)
		if r := capture1(t, context.Background(), p, 20*time.Millisecond); r.err == nil || !strings.Contains(r.err.Error(), c.want) && name != "unplugged in the setup" {
			t.Errorf("%s: %v", name, r.err)
		}
		if on, mv := b.Output(); on || len(mv) != 0 {
			t.Errorf("%s: powered at %v", name, mv)
		}
	}
}

// A command that powers the target and gets no answer, or a refusal, is undone.
func TestFailedStartSwitchesOff(t *testing.T) {
	for name, f := range map[string]sim.Faults{
		"start not answered": {Silent: map[string]bool{"start": true}},
		"start refused":      {Refuse: map[string]string{"start": "busy"}},
		"mode not answered":  {Silent: map[string]bool{"pwr auto status": true}},
	} {
		p, b, _ := bench(t)
		openDev(t, p, powered(1800, nil))
		b.Set(f)
		if r := capture1(t, context.Background(), p, time.Second); r.err == nil || !strings.Contains(r.err.Error(), "the target supply was switched off") {
			t.Errorf("%s: %v", name, r.err)
		}
		if on, _ := b.Output(); on || b.Running() {
			t.Errorf("%s: on %v, running %v", name, on, b.Running())
		}
	}
}

// lateWriter holds back the write that arms the supply until release.
type lateWriter struct {
	usbserial.Port
	release chan struct{}
}

func (w *lateWriter) Write(b []byte) (int, error) {
	if strings.HasPrefix(string(b), "pwr auto") {
		<-w.release
	}
	return w.Port.Write(b)
}

// A write that hangs may still arrive after a later "pwr off", so the supply is
// not called off while it does, and the next use switches it off.
func TestHangingWrite(t *testing.T) {
	p, b, _ := bench(t)
	p.t.off = 500 * time.Millisecond
	release, open := make(chan struct{}), p.open
	p.open = func(name string) (usbserial.Port, error) {
		port, err := open(name)
		return &lateWriter{port, release}, err
	}
	openDev(t, p, powered(1800, nil))
	if r := capture1(t, context.Background(), p, time.Second); r.err == nil || !strings.Contains(r.err.Error(), "MAY STILL BE ON") {
		t.Errorf("%v", r.err)
	}
	if log := b.Log(); slices.Contains(log, protocol.CmdPowerOff) {
		t.Errorf("sent past the hanging write: %q", log)
	}
	close(release)
	p.t.off = 3 * time.Second
	if err := p.CloseDevice(context.Background(), dev); err != nil {
		t.Error(err)
	}
	if log := b.Log(); !slices.Contains(log, protocol.CmdPowerOff) {
		t.Errorf("not switched off: %q", log)
	}
}

// The board ends an acquisition by itself. Over-current looks like a normal end
// in the stream. The run fails, keeps its samples, says why and leaves no power.
func TestAcquisitionEndedByTheBoard(t *testing.T) {
	for want, f := range map[string]sim.Faults{
		"over-current: the target":    {OvercurrentAt: 5000},
		"its USB buffer overflowed":   {OverflowAt: 5000},
		"its data does not say which": {OverflowAt: 5000, Refuse: map[string]string{"status": "?"}},
	} {
		p, b, _ := bench(t)
		openDev(t, p, powered(3000, map[string]any{"keep_dut_power": true}))
		if strings.Contains(want, "which") { // refuse only after the start
			time.AfterFunc(0, func() {
				for !b.Running() {
					time.Sleep(time.Millisecond)
				}
				b.Set(f)
			})
		} else {
			b.Set(f)
		}
		r := capture1(t, context.Background(), p, 10*time.Second)
		if r.err == nil || !strings.Contains(r.err.Error(), want) || !strings.Contains(r.err.Error(), "after 5000 samples") || !strings.Contains(r.err.Error(), "switched off") {
			t.Errorf("%s: %v", want, r.err)
		}
		if r.res.GetStats().GetSamples() != 5000 {
			t.Errorf("%s: kept %v", want, r.res.GetStats())
		}
		wantOff(t, b, 3000)
	}
}

// Unplugged in mid capture: what had arrived is kept, the state of the supply is
// called unknown, and nothing is done with the board before it is off.
func TestUnplugDuringCapture(t *testing.T) {
	p, b, _ := bench(t)
	p.t.off = 500 * time.Millisecond
	openDev(t, p, powered(1800, nil))
	b.Set(sim.Faults{UnplugAfter: 3000})
	r := capture1(t, context.Background(), p, 10*time.Second)
	if r.err == nil || !strings.Contains(r.err.Error(), "connection to the board lost") || !strings.Contains(r.err.Error(), "MAY STILL BE ON") {
		t.Fatalf("%v", r.err)
	}
	if n := r.res.GetStats().GetSamples(); n == 0 || n > 3000 {
		t.Errorf("kept %d samples", n)
	}
	if err := p.CloseDevice(context.Background(), dev); status.Code(err) != codes.Unavailable {
		t.Errorf("close hides the unknown supply: %v", err)
	}
	p.t.off = 3 * time.Second
	b.Set(sim.Faults{})
	b.Replug()
	before := len(b.Log())
	if _, err := call(p, dev, "get_output", nil); err != nil {
		t.Fatal(err)
	}
	log := b.Log()[before:]
	if off, get := slices.Index(log, protocol.CmdPowerOff), slices.Index(log, protocol.CmdGetVoltage); off < 0 || get < off {
		t.Errorf("commands after the replug: %q", log)
	}
	if err := p.CloseDevice(context.Background(), dev); err != nil {
		t.Error(err)
	}
}

// Stopping during the stream: no sample is lost or made up by the text that the
// board may answer, and an ignored "stop" does not hang the end.
func TestStopDuringTheStream(t *testing.T) {
	for name, f := range map[string]sim.Faults{"binary end": {}, "text answer": {AsciiAckStop: true}, "ignored": {IgnoreStop: true}} {
		p, b, _ := bench(t)
		b.Load = func(int) float64 { return 1e-3 }
		openDev(t, p, powered(1800, nil))
		b.Set(f)
		ctx, cancel := context.WithCancelCause(context.Background())
		go func() {
			for !b.Running() {
				time.Sleep(time.Millisecond)
			}
			time.Sleep(50 * time.Millisecond) // the start is delivered
			cancel(pluginsdk.ErrStopped)
		}()
		r := capture1(t, ctx, p, 0)
		if r.err != nil {
			t.Errorf("%s: %v", name, r.err)
		}
		if w := r.warnings(); (w != "") != (name == "ignored") {
			t.Errorf("%s: warnings %q", name, w)
		}
		for _, ev := range r.events {
			for _, na := range ev.GetPower().GetCurrentNa() {
				if na < 990_000 || na > 1_010_000 {
					t.Fatalf("%s: %d nA", name, na)
				}
			}
		}
		if on, _ := b.Output(); on {
			t.Errorf("%s: still on", name)
		}
	}
}

// Data the board lost leaves a hole in the time axis and a warning; an error
// message in the stream is passed on.
func TestLostDataAndMessages(t *testing.T) {
	p, b, _ := bench(t)
	openDev(t, p, powered(1800, nil))
	b.Set(sim.Faults{DropAt: 3100, Drop: 700, VoltageDropAt: 6000})
	r := capture1(t, context.Background(), p, 100*time.Millisecond)
	if r.err != nil {
		t.Fatal(r.err)
	}
	for _, want := range []string{"data lost at 1 places, about 700 samples", `"voltage drop"`} {
		if !strings.Contains(r.warnings(), want) {
			t.Errorf("no %q in %q", want, r.warnings())
		}
	}
	var hole int64
	for i, ev := range r.events[1:] {
		prev := r.events[i]
		hole += ev.GetTimestampNs() - prev.GetTimestampNs() - int64(len(prev.GetPower().GetCurrentNa()))*10_000
	}
	if hole != 700*10_000 || r.res.GetStats().GetSamples() != 9300 {
		t.Errorf("hole of %d ns, %v", hole, r.res.GetStats())
	}
}

// A stream that is silent or does not follow the format is an error.
func TestBrokenStream(t *testing.T) {
	p, b, _ := bench(t)
	openDev(t, p, powered(1800, nil))
	b.Set(sim.Faults{GarbageAt: 2000})
	if r := capture1(t, context.Background(), p, time.Second); !errors.Is(r.err, protocol.ErrFraming) || r.res.GetStats().GetSamples() != 2000 {
		t.Errorf("%v %v", r.err, r.res.GetStats())
	}
	wantOff(t, b, 1800)
}

// keep_dut_power needs somebody who wants it: a start that was given up, or a
// core that is gone, leaves the target without power.
func TestKeepNeedsAnOwner(t *testing.T) {
	for name, c := range map[string]struct {
		cause error
		on    bool
	}{"stopped": {pluginsdk.ErrStopped, true}, "core gone": {errors.New("abandoned"), false}} {
		p, b, _ := bench(t)
		openDev(t, p, powered(1800, map[string]any{"keep_dut_power": true}))
		ctx, cancel := context.WithCancelCause(context.Background())
		go func() {
			for !b.Running() {
				time.Sleep(time.Millisecond)
			}
			time.Sleep(50 * time.Millisecond) // the start is delivered
			cancel(c.cause)
		}()
		if r := capture1(t, ctx, p, 0); r.err != nil {
			t.Errorf("%s: %v", name, r.err)
		}
		if err := p.CloseDevice(context.Background(), dev); err != nil {
			t.Error(err)
		}
		if on, _ := b.Output(); on != c.on {
			t.Errorf("%s: on = %v", name, on)
		}
	}
}

// A supply switched on in a run goes off with the device; a single call has no
// run that could end.
func TestSetDUTPower(t *testing.T) {
	on := map[string]any{"on": true, "mv": 1800.0}
	p, b, _ := bench(t)
	for _, args := range []map[string]any{{"on": true}, {"on": true, "mv": 3301.0}, {"on": true, "mv": 1799.0}, {"mv": 1800.0}} {
		if _, err := call(p, dev, "set_dut_power", args); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%v: %v", args, err)
		}
	}
	if len(b.Log()) != 0 {
		t.Errorf("sent %q", b.Log())
	}
	if res, err := call(p, dev, "set_dut_power", on); err != nil || res["verified"] != true {
		t.Fatalf("%v %v", res, err)
	}
	if isOn, mv := b.Output(); !isOn || !slices.Equal(mv, []int{1800}) {
		t.Errorf("%v %v", isOn, mv)
	}
	if res, err := call(p, dev, "measure_static", nil); err != nil || res["current_na"].(float64) < 1233.9 || res["current_na"].(float64) > 1234.1 {
		t.Errorf("static: %v %v", res, err)
	}
	if _, err := call(p, dev, "set_dut_power", map[string]any{"on": false}); err != nil {
		t.Fatal(err)
	}
	wantOff(t, b, 1800)
	if _, err := call(p, dev, "measure_static", nil); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("static with the output off: %v", err)
	}
	for _, keep := range []bool{false, true} {
		openDev(t, p, map[string]any{"keep_dut_power": keep})
		if _, err := call(p, dev, "set_dut_power", on); err != nil {
			t.Fatal(err)
		}
		if err := p.CloseDevice(context.Background(), dev); err != nil {
			t.Fatal(err)
		}
		if isOn, _ := b.Output(); isOn != keep {
			t.Errorf("keep %v: on = %v after close", keep, isOn)
		}
	}
	// A new voltage that is not confirmed, with the target powered.
	b.Set(sim.Faults{VoltageStuck: true})
	if _, err := call(p, dev, "set_voltage", map[string]any{"mv": 3300.0}); err == nil || !strings.Contains(err.Error(), "switched off") {
		t.Errorf("unconfirmed voltage: %v", err)
	}
}

// Another device with the same USB id gets the identification and nothing else,
// and info asks nothing that could change the board.
func TestIdentification(t *testing.T) {
	p, b, m := bench(t)
	devs, err := p.ListDevices(context.Background())
	if err != nil || len(devs) != 2 || len(b.Log())+len(m.got) != 0 {
		t.Fatalf("%v %v", devs, err)
	}
	if _, err := call(p, other, "set_dut_power", map[string]any{"on": true, "mv": 1800.0}); err == nil || string(m.got) != "powershield\r\n" {
		t.Errorf("%v, sent %q", err, m.got)
	}
	res, err := call(p, dev, "info", nil)
	if err != nil || res["board_id"] != "111-222-333" || res["firmware"] != "1.0.6" || res["status"] != "ok" {
		t.Errorf("%v %v", res, err)
	}
	if want := []string{"powershield", "version", "status"}; !slices.Equal(b.Log(), want) {
		t.Errorf("sent %q, want %q", b.Log(), want)
	}
}

// The configuration names what it does to the target, and never assumes a
// voltage.
func TestPrepareConfig(t *testing.T) {
	const forCapture, forControl = pluginv1.ConfigUse_CONFIG_USE_CAPTURE, pluginv1.ConfigUse_CONFIG_USE_CONTROL
	p, _, _ := bench(t)
	for _, c := range []struct {
		cfg     map[string]any
		use     pluginv1.ConfigUse
		dangers string // "!": refused
	}{
		{nil, forCapture, ""},
		{map[string]any{"supply_mv": 1800.0}, forCapture, "supply_mv,dut_power"},
		{map[string]any{"supply_mv": 1800.0, "keep_dut_power": true}, forCapture, "supply_mv,dut_power,keep_dut_power"},
		{map[string]any{"keep_dut_power": true}, forControl, "keep_dut_power"},
		{map[string]any{"dut_power": true}, forCapture, "!"},
		{map[string]any{"supply_mv": 1800.0, "dut_power": false}, forCapture, "!"},
		{map[string]any{"supply_mv": 3600.0}, forCapture, "!"},
		{map[string]any{"suply_mv": 1800.0}, forCapture, "!"},
		{map[string]any{"sample_rate_hz": 25_000.0}, forCapture, "!"},
		{map[string]any{"supply_mv": 1800.0}, forControl, "!"},
	} {
		pc, err := p.PrepareConfig(context.Background(), dev, c.cfg, c.use)
		if c.dangers == "!" {
			if status.Code(err) != codes.InvalidArgument {
				t.Errorf("%v: %v", c.cfg, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%v: %v", c.cfg, err)
			continue
		}
		var keys []string
		for _, d := range pc.Dangers {
			keys = append(keys, d.GetKey())
		}
		if strings.Join(keys, ",") != c.dangers {
			t.Errorf("%v: dangers %v, want %s", c.cfg, keys, c.dangers)
		}
		if again, err := p.PrepareConfig(context.Background(), dev, pc.Config, c.use); err != nil || len(again.Dangers) != len(pc.Dangers) {
			t.Errorf("%v: prepared again: %v %v", c.cfg, again, err)
		}
	}
}
