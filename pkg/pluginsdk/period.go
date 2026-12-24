package pluginsdk

import "math"

// AssumedDriftPPM is the drift assumed for a device clock that was never
// compared with the host (ClockInfo.assumed_drift_ppm): two crystals of
// +/-100 ppm.
const AssumedDriftPPM = 200

// Period is a sample period as an AnalogBatch carries it: whole nanoseconds,
// plus the exact value when it is not whole.
type Period struct {
	Ns      int64
	ExactNs float64
}

// PeriodOf converts a period in seconds. Differences below 1 ppm of the
// period are rounding in the source, not a fraction.
func PeriodOf(seconds float64) Period {
	ns := seconds * 1e9
	if r := math.Round(ns); r >= 1 && math.Abs(ns-r) <= 1e-6*ns {
		return Period{Ns: int64(r)}
	}
	return Period{Ns: max(1, int64(math.Round(ns))), ExactNs: ns}
}

// Valid is false for a zero, negative or non-finite period.
func (p Period) Valid() bool {
	return p.ExactNs == 0 && p.Ns > 0 || p.ExactNs > 0 && !math.IsInf(p.ExactNs, 0)
}

// Offset is the time of sample i relative to sample 0.
func (p Period) Offset(i int) int64 {
	if p.ExactNs > 0 {
		return int64(math.Round(float64(i) * p.ExactNs))
	}
	return int64(i) * p.Ns
}
