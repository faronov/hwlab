package scpi

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// AcquisitionSpec maps sample/average acquisition onto a profile's commands.
type AcquisitionSpec struct {
	ModeCmd, ModeQuery string
	// Modes maps "sample" and "average" to the vendor keyword to send; the
	// query reply is matched against the same keyword.
	Modes                    map[string]string
	AverageCmd, AverageQuery string
	MinAverage, MaxAverage   int
}

// Profile maps the semantic oscilloscope operations onto one vendor's command
// set. Every profile is data plus two acquisition functions; none of them has
// been validated against a real instrument unless Validated says so.
type Profile struct {
	ID   string
	Name string
	// Validated is true only after the profile ran against real hardware.
	Validated bool
	// Notes lists known gaps and assumptions, surfaced to the user.
	Notes []string

	Match func(IDN) bool

	// Source names a channel as a source argument (CHAN1, C1); Chan names its
	// command subsystem (:CHANnel1).
	Source func(ch int) string
	Chan   func(ch int) string

	ChanScale, ChanOffset, ChanCoupling, ChanEnable, ChanProbe string
	// EnableCmd and EnableQuery are optional channel-enable accessors for
	// instruments whose enable command is not :CH<n>:<node> (for example a
	// top-level SELect:CH<n>). When set they take precedence over ChanEnable.
	EnableCmd   func(ch int, on bool) string
	EnableQuery func(ch int) string
	// ProbeGain is true when the probe command takes a gain (output divided by
	// input, 0.1 for a 10x probe) instead of a ratio.
	ProbeGain bool
	// WaveformBits selects an instrument-specific waveform transfer width. Zero
	// means the profile default (8 for Tektronix). Only profiles that decode the
	// width themselves use it.
	WaveformBits int
	// WaveformWidths lists the waveform_bits settings this profile decodes;
	// empty means the profile has no width option and rejects it.
	WaveformWidths []int
	// WaveformLimit, when > 0, caps the points a waveform transfer reads.
	// The summarized invoke path sets it so a SAFE call cannot pull a full
	// deep record over USBTMC; the trace keeps its time base and start.
	WaveformLimit int
	// ErrorQuery is the error or event queue query; empty means
	// :SYSTem:ERRor?.
	ErrorQuery string
	// ErrorPre is an optional query run before ErrorQuery to release pending
	// events into the queue; Tektronix needs *ESR? here.
	ErrorPre string
	// ErrorOK reports whether a queue entry means "nothing to report"; nil
	// means code == 0. Tektronix's :ALLEv? uses event codes 0 and 1 for an
	// empty queue; its errors are positive event codes (100 and up).
	ErrorOK func(code int, msg string) bool
	// Acquire selects sample or average acquisition, where supported.
	Acquire *AcquisitionSpec
	// AcquireDone, when set, is a query whose reply reports that the
	// acquisition has finished (AcquireDoneOK interprets it). It is needed
	// where a triggered trigger state does not mean the record is complete,
	// as with Tektronix single sequences.
	AcquireDone   string
	AcquireDoneOK func(reply string) bool
	// DelayMode, when set, is the command that turns the delayed timebase on;
	// SetTimebase sends it with " 1" before a timebase offset.
	DelayMode                                   string
	TimebaseScale, TimebaseOffset               string
	TrigSource, TrigSlope, TrigLevel, TrigSweep string
	Slopes, Sweeps                              map[string]string
	Run, Stop, Single, Force                    string
	TrigStatus                                  string
	TrigStates                                  map[string]string // vendor reply (upper-case) -> triggered|waiting|running|auto|stopped

	// Measures maps the normalised item name to the vendor item.
	Measures     map[string]string
	MeasureQuery func(item, source string) string

	Waveform   func(*Instrument, *Profile, int) (*Waveform, error)
	Screenshot func(*Instrument) (data []byte, mime string, err error)
}

// Profiles lists the built-in profiles in matching order; Generic matches
// everything and comes last.
func Profiles() []*Profile { return []*Profile{Rigol(), Siglent(), Tektronix(), Generic()} }

// ProfileByID returns a built-in profile by id.
func ProfileByID(id string) (*Profile, bool) {
	for _, p := range Profiles() {
		if p.ID == strings.ToLower(id) {
			return p, true
		}
	}
	return nil, false
}

// Detect picks the profile for an *IDN? reply.
func Detect(idn IDN) *Profile {
	for _, p := range Profiles() {
		if p.Match(idn) {
			return p
		}
	}
	return Generic()
}

// Scopeless reports whether the profile has no oscilloscope semantics.
func (p *Profile) Scopeless() bool { return p.Source == nil }

// Generic is the profile for any IEEE 488.2 instrument: raw SCPI only.
func Generic() *Profile {
	return &Profile{
		ID: "generic", Name: "generic IEEE 488.2 / SCPI instrument",
		Notes: []string{"no oscilloscope semantics: use raw identify/command/query"},
		Match: func(IDN) bool { return true },
	}
}

func num(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

func finite(name string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return fmt.Errorf("%s must be a finite number", name)
	}
	return nil
}

func parseFloat(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f, nil
	}
	// Some instruments echo the query header, for example ":CH1:OFFSET 1.0E-3".
	if i := strings.LastIndexAny(s, " \t"); i >= 0 {
		if f, err := strconv.ParseFloat(strings.TrimSpace(s[i+1:]), 64); err == nil {
			return f, nil
		}
	}
	return 0, fmt.Errorf("not a number: %q", s)
}

// Rigol is the DS1000Z-style profile (DS1054Z, DS1104Z and relatives). The
// command names come from memory of the public programming guide and have not
// been checked against an instrument.
func Rigol() *Profile {
	return &Profile{
		ID: "rigol", Name: "Rigol DS1000Z family",
		Notes: []string{
			"UNVALIDATED: command names are from the public programming guide, not checked on a real instrument",
			"waveform transfer uses the screen-memory (NORMal) mode only, at most 1200 points; deep-memory RAW readout is not implemented",
			"time axis comes from the instrument's :WAVeform:PREamble? (x origin/reference/increment)",
		},
		Match:  func(i IDN) bool { return strings.Contains(strings.ToUpper(i.Manufacturer), "RIGOL") },
		Source: func(ch int) string { return fmt.Sprintf("CHAN%d", ch) },
		Chan:   func(ch int) string { return fmt.Sprintf(":CHANnel%d", ch) },

		ChanScale: ":SCALe", ChanOffset: ":OFFSet", ChanCoupling: ":COUPling", ChanEnable: ":DISPlay", ChanProbe: ":PROBe",
		TimebaseScale: ":TIMebase:MAIN:SCALe", TimebaseOffset: ":TIMebase:MAIN:OFFSet",
		TrigSource: ":TRIGger:EDGE:SOURce", TrigSlope: ":TRIGger:EDGE:SLOPe", TrigLevel: ":TRIGger:EDGE:LEVel", TrigSweep: ":TRIGger:SWEep",
		Slopes: map[string]string{"rising": "POSitive", "falling": "NEGative", "either": "RFALl"},
		Sweeps: map[string]string{"auto": "AUTO", "normal": "NORMal", "single": "SINGle"},
		Run:    ":RUN", Stop: ":STOP", Single: ":SINGle", Force: ":TFORce",
		TrigStatus: ":TRIGger:STATus?",
		TrigStates: map[string]string{"TD": "triggered", "WAIT": "waiting", "RUN": "running", "AUTO": "auto", "STOP": "stopped"},

		Measures: map[string]string{
			"vpp": "VPP", "vmax": "VMAX", "vmin": "VMIN", "vavg": "VAVG", "vrms": "VRMS",
			"frequency": "FREQuency", "period": "PERiod", "rise_time": "RTIMe", "fall_time": "FTIMe",
			"pulse_width": "PWIDth", "neg_pulse_width": "NWIDth", "duty": "PDUTy",
		},
		MeasureQuery: func(item, src string) string { return ":MEASure:ITEM? " + item + "," + src },

		Waveform: rigolWaveform,
		Screenshot: func(i *Instrument) ([]byte, string, error) {
			b, _, err := i.QueryBinary(":DISPlay:DATA? ON,OFF,PNG")
			return b, sniffImage(b), err
		},
	}
}

func rigolWaveform(i *Instrument, p *Profile, ch int) (*Waveform, error) {
	src := p.Source(ch)
	for _, c := range []string{":WAVeform:SOURce " + src, ":WAVeform:MODE NORMal", ":WAVeform:FORMat BYTE"} {
		if err := i.Command(c); err != nil {
			return nil, err
		}
	}
	pre, err := i.Query(":WAVeform:PREamble?")
	if err != nil {
		return nil, err
	}
	f := strings.Split(pre, ",")
	if len(f) < 10 {
		return nil, fmt.Errorf("preamble has %d fields, want 10: %q", len(f), pre)
	}
	v := make([]float64, 10)
	for k := range v {
		if v[k], err = parseFloat(f[k]); err != nil {
			return nil, fmt.Errorf("preamble field %d: %w", k, err)
		}
	}
	if v[0] != 0 {
		return nil, fmt.Errorf("instrument reports waveform format %v after BYTE was requested", v[0])
	}
	xinc, xorg, xref, yinc, yorg, yref := v[4], v[5], v[6], v[7], v[8], v[9]
	if !(xinc > 0) || math.IsInf(xinc, 0) || yinc == 0 {
		return nil, fmt.Errorf("preamble is not usable (x increment %v, y increment %v): %q", xinc, yinc, pre)
	}
	data, _, err := i.QueryBinary(":WAVeform:DATA?")
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%s returned no samples (channel off or no acquisition yet)", src)
	}
	w := &Waveform{Channel: ch, Source: src, T0: xorg - xref*xinc, DT: xinc, Volts: make([]float32, len(data))}
	for k, b := range data {
		w.Volts[k] = float32((float64(b) - yorg - yref) * yinc)
	}
	return w, nil
}

// Siglent is the SDS1000X-E-style profile. UNVALIDATED, and the least certain
// of the two: channel naming differs between firmware generations.
func Siglent() *Profile {
	return &Profile{
		ID: "siglent", Name: "Siglent SDS1000X-E family",
		Notes: []string{
			"UNVALIDATED: command names are from memory of the public programming guide and public search results disagreed on channel naming (C1 vs CHAN1); not checked on a real instrument",
			"waveform samples are scaled with vdiv/25 and offset; the time axis is centred on the screen (trigger delay is not applied)",
			"screenshot uses SCDP and assumes a headerless BMP reply",
		},
		Match:  func(i IDN) bool { return strings.Contains(strings.ToUpper(i.Manufacturer), "SIGLENT") },
		Source: func(ch int) string { return fmt.Sprintf("C%d", ch) },
		Chan:   func(ch int) string { return fmt.Sprintf(":CHANnel%d", ch) },

		ChanScale: ":SCALe", ChanOffset: ":OFFSet", ChanCoupling: ":COUPling", ChanEnable: ":SWITch", ChanProbe: ":PROBe",
		TimebaseScale: ":TIMebase:SCALe", TimebaseOffset: ":TIMebase:DELay",
		TrigSource: ":TRIGger:EDGE:SOURce", TrigSlope: ":TRIGger:EDGE:SLOPe", TrigLevel: ":TRIGger:EDGE:LEVel", TrigSweep: ":TRIGger:MODE",
		Slopes: map[string]string{"rising": "RISing", "falling": "FALLing", "either": "ALTernate"},
		Sweeps: map[string]string{"auto": "AUTO", "normal": "NORMal", "single": "SINGle"},
		Run:    ":TRIGger:RUN", Stop: ":TRIGger:STOP", Single: ":TRIGger:MODE SINGle", Force: ":TRIGger:FORCe",
		TrigStatus: ":TRIGger:STATus?",
		TrigStates: map[string]string{"TRIG'D": "triggered", "READY": "waiting", "ARM": "waiting", "RUN": "running", "AUTO": "auto", "STOP": "stopped", "ROLL": "running"},

		Measures: map[string]string{
			"vpp": "PKPK", "vmax": "MAX", "vmin": "MIN", "vavg": "MEAN", "vrms": "RMS",
			"frequency": "FREQ", "period": "PER", "rise_time": "RISE", "fall_time": "FALL",
			"pulse_width": "PWID", "neg_pulse_width": "NWID", "duty": "DUTY",
		},
		MeasureQuery: func(item, src string) string { return ":MEASure:SIMPle:VALue? " + item + "," + src },

		Waveform: siglentWaveform,
		Screenshot: func(i *Instrument) ([]byte, string, error) {
			b, err := i.QueryRaw("SCDP", 1500*time.Millisecond, 16<<20)
			return b, sniffImage(b), err
		},
	}
}

func siglentWaveform(i *Instrument, p *Profile, ch int) (*Waveform, error) {
	src := p.Source(ch)
	for _, c := range []string{":WAVeform:SOURce " + src, ":WAVeform:WIDTh BYTE"} {
		if err := i.Command(c); err != nil {
			return nil, err
		}
	}
	ask := func(q string) (float64, error) {
		s, err := i.Query(q)
		if err != nil {
			return 0, err
		}
		return parseFloat(s)
	}
	vdiv, err := ask(p.Chan(ch) + p.ChanScale + "?")
	if err != nil {
		return nil, err
	}
	ofst, err := ask(p.Chan(ch) + p.ChanOffset + "?")
	if err != nil {
		return nil, err
	}
	sara, err := ask(":ACQuire:SRATe?")
	if err != nil {
		return nil, err
	}
	if !(sara > 0) || math.IsInf(sara, 0) {
		return nil, fmt.Errorf("sample rate %v is not usable", sara)
	}
	data, _, err := i.QueryBinary(":WAVeform:DATA?")
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%s returned no samples", src)
	}
	dt := 1 / sara
	w := &Waveform{Channel: ch, Source: src, T0: -dt * float64(len(data)) / 2, DT: dt, Volts: make([]float32, len(data)),
		Note: "time axis centred on the screen; trigger delay not applied"}
	for k, b := range data {
		w.Volts[k] = float32(float64(int8(b))*(vdiv/25) - ofst)
	}
	return w, nil
}

// Tektronix is the DPO2000B-series profile, named for the DPO2024B. The
// command set was checked against a real DPO2024B (firmware v1.56) in phase 0;
// see docs/notes/scpi-tektronix-dso20xx.md.
func Tektronix() *Profile {
	return &Profile{
		ID: "tektronix", Name: "Tektronix DPO2000B series (DPO2024B)",
		Validated: true,
		Notes: []string{
			"validated on one DPO2024B v1.56 (2026-12-13): single- and multi-channel capture (CH1-CH3 at 1.25 Mpoints, CH1-CH4 at 1 Mpoint), trigger none and single, CSV, plot, screenshot and immediate measurements; see docs/notes/scpi-dpo2024b-results.md",
			"CH1-CH4 at 1.25 Mpoints is not validated: with four channels the scope coerces 1,250,000 to 1,000,000, and an earlier accepted full-record attempt stored only CH1",
			"other DPO2000B models/options and deep-memory/RAW remain unverified; waveform_bits=16 works in sample mode but the low byte is zero, while 16-bit averaging through SINGULAR_YT carries real sub-LSB resolution (use waveform_bits=16 in AVErage mode; 8-bit average transfers pad the last 20%)",
			"acquisition modes are SAMple and AVErage only; HIRes is rejected, and peak detect is the COMPOSITE_ENV composition in sample mode, which this profile does not decode (min/max pairs); the capture acquire_mode/average_count settings set ACQuire:MoDe and ACQuire:NUMAVg (16 when omitted) and restore both afterwards",
			"waveform transfer sets DATa:RESOlution FULL and reads the 100k/1M/1.25M point record",
			"the probe setting is CH<x>:PRObe:GAIN (gain, 0.1 for a 10x probe); the scope layer reports and accepts the ratio",
			"the timebase offset is HORizontal:DELay:TIMe (seconds); a timebase offset write turns HORizontal:DELay:MODe on first, since the offset is ignored otherwise",
			"screenshots use HARDCopy STARt (SAVe:IMAGe:FILEFormat PNG, HARDCopy:INKSaver OFF) and need no USB drive",
		},
		Match: func(i IDN) bool {
			// "DPO 2024B" and "DPO2024B" both occur in *IDN? replies.
			model := strings.ToUpper(strings.ReplaceAll(i.Model, " ", ""))
			return strings.Contains(strings.ToUpper(i.Manufacturer), "TEKTRONIX") &&
				strings.HasPrefix(model, "DPO20") && strings.Contains(model, "B")
		},
		Source: func(ch int) string { return fmt.Sprintf("CH%d", ch) },
		Chan:   func(ch int) string { return fmt.Sprintf(":CH%d", ch) },

		ChanScale: ":SCAle", ChanOffset: ":OFFSet", ChanCoupling: ":COUPling", ChanProbe: ":PRObe:GAIN",
		ProbeGain: true,
		// This scope does not answer :SYSTem:ERRor?. Pending events are only
		// released by reading *ESR?; :ALLEv? then returns code,"message" pairs
		// with event code 0 or 1 for an empty queue and positive error codes.
		ErrorPre:   "*ESR?",
		ErrorQuery: ":ALLEv?",
		ErrorOK:    func(code int, _ string) bool { return code <= 1 },

		// Sample and average are the only acquisition modes on this series;
		// the count is 2..512 in powers of two.
		Acquire: &AcquisitionSpec{
			ModeCmd: ":ACQuire:MODe", ModeQuery: ":ACQuire:MODe?",
			Modes:      map[string]string{"sample": "SAM", "average": "AVE"},
			AverageCmd: ":ACQuire:NUMAVg", AverageQuery: ":ACQuire:NUMAVg?",
			MinAverage: 2, MaxAverage: 512,
		},

		// TRIGger:STATE? returns TRIGgered while post-trigger data is still
		// being acquired; only ACQuire:STATE? = 0 means the sequence (or the
		// whole average group) has finished.
		AcquireDone:   ":ACQuire:STATE?",
		AcquireDoneOK: func(reply string) bool { return strings.TrimSpace(lastValue(reply)) == "0" },
		EnableCmd: func(ch int, on bool) string {
			v := "OFF"
			if on {
				v = "ON"
			}
			return fmt.Sprintf(":SELect:CH%d %s", ch, v)
		},
		EnableQuery: func(ch int) string { return fmt.Sprintf(":SELect:CH%d?", ch) },

		TimebaseScale: ":HORizontal:SCAle", TimebaseOffset: ":HORizontal:DELay:TIMe",
		DelayMode:  ":HORizontal:DELay:MODe",
		TrigSource: ":TRIGger:A:EDGE:SOUrce", TrigSlope: ":TRIGger:A:EDGE:SLOpe",
		TrigLevel: ":TRIGger:A:LEVel", TrigSweep: ":TRIGger:A:MODe",
		Slopes:     map[string]string{"rising": "RISe", "falling": "FALL"},
		Sweeps:     map[string]string{"auto": "AUTO", "normal": "NORMal"},
		Run:        ":ACQuire:STOPAfter RUNSTop;:ACQuire:STATE RUN",
		Stop:       ":ACQuire:STATE STOP",
		Single:     ":ACQuire:STOPAfter SEQuence;:ACQuire:STATE ON",
		Force:      ":TRIGger FORCe",
		TrigStatus: ":TRIGger:STATE?",
		TrigStates: map[string]string{
			"ARM": "waiting", "ARMED": "waiting", "READY": "waiting",
			"TRIG": "triggered", "TRIGGER": "triggered",
			"AUTO": "auto", "SAV": "stopped", "SAVE": "stopped", "SCAN": "running",
		},

		Measures: map[string]string{
			"vpp": "PK2Pk", "vmax": "MAXimum", "vmin": "MINImum", "vavg": "MEAN", "vrms": "CRMs",
			"frequency": "FREQuency", "period": "PERIod", "rise_time": "RISe", "fall_time": "FALL",
			"pulse_width": "PWIdth", "neg_pulse_width": "NWIdth", "duty": "PDUty",
		},
		// The immediate measurement needs a source and a type before its value.
		MeasureQuery: func(item, src string) string {
			return ":MEASUrement:IMMed:SOUrce1 " + src +
				";:MEASUrement:IMMed:TYPe " + item +
				";:MEASUrement:IMMed:VALue?"
		},

		Waveform:       dpoWaveform,
		Screenshot:     dpoScreenshot,
		WaveformWidths: []int{8, 16},
	}
}

// splitSCPIList splits a semicolon-separated SCPI reply, ignoring semicolons
// inside double-quoted strings.
func splitSCPIList(s string) []string {
	var out []string
	var b strings.Builder
	quoted := false
	for _, r := range s {
		switch {
		case r == '"':
			quoted = !quoted
			b.WriteRune(r)
		case r == ';' && !quoted:
			if part := strings.TrimSpace(b.String()); part != "" {
				out = append(out, part)
			}
			b.Reset()
		default:
			b.WriteRune(r)
		}
	}
	if part := strings.TrimSpace(b.String()); part != "" {
		out = append(out, part)
	}
	return out
}

func unquoteSCPI(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

// parseDPOPreamble parses WFMOutpre? in either the default positional form
// (HEADer OFF) or the documented KEY value form (HEADer ON).
func parseDPOPreamble(s string) map[string]string {
	out := map[string]string{}
	parts := splitSCPIList(s)
	upper := strings.ToUpper(s)
	keyed := strings.Contains(upper, "WFMOUTPRE:") || strings.Contains(upper, "BYT_NR ")
	if keyed {
		for _, part := range parts {
			k, v, ok := strings.Cut(part, " ")
			if !ok {
				continue
			}
			key := strings.ToUpper(strings.TrimSpace(k))
			if i := strings.LastIndexByte(key, ':'); i >= 0 {
				key = key[i+1:]
			}
			out[key] = unquoteSCPI(v)
		}
		return out
	}
	names := []string{
		"BYT_NR", "BIT_NR", "ENCDG", "BN_FMT", "BYT_OR", "WFID", "NR_PT", "PT_FMT",
		"XUNIT", "XINCR", "XZERO", "PT_OFF", "YUNIT", "YMULT", "YOFF", "YZERO",
		"COMPOSITION", "RECORDLENGTH", "FILTERFREQ",
	}
	for i, part := range parts {
		if i >= len(names) {
			break
		}
		out[names[i]] = unquoteSCPI(part)
	}
	return out
}

func dpoNumber(f map[string]string, key string) (float64, error) {
	v, ok := f[key]
	if !ok {
		return 0, fmt.Errorf("preamble has no %s", key)
	}
	n, err := parseFloat(v)
	if err != nil {
		return 0, fmt.Errorf("preamble %s: %w", key, err)
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, fmt.Errorf("preamble %s is not finite", key)
	}
	return n, nil
}

// dpoComposition picks the waveform composition to query for the current
// source: sample (COMPOSITE_YT) when available, otherwise the averaged
// SINGULAR_YT data. In average mode it waits briefly for an averaged
// acquisition, because the availability list describes the last acquisition
// and still shows the old sample composition right after a mode change.
func dpoComposition(i *Instrument) (string, error) {
	raw, err := i.Query(":ACQuire:MODe?")
	if err != nil {
		return "", err
	}
	average := strings.HasPrefix(strings.ToUpper(lastValue(raw)), "AVE")
	deadline := time.Now().Add(2 * time.Second)
	for {
		raw, err := i.Query(":DATa:COMPosition:AVAILable?")
		if err != nil {
			return "", err
		}
		up := strings.ToUpper(raw)
		if average {
			if strings.Contains(up, "SINGULAR_YT") {
				return "SINGULAR_YT", nil
			}
			if time.Now().After(deadline) {
				return "", fmt.Errorf("average mode: no SINGULAR_YT waveform yet (%q)", strings.TrimSpace(raw))
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		switch {
		case strings.Contains(up, "COMPOSITE_YT"):
			return "COMPOSITE_YT", nil
		case strings.Contains(up, "SINGULAR_YT"):
			return "SINGULAR_YT", nil
		}
		return "", fmt.Errorf("no usable waveform composition in %q", strings.TrimSpace(raw))
	}
}

func dpoWaveform(i *Instrument, p *Profile, ch int) (*Waveform, error) {
	src := p.Source(ch)
	bits := p.WaveformBits
	if bits == 0 {
		bits = 8
	}
	if bits != 8 && bits != 16 {
		return nil, fmt.Errorf("unsupported waveform width %d bits (want 8 or 16)", bits)
	}
	width := bits / 8
	if p.EnableQuery != nil {
		raw, err := i.Query(p.EnableQuery(ch))
		if err != nil {
			return nil, err
		}
		on := false
		if n, err := parseFloat(raw); err == nil {
			on = n != 0
		} else {
			on = strings.EqualFold(lastValue(raw), "ON")
		}
		if !on {
			return nil, fmt.Errorf("%s is off: enable it (configure_channel) before transferring", src)
		}
	}
	if err := i.Command(":DATa:SOUrce " + src); err != nil {
		return nil, err
	}
	// Average acquisitions are SINGULAR_YT; setting a composition the scope
	// does not have makes WFMOutpre? fail ("Branch query failed") and CURVe?
	// return nothing. Ask which composition is available for this source.
	comp, err := dpoComposition(i)
	if err != nil {
		return nil, err
	}
	for _, c := range []string{
		":DATa:RESOlution FULL",
		":DATa:COMPosition " + comp,
		":DATa:ENCdg RPBinary",
		":DATa:WIDth " + strconv.Itoa(width),
		":DATa:STARt 1",
	} {
		if err := i.Command(c); err != nil {
			return nil, err
		}
	}
	recRaw, err := i.Query(":HORizontal:RECOrdlength?")
	if err != nil {
		return nil, err
	}
	rec, err := strconv.Atoi(lastValue(recRaw))
	if err != nil || rec <= 0 {
		return nil, fmt.Errorf("record length %q is not a positive integer", strings.TrimSpace(recRaw))
	}
	stop := rec
	if p.WaveformLimit > 0 && p.WaveformLimit < stop {
		stop = p.WaveformLimit
	}
	if err := i.Command(fmt.Sprintf(":DATa:STOP %d", stop)); err != nil {
		return nil, err
	}
	pre, err := i.Query(":WFMOutpre?")
	if err != nil {
		return nil, err
	}
	f := parseDPOPreamble(pre)
	if bytn := strings.TrimSpace(f["BYT_NR"]); bytn != strconv.Itoa(width) {
		return nil, fmt.Errorf("instrument reports %q bytes per point, want %d: %q", bytn, width, pre)
	}
	if bitn := strings.TrimSpace(f["BIT_NR"]); bitn != strconv.Itoa(bits) {
		return nil, fmt.Errorf("instrument reports %q bits per point, want %d: %q", bitn, bits, pre)
	}
	order := strings.ToUpper(strings.TrimSpace(f["BYT_OR"]))
	if order != "MSB" && order != "LSB" {
		return nil, fmt.Errorf("instrument reports byte order %q, want MSB or LSB: %q", f["BYT_OR"], pre)
	}
	if enc := strings.ToUpper(f["ENCDG"]); enc != "BIN" && enc != "BINARY" {
		return nil, fmt.Errorf("instrument reports data encoding %q after RPBinary was requested: %q", enc, pre)
	}
	if bf := strings.ToUpper(f["BN_FMT"]); bf != "RP" {
		return nil, fmt.Errorf("instrument reports binary format %q after RPBinary was requested: %q", bf, pre)
	}
	if pt := strings.ToUpper(f["PT_FMT"]); pt != "Y" {
		return nil, fmt.Errorf("instrument reports point format %q, want Y: set the acquisition mode to sample: %q", pt, pre)
	}
	n, err := strconv.Atoi(strings.TrimSpace(f["NR_PT"]))
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("preamble NR_PT %q is not a positive integer: %q", f["NR_PT"], pre)
	}
	xinc, err := dpoNumber(f, "XINCR")
	if err != nil {
		return nil, err
	}
	xzero, err := dpoNumber(f, "XZERO")
	if err != nil {
		return nil, err
	}
	ymul, err := dpoNumber(f, "YMULT")
	if err != nil {
		return nil, err
	}
	yzero, err := dpoNumber(f, "YZERO")
	if err != nil {
		return nil, err
	}
	yoff, err := dpoNumber(f, "YOFF")
	if err != nil {
		return nil, err
	}
	if xinc <= 0 {
		return nil, fmt.Errorf("preamble XINCR %v is not positive", xinc)
	}
	if ymul == 0 {
		return nil, fmt.Errorf("preamble YMULT is zero: the instrument reports unknown vertical scaling")
	}
	data, _, err := i.QueryBinary(":CURVe?")
	if err != nil {
		return nil, err
	}
	if len(data) != n*width {
		return nil, fmt.Errorf("curve has %d bytes, want %d points x %d bytes", len(data), n, width)
	}
	w := &Waveform{Channel: ch, Source: src, T0: xzero, DT: xinc, Volts: make([]float32, n)}
	for k := 0; k < n; k++ {
		var raw uint16
		if width == 1 {
			raw = uint16(data[k])
		} else {
			lo, hi := data[2*k], data[2*k+1]
			if order == "MSB" {
				raw = uint16(hi) | uint16(lo)<<8
			} else {
				raw = uint16(lo) | uint16(hi)<<8
			}
		}
		w.Volts[k] = float32((float64(raw)-yoff)*ymul + yzero)
	}
	if stop < rec {
		w.Note = fmt.Sprintf("first %d of %d points; use a capture for the full record", stop, rec)
	}
	return w, nil
}

// pngEnd returns the length of a complete PNG (through IEND), or -1 while the
// buffer is incomplete or not a PNG.
func pngEnd(b []byte) int {
	if len(b) < 8 || string(b[:8]) != "\x89PNG\r\n\x1a\n" {
		return -1
	}
	off := 8
	for off+12 <= len(b) {
		n := int(binary.BigEndian.Uint32(b[off : off+4]))
		if n < 0 || off+12+n > len(b) {
			return -1
		}
		typ := string(b[off+4 : off+8])
		off += 12 + n
		if typ == "IEND" {
			return off
		}
	}
	return -1
}

// pngSignature starts every PNG file.
var pngSignature = []byte("\x89PNG\r\n\x1a\n")

// pngAnywhereLen returns the length through IEND of the first PNG in b, or -1
// while incomplete. It tolerates an IEEE 488.2 block header before the
// signature.
func pngAnywhereLen(b []byte) int {
	i := bytes.Index(b, pngSignature)
	if i < 0 {
		return -1
	}
	if n := pngEnd(b[i:]); n >= 0 {
		return i + n
	}
	return -1
}

// pngAnywhereEnd returns the length of the first PNG in b plus the newline
// the scope appends after it. The terminator must be read or the instrument
// reports a Query INTERRUPTED event; if no byte follows IEND yet, it waits.
func pngAnywhereEnd(b []byte) int {
	end := pngAnywhereLen(b)
	if end < 0 {
		return -1
	}
	if len(b) > end {
		if b[end] == '\n' {
			return end + 1
		}
		return end
	}
	return -1
}

// dpoScreenshot asks the scope to transfer the screen image over the current
// interface with HARDCopy STARt. The image format follows
// SAVe:IMAGe:FILEFormat and HARDCopy:INKSaver controls the white-background
// (inverted) palette; both are restored afterwards. No USB drive is needed.
func dpoScreenshot(i *Instrument) ([]byte, string, error) {
	orig, err := i.Query(":SAVe:IMAGe:FILEFormat?")
	if err != nil {
		return nil, "", err
	}
	orig = lastValue(orig)
	if err := i.Command(":SAVe:IMAGe:FILEFormat PNG"); err != nil {
		return nil, "", err
	}
	if !strings.EqualFold(orig, "PNG") && orig != "" {
		defer func() { _ = i.Command(":SAVe:IMAGe:FILEFormat " + orig) }()
	}

	inkRaw, err := i.Query(":HARDCopy:INKSaver?")
	if err != nil {
		return nil, "", err
	}
	ink := strings.ToUpper(lastValue(inkRaw))
	if ink == "1" || ink == "ON" {
		if err := i.Command(":HARDCopy:INKSaver OFF"); err != nil {
			return nil, "", err
		}
		defer func() { _ = i.Command(":HARDCopy:INKSaver ON") }()
		back, err := i.Query(":HARDCopy:INKSaver?")
		if err != nil {
			return nil, "", err
		}
		back = strings.ToUpper(lastValue(back))
		if back == "1" || back == "ON" {
			return nil, "", fmt.Errorf("cannot turn off HARDCopy:INKSaver (still %s): the image would be inverted", strings.TrimSpace(back))
		}
	}

	b, err := i.QueryRawUntilAccept(":HARDCopy STARt", pngAnywhereEnd, pngAnywhereLen, 16<<20)
	if err != nil {
		return nil, "", err
	}
	if k := bytes.Index(b, pngSignature); k > 0 {
		b = b[k:]
	}
	if n := pngEnd(b); n > 0 {
		b = b[:n]
	}
	return b, sniffImage(b), nil
}

// sniffImage names the image type from its magic bytes.
func sniffImage(b []byte) string {
	switch {
	case len(b) >= 8 && string(b[1:4]) == "PNG":
		return "image/png"
	case len(b) >= 2 && b[0] == 'B' && b[1] == 'M':
		return "image/bmp"
	case len(b) >= 2 && b[0] == 0xff && b[1] == 0xd8:
		return "image/jpeg"
	}
	return "application/octet-stream"
}
