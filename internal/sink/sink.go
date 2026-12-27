// Package sink delivers encoded records.
package sink

import (
	"context"

	"github.com/vugarli/gpuls/internal/record"
)

// Batch holds encoded events in output order. Sinks share batches, so they
// must not change them.
type Batch struct {
	Data  []byte
	Lines []Line
}

// Line locates one event in a batch. It starts where the previous one ends.
type Line struct {
	Device uint32 // position in device order
	End    uint32
}

func (b *Batch) Events() int { return len(b.Lines) }

type Sink interface {
	// Encoder is the format the sink needs its events in.
	Encoder() record.Encoder
	// Send delivers the batches in order. An error means none of them count as
	// sent. Calls never overlap.
	Send(ctx context.Context, batches []*Batch) error
	Close() error
}

// RemoteSink delivers in parts, over several connections at once. Its Send only
// takes the events over, and Close waits until all of them are done.
type RemoteSink interface {
	Sink
	// Start is called once, before the first Send. The sink calls done, from
	// any goroutine, for every event exactly once: with nil if n events were
	// delivered, and with the error if they were given up. Cancelling ctx
	// aborts delivery.
	Start(ctx context.Context, done func(n int, err error))
	// Metrics can be called at any time.
	Metrics() (retries uint64, latency Latency)
}
