package scpiplugin

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/scpi"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
)

// StreamAnalog is the base stream id of waveform events. Each channel uses its
// own stream (analog-ch1, analog-ch2, ...) so that sequential transfers are not
// merged into one signal.
const StreamAnalog = "analog"

func analogStreamID(ch int) string { return fmt.Sprintf("%s-ch%d", StreamAnalog, ch) }

const (
	pollEvery      = 50 * time.Millisecond
	maxChunk       = 50_000 // samples per analog event
	defaultTrigger = 10 * time.Second
	emitTimeout    = 5 * time.Second
	// restoreTimeout bounds how long the deferred acquisition-mode restore
	// waits for the operation lock when the capture context is already done.
	restoreTimeout = 10 * time.Second
)

// capSettings are the capture-level settings.
type capSettings struct {
	channels     []int
	trigger      string // "none" reads what the instrument holds; "single" arms and waits
	trigWait     time.Duration
	screenshot   bool
	waveform     bool
	acquireMode  string // "" leaves the instrument's mode alone; "sample" or "average"
	averageCount int    // 0 uses the profile default (16) in average mode
}

func parseCapture(cfg map[string]any, nch int) (capSettings, error) {
	cs := capSettings{channels: []int{1}, trigger: "none", trigWait: defaultTrigger, waveform: true}
	if err := checkKeys(cfg); err != nil {
		return cs, err
	}
	if v, ok := cfg["channels"]; ok {
		cs.channels = nil
		list, isList := v.([]any)
		if !isList {
			list = []any{v}
		}
		seen := map[int]bool{}
		for _, e := range list {
			f, isNum := e.(float64)
			if !isNum || f != math.Trunc(f) || f < 1 || int(f) > nch {
				return cs, fmt.Errorf("channels: %v is not a channel number 1..%d", e, nch)
			}
			if !seen[int(f)] {
				seen[int(f)] = true
				cs.channels = append(cs.channels, int(f))
			}
		}
		if len(cs.channels) == 0 {
			return cs, errors.New("channels is empty")
		}
	}
	if s, err := optString(cfg, "trigger"); err != nil {
		return cs, err
	} else if s != "" {
		if s != "none" && s != "single" {
			return cs, fmt.Errorf("trigger %q: want none (read the instrument's current memory) or single (arm and wait for a trigger)", s)
		}
		cs.trigger = s
	}
	if v, ok, err := optNumber(cfg, "trigger_timeout_s"); err != nil {
		return cs, err
	} else if ok {
		if v <= 0 || v > 3600 {
			return cs, fmt.Errorf("trigger_timeout_s %v: want 0..3600", v)
		}
		cs.trigWait = time.Duration(v * float64(time.Second))
	}
	if b, err := optBool(cfg, "screenshot"); err != nil {
		return cs, err
	} else if b != nil {
		cs.screenshot = *b
	}
	if b, err := optBool(cfg, "waveform"); err != nil {
		return cs, err
	} else if b != nil {
		cs.waveform = *b
	}
	if m, err := optString(cfg, "acquire_mode"); err != nil {
		return cs, err
	} else if m != "" {
		if m != "sample" && m != "average" {
			return cs, fmt.Errorf("acquire_mode %q: want sample or average", m)
		}
		cs.acquireMode = m
	}
	if v, ok, err := optNumber(cfg, "average_count"); err != nil {
		return cs, err
	} else if ok {
		if cs.acquireMode != "average" {
			return cs, errors.New("average_count needs acquire_mode: average")
		}
		if v != math.Trunc(v) || v < 2 || v > 512 {
			return cs, fmt.Errorf("average_count %v: want an integer 2..512", v)
		}
		if n := int(v); n&(n-1) != 0 {
			return cs, fmt.Errorf("average_count %v: want a power of two", v)
		}
		cs.averageCount = int(v)
	}
	if !cs.waveform && !cs.screenshot {
		return cs, errors.New("nothing to capture: waveform and screenshot are both off")
	}
	return cs, nil
}

// PrepareConfig implements pluginsdk.ConfigPreparer: a capture that arms the
// instrument needs the confirmation that Oscilloscope.acquire needs.
func (p *Plugin) PrepareConfig(_ context.Context, id string, cfg map[string]any, use pluginv1.ConfigUse) (*pluginsdk.PreparedConfig, error) {
	out := &pluginsdk.PreparedConfig{Config: cfg}
	if t, _ := cfg["trigger"].(string); t != "single" || use != pluginv1.ConfigUse_CONFIG_USE_CAPTURE {
		return out, nil
	}
	e, err := p.find(id)
	if err != nil {
		return nil, err
	}
	if e.Fake == nil {
		out.Dangers = append(out.Dangers, &pluginv1.ConfigDanger{Key: "trigger", Description: "ends the running acquisition of the instrument and arms it for a single trigger"})
	}
	return out, nil
}

// capture is one acquire-and-export run: the instrument is armed (optionally),
// each channel's waveform is transferred, and the result becomes analog events
// plus CSV artifacts. Like Saleae it is capture/export oriented, not a live
// stream.
type capture struct {
	dev     *device
	release func()
	req     pluginsdk.CaptureRequest
	cs      capSettings
	sink    *pluginsdk.Sink
	synth   bool
	done    chan struct{}

	mu        sync.Mutex
	err       error
	artifacts []*pluginv1.ArtifactRef
	events    uint64
	samples   uint64
	refMode   string
}

func (c *capture) fail(err error) {
	c.mu.Lock()
	c.err = errors.Join(c.err, err)
	c.mu.Unlock()
}

// StartCapture implements pluginsdk.Plugin.
func (p *Plugin) StartCapture(ctx context.Context, req pluginsdk.CaptureRequest, sink *pluginsdk.Sink) (pluginsdk.Capture, *pluginsdk.CaptureStart, error) {
	d, release, err := p.lease(ctx, req.DeviceID, req.Config)
	if err != nil {
		return nil, nil, err
	}
	fail := func(e error) (pluginsdk.Capture, *pluginsdk.CaptureStart, error) {
		release()
		return nil, nil, e
	}
	if d.scope.P.Scopeless() {
		return fail(status.Errorf(codes.FailedPrecondition, "%s has no oscilloscope profile (%s): captures need a rigol, siglent or tektronix profile", req.DeviceID, d.scope.P.ID))
	}
	cs, err := parseCapture(req.Config, d.scope.Channels)
	if err != nil {
		return fail(argErr(err))
	}
	if req.ArtifactDir != "" {
		if err := os.MkdirAll(req.ArtifactDir, 0o755); err != nil {
			return fail(status.Error(codes.Internal, err.Error()))
		}
	} else {
		return fail(status.Error(codes.FailedPrecondition, "a capture needs an artifact directory"))
	}
	d.mu.Lock()
	if d.cap != nil {
		d.mu.Unlock()
		return fail(status.Errorf(codes.FailedPrecondition, "%s already has a running capture", req.DeviceID))
	}
	c := &capture{dev: d, release: release, req: req, cs: cs, sink: sink, synth: d.entry.Fake != nil, done: make(chan struct{})}
	d.cap = c
	d.mu.Unlock()

	go c.run(ctx)

	attrs := map[string]string{"profile": d.scope.P.ID, "profile_validated": fmt.Sprint(d.scope.P.Validated && !c.synth), "unit": "V"}
	if d.scope.P.WaveformBits != 0 {
		attrs["waveform_bits"] = fmt.Sprint(d.scope.P.WaveformBits)
	}
	if c.synth {
		attrs["synthetic"] = "true"
	}
	streams := []*pluginv1.StreamInfo{}
	if cs.waveform {
		for _, ch := range cs.channels {
			attrsForChannel := map[string]string{}
			for k, v := range attrs {
				attrsForChannel[k] = v
			}
			attrsForChannel["channel"] = fmt.Sprintf("CH%d", ch)
			streams = append(streams, &pluginv1.StreamInfo{StreamId: analogStreamID(ch), Kind: "analog", Attributes: attrsForChannel})
		}
	}
	return c, &pluginsdk.CaptureStart{Streams: streams}, nil
}

func (c *capture) run(ctx context.Context) {
	defer close(c.done)
	defer func() {
		c.dev.mu.Lock()
		if c.dev.cap == c {
			c.dev.cap = nil
		}
		c.dev.mu.Unlock()
		c.release()
	}()
	sc := c.dev.scope
	ref := c.req.Clock.Now()
	c.refMode = "read"
	if c.cs.acquireMode != "" {
		var (
			origRaw    string
			restoreAvg int
			haveOrig   bool
		)
		err := c.withOp(ctx, func() error {
			_, raw, origAvg, err := sc.Acquisition()
			if err != nil {
				return fmt.Errorf("acquisition: %w", err)
			}
			if !scpi.ValidSCPIKeyword(raw) {
				return fmt.Errorf("acquisition: the scope's current mode %q cannot be restored; leave acquire_mode unset", raw)
			}
			origRaw, haveOrig = raw, true
			if c.cs.acquireMode == "average" {
				restoreAvg = origAvg
			}
			if err := sc.SetAcquisition(c.cs.acquireMode, c.cs.averageCount); err != nil {
				return fmt.Errorf("acquisition: %w", err)
			}
			return nil
		})
		if haveOrig {
			defer func() {
				// The capture context may already be cancelled; restoring the
				// mode still runs, with a bounded wait for the operation lock.
				rctx, cancel := context.WithTimeout(context.Background(), restoreTimeout)
				defer cancel()
				if err := c.withOp(rctx, func() error {
					return sc.SetAcquisitionRaw(origRaw, restoreAvg)
				}); err != nil {
					c.fail(fmt.Errorf("restore acquisition mode %q: %w", origRaw, err))
				}
			}()
		}
		if err != nil {
			c.fail(err)
			return
		}
	}
	if c.cs.trigger == "single" {
		wasRunning := false
		if err := c.withOp(ctx, func() error {
			if st, _, err := sc.TriggerState(); err != nil {
				return err
			} else if st != "stopped" && st != "unknown" {
				wasRunning = true
			}
			_, err := sc.Acquire("single")
			return err
		}); err != nil {
			c.fail(fmt.Errorf("arm: %w", err))
			c.disarm(wasRunning)
			return
		}
		if _, triggerAt, sawTrigger, err := c.waitDone(ctx, c.cs.trigWait, pollEvery); err != nil {
			c.fail(err)
			c.disarm(wasRunning)
			return
		} else if sawTrigger {
			ref = triggerAt
			c.refMode = "trigger"
		} else {
			// The trigger state was never observed as triggered (for example
			// a fast acquisition that was already stopped at the first poll):
			// completion time is the best available anchor, and the clock note
			// must say so rather than claiming a trigger-state time.
			ref = c.req.Clock.Now()
			c.refMode = "trigger-completion"
		}
	}
	if c.cs.waveform {
		for _, ch := range c.cs.channels {
			if ctx.Err() != nil {
				return
			}
			if err := c.oneChannel(ctx, ch, ref); err != nil {
				c.fail(fmt.Errorf("channel %d: %w", ch, err))
				return
			}
		}
	}
	if c.cs.screenshot && ctx.Err() == nil {
		if err := c.shot(ctx); err != nil {
			c.fail(fmt.Errorf("screenshot: %w", err))
		}
	}
}

// disarm ends an acquisition that did not complete, so that the instrument does
// not go on waiting for a trigger, and lets one that was running before run on.
func (c *capture) disarm(wasRunning bool) {
	ctx, cancel := context.WithTimeout(context.Background(), restoreTimeout)
	defer cancel()
	if err := c.withOp(ctx, func() error {
		if _, err := c.dev.scope.Acquire("stop"); err != nil || !wasRunning {
			return err
		}
		_, err := c.dev.scope.Acquire("run")
		return err
	}); err != nil {
		c.fail(fmt.Errorf("the instrument may still wait for a trigger, stopping it failed: %w", err))
	}
}

// withOp runs f under the device operation lock, waiting for it or ctx.
func (c *capture) withOp(ctx context.Context, f func() error) error {
	if err := c.dev.op.Lock(ctx); err != nil {
		return err
	}
	defer c.dev.op.Unlock()
	return f()
}

// waitDone polls the acquisition status, holding the operation lock only for
// each poll and releasing it between polls, so an invoke (acquire stop/force,
// or a step that produces the trigger) can run while the capture waits.
// Waiting for the lock respects ctx. It returns the last state, the session
// time when "triggered" was first seen and whether it was seen at all; that
// time is the event anchor, not the later completion time.
func (c *capture) waitDone(ctx context.Context, timeout, poll time.Duration) (state string, triggeredAt int64, sawTrigger bool, err error) {
	deadline := time.Now().Add(timeout)
	last := "unknown"
	for {
		var (
			st   string
			done bool
		)
		lerr := c.withOp(ctx, func() error {
			var err error
			st, _, err = c.dev.scope.TriggerState()
			if err != nil {
				return err
			}
			if st == "triggered" && !sawTrigger {
				triggeredAt = c.req.Clock.Now()
				sawTrigger = true
			}
			done, err = c.dev.scope.AcquisitionDone(st)
			return err
		})
		if lerr != nil {
			return last, triggeredAt, sawTrigger, lerr
		}
		last = st
		if done {
			return st, triggeredAt, sawTrigger, nil
		}
		if time.Now().After(deadline) {
			return st, triggeredAt, sawTrigger, fmt.Errorf("acquisition did not complete within %s (state %s): check the trigger source, level, sweep and acquisition mode", timeout, st)
		}
		select {
		case <-ctx.Done():
			return st, triggeredAt, sawTrigger, ctx.Err()
		case <-time.After(poll):
		}
	}
}

func (c *capture) oneChannel(ctx context.Context, ch int, ref int64) error {
	var w *scpi.Waveform
	if err := c.withOp(ctx, func() error {
		var err error
		w, err = c.dev.scope.Waveform(ch)
		return err
	}); err != nil {
		return err
	}
	if err := c.emitWaveform(ctx, ch, w, ref); err != nil {
		return err
	}
	return c.writeCSV(ch, w)
}

// emitWaveform turns a transferred trace into analog events. ref is the session
// time of the instrument's time reference.
func (c *capture) emitWaveform(ctx context.Context, ch int, w *scpi.Waveform, ref int64) error {
	period := pluginsdk.PeriodOf(w.DT)
	if !period.Valid() {
		return fmt.Errorf("the instrument reports a sample period of %g s", w.DT)
	}
	name := fmt.Sprintf("CH%d", ch)
	// Negative when the samples before the trigger reach back beyond the start
	// of the session.
	first := ref + int64(math.Round(w.T0*1e9))
	for off := 0; off < len(w.Volts); off += maxChunk {
		end := off + maxChunk
		if end > len(w.Volts) {
			end = len(w.Volts)
		}
		ev := &pluginv1.Event{TimestampNs: first + period.Offset(off), StreamId: analogStreamID(ch),
			Payload: &pluginv1.Event_Analog{Analog: &pluginv1.AnalogBatch{
				SamplePeriodNs: period.Ns, SamplePeriodExactNs: period.ExactNs, Channels: []string{name}, Unit: "V", Samples: w.Volts[off:end]}}}
		ectx, cancel := context.WithTimeout(ctx, emitTimeout)
		err := c.sink.Emit(ectx, ev)
		cancel()
		if err != nil {
			return fmt.Errorf("emit: %w", err)
		}
		c.mu.Lock()
		c.events++
		c.mu.Unlock()
	}
	c.mu.Lock()
	c.samples += uint64(len(w.Volts))
	c.mu.Unlock()
	return nil
}

func (c *capture) writeCSV(ch int, w *scpi.Waveform) error {
	path := filepath.Join(c.req.ArtifactDir, fmt.Sprintf("waveform-ch%d.csv", ch))
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := w.WriteCSV(f); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	meta := map[string]string{"channel": fmt.Sprint(ch), "source": w.Source, "samples": fmt.Sprint(len(w.Volts)), "dt_s": fmt.Sprint(w.DT),
		"t0_s": fmt.Sprint(w.T0), "profile": c.dev.scope.P.ID, "profile_validated": fmt.Sprint(c.dev.scope.P.Validated && !c.synth), "unit": "V"}
	if w.Note != "" {
		meta["note"] = w.Note
	}
	if c.synth {
		meta["synthetic"] = "true"
	}
	c.mu.Lock()
	c.artifacts = append(c.artifacts, &pluginv1.ArtifactRef{Name: filepath.Base(path), Kind: "csv", MimeType: "text/csv", Path: path, Metadata: meta})
	c.mu.Unlock()
	return nil
}

func (c *capture) shot(ctx context.Context) error {
	var (
		img  []byte
		mime string
	)
	if err := c.withOp(ctx, func() error {
		var err error
		img, mime, err = c.dev.scope.Screenshot()
		return err
	}); err != nil {
		return err
	}
	ext := map[string]string{"image/png": ".png", "image/bmp": ".bmp", "image/jpeg": ".jpg"}[mime]
	if ext == "" {
		ext = ".bin"
	}
	path := filepath.Join(c.req.ArtifactDir, "screenshot"+ext)
	if err := os.WriteFile(path, img, 0o644); err != nil {
		return err
	}
	meta := map[string]string{"profile": c.dev.scope.P.ID, "bytes": fmt.Sprint(len(img))}
	if c.synth {
		meta["synthetic"] = "true"
	}
	c.mu.Lock()
	c.artifacts = append(c.artifacts, &pluginv1.ArtifactRef{Name: filepath.Base(path), Kind: "screenshot", MimeType: mime, Path: path, Metadata: meta})
	c.mu.Unlock()
	return nil
}

// Wait implements pluginsdk.Capture.
func (c *capture) Wait() error {
	<-c.done
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Result implements pluginsdk.Capture.
func (c *capture) Result() *pluginv1.StopCaptureResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	return &pluginv1.StopCaptureResponse{
		Artifacts: c.artifacts,
		Stats:     &pluginv1.CaptureStats{Events: c.events, Samples: c.samples},
		Clock:     c.clockInfo(),
	}
}

// clockInfo is deliberately modest. The instrument reports no timestamp for its
// acquisition, so every event time is a host time plus the trace's own time
// axis. Whether the instrument's time base is accurate was not measured.
func (c *capture) clockInfo() *pluginv1.ClockInfo {
	ci := &pluginv1.ClockInfo{ResolutionNs: 1, ErrorMinNs: 0, ErrorMinBounded: true}
	switch {
	case c.synth:
		ci.Source = "host clock (synthetic instrument: no real acquisition)"
		ci.Note = "SYNTHETIC oscilloscope; times only order the events"
	case c.refMode == "trigger":
		ci.Source = "host clock when the trigger state was first seen, plus the trace time axis (relative to the trigger point)"
		ci.Note = fmt.Sprintf("the trigger state was first seen as triggered at the end of a status poll (%s apart), so the stamp is not early; the trigger fired between the previous status check and this poll, and the instrument's own latency to report it was not measured, so the late-side bound is not claimed. Sample spacing is the instrument's time base, not verified against a reference", pollEvery)
	case c.refMode == "trigger-completion":
		ci.Source = "host clock when the single-sequence completion was first seen, plus the trace time axis (relative to the trigger point)"
		ci.Note = "the trigger state was never observed as triggered (for example the acquisition had already completed at the first status poll), so the event time is anchored at completion, not at the trigger; it is late by the unmeasured acquisition and reporting time. Sample spacing is the instrument's time base, not verified against a reference"
	default:
		ci.Source = "host clock at waveform transfer, plus the trace time axis"
		ci.Note = "the instrument acquired earlier, at an unknown time; the stamp is only an upper bound on the acquisition time. Sample spacing is the instrument's time base, not verified against a reference"
	}
	return ci
}
