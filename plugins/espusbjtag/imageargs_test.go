package espusbjtag

import (
	"bytes"
	"encoding/json"
	"github.com/faronov/hwlab/internal/flashbackup"
	"github.com/faronov/hwlab/internal/flashbackup/clonetest"
	"google.golang.org/grpc/status"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"

	"github.com/faronov/hwlab/internal/progarg/argtest"
	"github.com/faronov/hwlab/plugins/espusbjtag/esp"
)

func TestImageAndAddressContract(t *testing.T) {
	f := newFlash(t)
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) { return f.call("FlashProgramming", "program", a) },
		Args:    map[string]any{"confirm": tokProgram, "backup": f.backup, "reset": "none"},
		Image:   appImage(0x11),
		Address: 0x20000,
		Flash:   func() []byte { return f.fl.Mem },
		Writes:  func() int { return f.fl.Erases + f.fl.Programs },
		Restore: func(a map[string]any) (map[string]any, error) {
			a = argtest.With(map[string]any{"path": f.backup, "confirm": tokRestore, "confirm_protected": tokProtected, "reset": "none"}, a)
			return f.call("FlashProgramming", "restore", a)
		},
	})
}

// The driver sends 24-bit addresses: 0x1000000 would be the bootloader. A
// larger flash may be identified and read below 16 MiB, not backed up (the
// upper half would repeat the lower and look verified) nor changed.
func TestFlashAbove16MiBIsRefused(t *testing.T) {
	sc, fl := SimConfigFlash()
	fl.Mem = bytes.Repeat([]byte{0xFF}, 32<<20)
	fl.ID[2] = 25
	r := newOpsSim(t, map[string]any{"allow_reset": true, "allow_flash": true, "allow_erase": true, "allow_chip_erase": true}, sc, fl)
	copy(fl.Mem, []byte{1, 2, 3, 4})
	m := r.must(t, "FlashProgramming", "info", nil)
	if m["flash"].(map[string]any)["size_bytes"] != float64(32<<20) {
		t.Fatalf("%v", m["flash"])
	}
	if m := r.must(t, "FlashProgramming", "read", map[string]any{"address": 0.0, "length": 4.0}); m["hex"] != "01020304" {
		t.Fatalf("%v", m)
	}
	dir := t.TempDir()
	img := filepath.Join(dir, "app.bin")
	if err := os.WriteFile(img, appImage(1), 0o600); err != nil {
		t.Fatal(err)
	}
	const why = "4-byte addressing"
	r.fail(t, codes.Unimplemented, why, "FlashProgramming", "read", map[string]any{"address": float64(16 << 20), "length": 4.0})
	r.fail(t, codes.Unimplemented, why, "FlashProgramming", "read", map[string]any{"address": float64(16<<20 - 2), "length": 4.0})
	r.fail(t, codes.Unimplemented, why, "FlashProgramming", "backup", map[string]any{"dir": dir})
	for _, addr := range []float64{0x20000, 16<<20 + 0x20000} {
		r.fail(t, codes.Unimplemented, why, "FlashProgramming", "program", map[string]any{"path": img, "address": addr, "confirm": tokProgram, "backup": "x", "reset": "none"})
	}
	r.fail(t, codes.Unimplemented, why, "FlashProgramming", "erase", map[string]any{"mode": "chip", "confirm": tokEraseChip, "backup": "x"})
	// An id this driver cannot read a size from is no smaller risk.
	fl.ID[2] = 0
	for m, a := range map[string]map[string]any{"program": {"path": img, "address": 131072.0, "confirm": tokProgram}, "erase": {"mode": "region", "address": 131072.0, "length": 4096.0, "confirm": tokEraseReg}} {
		a["backup"] = "x"
		if _, err := r.call("FlashProgramming", m, a); err == nil {
			t.Fatalf("%s on a flash of unknown size", m)
		}
	}
	if new(esp.Flash).Reachable() == nil {
		t.Fatal("a flash that was never identified is not reachable")
	}
	if fl.Erases+fl.Programs != 0 {
		t.Fatal("a refused call changed the flash")
	}
}

func TestEraseRefusesARangeItWouldIgnore(t *testing.T) {
	f := newOps(t, allow)
	f.fail(t, codes.InvalidArgument, "ignore address", "FlashProgramming", "erase", map[string]any{"mode": "chip", "address": 0.0, "length": 4096.0, "confirm": tokEraseChip, "backup": "x"})
	f.fail(t, codes.InvalidArgument, "ignore length", "FlashProgramming", "erase", map[string]any{"mode": "app", "partition": "app0", "length": 4096.0, "confirm": tokEraseApp, "backup": "x"})
	f.fail(t, codes.InvalidArgument, "ignore partition", "FlashProgramming", "erase", map[string]any{"mode": "region", "partition": "app0", "address": 0.0, "length": 4096.0, "confirm": tokEraseReg, "backup": "x"})
}

func TestRestoreIntoAnotherChip(t *testing.T) {
	f := newFlash(t)
	img := f.image(t, "i.bin", appImage(0x11))
	clonetest.Run(t, clonetest.Plugin{
		Backup: func(dir string) (string, error) {
			m, err := f.call("FlashProgramming", "backup", map[string]any{"dir": dir})
			path, _ := m["path"].(string)
			return path, err
		},
		Restore: func(path string, extra map[string]any) (map[string]any, error) {
			return f.call("FlashProgramming", "restore", clonetest.With(map[string]any{"path": path, "confirm": tokRestore, "confirm_protected": tokProtected, "reset": "none"}, extra))
		},
		Program: func(bk string) error {
			_, err := f.call("FlashProgramming", "program", map[string]any{"path": img, "address": "0x20000", "confirm": tokProgram, "backup": bk, "reset": "none"})
			return err
		},
		Flash:   func() []byte { return f.fl.Mem },
		Flip:    func(off int) { f.fl.Mem[off] ^= 0xFF },
		ID:      func(last byte) { f.fl.MAC = uint64(last) },
		Blank:   func() { f.fl.MAC = ^uint64(0) },
		Corrupt: func(on bool) { f.fl.CorruptProgram = on },
	})
}

// The bootloader image tells the family of a backup of an earlier version.
func TestOldBackupOfAnotherFamilyIsRefused(t *testing.T) {
	t.Setenv("HWLAB_HOME", t.TempDir())
	for name, c := range map[string]struct {
		boot  func(mem []byte)
		wants string // in the refusal; empty: the token is enough
	}{
		"C5 bootloader": {func(mem []byte) {
			copy(mem[0x2000:], esp.BuildImage(esp.ChipIDESP32C5, 0x40800000, map[uint32][]byte{0x40800000: make([]byte, 64)}, []uint32{0x40800000}))
		}, "another chip type"},
		"no bootloader": {func([]byte) {}, ""},
	} {
		f := newFlash(t)
		for i := range f.fl.Mem[:0x8000] {
			f.fl.Mem[i] = 0xFF
		}
		c.boot(f.fl.Mem)
		bk := f.must(t, "FlashProgramming", "backup", map[string]any{"dir": t.TempDir()})["path"].(string)
		b, _ := os.ReadFile(bk + ".json")
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"identity", "regions", "key"} {
			delete(doc, k)
		}
		b, _ = json.Marshal(doc)
		if err := os.WriteFile(bk+".json", b, 0o600); err != nil {
			t.Fatal(err)
		}
		r, err := f.call("FlashProgramming", "restore", map[string]any{"path": bk, "confirm": tokRestore, "confirm_protected": tokProtected, "reset": "none", "confirm_clone": flashbackup.CloneToken})
		if c.wants != "" {
			if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), c.wants) {
				t.Errorf("%s: %v", name, err)
			}
		} else if err != nil || !strings.Contains(r["receiver_note"].(string), "family") {
			t.Errorf("%s: %v %v", name, r, err)
		}
	}
}
