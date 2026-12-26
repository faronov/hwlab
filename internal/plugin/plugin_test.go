package plugin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/apperr"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"

	"github.com/faronov/hwlab/internal/testutil"
	"github.com/faronov/hwlab/plugins/fake"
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

// However the loss of the plugin shows, a call that can change the hardware
// has an unknown outcome; an orderly refusal and a safe call keep their error.
func TestInterruptedDangerousCallHasAnUnknownOutcome(t *testing.T) {
	m := newManager(t)
	b, err := m.Get(context.Background(), "fake")
	if err != nil {
		t.Fatal(err)
	}
	p := b.(*process)
	slow := &pluginv1.InvokeRequest{DeviceId: "debug0", Capability: pluginv1.CapFlashProgramming, Method: "read"}
	if slow.Args, err = structpb.NewStruct(map[string]any{"delay_ms": 60000.0}); err != nil {
		t.Fatal(err)
	}
	unknown := func(err error) bool { c, _ := apperr.CodeOf(err); return c == apperr.UnknownOutcome }

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := Invoke(ctx, b, slow, true); !unknown(err) {
		t.Errorf("cut off: %v", err)
	}
	<-ctx.Done() // the plugin's side can see the deadline a moment earlier
	if _, err := Invoke(ctx, b, slow, true); unknown(err) || err == nil {
		t.Errorf("never sent: %v", err)
	}
	bad := &pluginv1.InvokeRequest{DeviceId: "power0", Capability: pluginv1.CapPowerSource, Method: "set_voltage"}
	if _, err := Invoke(context.Background(), b, bad, true); unknown(err) || err == nil {
		t.Errorf("refused by the plugin: %v", err)
	}
	time.AfterFunc(200*time.Millisecond, func() { _ = p.cmd.Process.Kill() })
	if _, err := Invoke(context.Background(), b, slow, true); !unknown(err) {
		t.Errorf("killed during the call: %v", err)
	}
	if _, err := Invoke(context.Background(), b, slow, false); unknown(err) || !errors.Is(err, ErrCrashed) {
		t.Errorf("safe call: %v", err)
	}
	soon, stop := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer stop()
	if !unknown(Outcome(soon, true, "x", status.Error(codes.DeadlineExceeded, "stream terminated by RST_STREAM"))) {
		t.Error("a deadline that the other side saw first is not an unknown outcome")
	}
	for name, err := range map[string]error{
		"connection lost": fmt.Errorf("x: %w", ErrLost),
		"handler panic":   status.Error(codes.Internal, "plugin panic: index out of range"),
		"probe unplugged": status.Error(codes.Unavailable, "DEVICE_GONE: read: no such device"),
	} {
		if !unknown(Outcome(context.Background(), true, "x", err)) {
			t.Errorf("%s is not an unknown outcome", name)
		}
	}
}

const killedCoreEnv = "HWLAB_TEST_KILLED_CORE"

// killedCore is the core of TestKilledCoreLeavesNoDeviceOpen: it opens a device,
// starts a capture on another one and says so. It never closes them.
func killedCore(t *testing.T, plugins string) {
	ctx := context.Background()
	m := NewManager(Options{Paths: []string{plugins}, CoreVersion: "test", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	m.Discover()
	b, err := m.Get(ctx, "fake")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{fake.DevControl, fake.DevPower} {
		if err := b.OpenDevice(ctx, id, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.StartCapture(ctx, &pluginv1.StartCaptureRequest{DeviceId: fake.DevPower, CaptureId: "c"}); err != nil {
		t.Fatal(err)
	}
	fmt.Println("ready")
	select {}
}

// Nobody closes the devices of a core that was killed, and nobody reads the
// messages of its plugins any more. The plugin closes them itself and exits.
func TestKilledCoreLeavesNoDeviceOpen(t *testing.T) {
	if dir := os.Getenv(killedCoreEnv); dir != "" {
		killedCore(t, dir)
	}
	state := t.TempDir()
	core := exec.Command(os.Args[0], "-test.run=^TestKilledCoreLeavesNoDeviceOpen$")
	core.Env = append(os.Environ(), killedCoreEnv+"="+testutil.BuildFakePlugin(t), fake.StateDirEnv+"="+state)
	core.Stderr = os.Stderr
	out, err := core.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := core.Start(); err != nil {
		t.Fatal(err)
	}
	line := make([]byte, len("ready"))
	_, rerr := io.ReadFull(out, line)
	kerr := core.Process.Kill()
	_ = core.Wait()
	if rerr != nil || kerr != nil || string(line) != "ready" {
		t.Fatalf("the core said %q: %v %v", line, rerr, kerr)
	}
	for _, id := range []string{fake.DevControl, fake.DevPower} {
		var got []byte
		for deadline := time.Now().Add(20 * time.Second); string(got) != "closed" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			got, _ = os.ReadFile(filepath.Join(state, id))
		}
		if string(got) != "closed" {
			t.Errorf("%s stayed %q after the core was killed", id, got)
		}
	}
}
