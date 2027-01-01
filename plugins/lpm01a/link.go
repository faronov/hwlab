package lpm01a

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/serialio"
	"github.com/faronov/hwlab/internal/usbserial"
	"github.com/faronov/hwlab/plugins/lpm01a/protocol"
)

// readSlice bounds one read, so that cancellation is noticed.
const readSlice = 50 * time.Millisecond

// maxLine bounds a line of the shell; longer input is not text.
const maxLine = 4096

// link is one connection to a board. It is used by one goroutine at a time: the
// holder of the unit, or the running capture.
type link struct {
	u    *unit
	port usbserial.Port
	name string
	t    timing
	rx   []byte // received and not used yet
	buf  [16 * 1024]byte

	boardID, firmware string
	version           protocol.Version
	versionKnown      bool
	host              bool // host control was taken

	// dead is why this connection is not used any more. After an answer that
	// did not come in time a late one could be taken for that of the next
	// command, so that ends a connection too.
	dead error
}

var errHanging = errors.New("a serial write did not return and may still reach the board")

// write sends bytes within the time limit.
func (l *link) write(ctx context.Context, b []byte) error {
	if l.dead != nil {
		return l.dead
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		n, _, err := serialio.WriteAll(l.port, b)
		if err != nil {
			err = fmt.Errorf("serial write (%d of %d bytes): %w", n, len(b), err)
		}
		done <- err
	}()
	timer := time.NewTimer(l.t.write)
	defer timer.Stop()
	select {
	case l.dead = <-done:
	case <-timer.C:
		// The port now belongs to that write: it is closed when it returns.
		l.dead = errHanging
		l.u.hanging.Add(1)
		go func() {
			<-done
			_ = l.port.Close()
			l.u.hanging.Add(-1)
		}()
	}
	return l.dead
}

// read waits up to readSlice for input and appends it to rx.
func (l *link) read() (n int, err error) {
	if l.dead != nil {
		return 0, l.dead
	}
	n, err = l.port.Read(l.buf[:])
	l.rx = append(l.rx, l.buf[:n]...)
	if err != nil {
		l.dead = fmt.Errorf("serial read: %w", err)
	}
	return n, l.dead
}

// line returns the next line before the deadline, "" and no error after it.
func (l *link) line(ctx context.Context, deadline time.Time) (s string, ok bool, err error) {
	for {
		if i := bytes.IndexByte(l.rx, '\n'); i >= 0 {
			s, l.rx = string(l.rx[:i]), append([]byte(nil), l.rx[i+1:]...)
			if s = strings.TrimSpace(s); s != "" {
				return s, true, nil
			}
			continue
		}
		if len(l.rx) > maxLine {
			l.rx = nil
		}
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		if time.Now().After(deadline) {
			return "", false, nil
		}
		if _, err := l.read(); err != nil {
			return "", false, err
		}
	}
}

// drain discards input until the line has been quiet for a moment, at most for
// a second.
func (l *link) drain() { l.listen(func([]byte) bool { return false }) }

// listen is drain that ends early when found recognises the last input. It
// returns what found said.
func (l *link) listen(found func([]byte) bool) bool {
	last := l.rx
	l.rx = nil
	quiet, limit := time.Now().Add(2*readSlice), time.Now().Add(time.Second)
	for now := time.Now(); now.Before(quiet) && now.Before(limit) && !found(last); now = time.Now() {
		n, err := l.read()
		if err != nil {
			break
		}
		if n > 0 {
			quiet = time.Now().Add(2 * readSlice)
		}
		last = append(last, l.rx...)
		last = last[max(0, len(last)-maxLine):]
		l.rx = nil
	}
	return found(last)
}

// refusal is an "err" answer.
type refusal struct{ cmd, text string }

func (r *refusal) Error() string {
	return strings.TrimSuffix(fmt.Sprintf("the board refused %q: %s", r.cmd, r.text), ": ")
}

// command sends one command and returns what its acknowledgement says.
func (l *link) command(ctx context.Context, cmd string) (string, error) {
	if err := l.write(ctx, protocol.Encode(cmd)); err != nil {
		return "", err
	}
	deadline := time.Now().Add(l.t.answer)
	var skipped []string
	for {
		s, ok, err := l.line(ctx, deadline)
		if err == nil && !ok {
			err = fmt.Errorf("no answer to %q within %s", cmd, l.t.answer)
			if skipped = append(skipped, strings.TrimSpace(string(l.rx[:min(len(l.rx), 80)]))); strings.Join(skipped, "") != "" {
				err = fmt.Errorf("%w, only %q", err, skipped)
			}
		}
		if err != nil {
			if l.dead == nil {
				l.dead = err
			}
			return "", err
		}
		kind, value := protocol.ParseAnswer(cmd, s)
		switch kind {
		case protocol.Ack:
			return value, nil
		case protocol.Refused:
			// "On following lines, a description of the error can be sent" (4.2.3).
			text := []string{value}
			for end := time.Now().Add(3 * readSlice); ; {
				s, ok, err := l.line(ctx, end)
				if err != nil || !ok {
					break
				}
				text = append(text, s)
			}
			return "", &refusal{cmd, strings.TrimSpace(strings.Join(text, " "))}
		}
		if len(skipped) < 5 {
			skipped = append(skipped, s[:min(len(s), 80)])
		}
	}
}

// query is command for an answer with data, which may follow on later lines.
// complete says when there is enough of it; nil takes any text. What came is
// returned also when it was not enough.
func (l *link) query(ctx context.Context, cmd string, complete func(string) bool) (string, error) {
	if complete == nil {
		complete = func(s string) bool { return s != "" }
	}
	v, err := l.command(ctx, cmd)
	for end := time.Now().Add(l.t.more); err == nil && !complete(v); {
		var s string
		var ok bool
		if s, ok, err = l.line(ctx, end); !ok {
			break
		}
		v = strings.TrimSpace(v + " " + s)
	}
	return v, err
}

// connect opens the port of a unit and makes sure that a PowerShield is there.
// The first thing it sends is "powershield", which the manual gives for finding
// the board among serial ports (table 5).
func (p *Plugin) connect(ctx context.Context, u *unit) (*link, error) {
	ports, err := p.ports()
	if err != nil {
		return nil, err
	}
	info, ok := ports[u.id]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "lpm01a device %q not found (is it plugged in?)", u.id)
	}
	port, err := p.open(info.Name)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", info.Name, err)
	}
	l := &link{u: u, port: port, name: info.Name, t: p.t}
	if err := l.greet(ctx); err != nil {
		l.close()
		return nil, fmt.Errorf("%s: %w", info.Name, err)
	}
	return l, nil
}

func (l *link) greet(ctx context.Context) error {
	if err := l.port.SetReadTimeout(readSlice); err != nil {
		return err
	}
	// An acquisition of a session that was killed may still be running. Only
	// a stream that is clearly one of a PowerShield gets a command.
	if l.listen(protocol.IsStream) {
		if err := l.write(ctx, protocol.Encode(protocol.CmdStop)); err != nil {
			return err
		}
		l.drain()
	}
	var err error
	if l.boardID, err = l.query(ctx, protocol.CmdIdentify, nil); err != nil {
		return fmt.Errorf("this does not answer like a PowerShield (other STM32 devices have the same USB id): %w", err)
	}
	if l.firmware, err = l.query(ctx, protocol.CmdVersion, nil); err != nil {
		return err
	}
	l.version, l.versionKnown = protocol.ParseVersion(l.firmware)
	return nil
}

// takeControl makes the board a slave of the host, which every command but
// those of greet and "status" needs (4.3). Its buttons stop working.
func (l *link) takeControl(ctx context.Context) error {
	if l.host {
		return nil
	}
	if l.versionKnown && l.version.Before(protocol.PowerControl) {
		return status.Errorf(codes.FailedPrecondition, "firmware %s has no command to switch the output (pwr, since %s): update the board (UM2269, section 8)", l.version, protocol.PowerControl)
	}
	// What a board answers that is under host control already, after a session
	// that was killed, is not documented. If this refusal matters, the next
	// command is refused as well.
	var r *refusal
	if _, err := l.command(ctx, protocol.CmdHostControl); err != nil && !errors.As(err, &r) {
		return err
	}
	// An acquisition that a killed session left running would mix its data with
	// the answers. What an idle board says to "stop" is skipped.
	if err := l.write(ctx, protocol.Encode(protocol.CmdStop)); err != nil {
		return err
	}
	l.drain()
	l.host = true
	return nil
}

// close gives the port back without waiting long: closing a port with pending
// output can block.
func (l *link) close() {
	if errors.Is(l.dead, errHanging) {
		return
	}
	done := make(chan struct{})
	go func() { _ = l.port.Close(); close(done) }()
	timer := time.NewTimer(l.t.write)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}
