package xds110plugin

import (
	"testing"

	"github.com/faronov/hwlab/internal/progarg/argtest"
)

func TestImageAndAddressContract(t *testing.T) {
	p, sim := cc26Plugin(t)
	openSim(t, p, cjtagCfg(allowAll))
	bk := cc26Backup(t, p)
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) {
			return invoke(t, p, SimID, "FlashProgramming", "program", a)
		},
		Args: map[string]any{"confirm": tokProgram, "backup": bk},
		EraseAll: func(a map[string]any) error {
			a["mode"], a["confirm"], a["backup"] = "bank", tokBankErase, bk
			_, err := invoke(t, p, SimID, "FlashProgramming", "erase", a)
			return err
		},
		Image:   []byte{1, 2, 3, 4},
		Address: 0x6000,
		Flash:   func() []byte { return sim.CC26Flash() },
		Writes:  func() int { return len(sim.ROMCalls()) },
		Restore: func(a map[string]any) (map[string]any, error) {
			a = argtest.With(map[string]any{"path": bk, "confirm": tokRestore}, a)
			return invoke(t, p, SimID, "FlashProgramming", "restore", a)
		},
		Default: true,
	})
}
