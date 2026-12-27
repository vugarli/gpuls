package sim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/samber/lo"
	"github.com/vugarli/gpuls/internal/record"
	"github.com/vugarli/gpuls/internal/sink"
)

type event struct {
	ID       string
	Seq      uint64
	TS       time.Time
	Lat, Lon float64
	Speed    float64
	Heading  float64
	Mode     string // truth only
}

func testConfig(sinks ...sink.Sink) Config {
	cfg := Config{
		Seed: 42, Workers: 4, World: sampleWorld(),
		TickDuration: time.Second, SimDuration: 20 * time.Second,
		Groups: []Group{testGroup("device", 100)},
	}
	for i, s := range sinks {
		cfg.Sinks = append(cfg.Sinks, Output{Name: fmt.Sprint("sink", i), Sink: s})
	}
	return cfg
}

func testGroup(name string, count int) Group {
	return Group{Name: name, Count: count, Mover: WalkRandom(5 * time.Second), MinSpeed: 8, MaxSpeed: 36}
}

func run(t *testing.T, ctx context.Context, cfg Config) (*Engine, error) {
	t.Helper()
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return e, e.Run(ctx)
}

// output runs cfg into a MemSink.
func output(t *testing.T, cfg Config) []byte {
	t.Helper()
	mem := &sink.MemSink{}
	cfg.Sinks = []Output{{Sink: mem}}
	if _, err := run(t, context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	return mem.Bytes()
}

func parse(t *testing.T, data []byte) []event {
	t.Helper()
	var events []event
	dec := json.NewDecoder(bytes.NewReader(data))
	for dec.More() {
		var e event
		if err := dec.Decode(&e); err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	return events
}

func TestSameBytesForAnyWorkerCount(t *testing.T) {
	for _, n := range []int{1, 7, 100, 3000} {
		cfg := testConfig()
		cfg.Groups = []Group{testGroup("a", n), testGroup("empty", 0), testGroup("b", 20)}
		cfg.Groups[0].ReportEvery = 3 * time.Second
		cfg.RampUp = 7 * time.Second
		cfg.Workers = 1
		want := output(t, cfg)
		for _, workers := range []int{1, 3, 8} {
			cfg.Workers = workers
			if !bytes.Equal(output(t, cfg), want) {
				t.Errorf("%d devices: output with %d workers differs from 1 worker", n, workers)
			}
		}
	}
}

func TestResizingAGroupLeavesOthersUnchanged(t *testing.T) {
	trucks := func(taxis int) []event {
		cfg := testConfig()
		cfg.Groups = []Group{testGroup("taxis", taxis), testGroup("trucks", 20)}
		cfg.Groups[1].ReportEvery = 4 * time.Second
		return lo.Filter(parse(t, output(t, cfg)), func(e event, _ int) bool { return strings.HasPrefix(e.ID, "trucks-") })
	}
	a, b := trucks(3), trucks(700)
	if len(a) != 100 || !slices.Equal(a, b) {
		t.Errorf("trucks sent %d and %d events, or they differ", len(a), len(b))
	}
}

func TestReportsAreSpreadOverSlots(t *testing.T) {
	cfg := testConfig()
	cfg.Groups = []Group{testGroup("device", 10_000)}
	cfg.Groups[0].ReportEvery = time.Second
	cfg.TickDuration = 100 * time.Millisecond
	cfg.SimDuration = 3 * time.Second
	events := parse(t, output(t, cfg))

	perTick := lo.CountValuesBy(events, func(e event) time.Duration { return e.TS.Sub(cfg.StartTime) })
	if len(perTick) != 30 {
		t.Errorf("events in %d ticks, want 30", len(perTick))
	}
	for at, n := range perTick {
		if n < 900 || n > 1100 {
			t.Errorf("%v: %d events, want 1000 give or take 100", at, n)
		}
	}
	for id, own := range lo.GroupBy(events, func(e event) string { return e.ID }) {
		if len(own) != 3 || own[1].TS.Sub(own[0].TS) != time.Second || own[2].TS.Sub(own[1].TS) != time.Second {
			t.Fatalf("%s does not report once a second: %+v", id, own)
		}
	}
}

func TestTruth(t *testing.T) {
	cfg := testConfig()
	cfg.Groups = append(cfg.Groups, testGroup("parked", 5))
	cfg.Groups[1].MinSpeed, cfg.Groups[1].MaxSpeed = 0, 0
	cfg.Groups[1].ReportEvery = 4 * time.Second
	without := output(t, cfg)

	events, truth := &sink.MemSink{}, &sink.MemSink{}
	cfg.Sinks = []Output{{Sink: events}}
	cfg.Truth = &Output{Sink: truth}
	e, err := run(t, context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(events.Bytes(), without) {
		t.Error("turning truth on changed the events")
	}

	sent, real := parse(t, events.Bytes()), parse(t, truth.Bytes())
	if want := 100*20 + 5*5; len(real) != want || e.Stats()[1].Sent != uint64(want) {
		t.Fatalf("got %d truth records, stats %+v", len(real), e.Stats())
	}
	// Without noise and faults, every record matches its event.
	for i, r := range real {
		want := "moving"
		if strings.HasPrefix(r.ID, "parked-") {
			want = "stopped"
		}
		if r.Mode != want {
			t.Fatalf("%s has mode %q", r.ID, r.Mode)
		}
		r.Mode = ""
		if r != sent[i] {
			t.Fatalf("truth %+v does not match event %+v", r, sent[i])
		}
	}
}

func TestRampUp(t *testing.T) {
	cfg := testConfig()
	cfg.Groups = []Group{testGroup("a", 10), testGroup("b", 5)}
	cfg.RampUp = 10 * time.Second
	first := map[string]int{}
	for _, e := range parse(t, output(t, cfg)) {
		if _, seen := first[e.ID]; !seen {
			first[e.ID] = int(e.TS.Sub(cfg.StartTime) / time.Second)
			if e.Seq != 1 {
				t.Errorf("%s starts at seq %d", e.ID, e.Seq)
			}
		}
	}
	for i := range 10 {
		if got := first[fmt.Sprint("a-", i)]; got != i {
			t.Errorf("a-%d starts at %ds, want %ds", i, got, i)
		}
	}
	for i := range 5 {
		if got := first[fmt.Sprint("b-", i)]; got != 2*i {
			t.Errorf("b-%d starts at %ds, want %ds", i, got, 2*i)
		}
	}
}

func TestSeedChangesOutput(t *testing.T) {
	a, b := testConfig(), testConfig()
	b.Seed++
	if bytes.Equal(output(t, a), output(t, b)) {
		t.Error("two seeds gave the same output")
	}
}

func TestOutputOrder(t *testing.T) {
	cfg := testConfig()
	cfg.StartTime = time.Date(2030, 1, 1, 6, 0, 0, 0, time.UTC)
	events := parse(t, output(t, cfg))
	if len(events) != 100*20 {
		t.Fatalf("got %d events, want 2000", len(events))
	}
	// by time, then device number (not alphabetical), and seq counts from 1
	for i, e := range events {
		tick, device := i/100, i%100
		if e.ID != fmt.Sprintf("device-%d", device) || e.Seq != uint64(tick+1) ||
			!e.TS.Equal(cfg.StartTime.Add(time.Duration(tick)*time.Second)) {
			t.Fatalf("event %d is %+v", i, e)
		}
	}
	for id, own := range lo.GroupBy(events, func(e event) string { return e.ID }) {
		if len(lo.UniqBy(own, func(e event) uint64 { return e.Seq })) != len(own) {
			t.Errorf("%s repeats sequence numbers", id)
		}
	}
}

func TestRandomMover(t *testing.T) {
	cfg := testConfig()
	cfg.SimDuration = 10 * time.Minute
	cfg.World = World{MinLat: 30, MaxLat: 50, MinLong: 30, MaxLong: 60} // rarely hits an edge
	turns, other := 0, 0
	for _, own := range lo.GroupBy(parse(t, output(t, cfg)), func(e event) string { return e.ID }) {
		for i, e := range own[1:] {
			if e.Heading == own[i].Heading {
				continue
			}
			if (i+1)%5 == 0 {
				turns++
			} else {
				other++
			}
		}
	}
	// 119 turns each; a few new headings may round to the old one
	if turns < 100*119-50 || other > 0 {
		t.Errorf("%d turns on schedule, %d off schedule", turns, other)
	}

	cfg.World = sampleWorld()
	for _, e := range parse(t, output(t, cfg)) {
		if !cfg.World.Contains(e.Lat, e.Lon) {
			t.Fatalf("%s left the area: %v, %v", e.ID, e.Lat, e.Lon)
		}
	}
}

// Steps can be many times longer than the area.
func TestLongStepsStayInside(t *testing.T) {
	cfg := testConfig()
	cfg.TickDuration = time.Minute
	cfg.SimDuration = 2 * time.Hour
	cfg.Groups[0].MinSpeed, cfg.Groups[0].MaxSpeed = 500, 1000
	for _, e := range parse(t, output(t, cfg)) {
		if w := cfg.World; e.Lat < w.MinLat || e.Lat > w.MaxLat || e.Lon < w.MinLong || e.Lon > w.MaxLong {
			t.Fatalf("%s left the area: %v, %v", e.ID, e.Lat, e.Lon)
		}
	}
}

func TestBounce(t *testing.T) {
	for _, c := range []struct {
		v, want float64
		turned  bool
	}{
		{11, 11, false}, {13, 11, true}, {9, 11, true}, // one bounce
		{15, 11, false}, {7, 11, false}, {17, 11, true}, {5, 11, true}, {10, 10, false}, {12, 12, false},
	} {
		if got, turned := bounce(c.v, 10, 12); got != c.want || turned != c.turned {
			t.Errorf("bounce(%v) = %v, %v, want %v, %v", c.v, got, turned, c.want, c.turned)
		}
	}
}

// idEncoder is a second format: one device ID per line.
type idEncoder struct{}

func (idEncoder) AppendEvent(dst []byte, e *record.Event) []byte {
	return append(append(dst, e.ID...), '\n')
}

type idSink struct{ sink.MemSink }

func (*idSink) Encoder() record.Encoder { return idEncoder{} }

func TestSinksPickTheirFormat(t *testing.T) {
	a, b, ids := &sink.MemSink{}, &sink.MemSink{}, &idSink{}
	cfg := testConfig(a, ids, b)
	if _, err := run(t, context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	want := output(t, cfg)
	if !bytes.Equal(a.Bytes(), want) || !bytes.Equal(b.Bytes(), want) {
		t.Error("JSON sinks differ from a run with one sink")
	}
	var wantIDs []byte
	for _, e := range parse(t, want) {
		wantIDs = append(append(wantIDs, e.ID...), '\n')
	}
	if !bytes.Equal(ids.Bytes(), wantIDs) {
		t.Error("the second format does not match the JSON events")
	}
}

func TestBatchLines(t *testing.T) {
	e, err := NewEngine(testConfig(sink.DiscardSink{}))
	if err != nil {
		t.Fatal(err)
	}
	device := uint32(0)
	for _, c := range e.spawn([]record.Encoder{idEncoder{}}) {
		c.run(0, 1, time.Time{}, time.Second)
		from := uint32(0)
		for _, l := range c.out[0].Lines {
			if got := string(c.out[0].Data[from:l.End]); l.Device != device || got != fmt.Sprintf("device-%d\n", device) {
				t.Fatalf("line of device %d has index %d and text %q", device, l.Device, got)
			}
			from = l.End
			device++
		}
	}
	if device != 100 {
		t.Errorf("got %d lines", device)
	}
}

type funcSink struct {
	sink.DiscardSink
	send func(context.Context) error
}

func (s funcSink) Send(ctx context.Context, _ []*sink.Batch) error { return s.send(ctx) }

func untilCancelled(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestFailingSinkDoesNotAffectOthers(t *testing.T) {
	broken := errors.New("broken")
	mem := &sink.MemSink{}
	cfg := testConfig(funcSink{send: func(context.Context) error { return broken }}, mem)
	e, err := run(t, context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mem.Bytes(), output(t, cfg)) {
		t.Error("output changed")
	}
	want := []sink.Stats{{Failed: 2000, FirstErr: broken}, {Sent: 2000}}
	if !slices.Equal(e.Stats(), want) {
		t.Errorf("got %+v", e.Stats())
	}
}

func TestStalledDropSinkDoesNotSlowTheRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var stalledFor time.Duration
		stalled := funcSink{send: func(context.Context) error {
			time.Sleep(time.Minute) // longer than the run
			stalledFor = time.Since(start)
			return nil
		}}
		var last time.Duration
		healthy := funcSink{send: func(context.Context) error {
			last = time.Since(start)
			return nil
		}}
		cfg := testConfig(stalled, healthy)
		cfg.SimSpeedup = 1
		cfg.Sinks[0].WhenSlow = sink.Drop
		cfg.Sinks[0].Queue = 500
		e, err := run(t, context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if last != 19*time.Second || stalledFor < time.Minute {
			t.Errorf("last tick arrived after %v, want 19s", last)
		}
		if s := e.Stats(); s[0].Sent != 500 || s[0].Dropped != 1500 || s[1].Sent != 2000 {
			t.Errorf("got %+v", s)
		}
	})
}

func TestTotalsAndPace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Every Send holds the only place in the queue for 2 seconds, twice as
		// long as a tick.
		slow := funcSink{send: func(context.Context) error { time.Sleep(2 * time.Second); return nil }}
		cfg := testConfig(slow)
		cfg.SimSpeedup = 1
		cfg.Sinks[0].Queue = 1
		cfg.Groups = []Group{testGroup("a", 1)}
		cfg.Groups[0].Faults = []Fault{at(record.Duplicate, 3), at(record.StoreForward, 15)}
		cfg.Groups[0].Faults[0].Copies = 2
		e, err := NewEngine(cfg)
		if err != nil {
			t.Fatal(err)
		}
		half := make(chan Progress, 1)
		time.AfterFunc(9500*time.Millisecond, func() { half <- e.Progress() })
		if err := e.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		want := Totals{Reports: 20, Events: 17, Lost: 5}
		want.Faults[record.Duplicate], want.Faults[record.StoreForward] = 1, 1
		if e.Totals() != want {
			t.Errorf("got %+v, want %+v", e.Totals(), want)
		}
		if s := e.Stats()[0]; s.Sent != want.Events {
			t.Errorf("sent %d of %d events", s.Sent, want.Events)
		}
		// 15 single sends of 2 s; the last one is only waited for in the drain.
		p := e.Pace()
		if p.Simulated != 20*time.Second || p.Planned != 20*time.Second || p.Took != 28*time.Second || p.Behind != 13*time.Second || p.Drain != 2*time.Second {
			t.Errorf("got %+v", p)
		}
		mid := <-half
		if mid.Simulated < 4*time.Second || mid.Simulated > 6*time.Second || mid.Behind != 9500*time.Millisecond-mid.Simulated {
			t.Errorf("after 9.5s: %+v", mid)
		}
		if end := e.Progress(); end != (Progress{Simulated: 20 * time.Second, Events: 17}) {
			t.Errorf("at the end: %+v", end)
		}
	})
}

func TestCancel(t *testing.T) {
	t.Run("delivers what is queued", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
			defer cancel()
			cfg := testConfig(funcSink{send: func(context.Context) error {
				time.Sleep(3 * time.Second)
				return nil
			}})
			cfg.SimSpeedup = 1
			e, err := run(t, ctx, cfg)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("got %v", err)
			}
			if got := e.Stats()[0]; got != (sink.Stats{Sent: 500}) { // ticks 0 to 4
				t.Errorf("got %+v", got)
			}
		})
	})

	t.Run("gives up after the drain timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
			defer cancel()
			start := time.Now()
			mem := &sink.MemSink{}
			cfg := testConfig(funcSink{send: untilCancelled}, mem)
			cfg.SimSpeedup = 1
			cfg.Sinks[0].Queue = 250 // the run is blocked when the cancel comes
			e, _ := run(t, ctx, cfg)
			if took := time.Since(start); took != 14500*time.Millisecond {
				t.Errorf("stopped after %v, want 14.5s", took)
			}
			s := e.Stats()
			if s[0].Sent != 0 || s[0].Dropped == 0 || s[0].Dropped != s[1].Sent {
				t.Errorf("sinks disagree on the number of events: %+v", s)
			}
		})
	})
}

func TestConfigValidation(t *testing.T) {
	drop := testConfig(sink.DiscardSink{})
	drop.Sinks[0].WhenSlow = sink.Drop
	negative := testConfig(sink.DiscardSink{})
	negative.SimSpeedup = -1
	interval := testConfig(sink.DiscardSink{})
	interval.Groups[0].ReportEvery = 1500 * time.Millisecond
	truth := testConfig(sink.DiscardSink{})
	truth.SimSpeedup = 1
	truth.Truth = &Output{Sink: sink.DiscardSink{}, WhenSlow: sink.Drop}
	for name, cfg := range map[string]Config{
		"truth that drops":              truth,
		"report interval between ticks": interval,
		"no sinks":                      testConfig(), "drop while unthrottled": drop, "negative speedup": negative,
	} {
		if _, err := NewEngine(cfg); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func sampleWorld() World {
	world := World{
		MinLat:  40.35,
		MaxLat:  40.45,
		MinLong: 49.75,
		MaxLong: 49.90,
	}
	return world
}

func BenchmarkEngine(b *testing.B) {
	for _, n := range []int{100, 10_000, 100_000} {
		b.Run(fmt.Sprint("devices=", n), func(b *testing.B) {
			cfg := testConfig(sink.DiscardSink{})
			cfg.Groups = []Group{testGroup("device", n)}
			cfg.Groups[0].ReportEvery = time.Second
			cfg.TickDuration, cfg.Workers = 100*time.Millisecond, 8
			seconds := 1_000_000 / n * b.N
			cfg.SimDuration = time.Duration(seconds) * time.Second
			e, err := NewEngine(cfg)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			if err := e.Run(context.Background()); err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(seconds)*float64(n)/b.Elapsed().Seconds()/1e6, "Mevents/s")
		})
	}
}
