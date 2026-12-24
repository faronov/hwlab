package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/experiment"
	"github.com/faronov/hwlab/internal/policy"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// captureOf runs one capture of the stub through the experiment path that the
// CLI, YAML files and MCP share.
func captureOf(a *App, cfg map[string]any, confirm bool) error {
	_, err := a.RunExperiment(context.Background(), &experiment.Experiment{Name: "x", Duration: experiment.Duration(1),
		Devices: []experiment.DeviceSpec{{Alias: "s", Plugin: "stub", Config: cfg}}}, confirm)
	return err
}

// No declared key is present: only the plugin knows that this spelling of the
// mode energizes the target. What it names is what must be confirmed, and what
// was confirmed is what the device is opened and started with.
func TestEffectiveConfigurationIsAuthorised(t *testing.T) {
	a := internalApp(t)
	effective, err := structpb.NewStruct(map[string]any{"mode": "source", "mv": 1800.0})
	if err != nil {
		t.Fatal(err)
	}
	s := addStub(t, a, &stub{
		info: &pluginv1.PluginInfo{Methods: []*pluginv1.MethodSpec{{Capability: pluginv1.CapDebugProbe, Name: "info", Danger: pluginv1.Danger_DANGER_SAFE}}},
		prepare: func(map[string]any) (*pluginv1.PrepareConfigResponse, error) {
			return &pluginv1.PrepareConfigResponse{Config: effective, Dangers: []*pluginv1.ConfigDanger{{Key: "mode", Description: "supplies 1800 mV"}}}, nil
		}})
	cfg := map[string]any{"mode": " SRC "}
	target := func(confirm bool) error {
		_, err := a.Target(context.Background(), TargetRequest{Plugin: "stub", Op: "info", Config: cfg, Confirm: confirm})
		return err
	}
	for name, err := range map[string]error{"capture": captureOf(a, cfg, false), "target_op": target(false)} {
		if !policy.IsConfirmationRequired(err) || !strings.Contains(err.Error(), "supplies 1800 mV") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(s.opened) != 0 {
		t.Fatalf("a refused configuration reached the device: %v", s.opened)
	}
	if err := captureOf(a, cfg, true); err != nil {
		t.Fatal(err)
	}
	if err := target(true); err != nil {
		t.Fatal(err)
	}
	for _, got := range append(s.opened, s.started...) {
		if got["mode"] != "source" || got["mv"] != 1800.0 {
			t.Errorf("the device got %v, not what was authorised", got)
		}
	}
	if len(s.opened) != 2 || len(s.started) != 1 {
		t.Errorf("opened %d, started %d", len(s.opened), len(s.started))
	}
}

// The plugin is told what the device is opened for, since a setting may have
// no effect in one of the uses.
func TestPrepareConfigIsToldTheUse(t *testing.T) {
	a := internalApp(t)
	s := addStub(t, a, &stub{info: &pluginv1.PluginInfo{Methods: []*pluginv1.MethodSpec{{Capability: pluginv1.CapDebugProbe, Name: "info", Danger: pluginv1.Danger_DANGER_SAFE}}}})
	if err := captureOf(a, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RunExperiment(context.Background(), &experiment.Experiment{Name: "x", Duration: experiment.Duration(1),
		Devices: []experiment.DeviceSpec{{Alias: "s", Plugin: "stub", Control: true}}, Steps: []experiment.Step{{Device: "s", Call: "DebugProbe.info"}}}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Target(context.Background(), TargetRequest{Plugin: "stub", Op: "info"}); err != nil {
		t.Fatal(err)
	}
	want := []pluginv1.ConfigUse{pluginv1.ConfigUse_CONFIG_USE_CAPTURE, pluginv1.ConfigUse_CONFIG_USE_CONTROL, pluginv1.ConfigUse_CONFIG_USE_CONTROL}
	if !slices.Equal(s.uses, want) {
		t.Errorf("uses %v, want %v", s.uses, want)
	}
}
