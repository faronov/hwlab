//go:build unix

package plugin

import (
	"context"
	"syscall"
	"testing"
)

// A terminal sends Ctrl-C to its whole foreground process group. A plugin in
// that group would shut down in the middle of a flash write.
func TestPluginDoesNotGetTheTerminalsCtrlC(t *testing.T) {
	b, err := newManager(t).Get(context.Background(), "fake")
	if err != nil {
		t.Fatal(err)
	}
	pid := b.(*process).cmd.Process.Pid
	if g, err := syscall.Getpgid(pid); err != nil || g == syscall.Getpgrp() {
		t.Errorf("the plugin is in our process group %d (%v)", g, err)
	}
}
