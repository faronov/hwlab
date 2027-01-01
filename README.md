# hwlab

`hwlab` is a hardware-experimentation platform, not a collection of vendor
wrappers. Any source of physical signal, debug event or network packet — a
power profiler, a logic analyzer, an 802.15.4 sniffer, a debug probe — can be
placed on **one shared timeline**, correlated, plotted, replayed without
hardware and queried by an AI assistant through **MCP**.

```
 power ──┐                       ┌── CLI  (hwlab run / plot / replay …)
 digital ─┤  plugins (gRPC,      │
 packets ─┼─ out-of-process) ──► core ──► session ──► MCP server (stdio)
 debug  ──┘  unix socket         │  unified timeline  └── plots (SVG/PNG)
                                 └── replay (no hardware)
```

Typical question it answers: *"Which packet was on the air when the DUT's
current jumped to 16 mA, and how long did the burst last?"*

Implemented in Go with a native-first design; CLI and MCP share the same
service/core. Linux is the primary platform. Hardware-support claims below
refer to recorded evidence, not blanket validation of every adapter or target.

## Status — Milestone 1

| Area | State |
|---|---|
| Core: timeline, storage, correlation, analysis, plots, replay, policy, experiment engine | working, tested |
| CLI and MCP server (stdio) | working, tested |
| `fake` plugin (power, logic, 802.15.4 radio, debug) | working — drives CI and the integration test |
| `ppk2` plugin (Nordic PPK2, pure Go) | **validated on real hardware**: ampere and source modes, 10 min at 100 kSa/s with no drops, reconnect — see [docs/notes/phase2-ppk2-results.md](docs/notes/phase2-ppk2-results.md). Calibration against a known load is not yet checked |
| `psp` plugin (GW Instek PSP-2010 / PSP-405 / PSP-603 over RS-232, control-only `PowerSource`) | status, readback-verified voltage/current/power limits and output on/off with CONFIRM, entry-level model and DTR/close-policy config with confirmation, `HWLAB_PSP_HOSTS` discovery, opt-in `off_on_close`; **real-hardware-partial validation on one PSP-2010 — status, safe control cycle, deferred commands, offsets, timing, DTR, format switching, EEP recall gap and unplug/replug probes documented in [results](docs/notes/psp-2010-results.md); non-interactive suite rerun with the updated plugin on 2026-12-27; PSP-405/603 and readback capture unverified; [ADR 0053](docs/adr/0053-psp-2010-power-supply.md)** |
| `lpm01a` plugin (ST X-NUCLEO-LPM01A "PowerShield") | supplies a target with 1.8–3.3 V and measures only what it supplies: dynamic capture up to 100 kSa/s, one averaged static value, target power with CONFIRM. **Written from ST's manuals and tested against a simulator only; not yet run on a real board** — see [docs/hardware.md](docs/hardware.md#st-x-nucleo-lpm01a-powershield-lpm01a), [ADR 0055](docs/adr/0055-lpm01a-powershield.md) |
| `nrf802154` plugin (Nordic 802.15.4 sniffer) | **validated on real hardware** (nRF52840 DK): channel scan, pcapng/TAP capture, optional tshark decode; guarded, audited transmit with the zigbee-rs radio lab firmware and PCA10059 open-bootloader DFU are **tested against simulators only** — see [docs/hardware.md](docs/hardware.md) |
| `cc2531` plugin (TI CC2531 USB 802.15.4 sniffer, native Go USB) | **validated on real hardware** (CC2531 dongle with TI Packet Sniffer firmware): discovery, channel capture, pcapng/TAP export, optional tshark decode, channel scan; **receive-only — no firmware flashing, injection planned with Bumblebee firmware in Phase 2**; absolute timing accuracy unverified — see [ADR 0054](docs/adr/0054-cc2531-sniffer.md), [results](docs/notes/phase-cc2531-sniffer-results.md), [docs/hardware.md](docs/hardware.md) |
| `jlink` plugin (`jlink-segger`: SEGGER J-Link via `JLinkExe`, RTT) | implemented via `JLinkExe`; **validated on two real probes (a J-Link OB and a SAM-ICE) with an nRF52840 and an EFR32MG1P: enumeration, selection by serial, connect, memory read, halt/resume/reset, registers, RTT data; writes unverified. FlashProgramming info/read/verify/backup/erase/program/restore with the same gating as `stlink` (token, `allow_*`, verified backup), tested against a simulated Commander; on hardware only an equivalent hand-written halted 1 MiB double read of an EFR32MG21; erase/program/restore never run on hardware** — see [ADR 0012](docs/adr/0012-jlink-debugprobe.md) |
| `jlinknative` plugin (`jlink-native`, pure Go J-Link USB) | **validated on a real SAM-ICE class probe with an EFR32MG1P, no SEGGER process or library**: SWD, full Cortex-M debug (halt/resume/registers/SRAM/100 steps/breakpoints/watchpoint hit/resets), reconnect, unplug/replug, target-memory RTT identical to `jlink-segger`; JTAG implemented but untested, reset pin unsupported on the attached board, nRF52840 and multi-probe not yet run — see [ADR 0034](docs/adr/0034-native-jlink.md), [results](docs/notes/phase-native-jlink-results.md) |
| `saleae` plugin (Logic 2 automation API) | digital/analog capture, SPI/I2C/UART analyzers, `.sal` + CSV artifacts, replay; **digital capture + UART/I2C analyzers validated on a real original Saleae Logic; analog and real-bus protocol decoding unverified** — see [ADR 0015](docs/adr/0015-saleae-logic2.md) |
| `ccdebugger` plugin (TI CC-Debugger, native Go USB backend + optional cc-tool) | **read/debug validated on real hardware** (CC2530): native identify, lock/IEEE/info page, registers, SFR, XDATA scratch write, halt/resume, breakpoint, step, 256 KB flash read and CRC verify (matching cc-tool); native chip/page erase, program and config write are implemented but **hardware-unverified** (simulator only); generic `hwlab target ...` commands — see [ADR 0018](docs/adr/0018-native-ccdebugger.md) |
| `ftdi` plugin (generic FTDI/MPSSE/JTAG probe, native Go usbfs; Sipeed BL702 profile) | **USB transport and MPSSE validated on a real SIPEED JTAG Debugger (0403:6010, FT2232D emulation); JTAG target scan implemented but untested (no target attached)**; capabilities JTAGTransport, JTAGScan, TargetIdentify only; no OpenOCD, Python or CGO — see [ADR 0028](docs/adr/0028-native-ftdi-mpsse-jtag.md) |
| `espusbjtag` plugin (Espressif native USB Serial/JTAG, native Go usbfs + generic JTAG + RISC-V Debug Module or Xtensa On-Chip-Debug + native SPI1 flash driver) | **validated on a real ESP32-C6 (303a:1001)**; **ESP32-S3 (Xtensa LX7, two TAPs) validated in ROM download mode**: halt/resume/step, registers, memory read, SRAM write+restore, hardware breakpoints, flash info/read/backup/verify, one-sector erase+program and full restore over SPI1 through the halted core (no reset after programming; core 1 and core reset simulator-only; see [ADR 0038](docs/adr/0038-xtensa-esp32s3.md)); ESP32-H2 has its own chip profile (selected only when JTAG IDCODE and ROM word both match; image chip id and watchdog map per chip; unknown chips refused) — H2 flash/reset hardware results are in docs/support-matrix.md; **ESP32-C5 validated on a real v1.0 board over macOS** (two-TAP chain, HP-core TAP addressed; identify, flash info/read, 8 MiB backup, program+verify, restore, system/SoC reset; download-mode flash attach untested); scan, core identification, halt/resume/step, registers, SRAM write+restore, hardware breakpoints, hart/system/SoC reset with re-enumeration (system/SoC now need `allow_usj_wedge=true`: they can wedge the host's USB, [ADR 0044](docs/adr/0044-usj-reset-guard.md)), physical unplug/replug, flash geometry/read/backup/erase/program/verify/restore with a boot + debug + restore cycle; hart 1 reports unavailable; app/chip erase simulated only; no eFuse access; destructive operations need `--yes`, plugin tokens, `allow_*` settings and a verified backup; CDC serial stays with `cdc_acm`; no OpenOCD, esptool, ESP-IDF, Python or CGO — see [ADR 0029](docs/adr/0029-espressif-usb-jtag-riscv-dm.md), [ADR 0030](docs/adr/0030-esp32c6-flash-and-debug.md) |
| `stlink` plugin (ST-LINK/V2 `0483:3748`, native Go usbfs + SWD + generic Cortex-M layer + STM32 F1 flash (real) + F4 flash (simulator) + STM32WB55 flash and coprocessor FUS (real) layers) | **validated on a real ST-Link V2 with an nRF52840 and an STM32F1 (Cortex-M3) target**: discovery by USB serial, identify, halt/resume, registers, SRAM write+restore, single-step, FPB breakpoints, DWT watchpoint, system/core reset, reconnect, two physical unplug/replug cycles; **native STM32F1 flash is REAL_HW_VERIFIED (two identical backups, page erase, program, verify, boot, restore, hash equal); **STM32WB55 flash and FUS are REAL_HW_VERIFIED on an STM32WB5MM-DK (ST-LINK/V2-1): FUS 1.1.1 → 1.2.0, BLE stack deleted, 802.15.4 MAC 1.24.0 installed and started, with the secure area never touched ([ADR 0039](docs/adr/0039-stm32wb-flash-and-fus.md), [phase 29](docs/notes/phase29-stm32wb-fus-results.md))**; STM32F4 flash is simulator-only; full-chip erase/MER and option bytes not exercised**; NRST pin reset not wired/observed; JTAG, SWO and V1/V3 not verified; destructive flash operations need `--yes`, tokens, `allow_*` and a fresh verified backup; no OpenOCD, STM32CubeProgrammer, st-flash, libusb, Python or CGO — see [ADR 0031](docs/adr/0031-native-stlink-cortexm.md), [phase 20](docs/notes/phase20-stlink-results.md), [phase 21](docs/notes/phase21-stlink-stm32f1-results.md) |
| `uart` plugin (generic serial transport) | open, configure and **TX validated on a real port** (nRF52840 DK VCOM); RX, flow control and stop bits validated over a pty/fakes only; no real RX yet — see [ADR 0017](docs/adr/0017-generic-uart.md) |
| `can` plugin (CAN / CAN-FD, SocketCAN + virtual bus) | frame model, capture, pcapng (link type 227, decoded by tshark) and replay **tested with a synthetic virtual bus only; real SocketCAN/vcan/adapters unvalidated (no hardware)** — see [ADR 0019](docs/adr/0019-generic-can.md) |
| `scpi` plugin (SCPI over TCP/serial/USBTMC; oscilloscope semantics; Rigol, Siglent and Tektronix DPO2000B/DPO2024B profiles) | raw SCPI, scope control, waveform capture/export, plot and replay **DPO2024B single- and multi-channel (CH1-CH4) capture, waveform, screenshot and measurements validated on one DPO2024B v1.56; other models unverified; Rigol/Siglent synthetic only** — see [phase 0](docs/notes/scpi-tektronix-dso20xx.md), [phase 6](docs/notes/scpi-dpo2024b-results.md) and [ADR 0020](docs/adr/0020-generic-scpi.md) |
| `xds110` plugin (TI XDS110, native Go usbfs, shared ADIv5 + Cortex-M layers) | DebugProbe + MemoryAccess. **Probe side real-hardware verified on a standalone LP-XDS110ET with no target attached** (USB identity, firmware, clocks, empty-chain JTAG scan, CDC/HID coexistence, BUSY, unplug/replug); **native SWD debug verified on a user-owned CC2340 (Cortex-M0+): halt/resume, register and SRAM read/write, 100 steps, 4 hardware breakpoints, reset and reset-and-halt through the SACI boot ROM without a power cycle, flash backup / chip erase / program / verify / restore (CC23xx layer, [phase 26](docs/notes/phase26-cc2340-saci-flash.md), SWD up to 10 MHz); no DWT on that core (UNSUPPORTED_BY_ATTACHED_HW); target power switch UNSUPPORTED_BY_ATTACHED_HW on the LP-XDS110ET (3V3 pin is the probe rail via jumper P9, [phase 27](docs/notes/phase27-lp-xds110et-target-power.md), [ADR 0033](docs/adr/0033-power-switch.md)); dormant SW-DP after power-on is woken automatically on both `xds110` (OCD_PATHMOVE) and `cmsisdap`, [note](docs/notes/cc2340-dormant-swd-wake.md); EnergyTrace range 0 PROTOCOL_PARTIAL (native clean-room decoder, 256 kSPS current only, gated by `allow_target_power`, accuracy not verified against a load)**; target-memory RTT (`rtt_info`, RTT capture with `stream: rtt`) **verified on hardware on the CC2340** (`rtt_write` simulator-tested only) — see [docs/xds110.md](docs/xds110.md), [phase 24](docs/notes/phase24-xds110-results.md), [phase 25](docs/notes/phase25-cc2340-m0plus-acceptance.md), [ADR 0032](docs/adr/0032-cc23xx-target-layer.md) |
| `cmsisdap` plugin (CMSIS-DAP probes, native Go v2 bulk/v1 HID, shared ADIv5 + Cortex-M layers) | DebugProbe + MemoryAccess. **Probe side real-hardware verified on a BL702-DAPLink with no target attached** (DAP_Info, SWD/JTAG connect, clocks, CDC coexistence, BUSY, 2 unplug/replug cycles); **target operations (SWD, identify, halt/resume, registers read/write, memory read/write, 100 steps, hardware breakpoints, reset, CC23xx SACI flash backup/erase/program/verify/restore) and v1 HID verified on a CC2340 through the LP-XDS110ET HID interface; the BL702-DAPLink itself has not had a target; no SWO/JTAG debug**; target-memory RTT (`rtt_info`, `rtt_write`, RTT capture) implemented and simulator-tested, **not yet verified on hardware** — see [ADR 0021](docs/adr/0021-cmsis-dap.md), [phase 22](docs/notes/phase22-cmsisdap-results.md) |
| `telink` plugin (Telink SWire programmer, native Go SWS stack, TLSR825x family) | DebugProbe + MemoryAccess + FlashProgramming (attach, halt/resume/step/reset, breakpoint, registers, memory, flash read/verify/erase/program with factory-data protection) **validated on one real board: identify, memory/flash read, halt/resume, reset/attach, full-flash backup, sector program with readback verify, restore from backup, single-step, 3 hardware breakpoints with hit detection, whole-image program + restore with journals, SRAM write on a stalled core, `MemoryAccess.watch` sleep/wake tracking of a deep-retention sleeper with prime-on-wake; flash modification needs a verified protection map, a halted CPU and a board-matched backup; PC write unsupported by the hardware** — see [ADR 0023](docs/adr/0023-telink-swire.md), [debug results](docs/notes/telink-debug-hardware-results.md), [watch results](docs/notes/telink-watch-retention-hardware-results.md) |
| `bflb` plugin (Bouffalo BL702 boot-ROM ISP over the chip's own USB, native Go + vendor `eflash_loader` RAM helper) | TargetIdentify + FlashProgramming (identify, backup, program, verify, restore, reset). **Validated on one XT-ZB1 DevKit over USB: ROM identify, helper load, full-flash backup, erase / program / chip-side SHA verify of a zigbee-rs image (the firmware booted), reset; restore and the UART path not run on hardware; the vendor helper loses USB frames of 64 bytes or more, so writes go in 55-byte frames** — see [ADR 0036](docs/adr/0036-bflb-native-isp.md), [results](docs/notes/bflb-bl702-usb-isp-results.md) |
| `stm32dfu` plugin (STM32 ROM USB DFU bootloader `0483:df11`, DfuSe, native Go control transfers) | DebugProbe + TargetIdentify + MemoryAccess (read; write to SRAM1 only) + FlashProgramming for STM32WB5x user flash below SFSA (info, read, backup, erase, program, verify, restore, fus_info, leave to a checked vector table in flash or SRAM1) with the `stlink` gating (tokens, `allow_*`, verified backup tied to SFSA; read-only when SFSA is ambiguous; mass erase, read unprotect and option bytes never sent). **Simulator only; not validated on hardware** — see [ADR 0040](docs/adr/0040-stm32-dfuse-rom-bootloader.md) |
| `tibsl` plugin (TI CC13xx/CC26xx/CC2538 ROM serial bootloader over a UART, native Go; passive discovery of CP210x/CH34x/FTDI/XDS110 bridges with stable USB ids; DTR/RTS or manual entry) | TargetIdentify + MemoryAccess (read) + FlashProgramming (info, ccfg_info, read, verify, backup, erase, program, restore, reset): changed sectors only, ROM CRC32 verify, verified backup, tokens, CCFG sector as a protected region with a lockout check. **Read paths and program verified on a CC2652P dongle; erase/restore simulator only** — see [docs/hardware.md](docs/hardware.md#ti-cc13xxcc26xxcc2538-rom-serial-bootloader-tibsl) |
| `esprom` plugin (Espressif serial bootloader: ROM download mode + vendored esp-flasher-stub (Apache-2.0 OR MIT), native Go; ESP32 on USB-UART bridges with the classic DTR/RTS auto-reset, the ESP32-H2 behind the zigbee-rs-hub S3 bridge, USB-Serial/JTAG ports; passive discovery) | TargetIdentify + FlashProgramming (identify, info, read, verify, backup, erase, program, restore, reset): line-only reset (`mode=run|bootloader`, also the USB-Serial/JTAG chip reset without ROM), changed 4 KiB sectors only, chip MD5 verify, lost-block restart, whole/partition/range restore, verified backup, tokens, `allow_*`, protected bootloader/partition table/non-app partitions (`confirm_protected`), journal. **Verified on a SONOFF Dongle Max (ESP32-D0WDR2-V3: identify, info, verify, 16 MiB backup read twice + chip MD5, resets; read-only) and on the Thread BR board (ESP32-H2 behind the S3 bridge: identify, info, 4 MiB backup, program into ota_1, whole-flash restore, run reset; ESP32-S3 over USB-Serial/JTAG: identify and the line-only chip reset with re-enumeration) and on an ESP32-C5 v1.0 and an ESP32-S31 v0.0 over their USB-Serial/JTAG (C5: identify, 8 MiB backup, raw program, region erase, restore; S31: identify, 16 MiB backup, raw program, region erase and partition restore in its scratch partition); app/chip erase, the FLASH_DATA block restart and region restore simulator only** — see [ADR 0041](docs/adr/0041-esp-rom-serial-bootloader.md), results: [Dongle Max](docs/notes/esprom-sonoff-dongle-max-results.md), [Thread BR](docs/notes/esprom-thread-br-results.md), [ESP32-S31](docs/notes/esprom-s31-results.md) |
| `jn516x` plugin (NXP JN516x serial bootloader over a UART: JN5169, JN5168/JN5164/JN5161; native Go; passive discovery of CP210x/CH34x/FTDI/PL2303 bridges; DTR/RTS (direct, inverted, crossed circuits) or manual entry) | TargetIdentify + MemoryAccess (read) + FlashProgramming (info, read, verify, backup of flash and EEPROM/PDM, erase, program of changed sectors only, restore, reset, OTP customer MAC). **Tested against a synthetic bootloader only; no JN516x has been connected yet.** EEPROM access needs NXP's flash programmer extension supplied by the user — see [docs/hardware.md](docs/hardware.md#nxp-jn516x-serial-bootloader-jn516x) and [ADR 0045](docs/adr/0045-jn516x-serial-bootloader.md) |
| `usbhub` plugin (USB hub per-port power switching through uhubctl, an external program) + core op `usb-power-cycle` | PowerSwitch (status, plan, power_cycle): power-cycle the hub port a registered device sits on; refused unless the hub declares per-port switching (ppps), nothing else is on the port (no hub below it, no other registered device, no device without a location that has the same USB id) and no serial node of it is open; `dry_run=true` shows hub, port and every affected device; `allow_power_cycle`, token `power-cycle-usb-port`, journal. **Run on a macOS host with one USB 3 hub: dry run and port power cycles with re-enumeration; whether VBUS is removed is not measured (`rail_state: unverified`)** — see [ADR 0043](docs/adr/0043-usb-port-power.md), [results](docs/notes/usbhub-port-power-results.md) |
| `wstk` plugin (Silicon Labs Wireless Starter Kit BRD4001A: AEM energy, PTI packet trace; native Go over the kit's J-Link EMUCOM channels or Ethernet) | PowerMeasurement + VoltageMeasurement + TimedCapture + LiveRawStream (USB and Ethernet), PacketCapture + ArtifactExport (Ethernet PTI). **USB validated on one BRD4001A + BRD4183A: discovery with board list, 10 kHz AEM current/voltage captures (5 s, 50,000 contiguous samples) through `hwlab run`/analyze/plot; `DebugProbe.reset` (nRESET) during a capture through the capture's own connection, seen in the current on a BRD4187A ([ADR 0042](docs/adr/0042-wstk-reset-during-aem-capture.md)). Ethernet (admin console, PTI to pcapng) tested only against synthetic streams: no kit on the LAN and no PTI-emitting firmware; no PTI over USB** — see [ADR 0037](docs/adr/0037-wstk-native.md), [results](docs/notes/wstk-native-results.md) |
| `picoscope` plugin (PicoScope oscilloscopes, block mode; backend seam) + `hwlab waveform measure` | Oscilloscope + AnalogCapture: channels, ranges, timebase, trigger, block acquire, measurements, bounded waveform envelope, CSV artifact, replay **tested with a SYNTHETIC scope only; no PicoSDK driver is built in and no PicoScope was ever connected** — see [ADR 0024](docs/adr/0024-picoscope.md) |
| `usbcap` plugin (USB packet capture at URB level; Linux usbmon) + `hwlab usb analyze` | USBPacketCapture: usbmon-layout packets, pcapng (link type 220), offline control/HID/CDC/DFU/MSC decoding, **capture level: URB / host-controller observation (not a physical bus-level USB analyzer); live usbmon: unverified**; replay **tested with synthetic data and usbmon text files only; the live usbmon backend was never run (no root/debugfs on the dev host) and there is no bus-level analyzer backend** — see [ADR 0025](docs/adr/0025-usb-packet-capture.md) |
| `modbus` plugin (Modbus RTU over the generic UART, Modbus TCP) | master reads/writes, polling capture, offline `hwlab modbus decode` of recorded buses **tested against a synthetic slave and replay only; no real device** — see [ADR 0022](docs/adr/0022-modbus.md) |
| Recorded experiment steps / control devices (command-response probes in a run) | working, tested — see [ADR 0014](docs/adr/0014-steps-and-control-devices.md) |
| Everything else | see [ROADMAP.md](ROADMAP.md) |

## Build

Requires Go (see `go.mod`). `protoc` is only needed to regenerate the API
(`make proto`); generated code is committed.

```sh
make build          # bin/hwlab + bin/hwlab-plugin-{fake,ppk2,nrf802154,cc2531,saleae,jlink,jlinknative,ccdebugger,ftdi,espusbjtag,stlink,xds110,uart,can,scpi,cmsisdap,modbus,telink,picoscope,usbcap,bflb,wstk,stm32dfu,tibsl,esprom,jn516x,usbhub,lpm01a}
make test           # go test ./...
make race           # go test -race ./...
```

`make build` records its exact outputs and SHA-256 digests in
`bin/.hwlab-build-ownership` (requires `sha256sum`). `make clean` removes only
those registered, unchanged files; modified outputs, neighboring files and
directories without an ownership manifest are retained.

Plugins are separate executables named `hwlab-plugin-<id>`. They are found in
`--plugin-path`, `$HWLAB_PLUGIN_PATH`, `~/.hwlab/plugins`,
`/usr/local/lib/hwlab/plugins` and next to the `hwlab` binary, so running from
`bin/` just works.

> cgo: the core and every plugin build with `CGO_ENABLED=0` on linux and
> windows. On darwin only `ppk2`, `nrf802154` and `lpm01a` need cgo, and only to identify
> the device by USB VID/PID (`go.bug.st/serial/enumerator` calls IOKit); serial
> I/O itself is pure Go. `uart`, `modbus`, `scpi` and `telink` used to inherit
> that through a shared helper and no longer do (without cgo, darwin port
> listing is a `/dev/cu.*` glob without VID/PID). Modbus TCP and SCPI TCP never
> needed it. `make check-cgo` cross-compiles all of this. Details:
> [ADR 0026](docs/adr/0026-cgo-audit.md).
>
> Native USB probes on macOS: `internal/usb` reaches IOKit through purego
> (no cgo, no libusb), so `jlinknative`, `xds110`, `cmsisdap` (v2 bulk only),
> `stlink`, `espusbjtag` and `ftdi` build and run there. Only `jlinknative` has
> been run on macOS, on one J-Link OB (discovery, probe info, SWD identify,
> memory reads, halt/resume); the others are untested on macOS. CMSIS-DAP v1
> (HID) and the native CC-Debugger stay Linux only. Details:
> [ADR 0035](docs/adr/0035-macos-iokit-usb.md).

## Workflow

Examples below use the built-in `fake` plugin, so they run anywhere. Set
`HWLAB_HOME` to keep sessions out of `~/.hwlab` while trying things:
`export HWLAB_HOME=/tmp/hwlab-home`.

### 1. Discovery

```sh
bin/hwlab plugins     # discovered plugins, versions, capabilities
bin/hwlab devices     # devices reported by every plugin
bin/hwlab status      # plugins, devices, running captures, latest session
```

### 2. Capture

Ad-hoc, synchronized capture on several devices (`ALIAS=PLUGIN[/DEVICE]`,
`--set ALIAS.KEY=VALUE` passes plugin configuration):

```sh
bin/hwlab lab capture --device pwr=fake/power0 --device rf=fake/radio0 \
    --set pwr.realtime=false --duration 1s
```

With real hardware, vendor shortcuts wrap the same engine:

```sh
bin/hwlab ppk2 capture --duration 30s --mode source --voltage 3300 --yes
bin/hwlab sniffer scan --dwell 1s                          # which channels are active?
bin/hwlab sniffer capture --channel 15 --duration 60s      # pcapng + timeline packets
```

A supply voltage is a *dangerous* setting and needs `--yes` (see
[Safety](#safety)). In `ampere` mode the PPK2 never drives the DUT supply. In
`source` mode the voltage is never assumed (`--voltage`, or `supply_mv` in an
experiment, in mV) and a capture that switched the DUT supply on switches it off
again when it ends; set `keep_dut_power: true` in the device config to keep it on
after a capture that succeeded. When anything fails after the power-on the
supply is switched off in any case, and the error says whether that worked.
"MAY STILL BE ON" means: disconnect the DUT. In `ampere` mode `--voltage` is the
calibration voltage and needs no confirmation.

The GW Instek PSP power supplies (`psp`, control-only) are configured with
`HWLAB_PSP_HOSTS=psu=/dev/ttyUSB0@2400,psp-603` (the model follows the
entry after a comma; GTL-232A-type RS-232 cable; DTR is asserted by default, `dtr:false` explicitly
deasserts it; PTY paths skip DTR control) or `HWLAB_PSP_FAKE=1` for a synthetic
device, then driven with `hwlab invoke psp/psu PowerSource.set_voltage --arg
mv=3300 --yes` or as control-device steps in an experiment. The model is part
of the configured entry so CLI/MCP calls use its limits directly. Device config
also accepts `baud`, `model` (`psp-2010`/`psp-405`/`psp-603`; overrides the
entry model), `timeout_ms`, `port`/`path`, `off_on_close`: `dtr` and
`off_on_close` are dangerous config keys requiring confirmation even for a
status-only experiment; a bare open with the default asserted DTR and
`off_on_close:false` needs no config confirmation. With `off_on_close: true`
close sends `KOD`,
verifies the output is off, and returns `MAY STILL BE ON` if it cannot
confirm; malformed `HWLAB_PSP_HOSTS` entries are reported as an error listing
the skipped entries, duplicate configured ports are refused, and config
`port`/`path` must name the selected entry's port. A second `OpenDevice` while
a supply is open is refused (`FailedPrecondition`). `set_voltage` is allowed
while the output is on but succeeds only when `V` readback confirms the
requested value; it is refused above the active voltage limit because
off-state readback would be clamped. The synthetic fake keeps its state across
transient calls in one plugin process. `status` is a one-shot snapshot;
continuous readback capture is deferred.
Remote mode locks the front panel until the `REM` key is pressed — see
[ADR 0053](docs/adr/0053-psp-2010-power-supply.md).

### 3. Experiment

An experiment is a YAML file: devices, duration, analysis and plots
([`examples/fake-experiment.yaml`](examples/fake-experiment.yaml)).

```sh
bin/hwlab run examples/fake-experiment.yaml
```

This creates a session containing the unified timeline, raw sample chunks,
a `.pcap` artifact, derived events (power rises/falls, digital edges) and the
plots listed in the file. Device keys other than `plugin`, `device` and
`requires` are passed to the plugin as its configuration.

Timed `steps` call device methods during the run. When a step fails, the normal
steps after it do not run and the experiment is `failed` (exit code 1). A step
can say otherwise:

```yaml
steps:
  - {name: optional, at: 1s, device: dbg, call: DebugProbe.info, continue_on_error: true}  # a failure is only a warning
  - {name: refused,  at: 2s, device: dbg, call: FlashProgramming.erase, expect_failure: true}  # negative test: has to fail
  - {name: resume,   at: 3s, device: dbg, call: DebugProbe.resume, always: true}  # cleanup: also after a failure or a stop
```

Ctrl-C or a stop never interrupts a running step, it drops the ones after it. A
step that takes longer than `duration` also keeps the captures running until it is
done, so a PPK2 does not cut the power during a flash write
([ADR 0050](docs/adr/0050-experiment-run-semantics.md)). File arguments of steps
(`path`, `backup`, …) are host paths relative to the working directory; a
missing parent directory is created (mode 0700) when it lies inside the working
directory or `<HWLAB_HOME>/artifacts`, and refused before the run starts
otherwise (also through `..` or a symlink). Over MCP the paths are confined to
the artifacts directory like every other file argument.

`--arg key=value` (`hwlab invoke`, `hwlab target`) reads the value as the
method's argument schema declares it: a string argument keeps the text exactly
as typed, so `--arg data=12345678` is the hex bytes `12 34 56 78`, never a
number; numeric and boolean arguments are parsed (`--arg length=64`). Byte
strings (`data`) are hex, two digits per byte; the J-Link plugins also accept
one leading `0x` and single separators (space, tab, `:`, `-`, `_`, `,`)
between groups of an even number of digits (`12:34:56:78`, `1234 5678`);
`1:2:3:4`, `-12` or `12::34` are refused.

### 4. Inspect, analyze, plot

```sh
bin/hwlab session list
bin/hwlab session info latest
bin/hwlab timeline latest --type packet,analysis.power_rise --from 10ms --to 20ms
bin/hwlab correlate latest --help           # packets around power rises
bin/hwlab analyze latest --nominal-voltage 3.3
bin/hwlab plot latest --from 10ms --to 18ms --log --format png -o first-tx.png
bin/hwlab explain latest --spike 3 --nominal-voltage 3.3   # packets, energy, timing interval
```

Plots draw min/max/mean envelopes per pixel column, so a 30 µs spike is never
averaged away, even on a long capture. A session reference is a path, an id, a
unique id prefix or `latest`. Add `--json` to any command for machine-readable
output. `explain` reports cross-device timing as an interval derived from each
device's clock bounds ([ADR 0011](docs/adr/0011-clock-uncertainty-and-explain.md)),
never as a nanosecond-accurate delta.

### 5. Replay without hardware

```sh
bin/hwlab replay latest                     # open read-only, print summary
bin/hwlab replay latest --plot out.svg
bin/hwlab replay latest --rerun             # push the recording through the
                                            # normal pipeline into a new session
bin/hwlab run my-experiment.yaml --replay SESSION   # `plugin: replay` devices
```

`--rerun` exercises ingest, analysis and plotting exactly like a live run, so
regressions in the analysis code can be tested against recorded captures.

### 6. MCP

```sh
bin/hwlab mcp --stdio
```

Client configuration (Claude Desktop, VS Code, Copilot CLI, …):

```json
{
  "mcpServers": {
    "hwlab": {
      "command": "/path/to/bin/hwlab",
      "args": ["mcp", "--stdio"],
      "env": { "HWLAB_HOME": "/path/to/hwlab-home" }
    }
  }
}
```

28 tools (`lab_status`, `device_list`, `target_op`, `job_status`, `capture_*`, `experiment_run`,
`timeline_*`, `artifact_*`, `capability_registry`, …) with structured error codes,
confined file paths, 64-bit address validation and a `--replay SESSION` mode.
See [docs/mcp.md](docs/mcp.md).

Design rules: raw samples are **never** returned over MCP (only summaries,
envelopes, events and plots; PNG plots are returned inline), result sizes are
capped, `capture_start` requires a duration, and dangerous operations require
`confirm: true`, which the assistant must only set after the user approved it.

Example prompt once connected: *"Run a 5 s capture on the fake power0 and
radio0 devices, then tell me what packet is closest to the first current rise
and plot 10–18 ms."*

## Safety

Plugins declare which configuration keys and methods are dangerous (for
example the PPK2 supply voltage or `PowerSource.set_voltage`). The policy layer
refuses them unless the caller confirmed: `--yes` on the CLI,
`confirm: true` on MCP. What has to be confirmed is what the configuration
does, defaults and aliases included, as the plugin describes it
([ADR 0048](docs/adr/0048-effective-configuration.md)). Plugins must also bound their own parameters.
Undeclared plugin methods are refused. Details:
[ADR 0004](docs/adr/0004-policy-and-confirmation.md).

## Writing a plugin

A plugin is any executable that prints `HWLAB-PLUGIN|2|unix|<socket>` on stdout
and serves the gRPC service in
[`proto/hwlab/plugin/v1/plugin.proto`](proto/hwlab/plugin/v1/plugin.proto).
In Go, use `pkg/pluginsdk`; [`plugins/fake`](plugins/fake) is the smallest
complete example. See [ARCHITECTURE.md](ARCHITECTURE.md) and
[CONTRIBUTING.md](CONTRIBUTING.md).

## Documentation

- [ARCHITECTURE.md](ARCHITECTURE.md) — design, protocol, storage, clock strategy, lifecycle, risks
- [ROADMAP.md](ROADMAP.md) — milestones and the device/protocol wishlist
- [CONTRIBUTING.md](CONTRIBUTING.md)
- [docs/adr/](docs/adr/) — architecture decision records

## License

Licensed under either of

- Apache License, Version 2.0 ([LICENSE-APACHE](LICENSE-APACHE))
- MIT license ([LICENSE-MIT](LICENSE-MIT))

at your option.

Exceptions:

- `plugins/ppk2/` is **not** covered by this grant yet. Its protocol codec was
  written after reading a GPL-2.0 implementation, and that provenance has not
  been cleared ([docs/licenses.md](docs/licenses.md)).
- `third_party/` and the code named in the `NOTICE` files keep their own
  licenses.

Unless you explicitly state otherwise, any contribution intentionally
submitted for inclusion in the work by you, as defined in the Apache-2.0
license, shall be dual licensed as above, without any additional terms or
conditions.
