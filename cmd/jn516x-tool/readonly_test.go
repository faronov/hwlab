//go:build jn516x_readonly

package main

import (
	"bytes"
	"path/filepath"
	"testing"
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
