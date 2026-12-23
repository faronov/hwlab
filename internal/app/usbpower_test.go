package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/faronov/hwlab/internal/device"
	"github.com/faronov/hwlab/internal/usb"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// A SYNTHETIC lab: hub 3-1.4 (switch usbhub/3-1.4) with a USB-Serial/JTAG
// chip on port 2 seen by three plugins, a hub on port 4 with a bridge
// behind it, and a chip on a root port.
func usbLab() ([]device.Device, usbTopology) {
	dev := func(id string, props map[string]string, caps ...string) device.Device {
		plug, local, _ := strings.Cut(id, "/")
		return device.Device{ID: id, PluginID: plug, LocalID: local, Properties: props, Capabilities: caps}
	}
	all := []device.Device{
		dev("usbhub/3-1.4", map[string]string{"usb_hub_location": "3-1.4"}, pluginv1.CapPowerSwitch),
		dev("esprom/usj-a", map[string]string{"usb_location": "3-1.4.2", "usb": "303a:1001"}, pluginv1.CapFlashProgramming),
		dev("espusbjtag/303a:1001:A", map[string]string{"usb_device": "3-1.4.2"}),
		dev("uart/cu.usbmodem1", map[string]string{"path": "/dev/cu.usbmodem1", "vid": "303a", "pid": "1001"}),
		dev("tibsl/bridge", map[string]string{"usb_location": "3-1.4.4.1"}),
		dev("uart/cu.usbserial-x", map[string]string{"path": "/dev/cu.usbserial-x"}),
		dev("esprom/usj-root", map[string]string{"usb_location": "3-6"}),
		dev("jlink/123456", map[string]string{}),
		dev("fake/debug0", nil),
	}
	all[7].Serial = "123456"
	t := usbTopology{
		devices: []usb.Device{
			{SysName: "3-1.4", VID: 0x0bda, PID: 0x5411},
			{SysName: "3-1.4.2", VID: 0x303a, PID: 0x1001, Serial: "AA:BB"},
			{SysName: "3-1.4.4", VID: 0x0bda, PID: 0x5411},
			{SysName: "3-1.4.4.1", VID: 0x10c4, PID: 0xea60},
			{SysName: "3-6", VID: 0x303a, PID: 0x1001},
			{SysName: "3-1.1", VID: 0x1366, PID: 0x0105, Serial: "000123456"},
		},
		ttyLoc: map[string]string{"/dev/cu.usbmodem1": "3-1.4.2", "/dev/tty.usbmodem1": "3-1.4.2", "/dev/cu.usbserial-x": "3-1.4.4.1"},
	}
	return all, t
}

func TestPlanUSBPortOneDeviceManyViews(t *testing.T) {
	all, topo := usbLab()
	pp, err := planUSBPort(all[1], all, topo)
	if err != nil {
		t.Fatal(err)
	}
	if len(pp.refusals) != 0 || pp.hub.ID != "usbhub/3-1.4" || pp.hubLoc != "3-1.4" || pp.port != 2 || pp.usbDev == nil || pp.usbDev.Serial != "AA:BB" {
		t.Fatalf("%+v", pp)
	}
	var ids []string
	for _, d := range pp.affected {
		ids = append(ids, d.ID)
	}
	if strings.Join(ids, ",") != "esprom/usj-a,espusbjtag/303a:1001:A,uart/cu.usbmodem1" {
		t.Fatalf("affected %v", ids)
	}
	if len(pp.ttys) != 1 || pp.ttys[0] != "/dev/cu.usbmodem1" {
		t.Fatalf("ttys %v", pp.ttys)
	}
	if loc, basis := locate(all[7], topo); loc != "3-1.1" || !strings.Contains(basis, "USB serial") {
		t.Fatalf("serial with leading zeros: %q %q", loc, basis)
	}
}

func TestPlanUSBPortRefusals(t *testing.T) {
	all, topo := usbLab()
	// A target behind a hub: the hub at 3-1.4.4 has no switch.
	pp, err := planUSBPort(all[4], all, topo)
	if err != nil || len(pp.refusals) == 0 || !strings.Contains(pp.refusals[0], "no PowerSwitch device controls hub 3-1.4.4") {
		t.Fatalf("%+v %v", pp, err)
	}
	// The port of that hub carries two devices and two registered ones.
	sw := all[0]
	sw.ID, sw.LocalID, sw.Properties = "usbhub/3-1", "3-1", map[string]string{"usb_hub_location": "3-1"}
	hubTarget := device.Device{ID: "x/hub", PluginID: "x", Properties: map[string]string{"usb_location": "3-1.4"}}
	pp, err = planUSBPort(hubTarget, append(all, sw, hubTarget), topo)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(pp.refusals, "\n")
	for _, want := range []string{"USB devices are attached at or below 3-1.4", "esprom/usj-a (at 3-1.4.2) shares port 3-1.4"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %s", want, joined)
		}
	}
	// A root port has no switch.
	pp, err = planUSBPort(all[6], all, topo)
	if err != nil || !strings.Contains(strings.Join(pp.refusals, ""), "root port") {
		t.Fatalf("%+v %v", pp, err)
	}
	// A device without a location that reports the port device's USB id.
	ghost := device.Device{ID: "telink/ghost", PluginID: "telink", Properties: map[string]string{"usb": "303a:1001"}}
	pp, err = planUSBPort(all[1], append(all, ghost), topo)
	if err != nil || !strings.Contains(strings.Join(pp.refusals, ""), "telink/ghost reports the same USB id") {
		t.Fatalf("%+v %v", pp, err)
	}
	if _, err := planUSBPort(all[0], all, topo); err == nil {
		t.Fatal("a power switch accepted as the target")
	}
	if _, err := planUSBPort(all[8], all, topo); err == nil {
		t.Fatal("a device without a USB location accepted")
	}
}

func TestSplitPort(t *testing.T) {
	for in, want := range map[string]string{"5-3.4.2": "5-3.4/2", "5-6": "5/6", "3-1": "3/1"} {
		h, p, ok := splitPort(in)
		if !ok || h+"/"+string(rune('0'+p)) != want {
			t.Errorf("%s: %s %d %v", in, h, p, ok)
		}
	}
	if _, _, ok := splitPort("5"); ok {
		t.Error("bus accepted as a port")
	}
}

func TestPlanUSBPortChecksTTYAliasesToo(t *testing.T) {
	all, topo := usbLab()
	pp, err := planUSBPort(all[1], all, topo)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(pp.nodes, ",") != "/dev/cu.usbmodem1,/dev/tty.usbmodem1" || strings.Join(pp.ttys, ",") != "/dev/cu.usbmodem1" {
		t.Fatalf("nodes %v ttys %v", pp.nodes, pp.ttys)
	}
	var asked []string
	defer func(f func([]string) ([]string, error)) { ttyOpenBy = f }(ttyOpenBy)
	ttyOpenBy = func(n []string) ([]string, error) {
		asked = n
		for _, x := range n {
			if x == "/dev/tty.usbmodem1" {
				return []string{"screen (pid 42)"}, nil
			}
		}
		return nil, nil
	}
	pp.checkOpenNodes(false)
	if len(asked) != 2 || len(pp.refusals) != 1 || !strings.Contains(pp.refusals[0], "screen (pid 42)") {
		t.Fatalf("asked %v refusals %v", asked, pp.refusals)
	}
}

func TestOpenCheckFailureRefusesUnlessAccepted(t *testing.T) {
	all, topo := usbLab()
	defer func(f func([]string) ([]string, error)) { ttyOpenBy = f }(ttyOpenBy)
	ttyOpenBy = func([]string) ([]string, error) { return nil, errors.New("lsof not found") }
	pp, _ := planUSBPort(all[1], all, topo)
	pp.checkOpenNodes(false)
	if len(pp.refusals) != 1 || !strings.Contains(pp.refusals[0], argUncheckedNodes) {
		t.Fatalf("%v", pp.refusals)
	}
	pp, _ = planUSBPort(all[1], all, topo)
	pp.checkOpenNodes(true)
	if len(pp.refusals) != 0 || !strings.HasPrefix(pp.view["serial_nodes_open_by"].(string), "unknown") {
		t.Fatalf("%v %v", pp.refusals, pp.view["serial_nodes_open_by"])
	}
}

func TestLsofErrorsAreNotNothingOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script stand-in for lsof")
	}
	dir := t.TempDir()
	node := filepath.Join(dir, "node")
	if err := os.WriteFile(node, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fake := func(script string) {
		p := filepath.Join(dir, "lsof")
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		lsofPath = func() (string, error) { return p, nil }
	}
	defer func(f func() (string, error)) { lsofPath = f }(lsofPath)
	fake("exit 1")
	if open, err := lsofOpenBy([]string{node, filepath.Join(dir, "missing")}); err != nil || len(open) != 0 {
		t.Fatalf("nothing open: %v %v", open, err)
	}
	fake("echo 'lsof: status error on node' >&2; exit 1")
	if _, err := lsofOpenBy([]string{node}); err == nil {
		t.Fatal("an lsof error was taken as nothing open")
	}
	fake("printf 'p42\\ncscreen\\nf3\\n'; exit 1")
	if open, err := lsofOpenBy([]string{node}); err != nil || len(open) != 1 || open[0] != "screen (pid 42)" {
		t.Fatalf("%v %v", open, err)
	}
	lsofPath = func() (string, error) { return "", errors.New("lsof not found") }
	if _, err := lsofOpenBy([]string{node}); err == nil {
		t.Fatal("a missing lsof was taken as nothing open")
	}
}

// lsof exits 1 when any named file is not open, also while it lists the
// holders of the others: one held node out of two must be reported as open.
func TestLsofOneOfTwoNodesHeld(t *testing.T) {
	if _, err := lsofPath(); err != nil {
		t.Skip("no lsof on this host")
	}
	dir := t.TempDir()
	held, free := filepath.Join(dir, "cu.x"), filepath.Join(dir, "tty.x")
	for _, p := range []string{held, free} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Open(held)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	open, err := lsofOpenBy([]string{held, free})
	if err != nil || len(open) == 0 || !strings.Contains(strings.Join(open, " "), fmt.Sprintf("pid %d", os.Getpid())) {
		t.Fatalf("open %v err %v", open, err)
	}
	if open, err := lsofOpenBy([]string{free}); err != nil || len(open) != 0 {
		t.Fatalf("free node: %v %v", open, err)
	}
}

func TestOpenHoldersRefuseEvenWithTheOverride(t *testing.T) {
	all, topo := usbLab()
	defer func(f func([]string) ([]string, error)) { ttyOpenBy = f }(ttyOpenBy)
	ttyOpenBy = func([]string) ([]string, error) {
		return []string{"screen (pid 42)"}, errors.New("lsof: partial failure")
	}
	pp, _ := planUSBPort(all[1], all, topo)
	pp.checkOpenNodes(true)
	if len(pp.refusals) != 1 || !strings.Contains(pp.refusals[0], "stop that session first") {
		t.Fatalf("%v", pp.refusals)
	}
}

func TestCallerExpectationsAreChecked(t *testing.T) {
	u := &usb.Device{VID: 0x303a, PID: 0x1001, Serial: "AA:BB"}
	args := map[string]any{}
	if r := checkExpected(args, u); len(r) != 0 || args["expect_usb"] != "303a:1001" || args["expect_serial"] != "AA:BB" {
		t.Fatalf("%v %v", r, args)
	}
	args = map[string]any{"expect_usb": "10c4:ea60", "expect_serial": "aa_bb"}
	r := checkExpected(args, u)
	if len(r) != 1 || !strings.Contains(r[0], "not the expected 10c4:ea60") || args["expect_usb"] != "10c4:ea60" {
		t.Fatalf("%v %v", r, args)
	}
	args = map[string]any{"expect_serial": "CC:DD"}
	if r := checkExpected(args, u); len(r) != 1 || !strings.Contains(r[0], `not the expected "CC:DD"`) {
		t.Fatalf("%v", r)
	}
}

func TestCoreArgumentsAreReserved(t *testing.T) {
	if err := ValidateArgs(map[string]any{pluginv1.ArgCoreChecked: "usb-power-cycle"}); err == nil {
		t.Fatal("a caller set a core-only argument")
	}
	// The schema-aware path used by prepareArgs must refuse it too.
	schema := `{"type":"object","properties":{"` + pluginv1.ArgCoreChecked + `":{"type":"string"}}}`
	if err := ValidateArgsWithSchema(schema, map[string]any{pluginv1.ArgCoreChecked: "usb-power-cycle"}); err == nil {
		t.Fatal("ValidateArgsWithSchema accepted a core-only argument")
	}
}
