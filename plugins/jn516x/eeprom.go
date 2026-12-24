package jn516xplugin

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
)

// Delays around the flash programmer extension; variables for tests.
var (
	// extensionStart lets the extension set up the UART after RUN.
	extensionStart = 50 * time.Millisecond
	// extensionReturn lets the bootloader restart (at 38400 Bd) after the
	// extension jumped back to it, as NXP's programmer waits.
	extensionReturn = 500 * time.Millisecond
)

func (d *device) extensionPath() string { return filepath.Join(ExtensionDir(), d.chip.ExtensionName()) }

// extensionAvailable reports whether EEPROM requests can be served.
func (d *device) extensionAvailable() bool {
	if d.chip.NativeEEPROM() {
		return true
	}
	_, err := os.Stat(d.extensionPath())
	return err == nil
}

// withEEPROM runs fn with EEPROM requests available: directly on a
// bootloader that serves them, else inside the flash programmer extension.
func (d *device) withEEPROM(fn func() error) error {
	if d.chip.NativeEEPROM() {
		return fn()
	}
	return d.withExtension(fn)
}

func extensionFits(ext *jnbl.Extension, chip *jnbl.Chip) bool {
	got, want := jnbl.PartByte(ext.FirmwareID), byte(chip.Part>>12)
	// JN5169 extensions also carry the COG09 part code.
	return got == want || chip.Part == jnbl.PartJN5169 && got == 0x09
}

// parsedExtension reads the extension and checks it fits this chip.
func (d *device) parsedExtension() (*jnbl.Extension, []byte, error) {
	if d.ext != nil {
		return d.ext, d.extBytes, nil
	}
	path := d.extensionPath()
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, status.Errorf(codes.FailedPrecondition, "EEPROM access and OTP writes on the %s need NXP's flash programmer extension %s (from the JN51xx Production Flash Programmer, JN-SW-4407); it is not distributed with hwlab: copy it to %s", d.chip.Name, d.chip.ExtensionName(), path)
	}
	ext, err := jnbl.ParseExtension(b, d.chip.RAMBytes)
	if err != nil {
		return nil, nil, status.Errorf(codes.FailedPrecondition, "%s: %v", path, err)
	}
	if !extensionFits(ext, d.chip) {
		return nil, nil, status.Errorf(codes.FailedPrecondition, "%s is built for another part (firmware id %s) than this %s (%s)", path, hex32(ext.FirmwareID), d.chip.Name, hex32(d.chip.FirmwareID))
	}
	return ext, b, nil
}

// withExtension loads NXP's flash programmer extension into RAM (text
// written and read back, BSS cleared), runs it, calls fn and returns to the
// bootloader entry at 0x66, then restores the link speed and flash selection.
func (d *device) withExtension(fn func() error) error {
	ext, b, err := d.parsedExtension()
	if err != nil {
		return err
	}
	for off := 0; off < len(ext.Text); off += jnbl.MaxChunk {
		ch := ext.Text[off:min(off+jnbl.MaxChunk, len(ext.Text))]
		a := ext.TextStart + uint32(off)
		if err := d.cl.WriteChunk(jnbl.SpaceRAM, a, ch); err != nil {
			return fmt.Errorf("load extension: %w", err)
		}
		got, err := d.cl.ReadChunk(jnbl.SpaceRAM, a, len(ch))
		if err != nil {
			return fmt.Errorf("load extension: %w", err)
		}
		if !bytes.Equal(got, ch) {
			return status.Errorf(codes.DataLoss, "load extension: RAM at 0x%08X reads back different bytes", a)
		}
	}
	zero := make([]byte, jnbl.MaxChunk)
	for off := uint32(0); off < ext.BSSLen; off += jnbl.MaxChunk {
		if err := d.cl.WriteChunk(jnbl.SpaceRAM, ext.BSSStart+off, zero[:min(jnbl.MaxChunk, int(ext.BSSLen-off))]); err != nil {
			return fmt.Errorf("clear extension BSS: %w", err)
		}
	}
	if err := d.cl.Run(ext.Reset); err != nil {
		return fmt.Errorf("start extension at 0x%08X: %w", ext.Reset, err)
	}
	d.extSHA = shaHex(b)
	time.Sleep(extensionStart)
	_ = d.cl.Flush()
	ferr := fn()
	return errors.Join(ferr, d.leaveExtension())
}

// leaveExtension jumps back to the bootloader, which restarts at 38400 Bd
// without its flash selection.
func (d *device) leaveExtension() error {
	prev := d.linkBaud
	if err := d.cl.Run(jnbl.BootloaderEntry); err != nil {
		return fmt.Errorf("return to the bootloader: %w (reset the board into the bootloader again)", err)
	}
	time.Sleep(extensionReturn)
	if err := d.setHostBaud(romBaud); err != nil {
		return err
	}
	if _, _, err := d.cl.ChipID(d.o.timeout); err != nil {
		if prev == romBaud {
			return fmt.Errorf("the bootloader did not answer after the extension: %w", err)
		}
		if err := d.setHostBaud(prev); err != nil {
			return err
		}
		if _, _, err := d.cl.ChipID(d.o.timeout); err != nil {
			return fmt.Errorf("the bootloader did not answer after the extension: %w", err)
		}
	}
	if err := d.cl.SelectFlash(jnbl.FlashInternal); err != nil {
		return fmt.Errorf("select internal flash after the extension: %w", err)
	}
	return d.switchBaud(d.o.baud)
}
