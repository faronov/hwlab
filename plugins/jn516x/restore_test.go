package jn516xplugin

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc/codes"

	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
)

func restoreRig(t *testing.T) (*jnbl.Sim, *Plugin, map[string]any) {
	t.Helper()
	s, e := wiredSim()
	p := newPlugin(t, e)
	installExtension(t)
	bk := must(t, p, "dut", "FlashProgramming.backup", map[string]any{"dir": t.TempDir()})
	if bk["eeprom_included"] != true {
		t.Fatalf("%v", bk)
	}
	return s, p, map[string]any{"path": bk["path"], "confirm": tokRestore, "include_eeprom": true, "confirm_config": tokRestoreEEPROM}
}

func with(a map[string]any, k string, v any) map[string]any {
	out := map[string]any{k: v}
	for k, v := range a {
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}
	return out
}

// A host without NXP's extension used to replace the application and only
// then find that it could not restore the network next to it.
func TestRestoreChecksTheEEPROMBeforeTheFirstErase(t *testing.T) {
	s, p, args := restoreRig(t)
	s.Flash[0x48000] ^= 0xFF
	before := append([]byte(nil), s.Flash...)
	ents, err := filepath.Glob(filepath.Join(ExtensionDir(), "*.bin"))
	if err != nil || len(ents) == 0 {
		t.Fatal(ents, err)
	}
	for _, f := range ents {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []map[string]any{args, with(args, "dry_run", true), with(args, "erase", "chip")} {
		_, err := call(t, p, "dut", "FlashProgramming.restore", a)
		wantCode(t, err, codes.FailedPrecondition, "extension")
	}
	if len(s.SectorErases)+s.ChipErases != 0 || !bytes.Equal(s.Flash, before) {
		t.Fatal("the flash was changed")
	}
}

// The boot header goes last, after the EEPROM: a failure in between leaves a
// chip that starts its bootloader, not an application over a foreign network.
func TestRestoreWritesTheBootHeaderLast(t *testing.T) {
	for _, erase := range []string{"sectors", "chip"} {
		s, p, args := restoreRig(t)
		s.SectorEraseUnsupported = erase == "chip"
		args = with(args, "erase", erase)
		flash, eeprom := append([]byte(nil), s.Flash...), append([]byte(nil), s.EEPROM...)
		s.Flash[0x48000] ^= 0xFF
		s.EEPROM[0] ^= 0xFF
		s.EEPROMWriteFails = true
		if _, err := call(t, p, "dut", "FlashProgramming.restore", args); err == nil {
			t.Fatalf("%s: a failed EEPROM write was not reported", erase)
		}
		if !jnbl.Blank(s.Flash[:jnbl.SectorBytes]) {
			t.Fatalf("%s: the application can start although the EEPROM was not restored", erase)
		}
		s.EEPROMWriteFails = false
		r := must(t, p, "dut", "FlashProgramming.restore", args)
		if r["flash_matches_backup"] != true || r["eeprom_matches_backup"] != true || !bytes.Equal(s.Flash, flash) || !bytes.Equal(s.EEPROM, eeprom) {
			t.Fatalf("%s: %v", erase, r)
		}
	}
}
