package app

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/faronov/hwlab/internal/apperr"
	"github.com/faronov/hwlab/internal/experiment"
	"github.com/faronov/hwlab/internal/testutil"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	canplugin "github.com/faronov/hwlab/plugins/can"
	"github.com/faronov/hwlab/plugins/ccdebugger"
	cmsisdapplugin "github.com/faronov/hwlab/plugins/cmsisdap"
	"github.com/faronov/hwlab/plugins/espusbjtag"
	ftdiplugin "github.com/faronov/hwlab/plugins/ftdi"
	"github.com/faronov/hwlab/plugins/jlink"
	modbusplugin "github.com/faronov/hwlab/plugins/modbus"
	picoscopeplugin "github.com/faronov/hwlab/plugins/picoscope"
	scpiplugin "github.com/faronov/hwlab/plugins/scpi"
	stlinkplugin "github.com/faronov/hwlab/plugins/stlink"
	telinkplugin "github.com/faronov/hwlab/plugins/telink"
	"github.com/faronov/hwlab/plugins/uart"
	usbcapplugin "github.com/faronov/hwlab/plugins/usbcap"
	xds110plugin "github.com/faronov/hwlab/plugins/xds110"
)

// A step is checked like the same call from the CLI or MCP: a bad address and
// an argument the method would ignore are refused before anything is opened,
// and the plugin gets the one spelling of an address.
func TestStepArgumentsAreChecked(t *testing.T) {
	l := newLab(t)
	l.s.info.Methods = append(l.s.info.Methods, &pluginv1.MethodSpec{Capability: pluginv1.CapFlashProgramming, Name: "erase", Danger: pluginv1.Danger_DANGER_CONFIRM,
		ArgsSchemaJson: `{"type":"object","required":["address"],"properties":{"address":{},"length":{"type":"number"}}}`})
	l.s.devs[1] = stubDevice("probe", pluginv1.CapDebugProbe, pluginv1.CapFlashProgramming)
	erase := func(args map[string]any) experiment.Step {
		return experiment.Step{Call: "FlashProgramming.erase", Args: args}
	}
	for name, args := range map[string]map[string]any{
		"leading zero":      {"address": "0100000"},
		"negative":          {"address": -4096.0},
		"overflow":          {"address": "0xffffffffffffff00", "length": 4096.0},
		"ignored base":      {"address": "0x0", "base": "0x8000"},
		"ignored file":      {"address": "0x0", "path": "x.bin"},
		"missing address":   {"length": 4096.0},
		"wrong type":        {"address": "0x0", "length": true},
		"reserved for core": {"address": "0x0", pluginv1.ArgCoreChecked: "x"},
	} {
		if _, err := l.StartCapture(context.Background(), l.experiment(info(0), erase(args))); err == nil {
			t.Errorf("%s: accepted", name)
		} else if c := code(err); c != apperr.InvalidArgument && c != apperr.BadAddress {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(l.s.opened) != 0 {
		t.Fatal("a refused experiment opened its devices")
	}
	args := map[string]any{"address": "32768", "length": 4096.0}
	if _, err := l.start(t, l.experiment(erase(args))).Finalize(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Finalize drops a step that had not started: run to the end instead.
	spec := l.experiment(erase(args))
	spec.Devices = spec.Devices[1:]
	if _, err := l.start(t, spec).Result(); err != nil {
		t.Fatal(err)
	}
	if got := l.s.calls[len(l.s.calls)-1].GetArgs().AsMap(); got["address"] != "0x8000" {
		t.Errorf("the plugin got %v", got)
	}
	if args["address"] != "32768" {
		t.Errorf("the experiment was changed: %v", args)
	}
}

// Every step of every example passes these checks, also those for hardware
// that the tests cannot run.
func TestExampleStepArguments(t *testing.T) {
	infos := map[string]*pluginv1.PluginInfo{}
	for _, p := range []interface{ Info() *pluginv1.PluginInfo }{
		canplugin.New(), ccdebugger.New(), cmsisdapplugin.New(), espusbjtag.New(), ftdiplugin.New(), jlink.New(), modbusplugin.New(), picoscopeplugin.New(),
		scpiplugin.New(), stlinkplugin.New(), telinkplugin.New(), uart.New(), usbcapplugin.New(), xds110plugin.New(),
	} {
		infos[p.Info().GetId()] = p.Info()
	}
	files, err := filepath.Glob(filepath.Join(testutil.ModuleRoot(t), "examples", "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, f := range files {
		e, err := experiment.Load(f)
		if err != nil {
			t.Error(err)
			continue
		}
		plugins := map[string]string{}
		for _, d := range e.Devices {
			plugins[d.Alias] = d.Plugin
		}
		for _, s := range e.Steps {
			var spec *pluginv1.MethodSpec
			for _, m := range infos[plugins[s.Device]].GetMethods() {
				if m.GetCapability() == s.Capability() && m.GetName() == s.Method() {
					spec = m
				}
			}
			if spec == nil && plugins[s.Device] == "ccdebugger" && runtime.GOOS != "linux" {
				continue // its native backend is not built here
			}
			if spec == nil {
				t.Errorf("%s: step %s: %s does not declare %s", filepath.Base(f), s.Name, plugins[s.Device], s.Call)
				continue
			}
			if err := (&App{}).prepareArgs(spec, &s.Args, false); err != nil {
				t.Errorf("%s: step %s: %v", filepath.Base(f), s.Name, err)
			}
			checked++
		}
	}
	if checked < 200 {
		t.Errorf("only %d steps checked", checked)
	}
}

// The plugin checks the image and the backup of the main operation when that
// runs: a pre call must not have erased the chip by then, and a post call runs
// also when the backup before it failed.
func TestPreAndPostCallsCannotChangeFlash(t *testing.T) {
	l := newLab(t)
	token := `{"type":"object","properties":{"confirm":{"type":"string"}}}`
	spec := func(c, m, schema string) *pluginv1.MethodSpec {
		return &pluginv1.MethodSpec{Capability: c, Name: m, Danger: pluginv1.Danger_DANGER_CONFIRM, ArgsSchemaJson: schema}
	}
	const flash, debug = pluginv1.CapFlashProgramming, pluginv1.CapDebugProbe
	l.s.info.Methods = append(l.s.info.Methods, spec(flash, "program", token), spec(flash, "backup", "{}"), spec(debug, "chip_erase", token), spec(debug, "enter_boot", token))
	l.s.devs[1] = stubDevice("probe", debug, flash)
	run := func(pre, post []TargetCall) error {
		_, err := l.Target(context.Background(), TargetRequest{Plugin: "stub", Device: "probe", Op: "flash-program", Pre: pre, Post: post, Confirm: true})
		return err
	}
	for _, c := range []TargetCall{{Capability: flash, Method: "program"}, {Capability: debug, Method: "chip_erase"}} {
		for where, err := range map[string]error{"pre": run([]TargetCall{c}, nil), "post": run(nil, []TargetCall{c})} {
			if code(err) != apperr.InvalidArgument {
				t.Errorf("%s %s: %v", where, c.Method, err)
			}
		}
	}
	if len(l.s.opened) != 0 {
		t.Fatal("a refused operation opened the device")
	}
	ok := []TargetCall{{Capability: debug, Method: "enter_boot"}, {Capability: flash, Method: "backup"}}
	if err := run(ok, ok); err != nil {
		t.Fatal(err)
	}
}
