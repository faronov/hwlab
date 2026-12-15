// Package uhubctl parses the status listing of uhubctl
// (https://github.com/mvp/uhubctl, GPL-2.0; run as an external program, no
// code is copied) and builds its command lines. It does no I/O.
//
// The listing is uhubctl's documented text output, one block per hub:
//
//	Current status for hub 1-4.2 [0bda:5411, USB 2.10, 4 ports, ppps]
//	  Port 1: 0100 power
//	  Port 2: 0103 power enable connect [303a:1001]
//	  Port 3: 0503 power highspeed enable connect [0bda:5411, USB 2.10, 4 ports, ppps]
//
// After an action uhubctl prints each hub's block twice: "Current status
// for hub" before and "New status for hub" after; both are parsed, in order.
//
// The bracket of a hub carries its vid:pid, the description (absent with
// -N), the USB version, the port count and the power switching mode the hub
// declares in wHubCharacteristics: ppps (per-port), ganged or nops (none).
// A port's bracket is the attached device: its vid:pid and, without -N, its
// strings; an attached hub ends in the same "N ports, mode" tail.
package uhubctl

import (
	"bufio"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Power switching modes a hub declares.
const (
	SwitchPerPort = "ppps"
	SwitchGanged  = "ganged"
	SwitchNone    = "nops"
)

// Hub is one "Current status for hub" block.
type Hub struct {
	Location    string // uhubctl location, e.g. "5-3.4" (bus-port.port...)
	VIDPID      string // "0bda:5411"
	Description string // the hub's strings (empty with -N)
	USBVersion  string // "2.10"
	NPorts      int
	Switching   string // ppps, ganged or nops
	Ports       []Port
}

// Port is one port line of a hub.
type Port struct {
	Number int
	Status uint16
	// Flags are the words after the status ("power", "enable", "connect",
	// "highspeed", "5gbps", "U0", "Rx.Detect", "off", ...).
	Flags []string
	// Device is the bracket content (the attached device), "" when none.
	Device string
}

// PerPort reports whether the hub declares per-port power switching.
func (h Hub) PerPort() bool { return h.Switching == SwitchPerPort }

// USB3 reports whether the hub is the SuperSpeed half of a USB 3 hub.
func (h Hub) USB3() bool { return strings.HasPrefix(h.USBVersion, "3") }

// Port returns port n.
func (h Hub) Port(n int) (Port, bool) {
	for _, p := range h.Ports {
		if p.Number == n {
			return p, true
		}
	}
	return Port{}, false
}

// PortLocation is the location of the device attached to port n.
func (h Hub) PortLocation(n int) string {
	sep := "."
	if !strings.Contains(h.Location, "-") {
		sep = "-"
	}
	return h.Location + sep + strconv.Itoa(n)
}

func (p Port) has(flag string) bool {
	for _, f := range p.Flags {
		if f == flag {
			return true
		}
	}
	return false
}

// Powered reports the port power state uhubctl decoded ("power" vs "off").
func (p Port) Powered() bool { return p.has("power") }

// Connected reports whether a device is attached.
func (p Port) Connected() bool { return p.has("connect") }

// DeviceVIDPID is the vid:pid of the attached device, "" when none.
func (p Port) DeviceVIDPID() string {
	if m := vidpidRe.FindString(p.Device); m != "" && strings.HasPrefix(p.Device, m) {
		return m
	}
	return ""
}

// DeviceIsHub reports whether the attached device is itself a hub.
func (p Port) DeviceIsHub() bool { return hubTailRe.MatchString(p.Device) }

var (
	hubRe     = regexp.MustCompile(`^(?:Current|New) status for hub (\S+) \[(.*)\]\s*$`)
	portRe    = regexp.MustCompile(`^\s+Port (\d+): ([0-9a-fA-F]{4})(.*)$`)
	vidpidRe  = regexp.MustCompile(`^[0-9a-fA-F]{4}:[0-9a-fA-F]{4}`)
	hubTailRe = regexp.MustCompile(`USB (\d+\.\d+), (\d+) ports?, (ppps|ganged|nops)$`)
	locRe     = regexp.MustCompile(`^\d+(-\d+(\.\d+)*)?$`)
)

// ValidLocation reports whether s is a hub location uhubctl accepts with -l.
func ValidLocation(s string) bool { return locRe.MatchString(s) }

// Parse reads a status listing. Lines it does not recognize (uhubctl's
// messages before or after an action) are ignored.
func Parse(out string) ([]Hub, error) {
	var hubs []Hub
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if m := hubRe.FindStringSubmatch(line); m != nil {
			h, err := parseHub(m[1], m[2])
			if err != nil {
				return nil, err
			}
			hubs = append(hubs, h)
			continue
		}
		if m := portRe.FindStringSubmatch(line); m != nil {
			if len(hubs) == 0 {
				return nil, fmt.Errorf("uhubctl: port line before any hub: %q", line)
			}
			n, _ := strconv.Atoi(m[1])
			st, _ := strconv.ParseUint(m[2], 16, 16)
			p := Port{Number: n, Status: uint16(st)}
			rest := m[3]
			if i := strings.Index(rest, "["); i >= 0 {
				j := strings.LastIndex(rest, "]")
				if j < i {
					return nil, fmt.Errorf("uhubctl: unterminated device bracket: %q", line)
				}
				p.Device = strings.TrimSpace(rest[i+1 : j])
				rest = rest[:i]
			}
			p.Flags = strings.Fields(rest)
			h := &hubs[len(hubs)-1]
			h.Ports = append(h.Ports, p)
		}
	}
	return hubs, sc.Err()
}

func parseHub(loc, bracket string) (Hub, error) {
	h := Hub{Location: loc}
	vp := vidpidRe.FindString(bracket)
	if vp == "" {
		return h, fmt.Errorf("uhubctl: hub %s: no vid:pid in %q", loc, bracket)
	}
	h.VIDPID = strings.ToLower(vp)
	m := hubTailRe.FindStringSubmatch(bracket)
	if m == nil {
		return h, fmt.Errorf("uhubctl: hub %s: no USB version, port count and switching mode in %q", loc, bracket)
	}
	h.USBVersion, h.Switching = m[1], m[3]
	h.NPorts, _ = strconv.Atoi(m[2])
	desc := strings.TrimSpace(strings.TrimSuffix(bracket[len(vp):len(bracket)-len(m[0])], ","))
	h.Description = strings.TrimSpace(strings.TrimSuffix(desc, ","))
	if !ValidLocation(loc) {
		return h, fmt.Errorf("uhubctl: hub location %q not understood", loc)
	}
	return h, nil
}

// Find returns the hub at location.
func Find(hubs []Hub, location string) (Hub, bool) {
	for _, h := range hubs {
		if h.Location == location {
			return h, true
		}
	}
	return Hub{}, false
}

// StatusArgs lists the hubs (all, or the one at location with its USB 3
// companion), without asking the attached devices for their strings.
func StatusArgs(location string) []string {
	if location == "" {
		return []string{"-N"}
	}
	return []string{"-N", "-l", location}
}

// ActionArgs switches one port of the hub at location: action "off" or
// "on". Without -e uhubctl also switches the same port of the hub's USB 3
// companion, which a USB 3 hub needs to remove VBUS. Never -f: a hub that
// does not declare per-port switching is not switched.
func ActionArgs(location string, port int, action string) []string {
	return []string{"-N", "-l", location, "-p", strconv.Itoa(port), "-a", action}
}
