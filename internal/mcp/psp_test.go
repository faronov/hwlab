package mcp_test

import (
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPSPDeviceInvokeAndRegistry(t *testing.T) {
	cs := startServer(t, serverOpts{Plugins: []string{"psp"}, Env: []string{"HWLAB_PSP_FAKE=1"}})

	res, out := callTool(t, cs, "capability_registry", nil)
	if res.IsError {
		t.Fatalf("capability_registry: %v", out)
	}
	reg, _ := out["registry"].(map[string]any)
	var psp map[string]any
	for _, p := range reg["plugins"].([]any) {
		m, _ := p.(map[string]any)
		if m["id"] == "psp" {
			psp = m
		}
	}
	if psp == nil {
		t.Fatalf("psp missing from registry: %v", reg["plugins"])
	}
	caps, _ := psp["capabilities"].([]any)
	if len(caps) != 1 || caps[0] != "PowerSource" {
		t.Errorf("psp capabilities = %v", caps)
	}
	methods := map[string]map[string]any{}
	for _, mv := range psp["methods"].([]any) {
		m := mv.(map[string]any)
		methods[m["name"].(string)] = m
	}
	for _, name := range []string{"status", "set_voltage", "set_voltage_limit", "set_current_limit", "set_power_limit", "set_output"} {
		if methods[name] == nil {
			t.Errorf("psp method %s missing from registry", name)
			continue
		}
		if methods[name]["args_schema"] == nil {
			t.Errorf("psp method %s has no args_schema", name)
		}
	}
	if methods["status"]["danger"] != "safe" || methods["set_voltage"]["danger"] != "confirm" {
		t.Errorf("psp danger metadata: status=%v set_voltage=%v", methods["status"]["danger"], methods["set_voltage"]["danger"])
	}

	invoke := func(confirm bool, method string, args map[string]any) (*sdk.CallToolResult, map[string]any) {
		in := map[string]any{
			"plugin": "psp", "device": "fake-psp", "capability": "PowerSource", "method": method,
		}
		if args != nil {
			in["args"] = args
		}
		if confirm {
			in["confirm"] = true
		}
		return callTool(t, cs, "device_invoke", in)
	}

	// status is SAFE and works without confirm.
	res, out = invoke(false, "status", nil)
	result, _ := out["result"].(map[string]any)
	if res.IsError || result == nil || result["raw"] == nil {
		t.Errorf("status: %v result=%#v", res.Content, out)
	}

	methodsToTest := []struct {
		method string
		args   map[string]any
		key    string
		want   any
	}{
		{"set_voltage", map[string]any{"mv": 3300}, "mv", 3300.0},
		{"set_voltage_limit", map[string]any{"v": 5}, "v", 5.0},
		{"set_current_limit", map[string]any{"ma": 100}, "ma", 100.0},
		{"set_power_limit", map[string]any{"w": 1}, "w", 1.0},
		{"set_output", map[string]any{"on": true}, "on", true},
	}
	for _, tc := range methodsToTest {
		res, out = invoke(false, tc.method, tc.args)
		if !res.IsError {
			t.Errorf("%s without confirm succeeded: %#v", tc.method, out)
		} else if got := errCode(t, res, out); got != "CONFIRMATION_REQUIRED" {
			t.Errorf("%s without confirm: code=%s, want CONFIRMATION_REQUIRED", tc.method, got)
		}
		res, out = invoke(true, tc.method, tc.args)
		if res.IsError {
			t.Errorf("%s confirmed: %v", tc.method, out)
			continue
		}
		resm, _ := out["result"].(map[string]any)
		if resm[tc.key] != tc.want || resm["status"] == nil || resm["requested"] == nil || resm["effective"] == nil {
			t.Errorf("%s result = %#v", tc.method, resm)
		}
	}

	// Invalid value and unknown extra argument are rejected by the plugin.
	for name, tc := range map[string]struct {
		method string
		args   map[string]any
	}{
		"off grid":  {"set_voltage", map[string]any{"mv": 3305}},
		"extra arg": {"set_voltage", map[string]any{"mv": 3300, "extra": 1}},
	} {
		res, out = invoke(true, tc.method, tc.args)
		if !res.IsError {
			t.Errorf("%s: expected error, got %#v", name, out)
			continue
		}
		if code := errCode(t, res, out); code != "INVALID_ARGUMENT" {
			t.Errorf("%s: code=%s, want INVALID_ARGUMENT", name, code)
		}
	}
}
