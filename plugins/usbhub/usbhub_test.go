package usbhubplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/usb"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// simHub is a SYNTHETIC uhubctl and USB tree: hub 3-1.4 (per-port, USB 3
// companion 0-2.4) with a device on port 2 and a hub on port 4, and a
// ganged hub 3-2.
type simHub struct {
	mu      sync.Mutex
	off     map[int]bool
	calls   [][]string
	failOn  bool
	noFirst bool // the device does not come back
	ons     int
	stale   bool // the old entry stays listed (macOS) and nothing re-enumerates
	usb3    bool // a device sits on the USB 3 side of port 2
	unseen  bool // the USB scan does not list the device on port 2
	mute    bool // "on" succeeds without a status
	other   bool // another device is on the port after the cycle
	hubID   string
}

func (s *simHub) listing(loc string) string {
	p2 := "  Port 2: 0103 power enable connect [303a:1001]\n"
	if s.off[2] {
		p2 = "  Port 2: 0000 off\n"
	}
	ss := "  Port 2: 02a0 power 5gbps Rx.Detect\n"
	if s.usb3 {
		ss = "  Port 2: 0203 power 5gbps U0 enable connect [174c:55aa]\n"
	}
	blocks := map[string]string{
		"0-2.4":   "Current status for hub 0-2.4 [05e3:0626, USB 3.20, 4 ports, ppps]\n" + ss,
		"3-1.4":   "Current status for hub 3-1.4 [05e3:0610, USB 2.10, 4 ports, ppps]\n  Port 1: 0103 power enable connect [10c4:ea60]\n" + p2 + "  Port 3: 0100 power\n  Port 4: 0503 power highspeed enable connect [05e3:0610, USB 2.10, 4 ports, ppps]\n",
		"3-1.4.4": "Current status for hub 3-1.4.4 [05e3:0610, USB 2.10, 4 ports, ppps]\n  Port 1: 0103 power enable connect [1a86:7523]\n",
		"3-2":     "Current status for hub 3-2 [05e3:0608, USB 2.00, 4 ports, ganged]\n  Port 1: 0103 power enable connect [1915:154b]\n",
	}
	if s.hubID != "" {
		for k, v := range blocks {
			blocks[k] = strings.Replace(v, "[05e3:0610", "["+s.hubID, 1)
		}
	}
	switch loc {
	case "":
		return blocks["0-2.4"] + blocks["3-1.4"] + blocks["3-1.4.4"] + blocks["3-2"]
	case "3-1.4":
		return blocks["0-2.4"] + blocks["3-1.4"]
	}
	return blocks[loc]
}

func (s *simHub) run(_ context.Context, args ...string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, args)
	loc, port, action := "", 0, ""
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "-l":
			loc = args[i+1]
		case "-p":
			_, _ = fmt.Sscan(args[i+1], &port)
		case "-a":
			action = args[i+1]
		}
	}
	if action == "" {
		if out := s.listing(loc); out != "" {
			return out, nil
		}
		return "No compatible devices detected at location " + loc + "!\n", errors.New("exit status 1")
	}
	before := s.listing(loc)
	switch action {
	case "off":
		s.off[port] = true
	case "on":
		if s.failOn {
			return "", errors.New("exit status 1")
		}
		s.off[port] = false
		s.ons++
		if s.mute {
			return "Sent power on request\n", nil
		}
	}
	return before + "Sent power " + action + " request\nNew status for hub " + loc + "\n" + s.listing(loc), nil
}

func (s *simHub) scan() []usb.Device {
	s.mu.Lock()
	defer s.mu.Unlock()
	ds := []usb.Device{
		{SysName: "3-1.4", VID: 0x05e3, PID: 0x0610, Product: "USB2.1 Hub"},
		{SysName: "3-1.4.1", VID: 0x10c4, PID: 0xea60, Serial: "0001"},
		{SysName: "3-1.4.4", VID: 0x05e3, PID: 0x0610},
		{SysName: "3-1.4.4.1", VID: 0x1a86, PID: 0x7523},
		{SysName: "3-2", VID: 0x05e3, PID: 0x0608},
		{SysName: "3-2.1", VID: 0x1915, PID: 0x154b},
	}
	if s.unseen {
		return ds
	}
	if s.stale || !s.off[2] && (!s.noFirst || len(s.calls) <= 2) {
		addr := 10 + s.ons
		if s.stale {
			addr = 10
		}
		serial := "AA:BB:CC:00:11:22"
		if s.other && s.ons > 0 {
			serial = "AA:BB:CC:00:11:33"
		}
		ds = append(ds, usb.Device{SysName: "3-1.4.2", VID: 0x303a, PID: 0x1001, Serial: serial, Address: addr})
	}
	return ds
}

func newSim(t *testing.T) (*Plugin, *simHub) {
	t.Helper()
	t.Setenv("HWLAB_HOME", t.TempDir())
	s := &simHub{off: map[int]bool{}}
	sleep := func(time.Duration) { time.Sleep(time.Millisecond) }
	return NewWith(s.run, s.scan, sleep, "uhubctl"), s
}

func call(p *Plugin, dev, method string, args map[string]any) (map[string]any, error) {
	st, err := structpb.NewStruct(args)
	if err != nil {
		return nil, err
	}
	r, err := p.Invoke(context.Background(), &pluginv1.InvokeRequest{DeviceId: dev, Capability: pluginv1.CapPowerSwitch, Method: method, Args: st})
	if err != nil {
		return nil, err
	}
	return r.GetResult().AsMap(), nil
}

func TestListDevices(t *testing.T) {
	p, _ := newSim(t)
	ds, err := p.ListDevices(context.Background())
	if err != nil || len(ds) != 4 {
		t.Fatalf("%v %v", ds, err)
	}
	var hub *pluginv1.Device
	for _, d := range ds {
		if d.GetId() == "3-1.4" {
			hub = d
		}
	}
	pr := hub.GetProperties()
	if hub == nil || pr["usb_hub_location"] != "3-1.4" || pr["per_port_power"] != "true" || pr["port2"] != "device 303a:1001" || pr["port4"] != "hub 05e3:0610" || pr["product"] != "USB2.1 Hub" ||
		!pluginv1.HasCapability(hub.GetCapabilities(), pluginv1.CapPowerSwitch) {
		t.Fatalf("%v", hub)
	}
	if none, err := NewWith(nil, nil, nil, "").ListDevices(context.Background()); err != nil || len(none) != 0 {
		t.Fatalf("without uhubctl: %v %v", none, err)
	}
}

func TestPlanRefusals(t *testing.T) {
	p, _ := newSim(t)
	r, err := call(p, "3-1.4", "plan", map[string]any{"port": 2.0, "expect_usb": "303a:1001", "expect_serial": "aa_bb_cc_00_11_22"})
	if err != nil || r["switchable"] != true || len(r["refusals"].([]any)) != 0 {
		t.Fatalf("%v %v", r, err)
	}
	if c := r["hub"].(map[string]any)["usb3_companions"].([]any); len(c) != 1 || c[0] != "0-2.4" {
		t.Fatalf("companions %v", c)
	}
	for _, tc := range []struct {
		dev  string
		args map[string]any
		want string
	}{
		{"3-2", map[string]any{"port": 1.0}, "not per-port"},
		{"3-1.4", map[string]any{"port": 4.0}, "a hub below it"},
		{"3-1.4", map[string]any{"port": 3.0}, "no device is enumerated"},
		{"3-1.4", map[string]any{"port": 2.0, "expect_usb": "10c4:ea60"}, "not the expected 10c4:ea60"},
		{"3-1.4", map[string]any{"port": 2.0, "expect_serial": "112233"}, "not the expected"},
	} {
		r, err := call(p, tc.dev, "plan", tc.args)
		if err != nil || r["switchable"] != false || !strings.Contains(fmt.Sprint(r["refusals"]), tc.want) {
			t.Errorf("%v: %v %v", tc.args, r, err)
		}
	}
	if r, err := call(p, "3-1.4", "plan", map[string]any{"port": 3.0, "allow_disconnected": true}); err != nil || r["switchable"] != true {
		t.Errorf("allow_disconnected: %v %v", r, err)
	}
	if _, err := call(p, "3-1.4", "plan", map[string]any{"port": 9.0}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("port 9: %v", err)
	}
}

func TestPowerCycle(t *testing.T) {
	p, s := newSim(t)
	args := map[string]any{pluginv1.ArgCoreChecked: "usb-power-cycle", "port": 2.0, "off_ms": 500.0, "expect_usb": "303a:1001", "confirm": tokCycle}
	if _, err := call(p, "3-1.4", "power_cycle", args); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("without allow_power_cycle: %v", err)
	}
	if err := p.OpenDevice(context.Background(), "3-1.4", map[string]any{keyAllow: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(p, "3-1.4", "power_cycle", map[string]any{pluginv1.ArgCoreChecked: "usb-power-cycle", "port": 2.0}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("without token: %v", err)
	}
	if _, err := call(p, "3-1.4", "power_cycle", map[string]any{pluginv1.ArgCoreChecked: "usb-power-cycle", "port": 4.0, "confirm": tokCycle}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("hub below: %v", err)
	}
	n, t0 := len(s.calls), time.Now()
	r, err := call(p, "3-1.4", "power_cycle", args)
	if err != nil {
		t.Fatal(err)
	}
	if r["power_off_reported"] != true || r["device_left_bus"] != true || r["power_on_reported"] != true || r["reenumerated"] != true || r["rail_state"] != "unverified" {
		t.Fatalf("%v", r)
	}
	if d := time.Since(t0); d < 500*time.Millisecond {
		t.Fatalf("off time not honoured: %s", d)
	}
	var acts []string
	for _, c := range s.calls[n:] {
		if i := slices.Index(c, "-a"); i >= 0 {
			if !slices.Contains(c, "-N") || slices.Contains(c, "-f") || slices.Contains(c, "-e") || c[slices.Index(c, "-p")+1] != "2" {
				t.Fatalf("args %v", c)
			}
			acts = append(acts, c[i+1])
		}
	}
	if !slices.Equal(acts, []string{"off", "on"}) || s.off[2] {
		t.Fatalf("actions %v, off %v", acts, s.off)
	}
	b, err := os.ReadFile(journalPath())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	var last map[string]any
	if len(lines) != 2 || json.Unmarshal([]byte(lines[1]), &last) != nil || last["phase"] != "done" || last["port_location"] != "3-1.4.2" {
		t.Fatalf("journal %q", lines)
	}
}

func TestPowerCycleOnFailure(t *testing.T) {
	p, s := newSim(t)
	s.failOn = true
	_ = p.OpenDevice(context.Background(), "3-1.4", map[string]any{keyAllow: true})
	_, err := call(p, "3-1.4", "power_cycle", map[string]any{pluginv1.ArgCoreChecked: "usb-power-cycle", "port": 2.0, "off_ms": 500.0, "confirm": tokCycle})
	if status.Code(err) != codes.Internal || !strings.Contains(err.Error(), "left OFF") {
		t.Fatalf("%v", err)
	}
	ons := 0
	for _, c := range s.calls {
		if slices.Contains(c, "on") {
			ons++
		}
	}
	if ons != onAttempts {
		t.Fatalf("%d power-on attempts", ons)
	}
	b, _ := os.ReadFile(journalPath())
	if !strings.Contains(string(b), `"phase":"failed"`) {
		t.Fatalf("journal %s", b)
	}
}

func TestPowerCycleStaleEntryIsNotReenumeration(t *testing.T) {
	p, s := newSim(t)
	s.stale = true
	_ = p.OpenDevice(context.Background(), "3-1.4", map[string]any{keyAllow: true})
	r, err := call(p, "3-1.4", "power_cycle", map[string]any{pluginv1.ArgCoreChecked: "usb-power-cycle", "port": 2.0, "off_ms": 500.0, "settle_ms": 300.0, "confirm": tokCycle})
	if err != nil || r["reenumerated"] != false || r["device_left_bus"] != false || r["device_left_bus_note"] == nil {
		t.Fatalf("%v %v", r, err)
	}
}

func TestPowerCycleDeviceNotBack(t *testing.T) {
	p, s := newSim(t)
	s.noFirst = true
	_ = p.OpenDevice(context.Background(), "3-1.4", map[string]any{keyAllow: true})
	r, err := call(p, "3-1.4", "power_cycle", map[string]any{pluginv1.ArgCoreChecked: "usb-power-cycle", "port": 2.0, "off_ms": 500.0, "settle_ms": 300.0, "confirm": tokCycle})
	if err != nil || r["reenumerated"] != false {
		t.Fatalf("%v %v", r, err)
	}
}

// A direct PowerSwitch.power_cycle (device_invoke) would skip the core's
// checks of the registered devices on the port: only the core may call it.
func TestPowerCycleOnlyThroughTheCore(t *testing.T) {
	p, s := newSim(t)
	_ = p.OpenDevice(context.Background(), "3-1.4", map[string]any{keyAllow: true})
	_, err := call(p, "3-1.4", "power_cycle", map[string]any{"port": 2.0, "off_ms": 500.0, "confirm": tokCycle})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "usb-power-cycle") {
		t.Fatalf("%v", err)
	}
	for _, c := range s.calls {
		if slices.Contains(c, "-a") {
			t.Fatalf("switched: %v", c)
		}
	}
}

func TestPlanFailsClosed(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*simHub)
		args map[string]any
		want string
	}{
		"USB 3 side":      {func(s *simHub) { s.usb3 = true }, nil, "0-2.4.2"},
		"serial not seen": {func(s *simHub) { s.unseen = true }, map[string]any{"expect_serial": "AABBCC001122"}, "cannot be read"},
	} {
		p, s := newSim(t)
		c.set(s)
		args := map[string]any{"port": 2.0}
		for k, v := range c.args {
			args[k] = v
		}
		r, err := call(p, "3-1.4", "plan", args)
		if err != nil || r["switchable"] != false || !strings.Contains(fmt.Sprint(r["refusals"]), c.want) {
			t.Errorf("%s: %v %v", name, r["refusals"], err)
		}
	}
}

// No news is not good news: the port may be off.
func TestPowerOnHasToBeReported(t *testing.T) {
	p, s := newSim(t)
	s.mute = true
	_ = p.OpenDevice(context.Background(), "3-1.4", map[string]any{keyAllow: true})
	_, err := call(p, "3-1.4", "power_cycle", map[string]any{pluginv1.ArgCoreChecked: "usb-power-cycle", "port": 2.0, "off_ms": 500.0, "confirm": tokCycle})
	if err == nil || !strings.Contains(err.Error(), "may be left OFF") || s.ons != onAttempts {
		t.Errorf("%v after %d attempts", err, s.ons)
	}
}

// The caller gives up while the port is off: it is switched on early, and the
// device is not released before that.
func TestCancelledCycleSwitchesOnBeforeTheRelease(t *testing.T) {
	p, s := newSim(t)
	_ = p.OpenDevice(context.Background(), "3-1.4", map[string]any{keyAllow: true})
	st, err := structpb.NewStruct(map[string]any{pluginv1.ArgCoreChecked: "usb-power-cycle", "port": 2.0, "off_ms": 30000.0, "confirm": tokCycle})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	isOff := func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.off[2] }
	go func() {
		_, _ = p.Invoke(ctx, &pluginv1.InvokeRequest{DeviceId: "3-1.4", Capability: pluginv1.CapPowerSwitch, Method: "power_cycle", Args: st})
	}()
	for !isOff() {
		time.Sleep(time.Millisecond)
	}
	t0 := time.Now()
	cancel()
	if err := p.CloseDevice(context.Background(), "3-1.4"); err != nil || isOff() || time.Since(t0) > 10*time.Second {
		t.Errorf("released after %s with the port off=%v: %v", time.Since(t0), isOff(), err)
	}
}

// This hub says that the port is off and keeps 5 V on it. The cycle would be
// taken for a cold start that never happened.
func TestHubThatKeepsThePowerOn(t *testing.T) {
	p, s := newSim(t)
	s.hubID = "0bda:5411"
	_ = p.OpenDevice(context.Background(), "3-1.4", map[string]any{keyAllow: true})
	args := map[string]any{pluginv1.ArgCoreChecked: "usb-power-cycle", "port": 2.0, "off_ms": 500.0, "confirm": tokCycle}
	_, err := call(p, "3-1.4", "power_cycle", args)
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "known to keep 5 V on") || s.ons != 0 {
		t.Fatalf("%v", err)
	}
	pl, err := call(p, "3-1.4", "plan", map[string]any{"port": 2.0})
	if err != nil || pl["power_cut"] != railKept || pl["switchable"] != false {
		t.Errorf("plan: %v %v", pl, err)
	}
	args[argReenumerateOnly] = true
	r, err := call(p, "3-1.4", "power_cycle", args)
	if err != nil || r["rail_state"] != railKept || r["reenumerated"] != true || !strings.Contains(r["rail_note"].(string), "not its power") {
		t.Errorf("%v %v", r, err)
	}
	// Nothing is known about any other hub, and that is what the result says.
	p, _ = newSim(t)
	if pl, err = call(p, "3-1.4", "plan", map[string]any{"port": 2.0}); err != nil || pl["power_cut"] != railUnverified || !strings.Contains(pl["power_cut_note"].(string), "not verified") {
		t.Errorf("other hub: %v %v", pl, err)
	}
}

func TestAnotherDeviceIsNotTheOneComingBack(t *testing.T) {
	p, s := newSim(t)
	s.other = true
	_ = p.OpenDevice(context.Background(), "3-1.4", map[string]any{keyAllow: true})
	r, err := call(p, "3-1.4", "power_cycle", map[string]any{pluginv1.ArgCoreChecked: "usb-power-cycle", "port": 2.0, "off_ms": 500.0, "settle_ms": 300.0, "confirm": tokCycle})
	if err != nil || r["reenumerated"] != false || r["other_device"] == nil {
		t.Errorf("%v %v", r, err)
	}
}

// The plugin died while the port was off: the journal knows.
func TestUnfinishedCycleIsReported(t *testing.T) {
	p, s := newSim(t)
	if err := p.journal(map[string]any{"port_location": "3-1.4.2"}, "start", nil); err != nil {
		t.Fatal(err)
	}
	s.off[2] = true
	pl, err := call(p, "3-1.4", "plan", map[string]any{"port": 2.0, "allow_disconnected": true})
	if err != nil || pl["unfinished_cycle"] == nil {
		t.Errorf("%v %v", pl, err)
	}
	if err := p.journal(map[string]any{"port_location": "3-1.4.2"}, "done", nil); err != nil {
		t.Fatal(err)
	}
	if pl, err = call(p, "3-1.4", "plan", map[string]any{"port": 2.0, "allow_disconnected": true}); err != nil || pl["unfinished_cycle"] != nil {
		t.Errorf("after its end: %v %v", pl, err)
	}
}
