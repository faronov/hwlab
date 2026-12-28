package protocol

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/faronov/hwlab/internal/usb"
)

// Valid IEEE 802.15.4 2.4 GHz channels.
const (
	MinChannel = 11
	MaxChannel = 26
)

// TI Packet Sniffer USB control requests and values.
const (
	RequestTypeVendorOut = 0x40
	RequestTypeVendorIn  = 0xc0

	RequestIdentity  = 192
	RequestPower     = 197
	RequestReady     = 198
	RequestConfigure = 201
	RequestChannel   = 210
	RequestStart     = 208
	RequestStop      = 209

	ReadyStatus = 0x04
	ChipCC2531  = 0x2531
)

var (
	// ErrProtocol marks a response that does not follow the TI sniffer
	// protocol (short identity, wrong chip id, unexpected ready status).
	ErrProtocol = errors.New("cc2531: protocol error")
	// ErrChannel means the channel is outside [MinChannel, MaxChannel].
	ErrChannel = errors.New("cc2531: channel out of range")
	// ErrReadyTimeout means the radio did not report ready before the
	// configured deadline.
	ErrReadyTimeout = errors.New("cc2531: radio ready timeout")
	// ErrAlreadyStarted means Start was called while the receiver is active.
	ErrAlreadyStarted = errors.New("cc2531: receiver already started")
	// ErrNotQuiet means the bulk IN endpoint kept delivering data with the
	// receiver stopped, so leftovers could not be told apart from new frames.
	ErrNotQuiet = errors.New("cc2531: bulk IN endpoint not quiet before start")
)

// Identity is the response to the identity control request. Raw is kept
// verbatim; ChipID is the little-endian part id in its first two bytes.
type Identity struct {
	Raw    []byte
	ChipID uint16
}

// Hex returns the raw identity response in lowercase hex.
func (i Identity) Hex() string { return hex.EncodeToString(i.Raw) }

// Device drives one TI CC2531 Packet Sniffer interface. The port must already
// be opened and claimed on interface 0 (the plugin's opener does that). Device
// operations are not safe for concurrent use.
type Device struct {
	port usb.Port

	// BulkIn is the descriptor's bulk IN endpoint address (0x83 on the
	// reference dongle).
	BulkIn uint8

	// ReadyTimeout bounds the ready-status polling loop; PollInterval is the
	// delay between polls.
	ReadyTimeout time.Duration
	PollInterval time.Duration
	// CommandTimeout bounds one control transfer (0 means no extra timeout;
	// the caller's context still applies). StopTimeout bounds the cleanup
	// stop/power-off transfers.
	CommandTimeout time.Duration
	StopTimeout    time.Duration
	// DrainTimeout bounds how long Start discards bytes left in the bulk IN
	// endpoint before it starts the receiver; DrainReadTimeout is one read
	// while draining (a read that times out means the endpoint is empty).
	DrainTimeout     time.Duration
	DrainReadTimeout time.Duration

	identity *Identity
	drained  int
	started  bool
	powered  bool
}

// New wraps a claimed interface-0 port. The caller keeps responsibility for
// Close, which best-effort stops the radio and releases the interface.
func New(port usb.Port, bulkIn uint8) *Device {
	return &Device{
		port: port, BulkIn: bulkIn,
		ReadyTimeout: 2 * time.Second, PollInterval: 10 * time.Millisecond,
		CommandTimeout: 2 * time.Second, StopTimeout: time.Second,
		DrainTimeout: 500 * time.Millisecond, DrainReadTimeout: 20 * time.Millisecond,
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (d *Device) commandCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	if d.CommandTimeout > 0 {
		return context.WithTimeout(ctx, d.CommandTimeout)
	}
	return ctx, func() {}
}

func (d *Device) controlIn(ctx context.Context, req uint8, value, index uint16, length int) ([]byte, error) {
	cctx, cancel := d.commandCtx(ctx)
	defer cancel()
	b, err := d.port.ControlIn(cctx, RequestTypeVendorIn, req, value, index, length)
	if err != nil {
		return nil, fmt.Errorf("cc2531: control IN request %d (value %d, index %d): %w", req, value, index, err)
	}
	return b, nil
}

func (d *Device) controlOut(ctx context.Context, req uint8, value, index uint16, data []byte) error {
	cctx, cancel := d.commandCtx(ctx)
	defer cancel()
	if err := d.port.ControlOut(cctx, RequestTypeVendorOut, req, value, index, data); err != nil {
		return fmt.Errorf("cc2531: control OUT request %d (value %d, index %d): %w", req, value, index, err)
	}
	return nil
}

// Identify reads and validates the dongle's identity response. It does not
// change the radio state.
func (d *Device) Identify(ctx context.Context) (Identity, error) {
	b, err := d.controlIn(ctx, RequestIdentity, 0, 0, 256)
	if err != nil {
		return Identity{}, fmt.Errorf("cc2531: identify: %w", err)
	}
	if len(b) < 2 {
		return Identity{}, fmt.Errorf("%w: identity response has %d bytes (want at least 2)", ErrProtocol, len(b))
	}
	chip := binary.LittleEndian.Uint16(b[:2])
	if chip != ChipCC2531 {
		return Identity{}, fmt.Errorf("%w: identity chip id 0x%04x (want 0x%04x), response %s", ErrProtocol, chip, ChipCC2531, hex.EncodeToString(b))
	}
	id := Identity{Raw: append([]byte(nil), b...), ChipID: chip}
	d.identity = &id
	return id, nil
}

func validateChannel(channel int) error {
	if channel < MinChannel || channel > MaxChannel {
		return fmt.Errorf("%w: %d (want %d..%d)", ErrChannel, channel, MinChannel, MaxChannel)
	}
	return nil
}

// Configure powers the radio, waits until it reports ready, applies the
// observed configure request, selects the channel and prepares the receiver.
// Start adds the final capture-start request.
func (d *Device) Configure(ctx context.Context, channel int) error {
	if err := validateChannel(channel); err != nil {
		return err
	}
	if d.started {
		return ErrAlreadyStarted
	}
	if d.identity == nil {
		if _, err := d.Identify(ctx); err != nil {
			return d.fail(ctx, err)
		}
	}
	// Mark powered before the request so a failed transfer still gets a
	// best-effort power-off attempt.
	d.powered = true
	if err := d.controlOut(ctx, RequestPower, 0, 4, nil); err != nil {
		return d.fail(ctx, err)
	}
	if err := d.waitReady(ctx); err != nil {
		return d.fail(ctx, err)
	}
	if err := d.controlOut(ctx, RequestConfigure, 0, 0, nil); err != nil {
		return d.fail(ctx, err)
	}
	if err := d.controlOut(ctx, RequestChannel, 0, 0, []byte{byte(channel)}); err != nil {
		return d.fail(ctx, err)
	}
	if err := d.controlOut(ctx, RequestChannel, 0, 1, []byte{0x00}); err != nil {
		return d.fail(ctx, err)
	}
	return nil
}

func (d *Device) waitReady(ctx context.Context) error {
	deadline := time.Now().Add(d.ReadyTimeout)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := d.controlIn(ctx, RequestReady, 0, 0, 1)
		if err != nil {
			return fmt.Errorf("cc2531: poll radio ready: %w", err)
		}
		if len(b) != 1 {
			return fmt.Errorf("%w: ready response has %d bytes (want 1)", ErrProtocol, len(b))
		}
		switch b[0] {
		case ReadyStatus:
			return nil
		case 0x00:
			if !time.Now().Before(deadline) {
				return fmt.Errorf("%w after %s", ErrReadyTimeout, d.ReadyTimeout)
			}
			if err := sleepCtx(ctx, d.PollInterval); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: unexpected ready status 0x%02x", ErrProtocol, b[0])
		}
	}
}

// Start configures the receiver on channel and sends the start request. If
// identification, configuration or start fails, it makes a best-effort stop
// and power-off attempt before returning the (possibly joined) error.
func (d *Device) Start(ctx context.Context, channel int) error {
	if err := validateChannel(channel); err != nil {
		return err
	}
	if d.started {
		return ErrAlreadyStarted
	}
	if err := d.Configure(ctx, channel); err != nil {
		return err
	}
	// The receiver is configured but not started, so nothing new arrives:
	// whatever the endpoint still holds is left from the previous channel or
	// capture (a record cut at a 64-byte packet boundary, or a whole record),
	// and a fresh parser must not see it.
	if err := d.drain(ctx); err != nil {
		return d.fail(ctx, err)
	}
	if err := d.controlOut(ctx, RequestStart, 0, 0, nil); err != nil {
		return d.fail(ctx, err)
	}
	d.started = true
	return nil
}

// drain reads the bulk IN endpoint until a read times out, discarding what it
// returns, for at most DrainTimeout. A timed-out bulk IN loses no data and
// means nothing was waiting.
func (d *Device) drain(ctx context.Context) error {
	d.drained = 0
	if d.BulkIn == 0 || d.DrainTimeout <= 0 {
		return nil
	}
	deadline := time.Now().Add(d.DrainTimeout)
	for {
		b, err := d.port.BulkIn(ctx, d.BulkIn, ReadBufferSize, d.DrainReadTimeout)
		d.drained += len(b)
		if err != nil {
			if errors.Is(err, usb.ErrTimeout) {
				return nil
			}
			return fmt.Errorf("cc2531: discard leftover bulk IN data before start: %w", err)
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%w: still delivering after %s (%d bytes discarded)", ErrNotQuiet, d.DrainTimeout, d.drained)
		}
	}
}

// Discarded reports how many leftover bytes the last Start read from the bulk
// IN endpoint and threw away before it started the receiver.
func (d *Device) Discarded() int { return d.drained }

// fail attempts cleanup with a fresh bounded context, independent of a
// cancelled or expired caller context, and joins any cleanup error.
func (d *Device) fail(ctx context.Context, cause error) error {
	if cleanupErr := d.Stop(ctx); cleanupErr != nil {
		return errors.Join(cause, cleanupErr)
	}
	return cause
}

// Stop sends the stop and power-off requests best-effort. Both are attempted
// even if the first fails. It is a no-op when neither configuration nor
// capture was started. It deliberately uses a context detached from the
// caller's cancellation and bounded by StopTimeout.
//
// State flags are cleared only for commands that succeed, so a later Stop or
// Close retries cleanup after a failed transfer instead of assuming the radio
// is stopped.
func (d *Device) Stop(_ context.Context) error {
	if !d.started && !d.powered {
		return nil
	}
	cctx, cancel := context.WithTimeout(context.Background(), d.StopTimeout)
	defer cancel()
	var errs []error
	if err := d.controlOut(cctx, RequestStop, 0, 0, nil); err != nil {
		errs = append(errs, fmt.Errorf("cc2531: stop: %w", err))
	} else {
		d.started = false
	}
	if err := d.controlOut(cctx, RequestPower, 0, 0, nil); err != nil {
		errs = append(errs, fmt.Errorf("cc2531: power off: %w", err))
	} else {
		d.powered = false
	}
	return errors.Join(errs...)
}

// Close makes a best-effort stop/power-off attempt and then releases the
// interface. Both the stop and the port close are attempted even if one fails.
func (d *Device) Close(ctx context.Context) error {
	stopErr := d.Stop(ctx)
	closeErr := d.port.Close()
	return errors.Join(stopErr, closeErr)
}

// Identity returns the identity response read and validated by the last
// Identify (Start reads it when it has not been read yet).
func (d *Device) Identity() (Identity, bool) {
	if d.identity == nil {
		return Identity{}, false
	}
	return *d.identity, true
}

// Started reports whether the receiver is active.
func (d *Device) Started() bool { return d.started }

// ReadBufferSize is the maximum bytes requested from one bulk IN transfer.
const ReadBufferSize = 4096

// Read performs one bulk IN transfer from the descriptor's bulk IN endpoint.
// The caller handles usb.ErrTimeout and cancellation. Read is added for the
// capture worker; control operations are not safe concurrently with it.
func (d *Device) Read(ctx context.Context, timeout time.Duration) ([]byte, error) {
	if d.BulkIn == 0 {
		return nil, fmt.Errorf("cc2531: bulk IN endpoint is not configured")
	}
	return d.port.BulkIn(ctx, d.BulkIn, ReadBufferSize, timeout)
}
