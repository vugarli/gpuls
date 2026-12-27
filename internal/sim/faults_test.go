package sim

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/samber/lo"
	"github.com/vugarli/gpuls/internal/record"
	"github.com/vugarli/gpuls/internal/sink"
)

type fault struct {
	ID       string
	Type     string
	FirstSeq uint64 `json:"first_seq"`
	LastSeq  uint64 `json:"last_seq"`
	Start    time.Time
	Detail   struct {
		Distance, Bearing float64
		OffsetMs          int64 `json:"offset_ms"`
		Delay, Lost       int
	}
}

type faultyRun struct {
	events, truth, log []byte
}

func withFaults(t *testing.T, cfg Config, rules ...Fault) faultyRun {
	t.Helper()
	cfg.Groups = slices.Clone(cfg.Groups)
	for i := range cfg.Groups {
		cfg.Groups[i].Faults = rules
	}
	events, truth, log := &sink.MemSink{}, &sink.MemSink{}, &sink.MemSink{}
	cfg.Sinks = []Output{{Sink: events}}
	cfg.Truth, cfg.FaultLog = &Output{Sink: truth}, &Output{Sink: log}
	if _, err := run(t, context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	return faultyRun{events.Bytes(), truth.Bytes(), log.Bytes()}
}

func parseFaults(t *testing.T, data []byte) []fault {
	t.Helper()
	var out []fault
	dec := json.NewDecoder(bytes.NewReader(data))
	for dec.More() {
		var f fault
		if err := dec.Decode(&f); err != nil {
			t.Fatal(err)
		}
		out = append(out, f)
	}
	return out
}

func seconds(from, to int) Range[time.Duration] {
	return Range[time.Duration]{Min: time.Duration(from) * time.Second, Max: time.Duration(to) * time.Second}
}

// at returns a rule for a one-off fault: by default a period of 5 seconds.
func at(typ record.FaultType, second int) Fault {
	return Fault{Type: typ, Share: 1, Fixed: true, At: time.Duration(second) * time.Second, Duration: seconds(5, 5),
		MaxHeld: 1000, Distance: Range[float64]{Min: 100, Max: 100}, Sigma: 30, Tau: time.Minute,
		Offset: seconds(3, 3), Copies: 1, Delay: Range[int]{Min: 3, Max: 3}}
}

// often returns one rule of every type, with high likelihoods.
func often() []Fault {
	var rules []Fault
	for typ := range record.FaultType(record.FaultTypes) {
		f := at(typ, 0)
		f.Fixed, f.PerHour, f.Probability = false, 30, 0.05
		f.Duration, f.Distance, f.Offset = seconds(5, 60), Range[float64]{Min: 50, Max: 500}, seconds(-5, 5)
		f.Delay, f.MaxHeld = Range[int]{Min: 2, Max: 5}, 20
		if typ == record.Fatal {
			f.PerHour = 1
		}
		rules = append(rules, f)
	}
	return rules
}

// oneDevice reports once a second, for 20 seconds, so seq n comes at second n-1.
func oneDevice() Config {
	cfg := testConfig()
	cfg.Groups = []Group{testGroup("device", 1)}
	return cfg
}

func TestEachFaultOnOneDevice(t *testing.T) {
	clean := parse(t, output(t, oneDevice()))
	seqs := func(events []event) string {
		return fmt.Sprint(lo.Map(events, func(e event, _ int) uint64 { return e.Seq }))
	}
	const all = "[1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20]"
	metres := func(a, b event) float64 {
		north := (a.Lat - b.Lat) * metersPerDegLat
		east := (a.Lon - b.Lon) * metersPerDegLat * math.Cos(b.Lat*math.Pi/180)
		return math.Hypot(north, east)
	}
	capped := at(record.StoreForward, 5)
	capped.MaxHeld = 2
	wholeRun := at(record.Skew, 0)
	wholeRun.Fixed, wholeRun.WholeRun, wholeRun.MsPerMinute = false, true, 6000

	for _, c := range []struct {
		name  string
		rule  Fault
		seqs  string
		log   string // type, first and last seq, start second, lost
		check func(got, clean event, hit bool) bool
	}{
		{"dropout", at(record.Dropout, 5), "[1 2 3 4 5 11 12 13 14 15 16 17 18 19 20]", "dropout 6-10 at 5 lost 0", nil},
		{"fatal", at(record.Fatal, 5), "[1 2 3 4 5]", "fatal 6-6 at 5 lost 0", nil},
		{"store-forward", at(record.StoreForward, 5), all, "store-forward 6-10 at 5 lost 0", nil},
		{"max-held", capped, "[1 2 3 4 5 9 10 11 12 13 14 15 16 17 18 19 20]", "store-forward 6-10 at 5 lost 3", nil},
		{"store-forward at the end", at(record.StoreForward, 17), "[1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17]", "store-forward 18-20 at 17 lost 3", nil},
		{"jump", at(record.Jump, 5), all, "jump 6-10 at 5 lost 0", func(got, clean event, hit bool) bool {
			if hit {
				d := metres(got, clean)
				got.Lat, got.Lon = clean.Lat, clean.Lon
				return got == clean && math.Abs(d-100) < 0.1
			}
			return got == clean
		}},
		{"drift", at(record.Drift, 5), all, "drift 6-10 at 5 lost 0", func(got, clean event, hit bool) bool {
			if hit {
				d := metres(got, clean)
				got.Lat, got.Lon = clean.Lat, clean.Lon
				return got == clean && d > 0 && d < 100
			}
			return got == clean
		}},
		{"frozen", at(record.Frozen, 5), all, "frozen 6-10 at 5 lost 0", nil}, // values are checked below
		{"skew", at(record.Skew, 5), all, "skew 6-10 at 5 lost 0", func(got, clean event, hit bool) bool {
			if hit {
				clean.TS = clean.TS.Add(3 * time.Second)
			}
			return got == clean
		}},
		{"skew for the whole run", wholeRun, all, "skew 1-20 at 0 lost 0", func(got, clean event, _ bool) bool {
			// 6000 ms per minute are 100 ms per second
			clean.TS = clean.TS.Add(3*time.Second + time.Duration(clean.Seq-1)*100*time.Millisecond)
			return got == clean
		}},
		{"duplicate", at(record.Duplicate, 5), "[1 2 3 4 5 6 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20]", "duplicate 6-6 at 5 lost 0", nil},
		{"reorder", at(record.Reorder, 5), "[1 2 3 4 5 7 8 6 9 10 11 12 13 14 15 16 17 18 19 20]", "reorder 6-6 at 5 lost 0", nil},
		{"reorder at the end", at(record.Reorder, 18), "[1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 20]", "reorder 19-19 at 18 lost 1", nil},
		{"null island", at(record.NullIsland, 5), all, "null-island 6-10 at 5 lost 0", func(got, clean event, hit bool) bool {
			if hit {
				clean.Lat, clean.Lon = 0, 0
			}
			return got == clean
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := oneDevice()
			out := withFaults(t, cfg, c.rule)
			events, log := parse(t, out.events), parseFaults(t, out.log)
			if got := seqs(events); got != c.seqs {
				t.Errorf("got  %s\nwant %s", got, c.seqs)
			}
			if len(log) != 1 {
				t.Fatalf("log: %s", out.log)
			}
			f := log[0]
			if got := fmt.Sprintf("%s %d-%d at %d lost %d", f.Type, f.FirstSeq, f.LastSeq,
				int(f.Start.Sub(cfg.StartTime).Seconds()), f.Detail.Lost); got != c.log {
				t.Errorf("log: got %s, want %s", got, c.log)
			}
			for _, e := range events {
				hit := e.Seq >= f.FirstSeq && e.Seq <= f.LastSeq
				want := clean[e.Seq-1]
				if c.rule.Type == record.Frozen && hit {
					fix := clean[4]
					want.Lat, want.Lon, want.Speed, want.Heading = fix.Lat, fix.Lon, fix.Speed, fix.Heading
				}
				if ok := c.check; ok != nil && !ok(e, want, hit) || ok == nil && e != want {
					t.Errorf("event %+v, without the fault %+v", e, want)
				}
			}
		})
	}
}

func TestDriftSpread(t *testing.T) {
	cfg := testConfig()
	cfg.Groups = []Group{testGroup("device", 3000)}
	cfg.SimDuration = 60 * time.Second
	rule := at(record.Drift, 0)
	rule.Duration, rule.Tau = seconds(60, 60), 5*time.Second
	out := withFaults(t, cfg, rule)
	truth := parse(t, out.truth)
	var square float64
	n := 0
	for i, e := range parse(t, out.events) {
		if e.Seq == 60 { // long after the start, so at full spread
			d := (e.Lat - truth[i].Lat) * metersPerDegLat
			square += d * d
			n++
		}
	}
	if got := math.Sqrt(square / float64(n)); math.Abs(got/30-1) > 0.05 {
		t.Errorf("spread is %.1f m, want 30", got)
	}
}

func TestHeldEventsWaitForDropout(t *testing.T) {
	// held 6-8 from second 5, dropout 7-11 from second 6
	store, dropout := at(record.StoreForward, 5), at(record.Dropout, 6)
	store.Duration = seconds(3, 3)
	out := withFaults(t, oneDevice(), store, dropout)
	var got []uint64
	for _, e := range parse(t, out.events) {
		got = append(got, e.Seq)
	}
	if want := []uint64{1, 2, 3, 4, 5, 6, 12, 13, 14, 15, 16, 17, 18, 19, 20}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestOverlappingRulesOfOneFault(t *testing.T) {
	first, second, tail := at(record.Jump, 5), at(record.Jump, 7), at(record.Jump, 12)
	second.Index, tail.Index = 1, 2
	second.Distance = Range[float64]{Min: 999, Max: 999}
	alone := withFaults(t, oneDevice(), first, tail)
	both := withFaults(t, oneDevice(), first, second, tail)
	if !bytes.Equal(alone.events, both.events) || !bytes.Equal(alone.log, both.log) {
		t.Error("the rule that started second had an effect")
	}
	if n := len(parseFaults(t, both.log)); n != 2 {
		t.Errorf("%d log entries, want 2", n)
	}
}

func TestFixedTimeSkipsLateDevices(t *testing.T) {
	cfg := testConfig()
	cfg.Groups = []Group{testGroup("device", 10)}
	cfg.RampUp = 10 * time.Second // device-n starts at second n
	log := parseFaults(t, withFaults(t, cfg, at(record.Frozen, 5)).log)
	if len(log) != 6 {
		t.Errorf("%d devices had the fault, want 6: %+v", len(log), log)
	}
}

func TestShareAndDevices(t *testing.T) {
	cfg := testConfig()
	cfg.Groups = []Group{testGroup("device", 5000)}
	rule := at(record.Dropout, 3)
	rule.Share = 0.3
	if n := len(parseFaults(t, withFaults(t, cfg, rule).log)); n < 1400 || n > 1600 {
		t.Errorf("%d of 5000 devices had the fault, want about 1500", n)
	}
	rule.Share, rule.Devices = 1, map[int]bool{7: true, 4000: true}
	log := parseFaults(t, withFaults(t, cfg, rule).log)
	if len(log) != 2 || log[0].ID != "device-7" || log[1].ID != "device-4000" {
		t.Errorf("got %+v", log)
	}
}

func faultyConfig() Config {
	cfg := testConfig()
	cfg.Groups = []Group{testGroup("a", 60), testGroup("b", 40)}
	cfg.Groups[1].ReportEvery = 3 * time.Second
	cfg.SimDuration = 15 * time.Minute
	cfg.RampUp = time.Minute
	return cfg
}

func TestFaultsAreDeterministic(t *testing.T) {
	cfg := faultyConfig()
	cfg.Workers = 1
	want := withFaults(t, cfg, often()...)
	cfg.Workers = 8
	got := withFaults(t, cfg, often()...)
	if !bytes.Equal(got.events, want.events) || !bytes.Equal(got.truth, want.truth) || !bytes.Equal(got.log, want.log) {
		t.Error("the worker count changes the output")
	}

	cfg.Groups[0].Noise, cfg.Groups[1].Noise = &testNoise, &testNoise
	noisy := withFaults(t, cfg, often()...)
	if !bytes.Equal(noisy.truth, want.truth) || !bytes.Equal(noisy.log, want.log) {
		t.Error("noise changes the truth or the fault log")
	}
	if bytes.Equal(noisy.events, want.events) {
		t.Error("noise does not change the events")
	}
}

// With noise off, the log must explain exactly what happened to every report.
func TestFaultLogExplainsEverything(t *testing.T) {
	out := withFaults(t, faultyConfig(), often()...)
	events := lo.GroupBy(parse(t, out.events), func(e event) string { return e.ID })
	truth := lo.GroupBy(parse(t, out.truth), func(e event) string { return e.ID })
	log := lo.GroupBy(parseFaults(t, out.log), func(f fault) string { return f.ID })

	seen := map[string]int{}
	hidden, lost := 0, 0
	for id, reports := range truth {
		sent := map[uint64][]event{}
		for _, e := range events[id] {
			sent[e.Seq] = append(sent[e.Seq], e)
		}
		lostWhileHeld := 0
		var fix *event // last fix before null island
		for _, r := range reports {
			by := map[string]*fault{}
			for i, f := range log[id] {
				if f.FirstSeq <= r.Seq && r.Seq <= f.LastSeq {
					if by[f.Type] != nil {
						t.Fatalf("%s %d: two entries for %s", id, r.Seq, f.Type)
					}
					by[f.Type] = &log[id][i]
					seen[f.Type]++
				}
			}
			if by["fatal"] != nil {
				t.Fatalf("%s took report %d after a fatal error", id, r.Seq)
			}

			got := sent[r.Seq]
			delete(sent, r.Seq)
			copies := 1
			if by["duplicate"] != nil {
				copies = 2
			}
			switch {
			case by["dropout"] != nil:
				if len(got) != 0 {
					t.Fatalf("%s %d was sent during a dropout", id, r.Seq)
				}
				hidden++
			case len(got) == 0:
				if by["store-forward"] == nil && by["reorder"] == nil {
					t.Fatalf("%s %d is missing without a reason", id, r.Seq)
				}
				lostWhileHeld++
			case len(got) != copies || copies == 2 && got[0] != got[1]:
				t.Fatalf("%s %d: %d events, want %d equal ones: %+v", id, r.Seq, len(got), copies, got)
			}

			// Drift is not in the log in numbers, so positions are only checked without it.
			want := r
			want.Mode = ""
			known := by["drift"] == nil
			if f := by["jump"]; f != nil {
				rad := f.Detail.Bearing * math.Pi / 180
				ev := record.Event{Lat: want.Lat, Lon: want.Lon}
				offset(&ev, f.Detail.Distance*math.Cos(rad), f.Detail.Distance*math.Sin(rad))
				want.Lat, want.Lon = ev.Lat, ev.Lon
			}
			if by["frozen"] != nil {
				if fix == nil {
					fix = &event{}
					*fix = want
				}
				known = fix.Mode == ""
				want.Lat, want.Lon, want.Speed, want.Heading = fix.Lat, fix.Lon, fix.Speed, fix.Heading
			} else {
				f := want
				if !known {
					f.Mode = "unknown"
				}
				fix = &f
			}
			if by["null-island"] != nil {
				want.Lat, want.Lon, known = 0, 0, true
			}
			if f := by["skew"]; f != nil {
				want.TS = want.TS.Add(time.Duration(f.Detail.OffsetMs) * time.Millisecond)
			}
			for _, e := range got {
				if !e.TS.Equal(want.TS) || e.Speed != want.Speed || e.Heading != want.Heading {
					t.Fatalf("got %+v, want %+v, faults %v", e, want, lo.Keys(by))
				}
				// distance and bearing are rounded to 1 decimal in the log
				if known && (math.Abs(e.Lat-want.Lat) > 1e-5 || math.Abs(e.Lon-want.Lon) > 1e-5) {
					t.Fatalf("got %+v, want %+v, faults %v", e, want, lo.Keys(by))
				}
			}
		}
		if len(sent) > 0 {
			t.Errorf("%s: events without truth: %v", id, sent)
		}
		logged := lo.SumBy(log[id], func(f fault) int { return f.Detail.Lost })
		if logged != lostWhileHeld {
			t.Errorf("%s: %d held reports were lost, but the log says %d", id, lostWhileHeld, logged)
		}
		lost += logged

		for _, f := range log[id] {
			if f.Type == "fatal" && f.FirstSeq != uint64(len(reports))+1 {
				t.Errorf("%s: fatal error at %d after %d reports", id, f.FirstSeq, len(reports))
			}
		}
	}
	if len(seen) != record.FaultTypes-1 || hidden == 0 || lost == 0 {
		t.Errorf("the run does not cover everything: %v, %d in dropouts, %d lost while held", seen, hidden, lost)
	}
}

// Fatal is left out, as it ends the other faults. So is the lost count, which
// depends on what a dropout takes away.
func TestFaultsAreIndependent(t *testing.T) {
	rules := slices.DeleteFunc(often(), func(f Fault) bool { return f.Type == record.Fatal })
	entries := func(typ record.FaultType, rules ...Fault) []fault {
		log := parseFaults(t, withFaults(t, faultyConfig(), rules...).log)
		log = lo.Filter(log, func(f fault, _ int) bool { return f.Type == typ.String() })
		for i := range log {
			log[i].Detail.Lost = 0
		}
		slices.SortFunc(log, func(a, b fault) int {
			return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.FirstSeq, b.FirstSeq))
		})
		return log
	}
	for _, r := range rules {
		alone, together := entries(r.Type, r), entries(r.Type, rules...)
		if len(alone) < 10 || !slices.Equal(alone, together) {
			t.Errorf("%s: %d entries alone and %d with all others, or they differ", r.Type, len(alone), len(together))
		}
	}
}

func TestFaultsLeaveTruthAlone(t *testing.T) {
	byDevice := func(rules ...Fault) map[string][]event {
		return lo.GroupBy(parse(t, withFaults(t, faultyConfig(), rules...).truth), func(e event) string { return e.ID })
	}
	clean, faulty := byDevice(), byDevice(often()...)
	shorter := 0
	for id, want := range clean {
		got := faulty[id]
		if len(got) < len(want) {
			shorter++
		}
		if !slices.Equal(got, want[:len(got)]) {
			t.Errorf("%s: truth changed", id)
		}
	}
	if shorter == 0 || shorter == len(clean) {
		t.Errorf("%d of %d devices had a fatal error", shorter, len(clean))
	}
}

func TestFaultRates(t *testing.T) {
	cfg := testConfig()
	cfg.Groups = []Group{testGroup("device", 500)}
	cfg.SimDuration = 5 * time.Hour
	cfg.TickDuration = 5 * time.Second
	const hours, reports = 500 * 5, 500 * 5 * 720

	var rules []Fault
	for typ := range record.FaultType(record.FaultTypes) {
		f := at(typ, 0)
		f.Fixed, f.PerHour, f.Probability = false, 6, 0.01
		f.Duration = seconds(60, 540) // 5 minutes on average
		if typ != record.Fatal {
			rules = append(rules, f)
		}
	}
	count := map[string]int{}
	active := map[string]float64{} // hours
	for _, f := range parseFaults(t, withFaults(t, cfg, rules...).log) {
		count[f.Type]++
		active[f.Type] += float64(f.LastSeq-f.FirstSeq+1) * 5 / 3600
	}
	for _, r := range rules {
		name := r.Type.String()
		got := float64(count[name]) / (hours - active[name]) / 6
		if r.single() {
			got = float64(count[name]) / reports / 0.01
		}
		if math.Abs(got-1) > 0.05 {
			t.Errorf("%s starts %.3f times as often as configured", name, got)
		}
	}

	// Fatal errors happen once, so count them over the time devices were alive.
	fatal := at(record.Fatal, 0)
	fatal.Fixed, fatal.PerHour = false, 0.5
	cfg.Groups[0].Count = 5000
	cfg.TickDuration = 30 * time.Second
	out := withFaults(t, cfg, fatal)
	alive := float64(bytes.Count(out.truth, []byte("\n"))) * 30 / 3600
	if got := float64(len(parseFaults(t, out.log))) / alive / 0.5; math.Abs(got-1) > 0.05 {
		t.Errorf("fatal starts %.3f times as often as configured", got)
	}
}

func TestFaultLogOrder(t *testing.T) {
	order := map[string]int{}
	for typ := range record.FaultType(record.FaultTypes) {
		order[typ.String()] = int(typ)
	}
	// Three faults that end in the same tick on both devices, given in another order.
	cfg := testConfig()
	cfg.Groups = []Group{testGroup("device", 2)}
	log := parseFaults(t, withFaults(t, cfg, at(record.NullIsland, 5), at(record.Jump, 5), at(record.Dropout, 5), at(record.Skew, 2)).log)
	var got []string
	for _, f := range log {
		got = append(got, f.ID+" "+f.Type)
	}
	want := []string{"device-0 skew", "device-1 skew",
		"device-0 dropout", "device-0 jump", "device-0 null-island",
		"device-1 dropout", "device-1 jump", "device-1 null-island"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestShowFaults(t *testing.T) {
	cfg := faultyConfig()
	plain := withFaults(t, cfg, often()...)
	cfg.ShowFaults = true
	shown := withFaults(t, cfg, often()...)
	if !bytes.Equal(plain.truth, shown.truth) || !bytes.Equal(plain.log, shown.log) {
		t.Error("show-faults changes the truth or the fault log")
	}
	a, b := bytes.Split(plain.events, []byte("\n")), bytes.Split(shown.events, []byte("\n"))
	if len(a) != len(b) {
		t.Fatalf("%d and %d events", len(a), len(b))
	}
	found := 0
	for i := range a {
		if cut := bytes.Index(b[i], []byte(`,"faults":[`)); cut >= 0 {
			found++
			b[i] = append(b[i][:cut:cut], '}')
		}
		if !bytes.Equal(a[i], b[i]) {
			t.Fatalf("other fields changed: %s and %s", a[i], b[i])
		}
	}
	if found == 0 {
		t.Error("no event lists its faults")
	}
}

// Faults that are still active after Ctrl+C must reach the log.
func TestCancelWritesFaultLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 7500*time.Millisecond)
		defer cancel()
		log := &sink.MemSink{}
		cfg := testConfig(sink.DiscardSink{})
		cfg.SimSpeedup = 1
		cfg.Groups[0].Faults = []Fault{at(record.StoreForward, 5)}
		cfg.FaultLog = &Output{Sink: log}
		if _, err := run(t, ctx, cfg); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("got %v", err)
		}
		got := parseFaults(t, log.Bytes())
		if len(got) != 100 || got[0].LastSeq != 8 || got[0].Detail.Lost != 3 {
			t.Errorf("got %d entries: %s", len(got), log.Bytes())
		}
	})
}
