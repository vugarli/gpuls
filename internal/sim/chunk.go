package sim

import (
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/vugarli/gpuls/internal/record"
	"github.com/vugarli/gpuls/internal/sink"
)

const (
	maxChunk = 512 // keeps a chunk's devices within a typical CPU core's own cache
	minChunk = 8
)

// chunk is a run of neighbouring devices of one group, and the unit of work for
// a worker. Nothing in it is shared with other chunks while a tick runs.
type chunk struct {
	first       uint32 // place of devices[0] in device order
	devices     []Device
	mover       Mover
	reportEvery int64       // ticks
	noise       *noiseModel // nil means off
	encoders    []record.Encoder
	truth       int // place in out, or -1 if off
	faultLog    int // the same
	showFaults  bool
	src         stream
	rng         *rand.Rand // reads from src

	ev  record.Event   // reused, as a local one would be allocated for every event
	log []record.Fault // faults of the current device that ended in this tick
	totals Totals
	out []*sink.Batch  // the last run's events, one batch per encoder, then truth and fault log
}

// spawn creates the devices, already split into chunks in device order.
func (e *Engine) spawn(encoders []record.Encoder) []*chunk {
	cfg := &e.config
	outputs := len(encoders)
	truth, faultLog := -1, -1
	if cfg.Truth != nil {
		truth = outputs
		outputs++
	}
	if cfg.FaultLog != nil {
		faultLog = outputs
		outputs++
	}

	total := 0
	for _, g := range cfg.Groups {
		total += g.Count
	}
	// About four chunks per worker, so that one slow chunk doesn't leave the others idle.
	size := min(maxChunk, max(minChunk, total/(cfg.Workers*4)))

	var chunks []*chunk
	place := 0 // in device order, across groups
	for _, g := range cfg.Groups {
		mover := g.Mover(cfg.World, cfg.TickDuration)
		var noise *noiseModel
		if g.Noise != nil {
			noise = newNoiseModel(*g.Noise, cfg.TickDuration)
		}
		devices := cfg.newDevices(g, mover, noise)
		for first := 0; first < len(devices); first += size {
			c := &chunk{
				first:       uint32(place + first),
				devices:     devices[first:min(first+size, len(devices))],
				mover:       mover,
				reportEvery: int64(g.ReportEvery / cfg.TickDuration),
				noise:       noise,
				encoders:    encoders,
				truth:       truth,
				faultLog:    faultLog,
				showFaults:  cfg.ShowFaults,
				out:         make([]*sink.Batch, outputs),
			}
			c.rng = rand.New(&c.src)
			chunks = append(chunks, c)
		}
		place += len(devices)
	}
	return chunks
}

func (sc *Config) newDevices(g Group, mover Mover, noise *noiseModel) []Device {
	seed := uint64(sc.Seed)
	every := int64(g.ReportEvery / sc.TickDuration)
	rampTicks := float64(sc.RampUp / sc.TickDuration)
	faults := newFaultModels(g.Faults, sc.TickDuration)

	devices := make([]Device, g.Count)
	for i := range devices {
		start := newPCG(seed, g.Name, i, "start")
		rng := rand.New(&start)
		report := newPCG(seed, g.Name, i, "report")
		offset := rand.New(&report).Int64N(every)

		d := &devices[i]
		d.ID = g.Name + "-" + strconv.Itoa(i)
		d.Lat, d.Lon = sc.World.RandomPoint(rng)
		d.cruise = g.MinSpeed + rng.Float64()*(g.MaxSpeed-g.MinSpeed)
		mover.Start(d, rng)
		d.move = newPCG(seed, g.Name, i, "move")
		if noise != nil {
			noise.init(&d.noise, seed, g.Name, i)
		}
		d.start = int64(float64(i) / float64(g.Count) * rampTicks)
		// the first tick from start on that falls in the device's own slot
		d.nextReport = d.start + ((offset-d.start)%every+every)%every
		d.faults = newFaultState(faults, seed, g.Name, i, d.start)
	}
	return devices
}

// renewOutput starts new batches. Sinks may still hold the old ones, so they
// can't be reused.
func (c *chunk) renewOutput() {
	for i, old := range c.out {
		// The old size is a good guess for the new one.
		b := &sink.Batch{}
		if old != nil {
			b.Data = make([]byte, 0, len(old.Data)+len(old.Data)/8)
			b.Lines = make([]sink.Line, 0, len(old.Lines)+len(old.Lines)/8)
		}
		c.out[i] = b
	}
}

// send encodes an event and its copies, which follow it directly.
func (c *chunk) send(ev *record.Event, device uint32, copies int) {
	c.totals.Events += uint64(1 + copies)
	for j, enc := range c.encoders {
		b := c.out[j]
		for range 1 + copies {
			b.Data = enc.AppendEvent(b.Data, ev)
			b.Lines = append(b.Lines, sink.Line{Device: device, End: uint32(len(b.Data))})
		}
	}
}

// run simulates the ticks from up to, not including, to. The tick loop passes
// one tick at a time; a longer range would need its output split by tick.
func (c *chunk) run(from, to int64, start time.Time, tick time.Duration) {
	c.renewOutput()
	for t := from; t < to; t++ {
		now := start.Add(time.Duration(t) * tick).UnixMilli()
		for i := range c.devices {
			d := &c.devices[i]
			if t < d.start {
				continue
			}
			device := c.first + uint32(i)
			changed := d.faults != nil && t >= d.faults.wake
			if changed && !c.changePeriods(d, t, now) {
				d.start, d.faults = never, nil // the device is finished
				c.writeLog(device)
				continue
			}

			c.src.PCG = &d.move
			c.mover.Step(d, c.rng, t)
			if c.noise != nil {
				c.noise.advance(d, &c.src, c.rng)
			}
			if d.faults != nil && d.faults.drifting > 0 {
				c.advanceDrift(d.faults)
			}

			if t < d.nextReport {
				if changed {
					c.release(d, device)
					c.settle(d, false)
					c.writeLog(device)
				}
				continue
			}
			d.nextReport += c.reportEvery
			d.Seq++
			c.totals.Reports++

			c.ev = record.Event{
				ID: d.ID, Seq: d.Seq, TimeMs: now,
				Lat: d.Lat, Lon: d.Lon, Speed: d.Speed, Heading: d.Heading,
			}
			if c.truth >= 0 {
				b := c.out[c.truth]
				b.Data = record.JSON{}.AppendTruth(b.Data, &record.Truth{Event: c.ev, Stopped: d.Speed == 0})
				b.Lines = append(b.Lines, sink.Line{Device: device, End: uint32(len(b.Data))})
			}

			if c.noise != nil {
				c.noise.apply(&c.ev, d, &c.src, c.rng)
			}
			if d.faults == nil {
				c.send(&c.ev, device, 0)
				continue
			}
			c.faultyReport(d, device, t, now)
			c.writeLog(device)
		}
	}
}
