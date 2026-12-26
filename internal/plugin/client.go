package plugin

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
)

// LaunchTimeoutEnv overrides how long a plugin may take to start and answer
// the handshake (a Go duration such as 60s; default 15s). A busy host, or one
// that scans every new executable on its first start, can need more.
const LaunchTimeoutEnv = "HWLAB_PLUGIN_LAUNCH_TIMEOUT"

func launchTimeout() time.Duration {
	if d, err := time.ParseDuration(os.Getenv(LaunchTimeoutEnv)); err == nil && d > 0 {
		return d
	}
	return defaultLaunchTimeout
}

const (
	defaultLaunchTimeout = 15 * time.Second
	shutdownTimeout      = 3 * time.Second
	// exitTimeout is how long a plugin may take to exit once it was told to: it
	// ends its captures and closes its devices first.
	exitTimeout = pluginsdk.ShutdownTimeout + 5*time.Second
	// crashGrace is how long an Unavailable answer waits for the process to
	// be seen exiting before it is reported as the plugin's own error.
	crashGrace = 250 * time.Millisecond
)

// process is a running plugin executable with its gRPC client.
type process struct {
	path string
	info *pluginv1.PluginInfo
	log  *slog.Logger

	cmd     *exec.Cmd
	stdin   interface{ Close() error }
	conn    *grpc.ClientConn
	cli     pluginv1.PluginClient
	sockDir string

	done    chan struct{}
	exitErr error
	once    sync.Once
}

// launch starts the executable, waits for the handshake line, connects and
// performs the Handshake RPC.
func launch(ctx context.Context, path, coreVersion string, log *slog.Logger) (*process, error) {
	dir, err := os.MkdirTemp("", "hwl")
	if err != nil {
		return nil, fmt.Errorf("create socket dir: %w", err)
	}
	cleanupStartup := func(primary error) error {
		if err := os.RemoveAll(dir); err != nil {
			return errors.Join(primary, fmt.Errorf("remove plugin socket directory: %w", err))
		}
		return primary
	}
	sock := filepath.Join(dir, "p.sock")
	cmd := exec.Command(path)
	cmd.Env = append(os.Environ(), pluginv1.EnvSocket+"="+sock, pluginv1.EnvWatchStdin+"=1")
	ownProcessGroup(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, cleanupStartup(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, cleanupStartup(err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, cleanupStartup(err)
	}
	if err := cmd.Start(); err != nil {
		return nil, cleanupStartup(fmt.Errorf("start %s: %w", path, err))
	}
	p := &process{path: path, log: log.With("plugin_exe", filepath.Base(path)), cmd: cmd, stdin: stdin, sockDir: dir, done: make(chan struct{})}

	go func() { // forward plugin stderr into structured logs
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			p.log.Debug("plugin stderr", "line", sc.Text())
		}
	}()
	lineCh := make(chan string, 1)
	go func() {
		br := bufio.NewReader(stdout)
		line, _ := br.ReadString('\n')
		lineCh <- strings.TrimSpace(line)
		for { // keep draining so the plugin never blocks on stdout
			if _, err := br.ReadString('\n'); err != nil {
				return
			}
		}
	}()
	go func() {
		p.exitErr = cmd.Wait()
		close(p.done)
	}()

	fail := func(err error) (*process, error) {
		p.kill()
		return nil, err
	}

	select {
	case line := <-lineCh:
		parts := strings.Split(line, "|")
		if len(parts) != 4 || parts[0] != pluginv1.HandshakePrefix || parts[2] != "unix" {
			return fail(fmt.Errorf("%s: invalid handshake line %q", filepath.Base(path), line))
		}
		if v, err := strconv.Atoi(parts[1]); err != nil || uint32(v) != pluginv1.ProtocolVersion {
			return fail(versionMismatch(filepath.Base(path), parts[1]))
		}
		sock = parts[3]
	case <-p.done:
		if p.exitErr != nil {
			return fail(fmt.Errorf("%s exited during startup: %w", filepath.Base(path), p.exitErr))
		}
		return fail(fmt.Errorf("%s exited during startup without a handshake", filepath.Base(path)))
	case <-time.After(launchTimeout()):
		return fail(fmt.Errorf("%s: timeout waiting for handshake line", filepath.Base(path)))
	case <-ctx.Done():
		return fail(ctx.Err())
	}

	conn, err := grpc.NewClient("unix:"+sock, grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(64<<20), grpc.MaxCallSendMsgSize(64<<20)))
	if err != nil {
		return fail(fmt.Errorf("dial plugin: %w", err))
	}
	p.conn, p.cli = conn, pluginv1.NewPluginClient(conn)

	hctx, cancel := context.WithTimeout(ctx, launchTimeout())
	defer cancel()
	resp, err := p.cli.Handshake(hctx, &pluginv1.HandshakeRequest{CoreProtocolVersion: pluginv1.ProtocolVersion, CoreVersion: coreVersion})
	if err != nil {
		return fail(fmt.Errorf("handshake with %s: %w", filepath.Base(path), err))
	}
	info := resp.GetInfo()
	if info.GetId() == "" {
		return fail(fmt.Errorf("%s: plugin returned empty id", filepath.Base(path)))
	}
	if info.GetProtocolVersion() != pluginv1.ProtocolVersion {
		return fail(versionMismatch(info.GetId(), fmt.Sprint(info.GetProtocolVersion())))
	}
	p.info = info
	p.log = p.log.With("plugin", info.GetId())
	return p, nil
}

func versionMismatch(plugin, got string) error {
	return fmt.Errorf("%s speaks plugin protocol %q, this core %d: they are from different builds, which is not safe; build core and plugins together (make build)", plugin, got, pluginv1.ProtocolVersion)
}

func (p *process) kill() {
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	p.cleanup()
}

func (p *process) cleanup() {
	p.once.Do(func() {
		if p.conn != nil {
			if err := p.conn.Close(); err != nil {
				p.log.Warn("close plugin connection", "err", err)
			}
		}
		if err := os.RemoveAll(p.sockDir); err != nil {
			p.log.Warn("remove plugin socket directory", "err", err)
		}
	})
}

func (p *process) wrap(op string, err error) error {
	if err == nil {
		return nil
	}
	select {
	case <-p.done:
		if p.exitErr != nil {
			return fmt.Errorf("%s %s: %w (%w)", p.info.GetId(), op, ErrCrashed, p.exitErr)
		}
		return fmt.Errorf("%s %s: %w", p.info.GetId(), op, ErrCrashed)
	default:
	}
	if st, ok := status.FromError(err); ok && st.Code() == codes.Unavailable {
		// Plugins return Unavailable themselves too (a device that went away,
		// a target that does not answer). Only a process that exits is a
		// crash; a broken connection to a dying one shows that quickly.
		select {
		case <-p.done:
			return fmt.Errorf("%s %s: %w: %w", p.info.GetId(), op, ErrCrashed, err)
		case <-time.After(crashGrace):
		}
		// An answer of the plugin leaves the connection up.
		if p.conn != nil && p.conn.GetState() != connectivity.Ready {
			return fmt.Errorf("%s %s: %w: %w", p.info.GetId(), op, ErrLost, err)
		}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%s %s: %w", p.info.GetId(), op, err)
}

// Backend implementation -----------------------------------------------------

func (p *process) Info() *pluginv1.PluginInfo { return p.info }
func (p *process) Done() <-chan struct{}      { return p.done }

func (p *process) ListDevices(ctx context.Context) ([]*pluginv1.Device, error) {
	r, err := p.cli.ListDevices(ctx, &pluginv1.ListDevicesRequest{})
	if err != nil {
		return nil, p.wrap("list devices", err)
	}
	return r.GetDevices(), nil
}

func (p *process) PrepareConfig(ctx context.Context, id string, cfg map[string]any, use pluginv1.ConfigUse) (*pluginv1.PrepareConfigResponse, error) {
	s, err := structpb.NewStruct(cfg)
	if err != nil {
		return nil, fmt.Errorf("encode device config: %w", err)
	}
	r, err := p.cli.PrepareConfig(ctx, &pluginv1.PrepareConfigRequest{DeviceId: id, Config: s, Use: use})
	return r, p.wrap("prepare config", err)
}

// openGrace is how long an open whose caller gave up may still take to answer.
// Until then its outcome is known; afterwards the plugin closes the device
// itself when the open succeeds (pkg/pluginsdk).
var openGrace = 10 * time.Second

func (p *process) OpenDevice(ctx context.Context, id string, cfg map[string]any) error {
	s, err := structpb.NewStruct(cfg)
	if err != nil {
		return fmt.Errorf("encode device config: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	octx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	grace := openGrace
	defer context.AfterFunc(ctx, func() {
		select {
		case <-time.After(grace):
			cancel()
		case <-octx.Done():
		}
	})()
	_, err = p.cli.OpenDevice(octx, &pluginv1.OpenDeviceRequest{DeviceId: id, Config: s})
	return p.wrap("open device", err)
}

func (p *process) CloseDevice(ctx context.Context, id string) error {
	_, err := p.cli.CloseDevice(ctx, &pluginv1.CloseDeviceRequest{DeviceId: id})
	return p.wrap("close device", err)
}

func (p *process) StartCapture(ctx context.Context, req *pluginv1.StartCaptureRequest) (*pluginv1.StartCaptureResponse, error) {
	r, err := p.cli.StartCapture(ctx, req)
	return r, p.wrap("start capture", err)
}

func (p *process) StopCapture(ctx context.Context, id string, abandon bool) (*pluginv1.StopCaptureResponse, error) {
	r, err := p.cli.StopCapture(ctx, &pluginv1.StopCaptureRequest{CaptureId: id, Abandon: abandon})
	return r, p.wrap("stop capture", err)
}

func (p *process) StreamEvents(ctx context.Context, id string, fn func(*pluginv1.EventBatch) error) error {
	st, err := p.cli.StreamEvents(ctx, &pluginv1.StreamEventsRequest{CaptureId: id})
	if err != nil {
		return p.wrap("stream events", err)
	}
	for {
		b, err := st.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return p.wrap("stream events", err)
		}
		if err := fn(b); err != nil {
			return err
		}
	}
}

func (p *process) Invoke(ctx context.Context, req *pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
	r, err := p.cli.Invoke(ctx, req)
	return r, p.wrap("invoke", err)
}

func (p *process) Close(ctx context.Context) error {
	select {
	case <-p.done:
		p.cleanup()
		return nil
	default:
	}
	sctx, cancel := context.WithTimeout(ctx, shutdownTimeout)
	_, _ = p.cli.Shutdown(sctx, &pluginv1.ShutdownRequest{})
	cancel()
	_ = p.stdin.Close()
	select {
	case <-p.done:
	case <-time.After(exitTimeout):
		p.log.Warn("plugin did not exit, killing")
		_ = p.cmd.Process.Kill()
		<-p.done
	}
	p.cleanup()
	return nil
}
