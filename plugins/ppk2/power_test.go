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

	"github.com/faronov/hwlab/internal/usbserial"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/ppk2/protocol"
)

// bench is a PPK2 behind ports that can fail. It decodes the command bytes, so
// a truncated command shows as a wrong or missing one.
type bench struct {
	mu        sync.Mutex
	rx        []byte
	cmds      [][]byte
	mv        int
	power     bool
	powerMV   []int // the regulator setting at every power-on
	streaming bool
	opened    []string

	maxWrite  int           // bytes accepted per write, 0: all
	failOn    byte          // the port dies when this command arrives
	failRead  bool          // the port dies on the next read while streaming
	dead      bool          // every open port is dead
	noReopen  bool          // no new port can be opened
	hangOn    byte          // a write of this command never returns
	neverStop bool          // ignores AVERAGE_STOP
	hang      chan struct{} // closed at the end of the test
}

type benchPort struct {
	b    *bench
	dead bool
}

var cmdLen = map[byte]int{protocol.CmdRegulatorSet: 3, protocol.CmdDeviceRunningSet: 2, protocol.CmdSetPowerMode: 2}

func (p *benchPort) Write(b []byte) (int, error) {
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	if p.dead || p.b.dead {
		return 0, io.ErrClosedPipe
	}
	if p.b.hangOn != 0 && b[0] == p.b.hangOn {
		p.b.mu.Unlock()
		<-p.b.hang
		p.b.mu.Lock()
		return 0, io.ErrClosedPipe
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
		cmd := append([]byte(nil), p.b.rx[:n]...)
		p.b.rx = p.b.rx[n:]
		if cmd[0] == p.b.failOn {
			p.dead, p.b.failOn = true, 0
			return 0, io.ErrClosedPipe
		}
		p.b.exec(cmd)
	}
	return len(b), nil
}

func (b *bench) exec(cmd []byte) {
	b.cmds = append(b.cmds, cmd)
	switch cmd[0] {
	case protocol.CmdRegulatorSet:
		b.mv = int(cmd[1])*256 + int(cmd[2])
	case protocol.CmdDeviceRunningSet:
		b.power = cmd[1] == 1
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
	case p.dead || p.b.dead:
		return 0, io.ErrClosedPipe
	case len(p.b.cmds) > 0 && p.b.cmds[len(p.b.cmds)-1][0] == protocol.CmdGetMetaData:
		p.b.cmds = append(p.b.cmds, []byte{0}) // answered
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

func (b *bench) state() (power bool, mv []int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.power, append([]int(nil), b.powerMV...)
}

const devA, devB = "SERIAL-A", "SERIAL-B"

func newBench(t *testing.T, b *bench) *Plugin {
	t.Helper()
	b.hang = make(chan struct{})
	t.Cleanup(func() { close(b.hang) })
	list := func() ([]usbserial.Info, error) {
		return []usbserial.Info{
			{Name: "/dev/ttyACM0", VID: VID, PID: PID, SerialNumber: devA},
			{Name: "/dev/ttyACM1", VID: VID, PID: PID, SerialNumber: devB},
		}, nil
	}
	p := NewWith(list, func(name string) (usbserial.Port, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.opened = append(b.opened, name)
		if b.noReopen && len(b.opened) > 1 {
			return nil, errors.New("no such port")
		}
		return &benchPort{b: b}, nil
	})
	p.offTimeout = 100 * time.Millisecond
	if b.hangOn != 0 {
		p.writeTimeout = 200 * time.Millisecond
	}
	return p
}

func source(extra map[string]any) map[string]any {
	cfg := map[string]any{"mode": "source", "supply_mv": 1800.0}
	for k, v := range extra {
		cfg[k] = v
	}
	return cfg
}

func start(p *Plugin, d time.Duration) (pluginsdk.Capture, error) {
	c, _, err := p.StartCapture(context.Background(), pluginsdk.CaptureRequest{DeviceID: devA, Duration: d, Clock: pluginsdk.NewClock(0)}, pluginsdk.NewTestSink(4096))
	return c, err
}

// Source mode is recognised in every spelling, never assumes a voltage and
// names its effects.
func TestPrepareConfigNamesTheEffect(t *testing.T) {
	p := newBench(t, &bench{})
	ctx := context.Background()
	for _, mode := range []string{"source", "SOURCE", " Source_Meter ", "src", "source_mode"} {
		if _, err := p.PrepareConfig(ctx, devA, map[string]any{"mode": mode}); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "supply_mv") {
			t.Errorf("mode %q without a voltage: %v", mode, err)
		}
		pc, err := p.PrepareConfig(ctx, devA, map[string]any{"mode": mode, "supply_mv": 1800.0, "keep_dut_power": true})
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
		if pc, err := p.PrepareConfig(ctx, devA, cfg); err != nil || len(pc.Dangers) != 0 {
			t.Errorf("%v must be harmless: %v %v", cfg, pc, err)
		}
	}
	for _, cfg := range []map[string]any{{"mode": 1.0}, source(map[string]any{"dut_power": "false"}), source(map[string]any{"keep_dut_power": 1.0}), {"port": 3.0}} {
		if _, err := p.PrepareConfig(ctx, devA, cfg); status.Code(err) != codes.InvalidArgument {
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
		if _, err := p.PrepareConfig(context.Background(), devA, cfg); status.Code(err) != codes.InvalidArgument {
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
	if err := p.OpenDevice(context.Background(), devA, source(nil)); err != nil {
		t.Fatal(err)
	}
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

// Whatever fails after the power-on, the supply is switched off, if necessary
// over a new connection, and the error says so.
func TestFailureAfterPowerOnSwitchesOff(t *testing.T) {
	cases := map[string]struct {
		b    *bench
		keep bool
	}{
		"start command fails":           {b: &bench{failOn: protocol.CmdAverageStart}},
		"read fails":                    {b: &bench{failRead: true}},
		"read fails, power to be kept":  {b: &bench{failRead: true}, keep: true},
		"start command never returns":   {b: &bench{hangOn: protocol.CmdAverageStart}},
		"stop fails, power to be kept":  {b: &bench{}, keep: true},
		"power-off itself never leaves": {b: &bench{}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p := newBench(t, c.b)
			if err := p.OpenDevice(context.Background(), devA, source(map[string]any{"keep_dut_power": c.keep})); err != nil {
				t.Fatal(err)
			}
			if name == "start command fails" { // the retry fails as well
				open := p.open
				p.open = func(n string) (usbserial.Port, error) {
					port, err := open(n)
					c.b.mu.Lock()
					c.b.failOn = protocol.CmdAverageStart
					c.b.mu.Unlock()
					return port, err
				}
			}
			capt, err := start(p, 50*time.Millisecond)
			if err == nil {
				c.b.mu.Lock()
				switch name {
				case "stop fails, power to be kept":
					c.b.failOn = protocol.CmdAverageStop
				case "power-off itself never leaves":
					c.b.failOn = protocol.CmdDeviceRunningSet
				}
				c.b.mu.Unlock()
				err = capt.Wait()
				if res := capt.Result(); err == nil || res.GetError() != err.Error() {
					t.Fatalf("result error %q, wait error %v", res.GetError(), err)
				}
			}
			on, mv := c.b.state()
			if on || len(mv) == 0 {
				t.Errorf("power on: %v (powered at %v)", on, mv)
			}
			if err == nil || !strings.Contains(err.Error(), "the DUT power was switched off") {
				t.Errorf("error does not report the power state: %v", err)
			}
		})
	}
}

// When the supply cannot be reached the error warns, in bounded time, and the
// next connection switches it off before anything else.
func TestUnreachableSupplyIsReportedAndSwitchedOffLater(t *testing.T) {
	b := &bench{failOn: protocol.CmdAverageStart, noReopen: true}
	p := newBench(t, b)
	ctx := context.Background()
	if err := p.OpenDevice(ctx, devA, source(nil)); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	_, err := start(p, time.Second)
	if err == nil || !strings.Contains(err.Error(), "MAY STILL BE ON") {
		t.Fatalf("error does not warn: %v", err)
	}
	if d := time.Since(t0); d > 3*time.Second {
		t.Errorf("the rollback took %v", d)
	}
	if on, _ := b.state(); !on {
		t.Fatal("the test needs a supply that is still on")
	}
	if err := p.CloseDevice(ctx, devA); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.noReopen = false
	b.mu.Unlock()
	if err := p.OpenDevice(ctx, devA, nil); err != nil {
		t.Fatal(err)
	}
	if on, _ := b.state(); on {
		t.Error("the next connection left the supply on")
	}
}

// A device that never stops sending must not hold up the start or the end.
func TestDrainIsBounded(t *testing.T) {
	b := &bench{neverStop: true}
	p := newBench(t, b)
	if err := p.OpenDevice(context.Background(), devA, source(nil)); err != nil {
		t.Fatal(err)
	}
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
