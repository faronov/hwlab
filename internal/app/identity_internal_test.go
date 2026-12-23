package app

import (
	"context"
	"testing"

	"github.com/faronov/hwlab/internal/apperr"
	"github.com/faronov/hwlab/internal/experiment"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

func infoMethod() *pluginv1.PluginInfo {
	return &pluginv1.PluginInfo{Methods: []*pluginv1.MethodSpec{{Capability: pluginv1.CapDebugProbe, Name: "info", Danger: pluginv1.Danger_DANGER_SAFE}}}
}

// However a device is reached through a chip seen there earlier, the plugin is
// told which chip it has to find; uses that no plugin checks are refused.
func TestExpectedIdentityReachesThePlugin(t *testing.T) {
	ctx := context.Background()
	a := internalApp(t)
	ctl, stream := stubDevice("ctl", pluginv1.CapDebugProbe), stubDevice("stream", pluginv1.CapDebugProbe, pluginv1.CapTimedCapture)
	ctl.LastSeen = &pluginv1.LastSeen{Identity: "00:12:4B:00:00:00:00:01", Time: "2026-01-02T03:04:05Z"}
	stream.LastSeen = &pluginv1.LastSeen{Identity: "00:12:4B:00:00:00:00:02", Time: "2026-01-02T03:04:05Z"}
	s := addStub(t, a, &stub{info: infoMethod(), devs: []*pluginv1.Device{ctl, stream}})
	run := func(dev string) error {
		_, err := a.RunExperiment(ctx, &experiment.Experiment{Name: "x", Duration: experiment.Duration(1),
			Devices: []experiment.DeviceSpec{{Alias: "s", Plugin: "stub", Device: dev}},
			Steps:   []experiment.Step{{Device: "s", Call: "DebugProbe.info"}}}, false)
		return err
	}
	if _, err := a.Invoke(ctx, InvokeRequest{Plugin: "stub", Device: "00124b0000000001", Capability: "DebugProbe", Method: "info"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Target(ctx, TargetRequest{Device: "00124b0000000001", Op: "info"}); err != nil {
		t.Fatal(err)
	}
	if err := run("00124b0000000001"); err != nil {
		t.Fatal(err)
	}
	if len(s.calls) != 3 {
		t.Fatalf("%d calls", len(s.calls))
	}
	for i, c := range s.calls {
		if c.GetDeviceId() != "ctl" || c.GetExpectIdentity() != "00:12:4B:00:00:00:00:01" {
			t.Errorf("call %d: %v", i, c)
		}
	}
	_, power := a.Target(ctx, TargetRequest{Device: "00124b0000000001", Op: OpUSBPowerCycle, Args: map[string]any{"dry_run": true}})
	for name, err := range map[string]error{"capture": run("00124b0000000002"), OpUSBPowerCycle: power} {
		if Classify(err).Code != apperr.PreconditionFailed {
			t.Errorf("%s: %v", name, err)
		}
	}
}
