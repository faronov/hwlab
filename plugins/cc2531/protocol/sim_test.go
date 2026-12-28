package protocol

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/faronov/hwlab/internal/usb"
)

func newSimDevice(s *Sim) *Device {
	d := New(s, 0x83)
	d.PollInterval = time.Millisecond
	d.ReadyTimeout = 100 * time.Millisecond
	d.CommandTimeout = 100 * time.Millisecond
	d.StopTimeout = 100 * time.Millisecond
	d.DrainReadTimeout = 2 * time.Millisecond
	return d
}

// longRecord is a type-0 record longer than one 64-byte USB packet, so it can
// be cut at a packet boundary.
func longRecord(t *testing.T) []byte {
	t.Helper()
	rec, err := SimFrame{TimestampTicks: 500, Data: bytes.Repeat([]byte{0x41}, 80), CRCOK: true}.Record()
	if err != nil {
		t.Fatal(err)
	}
	if len(rec) <= 64 {
		t.Fatalf("record length %d, want more than one 64-byte packet", len(rec))
	}
	return rec
}

func TestIdentityKeptAfterStart(t *testing.T) {
	s := NewSim()
	s.ReadyPolls = 0
	d := newSimDevice(s)
	if _, ok := d.Identity(); ok {
		t.Fatal("identity reported before it was read")
	}
	if err := d.Start(context.Background(), 15); err != nil {
		t.Fatal(err)
	}
	id, ok := d.Identity()
	if !ok || id.Hex() != "3125310505000100" || id.ChipID != ChipCC2531 {
		t.Fatalf("identity after Start = %+v, %v", id, ok)
	}
	_ = d.Close(context.Background())
}

func TestStartDiscardsLeftoverBytes(t *testing.T) {
	// Whatever the endpoint still holds when Start runs belongs to an
	// earlier receive. At every cut position, and for a whole leftover
	// record, the next start must parse only its own frame.
	rec := longRecord(t)
	good, err := SimFrame{TimestampTicks: 900, Data: []byte{0x02, 0x00, 0x07}, CRCOK: true}.Record()
	if err != nil {
		t.Fatal(err)
	}
	for cut := 1; cut <= len(rec); cut++ {
		leftover := rec[len(rec)-cut:] // cut == len(rec): a whole record
		s := NewSim()
		s.ReadyPolls = 0
		s.QueueStale(leftover)
		s.QueueRaw(good)
		d := startSim(t, s, 15)
		if d.Discarded() != len(leftover) || s.Stale() != 0 {
			t.Fatalf("cut %d: discarded %d of %d leftover bytes (%d still waiting)", cut, d.Discarded(), len(leftover), s.Stale())
		}
		var frames []Frame
		if err := NewParser().Feed(drainSim(t, s), func(r Record) {
			if r.Type == RecordData {
				frames = append(frames, r.Frame)
			}
		}); err != nil {
			t.Fatalf("cut %d: parser after start: %v", cut, err)
		}
		if len(frames) != 1 || frames[0].TimestampTicks != 900 {
			t.Fatalf("cut %d: frames = %+v, want only the new one", cut, frames)
		}
		_ = d.Close(context.Background())
	}
}

func startSim(t *testing.T, s *Sim, channel int) *Device {
	t.Helper()
	d := newSimDevice(s)
	if err := d.Start(context.Background(), channel); err != nil {
		t.Fatalf("start sim channel %d: %v", channel, err)
	}
	return d
}

func drainSim(t *testing.T, s *Sim) []byte {
	t.Helper()
	var out []byte
	for {
		b, err := s.BulkIn(context.Background(), 0x83, 4096, 2*time.Millisecond)
		if errors.Is(err, usb.ErrTimeout) {
			return out
		}
		if err != nil {
			t.Fatalf("BulkIn: %v", err)
		}
		out = append(out, b...)
	}
}

func TestSimControlStateAndChannelChange(t *testing.T) {
	s := NewSim()
	d := startSim(t, s, 15)
	if s.Channel() != 15 || !s.Powered() || !s.Configured() || !s.Receiving() {
		t.Fatalf("state: channel=%d powered=%v configured=%v receiving=%v", s.Channel(), s.Powered(), s.Configured(), s.Receiving())
	}
	if err := d.Start(context.Background(), 15); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("second start: %v", err)
	}
	if err := d.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.Receiving() || s.Powered() || s.Configured() || s.Channel() != 15 {
		t.Fatalf("after stop: channel=%d powered=%v configured=%v receiving=%v", s.Channel(), s.Powered(), s.Configured(), s.Receiving())
	}
	if err := d.Start(context.Background(), 20); err != nil {
		t.Fatal(err)
	}
	if s.Channel() != 20 || !s.Receiving() {
		t.Fatalf("after retune: channel=%d receiving=%v", s.Channel(), s.Receiving())
	}
	if err := d.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.Receiving() || s.CloseCount() != 1 {
		t.Fatalf("after close: receiving=%v closes=%d", s.Receiving(), s.CloseCount())
	}
}

func TestSimControlRejectsBadSequenceAndChannel(t *testing.T) {
	ctx := context.Background()
	s := NewSim()
	s.ReadyPolls = 0
	// Start before power/configure/channel.
	if err := s.ControlOut(ctx, RequestTypeVendorOut, RequestStart, 0, 0, nil); err == nil {
		t.Fatal("start before configuration succeeded")
	}
	if err := s.ControlOut(ctx, RequestTypeVendorOut, RequestPower, 0, 4, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.ControlOut(ctx, RequestTypeVendorOut, RequestChannel, 0, 0, []byte{10}); err == nil {
		t.Fatal("invalid channel 10 succeeded")
	}
	if err := s.ControlOut(ctx, RequestTypeVendorOut, RequestChannel, 0, 0, []byte{27}); err == nil {
		t.Fatal("invalid channel 27 succeeded")
	}
	if err := s.ControlOut(ctx, RequestTypeVendorOut, RequestConfigure, 0, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.ControlOut(ctx, RequestTypeVendorOut, RequestChannel, 0, 0, []byte{11}); err != nil {
		t.Fatal(err)
	}
	if err := s.ControlOut(ctx, RequestTypeVendorOut, RequestChannel, 0, 1, []byte{1}); err == nil {
		t.Fatal("bad channel select value succeeded")
	}
	if err := s.ControlOut(ctx, RequestTypeVendorOut, RequestChannel, 0, 1, []byte{0}); err != nil {
		t.Fatal(err)
	}
	if err := s.ControlOut(ctx, RequestTypeVendorOut, RequestStart, 0, 0, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ControlIn(ctx, RequestTypeVendorIn, 99, 0, 0, 1); err == nil {
		t.Fatal("unsupported control IN succeeded")
	}
	if err := s.ControlOut(ctx, RequestTypeVendorOut, 99, 0, 0, nil); err == nil {
		t.Fatal("unsupported control OUT succeeded")
	}
	if b, err := s.ControlIn(ctx, RequestTypeVendorIn, RequestReady, 0, 0, 1); err != nil || len(b) != 1 || b[0] != ReadyStatus {
		t.Fatalf("ready response = %x, %v", b, err)
	}
}

func TestSimBulkCoalescedAndFragmented(t *testing.T) {
	frame1 := SimFrame{TimestampTicks: 100, Data: []byte{0x02, 0x00, 0x01}, RSSIRaw: 7, LQI: 106, CRCOK: true}
	frame2 := SimFrame{TimestampTicks: 200, Data: bytes.Repeat([]byte{0xaa}, 10), RSSIRaw: 0x23, LQI: 107, CRCOK: true}
	s := NewSim()
	s.ReadyPolls = 0
	if err := s.QueueFrame(frame1); err != nil {
		t.Fatal(err)
	}
	if err := s.QueueFrame(frame2); err != nil {
		t.Fatal(err)
	}
	d := startSim(t, s, 11)
	defer func() { _ = d.Close(context.Background()) }()
	b, err := s.BulkIn(context.Background(), 0x83, 4096, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	rec1, _ := frame1.Record()
	rec2, _ := frame2.Record()
	if !bytes.Equal(b, append(rec1, rec2...)) {
		t.Fatalf("coalesced bulk = %x, want both records", b)
	}
	// Endpoint must match the descriptor.
	if _, err := s.BulkIn(context.Background(), 0x82, 4096, time.Millisecond); err == nil {
		t.Fatal("wrong bulk IN endpoint accepted")
	}

	// Fragment by MaxRead: one BulkIn returns at most 3 bytes at a time.
	sf := NewSim()
	sf.ReadyPolls = 0
	sf.MaxRead = 3
	if err := sf.QueueFrame(frame1); err != nil {
		t.Fatal(err)
	}
	if err := sf.QueueFrame(frame2); err != nil {
		t.Fatal(err)
	}
	df := startSim(t, sf, 11)
	defer func() { _ = df.Close(context.Background()) }()
	stream := drainSim(t, sf)
	if !bytes.Equal(stream, append(append([]byte(nil), rec1...), rec2...)) {
		t.Fatalf("fragmented stream = %x", stream)
	}
	// Parser reconstructs both records from the fragmented stream.
	p := NewParser()
	var recs []Record
	if err := p.Feed(stream, func(r Record) { recs = append(recs, r) }); err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].Frame.TimestampTicks != 100 || recs[1].Frame.TimestampTicks != 200 {
		t.Fatalf("parsed recs = %+v", recs)
	}
	if chunk, _ := sf.BulkIn(context.Background(), 0x83, 3, 2*time.Millisecond); len(chunk) != 0 {
		t.Fatalf("unexpected trailing chunk %x", chunk)
	}
}

func TestSimPerChannelQueue(t *testing.T) {
	s := NewSim()
	s.ReadyPolls = 0
	f11 := SimFrame{Channel: 11, TimestampTicks: 1, Data: []byte{0x02, 0x00, 0x11}, CRCOK: true}
	f23 := SimFrame{Channel: 23, TimestampTicks: 2, Data: []byte{0x02, 0x00, 0x23}, CRCOK: true}
	if err := s.QueueFrame(f11); err != nil {
		t.Fatal(err)
	}
	if err := s.QueueFrame(f23); err != nil {
		t.Fatal(err)
	}
	d := startSim(t, s, 11)
	stream := drainSim(t, s)
	rec11, _ := f11.Record()
	if !bytes.Equal(stream, rec11) {
		t.Fatalf("channel 11 stream = %x, want %x", stream, rec11)
	}
	if err := d.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background(), 23); err != nil {
		t.Fatal(err)
	}
	stream = drainSim(t, s)
	rec23, _ := f23.Record()
	if !bytes.Equal(stream, rec23) {
		t.Fatalf("channel 23 stream = %x, want %x", stream, rec23)
	}
	if err := d.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSimPerChannelQueuePreferredOverGeneral(t *testing.T) {
	s := NewSim()
	s.ReadyPolls = 0
	general := SimFrame{TimestampTicks: 1, Data: []byte{0x02, 0x00, 0x01}, CRCOK: true}
	ch11 := SimFrame{Channel: 11, TimestampTicks: 2, Data: []byte{0x02, 0x00, 0x11}, CRCOK: true}
	ch23 := SimFrame{Channel: 23, TimestampTicks: 3, Data: []byte{0x02, 0x00, 0x23}, CRCOK: true}
	if err := s.QueueFrame(general); err != nil {
		t.Fatal(err)
	}
	if err := s.QueueFrame(ch11); err != nil {
		t.Fatal(err)
	}
	if err := s.QueueFrame(ch23); err != nil {
		t.Fatal(err)
	}
	d := startSim(t, s, 11)
	defer func() { _ = d.Close(context.Background()) }()
	stream := drainSim(t, s)
	recGeneral, _ := general.Record()
	rec11, _ := ch11.Record()
	rec23, _ := ch23.Record()
	if !bytes.Equal(stream, append(append([]byte(nil), rec11...), recGeneral...)) {
		t.Fatalf("channel 11 stream = %x, want selected-channel record before general record", stream)
	}
	if err := d.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background(), 23); err != nil {
		t.Fatal(err)
	}
	stream = drainSim(t, s)
	if !bytes.Equal(stream, rec23) {
		t.Fatalf("channel 23 stream = %x, want %x", stream, rec23)
	}
}

func TestSimMalformedBadCRCUnknownRecords(t *testing.T) {
	s := NewSim()
	s.ReadyPolls = 0
	bad := SimFrame{TimestampTicks: 155911937, Data: bytes.Repeat([]byte{0x11}, 10), RSSIRaw: 0x10, LQI: 106, CRCOK: false}
	if err := s.QueueFrame(bad); err != nil {
		t.Fatal(err)
	}
	s.QueueRaw([]byte{RecordData, 5, 0, 1, 2, 3, 4, 5}) // malformed short data record
	s.QueueRaw([]byte{0x7f, 2, 0, 0xaa, 0xbb})          // unknown type
	s.QueueTick(0x04)
	d := startSim(t, s, 15)
	defer func() { _ = d.Close(context.Background()) }()
	stream := drainSim(t, s)
	p := NewParser()
	if err := p.Feed(stream, func(Record) {}); err != nil {
		t.Fatal(err)
	}
	st := p.Stats()
	if st.Frames != 1 || st.BadCRC != 1 || st.Ticks != 1 || st.Malformed != 1 || st.Unknown != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestSimRolloverStream(t *testing.T) {
	s := NewSim()
	s.ReadyPolls = 0
	before := SimFrame{TimestampTicks: 4291075526, Data: []byte{0x02, 0x00, 0x01}, RSSIRaw: 8, LQI: 107, CRCOK: true}
	after := SimFrame{TimestampTicks: 12159682, Data: []byte{0x02, 0x00, 0x02}, RSSIRaw: 8, LQI: 106, CRCOK: true}
	for _, f := range []SimFrame{before} {
		if err := s.QueueFrame(f); err != nil {
			t.Fatal(err)
		}
	}
	s.QueueTick(0xfc)
	s.QueueTick(0x00)
	if err := s.QueueFrame(after); err != nil {
		t.Fatal(err)
	}
	s.QueueTick(0x04)
	d := startSim(t, s, 15)
	defer func() { _ = d.Close(context.Background()) }()
	stream := drainSim(t, s)
	p := NewParser()
	tm := NewTimer()
	var ext []uint64
	err := p.Feed(stream, func(r Record) {
		if r.Type == RecordTick {
			tm.ObserveTick(r.Tick)
		} else {
			ext = append(ext, tm.Extend(r.Frame.TimestampTicks))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ext) != 2 || ext[0] != 4291075526 || ext[1] != TickWrapTicks+12159682 || tm.Wraps() != 1 {
		t.Fatalf("extended = %v wraps=%d", ext, tm.Wraps())
	}
}

func TestSimTimeoutDisconnectClose(t *testing.T) {
	ctx := context.Background()
	s := NewSim()
	s.ReadyPolls = 0
	d := startSim(t, s, 15)
	// No queued records: read timeout.
	if _, err := s.BulkIn(ctx, 0x83, 16, 5*time.Millisecond); !errors.Is(err, usb.ErrTimeout) {
		t.Fatalf("empty BulkIn err = %v, want ErrTimeout", err)
	}
	// Cancelled context interrupts immediately.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.BulkIn(cctx, 0x83, 16, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled BulkIn err = %v, want context.Canceled", err)
	}
	// Waiting BulkIn wakes when a record is queued.
	go func() {
		time.Sleep(5 * time.Millisecond)
		_ = s.QueueFrame(SimFrame{TimestampTicks: 1, Data: []byte{0x02, 0x00, 0x01}, CRCOK: true})
	}()
	if b, err := s.BulkIn(ctx, 0x83, 16, 200*time.Millisecond); err != nil || len(b) == 0 {
		t.Fatalf("wait for queued record: %x, %v", b, err)
	}
	// Disconnect after one successful delivery.
	s.DisconnectAfter = 1
	_ = s.QueueFrame(SimFrame{TimestampTicks: 2, Data: []byte{0x02, 0x00, 0x02}, CRCOK: true})
	if _, err := s.BulkIn(ctx, 0x83, 16, time.Millisecond); err != nil {
		t.Fatalf("delivery before disconnect: %v", err)
	}
	if _, err := s.BulkIn(ctx, 0x83, 16, time.Millisecond); !errors.Is(err, usb.ErrDisconnected) {
		t.Fatalf("after disconnect err = %v, want ErrDisconnected", err)
	}
	if _, err := s.ControlIn(ctx, RequestTypeVendorIn, RequestIdentity, 0, 0, 256); !errors.Is(err, usb.ErrDisconnected) {
		t.Fatalf("control after disconnect err = %v", err)
	}
	_ = d.Close(ctx)

	// Close is idempotent and rejects further transfers.
	sc := NewSim()
	sc.ReadyPolls = 0
	dc := startSim(t, sc, 11)
	_ = dc.Close(ctx)
	if sc.CloseCount() != 1 {
		t.Fatalf("close count = %d", sc.CloseCount())
	}
	if _, err := sc.BulkIn(ctx, 0x83, 16, time.Millisecond); !errors.Is(err, usb.ErrClosed) {
		t.Fatalf("after close BulkIn err = %v", err)
	}
	if _, err := sc.ControlIn(ctx, RequestTypeVendorIn, RequestIdentity, 0, 0, 256); !errors.Is(err, usb.ErrClosed) {
		t.Fatalf("after close ControlIn err = %v", err)
	}
	_ = sc.Close()
	if sc.CloseCount() != 1 {
		t.Fatalf("second close changed count to %d", sc.CloseCount())
	}
}

func TestSimQueueFrameValidation(t *testing.T) {
	s := NewSim()
	if err := s.QueueFrame(SimFrame{Data: []byte{1, 2}}); err == nil {
		t.Fatal("short frame accepted")
	}
	if err := s.QueueFrame(SimFrame{Data: []byte{2, 0, 1}, LQI: 128}); err == nil {
		t.Fatal("LQI > 127 accepted")
	}
}
