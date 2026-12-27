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

var testNoise = Noise{Sigma: 4, Tau: 10 * time.Second, SpeedSigma: 0.2}

// withTruth runs cfg and returns its events and truth.
func withTruth(t *testing.T, cfg Config) (events, truth []byte) {
	t.Helper()
	e, tr := &sink.MemSink{}, &sink.MemSink{}
	cfg.Sinks = []Output{{Sink: e}}
	cfg.Truth = &Output{Sink: tr}
	if _, err := run(t, context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	return e.Bytes(), tr.Bytes()
}

func TestNoiseStatistics(t *testing.T) {
	cfg := testConfig()
	cfg.Groups = []Group{testGroup("device", 1)}
	cfg.Groups[0].Noise = &testNoise
	cfg.Groups[0].MinSpeed, cfg.Groups[0].MaxSpeed = 10, 10 // 1° of heading noise
	cfg.SimDuration = 100_000 * time.Second
	eventData, truthData := withTruth(t, cfg)
	events, truth := parse(t, eventData), parse(t, truthData)

	within := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(got/want-1) > 0.05 {
			t.Errorf("%s is %.4f, want %v within 5%%", name, got, want)
		}
	}
	n := len(events)
	north, east := make([]float64, n), make([]float64, n)
	var speed, heading float64
	for i, e := range events {
		r := truth[i]
		north[i] = (e.Lat - r.Lat) * metersPerDegLat
		east[i] = (e.Lon - r.Lon) * metersPerDegLat * math.Cos(r.Lat*math.Pi/180)
		speed += (e.Speed - r.Speed) * (e.Speed - r.Speed)
		h := math.Remainder(e.Heading-r.Heading, 360)
		heading += h * h
	}
	var cross float64
	for name, x := range map[string][]float64{"north": north, "east": east} {
		var square, lagged float64
		for i := range x {
			square += x[i] * x[i]
			if i > 0 {
				lagged += x[i] * x[i-1]
			}
		}
		within(name+" sigma", math.Sqrt(square/float64(n)), 4)
		within(name+" tau", -1/math.Log(lagged/square), 10) // the tick is 1 s
	}
	for i := range north {
		cross += north[i] * east[i]
	}
	if c := cross / float64(n) / 16; math.Abs(c) > 0.05 {
		t.Errorf("north and east are correlated: %.3f", c)
	}
	within("speed sigma", math.Sqrt(speed/float64(n)), 0.2)
	within("heading sigma", math.Sqrt(heading/float64(n)), 1)
}

func TestNoiseStartsAtFullSpread(t *testing.T) {
	cfg := testConfig()
	cfg.Groups = []Group{testGroup("device", 5000)}
	cfg.Groups[0].Noise = &Noise{Sigma: 4, Tau: time.Hour}
	cfg.SimDuration = time.Second
	eventData, truthData := withTruth(t, cfg)
	truth := parse(t, truthData)
	var square float64
	for i, e := range parse(t, eventData) {
		d := (e.Lat - truth[i].Lat) * metersPerDegLat
		square += d * d
	}
	if got := math.Sqrt(square / 5000); math.Abs(got/4-1) > 0.05 {
		t.Errorf("first errors have a spread of %.2f, want 4", got)
	}
}

func TestNoiseOnlyChangesEvents(t *testing.T) {
	cfg := testConfig()
	cleanEvents, cleanTruth := withTruth(t, cfg)
	cfg.Groups[0].Noise = &testNoise
	events, truth := withTruth(t, cfg)
	if !bytes.Equal(truth, cleanTruth) {
		t.Error("noise changed the truth")
	}
	if bytes.Equal(events, cleanEvents) {
		t.Error("noise did not change the events")
	}
	cfg.Workers = 1
	if again, _ := withTruth(t, cfg); !bytes.Equal(again, events) {
		t.Error("noise depends on the worker count")
	}
}

// How often a device reports must not change its errors: they advance every tick.
func TestNoiseAdvancesWithoutReports(t *testing.T) {
	positions := func(every time.Duration) map[time.Time][2]float64 {
		cfg := testConfig()
		cfg.Groups = []Group{testGroup("device", 1)}
		cfg.Groups[0].Noise = &testNoise
		cfg.Groups[0].ReportEvery = every
		out := map[time.Time][2]float64{}
		for _, e := range parse(t, output(t, cfg)) {
			out[e.TS] = [2]float64{e.Lat, e.Lon}
		}
		return out
	}
	often, rarely := positions(time.Second), positions(5*time.Second)
	if len(rarely) != 4 {
		t.Fatalf("got %d reports, want 4", len(rarely))
	}
	for at, p := range rarely {
		if often[at] != p {
			t.Errorf("%v: %v and %v", at, often[at], p)
		}
	}
}

type still struct{}

func (still) Step(*Device, *rand.Rand, int64) {}

func TestStoppedDeviceHeading(t *testing.T) {
	headings := func(n *Noise) map[float64]bool {
		cfg := testConfig()
		cfg.Groups = []Group{testGroup("device", 1)}
		cfg.Groups[0].MinSpeed, cfg.Groups[0].MaxSpeed = 0, 0
		cfg.Groups[0].Mover = func(World, time.Duration) Mover { return still{} }
		cfg.Groups[0].Noise = n
		seen := map[float64]bool{}
		for _, e := range parse(t, output(t, cfg)) {
			seen[e.Heading] = true
		}
		return seen
	}
	if n := len(headings(nil)); n != 1 {
		t.Errorf("without noise: %d headings, want 1", n)
	}
	if n := len(headings(&testNoise)); n < 15 {
		t.Errorf("with noise: %d different headings in 20 reports", n)
	}
}

func TestNoisyValuesStayValid(t *testing.T) {
	for _, w := range []World{
		{MinLat: 89.9, MaxLat: 89.99, MinLong: 179.9, MaxLong: 180},
		{MinLat: -89.99, MaxLat: -89.9, MinLong: -180, MaxLong: -179.9},
	} {
		cfg := testConfig()
		cfg.World = w
		cfg.Groups = []Group{testGroup("slow", 100), testGroup("parked", 100)}
		cfg.Groups[0].MinSpeed, cfg.Groups[0].MaxSpeed = 0.01, 0.1
		cfg.Groups[1].MinSpeed, cfg.Groups[1].MaxSpeed = 0, 0
		for i := range cfg.Groups {
			cfg.Groups[i].Noise = &Noise{Sigma: 5000, Tau: time.Second, SpeedSigma: 3}
		}
		data := output(t, cfg)
		if strings.Contains(string(data), "NaN") {
			t.Fatal("NaN in the output")
		}
		for _, e := range parse(t, data) {
			if e.Speed < 0 || e.Heading < 0 || e.Heading >= 360 || math.Abs(e.Lat) > 90 || math.Abs(e.Lon) > 180 {
				t.Fatalf("invalid event %+v", e)
			}
		}
	}
}
