package main

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
	"github.com/faronov/hwlab/plugins/jn516x/jntool"
)

func init() {
	jntool.GPIOStep = time.Millisecond
	jntool.ExtensionStart = time.Millisecond
	jntool.ExtensionReturn = time.Millisecond
	jnbl.DrainQuiet = 5 * time.Millisecond
}

func code(err error) int {
	var ee *exitErr
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return ee.code
	}
	return 1
}

func TestCommandsOnTheSimulator(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bk")
	var out, errb bytes.Buffer
	sim := []string{"--port", "sim", "--extension", filepath.Join(dir, "none")}
	if err := run("info", sim, &out, &errb); err != nil || !strings.Contains(out.String(), "backup        possible") {
		t.Fatalf("info: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := run("backup", append([]string{dir}, sim...), &out, &errb); err != nil || !strings.Contains(out.String(), "EEPROM jn516x-eeprom-") {
		t.Fatalf("backup: %v\n%s%s", err, out.String(), errb.String())
	}
	if err := run("verify", append(sim, dir), &out, &errb); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := run("restore", append(sim, dir), &out, &errb); code(err) != 1 || !strings.Contains(err.Error(), "--confirm-restore") {
		t.Fatalf("restore without confirmation: %v", err)
	}
	if err := run("restore", append(sim, "--confirm-restore", "00:15:8D:00:01:02:03:04", dir), &out, &errb); err != nil {
		t.Fatalf("restore: %v", err)
	}
	crp := append(sim, "--sim-crp")
	if err := run("backup", append(crp, filepath.Join(dir, "crp")), &out, &errb); code(err) != 3 || !strings.Contains(err.Error(), "--allow-no-backup") {
		t.Fatalf("read protected: %v", err)
	}
	out.Reset()
	if err := run("backup", append(crp, "--allow-no-backup", filepath.Join(dir, "crp")), &out, &errb); err != nil || !strings.Contains(out.String(), "NO BACKUP") {
		t.Fatalf("allowed: %v\n%s", err, out.String())
	}
	if err := run("backup", []string{"--port", "sim"}, &out, &errb); code(err) != 2 {
		t.Fatalf("usage: %v", err)
	}
	if err := run("erase", nil, &out, &errb); code(err) != 2 {
		t.Fatalf("unknown command: %v", err)
	}
}
