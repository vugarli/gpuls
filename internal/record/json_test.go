package record

import (
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestJSONEvent(t *testing.T) {
	e := Event{
		ID: "taxis-17", Seq: 42, TimeMs: time.Date(2030, 1, 1, 6, 0, 41, 3e8, time.UTC).UnixMilli(),
		Lat: 40.3701234, Lon: 49.8372345, Speed: 13.42, Heading: 271.5,
	}
	// the example in specs/outputs.md
	want := `{"id":"taxis-17","seq":42,"ts":"2030-01-01T06:00:41.300Z","lat":40.3701234,"lon":49.8372345,"speed":13.42,"heading":271.5}` + "\n"
	if got := string(JSON{}.AppendEvent(nil, &e)); got != want {
		t.Errorf("got  %swant %s", got, want)
	}
}

func TestJSONTruth(t *testing.T) {
	tr := Truth{Event: Event{
		ID: "taxis-17", Seq: 42, TimeMs: time.Date(2030, 1, 1, 6, 0, 41, 3e8, time.UTC).UnixMilli(),
		Lat: 40.3701198, Lon: 49.8372301, Speed: 13.38, Heading: 271.2,
	}}
	// the example in specs/outputs.md
	want := `{"id":"taxis-17","seq":42,"ts":"2030-01-01T06:00:41.300Z","lat":40.3701198,"lon":49.8372301,"speed":13.38,"heading":271.2,"mode":"moving"}` + "\n"
	if got := string(JSON{}.AppendTruth(nil, &tr)); got != want {
		t.Errorf("got  %swant %s", got, want)
	}
	tr.Stopped = true
	if got := string(JSON{}.AppendTruth(nil, &tr)); got != strings.Replace(want, "moving", "stopped", 1) {
		t.Errorf("stopped: got %s", got)
	}
}

func TestAppendNumbers(t *testing.T) {
	for _, c := range []struct {
		v      float64
		digits int
		want   string
	}{
		{0, 7, "0.0000000"},
		{-0.00000001, 7, "0.0000000"}, // never "-0"
		{-0.5, 7, "-0.5000000"},
		{-179.99999999, 7, "-180.0000000"},
		{0.05, 2, "0.05"},
		{9.999, 2, "10.00"},
	} {
		if got := string(appendFixed(nil, c.v, c.digits)); got != c.want {
			t.Errorf("appendFixed(%v, %d) = %s, want %s", c.v, c.digits, got, c.want)
		}
	}
	for v, want := range map[float64]string{0: "0.0", 359.94: "359.9", 359.96: "0.0"} {
		if got := string(appendHeading(nil, v)); got != want {
			t.Errorf("appendHeading(%v) = %s, want %s", v, got, want)
		}
	}

	r := rand.New(rand.NewPCG(1, 2))
	for range 10_000 {
		v := r.Float64()*360 - 180
		got, err := strconv.ParseFloat(string(appendFixed(nil, v, 7)), 64)
		if err != nil || math.Abs(got-v) > 0.5001e-7 {
			t.Fatalf("%v was written as %v (%v)", v, got, err)
		}
	}
}

func TestAppendTime(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 10_000 {
		ms := r.Int64N(8e12) - 2e12 // about 1906 to 2160
		want := time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
		if got := string(appendTime(nil, ms)); got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
}

func BenchmarkJSONEvent(b *testing.B) {
	e := Event{ID: "taxis-17", Seq: 42, TimeMs: 1893477641300, Lat: 40.3701234, Lon: 49.8372345, Speed: 13.42, Heading: 271.5}
	var buf []byte
	b.ReportAllocs()
	for b.Loop() {
		buf = JSON{}.AppendEvent(buf[:0], &e)
	}
}
