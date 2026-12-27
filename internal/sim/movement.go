package sim

import (
	"math"
	"math/rand/v2"
	"time"
)

// Mover moves a device by one tick. All devices of a group share one Mover, so
// it must not change after creation; anything per device belongs in Device.
// rng is the device's movement stream.
type Mover interface {
	Step(d *Device, rng *rand.Rand, tick int64)
}

type MoverFactory func(w World, tick time.Duration) Mover

const metersPerDegLat = 111_000.0

// Takes the heading, speed of the device, and moves it to new position after reflecting
func advance(d *Device, dt time.Duration, w *World) {
	if d.Speed <= 0 {
		return
	}
	dist := d.Speed * dt.Seconds()
	h := d.Heading * math.Pi / 180
	dNorth := dist * math.Cos(h)
	dEast := dist * math.Sin(h)

	d.Lat += dNorth / metersPerDegLat
	d.Lon += dEast / (metersPerDegLat * math.Cos(d.Lat*math.Pi/180))

	w.Reflect(d)
}
