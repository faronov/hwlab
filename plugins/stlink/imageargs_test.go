package stlinkplugin

import (
	"errors"
	"github.com/faronov/hwlab/internal/cortexm"
	"github.com/faronov/hwlab/internal/flashbackup"
	"github.com/faronov/hwlab/internal/flashbackup/clonetest"
	"google.golang.org/grpc/codes"
	"os"
	"path/filepath"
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

func TestRestoreIntoAnotherChip(t *testing.T) {
	r, id, f := flashRig(t, allowAll)
	for i := range f.Flash {
		f.Flash[i] = byte(i * 7)
	}
	img := filepath.Join(t.TempDir(), "i.bin")
	if err := os.WriteFile(img, []byte{1, 2, 3, 4}, 0o600); err != nil {
		t.Fatal(err)
	}
	clonetest.Run(t, clonetest.Plugin{
		Backup: func(dir string) (string, error) {
			m, err := r.call(id, flash, "backup", map[string]any{"dir": dir})
			path, _ := m["path"].(string)
			return path, err
		},
		Restore: func(path string, extra map[string]any) (map[string]any, error) {
			return r.call(id, flash, "restore", clonetest.With(map[string]any{"path": path, "confirm": tokRestore, "reset": "none"}, extra))
		},
		Program: func(bk string) error {
			_, err := r.call(id, flash, "program", map[string]any{"path": img, "address": "0x08004000", "confirm": tokProgram, "backup": bk, "reset": "none"})
			return err
		},
		Flash: func() []byte { return f.Flash },
		Flip:  func(off int) { f.Flash[off] ^= 0xFF },
		ID:    func(last byte) { f.UID = [3]uint32{1, 2, uint32(last)} },
		Blank: func() { f.UID = [3]uint32{0xFFFFFFFF, 0xFFFFFFFF, 0xFFFFFFFF} },
		Unreadable: func(on bool) {
			f.FailAddr = map[uint32]error{}
			if on {
				f.FailAddr[0x1FFF7A14] = errors.New("bus fault")
			}
		},
		Corrupt: func(on bool) { f.CorruptProgram = on },
	})
}

// The firmware writes until it is halted: the backup before a clone holds what
// it wrote last, and a refused restore lets it run on.
func TestTheReceiverIsSavedHalted(t *testing.T) {
	t.Setenv("HWLAB_HOME", t.TempDir())
	r, id, f := flashRig(t, allowAll)
	donor := r.must(t, id, flash, "backup", map[string]any{"dir": t.TempDir()})["path"]
	f.UID[0]++
	args := map[string]any{"path": donor, "confirm": tokRestore, "reset": "none"}
	r.fail(t, codes.FailedPrecondition, "confirm_clone", id, flash, "restore", args)
	if st := r.must(t, id, dbg, "read_registers", nil); st["was_running"] != true {
		t.Fatalf("a refused restore left the core halted: %v", st)
	}
	f.Hooks = append([]cortexm.Hook{func(addr uint32, write bool, v uint32) (uint32, bool, error) {
		if write && addr == 0xE000EDF0 && v&2 != 0 && f.Programs == 0 {
			f.Flash[0x100] = 0x5A
		}
		return 0, false, nil
	}}, f.Hooks...)
	args["confirm_clone"] = flashbackup.CloneToken
	b, _, err := loadBackup(r.must(t, id, flash, "restore", args)["receiver_backup"].(string))
	if err != nil || b[0x100] != 0x5A {
		t.Fatalf("the last write of the firmware is not in the backup: %v", err)
	}
}
