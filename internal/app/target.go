package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/faronov/hwlab/internal/apperr"
	"github.com/faronov/hwlab/internal/device"
	"github.com/faronov/hwlab/internal/plugin"
	"github.com/faronov/hwlab/internal/policy"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// TargetOps maps the generic target operations to the capability methods
// every debug-probe plugin (CC-Debugger, J-Link, CMSIS-DAP, Telink, ...)
// declares when it supports them.
var TargetOps = map[string][2]string{
	"info":         {pluginv1.CapDebugProbe, "info"},
	"identify":     {pluginv1.CapDebugProbe, "chip_info"},
	"attach":       {pluginv1.CapDebugProbe, "attach"},
	"halt":         {pluginv1.CapDebugProbe, "halt"},
	"resume":       {pluginv1.CapDebugProbe, "resume"},
	"reset":        {pluginv1.CapDebugProbe, "reset"},
	"registers":    {pluginv1.CapDebugProbe, "read_registers"},
	"memory-read":  {pluginv1.CapMemoryAccess, "read"},
	"memory-write": {pluginv1.CapMemoryAccess, "write"},
	"step":         {pluginv1.CapDebugProbe, "step"},
	"harts":        {pluginv1.CapDebugProbe, "harts"},
	"wait-halt":    {pluginv1.CapDebugProbe, "wait_halt"},
	"reconnect":    {pluginv1.CapDebugProbe, "reconnect"},
	// Hardware breakpoints/triggers (RISC-V debug targets).
	"breakpoint-set":   {pluginv1.CapDebugProbe, "set_breakpoint"},
	"breakpoint-clear": {pluginv1.CapDebugProbe, "clear_breakpoint"},
	"breakpoint-list":  {pluginv1.CapDebugProbe, "list_breakpoints"},
	// Data watchpoints (Cortex-M DWT) and probe clock.
	"watchpoint-set":   {pluginv1.CapDebugProbe, "set_watchpoint"},
	"watchpoint-clear": {pluginv1.CapDebugProbe, "clear_watchpoint"},
	"watchpoint-list":  {pluginv1.CapDebugProbe, "list_watchpoints"},
	"set-speed":        {pluginv1.CapDebugProbe, "set_speed"},
	"flash-info":       {pluginv1.CapFlashProgramming, "info"},
	"flash-read":       {pluginv1.CapFlashProgramming, "read"},
	"flash-program":    {pluginv1.CapFlashProgramming, "program"},
	"flash-verify":     {pluginv1.CapFlashProgramming, "verify"},
	"flash-erase":      {pluginv1.CapFlashProgramming, "erase"},
	"flash-backup":     {pluginv1.CapFlashProgramming, "backup"},
	"flash-restore":    {pluginv1.CapFlashProgramming, "restore"},
	// TI CC23xx (SACI boot ROM service interface, CCFG).
	"cc23xx-info":  {pluginv1.CapDebugProbe, "cc23xx_info"},
	"saci-status":  {pluginv1.CapDebugProbe, "saci_status"},
	"saci-enter":   {pluginv1.CapDebugProbe, "saci_enter"},
	"saci-exit":    {pluginv1.CapDebugProbe, "saci_exit"},
	"ccfg-info":    {pluginv1.CapFlashProgramming, "ccfg_info"},
	"ccfg-program": {pluginv1.CapFlashProgramming, "ccfg_program"},
	// STM32WB firmware upgrade service (FUS) on CPU2 (ST-LINK plugin).
	"fus-info":          {pluginv1.CapFlashProgramming, "fus_info"},
	"fus-start":         {pluginv1.CapFlashProgramming, "fus_start"},
	"fus-park-cpu1":     {pluginv1.CapFlashProgramming, "fus_park_cpu1"},
	"fus-upgrade":       {pluginv1.CapFlashProgramming, "fus_upgrade"},
	"fus-delete-stack":  {pluginv1.CapFlashProgramming, "fus_delete_stack"},
	"fus-install-stack": {pluginv1.CapFlashProgramming, "fus_install_stack"},
	"fus-start-stack":   {pluginv1.CapFlashProgramming, "fus_start_stack"},
	// STM32 ROM USB DFU bootloader (stm32dfu plugin): leave DFU and jump to
	// the application.
	"dfu-leave": {pluginv1.CapFlashProgramming, "leave"},
	// ROM serial bootloaders (TI CC13xx/CC26xx/CC2538 tibsl plugin, the
	// Espressif esprom plugin, the NXP JN516x jn516x plugin, also bflb):
	// identify through the bootloader,
	// and leave it into the application (esprom: args.mode=run|bootloader,
	// a line-only reset that also works on a hung application).
	"bsl-identify": {pluginv1.CapTargetIdentify, "identify"},
	"bsl-reset":    {pluginv1.CapFlashProgramming, "reset"},
	// JTAG probe transport (FTDI/MPSSE): enumerate and identify the TAP
	// chain. Neither touches target registers or memory.
	"jtag-scan":     {pluginv1.CapJTAGScan, "scan"},
	"jtag-identify": {pluginv1.CapTargetIdentify, "identify"},
	// Power-cycle the USB hub port the named device sits on through the
	// PowerSwitch device of that hub (usbhub plugin); args.dry_run=true
	// shows the hub, port and every device on it without switching.
	OpUSBPowerCycle: {pluginv1.CapPowerSwitch, "power_cycle"},
}

// TargetCall is one capability call inside a target session.
type TargetCall struct {
	Capability string         `json:"capability"`
	Method     string         `json:"method"`
	Args       map[string]any `json:"args,omitempty"`

	dangerous bool // set when the call is authorised
}

// TargetRequest runs one generic target operation inside an ephemeral device
// session: the device is opened with Config, Pre calls run first, then the
// operation, then Post calls (also after a failure, to restore the target),
// and the device is closed again. Pre and Post calls cannot change flash.
type TargetRequest struct {
	Plugin  string         `json:"plugin,omitempty"`
	Device  string         `json:"device,omitempty"`
	Config  map[string]any `json:"config,omitempty"`
	Op      string         `json:"op"`
	Args    map[string]any `json:"args,omitempty"`
	Pre     []TargetCall   `json:"pre,omitempty"`
	Post    []TargetCall   `json:"post,omitempty"`
	Confirm bool           `json:"confirm,omitempty"`
	// ConfineFiles restricts file arguments to the artifacts directory
	// (set by the MCP frontend, which must not read or write arbitrary host files).
	ConfineFiles bool `json:"-"`
	// Holder names this call in the BUSY error of an overlapping call
	// (MCP: its job id).
	Holder string `json:"-"`
}

// TargetStep is the outcome of one call.
type TargetStep struct {
	Call   string         `json:"call"`
	Result map[string]any `json:"result,omitempty"`
	Error  string         `json:"error,omitempty"`
}

// TargetResult is the outcome of a target session.
type TargetResult struct {
	Plugin string         `json:"plugin"`
	Device string         `json:"device"`
	Pre    []TargetStep   `json:"pre,omitempty"`
	Result map[string]any `json:"result,omitempty"`
	Post   []TargetStep   `json:"post,omitempty"`
	// Warnings: the device was only read, but could not be closed properly.
	Warnings []string `json:"warnings,omitempty"`
}

// TargetOpNames lists the supported generic operations.
func TargetOpNames() []string {
	out := make([]string, 0, len(TargetOps))
	for k := range TargetOps {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// pickTarget finds the debug-probe device when no plugin was named.
func (a *App) pickTarget(ctx context.Context, plug, dev, capName string) (device.Device, error) {
	if plug != "" {
		devs, err := a.pluginDevices(ctx, plug)
		if err != nil {
			return device.Device{}, err
		}
		return device.Select(devs, plug, dev)
	}
	all, _ := a.ListDevices(ctx)
	var cands []device.Device
	for _, d := range all {
		if d.Has(capName) {
			cands = append(cands, d)
		}
	}
	if dev != "" && len(cands) > 0 {
		return device.Find(cands, dev)
	}
	switch len(cands) {
	case 1:
		return cands[0], nil
	case 0:
		return device.Device{}, apperr.Newf(apperr.NotFound, "no device with capability %s found", capName)
	}
	ids := make([]string, len(cands))
	for i, c := range cands {
		ids[i] = c.ID
	}
	return device.Device{}, apperr.Newf(apperr.Ambiguous, "%d devices have %s (%s): name one with --plugin/--device", len(cands), capName, strings.Join(ids, ", "))
}

// changesFlash reports a method that erases or writes flash: one of
// FlashProgramming with a confirmation token of its own, or an erase.
func changesFlash(m *pluginv1.MethodSpec) bool {
	var schema struct {
		Properties map[string]any `json:"properties"`
	}
	_ = json.Unmarshal([]byte(m.GetArgsSchemaJson()), &schema)
	_, token := schema.Properties["confirm"]
	return m.GetCapability() == pluginv1.CapFlashProgramming && token || strings.Contains(m.GetName(), "erase")
}

// Target runs a generic target operation. Declared methods only; dangerous
// calls and dangerous session configuration need Confirm.
func (a *App) Target(ctx context.Context, req TargetRequest) (*TargetResult, error) {
	op, ok := TargetOps[req.Op]
	if !ok {
		return nil, apperr.Newf(apperr.InvalidArgument, "unknown target operation %q (have: %s)", req.Op, strings.Join(TargetOpNames(), ", "))
	}
	if req.Op == OpUSBPowerCycle {
		return a.usbPowerCycle(ctx, req)
	}
	d, err := a.pickTarget(ctx, req.Plugin, req.Device, op[0])
	if err != nil {
		return nil, err
	}
	b, err := a.Plugins.Get(ctx, d.PluginID)
	if err != nil {
		return nil, err
	}
	info := b.Info()
	declared := func(c TargetCall) (*pluginv1.MethodSpec, error) {
		for _, m := range info.GetMethods() {
			if m.GetCapability() == c.Capability && m.GetName() == c.Method {
				return m, nil
			}
		}
		return nil, apperr.Newf(apperr.Unsupported, "plugin %q does not support %s.%s", d.PluginID, c.Capability, c.Method)
	}
	main := TargetCall{Capability: op[0], Method: op[1], Args: req.Args}
	pre := append([]TargetCall{}, req.Pre...)
	post := append([]TargetCall{}, req.Post...)
	// Every call is authorized, then its arguments are validated, before the
	// device is opened: a refused or malformed request never touches hardware.
	prepare := func(c *TargetCall) error {
		spec, err := declared(*c)
		if err != nil {
			return err
		}
		c.dangerous = spec.GetDanger() != pluginv1.Danger_DANGER_SAFE
		if c.dangerous {
			act := policy.Action{Kind: policy.KindInvoke, Plugin: d.PluginID, Device: d.LocalID, Capability: c.Capability, Method: c.Method}
			if err := a.Policy.Authorize(act, req.Confirm); err != nil {
				return err
			}
		}
		return a.prepareArgs(spec, &c.Args, req.ConfineFiles)
	}
	if err := prepare(&main); err != nil {
		return nil, err
	}
	for _, calls := range [][]TargetCall{pre, post} {
		for i := range calls {
			if err := prepare(&calls[i]); err != nil {
				return nil, err
			}
			if spec, _ := declared(calls[i]); changesFlash(spec) {
				return nil, apperr.Newf(apperr.InvalidArgument, "%s.%s changes the flash and cannot run before or after another operation: only the plugin checks the image, the backup and the token of %q, and it does so after a pre call has already erased the chip. Run it as an operation of its own",
					calls[i].Capability, calls[i].Method, req.Op)
			}
		}
	}
	// changed: something was done that may have to be undone at the close.
	cfg, changed, err := a.prepareConfig(ctx, b, d, req.Config, pluginv1.ConfigUse_CONFIG_USE_CONTROL, req.Confirm)
	if err != nil {
		return nil, err
	}
	release, err := a.useDevice(d.ID, req.Holder)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := b.OpenDevice(ctx, d.LocalID, cfg); err != nil {
		return nil, fmt.Errorf("open %s: %w", d.ID, err)
	}

	run := func(c TargetCall) (map[string]any, error) {
		pb := &pluginv1.InvokeRequest{DeviceId: d.LocalID, Capability: c.Capability, Method: c.Method, ExpectIdentity: d.Expect}
		if len(c.Args) > 0 {
			if pb.Args, err = toStruct(c.Args); err != nil {
				return nil, err
			}
		}
		changed = changed || c.dangerous
		resp, err := plugin.Invoke(ctx, b, pb, c.dangerous)
		if err != nil {
			return nil, err
		}
		if resp.GetResult() == nil {
			return map[string]any{}, nil
		}
		return resp.GetResult().AsMap(), nil
	}
	res := &TargetResult{Plugin: d.PluginID, Device: d.LocalID}
	var mainErr error
	for _, c := range pre {
		r, err := run(c)
		st := TargetStep{Call: c.Capability + "." + c.Method, Result: r}
		if err != nil {
			st.Error = err.Error()
			mainErr = err
		}
		res.Pre = append(res.Pre, st)
		if mainErr != nil {
			break
		}
	}
	if mainErr == nil {
		res.Result, mainErr = run(main)
	}
	// Post calls restore the target; they run even after a failure.
	for _, c := range post {
		r, err := run(c)
		st := TargetStep{Call: c.Capability + "." + c.Method, Result: r}
		if err != nil {
			st.Error = err.Error()
		}
		res.Post = append(res.Post, st)
	}
	cctx := context.WithoutCancel(ctx)
	if cerr := b.CloseDevice(cctx, d.LocalID); cerr != nil {
		cerr = plugin.NotClosed(cctx, d.ID, cerr)
		if !changed {
			res.Warnings = append(res.Warnings, cerr.Error())
			return res, mainErr
		}
		return res, withCloseError(req.Op, mainErr, cerr)
	}
	return res, mainErr
}

// withCloseError adds a failed close to the outcome of an operation, which must
// not look as if it had failed itself.
func withCloseError(op string, err, cerr error) error {
	if err != nil {
		return errors.Join(err, cerr)
	}
	return apperr.Newf(apperr.UnknownOutcome, "%s succeeded, but %w", op, cerr)
}
