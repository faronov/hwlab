//go:build linux

package scpi

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// lockUSBTMC takes an exclusive, non-blocking advisory lock on the usbtmc
// device node. The usbtmc driver allows several opens of one device, so
// without this a second process could interleave commands with an active
// session. The lock is released when the file is closed.
func lockUSBTMC(f *os.File) error {
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return errors.New("device is in use by another process")
		}
		return err
	}
	return nil
}
