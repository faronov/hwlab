# ADR 0047: The effective configuration is what gets authorised

Status: accepted

## Context

The core asked for confirmation when a configuration contained a key the plugin
had declared dangerous. For the PPK2 these were `supply_mv` and `dut_power`, so
`mode: source` alone, which applies the default 3.3 V and switches the DUT on,
passed without a question. The CLI recognised only the exact spelling `source`
and dropped the requested voltage for the other spellings the plugin accepts.
Only the plugin knows what its configuration does.

A serial port name is not an identity either: after a USB re-enumeration a saved
`port` can belong to another board, and the operation authorised for one device
ran on the other.

## Decision

- New RPC `PrepareConfig(device_id, config)`. It does not touch the device. It
  validates the configuration, resolves defaults and aliases and returns the
  effective configuration together with a list of dangers (key and effect in
  words). The core authorises the declared keys that are present plus these
  dangers, before it opens anything, and opens the device with the returned
  configuration. CLI, experiment files and MCP share this path.
- Plugins implement `pluginsdk.ConfigPreparer`. For the others the SDK answers
  with the declared keys, as before.
- A plugin binary built before this call answers `Unimplemented`. If it declares
  dangerous keys, every configuration needs confirmation: the core cannot know
  what it does.
- PPK2: source mode requires `supply_mv`; a wrong type (`dut_power: "false"`) is
  an error and not ignored. After the power-on every failure switches the supply
  off, over a new connection if the port died, for at most a few seconds. The
  error says "the DUT power was switched off" or "MAY STILL BE ON". The device
  does not report its supply state, so the first means that it took the command.
- `StopCaptureResponse.error` carries what ended a capture early or could not be
  cleaned up; the run is then `failed` and keeps its data.
- A start that the core has given up on is stopped by the SDK, so a failing
  second device cannot leave the first one powered.
- `port` (ppk2, nrf802154) and `path` (uart) may only name a port of the selected
  device. Virtual ports are registered (`HWLAB_UART_EXTRA_PORTS`) and are
  devices of their own.

## Consequences

- Experiments and scripts that relied on the default voltage of source mode, or
  ran it without confirmation, are refused with a message that names the fix.
- The session stores the effective configuration instead of the given one.
