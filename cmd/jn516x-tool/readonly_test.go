//go:build jn516x_readonly

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
	"github.com/faronov/hwlab/plugins/jn516x/jntool"
)

func TestTheReadOnlyBuildHasNoRestore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bk")
	var out, errb bytes.Buffer
	if err := run("backup", []string{"--port", "sim", dir}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	err := run("restore", []string{"--port", "sim", "--confirm-restore", "00:15:8D:00:01:02:03:04", dir}, &out, &errb)
	if code(err) != 2 {
		t.Fatalf("got %v", err)
	}
	err = run("flash", []string{"--port", "sim", "--no-backup", dir}, &out, &errb)
	if code(err) != 2 {
		t.Fatalf("flash: got %v", err)
	}
}

func TestTheReadOnlyBuildRunsOnlyTheKnownExtension(t *testing.T) {
	var sim *jnbl.Sim
	withSim(t, func(s *jnbl.Sim, _ *jntool.SimEntry) { sim = s })
	other := filepath.Join(t.TempDir(), "ext.bin")
	if err := os.WriteFile(other, jnbl.SimExtension(), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	err := run("backup", []string{"--port", "sim", "--extension", other, filepath.Join(t.TempDir(), "bk")}, &out, &errb)
	if err == nil || !strings.Contains(err.Error(), "3a703b62") || sim.Commands[jnbl.MsgRAMWrite] != 0 {
		t.Fatalf("got %v, RAM writes %d", err, sim.Commands[jnbl.MsgRAMWrite])
	}
	err = run("backup", []string{"--port", "sim", "--any-extension", "--extension", other, filepath.Join(t.TempDir(), "bk2")}, &out, &errb)
	if code(err) != 2 {
		t.Fatalf("--any-extension: got %v", err)
	}
}
