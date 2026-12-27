package sink

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// WhenSlow says what happens to new events when a sink's queue is full.
type WhenSlow int

const (
	Wait WhenSlow = iota // hold up the run
	Drop                 // discard and count them
)

const (
	DefaultQueue = 100_000 // events

	// Most events passed to one Send, unless a single batch has more. It limits
	// how much one failed Send loses.
	maxSend = 4096

	// How long a sink may take to notice that its context was cancelled.
	stopGrace = 250 * time.Millisecond
)

// Stats counts events. After Close, Sent, Failed and Dropped add up to all
// events pushed.
type Stats struct {
	Sent, Failed, Dropped uint64
	FirstErr              error

	// For a RemoteSink only.
	Retries uint64 // requests that were sent again
	Latency Latency
}

// Queue feeds one sink from its own goroutine, so that a slow sink does not
// hold up the others. Push and Close must be called from one goroutine.
type Queue struct {
	sink     Sink
	remote   RemoteSink // the same sink, or nil if it isn't one
	limit    int
	whenSlow WhenSlow

	mu        sync.Mutex
	items     []*Batch
	events    int // waiting, or taken by the sink and not done
	closed    bool
	abandoned bool // Close gave up on a stuck Send, whose events are already counted
	stats     Stats

	ready chan struct{} // items were added, or closed was set
	room  chan struct{} // events were removed

	done     chan struct{}
	closeErr error // set before done is closed
}

// NewQueue starts delivering to s. Cancelling ctx aborts delivery, and
// everything not yet sent then counts as dropped.
func NewQueue(ctx context.Context, s Sink, limit int, whenSlow WhenSlow) *Queue {
	q := &Queue{
		sink: s, limit: limit, whenSlow: whenSlow,
		ready: make(chan struct{}, 1), room: make(chan struct{}, 1), done: make(chan struct{}),
	}
	if r, ok := s.(RemoteSink); ok {
		q.remote = r
		r.Start(ctx, func(n int, err error) { q.sent(ctx, n, err) })
	}
	go q.deliver(ctx)
	return q
}

// Push adds batches in order. With Wait it blocks while the queue is full;
// cancelling ctx ends the wait and queues the rest above the limit, so that
// every sink still gets the whole tick.
func (q *Queue) Push(ctx context.Context, batches []*Batch) {
	q.mu.Lock()
	for _, b := range batches {
		n := b.Events()
		if n == 0 {
			continue
		}
		for !q.fits(n) && q.whenSlow == Wait && ctx.Err() == nil {
			q.mu.Unlock()
			signal(q.ready)
			select {
			case <-q.room:
			case <-ctx.Done():
			}
			q.mu.Lock()
		}
		if !q.fits(n) && q.whenSlow == Drop {
			q.stats.Dropped += uint64(n)
			continue
		}
		q.items = append(q.items, b)
		q.events += n
	}
	q.mu.Unlock()
	signal(q.ready)
}

// A batch larger than the whole queue is let in once the queue is empty.
func (q *Queue) fits(n int) bool { return q.events == 0 || q.events+n <= q.limit }

// Close delivers what is queued and closes the sink. It returns shortly after
// ctx, which must be the one given to NewQueue, is cancelled.
func (q *Queue) Close(ctx context.Context) error {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	signal(q.ready)

	select {
	case <-q.done:
		return q.closeErr
	case <-ctx.Done():
	}
	select {
	case <-q.done:
		return q.closeErr
	case <-time.After(stopGrace):
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	q.abandoned = true
	q.stats.Dropped += uint64(q.events)
	return errors.New("sink did not stop in time")
}

func (q *Queue) Stats() Stats {
	q.mu.Lock()
	s := q.stats
	q.mu.Unlock()
	if q.remote != nil {
		s.Retries, s.Latency = q.remote.Metrics()
	}
	return s
}

func (q *Queue) deliver(ctx context.Context) {
	defer close(q.done)
	for {
		batches, n := q.take(ctx)
		if n == 0 {
			break
		}
		err := q.sink.Send(ctx, batches)
		if q.remote == nil {
			q.sent(ctx, n, err)
		}
	}
	q.closeErr = q.sink.Close()
}

// take waits for events. It returns none once the queue is finished or aborted.
func (q *Queue) take(ctx context.Context) ([]*Batch, int) {
	for {
		q.mu.Lock()
		if ctx.Err() != nil {
			if !q.abandoned {
				// A remote sink reports what it has taken itself.
				for _, b := range q.items {
					q.stats.Dropped += uint64(b.Events())
					q.events -= b.Events()
				}
			}
			q.items = nil
			q.mu.Unlock()
			return nil, 0
		}
		if len(q.items) > 0 {
			count, n := 1, q.items[0].Events()
			for count < len(q.items) && n+q.items[count].Events() <= maxSend {
				n += q.items[count].Events()
				count++
			}
			batches := slices.Clone(q.items[:count])
			q.items = slices.Delete(q.items, 0, count)
			q.mu.Unlock()
			return batches, n
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return nil, 0
		}
		select {
		case <-q.ready:
		case <-ctx.Done():
		}
	}
}

func (q *Queue) sent(ctx context.Context, n int, err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.abandoned {
		return
	}
	q.events -= n
	switch {
	case err == nil:
		q.stats.Sent += uint64(n)
	case ctx.Err() != nil:
		q.stats.Dropped += uint64(n)
	default:
		q.stats.Failed += uint64(n)
		if q.stats.FirstErr == nil {
			q.stats.FirstErr = err
		}
	}
	signal(q.room)
}

// signal wakes the one goroutine that waits on c, now or when it next looks.
func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}
