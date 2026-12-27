package sim

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vugarli/gpuls/internal/record"
	"github.com/vugarli/gpuls/internal/sink"
)

type Engine struct {
	config Config
	stats  []sink.Stats
	totals Totals
	pace   Pace

	// For Progress, which can be called while Run is busy.
	mu         sync.Mutex
	queues     []*sink.Queue
	start      time.Time // zero until the first tick
	generating bool
	tick       atomic.Int64 // number of finished ticks
	events     atomic.Uint64
}

// Totals counts what a run generated. It does not depend on delivery.
type Totals struct {
	Reports uint64 // fixes taken by all devices
	Events  uint64 // events that left a device, with copies
	Lost    uint64 // events that were held by a fault and never sent
	Faults  [record.FaultTypes]uint64
}

func (t *Totals) add(o *Totals) {
	t.Reports += o.Reports
	t.Events += o.Events
	t.Lost += o.Lost
	for i, n := range o.Faults {
		t.Faults[i] += n
	}
}

// Pace tells how a run kept up with its speedup.
type Pace struct {
	Simulated time.Duration // virtual time that was generated
	Planned   time.Duration // wall time for that, 0 if unthrottled
	Took      time.Duration // wall time it really took, at least Planned
	Behind    time.Duration // the furthest a tick was behind its time
	Drain     time.Duration // wall time after that until the sinks were done
}

// Progress is a snapshot of a run.
type Progress struct {
	Simulated   time.Duration
	Events      uint64
	Undelivered uint64 // failed or dropped, of all sinks together
	Behind      time.Duration
}

func NewEngine(cnfg Config) (*Engine, error) {
	cnfg.applyDefaults()
	if err := cnfg.validate(); err != nil {
		return nil, err
	}
	return &Engine{config: cnfg}, nil
}

// Stats returns the delivery counts of each sink, in the order of
// Config.Sinks, then of Config.Truth and Config.FaultLog if they are set. Call
// it after Run.
func (e *Engine) Stats() []sink.Stats { return e.stats }

// Totals and Pace describe the run. Call them after Run.
func (e *Engine) Totals() Totals { return e.totals }
func (e *Engine) Pace() Pace     { return e.pace }

// Progress can be called at any time, from any goroutine.
func (e *Engine) Progress() Progress {
	e.mu.Lock()
	queues, start, generating := e.queues, e.start, e.generating
	e.mu.Unlock()
	p := Progress{Simulated: time.Duration(e.tick.Load()) * e.config.TickDuration, Events: e.events.Load()}
	for _, q := range queues {
		s := q.Stats()
		p.Undelivered += s.Failed + s.Dropped
	}
	if generating && e.config.SimSpeedup > 0 {
		p.Behind = max(0, time.Since(start)-e.planned(p.Simulated))
	}
	return p
}

// planned is the wall time that some virtual time should take.
func (e *Engine) planned(simulated time.Duration) time.Duration {
	if e.config.SimSpeedup == 0 {
		return 0
	}
	return time.Duration(float64(simulated) / e.config.SimSpeedup)
}

// Run simulates until SimDuration is over or ctx is cancelled, then delivers
// what is queued. After a cancel, delivery gets at most DrainTimeout.
func (e *Engine) Run(ctx context.Context) error {
	delivery, abort := context.WithCancel(context.Background())
	defer abort()
	defer context.AfterFunc(ctx, func() {
		select {
		case <-time.After(e.config.DrainTimeout):
			abort()
		case <-delivery.Done():
		}
	})()

	outputs := slices.Clone(e.config.Sinks)
	if e.config.Truth != nil {
		outputs = append(outputs, *e.config.Truth)
	}
	if e.config.FaultLog != nil {
		outputs = append(outputs, *e.config.FaultLog)
	}
	queues := make([]*sink.Queue, len(outputs))
	for i, o := range outputs {
		queues[i] = sink.NewQueue(delivery, o.Sink, o.Queue, o.WhenSlow)
	}

	// Sinks that need the same format share its encoder and batches.
	var encoders []record.Encoder
	format := make([]int, len(outputs)) // index into chunk.out, by output
	for i, o := range e.config.Sinks {
		enc := o.Sink.Encoder()
		format[i] = slices.Index(encoders, enc)
		if format[i] < 0 {
			format[i] = len(encoders)
			encoders = append(encoders, enc)
		}
	}
	// Truth and the fault log come after the encoders' batches.
	for i := len(e.config.Sinks); i < len(outputs); i++ {
		format[i] = len(encoders) + i - len(e.config.Sinks)
	}

	push := func(chunks []*chunk) {
		for i, q := range queues {
			batches := make([]*sink.Batch, len(chunks))
			for j, c := range chunks {
				batches[j] = c.out[format[i]]
			}
			q.Push(ctx, batches)
		}
	}
	chunks := e.spawn(encoders)
	e.mu.Lock()
	e.queues, e.start, e.generating = queues, time.Now(), true
	e.mu.Unlock()
	err := e.generate(ctx, chunks, push)
	e.pace.Simulated = time.Duration(e.tick.Load()) * e.config.TickDuration
	e.pace.Planned = e.planned(e.pace.Simulated)
	// The last tick is not followed by a wait.
	e.pace.Took = max(time.Since(e.start), e.pace.Planned)
	e.mu.Lock()
	e.generating = false
	e.mu.Unlock()

	for _, c := range chunks {
		c.finish()
		e.totals.add(&c.totals)
	}
	if e.config.FaultLog != nil {
		push(chunks)
	}
	drain := time.Now()

	errs := []error{err}
	e.stats = make([]sink.Stats, len(queues))
	for i, q := range queues {
		if err := q.Close(delivery); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", outputs[i].Name, err))
		}
		e.stats[i] = q.Stats()
	}
	e.pace.Drain = time.Since(drain)
	return errors.Join(errs...)
}

// generate is the tick loop. It calls emit after every tick, when all chunks
// have run. Chunks are in device order, so their output joined in that order
// is sorted, however many workers there are.
func (e *Engine) generate(ctx context.Context, chunks []*chunk, emit func([]*chunk)) error {
	cfg := &e.config

	var (
		tick int64
		next atomic.Int64 // next chunk to claim
		wg   sync.WaitGroup
	)
	workers := min(cfg.Workers, len(chunks))
	start := make(chan struct{})
	defer close(start)
	for range workers {
		go func() {
			for range start {
				for i := next.Add(1) - 1; i < int64(len(chunks)); i = next.Add(1) - 1 {
					chunks[i].run(tick, tick+1, cfg.StartTime, cfg.TickDuration)
				}
				wg.Done()
			}
		}()
	}

	for ; ; tick++ {
		e.tick.Store(tick)
		simOffset := time.Duration(tick) * cfg.TickDuration
		if cfg.SimSpeedup > 0 {
			e.pace.Behind = max(e.pace.Behind, time.Since(e.start)-e.planned(simOffset))
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if cfg.SimDuration > 0 && simOffset >= cfg.SimDuration {
			return nil
		}

		// 0 unthrottled, 1 real-time, N Nx speedup
		if cfg.SimSpeedup > 0 {
			target := e.start.Add(e.planned(simOffset))
			if wait := time.Until(target); wait > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(wait):
				}
			}
		}

		next.Store(0)
		wg.Add(workers)
		for range workers {
			start <- struct{}{}
		}
		wg.Wait()
		emit(chunks)
		events := uint64(0)
		for _, c := range chunks {
			events += c.totals.Events
		}
		e.events.Store(events)
	}
}
