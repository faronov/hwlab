package cc2531

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/usb"
	"github.com/faronov/hwlab/plugins/cc2531/protocol"
)

const (
	defaultDwell      = time.Second
	defaultMinPackets = 3
	maxDwell          = 60 * time.Second
)

// ParseChannels parses "11-26", "15,20,25" or "11-14,20"; empty means all.
func ParseChannels(spec string) ([]int, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" || spec == "all" {
		out := make([]int, 0, protocol.MaxChannel-protocol.MinChannel+1)
		for c := protocol.MinChannel; c <= protocol.MaxChannel; c++ {
			out = append(out, c)
		}
		return out, nil
	}
	seen := map[int]bool{}
	var out []int
	add := func(c int) error {
		if c < protocol.MinChannel || c > protocol.MaxChannel {
			return fmt.Errorf("channel %d out of range [%d,%d]", c, protocol.MinChannel, protocol.MaxChannel)
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
		return nil
	}
	for _, part := range strings.Split(spec, ",") {
		lo, hi, isRange := strings.Cut(strings.TrimSpace(part), "-")
		a, err := strconv.Atoi(strings.TrimSpace(lo))
		if err != nil {
			return nil, fmt.Errorf("bad channel %q", part)
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(strings.TrimSpace(hi)); err != nil || b < a {
				return nil, fmt.Errorf("bad channel range %q", part)
			}
		}
		for c := a; c <= b; c++ {
			if err := add(c); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

type chanStats struct {
	packets          int
	rssiMin, rssiMax int
	rssiSum, lqiSum  int
	elapsed          time.Duration
}

// scan dwells on each channel and reports activity. It listens only; no
// frames are transmitted. The device is stopped and its interface released on
// every exit path.
func (p *Plugin) scan(ctx context.Context, deviceID string, args map[string]any) (_ map[string]any, retErr error) {
	spec, _ := args["channels"].(string)
	if f, ok := args["channels"].(float64); ok {
		spec = strconv.Itoa(int(f))
	}
	chans, err := ParseChannels(spec)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	dwell := defaultDwell
	if v, ok := args["dwell_ms"].(float64); ok && v > 0 {
		dwell = time.Duration(v * float64(time.Millisecond))
	}
	if dwell > maxDwell {
		return nil, status.Errorf(codes.InvalidArgument, "dwell_ms must be at most %d", maxDwell.Milliseconds())
	}
	minPk := defaultMinPackets
	if v, ok := args["min_packets"].(float64); ok && v >= 1 {
		minPk = int(v)
	}
	entry, err := p.resolve(deviceID)
	if err != nil {
		return nil, err
	}
	release, err := p.acquire(deviceID)
	if err != nil {
		return nil, err
	}
	defer release()
	if p.open == nil {
		return nil, status.Error(codes.Unavailable, "CC2531 USB opener is not available")
	}
	port, err := p.open(entry, entry.Interface, usb.OpenOptions{})
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "open CC2531 %s: %v (is another program holding it? are you in the dialout group?)", deviceID, err)
	}
	if _, err := p.resolve(deviceID); err != nil {
		_ = port.Close()
		return nil, err
	}
	dev := protocol.New(port, entry.BulkIn)
	defer func() {
		if cerr := dev.Close(context.Background()); cerr != nil {
			if retErr == nil {
				retErr = status.Errorf(codes.Unavailable, "close CC2531 sniffer: %v", cerr)
			} else {
				retErr = errors.Join(retErr, cerr)
			}
		}
	}()

	started := time.Now()
	results := make([]any, 0, len(chans))
	var active []any
	for _, ch := range chans {
		if err := dev.Start(ctx, ch); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, status.Errorf(codes.Unavailable, "scan channel %d: %v", ch, err)
		}
		st := chanStats{rssiMin: math.MaxInt, rssiMax: math.MinInt}
		parser := protocol.NewParser()
		dctx, cancel := context.WithTimeout(ctx, dwell)
		t0 := time.Now()
		var readErr error
		for {
			b, rerr := dev.Read(dctx, readTimeout)
			if len(b) > 0 {
				if ferr := parser.Feed(b, func(r protocol.Record) {
					if r.Type != protocol.RecordData {
						return
					}
					f := r.Frame
					st.packets++
					st.rssiSum += f.RSSI
					st.lqiSum += int(f.LQI)
					st.rssiMin = min(st.rssiMin, f.RSSI)
					st.rssiMax = max(st.rssiMax, f.RSSI)
				}); ferr != nil {
					readErr = ferr
					break
				}
			}
			if rerr != nil {
				if dctx.Err() != nil {
					break
				}
				if errors.Is(rerr, usb.ErrTimeout) {
					continue
				}
				readErr = rerr
				break
			}
		}
		st.elapsed = time.Since(t0)
		cancel()
		stopErr := dev.Stop(context.Background())
		if stopErr != nil {
			stopErr = status.Errorf(codes.Unavailable, "stop scan channel %d: %v", ch, stopErr)
		}
		if ctx.Err() != nil {
			if stopErr != nil {
				return nil, errors.Join(ctx.Err(), stopErr)
			}
			return nil, ctx.Err()
		}
		if readErr != nil {
			err := status.Errorf(codes.Unavailable, "scan channel %d: %v", ch, readErr)
			if stopErr != nil {
				return nil, errors.Join(err, stopErr)
			}
			return nil, err
		}
		if stopErr != nil {
			return nil, stopErr
		}
		row := map[string]any{
			"channel":       float64(ch),
			"packets":       float64(st.packets),
			"packets_per_s": round(float64(st.packets)/st.elapsed.Seconds(), 2),
		}
		if st.packets > 0 {
			row["rssi_min_dbm"] = float64(st.rssiMin)
			row["rssi_max_dbm"] = float64(st.rssiMax)
			row["rssi_mean_dbm"] = round(float64(st.rssiSum)/float64(st.packets), 1)
			row["lqi_mean"] = round(float64(st.lqiSum)/float64(st.packets), 1)
		}
		likely := st.packets >= minPk
		row["likely_active"] = likely
		if likely {
			active = append(active, float64(ch))
		}
		results = append(results, row)
	}
	note := "likely_active means at least min_packets frames were heard while dwelling; it says nothing about network identity"
	out := map[string]any{
		"firmware": FirmwareTI, "receiver_verified": true,
		"channels": results, "likely_active": active, "dwell_ms": float64(dwell.Milliseconds()),
		"min_packets": float64(minPk), "total_ms": float64(time.Since(started).Milliseconds()),
		"note": note,
	}
	if id, ok := dev.Identity(); ok {
		out["identity"] = id.Hex()
	}
	return out, nil
}

func round(v float64, places int) float64 {
	p := math.Pow(10, float64(places))
	return math.Round(v*p) / p
}
