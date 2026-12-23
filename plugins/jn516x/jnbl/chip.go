package jnbl

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

// Chip id fields (NXP chip id word).
const (
	ManufacturerMask = 0x00000FFF
	PartMask         = 0x003FF000
	ManufacturerNXP  = 0x686

	// PartJN5168 is the COG05 die of the JN5161, JN5164 and JN5168; the
	// flash size in the index sector tells them apart.
	PartJN5168 = 0x00008000
	// PartJN5169 is the JN5169.
	PartJN5169 = 0x0000B000
	// PartJN517x is the JN5172/JN5179 (little-endian, not supported).
	PartJN517x = 0x0000A000
)

// Memory map of the JN516x (index sector words are 16 bytes, read through
// RAM_READ at 0x01001000 + page<<8 + word<<4).
const (
	RAMBase              = 0x04000000
	FlashBase            = 0x00080000 // where the application is linked
	IndexSectorBase      = 0x01001000
	AddrIP2111Config     = 0x01001400 // page 4 word 0
	AddrATESettings      = 0x01001500 // page 5 word 0: flash/RAM size
	AddrCustomerSettings = 0x01001510 // page 5 word 1: CRP, JTAG, VBO
	AddrCustomerMAC      = 0x01001570 // page 5 word 7 (one-time programmable)
	AddrFactoryMAC       = 0x01001580 // page 5 word 8
	AddrBootloaderVer    = 0x00000062
	// BootloaderEntry is where a RAM program returns to the bootloader.
	BootloaderEntry = 0x00000066

	CustomerMACPage = 5
	CustomerMACWord = 7

	// SectorBytes is the erase unit of the internal flash.
	SectorBytes = 32 << 10

	// Bootloader version bits: the bootloader itself handles EEPROM or
	// index-sector requests (no extension needed).
	CapIndexSector = 1 << 24
	CapEEPROM      = 1 << 25
)

// CRP is the code read protection level of the customer settings.
type CRP int

const (
	// CRPNone: no protection (level 0).
	CRPNone CRP = iota
	// CRPReadProtected: flash cannot be read over the UART (level 1).
	CRPReadProtected
	// CRPNoUART: no programming over the UART (level 2).
	CRPNoUART
)

func (c CRP) String() string {
	return [...]string{"level 0 (no protection)", "level 1 (flash read protection)", "level 2 (no UART programming)"}[c]
}

// Settings are the decoded customer settings word (index sector page 5 word 1).
type Settings struct {
	Raw         uint32
	CRP         CRP
	CPUJTAG     bool
	VBOmV       int
	ExtFlashEnc bool
	ExtFlashLd  bool
}

var vboTable = [8]int{1950, 2000, 2100, 2200, 2300, 2400, 2700, 3000}

// DecodeSettings decodes the customer settings word.
func DecodeSettings(v uint32) Settings {
	s := Settings{Raw: v, CPUJTAG: v&1 != 0, ExtFlashEnc: v&(1<<6) == 0, ExtFlashLd: v&(1<<7) != 0}
	s.VBOmV = vboTable[((v>>1)&7)^6]
	switch (v >> 4) & 3 {
	case 1:
		s.CRP = CRPReadProtected
	case 3:
		s.CRP = CRPNone
	default:
		s.CRP = CRPNoUART
	}
	return s
}

// vote returns the bitwise majority of the first three words of a
// big-endian index-sector word (the chip stores settings three times).
func vote(b []byte) uint32 {
	a, c, d := binary.BigEndian.Uint32(b), binary.BigEndian.Uint32(b[4:]), binary.BigEndian.Uint32(b[8:])
	return a&c | a&d | c&d
}

// Chip is what the bootloader tells about the connected part.
type Chip struct {
	ChipID     uint32
	Bootloader uint32
	Name       string
	Part       uint32
	FlashBytes int
	RAMBytes   int
	// EEPROMBytes is the EEPROM the NXP programmer reads and writes (the
	// final 64-byte segment is not usable).
	EEPROMBytes int
	// FirmwareID is the 4-byte prefix of NXP .bin images built for this
	// part: flash code << 24 | RAM code << 16 | part >> 12.
	FirmwareID uint32
	ATE        uint32
	// ATEReadable is false when the index sector could not be read (code
	// read protection); sizes are then the part's defaults.
	ATEReadable bool
	Settings    Settings
	FlashMfr    byte
	FlashDev    byte
	FactoryMAC  [8]byte
	CustomerMAC [8]byte
	// MACReadable is false when code read protection hides the index sector.
	MACReadable bool
	Writable    bool
	// WriteOnly: read protected (level 1), but can be erased and programmed blind.
	WriteOnly   bool
	ReadOnlyWhy string
}

// MAC is the address the stack uses: the customer MAC when programmed,
// else the factory one.
func (c *Chip) MAC() [8]byte {
	if c.CustomerMACSet() {
		return c.CustomerMAC
	}
	return c.FactoryMAC
}

// Identities returns the MACs the chip answers to, the one in use first. It
// is empty when read protection hides them.
func (c *Chip) Identities() []string {
	switch {
	case !c.MACReadable:
		return nil
	case c.CustomerMACSet():
		return []string{MACString(c.CustomerMAC), MACString(c.FactoryMAC)}
	}
	return []string{MACString(c.FactoryMAC)}
}

// CustomerMACSet reports a programmed customer MAC.
func (c *Chip) CustomerMACSet() bool { return !Blank(c.CustomerMAC[:]) }

// MACString formats a MAC as 00:15:8D:...
func MACString(m [8]byte) string {
	return fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X:%02X:%02X", m[0], m[1], m[2], m[3], m[4], m[5], m[6], m[7])
}

// Sectors is the number of 32 KiB flash sectors.
func (c *Chip) Sectors() int { return c.FlashBytes / SectorBytes }

// CheckBlind refuses writing a part that cannot be read back unless it is a
// JN5169, the only one its part id identifies: the JN5161 (64 KiB), JN5164
// (160 KiB) and JN5168 (256 KiB) share one id and differ in settings that
// read protection hides.
func (c *Chip) CheckBlind() error {
	if c.Part == PartJN5169 {
		return nil
	}
	return fmt.Errorf("a read-protected %s is not written: the JN5161, JN5164 and JN5168 share one part id, so neither the flash size nor the firmware id of an image can be checked, and what is erased cannot be restored", c.Name)
}

// NativeEEPROM reports a bootloader that handles EEPROM requests itself.
func (c *Chip) NativeEEPROM() bool { return c.Bootloader&CapEEPROM != 0 }

// NativeIndexSector reports a bootloader that programs the index sector itself.
func (c *Chip) NativeIndexSector() bool { return c.Bootloader&CapIndexSector != 0 }

// ExtensionName is the file name of NXP's flash programmer extension for
// this part.
func (c *Chip) ExtensionName() string {
	if c.Part == PartJN5169 {
		return "FlashProgrammerExtension_JN5169.bin"
	}
	return "FlashProgrammerExtension_JN5168.bin"
}

// Identify asks for the chip id and reads the index sector: sizes, customer
// settings and MAC addresses, then the flash id. Only reads are sent (and
// SELECT_FLASH of the internal flash).
func Identify(c *Client, timeout time.Duration) (*Chip, error) {
	id, bl, err := c.ChipID(timeout)
	if err != nil {
		return nil, err
	}
	ch := &Chip{ChipID: id, Bootloader: bl, Part: id & PartMask}
	if id&ManufacturerMask != ManufacturerNXP {
		ch.Name, ch.ReadOnlyWhy = fmt.Sprintf("unknown (chip id 0x%08X)", id), "not an NXP chip id"
		return ch, nil
	}
	switch ch.Part {
	case PartJN5168, PartJN5169:
	case PartJN517x:
		ch.Name, ch.ReadOnlyWhy = "JN517x", "JN5172/JN5179 are little-endian parts with another memory map: not supported"
		return ch, nil
	default:
		ch.Name, ch.ReadOnlyWhy = fmt.Sprintf("JN51xx part 0x%X", ch.Part>>12), "only the JN5161/JN5164/JN5168/JN5169 are supported"
		return ch, nil
	}
	if ch.Bootloader == 0 {
		if b, err := c.ReadChunk(SpaceRAM, AddrBootloaderVer, 4); err == nil {
			ch.Bootloader = binary.BigEndian.Uint32(b)
		}
	}
	flashCode, ramCode := uint32(0x0F), uint32(3)
	if ch.Part == PartJN5168 {
		flashCode = 7
	}
	// A bootloader that refuses an index-sector read (a status answer) is
	// protecting it; a read that got no valid answer is a link failure and
	// ends the identification: it must never pass for read protection.
	b, err := c.ReadChunk(SpaceRAM, AddrATESettings, 16)
	if err != nil && !refused(err) {
		return nil, fmt.Errorf("read the ATE settings: %w", err)
	}
	if err == nil {
		ch.ATE, ch.ATEReadable = vote(b), true
		if ch.Part == PartJN5168 {
			flashCode = ch.ATE & 0x07
		} else {
			flashCode = ch.ATE & 0x0F
		}
		ramCode = (ch.ATE >> 4) & 3
	}
	ch.FlashBytes = int(flashCode+1) * 32 << 10
	ch.RAMBytes = int(ramCode+1) * 8 << 10
	ch.FirmwareID = flashCode<<24 | ramCode<<16 | ch.Part>>12
	ch.EEPROMBytes = 4<<10 - 64
	if ch.Part == PartJN5169 {
		ch.Name, ch.EEPROMBytes = "JN5169", 16<<10-64
	} else {
		ch.Name = map[int]string{64 << 10: "JN5161", 160 << 10: "JN5164", 256 << 10: "JN5168"}[ch.FlashBytes]
		if ch.Name == "" {
			ch.Name = "JN516x"
		}
	}
	ch.Settings = DecodeSettings(0xFFFFFFFF)
	if b, err := c.ReadChunk(SpaceRAM, AddrCustomerSettings, 16); err == nil {
		ch.Settings = DecodeSettings(vote(b))
	} else if !refused(err) {
		return nil, fmt.Errorf("read the customer settings: %w", err)
	} else if !ch.ATEReadable {
		ch.Settings.CRP = CRPReadProtected
	}
	if !ch.ATEReadable {
		ch.Settings.CRP = max(ch.Settings.CRP, CRPReadProtected)
	}
	ch.MACReadable = true
	for _, m := range []struct {
		addr uint32
		dst  *[8]byte
	}{{AddrCustomerMAC, &ch.CustomerMAC}, {AddrFactoryMAC, &ch.FactoryMAC}} {
		b, err := c.ReadChunk(SpaceRAM, m.addr, 8)
		if err != nil {
			if !ch.ATEReadable && refused(err) {
				ch.MACReadable = false
				continue
			}
			return nil, fmt.Errorf("read MAC: %w", err)
		}
		copy(m.dst[:], b)
	}
	if ch.FlashMfr, ch.FlashDev, err = c.FlashID(); err != nil {
		return nil, fmt.Errorf("flash id: %w", err)
	}
	switch {
	case ch.FlashMfr != 0xCC || ch.FlashDev != 0xEE:
		ch.ReadOnlyWhy = fmt.Sprintf("flash id %02X %02X is not the JN516x internal flash (CC EE)", ch.FlashMfr, ch.FlashDev)
	case ch.Settings.CRP != CRPNone:
		ch.ReadOnlyWhy = "code read protection " + ch.Settings.CRP.String() + ": flash cannot be read back, so no backup or verify is possible"
		// Level 1 only blocks reads; the bootloader still erases and programs.
		ch.WriteOnly = ch.Settings.CRP == CRPReadProtected && c.SelectFlash(FlashInternal) == nil
	default:
		if err := c.SelectFlash(FlashInternal); err != nil {
			return nil, fmt.Errorf("select internal flash: %w", err)
		}
		ch.Writable = true
	}
	return ch, nil
}

// refused reports a request the bootloader refused with the status of
// code read protection (authentication error). Any other failure, no or a
// corrupt answer, or another status, is not taken for protection.
func refused(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == StatusAuthError
}

// BootMagic is the boot image record at the start of a JN516x flash image.
var BootMagic = []byte{0x12, 0x34, 0x56, 0x78, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88}

// Image is a flash image ready to be written at offset 0.
type Image struct {
	Data []byte
	// FirmwareID is the .bin prefix (0 for a raw flash image).
	FirmwareID uint32
	Prefixed   bool
	Raw        bool
	// Boot: raw bytes that start with the boot image record.
	Boot bool
}

// Header fields of a flash image (offsets in the image without the prefix).
type Header struct {
	TextStart, TextLen uint32
	BSSStart, BSSLen   uint32
	Wake, Reset        uint32
}

// ParseHeader decodes the section words of an image (BA2 build, offsets as in
// JN-AN-1003: data section info at 0x28, BSS at 0x2C, entries at 0x30/0x34).
func ParseHeader(d []byte) (Header, error) {
	if len(d) < 0x38 || !bytes.Equal(d[:12], BootMagic) {
		return Header{}, errors.New("no JN516x boot image header")
	}
	be := func(o int) uint32 { return binary.BigEndian.Uint32(d[o:]) }
	ds, bs := be(0x28), be(0x2C)
	return Header{TextStart: RAMBase + (ds>>16)*4, TextLen: (ds & 0xFFFF) * 4, BSSStart: RAMBase + (bs>>16)*4, BSSLen: (bs & 0xFFFF) * 4,
		Wake: be(0x30), Reset: be(0x34)}, nil
}

// CheckApplication checks a flash image (without the .bin prefix) against
// its own header (JN5169 AppBuildStart.ld): the flash image length at 0x20
// must be the image's length, the data section's initial values (flash
// address at 0x24, length in words at 0x2A) must lie inside it, and so must
// both entry points (0x30, 0x34). A truncated or padded image fails.
func CheckApplication(d []byte) error {
	if len(d) < 0x38 || !bytes.Equal(d[:12], BootMagic) {
		return errors.New("no JN516x boot image header")
	}
	be := func(o int) uint32 { return binary.BigEndian.Uint32(d[o:]) }
	n := uint32(len(d))
	if l := be(0x20); l != n {
		return fmt.Errorf("the image is incomplete or padded: %d bytes, its header says %d", n, l)
	}
	ds, dl := be(0x24), (be(0x28)&0xFFFF)*4
	if ds < FlashBase+0x38 || ds-FlashBase > n || dl > n-(ds-FlashBase) {
		return fmt.Errorf("the image's data section (0x%08X, %d bytes) is not inside its %d bytes", ds, dl, n)
	}
	for _, e := range []uint32{be(0x30), be(0x34)} {
		if e < FlashBase+0x38 || e-FlashBase >= n {
			return fmt.Errorf("the image's entry point 0x%08X is not inside its %d bytes", e, n)
		}
	}
	return nil
}

// CheckImage checks an image that starts with the boot image record before
// anything is erased for it: an NXP .bin must be exactly the application its
// header describes, a flash dump must at least contain all of it.
func (im *Image) CheckImage() error {
	d := im.Data
	if im.Prefixed || len(d) < 0x38 {
		return CheckApplication(d)
	}
	if l := binary.BigEndian.Uint32(d[0x20:]); uint64(l) <= uint64(len(d)) {
		d = d[:l]
	}
	return CheckApplication(d)
}

// ParseImage recognises an NXP .bin (4-byte firmware id, then the boot image
// record) or a raw flash image starting with the boot image record. raw=true
// accepts any bytes as a raw flash image.
func ParseImage(b []byte, raw bool) (*Image, error) {
	switch {
	case len(b) >= 16 && bytes.Equal(b[4:16], BootMagic):
		return &Image{Data: b[4:], FirmwareID: binary.BigEndian.Uint32(b), Prefixed: true}, nil
	case len(b) >= 12 && bytes.Equal(b[:12], BootMagic):
		return &Image{Data: b, Raw: true, Boot: !raw}, nil
	case raw && len(b) > 0:
		return &Image{Data: b, Raw: true}, nil
	}
	return nil, errors.New("not a JN516x image: neither an NXP .bin (4-byte firmware id + 12 34 56 78 11 22 33 44 55 66 77 88) nor a flash dump starting with that boot record; pass format=raw to write arbitrary bytes")
}

// Extension is a RAM program to load before EEPROM or index-sector requests.
type Extension struct {
	Header
	FirmwareID uint32
	Text       []byte
	// Padded is how many bytes of the last text word the file lacks (filled
	// with zero; see ParseExtension).
	Padded int
}

// ParseExtension checks an NXP flash programmer extension (.bin with prefix)
// against the chip's RAM.
func ParseExtension(b []byte, ramBytes int) (*Extension, error) {
	im, err := ParseImage(b, false)
	if err != nil || !im.Prefixed {
		return nil, errors.New("not an NXP flash programmer extension (.bin with the 4-byte firmware id)")
	}
	h, err := ParseHeader(im.Data)
	if err != nil {
		return nil, err
	}
	end := uint32(RAMBase + ramBytes)
	// NXP's JN5169 extension as distributed (2,871 bytes) lacks the last
	// byte of its final text word. NXP's programmer checks only that the
	// text is not longer than the whole file and sends the declared length
	// (jennicCommon Firmware.c ePRG_FwGetInfo, programmer.c
	// ePRG_MemoryLoadExecute), so that byte is whatever follows the file in
	// its memory. Exactly that is accepted: a partial final word, padded
	// with zero; anything shorter is refused.
	missing := 0x38 + int(h.TextLen) - len(im.Data)
	if h.TextLen == 0 || missing > 3 {
		return nil, fmt.Errorf("extension text of %d bytes does not fit the %d-byte file", h.TextLen, len(b))
	}
	missing = max(missing, 0)
	if h.TextStart < RAMBase || h.TextStart+h.TextLen > end || h.BSSStart < RAMBase || h.BSSStart+h.BSSLen > end {
		return nil, fmt.Errorf("extension sections 0x%08X+%d / 0x%08X+%d are outside the %d KiB RAM", h.TextStart, h.TextLen, h.BSSStart, h.BSSLen, ramBytes>>10)
	}
	if h.Reset < h.TextStart || h.Reset >= h.TextStart+h.TextLen {
		return nil, fmt.Errorf("extension entry 0x%08X is outside its text 0x%08X+%d", h.Reset, h.TextStart, h.TextLen)
	}
	text := make([]byte, h.TextLen)
	copy(text, im.Data[0x38:])
	return &Extension{Header: h, FirmwareID: im.FirmwareID, Text: text, Padded: missing}, nil
}

// PartByte is the low byte of a firmware id (the chip part code).
func PartByte(id uint32) byte { return byte(id) }
