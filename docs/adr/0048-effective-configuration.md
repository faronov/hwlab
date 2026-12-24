# ADR 0048: The effective configuration is what gets authorised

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

- New RPC `PrepareConfig(device_id, config, use)`. It does not touch the device. It
  validates the configuration, resolves defaults and aliases and returns the
  effective configuration together with a list of dangers (key and effect in
  words). The core authorises the declared keys that are present plus these
  dangers, before it opens anything, and opens the device with the returned
  configuration. CLI, experiment files and MCP share this path.
- `use` says whether a capture will start or the device is only controlled by
  calls. A setting without effect in that use is refused: the PPK2 supply
  settings are applied by a capture, so confirming them for a device that never
  captures would confirm something that does not happen.
- Plugins implement `pluginsdk.ConfigPreparer`. For the others the SDK answers
  with the declared keys, as before.
- The plugin protocol version is 2. A core and a plugin of different builds refuse
  each other and say so: an older partner lacks the checks the newer one relies
  on, and guessing what it does is not safe.
- Every capture has a unique id on the wire. The alias of a device is only for
  display; two runs in one server may use the same.
- The stop answer of a capture carries what ended it early, made its start fail or
  could not be cleaned up. The run is then `failed`, keeps its data, and is an
  error result over MCP. The SDK takes it from `Capture.Wait` for every plugin. A
  start that the core gave up on is ended by the SDK, and its outcome is kept
  until the core collects it.
- `port` (ppk2, nrf802154) and `path` (uart) may only name a port of the selected
  device. After a port was opened, and before anything is sent, the plugin lists
  the ports again and checks that the name still belongs to that device. Virtual
  ports are registered (`HWLAB_UART_EXTRA_PORTS`) and are devices of their own.

### PPK2 supply

One record per physical PPK2 (serial number) says what is known about the supply:
off, on or unknown. The device does not report it, so off and on mean that it took
the command. There is one way to switch off, for captures, calls, close and abort:

- It has one deadline (5 s) for everything, reconnects included.
- A connection on which a command was not sent completely is not used again. The
  device is looked up by its serial number, wherever it is connected now.
- While a write hangs nothing is tried: that write may arrive after ours. The
  state is unknown, and the error says "MAY STILL BE ON".
- In the unknown state every open and every call first switches off, and fails if
  that fails.
- A failure after a power-on command is rolled back and reported with the outcome.
  The capture is not started again by itself. An explicit `set_dut_power` that
  fails is treated the same way.
- `keep_dut_power` holds only when the capture ended normally or was stopped by its
  owner, not when its start was given up or cancelled.

Source mode requires a voltage (`supply_mv`, or `voltage_mv`, which is the supply in
source mode and the calibration voltage in ampere mode). A wrong type is an error.

## Consequences

- Experiments and scripts that relied on the default voltage of source mode, or
  ran it without confirmation, are refused with a message that names the fix.
- The core and all plugins have to be built and installed together.
- A capture whose device was lost is `failed` for every plugin, not `complete` with
  less data.
- The session stores the effective configuration instead of the given one.
