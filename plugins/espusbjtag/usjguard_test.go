package espusbjtag

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/riscv"
	"github.com/faronov/hwlab/internal/usb"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

func TestUSJSystemAndSoCResetRefusedByDefault(t *testing.T) {
	r := newOps(t, allow)
	r.must(t, "DebugProbe", "chip_info", nil)
	dev := r.devs[len(r.devs)-1]
	outs := dev.BulkOuts()
	for _, a := range []map[string]any{nil, {"kind": "system"}, {"kind": "system", "halt": true}, {"kind": "system", ArgAllowUSJWedge: false}} {
		r.fail(t, codes.FailedPrecondition, USJResetRefused, "DebugProbe", "reset", a)
	}
	if dev.BulkOuts() != outs {
		t.Fatal("a refused system reset talked to the device")
	}
	r.fail(t, codes.FailedPrecondition, USJResetRefused, "DebugProbe", "reset", map[string]any{"kind": "soc", "confirm": "reset-soc"})
	r.fail(t, codes.InvalidArgument, ArgAllowUSJWedge, "DebugProbe", "reset", map[string]any{"kind": "system", ArgAllowUSJWedge: "yes"})
	_, err := r.call("DebugProbe", "reset", map[string]any{"kind": "system"})
	for _, want := range []string{"without a USB disconnect", "esprom FlashProgramming.reset mode=run", "power_cycle", "RESET button", ArgAllowUSJWedge + "=true"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal does not mention %q: %v", want, err)
		}
	}
	// The other permission gates still come first.
	newOps(t, nil).fail(t, codes.PermissionDenied, "allow_reset", "DebugProbe", "reset", map[string]any{"kind": "system", ArgAllowUSJWedge: true})
	// A hart reset only restarts the core; the override runs the system reset.
	if m := r.must(t, "DebugProbe", "reset", map[string]any{"kind": "hart", "halt": true}); m["reset_observed"] != true {
		t.Fatalf("%v", m)
	}
	if m := r.must(t, "DebugProbe", "reset", map[string]any{"kind": "system", "halt": true, ArgAllowUSJWedge: true}); m["reset_observed"] != true || m["halted"] != true {
		t.Fatalf("%v", m)
	}
}

func TestUSJFlashResetDefaultsToNone(t *testing.T) {
	f := newFlash(t)
	p := f.image(t, "app.bin", appImage(0x22))
	prog := func(extra map[string]any) map[string]any {
		a := map[string]any{"path": p, "address": float64(0x20000), "confirm": "program-flash", "backup": f.backup}
		for k, v := range extra {
			a[k] = v
		}
		return a
	}
	for _, rst := range []string{"run", "halt"} {
		f.fail(t, codes.FailedPrecondition, USJResetRefused, "FlashProgramming", "program", prog(map[string]any{"reset": rst}))
	}
	if f.fl.Erases+f.fl.Programs != 0 {
		t.Fatal("a refused reset=run program wrote flash")
	}
	m := f.must(t, "FlashProgramming", "program", prog(nil))
	if m["verified"] != true || m["reset"] != "none" || m["reset_result"] != nil || !strings.Contains(m["reset_note"].(string), "esprom FlashProgramming.reset mode=run") {
		t.Fatalf("%v", m)
	}
	f2 := newFlash(t)
	p2 := f2.image(t, "app.bin", appImage(0x22))
	m = f2.must(t, "FlashProgramming", "program", map[string]any{"path": p2, "address": float64(0x20000), "confirm": "program-flash", "backup": f2.backup, "reset": "halt", ArgAllowUSJWedge: true})
	if rr, _ := m["reset_result"].(map[string]any); m["reset"] != "halt" || rr["reset_observed"] != true || rr["halted"] != true {
		t.Fatalf("%v", m)
	}
	rest := map[string]any{"path": f.backup, "confirm": "restore-flash", "confirm_protected": "modify-protected-region", "reset": "run"}
	f.fail(t, codes.FailedPrecondition, USJResetRefused, "FlashProgramming", "restore", rest)
	delete(rest, "reset")
	if m := f.must(t, "FlashProgramming", "restore", rest); m["verified"] != true || m["reset"] != "none" || m["reset_note"] == nil {
		t.Fatalf("%v", m)
	}
}

// stallPort fails every IN transfer with a stall while it is "enumerated".
type stallPort struct {
	inErr  error
	calls  int
	closed int
}

func (p *stallPort) ControlIn(context.Context, uint8, uint8, uint16, uint16, int) ([]byte, error) {
	p.calls++
	return nil, p.inErr
}
func (p *stallPort) ControlOut(context.Context, uint8, uint8, uint16, uint16, []byte) error {
	p.calls++
	return nil
}
func (p *stallPort) BulkOut(_ context.Context, _ uint8, d []byte, _ time.Duration) (int, error) {
	p.calls++
	return len(d), nil
}
func (p *stallPort) BulkIn(context.Context, uint8, int, time.Duration) ([]byte, error) {
	p.calls++
	if p.inErr != nil {
		return nil, p.inErr
	}
	return []byte{0}, nil
}
func (p *stallPort) Describe() string       { return "stall" }
func (p *stallPort) DetachedDriver() string { return "" }
func (p *stallPort) Close() error           { p.closed++; return nil }

func TestGuardedPortTripsOnLongFailureRunOnly(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1000, 0)
	sp := &stallPort{inErr: usb.ErrStall}
	g := newGuardedPort(sp)
	g.now = func() time.Time { return now }
	// Many failures within the span (a re-enumeration in progress) do not trip.
	for i := 0; i < 3*wedgeFailures; i++ {
		if _, err := g.BulkOut(ctx, 2, []byte{1}, time.Second); err != nil {
			t.Fatal(err)
		}
		if _, err := g.BulkIn(ctx, 0x83, 1, time.Second); !errors.Is(err, usb.ErrStall) {
			t.Fatalf("%d: %v", i, err)
		}
	}
	now = now.Add(wedgeSpan)
	if _, err := g.BulkIn(ctx, 0x83, 1, time.Second); !errors.Is(err, errUSBWedged) || sp.closed != 1 {
		t.Fatalf("not tripped/closed: %v closed=%d", err, sp.closed)
	}
	calls := sp.calls
	if _, err := g.BulkOut(ctx, 2, []byte{1}, time.Second); !errors.Is(err, errUSBWedged) {
		t.Fatal(err)
	}
	if err := g.ControlOut(ctx, 0x40, 1, 0, 0, nil); !errors.Is(err, errUSBWedged) || sp.calls != calls {
		t.Fatalf("a tripped port still talks to the device: %v (%d calls)", err, sp.calls-calls)
	}
}

func TestGuardedPortResetsOnDataAndIgnoresDisconnect(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1000, 0)
	sp := &stallPort{inErr: usb.ErrTimeout}
	g := newGuardedPort(sp)
	g.now = func() time.Time { return now }
	for i := 0; i < wedgeFailures-1; i++ {
		_, _ = g.BulkIn(ctx, 0x83, 1, time.Second)
		now = now.Add(wedgeSpan)
	}
	sp.inErr = nil
	if _, err := g.BulkIn(ctx, 0x83, 1, time.Second); err != nil {
		t.Fatal(err)
	}
	sp.inErr = usb.ErrTimeout
	if _, err := g.BulkIn(ctx, 0x83, 1, time.Second); !errors.Is(err, usb.ErrTimeout) {
		t.Fatalf("data from the device did not reset the count: %v", err)
	}
	sp.inErr = usb.ErrDisconnected
	for i := 0; i < 3*wedgeFailures; i++ {
		now = now.Add(wedgeSpan)
		if _, err := g.BulkIn(ctx, 0x83, 1, time.Second); !errors.Is(err, usb.ErrDisconnected) {
			t.Fatalf("a disconnect counted as a wedge: %v", err)
		}
	}
	if sp.closed != 0 || g.wedged() != nil {
		t.Fatal("tripped")
	}
}

func TestWedgedDeviceIsClosedAndRefusedUntilReenumerated(t *testing.T) {
	span := wedgeSpan
	wedgeSpan = 0
	t.Cleanup(func() { wedgeSpan = span })
	r := newOps(t, map[string]any{"timeout_ms": 50.0})
	read := map[string]any{"address": "0x40800000", "length": 4.0}
	r.must(t, "MemoryAccess", "read", read)
	dev := r.devs[len(r.devs)-1]
	dev.Hang(true) // still listed, but nothing comes back
	var err error
	for i := 0; i < 2*wedgeFailures && (err == nil || !strings.Contains(err.Error(), USBWedged)); i++ {
		_, err = r.call("MemoryAccess", "read", read)
	}
	if err == nil || !strings.Contains(err.Error(), USBWedged) || code(err) != codes.FailedPrecondition || !dev.Closed() {
		t.Fatalf("want %s and a closed interface, got %v (closed %v)", USBWedged, err, dev.Closed())
	}
	opened := len(r.devs)
	if _, err := r.call("MemoryAccess", "read", read); err == nil || !strings.Contains(err.Error(), USBWedged) || !strings.Contains(err.Error(), "Replug") {
		t.Fatalf("%v", err)
	}
	if err := r.OpenDevice(context.Background(), wantID, nil); err == nil || !strings.Contains(err.Error(), USBWedged) {
		t.Fatalf("%v", err)
	}
	if len(r.devs) != opened {
		t.Fatal("the plugin reopened a device it found wedged")
	}
	r.mu.Lock()
	r.reenum = 1 // replugged: a new enumeration of the same serial
	r.mu.Unlock()
	if m := r.must(t, "MemoryAccess", "read", read); m["hex"] != "00010203" {
		t.Fatalf("%v", m)
	}
}

func TestSoCRefusalTouchesNoDebugModule(t *testing.T) {
	r := newOps(t, allow) // opened: only the USB vendor requests so far, no JTAG
	dev := r.devs[len(r.devs)-1]
	outs := dev.BulkOuts()
	r.fail(t, codes.FailedPrecondition, USJResetRefused, "DebugProbe", "reset", map[string]any{"kind": "soc", "confirm": "reset-soc"})
	if dev.BulkOuts() != outs {
		t.Fatalf("a refused SoC reset sent %d JTAG transfers", dev.BulkOuts()-outs)
	}
	// Malformed arguments are refused before a device is leased.
	opened := len(r.devs)
	r.fail(t, codes.InvalidArgument, ArgAllowUSJWedge, "DebugProbe", "reset", map[string]any{"kind": "soc", "confirm": "reset-soc", ArgAllowUSJWedge: 1.0})
	if dev.BulkOuts() != outs || len(r.devs) != opened {
		t.Fatal("a malformed reset touched USB")
	}
}

// socWaitRig shortens the SoC reset wait and replaces its probe.
func socWaitRig(t *testing.T, probe func(ctx context.Context, s *session) error) *opsRig {
	t.Helper()
	w, wh, pr := socWait, socWaitHalted, socProbe
	socWait, socWaitHalted = 150*time.Millisecond, 150*time.Millisecond
	if probe != nil {
		socProbe = probe
	}
	t.Cleanup(func() { socWait, socWaitHalted, socProbe = w, wh, pr })
	r := newOps(t, allow)
	r.must(t, "DebugProbe", "chip_info", nil)
	return r
}

var socArgs = map[string]any{"kind": "soc", "confirm": "reset-soc", ArgAllowUSJWedge: true}

// A SoC reset wait that ends with a JTAG-level error or a cancelled call
// over a healthy USB link is "not observed", never a wedge: the device must
// stay usable instead of being refused until a replug.
func TestSoCWaitEndingWithDMIErrorOrCancelIsNotAWedge(t *testing.T) {
	read := map[string]any{"address": "0x40800000", "length": 4.0}
	t.Run("dmi-failed", func(t *testing.T) {
		r := socWaitRig(t, func(context.Context, *session) error {
			return fmt.Errorf("%w (op 1, address 0x11)", riscv.ErrDMIFailed)
		})
		_, err := r.call("DebugProbe", "reset", socArgs)
		if err == nil || strings.Contains(err.Error(), USBWedged) || !strings.Contains(err.Error(), "reset NOT observed") {
			t.Fatalf("want reset NOT observed, got %v", err)
		}
		if m := r.must(t, "MemoryAccess", "read", read); m["hex"] != "00010203" {
			t.Fatalf("%v", m)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := socWaitRig(t, func(pctx context.Context, _ *session) error {
			cancel()
			return pctx.Err()
		})
		args, _ := structpb.NewStruct(socArgs)
		_, err := r.Invoke(ctx, &pluginv1.InvokeRequest{DeviceId: wantID, Capability: "DebugProbe", Method: "reset", Args: args})
		if err == nil || strings.Contains(err.Error(), USBWedged) {
			t.Fatalf("a cancelled wait was taken for a wedge: %v", err)
		}
		if m := r.must(t, "MemoryAccess", "read", read); m["hex"] != "00010203" {
			t.Fatalf("%v", m)
		}
	})
}

func TestSoCWaitWithFailingUSBIsAWedge(t *testing.T) {
	var r *opsRig
	r = socWaitRig(t, func(ctx context.Context, s *session) error {
		r.devs[len(r.devs)-1].Hang(true) // still listed, nothing comes back
		_, err := s.dtm.Read(ctx, 0x11)
		return err
	})
	_, err := r.call("DebugProbe", "reset", socArgs)
	if err == nil || !strings.Contains(err.Error(), USBWedged) {
		t.Fatalf("want %s, got %v", USBWedged, err)
	}
	if _, err := r.call("MemoryAccess", "read", map[string]any{"address": "0x40800000", "length": 4.0}); err == nil || !strings.Contains(err.Error(), USBWedged) {
		t.Fatalf("%v", err)
	}
}
