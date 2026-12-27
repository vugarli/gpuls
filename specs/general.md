# Gpulse feature spec

## Goal

Gpulse generates reproducible GPS telemetry for a simulated fleet and sends it to a system under test. The same seed and scenario always produce the same data, so any failure can be replayed. 
It serves two uses: testing how a backend handles bad data, and measuring how much load it takes.

It aims to be a simple, fast alternative to [moveet](https://github.com/ivannovazzi/moveet): one Go binary, no UI or services to run. Driving on real roads comes later.

Target performance: 10,000 devices at 1 Hz on one laptop.
Design headroom: 10x that without redesigning the core.

## Reading these specs

- These specs are sealed as of 2026-12-27. Code follows them; to change behaviour, change the spec first.
- "Today" describes the code as it is now, where it differs from the spec.

| File | Covers | Status |
| --- | --- | --- |
| [scenario.md](scenario.md) | F1, config file, device groups, reporting, CLI | In scope |
| [movement.md](movement.md) | F2, movers, speed, stops | In scope |
| [noise.md](noise.md) | F3, sensor noise | In scope |
| [faults.md](faults.md) | F4, fault injection and fault log | In scope |
| [outputs.md](outputs.md) | F5, F6, F8, F9, event format, sinks, truth, report, verify | In scope |
| [roads.md](roads.md) | F7, road maps and navigation | Postponed |

## Progress

Where the implementation stands. Update this table in the same commit as the code. A feature is **done** only when its acceptance checks pass as automated tests.

**Next up:** waypoint movement (F2).

| Feature | State | Works | Missing |
| --- | --- | --- | --- |
| Engine, see [architecture.md](architecture.md) | Done | Chunks, workers, encoders, sink queues, same bytes for any worker count | |
| F1 Scenario file | Partly | Groups, `report-every`, ramp-up, sink `queue` and `when-slow`, errors with line numbers, `--force`, `--clean`, exit codes | Keys of features below, `${NAME}` (with HTTP) |
| F2 Movement | Partly | `random` | `route`, `still` |
| F3 Noise | Done | Position, speed and heading noise, presets, per group | |
| F4 Faults, fault log | Done | All ten faults, `random`, targets, `fault-log`, `show-faults` | |
| F5 Ground truth | Done | `truth` output, one record per report | |
| F6 Outputs | Partly | File, stdout, discard, `show-faults` | HTTP, MQTT, Tile38 |
| F7 Roads | Postponed | | |
| F8 Run report | Partly | Sent, failed and dropped per sink, and the `faults: random` values, on stderr | `--report`, the other figures, the progress line |
| F9 Verify | Not started | | |

## Invariants and tech decisions

These rules override any feature below. A change that breaks one is a bug.

1. **Determinism:** same master seed, scenario and build on the same platform gives a byte-identical event stream. Going parallel won't break determinism.
2. **Virtual time:** generation never reads the wall clock. Time comes from the scenario’s start time and tick.
3. **Isolated randomness:** each device and each noise or fault source has its own seeded stream. Enabling one fault does not change unrelated values.
4. **Generation is separate from delivery:** network speed, retries and concurrency never change event content.
5. **Stable output:** fixed field order, fixed number precision, events ordered by emit time, then device ID, then sequence number.

Terms:

- **Report:** a moment when a device takes a fix. Each report uses one sequence number, sent or not.
- **Event:** a report as it leaves the device. A fault can turn one report into no event, or into several.
- **Emit time:** the virtual time an event leaves the device. **Fix time** is the timestamp inside it. They differ under clock skew, reorder and store-and-forward.
- **Device order:** by the group's place in the scenario file, then by number in the group. It is not alphabetical.
- Copies made by the Duplicate fault come directly after the original.

| Area | Choice |
| --- | --- |
| Config | YAML scenario files, validated before the run starts |
| Dependencies | Standard library first; ask before adding one. Approved: Eclipse Paho, for MQTT |
| Units | Metres, seconds, m/s, degrees; UTC timestamps |
| Coordinates | `lon,lat` everywhere in the scenario file and CLI |

## Features

Each feature is done only when its acceptance checks pass as automated tests.


### F1. Scenario file

Defines seed, start time, duration, tick, device groups, routes, noise, faults and output. Details: [scenario.md](scenario.md).

- An unknown key or out-of-range value fails with the field name and line number.

### F2. Movement model

Devices follow waypoint routes with speed limits, acceleration, turns and stops. Each event carries device ID, sequence number, timestamp, latitude, longitude, speed and heading. Details: [movement.md](movement.md).

- With noise off, every point lies within 1 m of the route.
- Speed and acceleration never exceed the configured limits.

### F3. Sensor noise

Reported positions differ from true ones by an error that changes smoothly over time, as in a real receiver. Details: [noise.md](noise.md).

- Over 100,000 samples, error spread and correlation time are within 5% of configured values.

### F4. Fault injection

Faults are triggered at a fixed time or by a seeded probability, per device or group. Details: [faults.md](faults.md).
- Every injected fault is recorded in a fault log with device, sequence number and type.

### F5. Ground truth

The run writes true positions and the fault log to outputs separate from the telemetry. Details: [outputs.md](outputs.md#ground-truth).

- Every telemetry event can be matched to its true position by device ID and sequence number.

### F6. Outputs

Sinks: JSON Lines file or stdout first, then HTTP, MQTT and Tile38. Details: [outputs.md](outputs.md).

- A sink failure never changes generated content.

### F7. Road navigation (postponed)

Devices drive along real OpenStreetMap roads. Details: [roads.md](roads.md). The movement engine must be able to take it on later, see "Ready for roads" in [movement.md](movement.md#ready-for-roads).

### F8. Run report

At the end of a run Gpulse reports events sent and failed per sink, achieved rate, delivery latency and faults injected. Details: [outputs.md](outputs.md#run-report).

- For every sink, sent + failed + dropped equals the number of events emitted.

### F9. Verify command

`gpulse verify` compares the events your backend stored with the events the run emitted. This turns bad-data runs into a pass/fail CI test. Details: [outputs.md](outputs.md#verify).

- Comparing a run's own output with itself passes; removing any one event fails and names it.

There is no map view. Use the output file with any map tool.

## Performance checks

Measured with noise and all faults on, on one laptop:

- 100,000 devices at 1 Hz keep up with real time when writing events to a file, with truth off.
- 10,000 devices at 1 Hz keep up with events, truth and fault log all written to files.
- Memory stays flat over a one-hour simulated run.

Today, with the random mover, a 100 ms tick, 1 Hz reports, noise on and no faults, on this 8-thread machine: 2 to 2.5 million events/s to `discard://` with 100,000 devices. The same fleet keeps up with real time when writing to a file (10 seconds, one run).

With `faults: random` as well: about 1.5 million events/s to `discard://` with 100,000 devices. The same fleet keeps up with real time when writing events to a file, and 10,000 devices do with events, truth and fault log in files (20 seconds, one run each). Memory stayed at about 105 MB over one simulated hour with 10,000 devices.

## Compared with moveet

| moveet feature | Gpulse |
| --- | --- |
| Vehicle types with speed and acceleration profiles | Yes, as device groups |
| Multi-stop routes, parking | Yes, F2 |
| Drift, frozen fix, clock skew, duplicates, reorder, teleport, signal loss | Yes, F4 |
| Conditions (a fault on part of a fleet for a while) | Yes, as fault targets and time windows |
| Headless seeded runs for CI | Yes, this is the only mode |
| Battery death | Covered by Fatal Error |
| OSM roads, routing, one-ways, turn restrictions | Postponed, F7 |
| Traffic lights | Postponed with F7 |
| Congestion by time of day | No |
| Queues and car following | No: makes devices depend on each other, which costs speed and simplicity |
| Incidents and rerouting, geofences | No: work for the system under test, or needs live control |
| Jobs and dispatching | No |
| Web UI, REST and WebSocket control | No: live changes would break rule 1 |
| Recording and replay | No: rerunning the seed is the replay |
| Kafka, Redis, GraphQL sinks | No: transform downstream |

## Order of work

1. Output order, event format and stdout sink (rule 5, F6), since every later test compares output.
2. Scenario file with groups and reporting (F1).
3. Ground truth (F5), then noise (F3), then faults and fault log (F4).
4. Waypoint movement (F2).
5. HTTP sink and run report (F6, F8), then `verify` (F9), then MQTT and Tile38.
6. Postponed: roads (F7).
