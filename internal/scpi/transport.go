// Package scpi is a vendor-independent SCPI client: transports, IEEE 488.2
// framing, a command safety classifier, an oscilloscope semantic layer and the
// per-vendor profiles (Rigol, Siglent) that map it onto command strings.
package scpi

import (
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrTimeout is returned by Transport.Read when nothing arrived in time.
var ErrTimeout = errors.New("scpi: timeout waiting for the instrument")

// Transport moves raw bytes to and from an instrument.
type Transport interface {
	Write(p []byte) error
	// Read waits at most timeout for at least one byte.
	Read(p []byte, timeout time.Duration) (int, error)
	Close() error
	// Describe names the endpoint for messages and device properties.
	Describe() string
}

// Recoverer is implemented by transports that must reset an interrupted reply
// so the next command starts from a clean state (USBTMC aborts bulk-in and
// issues INITIATE_CLEAR). Instrument calls it when a reply deadline expires
// between chunks, where no transport Read runs and the transport's own error
// recovery cannot.
type Recoverer interface {
	Recover() error
}

// Drainer is implemented by byte streams (TCP, serial), on which the rest of a
// reply that was given up can still arrive. Instrument drains them and waits for
// the end of that reply before the next query.
type Drainer interface {
	Drain()
}

// drainLimit bounds a drain, also when the instrument never falls silent.
const drainLimit = 500 * time.Millisecond

// DrainStream discards input until it pauses for a moment.
func DrainStream(read func(p []byte, timeout time.Duration) (int, error)) {
	const idle = 50 * time.Millisecond
	buf := make([]byte, 8<<10)
	for limit := time.Now().Add(drainLimit); time.Now().Before(limit); {
		if n, err := read(buf, idle); err != nil || n == 0 {
			return
		}
	}
}

// DefaultPort is the raw SCPI socket port of LAN instruments.
const DefaultPort = "5025"

// Address kinds.
const (
	KindTCP    = "tcp"
	KindSerial = "serial"
	KindUSBTMC = "usbtmc"
)

// Addr is a parsed instrument address.
type Addr struct {
	Kind   string
	Target string // host:port or a device path
	Baud   int    // serial only
}

// String renders the address in the form ParseAddr accepts.
func (a Addr) String() string {
	switch a.Kind {
	case KindSerial:
		return fmt.Sprintf("serial:%s@%d", a.Target, a.Baud)
	case KindUSBTMC:
		return "usbtmc:" + a.Target
	default:
		return "tcp://" + a.Target
	}
}

// ParseAddr accepts tcp://host[:port], host[:port] (raw socket, port 5025),
// serial:/dev/ttyUSB0[@baud] and usbtmc:/dev/usbtmc0.
func ParseAddr(s string) (Addr, error) {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
		return Addr{}, errors.New("empty instrument address")
	case strings.HasPrefix(s, "serial:"):
		path := strings.TrimPrefix(s, "serial:")
		a := Addr{Kind: KindSerial, Target: path, Baud: 9600}
		if i := strings.LastIndex(path, "@"); i >= 0 {
			var baud int
			if _, err := fmt.Sscanf(path[i+1:], "%d", &baud); err != nil || baud <= 0 {
				return Addr{}, fmt.Errorf("serial address %q: bad baud rate", s)
			}
			a.Target, a.Baud = path[:i], baud
		}
		if a.Target == "" {
			return Addr{}, fmt.Errorf("serial address %q has no port", s)
		}
		return a, nil
	case strings.HasPrefix(s, "usbtmc:"):
		p := strings.TrimPrefix(s, "usbtmc:")
		if p == "" {
			return Addr{}, fmt.Errorf("usbtmc address %q has no device node", s)
		}
		return Addr{Kind: KindUSBTMC, Target: p}, nil
	}
	host := strings.TrimPrefix(s, "tcp://")
	if strings.Contains(host, "/") || host == "" {
		return Addr{}, fmt.Errorf("address %q: want tcp://host[:port], serial:<port>[@baud] or usbtmc:<node>", s)
	}
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(strings.Trim(host, "[]"), DefaultPort)
	}
	return Addr{Kind: KindTCP, Target: host}, nil
}

type tcpTransport struct {
	c    net.Conn
	desc string
}

// DialTCP connects a raw SCPI socket.
func DialTCP(hostport string, timeout time.Duration) (Transport, error) {
	c, err := net.DialTimeout("tcp", hostport, timeout)
	if err != nil {
		return nil, err
	}
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	return &tcpTransport{c: c, desc: "tcp://" + hostport}, nil
}

func (t *tcpTransport) Write(p []byte) error {
	_ = t.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := t.c.Write(p)
	return err
}

func (t *tcpTransport) Read(p []byte, timeout time.Duration) (int, error) {
	_ = t.c.SetReadDeadline(time.Now().Add(timeout))
	n, err := t.c.Read(p)
	var ne net.Error
	if n == 0 && errors.As(err, &ne) && ne.Timeout() {
		return 0, ErrTimeout
	}
	if n > 0 {
		return n, nil
	}
	return 0, err
}

func (t *tcpTransport) Close() error     { return t.c.Close() }
func (t *tcpTransport) Describe() string { return t.desc }

// Drain implements Drainer.
func (t *tcpTransport) Drain() { DrainStream(t.Read) }

// Recover discards what is left of an interrupted reply.
func (t *tcpTransport) Recover() error { t.Drain(); return nil }

type fileTransport struct {
	f        *os.File
	path     string
	desc     string
	chunkGap time.Duration
}

// defaultUSBTMCChunkGap spaces back-to-back 4000-byte requests. The
// DPO2024B's USB stack occasionally stalls on a burst of requests with no gap
// at all (~2e-4 per request); 0.5 ms reduced that to 0 errors in 667,938
// requests (600 four-channel 200 us/div captures).
const defaultUSBTMCChunkGap = 500 * time.Microsecond

// usbtmcChunkGapEnv overrides the gap in milliseconds (0 disables it).
const usbtmcChunkGapEnv = "HWLAB_USBTMC_CHUNK_GAP_MS"

func usbtmcChunkGapFromEnv() (time.Duration, error) {
	v, ok := os.LookupEnv(usbtmcChunkGapEnv)
	if !ok || strings.TrimSpace(v) == "" {
		return defaultUSBTMCChunkGap, nil
	}
	ms, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || ms < 0 || math.IsNaN(ms) || math.IsInf(ms, 0) || ms > 3600*1000 {
		return 0, fmt.Errorf("%s=%q: want milliseconds between 0 and 3600000", usbtmcChunkGapEnv, v)
	}
	return time.Duration(ms * float64(time.Millisecond)), nil
}

// OpenUSBTMC opens a Linux usbtmc device node and locks it exclusively so a
// second process cannot interleave commands on the same instrument.
func OpenUSBTMC(path string) (Transport, error) {
	gap, err := usbtmcChunkGapFromEnv()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	if err := lockUSBTMC(f); err != nil {
		_ = f.Close()
		if _, ours := openNodes.Load(path); ours && errors.Is(err, errNodeInUse) {
			err = errors.New("this hwlab plugin still has the device open: an earlier operation has not ended yet")
		}
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	openNodes.Store(path, true)
	return &fileTransport{f: f, path: path, desc: "usbtmc:" + path, chunkGap: gap}, nil
}

// openNodes holds the usbtmc nodes that this process has locked.
var openNodes sync.Map

var errNodeInUse = errors.New("device is in use by another process")

func (t *fileTransport) Write(p []byte) error {
	_, err := t.f.Write(p)
	if err != nil && !errors.Is(err, os.ErrClosed) {
		_ = recoverUSBTMC(t.f)
	}
	return err
}

// isReadTimeout reports whether err is the usbtmc driver's own ETIMEDOUT or a
// deadline error from a transport that honours SetReadDeadline.
func isReadTimeout(err error) bool {
	return err != nil && (errors.Is(err, os.ErrDeadlineExceeded) || os.IsTimeout(err))
}

// usbtmcReadChunk keeps one userspace read request below the kernel's
// USBTMC_BUFSIZE (4096). Larger requests make usbtmc_read call the multi-URB
// generic path; when a short packet ends a bulk transfer early the driver
// kills the remaining URBs ("nonzero read bulk status received: -2") and the
// scope stays mid-response, so the next request sees waveform bytes as a
// USBTMC header ("wrong MsgID") and writes then time out.
const usbtmcReadChunk = 4000

func (t *fileTransport) Read(p []byte, timeout time.Duration) (int, error) {
	chunked := len(p) > usbtmcReadChunk
	if chunked {
		p = p[:usbtmcReadChunk]
	}
	_ = t.f.SetReadDeadline(time.Now().Add(timeout))
	n, err := t.f.Read(p)
	if n > 0 {
		if t.chunkGap > 0 && chunked && n == usbtmcReadChunk {
			sleepUSBTMC(t.chunkGap)
		}
		return n, nil
	}
	if err != nil && !errors.Is(err, os.ErrClosed) {
		// A timed-out usbtmc read leaves the bulk-IN endpoint and the scope's
		// response state out of sync; abort bulk-in and INITIATE_CLEAR so the
		// next command can talk to the device without a physical reset.
		_ = recoverUSBTMC(t.f)
	}
	if isReadTimeout(err) {
		return 0, ErrTimeout
	}
	return 0, err
}

func (t *fileTransport) Close() error {
	openNodes.Delete(t.path)
	return t.f.Close()
}
func (t *fileTransport) Describe() string { return t.desc }

// Recover resets an interrupted USBTMC transfer so the next command starts
// clean: abort any bulk-IN transfer and issue INITIATE_CLEAR.
func (t *fileTransport) Recover() error { return recoverUSBTMC(t.f) }
