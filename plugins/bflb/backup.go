package bflbplugin

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/flashbackup"
	"github.com/faronov/hwlab/internal/progarg"
	"github.com/faronov/hwlab/plugins/bflb/isp"
)

const backupFormat = "hwlab-bflb-flash-backup/1"

// backupManifest is stored next to every backup as <file>.json and ties the
// bytes to one board: efuse MAC, flash JEDEC id and size.
type backupManifest struct {
	Format      string  `json:"format"`
	CreatedUTC  string  `json:"created_utc"`
	File        string  `json:"file"`
	SizeBytes   int     `json:"size_bytes"`
	SHA256      string  `json:"sha256"`
	SecondRead  string  `json:"second_read_sha256"`
	ChipSHA256  string  `json:"chip_sha256"`
	MAC         string  `json:"efuse_mac"`
	FlashJEDEC  string  `json:"flash_jedec"`
	Port        string  `json:"port,omitempty"`
	ReadSeconds float64 `json:"read_seconds"`
	flashbackup.Meta
}

func defaultBackupDir() string {
	if h := os.Getenv("HWLAB_HOME"); h != "" {
		return filepath.Join(h, "artifacts", "bflb-flash")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".hwlab", "artifacts", "bflb-flash")
}

// flashBackup reads the whole flash twice and has the chip hash it; all three
// must agree. It never modifies flash.
func (d *device) flashBackup(a map[string]any) (map[string]any, error) {
	dir, _ := a["dir"].(string)
	if dir == "" {
		dir = defaultBackupDir()
	}
	id, err := d.flashIdentity()
	if err != nil {
		return nil, err
	}
	t0 := time.Now()
	first, err := d.cl.Read(0, id.size)
	if err != nil {
		return nil, fmt.Errorf("first read: %w", err)
	}
	second, err := d.cl.Read(0, id.size)
	if err != nil {
		return nil, fmt.Errorf("second read: %w", err)
	}
	chip, err := d.cl.SHA256(0, id.size)
	if err != nil {
		return nil, fmt.Errorf("chip hash: %w", err)
	}
	m := backupManifest{
		Format: backupFormat, SizeBytes: len(first), SHA256: shaHex(first), SecondRead: shaHex(second), ChipSHA256: hex.EncodeToString(chip[:]),
		MAC: id.mac, FlashJEDEC: fmt.Sprintf("0x%06x", id.jedec), Port: d.entry.Port, ReadSeconds: time.Since(t0).Seconds(),
	}
	if m.SHA256 != m.SecondRead || m.SHA256 != m.ChipSHA256 {
		return nil, status.Errorf(codes.DataLoss, "full-flash reads disagree (read 1 %s, read 2 %s, chip %s): no backup was stored", m.SHA256, m.SecondRead, m.ChipSHA256)
	}
	set := flashbackup.Set{Prefix: "bflb-flash", Chip: m.chip(), Regions: []flashbackup.Region{{Name: "flash", Data: first, SecondRead: m.SecondRead}}}
	path, reused, err := set.Publish(dir, &m)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"path": path, "manifest": path + ".json", "size_bytes": float64(len(first)), "sha256": m.SHA256,
		"second_read_sha256": m.SecondRead, "chip_sha256": m.ChipSHA256, "identical_reads": true, "read_seconds": m.ReadSeconds,
		"mac": id.mac, "flash_jedec": m.FlashJEDEC, "already_present": reused,
		"note": "local artifact: it holds the complete firmware and board identity, never commit it",
	}, nil
}

func (m *backupManifest) chip() flashbackup.Chip {
	return flashbackup.Chip{Kind: "BL702", Geometry: fmt.Sprintf("jedec %s, %d bytes", m.FlashJEDEC, m.SizeBytes), UID: m.MAC, Source: "eFuse MAC"}
}

func loadBackup(path string) ([]byte, *backupManifest, error) {
	var m backupManifest
	data, _, err := flashbackup.Load(path, &m)
	if err != nil {
		return nil, nil, err
	}
	if m.Format != backupFormat {
		return nil, nil, fmt.Errorf("manifest format %q, want %q", m.Format, backupFormat)
	}
	if m.SHA256 != m.ChipSHA256 {
		return nil, nil, errors.New("the manifest does not record agreeing reads")
	}
	if m.Chip == nil { // an earlier version: its own fields say the same
		c := m.chip()
		m.Chip = &c
	}
	return data[""], &m, nil
}

// backupGate requires a verified full backup of THIS board (same efuse MAC,
// JEDEC id and size), so the original state stays restorable.
func (d *device) backupGate(a map[string]any, id flashID) (map[string]any, error) {
	_, info, err := d.loadGate(a, id)
	return info, err
}

func (d *device) loadGate(a map[string]any, id flashID) ([]byte, map[string]any, error) {
	path, b, m, err := flashbackup.Named(a, "backup", loadBackup)
	if err != nil {
		return nil, nil, err
	}
	live := backupManifest{MAC: id.mac, FlashJEDEC: fmt.Sprintf("0x%06x", id.jedec), SizeBytes: id.size}
	if err := m.ForChange(path, live.chip(), nil); err != nil { // flashIdentity refuses a board without an id
		return nil, nil, err
	}
	return b, map[string]any{"path": path, "sha256": m.SHA256, "mac": m.MAC, "board_matches": true}, nil
}

// flashRestore rewrites every sector that differs from the backup, then
// requires the chip's hash of the whole flash to equal the backup's.
func (d *device) flashRestore(a map[string]any) (map[string]any, error) {
	bpath, err := progarg.BackupPath(a)
	if err != nil {
		return nil, argErr(err)
	}
	a["backup"] = bpath
	id, err := d.flashIdentity()
	if err != nil {
		return nil, err
	}
	b, bk, err := d.loadGate(a, id)
	if err != nil {
		return nil, err
	}
	cur, err := d.cl.Read(0, len(b))
	if err != nil {
		return nil, err
	}
	type run struct{ start, end uint32 }
	var runs []run
	differing := 0
	for s := uint32(0); s < uint32(len(b)); s += isp.Sector {
		e := s + isp.Sector
		if bytes.Equal(cur[s:e], b[s:e]) {
			continue
		}
		differing++
		if n := len(runs); n > 0 && runs[n-1].end == s {
			runs[n-1].end = e
		} else {
			runs = append(runs, run{s, e})
		}
	}
	restored := 0
	for _, r := range runs {
		if _, err := d.write(r.start, b[r.start:r.end]); err != nil {
			return nil, fmt.Errorf("restore 0x%06x-0x%06x: %w (%d sectors restored before; the flash may be partially restored)", r.start, r.end, err, restored)
		}
		restored += int((r.end - r.start) / isp.Sector)
	}
	sum, err := d.cl.SHA256(0, len(b))
	if err != nil {
		return nil, fmt.Errorf("final hash: %w", err)
	}
	got := hex.EncodeToString(sum[:])
	if got != bk["sha256"] {
		return nil, status.Errorf(codes.DataLoss, "after restore the chip's flash SHA-256 is %s, the backup's %s", got, bk["sha256"])
	}
	return map[string]any{"backup": bk, "sectors_differing": float64(differing), "sectors_restored": float64(restored), "flash_sha256": got, "matches_backup": true}, nil
}
