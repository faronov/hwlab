package app

import (
	"context"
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
	start   func(ctx context.Context, req *pluginv1.StartCaptureRequest) error
	stop    func(id string, abandon bool) (*pluginv1.StopCaptureResponse, error)
	stream  func(ctx context.Context) // nil: the stream ends at once

	mu      sync.Mutex
	opened  []map[string]any
	started []map[string]any
	uses    []pluginv1.ConfigUse
	closed  []string
	open    func(id string)
	calls   []*pluginv1.InvokeRequest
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
func (s *stub) OpenDevice(_ context.Context, id string, cfg map[string]any) error {
	if s.open != nil {
		s.open(id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opened = append(s.opened, cfg)
	return nil
}
func (s *stub) CloseDevice(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = append(s.closed, id)
	return nil
}
func (s *stub) StartCapture(ctx context.Context, req *pluginv1.StartCaptureRequest) (*pluginv1.StartCaptureResponse, error) {
	s.mu.Lock()
	s.started = append(s.started, req.GetConfig().AsMap())
	s.mu.Unlock()
	if s.start != nil {
		if err := s.start(ctx, req); err != nil {
			return nil, err
		}
	}
	return &pluginv1.StartCaptureResponse{}, nil
}
func (s *stub) StopCapture(_ context.Context, id string, abandon bool) (*pluginv1.StopCaptureResponse, error) {
	if s.stop != nil {
		return s.stop(id, abandon)
	}
	return &pluginv1.StopCaptureResponse{}, nil
}
func (s *stub) StreamEvents(ctx context.Context, _ string, _ func(*pluginv1.EventBatch) error) error {
	if s.stream != nil {
		s.stream(ctx)
	}
	return nil
}
func (s *stub) Invoke(_ context.Context, req *pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, req)
	return &pluginv1.InvokeResponse{}, nil
}
func (s *stub) Done() <-chan struct{}       { return s.done }
func (s *stub) Close(context.Context) error { return nil }
