# ADR 0050: What a failure, a stop and a crash mean for an experiment

Status: accepted. Changes the failure rule of
[ADR 0014](0014-steps-and-control-devices.md).

## Context

A failed step was a warning and the next one ran: an experiment could erase, fail
to program, and boot the incomplete image, and still end as `complete` with exit
code 0. A stop could cut a flash write after ten seconds, because the steps shared
the cancellation of the event streams. Another call could take a device away from
a running experiment, or power-cycle its USB port. After a disconnect the server
waited for its background jobs while the steps of an experiment kept firing. And
a plugin that crashed while programming was reported as retryable.

## Decision

**Failure.** The first step that fails ends the normal steps. The run is `failed`,
the CLI exits with 1, MCP answers `isError` with the summary in `partial`.
`steps` in the result and in `session.json` lists every step as `ok`, `failed`,
`failed_as_expected` or `skipped`. Three optional step fields change this:

| Field | Meaning |
|---|---|
| `continue_on_error: true` | a failure is a warning, the run goes on |
| `expect_failure: true` | negative test: the step has to fail; success is a failure |
| `always: true` | cleanup: also runs, at once, after a failure or a stop |

**Arguments.** The arguments of a step go through the same checks as `device_invoke`,
`target_op` and the CLI: addresses, declared schema, arguments the method would
ignore. A refusal comes before any device is opened, also for a step with
`expect_failure`.

**Stop.** `capture_stop`, Ctrl-C, a cancelled request, a disconnect, a shutdown and
the watchdog (duration + 10 s) stop the scheduling. The step in progress goes on to
its end or its own limit of 10 minutes; cleanup steps have the same limit. Only
then the captures end and the devices close, since a capture may be what powers
the target. A run that was stopped with steps left is `aborted`; when the watchdog
did it, `failed`. Plugins run in their own process group, so Ctrl-C in a terminal
does not reach them.

**Duration.** A capture must not end while a step runs, since it may be what powers
or holds the target. The core cannot tell which one does, so this holds for every
capture of an experiment with steps: the core, not the plugin, ends it when the
duration has passed and no step runs or is due. After duration + 10 s no further
step starts; the running one has its own limit. `overrun_ns` and a warning in the
result say how much longer the captures ran, and for which step. Captures without
steps are timed by the plugin as before.

**Start.** Cancelling before everything runs undoes the start, and no step runs,
cleanup included. Opening and starting take at most 5 minutes.

**Ownership.** All devices of a run are reserved together before the first is
opened and released after the last is closed. `target_op`, `usb-power-cycle` and a
second run get `BUSY`. `device_invoke` still reaches a device that streams into the
run (a kit reset during a current measurement), but not while a step uses it, and
not a device that only steps use.

**Disconnect.** Pending steps are dropped before the server waits for background
jobs. The CLI cleans up after a failed command as well.

**Unknown outcome.** A dangerous call that got no orderly answer (crash, lost
connection, device gone, cut off) is `UNKNOWN_OUTCOME`: not retryable, with the
advice to read the state back. It never satisfies `expect_failure`.

**Closing.** A control device (a power supply, a probe) that could not be closed, gave
no answer within 15 s, or whose plugin died while it was open fails the run as
`UNKNOWN_OUTCOME`, with the plugin's own text: it may still power or hold the
target. After an earlier failure this is added to the first error, also when the
start is undone. Each control device has its own time limit.

**Core gone.** When the core exits or is killed, every plugin ends its captures and
then closes each device that is still open, all at the same time, so that one that
hangs does not keep another one powered. This takes at most 10 s; then the plugin
exits. The SDK does it for every plugin. What a plugin leaves on at a normal close
stays on here too: a PPK2 supply that was switched on with `set_dut_power`.

## Consequences

- A run that was `complete` with a warning in the log about closing a control device
  is now `failed`.
- Experiments that relied on going on after an error need `continue_on_error` or
  `expect_failure`. The examples were checked against recorded runs.
- A stop can take as long as the longest step.
- With steps, the number of samples is no longer exactly duration x rate: the core
  stops the capture by its own clock.
- A plugin that answers a step only after its limit may still be busy with the
  hardware when the capture ends (`UNKNOWN_OUTCOME`).
