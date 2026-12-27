package sim

import (
	"math"
	"math/rand/v2"
	"time"

	"github.com/vugarli/gpuls/internal/record"
)

// Noise is the error of a healthy receiver, see specs/noise.md.
type Noise struct {
	Sigma      float64       // typical position error per axis, metres
	Tau        time.Duration // how long an error lasts
	SpeedSigma float64       // m/s
}

const (
	headingNoise    = 10.0 // degrees at 1 m/s, less when faster
	maxHeadingNoise = 30.0 // degrees
	headingWander   = 15.0 // degrees after one second of standing
)

// noiseModel holds the per-tick factors of a Noise. A chunk's devices share it.
type noiseModel struct {
	keep, add  float64 // next error = keep*error + add*gaussian
	sigma      float64
	speedSigma float64
	wander     float64 // degrees per tick
}

// noiseState is a device's current error and its noise streams.
type noiseState struct {
	north, east         float64 // metres
	wander              float64 // degrees the heading has wandered while standing
	pos, speed, heading rand.PCG
}

func newNoiseModel(n Noise, tick time.Duration) *noiseModel {
	keep := math.Exp(-tick.Seconds() / n.Tau.Seconds())
	return &noiseModel{
		keep: keep, add: n.Sigma * math.Sqrt(1-keep*keep),
		sigma: n.Sigma, speedSigma: n.SpeedSigma,
		wander: headingWander * math.Sqrt(tick.Seconds()),
	}
}

// init draws the first error from the full spread, so that there is no quiet
// period at the start.
func (m *noiseModel) init(s *noiseState, seed uint64, group string, number int) {
	s.pos = newPCG(seed, group, number, "noise-position")
	s.speed = newPCG(seed, group, number, "noise-speed")
	s.heading = newPCG(seed, group, number, "noise-heading")
	rng := rand.New(&s.pos)
	s.north = m.sigma * rng.NormFloat64()
	s.east = m.sigma * rng.NormFloat64()
}

// advance runs every tick, whether or not the device reports. rng reads from src.
func (m *noiseModel) advance(d *Device, src *stream, rng *rand.Rand) {
	s := &d.noise
	src.PCG = &s.pos
	s.north = m.keep*s.north + m.add*rng.NormFloat64()
	s.east = m.keep*s.east + m.add*rng.NormFloat64()

	if d.Speed > 0 {
		s.wander = 0
		return
	}
	src.PCG = &s.heading
	s.wander += m.wander * rng.NormFloat64()
}

// apply turns the true values in ev into what the receiver reports.
func (m *noiseModel) apply(ev *record.Event, d *Device, src *stream, rng *rand.Rand) {
	s := &d.noise
	offset(ev, s.north, s.east)

	src.PCG = &s.speed
	ev.Speed = max(0, d.Speed+m.speedSigma*rng.NormFloat64())

	if d.Speed > 0 {
		src.PCG = &s.heading
		ev.Heading = wrap360(d.Heading + min(maxHeadingNoise, headingNoise/d.Speed)*rng.NormFloat64())
	} else {
		ev.Heading = wrap360(d.Heading + s.wander)
	}
}

// offset moves a reported position by metres and keeps it on the globe.
func offset(ev *record.Event, north, east float64) {
	ev.Lon += east / (metersPerDegLat * math.Cos(ev.Lat*math.Pi/180))
	if ev.Lon < -180 || ev.Lon > 180 {
		ev.Lon = wrap360(ev.Lon+180) - 180
	}
	ev.Lat = min(90, max(-90, ev.Lat+north/metersPerDegLat))
}
