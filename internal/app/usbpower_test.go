package app

import (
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
