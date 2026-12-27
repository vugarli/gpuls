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
	err := e.generate(ctx, chunks, push)
	if e.config.FaultLog != nil {
		for _, c := range chunks {
			c.finish()
		}
		push(chunks)
	}

	errs := []error{err}
	e.stats = make([]sink.Stats, len(queues))
	for i, q := range queues {
		if err := q.Close(delivery); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", outputs[i].Name, err))
		}
		e.stats[i] = q.Stats()
	}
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

	wallStart := time.Now()
	for ; ; tick++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		simOffset := time.Duration(tick) * cfg.TickDuration
		if cfg.SimDuration > 0 && simOffset >= cfg.SimDuration {
			return nil
		}

		// 0 unthrottled, 1 real-time, N Nx speedup
		if cfg.SimSpeedup > 0 {
			target := wallStart.Add(time.Duration(float64(simOffset) / cfg.SimSpeedup))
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
	}
}
