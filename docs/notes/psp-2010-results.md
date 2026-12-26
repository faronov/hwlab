# GW Instek PSP-2010 hardware results — 2026-12-25

One PSP unit was exercised over a Prolific USB-RS232 adapter on `/dev/ttyUSB0`
(DTR asserted at 2400 8N1). The protocol has no model/ID query, so the model is
the bench PSP-2010 identified by the operator; serial numbers and host/kernel
details are not recorded here.

Commands run:

```sh
HWLAB_PSP_HOSTS=psu=/dev/ttyUSB0 \
  go test -tags=hardware ./plugins/psp -run TestHardwarePSPStatusOnly -v

HWLAB_PSP_HOSTS=psu=/dev/ttyUSB0 HWLAB_PSP_TEST_OUTPUT=1 \
  go test -tags=hardware ./plugins/psp -run TestHardwarePSPSafeCycle -v

# Full hardware suite (all four tests; output control and EEP opt-in):
HWLAB_PSP_HOSTS=psu=/dev/ttyUSB0 \
HWLAB_PSP_TEST_OUTPUT=1 HWLAB_PSP_TEST_EEP=1 \
  go test -tags=hardware ./plugins/psp -run Hardware -v -count=1
```

All four hardware tests pass (`TestHardwarePSPStatusOnly` 1.67 s,
`TestHardwarePSPSafeCycle` 8.08 s, `TestHardwarePSPDeferredCommands` 19.47 s,
`TestHardwarePSPEEP` 3.95 s; `ok ... 33.166s`). The unit was left with output
off in remote mode and restored to the safe settings 5 V, 5 V voltage limit,
100 mA current limit, 1 W power limit. The safe cycle used those limits, then
switched KOE/KOD and verified `off_on_close`.

## Observed protocol behaviour

- **Response format is the "A" variant**: replies end `CR CR LF` and sub-10 V
  voltage readbacks carry a leading zero (`V05.00`). The parser accepts this and
  the non-A `CR LF` form; when switched to non-A with `URPSP2`, the unit still
  emitted `V05.00` (see the format-switch probe below), so the manual's
  leading-zero indicator is not reliable on this unit.
- Example replies on the unit:
  - `L` → `V05.00A0.000W000.0U05I0.10P001F000010\r\r\n`
  - `V` → `V05.00`, `I` → `I0.10`, `U` → `U05`, `P` → `P1` (unpadded when
    small), `F` → `F000010`.
- **Relay bit polarity resolved**: both `L` and `F` report `f1 0=off, 1=on`.
  `KOE` changed `L` `f1` 0→1 and `KOD` changed it 1→0. The manual's `L` table
  and example description are wrong; `ParseStatus` now uses the same mapping as
  `ParseFlags`.
- **Output-off latency**: the `L` flag changed to off only ~0.3–0.4 s after
  `KOD` (a L sent immediately returned the stale on value). The plugin waits
  500 ms after `KOD` before reading status or closing an `off_on_close` device.
  After the first `KOD`, the current readback can remain ~0.009–0.011 A even
  with `output_on=false`; a `KOE` sent in that state was ignored, while a
  second `KOD` cleared the readback to `0.000` and the next `KOE` worked. The
  plugin's `set_output` verification detects residual current, clears it with
  a second `KOD`, and retries `KOE`. `off_on_close` uses the same verification
  before closing and returns `MAY STILL BE ON` if off cannot be confirmed;
  hardware close/reopen then reported `A0.000` (no residual).
- **First probe glitch**: the first `L` after a fresh adapter open once returned
  a reply with its first field corrupted; immediate retries were clean. The
  read-only probe now retries `L` up to 3 times at open.
- **Setpoint formats accepted**: `SV 05.00`, `SU 05`, `SI 0.10`, `SP 001`.
  Observed query replies: `I0.10`, `U05`, `P1` (query values need not be
  zero-padded; parser tolerates 1–3 digit P values).
- **Voltage readback**: `V` reports the voltage value/clamped setpoint even with
  the output off (e.g. `V05.00` after `KOD`), so it is not an output-on
  indicator. `SV 20.00` with `SU 05` still read back `V05.00` (clamped by the
  voltage limit).
- **Current limit boundary/precision**:
  - `SI 1.10` → `L` `I1.10 P006` (power adjusted to ~U×I rounded to whole W).
  - `SI 1.105` → `L` `I1.11` (a third decimal was accepted and rounded to
    10 mA; no finer resolution was exposed).
  - `SI 10.00` → `L` `I9.99 P050` (requested 10.00 A came back as 9.99 A;
    the plugin profile's maximum representable SI setting is therefore
    9990 mA and requests above it are rejected). `SIM`/`SUM`/`SPM` were
    tested in the deferred-command run below (`SIM` → `I9.99/P199`).
- **Limit coupling observed**:
  - after `SU 10` with `I9.99`: `P100`;
  - after `SI 5.00` with `U10`: `I5.00 P050`;
  - after `SP 10` with `U10`: `I1.00 P010`;
  - after `SU 5` with `I1.00`: `P005`;
  - after `SP 1` with `U05`: `I0.20 P001`;
  - after `SI 0.10` with `U05`: `P001` (minimum/rounded 1 W).
  Setters return the post-command `L` snapshot, and the plugin makes no claim
  that independently requested coupled limits all survive.
- **Query formatting quirks seen on hardware**:
  - `P` query can be unpadded (`P1` vs `P001`).
  - `D` query is unpadded when below 100 (`D50`, not `D050`); the parser
    accepts 1–3 digits with the documented range check.
  - `Q` returned `Q0000000` (7 digits) where the manual shows 6; the parser
    accepts both widths and reads q1/q2 as minus/plus status.
- **Remote mode**: any command set `remote=true` (`f5=1`); the panel remains in
  remote mode after the port closes/reopens and is only cleared with the
  physical `REM` key (not exercised by the automated test).

## Deferred protocol commands (verified 2026-12-25)

Run with:

```sh
HWLAB_PSP_HOSTS=psu=/dev/ttyUSB0 HWLAB_PSP_TEST_OUTPUT=1 \
HWLAB_PSP_TEST_EEP=1 \
  go test -tags=hardware ./plugins/psp -run 'TestHardwarePSP(DeferredCommands|EEP)' -v
```

`TestHardwarePSPDeferredCommands` passes (and restores 5 V / 5 V limit /
100 mA / 1 W, output off). Observed results:

- **Step mode**: `KF` sets the fine bit (`f3=1`) in `L` and `F`; `KN` clears
  it. The flag change was visible after ~0.6 s (not at 0.2 s).
- **Max limits** (from safe baseline U05/I0.10/P001):
  - `SUM` → `U20` (confirms the 20 V PSP-2010 limit), `P002`.
  - `SIM` → `I9.99`, `P199` (status is authoritative; not 10.00 A / 200 W).
  - `SPM` → `P199`, `I9.95`.
- **Offsets**:
  - Initial `B100`, `D50`, `Q0000000` (offset status both disabled).
  - `SB+` → `B101`; `SB-` → `B100`.
  - `SD+` → `D51`; `SD-` → `D50`.
  - Offset values were restored; enabling/applying offsets to the output was
    not exercised (Q remained 000...).
- **Increment commands** (baseline `U10 I1.00 P010`, output off):
  - coarse `SV+`/`SV-`: `V05.00 → V06.00 → V05.00`.
  - `SU+`/`SU-`: `U11 → U10`.
  - `SI+`/`SI-`: `I1.10 (P11) → I1.00 (P10)`.
  - `SP+`/`SP-`: `P11 / I1.10 → P10 / I1.00`.
  - fine mode (`KF`): `SV+`/`SV-`: `V05.01 → V05.00` (10 mV step);
    `SI+`/`SI-`: `I1.01 → I1.00` (10 mA step). The manual prose says 1 mV /
    1 mA fine but its examples and the hardware show 10 mV / 10 mA.
- **`KO` toggle**: toggled output on then off with ~0.8 s before the follow-up
  query/next `KO`. A second `KO` sent about 0.5 s after the first was ignored
  in one run; explicit `KOE`/`KOD` with the 500 ms off settle is safer.
- **`EEP`**: `TestHardwarePSPEEP` (opt-in `HWLAB_PSP_TEST_EEP=1`) configured
  5 V / 5 V limit / 100 mA / 1 W with output off, sent `EEP`, and verified the
  unit stayed responsive with that state.
  - Manual recall test 2026-12-25 (two power cycles, operator confirmed the
    display went dark and came back on):
    1. Saved `V04.00 / U08 / I0.30 / P002` with `EEP` (twice), then changed
       live settings without `EEP` to `V02.50 / U06 / I0.15 / P001`; after
       power cycle the unit still reported `V02.50 / U06 / I0.15 / P001`.
    2. An earlier cycle with saved safe `V05.00 / U05 / I0.10 / P001` and live
       `V03.00 / U07 / I0.20 / P001` likewise retained the live state.
  - **EEP recall was not demonstrated**: the unit retained settings changed
    after `EEP` across power cycles (either settings persist automatically on
    this firmware or `EEP` has no observable effect). The unit was restored to
    5 V / 5 V limit / 100 mA / 1 W with output off afterwards.

## Additional P2 probes (2026-12-25)

- **Latency distribution** (`TestHardwarePSPLatencyDistribution`):
  - `L` status exchange: 279–293 ms (avg 291 ms) over 8 queries at 2400 baud.
  - `KOE` visible on the immediate follow-up `L`.
  - `KOD` off after the 500 ms settle used by the plugin.
  - `KF` fine-step flag visible after a 700 ms settle; `KN` clears it.
  - `KO` toggles verified with 900 ms spacing.
- **Limit coupling matrix** (`TestHardwarePSPLimitCouplingMatrix`):
  - baseline `U5 I0.10 P1`
  - `SU 10` → `U10 I0.10 P1`
  - `SI 5.00` → `I5.00 P50`
  - `SP 10` → `I1.00 P10`
  - `SU 5` → `U5 I1.00 P5`
  - `SP 1` → `I0.20 P1`
  - `SI 0.10` → `I0.10 P1`
- **Boundary setpoints** (`TestHardwarePSPBoundarySetpoints`):
  - `SU 20 / SV 20.00` → `V20.00 U20 I0.10 P2`; `SV 0.00` → `V0.00`.
  - `SI 0.005` (third decimal) accepted/rounded to `I0.01 P0`.
  - At `U20`: `SIM` → `I9.99 P199`; `SPM` → `I9.95 P199`;
    `SP 200` → `I9.95 P199`; `SI 10.00` → `I9.99 P200`.
- **DTR dependency** (`TestHardwarePSPDTRDependency`): with DTR deasserted the
  unit gave no reply within 500 ms; reasserting DTR restored status.
- **Remote offset behavior** (`TestHardwarePSPOffsetRemote`): step-by-step
  `SB+` moved `B100 → B103` and `SB-` restored `B100`; `Q` stayed disabled
  (`-%=false, +%=false`), output stayed at `V05.00`. Rapid multi-step offset
  commands (150–300 ms spacing) lost one step in one run; script one offset
  step per status exchange (~0.5 s).
- **Front-panel offset enable/application** (manual, interactive; base
  `V5.00/U10/I0.10/P1`, `B100 D50 Q0000000`, output off):
  - `+%`: set +% to 110 on the panel, turned output ON, pressed `+%`.
    Remote readback: `L=V05.55A0.010W000.1U10I0.10P001F100010`, `V05.55`,
    `B110 D50 Q1100000` (q1=-%=0, q2=+%=1 active). Simple expectation for
    5.00 V × 110% is 5.50 V; readback was 0.05 V (1%) higher.
  - Pressed `NORMAL` on the panel (cancelled the +% output), then set -% to
    90, turned output ON and pressed `-%`: remote readback
    `L=V04.55A0.012W000.1...F100010`, `V04.55`, `B110 D90 Q1000000`
    (q1=1, q2=0). Simple expectation for 5.00 V × 90% is 4.50 V; readback
    was again 0.05 V higher.
  - Sending `KOD` turned the output off and cleared the active offset status
    bits (`Q0000000`) while offset values remained (`B110 D90`).
  - Restored remotely with paced `SB-` (10×) and `SD+` (40×) to `B100 D50`,
    safe `V05.00/U05/I0.10/P001`, output off, `Q0000000`.
  - These are unit V-readback values; an external meter was not attached.
- **Response format** (`TestHardwarePSPResponseFormat`): current unit is A
  format: `CR CR LF` and leading-zero `V05.00`, parsed correctly.
- **Response-format switch** (`TestHardwarePSPFormatSetNonA` /
  `TestHardwarePSPFormatRestoreA`, interactive with `URPSP2`/`URPSP1` within
  15 s of power-on):
  - non-A became active as `CR LF`, but the voltage field still had the
    leading zero (`V05.00`, not `V5.00` as the manual says); the first probe
    run failed only its assertion that expected `V5.00`, and that assertion
    was corrected.
  - `URPSP1` restored A format (`CR CR LF`, `V05.00`); unit left in A format
    with safe settings and output off.
  - `URPSP*` is not sent by the plugin; the parser accepts both terminators
    and both heading-zero widths.
- **9600 baud probe** (`TestHardwarePSP9600Baud`): no reply at 9600 8N1 within
  600 ms; 2400 baud still reads the unit afterwards. Not supported/configured
  on this unit.
- **EEP power-cycle probe** (`TestHardwarePSPEEPPowerCycleProbe`, interactive):
  saved `V04.00/U08/I0.30/P002` with `EEP`, changed live to
  `V02.50/U06/I0.15/P001`, operator power cycle (display dark/back on): unit
  started with the live B state. Result: EEP recall not demonstrated.
- **Unplug/replug probe** (`TestHardwarePSPUnplugReplugProbe`, interactive):
  an in-flight plugin call failed with `Unavailable` (`read reply: Port has
  been closed`); after re-plug the plugin reopened and returned status
  (`V05.00/U05/I0.10/P001`, output off).

## Not verified

- PSP-405 / PSP-603 hardware profiles (codec/profile tests only; "Other
  models" excluded).
- 9600 baud operation: probe got no reply on this unit at 9600 8N1; 2400 works.
- Physical output voltage/current and actual output-off removal against an
  external meter/safe load (none attached; verification relies on the unit's
  readback/status flag; front-panel offset readbacks at +110%/-90% were
  5.55 V/4.55 V, 0.05 V above the simple 110%/90% of 5.00 V, and external
  confirmation of the offset scaling/readback bias is pending).
- Exact `SIM`/`SPM`/`SP 200`/`SI 10.00` rated maxima (observed 9.95–9.99 A,
  199–200 W; returned status is authoritative) and full 10 A operation.
- Readback capture (deferred; control-only MVP) and measurement accuracy.
- `EEP` recall semantics: two power cycles retained post-`EEP` live settings;
  whether NVRAM writes/readback are implemented on this firmware is unresolved.
