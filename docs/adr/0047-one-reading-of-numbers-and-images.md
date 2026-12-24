# ADR 0047: One reading of numbers and image files

Status: accepted (simulators only; no hardware was run for this change)

## Context

An audit of the programmers found one class of mistake in many places: the
core, the CLI and each plugin read the same argument or file differently, and
the difference was only visible in what had been erased.

- `"0100000"` was checked by the core as decimal 100000 and programmed by the
  plugins, which let Go guess the base, at octal 32768. On the command line
  and in experiment files YAML made the same octal reading before the core saw
  the text.
- `--base`, documented as the load address of a raw `.bin`, was read by one
  plugin. The others looked at `address`, found none and used the start of
  flash.
- Most plugins wrote any file as raw bytes: an ELF, Intel HEX or OTA file
  replaced the firmware and then verified.
- An ESP image may declare an appended SHA-256; a file cut before it was
  accepted. JN516x applications were programmed without checking them against
  their own header, also on the path that cannot take a backup.
- `espusbjtag` sends 24-bit flash addresses. On a flash larger than 16 MiB
  0x1000000 is address 0, for writing, for the backup and for verifying.

## Decision

`internal/progarg` is the only reader. The core, the CLI, the experiment
loader and every programmer use it.

**Numbers.** Decimal, or hex with `0x`. Anything else is refused, in
particular a leading zero that is not `0x`. The core rewrites addresses and
sizes given as text to `0x`-hex before a plugin sees them. In an experiment
file addresses and sizes are checked as they are written, before YAML turns
`0x1_0000` or `008` into a number; any other unquoted integer may not start
with an ambiguous zero.

**Load address.** `address` and `base` are two names of one argument in every
`program` and `verify`: where a raw image goes. Different values are an
error, and so is a name without a value.

**Nothing is ignored.** An argument that says what is touched, or whether
anything is (`dry_run`, an address, a range, `partition`, `mode`, ...), is an
error where it has no effect: when the method does not declare it, when it
belongs to the other interface of a probe (`dry_run` of the CC13xx/CC26xx
side used to erase a CC23xx), an address with Intel HEX, a range with a
whole-flash erase. The core checks this and each programmer checks it again.
`path` and `backup` of a restore are one argument too.

**Images.** The content decides what a file is, not its name. Backends that
take Intel HEX get its segments and leave the gaps alone. ELF, Intel HEX
where it is not supported, S-record, TI-TXT, UF2, DfuSe, Zigbee OTA, GBL, ZIP
and gzip files are refused with their name. A container is recognised by its
structure, not by its first bytes, which any data may have. A file named like
Intel HEX whose content is none is refused as well. `raw=true` takes any file
as it is: whoever writes it says so.

**Family checks before the first erase.** ESP: the appended SHA-256, when
declared, must be there and match. JN516x: the application must match its
header (`raw=true`, or its older name `format=raw`, writes a dump unchecked).
BL702: an image at 0 needs its complete boot header, or `raw=true`.

**What cannot be known is refused.** `espusbjtag` refuses backup and
modification of a flash above 16 MiB, and reads above that address, until
4-byte addressing exists, and modification of a flash whose size it could not
identify. `jn516x` `write_only` and `jn516x-tool flash --no-backup` refuse a
read-protected JN5161/JN5164/JN5168: they share one part id, and the settings that tell them
apart are hidden.

A CAN identifier is hex text, with or without `0x`, as in candump: `123` is
0x123 on the command line too. A bare JSON or YAML number is refused.

## Consequences

- Scripts that relied on octal, `0b`, `_` or on ignored arguments now fail
  before the device is opened, with the reason.
- New programmers get the contract with `internal/progarg/argtest`: a test
  that runs the refusals and one accepted write on their simulator.
- The parsers have fuzz targets (`FuzzParseUint`, `FuzzParseHex`,
  `FuzzDetect`, `FuzzParseImage`, `FuzzImage`).
