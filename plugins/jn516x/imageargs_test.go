package jn516xplugin

import (
	"context"
	"encoding/binary"
	"testing"

	"google.golang.org/grpc/codes"

	"github.com/faronov/hwlab/internal/flashbackup/clonetest"
	"github.com/faronov/hwlab/internal/progarg/argtest"
	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
)

func TestImageAndAddressContract(t *testing.T) {
	s, e := wiredSim()
	p := newPlugin(t, e)
	bk := must(t, p, "dut", "FlashProgramming.backup", map[string]any{"dir": t.TempDir()})["path"]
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
		Image:   jnbl.SimImage(0x40)[4:],
		Address: 0x48000,
		Flash:   func() []byte { return s.Flash },
		Writes:  func() int { return len(s.SectorErases) + s.ChipErases + s.Commands[jnbl.MsgFlashProgram] },
		Restore: func(a map[string]any) (map[string]any, error) {
			a = argtest.With(map[string]any{"path": bk, "confirm": tokRestore}, a)
			return call(t, p, "dut", "FlashProgramming.restore", a)
		},
		Default: true,
	})
}

// Read protection hides which of the three JN5168-family parts is there: the
// JN5164 used to be erased and written as a 256 KiB JN5168.
func TestBlindProgramRefusesAnAmbiguousVariant(t *testing.T) {
	s, e := wiredSim()
	s.ChipIDVal, s.IndexProtected = 0x10408686, true
	p := newPlugin(t, e)
	img := jnbl.SimImage(0x9000)
	binary.BigEndian.PutUint32(img, 0x07030008) // the assumed JN5168
	_, err := call(t, p, "dut", "FlashProgramming.program", map[string]any{"path": writeFile(t, img), "write_only": true, "erase": "chip",
		"confirm": tokProgram, "confirm_config": tokBlind})
	wantCode(t, err, codes.FailedPrecondition, "JN5164")
	if s.ChipErases != 0 {
		t.Fatal("erased")
	}
}

// An application is checked against its own header before the first erase, on
// the blind path (nothing could be restored) and on the normal one.
func TestProgramRefusesAnIncompleteApplication(t *testing.T) {
	s, e := wiredSim()
	p := newPlugin(t, e)
	bk := must(t, p, "dut", "FlashProgramming.backup", map[string]any{"dir": t.TempDir()})["path"]
	img := jnbl.SimImage(0x9000)
	img[100] ^= 1
	args := func(b []byte) map[string]any {
		return map[string]any{"path": writeFile(t, b), "confirm": tokProgram, "backup": bk}
	}
	_, err := call(t, p, "dut", "FlashProgramming.program", args(img[:0x5000]))
	wantCode(t, err, codes.InvalidArgument, "incomplete")
	_, err = call(t, p, "dut", "FlashProgramming.program", args(img[4:0x5000]))
	wantCode(t, err, codes.InvalidArgument, "format=raw")
	if len(s.SectorErases) != 0 {
		t.Fatal("erased")
	}
	// raw=true and format=raw are the same.
	for k, v := range map[string]any{"raw": true, "format": "raw"} {
		a := args(img[4:0x5000])
		a[k], a["dry_run"] = v, true
		must(t, p, "dut", "FlashProgramming.program", a)
	}
	// A dump may go on after the application.
	must(t, p, "dut", "FlashProgramming.program", args(append(append([]byte(nil), img[4:]...), 1, 2, 3)))

	s, e = wiredSim()
	s.IndexProtected = true
	p = newPlugin(t, e)
	_, err = call(t, p, "dut", "FlashProgramming.program", map[string]any{"path": writeFile(t, img[:0x5000]), "write_only": true, "erase": "chip",
		"confirm": tokProgram, "confirm_config": tokBlind})
	wantCode(t, err, codes.InvalidArgument, "incomplete")
	if s.ChipErases != 0 {
		t.Fatal("erased")
	}
}

func TestRestoreOnlyIntoTheSameChip(t *testing.T) {
	s, e := wiredSim()
	p := newPlugin(t, e)
	mac := s.Index[jnbl.AddrFactoryMAC-jnbl.IndexSectorBase:][:8]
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
			_, err := run("program", map[string]any{"address": "0x48000", "data": "01020304", "format": "raw", "confirm": tokProgram, "backup": bk})
			return err
		},
		Flash: func() []byte { return s.Flash },
		ID:    func(last byte) { copy(mac, []byte{0, 0x15, 0x8D, 0, 0, 0, 0, last}) },
		Blank: func() { copy(mac, make([]byte, 8)) },
	}, func() {
		_ = p.CloseDevice(context.Background(), "dut")
		if err := p.OpenDevice(context.Background(), "dut", nil); err != nil {
			t.Fatal(err)
		}
	})
}
