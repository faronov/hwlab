//go:build !linux

package scpi

import "os"

func lockUSBTMC(*os.File) error { return nil }
