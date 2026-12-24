package stlinkplugin

import (
	"testing"

	"github.com/faronov/hwlab/internal/progarg/argtest"
	"github.com/faronov/hwlab/plugins/stlink/stm32"
)

func TestImageAndAddressContract(t *testing.T) {
	r, id, f := flashRig(t, allowAll)
	bk := r.must(t, id, flash, "backup", map[string]any{"dir": t.TempDir()})["path"]
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) { return r.call(id, flash, "program", a) },
		Args:    map[string]any{"confirm": tokProgram, "backup": bk, "reset": "none"},
		EraseAll: func(a map[string]any) error {
			a["mode"], a["confirm"], a["backup"] = "chip", tokEraseChip, bk
			_, err := r.call(id, flash, "erase", a)
			return err
		},
		Image:     []byte{1, 2, 3, 4},
		Address:   stm32.FlashBase + 0x4000,
		Flash:     func() []byte { return f.Flash },
		FlashBase: stm32.FlashBase,
		Writes:    func() int { return f.Erases + f.Programs },
		Restore: func(a map[string]any) (map[string]any, error) {
			a = argtest.With(map[string]any{"path": bk, "confirm": tokRestore}, a)
			return r.call(id, flash, "restore", a)
		},
	})
}
