package jlink

import (
	"context"
	"strings"

	"bytes"
	"github.com/faronov/hwlab/internal/flashbackup"
	"github.com/faronov/hwlab/internal/flashbackup/clonetest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"os"
	"path/filepath"
	"testing"

	"github.com/faronov/hwlab/internal/progarg/argtest"
)

func TestImageAndAddressContract(t *testing.T) {
	p, _, sim := efrPlugin(t, "allow_flash", "allow_erase", "allow_chip_erase")
	bk := backupOf(t, p)
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) {
			return invoke(t, p, "FlashProgramming", "program", a)
		},
		Args: map[string]any{"confirm": tokProgram, "backup": bk, "reset": "none"},
		EraseAll: func(a map[string]any) error {
			a["mode"], a["confirm"], a["backup"] = "chip", tokEraseChip, bk
			_, err := invoke(t, p, "FlashProgramming", "erase", a)
			return err
		},
		Image:   []byte{1, 2, 3, 4},
		Address: 0xF0000,
		Flash:   func() []byte { return sim.main },
		Writes:  func() int { return len(sim.loads) + len(sim.erases) },
		Restore: func(a map[string]any) (map[string]any, error) {
			a = argtest.With(map[string]any{"path": bk, "confirm": tokRestore}, a)
			return invoke(t, p, "FlashProgramming", "restore", a)
		},
		HEX: true,
	})
}

func TestRestoreIntoAnotherChip(t *testing.T) {
	p, _, sim := efrPlugin(t, "allow_flash", "allow_erase", "allow_chip_erase")
	img := filepath.Join(t.TempDir(), "i.bin")
	if err := os.WriteFile(img, []byte{1, 2, 3, 4}, 0o600); err != nil {
		t.Fatal(err)
	}
	clonetest.Run(t, clonetest.Plugin{
		Backup: func(dir string) (string, error) {
			m, err := invoke(t, p, "FlashProgramming", "backup", map[string]any{"dir": dir})
			path, _ := m["path"].(string)
			return path, err
		},
		Restore: func(path string, extra map[string]any) (map[string]any, error) {
			return invoke(t, p, "FlashProgramming", "restore", clonetest.With(map[string]any{"path": path, "confirm": tokRestore}, extra))
		},
		Program: func(bk string) error {
			_, err := invoke(t, p, "FlashProgramming", "program", map[string]any{"path": img, "address": "0xF0000", "confirm": tokProgram, "backup": bk})
			return err
		},
		Flash:   func() []byte { return sim.main },
		Flip:    func(off int) { sim.main[off] ^= 0xFF },
		ID:      func(last byte) { sim.uid = [8]byte{7: last} },
		Blank:   func() { copy(sim.uid[:], bytes.Repeat([]byte{0xFF}, 8)) },
		Corrupt: func(on bool) { sim.corrupt = on },
	})
}

// The confirmation belongs to the call: one in the configuration of the device
// would confirm every later restore.
func TestCloneIsNotConfirmedByTheConfiguration(t *testing.T) {
	p, f, sim := efrPlugin(t, "allow_flash", "allow_erase")
	bk := backupOf(t, p)
	if err := p.OpenDevice(context.Background(), "683123456", map[string]any{"target": efrTarget, "allow_flash": true, "allow_erase": true, "confirm": tokRestore, "confirm_clone": flashbackup.CloneToken}); err != nil {
		t.Fatal(err)
	}
	sim.uid[0]++
	n := len(f.runs)
	if _, err := invoke(t, p, "FlashProgramming", "restore", map[string]any{"path": bk, "confirm": tokRestore}); status.Code(err) != codes.FailedPrecondition || writes(f, n) {
		t.Fatalf("restore: %v", err)
	}
	if _, err := invoke(t, p, "FlashProgramming", "restore", map[string]any{"path": bk}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("restore without a token: %v", err)
	}
}

// The commander cannot stop on a changed board. It is noticed after the write,
// and both images are kept.
func TestABoardSwappedBetweenTheSessionsIsReported(t *testing.T) {
	t.Setenv("HWLAB_HOME", t.TempDir())
	p, _, sim := efrPlugin(t, "allow_flash", "allow_erase")
	donor := backupOf(t, p)
	img := filepath.Join(t.TempDir(), "i.bin")
	if err := os.WriteFile(img, []byte{1, 2, 3, 4}, 0o600); err != nil {
		t.Fatal(err)
	}
	sim.onWrite = func() { sim.uid[1]++ }
	_, err := invoke(t, p, "FlashProgramming", "program", map[string]any{"path": img, "address": "0xF0000", "confirm": tokProgram, "backup": donor})
	if status.Code(err) != codes.DataLoss || !strings.Contains(err.Error(), "changed in between") {
		t.Fatalf("program: %v", err)
	}
	first := bytes.Clone(sim.main)
	var second []byte
	sim.onWrite = func() {
		sim.uid[1]++
		sim.main[0x100] ^= 0xFF
		second = bytes.Clone(sim.main)
	}
	_, err = invoke(t, p, "FlashProgramming", "restore", map[string]any{"path": donor, "confirm": tokRestore, "confirm_clone": flashbackup.CloneToken})
	if status.Code(err) != codes.DataLoss {
		t.Fatalf("restore: %v", err)
	}
	var kept [][]byte
	for _, w := range strings.Fields(err.Error()) {
		if b, _, err := loadBackup(strings.TrimRight(w, ".,")); err == nil {
			kept = append(kept, b)
		}
	}
	if len(kept) != 3 || !bytes.Equal(kept[1], second) || !bytes.Equal(kept[2], first) {
		t.Fatalf("%d backups named, want the donor, the swapped board and the first one: %v", len(kept), err)
	}
}

func TestUniqueIDRegisters(t *testing.T) {
	for dev, addr := range map[string]uint64{"EFR32MG1PxxxF256": 0x0FE081F0, "EFR32MG12PxxxF1024": 0x0FE081F0, "EFR32MG21AxxxF1024": 0x0FE08048, "nRF51822_xxAA": 0x10000060,
		"nRF52840_xxAA": 0x10000060, "nRF5340_xxAA_APP": 0x00FF0204, "nRF5340_xxAA_NET": 0, "STM32F103C8": 0x1FFFF7E8, "STM32WB55RG": 0x1FFF7580, "EFR32MG24BxxxF1536": 0x0FE08048, "MGM240PxxxF1536": 0x0FE08048, "EFR32MG26BxxxF3200": 0} {
		_, uid := (&geom{t: Target{Device: dev}}).chip()
		if addr == 0 && len(uid) != 0 || addr != 0 && (len(uid) != 1 || uid[0].addr != addr) {
			t.Errorf("%s: %v, want 0x%X", dev, uid, addr)
		}
	}
	// As Simplicity Commander and the label print it.
	if id := (&geom{t: Target{Device: "EFR32MG24BxxxF1536"}}).uid([]byte{8, 7, 6, 0xFE, 0xFF, 3, 2, 1}); id != "010203fffe060708" {
		t.Errorf("EUI64 %s", id)
	}
}
