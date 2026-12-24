package plugin

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc"

	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

type openClient struct {
	pluginv1.PluginClient
	open func(ctx context.Context) error
}

func (c openClient) OpenDevice(ctx context.Context, _ *pluginv1.OpenDeviceRequest, _ ...grpc.CallOption) (*pluginv1.OpenDeviceResponse, error) {
	return &pluginv1.OpenDeviceResponse{}, c.open(ctx)
}

// Giving up on an open hides whether the device is open now. The answer is
// waited for, but not forever.
func TestCancelledOpenStillAnswers(t *testing.T) {
	old := openGrace
	openGrace = 50 * time.Millisecond
	defer func() { openGrace = old }()
	ctx, cancel := context.WithCancel(context.Background())
	p := &process{done: make(chan struct{}), cli: openClient{open: func(octx context.Context) error {
		cancel()
		return octx.Err()
	}}}
	if err := p.OpenDevice(ctx, "d", nil); err != nil {
		t.Errorf("the device is open, but: %v", err)
	}

	ctx, cancel = context.WithCancel(context.Background())
	p.cli = openClient{open: func(octx context.Context) error {
		cancel()
		select {
		case <-octx.Done():
			return octx.Err()
		case <-time.After(10 * time.Second):
			return nil
		}
	}}
	if err := p.OpenDevice(ctx, "d", nil); err == nil {
		t.Error("a hanging open was not given up")
	}
}
