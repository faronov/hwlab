package progarg

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseUint(t *testing.T) {
	for in, want := range map[string]uint64{"0": 0, " 16 ": 16, "100000": 100000, "0x10": 16, "0XfF": 255, "0x0010": 16, "0xffffffffffffffff": math.MaxUint64} {
		if got, err := ParseUint(in); err != nil || got != want {
			t.Errorf("%q -> %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "-1", "+1", "0x", "0x-1", "0x10000000000000000", "18446744073709551616", "abc", "1.5", "1e3", "1_000", "0b1", "0o7", "FF"} {
		if got, err := ParseUint(in); err == nil {
			t.Errorf("%q accepted as %d", in, got)
		}
	}
	for _, in := range []string{"0100000", "00", "0010", "0_1", "0o17", "0b1"} {
		if _, err := ParseUint(in); !errors.Is(err, ErrLeadingZero) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestLoadAddress(t *testing.T) {
	for _, c := range []struct {
		args  map[string]any
		want  uint64
		given bool
	}{
		{nil, 0, false},
		{map[string]any{"address": nil}, 0, false},
		{map[string]any{"address": "0x8000"}, 0x8000, true},
		{map[string]any{"base": 32768.0}, 0x8000, true},
		{map[string]any{"base": "32768", "address": "0x8000"}, 0x8000, true},
	} {
		if n, given, err := LoadAddress(c.args, math.MaxUint32); err != nil || n != c.want || given != c.given {
			t.Errorf("%v: 0x%x %v %v", c.args, n, given, err)
		}
	}
	for _, bad := range []map[string]any{
		{"address": "0x0", "base": "0x8000"}, {"base": 1.5}, {"address": -4.0}, {"base": "0x100000000"}, {"address": true}, {"address": math.NaN()}, {"address": 1e300},
	} {
		if n, _, err := LoadAddress(bad, math.MaxUint32); err == nil {
			t.Errorf("%v accepted as 0x%x", bad, n)
		}
	}
}

func TestDetect(t *testing.T) {
	bin := bytes.Repeat([]byte{0x00, 0x20, 0x01, 0x3A, 0x0A}, 100)
	dfu := append(append([]byte(nil), bin...), 0xFF, 0xFF, 0xFF, 0xFF, 0x83, 0x04, 0x00, 0x01, 'U', 'F', 'D', 16)
	crc := ^crc32.ChecksumIEEE(dfu)
	dfu = append(dfu, byte(crc), byte(crc>>8), byte(crc>>16), byte(crc>>24))
	broken := append([]byte(nil), dfu...)
	broken[0] ^= 1
	for _, c := range []struct {
		in   string
		want Format
	}{
		{string(bin), Raw}, {"", Raw}, {":", Raw}, {":00000001FF", IntelHEX},
		{"\xef\xbb\xbf\r\n:00000001FF\r\n", IntelHEX},
		{"; built by hand\n:0400000001020304F2\n", IntelHEX},
		{":040000000102zz04F2\n:0400000001020304F2\n", IntelHEX},
		{"S00600004844521B\n", SRecord},
		{"@8000\n31 40 00 03\nq\n", TITXT},
		{`{"settings": ":not hex"}`, Raw},
		{string(dfu), DFUSuffix}, {string(broken), Raw},
	} {
		if got := Detect([]byte(c.in)); got != c.want {
			t.Errorf("%.20q: %q, want %q", c.in, got, c.want)
		}
	}
	if CheckRaw("x", []byte("PK\x03\x04...."), true) != nil || CheckRaw("x", []byte("\x7fELF...."), true) == nil {
		t.Error("a deliberate raw write may carry an archive, never an ELF")
	}
}

// record is a data record of n zero bytes.
func record(addr uint16, n int) string {
	b := append([]byte{byte(n), byte(addr >> 8), byte(addr), 0}, make([]byte, n)...)
	var sum byte
	for _, v := range b {
		sum += v
	}
	return ":" + hex.EncodeToString(append(b, -sum)) + "\n"
}

func TestParseHexKeepsSegments(t *testing.T) {
	segs, err := ParseHex([]byte(":020000040800F2\n:0400100009090909C8\r\n:0400000001020304F2\n:0400040005060708DE\n:04000005080001C925\n:00000001FF\n"), 64)
	if err != nil || len(segs) != 2 || segs[0].Addr != 0x08000000 || hex.EncodeToString(segs[0].Data) != "0102030405060708" || segs[1].Addr != 0x08000010 {
		t.Fatalf("%+v %v", segs, err)
	}
	for name, in := range map[string]string{
		"checksum":    ":0400000001020304F3\n:00000001FF\n",
		"truncated":   ":0400000001020304F2\n",
		"overlap":     ":0400000001020304F2\n:0400020001020304F0\n:00000001FF\n",
		"no colon":    "0400000001020304F2\n:00000001FF\n",
		"after EOF":   ":00000001FF\n:0400000001020304F2\n",
		"empty":       ":00000001FF\n",
		"record type": ":0100000600F9\n:00000001FF\n",
		"past 4 GiB":  ":02000004FFFFFC\n:04FFFE0001020304F5\n:00000001FF\n",
		"too large":   record(0, 40) + record(40, 40) + ":00000001FF\n",
	} {
		if s, err := ParseHex([]byte(in), 64); err == nil {
			t.Errorf("%s accepted: %+v", name, s)
		}
	}
	if _, err := ParseHex([]byte(record(0, 40)+record(40, 24)+":00000001FF\n"), 64); err != nil {
		t.Errorf("exactly the limit: %v", err)
	}
}

func TestLoadSegments(t *testing.T) {
	file := func(name, s string) string {
		f := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(f, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return f
	}
	const ihex = ":0410000001020304E2\n:00000001FF\n"
	at := func(a string) map[string]any { return map[string]any{"base": a} }
	for _, name := range []string{"a.hex", "a.ihex", "a.bin", "a"} {
		if s, f, err := LoadSegments(file(name, ihex), nil, nil, 1024); err != nil || f != IntelHEX || s[0].Addr != 0x1000 {
			t.Errorf("%s: %+v %q %v", name, s, f, err)
		}
	}
	if s, f, err := LoadSegments(file("a.bin", "\x01\x02"), at("0x4000"), nil, 1024); err != nil || f != Raw || s[0].Addr != 0x4000 {
		t.Errorf("raw: %+v %q %v", s, f, err)
	}
	for what, c := range map[string]struct {
		path string
		args map[string]any
	}{
		"hex with a base":        {file("a.hex", ihex), at("0x4000")},
		"raw without an address": {file("a.bin", "\x01\x02"), nil},
		"raw bytes named hex":    {file("a.hex", "\x01\x02"), nil},
		"ELF named hex":          {file("a.hex", "\x7fELF\x01\x01"), nil},
		"too big":                {file("a.bin", strings.Repeat("a", 1025)), at("0")},
		"missing":                {filepath.Join(t.TempDir(), "no.bin"), at("0")},
		"directory":              {t.TempDir(), at("0")},
	} {
		if s, _, err := LoadSegments(c.path, c.args, nil, 1024); err == nil {
			t.Errorf("%s accepted: %+v", what, s)
		}
	}
}

// A hex file is longer than the flash: it must be named for what it is, not
// refused as too large (which invites a bigger --length).
func TestContainerIsNamedBeforeTheSize(t *testing.T) {
	f := filepath.Join(t.TempDir(), "a.bin")
	if err := os.WriteFile(f, []byte(strings.Repeat(":0400000001020304F2\n", 1000)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRawFile(f, 16, false); err == nil || !strings.Contains(err.Error(), "Intel HEX") {
		t.Fatal(err)
	}
}

func FuzzParseUint(f *testing.F) {
	for _, s := range []string{"0", "0100", "0x10", "1_0", " 7", "0b1", "-0"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		n, err := ParseUint(s)
		if err != nil {
			return
		}
		if m, err := ParseUint(Canonical(n)); err != nil || m != n {
			t.Fatalf("%q -> %d -> %q -> %d %v", s, n, Canonical(n), m, err)
		}
		// Whatever is accepted, any reader (base 0 or 10) agrees on.
		var v uint64
		if _, err := fmt.Sscan(s, &v); err != nil || v != n {
			t.Fatalf("%q: Go reads %d (%v), ParseUint %d", s, v, err, n)
		}
	})
}

func FuzzParseHex(f *testing.F) {
	f.Add([]byte(":020000040800F2\n:0400000001020304F2\n:00000001FF\n"))
	f.Add([]byte(":02000002100EDE\n:0400000001020304F2\n:00000001FF\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		const max = 4096
		segs, err := ParseHex(b, max)
		if err != nil {
			return
		}
		total, end := 0, uint64(0)
		for i, s := range segs {
			if len(s.Data) == 0 || i > 0 && s.Addr <= end || s.End() > 1<<32 {
				t.Fatalf("segment %d: 0x%x+%d after 0x%x", i, s.Addr, len(s.Data), end)
			}
			total, end = total+len(s.Data), s.End()
		}
		if total == 0 || total > max {
			t.Fatalf("%d bytes", total)
		}
		if Detect(b) != IntelHEX && len(b) < headLength && !bytes.ContainsAny(b, "\x00\x7f") && bytes.Count(b, []byte("\n")) < 16 {
			for _, c := range b {
				if c != '\n' && c != '\r' && c != '\t' && (c < 0x20 || c > 0x7E) {
					return
				}
			}
			t.Fatalf("parsed as Intel HEX but not detected: %q", b)
		}
	})
}

func FuzzDetect(f *testing.F) {
	f.Add([]byte("\x7fELF"))
	f.Add([]byte("@80\n00 01\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if (CheckRaw("x", b, false) == nil) != (Detect(b) == Raw) {
			t.Fatal("CheckRaw and Detect disagree")
		}
	})
}
