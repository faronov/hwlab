// Command jn516x-tool backs up, verifies and restores the flash and EEPROM
// of an NXP JN516x over its serial bootloader, standalone (no hwlab core).
// Made for the JN5169 of the OpenLumi gateways (Xiaomi DGNWG05LM, Aqara
// ZHWG11LM): the bootloader is entered through their GPIOs as OpenLumi's
// jnflash does. Build: CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"go.bug.st/serial"

	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
	"github.com/faronov/hwlab/plugins/jn516x/jntool"
)

const usage = `jn516x-tool: back up, verify and restore a JN516x (flash and EEPROM)

  jn516x-tool info    [options]
  jn516x-tool backup  [options] [--eeprom on|auto|off] [--allow-no-backup] DIR
  jn516x-tool verify  [options] BACKUP
  jn516x-tool check   BACKUP          (offline: the files against the manifest)
  jn516x-tool restore [options] [--no-eeprom] --confirm-restore FACTORY_MAC BACKUP
  jn516x-tool flash   [options] (--backup DIR [--retry] | --no-backup) --sha256 HEX [--board B] IMAGE
                      (restore and flash: not in the read-only build)

flash replaces the firmware with IMAGE (an NXP .bin) and erases the EEPROM
(the old network): a fresh start. It needs IMAGE's SHA-256 from another
source than the file (--sha256, the guide's line for the board) and an
image complete by its own header, and this chip's backup as restore would
take it (with the EEPROM, the chip's flash still equal to it), or
--no-backup (no way back). After an interrupted flash, --retry with the
same backup checks it again and goes on only when the flash holds no
application, an incomplete one, or this image interrupted (its first block
torn, or bytes still erased) (info --image IMAGE --sha256 HEX says which);
never over the image already verified, another complete application, or
this image's header over different programmed bytes (a failed write or
another application: restore the verified backup first).
--board auto (default: /tmp/sysinfo/board_name) refuses an image whose RF
settings are not the board's (xiaomi,dgnwg05lm: JN5169-001-M00;
aqara,zhwg11lm: ZHWG11LM SKY66112); --any-image skips the check. Then the
new firmware is asked for its version at 115200 Bd (--no-probe: not).

BACKUP is a backup's .bin, its .json, or a directory with one backup.
backup reads the flash twice and the EEPROM twice; the reads must agree;
without the EEPROM it fails unless --eeprom auto or off. It also writes
SHA256SUMS, for sha256sum -c on another machine. Nothing but restore
writes to the chip. Every command ends with the chip reset into its
application (also after an error or Ctrl-C); a failure there fails it.

Options:
  --port P          serial port (default /dev/ttymxc1)
  --entry E         openlumi (default: GPIO 40 MISO, GPIO 41 RESET, as
                    OpenLumi's jnflash) or manual (you reset the chip
                    with MISO held low)
  --baud B          speed after the chip is found at 38400 Bd: 38400,
                    115200, 500000 or 1000000 (default)
  --extension F     NXP's FlashProgrammerExtension_JN5169.bin for the
                    EEPROM (default /usr/share/iot/..., as installed by
                    OpenLumi's jntools; not distributed with this tool).
                    Only that file (sha256 3a703b62...) is run; another
                    needs --any-extension (not in the read-only build)
  --force           run although another process holds the port

Exit status: 0 ok, 1 error, 2 usage, 3 read protected (no backup
possible), 4 verify found a difference, 5 the chip could not be returned
to its application (it may still be in its bootloader: run info once
more, or power the device off and on), whatever else happened.
Hardware access needs root; check does not.
verify reads the chip again in a new bootloader session: the firmware ran
in between and may have saved records (a ZiGate does at start), so a
correct backup can differ from it; backup's two matching reads, check and
sha256sum -c of the copy are what prove a backup.
Test only: --port sim runs against a simulated JN5169 (--sim-crp: read
protected, --sim-native-eeprom: the bootloader serves the EEPROM,
--sim-no-extension: no NXP extension).
`

type common struct {
	port, entry, extension string
	baud                   int
	force                  bool
	simCRP, simNativeEEP   bool
	simNoExt               bool
	anyExtension           bool
}

func (c *common) register(fs *flag.FlagSet) {
	fs.StringVar(&c.port, "port", "/dev/ttymxc1", "")
	fs.StringVar(&c.entry, "entry", "openlumi", "")
	fs.IntVar(&c.baud, "baud", 1000000, "")
	fs.StringVar(&c.extension, "extension", jntool.DefaultExtension, "")
	fs.BoolVar(&c.force, "force", false, "")
	fs.BoolVar(&c.simCRP, "sim-crp", false, "")
	fs.BoolVar(&c.simNativeEEP, "sim-native-eeprom", false, "")
	fs.BoolVar(&c.simNoExt, "sim-no-extension", false, "")
	if !readOnly {
		fs.BoolVar(&c.anyExtension, "any-extension", false, "")
	}
}

type exitErr struct {
	code int
	err  error
}

func (e *exitErr) Error() string { return e.err.Error() }

func main() {
	if len(os.Args) < 2 {
		_, _ = fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	err := run(os.Args[1], os.Args[2:], os.Stdout, os.Stderr)
	if err == nil {
		return
	}
	code := 1
	var ee *exitErr
	if errors.As(err, &ee) {
		code = ee.code
	}
	_, _ = fmt.Fprintln(os.Stderr, "jn516x-tool:", err)
	os.Exit(code)
}

// moveFlags puts flags before positional arguments (flag stops at the first
// positional one).
func moveFlags(fs *flag.FlagSet, args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		flags = append(flags, a)
		name := strings.TrimLeft(a, "-")
		if strings.Contains(name, "=") {
			continue
		}
		if f := fs.Lookup(name); f != nil {
			if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
				continue
			}
			if i+1 < len(args) {
				flags = append(flags, args[i+1])
				i++
			}
		}
	}
	return append(flags, pos...)
}

func run(cmd string, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var c common
	c.register(fs)
	eeprom := fs.String("eeprom", "on", "")
	allowNo := fs.Bool("allow-no-backup", false, "")
	noEEP := fs.Bool("no-eeprom", false, "")
	confirm := fs.String("confirm-restore", "", "")
	var fo flashFlags
	fs.StringVar(&fo.backup, "backup", "", "")
	fs.BoolVar(&fo.noBackup, "no-backup", false, "")
	fs.StringVar(&fo.board, "board", "auto", "")
	fs.BoolVar(&fo.anyImage, "any-image", false, "")
	fs.BoolVar(&fo.noProbe, "no-probe", false, "")
	fs.StringVar(&fo.sha256, "sha256", "", "")
	fs.BoolVar(&fo.retry, "retry", false, "")
	infoImage := fs.String("image", "", "")
	switch cmd {
	case "info", "backup", "verify":
	case "restore", "flash":
		if readOnly {
			return &exitErr{2, fmt.Errorf("this is the read-only build: it has no %s (nor any other write)", cmd)}
		}
	case "check":
		// Offline: the backup's files against its manifest, no port.
		if len(args) != 1 {
			return &exitErr{2, errors.New("check takes the backup directory")}
		}
		bk, err := jntool.LoadBackup(args[0])
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "%s: flash %s%s match the manifest (chip %s, factory MAC %s)\n", bk.Path, bk.M.SHA256,
			map[bool]string{true: " and EEPROM " + bk.M.EEPROMSHA, false: " (no EEPROM copy)"}[bk.EEPROM != nil], bk.M.Chip, bk.M.FactoryMAC)
		return nil
	case "-h", "--help", "help":
		_, _ = fmt.Fprint(stdout, usage)
		return nil
	default:
		_, _ = fmt.Fprint(stderr, usage)
		return &exitErr{2, fmt.Errorf("unknown command %q", cmd)}
	}
	if err := fs.Parse(moveFlags(fs, args)); err != nil {
		return &exitErr{2, err}
	}
	want := map[string]int{"info": 0, "backup": 1, "verify": 1, "restore": 1, "flash": 1}[cmd]
	if fs.NArg() != want {
		_, _ = fmt.Fprint(stderr, usage)
		return &exitErr{2, fmt.Errorf("%s takes %d argument(s)", cmd, want)}
	}
	if c.port != "sim" && euid() != 0 {
		return &exitErr{1, errors.New("hardware access needs root (the GPIOs and the port); check works without")}
	}
	if _, ok := jnbl.Bauds[c.baud]; !ok {
		return &exitErr{2, fmt.Errorf("--baud %d: want 38400, 115200, 250000, 500000 or 1000000", c.baud)}
	}
	var bk *jntool.Backup
	if cmd == "verify" || cmd == "restore" {
		var err error
		if bk, err = jntool.LoadBackup(fs.Arg(0)); err != nil {
			return err
		}
	}
	var fl *flashPlan
	if cmd == "flash" {
		var err error
		if fl, err = fo.plan(fs.Arg(0), c.port == "sim"); err != nil {
			return err
		}
	}
	var intended []byte
	if *infoImage != "" {
		if cmd != "info" {
			return &exitErr{2, errors.New("--image is info's (flash takes the image as its argument)")}
		}
		var err error
		if intended, err = intendedImage(*infoImage, fo.sha256); err != nil {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	conn, entry, o, err := c.open(stderr)
	if err != nil {
		return err
	}
	o.Log = stderr
	o.Image = intended
	s, err := jntool.Open(ctx, conn, entry, o)
	if err == nil {
		if cmd == "flash" {
			err = flash(s, fl, stdout)
		} else {
			err = c.command(cmd, s, fs, bk, *eeprom, *allowNo, *noEEP, *confirm, stdout)
		}
	}
	// The chip back in its application (MISO high, a RESET pulse) is part
	// of every command: a failure there fails the command.
	if cerr := s.Close(); cerr != nil {
		// Takes precedence: the gateway's Zigbee chip may not run.
		cerr = fmt.Errorf("the chip may still be in its bootloader (run info once more, or power the device off and on): %w", cerr)
		if err != nil {
			cerr = errors.Join(err, cerr)
		}
		return &exitErr{5, cerr}
	}
	if err == nil && cmd == "flash" && !fo.noProbe && c.port != "sim" {
		return probe(c.port, stdout)
	}
	return err
}

func (c *common) command(cmd string, s *jntool.Session, fs *flag.FlagSet, bk *jntool.Backup, eeprom string, allowNo, noEEP bool, confirm string, stdout io.Writer) error {
	switch cmd {
	case "info":
		printInfo(stdout, s.Info())
		return nil
	case "backup":
		m, path, err := s.Backup(fs.Arg(0), jntool.BackupOptions{EEPROM: eeprom, AllowNoBackup: allowNo, Port: c.port})
		if errors.Is(err, jntool.ErrReadProtected) {
			return &exitErr{3, fmt.Errorf("%w. Flashing it erases what is there for good; to go on without a way back, run backup with --allow-no-backup (records the chip, no data)", err)}
		}
		if err != nil {
			return err
		}
		if m.NoBackup != "" {
			_, _ = fmt.Fprintf(stdout, "NO BACKUP: %s\nrecorded in %s\n", m.NoBackup, path)
			return nil
		}
		_, _ = fmt.Fprintf(stdout, "backup of the %s (factory MAC %s) in %s\nflash  %s  sha256 %s (two reads agree)\n", m.Chip, m.FactoryMAC, fs.Arg(0), m.File, m.SHA256)
		if m.EEPROMFile != "" {
			_, _ = fmt.Fprintf(stdout, "EEPROM %s  sha256 %s (two reads agree)\n", m.EEPROMFile, m.EEPROMSHA)
		} else {
			_, _ = fmt.Fprintf(stdout, "EEPROM NOT backed up: %s\n", m.EEPROMSkip)
		}
		_, _ = fmt.Fprintf(stdout, "manifest %s.json\nIt holds the network key and frame counters: copy it off the device, never share it.\n", m.File)
		return nil
	case "verify":
		r, err := s.Verify(bk)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "flash:  %s (sha256 %s)\n", map[bool]string{true: "matches the backup", false: "DIFFERS from the backup"}[r.FlashMatches], r.FlashSHA)
		ok := r.FlashMatches
		if r.EEPROMChecked {
			_, _ = fmt.Fprintf(stdout, "EEPROM: %s (sha256 %s)\n", map[bool]string{true: "matches the backup", false: "DIFFERS from the backup"}[r.EEPROMMatches], r.EEPROMSHA)
			ok = ok && r.EEPROMMatches
		} else {
			_, _ = fmt.Fprintf(stdout, "EEPROM: %s\n", r.EEPROMNote)
		}
		if !ok {
			return &exitErr{4, errors.New("the chip differs from the backup")}
		}
		return nil
	case "restore":
		return restore(s, bk, confirm, noEEP, stdout)
	}
	return nil
}

// intendedImage reads an image for info --image: its SHA-256 from
// another source (--sha256) and complete by its own header.
func intendedImage(path, sum string) ([]byte, error) {
	if sum == "" {
		return nil, &exitErr{2, errors.New("--image needs --sha256 HEX (the guide's line for the board)")}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(b)
	if got := hex.EncodeToString(h[:]); got != strings.ToLower(strings.TrimSpace(sum)) {
		return nil, fmt.Errorf("%s has SHA-256 %s, not %s", path, got, sum)
	}
	im, err := jnbl.ParseImage(b, false)
	if err != nil {
		return nil, err
	}
	if err := jnbl.CheckApplication(im.Data); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return im.Data, nil
}

func printInfo(w io.Writer, in jntool.Info) {
	_, _ = fmt.Fprintf(w, "chip          %s (chip id %s, bootloader %s, firmware id %s)\n", in.Chip, in.ChipID, in.Bootloader, in.FirmwareID)
	_, _ = fmt.Fprintf(w, "flash         %d KiB, RAM %d KiB, EEPROM %d bytes\n", in.FlashBytes>>10, in.RAMBytes>>10, in.EEPROMBytes)
	_, _ = fmt.Fprintf(w, "factory MAC   %s\ncustomer MAC  %s\n", in.FactoryMAC, in.CustomerMAC)
	_, _ = fmt.Fprintf(w, "protection    %s\n", in.CRP)
	if in.Readable {
		_, _ = fmt.Fprintf(w, "backup        possible\n")
	} else {
		_, _ = fmt.Fprintf(w, "backup        NOT possible: %s\n", in.Why)
	}
	_, _ = fmt.Fprintf(w, "EEPROM access %s\n", in.EEPROM)
	_, _ = fmt.Fprintf(w, "application   %s\n", in.Application)
}

// Test hooks.
var (
	euid       = os.Geteuid
	procRoot   = "/proc"
	openSerial = openSerialPort
	simHook    func(*jnbl.Sim, *jntool.SimEntry)
)

type serialLink struct{ serial.Port }

func openSerialPort(port string) (jntool.Conn, error) {
	p, err := serial.Open(port, &serial.Mode{BaudRate: jntool.ROMBaud, DataBits: 8, Parity: serial.NoParity, StopBits: serial.OneStopBit})
	if err != nil {
		return jntool.Conn{}, fmt.Errorf("open %s: %w", port, err)
	}
	setBaud := func(b int) error {
		return p.SetMode(&serial.Mode{BaudRate: b, DataBits: 8, Parity: serial.NoParity, StopBits: serial.OneStopBit})
	}
	return jntool.Conn{Link: serialLink{p}, SetBaud: setBaud, Close: p.Close}, nil
}

func (l serialLink) ResetInput() error { return l.ResetInputBuffer() }

func (c *common) open(stderr io.Writer) (jntool.Conn, jntool.Entry, jntool.Options, error) {
	o := jntool.Options{Baud: c.baud, Extension: c.extension, Timeout: time.Second, AnyExtension: c.anyExtension}
	if c.port == "sim" {
		sim := jnbl.NewSim()
		sim.IndexProtected = c.simCRP
		if c.simNativeEEP {
			sim.BLVersion |= jnbl.CapEEPROM
		}
		sim.ManualReset(false)
		if _, err := os.Stat(c.extension); err != nil && !c.simNoExt {
			o.ExtensionBytes = jnbl.SimExtension()
		}
		conn := jntool.Conn{Link: sim, SetBaud: sim.SetBaud}
		entry := &jntool.SimEntry{Sim: sim}
		if simHook != nil {
			simHook(sim, entry)
		}
		return conn, entry, o, nil
	}
	if err := c.holders(); err != nil {
		return jntool.Conn{}, nil, o, err
	}
	var entry jntool.Entry
	switch c.entry {
	case "openlumi":
		e := jntool.NewOpenLumi()
		e.Log = stderr
		entry = e
	case "manual":
		entry = &jntool.Manual{Log: stderr}
		o.Wait = 60 * time.Second
	default:
		return jntool.Conn{}, nil, o, &exitErr{2, fmt.Errorf("--entry %q: want openlumi or manual", c.entry)}
	}
	conn, err := openSerial(c.port)
	if err != nil {
		return jntool.Conn{}, nil, o, err
	}
	// Again with the port open (exclusively): a holder that came meanwhile
	// stops it before the GPIOs are touched.
	if err := c.holders(); err != nil {
		if conn.Close != nil {
			_ = conn.Close()
		}
		return jntool.Conn{}, nil, o, err
	}
	return conn, entry, o, nil
}

// holders refuses the port while another process has it open; it fails
// closed: without /proc nothing is known, so nothing is done.
func (c *common) holders() error {
	if c.force {
		return nil
	}
	holders, err := jntool.PortHolders(procRoot, c.port)
	if err != nil {
		return fmt.Errorf("cannot check which processes hold %s (%w): refusing; --force skips the check", c.port, err)
	}
	if len(holders) == 0 {
		return nil
	}
	var names []string
	for _, p := range holders {
		names = append(names, fmt.Sprintf("%d (%s)", p, jntool.ProcessName(procRoot, p)))
	}
	return fmt.Errorf("%s is held by %s: stop it first (zigbee2mqtt, zesp, the hub...), or --force", c.port, strings.Join(names, ", "))
}
