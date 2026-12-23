# Tektronix DPO2024B — phase 6 verification

Date: 2026-12-13

Serial numbers and host-local paths below are anonymized examples.

Hardware: **Tektronix DPO2024B**, USB serial `C012345`, firmware `v1.56`,
options `DPO2AUTO` and `DPO2EMBD`.

Status: **phase 6 complete for single- and multi-channel hardware validation.**
The DPO2024B profile is `Validated=true` and reported as
`real-hardware-partial` in the support matrix. Other DPO2000B models/options,
deep memory and 16-bit transfer remain unverified.

## Automated checks

The following passed:

```text
gofmt -l .
go build ./...
go vet ./...
go test ./...
go test -race ./internal/scpi ./plugins/scpi
```

## Synthetic DPO2024B capture

A temporary copy of `examples/scpi-fake.yaml` with `device: fake-tektronix` was
run with:

```sh
HWLAB_SCPI_FAKE=tektronix HWLAB_HOME=<temp> hwlab run --yes <temp>.yaml
```

Result:

```text
status:    complete
samples:   2400
timeline:  invoke=2
artifact:  artifacts/scope/screenshot.png
artifact:  artifacts/scope/waveform-ch1.csv
artifact:  artifacts/scope/waveform-ch2.csv
plot:      plots/scope.svg
```

The session contains two analog streams:

```text
scope  analog  analog-ch1  1200 samples
scope  analog  analog-ch2  1200 samples
```

`hwlab waveform measure` reported them separately:

```text
source scope channel CH1 (V), 1 segment:
  1200 samples, 1000 ns/sample
  min -0.52  max 0.52  vpp 1.04

source scope channel CH2 (V), 1 segment:
  1200 samples, 1000 ns/sample
  min -1  max 1  vpp 2
```

The screenshot is a valid PNG; the plot is an SVG; the CSV headers are
`time_s,ch1_volts` and `time_s,ch2_volts`.

### Bug found and fixed

Before this phase, every channel was emitted with the same stream id
`analog`. The core merged the two sequential channel transfers into one
2400-sample stream labelled `CH1`, and `waveform measure` split it into two
bogus segments. Multi-channel scope data was therefore mislabelled and mixed.

The capture now emits one stream per channel (`analog-ch1`, `analog-ch2`, ...)
and declares one `StreamInfo` per channel. A regression test,
`TestCaptureUsesOneStreamPerChannel`, checks the stream ids and count. The
synthetic capture above confirms that the session, CSV, plot and
`waveform measure` now keep the channels separate.

## Real-hardware checks

After a reset, these ran sequentially (one `hwlab invoke` at a time):

| Check | Result |
|---|---|
| `SCPI.identify` | pass: `TEKTRONIX,DPO2024B,C012345`, firmware `v1.56`, profile `tektronix`, `profile_validated=false` |
| `Oscilloscope.channels` | pass: CH1 on, 2 V/div, 10x, DC, 0 V offset; CH2 on, 0.5 V/div, 10x, DC, 0 V; CH3 off, 5 V/div, 1x; CH4 off, 5 V/div, 10x |
| `Oscilloscope.timebase` | pass: `scale_s_per_div=0.001`, `offset_s=0.00046` |
| `Oscilloscope.trigger` | pass: source CH1, level 0.4 V, rising, auto |
| `Oscilloscope.trigger_status` | pass: raw `TRIG`, state `triggered` |
| `Oscilloscope.measure vpp` | pass: `5.0400` V |
| `Oscilloscope.measure frequency` | pass: `1041.7` Hz |
| `Oscilloscope.measure duty` | pass: `50.1585` % |
| `Oscilloscope.measure period` | pass: `959.9871` µs (leaves the immediate type at period) |
| `Oscilloscope.waveform` | **failed**: `CURVe?` wanted 1,250,000 bytes but the default 5 s timeout cut it short at 5.75 s |

The identify, channel, timebase, trigger and measurement paths are therefore
verified through the real plugin/profile.

### Channel setting writes

`Oscilloscope.configure_channel` had only been exercised with enable/disable.
A direct check of the same `Scope.ConfigureChannel` path (the front end rejects
a fractional `offset`, see below) first sent `:CH1:SCAle 0.5`,
`:CH1:OFFSet 0.2`, `:CH1:PRObe:GAIN 1` and `:CH1:COUPling AC`. The readback
was `scale=0.05 offset=0.2 coupling=AC probe=1x`, and CH4 `:SELect:CH4 OFF/ON`
toggled `enabled`. Every write took effect, but the scale was off by the
probe-gain ratio.

The scale is a probe-tip quantity and the instrument keeps the input range
when the probe gain changes, so applying the probe after the scale rescales
it: `0.5 V/div` at 10x became `0.05 V/div` after switching to 1x, and restoring
`1 V/div` at 1x became `10 V/div` after switching to 10x. `ConfigureChannel`
now sends the probe before the scale and offset. Rechecked on hardware:

```text
sent:     :CH1:PRObe:GAIN 1  :CH1:SCAle 0.5  :CH1:OFFSet 0.2
readback: scale=0.5  offset=0.2  coupling=DC  probe=1x  enabled
restore:  :CH1:PRObe:GAIN 0.1  :CH1:SCAle 1  :CH1:OFFSet 0
readback: scale=1  offset=0  coupling=DC  probe=10x  enabled
```

The final scale is now the requested one, and `:ALLEv?` reported no events.

GND coupling was checked as well: `configure_channel coupling=gnd` sent
`:CH1:COUPling GND` and read back GND. With the sweep in `AUTO` the transferred
trace was flat (vpp 0.12 V, mean -0.004 V) against 5.28 Vpp for the live DC
input. `DC` and `NORMal` were restored and the waveform returned to 5.28 Vpp.

With the front end fixed (below), the same writes were repeated end-to-end
through `hwlab invoke`:

```text
configure_channel channel=1 scale=0.5 offset=0.2 coupling=ac probe=1 enabled=true
  sent:     :CH1:PRObe:GAIN 1  :CH1:SCAle 0.5  :CH1:OFFSet 0.2
            :CH1:COUPling AC  :SELect:CH1 ON
  readback: scale=0.5  offset=0.2  coupling=AC  probe=1x  enabled=true
configure_channel channel=4 enabled=false / true -> enabled false / true
restore probe=10 scale=1 offset=0 coupling=dc
  readback: scale=1  offset=0  coupling=DC  probe=10x  enabled=true
```

`SCPI.command check_error` then reported code 0 and an empty queue, and the
device stayed responsive.

Two front-end limits surfaced in the same check:

- `hwlab invoke ... configure_channel -a offset=0.2` was refused before the
  plugin ran (`args.offset: 0.2 is not a non-negative integer`) because
  `internal/app/args.go` treats `offset` as an address key. Fixed; see
  "Fractional offsets" below.
- `Instrument.ErrorQueue` sent `:SYSTem:ERRor?`, which this DPO2024B does not
  answer; the query timed out and wedged USBTMC until a reset. This is fixed
  by the profile error queue below.

### Fractional offsets

The address validation used to read every argument named `offset` (and
`start`, `end`, `length`, ...) as a target address, so a fractional channel or
timebase offset was rejected before the plugin ran. Validation is now opt-in
schema-aware: a top-level property must be typed `"number"` and carry the
explicit marker `"x-hwlab-number": true` to be read as a free number. Only the
SCPI `configure_channel` and `set_timebase` `offset` properties set it, so the
core address rules stay in force for every other plugin (`length`, `count`,
`address`, and unmarked numbers). Integer-typed properties and nested `offset`
fields are still addresses.

Verified through `hwlab invoke` on the DPO2024B:

```text
configure_channel channel=1 offset=0.2 -> sent :CH1:OFFSet 0.2, read back 0.2
set_timebase offset=0.0002             -> sent :HORizontal:DELay:TIMe 0.0002,
                                          read back 0.0002
```

Both were restored afterwards (channel offset 0, timebase offset -0.000136),
and `:ALLEv?` reported an empty queue.

The timebase scale write was checked separately: `set_timebase scale=0.001`
sent `:HORizontal:SCAle 0.001` and read back `0.001`, leaving the offset at
`-0.000136`; `scale=0.0002` restored it. `SCPI.command check_error` then
reported code 0.

### Timebase delay mode

`HORizontal:DELay:TIMe` only moves the acquisition window when
`HORizontal:DELay:MODe` is on. With the 200 us/div (2 ms) window and a single
acquisition:

```text
mode 1, offset -136 us -> t0 -1136 us
mode 1, offset     0   -> t0 -1000 us
mode 1, offset +500 us -> t0  -500 us      (t0 = offset - window/2)
mode 0, offset +500 us -> offset reads 0, t0 -200 us (10% pre-trigger);
                          the write is discarded
```

So the offset is meaningful only with delay mode on. The profile now sends
`HORizontal:DELay:MODe 1` before a `DELay:TIMe` write. Rechecked from delay
mode 0: `set_timebase offset=0.0005` sent both commands, read back mode 1 and
`500 us`, and the trace moved to t0 `-500 us`. Restored to mode 1 with offset
`-136 us` (t0 `-1136 us`).

### Trigger writes

`Oscilloscope.set_trigger` had only been read. Setting all four values sent:

```text
:TRIGger:A:EDGE:SOUrce CH2
:TRIGger:A:EDGE:SLOpe FALL
:TRIGger:A:LEVel 0.5
:TRIGger:A:MODe AUTO
```

and read back source CH2, `falling`, `auto`, level `0.52`. The trigger level is
quantized to about `scale/25` (0.04 V at 1 V/div), with ties rounded up:
0.5, 1.5 and 2.5 read back as 0.52, 1.52 and 2.52, 0.1 as 0.12, while 1.0, 3.0,
0.52 and 1.48 stay exact. The values were restored to CH1, rising, 3 V,
normal, and `check_error` reported code 0.

`slope=either` is refused (`want one of falling, rising`) and leaves the
trigger unchanged; this profile implements rising and falling only.

### Trigger types

The DPO2024B accepts more than edge triggering at the SCPI level. Setting
`:TRIGger:A:TYPe` and reading it back:

```text
EDGe   -> EDG   (the type the profile uses)
PULSe  -> PULS
LOGic  -> LOG
VIDeo  -> VID
```

All writes were accepted with no instrument events. The profile exposes edge
triggering only: `Oscilloscope.trigger` keeps returning the stored edge fields
(source CH1, rising, 3 V, normal) even while a pulse, logic or video type is
active, and `set_trigger` has no `type` argument (`-a type=pulse` is not
recognised and yields "nothing to set"). `:TRIGger:A:TYPe EDGe` restored the
edge state, and the scope resumed triggering.

So the other types exist on the instrument but are not reachable through the
plugin, and a trigger read can describe settings that are not in effect if the
scope was switched on the front panel or by raw SCPI.

### Acquire actions

`Oscilloscope.acquire` had only been exercised with `single`. The other
actions were checked on hardware:

```text
run   -> :ACQuire:STOPAfter RUNSTop;:ACQuire:STATE RUN  -> :ACQuire:STATE? 1, TRIG
stop  -> :ACQuire:STATE STOP                           -> :ACQuire:STATE? 0
force -> :TRIGger FORCe                                -> briefly SAV, then 1 and TRIG
```

`trigger_status` still reports `TRIG` after `stop` (the scope keeps the last
trigger state), so the acquire state is better confirmed with
`:ACQuire:STATE?`. `:ALLEv?` stayed clean and the scope was left running.

### Immediate measurements

Beyond `vpp`, `frequency`, `duty` and `period`, all remaining items were read
on CH1 (1 V/div, 10x, about 1.041 kHz square wave):

```text
vmax             5.12 V
vmin            -0.04 V
vavg             2.4242 V
vrms             3.56 V
rise_time        325.2813 ns
fall_time        438.9866 ns
pulse_width      480.4555 us
neg_pulse_width  479.8626 us
```

`vrms` was measured as `CRMs` (cycle RMS) in that run. The Tektronix profile
now maps `vrms` to `RMS` (whole record), matching the Rigol/Siglent profiles
and the offline `rms_v` statistic; on the same signal hardware reported
`RMS` 3.3701 V against `CRMs` 3.4359 V, and `Oscilloscope.measure vrms`
afterwards returned 3.3536 V with `MEASUrement:IMMed:TYPe?` = `RMS`.

All returned valid values and agree with each other (Vpp 5.16 V, period about
960 us). Two side effects were observed:

- `Measure` leaves the instrument's immediate measurement type at the last
  item (`:MEASUrement:IMMed:TYPe?` -> `NWI`); it does not restore the previous
  type, contrary to the earlier table entry below.
- the scope queued event 543, "Measurement warning, Low resolution", which
  `check_error` reported afterwards. It is a warning, not a transfer error.

### Screenshot over HARDCopy

The screenshot no longer writes a file to a USB drive. It sets the image
format, turns off the white-background ink-saver palette, and asks the scope to
send the image over the current interface:

```text
:SAVe:IMAGe:FILEFormat PNG
:HARDCopy:INKSaver OFF
:HARDCopy STARt
```

The reply is read until IEND; a leading IEEE 488.2 block header is skipped when
present. With no USB drive attached (`FILESystem:FREESpace?` = 0), a capture
with `screenshot: true` produced `artifacts/scope/screenshot.png`:

```text
bytes:      10,573
dimensions: 480 x 234
background: black (86,091 of 112,320 pixels), so the ink saver was off
afterwards: :HARDCopy:INKSaver? -> 1, :SAVe:IMAGe:FILEFormat? -> PNG
:HARDCopy? -> 1;LAN;0
```

`HARDCopy:INKSaver OFF` was verified by reading it back before the transfer
(the profile refuses to return a silently inverted image). The old
`SAVe:IMAGe` + `FILESystem:READFile` path and its "no writable USB drive on E:"
error are gone; the rear USB port must stay in `USBTMC` mode
(`USBDevice:CONFigure`), which it is while the host talks to the scope.

Known issue, unrelated to the transfer itself: a capture error after startup is
still swallowed by the plugin SDK (`pkg/pluginsdk/serve.go` only returns
`st.err` when `st.result` is nil, and every plugin returns a result), so a
failed screenshot transfer would leave the session `complete` without the
image. That path has not been changed here.

The hardcopy reply ends with a newline after IEND. Stopping the read at IEND
left that byte unread and the scope raised event 410, "Query INTERRUPTED",
after every screenshot; the reader now consumes the terminator, and the queue
is empty after a capture. If a reply ends at IEND without ever sending the
terminator, the read timeout accepts the complete image instead of failing.

`readBlock` (the `QueryBinary` path used by `CURVe?`) is hardened the same
way: the short read for the trailing newline trims CR/LF bytes, a timeout
still returns the completed block, and a late terminator sets a pending flag
so the next text or block reply strips it instead of treating it as data.
Skipping the terminator read altogether is not safe on this scope: a block
left without its newline makes it queue event 200 ("Waveform transfer
aborted; :CURVe?") and event 410 ("Query INTERRUPTED"). `FIONREAD` is not
supported by the usbtmc device, so the newline cannot be checked without
reading it.

The block deadline is an idle deadline: it advances by `Timeout` after every
chunk, so a large transfer that keeps making progress is not cut off by a
fixed overall timeout. A 1,250,000-point 16-bit record (2.5 MB) completed in
6.39 s under the default 5 s timeout on the DPO2024B. If the deadline still
expires between chunks, `pull` calls the transport's `Recover` hook
(USBTMC: abort bulk-in + `INITIATE_CLEAR`) instead of leaving the scope
mid-reply.

### Screenshot formats

`SAVe:IMAGe:FILEFormat` accepts PNG, BMP and TIFf. The profile always
transfers PNG and restores the previous setting:

```text
format set to BMP:
  capture -> screenshot.png (480x234), format restored to BMP
  raw HARDCopy STARt -> 224,694 bytes, "BM", 480x234, 24-bit,
                        declared size 224,694
format set to TIF:
  capture -> screenshot.png (480x234), format restored to TIF
  raw HARDCopy STARt with exact TIFF-length predicate ->
      337,140 bytes, big-endian "MM\0*", 480x234 RGB, 2/2 reads in ~1.1 s,
      format restored to PNG, *IDN? answered afterwards
  raw HARDCopy STARt with QueryRaw (idle read after the bytes) ->
      337,141 bytes including the trailing newline, then USBTMC wedged
```

So BMP works over the interface and TIFF is also valid when read with an
exact TIFF end predicate (`QueryRawUntilAccept` parsing the IFD's
StripOffsets/StripByteCounts). An idle read after the TIFF bytes still
wedges USBTMC, so the profile stays PNG-only and does not expose TIFF.

### Waveform method

`Oscilloscope.waveform`, the invoke method that returns statistics and a
min/max envelope, was verified at the current 125,000-point record:

```text
CH1: 125,000 points, 16 ns/sample, vpp 5.160 V, mean 2.425 V, rms 3.491 V
     envelope 200 buckets of 10 us, min -0.04 V, max 5.12 V
```

Through the plugin API with `channels: [1,2,3,4]` and 50 buckets, all four
channels transferred in one call:

```text
CH1 vpp 5.200  CH2 5.160  CH3 5.200  CH4 5.120 V, 125,000 points each
```

The invoke CLI cannot pass the `channels` array (the schema wants an array and
`-a` supplies a string), so the four-channel call ran through the plugin API
directly. The method leaves `DATa:SOUrce` at the last channel.

`Oscilloscope.waveform` is SAFE and reachable over MCP, so its transfer is
capped at 125,000 points per channel on Tektronix. For a longer record it
returns the first 125,000 points with a note and computes statistics and
envelope over that prefix. Verified on hardware with the cap:

```text
record 1,000,000: 125,000 points at 2 ns/sample,
                  note "first 125000 of 1000000 points; use a capture for the full record"
record   125,000: 125,000 points at 16 ns/sample, no note (whole record)
```

Full records belong to captures, which set an explicit `timeout_ms`. Before
the cap, a single 1 Mpoint invoke transfer took 2.54 s under the default 5 s
timeout, and the 1,250,000-point actual record (nominal 1M at 1 ms/div,
`ACQLENGTH 1.2500E+6`) failed with `CURVe?: binary block cut short (want
1250000 bytes)` after 5.7 s (event 410); a second consecutive 1 Mpoint
transfer wedged USBTMC, which is why the invoke path is capped.

### SCPI.query_binary

`SCPI.query_binary` was checked with `:CURVe?` after setting the DATa source,
composition, encoding, width and STOP:

```text
100-point window: bytes 100, prefix "", sha256 matches the base64 payload
125,000 points:   bytes 125000, prefix "", no inline base64 (4 KiB limit
                  note), preview_hex 64 chars
```

The 125,000-byte sha256 matched an independent raw read of the same stopped
acquisition, stable across three reads. The method leaves the message stream
in step: `check_error` reported code 0 straight afterwards. A raw reader that
stops at the block end without consuming the trailing newline does leave event
410, as the screenshot path once did.

### Replay

A real four-channel SCPI session (500,000 samples, four `analog-chN` streams)
was opened offline with `hwlab replay`: it listed all four streams, their time
envelope and the CSV artifacts. `hwlab replay --rerun --plot` replayed it
through the pipeline into a new session with 500,000 samples, four CSVs and a
plot; the replayed CSVs are byte-identical to the originals (sha256 per
channel), and `waveform measure` on the replay reports the same vpp 5.2 V,
1040.9 Hz and 50 % duty. No hardware was needed for the replay.

### Error queue and check_error

Tektronix does not implement the Keysight-style `:SYSTem:ERRor?`. Pending
events are released by reading `*ESR?`, and `:ALLEv?` then returns the whole
event queue as `code,"message"` pairs:

```text
*ESR?    -> 180
:ALLEv?  -> 141,"Invalid character data; Invalid enumeration; :CH1:COUPling BOGUS"
:ALLEv?  -> 0,"No events to report - queue empty"
```

Without the `*ESR?` read, `:ALLEv?` only answers
`1,"No events to report - new events pending *ESR?"` and hides the errors. Tek
event codes are positive (100 command errors, 200 execution, 400 query); codes
0 and 1 mean "no events". The profile therefore queries `*ESR?` first, uses
`:ALLEv?`, and treats `code <= 1` as empty.

Verified through `SCPI.command check_error=true` on the DPO2024B:

```text
:CH1:COUPling BOGUS -> code 141, "Invalid character data; Invalid enumeration"
:CH1:COUPling DC    -> code 0,   "No events to report - queue empty"
```

The device stayed responsive and the queue drained cleanly after each check.

### Long waveform and capture

`invoke` has no device-config argument, so it uses the default 5 s timeout. A
full 1.25 Mpoint transfer does not fit (`CURVe?` was cut short at 5.75 s).

A capture was then run with a larger timeout:

```sh
hwlab lab capture --device scope=scpi/scope \
  --set scope.timeout_ms=60000 --set scope.screenshot=true --duration 60s
```

The final run, using the IEND-terminated screenshot read, succeeded in about
17 s:

```text
status:    complete
samples:   1250000
streams:   analog-ch1, 1250000 samples, 11.254885 ms .. 21.254885 ms
artifacts: waveform-ch1.csv (20 MB), screenshot.png (480x234 PNG)
plots:     overview.svg, overview.png
```

Immediately afterwards `SCPI.identify` still answered, so the new screenshot
read does not wedge the instrument. `:ALLEv?` returned `No events to report`.

`waveform measure` on the recorded data:

```text
CH1: 1250000 samples, 8 ns/sample
min -0.12  max 5.24  mean 2.57  rms 3.545  vpp 5.36
1041.13 Hz, period 0.0009605 s, duty 50.0 %
rise 1.781e-07 s, fall 1.311e-07 s
```

The screenshot shows CH1 2.00 V/div, CH2 500 mV/div, 1.00 ms/div, 1.04124 kHz,
50.00 % duty and 4.88 V amplitude. The CSV base levels are 5.00 V and 0.12 V
(4.88 V difference), 1.04153 kHz and 50.0 % duty, matching the screen. The CSV
peak values (5.24 V / -0.12 V) include ringing/overshoot, so its 5.36 V
peak-to-peak differs from the scope's 4.88 V amplitude and 5.04 V Vpp
measurement; this is a measurement-definition difference, not a scaling error.

A second capture with `trigger=single` also completed: 1,250,000 samples in
about 11 s. Its `trigger_status` afterwards was raw `SAV`; the profile now maps
`SAV` (as well as `SAVE`) to `stopped`.

### Multi-channel capture, CH1-CH3

CH3 was enabled through `Oscilloscope.configure_channel` and a second experiment
captured channels 1, 2 and 3:

```yaml
devices:
  scope:
    plugin: scpi
    device: scope
    timeout_ms: 60000
    channels: [1, 2, 3]
    screenshot: true
```

Result:

```text
status:    complete
samples:   3,750,000 (3 x 1,250,000)
streams:   analog-ch1, analog-ch2, analog-ch3, same 10 ms window
artifacts: waveform-ch1.csv, waveform-ch2.csv, waveform-ch3.csv (20 MB each)
           screenshot.png (480x234)
plot:      scope.svg
duration:  43 s
```

`waveform measure` reported three independent channels:

```text
CH1: 1,250,000 samples, 8 ns/sample, vpp 5.44 V, 1041.16 Hz, duty 50.0 %
CH2: 1,250,000 samples, 8 ns/sample, vpp 5.80 V, 1041.28 Hz, duty 50.0 %
CH3: 1,250,000 samples, 8 ns/sample, vpp 6.00 V, 1040.98 Hz, duty 50.0 %
```

The screenshot shows CH1, CH2 and CH3 enabled, 1.00 ms/div, 1.04110 kHz,
50.00 % duty, 4.96 V amplitude and 5.20 V peak-to-peak. The separately stored
streams and CSVs confirm the per-channel fix on real hardware.

After the capture, `SCPI.identify` still answered and `:ALLEv?` returned
"No events to report". CH3 was then disabled again.

### Four-channel capture, CH1-CH4

All four channels were enabled (2 V/div each) and the scope's record length
was 125,000 points. A four-channel experiment produced:

```text
status:    complete
samples:   500,000 (4 x 125,000)
streams:   analog-ch1, analog-ch2, analog-ch3, analog-ch4
window:    6.333161 ms .. 16.333161 ms (80 ns/sample)
artifacts: waveform-ch1.csv, waveform-ch2.csv,
           waveform-ch3.csv, waveform-ch4.csv (about 1.9 MB each)
           screenshot.png (480x234)
plot:      scope.svg
duration:  5.3 s
```

`waveform measure` kept all four channels separate:

```text
CH1: 125,000 samples, 80 ns/sample, vpp 5.28 V, 1041.28 Hz, duty 50.0 %
CH2: 125,000 samples, 80 ns/sample, vpp 5.20 V, 1041.28 Hz, duty 50.0 %
CH3: 125,000 samples, 80 ns/sample, vpp 5.12 V, 1041.40 Hz, duty 50.0 %
CH4: 125,000 samples, 80 ns/sample, vpp 5.20 V, 1040.96 Hz, duty 50.0 %
```

The screenshot shows all four channels enabled, 1.00 ms/div and 1.04128 kHz.
Afterwards `SCPI.identify` still answered and `:ALLEv?` returned
"No events to report".

### Four-channel full record, CH1-CH4

With a 1,000,000-point record and `trigger=single`, all four channels were
captured:

```text
status:    complete
samples:   4,000,000 (4 x 1,000,000)
streams:   analog-ch1, analog-ch2, analog-ch3, analog-ch4
window:    100.199299 ms .. 102.199299 ms (2 ns/sample)
artifacts: waveform-ch1.csv ... waveform-ch4.csv (15-17 MB each)
           screenshot.png (480x234)
plot:      scope.svg
duration:  13.4 s
```

`waveform measure`:

```text
CH1: 1,000,000 samples, vpp 5.24 V, 1041.12 Hz, duty 50.0 %
CH2: 1,000,000 samples, vpp 5.16 V, 1041.12 Hz, duty 50.0 %
CH3: 1,000,000 samples, vpp 5.16 V, 1041.12 Hz, duty 50.0 %
CH4: 1,000,000 samples, vpp 5.20 V, 1041.12 Hz, duty 50.0 %
```

The screenshot shows all four channels, 200 us/div and 1.04127 kHz. The
device still answered afterwards and `:ALLEv?` reported no events.

### Stale first channel after a single trigger

The first 1 Mpoint four-channel capture produced a flat CH1 record while the
screenshot showed a valid CH1 signal. The cause is the completion semantics:
on this firmware `TRIGger:STATE? = TRIG` means the post-trigger record is still
being acquired, and only `ACQuire:STATE? = 0` means the sequence (or the whole
average group) has finished. A fixed 500 ms settle made the fast case work but
could not cover slow timebases or `acquire_mode: average`.

The profile now supplies a completion query (`ACQuire:STATE?`, done at 0) and
`WaitDone` polls it before the waveform transfers; the 500 ms Tektronix settle
and the profile-ID special case are gone. Verified on hardware:

```text
100 ms/div, trigger single: 125,000 points at 8 us/sample over a 1 s
  window, live 1041 Hz signal (the record could not have completed in 500 ms)
average + single, 16-bit: 125,000 points, 230 distinct values, mode
  restored to SAM
```

The capture anchors events at the session time the trigger state was first
observed as `triggered`, not at the later time the completion wait returned.
At 100 ms/div a centred trigger this removes the ~500 ms post-trigger shift
(and the whole post-trigger wait in average mode). If the trigger state was
never observed (a fast acquisition already stopped at the first poll), it
falls back to the completion time, and the clock source, note and error bounds
identify that fallback rather than claiming a trigger-state anchor. The
trigger-state clock has `ErrorMinNs = 0` bounded and the late side unbounded
(`ErrorMaxBounded = false`, no numeric `ErrorMaxNs`), since the instrument's
reporting latency was not measured and the transfer duration is not a status
query round trip. Verified on hardware with a 200 us/div single: the stream
spans 61.47-63.47 ms, i.e. T0 -1.136 ms around a trigger seen at about
62.6 ms; unit tests with the fake delaying SAVE by 1 s and with an
already-complete sequence confirm the anchor, the fallback note and the
one-sided bounds.

### Full-record limit and timebase dependence

At 200 us/div with four channels enabled, setting
`HORizontal:RECOrdlength 1250000` was coerced back to `1000000` on all 20
attempts of a repeat loop (the earlier 1.25 Mpoint four-channel attempt also
stored only CH1 before wedging). At that coerced 1,000,000-point record the
20-capture loop gave 17 full four-channel captures (4,000,000 samples each,
four CSVs, ~12.5 s average) and 3 channel-read stalls (1,000,000 samples/CH1
only, 0 samples, and 3,000,000 samples missing CH4); all 3 recovered on
probe 1, no physical reset.

At 1 ms/div (`HORizontal:SCAle 1.0000E-3`, a 10 ms window), the same
`1250000` setting read back `1250000` / `ACQLENGTH 1.2500E+6` with all four
channels enabled. A 20-capture CH1-CH4 1.25 Mpoint run at 1 ms/div gave 13
full captures (5,000,000 samples each, all four CSVs) and 7 interrupted by
channel-read stalls, all recovered on probe 1; no physical reset. Use
CH1-CH4 at 1,250,000 points at 1 ms/div, or 1,000,000 points at faster
timebases.

### Long-transfer resilience

Before the read cap and recovery, repeating a full-record transfer did not
survive a second attempt: a 1 Mpoint capture loop completed 2 then 3
captures before failing with 0 samples and wedging USBTMC. Retested with the
4000-byte read cap and abort/CLEAR recovery:

- Repeated 1 Mpoint captures, CH1, 8-bit: 8 attempts gave 7 passes (3.6-3.7 s
  each) and #4 failed with 0 samples after 7.6 s; it recovered on probe 1 and
  the following captures passed.
- Repeated 1 Mpoint captures, CH1, 16-bit: 8/8 passed (5.5-5.6 s each).
- 1.25 Mpoint CH1-CH3: 3/3 captures passed in 11.2-11.4 s each, returning
  3,750,000 samples and all three waveform CSVs.
- 1.25 Mpoint CH1-CH4 at 1 ms/div: 20 attempts gave 13 complete captures
  (~15.0 s each, 5,000,000 samples, four CSVs) and 7 interrupted by the usual
  channel-read stall (2 returned 0 samples, 4 stopped after CH3/3,750,000
  samples, 1 stopped after CH2/2,500,000 samples); every interrupted capture
  recovered on probe 1 and later captures passed, with record length staying
  1,250,000 and no physical reset.
- CH1-CH4 at 200 us/div with `RECOrdlength 1250000` requested before every
  attempt: all 20 read back `1000000` (coerced; ACQLENGTH 1.0000E+6). The 20
  attempts at that record gave 17 complete four-channel captures
  (4,000,000 samples, four CSVs, ~12.5 s average) and 3 channel-read stalls
  (1,000,000/CH1 only, 0, and 3,000,000 missing CH4); all 3 recovered on
  probe 1, no physical reset. The interrupted sessions still printed
  `status: complete` with fewer channels/artifacts because the SDK drops the
  capture error when a result exists.

Record length and the session settings were restored to 125,000 points,
200 us/div, offset -136 us, CH1 rising 3 V normal.

### Earlier wedge causes

1. **Parallel invocations.** Earlier, `channels` and `timebase`/`trigger` were
   launched as parallel CLI processes. Each opened `/dev/usbtmc0`; USBTMC is
   single-session. The kernel logged repeated
   `usbtmc ... Unable to send data, error -110`. The plugin now serialises
   each instrument operation per device (each invoke method and each
   multi-command sequence of a capture; the trigger wait holds the lock only
   for each poll, and lock waits respect the caller's context), and
   `OpenUSBTMC` takes an exclusive `flock` on the device node; a second
   process gets `device is in use by another process` instead of opening the
   same scope (verified on hardware against a lock holder).
2. **Short capture duration.** A 2 s capture cancels a 1.25 Mpoint transfer
   before it completes, leaving the USBTMC transfer broken. The duration must
   exceed the acquisition/export time.
3. **Screenshot idle read (fixed).** The old screenshot path used `QueryRaw`,
   which performs an extra idle read after the image bytes. The usbtmc driver
   ignored the short deadline and blocked for its own timeout, wedging the
   endpoint after the capture. `dpoScreenshot` now reads with `QueryRawUntil`
   and a PNG chunk-end predicate (and uses `HARDCopy STARt`, not a file on a
   USB drive), so it stops at IEND without an extra read. The final capture
   above confirms the fix.

Run one invocation at a time and give acquire-and-export captures enough
duration.

### USBTMC read chunk size and intermittent wedge

A 32 KiB userspace read enters the Linux usbtmc driver's multi-URB path
(`usbtmc_read` -> `usbtmc_generic_read`): a 32768-byte request queues 8
async URBs. During a repeated-capture test this produced `dmesg` lines

```text
usbtmc ... usbtmc_read_bulk_cb - nonzero read bulk status received: -2   (x8)
usbtmc ... Device sent reply with wrong MsgID: 255 != 2
usbtmc ... Unable to send data, error -110
```

The driver returns 0 on the wrong MsgID (Go reports `EOF` mid-`:CURVe?`,
`binary block cut short (want 250000 bytes): EOF`), and later writes time
out. The 8 killed URBs match the multi-URB path for a 32 KiB read.

`fileTransport.Read` now caps one userspace read at 4000 bytes, below the
kernel's 4096-byte `USBTMC_BUFSIZE`, so each read is a single synchronous
bulk transfer and the multi-URB path is not entered. Cycling all 8 capture
configurations (sample/average 8/16/32; 200/400/500/1000 us per division;
1-5 V/div; 16-bit; 125,000 points), 346 of 348 captures passed with this cap
across several runs: 32/32, 24 then a stall, 50/50, 200/200 (25 full cycles,
2.3-5.5 s per capture, mean 3.44 s), and 40 then a stall after switching to
the USB3 socket. Before the cap, the second capture wedged with the
wrong-MsgID/EOF path.

The two stalls with the 4000 cap had a different signature from the
malformed-MsgID path: no `-2` and no wrong MsgID, only
`send_request_dev_dep_msg_in returned -110` (the bulk-out request header
timed out) or a silent read timeout; before the recovery below the scope
remained unresponsive until a USB reset. One occurred inside `:CURVe?` after
244,000 of 250,000 waveform bytes (capture #41); the other stopped a
200-capture run at capture #25. The cap avoids the malformed-MsgID path, and
the stall is now handled by the recovery below.

Other read chunks were worse:

- `4084` (12-byte header + 4084-byte payload exactly fills the driver's
  4096-byte buffer): 2 captures passed; #3 failed with
  `binary block cut short (want 250000 bytes, have 118436): EOF` and dmesg
  `usbtmc_read_bulk_cb ... -2`, `Device sent too small first packet: 0 < 12`,
  `Unable to send data, error -110`.
- `2048`: 3 captures passed; #4 failed with a read timeout at 232,768 bytes;
  dmesg was only `send_request_dev_dep_msg_in returned -110`.
- `4000` plus a 1 ms pause after each full 4000-byte chunk: 175 captures
  passed; #176 stalled in the `:ACQuire:STATE?` poll during `WaitDone`
  (`timeout waiting for the instrument`) with no dmesg lines, then `*IDN?`
  timed out. This shows the stall is not specific to `:CURVe?`.

A second buffer sweep (40 iterations each where reached, direct motherboard
USB2 port, abort/CLEAR recovery enabled) compared powers of two:

- `4096`: 26 passed, 14 failed (35%); all 14 recovered, some only on the
  second recovery probe; no unrecoverable wedge.
- `8192`: 6 passed, #7 failed and was unrecoverable. Dmesg showed
  `Couldn't clear device buffer within 100 cycles`,
  `usbtmc_write_bulk_cb - nonzero write bulk status received: -32`,
  `INITIATE_ABORT_BULK_IN returned 83` and `INITIATE_CLEAR returned 83`
  (`0x83` = `USBTMC_STATUS_SPLIT_IN_PROGRESS`), and `CLEAR_OUT_HALT` failed
  with EPIPE.
- `16384`: 10 passed, #11 failed and was unrecoverable. Dmesg showed 4x
  `usbtmc_read_bulk_cb - nonzero read bulk status received: -2`, then
  `Device sent reply with wrong MsgID: 153 != 2`, then
  `CHECK_CLEAR_STATUS returned 82` (`SPLIT_NOT_IN_PROGRESS`), write status
  -32, and later `INITIATE_ABORT_BULK_IN`/`INITIATE_CLEAR` returned 0x83.
- `32768`: 4 passed, #5 failed with broken pipe and was unrecoverable.

Only `4000` (below the driver's 4096-byte buffer, so no multi-URB path and
no 12-byte generic-read tail) gave a usable failure rate with recoverable
stalls. Recovery handles the bulk-transfer timeouts at `4000`, but not the
multi-URB malformed-MsgID / SPLIT_IN_PROGRESS state left by 8192-32768.

The 200/200 run was performed with the DPO2024B connected directly to a USB2
socket on the host motherboard. On the USB3 socket the scope still
enumerated through a 4-port hub at 480M (`1-3.2`), and 40 captures passed
before the stall.

### USBTMC abort/clear recovery

`fileTransport` now attempts recovery after any read or write error (except a
closed file): it calls `USBTMC_IOCTL_ABORT_BULK_IN` and then
`USBTMC_IOCTL_CLEAR` (`_IO(USBTMC_IOC_NR=91, 4)` = `0x5b04` and
`_IO(USBTMC_IOC_NR=91, 2)` = `0x5b02` from `linux/usb/tmc.h`; these issue the
USBTMC control requests INITIATE_ABORT_BULK_IN and INITIATE_CLEAR). On a wedged DPO2024B the abort
ioctl returned `ENOMSG` (the driver's TRANSFER_NOT_IN_PROGRESS / tag mismatch
or non-empty bulk-out FIFO path) and `ABORT_BULK_OUT` returned `EPERM`, while
`USBTMC_IOCTL_CLEAR` returned 0 in about 50 ms and `*IDN?` answered
immediately after it (also verified manually on a wedged device, where
CLEAR_IN_HALT and CLEAR_OUT_HALT returned 0).

Stress test with the 4000-byte cap and recovery on the USB3-socket
connection: 200 iterations (25 cycles of the 8 configurations) produced 198
passing captures and 2 capture failures (iterations 54 and 190, 0 samples
each). Both recovered automatically: the next process's `*IDN?` answered in
0.1 s and the remaining captures passed. No physical reset was needed. The
capture that hits the timeout still fails and must be retried; recovery
restores the instrument session, it does not retry the failed operation.

The same 200-iteration run on a direct motherboard USB2 port (sysfs path
`1-10`, no intermediate hub, 480M) gave 196 passing captures and 4 failures
(iterations 19, 177 and 183 capture failures with 0 samples, plus iteration
149 where the capture passed but the following `:ACQuire:MODe?` query
timed out). All four recovered automatically (`*IDN?` in 0.1 s) and the
remaining captures passed; no physical reset was needed.

A repeat 200-iteration run after a cold reset on the same direct USB2 port
gave 194 passing captures and 6 capture failures (iterations 60, 69, 71,
87, 159 and 165, all 0 samples); all six recovered on the first probe and
the remaining captures passed, again with no physical reset.

A fourth 200-iteration run with the scope connected through a USB2 hub
(Bus 001 Port 012 7-port hub, scope on its port 7, sysfs `1-12.7`, 480M)
gave 197 passing captures and 3 capture failures (iterations 105, 148 and
150, all 0 samples); all three recovered on the first probe, no physical
reset. Combined recovery stress across the four 200-iteration runs: 785
passing captures, 15 failures, 15/15 recovered.

A 50-capture loop with `screenshot: true` (16-bit, trigger single, 125,000
points) passed 50/50 in 2.68-2.91 s per capture (mean 2.75 s); every run
produced `screenshot.png` and `waveform-ch1.csv`, sampled PNG headers were
valid, the queue ended clean and no recovery was needed.

### Inter-chunk pacing

The remaining 4000-byte stalls are rate-dependent: a longer kernel timeout
(15, 30 or 45 s via `USBTMC_IOCTL_SET_TIMEOUT`) did not prevent them, only
made each failed capture wait longer before recovery, and a capture that
stalled never self-resolved even with 45 s. Interleaved 4-channel
1.25 Mpoint / 1 ms/div runs measured attempts to complete; with no gap the
read error rate was about 2.5e-4 per request (6 errors / 24,200 requests in
two 10-capture baseline rows), while adding a pause after each full
4000-byte read reduced it:

| gap | captures | failures (recovered) | read errors / requests | avg capture |
|---|---:|---:|---:|---:|
| 0.05 ms | 20 | 1 | 1 / 26,078 | 15.3 s |
| 0.1 ms | 50 | 1 | 1 / 54,594 | 12.9 s* |
| 0.2 ms | 50 | 1 | 1 / 54,564 | 13.0 s* |
| 0.3 ms | 300 | 1 | 1 / 333,485 | 13.1 s* |
| 0.4 ms | 300 | 2 | 2 / 332,669 | 13.2 s* |
| 0.5 ms | 600 | 0 | 0 / 667,938 | 13.3 s* |
| 1-10 ms | 70 | 0 | 0 / ~95,000 | 15-28 s |

`*` 4-channel @ 200 us/div runs (record length requested 1,250,000 is coerced
to 1,000,000 per channel, 4,000,000 samples); other rows are 4-channel 1.25
Mpoint at 1 ms/div. A 50/50 pass at 0.1 ms was also seen on 4ch @ 200 us/div
before a later 1/50 failure, so 0.1-0.2 ms is not fully clean; 0.3-0.4 ms had
1-2 stalls per 300; 0.5 ms had zero in 600 captures (95% upper bound about
4.5e-6 per request). The gap must be a real sub-millisecond wait
(`unix.Nanosleep`): Go's `time.Sleep` has a ~1 ms floor on this host.

The default is now **0.5 ms** after each full 4000-byte chunk read,
implemented in `fileTransport.Read`; `HWLAB_USBTMC_CHUNK_GAP_MS` overrides it
in milliseconds (for example `0.1`, or `0` to disable) and validates
non-negative finite values up to 3,600,000 ms. The gap is only applied to
full chunk reads, not to text queries or the final short chunk; a timed-out
request still fails and is recovered by abort/clear as above.

### 16-bit waveform transfer

A `waveform_bits: 16` option was added to the device config (Tektronix only,
default 8; the Rigol, Siglent and generic profiles reject `waveform_bits`
instead of recording an attribute their transfer does not honour). Stream
attributes record the effective width, including the default `8` when the
option is omitted. In sample mode the instrument returns a valid 16-bit
RP-binary block:

```text
:WFMOutpre:BYT_Nr? -> 2
:WFMOutpre:BIT_Nr? -> 16
:WFMOutpre:BYT_Or? -> MSB
```

A 125,000-point capture with `waveform_bits=16` completed and its stream
metadata recorded `waveform_bits=16`. However, the low byte was zero: sampling
the CSV gave only 66 distinct values, the same effective resolution as the
8-bit transfer. The 16-bit option is therefore wired through and works, but
sample mode adds no resolution.

Retesting with averaging enabled:

```text
:ACQuire:MODe AVErage
:ACQuire:NUMAVg 16
```

first produced only the transmission parameters (`2;16;BIN;RP;MSB`) because the
profile forced `DATa:COMPosition COMPOSITE_YT`; average waveforms are
`SINGULAR_YT`. After the composition fix (see "Acquisition modes") the 16-bit
average capture completed with the full record and real sub-LSB resolution
(306 distinct values over 125,000 samples). Averaging was restored to `SAMple`
afterwards.

### Acquisition modes

`ACQuire:MODe` accepts only `SAMple` and `AVErage` on this model. High
resolution and envelope acquisition modes are not supported (the manual says
so); `:ACQuire:MODe HIRes` is rejected with event 141, "Invalid enumeration",
and leaves the mode unchanged. Peak detect is not an acquisition mode: in
sample mode `DATa:COMPosition:AVAILable?` returned
`COMPOSITE_YT,COMPOSITE_ENV`, and `COMPOSITE_ENV` reads as `PT_FMT ENV` with
125,000 points (min/max pairs). The profile does not decode envelope pairs.

Average mode initially failed to transfer because the profile forced
`DATa:COMPosition COMPOSITE_YT`; average waveforms are `SINGULAR_YT`, so
`WFMOutpre?` returned only `1;8;BIN;RP;MSB` ("Branch query failed"). The
profile now chooses the composition the scope reports as available.

With that fix:

```text
8-bit average:  125,000 points, vpp 5.08 V, but the last ~20% (from sample
                100,000) is a flat 2.96 V pad, reproduced after a completed
                single acquisition
16-bit average: 125,000 points, min -0.0155 V, max 5.0503 V, 306 distinct
                values, full record (no pad)
```

SINGULAR_YT is natively 16-bit, so `waveform_bits=16` is the working average
path; 8-bit average transfers are not reliable. Sample mode is unchanged after
the composition change (vpp 5.200 V).

The capture config exposes the mode: `acquire_mode` (`sample` or `average`)
and `average_count` (2..512, a power of two; 16 when omitted in average mode).
The capture sets `ACQuire:MoDe` and `ACQuire:NUMAVg` before acquiring and
restores the original mode and count afterwards; a failed restore is joined
with an earlier capture error instead of being dropped. Verified on the
DPO2024B:

```text
acquire_mode=average, waveform_bits=16, trigger=single
  -> 125,000 points, 311 distinct values, full record
acquire_mode=sample with the scope at AVE/8   -> restored to AVE/8
acquire_mode=average, average_count=32 from AVE/8 -> restored to AVE/8
```

A `trigger: none` capture taken right after switching to average is not a
converged average: its 16-bit data was quantized to 8-bit steps (71 distinct
values). Use `trigger: single` or a settled/stopped average for average
waveform data.

The capture snapshots the instrument's raw mode keyword and the average count
before switching, and restores both afterwards through `SetAcquisitionRaw`
(the keyword is validated as a single SCPI token). Modes the profile does not
name (for example a future `PEAK`) are written back verbatim, and a failed
restore is reported rather than ignored.

With `trigger: single`, `waveform_bits: 16` and the 125,000-point record,
average captures at counts 8, 16 (default) and 32 completed with 125,000
samples (132, 200 and 318 distinct values) and restored SAM/16 each time.
A second matrix covered timebase and CH1 vertical scale:

- sample mode, 200 us/div, 1/2/5 V/div -> 16 ns/sample, 29/39/29 distinct
  values, restored SAM/16 and a clean queue each time;
- sample mode at 500 us/div was coerced to 400 us/div (32 ns/sample) and
  1 ms/div gave 80 ns/sample, both full 125,000-point records;
- average/8 at 200 us/div 1 V/div (137 distinct), average/16 at 200 us/div
  1 V/div (201), average/8 at 400 us/div 2 V/div (175), average/16 at
  400 us/div 2 V/div (255) and average/32 at 1 ms/div 1 V/div (624) all
  completed with 125,000 samples and restored SAM/16, with the queue empty;
- average/16 at 400 us/div 2 V/div failed twice before that (8.3-8.7 s,
  0 samples, USBTMC wedged each time) and passed on the third attempt after
  two other captures; average/8 at the same timebase and scale passed.
  `dmesg` during the wedge showed repeated
  `usbtmc_read_bulk_cb - nonzero read bulk status received: -2`, then
  `Device sent reply with wrong MsgID: 255 != 2`, then `Unable to send data,
  error -110` for all later writes: the scope sent a malformed USBTMC reply
  and the kernel driver stopped talking to it until a USB reset.
- `average_count: 64` failed twice before the read cap/recovery (about 12 s,
  0 samples, wedged USBTMC, the capture error is swallowed). Retested with
  the cap and recovery: 64, 128 and 256 each passed 3/3 with trigger single,
  `waveform_bits: 16` and 125,000 points, restoring SAM/16 each time
  (64: 6.5-6.6 s, 724-731 distinct values; 128: 10.8 s, 681-691 distinct;
  256: 19.3-19.4 s, 645-659 distinct, min/max -0.004..5.093 V). 512 was then
  tested 20 times: 20/20 passed in 36.4-36.7 s with 125,000 samples and
  580-598 distinct values (min/max -0.009..5.098 V), restoring SAM/16 each
  time.

## Remaining unverified

- DPO2000B models/options other than this DPO2024B v1.56.
- CH1-CH4 at 1.25 Mpoints at timebases faster than 1 ms/div (at 200 us/div the
  record length is coerced to 1,000,000; 1 ms/div was verified).
- Deep memory beyond 1.25 Mpoints.
- Trigger types other than edge through the plugin: the instrument accepts `PULSe`, `LOGic` and `VIDeo`, but the profile exposes edge only and `Oscilloscope.trigger` does not report the active type.
- Peak-detect envelope decoding: `COMPOSITE_ENV` is available in sample mode as min/max pairs, but the profile does not decode it.
- TIFF hardcopy is not exposed by the profile (PNG-only): raw `HARDCopy STARt` returns a valid 337,140-byte TIFF with an exact end predicate (2/2), while an idle read (`QueryRaw`) after the bytes still wedges USBTMC.
- Repeated four-channel 1 Mpoint captures at 200 us/div were not rerun (the earlier single capture passed; CH1 1 Mpoint repeated and CH1-CH4 1.25 Mpoint repeated at 1 ms/div were retested above).
- Capture-level channel errors are dropped by the SDK stop path, so a session that loses a channel reports `status: complete` with fewer streams/artifacts (seen in the four-channel 1.25 Mpoint loop).
- Intermittent capture-time USBTMC stalls: with 32 KiB reads, average/16 at 400 us/div and 2 V/div failed twice with 0 samples (8.3-8.7 s), and repeated captures wedged on the second capture with a wrong USBTMC MsgID (255 != 2) from the scope; the 4000-byte read cap avoided the wrong-MsgID path in 346/348 captures, but rare bulk-transfer stalls remained. Recovery via `USBTMC_IOCTL_ABORT_BULK_IN` + `USBTMC_IOCTL_CLEAR` restored the device after all 15 failures in four 200-iteration recovery runs (USB3-socket hub path: 198 passed + 2 recovered; direct USB2 port `1-10`: 196 passed + 4 recovered, then 194 passed + 6 recovered; USB2 via 7-port hub `1-12.7`: 197 passed + 3 recovered; no physical reset), and a 0.5 ms inter-chunk gap (now the default) gave 600/600 4-channel @ 200 us/div captures with 0 errors in 667,938 requests. Buffer-size sweep results: 4096 gave 26/40 passes with 14/14 recovered; 8192, 16384 and 32768 each hit unrecoverable `SPLIT_IN_PROGRESS`/broken-pipe states on their 7th/11th/5th iteration, needing a physical cold USB reset. The timed-out capture or query itself still fails and must be retried; sustained runs beyond 200 iterations, other USB ports/hubs, and other recovery modes are not verified.
- Absolute accuracy against a calibrated source (the screen comparison above
  is consistency evidence, not calibration).


