package esp

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/faronov/hwlab/internal/riscv"
)

// SPI1 is the flash controller the CPU's own flash driver uses for commands.
// It is driven here register by register through the RISC-V system bus while
// the hart is halted (on the ESP32-S3: debug loads/stores executed by the
// halted Xtensa core, esp.XtensaBus): no code runs on the target, no ROM
// function is called. The register offsets and bits below are the same on
// the ESP32-C6, ESP32-H2 and ESP32-S3 (ESP-IDF soc/esp32s3 spi_mem_reg.h:
// CMD 0x00 USR bit 18, FLASH_PE bit 17; ADDR 0x04; CTRL 0x08; USER 0x18;
// USER1 0x1C; USER2 0x20; MOSI_DLEN 0x24; MISO_DLEN 0x28; W0 0x58); only the
// base differs (Chip.SPI1).
const (
	// SPI1Base is the ESP32-C6/H2/C5 SPI1 base.
	SPI1Base = 0x60003000

	spiCmd      = 0x00
	spiAddr     = 0x04
	spiCtrl     = 0x08
	spiUser     = 0x18
	spiMOSILen  = 0x24
	spiMISOLen  = 0x28
	spiW0       = 0x58
	spiBufWords = 16

	cmdUSR = 1 << 18
	cmdPE  = 1 << 17

	userCommand = 1 << 31
	userAddr    = 1 << 30
	userDummy   = 1 << 29
	userMISO    = 1 << 28
	userMOSI    = 1 << 27

	// MaxChunk is the largest single SPI transaction (the 64-byte buffer).
	MaxChunk   = spiBufWords * 4
	PageSize   = 256
	SectorSize = 4096
	BlockSize  = 65536

	// addr24Top is the first address a 24-bit SPI address cannot carry.
	addr24Top = 1 << 24
)

// Flash errors.
var (
	ErrRange      = errors.New("flash: range outside the flash")
	ErrAlign      = errors.New("flash: address or length not aligned to the erase unit")
	ErrNotErased  = errors.New("flash: region is not erased")
	ErrVerify     = errors.New("flash: verify mismatch")
	ErrFlashBusy  = errors.New("flash: chip stayed busy (write-in-progress)")
	ErrController = errors.New("flash: SPI controller did not finish a transaction")
	ErrNoFlash    = errors.New("flash: JEDEC id says no flash chip answers")
	// ErrAddr4 refuses what 24-bit SPI addresses cannot reach: 0x1000000
	// would silently become 0, the bootloader.
	ErrAddr4 = errors.New("flash: this driver sends 24-bit addresses, which reach only the first 16 MiB; a larger flash needs 4-byte addressing, which is not implemented")
)

// Flash drives the SPI flash through SPI1.
type Flash struct {
	dm      Bus
	base    uint32   // SPI1 register base (SPI1Base on the ESP32-C6/H2)
	saved   []uint32 // ctrl, addr..., user regs as found
	pins    []uint32 // IO_MUX registers switched to the SPI function
	pinsWas []uint32 // their values before, put back on Close
	size    int
	large   bool // more than 16 MiB by the SFDP or the JEDEC size
	opened  bool
	// pace is the number of extra CMD reads queued between starting a
	// transaction and the CMD read that confirms it finished. It starts at 0
	// and grows only when a transaction is seen unfinished, as in the ESP32-H2
	// ROM download loader, where SPI1 runs from the 32 MHz XTAL divided by 4.
	pace int
	// Counters for diagnostics and tests.
	Transactions int
	// Unfinished counts transactions seen still running at their check.
	Unfinished int
}

// maxPace bounds the extra CMD reads queued per transaction.
const maxPace = 64

// slower records an unfinished transaction and lengthens the pause the
// following pipelined transactions leave before checking for completion.
func (f *Flash) slower() {
	f.Unfinished++
	f.pace = min(max(1, f.pace*2), maxPace)
}

// Pace reports the current number of extra CMD reads per transaction.
func (f *Flash) Pace() int { return f.pace }

// checkOps returns the CMD reads that follow a started transaction; the last
// one is the completion check.
func (f *Flash) checkOps() []riscv.BusOp {
	ops := make([]riscv.BusOp, 0, f.pace+1)
	for i := 0; i <= f.pace; i++ {
		ops = append(ops, riscv.BusOp{Kind: riscv.BusRead, Addr: f.base + spiCmd, Words: 1})
	}
	return ops
}

// OpenFlash prepares the controller: waits until the host is idle and saves
// the registers it is about to change. The caller must have halted the
// hart(s) that could be using SPI1.
func OpenFlash(ctx context.Context, dm Bus) (*Flash, error) {
	return openFlash(ctx, dm, SPI1Base)
}

// OpenFlashChip is OpenFlash for the SPI1 controller of chip c (Chip.SPI1).
// The register layout is the one the driver knows (verified for the
// ESP32-C6/H2 at 0x60003000 and the ESP32-S3 at 0x60002000); only the base
// differs.
func OpenFlashChip(ctx context.Context, dm Bus, c *Chip) (*Flash, error) {
	if c == nil {
		return nil, errNoChip
	}
	if c.SPI1 == 0 {
		return nil, fmt.Errorf("flash: no SPI1 controller is profiled for the %s", c.Name)
	}
	f, err := openFlash(ctx, dm, c.SPI1)
	if err != nil || len(c.FlashPins) == 0 {
		return f, err
	}
	if err := f.attachPins(ctx, c.FlashPins); err != nil {
		_ = f.Close(ctx)
		return nil, err
	}
	return f, nil
}

// IO_MUX MCU_SEL (function select) field; function 0 is the SPI flash
// function of the dedicated flash pins.
const iomuxMCUSel = 7 << 12

// attachPins selects function 0 on every flash pin that is not already on
// it, keeping the other pad settings, and remembers what to put back.
func (f *Flash) attachPins(ctx context.Context, pins []uint32) error {
	ops := make([]riscv.BusOp, len(pins))
	for i, a := range pins {
		ops[i] = riscv.BusOp{Kind: riscv.BusRead, Addr: a, Words: 1}
	}
	r, err := f.dm.BusBatch(ctx, ops)
	if err != nil {
		return err
	}
	var wr []riscv.BusOp
	for i, a := range pins {
		v := r[i][0]
		if v&iomuxMCUSel == 0 {
			continue
		}
		f.pins = append(f.pins, a)
		f.pinsWas = append(f.pinsWas, v)
		wr = append(wr, riscv.BusOp{Kind: riscv.BusWrite, Addr: a, Vals: []uint32{v &^ iomuxMCUSel}})
	}
	if len(wr) == 0 {
		return nil
	}
	_, err = f.dm.BusBatch(ctx, wr)
	return err
}

func openFlash(ctx context.Context, dm Bus, base uint32) (*Flash, error) {
	f := &Flash{dm: dm, base: base}
	if err := f.waitHostIdle(ctx); err != nil {
		return nil, err
	}
	r, err := dm.BusBatch(ctx, []riscv.BusOp{
		{Kind: riscv.BusRead, Addr: base + spiAddr, Words: 2}, // addr, ctrl
		{Kind: riscv.BusRead, Addr: base + spiUser, Words: 5}, // user, user1, user2, mosi, miso len
	})
	if err != nil {
		return nil, err
	}
	f.saved = append(append([]uint32{}, r[0]...), r[1]...)
	f.opened = true
	return f, nil
}

// Close puts the controller registers back as they were found.
func (f *Flash) Close(ctx context.Context) error {
	if !f.opened {
		return nil
	}
	f.opened = false
	ops := []riscv.BusOp{
		{Kind: riscv.BusWrite, Addr: f.base + spiAddr, Vals: f.saved[0:2]},
		{Kind: riscv.BusWrite, Addr: f.base + spiUser, Vals: f.saved[2:7]},
	}
	for i, a := range f.pins {
		ops = append(ops, riscv.BusOp{Kind: riscv.BusWrite, Addr: a, Vals: []uint32{f.pinsWas[i]}})
	}
	f.pins, f.pinsWas = nil, nil
	_, err := f.dm.BusBatch(ctx, ops)
	return err
}

func (f *Flash) waitHostIdle(ctx context.Context) error {
	deadline := time.Now().Add(2 * time.Second)
	for {
		v, err := ReadWord(ctx, f.dm, f.base+spiCmd)
		if err != nil {
			return err
		}
		if v == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: CMD register stayed %#x", ErrController, v)
		}
		time.Sleep(time.Millisecond)
	}
}

// txn describes one user-mode SPI transaction.
type txn struct {
	cmd   byte
	addr  uint32
	hasA  bool
	dummy int // clock cycles
	miso  int // bytes to read
	mosi  []byte
	pe    bool
}

// reach refuses an address the transaction cannot carry.
func (t txn) reach() error {
	if t.hasA && uint64(t.addr)+uint64(max(t.miso, len(t.mosi), 1)) > addr24Top {
		return fmt.Errorf("%w (address %#x)", ErrAddr4, t.addr)
	}
	return nil
}

// ops returns the register writes that configure and start the transaction.
// A read of the CMD register follows so the caller can tell it has finished.
func (t txn) ops(base uint32) []riscv.BusOp {
	user := uint32(userCommand)
	var user1 uint32
	if t.hasA {
		user |= userAddr
		user1 |= 23 << 26 // 24-bit address
	}
	if t.dummy > 0 {
		user |= userDummy
		user1 |= uint32(t.dummy-1) & 0x3F
	}
	var mosiLen, misoLen uint32
	if t.miso > 0 {
		user |= userMISO
		misoLen = uint32(t.miso*8 - 1)
	}
	if len(t.mosi) > 0 {
		user |= userMOSI
		mosiLen = uint32(len(t.mosi)*8 - 1)
	}
	user2 := uint32(7)<<28 | uint32(t.cmd)
	trig := uint32(cmdUSR)
	if t.pe {
		trig |= cmdPE
	}
	ops := []riscv.BusOp{
		{Kind: riscv.BusWrite, Addr: base + spiAddr, Vals: []uint32{t.addr & 0xFFFFFF, 0}}, // addr, ctrl=0
		{Kind: riscv.BusWrite, Addr: base + spiUser, Vals: []uint32{user, user1, user2, mosiLen, misoLen}},
	}
	if len(t.mosi) > 0 {
		ops = append(ops, riscv.BusOp{Kind: riscv.BusWrite, Addr: base + spiW0, Vals: packWords(t.mosi)})
	}
	return append(ops, riscv.BusOp{Kind: riscv.BusWrite, Addr: base + spiCmd, Vals: []uint32{trig}})
}

func packWords(b []byte) []uint32 {
	w := make([]uint32, (len(b)+3)/4)
	for i := range w {
		v := uint32(0xFFFFFFFF)
		for k := 0; k < 4 && i*4+k < len(b); k++ {
			v = v&^(0xFF<<(8*k)) | uint32(b[i*4+k])<<(8*k)
		}
		w[i] = v
	}
	return w
}

func unpackWords(w []uint32, n int) []byte {
	out := make([]byte, 0, len(w)*4)
	for _, v := range w {
		out = append(out, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
	}
	return out[:n]
}

// run executes a user transaction and returns the bytes read. It waits for the
// controller to go idle first, and checks in the same pipelined transfer that
// the command had completed before the result buffer was read. A transaction
// still running at the check is waited for and its result read afterwards;
// it is not repeated.
func (f *Flash) run(ctx context.Context, t txn) ([]byte, error) {
	if err := t.reach(); err != nil {
		return nil, err
	}
	ops := append(t.ops(f.base), f.checkOps()...)
	doneAt := len(ops) - 1
	if t.miso > 0 {
		ops = append(ops, riscv.BusOp{Kind: riscv.BusRead, Addr: f.base + spiW0, Words: (t.miso + 3) / 4})
	}
	r, err := f.dm.BusBatch(ctx, ops)
	if err != nil {
		return nil, err
	}
	f.Transactions++
	if r[doneAt][0] == 0 {
		if t.miso > 0 {
			return unpackWords(r[doneAt+1], t.miso), nil
		}
		return nil, nil
	}
	f.slower()
	if err := f.waitHostIdle(ctx); err != nil {
		return nil, fmt.Errorf("%w (CMD=%#x at the check)", err, r[doneAt][0])
	}
	if t.miso == 0 {
		return nil, nil
	}
	w, err := f.dm.BusBatch(ctx, []riscv.BusOp{{Kind: riscv.BusRead, Addr: f.base + spiW0, Words: (t.miso + 3) / 4}})
	if err != nil {
		return nil, err
	}
	return unpackWords(w[0], t.miso), nil
}

// JEDEC reads manufacturer, memory type and capacity code (command 0x9F).
func (f *Flash) JEDEC(ctx context.Context) ([3]byte, error) {
	b, err := f.run(ctx, txn{cmd: 0x9F, miso: 3})
	if err != nil {
		return [3]byte{}, err
	}
	return [3]byte{b[0], b[1], b[2]}, nil
}

// Status reads status register 1 (command 0x05).
func (f *Flash) Status(ctx context.Context) (byte, error) {
	b, err := f.run(ctx, txn{cmd: 0x05, miso: 1})
	if err != nil {
		return 0, err
	}
	return b[0], nil
}

// SFDP reads n bytes (max 64) of the Serial Flash Discoverable Parameters.
func (f *Flash) SFDP(ctx context.Context, addr uint32, n int) ([]byte, error) {
	return f.run(ctx, txn{cmd: 0x5A, addr: addr, hasA: true, dummy: 8, miso: n})
}

// ReadChunk reads up to 64 bytes with the fast-read command (0x0B).
func (f *Flash) ReadChunk(ctx context.Context, addr uint32, n int) ([]byte, error) {
	if n < 1 || n > MaxChunk {
		return nil, fmt.Errorf("flash: chunk of %d bytes (want 1..%d)", n, MaxChunk)
	}
	return f.run(ctx, txn{cmd: 0x0B, addr: addr, hasA: true, dummy: 8, miso: n})
}

// WaitReady polls the write-in-progress bit until it clears.
func (f *Flash) WaitReady(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		s, err := f.Status(ctx)
		if err != nil {
			return err
		}
		if s&1 == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w after %s (status %#02x)", ErrFlashBusy, timeout, s)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
}

func (f *Flash) writeEnable(ctx context.Context) error {
	if err := f.Reachable(); err != nil {
		return err
	}
	if _, err := f.run(ctx, txn{cmd: 0x06}); err != nil {
		return err
	}
	s, err := f.Status(ctx)
	if err != nil {
		return err
	}
	if s&2 == 0 {
		return fmt.Errorf("flash: write enable latch did not set (status %#02x); is the chip write protected?", s)
	}
	return nil
}

// issueUser starts a user-mode command flagged as a program/erase operation
// (CMD bits USR and PE, as the CPU's own flash driver does) and waits for the
// controller and then for the flash's write-in-progress bit. It is never
// repeated automatically: a retried erase or program is only safe when the
// caller knows it is.
func (f *Flash) issueUser(ctx context.Context, t txn, timeout time.Duration) error {
	if err := t.reach(); err != nil {
		return err
	}
	t.pe = true
	if _, err := f.dm.BusBatch(ctx, t.ops(f.base)); err != nil {
		return err
	}
	f.Transactions++
	if err := f.waitHostIdle(ctx); err != nil {
		return err
	}
	return f.WaitReady(ctx, timeout)
}

// ProgramChunk programs up to 64 bytes that do not cross a page boundary. The
// target bytes must be erased (programming can only clear bits).
func (f *Flash) ProgramChunk(ctx context.Context, addr uint32, data []byte) error {
	if len(data) < 1 || len(data) > MaxChunk || int(addr%PageSize)+len(data) > PageSize {
		return fmt.Errorf("flash: bad program chunk addr=%#x len=%d", addr, len(data))
	}
	if err := f.writeEnable(ctx); err != nil {
		return err
	}
	return f.issueUser(ctx, txn{cmd: 0x02, addr: addr, hasA: true, mosi: data}, 50*time.Millisecond)
}

// EraseSector erases one 4 KiB sector.
func (f *Flash) EraseSector(ctx context.Context, addr uint32) error {
	if addr%SectorSize != 0 {
		return fmt.Errorf("%w: sector address %#x", ErrAlign, addr)
	}
	if err := f.writeEnable(ctx); err != nil {
		return err
	}
	return f.issueUser(ctx, txn{cmd: 0x20, addr: addr, hasA: true}, 2*time.Second)
}

// EraseBlock64 erases one 64 KiB block.
func (f *Flash) EraseBlock64(ctx context.Context, addr uint32) error {
	if addr%BlockSize != 0 {
		return fmt.Errorf("%w: block address %#x", ErrAlign, addr)
	}
	if err := f.writeEnable(ctx); err != nil {
		return err
	}
	return f.issueUser(ctx, txn{cmd: 0xD8, addr: addr, hasA: true}, 5*time.Second)
}

// EraseChip erases the whole flash. It is only reachable through the
// full-chip-erase permission tier.
func (f *Flash) EraseChip(ctx context.Context) error {
	if err := f.writeEnable(ctx); err != nil {
		return err
	}
	return f.issueUser(ctx, txn{cmd: 0xC7}, 10*time.Minute)
}
