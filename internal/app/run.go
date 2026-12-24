package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/faronov/hwlab/internal/analysis"
	"github.com/faronov/hwlab/internal/apperr"
	"github.com/faronov/hwlab/internal/capture"
	"github.com/faronov/hwlab/internal/config"
	"github.com/faronov/hwlab/internal/device"
	"github.com/faronov/hwlab/internal/experiment"
	"github.com/faronov/hwlab/internal/plot"
	"github.com/faronov/hwlab/internal/policy"
	"github.com/faronov/hwlab/internal/session"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// stopGrace is how long after the requested duration a run may take to end
// on its own before it is stopped forcibly.
var stopGrace = 10 * time.Second // shortened by a test

// stepTimeout replaces the limit of one step call in tests (0: the default).
var stepTimeout time.Duration

// callDrain bounds how long the end of a run waits for a device_invoke call
// that still uses one of its devices.
const callDrain = 10 * time.Minute

// RunSpec describes a multi-device capture.
type RunSpec struct {
	Name     string
	Duration time.Duration // 0: until stopped
	Devices  []experiment.DeviceSpec
	// Confirm pre-approves dangerous configuration (CLI --yes / MCP confirm).
	Confirm bool
	// Experiment, when set, supplies plots/analysis settings and is stored
	// in the session.
	Experiment *experiment.Experiment
	// Analysis applies to runs without an Experiment (ad-hoc captures).
	Analysis experiment.Analysis
	// Steps override the Experiment's steps (ad-hoc and MCP runs).
	Steps []experiment.Step
	// ConfineFiles confines the file arguments of steps to the artifacts
	// directory, as for invoke and target_op (set by the MCP frontend).
	ConfineFiles bool
}

// ExperimentSpec is the RunSpec of an experiment.
func ExperimentSpec(e *experiment.Experiment, confirm bool) RunSpec {
	return RunSpec{Name: e.Name, Duration: e.Duration.D(), Devices: e.Devices, Confirm: confirm, Experiment: e}
}

// Run is a capture bound to a session, finalised exactly once.
type Run struct {
	app     *App
	spec    RunSpec
	cap     *capture.Run
	Session *session.Session

	leases  map[string]*lease
	release func()

	started time.Time
	reason  atomic.Pointer[string] // why the run was stopped early: first one wins
	once    sync.Once
	result  *RunResult
	err     error
	done    chan struct{}
}

// RunResult summarises a finished run.
type RunResult struct {
	SessionID  string         `json:"session_id"`
	Dir        string         `json:"dir"`
	Status     string         `json:"status"`
	DurationNs int64          `json:"duration_ns"`
	Events     map[string]int `json:"events_by_type"`
	Samples    uint64         `json:"samples"`
	Spikes     int            `json:"power_spikes"`
	Artifacts  []string       `json:"artifacts,omitempty"`
	Plots      []string       `json:"plots,omitempty"`
	Warnings   []string       `json:"warnings,omitempty"`
	Error      string         `json:"error,omitempty"`
	// Steps lists what became of every step, StopReason why the run ended
	// early.
	Steps      []session.StepMeta `json:"steps,omitempty"`
	StopReason string             `json:"stop_reason,omitempty"`
	// OverrunNs: the captures went on this long past the requested duration,
	// because a step was still running.
	OverrunNs int64            `json:"overrun_ns,omitempty"`
	Devices   []string         `json:"devices"`
	Captures  []map[string]any `json:"captures,omitempty"`
}

// RunStatus is a snapshot of a run in progress.
type RunStatus struct {
	SessionID string `json:"session_id"`
	Name      string `json:"name"`
	State     string `json:"state"` // "running" | "stopping" | "finished"
	// Step is the experiment step in progress; a stop waits for it.
	Step     string        `json:"step,omitempty"`
	Elapsed  time.Duration `json:"elapsed_ns"`
	Duration time.Duration `json:"duration_ns,omitempty"` // requested; 0: until stopped
	Events   uint64        `json:"events"`
	Samples  uint64        `json:"samples"`
	// Result and Error are filled by RunStatusOf once the run finished.
	Result    *RunResult `json:"result,omitempty"`
	Error     string     `json:"error,omitempty"`
	ErrorInfo *ErrorInfo `json:"error_info,omitempty"`
}

// Finished is closed once the run has been finalised.
func (r *Run) Finished() <-chan struct{} { return r.done }

// Result returns the final result (valid after Finished is closed).
func (r *Run) Result() (*RunResult, error) { <-r.done; return r.result, r.err }

// Status reports progress.
func (r *Run) Status() RunStatus {
	st := RunStatus{SessionID: r.Session.ID(), Name: r.spec.Name, State: "running", Elapsed: time.Since(r.started), Duration: r.spec.Duration}
	st.Events, st.Samples = r.cap.Counters()
	st.Step = r.cap.RunningStep()
	select {
	case <-r.done:
		st.State = "finished"
	default:
		if r.reason.Load() != nil {
			st.State = "stopping"
		}
	}
	return st
}

// Reasons for ending a run early.
const (
	stopRequested = "stopped on request"
	stopCancelled = "the request was cancelled"
	stopShutdown  = "the server shut down or its client disconnected"
	stopDuration  = "the run exceeded its duration"
)

// StartCapture resolves devices, checks policy, reserves the devices, creates
// a session and starts capturing. Cancelling ctx until it returns undoes the
// start and no step runs; afterwards the run is detached from ctx so it
// survives the request (MCP), and it finalises itself when the duration
// elapses or the plugins end. The devices stay reserved until they are closed.
func (a *App) StartCapture(ctx context.Context, spec RunSpec) (*Run, error) {
	targets, err := a.resolveTargets(ctx, spec)
	if err != nil {
		return nil, err
	}
	steps, err := a.buildSteps(spec, targets)
	if err != nil {
		return nil, err
	}
	leases := runLeases(spec.Name, targets)
	release, err := a.leaseDevices(leases)
	if err != nil {
		return nil, err
	}
	started := false
	defer func() {
		if !started {
			release()
		}
	}()
	sess, err := session.Create(a.Cfg.SessionsDir, spec.Name, config.Version)
	if err != nil {
		return nil, err
	}
	if spec.Experiment != nil && spec.Experiment.Raw != "" {
		sess.Update(func(m *session.Meta) { m.Experiment = spec.Experiment.Raw })
		if err := os.WriteFile(filepath.Join(sess.Dir, "experiment.yaml"), []byte(spec.Experiment.Raw), 0o644); err != nil {
			a.Log.Warn("could not store experiment copy", "err", err)
		}
	}
	stopNotice := context.AfterFunc(ctx, func() {
		a.Log.Warn("cancelled: undoing the start, which waits for devices that are still opening", "session", sess.ID())
	})
	cr, err := capture.Start(ctx, a.baseCtx, sess, targets, capture.Options{Duration: spec.Duration, Logger: a.Log, Steps: steps, StepTimeout: stepTimeout})
	stopNotice()
	if err != nil {
		sess.Update(func(m *session.Meta) { m.Status, m.Error = session.StatusFailed, err.Error() })
		_ = sess.Close()
		return nil, err
	}
	started = true // from here on finalize releases the devices
	r := &Run{app: a, spec: spec, cap: cr, Session: sess, started: time.Now(), done: make(chan struct{}),
		leases: leases, release: release}
	for _, l := range leases {
		<-l.call // opened: device_invoke may use the streaming devices
	}
	a.mu.Lock()
	drop := a.closing || ctx.Err() != nil
	if !drop {
		a.runs[sess.ID()] = r
	}
	a.mu.Unlock()
	if drop {
		cr.DropSteps()
		_, ferr := r.finish(ctx, stopCancelled)
		return nil, errors.Join(apperr.Newf(apperr.Cancelled, "cancelled while the run was starting: no step ran"), ferr)
	}
	cr.StartSteps()
	go r.watch()
	return r, nil
}

// runLeases reserves the devices of a run. One driven only by steps belongs to
// the run alone; one that streams takes device_invoke as well. All start out
// locked, until the run has opened them.
func runLeases(name string, targets []capture.Target) map[string]*lease {
	out := map[string]*lease{}
	for i := range targets {
		t := &targets[i]
		id := t.PluginID + "/" + t.DeviceID
		l := out[id]
		if l == nil {
			l = newLease(fmt.Sprintf("the running experiment or capture %q", name), false)
			l.call <- struct{}{}
			out[id] = l
		}
		l.shared = l.shared || !t.Control
		t.Lock = l.lock
	}
	return out
}

func (r *Run) watch() {
	var timeout <-chan time.Time
	if r.spec.Duration > 0 {
		timeout = time.After(r.spec.Duration + stopGrace)
	}
	reason := ""
	select {
	case <-r.cap.Done():
	case <-timeout:
		r.app.Log.Warn("capture exceeded its duration; stopping", "session", r.Session.ID())
		reason = stopDuration
	case <-r.done:
		return
	}
	_, _ = r.finish(context.Background(), reason)
}

// stop drops the steps that have not started, without waiting.
func (r *Run) stop(reason string) {
	if reason != "" && r.reason.CompareAndSwap(nil, &reason) {
		if s := r.cap.RunningStep(); s != "" {
			r.app.Log.Warn("stopping: a running step is not interrupted, waiting for it", "step", s, "session", r.Session.ID())
		}
	}
	r.cap.SkipSteps()
}

// AddMarker inserts a user marker on the live timeline.
func (r *Run) AddMarker(name, description string) { r.cap.AddMarker(name, description) }

// Finalize stops the capture, runs analysis, renders plots and closes the
// session. Steps that have not started by then are skipped (capture_stop,
// shutdown or an aborted request must not go on to reset, flash or power
// anything; a run that ended by itself has none left), a step in progress
// completes and cleanup steps run. It is idempotent and safe to call from
// several goroutines.
//
// The error is STEP_FAILED or UNKNOWN_OUTCOME when a step ended the run; the
// result is complete in any case.
func (r *Run) Finalize(ctx context.Context) (*RunResult, error) { return r.finish(ctx, stopRequested) }

func (r *Run) finish(ctx context.Context, reason string) (*RunResult, error) {
	r.stop(reason)
	r.once.Do(func() {
		defer close(r.done)
		r.result, r.err = r.finalize(ctx)
	})
	<-r.done
	return r.result, r.err
}

func (r *Run) finalize(ctx context.Context) (*RunResult, error) {
	a := r.app
	sess := r.Session
	res := &RunResult{SessionID: sess.ID(), Dir: sess.Dir}
	var errs []error

	r.cap.WaitSteps()
	for _, l := range r.leases {
		l.close(callDrain)
	}
	steps, skipped, stepErr := r.stepOutcome()
	if stepErr != nil {
		errs = append(errs, stepErr)
	}
	if s := r.reason.Load(); s != nil {
		res.StopReason = *s
	}
	if d, step := r.cap.Overrun(); d > 0 {
		res.OverrunNs = int64(d)
		res.Warnings = append(res.Warnings, fmt.Sprintf("the captures ran %s longer than the duration of %s, until step %q had finished", d.Round(time.Millisecond), r.spec.Duration, step))
	}
	if stepErr == nil && skipped > 0 && res.StopReason == stopDuration {
		errs = append(errs, apperr.Newf(apperr.StepFailed, "%d step(s) did not run: the run was still busy %s after its duration of %s; give it a longer duration", skipped, stopGrace, r.spec.Duration))
	}

	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := r.cap.Stop(sctx); err != nil {
		errs = append(errs, err)
	}
	r.release()

	an := r.spec.Analysis
	if r.spec.Experiment != nil {
		an = r.spec.Experiment.Analysis
	}
	if an.PowerSpikes == nil || *an.PowerSpikes {
		n, err := analysis.AnnotatePower(sctx, sess, an.NominalVoltage, analysis.SpikeOptions{})
		if err != nil {
			errs = append(errs, err)
		}
		res.Spikes = n
	}

	plotSpecs := r.plotSpecs()
	for _, ps := range plotSpecs {
		p, err := a.writePlot(sctx, sess, ps.name, ps.spec)
		if errors.Is(err, plot.ErrNothingToPlot) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("plot %s skipped: %v", ps.name, err))
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("plot %s: %w", ps.name, err))
			continue
		}
		res.Plots = append(res.Plots, p)
	}

	err := errors.Join(errs...)
	sess.Update(func(m *session.Meta) {
		m.Steps, m.StopReason, m.OverrunNs = steps, res.StopReason, res.OverrunNs
		switch {
		case err != nil:
			m.Status, m.Error = session.StatusFailed, err.Error()
		case skipped > 0:
			m.Status = session.StatusAborted
		default:
			m.Status = session.StatusComplete
		}
	})
	if cerr := sess.Close(); cerr != nil {
		err = errors.Join(err, cerr)
	}

	meta := sess.Meta()
	res.Status, res.DurationNs, res.Error = meta.Status, meta.DurationNs, meta.Error
	res.Events = sess.Timeline().Count()
	for _, d := range meta.Devices {
		res.Devices = append(res.Devices, d.Alias)
	}
	for _, c := range meta.Captures {
		res.Samples += c.Samples
		res.Captures = append(res.Captures, map[string]any{"alias": c.Alias, "samples": c.Samples, "events": c.Events,
			"dropped_batches": c.Dropped, "streams": len(c.Streams)})
		if c.Dropped > 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s dropped %d batches (buffer overrun)", c.Alias, c.Dropped))
		}
		for _, w := range c.Warnings {
			res.Warnings = append(res.Warnings, c.Alias+": "+w)
		}
	}
	for _, art := range sess.Artifacts.List() {
		res.Artifacts = append(res.Artifacts, art.Path)
	}
	sort.Strings(res.Artifacts)
	res.Steps = steps
	for _, s := range steps {
		if s.Tolerated {
			res.Warnings = append(res.Warnings, fmt.Sprintf("step %s failed (continue_on_error): %s", stepName(s), s.Error))
		}
	}
	if skipped > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d step(s) did not run", skipped))
	}
	return res, err
}

func stepName(s session.StepMeta) string {
	if s.Name == "" {
		return s.Call
	}
	return fmt.Sprintf("%q (%s)", s.Name, s.Call)
}

// stepOutcome lists the steps, counts the skipped ones and returns the error
// of the first step whose failure counts.
func (r *Run) stepOutcome() (steps []session.StepMeta, skipped int, failure error) {
	code := apperr.StepFailed
	var first *capture.StepResult
	results := r.cap.Steps()
	for i := range results {
		s := &results[i]
		if s.Err != nil {
			s.ErrorCode = Classify(s.Err).Code
		}
		switch {
		case s.Status == session.StepSkipped:
			skipped++
		case s.Status == session.StepFailed && !s.Tolerated:
			if first == nil {
				first = s
			}
			if s.ErrorCode == apperr.UnknownOutcome {
				code = apperr.UnknownOutcome
			}
		}
		steps = append(steps, s.StepMeta)
	}
	if first != nil {
		failure = &apperr.Error{Code: code, Err: first.Err,
			Msg: fmt.Sprintf("step %s failed: %v; %d step(s) did not run", stepName(first.StepMeta), first.Err, skipped)}
	}
	return steps, skipped, failure
}

type namedPlot struct {
	name string
	spec plot.Spec
}

// plotSpecs returns the plots to render: the experiment's, or an SVG and a
// PNG overview by default.
func (r *Run) plotSpecs() []namedPlot {
	var out []namedPlot
	if e := r.spec.Experiment; e != nil && len(e.Plots) > 0 {
		for i, p := range e.Plots {
			name := p.Name
			if name == "" {
				name = fmt.Sprintf("plot%d", i+1)
			}
			ps := plot.Spec{Title: p.Title, StartNs: int64(p.Start), EndNs: int64(p.End), Format: p.Format, LogPower: p.LogPower, Width: p.Width}
			for _, t := range p.Tracks {
				ps.Tracks = append(ps.Tracks, plot.TrackSpec{Kind: t.Kind, Source: t.Source, Stream: t.Stream, Types: t.Types, Title: t.Title})
			}
			out = append(out, namedPlot{name, ps})
		}
		return out
	}
	title := r.spec.Name
	return []namedPlot{
		{"overview", plot.Spec{Title: title, Format: "svg"}},
		{"overview", plot.Spec{Title: title, Format: "png"}},
	}
}

// resolveTargets maps the spec onto concrete devices and enforces policy.
func (a *App) resolveTargets(ctx context.Context, spec RunSpec) ([]capture.Target, error) {
	if len(spec.Devices) == 0 {
		return nil, errors.New("no devices selected")
	}
	cache := map[string][]device.Device{}
	var targets []capture.Target
	for _, ds := range spec.Devices {
		b, err := a.Plugins.Get(ctx, ds.Plugin)
		if err != nil {
			return nil, fmt.Errorf("device %q: %w", ds.Alias, err)
		}
		devs, ok := cache[ds.Plugin]
		if !ok {
			if devs, err = a.pluginDevices(ctx, ds.Plugin); err != nil {
				return nil, fmt.Errorf("device %q: list devices of %s: %w", ds.Alias, ds.Plugin, err)
			}
			cache[ds.Plugin] = devs
		}
		d, err := device.Select(devs, ds.Plugin, ds.Device)
		if err != nil {
			return nil, fmt.Errorf("device %q: %w", ds.Alias, err)
		}
		// Opening it would replace the session of the call using it.
		if err := a.checkDeviceFree(d.ID); err != nil {
			return nil, fmt.Errorf("device %q: %w", ds.Alias, err)
		}
		control := ds.Control
		if !control && !d.Has(pluginv1.CapTimedCapture) && !d.Has(pluginv1.CapLiveRawStream) && !d.Has(pluginv1.CapOfflineCapture) {
			if !invocable(b.Info(), d) {
				return nil, fmt.Errorf("device %q (%s, %q) cannot capture and offers no methods: it has none of %s, %s, %s", ds.Alias, d.ID, d.Name,
					pluginv1.CapTimedCapture, pluginv1.CapLiveRawStream, pluginv1.CapOfflineCapture)
			}
			// A command/response device: opened for the run and driven by steps.
			control = true
		}
		if !control {
			if err := d.RequireLive("a capture"); err != nil {
				return nil, fmt.Errorf("device %q: %w", ds.Alias, err)
			}
		}
		for _, req := range ds.Requires {
			if !d.Has(req) {
				return nil, fmt.Errorf("device %q (%s, %q) lacks required capability %s (has: %v)", ds.Alias, d.ID, d.Name, req, d.Capabilities)
			}
		}
		use := pluginv1.ConfigUse_CONFIG_USE_CAPTURE
		if control {
			use = pluginv1.ConfigUse_CONFIG_USE_CONTROL
		}
		cfg, dangerous, err := a.prepareConfig(ctx, b, d, ds.Config, use, spec.Confirm)
		if err != nil {
			return nil, fmt.Errorf("device %q: %w", ds.Alias, err)
		}
		targets = append(targets, capture.Target{Alias: ds.Alias, PluginID: ds.Plugin, DeviceID: d.LocalID, DeviceName: d.Name,
			Capabilities: d.Capabilities, Backend: b, Config: cfg, ClockOffsetNs: ds.ClockOffsetNs, Control: control, ExpectIdentity: d.Expect, Dangerous: dangerous})
	}
	return targets, nil
}

// invocable reports whether the plugin declares a method on one of the
// device's capabilities.
func invocable(info *pluginv1.PluginInfo, d device.Device) bool {
	for _, m := range info.GetMethods() {
		if d.Has(m.GetCapability()) {
			return true
		}
	}
	return false
}

// buildSteps resolves experiment steps against the opened devices. It refuses
// undeclared methods, unconfirmed dangerous ones and arguments that the CLI and
// MCP would refuse for the same call, before anything runs.
func (a *App) buildSteps(spec RunSpec, targets []capture.Target) ([]capture.Step, error) {
	steps := spec.Steps
	if steps == nil && spec.Experiment != nil {
		steps = spec.Experiment.Steps
	}
	var out []capture.Step
	streaming := false
	for _, t := range targets {
		streaming = streaming || !t.Control
	}
	for i, s := range steps {
		var tg *capture.Target
		for j := range targets {
			if targets[j].Alias == s.Device {
				tg = &targets[j]
			}
		}
		if tg == nil {
			return nil, fmt.Errorf("step %d: unknown device %q", i+1, s.Device)
		}
		var ms *pluginv1.MethodSpec
		for _, m := range tg.Backend.Info().GetMethods() {
			if m.GetCapability() == s.Capability() && m.GetName() == s.Method() {
				ms = m
			}
		}
		if ms == nil {
			return nil, fmt.Errorf("step %d: plugin %q does not declare method %s", i+1, tg.PluginID, s.Call)
		}
		if ms.GetDanger() != pluginv1.Danger_DANGER_SAFE {
			act := policy.Action{Kind: policy.KindInvoke, Plugin: tg.PluginID, Device: tg.DeviceID, Capability: s.Capability(), Method: s.Method()}
			if err := a.Policy.Authorize(act, spec.Confirm); err != nil {
				return nil, fmt.Errorf("step %d (%s): %w", i+1, s.Call, err)
			}
		}
		args := maps.Clone(s.Args)
		err := a.prepareArgs(ms, &args, spec.ConfineFiles)
		if err == nil && !spec.ConfineFiles {
			err = a.makeStepDirs(args)
		}
		if err != nil {
			return nil, fmt.Errorf("step %d (%s): %w", i+1, s.Call, err)
		}
		out = append(out, capture.Step{Name: s.Name, At: s.At.D(), Alias: s.Device, Capability: s.Capability(), Method: s.Method(), Args: args,
			Dangerous: ms.GetDanger() != pluginv1.Danger_DANGER_SAFE, ContinueOnError: s.ContinueOnError, ExpectFailure: s.ExpectFailure, Always: s.Always})
	}
	if !streaming && len(out) == 0 {
		return nil, errors.New("nothing to run: every device is control-only (no capture capability) and the experiment has no steps")
	}
	return out, nil
}

// RunExperiment runs an experiment to completion. Cancelling ctx aborts the
// run (Abort); the partial session is still finalised and returned, with an
// error when steps were left out.
func (a *App) RunExperiment(ctx context.Context, e *experiment.Experiment, confirm bool) (*RunResult, error) {
	r, err := a.StartCapture(ctx, ExperimentSpec(e, confirm))
	if err != nil {
		return nil, err
	}
	select {
	case <-r.Finished():
		return r.Finalize(context.WithoutCancel(ctx))
	case <-ctx.Done():
		res, err := r.Abort(context.WithoutCancel(ctx))
		if err == nil && res.Status == session.StatusAborted {
			err = apperr.Newf(apperr.Cancelled, "the experiment was aborted before all of its steps had run")
		}
		return res, err
	}
}

// Abort ends a run early because its requester gave up: Finalize, which
// skips the steps that have not started.
func (r *Run) Abort(ctx context.Context) (*RunResult, error) { return r.finish(ctx, stopCancelled) }

// StopCapture finalises a running capture by session id.
func (a *App) StopCapture(ctx context.Context, sessionID string) (*RunResult, error) {
	r, err := a.findRun(sessionID)
	if err != nil {
		return nil, err
	}
	return r.Finalize(ctx)
}

func (a *App) findRun(id string) (*Run, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if id == "" && len(a.runs) == 1 {
		for _, r := range a.runs {
			return r, nil
		}
	}
	if r, ok := a.runs[id]; ok {
		return r, nil
	}
	return nil, fmt.Errorf("no running capture %q (running: %d)", id, len(a.runs))
}

// AddMarker puts a marker on a running capture.
func (a *App) AddMarker(sessionID, name, description string) error {
	r, err := a.findRun(sessionID)
	if err != nil {
		return err
	}
	r.AddMarker(name, description)
	return nil
}

// RunStatusOf reports one run of this process by session id; a finished
// run includes its result, so a caller that did not wait for it (MCP
// experiment_run with a short wait) can collect it without stopping anything.
func (a *App) RunStatusOf(sessionID string) (RunStatus, error) {
	r, err := a.findRun(sessionID)
	if err != nil {
		return RunStatus{}, apperr.Wrap(apperr.NotFound, err)
	}
	st := r.Status()
	if st.State == "finished" {
		res, err := r.Result()
		st.Result = res
		if err != nil {
			info := Classify(err)
			st.Error, st.ErrorInfo = err.Error(), &info
		}
	}
	return st, nil
}

// Status lists captures in progress.
func (a *App) Status() []RunStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]RunStatus, 0, len(a.runs))
	for _, r := range a.runs {
		out = append(out, r.Status())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out
}
