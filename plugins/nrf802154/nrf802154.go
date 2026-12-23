// Package nrf802154 is the hwlab plugin for the Nordic "nRF Sniffer for
// 802.15.4" firmware running on an nRF52840 DK or dongle. It captures raw
// IEEE 802.15.4 frames over the firmware's USB serial shell, writes a pcapng
// artifact (link type 283, 802.15.4 TAP, so channel/RSSI/LQI are visible in
// Wireshark) and streams packet events into the session timeline. tshark is an
// optional decoding layer; raw capture never needs it.
//
// The zigbee-rs radio lab firmware speaks the same protocol plus a guarded
// "transmit" extension (protocol/radiolab.go); the plugin detects it with a
// version probe and offers PacketInjection.transmit only on that firmware.
// The dongle's Open DFU bootloader is listed as its own device so firmware
// can be (re)flashed with FlashProgramming.dfu_program.
package nrf802154

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/decode"
	"github.com/faronov/hwlab/internal/progarg"
	"github.com/faronov/hwlab/internal/serialio"
	"github.com/faronov/hwlab/internal/usbserial"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/plugins/nrf802154/protocol"
)

// Nordic Semiconductor's USB vendor id and the product id of the sniffer
// firmware. Other Nordic CDC devices are only offered as candidates when no
// confirmed sniffer is present. The PPK2 belongs to the ppk2 plugin.
const (
	nordicVID  = "1915"
	snifferPID = "154b"
	ppk2PID    = "c00a"
)

// Valid IEEE 802.15.4 2.4 GHz channels.
const (
	MinChannel = protocol.MinChannel
	MaxChannel = protocol.MaxChannel
)

// Plugin implements pluginsdk.Plugin.
type Plugin struct {
	list  usbserial.Lister
	open  usbserial.Opener
	dec   *decode.Tshark
	quiet time.Duration // command quiet period override (tests); 0 = default

	mu       sync.Mutex
	busy     map[string]bool // serial port -> in use by a capture or scan
	cfg      map[string]map[string]any
	captures map[string]*capture          // serial port -> running capture
	firmware map[string]protocol.Firmware // serial port -> last version probe

	txl       txLimiter
	auditMu   sync.Mutex
	auditDir  string // transmit audit directory override (tests)
	dfuLogDir string // DFU transcript directory override (tests)

	dfuTimeout time.Duration // per-response DFU timeout override (tests); 0 = default
}

// New returns the plugin with real serial enumeration.
func New() *Plugin { return NewWith(usbserial.List, usbserial.Open(115200), &decode.Tshark{}) }

// NewWith injects the port lister, opener and decoder (tests).
func NewWith(list usbserial.Lister, open usbserial.Opener, dec *decode.Tshark) *Plugin {
	return &Plugin{list: list, open: open, dec: dec, busy: map[string]bool{}, cfg: map[string]map[string]any{},
		captures: map[string]*capture{}, firmware: map[string]protocol.Firmware{}}
}

func (p *Plugin) config(id string) map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg[id]
}

// activeCapture returns the capture streaming from port, if any.
func (p *Plugin) activeCapture(port string) *capture {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.captures[port]
}

func (p *Plugin) setCapture(port string, c *capture) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c == nil {
		delete(p.captures, port)
	} else {
		p.captures[port] = c
	}
}

func (p *Plugin) rememberFirmware(port string, fw protocol.Firmware) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.firmware[port] = fw
}

func (p *Plugin) knownFirmware(port string) (protocol.Firmware, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fw, ok := p.firmware[port]
	return fw, ok
}

func caps(ids ...string) []*pluginv1.Capability {
	out := make([]*pluginv1.Capability, len(ids))
	for i, id := range ids {
		out[i] = &pluginv1.Capability{Id: id, Version: 1}
	}
	return out
}

// Info implements pluginsdk.Plugin.
func (p *Plugin) Info() *pluginv1.PluginInfo {
	return &pluginv1.PluginInfo{
		Id: "nrf802154", Name: "Nordic IEEE 802.15.4 sniffer", Vendor: "hwlab", Version: "0.3.0",
		Capabilities: caps(pluginv1.CapPacketCapture, pluginv1.CapTimedCapture, pluginv1.CapArtifactExport, pluginv1.CapProtocolDecode,
			pluginv1.CapPacketInjection, pluginv1.CapFlashProgramming),
		Methods: []*pluginv1.MethodSpec{
			{Capability: pluginv1.CapPacketCapture, Name: "firmware_info", Danger: pluginv1.Danger_DANGER_SAFE,
				Description: "probe the sniffer firmware (\"version\"): Nordic's receive-only sniffer or the zigbee-rs radio lab (transmit capable); with a capture running, reports what the capture probed"},
			{Capability: pluginv1.CapPacketInjection, Name: "transmit", Danger: pluginv1.Danger_DANGER_CONFIRM,
				Description: fmt.Sprintf("transmit a raw IEEE 802.15.4 frame (radio lab firmware only). psdu: MAC frame hex without FCS, 1-%d bytes (the radio appends the FCS); "+
					"channel 11-26 (required unless a capture runs, then it must match the capture's channel and the frame is recorded in its pcapng/timeline as direction=tx); "+
					"cca, ack (wait for an ACK; no retries), repeat 1-%d with interval_ms >= %d (burst <= %s), power_dbm, note. "+
					"Rate limit (hwlab policy, not the firmware's): %d frames per %s per dongle, counting every frame sent on it; max_frames_per_min raises this call's budget up to %d. Every call is appended to $HWLAB_HOME/artifacts/nrf802154-tx/audit.jsonl before and after transmitting",
					protocol.MaxTxPSDU, MaxTxRepeat, MinTxIntervalMs, MaxTxBurst, TxBudgetFrames, TxBudgetWindow, MaxTxBudgetFrames),
				ArgsSchemaJson: `{"type":"object","required":["psdu"],"properties":{"psdu":{"type":"string"},"channel":{"type":"number"},"cca":{"type":"boolean"},"ack":{"type":"boolean"},"repeat":{"type":"number"},"interval_ms":{"type":"number"},"power_dbm":{"type":"number"},"max_frames_per_min":{"type":"number"},"note":{"type":"string"}}}`},
			{Capability: pluginv1.CapFlashProgramming, Name: "dfu_program", Danger: pluginv1.Danger_DANGER_CONFIRM,
				Description: "program an application into the nRF52840 dongle's Open DFU bootloader (device 1915:521f: press the side RESET button first) over USB serial DFU, like nrfutil nrf5sdk-tools dfu usb-serial. " +
					"path: Intel .hex linked at 0x1000 or an nrfutil .zip; application_version (default 1); confirm_token=\"" + dfuConfirm + "\". The MBR and bootloader are never written",
				ArgsSchemaJson: `{"type":"object","required":["path","confirm_token"],"properties":{"path":{"type":"string"},"application_version":{"type":"number"},"confirm_token":{"type":"string"}}}`},
			{Capability: pluginv1.CapPacketCapture, Name: "scan", Danger: pluginv1.Danger_DANGER_SAFE,
				Description:    "listen on each channel for dwell_ms and report packet counts and RSSI; args: channels (e.g. \"11-26\" or \"15,20\"), dwell_ms, min_packets",
				ArgsSchemaJson: `{"type":"object","properties":{"channels":{"type":"string"},"dwell_ms":{"type":"number"},"min_packets":{"type":"number"}}}`},
			{Capability: pluginv1.CapProtocolDecode, Name: "tshark_status", Danger: pluginv1.Danger_DANGER_SAFE,
				Description: "report whether tshark is available for decoding"},
			{Capability: pluginv1.CapProtocolDecode, Name: "decode_pcap", Danger: pluginv1.Danger_DANGER_SAFE,
				Description:    "decode a pcap/pcapng artifact with tshark; args: path, limit",
				ArgsSchemaJson: `{"type":"object","required":["path"],"properties":{"path":{"type":"string"},"limit":{"type":"number"}}}`},
		},
	}
}

func isSniffer(i usbserial.Info) bool {
	if !strings.EqualFold(i.VID, nordicVID) {
		return false
	}
	p := strings.ToLower(i.Product)
	return strings.EqualFold(i.PID, snifferPID) || strings.Contains(p, "802154") || strings.Contains(p, "802.15.4") || strings.Contains(p, "sniffer")
}

// ListDevices implements pluginsdk.Plugin. Confirmed sniffers (PID 154b or a
// sniffer product string) are listed; when there are none, other Nordic USB
// serial devices are listed as unconfirmed candidates.
func (p *Plugin) ListDevices(context.Context) ([]*pluginv1.Device, error) {
	infos, err := p.list()
	if err != nil {
		return nil, err
	}
	var confirmed, candidates, loaders []usbserial.Info
	for _, i := range usbserial.Match(infos, nordicVID, "") {
		switch {
		case strings.EqualFold(i.PID, ppk2PID):
		case isBootloader(i):
			loaders = append(loaders, i)
		case isSniffer(i):
			confirmed = append(confirmed, i)
		default:
			candidates = append(candidates, i)
		}
	}
	use, label := confirmed, "nRF 802.15.4 sniffer"
	if len(use) == 0 {
		use, label = candidates, "Nordic USB serial device (sniffer candidate, firmware not confirmed)"
	}
	var out []*pluginv1.Device
	for _, i := range use {
		id := portID(i, infos)
		props := map[string]string{"port": i.Name, "vid": i.VID, "pid": i.PID, "product": i.Product, "confirmed": fmt.Sprint(isSniffer(i))}
		if !isSniffer(i) {
			props["candidate"] = "true"
		}
		dc := caps(pluginv1.CapPacketCapture, pluginv1.CapTimedCapture, pluginv1.CapArtifactExport)
		if fw, ok := p.knownFirmware(i.Name); ok {
			props["firmware"] = strings.TrimSpace(fw.Name + " " + fw.Version)
			if fw.CanTransmit() {
				dc = append(dc, caps(pluginv1.CapPacketInjection)...)
			}
		}
		out = append(out, &pluginv1.Device{
			Id: id, Name: label, Serial: i.SerialNumber, Transport: "usb-serial",
			Capabilities: dc,
			Properties:   props,
		})
	}
	for _, i := range loaders {
		id := portID(i, infos)
		out = append(out, &pluginv1.Device{
			Id: id, Name: "nRF52 Open DFU bootloader (USB serial DFU)", Serial: i.SerialNumber, Transport: "usb-serial",
			Capabilities: caps(pluginv1.CapFlashProgramming),
			Properties:   map[string]string{"port": i.Name, "vid": i.VID, "pid": i.PID, "product": i.Product, "mode": "dfu"},
		})
	}
	return out, nil
}

// portID is the device id of a port: the USB serial number, or the tty name
// without one. Ports that share a serial number get distinct ids.
func portID(i usbserial.Info, all []usbserial.Info) string {
	base := filepath.Base(i.Name)
	if i.SerialNumber == "" {
		return base
	}
	n := 0
	for _, o := range usbserial.Match(all, nordicVID, "") {
		if o.SerialNumber == i.SerialNumber {
			n++
		}
	}
	if n > 1 {
		return i.SerialNumber + "@" + base
	}
	return i.SerialNumber
}

// portsOf lists the ports an id stands for.
func portsOf(infos []usbserial.Info, id string) []usbserial.Info {
	var out []usbserial.Info
	for _, i := range usbserial.Match(infos, nordicVID, "") {
		if portID(i, infos) == id || (i.SerialNumber != "" && i.SerialNumber == id) {
			out = append(out, i)
		}
	}
	return out
}

func ambiguousPorts(id string, ports []string) error {
	return status.Errorf(codes.FailedPrecondition, "%q stands for several ports (%s): select one by its device id", id, strings.Join(ports, ", "))
}

// resolvePort maps a device id (serial number, tty name) to its serial port.
// A "port" config value picks one of the ports of that device; the port of
// another device is refused, since port names move between boards.
func (p *Plugin) resolvePort(id string, cfg map[string]any) (string, error) {
	want, isStr := cfg["port"].(string)
	if cfg["port"] != nil && !isStr {
		return "", status.Error(codes.InvalidArgument, "port must be a string")
	}
	infos, err := p.list()
	if err != nil {
		return "", err
	}
	var own []string
	for _, i := range portsOf(infos, id) {
		if want != "" && serialio.SamePort(want, i.Name) {
			return i.Name, nil
		}
		own = append(own, i.Name)
	}
	switch {
	case want == "" && len(own) == 1:
		return own[0], nil
	case want == "" && len(own) > 1:
		return "", ambiguousPorts(id, own)
	case len(own) > 0:
		return "", status.Errorf(codes.InvalidArgument, "port %s does not belong to the selected device %q (its port is %s); drop `port` or select the other device", want, id, strings.Join(own, ", "))
	}
	return "", status.Errorf(codes.NotFound, "sniffer %q not found; is it plugged in? (hwlab devices)", id)
}

func (p *Plugin) acquire(port string) (func(), error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy[port] {
		return nil, status.Errorf(codes.FailedPrecondition, "%s is already in use by another capture or scan", port)
	}
	p.busy[port] = true
	return func() { p.mu.Lock(); delete(p.busy, port); p.mu.Unlock() }, nil
}

// ValidateChannel checks an IEEE 802.15.4 2.4 GHz channel number.
func ValidateChannel(v any) (int, error) {
	f, ok := v.(float64)
	if !ok || f != float64(int(f)) {
		return 0, fmt.Errorf("channel must be an integer in [%d,%d]", MinChannel, MaxChannel)
	}
	if ch := int(f); ch >= MinChannel && ch <= MaxChannel {
		return ch, nil
	}
	return 0, fmt.Errorf("channel %v out of range [%d,%d]", v, MinChannel, MaxChannel)
}

// OpenDevice implements pluginsdk.Plugin; it validates configuration only
// (a given port included).
func (p *Plugin) OpenDevice(_ context.Context, id string, cfg map[string]any) error {
	if v, ok := cfg["channel"]; ok {
		if _, err := ValidateChannel(v); err != nil {
			return err
		}
	}
	if _, ok := cfg["port"]; ok {
		if _, err := p.resolvePort(id, cfg); err != nil {
			return err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg[id] = cfg
	return nil
}

// CloseDevice implements pluginsdk.Plugin.
func (p *Plugin) CloseDevice(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.cfg, id)
	return nil
}

// checkOwner makes sure, after port was opened, that its name still belongs to
// the device: names move when USB re-enumerates.
func (p *Plugin) checkOwner(id, port string) error {
	_, err := p.resolvePort(id, map[string]any{"port": port})
	return err
}

func (p *Plugin) openSniffer(id, port string) (*protocol.Device, error) {
	var moved error
	d, err := protocol.Open(func(name string) (usbserial.Port, error) {
		sp, err := p.open(name)
		if err != nil {
			return nil, err
		}
		if moved = p.checkOwner(id, port); moved != nil {
			return nil, errors.Join(moved, sp.Close())
		}
		return sp, nil
	}, port)
	switch {
	case moved != nil:
		return nil, moved
	case err != nil:
		return nil, status.Errorf(codes.Unavailable,
			"open %s: %v (is another program, e.g. ModemManager or Wireshark, holding the port? are you in the dialout group?)", port, err)
	}
	if p.quiet > 0 {
		d.Quiet = p.quiet
	}
	return d, nil
}

// Invoke implements pluginsdk.Plugin.
func (p *Plugin) Invoke(ctx context.Context, req *pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
	if err := progarg.CheckCall(p.Info().GetMethods(), req.GetCapability(), req.GetMethod(), req.GetArgs().AsMap()); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	var res map[string]any
	var err error
	switch req.GetCapability() + "." + req.GetMethod() {
	case pluginv1.CapProtocolDecode + ".tshark_status":
		res = map[string]any{}
		if path, aerr := p.dec.Available(); aerr != nil {
			res["available"] = false
			res["hint"] = aerr.Error()
		} else {
			res["available"] = true
			res["path"] = path
		}
	case pluginv1.CapProtocolDecode + ".decode_pcap":
		res, err = p.decodePcap(ctx, req.GetArgs().AsMap())
	case pluginv1.CapPacketCapture + ".scan":
		res, err = p.scan(ctx, req.GetDeviceId(), req.GetArgs().AsMap())
	case pluginv1.CapPacketCapture + ".firmware_info":
		res, err = p.firmwareInfo(ctx, req.GetDeviceId())
	case pluginv1.CapPacketInjection + ".transmit":
		res, err = p.transmit(ctx, req.GetDeviceId(), req.GetArgs().AsMap())
	case pluginv1.CapFlashProgramming + ".dfu_program":
		res, err = p.dfuProgram(ctx, req.GetDeviceId(), req.GetArgs().AsMap())
	default:
		return nil, fmt.Errorf("unsupported method %s.%s", req.GetCapability(), req.GetMethod())
	}
	if err != nil {
		return nil, err
	}
	st, err := structpb.NewStruct(res)
	if err != nil {
		return nil, err
	}
	return &pluginv1.InvokeResponse{Result: st}, nil
}
