package uhubctl

import (
	"reflect"
	"testing"
)

// listing is uhubctl 2.6.0 -N output of a USB 3 hub (both halves) behind a
// USB 2 hub, with a port switched off. Locations are synthetic.
const listing = `Current status for hub 0-2.4 [0bda:0411, USB 3.20, 4 ports, ppps]
  Port 1: 02a0 power 5gbps Rx.Detect
  Port 2: 02a0 power 5gbps Rx.Detect
Current status for hub 3-1.4 [0bda:5411, USB 2.10, 4 ports, ppps]
  Port 1: 0103 power enable connect [10c4:ea60]
  Port 2: 0103 power enable connect [303a:1001]
  Port 3: 0000 off
  Port 4: 0503 power highspeed enable connect [0bda:5411, USB 2.10, 4 ports, ppps]
Current status for hub 3-2 [05e3:0608 GenesysLogic USB2.0 Hub, USB 2.00, 4 ports, ganged]
  Port 1: 0100 power
Sent power off request
`

func TestParse(t *testing.T) {
	hubs, err := Parse(listing)
	if err != nil {
		t.Fatal(err)
	}
	if len(hubs) != 3 {
		t.Fatalf("%d hubs", len(hubs))
	}
	h, ok := Find(hubs, "3-1.4")
	if !ok || h.VIDPID != "0bda:5411" || h.USBVersion != "2.10" || h.NPorts != 4 || !h.PerPort() || h.USB3() || h.Description != "" {
		t.Fatalf("%+v", h)
	}
	p, _ := h.Port(2)
	if !p.Powered() || !p.Connected() || p.DeviceVIDPID() != "303a:1001" || p.DeviceIsHub() || p.Status != 0x0103 || h.PortLocation(2) != "3-1.4.2" {
		t.Fatalf("%+v", p)
	}
	if p, _ := h.Port(3); p.Powered() || p.Connected() || p.Device != "" || !reflect.DeepEqual(p.Flags, []string{"off"}) {
		t.Fatalf("%+v", p)
	}
	if p, _ := h.Port(4); !p.DeviceIsHub() || p.DeviceVIDPID() != "0bda:5411" {
		t.Fatalf("%+v", p)
	}
	if !hubs[0].USB3() {
		t.Fatalf("%+v", hubs[0])
	}
	g, _ := Find(hubs, "3-2")
	if g.PerPort() || g.Switching != SwitchGanged || g.Description != "GenesysLogic USB2.0 Hub" {
		t.Fatalf("%+v", g)
	}
	if (Hub{Location: "3"}).PortLocation(1) != "3-1" {
		t.Fatal("root hub port location")
	}
}

// actionOut is uhubctl 2.6.0 output of "-l 3-1.4 -p 2 -a off": every hub
// block before ("Current") and after ("New") the switch.
const actionOut = `Current status for hub 0-2.4 [0bda:0411, USB 3.20, 4 ports, ppps]
  Port 2: 02a0 power 5gbps Rx.Detect
Sent power off request
New status for hub 0-2.4 [0bda:0411, USB 3.20, 4 ports, ppps]
  Port 2: 00a0 off
Current status for hub 3-1.4 [0bda:5411, USB 2.10, 4 ports, ppps]
  Port 2: 0103 power enable connect [303a:1001]
Sent power off request
New status for hub 3-1.4 [0bda:5411, USB 2.10, 4 ports, ppps]
  Port 2: 0000 off
`

func TestParseActionOutput(t *testing.T) {
	hubs, err := Parse(actionOut)
	if err != nil || len(hubs) != 4 {
		t.Fatalf("%v %v", hubs, err)
	}
	before, _ := hubs[2].Port(2)
	after, _ := hubs[3].Port(2)
	if hubs[3].Location != "3-1.4" || !before.Powered() || after.Powered() || len(hubs[3].Ports) != 1 {
		t.Fatalf("%+v", hubs)
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	if _, err := Parse("  Port 1: 0100 power\n"); err == nil {
		t.Fatal("port before hub accepted")
	}
	if _, err := Parse("Current status for hub 1-1 [0bda:5411]\n"); err == nil {
		t.Fatal("hub without switching mode accepted")
	}
	if ValidLocation("1-1;rm") || !ValidLocation("5-3.4") || !ValidLocation("3") {
		t.Fatal("ValidLocation")
	}
}

func TestArgs(t *testing.T) {
	if got := ActionArgs("3-1.4", 2, "off"); !reflect.DeepEqual(got, []string{"-N", "-l", "3-1.4", "-p", "2", "-a", "off"}) {
		t.Fatal(got)
	}
	if got := StatusArgs(""); !reflect.DeepEqual(got, []string{"-N"}) {
		t.Fatal(got)
	}
}
