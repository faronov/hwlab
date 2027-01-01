# Hardware support matrix and setup

| Device | Plugin | Status | Notes |
|---|---|---|---|
| nRF52840 DK, nRF 802.15.4 Sniffer firmware (1915:154b) | `nrf802154` | **validated** (scan, capture, pcapng/TAP, tshark decode, replay); transmit (zigbee-rs radio lab firmware) and dongle DFU **simulator-only** | see below |
| Nordic PPK2 (1915:c00a) | `ppk2` | **validated** (ampere, source, 10 min stress, replug); calibration vs. known load, digital signals and [recovery from a cut command](#ppk2-open-check-of-a-cut-command) unverified | [results](notes/phase2-ppk2-results.md) |
| ST X-NUCLEO-LPM01A "PowerShield" (0483:5740, unverified) | `lpm01a` | **simulator only: not yet run on a real board**; supplies the target and measures only what it supplies | [below](#st-x-nucleo-lpm01a-powershield-lpm01a), [ADR 0055](adr/0055-lpm01a-powershield.md) |
| TI CC2531 USB dongle (0451:16ae) with TI SmartRF Packet Sniffer firmware | `cc2531` | **validated** (discovery, channel capture, pcapng/TAP, tshark decode, channel scan); receive-only and **never flashes firmware**; Bumblebee capture/injection planned (Phase 2); absolute timing accuracy unverified | [below](#ti-cc2531-802154-sniffer-on-linux), [ADR 0054](adr/0054-cc2531-sniffer.md), [results](notes/phase-cc2531-sniffer-results.md) |
| SEGGER J-Link / RTT (`jlink-segger`) | `jlink` | **hardware-validated (non-destructive ops on a J-Link OB); target RTT data, write and flash unverified** | see below, [ADR 0012](adr/0012-jlink-debugprobe.md), [results](notes/phase3c-jlink-results.md) |
| SEGGER J-Link, native (`jlink-native`) | `jlinknative` | **real-hardware-validated on an EFR32MG1P** (SWD, Cortex-M debug, RTT, unplug/replug); JTAG untested, nRF52840/multi-probe not run. **macOS:** read-only run on a J-Link OB (discovery, info, SWD identify, memory reads, halt/resume, busy) | [J-Link native](#j-link-native-jlink-native), [ADR 0034](adr/0034-native-jlink.md), [results](notes/phase-native-jlink-results.md), [macOS](#native-usb-probes-on-macos) |
| TI CC-Debugger (0451:16a2) or Chipcon SmartRF04DD (11a0:eb20) + CC2530 | `ccdebugger` | **read/debug validated** (native identify, lock/IEEE/info page, registers, SFR, XDATA scratch write, halt/resume, breakpoint, step, flash read and CRC verify matching cc-tool; replay); native chip/page erase, program and config write implemented, **not run on hardware** | see below, [ADR 0018](adr/0018-native-ccdebugger.md), [ADR 0013](adr/0013-ccdebugger-backend.md), [results](notes/phase3d-native-results.md), [phase 15](notes/phase15-ccdebugger-results.md) |
| ESP32-C6 native USB Serial/JTAG (303a:1001) | `espusbjtag` | **real-hardware-validated** (per-capability list in the [support matrix](support-matrix.md)): debug, reset, unplug/replug, flash backup/program/verify/restore; hart 1, app/chip erase not verified | see below, [ADR 0029](adr/0029-espressif-usb-jtag-riscv-dm.md), [ADR 0030](adr/0030-esp32c6-flash-and-debug.md), [phase 18](notes/phase18-esp-usb-jtag-results.md), [phase 19](notes/phase19-esp-flash-debug-results.md) |
| Sipeed RV-Debugger-BL702 / XT-ZB1 (0403:6010, FT2232D emulation) | `ftdi` | **FTDI USB transport and MPSSE real-hardware-partial; JTAG target scan implemented but untested (no target attached)** | see below, [ADR 0028](adr/0028-native-ftdi-mpsse-jtag.md), [results](notes/phase16-ftdi-mpsse-jtag-results.md) |
| Saleae Logic 2 | `saleae` | **hardware-validated (digital + UART/I2C analyzers, original Logic); analog unverified** | see below, [ADR 0015](adr/0015-saleae-logic2.md), [results](notes/phase3b-saleae-results.md) |
| fake devices | `fake` | working | drives CI |
| generic serial (any port) | `uart` | **TX validated on a real port; RX over pty/fakes only** | see below, [ADR 0017](adr/0017-generic-uart.md), [results](notes/phase5-uart-results.md) |
| CAN / CAN-FD (SocketCAN, virtual bus) | `can` | **unvalidated on real hardware** (synthetic virtual bus + socketpair tests, tshark-decoded pcapng, replay) | see below, [ADR 0019](adr/0019-generic-can.md), [results](notes/phase6-can-results.md) |
| SCPI oscilloscopes (Rigol, Siglent, Tektronix DPO2000B, generic) | `scpi` | **DPO2024B real-hardware-partial** (single- and multi-channel capture CH1-CH4, trigger none/single, screenshot, measurements, plot); **Rigol/Siglent unvalidated**; other Tektronix models unverified | see below, [ADR 0020](adr/0020-generic-scpi.md), [phase 0](notes/scpi-tektronix-dso20xx.md), [phase 6](notes/scpi-dpo2024b-results.md), [results](notes/phase7-scpi-results.md) |
| TI XDS110 (LP-XDS110ET, LaunchPad on-board XDS110) | `xds110` | probe side **real-hardware verified** on one standalone LP-XDS110ET; native SWD debug (attach, identify, halt/resume, registers read/write, SRAM write/restore, 100 steps, 4 hardware breakpoints, reset via SACI, flash backup/erase/program/verify/restore) verified on a user-owned CC2340 (Cortex-M0+), with results matching the same probe's HID CMSIS-DAP interface; DWT absent on that core (UNSUPPORTED_BY_ATTACHED_HW); target power switch UNSUPPORTED_BY_ATTACHED_HW (3V3 pin = probe rail, jumper P9; see [phase 27](notes/phase27-lp-xds110et-target-power.md)); EnergyTrace range 0 PROTOCOL_PARTIAL (current only, accuracy unverified); target-memory RTT **verified on hardware** on the CC2340 (`rtt_info` and capture; `rtt_write` simulator-only); **two-pin cJTAG to TI CC13xx/CC26xx through the ICEPick** (`interface=cjtag`) **real-hardware verified** with a stand-alone XDS110 on a CC2652P ZBDongle-P (ICEPick/DAP routing, identify, CCFG, halt/resume, full flash backup); program + verify of a full image and reset over cJTAG (sysreset, nRESET, reset-and-halt) **real-hardware verified** on the same dongle; region/bank erase, restore and the ICEPick chip erase **simulator-only** | [docs/xds110.md](xds110.md), [cJTAG section](xds110.md#cc13xxcc26xx-over-two-pin-cjtag-interfacecjtag), [cJTAG results](notes/xds110-cjtag-cc2652p-results.md), [phase 24 results](notes/phase24-xds110-results.md), [phase 25 results](notes/phase25-cc2340-m0plus-acceptance.md), [phase 26 results](notes/phase26-cc2340-saci-flash.md) |
| CMSIS-DAP probes (DAPLink, Pi Debug Probe, BL702-DAPLink, ...) | `cmsisdap` | probe side **real-hardware verified** on one BL702-DAPLink (v2 bulk, no target attached) and, for the target side (SWD, identify, halt/resume, registers read/write, memory read/write, 100 steps, hardware breakpoints, reset, CC23xx flash) and v1 HID, on a CC2340 through the LP-XDS110ET's HID interface; target-memory RTT implemented and simulator-tested, **not yet verified on hardware**; no SWO/JTAG debug | see below, [ADR 0021](adr/0021-cmsis-dap.md), [phase 22 results](notes/phase22-cmsisdap-results.md) |
| Modbus RTU / TCP devices | `modbus` | **unvalidated on real hardware** (synthetic slave, replay) | see below, [ADR 0022](adr/0022-modbus.md), [results](notes/phase9-modbus-results.md) |
| Telink SWire programmer + TLSR8258 | `telink` | **unvalidated on real hardware** (simulator, replay); no chip erase | see below, [ADR 0023](adr/0023-telink-swire.md), [results](notes/phase13-telink-results.md) |
| Bouffalo BL702 boot-ROM ISP (USB or UART) | `bflb` | **real-hardware verified over USB** on one XT-ZB1 DevKit: identify, helper load, full backup, erase/program/SHA verify, reset; restore and UART not run; needs `HWLAB_BFLB_EFLASH_LOADER` | see below, [ADR 0036](adr/0036-bflb-native-isp.md), [results](notes/bflb-bl702-usb-isp-results.md) |
| TI CC13xx/CC26xx/CC2538 ROM serial bootloader (UART; CC2652P/R/P7/R7, CC1352P/R, CC26x0/CC13x0, CC2538) | `tibsl` | **real-hardware verified read-only** on one CC2652P1F ZBDongle-P (CP2102N, DTR/RTS entry): passive USB discovery, entry, identify, flash read + ROM CRC32, full backup equal to an independent cc2538-bsl backup, reset to the application, program of a whole application image (CRC32-verified, booted); explicit erase/restore and the CCFG gate on a real write **simulator-only**; CC2538 dialect simulator-only | [below](#ti-cc13xxcc26xxcc2538-rom-serial-bootloader-tibsl), [results](notes/tibsl-cc2652p-results.md) |
| NXP JN516x serial bootloader (UART; JN5169, JN5168/JN5164/JN5161: ZiGate-style coordinators, bare modules) | `jn516x` | **synthetic only: no JN516x connected yet** (identify, backup, program of changed sectors, verify, restore, reset, EEPROM/PDM and OTP MAC through NXP's extension against a simulated bootloader) | see below, [ADR 0045](adr/0045-jn516x-serial-bootloader.md) |
| Silicon Labs Wireless Starter Kit (BRD4001A mainboard + radio board) | `wstk` | USB (J-Link EMUCOM) **real-hardware verified** on one BRD4001A + BRD4183A/BRD4187A: discovery with board list, 10 kHz AEM current/voltage capture, nRESET during a capture; Ethernet (admin console, AEM polling, PTI → pcapng) **synthetic only**; no PTI over USB | see below, [ADR 0037](adr/0037-wstk-native.md), [results](notes/wstk-native-results.md) |
| PicoScope oscilloscopes | `picoscope` | **no real driver, never connected** (synthetic scope, replay); contract only | see below, [ADR 0024](adr/0024-picoscope.md), [results](notes/phase10-picoscope-results.md) |
| USB packet capture (Linux usbmon) | `usbcap` | **live backend never run** (no root/debugfs); synthetic + text-file + replay only | see below, [ADR 0025](adr/0025-usb-packet-capture.md), [results](notes/phase11-usb-results.md) |

## nRF 802.15.4 sniffer on Linux

1. Flash the nRF Sniffer for 802.15.4 firmware, or the zigbee-rs radio lab
   firmware if you also need transmission (see below).
2. Add your user to `dialout` (or the group owning `/dev/ttyACM*`) and re-login.
3. ModemManager may probe CDC ports and steal the first bytes; if capture
   fails to start, stop it (`systemctl stop ModemManager`) or add a udev rule
   `ENV{ID_MM_DEVICE_IGNORE}="1"` for 1915:154b. Do not run Wireshark's
   extcap on the same port at the same time (hwlab reports a busy port).
4. Optional: install `tshark` (any 4.x) for decoded events. Without root,
   unpack the Debian packages into a prefix and put a wrapper that sets
   `LD_LIBRARY_PATH` and `WIRESHARK_DATA_DIR` on `PATH`.

```sh
hwlab devices
hwlab sniffer scan --dwell 1s            # per-channel packets, RSSI, LQI
hwlab sniffer capture --channel 15 --duration 10s [--no-decode]
```

Open `<session>/artifacts/sniffer/nrf802154-chN.pcapng` in Wireshark; the
`clock.*` artifact metadata describes timing uncertainty
([ADR 0010](adr/0010-nrf802154-sniffer.md)).

## TI CC2531 802.15.4 sniffer on Linux

Use a CC2531 USB dongle already flashed with TI's SmartRF Packet Sniffer
firmware (`0451:16ae`, one vendor-specific interface with bulk IN `0x83`).
hwlab never flashes, replaces or upgrades dongle firmware and this backend is
receive-only; Bumblebee firmware capture/injection is Phase 2.

1. Give your user access to the USB device (or install a udev rule):

   ```sh
   echo 'SUBSYSTEM=="usb", ATTR{idVendor}=="0451", ATTR{idProduct}=="16ae", TAG+="uaccess"' | \
     sudo tee /etc/udev/rules.d/70-cc2531-sniffer.rules
   sudo udevadm control --reload-rules
   sudo udevadm trigger --attr-match=idVendor=0451 --attr-match=idProduct=16ae
   ```

   Keep the number below 73: systemd grants `uaccess` access in
   `73-seat-late.rules`, so a later rule (for example `99-`) tags the device
   without giving your user access. `getfacl /dev/bus/usb/<bus>/<dev>` should
   show `user:<you>:rw-`.

2. Optional: install `tshark` for decoded events. Without it capture still
   works and records `decode=skipped: ...` in the artifact metadata.

3. Run discovery, scan or capture (the dongle reports no serial; its id is
   topology-based, e.g. `0451:16ae@1-12.6`):

   ```sh
   hwlab devices
   hwlab sniffer scan --plugin cc2531 --channels 11-26 --dwell 1s
   hwlab sniffer capture --plugin cc2531 --channel 11 --duration 10s
   ```

Open `<session>/artifacts/sniffer/cc2531-chN.pcapng` in Wireshark
(802.15.4 TAP link type with channel, RSSI and LQI). Bad-CRC frames are kept
and marked `crc_ok=false`; the capture result warns when any were seen. The
`clock.*` metadata reports 1/32 us device-timer resolution, drift/latency
statistics and the unknown USB transit latency
([ADR 0054](adr/0054-cc2531-sniffer.md)).

## Combined XDS110 EnergyTrace + CC2531 (channel 15)

```sh
hwlab devices
hwlab run --yes examples/cc2531-energytrace.yaml
```

EnergyTrace is range 0, current-only (256 kSPS) and PROTOCOL_PARTIAL; its
absolute current accuracy is unverified and voltage/energy are not measured by
the stream, so `analysis.nominal_voltage` is only an analysis assumption. The
CC2531 side uses channel 15 and TI Packet Sniffer firmware; hwlab never flashes
it. See [results](notes/phase-cc2531-sniffer-results.md) and
[ADR 0054](adr/0054-cc2531-sniffer.md).

## nRF 802.15.4 transmit (zigbee-rs radio lab firmware)

**Status: sniffing, `firmware_info` and plain transmits proven on a real
PCA10059; `cca`, `ack_wait` and `tx_power` host-tested only. `dfu_program`
through the plugin has not yet completed on hardware:** two runs stalled at the
first CRC request after the init object, while the same `dfu` package run
standalone flashed the dongle. The transcripts showed the cause: on macOS the
port accepted only 1024 bytes of a 1028-byte WRITE frame and the rest was never
sent, so the bootloader's offset/CRC fell short. Every SLIP frame is now written
in full (short writes continue, a write that makes no progress fails with a
short-write error); a hardware re-run is pending. Every `dfu_program` run
saves a transcript (requests, raw reads, write durations, timeouts) in
`$HWLAB_HOME/artifacts/nrf802154-dfu/<UTC time>-<device>.log`; the path is in
the result (`transcript`) or the error, and errors include the last 12
entries. If `dfu_program` stalls, the fallback is
`nrfutil nrf5sdk-tools dfu usb-serial -pkg <zip> -p <port>`.

The zigbee-rs `tools/nrf52840-radio-lab` firmware keeps the sniffer protocol
and adds `transmit` ([ADR 0010](adr/0010-nrf802154-sniffer.md#amendment-transmit-and-dfu-zigbee-rs-radio-lab-firmware)).
Flash a PCA10059 dongle through its open bootloader:

```sh
# press the dongle's side RESET button: the red LED pulses, 1915:521f appears
hwlab devices                                     # mode=dfu entry
hwlab invoke nrf802154/<bootloader serial> FlashProgramming.dfu_program --yes \
  -a path=radio-lab.hex -a confirm_token=program-application
hwlab invoke nrf802154/<serial> PacketCapture.firmware_info
```

Transmit a beacon request on channel 26 (quote PSDUs: `-a` values are YAML
scalars, so an all-digit PSDU would otherwise become a number):

```sh
hwlab invoke nrf802154/<serial> PacketInjection.transmit --yes \
  -a psdu='"030801ffffffff07"' -a channel=26 [-a repeat=3 -a interval_ms=100] [-a note=why]
```

Over MCP use `device_invoke` with the same arguments. With a capture running
on the dongle, omit `channel` (or pass the capture's channel); the frames then
appear in the pcapng as outbound packets and in the timeline with
`direction=tx`. Every request is logged in
`$HWLAB_HOME/artifacts/nrf802154-tx/audit.jsonl`. Limits: PSDU ≤ 125 bytes
(the radio adds the FCS), repeat ≤ 100, interval ≥ 10 ms, burst ≤ 30 s,
300 frames per minute per dongle by default, over all hwlab processes (`artifacts/nrf802154-tx/budget.json`); `max_frames_per_min` (1..3000)
sets a call's own budget. The budget is hwlab's policy (the radio lab firmware
has no rate cap) and every frame sent on the port counts against the next
call's budget, whatever budget earlier calls had. The Nordic firmware is detected as
receive-only and `transmit` fails with FailedPrecondition.

To go back to Nordic's firmware, program
`nrf802154_sniffer_nrf52840dongle.hex` from
[nRF-Sniffer-for-802.15.4](https://github.com/NordicSemiconductor/nRF-Sniffer-for-802.15.4)
with `dfu_program`, or `nrfutil nrf5sdk-tools dfu usb-serial`.

## Combined PPK2 + sniffer

```sh
hwlab run examples/zigbee-power.yaml          # PPK2 + sniffer in one session
hwlab session info latest                     # per-device clock bounds
hwlab explain latest --spike 3 --nominal-voltage 3.3 --plot spike3.png
hwlab calibrate latest --a-type … --b-type … --window 5ms
```

The DUT must be powered through the PPK2 (source mode, or ampere mode in
series) and transmit on the sniffed channel. Cross-device timing is an
interval, not a point: the sniffer's lower bound is unbounded, so `explain`
can report "order undetermined". See [ADR 0011](adr/0011-clock-uncertainty-and-explain.md).
## PPK2 digital input + Saleae on one signal

DK P0.03 → PPK2 D0, DK P0.04 → Saleae CH0, DK VDD → PPK2 **logic-port VCC**
(the logic port is a separate connector from the GND/VOUT/VIN/GND power header
and reads nothing unless its VCC pin is tied to the target I/O voltage), common
GND. See `examples/ppk2-saleae-shared-signal.yaml` and
`docs/notes/phase12-multi-device-results.md`; then
`hwlab calibrate-clocks latest --ref logic --dev ppk2 --ref-channel SHARED --dev-channel D0 --save`.
The signal must contain a non-periodic marker so edges can be paired.

## Combined PPK2 + sniffer (continued)

Verified on hardware: both devices recording in one session with real clock
bounds (PPK2 `[-4.16, +0.03] ms`) and replay without devices
(`testdata/real-session`, no DUT attached, so noise only). Not verified: a
real spike ↔ DATA ↔ ACK correlation.

## PPK2: open check of a cut command

Not run on hardware yet. When a write fails in the middle, `ppk2` opens the
port again and switches the DUT supply off over the new connection. The PPK2
may still wait for the rest of the cut command then, and take the next byte as
its argument. The simulator does that, and the supply ends up off; what the
firmware does is unknown. With a cut `0c` (supply on/off) the stop command sent
first could even switch the supply **on** for a moment.

1. Disconnect the DUT. Connect only a voltmeter between VOUT and GND of the
   PPK2. End every hwlab process that uses it.
2. `hwlab devices` shows the two ports of the PPK2. Only one of them takes
   commands; the script says so when it was given the other one.
3. Save as `ppk2cut.py` (needs `pip install pyserial`):

   ```python
   import sys, time, serial

   STOP, META = b"\x07", b"\x19"

   def open_port():
       return serial.Serial(sys.argv[1], timeout=0.1, write_timeout=2)

   def read(p, seconds):
       end, data = time.time() + seconds, b""
       while time.time() < end:
           data += p.read(4096)
       return data

   def connect():  # what hwlab sends on every new connection
       p = open_port()
       p.write(STOP); read(p, 0.3)
       p.write(META)
       return p, b"END" in read(p, 1)

   p, ok = connect()
   if not ok:
       sys.exit("no metadata: use the other port")
   for cut in (b"\x0c", b"\x0d", b"\x0d\x03"):
       p.write(b"\x11\x02"); p.write(b"\x0d\x03\xe8"); p.write(b"\x0c\x01")
       input(f"cut {cut.hex()}: supply on, 1.0 V expected. Meter? ")
       p.write(cut); p.flush(); p.close(); time.sleep(0.25)
       for attempt in range(1, 4):
           p, ok = connect()
           if ok:
               break
           p.close()
       print(f"  metadata after {attempt} attempt(s): {ok}")
       input("  before the OFF command. Meter? ")
       p.write(b"\x0c\x00"); p.flush()
       input("  after the OFF command, 0 V expected. Meter? ")
   p.close()
   ```

4. Run `python3 ppk2cut.py /dev/ttyACM0` and answer every question with the
   reading of the meter. Keep the whole terminal output.
5. Unplug the PPK2 before a DUT is connected again.

Reading the result:

| Observation | Meaning |
|---|---|
| 0 V after OFF in all three cases | the recovery works; note it here with the firmware version |
| not 0 V after OFF in any case | the recovery does **not** work: hwlab would report "the DUT power was switched off" while it is on; report it as a bug |
| 1.0 V before OFF, metadata at the first attempt | opening the port again resets the command parser |
| another voltage before OFF (about 1.8 V after `0d`, about 0.8 V after `0d 03`) or a second attempt | the first bytes were taken as arguments; harmless as long as OFF works |

## ST X-NUCLEO-LPM01A PowerShield (`lpm01a`)

**Not yet run on a real board.** Written from ST UM2269 (firmware) and UM2243
(board), tested against a simulator; what the manuals leave open is listed in
[ADR 0055](adr/0055-lpm01a-powershield.md).

The board **supplies** the target with 1.8–3.3 V and measures what it supplies.
It cannot measure a target that runs on its own supply; use a PPK2 in ampere
mode for that.

Wiring for any target, on the basic connector CN14 (UM2243, 8.3):

| CN14 | Target |
|---|---|
| pin 1, GND | GND |
| pin 3, VOUT | 3V3 / VDD |
| pin 2, VDD | leave open: it is a supply as well, and not measured |

- **Disconnect every other supply of the target**: USB, battery, the 3V3 of a
  debug probe. Signal wires from powered devices (UART, SWD) also feed a target
  through its pins and falsify small currents.
- Jumpers: JP9 and JP10 open (they belong to the Arduino connectors), JP1
  "normal", JP4 closed unless the target has 1 µF or more at its supply input,
  JP3 "USB".
- Dynamic range 100 nA to 50 mA, accuracy about 2 % (UM2243, 10). The protection
  switches the supply off from about 59 mA; a large capacitor in the target can
  trip it at power-on.

Other STM32 devices have the same USB id, so `hwlab devices` lists candidates.
Always name the device. The first thing it gets is `powershield`, the command ST
gives for finding the board; without the right answer nothing else is sent.

```sh
hwlab devices
hwlab invoke lpm01a/<serial> PowerMeasurement.info        # id, firmware, status; the output is not touched
hwlab lab capture --device pwr=lpm01a/<serial> --set pwr.supply_mv=3000 \
    --set pwr.sample_rate_hz=10000 --duration 10s --nominal-voltage 3.0 --yes
hwlab analyze latest --nominal-voltage 3.0
```

| Setting | Meaning |
|---|---|
| `supply_mv` | 1800–3300. Powers the target for the capture, needs confirmation. Without it the output stays as it is, normally off |
| `sample_rate_hz` | 1, 2, 5, 10 … 100000; default 10000. The board takes single samples out of 100 kSa/s, it does not average: short peaks are missed at low rates |
| `keep_dut_power` | leave the supply on after a good capture or a step; needs confirmation |

- The supply goes off when a capture ends or fails, when hwlab dies and when the
  device is closed. "MAY STILL BE ON" means: disconnect the target.
- A capture fails, and keeps its samples, when the board ends it (over-current,
  overflow of its USB buffer), is unplugged or sends something unexpected. Lost
  samples leave a gap and a warning.
- The board sends no voltage. Give `--nominal-voltage` for energy.
- `PowerSource.set_dut_power` (`on`, `mv`) as a single call leaves the supply on
  until it is switched off. Then `PowerMeasurement.measure_static` gives one
  averaged value from 2 nA to 200 mA for a target with a steady current.
- During a capture the board takes no calls.
- `HWLAB_LPM01A_SIM=1` adds a synthetic board `lpm01a/SIM`.

### First run on a real board

Nothing on CN14 until step 4. Stop at the first surprise and keep the output.
While other experiments run, build only `./cmd/hwlab` and
`./plugins/lpm01a/cmd/...` into a directory of their own and use that `hwlab`:
it then has no other plugin that could touch a device.

```sh
hwlab devices                                              # 1. note the serial; not listed: compare its USB id with 0483:5740
B=lpm01a/<serial>
hwlab invoke $B PowerMeasurement.info                      # 2. read only
hwlab invoke $B PowerSource.get_output                     #    expect "on": false; note raw_power and raw_voltage
hwlab lab capture --device pwr=$B --duration 2s            # 3. output off: the zero of the board
hwlab invoke $B PowerSource.get_output                     #    still off
hwlab lab capture --device pwr=$B --set pwr.supply_mv=1800 --duration 2s --yes   # output on, nothing connected; LD3 lights only now
hwlab invoke $B PowerSource.get_output                     #    off again
# 4. 1 kOhm between CN14 pin 3 and pin 1: 1.8 mA at 1.8 V, 3.0 mA at 3.0 V
hwlab lab capture --device pwr=$B --set pwr.supply_mv=1800 --duration 5s --yes && hwlab analyze latest
hwlab lab capture --device pwr=$B --set pwr.supply_mv=3000 --set pwr.sample_rate_hz=100000 --duration 30s --yes && hwlab analyze latest
hwlab invoke $B PowerSource.set_dut_power --arg on=true --arg mv=1800 --yes      # 5. static value, 1.8 mA
hwlab invoke $B PowerMeasurement.measure_static
hwlab invoke $B PowerSource.set_dut_power --arg on=false --yes
hwlab invoke $B PowerSource.get_output                     #    off
```

Measure VOUT with a meter on pin 4 (a copy of it) during step 4, and read the
warnings of every capture: they say where the board differs from the manual.

## SEGGER J-Link and RTT (`jlink-segger`)

hwlab drives SEGGER's own `JLinkExe`; it never bundles or reimplements it.

1. Install the SEGGER J-Link software pack and the udev rules it ships.
2. Make `JLinkExe` findable: on `PATH`, in `/opt/SEGGER/JLink/`, or via
   `HWLAB_JLINK_EXE=/path/to/JLinkExe`. Without it the probe is listed as
   `discovery-only`.
3. Set `target` to the SEGGER device name (e.g. `NRF52840_XXAA`, `EFR32MG21AXXXF1024`).
   The name is checked against SEGGER's own device list (`JLinkExe` `ExpDevListXML`,
   read once per plugin process) before any Commander session starts, because an
   unknown name makes `JLinkExe` open a modal device picker even with `-NoGui 1`.
   Matching ignores case and accepts SEGGER's aliases (`EFR32MG21A020F1024IM32` →
   `EFR32MG21AxxxF1024`), an ordering code where SEGGER writes `xxx`, or a unique
   prefix of at least 6 characters; an unknown or ambiguous name fails with
   `INVALID_ARGUMENT` and no session is started. Every script also begins with
   `exec DisableAutoUpdateFW`, `exec SuppressInfoUpdateFW` and
   `exec HideDeviceSelection = 1`; `SetBatchMode` is not used (it answers dialogs with
   their default, which for an "unsecure?" prompt is a mass erase).
4. hwlab does not want the firmware of a probe updated, but SEGGER's software may do
   it when it opens the probe. A plain memory read once started such an update without
   asking; the probe was in its boot loader. So:
   * J-Link software older than V7.82c is refused: it cannot take a command like
     `DisableAutoUpdateFW` before it opens the probe (release notes of V7.82c).
     `HWLAB_JLINK_ALLOW_PROBE_FIRMWARE_UPDATE=1` in the environment of hwlab accepts it,
     and with it that the firmware of the probe may be updated.
   * A probe that may be in its boot loader (`1366:0101`, one vendor interface, no serial
     port) is first asked for its firmware name over USB, because older J-Links use the
     same id. If it is the boot loader or gives no answer, `JLinkExe` is not started, with
     the variable set too. Unplug the probe, power it off, and plug it in again without
     holding its IF BOOT/RESET button.

```yaml
devices:
  fw:  { plugin: jlink, requires: [RTT], target: NRF52840_XXAA }   # rtt_port: 19021
  ppk: { plugin: ppk2, mode: ampere }
  air: { plugin: nrf802154, channel: 15 }
```

Other keys: `interface`, `speed_khz`, `rtt_host`, `rtt_port`, `rtt_launch`
(`false` attaches to an RTT server you already run), `rtt_connect_timeout_ms`,
`rtt_address` (RTT control block address, e.g. from the firmware map file; sent
as `exec SetRTTAddr`. The J-Link software's own block search did not find a
block in RAM on the DK, an explicit address did), `reset: true` (resets the
target and lets it run in its own Commander session just before RTT attaches;
a dangerous key, so the capture needs `--yes` / MCP `confirm: true`; the RTT stream
gets `reset=run`, `reset_start_ns`, `reset_end_ns`; boot output waits in the
target's RTT buffer until RTT attaches; a target still halted afterwards fails
the start). A string `reset` (`run`/`halt`/`none`) is the flash methods' argument
and does not reset at capture start.
Halt, reset, register reads, memory writes and flashing need `--yes`.
RTT lines are stamped on host receive, so their clock bound is `[0, +inf)`.
`rtt: false` makes the device call-only: no long-running Commander session.

**Several probes.** The device id is the probe's serial number
(`hwlab devices` lists every probe with model, nickname and `usb_device`); the
USB bus/device numbers change on replug, the serial does not. With more than
one probe attached a `device:` is required, and every Commander call passes
`-USB <serial>`; the plugin refuses an answer whose `S/N:` is another probe.
Results of `connect`, `halt`, `resume`, `reset`, `read_registers` and `read`
carry `probe_serial` and `target`, and the session stores both. Names are not a
selector when two probes share a model.
SEGGER's DLL lets other processes share only one probe that a long-running
session holds, so with two probes run RTT on one and set `rtt: false` on the
other (`examples/jlink-multiprobe.yaml`). Each Commander call is its own
session and the target runs again when it ends, so `halt` is confirmed with
`IsHalted` inside the same call. `read_registers` first asks for the CPU state;
a running core is halted (`h`, confirmed), read and resumed (`g`) in one
session, a halted one is read and left halted. The result has `was_halted`,
`halted` (state after the call) and `resumed`. `resume` reports `was_halted`;
on a core that was already running it succeeds with a note.
`MemoryAccess.read` returns hex inline; `path=<new file>` (`overwrite=true`
replaces) writes the bytes there instead and returns `path` and `sha256`, plus
the hex when at most 4096 bytes.
udev (used for the SAM-ICE, whose node was root-only; adjust `OWNER`):
`SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="1366", OWNER="alexx", MODE="0600"`,
then replug the probe.

**Errors.** A target that does not answer SWD (unpowered, not wired, wrong
interface) fails with `SWD_NO_ACK` and a VTref/wiring hint; the probe stays
usable and the plugin keeps running (it used to be reported as `DEVICE_GONE`
"plugin process crashed"). A probe that disappeared is `DEVICE_GONE` without the
crash wording, an unknown device name `INVALID_ARGUMENT`, a Commander session
over its time limit `TIMEOUT` (only the spawned `JLinkExe` is killed).

**Flash (`FlashProgramming`).** Same methods and safety rules as `stlink`:

| Method | Gate | What it does |
|---|---|---|
| `info` | safe | canonical SEGGER name, flash banks from SEGGER's list, main bank (first bank of at least 4 KiB), sector size; no probe access |
| `read` | safe | `savebin` with the core halted (`h`, confirmed by `IsHalted`) and resumed (`g`) afterwards if it was running; `halt=false` reads it running. At most 4096 bytes inline as hex, more needs `path` (a new file; `overwrite=true` replaces) |
| `verify` | safe | compares flash with a `.bin` (`address`, default the flash base) or Intel `.hex`; `VERIFY_FAILED` names the first differing address |
| `backup` | `--yes` | reads the whole main bank twice in one halted session, requires identical SHA-256 (else `VERIFY_FAILED`) and writes `jlink-flash-<device>-<chip id>-<sha12>-<key12>.bin` (mode 0600) plus a `.json` manifest (format `hwlab-jlink-flash-backup/1`, chip id, both reads' SHA-256, elapsed time), never over an existing one, to `dir` (default `$HWLAB_HOME/artifacts/jlink-flash`) |
| `erase` | `--yes`, `allow_flash`+`allow_erase`, token `erase-flash-region` (`mode=region`, sector aligned) or `erase-entire-chip` (`mode=chip` or a region that is the whole bank, also `allow_chip_erase`), `backup=` | erases sectors, reads them back as 0xFF |
| `program` | `--yes`, `allow_flash` (+`allow_erase` when a bit must go 0→1), token `program-flash`, `backup=` | `.bin` (with `address`) or Intel `.hex`; reads the covering sectors, merges the image, writes only changed sectors with `loadbin` (bytes outside the image are preserved) and reads them all back (`VERIFY_FAILED` on mismatch) |
| `restore` | `--yes`, `allow_flash`+`allow_erase`, token `restore-flash` | `path=<backup .bin>` whose manifest names this chip, device, base and size (another chip, or one without a readable id: see [Backups](#backups-belong-to-one-chip)); writes differing sectors, then the whole-bank SHA-256 must equal the backup |

`allow_*` count only in the device configuration (`--config allow_flash=true`,
MCP `target_op` `"config": {"allow_flash": true}` with `confirm: true`),
never in call arguments, and the plugin declares them dangerous. The
`PERMISSION_DENIED` message names the missing key, how to set it, and says so
when the key was passed as a call argument instead. Over MCP the image, backup
and other file arguments must be inside `$HWLAB_HOME/artifacts` (relative paths
resolve under `artifacts/mcp/`); copy the file there first (`PATH_DENIED`
otherwise). These checks are not bypassable. `backup=` must be
a backup made by `FlashProgramming.backup` (manifest checked) whose affected sectors
still equal the flash or are blank; a stale backup is `PRECONDITION_FAILED`.
The flash geometry for erase/program/restore comes from SEGGER's list and the
device configuration only (`flash_base`, `flash_size`, `flash_sector_bytes`); call
arguments may only repeat it. Built-in sector sizes: EFR32 series 2 8 KiB, series 1
2 KiB, nRF52/53/91 4 KiB, nRF51 1 KiB; for other targets set `flash_sector_bytes`.
After a write the core runs (`reset=run`, default; `run=false` or `reset=halt` leaves
it halted; J-Link's flash loader resets the core before it writes, so with `reset=none`
it starts anew when it ran before, and else stays halted), but only when the read-back
matched: from
the first read on it is held halted over all Commander sessions
(`exec SetRestartOnClose = 0`), so the firmware neither changes the flash under the
plan nor starts from a bad write. After a failed write it stays halted until a reset, a
power cycle or the next J-Link session. Should the core run in between all the same,
the lost change is reported. Limitations: the gate read and the write
are separate Commander sessions; chip erase is a range erase of the main bank, not
SEGGER's chip erase; `.srec`/`.elf` are not accepted; hwlab never requests an
unsecure, but SEGGER's software decides on its own what happens when it connects to a
locked part (older versions mass-erased it), so do not point it at locked chips
whose contents matter.

```sh
hwlab target flash info   --plugin jlink --device <serial> --config target=EFR32MG21AXXXF1024
hwlab target flash backup --plugin jlink --device <serial> --config target=EFR32MG21AXXXF1024 --yes
hwlab target flash program --plugin jlink --device <serial> --yes --token program-flash \
  --config target=EFR32MG21AXXXF1024 --config allow_flash=true --config allow_erase=true \
  --path fw.hex --arg backup=<backup .bin>
```

**PHY6222/PHY6252 flash (`flash_loader: phy62xx-rom`).** SEGGER's PHY6222
flash loader erased the whole flash of a PB-03F (PHY6252) when asked for one
range, and its verify read from the cache. With `flash_loader: phy62xx-rom`,
`FlashProgramming.program` instead calls the chip's boot ROM
(`spif_erase_sector`, `spif_write`) over SWD with target `Cortex-M0`. Each
session resets the chip, stops the ROM by a hardware breakpoint just after it
has set up the flash controller (before any application runs), and erases and
writes 16 sectors. The flash is then read back with the cache bypassed and
compared. It needs `allow_flash` in the device configuration, `confirm=program-flash`
and `backup: <file.bin>`: a new path gets a double read of the whole flash (same
manifest as `FlashProgramming.backup`), an existing backup must still match the
sectors that will be written. The ROM refuses flash
below 0x2000; blank image sectors there are skipped. The ROM bytes it calls are
fingerprinted, so another ROM revision is refused. Validated by restoring the
factory AT firmware of a PB-03F (512 KiB flash, JEDEC 1340C4): 256 KiB in about
19 s, verified, AT V1.3.0 answers afterwards. There is no `restore` for this
loader: `program` the backup file at `address=0x0` with
`--arg confirm_clone=clone-addresses-and-keys` and a new path in `backup=`.

```sh
hwlab target flash program --plugin jlink --device <serial> --yes --token program-flash \
  --config target=Cortex-M0 --config allow_flash=true \
  --path fw.bin --arg address=0x0 --arg flash_loader=phy62xx-rom --arg backup=before.bin
```

**Status:** validated on a real J-Link OB (nRF52840 DK) and a SAM-ICE
(EFR32MG1P), non-destructive operations only. The flash methods ran on an
EFR32MG24 (BRD4187A in a WSTK, Commander V9.24a): backup, `program`, `erase` of a
region and `restore` with every `reset` mode, the flash then equal to the backup.
`mode=chip` and a failed write only ran against a simulated Commander. Mind the
storage of the firmware when you pick a free page: one wiped all of its storage
when it found foreign data there. See the ADR and
`docs/notes/phase17-jlink-multiprobe-results.md`. SEGGER's license forbids redistribution, so
download the pack from segger.com; on Linux install its `99-jlink.rules`.

## J-Link native (`jlink-native`)

Plugin `jlinknative`: pure Go (Linux usbfs or macOS IOKit, no libusb, no CGO,
no SEGGER software). It is a **separate, explicitly selected** backend; there is no
fallback in either direction between it and `jlink-segger` (plugin `jlink`).

* Device id `jlink-native:<serial>`; the USB serial is the only identity, bus
  and device numbers change on replug.
* Linux: the probe needs read/write access to its USB node (VID 1366). Example udev
  rule (adjust `OWNER`): `SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="1366", OWNER="alexx", MODE="0600"`.
  `hwlab doctor` reports node access and warns if the probe is in bootloader
  mode (`1366:0101`, needs a physical replug).
* Provides: probe info, VTref, SWD (clock 100 kHz-8 MHz tested; 12 MHz refused by the tested target),
  generic Cortex-M debug (`internal/cortexm`), target-memory RTT (`internal/rtt`),
  JTAG chain scan (untested on hardware). Flash programming is **not** offered;
  use the target-family layers.
* Differences from `jlink-segger`: no device database, no flash loaders, no
  SWO, single-step is slower (about 6 ms vs under 1 ms); connect and small
  reads are faster (no process spawn).
* Verified: EFR32MG1P through a SAM-ICE class probe (`J-Link V9`). Not run: nRF52840, two probes at once.
  macOS: see [Native USB probes on macOS](#native-usb-probes-on-macos).
  Per-capability status: [support matrix](support-matrix.md).

Hardware tests: `HWLAB_JLINKNATIVE_HW=1 HWLAB_JLINKNATIVE_SERIAL=<serial> go test -tags=hardware ./plugins/jlinknative/`
(skips without a probe; destructive-adjacent steps use a scratch SRAM address, `HWLAB_JLINKNATIVE_SCRATCH`).

## TI CC-Debugger (CC253x/CC254x/CC111x)

The primary backend is a native pure-Go USB implementation (Linux usbfs, no cgo,
no libusb; [ADR 0018](adr/0018-native-ccdebugger.md)). The open-source `cc-tool`
is an optional fallback (and cross-check); only a direct target `reset` still
requires it. `hwlab doctor` reports the native backend and cc-tool separately.
hwlab never bundles it.

1. Add a udev rule (or group access) for `0451:16a2` (CC Debugger) or `11a0:eb20`
   (SmartRF04DD) so the `/dev/bus/usb` node is user-accessible. Install `cc-tool` only if you need the fallback operations
   (`HWLAB_CC_TOOL` overrides the location). The native backend needs interface 0
   free; a cc-tool operation drops the native debug session first.
2. Native capabilities: `DebugProbe` (attach, status, reset_halt, halt, resume,
   step, read_registers, read_sfr, set_breakpoint, wait_halted, enable_dma) and
   `MemoryAccess` (xdata/code/flash read, xdata write) and native `FlashProgramming`
   (chip_info, read_lock, read_ieee, read_info_page, verify, erase, erase_pages,
   program, write_config). No RTT.
3. Everything that touches the target is off by default. Choose
   `access: adapter-only | existing-debug-session | reset-debug-session` and grant
   `allow_cpu_control`, `allow_target_reset`, `allow_memory_access`,
   `allow_memory_write`, `allow_breakpoints`, `allow_dma_enable` individually.
4. Record read-only identification, or a reset-attach read session:

```sh
hwlab run examples/ccdebugger-info.yaml            # cc-tool identification
hwlab run --yes examples/ccdebugger-native.yaml    # native reset-attach, reads, resume
```

Generic commands work through the same service (CLI and MCP `target_op`):

```sh
hwlab run --yes examples/ccdebugger-identify.yaml   # read-only identify/lock/IEEE/info page
hwlab target identify --attach --post DebugProbe.enable_dma --post DebugProbe.resume --yes
```

Native erase/program/config write need `--yes`, a confirmation token and the
`allow_flash_erase` / `allow_flash_program` / `allow_chip_erase` /
`allow_config_write` tiers; the default `preserve-device-config` mode never
touches the lock page. An image that sets the debug lock needs
`confirm_lock=lock-debug-interface`, with cc-tool too. `program` erases whole pages: what the image does not
cover there (gaps in a HEX file, the rest of the last page) is read before the
erase and written back, except with `chip_erase`. They are simulator-tested only. A full native flash read
takes ~3 min (64 B per round trip; cc-tool ~26 s in fast mode); CRC verify of a
full image takes ~3.4 s. Opt-in hardware tests:
`HWLAB_CC_NATIVE_RESET=1 HWLAB_CC_NATIVE_DEBUG=1 go test -tags hardware ./plugins/ccdebugger/native`.
The native CC-Debugger backend has its own usbfs code and is Linux only; on
macOS use the cc-tool fallback (the other native probes do run on macOS, see
[Native USB probes on macOS](#native-usb-probes-on-macos)).

## Saleae Logic 2

1. Install Saleae Logic 2 and start it with the automation server:
   `Logic --automation` (or enable it in Preferences > Automation). Default
   endpoint `127.0.0.1:10430`; override with `HWLAB_SALEAE_ADDR`.
2. Logic 2 and hwlab must see the same filesystem: Logic 2 writes the `.sal`
   and CSV exports into the session's artifact directory.
3. `hwlab devices` lists each attached analyzer; `hwlab invoke saleae
   DigitalCapture.app_info` reports the Logic 2 and API versions.
   `HWLAB_SALEAE_SIMULATION=1` also lists Logic 2's simulation devices.
4. Sample rates must be given explicitly (they depend on the model and on the
   enabled channels). See `examples/saleae-spi.yaml`.
5. Logic 2 delivers data only after the capture ends (no live stream); events
   appear on the timeline when the run stops.

## Generic serial (UART)

The `uart` plugin is a transport (`SerialTransport` + `TimedCapture`), not a
protocol: Modbus RTU, AT, NMEA and bootloader analyzers sit on top of it and
never open ports themselves.

- `hwlab devices` lists every port as `uart/<basename>` (`ttyACM0`, `ttyUSB0`,
  `cu.usbmodem…`). Ports the OS does not enumerate (pty, `socat`, rfcomm) can
  be offered with `HWLAB_UART_EXTRA_PORTS=name=/dev/pts/5`. The `path` config key
  only confirms the port of the selected device (a `/dev/serial/by-id` link
  works too); the port of another device is refused.
- Config: `baud`, `data_bits` 5-8, `parity` none/even/odd/mark/space,
  `stop_bits` 1/1.5/2, `flow_control` none/rtscts/xonxoff (Linux/macOS),
  `lines: true` for one log event per text line, `idle_gap_ms`,
  `max_chunk_bytes`, `max_chunk_ms`. `dtr`/`rts` initial levels are dangerous
  config keys (they reset many boards). **Opening a port can reset a board by
  itself, also for `read`:** Linux and macOS raise DTR and RTS while they open
  it, before hwlab can set them, and boards that wire these lines to reset or
  boot pins react to that. Software cannot prevent it. Keep the port open over
  several calls (a capture, an experiment), or use a board without these lines.
- Methods: `read`, `status`, `configure`, `flush` are safe; `write` and
  `set_lines` need `--yes`. `read` returns `text` (quoted) for the first
  `text_max` bytes (default 65536, at most 1 MiB; `text_truncated: true` and a
  note when cut) and `hex` up to 256 bytes; `max_bytes` defaults to 256.
- Timestamps are when the host read returned; USB-serial latency (e.g. 16 ms
  FTDI default) is not measured, and no precision is claimed.
- The serial port is exclusive: close other terminals first. On Linux you need
  the `dialout` group.
- Example: `examples/uart-nrf52840-dk.yaml`. For real RX, jumper the DK's
  P0.06 (TX) to P0.08 (RX) and run
  `HWLAB_UART_LOOPBACK=1 go test -tags=hardware ./plugins/uart/ -run Hardware -v`.

## CAN / CAN-FD

The `can` plugin is a transport (`CANTransport` + `PacketCapture` +
`TimedCapture`); ISO-TP, UDS, J1939 and CANopen will be decoders over its frames.
See [ADR 0019](adr/0019-generic-can.md). **No CAN hardware has been tried:** only
the synthetic virtual bus and a socketpair-based test of the socket layer.

- `hwlab devices` lists SocketCAN interfaces as `can/<name>` (`can0`, `vcan0`).
  `HWLAB_CAN_VIRTUAL=1` adds the in-process `virtual-can0`, whose frames are
  synthetic. Linux only.
- hwlab never changes the interface. Bring it up first:
  `sudo ip link set can0 up type can bitrate 500000` (FD: add `dbitrate 2000000 fd on`).
  Set `fd: true` only on an FD-capable interface (MTU 72).
- Config: `fd` (default: the interface's capability), `own` (default true:
  record frames this host sends), `error_frames`, `filters` (candump `id:mask`,
  `id~mask`, or a bare id).
- Methods: `status`, `recv` (max 256 frames), `inject` (virtual bus only) are
  safe; `send` transmits onto the bus and needs `--yes`.
- Captures produce `can` packet events (`attr.id`, `attr.dir`, `attr.kind`,
  `attr.dlc`, `attr.payload`) and `can-<iface>.pcapng` (link type 227) that
  Wireshark opens directly.
- Example: `examples/can-virtual.yaml`. First real test: a `vcan0` on a host with
  the `vcan` module, then `cansend vcan0 123#DEADBEEF`.

## SCPI instruments (oscilloscopes)

The `scpi` plugin offers raw SCPI (`SCPI`) on any instrument and scope
semantics (`Oscilloscope`) for the Rigol DS1000Z, Siglent SDS1000X-E and
Tektronix DPO2000B/DPO2024B profiles. See [ADR 0020](adr/0020-generic-scpi.md).
The DPO2024B profile is **real-hardware-partial**: phase 0 checked the command
set, and phase 6 validated single- and multi-channel capture (CH1-CH4) with
trigger none and single, full 1.25 Mpoint waveforms for CH1-CH3 and 1 Mpoint
waveforms for CH1-CH4, CSV, plot, screenshot and immediate measurements on one
DPO2024B v1.56 ([phase 6](notes/scpi-dpo2024b-results.md)). Other
DPO2000B models/options and deep memory remain unverified. `waveform_bits=16`
works in sample mode but the low byte is zero; in average mode `SINGULAR_YT`
carries real sub-LSB resolution, while the 8-bit average transfer pads the
last 20% of the record. Rigol and Siglent remain unvalidated end to end.

- `export HWLAB_SCPI_HOSTS="scope=tcp://192.168.1.50,psu=serial:/dev/ttyUSB1@9600"`
  (TCP defaults to port 5025, serial to 9600 baud); `/dev/usbtmc*` are listed
  automatically. `HWLAB_SCPI_FAKE=rigol|siglent|tektronix` adds the synthetic
  `fake-<profile>`. `hwlab devices` shows them as `scpi/<name>`.
- Device config: `timeout_ms`, `profile` (`rigol`, `siglent`, `tektronix`,
  `generic`; default detected from `*IDN?`), `channel_count`, `waveform_bits`
  (`8` or `16`; Tektronix only, default 8, other profiles reject it). Capture config: `channels`, `trigger` (`none` reads the
  instrument's current memory, `single` arms and waits), `trigger_timeout_s`,
  `waveform`, `screenshot`. `trigger: single` needs `--yes` on a real
  instrument, like `Oscilloscope.acquire`; an acquisition that was cancelled or
  saw no trigger is stopped, and one that was running before runs on. Tektronix screenshots use `HARDCopy STARt` and need
  no USB drive. USBTMC reads are capped at 4000 bytes with an exclusive
  `flock`; a 0.5 ms gap follows each full chunk read
  (`HWLAB_USBTMC_CHUNK_GAP_MS` in milliseconds overrides it; `0` disables),
  and read/write errors trigger `ABORT_BULK_IN` + `CLEAR` recovery. Capture can also set the acquisition mode: `acquire_mode`
  (`sample` or `average`; omitted leaves the instrument alone) and
  `average_count` (2..512, a power of two; 16 when omitted in average mode).
  The mode and count are restored after the capture.
- `query`, `query_binary` and all reads are safe and refuse anything that is not
  a query. `command`, `configure_channel`, `set_timebase`, `set_trigger` and
  `acquire` change the instrument and need `--yes`.
- A capture writes `waveform-chN.csv`, optional `screenshot.*`, and one
  separate analog stream per channel with stream ID `analog-chN`
  (`analog-ch1`, `analog-ch2`, ...; channels are never merged into one
  stream). The events plot like any other analog stream. The `waveform` method
  returns statistics and an envelope only; full data lives in artifacts.
- Example: `examples/scpi-fake.yaml`.

## CMSIS-DAP probes

The `cmsisdap` plugin drives a CMSIS-DAP probe over SWD with a pure-Go stack
(no libusb, no CGO, no OpenOCD/probe-rs/Python) and exposes `DebugProbe` and
`MemoryAccess` (plus CC23xx `FlashProgramming` and target-memory RTT). Layers: `internal/usb` -> `plugins/cmsisdap/dap` ->
`internal/adiv5` -> `internal/cortexm` (shared with ST-Link). See
[ADR 0021](adr/0021-cmsis-dap.md) and [phase 22 results](notes/phase22-cmsisdap-results.md).

**Validated:** one BL702-DAPLink (`d6e7:3507`, CherryUSB, v2 bulk) with **no target
attached**: discovery, DAP_Info, capabilities, packet limits, connect/disconnect
(SWD and JTAG), clock commands, read-only pins, empty-chain JTAG scan, CDC
coexistence, BUSY, 25 open/close rounds, two physical unplug/replug cycles.
**Not validated:** every target operation (identify, halt/resume, registers,
memory, step, breakpoint, watchpoint, reset) and CMSIS-DAP v1 HID.

- Linux: probes are found through sysfs by their "CMSIS-DAP" interface
  string; v2 (bulk) is used when present, otherwise v1 (HID, via hidraw).
  macOS: the same interface-string rule on the IORegistry; v2 (bulk) only,
  v1 (HID) probes are listed with a warning and cannot be opened. Untested on
  macOS hardware. Only
  the DAP interface is claimed; a composite probe's CDC ACM interfaces keep their
  kernel driver and `/dev/ttyACM*` stays usable.
- Device id: `cmsisdap/<vid>:<pid>:<usb serial>`. Never the bus/device number
  (it changed on every replug). The BL702-DAPLink reports the placeholder serial
  `012345ABCDEF`, so two such boards cannot be told apart.
- Non-root access needs a udev rule for the probe, for example:
  `SUBSYSTEM=="usb", ATTRS{idVendor}=="d6e7", ATTRS{idProduct}=="3507", MODE="0660", GROUP="hwlab"`
  and for v1 probes `KERNEL=="hidraw*", ATTRS{idVendor}=="0d28", MODE="0660", TAG+="uaccess"`.
- Probe-level methods: `info` (DAP_Info, capabilities, packet limits), `pins`
  (read-only), `clock_probe` (accepted rates plus host-side timing; the firmware
  approximates, no precision is claimed), `jtag_scan` (TAP enumeration only),
  `ap_scan`, `dap_reset`.
- Firmware quirks seen: an undefined command gets no reply (timeout);
  `DAP_Delay(0)` wedges the BL702-DAPLink until a physical replug (hwlab never
  sends it); a fresh opener may find stale replies, which are drained on open.
- `HWLAB_CMSISDAP_SIM=1` adds `cmsisdap/sim-cmsisdap`, a SYNTHETIC probe and
  Cortex-M4 used by CI and the synthetic fixture.
- Device config: `clock_hz` (default 1 MHz), `ap` (default 0), `timeout_ms`.
- Reads (`info`, `pins`, `connect`, `status`, `MemoryAccess.read`) are safe. Halt,
  resume, step, reset, register access and memory writes need `--yes`.
- RTT (target memory, `internal/rtt`; **simulator-tested only, not yet verified
  on hardware**): `DebugProbe.rtt_info` (safe), `DebugProbe.rtt_write` (`--yes`)
  and an RTT capture (stream `rtt`, source `cmsisdap-rtt`). Keys: `rtt_address`,
  `rtt_search_start` / `rtt_search_size` (default `0x20000000` + 32 KiB),
  `rtt_channel`, and for the capture `rtt_wait_ms`, `rtt_poll_min_ms`,
  `rtt_poll_max_ms`; `stream: rtt` is accepted and optional (it is the only
  stream). On a CC23xx each access leaves SACI like `MemoryAccess.read`. Because
  the probe now advertises `LiveRawStream`, a debug-only device in `hwlab run`
  needs `control: true`. Same rules as [xds110 RTT](xds110.md#rtt-target-memory).
- Not implemented: flash outside CC23xx (belongs to target-specific layers), SWO,
  UART/COM port, JTAG core debugging.
- Wiring a target to the BL702-DAPLink (3.3 V logic only, common GND):
  SWD: SWDIO = GPIO2, SWCLK = GPIO15, nRESET = GPIO24.
  JTAG: TDI = GPIO0, TDO = GPIO1, TMS = GPIO2, TCK = GPIO15.
- Examples: `examples/cmsisdap-bl702-probe.yaml` (real, no target needed),
  `examples/cmsisdap-sim.yaml` (synthetic).
- Hardware tests (opt in): `HWLAB_CMSISDAP_HW=1 go test -tags hardware -count=1 -v ./plugins/cmsisdap/...`;
  unplug (needs a person): `HWLAB_CMSISDAP_UNPLUG=1 -run HWPluginUnplugReplug`.
  Never set `HWLAB_CMSISDAP_WEDGE=1` casually: it deliberately wedges the firmware.

## Backups belong to one chip

`target flash backup` reads everything twice and stores it under a name made of
the chip's identity and a digest of all regions; nothing is ever overwritten
([ADR 0051](adr/0051-backups-belong-to-one-chip.md)). Take the path from the
result, not from the pattern of the name.

`target flash restore` puts a backup back into the chip it was read from. A
backup of another chip is refused. With `stlink`, `stm32dfu`, `jlink`,
`espusbjtag` and CC23xx a deliberate clone within the same MCU family and flash
size is possible; the board then has the other one's addresses, network keys
and counters, so never run both. hwlab first takes a backup of the connected
board; its path is in the result (`receiver_backup`) and in any error:

```sh
hwlab target flash restore --plugin stlink --device <serial> --yes --path OTHER.bin --token restore-flash \
    --config allow_flash=true --config allow_erase=true --arg confirm_clone=clone-addresses-and-keys
```

The same argument restores a backup made by an earlier hwlab that does not say
which chip it is of, and one of a part without a unique id that hwlab can read;
the latter also with `tibsl`, `esprom`, `jn516x` and `xds110` over cJTAG. As
`backup=` of `program` and `erase` such backups work as long as they equal the
flash.

`program` refuses a backup as the image (a `.bin` with its `.json` next to it)
and points to `restore`. A `.bin` copied without its `.json` is an ordinary
image: that is how a stock dump of one board goes onto a sacrificial Telink
board, where `restore` refuses the backup of another one.

With `jlink` the check and the write are two sessions of J-Link Commander, which
cannot stop on a wrong chip: a board swapped in between is noticed only after
the write. When cloning, both images are kept and the error names them.

**CC23xx.** The die id is only readable after a reset into SACI, so a backup
restarts the application. The CCFG belongs to the backup: writing one that
the device does not hold needs `allow_ccfg_write`, and `security_ack` too when
it changes debug access, boot vectors or erase permissions, or when the device
has none to compare with. After a chip erase that is always the case:

```sh
hwlab target flash restore --plugin xds110 --device <serial> --path BACKUP.bin --token restore-flash \
    --config allow_flash=true --config allow_erase=true --config allow_chip_erase=true \
    --config allow_ccfg_write=true --arg security_ack=accept-ccfg-security-change --yes
```

## TI XDS110 probes

TI CC13xx/CC26xx (no SWD) are reached over two-pin cJTAG with `interface=cjtag`
(device config or per call): the probe activates OScan1, the TI ICEPick routes
the CPU DAP into the chain and the usual Cortex-M methods, `DebugProbe.chip_info`,
`icepick_info` and `FlashProgramming` (CC13x2/CC26x2, tibsl's tokens and CCFG
rules plus the device permissions `allow_flash`/`allow_erase`/`allow_ccfg_write`)
work over it; a chip whose CCFG closes the DAP is reported as `debug_locked`, and
`cc26xx_chip_erase` (`allow_chip_erase`, `confirm=icepick-chip-erase`) erases it
through the ICEPick. Wiring for a board with a 5-pin 3V3/GND/TMS/TCK/RESET header
(SONOFF ZBDongle-P) from the XDS110 10-pin Cortex header: 1 VTref -> 3V3,
2 TMS -> TMS, 4 TCK -> TCK, 10 nRESET -> RESET, 3/5/9 -> GND. A four-pin
`jtag_scan` on such a board reads TDO "stuck low" (TDO is not wired), which is
expected. Details: [xds110.md](xds110.md#cc13xxcc26xx-over-two-pin-cjtag-interfacecjtag).

```
hwlab invoke xds110/0451:bef3:<serial> DebugProbe.icepick_info -a interface=cjtag
hwlab target identify --plugin xds110 --device <serial> --config interface=cjtag
hwlab invoke --yes xds110/0451:bef3:<serial> FlashProgramming.backup -a interface=cjtag -a clock_hz=4000000
```

The `xds110` plugin drives the XDS110 vendor interface natively (see [xds110.md](xds110.md)): device id `xds110/<vid>:<pid>:<usb serial>`, only the debug interface is claimed, CDC and HID interfaces keep their drivers. Target-memory RTT (`rtt_info`, `rtt_write`, RTT capture with `stream: rtt`) is simulator-tested only, see [xds110.md](xds110.md#rtt-target-memory). udev: `SUBSYSTEM=="usb", ATTRS{idVendor}=="0451", ATTRS{idProduct}=="bef3", MODE="0660", GROUP="hwlab"`. The same probe is also listed by the `cmsisdap` plugin through its HID interface; the two use different interfaces and can be open together. Hardware tests (opt in): `HWLAB_XDS110_HW=1 go test -tags hardware -count=1 -v ./plugins/xds110/`; unplug (needs a person): `HWLAB_XDS110_UNPLUG=1 -run HWUnplugReplug`.

## Telink SWire programmer

The `telink` plugin drives a USB-serial SWire programmer (TlsrPgm-style, 230400
baud) and a TLSR8258 target with a pure-Go stack and exposes `DebugProbe`,
`MemoryAccess` and `FlashProgramming`. See
[ADR 0023](adr/0023-telink-swire.md). **No real programmer or chip has been tried.**

- Ports are never scanned. List the programmer explicitly:
  `HWLAB_TELINK_PORTS=pgm=/dev/ttyUSB0[@baud]` gives `telink/pgm`.
- `HWLAB_TELINK_SIM=1` adds `telink/sim-telink`, a SYNTHETIC programmer and
  target used by CI and the fixture.
- Device config: `baud`, `swdiv`, `timeout_ms`, `layout` (`tb04-512k`, `tb04-512k-nofactory`,
  the read-only `ts011f-tuya-1m`, or `scratch-512k`/`scratch-1m` for a
  sacrificial board: nothing is protected there, only the backup gate remains,
  and an `erase` of the whole flash needs `confirm=erase-entire-chip`).
- `info`, `connect`, `status`, `read_registers`, memory read, flash read and
  verify are safe. `connect` never touches the target. `attach` pulses RST;
  halt, resume, step, reset, breakpoints, memory write, flash erase and program
  need `--yes`.
- Flash safety: the factory EUI-64 (0x76000) and config/calibration (0x77000)
  sectors can never be erased or overwritten (except with a `scratch-*` layout);
  the journals (0x70000-0x76000)
  need `allow_journals`; chip erase does not exist. Programming verifies by
  read-back.
- Not implemented: WAIT_RESP, SWS_PRINTF, FIFO, analog registers, OTP, baud
  switching.
- Example: `examples/telink-sim.yaml`.

## PicoScope

The `picoscope` plugin is the contract for block-mode PicoScope acquisition
(see [ADR 0024](adr/0024-picoscope.md)). **This build has no PicoSDK driver and
no PicoScope has ever been connected to it.** The only backend is a SYNTHETIC
scope.

- `HWLAB_PICOSCOPE_FAKE=1` adds `picoscope/fake-ps`: channels A-D, 8/12 bit,
  generated signals (A 1 kHz square, B 10 kHz sine, C 1.2 V DC, D 50 Hz
  +-15 V). Nothing else is listed.
- Capture and device settings are flat keys: `channels`, `range_v`,
  `offset_v`, `coupling`, `resolution_bits`, `sample_rate_hz`, `samples`,
  `pre_trigger`, `trigger_source` (a channel or `none`), `trigger_level_v`,
  `trigger_slope`, `trigger_timeout_s`, `trigger_auto`. A requested rate is
  rounded to the instrument's grid and the result reports the achieved rate.
- Block mode only: one acquisition per capture. Streaming and rapid-block are
  not implemented. Waveforms reach the session as analog events plus a
  `waveform.csv` artifact, never through an RPC result.
- Measure a recorded channel, live or replayed:
  `hwlab waveform measure latest --channel A` (MCP `waveform_measure`).
- Example: `examples/picoscope-fake.yaml`.

## USB packet capture

**Capture level: URB / host-controller observation, not a physical bus-level USB analyzer. Live usbmon: unverified.**

The `usbcap` plugin captures USB at URB level (see
[ADR 0025](adr/0025-usb-packet-capture.md)). **The live Linux usbmon backend has
never run on the development host** (it needs root or a readable
`/sys/kernel/debug/usb/usbmon`, plus `modprobe usbmon`). It is not a bus-level
analyzer: no SOF, tokens or handshakes.

- `HWLAB_USBCAP_SYNTH=1` adds `usbcap/synthetic` (a HID mouse, a mass-storage
  stick and a CDC serial port; SYNTHETIC).
- `HWLAB_USBCAP_SOURCES=name=/path,...` registers usbmon text captures or FIFOs
  (`cat /sys/kernel/debug/usb/usbmon/1u > mon.txt`) as offline sources.
- Live buses appear as `usbcap/usbmonN` only if the debugfs file is openable.
  The binary usbmon interface (`usbmonbin`, `/dev/usbmonN`) is read natively; it
  cannot copy the payload of some high-rate bulk endpoints (the XDS110
  EnergyTrace stream), so that payload was captured with a usbfs ioctl shim.
- Options: `speed` (replay factor for offline sources, refused for a live one) and `snaplen` (default
  256 bytes of payload, `0` = headers only; payloads can hold secrets).
- Analyse a recorded session, live or replayed:
  `hwlab usb analyze latest [--device 1:5] [--errors]` (MCP `usb_analyze`).
- Example: `examples/usbcap-synth.yaml`.

## Modbus devices

The `modbus` plugin is a Modbus master (RTU over the generic serial layer, and
TCP). See [ADR 0022](adr/0022-modbus.md). **No real Modbus device has been
tried.**

- `export HWLAB_MODBUS_HOSTS="meter=tcp://192.168.1.60:502,rs485=rtu:/dev/ttyUSB0@19200:8E1"`
  lists the slaves (RTU default 19200 8E1); nothing is scanned.
  `HWLAB_MODBUS_FAKE=1` adds the SYNTHETIC `fake-modbus`. `hwlab devices` shows
  them as `modbus/<name>`.
- Options: `unit` (default 1), `timeout_ms` (default 1000), `retries` (reads only).
- Reads are safe; every write and `raw` need `--yes`. A capture polls read-only
  (`polls:` in the device config).
- RS-485 adapters usually switch direction in hardware or the kernel driver;
  hwlab does not toggle RTS.
- To analyse a bus you only listen to, record it with the `uart` plugin and run
  `hwlab modbus decode SESSION --mode sniff`.
- Example: `examples/modbus-fake.yaml`.

## FTDI / MPSSE / JTAG (`ftdi`)

Native Go over Linux usbfs ([ADR 0028](adr/0028-native-ftdi-mpsse-jtag.md)): no
CGO, libusb, OpenOCD or Python. Generic MPSSE JTAG with a `sipeed-bl702`
profile (compatible emulator of FT2232D). Interface 0 (channel A) is JTAG,
interface 1 (channel B) stays a UART for the `uart` plugin.

* Permissions: usbfs needs access to the device node, for example
  `/etc/udev/rules.d/99-ftdi-mpsse.rules`:
  `SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="0403", ATTR{idProduct}=="6010", OWNER="<user>", MODE="0600"`,
  then `sudo udevadm control --reload && sudo udevadm trigger --subsystem-match=usb --action=add`.
  `hwlab doctor` shows whether access works.
* Only interface 0 is claimed; `ftdi_sio` is detached from it alone and re-bound
  on close. The UART on interface 1 stays usable.
* `hwlab invoke ftdi/<id> JTAGTransport.selftest`, `hwlab target jtag scan`,
  `hwlab target jtag identify`; `shift_ir`/`shift_dr` need `--yes`. Examples:
  `examples/ftdi-jtag-scan.yaml` (real), `examples/ftdi-jtag-sim.yaml`
  (SYNTHETIC; `HWLAB_FTDI_SIM=1|chain|empty`).
* Device options: `profile`, `interface`, `clock_hz`, `detach_kernel_driver`,
  `latency_ms`, `timeout_ms`.
* Only the transport is claimed: no memory, flash, halt or register access.
* Hardware test (read-only, no target writes):
  `HWLAB_FTDI_HW=1 go test -tags hardware -count=1 -v ./plugins/ftdi/ -run Hardware`.
* Status: see [phase 16 results](notes/phase16-ftdi-mpsse-jtag-results.md).

## Espressif USB Serial/JTAG (`espusbjtag`)

Native Go over Linux usbfs ([ADR 0029](adr/0029-espressif-usb-jtag-riscv-dm.md)):
no CGO, libusb, OpenOCD, ESP-IDF or Python. The device (`303a:1001`, the built-in USB of the
ESP32-C6, ESP32-H2, ESP32-C5 and ESP32-S3; other chips with the same peripheral are refused by the flash and reset paths) exposes CDC-ACM on interfaces 0/1 and a vendor JTAG
interface 2. Only interface 2 is claimed and no kernel driver is detached, so
`/dev/ttyACMx` stays with `cdc_acm` and keeps working through the `uart` plugin.

* Permissions: `/etc/udev/rules.d/99-esp-usb-jtag.rules`:
  `SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="303a", ATTR{idProduct}=="1001", OWNER="<user>", MODE="0600"`,
  then `sudo udevadm control --reload && sudo udevadm trigger --subsystem-match=usb --action=add`.
  `hwlab doctor` shows whether access works.
* Device id: `espusbjtag/303a:1001:<serial>` (the serial is the chip MAC with `:` as `_`).
* `hwlab target jtag scan`, `hwlab target identify`, `hwlab target memory read --arg address=0x40800000 --arg length=16`,
  `hwlab target halt|resume|registers --yes`. Reads of the peripheral window
  `0x60000000-0x6FFFFFFF` are refused unless `allow_peripheral=true` (reads there can have side effects).
  Examples: `examples/espusbjtag-c6.yaml` (real), `examples/espusbjtag-sim.yaml`
  (SYNTHETIC; `HWLAB_ESPJTAG_SIM=1`).
* Device options: `interface`, `clock_khz` (default 1000), `timeout_ms`, `hart`.
* `halt` leaves the hart halted with the debug module active until `resume`.
* Interfaces of `303a:1001`: IF0 CDC control and IF1 CDC data (both stay bound to `cdc_acm`, never
  claimed), IF2 vendor JTAG (bulk OUT 0x02, IN 0x83, claimed by the plugin only). Identity is the USB
  serial (the chip MAC); the bus/device number is never used and may change after a reset or replug.
* Debug (CLI `hwlab target ...`, MCP `target_op`, same service and policy): `step`, `breakpoint set|clear|list`,
  `memory write` (SRAM only, `allow_memory_write=true`), `reset --arg kind=hart|system|soc` (`allow_reset=true`;
  `system` and `soc` also need `--arg allow_usj_wedge=true`, see *Reset safety* below; `soc` also needs
  `confirm=reset-soc` and re-enumerates USB, after which the plugin rediscovers the device by
  serial, rebuilds TAP/DM and re-checks the identity), `harts` (hart 1 reports *unavailable* on the tested
  board; harts are described by what the debug module reports, never by an assumed role).
* Flash (ESP-specific, native SPI1 driver, [ADR 0030](adr/0030-esp32c6-flash-and-debug.md)): `hwlab target flash
  info|read|backup|erase|program|verify|restore`. Large data goes to artifacts (`--path`), never inline. Always
  take `backup` first (two identical reads, SHA-256, manifest). Destructive calls need `--yes`, the plugin token
  (`program-flash`, `restore-flash`, `erase-flash-region`, `erase-app-partition`, `erase-entire-chip`), the device
  options `allow_flash` / `allow_erase` (`allow_chip_erase` additionally for a whole-chip erase, also when it is asked for as a region) and a verified
  backup; the bootloader slot, partition table, data partitions (except otadata) and what no partition describes need
  `confirm_protected=modify-protected-region`, and without a valid table at 0x8000 so does the whole flash;
  raw data (no 0xE9 image magic) needs `raw=true`. An image that declares an appended SHA-256 must carry it and match
  it. A flash above 16 MiB, or one whose size is not identified, is refused for backup and modification: the driver
  sends 24-bit addresses. eFuses are
  never written. Backups are local files and must not be committed.
* Unplug: operations on a vanished device fail with `DEVICE_GONE` (bounded, about 8 s); the session recovers when
  the same serial reappears.
* Reset safety ([ADR 0044](adr/0044-usj-reset-guard.md)): the plugin always talks through the chip's own
  USB-Serial/JTAG, and a debug-module or system reset can restart the chip's USB controller without a USB
  disconnect. The host then keeps a stale enumeration and fails every transfer to it; on macOS an ESP32-C5 after
  `kind=soc` flooded the kernel with `pipe stalled`/`transaction error` messages, hung every USB tool (uhubctl
  included) and needed a physical replug. Therefore:
  * `reset kind=system` (the default kind) and `kind=soc` are refused with `USJ_RESET_REFUSED` unless the call passes
    `allow_usj_wedge=true` (per call, on top of `allow_reset` and `confirm=reset-soc`). `kind=hart` (the core only)
    is not refused.
  * `program`/`restore` default to `reset=none` (the hart stays halted, the result has `reset_note`); an explicit
    `reset=run|halt` is refused before anything is written unless `allow_usj_wedge=true` is passed.
  * Restart the chip instead with the USB-Serial/JTAG RTS/DTR chip reset, `hwlab target bsl reset --plugin esprom
    --device usj-<mac> --config allow_reset=true --yes` (no debug module; also leaves the ROM loader), a firmware
    watchdog or `esp_restart()`, `hwlab target usb-port power-cycle` where the hub really switches VBUS, or the
    RESET button / a replug.
  * Watchdog: a device that stays listed while 16 transfers over at least 2 s fail without any data coming back is
    closed and reported as `USB_WEDGED`; later calls and opens on the same enumeration fail at once without touching
    USB until the device re-enumerates (replug, hub power cycle) or the plugin restarts. If the kernel stops
    completing requests at all, no user-space check helps: replug.
* The JTAG IDCODE (`0x0000dc25` C6, `0x00010c25` H2, `0x00017c25` C5) is reported as observed evidence; generic code
  does not conclude the chip from it. The ESP32-S31's TAPs (`0x00020c25` HP core, `0x00003c25` LP core, from
  OpenOCD-esp32 `target/esp32s31.cfg`) get a `chip_hint` only: there is no S31 profile, so no register, memory or
  flash access through JTAG (its flash is reached through `esprom`).
* ESP32-C5: the chain has two TAPs with IDCODE `0x00017c25`, the LP core's nearest TDO and the HP core's next (as in
  OpenOCD-esp32 `target/esp32c5.cfg`). When every TAP shows the IDCODE of a profile with that many TAPs, the plugin
  addresses the profile's HP-core TAP (index 1) and keeps the other in BYPASS; `identify` reports `jtag_taps` and
  `jtag_tap_index`. The HP debug module has one hart and no hart-select bits, so any other `hart` is refused (hartsel is
  read back) instead of silently aliasing hart 0. The second-stage bootloader is at `0x2000` (the backup manifest
  reports `bootloader_offset`); it still lies inside the protected bootloader slot `0x0-0x8000`.
* Chip profiles (flash, watchdog quiesce, SoC reset, SRAM write bounds): a profile is selected only when the JTAG
  IDCODE and the ROM word at `0x40001000` both match it (ESP32-C6 `0x0000dc25`/`0x2CE0806F`; ESP32-H2
  `0x00010c25`/`0x97E30068`, the word observed on a v1.x H2 since esptool uses no magic value for the H2; ESP32-C5
  `0x00017c25`/`0x5FD1406F`, observed on a v1.0 C5 for the same reason). Unknown or
  conflicting evidence is refused before the hart is halted or any register is written. `program` requires the image
  chip id to equal the detected chip (`0x000D` C6, `0x0010` H2, `0x0017` C5). Watchdog maps: C6 TIMG0/1 `0x60008000`/`0x60009000`,
  LP_WDT WPROTECT `+0x18` (unchanged); H2 TIMG0/1 `0x60009000`/`0x6000A000`, LP_WDT FEED/WPROTECT `+0x18`/`+0x1C`,
  and the H2 super watchdog gets SWD_AUTO_FEED_EN for the halt (as esptool does) and its old value back afterwards.
  SPI1 (`0x60003000`) and the eFuse RD_REPEAT_DATA0..3 security fields are identical on both. The C5 has the C6
  watchdog addresses plus the super watchdog at LP_WDT `+0x1C`/`+0x20` (auto-feed for the halt, like the H2), SPI1 at
  `0x60003000`, eFuse at `0x600B4800` with SPI_BOOT_CRYPT_CNT at RD_REPEAT_DATA1 bit 16 and SECURE_BOOT_EN at
  RD_REPEAT_DATA2 bit 25 (esptool ESP32C5ROM, ESP-IDF `soc/esp32c5`).
* Download mode (ESP32-H2; the ESP32-C5 profile has the entry `0x400001f0` from `esp32c5.rom.ld` but it is untested
  on hardware): the ROM download loader does not attach the SPI flash until a host sends
  SPI_ATTACH, so every SPI1 command reads all-ones. When a flash call sees JEDEC all-ones/zeros, the profile has a ROM
  attach entry (H2 `spi_flash_attach` `0x400001d4`, from the ESP-IDF ROM linker script) and the hart is halted inside
  the ROM, the plugin calls `spi_flash_attach(0, false)` through the debug module, as esptool's SPI_ATTACH does: all
  GPRs, `dpc`, `mstatus` and `dcsr` are saved, interrupts are masked, an execute breakpoint on the halted pc is the
  return address, and the call must stop there with the original `sp`; everything is restored afterwards and no target
  memory is written. The result carries `rom_flash_attach`. Outside the ROM, or on the C6 profile (no entry), a flash
  that does not answer stays an error. The attach lasts until the next reset.
  In the loader SPI1 runs from the 32 MHz XTAL divided by 4, slower than the pipelined JTAG transfer: a transaction
  still running at its check is waited for and read afterwards (never trusted or blindly repeated), and the pause
  before each check grows until batched reads keep up. Tested on a real ESP32-H2 (GD25Q32): attach, verified 4 MiB
  backup (about 128 s), program of a 270 KiB app at `0x10000` and verify.
* Examples: `examples/espusbjtag-c6-debug.yaml` (real, non-destructive; SRAM scratch restored).
* Hardware tests: `HWLAB_ESPJTAG_HW=1 go test -tags hardware -count=1 -v ./plugins/espusbjtag/ -run 'TestHWDebug'`;
  flash (writes the board after a fresh full backup): `HWLAB_ESPJTAG_FLASH=1 HWLAB_ESPJTAG_BACKUP_DIR=<dir>
  HWLAB_ESPJTAG_FW=<accept.bin> -run TestHWFlashAcceptance -timeout 25m`; unplug (needs a person):
  `HWLAB_ESPJTAG_UNPLUG=1 -run TestHWUnplugReplug`.
* ESP32-S3 (Xtensa LX7, [ADR 0038](adr/0038-xtensa-esp32s3.md)): the chain has two Xtensa TAPs (IDCODE `0x120034e5`,
  IR 5+5, one per core) and the plugin switches to the Xtensa On-Chip-Debug path by itself. `hart` selects the core
  (0 = PRO_CPU, 1 = APP_CPU). The profile needs the IDCODE and the ROM word `0x9` at `0x40001000`; image chip id `0x0009`.
  * Use the board in **ROM download mode** (hold BOOT, press RESET). An application that drives the USB port itself
    (USB OTG/TinyUSB, e.g. an "audio bridge" enumerating with its own VID:PID) switches USB-Serial/JTAG off: the board
    disappears from `303a:1001` until it is put back into download mode. Core 1 is held in reset in download mode and
    reports *unavailable*.
  * There is no system bus: memory access needs a halted core. `MemoryAccess.read/write` halt a running core for the
    access and resume it; `step` needs a halted core; `chip_info` never halts. `reset` supports `kind=hart` only
    (simulator-tested); SoC/system reset is refused.
  * Flash uses the same methods, tokens and gates as the C6, through SPI1 (`0x60002000`) driven by the halted core.
    The flash pins are switched to the SPI function for the call (download mode leaves them as GPIOs) and put back.
    Program/restore do not reset (`reset=none` is the default; `run`/`halt` are refused); the cores stay halted until
    `DebugProbe.resume` or a manual reset. Speeds: read about 43–46 KB/s, program about 9 KB/s (a full 4 MiB backup,
    two reads, takes about 190 s).
  * Example: `examples/espusbjtag-s3.yaml` (real, non-destructive). Hardware tests: `HWLAB_ESPJTAG_HW=1
    HWLAB_ESPJTAG_CHIP=s3 go test -tags hardware -count=1 -v ./plugins/espusbjtag/ -run TestHWS3` (read-only); a full
    backup needs `HWLAB_ESPJTAG_S3_FLASH_BACKUP=<dir>`, the one-sector write cycle `HWLAB_ESPJTAG_S3_FLASH_WRITE=1
    HWLAB_ESPJTAG_S3_BACKUP=<backup .bin>` (+ `HWLAB_ESPJTAG_S3_FLASH_RESTORE=1` to restore the backup in the same run).
* Status: see [phase 18](notes/phase18-esp-usb-jtag-results.md), [phase 19](notes/phase19-esp-flash-debug-results.md) and [phase 28](notes/phase28-esp32s3-xtensa-debug-results.md) (ESP32-S3) results.

## ST-Link V2 (`stlink`)

Native Go over Linux usbfs ([ADR 0031](adr/0031-native-stlink-cortexm.md)): no CGO, libusb, OpenOCD,
STM32CubeProgrammer, st-flash or Python. Probe `0483:3748` has one vendor interface IF0 (class 0xff, no kernel
driver): bulk OUT 0x02, IN 0x81 (replies), IN 0x83 (SWO, unused). V2 and V2-1 (`0483:374b`, used on the STM32WB5MM-DK over macOS IOKit); V1/V3 are not implemented.

* Permissions: `/etc/udev/rules.d/99-stlink.rules`:
  `SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="0483", ATTR{idProduct}=="3748", OWNER="<user>", MODE="0600"`,
  then `sudo udevadm control --reload && sudo udevadm trigger --subsystem-match=usb --action=add`. `hwlab doctor` shows access.
* Device id: `stlink/0483:3748:<serial>`. The serial is the raw USB string descriptor (UTF-16, units <= 0xFF);
  sysfs shows it garbled (`38c3bf...`), the plugin reads the descriptor itself. With several probes a serial is required
  and an unknown or missing one fails listing the candidates; bus/device numbers are never identity.
* Device options: `transport` (`swd` default, `jtag`), `clock_khz` (default 1800; 4000, 1800, 1200, 950, 480, 240, 125,
  100, 50, 25, 15, 5), `timeout_ms`, `reconnect_timeout_ms` (default 8000), `allow_memory_write`, `allow_reset`,
  `allow_flash`, `allow_erase`, `allow_chip_erase`.
* `hwlab target identify|halt|resume|registers|step|reset|set-speed|memory read|write|breakpoint set|clear|list|watchpoint set|clear|list --plugin stlink`.
  Memory writes are SRAM-only and need `allow_memory_write=true`; a pin reset needs `confirm=reset-pin`
  and a wired NRST (not wired on the tested setup, so never observed).
* The probe sends no reply to DEBUG_EXIT; the plugin does not wait for one.
* Only one process can hold the interface: a second open fails with `usb: interface is busy`.
* Unplug: calls fail with `DEVICE_GONE` (no stale success); the session recovers when the same serial returns and the
  DP IDCODE, CPUID and vendor word match.
* STM32 flash (`target flash info|read|backup|erase|program|verify|restore`): STM32F1 (halfword SRAM loader, page
  erase) is verified on a real STM32F1 medium-density part; STM32F4 is simulator-only; other targets (nRF52840) report
  `UNSUPPORTED_BY_ATTACHED_HW` and refuse. Destructive calls need `--yes`, a token
  (`program-flash`, `restore-flash`, `erase-flash-region`, `erase-entire-chip`), the `allow_*` options and a
  `backup=<path>` manifest of two identical reads whose affected sectors still equal the flash (or are blank).
  A region that is the whole flash needs what `mode=chip` needs. The core is halted before the flash is read for
  the plan, and protection of all affected sectors is checked before the first erase; a refused call lets the
  core run again. STM32F4 needs a measured target supply (VTref) of 2.7 V or more: an unknown one is refused.
  Option bytes, RDP and write protection are never written; protected parts are refused; MER is not implemented
  (`erase-entire-chip` is per-page and needs `allow_chip_erase`). The F1 size register may read blank; the size is then probed.
* STM32WB55 (dev 0x495) flash and FUS ([ADR 0039](adr/0039-stm32wb-flash-and-fus.md),
  [phase 29](notes/phase29-stm32wb-fus-results.md), verified on a real STM32WB5MM-DK).
  * **Flash:** 4 KiB pages, double-word programming. Only `0x08000000 .. SFSA×4K` is touched; the secure CPU2 area
    is refused for erase, program and backup. Flash is changed only with `C2BOOT=0` and CPU1 halted.
  * **SFSA moves:** backups record the user-area size, and a stack change makes them refuse to gate.
  * **FUS methods:** `hwlab target stm32wb fus-info|fus-start|fus-park-cpu1|fus-upgrade|fus-delete-stack|fus-install-stack|fus-start-stack`
    (`FlashProgramming.fus_*`).
  * **The debugger plays CPU1 of ST's mailbox transport;** no helper firmware is used.
  * **Park stub:** the FUS's resets also reset the debug logic, so FUS work needs CPU1 parked first
    (`fus-park-cpu1 --token park-cpu1 --arg backup=...`; it replaces page 0 with a spin stub). The engine re-attaches
    SWD and halts the stub after each reset.
  * **Gates on each destructive call:**
    - a token: `upgrade-fus`, `delete-wireless-stack`, `install-wireless-stack` or `start-wireless-stack`;
    - `expect_*` versions;
    - `image_sha256` and the image `address` from ST's release notes;
    - a verified backup of the staging range.

    Each call is post-verified against the device info table and SFSA.
    The park stub must be in place before the first reset, and its page is never used for staging.
  * **Never done:** option-byte writes, anti-rollback, Safeboot or FUS 2.x.
  * **Example sequence**, using images that stay out of the repository (`~/.hwlab/artifacts/stm32wb-copro/`):

    ```
    hwlab target stm32wb fus-park-cpu1 --yes --token park-cpu1 --config allow_reset=true --config allow_memory_write=true \
      --config allow_flash=true --config allow_erase=true --arg backup=BACKUP.bin
    hwlab target stm32wb fus-upgrade --yes --token upgrade-fus ... --arg path=stm32wb5x_FUS_fw_1_2_0.bin --arg address=0x080C3000 \
      --arg image_sha256=... --arg expect_fus_version=1.1.1 --arg expect_new_fus_version=1.2.0 --arg backup=BACKUP.bin
    hwlab target stm32wb fus-delete-stack --yes --token delete-wireless-stack ... --arg expect_stack_version=1.10.0
    hwlab target stm32wb fus-install-stack --yes --token install-wireless-stack ... --arg address=0x080E1000 \
      --arg expect_new_stack_version=1.24.0 --arg image_sha256=... --arg backup=NEW_BACKUP.bin
    hwlab target stm32wb fus-start-stack --yes --token start-wireless-stack ... --arg expect_stack_version=1.24.0
    ```
* Examples: `examples/stlink-debug.yaml` (real, non-destructive; SRAM scratch restored);
  `examples/stlink-stm32f1.yaml` + `stlink-stm32f1-accept.bin` (DESTRUCTIVE full cycle: needs a prior backup; restores the original).
* Flash hardware test: `HWLAB_STLINK_HW=1 HWLAB_STLINK_FLASH=1 [HWLAB_STLINK_EXPECT_SHA=<sha256>] go test -tags hardware -count=1 -run HWFlashAcceptance -v ./plugins/stlink/`
  (backs up twice, restores the original in a cleanup even on failure).
* Hardware tests: `HWLAB_STLINK_HW=1 [HWLAB_STLINK_SERIAL=<serial>] go test -tags hardware -count=1 -run HW -v ./plugins/stlink/`;
  unplug (needs a person): add `HWLAB_STLINK_UNPLUG=1 -run HWUnplugReplug -timeout 40m` (a unique progress-log path is printed; `HWLAB_STLINK_UNPLUG_LOG` selects an explicit operator-owned log).
* Status: [phase 20](notes/phase20-stlink-results.md), [phase 21](notes/phase21-stlink-stm32f1-results.md), [phase 29](notes/phase29-stm32wb-fus-results.md).

## STM32 ROM USB DFU bootloader (`stm32dfu`)

Native Go DfuSe client over `internal/usb` control transfers ([ADR 0040](adr/0040-stm32-dfuse-rom-bootloader.md)).
It uses no dfu-util, STM32CubeProgrammer, libusb or cgo. **Simulator-tested only; not yet validated on hardware.**

* Device: the STM32 system bootloader in USB DFU mode, `0483:df11` ("DFU in FS Mode"), for example a P-NUCLEO-WB55
  USB dongle (MB1293C) with BOOT0 selected. Device id: `stm32dfu/<USB serial>`. Duplicates get `<serial>@<port>`.
  On Linux the DFU interface needs a udev rule like the ST-LINK one, with `ATTR{idProduct}=="df11"`.
* Options: `timeout_ms`, `allow_flash`, `allow_erase`, `allow_reset`, `allow_memory_write`.
* Read only (no confirmation):
  * `hwlab target info|identify --device stm32dfu/<serial>`;
  * `target flash info`;
  * `target stm32wb fus-info`;
  * `target memory read --address 0x1FFF8000 --length 128`, the option bytes. Other reads:
    * SRAM;
    * OTP;
    * peripherals and the system region with `--arg allow_peripheral=true`;
    * flash below SFSA×4K.
* SFSA is read from the FLASH_SFR option word at 0x1FFF8070 and checked against its complement, the flash size and
  the flash alternate setting. If it cannot be established, the plugin stays read-only.
* Destructive calls work only on STM32WB5x user flash below SFSA×4K. Each needs `--yes` and a verified backup
  from `target flash backup --yes` taken under the same SFSA:
  * `target flash erase --yes --mode region --address A --length N --token erase-flash-region --arg backup=B.bin`
    needs `--config allow_flash=true --config allow_erase=true`; a region that is the whole user flash needs
    `allow_chip_erase=true` and `--token erase-entire-chip`;
  * `target flash program --yes --path img.bin --arg address=0x08000000 --token program-flash --arg backup=B.bin`
    needs `allow_flash`, plus `allow_erase` when a programmed double word must change;
  * `target flash restore --yes --path B.bin --token restore-flash` needs `allow_flash` and `allow_erase`.
    Never restore a backup onto a device that has joined a Zigbee network. A backup of another board is refused
    ([clone](#backups-belong-to-one-chip)).
* `hwlab target memory write --yes --address 0x20004000 --arg hex=0102.. --token write-memory --config allow_memory_write=true`
  (or `--path img.bin`, up to 176 KiB; `--arg data=` is an alias of `hex`, up to 4 KiB) writes SRAM1 only: the whole
  range must lie in [0x20004000, 0x20030000). The bootloader's RAM below, SRAM2a/2b, flash and peripherals are
  refused. The data is read back: `verify=match`, a mismatch is an error, and `verify=unavailable` when the ROM
  refuses UPLOAD from SRAM.
* `hwlab target dfu leave --yes --token leave-dfu --config allow_reset=true [--address 0x20004000]` jumps through
  the vector table at `--address` (default 0x08000000, aligned to 0x200; user flash below SFSA×4K or SRAM1).
  The SP and reset vector are read first and must be an 8-byte aligned SP in 0x20000000..0x20030000 and a Thumb
  entry in the same region. If the ROM refuses reading that SRAM, pass `--arg vector_sp=.. --arg vector_pc=..`
  from the image (reported as caller-asserted). Then it sets the address, sends a zero-length download and
  expects dfuMANIFEST; a disconnect instead is reported as `manifest_confirmed=false`. The device leaves USB.
  With BOOT0 still selected, the next hardware reset returns to the bootloader.
* Never sent: mass erase, read unprotect, any download to the option bytes or another non-flash alternate setting,
  any download to the bootloader's RAM 0x20000000..0x20003FFF. Every transfer is 2..2048 bytes (AN3156).
  FUS operations stay with `stlink`.
* Simulator: `HWLAB_STM32DFU_SIM=1..3` adds synthetic bootloaders with SFSA 0xCB, 0xF4 and 0xE1.

## Native USB probes on macOS

`internal/usb` has a macOS backend ([ADR 0035](adr/0035-macos-iokit-usb.md)):
devices come from the IORegistry and one interface is opened through IOKit,
called via purego (no cgo, no libusb). The `jlinknative`, `xds110`,
`cmsisdap` (v2 bulk), `stlink`, `espusbjtag` and `ftdi` plugins use it
unchanged; device ids stay `<vid>:<pid>:<usb serial>`-based as on Linux.

* No permission setup is needed (no udev equivalent).
* Only the probe's own interface is opened; CDC serial ports
  (`/dev/cu.usbmodem*`) and other interfaces keep their macOS drivers.
* An interface held by a macOS driver (for example an FTDI channel bound to
  AppleUSBFTDI) or by another process is reported busy: macOS cannot detach
  a kernel driver from user space. `hwlab doctor` shows which driver holds
  which interface.
* Not available on macOS: CMSIS-DAP v1 (HID), the native CC-Debugger, USB
  device reset (`DeviceResetter`).

Run on macOS (Intel, `CGO_ENABLED=0`), read-only: `jlinknative` on a J-Link
OB-nRF5340 (discovery, probe info, SWD identify, memory reads, halt/resume,
busy, CDC coexistence, 10 open/connect/close rounds), see
[results](notes/phase-macos-iokit-results.md). A timed-out read with the first
build sent that probe into its bootloader; the probable cause (a data-toggle
reset by old IOKit interface versions) is addressed, but the fix is not yet
re-run on hardware. A stand-alone XDS110 (fw 3.0.0.32) ran on macOS for the
two-pin cJTAG work (CC2652P identify and full backups, see [TI XDS110
probes](#ti-xds110-probes)); CMSIS-DAP, ST-Link, ESP and FTDI were not run on
macOS.

## Hardware tests

Opt-in and excluded from CI:

```sh
go test -tags=hardware ./plugins/nrf802154/ -run Hardware -v
HWLAB_CC_READ_FLASH=1 go test -tags=hardware ./plugins/ccdebugger/ -run Hardware -v  # read-only; skips without a probe
HWLAB_JLINK_TARGET=NRF52840_XXAA HWLAB_JLINK_RTT=1 \
  go test -tags=hardware ./plugins/jlink/ -run Hardware -v   # skips without a probe
HWLAB_FTDI_HW=1 go test -tags=hardware ./plugins/ftdi/ -run Hardware -v         # skips without 0403:6010
HWLAB_ESPJTAG_HW=1 go test -tags=hardware ./plugins/espusbjtag/ -run Hardware -v   # debug tests; skips without 303a:1001
HWLAB_STLINK_HW=1 go test -tags=hardware ./plugins/stlink/ -run HW -v         # skips without 0483:3748
HWLAB_MCP_HW=1 go test -tags=hardware ./internal/mcp/ -run MCPHW -v   # real MCP client -> server -> ST-Link/BL702/CC-Debugger; add HWLAB_MCP_UNPLUG=1 for the interactive unplug test
go test -tags=hardware ./plugins/saleae/ -run Hardware -v    # skips without Logic 2 + a Saleae
HWLAB_UART_PORT=ttyACM0 go test -tags=hardware ./plugins/uart/ -run Hardware -v   # writes "hwlab" to the port; skips without a port
HWLAB_WSTK_SERIAL=<J-Link serial> [HWLAB_WSTK_SECONDS=5] go test -tags=hardware ./plugins/wstk/ -run HW -v   # read-only: board list + AEM; holds the kit's J-Link during the capture
HWLAB_JN516X_DEVICE=cp210x-... [HWLAB_JN516X_CONFIG=manual|rts-dtr/crossed] [HWLAB_JN516X_BACKUP_DIR=dir] go test -tags=hardware ./plugins/jn516x/ -run HW -v   # read-only: identify, info, 64-byte read, optional backup, reset
```

## Bouffalo BL702 boot-ROM ISP

1. Hold BOOT while plugging the chip's own USB (on the XT-ZB1 DevKit the
   right micro-USB; the left one is the CH340 log UART). The ROM enumerates as
   `ffff:ffff` "BLIOT CDC Virtual ComPort".
2. Point `HWLAB_BFLB_EFLASH_LOADER` at the vendor RAM helper
   (`bflb_mcu_tool/chips/bl702/eflash_loader/eflash_loader_32m.bin` from
   `pip install bflb-mcu-tool`). hwlab does not ship it and does not call
   `bflb-mcu-tool`; identify works without it.
3. `FlashProgramming.backup` first (whole flash, read twice, compared with the
   chip-side SHA-256), then `program`/`verify`. `program` is refused without a
   backup that matches this board. An `erase` of the whole flash also needs
   `confirm=erase-entire-chip`.
4. After `reset` the firmware runs, but macOS may keep the ISP port listed
   until the cable is replugged.

```sh
hwlab invoke bflb/cu.usbmodemEXAMPLE TargetIdentify.identify
hwlab invoke bflb/cu.usbmodemEXAMPLE FlashProgramming.backup --yes
hwlab invoke bflb/cu.usbmodemEXAMPLE FlashProgramming.program --yes -a path=fw.flash.bin -a address=0 -a backup=<backup .bin>
```

## TI CC13xx/CC26xx/CC2538 ROM serial bootloader (`tibsl`)

A native Go client of the TI ROM bootloader (TRM SWCU117/SWCU185 "ROM
Bootloader"; SWRU319 for CC2538) over a UART: 0x55 0x55 auto-baud, ACK
0x00 0xCC / NACK 0x00 0x33, packets `[size][checksum][cmd data]`.
cc2538-bsl and Python are not used. MEMORY_WRITE and SET_CCFG are never sent.

1. Plug the board in. USB-UART bridges (CP210x 10c4:ea60/ea70, CH34x
   1a86:7523/55d4/55d3, FTDI 0403:6001/6010/6015, XDS110 0451:bef3/bef4, and
   any USB device whose product string names a TI radio: Zigbee, SLZB,
   XDS110, LaunchPad, CC26/CC13/CC2538, ZBDongle) are listed as candidates
   with a stable id from their USB identity: `<family>-<serial>` when the
   USB serial identifies the unit, else `<family>-loc<USB port path>` (CP2102
   clones report "0001", CH340 nothing), plus `-if<N>` on multi-port
   bridges. The current `/dev` node is looked up when an operation runs, so
   a renamed `cu.usbserial-*` does not matter. Listing only reads the
   IORegistry (macOS) or sysfs (Linux): no port is opened, no line toggled,
   no byte sent, so other boards on CH340/CP210x bridges are never reset by
   `device_list`. The chip is identified only by an operation; the last
   identity per id is cached in `$HWLAB_HOME/cache/tibsl-identity.json` and
   shown in the listing as history (`last_seen`: chip, IEEE address, time and
   the port of that time), since another board may be behind the bridge now.
   The IEEE address also finds the device: the chip is then identified first,
   and any other chip is refused before anything is read or changed
   ([ADR 0049](adr/0049-device-identity.md)).
   Optional: `$HWLAB_HOME/tibsl.yaml` with per-device settings and an ignore
   list, and `HWLAB_TIBSL_PORTS=name=/dev/ttyUSB0[@baud][:entry]` for ports
   that are not discovered (non-USB UARTs, a cgo-less Linux build):

   ```yaml
   devices:
     cp210x-loc20-7.2: {bsl_entry: dtr-rts, baud: 460800}
   ignore: [ch34x-loc20-7.4.4]   # e.g. a Telink board on a CH340
   ```
2. Choose how the chip enters the bootloader (`bsl_entry` per call or
   session, or in `tibsl.yaml`; default `dtr-rts`). Invoke only boards that
   carry a TI chip: a wired entry toggles DTR/RTS, which resets whatever is
   behind the bridge.
   * `dtr-rts` — Sonoff ZBDongle-P style boards (CP2102N): RTS drives RESET,
     DTR the backdoor pin DIO15 through two transistors. (DTR=0, RTS=1) holds
     RESET low, (DTR=1, RTS=0) pulls DIO15 low, equal levels release both.
     hwlab sets both lines in ONE `TIOCMSET` ioctl: (1,0) 100 ms → (0,1)
     100 ms → (1,0) held 500 ms, then 0x55 0x55 and back to (0,0). Setting the
     lines one at a time (as pyserial and `cc2538-bsl --bootloader-sonoff-usb`
     do) passes through "reset released, DIO15 high" and boots the
     application instead. Windows has no single call: the lines change one
     after the other (`lines_atomic=false` in the result).
   * `rts-dtr` — the same circuit with the roles swapped.
   * `manual` — hold the BSL button (DIO15 on a ZBDongle-P) while
     pressing reset or plugging in, then call hwlab. A bootloader still
     synchronized from an earlier session is resynchronized automatically.
3. With a wired entry every call (or session) resets the chip into the
   bootloader and it stays there: `FlashProgramming.reset` (`hwlab target bsl
   reset`) releases both lines and sends COMMAND_RESET to start the flash
   image. A manual board: release the button first.
4. `FlashProgramming.backup` first (whole flash read twice with MEMORY_READ,
   SHA-256 equal and equal to the ROM's CRC32), then `program`/`erase`/
   `restore`, which are refused without a backup of the same chip (FCFG1
   IEEE, ICEPICK id, USER_ID, flash size).

Safety:

* Tokens: `confirm=program-flash`, `erase-flash-region`, `bank-erase` (also for a region that is the whole flash),
  `restore-flash`.
* The CCFG (last 88 bytes of flash; CC2538: the 44-byte CCA) lives in the
  last sector. Any operation that changes that sector needs
  `confirm_config=modify-ccfg`, writes it last, and the CCFG the sector would
  hold is checked: disabling the bootloader or its backdoor, moving the
  backdoor pin/level, clearing CPU_DAP_ENABLE, newly disabling a TAP or TI
  FA, clearing CHIP/BANK_ERASE_DIS_N or newly write-protecting sectors
  (CC2538: debug lock, page locks) is refused unless
  `ccfg_override=allow-bsl-lockout`. A blank CCFG is accepted (no valid
  image: the ROM starts the bootloader). Bank erase always touches it.
* `program` erases and rewrites only sectors whose content changes (fully
  covered sectors compared by the ROM's CRC32, partly covered ones read and
  merged, so bytes outside the image are kept) and checks each sector and the
  whole range by CRC32. `dry_run=true` shows the plan and the CCFG check.
* Parts whose layout is not confirmed (unknown wafer ids, CC13x1/CC26x1,
  CC13x4/CC26x4 with the CCFG at 0x50000000) are identify/read only.

```sh
hwlab devices                                   # tibsl/cp210x-loc20-7.2 (unprobed)
hwlab target bsl identify --plugin tibsl --device cp210x-loc20-7.2
hwlab target flash backup --plugin tibsl --device cp210x-loc20-7.2 --post FlashProgramming.reset --yes
hwlab target bsl ccfg-info --plugin tibsl --device 00124b0020cd1d7d   # by last seen IEEE, compared live
hwlab target flash program --plugin tibsl --device cp210x-loc20-7.2 --path fw.bin --token program-flash \
    --arg backup=$HOME/.hwlab/artifacts/tibsl-flash/tibsl-flash-<ieee>-<sha>-<key>.bin --arg reset_after=true --yes
# a full image that also changes the CCFG sector: add --token-config modify-ccfg
hwlab target bsl reset --plugin tibsl --device cp210x-loc20-7.2 --yes
```

## Espressif serial bootloader (`esprom`)

A native Go client of the ESP ROM download mode and Espressif's
`esp-flasher-stub` (vendored, Apache-2.0 OR MIT, `third_party/esp-flasher-stub`)
over a serial port ([ADR 0041](adr/0041-esp-rom-serial-bootloader.md)).
esptool and Python are not used and no esptool code or stub is included.

1. Plug the board in. Listing is passive (IORegistry/sysfs only) and offers
   three target kinds:
   * `esp32_uart` — CP210x/CH34x/FTDI bridges, ids like tibsl's
     (`cp210x-<serial>`, `cp210x-loc<USB path>`). macOS publishes a CP210x
     twice (`cu.usbserial-*` and the SiLabs VCP's `cu.SLAB_USBtoUART*`): that
     is one device, the first node is opened, the other is `alt_ports`.
     Example: the SONOFF Dongle Max is `esprom/cp210x-<CP2102N serial>`.
   * `h2_bridge` — CDC 0 of the zigbee-rs-hub S3 firmware in bridge mode
     (`303a:4002`, product "... bridge"), id `bridge-<S3 serial>`. The
     console (CDC 1) is listed as `bridge_console_port` and never opened; a
     bridge is never confused with the S3's own USB-Serial/JTAG (`303a:1001`).
   * `usj` — a chip's own USB-Serial/JTAG CDC port (`303a:1001`), id
     `usj-<mac>`, with `espusbjtag_device` naming the same chip's JTAG view.
   A port where `tibsl` identified a TI chip is marked `tibsl_identified_chip`
   and refused (ROM operations and `FlashProgramming.reset`) unless
   `allow_other_chip=true`. The last identity per id is
   cached (`$HWLAB_HOME/cache/esprom-identity.json`) and listed as `last_seen`;
   its MAC (hex) also finds the device, and the connected chip must then have
   it. This needs the ROM loader, so `FlashProgramming.reset` is not line-only
   in that case. Optional `$HWLAB_HOME/esprom.yaml` (per-device
   `entry`/`baud`, `ignore` list) and `HWLAB_ESPROM_PORTS=name=/dev/tty[@baud][:classic|usj|none]`.
2. Entry (`entry`, per device or call):
   * `classic` (default on UART bridges and the S3 bridge): RTS drives EN,
     DTR the boot strap through the two-transistor circuit; both lines change
     in ONE `TIOCMSET`: (DTR,RTS)=(0,1) EN low 100 ms → (1,0) EN released with
     the strap low, held 100 ms (550 ms on the automatic second attempt) →
     (0,0). Equal levels release both, so opening a port never resets the
     chip.
   * `usj` (default on 303a:1001): the ESP32-S3 TRM v1.8 table 33.3-2 ((RTS,DTR)
     (0,0) clears the download flag, (0,1) sets it, (1,0) resets the chip,
     (1,1) nothing); download mode = flag set → (1,1) → reset → idle
     (table 33.4-3).
   * `none`: the chip is already in download mode (BOOT held at reset).
   Every ROM operation resets the chip into download mode, SYNCs at 115200,
   detects it (ROM word 0x40001000; GET_SECURITY_INFO chip id), uploads the
   stub, switches to `baud` (921600 on UART bridges, 460800 behind the S3
   bridge, none on USB) and attaches the flash. The chip stays in the loader
   until `FlashProgramming.reset`. Flash read/backup/program/erase need a
   vendored stub: ESP32, ESP32-S3, ESP32-C6, ESP32-H2, ESP32-C5 and
   ESP32-S31 (both on their own USB-Serial/JTAG port, bootloader at 0x2000);
   ESP32-S2/C2/C3/P4 are identify-only.
3. `FlashProgramming.reset` (`hwlab target bsl reset --config allow_reset=true
   --yes`) only drives the lines (no ROM, works on a hung application):
   `--arg mode=run` (default) is the classic RTS pulse with DTR released, or on
   `usj` the USB-Serial/JTAG chip reset (table 33.4-4: clear flag, reset,
   release); `--arg mode=bootloader` leaves the chip in ROM download mode and
   checks it answers SYNC; `--arg console_ms=N` captures the application's
   console at 115200 after a run reset. A port that re-enumerates after a
   USB-Serial/JTAG reset is reopened (bounded wait). This line-only reset is
   the way to restart a chip on its own USB-Serial/JTAG: it never goes
   through the debug module, whose system/SoC resets `espusbjtag` refuses by
   default because they can wedge the host's USB
   ([ADR 0044](adr/0044-usj-reset-guard.md); run on the S3, C5 and S31).
4. `FlashProgramming.backup` before any change: the whole flash read twice
   (READ_FLASH, the stub's MD5 per 256 KiB segment, lost packets re-read),
   identical SHA-256 and the chip's whole-flash SPI_FLASH_MD5 equal to the host
   MD5; stored 0600 under `$HWLAB_HOME/artifacts/esprom-flash` (or `dir`) with a
   manifest bound to chip, MAC, JEDEC id and size, including the decoded
   partition table, app descriptors and OTA selection.

Safety (same names as `espusbjtag`):

* Tokens `program-flash`, `restore-flash`, `erase-flash-region`,
  `erase-app-partition`, `erase-entire-chip`; device settings `allow_flash`,
  `allow_erase`, `allow_chip_erase`, `allow_reset` (dangerous configuration,
  `--yes`).
* Protected ranges need `confirm_protected=modify-protected-region`: the
  bootloader slot 0x0–0x8000 (ESP32 bootloader at 0x1000), the partition-table
  sector and every partition that is not an application (nvs, phy_init,
  otadata, coredump, nvs_keys, custom data such as `hubdata`) and what no
  partition describes; without a valid table at 0x8000 the whole flash. A
  table with overlapping, empty or out-of-range partitions is not valid.
* Permissions: program and restore need `allow_flash`; erase needs
  `allow_flash` + `allow_erase` (+ `allow_chip_erase` for `mode=chip` or a region that is the whole flash);
  reset and `reset=run` need `allow_reset`.
* program/erase need a verified backup of this chip whose bytes still match
  the region; ESP images (0xE9) are parsed, must carry the chip's image chip
  id and lie inside one region; other data needs `raw=true`. Only 4 KiB
  sectors whose MD5 differs are rewritten (edge bytes kept), every run and the
  result are checked by the chip's MD5. A FLASH_DATA that gets no answer (or
  a checksum error) restarts the download at that block (resync + new
  FLASH_BEGIN, at most 4 times per run; `write_retries` in the result and the
  journal). Flash with encryption or secure boot enabled is read-only. eFuses
  are never written.
* restore takes a verified backup of this chip and puts back the whole flash,
  one partition of the backup's table (`--arg partition=ota_1`) or
  `--arg address=0x110000 --arg length=0x100000` (4 KiB aligned): after a
  program, the region comes back without a new backup. `confirm_protected` is
  needed when a differing sector is protected in the backup's or the chip's
  layout.
* `--arg dry_run=true` on program and restore only reads and plans (no token,
  permission or backup), but like identify/info/backup it resets the chip into
  the loader and leaves it there, so it needs `--yes` like any other reset of
  the target; `FlashProgramming.reset` starts the application again.
* Errors: a loader that stops answering is TIMEOUT (`DeadlineExceeded`), never
  gRPC `Unavailable` (which the core reports as a crashed plugin).
* Every erase/program/restore/reset is journaled in
  `$HWLAB_HOME/artifacts/esprom-flash/journal.jsonl` (refused if the journal
  cannot be written).

```sh
hwlab devices                                            # esprom/cp210x-<serial> (unprobed)
hwlab target bsl identify --plugin esprom --device cp210x-<serial>
hwlab target flash info   --plugin esprom --device cp210x-<serial>
hwlab target flash backup --plugin esprom --device cp210x-<serial> --arg dir=$HOME/.hwlab/artifacts/<board>
hwlab target bsl reset    --plugin esprom --device cp210x-<serial> --config allow_reset=true --arg console_ms=5000 --yes
hwlab target bsl reset    --plugin esprom --device usj-<mac> --config allow_reset=true --yes        # USB-Serial/JTAG chip reset
hwlab target flash program --plugin esprom --device bridge-<S3 serial> --path app.bin --arg address=0x10000 \
    --token program-flash --arg backup=<backup .bin> --config allow_flash=true --yes
hwlab target flash restore --plugin esprom --device bridge-<S3 serial> --arg backup=<backup .bin> --arg partition=ota_1 \
    --arg dry_run=true --yes                               # plan only; the chip stays in the loader
hwlab target flash restore --plugin esprom --device bridge-<S3 serial> --arg backup=<backup .bin> --arg partition=ota_1 \
    --token restore-flash --config allow_flash=true --yes
```

Behind the S3 bridge the H2's stub has no UART flow control; a byte lost
while it erases shows up as a FLASH_DATA timeout that the block restart
absorbs. If restarts recur, lower the rate (`--config baud=230400`).

Hardware test (read-only: identify, optional backup, run reset):
`HWLAB_ESPROM_DEVICE=cp210x-<serial> [HWLAB_ESPROM_BACKUP_DIR=<dir>] go test -tags hardware -count=1 -v ./plugins/esprom/ -run TestHW`.
Status: [Dongle Max](notes/esprom-sonoff-dongle-max-results.md), [Thread BR board (H2 bridge, S3 USJ)](notes/esprom-thread-br-results.md).

## NXP JN516x serial bootloader (`jn516x`)

A native Go client of the serial bootloader of the NXP JN5169 and the
JN5168/JN5164/JN5161 over a UART ([ADR 0045](adr/0045-jn516x-serial-bootloader.md)):
messages `[len][type][payload][xor]`, 38400 Bd after reset, then SET_BAUD to
1 MBd (divisor of 1 MHz). NXP's programmers, JennicModuleProgrammer and Python
are not used. **Status: identify, manual entry and `write_only` programming ran
on one JN5169** (a read-protected module from a Xiaomi plug, 38400 Bd, CH340);
everything else is tested against a synthetic bootloader only.

1. Wiring (3.3 V USB-UART adapter: CP210x, CH34x, FTDI or PL2303). Module
   UART0 (TXD0 = DIO6, RXD0 = DIO7 on JN516x modules) to the adapter's RX/TX,
   GND to GND. For automatic entry wire the adapter's **DTR to SPI MISO**
   and **RTS to RESET_N** (`bsl_entry=dtr-rts`, the default; `rts-dtr` swaps
   them). `entry_circuit`:
   * `direct` (default) — the lines go straight to the pins (optionally
     through ~1 kΩ): an asserted line is low, so the chip is reset with MISO
     low, RESET_N is released while MISO stays low (200 ms), then MISO is
     released. Both lines change in ONE `TIOCMSET`.
   * `inverted` — one inverting transistor per line (a deasserted line pulls
     the pin low; the OS drops both lines when the port closes, which then
     holds the chip in reset).
   * `crossed` — the two-transistor auto-reset circuit of ESP32/Sonoff-style
     boards (a pin is low only while the lines differ): MISO low, RESET low,
     then RESET released and MISO low in one change.
   * `bsl_entry=manual` — no lines: hold MISO low (to GND), reset or
     power-cycle the module, release MISO. With `manual_wait_ms=20000` the
     plugin keeps asking for the chip id for 20 s while you do it; without
     it, do it first and then call. A manual session returns the bootloader to
     38400 Bd when it ends, so the next call finds it. Bytes at another speed
     leave a real bootloader waiting for the rest of a garbled message: if it
     stops answering, enter it again.
   If the adapter cannot run 1 MBd, use `baud=500000` or `baud=115200`.
2. Plug the adapter in. Bridges are listed as candidates with tibsl's ids
   (`cp210x-<serial>`, `cp210x-loc<USB path>`, `ftdi-<serial>`,
   `pl2303-loc...`) without opening the port; the last identity is cached
   (`$HWLAB_HOME/cache/jn516x-identity.json`) and listed as `last_seen`; its
   MAC (hex) also finds the device, and the connected chip must then have it.
   The same bridge also appears under `tibsl`
   and `esprom`: pass `--plugin jn516x`. A port where tibsl or esprom
   identified their chip is refused unless `allow_other_chip=true`.
   Optional `$HWLAB_HOME/jn516x.yaml`:

   ```yaml
   devices:
     cp210x-loc20-1: {bsl_entry: dtr-rts, entry_circuit: direct, baud: 1000000}
   ignore: [ch34x-loc20-7.4.4]
   ```

   and `HWLAB_JN516X_PORTS=name=/dev/cu.usbserial-X[@baud][:entry[/circuit]]`
   for ports discovery does not find.
3. EEPROM (PDM) access and the OTP customer MAC need NXP's flash programmer
   extension, which hwlab does not distribute: copy
   `FlashProgrammerExtension_JN5169.bin` (or `_JN5168.bin`, from the JN51xx
   Production Flash Programmer, JN-SW-4407) to `$HWLAB_HOME/jn516x/`.
   `FlashProgramming.info` shows whether it is present. Without it backups
   hold the flash only (and say so); flash operations do not need it.
4. Every call (or `hwlab target` session) with a wired entry resets the chip
   into the bootloader; it stays there until `FlashProgramming.reset`
   (`hwlab target bsl reset`) or `reset_after=true`.

Operations: `TargetIdentify.identify` (chip id, bootloader version, flash/RAM/
EEPROM size from the index sector, factory and customer MAC, customer
settings: code read protection, JTAG, brown-out), `FlashProgramming.info`,
`read` (`space=flash|eeprom`, read twice), `verify` (read back; an NXP .bin's
4-byte firmware id, e.g. `0F 03 00 0B` for the JN5169, is checked against the
chip and stripped), `backup`, `program`, `erase`, `restore`, `reset`,
`mac_write`, and `MemoryAccess.read` (RAM and the index-sector settings/MAC
words).

Safety:

* `backup` reads the whole flash twice (identical SHA-256) and, with the
  extension, the EEPROM twice; files are 0600 under
  `$HWLAB_HOME/artifacts/jn516x-flash/` with a manifest bound to the chip id,
  factory MAC and flash size. `program`, `erase` and `restore` are refused
  without a backup of the same chip. Never restore an old backup onto a
  coordinator that formed or joined a network since (frame counters).
* Tokens: `confirm=program-flash`, `restore-flash`, `erase-flash-sectors`,
  `erase-flash-chip`, `erase-eeprom`, `program-otp-mac`; second tokens
  (`confirm_config`, CLI `--token-config`): `erase-flash-chip` for
  `program erase=chip`, `restore-eeprom` for `restore include_eeprom=true`.
* `program` (default `erase=sectors`) erases and rewrites only the 32 KiB
  sectors whose content changes, highest first (the boot header in sector 0
  last), keeps every other byte — e.g. the ZiGate firmware's flash TCLK
  sector at 0x48000 above a 270 KiB image — and reads each sector back.
  `dry_run=true` shows the plan. An `erase` of every sector needs
  `erase-flash-chip`. NXP's programmer always erases the whole
  flash and SECTOR_ERASE is unverified on silicon: if the first sector erase
  is refused, nothing was erased and the error says so; then use
  `erase=chip` (`--token-config erase-flash-chip`), which erases the whole
  flash (the result lists the data sectors outside the image that are lost).
* The EEPROM is only changed by `erase mode=eeprom` (needs a backup that
  includes the EEPROM) and `restore include_eeprom=true`. The index sector
  (MACs, customer settings) is never erased; `mac_write` programs the
  one-time-programmable customer MAC only while it is blank.
* Parts with code read protection level 1 (Xiaomi/Lumi modules) cannot be read,
  so no backup and no verify exist. `program` with `write_only=true`,
  `erase=chip`, `confirm_config=program-without-backup` and an NXP .bin erases
  the whole flash and writes it blind: only the bootloader's status of every
  write is checked. The previous firmware and the flash data sectors are lost,
  the EEPROM stays. Such a part refused RESET: start it by hand. Only a JN5169
  is accepted: the JN5161, JN5164 and JN5168 share one part id and their
  protection hides which one it is. Level 2 parts are identify-only.
* An application (NXP .bin or a dump with its boot record) must be complete by
  its own header before anything is erased; `raw=true` (or `format=raw`) writes a
  dump unchecked.

Flashing the zigate-jn5169-firmware HUB_NCP image (CI artifact
`zigate-jn5169-gp-proxy-hub-ncp-<sha>`, file
`ZigbeeNodeControlBridge_JN5169_GP_Proxy_COORDINATOR_115200.bin`):

```sh
gh run download <run-id> -R faronov/zigate-jn5169-firmware -n zigate-jn5169-gp-proxy-hub-ncp-<sha> -D ~/.hwlab/artifacts/mcp/zigate
hwlab devices                                          # jn516x/cp210x-loc20-1 (unprobed)
hwlab target bsl identify --plugin jn516x --device cp210x-loc20-1
#   manual entry instead: --config bsl_entry=manual --config manual_wait_ms=20000
hwlab target flash info --plugin jn516x --device cp210x-loc20-1
hwlab target flash backup --plugin jn516x --device cp210x-loc20-1
FW=~/.hwlab/artifacts/mcp/zigate/ZigbeeNodeControlBridge_JN5169_GP_Proxy_COORDINATOR_115200.bin
BK=~/.hwlab/artifacts/jn516x-flash/jn516x-flash-<mac>-<sha>-<key>.bin    # path printed by backup
hwlab target flash program --plugin jn516x --device cp210x-loc20-1 --path $FW --token program-flash \
    --arg backup=$BK --arg dry_run=true --yes
hwlab target flash program --plugin jn516x --device cp210x-loc20-1 --path $FW --token program-flash \
    --arg backup=$BK --arg reset_after=true --yes
# if the bootloader refuses sector erase: add --arg erase=chip --token-config erase-flash-chip
hwlab target flash verify --plugin jn516x --device cp210x-loc20-1 --path $FW
hwlab target bsl reset --plugin jn516x --device cp210x-loc20-1 --yes
```

Over MCP the same calls are `target_op` (`plugin: jn516x`, `op:
bsl-identify|flash-info|flash-backup|flash-program|flash-verify|bsl-reset`,
`config: {bsl_entry, entry_circuit, manual_wait_ms, baud}`, file arguments
inside `$HWLAB_HOME/artifacts`, `confirm: true` for program/reset) or
`device_invoke` (`FlashProgramming.*`); long backups and programs continue as
jobs (`job_status`) and a second call on the same port is refused as BUSY.

### Standalone tool on a gateway (`jn516x-tool`)

`cmd/jn516x-tool` backs up, verifies and restores a JN516x without the hwlab
core, on the device the chip sits in, such as the OpenLumi gateways
(Xiaomi DGNWG05LM, Aqara ZHWG11LM) ([ADR 0046](adr/0046-jn516x-standalone-tool.md)).
Build: `CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath
-ldflags='-s -w' ./cmd/jn516x-tool`.

```sh
jn516x-tool info                      # chip, MACs, read protection, EEPROM access, application (boot header or none)
jn516x-tool backup /tmp/jn-backup     # flash x2 + EEPROM x2, manifest, SHA256SUMS; exit 3: read protected
jn516x-tool check /tmp/jn-backup      # offline, no root: the files against the manifest
jn516x-tool verify /tmp/jn-backup     # optional: the chip again (may differ: the firmware ran)
jn516x-tool restore --confirm-restore 00:15:8D:... /tmp/jn-backup   # not in the read-only build
jn516x-tool flash --backup /tmp/jn-backup --sha256 HEX IMAGE.bin  # digest + header + board check, EEPROM erased, version probe; not read-only
jn516x-tool info --image IMAGE.bin --sha256 HEX  # application: none / invalid / the image verified, interrupted or corrupt / another one
jn516x-tool flash --backup /tmp/jn-backup --retry --sha256 HEX IMAGE.bin  # after an interrupted flash of this image
```

`--retry` goes on over no application, an invalid one, or this image
interrupted: its first block (the boot header's, written last) torn after
any of its 128 bytes with every higher block the image's, or bytes still
erased under its complete header. It refuses the image already verified,
another complete application, and this image's header over different
programmed bytes (a failed write cannot be told from another application
with the same header and length): restore the verified backup first, then
flash.

Defaults: `--port /dev/ttymxc1`, `--entry openlumi` (GPIO 40 MISO, GPIO 41
RESET, as OpenLumi's `jnflash`; `manual` elsewhere), `--baud 1000000`
(switched once after the chip answers at 38400 Bd), `--extension
/usr/share/iot/FlashProgrammerExtension_JN5169.bin` (installed by OpenLumi's
`jntools`; without it the backup fails unless `--eeprom off`; only that
file, sha256 `3a703b62…`, is run, another only with `--any-extension`, not in
the read-only build). Hardware commands need root. It refuses a port another
process holds, and fails closed when it cannot tell. Exit status: 0 ok, 1
error, 2 usage, 3 read protected, 4 verify difference, 5 the chip not
returned to its application (takes precedence; `info` again or a power
cycle). The read-only build (`-tags jn516x_readonly`) has no restore or other write. The backups are the plugin's format, restorable with
`FlashProgramming.restore` too; they hold the network key and frame
counters. `cmd/jn516x-tool/openlumi-backup.sh` (BusyBox ash) is the testers'
wrapper on OpenLumi: it checks the tool against the kit's `SHA256SUMS`, stops
the procd services that hold `/dev/ttymxc1` (and running `zigbee2mqtt`,
`zesp32`), refuses a holder that is no service, runs `info`, `backup` and
`check`, starts exactly the stopped services again on every exit (also
Ctrl-C, TERM and a dropped SSH session) and writes a report without keys.
**Status: simulator only; not run on a gateway.**

## USB hub port power (`usbhub`)

Per-port power switching of USB hubs through uhubctl
([ADR 0043](adr/0043-usb-port-power.md)). Install uhubctl (`brew install
uhubctl`, `apt install uhubctl`; or point `HWLAB_UHUBCTL` at it). On Linux
uhubctl needs write access to the hub's usbfs node (its README has the udev
rule); on macOS it ran without root. Without uhubctl the plugin lists no
devices.

1. `hwlab devices` lists one `usbhub/<hub path>` device per hub uhubctl
   sees, with `power_switching` (`ppps` per port, `ganged`, `nops`) and a
   summary of every port. Only `ppps` hubs are ever switched. Many cheap hubs
   declare `ppps` without cutting VBUS, which hwlab cannot measure: the plan
   (`power_cut`) and the result (`rail_state`) say `unverified`, or
   `known_not_cut` for a hub in this table:

   | Hub | Seen |
   |---|---|
   | `0bda:5411` (Realtek, USB 2 half) with `0bda:0411` (USB 3 half) | both halves off for 20 s and reported off; the RAM of the target survived |

   On these a power cycle is refused, since the device would not be reset.
   `--arg reenumerate_only=true` switches the port anyway, for a new USB
   enumeration only. The id is that of the hub chip: another board with it may
   cut the power. Please report such a measurement, and other hubs that keep
   5 V on.
2. Dry run for the device to recover (any plugin's id):
   `hwlab target usb-port power-cycle --device esprom/usj-<mac> --arg dry_run=true`.
   It shows the hub and port, the USB device on it, every registered device
   at that port (several plugins' views of one chip are expected), serial
   nodes and whether another process holds them, and the refusals.
3. Switch: `hwlab target usb-port power-cycle --device … --yes
   --config allow_power_cycle=true --token power-cycle-usb-port
   [--arg off_ms=3000] [--arg settle_ms=10000]`. The port is switched off,
   kept off for `off_ms`, switched on (3 attempts; a port left off is
   reported with the uhubctl command that turns it on) and the device is
   awaited as a new enumeration, with the same USB serial number when it has one
   (`other_device` otherwise). Every cycle is journaled in
   `artifacts/usbhub/journal.jsonl`. When hwlab was killed during a cycle, the
   next plan of that port says so (`unfinished_cycle`).

The plugin's own `PowerSwitch.status` and `plan` can be called directly
(`hwlab invoke usbhub/<hub> PowerSwitch.…`); `power_cycle` cannot: it needs
an argument only the core sets after the `usb-power-cycle` checks
(`hwlab_core_checked`; callers' `hwlab_core_*` arguments are refused), so a
direct `invoke`/`device_invoke` is refused. `--arg expect_usb=VID:PID` and
`--arg expect_serial=…` given to `usb-power-cycle` are compared with the
device on the port. The open check covers both macOS nodes of a port
(`/dev/cu.*` and `/dev/tty.*`); when lsof is missing or fails the cycle is
refused unless `--arg allow_unchecked_serial_nodes=true`.

## Silicon Labs Wireless Starter Kit (`wstk`)

The `wstk` plugin talks to a WSTK mainboard (BRD4001A) natively; Simplicity
Commander and `silink` are not used. See [ADR 0037](adr/0037-wstk-native.md).

* **USB** (`wstk:<J-Link serial>`): any SEGGER J-Link (VID 0x1366) whose USB
  manufacturer is "Silicon Labs" or "Energy Micro". hwlab reads the kit
  firmware and board records (mainboard + radio board, serials, revisions)
  and streams the Advanced Energy Monitor over J-Link EMUCOM. The first device
  listing reads the board list (J-Link held ~80 ms, retried at most once a
  minute, skipped while a capture runs); `HWLAB_WSTK_LIST_IDENTIFY=0` turns
  that off. Properties link the same probe's `jlink`/`jlinknative` devices and
  the kit's VCOM `uart` device. Only kits whose mainboard carries the AEM
  (Wireless Starter/Pro Kit mainboards BRD4001, BRD4002) advertise
  `PowerMeasurement` and the capture capabilities (property `aem: yes`); an
  identified kit without one, such as the xG24 Explorer Kit BRD2703A, is
  listed with no capabilities (`aem: no`), and captures and `read_current` on
  it fail with `UNSUPPORTED_BY_ATTACHED_HW` before the AEM stream is
  requested. `PowerMeasurement.info` and `DebugProbe.reset` still work there.
* **Ethernet** (`wstk-net:<name>`): set `HWLAB_WSTK_HOSTS=lab=192.0.2.10,...`
  (or bare hosts). hwlab uses the admin console (TCP 4902, read-only command
  allowlist) and the Debug Channel (TCP 4905) for PTI. Not run on hardware.
* `HWLAB_WSTK_SIM=1` adds a synthetic kit `wstk:SIM`.

Capture config (`TimedCapture`): `mode: aem` (default) or `mode: pti`
(Ethernet only), `poll_ms` (Ethernet AEM polling, 20–10000, default 100),
`channel` (PTI channel to record when the trace does not carry it).

* **AEM over USB** streams 256-sample buffers at 10 kSa/s with one voltage per
  buffer. Output is `PowerBatch` events like `ppk2`, so `power_analyze`,
  `plot_render` and the timeline work unchanged. Kit time is mapped onto the
  host clock per buffer (gap-aware, duplicate buffers dropped). The kit's
  current accuracy and range switching were not checked against a reference
  load.
* **A USB capture holds the J-Link exclusively.** Do not run it while another
  tool is flashing or debugging through the same kit; `jlink`/`jlinknative`
  operations on that probe wait or fail until the capture ends.
* **Reset during a capture**: `DebugProbe.reset` (confirm; `hold_ms` 1–1000,
  default 20) pulses the kit J-Link's nRESET line. During a USB AEM capture it
  goes through the capture's own connection, so the stream continues; markers
  `target_reset`/`target_reset_release` go on the timeline and the result says
  whether the AEM current shows the reset (`reset_observed`, currents before
  and during, `aem_lag_ms`, `recovery_ms`). Use it as an experiment step (or
  `device_invoke` on the MCP server running the capture); another process is
  refused while the capture holds the probe. No SWD attach is made. On a
  BRD4001A + BRD4187A the AEM samples were stamped 19–33 ms late relative to
  the reset markers ([ADR 0042](adr/0042-wstk-reset-during-aem-capture.md)).
* **AEM over Ethernet** polls `aem current`/`aem voltage` on the admin console:
  low rate (≤ 50 Sa/s), for trends only.
* **PTI** needs target firmware that enables Packet Trace (RAIL apps and
  Simplicity Studio Zigbee/OpenThread projects with the PTI component do;
  custom firmware must configure the PTI pins). PTI shows only what the
  target's own radio sends and receives. Frames are written to pcapng with
  the 802.15.4 TAP link type used by `nrf802154`.
* All methods but `DebugProbe.reset` are `DANGER_SAFE` and read-only:
  `PowerMeasurement.info`, `read_current` (one AEM buffer over USB, one admin
  read over Ethernet), `admin_read` (Ethernet, allowlisted commands only),
  `PacketCapture.pti_status`.
  hwlab never sends admin `target …`, `sys reset`, `dbg mode` or `aem calibrate`:
  on the test kit an admin `target status` made the board controller
  re-enumerate.

```sh
hwlab devices                                   # wstk/wstk:<serial> with board properties
hwlab invoke wstk/wstk:<serial> PowerMeasurement.read_current
hwlab run wstk-aem.yaml                         # devices: {aem: {plugin: wstk, device: "wstk:<serial>"}}, duration 5s
hwlab run --yes wstk-boot.yaml                  # + steps: [{at: 500ms, device: aem, call: DebugProbe.reset}]: boot current
```
