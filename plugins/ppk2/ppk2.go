// Package ppk2 is the hwlab plugin for the Nordic Power Profiler Kit II. The
// serial protocol lives in the protocol subpackage; this package turns it into
// the hwlab plugin service (discovery, lifecycle, capture, invoke).
package ppk2

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/serialio"
	"github.com/faronov/hwlab/internal/usbserial"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/ppk2/protocol"
)

// Nordic Semiconductor USB ids of the PPK2 (CDC-ACM).
const (
	VID = "1915"
	PID = "c00a"
)

const (
	metadataTimeout = 2 * time.Second
	// powerOffTimeout bounds switching the supply off, reconnects included.
	powerOffTimeout = 5 * time.Second
)

// Plugin implements pluginsdk.Plugin.
type Plugin struct {
	list usbserial.Lister
	open usbserial.Opener
	// offTimeout and writeTimeout are shortened by tests.
	offTimeout, writeTimeout time.Duration

	mu    sync.Mutex
	units map[string]*unit
}

// New returns a plugin using real serial ports.
func New() *Plugin { return NewWith(usbserial.List, usbserial.Open(115200)) }

// NewWith returns a plugin using the supplied port layer (for tests).
func NewWith(list usbserial.Lister, open usbserial.Opener) *Plugin {
	return &Plugin{list: list, open: open, units: map[string]*unit{}, offTimeout: powerOffTimeout, writeTimeout: writeTimeout}
}

func caps(ids ...string) []*pluginv1.Capability {
	out := make([]*pluginv1.Capability, len(ids))
	for i, id := range ids {
		out[i] = &pluginv1.Capability{Id: id, Version: 1}
	}
	return out
}

func deviceCaps() []*pluginv1.Capability {
	return caps(pluginv1.CapPowerMeasurement, pluginv1.CapPowerSource, pluginv1.CapDigitalCapture,
		pluginv1.CapTimedCapture, pluginv1.CapLiveRawStream)
}

// Info implements pluginsdk.Plugin.
func (p *Plugin) Info() *pluginv1.PluginInfo {
	return &pluginv1.PluginInfo{
		Id: "ppk2", Name: "Nordic Power Profiler Kit II", Vendor: "hwlab", Version: "0.1.0",
		Capabilities: deviceCaps(),
		Methods: []*pluginv1.MethodSpec{
			{Capability: pluginv1.CapPowerMeasurement, Name: "get_metadata", Description: "read calibration metadata", Danger: pluginv1.Danger_DANGER_SAFE},
			{Capability: pluginv1.CapPowerSource, Name: "set_voltage", Description: "set source-meter supply voltage (args: mv 800..5000)", Danger: pluginv1.Danger_DANGER_CONFIRM},
			{Capability: pluginv1.CapPowerSource, Name: "set_dut_power", Description: "switch the DUT supply on/off (args: on); once on it stays on, also after the run and when hwlab ends or is killed, until it is switched off", Danger: pluginv1.Danger_DANGER_CONFIRM},
		},
		// Driving a supply voltage into a DUT can destroy it. PrepareConfig
		// names what a configuration does whatever its spelling.
		DangerousConfigKeys: []string{"supply_mv", "dut_power"},
	}
}

// ListDevices implements pluginsdk.Plugin. One device is reported per
// physical PPK2 (grouped by USB serial number); the serial ports belonging to
// it are listed in the "ports" property.
func (p *Plugin) ListDevices(context.Context) ([]*pluginv1.Device, error) {
	infos, err := p.list()
	if err != nil {
		return nil, err
	}
	return devicesFrom(infos), nil
}

func devicesFrom(infos []usbserial.Info) []*pluginv1.Device {
	groups := map[string][]usbserial.Info{}
	for _, i := range usbserial.Match(infos, VID, PID) {
		id := i.SerialNumber
		if id == "" {
			id = i.Name
		}
		groups[id] = append(groups[id], i)
	}
	ids := make([]string, 0, len(groups))
	for id := range groups {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]*pluginv1.Device, 0, len(ids))
	for _, id := range ids {
		var names []string
		for _, i := range groups[id] {
			names = append(names, i.Name)
		}
		out = append(out, &pluginv1.Device{
			Id: id, Name: "Power Profiler Kit II", Serial: groups[id][0].SerialNumber, Transport: "usb-serial",
			Capabilities: deviceCaps(),
			Properties:   map[string]string{"ports": strings.Join(names, ","), "vid": VID, "pid": PID},
		})
	}
	return out
}

// PrepareConfig implements pluginsdk.ConfigPreparer.
func (p *Plugin) PrepareConfig(_ context.Context, id string, cfg map[string]any, use pluginv1.ConfigUse) (*pluginsdk.PreparedConfig, error) {
	if _, ok := cfg["port"]; ok {
		if _, err := p.candidatePorts(id, cfg); err != nil {
			return nil, err
		}
	}
	if use == pluginv1.ConfigUse_CONFIG_USE_CONTROL {
		mode, _ := cfg["mode"].(string)
		m, _ := protocol.ParseMode(mode)
		supply := m == protocol.ModeSource
		for _, k := range []string{"supply_mv", "voltage_mv", "dut_power", "keep_dut_power"} {
			_, ok := cfg[k]
			supply = supply || ok
		}
		if supply { // applied when a capture starts, which never happens here
			return nil, status.Error(codes.InvalidArgument, "source mode and the supply settings only take effect in a capture; this device is only controlled by calls: use PowerSource.set_voltage and then PowerSource.set_dut_power")
		}
		return &pluginsdk.PreparedConfig{Config: cfg}, nil
	}
	o, err := parseOptions(cfg)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return &pluginsdk.PreparedConfig{Config: o.effective(cfg), Dangers: o.dangers()}, nil
}

// candidatePorts returns the serial ports of the device. A "port" config value
// picks one of them; the port of another device is refused, since port names
// move between boards.
func (p *Plugin) candidatePorts(id string, cfg map[string]any) ([]string, error) {
	want, isStr := cfg["port"].(string)
	if cfg["port"] != nil && !isStr {
		return nil, status.Error(codes.InvalidArgument, "port must be a string")
	}
	infos, err := p.list()
	if err != nil {
		return nil, err
	}
	for _, d := range devicesFrom(infos) {
		if d.GetId() != id {
			continue
		}
		ports := strings.Split(d.GetProperties()["ports"], ",")
		if want == "" {
			return ports, nil
		}
		for _, name := range ports {
			if serialio.SamePort(want, name) {
				return []string{name}, nil
			}
		}
		return nil, status.Errorf(codes.InvalidArgument, "port %s does not belong to the selected PPK2 %q (its ports are %s); drop `port` or select the other device", want, id, strings.Join(ports, ", "))
	}
	return nil, status.Errorf(codes.NotFound, "ppk2 device %q not found (is it plugged in?)", id)
}

// OpenDevice implements pluginsdk.Plugin. The PPK2 enumerates two CDC
// interfaces; each candidate port is probed with GET_META_DATA and the one
// that answers is used.
func (p *Plugin) OpenDevice(ctx context.Context, id string, cfg map[string]any) error {
	u := p.unit(id)
	if err := u.acquire(ctx); err != nil {
		return err
	}
	defer u.release()
	if u.dev != nil {
		return fmt.Errorf("device %q already open", id)
	}
	if u.supply == supplyUnknown {
		if err := p.switchOff(u, nil); err != nil {
			return err
		}
	}
	d, err := p.connect(ctx, u, cfg)
	if err != nil {
		return err
	}
	u.dev = d
	return nil
}

func (p *Plugin) connect(ctx context.Context, u *unit, cfg map[string]any) (*device, error) {
	ports, err := p.candidatePorts(u.id, cfg)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, name := range ports {
		if err := ctx.Err(); err != nil {
			return nil, errors.Join(append(errs, err)...)
		}
		port, err := p.open(name)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		d := &device{p: p, u: u, name: name, port: port, cfg: cfg}
		// The name may have moved to another PPK2 since it was listed.
		if _, err = p.candidatePorts(u.id, map[string]any{"port": name}); err == nil {
			err = d.init(ctx)
		}
		if err == nil {
			return d, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", name, err))
		_ = d.close()
	}
	return nil, fmt.Errorf("ppk2 %q: no port answered: %w", u.id, errors.Join(errs...))
}

// CloseDevice implements pluginsdk.Plugin. A supply that was switched on
// explicitly or kept on stays on; an unknown one is switched off.
func (p *Plugin) CloseDevice(ctx context.Context, id string) error {
	u := p.unit(id)
	if err := u.acquire(ctx); err != nil {
		return err
	}
	defer u.release()
	d := u.dev
	if d == nil {
		return nil
	}
	if d.capturing {
		return errors.New("capture still running")
	}
	u.dev = nil
	var err error
	if u.supply == supplyUnknown {
		err = p.switchOff(u, d)
	}
	return errors.Join(err, d.close())
}

// StartCapture implements pluginsdk.Plugin.
func (p *Plugin) StartCapture(ctx context.Context, req pluginsdk.CaptureRequest, sink *pluginsdk.Sink) (pluginsdk.Capture, *pluginsdk.CaptureStart, error) {
	u := p.unit(req.DeviceID)
	if err := u.acquire(ctx); err != nil {
		return nil, nil, err
	}
	defer u.release()
	if u.dev == nil {
		return nil, nil, fmt.Errorf("device %q is not open", req.DeviceID)
	}
	for retried := false; ; retried = true {
		d, _, err := p.session(ctx, u)
		if err != nil {
			return nil, nil, err
		}
		c, st, energised, err := p.start(ctx, u, d, req, sink)
		if err == nil {
			return c, st, nil
		}
		// The port may have died since it was opened (unplug/replug): reconnect
		// once, but never after a command that powers the DUT.
		if retried || energised || !d.isLost() {
			return nil, nil, err
		}
	}
}

// Invoke implements pluginsdk.Plugin. Methods work on an open device, or open
// the port transiently when the device is not open.
func (p *Plugin) Invoke(ctx context.Context, req *pluginv1.InvokeRequest) (_ *pluginv1.InvokeResponse, retErr error) {
	args := req.GetArgs().AsMap()
	u := p.unit(req.GetDeviceId())
	if err := u.acquire(ctx); err != nil {
		return nil, err
	}
	defer u.release()
	d, done, err := p.session(ctx, u)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, done()) }()
	res := map[string]any{}
	switch req.GetCapability() + "." + req.GetMethod() {
	case pluginv1.CapPowerMeasurement + ".get_metadata":
		for k, v := range d.metadata.Raw {
			res[k] = v
		}
		res["calibration"] = calibration(d.metadata)
	case pluginv1.CapPowerSource + ".set_voltage":
		mv, ok := toInt(args["mv"])
		if !ok || mv < protocol.VddMinMV || mv > protocol.VddMaxMV {
			return nil, fmt.Errorf("set_voltage: mv must be in [%d,%d]", protocol.VddMinMV, protocol.VddMaxMV)
		}
		if err := p.setVoltage(ctx, u, d, mv); err != nil {
			return nil, err
		}
		if d.capturing {
			d.cap.supplyChanged(mv)
		}
		res["mv"] = mv
	case pluginv1.CapPowerSource + ".set_dut_power":
		on, ok := args["on"].(bool)
		if !ok {
			return nil, errors.New("set_dut_power: on must be a boolean")
		}
		if err := p.setPower(ctx, u, d, on); err != nil {
			return nil, err
		}
		res["on"] = on
	default:
		return nil, fmt.Errorf("unsupported method %s.%s", req.GetCapability(), req.GetMethod())
	}
	st, err := structpb.NewStruct(res)
	if err != nil {
		return nil, err
	}
	return &pluginv1.InvokeResponse{Result: st}, nil
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), n == float64(int(n))
	case int:
		return n, true
	case int64:
		return int(n), true
	}
	return 0, false
}
