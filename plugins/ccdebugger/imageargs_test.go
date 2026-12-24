package ccdebugger

import (
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc/codes"

	"github.com/faronov/hwlab/internal/progarg/argtest"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/plugins/ccdebugger/native"
)

func TestImageAndAddressContract(t *testing.T) {
	p, o := nativePlugin(t, &fakeTool{err: os.ErrNotExist})
	openWith(t, p, flashCfg())
	call(t, p, pluginv1.CapDebugProbe, "attach", nil)
	call(t, p, pluginv1.CapDebugProbe, "enable_dma", nil)
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) {
			return invoke(t, p, pluginv1.CapFlashProgramming, "program", "90000003", a)
		},
		Args:    map[string]any{"confirm": "program-flash"},
		Image:   []byte{1, 2, 3, 4},
		Address: 0x1000,
		Flash:   func() []byte { b, _ := native.SimulatorFlash(o.last.Transport); return b },
		Writes:  func() int { _, n := native.SimulatorFlash(o.last.Transport); return n },
		EraseAll: func(a map[string]any) error {
			a["confirm"] = "erase-entire-chip"
			_, err := invoke(t, p, pluginv1.CapFlashProgramming, "erase", "90000003", a)
			return err
		},
		HEX:     true,
		Default: true,
	})
}

// cc-tool goes by the file name, writes raw bytes at 0 and erases the whole
// chip first: what it would misplace never reaches it.
func TestToolBackendRefusesWhatItWouldMisplace(t *testing.T) {
	ft := &fakeTool{}
	p := NewWith(sysfsWith(t, ccDebugger), ft)
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return f
	}
	bin := write("a.bin", []byte{1, 2, 3, 4})
	for _, a := range []map[string]any{
		{"path": bin, "base": "0x1000"}, {"path": bin, "address": "0x0"}, {"path": bin, "mode": "preserve-device-config"}, {"path": bin, "dry_run": true}, {"path": bin, "chip_erase": false},
		{"path": write("a.ihex", argtest.Containers([]byte{1, 2, 3, 4})["Intel HEX"])}, {"path": write("elf.bin", argtest.Containers([]byte{1, 2, 3, 4})["ELF"])},
		{"path": write("bad.hex", []byte{1, 2, 3, 4})}, {"path": write("good.hex", argtest.Containers(nil)["Intel HEX"]), "raw": true},
	} {
		_, err := invoke(t, p, pluginv1.CapFlashProgramming, "program", "90000003", a)
		wantCode(t, err, codes.InvalidArgument)
	}
	for _, k := range []string{"address", "pages", "first_page", "count", "length", "dry_run"} {
		_, err := invoke(t, p, pluginv1.CapFlashProgramming, "erase", "90000003", map[string]any{k: 1.0})
		wantCode(t, err, codes.InvalidArgument)
	}
	if len(ft.runs) != 0 {
		t.Fatalf("cc-tool was started: %v", ft.runs)
	}
}
