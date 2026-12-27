package sink

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vugarli/gpuls/internal/record"
)

const (
	firstWait = 250 * time.Millisecond // before the first retry; doubles each time
	maxWait   = 10 * time.Second
)

// HTTPConfig has no defaults, every field but Header and Secrets must be set.
type HTTPConfig struct {
	URL         string
	Header      http.Header
	Batch       int           // most events in a request
	Flush       time.Duration // most time an event waits for its request to fill up
	Connections int
	Timeout     time.Duration // of one attempt
	Retries     int
	// Texts to hide in errors, each followed by what to write instead.
	Secrets []string
}

// HTTPSink posts JSON Lines. Each device belongs to one connection, which has
// one request in flight, so the events of a device arrive in order.
type HTTPSink struct {
	cfg     HTTPConfig
	hide    *strings.Replacer
	conns   []*httpConn
	done    func(n int, err error)
	running sync.WaitGroup
	retries atomic.Uint64
	latency histogram
}

type httpConn struct {
	sink   *HTTPSink
	client http.Client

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

func NewHTTPSink(cfg HTTPConfig) *HTTPSink {
	s := &HTTPSink{cfg: cfg, hide: strings.NewReplacer(cfg.Secrets...)}
	for range cfg.Connections {
		// A transport of its own is what gives each one its own connection.
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.MaxConnsPerHost = 1
		s.conns = append(s.conns, &httpConn{
			sink: s, wake: make(chan struct{}, 1),
			client: http.Client{
				Transport:     t,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			},
		})
	}
	return s
}

func (*HTTPSink) Encoder() record.Encoder { return record.JSON{} }

func (s *HTTPSink) Start(ctx context.Context, done func(n int, err error)) {
	s.done = done
	for _, c := range s.conns {
		s.running.Go(func() { c.run(ctx) })
	}
}

func (s *HTTPSink) Metrics() (uint64, Latency) { return s.retries.Load(), s.latency.summary() }

// Send hands every event to the connection of its device. It does not wait:
// the queue limits how many events are on their way.
func (s *HTTPSink) Send(_ context.Context, batches []*Batch) error {
	for _, b := range batches {
		from := uint32(0)
		for _, l := range b.Lines {
			s.conns[l.Device%uint32(len(s.conns))].add(b.Data[from:l.End])
			from = l.End
		}
	}
	return nil
}

// Close sends what is left, without waiting for requests to fill up.
func (s *HTTPSink) Close() error {
	for _, c := range s.conns {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		signal(c.wake)
	}
	s.running.Wait()
	for _, c := range s.conns {
		// Only an aborted connection leaves something behind.
		for _, r := range append(c.full, c.filling) {
			if r.events > 0 {
				s.done(r.events, context.Canceled)
			}
		}
		c.client.CloseIdleConnections()
	}
	return nil
}

func (c *httpConn) add(line []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.filling.events == 0 {
		c.since = time.Now()
		signal(c.wake)
	}
	c.filling.body = append(c.filling.body, line...)
	c.filling.events++
	if c.filling.events >= c.sink.cfg.Batch {
		c.full = append(c.full, c.filling)
		c.filling = request{body: make([]byte, 0, len(c.filling.body))}
		signal(c.wake)
	}
}

func (c *httpConn) run(ctx context.Context) {
	for ctx.Err() == nil {
		r, wait, more := c.next()
		if r.events > 0 {
			c.sink.done(r.events, c.deliver(ctx, r.body))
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
func (c *httpConn) next() (r request, wait time.Duration, more bool) {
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
	wait = c.sink.cfg.Flush - time.Since(c.since)
	if c.closed || wait <= 0 {
		r, c.filling = c.filling, request{}
		return r, 0, true
	}
	return r, wait, true
}

// deliver sends one request, again if that may help.
func (c *httpConn) deliver(ctx context.Context, body []byte) error {
	wait := firstWait
	for attempt := 0; ; attempt++ {
		again, err := c.post(ctx, body)
		if err == nil || ctx.Err() != nil {
			return err
		}
		if !again || attempt == c.sink.cfg.Retries {
			return err
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return err
		}
		wait = min(maxWait, 2*wait)
		c.sink.retries.Add(1)
	}
}

// post makes one attempt, and tells whether another one makes sense.
func (c *httpConn) post(ctx context.Context, body []byte) (again bool, err error) {
	cfg := &c.sink.cfg
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(body))
	if err != nil {
		return false, errors.New(c.sink.hide.Replace(plain(err).Error()))
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	req.Header.Set("User-Agent", "gpulse")
	for name, values := range cfg.Header {
		req.Header[name] = values
	}
	if host := req.Header.Get("Host"); host != "" {
		req.Host = host
	}

	start := time.Now()
	resp, err := c.client.Do(req)
	if errors.Is(err, context.DeadlineExceeded) {
		c.sink.latency.add(time.Since(start))
		return true, fmt.Errorf("no answer within %v", cfg.Timeout)
	}
	if err != nil {
		return true, errors.New(c.sink.hide.Replace(plain(err).Error()))
	}
	// A connection can only be used again once its answer was read.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	c.sink.latency.add(time.Since(start))

	code := resp.StatusCode
	if code >= 200 && code < 300 {
		return false, nil
	}
	return code == http.StatusTooManyRequests || code >= 500, fmt.Errorf("the server answered %d %s", code, http.StatusText(code))
}

// plain takes the address off an error, which can hold a secret.
func plain(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}
