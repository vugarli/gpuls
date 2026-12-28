# Architecture

**Confirmed 2026-12-27.** How the engine is built, not what it does. Behaviour is in the other specs, and they win if this file disagrees. Rejected options, benchmarks and the reasons for each choice are in [alternatives.md](alternatives.md); read it only to reconsider a decision.

| Decision | Choice |
| --- | --- |
| [1. How workers advance time](#decision-1-how-workers-advance-time) | One tick at a time |
| [2. What sink queues carry](#decision-2-what-sink-queues-carry) | Encoded bytes plus device index, one encoder per format |
| [3. What to build first](#decisions-3-and-4) | Bad-data testing |
| [4. More than one machine](#decisions-3-and-4) | Not now |

## Main idea

Devices never affect each other. The fleet is split into **chunks**: runs of neighbouring devices, in device order. Workers simulate chunks in parallel, and the results are joined in chunk order. This gives the output order of rule 5 without sorting the fleet, and which worker ran which chunk can't change the output.

1. **Plan:** scenario and flags are parsed, validated and resolved into a read-only plan: groups, routes, fault rules, seeds.
2. **Tick loop:** wait for wall time → start workers → wait for all → join their bytes in chunk order → put them into the sink queues.
3. **Worker,** on chunks claimed by atomic counter, per device: move → advance noise → report due? If so: seq++ → truth → add noise → position faults → clock skew → delivery faults → encode.
4. **Queues:** one per sink, limited in size; when full: wait or drop. Every event sink gets all events; truth and the fault log have their own queue and sink.

| Goroutines | Count | Owns |
| --- | --- | --- |
| Tick loop | 1 | Virtual time, pacing, joining |
| Workers | CPU count | The chunk being run, and nothing between ticks |
| Sinks | 1 per sink | Its queue, file or client |
| HTTP connections | 8 per HTTP sink, chosen by device index | One request in flight, and its retries |
| Tile38 connections | 8 per Tile38 sink, chosen by device index | One batch in flight, and its retries |
| MQTT connections | 3 per connection, plus those of Paho | Its events without an answer. Paho's own reconnect is off, because it reports messages as delivered when it sends them again |

Only one worker touches a chunk at a time, so device state needs no locks.

## Decision 1: how workers advance time

**One tick at a time.** All workers join after every tick. The chunk function takes a tick range, `run(from, to)`, and always gets one tick.

- **Gain:** the simplest loop. At every join all devices are at the same virtual time, so Ctrl+C, `duration`, the fault log and the report all stop at one exact tick.
- **Gain:** a tick is made just before it is sent, so nothing waits in memory except in the sink queues.
- **Cost:** workers start and stop on every tick. For a small fleet that takes longer than the simulation itself.
- **Cost:** every tick waits for its slowest chunk. Harmless now, but a long route search (F7) would delay the whole fleet's tick.

## Decision 2: what sink queues carry

**Encoded bytes, one encoder per format.** Each sink says which encoder it needs. Workers run each distinct encoder once per event, on the original struct, so nothing is ever decoded. A queue item is one chunk's output for one tick in one format: the bytes, plus the device index and end position of each event. Sinks with the same format share the item and never change it: the file sink writes the bytes, HTTP copies lines into requests, MQTT sends one line per message. Tile38 has its own encoder, run only if used, and sends commands in batches.

- **Gain:** all JSON sinks send identical bytes, as outputs.md requires, because JSON is encoded only once.
- **Gain:** sinks are simple. They move bytes and know nothing about events.
- **Gain:** encoding runs on all workers, and its cost grows with the number of formats, not sinks.
- **Gain:** items hold no pointers per event, so the garbage collector has little to scan.
- **Cost:** a sink can't see an event's fields, only its device. A sink that needs values while sending, such as to merge events, would have to decode them.
- **Cost:** each extra format adds its own encoding and buffers.
- **Cost:** encoding happens even if the output is thrown away, by `discard://` or by `when-slow: drop`.
- **Cost:** tests that check values must decode lines first.

The precision of every field is fixed, so numbers are formatted as scaled integers. The encoder takes 174 ns per event, timestamp included.

## Decisions 3 and 4

**3. Bad-data testing first,** in the [order of work](general.md#order-of-work).

- **Gain:** each step can be tested by comparing files, with no network.
- **Cost:** load-testing a real backend has to wait for HTTP, step 5.

**4. One process.**

- **Gain:** one report and one output order.
- **Cost:** load is limited by one machine and its network. Since devices are independent, running part of the fleet per process can be added later without changing the engine.

## Other choices

- **Chunks:** up to 512 devices, all from one group. Small fleets get smaller chunks, so there is work for every worker.
- **Device state:** stored by value in one slice per chunk, with time as a tick number.
- **Random streams:** one 16-byte PCG per device and purpose, seeded from master seed, group name, device number and purpose.
- **Faults:** each period rule draws its next start in advance, so an idle rule costs one comparison per tick.
- **Routes:** braking limits are worked out once per route and group, then shared. A long route costs no more per tick than a short one.
- **Queues:** counted in events. With `wait`, a full queue blocks the tick loop. With `drop`, new events are discarded and counted. Events that a sink has taken but not delivered yet still count towards its queue.
- **Buffers:** left to the garbage collector. Reusing them needs reference counts across sinks, so only if profiling shows a need.

## Known limits

- **HTTP defaults:** 8 connections × 500 events carry 100,000 events/s only if the backend answers within 40 ms. Otherwise raise `connections` or `batch`.
- **Store-and-forward:** at the highest `faults: random` rate, 100,000 devices hold about 170 MB of events. This is an estimate, not a measurement.

## Packages

| Package | Job |
| --- | --- |
| `cmd` | Flags and commands |
| `internal/scenario` | Read and validate YAML, build the plan |
| `internal/sim` | Tick loop, workers, chunks, movement, noise, faults |
| `internal/record` | Event, truth and fault records, and their encoding |
| `internal/sink` | Queues, delivery counts, latency, file, stdout, discard, HTTP, MQTT, Tile38 |
| `internal/report` | The run report, as text and JSON |
| `internal/verify` | The `verify` command |
