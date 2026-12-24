package jntool

import (
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/faronov/hwlab/internal/serialio"
	"time"

	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
)

// ZiGate serial framing (the ZiGate protocol): 0x01, then type:u16,
// length:u16, checksum (XOR of type, length and data bytes), data, every
// byte below 0x10 sent as 0x02 and the byte XOR 0x10, then 0x03.

// ZiGateFrame encodes one frame.
func ZiGateFrame(typ uint16, data []byte) []byte {
	raw := binary.BigEndian.AppendUint16(nil, typ)
	raw = binary.BigEndian.AppendUint16(raw, uint16(len(data)))
	var x byte
	for _, b := range raw {
		x ^= b
	}
	for _, b := range data {
		x ^= b
	}
	raw = append(raw, x)
	raw = append(raw, data...)
	out := []byte{0x01}
	for _, b := range raw {
		if b < 0x10 {
			out = append(out, 0x02, b^0x10)
		} else {
			out = append(out, b)
		}
	}
	return append(out, 0x03)
}

// ZiGateDeframer collects frames from a byte stream.
type ZiGateDeframer struct {
	buf    []byte
	in     bool
	escape bool
}

// ZiGateMsg is one received frame.
type ZiGateMsg struct {
	Type uint16
	Data []byte
}

// Push adds bytes and returns the complete frames with a valid checksum.
func (d *ZiGateDeframer) Push(p []byte) []ZiGateMsg {
	var out []ZiGateMsg
	for _, b := range p {
		switch {
		case b == 0x01:
			d.buf, d.in, d.escape = d.buf[:0], true, false
		case !d.in:
		case b == 0x03:
			d.in = false
			if m, ok := parseZiGate(d.buf); ok {
				out = append(out, m)
			}
		case b == 0x02:
			d.escape = true
		default:
			if d.escape {
				b ^= 0x10
				d.escape = false
			}
			d.buf = append(d.buf, b)
		}
	}
	return out
}

func parseZiGate(b []byte) (ZiGateMsg, bool) {
	if len(b) < 5 {
		return ZiGateMsg{}, false
	}
	n := int(binary.BigEndian.Uint16(b[2:]))
	// The ZiGate appends one byte (the LQI) after the data.
	if len(b) < 5+n {
		return ZiGateMsg{}, false
	}
	var x byte
	for _, v := range b[:4] {
		x ^= v
	}
	for _, v := range b[5 : 5+n] {
		x ^= v
	}
	if x != b[4] {
		return ZiGateMsg{}, false
	}
	return ZiGateMsg{Type: binary.BigEndian.Uint16(b), Data: append([]byte(nil), b[5:5+n]...)}, true
}

// ProbeTimeout bounds the wait for the firmware's answer (it boots first).
var ProbeTimeout = 8 * time.Second

// ErrNoFirmwareAnswer means the new firmware did not answer GET_VERSION.
var ErrNoFirmwareAnswer = errors.New("the firmware did not answer GET_VERSION (0x0010) at 115200 Bd")

// ProbeFirmware asks the running firmware for its version (0x0010 →
// 0x8010) over l at the firmware's speed, asking again every second until
// ProbeTimeout: "major.minor" as the ZiGate reports it.
func ProbeFirmware(l jnbl.Link) (string, error) {
	var d ZiGateDeframer
	buf := make([]byte, 256)
	deadline := time.Now().Add(ProbeTimeout)
	next := time.Now()
	for time.Now().Before(deadline) {
		if !time.Now().Before(next) {
			if _, _, err := serialio.WriteAll(l, ZiGateFrame(0x0010, nil)); err != nil {
				return "", err
			}
			next = time.Now().Add(time.Second)
		}
		if err := l.SetReadTimeout(50 * time.Millisecond); err != nil {
			return "", err
		}
		n, err := l.Read(buf)
		if err != nil {
			return "", err
		}
		for _, m := range d.Push(buf[:n]) {
			if m.Type == 0x8010 && len(m.Data) >= 4 {
				return fmt.Sprintf("%x.%02x", m.Data[1], m.Data[3]), nil
			}
		}
	}
	return "", ErrNoFirmwareAnswer
}
