// Package lpm01a is the hwlab plugin for the ST X-NUCLEO-LPM01A "PowerShield"
// board: it supplies a target with 1.8 to 3.3 V and measures the current of
// what it supplies. The shell and the data stream are in the protocol
// subpackage, a model of the board is in sim; this package does discovery, the
// supply, captures and calls. See docs/adr/0055-lpm01a-powershield.md.
package lpm01a

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/usbserial"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/lpm01a/protocol"
	"github.com/faronov/hwlab/plugins/lpm01a/sim"
)

// USB identity of ST's "STM32 Virtual COM Port". UM2269 4.1 only says that the
// board appears as "STMicroelectronics Virtual COM port" and gives no numbers,
// so this is unverified. Many other STM32 devices use the same identity: a
// listed device is a candidate until it has answered "powershield".
const (
	VID = "0483"
	PID = "5740"
)

// SimEnv ("1") adds a synthetic board with the id SimID.
const (
	SimEnv = "HWLAB_LPM01A_SIM"
	SimID  = "SIM"
)

const (
	defaultRateHz = 10_000
	supplyNote    = "the board supplies the target (1.8-3.3 V) and measures only what it supplies; it cannot measure a target that runs on its own supply"
)

// Plugin implements pluginsdk.Plugin.
type Plugin struct {
	list usbserial.Lister
	open usbserial.Opener
	t    timing

	mu    sync.Mutex
	units map[string]*unit
}

// timing holds the time limits; tests shorten them.
type timing struct {
	write, answer, more, off, stop, stall time.Duration
}

func defaultTiming() timing {
	return timing{
		write:  2 * time.Second,        // one command
		answer: 2 * time.Second,        // its first line
		more:   500 * time.Millisecond, // the lines after that
		off:    5 * time.Second,        // switching the supply off, reconnects included
		stop:   3 * time.Second,        // the rest of a stream after "stop"
		stall:  5 * time.Second,        // silence within a stream
	}
}

// New returns a plugin using real serial ports, and the synthetic board when
// SimEnv asks for it.
func New() *Plugin {
	list, open := usbserial.Lister(usbserial.List), usbserial.Open(protocol.BaudRate)
	if os.Getenv(SimEnv) == "1" {
		list, open = withSim(list, open)
	}
	return NewWith(list, open)
}

func withSim(list usbserial.Lister, open usbserial.Opener) (usbserial.Lister, usbserial.Opener) {
	board := sim.New()
	return func() ([]usbserial.Info, error) {
			infos, err := list()
			return append(infos, usbserial.Info{Name: SimID, VID: VID, PID: PID, SerialNumber: SimID}), err
		}, func(name string) (usbserial.Port, error) {
			if name == SimID {
				return board.Open()
			}
			return open(name)
		}
}

// NewWith returns a plugin using the supplied port layer.
func NewWith(list usbserial.Lister, open usbserial.Opener) *Plugin {
	return &Plugin{list: list, open: open, t: defaultTiming(), units: map[string]*unit{}}
}

func deviceCaps() []*pluginv1.Capability {
	var out []*pluginv1.Capability
	for _, id := range []string{pluginv1.CapPowerMeasurement, pluginv1.CapPowerSource, pluginv1.CapTimedCapture, pluginv1.CapLiveRawStream} {
		out = append(out, &pluginv1.Capability{Id: id, Version: 1})
	}
	return out
}

// Info implements pluginsdk.Plugin.
func (p *Plugin) Info() *pluginv1.PluginInfo {
	const none = `{"type":"object","additionalProperties":false}`
	mv := fmt.Sprintf(`"mv":{"type":"integer","minimum":%d,"maximum":%d,"description":"supply voltage in mV"}`, protocol.MinMV, protocol.MaxMV)
	return &pluginv1.PluginInfo{
		Id: "lpm01a", Name: "ST X-NUCLEO-LPM01A PowerShield (supplies the target 1.8-3.3 V and measures only what it supplies)",
		Vendor: "hwlab", Version: "0.1.0", Capabilities: deviceCaps(),
		Methods: []*pluginv1.MethodSpec{
			{Capability: pluginv1.CapPowerMeasurement, Name: "info", Danger: pluginv1.Danger_DANGER_SAFE, ArgsSchemaJson: none,
				Description: "board id, firmware version and status; never switches the output. Reading the status releases an error the board shows (red LED)"},
			{Capability: pluginv1.CapPowerMeasurement, Name: "measure_static", Danger: pluginv1.Danger_DANGER_SAFE, ArgsSchemaJson: none,
				Description: "one averaged current of a target that draws a constant current (2 nA to 200 mA, steady within 10 %); takes 0.1 to 8 s. The output must already be on (PowerSource.set_dut_power)"},
			{Capability: pluginv1.CapPowerSource, Name: "get_output", Danger: pluginv1.Danger_DANGER_SAFE, ArgsSchemaJson: none,
				Description: "read back the voltage setting and whether the target is powered; puts the board under host control (its buttons stop working) for the time of the call"},
			{Capability: pluginv1.CapPowerSource, Name: "set_voltage", Danger: pluginv1.Danger_DANGER_CONFIRM,
				Description:    "set the supply voltage; a target that is powered gets it at once. Does not switch the output on",
				ArgsSchemaJson: `{"type":"object","properties":{` + mv + `},"required":["mv"],"additionalProperties":false}`},
			{Capability: pluginv1.CapPowerSource, Name: "set_dut_power", Danger: pluginv1.Danger_DANGER_CONFIRM,
				Description:    "switch the target supply on (needs mv) or off. In a run it goes off again when the device is closed, unless keep_dut_power is set; after a single call it stays on, also when hwlab ends, until it is switched off",
				ArgsSchemaJson: `{"type":"object","properties":{"on":{"type":"boolean"},` + mv + `},"required":["on"],"additionalProperties":false}`},
		},
		DangerousConfigKeys: []string{"supply_mv", "dut_power", "keep_dut_power"},
	}
}

// ListDevices implements pluginsdk.Plugin. It only reads the USB descriptors:
// no port is opened.
func (p *Plugin) ListDevices(context.Context) ([]*pluginv1.Device, error) {
	ports, err := p.ports()
	if err != nil {
		return nil, err
	}
	var out []*pluginv1.Device
	for _, id := range slices.Sorted(maps.Keys(ports)) {
		i := ports[id]
		d := &pluginv1.Device{Id: id, Name: "STM32 virtual COM port, possibly an X-NUCLEO-LPM01A", Serial: i.SerialNumber, Transport: "usb-serial",
			Capabilities: deviceCaps(), Properties: map[string]string{"port": i.Name, "vid": VID, "pid": PID, "supply": supplyNote,
				"identity": "unconfirmed: other STM32 devices have the same USB id; confirm with PowerMeasurement.info"}}
		if id == SimID {
			d.Name, d.Transport = "SYNTHETIC X-NUCLEO-LPM01A", "virtual"
			d.Properties["identity"] = "synthetic"
		}
		out = append(out, d)
	}
	return out, nil
}

// ports maps device ids to ports.
func (p *Plugin) ports() (map[string]usbserial.Info, error) {
	infos, err := p.list()
	if err != nil {
		return nil, err
	}
	out := map[string]usbserial.Info{}
	for _, i := range usbserial.Match(infos, VID, PID) {
		id := i.SerialNumber
		if id == "" {
			id = i.Name
		}
		if _, ok := out[id]; !ok {
			out[id] = i
		}
	}
	return out, nil
}

// options are the settings of a capture.
type options struct {
	rateHz int
	mv     int // supply voltage; 0 when the capture leaves the supply alone
	power  bool
	keep   bool
}

func parseOptions(cfg map[string]any) (options, error) {
	o := options{rateHz: defaultRateHz}
	for k, v := range cfg {
		n, isInt := toInt(v)
		b, isBool := v.(bool)
		switch k {
		case "sample_rate_hz":
			if !isInt || !protocol.ValidRate(n) {
				return o, fmt.Errorf("sample_rate_hz must be one of %v, got %v", protocol.Rates, v)
			}
			o.rateHz = n
		case "supply_mv":
			if !isInt || !validMV(n) {
				return o, fmt.Errorf("supply_mv must be an integer in [%d,%d], got %v", protocol.MinMV, protocol.MaxMV, v)
			}
			o.mv = n
		case "dut_power":
			if !isBool {
				return o, fmt.Errorf("dut_power must be true or false, got %v", v)
			}
			o.power = b
		case "keep_dut_power":
			if !isBool {
				return o, fmt.Errorf("keep_dut_power must be true or false, got %v", v)
			}
			o.keep = b
		case "mode":
			if v != "dynamic" {
				return o, fmt.Errorf("mode %v: a capture uses the dynamic mode; for one averaged value call PowerMeasurement.measure_static", v)
			}
		default:
			return o, fmt.Errorf("unknown setting %q (sample_rate_hz, supply_mv, dut_power, keep_dut_power, mode)", k)
		}
	}
	_, given := cfg["dut_power"]
	switch {
	case o.mv != 0 && !given:
		o.power = true
	case o.mv != 0 && !o.power:
		return o, errors.New("supply_mv has no effect with dut_power: false; to change the voltage of a running target call PowerSource.set_voltage")
	case o.power && o.mv == 0:
		return o, fmt.Errorf("dut_power powers the target and needs an explicit supply_mv in [%d,%d]; no voltage is assumed", protocol.MinMV, protocol.MaxMV)
	}
	return o, nil
}

func validMV(mv int) bool { return mv >= protocol.MinMV && mv <= protocol.MaxMV }

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), n == float64(int(n))
	case int:
		return n, true
	}
	return 0, false
}

// PrepareConfig implements pluginsdk.ConfigPreparer.
func (p *Plugin) PrepareConfig(_ context.Context, _ string, cfg map[string]any, use pluginv1.ConfigUse) (*pluginsdk.PreparedConfig, error) {
	out := &pluginsdk.PreparedConfig{Config: map[string]any{}}
	danger := func(key, format string, a ...any) {
		out.Dangers = append(out.Dangers, &pluginv1.ConfigDanger{Key: key, Description: fmt.Sprintf(format, a...)})
	}
	o, err := parseOptions(cfg)
	if use == pluginv1.ConfigUse_CONFIG_USE_CONTROL {
		for _, k := range []string{"supply_mv", "dut_power"} {
			if _, ok := cfg[k]; ok {
				err = fmt.Errorf("%s only takes effect in a capture; this device is only controlled by calls: use PowerSource.set_dut_power with mv", k)
			}
		}
	}
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	maps.Copy(out.Config, cfg)
	out.Config["keep_dut_power"] = o.keep
	if use == pluginv1.ConfigUse_CONFIG_USE_CONTROL {
		if o.keep {
			danger("keep_dut_power", "a target supply switched on by a step stays on after the run")
		}
		return out, nil
	}
	out.Config["sample_rate_hz"], out.Config["dut_power"] = float64(o.rateHz), o.power
	if o.power {
		danger("supply_mv", "sets the target supply to %d mV", o.mv)
		danger("dut_power", "switches the target supply on; the target must have no other supply")
		if o.keep {
			danger("keep_dut_power", "leaves the target supply on after the capture")
		}
	}
	return out, nil
}

// OpenDevice implements pluginsdk.Plugin. It identifies the board and leaves it
// in standalone mode; host control is taken when something needs it.
func (p *Plugin) OpenDevice(ctx context.Context, id string, cfg map[string]any) error {
	o, err := parseOptions(cfg)
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	u := p.unit(id)
	if err := u.acquire(ctx); err != nil {
		return err
	}
	defer u.release()
	if u.open {
		return fmt.Errorf("device %q is already open", id)
	}
	if _, err := p.session(ctx, u); err != nil {
		return err
	}
	u.open, u.cfg, u.keep = true, cfg, o.keep
	return nil
}

// CloseDevice implements pluginsdk.Plugin. A supply that was switched on while
// the device was open goes off, unless keep_dut_power was set.
func (p *Plugin) CloseDevice(ctx context.Context, id string) error {
	u := p.unit(id)
	if err := u.acquire(ctx); err != nil {
		return err
	}
	defer u.release()
	if !u.open {
		return nil
	}
	if u.cap != nil {
		return errors.New("capture still running")
	}
	if u.owned || u.out == outUncertain {
		// A device that could not be switched off stays open, so that closing
		// it is tried again.
		if _, err := p.switchOff(u); err != nil {
			return err
		}
	}
	u.open, u.cfg, u.keep = false, nil, false
	p.hangUp(u)
	return nil
}

// Invoke implements pluginsdk.Plugin. On a device that is not open it connects
// for the time of the call.
func (p *Plugin) Invoke(ctx context.Context, req *pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
	var run func(context.Context, *unit, *link) (map[string]any, error)
	args := req.GetArgs().AsMap()
	switch name := req.GetCapability() + "." + req.GetMethod(); name {
	case pluginv1.CapPowerMeasurement + ".info":
		run = p.info
	case pluginv1.CapPowerMeasurement + ".measure_static":
		run = p.measureStatic
	case pluginv1.CapPowerSource + ".get_output":
		run = p.getOutput
	case pluginv1.CapPowerSource + ".set_voltage", pluginv1.CapPowerSource + ".set_dut_power":
		mv, isInt := toInt(args["mv"])
		on, isBool := args["on"].(bool)
		voltage := strings.HasSuffix(name, ".set_voltage")
		if !voltage && !isBool {
			return nil, status.Error(codes.InvalidArgument, "set_dut_power: on must be true or false")
		}
		if (voltage || on || args["mv"] != nil) && (!isInt || !validMV(mv)) {
			return nil, status.Errorf(codes.InvalidArgument, "%s needs mv, an integer in [%d,%d]; no voltage is assumed", req.GetMethod(), protocol.MinMV, protocol.MaxMV)
		}
		run = func(ctx context.Context, u *unit, l *link) (map[string]any, error) {
			if voltage {
				return p.setVoltageCall(ctx, u, l, mv)
			}
			return p.setPowerCall(ctx, u, l, on, mv)
		}
	default:
		return nil, status.Errorf(codes.Unimplemented, "unsupported method %s", name)
	}
	u := p.unit(req.GetDeviceId())
	if err := u.acquire(ctx); err != nil {
		return nil, err
	}
	defer u.release()
	if u.cap != nil {
		return nil, status.Error(codes.FailedPrecondition, "a capture runs on this board and owns its connection; stop the capture first (that also switches off a supply it switched on)")
	}
	l, err := p.session(ctx, u)
	if err != nil {
		return nil, err
	}
	if !u.open {
		defer p.hangUp(u)
	}
	res, err := run(ctx, u, l)
	if err != nil {
		return nil, err
	}
	st, err := structpb.NewStruct(res)
	if err != nil {
		return nil, err
	}
	return &pluginv1.InvokeResponse{Result: st}, nil
}

// info asks only what works in standalone mode.
func (p *Plugin) info(ctx context.Context, u *unit, l *link) (map[string]any, error) {
	st, err := l.query(ctx, protocol.CmdStatus, nil)
	if err != nil {
		return nil, err
	}
	res := map[string]any{"board_id": l.boardID, "firmware": l.firmware, "status": st, "port": l.name, "supply": supplyNote}
	if !statusOK(st) {
		res["status_note"] = "reading the status has released this error on the board"
	}
	if u.out == outOn || u.out == outOff {
		res["output_last_known"] = map[outState]string{outOn: "on", outOff: "off"}[u.out]
	}
	return res, nil
}

func statusOK(s string) bool { return strings.EqualFold(strings.TrimSpace(s), "ok") }
