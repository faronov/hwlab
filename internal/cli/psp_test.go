package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/faronov/hwlab/internal/testutil"
)

func TestPSPInvokeConfirmationAndMethods(t *testing.T) {
	plugins, home := testutil.BuildPlugin(t, "psp"), t.TempDir()
	t.Setenv("HWLAB_HOME", home)
	t.Setenv("HWLAB_PSP_FAKE", "1")
	run := func(args ...string) (int, string, string) {
		var out, errs bytes.Buffer
		full := append([]string{"--home", home, "--plugin-path", plugins}, args...)
		code := Execute(full, &out, &errs)
		return code, out.String(), errs.String()
	}

	if code, out, errs := run("devices"); code != 0 || !strings.Contains(out, "psp/fake-psp") || !strings.Contains(out, "PowerSource") {
		t.Fatalf("devices exit=%d out=%q err=%q", code, out, errs)
	}
	if code, out, errs := run("invoke", "psp/fake-psp", "PowerSource.status"); code != 0 {
		t.Fatalf("status exit=%d out=%q err=%q", code, out, errs)
	} else {
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("status JSON %q: %v", out, err)
		}
		if got["raw"] == nil || got["raw_flags"] == nil {
			t.Errorf("status result = %#v", got)
		}
	}

	methods := []struct {
		method, arg, key string
		want             any
	}{
		{"PowerSource.set_voltage", "mv=3300", "mv", 3300.0},
		{"PowerSource.set_voltage_limit", "v=5", "v", 5.0},
		{"PowerSource.set_current_limit", "ma=100", "ma", 100.0},
		{"PowerSource.set_power_limit", "w=1", "w", 1.0},
		{"PowerSource.set_output", "on=true", "on", true},
	}
	for _, m := range methods {
		code, out, errs := run("invoke", "psp/fake-psp", m.method, "--arg", m.arg)
		if code == 0 || !strings.Contains(out+errs, "confirmation") {
			t.Errorf("%s without --yes: exit=%d out=%q err=%q", m.method, code, out, errs)
		}
		code, out, errs = run("invoke", "psp/fake-psp", m.method, "--arg", m.arg, "--yes")
		if code != 0 {
			t.Errorf("%s --yes: exit=%d out=%q err=%q", m.method, code, out, errs)
			continue
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Errorf("%s JSON %q: %v", m.method, out, err)
			continue
		}
		if got[m.key] != m.want {
			t.Errorf("%s result = %#v, want %s=%v", m.method, got, m.key, m.want)
		}
		if got["requested"] == nil || got["effective"] == nil || got["status"] == nil {
			t.Errorf("%s result lacks requested/effective/status: %#v", m.method, got)
		}
	}

	if code, out, errs := run("invoke", "psp/fake-psp", "PowerSource.set_voltage", "--arg", "mv=3305", "--yes"); code == 0 || !strings.Contains(out+errs, "multiple of 10") {
		t.Errorf("off-grid voltage: exit=%d out=%q err=%q", code, out, errs)
	}
	if code, out, errs := run("invoke", "psp/fake-psp", "PowerSource.set_voltage", "--arg", "mv=3300", "--arg", "extra=1", "--yes"); code == 0 || !strings.Contains(out+errs, "args do not match the method schema") {
		t.Errorf("extra arg: exit=%d out=%q err=%q", code, out, errs)
	}
}
