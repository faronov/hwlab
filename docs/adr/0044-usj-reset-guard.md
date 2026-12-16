# ADR 0044: Resets of a chip on its own USB-Serial/JTAG

Status: accepted (guard and watchdog unit-tested with fakes; no reset was run
on hardware for this change)

## Context

`espusbjtag` reaches a chip only through that chip's own USB-Serial/JTAG unit
(`303a:1001`): the USB device hwlab talks to is part of the chip it resets.

Incident (ESP32-C5 v1.0, macOS host): hwlab reported that the reset was
armed but not observed. The only reset path with that outcome is
`DebugProbe.reset kind=soc` (RTC watchdog "reset system"): *"the SoC reset was
armed but the device never disappeared within …: reset NOT observed"*.
`esprom` `FlashProgramming.reset` is line-only and journaled; a run reset of
the same C5 earlier that day completed and its console answered afterwards.
After the incident the kernel logged about 2,300 USB errors per second
(`pipe stalled` on EP 0x81, `transaction error` on EP 0x82: the CDC data IN
and CDC notification endpoints of `303a:1001`; the JTAG interface uses
0x02/0x83), the device was never re-enumerated, every USB tool including
uhubctl hung, and likely the whole host with them. Only a physical replug
recovered the port.

Interpretation (inferred, not measured): the reset restarted the chip's USB
controller, losing its address and endpoint state, without removing the D+
pull-up for long enough for the host to see a disconnect, so the host kept
driving a stale enumeration.

The same resets had worked before: SoC reset with re-enumeration on a C6
(Linux) and on this C5 model (macOS), system reset (`ndmreset`) on both
(support matrix). The outcome therefore depends on state hwlab cannot see
(how the firmware configured USB and the PHY, whether the hart was parked in
ROM, the host OS), and one bad outcome costs the host. `esprom` never resets
through the debug module.

Operations that reset through the debug module or the system, before this
change:

| Operation | Mechanism |
|---|---|
| `DebugProbe.reset kind=system` (also the default kind, so `hwlab target reset`) | `dmcontrol.ndmreset` |
| `DebugProbe.reset kind=soc` | RTC watchdog stage 0 "reset system" |
| `FlashProgramming.program` / `restore` with `reset=run` (the default) or `halt` | `kind=system` after the write |
| `DebugProbe.reset kind=hart` (RISC-V `hartreset`, ESP32-S3 `PWRCTL.CoreReset`) | the core only, peripherals keep running |

## Decision

1. **Refuse by default.** `kind=system`, `kind=soc` and `reset=run|halt` after
   program/restore fail with `FailedPrecondition` and the prefix
   `USJ_RESET_REFUSED` unless the call passes `allow_usj_wedge=true`. The
   message explains the wedge and lists the safer restarts (point 3). The
   override is a per-call argument, not a device setting, so it cannot be
   switched on once and forgotten; `allow_reset` and `confirm=reset-soc` are
   still required and checked first. `kind=hart` is not refused. The refusal
   follows the argument, `confirm` and `allow_reset` checks and precedes any
   debug-module access: on an open device a refused system or SoC reset sends
   nothing to the device, malformed reset arguments are refused before a
   device is even leased, and a refused program/restore writes no flash. Every `espusbjtag`
   device is a chip's own USB-Serial/JTAG, so the guard is unconditional in
   that plugin. External probes (`ftdi`, J-Link, CMSIS-DAP) and USB-UART
   bridges are not affected: their USB link does not belong to the target.
2. **Program/restore default to `reset=none`** when the override is absent;
   the result carries `reset_note`, the hart stays halted. Boot the image with
   `esprom` `FlashProgramming.reset mode=run` (below), `DebugProbe.resume`, or
   pass `reset=run allow_usj_wedge=true`. This matches the ESP32-S3 policy
   (ADR 0038), where `reset=none` was already the only choice.
3. **Leaving the ROM loader** stays a line sequence in `esprom`: on a `usj`
   port, `FlashProgramming.reset mode=run` (and `reset=run` after its
   program/restore) is the USB-Serial/JTAG unit's own chip reset requested
   through the CDC DTR/RTS state (TRM table 33.4-4), the mechanism esptool
   uses on these chips. The flasher stub's `RUN_USER_CODE`/`FLASH_END` reboot
   are no-ops (ADR 0041) and the ROM's own `FLASH_END` reboot / `MEM_END`
   jump are not used: their effect on USB-Serial/JTAG is unverified.

   | Method | Evidence |
   |---|---|
   | `esprom` `FlashProgramming.reset mode=run`, entry `usj` (`hwlab target bsl reset`) | REAL_HW: ESP32-S3 (the port re-enumerated, was reopened, the application came back), ESP32-C5 v1.0 on macOS (run resets after program and erase; console answered afterwards), ESP32-S31. ESP32-C3/C6/H2: same TRM table, not run by hwlab |
   | `espusbjtag` `kind=hart` | REAL_HW on the C6; S3 simulator only |
   | `espusbjtag` `kind=system` | REAL_HW on the C6 (Linux, USB stayed up) and the C5 (macOS); refused by default |
   | `espusbjtag` `kind=soc` | REAL_HW on the C6 (Linux) and the C5 (macOS, re-enumerated); wedged the host on the C5 once; refused by default |
   | firmware watchdog / `esp_restart()` | outside hwlab; not evaluated |
   | `usbhub` `power_cycle` / `hwlab target usb-port power-cycle` | ADR 0043: the hub switched the port; whether it removes VBUS was not established |
   | board RESET button (CHIP_PU) or a replug | the manual recovery; a replug is what recovered the wedged C5 |

4. **Transfer watchdog (best effort).** Every `espusbjtag` session wraps its
   USB interface in a guard that counts failed transfers since the device
   last returned data (a successful IN transfer; a successful OUT proves
   nothing about an answer). Disconnects (`ErrDisconnected`), a closed port
   and cancelled calls do not count, because a healthy re-enumeration removes
   the device node within about a second. After 16 failures spanning at least
   2 s the guard closes the interface and fails every later transfer at once.
   The plugin then drops the session and records the device's enumeration
   (bus, address, location/registry id): calls on it and `OpenDevice` fail at
   once with `USB_WEDGED` without touching USB, until the device disappears or
   re-enumerates (replug, hub power cycle) or the plugin restarts. The SoC
   reset's wait loop ends as soon as the guard gives up and reports
   `USB_WEDGED` instead of polling for the rest of its 5-12 s; when the wait
   runs out on a still-listed device whose USB transfers have been failing
   since it last returned data, the device is marked wedged too. That decision
   uses only the guard's state: a cancelled call or a JTAG-level error (busy,
   failed or reserved DMI status) over a healthy link ends as *reset NOT
   observed* and leaves the device usable.

   Serial nodes need no change: the `uart` capture ends at the first read
   error (a zero-length read is reported as a closed port by go.bug.st/serial),
   `SerialTransport.read` returns on the first error, `esprom` reopens a `usj`
   port once and its ROM client is bounded by timeouts. None of them loops on
   errors.

## Consequences

* `hwlab target reset` on an `espusbjtag` device now needs
  `--arg kind=hart`, or `--arg allow_usj_wedge=true` for a system/SoC reset.
  The C6 debug example and the opt-in hardware tests pass the override
  explicitly.
* program/restore no longer boot the new image by default; `hwlab target bsl
  reset --plugin esprom --device usj-<mac>` does, without the debug module.
* The watchdog cannot help when the kernel stops completing requests at all
  (transfers block instead of failing): user space has no handle on that, and
  each transfer is bounded only as long as the kernel honours its timeout. A
  false positive (a device that fails 16 transfers over 2 s while staying
  listed and then recovers by itself) is cleared by a replug or by
  restarting the plugin.
* Unverified on hardware: the watchdog path and the early exit of the SoC
  reset wait (they ran only against fakes and the simulator).
