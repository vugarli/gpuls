package sim

import (
	"math/rand/v2"
	"slices"
	"sort"
	"time"
)

// Waypoint is a point of a route.
type Waypoint struct {
	Lon, Lat   float64
	Stop       time.Duration
	SpeedLimit float64 // m/s, for the stretch that starts here; 0 means none
}

// RouteEnd says what happens at the last point of a route.
type RouteEnd int

const (
	Loop    RouteEnd = iota // drive straight to the first point and start again
	Reverse                 // drive the route backwards, then forwards again
	Park                    // stay there
)

type Route struct {
	Points []Waypoint
	End    RouteEnd
}

// Limits are the most a device on a path can do, in m/s².
type Limits struct {
	Accel, Brake float64
	Turn         float64 // sideways
}

// FollowRoute drives devices along a route, from seeded places on it. Unless
// it ends with Park, a route needs two different points.
func FollowRoute(r Route, lim Limits) MoverFactory {
	return func(_ World, tick time.Duration) Mover {
		return newFollower(newRouteSource(r, lim), lim, tick)
	}
}

// routeSource repeats the points of one route. All its devices share the path.
type routeSource struct {
	path  *path
	place Waypoint  // where the devices are if the path has no length
	from  []float64 // where each leg starts, in metres along the path
	total float64
}

func newRouteSource(r Route, lim Limits) *routeSource {
	points := distinct(r.Points)
	if r.End == Reverse {
		points = thereAndBack(points)
	}
	s := &routeSource{path: newPath(points, r.End != Park, lim), place: points[0]}
	for _, l := range s.path.legs {
		s.from = append(s.from, s.total)
		s.total += l.length
	}
	return s
}

// thereAndBack appends the way back. Limits stay with their stretch, so on the
// way back they come from the point where the stretch ends.
func thereAndBack(points []Waypoint) []Waypoint {
	out := slices.Clone(points)
	for i := len(points) - 1; i > 0; i-- {
		p := points[i]
		p.SpeedLimit = points[i-1].SpeedLimit
		if i == len(points)-1 {
			out[i] = p
		} else {
			out = append(out, p)
		}
	}
	return out
}

func (s *routeSource) start(d *Device, rng *rand.Rand) {
	if len(s.path.legs) == 0 {
		d.Lat, d.Lon = s.place.Lat, s.place.Lon
		d.Heading = rng.Float64() * 360
		return
	}
	at := rng.Float64() * s.total
	i := sort.SearchFloat64s(s.from, at)
	if i == len(s.from) || s.from[i] > at {
		i--
	}
	d.path, d.leg, d.along = s.path, i, at-s.from[i]
	d.Heading = s.path.legs[i].heading
	d.Lat, d.Lon = s.path.legs[i].at(d.along)
}

// next is only called at the end of a route with Park, as the others are closed.
func (s *routeSource) next(*Device, *rand.Rand) *path { return nil }

// Moves tells whether the route has two different points.
func (r Route) Moves() bool { return len(distinct(r.Points)) > 1 }
