package bflbplugin

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/progarg/argtest"
)

func TestImageAndAddressContract(t *testing.T) {
	p, sim := newPlugin(t)
	t.Setenv("HWLAB_HOME", t.TempDir())
	bk := mustInv(t, p, "FlashProgramming", "backup", nil)["path"]
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) {
			return inv(t, p, "FlashProgramming", "program", a)
		},
		Args:    map[string]any{"backup": bk},
		Image:   []byte{1, 2, 3, 4},
		Address: 0x10000,
		Flash:   func() []byte { return sim.Flash },
		Writes:  func() int { return sim.Erases + sim.Writes },
		Restore: func(a map[string]any) (map[string]any, error) {
			a = argtest.With(map[string]any{"path": bk}, a)
			return inv(t, p, "FlashProgramming", "restore", a)
		},
	})
}

func TestProgramRefusesAnUnbootableImageAtZero(t *testing.T) {
	p, sim := newPlugin(t)
	t.Setenv("HWLAB_HOME", t.TempDir())
	args := map[string]any{"address": 0, "data": "01020304", "backup": mustInv(t, p, "FlashProgramming", "backup", nil)["path"]}
	if _, err := inv(t, p, "FlashProgramming", "program", args); status.Code(err) != codes.InvalidArgument || sim.Flash[0] != 0xFF {
		t.Fatalf("no BFNP header at 0: %v", err)
	}
	args["raw"] = true
	if r := mustInv(t, p, "FlashProgramming", "program", args); r["warning"] == nil || sim.Flash[0] != 1 {
		t.Fatalf("%v", r)
	}
}
