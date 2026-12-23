# Tektronix DPO2024B — SCPI phase 0 results

Date: 2026-12-13

Serial numbers and host-local paths below are anonymized examples.

Hardware: **Tektronix DPO2024B** (DPO2000B series), USB serial `C012345`,
firmware `v1.56`, options `DPO2AUTO` and `DPO2EMBD`.

Host: Linux 6.x, device `/dev/usbtmc0`.

Reference: *MSO2000B, DPO2000B, MSO2000 and DPO2000 Series Oscilloscopes
Programmer Manual*, Tektronix `077-0738-00`.

Status: **phase 0 command-set and transfer-path verification only.** No profile
implementation was added in this run. The command set below was exercised on
the real instrument; the profile remained unvalidated until the capture, plot
and measurement pass recorded in [phase 6](scpi-dpo2024b-results.md), which
flipped `Validated`.

## Instrument identity

| Item | Value |
|---|---|
| `*IDN?` | `TEKTRONIX,DPO2024B,C012345,CF:91.1CT FV:v1.56 DPO2AUTO:V1.00 DPO2EMBD:V1.00` |
| Manufacturer | `TEKTRONIX` |
| Model | `DPO2024B` (no space) |
| Serial | `C012345` |
| Firmware | `v1.56` |
| Options | `DPO2AUTO`, `DPO2EMBD` |
| `*OPT?` | `UNKNOWN` (use the `*IDN?` suffix for options) |

## USB / USBTMC

```
Bus 001 Device 0xx: ID 0699:03a3 Tektronix, Inc. DPO2024B
Product: DPO2024B
SerialNumber: C012345
bcdDevice: 1.56
bInterfaceClass 254 / SubClass 3 / Protocol 1 (USBTMC TMC)
Bulk OUT 0x01, Bulk IN 0x82 (512 B), Interrupt IN 0x83
USB488 capabilities: 0x57
```

`/dev/usbtmc0` was created by the `usbtmc` driver; the user is in the
`usbtmc` group.

Transport observations:

- A write followed by a **blocking read on the same file descriptor** works.
- `select()`/poll on the usbtmc character device did not report readiness;
  query helpers must use blocking reads or non-blocking polling, not `select`.
- `SetReadDeadline` returns `nil`, but the read still waits for the usbtmc
  driver's own timeout (about 5 s) and then returns
  `read /dev/usbtmc0: connection timed out` (`*fs.PathError` wrapping
  `ETIMEDOUT`).
- `errors.Is(err, os.ErrDeadlineExceeded)` is **false** for that error;
  `os.IsTimeout(err)` is **true**.

This matters for `QueryRaw`/screenshots: `internal/scpi/transport.go`
`fileTransport.Read` only maps `os.ErrDeadlineExceeded` to `ErrTimeout`. On
this device an idle read therefore returns a raw timeout error instead of the
expected `ErrTimeout`, so `QueryRaw` fails after it has already read all data.
The fix is to treat `os.IsTimeout(err)` (or `ETIMEDOUT`) as `ErrTimeout`.
Because the driver timeout is about 5 s, an idle-to-end read is also slow;
setting the usbtmc timeout or reading the PNG up to `IEND` would avoid the
5 s wait.

## Instrument snapshot at the start

| Setting | Value |
|---|---|
| `CH1:SCALe` | `2.0000` V/div |
| `CH1:OFFSet` | `0.0E+0` V |
| `CH1:COUPling` | `DC` |
| `CH1:PROBe:GAIN` | `100.0000E-3` (10× probe) |
| `CH1:POSition` | `-1.1800` |
| `CH1:BANdwidth` | `200.0000E+6` Hz |
| `SELect:CH1` / `SELect:CH2` | `1` / `1` |
| `CH2:SCALe` | `500.0000E-3` V/div |
| `CH2:OFFSet` | `0.0E+0` V |
| `CH2:COUPling` | `DC` |
| `HORizontal:SCAle` | `1.0000E-3` s/div |
| `HORizontal:DELay:TIMe` | `17.6000E-6` s |
| `HORizontal:DELay:MODe` | `1` (on) |
| `HORizontal:RECOrdlength` | `1250000` |
| `HORizontal:ACQLENGTH` | `1.2500E+6` |
| `TRIGger:A:TYPe` | `EDG` (edge) |
| `TRIGger:A:EDGE:SOUrce` | `CH1` |
| `TRIGger:A:EDGE:SLOpe` | `RIS` (rising) |
| `TRIGger:A:EDGE:COUPling` | `DC` |
| `TRIGger:A:LEVel` | `1.8400` V |
| `TRIGger:A:MODe` | `AUTO` |
| `TRIGger:STATE` | `TRIG` (triggered) |
| `ACQuire:STOPAfter` | `RUNST` (run/stop) |
| `ACQuire:STATE` | `1` (running) |
| `ACQuire:MODe` | `SAM` (sample) |
| `ACQuire:NUMAVg` | `16` |
| `DATa:SOUrce` | `CH2` |
| `DATa:ENCdg` | `SRI` |
| `DATa:RESOlution` | `REDU` |
| `DATa:COMPosition` | `COMPOSITE_YT` |
| `DATa:WIDth` | `1` |
| `DATa:STARt` / `DATa:STOP` | `1` / `125000` |
| `SAVe:IMAGe:FILEFormat` | `PNG` |
| `SAVe:IMAGe:LAYout` | `LAN` |
| `HEADer` / `VERBose` | `0` / `0` (off) |

## Response formatting

`HEADer` and `VERBose` are both **off** by default. Replies therefore use short
forms, and `WFMOutpre?` returns a positional response. With `HEADer ON` the
same queries use long forms and `WFMOutpre?` returns key/value pairs.

Observed short/long forms:

| Query | Observed | Notes |
|---|---|---|
| `TRIGger:STATE?` | `TRIG` | `TRIGGER` observed with `HEADer ON` |
| `TRIGger:A:EDGE:SLOpe?` | `RIS` | long form is `RISE` in the manual |
| `TRIGger:A:TYPe?` | `EDG` | long form is `EDGE` in the manual |
| `DATa:ENCdg?` | `RPB` | `RPBinary` is the manual spelling; not re-queried with headers on |
| `DATa:RESOlution?` | `REDU` | long form is `REDUCED` in the manual |
| `ACQuire:STOPAfter?` | `RUNST` | long form is `RUNSTOP` in the manual |
| `ACQuire:MODe?` | `SAM` | long form is `SAMPLE` in the manual |
| `WFMOutpre:ENCdg?` | `BIN` | `BINARY` observed inside `WFMOutpre?` with `HEADer ON` |

Only `TRIGGER` and `BINARY` were directly observed in long form; the other long
spellings above are from the programmer manual and should be treated as
documented, not measured.

`WFMOutpre?` with `HEADer OFF` is positional, semicolon-separated:

```text
BYT_NR;BIT_NR;ENCDG;BN_FMT;BYT_OR;WFID;NR_PT;PT_FMT;XUNIT;XINCR;XZERO;PT_OFF;YUNIT;YMULT;YOFF;YZERO;COMPOSITION;RECORDLENGTH;FILTERFREQ
```

Example observed on the real instrument:

```text
1;8;BIN;RP;MSB;"Ch1, DC coupling, 2.000V/div, 1.000ms/div, 1250000 points, Sample mode";1250000;Y;"s";8.0000E-9;-4.9824E-3;0;"V";80.0000E-3;98.5000;0.0E+0;COMPOSITE_YT;1250000;200000000
```

With `HEADer ON` the same reply is:

```text
:WFMOUTPRE:BYT_NR 1;BIT_NR 8;ENCDG BINARY;BN_FMT RP;BYT_OR MSB;WFID "Ch1, ...";NR_PT 1250000;PT_FMT Y;XUNIT "s";XINCR 8.0000E-9;XZERO -4.9824E-3;PT_OFF 0;YUNIT "V";YMULT 80.0000E-3;YOFF 98.5000;YZERO 0.0E+0;COMPOSITION COMPOSITE_YT;RECORDLENGTH 1250000;FILTERFREQ 200000000
```

The profile must parse **both** forms, or query the individual
`:WFMOutpre:<field>?` queries. It must also accept `BIN` and `BINARY` for
`ENCdg`, and short/long trigger states and slopes.

## Waveform transfer

Initial transfer settings (before testing):

```text
SOUrce CH2, ENCdg SRI, WIDth 1, STARt 1, STOP 125000, RESOlution REDU, COMPosition COMPOSITE_YT
```

At reduced resolution the scope reported only 6250 points and
`XINCR = 1.6000E-6`. The correct full-resolution setup is:

```text
:DATa:SOUrce CH1
:DATa:ENCdg RPBinary
:DATa:WIDth 1
:DATa:STARt 1
:DATa:STOP 1250000
:DATa:RESOlution FULL
:DATa:COMPosition COMPOSITE_YT
```

Results:

| Query | Value |
|---|---|
| `DATa:SOUrce?` | `CH1` |
| `DATa:ENCdg?` | `RPB` |
| `DATa:WIDth?` | `1` |
| `DATa:STARt?` | `1` |
| `DATa:STOP?` | `1250000` |
| `DATa:RESOlution?` | `FULL` |
| `DATa:COMPosition?` | `COMPOSITE_YT` |
| `WFMOutpre:NR_Pt?` | `1250000` |
| `WFMOutpre:RECOrdlength?` | `1250000` |
| `WFMOutpre:BYT_Nr?` | `1` |
| `WFMOutpre:ENCdg?` | `BIN` |
| `WFMOutpre:BN_Fmt?` | `RP` |
| `WFMOutpre:BYT_Or?` | `MSB` |
| `WFMOutpre:PT_Fmt?` | `Y` |
| `WFMOutpre:XINcr?` | `8.0000E-9` |
| `WFMOutpre:XZEro?` | `-4.9824E-3` |
| `WFMOutpre:YMUlt?` | `80.0000E-3` |
| `WFMOutpre:YOFf?` | `98.5000` |
| `WFMOutpre:YZEro?` | `0.0E+0` |

Important corrections for the profile:

- **The record length is 1,250,000, not 1,000,000.** Query
  `HORizontal:RECOrdlength?` or `WFMOutpre:RECOrdlength?`; do not hardcode one
  megapoint.
- **Set `DATa:RESOlution FULL`.** The scope may otherwise be in `REDU` and
  return only 6250 points with a much coarser `XINCR`.
- Set `DATa:COMPosition COMPOSITE_YT` for the normal YT waveform.

A small transfer with `DATa:STARt 1`, `DATa:STOP 10` returned:

```text
#210dccccccdcc\n
```

That is an IEEE 488.2 block: `#2` (2 length digits), length `10`, then 10
RP-binary bytes (`dccccccdcc`) and a newline. With the preamble above, the
decode is:

```text
volts = (curve - YOFF) * YMULT + YZERO
time  = XZERO + i * XINCR
```

For the observed bytes this gives approximately 0.12 V and 0.04 V, confirming
the formula. The block framing itself is therefore compatible with the
existing `QueryBinary` parser.

## Measurements

The immediate measurement sequence was verified for every proposed semantic
type. `:MEASUrement:IMMed:SOUrce1 CH1` and `:MEASUrement:IMMed:TYPe <type>`
were followed by `:MEASUrement:IMMed:VALue?` and `:MEASUrement:IMMed:UNIts?`.

| Requested type | Echoed short type | Observed value | Unit |
|---|---|---|---|
| `PK2Pk` | `PK2P` | `5.2800` | V |
| `MAXimum` | `MAX` | `5.2400` | V |
| `MINImum` | `MINI` | `-40.0002E-3` | V |
| `MEAN` | `MEAN` | `2.5760` | V |
| `CRMs` | `CRM` | `3.5724` | V |
| `FREQuency` | `FREQ` | `1.0403E+3` | Hz |
| `PERIod` | `PERI` | `959.9591E-6` | s |
| `RISe` | `RIS` | `1.3219E-6` | s |
| `FALL` | `FALL` | `1.3219E-6` | s |
| `PWIdth` | `PWI` | `480.0000E-6` | s |
| `NWIdth` | `NWI` | `480.0000E-6` | s |
| `PDUty` | `PDU` | `50.0007` | % |

These values describe whatever signal was connected at the time, not a
calibrated reference. The important result is that all twelve types were
accepted and returned values, including `PDUty`. The initial immediate type was
`PERI`, source `CH1`, value `959.9867E-6` s.

## Trigger settings

The trigger set commands were exercised and then restored:

```text
:TRIGger:A:TYPe EDGE
:TRIGger:A:EDGE:SOUrce CH2
:TRIGger:A:EDGE:SLOpe FALL
:TRIGger:A:EDGE:COUPling DC
:TRIGger:A:LEVel 1.0
:TRIGger:A:MODe NORMal
```

Readback: type `EDG`, source `CH2`, slope `FALL`, coupling `DC`, level
`1.0000`, mode `NORM`, state `TRIG`. The original values were restored:
`EDG`, `CH1`, `RIS`, `DC`, `1.8400`, `AUTO`.

## Screenshot

Without a USB drive:

```text
FILESystem:CWD?       "E:/"
FILESystem:FREESpace? 0.0E+0
FILESystem:DIR?       ""
```

With a USB drive inserted, free space was `128.375808000E+6` bytes and the
directory contained the pre-existing `tek00000.png`. The screenshot path was
then tested with a unique temporary file:

```text
:SAVe:IMAGe:FILEFormat PNG
:SAVe:IMAGe "E:/HWLABP0.PNG"
*OPC?
:FILESystem:READFile "E:/HWLABP0.PNG"
```

Results:

| Item | Value |
|---|---|
| `FILESystem:DIR?` after save | `"tek00000.png","hwlabp0.png"` |
| PNG bytes | 7240 |
| PNG dimensions | 480 × 234 |
| PNG format | 8-bit RGB, non-interlaced, non-blank |
| SHA-256 of the captured PNG | `f725ce816943bca0b34a8be6f12d84e093e5f48bd4096cca2811a1a20a8a668e` |
| Local test copy | not kept |
| Delete | `:FILESystem:DELEte "E:/HWLABP0.PNG"` + `*OPC?` |
| `FILESystem:DIR?` after delete | `"tek00000.png"` |
| Restored format/layout | `PNG`, `LAN` |

The instrument-side screenshot path works. The current `QueryRaw` transport
path would not complete cleanly on USBTMC until the timeout mapping described
above is fixed. Also, the 5 s driver timeout makes an idle-to-end read slow;
an IEND-terminated read is preferable for PNG files.

If `FILESystem:FREESpace?` is zero or `E:/` is not writable, the profile should
return a clear unsupported/“no USB drive on E:” error rather than attempting
the save.

## State restored after testing

All settings changed during phase 0 were restored and verified:

```text
HEADer 0, VERBose 0
DATa:SOUrce CH2, ENCdg SRI, WIDth 1, STARt 1, STOP 125000,
DATa:RESOlution REDU, COMPosition COMPOSITE_YT
TRIGger:A:TYPe EDG, EDGE:SOUrce CH1, EDGE:SLOpe RIS, EDGE:COUPling DC,
TRIGger:A:LEVel 1.8400, TRIGger:A:MODe AUTO
MEASUrement:IMMed:TYPe PERI, SOUrce1 CH1
SAVe:IMAGe:FILEFormat PNG, SAVe:IMAGe:LAYout LAN
```

The temporary screenshot `HWLABP0.PNG` was deleted. No profile source was
changed by this phase-0 run.

## Implementation notes for the profile

1. Match `TEKTRONIX` with a normalised model beginning `DPO20`; the real model
   string is `DPO2024B`.
2. Use `CH<n>:OFFSet` in **volts**; there is no divisions conversion.
3. Use `CH<n>:PRObe:GAIN` (gain `0.1` for 10×) and convert to/from the exposed
   probe ratio.
4. Use `SELect:CH<n>` for channel enable; it is not a `CH<n>:...` node.
5. Use `TRIGger:A:...` for trigger settings and `TRIGger:STATE?` for state;
   normalise `TRIG`/`TRIGGER`, `RIS`/`RISE`, `ARM`/`ARMED`, `READY`, `AUTO`,
   `SAVE`.
6. Set `DATa:RESOlution FULL`, `DATa:COMPosition COMPOSITE_YT`, then query the
   actual record length and set `DATa:STOP` accordingly.
7. Parse both `WFMOutpre?` forms, accept `BIN`/`BINARY` and `RP`, require
   `BYT_NR 1`, `PT_FMT Y`, positive `XINCR` and non-zero `YMULT`.
8. Use the immediate measurement types listed above; `PDUty` is supported.
9. Screenshot via `SAVe:IMAGe` + `FILESystem:READFile`, checking free space
   first; `HARDCopy` is a printer path, not a USBTMC readback path.
10. In `fileTransport.Read`, map `os.IsTimeout(err)` (ETIMEDOUT) to
    `scpi.ErrTimeout`; otherwise `QueryRaw` reports an error after reading the
    complete image.

## Remaining phase 0 gaps

- Single-sequence acquisition (`ACQuire:STOPAfter SEQuence` + `ACQuire:STATE ON`)
  was not armed on hardware; it is covered by the fake and the later
  hardware-validation checklist.
- Screenshot was validated manually with an IEND-terminated read; the
  `QueryRaw` transport change must be implemented and tested before the
  profile's screenshot method can rely on it.
- Deep memory beyond 1.25 Mpoints, 16-bit transfer, peak-detect/envelope
  waveforms and FFT are out of scope.
- No calibrated signal source was used; measurement values are not accuracy
  evidence.
- The profile itself must still be implemented and then validated end to end
  (capture, CSV, timeline, plot, replay).

## Safe read-only reproduction

These queries can be repeated without changing instrument state:

```text
*IDN?
:CH1:SCALe?          :CH1:OFFSet?       :CH1:COUPling?
:CH1:PROBe:GAIN?     :SELect:CH1?
:HORizontal:SCAle?   :HORizontal:DELay:TIMe?  :HORizontal:DELay:MODe?
:HORizontal:RECOrdlength?
:TRIGger:A:TYPe?     :TRIGger:A:EDGE:SOUrce?
:TRIGger:A:EDGE:SLOpe?  :TRIGger:A:LEVel?  :TRIGger:A:MODe?
:TRIGger:STATE?
:WFMOutpre?
:DATa:SOUrce?  :DATa:ENCdg?  :DATa:WIDth?  :DATa:STARt?  :DATa:STOP?
:MEASUrement:IMMed:SOUrce1?  :MEASUrement:IMMed:TYPe?
```
