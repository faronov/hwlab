package stm32

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/faronov/hwlab/internal/cortexm"
)

// STM32F4 flash interface registers (RM0090/RM0368/RM0383 FLASH chapter).
const (
	f4Base  = 0x40023C00
	f4KeyR  = f4Base + 0x04
	f4OptKR = f4Base + 0x08 // never written: option bytes are out of scope
	f4SR    = f4Base + 0x0C
	f4CR    = f4Base + 0x10
	f4OptCR = f4Base + 0x14

	key1, key2 = 0x45670123, 0xCDEF89AB

	crPG    = 1 << 0
	crSER   = 1 << 1
	crSNB   = 3 // shift
	crPSize = 8 // shift
	crSTRT  = 1 << 16
	crLock  = 1 << 31

	srEOP  = 1 << 0
	srBSY  = 1 << 16
	srErrs = 1<<1 | 1<<4 | 1<<5 | 1<<6 | 1<<7 // OPERR WRPERR PGAERR PGPERR PGSERR
	srW1C  = srErrs | srEOP

	psizeX32 = 2
)

// Errors.
var (
	ErrLocked     = errors.New("the flash controller stayed locked after the unlock sequence")
	ErrController = errors.New("flash controller error")
	ErrProtected  = errors.New("flash is protected")
	ErrAlign      = errors.New("address or length is not word aligned")
	ErrRange      = errors.New("range is outside the flash")
	ErrVoltage    = errors.New("target supply unsuitable for flash operations")
	ErrVerify     = errors.New("read-back differs from the data written")
)

// Flash drives the F4 flash controller through the core's debug port.
type Flash struct {
	C *cortexm.Core
	P *Profile
	// VoltageMV is the target supply the probe measured (0 = unknown). F4: the
	// 32-bit operations need 2.7 V or more, so an unknown supply is refused.
	VoltageMV int
	// Timeout bounds every wait for BSY.
	Timeout time.Duration
}

// NewFlash returns a driver for a recognised, programmable profile.
func NewFlash(c *cortexm.Core, p *Profile, mv int) *Flash {
	return &Flash{C: c, P: p, VoltageMV: mv, Timeout: 15 * time.Second}
}

// Protection is the read-only protection state.
type Protection struct {
	OPTCR uint32 `json:"optcr"`
	// RDP is the readout-protection level: 0, 1 or 2.
	RDP int `json:"rdp_level"`
	// WriteProtected lists sector indexes whose nWRP bit is clear.
	WriteProtected []int `json:"write_protected_sectors"`

	// F1 only: FLASH_OBR, FLASH_WRPR and the 16 option-byte bytes at
	// 0x1FFFF800 as read (never written).
	OBR         uint32 `json:"obr,omitempty"`
	WRPR        uint32 `json:"wrpr,omitempty"`
	OptionBytes []byte `json:"option_bytes,omitempty"`

	// STM32WB only: the option and security registers as read, and whether
	// a PCROP area is configured (modification is then refused).
	WB          *WBProtection `json:"wb,omitempty"`
	PCROPActive bool          `json:"pcrop_active,omitempty"`
}

// ReadProtection reads FLASH_OPTCR. Nothing is written.
func (f *Flash) ReadProtection(ctx context.Context) (Protection, error) {
	switch f.P.Family {
	case F1:
		return f.f1Protection(ctx)
	case WB:
		return f.wbProtection(ctx)
	}
	if f.P.Family != F4 {
		return Protection{}, fmt.Errorf("protection state is only read for F4 and F1 (this is %s)", f.P.Family)
	}
	v, err := f.C.Bus.Read32(ctx, f4OptCR)
	if err != nil {
		return Protection{}, err
	}
	p := Protection{OPTCR: v}
	switch rdp := byte(v >> 8); rdp {
	case 0xAA:
		p.RDP = 0
	case 0xCC:
		p.RDP = 2
	default:
		p.RDP = 1
	}
	nwrp := v >> 16 & 0xFFF
	for i := range f.P.Sectors {
		if i < 12 && nwrp>>uint(i)&1 == 0 {
			p.WriteProtected = append(p.WriteProtected, i)
		}
	}
	return p, nil
}

// Contains reports whether [addr, addr+n) lies inside the flash this tool
// may access (on STM32WB: below the CPU2 secure area).
func (f *Flash) Contains(addr uint32, n int) bool {
	return n >= 0 && addr >= FlashBase && uint64(addr)+uint64(n) <= uint64(FlashBase)+uint64(f.P.UserSize())
}

// Read reads flash through the debug port. The flash is memory mapped on
// STM32, so this is the same path the CPU uses; readout protection makes it
// fail rather than return data.
func (f *Flash) Read(ctx context.Context, addr uint32, n int) ([]byte, error) {
	if !f.Contains(addr, n) {
		return nil, fmt.Errorf("%w: [0x%08x, +%d) vs 0x%08x..0x%08x", ErrRange, addr, n, uint32(FlashBase), FlashBase+f.P.UserSize())
	}
	return f.C.Read(ctx, addr, n)
}

func (f *Flash) wait(ctx context.Context) (uint32, error) {
	deadline := time.Now().Add(f.Timeout)
	for {
		sr, err := f.C.Bus.Read32(ctx, f4SR)
		if err != nil {
			return 0, err
		}
		if sr&srBSY == 0 {
			return sr, nil
		}
		if time.Now().After(deadline) {
			return sr, fmt.Errorf("%w: FLASH_SR.BSY still set after %s (SR 0x%08x)", ErrController, f.Timeout, sr)
		}
		select {
		case <-ctx.Done():
			return sr, ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
}

func (f *Flash) checkSR(sr uint32, what string) error {
	if sr&srErrs != 0 {
		return fmt.Errorf("%w: %s: FLASH_SR 0x%08x (OPERR=%d WRPERR=%d PGAERR=%d PGPERR=%d PGSERR=%d)", ErrController, what, sr,
			sr>>1&1, sr>>4&1, sr>>5&1, sr>>6&1, sr>>7&1)
	}
	return nil
}

func (f *Flash) clearErrors(ctx context.Context) error {
	return f.C.Bus.Write32(ctx, f4SR, srW1C)
}

// unlock runs the documented key sequence and verifies the lock bit cleared.
func (f *Flash) unlock(ctx context.Context) error {
	cr, err := f.C.Bus.Read32(ctx, f4CR)
	if err != nil {
		return err
	}
	if cr&crLock == 0 {
		return nil
	}
	if err := f.C.Bus.Write32(ctx, f4KeyR, key1); err != nil {
		return err
	}
	if err := f.C.Bus.Write32(ctx, f4KeyR, key2); err != nil {
		return err
	}
	if cr, err = f.C.Bus.Read32(ctx, f4CR); err != nil {
		return err
	}
	if cr&crLock != 0 {
		return ErrLocked
	}
	return nil
}

// Preflight checks everything that can refuse a change of secs: a halted
// core, readout and write protection, the supply. Nothing is written, so a
// plan of many sectors is refused before its first erase.
func (f *Flash) Preflight(ctx context.Context, secs []Sector) error {
	if !f.P.Programmable {
		return fmt.Errorf("%w: %s", ErrUnsupported, f.P.Note)
	}
	st, err := f.C.Status(ctx)
	if err != nil {
		return err
	}
	if !st.Halted {
		return errors.New("the core must be halted before flash is modified")
	}
	prot, err := f.ReadProtection(ctx)
	if err != nil {
		return err
	}
	var regs string
	switch f.P.Family {
	case F1:
		regs = fmt.Sprintf("FLASH_OBR 0x%08x, FLASH_WRPR 0x%08x, option RDP byte 0x%02x", prot.OBR, prot.WRPR, prot.OptionBytes[0])
	case WB:
		if err := f.wbCheck(prot); err != nil {
			return err
		}
		regs = fmt.Sprintf("FLASH_OPTR 0x%08x, WRP1AR 0x%08x, WRP1BR 0x%08x", prot.WB.OPTR, prot.WB.WRP1AR, prot.WB.WRP1BR)
	default:
		// Erase and programming work at a lower voltage with less
		// parallelism; this driver only implements x32.
		switch {
		case f.VoltageMV <= 0:
			return fmt.Errorf("%w: it could not be measured, and x32 flash operations need 2.7 V or more (is VTref connected?)", ErrVoltage)
		case f.VoltageMV < 2700:
			return fmt.Errorf("%w: %d mV is below the 2.7 V of x32 flash operations", ErrVoltage, f.VoltageMV)
		}
		regs = fmt.Sprintf("OPTCR 0x%08x", prot.OPTCR)
	}
	if prot.RDP != 0 {
		return fmt.Errorf("%w: readout protection level %d is active or pending (%s); this tool never changes option bytes", ErrProtected, prot.RDP, regs)
	}
	for _, s := range secs {
		if slices.Contains(prot.WriteProtected, s.Index) {
			return fmt.Errorf("%w: sector %d is write-protected (%s)", ErrProtected, s.Index, regs)
		}
	}
	return nil
}

// open runs Preflight and unlocks the controller. The caller defers relock at
// once: it locks the controller again on every way out and adds a failure to
// do so to the error that is there.
func (f *Flash) open(ctx context.Context, secs []Sector) (relock func(*error), err error) {
	if err := f.Preflight(ctx, secs); err != nil {
		return nil, err
	}
	cr, sr, w1c, lock := uint32(f4CR), uint32(f4SR), uint32(srW1C), uint32(crLock)
	wait, unlock := f.wait, f.unlock
	switch f.P.Family {
	case F1:
		cr, sr, w1c, lock, wait, unlock = f1CR, f1SR, f1SRW1C, f1CRLock, f.f1Wait, f.f1Unlock
	case WB:
		cr, sr, w1c, lock, wait, unlock = wbCR, wbSR, wbSRW1C, wbCRLock, f.wbWait, f.wbUnlock
	}
	relock = func(errp *error) {
		ctx := context.WithoutCancel(ctx)
		if err := errors.Join(f.C.Bus.Write32(ctx, cr, 0), f.C.Bus.Write32(ctx, cr, lock)); err != nil {
			*errp = errors.Join(*errp, fmt.Errorf("the flash controller could not be locked again: %w", err))
		}
	}
	if _, err := wait(ctx); err != nil {
		return nil, err
	}
	if err := f.C.Bus.Write32(ctx, sr, w1c); err != nil {
		return nil, err
	}
	if err := unlock(ctx); err != nil {
		relock(&err)
		return nil, err
	}
	return relock, nil
}

// EraseSector erases one sector and checks the controller status and that
// every word reads back erased.
func (f *Flash) EraseSector(ctx context.Context, s Sector) (err error) {
	switch f.P.Family {
	case F1:
		return f.f1Erase(ctx, s)
	case WB:
		return f.wbErase(ctx, s)
	}
	relock, err := f.open(ctx, []Sector{s})
	if err != nil {
		return err
	}
	defer relock(&err)
	cr := uint32(crSER) | uint32(s.Index)<<crSNB | psizeX32<<crPSize
	if err := f.C.Bus.Write32(ctx, f4CR, cr); err != nil {
		return err
	}
	if err := f.C.Bus.Write32(ctx, f4CR, cr|crSTRT); err != nil {
		return err
	}
	sr, err := f.wait(ctx)
	if err != nil {
		return err
	}
	if err := f.C.Bus.Write32(ctx, f4CR, 0); err != nil {
		return err
	}
	if err := f.checkSR(sr, fmt.Sprintf("erase of sector %d", s.Index)); err != nil {
		return err
	}
	if err := f.clearErrors(ctx); err != nil {
		return err
	}
	data, err := f.C.Read(ctx, s.Addr, int(s.Size))
	if err != nil {
		return fmt.Errorf("sector %d: erase finished but the read-back failed: %w", s.Index, err)
	}
	for i, b := range data {
		if b != 0xFF {
			return fmt.Errorf("%w: sector %d: erase finished but 0x%08x reads 0x%02x", ErrVerify, s.Index, s.Addr+uint32(i), b)
		}
	}
	return nil
}

const programChunk = 1024

// Program writes data at a word-aligned address in 32-bit units (F4) or at a
// halfword-aligned address in 16-bit units (F1, through the SRAM loader). Words that
// are all ones are skipped (that is the erased state). The caller must have
// erased the target sectors; the result is read back and compared.
func (f *Flash) Program(ctx context.Context, addr uint32, data []byte) (err error) {
	switch f.P.Family {
	case F1:
		return f.f1Program(ctx, addr, data)
	case WB:
		return f.wbProgram(ctx, addr, data)
	}
	if addr&3 != 0 || len(data)&3 != 0 {
		return fmt.Errorf("%w: address 0x%08x, length %d", ErrAlign, addr, len(data))
	}
	if !f.Contains(addr, len(data)) {
		return fmt.Errorf("%w: [0x%08x, +%d)", ErrRange, addr, len(data))
	}
	if len(data) == 0 {
		return nil
	}
	relock, err := f.open(ctx, f.P.Covering(addr, len(data)))
	if err != nil {
		return err
	}
	defer relock(&err)
	if err := f.C.Bus.Write32(ctx, f4CR, crPG|psizeX32<<crPSize); err != nil {
		return err
	}
	for off := 0; off < len(data); {
		end := min(off+programChunk, len(data))
		// Contiguous non-blank words are written as one block; blank words
		// are skipped so partly empty images stay fast.
		for off < end && isBlank(data[off:off+4]) {
			off += 4
		}
		start := off
		for off < end && !isBlank(data[off:off+4]) {
			off += 4
		}
		if off == start {
			continue
		}
		if err := f.C.Write(ctx, addr+uint32(start), data[start:off]); err != nil {
			return fmt.Errorf("programming 0x%08x: %w", addr+uint32(start), err)
		}
		sr, err := f.wait(ctx)
		if err != nil {
			return err
		}
		if err := f.checkSR(sr, fmt.Sprintf("programming near 0x%08x", addr+uint32(start))); err != nil {
			return err
		}
	}
	if err := f.C.Bus.Write32(ctx, f4CR, 0); err != nil {
		return err
	}
	got, err := f.C.Read(ctx, addr, len(data))
	if err != nil {
		return fmt.Errorf("programming finished but the read-back failed: %w", err)
	}
	for i := range data {
		if got[i] != data[i] {
			return fmt.Errorf("%w: 0x%08x wrote 0x%02x, read 0x%02x", ErrVerify, addr+uint32(i), data[i], got[i])
		}
	}
	return nil
}

func isBlank(w []byte) bool { return binary.LittleEndian.Uint32(w) == 0xFFFFFFFF }
