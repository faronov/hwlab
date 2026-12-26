package plugin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/apperr"
	"github.com/faronov/hwlab/internal/usb"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// ErrLost is returned when the connection to a plugin broke although its
// process has not been seen to exit.
var ErrLost = errors.New("connection to the plugin lost")

// Invoke calls a method. dangerous says that the call can change the hardware
// (its danger level is not SAFE); see Outcome.
func Invoke(ctx context.Context, b Backend, req *pluginv1.InvokeRequest, dangerous bool) (*pluginv1.InvokeResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err // nothing was sent
	}
	resp, err := b.Invoke(ctx, req)
	return resp, Outcome(ctx, dangerous, req.GetCapability()+"."+req.GetMethod(), err)
}

// Outcome turns the error of a dangerous call that got no orderly answer (the
// plugin crashed, the connection or the device was lost, the call was cut off)
// into UNKNOWN_OUTCOME: the hardware may have been changed in part, so
// repeating the call is not a remedy. Other errors pass unchanged.
func Outcome(ctx context.Context, dangerous bool, call string, err error) error {
	if err == nil || !dangerous {
		return err
	}
	why := ""
	switch {
	case errors.Is(err, ErrCrashed), errors.Is(err, ErrLost), strings.Contains(err.Error(), "plugin panic:"):
		why = "the plugin died during it"
	case ctx.Err() != nil, cutOff(ctx, err):
		why = "it was cut off"
	case deviceGone(err):
		why = "the device disappeared during it"
	default:
		return err
	}
	return &apperr.Error{Code: apperr.UnknownOutcome, Err: err,
		Msg: fmt.Sprintf("%s has an unknown outcome, %s: %v. Do not repeat it: list the devices and read the state back first", call, why, err)}
}

// NotClosed reports a device that was not closed properly although it may be
// what powers or holds the target. ctx is that of the close.
func NotClosed(ctx context.Context, name string, err error) error {
	msg := fmt.Sprintf("closing %s failed: %v", name, err)
	const unknown = "whether it still powers or holds the target is unknown, check it by hand"
	switch {
	case errors.Is(err, ErrCrashed), errors.Is(err, ErrLost):
		msg = fmt.Sprintf("%s was not closed, its plugin died: %v; %s", name, err, unknown)
	case ctx.Err() != nil:
		msg = fmt.Sprintf("closing %s got no answer in time: %v; %s", name, err, unknown)
	}
	return &apperr.Error{Code: apperr.UnknownOutcome, Err: err, Msg: msg}
}

// cutOff recognises a deadline that the plugin's side of the connection saw
// first, a moment before ctx itself expires.
func cutOff(ctx context.Context, err error) bool {
	limit, ok := ctx.Deadline()
	return ok && time.Until(limit) < time.Second && status.Code(err) == codes.DeadlineExceeded
}

func deviceGone(err error) bool {
	if errors.Is(err, usb.ErrDisconnected) {
		return true
	}
	st, ok := status.FromError(err)
	return ok && (strings.Contains(st.Message(), "DEVICE_GONE") || strings.Contains(st.Message(), usb.ErrDisconnected.Error()))
}
