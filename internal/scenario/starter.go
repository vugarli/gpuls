package scenario

// Starter is what gpulse init writes.
const Starter = `# gpulse scenario. Top-level keys match flag names, and flags override them.

bbox: "49.75,40.35,49.90,40.45"   # minLon,minLat,maxLon,maxLat
sink:                             # one or more
  - file://events.jsonl           # stops if the file exists, unless --force is given
  # - stdout://
  # - {to: "discard://", queue: 100000, when-slow: drop}   # wait (default) or drop

# truth: file://truth.jsonl      # true positions, to compare events with

# seed: 4558                      # same seed, same events; random if not set
# start: "2030-01-01T06:00:00Z"
duration: 4m                      # 0 = until Ctrl+C
tick: 100ms                       # how often devices move
report-every: 1s                  # how often each device sends its position
speedup: 1x                       # 1x is real time, 10x, or max
# ramp-up: 1m                     # start the devices evenly over this time
# workers: 4                      # never changes the output

entities: 100                     # number of devices, named device-0, device-1, ...
mover: random
speed-min: 8                      # m/s
speed-max: 30
turn-every: 5m

noise: {sigma: 4, tau: 30s}       # typical error in metres, and how long it lasts;
                                  # or off, survey, tracker, phone, city

# Use groups instead of entities for a mixed fleet. A group can override
# mover, speed-min, speed-max, turn-every, report-every and noise.
# groups:
#   - {name: taxis, count: 90}
#   - {name: trucks, count: 10, speed-max: 14, report-every: 10s}
`
