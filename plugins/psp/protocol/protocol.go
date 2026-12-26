// Package protocol implements the ASCII command/response codec of the GW
// Instek PSP series programmable DC power supplies (PSP-2010, PSP-405,
// PSP-603), as documented in the PSP Series User Manual chapter 5 (Remote
// Control) and the RS-232 Communication for PSP-Series programming manual.
//
// The protocol is not SCPI. Commands are short, case-sensitive ASCII words
// terminated by a single CR (0x0D). Responses end in CR LF, or CR CR LF when
// the firmware uses the "A" response-format setting; hardware observations
// showed A mode with CR CR LF and non-A mode with CR LF, while both emitted a
// leading-zero voltage field (V05.00). Numeric fields are fixed-precision
// decimals, and this package parses them tolerantly: leading zeros, variable
// integer widths and both 6/7-digit Q forms are accepted.
package protocol

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Profile describes the ratings and resolutions of one PSP model. The command
// language is shared; limits and resolutions differ per model.
type Profile struct {
	ID string

	MaxVoltageMV     int
	MaxCurrentMA     int
	MaxPowerW        int
	MaxVoltageLimitV int

	// MaxCurrentSettingMA is the maximum representable SI setpoint. On the
	// PSP-2010 the rating is 10 A but the wire format/hardware ceiling is
	// 9.99 A (SI 10.00 and SIM both returned I9.99 on hardware).
	MaxCurrentSettingMA int

	// Output resolutions from the specification table.
	VoltageResolutionMV int
	CurrentResolutionMA int
	// Readback (meter) resolutions from the specification table.
	ReadbackVoltageResolutionMV int
	ReadbackCurrentResolutionMA int

	// SetVoltageStepMV is the accepted SV granularity: the model's output
	// voltage resolution (10 mV for PSP-2010/405, 20 mV for PSP-603). SV's
	// two-decimal wire format can encode it exactly. The PSP-603 20 mV step
	// is based on the specification and remains hardware-unverified.
	SetVoltageStepMV int
	// SetCurrentStepMA is the accepted/documented SI wire granularity
	// (x.xx = 10 mA). The specification/panel resolution is finer (2 or 5 mA)
	// and raw hardware rounds finer requests (e.g. SI 0.005 -> I0.01/P0), so
	// the driver rejects values off the 10 mA grid rather than rounding.
	SetCurrentStepMA int
}

var profiles = map[string]Profile{
	"psp-2010": {
		ID:                  "PSP-2010",
		MaxVoltageMV:        20000,
		MaxCurrentMA:        10000,
		MaxCurrentSettingMA: 9990,
		MaxPowerW:           200,
		MaxVoltageLimitV:    20,
		VoltageResolutionMV: 10, CurrentResolutionMA: 5,
		ReadbackVoltageResolutionMV: 10, ReadbackCurrentResolutionMA: 5,
		SetVoltageStepMV: 10, SetCurrentStepMA: 10,
	},
	"psp-405": {
		ID:                  "PSP-405",
		MaxVoltageMV:        40000,
		MaxCurrentMA:        5000,
		MaxCurrentSettingMA: 5000,
		MaxPowerW:           200,
		MaxVoltageLimitV:    40,
		VoltageResolutionMV: 10, CurrentResolutionMA: 2,
		ReadbackVoltageResolutionMV: 10, ReadbackCurrentResolutionMA: 2,
		SetVoltageStepMV: 10, SetCurrentStepMA: 10,
	},
	"psp-603": {
		ID:                  "PSP-603",
		MaxVoltageMV:        60000,
		MaxCurrentMA:        3500,
		MaxCurrentSettingMA: 3500,
		MaxPowerW:           200,
		MaxVoltageLimitV:    60,
		VoltageResolutionMV: 20, CurrentResolutionMA: 2,
		ReadbackVoltageResolutionMV: 20, ReadbackCurrentResolutionMA: 2,
		SetVoltageStepMV: 20, SetCurrentStepMA: 10,
	},
}

// ProfileFor returns the profile for a model name (case-insensitive).
func ProfileFor(name string) (Profile, bool) {
	p, ok := profiles[strings.ToLower(strings.TrimSpace(name))]
	return p, ok
}

// DefaultProfile is the PSP-2010, the model this driver targets.
func DefaultProfile() Profile { return profiles["psp-2010"] }

// ValidateVoltageMV checks an SV setpoint against the model rating and
// output-voltage resolution.
func (p Profile) ValidateVoltageMV(mv int) error {
	if mv < 0 || mv > p.MaxVoltageMV {
		return fmt.Errorf("voltage %d mV: must be in [0,%d] mV", mv, p.MaxVoltageMV)
	}
	if mv%p.SetVoltageStepMV != 0 {
		return fmt.Errorf("voltage %d mV: must be a multiple of %d mV (%s output resolution)", mv, p.SetVoltageStepMV, p.ID)
	}
	return nil
}

// ValidateVoltageLimit checks an SU limit (integer volts).
func (p Profile) ValidateVoltageLimit(v int) error {
	if v < 0 || v > p.MaxVoltageLimitV {
		return fmt.Errorf("voltage limit %d V: must be in [0,%d] V", v, p.MaxVoltageLimitV)
	}
	return nil
}

// ValidateCurrentMA checks an SI limit against the model's representable
// setting ceiling and documented 10 mA command granularity.
func (p Profile) ValidateCurrentMA(ma int) error {
	if ma < 0 || ma > p.MaxCurrentSettingMA {
		if p.MaxCurrentSettingMA != p.MaxCurrentMA {
			return fmt.Errorf("current %d mA: must be in [0,%d] mA (rating %d mA; maximum representable command setting %d mA)",
				ma, p.MaxCurrentSettingMA, p.MaxCurrentMA, p.MaxCurrentSettingMA)
		}
		return fmt.Errorf("current %d mA: must be in [0,%d] mA", ma, p.MaxCurrentSettingMA)
	}
	if ma%p.SetCurrentStepMA != 0 {
		return fmt.Errorf("current %d mA: must be a multiple of %d mA (documented SI format; %s resolution is %d mA; finer raw requests are rounded by the device)",
			ma, p.SetCurrentStepMA, p.ID, p.CurrentResolutionMA)
	}
	return nil
}

// ValidatePowerW checks an SP limit (integer watts).
func (p Profile) ValidatePowerW(w int) error {
	if w < 0 || w > p.MaxPowerW {
		return fmt.Errorf("power limit %d W: must be in [0,%d] W", w, p.MaxPowerW)
	}
	return nil
}

// Flags is the decoded status byte Ff1f2f3f4f5f6.
//
// The manual contradicts itself about the relay bit: the L table and example
// say f1 0=on, 1=off, while the F table and example say f1 0=off, 1=on. A real
// PSP-2010 probe (2026-12-25) showed that both L and F report f1 0=off, 1=on
// (KOE changes f1 0 -> 1; KOD changes it back after the output-off delay), so
// both parsers use the F convention. Raw preserves the six raw bits.
type Flags struct {
	OutputOn        bool
	Overtemperature bool
	FineStep        bool
	WheelUnlocked   bool
	Remote          bool
	PanelLocked     bool
	Raw             string
}

// Status is the decoded L reply.
type Status struct {
	VoltageV      float64
	CurrentA      float64
	PowerW        float64
	VoltageLimitV int
	CurrentLimitA float64
	PowerLimitW   int
	Flags
	// Reply is the full L payload without its terminator.
	Reply string
}

// Map renders the status as JSON-compatible values for an invoke result.
func (s Status) Map() map[string]any {
	return map[string]any{
		"voltage_v":       s.VoltageV,
		"current_a":       s.CurrentA,
		"power_w":         s.PowerW,
		"voltage_limit_v": s.VoltageLimitV,
		"current_limit_a": s.CurrentLimitA,
		"power_limit_w":   s.PowerLimitW,
		"output_on":       s.OutputOn,
		"overtemperature": s.Overtemperature,
		"fine_step":       s.FineStep,
		"wheel_unlocked":  s.WheelUnlocked,
		"remote":          s.Remote,
		"panel_locked":    s.PanelLocked,
		"raw_flags":       s.Raw,
		"raw":             s.Reply,
	}
}

// ---------------------------------------------------------------- commands

// CmdStatus returns the L query, which reports all status values.
func CmdStatus() string { return "L\r" }

// QueryVoltage returns V<CR> (output voltage readback).
func QueryVoltage() string { return "V\r" }

// QueryCurrent returns A<CR> (output current readback).
func QueryCurrent() string { return "A\r" }

// QueryPower returns W<CR> (output power readback).
func QueryPower() string { return "W\r" }

// QueryVoltageLimit returns U<CR>.
func QueryVoltageLimit() string { return "U\r" }

// QueryCurrentLimit returns I<CR>.
func QueryCurrentLimit() string { return "I\r" }

// QueryPowerLimit returns P<CR>.
func QueryPowerLimit() string { return "P\r" }

// QueryFlags returns F<CR>.
func QueryFlags() string { return "F\r" }

// QueryOffsetPlus returns B<CR> (+% offset value).
func QueryOffsetPlus() string { return "B\r" }

// QueryOffsetMinus returns D<CR> (-% offset value).
func QueryOffsetMinus() string { return "D\r" }

// QueryOffsetStatus returns Q<CR> (-%/+% offset enable status).
func QueryOffsetStatus() string { return "Q\r" }

// SetVoltage encodes SV <xx.xx> for an integer millivolt value. The integer
// part is zero-padded to two digits as in the manual's "xx.xx" format.
func SetVoltage(mv int) string { return "SV " + formatScaled(mv, 3, 2, 2) + "\r" }

// SetVoltageLimit encodes SU <xx> for an integer volt value.
func SetVoltageLimit(v int) string { return fmt.Sprintf("SU %02d\r", v) }

// SetCurrentLimit encodes SI <x.xx> for an integer milliampere value. The
// integer part is unpadded, matching the manual's "SI 1.10" example; 10.00 A
// therefore occupies five characters.
func SetCurrentLimit(ma int) string { return "SI " + formatScaled(ma, 3, 2, 0) + "\r" }

// SetPowerLimit encodes SP <xxx> for an integer watt value.
func SetPowerLimit(w int) string { return fmt.Sprintf("SP %03d\r", w) }

// VoltageUp/Down encode SV+ / SV- (1 V coarse; fine mode observed as 10 mV
// on hardware/manual examples, not the manual prose's 1 mV).
func VoltageUp() string   { return "SV+\r" }
func VoltageDown() string { return "SV-\r" }

// VoltageLimitUp/Down encode SU+ / SU- (1 V step).
func VoltageLimitUp() string   { return "SU+\r" }
func VoltageLimitDown() string { return "SU-\r" }

// CurrentLimitUp/Down encode SI+ / SI- (100 mA coarse; fine mode observed as
// 10 mA on hardware/manual examples, not the manual prose's 1 mA).
func CurrentLimitUp() string   { return "SI+\r" }
func CurrentLimitDown() string { return "SI-\r" }

// PowerLimitUp/Down encode SP+ / SP- (1 W step).
func PowerLimitUp() string   { return "SP+\r" }
func PowerLimitDown() string { return "SP-\r" }

// SetVoltageLimitMax / SetCurrentLimitMax / SetPowerLimitMax encode SUM, SIM
// and SPM (set the respective limit to the model rating).
func SetVoltageLimitMax() string { return "SUM\r" }
func SetCurrentLimitMax() string { return "SIM\r" }
func SetPowerLimitMax() string   { return "SPM\r" }

// StepFine / StepCoarse encode KF / KN.
func StepFine() string   { return "KF\r" }
func StepCoarse() string { return "KN\r" }

// OutputToggle / OutputOn / OutputOff encode KO / KOE / KOD.
func OutputToggle() string { return "KO\r" }
func OutputOn() string     { return "KOE\r" }
func OutputOff() string    { return "KOD\r" }

// SaveSettings encodes EEP (stores the settings in internal memory).
func SaveSettings() string { return "EEP\r" }

// OffsetPlusUp/Down encode SB+ / SB- (+% offset by 1%).
func OffsetPlusUp() string   { return "SB+\r" }
func OffsetPlusDown() string { return "SB-\r" }

// OffsetMinusUp/Down encode SD+ / SD-. The manual's SD- syntax line has a
// copy error showing SB- / hex 53 42 2D 0D; the correct command is SD-
// (hex 53 44 2D 0D).
func OffsetMinusUp() string   { return "SD+\r" }
func OffsetMinusDown() string { return "SD-\r" }

// formatScaled renders value/10^scale with fractionDigits decimal places
// (fractionDigits <= scale), padding the integer part to intWidth digits.
// Integer arithmetic prevents float rounding from changing a setpoint.
func formatScaled(value, scale, fractionDigits, intWidth int) string {
	if value < 0 {
		// Encoders are called with validated non-negative values; keep the
		// sign rather than producing a malformed padded string.
		return "-" + formatScaled(-value, scale, fractionDigits, intWidth)
	}
	whole := value / pow10(scale)
	frac := value % pow10(scale)
	if fractionDigits < scale {
		frac /= pow10(scale - fractionDigits)
	}
	intPart := strconv.Itoa(whole)
	if len(intPart) < intWidth {
		intPart = strings.Repeat("0", intWidth-len(intPart)) + intPart
	}
	if fractionDigits == 0 {
		return intPart
	}
	return intPart + "." + fmt.Sprintf("%0*d", fractionDigits, frac)
}

func pow10(n int) int {
	v := 1
	for i := 0; i < n; i++ {
		v *= 10
	}
	return v
}

// ------------------------------------------------------------- terminators

// StripTerminator validates and removes a response terminator. Hardware
// returned CR CR LF in the "A" format setting and CR LF in non-A format.
func StripTerminator(line string) (string, error) {
	switch {
	case strings.HasSuffix(line, "\r\r\n"):
		return line[:len(line)-3], nil
	case strings.HasSuffix(line, "\r\n"):
		return line[:len(line)-2], nil
	default:
		return "", fmt.Errorf("reply %q is not terminated by CR LF or CR CR LF", line)
	}
}

// ----------------------------------------------------------------- parsing

type scanner struct {
	s   string
	pos int
}

func (p *scanner) expect(letter byte) error {
	if p.pos >= len(p.s) || p.s[p.pos] != letter {
		off := p.pos
		if off >= len(p.s) {
			off = len(p.s)
		}
		return fmt.Errorf("expected %q at offset %d in %q", letter, off, p.s)
	}
	p.pos++
	return nil
}

// number reads a contiguous numeric token (digits and dots).
func (p *scanner) number() string {
	start := p.pos
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		if c >= '0' && c <= '9' || c == '.' {
			p.pos++
			continue
		}
		break
	}
	return p.s[start:p.pos]
}

// integer reads a contiguous digit token.
func (p *scanner) integer() string {
	start := p.pos
	for p.pos < len(p.s) && p.s[p.pos] >= '0' && p.s[p.pos] <= '9' {
		p.pos++
	}
	return p.s[start:p.pos]
}

func (p *scanner) decimal(letter byte, maxIntDigits int, decimals ...int) (float64, error) {
	if err := p.expect(letter); err != nil {
		return 0, err
	}
	text := p.number()
	if text == "" {
		return 0, fmt.Errorf("missing value after %q in %q", letter, p.s)
	}
	v, err := parseDecimal(text, maxIntDigits, decimals...)
	if err != nil {
		return 0, fmt.Errorf("%c value %q: %w", letter, text, err)
	}
	return v, nil
}

func (p *scanner) intValue(letter byte, minWidth, maxWidth int) (int, error) {
	if err := p.expect(letter); err != nil {
		return 0, err
	}
	text := p.integer()
	if text == "" {
		return 0, fmt.Errorf("missing value after %q in %q", letter, p.s)
	}
	v, err := parseInteger(text, minWidth, maxWidth)
	if err != nil {
		return 0, fmt.Errorf("%c value %q: %w", letter, text, err)
	}
	return v, nil
}

// ParseStatus parses an L reply (without its CR/LF terminator):
//
//	Vvv.vvAa.aaaWwww.wUuuIi.iiPpppFf1f2f3f4f5f6
//
// Leading zeros in the integer part and non-padded integer widths are both
// accepted, covering hardware formatting quirks and varying firmware widths.
// Hardware returned a leading-zero V05.00 in both A and non-A formats, so the
// A/non-A difference is the terminator (CR CR LF vs CR LF), not the V field.
func ParseStatus(reply string) (Status, error) {
	p := &scanner{s: reply}
	s := Status{Reply: reply}
	var err error
	if s.VoltageV, err = p.decimal('V', 2, 2); err != nil {
		return Status{}, err
	}
	if s.CurrentA, err = p.decimal('A', 2, 3); err != nil {
		return Status{}, err
	}
	if s.PowerW, err = p.decimal('W', 3, 1); err != nil {
		return Status{}, err
	}
	if s.VoltageLimitV, err = p.intValue('U', 1, 2); err != nil {
		return Status{}, err
	}
	// The I query example uses three decimals (I1.500) while its table and
	// the L format say two (I5.00); accept both.
	if s.CurrentLimitA, err = p.decimal('I', 2, 2, 3); err != nil {
		return Status{}, err
	}
	if s.PowerLimitW, err = p.intValue('P', 1, 3); err != nil {
		return Status{}, err
	}
	if p.pos >= len(p.s) {
		return Status{}, fmt.Errorf("missing status flags in %q", reply)
	}
	flags, err := ParseFlags(p.s[p.pos:])
	if err != nil {
		return Status{}, err
	}
	// Hardware verified that the L reply uses the same convention as F
	// (f1 0=off, 1=on); the L section table and example are wrong.
	s.Flags = flags
	return s, nil
}

// ParseFlags parses an F reply (or the F suffix of an L reply), for example
// "F101100". It follows the F section of the manual: f1 0=off, 1=on.
func ParseFlags(reply string) (Flags, error) {
	if len(reply) != 7 || reply[0] != 'F' {
		return Flags{}, fmt.Errorf("status flags %q: want F followed by 6 digits", reply)
	}
	bits := reply[1:]
	for i := 0; i < len(bits); i++ {
		if bits[i] != '0' && bits[i] != '1' {
			return Flags{}, fmt.Errorf("status flags %q: %q is not 0 or 1", reply, bits[i])
		}
	}
	return Flags{
		OutputOn:        bits[0] == '1',
		Overtemperature: bits[1] == '1',
		FineStep:        bits[2] == '1',
		WheelUnlocked:   bits[3] == '1',
		Remote:          bits[4] == '1',
		PanelLocked:     bits[5] == '1',
		Raw:             bits,
	}, nil
}

// ParseVoltage parses a V reply: Vvv.vv. Leading zeros and variable integer
// widths are accepted (hardware returned V05.00 in both formats; the manual's
// V5.00 non-A example is also accepted).
func ParseVoltage(reply string) (float64, error) {
	return parseOnlyFloat(reply, 'V', 2, 2)
}

// ParseCurrent parses an A reply: Aa.aaa.
func ParseCurrent(reply string) (float64, error) {
	return parseOnlyFloat(reply, 'A', 2, 3)
}

// ParsePower parses a W reply: Wwww.w.
func ParsePower(reply string) (float64, error) {
	return parseOnlyFloat(reply, 'W', 3, 1)
}

// ParseVoltageLimit parses a U reply: Uuu (1-2 digits, leading zero allowed).
func ParseVoltageLimit(reply string) (int, error) {
	p := &scanner{s: reply}
	v, err := p.intValue('U', 1, 2)
	if err != nil {
		return 0, err
	}
	if p.pos != len(reply) {
		return 0, fmt.Errorf("voltage limit reply %q has trailing data", reply)
	}
	return v, nil
}

// ParseCurrentLimit parses an I reply. The manual shows Ii.ii with two
// decimals in the format table and I1.500 with three in the example, so both
// are accepted.
func ParseCurrentLimit(reply string) (float64, error) {
	return parseOnlyFloat(reply, 'I', 2, 2, 3)
}

// ParsePowerLimit parses a P reply: Pppp (1-3 digits; the manual shows
// zero-padded P050, hardware also returned unpadded P1/P10).
func ParsePowerLimit(reply string) (int, error) {
	p := &scanner{s: reply}
	v, err := p.intValue('P', 1, 3)
	if err != nil {
		return 0, err
	}
	if p.pos != len(reply) {
		return 0, fmt.Errorf("power limit reply %q has trailing data", reply)
	}
	return v, nil
}

// ParseOffsetPlus parses a B reply: Bbbb (100..150 percent; 1-3 digits
// accepted, hardware returned B100/101).
func ParseOffsetPlus(reply string) (int, error) {
	return parseOffset(reply, 'B', 100, 150)
}

// ParseOffsetMinus parses a D reply: Dddd/D50 (50..100 percent; hardware
// returned unpadded D50 below 100).
func ParseOffsetMinus(reply string) (int, error) {
	return parseOffset(reply, 'D', 50, 100)
}

func parseOffset(reply string, letter byte, min, max int) (int, error) {
	p := &scanner{s: reply}
	// The manual shows D050, but hardware returned D50 when the value is
	// below 100; accept 1-3 digits with leading zeros optional and enforce
	// the documented value range.
	v, err := p.intValue(letter, 1, 3)
	if err != nil {
		return 0, err
	}
	if p.pos != len(reply) {
		return 0, fmt.Errorf("offset reply %q has trailing data", reply)
	}
	if v < min || v > max {
		return 0, fmt.Errorf("offset reply %q: value %d outside [%d,%d]", reply, v, min, max)
	}
	return v, nil
}

// ParseOffsetStatus parses a Q reply. The manual documents Q plus 6 digits
// (q1=-%, q2=+%, q3-q6 unused), but hardware returned Q0000000 (Q plus 7
// digits); both widths are accepted and q1/q2 are the first two digits.
func ParseOffsetStatus(reply string) (minus, plus bool, err error) {
	if (len(reply) != 7 && len(reply) != 8) || reply[0] != 'Q' {
		return false, false, fmt.Errorf("offset status reply %q: want Q followed by 6 or 7 digits", reply)
	}
	for i := 1; i < len(reply); i++ {
		if reply[i] != '0' && reply[i] != '1' {
			return false, false, fmt.Errorf("offset status reply %q: %q is not 0 or 1", reply, reply[i])
		}
	}
	return reply[1] == '1', reply[2] == '1', nil
}

func parseOnlyFloat(reply string, letter byte, maxIntDigits int, decimals ...int) (float64, error) {
	p := &scanner{s: reply}
	v, err := p.decimal(letter, maxIntDigits, decimals...)
	if err != nil {
		return 0, err
	}
	if p.pos != len(reply) {
		return 0, fmt.Errorf("reply %q has trailing data", reply)
	}
	return v, nil
}

func parseDecimal(s string, maxIntDigits int, allowed ...int) (float64, error) {
	whole, frac, ok := strings.Cut(s, ".")
	if !ok {
		return 0, errors.New("not a decimal number")
	}
	if !allDigits(whole) || len(whole) > maxIntDigits {
		return 0, errors.New("invalid integer part")
	}
	if !allDigits(frac) {
		return 0, errors.New("invalid fractional part")
	}
	ok = false
	for _, n := range allowed {
		if len(frac) == n {
			ok = true
			break
		}
	}
	if !ok {
		if len(allowed) == 1 {
			return 0, fmt.Errorf("want %d decimal places", allowed[0])
		}
		return 0, fmt.Errorf("want %d or %d decimal places", allowed[0], allowed[len(allowed)-1])
	}
	return strconv.ParseFloat(s, 64)
}

func parseInteger(s string, minWidth, maxWidth int) (int, error) {
	if !allDigits(s) {
		return 0, errors.New("not an integer")
	}
	if len(s) < minWidth || len(s) > maxWidth {
		return 0, fmt.Errorf("unexpected width %d (want %d..%d digits)", len(s), minWidth, maxWidth)
	}
	return strconv.Atoi(s)
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
