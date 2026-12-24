package jn516xplugin

import (
	"bytes"
	"context"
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
	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
)

const (
	backupFormat = "hwlab-jn516x-flash-backup/1"
	zigbeeWarn   = "never restore this backup onto a device that has joined a Zigbee network since: its flash data sectors and EEPROM (PDM) hold the network key, frame counters and identity of that time; restore only onto the same chip"
)

// backupManifest is stored next to every backup as <file>.json and ties the
// bytes to one chip.
type backupManifest struct {
	Format      string  `json:"format"`
	CreatedUTC  string  `json:"created_utc"`
	File        string  `json:"file"`
	SizeBytes   int     `json:"size_bytes"`
	SHA256      string  `json:"sha256"`
	SecondRead  string  `json:"second_read_sha256"`
	Chip        string  `json:"chip"`
	ChipID      string  `json:"chip_id"`
	Bootloader  string  `json:"bootloader_version"`
	FirmwareID  string  `json:"firmware_id"`
	FactoryMAC  string  `json:"factory_mac"`
	CustomerMAC string  `json:"customer_mac"`
	IndexWords  string  `json:"index_sector_hex,omitempty"`
	EEPROMFile  string  `json:"eeprom_file,omitempty"`
	EEPROMBytes int     `json:"eeprom_bytes,omitempty"`
	EEPROMSHA   string  `json:"eeprom_sha256,omitempty"`
	EEPROMRead2 string  `json:"eeprom_second_read_sha256,omitempty"`
	EEPROMSkip  string  `json:"eeprom_skipped,omitempty"`
	Extension   string  `json:"extension_sha256,omitempty"`
	Port        string  `json:"port,omitempty"`
	ReadSeconds float64 `json:"read_seconds"`
	Warning     string  `json:"warning"`
	flashbackup.Meta
}

func defaultBackupDir() string { return filepath.Join(hwlabHome(), "artifacts", "jn516x-flash") }

func (d *device) identity() backupManifest {
	c := d.chip
	return backupManifest{Chip: c.Name, ChipID: hex32(c.ChipID), Bootloader: hex32(c.Bootloader), FirmwareID: hex32(c.FirmwareID),
		FactoryMAC: jnbl.MACString(c.FactoryMAC), CustomerMAC: jnbl.MACString(c.CustomerMAC), SizeBytes: c.FlashBytes}
}

func (m *backupManifest) chip() flashbackup.Chip {
	return flashbackup.Chip{Kind: "JN516x " + m.ChipID, Geometry: fmt.Sprintf("%d bytes", m.SizeBytes), UID: m.FactoryMAC, Source: "factory MAC"}
}

// liveIdentity reads the factory MAC again: another chip may answer on the
// port than the one the session was opened with.
func (d *device) liveIdentity() (backupManifest, error) {
	b, err := d.cl.ReadChunk(jnbl.SpaceRAM, jnbl.AddrFactoryMAC, 8)
	if err != nil {
		return backupManifest{}, fmt.Errorf("factory MAC: %w", err)
	}
	if !bytes.Equal(b, d.chip.FactoryMAC[:]) {
		return backupManifest{}, status.Errorf(codes.FailedPrecondition, "the chip on this port is now %X, not %s: open the device again", b, jnbl.MACString(d.chip.FactoryMAC))
	}
	return d.identity(), nil
}

// indexWords reads the documented index-sector words (IP2111 config, ATE
// and customer settings, user words, customer and factory MAC) for the
// manifest; the AES key word is not read.
func (d *device) indexWords() string {
	a, err := d.cl.Read(jnbl.SpaceRAM, jnbl.AddrIP2111Config, 16, nil)
	if err != nil {
		return ""
	}
	b, err := d.cl.Read(jnbl.SpaceRAM, jnbl.AddrATESettings, jnbl.AddrFactoryMAC+16-jnbl.AddrATESettings, nil)
	if err != nil {
		return ""
	}
	return "01001400:" + hex.EncodeToString(a) + " 01001500:" + hex.EncodeToString(b)
}

// flashBackup reads the whole flash (and the EEPROM) twice; all reads must
// agree. It never modifies flash or EEPROM.
func (d *device) flashBackup(a map[string]any) (map[string]any, error) {
	c := d.chip
	if err := d.needSupported(); err != nil {
		return nil, err
	}
	if err := d.needReadable(); err != nil {
		return nil, err
	}
	mode, _ := a["eeprom"].(string)
	if v, ok := a["eeprom"].(bool); ok {
		mode = map[bool]string{true: "true", false: "false"}[v]
	}
	if mode == "" {
		mode = "auto"
	}
	if mode != "auto" && mode != "true" && mode != "false" {
		return nil, argErr(fmt.Errorf("eeprom %q: want auto, true or false", mode))
	}
	if mode == "true" && !d.extensionAvailable() {
		return nil, status.Errorf(codes.FailedPrecondition, "eeprom=true: the EEPROM of the %s is only readable through NXP's %s, which is not in %s", c.Name, c.ExtensionName(), ExtensionDir())
	}
	dir, _ := a["dir"].(string)
	if dir == "" {
		dir = defaultBackupDir()
	}
	m, err := d.liveIdentity()
	if err != nil {
		return nil, err
	}
	t0 := time.Now()
	first, err := d.cl.Read(jnbl.SpaceFlash, 0, c.FlashBytes, nil)
	if err != nil {
		return nil, fmt.Errorf("first read: %w", err)
	}
	second, err := d.cl.Read(jnbl.SpaceFlash, 0, c.FlashBytes, nil)
	if err != nil {
		return nil, fmt.Errorf("second read: %w", err)
	}
	m.Format, m.SHA256, m.SecondRead, m.Port, m.Warning = backupFormat, shaHex(first), shaHex(second), d.entry.Port, zigbeeWarn
	if m.SHA256 != m.SecondRead {
		return nil, status.Errorf(codes.DataLoss, "full-flash reads disagree (read 1 %s, read 2 %s): no backup was stored; lower baud", m.SHA256, m.SecondRead)
	}
	m.IndexWords = d.indexWords()
	var eep []byte
	switch {
	case mode == "false":
		m.EEPROMSkip = "eeprom=false"
	case !d.extensionAvailable():
		m.EEPROMSkip = "NXP's " + c.ExtensionName() + " is not in " + ExtensionDir() + ": the EEPROM (PDM) was not read"
	default:
		err := d.withEEPROM(func() error {
			e1, err := d.cl.Read(jnbl.SpaceEEPROM, 0, c.EEPROMBytes, nil)
			if err != nil {
				return err
			}
			e2, err := d.cl.Read(jnbl.SpaceEEPROM, 0, c.EEPROMBytes, nil)
			if err != nil {
				return err
			}
			m.EEPROMSHA, m.EEPROMRead2, eep = shaHex(e1), shaHex(e2), e1
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("EEPROM: %w (no backup was stored)", err)
		}
		if m.EEPROMSHA != m.EEPROMRead2 {
			return nil, status.Errorf(codes.DataLoss, "EEPROM reads disagree (%s, %s): no backup was stored", m.EEPROMSHA, m.EEPROMRead2)
		}
		m.EEPROMBytes, m.Extension = len(eep), d.extSHA
		if c.NativeEEPROM() {
			m.Extension = ""
		}
	}
	m.ReadSeconds = time.Since(t0).Seconds()
	set := flashbackup.Set{Prefix: "jn516x-flash", Chip: m.chip(), Regions: []flashbackup.Region{{Name: "flash", Data: first, SecondRead: m.SecondRead}}}
	if eep != nil {
		set.Regions = append(set.Regions, flashbackup.Region{Name: "eeprom", Suffix: ".eeprom", Data: eep, SecondRead: m.EEPROMRead2})
	}
	if m.IndexWords != "" {
		// Settings and MACs are one-time programmable: a changed customer
		// MAC is another state of the chip.
		set.Regions = append(set.Regions, flashbackup.Region{Name: "index sector words (hex)", Suffix: ".index", Data: []byte(m.IndexWords), SecondRead: shaHex([]byte(d.indexWords()))})
	}
	if eep != nil {
		m.EEPROMFile = set.Name() + ".eeprom"
	}
	path, reused, err := set.Publish(dir, &m)
	if err != nil {
		return nil, err
	}
	res := map[string]any{
		"path": path, "manifest": path + ".json", "size_bytes": float64(len(first)), "sha256": m.SHA256, "second_read_sha256": m.SecondRead,
		"identical_reads": true, "read_seconds": m.ReadSeconds, "chip": c.Name, "factory_mac": m.FactoryMAC, "already_present": reused,
		"eeprom_included": eep != nil, "note": "local artifact: it holds the complete firmware and the chip's network state, never commit it; " + zigbeeWarn,
	}
	if eep != nil {
		res["eeprom_path"], res["eeprom_sha256"], res["eeprom_bytes"] = filepath.Join(dir, m.EEPROMFile), m.EEPROMSHA, float64(len(eep))
	} else {
		res["eeprom_skipped"] = m.EEPROMSkip
	}
	return res, nil
}

type backup struct {
	path   string
	flash  []byte
	eeprom []byte
	m      backupManifest
}

func loadBackup(path string) (*backup, error) {
	bk := &backup{path: path}
	data, _, err := flashbackup.Load(path, &bk.m)
	if err != nil {
		return nil, err
	}
	m := &bk.m
	if m.Format != backupFormat {
		return nil, fmt.Errorf("manifest format %q, want %q", m.Format, backupFormat)
	}
	bk.flash, bk.eeprom = data[""], data["eeprom"]
	if m.Meta.Chip != nil {
		return bk, nil
	}
	// A backup of an earlier version or of jn516x-tool: its own fields say
	// which chip it is of and where the EEPROM copy is.
	c := m.chip()
	m.Meta.Chip = &c
	if m.EEPROMFile != "" {
		if filepath.Base(m.EEPROMFile) != m.EEPROMFile {
			return nil, fmt.Errorf("manifest eeprom_file %q is not a plain file name", m.EEPROMFile)
		}
		e, err := os.ReadFile(filepath.Join(filepath.Dir(path), m.EEPROMFile))
		if err != nil {
			return nil, fmt.Errorf("EEPROM file of the backup: %w", err)
		}
		if shaHex(e) != m.EEPROMSHA || len(e) != m.EEPROMBytes || m.EEPROMSHA != m.EEPROMRead2 {
			return nil, fmt.Errorf("EEPROM file %s does not match its manifest: refusing to use the backup", m.EEPROMFile)
		}
		bk.eeprom = e
	}
	return bk, nil
}

func (bk *backup) summary() map[string]any {
	sum := map[string]any{"path": bk.path, "sha256": bk.m.SHA256, "factory_mac": bk.m.FactoryMAC, "eeprom_included": bk.eeprom != nil}
	if bk.eeprom == nil {
		sum["eeprom_note"] = "this backup has no EEPROM (PDM) copy: " + bk.m.EEPROMSkip
	}
	return sum
}

// openBackup loads the backup named by the call and reads which chip is there.
func (d *device) openBackup(a map[string]any) (*backup, flashbackup.Chip, error) {
	path, _ := a["backup"].(string)
	if path == "" {
		return nil, flashbackup.Chip{}, status.Error(codes.PermissionDenied, "refusing to modify flash without a verified full backup of this chip: take one with FlashProgramming.backup (flash and, with NXP's extension present, EEPROM) and pass backup=<path of the .bin>")
	}
	bk, err := loadBackup(path)
	if err != nil {
		return nil, flashbackup.Chip{}, status.Errorf(codes.FailedPrecondition, "backup %s: %v", path, err)
	}
	id, err := d.liveIdentity()
	return bk, id.chip(), err
}

// loadGate requires a verified full backup of THIS chip for a change.
func (d *device) loadGate(a map[string]any) (*backup, map[string]any, error) {
	bk, live, err := d.openBackup(a)
	if err != nil {
		return nil, nil, err
	}
	err = bk.m.ForChange(bk.path, live, func() (bool, error) {
		cur, err := d.cl.Read(jnbl.SpaceFlash, 0, len(bk.flash), nil)
		return bytes.Equal(cur, bk.flash), err
	})
	return bk, bk.summary(), err
}

// sectorPlan is one sector to erase and rewrite with want.
type sectorPlan struct {
	idx  int
	want []byte
}

type writePlan struct {
	sectors   []sectorPlan
	unchanged int
}

func (p *writePlan) report(res map[string]any) {
	idx := make([]any, len(p.sectors))
	for i, s := range p.sectors {
		idx[i] = hex32(uint32(s.idx * jnbl.SectorBytes))
	}
	res["sectors_changed"] = float64(len(p.sectors))
	res["sectors_unchanged"] = float64(p.unchanged)
	res["sector_addresses"] = idx
}

// planSectors reads every sector data overlaps and keeps those whose content
// changes; bytes of a partly covered sector outside data are kept, so such a
// sector is read twice and both reads must agree.
func (d *device) planSectors(addr uint32, data []byte) (*writePlan, error) {
	p := &writePlan{}
	end := int(addr) + len(data)
	for s := int(addr) / jnbl.SectorBytes; s*jnbl.SectorBytes < end; s++ {
		base := s * jnbl.SectorBytes
		lo, hi := max(base, int(addr)), min(base+jnbl.SectorBytes, end)
		var cur []byte
		var err error
		if lo == base && hi == base+jnbl.SectorBytes {
			cur, err = d.cl.Read(jnbl.SpaceFlash, uint32(base), jnbl.SectorBytes, nil)
		} else {
			cur, err = d.readTwice(jnbl.SpaceFlash, uint32(base), jnbl.SectorBytes)
		}
		if err != nil {
			return nil, err
		}
		want := append([]byte(nil), cur...)
		copy(want[lo-base:], data[lo-int(addr):hi-int(addr)])
		if bytes.Equal(cur, want) {
			p.unchanged++
			continue
		}
		p.sectors = append(p.sectors, sectorPlan{idx: s, want: want})
	}
	return p, nil
}

// errFirstSectorErase explains a failed first SECTOR_ERASE: refused means
// nothing was erased; unanswered leaves that sector's state unknown.
func errFirstSectorErase(sector int, err error) error {
	addr := hex32(uint32(sector * jnbl.SectorBytes))
	if jnbl.IsNotSupported(err) {
		return status.Errorf(codes.FailedPrecondition, "this bootloader does not erase single sectors (%v); nothing was erased. Pass erase=chip to erase the whole flash first like NXP's programmer (flash outside the image is then lost; the EEPROM and index sector are not touched)", err)
	}
	return status.Errorf(codes.Unavailable, "the erase of sector %s was not answered (%v): its state is unknown, it may be erased. Check it with FlashProgramming.read/verify; if it changed, restore from the backup. A bootloader that ignores SECTOR_ERASE needs erase=chip", addr, err)
}

// executeSectors erases and rewrites the planned sectors, the highest first
// (sector 0 with the boot header last), and reads each back.
func (d *device) executeSectors(p *writePlan) error {
	n := len(p.sectors)
	for i := n - 1; i >= 0; i-- {
		s := p.sectors[i]
		base := uint32(s.idx * jnbl.SectorBytes)
		done := n - 1 - i
		if err := d.cl.SectorErase(s.idx); err != nil {
			if done == 0 && (jnbl.IsNotSupported(err) || errors.Is(err, jnbl.ErrTimeout)) {
				return errFirstSectorErase(s.idx, err)
			}
			return fmt.Errorf("%w (%d of %d sectors done)", err, done, n)
		}
		if err := d.cl.Write(jnbl.SpaceFlash, base, s.want, true); err != nil {
			return fmt.Errorf("%w (sector 0x%08X is erased or partially written; %d of %d sectors done)", err, base, done, n)
		}
		got, err := d.cl.Read(jnbl.SpaceFlash, base, jnbl.SectorBytes, nil)
		if err != nil {
			return fmt.Errorf("verify sector 0x%08X: %w", base, err)
		}
		if !bytes.Equal(got, s.want) {
			return status.Errorf(codes.DataLoss, "sector 0x%08X reads back different bytes after writing (%d of %d sectors done)", base, done, n)
		}
	}
	return nil
}

// executeChip erases the whole flash, writes data at addr and reads it back.
func (d *device) executeChip(addr uint32, data []byte) error {
	if err := d.cl.FlashErase(); err != nil {
		return fmt.Errorf("flash erase: %w", err)
	}
	b, err := d.cl.Read(jnbl.SpaceFlash, 0, 64, nil)
	if err != nil {
		return fmt.Errorf("blank check: %w", err)
	}
	if !jnbl.Blank(b) {
		return status.Error(codes.DataLoss, "the flash is not blank after the erase request")
	}
	if err := d.cl.Write(jnbl.SpaceFlash, addr, data, true); err != nil {
		return fmt.Errorf("%w (the flash was erased; the image is partly written)", err)
	}
	got, err := d.cl.Read(jnbl.SpaceFlash, addr, len(data), nil)
	if err != nil {
		return fmt.Errorf("verify: %w", err)
	}
	if !bytes.Equal(got, data) {
		return status.Error(codes.DataLoss, "the flash reads back different bytes after writing")
	}
	return nil
}

func eraseMode(a map[string]any) (string, error) {
	m, _ := a["erase"].(string)
	if m == "" {
		m = "sectors"
	}
	if m != "sectors" && m != "chip" {
		return "", fmt.Errorf("erase %q: want sectors or chip", m)
	}
	return m, nil
}

// nonBlankOutside lists the sectors outside [addr, addr+n) that hold data
// according to the backup: a chip erase loses them.
func nonBlankOutside(flash []byte, addr uint32, n int) []any {
	var out []any
	for s := 0; s*jnbl.SectorBytes < len(flash); s++ {
		lo, hi := s*jnbl.SectorBytes, (s+1)*jnbl.SectorBytes
		if hi > int(addr) && lo < int(addr)+n {
			continue
		}
		if !jnbl.Blank(flash[lo:hi]) {
			out = append(out, hex32(uint32(lo)))
		}
	}
	return out
}

func (d *device) maybeReset(ctx context.Context, a map[string]any, res map[string]any, what string) error {
	on, err := optBool(a, "reset_after")
	if err != nil || !on {
		res["next"] = "FlashProgramming.reset starts the application"
		return nil
	}
	r, err := d.reset(ctx)
	if err != nil {
		return fmt.Errorf("%s, but reset failed: %w", what, err)
	}
	res["reset"] = r
	return nil
}

// programBlind erases the whole flash and writes an NXP .bin on a part whose
// flash cannot be read (code read protection level 1): the previous content is
// lost without a backup, and only the bootloader's per-write status is checked.
func (d *device) programBlind(ctx context.Context, a map[string]any, im *jnbl.Image, path, mode string, dry bool) (map[string]any, error) {
	switch {
	case !d.chip.WriteOnly:
		return nil, status.Errorf(codes.FailedPrecondition, "write_only is for parts with code read protection level 1; this %s is %s: use a normal program with a backup", d.chip.Name, d.chip.Settings.CRP)
	case d.chip.CheckBlind() != nil:
		return nil, status.Error(codes.FailedPrecondition, d.chip.CheckBlind().Error())
	case mode != "chip":
		return nil, argErr(errors.New("write_only needs erase=chip: sectors cannot be compared or kept without reading them"))
	case !im.Prefixed:
		return nil, argErr(errors.New("write_only takes only an NXP .bin with its firmware id and boot header, which can be checked against the chip"))
	}
	res := map[string]any{"address": hex32(0), "bytes": float64(len(im.Data)), "image_sha256": shaHex(im.Data), "erase": mode, "prefixed_image": true,
		"firmware_id": hex32(im.FirmwareID), "write_only": true, "verified": false,
		"kept":    "the EEPROM and the index sector; the whole flash is erased and its previous content cannot be saved",
		"warning": "no backup and no read back: only the bootloader's status of every write is checked; start the application to see that it runs"}
	if path != "" {
		res["path"] = path
	}
	if dry {
		res["dry_run"] = true
		res["would_need"] = "confirm=" + tokProgram + ", confirm_config=" + tokBlind
		return res, nil
	}
	if err := tokenIs(a, "confirm", tokProgram, "programming flash"); err != nil {
		return nil, err
	}
	if err := tokenIs(a, "confirm_config", tokBlind, "write_only=true (the whole flash is erased, no backup is possible, the result cannot be read back)"); err != nil {
		return nil, err
	}
	t0 := time.Now()
	if err := d.cl.FlashErase(); err != nil {
		return nil, fmt.Errorf("flash erase: %w", err)
	}
	if err := d.cl.Write(jnbl.SpaceFlash, 0, im.Data, true); err != nil {
		return nil, fmt.Errorf("%w (the flash was erased; the image is partly written: program again)", err)
	}
	res["seconds"] = time.Since(t0).Seconds()
	// A read-protected JN5169 answered RESET with 0x7F: the image is written
	// all the same, so this is no failed program.
	if err := d.maybeReset(ctx, a, res, "programmed"); err != nil {
		res["reset_error"] = err.Error()
		res["next"] = "reset the board by hand with SPI MISO released"
	}
	return res, nil
}

func (d *device) flashProgram(ctx context.Context, a map[string]any) (map[string]any, error) {
	if err := d.needSupported(); err != nil {
		return nil, err
	}
	dry, err := optBool(a, "dry_run")
	if err != nil {
		return nil, argErr(err)
	}
	if _, err := optBool(a, "reset_after"); err != nil {
		return nil, argErr(err)
	}
	mode, err := eraseMode(a)
	if err != nil {
		return nil, argErr(err)
	}
	blind, err := optBool(a, "write_only")
	if err != nil {
		return nil, argErr(err)
	}
	im, addr, path, err := d.loadImage(a)
	if err != nil {
		return nil, err
	}
	if im.Prefixed || im.Boot {
		if err := im.CheckImage(); err != nil {
			hint := ""
			if !im.Prefixed {
				hint = "; format=raw writes a dump unchecked"
			}
			return nil, argErr(fmt.Errorf("%w (nothing was erased%s)", err, hint))
		}
	}
	if blind {
		return d.programBlind(ctx, a, im, path, mode, dry)
	}
	if err := d.needWritable(); err != nil {
		if d.chip.WriteOnly {
			return nil, status.Errorf(codes.FailedPrecondition, "%v; it can be programmed without backup and verify: write_only=true, erase=chip, confirm_config=%s", err, tokBlind)
		}
		return nil, err
	}
	var bk *backup
	var bkSum map[string]any
	if !dry {
		if err := tokenIs(a, "confirm", tokProgram, "programming flash"); err != nil {
			return nil, err
		}
		if mode == "chip" {
			if err := tokenIs(a, "confirm_config", tokEraseChip, "erase=chip (the whole flash is erased first; data outside the image is lost)"); err != nil {
				return nil, err
			}
		}
		if bk, bkSum, err = d.loadGate(a); err != nil {
			return nil, err
		}
	}
	t0 := time.Now()
	res := map[string]any{"address": hex32(addr), "bytes": float64(len(im.Data)), "image_sha256": shaHex(im.Data), "erase": mode, "prefixed_image": im.Prefixed}
	if im.Prefixed {
		res["firmware_id"] = hex32(im.FirmwareID)
	}
	if path != "" {
		res["path"] = path
	}
	var p *writePlan
	if mode == "sectors" {
		if p, err = d.planSectors(addr, im.Data); err != nil {
			return nil, err
		}
		p.report(res)
		res["kept"] = "every sector outside the image, the bytes of partly covered sectors outside it, the EEPROM and the index sector"
	} else {
		res["kept"] = "the EEPROM and the index sector; the whole flash is erased"
		if bk != nil {
			res["lost_sectors_outside_image"] = nonBlankOutside(bk.flash, addr, len(im.Data))
		}
	}
	if dry {
		res["dry_run"] = true
		need := "confirm=" + tokProgram + ", backup=<FlashProgramming.backup .bin>"
		if mode == "chip" {
			need += ", confirm_config=" + tokEraseChip
		}
		res["would_need"] = need
		return res, nil
	}
	if mode == "sectors" {
		err = d.executeSectors(p)
	} else {
		err = d.executeChip(addr, im.Data)
	}
	if err != nil {
		return nil, err
	}
	res["verified"], res["seconds"], res["backup"] = true, time.Since(t0).Seconds(), bkSum
	if err := d.maybeReset(ctx, a, res, "programmed"); err != nil {
		return nil, err
	}
	return res, nil
}

// writeEEPROM writes a whole EEPROM image and reads it back.
func (d *device) writeEEPROM(e []byte) error {
	if len(e) != d.chip.EEPROMBytes {
		return fmt.Errorf("EEPROM image of %d bytes, the chip has %d", len(e), d.chip.EEPROMBytes)
	}
	return d.withEEPROM(func() error {
		if err := d.cl.Write(jnbl.SpaceEEPROM, 0, e, false); err != nil {
			return err
		}
		got, err := d.cl.Read(jnbl.SpaceEEPROM, 0, len(e), nil)
		if err != nil {
			return err
		}
		if !bytes.Equal(got, e) {
			return status.Error(codes.DataLoss, "the EEPROM reads back different bytes after writing")
		}
		return nil
	})
}

// eepromPreflight proves, before the first erase, that the EEPROM of a
// restore can be written: its size fits, the extension is there and built for
// this part and, with probe, the EEPROM answers through it. The extension stays
// loaded in d.ext, so the restore cannot find another file after the erase.
func (d *device) eepromPreflight(e []byte, probe bool) error {
	if len(e) != d.chip.EEPROMBytes {
		return status.Errorf(codes.FailedPrecondition, "the EEPROM copy has %d bytes, this %s has %d: nothing was changed", len(e), d.chip.Name, d.chip.EEPROMBytes)
	}
	if !d.chip.NativeEEPROM() {
		ext, b, err := d.parsedExtension()
		if err != nil {
			return fmt.Errorf("%w: nothing was changed", err)
		}
		d.ext, d.extBytes = ext, b
	}
	if !probe {
		return nil
	}
	err := d.withEEPROM(func() error {
		_, err := d.cl.Read(jnbl.SpaceEEPROM, 0, jnbl.EEPROMChunk, nil)
		return err
	})
	if err != nil {
		return fmt.Errorf("the EEPROM is not reachable (%w): nothing was changed", err)
	}
	return nil
}

// withHeader adds the sector of the boot header to a restore plan that changes
// anything: it is always erased first and written last.
func (p *writePlan) withHeader(flash []byte, eeprom bool) {
	if len(p.sectors) > 0 && p.sectors[0].idx == 0 || len(p.sectors) == 0 && !eeprom {
		return
	}
	p.sectors = append([]sectorPlan{{idx: 0, want: flash[:jnbl.SectorBytes]}}, p.sectors...)
	p.unchanged--
}

// restore writes flash and, when given, the EEPROM so that the application can
// start only with all of it in place: the sector with the boot header is
// erased first and written last. Interrupted in between, the chip starts its
// bootloader and the restore can be run again. p is nil for a chip erase.
func (d *device) restore(p *writePlan, flash, eeprom []byte) error {
	const head = jnbl.SectorBytes
	if p != nil && len(p.sectors) == 0 {
		return nil
	}
	if p == nil {
		if err := d.cl.FlashErase(); err != nil {
			return fmt.Errorf("flash erase: %w (the flash may be erased)", err)
		}
	} else if err := d.cl.SectorErase(0); err != nil {
		return errFirstSectorErase(0, err)
	}
	middle := func() error {
		b, err := d.cl.Read(jnbl.SpaceFlash, 0, 64, nil)
		if err != nil {
			return fmt.Errorf("blank check: %w", err)
		}
		if !jnbl.Blank(b) {
			return status.Error(codes.DataLoss, "the boot header is not blank after the erase request")
		}
		if p == nil { // for bootloaders without SECTOR_ERASE
			err = d.writeVerified(head, flash[head:])
		} else {
			err = d.executeSectors(&writePlan{sectors: p.sectors[1:]})
		}
		if err != nil || eeprom == nil {
			return err
		}
		if err := d.writeEEPROM(eeprom); err != nil {
			return fmt.Errorf("EEPROM: %w", err)
		}
		return nil
	}
	if err := middle(); err != nil {
		return fmt.Errorf("%w (the boot header is erased, so the chip starts only its bootloader: run the restore again)", err)
	}
	if err := d.writeVerified(0, flash[:head]); err != nil {
		return fmt.Errorf("%w (everything but the boot header is restored and verified; the header was being written, so the application may or may not start: run the restore again)", err)
	}
	return nil
}

// writeVerified writes erased flash, highest address first, and reads it back.
func (d *device) writeVerified(addr uint32, data []byte) error {
	if err := d.cl.Write(jnbl.SpaceFlash, addr, data, true); err != nil {
		return err
	}
	got, err := d.cl.Read(jnbl.SpaceFlash, addr, len(data), nil)
	if err != nil {
		return fmt.Errorf("verify: %w", err)
	}
	if !bytes.Equal(got, data) {
		return status.Errorf(codes.DataLoss, "the flash at 0x%08X reads back different bytes after writing", addr)
	}
	return nil
}

func (d *device) flashRestore(ctx context.Context, a map[string]any) (_ map[string]any, err error) {
	if err := d.needSupported(); err != nil {
		return nil, err
	}
	bpath, err := progarg.BackupPath(a)
	if err != nil {
		return nil, argErr(err)
	}
	a["backup"] = bpath
	dry, err := optBool(a, "dry_run")
	if err != nil {
		return nil, argErr(err)
	}
	withEEPROM, err := optBool(a, "include_eeprom")
	if err != nil {
		return nil, argErr(err)
	}
	if _, err := optBool(a, "reset_after"); err != nil {
		return nil, argErr(err)
	}
	mode, err := eraseMode(a)
	if err != nil {
		return nil, argErr(err)
	}
	if err := d.needWritable(); err != nil {
		return nil, err
	}
	if !dry {
		if err := tokenIs(a, "confirm", tokRestore, "restoring flash"); err != nil {
			return nil, err
		}
		if withEEPROM {
			if err := tokenIs(a, "confirm_config", tokRestoreEEPROM, "include_eeprom=true (the EEPROM/PDM is overwritten with the backup's)"); err != nil {
				return nil, err
			}
		}
	}
	bk, live, err := d.openBackup(a)
	if err != nil {
		return nil, err
	}
	clone, err := bk.m.ForRestore(bk.path, live, a, false)
	if err != nil {
		return nil, err
	}
	var eeprom []byte
	if withEEPROM {
		if eeprom = bk.eeprom; eeprom == nil {
			return nil, status.Errorf(codes.FailedPrecondition, "include_eeprom=true but backup %s has no EEPROM copy (%s)", bk.path, bk.m.EEPROMSkip)
		}
		defer func() { d.ext, d.extBytes = nil, nil }()
		if err := d.eepromPreflight(eeprom, !dry); err != nil {
			return nil, err
		}
	}
	t0 := time.Now()
	res := map[string]any{"backup": bk.summary(), "warning": zigbeeWarn, "erase": mode, "include_eeprom": withEEPROM}
	var p *writePlan
	if mode == "sectors" {
		if p, err = d.planSectors(0, bk.flash); err != nil {
			return nil, err
		}
		p.withHeader(bk.flash, withEEPROM)
		p.report(res)
	}
	if dry {
		res["dry_run"] = true
		return res, nil
	}
	own, err := flashbackup.Receive(clone, func() (map[string]any, error) { return d.flashBackup(map[string]any{}) })
	if err != nil {
		return nil, err
	}
	defer func() { err = own.Wrap(err) }()
	own.Report(res)
	if err := d.restore(p, bk.flash, eeprom); err != nil {
		return nil, fmt.Errorf("restore: %w", err)
	}
	if withEEPROM {
		res["eeprom_matches_backup"] = true
	}
	res["flash_matches_backup"] = true
	res["seconds"] = time.Since(t0).Seconds()
	if err := d.maybeReset(ctx, a, res, "restored"); err != nil {
		return nil, err
	}
	return res, nil
}

func (d *device) flashErase(a map[string]any) (map[string]any, error) {
	c := d.chip
	if err := d.needSupported(); err != nil {
		return nil, err
	}
	mode, _ := a["mode"].(string)
	if mode == "" {
		mode = "sectors"
	}
	if mode != "sectors" {
		if err := progarg.Unused(a, "mode="+mode, progarg.WholeFlash...); err != nil {
			return nil, argErr(err)
		}
	}
	if err := d.needWritable(); err != nil {
		return nil, err
	}
	var first, count int
	switch mode {
	case "sectors":
		addr, ok, err := u32Arg(a, "address")
		if err != nil {
			return nil, argErr(err)
		} else if !ok {
			return nil, argErr(errors.New("mode=sectors needs address and length"))
		}
		l, err := progarg.NeedLength(a, c.FlashBytes)
		if err != nil {
			return nil, argErr(err)
		}
		if addr%jnbl.SectorBytes != 0 {
			return nil, argErr(fmt.Errorf("address 0x%08X is not aligned to the %d-byte sector", addr, jnbl.SectorBytes))
		}
		first, count = int(addr)/jnbl.SectorBytes, (l+jnbl.SectorBytes-1)/jnbl.SectorBytes
		if err := d.flashRange(addr, count*jnbl.SectorBytes); err != nil {
			return nil, err
		}
		if count*jnbl.SectorBytes == c.FlashBytes {
			err = tokenIs(a, "confirm", tokEraseChip, "erasing every sector of the flash")
		} else {
			err = tokenIs(a, "confirm", tokEraseSectors, "erasing flash sectors")
		}
		if err != nil {
			return nil, err
		}
	case "chip":
		if err := tokenIs(a, "confirm", tokEraseChip, "erasing the whole flash"); err != nil {
			return nil, err
		}
	case "eeprom":
		if err := tokenIs(a, "confirm", tokEraseEEPROM, "erasing the EEPROM (all PDM records: network keys, frame counters, configuration)"); err != nil {
			return nil, err
		}
	default:
		return nil, argErr(fmt.Errorf("mode %q: want sectors, chip or eeprom", mode))
	}
	bk, sum, err := d.loadGate(a)
	if err != nil {
		return nil, err
	}
	t0 := time.Now()
	res := map[string]any{"mode": mode, "backup": sum}
	switch mode {
	case "sectors":
		for i := first + count - 1; i >= first; i-- {
			if err := d.cl.SectorErase(i); err != nil {
				if i == first+count-1 && (jnbl.IsNotSupported(err) || errors.Is(err, jnbl.ErrTimeout)) {
					return nil, errFirstSectorErase(i, err)
				}
				return nil, fmt.Errorf("%w (%d of %d sectors erased)", err, first+count-1-i, count)
			}
		}
		b, err := d.cl.Read(jnbl.SpaceFlash, uint32(first*jnbl.SectorBytes), count*jnbl.SectorBytes, nil)
		if err != nil {
			return nil, fmt.Errorf("blank check: %w", err)
		}
		if !jnbl.Blank(b) {
			return nil, status.Error(codes.DataLoss, "the sectors are not blank after erasing")
		}
		res["erased_from"], res["erased_to"], res["sectors"] = hex32(uint32(first*jnbl.SectorBytes)), hex32(uint32((first+count)*jnbl.SectorBytes)), float64(count)
		res["blank_verified"] = true
	case "chip":
		if err := d.cl.FlashErase(); err != nil {
			return nil, err
		}
		b, err := d.cl.Read(jnbl.SpaceFlash, 0, c.FlashBytes, nil)
		if err != nil {
			return nil, fmt.Errorf("blank check: %w", err)
		}
		if !jnbl.Blank(b) {
			return nil, status.Error(codes.DataLoss, "the flash is not blank after erasing")
		}
		res["blank_verified"], res["kept"] = true, "the EEPROM and the index sector"
	case "eeprom":
		if bk.eeprom == nil {
			return nil, status.Errorf(codes.FailedPrecondition, "erasing the EEPROM needs a backup that includes it: %s has none (%s)", bk.path, bk.m.EEPROMSkip)
		}
		var after []byte
		err := d.withEEPROM(func() error {
			if err := d.cl.EEPROMErase(true); err != nil {
				return err
			}
			var err error
			after, err = d.cl.Read(jnbl.SpaceEEPROM, 0, c.EEPROMBytes, nil)
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("EEPROM erase: %w", err)
		}
		res["eeprom_sha256_after"] = shaHex(after)
		if bytes.Count(after, after[:1]) == len(after) {
			res["eeprom_uniform_byte"] = fmt.Sprintf("0x%02X", after[0])
		}
		res["kept"] = "the flash and the index sector"
	}
	res["erase_seconds"] = time.Since(t0).Seconds()
	return res, nil
}
