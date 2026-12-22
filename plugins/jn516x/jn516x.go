// Package jn516xplugin is the hwlab plugin for the serial bootloader of the
// NXP JN516x (JN5161, JN5164, JN5168, JN5169) over a UART: ZiGate-style
// coordinators, Xiaomi/Lumi modules and bare modules on a USB-UART adapter.
// It speaks the bootloader protocol natively (plugins/jn516x/jnbl); the NXP
// programmers, JennicModuleProgrammer and Python are not used.
//
// DISCOVERY. USB-UART bridges (CP210x, CH34x, FTDI, PL2303) are listed as
// candidates with tibsl's stable ids (<family>-<serial> or
// <family>-loc<USB port path>) without opening the port; the chip is only
// identified by an operation, and the last identity is cached in
// $HWLAB_HOME/cache/jn516x-identity.json. Optional: $HWLAB_HOME/jn516x.yaml
// (per-device bsl_entry, entry_circuit, baud; ignore list) and
// HWLAB_JN516X_PORTS=name=/dev/cu.usbserial-X[@baud][:entry[/circuit]].
//
// ENTRY. The JN516x starts its bootloader when SPI MISO is low as RESET_N is
// released. bsl_entry "dtr-rts" (default: DTR drives MISO, RTS drives
// RESET_N), "rts-dtr" (swapped) or "manual" (hold MISO low and reset by
// hand; manual_wait_ms keeps asking while you do). entry_circuit "direct"
// (default: an asserted line pulls its pin low), "inverted" (one inverting
// stage per line) or "crossed" (two-transistor auto-reset circuit). A
// bootloader left at a higher speed by an earlier session is found again.
//
// SAFETY. Reads never write. Erase, program and restore are CONFIRM methods
// with their own tokens and need a verified full backup of the same chip
// (chip id, factory MAC, flash size): FlashProgramming.backup reads the
// flash twice and, with NXP's flash programmer extension present, the EEPROM
// (PDM) twice. Program erases and rewrites only the 32 KiB sectors whose
// content changes and keeps every other byte; a whole-flash erase needs
// erase=chip and a second token. The EEPROM is only erased or rewritten by
// explicit requests with their own tokens. The index sector (factory MAC,
// customer MAC, customer settings: one-time programmable) is never erased;
// only mac_write programs the customer MAC word, once, with its own token.
//
// STATUS: see internal/status (entry "jn516x") and docs/hardware.md.
package jn516xplugin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/usb"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
	"github.com/faronov/hwlab/plugins/uart"
)

const (
	// PortsEnv lists ports: name=/dev/ttyUSB0[@baud][:entry[/circuit]].
	PortsEnv = "HWLAB_JN516X_PORTS"
	// SimEnv ("1") offers in-process SYNTHETIC chips.
	SimEnv = "HWLAB_JN516X_SIM"
	// SimID is a simulated JN5169 wired for dtr-rts/direct entry.
	SimID = "sim-jn5169"

	romBaud     = 38400
	defaultBaud = 1000000
)

// Entry is one port the plugin can open.
type Entry struct {
	ID     string
	Port   string
	Baud   int
	Wiring jnbl.Wiring
	Sim    *jnbl.Sim
	// Candidate marks a discovered USB-UART bridge; nothing was sent to it.
	Candidate  bool
	USB        string
	Serial     string
	Product    string
	Location   string
	AltPorts   []string
	Configured bool
}

// Conn is an open serial line to the chip.
type Conn struct {
	Link    jnbl.Link
	Lines   jnbl.Lines
	SetBaud func(int) error
	Close   func() error
}

// Lister enumerates ports.
type Lister func() []Entry

// Opener opens the line of an entry at 38400 Bd with both pins released.
type Opener func(e Entry, w jnbl.Wiring) (*Conn, error)

// Plugin implements pluginsdk.Plugin.
type Plugin struct {
	list  Lister
	open  Opener
	cache identityCache

	mu   sync.Mutex
	devs map[string]*device
}

var defaultWiring = jnbl.Wiring{Entry: jnbl.EntryDTRRTS, Circuit: jnbl.CircuitDirect}

// New returns the plugin for the host's configuration.
func New() *Plugin {
	var sims []Entry
	if os.Getenv(SimEnv) == "1" {
		s := jnbl.NewSim()
		s.Wiring = defaultWiring
		sims = append(sims, Entry{ID: SimID, Wiring: defaultWiring, Baud: defaultBaud, Sim: s})
	}
	list := func() []Entry {
		explicit := parsePorts(os.Getenv(PortsEnv))
		used := map[string]bool{}
		for _, e := range explicit {
			used[e.Port] = true
		}
		var found []Entry
		for _, e := range discover(usb.SerialPorts(usb.DefaultRoot, nil)) {
			if !used[e.Port] {
				found = append(found, e)
			}
		}
		cfg, _ := loadFileConfig()
		return append(cfg.apply(append(explicit, found...)), sims...)
	}
	return NewWith(list, defaultOpen)
}

// NewWith injects enumeration and opening (tests).
func NewWith(l Lister, o Opener) *Plugin {
	return &Plugin{list: l, open: o, devs: map[string]*device{}}
}

func validBaud(b int) bool { _, ok := jnbl.Bauds[b]; return ok }

// parseWiring reads "entry[/circuit]".
func parseWiring(s string, base jnbl.Wiring) (jnbl.Wiring, error) {
	en, circ, hasCirc := strings.Cut(s, "/")
	e, err := jnbl.ParseEntry(en)
	if err != nil {
		return base, err
	}
	w := jnbl.Wiring{Entry: e, Circuit: base.Circuit}
	if hasCirc {
		if w.Circuit, err = jnbl.ParseCircuit(circ); err != nil {
			return base, err
		}
	}
	return w, nil
}

// parsePorts reads PortsEnv; malformed entries are skipped.
func parsePorts(s string) []Entry {
	var out []Entry
	for _, item := range strings.Split(s, ",") {
		name, spec, ok := strings.Cut(strings.TrimSpace(item), "=")
		if !ok || name == "" || spec == "" {
			continue
		}
		e := Entry{ID: name, Baud: defaultBaud, Wiring: defaultWiring}
		if i := strings.LastIndex(spec, ":"); i > 0 {
			if w, err := parseWiring(spec[i+1:], defaultWiring); err == nil {
				e.Wiring, spec = w, spec[:i]
			}
		}
		path, baud, hasBaud := strings.Cut(spec, "@")
		if path == "" {
			continue
		}
		e.Port = path
		if hasBaud {
			b, err := strconv.Atoi(baud)
			if err != nil || !validBaud(b) {
				continue
			}
			e.Baud = b
		}
		out = append(out, e)
	}
	return out
}

// openSettle lets a freshly opened port settle before the first request.
const openSettle = 30 * time.Millisecond

func defaultOpen(e Entry, w jnbl.Wiring) (*Conn, error) {
	if e.Sim != nil {
		e.Sim.Reopen()
		return &Conn{Link: e.Sim, SetBaud: e.Sim.SetBaud, Close: func() error { return nil },
			Lines: func(dtr, rts bool) (bool, error) { return true, e.Sim.SetLines(dtr, rts) }}, nil
	}
	if !w.Entry.Wired() {
		w.Circuit = jnbl.CircuitDirect
	}
	dtr, rts := w.Idle()
	m := uart.DefaultMode()
	m.Baud = romBaud
	m.DTR, m.RTS = &dtr, &rts
	p, err := uart.OpenPort(e.Port, m)
	if err != nil {
		return nil, err
	}
	time.Sleep(openSettle)
	if err := p.ResetInput(); err != nil {
		return nil, errors.Join(err, p.Close())
	}
	setBaud := func(b int) error {
		mm := uart.DefaultMode()
		mm.Baud = b
		return p.SetMode(mm)
	}
	return &Conn{Link: p, Close: p.Close, SetBaud: setBaud, Lines: func(dtr, rts bool) (bool, error) { return uart.SetModemLines(p, dtr, rts) }}, nil
}

func caps(attrs map[string]string) []*pluginv1.Capability {
	ids := []string{pluginv1.CapTargetIdentify, pluginv1.CapFlashProgramming, pluginv1.CapMemoryAccess}
	out := make([]*pluginv1.Capability, len(ids))
	for i, id := range ids {
		out[i] = &pluginv1.Capability{Id: id, Version: 1, Attributes: attrs}
	}
	return out
}

func deviceCaps() []*pluginv1.Capability {
	return caps(map[string]string{
		"interface": "NXP JN516x serial bootloader (UART)", "backend": "native-go-jn516x-bootloader", "targets": "JN5169, JN5168/JN5164/JN5161",
		"memory_access": "read only (RAM, index sector)", "protected_region": "index sector (MACs, customer settings: one-time programmable, never erased); EEPROM only by explicit requests",
		"python_required": "no",
	})
}

// ListDevices implements pluginsdk.Plugin. It never opens a port.
func (p *Plugin) ListDevices(context.Context) ([]*pluginv1.Device, error) {
	var out []*pluginv1.Device
	known := p.cache.load()
	others := otherIdentities()
	for _, e := range p.list() {
		d := &pluginv1.Device{Id: e.ID, Capabilities: deviceCaps(), Transport: "serial"}
		props := map[string]string{"baud": strconv.Itoa(e.Baud), "bsl_entry": string(e.Wiring.Entry), "backend": "native-go-jn516x-bootloader", "probed": "false"}
		if e.Wiring.Entry.Wired() {
			props["entry_circuit"] = string(e.Wiring.Circuit)
		}
		if e.Sim != nil {
			d.Name, d.Transport = "Simulated JN5169 serial bootloader (SYNTHETIC)", "fake"
			props["synthetic"], props["validated"] = "true", "false"
		} else {
			d.Name = "NXP JN516x serial bootloader"
			props["port"] = e.Port
			if e.Candidate {
				d.Name = "USB-UART bridge, possible NXP JN516x bootloader (unprobed)"
				props["candidate"] = "true"
				props["usb"], props["usb_serial"], props["product"], props["usb_location"] = e.USB, e.Serial, e.Product, e.Location
				if len(e.AltPorts) > 0 {
					props["alt_ports"] = strings.Join(e.AltPorts, ",")
				}
				if !genericSerial(e.Serial) {
					d.Serial = e.Serial
				}
			}
			if e.Configured {
				props["configured"] = ConfigFile()
			}
			if o := others[e.ID]; o != "" {
				props["other_plugin_identified_chip"] = o
			}
		}
		if id, ok := known[e.ID]; ok {
			if e.Sim == nil {
				d.Name = id.Chip + " via NXP JN516x bootloader"
			}
			props["chip"], props["mac"], props["chip_id"] = id.Chip, id.MAC, id.ChipID
			// The chip's MAC selects the device (--device 00158d...).
			d.Serial = strings.ToLower(strings.ReplaceAll(id.MAC, ":", ""))
			props["flash_bytes"] = strconv.Itoa(id.FlashBytes)
			props["identified_utc"], props["identified_port"] = id.SeenUTC, id.Port
			props["identity_source"] = "cache of the last bootloader connection (listing does not touch the port)"
		}
		d.Properties = props
		out = append(out, d)
	}
	return out, nil
}

func (p *Plugin) find(id string) (Entry, error) {
	for _, e := range p.list() {
		if e.ID == id {
			return e, nil
		}
	}
	return Entry{}, status.Errorf(codes.NotFound, "jn516x device %q is not present: plug the adapter in (CP210x/CH34x/FTDI/PL2303 bridges are discovered), or list the port in %s as name=/dev/ttyUSB0[@baud][:manual|dtr-rts|rts-dtr[/direct|inverted|crossed]]", id, PortsEnv)
}

// options are the device-level settings.
type options struct {
	baud           int
	timeout        time.Duration
	wiring         jnbl.Wiring
	manualWait     time.Duration
	allowOtherChip bool
}

var deviceKeys = []string{"baud", "timeout_ms", "bsl_entry", "entry_circuit", "manual_wait_ms", "allow_other_chip"}

func parseOptions(base options, cfg map[string]any) (options, error) {
	o := base
	for k := range cfg {
		known := false
		for _, s := range deviceKeys {
			known = known || s == k
		}
		if !known {
			return o, fmt.Errorf("unknown setting %q (want %s)", k, strings.Join(deviceKeys, ", "))
		}
	}
	if v, ok, err := optNumber(cfg, "baud"); err != nil {
		return o, err
	} else if ok {
		if v != float64(int(v)) || !validBaud(int(v)) {
			return o, fmt.Errorf("baud %v: want 38400, 115200, 250000, 500000 or 1000000 (the bootloader divides 1 MHz)", v)
		}
		o.baud = int(v)
	}
	if v, ok, err := optNumber(cfg, "timeout_ms"); err != nil {
		return o, err
	} else if ok {
		if v < 100 || v > 60000 {
			return o, fmt.Errorf("timeout_ms %v: want 100..60000", v)
		}
		o.timeout = time.Duration(v) * time.Millisecond
	}
	if v, ok, err := optNumber(cfg, "manual_wait_ms"); err != nil {
		return o, err
	} else if ok {
		if v < 0 || v > 120000 {
			return o, fmt.Errorf("manual_wait_ms %v: want 0..120000", v)
		}
		o.manualWait = time.Duration(v) * time.Millisecond
	}
	for _, k := range []string{"bsl_entry", "entry_circuit"} {
		v, ok := cfg[k]
		if !ok || v == nil {
			continue
		}
		s, isStr := v.(string)
		if !isStr {
			return o, fmt.Errorf("%s: want a string, got %v", k, v)
		}
		var err error
		if k == "bsl_entry" {
			o.wiring.Entry, err = jnbl.ParseEntry(s)
		} else {
			o.wiring.Circuit, err = jnbl.ParseCircuit(s)
		}
		if err != nil {
			return o, err
		}
	}
	b, err := optBool(cfg, "allow_other_chip")
	if err != nil {
		return o, err
	}
	o.allowOtherChip = o.allowOtherChip || b
	return o, nil
}

func defaultOptions(e Entry) options {
	b := e.Baud
	if b == 0 {
		b = defaultBaud
	}
	w := e.Wiring
	if w.Entry == "" {
		w.Entry = defaultWiring.Entry
	}
	if w.Circuit == "" {
		w.Circuit = defaultWiring.Circuit
	}
	return options{baud: b, timeout: time.Second, wiring: w}
}

// device is a synchronized bootloader link.
type device struct {
	id    string
	entry Entry
	o     options

	mu       sync.Mutex
	cl       *jnbl.Client
	conn     *Conn
	chip     *jnbl.Chip
	linkBaud int
	atomic   bool
	// foundAt is the speed the bootloader first answered at (not 38400:
	// it was left at that speed by an earlier session).
	foundAt int
	waited  time.Duration
	// extSHA is the SHA-256 of the last flash programmer extension run.
	extSHA string
	// left is set once the chip was reset out of the bootloader.
	left bool
}

// syncTimeout bounds one chip id request while looking for the bootloader.
var syncTimeout = 300 * time.Millisecond

// manualPoll separates the rounds of manual_wait_ms.
var manualPoll = 200 * time.Millisecond

func (d *device) setHostBaud(b int) error {
	if d.conn.SetBaud == nil {
		if b != romBaud {
			return errors.New("this port cannot change its speed")
		}
		return nil
	}
	if err := d.conn.SetBaud(b); err != nil {
		return err
	}
	d.linkBaud = b
	time.Sleep(5 * time.Millisecond)
	return d.cl.Flush()
}

// findBootloader asks for the chip id at 38400 Bd first, then at the speeds
// an earlier session may have left the bootloader at; with manual_wait_ms it
// keeps asking until the user has reset the board into the bootloader.
func (d *device) findBootloader(ctx context.Context) error {
	speeds := []int{romBaud, romBaud}
	for _, b := range []int{d.o.baud, 1000000, 500000, 115200, 250000} {
		if b != romBaud && !containsInt(speeds, b) && (d.conn.SetBaud != nil) {
			speeds = append(speeds, b)
		}
	}
	t0 := time.Now()
	for {
		for _, b := range speeds {
			// A request at another speed leaves a real bootloader waiting
			// for the rest of a garbled message: after the first sweep ask
			// only at the speed a freshly reset one listens at.
			if err := d.setHostBaud(b); err != nil {
				return err
			}
			if _, _, err := d.cl.ChipID(syncTimeout); err == nil {
				d.foundAt, d.waited = b, time.Since(t0)
				return nil
			} else if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if time.Since(t0) >= d.o.manualWait {
			return jnbl.ErrTimeout
		}
		speeds = speeds[:1]
		if err := sleepCtx(ctx, manualPoll); err != nil {
			return err
		}
	}
}

func containsInt(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// switchBaud moves bootloader and host to b and checks the link.
func (d *device) switchBaud(b int) error {
	if b == d.linkBaud {
		return nil
	}
	if d.conn.SetBaud == nil {
		return fmt.Errorf("this port cannot change its speed; use baud=%d", romBaud)
	}
	old := d.linkBaud
	if err := d.cl.SetBaud(b); err != nil {
		return fmt.Errorf("SET_BAUD %d: %w", b, err)
	}
	if err := d.setHostBaud(b); err != nil {
		return err
	}
	if _, _, err := d.cl.ChipID(d.o.timeout); err == nil {
		return nil
	}
	_ = d.setHostBaud(old)
	return fmt.Errorf("no answer after switching to %d Bd: the USB-UART adapter may not support it, retry with baud=500000 or baud=115200", b)
}

// otherChipGuard refuses to drive the lines of a port where another
// bootloader plugin identified its own chip.
func (d *device) otherChipGuard() error {
	if s := otherIdentities()[d.id]; s != "" && !d.o.allowOtherChip {
		return status.Errorf(codes.FailedPrecondition, "%s: %s was identified behind this port; the JN516x line sequence would only reset it. Pass allow_other_chip=true if the board was changed", d.id, s)
	}
	return nil
}

func (p *Plugin) connect(ctx context.Context, e Entry, o options) (*device, error) {
	d := &device{id: e.ID, entry: e, o: o, linkBaud: romBaud}
	if o.wiring.Entry.Wired() && e.Sim == nil {
		if err := d.otherChipGuard(); err != nil {
			return nil, err
		}
	}
	c, err := p.open(e, o.wiring)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "open %s: %v", e.ID, err)
	}
	d.conn = c
	fail := func(err error) (*device, error) {
		_ = c.Close()
		return nil, err
	}
	d.cl = jnbl.New(c.Link)
	d.cl.Timeout = o.timeout
	d.cl.SetContext(ctx)
	defer d.cl.SetContext(context.Background())
	if o.wiring.Entry.Wired() {
		if d.atomic, err = o.wiring.Enter(ctx, c.Lines); err != nil {
			return fail(status.Errorf(codes.Unavailable, "%s: bootloader entry: %v", e.ID, err))
		}
	}
	if err := d.findBootloader(ctx); err != nil {
		if ctx.Err() != nil {
			return fail(wrap(err))
		}
		hint := "hold SPI MISO low, pulse RESET_N (or power-cycle), release MISO, then retry; pass manual_wait_ms=20000 to keep asking while you do it, or wire DTR/RTS (bsl_entry=dtr-rts)"
		if o.wiring.Entry.Wired() {
			line, other := "DTR", jnbl.EntryRTSDTR
			if o.wiring.Entry == jnbl.EntryRTSDTR {
				line, other = "RTS", jnbl.EntryDTRRTS
			}
			hint = fmt.Sprintf("the %s line sequence did not start the bootloader: check that %s reaches SPI MISO and the other line RESET_N (or try bsl_entry=%s, or another entry_circuit: direct, inverted, crossed), that TX/RX are crossed and that nothing else holds the port; or use bsl_entry=manual with manual_wait_ms", o.wiring, line, other)
		}
		return fail(status.Errorf(codes.Unavailable, "%s: no answer from the JN516x bootloader at 38400 Bd or the higher speeds: %s", e.ID, hint))
	}
	if d.chip, err = jnbl.Identify(d.cl, o.timeout); err != nil {
		return fail(status.Errorf(codes.Unavailable, "%s: identify: %v", e.ID, err))
	}
	if err := d.switchBaud(o.baud); err != nil {
		return fail(status.Errorf(codes.Unavailable, "%s: %v", e.ID, err))
	}
	p.cache.store(e.ID, d)
	return d, nil
}

func (d *device) close() error {
	// Without a reset line the next session finds the bootloader as this one
	// leaves it, so leave it at the speed it is asked at first.
	if !d.o.wiring.Entry.Wired() && !d.left && d.linkBaud != romBaud && d.cl != nil {
		_ = d.switchBaud(romBaud)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.conn.Close()
}

// OpenDevice implements pluginsdk.Plugin.
func (p *Plugin) OpenDevice(ctx context.Context, id string, cfg map[string]any) error {
	e, err := p.find(id)
	if err != nil {
		return err
	}
	o, err := parseOptions(defaultOptions(e), cfg)
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	d, err := p.connect(ctx, e, o)
	if err != nil {
		return err
	}
	p.mu.Lock()
	old := p.devs[id]
	p.devs[id] = d
	p.mu.Unlock()
	if old != nil {
		_ = old.close()
	}
	return nil
}

// CloseDevice implements pluginsdk.Plugin.
func (p *Plugin) CloseDevice(_ context.Context, id string) error {
	p.mu.Lock()
	d := p.devs[id]
	delete(p.devs, id)
	p.mu.Unlock()
	if d != nil {
		return d.close()
	}
	return nil
}

// lease returns the open device, or connects for a single call.
func (p *Plugin) lease(ctx context.Context, id string, args map[string]any) (*device, func(), error) {
	over := map[string]any{}
	for _, k := range deviceKeys {
		if v, ok := args[k]; ok {
			over[k] = v
		}
	}
	p.mu.Lock()
	d := p.devs[id]
	p.mu.Unlock()
	if d != nil {
		if len(over) > 0 {
			return nil, nil, status.Errorf(codes.InvalidArgument, "%s is open: set %s when opening it, not per call", id, strings.Join(deviceKeys, ", "))
		}
		if d.left {
			return nil, nil, status.Errorf(codes.FailedPrecondition, "%s left the bootloader (reset into the application): close and reopen the device", id)
		}
		return d, func() {}, nil
	}
	e, err := p.find(id)
	if err != nil {
		return nil, nil, err
	}
	o, err := parseOptions(defaultOptions(e), over)
	if err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	d, err = p.connect(ctx, e, o)
	if err != nil {
		return nil, nil, err
	}
	return d, func() { _ = d.close() }, nil
}

// StartCapture implements pluginsdk.Plugin; a bootloader link has no stream.
func (p *Plugin) StartCapture(context.Context, pluginsdk.CaptureRequest, *pluginsdk.Sink) (pluginsdk.Capture, *pluginsdk.CaptureStart, error) {
	return nil, nil, status.Error(codes.Unimplemented, "jn516x has no capture capability")
}
