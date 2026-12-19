//go:build !linux

package scpi

import "os"

func lockUSBTMC(*os.File) error { return nil }

func abortUSBTMCBulkIn(*os.File) error { return nil }

func clearUSBTMC(*os.File) error { return nil }

func recoverUSBTMC(*os.File) error { return nil }
