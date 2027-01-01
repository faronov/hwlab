// Package protocol implements the host side of the ST PowerShield shell (the
// STM32-LPM01-XN firmware of the X-NUCLEO-LPM01A) in pure Go: commands, their
// answers and the binary measurement stream. It has no I/O.
//
// Source: ST UM2269 Rev 6 "Getting started with PowerShield firmware"; section
// and table numbers in the comments refer to it unless they say UM2243 (the
// board manual, Rev 2). Nothing here was compared with a real board yet. What
// the manuals leave open or contradict is marked "unverified"; see
// docs/adr/0055-lpm01a-powershield.md.
package protocol

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// BaudRate is the documented setting, 8N1 (4.1). The same section says that the
// USB virtual COM port may not need it.
const BaudRate = 3_686_400

// Limits of the board.
const (
	MinMV = 1800 // "volt", table 12
	MaxMV = 3300

	// Range of the dynamic mode (5.1.1). The tables of the commands say 10 mA
	// where 5.1.1, 9.2.2 and UM2243 say 50 mA.
	MinDynamicNA = 100
	MaxDynamicNA = 50_000_000
)

// Rates are the sampling frequencies the board takes, in Hz (table 13).
var Rates = []int{1, 2, 5, 10, 20, 50, 100, 200, 500, 1000, 2000, 5000, 10_000, 20_000, 50_000, 100_000}

// ValidRate reports whether hz is one of Rates.
func ValidRate(hz int) bool { return slices.Contains(Rates, hz) }

// Commands (4.3.2). Only the first three work while the board is in standalone
// mode, that is before CmdHostControl.
const (
	CmdIdentify    = "powershield"
	CmdVersion     = "version"
	CmdStatus      = "status" // also releases a latched error (table 7)
	CmdHostControl = "htc"
	CmdHostRelease = "hrc"
	CmdGetVoltage  = "volt get"
	CmdGetPower    = "pwr get"
	CmdPowerOn     = "pwr on"
	CmdPowerOff    = "pwr off"
	CmdStart       = "start"
	CmdStop        = "stop"
)

// SetVoltage uses the "3300-3" spelling of volts (table 49).
func SetVoltage(mv int) string { return fmt.Sprintf("volt %d-3", mv) }

// SetRate sets the sampling frequency in Hz.
func SetRate(hz int) string { return fmt.Sprintf("freq %d", hz) }

// Encode terminates a command (4.2.1).
func Encode(cmd string) []byte { return []byte(cmd + "\r\n") }

const prompt = "PowerShield >"

// Answer classifies one line from the shell.
type Answer int

// Kinds of lines.
const (
	Unrelated Answer = iota // not an answer to the command in question
	Ack
	Refused
)

// ParseAnswer reads one line as the answer to cmd (4.2.3): "PowerShield > ack
// volt 3300 m". value is what follows the command: the applied argument or the
// requested data.
func ParseAnswer(cmd, line string) (kind Answer, value string) {
	// Binary samples of a stream that is just ending may precede the prompt.
	_, s, ok := cutLast(line, prompt)
	if !ok {
		s = line
	}
	s = strings.TrimSpace(s)
	word, rest := nextWord(s)
	switch word {
	case "ack":
		kind = Ack
	case "err":
		kind = Refused
	case "pwrend":
		// Table 50 shows this one without "ack".
		if ok && strings.EqualFold(s, cmd) {
			return Ack, ""
		}
		return Unrelated, ""
	default:
		return Unrelated, ""
	}
	verb, arg, _ := strings.Cut(cmd, " ")
	got, value := nextWord(rest)
	switch {
	case got == verb:
	case kind == Refused && got == "":
		return Refused, ""
	default:
		return Unrelated, ""
	}
	if arg == "get" {
		if w, v := nextWord(value); w == "get" {
			value = v
		}
	}
	return kind, value
}

func cutLast(s, sep string) (before, after string, found bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

// nextWord splits off the first word, in lower case and without the colon that
// "ack version: 1.0.0" (table 6) has.
func nextWord(s string) (word, rest string) {
	s = strings.TrimSpace(s)
	i := strings.IndexAny(s, " \t:")
	if i < 0 {
		return strings.ToLower(s), ""
	}
	return strings.ToLower(s[:i]), strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s[i:]), ":"))
}

var number = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*([+-]\d{1,2}|[um]\b|mV\b)?`)

// ParseMillivolts reads a voltage from an answer in one of the spellings of
// 4.2.3: "3300 m", "3300-3", "3.3". The form of the "volt get" answer is not
// documented for the text shell (unverified); its binary form is in mV (table
// 44), so a bare number that only makes sense in mV is taken as such.
func ParseMillivolts(s string) (int, bool) {
	m := number.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	switch u := m[2]; {
	case u == "m" || u == "mV":
	case u == "u":
		v /= 1000
	case u != "":
		e, _ := strconv.Atoi(u)
		v *= math.Pow10(e + 3)
	case v < 100:
		v *= 1000
	}
	return int(math.Round(v)), true
}

var onOff = regexp.MustCompile(`(?i)\b(on|off)\b`)

// ParsePower reads the answer to "pwr get": "on" or "off" (table 22).
func ParsePower(s string) (on, ok bool) {
	m := onOff.FindAllString(s, -1)
	if len(m) == 0 {
		return false, false
	}
	return strings.EqualFold(m[len(m)-1], "on"), true
}

// Version is the firmware revision (table 6).
type Version [3]int

// PowerControl is the first firmware with the "pwr" command (table 22).
var PowerControl = Version{1, 0, 2}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) }

// Before reports whether v is older than w.
func (v Version) Before(w Version) bool { return slices.Compare(v[:], w[:]) < 0 }

var version = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// ParseVersion reads "<main>.<sub1>.<sub2>".
func ParseVersion(s string) (v Version, ok bool) {
	m := version.FindStringSubmatch(s)
	if m == nil {
		return v, false
	}
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, true
}

var asciiSample = regexp.MustCompile(`^(\d{4})([+-]\d{2})$`)

// ParseTextSample reads a measurement of data format 1 in ampere (table 30):
// "6409-07" is 640.9 uA.
func ParseTextSample(line string) (amps float64, ok bool) {
	m := asciiSample.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return 0, false
	}
	v, _ := strconv.Atoi(m[1])
	e, _ := strconv.Atoi(m[2])
	return float64(v) * math.Pow10(e), true
}
