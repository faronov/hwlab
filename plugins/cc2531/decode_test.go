package cc2531

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/decode"
	"github.com/faronov/hwlab/internal/pcap"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/cc2531/protocol"
)

func testTshark() *decode.Tshark {
	return &decode.Tshark{Path: "/usr/bin/tshark", Run: func(context.Context, string, ...string) ([]byte, error) {
		return []byte("1\t0.0\twpan:wpan-tap\tAck\n2\t0.1\twpan:wpan-tap:zbee_nwk\tData, Dst: 0x0000\n3\t0.2\twpan:wpan-tap:zbee_nwk:zbee_aps:data\tZCL: Report\n4\t0.3\twpan-tap:lwm:data\tLwMesh ACK\n"), nil
	}}
}

func TestTsharkStatusAndDecodePcap(t *testing.T) {
	p := NewWith(func() []Entry { return []Entry{testEntry()} }, nil)
	p.dec = testTshark()
	resp, err := p.Invoke(context.Background(), &pluginv1.InvokeRequest{Capability: pluginv1.CapProtocolDecode, Method: "tshark_status"})
	if err != nil {
		t.Fatal(err)
	}
	m := resp.GetResult().AsMap()
	if m["available"] != true || m["path"] != "/usr/bin/tshark" {
		t.Fatalf("tshark_status = %v", m)
	}
	args, _ := structpb.NewStruct(map[string]any{"path": "x.pcapng"})
	resp, err = p.Invoke(context.Background(), &pluginv1.InvokeRequest{Capability: pluginv1.CapProtocolDecode, Method: "decode_pcap", Args: args})
	if err != nil {
		t.Fatal(err)
	}
	m = resp.GetResult().AsMap()
	if m["frames"].(float64) != 4 || len(m["packets"].([]any)) != 4 || m["truncated"] != false {
		t.Fatalf("decode result = %v", m)
	}
	layers := m["top_layer_counts"].(map[string]any)
	for _, want := range []string{"wpan", "zbee_nwk", "zbee_aps", "lwm"} {
		if layers[want].(float64) != 1 {
			t.Fatalf("layers = %v, want one %q", layers, want)
		}
	}
	if layers["data"] != nil || layers["wpan-tap"] != nil {
		t.Fatalf("generic layers leaked into histogram: %v", layers)
	}

	args, _ = structpb.NewStruct(map[string]any{"path": "x.pcapng", "limit": 1.0})
	resp, err = p.Invoke(context.Background(), &pluginv1.InvokeRequest{Capability: pluginv1.CapProtocolDecode, Method: "decode_pcap", Args: args})
	if err != nil {
		t.Fatal(err)
	}
	m = resp.GetResult().AsMap()
	if m["truncated"] != true || len(m["packets"].([]any)) != 1 {
		t.Fatalf("limited decode = %v", m)
	}
}

func TestDecodePcapValidationAndMissingTshark(t *testing.T) {
	ctx := context.Background()
	p := NewWith(func() []Entry { return []Entry{testEntry()} }, nil)
	if _, err := p.Invoke(ctx, &pluginv1.InvokeRequest{Capability: pluginv1.CapProtocolDecode, Method: "decode_pcap", Args: mustStruct(t, map[string]any{})}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing path err = %v", err)
	}

	t.Setenv("PATH", t.TempDir())
	p.dec = &decode.Tshark{}
	resp, err := p.Invoke(ctx, &pluginv1.InvokeRequest{Capability: pluginv1.CapProtocolDecode, Method: "tshark_status"})
	if err != nil {
		t.Fatal(err)
	}
	m := resp.GetResult().AsMap()
	if m["available"] != false || !strings.Contains(m["hint"].(string), "tshark not found") {
		t.Fatalf("missing tshark status = %v", m)
	}
	_, err = p.Invoke(ctx, &pluginv1.InvokeRequest{Capability: pluginv1.CapProtocolDecode, Method: "decode_pcap", Args: mustStruct(t, map[string]any{"path": "x.pcapng"})})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "tshark not found") {
		t.Fatalf("missing tshark decode err = %v", err)
	}
}

func mustStruct(t *testing.T, m map[string]any) *structpb.Struct {
	t.Helper()
	st, err := structpb.NewStruct(m)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestCaptureMarksDecodedBadCRCFrames(t *testing.T) {
	// tshark dissects a bad-CRC frame like a good one, so the decoded event
	// must carry crc_ok=false and say so in its summary.
	s := protocol.NewSim()
	s.ReadyPolls = 0
	for i, ok := range []bool{true, false} {
		f := protocol.SimFrame{TimestampTicks: uint32(1000 + i*100), Data: []byte{0x41, 0x88, byte(i)}, CRCOK: ok}
		if err := s.QueueFrame(f); err != nil {
			t.Fatal(err)
		}
	}
	p := simPlugin(s)
	p.dec = &decode.Tshark{Path: "/usr/bin/tshark", Run: func(context.Context, string, ...string) ([]byte, error) {
		return []byte("1\t0.0\twpan:wpan-tap:zbee_nwk\tData, Dst: 0x0000\n2\t0.1\twpan:wpan-tap:zbee_nwk\tData, Dst: 0x0001\n"), nil
	}}
	sink := pluginsdk.NewTestSink(64)
	ctx, cancel := context.WithCancel(context.Background())
	c, _, err := p.StartCapture(ctx, captureReq(t.TempDir(), map[string]any{"channel": 15.0}), sink)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	cancel()
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	var decoded []*pluginv1.DecodedProtocolEvent
	for _, e := range sink.Drain() {
		if d := e.GetDecoded(); d != nil {
			decoded = append(decoded, d)
		}
	}
	if len(decoded) != 2 {
		t.Fatalf("decoded = %d, want 2", len(decoded))
	}
	if f := decoded[0].GetFields().AsMap(); f["crc_ok"] != true || strings.Contains(decoded[0].GetSummary(), "bad CRC") {
		t.Errorf("good frame decoded = %q %v", decoded[0].GetSummary(), f)
	}
	if f := decoded[1].GetFields().AsMap(); f["crc_ok"] != false || !strings.HasPrefix(decoded[1].GetSummary(), "bad CRC: ") {
		t.Errorf("bad-CRC frame decoded = %q %v, want crc_ok=false and a bad CRC summary", decoded[1].GetSummary(), f)
	}
}

func TestCaptureDecodesEventsWhenTsharkIsAvailable(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	for i := 0; i < 3; i++ {
		f := protocol.SimFrame{TimestampTicks: uint32(1000 + i*100), Data: []byte{0x02, 0x00, byte(i)}, CRCOK: true}
		if err := s.QueueFrame(f); err != nil {
			t.Fatal(err)
		}
	}
	p := simPlugin(s)
	output := []byte("1\t0.0\twpan:wpan-tap\tAck\n2\t0.1\twpan:wpan-tap:zbee_nwk\tData, Dst: 0x0000\n3\t0.2\twpan:wpan-tap:zbee_nwk:zbee_aps:data\tZCL: Report\n")
	p.dec = &decode.Tshark{Path: "/usr/bin/tshark", Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		path := args[1] // -r <path>
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		ng, err := pcap.ReadNG(f)
		if err != nil {
			return nil, err
		}
		if len(ng.Packets) != 3 {
			return nil, fmt.Errorf("tshark saw %d flushed packets, want 3", len(ng.Packets))
		}
		return output, nil
	}}
	dir := t.TempDir()
	sink := pluginsdk.NewTestSink(256)
	ctx, cancel := context.WithCancel(context.Background())
	c, _, err := p.StartCapture(ctx, captureReq(dir, map[string]any{"channel": 15.0}), sink)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	cancel()
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	res := c.Result()
	events := sink.Drain()

	var packets []*pluginv1.Packet
	var packetTss []int64
	var decoded []*pluginv1.DecodedProtocolEvent
	var decodedTss []int64
	for _, e := range events {
		if pk := e.GetPacket(); pk != nil {
			packets = append(packets, pk)
			packetTss = append(packetTss, e.GetTimestampNs())
		}
		if d := e.GetDecoded(); d != nil {
			decoded = append(decoded, d)
			decodedTss = append(decodedTss, e.GetTimestampNs())
		}
	}
	if len(packets) != 3 || len(decoded) != 2 {
		t.Fatalf("packets=%d decoded=%d", len(packets), len(decoded))
	}
	if decoded[0].GetProtocol() != "zbee_nwk" || decoded[1].GetProtocol() != "zbee_aps" {
		t.Fatalf("decoded = %v", decoded)
	}
	if decodedTss[0] != packetTss[1] || decodedTss[1] != packetTss[2] {
		t.Fatalf("decoded timestamps = %v, packet timestamps = %v", decodedTss, packetTss)
	}
	if decoded[0].GetFields().AsMap()["frame"].(float64) != 2 {
		t.Fatalf("decoded fields = %v", decoded[0].GetFields().AsMap())
	}
	if res.GetStats().GetEvents() != 5 {
		t.Fatalf("events = %d, want 5", res.GetStats().GetEvents())
	}
	if len(res.GetArtifacts()) != 1 || !strings.Contains(res.GetArtifacts()[0].GetMetadata()["decode"], "3 frames decoded, 2 events") {
		t.Fatalf("artifact metadata = %v", res.GetArtifacts())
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
	if !strings.Contains(ng.Comment, "decode=tshark: 3 frames decoded, 2 events") {
		t.Errorf("pcapng comment lacks decode status: %q", ng.Comment)
	}
}

func TestCaptureRecordsSkippedDecodeAndHonorsDecodeFalse(t *testing.T) {
	// Missing tshark: capture succeeds, no decoded events, metadata says skipped.
	s := protocol.NewSim()
	s.ReadyPolls = 0
	if err := s.QueueFrame(protocol.SimFrame{TimestampTicks: 1000, Data: []byte{0x02, 0x00, 0x01}, CRCOK: true}); err != nil {
		t.Fatal(err)
	}
	p := simPlugin(s)
	dir := t.TempDir()
	sink := pluginsdk.NewTestSink(64)
	ctx, cancel := context.WithCancel(context.Background())
	c, _, err := p.StartCapture(ctx, captureReq(dir, map[string]any{"channel": 15.0}), sink)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	cancel()
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	res := c.Result()
	if len(res.GetArtifacts()) != 1 || !strings.HasPrefix(res.GetArtifacts()[0].GetMetadata()["decode"], "skipped:") {
		t.Fatalf("artifacts = %v", res.GetArtifacts())
	}
	f, err := os.Open(res.GetArtifacts()[0].GetPath())
	if err != nil {
		t.Fatal(err)
	}
	ng, err := pcap.ReadNG(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ng.Comment, "decode=skipped:") {
		t.Errorf("pcapng comment lacks skipped decode status: %q", ng.Comment)
	}
	for _, e := range sink.Drain() {
		if e.GetDecoded() != nil {
			t.Fatalf("decoded event with missing tshark: %v", e)
		}
	}

	// decode=false must not invoke tshark at all.
	s2 := protocol.NewSim()
	s2.ReadyPolls = 0
	if err := s2.QueueFrame(protocol.SimFrame{TimestampTicks: 1000, Data: []byte{0x02, 0x00, 0x01}, CRCOK: true}); err != nil {
		t.Fatal(err)
	}
	p2 := simPlugin(s2)
	called := false
	p2.dec = &decode.Tshark{Path: "/usr/bin/tshark", Run: func(context.Context, string, ...string) ([]byte, error) {
		called = true
		return nil, nil
	}}
	dir2 := t.TempDir()
	sink2 := pluginsdk.NewTestSink(64)
	ctx2, cancel2 := context.WithCancel(context.Background())
	c2, _, err := p2.StartCapture(ctx2, captureReq(dir2, map[string]any{"channel": 15.0, "decode": false}), sink2)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	cancel2()
	if err := c2.Wait(); err != nil {
		t.Fatal(err)
	}
	_ = sink2.Drain()
	if called {
		t.Fatal("tshark was invoked with decode=false")
	}
	art2 := c2.Result().GetArtifacts()[0]
	if _, ok := art2.GetMetadata()["decode"]; ok {
		t.Fatal("decode metadata present when decode=false")
	}
	f2, err := os.Open(art2.GetPath())
	if err != nil {
		t.Fatal(err)
	}
	ng2, err := pcap.ReadNG(f2)
	_ = f2.Close()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ng2.Comment, "decode=") {
		t.Fatalf("pcapng comment has decode status with decode=false: %q", ng2.Comment)
	}
}
