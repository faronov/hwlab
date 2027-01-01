package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/faronov/hwlab/internal/testutil"
)

// The synthetic board through the whole chain: the supply needs --yes, and the
// session goes through the same analysis as any other power capture.
func TestLPM01ACaptureAndAnalysis(t *testing.T) {
	plugins, home := testutil.BuildPlugin(t, "lpm01a"), t.TempDir()
	t.Setenv("HWLAB_LPM01A_SIM", "1")
	run := func(args ...string) (int, string) {
		var out bytes.Buffer
		code := Execute(append([]string{"--home", home, "--plugin-path", plugins}, args...), &out, &out)
		return code, out.String()
	}
	capture := []string{"lab", "capture", "--device", "pwr=lpm01a/SIM", "--set", "pwr.supply_mv=3000", "--duration", "300ms"}
	if code, out := run(capture...); code == 0 || !strings.Contains(out, "3000 mV") {
		t.Errorf("without --yes: exit=%d %s", code, out)
	}
	if code, out := run(append(capture, "--yes")...); code != 0 {
		t.Fatalf("exit=%d %s", code, out)
	}
	code, out := run("--json", "analyze", "latest", "--nominal-voltage", "3")
	var got any
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil {
		t.Fatalf("exit=%d %v %s", code, err, out)
	}
	for _, want := range []string{`"samples": 3000`, `"energy_uj"`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s in %s", want, out)
		}
	}
}
