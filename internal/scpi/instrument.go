package scpi

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultTimeout bounds one instrument reply.
	DefaultTimeout = 5 * time.Second
	// MaxBlock bounds one binary block; larger replies are refused.
	MaxBlock = 64 << 20
	maxLine  = 1 << 20
	maxScan  = 32
)

var (
	// maxTransfer bounds one reply that keeps arriving, however slowly.
	maxTransfer = 5 * time.Minute
	// maxResync bounds how long a query waits for the end of an earlier reply.
	maxResync = 30 * time.Second
)

// ErrCutOff is returned for a reply that was still arriving when maxTransfer
// was over.
var ErrCutOff = fmt.Errorf("%w: the reply had not ended after the longest time allowed", ErrTimeout)

// ErrOutOfSync is returned by a query that was not sent, because the instrument
// may still answer an earlier one.
var ErrOutOfSync = errors.New("scpi: an earlier reply was given up and has not ended yet, the query was not sent: try again later or open the instrument again")

// Instrument is one SCPI endpoint. Calls are serialised, so concurrent users
// cannot interleave a command with another call's reply.
type Instrument struct {
	// Timeout bounds every reply; set before use.
	Timeout time.Duration

	mu    sync.Mutex
	t     Transport
	buf   []byte
	stale int
	// pendingTerm is set when a binary block's trailing newline did not
	// arrive in time; the next reply strips a leading terminator if it does.
	pendingTerm bool
	// limit ends the reply that is being read, whatever arrives.
	limit time.Time
	// late is set when a reply was given up: the rest of it can still arrive
	// and must not be taken for the next one. See resync.
	late bool
	idn  string // the reply to *IDN?
	// lateIDN counts the replies to *IDN? that were given up.
	lateIDN int
}

// errReply is a reply that breaks its own format; the rest is still coming.
type errReply struct{ error }

func badReply(format string, a ...any) error { return errReply{fmt.Errorf(format, a...)} }

// giveUp is called when the reply to cmd failed.
func (i *Instrument) giveUp(cmd string, err error) {
	i.buf, i.late = nil, true
	if strings.EqualFold(strings.TrimSpace(cmd), idnQuery) {
		i.lateIDN++
	}
	var bad errReply
	if errors.As(err, &bad) { // the transport saw nothing wrong
		i.recoverTransport()
	}
}

// NewInstrument wraps a transport. The instrument owns it from now on.
func NewInstrument(t Transport) *Instrument {
	return &Instrument{t: t, Timeout: DefaultTimeout}
}

// Describe names the endpoint.
func (i *Instrument) Describe() string { return i.t.Describe() }

// Close closes the transport.
func (i *Instrument) Close() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.t.Close()
}

// StaleBytes counts reply bytes that arrived without a pending query and were
// dropped; a non-zero value means an earlier reply was not fully consumed.
func (i *Instrument) StaleBytes() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.stale
}

// checkText refuses text that could smuggle a second message.
func checkText(cmd string) error {
	if strings.TrimSpace(cmd) == "" {
		return errors.New("empty SCPI command")
	}
	for _, r := range cmd {
		if r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("SCPI command contains control character %#x: send one message per call", r)
		}
	}
	return nil
}

// IsQuery reports whether every ";"-separated message of cmd is a query: its
// header (the first word, before any parameters) ends with "?". A compound
// message that mixes a setting with a query is a command, so it cannot pass as
// a safe read.
func IsQuery(cmd string) bool {
	if checkText(cmd) != nil {
		return false
	}
	var seg strings.Builder
	var quote rune
	ok := func() bool {
		s := strings.TrimSpace(seg.String())
		seg.Reset()
		if k := strings.IndexAny(s, " \t"); k >= 0 {
			s = s[:k]
		}
		return strings.HasSuffix(s, "?")
	}
	for _, r := range cmd {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
			seg.WriteRune(r)
		case r == '"' || r == '\'':
			quote = r
			seg.WriteRune(r)
		case r == ';':
			if !ok() {
				return false
			}
		default:
			seg.WriteRune(r)
		}
	}
	return quote == 0 && ok()
}

const idnQuery = "*IDN?"

// resync gets past a reply that was given up. On a byte stream nothing says
// which query a reply belongs to, and the old one can come at any time. But the
// instrument answers in order, so what follows its identification, asked for
// now, is new. That fails while the instrument is still busy with the old one.
// Without a stream (USBTMC) the transport has cleared the instrument.
func (i *Instrument) resync() error {
	d, ok := i.t.(Drainer)
	if !i.late || !ok {
		i.late = false
		return nil
	}
	if i.idn == "" {
		return ErrOutOfSync // nothing to recognise it by
	}
	d.Drain()
	i.limit = time.Now().Add(maxResync)
	if err := i.t.Write([]byte(idnQuery + "\n")); err != nil {
		return err
	}
	i.lateIDN++
	i.buf = nil
	for seen := 0; ; {
		b, err := i.pull(time.Now().Add(i.Timeout))
		if err != nil {
			i.buf = nil
			if errors.Is(err, ErrTimeout) && !errors.Is(err, ErrCutOff) && seen > 0 {
				break // an identification that was given up never came
			}
			if errors.Is(err, ErrTimeout) {
				return ErrOutOfSync
			}
			return err
		}
		i.buf = append(i.buf, b...)
		for {
			k := bytes.Index(i.buf, []byte(i.idn))
			if k < 0 {
				i.buf = i.buf[max(0, len(i.buf)-len(i.idn)):]
				break
			}
			rest := bytes.TrimLeft(i.buf[k+len(i.idn):], " \t\r")
			if len(rest) == 0 {
				i.buf = i.buf[k:] // its end is still to come
				break
			}
			if rest[0] == '\n' {
				seen++
			}
			i.buf = rest
		}
		if seen >= i.lateIDN {
			break
		}
	}
	i.buf, i.late, i.lateIDN, i.pendingTerm = nil, false, 0, false
	return nil
}

// query sends a message that expects a reply.
func (i *Instrument) query(cmd string) error {
	if err := checkText(cmd); err != nil {
		return err
	}
	if err := i.resync(); err != nil {
		return err
	}
	return i.send(cmd)
}

// send sends a message as it is: a setting has to get through also when an
// earlier reply is still missing.
func (i *Instrument) send(cmd string) error {
	if err := checkText(cmd); err != nil {
		return err
	}
	if len(i.buf) > 0 {
		i.stale += len(i.buf)
		i.buf = i.buf[:0]
	}
	i.limit = time.Now().Add(maxTransfer)
	return i.t.Write([]byte(strings.TrimRight(cmd, " ") + "\n"))
}

// Command sends a message that expects no reply.
func (i *Instrument) Command(cmd string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.send(cmd)
}

// Query sends a message and returns its single-line reply.
func (i *Instrument) Query(cmd string) (string, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if err := i.query(cmd); err != nil {
		return "", err
	}
	line, err := i.readLine(time.Now().Add(i.Timeout))
	if err != nil {
		i.giveUp(cmd, err)
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(cmd), err)
	}
	return strings.TrimSpace(line), nil
}

// QueryBinary sends a message whose reply is an IEEE 488.2 block and returns
// the block payload. A short prefix before the "#" (some instruments echo a
// header such as "DAT2,") is returned separately.
func (i *Instrument) QueryBinary(cmd string) (data []byte, prefix string, err error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if err := i.query(cmd); err != nil {
		return nil, "", err
	}
	deadline := time.Now().Add(i.Timeout)
	data, prefix, err = i.readBlock(&deadline)
	if err != nil {
		i.giveUp(cmd, err)
		return nil, "", fmt.Errorf("%s: %w", strings.TrimSpace(cmd), err)
	}
	return data, prefix, nil
}

// QueryRaw sends a message and collects everything the instrument returns
// until it has been silent for idle. It serves replies without a length header
// (some screenshot commands) and is bounded by max bytes.
func (i *Instrument) QueryRaw(cmd string, idle time.Duration, max int) ([]byte, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if err := i.query(cmd); err != nil {
		return nil, err
	}
	var out []byte
	first := true
	for len(out) < max {
		wait := idle
		if first {
			wait = i.Timeout
		}
		b, err := i.fill(time.Now().Add(wait))
		if err != nil {
			if errors.Is(err, ErrTimeout) && !errors.Is(err, ErrCutOff) && !first {
				return out, nil
			}
			return nil, i.rawFailed(cmd, len(out), err)
		}
		first = false
		out = append(out, b...)
	}
	return nil, i.rawFailed(cmd, len(out), fmt.Errorf("reply exceeds %d bytes", max))
}

// QueryRawUntil sends a message and collects bytes until end returns the
// completed length (>= 0). Unlike QueryRaw it never performs an idle read after
// the reply, which is important for USBTMC instruments that do not honour read
// deadlines: an extra blocked read can leave the driver wedged.
func (i *Instrument) QueryRawUntil(cmd string, end func([]byte) int, max int) ([]byte, error) {
	return i.QueryRawUntilAccept(cmd, end, nil, max)
}

// QueryRawUntilAccept is QueryRawUntil with a timeout fallback: when the read
// times out, accept(out) may return the length of data that is already a
// complete reply (for example an image that ends at IEND and never sends the
// optional terminator), and that data is returned without error.
func (i *Instrument) QueryRawUntilAccept(cmd string, end, accept func([]byte) int, max int) ([]byte, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if err := i.query(cmd); err != nil {
		return nil, err
	}
	var out []byte
	for len(out) < max {
		b, err := i.fill(time.Now().Add(i.Timeout))
		if err != nil {
			if accept != nil && errors.Is(err, ErrTimeout) {
				if n := accept(out); n >= 0 {
					if n > len(out) {
						n = len(out)
					}
					// The reply was accepted without its optional terminator;
					// track a late terminator so the next reply strips it.
					i.pendingTerm = true
					return out[:n], nil
				}
			}
			return nil, i.rawFailed(cmd, len(out), err)
		}
		out = append(out, b...)
		if n := end(out); n >= 0 {
			if n > len(out) {
				n = len(out)
			}
			return out[:n], nil
		}
	}
	return nil, i.rawFailed(cmd, len(out), fmt.Errorf("reply exceeds %d bytes", max))
}

// rawFailed gives up a raw reply of which n bytes had arrived. They are not
// returned: without an end nobody can tell that they are not all.
func (i *Instrument) rawFailed(cmd string, n int, err error) error {
	i.recoverTransport()
	i.giveUp(cmd, err)
	return fmt.Errorf("%s: %w (%d bytes of an incomplete reply were discarded)", strings.TrimSpace(cmd), err, n)
}

// recoverTransport calls a transport's reset hook after an interrupted reply.
func (i *Instrument) recoverTransport() {
	if r, ok := i.t.(Recoverer); ok {
		_ = r.Recover()
	}
}

// fill returns the next chunk, from the leftover buffer first, stripping a
// pending terminator left by an earlier binary block whose terminator read
// timed out.
func (i *Instrument) fill(deadline time.Time) ([]byte, error) {
	for {
		b := i.buf
		i.buf = nil
		if len(b) == 0 {
			var err error
			b, err = i.pull(deadline)
			if err != nil {
				return nil, err
			}
		}
		if i.pendingTerm {
			b = trimTermBytes(b)
			if len(b) == 0 {
				continue
			}
			i.pendingTerm = false
		}
		if len(b) == 0 {
			continue
		}
		return b, nil
	}
}

// pull reads one chunk from the transport.
func (i *Instrument) pull(deadline time.Time) ([]byte, error) {
	left := min(time.Until(deadline), time.Until(i.limit))
	if left <= 0 {
		// The deadline expired between chunks, so no transport Read ran and
		// its own timeout recovery could not either. Reset the transfer so
		// the scope is not left mid-reply.
		i.recoverTransport()
		return nil, i.timeout()
	}
	tmp := make([]byte, 32<<10)
	n, err := i.t.Read(tmp, left)
	if n > 0 {
		return tmp[:n], nil
	}
	if errors.Is(err, ErrTimeout) {
		return nil, i.timeout()
	}
	return nil, err
}

// timeout tells silence from a reply that ran into the overall limit.
func (i *Instrument) timeout() error {
	if !time.Now().Before(i.limit) {
		return ErrCutOff
	}
	return ErrTimeout
}

// more appends the next transport chunk to the buffer.
func (i *Instrument) more(deadline time.Time) error {
	b, err := i.pull(deadline)
	if err != nil {
		return err
	}
	i.buf = append(i.buf, b...)
	return nil
}

// moreUntil appends the next transport chunk and extends deadline by Timeout:
// a binary reply that keeps making progress can take longer than one Timeout
// in total, while silence for longer than Timeout still fails.
func (i *Instrument) moreUntil(deadline *time.Time) error {
	b, err := i.pull(*deadline)
	if err != nil {
		return err
	}
	i.buf = append(i.buf, b...)
	*deadline = time.Now().Add(i.Timeout)
	return nil
}

func (i *Instrument) needUntil(n int, deadline *time.Time) error {
	for len(i.buf) < n {
		if err := i.moreUntil(deadline); err != nil {
			return err
		}
	}
	return nil
}

func (i *Instrument) readLine(deadline time.Time) (string, error) {
	return i.readLineWith(func() error { return i.more(deadline) })
}

func (i *Instrument) readLineProgress(deadline *time.Time) (string, error) {
	return i.readLineWith(func() error { return i.moreUntil(deadline) })
}

func (i *Instrument) readLineWith(next func() error) (string, error) {
	for {
		if !i.skipStrayTerm() {
			if k := bytes.IndexByte(i.buf, '\n'); k >= 0 {
				line := string(i.buf[:k])
				i.buf = i.buf[k+1:]
				return strings.TrimRight(line, "\r"), nil
			}
			if len(i.buf) > maxLine {
				return "", badReply("reply line exceeds 1 MiB without a terminator")
			}
		}
		if err := next(); err != nil {
			return "", err
		}
	}
}

func (i *Instrument) readBlock(deadline *time.Time) ([]byte, string, error) {
	for {
		if !i.skipStrayTerm() {
			if bytes.IndexByte(i.buf, '#') >= 0 {
				break
			}
			if len(i.buf) > maxScan {
				return nil, "", badReply("reply is not a binary block (no \"#\" in the first %d bytes: %q)", maxScan, printable(i.buf))
			}
			if k := bytes.IndexByte(i.buf, '\n'); k >= 0 {
				return nil, "", badReply("reply is not a binary block: %q", printable(i.buf[:k]))
			}
		}
		if err := i.moreUntil(deadline); err != nil {
			return nil, "", err
		}
	}
	k := bytes.IndexByte(i.buf, '#')
	prefix := string(i.buf[:k])
	i.buf = i.buf[k+1:]
	if err := i.needUntil(1, deadline); err != nil {
		return nil, "", err
	}
	nd := i.buf[0]
	i.buf = i.buf[1:]
	if nd == '0' { // indefinite length: runs to the terminator
		line, err := i.readLineProgress(deadline)
		return []byte(line), prefix, err
	}
	if nd < '1' || nd > '9' {
		return nil, "", badReply("binary block header: bad digit count %q", nd)
	}
	digits := int(nd - '0')
	if err := i.needUntil(digits, deadline); err != nil {
		return nil, "", err
	}
	size, err := strconv.Atoi(string(i.buf[:digits]))
	if err != nil || size < 0 {
		return nil, "", badReply("binary block header: bad length %q", printable(i.buf[:digits]))
	}
	if size > MaxBlock {
		return nil, "", badReply("binary block of %d bytes exceeds the %d byte limit", size, MaxBlock)
	}
	i.buf = i.buf[digits:]
	if err := i.needUntil(size, deadline); err != nil {
		return nil, "", fmt.Errorf("binary block cut short (want %d bytes, have %d): %w", size, len(i.buf), err)
	}
	data := append([]byte(nil), i.buf[:size]...)
	i.buf = i.buf[size:]
	i.consumeTerminator(*deadline)
	return data, prefix, nil
}

// trimTerm consumes leading CR/LF bytes of the read buffer and reports
// whether any were removed.
func (i *Instrument) trimTerm() bool {
	removed, _ := i.trimTermInfo()
	return removed
}

// trimTermInfo consumes leading CR/LF bytes and reports whether any were
// removed and whether an LF was among them.
func (i *Instrument) trimTermInfo() (removed, sawLF bool) {
	for len(i.buf) > 0 && (i.buf[0] == '\r' || i.buf[0] == '\n') {
		if i.buf[0] == '\n' {
			sawLF = true
		}
		i.buf = i.buf[1:]
		removed = true
	}
	return removed, sawLF
}

func trimTermBytes(b []byte) []byte {
	for len(b) > 0 && (b[0] == '\r' || b[0] == '\n') {
		b = b[1:]
	}
	return b
}

// skipStrayTerm discards a terminator left over from an earlier binary block
// whose terminator read timed out. It reports true while the pending
// terminator still hides the start of the reply (the buffer is empty).
func (i *Instrument) skipStrayTerm() bool {
	if !i.pendingTerm {
		return false
	}
	i.trimTerm()
	if len(i.buf) == 0 {
		return true
	}
	i.pendingTerm = false
	return false
}

// consumeTerminator removes the CR/LF that ends a binary block reply. The
// scope sends it as a short message after the block data and it is usually
// already buffered; the short read is bounded by 150 ms and the query
// deadline. A timeout is not an error: the block is complete and the caller
// keeps it. If the terminator arrives later, pendingTerm makes the next reply
// strip it instead of mistaking it for data.
func (i *Instrument) consumeTerminator(deadline time.Time) {
	if i.finishTerminator() {
		return
	}
	if time.Now().Before(deadline) {
		short := time.Now().Add(150 * time.Millisecond)
		if short.After(deadline) {
			short = deadline
		}
		if err := i.more(short); err == nil {
			if i.finishTerminator() {
				return
			}
		}
	}
	i.pendingTerm = true
}

// finishTerminator consumes CR/LF bytes already in the buffer and reports
// whether the terminator is complete. It reports false only when the buffer is
// empty and no terminator byte is present yet. When only CR was consumed and
// nothing follows, the LF may still be in the next chunk, so pendingTerm keeps
// it from being read as the next reply.
func (i *Instrument) finishTerminator() bool {
	removed, sawLF := i.trimTermInfo()
	if sawLF || len(i.buf) > 0 {
		i.pendingTerm = false
		return true
	}
	if removed {
		i.pendingTerm = true
		return true
	}
	return false
}

func printable(b []byte) string {
	if len(b) > 40 {
		b = b[:40]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e {
			return '.'
		}
		return r
	}, string(b))
}

// IDN is a parsed *IDN? reply.
type IDN struct {
	Manufacturer string
	Model        string
	Serial       string
	Firmware     string
	Raw          string
}

// ParseIDN splits the four comma-separated fields of an *IDN? reply; missing
// fields stay empty, extra fields stay in Firmware.
func ParseIDN(s string) IDN {
	s = strings.TrimSpace(s)
	f := strings.SplitN(s, ",", 4)
	for k := range f {
		f[k] = strings.TrimSpace(f[k])
	}
	idn := IDN{Raw: s}
	if len(f) > 0 {
		idn.Manufacturer = f[0]
	}
	if len(f) > 1 {
		idn.Model = f[1]
	}
	if len(f) > 2 {
		idn.Serial = f[2]
	}
	if len(f) > 3 {
		idn.Firmware = f[3]
	}
	return idn
}

// Identify queries *IDN?.
func (i *Instrument) Identify() (IDN, error) {
	s, err := i.Query(idnQuery)
	if err != nil {
		return IDN{}, err
	}
	if s == "" {
		return IDN{}, errors.New("*IDN? returned an empty reply")
	}
	i.mu.Lock()
	i.idn = s
	i.mu.Unlock()
	return ParseIDN(s), nil
}

// ErrorQueue reads one entry of the standard error queue (code 0 = empty).
func (i *Instrument) ErrorQueue() (code int, msg string, err error) {
	return i.ErrorQueueOf("", "", nil)
}

// ErrorQueueOf reads the error or event queue at query (empty means
// :SYSTem:ERRor?) and returns the first entry that ok does not accept as
// "nothing to report" (nil ok means code 0). pre, when set, is queried first
// to release pending events. Replies may hold several code,"message" pairs,
// comma- or newline-separated.
func (i *Instrument) ErrorQueueOf(pre, query string, ok func(code int, msg string) bool) (code int, msg string, err error) {
	if pre != "" {
		if _, err := i.Query(pre); err != nil {
			return 0, "", err
		}
	}
	if query == "" {
		query = ":SYSTem:ERRor?"
	}
	reply, err := i.Query(query)
	if err != nil {
		return 0, "", err
	}
	events, complete := parseErrorEvents(reply)
	if ok == nil {
		ok = func(code int, _ string) bool { return code == 0 }
	}
	for _, e := range events {
		if !ok(e.code, e.msg) {
			return e.code, e.msg, nil
		}
	}
	if !complete || len(events) == 0 {
		return 0, strings.TrimSpace(reply), fmt.Errorf("unparseable error queue reply %q", reply)
	}
	return 0, events[0].msg, nil
}

type errorEvent struct {
	code int
	msg  string
}

// parseErrorEvents reads the code,"message" pairs of an error or event queue
// reply. complete is false when the reply holds no pair at all or ends in
// something else; the pairs before that are returned all the same. A quoted
// message may contain commas and doubled quotes ("" for one literal quote);
// unquoted messages may contain commas (a comma followed by another numeric
// code and comma starts the next pair); a bare code is accepted with an empty
// message (some instruments answer 0 for an empty queue).
func parseErrorEvents(s string) (events []errorEvent, complete bool) {
	var out []errorEvent
	for {
		s = strings.TrimLeft(s, " \t\r\n,")
		if s == "" {
			return out, len(out) > 0
		}
		start := 0
		if s[0] == '-' || s[0] == '+' {
			start = 1
		}
		n := start
		for n < len(s) && s[n] >= '0' && s[n] <= '9' {
			n++
		}
		if n == start {
			return out, false
		}
		code, err := strconv.Atoi(s[:n])
		if err != nil {
			return out, false
		}
		s = strings.TrimLeft(s[n:], " \t")
		if s == "" {
			out = append(out, errorEvent{code, ""})
			continue
		}
		if s[0] == '\r' || s[0] == '\n' {
			out = append(out, errorEvent{code, ""})
			s = s[1:]
			continue
		}
		if s[0] != ',' {
			return out, false
		}
		s = strings.TrimLeft(s[1:], " \t")
		if s == "" || s[0] == '\r' || s[0] == '\n' {
			out = append(out, errorEvent{code, ""})
			if s != "" {
				s = s[1:]
			}
			continue
		}
		if s[0] == '"' {
			msg, rest, ok := parseQuotedMessage(s[1:])
			if !ok {
				return out, false
			}
			out = append(out, errorEvent{code, msg})
			rest = strings.TrimLeft(rest, " \t")
			if rest == "" {
				return out, true
			}
			if rest[0] != ',' && rest[0] != '\r' && rest[0] != '\n' {
				return out, false
			}
			s = rest[1:]
			continue
		}
		// Unquoted message: to the end of the line, or to a comma that starts
		// the next code,message pair.
		end := len(s)
		for i := 0; i < len(s); i++ {
			if s[i] == '\r' || s[i] == '\n' {
				end = i
				break
			}
			if s[i] == ',' && startsEventPair(s[i+1:]) {
				end = i
				break
			}
		}
		out = append(out, errorEvent{code, strings.TrimSpace(s[:end])})
		if end == len(s) {
			return out, true
		}
		s = s[end+1:]
	}
}

// parseQuotedMessage reads a quoted message body after the opening quote and
// returns the text (with "" unescaped to ") and the remainder after the
// closing quote.
func parseQuotedMessage(s string) (msg, rest string, ok bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '"' {
			b.WriteByte(s[i])
			continue
		}
		if i+1 < len(s) && s[i+1] == '"' {
			b.WriteByte('"')
			i++
			continue
		}
		return b.String(), s[i+1:], true
	}
	return "", "", false
}

// startsEventPair reports whether s starts with a numeric code followed by a
// comma, which makes a preceding comma a separator between events rather than
// part of an unquoted message.
func startsEventPair(s string) bool {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digits := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == digits {
		return false
	}
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i < len(s) && s[i] == ','
}
