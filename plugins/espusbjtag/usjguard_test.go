package espusbjtag

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/faronov/hwlab/internal/usb"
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
