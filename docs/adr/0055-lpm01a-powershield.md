# ADR 0055: X-NUCLEO-LPM01A from the manuals, and what they leave open

Status: accepted. Tested with a simulator only; **not yet run on a real board**.

## Context

The ST X-NUCLEO-LPM01A ("PowerShield") supplies a target with 1.8 to 3.3 V and
measures its current. Its firmware has a documented text shell on a USB virtual
COM port. Sources: ST UM2269 Rev 6 (firmware) and UM2243 Rev 2 (board). Nothing
else was used.

## Decision

- **Dynamic mode in the binary format** (UM2269 4.4.2) becomes `PowerBatch`, like
  every other power meter. The static mode gives one averaged value without a
  time base, so it is a call (`measure_static`), not a stream.
- **Time is the sample count.** The timestamps in the stream only check it: where
  the board's clock ran more than 2 ms ahead, samples are missing, and the later
  ones keep their time. Smaller losses are reported, not corrected.
- **The supply** follows the rules of `ppk2`: confirmation, an explicit voltage,
  off after a failure. The voltage is read back before the output goes on, and
  the output after it goes off. Unlike `ppk2`, closing the device also switches
  off what a step switched on, unless `keep_dut_power` is set.
- **The board as a second net.** A capture uses `pwr auto` with `pwrend off`, so
  the board switches the target off itself when an acquisition ends. It also
  ends one whose data nobody reads (5.2.3). That covers a killed plugin, if it
  works as described.
- **Without `supply_mv` the output is pinned** to its present state: by default
  `start` powers the target.
- **Identification before anything else.** The USB id is shared with other STM32
  devices, so the first command is `powershield`, and a wrong answer ends it.
- Bytes outside the documented format end a capture: a stream that is off by one
  byte still gives plausible currents.

## Open, to be settled on a real board

| Question | What the plugin does now |
|---|---|
| USB id. The manuals only name the "STMicroelectronics Virtual COM port" | assumes `0483:5740`, the usual id of ST's virtual COM port |
| Over-current has the same bytes as a normal end (tables 41 and 42) | an end without `stop` fails the capture; `status` is asked for the reason, and both causes are named when it gives none |
| Wording of errors | passed on as text; only "current", "overflow" and "buffer" are interpreted |
| Text form of `volt get` and `pwr get` | several spellings; the raw answer is in `get_output`. A voltage that is not confirmed is an error |
| How `stop` is acknowledged within binary data | a text line of the shell after `stop` is skipped |
| Timestamps every 1000 samples (text), after 99 in the example (table 47) | 1000; another spacing is reported |
| Maximum of the dynamic mode: 10 mA (4.3) or 50 mA (5.1.1, 9.2.2, UM2243) | 50 mA |
| What `htc`, `hrc`, closing the port and a mode change do to a powered target | `hrc` is only sent with the output off |
| Number of values and end of a static acquisition | takes the first value, then sends `stop` |
| Maximum of `trigdelay`: 30 s or 600 s | always 1 ms |

## Consequences

- The simulator was written from the same reading of the manuals. Passing tests
  show that the plugin handles these cases, not that the board behaves so.
- The STM32L562E-DK runs the same firmware with another range (300 nA to 150 mA)
  and no static mode. It is not supported.
