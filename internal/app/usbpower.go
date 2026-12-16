package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faronov/hwlab/internal/apperr"
	"github.com/faronov/hwlab/internal/device"
	"github.com/faronov/hwlab/internal/plugin"
	"github.com/faronov/hwlab/internal/policy"
	"github.com/faronov/hwlab/internal/usb"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// OpUSBPowerCycle power-cycles the USB hub port a registered device sits on
// (ADR 0043). Unlike the other target operations it runs on two devices:
// the target names the port, a PowerSwitch device whose usb_hub_location
// property is that port's hub switches it.
const OpUSBPowerCycle = "usb-power-cycle"

// usbTopology is the passive view of the USB tree: the attached devices by
// location and the serial nodes of each.
type usbTopology struct {
	devices []usb.Device
	ttyLoc  map[string]string
}

// readUSBTopology and ttyOpenBy are replaced by tests.
var (
	readUSBTopology = func() usbTopology {
		t := usbTopology{devices: usb.Scan(usb.DefaultRoot, nil), ttyLoc: map[string]string{}}
		for _, sp := range usb.SerialPorts(usb.DefaultRoot, nil) {
			if sp.Location == "" {
				continue
			}
			t.ttyLoc[sp.TTY] = sp.Location
			if alt, ok := strings.CutPrefix(sp.TTY, "/dev/cu."); ok {
				t.ttyLoc["/dev/tty."+alt] = sp.Location
			}
		}
		return t
	}
	ttyOpenBy = lsofOpenBy
)

var usbLocRe = regexp.MustCompile(`^\d+-\d+(\.\d+)*$`)

// ttyProps are the device properties that name a serial node.
var ttyProps = []string{"path", "port", "identified_port", "companion_cdc_tty", "companion_tty", "alt_ports"}

// serialProps are the device properties that carry a USB serial number.
var serialProps = []string{"usb_serial", "usb_serial_canonical", "jlink_serial"}

func normSerial(s string) string {
	s = strings.ToLower(strings.NewReplacer(":", "", "_", "", "-", "", " ", "").Replace(s))
	if t := strings.TrimLeft(s, "0"); t != "" {
		return t
	}
	return s
}

// locate finds the USB port path of a registered device from what its
// plugin reports: a location property, a serial node, or a USB serial
// number that only one attached device has.
func locate(d device.Device, t usbTopology) (loc, basis string) {
	for _, k := range []string{"usb_location", "usb_device"} {
		if v := d.Properties[k]; usbLocRe.MatchString(v) {
			return v, "property " + k
		}
	}
	for _, k := range ttyProps {
		for _, tty := range strings.Split(d.Properties[k], ",") {
			tty = strings.TrimSpace(tty)
			if l, ok := t.ttyLoc[tty]; ok {
				return l, "serial node " + tty
			}
		}
	}
	serials := []string{d.Serial}
	for _, k := range serialProps {
		serials = append(serials, d.Properties[k])
	}
	for _, s := range serials {
		if len(s) < 4 {
			continue
		}
		var hits []usb.Device
		for _, u := range t.devices {
			if u.Serial != "" && normSerial(u.Serial) == normSerial(s) {
				hits = append(hits, u)
			}
		}
		if len(hits) == 1 {
			return hits[0].SysName, "USB serial " + s
		}
	}
	return "", ""
}

// vidpidOf is the vid:pid a device reports, "" if none.
func vidpidOf(d device.Device) string {
	if v := strings.ToLower(d.Properties["usb"]); len(v) == 9 && v[4] == ':' {
		return v
	}
	if vid, pid := d.Properties["vid"], d.Properties["pid"]; vid != "" && pid != "" {
		return strings.ToLower(fmt.Sprintf("%04s:%04s", strings.TrimPrefix(vid, "0x"), strings.TrimPrefix(pid, "0x")))
	}
	return ""
}

// splitPort splits a port path into the hub's location and the port.
func splitPort(loc string) (hub string, port int, ok bool) {
	i := strings.LastIndex(loc, ".")
	if i < 0 {
		i = strings.LastIndex(loc, "-")
	}
	if i <= 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(loc[i+1:])
	if err != nil || n < 1 {
		return "", 0, false
	}
	return loc[:i], n, true
}

func under(loc, port string) bool { return loc == port || strings.HasPrefix(loc, port+".") }

// portPlan is what cycling the port of a target would touch.
type portPlan struct {
	target    device.Device
	loc       string
	hubLoc    string
	port      int
	hub       device.Device
	usbDev    *usb.Device
	affected  []device.Device
	ttys      []string // serial nodes for display (no /dev/tty.* aliases)
	nodes     []string // every serial node of the port, for the open check
	refusals  []string
	view      map[string]any
	unlocated []string
}

func planUSBPort(target device.Device, all []device.Device, t usbTopology) (*portPlan, error) {
	if target.Has(pluginv1.CapPowerSwitch) {
		return nil, apperr.Newf(apperr.InvalidArgument, "%s is a power switch: name the device whose port should be cycled", target.ID)
	}
	loc, basis := locate(target, t)
	if loc == "" {
		return nil, apperr.Newf(apperr.PreconditionFailed, "%s: no USB port known (its plugin reports no usb_location/usb_device, no serial node and no USB serial that identifies one attached device)", target.ID)
	}
	hubLoc, port, ok := splitPort(loc)
	if !ok {
		return nil, apperr.Newf(apperr.PreconditionFailed, "%s: USB location %q has no hub port", target.ID, loc)
	}
	pp := &portPlan{target: target, loc: loc, hubLoc: hubLoc, port: port}
	var hubs []device.Device
	for _, d := range all {
		if d.Has(pluginv1.CapPowerSwitch) && d.Properties["usb_hub_location"] == hubLoc {
			hubs = append(hubs, d)
		}
	}
	switch len(hubs) {
	case 0:
		why := "no PowerSwitch device controls hub " + hubLoc
		if !strings.Contains(hubLoc, "-") {
			why += " (the port is a root port of the host controller, which is not switched)"
		} else {
			why += " (the usbhub plugin lists the hubs uhubctl can switch; is uhubctl installed?)"
		}
		pp.refusals = append(pp.refusals, why)
	case 1:
		pp.hub = hubs[0]
	default:
		ids := make([]string, len(hubs))
		for i, h := range hubs {
			ids[i] = h.ID
		}
		return nil, apperr.Newf(apperr.Ambiguous, "several power switches control hub %s: %s", hubLoc, strings.Join(ids, ", "))
	}
	var phys []usb.Device
	for i, u := range t.devices {
		if under(u.SysName, loc) {
			phys = append(phys, u)
			if u.SysName == loc {
				pp.usbDev = &t.devices[i]
			}
		}
	}
	if len(phys) > 1 {
		pp.refusals = append(pp.refusals, fmt.Sprintf("%d USB devices are attached at or below %s (a hub): cycling the port would cut all of them", len(phys), loc))
	}
	portVP := ""
	if pp.usbDev != nil {
		portVP = fmt.Sprintf("%04x:%04x", pp.usbDev.VID, pp.usbDev.PID)
	}
	var affected, possible []any
	for _, d := range all {
		if d.Has(pluginv1.CapPowerSwitch) {
			continue
		}
		l, b := locate(d, t)
		if l == "" {
			pp.unlocated = append(pp.unlocated, d.ID)
			if portVP != "" && vidpidOf(d) == portVP {
				possible = append(possible, d.ID)
				pp.refusals = append(pp.refusals, fmt.Sprintf("%s reports the same USB id %s but no location: it cannot be told apart from the device on this port", d.ID, portVP))
			}
			continue
		}
		if !under(l, loc) {
			continue
		}
		pp.affected = append(pp.affected, d)
		affected = append(affected, map[string]any{"id": d.ID, "name": d.Name, "usb_location": l, "location_basis": b, "same_usb_device": l == loc})
		if l != loc {
			pp.refusals = append(pp.refusals, fmt.Sprintf("%s (at %s) shares port %s with the target", d.ID, l, loc))
		}
	}
	for tty, l := range t.ttyLoc {
		if !under(l, loc) {
			continue
		}
		// macOS /dev/tty.* are separate device nodes (dial-in) of the same
		// port as /dev/cu.*: a holder of either is checked, only cu.* shown.
		pp.nodes = append(pp.nodes, tty)
		if !strings.HasPrefix(tty, "/dev/tty.") {
			pp.ttys = append(pp.ttys, tty)
		}
	}
	sort.Strings(pp.ttys)
	sort.Strings(pp.nodes)
	sort.Strings(pp.unlocated)
	usbView := map[string]any{}
	if pp.usbDev != nil {
		usbView = map[string]any{"usb": portVP, "product": pp.usbDev.Product, "serial": pp.usbDev.Serial}
	}
	ttys := make([]any, len(pp.ttys))
	for i, s := range pp.ttys {
		ttys[i] = s
	}
	pp.view = map[string]any{
		"target": target.ID, "usb_location": loc, "location_basis": basis, "hub_location": hubLoc, "port": float64(port),
		"hub_device": pp.hub.ID, "usb_device": usbView, "affected_devices": orEmpty(affected), "ambiguous_devices": orEmpty(possible),
		"unlocated_devices": float64(len(pp.unlocated)), "serial_nodes": ttys,
	}
	return pp, nil
}

// argUncheckedNodes lets usb-power-cycle go on when the open check of the
// serial nodes could not run (no lsof, or lsof failed).
const argUncheckedNodes = "allow_unchecked_serial_nodes"

// checkExpected compares the caller's expect_usb/expect_serial with the
// device seen on the port and fills in what the caller left out, so the
// hub plugin checks the same identity again right before switching.
func checkExpected(args map[string]any, u *usb.Device) []string {
	var out []string
	for _, k := range []string{"expect_usb", "expect_serial"} {
		if v, ok := args[k]; ok {
			if _, isStr := v.(string); !isStr {
				out = append(out, k+" must be a string")
				delete(args, k)
			}
		}
	}
	if u == nil {
		return out
	}
	seenVP := fmt.Sprintf("%04x:%04x", u.VID, u.PID)
	if v, ok := args["expect_usb"].(string); !ok || v == "" {
		args["expect_usb"] = seenVP
	} else if !strings.EqualFold(strings.TrimSpace(v), seenVP) {
		out = append(out, fmt.Sprintf("the device on the port is %s, not the expected %s", seenVP, v))
	}
	if v, ok := args["expect_serial"].(string); !ok || v == "" {
		if u.Serial != "" {
			args["expect_serial"] = u.Serial
		}
	} else if normSerial(v) != normSerial(u.Serial) {
		out = append(out, fmt.Sprintf("the device on the port has USB serial %q, not the expected %q", u.Serial, v))
	}
	return out
}

func orEmpty(v []any) []any {
	if v == nil {
		return []any{}
	}
	return v
}

// checkOpenNodes refuses the cycle when a serial node of the port (cu.* or
// tty.*) is open in any process, or when that cannot be checked and the
// caller did not accept it (unchecked).
func (pp *portPlan) checkOpenNodes(unchecked bool) {
	open, err := ttyOpenBy(pp.nodes)
	switch {
	case len(open) > 0:
		// Holders found always refuse; the override is only for an open
		// check that could not run.
		pp.view["serial_nodes_open_by"] = open
		pp.refusals = append(pp.refusals, fmt.Sprintf("a serial node of the device is open (%s): stop that session first", strings.Join(open, ", ")))
	case err != nil:
		pp.view["serial_nodes_open_by"] = "unknown: " + err.Error()
		if !unchecked {
			pp.refusals = append(pp.refusals, fmt.Sprintf("cannot tell whether a serial node of the device is open (%v); %s=true cycles it anyway", err, argUncheckedNodes))
		}
	default:
		pp.view["serial_nodes_open_by"] = []any{}
	}
}

// lsofPath finds lsof (replaced by tests).
var lsofPath = func() (string, error) {
	if p, err := exec.LookPath("lsof"); err == nil {
		return p, nil
	}
	for _, p := range []string{"/usr/sbin/lsof", "/usr/bin/lsof"} {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", errors.New("lsof not found")
}

// lsofOpenBy lists the processes that hold any of ttys open. Nodes that do
// not exist cannot be open and are skipped; a missing lsof or an lsof that
// fails is an error, never "nothing open".
func lsofOpenBy(nodes []string) ([]string, error) {
	var ttys []string
	for _, n := range nodes {
		if _, err := os.Stat(n); err == nil {
			ttys = append(ttys, n)
		}
	}
	if len(ttys) == 0 {
		return nil, nil
	}
	path, err := lsofPath()
	if err != nil {
		return nil, err
	}
	var stdout, stderr strings.Builder
	cmd := exec.Command(path, append([]string{"-F", "pc"}, ttys...)...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	out := stdout.String()
	// lsof exits 1 when ANY named file is not open, also while it lists the
	// holders of the others, so the holders are read whatever the exit code
	// and always win: an open node refuses the cycle even if lsof also failed.
	var res []string
	pid := ""
	parsed := true
	for _, line := range strings.Split(out, "\n") {
		switch {
		case line == "":
		case strings.HasPrefix(line, "p"):
			pid = line[1:]
		case strings.HasPrefix(line, "c") && pid != "":
			res = append(res, fmt.Sprintf("%s (pid %s)", line[1:], pid))
		case strings.HasPrefix(line, "f"):
		default:
			parsed = false
		}
	}
	code := 0
	if runErr != nil {
		var ee *exec.ExitError
		if !errors.As(runErr, &ee) {
			return res, fmt.Errorf("lsof: %w", runErr)
		}
		code = ee.ExitCode()
	}
	msg := strings.TrimSpace(stderr.String())
	switch {
	case code != 0 && code != 1:
		return res, fmt.Errorf("lsof exited %d: %s", code, msg)
	case msg != "":
		return res, fmt.Errorf("lsof: %s", msg)
	case !parsed || (out != "" && len(res) == 0):
		return res, fmt.Errorf("lsof: unexpected output %q", out)
	}
	return res, nil
}

func (a *App) findAnyDevice(all []device.Device, plug, sel string) (device.Device, error) {
	if sel == "" {
		return device.Device{}, apperr.Newf(apperr.InvalidArgument, "%s needs device: the registered device whose USB port is cycled", OpUSBPowerCycle)
	}
	if plug != "" {
		return device.Select(all, plug, sel)
	}
	var cands []device.Device
	for _, d := range all {
		if d.ID == sel || d.LocalID == sel || (d.Serial != "" && d.Serial == sel) {
			cands = append(cands, d)
		}
	}
	switch len(cands) {
	case 1:
		return cands[0], nil
	case 0:
		return device.Device{}, apperr.Newf(apperr.NotFound, "no device %q", sel)
	}
	ids := make([]string, len(cands))
	for i, c := range cands {
		ids[i] = c.ID
	}
	return device.Device{}, apperr.Newf(apperr.Ambiguous, "%q matches %s: name the plugin or the full id", sel, strings.Join(ids, ", "))
}

// usbPowerCycle implements OpUSBPowerCycle. args.dry_run=true only plans
// (no confirmation needed); otherwise every refusal is fatal, the hub's
// PowerSwitch.power_cycle is authorized like any dangerous call and every
// device on the port is held busy while it runs.
func (a *App) usbPowerCycle(ctx context.Context, req TargetRequest) (*TargetResult, error) {
	if len(req.Pre) > 0 || len(req.Post) > 0 {
		return nil, apperr.Newf(apperr.InvalidArgument, "%s takes no pre/post calls", OpUSBPowerCycle)
	}
	args := map[string]any{}
	for k, v := range req.Args {
		args[k] = v
	}
	// The command line passes text; the strings of this op are these.
	ResolveCLIText(`{"properties":{"expect_usb":{"type":"string"},"expect_serial":{"type":"string"},"confirm":{"type":"string"}}}`, args)
	dry := false
	if v, ok := args["dry_run"]; ok {
		b, isBool := v.(bool)
		if !isBool {
			return nil, apperr.Newf(apperr.InvalidArgument, "dry_run must be a boolean")
		}
		dry = b
		delete(args, "dry_run")
	}
	unchecked := false
	if v, ok := args[argUncheckedNodes]; ok {
		b, isBool := v.(bool)
		if !isBool {
			return nil, apperr.Newf(apperr.InvalidArgument, "%s must be a boolean", argUncheckedNodes)
		}
		unchecked = b
		delete(args, argUncheckedNodes)
	}
	all, _ := a.ListDevices(ctx)
	target, err := a.findAnyDevice(all, req.Plugin, req.Device)
	if err != nil {
		return nil, err
	}
	pp, err := planUSBPort(target, all, readUSBTopology())
	if err != nil {
		return nil, err
	}
	for _, d := range pp.affected {
		if err := a.checkDeviceFree(d.ID); err != nil {
			pp.refusals = append(pp.refusals, err.Error())
		}
	}
	pp.checkOpenNodes(unchecked)
	res := &TargetResult{Plugin: pp.hub.PluginID, Device: pp.hub.LocalID, Result: pp.view}
	pp.refusals = append(pp.refusals, checkExpected(args, pp.usbDev)...)
	args["port"] = float64(pp.port)
	var b plugin.Backend
	var spec *pluginv1.MethodSpec
	if pp.hub.ID != "" {
		if b, err = a.Plugins.Get(ctx, pp.hub.PluginID); err != nil {
			return res, err
		}
		for _, m := range b.Info().GetMethods() {
			if m.GetCapability() == pluginv1.CapPowerSwitch && m.GetName() == "power_cycle" {
				spec = m
			}
		}
		if spec == nil {
			return res, apperr.Newf(apperr.Unsupported, "plugin %q does not support %s.power_cycle", pp.hub.PluginID, pluginv1.CapPowerSwitch)
		}
		planArgs := map[string]any{"port": args["port"]}
		for _, k := range []string{"expect_usb", "expect_serial", "allow_disconnected"} {
			if v, ok := args[k]; ok {
				planArgs[k] = v
			}
		}
		hp, err := a.invokeOn(ctx, b, pp.hub.LocalID, pluginv1.CapPowerSwitch, "plan", planArgs)
		if err != nil {
			pp.refusals = append(pp.refusals, "hub plan: "+err.Error())
		} else {
			pp.view["hub_plan"] = hp
			if rs, ok := hp["refusals"].([]any); ok {
				for _, r := range rs {
					pp.refusals = append(pp.refusals, fmt.Sprint(r))
				}
			}
		}
	}
	refusals := make([]any, len(pp.refusals))
	for i, r := range pp.refusals {
		refusals[i] = r
	}
	pp.view["refusals"], pp.view["switchable"], pp.view["dry_run"] = refusals, len(refusals) == 0, dry
	if dry {
		return res, nil
	}
	if len(refusals) > 0 {
		return res, apperr.Newf(apperr.PreconditionFailed, "%s of %s refused: %s", OpUSBPowerCycle, target.ID, strings.Join(pp.refusals, "; "))
	}
	act := policy.Action{Kind: policy.KindInvoke, Plugin: pp.hub.PluginID, Device: pp.hub.LocalID, Capability: pluginv1.CapPowerSwitch, Method: "power_cycle"}
	if err := a.Policy.Authorize(act, req.Confirm); err != nil {
		return res, err
	}
	var danger []string
	for _, k := range b.Info().GetDangerousConfigKeys() {
		if _, ok := req.Config[k]; ok {
			danger = append(danger, k)
		}
	}
	if len(danger) > 0 {
		sort.Strings(danger)
		if err := a.Policy.Authorize(policy.Action{Kind: policy.KindConfig, Plugin: pp.hub.PluginID, Device: pp.hub.LocalID, ConfigKeys: danger}, req.Confirm); err != nil {
			return res, err
		}
	}
	if err := a.prepareArgs(spec, &args, req.ConfineFiles); err != nil {
		return res, err
	}
	// Tells the hub plugin that these checks ran (callers cannot set it).
	args[pluginv1.ArgCoreChecked] = OpUSBPowerCycle
	ids := []string{pp.hub.ID}
	for _, d := range pp.affected {
		ids = append(ids, d.ID)
	}
	for _, id := range ids {
		release, err := a.useDevice(id, req.Holder)
		if err != nil {
			return res, err
		}
		defer release()
	}
	if err := b.OpenDevice(ctx, pp.hub.LocalID, req.Config); err != nil {
		return res, fmt.Errorf("open %s: %w", pp.hub.ID, err)
	}
	defer func() { _ = b.CloseDevice(context.WithoutCancel(ctx), pp.hub.LocalID) }()
	out, err := a.invokeOn(ctx, b, pp.hub.LocalID, pluginv1.CapPowerSwitch, "power_cycle", args)
	if err != nil {
		return res, err
	}
	pp.view["power_cycle"] = out
	// The serial nodes come back a little after the device enumerates.
	var back []any
	deadline := time.Now().Add(5 * time.Second)
	for {
		t := readUSBTopology()
		back = back[:0]
		for _, tty := range pp.ttys {
			if under(t.ttyLoc[tty], pp.loc) {
				back = append(back, tty)
			}
		}
		if len(back) == len(pp.ttys) || time.Now().After(deadline) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	pp.view["serial_nodes_back"] = orEmpty(back)
	return res, nil
}

func (a *App) invokeOn(ctx context.Context, b plugin.Backend, dev, capName, method string, args map[string]any) (map[string]any, error) {
	pb := &pluginv1.InvokeRequest{DeviceId: dev, Capability: capName, Method: method}
	if len(args) > 0 {
		var err error
		if pb.Args, err = toStruct(args); err != nil {
			return nil, err
		}
	}
	resp, err := b.Invoke(ctx, pb)
	if err != nil {
		return nil, err
	}
	if resp.GetResult() == nil {
		return map[string]any{}, nil
	}
	return resp.GetResult().AsMap(), nil
}
