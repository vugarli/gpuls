package sim

import (
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/vugarli/gpuls/internal/record"
	"github.com/vugarli/gpuls/internal/sink"
)

const (
	groupName = "device" // the only group until scenario files define them

	maxChunk = 512 // keeps a chunk's devices within a typical CPU core's own cache
	minChunk = 8
)

// chunk is a run of neighbouring devices, and the unit of work for a worker.
// Nothing in it is shared with other chunks while a tick runs.
type chunk struct {
	first    uint32 // place of devices[0] in device order
	devices  []Device
	mover    Mover
	encoders []record.Encoder
	src      stream
	rng      *rand.Rand // reads from src

	ev  record.Event  // reused, as a local one would be allocated for every event
	out []*sink.Batch // the last run's events, one batch per encoder
}

// spawn creates the devices, already split into chunks in device order.
func (e *Engine) spawn(encoders []record.Encoder) []*chunk {
	cfg := &e.config
	seed := uint64(cfg.Seed)
	mover := cfg.Mover(cfg.World, cfg.TickDuration)

	devices := make([]Device, cfg.Entities)
	for i := range devices {
		start := newPCG(seed, groupName, i, "start")
		rng := rand.New(&start)
		lat, lon := cfg.World.RandomPoint(rng)
		devices[i] = Device{
			ID:    groupName + "-" + strconv.Itoa(i),
			Lat:   lat,
			Lon:   lon,
			Speed: cfg.MinSpeed + rng.Float64()*(cfg.MaxSpeed-cfg.MinSpeed),
			move:  newPCG(seed, groupName, i, "move"),
		}
	}

	// About four chunks per worker, so that one slow chunk doesn't leave the others idle.
	size := min(maxChunk, max(minChunk, len(devices)/(cfg.Workers*4)))
	var chunks []*chunk
	for first := 0; first < len(devices); first += size {
		c := &chunk{
			first:    uint32(first),
			devices:  devices[first:min(first+size, len(devices))],
			mover:    mover,
			encoders: encoders,
			out:      make([]*sink.Batch, len(encoders)),
		}
		c.rng = rand.New(&c.src)
		chunks = append(chunks, c)
	}
	return chunks
}

// run simulates the ticks from up to, not including, to. The tick loop passes
// one tick at a time; a longer range would need its output split by tick.
func (c *chunk) run(from, to int64, start time.Time, tick time.Duration) {
	for i, old := range c.out {
		// Sinks may still hold the old batch, so it can't be reused. Its size is a
		// good guess for the new one.
		size := 0
		if old != nil {
			size = len(old.Data) + len(old.Data)/16
		}
		c.out[i] = &sink.Batch{
			Data:  make([]byte, 0, size),
			Lines: make([]sink.Line, 0, len(c.devices)),
		}
	}
	for t := from; t < to; t++ {
		now := start.Add(time.Duration(t) * tick).UnixMilli()
		for i := range c.devices {
			d := &c.devices[i]
			c.src.PCG = &d.move
			c.mover.Step(d, c.rng, t)
			d.Seq++

			// TODO capture truth
			// TODO apply noise
			// TODO apply fault

			c.ev = record.Event{
				ID: d.ID, Seq: d.Seq, TimeMs: now,
				Lat: d.Lat, Lon: d.Lon, Speed: d.Speed, Heading: d.Heading,
			}
			for j, enc := range c.encoders {
				b := c.out[j]
				b.Data = enc.AppendEvent(b.Data, &c.ev)
				b.Lines = append(b.Lines, sink.Line{Device: c.first + uint32(i), End: uint32(len(b.Data))})
			}
		}
	}
}
