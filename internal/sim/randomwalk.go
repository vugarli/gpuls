package sim

import (
	"math/rand/v2"
	"time"
)

// RandomMover drives straight lines, with a new random heading every turnEvery ticks.
type RandomMover struct {
	world     World
	tick      time.Duration
	turnEvery int64
}

func (m *RandomMover) Start(d *Device, _ *rand.Rand) { d.Speed = d.cruise }

func (m *RandomMover) Step(d *Device, rng *rand.Rand, tick int64) {
	if tick >= d.nextTurn {
		d.Heading = rng.Float64() * 360
		d.nextTurn = tick + m.turnEvery
	}
	advance(d, m.tick, &m.world)
}

func WalkRandom(turnEvery time.Duration) MoverFactory {
	return func(w World, tick time.Duration) Mover {
		return &RandomMover{world: w, tick: tick, turnEvery: max(1, int64(turnEvery/tick))}
	}
}
