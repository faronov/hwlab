package protocol

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Tags of the metadata in the binary stream (4.4.2). Every frame is 0xF0, tag,
// content, 0xFF 0xFF.
const (
	metaStart = 0xF0
	metaEnd   = 0xFF

	tagError     = 0xF1 // text
	tagInfo      = 0xF2 // text
	tagTimestamp = 0xF3
	// tagEnd ends an acquisition. Table 42 gives the overcurrent frame the same
	// four bytes, so the stream alone cannot tell the two apart.
	tagEnd       = 0xF4
	tagPowerDown = 0xF6
	tagVoltage   = 0xF7
	tagTemp      = 0xF8
	tagPower     = 0xF9
	tagReserved  = 0xFE // like 0xF5

	maxFrame = 512 // for the frames without a fixed length
)

// frameLen is the whole length of the frames that have a fixed one. Their
// content may contain 0xFF 0xFF, so the end cannot be searched for.
var frameLen = map[byte]int{tagTimestamp: 9, tagEnd: 4, tagPowerDown: 4, tagVoltage: 6, tagTemp: 6, tagPower: 5}

// TimestampEvery is the number of samples between timestamps (table 40 and the
// text above it). The example in table 47 has one after 99 samples.
const TimestampEvery = 1000

// Meta is one decoded metadata frame.
type Meta interface{ isMeta() }

// Kinds of metadata.
type (
	// Timestamp is the time since the start of the acquisition, and how full
	// the transmit buffer of the board is.
	Timestamp struct {
		Ms          uint32
		BufferPct   int
		SinceLast   int  // samples since the previous timestamp
		HasPrevious bool // false for the first one
	}
	// Message is a text from the board; Err separates errors from information.
	Message struct {
		Text string
		Err  bool
	}
	// Power says whether the target is connected to the supply.
	Power struct{ On bool }
	// End is the end of an acquisition, or an overcurrent (see tagEnd).
	End struct{}
	// Unknown is a frame that the manual does not define.
	Unknown struct{ Raw []byte }
)

func (Timestamp) isMeta() {}
func (Message) isMeta()   {}
func (Power) isMeta()     {}
func (End) isMeta()       {}
func (Unknown) isMeta()   {}

// ErrFraming means that the bytes do not follow the documented format, so that
// nothing after them can be trusted.
var ErrFraming = errors.New("the data stream does not follow the documented format")

// Quality counts what is wrong with the samples of a stream.
type Quality struct {
	Samples uint64
	Below   uint64 // under MinDynamicNA
	Above   uint64 // over MaxDynamicNA
	Clipped uint64 // do not fit the sample type
	Skipped int    // bytes before the first frame that are not text
}

// Decoder splits the binary stream of an acquisition into samples and metadata.
// The bytes may be cut anywhere.
type Decoder struct {
	Sample func(nA int32)
	Meta   func(Meta)
	Quality

	buf       []byte
	synced    bool
	ended     bool
	stopping  bool
	stamped   bool
	sinceLast int
}

// Ended reports whether the end of the acquisition was seen. Later bytes are
// ignored: the board sends a summary after it.
func (d *Decoder) Ended() bool { return d.ended }

// Synced reports whether the first metadata frame was seen.
func (d *Decoder) Synced() bool { return d.synced }

// Stopping tells the decoder that "stop" was sent. The manual does not say how
// that is acknowledged in a binary stream (unverified), so a text line of the
// shell between two samples is skipped from now on.
func (d *Decoder) Stopping() { d.stopping = true }

// Feed decodes the next bytes.
func (d *Decoder) Feed(b []byte) error {
	if d.ended {
		return nil
	}
	d.buf = append(d.buf, b...)
	p := d.buf
	defer func() { d.buf = append(d.buf[:0], p...) }()
	for !d.ended {
		if !d.synced {
			// A stream begins with timestamp 0 (table 47). What precedes it is
			// the rest of the shell's text, which has no byte above 0x7F.
			i := bytes.IndexByte(p, metaStart)
			if i < 0 {
				i = len(p)
			}
			for _, c := range p[:i] {
				if c >= 0x80 || c < 0x20 && c != '\r' && c != '\n' && c != '\t' && c != 0 {
					d.Skipped++
				}
			}
			p = p[i:]
			if len(p) == 0 {
				return nil
			}
			d.synced = true
		}
		if len(p) < 2 {
			return nil
		}
		if d.stopping {
			n, more := shellText(p)
			if more {
				return nil
			}
			if n > 0 {
				p = p[n:]
				continue
			}
		}
		if p[0] < metaStart {
			d.sample(p[0], p[1])
			p = p[2:]
			continue
		}
		n, err := frameSize(p)
		if err != nil {
			return fmt.Errorf("%w: % x after sample %d", err, p[:min(len(p), 8)], d.Samples)
		}
		if n == 0 {
			return nil
		}
		d.meta(p[:n])
		p = p[n:]
	}
	p = nil
	return nil
}

// shellText returns the length of a text line of the shell at the start of p,
// or that more bytes are needed to tell. Read as samples these bytes would be a
// run of seven exact values.
func shellText(p []byte) (n int, more bool) {
	s := p
	for len(s) > 1 && s[0] == '\r' && s[1] == '\n' {
		s = s[2:]
	}
	k := min(len(s), len(prompt))
	if string(s[:k]) != prompt[:k] {
		return 0, false
	}
	i := bytes.IndexByte(s, '\n')
	switch {
	case i >= 0 && k == len(prompt):
		return len(p) - len(s) + i + 1, false
	case len(s) > maxFrame:
		return 0, false
	}
	return 0, true
}

// frameSize returns the length of the metadata frame at the start of p, 0 when
// it is not complete yet.
func frameSize(p []byte) (int, error) {
	if p[0] != metaStart || p[1] < tagError || p[1] > tagPower && p[1] != tagReserved {
		// A first byte above 0xF0 is no sample either: exponent 15 is
		// reserved (note under table 37).
		return 0, ErrFraming
	}
	if n := frameLen[p[1]]; n > 0 {
		if len(p) < n {
			return 0, nil
		}
		if p[n-2] != metaEnd || p[n-1] != metaEnd {
			return 0, ErrFraming
		}
		return n, nil
	}
	i := bytes.Index(p[2:], []byte{metaEnd, metaEnd})
	switch {
	case i >= 0:
		return 2 + i + 2, nil
	case len(p) > maxFrame:
		return 0, ErrFraming
	}
	return 0, nil
}

func (d *Decoder) meta(f []byte) {
	content := f[2 : len(f)-2]
	var m Meta
	switch f[1] {
	case tagTimestamp:
		// Bit 31 says that the 31-bit time has wrapped once (note under
		// table 40), which is what it does in an ordinary unsigned number.
		m = Timestamp{Ms: uint32(content[0])<<24 | uint32(content[1])<<16 | uint32(content[2])<<8 | uint32(content[3]),
			BufferPct: int(content[4]), SinceLast: d.sinceLast, HasPrevious: d.stamped}
		d.sinceLast, d.stamped = 0, true
	case tagEnd:
		d.ended = true
		m = End{}
	case tagPower:
		m = Power{On: content[0] != 0}
	case tagError, tagInfo:
		text, ok := plainText(content)
		if !ok {
			m = Unknown{Raw: bytes.Clone(f)}
			break
		}
		m = Message{Text: text, Err: f[1] == tagError}
	case tagPowerDown, tagVoltage, tagTemp:
		return // answers to commands this plugin does not send during a capture
	default:
		m = Unknown{Raw: bytes.Clone(f)}
	}
	if d.Meta != nil {
		d.Meta(m)
	}
}

func plainText(b []byte) (string, bool) {
	s := strings.TrimSpace(string(b))
	for _, c := range []byte(s) {
		if (c < 0x20 && c != '\r' && c != '\n' && c != '\t') || c > 0x7E {
			return "", false
		}
	}
	return s, s != ""
}

// sample decodes 4 bits of negative power of 16 and a 12-bit value in ampere
// (tables 36 and 37): 52A0 is 0x2A0 / 16^5 = 640.9 uA.
func (d *Decoder) sample(hi, lo byte) {
	na := math.Round(math.Ldexp(float64(int(hi&0x0F)<<8|int(lo))*1e9, -4*int(hi>>4)))
	d.Samples++
	d.sinceLast++
	switch {
	case na < MinDynamicNA:
		d.Below++
	case na > MaxDynamicNA:
		d.Above++
	}
	if na > math.MaxInt32 {
		d.Clipped++
		na = math.MaxInt32
	}
	if d.Sample != nil {
		d.Sample(int32(na))
	}
}

// IsStream reports whether b holds a timestamp frame, the mark of a PowerShield
// that is still sending from an earlier session.
func IsStream(b []byte) bool {
	for {
		i := bytes.Index(b, []byte{metaStart, tagTimestamp})
		if i < 0 || len(b) < i+9 {
			return false
		}
		if b[i+7] == metaEnd && b[i+8] == metaEnd && b[i+6] <= 100 {
			return true
		}
		b = b[i+2:]
	}
}
