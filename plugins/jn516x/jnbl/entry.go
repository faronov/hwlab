package jnbl

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Entry names which modem line drives which pin of the JN516x.
type Entry string

const (
	// EntryManual: the user holds the program pin (SPI MISO) low while
	// resetting the module; the lines are left alone.
	EntryManual Entry = "manual"
	// EntryDTRRTS: DTR drives the program pin (SPI MISO), RTS drives RESET_N.
	EntryDTRRTS Entry = "dtr-rts"
	// EntryRTSDTR: RTS drives the program pin, DTR drives RESET_N.
	EntryRTSDTR Entry = "rts-dtr"
)

// Entries lists the supported entry methods.
var Entries = []Entry{EntryManual, EntryDTRRTS, EntryRTSDTR}

// ParseEntry checks an entry name.
func ParseEntry(s string) (Entry, error) {
	for _, e := range Entries {
		if string(e) == s {
			return e, nil
		}
	}
	return "", fmt.Errorf("bsl_entry %q: want %s", s, join(Entries))
}

// Wired reports whether the entry drives the modem lines.
func (e Entry) Wired() bool { return e == EntryDTRRTS || e == EntryRTSDTR }

// Circuit is how the two lines reach the pins.
type Circuit string

const (
	// CircuitDirect: each line drives its pin, an asserted line pulls it
	// low (the RTS#/DTR# outputs of a USB-UART wired to RESET_N and SPI
	// MISO, as on ZiGate-style boards).
	CircuitDirect Circuit = "direct"
	// CircuitInverted: each line drives its pin through one inverting
	// stage: a DEasserted line pulls the pin low.
	CircuitInverted Circuit = "inverted"
	// CircuitCrossed: the two-transistor auto-reset circuit (ESP32 and
	// Sonoff dongle style): a pin is low only while the two lines differ,
	// so RESET and the program pin cannot be low at the same time.
	CircuitCrossed Circuit = "crossed"
)

// Circuits lists the supported circuits.
var Circuits = []Circuit{CircuitDirect, CircuitInverted, CircuitCrossed}

// ParseCircuit checks a circuit name.
func ParseCircuit(s string) (Circuit, error) {
	for _, c := range Circuits {
		if string(c) == s {
			return c, nil
		}
	}
	return "", fmt.Errorf("entry_circuit %q: want %s", s, join(Circuits))
}

func join[T ~string](v []T) string {
	s := make([]string, len(v))
	for i, x := range v {
		s[i] = string(x)
	}
	return strings.Join(s, ", ")
}

// Wiring is an entry with its circuit.
type Wiring struct {
	Entry   Entry
	Circuit Circuit
}

func (w Wiring) String() string {
	if !w.Entry.Wired() {
		return string(w.Entry)
	}
	return string(w.Entry) + "/" + string(w.Circuit)
}

// Levels returns the DTR and RTS levels that put the program pin and RESET
// in the wanted state; ok is false when the circuit cannot (crossed: both low).
func (w Wiring) Levels(progLow, resetLow bool) (dtr, rts bool, ok bool) {
	prog, reset := &dtr, &rts
	if w.Entry == EntryRTSDTR {
		prog, reset = &rts, &dtr
	}
	switch w.Circuit {
	case CircuitCrossed:
		switch {
		case progLow && resetLow:
			return false, false, false
		case progLow:
			*prog = true
		case resetLow:
			*reset = true
		}
	case CircuitInverted:
		*prog, *reset = !progLow, !resetLow
	default:
		*prog, *reset = progLow, resetLow
	}
	return dtr, rts, true
}

// Idle returns the line levels that release both pins.
func (w Wiring) Idle() (dtr, rts bool) {
	d, r, _ := w.Levels(false, false)
	return d, r
}

// Lines sets DTR and RTS; atomic reports one simultaneous change.
type Lines func(dtr, rts bool) (atomic bool, err error)

// Timing of the entry sequence; variables so tests can shorten them.
var (
	// EntryHold is how long RESET is held low.
	EntryHold = 100 * time.Millisecond
	// EntrySample is how long the program pin stays low after RESET is
	// released, while the bootloader samples it.
	EntrySample = 200 * time.Millisecond
	// EntryStep separates the steps of the crossed-circuit sequence.
	EntryStep = 100 * time.Millisecond
)

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type step struct {
	prog, reset bool
	d           time.Duration
}

// run drives the steps. When it stops early it releases both pins.
func (w Wiring) run(ctx context.Context, set Lines, steps []step) (atomic bool, err error) {
	atomic = true
	defer func() {
		if err != nil {
			if rerr := w.Release(set); rerr != nil {
				err = errors.Join(err, fmt.Errorf("RESET and the program pin could not be released: %w", rerr))
			}
		}
	}()
	for _, st := range steps {
		dtr, rts, ok := w.Levels(st.prog, st.reset)
		if !ok {
			return false, fmt.Errorf("the %s circuit cannot hold both pins low", w.Circuit)
		}
		a, err := set(dtr, rts)
		if err != nil {
			return false, fmt.Errorf("set DTR/RTS: %w", err)
		}
		atomic = atomic && a
		if st.d > 0 {
			if err := sleepCtx(ctx, st.d); err != nil {
				return atomic, err
			}
		}
	}
	return atomic, nil
}

// Enter resets the chip with the program pin (SPI MISO) low, so it starts
// its serial bootloader, then releases both pins. With the crossed circuit
// the release of RESET and the pull of the program pin are one line change.
func (w Wiring) Enter(ctx context.Context, set Lines) (atomic bool, err error) {
	if !w.Entry.Wired() {
		return false, nil
	}
	steps := []step{{true, true, EntryHold}, {true, false, EntrySample}, {false, false, 0}}
	if w.Circuit == CircuitCrossed {
		steps = []step{{true, false, EntryStep}, {false, true, EntryHold}, {true, false, EntrySample}, {false, false, 0}}
	}
	return w.run(ctx, set, steps)
}

// ResetToApp pulses RESET with the program pin released: the chip boots its
// flash image.
func (w Wiring) ResetToApp(ctx context.Context, set Lines) error {
	if !w.Entry.Wired() {
		return nil
	}
	_, err := w.run(ctx, set, []step{{false, true, EntryHold}, {false, false, 0}})
	return err
}

// Release returns both lines to the idle level.
func (w Wiring) Release(set Lines) error {
	if !w.Entry.Wired() {
		return nil
	}
	d, r := w.Idle()
	_, err := set(d, r)
	return err
}
