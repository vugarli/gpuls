package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/vugarli/gpuls/internal/report"
	"github.com/vugarli/gpuls/internal/scenario"
	"github.com/vugarli/gpuls/internal/sim"
)

// runError is a problem that came up during a run, as opposed to bad input.
type runError struct{ error }

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "gpulse",
		Short:         "Simulate moving GPS devices and stream their positions",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newRun(), newValidate(), newInit(), newVerify())
	return root
}

func addScenarioFlags(c *cobra.Command) {
	f := c.Flags()
	f.SortFlags = false
	f.StringP("config", "c", "", "scenario `file` (flags override it)")
	for _, k := range scenario.Flags {
		switch k.Name {
		case "sink":
			f.StringArrayP(k.Name, k.Short, nil, k.Usage)
		case "show-faults":
			f.BoolP(k.Name, k.Short, false, k.Usage)
		default:
			f.StringP(k.Name, k.Short, "", k.Usage)
		}
	}
	f.Bool("clean", false, "turn off all noise and faults, also in groups")
}

func loadScenario(c *cobra.Command) (*scenario.Scenario, error) {
	path, err := c.Flags().GetString("config")
	if err != nil {
		return nil, err
	}
	given := map[string][]string{}
	for _, k := range scenario.Flags {
		f := c.Flags().Lookup(k.Name)
		if !f.Changed {
			continue
		}
		if k.Name == "sink" {
			if given[k.Name], err = c.Flags().GetStringArray(k.Name); err != nil {
				return nil, err
			}
		} else {
			given[k.Name] = []string{f.Value.String()}
		}
	}
	clean, err := c.Flags().GetBool("clean")
	if err != nil {
		return nil, err
	}
	return scenario.Load(path, given, clean)
}

func newRun() *cobra.Command {
	var force bool
	c := &cobra.Command{
		Use:   "run",
		Short: "Run a simulation",
		Example: `  gpulse run --bbox 49.75,40.35,49.90,40.45 --sink file://events.jsonl --duration 4m
  gpulse run -c scenario.yaml --speedup max`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			s, err := loadScenario(c)
			if err != nil {
				return err
			}
			specs := s.Sinks
			if s.Truth != nil {
				specs = append(specs, *s.Truth)
			}
			if s.FaultLog != nil {
				specs = append(specs, *s.FaultLog)
			}
			outputs, err := openSinks(specs, s.Report, force)
			if err != nil {
				return err
			}
			s.Config.Sinks = outputs[:len(s.Sinks)]
			rest := outputs[len(s.Sinks):]
			if s.Truth != nil {
				s.Config.Truth, rest = &rest[0], rest[1:]
			}
			if s.FaultLog != nil {
				s.Config.FaultLog = &rest[0]
			}
			engine, err := sim.NewEngine(s.Config)
			if err != nil {
				return errors.Join(err, closeSinks(outputs))
			}
			var reportFile *os.File
			if s.Report != "" {
				// Created now, so that a long run can't end without its report.
				if reportFile, err = os.Create(s.Report); err != nil {
					return errors.Join(err, closeSinks(outputs))
				}
			}
			summary(c, s)
			if err := run(c, s, engine, reportFile); err != nil {
				return runError{err}
			}
			return nil
		},
	}
	addScenarioFlags(c)
	c.Flags().BoolVarP(&force, "force", "f", false, "overwrite existing output files")
	return c
}

// run writes the report to stderr, and to file if that is not nil.
func run(c *cobra.Command, s *scenario.Scenario, engine *sim.Engine, file *os.File) error {
	stop := func() {}
	if s.Config.SimSpeedup > 0 {
		stop = showProgress(c.ErrOrStderr(), engine, progressEvery)
	}
	err := engine.Run(c.Context())
	stop()
	interrupted := errors.Is(err, context.Canceled)
	if interrupted {
		fmt.Fprintln(c.ErrOrStderr(), "interrupted")
	}

	stats := engine.Stats()
	var sinks []report.Sink
	for i, o := range s.Config.Sinks {
		sinks = append(sinks, report.NewSink(o.Name, "events", stats[i]))
	}
	stats = stats[len(sinks):]
	if o := s.Config.Truth; o != nil {
		sinks = append(sinks, report.NewSink(o.Name, "truth", stats[0]))
		stats = stats[1:]
	}
	if o := s.Config.FaultLog; o != nil {
		sinks = append(sinks, report.NewSink(o.Name, "faults", stats[0]))
	}
	r := report.New(report.Run{
		Version: report.Version(), Seed: s.Config.Seed, Checksum: s.Checksum, Flags: givenFlags(c),
		RandomFaults: s.RandomFaults, Interrupted: interrupted,
	}, engine.Totals(), engine.Pace(), sinks)
	r.WriteText(c.ErrOrStderr())
	var reportErr error
	if file != nil {
		reportErr = errors.Join(r.WriteJSON(file), file.Close())
	}

	// Ctrl+C is a normal way to stop; a failed close is not.
	if err != nil && err.Error() == context.Canceled.Error() {
		err = nil
	}
	if n := r.Undelivered(); err == nil && n > 0 {
		err = fmt.Errorf("%d records were not delivered", n)
	}
	return errors.Join(err, reportErr)
}

// givenFlags returns the flags as they were given, but without passwords.
func givenFlags(c *cobra.Command) []string {
	flags := []string{}
	c.Flags().Visit(func(f *pflag.Flag) {
		values := []string{f.Value.String()}
		if list, ok := f.Value.(pflag.SliceValue); ok {
			values = list.GetSlice()
		}
		for _, v := range values {
			flags = append(flags, "--"+f.Name+"="+scenario.HidePassword(v))
		}
	})
	return flags
}

var progressEvery = 10 * time.Second // changed by tests

// showProgress prints a line at every interval, until the returned function is
// called.
func showProgress(w io.Writer, engine *sim.Engine, every time.Duration) (stop func()) {
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(every)
		defer tick.Stop()
		last, at := uint64(0), time.Now()
		for {
			select {
			case <-quit:
				return
			case <-tick.C:
			}
			p, now := engine.Progress(), time.Now()
			fmt.Fprintf(w, "%s  events=%.0f/s  not-delivered=%d  behind=%.1fs\n",
				p.Simulated.Round(time.Second), float64(p.Events-last)/now.Sub(at).Seconds(), p.Undelivered, p.Behind.Seconds())
			last, at = p.Events, now
		}
	}()
	return func() {
		close(quit)
		<-done
	}
}

func newValidate() *cobra.Command {
	c := &cobra.Command{
		Use:     "validate",
		Short:   "Check a scenario without running it",
		Example: "  gpulse validate -c scenario.yaml",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			s, err := loadScenario(c)
			if err != nil {
				return err
			}
			summary(c, s)
			fmt.Fprintln(c.OutOrStdout(), "The scenario is valid.")
			return nil
		},
	}
	addScenarioFlags(c)
	return c
}

// summary prints what is needed to repeat the run, including a random seed.
func summary(c *cobra.Command, s *scenario.Scenario) {
	cfg := s.Config
	speedup := "max"
	if cfg.SimSpeedup > 0 {
		speedup = fmt.Sprintf("%gx", cfg.SimSpeedup)
	}
	w := c.ErrOrStderr()
	fmt.Fprintf(w, "gpulse  seed=%d  start=%s  duration=%s  tick=%s  ramp-up=%s  speedup=%s  workers=%d\n",
		cfg.Seed, cfg.StartTime.Format(time.RFC3339), cfg.SimDuration, cfg.TickDuration, cfg.RampUp, speedup, cfg.Workers)
	for _, g := range s.Groups {
		noise := "off"
		mover := g.Mover
		if g.Route != "" {
			mover += "  route=" + g.Route
		}
		if n := g.Noise; n != nil {
			noise = fmt.Sprintf("%g m for %s, speed %g m/s", n.Sigma, n.Tau, n.SpeedSigma)
		}
		fmt.Fprintf(w, "  %s  count=%d  mover=%s  speed=%g-%g m/s  report-every=%s  noise=%s  faults=%s\n",
			g.Name, g.Count, mover, g.SpeedMin, g.SpeedMax, g.ReportEvery, noise, g.FaultNames())
	}
	if s.RandomFaults != "" {
		fmt.Fprintf(w, "  random faults, to copy into a scenario:\n    faults: %s\n", s.RandomFaults)
	}
}

func newInit() *cobra.Command {
	var force bool
	c := &cobra.Command{
		Use:   "init [file]",
		Short: "Write a starter scenario (default gpulse.yaml)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			path := "gpulse.yaml"
			if len(args) == 1 {
				path = args[0]
			}
			mode := os.O_WRONLY | os.O_CREATE | os.O_EXCL
			if force {
				mode = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
			}
			f, err := os.OpenFile(path, mode, 0o644)
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("%s already exists (use --force to overwrite)", path)
			}
			if err != nil {
				return err
			}
			_, werr := f.WriteString(scenario.Starter)
			if err := errors.Join(werr, f.Close()); err != nil {
				return err
			}
			fmt.Fprintln(c.OutOrStdout(), "Wrote", path)
			return nil
		},
	}
	c.Flags().BoolVarP(&force, "force", "f", false, "overwrite an existing file")
	return c
}
