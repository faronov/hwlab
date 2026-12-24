# ADR 0052: A measurement says what limits it

Status: accepted. Tested with simulators; the PPK2 sample counter was not
checked on hardware.

## Context

Several plugins knew, or could have known, that their data was incomplete or
only approximate, and did not say so: a PPK2 without calibration coefficients
looked calibrated, a clipped scope channel looked like a signal, a sample period
of 1.6 ns was stored as 2 ns.

## Decision

1. **Warnings next to the data.** `StopCaptureResponse.warnings` carries what
   limits the meaning of a capture that did not fail. The core puts them into
   the result (`warnings`, prefixed with the device alias) and into
   `session.json` (`captures[].warnings`); `hwlab session info` prints them and
   a replay repeats them. A reason to distrust the data is not an error: the run
   stays `complete`.
2. **Exact sample periods.** `AnalogBatch.sample_period_exact_ns` is set when
   the period is not a whole number of nanoseconds. In a `.hwcap` chunk the
   exact period is a float64 behind the samples, where an older reader does not
   look. Chunks with whole periods are written as before and old sessions read
   unchanged. Periods below 1 ns are possible now.
3. **Missing samples stay missing.** A gap in the source's own time column
   starts a new chunk; later samples keep their time.
4. **Drift that was not measured is assumed, and named.**
   `ClockInfo.assumed_drift_ppm` widens both error bounds with the time since
   the start of the capture. The PPK2 uses 200 ppm (two crystals of 100 ppm).
   `drift_ppm` stays the measured value. `explain` widens its interval and says
   that it rests on an assumption.
5. **Not measured is not zero.** hwlab writes no drop counter into a pcapng
   file, since no plugin measures what the driver or the radio lost.

## PPK2

- Coefficients that the device does not report, or reports as zero or not a
  number, are listed: "not calibrated: the PPK2 reports no usable R1, ...". The
  capture runs with typical values. The stream attribute `calibration` says the
  same from the start of the capture.
- Invalid range codes and clipped currents are counted.
- Bits 18-23 of a sample are documented as a counter. Jumps are reported with
  the least number of samples that may be missing. The time axis is **not**
  corrected before a real device has confirmed the counter.
- A voltage set during a source capture is used by the calibration from then on.
