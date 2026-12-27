# Sensor noise

Covers F3. Noise is the normal error of a healthy receiver, always present when enabled. Abnormal errors are faults, see faults.md. Noise changes only the reported fields, never movement or faults.

## Settings

On by default, with the values in the first line. Set in one of three ways:

```yaml
noise: {sigma: 4, tau: 30s, speed-sigma: 0.2}   # numbers; missing ones use these defaults
noise: phone                                    # a preset
noise: off
```

| Preset | sigma | tau |
| --- | --- | --- |
| `survey` | 0.5 m | 60s |
| `tracker` | 3 m | 30s |
| `phone` | 6 m | 20s |
| `city` | 15 m | 20s |

The presets, and the heading numbers below, are starting guesses, not measurements. The heading numbers are not configurable.

## Model

Each device has one stream for position, one for speed and one for heading.

**Position:** real GPS error does not jump at random: a fix that is 4 m off now is about 4 m off a second later. Gpulse uses a first-order Gauss-Markov process, separately for north and east:

```
a    = exp(-dt / tau)
next = a * previous + sigma * sqrt(1 - a²) * gaussian
```

- `sigma` is the typical error per axis in metres. `tau` is how long an error lasts.
- The first value is drawn from the full spread, so there is no quiet period at the start.
- The error advances every tick, including when no event is sent. Dropouts therefore don't change later values.

**Speed:** a random error with spread `speed-sigma`, in m/s. Results below 0 become 0.

**Heading while moving:** a random error with a spread of `10 / speed` degrees, at most 30. That is 1° at 10 m/s.

**Heading while stopped:** wanders. Every tick it moves by a random step with a spread of 15° for each second of standing (scaled by the square root of the tick), starting from the last true heading. Once the device moves, normal heading noise applies again.

## Acceptance checks

- Over 100,000 samples, error spread and correlation time are within 5% of configured values. Test with a fixed seed, `tau: 10s` and a 1 s tick. With a long `tau`, 100,000 samples are too few for a stable estimate of it.
- With noise and faults off, each event has the same values as its truth record.
- Turning noise on or off leaves the truth output and the fault log byte-identical.
- Speed is never negative, heading is at least 0 and below 360, and latitude and longitude stay valid.
- With noise on, the heading of a stopped device changes; with noise off, it does not.
