package jntool

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
)

// Board is a gateway the tool knows, with the radio images it may take.
type Board struct {
	// ID is the OpenWrt board name (/tmp/sysinfo/board_name).
	ID   string
	Name string
	// FEM: the board has a front end (PA/LNA) the image must drive.
	FEM bool
	// Variants are the RF module names an image for this board carries
	// (zigate-jn5169-firmware rf_module.c: the name string of the variant).
	Variants []string
}

// Boards are the gateways whose images the tool checks.
var Boards = []Board{
	{ID: "xiaomi,dgnwg05lm", Name: "Xiaomi DGNWG05LM", FEM: false, Variants: []string{"JN5169-001-M00 ETSI", "JN5169-001-M00 FCC"}},
	{ID: "aqara,zhwg11lm", Name: "Aqara ZHWG11LM", FEM: true, Variants: []string{"ZHWG11LM SKY66112"}},
}

// BoardFiles are read in order for the board name.
var BoardFiles = []string{"/tmp/sysinfo/board_name", "/proc/device-tree/compatible"}

// DetectBoard names the board the tool runs on ("" when none is known).
func DetectBoard() (string, error) {
	for _, f := range BoardFiles {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		// The device tree's compatible is a NUL-separated list.
		for _, s := range strings.FieldsFunc(string(b), func(r rune) bool { return r == 0 || r == '\n' }) {
			for _, k := range Boards {
				if strings.TrimSpace(s) == k.ID {
					return k.ID, nil
				}
			}
		}
		if s := strings.TrimSpace(strings.Trim(string(b), "\x00")); s != "" {
			return s, nil
		}
	}
	return "", errors.New("the board is not known (no " + strings.Join(BoardFiles, ", ") + ")")
}

// ImageVariant is the RF module name an image carries, "" for an image
// without one (the stock ZiGate settings, LEGACY).
func ImageVariant(image []byte) string {
	for _, k := range Boards {
		for _, v := range k.Variants {
			if bytes.Contains(image, []byte(v)) {
				return v
			}
		}
	}
	for _, v := range []string{"JN5169-001-M03 ETSI", "JN5169-001-M03 FCC", "JN5169-001-M06 FCC", "E75-2G4M10S ETSI", "E75-2G4M10S FCC"} {
		if bytes.Contains(image, []byte(v)) {
			return v
		}
	}
	return ""
}

// CheckBoardImage refuses an image whose RF settings do not fit the board:
// a front-end image on a board without that front end drives lines wired
// to something else; an image without it leaves the front end off (deaf)
// or, LEGACY, drives it without a limit.
func CheckBoardImage(boardID string, image []byte) error {
	v := ImageVariant(image)
	for _, k := range Boards {
		if k.ID != boardID {
			continue
		}
		for _, ok := range k.Variants {
			if v == ok {
				return nil
			}
		}
		got := v
		if got == "" {
			got = "no RF module variant (LEGACY: the stock ZiGate settings)"
		}
		return fmt.Errorf("this image is for %s, not for the %s (it takes an image with %s)", got, k.Name, strings.Join(k.Variants, " or "))
	}
	return fmt.Errorf("board %q is not one the tool knows (%s)", boardID, knownBoards())
}

func knownBoards() string {
	var s []string
	for _, k := range Boards {
		s = append(s, k.ID)
	}
	return strings.Join(s, ", ")
}

// FlashOptions of Flash.
type FlashOptions struct {
	// Backup of this chip, taken before; nil with NoBackup.
	Backup *Backup
	// NoBackup flashes without a backup: no way back.
	NoBackup bool
	// Board is the board ID the image was checked against ("" with
	// SkipBoardCheck).
	Board          string
	SkipBoardCheck bool
	// SHA256 of the whole image file, from a source other than the file
	// (the guide's per-board line): required.
	SHA256 string
	// Retry an interrupted flash: the backup is checked as always (this
	// chip's, one restore takes), but the chip's flash, erased or partly
	// written, cannot equal it; it must hold no boot header instead.
	Retry bool
}

// FlashResult is what Flash did.
type FlashResult struct {
	Variant       string
	EEPROMErased  bool
	EEPROMChanged bool
	Verified      bool
}

// Flash replaces the chip's firmware with image and erases its EEPROM (the
// old network): a fresh start. Every precondition is checked first: the
// image (an NXP .bin for this chip), the board, the backup (this chip's,
// with its EEPROM, and the chip's flash still equal to it) unless
// NoBackup, and EEPROM access. Then the whole flash is erased (nothing
// bootable), the EEPROM erased, the image written with its boot header last
// and read back. Interrupted, the chip boots only its bootloader: run flash
// again.
func (s *Session) Flash(imageBytes []byte, o FlashOptions) (*FlashResult, error) {
	if err := s.supported(); err != nil {
		return nil, err
	}
	want := strings.ToLower(strings.TrimSpace(o.SHA256))
	if want == "" {
		return nil, errors.New("flash needs the image's SHA-256 (--sha256, from the guide's line for your board): nothing was changed")
	}
	if got := shaHex(imageBytes); got != want {
		return nil, fmt.Errorf("the image's SHA-256 is %s, not %s: copy it again; nothing was changed", got, want)
	}
	im, err := jnbl.ParseImage(imageBytes, false)
	if err != nil {
		return nil, err
	}
	if err := jnbl.CheckApplication(im.Data); err != nil {
		return nil, fmt.Errorf("%w: nothing was changed", err)
	}
	if !im.Prefixed || im.FirmwareID != s.Chip.FirmwareID {
		return nil, fmt.Errorf("the image (firmware id %s) is not built for this %s (%s)", hex32(im.FirmwareID), s.Chip.Name, hex32(s.Chip.FirmwareID))
	}
	if len(im.Data) > s.Chip.FlashBytes {
		return nil, fmt.Errorf("the image (%d bytes) does not fit the %d-byte flash", len(im.Data), s.Chip.FlashBytes)
	}
	r := &FlashResult{Variant: ImageVariant(imageBytes)}
	if !o.SkipBoardCheck {
		if err := CheckBoardImage(o.Board, imageBytes); err != nil {
			return nil, err
		}
	}
	blind := !s.Chip.Writable
	switch {
	case blind && (!s.Chip.WriteOnly || !o.NoBackup):
		if s.Chip.Settings.CRP != jnbl.CRPNone && s.Chip.WriteOnly {
			return nil, fmt.Errorf("%w: flashing it erases its firmware and network for good; only --no-backup goes on", ErrReadProtected)
		}
		return nil, fmt.Errorf("cannot write the chip: %s", s.Chip.ReadOnlyWhy)
	case blind:
		if err := s.Chip.CheckBlind(); err != nil {
			return nil, err
		}
	case o.NoBackup:
	case o.Backup == nil:
		return nil, errors.New("flash needs this chip's backup (--backup DIR) or --no-backup")
	default:
		if err := s.Restorable(o.Backup, true); err != nil {
			return nil, err
		}
	}
	native := s.Chip.NativeEEPROM()
	if !native {
		if _, _, err := s.parsedExtension(); err != nil {
			return nil, fmt.Errorf("%w: the EEPROM (the old network) must be erased; nothing was changed", err)
		}
	}
	if err := s.Fast(); err != nil {
		return nil, err
	}
	if o.Retry && o.Backup != nil && !o.NoBackup {
		s.logf("retry: what the flash holds")
		st, why := s.ClassifyApplication(im.Data)
		switch st {
		case AppAbsent, AppInvalid, AppPartial:
			s.logf("retry: %s", why)
		case AppIntended:
			return nil, fmt.Errorf("--retry: %s: nothing to repeat; probe the firmware; nothing was changed", why)
		default:
			return nil, fmt.Errorf("--retry: %s: not an interrupted flash of this image; nothing was changed", why)
		}
	} else if o.Backup != nil && !o.NoBackup {
		s.logf("comparing the flash with the backup")
		f, err := s.cl.Read(jnbl.SpaceFlash, 0, s.Chip.FlashBytes, nil)
		if err != nil {
			return nil, fmt.Errorf("flash: %w", err)
		}
		if !bytes.Equal(f, o.Backup.Flash) {
			if !bytes.Equal(f[:12], jnbl.BootMagic) {
				return nil, errors.New("the chip's flash is not the backup's and holds no boot header (an interrupted flash?): run the same command with --retry; nothing was changed")
			}
			return nil, errors.New("the chip's flash is not the backup's: take a new backup; nothing was changed")
		}
	}
	err = s.withEEPROM(func() error {
		e, err := s.cl.Read(jnbl.SpaceEEPROM, 0, s.Chip.EEPROMBytes, nil)
		if err == nil && o.Backup != nil && !o.NoBackup {
			r.EEPROMChanged = !bytes.Equal(e, o.Backup.EEPROM)
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("the EEPROM is not reachable (%w): nothing was changed", err)
	}
	s.logf("erasing the whole flash")
	if err := s.cl.FlashErase(); err != nil {
		return nil, fmt.Errorf("flash erase: %w (run flash again)", err)
	}
	if !blind {
		b, err := s.cl.Read(jnbl.SpaceFlash, 0, 64, nil)
		if err != nil {
			return nil, fmt.Errorf("blank check after the erase: %w: run flash again", err)
		}
		if !jnbl.Blank(b) {
			return nil, errors.New("the flash is not blank after the erase: run flash again")
		}
	}
	s.logf("erasing the EEPROM (the old network)")
	err = s.withEEPROM(func() error {
		if err := s.cl.EEPROMErase(true); err != nil {
			return err
		}
		e, err := s.cl.Read(jnbl.SpaceEEPROM, 0, s.Chip.EEPROMBytes, nil)
		if err != nil {
			return fmt.Errorf("read-back: %w", err)
		}
		if bytes.Count(e, e[:1]) != len(e) {
			return errors.New("it is not blank after the erase")
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("EEPROM: %w (the flash is erased, the chip starts only its bootloader: run flash again)", err)
	}
	r.EEPROMErased = true
	s.logf("writing the image (%d bytes), the boot header last", len(im.Data))
	if err := s.cl.Write(jnbl.SpaceFlash, 0, im.Data, true); err != nil {
		return nil, fmt.Errorf("%w (the image is partly written without its boot header: run flash again)", err)
	}
	if blind {
		return r, nil
	}
	got, err := s.cl.Read(jnbl.SpaceFlash, 0, len(im.Data), nil)
	if err != nil {
		return nil, fmt.Errorf("read-back: %w (run flash again)", err)
	}
	if !bytes.Equal(got, im.Data) {
		return nil, errors.New("the flash reads back different bytes after writing: run flash again")
	}
	r.Verified = true
	return r, nil
}

// AppState is what the flash holds as an application.
type AppState int

// The states of [Session.ClassifyApplication].
const (
	AppUnknown  AppState = iota
	AppAbsent            // no boot header
	AppInvalid           // a boot header, but not a complete application by its own structure
	AppPresent           // a structurally complete application, not compared with an image
	AppIntended          // the intended image, verified
	AppPartial           // the intended image's header, other bytes still erased (an interrupted write)
	AppCorrupt           // the intended image's header, other bytes different (a failed write)
	AppOther             // another structurally complete application
)

// ClassifyApplication reads the flash and says what it holds (image: the
// intended flash image without its .bin prefix; nil: none).
func (s *Session) ClassifyApplication(image []byte) (AppState, string) {
	if !s.Chip.Writable {
		return AppUnknown, "the flash cannot be read"
	}
	h, err := s.cl.Read(jnbl.SpaceFlash, 0, 0x40, nil)
	if err != nil {
		return AppUnknown, err.Error()
	}
	// The image is written highest block first, its first block (the boot
	// header's) last: a write torn in that block leaves its first bytes
	// programmed, the rest of it erased, every higher block the image's.
	if image != nil && len(image) > jnbl.MaxChunk && bytes.Equal(h[:12], jnbl.BootMagic) {
		if j, torn, err := s.tornFirstBlock(image); err != nil {
			return AppUnknown, err.Error()
		} else if torn {
			return AppPartial, fmt.Sprintf("the intended image with its first block torn after %d of %d bytes: an interrupted write", j, jnbl.MaxChunk)
		}
	}
	if !bytes.Equal(h[:12], jnbl.BootMagic) {
		if jnbl.Blank(h) {
			return AppAbsent, "the flash starts blank (erased, or a flash or restore interrupted)"
		}
		return AppAbsent, "no boot header (a flash or restore interrupted)"
	}
	n := int(binary.BigEndian.Uint32(h[0x20:]))
	if n < 0x40 || n > s.Chip.FlashBytes {
		return AppInvalid, fmt.Sprintf("a boot header, but its image length %d is not a complete application (a write interrupted in the header's block?)", n)
	}
	f, err := s.cl.Read(jnbl.SpaceFlash, 0, n, nil)
	if err != nil {
		return AppUnknown, err.Error()
	}
	if err := jnbl.CheckApplication(f); err != nil {
		return AppInvalid, err.Error()
	}
	if image == nil {
		return AppPresent, fmt.Sprintf("%d bytes, complete by its header, not compared with an image (sha256 %s)", n, shaHex(f))
	}
	switch {
	case n == len(image) && bytes.Equal(f, image):
		return AppIntended, "the intended image, verified"
	case n != len(image) || !bytes.Equal(f[:0x38], image[:0x38]):
		return AppOther, fmt.Sprintf("another application (%d bytes, sha256 %s), not the intended image", n, shaHex(f))
	}
	for i := range f {
		if f[i] != image[i] && f[i] != 0xFF {
			// Programmed bytes that are not the image's: a failed write,
			// or another application with the same header and length.
			// Nothing here tells which: not overwritten (restore the
			// verified backup first).
			return AppCorrupt, fmt.Sprintf("the intended image's header over different programmed contents (first at 0x%X): a failed write or another application; restore the verified backup first", i)
		}
	}
	return AppPartial, "the intended image's header, other bytes still erased: an interrupted write"
}

// tornFirstBlock reports whether the flash holds image with its first
// block torn: every higher block equal to the image's, the first block the
// image's first j bytes (j < the block) and erased after them.
func (s *Session) tornFirstBlock(image []byte) (int, bool, error) {
	if len(image) > s.Chip.FlashBytes {
		return 0, false, nil
	}
	f, err := s.cl.Read(jnbl.SpaceFlash, 0, len(image), nil)
	if err != nil {
		return 0, false, err
	}
	b := jnbl.MaxChunk
	if !bytes.Equal(f[b:], image[b:]) {
		return 0, false, nil
	}
	j := 0
	for j < b && f[j] == image[j] {
		j++
	}
	if j == b || !jnbl.Blank(f[j:b]) {
		return j, false, nil
	}
	return j, true, nil
}
