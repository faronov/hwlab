package protocol

import (
	"context"
	"encoding/binary"
	"fmt"
	"sync"
	"time"

	"github.com/faronov/hwlab/internal/usb"
)

// SimFrame is one frame scripted into the synthetic TI dongle. Channel 0
// delivers it on any selected channel; a non-zero channel delivers it only
// while the receiver is on that channel.
type SimFrame struct {
	Channel        int
	TimestampTicks uint32
	Data           []byte // MAC frame without FCS
	RSSIRaw        int8
	LQI            uint8
	CRCOK          bool
}

// Record encodes the frame as a type-0 bulk record.
func (f SimFrame) Record() ([]byte, error) {
	if len(f.Data) < MinFrameLen || len(f.Data) > MaxFrameLen {
		return nil, fmt.Errorf("cc2531 sim: frame length %d out of range [%d,%d]", len(f.Data), MinFrameLen, MaxFrameLen)
	}
	if f.LQI > 0x7f {
		return nil, fmt.Errorf("cc2531 sim: LQI %d out of range [0,127]", f.LQI)
	}
	wpanLen := len(f.Data) + 2
	payloadLen := dataHeaderSize + wpanLen
	rec := make([]byte, 0, RecordHeaderSize+payloadLen)
	rec = append(rec, RecordData, byte(payloadLen), byte(payloadLen>>8))
	rec = binary.LittleEndian.AppendUint32(rec, f.TimestampTicks)
	rec = append(rec, byte(wpanLen))
	rec = append(rec, f.Data...)
	rec = append(rec, byte(f.RSSIRaw))
	status2 := f.LQI
	if f.CRCOK {
		status2 |= 0x80
	}
	rec = append(rec, status2)
	return rec, nil
}

// Sim is an in-process TI CC2531 Packet Sniffer dongle implementing usb.Port.
// It validates the control sequence, tracks power/channel/receiver state and
// streams queued bulk records with optional fragmentation, coalescing,
// disconnects and read timeouts. Configure its exported fields before use;
// operations themselves are safe for concurrent use.
type Sim struct {
	mu   sync.Mutex
	wake chan struct{}

	// Identity is returned by request 192. Defaults to the live 8-byte
	// CC2531 identity response.
	Identity []byte
	// ReadyPolls is how many 0x00 replies request 198 returns before 0x04.
	ReadyPolls int
	// MaxRead caps bytes returned by one BulkIn (0 = only the caller's length).
	MaxRead int
	// DisconnectAfter disconnects after that many successful data BulkIn
	// deliveries (0 = never). The delivery itself still succeeds.
	DisconnectAfter int
	// Endpoint is the expected bulk IN endpoint (default 0x83; 0 accepts any).
	Endpoint uint8

	channel        int
	configured     bool
	channelSet     bool
	channelSelect  bool
	powered        bool
	receiving      bool
	readyRemaining int

	any          []byte
	byChannel    map[int][]byte
	stale        []byte
	staleOnStop  map[int][]byte
	reads        int
	disconnected bool
	closed       bool
	closes       int
}

// NewSim returns a synthetic TI dongle with no queued records.
func NewSim() *Sim {
	return &Sim{
		wake: make(chan struct{}, 1),
		Identity: []byte{
			0x31, 0x25, 0x31, 0x05, 0x05, 0x00, 0x01, 0x00,
		},
		ReadyPolls:  2,
		Endpoint:    0x83,
		byChannel:   map[int][]byte{},
		staleOnStop: map[int][]byte{},
	}
}

func (s *Sim) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// QueueRaw queues bytes delivered on any channel. Raw bytes are not validated,
// so malformed records, unknown types and partial/combined streams can be
// scripted. The slice is copied.
func (s *Sim) QueueRaw(raw []byte) {
	if len(raw) == 0 {
		return
	}
	s.mu.Lock()
	s.any = append(s.any, raw...)
	s.mu.Unlock()
	s.signal()
}

// QueueRawForChannel queues raw bytes delivered only while receiving on
// channel.
func (s *Sim) QueueRawForChannel(channel int, raw []byte) {
	if len(raw) == 0 {
		return
	}
	s.mu.Lock()
	s.byChannel[channel] = append(s.byChannel[channel], raw...)
	s.mu.Unlock()
	s.signal()
}

// QueueStale puts bytes in the bulk IN endpoint as if they were left from an
// earlier receive (for example the tail of a record cut at a packet
// boundary). They are delivered ahead of everything else, even while the
// receiver is stopped. The slice is copied.
func (s *Sim) QueueStale(raw []byte) {
	if len(raw) == 0 {
		return
	}
	s.mu.Lock()
	s.stale = append(s.stale, raw...)
	s.mu.Unlock()
	s.signal()
}

// QueueStaleOnStop leaves raw in the bulk IN endpoint when the receiver on
// channel is stopped, as a record still in flight (or the tail of one cut at
// a packet boundary) is left when a dwell ends. The slice is copied.
func (s *Sim) QueueStaleOnStop(channel int, raw []byte) {
	if len(raw) == 0 {
		return
	}
	s.mu.Lock()
	s.staleOnStop[channel] = append(s.staleOnStop[channel], raw...)
	s.mu.Unlock()
}

// Stale returns how many leftover bytes are still waiting in the endpoint.
func (s *Sim) Stale() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.stale)
}

// QueueTick queues a type-1 timestamp-MSB record on any channel.
func (s *Sim) QueueTick(msb uint8) {
	s.QueueRaw([]byte{RecordTick, 1, 0, msb})
}

// QueueTickForChannel queues a type-1 timestamp-MSB record for one channel.
func (s *Sim) QueueTickForChannel(channel int, msb uint8) {
	s.QueueRawForChannel(channel, []byte{RecordTick, 1, 0, msb})
}

// QueueFrame encodes and queues one valid type-0 frame record.
func (s *Sim) QueueFrame(f SimFrame) error {
	rec, err := f.Record()
	if err != nil {
		return err
	}
	if f.Channel == 0 {
		s.QueueRaw(rec)
	} else {
		s.QueueRawForChannel(f.Channel, rec)
	}
	return nil
}

// ResetQueue discards all queued records.
func (s *Sim) ResetQueue() {
	s.mu.Lock()
	s.any = nil
	s.byChannel = map[int][]byte{}
	s.stale = nil
	s.staleOnStop = map[int][]byte{}
	s.mu.Unlock()
}

// Channel returns the last channel selected by request 210 (0 if none).
func (s *Sim) Channel() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.channel
}

// Receiving reports whether a start request is active.
func (s *Sim) Receiving() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.receiving
}

// Powered reports whether the radio is powered.
func (s *Sim) Powered() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.powered
}

// Configured reports whether the configure request was accepted.
func (s *Sim) Configured() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.configured
}

// DisconnectNow makes all subsequent transfers return usb.ErrDisconnected.
func (s *Sim) DisconnectNow() {
	s.mu.Lock()
	s.disconnected = true
	s.receiving = false
	s.mu.Unlock()
	s.signal()
}

// CloseCount reports how many times Close was called.
func (s *Sim) CloseCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closes
}

// ControlIn implements usb.Port.
func (s *Sim) ControlIn(ctx context.Context, _ uint8, req uint8, _, _ uint16, length int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.portErrLocked(); err != nil {
		return nil, err
	}
	switch req {
	case RequestIdentity:
		if length < len(s.Identity) {
			return append([]byte(nil), s.Identity[:max(length, 0)]...), nil
		}
		return append([]byte(nil), s.Identity...), nil
	case RequestReady:
		if !s.powered {
			return []byte{0x00}, nil
		}
		if s.readyRemaining > 0 {
			s.readyRemaining--
			return []byte{0x00}, nil
		}
		return []byte{ReadyStatus}, nil
	default:
		return nil, fmt.Errorf("cc2531 sim: unsupported control IN request %d", req)
	}
}

// ControlOut implements usb.Port.
func (s *Sim) ControlOut(ctx context.Context, _ uint8, req uint8, _ uint16, index uint16, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.portErrLocked(); err != nil {
		return err
	}
	switch req {
	case RequestPower:
		switch index {
		case 4:
			s.powered = true
			s.configured = false
			s.channelSet = false
			s.channelSelect = false
			s.receiving = false
			s.readyRemaining = s.ReadyPolls
			return nil
		case 0:
			s.powered = false
			s.configured = false
			s.channelSet = false
			s.channelSelect = false
			s.receiving = false
			return nil
		default:
			return fmt.Errorf("cc2531 sim: power request with index %d", index)
		}
	case RequestConfigure:
		if !s.powered {
			return fmt.Errorf("cc2531 sim: configure before power on")
		}
		s.configured = true
		return nil
	case RequestChannel:
		if !s.powered {
			return fmt.Errorf("cc2531 sim: channel request before power on")
		}
		switch index {
		case 0:
			if len(data) != 1 || int(data[0]) < MinChannel || int(data[0]) > MaxChannel {
				return fmt.Errorf("cc2531 sim: invalid channel data %v", data)
			}
			s.channel = int(data[0])
			s.channelSet = true
			s.channelSelect = false
			return nil
		case 1:
			if len(data) != 1 || data[0] != 0 || !s.channelSet {
				return fmt.Errorf("cc2531 sim: invalid channel select %v", data)
			}
			s.channelSelect = true
			return nil
		default:
			return fmt.Errorf("cc2531 sim: channel request with index %d", index)
		}
	case RequestStart:
		if !s.powered || !s.configured || !s.channelSet || !s.channelSelect {
			return fmt.Errorf("cc2531 sim: start before power/configure/channel sequence")
		}
		s.receiving = true
		return nil
	case RequestStop:
		if s.receiving {
			if raw := s.staleOnStop[s.channel]; len(raw) > 0 {
				s.stale = append(s.stale, raw...)
				delete(s.staleOnStop, s.channel)
			}
		}
		s.receiving = false
		return nil
	default:
		return fmt.Errorf("cc2531 sim: unsupported control OUT request %d", req)
	}
}

func (s *Sim) portErrLocked() error {
	if s.closed {
		return usb.ErrClosed
	}
	if s.disconnected {
		return usb.ErrDisconnected
	}
	return nil
}

// BulkIn implements usb.Port. Records are delivered while the receiver is
// active; queued bytes for the selected channel are preferred, with general
// bytes delivered on any channel. It returns usb.ErrTimeout when no data
// arrives before the timeout.
func (s *Sim) BulkIn(ctx context.Context, endpoint uint8, length int, timeout time.Duration) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.Endpoint != 0 && endpoint != s.Endpoint {
		return nil, fmt.Errorf("cc2531 sim: bulk IN endpoint 0x%02x (want 0x%02x)", endpoint, s.Endpoint)
	}
	if length <= 0 {
		return nil, fmt.Errorf("cc2531 sim: bulk IN length %d", length)
	}
	if timeout <= 0 {
		timeout = 0
	}
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if err := s.portErrLocked(); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if len(s.stale) > 0 {
			limit := length
			if s.MaxRead > 0 && s.MaxRead < limit {
				limit = s.MaxRead
			}
			n := min(limit, len(s.stale))
			data := append([]byte(nil), s.stale[:n]...)
			s.stale = s.stale[n:]
			s.mu.Unlock()
			return data, nil
		}
		if s.receiving {
			limit := length
			if s.MaxRead > 0 && s.MaxRead < limit {
				limit = s.MaxRead
			}
			data := s.takeLocked(limit)
			if len(data) > 0 {
				s.reads++
				if s.DisconnectAfter > 0 && s.reads >= s.DisconnectAfter {
					s.disconnected = true
					s.receiving = false
				}
				s.mu.Unlock()
				return data, nil
			}
		}
		s.mu.Unlock()
		if timeout <= 0 {
			return nil, usb.ErrTimeout
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, usb.ErrTimeout
		}
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-s.wake:
			timer.Stop()
		case <-timer.C:
			return nil, usb.ErrTimeout
		}
	}
}

func (s *Sim) takeLocked(limit int) []byte {
	if limit <= 0 {
		return nil
	}
	var out []byte
	take := func(buf *[]byte) {
		if limit <= 0 || len(*buf) == 0 {
			return
		}
		n := min(limit, len(*buf))
		out = append(out, (*buf)[:n]...)
		*buf = (*buf)[n:]
		limit -= n
	}
	buf := s.byChannel[s.channel]
	take(&buf)
	s.byChannel[s.channel] = buf
	if limit > 0 {
		take(&s.any)
	}
	return out
}

// BulkOut implements usb.Port; the TI sniffer interface has no bulk OUT.
func (s *Sim) BulkOut(ctx context.Context, _ uint8, _ []byte, _ time.Duration) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.portErrLocked(); err != nil {
		return 0, err
	}
	return 0, fmt.Errorf("cc2531 sim: no bulk OUT endpoint")
}

func (s *Sim) Describe() string       { return "cc2531 simulator (TI Packet Sniffer)" }
func (s *Sim) DetachedDriver() string { return "" }

// Close implements usb.Port.
func (s *Sim) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.closes++
	}
	s.mu.Unlock()
	s.signal()
	return nil
}
