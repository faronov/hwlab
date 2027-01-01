package lpm01a

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/plugins/lpm01a/protocol"
)

// outState is the last known state of the target supply.
type outState int

const (
	outUnread outState = iota // not asked yet, or the answer was not understood
	outOff
	outOn
	// outUncertain: a command that powers the target may or may not have
	// arrived. Nothing else is done with the board before it is off.
	outUncertain
)

// unit is one physical board across reconnects. Its lock guards everything but
// hanging.
type unit struct {
	id   string
	lock chan struct{}

	link *link
	open bool
	cfg  map[string]any
	cap  *capture // the running capture, which then owns the link

	out outState
	// owned: the supply was switched on while the device was open and goes off
	// when it is closed. keep is the keep_dut_power setting.
	owned, keep bool
	// hanging counts writes that never returned and may still arrive.
	hanging atomic.Int32
}

func (p *Plugin) unit(id string) *unit {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.units[id]
	if u == nil {
		u = &unit{id: id, lock: make(chan struct{}, 1)}
		p.units[id] = u
	}
	return u
}

func (u *unit) acquire(ctx context.Context) error {
	select {
	case u.lock <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("lpm01a %q is busy: %w", u.id, ctx.Err())
	}
}

func (u *unit) release() { <-u.lock }

// session returns a working connection, a new one if the old one is broken. A
// supply in an uncertain state is switched off before anything else.
func (p *Plugin) session(ctx context.Context, u *unit) (*link, error) {
	if u.out == outUncertain {
		if _, err := p.switchOff(u); err != nil {
			return nil, err
		}
	}
	return p.relink(ctx, u)
}

func (p *Plugin) relink(ctx context.Context, u *unit) (*link, error) {
	if u.link != nil {
		if u.link.dead == nil {
			return u.link, nil
		}
		u.link.close()
		u.link = nil
	}
	if u.hanging.Load() > 0 {
		return nil, errHanging
	}
	// Listing and opening ports cannot be cancelled, so they are not waited
	// for. A late connection sends nothing, since ctx has ended.
	type result struct {
		l   *link
		err error
	}
	ch := make(chan result, 1)
	go func() { l, err := p.connect(ctx, u); ch <- result{l, err} }()
	select {
	case r := <-ch:
		u.link = r.l
		return r.l, r.err
	case <-ctx.Done():
		go func() {
			if r := <-ch; r.l != nil {
				r.l.close()
			}
		}()
		return nil, fmt.Errorf("opening the board did not finish: %w", ctx.Err())
	}
}

// hangUp ends the connection. Host control is given back only when the output
// is known to be off: what the change to standalone mode does to a target that
// is powered is not documented.
func (p *Plugin) hangUp(u *unit) {
	l := u.link
	if l == nil {
		return
	}
	u.link = nil
	if l.host && l.dead == nil && u.out == outOff {
		ctx, cancel := context.WithTimeout(context.Background(), p.t.answer)
		_, _ = l.command(ctx, protocol.CmdHostRelease)
		cancel()
	}
	l.close()
}

// readPower asks whether the target is powered. known is false when the answer
// is not understood; raw is its text.
func (l *link) readPower(ctx context.Context) (on, known bool, raw string, err error) {
	raw, err = l.query(ctx, protocol.CmdGetPower, func(s string) bool { _, ok := protocol.ParsePower(s); return ok })
	if err != nil {
		return false, false, raw, err
	}
	on, known = protocol.ParsePower(raw)
	return on, known, raw, nil
}

func (l *link) readVoltage(ctx context.Context) (mv int, known bool, raw string, err error) {
	raw, err = l.query(ctx, protocol.CmdGetVoltage, func(s string) bool { _, ok := protocol.ParseMillivolts(s); return ok })
	if err != nil {
		return 0, false, raw, err
	}
	mv, known = protocol.ParseMillivolts(raw)
	return mv, known, raw, nil
}

// prepare takes control of the board and reads the state of the output.
func (u *unit) prepare(ctx context.Context, l *link) (raw string, err error) {
	if err := l.takeControl(ctx); err != nil {
		return "", err
	}
	on, known, raw, err := l.readPower(ctx)
	switch {
	case err != nil:
		return raw, err
	case !known:
		u.out = outUnread
	case on:
		u.out = outOn
	default:
		u.out = outOff
	}
	return raw, nil
}

// applyVoltage sets the voltage and succeeds only when the board confirms it.
func (l *link) applyVoltage(ctx context.Context, mv int) error {
	ack, err := l.command(ctx, protocol.SetVoltage(mv))
	if err != nil {
		return err
	}
	got, known, raw, err := l.readVoltage(ctx)
	if err != nil {
		return err
	}
	if !known { // the acknowledgement repeats the applied value (4.2.3)
		got, known = protocol.ParseMillivolts(ack)
	}
	switch {
	case !known:
		return fmt.Errorf("the board did not confirm %d mV (acknowledgement %q, read back %q)", mv, ack, raw)
	case math.Abs(float64(got-mv)) > 1:
		return fmt.Errorf("the board was asked for %d mV and reports %d mV", mv, got)
	}
	return nil
}

// changeVoltage is applyVoltage with the output possibly on: when it fails then,
// the target may have any voltage, so the supply is switched off.
func (p *Plugin) changeVoltage(ctx context.Context, u *unit, l *link, mv int) error {
	err := l.applyVoltage(ctx, mv)
	if err != nil && u.out != outOff {
		return p.rollback(u, err)
	}
	return err
}

func (p *Plugin) setVoltageCall(ctx context.Context, u *unit, l *link, mv int) (map[string]any, error) {
	if _, err := u.prepare(ctx, l); err != nil {
		return nil, err
	}
	if err := p.changeVoltage(ctx, u, l, mv); err != nil {
		return nil, err
	}
	res := map[string]any{"mv": mv}
	if u.out != outUnread {
		res["on"] = u.out == outOn
	}
	return res, nil
}

func (p *Plugin) setPowerCall(ctx context.Context, u *unit, l *link, on bool, mv int) (map[string]any, error) {
	if !on {
		note, err := p.switchOff(u)
		if err != nil {
			return nil, err
		}
		res := map[string]any{"on": false, "verified": note == ""}
		if note != "" {
			res["note"] = note
		}
		return res, nil
	}
	if _, err := u.prepare(ctx, l); err != nil {
		return nil, err
	}
	if err := p.changeVoltage(ctx, u, l, mv); err != nil {
		return nil, err
	}
	u.out = outUncertain
	if _, err := l.command(ctx, protocol.CmdPowerOn); err != nil {
		return nil, p.rollback(u, err)
	}
	isOn, known, raw, err := l.readPower(ctx)
	if err != nil {
		return nil, p.rollback(u, err)
	}
	if known && !isOn {
		st, _ := l.query(ctx, protocol.CmdStatus, nil)
		return nil, p.rollback(u, fmt.Errorf("the board reports its output off after %q (status %q); an over-current at power-on does that", protocol.CmdPowerOn, st))
	}
	u.out, u.owned = outOn, u.open && !u.keep
	res := map[string]any{"on": true, "mv": mv, "verified": known}
	if !known {
		res["note"] = notReadBack(raw)
	}
	return res, nil
}

func notReadBack(raw string) string {
	return fmt.Sprintf("the board acknowledged the command, but the state of its output could not be read back (answer %q)", raw)
}

func (p *Plugin) getOutput(ctx context.Context, u *unit, l *link) (map[string]any, error) {
	rawPower, err := u.prepare(ctx, l)
	if err != nil {
		return nil, err
	}
	mv, known, rawVoltage, err := l.readVoltage(ctx)
	if err != nil {
		return nil, err
	}
	res := map[string]any{"raw_power": rawPower, "raw_voltage": rawVoltage}
	if u.out != outUnread {
		res["on"] = u.out == outOn
	}
	if known {
		res["mv"] = mv
	}
	return res, nil
}

// rollback switches the supply off after the failure err and says whether that
// worked.
func (p *Plugin) rollback(u *unit, err error) error {
	note, oerr := p.switchOff(u)
	switch {
	case oerr != nil:
		return fmt.Errorf("%w; %w", err, oerr)
	case note != "":
		return fmt.Errorf("%w; the target supply was switched off (%s)", err, note)
	}
	return fmt.Errorf("%w; the target supply was switched off", err)
}

// switchOff is the only way the supply is switched off. It uses the open
// connection or finds the board again by its serial number, and ends within the
// limit. note says what could not be verified. While a write hangs nothing is
// sent, because that write could still arrive later and switch it on again.
func (p *Plugin) switchOff(u *unit) (note string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), p.t.off)
	defer cancel()
	u.out = outUncertain
	for {
		note, err := p.offOnce(ctx, u)
		if err == nil {
			u.out, u.owned = outOff, false
			return note, nil
		}
		select {
		case <-time.After(min(200*time.Millisecond, p.t.off/10)):
		case <-ctx.Done():
			return "", status.Errorf(codes.Unavailable, "the target supply MAY STILL BE ON, disconnect the target: switching it off failed: %v", err)
		}
	}
}

func (p *Plugin) offOnce(ctx context.Context, u *unit) (note string, err error) {
	l, err := p.relink(ctx, u)
	if err != nil {
		return "", err
	}
	if err := l.takeControl(ctx); err != nil {
		return "", err
	}
	if _, err := l.command(ctx, protocol.CmdPowerOff); err != nil {
		return "", err
	}
	on, known, raw, err := l.readPower(ctx)
	switch {
	case err != nil:
		return "", err
	case !known:
		return notReadBack(raw), nil
	case on:
		return "", errors.New("the board still reports its output on")
	}
	return "", nil
}

// staticLimit bounds a static measurement, which takes up to about 8 s
// (UM2269, section 6).
const staticLimit = 15 * time.Second

// measureStatic takes one value in static mode. The manual does not say how many
// values an acquisition sends in this mode or when it ends (unverified), so the
// first measurement line counts and the acquisition is stopped after it.
func (p *Plugin) measureStatic(ctx context.Context, u *unit, l *link) (map[string]any, error) {
	if _, err := u.prepare(ctx, l); err != nil {
		return nil, err
	}
	if u.out != outOn {
		return nil, status.Error(codes.FailedPrecondition, "the output is not on: power the target first with PowerSource.set_dut_power")
	}
	for _, cmd := range []string{"trigsrc sw", "acqmode stat", "output current", "format ascii_dec", "acqtime inf", protocol.CmdPowerOn, protocol.CmdStart} {
		if _, err := l.command(ctx, cmd); err != nil {
			return nil, err
		}
	}
	amps, raw, err := l.firstValue(ctx)
	if serr := l.stopStatic(); err == nil {
		err = serr
	}
	if err != nil {
		return nil, fmt.Errorf("static measurement: %w (the output was left on)", err)
	}
	st, err := l.query(ctx, protocol.CmdStatus, nil)
	if err != nil {
		return nil, err
	}
	res := map[string]any{"current_na": amps * 1e9, "raw": raw, "status": st,
		"note": "average of a current that must be steady within 10 %; below 100 nA remove jumper JP4, whose capacitor leaks a few nA (UM2269, section 6)"}
	if !statusOK(st) {
		res["warning"] = "the board reports " + st
	}
	return res, nil
}

// firstValue waits for a measurement in text form.
func (l *link) firstValue(ctx context.Context) (amps float64, raw string, err error) {
	for end := time.Now().Add(staticLimit); ; {
		s, ok, err := l.line(ctx, end)
		switch {
		case err != nil:
			return 0, "", err
		case !ok:
			return 0, "", fmt.Errorf("no value within %s", staticLimit)
		case strings.HasPrefix(strings.ToLower(s), "error"):
			return 0, "", fmt.Errorf("the board says %q", s)
		case strings.EqualFold(s, "end"):
			return 0, "", errors.New("the board ended the measurement without a value")
		}
		if v, ok := protocol.ParseTextSample(s); ok {
			return v, s, nil
		}
	}
}

// stopStatic ends the acquisition and goes back to dynamic mode, also after a
// call that was cancelled.
func (l *link) stopStatic() error {
	ctx, cancel := context.WithTimeout(context.Background(), l.t.stop)
	defer cancel()
	if err := l.write(ctx, protocol.Encode(protocol.CmdStop)); err != nil {
		return err
	}
	for end := time.Now().Add(l.t.answer); ; {
		s, ok, err := l.line(ctx, end)
		if err != nil {
			return err
		}
		if !ok || strings.EqualFold(s, "end") {
			break
		}
	}
	l.drain()
	_, err := l.command(ctx, "acqmode dyn")
	return err
}
