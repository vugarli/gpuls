# Gpulse feature spec

## Goal

Gpulse generates reproducible GPS telemetry for a simulated fleet and sends it to a system under test. The same seed and scenario always produce the same data, so any failure can be replayed. Two uses: testing how a backend handles bad data, and measuring how much load it takes.

It aims to be a simple, fast alternative to [moveet](https://github.com/ivannovazzi/moveet): one Go binary, no UI or services to run. There is no map view; use the output file with any map tool.

Target: 10,000 devices at 1 Hz on one laptop. Design headroom: 10x that without redesigning the core.

## Reading these specs

- Sealed as of 2026-12-27. Code follows them; to change behaviour, change the spec first.
- "Today" describes the code as it is now, where it differs from the spec.
- Each fact is stated once. This file holds the rules and terms that all other files use; the table below says which file covers what.

## Progress

Update this table in the same commit as the code. A feature is **done** only when the acceptance checks in its file pass as automated tests.

**Next up:** nothing. Only roads (F7) are left, and they are postponed.

| Feature | File | State | Works | Missing |
| --- | --- | --- | --- | --- |
| Engine | [architecture.md](architecture.md) | Done | Chunks, workers, encoders, sink queues, same bytes for any worker count | |
| F1 Scenario file, groups, reporting, CLI | [scenario.md](scenario.md) | Done | Groups, routes, `report-every`, ramp-up, sink `queue` and `when-slow`, errors with line numbers, `--force`, `--clean`, `${NAME}`, exit codes | |
| F2 Movement | [movement.md](movement.md) | Done | `random`, `route`, `still`, path follower ready for roads | |
| F3 Sensor noise | [noise.md](noise.md) | Done | Position, speed and heading noise, presets, per group | |
| F4 Faults, fault log | [faults.md](faults.md) | Done | All ten faults, `random`, targets, `fault-log`, `show-faults` | |
| F5 Ground truth | [outputs.md](outputs.md#ground-truth) | Done | `truth` output, one record per report | |
| F6 Event format, sinks | [outputs.md](outputs.md) | Done | File, stdout, discard, HTTP, MQTT, Tile38, `show-faults` | |
| F7 Roads | [roads.md](roads.md) | Postponed | | |
| F8 Run report | [outputs.md](outputs.md#run-report) | Done | Report on stderr and with `--report`, progress line | |
| F9 Verify | [outputs.md](outputs.md#verify) | Done | `gpulse verify`, `--dedup`, `--limit` | |

## Order of work

1. Output order, event format and stdout sink (rule 5, F6), since every later test compares output.
2. Scenario file with groups and reporting (F1).
3. Ground truth (F5), then noise (F3), then faults and fault log (F4).
4. Waypoint movement (F2).
5. HTTP sink and run report (F6, F8), then `verify` (F9), then MQTT, then Tile38.
6. Postponed: roads (F7).

## Rules

These override any feature. A change that breaks one is a bug.

1. **Determinism:** same master seed, scenario and build on the same platform gives a byte-identical event stream, also when run in parallel.
2. **Virtual time:** generation never reads the wall clock. Time comes from the scenario's start time and tick.
3. **Isolated randomness:** each device and each noise or fault source has its own seeded stream. Enabling one fault does not change unrelated values.
4. **Generation is separate from delivery:** network speed, retries, concurrency and sink failures never change event content.
5. **Stable output:** fixed field order, fixed number precision, events ordered by emit time, then device, then sequence number.

## Terms

- **Report:** a moment when a device takes a fix. Each uses one sequence number, sent or not, so a backend can see the gap.
- **Event:** a report as it leaves the device. A fault can turn one report into no event, or into several.
- **Emit time:** the virtual time an event leaves the device. **Fix time** is the timestamp inside it. They differ under clock skew, reorder and store-and-forward.
- **Device order:** by the group's place in the scenario file, then by number in the group. Not alphabetical.

## Conventions

- Config: YAML scenario files, validated before the run starts.
- Dependencies: standard library first; ask before adding one. Approved: Eclipse Paho, for MQTT.
- Units: metres, seconds, m/s, degrees; UTC timestamps.
- Coordinates: `lon,lat` everywhere in the scenario file and CLI.

## Performance checks

Measured with noise and all faults on, on one laptop:

- 100,000 devices at 1 Hz keep up with real time when writing events to a file, with truth off.
- 10,000 devices at 1 Hz keep up with events, truth and fault log all written to files.
- Memory stays flat over a one-hour simulated run.

Today, with the random mover, 100 ms tick, 1 Hz reports and noise on, on this 8-thread machine:

| Measured | No faults | `faults: random` |
| --- | --- | --- |
| 100,000 devices to `discard://` | 2 to 2.5M events/s | about 1.5M events/s |
| 100,000 devices, events to a file | Keeps up (10 s, one run) | Keeps up (20 s, one run) |
| 100,000 devices over HTTP to a server on the same machine | Keeps up (12 s, one run) | |
| 10,000 devices, events, truth and fault log to files | | Keeps up (20 s, one run) |
| Memory, 10,000 devices, one simulated hour | | Stayed at about 105 MB |

## Compared with moveet

| moveet feature | Gpulse |
| --- | --- |
| Vehicle types with speed and acceleration profiles | Yes, as device groups |
| Multi-stop routes, parking | Yes, F2 |
| Drift, frozen fix, clock skew, duplicates, reorder, teleport, signal loss | Yes, F4 |
| Conditions (a fault on part of a fleet for a while) | Yes, as fault targets and time windows |
| Headless seeded runs for CI | Yes, the only mode |
| Battery death | Covered by Fatal Error |
| OSM roads, routing, one-ways, turn restrictions, traffic lights | Postponed, F7 |
| Congestion by time of day; jobs and dispatching | No |
| Queues and car following | No: makes devices depend on each other, which costs speed and simplicity |
| Incidents and rerouting, geofences | No: work for the system under test, or needs live control |
| Web UI, REST and WebSocket control | No: live changes would break rule 1 |
| Recording and replay | No: rerunning the seed is the replay |
| Kafka, Redis, GraphQL sinks | No: transform downstream |
