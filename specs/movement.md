# Movement

Covers F2. A mover decides where a device truly is at each tick. Noise and faults are applied later and never affect movement.

## Movers

| Mover | Behaviour | State |
| --- | --- | --- |
| `random` | Straight lines inside `bbox`, with a new random heading every `turn-every`, bouncing off the edges | Exists, needs a fix |
| `route` | Follows a list of waypoints | To build |
| `still` | Stays at a seeded place in `bbox`, to test noise and idle assets | To build |
| `roads` | Drives on a road map | Postponed, see [roads.md](roads.md) |

- `random` needs no map or route, so it is the quickest way to generate load. It keeps a constant speed and turns on the spot. The limits on acceleration and turning apply only to `route`.
- To park a device at an exact place, use a route with one point and `end: park`.

Today: `random` picks one heading at the start and then turns only at the edges. The planned new heading every 5 minutes never happens, because `RandomMover.Step` multiplies two durations, which overflows, and its time comparison is reversed.

## Settings

| Key | Default |
| --- | --- |
| `mover` | `random` |
| `speed-min`, `speed-max` | 8, 36 m/s (as today) |
| `turn-every` | 5m, `random` only |
| `route` | none, `route` only |
| `accel-max` | 2.5 m/s², `route` only |
| `brake-max` | 4 m/s², `route` only |
| `turn-accel-max` | 3 m/s² sideways, `route` only |

## Routes

- A route is a list of points in the scenario file, joined by lines that are straight in longitude and latitude.
- A point can have a `stop` time, and a `speed-limit` in m/s for the stretch that starts there.
- `end` says what happens at the last point:
  - `loop` (default): drive in a straight line to the first point and start again
  - `reverse`: drive the route backwards, then forwards again
  - `park`: stop there for good, and keep reporting
- A route needs at least two points, or one point with `end: park`.
- Devices sharing a route start at seeded places along it, so they don't move as one.
- When driving in reverse, speed limits and stops stay with the same stretch and point.

## Speed

- Each device has a cruising speed drawn from `speed-min..speed-max`. It drives at the lower of that and the speed limit.
- On a route, a device starts from standstill. Speed changes by at most `accel-max` when speeding up and `brake-max` when slowing down.
- It brakes in advance for stops, turns and lower limits, so it is already slow enough when it gets there.
- The sharper the turn, the slower it is taken; `turn-accel-max` sets how much. The position stays exactly on the line, so corners are not rounded. A U-turn is taken from standstill.
- Devices do not affect each other. There is no traffic model.

## Stops

- While stopped, true speed is 0 and true heading keeps its last value. The reported heading can still wander, see [noise.md](noise.md).

## Ready for roads

Roads are postponed, but the movement engine must accept them later without a rewrite. The engine is therefore split in two:

- **Path source:** says where to go next. It returns a path: points, a speed limit for each stretch, and stop times.
- **Path follower:** drives along any path, and owns speed, braking, turns and stops. It does not know where the path came from.

The `route` mover is the follower with a source that repeats the scenario's points. The later `roads` mover is the same follower with a source that searches a road map.

This requires that:

- a source can be asked for a new path at any point in the run, whenever the last one is finished
- a source gets the device's current position and its own seeded stream, and nothing that depends on other devices
- all devices can share large read-only data, such as a map, without copying it
- paths may have thousands of points, some only a metre apart, and driving them costs no more per tick than a short route

Today: the mover is created before its device exists, so it receives no device. That has to change.

## Edge cases

- A route may cross longitude ±180 and takes the shorter way round. A `bbox` may not cross it.
- `random` and `still` reject a `bbox` that touches a pole.
- A device that passes several short segments in one tick handles each of them.
- Two equal points in a row are accepted and skipped.

## Acceptance checks

- Every true position lies within 1 m of the route.
- On routes, speed and acceleration never exceed the configured limits.
- A device reaches each waypoint and stops there for the configured time, to within one tick.
- `random` devices never leave `bbox`, and their heading changes at the configured interval.
- Halving `tick` changes arrival times by less than one tick per stop.
- The follower passes the same checks with a test source that makes up a new path each time it is asked.
