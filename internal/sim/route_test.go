package sim

import (
	"bytes"
	"context"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/vugarli/gpuls/internal/sink"
)

var testLimits = Limits{Accel: 2.5, Brake: 4, Turn: 3}

// pt returns a waypoint some metres east and north of a place on the equator,
// where a degree is equally long both ways.
func pt(east, north float64) Waypoint {
	return Waypoint{Lon: 10 + east/metersPerDegLat, Lat: north / metersPerDegLat}
}

func (p Waypoint) stop(d time.Duration) Waypoint { p.Stop = d; return p }
func (p Waypoint) limit(v float64) Waypoint      { p.SpeedLimit = v; return p }

// metres is the way from a to b.
func metres(aLat, aLon, bLat, bLon float64) (east, north float64) {
	return lonDiff(aLon, bLon) * metersPerDegLat * math.Cos((aLat+bLat)/2*math.Pi/180), (bLat - aLat) * metersPerDegLat
}

// fromStretch is the distance from the device to the straight line, in degrees, a-b.
func fromStretch(d *Device, a, b Waypoint) float64 {
	k := math.Cos(d.Lat * math.Pi / 180)
	bx, by := lonDiff(a.Lon, b.Lon)*k, b.Lat-a.Lat
	px, py := lonDiff(a.Lon, d.Lon)*k, d.Lat-a.Lat
	f := 0.0
	if size := bx*bx + by*by; size > 0 {
		f = min(1, max(0, (px*bx+py*by)/size))
	}
	return math.Hypot(px-f*bx, py-f*by) * metersPerDegLat
}

type trip struct {
	m    Mover
	d    Device
	rng  *rand.Rand
	tick time.Duration
	n    int64
}

func newTrip(m Mover, tick time.Duration, cruise float64, seed uint64) *trip {
	tr := &trip{m: m, tick: tick, rng: rand.New(rand.NewPCG(seed, 1)), d: Device{cruise: cruise}}
	m.Start(&tr.d, tr.rng)
	return tr
}

// fromPoint puts the device at the start of its path.
func (tr *trip) fromPoint() *trip { tr.d.leg, tr.d.along = 0, 0; return tr }

func (tr *trip) step() { tr.m.Step(&tr.d, tr.rng, tr.n); tr.n++ }

// drive checks every tick of a trip against the stretches, which are pairs of
// points and may change on the way.
func (tr *trip) drive(t *testing.T, ticks int, stretches func() [][2]Waypoint) {
	t.Helper()
	dt := tr.tick.Seconds()
	for range ticks {
		was := tr.d
		tr.step()
		d := &tr.d
		off, limit := math.Inf(1), 0.0
		for _, s := range stretches() {
			dist := fromStretch(d, s[0], s[1])
			off = min(off, dist)
			if dist < 0.01 {
				v := s[0].SpeedLimit
				if v == 0 {
					v = math.Inf(1)
				}
				limit = max(limit, v)
			}
		}
		if off > 0.01 {
			t.Fatalf("tick %d: %.3f m off the route", tr.n, off)
		}
		if d.Speed < 0 || d.Speed > min(limit, d.cruise)+1e-9 {
			t.Fatalf("tick %d: speed %v, limit %v, cruising speed %v", tr.n, d.Speed, limit, d.cruise)
		}
		if change := d.Speed - was.Speed; change > testLimits.Accel*dt+1e-6 || change < -testLimits.Brake*dt-1e-6 {
			t.Fatalf("tick %d: speed went from %v to %v", tr.n, was.Speed, d.Speed)
		}
		if moved := math.Hypot(metres(was.Lat, was.Lon, d.Lat, d.Lon)); moved > (max(was.Speed, d.Speed)+testLimits.Accel*dt)*dt*1.001+1e-6 {
			t.Fatalf("tick %d: moved %v m at %v m/s", tr.n, moved, d.Speed)
		}
	}
}

func pairs(points []Waypoint, closed bool) [][2]Waypoint {
	var out [][2]Waypoint
	for i := range points[1:] {
		out = append(out, [2]Waypoint{points[i], points[i+1]})
	}
	if closed {
		out = append(out, [2]Waypoint{points[len(points)-1], points[0]})
	}
	return out
}

func TestRouteStaysWithinLimits(t *testing.T) {
	var circle []Waypoint // a metre apart, so a tick passes many
	for i := range 120 {
		a := float64(i) / 120 * 2 * math.Pi
		circle = append(circle, pt(20*math.Cos(a), 20*math.Sin(a)))
	}
	for name, points := range map[string][]Waypoint{
		"town": {pt(0, 0).stop(20 * time.Second), pt(800, 0).limit(8), pt(800, 300), pt(0, 310).stop(1500 * time.Millisecond),
			pt(0, 310).limit(13), pt(-5, 300), pt(-6, 300), pt(-6, 299), pt(300, 250).limit(3)},
		"circle":    circle,
		"date line": {{Lon: 179.99, Lat: 60}, {Lon: -179.98, Lat: 60.01}, {Lon: 179.995, Lat: 60.02}},
		"far":       {{Lon: 10, Lat: 50}, {Lon: 11, Lat: 53}},
	} {
		for _, end := range []RouteEnd{Loop, Reverse, Park} {
			m := FollowRoute(Route{points, end}, testLimits)
			for _, tick := range []time.Duration{100 * time.Millisecond, 7 * time.Second} {
				for seed := range uint64(3) {
					tr := newTrip(m(World{}, tick), tick, 12+10*float64(seed), seed)
					t.Run(name, func(t *testing.T) {
						tr.drive(t, 4000, func() [][2]Waypoint { return pairs(points, end == Loop) })
						if end != Park && tr.d.path == nil {
							t.Error("the device stopped for good")
						}
					})
				}
			}
		}
	}
}

// wanderer makes up a new path each time it is asked.
type wanderer struct{ now []Waypoint }

func (w *wanderer) start(d *Device, _ *rand.Rand) { d.Lon = 10 }

func (w *wanderer) next(d *Device, rng *rand.Rand) *path {
	w.now = []Waypoint{{Lon: d.Lon, Lat: d.Lat}}
	for range 1 + rng.IntN(5) {
		last := w.now[len(w.now)-1]
		last.Lon += rng.NormFloat64() * 0.002
		last.Lat += rng.NormFloat64() * 0.002
		last.SpeedLimit = 2 + rng.Float64()*20
		last.Stop = time.Duration(rng.IntN(2)) * 3 * time.Second
		w.now = append(w.now, last)
	}
	return newPath(w.now, false, testLimits)
}

func TestFollowerTakesNewPaths(t *testing.T) {
	src := &wanderer{}
	tick := 100 * time.Millisecond
	tr := newTrip(newFollower(src, testLimits, tick), tick, 15, 1)
	paths := map[*path]bool{}
	tr.drive(t, 50_000, func() [][2]Waypoint {
		paths[tr.d.path] = true
		return pairs(src.now, false)
	})
	if len(paths) < 10 {
		t.Errorf("only %d paths", len(paths))
	}
}

// arrivals returns when the device begins to stand, and for how long.
func (tr *trip) arrivals(ticks int) (at, stood []time.Duration) {
	for range ticks {
		was := tr.d.Speed
		tr.step()
		if tr.d.Speed != 0 {
			continue
		}
		if was > 0 {
			at = append(at, time.Duration(tr.n)*tr.tick)
			stood = append(stood, 0)
		}
		if len(stood) > 0 {
			stood[len(stood)-1] += tr.tick
		}
	}
	return at, stood
}

func TestStopsAreOnTime(t *testing.T) {
	stop := 30 * time.Second
	r := Route{Points: []Waypoint{pt(0, 0).stop(stop), pt(1000, 0).stop(stop), pt(1000, 500).stop(stop)}, End: Reverse}
	trip := func(length float64) time.Duration { // at 20 m/s, from and to standstill
		return time.Duration((20/2.5 + 20/4.0 + (length-20*20/5-20*20/8)/20) * float64(time.Second))
	}
	var before []time.Duration
	for _, tick := range []time.Duration{time.Second, 500 * time.Millisecond, 100 * time.Millisecond} {
		tr := newTrip(FollowRoute(r, testLimits)(World{}, tick), tick, 20, 1).fromPoint()
		got, stood := tr.arrivals(int(15 * time.Minute / tick))
		if len(got) < 8 {
			t.Fatalf("only %d stops", len(got))
		}
		var want time.Duration
		for i := range got[:8] {
			want += trip([]float64{1000, 500, 500, 1000}[i%4])
			if late := got[i] - want; late < 0 || late > tick {
				t.Errorf("tick %v: stop %d at %v, want %v", tick, i, got[i], want)
			}
			if off := stood[i] - stop; off < -tick || off > tick {
				t.Errorf("tick %v: stood %v at stop %d", tick, stood[i], i)
			}
			if before != nil && (before[i]-got[i]).Abs() > time.Second {
				t.Errorf("stop %d moved from %v to %v with a shorter tick", i, before[i], got[i])
			}
			want += stop
		}
		before = got
	}
}

func TestTurnsAndLimitsAhead(t *testing.T) {
	exit := func(points ...Waypoint) float64 { return newPath(points, false, testLimits).legs[0].exit }
	inf := math.Inf(1)
	for _, c := range []struct {
		name      string
		got, want float64
	}{
		{"straight on, only the end counts", exit(pt(0, 0), pt(1000, 0), pt(1e6, 0)), math.Sqrt(2 * 4 * 999_000)},
		{"back", exit(pt(0, 0), pt(1000, 0), pt(0, 0)), 0},
		{"right angle", exit(pt(0, 0), pt(1000, 0), pt(1000, 1000)), math.Sqrt(3 * 4 / (math.Sqrt2 - 1))},
		{"lower limit", exit(pt(0, 0), pt(1000, 0).limit(7), pt(2000, 0)), 7},
		{"leaves a lower limit", exit(pt(0, 0).limit(7), pt(1000, 0), pt(2000, 0)), 7},
		{"stop", exit(pt(0, 0), pt(1000, 0).stop(1), pt(2000, 0)), 0},
		{"stop soon after", exit(pt(0, 0), pt(1000, 0), pt(1002, 0).stop(1), pt(2000, 0)), 4},
	} {
		if c.got != c.want && math.Abs(c.got-c.want) > 0.01 {
			t.Errorf("%s: %v, want %v", c.name, c.got, c.want)
		}
	}
	last := inf
	for _, degrees := range []float64{5, 30, 90, 150, 179} {
		a := degrees * math.Pi / 180
		v := exit(pt(0, 0), pt(1000, 0), pt(1000+1000*math.Cos(a), 1000*math.Sin(a)))
		if v >= last {
			t.Errorf("a turn of %v° is taken at %v m/s, not slower than %v", degrees, v, last)
		}
		last = v
	}
	// A limit just after the start of a loop counts for its end too.
	loop := newPath([]Waypoint{pt(0, 0), pt(1, 0).stop(1), pt(1000, 0), pt(1000, 1000), pt(-1000, 0)}, true, testLimits)
	if got, want := loop.legs[len(loop.legs)-1].exit, math.Sqrt(8); math.Abs(got-want) > 0.01 {
		t.Errorf("end of the loop: %v, want %v", got, want)
	}
}

func TestEqualPointsAreSkipped(t *testing.T) {
	a, b, c := pt(0, 0), pt(100, 0), pt(100, 100)
	plain := newPath([]Waypoint{a.stop(3), b.stop(3).limit(5), c}, true, testLimits)
	doubled := newPath([]Waypoint{a.stop(1), b.stop(1).limit(9), b.stop(2).limit(5), c, c, a.stop(2)}, true, testLimits)
	if len(plain.legs) != 3 || len(doubled.legs) != 3 {
		t.Fatalf("%d and %d legs, want 3", len(plain.legs), len(doubled.legs))
	}
	for i := range plain.legs {
		if plain.legs[i] != doubled.legs[i] {
			t.Errorf("leg %d: %+v and %+v", i, plain.legs[i], doubled.legs[i])
		}
	}
}

func TestParkAndStill(t *testing.T) {
	cfg := testConfig()
	cfg.SimDuration = 3 * time.Minute
	end := pt(500, 0)
	cfg.Groups = []Group{testGroup("parks", 50), testGroup("placed", 2), testGroup("still", 50)}
	cfg.Groups[0].Mover = FollowRoute(Route{[]Waypoint{pt(0, 0), end}, Park}, testLimits)
	cfg.Groups[1].Mover = FollowRoute(Route{[]Waypoint{end}, Park}, testLimits)
	cfg.Groups[2].Mover = StandStill()
	truth := &sink.MemSink{}
	cfg.Sinks = []Output{{Sink: sink.DiscardSink{}}}
	cfg.Truth = &Output{Sink: truth}
	if _, err := run(t, context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	records := parse(t, truth.Bytes())
	if len(records) != 102*180 {
		t.Fatalf("%d records, want one per second and device", len(records))
	}
	starts, places := map[float64]bool{}, map[float64]bool{}
	place := map[string]event{}
	for i, e := range records {
		if i < 50 {
			starts[e.Lon] = true
		}
		if strings.HasPrefix(e.ID, "still") {
			places[e.Lon] = true
			if first, seen := place[e.ID]; seen && (first.Lat != e.Lat || first.Lon != e.Lon || first.Heading != e.Heading) || !cfg.World.Contains(e.Lat, e.Lon) {
				t.Fatalf("%+v moved or is outside the area", e)
			}
			place[e.ID] = e
			if e.Mode != "stopped" {
				t.Fatalf("%+v is not stopped", e)
			}
		} else if strings.HasPrefix(e.ID, "placed") || i >= len(records)-102 {
			if e.Mode != "stopped" || e.Speed != 0 || math.Abs(e.Lon-end.Lon) > 1e-7 || e.Lat != 0 {
				t.Fatalf("%+v is not parked at the end", e)
			}
		}
	}
	if len(starts) < 45 || len(places) < 45 {
		t.Errorf("only %d places on the route and %d in the area", len(starts), len(places))
	}
}

func TestRoutesGiveSameBytesForAnyWorkerCount(t *testing.T) {
	cfg := testConfig()
	cfg.SimDuration = 5 * time.Minute
	cfg.Groups = append(cfg.Groups, testGroup("route", 300))
	cfg.Groups[1].Mover = FollowRoute(Route{[]Waypoint{pt(0, 0).stop(5 * time.Second), pt(500, 0), pt(500, 90)}, Reverse}, testLimits)
	cfg.Workers = 1
	want := output(t, cfg)
	cfg.Workers = 8
	if !bytes.Equal(output(t, cfg), want) {
		t.Error("output with 8 workers differs from 1 worker")
	}
}

func BenchmarkRouteMover(b *testing.B) {
	for name, n := range map[string]int{"points=4": 4, "points=100000": 100_000} {
		b.Run(name, func(b *testing.B) {
			points := make([]Waypoint, n)
			for i := range points {
				a := float64(i) / float64(n) * 2 * math.Pi
				points[i] = pt(20_000*math.Cos(a), 20_000*math.Sin(a))
			}
			tick := 100 * time.Millisecond
			tr := newTrip(FollowRoute(Route{points, Loop}, testLimits)(World{}, tick), tick, 20, 1)
			for b.Loop() {
				tr.step()
			}
		})
	}
}
