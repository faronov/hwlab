package stm32dfuplugin

import (
	"testing"

	"github.com/faronov/hwlab/internal/progarg/argtest"
	"github.com/faronov/hwlab/plugins/stm32dfu/sim"
)

func TestImageAndAddressContract(t *testing.T) {
	r, id, d := single(t, sim.Config{SFSA: 0xE1}, allowAll)
	argtest.Run(t, argtest.Programmer{
		Program: func(a map[string]any) (map[string]any, error) { return r.call(id, flash, "program", a) },
		Args:    map[string]any{"confirm": tokProgram, "backup": backup(t, r, id)},
		Image:   []byte{1, 2, 3, 4, 5, 6, 7, 8},
		Address: flashBase + 0x4000,
		Writes:  func() int { return d.Erases + d.Programs },
	})
}
