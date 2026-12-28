package cc2531

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/decode"
	"github.com/faronov/hwlab/internal/pcap"
	"github.com/faronov/hwlab/internal/usb"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/cc2531/protocol"
)

const testID = "0451:16ae@1-4"

func testEntry() Entry {
	return Entry{
		ID:       testID,
		Dev:      usb.Device{VID: VID, PID: PID, Bus: 1, Address: 39, SysName: "1-4", Product: "CC2531 USB Dongle"},
		Firmware: FirmwareTI, Interface: 0, BulkIn: 0x83, MaxPacket: 64,
	}
}

func noTshark() *decode.Tshark {
	return &decode.Tshark{Path: "/nonexistent/tshark", Run: func(context.Context, string, ...string) ([]byte, error) {
		return nil, os.ErrNotExist
	}}
}

func simPlugin(s *protocol.Sim) *Plugin {
	p := NewWith(func() []Entry { return []Entry{testEntry()} }, func(Entry, int, usb.OpenOptions) (usb.Port, error) {
		return s, nil
	})
	p.dec = noTshark()
	return p
}

func captureReq(dir string, cfg map[string]any) pluginsdk.CaptureRequest {
	return pluginsdk.CaptureRequest{
		DeviceID: testID, CaptureID: "cap", Config: cfg, ArtifactDir: dir,
		Clock: pluginsdk.NewClock(1_000_000_000),
	}
}

func TestOpenDeviceValidatesConfigOnly(t *testing.T) {
	listCalls, openCalls := 0, 0
	p := NewWith(func() []Entry { listCalls++; return []Entry{testEntry()} }, func(Entry, int, usb.OpenOptions) (usb.Port, error) {
		openCalls++
		return nil, nil
	})
	ctx := context.Background()
	if err := p.OpenDevice(ctx, testID, map[string]any{"channel": 15.0, "decode": false}); err != nil {
		t.Fatal(err)
	}
	if err := p.CloseDevice(ctx, testID); err != nil {
		t.Fatal(err)
	}
	if listCalls != 0 || openCalls != 0 {
		t.Fatalf("Open/Close touched hardware: list=%d open=%d", listCalls, openCalls)
	}
	for _, cfg := range []map[string]any{
		{"channel": 10.0},
		{"channel": 27.0},
		{"channel": 15.5},
		{"channel": "15"},
		{"channel": 15.0, "decode": "yes"},
	} {
		err := p.OpenDevice(ctx, testID, cfg)
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("config %v: err=%v, want InvalidArgument", cfg, err)
		}
	}
	if listCalls != 0 || openCalls != 0 {
		t.Fatalf("validation touched hardware: list=%d open=%d", listCalls, openCalls)
	}
}

func TestStartCaptureValidationAndDeviceErrors(t *testing.T) {
	ctx := context.Background()
	s := protocol.NewSim()
	s.ReadyPolls = 0
	p := simPlugin(s)
	sink := pluginsdk.NewTestSink(64)

	for _, cfg := range []map[string]any{
		{},
		{"channel": 10.0},
		{"channel": 15.5},
		{"channel": "15"},
		{"channel": 15.0, "decode": "yes"},
	} {
		r := captureReq("", cfg)
		if _, _, err := p.StartCapture(ctx, r, sink); status.Code(err) != codes.InvalidArgument {
			t.Errorf("config %v: err=%v, want InvalidArgument", cfg, err)
		}
	}
	r := captureReq("", map[string]any{"channel": 15.0})
	r.DeviceID = "0451:16ae@missing"
	if _, _, err := p.StartCapture(ctx, r, sink); status.Code(err) != codes.NotFound {
		t.Errorf("unknown device err=%v, want NotFound", err)
	}

	// Opening failure is Unavailable and releases the busy mark.
	openErr := errors.New("interface busy")
	pOpen := NewWith(func() []Entry { return []Entry{testEntry()} }, func(Entry, int, usb.OpenOptions) (usb.Port, error) {
		return nil, openErr
	})
	if _, _, err := pOpen.StartCapture(ctx, captureReq("", map[string]any{"channel": 15.0}), pluginsdk.NewTestSink(4)); status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "interface busy") {
		t.Fatalf("open failure = %v", err)
	}
	// Busy must be released, so a second call fails on open again, not busy.
	if _, _, err := pOpen.StartCapture(ctx, captureReq("", map[string]any{"channel": 15.0}), pluginsdk.NewTestSink(4)); status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "interface busy") {
		t.Fatalf("second open failure = %v", err)
	}

	// Failure during protocol start also closes the port and releases busy.
	bad := protocol.NewSim()
	bad.ReadyPolls = 0
	bad.Identity = []byte{0x00, 0x00} // wrong chip id
	pBad := simPlugin(bad)
	if _, _, err := pBad.StartCapture(ctx, captureReq("", map[string]any{"channel": 15.0}), pluginsdk.NewTestSink(4)); status.Code(err) != codes.Unavailable {
		t.Fatalf("start failure = %v", err)
	}
	if bad.CloseCount() != 1 {
		t.Fatalf("failed start closed port %d times, want 1", bad.CloseCount())
	}
}

func TestStartCaptureResolvesCurrentDevice(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	calls := 0
	p := NewWith(func() []Entry {
		calls++
		if calls == 1 {
			return []Entry{testEntry()}
		}
		return nil // re-enumerated away between listing and opening
	}, func(Entry, int, usb.OpenOptions) (usb.Port, error) {
		return s, nil
	})
	_, _, err := p.StartCapture(context.Background(), captureReq("", map[string]any{"channel": 15.0}), pluginsdk.NewTestSink(4))
	if status.Code(err) != codes.NotFound {
		t.Fatalf("err=%v, want NotFound", err)
	}
	if s.CloseCount() != 1 {
		t.Fatalf("port close count = %d, want 1", s.CloseCount())
	}
	// Busy was released.
	p.list = func() []Entry { return nil }
	_, _, err = p.StartCapture(context.Background(), captureReq("", map[string]any{"channel": 15.0}), pluginsdk.NewTestSink(4))
	if status.Code(err) != codes.NotFound {
		t.Fatalf("second err=%v, want NotFound", err)
	}
}

func TestCaptureProducesTimelineEventsAndPcapng(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	before := protocol.SimFrame{
		TimestampTicks: 4291075526, Data: []byte{0x02, 0x00, 0x01},
		RSSIRaw: 7, LQI: 0x6a, CRCOK: true,
	}
	after := protocol.SimFrame{
		TimestampTicks: 12159682, Data: bytes.Repeat([]byte{0xaa}, 10),
		RSSIRaw: -25, LQI: 0x6b, CRCOK: true,
	}
	bad := protocol.SimFrame{
		TimestampTicks: 12170000, Data: []byte{0x02, 0x00, 0x03},
		RSSIRaw: 0x10, LQI: 0x6a, CRCOK: false,
	}
	if err := s.QueueFrame(before); err != nil {
		t.Fatal(err)
	}
	s.QueueTick(0xfc)
	s.QueueTick(0x00)
	if err := s.QueueFrame(after); err != nil {
		t.Fatal(err)
	}
	if err := s.QueueFrame(bad); err != nil {
		t.Fatal(err)
	}
	p := simPlugin(s)
	dir := t.TempDir()
	sink := pluginsdk.NewTestSink(256)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, start, err := p.StartCapture(ctx, captureReq(dir, map[string]any{"channel": 15.0, "decode": false}), sink)
	if err != nil {
		t.Fatal(err)
	}
	if len(start.Streams) != 1 || start.Streams[0].GetKind() != "packet" {
		t.Fatalf("streams = %v", start.Streams)
	}
	attrs := start.Streams[0].GetAttributes()
	if attrs["channel"] != "15" || attrs["firmware"] != FirmwareTI || attrs["receive_only"] != "true" || attrs["clock"] == "" {
		t.Fatalf("stream attrs = %v", attrs)
	}
	if attrs["identity"] != "3125310505000100" {
		t.Errorf("stream identity = %q, want the sim's identity response", attrs["identity"])
	}
	time.Sleep(120 * time.Millisecond)
	cancel()
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	res := c.Result()
	events := sink.Drain()

	var packets []*pluginv1.Packet
	var tss []int64
	for _, e := range events {
		if pk := e.GetPacket(); pk != nil {
			packets = append(packets, pk)
			tss = append(tss, e.GetTimestampNs())
		}
	}
	if len(packets) != 3 {
		t.Fatalf("packets = %d, want 3", len(packets))
	}
	for i, pk := range packets {
		if pk.GetProtocol() != "ieee802154" || pk.GetLinkType() != pcap.LinkIEEE802154NoFCS || pk.GetChannel() != 15 {
			t.Fatalf("packet %d = %v", i, pk)
		}
		if i > 0 && tss[i] < tss[i-1] {
			t.Fatalf("timestamps not monotonic: %v", tss)
		}
		a := pk.GetAttributes()
		if a["dev_ts_ticks"] == "" || a["dev_ts_extended"] == "" || a["host_rx_ns"] == "" || a["latency_ns"] == "" || a["seq"] == "" || a["crc_ok"] == "" {
			t.Fatalf("packet %d attrs = %v", i, a)
		}
	}
	if packets[0].GetRssiDbm() != -66 || packets[0].GetLqi() != 0x6a || len(packets[0].GetData()) != 3 {
		t.Errorf("packet 0 = %v", packets[0])
	}
	if packets[0].GetAttributes()["dev_ts_ticks"] != "4291075526" {
		t.Errorf("packet 0 raw ticks = %q", packets[0].GetAttributes()["dev_ts_ticks"])
	}
	if packets[1].GetRssiDbm() != -98 || packets[1].GetLqi() != 0x6b || len(packets[1].GetData()) != 10 {
		t.Errorf("packet 1 = %v", packets[1])
	}
	wantExt := fmt.Sprint(uint64(1)<<32 + 12159682)
	if got := packets[1].GetAttributes()["dev_ts_extended"]; got != wantExt {
		t.Errorf("packet 1 extended ticks = %q, want %q", got, wantExt)
	}
	if packets[2].GetAttributes()["crc_ok"] != "false" || !strings.Contains(packets[2].GetSummary(), "crc bad") {
		t.Errorf("bad CRC packet = %v", packets[2])
	}
	if len(res.GetArtifacts()) != 1 {
		t.Fatalf("artifacts = %v", res.GetArtifacts())
	}
	art := res.GetArtifacts()[0]
	if art.GetKind() != "pcap" || filepath.Dir(art.GetPath()) != dir || filepath.Base(art.GetPath()) != "cc2531-ch15.pcapng" {
		t.Fatalf("artifact = %v", art)
	}
	meta := art.GetMetadata()
	for k, want := range map[string]string{
		"channel": "15", "packets": "3", "firmware": FirmwareTI,
		"clock.source": protocol.ClockSource, "clock.resolution_ns": "31.25",
		"capture.bad_crc_frames": "1", "capture.malformed_records": "0",
		"capture.unknown_records": "0", "capture.lost_frames": "not measured",
		"device.identity": "3125310505000100",
	} {
		if meta[k] != want {
			t.Errorf("metadata %s = %q, want %q", k, meta[k], want)
		}
	}
	if !strings.Contains(meta["clock.note"], "marks the start of its frame") || meta["clock.latency_max_ns"] == "" || meta["wall.start_utc"] == "" {
		t.Errorf("missing clock metadata: %v", meta)
	}
	if res.GetStats().GetEvents() != 3 {
		t.Errorf("stats events = %d", res.GetStats().GetEvents())
	}
	if res.GetClock().GetSource() != protocol.ClockSource || res.GetClock().GetResolutionNs() != 31 || !res.GetClock().GetErrorMinBounded() {
		t.Errorf("clock info = %v", res.GetClock())
	}
	if !strings.Contains(res.GetClock().GetNote(), "unknown minimum USB transit") {
		t.Errorf("clock note = %q", res.GetClock().GetNote())
	}
	if len(res.GetWarnings()) == 0 || !strings.Contains(strings.Join(res.GetWarnings(), ";"), "CRC-OK") {
		t.Errorf("warnings = %v", res.GetWarnings())
	}
	f, err := os.Open(art.GetPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	ng, err := pcap.ReadNG(f)
	if err != nil {
		t.Fatal(err)
	}
	if ng.LinkType != pcap.LinkIEEE802154TAP || len(ng.Packets) != 3 || ng.Received != 3 {
		t.Fatalf("pcapng link=%d packets=%d received=%d", ng.LinkType, len(ng.Packets), ng.Received)
	}
	for i, pkt := range ng.Packets {
		if pkt.TsNs != tss[i] {
			t.Errorf("pcapng packet %d ts=%d, event ts=%d", i, pkt.TsNs, tss[i])
		}
		// Only the third frame was captured with the CRC-OK bit clear; the
		// file itself must say so (epb_flags CRC error).
		if want := i == 2; pkt.CRCError != want {
			t.Errorf("pcapng packet %d CRC error flag = %v, want %v", i, pkt.CRCError, want)
		}
	}
	if !strings.Contains(ng.Comment, "clock.source=") || !strings.Contains(ng.Comment, "capture.bad_crc_frames=1") {
		t.Errorf("pcapng comment = %q", ng.Comment)
	}
	if s.Receiving() || s.CloseCount() != 1 {
		t.Fatalf("sim after capture: receiving=%v closes=%d", s.Receiving(), s.CloseCount())
	}
}

func TestCaptureMalformedUnknownWarningsAndNoArtifact(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	s.QueueRaw([]byte{protocol.RecordData, 5, 0, 1, 2, 3, 4, 5})
	s.QueueRaw([]byte{0x7f, 1, 0, 0xaa})
	p := simPlugin(s)
	sink := pluginsdk.NewTestSink(64)
	ctx, cancel := context.WithCancel(context.Background())
	c, _, err := p.StartCapture(ctx, captureReq("", map[string]any{"channel": 15.0}), sink)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	cancel()
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	res := c.Result()
	if len(res.GetArtifacts()) != 0 {
		t.Fatalf("unexpected artifacts: %v", res.GetArtifacts())
	}
	warnings := strings.Join(res.GetWarnings(), ";")
	if !strings.Contains(warnings, "malformed") || !strings.Contains(warnings, "unknown") {
		t.Fatalf("warnings = %v", res.GetWarnings())
	}
	var warns int
	for _, e := range sink.Drain() {
		if l := e.GetLog(); l != nil && l.GetLevel() == "warn" {
			warns++
		}
	}
	if warns < 2 {
		t.Fatalf("warning log events = %d", warns)
	}
}

func TestCaptureReadFailureKeepsPartialArtifact(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	if err := s.QueueFrame(protocol.SimFrame{TimestampTicks: 1, Data: []byte{0x02, 0x00, 0x01}, CRCOK: true}); err != nil {
		t.Fatal(err)
	}
	s.DisconnectAfter = 1
	p := simPlugin(s)
	dir := t.TempDir()
	sink := pluginsdk.NewTestSink(64)
	c, _, err := p.StartCapture(context.Background(), captureReq(dir, map[string]any{"channel": 15.0}), sink)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err == nil {
		t.Fatal("Wait should report disconnect")
	}
	res := c.Result()
	if len(res.GetArtifacts()) != 1 {
		t.Fatalf("artifacts = %v", res.GetArtifacts())
	}
	var sawErr bool
	for _, e := range sink.Drain() {
		if l := e.GetLog(); l != nil && l.GetLevel() == "error" {
			sawErr = true
		}
	}
	if !sawErr {
		t.Fatal("no error log event on read failure")
	}
}

func TestCaptureFullSinkStillWritesPcap(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	const n = 128
	for i := 0; i < n; i++ {
		f := protocol.SimFrame{
			TimestampTicks: uint32(1000 + i*10),
			Data:           []byte{0x02, 0x00, byte(i)},
			CRCOK:          true,
		}
		if err := s.QueueFrame(f); err != nil {
			t.Fatal(err)
		}
	}
	p := simPlugin(s)
	dir := t.TempDir()
	sink := pluginsdk.NewTestSink(1)
	ctx, cancel := context.WithCancel(context.Background())
	c, _, err := p.StartCapture(ctx, captureReq(dir, map[string]any{"channel": 15.0}), sink)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	cancel()
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	res := c.Result()
	if len(res.GetArtifacts()) != 1 {
		t.Fatalf("artifacts = %v", res.GetArtifacts())
	}
	if sink.Dropped() == 0 {
		t.Fatal("expected some batches to be dropped by the tiny sink")
	}
	_ = sink.Drain()
	f, err := os.Open(res.GetArtifacts()[0].GetPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	ng, err := pcap.ReadNG(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(ng.Packets) != n || ng.Received != n {
		t.Fatalf("pcapng has %d packets/Received %d, want %d", len(ng.Packets), ng.Received, n)
	}
}

func TestBusyDeviceRejectedForCaptureAndScan(t *testing.T) {
	sims := []*protocol.Sim{protocol.NewSim(), protocol.NewSim()}
	for _, s := range sims {
		s.ReadyPolls = 0
	}
	next := 0
	p := NewWith(func() []Entry { return []Entry{testEntry()} }, func(Entry, int, usb.OpenOptions) (usb.Port, error) {
		if next >= len(sims) {
			t.Fatal("unexpected extra open")
		}
		s := sims[next]
		next++
		return s, nil
	})
	p.dec = noTshark()
	ctx, cancel := context.WithCancel(context.Background())
	c, _, err := p.StartCapture(ctx, captureReq("", map[string]any{"channel": 15.0, "decode": false}), pluginsdk.NewTestSink(64))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.StartCapture(context.Background(), captureReq("", map[string]any{"channel": 15.0}), pluginsdk.NewTestSink(4)); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("second capture err = %v, want FailedPrecondition", err)
	}
	_, err = p.Invoke(context.Background(), &pluginv1.InvokeRequest{
		DeviceId: testID, Capability: pluginv1.CapPacketCapture, Method: "scan",
		Args: scanArgs(t, map[string]any{"channels": "15", "dwell_ms": 10.0}),
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("scan during capture err = %v, want FailedPrecondition", err)
	}
	cancel()
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	if sims[0].CloseCount() != 1 {
		t.Fatalf("capture close count = %d", sims[0].CloseCount())
	}
	// Busy was released: a scan now opens the next device.
	_, err = p.Invoke(context.Background(), &pluginv1.InvokeRequest{
		DeviceId: testID, Capability: pluginv1.CapPacketCapture, Method: "scan",
		Args: scanArgs(t, map[string]any{"channels": "15", "dwell_ms": 10.0}),
	})
	if err != nil {
		t.Fatalf("scan after capture: %v", err)
	}
	if next != 2 || sims[1].CloseCount() != 1 {
		t.Fatalf("scan open/close: next=%d closes=%d", next, sims[1].CloseCount())
	}
}

func TestCaptureDiscardsLeftoverFromEarlierReceive(t *testing.T) {
	// The tail of a record cut when an earlier capture or scan stopped is
	// still in the endpoint; the new capture must start clean.
	long, err := protocol.SimFrame{TimestampTicks: 500, Data: bytes.Repeat([]byte{0x41}, 80), CRCOK: true}.Record()
	if err != nil {
		t.Fatal(err)
	}
	s := protocol.NewSim()
	s.ReadyPolls = 0
	s.QueueStale(long[64:])
	if err := s.QueueFrame(protocol.SimFrame{TimestampTicks: 900, Data: []byte{0x02, 0x00, 0x07}, CRCOK: true}); err != nil {
		t.Fatal(err)
	}
	p := simPlugin(s)
	sink := pluginsdk.NewTestSink(64)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, _, err := p.StartCapture(ctx, captureReq(t.TempDir(), map[string]any{"channel": 15.0, "decode": false}), sink)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	cancel()
	if err := c.Wait(); err != nil {
		t.Fatalf("capture after leftover bytes: %v", err)
	}
	res := c.Result()
	if len(res.GetArtifacts()) != 1 {
		t.Fatalf("artifacts = %v", res.GetArtifacts())
	}
	md := res.GetArtifacts()[0].GetMetadata()
	if md["packets"] != "1" || md["capture.malformed_records"] != "0" {
		t.Fatalf("artifact metadata = %v, want 1 packet and no malformed records", md)
	}
	if s.Stale() != 0 {
		t.Errorf("%d leftover bytes still in the endpoint", s.Stale())
	}
}

func TestCaptureLateFrameAfterWrapMarker(t *testing.T) {
	// The 0x00 marker overtakes a frame that started just before the wrap.
	// The late frame keeps its place before the wrap, the next frame is not
	// pushed into a second wrap, and session time stays in order.
	s := protocol.NewSim()
	s.ReadyPolls = 0
	frame := func(ticks uint32) protocol.SimFrame {
		return protocol.SimFrame{TimestampTicks: ticks, Data: []byte{0x02, 0x00, 0x01}, CRCOK: true}
	}
	s.QueueTick(0xfc)
	if err := s.QueueFrame(frame(0xfffff000)); err != nil {
		t.Fatal(err)
	}
	s.QueueTick(0x00)
	for _, ticks := range []uint32{0xffffff00, 0x00001000} {
		if err := s.QueueFrame(frame(ticks)); err != nil {
			t.Fatal(err)
		}
	}
	p := simPlugin(s)
	sink := pluginsdk.NewTestSink(64)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, _, err := p.StartCapture(ctx, captureReq(t.TempDir(), map[string]any{"channel": 15.0, "decode": false}), sink)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	cancel()
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	var got []string
	var tss []int64
	for _, e := range sink.Drain() {
		if pk := e.GetPacket(); pk != nil {
			got = append(got, pk.GetAttributes()["dev_ts_extended"])
			tss = append(tss, e.GetTimestampNs())
		}
	}
	want := []string{fmt.Sprint(uint64(0xfffff000)), fmt.Sprint(uint64(0xffffff00)), fmt.Sprint(uint64(1)<<32 + 0x1000)}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("dev_ts_extended = %v, want %v", got, want)
	}
	for i := 1; i < len(tss); i++ {
		if tss[i] < tss[i-1] {
			t.Fatalf("session timestamps not in order: %v", tss)
		}
	}
}

func TestCaptureNoFramesCancelledCleanly(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	p := simPlugin(s)
	dir := t.TempDir()
	sink := pluginsdk.NewTestSink(64)
	ctx, cancel := context.WithCancel(context.Background())
	c, _, err := p.StartCapture(ctx, captureReq(dir, map[string]any{"channel": 15.0, "decode": false}), sink)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	cancel()
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	res := c.Result()
	if len(res.GetArtifacts()) != 1 || res.GetArtifacts()[0].GetMetadata()["packets"] != "0" {
		t.Fatalf("artifacts = %v", res.GetArtifacts())
	}
	if res.GetStats().GetEvents() != 0 {
		t.Fatalf("events = %d", res.GetStats().GetEvents())
	}
	if s.Receiving() || s.CloseCount() != 1 {
		t.Fatalf("sim after empty capture: receiving=%v closes=%d", s.Receiving(), s.CloseCount())
	}
}

func TestCaptureParserErrorIsReported(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	s.QueueRaw([]byte{protocol.RecordData, 0xff, 0xff})
	p := simPlugin(s)
	dir := t.TempDir()
	sink := pluginsdk.NewTestSink(64)
	c, _, err := p.StartCapture(context.Background(), captureReq(dir, map[string]any{"channel": 15.0, "decode": false}), sink)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err == nil || !strings.Contains(err.Error(), "invalid record length") {
		t.Fatalf("Wait err = %v, want invalid record length", err)
	}
	res := c.Result()
	if len(res.GetArtifacts()) != 1 {
		t.Fatalf("artifacts = %v", res.GetArtifacts())
	}
	var sawErr bool
	for _, e := range sink.Drain() {
		if l := e.GetLog(); l != nil && l.GetLevel() == "error" {
			sawErr = true
		}
	}
	if !sawErr {
		t.Fatal("no error log for parser failure")
	}
}

func TestCaptureKeepsRecordsBeforeParserLengthError(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	frame := protocol.SimFrame{TimestampTicks: 1234, Data: []byte{0x02, 0x00, 0x01}, CRCOK: true}
	rec, err := frame.Record()
	if err != nil {
		t.Fatal(err)
	}
	// Deliver a valid record and an invalid header in the same bulk read.
	s.QueueRaw(append(rec, protocol.RecordData, 0xff, 0xff))
	p := simPlugin(s)
	dir := t.TempDir()
	sink := pluginsdk.NewTestSink(64)
	c, _, err := p.StartCapture(context.Background(), captureReq(dir, map[string]any{"channel": 15.0, "decode": false}), sink)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err == nil || !strings.Contains(err.Error(), "invalid record length") {
		t.Fatalf("Wait err = %v, want invalid record length", err)
	}
	res := c.Result()
	if len(res.GetArtifacts()) != 1 {
		t.Fatalf("artifacts = %v", res.GetArtifacts())
	}
	if got := res.GetArtifacts()[0].GetMetadata()["capture.malformed_records"]; got != "1" {
		t.Fatalf("malformed records = %q, want 1", got)
	}
	var packetEvents int
	for _, e := range sink.Drain() {
		if e.GetPacket() != nil {
			packetEvents++
		}
	}
	if packetEvents != 1 {
		t.Fatalf("timeline packet events = %d, want 1 before the malformed record", packetEvents)
	}
	f, err := os.Open(res.GetArtifacts()[0].GetPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	ng, err := pcap.ReadNG(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(ng.Packets) != 1 || ng.Received != 1 {
		t.Fatalf("pcapng packets=%d received=%d, want 1", len(ng.Packets), ng.Received)
	}
}

func TestValidateChannel(t *testing.T) {
	for _, v := range []any{float64(11), float64(26), float64(15), 11, int32(26), int64(15)} {
		if ch, err := ValidateChannel(v); err != nil {
			t.Errorf("ValidateChannel(%v): %v", v, err)
		} else if ch < 11 || ch > 26 {
			t.Errorf("ValidateChannel(%v) = %d", v, ch)
		}
	}
	for _, v := range []any{float64(10), float64(27), 15.5, "15", nil, true, int64(100)} {
		if _, err := ValidateChannel(v); err == nil {
			t.Errorf("ValidateChannel(%v) succeeded", v)
		}
	}
}

func TestCaptureCoalescedRecordsPreserveDeviceDeltas(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	// Two records delivered in one bulk read: 3,200,000 ticks = 100 ms apart.
	for i, ts := range []uint32{1000, 3_201_000} {
		if err := s.QueueFrame(protocol.SimFrame{
			TimestampTicks: ts,
			Data:           []byte{0x02, 0x00, byte(i)},
			CRCOK:          true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	p := simPlugin(s)
	dir := t.TempDir()
	sink := pluginsdk.NewTestSink(64)
	ctx, cancel := context.WithCancel(context.Background())
	c, _, err := p.StartCapture(ctx, captureReq(dir, map[string]any{"channel": 15.0, "decode": false}), sink)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	cancel()
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	res := c.Result()
	events := sink.Drain()
	var tss []int64
	for _, e := range events {
		if e.GetPacket() != nil {
			tss = append(tss, e.GetTimestampNs())
		}
	}
	if len(tss) != 2 {
		t.Fatalf("packets = %v", tss)
	}
	const wantDelta = int64(100_000_000)
	if got := tss[1] - tss[0]; got != wantDelta {
		t.Fatalf("coalesced event delta = %d ns, want %d ns", got, wantDelta)
	}
	if len(res.GetArtifacts()) != 1 {
		t.Fatalf("artifacts = %v", res.GetArtifacts())
	}
	f, err := os.Open(res.GetArtifacts()[0].GetPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	ng, err := pcap.ReadNG(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(ng.Packets) != 2 || ng.Packets[1].TsNs-ng.Packets[0].TsNs != wantDelta {
		t.Fatalf("pcapng coalesced timestamps = %+v", ng.Packets)
	}
}
