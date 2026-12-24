# usbhub: USB port power cycle on real hardware

Host: macOS, uhubctl 2.6.0 (Homebrew). Hub: Realtek-based USB 3 hub
(USB 2.10 half `0bda:5411`, USB 3.20 half `0bda:0411`), both halves
declaring per-port power switching (`ppps`). Target: an ESP32-C5 devkit on
its USB-Serial/JTAG port (`303a:1001`), alone on its hub port. The firmware
on it had hung after boot and did not answer the USB-Serial/JTAG chip reset.

## Dry run

`hwlab target usb-port power-cycle --device esprom/usj-<mac> --arg dry_run=true`
(about 11 s, mostly the device list of all plugins):

* target located by its `usb_location` property; hub and port from it;
* hub device `usbhub/<hub>`: `ppps`, 4 ports, USB 3 companion listed;
* affected registered devices: `esprom/usj-…`, `espusbjtag/303a:1001:…` and
  `uart/cu.usbmodem…`, all at the same port path (`same_usb_device: true`),
  located by `usb_location`, `usb_device` and the serial node respectively;
* one serial node, open by no process; 8 registered devices without a USB
  location (J-Link, fake, Bluetooth serial ports), none with the port
  device's vid:pid;
* `refusals: []`, `switchable: true`.

## Power cycles

Three cycles (`--yes --config allow_power_cycle=true --token
power-cycle-usb-port`, 2-3 s off):

| | first build | after the fixes |
|---|---|---|
| uhubctl port status after off | `0000 off` (seen in a manual run) | `power_off_reported: true` |
| device listed while off | yes (IORegistry entry kept) | yes |
| after on | `0101 power connect`, then enabled | re-enumerated after 382 / 467 ms |
| bus address | changed (26 → 7) | changed |

Two defects found and fixed: uhubctl prints the post-action block as "New
status for hub", which the first parser skipped (so the off was not
reported); and a device present right after power-on was taken as back, while
macOS had only kept the old entry. Re-enumeration now needs a new bus
address or IORegistry id.

## Not established

The chip did not recover: no console output after the cycle, no SYNC to the
USB-Serial/JTAG download sequence sent about 0.4 s after re-enumeration, and
the USB JTAG chain read stuck-low (no TAP). Either the firmware disables the
USB-Serial/JTAG functions immediately after boot, or the hub does not cut
VBUS on this port. The rail was not measured.

## Later: this hub does not cut VBUS

With both halves of the hub off for 20 s (both reported off), the RAM of a target
on the port kept its content. So the port lost its data lines and not its 5 V,
and the cycles above were no cold start. hwlab has this hub in its table now and
refuses a power cycle on it (`rail_state: known_not_cut`).
