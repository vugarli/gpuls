package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/vugarli/gpuls/internal/sim"
	"github.com/vugarli/gpuls/internal/sink"
)

func newSinks(specs []string) ([]sim.Output, error) {
	if len(specs) == 0 {
		return nil, errors.New("at least one --sink is required")
	}
	var out []sim.Output
	var errs []error
	seen := map[string]bool{}
	for _, spec := range specs {
		var s sink.Sink
		scheme, rest, _ := strings.Cut(spec, "://")
		switch {
		case seen[spec]:
			errs = append(errs, fmt.Errorf("--sink %q is listed twice", spec))
		case scheme == "file" && rest != "":
			s = sink.NewFileSink(rest)
		case spec == "stdout://":
			s = sink.NewWriterSink(os.Stdout)
		case spec == "discard://":
			s = sink.DiscardSink{}
		case scheme == "http", scheme == "https", scheme == "mqtt", scheme == "mqtts", scheme == "tile38":
			errs = append(errs, fmt.Errorf("--sink %q: this sink is not implemented yet", spec))
		default:
			errs = append(errs, fmt.Errorf("--sink %q: use file://path, stdout:// or discard://", spec))
		}
		seen[spec] = true
		if s != nil {
			out = append(out, sim.Output{Name: spec, Sink: s})
		}
	}
	return out, errors.Join(errs...)
}
