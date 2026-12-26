package jlink

import (
	"context"
	"errors"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/plugins/jlinknative/jlerr"
	"github.com/faronov/hwlab/plugins/jlinknative/protocol"
	jusb "github.com/faronov/hwlab/plugins/jlinknative/usb"
)

// bootloaderPID is what a probe in its boot loader enumerates as, with a
// single vendor interface. Older J-Links use the same id in normal operation.
const bootloaderPID = 0x0101

const bootloaderAdvice = "unplug the probe, power it off, and plug it in again without holding its IF BOOT/RESET button"

// maybeBootloader finds the probe with this serial if it looks like one in its
// boot loader. Nothing is opened.
func maybeBootloader(root, serial string) (jusb.Info, bool) {
	i, err := jusb.Find(jusb.Scan(root), serial)
	return i, err == nil && i.Device.PID == bootloaderPID && len(i.Device.Interfaces) == 1
}

// firmwareName asks the probe for the name of the firmware it runs, the only
// thing that tells a boot loader from an old J-Link. It changes nothing.
func firmwareName(ctx context.Context, i jusb.Info) (protocol.VersionInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := jusb.Open(i)
	if err != nil {
		return protocol.VersionInfo{}, err
	}
	v, err := protocol.New(c).Version(ctx)
	return v, errors.Join(err, c.Close())
}

// checkBootloader refuses a probe in its boot loader before SEGGER's software
// sees it: a memory read of such a probe was seen to start a firmware update,
// and nothing documented says that DisableAutoUpdateFW prevents it there.
func (p *Plugin) checkBootloader(ctx context.Context, id string) error {
	serial := NormalizeSerial(id)
	p.mu.Lock()
	held := p.rttHeld[serial]
	p.mu.Unlock()
	if held || p.firmware == nil {
		return nil
	}
	i, maybe := maybeBootloader(p.usbRoot, serial)
	if !maybe {
		return nil
	}
	v, err := p.firmware(ctx, i)
	switch {
	case v.Bootloader:
		return status.Errorf(codes.FailedPrecondition, "J-Link %s is in its boot loader (USB 1366:0101, firmware %q): it cannot debug, and SEGGER's software may write a firmware to it, so it was not started: %s", serial, v.Raw, bootloaderAdvice)
	case v.Raw != "", jlerr.Is(err, jlerr.ProbeBusy):
		return nil // an old J-Link, or another J-Link program is using it
	default:
		return status.Errorf(codes.FailedPrecondition, "J-Link %s (USB 1366:0101) did not say which firmware it runs: %v. It may be in its boot loader, and SEGGER's software may then write a firmware to it, so it was not started: %s", serial, err, bootloaderAdvice)
	}
}

// updateStarted reports output of a Commander that went for the firmware of
// the probe, where checkBootloader could not see it coming.
func updateStarted(id, out string) error {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(strings.ToLower(line), "updating firmware") {
			return status.Errorf(codes.FailedPrecondition, "J-Link: SEGGER's software started to write the firmware of probe %s, which may have been in its boot loader (%s). If the probe does not work now: %s", NormalizeSerial(id), strings.TrimSpace(line), bootloaderAdvice)
		}
	}
	return nil
}
