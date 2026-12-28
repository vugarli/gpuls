package scenario

// Starter is what gpulse init writes.
const Starter = `# gpulse scenario. Top-level keys match flag names, and flags override them.

bbox: "49.75,40.35,49.90,40.45"   # minLon,minLat,maxLon,maxLat
sink:                             # one or more
  - file://events.jsonl           # stops if the file exists, unless --force is given
  # - stdout://
  # - {to: "discard://", queue: 100000, when-slow: drop}   # wait (default) or drop
  # - {to: "http://localhost:8080/ingest", batch: 500, headers: {X-Key: "${API_KEY}"}}
  # - {to: "mqtt://localhost:1883/fleet/{group}/{id}", qos: 1}
  # - {to: "tile38://localhost:9851/fleet", batch: 500}

# truth: file://truth.jsonl      # true positions, to compare events with

# fault-log: file://faults.jsonl  # one record per fault
# report: report.json            # what the run did, as JSON
# show-faults: true               # list the faults in each event, for debugging

# seed: 4558                      # same seed, same events; random if not set
# start: "2030-01-01T06:00:00Z"
duration: 4m                      # 0 = until Ctrl+C
tick: 100ms                       # how often devices move
report-every: 1s                  # how often each device sends its position
speedup: 1x                       # 1x is real time, 10x, or max
# ramp-up: 1m                     # start the devices evenly over this time
# workers: 4                      # never changes the output

entities: 100                     # number of devices, named device-0, device-1, ...
mover: random                     # straight lines in bbox; or route, or still
speed-min: 8                      # m/s
speed-max: 30
turn-every: 5m

noise: {sigma: 4, tau: 30s}       # typical error in metres, and how long it lasts;
                                  # or off, survey, tracker, phone, city

# Faults are off unless set: random, or any of dropout, fatal, store-forward,
# jump, drift, frozen, skew, duplicate, reorder and null-island.
# faults:
#   dropout: {per-hour: 0.5, duration: 10s..2m}   # by chance, average per device
#   duplicate: {probability: 0.001}               # chance for each report
#   frozen: {at: 1m, duration: 30s, share: 0.3}   # at a fixed time, 30% of devices

# Use groups instead of entities for a mixed fleet. A group can override
# mover, route and its limits, speed-min, speed-max, turn-every, report-every,
# noise and faults.
# groups:
#   - {name: taxis, count: 90}
#   - {name: trucks, count: 10, speed-max: 14, report-every: 10s, mover: route, route: depot}

# Routes for the route mover. Points are lon,lat. At the end: loop, reverse or park.
# routes:
#   depot:
#     end: loop
#     points:
#       - {at: "49.80,40.37", stop: 1m}
#       - {at: "49.86,40.37", speed-limit: 8}   # m/s, up to the next point
#       - {at: "49.86,40.42"}
`
