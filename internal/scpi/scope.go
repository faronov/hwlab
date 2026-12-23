package scpi

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// MaxChannels is the largest channel count a Scope accepts.
const MaxChannels = 16

// Scope is the oscilloscope semantic layer over an Instrument and a vendor
// Profile. Settings go out as plain SCPI commands; reads return what the
// instrument said, parsed where it is a number.
type Scope struct {
	I        *Instrument
	P        *Profile
	Channels int
}

// NewScope binds a profile; channels <= 0 means 4.
func NewScope(i *Instrument, p *Profile, channels int) *Scope {
	if channels <= 0 {
		channels = 4
	}
	return &Scope{I: i, P: p, Channels: channels}
}

func (s *Scope) ready() error {
	if s.P.Scopeless() {
		return fmt.Errorf("no oscilloscope profile for this instrument (profile %q): use identify/command/query, or set profile: rigol|siglent|tektronix in the device config", s.P.ID)
	}
	return nil
}

func (s *Scope) chanOK(ch int) error {
	if ch < 1 || ch > s.Channels {
		return fmt.Errorf("channel %d out of range 1..%d (set channel_count: N in the device config for other models)", ch, s.Channels)
	}
	return nil
}

// lastValue returns the final whitespace-delimited token of a reply, without
// quotes. Some instruments echo the query header (":CH1:COUPLING AC"), while
// others answer with the bare value.
func lastValue(raw string) string {
	s := strings.TrimSpace(raw)
	if i := strings.LastIndexAny(s, " \t"); i >= 0 {
		s = strings.TrimSpace(s[i+1:])
	}
	return strings.Trim(s, `"`)
}

// reply is one parsed instrument reply.
func reply(raw string) map[string]any {
	m := map[string]any{"raw": raw}
	if f, err := parseFloat(raw); err == nil {
		m["value"] = f
	}
	return m
}

func (s *Scope) ask(q string) (map[string]any, error) {
	raw, err := s.I.Query(q)
	if err != nil {
		return nil, err
	}
	return reply(raw), nil
}

// ChannelState reads one channel's settings. A setting the instrument does not
// answer is reported under "errors" instead of failing the call.
func (s *Scope) ChannelState(ch int) (map[string]any, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.chanOK(ch); err != nil {
		return nil, err
	}
	out := map[string]any{"channel": float64(ch), "source": s.P.Source(ch)}
	errs := map[string]any{}

	if s.P.ChanScale != "" {
		r, err := s.ask(s.P.Chan(ch) + s.P.ChanScale + "?")
		if err != nil {
			errs["scale_v_per_div"] = err.Error()
		} else if v, ok := r["value"]; ok {
			out["scale_v_per_div"] = v
		} else {
			out["scale_v_per_div"] = r["raw"]
		}
	}
	if s.P.ChanOffset != "" {
		r, err := s.ask(s.P.Chan(ch) + s.P.ChanOffset + "?")
		if err != nil {
			errs["offset_v"] = err.Error()
		} else if v, ok := r["value"]; ok {
			out["offset_v"] = v
		} else {
			out["offset_v"] = r["raw"]
		}
	}
	if s.P.ChanCoupling != "" {
		r, err := s.ask(s.P.Chan(ch) + s.P.ChanCoupling + "?")
		if err != nil {
			errs["coupling"] = err.Error()
		} else {
			out["coupling"] = lastValue(fmt.Sprint(r["raw"]))
		}
	}
	if s.P.ChanEnable != "" || s.P.EnableQuery != nil {
		r, err := s.ask(s.enableQuery(ch))
		if err != nil {
			errs["enabled"] = err.Error()
		} else {
			raw := fmt.Sprint(r["raw"])
			enabled := false
			if n, err := parseFloat(raw); err == nil {
				enabled = n != 0
			} else {
				enabled = strings.EqualFold(lastValue(raw), "ON")
			}
			out["enabled"] = enabled
		}
	}
	if s.P.ChanProbe != "" {
		r, err := s.ask(s.P.Chan(ch) + s.P.ChanProbe + "?")
		switch {
		case err != nil:
			errs["probe_ratio"] = err.Error()
		default:
			v, ok := r["value"].(float64)
			if ok && s.P.ProbeGain {
				if v == 0 {
					errs["probe_ratio"] = "probe gain is zero"
				} else {
					out["probe_ratio"] = 1 / v
				}
			} else if ok {
				out["probe_ratio"] = v
			} else {
				out["probe_ratio"] = r["raw"]
			}
		}
	}
	if len(errs) > 0 {
		out["errors"] = errs
	}
	return out, nil
}

// enableQuery and enableCommand hide the two channel-enable command shapes.
func (s *Scope) enableQuery(ch int) string {
	if s.P.EnableQuery != nil {
		return s.P.EnableQuery(ch)
	}
	return s.P.Chan(ch) + s.P.ChanEnable + "?"
}

func (s *Scope) enableCommand(ch int, on bool) string {
	if s.P.EnableCmd != nil {
		return s.P.EnableCmd(ch, on)
	}
	v := "OFF"
	if on {
		v = "ON"
	}
	return s.P.Chan(ch) + s.P.ChanEnable + " " + v
}

// ChannelSettings are the values ConfigureChannel may change; nil leaves a
// setting alone. Impedance is deliberately absent.
type ChannelSettings struct {
	Scale, Offset, Probe *float64
	Coupling             string // dc, ac, gnd
	Enabled              *bool
}

// ConfigureChannel applies settings and returns the commands it sent.
func (s *Scope) ConfigureChannel(ch int, cs ChannelSettings) ([]string, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.chanOK(ch); err != nil {
		return nil, err
	}
	var cmds []string
	base := s.P.Chan(ch)
	// Probe first: changing the probe gain rescales the channel's volts per
	// division (the scale is a probe-tip quantity), so a scale sent before the
	// probe would not be the final scale the caller asked for.
	if cs.Probe != nil {
		if err := finite("probe", *cs.Probe); err != nil {
			return nil, err
		}
		if *cs.Probe <= 0 {
			return nil, errors.New("probe ratio must be > 0")
		}
		if s.P.ChanProbe == "" {
			return nil, errors.New("probe ratio is not supported by this profile")
		}
		v := *cs.Probe
		if s.P.ProbeGain {
			v = 1 / v
		}
		cmds = append(cmds, base+s.P.ChanProbe+" "+num(v))
	}
	if cs.Scale != nil {
		if err := finite("scale", *cs.Scale); err != nil {
			return nil, err
		}
		if *cs.Scale <= 0 {
			return nil, errors.New("scale must be > 0 volts per division")
		}
		cmds = append(cmds, base+s.P.ChanScale+" "+num(*cs.Scale))
	}
	if cs.Offset != nil {
		if err := finite("offset", *cs.Offset); err != nil {
			return nil, err
		}
		cmds = append(cmds, base+s.P.ChanOffset+" "+num(*cs.Offset))
	}
	if cs.Coupling != "" {
		c := strings.ToUpper(cs.Coupling)
		if c != "DC" && c != "AC" && c != "GND" {
			return nil, fmt.Errorf("coupling %q: want dc, ac or gnd", cs.Coupling)
		}
		cmds = append(cmds, base+s.P.ChanCoupling+" "+c)
	}
	if cs.Enabled != nil {
		cmds = append(cmds, s.enableCommand(ch, *cs.Enabled))
	}
	if len(cmds) == 0 {
		return nil, errors.New("nothing to configure: give scale, offset, probe, coupling or enabled")
	}
	return cmds, s.send(cmds)
}

func (s *Scope) send(cmds []string) error {
	for _, c := range cmds {
		if err := s.I.Command(c); err != nil {
			return fmt.Errorf("%s: %w", c, err)
		}
	}
	return nil
}

// Timebase reads the horizontal settings.
func (s *Scope) Timebase() (map[string]any, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	out := map[string]any{}
	for name, node := range map[string]string{"scale_s_per_div": s.P.TimebaseScale, "offset_s": s.P.TimebaseOffset} {
		r, err := s.ask(node + "?")
		if err != nil {
			return nil, err
		}
		if v, ok := r["value"]; ok {
			out[name] = v
		} else {
			out[name] = r["raw"]
		}
	}
	return out, nil
}

// SetTimebase sets the horizontal scale and/or offset.
func (s *Scope) SetTimebase(scale, offset *float64) ([]string, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	var cmds []string
	if scale != nil {
		if err := finite("scale", *scale); err != nil {
			return nil, err
		}
		if *scale <= 0 {
			return nil, errors.New("timebase scale must be > 0 seconds per division")
		}
		cmds = append(cmds, s.P.TimebaseScale+" "+num(*scale))
	}
	if offset != nil {
		if err := finite("offset", *offset); err != nil {
			return nil, err
		}
		// The offset only moves the window with the delayed timebase on.
		if s.P.DelayMode != "" {
			cmds = append(cmds, s.P.DelayMode+" 1")
		}
		cmds = append(cmds, s.P.TimebaseOffset+" "+num(*offset))
	}
	if len(cmds) == 0 {
		return nil, errors.New("nothing to set: give scale and/or offset")
	}
	return cmds, s.send(cmds)
}

// shortForm is the upper-case letters of a SCPI mnemonic: "POSitive" -> "POS".
func shortForm(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r >= 'A' && r <= 'Z' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// normalise maps a vendor reply back to the semantic name using the short or
// long form of each vendor value.
func normalise(reply string, vendor map[string]string) string {
	up := strings.ToUpper(strings.TrimSpace(reply))
	for sem, v := range vendor {
		if up == strings.ToUpper(v) || up == shortForm(v) {
			return sem
		}
	}
	return strings.ToLower(reply)
}

func sortedKeys(m map[string]string) []string {
	k := make([]string, 0, len(m))
	for s := range m {
		k = append(k, s)
	}
	sort.Strings(k)
	return k
}

// Trigger reads the edge-trigger settings.
func (s *Scope) Trigger() (map[string]any, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	out := map[string]any{}
	src, err := s.I.Query(s.P.TrigSource + "?")
	if err != nil {
		return nil, err
	}
	out["source"] = lastValue(src)
	slope, err := s.I.Query(s.P.TrigSlope + "?")
	if err != nil {
		return nil, err
	}
	out["slope"] = normalise(lastValue(slope), s.P.Slopes)
	lvl, err := s.ask(s.P.TrigLevel + "?")
	if err != nil {
		return nil, err
	}
	if v, ok := lvl["value"]; ok {
		out["level_v"] = v
	} else {
		out["level_v"] = lvl["raw"]
	}
	sweep, err := s.I.Query(s.P.TrigSweep + "?")
	if err != nil {
		return nil, err
	}
	out["sweep"] = normalise(lastValue(sweep), s.P.Sweeps)
	return out, nil
}

// TriggerSettings are the edge-trigger values SetTrigger may change.
type TriggerSettings struct {
	Channel int // 0 leaves the source alone
	Slope   string
	Level   *float64
	Sweep   string
}

// SetTrigger applies edge-trigger settings.
func (s *Scope) SetTrigger(ts TriggerSettings) ([]string, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	var cmds []string
	if ts.Channel != 0 {
		if err := s.chanOK(ts.Channel); err != nil {
			return nil, err
		}
		cmds = append(cmds, s.P.TrigSource+" "+s.P.Source(ts.Channel))
	}
	if ts.Slope != "" {
		v, ok := s.P.Slopes[strings.ToLower(ts.Slope)]
		if !ok {
			return nil, fmt.Errorf("slope %q: want one of %s", ts.Slope, strings.Join(sortedKeys(s.P.Slopes), ", "))
		}
		cmds = append(cmds, s.P.TrigSlope+" "+v)
	}
	if ts.Level != nil {
		if err := finite("level", *ts.Level); err != nil {
			return nil, err
		}
		cmds = append(cmds, s.P.TrigLevel+" "+num(*ts.Level))
	}
	if ts.Sweep != "" {
		v, ok := s.P.Sweeps[strings.ToLower(ts.Sweep)]
		if !ok {
			return nil, fmt.Errorf("sweep %q: want one of %s", ts.Sweep, strings.Join(sortedKeys(s.P.Sweeps), ", "))
		}
		cmds = append(cmds, s.P.TrigSweep+" "+v)
	}
	if len(cmds) == 0 {
		return nil, errors.New("nothing to set: give channel, slope, level or sweep")
	}
	return cmds, s.send(cmds)
}

// Acquire runs one acquisition control: run, stop, single or force.
func (s *Scope) Acquire(action string) (string, error) {
	if err := s.ready(); err != nil {
		return "", err
	}
	var cmd string
	switch strings.ToLower(action) {
	case "run":
		cmd = s.P.Run
	case "stop":
		cmd = s.P.Stop
	case "single":
		cmd = s.P.Single
	case "force":
		cmd = s.P.Force
	default:
		return "", fmt.Errorf("action %q: want run, stop, single or force", action)
	}
	return cmd, s.I.Command(cmd)
}

// TriggerState reads the acquisition state, normalised to triggered, waiting,
// running, auto or stopped ("unknown" for a reply the profile does not know).
func (s *Scope) TriggerState() (state, raw string, err error) {
	if err := s.ready(); err != nil {
		return "", "", err
	}
	raw, err = s.I.Query(s.P.TrigStatus)
	if err != nil {
		return "", "", err
	}
	raw = lastValue(raw)
	if st, ok := s.P.TrigStates[strings.ToUpper(raw)]; ok {
		return st, raw, nil
	}
	return "unknown", raw, nil
}

// AcquisitionDone reports whether the acquisition is complete for the given
// normalised trigger state. A profile completion query (Tektronix
// ACQuire:STATE?) is authoritative when present.
func (s *Scope) AcquisitionDone(state string) (bool, error) {
	if err := s.ready(); err != nil {
		return false, err
	}
	done := state == "triggered" || state == "stopped"
	if s.P.AcquireDone != "" {
		raw, err := s.I.Query(s.P.AcquireDone)
		if err != nil {
			return false, err
		}
		done = s.P.AcquireDoneOK(raw)
	}
	return done, nil
}

// PollDone performs one acquisition-status check: it returns the normalised
// trigger state and whether the acquisition is complete. A profile completion
// query (Tektronix ACQuire:STATE?) is authoritative when present.
func (s *Scope) PollDone() (state string, done bool, err error) {
	st, _, err := s.TriggerState()
	if err != nil {
		return "", false, err
	}
	done, err = s.AcquisitionDone(st)
	if err != nil {
		return st, false, err
	}
	return st, done, nil
}

// WaitDone polls until the acquisition has completed. Without a profile
// completion query, a triggered or stopped trigger state counts as done. With
// one (Tektronix), that query is authoritative: TRIGger:STATE? can report
// TRIGgered while the post-trigger record is still being acquired.
func (s *Scope) WaitDone(ctx context.Context, timeout, poll time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	last := "unknown"
	for {
		st, done, err := s.PollDone()
		if err != nil {
			return last, err
		}
		last = st
		if done {
			return st, nil
		}
		if time.Now().After(deadline) {
			return st, fmt.Errorf("acquisition did not complete within %s (state %s): check the trigger source, level, sweep and acquisition mode", timeout, st)
		}
		select {
		case <-ctx.Done():
			return st, ctx.Err()
		case <-time.After(poll):
		}
	}
}

// ErrorQueue reads the profile's error or event queue; code 0 means empty.
// It is profile-agnostic: raw SCPI instruments have an error queue even though
// they have no oscilloscope semantics, so this skips the scope readiness check.
func (s *Scope) ErrorQueue() (int, string, error) {
	if s.P == nil {
		return 0, "", errors.New("no profile")
	}
	return s.I.ErrorQueueOf(s.P.ErrorPre, s.P.ErrorQuery, s.P.ErrorOK)
}

// Acquisition reads the acquisition mode, the raw vendor keyword and the
// average count. mode is "sample" or "average" for the modes the profile
// models, otherwise the lower-cased reply; raw is the keyword as reported,
// which SetAcquisitionRaw writes back.
func (s *Scope) Acquisition() (mode, raw string, average int, err error) {
	sp := s.P.Acquire
	if sp == nil {
		return "", "", 0, errors.New("acquisition mode is not supported by this profile")
	}
	if err := s.ready(); err != nil {
		return "", "", 0, err
	}
	replyRaw, err := s.I.Query(sp.ModeQuery)
	if err != nil {
		return "", "", 0, err
	}
	raw = lastValue(replyRaw)
	reply := strings.ToUpper(raw)
	mode = strings.ToLower(reply)
	for k, v := range sp.Modes {
		if reply == strings.ToUpper(v) {
			mode = k
		}
	}
	if sp.AverageQuery != "" {
		avgRaw, err := s.I.Query(sp.AverageQuery)
		if err != nil {
			return "", "", 0, err
		}
		if n, err := strconv.Atoi(lastValue(avgRaw)); err == nil {
			average = n
		}
	}
	return mode, raw, average, nil
}

// ValidSCPIKeyword reports whether s is a single SCPI keyword token (ASCII
// letters, digits or underscore only), safe to echo back to an instrument as
// an acquisition mode.
func ValidSCPIKeyword(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			continue
		}
		return false
	}
	return true
}

// SetAcquisitionRaw writes the raw vendor mode keyword back and, when
// average > 0, the average count. It restores modes the profile does not
// model (for example a future PEAK mode) that SetAcquisition cannot name.
func (s *Scope) SetAcquisitionRaw(raw string, average int) error {
	sp := s.P.Acquire
	if sp == nil {
		return errors.New("acquisition mode is not supported by this profile")
	}
	if err := s.ready(); err != nil {
		return err
	}
	if !ValidSCPIKeyword(raw) {
		return fmt.Errorf("acquisition mode keyword %q is not a single printable token", raw)
	}
	cmds := []string{sp.ModeCmd + " " + raw}
	if average > 0 {
		if sp.AverageCmd == "" {
			return errors.New("average count is not supported by this profile")
		}
		cmds = append(cmds, sp.AverageCmd+" "+strconv.Itoa(average))
	}
	return s.send(cmds)
}

// SetAcquisition selects sample or average acquisition. In average mode the
// count is set too, using 16 when average is 0, and must be a power of two in
// the profile's range.
func (s *Scope) SetAcquisition(mode string, average int) error {
	sp := s.P.Acquire
	if sp == nil {
		return errors.New("acquisition mode is not supported by this profile")
	}
	if err := s.ready(); err != nil {
		return err
	}
	key := strings.ToLower(mode)
	vendor, ok := sp.Modes[key]
	if !ok {
		return fmt.Errorf("acquire mode %q: want sample or average", mode)
	}
	cmds := []string{sp.ModeCmd + " " + vendor}
	if key == "average" {
		if average == 0 {
			average = 16
		}
		if average < sp.MinAverage || average > sp.MaxAverage {
			return fmt.Errorf("average_count %d: want %d..%d", average, sp.MinAverage, sp.MaxAverage)
		}
		if average&(average-1) != 0 {
			return fmt.Errorf("average_count %d: want a power of two", average)
		}
		cmds = append(cmds, sp.AverageCmd+" "+strconv.Itoa(average))
	} else if average != 0 {
		return errors.New("average_count needs average mode")
	}
	return s.send(cmds)
}

// MeasureNames lists the normalised measurement names of the profile.
func (s *Scope) MeasureNames() []string { return sortedKeys(s.P.Measures) }

// Measure reads one built-in measurement of a channel.
func (s *Scope) Measure(item string, ch int) (map[string]any, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.chanOK(ch); err != nil {
		return nil, err
	}
	v, ok := s.P.Measures[strings.ToLower(item)]
	if !ok {
		return nil, fmt.Errorf("measurement %q: want one of %s", item, strings.Join(s.MeasureNames(), ", "))
	}
	r, err := s.ask(s.P.MeasureQuery(v, s.P.Source(ch)))
	if err != nil {
		return nil, err
	}
	out := map[string]any{"item": strings.ToLower(item), "channel": float64(ch), "raw": lastValue(fmt.Sprint(r["raw"]))}
	if f, ok := r["value"].(float64); ok {
		// Instruments answer 9.9E37 for "no valid measurement".
		if math.Abs(f) >= 9e37 {
			out["valid"] = false
		} else {
			out["valid"] = true
			out["value"] = f
		}
	} else {
		out["valid"] = false
	}
	return out, nil
}

// Waveform transfers one channel.
// Waveform reads the whole record of one channel.
func (s *Scope) Waveform(ch int) (*Waveform, error) {
	return s.WaveformLimited(ch, 0)
}

// WaveformLimited reads at most maxPoints of the channel's record when the
// profile supports a point limit (Tektronix); maxPoints <= 0 reads the whole
// record. The timestamp origin and sample interval are unchanged; a truncated
// waveform carries a Note.
func (s *Scope) WaveformLimited(ch int, maxPoints int) (*Waveform, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.chanOK(ch); err != nil {
		return nil, err
	}
	p := s.P
	if maxPoints > 0 {
		cp := *s.P
		cp.WaveformLimit = maxPoints
		p = &cp
	}
	return p.Waveform(s.I, p, ch)
}

// Screenshot transfers the screen image.
func (s *Scope) Screenshot() ([]byte, string, error) {
	if err := s.ready(); err != nil {
		return nil, "", err
	}
	return s.P.Screenshot(s.I)
}
