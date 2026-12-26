package protocol

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommandEncodersASCII(t *testing.T) {
	cases := []struct{ got, want string }{
		{CmdStatus(), "L\r"},
		{QueryVoltage(), "V\r"},
		{QueryCurrent(), "A\r"},
		{QueryPower(), "W\r"},
		{QueryVoltageLimit(), "U\r"},
		{QueryCurrentLimit(), "I\r"},
		{QueryPowerLimit(), "P\r"},
		{QueryFlags(), "F\r"},
		{QueryOffsetPlus(), "B\r"},
		{QueryOffsetMinus(), "D\r"},
		{QueryOffsetStatus(), "Q\r"},

		{SetVoltage(0), "SV 00.00\r"},
		{SetVoltage(5000), "SV 05.00\r"},
		{SetVoltage(3300), "SV 03.30\r"},
		{SetVoltage(5020), "SV 05.02\r"},
		{SetVoltage(10500), "SV 10.50\r"},
		{SetVoltage(20000), "SV 20.00\r"},
		{SetVoltage(60000), "SV 60.00\r"},
		{SetVoltageLimit(0), "SU 00\r"},
		{SetVoltageLimit(5), "SU 05\r"},
		{SetVoltageLimit(11), "SU 11\r"},
		{SetVoltageLimit(20), "SU 20\r"},
		{SetCurrentLimit(0), "SI 0.00\r"},
		{SetCurrentLimit(20), "SI 0.02\r"},
		{SetCurrentLimit(1100), "SI 1.10\r"},
		{SetCurrentLimit(1110), "SI 1.11\r"},
		{SetCurrentLimit(3500), "SI 3.50\r"},
		{SetCurrentLimit(10000), "SI 10.00\r"},
		{SetPowerLimit(0), "SP 000\r"},
		{SetPowerLimit(50), "SP 050\r"},
		{SetPowerLimit(100), "SP 100\r"},
		{SetPowerLimit(200), "SP 200\r"},

		{VoltageUp(), "SV+\r"}, {VoltageDown(), "SV-\r"},
		{VoltageLimitUp(), "SU+\r"}, {VoltageLimitDown(), "SU-\r"},
		{CurrentLimitUp(), "SI+\r"}, {CurrentLimitDown(), "SI-\r"},
		{PowerLimitUp(), "SP+\r"}, {PowerLimitDown(), "SP-\r"},
		{SetVoltageLimitMax(), "SUM\r"}, {SetCurrentLimitMax(), "SIM\r"}, {SetPowerLimitMax(), "SPM\r"},
		{StepFine(), "KF\r"}, {StepCoarse(), "KN\r"},
		{OutputToggle(), "KO\r"}, {OutputOn(), "KOE\r"}, {OutputOff(), "KOD\r"},
		{SaveSettings(), "EEP\r"},
		{OffsetPlusUp(), "SB+\r"}, {OffsetPlusDown(), "SB-\r"},
		{OffsetMinusUp(), "SD+\r"}, {OffsetMinusDown(), "SD-\r"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("command = %q, want %q", c.got, c.want)
		}
	}
}

func TestCommandEncodersHexAgainstManual(t *testing.T) {
	cases := []struct{ got, wantHex string }{
		{CmdStatus(), "4c0d"},
		{QueryVoltage(), "560d"},
		{QueryCurrent(), "410d"},
		{QueryPower(), "570d"},
		{QueryVoltageLimit(), "550d"},
		{QueryCurrentLimit(), "490d"},
		{QueryPowerLimit(), "500d"},
		{QueryFlags(), "460d"},
		{QueryOffsetPlus(), "420d"},
		{QueryOffsetMinus(), "440d"},
		{QueryOffsetStatus(), "510d"},
		{SetVoltage(10500), "53562031302e35300d"},   // SV 10.50<CR>
		{SetVoltageLimit(11), "53552031310d"},       // SU 11<CR>
		{SetCurrentLimit(1100), "534920312e31300d"}, // SI 1.10<CR>
		{SetPowerLimit(100), "5350203130300d"},      // SP 100<CR>
		{VoltageUp(), "53562b0d"}, {VoltageDown(), "53562d0d"},
		{VoltageLimitUp(), "53552b0d"}, {VoltageLimitDown(), "53552d0d"},
		{CurrentLimitUp(), "53492b0d"}, {CurrentLimitDown(), "53492d0d"},
		{PowerLimitUp(), "53502b0d"}, {PowerLimitDown(), "53502d0d"},
		{SetVoltageLimitMax(), "53554d0d"}, {SetCurrentLimitMax(), "53494d0d"}, {SetPowerLimitMax(), "53504d0d"},
		{StepFine(), "4b460d"}, {StepCoarse(), "4b4e0d"},
		{OutputToggle(), "4b4f0d"}, {OutputOn(), "4b4f450d"}, {OutputOff(), "4b4f440d"},
		{SaveSettings(), "4545500d"},
		{OffsetPlusUp(), "53422b0d"}, {OffsetPlusDown(), "53422d0d"},
		{OffsetMinusUp(), "53442b0d"},
		// The manual's SD- section has a copy error showing SB- (53 42 2D 0D);
		// the correct command is SD- = 53 44 2D 0D.
		{OffsetMinusDown(), "53442d0d"},
	}
	for _, c := range cases {
		if got := hex.EncodeToString([]byte(c.got)); got != c.wantHex {
			t.Errorf("%q hex = %s, want %s", c.got, got, c.wantHex)
		}
	}
}

func TestProfilesAndValidation(t *testing.T) {
	want := []Profile{
		{ID: "PSP-2010", MaxVoltageMV: 20000, MaxCurrentMA: 10000, MaxCurrentSettingMA: 9990, MaxPowerW: 200, MaxVoltageLimitV: 20,
			VoltageResolutionMV: 10, CurrentResolutionMA: 5,
			ReadbackVoltageResolutionMV: 10, ReadbackCurrentResolutionMA: 5,
			SetVoltageStepMV: 10, SetCurrentStepMA: 10},
		{ID: "PSP-405", MaxVoltageMV: 40000, MaxCurrentMA: 5000, MaxCurrentSettingMA: 5000, MaxPowerW: 200, MaxVoltageLimitV: 40,
			VoltageResolutionMV: 10, CurrentResolutionMA: 2,
			ReadbackVoltageResolutionMV: 10, ReadbackCurrentResolutionMA: 2,
			SetVoltageStepMV: 10, SetCurrentStepMA: 10},
		{ID: "PSP-603", MaxVoltageMV: 60000, MaxCurrentMA: 3500, MaxCurrentSettingMA: 3500, MaxPowerW: 200, MaxVoltageLimitV: 60,
			VoltageResolutionMV: 20, CurrentResolutionMA: 2,
			ReadbackVoltageResolutionMV: 20, ReadbackCurrentResolutionMA: 2,
			SetVoltageStepMV: 20, SetCurrentStepMA: 10},
	}
	for _, w := range want {
		for _, name := range []string{w.ID, strings.ToLower(w.ID), " " + strings.ToLower(w.ID) + " "} {
			got, ok := ProfileFor(name)
			if !ok || got != w {
				t.Errorf("ProfileFor(%q) = %+v, %v; want %+v", name, got, ok, w)
			}
		}
	}
	if _, ok := ProfileFor("psp-999"); ok {
		t.Error("unknown model accepted")
	}
	if DefaultProfile() != want[0] {
		t.Errorf("default profile = %+v", DefaultProfile())
	}

	p2010, _ := ProfileFor("psp-2010")
	for _, mv := range []int{0, 10, 3300, 20000} {
		if err := p2010.ValidateVoltageMV(mv); err != nil {
			t.Errorf("psp-2010 voltage %d: %v", mv, err)
		}
	}
	for _, mv := range []int{-10, 5, 3305, 20010} {
		if err := p2010.ValidateVoltageMV(mv); err == nil {
			t.Errorf("psp-2010 voltage %d accepted", mv)
		}
	}
	p603, _ := ProfileFor("psp-603")
	for _, mv := range []int{0, 5000, 5020, 60000} {
		if err := p603.ValidateVoltageMV(mv); err != nil {
			t.Errorf("psp-603 voltage %d: %v", mv, err)
		}
	}
	for _, mv := range []int{5010, 60010, 60020} {
		if err := p603.ValidateVoltageMV(mv); err == nil {
			t.Errorf("psp-603 voltage %d accepted", mv)
		}
	}

	for _, ma := range []int{0, 10, 1100, 9990} {
		if err := p2010.ValidateCurrentMA(ma); err != nil {
			t.Errorf("psp-2010 current %d: %v", ma, err)
		}
	}
	for _, ma := range []int{-10, 1005, 10000, 10010} {
		if err := p2010.ValidateCurrentMA(ma); err == nil {
			t.Errorf("psp-2010 current %d accepted", ma)
		}
	}
	// The spec current resolution is 5/2 mA but the documented SI wire format
	// is 10 mA; hardware SI 0.005 rounded to I0.01. Values between the grid are
	// rejected and PSP-2010's ceiling is 9990 mA (SI 10.00 returned I9.99).
	if err := p2010.ValidateCurrentMA(5); err == nil {
		t.Error("psp-2010 accepted 5 mA despite 10 mA documented wire step")
	}
	if err := p2010.ValidateCurrentMA(10000); err == nil {
		t.Error("psp-2010 accepted 10000 mA above representable 9990 mA ceiling")
	}
	for _, ma := range []int{0, 3500} {
		if err := p603.ValidateCurrentMA(ma); err != nil {
			t.Errorf("psp-603 current %d: %v", ma, err)
		}
	}
	for _, ma := range []int{3502, 3510} {
		if err := p603.ValidateCurrentMA(ma); err == nil {
			t.Errorf("psp-603 current %d accepted", ma)
		}
	}

	for _, v := range []int{0, 11, 20} {
		if err := p2010.ValidateVoltageLimit(v); err != nil {
			t.Errorf("psp-2010 voltage limit %d: %v", v, err)
		}
	}
	for _, v := range []int{-1, 21} {
		if err := p2010.ValidateVoltageLimit(v); err == nil {
			t.Errorf("psp-2010 voltage limit %d accepted", v)
		}
	}
	for _, w := range []int{0, 50, 200} {
		if err := p2010.ValidatePowerW(w); err != nil {
			t.Errorf("psp-2010 power %d: %v", w, err)
		}
	}
	for _, w := range []int{-1, 201} {
		if err := p2010.ValidatePowerW(w); err == nil {
			t.Errorf("psp-2010 power %d accepted", w)
		}
	}
}

func TestStripTerminator(t *testing.T) {
	cases := []struct{ in, want string }{
		{"V20.00\r\n", "V20.00"},
		{"V05.00\r\n", "V05.00"},
		{"P050\r\r\n", "P050"},
		{"V5.00\r\r\n", "V5.00"},
	}
	for _, c := range cases {
		got, err := StripTerminator(c.in)
		if err != nil || got != c.want {
			t.Errorf("StripTerminator(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	for _, bad := range []string{"", "V20.00", "V20.00\n", "V20.00\r", "V20.00\n\r"} {
		if _, err := StripTerminator(bad); err == nil {
			t.Errorf("StripTerminator(%q) accepted", bad)
		}
	}
}

func TestParseStatusManualExample(t *testing.T) {
	const reply = "V20.00A2.500W050.0U40I5.00P200F101100"
	s, err := ParseStatus(reply)
	if err != nil {
		t.Fatal(err)
	}
	if s.VoltageV != 20 || s.CurrentA != 2.5 || s.PowerW != 50 {
		t.Errorf("values: %+v", s)
	}
	if s.VoltageLimitV != 40 || s.CurrentLimitA != 5 || s.PowerLimitW != 200 {
		t.Errorf("limits: %+v", s)
	}
	// Hardware verified f1 0=off, 1=on in both L and F; the manual's L example
	// description (and L table) is wrong.
	if !s.OutputOn || s.Overtemperature || !s.FineStep || !s.WheelUnlocked || s.Remote || s.PanelLocked {
		t.Errorf("flags: %+v", s)
	}
	if s.Raw != "101100" || s.Reply != reply {
		t.Errorf("raw fields: flags=%q reply=%q", s.Raw, s.Reply)
	}
	m := s.Map()
	if m["voltage_v"] != 20.0 || m["raw_flags"] != "101100" || m["raw"] != reply {
		t.Errorf("Map = %#v", m)
	}
}

func TestParseStatusFormatsAndVariants(t *testing.T) {
	// A/non-A readback leading zero and zero-padded fields.
	const withZero = "V05.00A2.500W050.0U05I5.00P200F101100"
	const withoutZero = "V5.00A2.500W050.0U5I5.00P200F101100"
	for _, reply := range []string{withZero, withoutZero} {
		s, err := ParseStatus(reply)
		if err != nil {
			t.Fatalf("%q: %v", reply, err)
		}
		if s.VoltageV != 5 || s.VoltageLimitV != 5 {
			t.Errorf("%q: %+v", reply, s)
		}
	}

	// 10 A / 200 W widths and non-padded P/U.
	s, err := ParseStatus("V20.00A10.000W200.0U20I10.00P200F001011")
	if err != nil {
		t.Fatal(err)
	}
	if s.VoltageV != 20 || s.CurrentA != 10 || s.PowerW != 200 ||
		s.VoltageLimitV != 20 || s.CurrentLimitA != 10 || s.PowerLimitW != 200 {
		t.Errorf("values: %+v", s)
	}
	if s.OutputOn || s.Overtemperature || !s.FineStep || s.WheelUnlocked || !s.Remote || !s.PanelLocked {
		t.Errorf("flags: %+v", s)
	}

	// Three-decimal current limit (I query example shape) and unpadded U/P.
	s, err = ParseStatus("V05.00A1.000W005.0U5I1.500P50F000000")
	if err != nil {
		t.Fatal(err)
	}
	if s.CurrentLimitA != 1.5 || s.VoltageLimitV != 5 || s.PowerLimitW != 50 {
		t.Errorf("variable widths: %+v", s)
	}
}

func TestParseStatusAndFlagsRelayHardwareVerified(t *testing.T) {
	// The manual describes the same bit pattern as relay off in the L section
	// and relay on in the F section. Hardware showed both L and F use 0=off,
	// 1=on; both parsers follow the F convention and preserve the raw bits.
	for _, tc := range []struct {
		flags string
		on    bool
	}{
		{"101100", true},
		{"000010", false},
	} {
		s, err := ParseStatus("V01.00A0.000W000.0U20I10.00P200F" + tc.flags)
		if err != nil {
			t.Fatal(err)
		}
		f, err := ParseFlags("F" + tc.flags)
		if err != nil {
			t.Fatal(err)
		}
		if s.OutputOn != tc.on || f.OutputOn != tc.on {
			t.Errorf("F%s: L output_on=%v F output_on=%v, want %v", tc.flags, s.OutputOn, f.OutputOn, tc.on)
		}
		if s.Raw != f.Raw || f.Raw != tc.flags {
			t.Errorf("raw flags: L=%q F=%q", s.Raw, f.Raw)
		}
	}
}

func TestParseFlags(t *testing.T) {
	f, err := ParseFlags("F111111")
	if err != nil {
		t.Fatal(err)
	}
	if !f.OutputOn || !f.Overtemperature || !f.FineStep || !f.WheelUnlocked || !f.Remote || !f.PanelLocked {
		t.Errorf("all ones: %+v", f)
	}
	f, err = ParseFlags("F000000")
	if err != nil {
		t.Fatal(err)
	}
	if f.OutputOn || f.Overtemperature || f.FineStep || f.WheelUnlocked || f.Remote || f.PanelLocked {
		t.Errorf("all zeros: %+v", f)
	}
}

func TestQueryParsers(t *testing.T) {
	for _, tc := range []struct {
		reply string
		want  float64
	}{{"V05.00", 5}, {"V5.00", 5}, {"V20.00", 20}, {"V00.00", 0}} {
		if got, err := ParseVoltage(tc.reply); err != nil || got != tc.want {
			t.Errorf("ParseVoltage(%q) = %v, %v; want %v", tc.reply, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		reply string
		want  float64
	}{{"A1.000", 1}, {"A01.000", 1}, {"A10.000", 10}} {
		if got, err := ParseCurrent(tc.reply); err != nil || got != tc.want {
			t.Errorf("ParseCurrent(%q) = %v, %v; want %v", tc.reply, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		reply string
		want  float64
	}{{"W050.0", 50}, {"W50.0", 50}, {"W200.0", 200}} {
		if got, err := ParsePower(tc.reply); err != nil || got != tc.want {
			t.Errorf("ParsePower(%q) = %v, %v; want %v", tc.reply, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		reply string
		want  int
	}{{"U05", 5}, {"U5", 5}, {"U10", 10}, {"U20", 20}} {
		if got, err := ParseVoltageLimit(tc.reply); err != nil || got != tc.want {
			t.Errorf("ParseVoltageLimit(%q) = %v, %v; want %v", tc.reply, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		reply string
		want  float64
	}{{"I1.500", 1.5}, {"I5.00", 5}, {"I05.00", 5}, {"I10.00", 10}} {
		if got, err := ParseCurrentLimit(tc.reply); err != nil || got != tc.want {
			t.Errorf("ParseCurrentLimit(%q) = %v, %v; want %v", tc.reply, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		reply string
		want  int
	}{{"P050", 50}, {"P50", 50}, {"P200", 200}, {"P000", 0}} {
		if got, err := ParsePowerLimit(tc.reply); err != nil || got != tc.want {
			t.Errorf("ParsePowerLimit(%q) = %v, %v; want %v", tc.reply, got, err, tc.want)
		}
	}
	if v, err := ParseOffsetPlus("B150"); err != nil || v != 150 {
		t.Errorf("ParseOffsetPlus = %v, %v", v, err)
	}
	for _, tc := range []struct {
		reply string
		want  int
	}{{"D050", 50}, {"D50", 50}, {"D051", 51}, {"D51", 51}, {"D100", 100}} {
		if v, err := ParseOffsetMinus(tc.reply); err != nil || v != tc.want {
			t.Errorf("ParseOffsetMinus(%q) = %v, %v; want %d", tc.reply, v, err, tc.want)
		}
	}
	for _, tc := range []struct {
		reply       string
		minus, plus bool
	}{
		{"Q000000", false, false},
		{"Q100000", true, false},
		{"Q010000", false, true},
		{"Q110000", true, true},
		// Hardware returned 7 trailing digits (one extra unused bit).
		{"Q0000000", false, false},
		{"Q1000000", true, false},
		{"Q0100000", false, true},
	} {
		minus, plus, err := ParseOffsetStatus(tc.reply)
		if err != nil || minus != tc.minus || plus != tc.plus {
			t.Errorf("ParseOffsetStatus(%q) = %v, %v, %v; want %v, %v", tc.reply, minus, plus, err, tc.minus, tc.plus)
		}
	}
}

func TestParseStatusWithBothTerminators(t *testing.T) {
	payloads := []string{
		"V05.00A2.500W050.0U40I5.00P200F101100",
		"V5.00A2.500W050.0U40I5.00P200F101100",
		"V20.00A10.000W200.0U20I10.00P200F001011",
	}
	for _, payload := range payloads {
		for _, term := range []string{"\r\n", "\r\r\n"} {
			line := payload + term
			body, err := StripTerminator(line)
			if err != nil {
				t.Fatalf("%q: %v", line, err)
			}
			if body != payload {
				t.Errorf("body = %q, want %q", body, payload)
			}
			if _, err := ParseStatus(body); err != nil {
				t.Errorf("ParseStatus(%q): %v", body, err)
			}
		}
	}
}

func TestMalformedReplies(t *testing.T) {
	badStatus := []string{
		"",
		"L",
		"X20.00A2.500W050.0U40I5.00P200F101100",
		"V20.0A2.500W050.0U40I5.00P200F101100",    // one decimal on voltage
		"V20.000A2.500W050.0U40I5.00P200F101100",  // three decimals on voltage
		"V20.00A2.50W050.0U40I5.00P200F101100",    // two decimals on current
		"V20.00A2.500W050.00U40I5.00P200F101100",  // two decimals on power
		"V20.00A2.500W050.0U400I5.00P200F101100",  // voltage limit too wide
		"V20.00A2.500W050.0U40I5.0P200F101100",    // one decimal current limit
		"V20.00A2.500W050.0U40I5.0000P200F101100", // four decimals current limit
		"V20.00A2.500W050.0U40I5.00P2000F101100",  // power limit too wide
		"V20.00A2.500W050.0U40I5.00P200101100",    // missing F
		"V20.00A2.500W050.0U40I5.00P200F10110",    // 5 flag digits
		"V20.00A2.500W050.0U40I5.00P200F1011000",  // 7 flag digits
		"V20.00A2.500W050.0U40I5.00P200F10110x",   // non-binary flag
		"V20.00A2.500W050.0U40I5.00P200",          // truncated
		"V005.00A2.500W050.0U40I5.00P200F101100",  // too many integer digits
	}
	for _, r := range badStatus {
		if s, err := ParseStatus(r); err == nil {
			t.Errorf("ParseStatus(%q) accepted: %+v", r, s)
		}
	}
	for _, r := range []string{"", "F", "F10110", "F1011000", "X101100", "F10110x"} {
		if f, err := ParseFlags(r); err == nil {
			t.Errorf("ParseFlags(%q) accepted: %+v", r, f)
		}
	}
	for _, r := range []string{"", "V", "V20", "V20.0", "V20.000", "V20,00", "X20.00", "V20.00x", "V005.00"} {
		if _, err := ParseVoltage(r); err == nil {
			t.Errorf("ParseVoltage(%q) accepted", r)
		}
	}
	for _, r := range []string{"", "A1.00", "A1.0000", "A1,000", "A100.000", "A1.000x"} {
		if _, err := ParseCurrent(r); err == nil {
			t.Errorf("ParseCurrent(%q) accepted", r)
		}
	}
	for _, r := range []string{"W", "W050", "W050.00", "W0050.0", "W050.0x"} {
		if _, err := ParsePower(r); err == nil {
			t.Errorf("ParsePower(%q) accepted", r)
		}
	}
	for _, r := range []string{"U", "U123", "U1.0", "U20x"} {
		if _, err := ParseVoltageLimit(r); err == nil {
			t.Errorf("ParseVoltageLimit(%q) accepted", r)
		}
	}
	for _, r := range []string{"I1", "I1.0", "I1.0000", "I1,00", "I100.00", "I1.00x"} {
		if _, err := ParseCurrentLimit(r); err == nil {
			t.Errorf("ParseCurrentLimit(%q) accepted", r)
		}
	}
	for _, r := range []string{"P", "P0500", "P5O0", "P50.0", "P050x"} {
		if _, err := ParsePowerLimit(r); err == nil {
			t.Errorf("ParsePowerLimit(%q) accepted", r)
		}
	}
	for _, r := range []string{"", "B", "B15", "B099", "B151", "B1500", "B15O"} {
		if _, err := ParseOffsetPlus(r); err == nil {
			t.Errorf("ParseOffsetPlus(%q) accepted", r)
		}
	}
	for _, r := range []string{"", "D", "D049", "D101", "D0500", "D05O"} {
		if _, err := ParseOffsetMinus(r); err == nil {
			t.Errorf("ParseOffsetMinus(%q) accepted", r)
		}
	}
	for _, r := range []string{"Q", "Q10100", "Q10100000", "Q2", "Q10100x", "Q101000x"} {
		if _, _, err := ParseOffsetStatus(r); err == nil {
			t.Errorf("ParseOffsetStatus(%q) accepted", r)
		}
	}
}

func TestHardwareObservedReplies(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "hardware_replies.txt"))
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, reply, ok := strings.Cut(line, "\t")
		if !ok {
			t.Fatalf("bad fixture line %q", line)
		}
		seen++
		switch {
		case key == "L" || strings.HasPrefix(key, "L_"):
			if _, err := ParseStatus(reply); err != nil {
				t.Errorf("%s ParseStatus(%q): %v", key, reply, err)
			}
		case key == "V":
			if v, err := ParseVoltage(reply); err != nil || v != 5 {
				t.Errorf("ParseVoltage(%q) = %v, %v", reply, v, err)
			}
		case key == "U":
			if v, err := ParseVoltageLimit(reply); err != nil || v != 5 {
				t.Errorf("ParseVoltageLimit(%q) = %v, %v", reply, v, err)
			}
		case key == "I":
			if v, err := ParseCurrentLimit(reply); err != nil || v != 0.1 {
				t.Errorf("ParseCurrentLimit(%q) = %v, %v", reply, v, err)
			}
		case key == "P":
			if v, err := ParsePowerLimit(reply); err != nil || v != 1 {
				t.Errorf("ParsePowerLimit(%q) = %v, %v", reply, v, err)
			}
		case key == "F":
			if _, err := ParseFlags(reply); err != nil {
				t.Errorf("ParseFlags(%q): %v", reply, err)
			}
		case key == "B":
			if v, err := ParseOffsetPlus(reply); err != nil || v != 100 {
				t.Errorf("ParseOffsetPlus(%q) = %v, %v", reply, v, err)
			}
		case key == "D":
			if v, err := ParseOffsetMinus(reply); err != nil || v != 50 {
				t.Errorf("ParseOffsetMinus(%q) = %v, %v", reply, v, err)
			}
		case key == "Q":
			if minus, plus, err := ParseOffsetStatus(reply); err != nil || minus || plus {
				t.Errorf("ParseOffsetStatus(%q) = %v, %v, %v", reply, minus, plus, err)
			}
		default:
			t.Errorf("unknown fixture key %q", key)
		}
	}
	if seen != 13 {
		t.Errorf("parsed %d fixture lines, want 13", seen)
	}
}

func FuzzParsers(f *testing.F) {
	for _, seed := range []string{
		"V20.00A2.500W050.0U40I5.00P200F101100",
		"V05.00A0.000W000.0U05I0.10P001F000010",
		"V5.00A0.000W000.0U20I1.500P1F000000",
		"F101100", "D50", "D050", "Q0000000", "Q110000", "B150", "P1", "U05",
		"V05.00\r\r\n", "\xbe\x92rʺ\xfeA0.000W000.0U15I9.99P150F000010", "",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		_, _ = ParseStatus(s)
		_, _ = ParseFlags(s)
		_, _ = ParseVoltage(s)
		_, _ = ParseCurrent(s)
		_, _ = ParsePower(s)
		_, _ = ParseVoltageLimit(s)
		_, _ = ParseCurrentLimit(s)
		_, _ = ParsePowerLimit(s)
		_, _ = ParseOffsetPlus(s)
		_, _ = ParseOffsetMinus(s)
		_, _, _ = ParseOffsetStatus(s)
		_, _ = StripTerminator(s)
	})
}
