// Package psp is the hwlab plugin for GW Instek PSP-series programmable DC
// power supplies (PSP-2010, PSP-405, PSP-603) over RS-232.
//
// The command/response codec lives in the protocol subpackage. The plugin is
// a control-only PowerSource: it reports status, sets voltage/limits and
// switches the output on or off. It advertises no capture capability;
// readback capture/polling into the timeline is deliberately deferred.
package psp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/psp/protocol"
)

const (
	// HostsEnv lists configured supplies as comma-separated name=port[@baud]
	// pairs, e.g. "psu=/dev/ttyUSB0". Serial ports are never probed unless
	// configured: sending L to an unknown device can disturb it.
	HostsEnv = "HWLAB_PSP_HOSTS"
	// FakeEnv set to a value other than "" or "0" adds an in-process SYNTHETIC
	// supply for demos and tests.
	FakeEnv = "HWLAB_PSP_FAKE"
	// FakeID is the device id of the synthetic supply.
	FakeID = "fake-psp"
)

// Entry is one supply the plugin can open.
type Entry struct {
	ID     string
	Path   string
	Baud   int
	Source string // "env" or "fake"
	Fake   bool
}

// Lister enumerates configured supplies.
type Lister func() ([]Entry, error)

// Opener opens the port of an entry at path and baud. Tests inject fakes.
type Opener func(e Entry, path string, baud int) (Port, error)

// Plugin implements pluginsdk.Plugin.
type Plugin struct {
	list Lister
	open Opener

	mu    sync.Mutex
	devs  map[string]*device
	locks map[string]*sync.Mutex // per-device-id serialisation of Open/Close/Invoke
}

type options struct {
	model      string
	profile    protocol.Profile
	path       string
	baud       int
	timeout    time.Duration
	dtr        bool
	offOnClose bool
}

// New returns the plugin for the supplies configured in the environment.
func New() *Plugin {
	return NewWith(func() ([]Entry, error) {
		es, err := parseHosts(os.Getenv(HostsEnv))
		if err != nil {
			return nil, err
		}
		if v := os.Getenv(FakeEnv); v != "" && v != "0" {
			es = append(es, Entry{ID: FakeID, Source: "fake", Fake: true, Baud: DefaultBaud})
		}
		return es, nil
	}, defaultOpen)
}

// NewWith injects enumeration and port opening (tests).
func NewWith(l Lister, o Opener) *Plugin {
	return &Plugin{list: l, open: o, devs: map[string]*device{}, locks: map[string]*sync.Mutex{}}
}

// idLock returns the mutex serialising operations for one configured device
// id, including transient invoke leases that open and close the port.
func (p *Plugin) idLock(id string) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.locks == nil {
		p.locks = map[string]*sync.Mutex{}
	}
	l := p.locks[id]
	if l == nil {
		l = &sync.Mutex{}
		p.locks[id] = l
	}
	return l
}

func defaultOpen(e Entry, path string, baud int) (Port, error) {
	if e.Fake {
		return newFakePSP(), nil
	}
	return OpenPort(path, baud)
}

func parseHosts(v string) ([]Entry, error) {
	var out []Entry
	var skipped []string
	for _, raw := range strings.Split(v, ",") {
		kv := strings.TrimSpace(raw)
		if kv == "" {
			continue
		}
		name, rest, ok := strings.Cut(kv, "=")
		name = strings.TrimSpace(name)
		rest = strings.TrimSpace(rest)
		if !ok || name == "" || rest == "" {
			skipped = append(skipped, fmt.Sprintf("%q (want name=port[@baud])", kv))
			continue
		}
		baud := DefaultBaud
		path := rest
		if idx := strings.LastIndex(rest, "@"); idx > 0 {
			if b, err := strconv.Atoi(rest[idx+1:]); err == nil {
				if b < 1 || b > 12_000_000 {
					skipped = append(skipped, fmt.Sprintf("%q (baud %d outside 1..12000000)", kv, b))
					continue
				}
				baud = b
				path = rest[:idx]
			}
		}
		if path == "" {
			skipped = append(skipped, fmt.Sprintf("%q (missing port)", kv))
			continue
		}
		out = append(out, Entry{ID: name, Path: path, Baud: baud, Source: "env"})
	}
	if len(skipped) > 0 {
		return out, fmt.Errorf("%s: invalid entries: %s", HostsEnv, strings.Join(skipped, "; "))
	}
	return out, nil
}

func caps() []*pluginv1.Capability {
	return []*pluginv1.Capability{{Id: pluginv1.CapPowerSource, Version: 1}}
}

func method(name, desc, schema string, danger pluginv1.Danger) *pluginv1.MethodSpec {
	return &pluginv1.MethodSpec{Capability: pluginv1.CapPowerSource, Name: name, Description: desc, Danger: danger, ArgsSchemaJson: schema}
}

// Info implements pluginsdk.Plugin.
func (p *Plugin) Info() *pluginv1.PluginInfo {
	return &pluginv1.PluginInfo{
		Id: "psp", Name: "GW Instek PSP programmable DC power supply", Vendor: "hwlab", Version: "0.1.0",
		Capabilities: caps(),
		Methods: []*pluginv1.MethodSpec{
			method("status", "one-shot readback snapshot: output voltage/current/power, limits, status flags and the raw L reply (not a capture)",
				`{"type":"object"}`, pluginv1.Danger_DANGER_SAFE),
			method("set_voltage", "set the output voltage setpoint (SV); mv in millivolts; model rating and output resolution enforced (PSP-603 20 mV step is specification-based, hardware-unverified); does not switch the output on",
				`{"type":"object","properties":{"mv":{"type":"integer","minimum":0,"maximum":60000,"description":"output setpoint in millivolts (PSP-2010: 0..20000 in 10 mV steps; PSP-405: 0..40000 in 10 mV; PSP-603: 0..60000 in 20 mV steps, hardware-unverified)"}},"required":["mv"],"additionalProperties":false}`,
				pluginv1.Danger_DANGER_CONFIRM),
			method("set_voltage_limit", "set the voltage limit (SU); integer volts; model rating enforced; may adjust the power limit",
				`{"type":"object","properties":{"v":{"type":"integer","minimum":0,"maximum":60,"description":"voltage limit in volts (PSP-2010: 0..20, PSP-405: 0..40, PSP-603: 0..60)"}},"required":["v"],"additionalProperties":false}`,
				pluginv1.Danger_DANGER_CONFIRM),
			method("set_current_limit", "set the current limit (SI); ma in milliamperes on the documented 10 mA grid; device may adjust power limit; PSP-2010 maximum representable setting is 9990 mA (rating 10 A); spec resolution is finer (2/5 mA) and raw finer requests are rounded by the device (SI 0.005 -> I0.01) rather than accepted by this method",
				`{"type":"object","properties":{"ma":{"type":"integer","minimum":0,"maximum":9990,"description":"current limit in milliamperes in 10 mA steps (PSP-2010: 0..9990 [rating 10 A, command ceiling 9.99 A], PSP-405: 0..5000, PSP-603: 0..3500)"}},"required":["ma"],"additionalProperties":false}`,
				pluginv1.Danger_DANGER_CONFIRM),
			method("set_power_limit", "set the power limit (SP); integer watts; the device may adjust the current limit",
				`{"type":"object","properties":{"w":{"type":"integer","minimum":0,"maximum":200,"description":"power limit in watts (all PSP models: 0..200)"}},"required":["w"],"additionalProperties":false}`,
				pluginv1.Danger_DANGER_CONFIRM),
			method("set_output", "switch the output on (KOE) or off (KOD); off is idempotent; remote mode locks the front panel until REM is pressed",
				`{"type":"object","properties":{"on":{"type":"boolean"}},"required":["on"],"additionalProperties":false}`,
				pluginv1.Danger_DANGER_CONFIRM),
		},
		// No DangerousConfigKeys: no capture or open applies a setpoint; only
		// explicit method calls change the output.
	}
}

// ListDevices implements pluginsdk.Plugin.
func (p *Plugin) ListDevices(context.Context) ([]*pluginv1.Device, error) {
	es, err := p.list()
	if err != nil {
		return nil, err
	}
	out := make([]*pluginv1.Device, 0, len(es))
	for _, e := range es {
		transport := "serial"
		props := map[string]string{
			"source": e.Source,
			"path":   e.Path,
			"baud":   strconv.Itoa(e.Baud),
		}
		name := "GW Instek PSP power supply"
		if e.Fake {
			transport = "fake"
			props["synthetic"] = "true"
			props["path"] = ""
			name = "GW Instek PSP power supply (synthetic)"
		}
		out = append(out, &pluginv1.Device{
			Id: e.ID, Name: name, Transport: transport, Capabilities: caps(), Properties: props,
		})
	}
	return out, nil
}

func (p *Plugin) find(id string) (Entry, error) {
	es, err := p.list()
	if err != nil {
		return Entry{}, status.Errorf(codes.Unavailable, "list configured PSP supplies: %v", err)
	}
	for _, e := range es {
		if e.ID == id {
			return e, nil
		}
	}
	return Entry{}, status.Errorf(codes.NotFound,
		"psp device %q is not configured: list it in %s as name=port[@baud] (e.g. psu=/dev/ttyUSB0) or enable %s", id, HostsEnv, FakeEnv)
}

func defaultOptions(e Entry) options {
	baud := e.Baud
	if baud == 0 {
		baud = DefaultBaud
	}
	prof := protocol.DefaultProfile()
	return options{
		model:   prof.ID,
		profile: prof,
		path:    e.Path,
		baud:    baud,
		timeout: DefaultTimeout,
		dtr:     true,
	}
}

func parseOptions(base options, cfg map[string]any) (options, error) {
	o := base
	allowed := map[string]bool{
		"model": true, "baud": true, "timeout_ms": true, "port": true, "path": true, "dtr": true, "off_on_close": true,
	}
	for k := range cfg {
		if !allowed[k] {
			return o, fmt.Errorf("unknown config key %q", k)
		}
	}
	if v, ok := cfg["model"]; ok {
		s, isStr := v.(string)
		if !isStr || s == "" {
			return o, errors.New("model must be a non-empty string")
		}
		prof, found := protocol.ProfileFor(s)
		if !found {
			return o, fmt.Errorf("unknown model %q (want psp-2010, psp-405 or psp-603)", s)
		}
		o.profile = prof
		o.model = prof.ID
	}
	if v, ok := cfg["baud"]; ok {
		b, isInt := toInt(v)
		if !isInt || b < 1 || b > 12_000_000 {
			return o, fmt.Errorf("baud %v: want 1..12000000", v)
		}
		o.baud = b
	}
	if v, ok := cfg["timeout_ms"]; ok {
		ms, isInt := toInt(v)
		if !isInt || ms < 1 || ms > 60_000 {
			return o, fmt.Errorf("timeout_ms %v: want 1..60000", v)
		}
		o.timeout = time.Duration(ms) * time.Millisecond
	}
	var cfgPath string
	for _, k := range []string{"path", "port"} {
		v, ok := cfg[k]
		if !ok {
			continue
		}
		s, isStr := v.(string)
		if !isStr || s == "" {
			return o, fmt.Errorf("%s must be a non-empty string", k)
		}
		if cfgPath != "" && cfgPath != s {
			return o, fmt.Errorf("path %q and port %q disagree", cfgPath, s)
		}
		cfgPath = s
	}
	if cfgPath != "" {
		o.path = cfgPath
	}
	if v, ok := cfg["dtr"]; ok {
		b, isBool := v.(bool)
		if !isBool {
			return o, errors.New("dtr must be true or false")
		}
		o.dtr = b
	}
	if v, ok := cfg["off_on_close"]; ok {
		b, isBool := v.(bool)
		if !isBool {
			return o, errors.New("off_on_close must be true or false")
		}
		o.offOnClose = b
	}
	return o, nil
}

// pluginError maps device context errors to gRPC Canceled/DeadlineExceeded and
// other transport/verification failures to Unavailable.
func pluginError(err error) error {
	if errors.Is(err, context.Canceled) {
		return status.Error(codes.Canceled, err.Error())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return status.Error(codes.DeadlineExceeded, err.Error())
	}
	return status.Error(codes.Unavailable, err.Error())
}

// OpenDevice implements pluginsdk.Plugin.
func (p *Plugin) OpenDevice(ctx context.Context, id string, cfg map[string]any) error {
	l := p.idLock(id)
	l.Lock()
	defer l.Unlock()
	if err := ctx.Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	e, err := p.find(id)
	if err != nil {
		return err
	}
	opts, err := parseOptions(defaultOptions(e), cfg)
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	d, err := openDeviceContext(ctx, p.open, e, opts)
	if err != nil {
		return pluginError(err)
	}
	p.mu.Lock()
	old := p.devs[id]
	p.devs[id] = d
	p.mu.Unlock()
	if old != nil {
		// Still holding the per-id lock: close/off_on_close runs before any
		// later Invoke/Close/Open on the new device can start.
		_ = old.close()
	}
	return nil
}

// CloseDevice implements pluginsdk.Plugin.
func (p *Plugin) CloseDevice(_ context.Context, id string) error {
	l := p.idLock(id)
	l.Lock()
	defer l.Unlock()
	p.mu.Lock()
	d := p.devs[id]
	delete(p.devs, id)
	p.mu.Unlock()
	if d == nil {
		return nil
	}
	if err := d.close(); err != nil {
		return status.Errorf(codes.Unavailable, "close %s: %v", id, err)
	}
	return nil
}

func (p *Plugin) device(id string) *device {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.devs[id]
}

// leaseLocked returns the open device or opens one for a single invoke, so
// `hwlab invoke psp/psu ...` works without a prior experiment opening it.
// The caller must hold the device id lock.
func (p *Plugin) leaseLocked(ctx context.Context, id string) (*device, func(), error) {
	if d := p.device(id); d != nil {
		return d, func() {}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, status.FromContextError(err).Err()
	}
	e, err := p.find(id)
	if err != nil {
		return nil, nil, err
	}
	d, err := openDeviceContext(ctx, p.open, e, defaultOptions(e))
	if err != nil {
		return nil, nil, pluginError(err)
	}
	return d, func() { _ = d.close() }, nil
}

// StartCapture implements pluginsdk.Plugin. The MVP is control-only.
func (p *Plugin) StartCapture(context.Context, pluginsdk.CaptureRequest, *pluginsdk.Sink) (pluginsdk.Capture, *pluginsdk.CaptureStart, error) {
	return nil, nil, status.Error(codes.Unimplemented, "psp is a control-only PowerSource in this version; readback capture is deferred (use status for a snapshot)")
}

// Invoke implements pluginsdk.Plugin.
func (p *Plugin) Invoke(ctx context.Context, req *pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if req.GetCapability() != pluginv1.CapPowerSource {
		return nil, status.Errorf(codes.Unimplemented, "capability %q is not supported (only PowerSource)", req.GetCapability())
	}
	args := req.GetArgs().AsMap()
	if args == nil {
		args = map[string]any{}
	}
	l := p.idLock(req.GetDeviceId())
	l.Lock()
	if err := ctx.Err(); err != nil {
		l.Unlock()
		return nil, status.FromContextError(err).Err()
	}
	d, releaseDevice, err := p.leaseLocked(ctx, req.GetDeviceId())
	if err != nil {
		l.Unlock()
		return nil, err
	}
	defer func() {
		releaseDevice()
		l.Unlock()
	}()

	res, err := invokeMethod(ctx, d, req.GetMethod(), args)
	if err != nil {
		return nil, err
	}
	s, err := structpb.NewStruct(res)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &pluginv1.InvokeResponse{Result: s}, nil
}

func invokeMethod(ctx context.Context, d *device, method string, args map[string]any) (map[string]any, error) {
	switch method {
	case "status":
		if err := onlyArgs(method, args); err != nil {
			return nil, err
		}
		st, err := d.statusCtx(ctx)
		if err != nil {
			return nil, pluginError(err)
		}
		return st.Map(), nil

	case "set_voltage":
		if err := onlyArgs(method, args, "mv"); err != nil {
			return nil, err
		}
		mv, err := intArg(args, "mv")
		if err != nil {
			return nil, err
		}
		if err := d.rating.ValidateVoltageMV(mv); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "set_voltage: %v", err)
		}
		return apply(ctx, d, protocol.SetVoltage(mv), "mv", mv, "voltage_v", func(st protocol.Status) any { return st.VoltageV },
			func(st protocol.Status) bool {
				if st.OutputOn {
					// V readback is the loaded output while on; only the
					// off-state readback is a clamped setpoint check.
					return true
				}
				expectedMV := mv
				if limit := st.VoltageLimitV * 1000; expectedMV > limit {
					expectedMV = limit
				}
				return math.Abs(st.VoltageV-float64(expectedMV)/1000) <= 0.0005
			})

	case "set_voltage_limit":
		if err := onlyArgs(method, args, "v"); err != nil {
			return nil, err
		}
		v, err := intArg(args, "v")
		if err != nil {
			return nil, err
		}
		if err := d.rating.ValidateVoltageLimit(v); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "set_voltage_limit: %v", err)
		}
		return apply(ctx, d, protocol.SetVoltageLimit(v), "v", v, "voltage_limit_v", func(st protocol.Status) any { return st.VoltageLimitV },
			func(st protocol.Status) bool { return st.VoltageLimitV == v })

	case "set_current_limit":
		if err := onlyArgs(method, args, "ma"); err != nil {
			return nil, err
		}
		ma, err := intArg(args, "ma")
		if err != nil {
			return nil, err
		}
		if err := d.rating.ValidateCurrentMA(ma); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "set_current_limit: %v", err)
		}
		return apply(ctx, d, protocol.SetCurrentLimit(ma), "ma", ma, "current_limit_a", func(st protocol.Status) any { return st.CurrentLimitA },
			func(st protocol.Status) bool { return math.Abs(st.CurrentLimitA-float64(ma)/1000) <= 0.0005 })

	case "set_power_limit":
		if err := onlyArgs(method, args, "w"); err != nil {
			return nil, err
		}
		w, err := intArg(args, "w")
		if err != nil {
			return nil, err
		}
		if err := d.rating.ValidatePowerW(w); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "set_power_limit: %v", err)
		}
		return apply(ctx, d, protocol.SetPowerLimit(w), "w", w, "power_limit_w", func(st protocol.Status) any { return st.PowerLimitW },
			func(st protocol.Status) bool {
				expected := w
				if expected > d.rating.MaxPowerW {
					expected = d.rating.MaxPowerW
				}
				// The supply caps P at the U-limit * max current setting
				// (observed SP 200: P199 at U20, P49 at U5).
				capacity := int(math.Floor(float64(st.VoltageLimitV) * float64(d.rating.MaxCurrentSettingMA) / 1000.0))
				if expected > capacity {
					expected = capacity
				}
				return st.PowerLimitW == expected
			})

	case "set_output":
		if err := onlyArgs(method, args, "on"); err != nil {
			return nil, err
		}
		on, ok := args["on"].(bool)
		if !ok {
			return nil, status.Error(codes.InvalidArgument, "set_output: on must be a boolean")
		}
		st, err := d.setOutputCtx(ctx, on)
		if err != nil {
			return nil, pluginError(err)
		}
		return setterResult(st, "on", on, "output_on", st.OutputOn), nil

	default:
		return nil, status.Errorf(codes.Unimplemented, "method %q is not supported on PowerSource", method)
	}
}

// onlyArgs enforces the additionalProperties=false contract declared by the
// method argument schemas.
func onlyArgs(method string, args map[string]any, allowed ...string) error {
	ok := make(map[string]bool, len(allowed))
	for _, k := range allowed {
		ok[k] = true
	}
	for k := range args {
		if !ok[k] {
			return status.Errorf(codes.InvalidArgument, "%s: unknown argument %q", method, k)
		}
	}
	return nil
}

func apply(ctx context.Context, d *device, command, key string, value any, effectiveKey string, effective func(protocol.Status) any, verify func(protocol.Status) bool) (map[string]any, error) {
	st, err := d.executeVerifiedCtx(ctx, command, fmt.Sprintf("%s=%v", key, value), verify)
	if err != nil {
		return nil, pluginError(err)
	}
	return setterResult(st, key, value, effectiveKey, effective(st)), nil
}

// setterResult keeps the requested key/value as a top-level compatibility
// field and returns explicit requested/effective maps plus the full post-
// command status. Effective values come from the device's L reply, so a
// clamped or coupled limit is visible instead of echoing only the request.
func setterResult(st protocol.Status, key string, requested any, effectiveKey string, effective any) map[string]any {
	return map[string]any{
		key:         requested,
		"requested": map[string]any{key: requested},
		"effective": map[string]any{effectiveKey: effective},
		"status":    st.Map(),
	}
}

func intArg(args map[string]any, key string) (int, error) {
	v, ok := args[key]
	if !ok {
		return 0, status.Errorf(codes.InvalidArgument, "missing argument %q", key)
	}
	n, isInt := toInt(v)
	if !isInt {
		return 0, status.Errorf(codes.InvalidArgument, "%s must be an integer, got %v", key, v)
	}
	return n, nil
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n < math.MinInt32 || n > math.MaxInt32 {
			return 0, false
		}
		return int(n), true
	case float32:
		return toInt(float64(n))
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		if n < math.MinInt32 || n > math.MaxInt32 {
			return 0, false
		}
		return int(n), true
	}
	return 0, false
}
