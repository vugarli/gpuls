# Gpulse

Gpulse simulates a fleet of moving GPS devices and streams their positions, to test a backend that receives GPS data. Use it to see how the backend copes with imperfect data, and how much load it takes.

- **Repeatable:** the same version, scenario and seed give byte-identical output on the same platform, however many workers run.
- **Realistic:** positions, speeds and headings carry the errors of a real GPS receiver, and the true positions can be written alongside.
- **Fast:** 100,000 devices reporting once a second keep up with real time on a laptop.

> **In development.** Fault injection (signal loss, duplicates, jumps and more), waypoint routes, HTTP, MQTT and Tile38 output, and a `verify` command are planned. See [progress](specs/general.md#progress).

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
| `ts` | Simulated time, UTC |
| `lat`, `lon` | Degrees |
| `speed` | m/s |
| `heading` | Degrees clockwise from north |

Everything else, such as the settings and the final counts, goes to stderr, so the output can be piped.

## Commands

| Command | Does |
| --- | --- |
| `gpulse run` | Runs a simulation |
| `gpulse validate` | Checks the settings without running. Takes the same settings as `run` |
| `gpulse init [file]` | Writes a commented starter scenario, `gpulse.yaml` by default |

`run` and `init` stop if an output file already exists. `--force` (`-f`) overwrites it.

Ctrl+C stops a run. Events that are already queued get up to 10 seconds to be delivered.

| Exit code | Meaning |
| --- | --- |
| 0 | Success, or stopped with Ctrl+C and nothing was lost |
| 1 | Records failed or were dropped, or another error during the run |
| 2 | Invalid settings, or an output file that already exists |

## Settings

Settings come from a YAML file (`-c file`), from flags, or both. Flags have the same names as the top-level keys and override them.

| Key | Default | Meaning |
| --- | --- | --- |
| `bbox` | required | Area to drive in, `minLon,minLat,maxLon,maxLat` |
| `sink` | required | Where events go, see [Sinks](#sinks). Repeat the flag, or use a list in the file |
| `truth` | off | Where true positions go, see [Ground truth](#ground-truth) |
| `entities`, `-n` | 100 | Number of devices, if there are no `groups` |
| `mover` | `random` | How devices move. Only `random` for now: straight lines with random turns |
| `speed-min`, `speed-max` | 8, 36 | Each device gets a constant speed in this range, m/s |
| `turn-every` | 5m | Time between turns |
| `report-every` | 1s, or `tick` if longer | How often each device reports. A multiple of `tick` |
| `ramp-up` | 0 | Start the devices evenly over this time |
| `seed` | random, printed | Same seed, same events |
| `start` | 2049-06-30T13:30:00Z | Simulated start time |
| `duration` | 1m | Simulated time to run, 0 = until Ctrl+C |
| `tick` | 100ms | Simulated time per step |
| `speedup` | 1x | `1x` is real time, `10x` is ten times faster, `max` is unthrottled |
| `workers`, `-w` | one per CPU | Parallel workers. Never changes the output |
| `groups` | none | File only, see [Device groups](#device-groups) |
| `noise` | on | File only, see [Noise](#noise) |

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
    speed-max: 14
    report-every: 10s
    noise: tracker

noise: {sigma: 4, tau: 30s}

sink:
  - file://events.jsonl
  - {to: "stdout://", when-slow: drop}
truth: file://truth.jsonl
```

Mistakes are reported all at once, with file and line:

```
demo.yaml:3: speedmax: unknown key
demo.yaml:6: groups[1].speed-max: -3 must be above 0
```

### Device groups

Each group needs a `name` and a `count`. It can override `mover`, `speed-min`, `speed-max`, `turn-every`, `report-every` and `noise`. Resizing one group does not change the events of the others.

### Noise

Noise is on by default. Set it for the whole fleet or per group:

| Value | Meaning |
| --- | --- |
| `off` | Report true values |
| `survey`, `tracker`, `phone`, `city` | Presets, from most to least accurate |
| `{sigma: 4, tau: 30s, speed-sigma: 0.2}` | Typical error in metres per axis, how long an error lasts, and typical speed error in m/s. These are the defaults |

`--clean` turns noise off everywhere and changes nothing else.

### Sinks

| Address | Writes to |
| --- | --- |
| `file://path` | A file, as JSON Lines. The folder must exist |
| `stdout://` | Standard output |
| `discard://` | Nowhere, to measure speed |

Every sink gets every event, through a queue of its own. In a file, a sink can also have settings, as `{to: address, ...}`:

| Setting | Default | Meaning |
| --- | --- | --- |
| `queue` | 100000 | Most events waiting for the sink |
| `when-slow` | `wait` | When the queue is full, `wait` holds up the whole run, and `drop` discards new events and counts them. `drop` can't be used with `speedup: max` |

### Ground truth

`truth` writes where each device really was at every report, before noise. Records look like events, with `"mode":"moving"` or `"mode":"stopped"` at the end. Match them to events by `id` and `seq`.

Truth files get large. You can also leave `truth` off and get the true positions later, by running the same scenario and seed with `--clean`.

## Development

```sh
go vet ./...
go test ./...
```

Behaviour is defined in [specs](specs/general.md), and the design is explained in [architecture.md](specs/architecture.md).

## License

[MIT](LICENSE)
