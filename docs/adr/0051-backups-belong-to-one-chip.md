# ADR 0051: A backup belongs to one chip and is never overwritten

Status: accepted (simulators only; no hardware was run for this change)

## Context

Every programmer had its own backup files, with the same gaps in different
places.

- A CC23xx backup was named after the main flash only. After a change of the
  CCFG alone the next backup replaced the first one, and with it the only copy
  of the original CCFG.
- `stlink`, `stm32dfu`, `jlink` and the CC23xx service accepted the backup of
  any board of the same type. A restore then replaced the network state and
  the keys of the connected board without a copy of them.
- A CC23xx restore wrote the CCFG of the backup without the permission and
  the acknowledgement that `ccfg_program` needs for the same write.
- The `jn516x` plugin learned that it could not write the EEPROM after it had
  replaced the flash.

**Threat model.** Accidents of an honest operator (the wrong board, the wrong
file, a forgotten change) and failures of power and USB in the middle of an
operation. Not somebody who edits manifests or plants links: whoever can do
that can also write the flash.

## Decision

**One store.** `internal/flashbackup` names, writes and reads the backups of
all programmers. A backup is `<name>.bin`, one file per separately stored
region (`.ccfg`, `.eeprom`, `.index`) and `<name>.bin.json`. The name holds the
chip's id and a digest over identity and every region, so two states never
share a name. The files are flushed to the disk before the manifest is
written, and the manifest before the call returns: files without a manifest
are no backup. Every backup is read back and checked before it is reported,
also when the same state was already stored. Nothing is overwritten.

**One comparison.** A new manifest is judged only by the identity in it, by one
function, for all plugins: MCU family and flash geometry must be equal, then
the unique id. The id is read from the chip again for every call that
modifies it, never taken from the session, the adapter or what is remembered
about a port. A blank register (all 0 or all F) is no id. An id register that
does not answer is an error, not a chip without an id.

| Plugin | Identity |
|---|---|
| `stlink`, `stm32dfu` | unique id (UID96; STM32WB: UID64); they accept each other's backups |
| `jlink` | EFR32 series 1 and xG21 to xG28 (not xG26) DEVINFO, nRF51/nRF52/nRF5340 FICR DEVICEID, STM32 unique id; other parts have none |
| `espusbjtag`, `esprom` | factory MAC in eFuse |
| CC23xx (`xds110`, `cmsisdap`) | die id, stored as a fingerprint (ADR 0032) |
| `tibsl`, `xds110` cJTAG | FCFG1 IEEE address |
| `jn516x`, `bflb` | factory MAC |
| `telink` | unique id of the flash |
| `jlink`, PHY62xx loader | none |

The die id of a CC23xx is only readable in SACI. A backup therefore restarts
the device; its result and its description say so.

A backup of an earlier version has none of the new fields. The plugin's own
fields then tell what they can: the factory address where one was recorded,
otherwise nothing. The USB serial number in old `espusbjtag` backups proves
nothing, boards share them.

**Restore**

- The backup of this very chip needs nothing new.
- One of another family or flash geometry is refused, whatever is passed.
- One of another chip, or one where either side has no id, needs
  `confirm_clone=clone-addresses-and-keys` in the call itself; a value in the
  device configuration does not count. hwlab then takes a full backup of the
  connected chip, in the same halted session, right before the first write.
  Its path is in the result and in every later error.
- If the connected chip cannot be read (a CC23xx whose CCFG is erased or
  invalid, or whose debug access is locked), the result says that there is no
  backup, and the token still allows the restore: it is then the only way out.
- `tibsl`, `esprom`, `jn516x`, `xds110` over cJTAG, `telink` and `bflb` never
  restored the backup of another chip and still refuse it. The first four
  accept the token when an id is unknown; the last two refuse to work on a
  chip without an id at all.

**Change.** `erase` and `program` refuse a `backup=` of another chip, also when
its contents are equal. Where nobody can tell which chip it is of, it must
equal the flash. `program` refuses a file that has the manifest of a backup
next to it: `restore` is what asks which chip it is of. The PHY62xx loader of
`jlink` has no `restore`; there `program` takes a backup and judges it like
one.

**CCFG of the CC23xx**

- Every path that writes a CCFG the device does not hold passes one gate:
  `ccfg_program`, `restore`, and `program` into an erased device. It needs
  `allow_ccfg_write`, and `security_ack` when the change is security relevant,
  when it touches bytes hwlab does not decode, or when the device's own CCFG
  is gone. The comparison is byte by byte. The refusal names every flag that
  is needed and which is missing.
- hwlab changes such a chip only through SACI verify, chip erase and program.
  A CCFG that forbids one of them is never written, and a backup that holds
  one does not serve for an erase. One exception: a chip that has lost its
  CCFG gets its own back from a backup with the same proven id. The result
  says that hwlab cannot change that chip afterwards.
- `program` into an erased device takes the CCFG only from a backup with the
  same proven id.

**JN516x restore.** Extension, size and access of the EEPROM are proven before
the first erase, and that extension is the one that runs later. Whenever
anything is written, the sector with the boot header is erased first and
written last, with or without EEPROM: an interrupted restore leaves a chip
that starts its bootloader, not mixed firmware or half a network.

## Limits

- **J-Link.** Commander runs a fixed script and cannot stop on a wrong chip.
  hwlab reads the id and the flash in one session and writes in the next,
  with the core halted in between,
  which saves the id (for a clone also the whole flash) before it writes. A
  board swapped between the two is noticed only after the write. For a clone
  both images are kept as backups and the error names them.
- **ESP over USB-JTAG.** Backups of earlier versions do not record the MCU
  family. The chip id in their bootloader image decides; without such an
  image the token is enough and the result says that the family is unknown.
- A file copied without its manifest is an ordinary image to `program`.

## Consequences

- A CC23xx restore after a chip erase needs two more flags than before.
  `hwlab target flash restore --help` shows the complete command.
- `espusbjtag`: `allow_other_device` is gone, `confirm_clone` replaces it. Two
  reads that disagree leave no `.mismatch` file behind.
- Backup files have new names. Scripts should take the path from the result.
- New programmers get the restore contract with
  `internal/flashbackup/clonetest`.
- `jn516x-tool` keeps its own files; the plugin reads them as before.
