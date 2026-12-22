//go:build !jn516x_readonly

package main

import (
	"fmt"
	"io"

	"github.com/faronov/hwlab/plugins/jn516x/jntool"
)

// readOnly is set in the read-only build (tag jn516x_readonly), which has no
// restore compiled in.
const readOnly = false

func restore(s *jntool.Session, bk *jntool.Backup, confirm string, noEEP bool, stdout io.Writer) error {
	if err := s.Restore(bk, jntool.RestoreOptions{Confirm: confirm, NoEEPROM: noEEP}); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "restored %s onto the %s (factory MAC %s): flash%s read back equal\n", bk.Path, s.Chip.Name, bk.M.FactoryMAC,
		map[bool]string{true: " and EEPROM", false: ""}[bk.EEPROM != nil && !noEEP])
	return nil
}
