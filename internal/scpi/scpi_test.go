package scpi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestParseAddr(t *testing.T) {
	cases := []struct {
		in   string
		want Addr
		bad  bool
	}{
		{"192.168.1.5", Addr{KindTCP, "192.168.1.5:5025", 0}, false},
		{"tcp://scope.lan:5555", Addr{KindTCP, "scope.lan:5555", 0}, false},
		{"tcp://[::1]", Addr{KindTCP, "[::1]:5025", 0}, false},
		{"serial:/dev/ttyUSB0@115200", Addr{KindSerial, "/dev/ttyUSB0", 115200}, false},
		{"serial:/dev/ttyUSB0", Addr{KindSerial, "/dev/ttyUSB0", 9600}, false},
		{"usbtmc:/dev/usbtmc0", Addr{KindUSBTMC, "/dev/usbtmc0", 0}, false},
		{"", Addr{}, true},
		{"serial:", Addr{}, true},
		{"serial:/dev/x@zero", Addr{}, true},
		{"usbtmc:", Addr{}, true},
		{"/dev/ttyUSB0", Addr{}, true},
	}
	for _, c := range cases {
		got, err := ParseAddr(c.in)
		if (err != nil) != c.bad {
			t.Errorf("%q: err %v, bad=%v", c.in, err, c.bad)
			continue
		}
		if !c.bad && got != c.want {
			t.Errorf("%q: %+v, want %+v", c.in, got, c.want)
		}
		if !c.bad {
			if back, err := ParseAddr(got.String()); err != nil || back != got {
				t.Errorf("%q: String() %q does not round-trip: %+v %v", c.in, got.String(), back, err)
			}
		}
	}
}

func TestIsQuery(t *testing.T) {
	yes := []string{"*IDN?", ":MEAS:ITEM? VPP,CHAN1", "*IDN?;*OPC?", `:SYST:LANG? ; :SYST:ERR?`, `:DISP:TEXT? ";"`}
	no := []string{"", "*RST", ":RUN", "*IDN?;:RUN", ":CHAN1:SCAL 1", ":RUN;*IDN?", "*IDN?\n:RUN", "*IDN?\r", "*IDN?\x00", ":X \"a?"}
	for _, c := range yes {
		if !IsQuery(c) {
			t.Errorf("IsQuery(%q) = false", c)
		}
	}
	for _, c := range no {
		if IsQuery(c) {
			t.Errorf("IsQuery(%q) = true", c)
		}
	}
}

func TestParseIDN(t *testing.T) {
	i := ParseIDN("RIGOL TECHNOLOGIES,DS1054Z,DS1ZA1,00.04.04.SP4,extra")
	if i.Manufacturer != "RIGOL TECHNOLOGIES" || i.Model != "DS1054Z" || i.Serial != "DS1ZA1" || i.Firmware != "00.04.04.SP4,extra" {
		t.Fatalf("%+v", i)
	}
	if p := ParseIDN("garbage"); p.Manufacturer != "garbage" || p.Model != "" {
		t.Fatalf("%+v", p)
	}
	if Detect(i).ID != "rigol" || Detect(ParseIDN("Siglent Technologies,SDS1104X-E,1,2")).ID != "siglent" || Detect(ParseIDN("TEKTRONIX,DPO2024B,C012345,CF:91.1CT")).ID != "tektronix" || Detect(ParseIDN("ACME,X,1,2")).ID != "generic" {
		t.Fatal("profile detection")
	}
}

// scripted is a Transport that answers with prepared chunks.
type scripted struct {
	chunks [][]byte
	wrote  []string
	delay  error // returned once chunks run out
}

func (s *scripted) Write(p []byte) error { s.wrote = append(s.wrote, string(p)); return nil }
func (s *scripted) Read(p []byte, _ time.Duration) (int, error) {
	if len(s.chunks) == 0 {
		if s.delay != nil {
			return 0, s.delay
		}
		return 0, ErrTimeout
	}
	n := copy(p, s.chunks[0])
	if n < len(s.chunks[0]) {
		s.chunks[0] = s.chunks[0][n:]
	} else {
		s.chunks = s.chunks[1:]
	}
	return n, nil
}
func (s *scripted) Close() error     { return nil }
func (s *scripted) Describe() string { return "scripted" }

func inst(chunks ...string) (*Instrument, *scripted) {
	s := &scripted{}
	for _, c := range chunks {
		s.chunks = append(s.chunks, []byte(c))
	}
	i := NewInstrument(s)
	i.Timeout = 200 * time.Millisecond
	return i, s
}

func TestQueryLineAcrossChunks(t *testing.T) {
	i, s := inst("RIGOL,DS", "1054Z,1,2\r", "\n")
	got, err := i.Query("*IDN?")
	if err != nil || got != "RIGOL,DS1054Z,1,2" {
		t.Fatalf("%q %v", got, err)
	}
	if s.wrote[0] != "*IDN?\n" {
		t.Fatalf("wrote %q", s.wrote)
	}
}

func TestQueryTimeout(t *testing.T) {
	i, _ := inst()
	if _, err := i.Query("*IDN?"); !errors.Is(err, ErrTimeout) {
		t.Fatalf("%v", err)
	}
}

func TestRefusesControlCharacters(t *testing.T) {
	i, s := inst("x\n")
	for _, c := range []string{"*IDN?\n:RUN", "", "  ", "a\x00b"} {
		if err := i.Command(c); err == nil {
			t.Errorf("Command(%q) accepted", c)
		}
	}
	if len(s.wrote) != 0 {
		t.Fatalf("something was written: %q", s.wrote)
	}
}

func TestBlocks(t *testing.T) {
	payload := "\x00\x01\n\x02#5"
	good := "#1" + "6" + payload + "\n"
	cases := []struct {
		name   string
		chunks []string
		want   string
		prefix string
		bad    string
	}{
		{"definite", []string{good}, payload, "", ""},
		{"split everywhere", []string{"#", "1", "6", payload[:2], payload[2:], "\n"}, payload, "", ""},
		{"with prefix", []string{"DAT2," + good}, payload, "DAT2,", ""},
		{"no terminator", []string{"#1" + "6" + payload}, payload, "", ""},
		{"crlf terminator", []string{"#1" + "6" + payload + "\r\n"}, payload, "", ""},
		{"indefinite", []string{"#0abc\n"}, "abc", "", ""},
		{"truncated", []string{"#210" + "abc"}, "", "", "cut short"},
		{"not a block", []string{"+1.5E+00\n"}, "", "", "not a binary block"},
		{"bad digits", []string{"#x"}, "", "", "bad digit count"},
		{"bad length", []string{"#2zz"}, "", "", "bad length"},
		{"huge", []string{"#9999999999"}, "", "", "exceeds"},
	}
	for _, c := range cases {
		i, _ := inst(c.chunks...)
		got, prefix, err := i.QueryBinary(":WAV:DATA?")
		if c.bad != "" {
			if err == nil || !strings.Contains(err.Error(), c.bad) {
				t.Errorf("%s: err %v, want %q", c.name, err, c.bad)
			}
			continue
		}
		if err != nil || string(got) != c.want || prefix != c.prefix {
			t.Errorf("%s: %q %q %v", c.name, got, prefix, err)
		}
	}
}

func TestBlockTerminatorKeepsStreamInStep(t *testing.T) {
	i, _ := inst("#13abc\n", "42\n")
	if d, _, err := i.QueryBinary("A?"); err != nil || string(d) != "abc" {
		t.Fatalf("%q %v", d, err)
	}
	// Reply bytes left over from a previous reply never leak into the next query.
	i2, _ := inst("#13abc\nSTALE\n")
	if _, _, err := i2.QueryBinary("A?"); err != nil {
		t.Fatal(err)
	}
	if _, err := i2.Query("B?"); err == nil {
		t.Fatal("stale bytes were returned as the next reply")
	}
	if i2.StaleBytes() == 0 {
		t.Fatal("stale bytes not counted")
	}
}

func TestQueryRawIdle(t *testing.T) {
	i, _ := inst("BM12", "34567")
	b, err := i.QueryRaw("SCDP", 20*time.Millisecond, 1<<20)
	if err != nil || string(b) != "BM1234567" {
		t.Fatalf("%q %v", b, err)
	}
	i2, _ := inst("0123456789")
	if _, err := i2.QueryRaw("SCDP", 20*time.Millisecond, 5); err == nil {
		t.Fatal("limit not enforced")
	}
}

func TestVRMSMapping(t *testing.T) {
	for _, c := range []struct {
		p   *Profile
		typ string
	}{
		{Rigol(), "ITEM? VRMS"},
		{Siglent(), "VALue? RMS"},
		{Tektronix(), "TYPe RMS"},
	} {
		s, f := fakeScope(t, c.p)
		m, err := s.Measure("vrms", 1)
		if err != nil || m["valid"] != true {
			t.Fatalf("%s: %v %v", c.p.ID, m, err)
		}
		log := strings.Join(f.Log(), "\n")
		if !strings.Contains(log, c.typ) {
			t.Errorf("%s: vrms did not use %q:\n%s", c.p.ID, c.typ, log)
		}
		if c.p.ID == "tektronix" && strings.Contains(log, "CRMs") {
			t.Errorf("tektronix vrms still requests cycle RMS:\n%s", log)
		}
	}
}

func TestGenericErrorQueue(t *testing.T) {
	s, _ := fakeScope(t, Generic())
	if code, msg, err := s.ErrorQueue(); err != nil || code != 0 {
		t.Fatalf("empty queue: %d %q %v", code, msg, err)
	}
	if err := s.I.Command(":BOGUS 1"); err != nil {
		t.Fatal(err)
	}
	if code, msg, err := s.ErrorQueue(); err != nil || code != -113 || !strings.Contains(msg, "Undefined header") {
		t.Fatalf("queued error: %d %q %v", code, msg, err)
	}
}

func TestWaitDoneTekNeedsCompletion(t *testing.T) {
	// TRIGger:STATE? reports triggered while the record is still being
	// acquired; only ACQuire:STATE? = 0 means done.
	rec := &scripted{chunks: [][]byte{
		[]byte("TRIG\n"), []byte("1\n"),
		[]byte("TRIG\n"), []byte("1\n"),
		[]byte("TRIG\n"), []byte("0\n"),
	}}
	s := NewScope(NewInstrument(rec), Tektronix(), 4)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	st, err := s.WaitDone(ctx, time.Second, time.Millisecond)
	if err != nil || st != "triggered" {
		t.Fatalf("WaitDone: %q %v", st, err)
	}
	if len(rec.wrote) != 6 {
		t.Fatalf("polled %d commands, want 6 (a trigger alone is not completion): %q", len(rec.wrote), rec.wrote)
	}
}

func TestErrorQueueProfiles(t *testing.T) {
	for _, p := range []*Profile{Rigol(), Siglent(), Tektronix()} {
		t.Run(p.ID, func(t *testing.T) {
			s, _ := fakeScope(t, p)
			if code, msg, err := s.ErrorQueue(); err != nil || code != 0 {
				t.Fatalf("empty queue: %d %q %v", code, msg, err)
			}
			if err := s.I.Command(":BOGUS 1"); err != nil {
				t.Fatal(err)
			}
			want := -113
			if p.ID == "tektronix" {
				want = 113 // Tek reports event codes without a minus sign
			}
			code, msg, err := s.ErrorQueue()
			if err != nil || code != want || !strings.Contains(msg, "Undefined header") {
				t.Fatalf("queued error: %d %q %v", code, msg, err)
			}
			if code, msg, err := s.ErrorQueue(); err != nil || code != 0 {
				t.Fatalf("drained queue: %d %q %v", code, msg, err)
			}
		})
	}
}

func TestErrorQueueParse(t *testing.T) {
	i, _ := inst("-113,\"Undefined header\"\n")
	c, m, err := i.ErrorQueue()
	if err != nil || c != -113 || m != "Undefined header" {
		t.Fatalf("%d %q %v", c, m, err)
	}

	// Tektronix :ALLEv? marks an empty queue with event code 0 or 1.
	tekOK := func(code int, _ string) bool { return code <= 1 }
	i = NewInstrument(&scripted{chunks: [][]byte{[]byte("1,\"No events to report - new events pending *ESR?\"\n")}})
	if c, _, err := i.ErrorQueueOf("", ":ALLEv?", tekOK); err != nil || c != 0 {
		t.Fatalf("empty :ALLEv?: %d %v", c, err)
	}

	// Several pairs, comma- or newline-separated: the first real error wins.
	// Tek reports positive event codes, so 222 is an error there.
	i = NewInstrument(&scripted{chunks: [][]byte{[]byte("1,\"No events to report\",222,\"Data out of range\"\n141,\"Invalid character data\"\n")}})
	if c, m, err := i.ErrorQueueOf("", ":ALLEv?", tekOK); err != nil || c != 222 || m != "Data out of range" {
		t.Fatalf("multi-event :ALLEv?: %d %q %v", c, m, err)
	}

	// The pre-query (Tektronix *ESR?) is sent before the queue query.
	rec := &scripted{chunks: [][]byte{[]byte("180\n"), []byte("0,\"No events to report - queue empty\"\n")}}
	i = NewInstrument(rec)
	if c, _, err := i.ErrorQueueOf("*ESR?", ":ALLEv?", tekOK); err != nil || c != 0 {
		t.Fatalf("pre-query: %d %v", c, err)
	}
	var sent []string
	for _, w := range rec.wrote {
		sent = append(sent, strings.TrimSpace(w))
	}
	if len(sent) != 2 || sent[0] != "*ESR?" || sent[1] != ":ALLEv?" {
		t.Fatalf("pre-query order: %q", sent)
	}

	// A reply with no code,"message" pair is an error, not an empty queue.
	i = NewInstrument(&scripted{chunks: [][]byte{[]byte("nonsense\n")}})
	if _, _, err := i.ErrorQueue(); err == nil {
		t.Fatal("unparseable reply accepted")
	}

	// Doubled quotes inside a quoted message are one literal quote.
	i = NewInstrument(&scripted{chunks: [][]byte{[]byte("-113,\"Bad \"\"FOO\"\" command\"\n")}})
	if c, m, err := i.ErrorQueue(); err != nil || c != -113 || m != `Bad "FOO" command` {
		t.Fatalf("doubled quotes: %d %q %v", c, m, err)
	}
	// An unquoted message may contain commas; only a comma followed by
	// another code,message pair separates entries.
	i = NewInstrument(&scripted{chunks: [][]byte{[]byte("-113,Undefined header, extra info\n")}})
	if c, m, err := i.ErrorQueue(); err != nil || c != -113 || m != "Undefined header, extra info" {
		t.Fatalf("unquoted comma: %d %q %v", c, m, err)
	}
	evs, ok := parseErrorEvents("-113,foo, -222,bar\n")
	if !ok || len(evs) != 2 || evs[0].code != -113 || evs[0].msg != "foo" || evs[1].code != -222 || evs[1].msg != "bar" {
		t.Fatalf("unquoted pairs: %+v %v", evs, ok)
	}
	// A bare code (some instruments answer 0 for an empty queue) is valid.
	i = NewInstrument(&scripted{chunks: [][]byte{[]byte("0\n")}})
	if c, m, err := i.ErrorQueue(); err != nil || c != 0 || m != "" {
		t.Fatalf("bare 0: %d %q %v", c, m, err)
	}
	i = NewInstrument(&scripted{chunks: [][]byte{[]byte("1\n")}})
	if c, _, err := i.ErrorQueueOf("", ":ALLEv?", tekOK); err != nil || c != 0 {
		t.Fatalf("bare Tek empty event: %d %v", c, err)
	}
}

func TestWaveformMath(t *testing.T) {
	w := &Waveform{Channel: 1, T0: -1, DT: 0.5, Volts: []float32{-2, 0, 2, 0}}
	s := w.Stats()
	if s.N != 4 || s.Min != -2 || s.Max != 2 || s.Vpp != 4 || s.Mean != 0 || math.Abs(s.RMS-math.Sqrt(2)) > 1e-9 {
		t.Fatalf("%+v", s)
	}
	e := w.Envelope(2)
	if len(e.Min) != 2 || e.Min[0] != -2 || e.Max[0] != 0 || e.Min[1] != 0 || e.Max[1] != 2 || e.BucketDT != 1 {
		t.Fatalf("%+v", e)
	}
	if e := w.Envelope(100); len(e.Min) != 4 {
		t.Fatalf("envelope longer than the data: %+v", e)
	}
	if (&Waveform{}).Stats().N != 0 || len((&Waveform{}).Envelope(5).Min) != 0 {
		t.Fatal("empty waveform")
	}
	var b bytes.Buffer
	if err := w.WriteCSV(&b); err != nil || !strings.HasPrefix(b.String(), "time_s,ch1_volts\n-1,-2\n-0.5,0\n") {
		t.Fatalf("%q %v", b.String(), err)
	}
}

func fakeScope(t *testing.T, p *Profile) (*Scope, *Fake) {
	t.Helper()
	f := NewFake(p)
	t.Cleanup(f.Close)
	i := NewInstrument(f.Dial())
	i.Timeout = 2 * time.Second
	t.Cleanup(func() { _ = i.Close() })
	return NewScope(i, p, 4), f
}

func TestSetTimebaseEnablesDelayMode(t *testing.T) {
	s, _ := fakeScope(t, Tektronix())
	off := 0.0005
	cmds, err := s.SetTimebase(nil, &off)
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) != 2 || cmds[0] != ":HORizontal:DELay:MODe 1" || !strings.HasPrefix(cmds[1], ":HORizontal:DELay:TIMe") {
		t.Fatalf("commands: %q", cmds)
	}
	if v, err := s.I.Query(":HORizontal:DELay:MODe?"); err != nil || lastValue(v) != "1" {
		t.Fatalf("delay mode %q %v", v, err)
	}
	scale := 0.001
	cmds, err = s.SetTimebase(&scale, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cmds {
		if strings.Contains(c, "DELay:MODe") {
			t.Fatalf("scale-only write sent %q", c)
		}
	}
}

func TestScopeAgainstFake(t *testing.T) {
	for _, p := range []*Profile{Rigol(), Siglent(), Tektronix()} {
		t.Run(p.ID, func(t *testing.T) {
			s, f := fakeScope(t, p)
			idn, err := s.I.Identify()
			if err != nil || !strings.Contains(idn.Raw, "SYNTHETIC") || Detect(idn).ID != p.ID {
				t.Fatalf("%+v %v", idn, err)
			}

			st, err := s.ChannelState(2)
			if err != nil || st["scale_v_per_div"] != 1.0 || st["enabled"] != true || st["coupling"] != "DC" {
				t.Fatalf("%v %v", st, err)
			}
			scale, off, probe, off2 := 0.5, 0.1, 10.0, false
			cmds, err := s.ConfigureChannel(2, ChannelSettings{Scale: &scale, Offset: &off, Probe: &probe, Coupling: "ac", Enabled: &off2})
			if err != nil || len(cmds) != 5 {
				t.Fatalf("%v %v", cmds, err)
			}
			st, _ = s.ChannelState(2)
			if st["scale_v_per_div"] != 0.5 || st["offset_v"] != 0.1 || st["probe_ratio"] != 10.0 || st["coupling"] != "AC" {
				t.Fatalf("settings did not stick: %v", st)
			}
			if p.ID == "tektronix" {
				if _, err := s.Waveform(2); err == nil || !strings.Contains(err.Error(), "is off") {
					t.Fatalf("disabled channel waveform: %v", err)
				}
			}
			// The waveform transfer needs the channel enabled; the test above
			// turned it off to exercise configure_channel.
			on := true
			if _, err := s.ConfigureChannel(2, ChannelSettings{Enabled: &on}); err != nil {
				t.Fatalf("re-enable CH2: %v", err)
			}
			if _, err := s.I.Query(":SYSTem:ERRor?"); err != nil {
				t.Fatal(err)
			}

			tb, err := s.Timebase()
			if err != nil || tb["scale_s_per_div"] != 0.0005 {
				t.Fatalf("%v %v", tb, err)
			}
			ts := 0.001
			if _, err := s.SetTimebase(&ts, nil); err != nil {
				t.Fatal(err)
			}
			if tb, _ = s.Timebase(); tb["scale_s_per_div"] != 0.001 {
				t.Fatalf("%v", tb)
			}

			lvl := 0.25
			if _, err := s.SetTrigger(TriggerSettings{Channel: 3, Slope: "falling", Level: &lvl, Sweep: "normal"}); err != nil {
				t.Fatal(err)
			}
			tr, err := s.Trigger()
			if err != nil || tr["source"] != p.Source(3) || tr["slope"] != "falling" || tr["level_v"] != 0.25 || tr["sweep"] != "normal" {
				t.Fatalf("%v %v", tr, err)
			}

			if _, err := s.Acquire("single"); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			state, err := s.WaitDone(ctx, 3*time.Second, time.Millisecond)
			if err != nil || state != "triggered" {
				t.Fatalf("%s %v", state, err)
			}

			w, err := s.Waveform(2)
			if err != nil {
				t.Fatal(err)
			}
			if len(w.Volts) != fakePoints || w.DT <= 0 {
				t.Fatalf("%d points dt %v", len(w.Volts), w.DT)
			}
			// Channel 2 carries a 1.0 V sine; quantisation is a few mV.
			if sp := w.Stats(); math.Abs(sp.Max-1.0) > 0.05 || math.Abs(sp.Min+1.0) > 0.05 {
				t.Fatalf("amplitude %+v", sp)
			}
			m, err := s.Measure("vpp", 3)
			if err != nil || m["valid"] != true || math.Abs(m["value"].(float64)-3.0) > 1e-6 {
				t.Fatalf("%v %v", m, err)
			}
			if p.ID == "tektronix" {
				if m, err := s.Measure("duty", 1); err != nil || m["valid"] != true || m["value"] != 50.0 {
					t.Fatalf("DPO duty: %v %v", m, err)
				}
			} else if m, _ := s.Measure("duty", 1); m["valid"] != false {
				t.Fatalf("9.9E37 must be invalid: %v", m)
			}
			img, mime, err := s.Screenshot()
			if err != nil || len(img) < 8 || (mime != "image/png" && mime != "image/bmp") {
				t.Fatalf("%d bytes %s %v", len(img), mime, err)
			}
			if q, _, err := s.I.ErrorQueue(); err != nil || q != 0 {
				t.Fatalf("unexpected instrument errors %d %v (log %v)", q, err, f.Log())
			}
		})
	}
}

func TestScopeValidation(t *testing.T) {
	s, f := fakeScope(t, Rigol())
	bad := -1.0
	nan := math.NaN()
	for name, err := range map[string]error{
		"channel 0":      func() error { _, e := s.ConfigureChannel(0, ChannelSettings{Scale: &bad}); return e }(),
		"channel 9":      func() error { _, e := s.ConfigureChannel(9, ChannelSettings{Scale: &bad}); return e }(),
		"negative scale": func() error { _, e := s.ConfigureChannel(1, ChannelSettings{Scale: &bad}); return e }(),
		"nan offset":     func() error { _, e := s.ConfigureChannel(1, ChannelSettings{Offset: &nan}); return e }(),
		"bad coupling":   func() error { _, e := s.ConfigureChannel(1, ChannelSettings{Coupling: "dc;:RUN"}); return e }(),
		"empty":          func() error { _, e := s.ConfigureChannel(1, ChannelSettings{}); return e }(),
		"bad slope":      func() error { _, e := s.SetTrigger(TriggerSettings{Slope: "sideways"}); return e }(),
		"bad sweep":      func() error { _, e := s.SetTrigger(TriggerSettings{Sweep: "x"}); return e }(),
		"bad action":     func() error { _, e := s.Acquire("explode"); return e }(),
		"bad item":       func() error { _, e := s.Measure("bogus", 1); return e }(),
		"bad timebase":   func() error { _, e := s.SetTimebase(&bad, nil); return e }(),
	} {
		if err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if got := f.Log(); len(got) != 0 {
		t.Fatalf("a rejected request still reached the instrument: %v", got)
	}
}

func TestGenericProfileHasNoScope(t *testing.T) {
	s := NewScope(NewInstrument(&scripted{}), Generic(), 0)
	if _, err := s.Timebase(); err == nil || !strings.Contains(err.Error(), "no oscilloscope profile") {
		t.Fatalf("%v", err)
	}
	if s.Channels != 4 {
		t.Fatal("default channel count")
	}
}

func TestWaitDoneTimeoutAndCancel(t *testing.T) {
	s, _ := fakeScope(t, Rigol())
	ctx := context.Background()
	if st, err := s.WaitDone(ctx, 20*time.Millisecond, 5*time.Millisecond); err != nil || st != "stopped" {
		t.Fatalf("stopped scope: %s %v", st, err)
	}
	if _, err := s.Acquire("run"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WaitDone(ctx, 30*time.Millisecond, 5*time.Millisecond); err == nil || !strings.Contains(err.Error(), "acquisition did not complete within") {
		t.Fatalf("%v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.WaitDone(cctx, time.Second, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}

func TestHeaderReplyNormalisation(t *testing.T) {
	p := *Rigol()
	p.ID = "test"
	i := NewInstrument(&seqTransport{replies: []string{
		":CHAN1:SCALE 2.0000\n",
		":CHAN1:OFFSET 100.0E-3\n",
		":CHAN1:COUPLING AC\n",
		":CHAN1:DISPLAY 1\n",
		":CHAN1:PROBE 10\n",
	}})
	s := NewScope(i, &p, 4)
	st, err := s.ChannelState(1)
	if err != nil {
		t.Fatal(err)
	}
	if st["scale_v_per_div"] != 2.0 || st["offset_v"] != 0.1 || st["coupling"] != "AC" ||
		st["enabled"] != true || st["probe_ratio"] != 10.0 {
		t.Fatalf("header replies not normalised: %v", st)
	}

	i = NewInstrument(&seqTransport{replies: []string{
		":TRIGGER:MAIN:EDGE:SOURCE CHAN2\n",
		":TRIGGER:MAIN:EDGE:SLOPE NEG\n",
		":TRIGGER:MAIN:LEVEL 1.5\n",
		":TRIGGER:MAIN:SWEEP NORM\n",
	}})
	s = NewScope(i, &p, 4)
	tr, err := s.Trigger()
	if err != nil {
		t.Fatal(err)
	}
	if tr["source"] != "CHAN2" || tr["slope"] != "falling" || tr["level_v"] != 1.5 || tr["sweep"] != "normal" {
		t.Fatalf("trigger header replies not normalised: %v", tr)
	}

	i = NewInstrument(&seqTransport{replies: []string{":TRIGGER:STATUS TD\n"}})
	s = NewScope(i, &p, 4)
	if state, raw, err := s.TriggerState(); err != nil || state != "triggered" || raw != "TD" {
		t.Fatalf("trigger state: %q %q %v", state, raw, err)
	}

	i = NewInstrument(&seqTransport{replies: []string{"SAV\n"}})
	s = NewScope(i, Tektronix(), 4)
	if state, raw, err := s.TriggerState(); err != nil || state != "stopped" || raw != "SAV" {
		t.Fatalf("DPO stopped state: %q %q %v", state, raw, err)
	}

	i = NewInstrument(&seqTransport{replies: []string{":MEASURE:ITEM 1.5\n"}})
	s = NewScope(i, &p, 4)
	m, err := s.Measure("vpp", 1)
	if err != nil || m["value"] != 1.5 || m["raw"] != "1.5" {
		t.Fatalf("measurement header reply: %v %v", m, err)
	}
}

func TestEnableHooksAndProbeGain(t *testing.T) {
	p := *Rigol()
	p.ID = "test"
	p.ChanProbe = ":PROBE:GAIN"
	p.ChanEnable = ""
	p.ProbeGain = true
	p.EnableQuery = func(ch int) string { return fmt.Sprintf(":SELect:CH%d?", ch) }
	p.EnableCmd = func(ch int, on bool) string {
		v := "OFF"
		if on {
			v = "ON"
		}
		return fmt.Sprintf(":SELect:CH%d %s", ch, v)
	}
	i := NewInstrument(&seqTransport{replies: []string{
		":CHAN1:SCALE 2.0000\n",
		":CHAN1:OFFSET 0.0E+0\n",
		":CHAN1:COUPLING DC\n",
		":SELECT:CH1 1\n",
		":CH1:PROBE:GAIN 100.0E-3\n",
	}})
	s := NewScope(i, &p, 4)
	st, err := s.ChannelState(1)
	if err != nil {
		t.Fatal(err)
	}
	if st["enabled"] != true || st["probe_ratio"] != 10.0 {
		t.Fatalf("enable/probe hooks: %v", st)
	}

	ratio, on := 10.0, false
	rec := &scripted{}
	si := NewInstrument(rec)
	ss := NewScope(si, &p, 4)
	cmds, err := ss.ConfigureChannel(1, ChannelSettings{Probe: &ratio, Enabled: &on})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) != 2 || cmds[0] != ":CHANnel1:PROBE:GAIN 0.1" || cmds[1] != ":SELect:CH1 OFF" {
		t.Fatalf("commands: %q", cmds)
	}
}

func TestConfigureChannelProbeBeforeScale(t *testing.T) {
	rec := &scripted{}
	s := NewScope(NewInstrument(rec), Tektronix(), 4)
	scale, probe, off := 0.5, 1.0, 0.2
	cmds, err := s.ConfigureChannel(1, ChannelSettings{Scale: &scale, Offset: &off, Probe: &probe})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) != 3 ||
		!strings.HasPrefix(cmds[0], ":CH1:PRObe:GAIN") ||
		!strings.HasPrefix(cmds[1], ":CH1:SCAle") ||
		!strings.HasPrefix(cmds[2], ":CH1:OFFSet") {
		t.Fatalf("probe must precede scale and offset: %q", cmds)
	}
}

func TestParseFloatEchoedHeader(t *testing.T) {
	for in, want := range map[string]float64{
		"1.0E-3":                  1e-3,
		":CH1:OFFSET 1.0E-3":      1e-3,
		":TRIGGER:MAIN:LEVEL 1.5": 1.5,
	} {
		got, err := parseFloat(in)
		if err != nil || got != want {
			t.Fatalf("parseFloat(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := parseFloat("OFF"); err == nil {
		t.Fatal("OFF parsed as a number")
	}
}

func TestDPOPreamble(t *testing.T) {
	positional := `1;8;BIN;RP;MSB;"Ch1, DC coupling, 2.000V/div, 1.000ms/div, 1250000 points, Sample mode";1250000;Y;"s";8.0000E-9;-4.9824E-3;0;"V";80.0000E-3;98.5000;0.0E+0;COMPOSITE_YT;1250000;200000000`
	m := parseDPOPreamble(positional)
	if m["BYT_NR"] != "1" || m["ENCDG"] != "BIN" || m["BN_FMT"] != "RP" || m["NR_PT"] != "1250000" ||
		m["XUNIT"] != "s" || m["YUNIT"] != "V" || m["COMPOSITION"] != "COMPOSITE_YT" {
		t.Fatalf("positional parse: %v", m)
	}
	if x, err := dpoNumber(m, "XINCR"); err != nil || x != 8e-9 {
		t.Fatalf("XINCR %v %v", x, err)
	}
	keyed := `:WFMOUTPRE:BYT_NR 1;BIT_NR 8;ENCDG BINARY;BN_FMT RP;BYT_OR MSB;WFID "Ch1, DC coupling";NR_PT 1250000;PT_FMT Y;XUNIT "s";XINCR 8.0000E-9;XZERO -4.9824E-3;PT_OFF 0;YUNIT "V";YMULT 80.0000E-3;YOFF 98.5000;YZERO 0.0E+0;COMPOSITION COMPOSITE_YT;RECORDLENGTH 1250000;FILTERFREQ 200000000`
	k := parseDPOPreamble(keyed)
	if k["BYT_NR"] != "1" || k["ENCDG"] != "BINARY" || k["WFID"] != "Ch1, DC coupling" || k["YOFF"] != "98.5000" {
		t.Fatalf("keyed parse: %v", k)
	}
	if parts := splitSCPIList(`a;"b;c";d`); len(parts) != 3 || parts[1] != `"b;c"` {
		t.Fatalf("split: %q", parts)
	}
}

func TestDPOPreambleRejections(t *testing.T) {
	pre := `1;8;ASC;RP;MSB;"Ch1";1200;Y;"s";1.0E-6;-6.0E-4;0;"V";40.0E-3;127;0;COMPOSITE_YT;1200;200000000`
	i := NewInstrument(&seqTransport{replies: []string{"1\n", "SAM\n", "COMPOSITE_YT\n", "1250000\n", pre + "\n"}})
	if _, err := dpoWaveform(i, Tektronix(), 1); err == nil || !strings.Contains(err.Error(), "encoding") {
		t.Fatalf("ASCII encoding accepted: %v", err)
	}
}

func TestPNGEnd(t *testing.T) {
	png := fakePNG()
	if n := pngEnd(png); n != len(png) {
		t.Fatalf("complete PNG end = %d, want %d", n, len(png))
	}
	if n := pngEnd(png[:len(png)-1]); n != -1 {
		t.Fatalf("truncated PNG end = %d, want -1", n)
	}
	withTail := append(append([]byte(nil), png...), '\n')
	if n := pngEnd(withTail); n != len(png) {
		t.Fatalf("PNG with tail end = %d, want %d", n, len(png))
	}
	if n := pngEnd([]byte("not a png")); n != -1 {
		t.Fatalf("non-PNG end = %d", n)
	}
	// The scope appends a newline after the image; the reader must consume it.
	if n := pngAnywhereEnd(withTail); n != len(withTail) {
		t.Fatalf("PNG plus newline end = %d, want %d", n, len(withTail))
	}
	withHeader := append(append([]byte("#9ABCDEFGH"), png...), '\n')
	if n := pngAnywhereEnd(withHeader); n != len(withHeader) {
		t.Fatalf("header plus PNG end = %d, want %d", n, len(withHeader))
	}
	// A bare PNG is not complete until the terminating byte arrives, but the
	// image itself is complete at IEND and can be accepted on timeout.
	if n := pngAnywhereEnd(png); n != -1 {
		t.Fatalf("unterminated PNG end = %d, want -1", n)
	}
	if n := pngAnywhereLen(png); n != len(png) {
		t.Fatalf("pngAnywhereLen = %d, want %d", n, len(png))
	}
	headerOnly := append([]byte("#9ABCDEFGH"), png...)
	if n := pngAnywhereLen(headerOnly); n != len(headerOnly) {
		t.Fatalf("pngAnywhereLen with header = %d, want %d", n, len(headerOnly))
	}
	if n := pngAnywhereLen(png[:len(png)-1]); n != -1 {
		t.Fatalf("truncated pngAnywhereLen = %d", n)
	}
	if n := pngAnywhereEnd(png[:len(png)-1]); n != -1 {
		t.Fatalf("truncated pngAnywhereEnd = %d", n)
	}
}

func TestQueryRawUntil(t *testing.T) {
	png := fakePNG()
	// Split the file so the completion predicate is exercised across chunks.
	i := NewInstrument(&seqTransport{replies: []string{string(png[:7]), string(png[7:])}})
	got, err := i.QueryRawUntil("READ?", pngEnd, 1<<20)
	if err != nil || string(got) != string(png) {
		t.Fatalf("QueryRawUntil: %d bytes, %v", len(got), err)
	}
}

// slowChunkTransport returns one chunk per Read after a delay.
type slowChunkTransport struct {
	chunks []string
	delay  time.Duration
}

func (s *slowChunkTransport) Write([]byte) error { return nil }
func (s *slowChunkTransport) Read(p []byte, _ time.Duration) (int, error) {
	if len(s.chunks) == 0 {
		return 0, ErrTimeout
	}
	time.Sleep(s.delay)
	n := copy(p, s.chunks[0])
	s.chunks = s.chunks[1:]
	return n, nil
}
func (s *slowChunkTransport) Close() error     { return nil }
func (s *slowChunkTransport) Describe() string { return "slowchunks" }

func TestQueryBinaryProgressDeadline(t *testing.T) {
	// Total time (~125 ms) exceeds Timeout (60 ms), but every gap is shorter
	// than Timeout, so the block must complete.
	data := "abcdefgh"
	tr := &slowChunkTransport{chunks: []string{"#18", "ab", "cd", "ef", "gh"}, delay: 25 * time.Millisecond}
	i := NewInstrument(tr)
	i.Timeout = 60 * time.Millisecond
	got, _, err := i.QueryBinary(":CURVe?")
	if err != nil || string(got) != data {
		t.Fatalf("progressing block: %q %v", got, err)
	}

	// A stream that stops mid-block still times out.
	tr = &slowChunkTransport{chunks: []string{"#18ab"}}
	i = NewInstrument(tr)
	i.Timeout = 20 * time.Millisecond
	if _, _, err := i.QueryBinary(":CURVe?"); err == nil || !strings.Contains(err.Error(), "cut short") {
		t.Fatalf("stalled block: %v", err)
	}
}

// deadlineChunkTransport honours the read timeout, unlike slowChunkTransport.
type deadlineChunkTransport struct {
	chunks []string
	delay  time.Duration
}

func (s *deadlineChunkTransport) Write([]byte) error { return nil }
func (s *deadlineChunkTransport) Read(p []byte, timeout time.Duration) (int, error) {
	if len(s.chunks) == 0 {
		return 0, ErrTimeout
	}
	if s.delay >= timeout {
		time.Sleep(timeout)
		return 0, ErrTimeout
	}
	time.Sleep(s.delay)
	n := copy(p, s.chunks[0])
	s.chunks = s.chunks[1:]
	return n, nil
}
func (s *deadlineChunkTransport) Close() error     { return nil }
func (s *deadlineChunkTransport) Describe() string { return "deadlinechunks" }

func TestIndefiniteBlockProgressDeadline(t *testing.T) {
	tr := &deadlineChunkTransport{chunks: []string{"#0ab", "cd", "ef", "\n"}, delay: 25 * time.Millisecond}
	i := NewInstrument(tr)
	i.Timeout = 60 * time.Millisecond
	got, prefix, err := i.QueryBinary(":CURVe?")
	if err != nil || string(got) != "abcdef" || prefix != "" {
		t.Fatalf("indefinite block: %q %q %v", got, prefix, err)
	}
}

// slowLineTransport returns its data after a delay and counts Recover calls.
type slowLineTransport struct {
	data       string
	delay      time.Duration
	recoveries int
}

func (s *slowLineTransport) Write([]byte) error { return nil }
func (s *slowLineTransport) Read(p []byte, _ time.Duration) (int, error) {
	if s.data == "" {
		return 0, ErrTimeout
	}
	time.Sleep(s.delay)
	n := copy(p, s.data)
	s.data = s.data[n:]
	return n, nil
}
func (s *slowLineTransport) Recover() error   { s.recoveries++; return nil }
func (s *slowLineTransport) Close() error     { return nil }
func (s *slowLineTransport) Describe() string { return "slowline" }

func TestDeadlineExpiryRecoversTransport(t *testing.T) {
	// The first chunk arrives after the reply deadline has passed and has no
	// newline, so the next pull finds the deadline already expired and must
	// recover the transport rather than just returning ErrTimeout.
	tr := &slowLineTransport{data: "partial", delay: 40 * time.Millisecond}
	i := NewInstrument(tr)
	i.Timeout = 20 * time.Millisecond
	if _, err := i.Query("A?"); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if tr.recoveries != 1 {
		t.Fatalf("recoveries = %d, want 1", tr.recoveries)
	}
}

func TestReadBlockTerminatorTimeoutAccepted(t *testing.T) {
	data := strings.Repeat("x", 100)
	block := "#3100" + data
	// The block reply has no trailing newline; the short read times out and
	// the block is still accepted. The next reply starts with the late newline.
	tr := &stepTransport{steps: []readStep{
		{data: block},
		{timeout: true},
		{data: "\nOK\n"},
	}}
	i := NewInstrument(tr)
	i.Timeout = 30 * time.Millisecond
	got, _, err := i.QueryBinary(":CURVe?")
	if err != nil || string(got) != data {
		t.Fatalf("block: %d bytes %v", len(got), err)
	}
	if !i.pendingTerm {
		t.Fatal("pendingTerm not set after terminator timeout")
	}
	line, err := i.Query("NEXT?")
	if err != nil || line != "OK" {
		t.Fatalf("next reply: %q %v", line, err)
	}
	if i.pendingTerm {
		t.Fatal("pendingTerm not cleared")
	}
}

// timedTransport returns chunks immediately and sleeps out the requested
// timeout when empty, so an unnecessary extra read is measurable.
type timedTransport struct {
	chunks []string
	reads  int
}

func (s *timedTransport) Write([]byte) error { return nil }
func (s *timedTransport) Read(p []byte, timeout time.Duration) (int, error) {
	s.reads++
	if len(s.chunks) == 0 {
		time.Sleep(timeout)
		return 0, ErrTimeout
	}
	n := copy(p, s.chunks[0])
	s.chunks = s.chunks[1:]
	return n, nil
}
func (s *timedTransport) Close() error     { return nil }
func (s *timedTransport) Describe() string { return "timed" }

func TestBlockTerminatorBufferedDoesNotWait(t *testing.T) {
	data := strings.Repeat("x", 100)
	block := "#3100" + data + "\r\n"
	tr := &timedTransport{chunks: []string{block}}
	i := NewInstrument(tr)
	i.Timeout = 300 * time.Millisecond
	start := time.Now()
	got, _, err := i.QueryBinary(":CURVe?")
	if err != nil || string(got) != data {
		t.Fatalf("block: %d bytes %v", len(got), err)
	}
	if tr.reads != 1 {
		t.Fatalf("reads = %d, want 1 (no extra terminator read)", tr.reads)
	}
	if i.pendingTerm {
		t.Fatal("pendingTerm set after the terminator was already buffered")
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("binary query waited %v for an already buffered terminator", d)
	}

	// The terminator arriving in the short read is consumed there and also
	// leaves no pending terminator.
	tr = &timedTransport{chunks: []string{"#3100" + data, "\n"}}
	i = NewInstrument(tr)
	i.Timeout = 300 * time.Millisecond
	start = time.Now()
	if got, _, err := i.QueryBinary(":CURVe?"); err != nil || string(got) != data {
		t.Fatalf("second block: %d bytes %v", len(got), err)
	}
	if tr.reads != 2 {
		t.Fatalf("reads = %d, want 2", tr.reads)
	}
	if i.pendingTerm {
		t.Fatal("pendingTerm set after the terminator arrived in the short read")
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("binary query waited %v with terminator arriving", d)
	}
}

func TestBlockTerminatorSplitCRLF(t *testing.T) {
	for _, c := range []struct {
		name  string
		steps []readStep
	}{
		{"CR buffered", []readStep{
			{data: "#13abc\r"},
			{data: "\nOK\n"},
		}},
		{"CR in short read", []readStep{
			{data: "#13abc"},
			{data: "\r"},
			{data: "\nOK\n"},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			i := NewInstrument(&stepTransport{steps: c.steps})
			i.Timeout = 30 * time.Millisecond
			if got, _, err := i.QueryBinary(":CURVe?"); err != nil || string(got) != "abc" {
				t.Fatalf("block: %q %v", got, err)
			}
			if !i.pendingTerm {
				t.Fatal("pendingTerm not set for a lone CR terminator")
			}
			line, err := i.Query("NEXT?")
			if err != nil || line != "OK" {
				t.Fatalf("next reply after split CRLF: %q %v", line, err)
			}
			if i.pendingTerm {
				t.Fatal("pendingTerm not cleared")
			}
		})
	}
}

func TestRawQueryStripsLateTerminator(t *testing.T) {
	tr := &stepTransport{steps: []readStep{
		{data: "#13abc"},
		{timeout: true}, // terminator times out
		{data: "\n"},
		{data: "RAW"},
		{timeout: true},
	}}
	i := NewInstrument(tr)
	i.Timeout = 30 * time.Millisecond
	if g, _, err := i.QueryBinary("Q1?"); err != nil || string(g) != "abc" {
		t.Fatalf("block: %q %v", g, err)
	}
	if !i.pendingTerm {
		t.Fatal("pendingTerm not set")
	}
	got, err := i.QueryRaw("RAW?", time.Millisecond, 1<<10)
	if err != nil || string(got) != "RAW" {
		t.Fatalf("raw reply: %q %v", got, err)
	}
	if i.pendingTerm {
		t.Fatal("pendingTerm not cleared after raw reply")
	}
}

func TestRawUntilAcceptTracksLateTerminator(t *testing.T) {
	tr := &stepTransport{steps: []readStep{
		{data: "BODY"},
		{timeout: true}, // no terminator before timeout: accepted at IEND-equivalent
		{data: "\nNEXT\n"},
	}}
	i := NewInstrument(tr)
	i.Timeout = 30 * time.Millisecond
	end := func([]byte) int { return -1 }
	accept := func(b []byte) int { return len(b) }
	got, err := i.QueryRawUntilAccept("RAW?", end, accept, 1<<10)
	if err != nil || string(got) != "BODY" {
		t.Fatalf("accepted reply: %q %v", got, err)
	}
	if !i.pendingTerm {
		t.Fatal("pendingTerm not set after accepting a reply without a terminator")
	}
	line, err := i.Query("NEXT?")
	if err != nil || line != "NEXT" {
		t.Fatalf("next reply after late terminator: %q %v", line, err)
	}
	if i.pendingTerm {
		t.Fatal("pendingTerm not cleared")
	}
}

func TestRawQueryErrorRecoversTransport(t *testing.T) {
	tr := &slowLineTransport{}
	i := NewInstrument(tr)
	i.Timeout = 20 * time.Millisecond
	if _, err := i.QueryRaw(":SCDP", 10*time.Millisecond, 1024); err == nil {
		t.Fatal("empty raw reply accepted")
	}
	if tr.recoveries != 1 {
		t.Fatalf("QueryRaw recoveries = %d, want 1", tr.recoveries)
	}

	tr = &slowLineTransport{}
	i = NewInstrument(tr)
	i.Timeout = 20 * time.Millisecond
	no := func([]byte) int { return -1 }
	if _, err := i.QueryRawUntilAccept(":HARDCOPY", func([]byte) int { return -1 }, no, 1024); err == nil {
		t.Fatal("incomplete reply accepted")
	}
	if tr.recoveries != 1 {
		t.Fatalf("QueryRawUntilAccept recoveries = %d, want 1", tr.recoveries)
	}
}

type readStep struct {
	data    string
	timeout bool
}

type stepTransport struct{ steps []readStep }

func (s *stepTransport) Write([]byte) error { return nil }
func (s *stepTransport) Read(p []byte, _ time.Duration) (int, error) {
	if len(s.steps) == 0 {
		return 0, ErrTimeout
	}
	st := s.steps[0]
	s.steps = s.steps[1:]
	if st.timeout {
		return 0, ErrTimeout
	}
	return copy(p, st.data), nil
}
func (s *stepTransport) Close() error     { return nil }
func (s *stepTransport) Describe() string { return "steps" }

func TestReadBlockStripsLateTerminatorBeforeNextBlock(t *testing.T) {
	d1, d2 := strings.Repeat("a", 10), strings.Repeat("b", 10)
	tr := &stepTransport{steps: []readStep{
		{data: "#210" + d1},
		{timeout: true},       // terminator read after the first block times out
		{data: "\n#210" + d2}, // late terminator precedes the next block
		{timeout: true},
	}}
	i := NewInstrument(tr)
	i.Timeout = 30 * time.Millisecond
	if g, _, err := i.QueryBinary("Q1?"); err != nil || string(g) != d1 {
		t.Fatalf("first block: %q %v", g, err)
	}
	if !i.pendingTerm {
		t.Fatal("pendingTerm not set after first block")
	}
	if g, _, err := i.QueryBinary("Q2?"); err != nil || string(g) != d2 {
		t.Fatalf("second block: %q %v", g, err)
	}
}

func TestDPOScreenshotWithoutTerminator(t *testing.T) {
	want := fakePNG()
	tr := &seqTransport{replies: []string{"PNG\n", "0\n", string(want)}}
	i := NewInstrument(tr)
	i.Timeout = 50 * time.Millisecond
	img, mime, err := NewScope(i, Tektronix(), 4).Screenshot()
	if err != nil {
		t.Fatalf("screenshot without terminator: %v", err)
	}
	if mime != "image/png" || string(img) != string(want) {
		t.Fatalf("image: %d bytes %q", len(img), mime)
	}

	// A reply that stops before IEND is still an error.
	tr = &seqTransport{replies: []string{"PNG\n", "0\n", string(want[:len(want)-1])}}
	i = NewInstrument(tr)
	i.Timeout = 20 * time.Millisecond
	if _, _, err := NewScope(i, Tektronix(), 4).Screenshot(); err == nil {
		t.Fatal("truncated image accepted")
	}
}

func TestWaveformLimit(t *testing.T) {
	s, f := fakeScope(t, Tektronix())
	if _, err := s.Waveform(1); err != nil {
		t.Fatal(err)
	}
	if log := strings.Join(f.Log(), "\n"); !strings.Contains(log, ":DATa:STOP 1250000") {
		t.Errorf("full transfer did not read the whole record:\n%s", log)
	}

	s, f = fakeScope(t, Tektronix())
	w, err := s.WaveformLimited(1, 100000)
	if err != nil {
		t.Fatal(err)
	}
	if log := strings.Join(f.Log(), "\n"); !strings.Contains(log, ":DATa:STOP 100000") {
		t.Errorf("limited transfer not capped:\n%s", log)
	}
	if !strings.Contains(w.Note, "first 100000 of 1250000 points") {
		t.Errorf("note = %q", w.Note)
	}
}

func TestTektronixAcquisition(t *testing.T) {
	s, _ := fakeScope(t, Tektronix())
	mode, raw, avg, err := s.Acquisition()
	if err != nil || mode != "sample" || raw != "SAM" || avg != 16 {
		t.Fatalf("initial: %q %q %d %v", mode, raw, avg, err)
	}
	if err := s.SetAcquisition("average", 0); err != nil {
		t.Fatal(err)
	}
	if mode, raw, avg, err = s.Acquisition(); err != nil || mode != "average" || raw != "AVE" || avg != 16 {
		t.Fatalf("average default: %q %q %d %v", mode, raw, avg, err)
	}
	if err := s.SetAcquisition("average", 32); err != nil {
		t.Fatal(err)
	}
	if _, _, avg, _ = s.Acquisition(); avg != 32 {
		t.Fatalf("count 32: %d", avg)
	}
	for name, f := range map[string]func() error{
		"non power of two": func() error { return s.SetAcquisition("average", 12) },
		"too large":        func() error { return s.SetAcquisition("average", 1024) },
		"count with sample": func() error {
			return s.SetAcquisition("sample", 16)
		},
		"bad mode": func() error { return s.SetAcquisition("hires", 0) },
	} {
		if err := f(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := s.SetAcquisition("sample", 0); err != nil {
		t.Fatal(err)
	}
	if mode, _, _, _ := s.Acquisition(); mode != "sample" {
		t.Fatalf("back to sample: %q", mode)
	}
}

func TestSetAcquisitionRaw(t *testing.T) {
	s, _ := fakeScope(t, Tektronix())
	if err := s.SetAcquisitionRaw("PEAK", 0); err != nil {
		t.Fatal(err)
	}
	mode, raw, avg, err := s.Acquisition()
	if err != nil || mode != "peak" || raw != "PEAK" || avg != 16 {
		t.Fatalf("raw mode: %q %q %d %v", mode, raw, avg, err)
	}
	// The count is restored too when given.
	if err := s.SetAcquisitionRaw("AVE", 8); err != nil {
		t.Fatal(err)
	}
	if _, raw, avg, _ = s.Acquisition(); raw != "AVE" || avg != 8 {
		t.Fatalf("raw restore: %q %d", raw, avg)
	}
	for _, bad := range []string{"", "PEAK RUN", "PEAK\nRUN", "\"PEAK\"", "PEAK;"} {
		if s.SetAcquisitionRaw(bad, 0) == nil {
			t.Errorf("bad keyword %q accepted", bad)
		}
	}
}

func TestTektronixAverageComposition(t *testing.T) {
	s, _ := fakeScope(t, Tektronix())
	if err := s.I.Command(":ACQuire:MODe AVErage"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Waveform(1); err != nil {
		t.Fatalf("average waveform: %v", err)
	}
	if v, err := s.I.Query(":DATA:COMPosition?"); err != nil || lastValue(v) != "SINGULAR_YT" {
		t.Fatalf("composition %q %v, want SINGULAR_YT", v, err)
	}
}

func TestDPOScreenshotHardcopy(t *testing.T) {
	p := Tektronix()
	s, _ := fakeScope(t, p)
	img, mime, err := s.Screenshot()
	if err != nil {
		t.Fatal(err)
	}
	if mime != "image/png" || len(img) < 8 || string(img[:8]) != string(pngSignature) {
		t.Fatalf("screenshot: %d bytes, %q", len(img), mime)
	}
	// The image is transferred as a HARDCopy block and the ink saver is put
	// back afterwards.
	if v, err := s.I.Query(":HARDCopy:INKSaver?"); err != nil || !strings.EqualFold(lastValue(v), "ON") {
		t.Fatalf("ink saver not restored: %q %v", v, err)
	}
	if v, err := s.I.Query(":SAVe:IMAGe:FILEFormat?"); err != nil || lastValue(v) != "PNG" {
		t.Fatalf("format not PNG: %q %v", v, err)
	}
}

func TestReadTimeoutClassification(t *testing.T) {
	etimedout := &os.PathError{Op: "read", Path: "/dev/usbtmc0", Err: syscall.ETIMEDOUT}
	if !isReadTimeout(etimedout) {
		t.Fatal("ETIMEDOUT from usbtmc must be classified as a read timeout")
	}
	if !isReadTimeout(os.ErrDeadlineExceeded) {
		t.Fatal("os.ErrDeadlineExceeded must be classified as a read timeout")
	}
	if isReadTimeout(errors.New("other")) {
		t.Fatal("unrelated error classified as a read timeout")
	}
}

func TestTektronix16BitFake(t *testing.T) {
	p := Tektronix()
	p.WaveformBits = 16
	s, f := fakeScope(t, p)
	w, err := s.Waveform(2)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Volts) != fakePoints || w.DT <= 0 {
		t.Fatalf("%d points dt %v", len(w.Volts), w.DT)
	}
	if sp := w.Stats(); math.Abs(sp.Max-1.0) > 0.05 || math.Abs(sp.Min+1.0) > 0.05 {
		t.Fatalf("16-bit amplitude %+v", sp)
	}
	if q, _, err := s.I.ErrorQueue(); err != nil || q != 0 {
		t.Fatalf("unexpected instrument errors %d %v (log %v)", q, err, f.Log())
	}
}

func TestRigolPreambleRejections(t *testing.T) {
	for name, pre := range map[string]string{
		"short":      "0,0,1200",
		"word fmt":   "1,0,10,1,1e-6,0,0,0.01,0,127",
		"zero xinc":  "0,0,10,1,0,0,0,0.01,0,127",
		"not number": "0,0,10,1,x,0,0,0.01,0,127",
	} {
		i, _ := inst("", "")
		i.t = &seqTransport{replies: []string{pre + "\n"}}
		if _, err := rigolWaveform(i, Rigol(), 1); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// seqTransport answers each Read with the next prepared reply.
type seqTransport struct{ replies []string }

func (s *seqTransport) Write([]byte) error { return nil }
func (s *seqTransport) Read(p []byte, _ time.Duration) (int, error) {
	if len(s.replies) == 0 {
		return 0, ErrTimeout
	}
	n := copy(p, s.replies[0])
	s.replies = s.replies[1:]
	return n, nil
}
func (s *seqTransport) Close() error     { return nil }
func (s *seqTransport) Describe() string { return "seq" }

func TestUSBTMCLock(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("usbtmc flock is Linux only")
	}
	path := filepath.Join(t.TempDir(), "usbtmc")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := lockUSBTMC(a); err != nil {
		t.Fatal(err)
	}
	b, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := lockUSBTMC(b); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("second lock: %v", err)
	}
	_ = b.Close()
	_ = a.Close()
	c, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := lockUSBTMC(c); err != nil {
		t.Fatalf("lock after close: %v", err)
	}
	_ = c.Close()
}

func TestFileTransportReadChunkCap(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	defer func() { _ = w.Close() }()
	payload := make([]byte, 3*usbtmcReadChunk)
	for i := range payload {
		payload[i] = byte(i)
	}
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	tr := &fileTransport{f: r}
	buf := make([]byte, 32<<10)
	n, err := tr.Read(buf, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if n != usbtmcReadChunk {
		t.Fatalf("Read returned %d bytes, want capped %d", n, usbtmcReadChunk)
	}
}

func TestUSBTMCChunkGapEnv(t *testing.T) {
	t.Setenv(usbtmcChunkGapEnv, "")
	if d, err := usbtmcChunkGapFromEnv(); err != nil || d != defaultUSBTMCChunkGap {
		t.Fatalf("default gap: got %v, %v; want %v, nil", d, err, defaultUSBTMCChunkGap)
	}
	for _, tc := range []struct {
		v    string
		want time.Duration
	}{
		{"0", 0},
		{"0.1", 100 * time.Microsecond},
		{"0.5", 500 * time.Microsecond},
		{"2", 2 * time.Millisecond},
	} {
		t.Setenv(usbtmcChunkGapEnv, tc.v)
		d, err := usbtmcChunkGapFromEnv()
		if err != nil || d != tc.want {
			t.Fatalf("%s=%q: got %v, %v; want %v, nil", usbtmcChunkGapEnv, tc.v, d, err, tc.want)
		}
	}
	for _, bad := range []string{"-1", "abc", "NaN", "Inf", "3600001"} {
		t.Setenv(usbtmcChunkGapEnv, bad)
		if _, err := usbtmcChunkGapFromEnv(); err == nil {
			t.Fatalf("%s=%q: expected an error", usbtmcChunkGapEnv, bad)
		}
	}
}

func TestUSBTMCRecoveryIoctlOnRegularFile(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("usbtmc ioctls are Linux only")
	}
	f, err := os.CreateTemp(t.TempDir(), "usbtmc")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := recoverUSBTMC(f); err == nil {
		t.Fatal("recoverUSBTMC on a regular file returned nil error")
	}
}

func TestTCPTransport(t *testing.T) {
	f := NewFake(Rigol())
	defer f.Close()
	addr, err := f.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tr, err := DialTCP(addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	i := NewInstrument(tr)
	i.Timeout = time.Second
	t.Cleanup(func() {
		if err := i.Close(); err != nil {
			t.Error(err)
		}
	})
	idn, err := i.Identify()
	if err != nil || idn.Model != "DS1054Z" {
		t.Fatalf("%+v %v", idn, err)
	}
	if _, err := DialTCP("127.0.0.1:1", 200*time.Millisecond); err == nil {
		t.Fatal("dial to a closed port succeeded")
	}
}

func TestTCPRecoverDrainsStaleData(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	defer func() { _ = server.Close() }()
	tr := &tcpTransport{c: client, desc: "pipe"}
	wrote := make(chan error, 1)
	go func() {
		_, err := server.Write([]byte("stale reply\n"))
		wrote <- err
	}()
	if err := tr.Recover(); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	select {
	case err := <-wrote:
		if err != nil {
			t.Fatalf("server write: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Recover did not drain the stale reply")
	}
	_ = client.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	buf := make([]byte, 8)
	n, err := client.Read(buf)
	if n != 0 || !isReadTimeout(err) {
		t.Fatalf("stale bytes remain after Recover: n=%d err=%v", n, err)
	}
}

// stream is a TCP-like transport to an instrument that answers in order: a reply
// that is due waits for the one before it.
type stream struct {
	mu     sync.Mutex
	chunks []struct {
		at time.Time
		b  []byte
	}
	reply map[string][]string // by command: "delay|bytes"
	cmds  []string
}

func (s *stream) set(cmd, reply string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reply[cmd] = []string{reply}
}
func (s *stream) sent() []string { s.mu.Lock(); defer s.mu.Unlock(); return slices.Clone(s.cmds) }

func (s *stream) Write(p []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cmds = append(s.cmds, strings.TrimSpace(string(p)))
	for _, r := range s.reply[strings.TrimSpace(string(p))] {
		d, b, _ := strings.Cut(r, "|")
		delay, _ := time.ParseDuration(d)
		s.chunks = append(s.chunks, struct {
			at time.Time
			b  []byte
		}{time.Now().Add(delay), []byte(b)})
	}
	return nil
}

func (s *stream) Read(p []byte, timeout time.Duration) (int, error) {
	for end := time.Now().Add(timeout); ; time.Sleep(time.Millisecond) {
		s.mu.Lock()
		if len(s.chunks) > 0 && time.Now().After(s.chunks[0].at) {
			n := copy(p, s.chunks[0].b)
			s.chunks = s.chunks[1:]
			s.mu.Unlock()
			return n, nil
		}
		s.mu.Unlock()
		if time.Now().After(end) {
			return 0, ErrTimeout
		}
	}
}
func (s *stream) Close() error     { return nil }
func (s *stream) Describe() string { return "stream" }
func (s *stream) Drain()           { DrainStream(s.Read) }
func (s *stream) Recover() error   { s.Drain(); return nil }

const streamIDN = "ACME,X1,0,1"

func identified(t *testing.T, reply map[string][]string) (*Instrument, *stream) {
	t.Helper()
	reply["*IDN?"] = []string{"0s|" + streamIDN + "\n"}
	tr := &stream{reply: reply}
	i := NewInstrument(tr)
	i.Timeout = 60 * time.Millisecond
	if _, err := i.Identify(); err != nil {
		t.Fatal(err)
	}
	return i, tr
}

// replyKinds are the ways to wait for a reply.
var replyKinds = map[string]func(i *Instrument, cmd string) error{
	"Query":       func(i *Instrument, cmd string) error { _, err := i.Query(cmd); return err },
	"QueryBinary": func(i *Instrument, cmd string) error { _, _, err := i.QueryBinary(cmd); return err },
	"QueryRaw": func(i *Instrument, cmd string) error {
		_, err := i.QueryRaw(cmd, 10*time.Millisecond, 1000)
		return err
	},
	"QueryRawUntil": func(i *Instrument, cmd string) error {
		_, err := i.QueryRawUntil(cmd, func(b []byte) int { return bytes.IndexByte(b, '\n') }, 1000)
		return err
	},
}

// What is left of a reply that was given up must not answer the next query,
// whenever it comes: before that query, or after it was asked for.
func TestLateReplyIsNotTheNextOne(t *testing.T) {
	for kind, ask := range replyKinds {
		for _, delay := range []string{"80ms", "100ms", "160ms"} {
			for _, pause := range []time.Duration{0, 200 * time.Millisecond} {
				i, _ := identified(t, map[string][]string{"FIRST?": {delay + "|OLD\n"}, "NEXT?": {"0s|NEW\n"}})
				if err := ask(i, "FIRST?"); !errors.Is(err, ErrTimeout) {
					t.Fatalf("%s: %v", kind, err)
				}
				time.Sleep(pause)
				got, err := i.Query("NEXT?")
				for end := time.Now().Add(5 * time.Second); errors.Is(err, ErrOutOfSync) && time.Now().Before(end); {
					got, err = i.Query("NEXT?")
				}
				if err != nil || got != "NEW" {
					t.Errorf("%s, reply after %s, next query after %s: %q %v", kind, delay, pause, got, err)
				}
			}
		}
	}
	for name, first := range map[string][]string{
		"malformed block":       {"0s|#XOLD\n", "20ms|OLD2\n"},
		"block above the limit": {"0s|#9999999999OLD\n", "20ms|OLD2\n"},
	} {
		i, _ := identified(t, map[string][]string{"FIRST?": first, "NEXT?": {"0s|NEW\n"}})
		if _, _, err := i.QueryBinary("FIRST?"); err == nil {
			t.Fatalf("%s: accepted", name)
		}
		if got, err := i.Query("NEXT?"); err != nil || got != "NEW" {
			t.Errorf("%s: the next reply is %q %v", name, got, err)
		}
	}
}

// A reply that never comes blocks nothing, one that is still missing holds
// queries back but no settings, and a late identification is not the one that
// was asked for to get in step again.
func TestGettingInStepAgain(t *testing.T) {
	i, _ := identified(t, map[string][]string{"NEXT?": {"0s|NEW\n"}})
	if _, err := i.QueryRaw("LOST?", 10*time.Millisecond, 100); err == nil {
		t.Fatal("no reply, no error")
	}
	if got, err := i.Query("NEXT?"); err != nil || got != "NEW" {
		t.Errorf("after a reply that never comes: %q %v", got, err)
	}

	i, tr := identified(t, map[string][]string{"SLOW?": {"400ms|OLD\n"}, "NEXT?": {"0s|NEW\n"}})
	if _, err := i.QueryRaw("SLOW?", 10*time.Millisecond, 100); err == nil {
		t.Fatal("no reply, no error")
	}
	if _, err := i.Query("NEXT?"); !errors.Is(err, ErrOutOfSync) {
		t.Errorf("while the old reply is missing: %v", err)
	}
	if err := i.Command(":OUTP OFF"); err != nil || !slices.Contains(tr.sent(), ":OUTP OFF") {
		t.Errorf("a setting was held back: %v", err)
	}
	if slices.Contains(tr.sent(), "NEXT?") {
		t.Error("the refused query was sent")
	}
	time.Sleep(400 * time.Millisecond)
	if got, err := i.Query("NEXT?"); err != nil || got != "NEW" {
		t.Errorf("after the old reply has come: %q %v", got, err)
	}

	i, tr = identified(t, map[string][]string{"NEXT?": {"0s|NEW\n"}})
	tr.set("*IDN?", "90ms|"+streamIDN+"\n")
	if _, err := i.Query("*IDN?"); err == nil {
		t.Fatal("no reply, no error")
	}
	tr.set("*IDN?", "0s|"+streamIDN+"\n")
	if got, err := i.Query("NEXT?"); err != nil || got != "NEW" {
		t.Errorf("after a late identification: %q %v", got, err)
	}
}

// A raw reply has no length. When the overall limit ends it, what has arrived
// is not all, and must not look as if it were.
func TestCutOffRawReplyIsAnError(t *testing.T) {
	old := maxTransfer
	maxTransfer = 100 * time.Millisecond
	defer func() { maxTransfer = old }()
	var trickle []string
	for n := range 60 {
		trickle = append(trickle, fmt.Sprintf("%dms|A", 10*n))
	}
	i, _ := identified(t, map[string][]string{"SHOT?": trickle})
	out, err := i.QueryRaw("SHOT?", 50*time.Millisecond, 1000)
	if !errors.Is(err, ErrCutOff) || out != nil || !strings.Contains(err.Error(), "incomplete") {
		t.Errorf("cut off: %q %v", out, err)
	}
	maxTransfer = old
	i, _ = identified(t, map[string][]string{"ALL?": {"0s|AB", "20ms|CD"}})
	if out, err := i.QueryRaw("ALL?", 200*time.Millisecond, 1000); err != nil || string(out) != "ABCD" {
		t.Errorf("complete: %q %v", out, err)
	}
}

func TestDrainHasALimit(t *testing.T) {
	t0 := time.Now()
	DrainStream(func(p []byte, _ time.Duration) (int, error) { time.Sleep(time.Millisecond); return len(p), nil })
	if d := time.Since(t0); d > 5*time.Second {
		t.Errorf("drained for %s", d)
	}
}

func TestErrorQueueKeepsWhatItCouldRead(t *testing.T) {
	i := NewInstrument(&stream{reply: map[string][]string{":SYSTem:ERRor?": {"0s|-113,\"Undefined header\",CH1\n"}}})
	if code, msg, err := i.ErrorQueue(); err != nil || code != -113 || msg != "Undefined header" {
		t.Errorf("%d %q %v", code, msg, err)
	}
	// Nothing to report, but not readable to the end: not a clean queue.
	i = NewInstrument(&stream{reply: map[string][]string{":SYSTem:ERRor?": {"0s|0,\"No error\",CH1\n"}}})
	if code, _, err := i.ErrorQueue(); err == nil {
		t.Errorf("code %d", code)
	}
}
