package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/faronov/hwlab/internal/testutil"
)

// A failed step gives a failing exit code and a finalised session, and so does a
// device that may have been left on.
func TestRunExitCode(t *testing.T) {
	plugins, home := testutil.BuildFakePlugin(t), t.TempDir()
	run := func(volts, config string) (int, string) {
		f := filepath.Join(t.TempDir(), "e.yaml")
		doc := "name: exit\nduration: 1s\ndevices:\n  ctl: {plugin: fake, device: ctl0" + config + "}\n" +
			"steps:\n  - {name: supply, at: 10ms, device: ctl, call: PowerSource.set_voltage, args: {volts: " + volts + "}}\n  - {name: next, at: 20ms, device: ctl, call: DebugProbe.echo}\n"
		if err := os.WriteFile(f, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		var out, errs bytes.Buffer
		code := Execute([]string{"--home", home, "--plugin-path", plugins, "run", "--yes", f}, &out, &errs)
		return code, out.String() + errs.String()
	}
	t.Setenv("HWLAB_HOME", home) // --home sets it: restore it afterwards
	if code, out := run("3", ""); code != 0 {
		t.Errorf("exit %d: %s", code, out)
	}
	if code, out := run("9", ""); code == 0 || !strings.Contains(out, "supply: failed") || !strings.Contains(out, "next: skipped") {
		t.Errorf("exit %d: %s", code, out)
	}
	if code, out := run("3", ", close_error: the output MAY STILL BE ON"); code == 0 || !strings.Contains(out, "MAY STILL BE ON") {
		t.Errorf("exit %d: %s", code, out)
	}
}
