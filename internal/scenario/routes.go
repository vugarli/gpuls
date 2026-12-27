package scenario

import (
	"strconv"
	"strings"

	"github.com/vugarli/gpuls/internal/sim"
	"gopkg.in/yaml.v3"
)

// routes reads all routes, used or not. One with a mistake is returned too, so
// that a reference to it is not reported as well.
func (l *loader) routes(top section) map[string]setting[sim.Route] {
	out := map[string]setting[sim.Route]{}
	v, given := top["routes"]
	if !given {
		return out
	}
	var names []string // any name is allowed
	if n := v.resolved(); n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			names = append(names, n.Content[i].Value)
		}
	}
	sec := l.section(v, names, nil)
	for _, name := range names { // in file order
		if _, done := out[name]; !done {
			out[name] = l.route(sec[name])
		}
	}
	return out
}

func (l *loader) route(v value) setting[sim.Route] {
	s := setting[sim.Route]{value: v, set: true}
	sec := l.section(v, []string{"end", "points"}, nil)
	if sec == nil {
		return s
	}
	end := read(l, sec, "end", sim.Loop, parseEnd)
	s.val.End = end.val
	list, given := sec["points"]
	if !given {
		l.add(v, "needs points")
		return s
	}
	items := l.items(list)
	ok := len(items) > 0 && end.ok
	for _, item := range items {
		at := l.section(item, []string{"at", "stop", "speed-limit"}, nil)
		if at == nil {
			ok = false
			continue
		}
		place := read(l, at, "at", sim.Waypoint{}, parsePoint)
		if !place.set {
			l.add(item, "needs a place in at")
		}
		ok = ok && place.set && place.ok
		p := place.val
		p.Stop = read(l, at, "stop", 0, parseDuration).val
		p.SpeedLimit = read(l, at, "speed-limit", 0, parseSpeed).val
		s.val.Points = append(s.val.Points, p)
	}
	if ok && end.val != sim.Park && !s.val.Moves() {
		l.add(list, "need at least two different points, or end: park")
	}
	s.ok = ok
	return s
}

func parseEnd(s string) (sim.RouteEnd, string) {
	switch s {
	case "loop":
		return sim.Loop, ""
	case "reverse":
		return sim.Reverse, ""
	case "park":
		return sim.Park, ""
	}
	return sim.Loop, "must be loop, reverse or park"
}

func parsePoint(s string) (sim.Waypoint, string) {
	var p sim.Waypoint
	lonText, latText, found := strings.Cut(s, ",")
	lon, err1 := strconv.ParseFloat(strings.TrimSpace(lonText), 64)
	lat, err2 := strconv.ParseFloat(strings.TrimSpace(latText), 64)
	if !found || err1 != nil || err2 != nil {
		return p, "must be two numbers, lon,lat"
	}
	// Written so that NaN fails too.
	if !(lon >= -180 && lon <= 180 && lat > -90 && lat < 90) {
		return p, "must have a longitude from -180 to 180, and a latitude between -90 and 90 that is not a pole"
	}
	p.Lon, p.Lat = lon, lat
	return p, ""
}
