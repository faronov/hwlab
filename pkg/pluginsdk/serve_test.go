package pluginsdk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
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

// lab has devices whose names say how they behave; it records what happened.
type lab struct {
	Plugin
	mu    sync.Mutex
	log   []string
	enter chan struct{} // an open of "opening" has begun
	leave chan struct{} // and may go on
}

func (p *lab) note(s string) { p.mu.Lock(); p.log = append(p.log, s); p.mu.Unlock() }
func (p *lab) history() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return " " + strings.Join(p.log, " ") + " "
}

func (p *lab) OpenDevice(_ context.Context, id string, _ map[string]any) error {
	if id == "opening" {
		close(p.enter)
		<-p.leave
	}
	return nil
}

func (p *lab) CloseDevice(_ context.Context, id string) error {
	p.note("close:" + id)
	switch id {
	case "stuck":
		select {}
	case "broken":
		return errors.New("no answer")
	case "panics":
		panic("nil map")
	}
	return nil
}

func (p *lab) StartCapture(ctx context.Context, req CaptureRequest, _ *Sink) (Capture, *CaptureStart, error) {
	return &labCapture{ctx: ctx, p: p, id: req.DeviceID}, nil, nil
}

type labCapture struct {
	ctx context.Context
	p   *lab
	id  string
}

func (c *labCapture) Wait() error {
	<-c.ctx.Done()
	if c.id == "endless" {
		select {}
	}
	time.Sleep(20 * time.Millisecond)
	c.p.note("ended:" + c.id)
	return nil
}
func (c *labCapture) Result() *pluginv1.StopCaptureResponse { return nil }

// A core that is gone closes nothing any more, so the plugin does, whatever one
// of its devices does meanwhile.
func TestShutdownClosesEveryOpenDevice(t *testing.T) {
	defer func(s, c time.Duration) { settleTimeout, closeTimeout = s, c }(settleTimeout, closeTimeout)
	settleTimeout, closeTimeout = 300*time.Millisecond, 300*time.Millisecond
	ctx := context.Background()
	p := &lab{enter: make(chan struct{}), leave: make(chan struct{})}
	s := newServer(ctx, p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	open := func(id string) error {
		_, err := s.OpenDevice(ctx, &pluginv1.OpenDeviceRequest{DeviceId: id})
		return err
	}
	for _, id := range []string{"supply", "closed", "stuck", "broken", "panics", "streaming", "endless"} {
		if err := open(id); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"streaming", "endless"} {
		if _, err := s.StartCapture(ctx, &pluginv1.StartCaptureRequest{DeviceId: id, CaptureId: id}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CloseDevice(ctx, &pluginv1.CloseDeviceRequest{DeviceId: "closed"}); err != nil {
		t.Fatal(err)
	}
	late := make(chan error, 1)
	go func() { late <- open("opening") }()
	wait(t, p.enter, "the open did not begin")

	done := make(chan struct{})
	go func() { s.closeAll(); close(done) }()
	time.AfterFunc(50*time.Millisecond, func() { close(p.leave) })
	wait(t, done, "the shutdown hangs with one of the devices")
	if err := <-late; err != nil {
		t.Errorf("an open in progress: %v", err)
	}
	got := p.history()
	for _, id := range []string{"supply", "closed", "stuck", "broken", "panics", "streaming", "endless", "opening"} {
		if n := strings.Count(got, " close:"+id+" "); n != 1 {
			t.Errorf("%s was closed %d times", id, n)
		}
	}
	if strings.Index(got, "ended:streaming") > strings.Index(got, "close:streaming") {
		t.Errorf("closed before its capture had ended:%s", got)
	}
	if err := open("supply"); status.Code(err) != codes.Unavailable {
		t.Errorf("an open during the shutdown: %v", err)
	}
}
