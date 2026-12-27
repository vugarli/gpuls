package sink

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// stubSink runs send for every Send, and otherwise behaves like MemSink.
type stubSink struct {
	MemSink
	send func(context.Context) error
}

func (s *stubSink) Send(ctx context.Context, batches []*Batch) error {
	if err := s.send(ctx); err != nil {
		return err
	}
	return s.MemSink.Send(ctx, batches)
}

func untilCancelled(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestQueueDeliversInOrder(t *testing.T) {
	ctx := context.Background()
	s := &MemSink{}
	q := NewQueue(ctx, s, 2, Wait) // far smaller than the input, so Push has to wait
	var want string
	for i := range 200 {
		line := string(rune('a'+i%26)) + "\n"
		want += line + line + line
		q.Push(ctx, []*Batch{batch(line), batch(), batch(line, line)})
	}
	if err := q.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if string(s.Bytes()) != want {
		t.Error("output differs from input")
	}
	if got := q.Stats(); got != (Stats{Sent: 600}) {
		t.Errorf("got %+v", got)
	}
}

func TestQueueCountsFailures(t *testing.T) {
	ctx := context.Background()
	broken := errors.New("broken")
	q := NewQueue(ctx, &stubSink{send: func(context.Context) error { return broken }}, 10, Wait)
	for range 5 {
		q.Push(ctx, []*Batch{batch("a", "b")})
	}
	q.Close(ctx)
	if got := q.Stats(); got != (Stats{Failed: 10, FirstErr: broken}) {
		t.Errorf("got %+v", got)
	}
}

func TestQueueDropsWhenFull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		q := NewQueue(ctx, &stubSink{send: untilCancelled}, 10, Drop)
		for range 100 {
			q.Push(ctx, []*Batch{batch("a")}) // must never block
		}
		if got := q.Stats(); got != (Stats{Dropped: 90}) {
			t.Errorf("while stalled: %+v", got)
		}
		cancel()
		q.Close(ctx)
		if got := q.Stats(); got != (Stats{Dropped: 100}) {
			t.Errorf("after abort: %+v", got)
		}
	})
}

func TestQueueWaitEndsOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		send, abort := context.WithCancel(context.Background())
		run, stop := context.WithCancel(context.Background())
		q := NewQueue(send, &stubSink{send: func(context.Context) error {
			time.Sleep(time.Minute)
			return nil
		}}, 1, Wait)

		time.AfterFunc(time.Second, stop)
		q.Push(run, []*Batch{batch("a"), batch("b"), batch("c")})
		q.Close(send)
		abort()
		if got := q.Stats(); got != (Stats{Sent: 3}) {
			t.Errorf("got %+v", got)
		}
	})
}

func TestQueueAbandonsStuckSink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		q := NewQueue(ctx, &stubSink{send: func(context.Context) error {
			time.Sleep(time.Hour) // ignores ctx
			return nil
		}}, 10, Wait)
		q.Push(ctx, []*Batch{batch("a", "b")})
		synctest.Wait() // the first batch is being sent
		q.Push(ctx, []*Batch{batch("c")})
		cancel()
		start := time.Now()
		if err := q.Close(ctx); err == nil {
			t.Error("expected an error")
		}
		if took := time.Since(start); took > time.Second {
			t.Errorf("Close took %v", took)
		}
		time.Sleep(2 * time.Hour) // the late Send must not be counted again
		if got := q.Stats(); got != (Stats{Dropped: 3}) {
			t.Errorf("got %+v", got)
		}
	})
}
