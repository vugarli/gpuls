# Scenario file and CLI

Covers F1. One YAML file describes a whole run. The same file and seed give the same events.

## Example

```yaml
seed: 4558
start: "2030-01-01T06:00:00Z"
duration: 1h                # 0 = until Ctrl+C
tick: 100ms
report-every: 1s
speedup: 1x                 # 1x, 10x or max
ramp-up: 5m
bbox: "49.75,40.35,49.90,40.45"

groups:
  - name: taxis
    count: 900
    mover: random
    speed-max: 20
  - name: trucks
    count: 100
    mover: route
    route: depot-loop
    speed-max: 14
    accel-max: 1.2
    report-every: 10s

routes:
  depot-loop:
    end: loop
    points:
      - {at: "49.8372,40.3701", stop: 5m}
      - {at: "49.8671,40.4093", speed-limit: 8}
      - {at: "49.8520,40.3900"}

noise: {sigma: 4, tau: 30s}      # see noise.md
faults:                          # see faults.md
  dropout: {per-hour: 0.5, duration: 10s..2m}
  duplicate: {probability: 0.001}

sink:                            # see outputs.md
  - file://out/events.jsonl
  - {to: "https://example.test/ingest", batch: 500, when-slow: drop}
truth: file://out/truth.jsonl
fault-log: file://out/faults.jsonl
```

All coordinates are `lon,lat`. `bbox` is `minLon,minLat,maxLon,maxLat`.

## Keys

| Key | Default | Rule |
| --- | --- | --- |
| `seed` | random, printed | Any integer |
| `start` | 2049-06-30T13:30:00Z | RFC 3339 |
| `duration` | 1m | 0, or at least one tick |
| `tick` | 100ms | Above 0 |
| `report-every` | 1s, or `tick` if that is longer | A multiple of `tick` |
| `ramp-up` | 0 | Shorter than `duration`, unless `duration` is 0 |
| `speedup` | 1x | `Nx` or `max` |
| `workers` | CPU count | Above 0; never changes output |
| `entities` | 100 | At least 1; not allowed together with `groups` |
| `bbox` | none | Needed by the `random` and `still` movers |
| `groups` | one group named `device`, from the flat keys | At least one device in total |
| `routes` | none | Needed by the `route` mover |
| `noise` | on | See [noise.md](noise.md) |
| `faults` | none | See [faults.md](faults.md) |
| `sink` | none | At least one |
| `show-faults` | false | See [outputs.md](outputs.md) |
| `truth` | off | A sink, see [outputs.md](outputs.md#ground-truth) |
| `fault-log` | off | A sink, see [faults.md](faults.md#fault-log) |
| `report` | off | Path of the JSON run report |

Movement keys (`mover`, `speed-min` and so on) are listed in [movement.md](movement.md).

- This extends today's flat config. Flat keys keep working and still match flag names. `groups`, `routes`, `noise`, `faults` and the settings of a sink exist only in the file. `--clean` and `--force` exist only as flags.
- Today: the default start is in the machine's local time zone, so output differs between machines. Coordinates of exactly 0 are rejected; they must be accepted.

## Device groups

- A group has a name, a count, and any movement, noise, fault or `report-every` setting.
- A group setting overrides the top-level setting of the same name. Nothing is merged inside a setting: a group's `faults` replaces the top-level `faults`.
- Names are unique and use letters, digits, `-` and `_`. Device IDs are the group name and a number from 0: `taxis-17`.
- A device's seed comes from the master seed, its group name and its number. Resizing one group therefore does not change the devices in the others.

## Reporting

- `report-every` is how often a device takes a fix and sends it. The device keeps moving every tick in between.
- Each device reports at its own seeded offset, a whole number of ticks within `report-every`. Load is then steady, not one spike per interval.
- The default tick is 100 ms, not today's 1 s. With tick and report interval both 1 s there would be no room for offsets, and all devices would still report together. With 100 ms, a 1 Hz fleet is spread over 10 slots per second.
- A device reports at the same rate while stopped.

### Ramp-up

- With `ramp-up: 5m`, each group starts its devices evenly over the first 5 minutes, in number order.
- A device that has not started does not move, report or get faults.
- This shows at which load a backend starts to fail.

## Validation

- Everything is checked before any event is sent, and all problems are reported at once.
- Each message gives file, line, key, the bad value and what is allowed:
  `demo.yaml:14: groups[0].speed-max: -3 must be above 0`
- Unknown keys are errors, never ignored. A mistyped fault name must not look like an armed fault.
- References are checked too, such as an unknown route name, or a fault rule for an unknown group or device.
- Two outputs may not write to the same file.

Today: unknown keys fail with their name but no line number.

## CLI

| Command | Does |
| --- | --- |
| `gpulse run -c file.yaml` | Runs the scenario |
| `gpulse validate -c file.yaml` | Checks everything, sends nothing |
| `gpulse init [file]` | Writes a commented starter scenario |
| `gpulse verify` | See [outputs.md](outputs.md#verify) |

- A flag replaces the same top-level key in the file. Groups that set that key keep their own value.
- `--sink` replaces the whole `sink` list.
- `--clean` turns off all noise and faults, including those set in groups, and changes nothing else.
- `--force` lets output files be overwritten.

| Exit code | Meaning |
| --- | --- |
| 0 | Success, or stopped with Ctrl+C and nothing failed |
| 1 | Events failed or were dropped, `verify` found differences, or an error during the run |
| 2 | Invalid scenario or flags, or an output file that already exists |

Today every error exits 1.

## Acceptance checks

- An unknown key or out-of-range value fails with the field name and line number.
- A file with three mistakes reports all three.
- The scenario written by `init` passes `validate`.
- The same scenario gives identical bytes with 1 worker and with 8.
- A flag overrides the same key in the file.
- Resizing one group leaves the events of the others unchanged.
- With 10,000 devices at 1 Hz and default settings, each 100 ms slot carries 10% of the events, give or take 1 percentage point.
