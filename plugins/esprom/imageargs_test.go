package espromplugin

import (
	"os"
	"testing"

	"github.com/faronov/hwlab/internal/flashbackup/clonetest"
	"github.com/faronov/hwlab/internal/progarg/argtest"
	"github.com/faronov/hwlab/plugins/esprom/rom"
)

func readAll(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestImageAndAddressContract(t *testing.T) {
	e, s := simEntry("dut", rom.ESP32, rom.EntryClassic, KindUART)
	p := newPlugin(t, e)
	open(t, p, "dut", map[string]any{"allow_flash": true, "allow_erase": true, "allow_chip_erase": true})
	bk := backupOf(t, p, "dut")
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) {
			return call(t, p, "dut", "FlashProgramming.program", a)
		},
		Args: map[string]any{"confirm": tokProgram, "backup": bk},
		EraseAll: func(a map[string]any) error {
			a["mode"], a["confirm"], a["backup"] = "chip", tokEraseChip, bk
			_, err := call(t, p, "dut", "FlashProgramming.erase", a)
			return err
		},
		Image:   readAll(t, appImage(t, rom.ESP32, "2.0.0")),
		Address: 0x110000,
		Flash:   func() []byte { return s.Flash },
		Writes:  func() int { return s.Commands[rom.CmdFlashBegin] + s.Commands[rom.CmdFlashData] + len(s.Erased) },
		Restore: func(a map[string]any) (map[string]any, error) {
			a = argtest.With(map[string]any{"path": bk, "confirm": tokRestore}, a)
			return call(t, p, "dut", "FlashProgramming.restore", a)
		},
	})
}

func TestRestoreOnlyIntoTheSameChip(t *testing.T) {
	e, s := simEntry("dut", rom.ESP32, rom.EntryClassic, KindUART)
	perms := map[string]any{"allow_flash": true, "allow_erase": true}
	p := newPlugin(t, e)
	open(t, p, "dut", perms)
	img := appImage(t, rom.ESP32, "2.0.0")
	run := func(method string, a map[string]any) (map[string]any, error) {
		return call(t, p, "dut", "FlashProgramming."+method, a)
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
			_, err := run("program", map[string]any{"address": "0x110000", "path": img, "confirm": tokProgram, "backup": bk})
			return err
		},
		Flash: func() []byte { return s.Flash },
		ID:    func(last byte) { s.Regs[rom.ESP32.EfuseBase+4] = 0x11111100 | uint32(last) },
		Blank: func() { s.Regs[rom.ESP32.EfuseBase+4] = 0xFFFFFFFF; s.Regs[rom.ESP32.EfuseBase+8] |= 0xFFFF },
	}, func() { p = newPlugin(t, e); open(t, p, "dut", perms) })
}
