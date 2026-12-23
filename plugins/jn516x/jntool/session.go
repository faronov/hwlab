package jntool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
)

// ROMBaud is the speed of a freshly reset bootloader.
const ROMBaud = 38400

// Conn is an open serial line.
type Conn struct {
	Link jnbl.Link
	// SetBaud changes the host port's speed.
	SetBaud func(int) error
	Close   func() error
}

// Options of a session.
type Options struct {
	// Baud is the speed the session switches to once after identifying
	// the chip (ROMBaud: none).
	Baud int
	// Timeout bounds one answer.
	Timeout time.Duration
	// Wait is how long the chip id is asked for after the entry (the user
	// resetting the board by hand needs longer).
	Wait time.Duration
	// Extension is the path of NXP's flash programmer extension.
	Extension string
	// ExtensionBytes, when set, replaces reading Extension (the simulator).
	ExtensionBytes []byte
	// AnyExtension runs an extension file of another SHA-256 than
	// KnownExtensionSHA256 (never in the read-only build).
	AnyExtension bool
	// Image is the intended flash image (without its .bin prefix) info
	// compares the application with; nil: none.
	Image []byte
	Log   io.Writer
}

// DefaultExtension is where OpenLumi's jntools package installs NXP's
// extension (package/utils/jntools/Makefile: /usr/share/iot/).
const DefaultExtension = "/usr/share/iot/FlashProgrammerExtension_JN5169.bin"

// Session is one bootloader session: the entry, the chip, the link speed.
type Session struct {
	Chip  *jnbl.Chip
	cl    *jnbl.Client
	conn  Conn
	entry Entry
	o     Options
	baud  int
	// ExtensionSHA is the SHA-256 of the extension used, if any.
	ExtensionSHA string
	ctx          context.Context
}

func (s *Session) logf(format string, a ...any) {
	if s.o.Log != nil {
		_, _ = fmt.Fprintf(s.o.Log, format+"\n", a...)
	}
}

// ErrNoBootloader means the chip did not answer at 38400 Bd.
var ErrNoBootloader = errors.New("no answer from the JN516x bootloader at 38400 Bd")

// Open enters the bootloader through entry, finds it at 38400 Bd and
// identifies the chip. The caller must call Close, which returns the chip
// to its application, also after an error of a later step.
func Open(ctx context.Context, conn Conn, entry Entry, o Options) (*Session, error) {
	if o.Baud == 0 {
		o.Baud = ROMBaud
	}
	if o.Timeout == 0 {
		o.Timeout = time.Second
	}
	if o.Wait == 0 {
		o.Wait = 5 * time.Second
	}
	s := &Session{conn: conn, entry: entry, o: o, baud: ROMBaud, ctx: ctx}
	s.cl = jnbl.New(conn.Link)
	s.cl.Timeout = o.Timeout
	s.cl.SetContext(ctx)
	if m, ok := entry.(*Manual); ok && m.Reset == nil {
		m.Reset = func() error { return s.cl.Reset() }
	}
	if err := s.enter(ctx); err != nil {
		return s, err
	}
	var err error
	if s.Chip, err = jnbl.Identify(s.cl, o.Timeout); err != nil {
		return s, fmt.Errorf("identify: %w", err)
	}
	return s, nil
}

// enter resets into the bootloader and asks for the chip id at 38400 Bd
// only: bytes sent at another speed leave a real bootloader waiting for
// the rest of a garbled message.
func (s *Session) enter(ctx context.Context) error {
	if err := s.entry.Bootloader(ctx); err != nil {
		return fmt.Errorf("bootloader entry (%s): %w", s.entry, err)
	}
	if err := s.hostBaud(ROMBaud); err != nil {
		return err
	}
	deadline := time.Now().Add(s.o.Wait)
	for {
		if _, _, err := s.cl.ChipID(300 * time.Millisecond); err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w (entry %s): check that nothing else holds the port and that this board's JN5169 is on it", ErrNoBootloader, s.entry)
		}
		if err := sleep(ctx, 200*time.Millisecond); err != nil {
			return err
		}
	}
}

func (s *Session) hostBaud(b int) error {
	if s.conn.SetBaud == nil {
		if b != ROMBaud {
			return errors.New("this port cannot change its speed")
		}
		return nil
	}
	if err := s.conn.SetBaud(b); err != nil {
		return fmt.Errorf("set the port to %d Bd: %w", b, err)
	}
	s.baud = b
	time.Sleep(5 * time.Millisecond)
	return s.cl.Flush()
}

// Fast switches the link to Options.Baud, once per session. When the chip
// does not answer at the new speed, an entry that can reset the chip starts
// a fresh bootloader and the session goes on at 38400 Bd.
func (s *Session) Fast() error {
	b := s.o.Baud
	if b == s.baud || b == ROMBaud {
		return nil
	}
	if err := s.cl.SetBaud(b); err != nil {
		return fmt.Errorf("SET_BAUD %d: %w", b, err)
	}
	if err := s.hostBaud(b); err != nil {
		return err
	}
	if _, _, err := s.cl.ChipID(s.o.Timeout); err == nil {
		s.logf("link at %d Bd", b)
		return s.cl.SelectFlash(jnbl.FlashInternal)
	}
	if !s.entry.CanReset() {
		return fmt.Errorf("no answer at %d Bd: reset the chip into the bootloader again and use --baud %d", b, ROMBaud)
	}
	s.logf("no answer at %d Bd: resetting into the bootloader and going on at %d Bd", b, ROMBaud)
	if err := s.enter(s.ctx); err != nil {
		return err
	}
	return s.cl.SelectFlash(jnbl.FlashInternal)
}

// Close returns the bootloader to 38400 Bd and the chip to its application
// and closes the port. It does not depend on the session's context, so it
// runs after an interrupt too.
func (s *Session) Close() error {
	s.cl.SetContext(context.Background())
	var errs []error
	if s.baud != ROMBaud && s.Chip != nil {
		if err := s.cl.SetBaud(ROMBaud); err == nil {
			errs = append(errs, s.hostBaud(ROMBaud))
		}
	}
	errs = append(errs, s.entry.Application())
	if s.conn.Close != nil {
		errs = append(errs, s.conn.Close())
	}
	return errors.Join(errs...)
}

// PortHolders lists the processes (other than this one) that have port
// open, from procRoot (/proc). It fails when it cannot see a process's
// open files (not root): the check must not pass by not looking.
func PortHolders(procRoot, port string) ([]int, error) {
	want := map[string]bool{port: true}
	if r, err := filepath.EvalSymlinks(port); err == nil {
		want[r] = true
	}
	ents, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, err
	}
	self := os.Getpid()
	var out []int
	hidden := 0
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		fds, err := os.ReadDir(filepath.Join(procRoot, e.Name(), "fd"))
		if errors.Is(err, os.ErrNotExist) {
			continue // the process ended meanwhile
		}
		if err != nil {
			hidden++
			continue
		}
		for _, fd := range fds {
			t, err := os.Readlink(filepath.Join(procRoot, e.Name(), "fd", fd.Name()))
			if err == nil && want[t] {
				out = append(out, pid)
				break
			}
		}
	}
	if hidden > 0 && len(out) == 0 {
		return nil, fmt.Errorf("the open files of %d processes are not readable (run as root)", hidden)
	}
	return out, nil
}

// ProcessName is the command name of pid (for messages).
func ProcessName(procRoot string, pid int) string {
	b, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "comm"))
	if err != nil {
		return "?"
	}
	return string(trimNL(b))
}

func trimNL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}
