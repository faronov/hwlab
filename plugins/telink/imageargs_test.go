package telinkplugin

import (
	"testing"

	"github.com/faronov/hwlab/internal/progarg/argtest"
)

func TestImageAndAddressContract(t *testing.T) {
	p, sim := armed(t)
	bk := haltAndBackup(t, p)
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) { return inv(t, p, F, "program", a) },
		Args:    withTB04(map[string]any{"backup": bk}),
		Image:   []byte{1, 2, 3, 4},
		Address: 0x10000,
		Flash:   func() []byte { return sim.Flash() },
		Writes:  func() int { return len(sim.FlashOps) },
		Restore: func(a map[string]any) (map[string]any, error) {
			a = argtest.With(map[string]any{"path": bk, "layout": "tb04-512k"}, a)
			return inv(t, p, F, "restore", a)
		},
	})
}
