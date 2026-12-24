package app

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/faronov/hwlab/internal/capture"
	"github.com/faronov/hwlab/internal/plot"
	"github.com/faronov/hwlab/internal/session"
	"github.com/faronov/hwlab/internal/timeline"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

func TestOnlyAMatchingAckIsAnAnswer(t *testing.T) {
	pk := func(at int64, hex, source string, channel uint32) timeline.Event {
		return timeline.Event{TimestampNs: at, SourceID: source, Data: map[string]any{"hex": hex, "channel": channel}}
	}
	data := pk(0, "6188bb0000", "a", 15)
	for name, c := range map[string]struct {
		data, ack timeline.Event
		want      string
	}{
		"its ack":          {data, pk(1_000_000, "0200bb", "a", 15), ""},
		"other sequence":   {data, pk(1_000_000, "0200bc", "a", 15), "sequence number 188"},
		"none requested":   {pk(0, "4188bb0000", "a", 15), pk(1_000_000, "0200bb", "a", 15), "does not ask"},
		"other channel":    {data, pk(1_000_000, "0200bb", "a", 20), "channel"},
		"other receiver":   {data, pk(1_000_000, "0200bb", "b", 15), "receiver"},
		"much later":       {data, pk(20_000_000, "0200bb", "a", 15), "late"},
		"payload withheld": {data, pk(1_000_000, "", "a", 15), "cannot be compared"},
	} {
		if got := notItsAck(c.data, c.ack); c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// With the timestamps of the device the delta of two frames is exact to its
// timer, wherever the mapping to session time put them.
func TestSameReceiverUsesItsTimer(t *testing.T) {
	ev := func(at int64, us string) *timeline.Event {
		return &timeline.Event{TimestampNs: at, SourceID: "r", Data: map[string]any{"attr.dev_ts_us": us}}
	}
	tm := timingFor(session.Meta{}, "p", &Explanation{Anchor: "packet"}, ev(0, "1000"), ev(9_000_000, "3000"), "x")
	if !tm.SameClock || tm.TrueLowNs != 1_998_600 || tm.TrueHighNs != 2_001_400 || tm.Order != "after" {
		t.Errorf("%+v", tm)
	}
}

// Beyond the limit the levels of a source are unknown. The result says so, for
// the source that is affected and not for the other one.
func TestEdgeLimitIsReported(t *testing.T) {
	edges := func(n int) *pluginv1.EventBatch {
		d := &pluginv1.DigitalEdges{}
		for i := range n {
			d.OffsetNs, d.State = append(d.OffsetNs, int64(i)*1000), append(d.State, uint32(i+1)&1)
		}
		return &pluginv1.EventBatch{Events: []*pluginv1.Event{{StreamId: "digital", Payload: &pluginv1.Event_Digital{
			Digital: &pluginv1.DigitalBatch{Channels: []string{"D0"}, Encoding: &pluginv1.DigitalBatch_Edges{Edges: d}}}}}}
	}
	a := internalApp(t)
	s := addStub(t, a, &stub{devs: streaming("a", "b")})
	sess, err := session.Create(a.Cfg.SessionsDir, "x", "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s.batches = map[string]*pluginv1.EventBatch{"many": edges(10), "few": edges(3)}
	r, err := capture.Start(ctx, ctx, sess, []capture.Target{{Alias: "many", PluginID: "stub", DeviceID: "a", Backend: s}, {Alias: "few", PluginID: "stub", DeviceID: "b", Backend: s}},
		capture.Options{MaxEdgeEvents: 4})
	if err != nil {
		t.Fatal(err)
	}
	r.StartSteps()
	if err := r.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range sess.Meta().Captures {
		got := strings.Join(c.Warnings, " ")
		if c.Alias == "few" && got != "" || c.Alias == "many" && !strings.Contains(got, "6 digital edges from 0.000004 s on are not on the timeline") {
			t.Errorf("%s: %q", c.Alias, got)
		}
	}
	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
	// A plot does not draw the last known level to the end.
	res, err := a.RenderPlot(ctx, "latest", "p", "", plot.Spec{Format: "svg", EndNs: 20_000, Tracks: []plot.TrackSpec{{Kind: "digital", Source: "many"}}})
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(res.Path); err != nil || !strings.Contains(string(b), ">unknown<") {
		t.Errorf("the plot does not mark the unknown part (%v)", err)
	}
}
