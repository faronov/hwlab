package app

import (
	"time"

	"github.com/faronov/hwlab/internal/apperr"
)

// lease says who owns a device in this process. Plugins keep one session per
// device and a second open replaces the first, so an overlapping call is
// refused as BUSY instead of taking over or closing the first one's session.
type lease struct {
	holder string
	// shared: the device streams into a running capture, which device_invoke
	// may use too (a kit reset, a transmission), one call at a time.
	shared bool
	call   chan struct{} // holds a token while a call uses a shared device
}

func newLease(holder string, shared bool) *lease {
	return &lease{holder: holder, shared: shared, call: make(chan struct{}, 1)}
}

// useDevice takes a device for one call until release is called.
func (a *App) useDevice(id, holder string) (release func(), err error) {
	return a.leaseDevices(map[string]*lease{id: newLease(callHolder(holder), false)})
}

func callHolder(holder string) string {
	if holder == "" {
		return "another call"
	}
	return holder
}

// leaseDevices takes all devices or none.
func (a *App) leaseDevices(want map[string]*lease) (release func(), err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id := range want {
		if l, ok := a.inUse[id]; ok {
			return nil, busyErr(id, l.holder)
		}
	}
	for id, l := range want {
		a.inUse[id] = l
	}
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		for id, l := range want {
			if a.inUse[id] == l {
				delete(a.inUse, id)
			}
		}
	}, nil
}

// useSharedDevice is useDevice for device_invoke, which may also use a device
// that a running capture shares, while no step and no other call does.
func (a *App) useSharedDevice(id, holder string) (release func(), err error) {
	a.mu.Lock()
	l, ok := a.inUse[id]
	shared := ok && l.shared
	a.mu.Unlock()
	if !shared {
		return a.useDevice(id, holder)
	}
	select {
	case l.call <- struct{}{}:
		return func() { <-l.call }, nil
	default:
		return nil, busyErr(id, "a step or another call of "+l.holder)
	}
}

// lock takes a shared device for a step, waiting for a call in progress.
func (l *lease) lock(giveUp <-chan struct{}) (unlock func(), ok bool) {
	select {
	case l.call <- struct{}{}:
		return func() { <-l.call }, true
	case <-giveUp:
		return nil, false
	}
}

// close keeps new calls off a shared device and waits, bounded, for the one in
// progress: its session is about to be closed.
func (l *lease) close(timeout time.Duration) {
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case l.call <- struct{}{}: // kept
	case <-t.C:
	}
}

// checkDeviceFree refuses a device that is in use, without claiming it.
func (a *App) checkDeviceFree(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if l, ok := a.inUse[id]; ok {
		return busyErr(id, l.holder)
	}
	return nil
}

func busyErr(id, holder string) error {
	return apperr.Newf(apperr.Busy, "%s is in use by %s in this process; retry when it has finished", id, holder)
}
