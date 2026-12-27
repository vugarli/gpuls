package sim

import (
	"math"
	"math/rand/v2"
)

type World struct {
	MinLat, MaxLat, MinLong, MaxLong float64
}

func (w *World) Contains(lat, long float64) bool {
	return (w.MinLat < lat && lat < w.MaxLat) && (w.MinLong < long && long < w.MaxLong)
}

// Lat Lon
func (w *World) RandomPoint(rng *rand.Rand) (float64, float64) {
	lat := w.MinLat + rng.Float64()*(w.MaxLat-w.MinLat)
	lon := w.MinLong + rng.Float64()*(w.MaxLong-w.MinLong)
	return lat, lon
}

// Reflect bounces a device off the edges of the world until it is inside.
func (w *World) Reflect(e *Device) {
	var turned bool
	if e.Lat, turned = bounce(e.Lat, w.MinLat, w.MaxLat); turned {
		e.Heading = 180 - e.Heading
	}
	if e.Lon, turned = bounce(e.Lon, w.MinLong, w.MaxLong); turned {
		e.Heading = -e.Heading
	}
	e.Heading = wrap360(e.Heading)
}

// bounce folds v back into lo..hi. It also tells whether the direction is
// reversed, which is so after an odd number of bounces.
func bounce(v, lo, hi float64) (float64, bool) {
	if lo <= v && v <= hi {
		return v, false
	}
	once := 2*hi - v
	if v < lo {
		once = 2*lo - v
	}
	if lo <= once && once <= hi {
		return once, true
	}
	// A step longer than the area. The path repeats after going there and back.
	size := hi - lo
	x := math.Mod(v-lo, 2*size)
	if x < 0 {
		x += 2 * size
	}
	if x > size {
		return min(hi, max(lo, hi-(x-size))), true
	}
	return min(hi, max(lo, lo+x)), false
}

func wrap360(h float64) float64 {
	h = math.Mod(h, 360)
	if h < 0 {
		h += 360
	}
	return h
}
