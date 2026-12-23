package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
	"github.com/faronov/hwlab/plugins/jn516x/jntool"
)

func init() {
	jntool.GPIOStep = time.Millisecond
	jntool.ExtensionStart = time.Millisecond
	jntool.ExtensionReturn = time.Millisecond
	jnbl.DrainQuiet = 5 * time.Millisecond
}

func code(err error) int {
	var ee *exitErr
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return ee.code
	}
	return 1
}

func TestCommandsOnTheSimulator(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bk")
	var out, errb bytes.Buffer
	sim := []string{"--port", "sim", "--extension", filepath.Join(dir, "none")}
	if err := run("info", sim, &out, &errb); err != nil || !strings.Contains(out.String(), "backup        possible") {
		t.Fatalf("info: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := run("backup", append([]string{dir}, sim...), &out, &errb); err != nil || !strings.Contains(out.String(), "EEPROM jn516x-eeprom-") {
		t.Fatalf("backup: %v\n%s%s", err, out.String(), errb.String())
	}
	if err := run("verify", append(sim, dir), &out, &errb); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !readOnly {
		if err := run("restore", append(sim, dir), &out, &errb); code(err) != 1 || !strings.Contains(err.Error(), "--confirm-restore") {
			t.Fatalf("restore without confirmation: %v", err)
		}
		if err := run("restore", append(sim, "--confirm-restore", "00:15:8D:00:01:02:03:04", dir), &out, &errb); err != nil {
			t.Fatalf("restore: %v", err)
		}
	}
	crp := append(sim, "--sim-crp")
	if err := run("backup", append(crp, filepath.Join(dir, "crp")), &out, &errb); code(err) != 3 || !strings.Contains(err.Error(), "--allow-no-backup") {
		t.Fatalf("read protected: %v", err)
	}
	out.Reset()
	if err := run("backup", append(crp, "--allow-no-backup", filepath.Join(dir, "crp")), &out, &errb); err != nil || !strings.Contains(out.String(), "NO BACKUP") {
		t.Fatalf("allowed: %v\n%s", err, out.String())
	}
	if err := run("backup", []string{"--port", "sim"}, &out, &errb); code(err) != 2 {
		t.Fatalf("usage: %v", err)
	}
	if err := run("erase", nil, &out, &errb); code(err) != 2 {
		t.Fatalf("unknown command: %v", err)
	}
}

// withSim runs f with every --port sim session's simulator and entry
// passed to hook first.
func withSim(t *testing.T, hook func(*jnbl.Sim, *jntool.SimEntry)) {
	t.Helper()
	simHook = hook
	t.Cleanup(func() { simHook = nil })
}

func TestAFailedReleaseIsAnError(t *testing.T) {
	var entry *jntool.SimEntry
	withSim(t, func(_ *jnbl.Sim, e *jntool.SimEntry) {
		entry = e
		e.Fail = errors.New("gpio41: write failed")
	})
	var out, errb bytes.Buffer
	err := run("info", []string{"--port", "sim"}, &out, &errb)
	if code(err) != 5 || !strings.Contains(err.Error(), "gpio41") {
		t.Fatalf("got %v", err)
	}
	if entry.Apps != 1 {
		t.Fatalf("apps %d", entry.Apps)
	}
	// It takes precedence over the command's own failure (here: protected).
	withSim(t, func(s *jnbl.Sim, e *jntool.SimEntry) {
		s.IndexProtected = true
		e.Fail = errors.New("gpio41: write failed")
	})
	err = run("backup", []string{"--port", "sim", filepath.Join(t.TempDir(), "bk")}, &out, &errb)
	if code(err) != 5 || !strings.Contains(err.Error(), "protected") {
		t.Fatalf("got %v", err)
	}
}

func TestHardwareAccessNeedsRoot(t *testing.T) {
	euid = func() int { return 1000 }
	opened := 0
	openSerial = func(string) (jntool.Conn, error) { opened++; return jntool.Conn{}, errors.New("x") }
	t.Cleanup(func() { euid = os.Geteuid; openSerial = openSerialPort })
	var out, errb bytes.Buffer
	if err := run("info", []string{"--port", "/dev/ttymxc1"}, &out, &errb); err == nil || !strings.Contains(err.Error(), "root") || opened != 0 {
		t.Fatalf("got %v, opened %d", err, opened)
	}
	if err := run("info", []string{"--port", "sim"}, &out, &errb); err != nil {
		t.Fatalf("sim: %v", err)
	}
}

func TestASignalDuringTheBackupReturnsTheChipAndStoresNothing(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		var entry *jntool.SimEntry
		var sim *jnbl.Sim
		reads := 0
		withSim(t, func(s *jnbl.Sim, e *jntool.SimEntry) {
			sim, entry = s, e
			s.OnCommand = func(typ byte) {
				if typ == jnbl.MsgFlashRead {
					if reads++; reads == 500 {
						_ = syscall.Kill(os.Getpid(), sig)
					}
				}
			}
		})
		dir := filepath.Join(t.TempDir(), "bk")
		var out, errb bytes.Buffer
		err := run("backup", []string{"--port", "sim", dir}, &out, &errb)
		if code(err) == 0 {
			t.Fatalf("%v: backup went on", sig)
		}
		if entry.Apps != 1 || sim.LastBoot() != "app" {
			t.Fatalf("%v: not back in the application (apps %d)", sig, entry.Apps)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("%v: something was stored", sig)
		}
	}
}

func TestThePortHolderCheckFailsClosed(t *testing.T) {
	var opened, closed int
	openSerial = func(string) (jntool.Conn, error) {
		opened++
		return jntool.Conn{Close: func() error { closed++; return nil }}, nil
	}
	euid = func() int { return 0 }
	t.Cleanup(func() { openSerial = openSerialPort; procRoot = "/proc"; euid = os.Geteuid })
	var out, errb bytes.Buffer
	// No /proc: refused before the port is opened.
	procRoot = filepath.Join(t.TempDir(), "missing")
	if err := run("info", []string{"--port", "/dev/ttymxc1"}, &out, &errb); err == nil || opened != 0 {
		t.Fatalf("got %v, opened %d", err, opened)
	}
	// A holder that appears while the port is being opened: refused after
	// the open, the port closed, the GPIOs never touched.
	proc := t.TempDir()
	procRoot = proc
	openSerial = func(string) (jntool.Conn, error) {
		opened++
		d := filepath.Join(proc, "4242", "fd")
		_ = os.MkdirAll(d, 0o755)
		_ = os.Symlink("/dev/ttymxc1", filepath.Join(d, "3"))
		return jntool.Conn{Close: func() error { closed++; return nil }}, nil
	}
	err := run("info", []string{"--port", "/dev/ttymxc1", "--entry", "openlumi"}, &out, &errb)
	if err == nil || !strings.Contains(err.Error(), "4242") || opened != 1 || closed != 1 {
		t.Fatalf("got %v, opened %d closed %d", err, opened, closed)
	}
	if strings.Contains(errb.String(), "bootloader entry") {
		t.Fatal("GPIOs touched")
	}
}

func TestTheEEPROMIsRequiredAndACopyIsCheckedOffline(t *testing.T) {
	var out, errb bytes.Buffer
	dir := filepath.Join(t.TempDir(), "bk")
	noExt := []string{"--port", "sim", "--extension", filepath.Join(dir, "none"), "--sim-no-extension"}
	err := run("backup", append(noExt, dir), &out, &errb)
	if code(err) != 1 || !strings.Contains(err.Error(), "--eeprom off") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("stored without the EEPROM")
	}
	if err := run("backup", append(noExt, "--eeprom", "off", dir), &out, &errb); err != nil {
		t.Fatalf("flash only on request: %v", err)
	}
	dir2 := filepath.Join(t.TempDir(), "bk")
	if err := run("backup", []string{"--port", "sim", dir2}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	sums, err := os.ReadFile(filepath.Join(dir2, "SHA256SUMS"))
	if err != nil || strings.Count(string(sums), "\n") != 3 {
		t.Fatalf("SHA256SUMS: %q %v", sums, err)
	}
	out.Reset()
	if err := run("check", []string{dir2}, &out, &errb); err != nil || !strings.Contains(out.String(), "EEPROM") {
		t.Fatalf("check: %v %s", err, out.String())
	}
	m, _ := filepath.Glob(filepath.Join(dir2, "jn516x-eeprom-*.bin"))
	b, _ := os.ReadFile(m[0])
	b[7] ^= 1
	_ = os.WriteFile(m[0], b, 0o600)
	if err := run("check", []string{dir2}, &out, &errb); err == nil {
		t.Fatal("a changed EEPROM copy passed the check")
	}
}

func TestFlashOnTheSimulator(t *testing.T) {
	if readOnly {
		t.Skip("read-only build")
	}
	img := filepath.Join(t.TempDir(), "hub.bin")
	if err := os.WriteFile(img, jnbl.SimImage(0x6000), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	sum := sha256.Sum256(jnbl.SimImage(0x6000))
	hexsum := hex.EncodeToString(sum[:])
	if err := run("flash", []string{"--port", "sim", "--sha256", hexsum, img}, &out, &errb); code(err) != 2 {
		t.Fatalf("without --backup or --no-backup: %v", err)
	}
	if err := run("flash", []string{"--port", "sim", "--no-backup", img}, &out, &errb); code(err) != 2 {
		t.Fatalf("without --sha256: %v", err)
	}
	trunc := filepath.Join(t.TempDir(), "trunc.bin")
	_ = os.WriteFile(trunc, jnbl.SimImage(0x6000)[:0x1000], 0o600)
	ts := sha256.Sum256(jnbl.SimImage(0x6000)[:0x1000])
	if err := run("flash", []string{"--port", "sim", "--no-backup", "--sha256", hex.EncodeToString(ts[:]), trunc}, &out, &errb); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("truncated: %v", err)
	}
	dir := filepath.Join(t.TempDir(), "bk")
	if err := run("backup", []string{"--port", "sim", dir}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run("flash", []string{"--port", "sim", "--backup", dir, "--sha256", hexsum, img}, &out, &errb); err != nil || !strings.Contains(out.String(), "EEPROM erased") {
		t.Fatalf("flash: %v\n%s%s", err, out.String(), errb.String())
	}
	// A named board checks the image: this one has no RF module variant.
	if err := run("flash", []string{"--port", "sim", "--no-backup", "--sha256", hexsum, "--board", "aqara,zhwg11lm", img}, &out, &errb); err == nil || !strings.Contains(err.Error(), "ZHWG11LM SKY66112") {
		t.Fatalf("board check: %v", err)
	}
}

// info --image says whether the application is the intended image.
func TestInfoComparesTheApplicationWithAnImage(t *testing.T) {
	dir := t.TempDir()
	same, other := filepath.Join(dir, "same.bin"), filepath.Join(dir, "other.bin")
	_ = os.WriteFile(same, jnbl.SimImage(0x9000), 0o600)
	_ = os.WriteFile(other, jnbl.SimImage(0x6000), 0o600)
	sum := func(p string) string {
		b, _ := os.ReadFile(p)
		h := sha256.Sum256(b)
		return hex.EncodeToString(h[:])
	}
	var out, errb bytes.Buffer
	if err := run("info", []string{"--port", "sim", "--image", same, "--sha256", sum(same)}, &out, &errb); err != nil || !strings.Contains(out.String(), "the image, verified") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	out.Reset()
	if err := run("info", []string{"--port", "sim", "--image", other, "--sha256", sum(other)}, &out, &errb); err != nil || !strings.Contains(out.String(), "another application") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if err := run("info", []string{"--port", "sim", "--image", other}, &out, &errb); code(err) != 2 {
		t.Fatalf("without --sha256: %v", err)
	}
}
