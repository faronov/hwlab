package ppk2

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/serialio"
	"github.com/faronov/hwlab/plugins/ppk2/protocol"
)

// supplyState is what this process knows about the DUT supply of a PPK2. The
// device does not report it: "off" and "on" mean that it took the command.
type supplyState int

const (
	supplyUntouched supplyState = iota // never switched by this process
	supplyOff
	supplyOn
	// supplyUnknown: a command that switches it may or may not have arrived.
	// Nothing else is done with the device before switchOff has succeeded.
	supplyUnknown
)

// unit is one physical PPK2, identified by its USB serial number, across
// reconnects. lock guards everything but hanging.
type unit struct {
	id     string
	lock   chan struct{}
	dev    *device // the open connection
	supply supplyState
	// hanging counts serial writes that did not return in time and may still
	// reach the device.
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
		return fmt.Errorf("ppk2 %q is busy with another operation: %w", u.id, ctx.Err())
	}
}

func (u *unit) release() { <-u.lock }

var errHanging = errors.New("a serial write never returned and may still reach the device")

// write sends one complete command within the time limit. A connection on which
// a write failed or hangs has lost the command boundary and takes no other one.
func (d *device) write(limit time.Time, b ...byte) error {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	if d.lost != nil {
		return d.lost
	}
	now := time.Now()
	if t := now.Add(d.p.writeTimeout); limit.IsZero() || t.Before(limit) {
		limit = t
	}
	if !now.Before(limit) {
		return context.DeadlineExceeded // nothing was sent
	}
	done := make(chan error, 1)
	var settled atomic.Bool // by the write or by the timeout, whichever is first
	d.u.hanging.Add(1)
	go func() {
		n, _, err := serialio.WriteAll(d.port, b)
		if err != nil {
			err = fmt.Errorf("serial write (%d of %d bytes): %w", n, len(b), err)
		}
		if !settled.CompareAndSwap(false, true) {
			_ = d.port.Close() // nobody uses this connection any more
		}
		d.u.hanging.Add(-1)
		done <- err
	}()
	timer := time.NewTimer(time.Until(limit))
	defer timer.Stop()
	select {
	case d.lost = <-done:
	case <-timer.C:
		if settled.CompareAndSwap(false, true) {
			d.lost = errHanging
		} else {
			d.lost = <-done
		}
	}
	return d.lost
}

// fail marks a connection as unusable after a read error.
func (d *device) fail(err error) {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	if d.lost == nil {
		d.lost = err
	}
}

func (d *device) lostErr() error {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	return d.lost
}

func (d *device) isLost() bool { return d.lostErr() != nil }

// close closes a connection that is no longer needed. The port of a hanging
// write closes when that returns.
func (d *device) close() error {
	switch err := d.lostErr(); {
	case err == nil:
		return d.port.Close()
	case !errors.Is(err, errHanging):
		d.drop(time.Now().Add(d.p.writeTimeout))
	}
	return nil
}

// drop closes the connection without waiting longer than limit: closing a
// port with pending output can block.
func (d *device) drop(limit time.Time) {
	done := make(chan struct{})
	go func() { _ = d.port.Close(); close(done) }()
	timer := time.NewTimer(time.Until(limit))
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

// setPower switches the supply on or off as an explicit request. A failed
// attempt to switch it on is undone.
func (p *Plugin) setPower(ctx context.Context, u *unit, d *device, on bool) error {
	if !on {
		return p.switchOff(u, d)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	u.supply = supplyUnknown
	if err := d.write(time.Time{}, protocol.CmdDUTPower(true)...); err != nil {
		return p.rollback(u, d, err)
	}
	u.supply = supplyOn
	return nil
}

// setVoltage programs the regulator. When that fails the voltage is unknown,
// so a supply that may be on is switched off.
func (p *Plugin) setVoltage(ctx context.Context, u *unit, d *device, mv int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := d.write(time.Time{}, protocol.CmdSetRegulator(mv)...)
	if err != nil && u.supply != supplyOff {
		return p.rollback(u, d, err)
	}
	return err
}

// rollback switches the supply off after the failure err and says whether that
// worked.
func (p *Plugin) rollback(u *unit, d *device, err error) error {
	if oerr := p.switchOff(u, d); oerr != nil {
		return fmt.Errorf("%w; %w", err, oerr)
	}
	return fmt.Errorf("%w; the DUT power was switched off", err)
}

// switchOff is the only way the supply is switched off. Everything it does,
// from the first write over d to closing a replacement connection, ends within
// offTimeout. d may be nil or broken: then the PPK2 is looked up again by its
// serial number, wherever it is connected now. While a write hangs nothing is
// tried, since that write may still arrive after ours. The caller holds u.
func (p *Plugin) switchOff(u *unit, d *device) error {
	ctx, cancel := context.WithTimeout(context.Background(), p.offTimeout)
	defer cancel()
	limit, _ := ctx.Deadline()
	u.supply = supplyUnknown
	var err error
	if d != nil {
		if err = d.write(limit, protocol.CmdDUTPower(false)...); err == nil {
			u.supply = supplyOff
			return nil
		}
		if !errors.Is(err, errHanging) {
			d.fail(err) // also when nothing was sent: it is closed now
			d.drop(limit)
		}
	}
	for ctx.Err() == nil {
		if u.hanging.Load() > 0 {
			err = errHanging
			break
		}
		// Enumerating and opening cannot be cancelled: stop waiting for them
		// at the deadline. The goroutine sends nothing after it.
		done := make(chan error, 1)
		go func() { done <- p.offOverNewConnection(ctx, u) }()
		select {
		case err = <-done:
			if err == nil {
				u.supply = supplyOff
				return nil
			}
		case <-ctx.Done():
			err = errors.Join(err, errors.New("reopening the device did not finish in time"))
		}
		select {
		case <-time.After(min(250*time.Millisecond, p.offTimeout/10)):
		case <-ctx.Done():
		}
	}
	return status.Errorf(codes.Unavailable, "the DUT power MAY STILL BE ON, disconnect the DUT: switching it off failed: %v", err)
}

func (p *Plugin) offOverNewConnection(ctx context.Context, u *unit) error {
	limit, _ := ctx.Deadline()
	d, err := p.connect(ctx, u, nil) // by serial: a configured port may be stale
	if err != nil {
		return err
	}
	defer d.drop(limit)
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.write(limit, protocol.CmdDUTPower(false)...)
}

// session returns a usable connection: the open one, a new one in its place if
// it broke, or a temporary one. done releases a temporary one. An unknown
// supply is switched off first, and nothing else happens if that fails. The
// caller holds u.
func (p *Plugin) session(ctx context.Context, u *unit) (d *device, done func() error, err error) {
	open := func() error { return nil }
	d = u.dev
	if u.supply == supplyUnknown {
		if err := p.switchOff(u, d); err != nil {
			return nil, nil, err
		}
	}
	if d != nil && (!d.isLost() || d.capturing) {
		return d, open, nil
	}
	if d == nil {
		if d, err = p.connect(ctx, u, nil); err != nil {
			return nil, nil, err
		}
		return d, d.close, nil
	}
	_ = d.close()
	nd, err := p.connect(ctx, u, d.cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("ppk2 %q reconnect failed: %w", u.id, err)
	}
	u.dev = nd
	return nd, open, nil
}
