package sink

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	firstWait = 250 * time.Millisecond // before the first retry; doubles each time
	maxWait   = 10 * time.Second
)

// batcher is the part that sinks share which send several events per request.
// Each device belongs to one connection, which has one request in flight, so
// the events of a device arrive in order.
type batcher struct {
	batch      int           // most events in a request
	flush      time.Duration // most time an event waits for its request to fill up
	maxRetries int
	hide       *strings.Replacer // for secrets in errors
	conns      []*batchConn
	done       func(n int, err error)
	running    sync.WaitGroup
	retries    atomic.Uint64
	latency    histogram
}

type batchConn struct {
	*batcher
	// deliver sends one request, and calls done for all of its events.
	deliver func(ctx context.Context, r request)

	mu      sync.Mutex
	full    []request // ready to go
	filling request
	since   time.Time // when filling got its first event
	closed  bool

	wake chan struct{} // full, closed, or the first event of filling changed
}

type request struct {
	body   []byte
	events int
}

// connect adds a connection. It is only for use before Start.
func (b *batcher) connect(deliver func(ctx context.Context, r request)) {
	b.conns = append(b.conns, &batchConn{batcher: b, deliver: deliver, wake: make(chan struct{}, 1)})
}

func (b *batcher) Start(ctx context.Context, done func(n int, err error)) {
	b.done = done
	for _, c := range b.conns {
		b.running.Go(func() { c.run(ctx) })
	}
}

func (b *batcher) Metrics() (uint64, Latency) { return b.retries.Load(), b.latency.summary() }

// Send hands every event to the connection of its device. It does not wait:
// the queue limits how many events are on their way.
func (b *batcher) Send(_ context.Context, batches []*Batch) error {
	for _, batch := range batches {
		from := uint32(0)
		for _, l := range batch.Lines {
			b.conns[l.Device%uint32(len(b.conns))].add(batch.Data[from:l.End])
			from = l.End
		}
	}
	return nil
}

// Close sends what is left, without waiting for requests to fill up.
func (b *batcher) Close() error {
	for _, c := range b.conns {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		signal(c.wake)
	}
	b.running.Wait()
	for _, c := range b.conns {
		// Only an aborted connection leaves something behind.
		for _, r := range append(c.full, c.filling) {
			if r.events > 0 {
				b.done(r.events, context.Canceled)
			}
		}
	}
	return nil
}

// retry calls attempt until it succeeds, says that another one makes no sense,
// or there were too many.
func (b *batcher) retry(ctx context.Context, attempt func() (again bool, err error)) error {
	wait := firstWait
	for n := 0; ; n++ {
		again, err := attempt()
		if err == nil || ctx.Err() != nil || !again || n == b.maxRetries {
			return err
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return err
		}
		wait = min(maxWait, 2*wait)
		b.retries.Add(1)
	}
}

func (c *batchConn) add(event []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.filling.events == 0 {
		c.since = time.Now()
		signal(c.wake)
	}
	c.filling.body = append(c.filling.body, event...)
	c.filling.events++
	if c.filling.events >= c.batch {
		c.full = append(c.full, c.filling)
		c.filling = request{body: make([]byte, 0, len(c.filling.body))}
		signal(c.wake)
	}
}

func (c *batchConn) run(ctx context.Context) {
	for ctx.Err() == nil {
		r, wait, more := c.next()
		if r.events > 0 {
			c.deliver(ctx, r)
			continue
		}
		if !more {
			return
		}
		var flush <-chan time.Time
		if wait > 0 {
			flush = time.After(wait)
		}
		select {
		case <-c.wake:
		case <-flush:
		case <-ctx.Done():
		}
	}
}

// next takes a request that is due. If there is none, it returns how long the
// one being filled can still wait, or 0 if that is empty. more is false once
// the connection is closed and has nothing left.
func (c *batchConn) next() (r request, wait time.Duration, more bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.full) > 0 {
		r = c.full[0]
		c.full[0] = request{}
		c.full = c.full[1:]
		return r, 0, true
	}
	if c.filling.events == 0 {
		return r, 0, !c.closed
	}
	wait = c.flush - time.Since(c.since)
	if c.closed || wait <= 0 {
		r, c.filling = c.filling, request{}
		return r, 0, true
	}
	return r, wait, true
}
