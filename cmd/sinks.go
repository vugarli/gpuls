package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/vugarli/gpuls/internal/scenario"
	"github.com/vugarli/gpuls/internal/sim"
	"github.com/vugarli/gpuls/internal/sink"
)

// openSinks creates the output files. It looks at all of them first, so that
// one existing file, also that of the report, stops the run before any other is
// created or emptied.
func openSinks(specs []scenario.Sink, report string, force bool) ([]sim.Output, error) {
	var errs []error
	for _, s := range specs {
		if s.File == "" || force {
			continue
		}
		if _, err := os.Lstat(s.File); err == nil {
			errs = append(errs, fmt.Errorf("%s already exists (use --force to overwrite)", s.Address))
		}
	}
	if report != "" && !force {
		if _, err := os.Lstat(report); err == nil {
			errs = append(errs, fmt.Errorf("%s already exists (use --force to overwrite)", report))
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	var out []sim.Output
	for _, s := range specs {
		o := sim.Output{Name: s.Address, Queue: s.Queue, WhenSlow: s.WhenSlow}
		switch {
		case s.File != "":
			f, err := sink.NewFileSink(s.File, force)
			if err != nil {
				// The path can hold a value from the environment, so it is not shown.
				if p := new(os.PathError); errors.As(err, &p) {
					err = p.Err
				}
				return nil, errors.Join(fmt.Errorf("%s: %w", s.Address, err), closeSinks(out))
			}
			o.Sink = f
		case s.HTTP != nil:
			o.Sink = sink.NewHTTPSink(*s.HTTP)
		case s.MQTT != nil:
			o.Sink = sink.NewMQTTSink(*s.MQTT)
		case s.Tile38 != nil:
			o.Sink = sink.NewTile38Sink(*s.Tile38)
		case s.Address == "stdout://":
			o.Sink = sink.NewWriterSink(os.Stdout)
		case s.Address == "discard://":
			o.Sink = sink.DiscardSink{}
		default:
			return nil, errors.Join(fmt.Errorf("no sink for %s", s.Address), closeSinks(out))
		}
		out = append(out, o)
	}
	return out, nil
}

func closeSinks(outputs []sim.Output) error {
	var errs []error
	for _, o := range outputs {
		errs = append(errs, o.Sink.Close())
	}
	return errors.Join(errs...)
}
