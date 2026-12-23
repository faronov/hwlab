//go:build !unix

package plugin

import "os/exec"

func ownProcessGroup(*exec.Cmd) {}
