package tibslplugin

import (
	"bytes"
	"context"
	"testing"

	"github.com/faronov/hwlab/internal/flashbackup/clonetest"
	"github.com/faronov/hwlab/internal/progarg/argtest"
	"github.com/faronov/hwlab/plugins/tibsl/bsl"
)

func TestImageAndAddressContract(t *testing.T) {
	s := wiredSim()
	p := newPlugin(t, Entry{ID: "dut", Sim: s, Entry: bsl.EntryDTRRTS})
	bk := backupOf(t, p, "dut")
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) {
			return call(t, p, "dut", "FlashProgramming.program", a)
		},
		Args: map[string]any{"confirm": tokProgram, "backup": bk},
		EraseAll: func(a map[string]any) error {
			a["mode"], a["confirm"], a["backup"] = "bank", tokBankErase, bk
			_, err := call(t, p, "dut", "FlashProgramming.erase", a)
			return err
		},
		Image:   []byte{1, 2, 3, 4},
		Address: 0x2000,
		Flash:   func() []byte { return s.Flash },
		Writes:  func() int { return len(s.Erased) + s.Commands[bsl.CmdSendData] },
		Restore: func(a map[string]any) (map[string]any, error) {
			a = argtest.With(map[string]any{"path": bk, "confirm": tokRestore}, a)
			return call(t, p, "dut", "FlashProgramming.restore", a)
		},
		Default: true,
	})
}

func TestRestoreOnlyIntoTheSameChip(t *testing.T) {
	s := wiredSim()
	e := Entry{ID: "dut", Sim: s, Entry: bsl.EntryDTRRTS}
	p := newPlugin(t, e)
	ieee := s.FCFG[bsl.RegMAC154-bsl.FCFG1Base:][:8]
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
			_, err := run("program", map[string]any{"address": "0x2000", "data": "01020304", "confirm": tokProgram, "backup": bk})
			return err
		},
		Flash: func() []byte { return s.Flash },
		ID:    func(last byte) { copy(ieee, []byte{last, 2, 3, 4, 5, 6, 7, 8}) },
		Blank: func() { copy(ieee, bytes.Repeat([]byte{0xFF}, 8)) },
	}, func() {
		_ = p.CloseDevice(context.Background(), "dut")
		if err := p.OpenDevice(context.Background(), "dut", nil); err != nil {
			t.Fatal(err)
		}
	})
}
