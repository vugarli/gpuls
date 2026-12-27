package sim

import (
	"math"
)

const (
	maxLegLat = 0.1 // degrees, see newPath
	cornerCut = 4.0 // metres, see turnSpeed
	crawl     = 0.1 // m/s; a slower turn is taken from standstill
)

// path is a line to drive along. It does not change, so devices can share it.
type path struct {
	legs   []leg
	closed bool    // the end is the start, and the device keeps going round
	wait   float64 // seconds to stop at the start of a path that is not closed
}

// leg is a stretch with one heading and speed limit.
type leg struct {
	lat, lon   float64 // start
	dLat, dLon float64
	length     float64 // metres
	heading    float64
	limit      float64 // m/s
	exit       float64 // highest speed at the end that leaves room to brake for all that follows
	stop       float64 // seconds to stand at the end
}

func (l *leg) at(along float64) (lat, lon float64) {
	f := along / l.length
	lon = l.lon + l.dLon*f
	if lon < -180 || lon > 180 {
		lon = wrap360(lon+180) - 180
	}
	return l.lat + l.dLat*f, lon
}

// newPath works out the limits ahead of every leg once, so that following the
// path never has to look further than the current leg. A path that is not
// closed ends at standstill.
func newPath(points []Waypoint, closed bool, lim Limits) *path {
	points = distinct(points)
	if closed {
		// The last point can be the first one again.
		for n := len(points) - 1; n > 0 && same(points[n], points[0]); n-- {
			points[0].Stop += points[n].Stop
			points = points[:n]
		}
	}
	p := &path{closed: closed}
	if !closed && len(points) > 0 {
		p.wait = points[0].Stop.Seconds()
	}

	stretches := len(points)
	if !closed {
		stretches--
	}
	if len(points) < 2 {
		return p
	}
	var corners []int // last leg of each stretch
	for i := range stretches {
		a, b := points[i], points[(i+1)%len(points)]
		dLat, dLon := b.Lat-a.Lat, lonDiff(a.Lon, b.Lon)
		limit := math.Inf(1)
		if a.SpeedLimit > 0 {
			limit = a.SpeedLimit
		}
		// A degree of longitude gets shorter towards the poles, so a long
		// stretch is cut into legs that are nearly the same width all along.
		n := max(1, int(math.Ceil(math.Abs(dLat)/maxLegLat)))
		for j := range n {
			f := float64(j) / float64(n)
			l := leg{
				lat: a.Lat + dLat*f, lon: a.Lon + dLon*f,
				dLat: dLat / float64(n), dLon: dLon / float64(n),
				limit: limit, exit: limit,
			}
			north := l.dLat * metersPerDegLat
			east := l.dLon * metersPerDegLat * math.Cos((l.lat+l.dLat/2)*math.Pi/180)
			l.length = math.Hypot(north, east)
			l.heading = wrap360(math.Atan2(east, north) * 180 / math.Pi)
			p.legs = append(p.legs, l)
		}
		p.legs[len(p.legs)-1].stop = b.Stop.Seconds()
		corners = append(corners, len(p.legs)-1)
	}

	last := len(p.legs) - 1
	for _, i := range corners {
		l := &p.legs[i]
		if l.stop > 0 || i == last && !closed {
			l.exit = 0
			continue
		}
		next := &p.legs[(i+1)%len(p.legs)]
		l.exit = min(l.limit, next.limit, turnSpeed(l, next, lim.Turn))
	}
	// Going round twice carries the limits at the start of a closed path back
	// over its end.
	rounds := 1
	if closed {
		rounds = 2
	}
	for range rounds {
		for i := last; i >= 0; i-- {
			if i == last && !closed {
				continue
			}
			next := &p.legs[(i+1)%len(p.legs)]
			p.legs[i].exit = min(p.legs[i].exit, math.Sqrt(next.exit*next.exit+2*lim.Brake*next.length))
		}
	}
	return p
}

// turnSpeed is the speed at which a vehicle would round the corner between two
// legs with a sideways acceleration of accel. The arc it is based on passes
// the corner at cornerCut, or starts halfway along the shorter leg if that is
// tighter, so that many small turns count as the curve they form.
func turnSpeed(a, b *leg, accel float64) float64 {
	turn := math.Abs(math.Remainder(b.heading-a.heading, 360)) * math.Pi / 180
	if turn < 1e-9 {
		return math.Inf(1)
	}
	radius := min(cornerCut/(1/math.Cos(turn/2)-1), min(a.length, b.length)/2/math.Tan(turn/2))
	v := math.Sqrt(accel * max(0, radius))
	if v < crawl {
		return 0
	}
	return v
}

// distinct merges equal points in a row. Their stops add up, and the stretch
// ahead has the speed limit of the last one.
func distinct(points []Waypoint) []Waypoint {
	var out []Waypoint
	for _, p := range points {
		if n := len(out); n > 0 && same(out[n-1], p) {
			p.Stop += out[n-1].Stop
			out[n-1] = p
		} else {
			out = append(out, p)
		}
	}
	return out
}

func same(a, b Waypoint) bool { return a.Lat == b.Lat && lonDiff(a.Lon, b.Lon) == 0 }

// lonDiff is the shorter way round from a to b, in degrees.
func lonDiff(a, b float64) float64 {
	d := b - a
	if d > 180 {
		d -= 360
	} else if d < -180 {
		d += 360
	}
	return d
}
