# Road navigation (postponed)

Covers F7. **Not in the current scope.** This file keeps the ideas and the choices already made. What the movement engine must support now is in [movement.md](movement.md#ready-for-roads).

When it is built, devices drive on real roads from OpenStreetMap (OSM).

## Settled

- **Map input:** OSM `.osm.pbf` extracts, filtered by Gpulse. This needs a new dependency to read the format, to be approved when work starts.
- **Demo map:** a small patch of the Baku city centre is bundled, with credit to OpenStreetMap (ODbL licence).

## Behaviour

1. The run loads one road map from a local file. It never downloads during a run.
2. Each device starts at a seeded place on the map, or at a given point moved to the nearest road.
3. It picks a destination, takes a route there, stops for a while, then picks the next.
4. Along the way it follows the rules in [movement.md](movement.md): speed limits, acceleration, slowing for turns.

## Which roads

- Included: motorway to residential and living street, their link roads, and roundabouts. Paths, tracks and service roads are ignored.
- Only the largest area where every place can reach every other is used. Devices therefore never get stuck at the map edge. The number of roads left out is printed.
- Roads without a speed limit get a default for their class:

| Class | Default km/h |
| --- | --- |
| motorway | 110 |
| trunk | 90 |
| primary | 60 |
| secondary | 50 |
| tertiary, unclassified | 40 |
| residential | 30 |
| living street | 10 |

## Still open

These can wait until road work starts.

### Decide RD-3: which driving rules apply?

- [ ] A. One-way roads only
- [ ] B. One-way roads and turn restrictions (rec)
- [ ] C. B, plus access rules by vehicle type, such as no trucks

### Decide RD-4: how does a device choose where to go?

- [ ] A. Random place on the map
- [ ] B. Random place within a trip length, `trip: 2km..10km` (rec): realistic trips, and route cost stays bounded on large maps
- [ ] C. No destination, a random turn at each junction: fastest, but devices wander in circles

### Decide RD-5: what is the best route?

- [ ] A. Fastest by speed limit (rec)
- [ ] B. Shortest distance
- [ ] C. Fastest with a small seeded variation per device, so devices don't all use the same roads

### Decide RD-6: traffic lights and stop signs

- [ ] A. Ignore (rec to start)
- [ ] B. Seeded random wait at each traffic light
- [ ] C. Fixed light cycles shared by all devices, taken from virtual time

## Determinism

- Routes depend only on the map, the scenario and the device's own seed. Equal-cost routes are settled by a fixed rule.
- A slow route search delays virtual time and never changes a position.
- The run report records a checksum of the map file, because another map gives other output.

## Edge cases

- Start point or stop more than 200 m from a road: an error at validation, naming the point.
- A malformed road: an error with its OSM ID. Missing optional tags use defaults.
- An empty map, or one with no usable roads: an error.

## Out of scope

Lane positions, overtaking, incidents, rerouting, live traffic, map downloads during a run, and several maps in one run.

## Acceptance checks

- With noise off, every point lies within 1 m of a road.
- No device drives a one-way road backwards.
- On a small hand-made map, routes match the known best ones.
- A one-hour run leaves no device without a route.
- Loading a city-sized map takes under 5 seconds.
- 10,000 devices run at 1 Hz on a city map without falling behind real time.
- The same seed and map give identical bytes with 1 worker and with 8.
