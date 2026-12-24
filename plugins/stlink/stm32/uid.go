package stm32

import (
	"context"
	"encoding/hex"
	"fmt"

	"github.com/faronov/hwlab/internal/cortexm"
	"github.com/faronov/hwlab/internal/flashbackup"
)

// Unique device id registers: RM0008 (F1) and RM0090/RM0368/RM0383 (F4)
// "Device electronic signature", RM0434 (WB) "IEEE 64-bit unique device ID".
const (
	addrUIDF1   = 0x1FFFF7E8
	addrUIDF4   = 0x1FFF7A10
	addrUID64WB = 0x1FFF7580
)

// Identity reads the unique id of the chip. A blank id register (seen on F1
// clones) is no id; one that does not answer is an error.
func Identity(ctx context.Context, c *cortexm.Core, p *Profile) (flashbackup.Chip, error) {
	secure := ""
	if p.SecureBase != 0 {
		secure = fmt.Sprintf("0x%08x", p.SecureBase)
	}
	ch := flashbackup.STM32(p.DevID, int(p.UserSize()), secure)
	addr, words, name := uint32(addrUIDF4), 3, "UID96"
	switch p.Family {
	case F1:
		addr = addrUIDF1
	case WB:
		addr, words, name = addrUID64WB, 2, "UID64"
	}
	ch.Source = fmt.Sprintf("%s (0x%08X)", name, addr)
	var raw []byte
	for i := range words {
		v, err := c.Bus.Read32(ctx, addr+uint32(4*i))
		if err != nil {
			return ch, fmt.Errorf("reading %s: %w", ch.Source, err)
		}
		raw = append(raw, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
	}
	ch.UID = hex.EncodeToString(raw)
	return ch, nil
}
