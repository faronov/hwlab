# ADR 0049: Which device: ambiguity and identities seen earlier

Status: accepted

## Context

A selector (id, serial or name) that matched several devices silently took the
first one with that serial. Clone probes share serials, so a flash operation
could reach the wrong board.

The serial bootloader plugins (`esprom`, `tibsl`, `jn516x`) cannot identify a
chip without resetting it, so a listing shows what the last operation found.
They published that cached MAC or IEEE address as the serial of the device. When
another board was plugged into the same bridge, the old address selected it, and
nothing compared the two, not even for the one-time programmable MAC of a
JN516x.

## Decision

- A selector that matches more than one device is `AMBIGUOUS_DEVICE` and lists
  the distinct ids. Only the full id `<plugin>/<local id>` takes precedence. Two
  devices under one id are refused as well. Every entry point (`device_invoke`,
  `target_op`, experiments, captures, `usb-power-cycle`) uses the same search.
- `nrf802154` gives dongles that share a serial distinct ids (`<serial>@<tty>`).
- `Device.last_seen` (chip, identity, time, port) replaces the cached properties
  `chip`, `mac`, `ieee`, `identified_utc` and `identified_port`, and the cached
  value is no longer the serial. A last seen port never locates a device.
- A last seen identity finds a device only when nothing current matches, and
  becomes `InvokeRequest.expect_identity`. The plugin reads the identity of the
  connected chip and refuses the call before anything else happens if it is
  another one or cannot be read. A plugin that reports `last_seen` must do this.
  Reading it takes a reset into the ROM loader; a refused board with a wired
  reset line is started again.
- Captures and `usb-power-cycle` have nobody who can compare; they refuse such a
  selector.

## Consequences

- `--device <serial>` of a USB device with several serial ports needs the id of
  the port in the `uart` plugin (`ttyACM0`); it used to take the first one.
- Scripts that read the cached properties from `device_list` read `last_seen`.
- Selecting by id says which port is meant, not which chip. The plugin's own
  checks (backup of the same chip, chip family) apply as before.
