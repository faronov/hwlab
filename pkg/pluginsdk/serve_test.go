package pluginsdk

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// slowStart arms its hardware even when nobody waits for the answer any more.
type slowStart struct {
	Plugin
	entered, release chan struct{}
	off              chan struct{}
}

func (p *slowStart) StartCapture(ctx context.Context, _ CaptureRequest, _ *Sink) (Capture, *CaptureStart, error) {
	close(p.entered)
	<-p.release
	return &armed{ctx: ctx, off: p.off}, nil, nil
}

type armed struct {
	ctx context.Context
	off chan struct{}
}

func (c *armed) Wait() error { <-c.ctx.Done(); close(c.off); return nil }
func (c *armed) Result() *pluginv1.StopCaptureResponse {
	return &pluginv1.StopCaptureResponse{Error: "left on"}
}

func newSlowStart() (*server, *slowStart) {
	p := &slowStart{entered: make(chan struct{}), release: make(chan struct{}), off: make(chan struct{})}
	return newServer(context.Background(), p, slog.New(slog.NewTextHandler(io.Discard, nil))), p
}

func wait(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal(what)
	}
}

// The core gives up on a start when another device of the run fails. The
// capture that starts anyway must be ended, or its device stays powered.
func TestAbandonedStartIsStopped(t *testing.T) {
	s, p := newSlowStart()
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		_, err := s.StartCapture(ctx, &pluginv1.StartCaptureRequest{CaptureId: "c"})
		got <- err
	}()
	wait(t, p.entered, "not started")
	cancel()
	close(p.release)
	wait(t, p.off, "the capture is still running")
	if err := <-got; status.Code(err) != codes.Canceled {
		t.Errorf("start: %v", err)
	}
	if len(s.captures) != 0 {
		t.Error("the capture id stays in use")
	}
}

// StopCapture reaches a capture that has not answered its start yet and
// returns its result.
func TestStopDuringStart(t *testing.T) {
	s, p := newSlowStart()
	go func() { _, _ = s.StartCapture(context.Background(), &pluginv1.StartCaptureRequest{CaptureId: "c"}) }()
	wait(t, p.entered, "not started")
	got := make(chan *pluginv1.StopCaptureResponse, 1)
	go func() {
		res, err := s.StopCapture(context.Background(), &pluginv1.StopCaptureRequest{CaptureId: "c"})
		if err != nil {
			t.Error(err)
		}
		got <- res
	}()
	time.Sleep(20 * time.Millisecond)
	close(p.release)
	wait(t, p.off, "the capture is still running")
	if res := <-got; res.GetError() != "left on" {
		t.Errorf("result: %v", res)
	}
}
