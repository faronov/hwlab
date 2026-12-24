package xds110plugin

import (
	"bytes"
	"testing"

	"github.com/faronov/hwlab/internal/flashbackup/clonetest"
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

func TestCC26RestoreOnlyIntoTheSameChip(t *testing.T) {
	t.Setenv("HWLAB_HOME", t.TempDir())
	p, sim := cc26Plugin(t)
	openSim(t, p, cjtagCfg(allowAll))
	ieee := sim.CC26IEEE()
	run := func(method string, a map[string]any) (map[string]any, error) {
		return invoke(t, p, SimID, "FlashProgramming", method, a)
	}
	clonetest.RunOwnOnly(t, clonetest.Plugin{
		Backup: func(dir string) (string, error) {
			m, err := run("backup", map[string]any{"dir": dir})
			path, _ := m["path"].(string)
			return path, err
		},
		Restore: func(path string, extra map[string]any) (map[string]any, error) {
			return run("restore", clonetest.With(map[string]any{"path": path, "confirm": tokRestore}, extra))
		},
		Program: func(bk string) error {
			_, err := run("program", map[string]any{"address": "0x6000", "data": "01020304", "confirm": tokProgram, "backup": bk})
			return err
		},
		Flash: func() []byte { return sim.CC26Flash() },
		ID:    func(last byte) { copy(ieee, []byte{last, 2, 3, 4, 5, 6, 7, 8}) },
		Blank: func() { copy(ieee, bytes.Repeat([]byte{0xFF}, 8)) },
	}, func() {})
}
