package protocol

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/faronov/hwlab/internal/usb"
)

type ctrlCall struct {
	in         bool
	req        uint8
	requestTyp uint8
	value      uint16
	index      uint16
	length     int
	data       []byte
}

type fakePort struct {
	calls      []ctrlCall
	identity   []byte
	readyZeros int
	readyByte  []byte
	failIn     map[uint8]error
	failOut    map[uint8]error
	closeErr   error
	closed     int
	// bulk, when set, answers BulkIn; otherwise the endpoint is empty.
	bulk func() ([]byte, error)
}

func newFakePort() *fakePort {
	return &fakePort{identity: []byte{0x31, 0x25, 0x31, 0x05, 0x05, 0x00, 0x01, 0x00}}
}

func (p *fakePort) ControlIn(ctx context.Context, rt, req uint8, value, index uint16, length int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.calls = append(p.calls, ctrlCall{in: true, req: req, requestTyp: rt, value: value, index: index, length: length})
	if err := p.failIn[req]; err != nil {
		return nil, err
	}
	switch req {
	case RequestIdentity:
		return append([]byte(nil), p.identity...), nil
	case RequestReady:
		if p.readyZeros > 0 {
			p.readyZeros--
			return []byte{0x00}, nil
		}
		if p.readyByte != nil {
			return append([]byte(nil), p.readyByte...), nil
		}
		return []byte{ReadyStatus}, nil
	default:
		return nil, errors.New("fake: unsupported control IN")
	}
}

func (p *fakePort) ControlOut(ctx context.Context, rt, req uint8, value, index uint16, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.calls = append(p.calls, ctrlCall{req: req, requestTyp: rt, value: value, index: index, data: append([]byte(nil), data...)})
	if err := p.failOut[req]; err != nil {
		return err
	}
	return nil
}

func (p *fakePort) BulkOut(context.Context, uint8, []byte, time.Duration) (int, error) { return 0, nil }
func (p *fakePort) BulkIn(context.Context, uint8, int, time.Duration) ([]byte, error) {
	if p.bulk != nil {
		return p.bulk()
	}
	return nil, usb.ErrTimeout
}
func (p *fakePort) Describe() string       { return "fake cc2531" }
func (p *fakePort) DetachedDriver() string { return "" }
func (p *fakePort) Close() error {
	p.closed++
	return p.closeErr
}

func newTestDevice(p *fakePort) *Device {
	d := New(p, 0x83)
	d.PollInterval = time.Millisecond
	d.ReadyTimeout = 100 * time.Millisecond
	d.CommandTimeout = 100 * time.Millisecond
	d.StopTimeout = 100 * time.Millisecond
	return d
}

func outReqs(calls []ctrlCall) []uint8 {
	var out []uint8
	for _, c := range calls {
		if !c.in {
			out = append(out, c.req)
		}
	}
	return out
}

func TestStartSequence(t *testing.T) {
	p := newFakePort()
	p.readyZeros = 2
	d := newTestDevice(p)
	id, err := d.Identify(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if id.ChipID != ChipCC2531 || id.Hex() != "3125310505000100" {
		t.Fatalf("identity = %+v", id)
	}
	if err := d.Start(context.Background(), 15); err != nil {
		t.Fatal(err)
	}
	if !d.Started() {
		t.Fatal("not started")
	}

	// Identify, then power on, power ready polls, configure, channel, select,
	// and start. Identify was already done explicitly, so no second request.
	want := []uint8{RequestPower, RequestConfigure, RequestChannel, RequestChannel, RequestStart}
	if got := outReqs(p.calls); !bytes.Equal(got, want) {
		t.Fatalf("control OUT sequence = %v, want %v (calls %+v)", got, want, p.calls)
	}
	if len(p.calls) != 9 { // 1 identity + 5 OUT + 3 ready polls (2 zero + ready)
		t.Fatalf("got %d control calls, want 9: %+v", len(p.calls), p.calls)
	}
	for i, c := range p.calls {
		if c.requestTyp != RequestTypeVendorIn && c.requestTyp != RequestTypeVendorOut {
			t.Errorf("call %d request type %#x", i, c.requestTyp)
		}
	}
	// Check exact parameters of the observed sequence.
	checks := []struct {
		idx        int
		req        uint8
		value, ind uint16
		data       []byte
	}{
		{1, RequestPower, 0, 4, nil},
		{5, RequestConfigure, 0, 0, nil},
		{6, RequestChannel, 0, 0, []byte{15}},
		{7, RequestChannel, 0, 1, []byte{0}},
		{8, RequestStart, 0, 0, nil},
	}
	for _, c := range checks {
		if p.calls[c.idx].req != c.req || p.calls[c.idx].value != c.value || p.calls[c.idx].index != c.ind || !bytes.Equal(p.calls[c.idx].data, c.data) {
			t.Errorf("call %d = %+v, want req %d value %d index %d data %x", c.idx, p.calls[c.idx], c.req, c.value, c.ind, c.data)
		}
	}

	if err := d.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d.Started() {
		t.Fatal("still started after Stop")
	}
	if got := outReqs(p.calls[9:]); !bytes.Equal(got, []uint8{RequestStop, RequestPower}) {
		t.Fatalf("stop sequence = %v", got)
	}
	before := len(p.calls)
	if err := d.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(p.calls) != before {
		t.Fatal("second Stop sent commands")
	}
}

func TestStartCallsIdentifyWhenNeeded(t *testing.T) {
	p := newFakePort()
	d := newTestDevice(p)
	if err := d.Start(context.Background(), 11); err != nil {
		t.Fatal(err)
	}
	if len(p.calls) == 0 || !p.calls[0].in || p.calls[0].req != RequestIdentity || p.calls[0].length != 256 {
		t.Fatalf("first call is not identity read: %+v", p.calls)
	}
}

func TestInvalidChannelNoIO(t *testing.T) {
	for _, ch := range []int{10, 27, -1, 0} {
		p := newFakePort()
		d := newTestDevice(p)
		err := d.Start(context.Background(), ch)
		if !errors.Is(err, ErrChannel) {
			t.Errorf("channel %d: err = %v, want ErrChannel", ch, err)
		}
		if len(p.calls) != 0 {
			t.Errorf("channel %d sent %d control calls", ch, len(p.calls))
		}
	}
}

func TestIdentifyErrors(t *testing.T) {
	tests := []struct {
		name     string
		identity []byte
		fail     error
		want     error
	}{
		{"empty", nil, nil, ErrProtocol},
		{"one byte", []byte{0x31}, nil, ErrProtocol},
		{"wrong chip", []byte{0x30, 0x25}, nil, ErrProtocol},
		{"port error", nil, usb.ErrBusy, usb.ErrBusy},
		{"permission error", nil, usb.ErrPermission, usb.ErrPermission},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakePort()
			p.identity = tc.identity
			if tc.fail != nil {
				p.failIn = map[uint8]error{RequestIdentity: tc.fail}
			}
			d := newTestDevice(p)
			_, err := d.Identify(context.Background())
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestUnexpectedReadyStatus(t *testing.T) {
	p := newFakePort()
	p.readyByte = []byte{0x01}
	d := newTestDevice(p)
	err := d.Start(context.Background(), 15)
	if !errors.Is(err, ErrProtocol) {
		t.Fatalf("err = %v, want ErrProtocol", err)
	}
	if got := outReqs(p.calls); !bytes.Equal(got, []uint8{RequestPower, RequestStop, RequestPower}) {
		t.Fatalf("commands after failure = %v", got)
	}
	if d.Started() {
		t.Fatal("started after error")
	}
}

func TestReadyTimeoutAndCleanup(t *testing.T) {
	p := newFakePort()
	p.readyZeros = 1 << 30
	d := newTestDevice(p)
	d.ReadyTimeout = 15 * time.Millisecond
	d.PollInterval = 2 * time.Millisecond
	start := time.Now()
	err := d.Start(context.Background(), 15)
	if !errors.Is(err, ErrReadyTimeout) {
		t.Fatalf("err = %v, want ErrReadyTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("ready timeout took %s", elapsed)
	}
	if got := outReqs(p.calls); !bytes.Equal(got, []uint8{RequestPower, RequestStop, RequestPower}) {
		t.Fatalf("commands after timeout = %v", got)
	}
	for _, req := range outReqs(p.calls) {
		if req == RequestStart {
			t.Fatal("start was sent after ready timeout")
		}
	}
}

func TestStartFailureStops(t *testing.T) {
	sentinel := errors.New("start failed")
	p := newFakePort()
	p.failOut = map[uint8]error{RequestStart: sentinel}
	d := newTestDevice(p)
	err := d.Start(context.Background(), 15)
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want sentinel", err)
	}
	if got := outReqs(p.calls); !bytes.Equal(got, []uint8{RequestPower, RequestConfigure, RequestChannel, RequestChannel, RequestStart, RequestStop, RequestPower}) {
		t.Fatalf("commands = %v", got)
	}
	if d.Started() {
		t.Fatal("started after failure")
	}
}

func TestStartRefusesEndpointThatNeverGoesQuiet(t *testing.T) {
	p := newFakePort()
	p.bulk = func() ([]byte, error) { return []byte{RecordTick, 1, 0, 0x01}, nil }
	d := newTestDevice(p)
	d.DrainTimeout = 20 * time.Millisecond
	err := d.Start(context.Background(), 15)
	if !errors.Is(err, ErrNotQuiet) {
		t.Fatalf("err = %v, want ErrNotQuiet", err)
	}
	if got := outReqs(p.calls); !bytes.Equal(got, []uint8{RequestPower, RequestConfigure, RequestChannel, RequestChannel, RequestStop, RequestPower}) {
		t.Fatalf("commands = %v, want no start and a stop/power-off cleanup", got)
	}
	if d.Started() {
		t.Fatal("started although the endpoint never went quiet")
	}
}

func TestStartDrainReadErrorStops(t *testing.T) {
	p := newFakePort()
	p.bulk = func() ([]byte, error) { return nil, usb.ErrDisconnected }
	d := newTestDevice(p)
	err := d.Start(context.Background(), 15)
	if !errors.Is(err, usb.ErrDisconnected) {
		t.Fatalf("err = %v, want ErrDisconnected", err)
	}
	if got := outReqs(p.calls); !bytes.Equal(got, []uint8{RequestPower, RequestConfigure, RequestChannel, RequestChannel, RequestStop, RequestPower}) {
		t.Fatalf("commands = %v, want no start and a stop/power-off cleanup", got)
	}
}

func TestContextCancellationStillStops(t *testing.T) {
	p := newFakePort()
	p.readyZeros = 1 << 30
	d := newTestDevice(p)
	d.ReadyTimeout = time.Second
	d.PollInterval = 5 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := d.Start(ctx, 15)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context deadline", err)
	}
	if got := outReqs(p.calls); !bytes.Equal(got, []uint8{RequestPower, RequestStop, RequestPower}) {
		t.Fatalf("commands after cancel = %v", got)
	}
}

func TestCloseReleasesEvenIfStopFails(t *testing.T) {
	stopErr := errors.New("stop failed")
	powerErr := errors.New("power failed")
	closeErr := errors.New("close failed")
	p := newFakePort()
	d := newTestDevice(p)
	if err := d.Start(context.Background(), 15); err != nil {
		t.Fatal(err)
	}
	p.failOut = map[uint8]error{RequestStop: stopErr, RequestPower: powerErr}
	p.closeErr = closeErr
	err := d.Close(context.Background())
	if !errors.Is(err, stopErr) || !errors.Is(err, powerErr) || !errors.Is(err, closeErr) {
		t.Fatalf("close err = %v (want all three failures)", err)
	}
	if got := outReqs(p.calls); !bytes.Equal(got[len(got)-2:], []uint8{RequestStop, RequestPower}) {
		t.Fatalf("close did not attempt stop and power-off: %v", got)
	}
	if p.closed != 1 {
		t.Fatalf("port closed %d times, want 1", p.closed)
	}
	if !d.Started() {
		t.Fatal("failed Stop cleared Started before cleanup succeeded")
	}
}

func TestFailedStopRetriedByLaterClose(t *testing.T) {
	stopErr := errors.New("stop failed")
	powerErr := errors.New("power failed")
	p := newFakePort()
	d := newTestDevice(p)
	if err := d.Start(context.Background(), 15); err != nil {
		t.Fatal(err)
	}
	p.failOut = map[uint8]error{RequestStop: stopErr, RequestPower: powerErr}
	if err := d.Stop(context.Background()); !errors.Is(err, stopErr) || !errors.Is(err, powerErr) {
		t.Fatalf("Stop err = %v, want stop and power failures", err)
	}
	if !d.Started() {
		t.Fatal("failed Stop cleared Started before cleanup succeeded")
	}
	// Close retries the failed cleanup on the still-open port.
	p.failOut = nil
	before := len(p.calls)
	if err := d.Close(context.Background()); err != nil {
		t.Fatalf("Close after failed Stop: %v", err)
	}
	if got := outReqs(p.calls[before:]); !bytes.Equal(got, []uint8{RequestStop, RequestPower}) {
		t.Fatalf("retry cleanup = %v, want stop and power-off", got)
	}
	if d.Started() {
		t.Fatal("Started still true after successful retry")
	}
	if p.closed != 1 {
		t.Fatalf("port closed %d times, want 1", p.closed)
	}
}

func TestAlreadyStarted(t *testing.T) {
	p := newFakePort()
	d := newTestDevice(p)
	if err := d.Start(context.Background(), 15); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background(), 15); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("second Start err = %v, want ErrAlreadyStarted", err)
	}
}

func TestReadRequiresBulkInEndpoint(t *testing.T) {
	p := newFakePort()
	d := New(p, 0)
	if _, err := d.Read(context.Background(), time.Millisecond); err == nil {
		t.Fatal("Read with no bulk IN endpoint succeeded")
	}
	d = New(p, 0x83)
	if _, err := d.Read(context.Background(), time.Millisecond); !errors.Is(err, usb.ErrTimeout) {
		t.Fatalf("Read err = %v, want ErrTimeout from fake port", err)
	}
}
