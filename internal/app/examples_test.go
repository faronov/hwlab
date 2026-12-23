package app_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/faronov/hwlab/internal/experiment"
	"github.com/faronov/hwlab/internal/plugin"
	"github.com/faronov/hwlab/internal/testutil"
)

func TestExamplesParse(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(testutil.ModuleRoot(t), "examples", "*.yaml"))
	if err != nil || len(files) < 30 {
		t.Fatalf("examples: %d %v", len(files), err)
	}
	for _, f := range files {
		if _, err := experiment.Load(f); err != nil {
			t.Error(err)
		}
	}
}

// The examples that need no hardware run to completion: a step that fails has
// to be declared as an expected failure.
func TestSyntheticExamplesComplete(t *testing.T) {
	for _, c := range []struct{ name, plugin, env, value string }{
		{"modbus-fake", "modbus", "HWLAB_MODBUS_FAKE", "1"},
		{"telink-sim", "telink", "HWLAB_TELINK_SIM", "1"},
		{"cmsisdap-sim", "cmsisdap", "HWLAB_CMSISDAP_SIM", "1"},
		{"espusbjtag-sim", "espusbjtag", "HWLAB_ESPJTAG_SIM", "1"},
		{"ftdi-jtag-sim", "ftdi", "HWLAB_FTDI_SIM", "1"},
		{"picoscope-fake", "picoscope", "HWLAB_PICOSCOPE_FAKE", "1"},
		{"scpi-fake", "scpi", "HWLAB_SCPI_FAKE", "rigol"},
		{"usbcap-synth", "usbcap", "HWLAB_USBCAP_SYNTH", "1"},
		{"can-virtual", "can", "HWLAB_CAN_VIRTUAL", "1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(c.env, c.value)
			a := newApp(t)
			a.Plugins = plugin.NewManager(plugin.Options{Paths: []string{testutil.BuildPlugin(t, c.plugin)}, CoreVersion: "test", Logger: a.Log})
			e, err := experiment.Load(filepath.Join(testutil.ModuleRoot(t), "examples", c.name+".yaml"))
			if err != nil {
				t.Fatal(err)
			}
			res, err := a.RunExperiment(context.Background(), e, true)
			if err != nil || res.Status != "complete" {
				t.Fatalf("%v: %+v", err, res)
			}
			for _, s := range res.Steps {
				if s.Status == "failed" || s.Status == "skipped" {
					t.Errorf("%+v", s)
				}
			}
		})
	}
}
