//go:build jn516x_readonly

package main

import (
	"errors"
	"io"

	"github.com/faronov/hwlab/plugins/jn516x/jntool"
)

// readOnly: this build has no restore or flash, nor any other command that
// writes to the chip (info, backup, verify and check only).
const readOnly = true

type flashFlags struct {
	backup, board      string
	sha256             string
	retry              bool
	noBackup, anyImage bool
	noProbe            bool
}

type flashPlan struct{}

func (*flashFlags) plan(string, bool) (*flashPlan, error) {
	return nil, errors.New("this is the read-only build: it has no flash")
}

func restore(*jntool.Session, *jntool.Backup, string, bool, io.Writer) error {
	return errors.New("this is the read-only build: it has no restore")
}

func flash(*jntool.Session, *flashPlan, io.Writer) error {
	return errors.New("this is the read-only build: it has no flash")
}

func probe(string, io.Writer) error { return nil }
