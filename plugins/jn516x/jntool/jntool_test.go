package jntool

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
)

func init() {
	GPIOStep = time.Millisecond
	ExtensionStart = time.Millisecond
	ExtensionReturn = time.Millisecond
	jnbl.DrainQuiet = 5 * time.Millisecond
}

type rig struct {
	sim   *jnbl.Sim
	entry *SimEntry
	s     *Session
	o     Options
}

// newRig opens a session on a simulated JN5169 sitting in its application.
func newRig(t *testing.T, sim *jnbl.Sim, o Options) *rig {
	t.Helper()
	return newRigCtx(t, context.Background(), sim, o)
}

func newRigCtx(t *testing.T, ctx context.Context, sim *jnbl.Sim, o Options) *rig {
	t.Helper()
	sim.ManualReset(false)
	if o.Baud == 0 {
		o.Baud = 1000000
	}
	if o.Extension == "" && o.ExtensionBytes == nil {
		o.ExtensionBytes = jnbl.SimExtension()
	}
	r := &rig{sim: sim, entry: &SimEntry{Sim: sim}, o: o}
	conn := Conn{Link: sim, SetBaud: sim.SetBaud}
	s, err := Open(ctx, conn, r.entry, o)
	if err != nil {
		t.Fatal(err)
	}
	r.s = s
	return r
}

// close ends the session: the chip must be back in its application at
// 38400 Bd.
func (r *rig) close(t *testing.T) {
	t.Helper()
	if err := r.s.Close(); err != nil {
		t.Fatal(err)
	}
	if r.entry.Apps != 1 || r.sim.LastBoot() != "app" {
		t.Fatalf("not back in the application: apps %d, last boot %q", r.entry.Apps, r.sim.LastBoot())
	}
}

func written(sim *jnbl.Sim) int {
	return sim.Commands[jnbl.MsgFlashProgram] + sim.Commands[jnbl.MsgFlashErase] + sim.Commands[jnbl.MsgSectorErase] +
		sim.Commands[jnbl.MsgEEPROMWrite] + sim.Commands[jnbl.MsgEEPROMErase]
}

func TestBackupReadsFlashAndEEPROMTwiceAndWritesNothing(t *testing.T) {
	for _, native := range []bool{false, true} {
		sim := jnbl.NewSim()
		if native {
			sim.BLVersion |= jnbl.CapEEPROM
		}
		r := newRig(t, sim, Options{})
		dir := filepath.Join(t.TempDir(), "bk")
		m, path, err := r.s.Backup(dir, BackupOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if written(sim) != 0 {
			t.Fatalf("native=%v: the backup wrote to the chip: %v", native, sim.Commands)
		}
		if native && sim.Commands[jnbl.MsgRAMWrite] != 0 {
			t.Fatalf("a native-EEPROM bootloader got the extension")
		}
		flash, _ := os.ReadFile(path)
		eep, _ := os.ReadFile(filepath.Join(dir, m.EEPROMFile))
		if string(flash) != string(sim.Flash) || string(eep) != string(sim.EEPROM) {
			t.Fatalf("native=%v: backup differs from the chip", native)
		}
		if sim.Commands[jnbl.MsgFlashRead] != 2*len(sim.Flash)/jnbl.MaxChunk {
			t.Fatalf("flash reads %d, want two passes", sim.Commands[jnbl.MsgFlashRead])
		}
		for _, f := range []string{path, path + ".json", filepath.Join(dir, m.EEPROMFile)} {
			if st, _ := os.Stat(f); st.Mode().Perm() != 0o600 {
				t.Fatalf("%s mode %v", f, st.Mode())
			}
		}
		if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
			t.Fatalf("dir mode %v", st.Mode())
		}
		if m.FactoryMAC != "00:15:8D:00:01:02:03:04" || !strings.Contains(m.CRP, "level 0") || m.Format != BackupFormat {
			t.Fatalf("manifest %+v", m)
		}
		bk, err := LoadBackup(dir)
		if err != nil || bk.EEPROM == nil {
			t.Fatalf("load: %v", err)
		}
		r.close(t)
		if sim.ChipBaud() != 38400 {
			t.Fatalf("left at %d Bd", sim.ChipBaud())
		}
	}
}

func TestBackupWithoutTheExtensionIsFlashOnlyAndSaysSo(t *testing.T) {
	sim := jnbl.NewSim()
	r := newRig(t, sim, Options{Extension: filepath.Join(t.TempDir(), "missing.bin")})
	if _, _, err := r.s.Backup(t.TempDir(), BackupOptions{EEPROM: "on"}); err == nil {
		t.Fatal("--eeprom on without the extension")
	}
	m, _, err := r.s.Backup(t.TempDir(), BackupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if m.EEPROMFile != "" || !strings.Contains(m.EEPROMSkip, "FlashProgrammerExtension_JN5169.bin") {
		t.Fatalf("manifest %+v", m)
	}
	r.close(t)
}

func TestAReadProtectedChipHasNoBackupUnlessAllowed(t *testing.T) {
	sim := jnbl.NewSim()
	sim.IndexProtected = true
	r := newRig(t, sim, Options{})
	dir := t.TempDir()
	_, _, err := r.s.Backup(dir, BackupOptions{})
	if !errors.Is(err, ErrReadProtected) {
		t.Fatalf("got %v", err)
	}
	m, path, err := r.s.Backup(dir, BackupOptions{AllowNoBackup: true})
	if err != nil {
		t.Fatal(err)
	}
	if m.NoBackup == "" || m.SHA256 != "" || !strings.HasSuffix(path, ".json") {
		t.Fatalf("manifest %+v at %s", m, path)
	}
	if sim.Commands[jnbl.MsgFlashRead] != 0 || written(sim) != 0 {
		t.Fatalf("commands %v", sim.Commands)
	}
	if !strings.Contains(r.s.Info().FactoryMAC, "hidden") {
		t.Fatal("MAC of a protected part")
	}
	_ = r.s.Close()
}

func backupOf(t *testing.T, sim *jnbl.Sim) (*Backup, string) {
	t.Helper()
	r := newRig(t, sim, Options{})
	dir := t.TempDir()
	if _, _, err := r.s.Backup(dir, BackupOptions{}); err != nil {
		t.Fatal(err)
	}
	r.close(t)
	bk, err := LoadBackup(dir)
	if err != nil {
		t.Fatal(err)
	}
	return bk, dir
}

func TestVerifyFindsChanges(t *testing.T) {
	sim := jnbl.NewSim()
	bk, _ := backupOf(t, sim)
	r := newRig(t, sim, Options{})
	v, err := r.s.Verify(bk)
	if err != nil || !v.FlashMatches || !v.EEPROMChecked || !v.EEPROMMatches {
		t.Fatalf("%+v %v", v, err)
	}
	r.close(t)
	sim.Flash[0x48010] ^= 0x01
	sim.EEPROM[100] ^= 0xFF
	sim.Commands = map[byte]int{}
	r = newRig(t, sim, Options{})
	v, err = r.s.Verify(bk)
	if err != nil || v.FlashMatches || v.EEPROMMatches {
		t.Fatalf("%+v %v", v, err)
	}
	if written(sim) != 0 {
		t.Fatal("verify wrote")
	}
	r.close(t)
}

func TestRestoreNeedsTheSameChipAndTheConfirmation(t *testing.T) {
	sim := jnbl.NewSim()
	bk, dir := backupOf(t, sim)
	want, wantE := append([]byte(nil), sim.Flash...), append([]byte(nil), sim.EEPROM...)
	// What a hub image and its network do to the chip afterwards.
	copy(sim.Flash[0x100:], []byte("another image"))
	copy(sim.EEPROM[10:], []byte("another network"))

	r := newRig(t, sim, Options{})
	if err := r.s.Restore(bk, RestoreOptions{Confirm: "yes"}); err == nil || !strings.Contains(err.Error(), "--confirm-restore 00:15:8D:00:01:02:03:04") {
		t.Fatalf("got %v", err)
	}
	r.close(t)

	other := jnbl.NewSim()
	copy(other.Index[jnbl.AddrFactoryMAC-jnbl.IndexSectorBase:], []byte{0, 0x15, 0x8D, 0, 9, 9, 9, 9})
	r = newRig(t, other, Options{})
	if err := r.s.Restore(bk, RestoreOptions{Confirm: bk.M.FactoryMAC}); err == nil || !strings.Contains(err.Error(), "another chip") {
		t.Fatalf("got %v", err)
	}
	r.close(t)

	// Without the extension, a backup with an EEPROM copy changes nothing.
	r = newRig(t, sim, Options{Extension: filepath.Join(dir, "missing.bin")})
	if err := r.s.Restore(bk, RestoreOptions{Confirm: bk.M.FactoryMAC}); err == nil {
		t.Fatal("restored without the extension")
	}
	if written(sim) != 0 {
		t.Fatalf("changed the chip before failing: %v", sim.Commands)
	}
	r.close(t)

	r = newRig(t, sim, Options{})
	if err := r.s.Restore(bk, RestoreOptions{Confirm: strings.ToLower(bk.M.FactoryMAC)}); err != nil {
		t.Fatal(err)
	}
	r.close(t)
	if string(sim.Flash) != string(want) || string(sim.EEPROM) != string(wantE) {
		t.Fatal("not restored")
	}
}

func TestATamperedBackupIsRefused(t *testing.T) {
	sim := jnbl.NewSim()
	bk, dir := backupOf(t, sim)
	b, _ := os.ReadFile(bk.Path)
	b[0x1000] ^= 1
	if err := os.WriteFile(bk.Path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBackup(dir); err == nil {
		t.Fatal("tampered flash accepted")
	}
}

func TestNoAnswerAtTheHighSpeedGoesOnAt38400(t *testing.T) {
	sim := jnbl.NewSim()
	sim.ManualReset(false)
	entry := &SimEntry{Sim: sim}
	// The host port cannot reach 1 MBd: its bytes arrive at another speed.
	conn := Conn{Link: sim, SetBaud: func(b int) error {
		if b != ROMBaud {
			b++
		}
		return sim.SetBaud(b)
	}}
	s, err := Open(context.Background(), conn, entry, Options{Baud: 1000000, ExtensionBytes: jnbl.SimExtension()})
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := s.Backup(t.TempDir(), BackupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if entry.Bootloaders != 2 || m.EEPROMFile == "" {
		t.Fatalf("bootloader entries %d, manifest %+v", entry.Bootloaders, m)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if sim.ChipBaud() != 38400 || entry.Apps != 1 {
		t.Fatalf("chip at %d Bd, apps %d", sim.ChipBaud(), entry.Apps)
	}
}

func TestAnInterruptStillReturnsTheChipToItsApplication(t *testing.T) {
	sim := jnbl.NewSim()
	sim.ManualReset(false)
	entry := &SimEntry{Sim: sim}
	ctx, cancel := context.WithCancel(context.Background())
	s, err := Open(ctx, Conn{Link: sim, SetBaud: sim.SetBaud}, entry, Options{Baud: 1000000, ExtensionBytes: jnbl.SimExtension()})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Fast(); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, _, err := s.Backup(t.TempDir(), BackupOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if entry.Apps != 1 || sim.LastBoot() != "app" {
		t.Fatalf("apps %d, last boot %s", entry.Apps, sim.LastBoot())
	}
}

func TestOpenLumiGPIOSequence(t *testing.T) {
	root := t.TempDir()
	for _, g := range []string{"gpio40", "gpio41"} {
		if err := os.Mkdir(filepath.Join(root, g), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var mem []string
	o := &OpenLumi{SysfsGPIO: root, MISO: 40, Reset: 41, Memtool: func(a string) error { mem = append(mem, a); return nil }}
	read := func(p string) string { b, _ := os.ReadFile(filepath.Join(root, p)); return string(b) }
	if err := o.Application(); err != nil || read("gpio40/value") != "" {
		t.Fatal("Application before any entry touched the pins")
	}
	if err := o.Bootloader(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(mem, " ") != "20E00E4=15 20E00E8=15" {
		t.Fatalf("memtool %v", mem)
	}
	if read("export") != "41" || read("gpio40/direction") != "out" || read("gpio41/direction") != "out" {
		t.Fatalf("export %q, directions %q %q", read("export"), read("gpio40/direction"), read("gpio41/direction"))
	}
	if read("gpio40/value") != "0" || read("gpio41/value") != "1" {
		t.Fatalf("in the bootloader: MISO %q RESET %q", read("gpio40/value"), read("gpio41/value"))
	}
	if err := o.Application(); err != nil {
		t.Fatal(err)
	}
	if read("gpio40/value") != "1" || read("gpio41/value") != "1" {
		t.Fatalf("after: MISO %q RESET %q", read("gpio40/value"), read("gpio41/value"))
	}
	o2 := &OpenLumi{SysfsGPIO: root, MISO: 40, Reset: 41, Memtool: func(string) error { return errors.New("no memtool") }}
	if err := o2.Bootloader(context.Background()); err == nil {
		t.Fatal("went on without the pin multiplexer")
	}
}

func TestPortHolders(t *testing.T) {
	proc := t.TempDir()
	mk := func(pid, fd, target string) {
		d := filepath.Join(proc, pid, "fd")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(d, fd)); err != nil {
			t.Fatal(err)
		}
	}
	mk("123", "3", "/dev/ttymxc1")
	mk("124", "5", "/dev/null")
	mk("self", "1", "/dev/ttymxc1")
	if err := os.WriteFile(filepath.Join(proc, "123", "comm"), []byte("zigbee2mqtt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h, err := PortHolders(proc, "/dev/ttymxc1")
	if err != nil || len(h) != 1 || h[0] != 123 || ProcessName(proc, 123) != "zigbee2mqtt" {
		t.Fatalf("%v %v", h, err)
	}
	// A process whose open files cannot be read fails the check.
	if os.Getuid() == 0 {
		return
	}
	if err := os.RemoveAll(filepath.Join(proc, "123")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(proc, "125", "fd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(proc, "125", "fd"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(proc, "125", "fd"), 0o755) })
	if h, err := PortHolders(proc, "/dev/ttymxc1"); err == nil {
		t.Fatalf("passed without looking: %v", h)
	}
	if _, err := PortHolders(filepath.Join(proc, "none"), "/dev/ttymxc1"); err == nil {
		t.Fatal("no /proc passed")
	}
}

// OpenLumi's real NXP extension (JN516X_EXTENSION, outside the repository)
// loaded into a simulated chip that accepts exactly its text.
func TestBackupWithOpenLumisExtension(t *testing.T) {
	path := os.Getenv("JN516X_EXTENSION")
	if path == "" {
		t.Skip("JN516X_EXTENSION not set")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Skip(err)
	}
	sim := jnbl.NewSim()
	if sim.Ext, err = jnbl.ParseExtension(b, len(sim.RAM)); err != nil {
		t.Fatal(err)
	}
	r := newRig(t, sim, Options{Extension: path})
	m, _, err := r.s.Backup(t.TempDir(), BackupOptions{EEPROM: "on"})
	if err != nil || m.Extension != shaHex(b) || m.EEPROMBytes != len(sim.EEPROM) {
		t.Fatalf("%+v %v", m, err)
	}
	r.close(t)
}

func TestALinkFailureIsNotReadProtection(t *testing.T) {
	sim := jnbl.NewSim()
	sim.IndexSilent = true
	sim.ManualReset(false)
	entry := &SimEntry{Sim: sim}
	s, err := Open(context.Background(), Conn{Link: sim, SetBaud: sim.SetBaud}, entry, Options{Timeout: 50 * time.Millisecond, ExtensionBytes: jnbl.SimExtension()})
	if err == nil || errors.Is(err, ErrReadProtected) {
		t.Fatalf("got %v", err)
	}
	if err := s.Close(); err != nil || entry.Apps != 1 {
		t.Fatalf("close %v, apps %d", err, entry.Apps)
	}
}

// A backup with an EEPROM copy changes nothing when NXP's extension is not
// usable: a file that is no extension, or one the chip does not run.
func TestRestoreProvesEEPROMAccessBeforeTheErase(t *testing.T) {
	sim := jnbl.NewSim()
	bk, dir := backupOf(t, sim)
	bad := filepath.Join(dir, "not-an-extension.bin")
	if err := os.WriteFile(bad, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	sim.Commands = map[byte]int{}
	r := newRig(t, sim, Options{Extension: bad})
	if err := r.s.Restore(bk, RestoreOptions{Confirm: bk.M.FactoryMAC}); err == nil {
		t.Fatal("restored with a broken extension")
	}
	if written(sim) != 0 || sim.ChipErases != 0 {
		t.Fatalf("changed the chip: %v", sim.Commands)
	}
	r.close(t)

	sim.Ext = nil // the chip does not run this extension
	r = newRig(t, sim, Options{})
	if err := r.s.Restore(bk, RestoreOptions{Confirm: bk.M.FactoryMAC}); err == nil {
		t.Fatal("restored without EEPROM access")
	}
	if written(sim) != 0 || sim.ChipErases != 0 {
		t.Fatalf("changed the chip: %v", sim.Commands)
	}
	_ = r.s.Close()
}

// Interrupted while writing the EEPROM or the flash, the chip boots only
// its bootloader; restore again completes it.
func TestAnInterruptedRestoreLeavesNoBootableImage(t *testing.T) {
	for _, at := range []byte{jnbl.MsgEEPROMWrite, jnbl.MsgFlashProgram} {
		sim := jnbl.NewSim()
		bk, _ := backupOf(t, sim)
		want, wantE := append([]byte(nil), sim.Flash...), append([]byte(nil), sim.EEPROM...)
		copy(sim.Flash[0x100:], []byte("another image"))
		copy(sim.EEPROM[10:], []byte("another network"))
		ctx, cancel := context.WithCancel(context.Background())
		n := 0
		sim.OnCommand = func(typ byte) {
			if typ == at {
				if n++; n == 20 {
					cancel()
				}
			}
		}
		r := newRigCtx(t, ctx, sim, Options{})
		if err := r.s.Restore(bk, RestoreOptions{Confirm: bk.M.FactoryMAC}); err == nil {
			t.Fatalf("0x%02X: not interrupted", at)
		}
		sim.OnCommand = nil
		_ = r.s.Close()
		if sim.LastBoot() != "bootloader" {
			t.Fatalf("0x%02X: interrupted, the chip booted %q", at, sim.LastBoot())
		}
		r = newRig(t, sim, Options{})
		if err := r.s.Restore(bk, RestoreOptions{Confirm: bk.M.FactoryMAC}); err != nil {
			t.Fatalf("0x%02X: again: %v", at, err)
		}
		r.close(t)
		if string(sim.Flash) != string(want) || string(sim.EEPROM) != string(wantE) {
			t.Fatalf("0x%02X: not restored", at)
		}
	}
}
