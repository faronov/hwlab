// Package usbhubplugin is the usbhub plugin: per-port power switching of
// USB hubs (ADR 0043, the USB provider of ADR 0033's PowerSwitch). Each
// hub uhubctl can talk to is one device; PowerSwitch.power_cycle switches
// one port off and on again so that a hung USB device restarts from power,
// and refuses a hub that does not declare per-port power switching or a
// port that carries more than the one expected device.
//
// The switching itself is done by uhubctl (an external program, GPL-2.0,
// not linked or copied); the attached devices are identified passively from
// the IORegistry (macOS) or sysfs (Linux) through internal/usb.
package usbhubplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/usb"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/usbhub/uhubctl"
)

const (
	// EnvUhubctl names the uhubctl executable (default: PATH, then the
	// Homebrew and system locations).
	EnvUhubctl = "HWLAB_UHUBCTL"

	tokCycle = "power-cycle-usb-port"
	keyAllow = "allow_power_cycle"

	defaultOffMs    = 3000
	minOffMs        = 500
	maxOffMs        = 30000
	defaultSettleMs = 10000
	maxSettleMs     = 60000
	onAttempts      = 3
	pollEvery       = 200 * time.Millisecond
	runTimeout      = 30 * time.Second

	railNote = "the hub reports the state of its port power switch only; VBUS was not measured (ADR 0033), so a hub that declares per-port switching but does not cut VBUS looks the same"
)

// Runner runs uhubctl with args and returns its combined output.
type Runner func(ctx context.Context, args ...string) (string, error)

// Scanner lists the attached USB devices (passive).
type Scanner func() []usb.Device

// Plugin implements pluginsdk.Plugin.
type Plugin struct {
	run   Runner
	scan  Scanner
	sleep func(time.Duration)
	tool  string // uhubctl path for the device properties

	mu   sync.Mutex
	open map[string]bool // device id -> allow_power_cycle

	jmu sync.Mutex

	// cycle is held from switching a port off until it is on again.
	cycle   sync.Mutex
	leftOff error // the last cycle could not confirm that the port is on again
}

// New returns the plugin for this host's uhubctl.
func New() *Plugin {
	path := findUhubctl()
	var run Runner
	if path != "" {
		run = func(ctx context.Context, args ...string) (string, error) {
			ctx, cancel := context.WithTimeout(ctx, runTimeout)
			defer cancel()
			out, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
			if err != nil {
				return string(out), fmt.Errorf("uhubctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
			}
			return string(out), nil
		}
	}
	return NewWith(run, func() []usb.Device { return usb.Scan(usb.DefaultRoot, nil) }, time.Sleep, path)
}

// NewWith injects uhubctl, the USB scan and the clock (tests). A nil run
// means uhubctl is not installed: no hubs are listed.
func NewWith(run Runner, scan Scanner, sleep func(time.Duration), tool string) *Plugin {
	return &Plugin{run: run, scan: scan, sleep: sleep, tool: tool, open: map[string]bool{}}
}

func findUhubctl() string {
	if p := os.Getenv(EnvUhubctl); p != "" {
		return p
	}
	if p, err := exec.LookPath("uhubctl"); err == nil {
		return p
	}
	for _, p := range []string{"/opt/homebrew/bin/uhubctl", "/usr/local/bin/uhubctl", "/usr/sbin/uhubctl", "/usr/bin/uhubctl"} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func hwlabHome() string {
	if h := os.Getenv("HWLAB_HOME"); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".hwlab")
}

func journalPath() string { return filepath.Join(hwlabHome(), "artifacts", "usbhub", "journal.jsonl") }

func spec(d pluginv1.Danger, name, desc, schema string) *pluginv1.MethodSpec {
	return &pluginv1.MethodSpec{Capability: pluginv1.CapPowerSwitch, Name: name, Description: desc, Danger: d, ArgsSchemaJson: schema}
}

const portProps = `"port":{"type":"number","description":"hub port number (1..ports)"},` +
	`"expect_usb":{"type":"string","description":"vid:pid the device on the port must have"},` +
	`"expect_serial":{"type":"string","description":"USB serial the device on the port must have"},` +
	`"allow_disconnected":{"type":"boolean","description":"permit a port with no enumerated device (its identity cannot be checked)"},` +
	`"` + argReenumerateOnly + `":{"type":"boolean","description":"accept a hub that is known to keep 5 V on: the device only enumerates again, it is not power-cycled"}`

// Info implements pluginsdk.Plugin.
func (p *Plugin) Info() *pluginv1.PluginInfo {
	safe, confirm := pluginv1.Danger_DANGER_SAFE, pluginv1.Danger_DANGER_CONFIRM
	return &pluginv1.PluginInfo{
		Id: "usbhub", Name: "USB hub per-port power switching (uhubctl)", Vendor: "hwlab", Version: "0.1.0",
		Capabilities:        caps(),
		DangerousConfigKeys: []string{keyAllow},
		Methods: []*pluginv1.MethodSpec{
			spec(safe, "status", "the hub's declared power switching (ppps = per port, ganged, nops) and every port's power/connect state with the attached USB device (vid:pid, product, serial, location). Read only: uhubctl -N status, no device is opened",
				`{"type":"object","properties":{"port":{"type":"number"}}}`),
			spec(safe, "plan", "what power_cycle of port would do and whether it would be refused: hub switching mode, USB 3 companion hub, the device(s) on the port and the expected identity. Switches nothing",
				`{"type":"object","required":["port"],"properties":{`+portProps+`}}`),
			spec(confirm, "power_cycle", "switch one hub port off for off_ms (default 3000, 500..30000) and on again (uhubctl -a off/on; the same port of the hub's USB 3 companion follows), then wait up to settle_ms (default 10000) for the device to enumerate again. Refused unless the hub declares per-port power switching (ppps), exactly one USB device is on the port (no hub below it) and it matches expect_usb/expect_serial. Needs config "+keyAllow+"=true and confirm=\""+tokCycle+"\", and runs only through the core operation usb-power-cycle (target_op), which checks every registered device on the port first: a direct call is refused. The rail is not measured: rail_state is unverified, or known_not_cut for a hub that is known to keep 5 V on, which is refused unless reenumerate_only=true. Journaled to $HWLAB_HOME/artifacts/usbhub/journal.jsonl before and after",
				`{"type":"object","required":["port","confirm"],"properties":{`+portProps+`,"off_ms":{"type":"number"},"settle_ms":{"type":"number"},"confirm":{"type":"string","enum":["`+tokCycle+`"]}}}`),
		},
	}
}

func caps() []*pluginv1.Capability {
	return []*pluginv1.Capability{{Id: pluginv1.CapPowerSwitch, Version: 1}}
}

var methods = map[string]bool{}

func init() {
	for _, m := range (*Plugin)(nil).Info().Methods {
		methods[m.Name] = true
	}
}

func (p *Plugin) hubs(ctx context.Context, location string) ([]uhubctl.Hub, error) {
	if p.run == nil {
		return nil, status.Errorf(codes.FailedPrecondition, "uhubctl is not installed (brew install uhubctl / apt install uhubctl, or set %s)", EnvUhubctl)
	}
	out, err := p.run(ctx, uhubctl.StatusArgs(location)...)
	if err != nil {
		if location != "" && strings.Contains(out, "No compatible devices detected") {
			return nil, status.Errorf(codes.NotFound, "uhubctl finds no switchable hub at %s", location)
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return uhubctl.Parse(out)
}

// ListDevices implements pluginsdk.Plugin: one device per hub uhubctl
// lists. Without uhubctl there are none.
func (p *Plugin) ListDevices(ctx context.Context) ([]*pluginv1.Device, error) {
	if p.run == nil {
		return nil, nil
	}
	hubs, err := p.hubs(ctx, "")
	if err != nil {
		if status.Code(err) == codes.Internal && strings.Contains(err.Error(), "No compatible devices") {
			return nil, nil
		}
		return nil, err
	}
	phys := byLocation(p.scan())
	out := make([]*pluginv1.Device, 0, len(hubs))
	for _, h := range hubs {
		props := map[string]string{
			"usb_hub_location": h.Location, "usb": h.VIDPID, "usb_version": h.USBVersion, "ports": strconv.Itoa(h.NPorts),
			"power_switching": h.Switching, "per_port_power": strconv.FormatBool(h.PerPort()), "backend": "uhubctl", "uhubctl": p.tool,
		}
		name := "USB hub " + h.VIDPID
		if d, ok := phys[h.Location]; ok && d.Product != "" {
			name, props["product"] = d.Product, d.Product
		}
		if h.USB3() {
			props["usb3_half"] = "true"
		}
		for _, pt := range h.Ports {
			props["port"+strconv.Itoa(pt.Number)] = portSummary(pt)
		}
		out = append(out, &pluginv1.Device{Id: h.Location, Name: fmt.Sprintf("%s at %s (%d ports, %s)", name, h.Location, h.NPorts, h.Switching),
			Transport: "usb", Capabilities: caps(), Properties: props})
	}
	return out, nil
}

func portSummary(pt uhubctl.Port) string {
	switch {
	case !pt.Powered():
		return "off"
	case pt.Connected() && pt.DeviceIsHub():
		return "hub " + pt.DeviceVIDPID()
	case pt.Connected():
		return "device " + pt.DeviceVIDPID()
	}
	return "empty"
}

func byLocation(ds []usb.Device) map[string]usb.Device {
	m := make(map[string]usb.Device, len(ds))
	for _, d := range ds {
		m[d.SysName] = d
	}
	return m
}

// below lists the devices at loc and behind it (a hub's subtree).
func below(ds []usb.Device, loc string) []usb.Device {
	var out []usb.Device
	for _, d := range ds {
		if d.SysName == loc || strings.HasPrefix(d.SysName, loc+".") {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SysName < out[j].SysName })
	return out
}

func describe(d usb.Device) map[string]any {
	return map[string]any{"location": d.SysName, "usb": fmt.Sprintf("%04x:%04x", d.VID, d.PID), "product": d.Product, "serial": d.Serial}
}

// NormalizeSerial makes USB serials comparable across the forms plugins
// print them in (case, ':' '_' '-' separators, leading zeros).
func NormalizeSerial(s string) string {
	s = strings.ToLower(strings.NewReplacer(":", "", "_", "", "-", "", " ", "").Replace(s))
	if t := strings.TrimLeft(s, "0"); t != "" {
		return t
	}
	return s
}

// OpenDevice implements pluginsdk.Plugin.
func (p *Plugin) OpenDevice(_ context.Context, id string, cfg map[string]any) error {
	allow := false
	for k, v := range cfg {
		if k != keyAllow {
			return status.Errorf(codes.InvalidArgument, "unknown config key %q (have: %s)", k, keyAllow)
		}
		b, ok := v.(bool)
		if !ok {
			return status.Errorf(codes.InvalidArgument, "%s must be a boolean", keyAllow)
		}
		allow = b
	}
	if !uhubctl.ValidLocation(id) {
		return status.Errorf(codes.NotFound, "no hub %q", id)
	}
	p.mu.Lock()
	p.open[id] = allow
	p.mu.Unlock()
	return nil
}

// CloseDevice implements pluginsdk.Plugin. It waits for a power cycle whose
// caller gave up, so that the port is on again before the device is released.
func (p *Plugin) CloseDevice(_ context.Context, id string) error {
	p.mu.Lock()
	delete(p.open, id)
	p.mu.Unlock()
	p.cycle.Lock()
	defer p.cycle.Unlock()
	err := p.leftOff
	p.leftOff = nil
	return err
}

// StartCapture implements pluginsdk.Plugin; a power switch has no stream.
func (p *Plugin) StartCapture(context.Context, pluginsdk.CaptureRequest, *pluginsdk.Sink) (pluginsdk.Capture, *pluginsdk.CaptureStart, error) {
	return nil, nil, status.Error(codes.Unimplemented, "usbhub has no capture capability")
}

// Invoke implements pluginsdk.Plugin.
func (p *Plugin) Invoke(ctx context.Context, req *pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
	if req.GetCapability() != pluginv1.CapPowerSwitch || !methods[req.GetMethod()] {
		return nil, status.Errorf(codes.Unimplemented, "method %s.%s", req.GetCapability(), req.GetMethod())
	}
	id := req.GetDeviceId()
	if !uhubctl.ValidLocation(id) {
		return nil, status.Errorf(codes.NotFound, "no hub %q", id)
	}
	args := req.GetArgs().AsMap()
	if args == nil {
		args = map[string]any{}
	}
	var res map[string]any
	var err error
	switch req.GetMethod() {
	case "status":
		res, err = p.status(ctx, id, args)
	case "plan":
		var pl *plan
		if pl, err = p.plan(ctx, id, args); err == nil {
			res = pl.result
		}
	case "power_cycle":
		p.mu.Lock()
		allow := p.open[id]
		p.mu.Unlock()
		res, err = p.powerCycle(ctx, id, allow, args)
	}
	if err != nil {
		return nil, err
	}
	s, err := structpb.NewStruct(res)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &pluginv1.InvokeResponse{Result: s}, nil
}

func intArg(args map[string]any, key string, def, lo, hi int) (int, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return def, nil
	}
	f, ok := v.(float64)
	if !ok {
		if s, isStr := v.(string); isStr {
			n, err := strconv.Atoi(strings.TrimSpace(s))
			if err != nil {
				return 0, status.Errorf(codes.InvalidArgument, "%s: want an integer, got %q", key, s)
			}
			f = float64(n)
		} else {
			return 0, status.Errorf(codes.InvalidArgument, "%s: want an integer", key)
		}
	}
	if f != float64(int(f)) || int(f) < lo || int(f) > hi {
		return 0, status.Errorf(codes.InvalidArgument, "%s must be an integer in %d..%d", key, lo, hi)
	}
	return int(f), nil
}

func strArg(args map[string]any, key string) (string, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", status.Errorf(codes.InvalidArgument, "%s must be a string", key)
	}
	return strings.TrimSpace(s), nil
}

func boolArg(args map[string]any, key string) (bool, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, status.Errorf(codes.InvalidArgument, "%s must be a boolean", key)
	}
	return b, nil
}

func hubView(h uhubctl.Hub, companions []string) map[string]any {
	c := make([]any, len(companions))
	for i, s := range companions {
		c[i] = s
	}
	return map[string]any{"location": h.Location, "usb": h.VIDPID, "usb_version": h.USBVersion, "ports": float64(h.NPorts),
		"power_switching": h.Switching, "per_port_power": h.PerPort(), "usb3_companions": c}
}

func portView(h uhubctl.Hub, pt uhubctl.Port, phys []usb.Device) map[string]any {
	devs := make([]any, 0)
	for _, d := range below(phys, h.PortLocation(pt.Number)) {
		devs = append(devs, describe(d))
	}
	fl := make([]any, len(pt.Flags))
	for i, f := range pt.Flags {
		fl[i] = f
	}
	return map[string]any{"port": float64(pt.Number), "location": h.PortLocation(pt.Number), "status": fmt.Sprintf("0x%04x", pt.Status), "flags": fl,
		"powered": pt.Powered(), "connected": pt.Connected(), "attached": pt.Device, "attached_is_hub": pt.DeviceIsHub(), "usb_devices": devs}
}

// hubAndCompanions picks the hub at loc from a listing of "-l loc", which
// also holds its USB 3 companion.
func hubAndCompanions(hubs []uhubctl.Hub, loc string) (uhubctl.Hub, []string, error) {
	h, ok := uhubctl.Find(hubs, loc)
	if !ok {
		return h, nil, status.Errorf(codes.NotFound, "uhubctl lists no hub at %s", loc)
	}
	var comp []string
	for _, o := range hubs {
		if o.Location != loc {
			comp = append(comp, o.Location)
		}
	}
	return h, comp, nil
}

func (p *Plugin) status(ctx context.Context, loc string, args map[string]any) (map[string]any, error) {
	port, err := intArg(args, "port", 0, 0, 255)
	if err != nil {
		return nil, err
	}
	hubs, err := p.hubs(ctx, loc)
	if err != nil {
		return nil, err
	}
	h, comp, err := hubAndCompanions(hubs, loc)
	if err != nil {
		return nil, err
	}
	phys := p.scan()
	ports := make([]any, 0, len(h.Ports))
	for _, pt := range h.Ports {
		if port == 0 || pt.Number == port {
			ports = append(ports, portView(h, pt, phys))
		}
	}
	if port != 0 && len(ports) == 0 {
		return nil, status.Errorf(codes.InvalidArgument, "hub %s has no port %d", loc, port)
	}
	return map[string]any{"hub": hubView(h, comp), "ports": ports}, nil
}

type plan struct {
	before   *usb.Device // the device on the port before switching
	hub      uhubctl.Hub
	port     int
	portLoc  string
	vidpid   string
	serial   string
	refusals []string
	result   map[string]any
	rail     string // rail_state and rail_note of a cycle
	railNote string
}

func (p *Plugin) plan(ctx context.Context, loc string, args map[string]any) (*plan, error) {
	port, err := intArg(args, "port", 0, 1, 255)
	if err != nil {
		return nil, err
	}
	if _, ok := args["port"]; !ok {
		return nil, status.Error(codes.InvalidArgument, "port is required")
	}
	expUSB, err := strArg(args, "expect_usb")
	if err != nil {
		return nil, err
	}
	expSerial, err := strArg(args, "expect_serial")
	if err != nil {
		return nil, err
	}
	allowDisc, err := boolArg(args, "allow_disconnected")
	if err != nil {
		return nil, err
	}
	reenum, err := boolArg(args, argReenumerateOnly)
	if err != nil {
		return nil, err
	}
	hubs, err := p.hubs(ctx, loc)
	if err != nil {
		return nil, err
	}
	h, comp, err := hubAndCompanions(hubs, loc)
	if err != nil {
		return nil, err
	}
	pt, ok := h.Port(port)
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "hub %s has no port %d (it has %d)", loc, port, h.NPorts)
	}
	pl := &plan{hub: h, port: port, portLoc: h.PortLocation(port), vidpid: pt.DeviceVIDPID()}
	phys := p.scan()
	on := below(phys, pl.portLoc)
	var refuse []string
	if !h.PerPort() {
		refuse = append(refuse, fmt.Sprintf("hub %s declares %q power switching, not per-port (ppps): switching port %d would switch the other ports with it, or nothing", loc, h.Switching, port))
	}
	pl.rail, pl.railNote = powerCut(hubs)
	if pl.rail == railKept && !reenum {
		refuse = append(refuse, pl.railNote+fmt.Sprintf(" (%s=true switches the port anyway, for a new USB enumeration only)", argReenumerateOnly))
	}
	if pt.DeviceIsHub() || len(on) > 1 {
		refuse = append(refuse, fmt.Sprintf("port %d carries %d USB devices (a hub below it): power-cycling it would cut all of them", port, max(len(on), 2)))
	}
	if !pt.Connected() && len(on) == 0 && !allowDisc {
		refuse = append(refuse, fmt.Sprintf("no device is enumerated on port %d, so its identity cannot be checked (allow_disconnected=true to cycle it anyway)", port))
	}
	for _, c := range hubs {
		cp, ok := c.Port(port)
		if c.Location == loc || !ok {
			continue
		}
		if n := len(below(phys, c.PortLocation(port))); n > 0 || cp.Connected() {
			refuse = append(refuse, fmt.Sprintf("a device is attached to %s, the USB 3 side of port %d, which is switched with it", c.PortLocation(port), port))
		}
	}
	if len(on) == 1 {
		pl.before = &on[0]
		pl.serial = on[0].Serial
		if pl.vidpid == "" {
			pl.vidpid = fmt.Sprintf("%04x:%04x", on[0].VID, on[0].PID)
		}
	}
	switch {
	case expUSB != "" && pl.vidpid == "":
		refuse = append(refuse, fmt.Sprintf("the USB id of the device on port %d cannot be read, so it cannot be compared with the expected %s", port, expUSB))
	case expSerial != "" && len(on) == 0:
		refuse = append(refuse, fmt.Sprintf("the USB serial of the device on port %d cannot be read, so it cannot be compared with the expected %q", port, expSerial))
	}
	if expUSB != "" && pl.vidpid != "" && !strings.EqualFold(expUSB, pl.vidpid) {
		refuse = append(refuse, fmt.Sprintf("the device on port %d is %s, not the expected %s", port, pl.vidpid, expUSB))
	}
	if expSerial != "" && len(on) == 1 && NormalizeSerial(on[0].Serial) != NormalizeSerial(expSerial) {
		refuse = append(refuse, fmt.Sprintf("the device on port %d has USB serial %q, not the expected %q", port, on[0].Serial, expSerial))
	}
	pl.refusals = refuse
	r := make([]any, len(refuse))
	for i, s := range refuse {
		r[i] = s
	}
	pl.result = map[string]any{"hub": hubView(h, comp), "port": portView(h, pt, phys), "refusals": r, "switchable": len(refuse) == 0,
		"rail_readback": "none (" + railNote + ")", "power_cut": pl.rail, "power_cut_note": pl.railNote}
	if since := unfinishedCycle(pl.portLoc); since != "" && !pt.Powered() {
		pl.result["unfinished_cycle"] = fmt.Sprintf("the port is off since a power cycle of %s that did not end (crash or kill); a new power cycle or `uhubctl -l %s -p %d -a on` switches it on", since, loc, port)
	}
	return pl, nil
}

func (p *Plugin) powerCycle(ctx context.Context, loc string, allow bool, args map[string]any) (map[string]any, error) {
	if !allow {
		return nil, status.Errorf(codes.PermissionDenied, "power_cycle needs the device config %s=true", keyAllow)
	}
	if v, _ := args[pluginv1.ArgCoreChecked].(string); v == "" {
		return nil, status.Errorf(codes.FailedPrecondition, "power_cycle runs only through the core operation usb-power-cycle (target_op), which first checks every registered device on the port, the serial nodes held open and the devices in use; a direct call would skip those checks")
	}
	if tok, _ := args["confirm"].(string); tok != tokCycle {
		return nil, status.Errorf(codes.PermissionDenied, "power_cycle needs confirm=%q", tokCycle)
	}
	offMs, err := intArg(args, "off_ms", defaultOffMs, minOffMs, maxOffMs)
	if err != nil {
		return nil, err
	}
	settleMs, err := intArg(args, "settle_ms", defaultSettleMs, 0, maxSettleMs)
	if err != nil {
		return nil, err
	}
	pl, err := p.plan(ctx, loc, args)
	if err != nil {
		return nil, err
	}
	if len(pl.refusals) > 0 {
		return nil, status.Errorf(codes.FailedPrecondition, "power_cycle of %s port %d refused: %s", loc, pl.port, strings.Join(pl.refusals, "; "))
	}
	rec := map[string]any{"op": "power_cycle", "hub": loc, "port": pl.port, "port_location": pl.portLoc, "usb": pl.vidpid, "serial": pl.serial, "off_ms": offMs}
	p.cycle.Lock()
	release := sync.OnceFunc(p.cycle.Unlock)
	defer release()
	if ctx.Err() != nil {
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	if err := p.journal(rec, "start", nil); err != nil {
		return nil, status.Errorf(codes.Internal, "power_cycle refused: cannot write the journal %s: %v", journalPath(), err)
	}
	p.leftOff = nil
	res := pl.result
	res["off_ms"] = float64(offMs)
	fail := func(err error) (map[string]any, error) {
		_ = p.journal(rec, "failed", err)
		return nil, err
	}
	t0 := time.Now()
	out, err := p.run(context.WithoutCancel(ctx), uhubctl.ActionArgs(loc, pl.port, "off")...)
	if err != nil {
		// The port may be off: always try to switch it back on.
		if onErr := p.switchOn(ctx, loc, pl.port); onErr != nil {
			p.leftOff = status.Errorf(codes.Internal, "power off failed (%v) and power on failed (%v): port %d of hub %s may be left OFF", err, onErr, pl.port, loc)
			return fail(p.leftOff)
		}
		return fail(status.Errorf(codes.Internal, "power off failed: %v (power on sent afterwards)", err))
	}
	powered, known := reportedPower(out, loc, pl.port)
	res["power_off_reported"] = known && !powered
	left := -1
	// A caller that gave up only shortens the time the port is off.
	for ctx.Err() == nil && time.Since(t0) < time.Duration(offMs)*time.Millisecond {
		if len(below(p.scan(), pl.portLoc)) == 0 {
			left = int(time.Since(t0) / time.Millisecond)
			break
		}
		p.sleep(pollEvery)
	}
	res["device_left_bus"] = left >= 0
	if left >= 0 {
		res["device_left_bus_after_ms"] = float64(left)
	} else {
		res["device_left_bus_note"] = "the device stayed listed while its port was off (macOS keeps the IORegistry entry until the port is powered again); reenumerated tells whether it came back as a new enumeration"
	}
	for rest := time.Duration(offMs)*time.Millisecond - time.Since(t0); ctx.Err() == nil && rest > 0; rest = time.Duration(offMs)*time.Millisecond - time.Since(t0) {
		p.sleep(min(rest, pollEvery))
	}
	if err := p.switchOn(ctx, loc, pl.port); err != nil {
		p.leftOff = status.Errorf(codes.Internal, "port %d of hub %s may be left OFF: %v (run: uhubctl -l %s -p %d -a on)", pl.port, loc, err, loc, pl.port)
		return fail(p.leftOff)
	}
	release()
	res["power_on_reported"] = true
	tOn := time.Now()
	back := false
	for {
		for _, d := range below(p.scan(), pl.portLoc) {
			if pl.vidpid != "" && !strings.EqualFold(fmt.Sprintf("%04x:%04x", d.VID, d.PID), pl.vidpid) {
				continue
			}
			if pl.serial != "" && d.Serial != "" && NormalizeSerial(d.Serial) != NormalizeSerial(pl.serial) {
				res["other_device"] = fmt.Sprintf("USB serial %q enumerated on the port, not %q", d.Serial, pl.serial)
				continue
			}
			// The same entry (bus address, IORegistry id) is the old
			// enumeration still listed, not the device coming back.
			if b := pl.before; b == nil || d.Address != b.Address || d.RegistryID != b.RegistryID {
				back = true
			}
		}
		if back || ctx.Err() != nil || time.Since(tOn) >= time.Duration(settleMs)*time.Millisecond {
			break
		}
		p.sleep(pollEvery)
	}
	res["reenumerated"] = back
	if back {
		res["reenumerated_after_ms"] = float64(time.Since(tOn) / time.Millisecond)
	}
	res["rail_state"], res["rail_note"] = pl.rail, pl.railNote
	extra := map[string]any{"device_left_bus": left >= 0, "reenumerated": back}
	for k, v := range extra {
		rec[k] = v
	}
	if err := p.journal(rec, "done", nil); err != nil {
		res["journal_error"] = err.Error()
	}
	return res, nil
}

func (p *Plugin) switchOn(ctx context.Context, loc string, port int) error {
	var last error
	for i := 0; i < onAttempts; i++ {
		out, err := p.run(context.WithoutCancel(ctx), uhubctl.ActionArgs(loc, port, "on")...)
		if err == nil {
			switch powered, known := reportedPower(out, loc, port); {
			case powered:
				return nil
			case known:
				err = errors.New("uhubctl still reports the port off")
			default:
				err = errors.New("uhubctl did not report the state of the port")
			}
		}
		last = err
		p.sleep(500 * time.Millisecond)
	}
	return last
}

// reportedPower reads the state of the port from the last status block of hub
// loc in uhubctl's action output (it prints the state before and after). known
// is false when the output does not have it.
func reportedPower(out, loc string, port int) (powered, known bool) {
	hubs, err := uhubctl.Parse(out)
	if err != nil {
		return false, false
	}
	for _, h := range hubs {
		if pt, ok := h.Port(port); ok && h.Location == loc {
			powered, known = pt.Powered(), true
		}
	}
	return powered, known
}

// unfinishedCycle returns the time of the last power cycle of the port when the
// journal has its start but not its end.
func unfinishedCycle(portLoc string) string {
	b, err := os.ReadFile(journalPath())
	if err != nil {
		return ""
	}
	since := ""
	for _, line := range bytes.Split(b, []byte("\n")) {
		var r struct {
			Port  string `json:"port_location"`
			Phase string `json:"phase"`
			UTC   string `json:"utc"`
		}
		if json.Unmarshal(line, &r) != nil || r.Port != portLoc {
			continue
		}
		since = ""
		if r.Phase == "start" {
			since = r.UTC
		}
	}
	return since
}

func (p *Plugin) journal(rec map[string]any, phase string, opErr error) error {
	p.jmu.Lock()
	defer p.jmu.Unlock()
	r := map[string]any{}
	for k, v := range rec {
		r[k] = v
	}
	r["utc"], r["phase"] = time.Now().UTC().Format(time.RFC3339Nano), phase
	if opErr != nil {
		r["error"] = opErr.Error()
	}
	path := journalPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return errors.Join(err, f.Close())
	}
	return f.Close()
}
