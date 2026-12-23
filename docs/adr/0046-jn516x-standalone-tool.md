# ADR 0046: a standalone JN516x backup tool for gateways (`jn516x-tool`)

## Context

The OpenLumi gateways (Xiaomi DGNWG05LM, Aqara ZHWG11LM: i.MX6ULL with a
JN5169 on `/dev/ttymxc1`) are flashed with OpenLumi's `jnflash`, a script
around NXP's `JennicModuleProgrammer` (`jnprogrammer`). That programmer has
flash and EEPROM read code but no option to use it, so a gateway's radio
firmware and its network (PDM in the EEPROM) cannot be backed up before it
is replaced. Testers of zigbee-rs-hub's ZiGate backend need that backup on
the gateway itself, without the hwlab core.

## Decision

`cmd/jn516x-tool`, a static binary (Go, CGO off; `GOOS=linux GOARCH=arm
GOARM=7` for the gateways), with the logic in `plugins/jn516x/jntool` on top
of the pure protocol package `jnbl`:

- `info`, `backup DIR` (flash twice, EEPROM twice; the reads must agree;
  files and manifest 0600, the directory 0700), `verify BACKUP`, `restore
  BACKUP` (only the same chip: chip id, factory MAC and size; only with
  `--confirm-restore <factory MAC>`; every precondition, the extension
  included, checked before the flash is erased; flash and EEPROM read back).
  The manifest is the plugin's (`hwlab-jn516x-flash-backup/1`) plus the
  code read protection and the tool, so FlashProgramming.restore takes these
  backups too.
- **Entry `openlumi`** as OpenLumi's `jnflash` (openlumi/openwrt,
  `package/utils/jntools/files/jnflash`, branch lumi-25.12): `memtool
  20E00E4=15` and `20E00E8=15`, GPIO 40 (SPI MISO) low, a 1 s RESET pulse
  on GPIO 41; at the end GPIO 40 high and another RESET pulse, also after an
  error or an interrupt. Entry `manual` for other boards.
- **One speed switch per session.** The chip is asked for at 38400 Bd only
  (bytes at another speed leave a real bootloader waiting for the rest of a
  garbled message), then switched once (default 1 MBd, as `jnprogrammer`).
  Without an answer at the new speed the GPIO entry resets into a fresh
  bootloader and the session goes on at 38400 Bd. The bootloader is back at
  38400 Bd when the session ends.
- **EEPROM**: natively when the bootloader version has the EEPROM bit, else
  through NXP's `FlashProgrammerExtension_JN5169.bin`, which is not
  distributed: the default path is `/usr/share/iot/`, where OpenLumi's
  `jntools` installs it (its public source carries it in
  `package/utils/jntools/src/jennicProgrammer/`); `--extension` names
  another. Without it the backup is flash only and says so.
- **The EEPROM is required**: `backup` fails without it unless `--eeprom
  auto` or `off` asks for a flash-only backup. NXP's extension as OpenLumi
  ships it (2,871 bytes, sha256 `3a703b62…`, lumi-22.03 to 25.12) declares
  2,812 bytes of text and carries 2,811; NXP's programmer checks only that
  the text is not longer than the whole file and sends the declared length.
  `jnbl.ParseExtension` accepts exactly that, a partial final text word
  (padded with zero), and refuses anything shorter.
- **Only that extension runs**: it is code the bootloader runs from RAM, so
  the tool sends nothing to RAM unless the file's SHA-256 is OpenLumi's
  (`3a703b62be6ac85bd2e1113488a507715553f1fda0264997513445f785f2903e`;
  static inspection found no nonvolatile write it does on its own). The
  full build runs another only with `--any-extension`; the read-only build
  has no such option.
- **SHA256SUMS** beside the backup, for `sha256sum -c` on any machine;
  `check BACKUP` checks the files against the manifest offline (no root
  needed). The destination must be new or empty and have room for the
  flash, EEPROM and some margin; the files are written as `.part`, renamed
  when all are written, `SHA256SUMS` last; an interrupt or error before
  that leaves no backup files (a directory the tool created is removed).
- **`verify` is not part of proving a backup**: it reads the chip again in
  another bootloader session after the firmware ran, and a ZiGate saves
  records at start, so a correct backup can differ. The two matching reads
  inside `backup`, `check`, and `sha256sum -c` of the copy prove it.
- **Root**: hardware commands need root (GPIOs, the port, other
  processes' open files); `check` and the simulator do not.
- **Code read protection**: a level 1 part (seen on a JN5169 plug module:
  its index sector and MAC read, its settings word says level 1) refuses
  flash reads, so `backup` fails with exit status 3; only
  `--allow-no-backup` records the chip without data and exits 0. Only an
  explicit refusal of an index-sector read (a status answer) counts as
  protection; a read without a valid answer is a link failure and ends the
  session.
- **The port**: refused while another process has it open (`/proc/*/fd`),
  before the port is opened and again after (before the GPIOs are
  touched), unless `--force`. The check fails closed: no `/proc`, or a
  process whose open files cannot be read (not root), refuses.
- **The end**: returning the chip to its application is part of every
  command; a failure there (a GPIO not written) fails it with exit status
  5, which takes precedence over the command's own result. Recovery after
  a crash of the tool itself (no cleanup ran) is not automatic: `info`
  again (its cleanup releases the GPIOs) or a full power cycle of the
  device.
- **Restore order**: the extension parsed and the EEPROM read before
  anything is erased; then the whole flash erased (nothing bootable), the
  EEPROM written, the flash written with the boot header last. Interrupted
  at any step before the boot header the chip boots only its bootloader;
  restore again completes it. Interrupted during the final read-back, the
  flash is complete (boot header included) and the chip may start the
  restored firmware unverified: restore again (`verify` may differ
  legitimately once that firmware has run).
- **One eligibility check of a backup** (`Session.Restorable`) for restore
  and flash: this chip's, the whole flash with a boot header, an EEPROM copy
  of the chip's size (required by flash). flash never accepts a backup that
  restore would refuse.
- **`flash IMAGE`** (`--backup DIR` or `--no-backup`): one program enforces
  the order the gateways need. Checked first: the image's SHA-256 against
  `--sha256` (from the guide's line for the board, not from beside the
  file), the image complete by its own header (`jnbl.CheckApplication`: the
  flash image length at 0x20 equal to the image's, the data section and both
  entry points inside it; a truncated or padded image fails), the image (an
  NXP .bin of this part), the board (`/tmp/sysinfo/board_name`, else the device tree) against
  the RF module name the image carries (`xiaomi,dgnwg05lm`: `JN5169-001-M00`;
  `aqara,zhwg11lm`: `ZHWG11LM SKY66112`; LEGACY images carry none and are
  refused on both; `--any-image` skips the check), the backup (this chip's,
  with its EEPROM, the chip's flash still equal to it) and EEPROM access.
  Then: the flash erased, the EEPROM erased (the old network: a fresh
  start), the image written with the boot header last and read back, the
  chip reset, and the new firmware asked for its version (ZiGate `0x0010`
  at 115200 Bd). A read-protected part is programmed blind only with
  `--no-backup`. What the flash holds (`ClassifyApplication`; `info`, and
  `info --image FILE --sha256 HEX` against the intended image): none (no
  boot header), invalid (a boot header but not a complete application by
  its own structure, e.g. a write interrupted in the header's own block,
  which is written last), present but unverified (complete by its
  structure, not compared), the intended image verified, the intended
  image's header over still-erased bytes (interrupted) or over different
  bytes (a failed write), or another complete application. After an
  interruption the same command refuses (the flash is no longer the
  backup's); `--retry` with the same backup checks the backup again as
  always and goes on for none, invalid, interrupted and failed writes of
  this image; it refuses the image already verified (probe it) and another
  complete application (never overwritten by a retry).
- **Read-only build** (tag `jn516x_readonly`): `info`, `backup`, `verify`
  and `check` only; no restore, no flash and no erase or flash or EEPROM
  write is linked in (RAM writes load NXP's extension). The first kit for gateway
  testers is this build.

- **Testers' wrapper** `openlumi-backup.sh`: records which services held
  the port, stops them, runs `info`, `backup`, `check`, and starts exactly
  those again on every exit, with a report to send (no keys). Tested with
  stubs under dash and BusyBox ash.

## Unverified

Tested against `jnbl`'s simulator (EEPROM natively and through the
extension, OpenLumi's real extension file when `JN516X_EXTENSION` names a
copy, code read protection, an unanswered index read, other refusals that are not
protection, a link that fails at the high speed, SIGINT and SIGTERM during a
backup, a failed release, an unknown extension, an occupied or full
destination, an interrupted publish) and
the GPIO sequence against a fake sysfs. Not run on either
gateway: whether their JN5169s are read protected (to be checked per device
with `info`), the bootloader's EEPROM bit, and NXP's extension from
OpenLumi's package against a real chip.
