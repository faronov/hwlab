# Phase — CC2531 USB sniffer (TI Packet Sniffer firmware) results

Host: Linux. Hardware: TI CC2531 USB dongle (VID:PID `0451:16ae`, interface 0,
bulk IN `0x83`, 64-byte packets, no serial number) already flashed with TI's
SmartRF Packet Sniffer firmware. Policy: receive-only; **no firmware was
flashed, erased, replaced or upgraded** and no transmit command exists in the
plugin.

## Protocol probe

The USB protocol was exercised directly against the dongle and recorded in
`testdata/real-cc2531-sniffer/protocol.json` (MAC frames synthetic; control
trace, record layout, timestamps and status bytes from the device).

| Check | Result |
|---|---|
| USB descriptor and topology identity | PASS — `0451:16ae@1-12.6` |
| Identity control request (`0xc0/192`) | PASS — `31 25 31 05 05 00 01 00` |
| Power-on, ready polling (`0xc0/198`), configure, channel, start/stop | PASS — ready `0x04` after polling; radio stopped and interface released after every probe |
| Bulk record framing (type 0/type 1) | PASS — data records with RSSI/LQI/CRC status bytes, timestamp-MSB records |
| Real traffic capture | PASS — channel 11 and channel 23 frames observed, including data/ACK sequences and a bad-CRC frame |
| 137 s rollover capture | PASS — 1797 data records, 65 tick records, 32-bit timestamp wrap from `4291075526` to `12159682` at tick `0`; 20 post-wrap frames; 0 malformed records |

## Plugin validation

Via `hwlab` with the `cc2531` plugin and `--plugin cc2531`:

- **Capture:** a 3 s channel-11 run recorded 41 packet events and wrote
  `<session>/artifacts/sniffer/cc2531-ch11.pcapng`. Wireshark/tshark opened the
  pcapng as IEEE 802.15.4 TAP, showing channel 11, RSSI and LQI TLVs; one
  frame with the CRC-OK bit clear was retained and reported in warnings.
- **Decode:** a 2 s channel-11 capture with tshark enabled produced 18 packet
  events and 11 decoded timeline events; missing tshark is recorded as
  skipped metadata without failing capture.
- **Scan:** channel 11 reported likely active with RSSI/LQI statistics and
  channel 23 reported inactive; the radio was left stopped and the interface
  released.
- **Tests:** protocol parser/simulator/clock tests and plugin capture, scan,
  decode and CLI tests pass. The sanitized recorded channel-11 session under
  `testdata/real-cc2531-sniffer/2026-12-26T194502Z-cc2531-live/` (synthetic
  MAC frames, recorded times/clock bounds) replays through timeline and
  pcapng offline with no plugin or hardware. `make test`, `make race` and
  `make check-cgo` pass.

## Not verified / limits

- Absolute timestamp accuracy against a reference clock; USB transit latency
  is unknown and reported as a clock limit.
- Persistent TI sniffer firmware error-state induction: no deterministic/safe
  trigger is documented; recovery after unplug/replug and software USB reset
  was verified, and error cleanup is covered by simulator tests.
- Comparison against an nRF 802.15.4 sniffer on the same channel (no nRF
  sniffer attached; excluded from this run).
- Killerbee-compatible Bumblebee firmware, capture format and injection
  (Phase 2); TI firmware is receive-only.
- macOS and Windows transports.
- Other CC2531 firmware or second dongle models.
- Hardware frame loss is not measured (`capture.lost_frames=not measured`).

## Combined XDS110 EnergyTrace + CC2531 (channel 15)

Hardware: XDS110 in an attached CC1352R1 Launchpad (`0451:bef3`, firmware
3.0.0.36) using the native EnergyTrace stream, plus the CC2531 sniffer on
channel 15. The run used `examples/cc2531-energytrace.yaml` with `--yes`
because EnergyTrace is gated by `allow_target_power`.

| Check | Result |
|---|---|
| Session status | `complete` (10.95 s session, two devices: `power` xds110 and `radio` cc2531) |
| EnergyTrace data | 2,560,000 current samples at 256 kSPS (625 power batches), 0 dropped batches; range 0 / current only; voltage and energy are not measured by EnergyTrace |
| CC2531 capture | 7 packet events on channel 15 (including DATA/ACK pairs) and 4 decoded timeline events; pcapng TAP opened with channel 15, RSSI and LQI TLVs |
| Combined artifacts | `artifacts/radio/cc2531-ch15.pcapng`; power stream in `captures/power/current.hwcap`; overview plots rendered |
| Clock metadata | EnergyTrace: stream-start host clock, 3906 ns resolution, error `[-122476, +133244] ns`, both bounds bounded; CC2531: 31 ns device-timer resolution, drift -7.55 ppm, jitter 2.06 ms, error `[-1.6 ms, +unbounded]` (late side unbounded by USB transit latency) |
| `explain` | `explain --spike 10 --nominal-voltage 3.3` reported the nearest packet about 1.1 s away and correctly marked cross-device order `undetermined` because the CC2531 late bound is unbounded; a packet-anchored query reported the nearest spike 0.263 ms away with the same clock caveats |
| Cleanup | CC2531 radio stopped and interface released; XDS110 EnergyTrace stopped/released interfaces; `DebugProbe.info` and a subsequent CC2531 scan both worked afterwards |

EnergyTrace is inherited from the xds110 plugin as **PROTOCOL_PARTIAL range 0,
current-only**, with absolute current accuracy unverified against a calibrated
load. The observed channel-15 packets were ambient/available Zigbee traffic;
this run validates the combined capture, artifacts and clock reporting, not a
specific DUT-to-spike causal attribution. `analysis.nominal_voltage: 3.3` only
provides an assumed voltage for energy estimates.

## Additional step 14 hardware checks

Executed after the initial phase validation on the attached CC2531 (TI Packet
Sniffer firmware, no flashing):

| Check | Result |
|---|---|
| Repeated start/stop cycles | PASS — 15 consecutive CLI `sniffer capture --plugin cc2531 --channel 15 --duration 150ms --no-decode` cycles all exited 0 with status `complete` and one pcapng artifact each; a following scan opened the interface successfully |
| Full 137 s plugin capture across the 32-bit wrap | PASS — session `2026-12-26T205924Z-sniffer-capture` completed with 319 channel-15 packets; raw timer wrapped at packet 318 from `4259028865` to `21695541` while extended ticks continued `4259028865 -> 4316662837`; session timestamps and pcapng timestamps were monotonic (319 frames, 0 non-monotonic); 3 bad-CRC frames were retained/warned; clock drift -42.1 ppm, jitter 4.1 ms, no device resets |
| Software USB reset during capture | PASS — resetting the dongle mid-capture produced a failed session with explicit `device disconnected` error, retained the partial artifact and released the interface; a subsequent capture completed |
| Physical unplug/replug during capture | PASS — unplugging and replugging the CC2531 during a channel-15 capture made the capture fail with an explicit `endpoint stalled` error plus reported stop/power-off cleanup errors; the partial artifact (36 packets) was kept; the dongle re-enumerated at a new USB address (`39 -> 41`) with the same topology id `0451:16ae@1-12.6`; `hwlab devices` rediscovered it and a subsequent capture completed |
| Unclean previous state | PASS — a manual control start on channel 15 was closed without stop/power-off; the next plugin capture completed normally |
| Persistent firmware error state | NOT INDUCED — no documented safe trigger; physical replug recovery path was exercised above and protocol/simulator error paths are tested |

## Leftover-bytes drain (2026-12-28)

After every start began draining the bulk IN endpoint before request `208`
(see ADR 0054), a live `hwlab sniffer scan --plugin cc2531 --channels 11-14
--dwell 1s` on the same dongle (topology id `0451:16ae@3-1.6`) passed in
5.07 s: channel 11 had 12 packets (11.6/s, RSSI −89/−65.2/−39 dBm, mean LQI
104.3) and channels 12–14 had none. Every start drained without error, and
channel 12 counted nothing right after the busy channel 11. The scan does not
report how many bytes each drain discarded, so whether anything was left over
is not known; the leftover case itself is covered by simulator tests only.

The first attempt failed with `permission denied`: the udev rule was installed
as `99-cc2531-sniffer.rules`, after systemd's `73-seat-late.rules` applies
`uaccess`, so the device was tagged but had no ACL for the user. Renumbering
it to `70-` granted access; `docs/hardware.md` now says so.

## Timer wrap with late frames (2026-12-28)

After the 64-bit timer reconstruction began placing each timestamp in the
period nearest the latest known timer point (so a frame overtaken by the `0x00`
marker stays before the wrap; see ADR 0054), a live
`hwlab sniffer capture --plugin cc2531 --channel 11 --duration 150s
--no-decode` (session `2026-12-28T154121Z-sniffer-capture`) completed in
150.1 s with 1655 packets, 9 with bad CRC. One wrap occurred between packets
1444 and 1445: raw `4283417184 -> 3468268`, extended
`4283417184 -> 4298435564`. Extended timestamps were non-decreasing and equal
to the raw value plus whole periods (periods 0 and 1 only, so the wrap was
counted once); session timestamps were non-decreasing. First-to-last span was
149.861 s on the device timer and 149.854 s on the session clock; drift
-43.5 ppm, jitter 3.9 ms. No frame fell within 10 ms of the wrap, so the
marker-overtakes-frame order was not exercised live; it is covered by
simulator and timer tests only. The first frame's raw timestamp was 18157
ticks (about 0.6 ms), consistent with the device timer starting from zero
when the capture starts.

## Bad-CRC frames marked in the pcapng (2026-12-28)

After bad-CRC frames began carrying the pcapng `epb_flags` CRC-error bit (bit
24) and their decoded events `crc_ok=false` (see ADR 0054), a live
`hwlab sniffer capture --plugin cc2531 --channel 11 --duration 60s`
(session `2026-12-28T160050Z-sniffer-capture`, tshark decode on) completed in
60.2 s with 653 packets and 378 decoded events. Five frames had the CRC-OK bit
clear (18, 177, 397, 398, 579). tshark 5.0.0 found exactly those five with
`frame.packet_flags_crc_error == 1` and no other; the timeline marked the
same five `crc_ok=false`. Frame 397 got a decoded event
`bad CRC: Data, Dst: 0x8efd, Src: 0x0000` with `crc_ok=false`; none of the
other 377 decoded events was marked. The other four have no decoded event
because the decode pass skips frames whose summary starts with `Ack`; two of
them (177, 579) appear as `Ack, Src: ..., Dst: Broadcast`, which a real
acknowledgement cannot carry, so their bytes were probably corrupt.

## Identity in metadata and start-of-frame clock note (2026-12-28)

After the identity response began being recorded with captures and scans and
`clock.note` began saying that each timestamp marks the start of its frame
(see ADR 0054), a live `hwlab sniffer capture --plugin cc2531 --channel 11
--duration 5s --no-decode` (session `2026-12-28T163828Z-sniffer-capture`)
completed in 5.2 s with 48 packets. The artifact metadata
(`artifacts/index.json`) and the pcapng comment both carried
`device.identity=3125310505000100`, the same 8 bytes as the protocol probe.
The capture's `clock.note` began with the new start-of-frame sentence and
reported host receive minus stamped time of 0.8 ms mean, 4.1 ms max. The
packet stream's `identity` attribute is not saved in the session, like the
stream's other attributes (`receive_only`, `device_timer`), because the core
does not keep them. The scan result's `identity` field was not checked live.
