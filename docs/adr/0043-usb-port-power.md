# ADR 0043: USB hub port power (`usbhub`, `usb-power-cycle`)

Status: accepted (first PowerSwitch provider of [ADR 0033](0033-power-switch.md))

## Context

A chip on a USB-Serial/JTAG port that hangs badly enough not to answer the
line-only chip reset (`esprom` `bsl-reset`, ADR 0041) can only be recovered
by removing its supply. Many USB hubs can switch each downstream port's power
(USB 2.0 §11.11, wHubCharacteristics "per-port power switching"); uhubctl is
the widely used tool that sends those hub class requests on Linux and macOS.

Cutting a port's power also cuts every device behind it, and in this lab a
physical device is seen by several plugins at once (an ESP USB-Serial/JTAG
chip is `esprom/usj-…`, `espusbjtag/303a:1001:…` and `uart/cu.usbmodem…`).
A port switch therefore must know which registered devices it affects.

## Decision

**Plugin `usbhub`.** One device per hub that uhubctl lists (id = the hub's
port path, e.g. `1-4.2`), capability `PowerSwitch` (new well-known id):

* `status` (safe): `uhubctl -N` (no device strings are requested), the hub's
  declared switching mode (`ppps`, `ganged`, `nops`), each port's
  power/connect state and the attached USB device(s) from the passive USB
  scan (IORegistry/sysfs).
* `plan` (safe): what `power_cycle` of a port would do and every refusal.
* `power_cycle` (confirm): `uhubctl -l HUB -p N -a off`, wait `off_ms`
  (default 3000, 500..30000), `-a on` (up to 3 attempts; a port that stays
  off, or whose state uhubctl does not report, is a loud error naming the
  recovery command; a caller that gives up only shortens `off_ms`, and the hub
  is not released before the port is on again), then wait up to
  `settle_ms` for the device to come back as a new enumeration (new bus
  address or IORegistry id: macOS keeps the old entry listed while the port
  is off). Without `-e` uhubctl switches the same port of the hub's USB 3
  companion too, which a USB 3 hub needs to drop VBUS. `-f` is never used.
  Needs the dangerous config key `allow_power_cycle=true` and
  `confirm=power-cycle-usb-port`; journaled to
  `$HWLAB_HOME/artifacts/usbhub/journal.jsonl` before and after (refused
  when the journal cannot be written).

`power_cycle` runs only when the core passes `hwlab_core_checked` (set by
`usb-power-cycle` after its checks). The core refuses every caller-supplied
argument named `hwlab_core_*` (invoke, target_op, experiment steps), so a
direct `device_invoke` of `power_cycle` cannot skip the registered-device
checks below.

Refusals (plugin): the hub does not declare `ppps`; the port carries a hub
or more than one USB device; nothing is enumerated on the port (its
identity cannot be checked) unless `allow_disconnected=true`; the device
does not match `expect_usb`/`expect_serial`, or cannot be read while one of
them is given; a device is attached to the same port of the USB 3 companion.

**Core op `usb-power-cycle`** (`target_op`, `hwlab target usb-port
power-cycle`). `device` names any registered device. The core:

1. places every registered device on the USB tree from what its plugin
   reports: `usb_location`/`usb_device`, else a serial-node property
   (`path`, `port`, `companion_cdc_tty`, …) through the passive serial-port
   scan, else a USB serial number that exactly one attached device has;
2. splits the target's port path into hub and port and finds the one
   `PowerSwitch` device whose `usb_hub_location` is that hub;
3. lists every registered device at or below the port and refuses when one
   sits behind it at another path (a hub below the port), when a device
   without a location reports the same vid:pid as the device on the port,
   when one of them is in use by a call of this process, or when a serial
   node of the port (on macOS both `/dev/cu.*` and `/dev/tty.*`, separate
   device nodes) is open in any process (lsof); a missing or failing lsof
   refuses too unless `allow_unchecked_serial_nodes=true`;
4. compares a caller's `expect_usb`/`expect_serial` with the device seen on
   the port (refusing on a mismatch), fills in the seen values when the
   caller gave none, and asks the hub's `plan` with them;
5. with `args.dry_run=true` returns all of that (hub, port, USB device,
   affected devices, open serial nodes, refusals, `switchable`) without
   switching and without confirmation; otherwise it authorizes
   `PowerSwitch.power_cycle` like any dangerous call, holds the hub and every
   affected device busy, runs it and reports which serial nodes came back.

**Rail state.** A hub reports the state of its port switch, not VBUS. Every
result says `rail_state: unverified` (ADR 0033): a hub that declares
per-port switching but does not cut VBUS looks the same. Hubs that were seen to
do that are in a table by vid:pid (`plugins/usbhub/known.go`,
[hardware](../hardware.md#usb-hub-port-power-usbhub)): their `power_cut` and
`rail_state` are `known_not_cut`, and a cycle is refused unless
`reenumerate_only=true` says that a new enumeration is all that is wanted. A
silent "power cycle" that leaves the target running is worse than a refusal.

**Licensing.** uhubctl (GPL-2.0) is run as a separate program; no code is
copied or linked. Its documented status output is parsed.

## Consequences

* A hung USB device can be power-cycled from MCP with a dry run first that
  shows exactly what would lose power.
* A missing uhubctl means no `usbhub` devices and a refusal naming the
  dependency; nothing else changes.
* Devices that cannot be placed on the USB tree are counted in the dry run;
  only those that could be the device on the port refuse the cycle.
* Other processes' sessions on vendor interfaces (JTAG over libusb/IOKit)
  are not visible; only serial nodes are checked.

## Hardware results

macOS host, a USB 2.10 hub declaring `ppps` (the USB 2 half of a USB 3 hub
with its USB 3 companion), an ESP32-C5 devkit on one port: dry run, then
three power cycles; uhubctl reported the port off and on, the device
re-enumerated with a new address about 0.4 s after power on. The chip had
hung before and still did not answer afterwards (no console output, no
SYNC to the USB-Serial/JTAG download sequence right after re-enumeration, no
TAP on its USB JTAG), so whether this hub removes VBUS is not established
([notes](../notes/usbhub-port-power-results.md)).
