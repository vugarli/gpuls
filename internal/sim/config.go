package sim

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"time"

	"github.com/vugarli/gpuls/internal/sink"
)

// Config describes a run. User-facing defaults and messages live in
// internal/scenario; the checks here only catch mistakes in calling code.
type Config struct {
	Seed         int
	Groups       []Group // in device order
	World        World   // may be empty if no mover needs it
	TickDuration time.Duration
	StartTime    time.Time
	SimSpeedup   float64       // 0 means unthrottled
	SimDuration  time.Duration // 0 means until cancelled
	RampUp       time.Duration // each group starts its devices evenly over this time
	Workers      int           // 0 means one per CPU

	Sinks    []Output
	Truth    *Output // true positions, always as JSON; nil means off
	FaultLog *Output // one record per fault, always as JSON; nil means off

	ShowFaults bool // list the faults that hit an event in the event itself

	// How long queued events may still be delivered after a cancel.
	DrainTimeout time.Duration
}

// Group is a number of devices with the same settings.
type Group struct {
	Name     string
	Count    int
	Mover    MoverFactory
	MinSpeed float64 // m/s
	MaxSpeed float64

	// Time between two reports of a device, a multiple of the tick. 0 means every tick.
	ReportEvery time.Duration

	Noise  *Noise // nil means off
	Faults []Fault
}

// Output is a sink and how the engine feeds it.
type Output struct {
	Name     string // for reports
	Sink     sink.Sink
	Queue    int // most events waiting for the sink, 0 means sink.DefaultQueue
	WhenSlow sink.WhenSlow
}

func (sc Config) validate() error {
	var errs []error
	check := func(ok bool, format string, args ...any) {
		if !ok {
			errs = append(errs, fmt.Errorf(format, args...))
		}
	}

	check(sc.Workers > 0, "workers must be above 0")
	check(sc.TickDuration > 0, "tick must be above 0")
	check(sc.SimSpeedup >= 0, "speedup can't be negative")
	check(sc.SimDuration >= 0, "duration can't be negative")
	check(sc.RampUp >= 0, "ramp-up can't be negative")
	check(sc.World == World{} || sc.World.MinLat < sc.World.MaxLat && sc.World.MinLong < sc.World.MaxLong, "the area is empty")

	check(len(sc.Groups) > 0, "at least one group is needed")
	for _, g := range sc.Groups {
		check(g.Count >= 0, "group %s: count can't be negative", g.Name)
		check(g.Mover != nil, "group %s: a mover is needed", g.Name)
		check(0 <= g.MinSpeed && g.MinSpeed <= g.MaxSpeed, "group %s: speeds must be 0 <= min <= max", g.Name)
		check(g.ReportEvery > 0 && sc.TickDuration > 0 && g.ReportEvery%sc.TickDuration == 0,
			"group %s: the report interval must be a multiple of the tick", g.Name)
		check(g.Noise == nil || g.Noise.Sigma >= 0 && g.Noise.SpeedSigma >= 0 && g.Noise.Tau > 0,
			"group %s: noise needs sigmas of at least 0 and a tau above 0", g.Name)
		for _, f := range g.Faults {
			check(f.valid(), "group %s: invalid fault rule %+v", g.Name, f)
		}
	}

	check(len(sc.Sinks) > 0, "at least one sink is needed")
	for _, o := range sc.Sinks {
		check(o.WhenSlow != sink.Drop || sc.SimSpeedup > 0,
			"%s: can't drop events in an unthrottled run, it has no target pace", o.Name)
	}
	check(sc.Truth == nil || sc.Truth.WhenSlow == sink.Wait, "truth can't drop records, an incomplete reference is misleading")
	check(sc.FaultLog == nil || sc.FaultLog.WhenSlow == sink.Wait, "the fault log can't drop records, an incomplete reference is misleading")
	return errors.Join(errs...)
}

func (sc *Config) applyDefaults() {
	if sc.Workers == 0 {
		sc.Workers = runtime.NumCPU()
	}
	if sc.DrainTimeout == 0 {
		sc.DrainTimeout = 10 * time.Second
	}
	sc.Groups = slices.Clone(sc.Groups)
	for i := range sc.Groups {
		if sc.Groups[i].ReportEvery == 0 {
			sc.Groups[i].ReportEvery = sc.TickDuration
		}
	}
	sc.Sinks = slices.Clone(sc.Sinks)
	for i := range sc.Sinks {
		if sc.Sinks[i].Queue == 0 {
			sc.Sinks[i].Queue = sink.DefaultQueue
		}
	}
	for _, o := range []**Output{&sc.Truth, &sc.FaultLog} {
		if *o != nil && (*o).Queue == 0 {
			withQueue := **o
			withQueue.Queue = sink.DefaultQueue
			*o = &withQueue
		}
	}
}
