package sim

import (
	"math/rand/v2"
	"time"
)

// StandStill leaves every device at its seeded place in the World.
func StandStill() MoverFactory {
	return func(World, time.Duration) Mover { return stillMover{} }
}

type stillMover struct{}

func (stillMover) Start(d *Device, rng *rand.Rand) { d.Heading = rng.Float64() * 360 }
func (stillMover) Step(*Device, *rand.Rand, int64) {}
