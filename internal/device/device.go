// Package device defines the vendor-neutral device model aggregated from all
// plugins.
package device

import (
	"sort"
	"strings"

	"github.com/faronov/hwlab/internal/apperr"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// Device is a physical or virtual instrument reported by a plugin.
type Device struct {
	// ID is globally unique: "<plugin>/<local id>".
	ID           string            `json:"id"`
	PluginID     string            `json:"plugin"`
	LocalID      string            `json:"local_id"`
	Name         string            `json:"name"`
	Serial       string            `json:"serial,omitempty"`
	Transport    string            `json:"transport,omitempty"`
	Capabilities []string          `json:"capabilities"`
	Properties   map[string]string `json:"properties,omitempty"`
	// LastSeen is history: the chip an earlier operation found behind the
	// device.
	LastSeen *LastSeen `json:"last_seen,omitempty"`
	// Expect is the last_seen identity the device was selected by (see Find).
	Expect string `json:"-"`
}

// LastSeen describes a chip read at an earlier time.
type LastSeen struct {
	Identity string            `json:"identity"`
	Chip     string            `json:"chip,omitempty"`
	Time     string            `json:"time"`
	Port     string            `json:"port,omitempty"`
	Details  map[string]string `json:"details,omitempty"`
}

// FromProto converts a plugin device.
func FromProto(pluginID string, d *pluginv1.Device) Device {
	caps := make([]string, 0, len(d.GetCapabilities()))
	for _, c := range d.GetCapabilities() {
		caps = append(caps, c.GetId())
	}
	sort.Strings(caps)
	out := Device{
		ID: pluginID + "/" + d.GetId(), PluginID: pluginID, LocalID: d.GetId(),
		Name: d.GetName(), Serial: d.GetSerial(), Transport: d.GetTransport(),
		Capabilities: caps, Properties: d.GetProperties(),
	}
	if l := d.GetLastSeen(); l != nil {
		out.LastSeen = &LastSeen{Identity: l.GetIdentity(), Chip: l.GetChip(), Time: l.GetTime(), Port: l.GetPort(), Details: l.GetDetails()}
	}
	return out
}

// Has reports whether the device has capability id.
func (d Device) Has(id string) bool {
	for _, c := range d.Capabilities {
		if c == id {
			return true
		}
	}
	return false
}

// Select picks a device of one plugin. An empty selector matches only when
// exactly one device is present; otherwise see Find.
func Select(devs []Device, pluginID, selector string) (Device, error) {
	var cands []Device
	for _, d := range devs {
		if d.PluginID == pluginID {
			cands = append(cands, d)
		}
	}
	if selector != "" {
		return Find(cands, selector)
	}
	switch len(cands) {
	case 1:
		return cands[0], nil
	case 0:
		return Device{}, apperr.Newf(apperr.NotFound, "plugin %q reports no devices", pluginID)
	}
	return Device{}, apperr.Newf(apperr.Ambiguous, "plugin %q has %d devices (%s): specify one with `device:`", pluginID, len(cands), ids(cands))
}

// Find returns the one device that selector names: by its full id, else by
// local id, serial or name. Several matches are an error, never a choice.
//
// The identity of a chip that was seen behind a device earlier (last_seen)
// also finds the device when nothing else matches, but only as a guess about
// where that chip is: Expect is set, and the plugin has to find the chip there
// before it acts.
func Find(devs []Device, selector string) (Device, error) {
	var full, direct, seen []Device
	identity := pluginv1.NormalizeIdentity(selector)
	for _, d := range devs {
		switch {
		case d.ID == selector:
			full = append(full, d)
		case d.LocalID == selector || d.Name == selector || (d.Serial != "" && d.Serial == selector):
			direct = append(direct, d)
		case d.LastSeen != nil && identity != "" && pluginv1.NormalizeIdentity(d.LastSeen.Identity) == identity:
			d.Expect = d.LastSeen.Identity
			seen = append(seen, d)
		}
	}
	for _, m := range [][]Device{full, direct, seen} {
		switch len(m) {
		case 0:
		case 1:
			return m[0], nil
		default:
			return Device{}, apperr.Newf(apperr.Ambiguous, "%q matches %d devices (%s): select one by its id", selector, len(m), ids(m))
		}
	}
	return Device{}, apperr.Newf(apperr.NotFound, "device %q not found", selector)
}

// RequireLive refuses a device that was found only by a last_seen identity,
// for uses where no plugin compares it with the connected chip.
func (d Device) RequireLive(use string) error {
	if d.Expect == "" {
		return nil
	}
	return apperr.Newf(apperr.PreconditionFailed, "chip %s was last seen behind %s (%s), which may have changed; %s cannot check that: select the device by its id", d.Expect, d.ID, d.LastSeen.Time, use)
}

func ids(devs []Device) string {
	out := make([]string, len(devs))
	seen := map[string]bool{}
	for i, d := range devs {
		out[i] = d.ID
		if seen[d.ID] {
			return strings.Join(out[:i], ", ") + "; the plugin reports the same id for several of them: unplug the others"
		}
		seen[d.ID] = true
	}
	return strings.Join(out, ", ")
}
