package jnbl

import (
	"bytes"
	"encoding/binary"
	"sync"
	"time"
)

type simMode int

const (
	simApp simMode = iota
	simReset
	simBootloader
	simExtension
)

// Sim is an in-process SYNTHETIC JN5169 serial bootloader: 512 KiB flash in
// 32 KiB sectors with NOR semantics (programming only clears bits), 32 KiB
// RAM, the index sector with a factory MAC, a 16 KiB EEPROM reachable only
// through the simulated flash programmer extension, the 38400 Bd start and
// SET_BAUD. With a wired Wiring, DTR/RTS drive RESET_N and SPI MISO like the
// real board; host bytes sent at another speed than the chip's are lost.
type Sim struct {
	mu sync.Mutex

	Wiring    Wiring
	ChipIDVal uint32
	// BLVersion is reported in the chip id answer when ReportBL is set,
	// else readable at 0x62.
	BLVersion uint32
	ReportBL  bool
	Flash     []byte
	RAM       []byte
	Index     []byte
	EEPROM    []byte
	// SectorEraseUnsupported answers SECTOR_ERASE with "not supported".
	SectorEraseUnsupported bool
	// SectorEraseSilent ignores SECTOR_ERASE (no answer, nothing erased).
	SectorEraseSilent bool
	// IndexProtected refuses index-sector and flash reads (code read
	// protection level 1); erase and program still work.
	IndexProtected bool
	// IndexSilent leaves index-sector reads unanswered (a link failure).
	IndexSilent bool
	// IndexStatus, when not OK, answers index-sector reads with this status.
	IndexStatus byte
	// OnCommand, when set, sees every request type before it is handled
	// (called with the simulator locked: it must not call it).
	OnCommand func(typ byte)
	// Ext is the extension the simulated chip accepts when RAM holds its text.
	Ext *Extension

	// Counters for tests.
	Commands     map[byte]int
	SectorErases []int
	ChipErases   int
	Boots        []string
	// EEPROMWriteFails refuses every EEPROM write.
	EEPROMWriteFails bool
	// FlashWriteFails refuses every flash write.
	FlashWriteFails bool
	// OnErase, when set, is called after a sector erase.
	OnErase func()
	// FlipReadAt flips a bit in the data of the n-th flash read (1-based; 0 off).
	FlipReadAt int

	mode     simMode
	selected bool
	chipBaud int
	hostBaud int
	dtr, rts bool
	in, out  []byte
	reads    int
}

// SimFactoryMAC is the factory MAC of the simulated chip.
var SimFactoryMAC = [8]byte{0x00, 0x15, 0x8D, 0x00, 0x01, 0x02, 0x03, 0x04}

// NewSim returns a simulated JN5169 (chip id 0x0100B686, bootloader
// 0x000B0002) whose flash holds a small image and a data sector at 0x48000,
// sitting in its bootloader at 38400 Bd.
func NewSim() *Sim {
	s := &Sim{ChipIDVal: 0x0100B686, BLVersion: 0x000B0002, ReportBL: true, Wiring: Wiring{Entry: EntryManual},
		Flash: fill(512<<10, 0xFF), RAM: make([]byte, 32<<10), Index: fill(0x800, 0xFF), EEPROM: make([]byte, 16<<10-64),
		Commands: map[byte]int{}, mode: simBootloader, chipBaud: 38400, hostBaud: 38400}
	img := SimImage(0x9000)
	copy(s.Flash, img[4:])
	for i := 0; i < 0x200; i++ {
		s.Flash[0x48000+i] = byte(0xA0 ^ i)
	}
	copy(s.Index[AddrFactoryMAC-IndexSectorBase:], SimFactoryMAC[:])
	for i := range s.EEPROM {
		s.EEPROM[i] = byte(i*5 + i>>6)
	}
	s.Ext, _ = ParseExtension(SimExtension(), len(s.RAM))
	return s
}

func fill(n int, v byte) []byte { return bytes.Repeat([]byte{v}, n) }

// SimImage returns an NXP .bin for a JN5169 (firmware id 0x0F03000B) of n
// bytes after the prefix.
func SimImage(n int) []byte {
	b := make([]byte, 4+n)
	binary.BigEndian.PutUint32(b, 0x0F03000B)
	copy(b[4:], BootMagic)
	for i := 16 + 4; i < len(b); i++ {
		b[i] = byte(i*13 + i>>9)
	}
	if n >= 0x40 {
		// A complete application by its header (CheckApplication): the
		// length, 8 bytes of data at the end, both entries after the header.
		d := b[4:]
		binary.BigEndian.PutUint32(d[0x20:], uint32(n))
		binary.BigEndian.PutUint32(d[0x24:], FlashBase+uint32(n)-8)
		binary.BigEndian.PutUint32(d[0x28:], 0x0200<<16|2)
		binary.BigEndian.PutUint32(d[0x30:], FlashBase+0x38)
		binary.BigEndian.PutUint32(d[0x34:], FlashBase+0x3C)
	}
	return b
}

// SimExtension returns a synthetic flash programmer extension: 0x200 bytes
// of text at 0x04000400, entry 0x04000401, 0x40 bytes of BSS.
func SimExtension() []byte {
	text := 0x200
	b := make([]byte, 4+0x38+text)
	binary.BigEndian.PutUint32(b, 0x0F03000B)
	copy(b[4:], BootMagic)
	d := b[4:]
	binary.BigEndian.PutUint32(d[0x28:], (0x400/4)<<16|uint32(text/4))
	binary.BigEndian.PutUint32(d[0x2C:], (0x800/4)<<16|0x40/4)
	binary.BigEndian.PutUint32(d[0x34:], 0x04000401)
	for i := 0; i < text; i++ {
		d[0x38+i] = byte(0x5A ^ i)
	}
	return b
}

// SetBaud models the host port's speed.
func (s *Sim) SetBaud(b int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hostBaud = b
	return nil
}

// ChipBaud is the speed the simulated bootloader listens at.
func (s *Sim) ChipBaud() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chipBaud
}

func (s *Sim) pins() (progLow, resetLow bool) {
	prog, reset := s.dtr, s.rts
	if s.Wiring.Entry == EntryRTSDTR {
		prog, reset = s.rts, s.dtr
	}
	switch s.Wiring.Circuit {
	case CircuitCrossed:
		return prog && !reset, reset && !prog
	case CircuitInverted:
		return !prog, !reset
	}
	return prog, reset
}

// SetLines implements the modem lines of the simulated board.
func (s *Sim) SetLines(dtr, rts bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dtr, s.rts = dtr, rts
	if !s.Wiring.Entry.Wired() {
		return nil
	}
	prog, reset := s.pins()
	if reset {
		s.mode = simReset
		return nil
	}
	if s.mode == simReset {
		s.boot(prog)
	}
	return nil
}

// ManualReset models the user resetting the board with the program pin
// held low (bootloader) or released.
func (s *Sim) ManualReset(progLow bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.boot(progLow)
}

func (s *Sim) boot(progLow bool) {
	s.in, s.out, s.selected, s.chipBaud = nil, nil, false, 38400
	if progLow || !bytes.Equal(s.Flash[:12], BootMagic) {
		s.mode = simBootloader
		s.Boots = append(s.Boots, "bootloader")
		return
	}
	s.mode = simApp
	s.Boots = append(s.Boots, "app")
}

// InBootloader reports whether the simulated chip runs its bootloader.
func (s *Sim) InBootloader() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode == simBootloader || s.mode == simExtension
}

// LastBoot is the last boot decision ("app" or "bootloader").
func (s *Sim) LastBoot() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.Boots) == 0 {
		return ""
	}
	return s.Boots[len(s.Boots)-1]
}

// Reopen models a new port session: the host port starts at 38400 Bd.
func (s *Sim) Reopen() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.out, s.in, s.hostBaud = nil, nil, 38400
}

// SetReadTimeout implements Link.
func (s *Sim) SetReadTimeout(time.Duration) error { return nil }

// ResetInput implements Link.
func (s *Sim) ResetInput() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.out = nil
	return nil
}

// Read implements Link; it returns at once when nothing is pending.
func (s *Sim) Read(p []byte) (int, error) {
	s.mu.Lock()
	n := copy(p, s.out)
	s.out = s.out[n:]
	s.mu.Unlock()
	if n == 0 {
		time.Sleep(time.Millisecond)
	}
	return n, nil
}

// Write implements Link.
func (s *Sim) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mode != simBootloader && s.mode != simExtension || s.hostBaud != s.chipBaud {
		s.in = nil
		return len(p), nil
	}
	for _, b := range p {
		s.in = append(s.in, b)
		if len(s.in) == int(s.in[0])+1 {
			msg := s.in
			s.in = nil
			s.handle(msg)
		}
	}
	return len(p), nil
}

func (s *Sim) reply(typ, status byte, data []byte) {
	s.out = append(s.out, frameResp(typ+1, status, data)...)
}

func frameResp(typ, status byte, data []byte) []byte {
	return Frame(typ, append([]byte{status}, data...))
}

var divBaud = map[byte]int{26: 38400, 9: 115200, 4: 250000, 2: 500000, 1: 1000000}

func (s *Sim) mem(addr uint32, n int) ([]byte, bool) {
	end := uint64(addr) + uint64(n)
	switch {
	case addr >= RAMBase && end <= RAMBase+uint64(len(s.RAM)):
		return s.RAM[addr-RAMBase : uint32(end)-RAMBase], true
	case addr >= IndexSectorBase && end <= IndexSectorBase+uint64(len(s.Index)):
		return s.Index[addr-IndexSectorBase : uint32(end)-IndexSectorBase], true
	case addr >= 0x60 && end <= 0x68:
		w := append(binary.BigEndian.AppendUint32([]byte{0, 0}, s.BLVersion), 0, 0)
		return w[addr-0x60 : end-0x60], true
	}
	return nil, false
}

func (s *Sim) handle(msg []byte) {
	var x byte
	for _, b := range msg {
		x ^= b
	}
	if x != 0 || len(msg) < 3 {
		return
	}
	typ, p := msg[1], msg[2:len(msg)-1]
	s.Commands[typ]++
	if s.OnCommand != nil {
		s.OnCommand(typ)
	}
	addr := func() uint32 { return binary.LittleEndian.Uint32(p) }
	ext := s.mode == simExtension
	switch typ {
	case MsgChipID:
		d := binary.BigEndian.AppendUint32(nil, s.ChipIDVal)
		if s.ReportBL {
			d = binary.BigEndian.AppendUint32(d, s.BLVersion)
		}
		s.reply(typ, StatusOK, d)
	case MsgSetBaud:
		b, ok := divBaud[p[0]]
		if !ok {
			s.reply(typ, StatusInvalid, nil)
			return
		}
		s.reply(typ, StatusOK, nil)
		s.chipBaud = b
	case MsgFlashReadID:
		s.reply(typ, StatusOK, []byte{0xCC, 0xEE})
	case MsgSelectFlash:
		if p[0] != FlashInternal {
			s.reply(typ, StatusNotSupported, nil)
			return
		}
		s.selected = true
		s.reply(typ, StatusOK, nil)
	case MsgFlashRead, MsgFlashProgram, MsgFlashErase, MsgSectorErase:
		s.flash(typ, p)
	case MsgRAMRead:
		a, n := addr(), int(p[4])
		if s.IndexSilent && a >= IndexSectorBase && a < IndexSectorBase+0x800 {
			return
		}
		if s.IndexStatus != StatusOK && a >= IndexSectorBase && a < IndexSectorBase+0x800 {
			s.reply(typ, s.IndexStatus, nil)
			return
		}
		if s.IndexProtected && a >= IndexSectorBase && a < IndexSectorBase+0x800 {
			s.reply(typ, StatusAuthError, nil)
			return
		}
		m, ok := s.mem(a, n)
		if !ok {
			s.reply(typ, StatusInvalid, nil)
			return
		}
		s.reply(typ, StatusOK, m)
	case MsgRAMWrite:
		a := addr()
		if a < RAMBase || uint64(a)+uint64(len(p)-4) > RAMBase+uint64(len(s.RAM)) {
			s.reply(typ, StatusInvalid, nil)
			return
		}
		copy(s.RAM[a-RAMBase:], p[4:])
		s.reply(typ, StatusOK, nil)
	case MsgRun:
		a := addr()
		s.reply(typ, StatusOK, nil)
		switch {
		case a == BootloaderEntry:
			s.mode, s.chipBaud, s.selected = simBootloader, 38400, false
		case s.Ext != nil && a == s.Ext.Reset && bytes.Equal(s.RAM[s.Ext.TextStart-RAMBase:][:len(s.Ext.Text)], s.Ext.Text):
			s.mode = simExtension
		default:
			s.mode = simApp
			s.Boots = append(s.Boots, "ram-crash")
		}
	case MsgReset:
		if s.IndexProtected {
			s.out = append(s.out, 0x02, 0x7F, 0x7D)
			return
		}
		prog, _ := s.pins()
		s.boot(s.Wiring.Entry.Wired() && prog)
		// The answer leaves the UART before the reset takes effect.
		s.out = frameResp(typ+1, StatusOK, nil)
	case MsgEEPROMRead, MsgEEPROMWrite, MsgEEPROMErase:
		if !ext && s.BLVersion&CapEEPROM == 0 {
			s.reply(typ, StatusNotSupported, nil)
			return
		}
		s.eeprom(typ, p)
	case MsgIndexSectorWrite:
		if !ext && s.BLVersion&CapIndexSector == 0 {
			s.reply(typ, StatusNotSupported, nil)
			return
		}
		off := int(p[0])<<8 | int(p[1])<<4
		for i, b := range p[2:18] {
			s.Index[off+i] &= b
		}
		s.reply(typ, StatusOK, nil)
	default:
		s.reply(typ, StatusNotSupported, nil)
	}
}

func (s *Sim) flash(typ byte, p []byte) {
	if !s.selected {
		s.reply(typ, StatusFailed, nil)
		return
	}
	switch typ {
	case MsgFlashErase:
		s.ChipErases++
		copy(s.Flash, fill(len(s.Flash), 0xFF))
		s.reply(typ, StatusOK, nil)
	case MsgSectorErase:
		if s.SectorEraseSilent {
			return
		}
		if s.SectorEraseUnsupported {
			s.reply(typ, StatusNotSupported, nil)
			return
		}
		n := int(p[0])
		if n >= len(s.Flash)/SectorBytes {
			s.reply(typ, StatusInvalid, nil)
			return
		}
		s.SectorErases = append(s.SectorErases, n)
		copy(s.Flash[n*SectorBytes:], fill(SectorBytes, 0xFF))
		if s.OnErase != nil {
			s.OnErase()
		}
		s.reply(typ, StatusOK, nil)
	case MsgFlashRead:
		a, n := int(binary.LittleEndian.Uint32(p)), int(p[4])
		if s.IndexProtected {
			s.reply(typ, StatusFailed, nil)
			return
		}
		if a+n > len(s.Flash) {
			s.reply(typ, StatusInvalid, nil)
			return
		}
		s.reads++
		d := append([]byte(nil), s.Flash[a:a+n]...)
		if s.reads == s.FlipReadAt {
			d[0] ^= 1
		}
		s.reply(typ, StatusOK, d)
	case MsgFlashProgram:
		if s.FlashWriteFails {
			s.reply(typ, StatusFailed, nil)
			return
		}
		a, d := int(binary.LittleEndian.Uint32(p)), p[4:]
		if a+len(d) > len(s.Flash) {
			s.reply(typ, StatusInvalid, nil)
			return
		}
		for i, b := range d {
			s.Flash[a+i] &= b
		}
		s.reply(typ, StatusOK, nil)
	}
}

func (s *Sim) eeprom(typ byte, p []byte) {
	switch typ {
	case MsgEEPROMErase:
		copy(s.EEPROM, fill(len(s.EEPROM), 0xFF))
		s.reply(typ, StatusOK, nil)
	case MsgEEPROMRead:
		a, n := int(binary.LittleEndian.Uint32(p)), int(p[4])
		if a+n > len(s.EEPROM) {
			s.reply(typ, StatusInvalid, nil)
			return
		}
		s.reply(typ, StatusOK, append([]byte(nil), s.EEPROM[a:a+n]...))
	case MsgEEPROMWrite:
		if s.EEPROMWriteFails {
			s.reply(typ, StatusFailed, nil)
			return
		}
		a, d := int(binary.LittleEndian.Uint32(p)), p[4:]
		if a+len(d) > len(s.EEPROM) {
			s.reply(typ, StatusInvalid, nil)
			return
		}
		copy(s.EEPROM[a:], d)
		s.reply(typ, StatusOK, nil)
	}
}
