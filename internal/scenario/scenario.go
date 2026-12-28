// Package scenario reads a scenario file and command-line flags, checks them,
// and turns them into a sim.Config. All defaults are here. See specs/scenario.md.
package scenario

import (
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vugarli/gpuls/internal/sim"
	"github.com/vugarli/gpuls/internal/sink"
	"gopkg.in/yaml.v3"
)

const maxDevices = 10_000_000

// Flag is a top-level key that can also be given on the command line.
type Flag struct {
	Name, Short, Usage string
}

// Flags lists every such key, in help order. The word in backquotes is the
// kind of value.
var Flags = []Flag{
	{"bbox", "", "area as `minLon,minLat,maxLon,maxLat`, needed by the random and still movers"},
	{"sink", "", "`address`: file://path, http://, https://, mqtt://, mqtts://, tile38://, stdout:// or discard:// (required, repeatable)"},
	{"truth", "", "`address` for true positions, takes the same as sink except tile38:// (default off)"},
	{"fault-log", "", "`address` for one record per fault, takes the same as sink except tile38:// (default off)"},
	{"show-faults", "", "list the faults that hit an event in the event itself, for debugging"},
	{"report", "", "`path` to write the run report to, as JSON (default off)"},
	{"entities", "n", "`number` of devices (default 100)"},
	{"seed", "", "random seed, any `integer` (random if not set)"},
	{"mover", "", "movement `model`: random, route or still (default random)"},
	{"speed-min", "", "minimum speed in `m/s` (default 8)"},
	{"speed-max", "", "maximum speed in `m/s` (default 36)"},
	{"route", "", "`name` of the route that the route mover follows, from routes in the file"},
	{"accel-max", "", "most a device on a route speeds up, in `m/s²` (default 2.5)"},
	{"brake-max", "", "most a device on a route slows down, in `m/s²` (default 4)"},
	{"turn-accel-max", "", "most sideways acceleration in the turns of a route, in `m/s²` (default 3)"},
	{"turn-every", "", "`time` between turns of the random mover, a multiple of tick (default 5m)"},
	{"report-every", "", "`time` between reports of a device, a multiple of tick (default 1s, or tick if longer)"},
	{"ramp-up", "", "start devices evenly over this `time` (default 0)"},
	{"start", "", "simulated start `time`, RFC 3339 (default 2049-06-30T13:30:00Z)"},
	{"duration", "", "simulated `time` to run, 0 = until Ctrl+C (default 1m)"},
	{"tick", "", "simulated `time` per step (default 100ms)"},
	{"speedup", "", "`factor`: 1x is real time, 10x, or max (default 1x)"},
	{"workers", "w", "`number` of parallel workers, never changes output (default one per CPU)"},
}

// Scenario is a checked run. Config.Sinks, Config.Truth and Config.FaultLog are
// empty, because opening sinks can create files.
type Scenario struct {
	Config   sim.Config
	Groups   []Group // the readable form of Config.Groups
	Sinks    []Sink
	Truth    *Sink // nil means off
	FaultLog *Sink // nil means off

	Report   string // path of the JSON run report, or ""
	Checksum string // SHA-256 of the scenario file, or "" without one

	// What faults: random stands for, as a value for faults. Empty if not used.
	RandomFaults string
}

// Group holds a group's settings after the top-level ones have been applied.
type Group struct {
	Name                   string
	Count                  int
	Mover                  string
	Route                  string // for the route mover only
	Limits                 sim.Limits
	SpeedMin, SpeedMax     float64
	TurnEvery, ReportEvery time.Duration
	Noise                  *sim.Noise // nil means off
	Faults                 []sim.Fault
}

type Sink struct {
	Address  string             // as written, to be shown
	File     string             // path, for file:// only
	HTTP     *sink.HTTPConfig   // for http:// and https:// only
	MQTT     *sink.MQTTConfig   // for mqtt:// and mqtts:// only
	Tile38   *sink.Tile38Config // for tile38:// only
	Queue    int
	WhenSlow sink.WhenSlow
}

// Load reads the file at path, if any, and puts the given flags over its
// top-level keys. With clean, noise and faults are checked and then
// turned off everywhere. The error lists every problem found.
func Load(path string, flags map[string][]string, clean bool) (*Scenario, error) {
	l := &loader{file: path}

	known := []string{"groups", "routes", "noise", "faults"}
	for _, f := range Flags {
		known = append(known, f.Name)
	}
	top := section{}
	checksum := ""
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		checksum = fmt.Sprintf("%x", sha256.Sum256(data))
		root, err := l.parse(data)
		if err != nil {
			return nil, err
		}
		if root != nil {
			if top = l.section(value{node: root}, known); top == nil {
				return nil, l.err()
			}
		}
	}
	for name, texts := range flags {
		v := value{name: "--" + name, flag: true, node: &yaml.Node{Kind: yaml.ScalarNode, Value: texts[0]}}
		if name == "sink" {
			v.node = &yaml.Node{Kind: yaml.SequenceNode}
			for _, t := range texts {
				v.node.Content = append(v.node.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: t})
			}
		}
		top[name] = v
	}

	s := l.scenario(top, clean)
	s.Checksum = checksum
	if err := l.err(); err != nil {
		return nil, err
	}
	return s, nil
}

func (l *loader) scenario(top section, clean bool) *Scenario {
	s := &Scenario{}
	cfg := &s.Config

	cfg.Seed = read(l, top, "seed", rand.IntN(1_000_000), parseInt).val
	cfg.StartTime = read(l, top, "start", time.Date(2049, time.June, 30, 13, 30, 0, 0, time.UTC), parseStart).val
	cfg.Workers = read(l, top, "workers", runtime.NumCPU(), intFrom(1)).val
	cfg.ShowFaults = read(l, top, "show-faults", false, parseBool).val
	speedup := read(l, top, "speedup", 1, parseSpeedup)
	cfg.SimSpeedup = speedup.val

	tick := read(l, top, "tick", 100*time.Millisecond, positiveDuration)
	l.tick = tick
	duration := read(l, top, "duration", time.Minute, parseDuration)
	rampUp := read(l, top, "ramp-up", 0, parseDuration)
	cfg.TickDuration, cfg.SimDuration, cfg.RampUp = tick.val, duration.val, rampUp.val
	if tick.ok && duration.ok && duration.val != 0 {
		if duration.val < tick.val {
			if duration.set {
				l.bad(duration.value, "must be 0 or at least one tick, which is %v", short(tick.val))
			} else {
				l.bad(tick.value, "must not be longer than duration, which is %v by default", short(duration.val))
			}
		}
		if rampUp.ok && rampUp.val >= duration.val && rampUp.val > 0 {
			l.bad(rampUp.value, "must be shorter than duration, which is %v", short(duration.val))
		}
	}

	routes := l.routes(top)
	var random bool
	s.Groups, random = l.groups(top, tick, cfg.Seed, routes)
	if random && !clean {
		s.RandomFaults = likelihoods(randomFaults(cfg.Seed))
	}
	needsArea := ""
	for i := range s.Groups {
		g := &s.Groups[i]
		if clean {
			g.Noise, g.Faults = nil, nil
		}
		var mover sim.MoverFactory
		switch g.Mover {
		case "random":
			mover = sim.WalkRandom(g.TurnEvery)
		case "route":
			mover = sim.FollowRoute(routes[g.Route].val, g.Limits)
		case "still":
			mover = sim.StandStill()
		}
		if needsArea == "" && (g.Mover == "random" || g.Mover == "still") {
			needsArea = g.Mover
		}
		cfg.Groups = append(cfg.Groups, sim.Group{
			Name: g.Name, Count: g.Count,
			Mover:    mover,
			MinSpeed: g.SpeedMin, MaxSpeed: g.SpeedMax,
			ReportEvery: g.ReportEvery,
			Noise:       g.Noise,
			Faults:      g.Faults,
		})
	}

	if _, given := top["bbox"]; !given && needsArea != "" {
		l.missing("bbox", "is needed by the "+needsArea+" mover")
	}
	cfg.World = read(l, top, "bbox", sim.World{}, parseBBox).val

	l.outputs(s, top, speedup.ok && speedup.val == 0)
	var devices []sink.DeviceGroup // for the topics
	for _, g := range s.Groups {
		devices = append(devices, sink.DeviceGroup{Name: g.Name, Count: g.Count})
	}
	for i := range s.Sinks {
		s.Sinks[i].setDevices(devices)
	}
	s.Truth.setDevices(devices)
	s.FaultLog.setDevices(devices)
	return s
}

// device holds the settings that a group can override.
type device struct {
	mover, route           setting[string]
	speedMin, speedMax     setting[float64]
	accel, brake, turn     setting[float64]
	turnEvery, reportEvery setting[time.Duration]
	noise                  setting[*sim.Noise]
	faults                 setting[*faultPlan]
}

var deviceKeys = []string{"mover", "speed-min", "speed-max", "route", "accel-max", "brake-max", "turn-accel-max",
	"turn-every", "report-every", "noise", "faults"}

// device reads a section over base, which supplies the settings it lacks.
func (l *loader) device(from section, base device, inGroup bool) device {
	return device{
		mover:       readOver(l, from, "mover", base.mover, parseMover),
		route:       readOver(l, from, "route", base.route, parseText),
		accel:       readOver(l, from, "accel-max", base.accel, parseSpeed),
		brake:       readOver(l, from, "brake-max", base.brake, parseSpeed),
		turn:        readOver(l, from, "turn-accel-max", base.turn, parseSpeed),
		speedMin:    readOver(l, from, "speed-min", base.speedMin, parseSpeed),
		speedMax:    readOver(l, from, "speed-max", base.speedMax, parseSpeed),
		turnEvery:   readOver(l, from, "turn-every", base.turnEvery, positiveDuration),
		reportEvery: readOver(l, from, "report-every", base.reportEvery, positiveDuration),
		noise:       l.noise(from, base.noise),
		faults:      l.faults(from, base.faults, inGroup),
	}
}

var defaultNoise = sim.Noise{Sigma: 4, Tau: 30 * time.Second, SpeedSigma: 0.2}

func (l *loader) noise(from section, base setting[*sim.Noise]) setting[*sim.Noise] {
	v, given := from["noise"]
	if !given || v.resolved().Kind != yaml.MappingNode {
		return readOver(l, from, "noise", base, parseNoise)
	}
	sec := l.section(v, []string{"sigma", "tau", "speed-sigma"})
	n := defaultNoise
	n.Sigma = read(l, sec, "sigma", n.Sigma, numberUpTo(10_000)).val
	n.Tau = read(l, sec, "tau", n.Tau, positiveDuration).val
	n.SpeedSigma = read(l, sec, "speed-sigma", n.SpeedSigma, numberUpTo(1000)).val
	return setting[*sim.Noise]{value: v, val: &n, set: true, ok: true}
}

func parseNoise(s string) (*sim.Noise, string) {
	n := defaultNoise
	switch s {
	case "off":
		return nil, ""
	case "survey":
		n.Sigma, n.Tau = 0.5, 60*time.Second
	case "tracker":
		n.Sigma, n.Tau = 3, 30*time.Second
	case "phone":
		n.Sigma, n.Tau = 6, 20*time.Second
	case "city":
		n.Sigma, n.Tau = 15, 20*time.Second
	default:
		return nil, "must be off, survey, tracker, phone, city, or settings like {sigma: 4, tau: 30s}"
	}
	return &n, ""
}

// groups also returns whether any group uses random faults.
func (l *loader) groups(top section, tick setting[time.Duration], seed int, routes map[string]setting[sim.Route]) (groups []Group, random bool) {
	noise := defaultNoise
	base := l.device(top, device{
		mover:       byDefault("random"),
		speedMin:    byDefault(8.0),
		accel:       byDefault(2.5),
		brake:       byDefault(4.0),
		turn:        byDefault(3.0),
		speedMax:    byDefault(36.0),
		turnEvery:   byDefault((5*time.Minute + tick.val - 1) / tick.val * tick.val), // whole ticks
		reportEvery: byDefault(max(time.Second, tick.val)),
		noise:       byDefault(&noise),
	}, false)
	entities := read(l, top, "entities", 100, intFrom(1))

	list, given := top["groups"]
	if !given {
		if entities.val > maxDevices {
			l.bad(entities.value, "must be at most %d", maxDevices)
		}
		groups = []Group{l.group("device", entities.val, base, tick, routes)}
		l.resolveFaults(groups, []setting[*faultPlan]{base.faults}, base.faults, seed)
		return groups, base.faults.val != nil && base.faults.val.random
	}
	if entities.set {
		l.bad(entities.value, "is not allowed together with groups")
	}

	items := l.items(list)
	var plans []setting[*faultPlan]
	identified := true // all groups have a valid name and count
	names := map[string]bool{}
	total := 0
	for _, item := range items {
		sec := l.section(item, append([]string{"name", "count"}, deviceKeys...))
		if sec == nil {
			identified = false
			continue
		}
		name := read(l, sec, "name", "", parseName)
		if !name.set {
			l.add(item, "needs a name")
		} else if name.ok && names[name.val] {
			l.bad(name.value, "is already the name of another group")
		}
		names[name.val] = true

		count := read(l, sec, "count", 0, intFrom(0))
		if !count.set {
			l.add(item, "needs a count")
		}
		// Checked one by one, so that the sum cannot overflow.
		if count.val > maxDevices-total {
			l.bad(count.value, "makes more than %d devices in total", maxDevices)
		} else {
			total += count.val
		}
		identified = identified && name.set && name.ok && count.set && count.ok
		settings := l.device(sec, base, true)
		groups = append(groups, l.group(name.val, count.val, settings, tick, routes))
		plans = append(plans, settings.faults)
		random = random || settings.faults.val != nil && settings.faults.val.random
	}
	// Otherwise a correct reference could look wrong.
	if identified {
		l.resolveFaults(groups, plans, base.faults, seed)
	}
	if total == 0 && l.err() == nil {
		l.add(list, "need at least one device in total")
	}
	return groups, random
}

// group checks the settings that depend on each other.
func (l *loader) group(name string, count int, m device, tick setting[time.Duration], routes map[string]setting[sim.Route]) Group {
	g := Group{
		Name: name, Count: count,
		SpeedMin: m.speedMin.val, SpeedMax: m.speedMax.val,
		Limits:    sim.Limits{Accel: m.accel.val, Brake: m.brake.val, Turn: m.turn.val},
		TurnEvery: m.turnEvery.val, ReportEvery: m.reportEvery.val,
		Noise: m.noise.val,
	}
	if m.mover.ok {
		g.Mover = m.mover.val
	}
	if g.Mover == "route" {
		g.Route = m.route.val
		if !m.route.set {
			l.bad(m.mover.value, "needs a route")
		}
	}
	if _, known := routes[m.route.val]; m.route.set && m.route.ok && !known {
		l.bad(m.route.value, "is not the name of a route")
	}
	if lo, hi := m.speedMin, m.speedMax; lo.ok && hi.ok && hi.val < lo.val {
		if hi.set {
			l.bad(hi.value, "must be at least speed-min, which is %v", lo.val)
		} else {
			l.bad(lo.value, "must be at most speed-max, which is %v by default", hi.val)
		}
	}
	if every := m.reportEvery; tick.ok && every.ok && every.val%tick.val != 0 {
		if every.set {
			l.bad(every.value, "must be a multiple of tick, which is %v", short(tick.val))
		} else {
			l.bad(tick.value, "must divide report-every, which is %v by default", short(every.val))
		}
	}
	if turn := m.turnEvery; tick.ok && turn.ok && turn.val%tick.val != 0 {
		l.bad(turn.value, "must be a multiple of tick, which is %v", short(tick.val))
	}
	return g
}

func (l *loader) outputs(s *Scenario, top section, unthrottled bool) {
	// Files that are taken, and stdout. The scenario itself is one, so --force
	// can't destroy it.
	used := map[string]bool{}
	if l.file != "" {
		used[fileKey(l.file)] = true
	}

	if list, given := top["sink"]; given {
		for _, item := range l.items(list) {
			out, slow := l.sink(item, used)
			if slow.val == sink.Drop && unthrottled {
				l.bad(slow.value, "cannot be used with speedup max, which has no target pace")
			}
			s.Sinks = append(s.Sinks, out)
		}
	} else {
		l.missing("sink", "at least one is needed")
	}

	for _, ref := range []struct {
		key string
		to  **Sink
	}{{"truth", &s.Truth}, {"fault-log", &s.FaultLog}} {
		if v, given := top[ref.key]; given {
			out, slow := l.sink(v, used)
			if slow.val == sink.Drop {
				l.bad(slow.value, "cannot be used here, because an incomplete reference is misleading")
			}
			if out.Tile38 != nil {
				l.add(v, "can't go to Tile38, which only takes events")
			}
			*ref.to = &out
		}
	}

	if v, given := top["report"]; given {
		if path, ok := l.text(v); ok {
			s.Report = path
			l.outputFile(v, path, used)
		}
	}
}

// outputFile checks a path that will be written to.
func (l *loader) outputFile(v value, path string, used map[string]bool) {
	if info, err := os.Stat(filepath.Dir(path)); err != nil || !info.IsDir() {
		l.bad(v, "is in a folder that does not exist")
	}
	l.claim(v, fileKey(path), used)
}

func (l *loader) claim(v value, output string, used map[string]bool) {
	if used[output] {
		l.bad(v, "is already in use, two outputs can't share it")
	}
	used[output] = true
}

// sink reads one sink, which is an address or a mapping. The when-slow setting
// is returned too, as its limits depend on what the sink is for.
func (l *loader) sink(v value, used map[string]bool) (Sink, setting[sink.WhenSlow]) {
	s := Sink{Queue: sink.DefaultQueue}
	var slow setting[sink.WhenSlow]
	v.env = true
	address := v
	var settings section
	if v.resolved().Kind == yaml.MappingNode {
		sec := l.section(v, append([]string{"to", "queue", "when-slow"}, remoteKeys...))
		settings = sec
		s.Queue = read(l, sec, "queue", s.Queue, intFrom(1)).val
		slow = read(l, sec, "when-slow", sink.Wait, parseWhenSlow)
		s.WhenSlow = slow.val
		var given bool
		if address, given = sec["to"]; !given {
			l.add(v, "needs an address in to")
			return s, slow
		}
	}
	text, ok := l.text(address)
	if !ok {
		return s, slow
	}
	s.Address = address.resolved().Value

	scheme, rest, _ := strings.Cut(text, "://")
	var known []string
	switch scheme {
	case "http", "https":
		s.Address = HidePassword(s.Address)
		s.HTTP = l.http(address, text, settings)
		known = httpKeys
	case "mqtt", "mqtts":
		s.Address = HidePassword(s.Address)
		s.MQTT = l.mqtt(address, text, settings)
		known = mqttKeys
	case "tile38":
		s.Address = HidePassword(s.Address)
		s.Tile38 = l.tile38(address, text, settings)
		known = tile38Keys
	}
	for _, key := range remoteKeys {
		if set, given := settings[key]; given && !slices.Contains(known, key) {
			l.add(set, "is not a setting of this kind of sink")
		}
	}
	switch {
	case s.HTTP != nil, s.MQTT != nil, s.Tile38 != nil:
	case text == "discard://":
	case text == "stdout://":
		l.claim(address, text, used)
	case scheme == "file" && rest != "":
		s.File = rest
		l.outputFile(address, rest, used)
	default:
		l.bad(address, "must be file://path, http://, https://, mqtt://, mqtts://, tile38://, stdout:// or discard://")
	}
	return s, slow
}

// fileKey is equal for two spellings of the same path.
func fileKey(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return path
}

var namePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func parseName(s string) (string, string) {
	if !namePattern.MatchString(s) {
		return "", "must only use letters, digits, - and _"
	}
	return s, ""
}

func parseMover(s string) (string, string) {
	switch s {
	case "random", "route", "still":
		return s, ""
	case "roads":
		return "", "is a mover that is not implemented yet"
	}
	return "", "must be random, route or still"
}

// parseSpeed is also used for accelerations.
func parseSpeed(s string) (float64, string) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v != v {
		return 0, "must be a number"
	}
	if v <= 0 {
		return 0, "must be above 0"
	}
	if v > 1000 {
		return 0, "must be at most 1000"
	}
	return v, ""
}

func parseSpeedup(s string) (float64, string) {
	if s == "max" {
		return 0, ""
	}
	num, found := strings.CutSuffix(s, "x")
	v, err := strconv.ParseFloat(num, 64)
	if !found || err != nil || !(v > 0 && v <= 1e6) {
		return 1, "must be like 1x, 10x or max"
	}
	return v, ""
}

func parseStart(s string) (time.Time, string) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return t, "must be an RFC 3339 time, like 2030-01-01T06:00:00Z"
	}
	return t, ""
}

func parseBool(s string) (bool, string) {
	switch s {
	case "true":
		return true, ""
	case "false":
		return false, ""
	}
	return false, "must be true or false"
}

func parseWhenSlow(s string) (sink.WhenSlow, string) {
	switch s {
	case "wait":
		return sink.Wait, ""
	case "drop":
		return sink.Drop, ""
	}
	return sink.Wait, "must be wait or drop"
}

func parseBBox(s string) (sim.World, string) {
	var w sim.World
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return w, "must be minLon,minLat,maxLon,maxLat"
	}
	var v [4]float64
	for i, p := range parts {
		n, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return w, "must be four numbers, minLon,minLat,maxLon,maxLat"
		}
		v[i] = n
	}
	// Written so that NaN fails too.
	if !(v[0] < v[2] && v[1] < v[3]) {
		return w, "must have each minimum below its maximum, as minLon,minLat,maxLon,maxLat"
	}
	if !(v[0] >= -180 && v[2] <= 180 && v[1] > -90 && v[3] < 90) {
		return w, "must have longitudes from -180 to 180, and latitudes between -90 and 90 without touching a pole"
	}
	return sim.World{MinLong: v[0], MinLat: v[1], MaxLong: v[2], MaxLat: v[3]}, ""
}
