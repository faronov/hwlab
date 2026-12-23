package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/faronov/hwlab/internal/app"
	"github.com/faronov/hwlab/internal/apperr"
	"github.com/faronov/hwlab/internal/experiment"
	"github.com/faronov/hwlab/internal/policy"
	"github.com/faronov/hwlab/internal/replay"
	"github.com/faronov/hwlab/internal/timeline"
)

func stepExperiment(steps ...experiment.Step) *experiment.Experiment {
	return &experiment.Experiment{
		Name:     "steps",
		Duration: experiment.Duration(300 * time.Millisecond),
		Devices:  []experiment.DeviceSpec{{Alias: "ctl", Plugin: "fake", Device: "ctl0", Config: map[string]any{}}},
		Steps:    steps,
	}
}

func invokes(evs []timeline.Event) []timeline.Event {
	var out []timeline.Event
	for _, e := range evs {
		if e.Type == timeline.TypeInvoke {
			out = append(out, e)
		}
	}
	return out
}

// A control-only device (no capture capability) is driven by timed steps and
// every call lands on the timeline, in time order.
func TestStepsOnControlDevice(t *testing.T) {
	ctx := context.Background()
	a := newApp(t)
	res, err := a.RunExperiment(ctx, stepExperiment(
		experiment.Step{Name: "late", At: experiment.Duration(100 * time.Millisecond), Device: "ctl", Call: "DebugProbe.echo", Args: map[string]any{"n": 2.0}},
		experiment.Step{Name: "early", At: experiment.Duration(20 * time.Millisecond), Device: "ctl", Call: "DebugProbe.echo", Args: map[string]any{"n": 1.0}},
	), false)
	if err != nil || res.Status != "complete" || len(res.Warnings) != 0 {
		t.Fatalf("run: %+v err=%v", res, err)
	}
	evs, err := a.QueryTimeline(app.TimelineQuery{Session: res.SessionID})
	if err != nil {
		t.Fatal(err)
	}
	inv := invokes(evs)
	if len(inv) != 2 {
		t.Fatalf("want 2 invoke events, got %d: %+v", len(inv), evs)
	}
	if inv[0].Data["step"] != "early" || inv[1].Data["step"] != "late" || inv[0].TimestampNs >= inv[1].TimestampNs {
		t.Errorf("steps out of order: %+v", inv)
	}
	if inv[0].Data["ok"] != true || inv[0].SourceID != "ctl" {
		t.Errorf("unexpected invoke event: %+v", inv[0])
	}
	if got := inv[0].Data["result"].(map[string]any)["n"]; got != 1.0 {
		t.Errorf("result not recorded: %v", inv[0].Data)
	}
}

func TestDangerousStepNeedsConfirmation(t *testing.T) {
	a := newApp(t)
	e := stepExperiment(experiment.Step{Name: "v", At: experiment.Duration(10 * time.Millisecond), Device: "ctl", Call: "PowerSource.set_voltage", Args: map[string]any{"volts": 3.0}})
	_, err := a.RunExperiment(context.Background(), e, false)
	if !policy.IsConfirmationRequired(err) {
		t.Fatalf("want confirmation-required, got %v", err)
	}
	if ss, _ := a.ListSessions(); len(ss) != 0 {
		t.Errorf("a refused run must not create a session, found %d", len(ss))
	}
	if res, err := a.RunExperiment(context.Background(), e, true); err != nil || res.Status != "complete" {
		t.Fatalf("confirmed run: %+v %v", res, err)
	}
}

func at(ms int, name, call string, mod func(*experiment.Step)) experiment.Step {
	s := experiment.Step{Name: name, At: experiment.Duration(time.Duration(ms) * time.Millisecond), Device: "ctl", Call: call}
	if call == "PowerSource.set_voltage" {
		s.Args = map[string]any{"volts": 9.0} // out of range: refused by the plugin
	}
	if mod != nil {
		mod(&s)
	}
	return s
}

func statuses(res *app.RunResult) string {
	var out []string
	for _, s := range res.Steps {
		out = append(out, s.Name+"="+s.Status)
	}
	return strings.Join(out, " ")
}

// A failed erase or verification must not be followed by a boot: the normal
// steps end, cleanup runs, and the run and its session are failed.
func TestFailedStepEndsTheRun(t *testing.T) {
	ctx := context.Background()
	a := newApp(t)
	always := func(s *experiment.Step) { s.Always = true }
	res, err := a.RunExperiment(ctx, stepExperiment(
		at(10, "first", "DebugProbe.echo", nil),
		at(20, "bad", "PowerSource.set_voltage", nil),
		at(30, "boot", "DebugProbe.echo", nil),
		at(290, "cleanup", "DebugProbe.echo", always),
		at(295, "cleanup-fails-too", "PowerSource.set_voltage", always),
		at(300, "last-cleanup", "DebugProbe.echo", always),
	), true)
	if app.Classify(err).Code != apperr.StepFailed || !strings.Contains(err.Error(), `"bad"`) || app.Classify(err).Retryable {
		t.Fatalf("error %v", err)
	}
	want := "first=ok bad=failed boot=skipped cleanup=ok cleanup-fails-too=failed last-cleanup=ok"
	if res.Status != "failed" || statuses(res) != want {
		t.Fatalf("status %s, steps %s, want %s", res.Status, statuses(res), want)
	}
	info, err := a.SessionInfo(res.SessionID)
	if err != nil || info.Meta.Status != "failed" || len(info.Meta.Steps) != 6 || info.Meta.Steps[1].Error == "" {
		t.Errorf("session: %+v %v", info.Meta, err)
	}
	evs, _ := a.QueryTimeline(app.TimelineQuery{Session: res.SessionID})
	inv := invokes(evs)
	if len(inv) != 5 || inv[1].Data["ok"] != false || inv[1].Data["error"] == "" {
		t.Fatalf("invoke events: %+v", inv)
	}
	if d := time.Duration(inv[2].TimestampNs); d > 250*time.Millisecond {
		t.Errorf("cleanup waited for its time (%v) after the failure", d)
	}
	// An undeclared method is refused before anything runs.
	_, err = a.RunExperiment(ctx, stepExperiment(experiment.Step{Name: "x", Device: "ctl", Call: "DebugProbe.nope"}), false)
	if err == nil || !strings.Contains(err.Error(), "does not declare") {
		t.Fatalf("undeclared method: %v", err)
	}
}

func TestToleratedAndExpectedFailures(t *testing.T) {
	ctx := context.Background()
	a := newApp(t)
	expect := func(s *experiment.Step) { s.ExpectFailure = true }
	res, err := a.RunExperiment(ctx, stepExperiment(
		at(10, "optional", "PowerSource.set_voltage", func(s *experiment.Step) { s.ContinueOnError = true }),
		at(20, "refused", "PowerSource.set_voltage", expect),
		at(30, "next", "DebugProbe.echo", nil),
	), true)
	if err != nil || res.Status != "complete" || statuses(res) != "optional=failed refused=failed_as_expected next=ok" {
		t.Fatalf("%v: %s %s", err, res.Status, statuses(res))
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "optional") {
		t.Errorf("want a warning about the tolerated failure only: %v", res.Warnings)
	}
	res, err = a.RunExperiment(ctx, stepExperiment(at(10, "refused", "DebugProbe.echo", expect), at(20, "next", "DebugProbe.echo", nil)), true)
	if app.Classify(err).Code != apperr.StepFailed || statuses(res) != "refused=failed next=skipped" {
		t.Errorf("a negative test that succeeds must fail the run: %v %s", err, statuses(res))
	}
}

func TestControlOnlyRunWithoutStepsIsRefused(t *testing.T) {
	_, err := newApp(t).RunExperiment(context.Background(), stepExperiment(), false)
	if err == nil || !strings.Contains(err.Error(), "nothing to run") {
		t.Fatalf("got %v", err)
	}
}

// Invoke events replay without the plugin, like any other timeline event.
func TestStepsReplayWithoutPlugin(t *testing.T) {
	ctx := context.Background()
	a := newApp(t)
	res, err := a.RunExperiment(ctx, stepExperiment(experiment.Step{Name: "e", At: experiment.Duration(10 * time.Millisecond), Device: "ctl", Call: "DebugProbe.echo", Args: map[string]any{"k": "v"}}), false)
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := a.ListSessions()
	if len(ms) != 1 || len(ms[0].Devices) != 1 || len(ms[0].Captures) != 0 {
		t.Fatalf("control device must be listed without a capture entry: %+v", ms)
	}

	b := newApp(t)
	b.Cfg.SessionsDir = a.Cfg.SessionsDir
	if err := b.UseReplay(res.SessionID); err != nil {
		t.Fatal(err)
	}
	rr, err := b.RunExperiment(ctx, &experiment.Experiment{Name: "replay", Duration: experiment.Duration(time.Second),
		Devices: []experiment.DeviceSpec{{Alias: "ctl", Plugin: replay.PluginID, Device: "ctl", Config: map[string]any{}}}}, false)
	if err != nil || rr.Status != "complete" {
		t.Fatalf("replay: %+v %v", rr, err)
	}
	evs, err := b.QueryTimeline(app.TimelineQuery{Session: rr.SessionID})
	if err != nil {
		t.Fatal(err)
	}
	if inv := invokes(evs); len(inv) != 1 || inv[0].Data["method"] != "echo" {
		t.Fatalf("replayed invoke events: %+v", inv)
	}
}

// Missing parent directories of step file arguments are created inside the
// working directory or the artifacts directory, and refused elsewhere before
// the run starts.
func TestStepFileDirectoriesAreCreatedOnlyInsideAllowedRoots(t *testing.T) {
	ctx := context.Background()
	a := newApp(t)
	wd := t.TempDir()
	t.Chdir(wd)
	outside := t.TempDir()
	step := func(p string) *experiment.Experiment {
		return stepExperiment(experiment.Step{Name: "save", At: experiment.Duration(10 * time.Millisecond), Device: "ctl", Call: "DebugProbe.echo",
			Args: map[string]any{"path": p}})
	}
	for _, p := range []string{filepath.Join("out", "nested", "flash.bin"), filepath.Join(a.ArtifactsRoot(), "exp", "x.bin"), filepath.Join(outside, "x.bin")} {
		res, err := a.RunExperiment(ctx, step(p), false)
		if err != nil || res.Status != "complete" {
			t.Fatalf("%s: %+v %v", p, res, err)
		}
		st, err := os.Stat(filepath.Dir(p))
		if err != nil || !st.IsDir() {
			t.Fatalf("%s: parent not created: %v", p, err)
		}
	}
	if st, _ := os.Stat(filepath.Join(wd, "out", "nested")); st.Mode().Perm() != 0o700 {
		t.Errorf("created with mode %v, want 0700", st.Mode().Perm())
	}
	if err := os.Symlink(outside, filepath.Join(wd, "link")); err != nil {
		t.Fatal(err)
	}
	n, _ := a.ListSessions()
	for _, p := range []string{filepath.Join("..", "escape", "x.bin"), filepath.Join(outside, "missing", "x.bin"), filepath.Join("link", "sub", "x.bin")} {
		_, err := a.RunExperiment(ctx, step(p), false)
		if app.Classify(err).Code != apperr.PathDenied {
			t.Errorf("%s: %v, want PATH_DENIED", p, err)
		}
	}
	if m, _ := a.ListSessions(); len(m) != len(n) {
		t.Errorf("a refused step path must not start a run")
	}
	if _, err := os.Stat(filepath.Join(outside, "sub")); err == nil {
		t.Error("a directory was created through a symlink out of the working directory")
	}
}

// Cancelling an experiment aborts it: a step already done stays on the
// timeline, a step that has not started never runs.
func TestCancelledExperimentSkipsPendingSteps(t *testing.T) {
	a := newApp(t)
	e := stepExperiment(
		experiment.Step{Name: "early", At: experiment.Duration(10 * time.Millisecond), Device: "ctl", Call: "DebugProbe.echo"},
		experiment.Step{Name: "late", At: experiment.Duration(1500 * time.Millisecond), Device: "ctl", Call: "DebugProbe.echo"},
	)
	e.Duration = experiment.Duration(3 * time.Second)
	if _, errs := a.ListDevices(context.Background()); len(errs) > 0 { // launch the plugin first
		t.Fatal(errs)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	res, err := a.RunExperiment(ctx, e, false)
	if app.Classify(err).Code != apperr.Cancelled || res == nil || res.Status != "aborted" || res.StopReason == "" || statuses(res) != "early=ok late=skipped" {
		t.Fatalf("aborted run: %+v %v", res, err)
	}
	if d := time.Since(t0); d > 1200*time.Millisecond {
		t.Errorf("the abort took %v", d)
	}
	time.Sleep(1500 * time.Millisecond) // past the late step's time
	evs, err := a.QueryTimeline(app.TimelineQuery{Session: res.SessionID})
	if err != nil {
		t.Fatal(err)
	}
	inv := invokes(evs)
	if len(inv) != 1 || inv[0].Data["step"] != "early" {
		t.Fatalf("want only the early step, got %+v", inv)
	}
}

// Shutting the app down finalises running captures without letting their
// pending steps fire.
func TestCloseSkipsPendingSteps(t *testing.T) {
	a := newApp(t)
	e := stepExperiment(experiment.Step{Name: "late", At: experiment.Duration(4 * time.Second), Device: "ctl", Call: "DebugProbe.echo"})
	e.Duration = experiment.Duration(10 * time.Second)
	e.Devices = append(e.Devices, experiment.DeviceSpec{Alias: "power", Plugin: "fake", Device: "power0", Config: map[string]any{}})
	r, err := a.StartCapture(context.Background(), app.ExperimentSpec(e, false))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	t0 := time.Now()
	a.Close(context.Background())
	if d := time.Since(t0); d > 3500*time.Millisecond {
		t.Errorf("Close took %v: it waited for the pending step", d)
	}
	res, _ := r.Result()
	time.Sleep(time.Until(t0.Add(4 * time.Second)))
	evs, err := a.QueryTimeline(app.TimelineQuery{Session: res.SessionID})
	if err != nil {
		t.Fatal(err)
	}
	if inv := invokes(evs); len(inv) != 0 {
		t.Fatalf("a step ran after Close: %+v", inv)
	}
}
