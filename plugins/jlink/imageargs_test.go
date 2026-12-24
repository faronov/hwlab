package jlink

import (
	"testing"

	"github.com/faronov/hwlab/internal/progarg/argtest"
)

func TestImageAndAddressContract(t *testing.T) {
	p, _, sim := efrPlugin(t, "allow_flash", "allow_erase", "allow_chip_erase")
	bk := backupOf(t, p)
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) {
			return invoke(t, p, "FlashProgramming", "program", a)
		},
		Args: map[string]any{"confirm": tokProgram, "backup": bk, "reset": "none"},
		EraseAll: func(a map[string]any) error {
			a["mode"], a["confirm"], a["backup"] = "chip", tokEraseChip, bk
			_, err := invoke(t, p, "FlashProgramming", "erase", a)
			return err
		},
		Image:   []byte{1, 2, 3, 4},
		Address: 0xF0000,
		Flash:   func() []byte { return sim.main },
		Writes:  func() int { return len(sim.loads) + len(sim.erases) },
		Restore: func(a map[string]any) (map[string]any, error) {
			a = argtest.With(map[string]any{"path": bk, "confirm": tokRestore}, a)
			return invoke(t, p, "FlashProgramming", "restore", a)
		},
		HEX: true,
	})
}
