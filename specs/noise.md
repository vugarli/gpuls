# Sensor noise

Covers F3. Noise is the normal error of a healthy receiver and is always present when enabled. Faults, in [faults.md](faults.md), are abnormal events added on top.

## Settings

Noise is on by default, with `sigma: 4` and `tau: 30s`. It is set in one of three ways:

```yaml
noise: {sigma: 4, tau: 30s, speed-sigma: 0.2}   # numbers; missing ones use the default
noise: phone                                    # a preset
noise: off
```

| Preset | sigma | tau |
| --- | --- | --- |
| `survey` | 0.5 m | 60s |
| `tracker` | 3 m | 30s |
| `phone` | 6 m | 20s |
| `city` | 15 m | 20s |

These values are starting guesses, not measurements.

## Position

Real GPS error does not jump at random: a fix that is 4 m off now is about 4 m off a second later. Gpulse uses a first-order Gauss-Markov process, separately for north and east:

```
a    = exp(-dt / tau)
next = a * previous + sigma * sqrt(1 - a²) * gaussian
```

- `sigma` is the typical error per axis in metres. `tau` is how long an error lasts.
- The first value is drawn from the full spread, so there is no quiet period at the start.
- The error advances every tick, including when no event is sent. Dropouts therefore don't change later values.

## Speed and heading

- **Speed:** a random error with spread `speed-sigma`, default 0.2 m/s. Results below 0 become 0.
- **Heading while moving:** a random error with a spread of `10 / speed` degrees, at most 30. That is 1° at 10 m/s.
- **Heading while stopped:** wanders. Every tick it moves by a random step with a spread of 15° for each second of standing (scaled by the square root of the tick), starting from the last true heading. Once the device moves, normal heading noise applies again.

The heading numbers are starting guesses and are not configurable.

## Randomness

- Each device has its own stream for position, one for speed and one for heading.
- Turning noise off changes only the reported fields, never movement or faults.

## Acceptance checks

- Over 100,000 samples, error spread and correlation time are within 5% of configured values. Test with a fixed seed, `tau: 10s` and a 1 s tick. With a long `tau`, 100,000 samples are too few for a stable estimate of it.
- With noise and faults off, each event has the same values as its truth record.
- Turning noise on or off leaves the truth output and the fault log byte-identical.
- Speed is never negative, heading is at least 0 and below 360, and latitude and longitude stay valid.
- With noise on, the heading of a stopped device changes; with noise off, it does not.
