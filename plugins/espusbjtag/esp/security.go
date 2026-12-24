package esp

import (
	"context"
	"fmt"

	"github.com/faronov/hwlab/internal/flashbackup"
	"github.com/faronov/hwlab/internal/riscv"
)

// eFuse read registers (the shadow copy EFUSE_RD_REPEAT_DATA0..3 at
// Chip.EfuseRepeat0; read only). This package never writes an eFuse. The
// field positions below are identical on the ESP32-C6, ESP32-H2, ESP32-C5 and
// ESP32-S3, except DIS_USB_JTAG on the S3 and SPI_BOOT_CRYPT_CNT and
// SECURE_BOOT_EN on the C5 (Chip.EfuseDisUSBJTAG/EfuseCryptCnt/
// EfuseSecureBoot).

// Security is the security-relevant eFuse state, as read.
type Security struct {
	FlashEncryptionCount int       `json:"flash_encryption_crypt_cnt"`
	SecureBootEnabled    bool      `json:"secure_boot_enabled"`
	USBJTAGDisabled      bool      `json:"usb_jtag_disabled"`
	PadJTAGDisabled      bool      `json:"pad_jtag_disabled"`
	SoftJTAGDisable      int       `json:"soft_jtag_disable"`
	DownloadModeDisabled bool      `json:"download_mode_disabled"`
	SecurityDownload     bool      `json:"security_download_enabled"`
	Raw                  [4]uint32 `json:"raw_repeat_words"`
}

// FlashEncrypted is true when the ROM treats flash as encrypted (an odd
// number of bits set in SPI_BOOT_CRYPT_CNT).
func (s Security) FlashEncrypted() bool {
	n, c := s.FlashEncryptionCount, 0
	for ; n != 0; n >>= 1 {
		c += n & 1
	}
	return c%2 == 1
}

// ReadSecurity reads the eFuse shadow registers.
func ReadSecurity(ctx context.Context, dm Bus, c *Chip) (Security, error) {
	if c == nil {
		return Security{}, errNoChip
	}
	if c.EfuseRepeat0 == 0 {
		return Security{}, fmt.Errorf("no eFuse security layout is profiled for the %s: refusing to interpret its eFuse words", c.Name)
	}
	r, err := dm.BusBatch(ctx, []riscv.BusOp{{Kind: riscv.BusRead, Addr: c.EfuseRepeat0, Words: 4}})
	if err != nil {
		return Security{}, err
	}
	w := r[0]
	s := Security{
		FlashEncryptionCount: int(w[1] >> 18 & 7),
		SecureBootEnabled:    w[2]>>20&1 == 1,
		USBJTAGDisabled:      w[0]>>9&1 == 1,
		PadJTAGDisabled:      w[0]>>19&1 == 1,
		SoftJTAGDisable:      int(w[0] >> 16 & 7),
		DownloadModeDisabled: w[3]&1 == 1,
		SecurityDownload:     w[3]>>5&1 == 1,
	}
	if b := c.EfuseDisUSBJTAG; b != nil {
		s.USBJTAGDisabled = w[b.Word]>>b.Bit&1 == 1
	}
	if b := c.EfuseCryptCnt; b != nil {
		s.FlashEncryptionCount = int(w[b.Word] >> b.Bit & 7)
	}
	if b := c.EfuseSecureBoot; b != nil {
		s.SecureBootEnabled = w[b.Word]>>b.Bit&1 == 1
	}
	copy(s.Raw[:], w)
	return s, nil
}

// CheckFlashWritable refuses flash modification on a chip with flash
// encryption or secure boot: a plaintext image would not boot, and the
// stored image cannot be read back as written.
func (s Security) CheckFlashWritable() error {
	if s.SecureBootEnabled {
		return fmt.Errorf("secure boot is enabled (eFuse SECURE_BOOT_EN): refusing to modify flash")
	}
	if s.FlashEncrypted() {
		return fmt.Errorf("flash encryption is enabled (SPI_BOOT_CRYPT_CNT=%d): refusing to modify flash", s.FlashEncryptionCount)
	}
	return nil
}

// Identity reads the factory MAC, the unique identity of the chip, from the
// eFuse read registers RD_MAC_(SPI_)SYS_0/1. They follow the RD_REPEAT words
// on every profiled chip (ESP-IDF efuse_reg.h: +0x30 and +0x44).
func Identity(ctx context.Context, b Bus, c *Chip, info Info) (flashbackup.Chip, error) {
	id := flashbackup.Chip{Kind: c.Name, Geometry: info.geometry(), Source: fmt.Sprintf("eFuse factory MAC (0x%08x)", c.EfuseRepeat0+0x14)}
	r, err := b.BusBatch(ctx, []riscv.BusOp{{Kind: riscv.BusRead, Addr: c.EfuseRepeat0 + 0x14, Words: 2}})
	if err != nil {
		return id, fmt.Errorf("reading the %s: %w", id.Source, err)
	}
	id.UID = fmt.Sprintf("%04x%08x", r[0][1]&0xFFFF, r[0][0])
	return id, nil
}

func (i Info) geometry() string { return fmt.Sprintf("jedec %s, %d bytes", i.JEDEC, i.SizeBytes) }
