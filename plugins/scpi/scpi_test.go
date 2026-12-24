package scpiplugin

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/scpi"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/uart"
)

func fakePlugin(t *testing.T, profile string) (*Plugin, *scpi.Fake, string) {
	t.Helper()
	pr, ok := scpi.ProfileByID(profile)
	if !ok {
		t.Fatalf("no profile %s", profile)
	}
	f := scpi.NewFake(pr)
	t.Cleanup(f.Close)
	id := "fake-" + profile
	list := func() ([]Entry, error) {
		return []Entry{{ID: id, Source: "fake", Fake: f}, {ID: "lab", Source: "env", Addr: scpi.Addr{Kind: scpi.KindTCP, Target: "192.0.2.1:5025"}}}, nil
	}
	open := func(e Entry, _ time.Duration) (scpi.Transport, error) {
		if e.Fake != nil {
			return e.Fake.Dial(), nil
		}
		return nil, os.ErrNotExist
	}
	return NewWith(list, open), f, id
}

// nonSynthFakePlugin serves a fake over a transport but does not mark the
// entry as synthetic, so capture clock metadata takes the real-instrument
// path while the instrument itself is still the in-process fake.
func nonSynthFakePlugin(t *testing.T, profile string) (*Plugin, *scpi.Fake, string) {
	t.Helper()
	pr, ok := scpi.ProfileByID(profile)
	if !ok {
		t.Fatalf("no profile %s", profile)
	}
	f := scpi.NewFake(pr)
	t.Cleanup(f.Close)
	id := "fake-real-clock"
	list := func() ([]Entry, error) {
		return []Entry{{ID: id, Source: "env", Addr: scpi.Addr{Kind: scpi.KindTCP, Target: "192.0.2.1:5025"}}}, nil
	}
	open := func(Entry, time.Duration) (scpi.Transport, error) {
		return f.Dial(), nil
	}
	return NewWith(list, open), f, id
}

func invoke(t *testing.T, p *Plugin, dev, capName, method string, args map[string]any) (map[string]any, error) {
	t.Helper()
	return invokeCtx(t, context.Background(), p, dev, capName, method, args)
}

func invokeCtx(t *testing.T, ctx context.Context, p *Plugin, dev, capName, method string, args map[string]any) (map[string]any, error) {
	t.Helper()
	s, err := structpb.NewStruct(args)
	if err != nil {
		t.Fatal(err)
	}
	r, err := p.Invoke(ctx, &pluginv1.InvokeRequest{DeviceId: dev, Capability: capName, Method: method, Args: s})
	if err != nil {
		return nil, err
	}
	return r.Result.AsMap(), nil
}

func TestParseHosts(t *testing.T) {
	es := parseHosts("scope=tcp://10.0.0.5, psu=serial:/dev/ttyUSB1@19200,bad,=x")
	if len(es) != 2 || es[0].ID != "scope" || es[0].Addr.Target != "10.0.0.5:5025" || es[1].Addr.Baud != 19200 {
		t.Fatalf("%+v", es)
	}
}

func TestListDevices(t *testing.T) {
	p, _, id := fakePlugin(t, "rigol")
	ds, err := p.ListDevices(context.Background())
	if err != nil || len(ds) != 2 {
		t.Fatalf("%v %v", ds, err)
	}
	if ds[0].Id != id || ds[0].Properties["synthetic"] != "true" || ds[0].Transport != "fake" {
		t.Errorf("fake not marked synthetic: %+v", ds[0])
	}
	if ds[1].Properties["synthetic"] != "" {
		t.Errorf("real entry marked synthetic: %+v", ds[1])
	}
}

func TestIdentifyAndProfiles(t *testing.T) {
	for _, prof := range []string{"rigol", "siglent", "tektronix"} {
		p, _, id := fakePlugin(t, prof)
		if err := p.OpenDevice(context.Background(), id, nil); err != nil {
			t.Fatal(err)
		}
		r, err := invoke(t, p, id, pluginv1.CapSCPI, "identify", nil)
		if err != nil {
			t.Fatal(err)
		}
		if r["profile"] != prof {
			t.Errorf("%s detected as %v", prof, r["profile"])
		}
		if r["profile_validated"] != false {
			t.Errorf("profile must be reported unvalidated: %v", r)
		}
		_ = p.CloseDevice(context.Background(), id)
	}
	p, _, id := fakePlugin(t, "rigol")
	if err := p.OpenDevice(context.Background(), id, map[string]any{"profile": "generic"}); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(t, p, id, pluginv1.CapOscilloscope, "channels", nil); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("generic profile has no scope semantics: %v", err)
	}
	if err := p.OpenDevice(context.Background(), id, map[string]any{"profile": "nope"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("unknown profile: %v", err)
	}
	if err := p.OpenDevice(context.Background(), id, map[string]any{"bogus": 1}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("unknown key: %v", err)
	}
}

func TestQueryCommandSafety(t *testing.T) {
	p, f, id := fakePlugin(t, "rigol")
	if _, err := invoke(t, p, id, pluginv1.CapSCPI, "query", map[string]any{"command": "*IDN?"}); err != nil { // transient lease
		t.Fatal(err)
	}
	before := len(f.Log())
	bad := []string{":RUN", "*IDN?\n:RUN"}
	for _, c := range bad {
		if _, err := invoke(t, p, id, pluginv1.CapSCPI, "query", map[string]any{"command": c}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("query accepted %q: %v", c, err)
		}
	}
	if _, err := invoke(t, p, id, pluginv1.CapSCPI, "command", map[string]any{"command": "*IDN?"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("command accepted a query: %v", err)
	}
	// The transient connection identifies itself; nothing else may be sent.
	for _, l := range f.Log()[before:] {
		if !strings.HasPrefix(l, "*IDN") {
			t.Errorf("rejected request reached the instrument: %q", l)
		}
	}
	if _, err := invoke(t, p, id, pluginv1.CapSCPI, "command", map[string]any{"command": ":RUN"}); err != nil {
		t.Errorf("valid command: %v", err)
	}

	info := p.Info()
	danger := map[string]pluginv1.Danger{}
	for _, ms := range info.Methods {
		danger[ms.Capability+"."+ms.Name] = ms.Danger
	}
	for _, name := range []string{"SCPI.command", "Oscilloscope.configure_channel", "Oscilloscope.set_timebase", "Oscilloscope.set_trigger", "Oscilloscope.acquire"} {
		if d, ok := danger[name]; !ok || d != pluginv1.Danger_DANGER_CONFIRM {
			t.Errorf("%s danger = %v (present=%v), want CONFIRM", name, d, ok)
		}
	}
	for _, name := range []string{"SCPI.query", "SCPI.query_binary", "Oscilloscope.waveform", "Oscilloscope.measure"} {
		if d, ok := danger[name]; !ok || d != pluginv1.Danger_DANGER_SAFE {
			t.Errorf("%s danger = %v (present=%v), want SAFE", name, d, ok)
		}
	}
}

func TestCommandCheckError(t *testing.T) {
	for _, prof := range []string{"generic", "rigol", "tektronix"} {
		t.Run(prof, func(t *testing.T) {
			p, _, id := fakePlugin(t, prof)
			// One connection for all calls: only then are they in order.
			if err := p.OpenDevice(context.Background(), id, nil); err != nil {
				t.Fatal(err)
			}
			// A rejected command is a failed step, or the next one switches the
			// output on with the old voltage.
			_, err := invoke(t, p, id, pluginv1.CapSCPI, "command", map[string]any{"command": ":BOGUS 1", "check_error": true})
			want := "-113 "
			if prof == "tektronix" {
				want = "113 "
			}
			if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "rejected") || !strings.Contains(err.Error(), want) {
				t.Fatalf("rejected command: %v", err)
			}
			// An error that was there before does not count against a good one.
			if _, err := invoke(t, p, id, pluginv1.CapSCPI, "command", map[string]any{"command": ":BOGUS 2"}); err != nil {
				t.Fatal(err)
			}
			good := map[string]string{"rigol": ":STOP", "tektronix": ":ACQuire:STATE STOP"}[prof]
			if good == "" {
				return // the generic fake knows no setting
			}
			r, err := invoke(t, p, id, pluginv1.CapSCPI, "command", map[string]any{"command": good, "check_error": true})
			if earlier, _ := r["earlier_errors"].([]any); err != nil || len(earlier) != 1 {
				t.Errorf("good command: %v %v", r, err)
			}
		})
	}
}

func TestWaveformInvokeCap(t *testing.T) {
	p, f, id := fakePlugin(t, "tektronix")
	r, err := invoke(t, p, id, pluginv1.CapOscilloscope, "waveform", map[string]any{"channel": 1, "points": 20})
	if err != nil {
		t.Fatal(err)
	}
	if log := strings.Join(f.Log(), "\n"); !strings.Contains(log, ":DATa:STOP 125000") {
		t.Errorf("invoke did not cap the transfer:\n%s", log)
	}
	ws, _ := r["waveforms"].([]any)
	if len(ws) != 1 {
		t.Fatalf("waveforms: %v", r)
	}
	note, _ := ws[0].(map[string]any)["note"].(string)
	if !strings.Contains(note, "first 125000 of 1250000 points") {
		t.Errorf("note = %q", note)
	}
}

func TestWaveformIsSummarised(t *testing.T) {
	for _, prof := range []string{"rigol", "siglent", "tektronix"} {
		p, _, id := fakePlugin(t, prof)
		r, err := invoke(t, p, id, pluginv1.CapOscilloscope, "waveform", map[string]any{"channel": 2, "points": 100})
		if err != nil {
			t.Fatalf("%s: %v", prof, err)
		}
		ws, _ := r["waveforms"].([]any)
		if len(ws) != 1 {
			t.Fatalf("%s: waveforms %v", prof, r)
		}
		envm, _ := ws[0].(map[string]any)["envelope"].(map[string]any)
		env, _ := envm["min_v"].([]any)
		if len(env) == 0 || len(env) > 100 {
			t.Errorf("%s: envelope size %d", prof, len(env))
		}
		if _, err := invoke(t, p, id, pluginv1.CapOscilloscope, "waveform", map[string]any{"channel": 2, "points": 1e6}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: huge point count accepted: %v", prof, err)
		}
		if _, err := invoke(t, p, id, pluginv1.CapOscilloscope, "waveform", map[string]any{"channel": 9}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: channel 9 accepted: %v", prof, err)
		}
	}
}

func startCap(t *testing.T, p *Plugin, id string, cfg map[string]any, dir string) (pluginsdk.Capture, *pluginsdk.Sink, error) {
	t.Helper()
	sink := pluginsdk.NewTestSink(64)
	c, start, err := p.StartCapture(context.Background(), pluginsdk.CaptureRequest{DeviceID: id, CaptureID: "c1", Config: cfg, ArtifactDir: dir, Clock: pluginsdk.NewClock(1_000)}, sink)
	if err == nil && (len(start.Streams) > 0 && start.Streams[0].Attributes["synthetic"] != "true") {
		t.Errorf("stream not marked synthetic: %+v", start.Streams)
	}
	return c, sink, err
}

func waitLog(t *testing.T, f *scpi.Fake, want string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		log := strings.Join(f.Log(), "\n")
		if strings.Contains(log, want) || time.Now().After(deadline) {
			return log
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestCaptureRestoresRawAcquireMode(t *testing.T) {
	p, f, id := fakePlugin(t, "tektronix")
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	d := p.device(id)
	if err := d.inst.Command(":ACQuire:MODe PEAK"); err != nil {
		t.Fatal(err)
	}
	c, _, err := startCap(t, p, id, map[string]any{
		"channels": []any{1.0}, "trigger": "none",
		"acquire_mode": "average", "average_count": 32.0,
	}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	// The fake's net.Pipe may process the last restore command after Wait returns.
	log := waitLog(t, f, ":ACQuire:NUMAVg 16")
	for _, want := range []string{
		":ACQuire:MODe AVE", ":ACQuire:NUMAVg 32",
		":ACQuire:MODe PEAK", ":ACQuire:NUMAVg 16",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("capture log lacks %q:\n%s", want, log)
		}
	}
	mode, raw, avg, err := d.scope.Acquisition()
	if err != nil || mode != "peak" || raw != "PEAK" || avg != 16 {
		t.Fatalf("restored acquisition: %q %q %d %v", mode, raw, avg, err)
	}
}

// failWriteTransport fails a write whose message contains failOn.
type failWriteTransport struct {
	scpi.Transport
	failOn string
}

func (f *failWriteTransport) Write(p []byte) error {
	if strings.Contains(string(p), f.failOn) {
		return errors.New("injected write failure")
	}
	return f.Transport.Write(p)
}

func TestCaptureKeepsRestoreError(t *testing.T) {
	pr, _ := scpi.ProfileByID("tektronix")
	f := scpi.NewFake(pr)
	f.NeverTrigger()
	t.Cleanup(f.Close)
	id := "fake-restore-error"
	list := func() ([]Entry, error) { return []Entry{{ID: id, Source: "fake", Fake: f}}, nil }
	open := func(e Entry, _ time.Duration) (scpi.Transport, error) {
		return &failWriteTransport{Transport: e.Fake.Dial(), failOn: ":ACQuire:MODe SAM"}, nil
	}
	p := NewWith(list, open)
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	c, _, err := startCap(t, p, id, map[string]any{
		"channels": []any{1.0}, "trigger": "single", "trigger_timeout_s": 0.15,
		"acquire_mode": "average",
	}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	err = c.Wait()
	if err == nil {
		t.Fatal("capture succeeded")
	}
	if !strings.Contains(err.Error(), "acquisition did not complete") || !strings.Contains(err.Error(), "restore acquisition mode") {
		t.Fatalf("joined errors: %v", err)
	}
}

func TestCaptureAverageMode(t *testing.T) {
	p, f, id := fakePlugin(t, "tektronix")
	dir := t.TempDir()
	c, _, err := startCap(t, p, id, map[string]any{"channels": []any{1.0}, "trigger": "none", "acquire_mode": "average"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	// The fake's net.Pipe may process the restore just after Wait returns.
	log := waitLog(t, f, ":ACQuire:MODe SAM")
	for _, want := range []string{":ACQuire:MODe AVE", ":ACQuire:NUMAVg 16", ":ACQuire:MODe SAM"} {
		if !strings.Contains(log, want) {
			t.Errorf("capture log lacks %q:\n%s", want, log)
		}
	}

	p, f, id = fakePlugin(t, "tektronix")
	c, _, err = startCap(t, p, id, map[string]any{"channels": []any{1.0}, "trigger": "none", "acquire_mode": "average", "average_count": 32.0}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	if log := strings.Join(f.Log(), "\n"); !strings.Contains(log, ":ACQuire:NUMAVg 32") {
		t.Errorf("average_count 32 not sent:\n%s", log)
	}
}

func TestCaptureAcquireValidation(t *testing.T) {
	p, _, id := fakePlugin(t, "tektronix")
	for _, cfg := range []map[string]any{
		{"acquire_mode": "hi-res"},
		{"average_count": 16.0},
		{"acquire_mode": "average", "average_count": 12.0},
		{"acquire_mode": "average", "average_count": 1024.0},
		{"acquire_mode": "average", "average_count": 16.5},
	} {
		if _, _, err := startCap(t, p, id, cfg, t.TempDir()); err == nil {
			t.Errorf("%v accepted", cfg)
		}
	}
}

func TestCaptureSingleTrigger(t *testing.T) {
	for _, prof := range []string{"rigol", "siglent", "tektronix"} {
		p, _, id := fakePlugin(t, prof)
		dir := t.TempDir()
		c, sink, err := startCap(t, p, id, map[string]any{"channels": []any{1.0, 2.0}, "trigger": "single", "screenshot": true}, dir)
		if err != nil {
			t.Fatalf("%s: %v", prof, err)
		}
		if err := c.Wait(); err != nil {
			t.Fatalf("%s: %v", prof, err)
		}
		res := c.Result()
		evs := sink.Drain()
		if len(evs) != 2 || res.Stats.Events != 2 || res.Stats.Samples == 0 {
			t.Fatalf("%s: events=%d stats=%+v", prof, len(evs), res.Stats)
		}
		a := evs[0].GetAnalog()
		if a == nil || a.Unit != "V" || a.SamplePeriodNs < 1 || a.Channels[0] != "CH1" {
			t.Errorf("%s: analog batch %+v", prof, a)
		}
		names := map[string]bool{}
		for _, ar := range res.Artifacts {
			names[ar.Name] = true
			if _, err := os.Stat(ar.Path); err != nil {
				t.Errorf("%s: artifact %s: %v", prof, ar.Name, err)
			}
			if ar.Metadata["profile_validated"] == "true" {
				t.Errorf("%s: artifact claims validated profile", prof)
			}
		}
		for _, want := range []string{"waveform-ch1.csv", "waveform-ch2.csv"} {
			if !names[want] {
				t.Errorf("%s: missing %s in %v", prof, want, names)
			}
		}
		if !names["screenshot.png"] && !names["screenshot.bmp"] {
			t.Errorf("%s: no screenshot in %v", prof, names)
		}
		if !strings.Contains(res.Clock.Source, "synthetic") || res.Clock.Note == "" {
			t.Errorf("%s: clock must say synthetic: %+v", prof, res.Clock)
		}
		csv, _ := os.ReadFile(filepath.Join(dir, "waveform-ch1.csv"))
		if !strings.HasPrefix(string(csv), "time_s,ch1_volts") {
			t.Errorf("%s: csv header %.40q", prof, csv)
		}
	}
}

func TestCaptureUsesOneStreamPerChannel(t *testing.T) {
	p, _, id := fakePlugin(t, "rigol")
	c, start, err := p.StartCapture(context.Background(), pluginsdk.CaptureRequest{
		DeviceID: id, Config: map[string]any{"channels": []any{1.0, 2.0}, "trigger": "none", "screenshot": false},
		ArtifactDir: t.TempDir(), Clock: pluginsdk.NewClock(0),
	}, pluginsdk.NewTestSink(64))
	if err != nil {
		t.Fatal(err)
	}
	if len(start.Streams) != 2 || start.Streams[0].StreamId != "analog-ch1" || start.Streams[1].StreamId != "analog-ch2" {
		t.Fatalf("streams: %+v", start.Streams)
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestWaveformBitsOption(t *testing.T) {
	o, err := parseOptions(map[string]any{"waveform_bits": 16.0})
	if err != nil || o.waveformBits != 16 {
		t.Fatalf("waveform_bits: %+v %v", o, err)
	}
	if _, err := parseOptions(map[string]any{"waveform_bits": 12.0}); err == nil {
		t.Fatal("waveform_bits 12 accepted")
	}
	p, _, id := fakePlugin(t, "tektronix")
	if err := p.OpenDevice(context.Background(), id, map[string]any{"waveform_bits": 16.0}); err != nil {
		t.Fatal(err)
	}
	d := p.device(id)
	if d == nil || d.scope.P.WaveformBits != 16 {
		t.Fatalf("profile bits: %+v", d)
	}
	if scpi.Tektronix().WaveformBits != 0 {
		t.Fatal("shared Tektronix profile was mutated")
	}
	if err := p.OpenDevice(context.Background(), id, map[string]any{"waveform_bits": 8.0}); err != nil {
		t.Fatalf("Tektronix waveform_bits 8: %v", err)
	}
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	if d := p.device(id); d == nil || d.scope.P.WaveformBits != 8 {
		t.Fatalf("default Tektronix width: %+v", d)
	}
	if scpi.Tektronix().WaveformBits != 0 {
		t.Fatal("shared Tektronix profile was mutated")
	}
	// Profiles that do not decode the width reject the option instead of
	// recording attributes the transfer does not honour.
	for _, prof := range []string{"rigol", "siglent", "generic"} {
		for _, bits := range []float64{16.0, 8.0} {
			fp, _, fid := fakePlugin(t, prof)
			err := fp.OpenDevice(context.Background(), fid, map[string]any{"waveform_bits": bits})
			if status.Code(err) != codes.InvalidArgument {
				t.Errorf("%s waveform_bits %v: err %v, want InvalidArgument", prof, bits, err)
			}
		}
	}
}

func TestCaptureDefaultWaveformBits(t *testing.T) {
	p, _, id := fakePlugin(t, "tektronix")
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	sink := pluginsdk.NewTestSink(16)
	c, start, err := p.StartCapture(context.Background(), pluginsdk.CaptureRequest{
		DeviceID: id, CaptureID: "c1",
		Config:      map[string]any{"channels": []any{1.0}, "trigger": "none"},
		ArtifactDir: t.TempDir(), Clock: pluginsdk.NewClock(1_000),
	}, sink)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	if len(start.Streams) != 1 || start.Streams[0].Attributes["waveform_bits"] != "8" {
		t.Fatalf("stream attributes: %+v", start.Streams)
	}
}

func TestCaptureWaveformBits16(t *testing.T) {
	p, f, id := fakePlugin(t, "tektronix")
	if err := p.OpenDevice(context.Background(), id, map[string]any{"waveform_bits": 16.0}); err != nil {
		t.Fatal(err)
	}
	sink := pluginsdk.NewTestSink(16)
	c, start, err := p.StartCapture(context.Background(), pluginsdk.CaptureRequest{
		DeviceID: id, CaptureID: "c1",
		Config:      map[string]any{"channels": []any{1.0}, "trigger": "none"},
		ArtifactDir: t.TempDir(), Clock: pluginsdk.NewClock(1_000),
	}, sink)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	if len(start.Streams) != 1 || start.Streams[0].Attributes["waveform_bits"] != "16" {
		t.Fatalf("stream attributes: %+v", start.Streams)
	}
	log := strings.Join(f.Log(), "\n")
	if !strings.Contains(log, ":DATa:WIDth 2") {
		t.Fatalf("16-bit capture did not request 2-byte data:\n%s", log)
	}
	evs := sink.Drain()
	if len(evs) == 0 {
		t.Fatal("no analog events")
	}
	samples := evs[0].GetAnalog().GetSamples()
	if len(samples) != 1200 {
		t.Fatalf("samples = %d, want 1200", len(samples))
	}
	minV, maxV := samples[0], samples[0]
	for _, v := range samples {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	if maxV < 0.45 || maxV > 0.55 || minV > -0.45 || minV < -0.55 {
		t.Fatalf("16-bit amplitude range [%v, %v], want about [-0.5, 0.5]", minV, maxV)
	}
}

type slowTransport struct {
	t scpi.Transport
	d time.Duration
}

func (s *slowTransport) Write(p []byte) error { time.Sleep(s.d); return s.t.Write(p) }
func (s *slowTransport) Read(p []byte, timeout time.Duration) (int, error) {
	return s.t.Read(p, timeout)
}
func (s *slowTransport) Close() error     { return s.t.Close() }
func (s *slowTransport) Describe() string { return s.t.Describe() }

// exclusiveOpener models a USBTMC node with an exclusive open lock: a second
// open fails until the first transport is closed.
type exclusiveOpener struct {
	f        *scpi.Fake
	mu       sync.Mutex
	open     int
	opened   int
	closed   int
	failNext bool
}

func (o *exclusiveOpener) openTransport(e Entry, _ time.Duration) (scpi.Transport, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.failNext {
		o.failNext = false
		return nil, errors.New("injected open failure")
	}
	if o.open != 0 {
		return nil, errors.New("device is in use by another process")
	}
	o.open++
	o.opened++
	return &exclusiveTransport{Transport: e.Fake.Dial(), o: o}, nil
}

func (o *exclusiveOpener) stats() (open, opened, closed int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.open, o.opened, o.closed
}

func (o *exclusiveOpener) failOpen() {
	o.mu.Lock()
	o.failNext = true
	o.mu.Unlock()
}

type exclusiveTransport struct {
	scpi.Transport
	o      *exclusiveOpener
	closed bool
}

func (t *exclusiveTransport) Close() error {
	err := t.Transport.Close()
	t.o.mu.Lock()
	if !t.closed {
		t.closed = true
		t.o.open--
		t.o.closed++
	}
	t.o.mu.Unlock()
	return err
}

func exclusivePlugin(t *testing.T, profile string) (*Plugin, *scpi.Fake, *exclusiveOpener, string) {
	t.Helper()
	pr, ok := scpi.ProfileByID(profile)
	if !ok {
		t.Fatalf("no profile %s", profile)
	}
	f := scpi.NewFake(pr)
	t.Cleanup(f.Close)
	id := "fake-exclusive"
	o := &exclusiveOpener{f: f}
	list := func() ([]Entry, error) {
		return []Entry{{ID: id, Source: "fake", Fake: f}}, nil
	}
	return NewWith(list, o.openTransport), f, o, id
}

func TestOpenDeviceClosesOldBeforeReopening(t *testing.T) {
	p, _, o, id := exclusivePlugin(t, "rigol")
	if err := p.OpenDevice(context.Background(), id, map[string]any{"timeout_ms": 1000.0}); err != nil {
		t.Fatal(err)
	}
	d1 := p.device(id)
	if d1 == nil {
		t.Fatal("device not open")
	}
	if err := p.OpenDevice(context.Background(), id, map[string]any{"profile": "generic", "timeout_ms": 2000.0}); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	d2 := p.device(id)
	if d2 == nil || d2 == d1 {
		t.Fatalf("device not replaced: %p", d2)
	}
	if d2.opts.profile != "generic" || d2.opts.timeout != 2*time.Second {
		t.Fatalf("new options: %+v", d2.opts)
	}
	open, opened, closed := o.stats()
	if open != 1 || opened != 2 || closed != 1 {
		t.Fatalf("exclusive open state: open=%d opened=%d closed=%d", open, opened, closed)
	}
	r, err := invoke(t, p, id, pluginv1.CapSCPI, "identify", nil)
	if err != nil || r["profile"] != "generic" {
		t.Fatalf("replacement device not active: %v %v", r, err)
	}
	if err := p.CloseDevice(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if p.device(id) != nil {
		t.Fatal("device still in map after close")
	}
	if open, opened, closed = o.stats(); open != 0 || opened != 2 || closed != 2 {
		t.Fatalf("after close: open=%d opened=%d closed=%d", open, opened, closed)
	}
}

func TestOpenDeviceKeepsOldOnContextCancel(t *testing.T) {
	p, _, o, id := exclusivePlugin(t, "rigol")
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	old := p.device(id)
	if err := old.op.Lock(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := p.OpenDevice(ctx, id, map[string]any{"profile": "generic"})
	if status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
	if p.device(id) != old {
		t.Fatal("old device was removed after a cancelled reopen")
	}
	if open, opened, closed := o.stats(); open != 1 || opened != 1 || closed != 0 {
		t.Fatalf("exclusive open state: open=%d opened=%d closed=%d", open, opened, closed)
	}
	old.op.Unlock()
	r, err := invoke(t, p, id, pluginv1.CapSCPI, "identify", nil)
	if err != nil || r["profile"] != "rigol" {
		t.Fatalf("old device unusable after cancelled reopen: %v %v", r, err)
	}
	_ = p.CloseDevice(context.Background(), id)
}

// The device leaves at once and its node is released when the operation ends,
// not only when somebody opens or closes it again.
func TestCloseOfABusyDevice(t *testing.T) {
	p, _, o, id := exclusivePlugin(t, "rigol")
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	d := p.device(id)
	if err := d.op.Lock(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := p.CloseDevice(ctx, id)
	if status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
	if p.device(id) != nil {
		t.Fatal("device still in map after close")
	}
	if open, opened, closed := o.stats(); open != 1 || opened != 1 || closed != 0 {
		t.Fatalf("exclusive open state: open=%d opened=%d closed=%d", open, opened, closed)
	}
	d.op.Unlock()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if open, _, _ := o.stats(); open == 0 {
			break
		}
	}
	if open, opened, closed := o.stats(); open != 0 || opened != 1 || closed != 1 {
		t.Fatalf("after close: open=%d opened=%d closed=%d", open, opened, closed)
	}
}

func TestOpenDeviceFailureAfterClosingOldLeavesNoLeakedDevice(t *testing.T) {
	p, _, o, id := exclusivePlugin(t, "rigol")
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	o.failOpen()
	err := p.OpenDevice(context.Background(), id, map[string]any{"profile": "generic"})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("err = %v, want Unavailable", err)
	}
	if p.device(id) != nil {
		t.Fatal("failed reopen left a device in the map")
	}
	if open, opened, closed := o.stats(); open != 0 || opened != 1 || closed != 1 {
		t.Fatalf("leaked transport: open=%d opened=%d closed=%d", open, opened, closed)
	}
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatalf("open after failed reopen: %v", err)
	}
	if p.device(id) == nil {
		t.Fatal("device not opened after failed reopen")
	}
	_ = p.CloseDevice(context.Background(), id)
}

func TestConcurrentOpenDeviceSerialised(t *testing.T) {
	p, _, o, id := exclusivePlugin(t, "rigol")
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- p.OpenDevice(context.Background(), id, nil)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent open: %v", err)
		}
	}
	if open, opened, closed := o.stats(); open != 1 || opened != 2 || closed != 1 {
		t.Fatalf("exclusive open state: open=%d opened=%d closed=%d", open, opened, closed)
	}
	if err := p.CloseDevice(context.Background(), id); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentInvokesAreSerialised(t *testing.T) {
	pr, _ := scpi.ProfileByID("tektronix")
	f := scpi.NewFake(pr)
	t.Cleanup(f.Close)
	id := "fake-serial"
	list := func() ([]Entry, error) { return []Entry{{ID: id, Source: "fake", Fake: f}}, nil }
	open := func(e Entry, _ time.Duration) (scpi.Transport, error) {
		return &slowTransport{t: e.Fake.Dial(), d: 200 * time.Microsecond}, nil
	}
	p := NewWith(list, open)
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, ch := range []float64{1, 2} {
		wg.Add(1)
		go func(ch float64) {
			defer wg.Done()
			_, err := invoke(t, p, id, pluginv1.CapOscilloscope, "waveform", map[string]any{"channel": ch, "points": 5})
			errs <- err
		}(ch)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	lines := f.Log()
	src1, src2 := -1, -1
	var curves []int
	for i, ln := range lines {
		switch {
		case strings.Contains(ln, ":DATa:SOUrce CH1"):
			src1 = i
		case strings.Contains(ln, ":DATa:SOUrce CH2"):
			src2 = i
		case strings.Contains(ln, ":CURVe?"):
			curves = append(curves, i)
		}
	}
	if src1 < 0 || src2 < 0 || len(curves) < 2 {
		t.Fatalf("unexpected commands: %q", lines)
	}
	first, second := src1, src2
	if second < first {
		first, second = second, first
	}
	if first >= second || curves[0] >= second {
		t.Fatalf("waveform sequences interleaved (sources %d/%d, curves %v):\n%s", src1, src2, curves, strings.Join(lines, "\n"))
	}
}

func TestCaptureBlocksInvoke(t *testing.T) {
	pr, _ := scpi.ProfileByID("tektronix")
	f := scpi.NewFake(pr)
	t.Cleanup(f.Close)
	id := "fake-cap-serial"
	list := func() ([]Entry, error) { return []Entry{{ID: id, Source: "fake", Fake: f}}, nil }
	open := func(e Entry, _ time.Duration) (scpi.Transport, error) {
		return &slowTransport{t: e.Fake.Dial(), d: 200 * time.Microsecond}, nil
	}
	p := NewWith(list, open)
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	sink := pluginsdk.NewTestSink(16)
	c, _, err := p.StartCapture(context.Background(), pluginsdk.CaptureRequest{
		DeviceID: id, CaptureID: "c1",
		Config:      map[string]any{"channels": []any{1.0}, "trigger": "none"},
		ArtifactDir: t.TempDir(), Clock: pluginsdk.NewClock(1_000),
	}, sink)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := invoke(t, p, id, pluginv1.CapOscilloscope, "waveform", map[string]any{"channel": 2, "points": 5})
		done <- err
	}()
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	lines := f.Log()
	src1, src2 := -1, -1
	var curves []int
	for i, ln := range lines {
		switch {
		case strings.Contains(ln, ":DATa:SOUrce CH1"):
			src1 = i
		case strings.Contains(ln, ":DATa:SOUrce CH2"):
			src2 = i
		case strings.Contains(ln, ":CURVe?"):
			curves = append(curves, i)
		}
	}
	if src1 < 0 || src2 < 0 || len(curves) < 2 {
		t.Fatalf("unexpected commands: %q", lines)
	}
	// Either order is fine; each channel's multi-command sequence must be
	// contiguous and not interleave with the other.
	first, second := src1, src2
	if src2 < src1 {
		first, second = src2, src1
	}
	if first >= curves[0] || curves[0] >= second {
		t.Fatalf("capture and invoke interleaved (ch1 %d, ch2 %d, curves %v):\n%s", src1, src2, curves, strings.Join(lines, "\n"))
	}
}

func TestInvokeDuringTriggerWait(t *testing.T) {
	p, f, id := fakePlugin(t, "rigol")
	f.NeverTrigger()
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, _, err := p.StartCapture(ctx, pluginsdk.CaptureRequest{
		DeviceID: id, CaptureID: "c1",
		Config:      map[string]any{"trigger": "single", "trigger_timeout_s": 30.0},
		ArtifactDir: t.TempDir(), Clock: pluginsdk.NewClock(1_000),
	}, pluginsdk.NewTestSink(8))
	if err != nil {
		t.Fatal(err)
	}
	// The capture waits for the trigger once it polls after arming.
	armed := ":SINGle\n:TRIGger:STATus?"
	if log := waitLog(t, f, armed); !strings.Contains(log, armed) {
		t.Fatalf("the capture did not get to the trigger wait:\n%s", log)
	}
	// Far less than the trigger wait of 30 s, with room for a loaded host.
	ictx, icancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer icancel()
	if _, err := invokeCtx(t, ictx, p, id, pluginv1.CapSCPI, "command", map[string]any{"command": ":RUN"}); err != nil {
		t.Fatalf("invoke during trigger wait: %v", err)
	}
	// A command has no reply: it is sent before the fake has handled it.
	if log := waitLog(t, f, "\n:RUN"); !strings.Contains(log, "\n:RUN") {
		t.Fatalf("invoke did not reach the instrument during the trigger wait:\n%s", log)
	}
	cancel()
	_ = c.Wait()
}

func TestInvokeLockRespectsContext(t *testing.T) {
	p, f, id := fakePlugin(t, "rigol")
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	d := p.device(id)
	if err := d.op.Lock(context.Background()); err != nil {
		t.Fatal(err)
	}
	before := len(f.Log())
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := invokeCtx(t, ctx, p, id, pluginv1.CapSCPI, "command", map[string]any{"command": ":RUN"}); status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
	d.op.Unlock()
	time.Sleep(50 * time.Millisecond)
	for _, ln := range f.Log()[before:] {
		if strings.Contains(ln, ":RUN") {
			t.Fatalf("timed-out command ran later: %q", f.Log()[before:])
		}
	}
}

func TestCaptureAnchorsEventsAtTriggerTime(t *testing.T) {
	p, f, id := nonSynthFakePlugin(t, "tektronix")
	f.CompletionDelay(20) // ~1 s between TRIGGER and the completion (SAVE)
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	sink := pluginsdk.NewTestSink(16)
	start := time.Now()
	c, _, err := p.StartCapture(context.Background(), pluginsdk.CaptureRequest{
		DeviceID: id, CaptureID: "c1",
		Config:      map[string]any{"channels": []any{1.0}, "trigger": "single", "trigger_timeout_s": 10.0},
		ArtifactDir: t.TempDir(), Clock: pluginsdk.NewClock(0),
	}, sink)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	evs := sink.Drain()
	if len(evs) == 0 {
		t.Fatal("no analog events")
	}
	ts := time.Duration(evs[0].TimestampNs)
	// The event anchor must be the first TRIGGER poll, not completion ~1 s later.
	if elapsed-ts < 500*time.Millisecond {
		t.Fatalf("event timestamp %v is near completion %v: not anchored at the trigger", ts, elapsed)
	}
	ci := c.Result().Clock
	if ci == nil || !strings.Contains(ci.Source, "trigger state was first seen") {
		t.Fatalf("clock source = %+v, want trigger-state anchor", ci)
	}
	if ci.ErrorMinNs != 0 || !ci.ErrorMinBounded {
		t.Fatalf("clock lower bound = [%d bounded=%v], want [0 bounded]", ci.ErrorMinNs, ci.ErrorMinBounded)
	}
	if ci.ErrorMaxBounded || ci.ErrorMaxNs != 0 {
		t.Fatalf("clock late side = [%d bounded=%v], want unbounded with no numeric bound", ci.ErrorMaxNs, ci.ErrorMaxBounded)
	}
	if strings.Contains(ci.Note, "at least") || strings.Contains(ci.Note, "reply round trip") ||
		!strings.Contains(ci.Note, "late-side bound is not claimed") {
		t.Fatalf("clock note is misleading: %q", ci.Note)
	}
}

func TestCaptureClockFallbackWhenTriggerNotObserved(t *testing.T) {
	p, f, id := nonSynthFakePlugin(t, "tektronix")
	f.CompleteImmediately()
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	sink := pluginsdk.NewTestSink(16)
	c, _, err := p.StartCapture(context.Background(), pluginsdk.CaptureRequest{
		DeviceID: id, CaptureID: "c1",
		Config:      map[string]any{"channels": []any{1.0}, "trigger": "single", "trigger_timeout_s": 5.0},
		ArtifactDir: t.TempDir(), Clock: pluginsdk.NewClock(0),
	}, sink)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	ci := c.Result().Clock
	if ci == nil {
		t.Fatal("missing clock info")
	}
	if !strings.Contains(ci.Source, "completion") || strings.Contains(ci.Source, "trigger state was first seen") {
		t.Fatalf("fallback clock source = %q", ci.Source)
	}
	if !strings.Contains(ci.Note, "never observed") || !strings.Contains(ci.Note, "anchored at completion") {
		t.Fatalf("fallback clock note = %q", ci.Note)
	}
	if ci.ErrorMinNs != 0 || !ci.ErrorMinBounded || ci.ErrorMaxBounded || ci.ErrorMaxNs != 0 {
		t.Fatalf("fallback clock bounds = [%d, %d] bounded=(%v,%v)", ci.ErrorMinNs, ci.ErrorMaxNs, ci.ErrorMinBounded, ci.ErrorMaxBounded)
	}
}

func TestCaptureValidation(t *testing.T) {
	p, f, id := fakePlugin(t, "rigol")
	dir := t.TempDir()
	bad := []map[string]any{
		{"channels": []any{0.0}},
		{"channels": []any{5.0}},
		{"channels": []any{1.5}},
		{"channels": []any{}},
		{"trigger": "auto"},
		{"trigger_timeout_s": -1.0},
		{"waveform": false},
		{"nonsense": 1.0},
	}
	for _, cfg := range bad {
		before := len(f.Log())
		_, _, err := startCap(t, p, id, cfg, dir)
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%v: want InvalidArgument, got %v", cfg, err)
		}
		if len(f.Log()) != before {
			// the transient connect sends *IDN? only; nothing else may follow
			for _, l := range f.Log()[before:] {
				if !strings.HasPrefix(l, "*IDN") {
					t.Errorf("%v: unexpected traffic %q", cfg, l)
				}
			}
		}
	}
	if _, _, err := p.StartCapture(context.Background(), pluginsdk.CaptureRequest{DeviceID: id, Clock: pluginsdk.NewClock(0)}, pluginsdk.NewTestSink(1)); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("no artifact dir: %v", err)
	}
	if _, _, err := startCap(t, p, "ghost", nil, dir); err == nil {
		t.Error("unknown device accepted")
	}
}

func TestCaptureCancelDuringTriggerWait(t *testing.T) {
	p, f, id := fakePlugin(t, "rigol")
	f.NeverTrigger()
	ctx, cancel := context.WithCancel(context.Background())
	sink := pluginsdk.NewTestSink(8)
	c, _, err := p.StartCapture(ctx, pluginsdk.CaptureRequest{DeviceID: id, Config: map[string]any{"trigger": "single", "trigger_timeout_s": 30.0}, ArtifactDir: t.TempDir(), Clock: pluginsdk.NewClock(0)}, sink)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	cancel()
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("capture did not stop on cancel")
	}
	if n := len(sink.Drain()); n != 0 {
		t.Errorf("%d events after cancel", n)
	}
	// The scope must not go on waiting for a trigger nobody asks for any more.
	waitLog(t, f, ":STOP")
	if log := f.Log(); !strings.EqualFold(log[len(log)-1], ":STOP") {
		t.Errorf("last command %q, want :STOP", log[len(log)-1])
	}
}

// Arming a real instrument asks for the confirmation that acquire asks for.
func TestSingleTriggerNeedsConfirmation(t *testing.T) {
	p, _, fakeID := fakePlugin(t, "rigol")
	for _, c := range []struct {
		id, trigger string
		danger      bool
	}{{"lab", "single", true}, {"lab", "none", false}, {fakeID, "single", false}} {
		pc, err := p.PrepareConfig(context.Background(), c.id, map[string]any{"trigger": c.trigger}, pluginv1.ConfigUse_CONFIG_USE_CAPTURE)
		if err != nil || (len(pc.Dangers) > 0) != c.danger {
			t.Errorf("%s %s: %v %v", c.id, c.trigger, pc, err)
		}
	}
}

func TestInstrumentNamesAreUnique(t *testing.T) {
	t.Setenv(FakeEnv, "rigol")
	for hosts, want := range map[string]string{
		"fake-rigol=tcp://192.0.2.1":          "synthetic",
		"a=tcp://192.0.2.1,a=tcp://192.0.2.2": "two instruments",
	} {
		t.Setenv(HostsEnv, hosts)
		if _, err := New().ListDevices(context.Background()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", hosts, err)
		}
	}
}

// Another caller that waits for a slow open can give up.
func TestWaitForASlowOpenCanBeCancelled(t *testing.T) {
	p, _, id := fakePlugin(t, "rigol")
	life := p.lifecycle(id)
	if err := life.Lock(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer life.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := p.lease(ctx, id, nil); status.Code(err) != codes.DeadlineExceeded {
		t.Errorf("%v", err)
	}
}

func TestSecondCaptureRejectedWhileRunning(t *testing.T) {
	p, f, id := fakePlugin(t, "rigol")
	f.NeverTrigger()
	if err := p.OpenDevice(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, _, err := p.StartCapture(ctx, pluginsdk.CaptureRequest{DeviceID: id, Config: map[string]any{"trigger": "single", "trigger_timeout_s": 30.0}, ArtifactDir: t.TempDir(), Clock: pluginsdk.NewClock(0)}, pluginsdk.NewTestSink(8))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.StartCapture(ctx, pluginsdk.CaptureRequest{DeviceID: id, ArtifactDir: t.TempDir(), Clock: pluginsdk.NewClock(0)}, pluginsdk.NewTestSink(8)); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("second capture: %v", err)
	}
	cancel()
	_ = c.Wait()
}

func TestTriggerTimeoutIsAnError(t *testing.T) {
	p, f, id := fakePlugin(t, "rigol")
	f.NeverTrigger()
	c, _, err := startCap(t, p, id, map[string]any{"trigger": "single", "trigger_timeout_s": 0.2}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err == nil {
		t.Error("a trigger that never fired must fail the capture")
	}
}

// oneBytePort accepts one byte per write, like a congested serial driver.
type oneBytePort struct {
	uart.Port
	got []byte
}

func (o *oneBytePort) Write(p []byte) (int, error) { o.got = append(o.got, p[0]); return 1, nil }

func TestSerialCommandsAreWrittenCompletely(t *testing.T) {
	port := &oneBytePort{}
	if err := (&serialTransport{port: port}).Write([]byte("VOLT 1.8\n")); err != nil || string(port.got) != "VOLT 1.8\n" {
		t.Errorf("the instrument got %q, err %v", port.got, err)
	}
}

// 625 MS/s is 1.6 ns per sample. Rounding that to 2 ns stretched the trace by
// a quarter, and a trace that reaches back before the session was moved.
func TestFractionalPeriodAndEarlyTrace(t *testing.T) {
	sink := pluginsdk.NewTestSink(8)
	c := &capture{sink: sink}
	n := maxChunk + 10
	if err := c.emitWaveform(context.Background(), 1, &scpi.Waveform{DT: 1.6e-9, T0: -1e-3, Volts: make([]float32, n)}, 400_000); err != nil {
		t.Fatal(err)
	}
	evs := sink.Drain()
	if len(evs) != 2 || evs[0].GetTimestampNs() != -600_000 || evs[1].GetTimestampNs() != -600_000+int64(maxChunk)*8/5 {
		t.Fatalf("%d events at %d, %d", len(evs), evs[0].GetTimestampNs(), evs[1].GetTimestampNs())
	}
	if a := evs[0].GetAnalog(); a.GetSamplePeriodNs() != 2 || math.Abs(a.GetSamplePeriodExactNs()-1.6) > 1e-9 {
		t.Errorf("period %d ns, exact %g ns", a.GetSamplePeriodNs(), a.GetSamplePeriodExactNs())
	}
}

// Closing while another call opens or closes the same device must not leave it
// open, also when the caller does not wait for that.
func TestCloseDuringAnotherOpenOrClose(t *testing.T) {
	bg := context.Background()
	short := func() context.Context {
		ctx, cancel := context.WithTimeout(bg, 20*time.Millisecond)
		t.Cleanup(cancel)
		return ctx
	}
	settled := func(o *exclusiveOpener, want int) bool {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if open, _, _ := o.stats(); open == want {
				time.Sleep(20 * time.Millisecond) // and it stays so
				open, _, _ = o.stats()
				return open == want
			}
		}
		return false
	}

	t.Run("open device, another call holds the lock", func(t *testing.T) {
		p, _, o, id := exclusivePlugin(t, "rigol")
		if err := p.OpenDevice(bg, id, nil); err != nil {
			t.Fatal(err)
		}
		life := p.lifecycle(id)
		_ = life.Lock(bg)
		if err := p.CloseDevice(short(), id); status.Code(err) != codes.DeadlineExceeded {
			t.Errorf("close: %v", err)
		}
		life.Unlock()
		if !settled(o, 0) || p.device(id) != nil {
			t.Error("the device is still open")
		}
	})

	// A slow open finishes after the close gave up waiting for it.
	t.Run("during a slow open", func(t *testing.T) {
		p, _, o, id := exclusivePlugin(t, "rigol")
		entered, finish := make(chan struct{}), make(chan struct{})
		p.open = func(e Entry, d time.Duration) (scpi.Transport, error) {
			close(entered)
			<-finish
			return o.openTransport(e, d)
		}
		opened := make(chan error, 1)
		go func() { opened <- p.OpenDevice(bg, id, nil) }()
		<-entered
		if err := p.CloseDevice(short(), id); status.Code(err) != codes.DeadlineExceeded {
			t.Errorf("close: %v", err)
		}
		close(finish)
		if err := <-opened; err != nil {
			t.Fatal(err)
		}
		if !settled(o, 0) || p.device(id) != nil {
			t.Error("the device is still open")
		}
	})

	// An open that was called before the close and waits longer does not undo it,
	// and an open that was called after it is left alone.
	t.Run("order of the calls", func(t *testing.T) {
		p, _, o, id := exclusivePlugin(t, "rigol")
		life := p.lifecycle(id)
		_ = life.Lock(bg)
		before := make(chan error, 1)
		go func() { before <- p.OpenDevice(bg, id, nil) }()
		for {
			p.mu.Lock()
			n := p.calls
			p.mu.Unlock()
			if n == 1 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		_ = p.CloseDevice(short(), id)
		life.Unlock()
		if err := <-before; status.Code(err) != codes.Aborted {
			t.Errorf("open called before the close: %v", err)
		}
		if err := p.OpenDevice(bg, id, nil); err != nil {
			t.Fatal(err)
		}
		if !settled(o, 1) || p.device(id) == nil {
			t.Error("an open called after the close was closed by it")
		}
		if err := p.CloseDevice(bg, id); err != nil || !settled(o, 0) {
			t.Errorf("last close: %v", err)
		}
	})
}
