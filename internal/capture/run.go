// Package capture runs synchronized captures on plugin devices and ingests
// their events into a session: high-rate batches go to the sample store,
// low-rate events to the unified timeline.
package capture

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/apperr"
	"github.com/faronov/hwlab/internal/artifact"
	"github.com/faronov/hwlab/internal/plugin"
	"github.com/faronov/hwlab/internal/session"
	"github.com/faronov/hwlab/internal/timeline"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// Target is one device to capture from.
type Target struct {
	Alias        string // name on the timeline (experiment device key)
	PluginID     string
	DeviceID     string // plugin-local device id
	DeviceName   string
	Capabilities []string
	Backend      plugin.Backend
	Config       map[string]any
	// ClockOffsetNs is added to every plugin timestamp on ingest.
	ClockOffsetNs int64
	// Control marks a device without a capture stream (a debug probe, an
	// instrument): it is opened and closed with the run and may be the target
	// of steps, but is never started or streamed.
	Control bool
	// ExpectIdentity is passed with every step (InvokeRequest.expect_identity).
	ExpectIdentity string
	// Dangerous: the configuration was confirmed as dangerous, so a start that
	// gets no answer has an unknown outcome.
	Dangerous bool
	// Lock, when set, keeps other calls off the device while a step runs. It
	// gives up (ok=false) when giveUp is closed first.
	Lock func(giveUp <-chan struct{}) (unlock func(), ok bool)
}

// Step is a scheduled method call executed during the run. Danger approval
// is the caller's job; the run only executes and records.
type Step struct {
	Name       string
	At         time.Duration
	Alias      string
	Capability string
	Method     string
	Args       map[string]any
	// Dangerous: the method is not SAFE.
	Dangerous bool
	// See experiment.Step.
	ContinueOnError, ExpectFailure, Always bool
}

func (s Step) call() string { return s.Capability + "." + s.Method }

// StepResult is what became of a step. Err is set for every failed call.
type StepResult struct {
	session.StepMeta
	Err error
}

// Options tunes a run.
type Options struct {
	// Duration is how long the captures run; 0 = until Stop. With Steps they
	// never end while a step still runs or is due: one of them may power or
	// hold the target.
	Duration time.Duration
	// StepTimeout bounds one step call; 0 = 10 min.
	StepTimeout time.Duration
	Logger      *slog.Logger
	// MaxEdgeEvents bounds the digital edge events per device (default 1e6).
	MaxEdgeEvents int64
	// Steps are executed at their offsets and recorded as invoke events.
	Steps []Step
}

// maxStepResultBytes bounds the result stored in one invoke event.
const maxStepResultBytes = 64 << 10

const (
	// stepTimeout bounds one step call (flash programming can take minutes).
	stepTimeout = 10 * time.Minute
	// startTimeout bounds opening and starting all devices.
	startTimeout = 5 * time.Minute
	// stopTimeout bounds stopping captures (some export their data then) and
	// closing their devices.
	stopTimeout = time.Minute
	// closeTimeout bounds closing one control device.
	closeTimeout = 15 * time.Second
)

// Run is a running multi-device capture bound to one session.
type Run struct {
	Session  *session.Session
	log      *slog.Logger
	epoch    time.Time
	opts     Options
	targets  []*runTarget
	controls []*runControl

	cancel      context.CancelFunc // ends the event streams, never a step
	streamsDone chan struct{}
	done        chan struct{} // see Done

	stepsOnce sync.Once
	stepsDone chan struct{}
	stepsMu   sync.Mutex
	steps     []StepResult
	running   string // name of the step in progress
	lastStep  string
	// held: the core ends the captures, at captureEnd or after the last step.
	held       bool
	captureEnd time.Time
	overrun    time.Duration
	// skipSteps, closed by SkipSteps, keeps steps that have not started from
	// running; a step in progress completes.
	skipSteps chan struct{}
	skipOnce  sync.Once

	stopOnce sync.Once
	stopErr  error
	stopped  chan struct{}

	events  atomic.Uint64
	samples atomic.Uint64
}

type runTarget struct {
	// id names the capture on the wire. It is unique in the plugin process,
	// which other runs share; the alias is for display.
	id       string
	nsamples atomic.Uint64
	Target
	capture   session.CaptureMeta
	writers   map[string]*streamState
	edgeOnly  map[string]*streamState
	edges     int64               // edge events; ingest goroutine only
	edgesCut  map[string]*edgeCut // by stream: edges beyond the limit
	mu        sync.Mutex
	streamErr error
	startedNs int64
	opened    bool
	requested bool // a start was sent: the plugin may be capturing
	startErr  error
	declared  map[string]*pluginv1.StreamInfo
}

type runControl struct {
	Target
	opened bool
}

type streamState struct {
	meta     session.StreamMeta
	w        session.StreamWriter
	prevWord uint32
	havePrev bool
	names    []string
}

// Start opens devices, starts captures simultaneously and begins ingesting.
// startup covers only that: cancelled before every device started, it undoes
// the start. life bounds the event streams of the run afterwards. The caller
// releases the steps with StartSteps.
func Start(startup, life context.Context, sess *session.Session, targets []Target, opts Options) (*Run, error) {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.StepTimeout == 0 {
		opts.StepTimeout = stepTimeout
	}
	if opts.MaxEdgeEvents == 0 {
		opts.MaxEdgeEvents = 1_000_000
	}
	ctx, cancel := context.WithCancel(life)
	sctx, scancel := context.WithTimeout(startup, startTimeout)
	defer scancel()
	defer context.AfterFunc(life, scancel)()
	r := &Run{Session: sess, log: opts.Logger, epoch: time.Now(), opts: opts, cancel: cancel,
		streamsDone: make(chan struct{}), done: make(chan struct{}), stopped: make(chan struct{}), stepsDone: make(chan struct{}), skipSteps: make(chan struct{})}
	for _, t := range targets {
		if t.Control {
			r.controls = append(r.controls, &runControl{Target: t})
			continue
		}
		r.targets = append(r.targets, &runTarget{id: rand.Text() + "/" + t.Alias, Target: t, writers: map[string]*streamState{}, edgeOnly: map[string]*streamState{}})
	}

	r.held = opts.Duration > 0 && len(opts.Steps) > 0 && len(r.targets) > 0
	pluginDuration := opts.Duration
	if r.held {
		pluginDuration = 0 // a plugin would end on time, whatever a step does
	}

	sess.Update(func(m *session.Meta) {
		for _, t := range targets {
			m.Devices = append(m.Devices, session.DeviceMeta{Alias: t.Alias, DeviceID: t.DeviceID, PluginID: t.PluginID,
				Name: t.DeviceName, Capabilities: t.Capabilities, Config: t.Config, ClockOffsetNs: t.ClockOffsetNs})
		}
	})

	// 1. open devices
	g, gctx := errgroup.WithContext(sctx)
	for _, t := range r.targets {
		g.Go(func() error {
			if err := t.Backend.OpenDevice(gctx, t.DeviceID, t.Config); err != nil {
				return fmt.Errorf("open %s: %w", t.Alias, plugin.Outcome(gctx, t.Dangerous, "opening "+t.DeviceID, err))
			}
			t.opened = true
			return nil
		})
	}
	for _, t := range r.controls {
		g.Go(func() error {
			if err := t.Backend.OpenDevice(gctx, t.DeviceID, t.Config); err != nil {
				return fmt.Errorf("open %s: %w", t.Alias, plugin.Outcome(gctx, t.Dangerous, "opening "+t.DeviceID, err))
			}
			t.opened = true
			return nil
		})
	}
	if err := waitStart(sctx, g); err != nil {
		return nil, errors.Join(err, r.abort(err), r.closeControls())
	}

	// 2. start captures as simultaneously as possible: all goroutines are
	// released by one barrier and stamp the request with the session time at
	// send, so each plugin can anchor its monotonic clock to the timeline.
	barrier := make(chan struct{})
	g, gctx = errgroup.WithContext(sctx)
	for _, t := range r.targets {
		g.Go(func() error {
			dir := filepath.Join(sess.Dir, "artifacts", t.Alias)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
			select {
			case <-barrier:
			case <-gctx.Done():
				return gctx.Err()
			}
			reqNs := r.now()
			req := &pluginv1.StartCaptureRequest{
				DeviceId: t.DeviceID, CaptureId: t.id, SessionTimeNs: reqNs,
				DurationNs: int64(pluginDuration), ArtifactDir: dir,
			}
			if cfg, err := structFromMap(t.Config); err != nil {
				return err
			} else {
				req.Config = cfg
			}
			t.requested = true
			resp, err := t.Backend.StartCapture(gctx, req)
			if err != nil {
				t.startErr = fmt.Errorf("start capture %s: %w", t.Alias, plugin.Outcome(gctx, t.Dangerous, "starting "+t.DeviceID, err))
				return t.startErr
			}
			t.startedNs = resp.GetStartedSessionNs() + t.ClockOffsetNs
			t.capture = session.CaptureMeta{ID: t.Alias, Alias: t.Alias, StartedNs: t.startedNs, RequestNs: reqNs}
			// Writers open lazily on the first batch so empty streams leave no files.
			t.declared = map[string]*pluginv1.StreamInfo{}
			for _, si := range resp.GetStreams() {
				t.declared[si.GetStreamId()] = si
			}
			return nil
		})
	}
	close(barrier)
	if err := waitStart(sctx, g); err != nil {
		return nil, errors.Join(err, r.abort(err), r.closeControls())
	}

	sess.Update(func(m *session.Meta) {
		for _, t := range r.targets {
			m.Captures = append(m.Captures, session.CaptureMeta{ID: t.Alias, Alias: t.Alias, StartedNs: t.startedNs, RequestNs: t.capture.RequestNs})
		}
	})
	_ = sess.Save()

	r.captureEnd = time.Now().Add(opts.Duration)

	// 3. ingest
	var wg sync.WaitGroup
	for _, t := range r.targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := t.Backend.StreamEvents(ctx, t.id, func(b *pluginv1.EventBatch) error {
				if b.GetDroppedBatches() > 0 {
					t.capture.Dropped += b.GetDroppedBatches()
					r.addEvent(timeline.Event{TimestampNs: r.now(), SourceID: t.Alias, DeviceID: t.DeviceID, Type: "warning",
						Summary: fmt.Sprintf("plugin dropped %d batches (buffer overrun)", b.GetDroppedBatches())})
				}
				return r.ingest(t, b)
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				t.mu.Lock()
				t.streamErr = err
				t.mu.Unlock()
				r.log.Error("event stream failed", "alias", t.Alias, "err", err)
				r.addEvent(timeline.Event{TimestampNs: r.now(), SourceID: t.Alias, DeviceID: t.DeviceID, Type: "error",
					Summary: "capture stream failed: " + err.Error()})
			}
		}()
	}
	go func() {
		wg.Wait()
		close(r.streamsDone)
	}()
	go func() {
		<-r.stepsDone
		var end <-chan time.Time
		if r.held {
			end = time.After(time.Until(r.captureEnd))
		}
		select {
		case <-r.streamsDone:
		case <-end:
		}
		close(r.done)
	}()
	return r, nil
}

// waitStart waits for one phase of the start. A cancellation that came after
// the last answer counts too.
func waitStart(ctx context.Context, g *errgroup.Group) error {
	if err := g.Wait(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("cancelled while the run was starting: %w", err)
	}
	return nil
}

// StartSteps releases the steps; without it (or DropSteps) the run never ends.
func (r *Run) StartSteps() { r.stepsOnce.Do(func() { go r.runSteps() }) }

// DropSteps gives up on all steps, cleanup included, for a run that is undone
// before it did anything.
func (r *Run) DropSteps() {
	r.stepsOnce.Do(func() {
		for _, s := range r.opts.Steps {
			r.record(s, session.StepSkipped, nil)
		}
		close(r.stepsDone)
	})
}

// SkipSteps stops the steps that have not started yet (an aborted run must
// not go on to reset, flash or power anything), except cleanup (Step.Always),
// which runs at once. A step already in progress completes; interrupting a
// device call half way is worse than finishing it.
func (r *Run) SkipSteps() { r.skipOnce.Do(func() { close(r.skipSteps) }) }

// Steps returns the outcome of the steps that ran or were skipped so far.
func (r *Run) Steps() []StepResult {
	r.stepsMu.Lock()
	defer r.stepsMu.Unlock()
	return append([]StepResult(nil), r.steps...)
}

// Overrun says how long the captures went on past their duration for the steps,
// and the step that ended last. Valid after WaitSteps.
func (r *Run) Overrun() (time.Duration, string) {
	r.stepsMu.Lock()
	defer r.stepsMu.Unlock()
	return r.overrun, r.lastStep
}

func (r *Run) noteOverrun() {
	d := time.Since(r.captureEnd)
	select {
	case <-r.streamsDone: // they ended by themselves
		return
	default:
	}
	if r.held && d > 0 {
		r.stepsMu.Lock()
		r.overrun = d
		r.stepsMu.Unlock()
	}
}

// RunningStep names the step in progress, or is empty.
func (r *Run) RunningStep() string {
	r.stepsMu.Lock()
	defer r.stepsMu.Unlock()
	return r.running
}

// WaitSteps blocks until no step runs or will run any more. Every call is
// bounded by Options.StepTimeout.
func (r *Run) WaitSteps() { <-r.stepsDone }

// closeControls closes the control devices in the order of the experiment, each
// with its own time limit, and says which of them may have been left active.
func (r *Run) closeControls() error {
	var errs []error
	for _, t := range r.controls {
		if !t.opened {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
		if err := t.Backend.CloseDevice(ctx, t.DeviceID); err != nil {
			errs = append(errs, notClosed(ctx, t.Alias, err))
		}
		cancel()
	}
	return errors.Join(errs...)
}

// notClosed reports a control device that was not closed properly. It may be
// what powers the target.
func notClosed(ctx context.Context, alias string, err error) error {
	msg := fmt.Sprintf("closing %s failed: %v", alias, err)
	const unknown = "whether it still powers or holds the target is unknown, check it by hand"
	switch {
	case errors.Is(err, plugin.ErrCrashed), errors.Is(err, plugin.ErrLost):
		msg = fmt.Sprintf("%s was not closed, its plugin died: %v; %s", alias, err, unknown)
	case ctx.Err() != nil:
		msg = fmt.Sprintf("closing %s got no answer within %s: %v; %s", alias, closeTimeout, err, unknown)
	}
	return &apperr.Error{Code: apperr.UnknownOutcome, Err: err, Msg: msg}
}

func (r *Run) findDevice(alias string) (Target, bool) {
	for _, t := range r.controls {
		if t.Alias == alias {
			return t.Target, true
		}
	}
	for _, t := range r.targets {
		if t.Alias == alias {
			return t.Target, true
		}
	}
	return Target{}, false
}

// runSteps executes the steps in time order and records each call. The first
// failure and SkipSteps end the normal steps; cleanup steps still run then,
// without waiting for their time. Nothing cancels a step but its timeout.
func (r *Run) runSteps() {
	defer close(r.stepsDone)
	defer r.noteOverrun()
	steps := append([]Step(nil), r.opts.Steps...)
	sort.SliceStable(steps, func(i, j int) bool { return steps[i].At < steps[j].At })
	halted := false
	for _, s := range steps {
		if !halted {
			halted = !r.waitUntil(s.At)
		}
		if halted && !s.Always {
			r.record(s, session.StepSkipped, nil)
			continue
		}
		giveUp := r.skipSteps
		if s.Always {
			giveUp = nil
		}
		ran, ok := r.runStep(s, giveUp)
		halted = halted || !ran || (!ok && !s.ContinueOnError)
	}
}

// waitUntil waits for a session time; false means that SkipSteps came first.
func (r *Run) waitUntil(at time.Duration) bool {
	timer := time.NewTimer(time.Until(r.epoch.Add(at)))
	defer timer.Stop()
	select {
	case <-r.skipSteps:
		return false
	case <-timer.C:
	}
	select {
	case <-r.skipSteps:
		return false
	default:
		return true
	}
}

func (r *Run) record(s Step, status string, err error) {
	m := session.StepMeta{Name: s.Name, Device: s.Alias, Call: s.call(), Status: status, Tolerated: status == session.StepFailed && s.ContinueOnError}
	if err != nil {
		m.Error = err.Error()
	}
	r.stepsMu.Lock()
	defer r.stepsMu.Unlock()
	r.steps = append(r.steps, StepResult{StepMeta: m, Err: err})
}

func (r *Run) setRunning(name string) {
	r.stepsMu.Lock()
	defer r.stepsMu.Unlock()
	r.running = name
	if name != "" {
		r.lastStep = name
	}
}

// runStep runs one step. ran is false when giveUp came before the device was
// free; ok says that the step did what it should (with ExpectFailure: failed).
func (r *Run) runStep(s Step, giveUp <-chan struct{}) (ran, ok bool) {
	t, found := r.findDevice(s.Alias)
	if found && t.Lock != nil {
		unlock, free := t.Lock(giveUp)
		if !free {
			r.record(s, session.StepSkipped, nil)
			return false, false
		}
		defer unlock()
	}
	name := s.Name
	if name == "" {
		name = s.call()
	}
	r.setRunning(name)
	defer r.setRunning("")
	ev := timeline.Event{TimestampNs: r.now(), SourceID: s.Alias, Type: timeline.TypeInvoke}
	data := map[string]any{"capability": s.Capability, "method": s.Method, "step": s.Name}
	if len(s.Args) > 0 {
		data["args"] = s.Args
	}
	var callErr error
	t0 := time.Now()
	if !found {
		callErr = fmt.Errorf("device %q is not part of this run", s.Alias)
	} else {
		ev.DeviceID = t.DeviceID
		pb := &pluginv1.InvokeRequest{DeviceId: t.DeviceID, Capability: s.Capability, Method: s.Method, ExpectIdentity: t.ExpectIdentity}
		if len(s.Args) > 0 {
			pb.Args, callErr = structFromMap(s.Args)
		}
		if callErr == nil {
			ictx, cancel := context.WithTimeout(context.Background(), r.opts.StepTimeout)
			var resp *pluginv1.InvokeResponse
			resp, callErr = plugin.Invoke(ictx, t.Backend, pb, s.Dangerous)
			cancel()
			if callErr == nil && resp.GetResult() != nil {
				data["result"] = boundedResult(resp.GetResult().AsMap())
			}
		}
	}
	ev.DurationNs = int64(time.Since(t0))
	status, err := session.StepOK, callErr
	code, _ := apperr.CodeOf(callErr)
	switch {
	case callErr != nil && s.ExpectFailure && code != apperr.UnknownOutcome:
		status = session.StepFailedExpected
		data["expected_failure"] = true
	case callErr != nil:
		status = session.StepFailed
	case s.ExpectFailure:
		status, err = session.StepFailed, errors.New("the call succeeded, but expect_failure is set")
		data["expected_failure"] = false
	}
	if callErr != nil {
		data["ok"], data["error"] = false, callErr.Error()
		ev.Summary = fmt.Sprintf("%s failed: %v", s.call(), callErr)
	} else {
		data["ok"] = true
		ev.Summary = s.call() + " ok"
	}
	ev.Data = data
	r.addEvent(ev)
	r.record(s, status, err)
	return true, status != session.StepFailed
}

func boundedResult(m map[string]any) any {
	b, err := json.Marshal(m)
	if err != nil || len(b) > maxStepResultBytes {
		return map[string]any{"truncated": true, "bytes": len(b)}
	}
	return m
}

func (r *Run) now() int64 { return int64(time.Since(r.epoch)) }

// Now returns the current session timeline time.
func (r *Run) Now() int64 { return r.now() }

// Done is closed when the run is over and Stop is due: no step is left, and the
// event streams have ended or their duration has passed.
func (r *Run) Done() <-chan struct{} { return r.done }

// Counters returns ingest statistics.
func (r *Run) Counters() (events, samples uint64) { return r.events.Load(), r.samples.Load() }

// AddMarker injects a user marker at the current time.
func (r *Run) AddMarker(name, description string) timeline.Event {
	e, _ := r.Session.AppendEvent(timeline.Event{TimestampNs: r.now(), SourceID: "user", Type: timeline.TypeMarker,
		Summary: name, Data: map[string]any{"name": name, "description": description}})
	return e
}

func (r *Run) addEvent(e timeline.Event) {
	if _, err := r.Session.AppendEvent(e); err != nil {
		r.log.Error("append event", "err", err)
		return
	}
	r.events.Add(1)
}

// abortTimeout bounds the cleanup of a failed start (a power supply that has
// to be reopened to switch it off takes a few seconds).
const abortTimeout = 15 * time.Second

// abort undoes a failed start whose first error is known to the caller: it
// stops every capture that was asked to start, also one that never answered,
// closes the devices, and returns everything else that went wrong.
func (r *Run) abort(first error) error {
	r.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), abortTimeout)
	defer cancel()
	errs := make([]error, len(r.targets))
	var wg sync.WaitGroup
	for i, t := range r.targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			answered := t.startErr != nil && !cancelled(t.startErr)
			if answered && !errors.Is(first, t.startErr) {
				errs[i] = t.startErr
			}
			if t.requested {
				res, err := t.Backend.StopCapture(ctx, t.id, true)
				switch msg := res.GetError(); {
				case err != nil && status.Code(err) != codes.NotFound: // not found: it never started
					errs[i] = errors.Join(errs[i], unconfirmed(t.Alias, err))
				case msg != "" && !answered:
					errs[i] = fmt.Errorf("start capture %s: %s", t.Alias, msg)
				}
			}
			if t.opened {
				if err := t.Backend.CloseDevice(ctx, t.DeviceID); err != nil && !errors.Is(err, plugin.ErrCrashed) {
					errs[i] = errors.Join(errs[i], fmt.Errorf("close %s: %w", t.Alias, err))
				}
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

func cancelled(err error) bool {
	return errors.Is(err, context.Canceled) || status.Code(err) == codes.Canceled
}

// unconfirmed reports a stop that got no answer.
func unconfirmed(alias string, err error) error {
	return fmt.Errorf("stop %s: %w; whether its device is still active or powered is unknown", alias, err)
}

// Stop skips the pending steps, waits for the one in progress and for cleanup
// steps, then ends all captures, collects artifacts, closes devices and
// finalises the session metadata. It is idempotent.
func (r *Run) Stop(ctx context.Context) error {
	r.stopOnce.Do(func() {
		r.stopErr = r.stop(ctx)
		close(r.stopped)
	})
	<-r.stopped
	return r.stopErr
}

func (r *Run) stop(ctx context.Context) error {
	var (
		mu   sync.Mutex
		errs []error
	)
	addErr := func(err error) { mu.Lock(); errs = append(errs, err); mu.Unlock() }

	// A step in progress completes first, with its device open and its supply
	// on; then the time for the rest starts.
	r.SkipSteps()
	r.WaitSteps()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()

	results := make([]*pluginv1.StopCaptureResponse, len(r.targets))
	var wg sync.WaitGroup
	for i, t := range r.targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := t.Backend.StopCapture(ctx, t.id, false)
			if err != nil {
				addErr(unconfirmed(t.Alias, err))
				return
			}
			results[i] = res
			if msg := res.GetError(); msg != "" {
				addErr(fmt.Errorf("capture %s: %s", t.Alias, msg))
			}
		}()
	}
	wg.Wait()

	// The plugin closes its stream after StopCapture; wait for ingestion to
	// drain (bounded) before closing writers.
	select {
	case <-r.streamsDone:
	case <-time.After(10 * time.Second):
		r.log.Warn("event streams did not drain in time")
		r.cancel()
		<-r.streamsDone
	case <-ctx.Done():
		r.cancel()
		<-r.streamsDone
	}
	r.cancel()

	stopNs := r.now()
	for i, t := range r.targets {
		t.mu.Lock()
		if t.streamErr != nil {
			addErr(fmt.Errorf("capture %s: %w", t.Alias, plugin.Outcome(context.Background(), t.Dangerous, "capturing from "+t.DeviceID, t.streamErr)))
		}
		t.mu.Unlock()
		for _, ss := range t.writers {
			if err := ss.w.Close(); err != nil {
				addErr(fmt.Errorf("close stream %s/%s: %w", t.Alias, ss.meta.ID, err))
			}
		}
		if res := results[i]; res != nil {
			for _, a := range res.GetArtifacts() {
				if err := r.registerArtifact(t, a); err != nil {
					addErr(err)
				}
			}
			t.capture.Samples = res.GetStats().GetSamples()
		}
		if n := t.nsamples.Load(); n > t.capture.Samples {
			t.capture.Samples = n
		}
		if err := t.Backend.CloseDevice(ctx, t.DeviceID); err != nil && !errors.Is(err, plugin.ErrCrashed) {
			addErr(fmt.Errorf("close %s: %w", t.Alias, err))
		}
	}
	if err := r.Session.Flush(); err != nil {
		addErr(err)
	}
	if err := r.closeControls(); err != nil {
		addErr(err)
	}

	// Streams are only registered in the metadata below, so compute the end
	// from the writers directly.
	for _, t := range r.targets {
		for _, ss := range t.writers {
			if rd, err := r.Session.Samples.Open(ss.meta.File); err == nil {
				if _, e := rd.Bounds(); e > stopNs {
					stopNs = e
				}
				if err := rd.Close(); err != nil {
					addErr(fmt.Errorf("close stream bounds reader: %w", err))
				}
			}
		}
	}
	if _, last, ok := r.Session.Timeline().Bounds(); ok && last > stopNs {
		stopNs = last
	}
	r.Session.Update(func(m *session.Meta) {
		m.DurationNs = stopNs
		for i, t := range r.targets {
			cm := t.capture
			cm.StoppedNs = stopNs
			cm.Streams = nil
			for _, ss := range t.writers {
				cm.Streams = upsertStream(cm.Streams, ss.meta)
			}
			if res := results[i]; res != nil && res.GetStats() != nil {
				cm.Events = res.GetStats().GetEvents()
			}
			cm.Warnings = append(results[i].GetWarnings(), t.edgeWarnings(r.opts.MaxEdgeEvents)...)
			if res := results[i]; res != nil && res.GetClock() != nil {
				c := res.GetClock()
				cm.Clock = &session.ClockMeta{
					Source: c.GetSource(), ResolutionNs: c.GetResolutionNs(),
					ErrorMinNs: c.GetErrorMinNs(), ErrorMinBounded: c.GetErrorMinBounded(),
					ErrorMaxNs: c.GetErrorMaxNs(), ErrorMaxBounded: c.GetErrorMaxBounded(),
					JitterNs: c.GetJitterNs(), DriftPPM: c.GetDriftPpm(), Note: c.GetNote(), AssumedDriftPPM: c.GetAssumedDriftPpm(),
				}
			}
			if t.ClockOffsetNs != 0 {
				if cm.Clock == nil {
					cm.Clock = &session.ClockMeta{Source: "not reported by the plugin"}
				}
				// Bounds are stored as effective values, including the offset.
				cm.Clock.ErrorMinNs += t.ClockOffsetNs
				cm.Clock.ErrorMaxNs += t.ClockOffsetNs
				cm.Clock.OffsetAppliedNs = t.ClockOffsetNs
			}
			for j := range m.Captures {
				if m.Captures[j].ID == cm.ID {
					m.Captures[j] = cm
				}
			}
		}
	})
	return errors.Join(errs...)
}

func upsertStream(list []session.StreamMeta, s session.StreamMeta) []session.StreamMeta {
	for i := range list {
		if list[i].ID == s.ID {
			list[i] = s
			return list
		}
	}
	return append(list, s)
}

func (r *Run) registerArtifact(t *runTarget, a *pluginv1.ArtifactRef) error {
	rel, err := filepath.Rel(r.Session.Dir, a.GetPath())
	art := artifact.Artifact{Name: a.GetName(), Kind: a.GetKind(), MimeType: a.GetMimeType(),
		SourceID: t.Alias, CaptureID: t.Alias, Metadata: a.GetMetadata()}
	if err == nil && !strings.HasPrefix(rel, "..") {
		art.Path = filepath.ToSlash(rel)
		_, err = r.Session.Artifacts.Register(art)
		return err
	}
	f, err := os.Open(a.GetPath())
	if err != nil {
		return fmt.Errorf("artifact %s from %s: %w", a.GetName(), t.Alias, err)
	}
	art.Path = "artifacts/" + t.Alias + "/" + filepath.Base(a.GetPath())
	_, err = r.Session.Artifacts.Put(art, f)
	return errors.Join(err, f.Close())
}
