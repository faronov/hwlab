package cmsisdapplugin

import (
	"testing"

	"github.com/faronov/hwlab/internal/progarg/argtest"
	"github.com/faronov/hwlab/internal/ti/cc23xx/saci"
	"github.com/faronov/hwlab/internal/ti/cc23xx/service"
)

func TestImageAndAddressContract(t *testing.T) {
	p, sim := ccPlugin(t)
	openCfg(t, p, map[string]any{"allow_flash": true, "allow_erase": true, "allow_chip_erase": true})
	bk := mustInvoke(t, p, "FlashProgramming", "backup", map[string]any{"dir": t.TempDir()})["path"].(string)
	dev := sim.CC23xx().SACI
	writes := func() int {
		n := 0
		for _, c := range dev.Log {
			if c == saci.CmdFlashEraseChip || c == saci.CmdFlashProgMain || c == saci.CmdFlashProgCCFG {
				n++
			}
		}
		return n
	}
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) {
			return invoke(t, p, SimID, "FlashProgramming", "program", a)
		},
		Args:    map[string]any{"confirm": service.TokProgram, "backup": bk},
		Image:   []byte{1, 2, 3, 4},
		Address: 0x4000,
		Flash:   func() []byte { return dev.Flash },
		Writes:  writes,
		Restore: func(a map[string]any) (map[string]any, error) {
			a = argtest.With(map[string]any{"path": bk, "confirm": service.TokRestore}, a)
			return invoke(t, p, SimID, "FlashProgramming", "restore", a)
		},
	})
}
