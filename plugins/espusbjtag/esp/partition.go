package esp

import (
	"bytes"
	"cmp"
	"crypto/md5" //nolint:gosec // the partition table format defines an MD5 checksum entry
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// PartitionTableOffset is where the ESP-IDF default layout keeps the table.
// It is a convention of the image, not a property of the chip: callers should
// treat a missing or invalid table as "unknown layout".
const PartitionTableOffset = 0x8000

// Partition is one 32-byte entry of an ESP partition table.
type Partition struct {
	Label     string `json:"label"`
	Type      uint8  `json:"type"`
	Subtype   uint8  `json:"subtype"`
	Offset    uint32 `json:"offset"`
	Size      uint32 `json:"size"`
	Encrypted bool   `json:"encrypted,omitempty"`
}

// Kind names the well-known type/subtype pairs.
func (p Partition) Kind() string {
	switch p.Type {
	case 0x00:
		switch {
		case p.Subtype == 0x00:
			return "app/factory"
		case p.Subtype == 0x20:
			return "app/test"
		case p.Subtype >= 0x10 && p.Subtype <= 0x1F:
			return fmt.Sprintf("app/ota_%d", p.Subtype-0x10)
		}
		return fmt.Sprintf("app/0x%02x", p.Subtype)
	case 0x01:
		names := map[uint8]string{0x00: "data/ota", 0x01: "data/phy", 0x02: "data/nvs", 0x03: "data/coredump", 0x04: "data/nvs_keys",
			0x05: "data/efuse_em", 0x80: "data/esphttpd", 0x81: "data/fat", 0x82: "data/spiffs", 0x83: "data/littlefs"}
		if n, ok := names[p.Subtype]; ok {
			return n
		}
		return fmt.Sprintf("data/0x%02x", p.Subtype)
	case 0x02:
		return "bootloader-or-pt"
	}
	return fmt.Sprintf("0x%02x/0x%02x", p.Type, p.Subtype)
}

var ErrPartitionTable = errors.New("partition table")

// ParsePartitionTable parses a table image (up to 0xC00 bytes at 0x8000).
// A table without entries, with a bad magic or with a failing MD5 entry is an
// error; the caller decides whether that is fatal.
func ParsePartitionTable(b []byte) ([]Partition, error) {
	var out []Partition
	sawMD5 := false
	for off := 0; off+32 <= len(b); off += 32 {
		e := b[off : off+32]
		if bytes.Equal(e, bytes.Repeat([]byte{0xFF}, 32)) {
			break
		}
		magic := binary.LittleEndian.Uint16(e[0:2])
		if magic == 0xEBEB {
			sawMD5 = true
			sum := md5.Sum(b[:off]) //nolint:gosec
			if !bytes.Equal(sum[:], e[16:32]) {
				return nil, fmt.Errorf("%w: MD5 entry does not match the entries", ErrPartitionTable)
			}
			break
		}
		if magic != 0x50AA {
			return nil, fmt.Errorf("%w: bad entry magic 0x%04x at +%#x", ErrPartitionTable, magic, off)
		}
		p := Partition{
			Type: e[2], Subtype: e[3],
			Offset: binary.LittleEndian.Uint32(e[4:8]), Size: binary.LittleEndian.Uint32(e[8:12]),
			Label:     strings.TrimRight(string(e[12:28]), "\x00"),
			Encrypted: binary.LittleEndian.Uint32(e[28:32])&1 != 0,
		}
		out = append(out, p)
		if len(out) > 95 {
			return nil, fmt.Errorf("%w: more than 95 entries", ErrPartitionTable)
		}
	}
	_ = sawMD5
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no entries", ErrPartitionTable)
	}
	return out, nil
}

// BuildPartitionTable is used by tests and the acceptance image builder.
func BuildPartitionTable(ps []Partition) []byte {
	var b []byte
	for _, p := range ps {
		e := make([]byte, 32)
		binary.LittleEndian.PutUint16(e[0:2], 0x50AA)
		e[2], e[3] = p.Type, p.Subtype
		binary.LittleEndian.PutUint32(e[4:8], p.Offset)
		binary.LittleEndian.PutUint32(e[8:12], p.Size)
		copy(e[12:28], p.Label)
		if p.Encrypted {
			e[28] = 1
		}
		b = append(b, e...)
	}
	sum := md5.Sum(b) //nolint:gosec
	e := bytes.Repeat([]byte{0xFF}, 32)
	e[0], e[1] = 0xEB, 0xEB
	copy(e[16:], sum[:])
	b = append(b, e...)
	return b
}

// ReadLayout parses the partition table and checks it against the flash: like
// ESP-IDF's own tool it refuses partitions that overlap, are empty, reach
// into the bootloader slot or the table, or end behind the flash. The
// partitions are returned with such an error too, to be shown.
func ReadLayout(table []byte, size int) ([]Partition, error) {
	ps, err := ParsePartitionTable(table)
	if err != nil {
		return ps, err
	}
	sorted := slices.Clone(ps)
	slices.SortStableFunc(sorted, func(a, b Partition) int { return cmp.Compare(a.Offset, b.Offset) })
	end, before := uint64(PartitionTableOffset+SectorSize), "the partition table"
	for _, p := range sorted {
		if p.fixed() {
			continue
		}
		switch pe := uint64(p.Offset) + uint64(p.Size); {
		case p.Size == 0:
			return ps, fmt.Errorf("%w: partition %q is empty", ErrPartitionTable, p.Label)
		case uint64(p.Offset) < end:
			return ps, fmt.Errorf("%w: partition %q at 0x%X overlaps %s", ErrPartitionTable, p.Label, p.Offset, before)
		case pe > uint64(size):
			return ps, fmt.Errorf("%w: partition %q ends at 0x%X, behind the %d-byte flash", ErrPartitionTable, p.Label, pe, size)
		default:
			end, before = pe, fmt.Sprintf("partition %q", p.Label)
		}
	}
	return ps, nil
}

// fixed reports an entry that only names the bootloader slot or the table
// itself (type 0x02 of ESP-IDF 5.4 and later).
func (p Partition) fixed() bool {
	return p.Type == 0x02 && uint64(p.Offset)+uint64(p.Size) <= PartitionTableOffset+SectorSize
}

// Region is a named flash range. A protected one is only changed with an
// explicit confirmation.
type Region struct {
	Name      string `json:"name"`
	Addr      uint32 `json:"address"`
	Size      uint32 `json:"size"`
	Protected bool   `json:"protected"`
	App       bool   `json:"app,omitempty"`
}

// Regions maps the whole flash, without gaps. The bootloader slot, the
// partition table and every partition that is not an application are
// protected (settings, keys, RF calibration, network state, custom data), and
// so is what no partition describes. Without a valid table all of the flash
// is one protected region.
func Regions(size int, ps []Partition, err error) []Region {
	if err != nil || len(ps) == 0 {
		return []Region{{Name: "whole flash (no valid partition table at 0x8000: layout unknown)", Size: uint32(size), Protected: true}}
	}
	rs := []Region{
		{Name: "bootloader slot", Size: BootloaderEnd, Protected: true},
		{Name: "partition table", Addr: PartitionTableOffset, Size: SectorSize, Protected: true},
	}
	for _, p := range ps {
		if app := p.Type == 0x00; !p.fixed() {
			rs = append(rs, Region{Name: "partition " + p.Label + " (" + p.Kind() + ")", Addr: p.Offset, Size: p.Size, Protected: !app, App: app})
		}
	}
	slices.SortStableFunc(rs, func(a, b Region) int { return cmp.Compare(a.Addr, b.Addr) })
	at := uint32(0)
	for _, r := range slices.Clone(rs) {
		if r.Addr > at {
			rs = append(rs, gap(at, r.Addr))
		}
		at = r.Addr + r.Size
	}
	if uint32(size) > at {
		rs = append(rs, gap(at, uint32(size)))
	}
	return rs
}

func gap(from, to uint32) Region {
	return Region{Name: "flash outside every partition", Addr: from, Size: to - from, Protected: true}
}

// Overlap returns the regions intersecting [addr, addr+n).
func Overlap(rs []Region, addr uint32, n int) []Region {
	var out []Region
	end := uint64(addr) + uint64(n)
	for _, r := range rs {
		if uint64(r.Addr) < end && uint64(addr) < uint64(r.Addr)+uint64(r.Size) {
			out = append(out, r)
		}
	}
	return out
}

// RegionNames lists regions for a message.
func RegionNames(rs []Region) string {
	var l []string
	for _, r := range rs {
		l = append(l, fmt.Sprintf("%s [0x%X, +0x%X)", r.Name, r.Addr, r.Size))
	}
	return strings.Join(l, "; ")
}

// BootloaderEnd is the end of the second-stage bootloader slot of the
// ESP-IDF layout (the partition table follows at PartitionTableOffset).
const BootloaderEnd = PartitionTableOffset
