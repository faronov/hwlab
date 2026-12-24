package cli

import (
	"testing"
	"time"
)

// The requested voltage reaches the plugin whatever the spelling of the mode,
// and no voltage is made up.
func TestPPK2SpecPassesTheVoltageOn(t *testing.T) {
	mv := 1800
	for _, mode := range []string{"source", "SOURCE", "src"} {
		if cfg := ppk2Spec("", mode, &mv, time.Second, false).Devices[0].Config; cfg["voltage_mv"] != 1800.0 || cfg["mode"] != mode {
			t.Errorf("%s: %v", mode, cfg)
		}
		if cfg := ppk2Spec("", mode, nil, time.Second, false).Devices[0].Config; cfg["voltage_mv"] != nil {
			t.Errorf("%s: assumed a voltage: %v", mode, cfg)
		}
	}
}
