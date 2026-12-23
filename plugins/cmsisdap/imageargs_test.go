package cmsisdapplugin

import (
	"testing"

	"github.com/faronov/hwlab/internal/progarg/argtest"
	"github.com/faronov/hwlab/internal/ti/cc23xx/service"
)

func TestImageAndAddressContract(t *testing.T) {
	p, _ := ccPlugin(t)
	openCfg(t, p, map[string]any{"allow_flash": true, "allow_erase": true, "allow_chip_erase": true})
	bk := mustInvoke(t, p, "FlashProgramming", "backup", map[string]any{"dir": t.TempDir()})["path"].(string)
	wrote := 0
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) {
			r, err := invoke(t, p, SimID, "FlashProgramming", "program", a)
			if r["main_verified"] == true {
				wrote++
			}
			return r, err
		},
		Args:    map[string]any{"confirm": service.TokProgram, "backup": bk},
		Image:   []byte{1, 2, 3, 4},
		Address: 0x4000,
		Writes:  func() int { return wrote },
	})
}
