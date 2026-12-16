package espusbjtag

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/usb"
)

// Every device of this plugin is the chip's own USB-Serial/JTAG unit
// (303a:1001): the USB link hwlab talks through belongs to the chip that a
// reset restarts. A debug-module or system reset (kind=system: ndmreset,
// kind=soc: RTC watchdog, reset=run|halt after program/restore) can restart
// that USB controller without the host seeing a disconnect. The host then
// keeps the stale enumeration and fails every transfer to it; on macOS this
// was seen as thousands of kernel USB errors per second, USB tools hanging
// and recovery only by a physical replug (ADR 0044). Those resets are refused
// unless the call passes allow_usj_wedge=true. kind=hart resets only the core.

// ArgAllowUSJWedge is the per-call override for the resets above.
const ArgAllowUSJWedge = "allow_usj_wedge"

// USJResetRefused prefixes the refusal of such a reset.
const USJResetRefused = "USJ_RESET_REFUSED"

// USBWedged prefixes the error of a call on a device that is still
// enumerated but no longer completes USB transfers.
const USBWedged = "USB_WEDGED"

// usjSafeResets lists the restarts that do not depend on the chip's USB
// controller surviving a debug-module reset.
const usjSafeResets = "the USB-Serial/JTAG RTS/DTR chip reset (esprom FlashProgramming.reset mode=run on the same chip, " +
	"`hwlab target bsl reset`; it also leaves the ROM loader and needs no debug module), a watchdog or esp_restart() in " +
	"the firmware, usbhub PowerSwitch.power_cycle of the hub port (`hwlab target usb-port power-cycle`) where the hub " +
	"really switches VBUS, or the board's RESET button / a replug"

// usjWedgeAllowed reads the per-call override.
func usjWedgeAllowed(args map[string]any) (bool, error) {
	return boolArg(args, ArgAllowUSJWedge, false)
}

// usjResetRefusal is the error for a refused reset; what names the reset,
// extra (optional, a sentence) adds call-specific advice.
func usjResetRefusal(what, extra string) error {
	msg := fmt.Sprintf("%s: %s is refused by default: this chip is attached through its own USB-Serial/JTAG, and a "+
		"debug-module or system reset can restart the chip's USB controller without a USB disconnect. The host then never "+
		"re-enumerates the device and keeps failing transfers to it (seen on macOS with an ESP32-C5 after kind=soc: thousands "+
		"of 'pipe stalled'/'transaction error' kernel messages per second, every USB tool hanging, recovery only by a "+
		"physical replug).", USJResetRefused, what)
	if extra != "" {
		msg += " " + extra
	}
	msg += " Safer ways to restart the chip: " + usjSafeResets + ". kind=hart (the core only) is not affected. Pass " +
		ArgAllowUSJWedge + "=true to run it anyway"
	return status.Error(codes.FailedPrecondition, msg)
}

// ---- transfer watchdog ----

// A device whose USB controller restarted without a disconnect stays listed
// while nothing comes back from it. A healthy re-enumeration removes the
// device node within about a second (ErrDisconnected), so only a long run of
// failures on a still-present device counts. Variables so tests can shorten
// them.
var (
	wedgeFailures = 16
	wedgeSpan     = 2 * time.Second
)

// errUSBWedged is returned by a guarded port once it gave up on the device.
var errUSBWedged = errors.New("the device is still enumerated but keeps failing USB transfers")

// guardedPort counts failed transfers since the device last returned data
// (a successful IN transfer). After wedgeFailures that span at least
// wedgeSpan it closes the interface and fails every later transfer at once,
// so hwlab neither spins on the device nor adds traffic to a wedged USB
// stack. A successful OUT transfer proves nothing about the device's answer
// and neither counts nor resets; disconnects, a closed port and cancelled
// calls are not counted.
type guardedPort struct {
	usb.Port
	now func() time.Time

	mu      sync.Mutex
	fails   int
	first   time.Time
	tripped error
}

func newGuardedPort(p usb.Port) *guardedPort { return &guardedPort{Port: p, now: time.Now} }

// wedged returns the trip error (nil while the device is usable).
func (g *guardedPort) wedged() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.tripped
}

// failing reports USB transfers failing since the device last returned data.
func (g *guardedPort) failing() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fails > 0
}

// giveUp trips the guard for a reason found elsewhere (the SoC reset wait):
// the interface is closed and nothing more is sent to the device.
func (g *guardedPort) giveUp(why string) {
	g.mu.Lock()
	first := g.tripped == nil
	if first {
		g.tripped = fmt.Errorf("%w: %s; the interface was closed", errUSBWedged, why)
	}
	g.mu.Unlock()
	if first {
		_ = g.Close()
	}
}

// observe records one transfer result; in marks a transfer that returns
// data from the device.
func (g *guardedPort) observe(err error, in bool) error {
	if err == nil {
		if in {
			g.mu.Lock()
			g.fails = 0
			g.mu.Unlock()
		}
		return nil
	}
	if errors.Is(err, usb.ErrDisconnected) || errors.Is(err, usb.ErrClosed) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	g.mu.Lock()
	now := g.now()
	if g.fails == 0 {
		g.first = now
	}
	g.fails++
	trip := g.tripped == nil && g.fails >= wedgeFailures && now.Sub(g.first) >= wedgeSpan
	if trip {
		// The last error is kept as text: wrapping it would let callers take
		// the trip for an ordinary timeout or stall.
		g.tripped = fmt.Errorf("%w: %d transfers failed over %s with no data from the device (last: %s); the interface was closed",
			errUSBWedged, g.fails, now.Sub(g.first).Round(time.Millisecond), err.Error())
	}
	tripped := g.tripped
	g.mu.Unlock()
	if trip {
		_ = g.Close()
	}
	if tripped != nil {
		return tripped
	}
	return err
}

func (g *guardedPort) ControlIn(ctx context.Context, rt, req uint8, value, index uint16, length int) ([]byte, error) {
	if err := g.wedged(); err != nil {
		return nil, err
	}
	b, err := g.Port.ControlIn(ctx, rt, req, value, index, length)
	return b, g.observe(err, true)
}

func (g *guardedPort) ControlOut(ctx context.Context, rt, req uint8, value, index uint16, data []byte) error {
	if err := g.wedged(); err != nil {
		return err
	}
	return g.observe(g.Port.ControlOut(ctx, rt, req, value, index, data), false)
}

func (g *guardedPort) BulkOut(ctx context.Context, ep uint8, data []byte, timeout time.Duration) (int, error) {
	if err := g.wedged(); err != nil {
		return 0, err
	}
	n, err := g.Port.BulkOut(ctx, ep, data, timeout)
	return n, g.observe(err, false)
}

func (g *guardedPort) BulkIn(ctx context.Context, ep uint8, length int, timeout time.Duration) ([]byte, error) {
	if err := g.wedged(); err != nil {
		return nil, err
	}
	b, err := g.Port.BulkIn(ctx, ep, length, timeout)
	return b, g.observe(err, true)
}

// ---- wedged-device registry ----

// wedgeMark remembers the enumeration of a device found wedged. Calls on it
// are refused without touching USB until it disappears or re-enumerates
// (replug, hub power cycle): the plugin never polls a wedged device again.
type wedgeMark struct {
	dev usb.Device
	why string
	at  time.Time
}

func sameEnumeration(a, b usb.Device) bool {
	return a.Bus == b.Bus && a.Address == b.Address && a.SysName == b.SysName &&
		a.LocationID == b.LocationID && a.RegistryID == b.RegistryID
}

func (p *Plugin) markWedged(id string, d usb.Device, why string) {
	p.mu.Lock()
	p.wedged[id] = wedgeMark{dev: d, why: why, at: time.Now()}
	p.mu.Unlock()
}

// wedgeAdvice is appended to every USB_WEDGED error.
const wedgeAdvice = "this is what a chip looks like whose USB controller restarted without a USB disconnect (for example after a " +
	"debug-module or SoC reset over its own USB-Serial/JTAG): the host will not re-enumerate it by itself. Replug it or " +
	"power-cycle its hub port (usbhub PowerSwitch.power_cycle); hwlab refuses further calls on this enumeration so it does " +
	"not keep hammering the device"

func wedgedErr(err error) error {
	return status.Errorf(codes.FailedPrecondition, "%s: %v: %s", USBWedged, err, wedgeAdvice)
}

// checkWedged refuses a device marked wedged while the same enumeration is
// still listed. A device that disappeared or re-enumerated is cleared.
func (p *Plugin) checkWedged(id string) error {
	p.mu.Lock()
	m, ok := p.wedged[id]
	p.mu.Unlock()
	if !ok {
		return nil
	}
	if e, err := p.find(id); err == nil && sameEnumeration(m.dev, e.Dev) {
		return status.Errorf(codes.FailedPrecondition, "%s: %s was found wedged %s ago (%s): %s", USBWedged, id,
			time.Since(m.at).Round(time.Second), m.why, wedgeAdvice)
	}
	p.mu.Lock()
	delete(p.wedged, id)
	p.mu.Unlock()
	return nil
}

// noteWedged marks the device and drops the session when its port tripped.
func (p *Plugin) noteWedged(id string, s *session) bool {
	if s == nil || s.guard == nil {
		return false
	}
	err := s.guard.wedged()
	if err == nil {
		return false
	}
	p.markWedged(id, s.entry.Dev, err.Error())
	p.drop(id, s)
	return true
}
