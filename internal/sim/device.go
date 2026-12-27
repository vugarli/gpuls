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

	nextTurn int64 // tick, for RandomMover
	move     rand.PCG
}
