//go:build jn516x_readonly

package main

import (
	"errors"
	"io"

	"github.com/faronov/hwlab/plugins/jn516x/jntool"
)

// readOnly: this build has no restore, nor any other command that writes
// to the chip (info, backup, verify and check only).
const readOnly = true

func restore(*jntool.Session, *jntool.Backup, string, bool, io.Writer) error {
	return errors.New("this is the read-only build: it has no restore")
}
