package stm32dfuplugin

import (
	"context"
	"errors"
	"github.com/faronov/hwlab/internal/flashbackup/clonetest"
	"os"
	"path/filepath"
	"testing"

	"github.com/faronov/hwlab/internal/progarg/argtest"
	"github.com/faronov/hwlab/plugins/stm32dfu/sim"
)

func TestImageAndAddressContract(t *testing.T) {
	r, id, d := single(t, sim.Config{SFSA: 0xE1}, allowAll)
	bk := backup(t, r, id)
	argtest.Run(t, argtest.Programmer{
		Program:   func(a map[string]any) (map[string]any, error) { return r.call(id, flash, "program", a) },
		Args:      map[string]any{"confirm": tokProgram, "backup": bk},
		Image:     []byte{1, 2, 3, 4, 5, 6, 7, 8},
		Address:   flashBase + 0x4000,
		Flash:     func() []byte { return d.Flash() },
		FlashBase: flashBase,
		Writes:    func() int { return d.Erases + d.Programs },
		Restore: func(a map[string]any) (map[string]any, error) {
			a = argtest.With(map[string]any{"path": bk, "confirm": tokRestore}, a)
			return r.call(id, flash, "restore", a)
		},
	})
}

func TestRestoreIntoAnotherChip(t *testing.T) {
	r, id, d := single(t, sim.Config{SFSA: 0xE1}, allowAll)
	img := filepath.Join(t.TempDir(), "i.bin")
	if err := os.WriteFile(img, []byte{1, 2, 3, 4, 5, 6, 7, 8}, 0o600); err != nil {
		t.Fatal(err)
	}
	reopen := func(uid uint64) {
		d.SetUID(uid)
		if err := errors.Join(r.CloseDevice(context.Background(), id), r.OpenDevice(context.Background(), id, allowAll)); err != nil {
			t.Fatal(err)
		}
	}
	clonetest.Run(t, clonetest.Plugin{
		Backup: func(dir string) (string, error) {
			m, err := r.call(id, flash, "backup", map[string]any{"dir": dir})
			path, _ := m["path"].(string)
			return path, err
		},
		Restore: func(path string, extra map[string]any) (map[string]any, error) {
			return r.call(id, flash, "restore", clonetest.With(map[string]any{"path": path, "confirm": tokRestore}, extra))
		},
		Program: func(bk string) error {
			_, err := r.call(id, flash, "program", map[string]any{"path": img, "address": "0x08004000", "confirm": tokProgram, "backup": bk})
			return err
		},
		Flash: func() []byte { return d.Flash()[:0xE1*4096] },
		Flip:  func(off int) { d.SetFlash(flashBase+uint32(off), []byte{^d.Flash()[off]}) },
		// The chip is the USB device: another one is another session.
		ID:      func(last byte) { reopen(0x0080E12500000000 | uint64(last)) },
		Blank:   func() { reopen(^uint64(0)) },
		Corrupt: func(on bool) { d.CorruptProgram = on },
	})
}
