package app

import (
	"context"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/plugin"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// stub is an in-process plugin whose behaviour a test decides. It records what
// reached the "hardware".
type stub struct {
	info    *pluginv1.PluginInfo
	devs    []*pluginv1.Device
	prepare func(cfg map[string]any) (*pluginv1.PrepareConfigResponse, error)
	open    func(ctx context.Context) error
	// openDevice is like open, for tests that tell the devices apart.
	openDevice func(id string) error
	start      func(ctx context.Context, req *pluginv1.StartCaptureRequest) error
	stop       func(id string, abandon bool) (*pluginv1.StopCaptureResponse, error)
	invoke     func(ctx context.Context, req *pluginv1.InvokeRequest) error
	close      func(id string) error
	stream     func(ctx context.Context)       // nil: the stream ends at once
	batches    map[string]*pluginv1.EventBatch // by alias: what its stream sends
	planned    []int64                         // duration_ns of every start

	mu      sync.Mutex
	opened  []map[string]any
	started []map[string]any
	uses    []pluginv1.ConfigUse
	closed  []string
	calls   []*pluginv1.InvokeRequest
	log     []string // what happened, in order
	done    chan struct{}
}

func stubDevice(id string, caps ...string) *pluginv1.Device {
	d := &pluginv1.Device{Id: id, Name: "stub " + id}
	for _, c := range caps {
		d.Capabilities = append(d.Capabilities, &pluginv1.Capability{Id: c, Version: 1})
	}
	return d
}

func addStub(t *testing.T, a *App, s *stub) *stub {
	t.Helper()
	s.done = make(chan struct{})
	if s.info == nil {
		s.info = &pluginv1.PluginInfo{}
	}
	s.info.Id = "stub"
	if s.devs == nil {
		s.devs = []*pluginv1.Device{stubDevice("d0", pluginv1.CapTimedCapture, pluginv1.CapDebugProbe)}
	}
	a.Plugins.RegisterBuiltin("stub", func() (plugin.Backend, error) { return s, nil })
	return s
}

func (s *stub) Info() *pluginv1.PluginInfo { return s.info }
func (s *stub) ListDevices(context.Context) ([]*pluginv1.Device, error) {
	return s.devs, nil
}
func (s *stub) PrepareConfig(_ context.Context, _ string, cfg map[string]any, use pluginv1.ConfigUse) (*pluginv1.PrepareConfigResponse, error) {
	s.mu.Lock()
	s.uses = append(s.uses, use)
	s.mu.Unlock()
	if s.prepare != nil {
		return s.prepare(cfg)
	}
	c, err := structpb.NewStruct(cfg)
	return &pluginv1.PrepareConfigResponse{Config: c}, err
}
func (s *stub) note(what string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = append(s.log, what)
}
func (s *stub) history() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.log, " ")
}
func (s *stub) OpenDevice(ctx context.Context, id string, cfg map[string]any) error {
	s.mu.Lock()
	s.opened = append(s.opened, cfg)
	s.mu.Unlock()
	if s.open != nil {
		return s.open(ctx)
	}
	if s.openDevice != nil {
		return s.openDevice(id)
	}
	return nil
}
func (s *stub) CloseDevice(_ context.Context, id string) error {
	s.note("close:" + id)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = append(s.closed, id)
	if s.close != nil {
		return s.close(id)
	}
	return nil
}
func (s *stub) StartCapture(ctx context.Context, req *pluginv1.StartCaptureRequest) (*pluginv1.StartCaptureResponse, error) {
	s.mu.Lock()
	s.started = append(s.started, req.GetConfig().AsMap())
	s.planned = append(s.planned, req.GetDurationNs())
	s.mu.Unlock()
	if s.start != nil {
		return &pluginv1.StartCaptureResponse{}, s.start(ctx, req)
	}
	return &pluginv1.StartCaptureResponse{}, nil
}
func (s *stub) StopCapture(_ context.Context, id string, abandon bool) (*pluginv1.StopCaptureResponse, error) {
	_, alias, _ := strings.Cut(id, "/")
	s.note("stop:" + alias)
	if s.stop != nil {
		return s.stop(id, abandon)
	}
	return &pluginv1.StopCaptureResponse{}, nil
}
func (s *stub) StreamEvents(ctx context.Context, id string, fn func(*pluginv1.EventBatch) error) error {
	_, alias, _ := strings.Cut(id, "/")
	if b := s.batches[alias]; b != nil {
		return fn(b)
	}
	if s.stream != nil {
		s.stream(ctx)
	}
	return nil
}
func (s *stub) Invoke(ctx context.Context, req *pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
	s.mu.Lock()
	s.calls = append(s.calls, req)
	s.mu.Unlock()
	if s.invoke != nil {
		err := s.invoke(ctx, req)
		s.note("done:" + req.GetMethod())
		return &pluginv1.InvokeResponse{}, err
	}
	return &pluginv1.InvokeResponse{}, nil
}
func (s *stub) Done() <-chan struct{}       { return s.done }
func (s *stub) Close(context.Context) error { return nil }
