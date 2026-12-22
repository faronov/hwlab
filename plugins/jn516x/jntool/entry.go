// Package jntool is a standalone JN516x backup and restore tool for boards
// whose program pin (SPI MISO) and RESET_N are host GPIOs, such as the
// i.MX6ULL gateways (Xiaomi DGNWG05LM, Aqara ZHWG11LM) running OpenLumi, or
// boards the user resets into the bootloader by hand. It uses the pure
// protocol package jnbl and runs without the hwlab core (cmd/jn516x-tool).
package jntool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
)

// Entry starts the chip's bootloader and returns it to its application.
type Entry interface {
	// Bootloader resets the chip with the program pin low.
	Bootloader(ctx context.Context) error
	// Application resets the chip with the program pin released. It is
	// called on every exit, also after a failure or an interrupt, so it
	// must not depend on ctx.
	Application() error
	// CanReset reports an entry that resets the chip itself (a second
	// Bootloader call starts a fresh bootloader at 38400 Bd).
	CanReset() bool
	String() string
}

// Timing of the OpenLumi GPIO sequence (as OpenLumi's jnflash script);
// variables so tests can shorten them.
var (
	GPIOStep = time.Second
)

// OpenLumi drives the JN5169 of the OpenLumi gateways as OpenLumi's jnflash
// does (package jntools, files/jnflash, branch lumi-25.12): two pad
// multiplexer writes with memtool, SPI MISO on GPIO 40 low, a RESET_N pulse
// on GPIO 41; afterwards MISO high and another RESET_N pulse.
type OpenLumi struct {
	// SysfsGPIO is /sys/class/gpio (another root in tests).
	SysfsGPIO string
	// MISO and Reset are the GPIO numbers (40 and 41).
	MISO, Reset int
	// Memtool runs one memtool write ("20E00E4=15"); nil runs the memtool
	// binary, as jnflash.
	Memtool func(arg string) error
	// Log receives the steps (optional).
	Log  io.Writer
	used bool
}

// NewOpenLumi returns the entry of the OpenLumi gateways.
func NewOpenLumi() *OpenLumi {
	return &OpenLumi{SysfsGPIO: "/sys/class/gpio", MISO: 40, Reset: 41}
}

func (o *OpenLumi) String() string {
	return fmt.Sprintf("openlumi (GPIO %d MISO, GPIO %d RESET)", o.MISO, o.Reset)
}

// CanReset implements Entry.
func (o *OpenLumi) CanReset() bool { return true }

// PinmuxWrites are jnflash's pad multiplexer writes (the two pads of the
// JN5169's MISO and RESET_N lines to GPIO mode).
var PinmuxWrites = []string{"20E00E4=15", "20E00E8=15"}

func runMemtool(arg string) error {
	out, err := exec.Command("memtool", arg).CombinedOutput()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New("memtool not found: it comes with OpenLumi's jntools (package memtool)")
		}
		return fmt.Errorf("memtool %s: %w: %s", arg, err, out)
	}
	return nil
}

func (o *OpenLumi) write(name, v string) error {
	p := filepath.Join(o.SysfsGPIO, name)
	if err := os.WriteFile(p, []byte(v), 0o644); err != nil {
		return fmt.Errorf("gpio: write %q to %s: %w", v, p, err)
	}
	return nil
}

func (o *OpenLumi) gpio(n int) string { return "gpio" + strconv.Itoa(n) }

// output exports GPIO n when needed and makes it an output.
func (o *OpenLumi) output(n int) error {
	if _, err := os.Stat(filepath.Join(o.SysfsGPIO, o.gpio(n), "direction")); err != nil {
		if err := o.write("export", strconv.Itoa(n)); err != nil {
			return err
		}
	}
	return o.write(filepath.Join(o.gpio(n), "direction"), "out")
}

func (o *OpenLumi) set(n int, high bool) error {
	return o.write(filepath.Join(o.gpio(n), "value"), map[bool]string{false: "0", true: "1"}[high])
}

func (o *OpenLumi) logf(format string, a ...any) {
	if o.Log != nil {
		_, _ = fmt.Fprintf(o.Log, format+"\n", a...)
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	if ctx == nil {
		time.Sleep(d)
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Bootloader implements Entry.
func (o *OpenLumi) Bootloader(ctx context.Context) error {
	mt := o.Memtool
	if mt == nil {
		mt = runMemtool
	}
	for _, w := range PinmuxWrites {
		if err := mt(w); err != nil {
			return err
		}
	}
	o.used = true
	o.logf("bootloader entry: GPIO %d (MISO) low, GPIO %d (RESET) pulse", o.MISO, o.Reset)
	for _, step := range []func() error{
		func() error { return o.output(o.MISO) },
		func() error { return o.set(o.MISO, false) },
		func() error { return o.output(o.Reset) },
		func() error { return o.set(o.Reset, false) },
	} {
		if err := step(); err != nil {
			return err
		}
	}
	if err := sleep(ctx, GPIOStep); err != nil {
		_ = o.set(o.Reset, true)
		return err
	}
	if err := o.set(o.Reset, true); err != nil {
		return err
	}
	return sleep(ctx, GPIOStep)
}

// Application implements Entry: MISO high, then a RESET pulse, every step
// tried even when one fails.
func (o *OpenLumi) Application() error {
	if !o.used {
		return nil
	}
	o.logf("back to the application: GPIO %d (MISO) high, GPIO %d (RESET) pulse", o.MISO, o.Reset)
	var errs []error
	errs = append(errs, o.set(o.MISO, true))
	time.Sleep(GPIOStep)
	errs = append(errs, o.set(o.Reset, false))
	time.Sleep(GPIOStep)
	errs = append(errs, o.set(o.Reset, true))
	time.Sleep(GPIOStep)
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("could not return the Zigbee chip to its application: %w", err)
	}
	return nil
}

// Manual leaves the lines alone: the user holds MISO low while resetting
// the chip, and releases it before the final reset.
type Manual struct {
	Log io.Writer
	// Reset sends the bootloader's RESET request at the end (set by the
	// session).
	Reset func() error
}

func (m *Manual) String() string { return "manual" }

// CanReset implements Entry.
func (m *Manual) CanReset() bool { return false }

// Bootloader implements Entry.
func (m *Manual) Bootloader(context.Context) error {
	if m.Log != nil {
		_, _ = fmt.Fprintln(m.Log, "hold the JN516x's SPI MISO low and reset it now (the tool keeps asking for 60 s)")
	}
	return nil
}

// Application implements Entry.
func (m *Manual) Application() error {
	if m.Log != nil {
		_, _ = fmt.Fprintln(m.Log, "release SPI MISO; the chip is reset into its application")
	}
	if m.Reset != nil {
		return m.Reset()
	}
	return nil
}

// SimEntry drives a jnbl.Sim (tests, --port sim).
type SimEntry struct {
	Sim *jnbl.Sim
	// Bootloaders and Apps count the resets.
	Bootloaders, Apps int
	// Fail makes Application fail (a GPIO that cannot be written).
	Fail error
}

func (s *SimEntry) String() string { return "sim" }

// CanReset implements Entry.
func (s *SimEntry) CanReset() bool { return true }

// Bootloader implements Entry.
func (s *SimEntry) Bootloader(context.Context) error {
	s.Bootloaders++
	s.Sim.ManualReset(true)
	return nil
}

// Application implements Entry.
func (s *SimEntry) Application() error {
	s.Apps++
	if s.Fail != nil {
		return s.Fail
	}
	s.Sim.ManualReset(false)
	return nil
}
