# Licenses and provenance audit

Audit date: hardware-validation + release-hardening milestone. License chosen by
the owner on 2026-12-23.

## Conclusion

hwlab-owned code is licensed **MIT OR Apache-2.0** ([LICENSE-MIT](../LICENSE-MIT),
[LICENSE-APACHE](../LICENSE-APACHE)), **except `plugins/ppk2/`**: see
[PPK2](#ppk2-historical-gpl-source-reference). The documented linked dependencies
are permissively licensed, the declared derived-work input (BSD-3-Clause) is
attributed, and cc-tool (GPL) is optionally executed as a separate process.
This is a provenance sanity check, not an independent proof of source
originality.

## Linked Go dependencies (`go list -deps -test ./...`)

| Module | License |
|---|---|
| modelcontextprotocol/go-sdk, google/jsonschema-go, segmentio/asm, segmentio/encoding | MIT |
| gopkg.in/yaml.v3 | MIT (+ Apache-2.0 for the libyaml port, see its NOTICE) |
| spf13/cobra, google.golang.org/grpc, genproto googleapis/rpc, ebitengine/purego | Apache-2.0 |
| spf13/pflag, yosida95/uritemplate, go.bug.st/serial, golang.org/x/{image,net,oauth2,sync,sys,text,time}, google.golang.org/protobuf | BSD-3-Clause |

Binary redistribution must carry these notices (Apache-2.0/BSD/MIT attribution);
a third-party notices bundle should be generated at release time.
Checked by reading each module's LICENSE file in the module cache; modules that
are only in `go.sum` / the module graph and not linked were not audited.

## Vendored and generated code

* `third_party/saleae/saleae.proto`: Saleae Logic 2 Automation API, **Apache-2.0**
  (LICENSE and NOTICE kept in `third_party/saleae/`); only change: `go_package`.
  Generated `plugins/saleae/internal/saleaepb` carries the upstream header
  comments and is covered by the same license.
* `third_party/esp-flasher-stub/*.json`: Espressif esp-flasher-stub v2.0.0 prebuilt RAM
  stubs, **Apache-2.0 OR MIT** (LICENSE-APACHE, LICENSE-MIT and provenance kept in that
  directory), uploaded unchanged into ESP chips by the `esprom` plugin.
* `proto/hwlab/**` and its generated Go: hwlab-owned.

## BSD-derived CC-Debugger code

`plugins/ccdebugger/native` is a Go port of the BSD-3-Clause reference
(`cc2530-zigbee/tools/cc_debugger.py`, `cc2530_debug.py`, copyright "cc2530-zigbee
contributors"). The BSD notice is reproduced in
`plugins/ccdebugger/native/NOTICE`. BSD-3-Clause is compatible with an Apache-2.0
project; the notice must stay with the source and binary distributions. The
reference tree is the same owner's project, so a dual statement is also possible.
Target-side commands, the flash controller, DMA and CRC behaviour follow TI's
public CC253x documentation (SWRU191F). The native erase/program/verify code
(phase 15) was written independently from that documentation, the BSD reference
and real-hardware observations.

## FTDI / MPSSE / JTAG (`plugins/ftdi`)

Written independently from FTDI AN_108/AN_135 and IEEE 1149.1. OpenOCD
(GPL-2.0) config values for the Sipeed RV-Debugger (VID:PID, channel,
`layout_init`, speed) were treated as hardware facts; no OpenOCD code was copied,
linked or executed. The Sipeed RV-Debugger-BL702 firmware (Apache-2.0) was only
read as behavioural evidence. Details: `plugins/ftdi/NOTICE`,
[ADR 0028](adr/0028-native-ftdi-mpsse-jtag.md). OpenOCD is an optional external
cross-check and is never required.

## Espressif USB Serial/JTAG and RISC-V Debug Module (`plugins/espusbjtag`, `internal/riscv`)

Written independently from the RISC-V Debug Specification 0.13 and IEEE 1149.1.
The wire protocol of Espressif's USB-JTAG bridge was read from the protocol
description in the OpenOCD driver (GPL-2.0) as documentation only; no OpenOCD
code was copied, translated, linked or executed, and the result was checked and
corrected against a real ESP32-C6. Details: `plugins/espusbjtag/NOTICE`,
[ADR 0029](adr/0029-espressif-usb-jtag-riscv-dm.md), [ADR 0030](adr/0030-esp32c6-flash-and-debug.md).
The ESP32-C6 register addresses and bit positions used by the flash, watchdog and
security code (`plugins/espusbjtag/esp`) were read from public ESP-IDF headers
(Apache-2.0) as documentation; no code was copied and the behaviour was verified
on real hardware. OpenOCD, esptool and ESP-IDF are optional external references
and are never required.

## Espressif serial bootloader (`plugins/esprom`, `third_party/esp-flasher-stub`)

The protocol client (`plugins/esprom/rom`) was written independently from
Espressif's public *Serial Protocol* documentation (esptool docs,
advanced-topics/serial-protocol), the ESP32-S3 TRM (USB-Serial/JTAG reset
tables 33.3-2, 33.4-3, 33.4-4) and ESP-IDF v5.5.1 register headers and eFuse
tables (Apache-2.0, read as documentation). The esp-flasher-stub sources
(Apache-2.0 OR MIT) were read for the stub's behaviour, and the Apache-2.0
espflash `SecurityInfo` flag table cross-checked the GET_SECURITY_INFO bits.
**No esptool code (GPL-2.0-or-later) was copied or translated, and no
esptool-shipped stub is included.**

Vendored binaries: the prebuilt esp-flasher-stub v2.0.0 images for esp32,
esp32s3, esp32c6, esp32h2, esp32c5 and esp32s31 (`third_party/esp-flasher-stub/*.json`),
**Apache-2.0 OR MIT** at the user's option (both license texts kept
unchanged; the images include esp-stub-lib, same licensing). Release tag,
commit and SHA-256 of each file are recorded in
`third_party/esp-flasher-stub/README.md` and checked by a test. Binary
redistribution must carry the Apache-2.0 or MIT notice.

## ST-Link V2 and Cortex-M debug (`plugins/stlink`, `internal/cortexm`)

Written independently from the ARM ADIv5 / ARMv7-M documentation. The ST-Link V2 USB command
set was read from stlink-org/stlink (BSD-3-Clause) as a protocol reference and corrected against a real
probe; no code was copied. OpenOCD (GPL-2.0) was consulted for behaviour only and is neither copied nor
run. STM32 register and device-id tables come from ST reference manuals; the F1 flash loader is a hwlab-owned Thumb routine. Details: `plugins/stlink/NOTICE`,
[ADR 0031](adr/0031-native-stlink-cortexm.md). No external tool is required.

## cc-tool (GPL-2.0)

* No cc-tool source was copied or mechanically translated. Grep of the tree for
  cc-tool identifiers (`cc_253x`, `CCProgrammer`, `cc_debug_interface`,
  `usb_device.cpp`) finds nothing; the only mentions are statements that nothing
  is derived from it (`native/protocol.go`) and the registry.
* `plugins/ccdebugger/tool.go` runs a user-installed `cc-tool` via `os/exec` as a
  separate process (`exec.LookPath("cc-tool")`); nothing is linked or bundled.
  Optional external tool.
* Limitation of this audit: it relies on the recorded development process (the
  native backend was written from the BSD reference and TI documents) and on the
  absence of upstream identifiers; no automated code-similarity scan against
  cc-tool was run. Do one before a public release if provenance must be proven.

## PPK2 historical GPL source reference

The original PPK2 codec consulted IRNAS `ppk2-api-python`, licensed GPL-2.0;
[ADR 0008](adr/0008-ppk2-protocol-sources.md) records that source reference.
This was omitted from the initial license summary. Source availability and
the absence of a Python runtime dependency do not establish non-derivation
The Xtensa On-Chip-Debug support (`internal/xtensa`) and the ESP32-S3 profile
were written independently ([ADR 0038](adr/0038-xtensa-esp32s3.md)). Instruction
encodings and special-register numbers come from Cadence's public *Xtensa
Instruction Set Architecture Reference Manual*. OpenOCD's Xtensa and ESP32-S3
sources (GPL-2.0) were read as a reference only for interface facts (TAP
instruction codes, debug-register numbers and bits, the OCD-only LDDR32.P /
SDDR32.P / RFDO encodings, power-up order); no code was copied, translated,
linked or executed. ESP32-S3 register addresses, eFuse field positions and
flash-pin numbers were read from ESP-IDF v5.3 headers and `esp_efuse_table.csv`
(Apache-2.0) and the ESP32-S3 Technical Reference Manual; esptool (GPL-2.0+)
and its documentation were consulted for facts only (image chip id, SPI1 base,
watchdog keys, ROM-loader commands). Every constant used on the board was
checked against the real ESP32-S3 where it could be read.

or GPL compliance. Until the codec is reviewed or rewritten from
measurements, `plugins/ppk2/` is excluded from the MIT OR Apache-2.0 grant.
`jn516x-tool` does not contain it.

## External vendor software (not relicensed, not redistributed)

* Bouffalo Lab `eflash_loader` RAM helper (binary from `bflb-mcu-tool` 1.10.0, PyPI metadata MIT): loaded into the BL702 by the `bflb` plugin from the path in `HWLAB_BFLB_EFLASH_LOADER`; not redistributed. The `bflb` ISP client is a clean Go implementation of the boot-ROM/helper framing and command codes, written against the behaviour of `bflb-mcu-tool` 1.10.0 and measurements on the chip; no Python code was copied, and `bflb-mcu-tool` is not run; see [ADR 0036](adr/0036-bflb-native-isp.md).
* TI ROM serial bootloader (`tibsl` plugin): a clean Go implementation written from the TI technical reference manuals (SWCU117/SWCU185 "ROM Bootloader", SWRU319); the behaviour of `cc2538-bsl` (JelmerT, BSD-3-Clause) was used as a cross-check only. No code was copied and `cc2538-bsl` is not run.
* ST PowerShield firmware (`lpm01a` plugin): a clean Go implementation written from ST UM2269 and UM2243 only. No code from ST or from other projects was read or copied, none was taken from `plugins/ppk2/`, and ST's firmware is not distributed ([ADR 0055](adr/0055-lpm01a-powershield.md)).
* NXP JN516x serial bootloader (`jn516x` plugin): a clean Go implementation written from NXP JN-AN-1003 "JN51xx Boot Loader Operation" and the observable protocol (community sniffer logs of NXP's programmer, the behaviour of the ZiGate flasher and JennicModuleProgrammer forks); no NXP or community code was copied and none of these tools is run. NXP's flash programmer extension (`FlashProgrammerExtension_JN5169.bin`/`_JN5168.bin`, proprietary, from the JN51xx Production Flash Programmer JN-SW-4407) is **not distributed**: the plugin loads it into the chip's RAM from `$HWLAB_HOME/jn516x/` only when the user has put it there ([ADR 0045](adr/0045-jn516x-serial-bootloader.md)). `jn516x-tool` loads it from `/usr/share/iot/`, where OpenLumi's `jntools` package installs it, or from `--extension` ([ADR 0046](adr/0046-jn516x-standalone-tool.md)).
* Silicon Labs Simplicity Commander and `silink` (proprietary): not run by hwlab. They were used during development only as behavioural oracles: their USB traffic against a real WSTK was recorded at the IOKit API level to establish the EMUCOM, kit-control and AEM byte layouts. The `wstk` DCH/PTI parser is a clean Go implementation written against Silicon Labs' public debug-channel documentation (the `doc/` pages of the `java-pti` repository, Silicon Labs MSLA) and the field layout described by Wireshark's `packet-silabs-dch.c` (GPL-2.0-or-later); no code from either was copied. See [ADR 0037](adr/0037-wstk-native.md).
* SEGGER J-Link software (`JLinkExe`, proprietary): run as an external tool by `jlink-segger` only. `jlink-native` does not use it at runtime (only as a behavioural oracle in tests) and incorporates no GPL J-Link code (libjaylink/OpenOCD); see [ADR 0034](adr/0034-native-jlink.md).
* Saleae Logic 2 (proprietary application): reached over its Automation gRPC API.
* PicoSDK (proprietary): **not used at all yet**; the picoscope plugin has a
  simulated backend and no PicoSDK binding is vendored.
* nRF Sniffer firmware, tshark, cc-tool: user-installed, external.

## Other

* Retained bench fixtures use fictional device identifiers. Live-network
  packet bytes are replaced with synthetic frames, and the large PPK2
  baseline fixture is decimated. Raw Saleae capture stays local and is not
  committed. Scope and limitations are documented in `testdata/README.md`.
* CherryUSB/BL702 firmware was a device-side behavioural reference, not
  vendored host source. TI XDS110/EnergyTrace work records the TI tools as
  external behavioural oracles, not source inputs; see
  `docs/xds110-energytrace-protocol.md`. Native J-Link provenance is recorded
  in ADR 0034. These recorded development claims need an independent review
  before public release if originality must be established.
* No Python code is part of the runtime.
