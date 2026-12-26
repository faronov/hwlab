# MCP frontend

`hwlab mcp --stdio` is a thin MCP frontend over the same service layer
(`internal/app`) the CLI uses. Handlers in `internal/mcp` only decode
arguments, call `app`, and encode results; there is no hardware logic and no
CLI shell-out. Probe/target work goes through plugins (out-of-process gRPC).

```sh
bin/hwlab mcp --stdio                       # live: all discovered plugins
bin/hwlab mcp --stdio --replay SESSION_DIR  # replay only, no hardware
```

```json
{ "mcpServers": { "hwlab": {
  "command": "/path/to/bin/hwlab", "args": ["mcp", "--stdio"],
  "env": { "HWLAB_HOME": "/path/to/hwlab-home",
           "HWLAB_PLUGIN_PATH": "/path/to/bin" } } } }
```

On Linux the user needs access to the USB device nodes (udev rules / group).

## Tools (28)

| Group | Tools |
|---|---|
| Lab | `lab_status`, `plugin_list`, `doctor`, `capability_registry` |
| Devices | `device_list`, `device_invoke`, `target_op`, `job_status` |
| Capture | `capture_start`, `capture_stop`, `capture_status`, `capture_marker`, `experiment_run` |
| Sessions | `session_list`, `session_info`, `timeline_query`, `timeline_nearest`, `timeline_correlate`, `timeline_explain` |
| Analysis | `clock_calibrate`, `waveform_measure`, `usb_analyze`, `modbus_decode`, `power_analyze`, `plot_render` |
| Artifacts | `artifact_list`, `artifact_info`, `artifact_read` |

`capability_registry` returns the supported `target_op` operations, loaded
plugins/capabilities and the error-code table, so a client can discover
behaviour instead of guessing.

## Errors

Failures are tool results with `isError: true` and structured content:

```json
{"ok": false, "error": {"code": "PERMISSION_DENIED", "message": "...", "retryable": false, "hint": "..."}}
```

Protocol-level problems (unknown method, malformed arguments) are JSON-RPC
errors. Codes: `INVALID_ARGUMENT`, `BAD_ADDRESS`, `NOT_FOUND`,
`AMBIGUOUS_DEVICE`, `BUSY`, `DEVICE_GONE`, `TIMEOUT`, `CANCELLED`,
`CONFIRMATION_REQUIRED`, `PERMISSION_DENIED`, `PATH_DENIED`,
`PROTECTED_TARGET`, `UNSUPPORTED`, `UNSUPPORTED_BY_ATTACHED_HW`,
`SWD_NO_ACK`, `SWD_WAIT`, `SWD_FAULT`, `SWD_PROTOCOL`, `TARGET_NOT_HALTED`,
`VERIFY_FAILED`, `PRECONDITION_FAILED`, `UNKNOWN_OUTCOME`, `STEP_FAILED`,
`PLUGIN_CRASHED`, `INTERNAL`. Classification lives in `app.Classify`, shared by
CLI and MCP.

`UNKNOWN_OUTCOME` means that a dangerous call got no answer: the plugin crashed,
the connection or the device was lost, or the call was cut off. The hardware may
be changed in part. It is never retryable: list the devices, read the state back
(`flash-info`, `flash-verify`, the supply) and decide with the user. A plugin
that dies during a safe call is `PLUGIN_CRASHED`; the next call starts it again.

## Selecting a device

`device` takes the full id, the local id, the serial or the name. When it
matches several devices the call fails with `AMBIGUOUS_DEVICE` and lists their
ids; hwlab never picks one. `last_seen` in `device_list` is history: the chip
that an earlier operation found behind this device, when, and the port at that
time. The board may have been replaced since. Its identity (MAC, IEEE address)
is accepted as `device` too, but then the plugin first reads the connected chip
and refuses any other one (`PRECONDITION_FAILED`). Captures and
`usb-power-cycle` cannot check that and need the id
([ADR 0049](adr/0049-device-identity.md)).

## Safety

* Dangerous operations need `confirm: true` (`CONFIRMATION_REQUIRED`
  otherwise) and the plugin's own `allow_*` configuration
  (`PERMISSION_DENIED`), set in `config` (e.g. `"config": {"allow_flash": true}`),
  never in `args`. Flash erase/program additionally need the plugin
  confirmation token; chip erase needs `allow_chip_erase`.
* Addresses are validated as 64-bit values (decimal or `0x` hex strings, or
  numbers); out-of-range input is `INVALID_ARGUMENT`/`BAD_ADDRESS`. A leading
  zero that is not `0x` is refused. `address` and `base` are the same argument
  of `program` and `verify`: the load address of a raw image
  ([ADR 0047](adr/0047-one-reading-of-numbers-and-images.md)).
* File-path arguments (`path`, `dir`, …) are confined under
  `<HWLAB_HOME>/artifacts`; relative paths land in `artifacts/mcp/`.
  Escapes (`..`, absolute outside the root, symlinks) → `PATH_DENIED`; the
  message names the root. Copy a firmware image into the artifacts directory
  before programming it.
* Raw captures and flash images are never returned inline. Use `artifact_*`:
  `artifact_read` is bounded (a 1 MiB request is refused) and confined.
* Flash programming through generic memory-write is refused.
* Request size is bounded; a 3 MiB argument is rejected cleanly.

## Long runs

`experiment_run` waits at most `wait` (default `45s`, `0s` returns at once,
maximum `1h`) so a client's request timeout is not hit. A run that finished by
then is answered with its summary (`state: finished`, `result`). Otherwise the
answer is `state: running` with the `session_id`, and the run continues in the
background: poll `capture_status` with `{"session": "<id>"}`; once `state` is
`finished` the same `result` is included (and `error`/`error_info` for a failed
run). A failed run is an error result (`isError`) of `experiment_run` and
`capture_stop` with the summary in `partial`: `partial.steps` lists what became
of every step ([ADR 0050](adr/0050-experiment-run-semantics.md)). `capture_stop` ends a run early; like every early end (a cancelled request,
server shutdown) it skips the steps that have not started, never interrupts the
step in progress, and runs the cleanup steps (`always: true`). While it waits for
a step, `capture_status` says `stopping` and names the `step`, and `capture_stop`
answers `state: stopping` after 45 s. Only an expired
`wait` detaches the run:
cancelling the `experiment_run` request while it waits aborts the run (steps
that have not started are skipped, a step in progress completes) and
finalizes the partial session. A `capture_start` or `experiment_run` cancelled
while its devices are still starting is undone: no step runs and the devices are
closed. When the client sends a
progress token, a progress notification (elapsed and requested seconds,
samples, events) goes out every 5 s while waiting. Without `session`,
`capture_status` lists every run of this server process without results.

`target_op` and `device_invoke` wait the same way (`wait`, default `45s`,
`0s`..`1h`): a call that finished by then answers as before (`result`, or the
error with any `partial` result). A longer one, such as a full flash backup,
read, program or restore, answers `state: running` with a `job_id` and keeps
going in the background, detached from the request: poll `job_status` with
`{"job": "<id>"}`; once `state` is `finished` the job carries the same `result`
(or `error`/`error_info` and `partial`). The device stays in use by the call
until it ends: another `target_op` or `device_invoke` on the same device in
this server process returns `BUSY` naming the job, and so do `capture_start`
and `experiment_run` when one of their devices (streaming or control) is that
device (plugins keep one session per device, so it is never re-opened under a
running call); other devices, also of the same plugin, are not held. A capture
or experiment holds its devices from the start until they are closed:
`target_op`, `usb-power-cycle` and another run on them return `BUSY`. Only
`device_invoke` still reaches a device that streams into the run (the wstk reset
below, a radio transmission), while no step uses it. Cancelling the
request while it waits cancels the call, as before; there is no cancel once
it runs in the background (an interrupted flash write would be worse than a
finished one). Progress notifications (elapsed seconds) go out every 5 s while
waiting when the client sends a progress token. Without `job`, `job_status`
lists the jobs of this server process without results; the last 64 finished
jobs are kept. Job ids carry a random per-process prefix (`job-<8 hex>-<n>`),
so an id from an earlier server process is `NOT_FOUND`. When the client disconnects, the server drops the pending
steps of all experiments at once, then waits for running jobs
before it exits (they are cancelled on SIGINT/SIGTERM).

Step file arguments of an MCP experiment (`path`, `backup`, …) are confined to
`<HWLAB_HOME>/artifacts` like `device_invoke`'s (relative paths land under
`artifacts/mcp/`), and missing parent directories are created there.

## Session model

`target_op` is one ephemeral device session: open → `pre` calls → op → `post`
calls → close. A device held by a running capture (for example a WSTK AEM
capture, which keeps the kit's J-Link) is refused meanwhile; the wstk plugin's
own `DebugProbe.reset` through `device_invoke` on the server running the
capture is the exception, see
[ADR 0042](adr/0042-wstk-reset-during-aem-capture.md). Halt state persists on the target between calls, but hardware
breakpoints/watchpoints installed by a session are removed when it closes.
For flows that need them armed, use `pre`/`post` (for example
`pre=[set_watchpoint, resume]`, `op=wait-halt`, `post=[clear_watchpoint]`) or
`breakpoint-set` with `run_wait_ms`. `pre` and `post` cannot erase or write
flash: the plugin checks the image, backup and token of the operation only when
it runs, which would be after the erase. A second concurrent open of the same
probe returns `BUSY`; a vanished client releases the probe.
When the close fails, an operation that changed something (a call or a
configuration that needs `confirm`) is an `UNKNOWN_OUTCOME` error with its result
in `partial`: the device may still power or hold the target. An operation that
only read keeps its result and gets an entry in `warnings`.

`target_op` with `op=usb-power-cycle` is the exception that spans two
devices: `device` is the registered device whose USB hub port is cycled and
the hub's `PowerSwitch` device (plugin `usbhub`) does the switching. Run it
with `args.dry_run=true` first (no confirmation; shows hub, port, the USB
device and every registered device on the port, open serial nodes and the
refusals); the switch itself needs `confirm=true`,
`config.allow_power_cycle=true` and `args.confirm=power-cycle-usb-port`, and
holds every affected device busy while it runs. `PowerSwitch.power_cycle`
cannot be called through `device_invoke` (it needs an argument only the
core sets)
([ADR 0043](adr/0043-usb-port-power.md)).

## Replay

`--replay SESSION_DIR` serves a recorded session read-only: timeline and
analysis tools work, `experiment_run` with `plugin: replay` re-emits recorded
`invoke` events. The installed plugins are not loaded: live captures,
`device_invoke` and `target_op` on hardware fail with `NOT_FOUND`. Fixtures:
`testdata/real-stlink-stm32-flash/`.

## Known behaviour

* The Go MCP SDK ends the stdio session on a non-JSON line instead of
  replying `-32700`; the process exits cleanly and a new session works.
* There is no `hwlab artifact` CLI command; artifact tools are MCP-only.

## Tests

* `go test ./internal/mcp` — real-process protocol tests (spawns the built
  `hwlab mcp --stdio` over stdio): schema, structured errors, malformed input,
  restarts, concurrent clients, replay.
* `go test ./internal/app` — validation, classification, confinement.
* Hardware (`-tags hardware`, opt-in `HWLAB_MCP_HW=1`; unplug test also
  `HWLAB_MCP_UNPLUG=1`): see `internal/mcp/hardware_test.go`. Results:
  [phase23](notes/phase23-mcp-results.md).
