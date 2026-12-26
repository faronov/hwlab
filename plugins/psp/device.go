package psp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/faronov/hwlab/plugins/psp/protocol"
	"github.com/faronov/hwlab/plugins/uart"
)

const (
	// DefaultBaud is the documented RS-232 setting of the PSP series.
	DefaultBaud = 2400
	// DefaultTimeout covers a 2400 baud reply (an L line is ~50 bytes, about
	// 0.21 s on the wire) plus device processing.
	DefaultTimeout = 2 * time.Second
	// outputOffSettle is how long a real PSP-2010 takes to reflect KOD in the
	// net status flag (observed ~0.3-0.5 s; KOE can be ignored while residual
	// current readback remains, cleared by a second KOD).
	outputOffSettle = 500 * time.Millisecond
	// maxReplyBytes bounds a response line; valid replies are < 64 bytes.
	maxReplyBytes = 256
	// outputVerifyAttempts bounds KOE/KOD sends when the status flag does not
	// confirm the requested state; both commands are idempotent.
	outputVerifyAttempts = 2
	outputVerifyTimeout  = 1 * time.Second
	outputVerifyPoll     = 100 * time.Millisecond
	// setpointVerifyAttempts/Timeout bound verification of SV/SU/SI/SP
	// setpoint commands whose status must reflect the expected value.
	setpointVerifyAttempts = 2
	setpointVerifyTimeout  = 1 * time.Second
	setpointVerifyPoll     = 100 * time.Millisecond
	// residualCurrentThresholdA is the current readback above zero seen after
	// a first KOD (~0.009-0.011 A); KOE is ignored until a second KOD clears
	// it to 0.000.
	residualCurrentThresholdA = 0.0005
	// probeAttempts bounds retries of the read-only L probe at open; the first
	// reply after a fresh adapter open was once corrupted in its first field.
	probeAttempts   = 3
	probeRetryDelay = 100 * time.Millisecond
)

// Port is the serial line the PSP plugin needs. plugins/uart's Port satisfies
// it (pure Go, no cgo).
type Port interface {
	io.ReadWriteCloser
	SetReadTimeout(d time.Duration) error
	SetDTR(on bool) error
	ResetInput() error
}

// OpenPort opens a serial port in the mode the supply uses (8N1, no flow
// control) at baud. It is a variable so tests can replace it; production code
// uses uart.OpenPort.
func OpenPort(path string, baud int) (Port, error) {
	p, err := uart.OpenPort(path, uart.Mode{
		Baud: baud, DataBits: 8, Parity: "none", StopBits: "1", Flow: uart.FlowNone,
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

type device struct {
	id     string
	path   string
	baud   int
	port   Port
	model  string
	rating protocol.Profile
	// timeout bounds one command-response exchange.
	timeout time.Duration
	// offOnClose sends KOD before the port closes, for experiments that opt in.
	offOnClose bool

	mu sync.Mutex // serialises commands and status exchanges
}

func isPtyPath(path string) bool {
	return strings.HasPrefix(path, "/dev/pts/") || path == "/dev/ptmx"
}

// openDevice connects and probes the line with L. A port that does not answer
// with a parseable L reply is not a PSP (or the cable/DTR is wrong).
func openDevice(open Opener, e Entry, opts options) (*device, error) {
	return openDeviceContext(context.Background(), open, e, opts)
}

func openDeviceContext(ctx context.Context, open Opener, e Entry, opts options) (*device, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	port, err := open(e, opts.path, opts.baud)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = port.Close()
		return nil, err
	}
	if !isPtyPath(opts.path) {
		// dtr is the explicit desired DTR level: true asserts it (pin 4 /
		// +12 V), false deasserts it. PTYs have no modem lines and skip this.
		if err := port.SetDTR(opts.dtr); err != nil {
			_ = port.Close()
			if opts.dtr {
				return nil, fmt.Errorf("assert DTR (needed for pin 4 / +12 V and readback): %w", err)
			}
			return nil, fmt.Errorf("deassert DTR: %w", err)
		}
	}
	d := &device{
		id:         e.ID,
		path:       opts.path,
		baud:       opts.baud,
		port:       port,
		model:      opts.model,
		rating:     opts.profile,
		timeout:    opts.timeout,
		offOnClose: opts.offOnClose,
	}
	var probeErr error
	for attempt := 0; attempt < probeAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			probeErr = err
			break
		}
		if _, err := d.statusCtx(ctx); err == nil {
			return d, nil
		} else {
			probeErr = err
		}
		if ctx.Err() != nil {
			break
		}
		if attempt+1 < probeAttempts {
			if err := sleepContext(ctx, probeRetryDelay); err != nil {
				probeErr = err
				break
			}
		}
	}
	_ = port.Close()
	return nil, fmt.Errorf("probe with L failed (want a GW Instek PSP on %s at %d 8N1; use a GTL-232A-type cable with DTR wired to pin 4, and check permissions): %w", opts.path, opts.baud, probeErr)
}

// status sends L and returns the decoded reply.
func (d *device) status() (protocol.Status, error) {
	return d.statusCtx(context.Background())
}

func (d *device) statusCtx(ctx context.Context) (protocol.Status, error) {
	if err := ctx.Err(); err != nil {
		return protocol.Status{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return protocol.Status{}, err
	}
	return d.statusLockedCtx(ctx)
}

// execute optionally sends a mutating command and then reads L. The device
// acknowledges no set command, so the follow-up L is the only confirmation.
func (d *device) execute(command string) (protocol.Status, error) {
	return d.executeCtx(context.Background(), command)
}

func (d *device) executeCtx(ctx context.Context, command string) (protocol.Status, error) {
	if err := ctx.Err(); err != nil {
		return protocol.Status{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return protocol.Status{}, err
	}
	if command != "" {
		if err := d.writeLocked(command); err != nil {
			return protocol.Status{}, err
		}
	}
	return d.statusLockedCtx(ctx)
}

// executeVerifiedCtx sends an idempotent setpoint command and verifies the
// expected field in L with bounded retries. If the device keeps reporting a
// stale value (dropped/delayed command), it returns an error instead of the
// old status as success.
func (d *device) executeVerifiedCtx(ctx context.Context, command, target string, verify func(protocol.Status) bool) (protocol.Status, error) {
	if err := ctx.Err(); err != nil {
		return protocol.Status{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var last protocol.Status
	for attempt := 0; attempt < setpointVerifyAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return protocol.Status{}, err
		}
		if err := d.writeLocked(command); err != nil {
			return protocol.Status{}, err
		}
		deadline := time.Now().Add(setpointVerifyTimeout)
		for {
			if err := ctx.Err(); err != nil {
				return protocol.Status{}, err
			}
			st, err := d.statusLockedCtx(ctx)
			if err != nil {
				return protocol.Status{}, fmt.Errorf("read status after %s: %w", target, err)
			}
			last = st
			if verify(st) {
				return st, nil
			}
			if time.Now().After(deadline) {
				break
			}
			if err := sleepContext(ctx, setpointVerifyPoll); err != nil {
				return protocol.Status{}, err
			}
		}
	}
	return last, fmt.Errorf("setpoint status not updated after %d commands (%s; last L reply %q)", setpointVerifyAttempts, target, last.Reply)
}

// setOutput sends KOE/KOD and verifies the output_on flag in the subsequent
// L reply, retrying within outputVerifyTimeout. KOD also waits the observed
// output-off settle before the first status query.
func (d *device) setOutput(on bool) (protocol.Status, error) {
	return d.setOutputCtx(context.Background(), on)
}

func (d *device) setOutputCtx(ctx context.Context, on bool) (protocol.Status, error) {
	if err := ctx.Err(); err != nil {
		return protocol.Status{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return protocol.Status{}, err
	}
	return d.setOutputLocked(ctx, on)
}

// setOutputLocked is setOutput with d.mu held; close uses it to verify the
// output is off before releasing the port.
func (d *device) setOutputLocked(ctx context.Context, on bool) (protocol.Status, error) {
	cmd := protocol.OutputOff()
	target := "off"
	if on {
		cmd = protocol.OutputOn()
		target = "on"
	}
	var last protocol.Status
	for attempt := 0; attempt < outputVerifyAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return protocol.Status{}, err
		}
		if attempt > 0 && on && last.CurrentA > residualCurrentThresholdA {
			// After a KOD the flag turns off before the current readback
			// clears (~0.009-0.011 A); KOE is ignored in that state, and a
			// second KOD clears it to 0.000. Do that before retrying KOE.
			if err := d.writeLocked(protocol.OutputOff()); err != nil {
				return protocol.Status{}, err
			}
			if err := sleepContext(ctx, outputOffSettle); err != nil {
				return protocol.Status{}, err
			}
			st, err := d.statusLockedCtx(ctx)
			if err != nil {
				return protocol.Status{}, fmt.Errorf("clear residual output-off state: %w", err)
			}
			last = st
		}
		if err := d.writeLocked(cmd); err != nil {
			return protocol.Status{}, err
		}
		if !on {
			// The output-off relay/status changes ~0.3-0.4 s after KOD; an
			// immediate L would return the stale output_on value.
			if err := sleepContext(ctx, outputOffSettle); err != nil {
				return protocol.Status{}, err
			}
		}
		deadline := time.Now().Add(outputVerifyTimeout)
		for {
			if err := ctx.Err(); err != nil {
				return protocol.Status{}, err
			}
			st, err := d.statusLockedCtx(ctx)
			if err != nil {
				return protocol.Status{}, fmt.Errorf("read status after output %s: %w", target, err)
			}
			last = st
			if on {
				if st.OutputOn {
					return st, nil
				}
				if st.CurrentA > residualCurrentThresholdA && attempt+1 < outputVerifyAttempts {
					// KOE was ignored while a residual off current was
					// still present; retry after clearing it with KOD.
					break
				}
			} else if !st.OutputOn {
				if st.CurrentA > residualCurrentThresholdA && attempt+1 < outputVerifyAttempts {
					// Send another KOD to clear the residual readback so a
					// later KOE is accepted.
					break
				}
				return st, nil
			}
			if time.Now().After(deadline) {
				break
			}
			if err := sleepContext(ctx, outputVerifyPoll); err != nil {
				return protocol.Status{}, err
			}
		}
	}
	return last, fmt.Errorf("output did not switch %s after %d commands (status output_on=%v)", target, outputVerifyAttempts, last.OutputOn)
}

func (d *device) statusLockedCtx(ctx context.Context) (protocol.Status, error) {
	reply, err := d.queryLockedCtx(ctx, protocol.CmdStatus())
	if err != nil {
		return protocol.Status{}, err
	}
	st, err := protocol.ParseStatus(reply)
	if err != nil {
		return protocol.Status{}, fmt.Errorf("malformed L reply %q: %w", reply, err)
	}
	return st, nil
}

func (d *device) writeLocked(command string) error {
	if err := d.port.ResetInput(); err != nil {
		return fmt.Errorf("flush input: %w", err)
	}
	if _, err := io.WriteString(d.port, command); err != nil {
		return fmt.Errorf("write command: %w", err)
	}
	return nil
}

// queryLocked writes one command and reads one response line. One command is
// outstanding at a time; no retry is attempted after a timeout because a late
// reply would desynchronise the next exchange.
func (d *device) queryLocked(command string) (string, error) {
	return d.queryLockedCtx(context.Background(), command)
}

func (d *device) queryLockedCtx(ctx context.Context, command string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := d.writeLocked(command); err != nil {
		return "", err
	}
	deadline := time.Now().Add(d.timeout)
	ctxDeadline := false
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
		ctxDeadline = true
	}
	var buf []byte
	tmp := make([]byte, 64)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if ctxDeadline {
				return "", context.DeadlineExceeded
			}
			return "", fmt.Errorf("no reply within %s", d.timeout)
		}
		slice := remaining
		if ctx.Done() != nil && slice > 50*time.Millisecond {
			// Keep reads short enough that cancellation interrupts a
			// blocked exchange promptly.
			slice = 50 * time.Millisecond
		}
		if err := d.port.SetReadTimeout(slice); err != nil {
			return "", fmt.Errorf("set read timeout: %w", err)
		}
		n, err := d.port.Read(tmp)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", ctxErr
			}
			if errors.Is(err, io.EOF) {
				return "", io.ErrUnexpectedEOF
			}
			return "", fmt.Errorf("read reply: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if n == 0 {
			if time.Now().After(deadline) {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				if ctxDeadline {
					return "", context.DeadlineExceeded
				}
				return "", fmt.Errorf("no reply within %s", d.timeout)
			}
			continue
		}
		buf = append(buf, tmp[:n]...)
		if len(buf) > maxReplyBytes {
			return "", fmt.Errorf("reply exceeds %d bytes", maxReplyBytes)
		}
		if idx := bytes.IndexByte(buf, '\n'); idx >= 0 {
			line := string(buf[:idx+1])
			return protocol.StripTerminator(line)
		}
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// close sends KOD first only when the device was opened with off_on_close.
// A plain transient invoke never sets that option, so an explicit set_output
// survives the end of the call.
func (d *device) close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var offErr, closeErr error
	if d.offOnClose {
		if _, err := d.setOutputLocked(context.Background(), false); err != nil {
			offErr = fmt.Errorf("off_on_close: output off not confirmed (MAY STILL BE ON): %w", err)
		}
	}
	closeErr = d.port.Close()
	if closeErr != nil {
		return errors.Join(offErr, fmt.Errorf("close port: %w", closeErr))
	}
	return offErr
}
