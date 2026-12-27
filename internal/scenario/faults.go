package scenario

import (
	"cmp"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vugarli/gpuls/internal/record"
	"github.com/vugarli/gpuls/internal/sim"
	"gopkg.in/yaml.v3"
)

// faultPlan is a faults section, before it is known which devices it covers.
type faultPlan struct {
	rules  []faultRule
	random bool
}

type faultRule struct {
	sim.Fault // without Devices
	group     setting[string]
	devices   []value
}

// defaultFault has the settings of a rule that gives none.
func defaultFault(t record.FaultType) sim.Fault {
	f := sim.Fault{Type: t, Share: 1}
	period := func(from, to time.Duration) { f.Duration = sim.Range[time.Duration]{Min: from, Max: to} }
	switch t {
	case record.Dropout:
		period(10*time.Second, 2*time.Minute)
	case record.StoreForward:
		period(30*time.Second, 10*time.Minute)
		f.MaxHeld = 1000
	case record.Jump:
		period(time.Second, 5*time.Second)
		f.Distance = sim.Range[float64]{Min: 50, Max: 500}
	case record.Drift:
		period(time.Minute, 10*time.Minute)
		f.Sigma, f.Tau = 30, time.Minute
	case record.Frozen:
		period(10*time.Second, 5*time.Minute)
	case record.Skew:
		period(time.Minute, 10*time.Minute)
		f.Offset = sim.Range[time.Duration]{Min: -5 * time.Second, Max: 5 * time.Second}
	case record.Duplicate:
		f.Copies = 1
	case record.Reorder:
		f.Delay = sim.Range[int]{Min: 2, Max: 5}
	case record.NullIsland:
		period(time.Second, 10*time.Second)
	}
	return f
}

// single tells whether a fault hits one report, and has a probability for each,
// instead of a number of starts per hour.
func single(t record.FaultType) bool { return t == record.Duplicate || t == record.Reorder }

// randomFaults draws the likelihoods of "faults: random". They are rounded, so
// that the printed values give the same run when they are put in a scenario.
func randomFaults(seed int) []faultRule {
	rng := rand.New(rand.NewPCG(uint64(seed), 0x6661756c7473)) // "faults", a stream of its own
	var rules []faultRule
	for t := range record.FaultType(record.FaultTypes) {
		f := defaultFault(t)
		u := rng.Float64()
		switch {
		case single(t):
			f.Probability = math.Round(u*0.01*1e6) / 1e6
		case t == record.Fatal:
			f.PerHour = math.Round(u*0.05*1e6) / 1e6
		default:
			f.PerHour = math.Round(u*2*1e4) / 1e4
		}
		rules = append(rules, faultRule{Fault: f})
	}
	return rules
}

// likelihoods writes the rules as the value of a faults key.
func likelihoods(rules []faultRule) string {
	var parts []string
	for _, r := range rules {
		key, v := "per-hour", r.PerHour
		if single(r.Type) {
			key, v = "probability", r.Probability
		}
		parts = append(parts, fmt.Sprintf("%s: {%s: %s}", r.Type, key, strconv.FormatFloat(v, 'f', -1, 64)))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// faults reads the faults key of a group, or of the top level.
func (l *loader) faults(from section, base setting[*faultPlan], inGroup bool) setting[*faultPlan] {
	v, given := from["faults"]
	if !given {
		return base
	}
	s := setting[*faultPlan]{value: v, val: &faultPlan{}, set: true, ok: true}
	if v.resolved().Kind == yaml.ScalarNode {
		if text, ok := l.text(v); ok && text != "random" {
			l.bad(v, "must be random, or settings like {dropout: {per-hour: 0.5}}")
		}
		s.val.random = true
		if longest := 3 * time.Minute; l.tick.ok && l.tick.val > longest { // see maxPerHour
			l.bad(v, "needs a tick of at most %v", short(longest))
		}
		return s
	}

	var names []string
	for t := range record.FaultType(record.FaultTypes) {
		names = append(names, t.String())
	}
	sec := l.section(v, names, nil)
	for t := range record.FaultType(record.FaultTypes) {
		if list, given := sec[t.String()]; given {
			for i, item := range l.items(list) {
				s.val.rules = append(s.val.rules, l.faultRule(item, t, i, inGroup))
			}
		}
	}
	return s
}

func (l *loader) faultRule(v value, t record.FaultType, index int, inGroup bool) faultRule {
	r := faultRule{Fault: defaultFault(t)}
	r.Index = index

	likelihood := "per-hour"
	if single(t) {
		likelihood = "probability"
	}
	known := []string{likelihood, "at", "devices", "group", "share"}
	if r.Duration.Max > 0 {
		known = append(known, "duration")
	}
	switch t {
	case record.StoreForward:
		known = append(known, "max-held")
	case record.Jump:
		known = append(known, "distance")
	case record.Drift:
		known = append(known, "sigma", "tau")
	case record.Skew:
		known = append(known, "offset", "ms-per-minute")
	case record.Duplicate:
		known = append(known, "copies")
	case record.Reorder:
		known = append(known, "delay")
	}
	sec := l.section(v, known, nil)
	if sec == nil {
		return r
	}

	// section has already refused the keys that don't belong to this fault.
	r.Duration = read(l, sec, "duration", r.Duration, rangeOf(positiveDuration)).val
	r.MaxHeld = read(l, sec, "max-held", r.MaxHeld, intBetween(1, 1_000_000)).val
	r.Distance = read(l, sec, "distance", r.Distance, rangeOf(numberUpTo(1_000_000))).val
	r.Sigma = read(l, sec, "sigma", r.Sigma, numberUpTo(10_000)).val
	r.Tau = read(l, sec, "tau", r.Tau, positiveDuration).val
	r.Offset = read(l, sec, "offset", r.Offset, rangeOf(parseClockOffset)).val
	r.MsPerMinute = read(l, sec, "ms-per-minute", 0, parseClockRate).val
	r.Copies = read(l, sec, "copies", r.Copies, intBetween(1, 1000)).val
	r.Delay = read(l, sec, "delay", r.Delay, rangeOf(intBetween(2, 1_000_000))).val
	r.Share = read(l, sec, "share", r.Share, parseShare).val

	at := read(l, sec, "at", 0, parseDuration)
	r.Fixed, r.At = at.set, at.val
	var chance setting[float64]
	if single(t) {
		chance = read(l, sec, likelihood, 0, numberUpTo(1))
		r.Probability = chance.val
	} else {
		chance = read(l, sec, likelihood, 0, numberUpTo(3600))
		r.PerHour = chance.val
		if most := maxPerHour(l.tick.val); l.tick.ok && chance.ok && chance.val > most {
			l.bad(chance.value, "must be at most %v with a tick of %v", most, short(l.tick.val))
		}
	}
	switch {
	case at.set && chance.set:
		l.add(v, "has both at and %s, but only one can start it", likelihood)
	case at.set || chance.set:
	case t == record.Skew:
		r.WholeRun = true
		if d, given := sec["duration"]; given {
			l.add(d, "needs at or per-hour, as without them the skew lasts the whole run")
		}
	default:
		l.add(v, "needs at or %s", likelihood)
	}

	r.group = read(l, sec, "group", "", parseName)
	if r.group.set && inGroup {
		l.add(r.group.value, "is not allowed in the faults of a group")
	}
	r.group.ok = r.group.ok && r.group.set && !inGroup // from here on: limited to a group
	if list, given := sec["devices"]; given {
		r.devices = l.items(list)
	}
	return r
}

// maxPerHour is one start in 10 ticks. A fault can start only once per tick,
// so above this the real rate would be more than 5% too low.
func maxPerHour(tick time.Duration) float64 {
	return math.Floor(0.1/tick.Hours()*1e4+1e-6) / 1e4
}

// resolveFaults finds the devices of each rule and sets the Faults of the groups.
func (l *loader) resolveFaults(groups []Group, plans []setting[*faultPlan], top setting[*faultPlan], seed int) {
	place := map[string]int{}
	for i, g := range groups {
		place[g.Name] = i
	}

	for i, plan := range plans {
		if plan.val == nil {
			continue
		}
		if plan.val.random {
			for _, r := range randomFaults(seed) {
				groups[i].Faults = append(groups[i].Faults, r.Fault)
			}
			continue
		}
		own := plan.val != top.val
		for _, r := range plan.val.rules {
			if r.group.ok && r.group.val != groups[i].Name {
				continue
			}
			f := r.Fault
			if r.devices != nil {
				f.Devices = map[int]bool{}
				for _, v := range r.devices {
					if g, number, ok := l.faultTarget(v, groups, place); ok {
						switch {
						case g == i:
							f.Devices[number] = true
						case own:
							l.bad(v, "is not in group %s", groups[i].Name)
						}
					}
				}
				if len(f.Devices) == 0 {
					continue
				}
			}
			groups[i].Faults = append(groups[i].Faults, f)
		}
	}

	// A top-level rule must not look armed when it can't reach its target.
	if top.val == nil {
		return
	}
	reaches := func(v value, group int) {
		if plans[group].val != top.val {
			l.bad(v, "can't be reached, because group %s has faults of its own", groups[group].Name)
		}
	}
	for _, r := range top.val.rules {
		if r.group.ok {
			if g, found := place[r.group.val]; found {
				reaches(r.group.value, g)
			} else {
				l.bad(r.group.value, "is not the name of a group")
				continue
			}
		}
		for _, v := range r.devices {
			g, _, ok := l.faultTarget(v, groups, place)
			switch {
			case !ok:
			case r.group.ok && groups[g].Name != r.group.val:
				l.bad(v, "is not in group %s", r.group.val)
			default:
				reaches(v, g)
			}
		}
	}
}

// faultTarget finds a device by its ID.
func (l *loader) faultTarget(v value, groups []Group, place map[string]int) (group, number int, ok bool) {
	text, ok := l.text(v)
	if !ok {
		return 0, 0, false
	}
	if dash := strings.LastIndexByte(text, '-'); dash >= 0 {
		group, found := place[text[:dash]]
		number, err := strconv.Atoi(text[dash+1:])
		// Written back, so that taxis-07 and taxis-+7 fail.
		if found && err == nil && number >= 0 && number < groups[group].Count && strconv.Itoa(number) == text[dash+1:] {
			return group, number, true
		}
	}
	l.bad(v, "is not a device of this scenario")
	return 0, 0, false
}

// FaultNames lists the kinds of fault that a group has, for display.
func (g Group) FaultNames() string {
	var names []string
	for _, f := range g.Faults {
		names = append(names, f.Type.String())
	}
	return cmp.Or(strings.Join(slices.Compact(names), ","), "none")
}

// rangeOf reads a..b, or a single value.
func rangeOf[T cmp.Ordered](parse parser[T]) parser[sim.Range[T]] {
	return func(s string) (sim.Range[T], string) {
		var r sim.Range[T]
		from, to, isRange := strings.Cut(s, "..")
		if !isRange {
			to = from
		}
		var rule string
		if r.Min, rule = parse(from); rule == "" {
			r.Max, rule = parse(to)
		}
		switch {
		case rule != "":
			return r, rule + " (a range is written a..b)"
		case r.Max < r.Min:
			return r, "must have the lower value first"
		}
		return r, ""
	}
}

func intBetween(lowest, highest int) parser[int] {
	return func(s string) (int, string) {
		v, rule := intFrom(lowest)(s)
		if rule == "" && v > highest {
			rule = fmt.Sprintf("must be at most %d", highest)
		}
		return v, rule
	}
}

func parseShare(s string) (float64, string) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !(v > 0 && v <= 1) {
		return 1, "must be a number above 0 and at most 1"
	}
	return v, ""
}

// Far enough for a GPS week rollover, which is 172032h.
const maxClockOffset = 200_000 * time.Hour

func parseClockOffset(s string) (time.Duration, string) {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, "must be a time like -5s or 100ms"
	}
	if d.Abs() > maxClockOffset {
		return 0, "must be at most 200000h either way"
	}
	return d, ""
}

func parseClockRate(s string) (float64, string) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !(math.Abs(v) <= 60_000) {
		return 0, "must be a number from -60000 to 60000"
	}
	return v, ""
}
