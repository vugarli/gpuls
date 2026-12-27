package sim

import (
	"math"
	"math/rand/v2"
	"time"
)

// pathSource says where a device goes next. It only sees that device and its
// own random stream, and what it returns may be shared.
type pathSource interface {
	// start puts a new device in its place, and may already give it a path.
	start(d *Device, rng *rand.Rand)
	// next returns a path from where the device is now, after it finished the
	// last one. With nil or a path without length it stays for this tick, and
	// is asked again in the next one.
	next(d *Device, rng *rand.Rand) *path
}

// follower drives devices along paths. It moves them exactly, whatever the
// tick: a tick is split wherever the acceleration changes.
type follower struct {
	source       pathSource
	accel, brake float64 // m/s²
	tick         float64 // seconds
}

func newFollower(s pathSource, lim Limits, tick time.Duration) *follower {
	return &follower{source: s, accel: lim.Accel, brake: lim.Brake, tick: tick.Seconds()}
}

func (f *follower) Start(d *Device, rng *rand.Rand) { f.source.start(d, rng) }

func (f *follower) Step(d *Device, rng *rand.Rand, _ int64) {
	left := f.tick
	for left > 0 {
		if d.wait > 0 {
			pause := min(left, d.wait)
			d.wait -= pause
			left -= pause
			continue
		}
		if d.path == nil {
			p := f.source.next(d, rng)
			if p == nil || len(p.legs) == 0 {
				return
			}
			d.path, d.leg, d.along, d.wait = p, 0, 0, p.wait
			continue
		}

		l := &d.path.legs[d.leg]
		d.Heading = l.heading
		arrived := false
		left, arrived = f.drive(d, l, left)
		if !arrived {
			continue
		}
		d.Lat, d.Lon = l.at(l.length)
		d.along, d.wait = 0, l.stop
		if d.leg++; d.leg == len(d.path.legs) {
			d.leg = 0
			if !d.path.closed {
				d.path = nil
			}
		}
	}
	if d.path != nil && d.along > 0 {
		d.Lat, d.Lon = d.path.legs[d.leg].at(d.along)
	}
}

// drive moves the device along l until its acceleration changes, the leg ends,
// or the time is up. It returns the time that is left.
func (f *follower) drive(d *Device, l *leg, left float64) (rest float64, arrived bool) {
	const eps = 1e-6 // metres, well above rounding errors

	v := d.Speed
	top := min(d.cruise, l.limit)
	exit := min(top, l.exit)
	ahead := l.length - d.along
	if ahead <= 0 {
		d.Speed = min(v, exit)
		return left, true
	}
	braking := (v*v - exit*exit) / (2 * f.brake) // distance needed to slow down to exit

	switch {
	case v > exit && ahead-braking <= eps:
		took := 2 * ahead / (v + exit)
		if took <= left {
			d.Speed = exit
			return left - took, true
		}
		slowing := (v - exit) / took // f.brake but for rounding, so that it ends at exit
		d.along += (v - slowing*left/2) * left
		d.Speed = v - slowing*left

	case v < top:
		toTop := (top*top - v*v) / (2 * f.accel)
		toBraking := (f.brake*ahead + (exit*exit-v*v)/2) / (f.accel + f.brake)
		dist := min(toTop, toBraking, ahead)
		end := top
		if dist < toTop {
			end = math.Sqrt(v*v + 2*f.accel*dist)
		}
		took := 2 * dist / (v + end)
		if took > left {
			d.along += (v + f.accel*left/2) * left
			d.Speed = v + f.accel*left
			return 0, false
		}
		d.along += dist
		d.Speed = end
		return left - took, dist == ahead

	default:
		dist := ahead
		if v > exit {
			dist -= braking
		}
		if v*left < dist {
			d.along += v * left
			return 0, false
		}
		d.along += dist
		return left - dist/v, dist == ahead
	}
	return 0, false
}
