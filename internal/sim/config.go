package sim

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"time"

	"github.com/vugarli/gpuls/internal/sink"
)

type Config struct {
	Seed         int
	Entities     uint64
	World        World
	TickDuration time.Duration
	StartTime    time.Time
	SimSpeedup   float64
	SimDuration  time.Duration // 0 means not set

	Mover   MoverFactory
	Workers int

	// belongs to entities
	MaxSpeed float64
	MinSpeed float64

	Sinks []Output

	// How long queued events may still be delivered after a cancel.
	DrainTimeout time.Duration
}

// Output is a sink and how the engine feeds it.
type Output struct {
	Name     string // for reports
	Sink     sink.Sink
	Queue    int // most events waiting for the sink, 0 means sink.DefaultQueue
	WhenSlow sink.WhenSlow
}

func validateWorkers(w int) error {
	if w <= 0 {
		return fmt.Errorf("Number of Workers need to be positive integer")
	}
	return nil
}
func validateSpeed(s float64) error {
	if s < 0 {
		return fmt.Errorf("Speed can't set to negative integer")
	}
	return nil
}
func validateSimSpeedup(s float64) error {
	if s < 0 {
		return fmt.Errorf("SimSpeed can't set to negative integer")
	}
	return nil
}
func validateWorld(w World) error {
	if w.MaxLat == 0 || w.MinLat == 0 || w.MaxLong == 0 || w.MinLong == 0 {
		return fmt.Errorf("Invalid World")
	}
	return nil
}

func (sc Config) validate() error {
	var errs = []error{}

	errs = append(errs, validateWorkers(sc.Workers))
	errs = append(errs, validateWorld(sc.World))
	errs = append(errs, validateSpeed(sc.MaxSpeed))
	errs = append(errs, validateSpeed(sc.MinSpeed))
	errs = append(errs, validateSimSpeedup(sc.SimSpeedup))

	if len(sc.Sinks) == 0 {
		errs = append(errs, fmt.Errorf("Need to configure at least one sink!"))
	}
	for _, o := range sc.Sinks {
		if o.WhenSlow == sink.Drop && sc.SimSpeedup == 0 {
			errs = append(errs, fmt.Errorf("%s: can't drop events in an unthrottled run, it has no target pace", o.Name))
		}
	}
	return errors.Join(errs...)
}

func (sc *Config) applyDefaults() {
	if sc.StartTime.IsZero() {
		sc.StartTime = time.Date(2049, time.June, 30, 13, 30, 0, 0, time.UTC)
	}
	if sc.TickDuration == 0 {
		sc.TickDuration = time.Second
	}
	if sc.Workers == 0 {
		sc.Workers = runtime.NumCPU()
	}
	if sc.MaxSpeed == 0.0 {
		sc.MaxSpeed = 36
	}
	if sc.MinSpeed == 0.0 {
		sc.MinSpeed = 8
	}
	if sc.Mover == nil {
		sc.Mover = WalkRandom(time.Minute * 5)
	}
	if sc.DrainTimeout == 0 {
		sc.DrainTimeout = 10 * time.Second
	}
	sc.Sinks = slices.Clone(sc.Sinks)
	for i := range sc.Sinks {
		if sc.Sinks[i].Queue == 0 {
			sc.Sinks[i].Queue = sink.DefaultQueue
		}
	}
}
