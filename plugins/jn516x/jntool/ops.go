package jntool

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
)

// BackupFormat is the manifest format of hwlab's jn516x plugin: backups of
// this tool are restorable with FlashProgramming.restore too.
const BackupFormat = "hwlab-jn516x-flash-backup/1"

// Warning is stored in every manifest.
const Warning = "this backup holds the chip's whole firmware and its Zigbee network: the network key, the trust center link keys and the frame counters of the time it was taken. Never share it. Restore it only onto the same chip; after the network ran on, a restore rolls the frame counters back and devices may refuse the coordinator's frames until they join again"

// Manifest ties a backup to one chip (the fields of hwlab's jn516x plugin,
// plus the code read protection and the tool).
type Manifest struct {
	Format      string  `json:"format"`
	CreatedUTC  string  `json:"created_utc"`
	File        string  `json:"file,omitempty"`
	SizeBytes   int     `json:"size_bytes"`
	SHA256      string  `json:"sha256,omitempty"`
	SecondRead  string  `json:"second_read_sha256,omitempty"`
	Chip        string  `json:"chip"`
	ChipID      string  `json:"chip_id"`
	Bootloader  string  `json:"bootloader_version"`
	FirmwareID  string  `json:"firmware_id"`
	FactoryMAC  string  `json:"factory_mac"`
	CustomerMAC string  `json:"customer_mac"`
	CRP         string  `json:"code_read_protection"`
	EEPROMFile  string  `json:"eeprom_file,omitempty"`
	EEPROMBytes int     `json:"eeprom_bytes,omitempty"`
	EEPROMSHA   string  `json:"eeprom_sha256,omitempty"`
	EEPROMRead2 string  `json:"eeprom_second_read_sha256,omitempty"`
	EEPROMSkip  string  `json:"eeprom_skipped,omitempty"`
	Extension   string  `json:"extension_sha256,omitempty"`
	NoBackup    string  `json:"no_backup,omitempty"`
	Port        string  `json:"port,omitempty"`
	Tool        string  `json:"tool"`
	ReadSeconds float64 `json:"read_seconds"`
	Warning     string  `json:"warning"`
}

func shaHex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func hex32(v uint32) string { return fmt.Sprintf("0x%08X", v) }

func (s *Session) identity() Manifest {
	c := s.Chip
	m := Manifest{Format: BackupFormat, Chip: c.Name, ChipID: hex32(c.ChipID), Bootloader: hex32(c.Bootloader), FirmwareID: hex32(c.FirmwareID),
		CRP: c.Settings.CRP.String(), SizeBytes: c.FlashBytes, Warning: Warning, Tool: "jn516x-tool"}
	if c.MACReadable {
		m.FactoryMAC, m.CustomerMAC = jnbl.MACString(c.FactoryMAC), jnbl.MACString(c.CustomerMAC)
	}
	return m
}

// supported refuses chips the tool does not handle.
func (s *Session) supported() error {
	c := s.Chip
	if c.Part != jnbl.PartJN5168 && c.Part != jnbl.PartJN5169 {
		return fmt.Errorf("%s: %s", c.Name, c.ReadOnlyWhy)
	}
	return nil
}

// ErrReadProtected means the flash cannot be read: no backup is possible.
var ErrReadProtected = errors.New("the chip's flash is read protected: no backup is possible")

// Info is what `info` reports.
type Info struct {
	Chip, ChipID, Bootloader, FirmwareID string
	FlashBytes, RAMBytes, EEPROMBytes    int
	FactoryMAC, CustomerMAC              string
	CRP                                  string
	Readable                             bool
	EEPROM                               string
	Why                                  string
}

// EEPROMAccess says how the EEPROM can be reached: "native" (the
// bootloader serves it), "extension <path>", or why not.
func (s *Session) EEPROMAccess() (string, bool) {
	if s.Chip.NativeEEPROM() {
		return "native (the bootloader serves EEPROM requests)", true
	}
	if s.o.ExtensionBytes != nil {
		return "extension (built in, simulator)", true
	}
	if _, err := os.Stat(s.o.Extension); err != nil {
		return fmt.Sprintf("not reachable: NXP's %s is not at %s (OpenLumi's jntools installs it there; pass --extension)", s.Chip.ExtensionName(), s.o.Extension), false
	}
	return "extension " + s.o.Extension, true
}

// Info describes the chip.
func (s *Session) Info() Info {
	c := s.Chip
	in := Info{Chip: c.Name, ChipID: hex32(c.ChipID), Bootloader: hex32(c.Bootloader), FirmwareID: hex32(c.FirmwareID),
		FlashBytes: c.FlashBytes, RAMBytes: c.RAMBytes, EEPROMBytes: c.EEPROMBytes, CRP: c.Settings.CRP.String(),
		Readable: c.Writable, Why: c.ReadOnlyWhy}
	in.FactoryMAC, in.CustomerMAC = "hidden (read protection)", "hidden (read protection)"
	if c.MACReadable {
		in.FactoryMAC, in.CustomerMAC = jnbl.MACString(c.FactoryMAC), jnbl.MACString(c.CustomerMAC)
	}
	in.EEPROM, _ = s.EEPROMAccess()
	return in
}

func (s *Session) extension() ([]byte, error) {
	if s.o.ExtensionBytes != nil {
		return s.o.ExtensionBytes, nil
	}
	b, err := os.ReadFile(s.o.Extension)
	if err != nil {
		return nil, fmt.Errorf("the EEPROM of the %s needs NXP's %s (not distributed with this tool; OpenLumi's jntools installs it in /usr/share/iot/, its public source is openlumi/openwrt package/utils/jntools/src/jennicProgrammer/): %w", s.Chip.Name, s.Chip.ExtensionName(), err)
	}
	return b, nil
}

// Delays around the extension (variables for tests).
var (
	ExtensionStart  = 50 * time.Millisecond
	ExtensionReturn = 500 * time.Millisecond
)

// parsedExtension reads NXP's extension and checks it against the chip.
func (s *Session) parsedExtension() (*jnbl.Extension, []byte, error) {
	b, err := s.extension()
	if err != nil {
		return nil, nil, err
	}
	ext, err := jnbl.ParseExtension(b, s.Chip.RAMBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", s.o.Extension, err)
	}
	got, want := jnbl.PartByte(ext.FirmwareID), byte(s.Chip.Part>>12)
	if got != want && (s.Chip.Part != jnbl.PartJN5169 || got != 0x09) {
		return nil, nil, fmt.Errorf("%s is built for another part (firmware id %s) than this %s", s.o.Extension, hex32(ext.FirmwareID), s.Chip.Name)
	}
	return ext, b, nil
}

// withEEPROM runs fn with EEPROM requests served: by the bootloader itself,
// or inside NXP's extension loaded into RAM. The bootloader restarts at
// 38400 Bd after the extension: the session stays there.
func (s *Session) withEEPROM(fn func() error) error {
	if s.Chip.NativeEEPROM() {
		return fn()
	}
	ext, b, err := s.parsedExtension()
	if err != nil {
		return err
	}
	for off := 0; off < len(ext.Text); off += jnbl.MaxChunk {
		ch := ext.Text[off:min(off+jnbl.MaxChunk, len(ext.Text))]
		a := ext.TextStart + uint32(off)
		if err := s.cl.WriteChunk(jnbl.SpaceRAM, a, ch); err != nil {
			return fmt.Errorf("load extension: %w", err)
		}
		rb, err := s.cl.ReadChunk(jnbl.SpaceRAM, a, len(ch))
		if err != nil {
			return fmt.Errorf("load extension: %w", err)
		}
		if !bytes.Equal(rb, ch) {
			return fmt.Errorf("load extension: RAM at 0x%08X reads back different bytes", a)
		}
	}
	zero := make([]byte, jnbl.MaxChunk)
	for off := uint32(0); off < ext.BSSLen; off += jnbl.MaxChunk {
		if err := s.cl.WriteChunk(jnbl.SpaceRAM, ext.BSSStart+off, zero[:min(jnbl.MaxChunk, int(ext.BSSLen-off))]); err != nil {
			return fmt.Errorf("clear extension BSS: %w", err)
		}
	}
	if err := s.cl.Run(ext.Reset); err != nil {
		return fmt.Errorf("start extension at 0x%08X: %w", ext.Reset, err)
	}
	s.ExtensionSHA = shaHex(b)
	time.Sleep(ExtensionStart)
	_ = s.cl.Flush()
	ferr := fn()
	return errors.Join(ferr, s.leaveExtension())
}

func (s *Session) leaveExtension() error {
	if err := s.cl.Run(jnbl.BootloaderEntry); err != nil {
		return fmt.Errorf("return to the bootloader: %w", err)
	}
	time.Sleep(ExtensionReturn)
	if err := s.hostBaud(ROMBaud); err != nil {
		return err
	}
	if _, _, err := s.cl.ChipID(s.o.Timeout); err != nil {
		return fmt.Errorf("the bootloader did not answer after the extension: %w", err)
	}
	return s.cl.SelectFlash(jnbl.FlashInternal)
}

func (s *Session) readTwice(sp jnbl.Space, n int, what string) ([]byte, string, error) {
	s.logf("reading the %s (%d bytes), first pass", what, n)
	a, err := s.cl.Read(sp, 0, n, nil)
	if err != nil {
		return nil, "", fmt.Errorf("%s, first read: %w", what, err)
	}
	s.logf("reading the %s, second pass", what)
	b, err := s.cl.Read(sp, 0, n, nil)
	if err != nil {
		return nil, "", fmt.Errorf("%s, second read: %w", what, err)
	}
	if !bytes.Equal(a, b) {
		return nil, "", fmt.Errorf("the two %s reads disagree (%s, %s): nothing was stored; try --baud 38400", what, shaHex(a), shaHex(b))
	}
	return a, shaHex(b), nil
}

// BackupOptions of Backup.
type BackupOptions struct {
	// EEPROM: "auto" (when reachable), "on" (required) or "off".
	EEPROM string
	// AllowNoBackup stores a manifest without data for a read-protected
	// chip instead of failing.
	AllowNoBackup bool
	Port          string
}

// Backup reads the flash twice and the EEPROM twice and stores them in dir
// with a manifest (0600; dir 0700). It changes nothing on the chip.
func (s *Session) Backup(dir string, o BackupOptions) (*Manifest, string, error) {
	if err := s.supported(); err != nil {
		return nil, "", err
	}
	if o.EEPROM == "" {
		o.EEPROM = "auto"
	}
	if o.EEPROM != "auto" && o.EEPROM != "on" && o.EEPROM != "off" {
		return nil, "", fmt.Errorf("--eeprom %q: want auto, on or off", o.EEPROM)
	}
	m := s.identity()
	m.Port = o.Port
	if !s.Chip.Writable {
		if s.Chip.Settings.CRP == jnbl.CRPNone {
			return nil, "", fmt.Errorf("cannot read the chip: %s", s.Chip.ReadOnlyWhy)
		}
		why := fmt.Errorf("%w (%s)", ErrReadProtected, s.Chip.ReadOnlyWhy)
		if !o.AllowNoBackup {
			return nil, "", why
		}
		m.NoBackup, m.CreatedUTC, m.SizeBytes = why.Error(), time.Now().UTC().Format(time.RFC3339), 0
		path, err := writeManifest(dir, fmt.Sprintf("jn516x-no-backup-%s.json", strings.ToLower(strings.TrimPrefix(m.ChipID, "0x"))), &m)
		return &m, path, err
	}
	access, reachable := s.EEPROMAccess()
	if o.EEPROM == "on" && !reachable {
		return nil, "", fmt.Errorf("the EEPROM (the network) is %s; nothing was read. A flash-only backup needs --eeprom off", access)
	}
	if err := s.Fast(); err != nil {
		return nil, "", err
	}
	t0 := time.Now()
	flash, sum, err := s.readTwice(jnbl.SpaceFlash, s.Chip.FlashBytes, "flash")
	if err != nil {
		return nil, "", err
	}
	m.SHA256, m.SecondRead = sum, sum
	var eep []byte
	switch {
	case o.EEPROM == "off":
		m.EEPROMSkip = "--eeprom off"
	case !reachable:
		m.EEPROMSkip = "the EEPROM (PDM) was not read: " + access
	default:
		err := s.withEEPROM(func() error {
			var err error
			eep, m.EEPROMSHA, err = s.readTwice(jnbl.SpaceEEPROM, s.Chip.EEPROMBytes, "EEPROM")
			return err
		})
		if err != nil {
			return nil, "", fmt.Errorf("EEPROM: %w (nothing was stored)", err)
		}
		m.EEPROMRead2, m.EEPROMBytes, m.Extension = m.EEPROMSHA, len(eep), s.ExtensionSHA
	}
	m.ReadSeconds = time.Since(t0).Seconds()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", err
	}
	mac := strings.ToLower(strings.ReplaceAll(m.FactoryMAC, ":", ""))
	m.File = fmt.Sprintf("jn516x-flash-%s-%s.bin", mac, m.SHA256[:12])
	if eep != nil {
		m.EEPROMFile = fmt.Sprintf("jn516x-eeprom-%s-%s.bin", mac, m.EEPROMSHA[:12])
		m.File = fmt.Sprintf("jn516x-flash-%s-%s-%s.bin", mac, m.SHA256[:12], m.EEPROMSHA[:8])
		if err := writeNew(filepath.Join(dir, m.EEPROMFile), eep); err != nil {
			return nil, "", err
		}
	}
	if err := writeNew(filepath.Join(dir, m.File), flash); err != nil {
		return nil, "", err
	}
	m.CreatedUTC = time.Now().UTC().Format(time.RFC3339)
	if _, err := writeManifest(dir, m.File+".json", &m); err != nil {
		return nil, "", err
	}
	if err := writeSums(dir, m.File, m.File+".json", m.EEPROMFile); err != nil {
		return nil, "", err
	}
	return &m, filepath.Join(dir, m.File), nil
}

// writeSums stores SHA256SUMS of the backup's files (sha256sum -c on any
// machine checks a copy).
func writeSums(dir string, names ...string) error {
	var b strings.Builder
	for _, n := range names {
		if n == "" {
			continue
		}
		d, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s  %s\n", shaHex(d), n)
	}
	return os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(b.String()), 0o600)
}

// writeNew stores b at path (0600) unless an identical file is there.
func writeNew(path string, b []byte) error {
	if old, err := os.ReadFile(path); err == nil {
		if !bytes.Equal(old, b) {
			return fmt.Errorf("%s exists with different content: refusing to overwrite it", path)
		}
		return nil
	}
	return os.WriteFile(path, b, 0o600)
}

func writeManifest(dir, name string, m *Manifest) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, name)
	return p, os.WriteFile(p, append(b, '\n'), 0o600)
}

// Backup is a stored backup, checked against its manifest.
type Backup struct {
	Path   string
	Flash  []byte
	EEPROM []byte
	M      Manifest
}

// FindBackup accepts a backup's .bin, its manifest, or a directory holding
// exactly one backup.
func FindBackup(p string) (string, error) {
	st, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return strings.TrimSuffix(p, ".json"), nil
	}
	m, _ := filepath.Glob(filepath.Join(p, "jn516x-flash-*.bin.json"))
	switch len(m) {
	case 0:
		return "", fmt.Errorf("no backup (jn516x-flash-*.bin.json) in %s", p)
	case 1:
		return strings.TrimSuffix(m[0], ".json"), nil
	}
	return "", fmt.Errorf("%d backups in %s: name the .bin", len(m), p)
}

// LoadBackup reads a backup and checks its files against the manifest.
func LoadBackup(p string) (*Backup, error) {
	path, err := FindBackup(p)
	if err != nil {
		return nil, err
	}
	mb, err := os.ReadFile(path + ".json")
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	bk := &Backup{Path: path}
	if err := json.Unmarshal(mb, &bk.M); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	m := bk.M
	if m.Format != BackupFormat {
		return nil, fmt.Errorf("manifest format %q, want %q", m.Format, BackupFormat)
	}
	if bk.Flash, err = os.ReadFile(path); err != nil {
		return nil, err
	}
	if shaHex(bk.Flash) != m.SHA256 || len(bk.Flash) != m.SizeBytes || m.SHA256 != m.SecondRead {
		return nil, fmt.Errorf("%s does not match the SHA-256/size of its manifest: refusing to use it", path)
	}
	if m.EEPROMFile != "" {
		if filepath.Base(m.EEPROMFile) != m.EEPROMFile {
			return nil, fmt.Errorf("manifest eeprom_file %q is not a plain file name", m.EEPROMFile)
		}
		e, err := os.ReadFile(filepath.Join(filepath.Dir(path), m.EEPROMFile))
		if err != nil {
			return nil, fmt.Errorf("EEPROM file of the backup: %w", err)
		}
		if shaHex(e) != m.EEPROMSHA || len(e) != m.EEPROMBytes || m.EEPROMSHA != m.EEPROMRead2 {
			return nil, fmt.Errorf("%s does not match its manifest: refusing to use the backup", m.EEPROMFile)
		}
		bk.EEPROM = e
	}
	return bk, nil
}

// sameChip refuses a backup of another chip.
func (s *Session) sameChip(bk *Backup) error {
	id, m := s.identity(), bk.M
	if m.ChipID != id.ChipID || m.FactoryMAC != id.FactoryMAC || m.SizeBytes != id.SizeBytes || id.FactoryMAC == "" {
		return fmt.Errorf("the backup is of another chip (%s %s, factory MAC %s, %d bytes) than this one (%s %s, factory MAC %s, %d bytes)",
			m.Chip, m.ChipID, m.FactoryMAC, m.SizeBytes, id.Chip, id.ChipID, id.FactoryMAC, id.SizeBytes)
	}
	return nil
}

// VerifyResult compares the chip with a backup.
type VerifyResult struct {
	FlashMatches  bool
	FlashSHA      string
	EEPROMChecked bool
	EEPROMMatches bool
	EEPROMSHA     string
	EEPROMNote    string
}

// Verify reads the flash (and the EEPROM, when the backup has it and it is
// reachable) once and compares it with the backup. It changes nothing.
func (s *Session) Verify(bk *Backup) (*VerifyResult, error) {
	if err := s.supported(); err != nil {
		return nil, err
	}
	if !s.Chip.Writable {
		if s.Chip.Settings.CRP == jnbl.CRPNone {
			return nil, fmt.Errorf("cannot read the chip: %s", s.Chip.ReadOnlyWhy)
		}
		return nil, fmt.Errorf("%w (%s)", ErrReadProtected, s.Chip.ReadOnlyWhy)
	}
	if err := s.sameChip(bk); err != nil {
		return nil, err
	}
	if err := s.Fast(); err != nil {
		return nil, err
	}
	r := &VerifyResult{}
	f, err := s.cl.Read(jnbl.SpaceFlash, 0, s.Chip.FlashBytes, nil)
	if err != nil {
		return nil, fmt.Errorf("flash: %w", err)
	}
	r.FlashSHA, r.FlashMatches = shaHex(f), bytes.Equal(f, bk.Flash)
	switch access, ok := s.EEPROMAccess(); {
	case bk.EEPROM == nil:
		r.EEPROMNote = "the backup has no EEPROM copy"
	case !ok:
		r.EEPROMNote = "EEPROM not compared: " + access
	default:
		err := s.withEEPROM(func() error {
			e, err := s.cl.Read(jnbl.SpaceEEPROM, 0, s.Chip.EEPROMBytes, nil)
			if err == nil {
				r.EEPROMChecked, r.EEPROMSHA, r.EEPROMMatches = true, shaHex(e), bytes.Equal(e, bk.EEPROM)
			}
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("EEPROM: %w", err)
		}
	}
	return r, nil
}

// RestoreOptions of Restore.
type RestoreOptions struct {
	// Confirm must be the chip's factory MAC as printed by info.
	Confirm string
	// NoEEPROM restores the flash only.
	NoEEPROM bool
}

// Restore writes a backup of this chip back. Every precondition is checked
// and the EEPROM proven reachable before anything is changed; then:
//
//  1. the whole flash is erased: the chip has no image to boot, a reset
//     starts its bootloader;
//  2. the EEPROM is written and read back;
//  3. the flash is written, the highest address first, so the boot header
//     at offset 0 comes last, and read back.
//
// Interrupted at any step, the chip boots nothing but its bootloader (no
// valid boot header), never the old firmware on the backup's network state
// or the backup's firmware on a half-written EEPROM: running restore again
// completes it.
func (s *Session) Restore(bk *Backup, o RestoreOptions) error {
	if err := s.supported(); err != nil {
		return err
	}
	if !s.Chip.Writable {
		return fmt.Errorf("the chip is not writable with a check: %s", s.Chip.ReadOnlyWhy)
	}
	if err := s.sameChip(bk); err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(o.Confirm), bk.M.FactoryMAC) {
		return fmt.Errorf("restore overwrites the chip's flash and EEPROM with the backup's: pass --confirm-restore %s (the factory MAC of this chip and backup)", bk.M.FactoryMAC)
	}
	if len(bk.Flash) < 16 || !bytes.Equal(bk.Flash[:12], jnbl.BootMagic) {
		return errors.New("the backup's flash has no boot header: nothing was changed")
	}
	withEEPROM := bk.EEPROM != nil && !o.NoEEPROM
	if withEEPROM {
		if len(bk.EEPROM) != s.Chip.EEPROMBytes {
			return fmt.Errorf("the backup's EEPROM has %d bytes, the chip %d", len(bk.EEPROM), s.Chip.EEPROMBytes)
		}
		if access, ok := s.EEPROMAccess(); !ok {
			return fmt.Errorf("the backup has an EEPROM copy but the EEPROM is %s (or pass --no-eeprom): nothing was changed", access)
		}
		if !s.Chip.NativeEEPROM() {
			if _, _, err := s.parsedExtension(); err != nil {
				return fmt.Errorf("%w: nothing was changed", err)
			}
		}
	}
	if err := s.Fast(); err != nil {
		return err
	}
	if withEEPROM {
		s.logf("checking EEPROM access")
		err := s.withEEPROM(func() error {
			_, err := s.cl.Read(jnbl.SpaceEEPROM, 0, jnbl.EEPROMChunk, nil)
			return err
		})
		if err != nil {
			return fmt.Errorf("the EEPROM is not reachable (%w): nothing was changed", err)
		}
	}
	s.logf("erasing the whole flash")
	if err := s.cl.FlashErase(); err != nil {
		return fmt.Errorf("flash erase: %w (run restore again)", err)
	}
	b, err := s.cl.Read(jnbl.SpaceFlash, 0, 64, nil)
	if err != nil {
		return fmt.Errorf("blank check after the erase: %w: run restore again", err)
	}
	if !jnbl.Blank(b) {
		return errors.New("the flash is not blank after the erase: run restore again")
	}
	if withEEPROM {
		s.logf("writing the EEPROM (%d bytes)", len(bk.EEPROM))
		err := s.withEEPROM(func() error {
			if err := s.cl.Write(jnbl.SpaceEEPROM, 0, bk.EEPROM, false); err != nil {
				return err
			}
			e, err := s.cl.Read(jnbl.SpaceEEPROM, 0, len(bk.EEPROM), nil)
			if err != nil {
				return fmt.Errorf("read-back: %w", err)
			}
			if !bytes.Equal(e, bk.EEPROM) {
				return errors.New("it reads back different bytes")
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("EEPROM: %w (the flash is erased, the chip starts only its bootloader: run restore again)", err)
		}
	}
	s.logf("writing the flash (%d bytes), the boot header last", len(bk.Flash))
	if err := s.cl.Write(jnbl.SpaceFlash, 0, bk.Flash, true); err != nil {
		return fmt.Errorf("%w (the flash is partly written without its boot header: run restore again)", err)
	}
	got, err := s.cl.Read(jnbl.SpaceFlash, 0, len(bk.Flash), nil)
	if err != nil {
		return fmt.Errorf("flash read-back: %w (run restore again)", err)
	}
	if !bytes.Equal(got, bk.Flash) {
		return errors.New("the flash reads back different bytes after writing: run restore again")
	}
	return nil
}
