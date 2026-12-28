package protocol

import "testing"

func TestTicksToNs(t *testing.T) {
	tests := []struct {
		ticks uint64
		want  int64
	}{
		{0, 0},
		{1, 31},  // 31.25 ns, rounded to nearest ns
		{2, 63},  // 62.5 ns
		{3, 94},  // 93.75 ns
		{4, 125}, // exact 4-tick group
		{32, 1000},
		{TicksPerSecond, 1_000_000_000},
		{TickWrapTicks, TickWrapNs},
	}
	for _, tc := range tests {
		if got := TicksToNs(tc.ticks); got != tc.want {
			t.Errorf("TicksToNs(%d) = %d, want %d", tc.ticks, got, tc.want)
		}
	}
}

func TestTimerFixtureRollover(t *testing.T) {
	f := loadFixture(t)
	stream := decodeHex(t, f.StreamHex)
	p := NewParser()
	timer := NewTimer()
	var extended []uint64
	var ticks []uint8
	err := p.Feed(stream, func(r Record) {
		switch r.Type {
		case RecordData:
			extended = append(extended, timer.Extend(r.Frame.TimestampTicks))
		case RecordTick:
			ticks = append(ticks, r.Tick)
			timer.ObserveTick(r.Tick)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	wantExt := []uint64{
		6528102, 6552674, 11038042, 155911937,
		4291075526,
		TickWrapTicks + 12159682,
	}
	if len(extended) != len(wantExt) {
		t.Fatalf("extended = %v", extended)
	}
	for i := range wantExt {
		if extended[i] != wantExt[i] {
			t.Errorf("extended[%d] = %d, want %d", i, extended[i], wantExt[i])
		}
	}
	if len(ticks) != 3 || ticks[0] != 0xfc || ticks[1] != 0 || ticks[2] != 4 {
		t.Fatalf("ticks = % x", ticks)
	}
	if timer.Wraps() != 1 {
		t.Fatalf("wraps = %d, want 1", timer.Wraps())
	}
}

func TestTimerMultipleWraps(t *testing.T) {
	timer := NewTimer()
	timer.ObserveTick(0xfc)
	timer.ObserveTick(0x00)
	first := timer.Extend(10)
	timer.ObserveTick(0xfc)
	timer.ObserveTick(0x00)
	second := timer.Extend(20)
	if timer.Wraps() != 2 {
		t.Fatalf("wraps = %d, want 2", timer.Wraps())
	}
	if first != TickWrapTicks+10 || second != 2*TickWrapTicks+20 {
		t.Fatalf("first=%d second=%d", first, second)
	}
}

func TestTimerDataWrapBeforeTickDoesNotDoubleCount(t *testing.T) {
	timer := NewTimer()
	timer.ObserveTick(0xfc)
	before := timer.Extend(4291075526)
	after := timer.Extend(12159682) // 32-bit timestamp wrapped before tick 0
	if timer.Wraps() != 1 {
		t.Fatalf("wraps after data wrap = %d, want 1", timer.Wraps())
	}
	if before != 4291075526 || after != TickWrapTicks+12159682 {
		t.Fatalf("before=%d after=%d", before, after)
	}
	timer.ObserveTick(0x00) // late rollover marker must not count again
	if timer.Wraps() != 1 {
		t.Fatalf("wraps after late tick = %d, want 1", timer.Wraps())
	}
	next := timer.Extend(12200000)
	if next != TickWrapTicks+12200000 {
		t.Fatalf("next=%d", next)
	}
}

func TestTimerTickFirstNoDoubleCount(t *testing.T) {
	timer := NewTimer()
	timer.ObserveTick(0xfc)
	timer.ObserveTick(0x00)
	after := timer.Extend(12159682)
	timer.ObserveTick(0x04)
	next := timer.Extend(13000000)
	if timer.Wraps() != 1 {
		t.Fatalf("wraps = %d, want 1", timer.Wraps())
	}
	if after != TickWrapTicks+12159682 || next != TickWrapTicks+13000000 {
		t.Fatalf("after=%d next=%d", after, next)
	}
}

func TestTimerLateFrameAfterWrapMarker(t *testing.T) {
	// A frame is stamped at its start but arrives after its end, so the 0x00
	// marker can overtake a frame that started just before the wrap. The late
	// frame belongs to the previous period and must not count the wrap again.
	tm := NewTimer()
	tm.ObserveTick(0xfc)
	if got := tm.Extend(0xfffff000); got != 0xfffff000 {
		t.Fatalf("before = %#x", got)
	}
	tm.ObserveTick(0x00)
	if got := tm.Extend(0xffffff00); got != 0xffffff00 {
		t.Errorf("late frame = %#x, want %#x (before the wrap, not 134 s ahead)", got, uint64(0xffffff00))
	}
	if got := tm.Extend(0x00001000); got != TickWrapTicks+0x1000 {
		t.Errorf("after = %#x, want %#x", got, TickWrapTicks+0x1000)
	}
	if tm.Wraps() != 1 {
		t.Errorf("wraps = %d, want 1", tm.Wraps())
	}
	tm.ObserveTick(0x04)
	if got := tm.Extend(0x04100000); got != TickWrapTicks+0x04100000 || tm.Wraps() != 1 {
		t.Errorf("next period frame = %#x wraps = %d", got, tm.Wraps())
	}
}

func TestTimerLateFrameIsFirstFrame(t *testing.T) {
	// The same order with no frame before the marker: only the markers say
	// where the timer is.
	tm := NewTimer()
	tm.ObserveTick(0xfc)
	tm.ObserveTick(0x00)
	if got := tm.Extend(0xffffff00); got != 0xffffff00 {
		t.Errorf("late first frame = %#x, want %#x", got, uint64(0xffffff00))
	}
	if got := tm.Extend(0x00001000); got != TickWrapTicks+0x1000 {
		t.Errorf("after = %#x, want %#x", got, TickWrapTicks+0x1000)
	}
	if tm.Wraps() != 1 {
		t.Errorf("wraps = %d, want 1", tm.Wraps())
	}
}

func TestTimerReset(t *testing.T) {
	timer := NewTimer()
	timer.ObserveTick(0xfc)
	timer.ObserveTick(0x00)
	_ = timer.Extend(5)
	timer.Reset()
	if timer.Wraps() != 0 {
		t.Fatalf("wraps after Reset = %d", timer.Wraps())
	}
	if got := timer.Extend(123); got != 123 {
		t.Fatalf("Extend after Reset = %d, want 123", got)
	}
}

func TestClockMetadata(t *testing.T) {
	m := ClockMetadata(ClockStats{
		Samples: 12, OffsetNs: 12345, LatencyMinNs: 10, LatencyAvgNs: 20, LatencyMaxNs: 30,
		DriftPPM: 12.345, Resets: 1,
	})
	wants := map[string]string{
		"clock.source":          ClockSource,
		"clock.offset_ns":       "12345",
		"clock.latency_min_ns":  "10",
		"clock.latency_mean_ns": "20",
		"clock.latency_max_ns":  "30",
		"clock.drift_ppm":       "12.35",
		"clock.device_resets":   "1",
		"clock.resolution_ns":   "31.25",
		"clock.note":            ClockNote,
	}
	for k, want := range wants {
		if got := m[k]; got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestClockMapFixtureAcrossWrap(t *testing.T) {
	f := loadFixture(t)
	stream := decodeHex(t, f.StreamHex)
	p := NewParser()
	timer := NewTimer()
	cm := NewClockMap()
	const base = int64(900_000_000_000)
	const transit = int64(2_000_000)
	var mapped []int64
	var devNs []int64
	err := p.Feed(stream, func(r Record) {
		switch r.Type {
		case RecordTick:
			timer.ObserveTick(r.Tick)
		case RecordData:
			ext := timer.Extend(r.Frame.TimestampTicks)
			dn := TicksToNs(ext)
			host := base + dn + transit
			mapped = append(mapped, cm.MapNs(dn, host))
			devNs = append(devNs, dn)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(mapped) != 6 {
		t.Fatalf("mapped %d frames, want 6", len(mapped))
	}
	// The mapped timestamps must be non-decreasing and preserve the device
	// difference across the rollover (index 4 -> 5).
	for i := 1; i < len(mapped); i++ {
		if mapped[i] < mapped[i-1] {
			t.Fatalf("non-monotonic mapped time at %d: %d < %d", i, mapped[i], mapped[i-1])
		}
	}
	wantDelta := devNs[5] - devNs[4]
	if got := mapped[5] - mapped[4]; got != wantDelta {
		t.Fatalf("cross-wrap delta = %d ns, want %d ns", got, wantDelta)
	}
	st := cm.Stats()
	if st.Samples != 6 || st.OffsetNs != base+transit || st.LatencyMinNs != 0 || st.LatencyMaxNs != 0 {
		t.Fatalf("clock stats = %+v", st)
	}
	if st.Resets != 0 {
		t.Fatalf("rollover counted as device reset: %+v", st)
	}
}
