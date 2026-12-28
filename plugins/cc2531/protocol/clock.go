package protocol

import (
	"fmt"

	"github.com/faronov/hwlab/internal/clockmap"
)

// CC2531 device-timer facts. The sniffer timestamp is a 32-bit counter in
// 1/32 µs ticks; one tick is 31.25 ns and the counter wraps every 2^32 ticks
// (134.217728 s). Type-1 tick records carry the timestamp MSB and mark wraps.
const (
	TicksPerSecond = 32_000_000
	TickPeriodNs   = 1000.0 / 32.0 // 31.25 ns
	TickWrapTicks  = uint64(1) << 32
	TickWrapNs     = int64(134_217_728_000)

	// Clock reporting strings shared by capture metadata.
	ClockSource          = "device timer (1/32 us ticks), mapped by minimum-offset estimator"
	ClockResolutionNs    = 31.25
	ClockResolutionIntNs = 31 // 31.25 ns rounded for integer ClockInfo fields
	ClockNote            = "each timestamp marks the start of its frame, and the record is sent only after the frame ends, so host receive time trails it by more for longer frames; relative timing between frames is device-timer accurate; absolute alignment is late by the unknown minimum USB transit latency"
)

// TicksToNs converts 1/32 µs device ticks to nanoseconds, rounding to the
// nearest nanosecond. Four ticks are exactly 125 ns; use this instead of
// converting to whole microseconds so sub-microsecond timing is not lost.
func TicksToNs(ticks uint64) int64 {
	q, r := ticks/4, ticks%4
	return int64(q*125 + (r*125+2)/4)
}

// Timer reconstructs the 64-bit device timer from the 32-bit timestamps on
// type-0 records and the MSB rollover records of type 1.
//
// Type-1 records carry the high byte of the 32-bit timer at periodic
// intervals; a decrease marks a wrap (observed as 0xFC -> 0x00 in the live
// capture). A 32-bit timestamp that jumps from near the top of the range to
// near zero before the type-1 marker arrives also extends the timer, without
// double-counting the later marker.
//
// The order can also be the other way round. A frame's timestamp marks the
// start of the frame, but the record arrives after its end (about 2.8 ms for
// a 105-byte frame in the reference capture), so a frame that started just
// before a wrap can arrive after the 0x00 marker. Extend therefore places
// each timestamp in the timer period (previous, current or next) that puts
// it nearest the latest known point of the timer: the last frame or the last
// marker, whichever is later. A late frame then lands before the wrap without
// changing the wrap count.
type Timer struct {
	wraps        uint64
	seenData     bool
	last         uint64 // latest extended frame timestamp
	seenTick     bool
	lastTick     uint8
	tickAt       uint64 // extended timer value implied by the last marker
	inferredWrap bool   // the current wrap was already extended from data
}

// NewTimer returns a timer at wrap count zero.
func NewTimer() *Timer { return &Timer{} }

// Reset clears the reconstruction state for a new capture.
func (t *Timer) Reset() { *t = Timer{} }

// ObserveTick consumes a type-1 timestamp-MSB record.
func (t *Timer) ObserveTick(msb uint8) {
	if t.seenTick && msb < t.lastTick {
		if !t.inferredWrap {
			t.wraps++
		}
	}
	t.inferredWrap = false
	t.lastTick = msb
	t.seenTick = true
	t.tickAt = t.wraps<<32 | uint64(msb)<<24
}

// Extend converts a type-0 raw 32-bit timestamp into extended ticks since the
// timer started. Results are non-decreasing when frames arrive in order, also
// when a marker overtakes a frame that started before it.
func (t *Timer) Extend(raw uint32) uint64 {
	ref, haveRef := t.last, t.seenData
	if t.seenTick && (!haveRef || t.tickAt > ref) {
		ref, haveRef = t.tickAt, true
	}
	ext := t.wraps<<32 | uint64(raw)
	if haveRef {
		best, bestDist := ext, absDiff(ext, ref)
		if t.wraps > 0 {
			if prev := ext - TickWrapTicks; absDiff(prev, ref) < bestDist {
				best, bestDist = prev, absDiff(prev, ref)
			}
		}
		if next := ext + TickWrapTicks; absDiff(next, ref) < bestDist {
			best = next
			t.wraps++
			t.inferredWrap = true
		}
		ext = best
	}
	if !t.seenData || ext > t.last {
		t.last = ext
	}
	t.seenData = true
	return ext
}

func absDiff(a, b uint64) uint64 {
	if a > b {
		return a - b
	}
	return b - a
}

// Wraps returns how many 32-bit timer wraps have been reconstructed.
func (t *Timer) Wraps() uint64 { return t.wraps }

// ClockMap maps the device timer onto the session timeline; see
// internal/clockmap. Device timestamps for this plugin are mapped with
// MapNs(TicksToNs(extendedTicks), hostNs).
type ClockMap = clockmap.ClockMap

// ClockStats describes a ClockMap's mapping quality.
type ClockStats = clockmap.ClockStats

// NewClockMap returns a ClockMap with one-second windows.
func NewClockMap() *ClockMap { return clockmap.NewClockMap() }

// ClockMetadata returns the clock-quality fields to store in capture/artifact
// metadata. The absolute offset is late by the unknown minimum USB transit
// latency, as stated in ClockNote; relative timing is device-timer accurate.
func ClockMetadata(s ClockStats) map[string]string {
	return map[string]string{
		"clock.source":          ClockSource,
		"clock.offset_ns":       fmt.Sprint(s.OffsetNs),
		"clock.latency_min_ns":  fmt.Sprint(s.LatencyMinNs),
		"clock.latency_mean_ns": fmt.Sprint(s.LatencyAvgNs),
		"clock.latency_max_ns":  fmt.Sprint(s.LatencyMaxNs),
		"clock.drift_ppm":       fmt.Sprintf("%.2f", s.DriftPPM),
		"clock.device_resets":   fmt.Sprint(s.Resets),
		"clock.resolution_ns":   fmt.Sprintf("%.2f", ClockResolutionNs),
		"clock.note":            ClockNote,
	}
}
