# Architecture

**Status: confirmed 2026-12-27.** How the engine is built, not what it does: behaviour is in the other specs, and they win if this file disagrees.

| Decision | Choice |
| --- | --- |
| 1. How workers advance time | One tick at a time, see [tradeoffs](#decision-1-how-workers-advance-time) |
| 2. What sink queues carry | Encoded bytes plus device index, one encoder per format, see [tradeoffs](#decision-2-what-sink-queues-carry) |
| 3. What to build first | Bad-data testing, in the order given in [general.md](general.md#order-of-work) |
| 4. More than one machine | Not now |

## Main idea

Devices never affect each other. The fleet is split into **chunks**: runs of neighbouring devices, in device order. Workers simulate chunks in parallel, and the results are joined in chunk order.

Joining in chunk order gives the order the spec requires (emit time, device, sequence number) without sorting the fleet. Which worker ran which chunk doesn't matter, so the worker count can't change the output.

## Diagram

```
 scenario.yaml + flags
        │  parse, validate, resolve groups
        ▼
   Plan (read-only: groups, routes, fault rules, seeds)
        │
        ▼
┌─ TICK LOOP (1 goroutine) ──────────────────────────────────┐
│  wait for wall time → start workers → wait for all → join  │
└───────┬───────────────────────────────────────▲────────────┘
        ▼ chunks, claimed by atomic counter     │ bytes, in chunk order
┌─ WORKERS (1 goroutine per CPU) ───────────────┴────────────┐
│ per device: move → advance noise → report due?             │
│    └ yes: seq++ → truth → add noise → position faults      │
│           → clock skew → delivery faults → encode          │
└────────────────────────────────────────────────────────────┘

 the tick loop puts each tick's joined output into the sink queues:

   events ───┬─▶ [queue] ─▶ file
             ├─▶ [queue] ─▶ HTTP ─▶ 8 connections, by device index
             ├─▶ [queue] ─▶ MQTT
             └─▶ [queue] ─▶ Tile38
   truth ──────▶ [queue] ─▶ file
   fault log ──▶ [queue] ─▶ file
                    │         │
                    │         └─ one goroutine per sink
                    └─ limited size; when full: wait or drop
```

| Goroutines | Count | Owns |
| --- | --- | --- |
| Tick loop | 1 | Virtual time, pacing, joining |
| Workers | CPU count | The chunk being run, and nothing between ticks |
| Sinks | 1 per sink | Its queue, file or client |
| HTTP connections | 8 per HTTP sink | One request in flight, and its retries |

Only one worker touches a chunk at a time, so device state needs no locks.

## Decision 1: how workers advance time

**Chosen: A.** All three options give the same bytes. They differ in when workers have to wait for each other.

### A. One tick at a time (chosen)

```
             tick 1      │ tick 2      │ tick 3
 worker 1  ████████      │ ██████      │ ████████
 worker 2  ██████        │ ████████    │ ██████
                    join ┘        join ┘
```

- **Gain:** the simplest loop. At every join, all devices are at the same virtual time, so Ctrl+C, `duration`, the fault log and the report all stop at one exact tick.
- **Gain:** a tick is made just before it is sent, so nothing waits in memory except in the sink queues.
- **Cost:** workers start and stop on every tick. For a small fleet that takes longer than the simulation itself.
- **Cost:** every tick waits for its slowest chunk. This is harmless now, but a long route search (F7, roads) would delay the whole fleet's tick.

### B. Many ticks per round

```
             ticks 1–50                      │ ticks 51–100
 worker 1  ████████████████████████████████  │ ██████████████
 worker 2  ██████████████████████████████    │ ████████████████
                                        join ┘
```

- **Gain:** far fewer joins, so small fleets run faster at `speedup: max`.
- **Gain:** in real time, output is ready ahead of its send time, so a short pause goes unnoticed. A slow chunk is averaged out over the round.
- **Cost:** each chunk's output must be kept per tick, then joined tick by tick.
- **Cost:** in real time, devices are ahead of what was sent. On Ctrl+C we either send the rest of the round, or throw it away and correct the fault log and counters to match.
- **Cost:** one more number to tune, the round length.

### C. Chunks run freely, a merger joins them

```
 chunk 1  ─ t1 ─ t2 ─ t3 ─ t4 ─▶ [buffer] ─┐
 chunk 2  ─ t1 ─ t2 ─▶           [buffer] ─┼─▶ merger: sends tick t once
 chunk 3  ─ t1 ─ t2 ─ t3 ─▶      [buffer] ─┘   every chunk has finished it
```

- **Gain:** no common stop. A slow chunk holds up the others only when their buffers are full, which suits long route searches best.
- **Cost:** the most complex. It needs limits on how far a chunk may run ahead, its own scheduling, and care to avoid deadlock when a sink is slow.
- **Cost:** has B's Ctrl+C problem, with every chunk at a different tick.
- **Cost:** the merger still waits for the slowest chunk, so average throughput gains little.

### Measured

Throwaway benchmark on the 8-thread laptop: 100 ms tick, 1 Hz reports, unthrottled, simple movement, position noise, JSON encoding, no faults or sinks. One run each, so small differences mean nothing. C was not measured.

| Devices | A, 1 tick | B, 10 ticks | B, 50 ticks |
| --- | --- | --- | --- |
| 100 | 0.73M events/s | 1.41M | 2.32M |
| 10,000 | 2.82M | 3.29M | 3.26M |
| 100,000 | 3.27M | 3.32M | 2.91M |

- The performance target is 0.1M events/s, so A has about 30 times what is needed before faults and sinks.
- B wins clearly only for small fleets. For 100 devices over one virtual hour (360,000 events), that is roughly 0.2 s instead of 0.5 s.
- At 100,000 devices, A needs about 3 ms of each 100 ms tick.

### Why A

**A is enough, and B stays cheap to add.** The chunk function takes a tick range, `run(from, to)`, and A always passes one tick.

If small unthrottled runs turn out too slow, use longer rounds only with `speedup: max`. No wall clock is involved there, so Ctrl+C can simply finish the round, and B's main cost disappears. Real-time runs would stay on A.

C is worth another look only if roads are built and route searches hold up ticks.

## Decision 2: what sink queues carry

**Chosen: A.** The question is where an event is encoded: in the workers before the queue, or in each sink after it.

### A. Encoded bytes, one encoder per format (chosen)

```
 worker: event ─┬─▶ JSON encoder ───▶ bytes ─┬─▶ [queue] ─▶ file    writes the bytes
                │   (once)                   ├─▶ [queue] ─▶ HTTP    copies lines into requests
                │                            └─▶ [queue] ─▶ MQTT    sends one line per message
                └─▶ Tile38 encoder ─▶ bytes ───▶ [queue] ─▶ Tile38  sends commands in batches
                    (only if used)
```

Each sink says which encoder it needs. Workers run each distinct encoder once per event, on the original struct, so nothing is ever decoded.

A queue item is one chunk's output for one tick in one format: the bytes, plus the device index and end position of each event. Sinks with the same format share the item and never change it.

- **Gain:** all JSON sinks send identical bytes, as outputs.md requires, because JSON is encoded only once.
- **Gain:** sinks are simple. They move bytes and know nothing about events.
- **Gain:** encoding runs on all workers, and its cost grows with the number of formats, not sinks.
- **Gain:** items hold no pointers per event, so the garbage collector has little to scan.
- **Cost:** a sink can't see an event's fields, only its device. A sink that needs values while sending, such as to merge events, would have to decode them.
- **Cost:** each extra format adds its own encoding and buffers.
- **Cost:** encoding happens even if the output is thrown away, by `discard://` or by `when-slow: drop`.
- **Cost:** tests that check values must decode lines first.

### B. Structs

```
 worker: event ─┬─▶ [queue] ─▶ file:  encode ─▶ write
                ├─▶ [queue] ─▶ HTTP:  encode ─▶ request
                └─▶ [queue] ─▶ MQTT:  encode ─▶ message
```

- **Gain:** a sink can use an event's values while sending, to filter or merge.
- **Gain:** tests can compare values directly.
- **Gain:** `discard://` and dropped events cost no encoding.
- **Cost:** every sink encodes every event again, on its own single goroutine.
- **Cost:** identical bytes depend on every sink calling the same encoder in the same way.
- **Cost:** each kind of record (event, truth, fault) needs its own typed path to its sink.

### C. Both: the struct and its bytes

- **Gain:** fast for JSON sinks, and sinks can still use the values.
- **Cost:** about 1.5 times the memory of A, and two versions of each event to keep in step. Nothing in the specs uses the structs.

### What each choice affects

| Area | A. Bytes | B. Structs |
| --- | --- | --- |
| Encoding work, 3 JSON sinks | Once per event | 3 times per event |
| Most one file sink can take | About 12M events/s | About 4M events/s |
| A full queue of 100,000 events | About 13 MB | About 6 MB |
| HTTP: same connection per device | From the device index | From the event |
| HTTP: retry | Resends the same request body | The same, once encoded |
| MQTT: `{id}` and `{group}` in the topic | Looked up in the plan by device index | The same |
| `show-faults` | Added by the worker | Added by each sink's encoder |
| Truth and fault log | Same path as events | Own typed path |
| Adding a JSON sink | Send bytes | Encode, then send |
| Adding a non-JSON sink | Write its encoder, which runs in the workers | Write its encoder, which runs in the sink |

The rates are calculated from benchmarks of encoding (174 ns per event) and file writes (84 ns per event). The queue sizes are estimates, from about 130 bytes per event for A and 60 for B. Sinks share items, so several sinks don't multiply the memory.

### Encoding speed

The precision of every field is fixed, so numbers are formatted as scaled integers:

| Encoder | Per event |
| --- | --- |
| `encoding/json` (before) | about 1,090 ns |
| `strconv` | 585 ns |
| Scaled integers | 88 ns |

These prototypes used a ready-made timestamp. The finished encoder also formats the timestamp and takes 174 ns.

This matters more than where encoding happens. The benchmark in decision 1 used `strconv`.

### Why A

**Speed does not decide this.** With the fast encoder, B spends about 2% of one CPU core per sink at the target of 100,000 events/s, and either option can keep up.

A wins because it guarantees identical bytes and keeps every sink simple, and other formats only need an encoder. B is better only for sinks that need an event's values while sending, and none are planned.

Changing from A to B later means changing the queue item and every sink. The simulation, chunks and tick loop would stay the same.

## Decisions 3 and 4

### 3. Bad-data testing first

- **Gain:** each step can be tested by comparing files, with no network.
- **Cost:** load-testing a real backend has to wait for HTTP, step 5 in the order of work.

### 4. One process

- **Gain:** one report and one output order.
- **Cost:** load is limited by one machine and its network. Since devices are independent, running part of the fleet per process can be added later without changing the engine.

## Other choices

- **Chunks:** up to 512 devices, all from one group. Small fleets get smaller chunks, so there is work for every worker.
- **Device state:** stored by value in one slice per chunk, with time as a tick number. Today each device is a separate allocation holding several `time.Time` values.
- **Random streams:** one 16-byte PCG per device and purpose, seeded from master seed, group name, device number and purpose.
- **Faults:** each period rule draws its next start in advance, so an idle rule costs one comparison per tick.
- **Routes:** braking limits are worked out once per route and group, then shared. A long route costs no more per tick than a short one.
- **Queues:** counted in events. With `wait`, a full queue blocks the tick loop: the run falls behind, but its content stays the same. With `drop`, new events are discarded and counted.
- **Buffers:** left to the garbage collector. Reusing them needs reference counts across sinks, so only if profiling shows a need.

## Alternative architectures

| Architecture | Better | Worse |
| --- | --- | --- |
| **Chunks and workers** (proposed) | Ordered without a sort, no locks, few goroutines | Every device is visited every tick, even if it has nothing to report |
| **One goroutine per device** | Simplest device code, familiar Go style | At 100,000 devices: over 200 MB of stacks and 1 million wake-ups a second. Output must be sorted |
| **One stage per step** (move → noise → faults → encode, joined by channels) | Stages are separate and easy to swap | The slowest stage limits speed, and every device crosses several channels per tick. Parallel stages need reordering |
| **Event queue** (a device wakes only when something is due) | Least work when reports are rare, such as one a minute | Movement and noise must jump over many ticks at once, but noise.md requires a step every tick. Harder to test |

The event queue is the only one that could beat the proposal on speed, and only for fleets that report rarely. It needs a change to the noise spec, so I would not start there.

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
| `internal/sink` | Queues, file, stdout, discard, HTTP, MQTT, Tile38 |
| `internal/report` | Counters, latency, run report |
| `internal/verify` | The `verify` command |

## Progress

**Step 1, done 2026-12-27:** chunks, ordered output, the JSON encoder, sink queues and stdout. Tests check that 1 and 8 workers give identical bytes, and that a stalled `drop` sink does not slow the run.

Next is the scenario file, see [general.md](general.md#order-of-work).
