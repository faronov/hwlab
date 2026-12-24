package app

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/faronov/hwlab/internal/session"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// 10 MHz sampled at 1.6 ns, starting before the session: the frequency and the
// samples before time zero are both right.
func TestMeasureFractionalPeriod(t *testing.T) {
	a := internalApp(t)
	s, err := session.Create(a.Cfg.SessionsDir, "scope", "test")
	if err != nil {
		t.Fatal(err)
	}
	w, sm, err := s.CreateStream(session.StreamMeta{ID: "analog-ch1", Kind: session.KindAnalog, Alias: "scope", CaptureID: "scope", Channels: []string{"CH1"}, Unit: "V"})
	if err != nil {
		t.Fatal(err)
	}
	const n, dt = 5000, 1.6
	for off := 0; off < 2*n; off += n {
		v := make([]float32, n)
		for i := range v {
			v[i] = float32(math.Sin(2 * math.Pi * 0.01 * float64(off+i) * dt))
		}
		if err := w.WriteAnalog(&session.AnalogChunk{StartNs: -8000 + int64(float64(off)*dt), PeriodNs: 2, ExactNs: dt, Channels: 1, Samples: v}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	s.Update(func(m *session.Meta) {
		m.Captures = []session.CaptureMeta{{ID: "scope", Alias: "scope", Streams: []session.StreamMeta{sm}}}
	})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	rep, err := a.MeasureWaveform(context.Background(), WaveformQuery{Session: "latest"})
	if err != nil {
		t.Fatal(err)
	}
	segs := rep.Streams[0].Segments
	if len(segs) != 1 || segs[0].Samples != 2*n || segs[0].StartNs != -8000 || segs[0].EndNs != 8000 || segs[0].PeriodExactNs != dt {
		t.Fatalf("%+v", segs)
	}
	if f := segs[0].Measurements.FrequencyHz; f == nil || math.Abs(*f-10e6) > 1e3 {
		t.Errorf("frequency %v, want 10 MHz", f)
	}
}

// A plugin's reservations about its data reach the result and the session.
func TestCaptureWarningsAreKept(t *testing.T) {
	a := internalApp(t)
	addStub(t, a, &stub{devs: streaming("a", "b"), stop: func(string, bool) (*pluginv1.StopCaptureResponse, error) {
		return &pluginv1.StopCaptureResponse{Warnings: []string{"not calibrated"}, Clock: &pluginv1.ClockInfo{AssumedDriftPpm: 200}}, nil
	}})
	res, err := a.RunExperiment(context.Background(), twoDevices("a", "b"), false)
	if err != nil || res.Status != session.StatusComplete || !strings.Contains(strings.Join(res.Warnings, "\n"), "power: not calibrated") {
		t.Fatalf("%+v %v", res, err)
	}
	s, err := a.OpenSession(res.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	c := s.Meta().Captures[0]
	if len(c.Warnings) != 1 || c.Clock == nil || c.Clock.AssumedDriftPPM != 200 {
		t.Errorf("session: %+v", c)
	}
}

// The bound measured at the start does not hold for the whole capture.
func TestAssumedDriftWidensTheBounds(t *testing.T) {
	meta := session.Meta{Captures: []session.CaptureMeta{{Alias: "p", StartedNs: 1e9,
		Clock: &session.ClockMeta{ErrorMinNs: -1000, ErrorMinBounded: true, ErrorMaxNs: 1000, ErrorMaxBounded: true, AssumedDriftPPM: 200}}}}
	if b := boundAt(meta, "p", 1e9); b.MinNs != -1000 || b.MaxNs != 1000 {
		t.Errorf("at the start: %+v", b)
	}
	if b := boundAt(meta, "p", 301e9); b.MinNs != -60_001_000 || b.MaxNs != 60_001_000 {
		t.Errorf("after 300 s: %+v", b)
	}
}
