package cc2531

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/usb"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/plugins/cc2531/protocol"
)

func TestParseChannels(t *testing.T) {
	got, err := ParseChannels("11-13,20,13")
	if err != nil {
		t.Fatal(err)
	}
	want := []int{11, 12, 13, 20}
	if len(got) != len(want) {
		t.Fatalf("channels = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("channels = %v, want %v", got, want)
		}
	}
	if all, err := ParseChannels(""); err != nil || len(all) != 16 || all[0] != 11 || all[15] != 26 {
		t.Fatalf("all = %v, %v", all, err)
	}
	for _, bad := range []string{"10", "27", "a", "15-12", "11-30"} {
		if _, err := ParseChannels(bad); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
}

func scanArgs(t *testing.T, m map[string]any) *structpb.Struct {
	t.Helper()
	st, err := structpb.NewStruct(m)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestScanReportsActiveChannels(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	// Channel 15: four frames with RSSI -66/-98 and LQI 100/106.
	for i, raw := range []int8{7, -25, 7, -25} {
		lqi := uint8(100)
		if i%2 == 1 {
			lqi = 106
		}
		if err := s.QueueFrame(protocol.SimFrame{
			Channel: 15, TimestampTicks: uint32(1000 + i*10),
			Data: []byte{0x02, 0x00, byte(i)}, RSSIRaw: raw, LQI: lqi, CRCOK: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.QueueFrame(protocol.SimFrame{
		Channel: 16, TimestampTicks: 2000,
		Data: []byte{0x02, 0x00, 0x10}, RSSIRaw: 7, LQI: 100, CRCOK: true,
	}); err != nil {
		t.Fatal(err)
	}
	p := simPlugin(s)
	resp, err := p.Invoke(context.Background(), &pluginv1.InvokeRequest{
		DeviceId: testID, Capability: pluginv1.CapPacketCapture, Method: "scan",
		Args: scanArgs(t, map[string]any{"channels": "15,16", "dwell_ms": 40.0, "min_packets": 3.0}),
	})
	if err != nil {
		t.Fatal(err)
	}
	m := resp.GetResult().AsMap()
	rows := m["channels"].([]any)
	if len(rows) != 2 {
		t.Fatalf("rows = %v", rows)
	}
	first := rows[0].(map[string]any)
	if first["channel"].(float64) != 15 || first["packets"].(float64) != 4 ||
		first["rssi_min_dbm"].(float64) != -98 || first["rssi_max_dbm"].(float64) != -66 ||
		first["rssi_mean_dbm"].(float64) != -82 || first["lqi_mean"].(float64) != 103 ||
		first["likely_active"] != true {
		t.Errorf("first row = %v", first)
	}
	second := rows[1].(map[string]any)
	if second["channel"].(float64) != 16 || second["packets"].(float64) != 1 || second["likely_active"] != false {
		t.Errorf("second row = %v", second)
	}
	active := m["likely_active"].([]any)
	if len(active) != 1 || active[0].(float64) != 15 {
		t.Errorf("likely_active = %v", active)
	}
	if m["firmware"] != FirmwareTI || m["receiver_verified"] != true || m["dwell_ms"].(float64) != 40 || m["identity"] != "3125310505000100" {
		t.Errorf("scan metadata = %v", m)
	}
	if s.Receiving() || s.Channel() != 16 || s.CloseCount() != 1 {
		t.Fatalf("sim state after scan: receiving=%v channel=%d closes=%d", s.Receiving(), s.Channel(), s.CloseCount())
	}
	p.mu.Lock()
	busy := p.busy[testID]
	p.mu.Unlock()
	if busy {
		t.Fatal("scan left device busy")
	}
}

func TestScanDiscardsLeftoverBetweenChannels(t *testing.T) {
	// A record still in flight when channel 11's dwell ends is left in the
	// endpoint. Cut at a 64-byte packet boundary, its tail made the fresh
	// parser of channel 12 fail; whole, it was counted on channel 12.
	long, err := protocol.SimFrame{Channel: 11, TimestampTicks: 500, Data: bytes.Repeat([]byte{0x41}, 80), CRCOK: true}.Record()
	if err != nil {
		t.Fatal(err)
	}
	for name, leftover := range map[string][]byte{
		"cut tail":     long[64:],
		"whole record": long,
	} {
		t.Run(name, func(t *testing.T) {
			s := protocol.NewSim()
			s.ReadyPolls = 0
			s.QueueStaleOnStop(11, leftover)
			if err := s.QueueFrame(protocol.SimFrame{
				Channel: 12, TimestampTicks: 900, Data: []byte{0x02, 0x00, 0x07}, RSSIRaw: 7, LQI: 100, CRCOK: true,
			}); err != nil {
				t.Fatal(err)
			}
			p := simPlugin(s)
			resp, err := p.Invoke(context.Background(), &pluginv1.InvokeRequest{
				DeviceId: testID, Capability: pluginv1.CapPacketCapture, Method: "scan",
				Args: scanArgs(t, map[string]any{"channels": "11,12", "dwell_ms": 40.0, "min_packets": 1.0}),
			})
			if err != nil {
				t.Fatalf("scan with leftover bytes: %v", err)
			}
			rows := resp.GetResult().AsMap()["channels"].([]any)
			if len(rows) != 2 {
				t.Fatalf("rows = %v", rows)
			}
			if got := rows[0].(map[string]any)["packets"].(float64); got != 0 {
				t.Errorf("channel 11 packets = %v, want 0", got)
			}
			if got := rows[1].(map[string]any)["packets"].(float64); got != 1 {
				t.Errorf("channel 12 packets = %v, want 1 (the leftover is not channel 12's)", got)
			}
			if s.Stale() != 0 {
				t.Errorf("%d leftover bytes still in the endpoint", s.Stale())
			}
		})
	}
}

func TestScanHonoursCancellation(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	p := simPlugin(s)
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := p.Invoke(ctx, &pluginv1.InvokeRequest{
		DeviceId: testID, Capability: pluginv1.CapPacketCapture, Method: "scan",
		Args: scanArgs(t, map[string]any{"dwell_ms": 5000.0}),
	})
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("scan ignored cancellation for %v", elapsed)
	}
	if s.Receiving() || s.CloseCount() != 1 {
		t.Fatalf("sim after cancel: receiving=%v closes=%d", s.Receiving(), s.CloseCount())
	}
	p.mu.Lock()
	busy := p.busy[testID]
	p.mu.Unlock()
	if busy {
		t.Fatal("cancelled scan left device busy")
	}
}

func TestScanDisconnectReleasesDevice(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	if err := s.QueueFrame(protocol.SimFrame{
		Channel: 15, TimestampTicks: 1000, Data: []byte{0x02, 0x00, 0x01}, CRCOK: true,
	}); err != nil {
		t.Fatal(err)
	}
	s.DisconnectAfter = 1
	p := simPlugin(s)
	_, err := p.Invoke(context.Background(), &pluginv1.InvokeRequest{
		DeviceId: testID, Capability: pluginv1.CapPacketCapture, Method: "scan",
		Args: scanArgs(t, map[string]any{"channels": "15", "dwell_ms": 200.0}),
	})
	if err == nil || !strings.Contains(err.Error(), "scan channel 15") {
		t.Fatalf("disconnect scan err = %v", err)
	}
	if s.Receiving() || s.CloseCount() != 1 {
		t.Fatalf("sim after disconnect: receiving=%v closes=%d", s.Receiving(), s.CloseCount())
	}
	p.mu.Lock()
	busy := p.busy[testID]
	p.mu.Unlock()
	if busy {
		t.Fatal("failed scan left device busy")
	}
}

func TestScanValidationDoesNotOpenDevice(t *testing.T) {
	openCalls := 0
	p := NewWith(func() []Entry { return []Entry{testEntry()} }, func(Entry, int, usb.OpenOptions) (usb.Port, error) {
		openCalls++
		return protocol.NewSim(), nil
	})
	for _, args := range []map[string]any{
		{"channels": "10"},
		{"channels": "15-12"},
		{"channels": "15", "dwell_ms": 60001.0},
	} {
		_, err := p.Invoke(context.Background(), &pluginv1.InvokeRequest{
			DeviceId: testID, Capability: pluginv1.CapPacketCapture, Method: "scan", Args: scanArgs(t, args),
		})
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("args %v: err = %v, want InvalidArgument", args, err)
		}
	}
	_, err := p.Invoke(context.Background(), &pluginv1.InvokeRequest{
		DeviceId: "0451:16ae@missing", Capability: pluginv1.CapPacketCapture, Method: "scan",
		Args: scanArgs(t, map[string]any{"channels": "15", "dwell_ms": 10.0}),
	})
	if status.Code(err) != codes.NotFound {
		t.Errorf("unknown device err = %v, want NotFound", err)
	}
	if openCalls != 0 {
		t.Fatalf("invalid scan opened device %d times", openCalls)
	}
}

// stopFailPort fails the first N stop requests to exercise cleanup retries.
type stopFailPort struct {
	*protocol.Sim
	stopFailures int
	stopErr      error
}

func (p *stopFailPort) ControlOut(ctx context.Context, rt, req uint8, value, index uint16, data []byte) error {
	if req == protocol.RequestStop && p.stopFailures > 0 {
		p.stopFailures--
		return p.stopErr
	}
	return p.Sim.ControlOut(ctx, rt, req, value, index, data)
}

func TestScanCancellationReportsStopFailureAndRetriesClose(t *testing.T) {
	s := protocol.NewSim()
	s.ReadyPolls = 0
	stopErr := errors.New("stop failed")
	port := &stopFailPort{Sim: s, stopFailures: 1, stopErr: stopErr}
	p := NewWith(func() []Entry { return []Entry{testEntry()} }, func(Entry, int, usb.OpenOptions) (usb.Port, error) {
		return port, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err := p.Invoke(ctx, &pluginv1.InvokeRequest{
		DeviceId: testID, Capability: pluginv1.CapPacketCapture, Method: "scan",
		Args: scanArgs(t, map[string]any{"channels": "15", "dwell_ms": 5000.0}),
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("scan err = %v, want deadline exceeded", err)
	}
	if !strings.Contains(err.Error(), "stop scan channel 15") || !strings.Contains(err.Error(), stopErr.Error()) {
		t.Fatalf("scan err = %v, want joined stop failure", err)
	}
	// The deferred Close retried Stop after the first failure and powered off.
	if s.Receiving() || port.stopFailures != 0 || s.CloseCount() != 1 {
		t.Fatalf("sim after scan: receiving=%v stopFailures=%d closes=%d", s.Receiving(), port.stopFailures, s.CloseCount())
	}
	p.mu.Lock()
	busy := p.busy[testID]
	p.mu.Unlock()
	if busy {
		t.Fatal("failed scan left device busy")
	}
}
