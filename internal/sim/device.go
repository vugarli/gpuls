package sim

import "math/rand/v2"

// Device is one simulated vehicle. Devices are stored by value in chunks and
// only the worker that runs the chunk touches them.
type Device struct {
	ID       string
	Lat, Lon float64
	Speed    float64 // m/s
	Heading  float64 // degrees clockwise from north
	Seq      uint64

	cruise float64 // m/s, the speed it drives at if nothing limits it

	start      int64 // tick the device appears at, for ramp-up
	nextReport int64 // tick
	nextTurn   int64 // tick, for RandomMover
	move       rand.PCG

	// for follower
	path  *path   // nil if there is none to follow
	leg   int     // current one of path
	along float64 // metres driven of it
	wait  float64 // seconds left of a stop

	noise  noiseState
	faults *faultState // nil if no rule applies
}
