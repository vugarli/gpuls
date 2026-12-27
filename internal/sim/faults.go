package sim

import (
	"cmp"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"time"

	"github.com/vugarli/gpuls/internal/record"
	"github.com/vugarli/gpuls/internal/sink"
)

// Range is what a value is drawn from evenly. Both ends are included.
type Range[T any] struct{ Min, Max T }

// Fault is one fault rule of a group, see specs/faults.md. Which settings
// matter depends on the type.
type Fault struct {
	Type  record.FaultType
	Index int // place among the rules of this type; part of the random seed

	Devices map[int]bool // numbers of the devices it is limited to; nil means all
	Share   float64      // chance that a device has the rule, above 0 and at most 1

	// What starts it: a fixed time, the whole run (Skew only), or else a likelihood.
	Fixed       bool
	At          time.Duration
	WholeRun    bool
	Probability float64 // for each report; Duplicate and Reorder
	PerHour     float64 // average starts per device and virtual hour; all others

	Duration    Range[time.Duration]
	MaxHeld     int                  // StoreForward: events
	Distance    Range[float64]       // Jump: metres
	Sigma       float64              // Drift: metres per axis
	Tau         time.Duration        // Drift
	Offset      Range[time.Duration] // Skew
	MsPerMinute float64              // Skew
	Copies      int                  // Duplicate: extra events
	Delay       Range[int]           // Reorder: reports
}

func (f *Fault) single() bool { return f.Type == record.Duplicate || f.Type == record.Reorder }

func (f *Fault) valid() bool {
	period := !f.single() && f.Type != record.Fatal
	return f.Type < record.FaultTypes && f.Share > 0 && f.Share <= 1 && f.At >= 0 &&
		f.Probability >= 0 && f.Probability <= 1 && f.PerHour >= 0 &&
		(!f.WholeRun || f.Type == record.Skew && !f.Fixed) &&
		(!period || f.WholeRun || f.Duration.Min > 0 && f.Duration.Max >= f.Duration.Min) &&
		(f.Type != record.StoreForward || f.MaxHeld > 0) &&
		(f.Type != record.Jump || f.Distance.Min >= 0 && f.Distance.Max >= f.Distance.Min) &&
		(f.Type != record.Drift || f.Sigma >= 0 && f.Tau > 0) &&
		(f.Type != record.Skew || f.Offset.Max >= f.Offset.Min) &&
		(f.Type != record.Duplicate || f.Copies > 0) &&
		(f.Type != record.Reorder || f.Delay.Min >= 2 && f.Delay.Max >= f.Delay.Min)
}

const never = math.MaxInt64 // a tick that doesn't come

// faultModel is a Fault with per-tick factors. All devices of a group share it.
type faultModel struct {
	Fault
	tick      time.Duration
	rate      float64 // average starts per tick
	keep, add float64 // Drift: next error = keep*error + add*gaussian
}

func newFaultModels(faults []Fault, tick time.Duration) []faultModel {
	models := make([]faultModel, len(faults))
	for i, f := range faults {
		m := faultModel{Fault: f, tick: tick, rate: f.PerHour * tick.Hours()}
		if f.Type == record.Drift {
			m.keep = math.Exp(-tick.Seconds() / f.Tau.Seconds())
			m.add = f.Sigma * math.Sqrt(1-m.keep*m.keep)
		}
		models[i] = m
	}
	return models
}

// gap draws the ticks until the next start.
func (m *faultModel) gap(rng *rand.Rand) int64 {
	ticks := math.MaxInt64 / 4.0 // far away, but safe to add to a tick
	if m.rate > 0 {
		ticks = min(ticks, rng.ExpFloat64()/m.rate)
	}
	return int64(ticks)
}

func draw(r Range[float64], rng *rand.Rand) float64 {
	return r.Min + rng.Float64()*(r.Max-r.Min)
}

func drawTime(r Range[time.Duration], rng *rand.Rand) time.Duration {
	return r.Min + time.Duration(rng.Float64()*float64(r.Max-r.Min))
}

// ruleState is one rule on one device. What it draws depends only on its own
// stream, the time and the reports taken, never on other rules.
type ruleState struct {
	*faultModel
	rng  rand.PCG
	next int64 // tick of the next start, or of the end while active

	active  bool
	skipped bool // another rule of the same type was active first, so this has no effect
	first   uint64
	startMs int64

	// Jump: distance and bearing. Drift: error to the north and east. Skew: offset in ms.
	a, b float64
}

// faultState is what a device with at least one rule has.
type faultState struct {
	rules    []ruleState
	active   [record.FaultTypes]*ruleState // the period in effect, by type
	wake     int64                         // first tick at which a period starts or ends
	drifting int                           // active Drift rules, also skipped ones

	hasFix bool
	fix    record.Event // last fix, repeated by Frozen

	held  []heldEvent // in order of sequence number
	open  []*holder   // not in the log yet
	store *holder     // of the active StoreForward
}

// holder is a StoreForward period or a Reorder. It is logged when it is over
// and none of its events wait any more, as only then its losses are known.
type holder struct {
	rec     record.Fault
	over    bool   // StoreForward: the period has ended
	due     uint64 // Reorder: the report with which its event leaves
	holding int
}

type heldEvent struct {
	ev             record.Event
	copies         int
	store, reorder *holder // either can be nil
}

// drop accounts for an event that will never be sent. An event passes through
// StoreForward first, so a loss is counted there if both hold it.
func (h *heldEvent) drop() {
	if h.store != nil {
		h.store.rec.Lost++
		h.store.holding--
	} else {
		h.reorder.rec.Lost++
	}
	if h.reorder != nil {
		h.reorder.holding--
	}
}

// newFaultState returns nil if no rule applies to the device.
func newFaultState(models []faultModel, seed uint64, group string, number int, start int64) *faultState {
	var rules []ruleState
	for i := range models {
		m := &models[i]
		if m.Devices != nil && !m.Devices[number] {
			continue
		}
		stage := "fault-" + m.Type.String() + "-" + strconv.Itoa(m.Index)
		if m.Share < 1 {
			share := newPCG(seed, group, number, stage+"-share")
			if rand.New(&share).Float64() >= m.Share {
				continue
			}
		}
		r := ruleState{faultModel: m, rng: newPCG(seed, group, number, stage), next: start}
		switch {
		case m.Fixed:
			r.next = int64((m.At + m.tick - 1) / m.tick)
			if r.next < start {
				continue
			}
		case !m.WholeRun && !m.single():
			r.next += m.gap(rand.New(&r.rng))
		}
		rules = append(rules, r)
	}
	if rules == nil {
		return nil
	}
	fs := &faultState{rules: rules}
	fs.setWake()
	return fs
}

func (fs *faultState) setWake() {
	fs.wake = never
	for i := range fs.rules {
		if r := &fs.rules[i]; !r.single() {
			fs.wake = min(fs.wake, r.next)
		}
	}
}

// changePeriods ends and starts periods. It returns false if the device had a
// fatal error. Both kinds of change come before the report of the same tick.
func (c *chunk) changePeriods(d *Device, t, now int64) bool {
	fs := d.faults
	for i := range fs.rules {
		r := &fs.rules[i]
		if !r.active || t < r.next {
			continue
		}
		c.endPeriod(d, r)
		r.next = never
		if !r.Fixed {
			c.src.PCG = &r.rng
			r.next = t + r.gap(c.rng)
		}
	}
	for i := range fs.rules {
		r := &fs.rules[i]
		if r.active || t < r.next || r.single() {
			continue
		}
		if r.Type == record.Fatal {
			c.finishFaults(d)
			c.log = append(c.log, record.Fault{ID: d.ID, Type: record.Fatal,
				FirstSeq: d.Seq + 1, LastSeq: d.Seq + 1, StartMs: now})
			return false
		}
		c.startPeriod(d, r, t, now)
	}
	fs.setWake()
	return true
}

func (c *chunk) startPeriod(d *Device, r *ruleState, t, now int64) {
	fs := d.faults
	r.active, r.first, r.startMs = true, d.Seq+1, now
	c.src.PCG = &r.rng
	r.next = never
	if !r.WholeRun {
		length := drawTime(r.Duration, c.rng)
		r.next = t + max(1, int64(math.Round(float64(length)/float64(r.tick))))
	}
	switch r.Type {
	case record.Jump:
		r.a, r.b = draw(r.Distance, c.rng), c.rng.Float64()*360
	case record.Drift:
		r.a, r.b = 0, 0 // it builds up; a sudden offset is a Jump
		fs.drifting++
	case record.Skew:
		r.a = float64(drawTime(r.Offset, c.rng).Milliseconds())
	}

	r.skipped = fs.active[r.Type] != nil
	if r.skipped {
		return
	}
	fs.active[r.Type] = r
	if r.Type == record.StoreForward {
		fs.store = &holder{rec: record.Fault{ID: d.ID, Type: r.Type, FirstSeq: r.first, StartMs: now}}
		fs.open = append(fs.open, fs.store)
	}
}

func (c *chunk) endPeriod(d *Device, r *ruleState) {
	fs := d.faults
	r.active = false
	if r.Type == record.Drift {
		fs.drifting--
	}
	if r.skipped {
		return
	}
	fs.active[r.Type] = nil
	switch {
	case r.Type == record.StoreForward:
		fs.store.over, fs.store.rec.LastSeq = true, d.Seq
		fs.store = nil // settle logs it
	case d.Seq >= r.first:
		rec := record.Fault{ID: d.ID, Type: r.Type, FirstSeq: r.first, LastSeq: d.Seq, StartMs: r.startMs}
		switch r.Type {
		case record.Jump:
			rec.Distance, rec.Bearing = r.a, r.b
		case record.Skew:
			rec.OffsetMs = int64(r.a)
		}
		c.log = append(c.log, rec)
	}
}

// finishFaults ends everything when the run or the device ends.
func (c *chunk) finishFaults(d *Device) {
	fs := d.faults
	for i := range fs.rules {
		if fs.rules[i].active {
			c.endPeriod(d, &fs.rules[i])
		}
	}
	for i := range fs.held {
		fs.held[i].drop()
	}
	fs.held = nil
	c.settle(d, true)
}

// advanceDrift runs every tick, like noise.
func (c *chunk) advanceDrift(fs *faultState) {
	for i := range fs.rules {
		if r := &fs.rules[i]; r.active && r.Type == record.Drift {
			c.src.PCG = &r.rng
			r.a = r.keep*r.a + r.add*c.rng.NormFloat64()
			r.b = r.keep*r.b + r.add*c.rng.NormFloat64()
		}
	}
}

// faultyReport applies the device's faults to the report in c.ev, and sends
// it, holds it or loses it.
func (c *chunk) faultyReport(d *Device, device uint32, t, now int64) {
	fs, ev := d.faults, &c.ev
	var hit record.FaultSet

	if r := fs.active[record.Drift]; r != nil {
		hit.Add(r.Type)
		offset(ev, r.a, r.b)
	}
	if r := fs.active[record.Jump]; r != nil {
		hit.Add(r.Type)
		sin, cos := math.Sincos(r.b * math.Pi / 180)
		offset(ev, r.a*cos, r.a*sin)
	}
	if r := fs.active[record.Frozen]; r != nil {
		hit.Add(r.Type)
		if fs.hasFix {
			ev.Lat, ev.Lon, ev.Speed, ev.Heading = fs.fix.Lat, fs.fix.Lon, fs.fix.Speed, fs.fix.Heading
		}
	}
	fs.fix, fs.hasFix = *ev, true
	if r := fs.active[record.NullIsland]; r != nil {
		hit.Add(r.Type)
		ev.Lat, ev.Lon = 0, 0
	}
	if r := fs.active[record.Skew]; r != nil {
		hit.Add(r.Type)
		minutes := float64(now-r.startMs) / 60_000
		ev.TimeMs += int64(math.Round(r.a + r.MsPerMinute*minutes))
	}

	e := heldEvent{store: fs.store}
	for i := range fs.rules {
		r := &fs.rules[i]
		// Every rule draws, also if an earlier one already hit this report.
		if !r.single() || !c.hits(r, t) {
			continue
		}
		c.src.PCG = &r.rng
		delay := 0
		if r.Type == record.Reorder {
			delay = r.Delay.Min + c.rng.IntN(r.Delay.Max-r.Delay.Min+1)
		}
		if hit.Has(r.Type) {
			continue
		}
		hit.Add(r.Type)
		rec := record.Fault{ID: d.ID, Type: r.Type, FirstSeq: d.Seq, LastSeq: d.Seq, StartMs: now, Delay: delay}
		if r.Type == record.Duplicate {
			e.copies = r.Copies
			c.log = append(c.log, rec)
		} else {
			e.reorder = &holder{rec: rec, due: d.Seq + uint64(delay)}
			fs.open = append(fs.open, e.reorder)
		}
	}
	if e.store != nil {
		hit.Add(record.StoreForward)
	}
	if c.showFaults {
		ev.Faults = hit
	}

	c.release(d, device)
	switch {
	case fs.active[record.Dropout] != nil: // lost
	case e.store != nil || e.reorder != nil:
		e.ev = *ev
		fs.hold(e)
	default:
		c.send(ev, device, e.copies)
	}
	c.settle(d, false)
}

// hits decides whether a Duplicate or Reorder rule hits the current report.
func (c *chunk) hits(r *ruleState, t int64) bool {
	if !r.Fixed {
		c.src.PCG = &r.rng
		return c.rng.Float64() < r.Probability
	}
	if t < r.next {
		return false
	}
	r.next = never
	return true
}

func (fs *faultState) hold(e heldEvent) {
	fs.held = append(fs.held, e)
	if e.reorder != nil {
		e.reorder.holding++
	}
	if e.store == nil {
		return
	}
	e.store.holding++
	if e.store.holding > fs.active[record.StoreForward].MaxHeld {
		i := slices.IndexFunc(fs.held, func(h heldEvent) bool { return h.store == e.store })
		fs.held[i].drop()
		if i == 0 {
			fs.held = fs.held[1:] // cheaper than moving the rest
		} else {
			fs.held = slices.Delete(fs.held, i, i+1)
		}
	}
}

// release sends the held events that may leave now. It must run whenever a
// period has ended or a report was taken.
func (c *chunk) release(d *Device, device uint32) {
	fs := d.faults
	if len(fs.held) == 0 || fs.active[record.Dropout] != nil || fs.active[record.StoreForward] != nil {
		return
	}
	keep := fs.held[:0]
	for i := range fs.held {
		h := &fs.held[i]
		if h.store != nil {
			h.store.holding--
			h.store = nil
		}
		if h.reorder != nil {
			if d.Seq < h.reorder.due {
				keep = append(keep, *h)
				continue
			}
			h.reorder.holding--
		}
		c.send(&h.ev, device, h.copies)
	}
	clear(fs.held[len(keep):])
	fs.held = keep
	if len(keep) == 0 {
		fs.held = nil // a long outage needs a lot of memory
	}
}

// settle logs the holders that are done, or all of them.
func (c *chunk) settle(d *Device, all bool) {
	fs := d.faults
	if len(fs.open) == 0 {
		return
	}
	fs.open = slices.DeleteFunc(fs.open, func(h *holder) bool {
		over := h.over || h.due > 0 && d.Seq >= h.due
		if !all && (!over || h.holding > 0) {
			return false
		}
		if h.rec.LastSeq >= h.rec.FirstSeq {
			c.log = append(c.log, h.rec)
		}
		return true
	})
}

// writeLog moves the faults of one device that ended in this tick to the output.
func (c *chunk) writeLog(device uint32) {
	if len(c.log) == 0 {
		return
	}
	for i := range c.log {
		c.totals.Faults[c.log[i].Type]++
		c.totals.Lost += uint64(c.log[i].Lost)
	}
	if c.faultLog >= 0 {
		slices.SortFunc(c.log, func(a, b record.Fault) int {
			return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.FirstSeq, b.FirstSeq))
		})
		b := c.out[c.faultLog]
		for i := range c.log {
			b.Data = record.JSON{}.AppendFault(b.Data, &c.log[i])
			b.Lines = append(b.Lines, sink.Line{Device: device, End: uint32(len(b.Data))})
		}
	}
	c.log = c.log[:0]
}

// finish ends all faults after the last tick. Its output is only fault records.
func (c *chunk) finish() {
	c.renewOutput()
	for i := range c.devices {
		if d := &c.devices[i]; d.faults != nil {
			c.finishFaults(d)
			c.writeLog(c.first + uint32(i))
		}
	}
}
