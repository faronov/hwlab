package jn516xplugin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/faronov/hwlab/internal/usb"
	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
)

// USB-UART bridge families a JN516x module is commonly attached with. The
// family names and ids match tibsl's and esprom's, so the plugins name a
// port alike (and see each other's identifications).
var bridges = []struct {
	vid, pid uint16
	family   string
}{
	{0x10c4, 0xea60, "cp210x"}, {0x10c4, 0xea70, "cp210x"},
	{0x1a86, 0x7523, "ch34x"}, {0x1a86, 0x55d4, "ch34x"}, {0x1a86, 0x55d3, "ch34x"},
	{0x0403, 0x6001, "ftdi"}, {0x0403, 0x6010, "ftdi"}, {0x0403, 0x6014, "ftdi"}, {0x0403, 0x6015, "ftdi"},
	{0x067b, 0x2303, "pl2303"}, {0x067b, 0x23a3, "pl2303"},
}

func bridgeFamily(p usb.SerialPort) (string, bool) {
	for _, b := range bridges {
		if b.vid == p.VID && b.pid == p.PID {
			return b.family, true
		}
	}
	return "", false
}

// genericSerial reports serial numbers that do not identify a unit: empty,
// short (CP2102 clones ship "0001") or one repeated character.
func genericSerial(s string) bool {
	if len(s) < 6 {
		return true
	}
	return strings.Count(s, s[:1]) == len(s)
}

// ttyRank prefers the vendor-neutral node when a driver publishes two
// (macOS: cu.usbserial-0001 and the SiLabs VCP's cu.SLAB_USBtoUART).
func ttyRank(p string) int {
	b := filepath.Base(p)
	switch {
	case strings.HasPrefix(b, "cu.usbserial"), strings.HasPrefix(b, "cu.usbmodem"), strings.HasPrefix(b, "ttyUSB"), strings.HasPrefix(b, "ttyACM"):
		return 0
	case strings.HasPrefix(b, "cu."):
		return 1
	}
	return 2
}

func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '.', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// discover turns the USB serial ports into candidates with stable ids:
// <family>-<serial> when the USB serial number identifies the unit, else
// <family>-loc<port path>. Only the IORegistry or sysfs is read: no port is
// opened, no line is touched.
func discover(ports []usb.SerialPort) []Entry {
	type key struct {
		loc   string
		iface int
	}
	groups := map[key][]usb.SerialPort{}
	var order []key
	for _, p := range ports {
		if _, ok := bridgeFamily(p); !ok {
			continue
		}
		k := key{p.Location, p.Interface}
		if _, seen := groups[k]; !seen {
			order = append(order, k)
		}
		groups[k] = append(groups[k], p)
	}
	serials := map[string]int{}
	ifaces := map[string]int{}
	for _, k := range order {
		p := groups[k][0]
		serials[fmt.Sprintf("%04x:%04x:%s", p.VID, p.PID, p.Serial)]++
		ifaces[k.loc]++
	}
	var out []Entry
	for _, k := range order {
		g := groups[k]
		sort.SliceStable(g, func(i, j int) bool {
			if ttyRank(g[i].TTY) != ttyRank(g[j].TTY) {
				return ttyRank(g[i].TTY) < ttyRank(g[j].TTY)
			}
			return g[i].TTY < g[j].TTY
		})
		p := g[0]
		fam, _ := bridgeFamily(p)
		id := fam + "-loc" + p.Location
		if !genericSerial(p.Serial) && serials[fmt.Sprintf("%04x:%04x:%s", p.VID, p.PID, p.Serial)] == ifaces[k.loc] {
			id = fam + "-" + sanitize(p.Serial)
		}
		if ifaces[k.loc] > 1 && p.Interface >= 0 {
			id += fmt.Sprintf("-if%d", p.Interface)
		}
		e := Entry{ID: id, Port: p.TTY, Baud: defaultBaud, Wiring: defaultWiring, Candidate: true,
			USB: fmt.Sprintf("%04x:%04x", p.VID, p.PID), Serial: p.Serial, Product: p.Product, Location: p.Location}
		for _, a := range g[1:] {
			e.AltPorts = append(e.AltPorts, a.TTY)
		}
		out = append(out, e)
	}
	return out
}

// fileConfig is the optional $HWLAB_HOME/jn516x.yaml:
//
//	devices:
//	  cp210x-loc20-7.2: {bsl_entry: dtr-rts, entry_circuit: direct, baud: 1000000}
//	ignore: [ch34x-loc20-7.4.4]
type fileConfig struct {
	Devices map[string]struct {
		BSLEntry     string `yaml:"bsl_entry"`
		EntryCircuit string `yaml:"entry_circuit"`
		Baud         int    `yaml:"baud"`
	} `yaml:"devices"`
	Ignore []string `yaml:"ignore"`
}

func hwlabHome() string {
	if h := os.Getenv("HWLAB_HOME"); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".hwlab")
}

// ConfigFile is the optional per-device configuration below HWLAB_HOME.
func ConfigFile() string { return filepath.Join(hwlabHome(), "jn516x.yaml") }

// ExtensionDir holds NXP's flash programmer extensions
// (FlashProgrammerExtension_JN5169.bin, ..._JN5168.bin) for EEPROM access
// and index-sector writes. They are NXP binaries and are not distributed
// with hwlab.
func ExtensionDir() string { return filepath.Join(hwlabHome(), "jn516x") }

func loadFileConfig() (fileConfig, error) {
	var c fileConfig
	b, err := os.ReadFile(ConfigFile())
	if err != nil {
		if os.IsNotExist(err) {
			return c, nil
		}
		return c, err
	}
	if err := yaml.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", ConfigFile(), err)
	}
	return c, nil
}

// apply sets per-device overrides and drops ignored entries.
func (c fileConfig) apply(es []Entry) []Entry {
	ignore := map[string]bool{}
	for _, id := range c.Ignore {
		ignore[id] = true
	}
	var out []Entry
	for _, e := range es {
		if ignore[e.ID] {
			continue
		}
		if d, ok := c.Devices[e.ID]; ok {
			if en, err := jnbl.ParseEntry(d.BSLEntry); err == nil {
				e.Wiring.Entry = en
			}
			if ci, err := jnbl.ParseCircuit(d.EntryCircuit); err == nil {
				e.Wiring.Circuit = ci
			}
			if validBaud(d.Baud) {
				e.Baud = d.Baud
			}
			e.Configured = true
		}
		out = append(out, e)
	}
	return out
}

// identity is what the last successful connection learned about the chip
// behind a stable id, so device_list can show it without touching the port.
type identity struct {
	Chip       string `json:"chip"`
	MAC        string `json:"mac"`
	ChipID     string `json:"chip_id"`
	FlashBytes int    `json:"flash_bytes"`
	Port       string `json:"port"`
	Entry      string `json:"bsl_entry"`
	SeenUTC    string `json:"identified_utc"`
}

type identityCache struct {
	mu sync.Mutex
}

func cacheFile() string { return filepath.Join(hwlabHome(), "cache", "jn516x-identity.json") }

func (c *identityCache) load() map[string]identity {
	c.mu.Lock()
	defer c.mu.Unlock()
	return readCache()
}

func readCache() map[string]identity {
	m := map[string]identity{}
	if b, err := os.ReadFile(cacheFile()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func (c *identityCache) store(id string, d *device) {
	if d.chip.FlashBytes == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	m := readCache()
	mac := ""
	if ids := d.chip.Identities(); len(ids) > 0 {
		mac = ids[0]
	}
	m[id] = identity{Chip: d.chip.Name, MAC: mac, ChipID: hex32(d.chip.ChipID), FlashBytes: d.chip.FlashBytes,
		Port: d.entry.Port, Entry: d.o.wiring.String(), SeenUTC: time.Now().UTC().Format(time.RFC3339)}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return
	}
	path := cacheFile()
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	tmp := path + ".new"
	if os.WriteFile(tmp, append(b, '\n'), 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

// otherIdentities reads the identity caches of the other serial bootloader
// plugins (tibsl, esprom): a port where they found their chip carries no
// JN516x, and the JN516x line sequence would only reset that chip.
func otherIdentities() map[string]string {
	out := map[string]string{}
	for _, plug := range []string{"tibsl", "esprom"} {
		b, err := os.ReadFile(filepath.Join(hwlabHome(), "cache", plug+"-identity.json"))
		if err != nil {
			continue
		}
		var m map[string]struct {
			Chip string `json:"chip"`
			Seen string `json:"identified_utc"`
		}
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		for id, v := range m {
			if v.Chip != "" && out[id] == "" {
				out[id] = fmt.Sprintf("%s (%s, %s)", v.Chip, plug, v.Seen)
			}
		}
	}
	return out
}
