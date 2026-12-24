package testutil

import (
	"context"
	"sync"
	"testing"
)

// Fuse is a context that is cancelled after it was asked a number of times.
type Fuse struct {
	context.Context
	mu     sync.Mutex
	left   int
	cancel context.CancelFunc
}

// Burn counts as being asked: simulators call it for each transfer, because
// contexts derived from f do not ask it.
func (f *Fuse) Burn() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.left--; f.left < 0 {
		f.cancel()
	}
}

// Err implements context.Context.
func (f *Fuse) Err() error { f.Burn(); return f.Context.Err() }

// Done implements context.Context.
func (f *Fuse) Done() <-chan struct{} { f.Burn(); return f.Context.Done() }

// CancelEverywhere runs op with a context that ends at the first place op
// looks at it, then at the second, and so on until op runs through. check
// looks at the target after each run.
func CancelEverywhere(t *testing.T, op func(ctx *Fuse) error, check func(at int)) {
	t.Helper()
	for n := 0; ; n += 1 + n/10 {
		ctx, cancel := context.WithCancel(context.Background())
		f := &Fuse{Context: ctx, left: n, cancel: cancel}
		err := op(f)
		done := ctx.Err() == nil
		cancel()
		if done && err != nil {
			t.Fatalf("not cancelled: %v", err)
		}
		if !done && n == 0 && err == nil {
			t.Fatal("op does not look at its context")
		}
		check(n)
		if done {
			return
		}
	}
}
