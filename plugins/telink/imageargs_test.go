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
		Writes:  func() int { return len(sim.FlashOps) },
	})
}
