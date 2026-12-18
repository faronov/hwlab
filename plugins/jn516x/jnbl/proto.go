// Package jnbl is a native client of the serial bootloader of the NXP JN516x
// wireless microcontrollers (JN5161, JN5164, JN5168, JN5169) over a UART.
//
// Framing (NXP JN-AN-1003 "JN51xx Boot Loader Operation"): every message is
// [length][type][payload...][checksum], length counting type, payload and
// checksum, checksum the XOR of every byte before it (length included).
// Each request type has a response type one higher whose payload starts with
// a status byte (0 = OK). Addresses and lengths in requests are
// little-endian; the chip id, version words and index-sector words the chip
// reports are big-endian (the JN516x CPU is big-endian).
//
// The bootloader talks at 38400 Bd after reset and switches to 1 MBd / divisor
// on SET_BAUD. EEPROM access and index-sector (OTP) writes are not in the
// bootloader of current parts: NXP's programmer loads a RAM "flash programmer
// extension" for them (see extension.go). The client was written from
// JN-AN-1003 and the observable behaviour of the NXP and community
// programmers (see docs/adr/0045-jn516x-serial-bootloader.md); no code was
// copied from them.
package jnbl

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

// Request types; the response type is one higher.
const (
	MsgFlashErase       = 0x07
	MsgFlashProgram     = 0x09
	MsgFlashRead        = 0x0B
	MsgSectorErase      = 0x0D
	MsgReset            = 0x14
	MsgRAMWrite         = 0x1D
	MsgRAMRead          = 0x1F
	MsgRun              = 0x21
	MsgFlashReadID      = 0x25
	MsgSetBaud          = 0x27
	MsgSelectFlash      = 0x2C
	MsgChipID           = 0x32
	MsgEEPROMErase      = 0x36 // extension
	MsgIndexSectorWrite = 0x38 // extension; one-time programmable
	MsgEEPROMRead       = 0x3A // extension
	MsgEEPROMWrite      = 0x3C // extension
)

// Response status codes.
const (
	StatusOK           = 0x00
	StatusNotSupported = 0xFF
	StatusWriteFail    = 0xFE
	StatusInvalid      = 0xFD
	StatusCRCError     = 0xFC
	StatusAssertFail   = 0xFB
	StatusInterrupted  = 0xFA
	StatusReadFail     = 0xF9
	StatusTestError    = 0xF8
	StatusAuthError    = 0xF7
	StatusNoResponse   = 0xF6
	StatusFailed       = 0xF0
)

// MaxChunk is the data size of one read or write request (the NXP tools'
// 128-byte chunk; a message may carry at most 252 bytes).
const MaxChunk = 128

// EEPROMChunk is the size of one EEPROM request (one EEPROM segment).
const EEPROMChunk = 64

var (
	// ErrTimeout means the bootloader did not answer in time.
	ErrTimeout = errors.New("no answer from the JN516x bootloader")
	// ErrProtocol is a malformed or unexpected answer.
	ErrProtocol = errors.New("malformed answer from the JN516x bootloader")
)

// StatusError is a response whose status is not OK.
type StatusError struct {
	Msg    byte
	Status byte
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("request 0x%02x: bootloader status 0x%02x (%s)", e.Msg, e.Status, StatusName(e.Status))
}

// StatusName names a status code.
func StatusName(s byte) string {
	switch s {
	case StatusOK:
		return "ok"
	case StatusNotSupported:
		return "not supported"
	case StatusWriteFail:
		return "write failed"
	case StatusInvalid:
		return "invalid request"
	case StatusCRCError:
		return "checksum error"
	case StatusAssertFail:
		return "assert failed"
	case StatusInterrupted:
		return "interrupted"
	case StatusReadFail:
		return "read failed"
	case StatusTestError:
		return "test error"
	case StatusAuthError:
		return "authentication error (code read protection)"
	case StatusNoResponse:
		return "no response"
	case StatusFailed:
		return "error"
	}
	return "undocumented"
}

// IsNotSupported reports a request the bootloader does not implement.
func IsNotSupported(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == StatusNotSupported
}

// Link is the serial line.
type Link interface {
	io.ReadWriter
	// SetReadTimeout bounds each Read; a timed-out Read returns 0, nil.
	SetReadTimeout(d time.Duration) error
	// ResetInput discards bytes received and not read.
	ResetInput() error
}

// Stats counts link events.
type Stats struct {
	Requests int
	Retries  int
}

// Client talks to one bootloader.
type Client struct {
	l   Link
	ctx context.Context
	// Timeout bounds one response; erase requests use longer bounds.
	Timeout time.Duration
	// Retries is how often an idempotent request is repeated after a lost
	// or corrupted response.
	Retries int
	stats   Stats
	buf     []byte
}

// New returns a client on l.
func New(l Link) *Client {
	return &Client{l: l, ctx: context.Background(), Timeout: time.Second, Retries: 2}
}

// SetContext makes later calls abort when ctx is done.
func (c *Client) SetContext(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	c.ctx = ctx
}

// Stats returns the link counters.
func (c *Client) Stats() Stats { return c.stats }

// Frame builds one request message.
func Frame(typ byte, payload []byte) []byte {
	out := make([]byte, 0, len(payload)+3)
	out = append(out, byte(len(payload)+2), typ)
	out = append(out, payload...)
	var x byte
	for _, b := range out {
		x ^= b
	}
	return append(out, x)
}

const pollSlice = 20 * time.Millisecond

func (c *Client) readByte(deadline time.Time) (byte, error) {
	if len(c.buf) > 0 {
		b := c.buf[0]
		c.buf = c.buf[1:]
		return b, nil
	}
	var tmp [512]byte
	for {
		if err := c.ctx.Err(); err != nil {
			return 0, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return 0, ErrTimeout
		}
		if left > pollSlice {
			left = pollSlice
		}
		if err := c.l.SetReadTimeout(left); err != nil {
			return 0, err
		}
		n, err := c.l.Read(tmp[:])
		if n > 0 {
			c.buf = append(c.buf, tmp[1:n]...)
			return tmp[0], nil
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
	}
}

func (c *Client) write(p []byte) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	for len(p) > 0 {
		n, err := c.l.Write(p)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}

// Flush drops buffered and pending input (after a lost or corrupt answer).
func (c *Client) Flush() error {
	c.buf = nil
	return c.l.ResetInput()
}

// exchange sends one request and returns the response payload after the
// status byte.
func (c *Client) exchange(typ byte, payload []byte, timeout time.Duration) ([]byte, error) {
	if len(payload) > 252 {
		return nil, fmt.Errorf("request 0x%02x: %d payload bytes, at most 252", typ, len(payload))
	}
	c.stats.Requests++
	if err := c.write(Frame(typ, payload)); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	n, err := c.readByte(deadline)
	if err != nil {
		return nil, fmt.Errorf("request 0x%02x: %w", typ, err)
	}
	if n < 3 {
		_ = c.Flush()
		return nil, fmt.Errorf("request 0x%02x: %w: length %d", typ, ErrProtocol, n)
	}
	msg := make([]byte, n)
	x := n
	for i := range msg {
		if msg[i], err = c.readByte(deadline); err != nil {
			_ = c.Flush()
			return nil, fmt.Errorf("request 0x%02x: %d of %d bytes: %w", typ, i, n, err)
		}
		x ^= msg[i]
	}
	if x != 0 {
		_ = c.Flush()
		return nil, fmt.Errorf("request 0x%02x: %w: checksum mismatch", typ, ErrProtocol)
	}
	if msg[0] != typ+1 {
		_ = c.Flush()
		return nil, fmt.Errorf("request 0x%02x: %w: response type 0x%02x", typ, ErrProtocol, msg[0])
	}
	if msg[1] != StatusOK {
		return nil, &StatusError{Msg: typ, Status: msg[1]}
	}
	return msg[2 : len(msg)-1], nil
}

// retryable reports link errors after which an idempotent request may be
// repeated: a timeout or a corrupted answer, not a refusal.
func retryable(err error) bool {
	return errors.Is(err, ErrTimeout) || errors.Is(err, ErrProtocol)
}

// DrainQuiet is how long the line must stay silent before a request is
// repeated: the protocol has no sequence numbers, so a late answer to the
// failed request would otherwise be taken for the answer to the repeat.
var DrainQuiet = 200 * time.Millisecond

// drain discards input until the line has been quiet for DrainQuiet (at
// most limit).
func (c *Client) drain(limit time.Duration) {
	_ = c.Flush()
	var tmp [256]byte
	end, last := time.Now().Add(limit), time.Now()
	for time.Since(last) < DrainQuiet && time.Now().Before(end) && c.ctx.Err() == nil {
		_ = c.l.SetReadTimeout(pollSlice)
		if n, _ := c.l.Read(tmp[:]); n > 0 {
			last = time.Now()
		}
	}
	_ = c.Flush()
}

// Request sends one request; idempotent ones are repeated after a lost or
// corrupted answer once the line is quiet.
func (c *Client) Request(typ byte, payload []byte, timeout time.Duration, idempotent bool) ([]byte, error) {
	for try := 0; ; try++ {
		d, err := c.exchange(typ, payload, timeout)
		if err == nil || !idempotent || !retryable(err) || try >= c.Retries || c.ctx.Err() != nil {
			return d, err
		}
		c.stats.Retries++
		c.drain(timeout + DrainQuiet)
	}
}

func le32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }

// ChipID returns the chip id and, from bootloaders that report it, the
// bootloader version (0 otherwise).
func (c *Client) ChipID(timeout time.Duration) (id, blVersion uint32, err error) {
	d, err := c.Request(MsgChipID, nil, timeout, false)
	if err != nil {
		return 0, 0, err
	}
	switch len(d) {
	case 4:
		return binary.BigEndian.Uint32(d), 0, nil
	case 8:
		return binary.BigEndian.Uint32(d), binary.BigEndian.Uint32(d[4:]), nil
	}
	return 0, 0, fmt.Errorf("%w: chip id of %d bytes", ErrProtocol, len(d))
}

// Bauds lists the UART speeds the 1 MHz bootloader divisor reaches exactly
// or within the usual tolerance (115200 runs at 111111 Bd, as with NXP's tools).
var Bauds = map[int]byte{38400: 26, 115200: 9, 250000: 4, 500000: 2, 1000000: 1}

// SetBaud asks the bootloader to change its speed. The answer comes at the
// old speed; the caller switches the host port afterwards.
func (c *Client) SetBaud(baud int) error {
	div, ok := Bauds[baud]
	if !ok {
		return fmt.Errorf("baud %d is not supported by the bootloader (38400, 115200, 250000, 500000, 1000000)", baud)
	}
	_, err := c.Request(MsgSetBaud, []byte{div}, c.Timeout, false)
	return err
}

// FlashID returns the manufacturer and device id of the selected flash
// (0xCC, 0xEE for the JN516x internal flash).
func (c *Client) FlashID() (mfr, dev byte, err error) {
	d, err := c.Request(MsgFlashReadID, nil, c.Timeout, true)
	if err != nil {
		return 0, 0, err
	}
	if len(d) != 2 {
		return 0, 0, fmt.Errorf("%w: flash id of %d bytes", ErrProtocol, len(d))
	}
	return d[0], d[1], nil
}

// FlashInternal is the flash type of the JN516x internal flash.
const FlashInternal = 8

// SelectFlash selects the flash the flash requests address.
func (c *Client) SelectFlash(typ byte) error {
	_, err := c.Request(MsgSelectFlash, []byte{typ, 0, 0, 0, 0}, c.Timeout, true)
	return err
}

// Bounds of the erase answers; variables so tests can shorten them.
var (
	FlashEraseTimeout  = 15 * time.Second
	SectorEraseTimeout = 5 * time.Second
)

// FlashErase erases the whole internal flash (the bootloader itself and the
// index sector are not part of it).
func (c *Client) FlashErase() error {
	_, err := c.Request(MsgFlashErase, nil, max(c.Timeout, FlashEraseTimeout), false)
	return err
}

// SectorErase erases one flash sector (32 KiB on the JN516x).
func (c *Client) SectorErase(sector int) error {
	if sector < 0 || sector > 255 {
		return fmt.Errorf("sector %d out of range", sector)
	}
	_, err := c.Request(MsgSectorErase, []byte{byte(sector)}, max(c.Timeout, SectorEraseTimeout), false)
	return err
}

// Space is a memory the bootloader reads or writes.
type Space int

const (
	// SpaceFlash is the internal flash (offsets from 0).
	SpaceFlash Space = iota
	// SpaceRAM is the memory map: RAM, index sector, boot ROM words.
	SpaceRAM
	// SpaceEEPROM is the data EEPROM; only with the extension running.
	SpaceEEPROM
)

func (s Space) String() string {
	return [...]string{"flash", "memory", "EEPROM"}[s]
}

func (s Space) msgs() (read, write byte) {
	switch s {
	case SpaceRAM:
		return MsgRAMRead, MsgRAMWrite
	case SpaceEEPROM:
		return MsgEEPROMRead, MsgEEPROMWrite
	}
	return MsgFlashRead, MsgFlashProgram
}

// ReadChunk reads up to 252 bytes.
func (c *Client) ReadChunk(s Space, addr uint32, n int) ([]byte, error) {
	if n < 1 || n > 252 {
		return nil, fmt.Errorf("read of %d bytes", n)
	}
	rd, _ := s.msgs()
	req := append(le32(addr), byte(n), 0)
	d, err := c.Request(rd, req, c.Timeout, true)
	if err != nil {
		return nil, fmt.Errorf("read %s 0x%08X+%d: %w", s, addr, n, err)
	}
	if len(d) != n {
		return nil, fmt.Errorf("read %s 0x%08X: %w: %d bytes, asked for %d", s, addr, ErrProtocol, len(d), n)
	}
	return d, nil
}

// WriteChunk writes up to 248 bytes (flash: into erased cells).
func (c *Client) WriteChunk(s Space, addr uint32, data []byte) error {
	if len(data) < 1 || len(data) > 248 {
		return fmt.Errorf("write of %d bytes", len(data))
	}
	_, wr := s.msgs()
	if _, err := c.Request(wr, append(le32(addr), data...), c.Timeout, true); err != nil {
		return fmt.Errorf("write %s 0x%08X+%d: %w", s, addr, len(data), err)
	}
	return nil
}

func (s Space) chunk() int {
	if s == SpaceEEPROM {
		return EEPROMChunk
	}
	return MaxChunk
}

// Read reads n bytes in chunks; progress (optional) gets the bytes done.
func (c *Client) Read(s Space, addr uint32, n int, progress func(int)) ([]byte, error) {
	out := make([]byte, 0, n)
	for len(out) < n {
		k := min(s.chunk(), n-len(out))
		d, err := c.ReadChunk(s, addr+uint32(len(out)), k)
		if err != nil {
			return nil, err
		}
		out = append(out, d...)
		if progress != nil {
			progress(len(out))
		}
	}
	return out, nil
}

// Blank reports an all-0xFF buffer.
func Blank(b []byte) bool {
	for _, v := range b {
		if v != 0xFF {
			return false
		}
	}
	return true
}

// Write writes data at addr in chunks, highest address first so the image
// header at the start of flash is written last; with skipBlank, chunks of
// 0xFF are skipped (erased flash already holds them).
func (c *Client) Write(s Space, addr uint32, data []byte, skipBlank bool) error {
	k := s.chunk()
	last := (len(data) - 1) / k * k
	for off := last; off >= 0; off -= k {
		ch := data[off:min(off+k, len(data))]
		if skipBlank && Blank(ch) {
			continue
		}
		if err := c.WriteChunk(s, addr+uint32(off), ch); err != nil {
			return err
		}
	}
	return nil
}

// Run starts code at addr (the extension's entry or the bootloader entry).
func (c *Client) Run(addr uint32) error {
	_, err := c.Request(MsgRun, le32(addr), c.Timeout, false)
	return err
}

// Reset restarts the chip; it boots the flash image unless the program pin
// is held low.
func (c *Client) Reset() error {
	_, err := c.Request(MsgReset, nil, c.Timeout, false)
	return err
}

// EEPROMErase erases the data EEPROM (all=true: every segment, as NXP's
// programmer does for "erase EEPROM").
func (c *Client) EEPROMErase(all bool) error {
	v := byte(0)
	if all {
		v = 1
	}
	_, err := c.Request(MsgEEPROMErase, []byte{v}, max(c.Timeout, 10*time.Second), false)
	return err
}

// IndexSectorWrite programs one 16-byte word of the index sector. The index
// sector is ONE-TIME PROGRAMMABLE: bits can only be cleared, never set again.
func (c *Client) IndexSectorWrite(page, word byte, data [16]byte) error {
	_, err := c.Request(MsgIndexSectorWrite, append([]byte{page, word}, data[:]...), c.Timeout, false)
	return err
}
