package tibslplugin

import (
	"testing"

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
