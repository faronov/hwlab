# Support matrix

<!-- Generated: HWLAB_UPDATE_DOCS=1 go test ./internal/status. Do not edit by hand. -->

Implementation says what is written. Validation says the highest evidence that it works.
Code, fixtures and passing tests are not hardware validation.

- implementation: `complete` | `partial` | `skeleton` | `missing`
- validation: `untested` | `synthetic` | `replay` | `real-hardware-partial` | `real-hardware`
- dependency: `native` | `vendor-sdk` | `external-tool` | `optional-external-tool`
- replay fixture: `real` (recorded from hardware) | `synthetic` (generated) | `none`

| Plugin: backend | Implementation | Validation | Replay fixture | Dependency | CGO |
|---|---|---|---|---|---|
| bflb: native boot-ROM ISP over the chip's USB (or a UART) | complete | real-hardware-partial | real | vendor-sdk | no |
| can: SocketCAN (Linux) + virtual bus | complete | synthetic | synthetic | native | no |
| cc2340: internal/ti/cc23xx over internal/adiv5 + internal/cortexm; reached through native XDS110 and CMSIS-DAP HID | partial | real-hardware-partial | real | native | no |
| cc2531: TI Packet Sniffer firmware over USB (capture, scan, decode) | complete | real-hardware-partial | real | native | no |
| ccdebugger: native Go USB (CC Debugger 0451:16a2, SmartRF04DD 11a0:eb20) | partial | real-hardware-partial | real | native | no |
| ccdebugger: cc-tool fallback | complete | synthetic | none | optional-external-tool | no |
| cmsisdap: native Go CMSIS-DAP over Linux usbfs bulk (v2) and hidraw (v1), or macOS IOKit bulk (v2 only) + generic ADIv5 (internal/adiv5) + generic Cortex-M (internal/cortexm, shared with ST-Link) + JTAG chain scan (internal/jtag) + target-memory RTT (internal/rtt, simulator-tested) | partial | real-hardware-partial | real | native | no |
| esprom: native Go ESP serial protocol (SLIP, ROM + esp-flasher-stub v2.0.0 vendored, Apache-2.0 OR MIT) over plugins/uart ports; classic and USB-Serial/JTAG DTR/RTS sequences; passive discovery | complete | real-hardware-partial | synthetic | native | no |
| espusbjtag: native Go Espressif USB-JTAG transport (Linux usbfs or macOS IOKit) + JTAG + RISC-V DM (spec 0.13) or Xtensa OCD (ESP32-S3) + SPI1 flash driver over system bus access or a halted Xtensa core | partial | real-hardware-partial | real | native | no |
| fake: in-process simulation | complete | synthetic | synthetic | native | no |
| ftdi: native Go FTDI protocol (Linux usbfs or macOS IOKit) + MPSSE + JTAG | partial | real-hardware-partial | real | native | no |
| jlink: J-Link Commander + RTT telnet (jlink-segger) | complete | real-hardware-partial | real | external-tool | no |
| jlinknative: native Go J-Link over Linux usbfs or macOS IOKit + SWD bit sequences + generic ADIv5 (internal/adiv5) + generic Cortex-M (internal/cortexm) + target-memory RTT (internal/rtt) + JTAG chain scan (internal/jtag) | partial | real-hardware-partial | real | native | no |
| jn516x: native JN516x bootloader protocol over a UART (DTR/RTS or manual entry), passive USB-UART discovery | complete | synthetic | synthetic | native | no |
| lpm01a: PowerShield shell and binary stream over USB CDC | complete | synthetic | synthetic | native | linux/windows: no; darwin: only for VID/PID discovery (IOKit via go.bug.st/serial/enumerator) |
| modbus: native Modbus (RTU over serial, TCP) | complete | synthetic | synthetic | native | no (was inherited from plugins/uart on darwin; split by build tags) |
| nrf802154: nRF Sniffer for 802.15.4 over serial | complete | real-hardware-partial | real | native | linux/windows: no; darwin: only for VID/PID discovery |
| nrf802154: zigbee-rs radio lab firmware: PacketInjection (transmit) and firmware_info | complete | real-hardware-partial | synthetic | native | linux/windows: no; darwin: only for VID/PID discovery |
| nrf802154: Nordic Open USB DFU bootloader (serial DFU, dfu_program) | complete | synthetic | synthetic | native | linux/windows: no; darwin: only for VID/PID discovery |
| picoscope: simulated device | complete | synthetic | synthetic | native | no |
| picoscope: PicoSDK (ps2000a/ps5000a/…) | missing | untested | none | vendor-sdk | would need cgo or a purego loader |
| ppk2: native serial protocol | complete | real-hardware-partial | real | native | linux/windows: no; darwin: only for VID/PID discovery (IOKit via go.bug.st/serial/enumerator) |
| psp: vendor ASCII serial protocol over plugins/uart ports | complete | real-hardware-partial | synthetic | native | no |
| saleae: Logic 2 Automation gRPC | complete | real-hardware-partial | real | vendor-sdk | no |
| scpi: generic SCPI over TCP/serial | complete | synthetic | synthetic | native | no (TCP never needed cgo; serial is pure Go since the uart split) |
| scpi: Rigol profile | partial | synthetic | synthetic | native | no |
| scpi: Siglent profile | partial | synthetic | synthetic | native | no |
| scpi: Tektronix DPO2000B profile (DPO2024B) | partial | real-hardware-partial | synthetic | native | no |
| stlink: native Go ST-Link V2 protocol (Linux usbfs or macOS IOKit) + SWD/JTAG + generic Cortex-M (ADIv5 DP/MEM-AP, SCB, FPB, DWT) + STM32 F1 and WB55 (real silicon) and F4 (simulator only) flash layers + STM32WB coprocessor FUS | partial | real-hardware-partial | real | native | no |
| stm32dfu: native USB DFU 1.1 + ST DfuSe control transfers | complete | synthetic | synthetic | native | no |
| telink: native SWS/SWire over UART | complete | real-hardware-partial | real | native | no (was inherited from plugins/uart on darwin) |
| tibsl: native ROM bootloader protocol over a UART (DTR/RTS or manual entry), passive USB-UART discovery | complete | real-hardware-partial | synthetic | native | no |
| uart: serial (go.bug.st/serial) | complete | real-hardware-partial | real | native | no (device listing on darwin without cgo is a /dev/cu.* glob without VID/PID) |
| usbcap: usbmon text input | partial | synthetic | synthetic | native | no |
| usbcap: physical USB bus analyzer | missing | untested | none | vendor-sdk | n/a |
| usbhub: uhubctl (external program) + passive USB topology (internal/usb) + core op usb-power-cycle | complete | real-hardware-partial | synthetic | external-tool | no |
| wstk: native USB: J-Link EMUCOM channels of the kit's on-board J-Link (kit control 0x10000, AEM 0x10002) | partial | real-hardware-partial | real | native | no |
| wstk: native Ethernet: admin console (TCP 4902) and debug channel (TCP 4905) | complete | synthetic | synthetic | native | no |
| xds110: native Go XDS110 vendor protocol over Linux usbfs or macOS IOKit (interface 2) + generic ADIv5 (internal/adiv5) + generic Cortex-M (internal/cortexm) + JTAG chain scan (internal/jtag) + two-pin cJTAG with TI ICEPick routing and a JTAG-DP link (internal/ti/icepick, internal/adiv5/jtagdp, internal/ti/cc26xx) + target-memory RTT (internal/rtt); the wire protocol was reimplemented from observation of the real probe, OpenOCD xds110.c (GPL) and its pending two-pin cJTAG/ICEpick chip erase patches were read as a reference only | partial | real-hardware-partial | real | native | no |

## Details

### bflb — Bouffalo BL702 (boot-ROM ISP)

**native boot-ROM ISP over the chip's USB (or a UART)**

- implementation: complete; validation: real-hardware-partial; dependency: vendor-sdk (the vendor eflash_loader RAM helper from bflb-mcu-tool (HWLAB_BFLB_EFLASH_LOADER; not redistributed); bflb-mcu-tool itself is not called)
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | USB discovery | REAL_HW_VERIFIED | ffff:ffff BLIOT CDC Virtual ComPort of the XT-ZB1 (BL702, BOOT held at plug-in); no bytes written |
  | ROM identify | REAL_HW_VERIFIED | ROM 0x07020001, chip id/MAC read and CRC-checked, no sign/encrypt requirement |
  | helper load and start | REAL_HW_VERIFIED | 59,200-byte eflash_loader segment loaded through the ROM over USB and started in ~0.5 s; a resident helper is reused |
  | flash identify | REAL_HW_VERIFIED | JEDEC c22014 (1 MiB), MAC with CRC check |
  | flash read / backup | REAL_HW_VERIFIED | 1 MiB read twice in 3.6 s, both reads equal to the chip-side SHA-256 |
  | flash erase / program / verify | REAL_HW_VERIFIED | 205,392-byte zigbee-rs image erased (1.9 s), written (1.9 s) in 55-byte frames, chip-side SHA-256 equal; the firmware booted |
  | restore | SIMULATED_ONLY | same erase/write/SHA path as program; not run on the board |
  | reset | REAL_HW_VERIFIED | helper reset restarts the chip into the firmware; the ISP USB device may stay listed until replug |
  | UART ISP | IMPLEMENTED_UNTESTED | the same client with a UART sync length; not run (the board's CH340 port was not used for ISP) |

- verified:
  - USB discovery of the ROM ISP device
  - ROM boot info over USB
  - eflash_loader load and start over USB
  - flash JEDEC id and MAC
  - full-flash backup (two identical reads equal to the chip SHA)
  - program refused without a board-matched backup
  - erase, program and chip-side SHA verify of a whole firmware image; the firmware boots
  - verify after power cycle
  - reset into the firmware
- unverified:
  - restore on hardware
  - UART ISP
  - BL602/BL616 and other Bouffalo chips
  - the cause of the helper losing USB frames of 64 bytes or more (worked around)
- known gaps:
  - BL702 only
  - no chip erase, efuse or flash-protection commands
  - needs the vendor eflash_loader binary

### can — CAN bus (SocketCAN)

**SocketCAN (Linux) + virtual bus**

- implementation: complete; validation: synthetic; dependency: native
- verified:
  - virtual bus loopback
  - pcap export decoded by tshark
- unverified:
  - any real CAN adapter
  - CAN FD on a bus
- known gaps:
  - no USB-CAN adapter backend (slcan, gs_usb, PCAN) is written

### cc2340 — TI CC23xx target layer (SACI, CCFG, flash) shared by the xds110 and cmsisdap plugins; real target: a user-owned CC2340 (E104-BT55SP, DEVICEID 0x1BB8402F) on an LP-XDS110ET

**internal/ti/cc23xx over internal/adiv5 + internal/cortexm; reached through native XDS110 and CMSIS-DAP HID**

- implementation: partial; validation: real-hardware-partial; dependency: native (the xds110 or cmsisdap plugin and a debug probe on the SWD pins; UniFlash, Code Composer Studio, OpenOCD, Python and cgo are not used)
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | SWD | REAL_HW_VERIFIED | DPIDR 0x6BA02477 through both probes; clocks 100 kHz to 10 MHz stable on both (speed ladder, 0 failures) |
  | CFG-AP / SEC-AP / AHB MEM-AP discovery | REAL_HW_VERIFIED | AP0 AHB (IDR 0x84770001), AP1 CFG-AP (0x002E0001), AP2 SEC-AP (0x002E0000), identical through both probes |
  | SACI mailbox protocol | REAL_HW_VERIFIED | enter/leave SACI, DEVICESTATUS/BOOTSTA, CCFG and flash commands through both probes; entered both by nRESET and after SYSRESETREQ |
  | identify (Cortex-M0+, part, state) | REAL_HW_VERIFIED | CPUID 0x410CC601 (r0p1, ARMv6-M), DEVICEID 0x1BB8402F, raw PARTID 0x80012DDA (no marketing name is invented), boot state, flash and SRAM geometry |
  | ROM table | REAL_HW_VERIFIED | Cortex-M0+ SCS and BPU only; same through both probes |
  | halt/resume | REAL_HW_VERIFIED | halt, resume, status on the original and on the acceptance firmware through both probes |
  | register read | REAL_HW_VERIFIED | r0-r12, sp, lr, pc, xpsr, msp, psp, special; same through both probes |
  | register write | REAL_HW_VERIFIED | known values written, read back, restored exactly; PC and SP untouched |
  | memory read | REAL_HW_VERIFIED | SRAM, CPUID and flash through both probes; byte-identical |
  | memory write | REAL_HW_VERIFIED | SRAM scratch: 8/16/32-bit and aligned boundaries, invalid accesses refused, exact restore; no flash written this way |
  | single-step | REAL_HW_VERIFIED | 100 steps per probe, halt-confirmed, mixed 16/32-bit instruction lengths |
  | breakpoint (FPB) | REAL_HW_VERIFIED | 4 code comparators, rev 0; hits verified on the acceptance firmware (5 hits per probe with the counter advancing), through both probes |
  | watchpoint (DWT) | UNSUPPORTED_BY_ATTACHED_HW | ROM table has no DWT; DWT_CTRL reads 0 (NUMCOMP 0) |
  | external JTAG debug | UNSUPPORTED_BY_ATTACHED_HW | the CC23xx debug port is SWD only |
  | reset | REAL_HW_VERIFIED | hardware (nRESET), SYSRESETREQ, with halt: 50 reset/reconnect loops per probe, 0 failures, DPIDR/CPUID/vector table identical every time; no power cycle used |
  | reset-and-halt | REAL_HW_VERIFIED | 3 times on the acceptance firmware: pc equals the reset handler, then runs; also inside the 50-loop test |
  | power-cycle recovery | NOT_IMPLEMENTED | needs an external PowerSwitch provider (ADR 0033); the probe's SET_SUPPLY does not switch the LP-XDS110ET 3V3 pin, so no recovery path through the probe exists |
  | CCFG parse | REAL_HW_VERIFIED | valid CCFG of the real chip parsed with all CRCs checked, permissions and debug authorization decoded; never logs die ID, user record, password or hash |
  | flash geometry | REAL_HW_VERIFIED | 512 KiB, 256 sectors of 2 KiB, 2 banks, 16-byte program granule |
  | flash backup | REAL_HW_VERIFIED | whole 512 KiB read through both probes, identical, SHA-256 verified, artifact with manifest, mode 0600 |
  | chip erase | REAL_HW_VERIFIED | SACI ERASE_CHIP on the real chip (18 ms), blank verified; needs token, --yes, permissions and a verified backup |
  | flash program (MAIN) | REAL_HW_VERIFIED | acceptance firmware programmed and CRC-verified through XDS110, original firmware restored through CMSIS-DAP; boot, debug and reset verified in between |
  | flash program (pipelined) | NOT_IMPLEMENTED | only the plain SACI program command is implemented |
  | flash verify | REAL_HW_VERIFIED | readback compare and SACI CRC through both probes |
  | CCFG program | IMPLEMENTED_UNTESTED | implemented and simulated; no real CCFG write was done on purpose (a wrong CCFG can lock the chip) |
  | flash restore | REAL_HW_VERIFIED | original image restored through CMSIS-DAP, 512 KiB read back byte- and SHA-256-identical to the backup, CCFG unchanged |
  | XDS110 transport | REAL_HW_VERIFIED | every capability above |
  | CMSIS-DAP transport | REAL_HW_VERIFIED | every capability above (flash program only through the restore path) |
  | ROM serial bootloader | NOT_IMPLEMENTED | architecture boundary: documented, not implemented |

- verified:
  - SACI entry by nRESET and by SYSRESETREQ, reset/reconnect loops, identify, CCFG parse
  - flash backup, chip erase, program, verify, restore with exact restoration, on the real chip
  - the same results through the native XDS110 and the CMSIS-DAP HID backends (cross-backend comparison clean)
  - speed ladder 100 kHz to 10 MHz stable on both probes
- unverified:
  - power-cycle recovery (no PowerSwitch provider yet)
  - CCFG write on hardware
  - other CC23xx parts
- known gaps:
  - after SYSRESETREQ the SWD clock must be 400 kHz or lower until the first SACI exchange is done: 600 kHz and above left the SACI mailbox stuck. Empirical, cause not understood
  - neither probe reports the clock it really generates
  - pipelined program and flash protection (flashProt, chipEraseRetain) offsets are not implemented / decoded
  - flash program through CMSIS-DAP was exercised only as the restore

### cc2531 — TI CC2531 USB 802.15.4 sniffer

**TI Packet Sniffer firmware over USB (capture, scan, decode)**

- implementation: complete; validation: real-hardware-partial; dependency: native (CC2531 USB dongle already flashed with TI SmartRF Packet Sniffer firmware (not provided or flashed by hwlab); udev access to 0451:16ae)
- verified:
  - USB discovery and topology identity of a real CC2531 dongle (0451:16ae, interface 0, bulk IN 0x83, no serial)
  - live TI control protocol: identity, power-on, ready polling, configure, channel, start/stop and power-off; a 137 s protocol capture crossed the 32-bit timer rollover (1797 data records, 65 tick records)
  - channel capture via the plugin/CLI: 3 s on channel 11 recorded 41 packets into a Wireshark-readable 802.15.4 TAP pcapng with channel/RSSI/LQI; one bad-CRC frame retained and warned
  - optional tshark decoding: a 2 s capture produced 18 packet events and 11 decoded timeline events; missing tshark is non-fatal
  - channel scan: channel 11 reported active with RSSI/LQI, channel 23 inactive; CLI --plugin cc2531
  - combined real session with XDS110 EnergyTrace (0451:bef3) on channel 15: 2,560,000 current samples at 256 kSPS, 7 CC2531 packet events and 4 decoded events, pcapng TAP channel 15; both clock bounds reported and explain kept cross-device ordering undetermined
  - repeated cycles: 15 consecutive channel-15 captures completed with artifacts and a following scan succeeded
  - full 137 s plugin capture crossed the 32-bit timer wrap (319 packets; raw 4259028865 -> 21695541, extended continued to 4316662837; session and pcapng timestamps monotonic)
  - software USB reset and physical unplug/replug during capture both produced explicit errors, kept partial artifacts, released the interface and recovered on a subsequent capture; unplug re-enumerated at a new USB address with the same topology id
  - sanitized recorded channel-11 session fixture (41 packets, one bad CRC, clock bounds) replays offline through timeline and pcapng with no plugin or hardware
  - protocol/parser/simulator and plugin tests; make test, make race and make check-cgo pass
- unverified:
  - absolute timestamp accuracy against a reference clock (unknown USB transit latency)
  - persistent TI sniffer firmware error-state induction (no safe deterministic trigger; unplug/replug and software USB reset recovery were exercised instead)
  - Killerbee-compatible Bumblebee firmware capture/injection (Phase 2)
  - macOS and Windows transports
  - second dongle model or CC2531 firmware other than TI SmartRF Packet Sniffer
- known gaps:
  - TI Packet Sniffer firmware is receive-only; PacketInjection is not exposed in Phase 1
  - firmware must be flashed outside hwlab; the plugin never flashes or replaces it
  - tshark is an optional external decoder
  - hardware frame loss is not measured

### ccdebugger — TI CC-Debugger / CC2530 debug interface

**native Go USB (CC Debugger 0451:16a2, SmartRF04DD 11a0:eb20)**

- implementation: partial; validation: real-hardware-partial; dependency: native (Linux usbfs access (udev rule))
- verified:
  - USB discovery and adapter info
  - target identification from CHIPID/CHVER/CHIPINFO registers and GET_CHIP_ID
  - flash size, RAM size, page size and bank geometry
  - lock bits
  - info page (identical to cc-tool)
  - primary IEEE address (identical to cc-tool)
  - debug status and config
  - PC and register snapshot
  - CODE, XDATA and physical banked flash reads (full 256 KB dump identical to cc-tool)
  - pipelined reads and DMA-assisted burst staging into scratch RAM
  - hardware CRC-16 verify of flash against an image (full flash in 3 s)
  - XDATA scratch write with restore and unchanged CPU state
  - halt and resume of a running target
  - hardware breakpoint and single step
  - the same read/debug hardware tests through a SmartRF04DD (bulk endpoints 0x82/0x02 taken from its descriptor)
- unverified:
  - chip erase
  - page erase
  - flash program (flash-controller write path)
  - lock-bit and secondary IEEE write
  - secondary IEEE location 0x3FFE8 (this device's secondary address is erased, so the location is unconfirmed)
  - debug-locked targets
  - CC253x/CC254x chips other than the connected CC2530F256
  - SmartRF04EB 11a0:db20 and SmartRF05EB 0451:16a0 (cc-tool only)
- known gaps:
  - flash erase, program and config write are implemented natively but deliberately never run: the only CC2530 is private (implemented: yes, validation: simulator only)
  - reset (run) of the target without debug attach is cc-tool only
  - RTT is not applicable
  - CC251x/CC111x and CC243x target families are not implemented

**cc-tool fallback**

- implementation: complete; validation: synthetic; dependency: optional-external-tool (cc-tool (GPL-2.0, run as a separate process only))
- verified:
  - argument construction and output parsing against recorded text
  - read-only operations (info, flash read, info page read, MAC read) against the real CC2530, used to cross-check the native backend
- known gaps:
  - erase and program never run: the only CC2530 is private and must not be erased or programmed

### cmsisdap — CMSIS-DAP v2 (bulk) / v1 (HID) probe: native SWD + generic Cortex-M; real probes BL702-DAPLink (no target) and the LP-XDS110ET HID interface (CC2340 target)

**native Go CMSIS-DAP over Linux usbfs bulk (v2) and hidraw (v1), or macOS IOKit bulk (v2 only) + generic ADIv5 (internal/adiv5) + generic Cortex-M (internal/cortexm, shared with ST-Link) + JTAG chain scan (internal/jtag) + target-memory RTT (internal/rtt, simulator-tested)**

- implementation: partial; validation: real-hardware-partial; dependency: native (Linux usbfs access to the probe's DAP interface (udev rule in docs/hardware.md), or macOS IOKit through purego, no cgo (no setup, v2 only; ADR 0035); OpenOCD, probe-rs, libusb, Python are not used)
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | macOS IOKit transport (v2 bulk) | IMPLEMENTED_UNTESTED | implemented on the shared internal/usb IOKit transport (run read-only with one J-Link on macOS); discovery from the IORegistry is unit-tested; never run against a CMSIS-DAP probe on macOS |
  | macOS v1 HID transport | NOT_IMPLEMENTED | CMSIS-DAP v1 (HID reports) would need IOHIDManager; such probes are listed with a warning and refused on macOS |
  | discovery | REAL_HW_VERIFIED | BL702-DAPLink d6e7:3507 (Bouffalo / RV CMSIS-DAP), identity = USB serial 012345ABCDEF (a firmware placeholder, so two such probes cannot be told apart); the interface is found by its sysfs string, bus/device numbers (088, 093, 095 across replugs) are never identity |
  | v2 bulk transport | REAL_HW_VERIFIED | interface 0 (vendor 0xff, OUT 0x01, IN 0x82, 64 B); 2000 DAP_Info round trips, 25 open/close rounds, oversize request refused host-side, undefined command times out without hanging and stale replies are drained |
  | v1 HID transport | REAL_HW_VERIFIED | LP-XDS110ET HID interface 5 (/dev/hidraw0, 64 B reports, protocol 1.2.0, capabilities 0x33): DAP_Info, DAP_Connect, SWJ sequences, transfers and block reads against a real CC2340 target. The BL702-DAPLink itself offers no HID interface |
  | DAP_Info / capabilities | REAL_HW_VERIFIED | protocol version 2.1.0, capabilities 0x33 (SWD, JTAG, atomic commands, test-domain timer; no SWO, no UART/COM port), packet size 64, packet count 8; every string and the firmware version are empty and reported as absent |
  | SWD mode (DAP_Connect, line reset, sequences, transfer status) | REAL_HW_VERIFIED | DAP_Connect(SWD), DAP_TransferConfigure, DAP_SWD_Configure, DAP_SWJ_Sequence, DAP_ResetTarget (executed=false) accepted; a DP read with nothing attached is decoded as no-ACK, never as success |
  | SWD target link (DPIDR, AP, memory) | REAL_HW_VERIFIED | a user-owned CC2340 module (E104-BT55SP) over the LP-XDS110ET HID interface: DPIDR 0x6BA02477, MEM-AP 0 (AHB3-AP, IDR 0x84770001) plus two further TI APs, ROM table with Cortex-M0 SCS and BPU; stable at 50k, 100k and 400k. The BL702-DAPLink was never attached to a target. A nRESET-low attach gets no ACK (the DAP is held in reset): connect without reset |
  | JTAG (DAP_Connect JTAG, chain scan) | REAL_HW_VERIFIED | DAP_Connect(JTAG) accepted; a 320-bit scan with nothing wired reads all ones and reports no-device. No TAP was ever found on hardware |
  | JTAG debugging of a core | NOT_IMPLEMENTED | TAP enumeration only; debug access over JTAG is not implemented |
  | clock control | REAL_HW_VERIFIED | DAP_SWJ_Clock accepted (status OK) at 100k, 400k, 1M, 2M, 4M and 10 MHz; the reply carries no rate. Timing shows about 78 kHz at 100 kHz and 275 kHz at 400 kHz (the firmware approximates); 1 MHz and up cannot be resolved from the host. No precision is claimed |
  | DAP_SWJ_Pins (read-only) | REAL_HW_VERIFIED | input levels read without driving any pin (0x8c typical); proves nothing about target wiring |
  | target identify | REAL_HW_VERIFIED | CC2340 module over the XDS110 HID path: Cortex-M0+ r0p1, ARMv6-M, CPUID 0x410CC601. Which TI part it is was not read (no vendor profile) |
  | halt/resume | REAL_HW_VERIFIED | halt at a real PC, resume, status confirmed running; the firmware kept running afterwards |
  | registers | REAL_HW_VERIFIED | r0-r12, sp, lr, pc, xpsr, msp, psp and the packed special register read from the halted CC2340 (running an RTOS: CONTROL 2, PSP in use); the same register set and names as through the native XDS110 backend |
  | memory read | REAL_HW_VERIFIED | CPUID (0xE000ED00), SRAM 0x20000000 and 0x00000000 read over SWD on the CC2340; first words are an initial SP 0x20009000 and a reset vector, consistent with a Cortex-M image |
  | memory write | REAL_HW_VERIFIED | SRAM scratch window 0x20004780..0x20004880 on the CC2340: original bytes saved, 8/16/32-bit and aligned-boundary patterns written and verified, misaligned and out-of-range accesses refused, original bytes restored and verified exactly; no flash written. Same result as through XDS110 |
  | register write | REAL_HW_VERIFIED | r0, r4, r8, r12 and lr written with a known value, read back, shown not to disturb any other register, and restored exactly (PC and SP not written); writes while running are refused; same through XDS110 |
  | single-step | REAL_HW_VERIFIED | 100 single steps on the halted CC2340, each halt-confirmed, PC changed consistently (+2 x80, +4 x2, branches x18: not every instruction is 32-bit); 100 steps in one call took 1.3 s |
  | breakpoint (FPB) | REAL_HW_VERIFIED | discovered from FP_CTRL: 4 code comparators, no literal comparators, FPB revision 0 (Cortex-M0+ BPU, not the ARMv7-M FPBv2). 5/5 rounds hit at the requested PC; the 4-slot fill, a refused 5th slot and a refused address outside the Code region behave as the hardware dictates; FP_CTRL and FP_COMP0-3 restored bit-exact. Same through XDS110 |
  | watchpoint (DWT) | UNSUPPORTED_BY_ATTACHED_HW | the CC2340 ROM table lists only the SCS and the BPU; DWT_CTRL reads 0 (NUMCOMP 0): no data watchpoint hardware exists on the attached core. Reported as UNSUPPORTED_BY_ATTACHED_HW, not NOT_IMPLEMENTED |
  | reset (SYSRESETREQ) | REAL_HW_VERIFIED | issued while running, while halted and with halt requested: the CC2340 re-gates MEM-AP 0 at the reset request, so the plugin re-enters the debug state through SACI (CC23xx layer, internal/ti/cc23xx) and reads the result back: reset and reset-and-halt are confirmed, DPIDR/CPUID identical afterwards, no power cycle needed. The SWD clock is capped to 400 kHz around the AIRCR write (empirical, cause not understood). Same through XDS110 |
  | reset (VECTRESET core reset) | UNSUPPORTED_BY_ATTACHED_HW | Cortex-M0+ AIRCR is baseline-only: VECTRESET does not exist. Refused as UNSUPPORTED_BY_ATTACHED_HW; the code does not fake it with SYSRESETREQ |
  | reset (DAP_ResetTarget) | REAL_HW_VERIFIED | the command is accepted and the probe reports that it executes nothing (no device-specific reset sequence); not a target reset |
  | reset (nRESET pin, BL702 GPIO24) | UNSUPPORTED_BY_ATTACHED_HW | no target wired to the BL702-DAPLink; a pin reset is only claimed when the target is seen to reset |
  | reset (nRESET pin, LP-XDS110ET HID path) | REAL_HW_VERIFIED | reset kind=hardware through DAP_SWJ_Pins on the CC2340; since the CC23xx SACI layer (internal/ti/cc23xx) the target is entered through SACI after the pulse, so debug access is recovered without a power cycle (50 reset/reconnect loops, 0 failures; see the cc2340 entry). Earlier: EnergyTrace current fell from 6.95 mA to 38.6 uA for a 3 s hold and the firmware restarted on release |
  | reconnect / rediscovery | REAL_HW_VERIFIED | two physical unplug/replug cycles with the session open: DEVICE_GONE (no hang, no stale success), same serial rediscovered after 5.3 s and 5.8 s, DAP_Info works after reopen |
  | concurrent open | REAL_HW_VERIFIED | a second open of interface 0 gets BUSY (usb: interface is busy); after release it succeeds |
  | CDC coexistence | REAL_HW_VERIFIED | interfaces 1 and 2 stayed bound to cdc_acm, /dev/ttyACM0 stayed present and was opened while hwlab held interface 0; only interface 0 is ever claimed and no driver is detached |
  | performance: DAP_Info round trip | REAL_HW_VERIFIED | 110-126 us average over 2000 round trips |
  | performance: target memory throughput | REAL_HW_VERIFIED | CC2340 over the HID interface at 400 kHz, medians of 15: register block 61 ms, 16 B read 1.6 ms, 2 KiB read 44 ms, 256 B write 15 ms verified / 7.5 ms unverified, 100 steps 1.3 s. The BL702-DAPLink was never attached to a target. XDS110 is 2-3x faster on the same target |
  | flash programming | REAL_HW_VERIFIED | FlashProgramming is served for TI CC23xx targets by the shared SACI layer (see the cc2340 entry; restore of the original 512 KiB through this probe verified exactly); other targets are refused with a clear error, flash belongs to target-specific layers |
  | RTT (target memory) | SIMULATED_ONLY | SEGGER-compatible RTT read from target SRAM through the shared engine (internal/rtt, no SEGGER software): DebugProbe.rtt_info, DebugProbe.rtt_write and an RTT capture (Log events on stream rtt), the same code path as the hardware-validated jlinknative RTT. On a CC23xx every access leaves SACI like MemoryAccess.read, and a capture re-attaches after a target reset. Exercised only against the simulated Cortex-M and the CC23xx SACI model; never run on a real probe |
  | SWO / UART / COM port | NOT_IMPLEMENTED | not implemented; this probe does not report them either |

- verified:
  - USB discovery of the composite BL702-DAPLink by serial; only the DAP interface is claimed
  - DAP_Info, capabilities, packet size and count from the real probe
  - DAP_Connect/Disconnect (SWD and JTAG), SWJ clock and sequences, transfer configuration, read-only pins, empty-chain JTAG scan
  - failures with nothing attached are explicit (no ACK), never success
  - CDC ACM coexistence, BUSY on a second open, 25 open/close rounds, two physical unplug/replug cycles
  - bugs found on the real probe: stale replies from an earlier owner were read as answers (a fresh handle now drains them); DAP_Delay(0) hangs the firmware (never sent); DAP_Info 0x04 is the protocol version, not the firmware version
- unverified:
  - BL702-DAPLink with a target attached (the CC2340 was reached through the LP-XDS110ET's HID interface instead)
  - BL702-DAPLink DAP_ResetTarget and SYSRESETREQ followed by a debug reconnect (no target was attached to it; the CC2340 SACI reset layer was verified through the LP-XDS110ET HID interface)
  - effective SWD clock precision, DAP_ResetTarget on a probe that implements it
  - RTT (rtt_info, rtt_write, RTT capture) on any real probe and target
- known gaps:
  - the probe's USB serial 012345ABCDEF is a firmware placeholder, so identity by serial is ambiguous with several boards
  - the firmware does not answer undefined commands, so one stray out-of-sync reply may be reported before the stream is back in step
  - SWO, UART/COM port and JTAG debugging are not implemented
  - Linux only (usbfs and hidraw)

### esprom — Espressif serial bootloader (ROM download mode + esp-flasher-stub): ESP32 on USB-UART bridges, the ESP32-H2 behind the S3 bridge, USB-Serial/JTAG ports

**native Go ESP serial protocol (SLIP, ROM + esp-flasher-stub v2.0.0 vendored, Apache-2.0 OR MIT) over plugins/uart ports; classic and USB-Serial/JTAG DTR/RTS sequences; passive discovery**

- implementation: complete; validation: real-hardware-partial; dependency: native (plugins/uart serial ports (DTR/RTS in one TIOCMSET on Linux/macOS), internal/usb for discovery, the vendored stub images (third_party/esp-flasher-stub); esptool and Python are not used and no esptool code or stub is included (ADR 0041))
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | passive USB discovery | REAL_HW_VERIFIED | macOS host: the SONOFF Dongle Max CP2102N listed once (cu.usbserial-14730 opened, cu.SLAB_USBtoUART17 as alt_ports), the S3 bridge (303a:4002) as CDC 0 only with the console port never opened, three 303a:1001 ports as usj with their espusbjtag ids, the tibsl-identified CC2652P dongle flagged; nothing opened |
  | classic DTR/RTS entry (esp32_uart) | REAL_HW_VERIFIED | SONOFF Dongle Max (ESP32-D0WDR2-V3 + CP2102N): atomic (0,1) 100 ms -> (1,0) 100 ms -> (0,0) entered DOWNLOAD_BOOT on every try (4 entries), SYNC after 3-4 attempts |
  | ESP32 detection and eFuse identity | REAL_HW_VERIFIED | ROM word 0x00F01D83; MAC 70:4b:ca:f7:46:f4, package ESP32-D0WDR2-V3, revision v3.1, features, FLASH_CRYPT_CNT/secure boot/JTAG/download fields |
  | stub upload and baud switch (ESP32) | REAL_HW_VERIFIED | esp-flasher-stub v2.0.0 esp32.json uploaded with MEM_*, OHAI received, CHANGE_BAUDRATE to 921600 |
  | flash JEDEC id and size (ESP32 SPI1 registers) | REAL_HW_VERIFIED | 85 20 18 (Puya, 16 MiB) with SPI pins remapped by eFuse (configsip 153911750); SPI_SET_PARAMS 16 MiB |
  | flash read / backup | REAL_HW_VERIFIED | 16 MiB read twice via READ_FLASH (stub MD5 per 256 KiB), SHA-256 6024d1b4... equal, chip SPI_FLASH_MD5 equal, 409 s at 921600 Bd; bootloader and app appended SHA-256 match the bytes read |
  | flash info and verify | REAL_HW_VERIFIED | partition table, protected ranges, app descriptor (Dongle-M, IDF v5.2.1) and otadata (ota_0) decoded on the device; verify of the 32 KiB bootloader slot by SPI_FLASH_MD5 matched |
  | reset: classic run (with console) and bootloader | REAL_HW_VERIFIED | line-only run reset booted SPI_FAST_FLASH_BOOT (ROM lines captured); mode=bootloader reached DOWNLOAD_BOOT and answered SYNC |
  | h2_bridge (ESP32-H2 behind the S3 bridge) | REAL_HW_VERIFIED | Thread BR board (S3 7CDFA1FE67F0 in bridge mode, lines on): identify 1.3 s by GET_SECURITY_INFO chip id 16, EUI-64 equal to the NCP's; flash info; 4 MiB backup in 210 s at 460800 Bd, two reads equal, equal to an older esptool backup below zbnv (docs/notes/esprom-thread-br-results.md) |
  | program and whole-flash restore (h2_bridge) | REAL_HW_VERIFIED | 744,288 B app into the inactive ota_1: 182 sectors, 25 s, chip MD5 verified; 1,966,080 B into ota_1 in 32.6 s (a first attempt hit one FLASH_DATA timeout); restore from the backup: 64 sectors, 15 s, whole-flash MD5 equal; restore dry run |
  | run reset with console (h2_bridge) | REAL_HW_VERIFIED | console captured after the classic run sequence through the bridge |
  | usj entry and identify (ESP32-S3) | REAL_HW_VERIFIED | S3 after the bridge's s3 usj: identify 0.6 s through the USB-Serial/JTAG download sequence; ESP32-S3, 8 MB PSRAM, 4 MB Zbit flash, MAC correct |
  | usj run reset with re-enumeration (usj_reset) | REAL_HW_VERIFIED | TRM 33.4-4 sequence: the CDC port re-enumerated, the plugin reopened it, the S3 application came back |
  | usj mode=bootloader on its own | SIMULATED_ONLY | TRM 33.4-3 sequence and SYNC check; on hardware only as part of identify |
  | ESP32-C5 over its USB-Serial/JTAG (stub, flash read/write/erase) | REAL_HW_VERIFIED | ESP32-C5 v1.0 (ROM esp32c5-eco2-20250121) on its own 303a:1001 port: identify by GET_SECURITY_INFO chip id 23 (MAC, EUI-64 and revision equal to esptool's), esp-flasher-stub v2.0.0 esp32c5.json, XMC 8 MiB flash (204017); 8 MiB backup in 80 s with two equal reads; raw program of 3 sectors into the empty ota_1 with MD5 verify and read-back; region erase (blank verified); restore from the backup, the whole flash then equal to the backup by an independent esptool read; run reset booted the application |
  | ESP32-S31 over its USB-Serial/JTAG (stub, flash read/write/erase) | REAL_HW_VERIFIED | ESP32-S31NRV16 v0.0 (ROM esp32s31-20251218) on its own 303a:1001 port of an ESP32-S31-Function-CoreBoard-1: identify by GET_SECURITY_INFO chip id 32 (no ROM magic word; MAC equal to the USB serial, part number and revision from the eFuse table), esp-flasher-stub v2.0.0 esp32s31.json, 16 MiB flash (JEDEC 464018); flash info (partition table, app descriptor, otadata, bootloader at 0x2000); 4 KiB read; 16 MiB backup in 149 s with two equal reads and the chip MD5; in the scratch data partition: raw program of 3 sectors with MD5 verify and read-back, region erase of one sector (blank verified), partition restore (matches_backup); whole flash then equal to the backup by the chip MD5; run reset booted the application (docs/notes/esprom-s31-results.md) |
  | ESP32-C6 eFuse decode | SIMULATED_ONLY | ESP-IDF v5.5.1 eFuse tables (MAC, MAC_EXT, wafer version, package) |
  | FLASH_DATA restart at a lost or corrupted block | SIMULATED_ONLY | added after one FLASH_DATA timeout on the H2 bridge: resync, new FLASH_BEGIN at the failed block (the stub ignores sequence numbers), at most 4 restarts per run, write_retries reported and journaled; simulated request loss, answer loss and corruption |
  | region restore (partition or address+length) | SIMULATED_ONLY | a partition of the backup's table or an aligned range, protected in the backup's or the chip's layout needs confirm_protected |
  | erase (region, app, chip) | SIMULATED_ONLY | blank check by chip MD5, tokens, allow_erase/allow_chip_erase, backup gate; never run on hardware |

- verified:
  - passive discovery of the Dongle Max CP2102N as one device with its VCP alias, of the S3 bridge's CDC 0 and of USB-Serial/JTAG ports
  - classic DTR/RTS entry, SYNC, ROM-word detection and eFuse identity of an ESP32-D0WDR2-V3 v3.1
  - esp-flasher-stub upload, 921600 Bd, flash JEDEC id and SPI_SET_PARAMS on that chip
  - verified 16 MiB backup: two identical reads and the chip's whole-flash MD5 (docs/notes/esprom-sonoff-dongle-max-results.md)
  - flash info (partition table, app descriptor, otadata) and verify by SPI_FLASH_MD5
  - line-only run reset with console capture and bootloader reset
  - ESP32-H2 behind the S3 bridge: identify, info, 4 MiB backup, program into ota_1, whole-flash restore, restore dry run, run reset (docs/notes/esprom-thread-br-results.md)
  - ESP32-S3 over its USB-Serial/JTAG: identify through the USJ download sequence and run reset with port re-enumeration
  - ESP32-C5 over its USB-Serial/JTAG: identify, 8 MiB backup, raw program, region erase and restore with the vendored C5 stub
  - ESP32-S31 over its USB-Serial/JTAG: identify, info, 16 MiB backup, raw program, region erase and partition restore in the scratch partition with the vendored S31 stub (docs/notes/esprom-s31-results.md)
- unverified:
  - app and chip erase on any hardware (region erase ran on the ESP32-C5 and ESP32-S31)
  - usj mode=bootloader on its own
  - recovery of an open espusbjtag session after a USJ reset
  - the FLASH_DATA block restart and an address+length region restore on hardware (a partition restore ran on the ESP32-S31)
  - ESP32-C6 identity
  - rates above 921600 Bd
  - Windows (no atomic DTR/RTS change)
  - CH34x and FTDI bridges
- known gaps:
  - flash only on ESP32, ESP32-S3, ESP32-C6, ESP32-H2, ESP32-C5 and ESP32-S31 (stubs vendored); S2/C2/C3/P4 are identify-only
  - no compressed or encrypted writes, no secure download mode, no USB-OTG download
  - flash with encryption or secure boot enabled is read-only; eFuses are never written
  - the esp-flasher-stub RUN_USER_CODE/FLASH_END reboot are no-ops: leaving the loader is a line reset (a manual board needs a button)
  - the H2 stub behind the S3 bridge has no UART flow control: a lost byte costs a block restart
  - program/restore dry runs write nothing but need confirmation: like identify/info/backup they reset the chip into the loader and leave it there

### espusbjtag — Espressif native USB Serial/JTAG (ESP32-C6, ESP32-H2, ESP32-C5, ESP32-S3) + generic RISC-V Debug Module + generic Xtensa OCD + ESP flash

**native Go Espressif USB-JTAG transport (Linux usbfs or macOS IOKit) + JTAG + RISC-V DM (spec 0.13) or Xtensa OCD (ESP32-S3) + SPI1 flash driver over system bus access or a halted Xtensa core**

- implementation: partial; validation: real-hardware-partial; dependency: native (Linux usbfs access to the device (udev rule in docs/hardware.md), or macOS IOKit through purego, no cgo (no setup; ADR 0035); OpenOCD, esptool, ESP-IDF, libusb and Python are not used)
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | macOS IOKit transport | IMPLEMENTED_UNTESTED | implemented on the shared internal/usb IOKit transport (run read-only with one J-Link on macOS); the ESP32-C5 hardware run used it (see the ESP32-C5 row), other ESP32 chips were not run on macOS |
  | ESP USB transport | REAL_HW_VERIFIED | 303a:1001, interface 2 only (OUT 0x02/IN 0x83), cdc_acm stays bound; docs/notes/phase18, phase19 |
  | per-chip profiles (ESP32-C6, ESP32-H2) | SIMULATED_ONLY | chip chosen only when JTAG IDCODE and the ROM word at 0x40001000 both match one profile (C6 0x0000dc25/0x2CE0806F, H2 0x00010c25/0x97E30068); unknown or conflicting evidence refuses flash, watchdog and SoC-reset access before any halt or write; image chip id must equal the detected chip (0x000D/0x0010); per-chip watchdog maps (H2 TIMG0 0x60009000, TIMG1 0x6000A000, LP_WDT WPROTECT +0x1C, SWD auto-feed during the halt) from the esp32h2 PAC; H2 IDCODE and ROM word observed read-only on a real ESP32-H2 |
  | ESP32-H2 download-mode flash attach | REAL_HW_VERIFIED | flash calls that see JEDEC all-ones with the hart halted in ROM call the ROM's spi_flash_attach(0,false) (0x400001d4) through the DM with registers saved/restored and a breakpoint return; a transaction still running at its pipelined check (SPI1 at XTAL/4 in the loader) is waited for and the pause per transaction grows, never trusted or blindly repeated. Real ESP32-H2 (Waveshare H2-Zero, GD25Q32 c84016) in the ROM loader after BOOT+plug: JEDEC ffffff before the attach and c84016 after it in the same boot, hart back at the ROM pc 0x400010e4 with sp restored; then a 4 MiB backup read twice identical (128 s), a 275,776 B program at 0x10000 (68 sectors) and a verify with 0 differing bytes. The rom_flash_attach result field was not captured on hardware (the first post-attach read hit the slow-SPI race fixed in the same change); C6 and app-mode paths unchanged |
  | ESP32-C5: two-TAP chain, chip profile, flash and reset | REAL_HW_VERIFIED | real ESP32-C5 v1.0 (ROM esp32c5-eco2-20250121, XMC 8 MiB flash 204017) over the macOS IOKit transport: chain of two TAPs with IDCODE 0x00017c25 (LP core nearest TDO, the HP core's TAP at index 1 addressed, the LP TAP kept in BYPASS); DM 0.13 with one hart and no hart-select bits (hartsel read back, other indices refused), progbuf 2, SBA 32-bit; ROM word 0x5FD1406F at 0x40001000; profile from esptool ESP32C5ROM and ESP-IDF soc/esp32c5 (image chip id 0x0017, TIMG0/1 0x60008000/0x60009000, LP_WDT 0x600B1C00 with the super watchdog at +0x1C/+0x20, eFuse 0x600B4800 with SPI_BOOT_CRYPT_CNT and SECURE_BOOT_EN at their C5 positions, bootloader at 0x2000). Run: identify, flash info/read, 8 MiB backup read twice identical (276 s), raw program of 3 sectors at 0x200000 with verify, restore (3 sectors erased and programmed, whole-flash SHA-256 equal to the backup), system reset (halt=true stops at 0x40000000), SoC reset with USB re-enumeration and identity re-check; the application booted afterwards |
  | ESP32-S31: JTAG IDCODE hint only | REAL_HW_VERIFIED | real ESP32-S31 v0.0: identify scanned two TAPs, 0x00003c25 (LP core, index 0) and 0x00020c25 (HP core, index 1), as in OpenOCD-esp32 target/esp32s31.cfg, and reported an ESP32-S31 chip_hint; no S31 profile, so no debug-module, memory or flash access |
  | ESP32-C5: download-mode flash attach and ESP image program | SIMULATED_ONLY | the ROM spi_flash_attach entry 0x400001f0 (esp32c5.rom.ld) is profiled but the board ran in application mode only; programming an image with chip id 0x0017 ran on the simulator only |
  | JTAG transport | REAL_HW_VERIFIED | stable scan: 1 TAP, IDCODE 0x0000dc25, IR length 5 (observed evidence, not an identity proof) |
  | RISC-V DM | REAL_HW_VERIFIED | Debug Module 0.13, 2 harts, progbuf 16, SBA v1 32-bit |
  | halt/resume | REAL_HW_VERIFIED | hart 0, confirmed through dmstatus acknowledge |
  | registers | REAL_HW_VERIFIED | x0..x31, pc, dcsr, identification CSRs on hart 0 |
  | memory read | REAL_HW_VERIFIED | ROM, SRAM, flash-mapped window; 64 KiB in 0.53 s |
  | memory write | REAL_HW_VERIFIED | SRAM 8/16/32-bit with read-modify-write, saved and restored byte for byte; invalid, ROM and flash-mapped writes refused |
  | single-step | REAL_HW_VERIFIED | 100 steps on hart 0 checked against decoded instruction lengths (2, 4, 12, branches); dcsr.step restored |
  | breakpoints | REAL_HW_VERIFIED | 4 mcontrol triggers discovered (slot 0 used by firmware); real hits, cause=trigger and pc==address, repeated; state restored |
  | reset | REAL_HW_VERIFIED | hart reset, system reset, and SoC reset with USB re-enumeration (rediscovery by serial, identity re-verified), twice |
  | USB-Serial/JTAG reset guard | SIMULATED_ONLY | system/SoC resets and reset=run/halt after program/restore refused (USJ_RESET_REFUSED) unless allow_usj_wedge=true, because a SoC reset of an ESP32-C5 on macOS restarted its USB controller without a disconnect and wedged the host's USB until a replug; program/restore default to reset=none; ADR 0044 |
  | wedged-device watchdog | SIMULATED_ONLY | a device that stays listed while 16 transfers over >= 2 s fail with no data is closed and refused (USB_WEDGED) until it re-enumerates; the SoC reset wait ends early on it; fakes and the simulator only, ADR 0044 |
  | unplug/replug | REAL_HW_VERIFIED | cable physically pulled and re-inserted twice with the session open: DEVICE_GONE on every call, no hang, rediscovered by serial, identity and ROM read verified |
  | multi-hart: enumeration and selection | REAL_HW_VERIFIED | hart 1 reports dmstatus unavailable; halt request on it times out explicitly and hart 0 is not disturbed |
  | multi-hart: debugging hart 1 | IMPLEMENTED_UNTESTED | generic hart selection is implemented and exercised on the DM sim; on the board hart 1 stays unavailable, so halt/step/registers on it never ran (nothing is claimed about what it is) |
  | flash read | REAL_HW_VERIFIED | physical SPI1 reads of the whole 4 MiB (two identical reads), 4 KiB aligned/unaligned, mapped-window cross-check; ~65 KB/s |
  | flash erase (region) | REAL_HW_VERIFIED | sector erase through SPI1 user-mode PE: 9 sectors during a recovery restore and 1 per program/restore cycle, verified by read-back |
  | flash erase (app partition, full chip) | SIMULATED_ONLY | never run on the real board; chip erase is behind allow_chip_erase and a stronger token |
  | flash program | REAL_HW_VERIFIED | page programs verified by read-back: acceptance image at 0x0, booted and debugged, then original restored |
  | flash verify | REAL_HW_VERIFIED | read-back verify; a deliberately corrupted image was reported as differing |
  | backup/restore | REAL_HW_VERIFIED | full 4 MiB backup (two identical reads, SHA-256 recorded) and restore with full read-back SHA equal to the backup; original firmware ran again |
  | eFuse access | NOT_IMPLEMENTED | deliberately absent: no eFuse is read for writing or burned |
  | OpenOCD cross-check | NOT_IMPLEMENTED | OpenOCD is not installed; no comparison was possible |
  | ESP32-S3: Xtensa chain, architecture detection and chip profile | REAL_HW_VERIFIED | ROM download mode: 2 Xtensa TAPs, IDCODE 0x120034e5, IR 5+5; profile only when the IDCODE and the ROM word 0x9 at 0x40001000 both match; image chip id 0x0009; ADR 0038, docs/notes/phase28 |
  | ESP32-S3: Xtensa debug on core 0 | REAL_HW_VERIFIED | OCD power-up (OCDID 0x0b339fd2), halt/resume (debug level 6), a0-a15/pc/ps/special registers, memory read with fault detection and exception-SR restore, SRAM 32/8-bit write saved and restored, ICOUNT single-step, 2 probed IBREAK slots hit in the ROM loop |
  | ESP32-S3: core 1 (APP_CPU) | IMPLEMENTED_UNTESTED | implemented; held in reset in ROM download mode (OCDID 0), reported unavailable |
  | ESP32-S3: core reset (reset kind=hart) | SIMULATED_ONLY | PWRCTL core reset on xtsim only; SoC/system reset refused on the S3 (it would boot the application, which may switch USB-Serial/JTAG off) |
  | ESP32-S3: flash over SPI1 through the halted core | REAL_HW_VERIFIED | flash pins attached through IO_MUX and restored, eFuse security read-only, JEDEC/SFDP/partition table, read/verify, full 4 MiB backup (two identical reads), erase+program+verify of one unused sector, full restore with whole-flash SHA-256 equal to the backup, gate errors; read about 43-46 KB/s, program about 9 KB/s |
  | ESP32-S3: ESP image program, app/chip erase, encrypted-chip refusal, mapped-window comparison | SIMULATED_ONLY | only a raw pattern was programmed on hardware; the single app partition holds the user's firmware; the board is unencrypted; the cache is off in download mode |

- verified:
  - USB discovery of 303a:1001 (Espressif USB JTAG/serial debug unit, serial = chip MAC), 3 interfaces: CDC 0/1 and the vendor JTAG interface 2 (bulk OUT 0x02, IN 0x83)
  - claim of interface 2 only; cdc_acm stayed bound to interfaces 0/1 and /dev/ttyACM1 stayed openable; no kernel driver was detached
  - nibble-command JTAG shifts; stable chain scan; RISC-V DTM and Debug Module (spec 0.13, 2 harts, progbuf 16, SBA 32-bit)
  - halt, resume, registers, single-step, hardware breakpoints and SRAM writes on hart 0
  - hart/system/SoC reset (the SoC reset drops and re-enumerates USB; found again by serial, identity verified); since ADR 0044 system/SoC resets need allow_usj_wedge=true
  - two physical unplug/replug cycles with the session open
  - flash identity (Zbit JEDEC 5e4016, SFDP 1.6, 4 MiB, 4 KiB sector, 64 KiB block, 256 B page), full backup, sector erase, page program, verify and restore on a real board, with a 448-byte acceptance image booted and debugged in between
  - 19 flash error paths rejected with the flash unchanged (invalid/odd address, outside flash, zero length, wrong token, no backup, truncated/corrupt/wrong-chip image, spans regions, raw without flag)
  - repeated open/close and a second concurrent open is refused
- unverified:
  - hart 1: it is reported unavailable by the DM on this board; nothing about its role is claimed
  - erase of an app partition and full-chip erase on hardware (never run)
  - power loss or unplug during a flash write: deliberately not performed (could brick the only board); a partial write is detected by the verify but not repaired automatically
  - the EPROTO/EILSEQ-as-unplug mapping added after a first failed round (both later rounds returned ENODEV, so that path is covered by code reading only)
  - ESP32-H2 flash backup/program/reset on hardware (profile exercised only on the simulator); other Espressif chips (ESP32, ESP32-S2, ESP32-C3) and external USB-JTAG bridges are refused as unknown
  - ESP32-S3: core 1, core reset, booting a programmed image, app/chip erase and long halts with an application's watchdogs enabled (validated in ROM download mode only)
  - comparison with OpenOCD/esptool (not installed)
- known gaps:
  - flash above 16 MiB: refused for backup and modification (24-bit SPI addresses only)
  - flash writes use the CPU-side SPI1 controller while the hart is held in debug mode; the cache/MSPI arbitration is handled by quiescing, but behaviour with a running flash-heavy firmware on the other hart is untested
  - program speed is about 12 KB/s for a single sector including erase; reads are about 65 KB/s, bound by about 2.5 ms per DMI round trip
  - the chip is named only from the IDCODE plus ROM evidence (inferred); only the ESP32-C6, ESP32-H2, ESP32-C5 and ESP32-S3 are mapped, and an ESP32-H2 or ESP32-C5 with a different ROM word (another ROM revision) is refused rather than guessed
  - no program-buffer fallback for memory access; system bus access (32-bit) is required
  - ESP32-S3: every memory access is a debug load/store by a halted core (memory access halts a running core briefly); flash is bound by USB bandwidth (two DR scans per access); no reset after programming: the cores stay halted until DebugProbe.resume or a manual reset
  - Linux only (usbfs)

### fake — Deterministic fake instruments (CI and demos)

**in-process simulation**

- implementation: complete; validation: synthetic; dependency: native
- verified:
  - every capability, used by hardware-independent CI
- known gaps:
  - not a model of any real device

### ftdi — FTDI / MPSSE / JTAG probe (generic, with a Sipeed BL702 profile)

**native Go FTDI protocol (Linux usbfs or macOS IOKit) + MPSSE + JTAG**

- implementation: partial; validation: real-hardware-partial; dependency: native (Linux usbfs access to the device (udev rule in docs/hardware.md), or macOS IOKit through purego, no cgo, with channel A not bound to AppleUSBFTDI (ADR 0035); OpenOCD, libusb and Python are not used)
- verified:
  - USB discovery of 0403:6010 SIPEED JTAG Debugger (a BL702 emulating an FT2232D), strings, endpoints, companion tty
  - claim of interface 0 only; ftdi_sio detached from interface 0 only and re-bound on close; interface 1 stayed bound and openable as a UART
  - FTDI reset, purge, latency, MPSSE mode and status-byte handling
  - MPSSE sync (bad-command echo) and clocked TMS/TDI shifts; TAP reset; scan of an empty chain (TDO all ones, stable over 5 scans)
  - close and re-open (4 cycles); a second open is refused without disturbing the first
- unverified:
  - macOS IOKit transport: implemented on the shared internal/usb layer (run read-only with one J-Link on macOS), never run against an FTDI device on macOS
  - JTAG target scan: no target was attached, so no IDCODE and no chain was ever read from real hardware (IMPLEMENTED_UNTESTED; verified only against a synthetic TAP model)
  - IR/DR shifts against a real TAP
  - unplug/replug while open on real hardware (only on the simulator)
  - real FT2232 silicon and other adapters (no other profile exists)
- known gaps:
  - macOS cannot detach a kernel driver: if AppleUSBFTDI (or a vendor VCP driver) is bound to channel A, opening reports busy instead of detaching it as Linux does
  - this firmware ignores MPSSE loopback and the clock divisor (fixed at about 6 MHz) and GPIO opcodes are unconfirmed
  - nSRST/nTRST are not driven: the board wiring is unknown
  - transport only: no RISC-V DM / ARM DP layer, so no memory, flash, halt or register access
  - Linux only (usbfs); no OpenOCD cross-check was possible (not installed)
  - the uart plugin still lists the companion tty as a separate device (linked by usb_device/usb_interface); the interface-0 tty disappears while a JTAG session is open

### jlink — SEGGER J-Link (jlink-segger: drives SEGGER's JLinkExe; the independent native backend is the jlinknative entry)

**J-Link Commander + RTT telnet (jlink-segger)**

- implementation: complete; validation: real-hardware-partial; dependency: external-tool (SEGGER J-Link software (JLinkExe, proprietary, not redistributed))
- verified:
  - discovery of every attached probe (two real probes: model, nickname, firmware, hardware, serial)
  - selecting a probe by serial (-USB); no serial with several probes is refused
  - connect and target identification on two different targets (EFR32MG1P via a SAM-ICE, nRF52840 via a J-Link OB), identical to J-Link Commander
  - memory read (flash, RAM, device-info registers)
  - FlashProgramming info/backup/verify/program/erase (region)/restore on an EFR32MG24 (BRD4187A, WSTK J-Link Pro OB, Commander V9.24a): the core stays halted between the sessions, runs after reset=run and after a refusal, and the whole flash equals the backup after the restore
  - MemoryAccess.read above 64 KiB: Commander's mem8 refuses more than 0x10000 bytes ("NumBytes should be <= 0x10000", no dump), so larger reads are split into several mem8 commands of one session with the dump lines checked for continuity; 96 KiB of EFR32MG24 flash through a WSTK J-Link OB matched two jlinknative reads of the same range byte for byte
  - halt confirmed by IsHalted, resume, reset, reconnect
  - registers
  - RTT attach
  - RTT data from firmware (EFR32MG1P)
  - alternating calls and concurrent calls to two probes keep each answer tied to the requested serial
  - session records the exact probe serial and target
- unverified:
  - memory write
  - SAM-ICE authenticity (reports firmware "J-Link V9", hardware V9.70; a clone cannot be excluded)
  - RTT on the nRF52840 DK (its firmware has no RTT block)
  - FlashProgramming.erase mode=chip, a failed write, and the flash methods on any target but the EFR32MG24 (simulated Commander only)
- known gaps:
  - RTT is up channel 0 terminal only
  - flash geometry comes from SEGGER's device list (first bank of at least 4 KiB) plus a built-in sector size for EFR32 series 1/2 and nRF5x; other targets need flash_sector_bytes in the device config before erase/program/restore
  - chip erase is a range erase of the main bank, not SEGGER's chip erase; hwlab never requests an unsecure of a locked part, but SEGGER's software decides on its own what happens on connect to one (older versions mass-erased without asking), so do not point it at locked chips whose contents matter
  - program accepts .bin and Intel .hex only (no .srec/.elf)
  - SEGGER's DLL shares only one probe held by a long-running Commander session with other processes at a time: with two probes run RTT on one (`rtt: false` on the other)
  - every call is a new Commander session, so a halt does not outlive the call (halt and register reads are one script in read_registers)

### jlinknative — Native J-Link (jlink-native): pure-Go USB + SWD, no SEGGER software; real probe: one SAM-ICE class J-Link (V9, HW 9.70) on an EFR32MG1P

**native Go J-Link over Linux usbfs or macOS IOKit + SWD bit sequences + generic ADIv5 (internal/adiv5) + generic Cortex-M (internal/cortexm) + target-memory RTT (internal/rtt) + JTAG chain scan (internal/jtag)**

- implementation: partial; validation: real-hardware-partial; dependency: native (Linux usbfs access to the probe (udev rule in docs/hardware.md), or macOS IOKit through purego, no cgo (no setup; ADR 0035); JLinkExe, libjlinkarm, the SEGGER SDK, libusb, OpenOCD and Python are not used; no fallback to jlink-segger)
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | USB discovery | REAL_HW_VERIFIED | 1366:0105 "J-Link_jlinkv9", vendor interface 2 (bulk OUT 0x03, IN 0x83, 64 B, full speed); identity = USB serial, bus/device numbers (124 then 125 across a replug) are never identity |
  | serial selection | REAL_HW_VERIFIED | opened by serial; the opened device's serial is compared with the requested one |
  | probe info | REAL_HW_VERIFIED | firmware string, hardware version 9.70, capability words, interface mask 0x7B, speed base 12 MHz / max 12000 kHz; capability bit names are NOT established and are reported raw |
  | target voltage | REAL_HW_VERIFIED | VTref about 3.32 V on the wired EFR32; a powered-down target is classified TARGET_POWER_OFF, not SWD_NO_ACK |
  | SWD transport | REAL_HW_VERIFIED | bit sequences with ACK/parity checks, WAIT retry, FAULT recovery and resync; a wire recording of the whole stack replays without a probe (testdata/real-jlink-native) |
  | SWD clock | REAL_HW_VERIFIED | 100k, 400k, 1M, 2M, 4M and 8 MHz programmed and byte-identical 16 KiB reads at each; 12 MHz (the probe's reported maximum) is rejected by the target (invalid ACK). Throughput is limited by full-speed USB above about 2 MHz; the programmed value is the probe's configuration, not a measured SWCLK |
  | Cortex-M via SWD | REAL_HW_VERIFIED | EFR32MG1P Cortex-M4 r0p1: identify, ROM table, halt/resume/status, full register read, register write+restore, memory read, SRAM write 8/16/32 + restore, 100 single steps, 6 FPB comparators (5/5 breakpoint hits), 4 DWT comparators (actual write/access/read watchpoint hits through a core-executed SRAM stub), sysreset, sysreset+halt (DFSR.VCATCH accepted as proof), core reset, reconnect. Same shared acceptance harness as the other probes; no halt/step/breakpoint logic lives in the J-Link layer |
  | RTT | REAL_HW_VERIFIED | target-memory RTT (control block search, up-channel read with wrap handling, bounds checks, back-off polling): the EFR32 boot lines were captured byte-identical (same digest) to jlink-segger. Down-channel write is simulator-tested only |
  | reconnect | REAL_HW_VERIFIED | after sysreset/core reset and after a physical USB unplug/replug: the selected device and an active RTT capture ended with DEVICE_GONE, the same serial returned and DPIDR, CPUID and AP IDR were identical |
  | JTAG transport | IMPLEMENTED_UNTESTED | TMS/TDI/TDO vectors on the probe's sequence command feed internal/jtag; run only against a modelled chain, never on a real JTAG target. The vector mapping in JTAG mode is not hardware-confirmed |
  | reset pin (nRESET) | UNSUPPORTED_BY_ATTACHED_HW | the probe drives nRESET but the attached EFR32 board does not wire it to the target (no reset observed; JLinkExe agrees). Reported as UNSUPPORTED_BY_ATTACHED_HW; a pin reset is only claimed when the target is seen to reset |
  | Cortex-M33 with TrustZone (EFR32MG24, read-only) | REAL_HW_VERIFIED | WSTK J-Link Pro OB (fw Sep 16 2020) + BRD4187A EFR32MG24B220F1536: DPIDR 0x6BA02477, AHB-AP IDR 0x84770001 (an AHB5-AP that reports AHB3), CSW SPIDEN set; identify, status and memory reads of DEVINFO, RAM, flash and the SCS with Secure accesses (CSW.HNONSEC cleared when SPIDEN allows it, whatever another debugger left there); 64 + 32 KiB of flash identical to jlink-segger. Running firmware, nothing halted, written or reset |
  | AP scan with a hanging AP | REAL_HW_VERIFIED | on the EFR32MG24 AP0 (AHB, ROM 0xE00FE000), AP1 (APB) and AP2 (AHB, BASE 0xF0000003) answer and AP3 never does: its IDR read gets no ACK and leaves the DP answering WAIT, across sessions. The scan lists AP3 with the error, aborts the stuck transaction (DAPABORT) and brings the DP up again; BASE/CFG are read only from MEM-APs. A DP left stuck by an earlier session is recovered on attach the same way |
  | multi-probe isolation | IMPLEMENTED_UNTESTED | one probe attached for this phase (the other J-Link drives an nRF52840 sniffer and was deliberately not touched); per-device state is kept, no global first-probe state, but it was not run with two probes |
  | nRF52840 target | IMPLEMENTED_UNTESTED | deferred: the nRF52840 is in use as a sniffer |
  | trace/SWO | NOT_IMPLEMENTED | not implemented |
  | flash programming | NOT_IMPLEMENTED | deliberately not part of the J-Link transport: it belongs to the target-family layers |
  | macOS IOKit transport | REAL_HW_VERIFIED | darwin/amd64, CGO_ENABLED=0: a J-Link OB-nRF5340 (1366:1061, CDC + mass-storage + vendor interface 4, bulk 0x85/0x03) on a Nordic DK. Discovery from the IORegistry by serial; probe info (firmware, VTref 3.3 V); SWD identify (DPIDR 0x2BA01477, AP IDR 0x24770011, Cortex-M4 r0p1); memory reads (SCS, ROM table, vector table, 16 KiB at 400 kHz-2 MHz); halt/resume; a second open is PROBE_BUSY; 10 open/connect/close rounds; both CDC ttys stay usable while interface 4 is claimed. Read-only: nothing was written, erased or reset. docs/notes/phase-macos-iokit-results.md |
  | macOS: recovery after a transfer timeout | IMPLEMENTED_UNTESTED | with the first build (IOUSBInterfaceInterface190) a timed-out read was followed by an overrun and the probe fell into its bootloader (1366:0101, needs a physical replug). Probable cause (from libusb, not proven by a trace): interface versions up to 245 clear the host data toggle on abort. The transport now requires version 300 or later (942 preferred); that fix is not yet re-run on hardware |

- verified:
  - native SWD debugger end to end on a real EFR32MG1P through a SAM-ICE class probe, with no SEGGER process or library
  - the same stable values as jlink-segger (DPIDR, AP IDR, CPUID, memory bytes, RTT output)
  - physical unplug/replug
  - speed ladder 100 kHz-8 MHz
- unverified:
  - nRF52840 and any second probe
  - multi-probe isolation
  - JTAG on a real chain
  - reset pin
  - rtt_write on hardware
  - probe generations other than V9/9.70 (their command set is not assumed)
- known gaps:
  - the probe's own commands outside the ones used (including the bootloader-trigger-prone ones) are not implemented; unknown values are kept in diagnostics
  - default SWD clock is 1 MHz; a 64 KiB read takes 1.15 s there and 0.49 s at 4 MHz (full-speed USB bound)
  - one single step costs about 6 ms (several USB round trips in the shared Cortex-M code): jlink-segger steps in about 0.3 ms inside one Commander session
  - the SAM-ICE class identity is what the probe reports; no claim about its origin is made

### jn516x — NXP JN516x serial bootloader (UART): JN5169, JN5168/JN5164/JN5161 (ZiGate-style coordinators, bare modules)

**native JN516x bootloader protocol over a UART (DTR/RTS or manual entry), passive USB-UART discovery**

- implementation: complete; validation: synthetic; dependency: native (plugins/uart serial ports (DTR/RTS in one TIOCMSET on Linux/macOS), internal/usb for discovery; EEPROM (PDM) access and the OTP customer MAC need NXP's flash programmer extension (FlashProgrammerExtension_JN5169.bin / _JN5168.bin from JN-SW-4407) supplied by the user in $HWLAB_HOME/jn516x, not distributed with hwlab (ADR 0045); NXP's programmers and Python are not used)
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | passive USB discovery with stable ids (CP210x, CH34x, FTDI, PL2303) | SIMULATED_ONLY | ids as tibsl/esprom; ports where tibsl or esprom identified their chip are flagged and refused unless allow_other_chip |
  | DTR/RTS entry (dtr-rts, rts-dtr; direct, inverted and crossed circuits) | SIMULATED_ONLY | SPI MISO low while RESET_N is released; both lines changed in one ioctl |
  | manual entry with manual_wait_ms | SIMULATED_ONLY | keeps asking for the chip id while the user resets with MISO held low |
  | 38400 Bd start, SET_BAUD to 1 MBd and resync of a bootloader left at a higher speed | SIMULATED_ONLY | divisors 26/9/4/2/1 of 1 MHz |
  | identify (chip id, bootloader version, ATE sizes, customer settings/CRP, factory and customer MAC, flash id) | SIMULATED_ONLY | addresses and decoding from JN-AN-1003 and the observable behaviour of NXP's programmer |
  | flash read / backup (two reads) / verify by read back | SIMULATED_ONLY | 128-byte FLASH_READ requests; idempotent requests repeated after a lost answer once the line is quiet (no sequence numbers), kept bytes of partly covered sectors read twice |
  | program and restore of changed 32 KiB sectors only (SECTOR_ERASE), highest first, read back per sector | SIMULATED_ONLY | sector erase is not used by NXP's programmer: unverified on silicon; a refusal of the first sector erase leaves the flash untouched |
  | whole-flash erase (erase=chip, mode=chip) | SIMULATED_ONLY | FLASH_ERASE as NXP's programmer, blank check |
  | EEPROM (PDM) read / backup / erase / restore through the flash programmer extension | SIMULATED_ONLY | extension loaded into RAM (read back), BSS cleared, run; return through the bootloader entry 0x66 at 38400 Bd |
  | customer MAC (OTP) programming | SIMULATED_ONLY | PROGRAM_INDEX_SECTOR page 5 word 7, only when blank, read back |
  | reset to the application | SIMULATED_ONLY | RESET request, RESET_N pulse when unanswered |

- verified:
  - every operation against the in-process synthetic JN5169 bootloader (plugins/jn516x/jnbl/sim.go)
- unverified:
  - on silicon: everything but identify, manual entry and write_only programming at 38400 Bd (one read-protected JN5169)
  - SECTOR_ERASE (0x0D) on the JN516x internal flash
  - EEPROM erase value and the PDM-only erase variant (not offered)
  - the OTP MAC write format (taken from NXP's programmer)
  - rates above 115200 Bd on CP210x/CH34x/PL2303 adapters
  - Windows (no atomic DTR/RTS change)
- known gaps:
  - JN5172/JN5179 (little-endian) and JN5189/K32W (ISP protocol) are not supported
  - code read protection level 1 parts: only write_only programming (no backup, no verify), and only on a JN5169 (the other parts share one id); level 2 parts are identify-only
  - no Intel HEX input (NXP .bin or raw flash images)
  - customer settings (CRP, JTAG) and other index-sector words are never written
  - external SPI flash is not supported

### lpm01a — ST X-NUCLEO-LPM01A PowerShield (supplies the target 1.8-3.3 V and measures only what it supplies)

**PowerShield shell and binary stream over USB CDC**

- implementation: complete; validation: synthetic; dependency: native (OS serial driver (CDC-ACM); board firmware 1.0.2 or later)
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | info (board id, firmware, status) | SIMULATED_ONLY | commands and answers from UM2269 4.3.2 |
  | dynamic capture 1 Hz-100 kHz, timestamps, lost data | SIMULATED_ONLY | stream format from UM2269 4.4.2, example values of the manual as test vectors |
  | target supply: capture, set_voltage, set_dut_power, switch-off after failures and on close | SIMULATED_ONLY | voltage and output read back before they count |
  | measure_static (one averaged value) | SIMULATED_ONLY | how an acquisition in static mode answers is not documented |

- verified:
  - against the model of the board in plugins/lpm01a/sim: split reads, error answers, unplugging, over-current, buffer overflow, lost samples, stop during the stream
- unverified:
  - everything on a real board: it has not run on one yet
  - USB identity 0483:5740 (the manual names only the virtual COM port; the same id is used by many STM32 devices, so a listed device is a candidate until it has answered)
  - text form of the answers to volt get and pwr get, how stop is acknowledged in a binary stream, the wording of errors
  - how an over-current is marked: UM2269 gives it the same bytes as a normal end
  - current accuracy against a known load
- known gaps:
  - cannot measure a target on its own supply
  - no energy output, no D7 trigger, no target reset during a capture
  - voltage is the setting, not a measurement

### modbus — Modbus RTU/TCP

**native Modbus (RTU over serial, TCP)**

- implementation: complete; validation: synthetic; dependency: native
- verified:
  - function codes, exceptions and CRC against an in-process simulator
  - write operations are CONFIRM
- unverified:
  - any real Modbus device

### nrf802154 — nRF 802.15.4 sniffer

**nRF Sniffer for 802.15.4 over serial**

- implementation: complete; validation: real-hardware-partial; dependency: native (sniffer firmware flashed on an nRF52840 (not provided by hwlab))
- verified:
  - channel capture, 10 s on ch15
  - pcapng export and replay
  - Zigbee decode via tshark
- unverified:
  - receiver timing accuracy
  - channel hopping on real traffic of a known source
- known gaps:
  - tshark is an optional external decoder

**zigbee-rs radio lab firmware: PacketInjection (transmit) and firmware_info**

- implementation: complete; validation: real-hardware-partial; dependency: native (zigbee-rs tools/nrf52840-radio-lab firmware on the sniffer (the Nordic firmware is receive-only and is detected as such))
- verified:
  - version probe of both firmwares, transmit command/result grammar, guards (PSDU <= 125 B, channel 11-26, repeat <= 100, interval >= 10 ms, burst <= 30 s, 300 frames/min/port by default, max_frames_per_min up to 3000 per call), JSONL audit before and after every request, TX inside a running capture (outbound pcapng packets, timeline events) against an in-process simulator
  - on a real PCA10059: firmware_info detects Nordic sniffer 0.8.0 as receive-only and zigbee-rs-radio-lab 0.1.0 with transmit
  - on a real PCA10059: standalone beacon requests on channel 26 (3 frames, 100 ms interval) and one inside a channel-15 capture, recorded as an outbound pcapng packet and answered by 12 routers
- unverified:
  - cca, ack-wait and tx power on real hardware (only plain transmits were run)
- known gaps:
  - a standalone transmit (no capture running) has no session timeline: it is recorded in the audit log and the response only

**Nordic Open USB DFU bootloader (serial DFU, dfu_program)**

- implementation: complete; validation: synthetic; dependency: native (nRF52840 Dongle (PCA10059) with Nordic's open bootloader (1915:521F), entered with the side RESET button)
- verified:
  - init packet byte-identical to nrfutil 8 nrf5sdk-tools for the same image
  - SLIP framing, object create/write/CRC/execute against a simulated bootloader
  - frames written in full when the port accepts only part of a write (fake port capped at 1024-byte boundaries); a write that makes no progress fails with a short-write error
  - image guards: application at 0x1000 below the bootloader, valid stack pointer and reset vector
- unverified:
  - dfu_program through the plugin on a real dongle: two attempts stalled at the first CRC_GET after the init object was written (op 0x03: no response); the same dfu package run as a standalone program then flashed the dongle (MTU 2051, 9 data objects, activated). Every run now saves a transcript (artifacts/nrf802154-dfu/) for diagnosis. The transcripts showed a 1028-byte WRITE frame of which the macOS port accepted only 1024 bytes and the rest was never sent; every frame is now written in full, not yet re-run on hardware
- known gaps:
  - application images only (no SoftDevice or bootloader update)
  - a .hex gets a generated unsigned init packet (the open bootloader accepts it); a .zip init packet, signed or not, is checked against the image and sent unchanged, never signed by hwlab

### picoscope — PicoScope

**simulated device**

- implementation: complete; validation: synthetic; dependency: native
- verified:
  - streaming block model, waveform export and plotting

**PicoSDK (ps2000a/ps5000a/…)**

- implementation: missing; validation: untested; dependency: vendor-sdk (PicoSDK shared libraries (proprietary))
- known gaps:
  - backend not written: no real PicoScope can be driven

### ppk2 — Nordic Power Profiler Kit II

**native serial protocol**

- implementation: complete; validation: real-hardware-partial; dependency: native (OS serial driver (CDC-ACM))
- verified:
  - discovery and metadata
  - ampere-meter capture, 100 ksps frames
  - range handling
  - source-meter mode with CONFIRM
  - digital input D0: real edges of a 100 Hz wave, edge-for-edge against a Saleae (the logic-port VCC pin must be wired to the target I/O voltage)
  - two-device clock calibration: sample clock runs 92.6-94 ppm off the Saleae clock (ADR 0027)
- unverified:
  - current calibration against a known reference load
  - digital inputs D1-D7
  - digital input in ampere mode with the logic port powered
- known gaps:
  - no absolute accuracy claim
  - timestamps are sample count x 10 us from the host time of the start command: drift is measurable and a fixed offset is not enough
  - occasional 4.6 ms instead of 5.0 ms intervals (lost or re-timed samples), cause not analysed

### psp — GW Instek PSP programmable DC power supply (PSP-2010 / PSP-405 / PSP-603 over RS-232; control-only PowerSource)

**vendor ASCII serial protocol over plugins/uart ports**

- implementation: complete; validation: real-hardware-partial; dependency: native (plugins/uart serial port layer (8N1, DTR); a GTL-232A-type RS-232 cable or compatible adapter with DTR wired to pin 4; no vendor library, SCPI stack or external tool)
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | PowerSource.status (L query: readback, limits, flags, raw reply) | REAL_HW_VERIFIED | real PSP-2010 observed: L/V/I/U/P/F replies in A format (CR CR LF) and after URPSP2 in non-A (CR LF); leading-zero V05.00 appears in both; relay bit f1 0=off 1=on in both L and F when KOE/KOD was sent |
  | PowerSource.set_voltage / set_voltage_limit / set_current_limit / set_power_limit | REAL_HW_VERIFIED | real PSP-2010 observed: SV/SU/SI/SP accepted and echoed in L; SU and SI adjust P, SP adjusts I across the coupling matrix; SI 1.105 rounded to I1.11; raw SI 10.00 and SIM returned I9.99; SI 0.005 -> I0.01/P0; SIM/SPM/SP 200 observed 199 W; PSP-603 20 mV SV step remains hardware-unverified |
  | PowerSource.set_output (KOE/KOD) | REAL_HW_VERIFIED | real PSP-2010 observed: KOE visible on immediate status query; KOD flag off after ~0.3-0.5 s; residual current readback (~0.01 A) after first KOD makes KOE ignored until a second KOD clears it; KOD cleared active offset Q bits; KO toggled with 900 ms spacing; close/reopen status reported A0.000 |

- verified:
  - recorded hardware run on 2026-12-25 used the plugin revision from the P0/P1/P2 probe suite, before the later review-hardening changes; these are the instrument observations from that run (docs/notes/psp-2010-results.md)
  - one real PSP-2010 through a Prolific USB-RS232 adapter on /dev/ttyUSB0: status and safe cycle (5 V / 5 V limit / 100 mA / 1 W) passed, coupling and status formats logged (docs/notes/psp-2010-results.md)
  - recorded full hardware suite passed 2026-12-25: TestHardwarePSPStatusOnly, SafeCycle, DeferredCommands and EEP (33.2 s), output left off and safe settings restored
  - real PSP-2010 deferred-command probes: SUM/SIM/SPM (U20, I9.99/P199, P199/I9.95), SB±/SD± offsets and B/D/Q (D unpadded, Q 7 digits), KF/KN flags, SV±/SU±/SI±/SP± coarse and fine (10 mV/10 mA) increments, KO toggle with spacing, EEP command accepted (two power cycles retained post-EEP live settings; recall not demonstrated)
  - real PSP-2010 P2 probes: L latency 279-293 ms; coupling matrix and boundary setpoints (U20/SV20, SI0.005->I0.01/P0, SIM/SPM/SP200/SI10); DTR deassert silences and reassert recovers; remote offsets step with Q disabled; URPSP2 non-A CR LF and URPSP1 A restored (leading zero in both); 9600 no reply while 2400 works; interactive EEP power-cycle retained live state; interactive unplug/replug failed Unavailable then reopened
  - real PSP-2010 manual front-panel offset test: +% at 110% gave Q1100000 and V05.55; -% at 90% gave Q1000000 and V04.55 (each 0.05 V above simple 5.00 V x percentage); KOD cleared active offset bits while values persisted; offsets restored to B100/D50 and safe settings
  - follow-up hardware probe on 2026-12-26 of set_voltage readback confirmation: with U5, 6 V was refused as not confirmed; off-state 3.3 V readback matched; live 2.0 V and 3.3 V changes while output was on matched; output off and safe settings restored
  - updated-plugin hardware rerun on 2026-12-27: rebuilt plugin passed the non-interactive suite (StatusOnly, SafeCycle, DeferredCommands, EEP, LatencyDistribution, LimitCouplingMatrix, BoundarySetpoints, DTRDependency, OffsetRemote, ResponseFormat, 9600Baud; 93.2 s), covering current readback-verified setters, DTR-at-open (asserted), off_on_close, safe-cycle pre-KOE checks and status paths; interactive probes were skipped
- unverified:
  - PSP-405/603 on hardware (out of scope for this run; PSP-603 20 mV SV step vs 10 mV wire format unverified)
  - 9600 baud operation (probe got no reply at 9600 8N1; 2400 works)
  - EEP recall/persistence semantics: two interactive power cycles retained settings changed after EEP instead of the saved values
  - external-meter verification of physical output voltage/current, output-off removal, and the 0.05 V offset scaling/readback bias seen at +110%/-90%
  - exact SIM/SPM/SP 200/SI 10.00 rated maxima (observed 9.95-9.99 A, 199-200 W; status is authoritative) and full 10 A operation
  - readback accuracy against a reference meter
  - the interactive EEP power-cycle, unplug/replug and format-switch probes were not rerun with the updated plugin
  - failure-path and configuration hardening paths were not induced on the real PSP: SENT_RESULT_UNKNOWN/UNKNOWN_OUTCOME mapping, KOE-failure KOD rollback, successful late-reply resynchronisation, entry-level model/port validation, PrepareConfig/dtr/off_on_close confirmation through the core, context-aware lock cancellation, second-open refusal and persistent fake state (unit/fake/pty tests only)
- known gaps:
  - control-only MVP: no readback capture stream or timeline measurements (status is a one-shot snapshot)
  - no offset, step-mode, increment, max-limit, KO or EEP methods exposed yet (codec verified on hardware)
  - 2400 baud: each L exchange takes 279-293 ms measured
  - KOD off transition takes ~0.3-0.5 s and can leave ~0.01 A current readback; KOE is ignored until a second KOD clears residual current
  - KF/KN fine-step flag visible after ~700 ms; KO needs ~900 ms spacing; rapid remote commands can be dropped (one offset step lost at 150-300 ms spacing)
  - V reports the voltage value/clamped setpoint even while output is off
  - A and non-A replies both keep the leading-zero V05.00; manual leading-zero format indicator is unreliable
  - offset +%/-% readbacks were 0.05 V above simple scaled values (5.55 vs 5.50, 4.55 vs 4.50); KOD clears active Q bits but offset values persist
  - EEP command accepted but no observable recall on either of two power cycles; live settings persisted
  - remote mode persists after close and is only cleared with the front-panel REM key
  - protocol golden tests, fake-device/plugin tests, pty control experiments and replay cover the current plugin code and later hardening; they are software-only evidence, not hardware validation

### saleae — Saleae Logic (via Logic 2 Automation)

**Logic 2 Automation gRPC**

- implementation: complete; validation: real-hardware-partial; dependency: vendor-sdk (Saleae Logic 2 application with the automation server (127.0.0.1:10430))
- verified:
  - digital capture (8-channel original Logic)
  - analyzer pipeline: UART and I2C analyzers ran and exported (on a floating line, so noise)
  - digital capture of a real 100 Hz wave shared with a PPK2 in one session (calibrated multi-device experiment, ADR 0027)
- unverified:
  - UART/I2C/SPI decode correctness against a real bus
  - analog capture: unsupported by the connected hardware (no analog channels)
- known gaps:
  - requires a desktop session for Logic 2 (Xvfb works)

### scpi — SCPI instruments

**generic SCPI over TCP/serial**

- implementation: complete; validation: synthetic; dependency: native
- verified:
  - IEEE 488.2 framing against an in-process simulated instrument
- unverified:
  - any real instrument on the generic profile
  - TCP and serial transports against a real instrument

**Rigol profile**

- implementation: partial; validation: synthetic; dependency: native
- verified:
  - command set against the simulator
- unverified:
  - every model
  - waveform transfer on real firmware

**Siglent profile**

- implementation: partial; validation: synthetic; dependency: native
- verified:
  - command set against the simulator
- unverified:
  - every model
  - waveform transfer on real firmware

**Tektronix DPO2000B profile (DPO2024B)**

- implementation: partial; validation: real-hardware-partial; dependency: native
- verified:
  - command set against the simulator
  - phase 6 on one DPO2024B v1.56: single- and multi-channel capture (CH1-CH3 at 1,250,000 points each, CH1-CH4 at 1,000,000 points each), trigger none and single, separate analog-chN streams, CSV, plot, PNG screenshot and immediate measurements
  - 16-bit sample-mode capture path (waveform_bits=16; low byte is zero, so no extra resolution)
  - configure_channel writes on the DPO2024B: scale, offset, probe and coupling read back, enable/disable toggles enabled; the probe is sent before the scale so the instrument's probe-gain rescaling cannot change the requested scale
  - SCPI.command check_error through the profile error queue: *ESR? then :ALLEv? reported event 141 for a bad coupling value and code 0 when clean; :SYSTem:ERRor? is not answered by this scope
  - fractional channel and timebase offsets through hwlab invoke: configure_channel offset=0.2 and set_timebase offset=0.0002 sent and read back after schema-aware argument validation
  - timebase writes: set_timebase scale=0.001 sent :HORizontal:SCAle 0.001 and read back 0.001 without changing the offset, then restored
  - trigger writes: set_trigger sent source, slope, level and mode and read back; the level quantizes to 0.04 V at 1 V/div (0.5 -> 0.52), and slope=either is refused, leaving the trigger unchanged
  - trigger types at the SCPI level: EDGe, PULSe, LOGic and VIDeo were accepted (EDG/PULS/LOG/VID readback) with no events; the profile exposes edge only and trigger() keeps returning the edge fields while another type is active
  - acquire actions run, stop and force on the DPO2024B (:ACQuire:STATE? 1/0 and TRIG; force leaves it running; trigger_status keeps TRIG after stop)
  - single-sequence completion: TRIGger:STATE? stays TRIG while the post-trigger record is acquired, so WaitDone now uses the profile AcquireDone hook (ACQuire:STATE? = 0), and the event anchor is the session time the trigger state was first seen rather than completion (fallback: completion time if never observed); a 100 ms/div single gave a full 1 s, 125,000-point record, average + single with 16-bit gave 230 distinct values, and a 200 us/div hardware single spanned 61.47-63.47 ms around a trigger seen at ~62.6 ms; fake test delays SAVE by 1 s and confirms the earlier anchor
  - immediate measurements beyond vpp/frequency/duty/period: vmax 5.12 V, vmin -0.04 V, vavg 2.4242 V, vrms 3.56 V, rise 325 ns, fall 439 ns, positive/negative pulse width 480 us; all valid; the call leaves the immediate type set and can queue event 543 (low resolution)
  - vrms mapping: Tektronix now maps vrms to RMS (whole-record) like Rigol/Siglent instead of CRMs; hardware: RMS 3.3701 V vs CRMs 3.4359 V on the same signal, Oscilloscope.measure vrms returned 3.3536 V and left TYPe at RMS; fake test checks the command for all three profiles
  - screenshot over HARDCopy STARt: SAVe:IMAGe:FILEFormat PNG, HARDCopy:INKSaver OFF (read back, restored), then HARDCopy STARt; 480x234 PNG of 10,573 bytes with a black background and no USB drive attached
  - screenshot formats: PNG is forced and the previous setting restored (BMP and TIF tested); a raw BMP hardcopy sent 224,694 bytes (480x234, 24-bit, declared size matches); TIFF hardcopy returns a valid 337,140-byte big-endian 480x234 TIFF when read with an exact TIFF-length predicate (2/2, ~1.1 s, format restored, *IDN? answered), while an idle-read QueryRaw after the TIFF bytes still wedges USBTMC; the PNG reply's trailing newline is consumed so no event 410 follows a capture
  - binary block terminator: readBlock trims CR/LF, accepts a completed block when the terminator read times out, and strips a late terminator from the next text or block reply (unit-tested); skipping the terminator read makes the DPO2024B queue events 200 and 410, and FIONREAD is unsupported; hardware CURVe? and PNG captures leave the queue empty
  - SCPI.query_binary: :CURVe? returned 100 bytes whose base64 and sha256 agree, and 125,000 bytes with no inline data (4 KiB limit note), a 32-byte preview and a sha256 that matched an independent raw read of the same stopped acquisition; check_error reported code 0 afterwards
  - replay: a real four-channel 500,000-sample session replayed offline (summary and --rerun), producing four CSVs byte-identical to the originals and the same waveform measurements; no hardware
  - long-transfer resilience: retested with the 4000-byte read cap and recovery: repeated 1 Mpoint captures 15/16 passed (8-bit 7/8, #4 failed after 7.6 s with 0 samples and recovered on probe 1; 16-bit 8/8 in 5.5-5.6 s); 1.25 Mpoint CH1-CH3 passed 3/3 (~11.2-11.4 s, 3,750,000 samples, three CSVs); 1.25 Mpoint CH1-CH4 at 1 ms/div 13/20 captures gave 5,000,000 samples and four CSVs, 7 stalled mid-channel and all recovered on probe 1 with no reset; at 200 us/div all 20 attempts requesting 1250000 read back 1000000 (coerced) and 17/20 gave 4,000,000-sample four-channel captures, 3 stalled and all recovered on probe 1 with no reset
  - USBTMC read chunk size: a 32 KiB read entered the kernel multi-URB path (8 killed URBs, dmesg wrong MsgID, EOF mid-CURVe?); capping fileTransport.Read at 4000 bytes gave 346/348 captures across 8 sample/average, timebase and V/div configs (including 200/200 on a direct motherboard USB2 socket and 40 before a stall on a USB3-socket hub path at 480M); 4084 failed on #3 (zero/short packet), 2048 on #4 (bulk-out timeout), and a 1 ms pause still stalled at #176 in a :ACQuire:STATE? poll with empty dmesg
  - USBTMC abort/clear recovery: on read/write error fileTransport calls USBTMC_IOCTL_ABORT_BULK_IN then USBTMC_IOCTL_CLEAR (0x5b04, 0x5b02); on a wedged DPO2024B abort returned ENOMSG while CLEAR returned 0 in ~50 ms and *IDN? answered; four 200-iteration stress runs gave 785 passing captures and 15 failures (USB3-socket hub path: 198+2; direct USB2 port 1-10: 196+4 including one :ACQuire:MODe? query failure, then 194+6; USB2 via 7-port hub 1-12.7: 197+3), all 15 recovered automatically (0.1 s *IDN? probe) with no physical reset; a 50-capture 16-bit loop with screenshot true passed 50/50 in 2.68-2.91 s (mean 2.75 s), each with screenshot.png and waveform-ch1.csv, no recovery needed
  - USBTMC inter-chunk pacing: fileTransport now leaves a default 500 us gap after each full 4000-byte read (unix.Nanosleep; Go time.Sleep has a ~1 ms floor), configurable via HWLAB_USBTMC_CHUNK_GAP_MS in ms (0 disables, validated 0..3600000); 4-channel @ 200 us/div (1M coerced/channel): 0.5 ms gave 600/600 captures and 0 read errors in 667,938 requests (avg 13.3 s); 0.3 ms 299/300 (1/333,485), 0.4 ms 298/300 (2/332,669), 0.1/0.2 ms 1 failure per 50 each, no gap ~2.5e-4 errors/request; kernel timeouts 15/30/45 s did not prevent stalls, only delayed failure
  - USBTMC block deadline: progress-based (advances by Timeout after each chunk); a 1,250,000-point 16-bit record (2.5 MB) completed in 6.39 s under the default 5 s timeout on the DPO2024B; an expiry between chunks calls the transport Recover hook (abort bulk-in + INITIATE_CLEAR)
  - USBTMC buffer-size sweep (40 iterations each where reached, direct USB2 port): 4096 gave 26 passes with 14 failures all recovered; 8192 wedged unrecoverably at #7 (dmesg INITIATE_ABORT_BULK_IN/CLEAR returned 83 SPLIT_IN_PROGRESS, CLEAR_OUT_HALT EPIPE), 16384 at #11 (4x -2, wrong MsgID 153 != 2, CHECK_CLEAR_STATUS 82, then 0x83), and 32768 at #5 (broken pipe); only 4000 avoided the multi-URB path with recoverable stalls
  - Oscilloscope.waveform at 125,000 points: single-channel statistics and 200-bucket envelope (16 ns/sample, vpp 5.16 V) and a four-channel call through the plugin API (vpp 5.12-5.20 V, 125,000 points each); the SAFE invoke path is capped at 125,000 points per channel on Tektronix (a 1,000,000-point record returned 125,000 points, 2 ns/sample, with a truncation note); before the cap a 1 Mpoint transfer took 2.54 s and the 1.25 Mpoint actual record was cut short at 5.7 s (event 410)
  - 16-bit average waveform transfer through SINGULAR_YT: 125,000 points, 306 distinct values, full record (use waveform_bits=16 in AVErage mode; the 8-bit average transfer pads the last 20% with a flat value)
  - acquisition modes: AVErage works after selecting the SINGULAR_YT composition; peak detect is available as COMPOSITE_ENV (PT_FMT ENV) in sample mode; ACQuire:MoDe HIRes is rejected with event 141
  - capture acquire_mode/average_count: sets ACQuire:MoDe and ACQuire:NUMAVg (16 when average_count is omitted), restores both afterwards; with trigger single and waveform_bits=16, average counts 8, 16 and 32 gave 125,000 samples (132, 200, 318 distinct values), and a timebase/scale matrix gave full records at 200/400 us and 1 ms per division and 1-5 V/div: average/8 200us 1V (137), average/16 200us 1V (201), average/8 400us 2V (175), average/16 400us 2V (255) and average/32 1ms 1V (624), all restoring SAM/16 with a clean queue; sample mode at 200us 1/2/5V gave 16 ns/sample and 29/39/29 distinct values; with the read cap and recovery average_count 64/128/256 each passed 3/3 (6.5-6.6 s, 10.8 s, 19.3-19.4 s; 724-731/681-691/645-659 distinct values) and 512 passed 20/20 (36.4-36.7 s, 580-598 distinct values), restoring SAM/16 each time; a failed restore joins with an earlier capture error
  - acquire_mode restore: the capture snapshots the raw vendor mode keyword and average count and restores them with SetAcquisitionRaw (keyword validated as a single SCPI token); tested with an unknown PEAK mode and average_count 32 -> restored PEAK/16, and on hardware average+single restoring SAM/16
  - concurrency: a per-device context-aware operation lock serialises invoke methods and each multi-command sequence of a capture (the trigger wait takes it only per poll); unit tests check waveform/capture commands do not interleave, an invoke runs during a trigger wait, and a timed-out waiter never runs its command; OpenUSBTMC takes an exclusive flock so a second process gets 'device is in use by another process', verified on hardware against a lock holder
  - coupling GND write: read back GND, flat trace (0.12 Vpp) under an AUTO sweep against 5.28 Vpp for the live DC input, then DC restored
  - timebase delay mode: with HORizontal:DELay:MoDe 1 the offset moves the record (t0 = offset - 1 ms: -136 us -> -1136 us, +500 us -> -500 us); with mode 0 the offset reads 0 and is discarded, t0 at -200 us (10% pre-trigger); set_timebase now enables the mode before writing the offset (verified from mode 0: both commands sent, t0 -500 us)
  - screen comparison: 1.04124 kHz, 50 % duty, 4.88 V amplitude; CSV base levels 5.00/0.12 V, 1.04153 kHz, 50.0 % duty; no instrument events
- unverified:
  - other DPO2000B models and options
  - CH1-CH4 at 1.25 Mpoints at timebases faster than 1 ms/div (at 200 us/div record length coerces to 1,000,000; 1 ms/div verified)
  - deep memory beyond 1.25 Mpoints
  - trigger types other than edge through the plugin (the instrument accepts PULSe/LOGic/VIDeo; the profile exposes edge only and trigger() does not report the active type)
  - peak-detect envelope decoding (COMPOSITE_ENV min/max pairs are available but not decoded)
  - TIFF hardcopy is not exposed by the profile (PNG-only; raw read works only with an exact end predicate; idle QueryRaw still wedges)
  - capture-level channel errors are dropped by the SDK stop path, so a session that loses a channel reports status complete with fewer streams (seen in the 1.25 Mpoint four-channel loop)
  - intermittent USBTMC stalls: 32 KiB reads wedged with a wrong MsgID (255 != 2) and EOF; with the 4000-byte read cap and abort/CLEAR recovery the device recovered after all 15 failures in four 200-iteration runs (USB3-socket hub path 198+2; direct USB2 port 1-10 196+4 then 194+6; USB2 via 7-port hub 1-12.7 197+3); a default 0.5 ms inter-chunk gap gave 600/600 4-channel @ 200 us/div captures with 0 errors in 667,938 requests, but a timed-out capture or query still fails and must be retried; buffer sizes 4096 (26/40, 14/14 recovered) and 8192/16384/32768 (unrecoverable SPLIT_IN_PROGRESS/broken pipe at #7/#11/#5) were swept; longer runs and other error modes are untested

### stlink — ST-LINK/V2 (V2J39S7) native SWD + generic Cortex-M + STM32 F1 flash (real) and F4 flash (simulated)

**native Go ST-Link V2 protocol (Linux usbfs or macOS IOKit) + SWD/JTAG + generic Cortex-M (ADIv5 DP/MEM-AP, SCB, FPB, DWT) + STM32 F1 and WB55 (real silicon) and F4 (simulator only) flash layers + STM32WB coprocessor FUS**

- implementation: partial; validation: real-hardware-partial; dependency: native (Linux usbfs access to the probe (udev rule in docs/hardware.md), or macOS IOKit through purego, no cgo (no setup; ADR 0035); OpenOCD, STM32CubeProgrammer, st-flash, libusb and Python are not used. stlink-org is a BSD-3 protocol reference only)
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | macOS IOKit transport | IMPLEMENTED_UNTESTED | implemented on the shared internal/usb IOKit transport (run read-only with one J-Link on macOS); never run against an ST-Link on macOS. A DFU-mode exit that re-enumerates relies on rediscovery by serial, as on Linux |
  | ST-Link USB transport | REAL_HW_VERIFIED | 0483:3748, interface 0 (OUT 0x02, IN 0x81 replies, IN 0x83 SWO); DFU exit, stall/ClearHalt recovery; found by USB serial |
  | multi-probe selection by serial | SIMULATED_ONLY | only one ST-Link was attached; ambiguity refusal and selection are tested against the simulator and shared code paths |
  | SWD transport | REAL_HW_VERIFIED | DP IDCODE 0x2BA01477 (nRF52840 DK) and 0x1BA01477 (STM32F1); 12 clocks listed; 100 kHz requested gives 100, 400 gives 480, 1000 gives 950 kHz |
  | JTAG transport | SIMULATED_ONLY | code path exists; the attached target was wired for SWD only |
  | target identify | REAL_HW_VERIFIED | two real targets: Cortex-M4 r0p1 (nRF52840, vendor word is only a hint) and Cortex-M3 r1p1 CPUID 0x411FC231 (STM32F1, DBGMCU 0x20036410); FPB 6+2, DWT 4 on both |
  | halt/resume | REAL_HW_VERIFIED | 25 cycles, DCRSR cross-check |
  | registers | REAL_HW_VERIFIED | r0..r12, sp, lr, pc, xpsr, msp/psp, control group |
  | memory read | REAL_HW_VERIFIED | ROM/flash/SRAM/peripherals; 2 KiB in 19.6 ms, 64 KiB in 628 ms (~102 KB/s) |
  | memory write | REAL_HW_VERIFIED | SRAM only: 8/16/32-bit and unaligned writes saved, verified and restored byte for byte; invalid addresses refused; default deny |
  | single-step | REAL_HW_VERIFIED | 100 steps on each target; on the STM32 acceptance firmware every PC followed the program order, 16- and 32-bit (BL) instructions, SRAM counter matched the executed stores |
  | breakpoints (FPB) | REAL_HW_VERIFIED | 5 real hits on each target (STM32: at work() of the hwlab acceptance firmware), halt reason and PC checked, FPB state restored |
  | watchpoints (DWT) | REAL_HW_VERIFIED | a real write-watchpoint hit on each target (STM32: the acceptance firmware counter word); DEMCR and DWT state restored |
  | reset (SYSRESETREQ and core) | REAL_HW_VERIFIED | system and core reset observed (reset_seen, PC at the reset vector after reset-halt; the vector is read after the reset because firmware may relocate VTOR) |
  | reset (NRST pin) | IMPLEMENTED_UNTESTED | NRST was not observed on either target; no pin reset was observed and none is claimed |
  | set-speed | REAL_HW_VERIFIED | reopened and used at 4000/1800/950/480/240 kHz |
  | reconnect / rediscovery | REAL_HW_VERIFIED | 20 open/identify/halt/read/resume/close rounds on the STM32 plus reconnect, identity re-verified |
  | unplug/replug | REAL_HW_VERIFIED | cable physically pulled and re-inserted twice with the session open, on both targets: DEVICE_GONE on every call (slowest 221-224 ms), no stale success, rediscovered by serial, identity unchanged, memory and halt/resume OK |
  | concurrent open | REAL_HW_VERIFIED | a second plugin instance gets FailedPrecondition 'interface is busy' |
  | flash info / read (STM32F1) | REAL_HW_VERIFIED | STM32F1 medium-density (DBGMCU 0x410 rev 0x2003): 128 KB probed (the size register is blank), 1 KB pages, RDP 0, no write protection; 64 KiB read in 629 ms (~102 KB/s) |
  | flash erase (STM32F1) | REAL_HW_VERIFIED | page 0 erased and read back blank on silicon, behind allow_flash, allow_erase, the token and a verified backup; unaligned, tokenless and past-the-end requests refused on hardware |
  | flash program / verify (STM32F1) | REAL_HW_VERIFIED | full cycle on silicon: backup x2 identical, erase, program a 128-byte hwlab image through the SRAM halfword loader, byte-for-byte verify, boot, debug it, restore the original, whole-flash hash equals the original; 8 KiB in 1126 ms (~7 KB/s with erase) |
  | backup/restore (STM32F1) | REAL_HW_VERIFIED | two identical 128 KB reads (2.5 s), restore of 9 pages, whole-flash SHA-256 equal to the original afterwards |
  | full-chip erase (STM32F1) | IMPLEMENTED_UNTESTED | implemented as per-page erase behind allow_chip_erase and the erase-entire-chip token; deliberately not run on the only (user-owned) board; the MER path is not implemented |
  | flash (STM32WB55) | REAL_HW_VERIFIED | STM32WB5MM-DK over ST-LINK/V2-1 (DBGMCU 0x20016495, 1 MiB): info, two identical user-area backups at SFSA 0xCB and 0xF4, page erase, double-word program and read-back verify while staging the FUS and MAC images; the secure area from SFSA x 4K is refused; changes only with C2BOOT=0 and CPU1 halted (ADR 0039) |
  | STM32WB FUS (fus_info/start/park_cpu1/upgrade/delete_stack/install_stack/start_stack) | REAL_HW_VERIFIED | debugger-driven mailbox transport, no helper firmware; FUS 1.1.1 -> 1.2.0, BLE 1.10.0 deleted (SFSA 0xCB -> 0xF4), 802.15.4 MAC 1.24.0 installed (SFSA -> 0xE1) and started; the FUS's resets reset the debug logic and were survived by re-attaching SWD with CPU1 parked on the hwlab stub (phase 29) |
  | flash (STM32 F4 and others) | SIMULATED_ONLY | F4 sector flash is implemented and tested on the simulator only; no F4 silicon was attached |
  | option bytes / RDP | NOT_IMPLEMENTED | deliberately absent: never written |
  | SWO trace | NOT_IMPLEMENTED | IN 0x83 is not read |
  | ST-Link V1 / V3 / V2-1 mass-storage | NOT_IMPLEMENTED | V2 (0483:3748) and the V2-1 debug interface (0483:374b, STM32WB5MM-DK) were tested; V1, V3 and the V2-1 mass-storage function were not |

- verified:
  - USB discovery of 0483:3748, canonical serial recovered from the UTF-16 descriptor that sysfs garbles, firmware V2J39S7, target voltage ~3.25 V
  - identify, halt/resume, registers, SRAM write/restore, 100-step single step, FPB breakpoints and a DWT watchpoint against a real nRF52840 (Cortex-M4) and a real STM32F1 (Cortex-M3)
  - STM32F1 native flash on silicon: info/protection, two identical full backups, page erase, program, verify, boot of the programmed image, breakpoint, watchpoint, restore and hash comparison
  - system and core reset with observation; reconnect with identity verification
  - repeated open/close, second concurrent open refused
  - two physical unplug/replug cycles with the session open
  - flash access is refused on a non-STM32 target (nRF52840)
  - STM32WB55 flash and FUS on silicon: FUS upgrade 1.1.1 -> 1.2.0, stack delete, 802.15.4 MAC install and start, versions and SFSA post-verified (phase 29)
- unverified:
  - STM32 flash on families other than the F1 and WB55 that were attached; the F4 layer has only run on the simulator; Safeboot, FUS 2.x, anti-rollback and STM32WB1x are not implemented
  - full-chip erase of the F1 and mass erase (MER) are not exercised or implemented
  - JTAG transport, several ST-Link probes at once, V1/V3 probes
  - NRST pin reset (not wired)
  - STM32 families other than the simulated F4 model
- known gaps:
  - the F1 flash-size register of the attached part reads 0xFFFF, so its 128 KB is a probed upper bound; the exact part number is not determined
  - the F4 flash layer is derived from reference manuals and the simulator and has never touched real silicon
  - SRAM block writes are about 32 KB/s (not optimized); reads about 102 KB/s
  - the probe sends no reply to DEBUG_EXIT; close sends it without waiting (a 2 s stall was fixed on real hardware)
  - genuine or counterfeit status of the probe is not determined
  - Linux only (usbfs)

### stm32dfu — STM32 ROM USB DFU bootloader (DfuSe, 0483:df11): STM32WB5x user flash below SFSA

**native USB DFU 1.1 + ST DfuSe control transfers**

- implementation: complete; validation: synthetic; dependency: native (the internal/usb layer (Linux usbfs, macOS IOKit through purego); dfu-util, STM32CubeProgrammer and libusb are not used (ADR 0040))
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | USB discovery | SIMULATED_ONLY | every 0483:df11 device, id stm32dfu/<USB serial> (<serial>@<port> for duplicates) |
  | descriptors and alt-setting memory map | SIMULATED_ONLY | DFU functional descriptor (wTransferSize, attributes), bcdDevice MSB (BCD) as bootloader version, DfuSe alt strings parsed into r/e/w segments, the Get command list decoded |
  | memory read (UPLOAD) | SIMULATED_ONLY | SRAM, option bytes, OTP, system region; 2..4096 bytes inline or a file; never at or above SFSA |
  | memory write (SRAM1) | SIMULATED_ONLY | SRAM1 [0x20004000, 0x20030000) only, allow_memory_write + confirm=write-memory; read back with UPLOAD (verify=match/mismatch, or unavailable when the ROM refuses it) |
  | secure boundary (SFSA) | SIMULATED_ONLY | FLASH_SFR option word at 0x1FFF8070 with its complement, cross-checked with the flash size and the flash alt; read-only when ambiguous |
  | flash backup / erase / program / verify / restore | SIMULATED_ONLY | page erase 0x41+address and DNLOAD inside [0x08000000, SFSA*4K) only, backup gate, tokens, allow_* permissions, read-back verify |
  | fus_info | SIMULATED_ONLY | reference table 0x20030000 and the word at 0x20030030 decoded like the ST-LINK plugin |
  | leave DFU | SIMULATED_ONLY | vector table in user flash below SFSA or SRAM1, SP/reset vector read (or caller-asserted) and checked; set address, zero-length DNLOAD, GETSTATUS=dfuMANIFEST |

- verified:
  - the DfuSe state machine, errors, dfuDNBUSY and the write guard against an in-process simulator of an STM32WB55 ROM bootloader (SFSA 0xCB, 0xF4, 0xE1)
  - mass erase, read unprotect and option-byte downloads are never sent (counted by the simulator)
- unverified:
  - any real ROM bootloader (the P-NUCLEO-WB55 USB dongle is to be validated read-only first)
  - the real alt strings and wTransferSize
  - whether the ROM allows UPLOAD from SRAM2a, OTP and DBGMCU
  - SetAlternateInterface on macOS against the ROM
  - leave semantics on the WB ROM (jump to flash or SRAM1)
  - DNLOAD/UPLOAD in SRAM1 on the WB ROM
  - the real bcdDevice and the dfuDNBUSY answer to the first GETSTATUS
- known gaps:
  - STM32WB5x only (other STM32 ROM bootloaders get descriptors and non-flash reads; their flash is refused)
  - option bytes are never written; no mass erase, no read unprotect
  - no FUS operations (the ROM starts the FUS; upgrades go through the ST-LINK plugin)

### telink — Telink TLSR825x (SWire)

**native SWS/SWire over UART**

- implementation: complete; validation: real-hardware-partial; dependency: native (a pvvx-style SWire programmer (TB-03F/TB-04 programmer firmware) on a USB-UART bridge; TlsrPgm and probe-rs are not used)
- verified:
  - VID/PID candidate discovery (no bytes written)
  - programmer info over a real CH340 link
  - target presence and chip id 0x5562 (TLSR825x family) rev 0x02
  - memory/peripheral read
  - flash JEDEC id, unique id and flash read (CPU stalled), repeated reads identical
  - halt and resume
  - reconnect between invocations
  - erase/program refused while the flash protection map is unverified (fail closed)
  - full-flash backup (two identical reads, manifest bound to flash unique id/JEDEC/chip id)
  - erase/program refused without a board-matched backup, with the CPU running, on factory, journal and undescribed sectors
  - standalone erase and program of one application sector with CRC + readback verify; the firmware boots afterwards
  - restore of application sectors from a backup (journals kept with skip_journals)
  - layout scratch-1m on a sacrificial 1 MiB module (JEDEC 0xc86014): erase and program in application, config and record sectors, full read equals the planned image
  - layout tb04-512k-nofactory on a board whose factory block is blank
  - hard reset and soft attach on the board
  - transport recovery: bounded read retries, stray-byte resync, capture retry
  - single-step from a stall and from a breakpoint stop
  - three hardware breakpoints (set, list, hit detection, step-over on resume, clear)
  - halt reason (request vs breakpoint) from the 0x610 stopped bit
  - whole application image programmed (782 pages, readback verified) and booted, twice
  - restore with allow_journals (46 sectors, flash hash equals the backup, firmware boots)
  - SRAM memory write with readback verify on a stalled core (MemoryAccess.watch prime, same SWWrite path as MemoryAccess.write)
  - MemoryAccess.watch: sleep/wake segments of a deep-retention sleeper (~5 s cadence, 10-17 ms awake windows) and priming on the first wake with halt_on_wake
- unverified:
  - the exact TLSR825x variant (chip id 0x5562 does not distinguish them)
  - memory write while the core runs (only stalled-core writes were checked)
  - PC write (the board ignored writes to 0x6bc; not offered)
  - the cause of the rare malformed first answer after opening the CH340 port (mitigated by settle, flush, resync and retry)
- known gaps:
  - only the TLSR825x family driver exists (TLSR826x/8208 chip ids are recognised but have no target driver)
  - board layouts: tb04-512k (factory block programmed) and tb04-512k-nofactory (factory block blank); 0x78000-0x80000 stays undescribed and refused
  - layout ts011f-tuya-1m (stock TS011F plug, 1 MiB) is read-only and has never been matched against a real board
  - layout scratch-512k, and restore with either scratch layout, were only tested with the simulator
  - DebugProbe.halt (stall) after a reset does not hold on firmware that starts a watchdog: the chip restarts; DebugProbe.attach alone keeps the core at the reset vector
  - optional TlsrPgm/probe-rs fallbacks are not wired

### tibsl — TI CC13xx/CC26xx/CC2538 ROM serial bootloader (UART)

**native ROM bootloader protocol over a UART (DTR/RTS or manual entry), passive USB-UART discovery**

- implementation: complete; validation: real-hardware-partial; dependency: native (plugins/uart serial ports (DTR/RTS changed in one TIOCMSET on Linux/macOS), internal/usb for discovery (IORegistry/sysfs); cc2538-bsl and Python are not used)
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | passive USB discovery with stable ids | REAL_HW_VERIFIED | CP2102 dongle and a CH340 board listed from the IORegistry with stable USB-location ids while both ports were held by other processes; nothing opened |
  | DTR/RTS bootloader entry (dtr-rts) | REAL_HW_VERIFIED | Sonoff ZBDongle-P style CP2102N: atomic (1,0)->(0,1)->(1,0) sequence entered the BSL on a CC2652P1F |
  | rts-dtr entry | SIMULATED_ONLY | same sequence with the roles swapped |
  | resync of a running bootloader | REAL_HW_VERIFIED | manual entry after an earlier session: 85-byte packet completed, PING |
  | identify | REAL_HW_VERIFIED | GET_CHIP_ID, ICEPICK, USER_ID, FLASH_SIZE, FCFG1 IEEE, CCFG backdoor on a CC2652P1F; equal to cc2538-bsl's values |
  | memory read | REAL_HW_VERIFIED | FCFG1 MAC_15_4 and flash |
  | flash read / backup / verify | REAL_HW_VERIFIED | 352 KiB read twice (19.5 s at 460800 Bd), SHA-256 equal, ROM CRC32 equal; unchanged sectors byte-identical to an independent cc2538-bsl backup |
  | program plan (dry run) | REAL_HW_VERIFIED | per-sector ROM CRC32 plan equal to the host diff |
  | reset to the application | REAL_HW_VERIFIED | lines released + COMMAND_RESET |
  | program | REAL_HW_VERIFIED | 284,696-byte image, 35 changed sectors erased/written, ROM CRC32 equal, reset_after booted it (CCFG sector untouched) |
  | sector/bank erase, restore | SIMULATED_ONLY | changed sectors only, CRC32 per sector and range, backup gate, tokens |
  | CCFG/CCA protected region and lockout check | SIMULATED_ONLY | confirm_config, CCFG sector last, bootloader/backdoor/pin/DAP/TAP/erase/protection checks |
  | CC2538 dialect | SIMULATED_ONLY | ERASE with size, reversed 4-byte MEMORY_READ, CCA checks |

- verified:
  - atomic DTR/RTS entry and reset to the application on a CC2652P1F ZBDongle-P
  - identify and CCFG decode
  - resync of an already synchronized bootloader
  - full-flash backup: two identical reads equal to the ROM CRC32, cross-checked with a cc2538-bsl backup
  - write planning by ROM CRC32 (dry run)
  - program of a whole application image with CRC32 verify and reset into it
  - passive discovery of the CP2102 dongle with a stable USB-location id
- unverified:
  - explicit erase and restore on hardware
  - the CCFG gate on a real write
  - rts-dtr wiring
  - CC2538, CC26x0/CC13x0, CC13x2x7/CC26x2x7 and CC1352 parts
  - Windows (no atomic DTR/RTS change)
- known gaps:
  - CC13x1/CC26x1 and unknown wafer ids are read-only
  - CC13x4/CC26x4 (CCFG at 0x50000000) not supported for writes
  - MEMORY_WRITE and SET_CCFG are never sent
  - no Intel HEX input (raw .bin only)

### uart — Serial port capture and TX

**serial (go.bug.st/serial)**

- implementation: complete; validation: real-hardware-partial; dependency: native (OS serial driver)
- verified:
  - open and TX on a real port
  - RX on a real port (see docs/notes/milestone-hw-validation-results.md)
  - RX over a pty
- unverified:
  - hardware flow control
  - baud rates above 115200
  - break and parity errors on a real line

### usbcap — USB capture analysis

**usbmon text input**

- implementation: partial; validation: synthetic; dependency: native
- verified:
  - parsing usbmon text format files and URB timeline events
- unverified:
  - live usbmon (needs root or debugfs access, not available here)
- known gaps:
  - capture level: URB / host-controller observation, not a physical bus analyzer

**physical USB bus analyzer**

- implementation: missing; validation: untested; dependency: vendor-sdk
- known gaps:
  - no bus-level backend written (packets, NAK, SOF, electrical errors are invisible to usbmon)

### usbhub — USB hub per-port power switching (PowerSwitch through uhubctl): power-cycle the port a registered device sits on

**uhubctl (external program) + passive USB topology (internal/usb) + core op usb-power-cycle**

- implementation: complete; validation: real-hardware-partial; dependency: external-tool (uhubctl in PATH, Homebrew or system locations, or HWLAB_UHUBCTL (GPL-2.0 program run as a separate process, not linked; ADR 0043); lsof for the open-port check)
- verified:
  - uhubctl -N listing parsed into hubs (USB 2 and USB 3 halves, ppps/ganged/nops, port power/connect state); every hub listed as a PowerSwitch device
  - usb-power-cycle dry run on a macOS host: the target's port found from its usb_location, the views of the same USB device (esprom, espusbjtag, uart) grouped, the hub's USB 3 companion named, nothing switched (docs/notes/usbhub-port-power-results.md)
  - power_cycle of one port of a USB 2.10 hub declaring ppps: uhubctl reported the port off (status 0000) and on again, and the device re-enumerated with a new bus address about 0.4 s after power on
- unverified:
  - that the hub removes VBUS: the rail is not measured and the attached chip's state after the cycle could not be read (rail_state is always unverified)
  - Linux (sysfs topology, uhubctl permissions)
  - a ganged or nops hub and a port behind a hub on real hardware (refusals simulated only)
  - root-hub ports
- known gaps:
  - macOS keeps the IORegistry entry of a device while its port is off, so device_left_bus stays false there; re-enumeration is detected by a new bus address/registry id
  - registered devices without a USB location cannot be placed: one that reports the same vid:pid as the device on the port refuses the cycle
  - devices held by another process are found through their serial nodes only (lsof); a JTAG/vendor-interface session of another process is not seen

### wstk — Silicon Labs Wireless Starter Kit (BRD4001A mainboard: AEM energy, PTI packet trace)

**native USB: J-Link EMUCOM channels of the kit's on-board J-Link (kit control 0x10000, AEM 0x10002)**

- implementation: partial; validation: real-hardware-partial; dependency: native (the jlinknative USB transport (Linux usbfs or macOS IOKit); Simplicity Commander, silink, JLinkExe and libjlinkarm are not used)
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | USB discovery | REAL_HW_VERIFIED | SEGGER VID with manufacturer "Silicon Labs" (product "J-Link Pro OB"); listing reads the board list once (~80 ms J-Link hold), then answers from a cache |
  | kits without AEM | REAL_HW_VERIFIED | only kits with a BRD4001/BRD4002 mainboard advertise PowerMeasurement and capture; an xG24 Explorer Kit (BRD2703A, kit fw 2.0.0) is identified read-only and listed without capabilities (aem: no); AEM requests on it are UNSUPPORTED_BY_ATTACHED_HW before the AEM channel is touched. BRD4002 (Wireless Pro Kit) is listed as an AEM mainboard from Silicon Labs' kit documentation, not from a run |
  | kit info and board list | REAL_HW_VERIFIED | firmware 1.4.6 build 1171, BRD4001A Rev A02 + BRD4183A Rev A00 with serials and dates, identical to Simplicity Commander's answer |
  | AEM capture (current + voltage) | REAL_HW_VERIFIED | 10 kHz, 256-sample buffers; 5 s captures delivered 50,000 contiguous samples (2.18 mA mean, 2.09-2.48 mA, 3.336 V) into the session; the parser matches Commander's CSV sample for sample on a recorded stream |
  | AEM accuracy | HYPOTHESIS_ONLY | values are the kit's own calibrated floats, passed through; not checked against a reference load |
  | AEM clock mapping | PROTOCOL_PARTIAL | kit microsecond buffer stamps placed through the millisecond message time and a minimum-offset estimator; that the message time is the queue time is inferred from observation. Against nRESET edges (BRD4001A fw 1.4.6 + BRD4187A) the samples are stamped 19-33 ms late, not within ~1 ms as assumed; the cause is not established |
  | target reset during an AEM capture (DebugProbe.reset) | REAL_HW_VERIFIED | the kit J-Link's nRESET pulsed through the capture's own USB connection (EMUCOM reads and probe commands serialised per operation), so the capture keeps running; markers on the timeline; BRD4187A seen in reset by the AEM (10-11 mA to ~0.48 mA for the hold, then the boot) on 4 of 4 resets (three experiment steps, one MCP device_invoke during an experiment_run) with no dropped buffer; a reset from a second process is refused (PROBE_BUSY); no SWD attach |
  | PTI over USB | NOT_IMPLEMENTED | the kit's USB tunnel for the debug channel needs a further channel set-up that could disturb the VCOM; use the Ethernet backend |
  | admin console over USB | NOT_IMPLEMENTED | not implemented (USB tunnel); use the Ethernet backend |

- verified:
  - discovery and identification of one BRD4001A/BRD4183A kit
  - PowerMeasurement.info and read_current
  - 5 s AEM captures through hwlab run (analysis and plot)
  - AEM stream parser against a recorded stream and Commander's CSV
  - nRESET pulses (10, 20, 50 ms) from an experiment step during 3 s AEM captures on a BRD4001A + BRD4187A
  - the same over MCP: device_invoke reset during an experiment_run collected with capture_status
- unverified:
  - AEM accuracy against a reference load
  - other mainboards (BRD4002A and later) and radio boards
  - long captures
  - a kit firmware other than 1.4.6
  - Linux (usbfs)
- known gaps:
  - the capture holds the J-Link exclusively: a debugger in another process cannot use the probe meanwhile; only the wstk plugin's own reset reaches the target (an experiment step, or device_invoke on the MCP server running the capture)
  - no PTI or admin console over USB
  - no target power or AEM mode control (deliberately); reset is the nRESET pin only, no SWD system reset
  - a reset outside a capture is not observed (nothing measures it)

**native Ethernet: admin console (TCP 4902) and debug channel (TCP 4905)**

- implementation: complete; validation: synthetic; dependency: native (the kit on the LAN (HWLAB_WSTK_HOSTS))
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | PTI capture (802.15.4 to pcapng + Packet events) | SIMULATED_ONLY | DCH v2/v3 framing and EFR32 PTI records decoded per Silicon Labs' public PTI documentation and Wireshark's dissector; tested on synthetic streams; the attached kit had no network and its target emits no PTI |
  | AEM polling over the admin console | SIMULATED_ONLY | one reading per poll (default 100 ms) from 'aem current'/'dbg info'; the reply formats are partly assumed |
  | read-only admin commands | SIMULATED_ONLY | allowlist of read-only commands; target, reset, debug-mode and calibration commands are refused |

- unverified:
  - any real kit over Ethernet
  - PTI channel and RSSI mapping on real frames
  - whether the debug channel streams without a command
- known gaps:
  - needs target firmware that enables PTI (RAIL applications do)
  - PTI shows only the target radio's own traffic

### xds110 — TI XDS110 probe: native SWD + two-pin cJTAG/ICEPick + JTAG chain scan + generic Cortex-M; real probes LP-XDS110ET (CC2340 target over SWD) and a stand-alone XDS110 (CC2652P ZBDongle-P over cJTAG); EnergyTrace range 0 (protocol partial)

**native Go XDS110 vendor protocol over Linux usbfs or macOS IOKit (interface 2) + generic ADIv5 (internal/adiv5) + generic Cortex-M (internal/cortexm) + JTAG chain scan (internal/jtag) + two-pin cJTAG with TI ICEPick routing and a JTAG-DP link (internal/ti/icepick, internal/adiv5/jtagdp, internal/ti/cc26xx) + target-memory RTT (internal/rtt); the wire protocol was reimplemented from observation of the real probe, OpenOCD xds110.c (GPL) and its pending two-pin cJTAG/ICEpick chip erase patches were read as a reference only**

- implementation: partial; validation: real-hardware-partial; dependency: native (Linux usbfs access to the probe's debug interface (udev rule in docs/hardware.md), or macOS IOKit through purego, no cgo (no setup; ADR 0035); OpenOCD, Code Composer Studio, DSLite, xdsdfu, Python and libusb are not used)
- capabilities:

  | Capability | Status | Evidence |
  |---|---|---|
  | macOS IOKit transport | REAL_HW_VERIFIED | the shared internal/usb IOKit transport with a stand-alone XDS110 (fw 3.0.0.32) on macOS: connect, version, clock, OCD_SCAN_REQUEST batches and full 352 KiB cJTAG backups of a CC2652P |
  | discovery | REAL_HW_VERIFIED | LP-XDS110ET 0451:bef3 (Texas Instruments, "XDS110 (03.00.00.22) Embed with CMSIS-DAP"), identity = USB serial (never bus/device numbers); 7 interfaces mapped |
  | XDS110 protocol (connect, version, framing) | REAL_HW_VERIFIED | interface 2 (vendor, OUT 0x02 / IN 0x83, 512 B): firmware 3.0.0.22, hardware id 0x23; XDS_VERSION round trip median 80 us over 500 calls |
  | JTAG chain scan transport | REAL_HW_VERIFIED | CJTAG_CONNECT + 320-bit scan ends in Idle; with nothing attached TDO reads all zeros and the scan reports stuck-low with no device. No TAP was ever found on hardware |
  | JTAG TAP enumeration with a real chain | UNSUPPORTED_BY_ATTACHED_HW | no target attached; chain parsing is tested against a synthetic TAP model only |
  | two-pin cJTAG (IEEE 1149.7 OScan1) activation | REAL_HW_VERIFIED | stand-alone XDS110 fw 3.0.0.32 (0451:bef3, serial LS420BFZ) to a SONOFF ZBDongle-P (CC2652P) wired TMS/TCK/RESET/3V3/GND only: XDS_SET_PROPERTY 4 answered -122, CJTAG_CONNECT format 7 activates OScan1 anyway; a second activation needs the nTRST pulse + 50 ms TCK run first (else all ones). The earlier four-pin jtag_scan read TDO stuck low because TDO is not wired on that board. OScan2 IMPLEMENTED_UNTESTED |
  | TI ICEPick-C routing (CPU DAP) | REAL_HW_VERIFIED | ICEPick IDCODE 0x3BB4102F (IR capture 0b000001), ICEPICKCODE 0x41611CC0, router writes in Pause states, CPU DAP (IDCODE 0x4BA00477) linked on Run-Test/Idle, chain IR capture 0x011; OCD_SCAN_REQUEST batches, no Test-Logic-Reset |
  | JTAG-DP link and MEM-AP over cJTAG | REAL_HW_VERIFIED | the same CC2652P: JTAG-DP v0 (no DPIDR, IDCODE reported), CTRL/STAT power-up, AHB-AP IDR 0x24770011, Cortex-M4 CPUID 0x410FC241; reads 20 KiB/s at 1 MHz, 90 KiB/s at 8.5 MHz; posted reads, in-order WAIT retry and reorder detection are unit-tested |
  | CC13xx/CC26xx identify and CCFG over cJTAG (chip_info, FlashProgramming.info/ccfg_info) | REAL_HW_VERIFIED | CC2652P (wafer 0xBB41, PG 3, USER_ID 0x3202F000: PA, 7x7 mm), 352 KiB, factory IEEE from FCFG1, CCFG decoded with the tibsl rules (internal/ti/cc26xx); ROM flash API entry points read |
  | CC13xx/CC26xx flash read/backup over cJTAG | REAL_HW_VERIFIED | full 352 KiB backup read twice at 1 MHz (34 s) and twice at 8.5 MHz (8 s) without halting the core: all four reads identical; manifest bound to ICEPICK_DEVICE_ID, USER_ID, IEEE and size |
  | halt/resume/registers over cJTAG | REAL_HW_VERIFIED | status, halt (PC in flash), read_registers, resume, status on the CC2652P |
  | CC13x2/CC26x2 program + verify (ROM flash API on the halted core) | REAL_HW_VERIFIED | the CC2652P ZBDongle-P: a full 352 KiB zigbee-rs router image (36 changed sectors erased and programmed through ROM_API_FLASH_TABLE FlashSectorErase/FlashProgram, BKPT return stub, VIMS off, every sector and the whole image read back: SHA-256 equal) in 31 s at 4 MHz, then a one-sector CCFG update in 13.5 s; CCFG gate passed (backdoor DIO13 -> DIO15 only with ccfg_override), debug stayed open, the image booted and joined ZHA |
  | CC13x2/CC26x2 erase (region/bank) and restore | SIMULATED_ONLY | same ROM driver as program; bank erase with TI's default security block and restore from a backup are exercised against the SYNTHETIC CC2652P model only |
  | reset over cJTAG (sysreset, nRESET, reset-and-halt) | REAL_HW_VERIFIED | the CC2652P: SYSRESETREQ and the nRESET pin both drop the two-pin format (debug_lost); the plugin re-attaches and proves the reset by S_RESET_ST or a cleared C_DEBUGEN. The re-activation's TCK run right after a reset makes the boot ROM wait for the debugger (halt in boot: PC 0x1000118E, SP in GPRAM); the plugin halts it there and either releases it (left_boot_rom checked by a PC sample) or runs it to an FPB breakpoint on the application reset vector (halted at 0x000000D8 = flash vector 1) |
  | debug-locked detection and ICEPick chip erase | SIMULATED_ONLY | a DAP that does not join after routing is reported as DEBUG_LOCKED with the ICEPick details; chip erase through test TAP 21 (IR 0x1, DR 0x22) follows OpenOCD's cc26xx_chip_erase (validated by its author on a CC2650); model only |
  | SWD attach / DPIDR / AP discovery | REAL_HW_VERIFIED | XDS110 command 0x0f against a user-owned CC2340 module powered with SET_SUPPLY 3300 mV: DPIDR 0x6BA02477, MEM-AP 0 IDR 0x84770001, Cortex-M0+ r0p1, CPUID 0x410CC601, identical to the CMSIS-DAP HID result. The earlier -615 was two swapped wires (SWDIO/SWCLK), not a probe bug |
  | clock control | REAL_HW_VERIFIED | SET_TCK accepted at 100k, 400k, 1M, 2.5M, 5.5M, 8.5M, 10M, 12M and 14M; the reply carries no rate. Host-timed rates are 5-15 % below nominal (USB overhead in the burst); no precision is claimed |
  | target identify | REAL_HW_VERIFIED | CC2340 module over the native XDS110 SWD path: Cortex-M0+ r0p1 (CPUID 0x410CC601) |
  | halt/resume | REAL_HW_VERIFIED | on the CC2340 through the native XDS110 SWD path: halt, resume, status confirmed; same results as through the CMSIS-DAP HID interface |
  | registers | REAL_HW_VERIFIED | 20 registers (r0-r12, sp, lr, pc, xpsr, msp, psp, special) read on the halted CC2340; the names and the stable values match the CMSIS-DAP result |
  | memory read | REAL_HW_VERIFIED | CPUID, SRAM 0x20000000 and 0x00000000 read over the native XDS110 SWD path; byte-identical to the CMSIS-DAP HID reads |
  | memory write | REAL_HW_VERIFIED | SRAM scratch window 0x20004780..0x20004880 on the CC2340: original bytes saved, 8/16/32-bit and aligned-boundary patterns written and verified, misaligned and out-of-range accesses refused, original bytes restored and verified exactly; no flash written. Same result as through CMSIS-DAP |
  | register write | REAL_HW_VERIFIED | r0, r4, r8, r12 and lr written with a known value, read back, shown not to disturb any other register, and restored exactly (PC and SP not written); writes while running are refused |
  | single-step | REAL_HW_VERIFIED | 100 single steps on the halted CC2340, each halt-confirmed, PC changed consistently (+2 x79, +4 x2, branches x19); 100 steps in one call took 0.39 s |
  | breakpoint (FPB) | REAL_HW_VERIFIED | discovered from FP_CTRL: 4 code comparators, no literal comparators, FPB revision 0 (Cortex-M0+ BPU). 5/5 rounds hit at the requested PC; the 4-slot fill, a refused 5th slot and a refused address outside the Code region behave as the hardware dictates; FP_CTRL and FP_COMP0-3 restored bit-exact. Same through CMSIS-DAP |
  | watchpoint (DWT) | UNSUPPORTED_BY_ATTACHED_HW | the CC2340 ROM table lists only the SCS and the BPU; DWT_CTRL reads 0 (NUMCOMP 0): no data watchpoint hardware exists on the attached core. Reported as UNSUPPORTED_BY_ATTACHED_HW, not NOT_IMPLEMENTED |
  | reset (SYSRESETREQ) | REAL_HW_VERIFIED | issued while running, while halted and with halt requested: the CC2340 re-gates MEM-AP 0 at the reset request, so the plugin re-enters the debug state through SACI (CC23xx layer, internal/ti/cc23xx) and reads the result back: reset and reset-and-halt are confirmed (reset handler breakpoint, pc), DPIDR/CPUID identical afterwards, no power cycle needed. The SWD clock is capped to 400 kHz around the AIRCR write (empirical: 600 kHz and above leave the SACI mailbox stuck, cause not understood). Same through CMSIS-DAP |
  | reset (VECTRESET core reset) | UNSUPPORTED_BY_ATTACHED_HW | Cortex-M0+ AIRCR is baseline-only: VECTRESET does not exist. Refused as UNSUPPORTED_BY_ATTACHED_HW |
  | reset (nRESET / SRST pin) | REAL_HW_VERIFIED | SET_TRST drives nRESET (level true = released): kind=hardware on the CC2340 resets the target (the pin is wired and the polarity is right); debug access is recovered through SACI without a power cycle, reset-and-halt works |
  | target_power_source (jumper P9) | REAL_HW_VERIFIED | the 20-pin 3V3 pin is the probe's own rail, selected by the manual jumper P9 (TGT VDD): XDS = 3.3 V, EXT = 0.1 V with nothing external attached. Measured with a multimeter in every state, see docs/notes/phase27-lp-xds110et-target-power.md. Not software-selectable |
  | target_power_switch | UNSUPPORTED_BY_ATTACHED_HW | XDS_SET_SUPPLY (0x32) is acknowledged with success but changes nothing on the LP-XDS110ET (hardware id 0x23): 3V3 pin 3.3 V with it off, on at 3300 mV and on at 2500 mV; same with P9 on EXT (0.1 V). Only the stand-alone XDS110 (0x21) has a programmable supply. DebugProbe.target_power returns UNSUPPORTED_BY_ATTACHED_HW here; a hard power cycle needs an external PowerSwitch (ADR 0033) |
  | target_power_switch (stand-alone XDS110, id 0x21) | IMPLEMENTED_UNTESTED | SET_SUPPLY layout (u32 millivolts + u8 enable) follows the public OpenOCD driver; no stand-alone XDS110 is attached, so it is not exercised |
  | target_power_measure (EnergyTrace) | REAL_HW_VERIFIED | the EnergyTrace current path is real: 6.96 mA with the CC2340 running, 35 uA while nRESET holds it in reset (and back to 6.97 mA on release), about 3 uA with the 3V3 wire removed, 2.5 uA with P9 on EXT. Accuracy against a calibrated load is separate and untested |
  | reconnect / rediscovery | REAL_HW_VERIFIED | one physical unplug/replug with the session open: DEVICE_GONE after 58 s of waiting for the user (no hang, no stale success), same serial rediscovered, firmware read after reopen |
  | concurrent open | REAL_HW_VERIFIED | a second open of interface 2 gets BUSY; after release it succeeds; 25 open/info/close rounds |
  | CDC / HID coexistence | REAL_HW_VERIFIED | only interface 2 is claimed; interfaces 0,1,3,4 stayed cdc_acm (ttyACM1, ttyACM2 opened while held), interface 5 stayed usbhid and the cmsisdap plugin used it at the same time |
  | performance: XDS_VERSION round trip | REAL_HW_VERIFIED | min 75 us, median 80 us, p95 92 us over 500 calls |
  | performance: target memory throughput | REAL_HW_VERIFIED | CC2340 over native XDS110 at 400 kHz, medians of 15: register block 18-19 ms, 16 B read 0.6-0.7 ms, 2 KiB read 28 ms, 256 B write 8.7 ms verified / 4.4 ms unverified, 100 steps 0.39 s. 2-3x faster than the CMSIS-DAP HID path on the same target |
  | EnergyTrace: stream capture (range 0) | PROTOCOL_PARTIAL | native clean-room decoder of the 256 kSPS stream on interface 6 (bulk 0x05/0x87): sequence 0x28..0x1f replayed exactly as observed, current matches the TI tool CSV within 2 nA over 768 samples. 10 s, 5 min and 10 min live captures (2.56M / 76.8M / 153.6M samples), repeated start/stop, cancel, 0 lost packets. Gain and offset come from the oracle, not an independent load; unknown: commands 0x28/0x46/0x30/0x31, prelude value, other ranges. docs/xds110-energytrace-protocol.md |
  | EnergyTrace: current accuracy against a calibrated load | IMPLEMENTED_UNTESTED | gain (15.135849 nA/count) comes from the TI oracle; no known load or PPK2 cross-check was available |
  | EnergyTrace: zero offset and target presence | REAL_HW_VERIFIED | a user-owned CC2340 board is wired to the 20-pin debug connector (pin 1 GND, 5 3V3, 11 nRST, 13 TMS, 15 TCK). Pulling the 3V3 wire during a 70 s capture: 6.95 mA connected, +3.4 uA (noise/offset) open, a 115 mA inrush when reconnected. The pin is live (3.3 V) without any capture running when jumper P9 is on XDS, so the stream does not switch it (phase 27 corrects the earlier claim) |
  | EnergyTrace: low current ranges (calibration 4 and 1) | HYPOTHESIS_ONLY | the probe reports calibrations for ranges 4 and 1, but the stream format at those ranges was never observed |
  | EnergyTrace: voltage and energy | NOT_IMPLEMENTED | the TI tool computes both host-side; the stream carries neither |
  | EnergyTrace: replay of the real stream | REPLAY_VERIFIED | sanitized fixture plugins/xds110/energytrace/testdata/real-lpxds110et: parser and command sequence tests run without the probe |
  | EnergyTrace: unplug during capture | REAL_HW_VERIFIED | probe removed during a 30 min capture: the capture ended in under a second, no hang, the 7.08M samples already stored stayed readable, no stop commands were sent to the missing probe, same serial rediscovered after replug and a new capture ran |
  | flash programming | REAL_HW_VERIFIED | FlashProgramming is served for TI CC23xx targets over SWD by the shared SACI layer (see the cc2340 entry; erase, program, verify and backup through this probe on the real chip) and for CC13x2/CC26x2 over cJTAG (read/backup on hardware, modification simulator-only, see above); other targets are refused with a clear error |
  | RTT (target memory) | REAL_HW_VERIFIED | SEGGER-compatible RTT read from target SRAM through the shared engine (internal/rtt, no SEGGER software): DebugProbe.rtt_info and an RTT capture (StartCapture with stream=rtt or any rtt_* setting; Log events on stream rtt), the same code path as the hardware-validated jlinknative RTT. On the CC2340 running zigbee-rs firmware: rtt_info found the control block at 0x20004bd0 with rtt_search_size=0x9000 (2048 B up buffer); captures recorded 28 boot lines (20 s) and a 338-line Zigbee join log (140 s) without loss or corruption. On a CC23xx every access leaves SACI like MemoryAccess.read. RTT and EnergyTrace captures exclude each other on one probe. rtt_write and re-attach after a reset during a capture are simulator-tested only |
  | RTT down channel (rtt_write) | SIMULATED_ONLY | exercised against the simulated Cortex-M and the CC23xx SACI model; the CC2340 firmware has no down channel |

- verified:
  - USB discovery of the composite LP-XDS110ET by serial; only the debug interface 2 is claimed
  - XDS110 framing, version/hardware id, SET_TCK acceptance, empty-chain JTAG scan, explicit no-target SWD error
  - CDC and HID coexistence, BUSY on a second open, 25 open/close rounds, one physical unplug/replug
  - bugs found while building it: slow-clock planning for old firmware rounded the period down (could exceed the requested clock; now rounds up); the stand-alone board was assumed to be a LaunchPad with a CC1352R1 (hardware id 0x23 is the standalone LP-XDS110ET)
- unverified:
  - the 3V3 pin voltage
  - the mapping of status -617 to a no-ACK error
  - EnergyTrace: absolute accuracy, ranges other than 0, voltage/energy, the voltage actually on the 3V3 pin
  - RTT: rtt_write, and a capture re-attaching after a target reset that happens during the capture
- known gaps:
  - the same physical probe is listed by both the xds110 and cmsisdap plugins (different USB interfaces); they can be open together
  - four-pin JTAG debug is not implemented (the probe's format 1 is used for chain scans); TI targets are debugged over two-pin cJTAG
  - over two-pin cJTAG a reset also resets the debug logic; reset-and-halt relies on the boot ROM's halt-in-boot wait (ICEPick wait-in-reset not implemented)
  - CC26x0/CC13x0 and CC13x4/CC26x4 are read-only over cJTAG
  - EnergyTrace uses a synchronous bulk read per packet; no loss was seen at 256 kSPS, but there is no pending URB between reads
  - the LP-XDS110ET cannot switch its 3V3 pin by software (measured, phase 27), so power-cycle recovery was NOT exercised; earlier notes that a 10 s supply-off recovered the target are superseded by SACI reset
  - rtt_info lists the CC2340 RTT channels with empty names (cause not yet investigated)
  - while an RTT capture holds interface 2, another process cannot invoke the probe (BUSY): reset the target before starting the capture
  - Linux (usbfs) and macOS (IOKit) only
