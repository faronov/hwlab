// Package sim is a model of a PowerShield board on a serial port, for tests and
// for the synthetic device of the lpm01a plugin. It follows UM2269 as far as
// that goes. The wording of errors, the answers to "pwr get" and "volt get" in
// text form and the order of the bytes around "stop" are guesses, so a test
// against it proves nothing about a real board.
package sim

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faronov/hwlab/plugins/lpm01a/protocol"
)

// bufferBytes is how much the board can hold back for a host that does not
// read. The real size is not documented.
const bufferBytes = 64 * 1024

// Faults are what can go wrong. Sample numbers count from the start of the
// acquisition; 0 switches a fault off.
type Faults struct {
	Refuse        map[string]string // command -> text of the error answer
	Silent        map[string]bool   // command is carried out, but not answered
	UnplugOn      string            // the port fails when this command arrives
	UnplugAfter   int
	OvercurrentAt int
	OverflowAt    int
	VoltageDropAt int // an error message in the stream; it goes on
	DropAt, Drop  int // this many samples are lost there
	GarbageAt     int
	IgnoreStop    bool
	AsciiAckStop  bool // acknowledge "stop" with text inside the stream
	VoltageStuck  bool // "volt" is acknowledged, but has no effect
}

// Board is the state of one board. It lives on when a port is closed.
type Board struct {
	Load func(i int) float64 // current in ampere at a sample, by its number
	// MaxRead limits what one Read returns.
	MaxRead int

	mu      sync.Mutex
	f       Faults
	log     []string
	powered []int // the voltage at every power-on
	unplug  bool

	host, out, auto, status, pwrend, static, binary bool
	mv, rate                                        int
	latched                                         string

	running bool
	started time.Time
	sent    int // samples of this acquisition
	tx      []byte
}

// New returns a board as it is after a reset.
func New() *Board {
	return &Board{mv: 3300, rate: 100, auto: true, pwrend: true, Load: func(i int) float64 {
		if i%1000 < 50 {
			return 8e-3
		}
		return 2.5e-6
	}}
}

// Set installs faults.
func (b *Board) Set(f Faults) { b.mu.Lock(); defer b.mu.Unlock(); b.f = f }

// Replug makes an unplugged board usable again. It was reset by that.
func (b *Board) Replug() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.unplug, b.host, b.out, b.running, b.auto, b.pwrend = false, false, false, false, true, true
}

// Output returns whether the target is powered, and the voltage at each time it
// was switched on.
func (b *Board) Output() (on bool, at []int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.out, append([]int(nil), b.powered...)
}

// Running reports whether an acquisition goes on.
func (b *Board) Running() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.running }

// Log returns the commands so far.
func (b *Board) Log() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.log...)
}

// Port is one connection to the board.
type Port struct {
	b       *Board
	rx      []byte
	timeout time.Duration
	closed  bool
}

// Open connects to the board.
func (b *Board) Open() (*Port, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unplug {
		return nil, io.ErrClosedPipe
	}
	return &Port{b: b, timeout: time.Second}, nil
}

// SetReadTimeout implements usbserial.Port.
func (p *Port) SetReadTimeout(d time.Duration) error { p.timeout = d; return nil }

// Close implements usbserial.Port.
func (p *Port) Close() error { p.b.mu.Lock(); defer p.b.mu.Unlock(); p.closed = true; return nil }

// Write implements usbserial.Port.
func (p *Port) Write(data []byte) (int, error) {
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	if p.closed || p.b.unplug {
		return 0, io.ErrClosedPipe
	}
	p.rx = append(p.rx, data...)
	for {
		line, rest, ok := strings.Cut(string(p.rx), "\r\n")
		if !ok {
			return len(data), nil
		}
		p.rx = []byte(rest)
		p.b.exec(line)
	}
}

// Read implements usbserial.Port.
func (p *Port) Read(buf []byte) (int, error) {
	for end := time.Now().Add(p.timeout); ; time.Sleep(time.Millisecond) {
		p.b.mu.Lock()
		p.b.sampleUntil(time.Now())
		if p.closed || p.b.unplug {
			p.b.mu.Unlock()
			return 0, io.ErrClosedPipe
		}
		n := len(buf)
		if p.b.MaxRead > 0 {
			n = min(n, p.b.MaxRead)
		}
		n = copy(buf[:n], p.b.tx)
		p.b.tx = p.b.tx[n:]
		p.b.mu.Unlock()
		if n > 0 || time.Now().After(end) {
			return n, nil
		}
	}
}

func (b *Board) say(format string, a ...any) { b.tx = fmt.Appendf(b.tx, format, a...) }

func (b *Board) power(on bool) {
	if on && !b.out {
		b.powered = append(b.powered, b.mv)
	}
	b.out = on
}

func (b *Board) exec(line string) {
	b.log = append(b.log, line)
	if b.f.UnplugOn == line {
		b.unplug, b.running = true, false
		return
	}
	if text, ok := b.f.Refuse[line]; ok {
		b.say("PowerShield > err %s\r\n%s\r\n", line, text)
		return
	}
	verb, arg, _ := strings.Cut(line, " ")
	value := ""
	before := len(b.tx)
	switch verb {
	case "powershield":
		b.say("PowerShield > ack powershield 111-222-333\r\n")
	case "version":
		b.say("PowerShield > ack version: 1.0.6\r\n")
	case "status":
		value = "ok"
		if b.latched != "" {
			value = "error: " + b.latched
		}
		b.latched = ""
		b.say("PowerShield > ack status %s\r\n", value)
	default:
		if !b.host && verb != "htc" {
			b.say("PowerShield > err %s\r\nnot in host control mode\r\n", line)
			return
		}
		b.hosted(verb, arg, line)
	}
	if b.f.Silent[line] {
		b.tx = b.tx[:before]
	}
}

func (b *Board) hosted(verb, arg, line string) {
	ok := true
	switch verb {
	case "htc":
		b.host = true
	case "hrc":
		b.host = false
	case "volt":
		if arg == "get" {
			b.say("PowerShield > ack volt get\r\n%d m\r\n", b.mv)
			return
		}
		mv, parsed := protocol.ParseMillivolts(arg)
		if ok = parsed && mv >= protocol.MinMV && mv <= protocol.MaxMV; ok && !b.f.VoltageStuck {
			b.mv = mv
		}
	case "freq":
		hz, err := strconv.Atoi(arg)
		if ok = err == nil && protocol.ValidRate(hz); ok {
			b.rate = hz
		}
	case "acqmode":
		b.static = arg == "stat"
	case "format":
		b.binary = arg == "bin_hexa"
	case "pwrend":
		b.pwrend = arg == "on"
		b.say("PowerShield > pwrend %s\r\n", arg) // table 50
		return
	case "pwr":
		state, opt, _ := strings.Cut(arg, " ")
		switch state {
		case "get":
			b.say("PowerShield > ack pwr get\r\n\r\npwr %s\r\n", map[bool]string{true: "on", false: "off"}[b.out])
			return
		case "on", "off":
			b.auto = false
			b.power(state == "on")
		case "auto":
			b.auto = true
		}
		b.status = opt == "status"
	case "start":
		if b.auto {
			b.power(true)
		}
		b.running, b.started, b.sent = true, time.Now(), 0
		b.say("PowerShield > ack start\r\n")
		return
	case "stop":
		if b.f.IgnoreStop {
			return
		}
		b.sampleUntil(time.Now())
		if b.running {
			if b.f.AsciiAckStop || !b.binary {
				b.say("PowerShield > ack stop\r\n")
			}
			b.end()
			return
		}
	case "acqtime", "output", "funcmode", "trigsrc", "trigdelay":
	default:
		ok = false
	}
	if !ok {
		b.say("PowerShield > err %s\r\nbad command or argument\r\n", line)
		return
	}
	b.say("PowerShield > ack %s\r\n", line)
}

// end is the end of an acquisition for any reason.
func (b *Board) end() {
	b.running = false
	if b.auto {
		b.power(b.pwrend)
	}
	if !b.binary {
		b.say("\r\nend\r\n")
		return
	}
	if b.status {
		b.powerFrame()
	}
	b.tx = append(b.tx, 0xF0, 0xF4, 0xFF, 0xFF)
	b.say("\r\nsummary beg\r\n0025-07\r\n8000-06\r\nsummary end\r\n")
}

func (b *Board) powerFrame() {
	on := byte(0)
	if b.out {
		on = 1
	}
	b.tx = append(b.tx, 0xF0, 0xF9, on, 0xFF, 0xFF)
}

func (b *Board) sampleUntil(now time.Time) {
	if !b.running {
		return
	}
	if b.static {
		// One averaged value; how a real board reports it is not documented.
		if b.sent == 0 && now.Sub(b.started) > 20*time.Millisecond {
			b.say("1234-09\r\n")
			b.sent = 1
		}
		return
	}
	due := int(now.Sub(b.started).Seconds() * float64(b.rate))
	for ; b.running && b.sent < due; b.sent++ {
		i := b.sent
		if i%protocol.TimestampEvery == 0 {
			ms := uint32(int64(i) * 1000 / int64(b.rate))
			b.tx = append(b.tx, 0xF0, 0xF3, byte(ms>>24), byte(ms>>16), byte(ms>>8), byte(ms), byte(len(b.tx)*100/bufferBytes), 0xFF, 0xFF)
			if i == 0 && b.status {
				b.powerFrame()
			}
		}
		at := func(n int) bool { return n > 0 && i == n }
		switch {
		case at(b.f.UnplugAfter):
			b.unplug, b.running, b.out = true, false, false
			return
		case at(b.f.OvercurrentAt):
			b.latched = "overcurrent"
			b.pwrend = false
			b.power(false)
			b.end()
			return
		case at(b.f.OverflowAt), len(b.tx) > bufferBytes:
			b.latched = "USB buffer overflow"
			b.end()
			return
		case at(b.f.VoltageDropAt):
			b.tx = append(b.tx, 0xF0, 0xF1)
			b.say("voltage drop\r\n\xFF\xFF")
		case at(b.f.GarbageAt):
			b.tx = append(b.tx, 0xFA, 0xFB, 0xFC)
		}
		if b.f.Drop > 0 && i >= b.f.DropAt && i < b.f.DropAt+b.f.Drop {
			continue
		}
		amps := 0.0
		if b.out {
			amps = b.Load(i)
		}
		b.tx = append(b.tx, encode(amps)...)
	}
}

// encode is the inverse of tables 36 and 37.
func encode(amps float64) []byte {
	exp := 0
	for exp < 14 && amps*math.Pow(16, float64(exp+1)) < 4095.5 {
		exp++
	}
	v := int(math.Round(amps * math.Pow(16, float64(exp))))
	return []byte{byte(exp<<4 | v>>8), byte(v)}
}
