package jlink

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faronov/hwlab/internal/ownedtemp"
)

// ExeEnv overrides the J-Link Commander executable.
const ExeEnv = "HWLAB_JLINK_EXE"

// UpdateEnv set to 1 accepts J-Link software older than minVersion, which may
// update the firmware of the probe.
const UpdateEnv = "HWLAB_JLINK_ALLOW_PROBE_FIRMWARE_UPDATE"

// DefaultRTTPort is the RTT telnet port of the J-Link software.
const DefaultRTTPort = 19021

// Target selects the debug target behind a probe.
type Target struct {
	Device    string // J-Link device name, e.g. "NRF52840_XXAA"; empty = probe only
	Interface string // "SWD", "JTAG" or "cJTAG"
	SpeedKHz  int
}

// Commander runs J-Link Commander scripts. It is the only place that knows
// about the SEGGER tools; tests replace it.
type Commander interface {
	// Available reports the executable used, or an error that explains how to
	// install it.
	Available() (string, error)
	// Run executes script (one command per line) against the probe with the
	// given serial number and returns the combined output.
	Run(ctx context.Context, serial string, t Target, script []string) (string, error)
	// Start launches a long-running Commander session that keeps the target
	// connected and serves RTT on the telnet port. rttAddr, when non-zero, is
	// the RTT control block address; otherwise the J-Link software has to find
	// the block itself, which it does not always do. stop ends it.
	Start(ctx context.Context, serial string, t Target, rttPort int, rttAddr uint64) (stop func(), err error)
	// DeviceDatabase returns SEGGER's device list as exported by
	// ExpDevListXML. It needs no probe.
	DeviceDatabase(ctx context.Context) ([]byte, error)
}

// dialogGuard runs first in every script that talks to a probe.
//
// The order matters. SEGGER's software may update the firmware of a probe
// when it opens it; with -NoGui it was seen to do so without asking. The first
// command that needs the probe opens it, and HideDeviceSelection is one (seen
// in the log of V9.24a), so DisableAutoUpdateFW comes before it. For a probe in
// its boot loader hwlab does not rely on this: see checkBootloader.
//
// HideDeviceSelection keeps the DLL from opening the device picker, which
// would block a headless run (-NoGui alone does not; names are also resolved
// against SEGGER's list before any launch). SetBatchMode is deliberately not
// used: it answers dialogs with their default, and the default of an "unsecure
// device?" prompt is a mass erase.
var dialogGuard = []string{"exec DisableAutoUpdateFW", "exec SuppressInfoUpdateFW", "exec HideDeviceSelection = 1"}

// minVersion is the first version that takes such a command in time. Its
// release notes: "Some command strings [...] could not be set prior to opening
// a connection to J-Link, although the command string required that. Fixed."
const minVersion = "V7.82c"

var reCommander = regexp.MustCompile(`SEGGER J-Link Commander V(\d+)\.(\d+)([a-z]?)`)

// checkVersion refuses a Commander, by its start banner, that may open a probe
// before it takes the guard.
func checkVersion(exe, banner string) error {
	m := reCommander.FindStringSubmatch(banner)
	if m == nil {
		return fmt.Errorf("%s did not report its version, and only J-Link software %s or newer can be told in time not to update the probe's firmware (%s=1 accepts that it may be updated); output: %v", exe, minVersion, UpdateEnv, tail(banner, 3))
	}
	major, err1 := strconv.Atoi(m[1])
	minor, err2 := strconv.Atoi(m[2])
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	if major < 7 || major == 7 && (minor < 82 || minor == 82 && m[3] < "c") {
		return fmt.Errorf("%s is J-Link software V%s.%s%s, which may update the probe's firmware when it connects and cannot be told in time not to: install %s or newer, point %s to one, or set %s=1 to accept that the firmware may be updated", exe, m[1], m[2], m[3], minVersion, ExeEnv, UpdateEnv)
	}
	return nil
}

type timeoutKey struct{}

// WithTimeout raises the per-Run timeout of ExecCommander for long flash
// operations.
func WithTimeout(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, timeoutKey{}, d)
}

// ExecCommander drives the real JLinkExe.
type ExecCommander struct {
	Exe     string        // overrides discovery
	Timeout time.Duration // per Run; default 60 s

	mu      sync.Mutex
	checked string // executable that passed checkVersion
}

// ready runs the Commander once without a probe to see its version.
func (c *ExecCommander) ready(ctx context.Context, exe string) error {
	if ok, err := strconv.ParseBool(os.Getenv(UpdateEnv)); err == nil && ok {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.checked == exe {
		return nil
	}
	dir, script, err := commandFile("exit")
	if err != nil {
		return err
	}
	out, err := c.exec(ctx, exe, []string{"-NoGui", "1", "-ExitOnError", "1", "-CommandFile", script})
	if err := errors.Join(err, dir.Close()); err != nil {
		return err
	}
	if err := checkVersion(exe, out); err != nil {
		return err
	}
	c.checked = exe
	return nil
}

// commandFile writes a Commander script into a directory of its own.
func commandFile(lines ...string) (*ownedtemp.Dir, string, error) {
	dir, err := ownedtemp.New("hwlab-jlink-")
	if err != nil {
		return nil, "", err
	}
	script := dir.File("commands.jlink")
	if err := os.WriteFile(script, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return nil, "", errors.Join(err, dir.Close())
	}
	return dir, script, nil
}

var windowsExe = `C:\Program Files\SEGGER\JLink\JLink.exe`

func (c *ExecCommander) find() (string, error) {
	cands := []string{c.Exe, os.Getenv(ExeEnv)}
	for _, n := range []string{"JLinkExe", "JLink.exe", "JLink"} {
		if p, err := exec.LookPath(n); err == nil {
			cands = append(cands, p)
		}
	}
	cands = append(cands, "/opt/SEGGER/JLink/JLinkExe", "/Applications/SEGGER/JLink/JLinkExe", windowsExe)
	for _, p := range cands {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("SEGGER J-Link Commander (JLinkExe) not found: install the J-Link Software and Documentation Pack "+
		"from https://www.segger.com/downloads/jlink/ or set %s", ExeEnv)
}

// Available implements Commander.
func (c *ExecCommander) Available() (string, error) { return c.find() }

func (t Target) args(serial string) []string {
	iface := t.Interface
	if iface == "" {
		iface = "SWD"
	}
	speed := t.SpeedKHz
	if speed <= 0 {
		speed = 4000
	}
	a := []string{"-NoGui", "1", "-ExitOnError", "1"}
	if serial != "" {
		a = append(a, "-USB", serial)
	}
	a = append(a, "-If", iface, "-Speed", strconv.Itoa(speed))
	if iface == "cJTAG" {
		// Without it the commander asks for the JTAG chain position on connect
		// and swallows the next script line as the answer.
		a = append(a, "-JTAGConf", "-1,-1")
	}
	if t.Device != "" {
		a = append(a, "-Device", t.Device, "-AutoConnect", "1")
	}
	return a
}

// Run implements Commander.
func (c *ExecCommander) Run(ctx context.Context, serial string, t Target, script []string) (result string, err error) {
	exe, err := c.find()
	if err != nil {
		return "", err
	}
	lines := []string{}
	if serial != "" {
		if err := c.ready(ctx, exe); err != nil {
			return "", err
		}
		lines = append(lines, dialogGuard...)
	}
	if t.Interface == "cJTAG" && t.Device != "" {
		// JLinkExe's -AutoConnect does not start a cJTAG session by itself;
		// an explicit connect does (TI CC13xx/CC26xx ICEPick).
		lines = append(lines, "connect")
	}
	dir, file, err := commandFile(append(append(lines, script...), "exit")...)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	return c.exec(ctx, exe, append(t.args(serial), "-CommandFile", file))
}

// exec runs the commander with a timeout. Only the child it started is
// killed when the timeout expires.
func (c *ExecCommander) exec(ctx context.Context, exe string, args []string) (string, error) {
	to := c.Timeout
	if to <= 0 {
		to = 60 * time.Second
	}
	if d, ok := ctx.Value(timeoutKey{}).(time.Duration); ok && d > to {
		to = d
	}
	ctx, cancel := context.WithTimeout(ctx, to)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return out.String(), fmt.Errorf("%s %w after %s (only the child process it started was stopped)", filepath.Base(exe), ErrTimeout, to)
		}
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return out.String(), err
		}
		// A non-zero exit still carries the useful diagnostics in the output.
	}
	return out.String(), nil
}

// ErrTimeout marks a commander run that did not finish in time.
var ErrTimeout = errors.New("timed out")

// DeviceDatabase implements Commander.
func (c *ExecCommander) DeviceDatabase(ctx context.Context) (data []byte, err error) {
	exe, err := c.find()
	if err != nil {
		return nil, err
	}
	dir, err := ownedtemp.New("hwlab-jlink-devs-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	xml := dir.File("devices.xml")
	script := dir.File("commands.jlink")
	if err := os.WriteFile(script, []byte(fmt.Sprintf("ExpDevListXML %s\nexit\n", xml)), 0o600); err != nil {
		return nil, err
	}
	out, err := c.exec(ctx, exe, []string{"-NoGui", "1", "-ExitOnError", "1", "-CommandFile", script})
	if err != nil {
		return nil, err
	}
	data, err = os.ReadFile(xml)
	if err != nil {
		return nil, fmt.Errorf("%s did not export its device list (ExpDevListXML): %w; output: %v", filepath.Base(exe), err, tail(out, 3))
	}
	return data, nil
}

// Start implements Commander.
func (c *ExecCommander) Start(ctx context.Context, serial string, t Target, rttPort int, rttAddr uint64) (_ func(), err error) {
	exe, err := c.find()
	if err != nil {
		return nil, err
	}
	if err := c.ready(ctx, exe); err != nil {
		return nil, err
	}
	// The guard comes in a file: without one the Commander opens the probe as
	// soon as it starts (SEGGER's documentation of SuppressGUI), before it reads
	// its input. An "exit" in the file would end the session.
	dir, guard, err := commandFile(dialogGuard...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, dir.Close())
		}
	}()
	args := append(t.args(serial), "-RTTTelnetPort", strconv.Itoa(rttPort), "-CommandFile", guard)
	cmd := exec.Command(exe, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", filepath.Base(exe), err)
	}
	if rttAddr != 0 {
		if _, err := fmt.Fprintf(stdin, "exec SetRTTAddr 0x%X\n", rttAddr); err != nil {
			_ = cmd.Process.Kill()
			return nil, fmt.Errorf("send SetRTTAddr: %w", err)
		}
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	stop := func() {
		if _, err := io.WriteString(stdin, "exit\n"); err != nil {
			slog.Warn("request Commander exit", "err", err)
		}
		if err := stdin.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			slog.Warn("close Commander stdin", "err", err)
		}
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		if err := dir.Close(); err != nil {
			slog.Warn("remove Commander script", "err", err)
		}
	}
	return stop, nil
}
