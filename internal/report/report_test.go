package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vugarli/gpuls/internal/record"
	"github.com/vugarli/gpuls/internal/sim"
	"github.com/vugarli/gpuls/internal/sink"
)

func sample(planned time.Duration) *Report {
	totals := sim.Totals{Reports: 1000, Events: 900, Lost: 7}
	totals.Faults[record.Jump] = 3
	return New(Run{Version: "v1", Seed: 5, Flags: []string{"--seed=5"}}, totals,
		sim.Pace{Simulated: time.Minute, Planned: planned, Took: 90 * time.Second, Behind: 30 * time.Second, Drain: 1500 * time.Millisecond},
		[]Sink{
			NewSink("http://x?a&b", "events", sink.Stats{Sent: 800, Failed: 60, Dropped: 40, Retries: 2, FirstErr: errors.New("the server answered 500"),
				Latency: sink.Latency{Requests: 9, P50: 1500 * time.Microsecond, P95: 2 * time.Millisecond, P99: 3 * time.Millisecond, Max: 4 * time.Second}}),
			NewSink("file://t", "truth", sink.Stats{Sent: 1000}),
		})
}

func TestText(t *testing.T) {
	var out bytes.Buffer
	sample(time.Minute).WriteText(&out)
	const want = `http://x?a&b  sent=800  failed=60  dropped=40  retries=2  latency p50=1.5ms p95=2ms p99=3ms max=4000ms
  first error: the server answered 500
truth file://t  sent=1000  failed=0  dropped=0
reports=1000  events=900  lost-while-held=7
target=15/s  achieved=10/s  behind=30.0s  drain=1.5s
faults  jump=3
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
	out.Reset()
	if sample(0).WriteText(&out); !strings.Contains(out.String(), "target=none") {
		t.Errorf("an unthrottled run has no target:\n%s", out.String())
	}
}

func TestJSON(t *testing.T) {
	var out bytes.Buffer
	r := sample(0)
	if err := r.WriteJSON(&out); err != nil {
		t.Fatal(err)
	}
	if r.Undelivered() != 100 {
		t.Errorf("%d undelivered", r.Undelivered())
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if target, there := got["target_events_per_second"]; !there || target != nil {
		t.Errorf("target is %v, want null", target)
	}
	first := got["sinks"].([]any)[0].(map[string]any)
	if got["seed"] != 5.0 || got["held_lost"] != 7.0 || got["faults"].(map[string]any)["dropout"] != 0.0 ||
		first["name"] != "http://x?a&b" || first["latency_ms"].(map[string]any)["max"] != 4000.0 {
		t.Errorf("got %s", out.String())
	}
}
