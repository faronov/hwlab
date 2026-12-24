package jntool

import (
	"bytes"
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

// An image with an RF module name, as zigate-jn5169-firmware's variants.
func imageWith(variant string) []byte {
	im := jnbl.SimImage(0x6000)
	if variant != "" {
		copy(im[0x4000:], variant)
	}
	return im
}

func TestFlashEraseTheOldNetworkAndWritesTheImage(t *testing.T) {
	sim := jnbl.NewSim()
	bk, _ := backupOf(t, sim)
	r := newRig(t, sim, Options{})
	im := imageWith("JN5169-001-M00 ETSI")
	res, err := r.s.Flash(im, FlashOptions{Backup: bk, Board: "xiaomi,dgnwg05lm", SHA256: shaHex(im)})
	if err != nil {
		t.Fatal(err)
	}
	r.close(t)
	if !res.Verified || !res.EEPROMErased || res.Variant != "JN5169-001-M00 ETSI" {
		t.Fatalf("%+v", res)
	}
	if !bytes.Equal(sim.Flash[:len(im)-4], im[4:]) || !jnbl.Blank(sim.Flash[len(im)-4:]) {
		t.Fatal("flash is not the image")
	}
	if !jnbl.Blank(sim.EEPROM) {
		t.Fatal("the old network is still in the EEPROM")
	}
}

func TestFlashChecksEverythingBeforeTheErase(t *testing.T) {
	sim := jnbl.NewSim()
	bk, dir := backupOf(t, sim)
	flashOnly := *bk
	flashOnly.EEPROM = nil
	other := *bk
	other.M.FactoryMAC = "00:15:8D:00:09:09:09:09"
	shortEEPROM := *bk
	shortEEPROM.EEPROM = bk.EEPROM[:len(bk.EEPROM)-64]
	noHeader := *bk
	noHeader.Flash = append([]byte(nil), bk.Flash...)
	noHeader.Flash[0] ^= 0xFF
	m00, zh := imageWith("JN5169-001-M00 ETSI"), imageWith("ZHWG11LM SKY66112")
	wrongPart := append([]byte(nil), m00...)
	wrongPart[3] = 0x08
	for _, c := range []struct {
		what  string
		image []byte
		o     FlashOptions
		ext   string
	}{
		{"no backup, no --no-backup", m00, FlashOptions{Board: "xiaomi,dgnwg05lm"}, ""},
		{"another chip's backup", m00, FlashOptions{Backup: &other, Board: "xiaomi,dgnwg05lm"}, ""},
		{"a backup without the EEPROM", m00, FlashOptions{Backup: &flashOnly, Board: "xiaomi,dgnwg05lm"}, ""},
		{"the FEM image on the board without one", zh, FlashOptions{Backup: bk, Board: "xiaomi,dgnwg05lm"}, ""},
		{"the image without the FEM on the board with one", m00, FlashOptions{Backup: bk, Board: "aqara,zhwg11lm"}, ""},
		{"LEGACY on a gateway", imageWith(""), FlashOptions{Backup: bk, Board: "aqara,zhwg11lm"}, ""},
		{"an unknown board", m00, FlashOptions{Backup: bk, Board: "acme,box"}, ""},
		{"an image for another part", wrongPart, FlashOptions{Backup: bk, SkipBoardCheck: true}, ""},
		{"no extension", m00, FlashOptions{Backup: bk, Board: "xiaomi,dgnwg05lm"}, filepath.Join(dir, "none.bin")},
		{"no SHA-256", m00, FlashOptions{Backup: bk, Board: "xiaomi,dgnwg05lm", SHA256: "-"}, ""},
		{"another SHA-256", m00, FlashOptions{Backup: bk, Board: "xiaomi,dgnwg05lm", SHA256: shaHex(zh)}, ""},
		{"a truncated image (its own SHA-256)", m00[:0x1000], FlashOptions{Backup: bk, SkipBoardCheck: true}, ""},
		{"a padded image", append(append([]byte(nil), m00...), 0xFF, 0xFF, 0xFF, 0xFF), FlashOptions{Backup: bk, Board: "xiaomi,dgnwg05lm"}, ""},
		{"a backup whose EEPROM restore refuses", m00, FlashOptions{Backup: &shortEEPROM, Board: "xiaomi,dgnwg05lm"}, ""},
		{"a backup without a boot header", m00, FlashOptions{Backup: &noHeader, Board: "xiaomi,dgnwg05lm"}, ""},
	} {
		sim.Commands = map[byte]int{}
		o := Options{}
		if c.ext != "" {
			o.Extension = c.ext
		}
		r := newRig(t, sim, o)
		if c.o.SHA256 == "" {
			c.o.SHA256 = shaHex(c.image)
		}
		if c.o.SHA256 == "-" {
			c.o.SHA256 = ""
		}
		if _, err := r.s.Flash(c.image, c.o); err == nil {
			t.Fatalf("%s: flashed", c.what)
		}
		if written(sim) != 0 || sim.ChipErases != 0 {
			t.Fatalf("%s: changed the chip: %v", c.what, sim.Commands)
		}
		r.close(t)
	}
	// The chip changed since the backup.
	sim.Flash[0x48001] ^= 1
	sim.Commands = map[byte]int{}
	r := newRig(t, sim, Options{})
	if _, err := r.s.Flash(m00, FlashOptions{Backup: bk, Board: "xiaomi,dgnwg05lm", SHA256: shaHex(m00)}); err == nil || written(sim) != 0 {
		t.Fatalf("flashed over a flash that is not the backup's: %v", err)
	}
	r.close(t)
}

func TestAnInterruptedFlashLeavesNoBootableImage(t *testing.T) {
	for _, at := range []byte{jnbl.MsgEEPROMErase, jnbl.MsgFlashProgram} {
		sim := jnbl.NewSim()
		bk, _ := backupOf(t, sim)
		im := imageWith("ZHWG11LM SKY66112")
		ctx, cancel := context.WithCancel(context.Background())
		n := 0
		sim.OnCommand = func(typ byte) {
			if typ == at {
				if n++; n == 1+int(at&1)*20 {
					cancel()
				}
			}
		}
		r := newRigCtx(t, ctx, sim, Options{})
		if _, err := r.s.Flash(im, FlashOptions{Backup: bk, Board: "aqara,zhwg11lm", SHA256: shaHex(im)}); err == nil {
			t.Fatalf("0x%02X: not interrupted", at)
		}
		sim.OnCommand = nil
		_ = r.s.Close()
		if sim.LastBoot() != "bootloader" {
			t.Fatalf("0x%02X: interrupted, the chip booted %q", at, sim.LastBoot())
		}
		// The same command fails (the flash is not the backup's) and says
		// --retry; info says no application; --retry checks the backup
		// again and completes it.
		r = newRig(t, sim, Options{})
		if !strings.HasPrefix(r.s.Info().Application, "none") {
			t.Fatalf("0x%02X: info: %q", at, r.s.Info().Application)
		}
		if _, err := r.s.Flash(im, FlashOptions{Backup: bk, Board: "aqara,zhwg11lm", SHA256: shaHex(im)}); err == nil || !strings.Contains(err.Error(), "--retry") {
			t.Fatalf("0x%02X: again without --retry: %v", at, err)
		}
		other := *bk
		other.EEPROM = bk.EEPROM[:100]
		if _, err := r.s.Flash(im, FlashOptions{Backup: &other, Board: "aqara,zhwg11lm", SHA256: shaHex(im), Retry: true}); err == nil {
			t.Fatalf("0x%02X: --retry took a backup restore refuses", at)
		}
		if _, err := r.s.Flash(im, FlashOptions{Backup: bk, Board: "aqara,zhwg11lm", SHA256: shaHex(im), Retry: true}); err != nil {
			t.Fatalf("0x%02X: --retry: %v", at, err)
		}
		if !strings.HasPrefix(r.s.Info().Application, "present") {
			t.Fatalf("0x%02X: info after: %q", at, r.s.Info().Application)
		}
		// A chip with the image complete is no interrupted flash.
		if _, err := r.s.Flash(im, FlashOptions{Backup: bk, Board: "aqara,zhwg11lm", SHA256: shaHex(im), Retry: true}); err == nil || !strings.Contains(err.Error(), "nothing to repeat") {
			t.Fatalf("0x%02X: --retry over a bootable image: %v", at, err)
		}
		r.close(t)
	}
}

func TestAReadProtectedChipIsFlashedBlindOnlyWithoutABackup(t *testing.T) {
	sim := jnbl.NewSim()
	sim.IndexProtected = true
	r := newRig(t, sim, Options{})
	im := imageWith("JN5169-001-M00 ETSI")
	if _, err := r.s.Flash(im, FlashOptions{Board: "xiaomi,dgnwg05lm", SHA256: shaHex(im)}); !errors.Is(err, ErrReadProtected) {
		t.Fatalf("got %v", err)
	}
	res, err := r.s.Flash(im, FlashOptions{NoBackup: true, Board: "xiaomi,dgnwg05lm", SHA256: shaHex(im)})
	if err != nil || res.Verified || !res.EEPROMErased {
		t.Fatalf("%+v %v", res, err)
	}
	_ = r.s.Close()
	if !bytes.Equal(sim.Flash[:len(im)-4], im[4:]) {
		t.Fatal("not written")
	}
}

// The part id does not tell a JN5168 from a JN5164: what is erased could be
// neither checked nor restored.
func TestAReadProtectedJN5168IsNotFlashedBlind(t *testing.T) {
	sim := jnbl.NewSim()
	sim.ChipIDVal, sim.IndexProtected = 0x10408686, true
	r := newRig(t, sim, Options{})
	im := imageWith("JN5169-001-M00 ETSI")
	copy(im, []byte{0x07, 0x03, 0x00, 0x08}) // the firmware id of a JN5168
	_, err := r.s.Flash(im, FlashOptions{NoBackup: true, Board: "xiaomi,dgnwg05lm", SHA256: shaHex(im)})
	if err == nil || !strings.Contains(err.Error(), "JN5164") || sim.ChipErases+len(sim.SectorErases) != 0 {
		t.Fatalf("%v, %d erases", err, sim.ChipErases+len(sim.SectorErases))
	}
}

func TestDetectBoard(t *testing.T) {
	d := t.TempDir()
	old := BoardFiles
	t.Cleanup(func() { BoardFiles = old })
	BoardFiles = []string{filepath.Join(d, "board_name"), filepath.Join(d, "compatible")}
	if _, err := DetectBoard(); err == nil {
		t.Fatal("no board files")
	}
	_ = os.WriteFile(BoardFiles[1], []byte("aqara,zhwg11lm\x00fsl,imx6ull\x00"), 0o644)
	if b, err := DetectBoard(); err != nil || b != "aqara,zhwg11lm" {
		t.Fatalf("%q %v", b, err)
	}
	_ = os.WriteFile(BoardFiles[0], []byte("xiaomi,dgnwg05lm\n"), 0o644)
	if b, err := DetectBoard(); err != nil || b != "xiaomi,dgnwg05lm" {
		t.Fatalf("%q %v", b, err)
	}
}

// pipeLink answers GET_VERSION after a few boot frames.
type pipeLink struct {
	out   []byte
	asked int
}

func (p *pipeLink) Write(b []byte) (int, error) {
	if bytes.Equal(b, ZiGateFrame(0x0010, nil)) {
		if p.asked++; p.asked == 2 {
			// The restart frame, then the status and the version with the
			// trailing LQI byte.
			p.out = append(p.out, ZiGateFrame(0x8006, []byte{0})...)
			p.out = append(p.out, 0x55, 0x01)
			p.out = append(p.out, ziGateWithLQI(0x8010, []byte{0x00, 0x03, 0x03, 0x23}, 0xB4)...)
		}
	}
	return len(b), nil
}
func (p *pipeLink) Read(b []byte) (int, error)         { n := copy(b, p.out); p.out = p.out[n:]; return n, nil }
func (p *pipeLink) SetReadTimeout(time.Duration) error { return nil }
func (p *pipeLink) ResetInput() error                  { return nil }

// ziGateWithLQI is a ZiGate frame as the ZiGate sends it: the length
// counts the data, an LQI byte follows them.
func ziGateWithLQI(typ uint16, data []byte, lqi byte) []byte {
	f := ZiGateFrame(typ, data)
	return append(f[:len(f)-1], lqi, 0x03)
}

func TestProbeFirmware(t *testing.T) {
	old := ProbeTimeout
	ProbeTimeout = 5 * time.Second
	t.Cleanup(func() { ProbeTimeout = old })
	v, err := ProbeFirmware(&pipeLink{})
	if err != nil || v != "3.23" {
		t.Fatalf("%q %v", v, err)
	}
	var d ZiGateDeframer
	if m := d.Push(ziGateWithLQI(0x8010, []byte{0x00, 0x03, 0x03, 0x1e}, 0x10)); len(m) != 1 || m[0].Type != 0x8010 {
		t.Fatalf("%+v", m)
	}
	bad := ziGateWithLQI(0x8010, []byte{0x00, 0x03, 0x03, 0x1e}, 0x10)
	bad[6] ^= 0x20
	if m := d.Push(bad); len(m) != 0 {
		t.Fatal("a corrupt frame passed")
	}
}

// Only OpenLumi's extension (by SHA-256) is run; another file never reaches
// the chip's RAM unless asked for.
func TestOnlyTheKnownExtensionIsRun(t *testing.T) {
	sim := jnbl.NewSim()
	other := filepath.Join(t.TempDir(), "FlashProgrammerExtension_JN5169.bin")
	if err := os.WriteFile(other, jnbl.SimExtension(), 0o600); err != nil {
		t.Fatal(err)
	}
	r := newRig(t, sim, Options{Extension: other})
	if access, ok := r.s.EEPROMAccess(); ok || !strings.Contains(access, "not the known one") {
		t.Fatalf("%q", access)
	}
	_, _, err := r.s.Backup(filepath.Join(t.TempDir(), "bk"), BackupOptions{EEPROM: "on"})
	if err == nil || sim.Commands[jnbl.MsgRAMWrite] != 0 || sim.Commands[jnbl.MsgRun] != 0 {
		t.Fatalf("ran an unknown extension: %v %v", err, sim.Commands)
	}
	r.close(t)
	r = newRig(t, sim, Options{Extension: other, AnyExtension: true})
	if _, _, err := r.s.Backup(filepath.Join(t.TempDir(), "bk"), BackupOptions{EEPROM: "on"}); err != nil {
		t.Fatalf("with AnyExtension: %v", err)
	}
	r.close(t)
}

func TestTheDestinationMustBeNewWithRoom(t *testing.T) {
	sim := jnbl.NewSim()
	r := newRig(t, sim, Options{})
	full := t.TempDir()
	_ = os.WriteFile(filepath.Join(full, "old"), []byte("x"), 0o600)
	if _, _, err := r.s.Backup(full, BackupOptions{}); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("got %v", err)
	}
	old := freeSpace
	freeSpace = func(string) (int64, bool) { return 100 << 10, true }
	_, _, err := r.s.Backup(filepath.Join(t.TempDir(), "bk"), BackupOptions{})
	freeSpace = old
	if err == nil || !strings.Contains(err.Error(), "free") {
		t.Fatalf("got %v", err)
	}
	if sim.Commands[jnbl.MsgFlashRead] != 0 {
		t.Fatal("read before refusing")
	}
	r.close(t)
}

func TestACancelledPublishLeavesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &Session{ctx: ctx}
	dir := filepath.Join(t.TempDir(), "bk")
	if err := s.publish(dir, map[string][]byte{"a.bin": {1}, "a.bin.json": {2}}); err == nil {
		t.Fatal("published")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("left files behind")
	}
	s.ctx = context.Background()
	if err := s.publish(dir, map[string][]byte{"a.bin": {1}, "a.bin.json": {2}}); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 3 {
		t.Fatalf("%v", ents)
	}
}

// flash and restore take the same backups: one check (Restorable).
func TestFlashAndRestoreAgreeOnBackups(t *testing.T) {
	sim := jnbl.NewSim()
	bk, _ := backupOf(t, sim)
	shortEEPROM := *bk
	shortEEPROM.EEPROM = bk.EEPROM[:len(bk.EEPROM)-64]
	noHeader := *bk
	noHeader.Flash = append([]byte(nil), bk.Flash...)
	noHeader.Flash[0] ^= 0xFF
	short := *bk
	short.Flash = bk.Flash[:len(bk.Flash)-0x1000]
	m00 := imageWith("JN5169-001-M00 ETSI")
	for _, c := range []struct {
		what string
		b    *Backup
	}{{"short EEPROM", &shortEEPROM}, {"no boot header", &noHeader}, {"short flash", &short}} {
		sim.Commands = map[byte]int{}
		r := newRig(t, sim, Options{})
		_, ferr := r.s.Flash(m00, FlashOptions{Backup: c.b, Board: "xiaomi,dgnwg05lm", SHA256: shaHex(m00)})
		rerr := r.s.Restore(c.b, RestoreOptions{Confirm: c.b.M.FactoryMAC})
		r.close(t)
		if ferr == nil || rerr == nil || written(sim) != 0 || sim.ChipErases != 0 {
			t.Fatalf("%s: flash %v, restore %v", c.what, ferr, rerr)
		}
	}
}

// A write interrupted in the boot header's own block (written last) or an
// image corrupted under a complete header: --retry completes it; an
// unrelated valid application is never overwritten by --retry.
func TestRetryAfterAnInterruptedHeaderOrACorruptImage(t *testing.T) {
	im := imageWith("ZHWG11LM SKY66112")
	data := im[4:]
	for _, c := range []struct {
		what  string
		flash func(f []byte)
		state AppState
		retry bool
	}{
		{"12 bytes of the header block", func(f []byte) { fill(f); copy(f, data[:12]); copy(f[128:], data[128:]) }, AppPartial, true},
		{"56 bytes of the header block", func(f []byte) { fill(f); copy(f, data[:56]); copy(f[128:], data[128:]) }, AppPartial, true},
		// Another application with the same header and length, or a failed
		// write: nothing tells which, so it is not overwritten.
		{"corrupt contents under a full header", func(f []byte) { fill(f); copy(f, data); f[0x3000] ^= 0x5A }, AppCorrupt, false},
		{"the intended image, complete", func(f []byte) { fill(f); copy(f, data) }, AppIntended, false},
		{"an unrelated valid application", func(f []byte) { fill(f); copy(f, jnbl.SimImage(0x5000)[4:]) }, AppOther, false},
	} {
		sim := jnbl.NewSim()
		bk, _ := backupOf(t, sim)
		c.flash(sim.Flash)
		r := newRig(t, sim, Options{})
		if st, why := r.s.ClassifyApplication(data); st != c.state {
			t.Fatalf("%s: %v (%s), want %v", c.what, st, why, c.state)
		}
		_, err := r.s.Flash(im, FlashOptions{Backup: bk, Board: "aqara,zhwg11lm", SHA256: shaHex(im), Retry: true})
		if (err == nil) != c.retry {
			t.Fatalf("%s: --retry: %v", c.what, err)
		}
		if c.retry && !bytes.Equal(sim.Flash[:len(data)], data) {
			t.Fatalf("%s: not completed", c.what)
		}
		r.close(t)
	}
}

// A write torn in the image's first block (written last), after each of
// its 0–128 bytes, every higher block written: an interrupted write that
// --retry completes; all 128 bytes: the image. Both board images' layouts;
// real image files too where JN516X_IMAGES lists them (colon-separated).
func TestATornFirstBlockIsAnInterruptedWrite(t *testing.T) {
	images := map[string][]byte{
		"M00 (simulated)":      imageWith("JN5169-001-M00 ETSI"),
		"ZHWG11LM (simulated)": imageWith("ZHWG11LM SKY66112"),
	}
	for _, path := range filepath.SplitList(os.Getenv("JN516X_IMAGES")) {
		if path == "" {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		images[filepath.Base(path)] = b
	}
	for name, im := range images {
		data := im[4:]
		for j := 0; j <= jnbl.MaxChunk; j++ {
			sim := jnbl.NewSim()
			bk, _ := backupOf(t, sim)
			fill(sim.Flash)
			copy(sim.Flash[jnbl.MaxChunk:], data[jnbl.MaxChunk:])
			copy(sim.Flash, data[:j])
			r := newRig(t, sim, Options{})
			st, why := r.s.ClassifyApplication(data)
			want := map[bool]bool{true: st == AppIntended, false: st == AppAbsent || st == AppInvalid || st == AppPartial}[j == jnbl.MaxChunk]
			if !want {
				t.Fatalf("%s torn after %d bytes: %v (%s)", name, j, st, why)
			}
			// --retry over every prefix of the simulated layouts; a few of the
			// real files' (their writes are long).
			real := !strings.Contains(name, "simulated")
			if j < jnbl.MaxChunk && real && j%27 != 0 && j != 54 && j != 55 {
				// Not completed: the chip has no application to return to.
				if err := r.s.Close(); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if j < jnbl.MaxChunk {
				board := map[bool]string{true: "aqara,zhwg11lm", false: "xiaomi,dgnwg05lm"}[bytes.Contains(data, []byte("ZHWG11LM")) || strings.Contains(name, "ZHWG11LM")]
				_, err := r.s.Flash(im, FlashOptions{Backup: bk, Board: board, SHA256: shaHex(im), Retry: true, SkipBoardCheck: real})
				if err != nil || !bytes.Equal(sim.Flash[:len(data)], data) {
					t.Fatalf("%s torn after %d bytes: --retry: %v", name, j, err)
				}
			}
			r.close(t)
		}
	}
}

func fill(f []byte) {
	for i := range f {
		f[i] = 0xFF
	}
}
