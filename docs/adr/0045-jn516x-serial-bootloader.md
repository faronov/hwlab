# ADR 0045: NXP JN516x serial bootloader (`jn516x`)

## Context

ZiGate-style coordinators, Xiaomi/Lumi modules and many bare Zigbee modules
carry an NXP JN5169 or JN5168 (JN516x family; the JN5161 and JN5164 share the
JN5168 die). They are flashed over UART0 through the chip's serial
bootloader, entered by holding SPI MISO low while RESET_N is released. The
existing tools are NXP's Windows `JN51xxProgrammer.exe`, the C
`JennicModuleProgrammer` (NXP-licensed source) and several Python flashers.
hwlab needs the same operations natively (identify, backup, program, verify,
restore, reset) behind its FlashProgramming capability, CLI and MCP tools,
with the backup gate, tokens and BUSY/job handling of its other bootloader
plugins, and without vendoring NXP code or binaries.

## Decision

A new plugin `jn516x` with a pure protocol package `plugins/jn516x/jnbl` and
an in-process synthetic bootloader (`jnbl/sim.go`) for the tests.

**Protocol.** Written from NXP JN-AN-1003 "JN51xx Boot Loader Operation" and
the observable behaviour of NXP's programmer as recorded by community
sniffers (grafalex82's jn51xx_flasher write-up) and community flashers
(ZiGate's flasher, JennicModuleProgrammer forks), used as protocol
documentation only; no code was copied. Messages `[len][type][payload][xor]`,
response type = request + 1 with a status byte. Requests: GET_CHIPID (0x32,
the answer may carry the bootloader version), SET_BAUD (0x27, divisor of
1 MHz: 26, 9, 4, 2, 1), FLASH_READ_ID (0x25, internal flash CC EE),
SELECT_FLASH (0x2C, type 8), FLASH_READ/PROGRAM (0x0B/0x09, 128-byte chunks,
little-endian addresses), FLASH_ERASE (0x07), SECTOR_ERASE (0x0D),
RAM_READ/WRITE (0x1F/0x1D), RUN (0x21), RESET (0x14). The index sector words
are read through RAM_READ at 0x01001000 + page<<8 + word<<4: ATE settings
(flash/RAM size, majority of three words), customer settings (code read
protection, JTAG, brown-out), customer MAC (page 5 word 7) and factory MAC
(page 5 word 8). The NXP .bin firmware id (flash code << 24 | RAM code << 16 |
part >> 12, e.g. 0x0F03000B for the JN5169) is checked against the chip and
stripped. Reads and writes that change nothing on repetition are retried after
a lost or corrupt answer; erase, SET_BAUD, RUN and RESET are not.

**Entry.** `bsl_entry` dtr-rts (DTR -> MISO, RTS -> RESET_N), rts-dtr or
manual, and `entry_circuit` direct (an asserted line pulls its pin low:
adapter wired straight to the module), inverted (one transistor per line) or
crossed (two-transistor auto-reset circuit, where both pins cannot be low
together). Both lines change in one TIOCMSET. Manual entry polls GET_CHIPID
for `manual_wait_ms` while the user resets the board. A bootloader left at a
higher speed by an earlier session is found again at that speed.

**Writes.** `program` erases and rewrites only the 32 KiB sectors whose
content changes, highest first so the boot header in sector 0 is written
last, keeps every other byte (application data sectors such as a flash
credential store above the image) and reads every written sector back. The
JN516x bootloader has no checksum command, so all verification is by read
back and backups read twice. NXP's programmer always erases the whole flash
(FLASH_ERASE); SECTOR_ERASE is in JN-AN-1003 but not used by it, so it is
unverified on silicon: when the first sector erase is refused or not answered
nothing has been erased and the plugin says so; `erase=chip` (second token)
falls back to the whole-flash erase.

**EEPROM and OTP.** The data EEPROM (PDM: network key, frame counters) and
index-sector writes are not served by current JN516x bootloaders (unless the
bootloader version sets bits 25/24). NXP's programmer loads a RAM "flash
programmer extension" for them: the .bin is parsed (text/BSS/entry from the
image header), its text written to RAM and read back, BSS cleared and run;
EEPROM requests 0x3A/0x3C/0x36 and PROGRAM_INDEX_SECTOR 0x38 then work, and
RUN 0x66 returns to the bootloader, which restarts at 38400 Bd. The extension
is an NXP binary: hwlab does not distribute it; the user copies it to
`$HWLAB_HOME/jn516x/FlashProgrammerExtension_JN5169.bin` (or _JN5168). Only
that fixed location is read, so MCP callers cannot point the plugin at other
host files. Without it, backups contain the flash only and say so.

**Safety.** Reads never write. Erase, program, restore, reset and mac_write
are CONFIRM methods with their own tokens; erase, program and restore need a
verified backup of the same chip (chip id, factory MAC, flash size). The EEPROM
is only touched by `erase mode=eeprom` (needs a backup that includes it) and
`restore include_eeprom=true` (second token). The index sector is never
erased; `mac_write` programs the customer MAC word once, only when it is still
blank, and reads it back. Customer settings (CRP, JTAG) are never written.
Parts with code read protection are identify-only. Ports where tibsl or esprom
identified their chip are refused unless `allow_other_chip=true`.

## Consequences

* JN5169/JN5168 modules can be backed up and flashed from the CLI and over MCP
  like the other bootloader plugins; a flash credential sector above the
  image survives a firmware update.
* Everything is synthetic until a JN516x is connected: the support matrix
  lists the plugin as `synthetic`, each capability as SIMULATED_ONLY.
* EEPROM backup, PDM erase and the OTP MAC depend on a file the user must
  obtain from NXP.
* JN5172/JN5179 (little-endian, different memory map) and JN5189/K32W (ISP
  protocol) are out of scope.
