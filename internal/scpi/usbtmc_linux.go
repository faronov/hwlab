//go:build linux

package scpi

import (
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// USBTMC ioctls from linux/usb/tmc.h: _IO(USBTMC_IOC_NR=91, nr).
const (
	usbtmcIoctlClear       = 0x5b02
	usbtmcIoctlAbortBulkIn = 0x5b04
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

// abortUSBTMCBulkIn asks the usbtmc driver to abort a bulk-IN transfer and
// clear any queued device data (USBTMC_IOCTL_ABORT_BULK_IN). It returns a
// non-nil error when the ioctl is not supported or the device did not answer.
func abortUSBTMCBulkIn(f *os.File) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), usbtmcIoctlAbortBulkIn, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

// clearUSBTMC asks the driver for USBTMC_IOCTL_CLEAR (INITIATE_CLEAR), which
// resets the device transfer state and clears both bulk endpoints.
func clearUSBTMC(f *os.File) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), usbtmcIoctlClear, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

// recoverUSBTMC clears a failed USBTMC transfer: try abort-bulk-in first (it
// may return ENOMSG when the device no longer has a matching tag), then
// USBTMC_IOCTL_CLEAR (INITIATE_CLEAR), which resets the device transfer state
// and drains the bulk endpoints. A successful CLEAR recovers the session.
func recoverUSBTMC(f *os.File) error {
	aerr := abortUSBTMCBulkIn(f)
	cerr := clearUSBTMC(f)
	if cerr != nil {
		if aerr != nil {
			return fmt.Errorf("abort bulk-in: %w; clear: %w", aerr, cerr)
		}
		return fmt.Errorf("clear: %w", cerr)
	}
	return nil
}

// sleepUSBTMC waits between chunk requests with nanosleep; Go's time.Sleep
// has a ~1 ms floor here, which is too coarse for the sub-millisecond gap.
func sleepUSBTMC(d time.Duration) {
	ts := unix.NsecToTimespec(int64(d))
	_ = unix.Nanosleep(&ts, nil)
}
