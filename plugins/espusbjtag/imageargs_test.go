package espusbjtag

import (
	"bytes"
	"os"
	"path/filepath"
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
