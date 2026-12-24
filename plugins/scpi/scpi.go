package scpiplugin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/scpi"
	"github.com/faronov/hwlab/internal/serialio"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/plugins/uart"
)

// Environment variables that tell the plugin where instruments are. LAN
// instruments cannot be enumerated safely (no VXI-11/mDNS discovery is done),
// and serial ports are never probed with *IDN?, which could upset a device that
// is not an instrument.
const (
	// HostsEnv lists instruments as comma-separated name=address pairs, e.g.
	// "scope=tcp://192.168.1.50,psu=serial:/dev/ttyUSB1@9600".
	HostsEnv = "HWLAB_SCPI_HOSTS"
	// FakeEnv ("rigol", "siglent" or "tektronix") offers an in-process SYNTHETIC
	// oscilloscope for demos and fixtures.
	FakeEnv = "HWLAB_SCPI_FAKE"
)

// Entry is one instrument the plugin can open.
type Entry struct {
	ID     string
	Addr   scpi.Addr
	Source string // "env", "usbtmc" or "fake"
	Fake   *scpi.Fake
}

// Lister enumerates instruments.
type Lister func() ([]Entry, error)

// Opener connects an entry.
type Opener func(e Entry, timeout time.Duration) (scpi.Transport, error)

// Plugin implements pluginsdk.Plugin.
type Plugin struct {
	list Lister
	open Opener

	mu   sync.Mutex
	devs map[string]*device
	// life serialises open/close and transient connection establishment per
	// device id. It is separate from dev.op, which serialises instrument
	// operations on an already open device.
	life map[string]*opLock
	// calls numbers the open and close calls; closed has the number of the
	// last close per device. A close ends every open that was called before it,
	// also one that waits or runs, and none that was called after it.
	calls  uint64
	closed map[string]uint64
}

type device struct {
	id    string
	call  uint64 // of the open
	entry Entry
	inst  *scpi.Instrument
	idn   scpi.IDN
	scope *scpi.Scope
	opts  options

	// op serialises each instrument operation of this device so two invokes
	// or a capture and an invoke cannot interleave commands of a multi-command
	// sequence. It is context-aware: a waiter whose caller has gone away does
	// not run its command later.
	op  *opLock
	mu  sync.Mutex // guards cap
	cap *capture
}

// opLock is a context-aware mutex.
type opLock struct{ ch chan struct{} }

func newOpLock() *opLock { return &opLock{ch: make(chan struct{}, 1)} }

// Lock waits for the lock or for ctx. It returns nil only while ctx is still
// live: a caller that timed out while waiting never gets the lock.
func (l *opLock) Lock(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case l.ch <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-l.ch
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *opLock) Unlock() { <-l.ch }

// New returns the plugin for the host's instruments.
func New() *Plugin {
	var fake *scpi.Fake
	fakeID := ""
	if v := strings.ToLower(os.Getenv(FakeEnv)); v != "" {
		if p, ok := scpi.ProfileByID(v); ok && !p.Scopeless() {
			fake, fakeID = scpi.NewFake(p), "fake-"+p.ID
		}
	}
	list := func() ([]Entry, error) {
		es := parseHosts(os.Getenv(HostsEnv))
		for _, e := range es {
			if strings.HasPrefix(e.ID, "fake-") {
				return nil, fmt.Errorf("%s: %q: names that start with fake- belong to the synthetic instruments, choose another one", HostsEnv, e.ID)
			}
		}
		es = append(es, usbtmcEntries()...)
		if fake != nil {
			es = append(es, Entry{ID: fakeID, Source: "fake", Fake: fake})
		}
		seen := map[string]bool{}
		for _, e := range es {
			if seen[e.ID] {
				return nil, fmt.Errorf("%s: two instruments are named %q", HostsEnv, e.ID)
			}
			seen[e.ID] = true
		}
		return es, nil
	}
	return NewWith(list, defaultOpen)
}

// NewWith injects instrument enumeration and connection.
func NewWith(l Lister, o Opener) *Plugin {
	return &Plugin{list: l, open: o, devs: map[string]*device{}, life: map[string]*opLock{}, closed: map[string]uint64{}}
}

func defaultOpen(e Entry, timeout time.Duration) (scpi.Transport, error) {
	if e.Fake != nil {
		return e.Fake.Dial(), nil
	}
	switch e.Addr.Kind {
	case scpi.KindTCP:
		return scpi.DialTCP(e.Addr.Target, timeout)
	case scpi.KindUSBTMC:
		return scpi.OpenUSBTMC(e.Addr.Target)
	case scpi.KindSerial:
		port, err := uart.OpenPort(e.Addr.Target, uart.Mode{Baud: e.Addr.Baud, DataBits: 8, Parity: "none", StopBits: "1", Flow: uart.FlowNone})
		if err != nil {
			return nil, err
		}
		return &serialTransport{port: port, desc: e.Addr.String()}, nil
	}
	return nil, fmt.Errorf("unsupported address kind %q", e.Addr.Kind)
}

// parseHosts reads HostsEnv; malformed entries are skipped.
func parseHosts(v string) []Entry {
	var out []Entry
	for _, kv := range strings.Split(v, ",") {
		name, addr, ok := strings.Cut(strings.TrimSpace(kv), "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			continue
		}
		a, err := scpi.ParseAddr(addr)
		if err != nil {
			continue
		}
		out = append(out, Entry{ID: name, Addr: a, Source: "env"})
	}
	return out
}

// usbtmcEntries lists the Linux usbtmc device nodes.
func usbtmcEntries() []Entry {
	nodes, _ := filepath.Glob("/dev/usbtmc*")
	sort.Strings(nodes)
	out := make([]Entry, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, Entry{ID: filepath.Base(n), Addr: scpi.Addr{Kind: scpi.KindUSBTMC, Target: n}, Source: "usbtmc"})
	}
	return out
}

// serialTransport adapts a uart.Port.
type serialTransport struct {
	port uart.Port
	desc string
}

func (s *serialTransport) Write(p []byte) error {
	_, _, err := serialio.WriteAll(s.port, p)
	return err
}

func (s *serialTransport) Read(p []byte, timeout time.Duration) (int, error) {
	if err := s.port.SetReadTimeout(timeout); err != nil {
		return 0, err
	}
	n, err := s.port.Read(p)
	if n == 0 && err == nil {
		return 0, scpi.ErrTimeout
	}
	if n == 0 && errors.Is(err, io.EOF) {
		return 0, scpi.ErrTimeout
	}
	return n, err
}

// Drain implements scpi.Drainer.
func (s *serialTransport) Drain() { scpi.DrainStream(s.Read) }

func (s *serialTransport) Close() error     { return s.port.Close() }
func (s *serialTransport) Describe() string { return s.desc }

func caps() []*pluginv1.Capability {
	ids := []string{pluginv1.CapSCPI, pluginv1.CapOscilloscope, pluginv1.CapAnalogCapture, pluginv1.CapTimedCapture, pluginv1.CapOfflineCapture, pluginv1.CapArtifactExport}
	out := make([]*pluginv1.Capability, len(ids))
	for i, id := range ids {
		out[i] = &pluginv1.Capability{Id: id, Version: 1}
	}
	return out
}

// ListDevices implements pluginsdk.Plugin.
func (p *Plugin) ListDevices(context.Context) ([]*pluginv1.Device, error) {
	es, err := p.list()
	if err != nil {
		return nil, err
	}
	out := make([]*pluginv1.Device, 0, len(es))
	for _, e := range es {
		transport := e.Addr.Kind
		props := map[string]string{"source": e.Source}
		if e.Fake != nil {
			transport = "fake"
			props["synthetic"] = "true"
		} else {
			props["address"] = e.Addr.String()
		}
		out = append(out, &pluginv1.Device{Id: e.ID, Name: e.ID, Transport: transport, Capabilities: caps(), Properties: props})
	}
	return out, nil
}

func (p *Plugin) find(id string) (Entry, error) {
	es, err := p.list()
	if err != nil {
		return Entry{}, status.Error(codes.Unavailable, err.Error())
	}
	for _, e := range es {
		if e.ID == id {
			return e, nil
		}
	}
	return Entry{}, status.Errorf(codes.NotFound, "instrument %q is not configured: list it in %s (name=tcp://host or name=serial:/dev/ttyUSB0@9600); /dev/usbtmc* nodes are found automatically", id, HostsEnv)
}

func (p *Plugin) device(id string) *device {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.devs[id]
}

func (p *Plugin) lifecycle(id string) *opLock {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.life[id]
	if l == nil {
		l = newOpLock()
		p.life[id] = l
	}
	return l
}

// connect opens the transport, identifies the instrument and picks a profile.
func (p *Plugin) connect(e Entry, o options) (*device, error) {
	tr, err := p.open(e, o.timeout)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "open %s: %v", e.ID, err)
	}
	inst := scpi.NewInstrument(tr)
	inst.Timeout = o.timeout
	idn, err := inst.Identify()
	if err != nil {
		_ = inst.Close()
		return nil, status.Errorf(codes.Unavailable, "%s did not answer *IDN? (%v): check the address, that it speaks SCPI, and the serial baud rate", e.ID, err)
	}
	prof := scpi.Detect(idn)
	if o.profile != "" {
		pr, ok := scpi.ProfileByID(o.profile)
		if !ok {
			_ = inst.Close()
			return nil, status.Errorf(codes.InvalidArgument, "profile %q: want rigol, siglent, tektronix or generic", o.profile)
		}
		prof = pr
	}
	if len(prof.WaveformWidths) > 0 {
		// WaveformWidths[0] is the profile default (8 for Tektronix). Copy the
		// profile: profiles are shared singletons and the width is per device.
		cp := *prof
		if o.waveformBits == 0 {
			cp.WaveformBits = prof.WaveformWidths[0]
		} else {
			supported := false
			for _, w := range prof.WaveformWidths {
				if w == o.waveformBits {
					supported = true
				}
			}
			if !supported {
				_ = inst.Close()
				return nil, status.Errorf(codes.InvalidArgument, "waveform_bits %d is not supported by the %s profile", o.waveformBits, prof.ID)
			}
			cp.WaveformBits = o.waveformBits
		}
		prof = &cp
	} else if o.waveformBits != 0 {
		_ = inst.Close()
		return nil, status.Errorf(codes.InvalidArgument, "waveform_bits %d is not supported by the %s profile", o.waveformBits, prof.ID)
	}
	return &device{id: e.ID, entry: e, inst: inst, idn: idn, scope: scpi.NewScope(inst, prof, o.channels), opts: o, op: newOpLock()}, nil
}

// OpenDevice implements pluginsdk.Plugin.
func (p *Plugin) OpenDevice(ctx context.Context, id string, cfg map[string]any) error {
	e, err := p.find(id)
	if err != nil {
		return err
	}
	o, err := parseOptions(cfg)
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	if o.profile != "" {
		if _, ok := scpi.ProfileByID(o.profile); !ok {
			return status.Errorf(codes.InvalidArgument, "profile %q: want rigol, siglent, tektronix or generic", o.profile)
		}
	}
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.mu.Unlock()
	life := p.lifecycle(id)
	if err := life.Lock(ctx); err != nil {
		return status.FromContextError(err).Err()
	}
	defer life.Unlock()
	p.mu.Lock()
	gone := p.closed[id] > call
	p.mu.Unlock()
	if gone {
		return status.Errorf(codes.Aborted, "%s was closed while this call waited to open it", id)
	}

	// Close an existing transport before opening its replacement: the USBTMC
	// device node holds an exclusive flock, so the old fd must be closed
	// before OpenUSBTMC can open the same node again.
	p.mu.Lock()
	old := p.devs[id]
	p.mu.Unlock()
	if old != nil {
		if err := old.op.Lock(ctx); err != nil {
			return status.FromContextError(err).Err()
		}
		p.mu.Lock()
		if p.devs[id] == old {
			delete(p.devs, id)
		}
		p.mu.Unlock()
		_ = old.inst.Close()
		old.op.Unlock()
	}

	d, err := p.connect(e, o)
	if err != nil {
		return err
	}
	d.call = call
	p.mu.Lock()
	p.devs[id] = d
	p.mu.Unlock()
	return nil
}

// CloseDevice implements pluginsdk.Plugin. When ctx ends while the device is
// being opened or closed by another call, or is busy, it is closed as soon as
// that ends.
func (p *Plugin) CloseDevice(ctx context.Context, id string) error {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.closed[id] = call
	p.mu.Unlock()
	life := p.lifecycle(id)
	if err := life.Lock(ctx); err != nil {
		go func() {
			_ = life.Lock(context.Background())
			defer life.Unlock()
			_ = p.closeOpened(context.Background(), id, call)
		}()
		return status.Errorf(status.FromContextError(err).Code(), "%s is just being opened or closed; it is closed when that ends", id)
	}
	defer life.Unlock()
	return p.closeOpened(ctx, id, call)
}

// closeOpened closes the device unless it was opened after the close number
// call. The caller holds the lifecycle lock.
func (p *Plugin) closeOpened(ctx context.Context, id string, call uint64) error {
	p.mu.Lock()
	d := p.devs[id]
	if d == nil || d.call > call {
		p.mu.Unlock()
		return nil
	}
	delete(p.devs, id)
	p.mu.Unlock()
	if err := d.op.Lock(ctx); err != nil {
		go func() {
			_ = d.op.Lock(context.Background())
			defer d.op.Unlock()
			_ = d.inst.Close()
		}()
		return status.Errorf(status.FromContextError(err).Code(), "%s is still busy; it is closed when its operation ends", id)
	}
	defer d.op.Unlock()
	return d.inst.Close()
}

// lease returns the open device, or opens one for the duration of a single
// call so that `hwlab invoke` works without a prior open.
func (p *Plugin) lease(ctx context.Context, id string, cfg map[string]any) (*device, func(), error) {
	life := p.lifecycle(id)
	if err := life.Lock(ctx); err != nil {
		return nil, nil, status.FromContextError(err).Err()
	}
	defer life.Unlock()
	if d := p.device(id); d != nil {
		return d, func() {}, nil
	}
	e, err := p.find(id)
	if err != nil {
		return nil, nil, err
	}
	o, err := parseOptions(cfg)
	if err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	d, err := p.connect(e, o)
	if err != nil {
		return nil, nil, err
	}
	return d, func() { _ = d.inst.Close() }, nil
}

// options are the device-level settings.
type options struct {
	timeout      time.Duration
	profile      string
	channels     int
	waveformBits int
}

// deviceKeys and captureKeys are the settings of the plugin. The core hands the
// same configuration map to open and to capture, so each side tolerates the
// other's keys, but a key in neither set is a typo.
var (
	deviceKeys  = []string{"timeout_ms", "profile", "channel_count", "waveform_bits"}
	captureKeys = []string{"channels", "trigger", "trigger_timeout_s", "screenshot", "waveform", "acquire_mode", "average_count"}
)

func knownKey(k string) bool {
	for _, set := range [][]string{deviceKeys, captureKeys} {
		for _, s := range set {
			if s == k {
				return true
			}
		}
	}
	return false
}

func checkKeys(cfg map[string]any) error {
	for k := range cfg {
		if !knownKey(k) {
			return fmt.Errorf("unknown setting %q (device: %s; capture: %s)", k, strings.Join(deviceKeys, ", "), strings.Join(captureKeys, ", "))
		}
	}
	return nil
}

func parseOptions(cfg map[string]any) (options, error) {
	o := options{timeout: scpi.DefaultTimeout}
	if err := checkKeys(cfg); err != nil {
		return o, err
	}
	if v, ok, err := optNumber(cfg, "timeout_ms"); err != nil {
		return o, err
	} else if ok {
		if v < 50 || v > 600000 {
			return o, fmt.Errorf("timeout_ms %v: want 50..600000", v)
		}
		o.timeout = time.Duration(v) * time.Millisecond
	}
	if v, ok, err := optNumber(cfg, "channel_count"); err != nil {
		return o, err
	} else if ok {
		if v < 1 || v > scpi.MaxChannels || v != float64(int(v)) {
			return o, fmt.Errorf("channel_count %v: want an integer 1..%d", v, scpi.MaxChannels)
		}
		o.channels = int(v)
	}
	if s, ok := cfg["profile"].(string); ok {
		o.profile = strings.ToLower(s)
	} else if _, present := cfg["profile"]; present {
		return o, fmt.Errorf("profile must be a string")
	}
	if v, ok, err := optNumber(cfg, "waveform_bits"); err != nil {
		return o, err
	} else if ok {
		if v != 8 && v != 16 {
			return o, fmt.Errorf("waveform_bits %v: want 8 or 16", v)
		}
		o.waveformBits = int(v)
	}
	return o, nil
}
