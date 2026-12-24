package plugin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"

	"github.com/faronov/hwlab/internal/testutil"
)

func newManager(t *testing.T) *Manager {
	t.Helper()
	m := NewManager(Options{Paths: []string{testutil.BuildFakePlugin(t)}, CoreVersion: "test", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	m.Discover()
	t.Cleanup(func() { m.Close(context.Background()) })
	return m
}

func TestLaunchHandshakeAndList(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m := newManager(t)
	if ids := m.IDs(); len(ids) != 1 || ids[0] != "fake" {
		t.Fatalf("ids = %v", ids)
	}
	b, err := m.Get(ctx, "fake")
	if err != nil {
		t.Fatal(err)
	}
	if b.Info().GetId() != "fake" || b.Info().GetProtocolVersion() != pluginv1.ProtocolVersion {
		t.Errorf("info = %v", b.Info())
	}
	devs, err := b.ListDevices(ctx)
	if err != nil || len(devs) == 0 {
		t.Fatalf("devices = %v, err = %v", devs, err)
	}
	if b2, _ := m.Get(ctx, "fake"); b2 != b {
		t.Error("a healthy plugin must be reused, not relaunched")
	}
	if _, err := m.Get(ctx, "nope"); err == nil {
		t.Error("unknown plugin must fail")
	}
}

func TestCrashIsReportedAndPluginRelaunched(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m := newManager(t)
	b, err := m.Get(ctx, "fake")
	if err != nil {
		t.Fatal(err)
	}
	p := b.(*process)
	p.kill()
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done() not closed after the process died")
	}
	if _, err := b.ListDevices(ctx); !errors.Is(err, ErrCrashed) {
		t.Errorf("call on dead plugin = %v, want ErrCrashed", err)
	}
	b2, err := m.Get(ctx, "fake")
	if err != nil {
		t.Fatalf("relaunch: %v", err)
	}
	if b2 == b {
		t.Fatal("dead plugin must be replaced")
	}
	if devs, err := b2.ListDevices(ctx); err != nil || len(devs) == 0 {
		t.Errorf("relaunched plugin unusable: %v %v", devs, err)
	}
}

func TestUnavailableFromALivePluginIsNotACrash(t *testing.T) {
	p := &process{info: &pluginv1.PluginInfo{Id: "probe"}, done: make(chan struct{})}
	gone := status.Error(codes.Unavailable, "SWD_NO_ACK: no acknowledge from the target")
	err := p.wrap("invoke", gone)
	if errors.Is(err, ErrCrashed) || status.Code(errors.Unwrap(err)) != codes.Unavailable {
		t.Errorf("a plugin's own Unavailable was reported as a crash: %v", err)
	}
	close(p.done)
	if err := p.wrap("invoke", gone); !errors.Is(err, ErrCrashed) {
		t.Errorf("an exited plugin must be reported as crashed: %v", err)
	}
}

func TestBuiltinBackend(t *testing.T) {
	m := NewManager(Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	called := 0
	m.RegisterBuiltin("b", func() (Backend, error) { called++; return nil, errors.New("boom") })
	if _, err := m.Get(context.Background(), "b"); err == nil || called != 1 {
		t.Errorf("builtin factory error must surface: %v (called %d)", err, called)
	}
}

// A core and a plugin of different builds do not work together: the older one
// lacks checks the newer one relies on.
func TestPluginOfAnotherBuildIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	exe := filepath.Join(t.TempDir(), "hwlab-plugin-old")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho 'HWLAB-PLUGIN|1|unix|/nowhere'\nsleep 5\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := launch(context.Background(), exe, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err == nil || !strings.Contains(err.Error(), "make build") {
		t.Errorf("%v", err)
	}
}
