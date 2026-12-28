package scenario

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vugarli/gpuls/internal/record"
	"github.com/vugarli/gpuls/internal/sim"
	"github.com/vugarli/gpuls/internal/sink"
)

const base = "bbox: \"49.75,40.35,49.90,40.45\"\nsink: stdout://\n" // two lines

// load writes text to demo.yaml in an empty working directory and loads it.
func load(t *testing.T, text string, flags map[string][]string) (*Scenario, error) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.WriteFile("demo.yaml", []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load("demo.yaml", flags, false)
}

func mustLoad(t *testing.T, text string, flags map[string][]string) *Scenario {
	t.Helper()
	s, err := load(t, text, flags)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDefaults(t *testing.T) {
	s := mustLoad(t, base, nil)
	want := []Group{{Name: "device", Count: 100, Mover: "random", SpeedMin: 8, SpeedMax: 36, Limits: sim.Limits{Accel: 2.5, Brake: 4, Turn: 3},
		TurnEvery: 5 * time.Minute, ReportEvery: time.Second, Noise: &sim.Noise{Sigma: 4, Tau: 30 * time.Second, SpeedSigma: 0.2}}}
	if !reflect.DeepEqual(s.Groups, want) {
		t.Errorf("got %+v", s.Groups)
	}
	c := s.Config
	if c.TickDuration != 100*time.Millisecond || c.SimDuration != time.Minute || c.RampUp != 0 || c.SimSpeedup != 1 ||
		c.StartTime.Format(time.RFC3339) != "2049-06-30T13:30:00Z" {
		t.Errorf("got %+v", c)
	}
	if !reflect.DeepEqual(s.Sinks, []Sink{{Address: "stdout://", Queue: sink.DefaultQueue}}) {
		t.Errorf("got %+v", s.Sinks)
	}

	if s := mustLoad(t, base+"tick: 5s", nil); s.Groups[0].ReportEvery != 5*time.Second {
		t.Errorf("report-every is %v with a tick of 5s", s.Groups[0].ReportEvery)
	}
	if s := mustLoad(t, base+"tick: 7s", nil); s.Groups[0].TurnEvery != 301*time.Second {
		t.Errorf("turn-every is %v with a tick of 7s, want 5m1s", s.Groups[0].TurnEvery)
	}
}

func TestGroupsOverrideTopLevel(t *testing.T) {
	s := mustLoad(t, base+`
speed-max: 20
report-every: 2s
groups:
  - {name: taxis, count: 9}
  - {name: trucks, count: 1, speed-max: 14, accel-max: 1.2, report-every: 10s, turn-every: 1m, noise: city}
noise: off
`, map[string][]string{"speed-max": {"30"}, "speed-min": {"5"}})
	want := []Group{
		{Name: "taxis", Count: 9, Mover: "random", Limits: sim.Limits{Accel: 2.5, Brake: 4, Turn: 3},
			SpeedMin: 5, SpeedMax: 30, TurnEvery: 5 * time.Minute, ReportEvery: 2 * time.Second},
		{Name: "trucks", Count: 1, Mover: "random", Limits: sim.Limits{Accel: 1.2, Brake: 4, Turn: 3},
			SpeedMin: 5, SpeedMax: 14, TurnEvery: time.Minute, ReportEvery: 10 * time.Second,
			Noise: &sim.Noise{Sigma: 15, Tau: 20 * time.Second, SpeedSigma: 0.2}},
	}
	if !reflect.DeepEqual(s.Groups, want) {
		t.Errorf("got  %+v\nwant %+v", s.Groups, want)
	}
}

func TestFlagsOverrideFile(t *testing.T) {
	s := mustLoad(t, base+"seed: 1\nduration: nonsense", map[string][]string{
		"seed": {"7"}, "duration": {"5m"}, "sink": {"discard://", "file://a.jsonl"},
	})
	if s.Config.Seed != 7 || s.Config.SimDuration != 5*time.Minute {
		t.Errorf("got %+v", s.Config)
	}
	if len(s.Sinks) != 2 || s.Sinks[0].Address != "discard://" || s.Sinks[1].File != "a.jsonl" {
		t.Errorf("--sink must replace the list, got %+v", s.Sinks)
	}
}

func TestSinkSettings(t *testing.T) {
	s := mustLoad(t, `
bbox: "-10,0,0,10"   # 0 is a normal coordinate
sink:
  - stdout://
  - {to: "discard://", queue: 5, when-slow: drop}
`, nil)
	want := []Sink{{Address: "stdout://", Queue: sink.DefaultQueue}, {Address: "discard://", Queue: 5, WhenSlow: sink.Drop}}
	if !reflect.DeepEqual(s.Sinks, want) {
		t.Errorf("got %+v", s.Sinks)
	}
}

func TestHTTPSink(t *testing.T) {
	t.Setenv("GPULSE_TOKEN", "hunter2")
	t.Setenv("GPULSE_BATCH", "7")
	s := mustLoad(t, `
bbox: "1,1,2,2"
sink:
  - http://localhost:8080/ingest
  - to: https://bob:pw@example.test/${GPULSE_TOKEN}
    batch: ${GPULSE_BATCH}
    flush: 2s
    connections: 3
    timeout: 4s
    retries: 0
    headers: {authorization: "Bearer ${GPULSE_TOKEN}"}
`, nil)
	want := []Sink{
		{Address: "http://localhost:8080/ingest", Queue: sink.DefaultQueue, HTTP: &sink.HTTPConfig{
			URL: "http://localhost:8080/ingest", Header: http.Header{}, Batch: 500, Flush: time.Second, Connections: 8, Timeout: 10 * time.Second, Retries: 3}},
		{Address: "https://bob:xxxxx@example.test/${GPULSE_TOKEN}", Queue: sink.DefaultQueue, HTTP: &sink.HTTPConfig{
			URL: "https://bob:pw@example.test/hunter2", Header: http.Header{"Authorization": {"Bearer hunter2"}},
			Batch: 7, Flush: 2 * time.Second, Connections: 3, Timeout: 4 * time.Second}},
	}
	want[1].HTTP.Secrets = s.Sinks[1].HTTP.Secrets
	if !reflect.DeepEqual(s.Sinks, want) {
		t.Errorf("got %+v and %+v", s.Sinks[0].HTTP, s.Sinks[1].HTTP)
	}
	if got := strings.NewReplacer(want[1].HTTP.Secrets...).Replace("a hunter2 b"); got != "a ${GPULSE_TOKEN} b" {
		t.Errorf("secrets are shown as %q", got)
	}
}

func TestMQTTSink(t *testing.T) {
	t.Setenv("GPULSE_PASS", "hunter2")
	s := mustLoad(t, `
bbox: "1,1,2,2"
groups: [{name: taxis, count: 3}, {name: trucks, count: 2}]
sink:
  - mqtt://localhost/fleet/{group}/{id}
  - {to: "mqtts://bob:p%40w@[::1]:99/all", qos: 0, connections: 4}
truth: {to: "mqtts://example.test/truth", username: ann, password: "${GPULSE_PASS}"}
`, nil)
	groups := []sink.DeviceGroup{{Name: "taxis", Count: 3}, {Name: "trucks", Count: 2}}
	want := []*sink.MQTTConfig{
		{Host: "localhost:1883", Topic: "fleet/{group}/{id}", QoS: 1, Connections: 1, Groups: groups},
		{Host: "[::1]:99", TLS: true, Topic: "all", Connections: 4, Username: "bob", Password: "p@w", Groups: groups},
		{Host: "example.test:8883", TLS: true, Topic: "truth", QoS: 1, Connections: 1, Username: "ann", Password: "hunter2", Groups: groups,
			Secrets: []string{"hunter2", "${GPULSE_PASS}"}},
	}
	for i, got := range []*sink.MQTTConfig{s.Sinks[0].MQTT, s.Sinks[1].MQTT, s.Truth.MQTT} {
		if !reflect.DeepEqual(got, want[i]) {
			t.Errorf("got  %+v\nwant %+v", got, want[i])
		}
	}
	if s.Sinks[1].Address != "mqtts://bob:xxxxx@[::1]:99/all" {
		t.Errorf("shown as %s", s.Sinks[1].Address)
	}
}

func TestTile38Sink(t *testing.T) {
	t.Setenv("GPULSE_PASS", "hunter2")
	s := mustLoad(t, `
bbox: "1,1,2,2"
sink:
  - tile38://localhost/fleet
  - tile38://:p%40w@[::1]:99/all/{group}
  - {to: "tile38://example.test/fleet", password: "${GPULSE_PASS}", batch: 7, flush: 2s, connections: 3, timeout: 4s, retries: 0}
`, nil)
	want := []*sink.Tile38Config{
		{Host: "localhost:9851", Key: "fleet", Batch: 500, Flush: time.Second, Connections: 8, Timeout: 10 * time.Second, Retries: 3},
		{Host: "[::1]:99", Key: "all/{group}", Password: "p@w", Batch: 500, Flush: time.Second, Connections: 8, Timeout: 10 * time.Second, Retries: 3},
		{Host: "example.test:9851", Key: "fleet", Password: "hunter2", Batch: 7, Flush: 2 * time.Second, Connections: 3, Timeout: 4 * time.Second,
			Secrets: []string{"hunter2", "${GPULSE_PASS}"}},
	}
	for i, w := range want {
		if got := s.Sinks[i].Tile38; !reflect.DeepEqual(got, w) {
			t.Errorf("got  %+v\nwant %+v", got, w)
		}
	}
	if s.Sinks[1].Address != "tile38://:xxxxx@[::1]:99/all/{group}" {
		t.Errorf("shown as %s", s.Sinks[1].Address)
	}
}

func TestNoiseSetting(t *testing.T) {
	noise := func(text string) sim.Noise {
		t.Helper()
		n := mustLoad(t, base+text, nil).Config.Groups[0].Noise
		if n == nil {
			t.Fatalf("%q turns noise off", text)
		}
		return *n
	}
	if got := noise("noise: phone"); got != (sim.Noise{Sigma: 6, Tau: 20 * time.Second, SpeedSigma: 0.2}) {
		t.Errorf("phone: got %+v", got)
	}
	if got := noise("noise: {sigma: 0, speed-sigma: 1.5}"); got != (sim.Noise{Tau: 30 * time.Second, SpeedSigma: 1.5}) {
		t.Errorf("numbers: got %+v", got)
	}
}

func TestClean(t *testing.T) {
	const groups = "faults: random\ngroups: [{name: a, count: 1}, {name: b, count: 1, noise: city, faults: {fatal: {at: 1s}}}]"
	mustLoad(t, base+groups, nil) // leaves demo.yaml in the working directory
	s, err := Load("demo.yaml", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range s.Config.Groups {
		if g.Noise != nil {
			t.Errorf("group %s still has noise", g.Name)
		}
		if g.Faults != nil {
			t.Errorf("group %s still has faults", g.Name)
		}
	}
	if _, err := load(t, base+"noise: loud", nil); err == nil {
		t.Fatal("expected an error")
	} else if _, clean := Load("demo.yaml", nil, true); clean == nil || clean.Error() != err.Error() {
		t.Errorf("clean must not hide mistakes, got %v", clean)
	}
}

// A fleet that only follows routes needs no bbox.
func TestRoutes(t *testing.T) {
	s := mustLoad(t, `
sink: stdout://
mover: route
routes:
  depot-loop:
    points:
      - {at: "49.8372,40.3701", stop: 5m}
      - {at: "49.8671,40.4093", speed-limit: 8}
  parked: {end: park, points: [{at: "-10,5"}]}
brake-max: 3
`, map[string][]string{"route": {"depot-loop"}})
	if g := s.Groups[0]; g.Mover != "route" || g.Route != "depot-loop" || g.Limits != (sim.Limits{Accel: 2.5, Brake: 3, Turn: 3}) {
		t.Errorf("got %+v", g)
	}

	l := &loader{}
	root, err := l.parse([]byte("routes: {r: {end: reverse, points: [{at: \"1,2\", stop: 5m}, {at: \"3,-4\", speed-limit: 8}]}}"))
	if err != nil {
		t.Fatal(err)
	}
	got := l.routes(l.section(value{node: root}, []string{"routes"}))["r"].val
	want := sim.Route{End: sim.Reverse, Points: []sim.Waypoint{{Lon: 1, Lat: 2, Stop: 5 * time.Minute}, {Lon: 3, Lat: -4, SpeedLimit: 8}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestTruthSetting(t *testing.T) {
	if s := mustLoad(t, base, nil); s.Truth != nil {
		t.Errorf("truth must be off by default, got %+v", s.Truth)
	}
	if s := mustLoad(t, base+"truth: {to: \"file://t.jsonl\", queue: 7}", nil); *s.Truth != (Sink{Address: "file://t.jsonl", File: "t.jsonl", Queue: 7}) {
		t.Errorf("got %+v", s.Truth)
	}
	if s := mustLoad(t, base+"truth: discard://", map[string][]string{"truth": {"file://t.jsonl"}}); s.Truth.File != "t.jsonl" {
		t.Errorf("got %+v", s.Truth)
	}
}

func TestFaultSettings(t *testing.T) {
	s := mustLoad(t, base+`
faults:
  dropout: {per-hour: 0.5, duration: 1m}
  skew: {ms-per-minute: 3}
  reorder: {probability: 0.1, delay: 3..4}
  frozen:
    - {at: 10m, duration: 5m, devices: [taxis-7]}
    - {at: 30m, group: trucks, share: 0.3}
groups:
  - {name: taxis, count: 9}
  - {name: trucks, count: 1}
  - {name: quiet, count: 1, faults: {}}
  - {name: own, count: 3, faults: {jump: {per-hour: 1, distance: 5, devices: [own-0, own-2]}}}
`, nil)
	type span = sim.Range[time.Duration]
	common := []sim.Fault{
		{Type: record.Dropout, Share: 1, PerHour: 0.5, Duration: span{Min: time.Minute, Max: time.Minute}},
		{},
		{Type: record.Skew, Share: 1, WholeRun: true, Duration: span{Min: time.Minute, Max: 10 * time.Minute},
			Offset: span{Min: -5 * time.Second, Max: 5 * time.Second}, MsPerMinute: 3},
		{Type: record.Reorder, Share: 1, Probability: 0.1, Delay: sim.Range[int]{Min: 3, Max: 4}},
	}
	with := func(frozen sim.Fault) []sim.Fault {
		all := append([]sim.Fault{}, common...)
		all[1] = frozen
		return all
	}
	want := [][]sim.Fault{
		with(sim.Fault{Type: record.Frozen, Share: 1, Fixed: true, At: 10 * time.Minute,
			Duration: span{Min: 5 * time.Minute, Max: 5 * time.Minute}, Devices: map[int]bool{7: true}}),
		with(sim.Fault{Type: record.Frozen, Index: 1, Share: 0.3, Fixed: true, At: 30 * time.Minute,
			Duration: span{Min: 10 * time.Second, Max: 5 * time.Minute}}),
		nil,
		{{Type: record.Jump, Share: 1, PerHour: 1, Duration: span{Min: time.Second, Max: 5 * time.Second},
			Distance: sim.Range[float64]{Min: 5, Max: 5}, Devices: map[int]bool{0: true, 2: true}}},
	}
	for i, g := range s.Config.Groups {
		if !reflect.DeepEqual(g.Faults, want[i]) {
			t.Errorf("%s:\ngot  %+v\nwant %+v", g.Name, g.Faults, want[i])
		}
	}
}

func TestRandomFaults(t *testing.T) {
	s := mustLoad(t, base+"seed: 5\nfaults: random\ngroups: [{name: a, count: 1}, {name: b, count: 1, faults: random}]", nil)
	faults := s.Config.Groups[0].Faults
	if len(faults) != record.FaultTypes || !reflect.DeepEqual(faults, s.Config.Groups[1].Faults) {
		t.Errorf("groups must share all faults, got %+v", s.Groups)
	}
	for _, f := range faults {
		if f.PerHour > 2 || f.Probability > 0.01 || f.Type == record.Fatal && f.PerHour > 0.05 || f.PerHour+f.Probability == 0 {
			t.Errorf("out of range: %+v", f)
		}
	}
	// The printed values must give the same run.
	if again := mustLoad(t, base+"faults: "+s.RandomFaults, nil); !reflect.DeepEqual(again.Config.Groups[0].Faults, faults) {
		t.Errorf("%s gives %+v", s.RandomFaults, again.Config.Groups[0].Faults)
	}
	if other := mustLoad(t, base+"seed: 6\nfaults: random", nil); other.RandomFaults == s.RandomFaults {
		t.Error("the seed does not change the likelihoods")
	}
}

func TestProblems(t *testing.T) {
	for _, c := range []struct {
		name, text string
		flags      map[string][]string
		want       string // all lines of the error
	}{
		{"three mistakes, in file order", base + "tick: 0\nspeedmax: 3\ngroups:\n  - {name: a, count: 1}\n  - name: b\n    count: 1\n    speed-max: -3\n", nil,
			"demo.yaml:3: tick: 0 must be above 0\n" +
				"demo.yaml:4: speedmax: unknown key\n" +
				"demo.yaml:9: groups[1].speed-max: -3 must be above 0"},
		{"missing keys", "seed: 1", nil,
			"demo.yaml: bbox: is needed by the random mover\ndemo.yaml: sink: at least one is needed"},
		{"empty file", "# nothing\n", nil,
			"demo.yaml: bbox: is needed by the random mover\ndemo.yaml: sink: at least one is needed"},
		{"not a mapping, with flags", "- 1", map[string][]string{"seed": {"1"}},
			"demo.yaml:1: scenario: must be a list of keys and values"},
		{"syntax", "a: [", nil, "demo.yaml:1: did not find expected node content"},
		{"two documents", base + "---\nseed: 1", nil, "demo.yaml:3: only one YAML document is allowed"},
		{"twice", base + "seed: 1\nseed: 2", nil, "demo.yaml:4: seed: is given twice"},
		{"no value", base + "seed:", nil, "demo.yaml:3: seed: has no value"},
		{"list for a single value", base + "seed: [1]", nil, "demo.yaml:3: seed: must be a single value"},
		{"tile38 settings", "bbox: \"1,1,2,2\"\nsink:\n  - tile38://x\n  - tile38://:9851/a\n  - tile38://x/{id}\n  - tile38://bob:hunter2@x/a\n  - {to: \"tile38://x/a\", batch: 0, qos: 1}\ntruth: tile38://x/a", nil,
			"demo.yaml:3: sink[0]: needs the key of a collection, like tile38://localhost:9851/fleet\n" +
				"demo.yaml:4: sink[1]: needs a server, like tile38://localhost:9851/fleet\n" +
				"demo.yaml:5: sink[2]: has {id} in the key, but only {group} can be filled in\n" +
				"demo.yaml:6: sink[3]: has a username, but Tile38 only takes a password, like tile38://:password@localhost:9851/fleet\n" +
				"demo.yaml:7: sink[4].batch: 0 must be at least 1\n" +
				"demo.yaml:7: sink[4].qos: is not a setting of this kind of sink\n" +
				"demo.yaml:8: truth: can't go to Tile38, which only takes events"},
		{"mqtt settings", "bbox: \"1,1,2,2\"\nsink:\n  - mqtt://x\n  - mqtt://:1883/a\n  - mqtt://x:99999/a\n  - mqtt://x/a/+\n  - mqtt://x/{name}/{id}\n  - {to: \"mqtt://u:hunter2@x/a\", qos: 2, connections: 0, batch: 5}\n  - {to: \"http://x\", qos: 1}\n  - {to: \"mqtt://x/a\", username: bob}\n  - {to: \"mqtt://x/a\", password: hunter2}", nil,
			"demo.yaml:3: sink[0]: needs a topic, like mqtt://localhost:1883/fleet/{id}\n" +
				"demo.yaml:4: sink[1]: needs a server, like mqtt://localhost:1883/fleet/{id}\n" +
				"demo.yaml:5: sink[2]: needs a server, like mqtt://localhost:1883/fleet/{id}\n" +
				"demo.yaml:6: sink[3]: has + or # in the topic, which is only for subscribing\n" +
				"demo.yaml:7: sink[4]: has {name} in the topic, but only {id} and {group} can be filled in\n" +
				"demo.yaml:8: sink[5].qos: 2 must be at most 1\n" +
				"demo.yaml:8: sink[5].connections: 0 must be at least 1\n" +
				"demo.yaml:8: sink[5].batch: is not a setting of this kind of sink\n" +
				"demo.yaml:9: sink[6].qos: is not a setting of this kind of sink\n" +
				"demo.yaml:11: sink[8].password: needs a username too"},
		{"mover", base + "mover: rout", nil, "demo.yaml:3: mover: rout must be random, route or still"},
		{"still without an area", "sink: stdout://\nmover: still", nil, "demo.yaml: bbox: is needed by the still mover"},
		{"route references", base + "routes: {a: {end: park, points: [{at: \"1,1\"}]}}\ngroups:\n  - {name: a, count: 1, mover: route}\n  - {name: b, count: 1, mover: route, route: b}\n  - {name: c, count: 1, mover: route, route: a}", nil,
			"demo.yaml:5: groups[0].mover: route needs a route\n" +
				"demo.yaml:6: groups[1].route: b is not the name of a route"},
		{"routes", base + `mover: route
route: a
routes:
  a: {points: [{at: "1,1"}, {at: "1,1"}]}
  b: {end: stop}
  c: {points: []}
  d:
    points:
      - {at: "1;1", stop: -1s}
      - {speed-limit: 0}
      - {at: "0,90", speed: 3}
  e: {end: reverse, points: {at: "1,1"}}
`, nil,
			"demo.yaml:6: routes.a.points: need at least two different points, or end: park\n" +
				"demo.yaml:7: routes.b.end: stop must be loop, reverse or park\n" +
				"demo.yaml:7: routes.b: needs points\n" +
				"demo.yaml:8: routes.c.points: must not be empty\n" +
				"demo.yaml:11: routes.d.points[0].at: 1;1 must be two numbers, lon,lat\n" +
				"demo.yaml:11: routes.d.points[0].stop: -1s must not be negative\n" +
				"demo.yaml:12: routes.d.points[1]: needs a place in at\n" +
				"demo.yaml:12: routes.d.points[1].speed-limit: 0 must be above 0\n" +
				"demo.yaml:13: routes.d.points[2].speed: unknown key\n" +
				"demo.yaml:13: routes.d.points[2].at: 0,90 must have a longitude from -180 to 180, and a latitude between -90 and 90 that is not a pole\n" +
				"demo.yaml:14: routes.e.points: need at least two different points, or end: park"},
		{"flag", base, map[string][]string{"tick": {"abc"}}, "--tick: abc must be a time like 100ms, 30s or 5m"},
		{"start", base + "start: yesterday", nil, "demo.yaml:3: start: yesterday must be an RFC 3339 time, like 2030-01-01T06:00:00Z"},

		{"report not a multiple of tick", base + "report-every: 250ms", nil,
			"demo.yaml:3: report-every: 250ms must be a multiple of tick, which is 100ms"},
		{"turn not a multiple of tick", base + "turn-every: 250ms", nil,
			"demo.yaml:3: turn-every: 250ms must be a multiple of tick, which is 100ms"},
		{"fault rate too high for the tick", base + "duration: 1h\ntick: 1m\nfaults:\n  jump: {per-hour: 6}\n  frozen: {per-hour: 6.1}", nil,
			"demo.yaml:7: faults.frozen.per-hour: 6.1 must be at most 6 with a tick of 1m"},
		{"random faults with a long tick", base + "duration: 1h\ntick: 4m\nfaults: random", nil,
			"demo.yaml:5: faults: random needs a tick of at most 3m"},
		{"tick does not divide the default", base + "tick: 300ms", nil,
			"demo.yaml:3: tick: 300ms must divide report-every, which is 1s by default"},
		{"duration below tick", base + "duration: 50ms", nil,
			"demo.yaml:3: duration: 50ms must be 0 or at least one tick, which is 100ms"},
		{"tick above default duration", base + "tick: 5m", nil,
			"demo.yaml:3: tick: 5m must not be longer than duration, which is 1m by default"},
		{"ramp-up", base + "ramp-up: 1m", nil, "demo.yaml:3: ramp-up: 1m must be shorter than duration, which is 1m"},
		{"speeds, reported once for all groups", base + "speed-max: 5\ngroups: [{name: a, count: 1}, {name: b, count: 1}]", nil,
			"demo.yaml:3: speed-max: 5 must be at least speed-min, which is 8"},
		{"speed-min alone", base + "speed-min: 50", nil,
			"demo.yaml:3: speed-min: 50 must be at most speed-max, which is 36 by default"},

		{"entities with groups", base + "groups: [{name: a, count: 1}]", map[string][]string{"entities": {"5"}},
			"--entities: 5 is not allowed together with groups"},
		{"group basics", base + "groups:\n  - {count: 1}\n  - {name: a}\n  - {name: a b, count: 1}\n  - {name: a, count: 1}\n  - x", nil,
			"demo.yaml:4: groups[0]: needs a name\n" +
				"demo.yaml:5: groups[1]: needs a count\n" +
				"demo.yaml:6: groups[2].name: a b must only use letters, digits, - and _\n" +
				"demo.yaml:7: groups[3].name: a is already the name of another group\n" +
				"demo.yaml:8: groups[4]: must be a list of keys and values"},
		{"no devices", base + "groups: [{name: a, count: 0}]", nil, "demo.yaml:3: groups: need at least one device in total"},
		{"too many", base + "groups: [{name: a, count: 9000000}, {name: b, count: 9000000}]", nil,
			"demo.yaml:3: groups[1].count: 9000000 makes more than 10000000 devices in total"},

		{"bbox at a pole", "sink: stdout://\nbbox: \"0,0,10,90\"", nil,
			"demo.yaml:2: bbox: 0,0,10,90 must have longitudes from -180 to 180, and latitudes between -90 and 90 without touching a pole"},
		{"bbox swapped", "sink: stdout://\nbbox: \"40,49,39,50\"", nil,
			"demo.yaml:2: bbox: 40,49,39,50 must have each minimum below its maximum, as minLon,minLat,maxLon,maxLat"},

		{"sinks", "bbox: \"1,1,2,2\"\nsink:\n  - file://a.jsonl\n  - file://./a.jsonl\n  - file://demo.yaml\n  - file://no/a\n  - tile38://x/a\n  - kafka://x\n  - {queue: 0}", nil,
			"demo.yaml:4: sink[1]: file://./a.jsonl is already in use, two outputs can't share it\n" +
				"demo.yaml:5: sink[2]: file://demo.yaml is already in use, two outputs can't share it\n" +
				"demo.yaml:6: sink[3]: file://no/a is in a folder that does not exist\n" +
				"demo.yaml:8: sink[5]: kafka://x must be file://path, http://, https://, mqtt://, mqtts://, tile38://, stdout:// or discard://\n" +
				"demo.yaml:9: sink[6].queue: 0 must be at least 1\n" +
				"demo.yaml:9: sink[6]: needs an address in to"},
		{"http settings", "bbox: \"1,1,2,2\"\nsink:\n  - http://\n  - {to: \"discard://\", batch: 5}\n  - to: https://u:hunter2@x\n    batch: 0\n    flush: 0\n    retries: 101\n    headers: {\"a b\": x, X-A: \"1\", x-a: \"2\", X-B: \"${GPULSE_UNSET}\", X-C: \"a\\nb\"}\n  - {to: \"http://${GPULSE_UNSET}/\"}", nil,
			"demo.yaml:3: sink[0]: needs a server, like http://localhost:8080/path\n" +
				"demo.yaml:4: sink[1].batch: is not a setting of this kind of sink\n" +
				"demo.yaml:6: sink[2].batch: 0 must be at least 1\n" +
				"demo.yaml:7: sink[2].flush: 0 must be above 0\n" +
				"demo.yaml:8: sink[2].retries: 101 must be at most 100\n" +
				"demo.yaml:9: sink[2].headers.a b: is not a valid header name\n" +
				"demo.yaml:9: sink[2].headers.x-a: is given twice\n" +
				"demo.yaml:9: sink[2].headers.X-B: ${GPULSE_UNSET} is not set in the environment\n" +
				"demo.yaml:9: sink[2].headers.X-C: has a character that a header can't contain\n" +
				"demo.yaml:10: sink[3].to: ${GPULSE_UNSET} is not set in the environment"},
		{"report", base + "truth: file://r.json\nreport: r.json", nil, "demo.yaml:4: report: r.json is already in use, two outputs can't share it"},
		{"noise preset", base + "noise: loud", nil,
			"demo.yaml:3: noise: loud must be off, survey, tracker, phone, city, or settings like {sigma: 4, tau: 30s}"},
		{"noise numbers", base + "noise: {sigma: -1, tau: 0, spread: 2}", nil,
			"demo.yaml:3: noise.spread: unknown key\n" +
				"demo.yaml:3: noise.sigma: -1 must be a number from 0 to 10000\n" +
				"demo.yaml:3: noise.tau: 0 must be above 0"},
		{"faults", base + `faults:
  dropuot: {per-hour: 1}
  dropout: {duration: 10s}
  fatal: {per-hour: 1, at: 1m, duration: 5s}
  duplicate: {probability: 2, share: 0}
  reorder: {probability: 0.1, delay: 1..3}
  jump: [{at: 1m, distance: 9..3}, {at: 1m, duration: 3}]
  skew: {duration: 1m}
`, nil,
			"demo.yaml:4: faults.dropuot: unknown key\n" +
				"demo.yaml:5: faults.dropout: needs at or per-hour\n" +
				"demo.yaml:6: faults.fatal.duration: unknown key\n" +
				"demo.yaml:6: faults.fatal: has both at and per-hour, but only one can start it\n" +
				"demo.yaml:7: faults.duplicate.share: 0 must be a number above 0 and at most 1\n" +
				"demo.yaml:7: faults.duplicate.probability: 2 must be a number from 0 to 1\n" +
				"demo.yaml:8: faults.reorder.delay: 1..3 must be at least 2 (a range is written a..b)\n" +
				"demo.yaml:9: faults.jump[0].distance: 9..3 must have the lower value first\n" +
				"demo.yaml:9: faults.jump[1].duration: 3 must be a time like 100ms, 30s or 5m (a range is written a..b)\n" +
				"demo.yaml:10: faults.skew.duration: needs at or per-hour, as without them the skew lasts the whole run"},
		{"fault targets", base + `faults:
  frozen:
    - {at: 1m, group: c}
    - {at: 1m, group: b}
    - {at: 1m, devices: [a-0, a-1, a-00, x]}
    - {at: 1m, devices: [b-0]}
groups:
  - {name: a, count: 1}
  - name: b
    count: 1
    faults:
      fatal: {at: 1m, group: b}
      drift: {at: 1m, devices: [a-0]}
`, nil,
			"demo.yaml:5: faults.frozen[0].group: c is not the name of a group\n" +
				"demo.yaml:6: faults.frozen[1].group: b can't be reached, because group b has faults of its own\n" +
				"demo.yaml:7: faults.frozen[2].devices[1]: a-1 is not a device of this scenario\n" +
				"demo.yaml:7: faults.frozen[2].devices[2]: a-00 is not a device of this scenario\n" +
				"demo.yaml:7: faults.frozen[2].devices[3]: x is not a device of this scenario\n" +
				"demo.yaml:8: faults.frozen[3].devices[0]: b-0 can't be reached, because group b has faults of its own\n" +
				"demo.yaml:14: groups[1].faults.fatal.group: is not allowed in the faults of a group\n" +
				"demo.yaml:15: groups[1].faults.drift.devices[0]: a-0 is not in group b"},
		{"faults preset", base + "faults: on", nil, "demo.yaml:3: faults: on must be random, or settings like {dropout: {per-hour: 0.5}}"},
		{"fault log that drops", base + "fault-log: {to: \"discard://\", when-slow: drop}", nil,
			"demo.yaml:3: fault-log.when-slow: drop cannot be used here, because an incomplete reference is misleading"},
		{"truth shares stdout", base + "truth: stdout://", nil,
			"demo.yaml:3: truth: stdout:// is already in use, two outputs can't share it"},
		{"truth that drops", base + "truth: {to: \"discard://\", when-slow: drop}", nil,
			"demo.yaml:3: truth.when-slow: drop cannot be used here, because an incomplete reference is misleading"},
		{"several truth sinks", base + "truth: [discard://]", nil, "demo.yaml:3: truth: must be a single value"},
		{"drop without a pace", "bbox: \"1,1,2,2\"\nsink:\n  to: stdout://\n  when-slow: drop\nspeedup: max", nil,
			"demo.yaml:4: sink.when-slow: drop cannot be used with speedup max, which has no target pace"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := load(t, c.text, c.flags)
			if err == nil {
				t.Fatal("expected an error")
			}
			if err.Error() != c.want {
				t.Errorf("got:\n%v\nwant:\n%s", err, c.want)
			}
		})
	}
}

func TestFlagsOnly(t *testing.T) {
	if _, err := Load("", nil, false); err == nil ||
		err.Error() != "--bbox: is needed by the random mover\n--sink: at least one is needed" {
		t.Errorf("got %v", err)
	}
	if _, err := Load("", map[string][]string{"bbox": {"1,1,2,2"}, "sink": {"discard://"}}, false); err != nil {
		t.Error(err)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "none.yaml"), nil, false); err == nil {
		t.Error("expected an error for a missing file")
	}
}

func TestStarterIsValid(t *testing.T) {
	t.Setenv("API_KEY", "k")
	mustLoad(t, Starter, nil)

	// The commented-out lines must work too, once entities makes way for groups.
	text := strings.ReplaceAll(Starter, "\nentities:", "\n# entities:")
	for _, line := range []string{"  # - stdout", "  # - {to", "# truth", "# fault-log", "# show-faults", "# report", "# faults:", "#   dropout", "#   duplicate", "#   frozen", "# seed", "# start", "# ramp-up", "# workers", "# groups:", "#   - {", "# routes:", "#   depot", "#     end", "#     points", "#       - {"} {
		if !strings.Contains(text, "\n"+line) {
			t.Fatalf("the starter has no line %q", line)
		}
		text = strings.ReplaceAll(text, "\n"+line, "\n"+strings.Replace(line, "# ", "", 1))
	}
	if s := mustLoad(t, text, nil); len(s.Groups) != 2 || s.Groups[1].Route != "depot" || len(s.Sinks) != 6 || s.Config.Seed != 4558 {
		t.Errorf("got %+v", s)
	}
}
