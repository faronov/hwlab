package psp

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faronov/hwlab/plugins/psp/protocol"
)

// fakePSP is an in-process model of the serial protocol, used by tests and by
// HWLAB_PSP_FAKE=1. It models the command grammar, status/limit registers and
// the hardware-observed couplings/quirks (not the analogue output or load).
//
// Modelled hardware behaviour:
//   - A response format (CR CR LF; leading-zero V05.00 in both formats)
//   - f1 relay bit: 0=off, 1=on in both L and F
//   - V readback reports the clamped setpoint even while output is off
//   - SU/SI adjust P; SP adjusts I; SIM truncates P; SP 200/SPM clamp P to 199
//     and SI 10.00 clamps to 9.99 A (PSP-2010 observations)
//   - offsets B/D are unpadded (D50), Q has 7 trailing digits (Q0000000);
//     remote offset commands change values but cannot enable Q bits
//   - increments: SV coarse 1 V / fine 10 mV; SI coarse 100 mA / fine 10 mA
//     (matching manual examples and hardware, not the manual's 1 mV/1 mA prose)
type fakePSP struct {
	mu sync.Mutex

	profile protocol.Profile
	baud    int

	voltageMV     int
	voltageLimit  int
	currentMA     int
	powerW        int
	offsetPlus    int
	offsetMinus   int
	offsetPlusOn  bool
	offsetMinusOn bool
	outputOn      bool
	overtemp      bool
	fineStep      bool
	wheelUnlocked bool
	remote        bool
	panelLocked   bool

	dtr          bool
	readTimeout  time.Duration
	tx           []byte
	buf          []byte
	closed       bool
	commandCount int
}

func newFakePSP() *fakePSP {
	prof := protocol.DefaultProfile()
	f := &fakePSP{
		profile:       prof,
		baud:          DefaultBaud,
		voltageLimit:  prof.MaxVoltageLimitV,
		currentMA:     fakeMaxCurrentMA(prof),
		offsetPlus:    100,
		offsetMinus:   50,
		wheelUnlocked: true,
	}
	f.powerW = f.clampPowerTarget(prof.MaxPowerW)
	return f
}

// fakeMaxCurrentMA models the observed 10.00 A clamp to 9.99 A on PSP-2010.
func fakeMaxCurrentMA(p protocol.Profile) int {
	if p.MaxCurrentMA > 9990 {
		return 9990
	}
	return p.MaxCurrentMA
}

func clampInt(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func quantizeCurrentMA(ma int) int {
	return int(math.Round(float64(ma)/10.0)) * 10
}

func (f *fakePSP) voltageReadbackMV() int {
	if f.voltageLimit <= 0 {
		return 0
	}
	v := f.voltageMV
	if v > f.voltageLimit*1000 {
		v = f.voltageLimit * 1000
	}
	return clampInt(v, 0, f.profile.MaxVoltageMV)
}

func (f *fakePSP) updatePowerFromLimits() {
	if f.voltageLimit <= 0 || f.currentMA <= 0 {
		f.powerW = 0
		return
	}
	p := int(math.Round(float64(f.voltageLimit) * float64(f.currentMA) / 1000.0))
	f.powerW = clampInt(p, 0, f.profile.MaxPowerW)
}

func (f *fakePSP) updateCurrentFromPower() {
	if f.voltageLimit <= 0 {
		f.currentMA = 0
		return
	}
	ma := int(math.Round(float64(f.powerW) * 1000.0 / float64(f.voltageLimit)))
	f.currentMA = clampInt(quantizeCurrentMA(ma), 0, fakeMaxCurrentMA(f.profile))
}

// powerCapacityW is the largest power limit the model reports at the current
// voltage limit and maximum current setting (observed SP 200 at U5 -> P49,
// at U20 -> P199).
func (f *fakePSP) powerCapacityW() int {
	if f.voltageLimit <= 0 {
		return 0
	}
	return int(math.Floor(float64(f.voltageLimit) * float64(fakeMaxCurrentMA(f.profile)) / 1000.0))
}

func (f *fakePSP) clampPowerTarget(w int) int {
	t := clampInt(w, 0, f.profile.MaxPowerW)
	if cap := f.powerCapacityW(); t > cap {
		t = cap
	}
	return t
}

func (f *fakePSP) SetDTR(on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dtr = on
	return nil
}

func (f *fakePSP) SetReadTimeout(d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readTimeout = d
	return nil
}

func (f *fakePSP) ResetInput() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tx = nil
	return nil
}

func (f *fakePSP) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakePSP) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return 0, errors.New("fake psp: port closed")
	}
	// The manual: without DTR the supply does not answer.
	if !f.dtr {
		return len(p), nil
	}
	for _, b := range p {
		if b != '\r' {
			f.buf = append(f.buf, b)
			continue
		}
		cmd := string(f.buf)
		f.buf = f.buf[:0]
		if cmd == "" {
			continue
		}
		f.commandCount++
		f.remote = true
		f.handle(cmd)
	}
	return len(p), nil
}

func (f *fakePSP) Read(p []byte) (int, error) {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return 0, io.EOF
	}
	if len(f.tx) > 0 {
		n := copy(p, f.tx)
		f.tx = f.tx[n:]
		f.mu.Unlock()
		return n, nil
	}
	timeout := f.readTimeout
	f.mu.Unlock()
	if timeout > 0 {
		time.Sleep(timeout)
	}
	return 0, nil
}

func (f *fakePSP) handle(cmd string) {
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return
	}
	vstep := 1000
	cstep := 100 // SI coarse: +100 mA; fine: +10 mA (manual examples/observed)
	if f.fineStep {
		vstep = 10 // SV fine: +10 mV (observed, not manual prose 1 mV)
		cstep = 10
	}
	switch fields[0] {
	case "L":
		f.reply(f.statusLine())
	case "V":
		f.reply(fmt.Sprintf("V%05.2f", float64(f.voltageReadbackMV())/1000))
	case "A":
		f.reply("A0.000")
	case "W":
		f.reply("W000.0")
	case "U":
		f.reply(fmt.Sprintf("U%02d", f.voltageLimit))
	case "I":
		f.reply("I" + strconv.FormatFloat(float64(f.currentMA)/1000, 'f', 2, 64))
	case "P":
		f.reply(fmt.Sprintf("P%d", f.powerW))
	case "F":
		f.reply("F" + f.flagBits())
	case "B":
		f.reply(fmt.Sprintf("B%d", f.offsetPlus))
	case "D":
		f.reply(fmt.Sprintf("D%d", f.offsetMinus))
	case "Q":
		f.reply(fmt.Sprintf("Q%d%d00000", boolBit(f.offsetMinusOn), boolBit(f.offsetPlusOn)))
	case "SV":
		if v, ok := argFloat(fields); ok {
			f.voltageMV = clampInt(int(math.Round(v*1000)), 0, f.profile.MaxVoltageMV)
		}
	case "SU":
		if v, ok := argFloat(fields); ok {
			f.voltageLimit = clampInt(int(math.Round(v)), 0, f.profile.MaxVoltageLimitV)
			f.updatePowerFromLimits()
		}
	case "SI":
		if v, ok := argFloat(fields); ok {
			ma := quantizeCurrentMA(int(math.Round(v * 1000)))
			f.currentMA = clampInt(ma, 0, fakeMaxCurrentMA(f.profile))
			f.updatePowerFromLimits()
		}
	case "SP":
		if v, ok := argFloat(fields); ok {
			f.powerW = f.clampPowerTarget(int(math.Round(v)))
			f.updateCurrentFromPower()
		}
	case "SV+":
		f.voltageMV = clampInt(f.voltageMV+vstep, 0, f.profile.MaxVoltageMV)
	case "SV-":
		f.voltageMV = clampInt(f.voltageMV-vstep, 0, f.profile.MaxVoltageMV)
	case "SU+":
		f.voltageLimit = clampInt(f.voltageLimit+1, 0, f.profile.MaxVoltageLimitV)
		f.updatePowerFromLimits()
	case "SU-":
		f.voltageLimit = clampInt(f.voltageLimit-1, 0, f.profile.MaxVoltageLimitV)
		f.updatePowerFromLimits()
	case "SI+":
		f.currentMA = clampInt(f.currentMA+cstep, 0, fakeMaxCurrentMA(f.profile))
		f.updatePowerFromLimits()
	case "SI-":
		f.currentMA = clampInt(f.currentMA-cstep, 0, fakeMaxCurrentMA(f.profile))
		f.updatePowerFromLimits()
	case "SP+":
		f.powerW = clampInt(f.powerW+1, 0, f.clampPowerTarget(f.profile.MaxPowerW))
		f.updateCurrentFromPower()
	case "SP-":
		f.powerW = clampInt(f.powerW-1, 0, f.clampPowerTarget(f.profile.MaxPowerW))
		f.updateCurrentFromPower()
	case "SUM":
		f.voltageLimit = f.profile.MaxVoltageLimitV
		f.updatePowerFromLimits()
	case "SIM":
		f.currentMA = fakeMaxCurrentMA(f.profile)
		// Hardware SIM showed P199 at U20 (truncated product, unlike SI).
		f.powerW = clampInt(int(math.Floor(float64(f.voltageLimit)*float64(f.currentMA)/1000.0)), 0, f.profile.MaxPowerW)
	case "SPM":
		f.powerW = f.clampPowerTarget(f.profile.MaxPowerW)
		f.updateCurrentFromPower()
	case "KF":
		f.fineStep = true
	case "KN":
		f.fineStep = false
	case "KO":
		f.outputOn = !f.outputOn
	case "KOE":
		f.outputOn = true
	case "KOD":
		f.outputOn = false
	case "EEP":
		// Nothing to persist in the model.
	case "SB+":
		f.offsetPlus = clampInt(f.offsetPlus+1, 100, 150)
	case "SB-":
		f.offsetPlus = clampInt(f.offsetPlus-1, 100, 150)
	case "SD+":
		f.offsetMinus = clampInt(f.offsetMinus+1, 50, 100)
	case "SD-":
		f.offsetMinus = clampInt(f.offsetMinus-1, 50, 100)
	}
}

func boolBit(b bool) int {
	if b {
		return 1
	}
	return 0
}

func argFloat(fields []string) (float64, bool) {
	if len(fields) != 2 {
		return 0, false
	}
	v, err := strconv.ParseFloat(fields[1], 64)
	return v, err == nil
}

func (f *fakePSP) reply(payload string) {
	// A response format observed on the unit: CR CR LF.
	f.tx = append(f.tx, payload...)
	f.tx = append(f.tx, '\r', '\r', '\n')
}

// flagBits renders the six status digits using the hardware-verified
// convention for both L and F: f1 0=off, 1=on.
func (f *fakePSP) flagBits() string {
	on := byte('0')
	if f.outputOn {
		on = '1'
	}
	out := []byte{on, '0', '0', '0', '0', '0'}
	if f.overtemp {
		out[1] = '1'
	}
	if f.fineStep {
		out[2] = '1'
	}
	if f.wheelUnlocked {
		out[3] = '1'
	}
	if f.remote {
		out[4] = '1'
	}
	if f.panelLocked {
		out[5] = '1'
	}
	return string(out)
}

func (f *fakePSP) statusLine() string {
	v := float64(f.voltageReadbackMV()) / 1000
	var b bytes.Buffer
	fmt.Fprintf(&b, "V%05.2fA%05.3fW%05.1fU%02dI%sP%03dF%s",
		v, 0.0, 0.0, f.voltageLimit,
		strconv.FormatFloat(float64(f.currentMA)/1000, 'f', 2, 64),
		f.powerW, f.flagBits())
	return b.String()
}
