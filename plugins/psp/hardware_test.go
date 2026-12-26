//go:build hardware

package psp

import (
	"context"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/plugins/psp/protocol"
)

// Run with:
//
//	HWLAB_PSP_HOSTS=psu=/dev/ttyUSB0 \
//	  go test -tags=hardware ./plugins/psp -run Hardware -v
//
// Needs a GW Instek PSP-2010 (or PSP-405/603) on a GTL-232A-type cable or a
// compatible RS-232 adapter with DTR wired to pin 4.
//
// Environment:
//
//	HWLAB_PSP_HOSTS        required; e.g. psu=/dev/ttyUSB0
//	HWLAB_PSP_DEVICE       device id when several are configured (default the only one)
//	HWLAB_PSP_MODEL        psp-2010 (default), psp-405 or psp-603
//	HWLAB_PSP_BAUD         override the 2400 default (e.g. 9600)
//	HWLAB_PSP_TEST_OUTPUT=1  allow TestHardwarePSPSafeCycle to change setpoints
//	                         and switch the output on/off
//	HWLAB_PSP_VOLTAGE_MV   safe-cycle voltage (default 5000, 5 V)
//	HWLAB_PSP_CURRENT_MA   safe-cycle current limit (default 100, 0.10 A)
//	HWLAB_PSP_POWER_W      safe-cycle power limit (default 1 W)
//	HWLAB_PSP_VOLTAGE_LIMIT_V  safe-cycle voltage limit (default 5 V)

func hwEnvInt(t *testing.T, key string, def int) int {
	t.Helper()
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		t.Fatalf("%s=%q: want a non-negative integer", key, v)
	}
	return n
}

func hwHostEntries(t *testing.T) []Entry {
	t.Helper()
	entries, err := parseHosts(os.Getenv(HostsEnv))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Skip("no PSP configured: set HWLAB_PSP_HOSTS=psu=/dev/ttyUSB0")
	}
	return entries
}

func hwDevice(t *testing.T) (*Plugin, string, map[string]any) {
	t.Helper()
	p := New()
	devs, err := p.ListDevices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) == 0 {
		t.Skip("no PSP configured: set HWLAB_PSP_HOSTS=psu=/dev/ttyUSB0")
	}
	var ids []string
	want := os.Getenv("HWLAB_PSP_DEVICE")
	id := ""
	for _, d := range devs {
		ids = append(ids, d.GetId())
		if want == "" && len(devs) == 1 {
			id = d.GetId()
		} else if want != "" && d.GetId() == want {
			id = d.GetId()
		}
	}
	if id == "" {
		t.Fatalf("%d PSP devices configured (%s); set HWLAB_PSP_DEVICE to one of them", len(devs), strings.Join(ids, ", "))
	}
	cfg := map[string]any{"off_on_close": true, "timeout_ms": 2000.0}
	if m := os.Getenv("HWLAB_PSP_MODEL"); m != "" {
		cfg["model"] = m
	}
	if b := os.Getenv("HWLAB_PSP_BAUD"); b != "" {
		n, err := strconv.Atoi(b)
		if err != nil || n < 1 {
			t.Fatalf("HWLAB_PSP_BAUD=%q: want a positive integer", b)
		}
		cfg["baud"] = n
	}
	return p, id, cfg
}

func hwStatus(t *testing.T, p *Plugin, id string) map[string]any {
	t.Helper()
	res, err := invoke(t, p, id, "status", nil)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	return res
}

func hwFloat(t *testing.T, m map[string]any, key string) float64 {
	t.Helper()
	v, ok := m[key].(float64)
	if !ok {
		t.Fatalf("%s = %#v, want number in %#v", key, m[key], m)
	}
	return v
}

// TestHardwarePSPStatusOnly probes and reads status. It sends only L queries
// (apart from the remote-mode lock that any serial command causes) and never
// changes the output or setpoints.
func TestHardwarePSPStatusOnly(t *testing.T) {
	ctx := context.Background()
	p, id, cfg := hwDevice(t)
	cfg["off_on_close"] = false
	if err := p.OpenDevice(ctx, id, cfg); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := p.CloseDevice(ctx, id); err != nil {
			t.Errorf("close: %v", err)
		}
	}()
	st := hwStatus(t, p, id)
	t.Logf("status: %#v", st)
	raw, _ := st["raw"].(string)
	flags, _ := st["raw_flags"].(string)
	if raw == "" || flags == "" || !strings.HasPrefix(raw, "V") {
		t.Errorf("missing raw status fields: raw=%q raw_flags=%q", raw, flags)
	}
	if len(flags) != 6 {
		t.Errorf("raw_flags = %q, want 6 bits", flags)
	}
	for _, key := range []string{"voltage_v", "current_a", "power_w", "voltage_limit_v", "current_limit_a", "power_limit_w"} {
		if v := hwFloat(t, st, key); v < 0 {
			t.Errorf("%s = %v", key, v)
		}
	}
	t.Logf("raw response: %s (accepted by the parser with CR LF or CR CR LF terminator)", raw)
}

// TestHardwarePSPSafeCycle exercises setpoints, output on/off and off_on_close
// with low safe values. It requires explicit opt-in via
// HWLAB_PSP_TEST_OUTPUT=1. It also logs the effective coupled limits and the
// raw status flags before/after KOE and KOD to settle the manual's relay-bit
// contradiction.
func TestHardwarePSPSafeCycle(t *testing.T) {
	if os.Getenv("HWLAB_PSP_TEST_OUTPUT") != "1" {
		t.Skip("set HWLAB_PSP_TEST_OUTPUT=1 to change setpoints and switch the output")
	}
	ctx := context.Background()
	p, id, cfg := hwDevice(t)
	if err := p.OpenDevice(ctx, id, cfg); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := p.CloseDevice(ctx, id); err != nil {
			t.Errorf("close: %v", err)
		}
	}()

	initial := hwStatus(t, p, id)
	t.Logf("initial status: %#v", initial)
	if on, _ := initial["output_on"].(bool); on {
		t.Log("output initially on; switching off before configuring the safe cycle")
	}
	// Ensure a known off state first (KOD is idempotent).
	mustInvoke(t, p, id, "set_output", map[string]any{"on": false})

	mv := hwEnvInt(t, "HWLAB_PSP_VOLTAGE_MV", 5000)
	ma := hwEnvInt(t, "HWLAB_PSP_CURRENT_MA", 100)
	w := hwEnvInt(t, "HWLAB_PSP_POWER_W", 1)
	vLimit := hwEnvInt(t, "HWLAB_PSP_VOLTAGE_LIMIT_V", 5)

	t.Logf("setting safe values: %d mV, %d mA, %d W, voltage limit %d V", mv, ma, w, vLimit)
	mustInvoke(t, p, id, "set_voltage", map[string]any{"mv": float64(mv)})
	mustInvoke(t, p, id, "set_voltage_limit", map[string]any{"v": float64(vLimit)})
	mustInvoke(t, p, id, "set_power_limit", map[string]any{"w": float64(w)})
	resI := mustInvoke(t, p, id, "set_current_limit", map[string]any{"ma": float64(ma)})
	st := resI["status"].(map[string]any)
	t.Logf("status after setpoints (coupling observed): %#v", st)
	if got := hwFloat(t, st, "voltage_limit_v"); int(got) != vLimit {
		t.Errorf("voltage_limit_v = %v, want %d", got, vLimit)
	}
	if got := hwFloat(t, st, "current_limit_a"); math.Abs(got-float64(ma)/1000) > 0.0011 {
		t.Errorf("current_limit_a = %v, want %.3f after setting SI last", got, float64(ma)/1000)
	}

	before := hwStatus(t, p, id)
	t.Logf("before KOE: raw=%v raw_flags=%v voltage_v=%v", before["raw"], before["raw_flags"], before["voltage_v"])
	on := mustInvoke(t, p, id, "set_output", map[string]any{"on": true})
	onst := on["status"].(map[string]any)
	t.Logf("after KOE: %#v", onst)
	if onst["output_on"] != true {
		t.Errorf("output_on flag is not true after KOE (raw L=%v); hardware-verified L/F f1 convention is 0=off, 1=on",
			onst["raw"])
	}
	off := mustInvoke(t, p, id, "set_output", map[string]any{"on": false})
	offst := off["status"].(map[string]any)
	t.Logf("after KOD: %#v", offst)
	if offst["output_on"] != false {
		t.Errorf("output_on flag is not false after KOD (raw L=%v)", offst["raw"])
	}

	// off_on_close must switch the output off when the device closes.
	mustInvoke(t, p, id, "set_output", map[string]any{"on": true})
	if err := p.CloseDevice(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := p.OpenDevice(ctx, id, cfg); err != nil {
		t.Fatal(err)
	}
	after := hwStatus(t, p, id)
	t.Logf("after off_on_close close/reopen: %#v", after)
	if after["output_on"] != false {
		t.Errorf("off_on_close did not leave the output off: %#v", after)
	}
}

// hwRawDevice opens the configured port directly (not through the plugin) so
// deferred protocol commands and queries can be exercised without exposing
// them as PowerSource methods. It closes with off_on_close set.
func hwRawDevice(t *testing.T) (*device, protocol.Profile) {
	t.Helper()
	entries := hwHostEntries(t)
	want := os.Getenv("HWLAB_PSP_DEVICE")
	var e Entry
	found := false
	for _, c := range entries {
		if want == "" && len(entries) == 1 || want != "" && c.ID == want {
			e, found = c, true
		}
	}
	if !found {
		t.Fatalf("%d PSP devices configured; set HWLAB_PSP_DEVICE to select one", len(entries))
	}
	cfg := map[string]any{"off_on_close": true, "timeout_ms": 2000.0}
	if m := os.Getenv("HWLAB_PSP_MODEL"); m != "" {
		cfg["model"] = m
	}
	if b := os.Getenv("HWLAB_PSP_BAUD"); b != "" {
		n, err := strconv.Atoi(b)
		if err != nil || n < 1 {
			t.Fatalf("HWLAB_PSP_BAUD=%q: want a positive integer", b)
		}
		cfg["baud"] = n
	}
	opts, err := parseOptions(defaultOptions(e), cfg)
	if err != nil {
		t.Fatal(err)
	}
	d, err := openDevice(defaultOpen, e, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	return d, opts.profile
}

func hwSend(t *testing.T, d *device, cmd string, settle time.Duration) {
	t.Helper()
	d.mu.Lock()
	err := d.writeLocked(cmd)
	d.mu.Unlock()
	if err != nil {
		t.Fatalf("write %q: %v", cmd, err)
	}
	time.Sleep(settle)
}

func hwLine(t *testing.T, d *device, cmd string) string {
	t.Helper()
	d.mu.Lock()
	line, err := d.queryLocked(cmd)
	d.mu.Unlock()
	if err != nil {
		t.Fatalf("query %q: %v", cmd, err)
	}
	return line
}

func hwStatusRaw(t *testing.T, d *device) protocol.Status {
	t.Helper()
	st, err := protocol.ParseStatus(hwLine(t, d, protocol.CmdStatus()))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func hwExpectFloat(t *testing.T, label string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %v, want %v +/- %v", label, got, want, tol)
	}
}

// TestHardwarePSPDeferredCommands verifies the commands not exposed as
// PowerSource methods yet: SUM/SIM/SPM, offsets, step mode, increments and KO.
// It changes setpoints and briefly toggles the output, so it requires
// HWLAB_PSP_TEST_OUTPUT=1 and restores 5 V / 5 V limit / 100 mA / 1 W, off.
func TestHardwarePSPDeferredCommands(t *testing.T) {
	if os.Getenv("HWLAB_PSP_TEST_OUTPUT") != "1" {
		t.Skip("set HWLAB_PSP_TEST_OUTPUT=1 to exercise setpoints and output toggle")
	}
	d, prof := hwRawDevice(t)
	hwSend(t, d, protocol.OutputOff(), outputOffSettle)

	// ---- step mode KF / KN (flags update after a short settle) ----
	beforeFine := hwStatusRaw(t, d).FineStep
	hwSend(t, d, protocol.StepCoarse(), 700*time.Millisecond)
	if st := hwStatusRaw(t, d); st.FineStep {
		t.Errorf("KN: fine_step still true")
	}
	fFlags, err := protocol.ParseFlags(hwLine(t, d, protocol.QueryFlags()))
	if err != nil || fFlags.FineStep {
		t.Errorf("KN: F fine step = %v, %v", fFlags.FineStep, err)
	}
	hwSend(t, d, protocol.StepFine(), 700*time.Millisecond)
	if st := hwStatusRaw(t, d); !st.FineStep {
		t.Errorf("KF: fine_step still false")
	}
	fFlags, err = protocol.ParseFlags(hwLine(t, d, protocol.QueryFlags()))
	if err != nil || !fFlags.FineStep {
		t.Errorf("KF: F fine step = %v, %v", fFlags.FineStep, err)
	}
	hwSend(t, d, protocol.StepCoarse(), 700*time.Millisecond)
	if beforeFine {
		hwSend(t, d, protocol.StepFine(), 700*time.Millisecond)
	}
	t.Logf("step mode KF/KN verified (before fine=%v)", beforeFine)

	// ---- max commands SUM / SIM / SPM ----
	hwSend(t, d, protocol.SetVoltageLimitMax(), 300*time.Millisecond)
	st := hwStatusRaw(t, d)
	t.Logf("after SUM: %+v", st)
	if st.VoltageLimitV != prof.MaxVoltageLimitV {
		t.Errorf("SUM: voltage_limit_v = %d, want %d", st.VoltageLimitV, prof.MaxVoltageLimitV)
	}
	hwSend(t, d, protocol.SetCurrentLimitMax(), 300*time.Millisecond)
	st = hwStatusRaw(t, d)
	t.Logf("after SIM: %+v", st)
	hwExpectFloat(t, "SIM current_limit_a", st.CurrentLimitA, float64(prof.MaxCurrentMA)/1000, 0.02)
	hwSend(t, d, protocol.SetPowerLimitMax(), 300*time.Millisecond)
	st = hwStatusRaw(t, d)
	t.Logf("after SPM: %+v", st)
	if math.Abs(float64(st.PowerLimitW-prof.MaxPowerW)) > 2 {
		t.Errorf("SPM: power_limit_w = %d, want ~%d", st.PowerLimitW, prof.MaxPowerW)
	}

	restoreSafe := func() {
		hwSend(t, d, protocol.SetVoltageLimit(5), 200*time.Millisecond)
		hwSend(t, d, protocol.SetPowerLimit(1), 200*time.Millisecond)
		hwSend(t, d, protocol.SetCurrentLimit(100), 200*time.Millisecond)
		hwSend(t, d, protocol.SetVoltage(5000), 200*time.Millisecond)
	}
	restoreSafe()
	st = hwStatusRaw(t, d)
	t.Logf("restored safe after max commands: %+v", st)
	if st.VoltageLimitV != 5 || st.PowerLimitW != 1 {
		t.Errorf("restore safe: U=%d P=%d", st.VoltageLimitV, st.PowerLimitW)
	}
	hwExpectFloat(t, "restore safe current_limit_a", st.CurrentLimitA, 0.1, 0.001)

	// ---- percentage offsets SB+/SB-, SD+/SD- and B/D/Q queries ----
	b0, err := protocol.ParseOffsetPlus(hwLine(t, d, protocol.QueryOffsetPlus()))
	if err != nil {
		t.Fatal(err)
	}
	d0, err := protocol.ParseOffsetMinus(hwLine(t, d, protocol.QueryOffsetMinus()))
	if err != nil {
		t.Fatal(err)
	}
	q0, q1, err := protocol.ParseOffsetStatus(hwLine(t, d, protocol.QueryOffsetStatus()))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("offsets initial: +%%=%d -%%=%d Q(-%%=%v,+%%=%v)", b0, d0, q0, q1)
	queryB := func() int {
		v, err := protocol.ParseOffsetPlus(hwLine(t, d, protocol.QueryOffsetPlus()))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	queryD := func() int {
		v, err := protocol.ParseOffsetMinus(hwLine(t, d, protocol.QueryOffsetMinus()))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if b0 < 150 {
		hwSend(t, d, protocol.OffsetPlusUp(), 200*time.Millisecond)
		if got := queryB(); got != b0+1 {
			t.Errorf("SB+: B = %d, want %d", got, b0+1)
		}
		hwSend(t, d, protocol.OffsetPlusDown(), 200*time.Millisecond)
		if got := queryB(); got != b0 {
			t.Errorf("SB-: B = %d, want %d", got, b0)
		}
	} else {
		hwSend(t, d, protocol.OffsetPlusDown(), 200*time.Millisecond)
		if got := queryB(); got != b0-1 {
			t.Errorf("SB-: B = %d, want %d", got, b0-1)
		}
		hwSend(t, d, protocol.OffsetPlusUp(), 200*time.Millisecond)
		if got := queryB(); got != b0 {
			t.Errorf("SB+: B = %d, want %d", got, b0)
		}
	}
	if d0 < 100 {
		hwSend(t, d, protocol.OffsetMinusUp(), 200*time.Millisecond)
		if got := queryD(); got != d0+1 {
			t.Errorf("SD+: D = %d, want %d", got, d0+1)
		}
		hwSend(t, d, protocol.OffsetMinusDown(), 200*time.Millisecond)
		if got := queryD(); got != d0 {
			t.Errorf("SD-: D = %d, want %d", got, d0)
		}
	} else {
		hwSend(t, d, protocol.OffsetMinusDown(), 200*time.Millisecond)
		if got := queryD(); got != d0-1 {
			t.Errorf("SD-: D = %d, want %d", got, d0-1)
		}
		hwSend(t, d, protocol.OffsetMinusUp(), 200*time.Millisecond)
		if got := queryD(); got != d0 {
			t.Errorf("SD+: D = %d, want %d", got, d0)
		}
	}
	if _, _, err := protocol.ParseOffsetStatus(hwLine(t, d, protocol.QueryOffsetStatus())); err != nil {
		t.Errorf("Q after offset steps: %v", err)
	}
	t.Logf("offsets verified and restored (B=%d D=%d)", queryB(), queryD())

	// ---- increment commands (coarse, then fine) ----
	hwSend(t, d, protocol.StepCoarse(), 700*time.Millisecond)
	hwSend(t, d, protocol.SetVoltageLimit(10), 200*time.Millisecond)
	hwSend(t, d, protocol.SetVoltage(5000), 200*time.Millisecond)
	hwSend(t, d, protocol.SetCurrentLimit(1000), 200*time.Millisecond)
	st = hwStatusRaw(t, d)
	t.Logf("increment baseline: %+v", st)
	if st.VoltageLimitV != 10 {
		t.Errorf("baseline U = %d, want 10", st.VoltageLimitV)
	}
	hwExpectFloat(t, "baseline I", st.CurrentLimitA, 1.0, 0.001)

	hwSend(t, d, protocol.VoltageUp(), 200*time.Millisecond)
	v, err := protocol.ParseVoltage(hwLine(t, d, protocol.QueryVoltage()))
	if err != nil || math.Abs(v-6.0) > 0.001 {
		t.Errorf("SV+ V = %v, %v (want 6.00)", v, err)
	}
	hwSend(t, d, protocol.VoltageDown(), 200*time.Millisecond)
	v, err = protocol.ParseVoltage(hwLine(t, d, protocol.QueryVoltage()))
	if err != nil || math.Abs(v-5.0) > 0.001 {
		t.Errorf("SV- V = %v, %v (want 5.00)", v, err)
	}

	hwSend(t, d, protocol.VoltageLimitUp(), 200*time.Millisecond)
	u, err := protocol.ParseVoltageLimit(hwLine(t, d, protocol.QueryVoltageLimit()))
	if err != nil || u != 11 {
		t.Errorf("SU+ U = %d, %v (want 11)", u, err)
	}
	hwSend(t, d, protocol.VoltageLimitDown(), 200*time.Millisecond)
	u, err = protocol.ParseVoltageLimit(hwLine(t, d, protocol.QueryVoltageLimit()))
	if err != nil || u != 10 {
		t.Errorf("SU- U = %d, %v (want 10)", u, err)
	}

	hwSend(t, d, protocol.CurrentLimitUp(), 200*time.Millisecond)
	i, err := protocol.ParseCurrentLimit(hwLine(t, d, protocol.QueryCurrentLimit()))
	if err != nil || math.Abs(i-1.10) > 0.0011 {
		t.Errorf("SI+ I = %v, %v (want 1.10)", i, err)
	}
	st = hwStatusRaw(t, d)
	if st.PowerLimitW != 11 {
		t.Errorf("after SI+ power_limit_w = %d, want 11", st.PowerLimitW)
	}
	hwSend(t, d, protocol.CurrentLimitDown(), 200*time.Millisecond)
	i, err = protocol.ParseCurrentLimit(hwLine(t, d, protocol.QueryCurrentLimit()))
	if err != nil || math.Abs(i-1.0) > 0.0011 {
		t.Errorf("SI- I = %v, %v (want 1.00)", i, err)
	}

	hwSend(t, d, protocol.PowerLimitUp(), 200*time.Millisecond)
	st = hwStatusRaw(t, d)
	if st.PowerLimitW != 11 {
		t.Errorf("SP+ P = %d, want 11", st.PowerLimitW)
	}
	hwExpectFloat(t, "SP+ coupled I", st.CurrentLimitA, 1.10, 0.011)
	hwSend(t, d, protocol.PowerLimitDown(), 200*time.Millisecond)
	st = hwStatusRaw(t, d)
	if st.PowerLimitW != 10 {
		t.Errorf("SP- P = %d, want 10", st.PowerLimitW)
	}
	hwExpectFloat(t, "SP- coupled I", st.CurrentLimitA, 1.0, 0.011)

	// Fine mode: observed increments are 10 mV / 10 mA (the manual text says
	// 1 mV / 1 mA but its own examples and the unit show 10 mV / 10 mA).
	hwSend(t, d, protocol.StepFine(), 700*time.Millisecond)
	hwSend(t, d, protocol.VoltageUp(), 200*time.Millisecond)
	v, err = protocol.ParseVoltage(hwLine(t, d, protocol.QueryVoltage()))
	if err != nil || math.Abs(v-5.01) > 0.0011 {
		t.Errorf("fine SV+ V = %v, %v (want 5.01)", v, err)
	}
	hwSend(t, d, protocol.VoltageDown(), 200*time.Millisecond)
	v, err = protocol.ParseVoltage(hwLine(t, d, protocol.QueryVoltage()))
	if err != nil || math.Abs(v-5.0) > 0.0011 {
		t.Errorf("fine SV- V = %v, %v (want 5.00)", v, err)
	}
	hwSend(t, d, protocol.CurrentLimitUp(), 200*time.Millisecond)
	i, err = protocol.ParseCurrentLimit(hwLine(t, d, protocol.QueryCurrentLimit()))
	if err != nil || math.Abs(i-1.01) > 0.0011 {
		t.Errorf("fine SI+ I = %v, %v (want 1.01)", i, err)
	}
	hwSend(t, d, protocol.CurrentLimitDown(), 200*time.Millisecond)
	i, err = protocol.ParseCurrentLimit(hwLine(t, d, protocol.QueryCurrentLimit()))
	if err != nil || math.Abs(i-1.0) > 0.0011 {
		t.Errorf("fine SI- I = %v, %v (want 1.00)", i, err)
	}
	hwSend(t, d, protocol.StepCoarse(), 700*time.Millisecond)
	t.Log("increment commands SV+/-, SU+/-, SI+/-, SP+/- verified (coarse and fine)")

	// ---- KO toggle, safe settings, off again ----
	restoreSafe()
	if st := hwStatusRaw(t, d); st.OutputOn {
		t.Fatalf("KO precondition: output already on")
	}
	// Leave ~0.8 s after each KO before the next command: a second KO sent
	// ~0.5 s after the first was observed to be ignored.
	hwSend(t, d, protocol.OutputToggle(), 800*time.Millisecond)
	if st := hwStatusRaw(t, d); !st.OutputOn {
		t.Errorf("KO: output_on = false, want true")
	}
	hwSend(t, d, protocol.OutputToggle(), 800*time.Millisecond)
	if st := hwStatusRaw(t, d); st.OutputOn {
		t.Errorf("KO: output_on = true after second toggle, want false")
	}
	t.Log("KO toggle verified; restored safe settings and output off")
}

// TestHardwarePSPEEP sends EEP after configuring safe settings with the output
// off. It changes the unit's saved startup settings, so it is opt-in. NVRAM
// recall needs a power cycle of the supply and is not verified here.
func TestHardwarePSPEEP(t *testing.T) {
	if os.Getenv("HWLAB_PSP_TEST_EEP") != "1" {
		t.Skip("set HWLAB_PSP_TEST_EEP=1 to save safe settings to internal memory")
	}
	d, _ := hwRawDevice(t)
	hwSend(t, d, protocol.OutputOff(), outputOffSettle)
	hwSend(t, d, protocol.SetVoltageLimit(5), 200*time.Millisecond)
	hwSend(t, d, protocol.SetPowerLimit(1), 200*time.Millisecond)
	hwSend(t, d, protocol.SetCurrentLimit(100), 200*time.Millisecond)
	hwSend(t, d, protocol.SetVoltage(5000), 200*time.Millisecond)
	hwSend(t, d, protocol.SaveSettings(), 500*time.Millisecond)
	st := hwStatusRaw(t, d)
	t.Logf("after EEP: %+v", st)
	if st.OutputOn || st.VoltageLimitV != 5 || st.PowerLimitW != 1 {
		t.Errorf("unexpected state after EEP: %+v", st)
	}
	hwExpectFloat(t, "post-EEP current_limit_a", st.CurrentLimitA, 0.1, 0.001)
	t.Log("EEP accepted; two manual power cycles retained post-EEP live settings instead of the saved values, so recall is not demonstrated")
}

func hwRestoreSafe(t *testing.T, d *device) {
	t.Helper()
	hwSend(t, d, protocol.OutputOff(), outputOffSettle)
	hwSend(t, d, protocol.SetVoltageLimit(5), 200*time.Millisecond)
	hwSend(t, d, protocol.SetPowerLimit(1), 200*time.Millisecond)
	hwSend(t, d, protocol.SetCurrentLimit(100), 200*time.Millisecond)
	hwSend(t, d, protocol.SetVoltage(5000), 200*time.Millisecond)
}

// hwWaitOutput polls L until the output flag reaches want, failing at timeout.
func hwWaitOutput(t *testing.T, d *device, want bool) protocol.Status {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := hwStatusRaw(t, d)
		if st.OutputOn == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("output_on = %v, want %v", st.OutputOn, want)
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func hwSetOutputSettled(t *testing.T, d *device, on bool) protocol.Status {
	t.Helper()
	cmd := protocol.OutputOff()
	if on {
		cmd = protocol.OutputOn()
	}
	hwSend(t, d, cmd, 0)
	return hwWaitOutput(t, d, on)
}

// hwWaitFine polls L until the fine-step flag reaches want.
func hwWaitFine(t *testing.T, d *device, want bool) protocol.Status {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := hwStatusRaw(t, d)
		if st.FineStep == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("fine_step = %v, want %v", st.FineStep, want)
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// TestHardwarePSPLatencyDistribution measures status exchange latency and
// verifies the observed output/step-mode visibility with settled transitions.
// Output stays in safe limits and is left off.
func TestHardwarePSPLatencyDistribution(t *testing.T) {
	if os.Getenv("HWLAB_PSP_TEST_OUTPUT") != "1" {
		t.Skip("set HWLAB_PSP_TEST_OUTPUT=1 to exercise output/step-mode latency")
	}
	d, _ := hwRawDevice(t)
	hwRestoreSafe(t, d)

	// Status exchange latency (L query plus reply at 2400 baud).
	var lat []time.Duration
	for i := 0; i < 8; i++ {
		t0 := time.Now()
		_ = hwStatusRaw(t, d)
		lat = append(lat, time.Since(t0))
	}
	minD, maxD := lat[0], lat[0]
	var sum time.Duration
	for _, v := range lat {
		if v < minD {
			minD = v
		}
		if v > maxD {
			maxD = v
		}
		sum += v
	}
	avg := sum / time.Duration(len(lat))
	t.Logf("status exchange latency over %d queries: min=%s avg=%s max=%s", len(lat), minD, avg, maxD)
	if maxD >= 2*time.Second {
		t.Errorf("status exchange max latency %s exceeds default timeout", maxD)
	}

	// KOE: the immediate follow-up L sees the on flag.
	for i := 0; i < 2; i++ {
		hwSetOutputSettled(t, d, false)
		t0 := time.Now()
		hwSend(t, d, protocol.OutputOn(), 0)
		st := hwStatusRaw(t, d)
		t.Logf("KOE cycle %d: output_on=%v after %s", i+1, st.OutputOn, time.Since(t0))
		if !st.OutputOn {
			t.Errorf("KOE not visible on immediate status query")
		}

		// KOD: the flag is stale on an immediate L; after the 500 ms settle used
		// by the plugin it is off.
		t1 := time.Now()
		hwSend(t, d, protocol.OutputOff(), 0)
		time.Sleep(outputOffSettle)
		st = hwStatusRaw(t, d)
		t.Logf("KOD cycle %d: output_on=%v after %s + query", i+1, st.OutputOn, time.Since(t1))
		if st.OutputOn {
			t.Errorf("KOD still on after %s", time.Since(t1))
		}
		hwSend(t, d, protocol.OutputOff(), 200*time.Millisecond)
	}
	hwSetOutputSettled(t, d, false)

	// KF/KN fine-step flag visibility (settled transitions).
	hwSend(t, d, protocol.StepCoarse(), 0)
	hwWaitFine(t, d, false)
	t0 := time.Now()
	hwSend(t, d, protocol.StepFine(), 700*time.Millisecond)
	st := hwStatusRaw(t, d)
	t.Logf("KF: fine_step=%v after 700 ms settle + query (%s)", st.FineStep, time.Since(t0))
	if !st.FineStep {
		t.Errorf("KF fine flag not visible after 700 ms")
	}
	hwSend(t, d, protocol.StepCoarse(), 700*time.Millisecond)
	if st := hwStatusRaw(t, d); st.FineStep {
		t.Errorf("KN fine flag still true after 700 ms")
	}

	// KO toggle reliability with 900 ms spacing.
	for i := 0; i < 3; i++ {
		hwSend(t, d, protocol.OutputToggle(), 900*time.Millisecond)
		st := hwStatusRaw(t, d)
		want := i%2 == 0
		if st.OutputOn != want {
			t.Errorf("KO cycle %d: output_on=%v, want %v", i+1, st.OutputOn, want)
		}
	}
	hwSend(t, d, protocol.OutputOff(), outputOffSettle)
	hwRestoreSafe(t, d)
	t.Logf("latency distribution complete; restored safe output off")
}

// TestHardwarePSPLimitCouplingMatrix runs the SU/SI/SP coupling sequence from
// a safe baseline and checks the effective limits reported by L.
func TestHardwarePSPLimitCouplingMatrix(t *testing.T) {
	if os.Getenv("HWLAB_PSP_TEST_OUTPUT") != "1" {
		t.Skip("set HWLAB_PSP_TEST_OUTPUT=1 to exercise setpoint coupling")
	}
	d, _ := hwRawDevice(t)
	hwSend(t, d, protocol.OutputOff(), outputOffSettle)
	hwRestoreSafe(t, d)

	step := func(label string, cmd string) protocol.Status {
		hwSend(t, d, cmd, 250*time.Millisecond)
		st := hwStatusRaw(t, d)
		t.Logf("%-18s -> U=%d I=%.2f P=%d", label, st.VoltageLimitV, st.CurrentLimitA, st.PowerLimitW)
		return st
	}
	if st := hwStatusRaw(t, d); st.VoltageLimitV != 5 || st.PowerLimitW != 1 {
		t.Fatalf("baseline = %+v", st)
	}
	st := step("SU 10", protocol.SetVoltageLimit(10))
	if st.VoltageLimitV != 10 {
		t.Errorf("SU 10: U=%d", st.VoltageLimitV)
	}
	st = step("SI 5.00", protocol.SetCurrentLimit(5000))
	if st.VoltageLimitV != 10 || st.CurrentLimitA != 5 || st.PowerLimitW != 50 {
		t.Errorf("SI 5.00 at U10: got U=%d I=%v P=%d, want U10 I5 P50", st.VoltageLimitV, st.CurrentLimitA, st.PowerLimitW)
	}
	st = step("SP 10", protocol.SetPowerLimit(10))
	if st.CurrentLimitA != 1 || st.PowerLimitW != 10 {
		t.Errorf("SP 10 at U10: got I=%v P=%d, want I1 P10", st.CurrentLimitA, st.PowerLimitW)
	}
	st = step("SU 5", protocol.SetVoltageLimit(5))
	if st.VoltageLimitV != 5 || st.PowerLimitW != 5 {
		t.Errorf("SU 5 with I1: got U=%d P=%d, want U5 P5", st.VoltageLimitV, st.PowerLimitW)
	}
	st = step("SP 1", protocol.SetPowerLimit(1))
	if st.CurrentLimitA != 0.2 || st.PowerLimitW != 1 {
		t.Errorf("SP 1 at U5: got I=%v P=%d, want I0.20 P1", st.CurrentLimitA, st.PowerLimitW)
	}
	st = step("SI 0.10", protocol.SetCurrentLimit(100))
	if st.CurrentLimitA != 0.1 || st.PowerLimitW != 1 {
		t.Errorf("SI 0.10 at U5: got I=%v P=%d, want I0.10 P1", st.CurrentLimitA, st.PowerLimitW)
	}
	hwRestoreSafe(t, d)
}

// TestHardwarePSPBoundarySetpoints probes min/max and boundary formatting with
// the output off, then restores safe settings.
func TestHardwarePSPBoundarySetpoints(t *testing.T) {
	if os.Getenv("HWLAB_PSP_TEST_OUTPUT") != "1" {
		t.Skip("set HWLAB_PSP_TEST_OUTPUT=1 to exercise boundary setpoints")
	}
	d, _ := hwRawDevice(t)
	hwSend(t, d, protocol.OutputOff(), outputOffSettle)
	hwRestoreSafe(t, d)

	hwSend(t, d, protocol.SetVoltageLimit(20), 200*time.Millisecond)
	hwSend(t, d, protocol.SetVoltage(20000), 200*time.Millisecond)
	st := hwStatusRaw(t, d)
	t.Logf("U20 / SV20.00 -> V=%.2f U=%d I=%.2f P=%d", st.VoltageV, st.VoltageLimitV, st.CurrentLimitA, st.PowerLimitW)
	if st.VoltageLimitV != 20 || math.Abs(st.VoltageV-20) > 0.001 {
		t.Errorf("max voltage: V=%v U=%d, want 20.00/20", st.VoltageV, st.VoltageLimitV)
	}
	hwSend(t, d, protocol.SetVoltage(0), 200*time.Millisecond)
	st = hwStatusRaw(t, d)
	t.Logf("SV00.00 -> V=%.2f", st.VoltageV)
	if math.Abs(st.VoltageV) > 0.001 {
		t.Errorf("zero voltage readback V=%v", st.VoltageV)
	}

	// A 5 mA (third-decimal) current limit request; log how it is rounded.
	hwSend(t, d, protocol.SetVoltageLimit(5), 200*time.Millisecond)
	hwSend(t, d, protocol.SetVoltage(5000), 200*time.Millisecond)
	hwSend(t, d, "SI 0.005\r", 250*time.Millisecond)
	st = hwStatusRaw(t, d)
	t.Logf("SI 0.005 (U5) -> I=%v P=%d", st.CurrentLimitA, st.PowerLimitW)
	if st.CurrentLimitA < 0 || st.CurrentLimitA > 0.011 {
		t.Errorf("SI 0.005 gave I=%v, want <=0.011", st.CurrentLimitA)
	}

	// Max current/power commands and explicit limits at U20 so the full
	// 200 W range is reachable.
	hwSend(t, d, protocol.SetVoltageLimit(20), 200*time.Millisecond)
	hwSend(t, d, protocol.SetCurrentLimitMax(), 250*time.Millisecond)
	st = hwStatusRaw(t, d)
	t.Logf("SIM -> I=%.3f P=%d", st.CurrentLimitA, st.PowerLimitW)
	if st.CurrentLimitA < 9.9 || st.CurrentLimitA > 10.001 {
		t.Errorf("SIM current_limit=%v, want ~9.99..10", st.CurrentLimitA)
	}
	hwSend(t, d, protocol.SetPowerLimitMax(), 250*time.Millisecond)
	st = hwStatusRaw(t, d)
	t.Logf("SPM -> I=%.3f P=%d", st.CurrentLimitA, st.PowerLimitW)
	if st.PowerLimitW < 195 || st.PowerLimitW > 200 {
		t.Errorf("SPM power_limit=%d, want ~199..200", st.PowerLimitW)
	}
	hwSend(t, d, protocol.SetPowerLimit(200), 250*time.Millisecond)
	st = hwStatusRaw(t, d)
	t.Logf("SP 200 -> I=%.3f P=%d", st.CurrentLimitA, st.PowerLimitW)
	if st.PowerLimitW < 195 || st.PowerLimitW > 200 {
		t.Errorf("SP 200 power_limit=%d, want ~199..200", st.PowerLimitW)
	}
	hwSend(t, d, protocol.SetCurrentLimit(10000), 250*time.Millisecond)
	st = hwStatusRaw(t, d)
	t.Logf("SI 10.00 -> I=%.3f P=%d", st.CurrentLimitA, st.PowerLimitW)
	if st.CurrentLimitA < 9.9 || st.CurrentLimitA > 10.001 {
		t.Errorf("SI 10.00 current_limit=%v", st.CurrentLimitA)
	}
	hwRestoreSafe(t, d)
}

// TestHardwarePSPDTRDependency verifies that deasserting DTR suppresses
// replies and reasserting it restores communication.
func TestHardwarePSPDTRDependency(t *testing.T) {
	d, _ := hwRawDevice(t)
	defer func() { _ = d.port.SetDTR(true) }()
	d.mu.Lock()
	if err := d.port.SetDTR(false); err != nil {
		d.mu.Unlock()
		t.Fatal(err)
	}
	d.timeout = 500 * time.Millisecond
	d.mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	d.mu.Lock()
	_, err := d.queryLocked(protocol.CmdStatus())
	d.mu.Unlock()
	if err == nil {
		t.Skip("DTR deassertion did not suppress replies (adapter/cable does not gate DTR); skipping dependency check")
	} else {
		t.Logf("DTR deasserted: %v (expected no reply)", err)
	}
	// DTR gating is active; verify recovery requires reasserting DTR.
	d.mu.Lock()
	if err := d.port.SetDTR(true); err != nil {
		d.mu.Unlock()
		t.Fatal(err)
	}
	d.timeout = 2 * time.Second
	d.mu.Unlock()
	time.Sleep(500 * time.Millisecond)
	st, err := d.status()
	if err != nil {
		t.Fatalf("status after reasserting DTR: %v", err)
	}
	t.Logf("DTR reasserted: status V=%.2f U=%d I=%.2f P=%d", st.VoltageV, st.VoltageLimitV, st.CurrentLimitA, st.PowerLimitW)
	if st.VoltageLimitV != 5 && st.VoltageLimitV != 20 {
		t.Logf("current limit state U=%d", st.VoltageLimitV)
	}
	hwRestoreSafe(t, d)
}

// TestHardwarePSPOffsetRemote checks that remote offset commands change B/D
// and that Q stays disabled; applying offsets needs the front-panel +%/-% keys.
func TestHardwarePSPOffsetRemote(t *testing.T) {
	if os.Getenv("HWLAB_PSP_TEST_OUTPUT") != "1" {
		t.Skip("set HWLAB_PSP_TEST_OUTPUT=1 to exercise output with offsets")
	}
	d, _ := hwRawDevice(t)
	hwRestoreSafe(t, d)
	b0, err := protocol.ParseOffsetPlus(hwLine(t, d, protocol.QueryOffsetPlus()))
	if err != nil {
		t.Fatal(err)
	}
	d0, err := protocol.ParseOffsetMinus(hwLine(t, d, protocol.QueryOffsetMinus()))
	if err != nil {
		t.Fatal(err)
	}
	q0, q1, err := protocol.ParseOffsetStatus(hwLine(t, d, protocol.QueryOffsetStatus()))
	if err != nil {
		t.Fatal(err)
	}
	if q0 || q1 {
		t.Skipf("offsets are already enabled (Q minus=%v plus=%v); skipping remote-only check", q0, q1)
	}
	dir := protocol.OffsetPlusUp
	back := protocol.OffsetPlusDown
	delta := 1
	if b0 > 147 {
		dir, back = protocol.OffsetPlusDown, protocol.OffsetPlusUp
		delta = -1
	}
	queryB := func() int {
		v, err := protocol.ParseOffsetPlus(hwLine(t, d, protocol.QueryOffsetPlus()))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	n := 3
	for i := 0; i < n; i++ {
		before := queryB()
		hwSend(t, d, dir(), 250*time.Millisecond)
		after := queryB()
		if after != before+delta {
			t.Fatalf("offset B step %d: got %d, want %d", i+1, after, before+delta)
		}
	}
	b1 := queryB()
	if q0, q1, err := protocol.ParseOffsetStatus(hwLine(t, d, protocol.QueryOffsetStatus())); err != nil || q0 || q1 {
		t.Errorf("Q after remote offset steps = %v,%v,%v; want still disabled", q0, q1, err)
	}

	// With offsets disabled, V readback should stay at the setpoint.
	hwSend(t, d, protocol.OutputOn(), 300*time.Millisecond)
	st := hwStatusRaw(t, d)
	v, err := protocol.ParseVoltage(hwLine(t, d, protocol.QueryVoltage()))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("output on with offsets disabled: V=%.2f (status output_on=%v)", v, st.OutputOn)
	if math.Abs(v-5.0) > 0.05 {
		t.Errorf("V with offsets disabled = %v, want 5.00", v)
	}
	hwSend(t, d, protocol.OutputOff(), outputOffSettle)
	for i := 0; i < n; i++ {
		before := queryB()
		hwSend(t, d, back(), 250*time.Millisecond)
		if after := queryB(); after != before-delta {
			t.Fatalf("offset B restore %d: got %d, want %d", i+1, after, before-delta)
		}
	}
	b2 := queryB()
	if b2 != b0 {
		t.Errorf("offset B restored = %d; want %d", b2, b0)
	}
	t.Logf("remote offsets verified (B %d->%d->%d, D=%d); panel enable/application not exercised", b0, b1, b2, d0)
	hwRestoreSafe(t, d)
}

// TestHardwarePSPResponseFormat logs the current response-format variant
// without changing the device setting.
func TestHardwarePSPResponseFormat(t *testing.T) {
	d, _ := hwRawDevice(t)
	d.mu.Lock()
	raw, err := func() (string, error) {
		if err := d.writeLocked(protocol.CmdStatus()); err != nil {
			return "", err
		}
		if err := d.port.SetReadTimeout(d.timeout); err != nil {
			return "", err
		}
		buf := make([]byte, 128)
		var line []byte
		for i := 0; i < len(buf); i++ {
			n, err := d.port.Read(buf[:1])
			if err != nil {
				return "", err
			}
			if n == 1 {
				line = append(line, buf[0])
				if buf[0] == '\n' {
					return string(line), nil
				}
			}
		}
		return "", nil
	}()
	d.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	format := "unknown"
	switch {
	case strings.HasSuffix(raw, "\r\r\n"):
		format = "A (CR CR LF)"
	case strings.HasSuffix(raw, "\r\n"):
		format = "non-A (CR LF)"
	}
	body, err := protocol.StripTerminator(raw)
	if err != nil {
		t.Fatal(err)
	}
	st, err := protocol.ParseStatus(body)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("response format=%s raw=%q parsed V=%.2f U=%d I=%.2f P=%d", format, raw, st.VoltageV, st.VoltageLimitV, st.CurrentLimitA, st.PowerLimitW)
	if format == "unknown" {
		t.Errorf("unrecognized terminator in %q", raw)
	}
}

// TestHardwarePSP9600Baud probes optional 9600 baud operation. Unsupported
// firmware is skipped and documented; the port is reopened at 2400 afterwards.
func TestHardwarePSP9600Baud(t *testing.T) {
	entries := hwHostEntries(t)
	e := entries[0]
	opts := defaultOptions(e)
	opts.baud = 9600
	opts.timeout = 600 * time.Millisecond
	opts.offOnClose = true
	d, err := openDevice(defaultOpen, e, opts)
	if err != nil {
		t.Logf("9600 baud: no response from this unit (%v); verifying 2400 baud still works", err)
		rec := defaultOptions(e)
		rec.offOnClose = true
		d2400, err := openDevice(defaultOpen, e, rec)
		if err != nil {
			t.Fatalf("2400 baud recovery failed: %v", err)
		}
		st, err := d2400.status()
		if err != nil {
			t.Fatalf("2400 status: %v", err)
		}
		t.Logf("2400 baud still works: V=%.2f U=%d I=%.2f P=%d", st.VoltageV, st.VoltageLimitV, st.CurrentLimitA, st.PowerLimitW)
		if err := d2400.close(); err != nil {
			t.Errorf("close at 2400: %v", err)
		}
		return
	}
	st, err := d.status()
	if err != nil {
		_ = d.close()
		t.Fatalf("status at 9600: %v", err)
	}
	t.Logf("9600 baud status: V=%.2f U=%d I=%.2f P=%d", st.VoltageV, st.VoltageLimitV, st.CurrentLimitA, st.PowerLimitW)
	if err := d.close(); err != nil {
		t.Errorf("close at 9600: %v", err)
	}
}

func hwStatusTimed(t *testing.T, d *device, timeout time.Duration) (protocol.Status, error) {
	t.Helper()
	d.mu.Lock()
	old := d.timeout
	d.timeout = timeout
	line, err := d.queryLocked(protocol.CmdStatus())
	d.timeout = old
	d.mu.Unlock()
	if err != nil {
		return protocol.Status{}, err
	}
	return protocol.ParseStatus(line)
}

const (
	interactiveTimeout  = 180 * time.Second
	formatSwitchTimeout = 120 * time.Second
)

// waitInteractive polls check until done or timeout, failing with the last
// detail so operator-dependent probes report what state they were waiting for.
func waitInteractive(t *testing.T, what string, timeout, poll time.Duration, check func() (done bool, detail string)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	last := ""
	for {
		done, detail := check()
		if done {
			return
		}
		if detail != "" {
			last = detail
		}
		if time.Now().After(deadline) {
			if last != "" {
				t.Fatalf("%s not observed within %s (%s)", what, timeout, last)
			}
			t.Fatalf("%s not observed within %s", what, timeout)
		}
		time.Sleep(poll)
	}
}

// TestHardwarePSPEEPPowerCycleProbe is interactive: it saves state A with
// EEP, changes live state to B, then asks the operator to power-cycle the
// unit and observes whether startup recalls A or retains B. It always leaves
// the unit with safe settings and output off. Opt-in:
// HWLAB_PSP_TEST_POWER_CYCLE=1.
func TestHardwarePSPEEPPowerCycleProbe(t *testing.T) {
	if os.Getenv("HWLAB_PSP_TEST_POWER_CYCLE") != "1" {
		t.Skip("set HWLAB_PSP_TEST_POWER_CYCLE=1 to run the interactive power-cycle probe")
	}
	d, _ := hwRawDevice(t)
	hwSend(t, d, protocol.OutputOff(), outputOffSettle)

	// State A to save: V4.00 / U8 / I0.30 / P002.
	for _, c := range []string{
		protocol.SetVoltageLimit(8), protocol.SetPowerLimit(2), protocol.SetCurrentLimit(300), protocol.SetVoltage(4000),
	} {
		hwSend(t, d, c, 250*time.Millisecond)
	}
	saved := hwStatusRaw(t, d)
	hwSend(t, d, protocol.SaveSettings(), 800*time.Millisecond)
	hwSend(t, d, protocol.SaveSettings(), 800*time.Millisecond)
	t.Logf("saved via EEP: %s", saved.Reply)

	// Live state B: V2.50 / U6 / I0.15 / P001 (no EEP).
	for _, c := range []string{
		protocol.SetVoltageLimit(6), protocol.SetPowerLimit(1), protocol.SetCurrentLimit(150), protocol.SetVoltage(2500),
	} {
		hwSend(t, d, c, 250*time.Millisecond)
	}
	live := hwStatusRaw(t, d)
	t.Logf("live state after EEP (not saved): %s", live.Reply)

	fmt.Fprintln(os.Stderr, ">>> POWER-CYCLE the PSP-2010 now: switch OFF until the display is dark, wait ~5 s, switch ON, wait for the display.")
	sawOffline := false
	var after protocol.Status
	waitInteractive(t, "power-cycle off/on", interactiveTimeout, 250*time.Millisecond, func() (bool, string) {
		st, err := hwStatusTimed(t, d, 700*time.Millisecond)
		if err != nil {
			sawOffline = true
			return false, "unit offline; waiting for it to answer again"
		}
		if !sawOffline {
			return false, "waiting for the power-off transition"
		}
		after = st
		return true, ""
	})
	if after.Reply == "" {
		t.Fatal("unit did not come back after power cycle with a status reply")
	}
	t.Logf("after power cycle: %s", after.Reply)
	recalled := after.VoltageV == saved.VoltageV && after.VoltageLimitV == saved.VoltageLimitV &&
		math.Abs(after.CurrentLimitA-saved.CurrentLimitA) < 0.001 && after.PowerLimitW == saved.PowerLimitW
	retainedLive := after.VoltageV == live.VoltageV && after.VoltageLimitV == live.VoltageLimitV &&
		math.Abs(after.CurrentLimitA-live.CurrentLimitA) < 0.001 && after.PowerLimitW == live.PowerLimitW
	switch {
	case recalled:
		t.Log("EEP recall OBSERVED: startup restored the saved state A")
	case retainedLive:
		t.Log("EEP recall NOT demonstrated: startup retained the post-EEP live state B")
	default:
		t.Logf("after power cycle matches neither saved A (%s) nor live B (%s)", saved.Reply, live.Reply)
	}
	hwRestoreSafe(t, d)
}

// TestHardwarePSPUnplugReplugProbe is interactive: it asks the operator to
// unplug and re-plug the USB-RS232 adapter, checks that an in-flight plugin
// call returns an error, then reopens and reads status. Opt-in:
// HWLAB_PSP_TEST_UNPLUG=1.
func TestHardwarePSPUnplugReplugProbe(t *testing.T) {
	if os.Getenv("HWLAB_PSP_TEST_UNPLUG") != "1" {
		t.Skip("set HWLAB_PSP_TEST_UNPLUG=1 to run the interactive unplug/replug probe")
	}
	entries := hwHostEntries(t)
	e := entries[0]
	p := New()
	ctx := context.Background()
	cfg := map[string]any{"timeout_ms": 1000.0, "off_on_close": true}
	if err := p.OpenDevice(ctx, e.ID, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(t, p, e.ID, "status", nil); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(os.Stderr, ">>> UNPLUG the USB-RS232 adapter now, wait ~2 s, then PLUG IT BACK IN.")
	waitInteractive(t, "adapter unplug", interactiveTimeout, 100*time.Millisecond, func() (bool, string) {
		req := &pluginv1.InvokeRequest{DeviceId: e.ID, Capability: pluginv1.CapPowerSource, Method: "status"}
		_, err := p.Invoke(ctx, req)
		if err != nil {
			t.Logf("call while unplugged failed: %v", err)
			return true, ""
		}
		return false, "status call still succeeds"
	})
	_ = p.CloseDevice(ctx, e.ID)
	fmt.Fprintln(os.Stderr, ">>> unplug detected; waiting for the adapter to return...")
	var after map[string]any
	waitInteractive(t, "adapter recovery after replug", interactiveTimeout, 400*time.Millisecond, func() (bool, string) {
		if _, err := os.Stat(e.Path); err != nil {
			return false, "serial device not present: " + err.Error()
		}
		if err := p.OpenDevice(ctx, e.ID, cfg); err != nil {
			return false, "open adapter: " + err.Error()
		}
		resp, err := p.Invoke(ctx, &pluginv1.InvokeRequest{DeviceId: e.ID, Capability: pluginv1.CapPowerSource, Method: "status"})
		if err != nil {
			_ = p.CloseDevice(ctx, e.ID)
			return false, "status after reopen: " + err.Error()
		}
		after = resp.GetResult().AsMap()
		return true, ""
	})
	if after == nil {
		t.Fatal("adapter reopened but status result was empty")
	}
	t.Logf("after replug status: %#v", after)
	if err := p.CloseDevice(ctx, e.ID); err != nil {
		t.Errorf("close after replug: %v", err)
	}
}

func hwReadRawLine(p Port, timeout time.Duration) string {
	_ = p.SetReadTimeout(50 * time.Millisecond)
	deadline := time.Now().Add(timeout)
	var out []byte
	tmp := make([]byte, 64)
	for time.Now().Before(deadline) {
		n, err := p.Read(tmp)
		if err != nil {
			return ""
		}
		if n > 0 {
			out = append(out, tmp[:n]...)
			for _, b := range tmp[:n] {
				if b == '\n' {
					return string(out)
				}
			}
		}
	}
	return string(out)
}

func hwFormatKind(raw string) (kind, body string) {
	body, err := protocol.StripTerminator(raw)
	if err != nil {
		return "", ""
	}
	if strings.HasSuffix(raw, "\r\r\n") {
		return "A", body
	}
	if strings.HasSuffix(raw, "\r\n") {
		return "non-A", body
	}
	return "", body
}

// hwSwitchResponseFormat waits for operator power cycles while repeatedly
// sending the URPSP selection command and polling L, returning once the unit
// answers in want format.
func hwSwitchResponseFormat(t *testing.T, d *device, urpsp, want string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		_ = d.port.ResetInput()
		_, _ = d.port.Write([]byte(urpsp + "\r"))
		time.Sleep(60 * time.Millisecond)
		_, _ = d.port.Write([]byte("L\r"))
		raw := hwReadRawLine(d.port, 500*time.Millisecond)
		if raw == "" {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		kind, body := hwFormatKind(raw)
		if kind == "" {
			continue
		}
		if _, err := protocol.ParseStatus(body); err != nil {
			continue
		}
		if kind == want {
			return raw
		}
		time.Sleep(100 * time.Millisecond)
	}
	return ""
}

// TestHardwarePSPFormatSetNonA is interactive: after power-on it sends
// URPSP2 within the 15 s window and verifies non-A responses (CR LF, V5.00).
// Opt-in: HWLAB_PSP_TEST_FORMAT_SWITCH=1. Pair with FormatRestoreA.
func TestHardwarePSPFormatSetNonA(t *testing.T) {
	if os.Getenv("HWLAB_PSP_TEST_FORMAT_SWITCH") != "1" {
		t.Skip("set HWLAB_PSP_TEST_FORMAT_SWITCH=1 to run the interactive format probe")
	}
	d, _ := hwRawDevice(t)
	hwRestoreSafe(t, d)
	fmt.Fprintln(os.Stderr, ">>> FORMAT PROBE 1/2: switch the PSP OFF until display dark, wait ~5 s, switch ON; the test sends URPSP2 automatically within 15 s.")
	raw := hwSwitchResponseFormat(t, d, "URPSP2", "non-A", formatSwitchTimeout)
	if raw == "" {
		t.Fatal("did not observe non-A response format after URPSP2")
	}
	kind, body := hwFormatKind(raw)
	st, err := protocol.ParseStatus(body)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("non-A format active: kind=%s raw=%q V=%.2f U=%d I=%.2f P=%d (leading_zero=%v; manual claims non-A omits it)",
		kind, raw, st.VoltageV, st.VoltageLimitV, st.CurrentLimitA, st.PowerLimitW, strings.HasPrefix(body, "V0"))
	if kind != "non-A" {
		t.Errorf("kind = %q, want non-A", kind)
	}
}

// TestHardwarePSPFormatRestoreA is interactive: after power-on it sends
// URPSP1 within 15 s and verifies A responses (CR CR LF, V05.00). Opt-in:
// HWLAB_PSP_TEST_FORMAT_SWITCH=1.
func TestHardwarePSPFormatRestoreA(t *testing.T) {
	if os.Getenv("HWLAB_PSP_TEST_FORMAT_SWITCH") != "1" {
		t.Skip("set HWLAB_PSP_TEST_FORMAT_SWITCH=1 to run the interactive format probe")
	}
	entries := hwHostEntries(t)
	e := entries[0]
	port, err := OpenPort(e.Path, e.Baud)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = port.Close() }()
	if err := port.SetDTR(true); err != nil {
		t.Fatal(err)
	}
	d := &device{port: port, timeout: 2 * time.Second}
	fmt.Fprintln(os.Stderr, ">>> FORMAT PROBE 2/2: switch the PSP OFF until display dark, wait ~5 s, switch ON; the test sends URPSP1 automatically within 15 s.")
	raw := hwSwitchResponseFormat(t, d, "URPSP1", "A", formatSwitchTimeout)
	if raw == "" {
		t.Fatal("did not observe A response format after URPSP1; device may still be in non-A mode")
	}
	kind, body := hwFormatKind(raw)
	st, err := protocol.ParseStatus(body)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("A format restored: kind=%s raw=%q V=%.2f U=%d I=%.2f P=%d", kind, raw, st.VoltageV, st.VoltageLimitV, st.CurrentLimitA, st.PowerLimitW)
	if !strings.HasPrefix(body, "V0") {
		t.Errorf("A body lacks leading zero: %q", body)
	}
	// Restore safe settings/off and verify status via normal path.
	hwSend(t, d, protocol.OutputOff(), outputOffSettle)
	hwSend(t, d, protocol.SetVoltageLimit(5), 200*time.Millisecond)
	hwSend(t, d, protocol.SetPowerLimit(1), 200*time.Millisecond)
	hwSend(t, d, protocol.SetCurrentLimit(100), 200*time.Millisecond)
	hwSend(t, d, protocol.SetVoltage(5000), 200*time.Millisecond)
}
