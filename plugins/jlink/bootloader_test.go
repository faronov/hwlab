package jlink

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/jlinknative/jlerr"
	"github.com/faronov/hwlab/plugins/jlinknative/protocol"
	jusb "github.com/faronov/hwlab/plugins/jlinknative/usb"
)

// usbTree is a USB tree with probe 683123456 as pid and its vendor interface,
// and a serial port next to it when vcom is set.
func usbTree(t *testing.T, pid string, vcom bool) string {
	t.Helper()
	root := t.TempDir()
	dev := filepath.Join(root, "bus", "usb", "devices", "1-2")
	files := map[string]string{
		"busnum": "1", "devnum": "5", "idVendor": "1366", "idProduct": pid, "serial": "000683123456",
		"1-2:1.0/bInterfaceNumber": "00", "1-2:1.0/bInterfaceClass": "ff",
		"1-2:1.0/ep_81/bEndpointAddress": "81", "1-2:1.0/ep_81/type": "Bulk", "1-2:1.0/ep_81/wMaxPacketSize": "0040",
		"1-2:1.0/ep_02/bEndpointAddress": "02", "1-2:1.0/ep_02/type": "Bulk", "1-2:1.0/ep_02/wMaxPacketSize": "0040",
	}
	if vcom {
		files["1-2:1.1/bInterfaceNumber"], files["1-2:1.1/bInterfaceClass"] = "01", "02"
	}
	for name, v := range files {
		f := filepath.Join(dev, name)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// SEGGER's software may write a firmware to a probe in its boot loader, so it
// must not be started at all.
func TestProbeInBootloaderIsRefusedBeforeTheCommander(t *testing.T) {
	btl := protocol.VersionInfo{Raw: "J-Link OB-nRF5340-NordicSemi compiled May 18 2021 BTL", Bootloader: true}
	old := protocol.VersionInfo{Raw: "J-Link ARM V8 compiled Nov 28 2014 13:44:46"}
	for _, c := range []struct {
		name  string
		pid   string
		vcom  bool
		fw    protocol.VersionInfo
		err   error
		asked bool
		want  string // of the error; empty = the call goes on
	}{
		{"boot loader", "0101", false, btl, nil, true, "is in its boot loader"},
		{"old J-Link with the same id", "0101", false, old, nil, true, ""},
		{"used by another J-Link program", "0101", false, protocol.VersionInfo{}, jlerr.New(jlerr.ProbeBusy, "open", errors.New("busy")), true, ""},
		{"no answer", "0101", false, protocol.VersionInfo{}, jlerr.New(jlerr.USBTimeout, "bulk in", errors.New("timeout")), true, "may be in its boot loader"},
		{"with a serial port", "0101", true, btl, nil, false, ""},
		{"another id", "1051", false, btl, nil, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeCmd{out: "Connecting to J-Link via USB...O.K.\nS/N: 683123456\nVTref=3.300V\n"}
			p := NewWith(t.TempDir(), f)
			asked := 0
			p.usbRoot, p.firmware = usbTree(t, c.pid, c.vcom), func(context.Context, jusb.Info) (protocol.VersionInfo, error) {
				asked++
				return c.fw, c.err
			}
			_, err := invokeOn(p, "683123456", "DebugProbe", "info", nil)
			if (asked > 0) != c.asked {
				t.Errorf("probe asked %d times", asked)
			}
			if c.want == "" {
				if err != nil || len(f.runs) != 1 {
					t.Fatalf("%v, %d runs", err, len(f.runs))
				}
				return
			}
			if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "without holding") || len(f.runs) != 0 {
				t.Fatalf("%v, %d runs", err, len(f.runs))
			}
			_, _, err = p.StartCapture(context.Background(), pluginsdk.CaptureRequest{DeviceID: "683123456", Clock: pluginsdk.NewClock(0),
				Config: map[string]any{"target": "NRF52840_XXAA"}}, pluginsdk.NewTestSink(4))
			if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), c.want) || len(f.started) != 0 || len(p.rttPorts) != 0 {
				t.Fatalf("capture: %v, %d started, ports %v", err, len(f.started), p.rttPorts)
			}
		})
	}
}

func TestFirmwareUpdateInTheOutputIsReported(t *testing.T) {
	f := &fakeCmd{out: "Connecting to J-Link via USB...Updating firmware:  J-Link OB-nRF5340-NordicSemi compiled Mar  3 2026\nFAILED: Communication timed out\n"}
	_, err := invoke(t, NewWith(t.TempDir(), f), "DebugProbe", "info", nil)
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "started to write the firmware") || !strings.Contains(err.Error(), "without holding") {
		t.Fatal(err)
	}
}
