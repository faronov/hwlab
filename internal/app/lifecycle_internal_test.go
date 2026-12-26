package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/faronov/hwlab/internal/apperr"
	"github.com/faronov/hwlab/internal/experiment"
	"github.com/faronov/hwlab/internal/plugin"
	"github.com/faronov/hwlab/internal/usb"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// lab is a stub with a streaming device "power" and a step-driven one "probe".
// The method "write" is dangerous and blocks until the test releases it.
type lab struct {
	*App
	s                *stub
	entered, release chan struct{}
}

func newLab(t *testing.T) *lab {
	t.Helper()
	l := &lab{App: internalApp(t), entered: make(chan struct{}, 8), release: make(chan struct{})}
	// A failed test must not wait for its blocked write.
	t.Cleanup(func() {
		select {
		case <-l.release:
		default:
			close(l.release)
		}
	})
	info := infoMethod()
	info.Methods = append(info.Methods, &pluginv1.MethodSpec{Capability: pluginv1.CapDebugProbe, Name: "write", Danger: pluginv1.Danger_DANGER_CONFIRM})
	l.s = addStub(t, l.App, &stub{info: info,
		devs: []*pluginv1.Device{stubDevice("power", pluginv1.CapTimedCapture, pluginv1.CapDebugProbe), stubDevice("probe", pluginv1.CapDebugProbe)},
		invoke: func(_ context.Context, req *pluginv1.InvokeRequest) error {
			if req.GetMethod() == "write" {
				l.entered <- struct{}{}
				<-l.release
			}
			return nil
		}})
	return l
}

func (l *lab) experiment(steps ...experiment.Step) RunSpec {
	for i := range steps {
		steps[i].Name = strings.TrimPrefix(steps[i].Call, "DebugProbe.")
		if steps[i].Device == "" {
			steps[i].Device = "probe"
		}
	}
	return ExperimentSpec(&experiment.Experiment{Name: "x", Duration: experiment.Duration(20 * time.Second), Steps: steps,
		Devices: []experiment.DeviceSpec{{Alias: "power", Plugin: "stub", Device: "power"}, {Alias: "probe", Plugin: "stub", Device: "probe"}}}, true)
}

func (l *lab) start(t *testing.T, spec RunSpec) *Run {
	t.Helper()
	r, err := l.StartCapture(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func write(at time.Duration) experiment.Step {
	return experiment.Step{At: experiment.Duration(at), Call: "DebugProbe.write"}
}

func info(at time.Duration) experiment.Step {
	return experiment.Step{At: experiment.Duration(at), Call: "DebugProbe.info"}
}

func (l *lab) call(op string) error {
	_, err := l.Target(context.Background(), TargetRequest{Plugin: "stub", Device: op, Op: "info"})
	return err
}

func (l *lab) direct(dev string) error {
	_, err := l.Invoke(context.Background(), InvokeRequest{Plugin: "stub", Device: dev, Capability: pluginv1.CapDebugProbe, Method: "info"})
	return err
}

func code(err error) string { return Classify(err).Code }

// A stop waits for the write in progress, and only then ends the capture that
// may power the target and closes the devices. The step after it is dropped,
// cleanup runs.
func TestStopNeverInterruptsARunningStep(t *testing.T) {
	l := newLab(t)
	cleanup := info(19 * time.Second)
	cleanup.Always = true
	r := l.start(t, l.experiment(write(0), write(10*time.Millisecond), cleanup))
	<-l.entered
	done := make(chan *RunResult, 1)
	go func() {
		res, err := l.StopCapture(context.Background(), r.Session.ID())
		if err != nil {
			t.Error(err)
		}
		done <- res
	}()
	select {
	case <-done:
		t.Fatal("the stop did not wait for the running step")
	case <-time.After(300 * time.Millisecond):
	}
	if st := r.Status(); st.State != "stopping" || st.Step != "write" {
		t.Errorf("status %+v", st)
	}
	if h := l.s.history(); h != "" {
		t.Fatalf("done during the write: %s", h)
	}
	close(l.release)
	res := <-done
	if h := l.s.history(); !strings.HasPrefix(h, "done:write done:info stop:power close:") {
		t.Errorf("order: %s", h)
	}
	if res.Status != "aborted" || len(res.Steps) != 3 || res.Steps[1].Status != "skipped" || res.Steps[2].Status != "ok" {
		t.Errorf("result %+v", res)
	}
}

// The devices of a run belong to it from the start to the end of cleanup.
func TestRunOwnsItsDevices(t *testing.T) {
	l := newLab(t)
	r := l.start(t, l.experiment(write(100*time.Millisecond)))
	if err := l.direct("power"); err != nil {
		t.Errorf("device_invoke on a streaming device: %v", err)
	}
	<-l.entered
	_, again := l.StartCapture(context.Background(), l.experiment(info(0)))
	for name, err := range map[string]error{"target_op on the stream": l.call("power"), "target_op on the probe": l.call("probe"),
		"device_invoke on the probe": l.direct("probe"), "a second run": again} {
		if code(err) != apperr.Busy {
			t.Errorf("%s: %v, want BUSY", name, err)
		}
	}
	close(l.release)
	if _, err := r.Finalize(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(l.call("power"), l.call("probe")); err != nil {
		t.Errorf("after the run: %v", err)
	}
}

// addHub puts "probe" on a port of a hub that can switch it.
func (l *lab) addHub(t *testing.T) {
	hub := stubDevice("hub", pluginv1.CapPowerSwitch)
	hub.Properties = map[string]string{"usb_hub_location": "3-1"}
	l.s.devs[1].Properties = map[string]string{"usb_location": "3-1.2", "usb": "303a:1001"}
	l.s.devs = append(l.s.devs, hub)
	l.s.info.Methods = append(l.s.info.Methods, &pluginv1.MethodSpec{Capability: pluginv1.CapPowerSwitch, Name: "power_cycle", Danger: pluginv1.Danger_DANGER_CONFIRM})
	old := readUSBTopology
	t.Cleanup(func() { readUSBTopology = old })
	readUSBTopology = func() usbTopology {
		return usbTopology{devices: []usb.Device{{SysName: "3-1", VID: 1, PID: 1}, {SysName: "3-1.2", VID: 0x303a, PID: 0x1001}}, ttyLoc: map[string]string{}}
	}
}

// A USB power cycle takes the port from under every device on it.
func TestPowerCycleOfADeviceInARunIsBusy(t *testing.T) {
	l := newLab(t)
	l.addHub(t)
	r := l.start(t, l.experiment(write(0)))
	<-l.entered
	_, err := l.Target(context.Background(), TargetRequest{Plugin: "stub", Device: "probe", Op: OpUSBPowerCycle, Confirm: true})
	if code(err) != apperr.Busy {
		t.Errorf("%v, want BUSY", err)
	}
	close(l.release)
	if _, err := r.Finalize(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, c := range l.s.calls {
		if c.GetMethod() == "power_cycle" {
			t.Error("the port was switched")
		}
	}
}

// Cancelled while the devices open or the captures start: no step runs, not
// even cleanup, and the devices are free again.
func TestCancelDuringStartupRunsNoStep(t *testing.T) {
	for _, phase := range []string{"open", "start", "start answers anyway"} {
		t.Run(phase, func(t *testing.T) {
			l := newLab(t)
			ctx, cancel := context.WithCancel(context.Background())
			slow := func(ctx context.Context) error {
				cancel()
				if phase == "start answers anyway" {
					return nil
				}
				<-ctx.Done()
				return ctx.Err()
			}
			if phase == "open" {
				l.s.open = slow
			} else {
				l.s.start = func(ctx context.Context, _ *pluginv1.StartCaptureRequest) error { return slow(ctx) }
			}
			cleanup := info(0)
			cleanup.Always = true
			r, err := l.StartCapture(ctx, l.experiment(info(0), cleanup))
			if r != nil || code(err) != apperr.Cancelled {
				t.Fatalf("run %v, err %v", r, err)
			}
			time.Sleep(50 * time.Millisecond)
			if len(l.s.calls) != 0 {
				t.Errorf("%d step(s) ran", len(l.s.calls))
			}
			if phase != "open" && !strings.Contains(l.s.history(), "stop:power") {
				t.Errorf("the capture was not stopped: %s", l.s.history())
			}
			l.s.open, l.s.start = nil, nil
			if err := errors.Join(l.call("power"), l.call("probe")); err != nil {
				t.Errorf("the devices stay in use: %v", err)
			}
		})
	}
}

// A run that starts while the server shuts down does not get to its steps.
func TestRunStartedDuringShutdownRunsNoStep(t *testing.T) {
	l := newLab(t)
	l.StopSteps()
	if _, err := l.StartCapture(context.Background(), l.experiment(info(0))); code(err) != apperr.Cancelled {
		t.Errorf("%v", err)
	}
	if len(l.s.calls) != 0 {
		t.Error("a step ran")
	}
}

// Nobody knows what a crash during a write left behind: also a step that is
// expected to fail does not count as done, and a retry is not suggested.
func TestCrashInADangerousStepIsAnUnknownOutcome(t *testing.T) {
	l := newLab(t)
	l.s.invoke = func(context.Context, *pluginv1.InvokeRequest) error {
		return fmt.Errorf("invoke: %w", plugin.ErrCrashed)
	}
	w := write(0)
	w.ExpectFailure = true
	r := l.start(t, l.experiment(w, info(10*time.Millisecond)))
	res, err := r.Result()
	got := Classify(err)
	if got.Code != apperr.UnknownOutcome || got.Retryable || got.Hint == "" || !strings.Contains(got.Message, "read the state back") {
		t.Errorf("%+v", got)
	}
	if res.Status != "failed" || res.Steps[0].ErrorCode != apperr.UnknownOutcome || res.Steps[1].Status != "skipped" {
		t.Errorf("%+v", res)
	}
	_, err = l.Invoke(context.Background(), InvokeRequest{Plugin: "stub", Device: "probe", Capability: pluginv1.CapDebugProbe, Method: "write", Confirm: true})
	if code(err) != apperr.UnknownOutcome {
		t.Errorf("device_invoke: %v", err)
	}
	if err = l.direct("probe"); code(err) != apperr.PluginCrashed || !Classify(err).Retryable {
		t.Errorf("a safe call: %v", err)
	}
}

// Steps that did not run because the ones before took too long are not
// reported as a complete run.
func TestOverrunIsAFailure(t *testing.T) {
	old := stopGrace
	stopGrace = 50 * time.Millisecond
	defer func() { stopGrace = old }()
	l := newLab(t)
	spec := l.experiment(write(0), info(10*time.Millisecond))
	spec.Duration = 100 * time.Millisecond
	r := l.start(t, spec)
	<-l.entered
	time.Sleep(300 * time.Millisecond)
	close(l.release)
	res, err := r.Result()
	if code(err) != apperr.StepFailed || res.Status != "failed" || res.Steps[0].Status != "ok" || res.Steps[1].Status != "skipped" {
		t.Errorf("%v: %+v", err, res)
	}
}

// supply makes "power" a stream that, like a power supply, goes on until it is
// stopped, or ends by itself if it was given a duration.
func (l *lab) supply() {
	stopped := make(chan struct{})
	var once sync.Once
	l.s.stop = func(string, bool) (*pluginv1.StopCaptureResponse, error) {
		once.Do(func() { close(stopped) })
		return &pluginv1.StopCaptureResponse{}, nil
	}
	l.s.stream = func(ctx context.Context) {
		var end <-chan time.Time
		l.s.mu.Lock()
		if d := l.s.planned[len(l.s.planned)-1]; d > 0 {
			end = time.After(time.Duration(d))
		}
		l.s.mu.Unlock()
		select {
		case <-stopped:
		case <-end:
		case <-ctx.Done():
		}
		l.s.note("off")
	}
}

// The capture that powers the target goes on while a write outlives the
// duration, and stops right after it.
func TestCaptureOutlastsARunningStep(t *testing.T) {
	l := newLab(t)
	l.supply()
	spec := l.experiment(write(50 * time.Millisecond))
	spec.Duration = 100 * time.Millisecond
	r := l.start(t, spec)
	<-l.entered
	time.Sleep(400 * time.Millisecond)
	if h := l.s.history(); h != "" {
		t.Fatalf("during the write, past the duration: %s", h)
	}
	close(l.release)
	res, err := r.Result()
	if err != nil || res.Status != "complete" {
		t.Fatalf("%v %+v", err, res)
	}
	if h := l.s.history(); !strings.HasPrefix(h, "done:write stop:power") || !strings.Contains(h, "off") {
		t.Errorf("order: %s", h)
	}
	if res.OverrunNs < int64(200*time.Millisecond) || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], `step "write"`) {
		t.Errorf("the result does not say so: %d %v", res.OverrunNs, res.Warnings)
	}
}

// A step that hangs holds the capture until its own timeout, not longer.
func TestCaptureOfAHangingStepEndsAtTheStepTimeout(t *testing.T) {
	stepTimeout = 400 * time.Millisecond
	defer func() { stepTimeout = 0 }()
	l := newLab(t)
	l.supply()
	l.s.invoke = func(ctx context.Context, _ *pluginv1.InvokeRequest) error { <-ctx.Done(); return ctx.Err() }
	spec := l.experiment(write(0))
	spec.Duration = 50 * time.Millisecond
	t0 := time.Now()
	res, err := l.start(t, spec).Result()
	if code(err) != apperr.UnknownOutcome || res.Status != "failed" || res.OverrunNs == 0 {
		t.Errorf("%v %+v", err, res)
	}
	if d := time.Since(t0); d < 400*time.Millisecond || d > 5*time.Second {
		t.Errorf("the run took %v", d)
	}
	if h := l.s.history(); !strings.HasPrefix(h, "done:write stop:power") {
		t.Errorf("order: %s", h)
	}
}

// Steps that end in time change nothing: the capture lasts its duration. One
// without steps is timed by the plugin, as before.
func TestCaptureDurationWithoutOverrun(t *testing.T) {
	l := newLab(t)
	l.supply()
	spec := l.experiment(info(0))
	spec.Duration = 300 * time.Millisecond
	t0 := time.Now()
	res, err := l.start(t, spec).Result()
	if err != nil || res.OverrunNs != 0 || len(res.Warnings) != 0 || res.StopReason != "" {
		t.Errorf("%v %+v", err, res)
	}
	if d := time.Since(t0); d < 300*time.Millisecond {
		t.Errorf("ended after %v", d)
	}
	l.supply()
	spec = l.experiment()
	spec.Duration = 50 * time.Millisecond
	if _, err := l.start(t, spec).Result(); err != nil {
		t.Error(err)
	}
	if l.s.planned[0] != 0 || l.s.planned[1] != int64(50*time.Millisecond) {
		t.Errorf("durations given to the plugin: %v", l.s.planned)
	}
}

// A power supply that was not closed properly may still be on: such a run is
// not complete. What went wrong before stays the first error.
func TestControlDeviceThatWasNotClosedFailsTheRun(t *testing.T) {
	const left = "the output MAY STILL BE ON"
	crash := fmt.Errorf("stub close device: %w", plugin.ErrCrashed)
	for name, c := range map[string]struct {
		device          string
		err             error
		fail            string // what fails before
		code            string
		first, contains string
	}{
		"refused":             {device: "probe", err: errors.New(left), code: apperr.UnknownOutcome, first: "closing probe failed", contains: left},
		"plugin died":         {device: "probe", err: crash, code: apperr.UnknownOutcome, first: "probe was not closed, its plugin died", contains: "is unknown"},
		"after a failed step": {device: "probe", err: errors.New(left), fail: "step", code: apperr.StepFailed, first: `step "write"`, contains: left},
		"after a failed start": {device: "probe", err: errors.New(left), fail: "start", code: apperr.UnknownOutcome,
			first: "start capture power: no trigger", contains: left},
		"after a failed open": {device: "probe", err: errors.New(left), fail: "open", code: apperr.UnknownOutcome, first: "open power: gone", contains: left},
		// The stream and the stop of a capture report the crash themselves.
		"capture, plugin died": {device: "power", err: crash},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			l.s.close = func(id string) error {
				if id == c.device {
					return c.err
				}
				return nil
			}
			l.s.invoke = nil
			probeOpen := make(chan struct{})
			switch c.fail {
			case "step":
				l.s.invoke = func(context.Context, *pluginv1.InvokeRequest) error { return errors.New("refused") }
			case "start":
				l.s.start = func(context.Context, *pluginv1.StartCaptureRequest) error { return errors.New("no trigger") }
			case "open":
				l.s.openDevice = func(id string) error {
					if id == "probe" {
						close(probeOpen)
						return nil
					}
					<-probeOpen
					return errors.New("gone")
				}
			}
			spec := l.experiment(write(0))
			spec.Duration = 10 * time.Millisecond
			r, err := l.StartCapture(context.Background(), spec)
			if err == nil {
				var res *RunResult
				res, err = r.Result()
				if want := map[bool]string{true: "complete", false: "failed"}[c.code == ""]; res.Status != want || (res.Error != "") != (c.code != "") {
					t.Errorf("status %q, error %q", res.Status, res.Error)
				}
			}
			got := Classify(err)
			if got.Code != c.code || got.Retryable || !strings.HasPrefix(got.Message, c.first) || !strings.Contains(got.Message, c.contains) {
				t.Errorf("%+v", got)
			}
		})
	}
}

// The same for a single operation: what it did stays in the result, and one that
// only read the device has nothing to undo.
func TestTargetReportsAFailedClose(t *testing.T) {
	const left = "the supply MAY STILL BE ON"
	refused := func(context.Context, *pluginv1.InvokeRequest) error { return errors.New("refused") }
	for name, c := range map[string]struct {
		req     TargetRequest
		invoke  func(context.Context, *pluginv1.InvokeRequest) error
		err     error
		warning string // instead of an error
		first   string
	}{
		"read":              {req: TargetRequest{Op: "info"}, warning: "closing stub/probe failed: " + left},
		"read, plugin died": {req: TargetRequest{Op: "info"}, err: plugin.ErrCrashed, warning: "is unknown"},
		"change":            {req: TargetRequest{Op: "reset"}, first: "reset succeeded, but closing stub/probe failed"},
		"failed change":     {req: TargetRequest{Op: "reset"}, invoke: refused, first: "refused"},
		"change before a read": {req: TargetRequest{Op: "info", Pre: []TargetCall{{Capability: pluginv1.CapDebugProbe, Method: "write"}}},
			first: "info succeeded, but"},
		"dangerous configuration": {req: TargetRequest{Op: "info", Config: map[string]any{"supply_mv": 3300.0}}, first: "info succeeded, but"},
		"usb power cycle":         {req: TargetRequest{Op: OpUSBPowerCycle}, first: "usb-power-cycle succeeded, but closing stub/hub failed"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			l.addHub(t)
			l.s.info.DangerousConfigKeys = []string{"supply_mv"}
			l.s.info.Methods = append(l.s.info.Methods, &pluginv1.MethodSpec{Capability: pluginv1.CapDebugProbe, Name: "reset", Danger: pluginv1.Danger_DANGER_CONFIRM})
			l.s.invoke = c.invoke
			if c.err == nil {
				c.err = errors.New(left)
			}
			l.s.close = func(string) error { return c.err }
			c.req.Plugin, c.req.Device, c.req.Confirm = "stub", "probe", true
			res, err := l.Target(context.Background(), c.req)
			if res == nil || (c.invoke == nil) != (res.Result != nil) {
				t.Fatalf("the result is lost: %+v %v", res, err)
			}
			if c.warning != "" {
				if err != nil || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], c.warning) {
					t.Errorf("%v, warnings %q", err, res.Warnings)
				}
				return
			}
			got := Classify(err)
			if got.Code != apperr.UnknownOutcome || got.Retryable || !strings.HasPrefix(got.Message, c.first) || !strings.Contains(got.Message, left) {
				t.Errorf("%+v", got)
			}
		})
	}
}
