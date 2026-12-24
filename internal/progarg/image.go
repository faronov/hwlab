package progarg

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Format is what the bytes of a file are, whatever its name says.
type Format string

// Raw is anything without a recognised container: bytes that may go to flash
// as they are. The others are containers whose bytes are not a memory image.
const (
	Raw        Format = ""
	IntelHEX   Format = "Intel HEX"
	SRecord    Format = "Motorola S-record"
	TITXT      Format = "TI-TXT hex"
	ELF        Format = "ELF"
	Archive    Format = "ar library"
	UF2        Format = "UF2"
	DfuSe      Format = "DfuSe (.dfu)"
	DFUSuffix  Format = "DFU file with a suffix"
	GBL        Format = "Silicon Labs GBL"
	ZigbeeOTA  Format = "Zigbee OTA"
	ZIP        Format = "ZIP"
	GZIP       Format = "gzip"
	headLength        = 4096
)

// binaries recognises a container by its structure. A magic number alone
// proves nothing: any data may start with two or four bytes like these.
var binaries = []struct {
	f  Format
	is func(b []byte) bool
}{
	{ELF, func(b []byte) bool { // class, byte order, version
		return len(b) >= 52 && string(b[:4]) == "\x7fELF" && (b[4] == 1 || b[4] == 2) && (b[5] == 1 || b[5] == 2) && b[6] == 1
	}},
	{Archive, func(b []byte) bool { return bytes.HasPrefix(b, []byte("!<arch>\n")) }},
	{UF2, func(b []byte) bool { // 512-byte blocks with three magic words
		return len(b) >= 512 && len(b)%512 == 0 && string(b[:8]) == "UF2\n\x57\x51\x5d\x9e" && string(b[508:512]) == "\x30\x6f\xb1\x0a"
	}},
	{DfuSe, func(b []byte) bool { // version 1, image size without the suffix
		return len(b) >= 11+16 && string(b[:6]) == "DfuSe\x01" && int64(le32(b, 6)) == int64(len(b))-16
	}},
	{DFUSuffix, func(b []byte) bool {
		n := len(b)
		return n > 16 && string(b[n-8:n-5]) == "UFD" && b[n-5] == 16 && le32(b, n-4) == ^crc32.ChecksumIEEE(b[:n-4])
	}},
	{GBL, func(b []byte) bool { // header tag of 8 bytes, format version 3
		return len(b) >= 16 && le32(b, 0) == 0x03A617EB && le32(b, 4) == 8 && le32(b, 8)>>24 == 3
	}},
	{ZigbeeOTA, func(b []byte) bool { // header length and total size
		return len(b) >= 56 && le32(b, 0) == 0x0BEEF11E && b[6] >= 56 && b[7] == 0 && int64(le32(b, 52)) == int64(len(b))
	}},
	{ZIP, func(b []byte) bool {
		_, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		return err == nil && bytes.HasPrefix(b, []byte("PK\x03\x04"))
	}},
	{GZIP, func(b []byte) bool {
		if len(b) < 18 || b[0] != 0x1F || b[1] != 0x8B {
			return false
		}
		r, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return false
		}
		_, err = io.CopyN(io.Discard, r, 64<<10)
		return err == nil || errors.Is(err, io.EOF)
	}},
}

func le32(b []byte, off int) uint32 { return binary.LittleEndian.Uint32(b[off:]) }

var (
	hexLine  = regexp.MustCompile(`^:(?:[0-9A-Fa-f]{2}){5,}$`)
	srecLine = regexp.MustCompile(`^S[0-9](?:[0-9A-Fa-f]{2}){4,}$`)
	txtAddr  = regexp.MustCompile(`^@[0-9A-Fa-f]{2,8}$`)
	txtData  = regexp.MustCompile(`^[0-9A-Fa-f]{2}( [0-9A-Fa-f]{2})*$`)
)

// Detect names the container b is, by content.
func Detect(b []byte) Format {
	for _, c := range binaries {
		if c.is(b) {
			return c.f
		}
	}
	return detectText(b)
}

// detectText recognises the hex text formats by one well-formed line among
// the first ones, so a comment, a byte-order mark or a damaged first record
// does not turn a hex file into raw bytes.
func detectText(b []byte) Format {
	b = bytes.TrimLeft(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), " \t\r\n")
	if len(b) > headLength {
		b = b[:headLength]
	}
	prev := ""
	for i := 0; i < 32 && len(b) > 0; i++ {
		var line []byte
		if j := bytes.IndexAny(b, "\r\n"); j >= 0 {
			line, b = b[:j], b[j+1:]
		} else {
			line, b = b, nil
		}
		for _, c := range line {
			if c != '\t' && (c < 0x20 || c > 0x7E) {
				return Raw
			}
		}
		t := strings.TrimSpace(string(line))
		switch {
		case t == "":
			continue
		case hexLine.MatchString(t):
			return IntelHEX
		case srecLine.MatchString(t):
			return SRecord
		case txtAddr.MatchString(prev) && txtData.MatchString(t):
			return TITXT
		}
		prev = t
	}
	return Raw
}

// hexName reports a file name that promises a hex text file.
func hexName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".hex", ".ihex", ".ihx":
		return true
	}
	return false
}

// CheckRaw refuses a container, or a file named like one, where raw bytes are
// wanted.
func CheckRaw(name string, b []byte) error {
	f := Detect(b)
	if f == Raw {
		if hexName(name) {
			return fmt.Errorf("%s is named like an Intel HEX file but its content is none: check the file, or pass raw=true to take it as raw bytes", name)
		}
		return nil
	}
	return fmt.Errorf("%s is a %s file by its content, not raw flash bytes: writing it would put the container itself into flash. Convert it to a raw .bin first (objcopy -O binary, or take the image out of the package); raw=true takes it as it is", name, f)
}

// ReadFile reads a regular file of 1..max bytes.
func ReadFile(path string, max int) ([]byte, error) {
	return read(path, max, nil)
}

// ReadRawFile is ReadFile plus CheckRaw unless raw. Hex text is judged before
// the size: it is longer than the flash it describes.
func ReadRawFile(path string, max int, raw bool) ([]byte, error) {
	if raw {
		return ReadFile(path, max)
	}
	b, err := read(path, max, func(head []byte) error {
		if detectText(head) == Raw {
			return nil
		}
		return CheckRaw(path, head)
	})
	if err != nil {
		return nil, err
	}
	return b, CheckRaw(path, b)
}

func read(path string, max int, check func(head []byte) error) (_ []byte, err error) {
	if path == "" {
		return nil, errors.New("path: the image file is required")
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() == 0 {
		return nil, fmt.Errorf("path %s: want a non-empty regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	b, err := io.ReadAll(io.LimitReader(f, headLength))
	if err != nil {
		return nil, err
	}
	if check != nil {
		if err := check(b); err != nil {
			return nil, err
		}
	}
	rest, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return nil, err
	}
	b = append(b, rest...)
	if len(b) == 0 || len(b) > max {
		return nil, fmt.Errorf("path %s: %d bytes; at most %d are taken here", path, st.Size(), max)
	}
	return b, nil
}

// HexBytes decodes an inline hex string of 1..max bytes; spaces and a 0x
// prefix are allowed.
func HexBytes(key string, v any, max int) ([]byte, error) {
	s, _ := v.(string)
	s = strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(s), " ", ""), "0x")
	b, err := hex.DecodeString(s)
	if err != nil || len(b) == 0 {
		return nil, fmt.Errorf("%s: want a non-empty hex string", key)
	}
	if len(b) > max {
		return nil, fmt.Errorf("%s is %d bytes; at most %d", key, len(b), max)
	}
	return b, nil
}

// RawArgs reads the raw image of a program or verify call: the file "path",
// or the inline hex "data" when maxInline > 0, never both. raw=true (or the
// JN516x format=raw) takes the file whatever its content looks like.
func RawArgs(args map[string]any, maxFile, maxInline int) ([]byte, string, error) {
	path, isStr := args["path"].(string)
	if !isStr && args["path"] != nil {
		return nil, "", errors.New("path: want a string")
	}
	raw, err := rawArg(args)
	if err != nil {
		return nil, "", err
	}
	data := args["data"]
	switch {
	case data != nil && maxInline <= 0:
		return nil, "", errors.New("data: inline bytes are not taken here, pass path")
	case path != "" && data != nil:
		return nil, "", errors.New("give either path or data, not both")
	case path != "":
		b, err := ReadRawFile(path, maxFile, raw)
		return b, path, err
	case data != nil:
		b, err := HexBytes("data", data, min(maxFile, maxInline))
		return b, "", err
	case maxInline > 0:
		return nil, "", errors.New("path or data is required")
	}
	return nil, "", errors.New("path: the image file is required")
}

func rawArg(args map[string]any) (bool, error) {
	v, given := args["raw"]
	raw, isBool := v.(bool)
	if given && !isBool {
		return false, fmt.Errorf("raw: want true or false, got %v", v)
	}
	return raw || args["format"] == "raw", nil
}

// Segment is a run of bytes at an address.
type Segment struct {
	Addr uint64
	Data []byte
}

// End is the exclusive end address.
func (s Segment) End() uint64 { return s.Addr + uint64(len(s.Data)) }

// LoadSegments reads the image file of a backend that takes Intel HEX as well
// as raw bytes. The content decides which it is. A HEX file carries its
// addresses, so an address argument is an error; a raw file goes to the
// address argument, or to def when that is not nil.
func LoadSegments(path string, args map[string]any, def *uint64, max int) ([]Segment, Format, error) {
	b, err := ReadFile(path, 4*max)
	if err != nil {
		return nil, Raw, err
	}
	addr, given, err := LoadAddress(args, 1<<63)
	if err != nil {
		return nil, Raw, err
	}
	raw, err := rawArg(args)
	if err != nil {
		return nil, Raw, err
	}
	f := Detect(b)
	switch {
	case raw:
	case f != IntelHEX && f != Raw:
		return nil, f, CheckRaw(path, b)
	case f == IntelHEX || hexName(path):
		if given {
			return nil, f, fmt.Errorf("path %s: an Intel HEX file carries its own addresses; address/base 0x%x would be ignored, drop it", path, addr)
		}
		segs, err := ParseHex(b, max)
		if err != nil {
			return nil, f, fmt.Errorf("path %s: %w", path, err)
		}
		return segs, IntelHEX, nil
	}
	if len(b) > max {
		return nil, Raw, fmt.Errorf("path %s: %d bytes; at most %d are taken here", path, len(b), max)
	}
	if !given {
		if def == nil {
			return nil, Raw, fmt.Errorf("path %s: a raw image needs its load address: pass address (or its alias base)", path)
		}
		addr = *def
	}
	return []Segment{{addr, b}}, Raw, nil
}

// ParseHex reads Intel HEX (data, end-of-file, extended segment and linear
// address records; start-address records say nothing about flash) into
// address-sorted, non-overlapping, merged segments of at most max bytes.
// Gaps stay gaps: nothing the file does not contain is made up.
func ParseHex(b []byte, max int) ([]Segment, error) {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	var segs []Segment
	var base uint64
	total, eof := 0, false
	sc := bufio.NewScanner(bytes.NewReader(b))
	line := 0
	for sc.Scan() {
		line++
		t := strings.TrimSpace(sc.Text())
		if t == "" {
			continue
		}
		if eof {
			return nil, fmt.Errorf("hex line %d: data after the end-of-file record", line)
		}
		if t[0] != ':' {
			return nil, fmt.Errorf("hex line %d: missing ':'", line)
		}
		r, err := hex.DecodeString(t[1:])
		if err != nil || len(r) < 5 || int(r[0]) != len(r)-5 {
			return nil, fmt.Errorf("hex line %d: malformed record", line)
		}
		var sum byte
		for _, v := range r {
			sum += v
		}
		if sum != 0 {
			return nil, fmt.Errorf("hex line %d: bad checksum", line)
		}
		data := r[4 : len(r)-1]
		switch r[3] {
		case 0x00:
			if len(data) == 0 {
				continue
			}
			if total += len(data); total > max {
				return nil, fmt.Errorf("hex image is larger than %d bytes", max)
			}
			s := Segment{base + uint64(binary.BigEndian.Uint16(r[1:])), data}
			if s.End() > 1<<32 {
				return nil, fmt.Errorf("hex line %d: record runs past the 32-bit address space", line)
			}
			// Records normally follow each other: extend in place.
			if n := len(segs); n > 0 && segs[n-1].End() == s.Addr {
				segs[n-1].Data = append(segs[n-1].Data, data...)
			} else {
				segs = append(segs, s)
			}
		case 0x01:
			if len(data) != 0 {
				return nil, fmt.Errorf("hex line %d: bad end-of-file record", line)
			}
			eof = true
		case 0x02, 0x04:
			if len(data) != 2 {
				return nil, fmt.Errorf("hex line %d: bad address record", line)
			}
			base = uint64(binary.BigEndian.Uint16(data)) << 4
			if r[3] == 0x04 {
				base <<= 12
			}
		case 0x03, 0x05:
		default:
			return nil, fmt.Errorf("hex line %d: unsupported record type 0x%02X", line, r[3])
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("hex line %d: %w", line+1, err)
	}
	if !eof {
		return nil, errors.New("hex file has no end-of-file record (truncated?)")
	}
	return Merge(segs)
}

// Merge sorts segments, joins adjacent ones and refuses overlap.
func Merge(in []Segment) ([]Segment, error) {
	s := make([]Segment, 0, len(in))
	for _, x := range in {
		if len(x.Data) > 0 {
			s = append(s, x)
		}
	}
	if len(s) == 0 {
		return nil, errors.New("the image contains no data")
	}
	sort.SliceStable(s, func(i, j int) bool { return s[i].Addr < s[j].Addr })
	out := s[:0:0]
	for _, x := range s {
		if n := len(out); n > 0 {
			last := &out[n-1]
			if x.Addr < last.End() {
				return nil, fmt.Errorf("image records overlap at 0x%x", x.Addr)
			}
			if x.Addr == last.End() {
				last.Data = append(last.Data, x.Data...)
				continue
			}
		}
		out = append(out, Segment{x.Addr, append([]byte(nil), x.Data...)})
	}
	return out, nil
}
