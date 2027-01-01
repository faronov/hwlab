package protocol

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

// The lines are the examples of UM2269 4.3.2 and 4.5, or follow 4.2.3.
func TestParseAnswer(t *testing.T) {
	for _, c := range []struct {
		cmd, line string
		kind      Answer
		value     string
	}{
		{"powershield", "PowerShield > ack powershield 540619864-1110659081-4784204", Ack, "540619864-1110659081-4784204"},
		{"version", "PowerShield > ack version: 1.0.0", Ack, "1.0.0"},
		{"volt 3300-3", "PowerShield > ack volt 3300 m", Ack, "3300 m"},
		{"pwrend off", "PowerShield > pwrend off", Ack, ""},
		{"status", "PowerShield > ack status error: overcurrent", Ack, "error: overcurrent"},
		{"volt get", "ack volt get 3300 m", Ack, "3300 m"},
		{"freq 7", "PowerShield > err freq 7", Refused, "7"},
		{"start", "PowerShield > err", Refused, ""},
		// The echo of a command, or a late answer to another one.
		{"volt 3300-3", "PowerShield > volt 3300-3", Unrelated, ""},
		{"pwr off", "PowerShield > ack stop", Unrelated, ""},
		{"start", "error: something in a stream", Unrelated, ""},
		// The end of a binary stream in front of the prompt.
		{"pwr off", "\xf0\xf4\xff\xff\x12PowerShield > ack pwr off", Ack, "off"},
	} {
		if kind, value := ParseAnswer(c.cmd, c.line); kind != c.kind || value != c.value {
			t.Errorf("%q to %q: %v %q, want %v %q", c.line, c.cmd, kind, value, c.kind, c.value)
		}
	}
}

func TestParseMillivolts(t *testing.T) {
	for s, want := range map[string]int{"3300 m": 3300, "3300m": 3300, "3300-3": 3300, "3300-03": 3300, "0018-01": 1800, "3.3": 3300, "1800 mV": 1800, "1800": 1800, "1800000 u": 1800} {
		if mv, ok := ParseMillivolts(s); !ok || mv != want {
			t.Errorf("%q: %d %v, want %d", s, mv, ok, want)
		}
	}
	if mv, ok := ParseMillivolts("no value"); ok {
		t.Errorf("made up %d mV", mv)
	}
}

// stream is an acquisition with every kind of frame. The timestamp 65535 ms and
// the temperature -1 contain the end mark of a frame.
var stream = slices.Concat(
	[]byte("PowerShield > \r\n"),
	[]byte{0xF0, 0xF3, 0, 0, 0, 0, 0, 0xFF, 0xFF},
	[]byte{0xF0, 0xF9, 1, 0xFF, 0xFF},
	[]byte{0x52, 0xA0, 0x31, 0x45}, // 640.9 uA and 79.35 mA (4.4.2)
	[]byte{0xF0, 0xF3, 0, 0, 0xFF, 0xFF, 7, 0xFF, 0xFF},
	[]byte{0xF0, 0xF8, 0xFF, 0xFF, 0xFF, 0xFF},
	[]byte{0xF0, 0xF1}, []byte("voltage drop\r\n"), []byte{0xFF, 0xFF},
	[]byte{0x80, 0xFF, 0x0F, 0xFF}, // 59 nA and a value beyond int32
	[]byte{0xF0, 0xF1, 0, 0, 1, 0xFF, 0xFF},
	[]byte{0xF0, 0xF4, 0xFF, 0xFF},
	[]byte("\r\nsummary beg\r\n0001-09\r\n"),
)

// However the bytes are cut, the result is the same.
func TestDecoderAtEveryCut(t *testing.T) {
	want := []string{
		"{0 0 0 false}", "{true}", "640869", "79345703", "{65535 7 2 true}", "{voltage drop true}", "59", "2147483647",
		"{[240 241 0 0 1 255 255]}", "{}",
	}
	for size := 1; size <= len(stream); size++ {
		var got []string
		d := Decoder{Sample: func(nA int32) { got = append(got, fmt.Sprint(nA)) }, Meta: func(m Meta) { got = append(got, fmt.Sprint(m)) }}
		for part := range slices.Chunk(stream, size) {
			if err := d.Feed(part); err != nil {
				t.Fatalf("cut at %d: %v", size, err)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("cut at %d:\n got %q\nwant %q", size, got, want)
		}
		if !d.Ended() || d.Samples != 4 || d.Above != 2 || d.Below != 1 || d.Clipped != 1 || d.Skipped != 0 {
			t.Fatalf("cut at %d: %+v ended %v", size, d.Quality, d.Ended())
		}
	}
}

// Bytes that are neither a sample nor a documented frame end the decoding: a
// stream that is off by one byte would otherwise give plausible currents.
func TestDecoderRefusesBrokenFraming(t *testing.T) {
	sync := []byte{0xF0, 0xF3, 0, 0, 0, 0, 0, 0xFF, 0xFF}
	for name, tail := range map[string][]byte{
		"reserved exponent": {0xF5, 0x12}, "unknown tag": {0xF0, 0x12}, "bad frame end": {0xF0, 0xF4, 0x12, 0x34},
		"endless text": append([]byte{0xF0, 0xF1}, make([]byte, 600)...),
	} {
		d := Decoder{}
		if err := d.Feed(slices.Concat(sync, tail)); !errors.Is(err, ErrFraming) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// After "stop" a text answer between two samples is not data, even with an odd
// length; before it the same bytes are.
func TestDecoderSkipsTheAnswerToStop(t *testing.T) {
	in := slices.Concat([]byte{0xF0, 0xF3, 0, 0, 0, 0, 0, 0xFF, 0xFF, 0x52, 0xA0}, []byte("\r\nPowerShield > ack stop \r\n"),
		[]byte{0x52, 0xA0, 0xF0, 0xF4, 0xFF, 0xFF})
	for size := 1; size <= len(in); size++ {
		d := Decoder{}
		d.Stopping()
		for part := range slices.Chunk(in, size) {
			if err := d.Feed(part); err != nil {
				t.Fatal(err)
			}
		}
		if d.Samples != 2 || !d.Ended() {
			t.Fatalf("cut at %d: %d samples, ended %v", size, d.Samples, d.Ended())
		}
	}
}

func TestTimebase(t *testing.T) {
	b := Timebase{Rate: 100_000}
	b.Stamp(Timestamp{})
	feed := func(n int, ms uint32) int64 {
		b.Next += int64(n)
		return b.Stamp(Timestamp{Ms: ms, SinceLast: n, HasPrevious: true})
	}
	// A time with a resolution of 1 ms that is not rounded up is no loss.
	if gap := feed(1000, 9); gap != 0 || b.Short != 0 {
		t.Fatalf("gap %d: %+v", gap, b)
	}
	// 60 samples are less than the clock can show, but not silent.
	if gap := feed(940, 20); gap != 0 || b.Short != 1 || b.ShortBy != 60 {
		t.Fatalf("gap %d: %+v", gap, b)
	}
	if gap := feed(500, 30); gap != 560 || b.Next != 3000 || b.Lost != 560 || b.Gaps != 1 {
		t.Fatalf("gap %d: %+v", gap, b)
	}
	if gap := feed(1000, 31); gap != 0 || b.Surplus != 1 {
		t.Fatalf("gap %d: %+v", gap, b)
	}
}
