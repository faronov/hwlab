package ccdebugger

import (
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc/codes"

	"github.com/faronov/hwlab/internal/progarg/argtest"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

func TestImageAndAddressContract(t *testing.T) {
	p := attached(t, flashCfg())
	wrote := 0
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) {
			r, err := invoke(t, p, pluginv1.CapFlashProgramming, "program", "90000003", a)
			if err == nil {
				wrote++
			}
			return r, err
		},
		Args:    map[string]any{"confirm": "program-flash"},
		Image:   []byte{1, 2, 3, 4},
		Address: 0x1000,
		Writes:  func() int { return wrote },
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
		{"path": bin, "base": "0x1000"}, {"path": bin, "address": "0x0"}, {"path": bin, "mode": "preserve-device-config"},
		{"path": write("a.ihex", argtest.Containers()["Intel HEX"])}, {"path": write("elf.bin", argtest.Containers()["ELF"])},
		{"path": write("bad.hex", []byte{1, 2, 3, 4})},
	} {
		_, err := invoke(t, p, pluginv1.CapFlashProgramming, "program", "90000003", a)
		wantCode(t, err, codes.InvalidArgument)
	}
	if len(ft.runs) != 0 {
		t.Fatalf("cc-tool was started: %v", ft.runs)
	}
}
