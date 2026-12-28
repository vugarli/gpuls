 <p align="center">
<picture>
  <img alt="Tile38" src="./gpuls.svg" width="284">
</picture>
</p>

Gpuls simulates a fleet of moving GPS devices and streams their positions, to test a backend that receives GPS data. Use it to see how the backend copes with imperfect data, and how much load it takes.

- **Repeatable:** the same version, scenario and seed give byte-identical output on the same platform, however many workers run.
- **Realistic:** positions, speeds and headings carry the errors of a real GPS receiver, and the true positions can be written alongside.
- **Faulty on demand:** devices lose signal, jump, freeze, send duplicates and more, and a log lists every fault.
- **Fast:** 100,000 devices reporting once a second keep up with real time on a laptop.

> Movement along real roads is postponed. See [progress](specs/general.md#progress).

## Install

You need Go 1.25 or later.

```sh
git clone https://github.com/vugarli/gpuls.git
cd gpuls
go build -o gpulse ./cmd        # on Windows: go build -o gpulse.exe ./cmd
```

## Quick start

Simulate 100 devices for one minute, as fast as possible, and print the events:

```sh
./gpulse run --bbox 49.75,40.35,49.90,40.45 --sink stdout:// --speedup max --seed 1
```

Or start from a scenario file:

```sh
./gpulse init                       # writes gpulse.yaml, with comments
./gpulse validate -c gpulse.yaml    # checks it without running
./gpulse run -c gpulse.yaml
```

## Output

Each event is one JSON object per line:

```json
{"id":"taxis-17","seq":42,"ts":"2030-01-01T06:00:41.300Z","lat":40.3701234,"lon":49.8372345,"speed":13.42,"heading":271.5}
```

| Field | Meaning |
| --- | --- |
| `id` | Group name and device number |
| `seq` | Report number of the device, from 1 |
| `ts` | Simulated time by the device's clock, UTC |
| `lat`, `lon` | Degrees |
| `speed` | m/s |
| `heading` | Degrees clockwise from north |

With `show-faults`, events hit by a fault end with a list such as `"faults":["jump","skew"]`.

Everything else, such as the settings, progress and the [run report](#run-report), goes to stderr, so the output can be piped.

## Commands

| Command | Does |
| --- | --- |
| `gpulse run` | Runs a simulation |
| `gpulse validate` | Checks the settings without running. Takes the same settings as `run` |
| `gpulse init [file]` | Writes a commented starter scenario, `gpulse.yaml` by default |
| `gpulse verify` | Compares what your backend stored with what was sent, see [Verify](#verify) |

`run` and `init` stop if an output file already exists. `--force` (`-f`) overwrites it.

Ctrl+C stops a run. Events that are already queued get up to 10 seconds to be delivered.

| Exit code | Meaning |
| --- | --- |
| 0 | Success, or stopped with Ctrl+C and nothing was lost |
| 1 | Records failed or were dropped, `verify` found differences, or another error during the run |
| 2 | Invalid settings, or an output file that already exists |

## Settings

Settings come from a YAML file (`-c file`), from flags, or both. Flags have the same names as the top-level keys and override them.

| Key | Default | Meaning |
| --- | --- | --- |
| `bbox` | none | Area for the `random` and `still` movers, which need it: `minLon,minLat,maxLon,maxLat` |
| `sink` | required | Where events go, see [Sinks](#sinks). Repeat the flag, or use a list in the file |
| `truth` | off | Where true positions go, see [Ground truth](#ground-truth) |
| `fault-log` | off | Where fault records go, see [Fault log](#fault-log) |
| `report` | off | File to write the [run report](#run-report) to, as JSON |
| `show-faults` | false | List the faults that hit an event in the event itself, for debugging |
| `entities`, `-n` | 100 | Number of devices, if there are no `groups` |
| `mover` | `random` | How devices move: `random` drives straight lines with random turns, `route` follows a [route](#routes), `still` stays at a random place |
| `speed-min`, `speed-max` | 8, 36 | Each device gets a cruising speed in this range, m/s |
| `turn-every` | 5m | Time between turns of the `random` mover. A multiple of `tick` |
| `route` | none | Name of the route to follow, for the `route` mover |
| `accel-max`, `brake-max` | 2.5, 4 | Most a device on a route speeds up and slows down, m/s² |
| `turn-accel-max` | 3 | Most sideways acceleration in turns, m/s². Lower means slower turns |
| `report-every` | 1s, or `tick` if longer | How often each device reports. A multiple of `tick` |
| `ramp-up` | 0 | Start the devices evenly over this time |
| `seed` | random, printed | Same seed, same events |
| `start` | 2049-06-30T13:30:00Z | Simulated start time |
| `duration` | 1m | Simulated time to run, 0 = until Ctrl+C |
| `tick` | 100ms | Simulated time per step |
| `speedup` | 1x | `1x` is real time, `10x` is ten times faster, `max` is unthrottled |
| `workers`, `-w` | one per CPU | Parallel workers. Never changes the output |
| `groups` | none | File only, see [Device groups](#device-groups) |
| `routes` | none | File only, see [Routes](#routes) |
| `noise` | on | File only, see [Noise](#noise) |
| `faults` | none | File only, see [Faults](#faults) |

`--clean` and `--force` exist only as flags.

A scenario with most of it in use:

```yaml
seed: 4558
start: "2030-01-01T06:00:00Z"
duration: 1h
speedup: 10x
ramp-up: 5m
bbox: "49.75,40.35,49.90,40.45"

groups:
  - name: taxis
    count: 900
    speed-max: 20
  - name: trucks
    count: 100
    mover: route
    route: depot-loop
    speed-max: 14
    report-every: 10s
    noise: tracker

routes:
  depot-loop:
    points:
      - {at: "49.8372,40.3701", stop: 5m}
      - {at: "49.8671,40.4093", speed-limit: 8}
      - {at: "49.8520,40.3900"}

noise: {sigma: 4, tau: 30s}
faults:
  dropout: {per-hour: 0.5, duration: 10s..2m}
  duplicate: {probability: 0.001}
  frozen: {at: 10m, duration: 5m, devices: [taxis-7]}

sink:
  - file://events.jsonl
  - {to: "stdout://", when-slow: drop}
truth: file://truth.jsonl
fault-log: file://faults.jsonl
```

Mistakes are reported all at once, with file and line:

```
demo.yaml:3: speedmax: unknown key
demo.yaml:6: groups[1].speed-max: -3 must be above 0
```

### Device groups

Each group needs a `name` and a `count`. It can override `mover`, `speed-min`, `speed-max`, `turn-every`, `route`, `accel-max`, `brake-max`, `turn-accel-max`, `report-every`, `noise` and `faults`. Resizing one group does not change the events of the others.

### Routes

`routes` maps names to routes. Devices with `mover: route` start at random places along theirs, speed up and brake within their limits, and slow down for turns.

| Setting | Default | Meaning |
| --- | --- | --- |
| `points` | required | At least two different points, in driving order, joined by straight lines |
| `end` | `loop` | After the last point: `loop` drives straight to the first and starts again, `reverse` drives back the same way, `park` stays there |

| Setting of a point | Meaning |
| --- | --- |
| `at` | `lon,lat` |
| `stop` | Time to stand there |
| `speed-limit` | m/s, up to the next point |

To park devices at an exact place, use one point and `end: park`.

### Noise

Noise is on by default. Set it for the whole fleet or per group:

| Value | Meaning |
| --- | --- |
| `off` | Report true values |
| `survey`, `tracker`, `phone`, `city` | Presets, from most to least accurate |
| `{sigma: 4, tau: 30s, speed-sigma: 0.2}` | Typical error in metres per axis, how long an error lasts, and typical speed error in m/s. These are the defaults |

`--clean` turns all noise and faults off everywhere and changes nothing else.

### Faults

Faults are off by default. They change what a device reports or when it is sent, never where it really is. Each fault is a key under `faults`, with one rule or a list of rules:

| Fault | Effect | Settings and defaults |
| --- | --- | --- |
| `dropout` | Reports are lost for a while | `duration: 10s..2m` |
| `fatal` | The device stops for good | |
| `store-forward` | Events are held, then sent in a burst. Above `max-held` the oldest are lost | `duration: 30s..10m`, `max-held: 1000` |
| `jump` | The position is off by one fixed distance | `duration: 1s..5s`, `distance: 50..500` metres |
| `drift` | The position wanders off | `duration: 1m..10m`, `sigma: 30` metres, `tau: 60s` |
| `frozen` | The last fix repeats while time goes on | `duration: 10s..5m` |
| `skew` | The device's clock is off by `offset`, and by `ms-per-minute` more as time passes | `duration: 1m..10m`, `offset: -5s..5s`, `ms-per-minute: 0` |
| `duplicate` | An event is sent again, with the same `seq` | `copies: 1` |
| `reorder` | An event is sent a few reports late | `delay: 2..5` reports |
| `null-island` | The position is 0, 0 | `duration: 1s..10s` |

`a..b` draws a value from that range each time. A single value works too, for example `duration: 30s`.

Each rule also says what starts it:

| Setting | Meaning |
| --- | --- |
| `per-hour` | Average starts per device in a simulated hour. For all faults but `duplicate` and `reorder`. At most 3600, or less with a `tick` above 100ms |
| `probability` | Chance for each report, 0 to 1. For `duplicate` and `reorder` |
| `at` | A fixed time from the start of the run, instead of a likelihood |

A `skew` rule with none of these lasts the whole run.

By default a rule covers the whole fleet. `group: trucks`, `devices: [taxis-7]` and `share: 0.3` (a 30% chance for each device to be affected) limit it. A group's own `faults` replace the top-level ones, so `faults: {}` turns them off for a group.

`faults: random` turns every fault on, with likelihoods drawn from the seed. They are printed at the start, ready to copy into a scenario.

### Fault log

`fault-log` writes one record per fault, when it ends:

```json
{"id":"taxis-7","type":"frozen","first_seq":601,"last_seq":900,"start":"2030-01-01T06:10:00.000Z","detail":{}}
```

`first_seq` and `last_seq` are the reports it covers, and `start` is true simulated time. For `fatal`, both numbers are the first report that was not taken. `detail` depends on the fault:

| Fault | Detail |
| --- | --- |
| `jump` | `distance` in metres, `bearing` in degrees |
| `skew` | `offset_ms` |
| `reorder` | `delay` in reports, and `lost` |
| `store-forward` | `lost`, the number of held events that were never sent |

Held events are lost when the run ends, the device stops, or more than `max-held` are waiting.

### Sinks

| Address | Writes to |
| --- | --- |
| `file://path` | A file, as JSON Lines. The folder must exist |
| `stdout://` | Standard output |
| `http://host/path`, `https://` | An HTTP server, see [HTTP](#http) |
| `mqtt://host:port/topic`, `mqtts://` | An MQTT broker, see [MQTT](#mqtt) |
| `tile38://host:port/key` | A Tile38 collection, see [Tile38](#tile38) |
| `discard://` | Nowhere, to measure speed |

Every sink gets every event, through a queue of its own. In a file, a sink can also have settings, as `{to: address, ...}`:

| Setting | Default | Meaning |
| --- | --- | --- |
| `queue` | 100000 | Most events waiting for the sink |
| `when-slow` | `wait` | When the queue is full, `wait` holds up the whole run, and `drop` discards new events and counts them. `drop` can't be used with `speedup: max` |

`${NAME}` in a sink's address or settings is replaced by that environment variable. Its value is never printed.

### HTTP

Sends `POST` requests with JSON Lines (`application/x-ndjson`), the same lines as in a file:

```yaml
sink:
  to: https://example.test/ingest
  batch: 200
  headers: {Authorization: "Bearer ${TOKEN}"}
```

| Setting | Default | Meaning |
| --- | --- | --- |
| `batch` | 500 | Most events in a request |
| `flush` | 1s | Most time an event waits for its request to fill up |
| `connections` | 8 | Connections to use at once. A device always uses the same one, so its events arrive in order |
| `timeout` | 10s | Time for one attempt |
| `retries` | 3 | How often a request is sent again after a connection error, a timeout, status 429 or 5xx |
| `headers` | none | Extra request headers |

Any 2xx answer counts as delivered. Other statuses fail at once, and the run goes on. A retry after a timeout can deliver events twice.

With `--sink http://...` the defaults apply.

### MQTT

Publishes every event as a message of its own (MQTT 3.1.1). The topic can contain `{group}` and `{id}`:

```yaml
sink:
  to: mqtt://localhost:1883/fleet/{group}/{id}
  connections: 4
  username: gpulse
  password: ${MQTT_PASSWORD}
```

| Setting | Default | Meaning |
| --- | --- | --- |
| `qos` | 1 | With 1 an event counts as delivered once the broker confirms it, with 0 once it is written |
| `connections` | 1 | Connections to use at once. A device always uses the same one |
| `username`, `password` | none | Login. They can also be part of the address |

The port is 1883 by default, and 8883 for `mqtts`. If the connection is lost, gpulse connects again and repeats what the broker has not confirmed, so an event can arrive twice. After 4 attempts in a row without progress, the waiting events count as failed and the run goes on.

One connection carries roughly 30,000 events a second, so use more for large fleets.

### Tile38

Writes each event as the device's current position in a [Tile38](https://tile38.com) collection, to test geofences and position lookups under load. The key can contain `{group}`:

```yaml
sink:
  to: tile38://localhost:9851/fleet-{group}
  password: ${TILE38_PASSWORD}
```

Each event becomes a command like this, where `ts` is Unix time in milliseconds:

```
SET fleet-taxis taxis-17 FIELD speed 13.42 FIELD heading 271.5 FIELD seq 42 FIELD ts 1893477641300 POINT 40.3701234 49.8372345
```

| Setting | Default | Meaning |
| --- | --- | --- |
| `batch` | 500 | Most events sent at once |
| `flush` | `1s` | Longest an event waits for its batch to fill up |
| `connections` | 8 | Connections to use at once. A device always uses the same one |
| `timeout` | `10s` | For one attempt |
| `retries` | 3 | Further attempts after a connection error or timeout, or while Tile38 is still loading its data |
| `password` | none | Login. It can also be part of the address, as `tile38://:password@host/key` |

The port is 9851 by default. An event that Tile38 rejects counts as failed and is not sent again. Tile38 keeps only the last event it got for each device, so `verify` can't be used on it, and `truth` and `fault-log` can't be sent there. `show-faults` has no effect.

Tile38 needs a while to load its data after a restart. The default `retries` cover about 2 seconds, so raise them if a large collection has to survive one. A Tile38 1.39 in Docker on the same 8-thread laptop took about 50,000 events a second.

### Run report

At the end of a run, its results are printed to stderr. `report: report.json` also writes them as JSON, along with the version, seed, flags and a checksum of the scenario file:

```
http://localhost:18080/ingest  sent=1200000  failed=0  dropped=0  retries=0  latency p50=2.559ms p95=9.215ms p99=14.335ms max=23.18ms
reports=1200000  events=1200000  lost-while-held=0
target=100000/s  achieved=100000/s  behind=0.0s  drain=0.0s
```

| Figure | Meaning |
| --- | --- |
| `reports`, `events` | Fixes the devices took, and events that left them. Faults make the difference |
| `lost-while-held` | Events that a fault held and that were never sent |
| `target`, `achieved` | Planned and real rate of generating events. The target is `none` with `speedup: max` |
| `behind` | The longest the run was behind its pace, usually because a sink was slow |
| `drain` | Time the sinks still needed after the last event was generated |

If faults hit, a last line counts them by type. Unless `speedup` is `max`, a progress line appears every 10 seconds.

### Ground truth

`truth` writes where each device really was at every report, before noise and faults. Records look like events, with `"mode":"moving"` or `"mode":"stopped"` at the end. Match them to events by `id` and `seq`. A record without an event was lost to a fault.

Truth files get large. You can also leave `truth` off and get the true positions later, by running the same scenario and seed with `--clean`.

### Verify

Checks that your backend stored every event. Write the events to a file during the run, next to the sink that feeds the backend, then export what the backend stored as JSON Lines. Only `id` and `seq` of each line count, and the order does not matter.

```sh
./gpulse verify --sent events.jsonl --received stored.jsonl
```

```
missing     taxis-7  seq 601-900
missing     taxis-9  seq 14  received 1 of 2
repeated    trucks-3  seq 5  received 2 times instead of 1
sent=54000  received=53700  missing=301  unexpected=0  repeated=1
```

| Problem | Meaning |
| --- | --- |
| `missing` | Received less often than sent |
| `unexpected` | Never sent |
| `repeated` | Received more often than sent |

| Flag | Meaning |
| --- | --- |
| `--dedup` | Expect every event once, however often it was sent. For a backend that removes duplicates |
| `--limit` | Most lines to list for each problem, 100 by default, 0 = all |

The exit code is 0 if nothing is found and 1 otherwise, so it can end a CI test. Events that failed or were dropped during the run are missing too, so check the [run report](#run-report) first.

## Development

```sh
go vet ./...
go test ./...
```

Behaviour is defined in [specs](specs/general.md), and the design is explained in [architecture.md](specs/architecture.md).

## License

[MIT](LICENSE)
