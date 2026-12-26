package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type fixtureRecord struct {
	Name string `json:"name"`
	Hex  string `json:"hex"`
}

type protocolFixture struct {
	Records   []fixtureRecord `json:"records"`
	StreamHex string          `json:"stream_hex"`
}

func loadFixture(t *testing.T) protocolFixture {
	t.Helper()
	path := filepath.Join("..", "..", "..", "testdata", "real-cc2531-sniffer", "protocol.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f protocolFixture
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if f.StreamHex == "" {
		t.Fatal("fixture has no stream_hex")
	}
	return f
}

func decodeHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func collect(t *testing.T, p *Parser, stream []byte, chunk int) []Record {
	t.Helper()
	var out []Record
	emit := func(r Record) { out = append(out, r) }
	if chunk <= 0 {
		chunk = len(stream)
	}
	for len(stream) > 0 {
		n := min(chunk, len(stream))
		if err := p.Feed(stream[:n], emit); err != nil {
			t.Fatalf("Feed: %v", err)
		}
		stream = stream[n:]
	}
	return out
}

func checkFixtureRecords(t *testing.T, recs []Record) {
	t.Helper()
	if len(recs) != 9 {
		t.Fatalf("got %d records, want 9", len(recs))
	}
	wantTypes := []uint8{RecordData, RecordData, RecordData, RecordData, RecordTick, RecordData, RecordTick, RecordData, RecordTick}
	for i, r := range recs {
		if r.Type != wantTypes[i] {
			t.Fatalf("record %d type = %d, want %d", i, r.Type, wantTypes[i])
		}
	}

	// Data records in fixture order.
	type frameWant struct {
		idx     int
		ticks   uint32
		rssiRaw int8
		rssi    int
		lqi     uint8
		crcOK   bool
		len     int
	}
	for _, w := range []frameWant{
		{0, 6528102, 7, -66, 107, true, 10},
		{1, 6552674, 0x23, -38, 107, true, 3},
		{2, 11038042, 0x24, -37, 107, true, 93},
		{3, 155911937, 0x10, -57, 106, false, 10},
		{5, 4291075526, 0x08, -65, 107, true, 10},
		{7, 12159682, 0x08, -65, 106, true, 10},
	} {
		f := recs[w.idx].Frame
		if f.TimestampTicks != w.ticks || f.RSSIRaw != w.rssiRaw || f.RSSI != w.rssi ||
			f.LQI != w.lqi || f.CRCOK != w.crcOK || len(f.Data) != w.len {
			t.Errorf("frame %d = %+v (len %d), want %+v", w.idx, f, len(f.Data), w)
		}
	}
	for i, wantTick := range []uint8{0xfc, 0x00, 0x04} {
		if got := recs[4+i*2].Tick; got != wantTick {
			t.Errorf("tick %d = 0x%02x, want 0x%02x", i, got, wantTick)
		}
	}
}

func TestParserFixtureWholeAndSplit(t *testing.T) {
	f := loadFixture(t)
	stream := decodeHex(t, f.StreamHex)

	for _, chunk := range []int{0, 1, 2, 3, 7, 13, len(stream)} {
		p := NewParser()
		recs := collect(t, p, stream, chunk)
		checkFixtureRecords(t, recs)
		st := p.Stats()
		if st.Frames != 6 || st.Ticks != 3 || st.BadCRC != 1 || st.Malformed != 0 || st.Unknown != 0 {
			t.Errorf("chunk %d: stats = %+v", chunk, st)
		}
	}
}

func TestParserCopiesFrameData(t *testing.T) {
	f := loadFixture(t)
	// Use the first record's data and verify that mutating the input after
	// Feed does not change the emitted frame.
	stream := decodeHex(t, f.Records[0].Hex)
	p := NewParser()
	var got [][]byte
	if err := p.Feed(stream, func(r Record) {
		got = append(got, r.Frame.Data)
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d records", len(got))
	}
	before := append([]byte(nil), got[0]...)
	for i := range stream {
		stream[i] = 0xff
	}
	if !bytes.Equal(got[0], before) {
		t.Fatalf("frame data aliases input: %x vs %x", got[0], before)
	}
}

func recordData(t *testing.T, ts uint32, frame []byte, status1, status2 byte) []byte {
	t.Helper()
	payload := make([]byte, 0, 4+1+len(frame)+2)
	payload = binary.LittleEndian.AppendUint32(payload, ts)
	payload = append(payload, byte(len(frame)+2))
	payload = append(payload, frame...)
	payload = append(payload, status1, status2)
	out := make([]byte, 0, 3+len(payload))
	out = append(out, RecordData, byte(len(payload)), byte(len(payload)>>8))
	return append(out, payload...)
}

func recordTick(v uint8) []byte {
	return []byte{RecordTick, 1, 0, v}
}

func TestParserMalformedAndUnknownAreCounted(t *testing.T) {
	validFrame := recordData(t, 1234, []byte{0x02, 0x00, 0x42}, 0x07, 0xea)
	validTick := recordTick(0x04)

	// Short data payload (4 timestamp + 1 wpan_len).
	short := []byte{RecordData, 5, 0, 1, 2, 3, 4, 5}
	// wpan_len says 6 but only 5 bytes follow it (payload len 10).
	mismatch := []byte{RecordData, 10, 0, 1, 2, 3, 4, 6, 0x02, 0x00, 0x42, 0, 0}
	// wpan_len below the minimum of 5 (payload len 4+1+4 = 9).
	tooSmall := []byte{RecordData, 9, 0, 1, 2, 3, 4, 4, 0x02, 0x00, 0x42, 0x00}
	// Tick record with a two-byte payload instead of one.
	badTick := []byte{RecordTick, 2, 0, 0x04, 0x00}
	// Unknown type with a valid length is skipped, not malformed.
	unknown := []byte{0x7f, 3, 0, 0xaa, 0xbb, 0xcc}

	var stream []byte
	for _, r := range [][]byte{short, mismatch, tooSmall, badTick, unknown, validTick, validFrame} {
		stream = append(stream, r...)
	}
	p := NewParser()
	recs := collect(t, p, stream, 5)
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2: %+v", len(recs), recs)
	}
	if recs[0].Type != RecordTick || recs[0].Tick != 0x04 || recs[1].Type != RecordData || recs[1].Frame.TimestampTicks != 1234 {
		t.Fatalf("records = %+v", recs)
	}
	st := p.Stats()
	if st.Malformed != 4 || st.Unknown != 1 || st.Ticks != 1 || st.Frames != 1 || st.BadCRC != 0 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestParserFrameBoundsAndRSSI(t *testing.T) {
	// Minimum frame: 3-byte ACK, raw RSSI 0xe7 = -25 => -98 dBm, CRC OK, LQI 0x6a.
	minRec := recordData(t, 1, []byte{0x02, 0x00, 0x01}, 0xe7, 0xea)
	// Maximum frame: 125 bytes (wpan_len 127).
	maxFrame := bytes.Repeat([]byte{0xaa}, MaxFrameLen)
	maxRec := recordData(t, 2, maxFrame, 0x22, 0x7f) // raw 0x22 = 34 => -39 dBm, CRC bad

	p := NewParser()
	var recs []Record
	emit := func(r Record) { recs = append(recs, r) }
	if err := p.Feed(append(minRec, maxRec...), emit); err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2", len(recs))
	}
	f0, f1 := recs[0].Frame, recs[1].Frame
	if len(f0.Data) != MinFrameLen || f0.RSSIRaw != -25 || f0.RSSI != -98 || f0.LQI != 0x6a || !f0.CRCOK {
		t.Fatalf("min frame = %+v", f0)
	}
	if len(f1.Data) != MaxFrameLen || f1.RSSIRaw != 0x22 || f1.RSSI != -39 || f1.LQI != 0x7f || f1.CRCOK {
		t.Fatalf("max frame = %+v", f1)
	}
	if st := p.Stats(); st.Frames != 2 || st.BadCRC != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestParserInvalidHeaderLength(t *testing.T) {
	p := NewParser()
	// Type 0 with payload length 65535 exceeds the protocol maximum.
	err := p.Feed([]byte{RecordData, 0xff, 0xff}, func(Record) {})
	if !errors.Is(err, ErrRecordLength) {
		t.Fatalf("err = %v, want ErrRecordLength", err)
	}
	if st := p.Stats(); st.Malformed != 1 {
		t.Fatalf("stats = %+v", st)
	}
	// The parser had to drop its buffer, but it accepts a fresh valid record.
	var got []Record
	if err := p.Feed(recordTick(0x08), func(r Record) { got = append(got, r) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Tick != 0x08 {
		t.Fatalf("after reset: %+v", got)
	}
}

func TestParserPartialHeaderAndRecord(t *testing.T) {
	rec := recordTick(0x0c)
	p := NewParser()
	var got []Record
	emit := func(r Record) { got = append(got, r) }
	for i, b := range rec {
		if err := p.Feed([]byte{b}, emit); err != nil {
			t.Fatal(err)
		}
		if i < len(rec)-1 && len(got) != 0 {
			t.Fatalf("emitted after byte %d: %+v", i, got)
		}
	}
	if len(got) != 1 || got[0].Tick != 0x0c {
		t.Fatalf("records = %+v", got)
	}
}
