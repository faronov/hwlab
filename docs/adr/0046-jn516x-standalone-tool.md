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
- **Code read protection**: a level 1 part (seen on a JN5169 plug module)
  refuses flash reads, so `backup` fails with exit status 3; only
  `--allow-no-backup` records the chip without data and exits 0.
- **The port**: refused while another process has it open (`/proc/*/fd`),
  unless `--force`; the serial library also opens it exclusively.

## Unverified

Tested against `jnbl`'s simulator (EEPROM natively and through the
extension, code read protection, a link that fails at the high speed, an
interrupt) and the GPIO sequence against a fake sysfs. Not run on either
gateway: whether their JN5169s are read protected (to be checked per device
with `info`), the bootloader's EEPROM bit, and NXP's extension from
OpenLumi's package against a real chip.
