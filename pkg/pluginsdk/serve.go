package pluginsdk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"sync"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// Main serves p and exits the process. Typical plugin main():
//
//	func main() { pluginsdk.Main(myPlugin{}) }
func Main(p Plugin) {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := Serve(context.Background(), p, log); err != nil {
		log.Error("plugin exited with error", "err", err)
		os.Exit(1)
	}
}

// ShutdownTimeout bounds the end of a plugin: ending its captures and closing
// every device that is still open.
const ShutdownTimeout = 10 * time.Second

// Within ShutdownTimeout, by device and at the same time for all of them:
// variables for tests.
var (
	settleTimeout = 7 * time.Second // for its captures and calls to end
	closeTimeout  = 6 * time.Second // for closing it
)

// Serve runs the plugin until the core disconnects, Shutdown is called, the
// context ends or a termination signal arrives. Then it ends the captures and
// closes the devices that are still open, so that a core that was killed leaves
// nothing powered or held. Startup and socket cleanup failures are returned
// without discarding the original serving error.
func Serve(ctx context.Context, p Plugin, log *slog.Logger) (serveErr error) {
	sockPath := os.Getenv(pluginv1.EnvSocket)
	if sockPath == "" {
		dir, err := os.MkdirTemp("", "hwl")
		if err != nil {
			return fmt.Errorf("create socket dir: %w", err)
		}
		defer func() {
			if err := os.RemoveAll(dir); err != nil {
				serveErr = errors.Join(serveErr, fmt.Errorf("remove plugin socket directory: %w", err))
			}
		}()
		sockPath = filepath.Join(dir, "p.sock")
	}
	lis, err := net.Listen("unix", sockPath)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", sockPath, err)
	}
	defer func() {
		if err := os.Remove(sockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			serveErr = errors.Join(serveErr, fmt.Errorf("remove plugin socket: %w", err))
		}
	}()
	defer func() {
		if err := lis.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			serveErr = errors.Join(serveErr, fmt.Errorf("close plugin listener: %w", err))
		}
	}()

	// When the core is killed nobody reads our stderr any more. Unless SIGPIPE is
	// asked for, the next log line would then end the process on the spot.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := newServer(ctx, p, log)
	gs := grpc.NewServer(
		grpc.ChainUnaryInterceptor(recoverUnary(log)),
		grpc.ChainStreamInterceptor(recoverStream(log)),
		grpc.MaxRecvMsgSize(64<<20), grpc.MaxSendMsgSize(64<<20),
	)
	pluginv1.RegisterPluginServer(gs, srv)

	if os.Getenv(pluginv1.EnvWatchStdin) != "" {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin) // returns on EOF: core is gone
			log.Info("stdin closed, shutting down")
			stop()
		}()
	}
	go func() {
		select {
		case <-ctx.Done():
		case <-srv.shutdown:
		}
		srv.closeAll()
		done := make(chan struct{})
		go func() { gs.GracefulStop(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			gs.Stop()
		}
	}()

	// The core waits for exactly this line.
	if _, err := fmt.Fprintf(os.Stdout, "%s|%d|unix|%s\n", pluginv1.HandshakePrefix, pluginv1.ProtocolVersion, sockPath); err != nil {
		return fmt.Errorf("write plugin handshake: %w", err)
	}
	if err := gs.Serve(lis); err != nil && ctx.Err() == nil {
		srv.closeAll()
		return err
	}
	return nil
}

var errAbandoned = errors.New("capture start abandoned")

type captureState struct {
	device    string
	cancel    context.CancelCauseFunc
	sink      *Sink
	delivered bool // the core got the answer to the start; guarded by server.mu
	done      chan struct{}
	result    *pluginv1.StopCaptureResponse
	err       error
}

type server struct {
	pluginv1.UnimplementedPluginServer
	p        Plugin
	log      *slog.Logger
	baseCtx  context.Context
	shutdown chan struct{}
	once     sync.Once

	mu       sync.Mutex
	captures map[string]*captureState
	devices  map[string]*deviceState
	closing  bool // set once; no new open, capture or call after it
}

// deviceState is what the server knows about one device; guarded by server.mu.
type deviceState struct {
	open  bool
	calls sync.WaitGroup // opens, closes and invokes in progress
}

var errClosing = status.Error(codes.Unavailable, "the plugin is shutting down")

func newServer(ctx context.Context, p Plugin, log *slog.Logger) *server {
	return &server{p: p, log: log, baseCtx: ctx, shutdown: make(chan struct{}), captures: map[string]*captureState{}, devices: map[string]*deviceState{}}
}

// begin registers a call on a device, unless the plugin is shutting down.
func (s *server) begin(id string) (end func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return nil, errClosing
	}
	d := s.devices[id]
	if d == nil {
		d = &deviceState{}
		s.devices[id] = d
	}
	d.calls.Add(1)
	return d.calls.Done, nil
}

func (s *server) setOpen(id string, open bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices[id].open = open
}

// closeAll ends every capture and closes every open device. It returns after
// ShutdownTimeout at the latest, whatever the plugin does.
func (s *server) closeAll() {
	ctx, cancel := context.WithTimeout(context.Background(), ShutdownTimeout)
	defer cancel()
	s.mu.Lock()
	s.closing = true
	captures := map[string][]*captureState{}
	for _, c := range s.captures {
		c.cancel(errAbandoned)
		captures[c.device] = append(captures[c.device], c)
		if s.devices[c.device] == nil {
			s.devices[c.device] = &deviceState{}
		}
	}
	devices := maps.Clone(s.devices)
	s.mu.Unlock()
	var wg sync.WaitGroup
	for id, d := range devices {
		wg.Add(1)
		go func() {
			defer wg.Done()
			within(ctx, settleTimeout, func(context.Context) {
				d.calls.Wait()
				for _, c := range captures[id] {
					<-c.done
				}
			})
			s.mu.Lock()
			open := d.open
			s.mu.Unlock()
			if !open {
				return
			}
			var err error
			if !within(ctx, closeTimeout, func(ctx context.Context) { err = s.close(ctx, id) }) {
				s.log.Error("closing a device at shutdown did not end in time", "device", id)
			} else if err != nil {
				s.log.Error("closing a device at shutdown failed", "device", id, "err", err)
			}
		}()
	}
	wg.Wait()
}

// within waits for f, which may ignore its context, no longer than limit.
func within(ctx context.Context, limit time.Duration, f func(context.Context)) bool {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); f(ctx) }()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

// close closes a device of the plugin. One that failed to close still counts as
// open: closing it is tried again at shutdown.
func (s *server) close(ctx context.Context, id string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("panic while closing a device", "device", id, "panic", r, "stack", string(debug.Stack()))
			err = status.Errorf(codes.Internal, "plugin panic: %v", r)
		}
	}()
	if err := s.p.CloseDevice(ctx, id); err != nil {
		return err
	}
	s.setOpen(id, false)
	return nil
}

func (s *server) Handshake(_ context.Context, req *pluginv1.HandshakeRequest) (*pluginv1.HandshakeResponse, error) {
	if v := req.GetCoreProtocolVersion(); v != pluginv1.ProtocolVersion {
		return nil, status.Errorf(codes.FailedPrecondition, "this plugin speaks protocol %d, the core %d: build core and plugins together (make build)", pluginv1.ProtocolVersion, v)
	}
	info := proto.Clone(s.p.Info()).(*pluginv1.PluginInfo)
	info.ProtocolVersion = pluginv1.ProtocolVersion
	return &pluginv1.HandshakeResponse{Info: info}, nil
}

func (s *server) ListDevices(ctx context.Context, _ *pluginv1.ListDevicesRequest) (*pluginv1.ListDevicesResponse, error) {
	devs, err := s.p.ListDevices(ctx)
	if err != nil {
		return nil, toStatus(err)
	}
	return &pluginv1.ListDevicesResponse{Devices: devs}, nil
}

func (s *server) PrepareConfig(ctx context.Context, req *pluginv1.PrepareConfigRequest) (*pluginv1.PrepareConfigResponse, error) {
	cfg := structToMap(req.GetConfig())
	pc := &PreparedConfig{Config: cfg, Dangers: DeclaredDangers(s.p.Info(), cfg)}
	if p, ok := s.p.(ConfigPreparer); ok {
		var err error
		if pc, err = p.PrepareConfig(ctx, req.GetDeviceId(), cfg, req.GetUse()); err != nil {
			return nil, toStatus(err)
		}
	}
	out, err := structpb.NewStruct(pc.Config)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "encode prepared config: %v", err)
	}
	return &pluginv1.PrepareConfigResponse{Config: out, Dangers: pc.Dangers}, nil
}

func (s *server) OpenDevice(ctx context.Context, req *pluginv1.OpenDeviceRequest) (*pluginv1.OpenDeviceResponse, error) {
	end, err := s.begin(req.GetDeviceId())
	if err != nil {
		return nil, err
	}
	defer end()
	if err := s.p.OpenDevice(ctx, req.GetDeviceId(), structToMap(req.GetConfig())); err != nil {
		return nil, toStatus(err)
	}
	s.setOpen(req.GetDeviceId(), true)
	if ctx.Err() != nil {
		// Nobody learns that the device is open, so nobody would close it.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := s.close(cctx, req.GetDeviceId()); err != nil {
			s.log.Error("closing a device whose open was cancelled failed", "device", req.GetDeviceId(), "err", err)
		}
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	return &pluginv1.OpenDeviceResponse{}, nil
}

func (s *server) CloseDevice(ctx context.Context, req *pluginv1.CloseDeviceRequest) (*pluginv1.CloseDeviceResponse, error) {
	end, err := s.begin(req.GetDeviceId())
	if err != nil {
		return nil, err
	}
	defer end()
	if err := s.close(ctx, req.GetDeviceId()); err != nil {
		return nil, toStatus(err)
	}
	return &pluginv1.CloseDeviceResponse{}, nil
}

func (s *server) StartCapture(ctx context.Context, req *pluginv1.StartCaptureRequest) (*pluginv1.StartCaptureResponse, error) {
	clock := NewClock(req.GetSessionTimeNs())
	id := req.GetCaptureId()
	if id == "" {
		return nil, status.Error(codes.InvalidArgument, "capture_id required")
	}
	cctx, cancel := context.WithCancelCause(s.baseCtx)
	sink := newSink(DefaultSinkDepth)
	// Registered before the hardware is touched, so that StopCapture and
	// shutdown reach a capture that is still starting.
	st := &captureState{device: req.GetDeviceId(), cancel: cancel, sink: sink, done: make(chan struct{})}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		cancel(nil)
		return nil, errClosing
	}
	if _, ok := s.captures[id]; ok {
		s.mu.Unlock()
		cancel(nil)
		return nil, status.Error(codes.AlreadyExists, errCaptureExists.Error())
	}
	s.captures[id] = st
	s.mu.Unlock()
	started := false
	defer func() { // also after a panic in the plugin
		if started {
			return
		}
		cancel(errAbandoned)
		close(st.done) // StopCapture collects the outcome: the answer may not arrive
	}()
	cr := CaptureRequest{
		DeviceID: req.GetDeviceId(), CaptureID: id, Config: structToMap(req.GetConfig()),
		Duration: time.Duration(req.GetDurationNs()), ArtifactDir: req.GetArtifactDir(), Clock: clock,
	}
	if err := ctx.Err(); err != nil {
		s.forget(id, st)
		return nil, status.FromContextError(err).Err() // nothing was touched
	}
	capture, start, err := s.p.StartCapture(cctx, cr, sink)
	if err != nil {
		st.err = err
		return nil, toStatus(err)
	}
	started = true

	if cr.Duration > 0 {
		timer := time.AfterFunc(cr.Duration, func() { cancel(ErrStopped) })
		go func() { <-st.done; timer.Stop() }()
	}
	go func() {
		defer close(st.done)
		st.err = capture.Wait()
		st.result = capture.Result()
		sink.close()
	}()
	if ctx.Err() != nil {
		// The core gave up on this start: end the capture, or the device stays
		// armed or powered. StopCapture collects the outcome.
		cancel(errAbandoned)
		<-st.done
		return nil, status.FromContextError(ctx.Err()).Err()
	}

	resp := &pluginv1.StartCaptureResponse{StartedSessionNs: clock.Now()}
	if start != nil {
		resp.Streams = start.Streams
	}
	s.mu.Lock()
	st.delivered = true
	s.mu.Unlock()
	return resp, nil
}

func (s *server) forget(id string, st *captureState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.captures[id] == st {
		delete(s.captures, id)
	}
}

func (s *server) StopCapture(ctx context.Context, req *pluginv1.StopCaptureRequest) (*pluginv1.StopCaptureResponse, error) {
	s.mu.Lock()
	st, ok := s.captures[req.GetCaptureId()]
	cause := errAbandoned
	if ok && st.delivered && !req.GetAbandon() {
		cause = ErrStopped
	}
	s.mu.Unlock()
	if !ok {
		return nil, status.Errorf(codes.NotFound, "capture %q not found", req.GetCaptureId())
	}
	st.cancel(cause)
	select {
	case <-st.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s.forget(req.GetCaptureId(), st)
	res := st.result
	if res == nil {
		res = &pluginv1.StopCaptureResponse{}
	}
	if res.Stats == nil {
		res.Stats = &pluginv1.CaptureStats{}
	}
	res.Stats.DroppedBatches = st.sink.Dropped()
	if res.Error == "" && st.err != nil && !errors.Is(st.err, errAbandoned) && !errors.Is(st.err, context.Canceled) {
		res.Error = st.err.Error()
	}
	return res, nil
}

func (s *server) StreamEvents(req *pluginv1.StreamEventsRequest, stream grpc.ServerStreamingServer[pluginv1.EventBatch]) error {
	s.mu.Lock()
	st, ok := s.captures[req.GetCaptureId()]
	s.mu.Unlock()
	if !ok {
		return status.Errorf(codes.NotFound, "capture %q not found", req.GetCaptureId())
	}
	var lastDropped uint64
	for {
		select {
		case evs, open := <-st.sink.ch:
			if !open {
				// Final message carries any outstanding drop count.
				if d := st.sink.Dropped(); d != lastDropped {
					return stream.Send(&pluginv1.EventBatch{DroppedBatches: d - lastDropped})
				}
				return nil
			}
			d := st.sink.Dropped()
			if err := stream.Send(&pluginv1.EventBatch{Events: evs, DroppedBatches: d - lastDropped}); err != nil {
				return err
			}
			lastDropped = d
		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	}
}

func (s *server) Invoke(ctx context.Context, req *pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
	end, err := s.begin(req.GetDeviceId())
	if err != nil {
		return nil, err
	}
	defer end()
	resp, err := s.p.Invoke(ctx, req)
	if err != nil {
		return nil, toStatus(err)
	}
	return resp, nil
}

func (s *server) Shutdown(context.Context, *pluginv1.ShutdownRequest) (*pluginv1.ShutdownResponse, error) {
	s.once.Do(func() { close(s.shutdown) })
	return &pluginv1.ShutdownResponse{}, nil
}

func toStatus(err error) error {
	if _, ok := status.FromError(err); ok {
		return err
	}
	return status.Error(codes.Unknown, err.Error())
}

func recoverUnary(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Error("panic in handler", "method", info.FullMethod, "panic", r, "stack", string(debug.Stack()))
				err = status.Errorf(codes.Internal, "plugin panic: %v", r)
			}
		}()
		return h(ctx, req)
	}
}

func recoverStream(log *slog.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) (err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Error("panic in stream handler", "method", info.FullMethod, "panic", r)
				err = status.Errorf(codes.Internal, "plugin panic: %v", r)
			}
		}()
		return h(srv, ss)
	}
}
