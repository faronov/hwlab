package mcp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/faronov/hwlab/internal/app"
	"github.com/faronov/hwlab/internal/config"
	hmcp "github.com/faronov/hwlab/internal/mcp"
	"github.com/faronov/hwlab/internal/testutil"
)

func connect(t *testing.T) *sdk.ClientSession {
	t.Helper()
	cs, _ := connectWith(t, nil)
	return cs
}

// connectWith connects a client with opts and returns the server's hwlab home.
func connectWith(t *testing.T, opts *sdk.ClientOptions) (*sdk.ClientSession, string) {
	t.Helper()
	cfg := config.Config{Home: t.TempDir(), PluginPaths: []string{testutil.BuildFakePlugin(t)}}
	cfg.SessionsDir = filepath.Join(cfg.Home, "sessions")
	a := app.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { a.Close(context.Background()) })

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	ct, st := sdk.NewInMemoryTransports()
	if _, err := hmcp.NewServer(a).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, opts).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, cfg.Home
}

func call(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any) (*sdk.CallToolResult, map[string]any) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var out map[string]any
	if res.StructuredContent != nil {
		b, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatalf("%s: encode structured result: %v", name, err)
		}
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("%s: decode structured result: %v", name, err)
		}
	}
	return res, out
}

func fakeDevices() []any {
	mk := func(alias, dev string, extra map[string]any) map[string]any {
		cfg := map[string]any{"realtime": false}
		for k, v := range extra {
			cfg[k] = v
		}
		return map[string]any{"alias": alias, "plugin": "fake", "device": dev, "config": cfg}
	}
	return []any{
		mk("power", "power0", map[string]any{"first_tx_ms": 12.34, "period_ms": 100.0}),
		mk("radio", "radio0", nil),
	}
}

func TestToolsListed(t *testing.T) {
	cs := connect(t)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, tl := range res.Tools {
		have[tl.Name] = true
	}
	for _, want := range []string{"device_list", "capture_start", "capture_stop", "session_info", "timeline_query",
		"timeline_nearest", "timeline_correlate", "plot_render", "device_invoke", "power_analyze", "modbus_decode", "waveform_measure", "usb_analyze"} {
		if !have[want] {
			t.Errorf("tool %s not registered", want)
		}
	}
}

func TestCaptureWorkflow(t *testing.T) {
	cs := connect(t)

	_, devs := call(t, cs, "device_list", nil)
	if l, _ := devs["devices"].([]any); len(l) == 0 {
		t.Fatalf("device_list returned no devices: %v", devs)
	}

	res, start := call(t, cs, "capture_start", map[string]any{"name": "mcp-test", "duration": "1s", "devices": fakeDevices(), "nominal_voltage": 3.3})
	if res.IsError {
		t.Fatalf("capture_start failed: %+v", res.Content)
	}
	sid, _ := start["session_id"].(string)
	if sid == "" {
		t.Fatalf("no session id: %v", start)
	}

	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		res, packets := call(t, cs, "timeline_query", map[string]any{"session": sid, "types": []string{"packet"}, "limit": 1})
		if res.IsError {
			t.Fatalf("live timeline_query failed: %+v", res.Content)
		}
		res, progress := call(t, cs, "capture_status", nil)
		if res.IsError {
			t.Fatalf("capture_status failed: %+v", res.Content)
		}
		haveSamples := false
		for _, v := range progress["captures"].([]any) {
			c := v.(map[string]any)
			if c["session_id"] == sid && c["samples"].(float64) > 0 {
				haveSamples = true
			}
		}
		if evs, _ := packets["events"].([]any); len(evs) > 0 && haveSamples {
			break
		}
		select {
		case <-deadline.C:
			t.Fatalf("capture produced no packet/power data: packets=%v progress=%v", packets, progress)
		case <-poll.C:
		}
	}

	res, _ = call(t, cs, "capture_stop", map[string]any{"session": sid})
	if res.IsError {
		t.Fatalf("capture_stop failed: %+v", res.Content)
	}

	_, info := call(t, cs, "session_info", map[string]any{"session": sid})
	if b, _ := json.Marshal(info); !strings.Contains(string(b), "radio") {
		t.Errorf("session_info lacks the radio source: %s", b)
	}

	_, q := call(t, cs, "timeline_query", map[string]any{"session": sid, "types": []string{"packet"}, "limit": 5})
	if evs, _ := q["events"].([]any); len(evs) == 0 || len(evs) > 5 {
		t.Errorf("timeline_query events = %d (want 1..5): %v", len(evs), q)
	}

	_, n := call(t, cs, "timeline_nearest", map[string]any{"session": sid, "at": "12.34ms", "types": []string{"packet"}})
	if b, _ := json.Marshal(n); !strings.Contains(string(b), "delta_ns") {
		t.Errorf("timeline_nearest = %s", b)
	}

	res, _ = call(t, cs, "plot_render", map[string]any{"session": sid, "format": "png"})
	if res.IsError {
		t.Fatalf("plot_render failed: %+v", res.Content)
	}
	var gotImage bool
	for _, c := range res.Content {
		if img, ok := c.(*sdk.ImageContent); ok && len(img.Data) > 100 && img.MIMEType == "image/png" {
			gotImage = true
		}
	}
	if !gotImage {
		t.Error("plot_render must return the PNG inline")
	}
}

func TestDangerousOperationNeedsConfirm(t *testing.T) {
	cs := connect(t)
	args := map[string]any{"plugin": "fake", "device": "power0", "capability": "PowerSource", "method": "set_voltage", "args": map[string]any{"volts": 3.0}}
	res, _ := call(t, cs, "device_invoke", args)
	if !res.IsError {
		t.Fatal("dangerous invoke without confirm must be rejected")
	}
	if len(res.Content) == 0 {
		t.Fatal("error carries no message")
	}
	if tc, ok := res.Content[0].(*sdk.TextContent); !ok || !strings.Contains(tc.Text, "confirm") {
		t.Errorf("error should tell the model to ask for confirmation: %+v", res.Content[0])
	}
}

// A long experiment does not hold the request open: experiment_run returns
// state=running after `wait`, the run goes on, and capture_status with the
// session collects the result.
func TestExperimentRunReturnsEarlyAndStatusCollectsTheResult(t *testing.T) {
	cs := connect(t)
	yaml := "name: long\nduration: 1500ms\ndevices:\n  power:\n    plugin: fake\n    device: power0\n"
	res, out := call(t, cs, "experiment_run", map[string]any{"yaml": yaml, "wait": "0s"})
	if res.IsError || out["state"] != "running" {
		t.Fatalf("experiment_run: %+v %v", res.Content, out)
	}
	sid, _ := out["session_id"].(string)
	if sid == "" || !strings.Contains(out["next"].(string), "capture_status") {
		t.Fatalf("no session id or hint: %v", out)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		res, st := call(t, cs, "capture_status", map[string]any{"session": sid})
		if res.IsError {
			t.Fatalf("capture_status: %+v", res.Content)
		}
		c := st["capture"].(map[string]any)
		if c["state"] == "finished" {
			r, _ := c["result"].(map[string]any)
			if r == nil || r["session_id"] != sid || r["status"] != "complete" || r["samples"].(float64) == 0 {
				t.Fatalf("finished without a result: %v", c)
			}
			break
		}
		if c["duration_ns"].(float64) != 1.5e9 {
			t.Fatalf("status %v", c)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run never finished: %v", c)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if res, _ := call(t, cs, "capture_status", map[string]any{"session": "nope"}); !res.IsError {
		t.Error("an unknown session must be an error")
	}
	// A short run within the default wait still answers with its result.
	res, out = call(t, cs, "experiment_run", map[string]any{"yaml": "name: short\nduration: 200ms\ndevices:\n  power:\n    plugin: fake\n    device: power0\n"})
	if res.IsError || out["state"] != "finished" || out["result"] == nil {
		t.Fatalf("short run: %v", out)
	}
	if res, _ := call(t, cs, "experiment_run", map[string]any{"yaml": yaml, "wait": "2h"}); !res.IsError {
		t.Error("a wait above the maximum must be refused")
	}
}

func TestExperimentRunSendsProgress(t *testing.T) {
	var mu sync.Mutex
	var notes []*sdk.ProgressNotificationParams
	cs, _ := connectWith(t, &sdk.ClientOptions{ProgressNotificationHandler: func(_ context.Context, r *sdk.ProgressNotificationClientRequest) {
		mu.Lock()
		notes = append(notes, r.Params)
		mu.Unlock()
	}})
	p := &sdk.CallToolParams{Name: "experiment_run", Arguments: map[string]any{"wait": "30s",
		"yaml": "name: progress\nduration: 6s\ndevices:\n  power:\n    plugin: fake\n    device: power0\n"}}
	p.SetProgressToken("tok")
	res, err := cs.CallTool(context.Background(), p)
	if err != nil || res.IsError {
		t.Fatalf("experiment_run: %v %+v", err, res)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(notes) == 0 || notes[0].ProgressToken != "tok" || notes[0].Total != 6 || notes[0].Progress <= 0 {
		t.Fatalf("progress notifications: %+v", notes)
	}
}

// Step file arguments of an MCP experiment are confined to the artifacts
// directory like device_invoke's, and their parent directory is created.
func TestExperimentRunConfinesStepPaths(t *testing.T) {
	cs, home := connectWith(t, nil)
	yaml := "name: paths\nduration: 200ms\ndevices:\n  ctl:\n    plugin: fake\n    device: ctl0\n" +
		"steps:\n  - {name: save, at: 10ms, device: ctl, call: DebugProbe.echo, args: {path: dumps/run1/flash.bin}}\n"
	res, out := call(t, cs, "experiment_run", map[string]any{"yaml": yaml})
	if res.IsError || out["state"] != "finished" {
		t.Fatalf("experiment_run: %+v %v", res.Content, out)
	}
	want := filepath.Join(home, "artifacts", "mcp", "dumps", "run1")
	if st, err := os.Stat(want); err != nil || !st.IsDir() {
		t.Fatalf("parent directory %s not created: %v", want, err)
	}
	_, q := call(t, cs, "timeline_query", map[string]any{"session": out["session_id"], "types": []string{"invoke"}})
	if b, _ := json.Marshal(q); !strings.Contains(string(b), filepath.Join(want, "flash.bin")) {
		t.Errorf("the step did not get the confined path: %s", b)
	}
	esc := strings.Replace(yaml, "dumps/run1/flash.bin", "../../escape.bin", 1)
	if res, _ := call(t, cs, "experiment_run", map[string]any{"yaml": esc}); !res.IsError {
		t.Error("a step path escaping the artifacts directory must be refused")
	}
}

// Cancelling experiment_run while it waits aborts the run: it finishes at
// once and a step that had not started never runs. (An expired wait instead
// leaves it running: TestExperimentRunReturnsEarlyAndStatusCollectsTheResult.)
func TestExperimentRunCancelAbortsTheRun(t *testing.T) {
	cs := connect(t)
	yaml := "name: aborted\nduration: 60s\ndevices:\n  power:\n    plugin: fake\n    device: power0\n  ctl:\n    plugin: fake\n    device: ctl0\n" +
		"steps:\n  - {name: late, at: 50s, device: ctl, call: DebugProbe.echo}\n"
	call(t, cs, "device_list", nil) // launch the plugin before the timed call
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	answer := make(chan error, 1)
	go func() {
		_, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "experiment_run", Arguments: map[string]any{"yaml": yaml, "wait": "60s"}})
		answer <- err
	}()
	var run map[string]any
	waitFor := func(state string) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); run == nil || run["state"] != state; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the run is not %s: %v", state, run)
			}
			_, st := call(t, cs, "capture_status", nil)
			captures, _ := st["captures"].([]any)
			for _, c := range captures {
				if c := c.(map[string]any); c["name"] == "aborted" {
					run = c
				}
			}
		}
	}
	waitFor("running")
	cancel()
	if err := <-answer; err == nil {
		t.Fatal("a cancelled call returned a result")
	}
	waitFor("finished")
	_, st := call(t, cs, "capture_status", map[string]any{"session": run["session_id"]})
	if b, _ := json.Marshal(st); !strings.Contains(string(b), `"status":"skipped"`) {
		t.Errorf("the step was not skipped: %s", b)
	}
	_, q := call(t, cs, "timeline_query", map[string]any{"session": run["session_id"], "types": []string{"invoke"}})
	if evs, _ := q["events"].([]any); len(evs) != 0 {
		t.Fatalf("a step ran after the cancel: %v", evs)
	}
}

// capture_stop ends a background experiment at once: a step due later never
// runs (the stop does not wait for it in the stream drain).
func TestCaptureStopSkipsPendingSteps(t *testing.T) {
	cs := connect(t)
	yaml := "name: stopped\nduration: 20s\ndevices:\n  power:\n    plugin: fake\n    device: power0\n  ctl:\n    plugin: fake\n    device: ctl0\n" +
		"steps:\n  - {name: late, at: 3s, device: ctl, call: DebugProbe.echo}\n"
	res, out := call(t, cs, "experiment_run", map[string]any{"yaml": yaml, "wait": "0s"})
	if res.IsError || out["state"] != "running" {
		t.Fatalf("experiment_run: %+v %v", res.Content, out)
	}
	sid := out["session_id"].(string)
	time.Sleep(300 * time.Millisecond)
	t0 := time.Now()
	res, stop := call(t, cs, "capture_stop", map[string]any{"session": sid})
	if res.IsError {
		t.Fatalf("capture_stop: %+v", res.Content)
	}
	if d := time.Since(t0); d > 2500*time.Millisecond {
		t.Errorf("capture_stop took %v: it waited for the pending step", d)
	}
	if b, _ := json.Marshal(stop); strings.Contains(string(b), "did not drain") {
		t.Errorf("stop: %s", b)
	}
	time.Sleep(3 * time.Second) // past the step's time
	_, q := call(t, cs, "timeline_query", map[string]any{"session": sid, "types": []string{"invoke"}})
	if evs, _ := q["events"].([]any); len(evs) != 0 {
		t.Fatalf("a step ran after capture_stop: %v", evs)
	}
}

// A long target_op does not hold the request open: after `wait` it answers
// state=running with a job id, the call goes on, and job_status collects the
// result (a full flash backup over MCP took longer than the client's limit).
func TestTargetOpReturnsEarlyAndJobStatusCollectsTheResult(t *testing.T) {
	cs := connect(t)
	op := map[string]any{"plugin": "fake", "device": "debug0", "op": "flash-read", "args": map[string]any{"delay_ms": 1500}, "wait": "0s"}
	res, out := call(t, cs, "target_op", op)
	if res.IsError || out["state"] != "running" || out["result"] != nil {
		t.Fatalf("target_op: %+v %v", res.Content, out)
	}
	id, _ := out["job_id"].(string)
	if id == "" || !strings.Contains(out["next"].(string), "job_status") {
		t.Fatalf("no job id or hint: %v", out)
	}
	_, all := call(t, cs, "job_status", nil)
	if l, _ := all["jobs"].([]any); len(l) != 1 || l[0].(map[string]any)["state"] != "running" {
		t.Fatalf("job list: %v", all)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		res, st := call(t, cs, "job_status", map[string]any{"job": id})
		if res.IsError {
			t.Fatalf("job_status: %+v", res.Content)
		}
		j := st["job"].(map[string]any)
		if j["state"] == "finished" {
			r, _ := j["result"].(map[string]any)
			if r == nil || r["plugin"] != "fake" || r["result"].(map[string]any)["waited_ms"] != 1500.0 || j["error"] != nil {
				t.Fatalf("finished without the result: %v", j)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the job never finished: %v", j)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if res, _ := call(t, cs, "job_status", map[string]any{"job": "job-999"}); !res.IsError {
		t.Error("an unknown job must be an error")
	}
	// A call that finishes within the default wait answers as before.
	delete(op, "wait")
	res, out = call(t, cs, "device_invoke", map[string]any{"plugin": "fake", "device": "debug0", "capability": "FlashProgramming", "method": "read", "args": map[string]any{"delay_ms": 10}})
	if res.IsError || out["result"].(map[string]any)["waited_ms"] != 10.0 || out["job_id"] != nil {
		t.Fatalf("short call: %v", out)
	}
	if _, all := call(t, cs, "job_status", nil); len(all["jobs"].([]any)) != 1 {
		t.Fatalf("a call answered directly is not a job: %v", all)
	}
	op["wait"] = "2h"
	if res, _ := call(t, cs, "target_op", op); !res.IsError {
		t.Error("a wait above the maximum must be refused")
	}
}

// Cancelling device_invoke while it waits cancels the call (only an expired
// wait leaves it running).
func TestDeviceInvokeCancelStopsTheCall(t *testing.T) {
	cs := connect(t)
	call(t, cs, "device_list", nil) // launch the plugin before the timed call
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	args := map[string]any{"plugin": "fake", "device": "debug0", "capability": "FlashProgramming", "method": "read", "args": map[string]any{"delay_ms": 10000}, "wait": "30s"}
	if _, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "device_invoke", Arguments: args}); err == nil {
		t.Fatal("a cancelled call returned a result")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, all := call(t, cs, "job_status", nil)
		if len(all["jobs"].([]any)) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the cancelled call went on: %v", all)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A call to a device that a background job still uses is refused as BUSY
// (naming the job) instead of re-opening the device under it: plugins keep
// one session per device, so a second open or close would end the job's.
func TestOverlappingCallsOnABusyDeviceAreRefused(t *testing.T) {
	cs := connect(t)
	call(t, cs, "device_list", nil) // launch the plugin before the timed calls
	// The wait lets the job reach the device before the next calls.
	slow := map[string]any{"plugin": "fake", "device": "debug0", "op": "flash-read", "args": map[string]any{"delay_ms": 5000}, "wait": "2s"}
	_, out := call(t, cs, "target_op", slow)
	id, _ := out["job_id"].(string)
	if id == "" {
		t.Fatalf("no job: %v", out)
	}
	busy := func(name string, args map[string]any) {
		t.Helper()
		res, out := call(t, cs, name, args)
		e, _ := out["error"].(map[string]any)
		if !res.IsError || e["code"] != "BUSY" || !strings.Contains(e["message"].(string), id) {
			t.Fatalf("%s on the busy device: %v", name, out)
		}
	}
	busy("target_op", map[string]any{"plugin": "fake", "device": "debug0", "op": "flash-read"})
	busy("device_invoke", map[string]any{"plugin": "fake", "device": "debug0", "capability": "FlashProgramming", "method": "read"})
	// Another device of the same plugin is not held.
	if res, out := call(t, cs, "target_op", map[string]any{"plugin": "fake", "device": "power0", "op": "flash-read"}); res.IsError {
		t.Fatalf("another device: %v", out)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		_, st := call(t, cs, "job_status", map[string]any{"job": id})
		j := st["job"].(map[string]any)
		if j["state"] == "finished" {
			if j["error"] != nil || j["result"].(map[string]any)["result"].(map[string]any)["waited_ms"] != 5000.0 {
				t.Fatalf("the job was disturbed: %v", j)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the job never finished: %v", j)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if res, out := call(t, cs, "target_op", map[string]any{"plugin": "fake", "device": "debug0", "op": "flash-read"}); res.IsError {
		t.Fatalf("the device stayed busy after the job: %v", out)
	}
}

// capture_start and experiment_run refuse a device that a background
// target_op still uses (opening it would replace the job's session), for
// streaming targets and control devices alike; free devices still capture.
func TestCaptureRefusesADeviceAJobUses(t *testing.T) {
	cs := connect(t)
	call(t, cs, "device_list", nil) // launch the plugin before the timed calls
	var ids []string
	for _, dev := range []string{"debug0", "ctl0"} {
		// The wait lets the job reach the device before the next calls.
		_, out := call(t, cs, "target_op", map[string]any{"plugin": "fake", "device": dev, "op": "flash-read", "args": map[string]any{"delay_ms": 6000}, "wait": "2s"})
		id, _ := out["job_id"].(string)
		if id == "" {
			t.Fatalf("no job on %s: %v", dev, out)
		}
		ids = append(ids, id)
	}
	busy := func(name, id string, args map[string]any) {
		t.Helper()
		res, out := call(t, cs, name, args)
		e, _ := out["error"].(map[string]any)
		if !res.IsError || e["code"] != "BUSY" || !strings.Contains(e["message"].(string), id) {
			t.Fatalf("%s on a device of %s: %v", name, id, out)
		}
	}
	dev := func(alias, d string) map[string]any {
		return map[string]any{"alias": alias, "plugin": "fake", "device": d, "config": map[string]any{"realtime": false}}
	}
	busy("capture_start", ids[0], map[string]any{"duration": "200ms", "devices": []any{dev("power", "power0"), dev("dbg", "debug0")}})
	busy("capture_start", ids[1], map[string]any{"duration": "200ms", "devices": []any{dev("power", "power0"), dev("ctl", "ctl0")}})
	busy("experiment_run", ids[0], map[string]any{"yaml": "name: busy\nduration: 200ms\ndevices:\n  dbg:\n    plugin: fake\n    device: debug0\n"})
	res, out := call(t, cs, "experiment_run", map[string]any{"yaml": "name: free\nduration: 200ms\ndevices:\n  power:\n    plugin: fake\n    device: power0\n"})
	if res.IsError || out["state"] != "finished" {
		t.Fatalf("a free device: %v", out)
	}
	for _, id := range ids {
		deadline := time.Now().Add(20 * time.Second)
		for {
			_, st := call(t, cs, "job_status", map[string]any{"job": id})
			j := st["job"].(map[string]any)
			if j["state"] == "finished" {
				if j["error"] != nil {
					t.Fatalf("the job was disturbed: %v", j)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the job never finished: %v", j)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	res, out = call(t, cs, "experiment_run", map[string]any{"yaml": "name: after\nduration: 200ms\ndevices:\n  dbg:\n    plugin: fake\n    device: debug0\n  ctl:\n    plugin: fake\n    device: ctl0\n"})
	if res.IsError || out["state"] != "finished" {
		t.Fatalf("the devices stayed busy after the jobs: %v", out)
	}
}

// A failed experiment is an error result that carries the partial result.
func TestFailedExperimentIsAnErrorResult(t *testing.T) {
	cs := connect(t)
	yaml := "name: bad\nduration: 1s\ndevices:\n  ctl:\n    plugin: fake\n    device: ctl0\n" +
		"steps:\n  - {name: bad, at: 10ms, device: ctl, call: PowerSource.set_voltage, args: {volts: 9}}\n" +
		"  - {name: next, at: 20ms, device: ctl, call: DebugProbe.echo}\n"
	res, out := call(t, cs, "experiment_run", map[string]any{"yaml": yaml, "confirm": true})
	info, _ := out["error"].(map[string]any)
	partial, _ := out["partial"].(map[string]any)
	if !res.IsError || info["code"] != "STEP_FAILED" || info["retryable"] != false || partial["status"] != "failed" || len(partial["steps"].([]any)) != 2 {
		t.Fatalf("isError=%v %v", res.IsError, out)
	}
	res, out = call(t, cs, "capture_stop", map[string]any{"session": out["session_id"]})
	if !res.IsError || out["partial"] == nil {
		t.Errorf("capture_stop of a failed run: isError=%v %v", res.IsError, out)
	}

	yaml = "name: left-on\nduration: 1s\ndevices:\n  ctl:\n    plugin: fake\n    device: ctl0\n    close_error: MAY STILL BE ON\n" +
		"steps:\n  - {name: ok, at: 10ms, device: ctl, call: DebugProbe.echo}\n"
	res, out = call(t, cs, "experiment_run", map[string]any{"yaml": yaml})
	info, _ = out["error"].(map[string]any)
	partial, _ = out["partial"].(map[string]any)
	if !res.IsError || info["code"] != "UNKNOWN_OUTCOME" || info["retryable"] != false || !strings.Contains(fmt.Sprint(info["message"]), "MAY STILL BE ON") || partial["status"] != "failed" {
		t.Errorf("a supply left on: isError=%v %v", res.IsError, out)
	}
}

// When the client goes away the server waits for its background job. The
// pending step of an experiment must not run in that time.
func TestDisconnectDropsStepsBeforeDrainingJobs(t *testing.T) {
	home := t.TempDir()
	r := startRaw(t, serverOpts{Plugins: []string{"fake"}, Home: home})
	r.initialize(t)
	yaml := "name: orphan\\nduration: 20s\\ndevices:\\n  ctl:\\n    plugin: fake\\n    device: ctl0\\n" +
		"steps:\\n  - {name: late, at: 3s, device: ctl, call: DebugProbe.echo}\\n"
	r.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"experiment_run","arguments":{"wait":"0s","yaml":"` + yaml + `"}}}`)
	r.recv(t)
	r.send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"target_op","arguments":{"wait":"0s","plugin":"fake","device":"debug0","op":"flash-read","args":{"delay_ms":5000}}}}`)
	r.recv(t)
	t0 := time.Now()
	_ = r.in.Close()
	_ = r.exited(t, 30*time.Second)
	if time.Since(t0) < 3*time.Second {
		t.Fatal("the server did not wait for its job: the test shows nothing")
	}
	found, err := filepath.Glob(filepath.Join(home, "sessions", "*", "timeline.jsonl"))
	if err != nil || len(found) != 1 {
		t.Fatalf("sessions: %v %v", found, err)
	}
	if b, err := os.ReadFile(found[0]); err != nil || strings.Contains(string(b), "late") {
		t.Errorf("the step ran without a client (%v): %s", err, b)
	}
}
