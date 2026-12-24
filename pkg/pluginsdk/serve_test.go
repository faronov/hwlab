package pluginsdk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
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
	fail             error
}

func (p *slowStart) StartCapture(ctx context.Context, _ CaptureRequest, _ *Sink) (Capture, *CaptureStart, error) {
	close(p.entered)
	<-p.release
	if p.fail != nil {
		return nil, nil, p.fail
	}
	return &armed{ctx: ctx, off: p.off}, nil, nil
}

type armed struct {
	ctx context.Context
	off chan struct{}
}

func (c *armed) Wait() error {
	<-c.ctx.Done()
	close(c.off)
	return fmt.Errorf("left on, ended by: %w", causeError{context.Cause(c.ctx)})
}
func (c *armed) Result() *pluginv1.StopCaptureResponse {
	return &pluginv1.StopCaptureResponse{Stats: &pluginv1.CaptureStats{Samples: 7}}
}

type causeError struct{ cause error }

func (c causeError) Error() string { return c.cause.Error() }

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
	// What happened is not lost with the answer nobody waited for.
	res, err := s.StopCapture(context.Background(), &pluginv1.StopCaptureRequest{CaptureId: "c", Abandon: true})
	if err != nil || !strings.Contains(res.GetError(), "left on") {
		t.Errorf("outcome: %v %v", res, err)
	}
	if _, err := s.StopCapture(context.Background(), &pluginv1.StopCaptureRequest{CaptureId: "c"}); status.Code(err) != codes.NotFound {
		t.Errorf("the capture id stays in use: %v", err)
	}
}

// Also a start that fails after the core has given up keeps its error for the
// core: it may say that the device is still powered.
func TestFailedAbandonedStartIsCollected(t *testing.T) {
	s, p := newSlowStart()
	p.fail = errors.New("may still be on")
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		_, err := s.StartCapture(ctx, &pluginv1.StartCaptureRequest{CaptureId: "c"})
		got <- err
	}()
	wait(t, p.entered, "not started")
	cancel()
	close(p.release)
	<-got
	res, err := s.StopCapture(context.Background(), &pluginv1.StopCaptureRequest{CaptureId: "c", Abandon: true})
	if err != nil || res.GetError() != "may still be on" {
		t.Errorf("%v %v", res, err)
	}
}

// The error of Wait reaches the core next to the partial result, and the
// capture can tell an owner's stop from an abandoned run.
func TestStopReportsErrorCauseAndPartialResult(t *testing.T) {
	for _, abandon := range []bool{false, true} {
		s, p := newSlowStart()
		close(p.release)
		if _, err := s.StartCapture(context.Background(), &pluginv1.StartCaptureRequest{CaptureId: "c"}); err != nil {
			t.Fatal(err)
		}
		res, err := s.StopCapture(context.Background(), &pluginv1.StopCaptureRequest{CaptureId: "c", Abandon: abandon})
		if err != nil || res.GetStats().GetSamples() != 7 {
			t.Fatalf("%v %v", res, err)
		}
		if owner := strings.Contains(res.GetError(), ErrStopped.Error()); owner == abandon {
			t.Errorf("abandon=%v: %q", abandon, res.GetError())
		}
	}
}

func TestHandshakeRefusesAnotherProtocol(t *testing.T) {
	s, _ := newSlowStart()
	if _, err := s.Handshake(context.Background(), &pluginv1.HandshakeRequest{CoreProtocolVersion: pluginv1.ProtocolVersion - 1}); err == nil || !strings.Contains(err.Error(), "make build") {
		t.Errorf("%v", err)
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
	if res := <-got; !strings.Contains(res.GetError(), "left on") {
		t.Errorf("result: %v", res)
	}
}

type slowOpen struct {
	Plugin
	during func()
	closed []string
}

func (p *slowOpen) OpenDevice(context.Context, string, map[string]any) error { p.during(); return nil }
func (p *slowOpen) CloseDevice(ctx context.Context, id string) error {
	p.closed = append(p.closed, id)
	return ctx.Err()
}

// The core never learns that a cancelled open succeeded, so it would never
// close the device, which then stays busy until the plugin restarts.
func TestCancelledOpenIsClosedAgain(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &slowOpen{during: cancel}
	s := newServer(context.Background(), p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := s.OpenDevice(ctx, &pluginv1.OpenDeviceRequest{DeviceId: "d"}); status.Code(err) != codes.Canceled {
		t.Errorf("open: %v", err)
	}
	if len(p.closed) != 1 || p.closed[0] != "d" {
		t.Errorf("closed %v", p.closed)
	}
}
