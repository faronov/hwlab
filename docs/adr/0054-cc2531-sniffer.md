# ADR 0054 — CC2531 USB sniffer (TI Packet Sniffer and Killerbee-compatible firmware)

Status: accepted. Phase 1 (TI Packet Sniffer firmware capture, scan, decode)
implemented and validated on real hardware (2026-12-26); Phase 2
(Killerbee-compatible Bumblebee firmware capture/injection) pending.

## Context

hwlab has an 802.15.4 sniffer only for Nordic hardware (`nrf802154`). A TI
CC2531 USB dongle running TI's SmartRF Packet Sniffer firmware is another
available capture device: VID/PID `0451:16ae`, one vendor-specific interface
with a single bulk IN endpoint (`0x83`, 64-byte packets) and no USB serial
number. The dongle itself has no flash-writing requirement for capture: the
firmware is supplied by the user.

A CC2531 can also run Killerbee-compatible Bumblebee firmware, which exposes
the same VID/PID but different endpoints and adds packet injection. The
plugin must support both firmware formats without ever flashing or replacing
firmware that is already on the dongle.

## Decision

1. Add one plugin, `cc2531`, with firmware-specific backends selected from the
   USB interface descriptors before any firmware-specific command is sent.
   `0451:16ae` with bulk IN `0x83` only is the TI Packet Sniffer backend;
   `0451:16ae` with bulk IN `0x82` and bulk OUT `0x03` is the Bumblebee
   backend (Phase 2). Phase 1 lists only TI-firmware dongles; other layouts
   are left untouched and unconfigured.
2. Never flash, erase, upgrade or replace firmware from this plugin. There is
   no fallback that tries the other firmware's control protocol after a
   mismatch.
3. Normalize frames from both firmware formats into the same FCS-free
   `ieee802154` model, pcapng 802.15.4 TAP artifacts, timeline packet events,
   channel scan and optional tshark decoding. Firmware-specific timing and
   FCS behavior are recorded in stream/artifact metadata.
4. TI Packet Sniffer firmware is receive-only. Phase 1 exposes only
   `PacketCapture`, `TimedCapture`, `ArtifactExport` and `ProtocolDecode`;
   `PacketInjection` is declared only for Bumblebee firmware in Phase 2.
5. Device identity is topology-based (`0451:16ae@<sysname>`) because the
   dongle reports no USB serial number.

## TI Packet Sniffer protocol (live-verified)

The protocol was exercised on the attached dongle without writing flash. All
vendor control requests use `bmRequestType` `0x40` (out) or `0xc0` (in):

| Step | Request | Parameters | Observed result |
|---|---|---|---|
| identity | IN `192` | length 256 | 8 bytes `31 25 31 05 05 00 01 00` |
| power radio on | OUT `197` | `wIndex=4`, no data | accepted |
| poll ready | IN `198` | length 1 | `0x00` until ready, then `0x04` (23 polls in the first run) |
| configure | OUT `201` | `wIndex=0`, no data | accepted |
| set channel | OUT `210` | `wIndex=0`, 1 byte channel (11–26) | accepted |
| select channel | OUT `210` | `wIndex=1`, 1 byte `0x00` | accepted |
| start | OUT `208` | `wIndex=0`, no data | accepted |
| stop | OUT `209` | `wIndex=0`, no data | accepted |
| radio off | OUT `197` | `wIndex=0`, no data | accepted |

`start` and `stop` were both exercised after every probe; the radio was left
off and the interface released.

Nothing guarantees that `stop` empties the bulk IN endpoint. A record still in
flight when a capture or a scan dwell ends, whole or cut at a 64-byte packet
boundary, would be the first thing the next start reads, and a fresh parser
either fails on a cut tail (`invalid record length`) or counts a whole record
on the wrong channel. Every start therefore reads the endpoint after the radio
is configured and before request `208`, while nothing new can arrive, and
discards what it gets until one read times out (a timed-out bulk IN loses no
data). The drain is bounded (500 ms, 20 ms per read); an endpoint that keeps
delivering with the receiver stopped fails the start with the radio stopped
and powered off. This follows from the protocol, not from a live observation:
the reference runs never failed on a cut tail, and a whole leftover record
would not have been visible in them.

### Bulk records

Each bulk record is:

```
type u8 | payload_length u16 little-endian | payload[payload_length]
```

Total record length is `3 + payload_length`. The reference run received one
record per bulk transfer, but the parser will treat the endpoint as a byte
stream and tolerate splits/coalescing.

- **Type 0 — frame:** `u32 device_timestamp_ticks` (little-endian), `u8
  wpan_len`, then `wpan_len` frame bytes. `wpan_len` includes two trailing
  status bytes that replace the over-the-air FCS. The FCS-free MAC frame is
  `frame[:wpan_len-2]`.
- **Type 1 — timestamp MSB:** one byte. Values observed every ~2.097 s:
  `0x04, 0x08, ... 0xFC, 0x00, 0x04`. `0x00` marks a rollover of the 32-bit
  timestamp: the last timestamp before rollover was `4291075526` and the first
  after it was `12159682`. The reference capture ran 137 s, saw 1797 data
  records and 65 tick records, and had 20 frames after the rollover.

### Status bytes and timing

- Status byte 1 is the signed RSSI raw value in decibels relative to
  `-73 dBm`: `rssi_dbm = int8(byte1) - 73`. In the captured traffic, raw
  `0x07` was `-66 dBm`, raw `0x23` was `-38 dBm`, and raw `0xe7` was
  `-98 dBm`.
- Status byte 2 has bit 7 set for CRC OK; bits 0–6 are LQI/correlation.
  Frames with the CRC-OK bit clear were observed and must be retained with
  their CRC state marked/counted, not silently dropped. The mark travels
  with the frame everywhere it goes: the packet event has `crc_ok=false`,
  the pcapng enhanced packet block sets `epb_flags` bit 24 ("CRC error";
  tshark 5.0 shows it as `frame.packet_flags_crc_error`), and a decoded
  event for such a frame keeps its tshark dissection but carries
  `crc_ok=false` and a summary starting with `bad CRC:`, since tshark
  dissects the corrupt bytes like a good frame.
- The device timestamp is a 32-bit counter in `1/32 µs` ticks (31.25 ns
  resolution). The 32-bit value wraps every `134.217728 s`; the type-1 tick
  record with value 0 identifies the rollover and extends it to a 64-bit
  device timer. Markers and frames can arrive in either order around a
  wrap: a frame that wrapped before its marker arrives extends the timer
  itself (the marker is then not counted again), and because a timestamp
  marks the start of the frame while the record arrives after its end
  (about 2.8 ms for a 105-byte frame in the reference capture), a frame that
  started just before the wrap can arrive after the `0x00` marker. Each
  timestamp is therefore placed in the timer period (previous, current or
  next) that puts it nearest the latest known point of the timer, the last
  frame or the last marker, so a late frame stays before the wrap and the
  wrap is counted once. The marker-overtakes-frame order has not been seen
  on the dongle; it follows from the timing and is covered by tests. The implementation maps it with the same windowed
  minimum-offset clock model as `nrf802154` (`clockmap.MapNs`), with the
  unknown USB transit latency reported as a timing limit.

## Phase 1 implementation and validation (2026-12-26)

Implemented in `plugins/cc2531`:

- USB discovery, descriptor-based firmware classification and topology
  identity (`0451:16ae@<sysname>`).
- TI control protocol (including the bounded bulk IN drain before every
  start), streaming bulk record parser, 64-bit timer
  reconstruction across the 134.217728 s wrap, and clock mapping.
- Timeline packet events, 802.15.4 TAP pcapng artifacts, optional tshark
  decoding, channel scan and CLI `--plugin cc2531` selection.
- The identity response read at start (request `192`) is recorded as hex in
  the packet stream's `identity` attribute, the artifact's `device.identity`
  metadata and the scan result's `identity`, because only one firmware
  revision (`31 25 31 05 05 00 01 00`) has been tested.
- `clock.note` says that each timestamp marks the start of its frame and the
  record is sent only after the frame ends, so host receive time trails the
  stamp by more for longer frames.
- No flash/program/erase path; TI firmware remains receive-only and
  `PacketInjection` is not advertised.

Live validation: the attached CC2531 dongle captured 41 packets on channel 11
into a Wireshark-readable TAP pcapng (one bad-CRC frame retained and warned),
a 2 s capture produced 18 packet events and 11 decoded events through tshark,
and scan reported channel 11 active and channel 23 inactive. The 137 s protocol
probe crossed the timestamp rollover with no malformed records. Details and
limits are in [phase-cc2531-sniffer-results.md](../notes/phase-cc2531-sniffer-results.md).

## Phase 2 (planned)

Bumblebee full-USB firmware (same VID/PID, endpoints `0x82` IN and `0x03` OUT)
is detected separately and adds its command/frame parser, capture and guarded
`PacketInjection.transmit`: raw PSDU without FCS (1-125 bytes), channel
11-26, DANGER_CONFIRM, rate limiting, audit log, outbound pcapng/timeline
records, and no claim of a MAC ACK or hardware CCA/TX-power support. Firmware
is never flashed by hwlab; a dongle stays on whatever correct firmware is
already flashed.

## Consequences

- Capture and scan work with TI firmware without changing the dongle; no
  firmware flashing path exists in `cc2531`.
- Both firmware formats share the normalized packet/pcapng pipeline, while
  stream metadata states whether the source has a device timestamp and
  whether the firmware reports or filters bad FCS frames.
- Phase 2 adds the Bumblebee command/frame parser, capture and guarded
  injection; TI firmware never advertises injection.
- The fixture `testdata/real-cc2531-sniffer/protocol.json` retains the live
  control trace, record layout, timestamps, rollover and status values, with
  every captured MAC frame replaced by synthetic bytes. The sanitized recorded
  session `testdata/real-cc2531-sniffer/2026-12-26T194502Z-cc2531-live/`
  retains recorded times, lengths, radio status and clock bounds for offline
  timeline/pcapng replay; its MAC frames are synthetic and its topology id is
  fictional.
