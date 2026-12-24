# ADR 0020: Generic SCPI as an instrument subsystem, with vendor profiles as data

Status: accepted

## Context

Bench oscilloscopes (Rigol, Siglent, Tektronix, and others later) share one
transport and message layer, SCPI over TCP, serial or USBTMC, but differ in
channel naming, waveform transfer and screenshot commands. Writing a driver per
vendor would repeat the transport, framing and safety logic. At the time this
ADR was written no instrument was attached. A DPO2024B was later used for phase
0 command and waveform checks and phase 6 capture validation
(docs/notes/scpi-tektronix-dso20xx.md,
docs/notes/scpi-dpo2024b-results.md).

## Decision

- **Layers.** `internal/scpi` is vendor independent and has no plugin
  dependency: `Transport` (TCP, serial through `uart.Port`, USBTMC device
  file) → `Instrument` (serialised command/query/binary query, IEEE 488.2
  block framing, error queue, `*IDN?`) → `Scope` (channels, timebase, trigger,
  acquire, measure, waveform, screenshot) driven by a `Profile`. The
  `plugins/scpi` plugin only maps these onto the plugin protocol.
- **Two capabilities.** `SCPI` (identify, query, query_binary, command) works
  on any instrument. `Oscilloscope` needs a profile with scope semantics. The
  `generic` profile has none, so an unknown instrument still gets raw SCPI and
  refuses scope calls with `FailedPrecondition`.
- **Profiles are data.** A `Profile` is a table of command templates plus two
  functions (waveform decode, screenshot). `Rigol` (DS1000Z family), `Siglent`
  (SDS1000X-E family) and `Tektronix` (DPO2000B family, DPO2024B) are selected
  from `*IDN?` or forced with the `profile` config key. Adding a vendor means
  adding a profile, not a plugin.
- **Validation varies by profile.** A web search for the command sets returned
  contradictory channel naming (Siglent `C1` versus `CHAN1`), so Rigol and
  Siglent remain unvalidated end to end and are flagged `Validated=false`. The
  Tektronix DPO2000B profile has partial hardware validation: single- and
  multi-channel capture (CH1-CH4; CH1-CH3 at 1.25 Mpoints, CH1-CH4 at 1 Mpoint)
  with trigger none and single, CSV, plot, screenshot and immediate measurements
  on one DPO2024B v1.56. Other DPO2000B models/options and deep memory remain
  unverified; 16-bit sample mode has a zero low byte, while 16-bit averaging
  through SINGULAR_YT gives real sub-LSB resolution (the 8-bit average
  transfer pads the last 20% of the record). Synthetic fake sessions never report a profile
  as validated, even when the real profile has hardware evidence.
- **Safety.** Reads (`query`, `query_binary`, `channels`, `timebase`, `trigger`,
  `trigger_status`, `measure`, `waveform`) are SAFE. Anything that changes the
  instrument (`command`, `configure_channel`, `set_timebase`, `set_trigger`,
  `acquire`) is CONFIRM. `query` accepts only text in which every
  `;`-separated message has a header ending in `?` (quote aware), so a command
  cannot be smuggled through the safe method; `command` refuses queries; both
  reject control characters including newlines. Rejected requests send nothing
  to the instrument. Input impedance is not exposed. Serial ports are never
  probed with `*IDN?` during discovery.
- **Discovery.** `HWLAB_SCPI_HOSTS=name=addr,...` (`tcp://host[:port]`, bare
  `host`, `serial:/dev/x[@baud]`, `usbtmc:/dev/usbtmcN`) plus `/dev/usbtmc*`.
  LAN/VXI-11/mDNS discovery is not implemented.
- **Capture is acquire-and-export, like Saleae, not a stream.** `trigger:
  single` arms the instrument and polls for a trigger (failing on timeout);
  `none` reads whatever the instrument holds. Each channel becomes its own
  analog stream `analog-chN` (one stream per channel, not merged) of
  `AnalogBatch` events (`CH<n>`, volts, sample period from the time axis,
  chunks of at most 50 000 samples) and a `waveform-chN.csv` artifact;
  `screenshot: true` adds an image. Full waveforms are never returned from
  `Invoke`; the `waveform` method returns statistics and a min/max envelope of
  at most 1000 buckets.
- **Honest clocks.** The instrument reports no acquisition timestamp. For
  `single` the event time is the host time the trigger state was first seen
  plus the trace time axis; the stamp is not early, and the late-side bound is
  not claimed because the trigger may have fired between two status polls and
  the instrument's reporting latency was not measured. If the trigger state is
  never observed (a fast sequence already complete at the first poll), the
  anchor falls back to the completion time and the clock source and note say
  so. For `none` the acquisition happened at an unknown earlier time. The
  instrument's time base accuracy was not checked.
- **Synthetic fake.** `HWLAB_SCPI_FAKE=rigol|siglent|tektronix` offers the in-process
  `internal/scpi.Fake` as device `fake-<profile>`. It speaks each profile's
  commands (1 kHz sine, 1200 points, trigger state machine, screenshots, an
  error queue) and is labelled synthetic everywhere. It exists to test the
  pipeline and to record a replay fixture; it proves nothing about real
  instruments, and it was written from the same profile data it tests.

## Consequences

- The same core capture/session abstraction now carries a PPK2 live stream, a
  Saleae export, a packet capture and an oscilloscope acquire-and-export with
  no scope-specific code in the core.
- Rigol and Siglent still need a complete hardware run; their command sets and
  waveform scaling are the likely corrections. The Tektronix profile still
  needs other DPO2000B models/options. Waveforms longer than the screen memory
  (Rigol `RAW` mode with `:RUN`/`:STOP` paging, Siglent `WAV:MAXP`, Tektronix
  deep memory) are not implemented.
- A PicoScope will not use SCPI; it will share the `AnalogCapture` stream and
  CSV/analog-event conventions, not the `Oscilloscope` command layer.

## Since 2026-12

- `SCPI.command` with `check_error: true` fails when the instrument rejects the
  command or its error queue cannot be read, so that an experiment stops before
  it switches an output on with the old setting. Errors that were in the queue
  before are read first (`earlier_errors`) and do not count. hwlab still has no
  power supply model: no limits, no readback, no automatic switch-off.
- `trigger: single` of a capture needs confirmation on a real instrument, and an
  acquisition that did not complete is stopped.
- Names that start with `fake-` are reserved for the synthetic instruments, and a
  name can stand for one instrument only.
- A reply that was given up (timeout, malformed or oversized block) is never taken
  for the answer to a later query. Over TCP and serial the next query first asks
  for `*IDN?` and discards everything up to that answer, since instruments answer
  in order. While the old reply has not ended the query fails and is not sent;
  settings are always sent. USBTMC is cleared by the driver instead.
- A reply ends after 5 minutes at the latest. That is an error, also for a raw
  reply without a length, and the part that arrived is not returned.
- A device that is busy, or is being opened or closed by another call, when it is
  closed is closed when that ends. A later open is not affected.
