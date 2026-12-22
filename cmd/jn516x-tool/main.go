// Command jn516x-tool backs up, verifies and restores the flash and EEPROM
// of an NXP JN516x over its serial bootloader, standalone (no hwlab core).
// Made for the JN5169 of the OpenLumi gateways (Xiaomi DGNWG05LM, Aqara
// ZHWG11LM): the bootloader is entered through their GPIOs as OpenLumi's
// jnflash does. Build: CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7.
package main

import (
	"context"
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
  jn516x-tool backup  [options] [--eeprom auto|on|off] [--allow-no-backup] DIR
  jn516x-tool verify  [options] BACKUP
  jn516x-tool restore [options] [--no-eeprom] --confirm-restore FACTORY_MAC BACKUP

BACKUP is a backup's .bin, its .json, or a directory with one backup.
backup reads the flash twice and the EEPROM twice; the reads must agree.
Nothing but restore writes to the chip. Every command ends with the chip
reset into its application (also after an error or Ctrl-C).

Options:
  --port P          serial port (default /dev/ttymxc1)
  --entry E         openlumi (default: GPIO 40 MISO, GPIO 41 RESET, as
                    OpenLumi's jnflash) or manual (you reset the chip
                    with MISO held low)
  --baud B          speed after the chip is found at 38400 Bd: 38400,
                    115200, 500000 or 1000000 (default)
  --extension F     NXP's FlashProgrammerExtension_JN5169.bin for the
                    EEPROM (default /usr/share/iot/..., as installed by
                    OpenLumi's jntools; not distributed with this tool)
  --force           run although another process holds the port

Exit status: 0 ok, 1 error, 2 usage, 3 read protected (no backup
possible), 4 verify found a difference.
Test only: --port sim runs against a simulated JN5169 (--sim-crp: read
protected, --sim-native-eeprom: the bootloader serves the EEPROM).
`

type common struct {
	port, entry, extension string
	baud                   int
	force                  bool
	simCRP, simNativeEEP   bool
}

func (c *common) register(fs *flag.FlagSet) {
	fs.StringVar(&c.port, "port", "/dev/ttymxc1", "")
	fs.StringVar(&c.entry, "entry", "openlumi", "")
	fs.IntVar(&c.baud, "baud", 1000000, "")
	fs.StringVar(&c.extension, "extension", jntool.DefaultExtension, "")
	fs.BoolVar(&c.force, "force", false, "")
	fs.BoolVar(&c.simCRP, "sim-crp", false, "")
	fs.BoolVar(&c.simNativeEEP, "sim-native-eeprom", false, "")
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
	eeprom := fs.String("eeprom", "auto", "")
	allowNo := fs.Bool("allow-no-backup", false, "")
	noEEP := fs.Bool("no-eeprom", false, "")
	confirm := fs.String("confirm-restore", "", "")
	switch cmd {
	case "info", "backup", "verify", "restore":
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
	want := map[string]int{"info": 0, "backup": 1, "verify": 1, "restore": 1}[cmd]
	if fs.NArg() != want {
		_, _ = fmt.Fprint(stderr, usage)
		return &exitErr{2, fmt.Errorf("%s takes %d argument(s)", cmd, want)}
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	conn, entry, o, err := c.open(stderr)
	if err != nil {
		return err
	}
	o.Log = stderr
	s, err := jntool.Open(ctx, conn, entry, o)
	defer func() {
		if cerr := s.Close(); cerr != nil {
			_, _ = fmt.Fprintln(stderr, "jn516x-tool:", cerr)
		}
	}()
	if err != nil {
		return err
	}
	switch cmd {
	case "info":
		printInfo(stdout, s.Info())
		return nil
	case "backup":
		m, path, err := s.Backup(fs.Arg(0), jntool.BackupOptions{EEPROM: *eeprom, AllowNoBackup: *allowNo, Port: c.port})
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
		if err := s.Restore(bk, jntool.RestoreOptions{Confirm: *confirm, NoEEPROM: *noEEP}); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "restored %s onto the %s (factory MAC %s): flash%s read back equal\n", bk.Path, s.Chip.Name, bk.M.FactoryMAC,
			map[bool]string{true: " and EEPROM", false: ""}[bk.EEPROM != nil && !*noEEP])
		return nil
	}
	return nil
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
}

type serialLink struct{ serial.Port }

func (l serialLink) ResetInput() error { return l.ResetInputBuffer() }

func (c *common) open(stderr io.Writer) (jntool.Conn, jntool.Entry, jntool.Options, error) {
	o := jntool.Options{Baud: c.baud, Extension: c.extension, Timeout: time.Second}
	if c.port == "sim" {
		sim := jnbl.NewSim()
		sim.IndexProtected = c.simCRP
		if c.simNativeEEP {
			sim.BLVersion |= jnbl.CapEEPROM
		}
		sim.ManualReset(false)
		if _, err := os.Stat(c.extension); err != nil {
			o.ExtensionBytes = jnbl.SimExtension()
		}
		conn := jntool.Conn{Link: sim, SetBaud: sim.SetBaud}
		return conn, &jntool.SimEntry{Sim: sim}, o, nil
	}
	if !c.force {
		if holders, err := jntool.PortHolders("/proc", c.port); err == nil && len(holders) > 0 {
			var names []string
			for _, p := range holders {
				names = append(names, fmt.Sprintf("%d (%s)", p, jntool.ProcessName("/proc", p)))
			}
			return jntool.Conn{}, nil, o, fmt.Errorf("%s is held by %s: stop it first (zigbee2mqtt, zesp, the hub...), or --force", c.port, strings.Join(names, ", "))
		}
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
	p, err := serial.Open(c.port, &serial.Mode{BaudRate: jntool.ROMBaud, DataBits: 8, Parity: serial.NoParity, StopBits: serial.OneStopBit})
	if err != nil {
		return jntool.Conn{}, nil, o, fmt.Errorf("open %s: %w", c.port, err)
	}
	setBaud := func(b int) error {
		return p.SetMode(&serial.Mode{BaudRate: b, DataBits: 8, Parity: serial.NoParity, StopBits: serial.OneStopBit})
	}
	return jntool.Conn{Link: serialLink{p}, SetBaud: setBaud, Close: p.Close}, entry, o, nil
}
