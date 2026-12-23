package progarg

import (
	"bufio"
	"bytes"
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
	MachO      Format = "Mach-O"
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

// packaged formats are ordinary data to a file partition, so a deliberate
// raw write may carry them; the others are never what a flash address holds.
func (f Format) packaged() bool { return f == ZigbeeOTA || f == ZIP || f == GZIP || f == GBL }

var magics = []struct {
	magic string
	f     Format
}{
	{"\x7fELF", ELF},
	{"\xcf\xfa\xed\xfe", MachO}, {"\xce\xfa\xed\xfe", MachO},
	{"!<arch>\n", Archive},
	{"UF2\n\x57\x51\x5d\x9e", UF2},
	{"DfuSe", DfuSe},
	{"\xeb\x17\xa6\x03", GBL},
	{"\x1e\xf1\xee\x0b", ZigbeeOTA},
	{"PK\x03\x04", ZIP},
	{"\x1f\x8b\x08", GZIP},
}

var (
	hexLine  = regexp.MustCompile(`^:(?:[0-9A-Fa-f]{2}){5,}$`)
	srecLine = regexp.MustCompile(`^S[0-9](?:[0-9A-Fa-f]{2}){4,}$`)
	txtAddr  = regexp.MustCompile(`^@[0-9A-Fa-f]{2,8}$`)
	txtData  = regexp.MustCompile(`^[0-9A-Fa-f]{2}( [0-9A-Fa-f]{2})*$`)
)

// Detect names the container b is, by content.
func Detect(b []byte) Format {
	for _, m := range magics {
		if bytes.HasPrefix(b, []byte(m.magic)) {
			return m.f
		}
	}
	if n := len(b); n > 16 && string(b[n-8:n-5]) == "UFD" && b[n-5] == 16 &&
		binary.LittleEndian.Uint32(b[n-4:]) == ^crc32.ChecksumIEEE(b[:n-4]) {
		return DFUSuffix
	}
	return detectText(b)
}

// detectText recognises the hex text formats by one well-formed line among
// the first ones, so a comment, a byte-order mark or a damaged first record
// does not turn a hex file into raw bytes.
func detectText(b []byte) Format {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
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

// CheckRaw refuses a container where raw bytes are wanted. packages allows
// archives (ZIP, gzip, OTA and GBL files): only for a deliberate raw write.
func CheckRaw(name string, b []byte, packages bool) error {
	f := Detect(b)
	if f == Raw || packages && f.packaged() {
		return nil
	}
	return fmt.Errorf("%s is a %s file by its content, not raw flash bytes: writing it would put the container itself into flash; convert it to a raw .bin first (objcopy -O binary, or take the image out of the package)", name, f)
}

// ReadFile reads a regular file of 1..max bytes.
func ReadFile(path string, max int) ([]byte, error) {
	return read(path, max, nil)
}

// ReadRawFile is ReadFile plus CheckRaw. The content is judged before the
// size: a hex file is longer than the flash it describes.
func ReadRawFile(path string, max int, packages bool) ([]byte, error) {
	b, err := read(path, max, func(head []byte) error { return CheckRaw(path, head, packages) })
	if err != nil {
		return nil, err
	}
	return b, CheckRaw(path, b, packages)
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
// or the inline hex "data" when maxInline > 0, never both.
func RawArgs(args map[string]any, maxFile, maxInline int, packages bool) ([]byte, string, error) {
	path, isStr := args["path"].(string)
	if !isStr && args["path"] != nil {
		return nil, "", errors.New("path: want a string")
	}
	data := args["data"]
	switch {
	case data != nil && maxInline <= 0:
		return nil, "", errors.New("data: inline bytes are not taken here, pass path")
	case path != "" && data != nil:
		return nil, "", errors.New("give either path or data, not both")
	case path != "":
		b, err := ReadRawFile(path, maxFile, packages)
		return b, path, err
	case data != nil:
		b, err := HexBytes("data", data, min(maxFile, maxInline))
		return b, "", err
	case maxInline > 0:
		return nil, "", errors.New("path or data is required")
	}
	return nil, "", errors.New("path: the image file is required")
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
	f, ext := Detect(b), strings.ToLower(filepath.Ext(path))
	if f != IntelHEX {
		if err := CheckRaw(path, b, false); err != nil {
			return nil, f, err
		}
	}
	if f == IntelHEX || ext == ".hex" || ext == ".ihex" {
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
