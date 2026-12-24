package esp

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/faronov/hwlab/internal/flashbackup"
)

var ErrBackupMismatch = errors.New("the two full-flash reads differ")

// Manifest describes a backup. It deliberately holds no firmware bytes.
type Manifest struct {
	Format      string      `json:"format"`
	CreatedUTC  string      `json:"created_utc"`
	File        string      `json:"file"`
	SizeBytes   int         `json:"size_bytes"`
	SHA256      string      `json:"sha256"`
	SecondRead  string      `json:"second_read_sha256"`
	Flash       Info        `json:"flash"`
	Bootloader  *Image      `json:"bootloader_image,omitempty"`
	BootOffset  *uint32     `json:"bootloader_offset,omitempty"`
	Partitions  []Partition `json:"partitions,omitempty"`
	TableNote   string      `json:"partition_table_note,omitempty"`
	ReadSeconds float64     `json:"read_seconds"`
	USBSerial   string      `json:"usb_serial,omitempty"` // local artifact only
	flashbackup.Meta
}

// Backup reads the whole flash twice and stores it in dir only if both reads
// are identical. It never modifies the flash.
func (f *Flash) Backup(ctx context.Context, dir, usbSerial string, chip flashbackup.Chip, info Info, prog Progress) (Manifest, string, error) {
	m := Manifest{Format: "hwlab-esp-flash-backup/1", Flash: info, SizeBytes: info.SizeBytes, USBSerial: usbSerial}
	if f.size != info.SizeBytes || info.SizeBytes <= 0 {
		return m, "", fmt.Errorf("flash size not established")
	}
	if err := f.Reachable(); err != nil {
		return m, "", err
	}
	t0 := time.Now()
	first := bytes.NewBuffer(make([]byte, 0, info.SizeBytes))
	h1, err := f.Dump(ctx, 0, info.SizeBytes, first, prog)
	if err != nil {
		return m, "", fmt.Errorf("first read: %w", err)
	}
	h2, err := f.Dump(ctx, 0, info.SizeBytes, io.Discard, nil)
	m.ReadSeconds = time.Since(t0).Seconds()
	if err != nil {
		return m, "", fmt.Errorf("second read: %w", err)
	}
	m.SHA256, m.SecondRead = hex.EncodeToString(h1[:]), hex.EncodeToString(h2[:])
	if h1 != h2 {
		return m, "", fmt.Errorf("%w: %s vs %s: no backup was stored", ErrBackupMismatch, m.SHA256, m.SecondRead)
	}
	m.fillLayout(first.Bytes())
	set := flashbackup.Set{Prefix: "esp-flash", Chip: chip, Regions: []flashbackup.Region{{Name: "flash", Data: first.Bytes(), SecondRead: m.SecondRead}}}
	path, _, err := set.Publish(dir, &m)
	return m, path, err
}

func (m *Manifest) fillLayout(b []byte) {
	// The bootloader sits at the profiled offset of whichever chip wrote it
	// (0, or 0x2000 on the ESP32-C5); the first offset holding a valid image
	// is reported.
	seen := map[uint32]bool{}
	for _, c := range Chips {
		off := c.BootloaderOffset
		if seen[off] || len(b) <= int(off)+0x1000 {
			continue
		}
		seen[off] = true
		if im, err := ParseImage(b[off:]); err == nil {
			m.Bootloader, m.BootOffset = &im, &off
			break
		}
	}
	if len(b) >= PartitionTableOffset+0xC00 {
		ps, err := ParsePartitionTable(b[PartitionTableOffset : PartitionTableOffset+0xC00])
		if err != nil {
			m.TableNote = err.Error()
		} else {
			m.Partitions = ps
		}
	}
}

// LoadBackup reads a backup file and checks it against its manifest. A file
// without a manifest is returned as it is, with a nil manifest.
func LoadBackup(path string) ([]byte, *Manifest, error) {
	if _, err := os.Stat(path + ".json"); errors.Is(err, os.ErrNotExist) {
		b, err := os.ReadFile(path)
		return b, nil, err
	}
	m := &Manifest{}
	data, _, err := flashbackup.Load(path, m)
	if err != nil {
		return nil, nil, err
	}
	if m.Chip == nil {
		c := legacyChip(data[""], m.Flash)
		m.Chip = &c
	}
	return data[""], m, nil
}

// legacyChip is what a backup of an earlier version says about its chip: the
// family only if a bootloader image is where one of the profiled chips has it.
// The USB serial number it may hold is no proof: boards share serials.
func legacyChip(b []byte, info Info) flashbackup.Chip {
	c := flashbackup.Chip{Geometry: info.geometry(), Source: "an earlier version did not record it"}
	for _, p := range Chips {
		off := int(p.BootloaderOffset)
		if len(b) <= off+0x1000 {
			continue
		}
		im, err := ParseImage(b[off:])
		if err != nil {
			continue
		}
		c.Kind = fmt.Sprintf("image chip id 0x%04x", im.ChipID)
		for _, q := range Chips {
			if q.ImageChipID == im.ChipID {
				c.Kind = q.Name
			}
		}
		break
	}
	return c
}
