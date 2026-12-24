package telinkplugin

import (
	"bytes"
	"crypto/sha256"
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
	"github.com/faronov/hwlab/plugins/telink/sws"
	"github.com/faronov/hwlab/plugins/telink/target"
)

const backupFormat = "hwlab-telink-flash-backup/1"

// backupManifest is stored next to every backup as <file>.json. It ties the
// bytes to one physical board: the flash unique id, the JEDEC id and the
// target chip id must all match before a backup is accepted as evidence.
type backupManifest struct {
	Format             string  `json:"format"`
	CreatedUTC         string  `json:"created_utc"`
	File               string  `json:"file"`
	SizeBytes          int     `json:"size_bytes"`
	SHA256             string  `json:"sha256"`
	SecondRead         string  `json:"second_read_sha256"`
	ChipID             string  `json:"target_chip_id"`
	ChipRevision       string  `json:"target_revision"`
	Family             string  `json:"target_family"`
	FlashJEDEC         string  `json:"flash_jedec"`
	FlashUID           string  `json:"flash_uid"`
	ProgrammerFirmware string  `json:"programmer_firmware"`
	Port               string  `json:"port,omitempty"`
	ReadSeconds        float64 `json:"read_seconds"`
	flashbackup.Meta
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func defaultBackupDir() string {
	if h := os.Getenv("HWLAB_HOME"); h != "" {
		return filepath.Join(h, "artifacts", "telink-flash")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".hwlab", "artifacts", "telink-flash")
}

// boardIdentity is what identifies the connected board for backups.
type boardIdentity struct {
	chipID   uint16
	rev      byte
	jedec    uint32
	size     uint32
	uid      string
	firmware uint16
}

func (d *device) identity() (boardIdentity, error) {
	var b boardIdentity
	size, jedec, err := d.flashBytes()
	if err != nil {
		return b, err
	}
	uid, err := d.prog.FlashUID()
	if err != nil {
		return b, status.Errorf(codes.FailedPrecondition, "cannot read the flash unique id that ties a backup to this board: %v", err)
	}
	rev, id, err := d.prog.ReadChipID()
	if err != nil {
		return b, err
	}
	b = boardIdentity{chipID: id, rev: rev, jedec: jedec, size: size, uid: hex.EncodeToString(uid)}
	if v, ok := d.prog.Cached(); ok {
		b.firmware = v.Firmware
	}
	if b.uid == "ffffffffffffffff" || b.uid == "0000000000000000" {
		return b, status.Errorf(codes.FailedPrecondition, "flash unique id reads %s: it cannot identify this board", b.uid)
	}
	return b, nil
}

// flashBackup reads the whole flash twice, requires identical SHA-256 and
// stores it with a manifest. It never modifies flash.
func (d *device) flashBackup(a map[string]any) (map[string]any, error) {
	if err := d.requireCaptured(); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error()+" (flash is only readable reliably with the CPU captured)")
	}
	dir, _ := a["dir"].(string)
	if dir == "" {
		dir = defaultBackupDir()
	}
	id, err := d.identity()
	if err != nil {
		return nil, err
	}
	t0 := time.Now()
	first, err := d.prog.FlashRead(0, int(id.size))
	if err != nil {
		return nil, fmt.Errorf("first read: %w", err)
	}
	second, err := d.prog.FlashRead(0, int(id.size))
	if err != nil {
		return nil, fmt.Errorf("second read: %w", err)
	}
	m := backupManifest{
		Format: backupFormat, SizeBytes: len(first), SHA256: shaHex(first), SecondRead: shaHex(second),
		ChipID: fmt.Sprintf("0x%04x", id.chipID), ChipRevision: fmt.Sprintf("0x%02x", id.rev), Family: familyName(id.chipID),
		FlashJEDEC: fmt.Sprintf("0x%06x", id.jedec), FlashUID: id.uid, ProgrammerFirmware: fmt.Sprintf("0x%04x", id.firmware),
		Port: d.entry.Port, ReadSeconds: time.Since(t0).Seconds(),
	}
	if m.SHA256 != m.SecondRead {
		return nil, status.Errorf(codes.DataLoss, "the two full-flash reads differ (%s vs %s): no backup was stored", m.SHA256, m.SecondRead)
	}
	// The second read must also agree with the board identity read before.
	if after, err := d.identity(); err != nil || after != id {
		return nil, status.Errorf(codes.DataLoss, "the board identity changed during the backup (%v): no backup was stored", err)
	}
	set := flashbackup.Set{Prefix: "telink-flash", Chip: m.chip(), Regions: []flashbackup.Region{{Name: "flash", Data: first, SecondRead: m.SecondRead}}}
	path, reused, err := set.Publish(dir, &m)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"path": path, "manifest": path + ".json", "size_bytes": float64(len(first)), "sha256": m.SHA256,
		"second_read_sha256": m.SecondRead, "identical_reads": true, "read_seconds": m.ReadSeconds,
		"flash_uid": id.uid, "flash_jedec": m.FlashJEDEC, "target_chip_id": m.ChipID, "already_present": reused,
		"note": "local artifact: it holds the complete firmware and board identity, never commit it",
	}, nil
}

func (m *backupManifest) chip() flashbackup.Chip {
	return flashbackup.Chip{Kind: "Telink " + m.ChipID, Geometry: fmt.Sprintf("jedec %s, %d bytes", m.FlashJEDEC, m.SizeBytes), UID: m.FlashUID, Source: "flash unique id"}
}

func familyName(id uint16) string {
	if f := target.Lookup(id); f != nil {
		return f.Name
	}
	return "unknown"
}

// loadBackup reads a backup and checks it against its manifest.
func loadBackup(path string) ([]byte, *backupManifest, error) {
	var m backupManifest
	data, _, err := flashbackup.Load(path, &m)
	if err != nil {
		return nil, nil, err
	}
	if m.Format != backupFormat {
		return nil, nil, fmt.Errorf("manifest format %q, want %q", m.Format, backupFormat)
	}
	if m.Chip == nil { // an earlier version: its own fields say the same
		c := m.chip()
		m.Chip = &c
	}
	return data[""], &m, nil
}

// backupGate requires a verified full backup of THIS board (same flash unique
// id, JEDEC id, target chip id and size) whose factory regions still equal
// the flash. With that, the board's original state stays restorable with
// FlashProgramming.restore whatever the modification does to application
// and journal sectors; factory data can never be rewritten by this plugin,
// so it must already be what the backup holds.
func (d *device) backupGate(a map[string]any, prot target.Protection) ([]byte, map[string]any, error) {
	path, b, m, err := flashbackup.Named(a, "backup", loadBackup)
	if err != nil {
		return nil, nil, err
	}
	id, err := d.identity()
	if err != nil {
		return nil, nil, err
	}
	cur := backupManifest{ChipID: fmt.Sprintf("0x%04x", id.chipID), FlashJEDEC: fmt.Sprintf("0x%06x", id.jedec), FlashUID: id.uid, SizeBytes: int(id.size)}
	if err := m.ForChange(path, cur.chip(), nil); err != nil { // identity() refuses a board without an id
		return nil, nil, err
	}
	checked := 0
	for _, r := range prot.Layout.Regions {
		if r.Class != sws.ClassFactory {
			continue
		}
		got, err := d.prog.FlashRead(r.Start, int(r.End-r.Start))
		if err != nil {
			return nil, nil, fmt.Errorf("read %s for the backup check: %w", r.Name, err)
		}
		if !bytes.Equal(got, b[r.Start:r.End]) {
			return nil, nil, status.Errorf(codes.FailedPrecondition, "%s (0x%05x-0x%05x) differs from backup %s: factory data changed after the backup; refusing to modify flash", r.Name, r.Start, r.End, path)
		}
		checked++
	}
	return b, map[string]any{"path": path, "sha256": m.SHA256, "flash_uid": m.FlashUID, "board_matches": true, "factory_regions_match": float64(checked)}, nil
}

// flashRestore writes back every application/journal sector that differs from
// the backup, then reads the whole flash and compares it with the backup.
// Factory and undescribed sectors are never written: if they differ, nothing
// is written at all.
func (d *device) flashRestore(a map[string]any) (map[string]any, error) {
	if err := d.requireCaptured(); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	bpath, err := progarg.BackupPath(a)
	if err != nil {
		return nil, argErr(err)
	}
	a["backup"] = bpath
	pol, err := d.policy(a)
	if err != nil {
		return nil, argErr(err)
	}
	prot, err := d.modifiable("restore")
	if err != nil {
		return nil, err
	}
	skipJ, err := optBool(a, "skip_journals")
	if err != nil {
		return nil, argErr(err)
	}
	if skipJ && pol.Journals {
		return nil, argErr(errors.New("allow_journals and skip_journals exclude each other"))
	}
	b, bk, err := d.backupGate(a, prot)
	if err != nil {
		return nil, err
	}
	journal := func(s uint32) string {
		for _, r := range prot.Layout.Regions {
			if r.Class == sws.ClassJournal && s >= r.Start && s < r.End {
				return r.Name
			}
		}
		return ""
	}
	cur, err := d.prog.FlashRead(0, len(b))
	if err != nil {
		return nil, err
	}
	type run struct{ start, end uint32 }
	var runs []run
	var skipped []any
	differing := 0
	for s := uint32(0); s < uint32(len(b)); s += sws.FlashSector {
		e := s + sws.FlashSector
		if bytes.Equal(cur[s:e], b[s:e]) {
			continue
		}
		differing++
		if name := journal(s); skipJ && name != "" {
			skipped = append(skipped, fmt.Sprintf("%s 0x%05x", name, s))
			continue
		}
		if err := prot.Layout.CheckModify(s, sws.FlashSector, pol); err != nil {
			return nil, status.Errorf(codes.PermissionDenied, "sector 0x%05x differs from the backup but may not be written: %v; nothing was written", s, err)
		}
		if n := len(runs); n > 0 && runs[n-1].end == s {
			runs[n-1].end = e
		} else {
			runs = append(runs, run{s, e})
		}
	}
	res := map[string]any{"backup": bk, "sectors_differing": float64(differing)}
	written := 0
	for _, r := range runs {
		rep, err := d.prog.Program(prot.Layout, r.start, b[r.start:r.end], pol)
		if err != nil {
			return nil, fmt.Errorf("restore 0x%05x-0x%05x: %w (%d sectors restored before; the flash may be partially restored)", r.start, r.end, err, written)
		}
		written += rep.SectorsErased
	}
	after, err := d.prog.FlashRead(0, len(b))
	if err != nil {
		return nil, fmt.Errorf("final read: %w", err)
	}
	res["sectors_restored"] = float64(written)
	res["flash_sha256"] = shaHex(after)
	res["matches_backup"] = bytes.Equal(after, b)
	res["journal_sectors_kept"] = skipped
	for s := uint32(0); s < uint32(len(b)); s += sws.FlashSector {
		e := s + sws.FlashSector
		if bytes.Equal(after[s:e], b[s:e]) {
			continue
		}
		if skipJ && journal(s) != "" && bytes.Equal(after[s:e], cur[s:e]) {
			continue // deliberately kept, and unchanged by the restore
		}
		return nil, status.Errorf(codes.DataLoss, "after restore sector 0x%05x still differs from the backup", s)
	}
	return res, nil
}

// flashInfo describes the flash and its protection map without changing it.
func (d *device) flashInfo() (map[string]any, error) {
	size, jedec, err := d.flashBytes()
	if err != nil {
		return nil, err
	}
	res := map[string]any{
		"flash_jedec": fmt.Sprintf("0x%06x", jedec), "flash_bytes": float64(size), "flash_kib": float64(size >> 10),
		"sector_bytes": float64(sws.FlashSector), "page_bytes": float64(sws.FlashPage), "layout_selected": d.o.layout,
		"backup_required_for_modification": true, "layouts_available": anySlice(target.AllLayoutNames()),
	}
	if uid, err := d.prog.FlashUID(); err == nil {
		res["flash_uid"] = hex.EncodeToString(uid)
	}
	prot, perr := d.protection()
	if perr != nil {
		res["protection_error"] = perr.Error()
		return res, nil
	}
	res["protection_verified"], res["protection_reason"], res["layout"] = prot.Verified, prot.Reason, prot.Layout.Name
	res["layout_read_only"] = prot.ReadOnly
	var regions []any
	for _, r := range prot.Layout.Regions {
		regions = append(regions, map[string]any{"name": r.Name, "start": hex24(r.Start), "end": hex24(r.End), "class": string(r.Class)})
	}
	res["regions"] = regions
	return res, nil
}

// chipInfo identifies the target from its SWire chip id and flash id.
func (d *device) chipInfo() (map[string]any, error) {
	rev, id, err := d.prog.ReadChipID()
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "the target does not answer over SWire (%v): run attach first", err)
	}
	res := map[string]any{"target_chip_id": fmt.Sprintf("0x%04x", id), "target_revision": fmt.Sprintf("0x%02x", rev), "target_chip": sws.ChipName(id)}
	jedec, jerr := d.prog.JEDEC()
	if jerr != nil {
		jedec = 0
	}
	ident := target.Identify(id, rev, jedec)
	res["target_family"], res["target_variant"] = ident.Family, ident.Variant
	if f := target.Lookup(id); f != nil {
		res["target_variant_note"] = f.VariantNote
	}
	if ident.FlashBytes != 0 {
		res["flash_jedec"], res["flash_kib"] = fmt.Sprintf("0x%06x", jedec), float64(ident.FlashBytes>>10)
		if uid, err := d.prog.FlashUID(); err == nil {
			res["flash_uid"] = hex.EncodeToString(uid)
		}
	} else {
		res["flash_note"] = "flash id not plausible: halt the CPU to read the flash identity"
	}
	return res, nil
}

func anySlice(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}
