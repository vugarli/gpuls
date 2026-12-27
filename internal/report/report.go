// Package report describes a finished run, see specs/outputs.md.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"runtime/debug"
	"strings"
	"time"

	"github.com/vugarli/gpuls/internal/record"
	"github.com/vugarli/gpuls/internal/sim"
	"github.com/vugarli/gpuls/internal/sink"
)

// Report is written as JSON. Its fields only get added to, never renamed.
type Report struct {
	Run

	SimulatedSeconds float64 `json:"simulated_seconds"`
	Reports          uint64  `json:"reports"`
	Events           uint64  `json:"events"`
	HeldLost         uint64  `json:"held_lost"`

	TargetRate    *float64 `json:"target_events_per_second"` // null if unthrottled
	AchievedRate  float64  `json:"achieved_events_per_second"`
	BehindSeconds float64  `json:"behind_seconds"`
	DrainSeconds  float64  `json:"drain_seconds"`

	Sinks  []Sink            `json:"sinks"`
	Faults map[string]uint64 `json:"faults"`
}

// Run is what is needed to repeat a run, and how it ended.
type Run struct {
	Version      string   `json:"version"`
	Seed         int      `json:"seed"`
	Checksum     string   `json:"scenario_sha256,omitempty"` // empty without a file
	Flags        []string `json:"flags"`
	RandomFaults string   `json:"random_faults,omitempty"`
	Interrupted  bool     `json:"interrupted"`
}

type Sink struct {
	Name     string   `json:"name"`
	Records  string   `json:"records"` // events, truth or faults
	Sent     uint64   `json:"sent"`
	Failed   uint64   `json:"failed"`
	Dropped  uint64   `json:"dropped"`
	Retries  uint64   `json:"retries"`
	FirstErr string   `json:"first_error,omitempty"`
	Latency  *Latency `json:"latency_ms,omitempty"`
}

// Latency is in milliseconds.
type Latency struct {
	P50 float64 `json:"p50"`
	P95 float64 `json:"p95"`
	P99 float64 `json:"p99"`
	Max float64 `json:"max"`
}

// NewSink describes the delivery to one sink.
func NewSink(name, records string, s sink.Stats) Sink {
	out := Sink{Name: name, Records: records, Sent: s.Sent, Failed: s.Failed, Dropped: s.Dropped, Retries: s.Retries}
	if s.FirstErr != nil {
		out.FirstErr = s.FirstErr.Error()
	}
	if l := s.Latency; l.Requests > 0 {
		ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
		out.Latency = &Latency{P50: ms(l.P50), P95: ms(l.P95), P99: ms(l.P99), Max: ms(l.Max)}
	}
	return out
}

func New(run Run, totals sim.Totals, pace sim.Pace, sinks []Sink) *Report {
	r := &Report{
		Run:              run,
		SimulatedSeconds: pace.Simulated.Seconds(),
		Reports:          totals.Reports, Events: totals.Events, HeldLost: totals.Lost,
		AchievedRate:  rate(totals.Events, pace.Took),
		BehindSeconds: pace.Behind.Seconds(),
		DrainSeconds:  pace.Drain.Seconds(),
		Sinks:         sinks,
		Faults:        map[string]uint64{},
	}
	if pace.Planned > 0 {
		target := rate(totals.Events, pace.Planned)
		r.TargetRate = &target
	}
	for t, n := range totals.Faults {
		r.Faults[record.FaultType(t).String()] = n
	}
	return r
}

func rate(events uint64, over time.Duration) float64 {
	if over <= 0 {
		return 0
	}
	return float64(events) / over.Seconds()
}

// Undelivered counts the records that failed or were dropped.
func (r *Report) Undelivered() uint64 {
	n := uint64(0)
	for _, s := range r.Sinks {
		n += s.Failed + s.Dropped
	}
	return n
}

func (r *Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// WriteText leaves out what is printed when a run starts, such as the seed.
func (r *Report) WriteText(w io.Writer) {
	for _, s := range r.Sinks {
		name := s.Name
		switch s.Records {
		case "truth":
			name = "truth " + name
		case "faults":
			name = "fault-log " + name
		}
		fmt.Fprintf(w, "%s  sent=%d  failed=%d  dropped=%d", name, s.Sent, s.Failed, s.Dropped)
		if l := s.Latency; l != nil {
			fmt.Fprintf(w, "  retries=%d  latency p50=%gms p95=%gms p99=%gms max=%gms", s.Retries, l.P50, l.P95, l.P99, l.Max)
		} else if s.Retries > 0 {
			fmt.Fprintf(w, "  retries=%d", s.Retries)
		}
		fmt.Fprintln(w)
		if s.FirstErr != "" {
			fmt.Fprintf(w, "  first error: %s\n", s.FirstErr)
		}
	}
	fmt.Fprintf(w, "reports=%d  events=%d  lost-while-held=%d\n", r.Reports, r.Events, r.HeldLost)
	target := "none"
	if r.TargetRate != nil {
		target = fmt.Sprintf("%.0f/s", *r.TargetRate)
	}
	fmt.Fprintf(w, "target=%s  achieved=%.0f/s  behind=%.1fs  drain=%.1fs\n", target, r.AchievedRate, r.BehindSeconds, r.DrainSeconds)

	var faults []string
	for t := range record.FaultType(record.FaultTypes) {
		if n := r.Faults[t.String()]; n > 0 {
			faults = append(faults, fmt.Sprintf("%s=%d", t, n))
		}
	}
	if faults != nil {
		fmt.Fprintf(w, "faults  %s\n", strings.Join(faults, "  "))
	}
}

// Version identifies the build.
func Version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" {
		return "unknown"
	}
	return info.Main.Version
}
