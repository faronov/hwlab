package protocol

// Timebase numbers the samples of a stream. The board sends no time with a
// sample (4.4): it follows from the count, and the timestamps in between show
// whether samples are missing.
type Timebase struct {
	Rate int   // Hz
	Next int64 // number of the next sample since the start of the acquisition

	Gaps int   // places where samples are missing
	Lost int64 // how many, from the elapsed time
	// Short counts the intervals between two timestamps that had another number
	// of samples than documented, without a gap that the clock shows.
	Short, Intervals int
	ShortBy          int64
	Surplus          int // timestamps that lag behind the count
}

// tolerance is what one timestamp can be off: it has a resolution of 1 ms.
func (b *Timebase) tolerance() int64 { return int64(b.Rate)*2/1000 + 2 }

// Stamp compares a timestamp with the count. Missing samples stay missing: Next
// moves on by the returned number, so that later samples keep their time.
func (b *Timebase) Stamp(t Timestamp) (missing int64) {
	d := int64(t.Ms)*int64(b.Rate)/1000 - b.Next
	gap := d > b.tolerance()
	if t.HasPrevious {
		b.Intervals++
		if t.SinceLast != TimestampEvery && !gap {
			b.Short++
			b.ShortBy += int64(max(0, TimestampEvery-t.SinceLast))
		}
	}
	switch {
	case gap:
		b.Gaps++
		b.Lost += d
		b.Next += d
		return d
	case d < -b.tolerance():
		b.Surplus++
	}
	return 0
}
