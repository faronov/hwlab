package cc23xx

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
)

// ChipUID is a fingerprint of the die id, which SACI returns with or without a
// valid CCFG; empty when it is blank. The die id itself never leaves the process (ADR 0032).
func (t *FlashTxn) ChipUID(ctx context.Context) (string, error) {
	w, err := t.c.DieID(ctx)
	if err != nil {
		return "", err
	}
	same := true
	var b []byte
	for _, v := range w {
		same = same && v == w[0]
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	if len(w) != 4 {
		return "", fmt.Errorf("the die id has %d words, not 4", len(w))
	}
	if same {
		return "", nil
	}
	h := sha256.Sum256(append([]byte("hwlab cc23xx die id\n"), b...))
	return hex.EncodeToString(h[:8]), nil
}
