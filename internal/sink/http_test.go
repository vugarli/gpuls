package sink

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func httpConfig(url string) HTTPConfig {
	return HTTPConfig{URL: url, Batch: 5, Flush: time.Second, Connections: 3, Timeout: 10 * time.Second, Retries: 3}
}

// backend is a fake server that keeps the lines it accepted, by connection.
type backend struct {
	mu       sync.Mutex
	requests int
	lines    []string
	at       []time.Duration
	start    time.Time
	answer   func(n int, r *http.Request) (int, error) // n counts from 1
}

func (b *backend) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.requests++
	n := b.requests
	b.at = append(b.at, time.Since(b.start))
	b.mu.Unlock()
	code := 200
	if b.answer != nil {
		if code, err = b.answer(n, r); err != nil {
			return nil, err
		}
	}
	if code/100 == 2 {
		b.mu.Lock()
		b.lines = append(b.lines, strings.Fields(string(body))...)
		b.mu.Unlock()
	}
	return &http.Response{StatusCode: code, Body: http.NoBody, Request: r}, nil
}

// fakeHTTP connects a sink to b instead of the network, for use with synctest.
func fakeHTTP(cfg HTTPConfig, b *backend) *HTTPSink {
	s := NewHTTPSink(cfg)
	b.start = time.Now()
	for _, c := range s.conns {
		c.client.Transport = b
	}
	return s
}

// events has one line for each of the devices 0 to n-1, named device:round.
func events(n, round int) *Batch {
	b := &Batch{}
	for d := range n {
		b.Data = fmt.Appendf(b.Data, "%d:%d\n", d, round)
		b.Lines = append(b.Lines, Line{Device: uint32(d), End: uint32(len(b.Data))})
	}
	return b
}

// checkOrder fails unless lines has every round of every device, in order.
func checkOrder(t *testing.T, lines []string, devices, rounds int) {
	t.Helper()
	if len(lines) != devices*rounds {
		t.Errorf("got %d events, want %d", len(lines), devices*rounds)
	}
	next := map[int]int{}
	for _, l := range lines {
		var d, round int
		if _, err := fmt.Sscanf(l, "%d:%d", &d, &round); err != nil {
			t.Fatal(err)
		}
		if round != next[d] {
			t.Fatalf("device %d: event %d arrived when %d was due", d, round, next[d])
		}
		next[d]++
	}
}

func TestHTTPOverTheNetwork(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	byConn := map[string]map[string]bool{} // devices
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if r.Method != "POST" || r.URL.Path != "/ingest" || r.Header.Get("Content-Type") != "application/x-ndjson" || r.Header.Get("X-Key") != "k" {
			t.Errorf("got %s %s %v", r.Method, r.URL, r.Header)
		}
		if requests++; requests%7 == 0 {
			w.WriteHeader(503)
			return
		}
		if n := strings.Count(string(body), "\n"); n > 5 {
			t.Errorf("%d events in one request", n)
		}
		if byConn[r.RemoteAddr] == nil {
			byConn[r.RemoteAddr] = map[string]bool{}
		}
		for _, l := range strings.Fields(string(body)) {
			device, _, _ := strings.Cut(l, ":")
			byConn[r.RemoteAddr][device] = true
			lines = append(lines, l)
		}
		fmt.Fprint(w, "thanks")
	}))
	defer server.Close()

	cfg := httpConfig(server.URL + "/ingest")
	cfg.Header = http.Header{"X-Key": {"k"}}
	ctx := context.Background()
	q := NewQueue(ctx, NewHTTPSink(cfg), 1000, Wait)
	for round := range 10 {
		q.Push(ctx, []*Batch{events(12, round)})
	}
	if err := q.Close(ctx); err != nil {
		t.Fatal(err)
	}
	checkOrder(t, lines, 12, 10)
	if len(byConn) != 3 {
		t.Errorf("%d connections, want 3", len(byConn))
	}
	for addr, devices := range byConn {
		if len(devices) != 4 {
			t.Errorf("%s carried the devices %v, want a third of them", addr, devices)
		}
	}
	s := q.Stats()
	if s.Sent != 120 || s.Failed+s.Dropped != 0 || s.Retries == 0 || s.Latency.Requests != uint64(requests) || s.Latency.Max <= 0 {
		t.Errorf("got %+v for %d requests", s, requests)
	}
}

func TestHTTPRetries(t *testing.T) {
	refused := errors.New("connection refused")
	for name, c := range map[string]struct {
		answer   func(n int, r *http.Request) (int, error)
		requests int
		failed   uint64
		took     time.Duration
	}{
		"fine":            {func(int, *http.Request) (int, error) { return 204, nil }, 1, 0, 0},
		"busy, then ok":   {func(n int, _ *http.Request) (int, error) { return []int{429, 500, 200}[n-1], nil }, 3, 0, 750 * time.Millisecond},
		"always down":     {func(int, *http.Request) (int, error) { return 0, refused }, 4, 5, 1750 * time.Millisecond},
		"bad request":     {func(int, *http.Request) (int, error) { return 400, nil }, 1, 5, 0},
		"redirect":        {func(int, *http.Request) (int, error) { return 302, nil }, 1, 5, 0},
		"never an answer": {func(_ int, r *http.Request) (int, error) { <-r.Context().Done(); return 0, r.Context().Err() }, 4, 5, 41750 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := &backend{answer: c.answer}
				cfg := httpConfig("http://test")
				cfg.Connections = 1
				ctx := context.Background()
				q := NewQueue(ctx, fakeHTTP(cfg, b), 100, Wait)
				q.Push(ctx, []*Batch{events(5, 0)})
				q.Close(ctx)
				s := q.Stats()
				if b.requests != c.requests || s.Failed != c.failed || s.Sent != 5-c.failed || s.Dropped != 0 || s.Retries != uint64(c.requests-1) {
					t.Errorf("%d requests, %+v", b.requests, s)
				}
				if took := time.Since(b.start); took != c.took {
					t.Errorf("took %v, want %v", took, c.took)
				}
				if (s.FirstErr != nil) != (c.failed > 0) {
					t.Errorf("error %v", s.FirstErr)
				}
			})
		})
	}
}

// Later batches wait for the retry of an earlier one, and only on its connection.
func TestHTTPKeepsOrderAfterRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &backend{}
		b.answer = func(n int, _ *http.Request) (int, error) {
			if n%4 != 0 {
				return 503, nil
			}
			return 200, nil
		}
		cfg := httpConfig("http://test")
		cfg.Retries = 100
		ctx := context.Background()
		q := NewQueue(ctx, fakeHTTP(cfg, b), 40, Wait)
		for round := range 30 {
			q.Push(ctx, []*Batch{events(10, round)})
		}
		q.Close(ctx)
		checkOrder(t, b.lines, 10, 30)
	})
}

func TestHTTPFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &backend{}
		cfg := httpConfig("http://test")
		cfg.Connections = 1
		ctx := context.Background()
		q := NewQueue(ctx, fakeHTTP(cfg, b), 100, Wait)
		q.Push(ctx, []*Batch{events(2, 0)})
		time.Sleep(600 * time.Millisecond)
		q.Push(ctx, []*Batch{events(2, 1)}) // does not start the wait again
		time.Sleep(time.Second)
		q.Push(ctx, []*Batch{events(5, 2)}) // full at once
		time.Sleep(time.Second)
		q.Push(ctx, []*Batch{events(1, 3)}) // Close does not wait
		q.Close(ctx)
		if want := []time.Duration{time.Second, 1600 * time.Millisecond, 2600 * time.Millisecond}; fmt.Sprint(b.at) != fmt.Sprint(want) {
			t.Errorf("requests at %v, want %v", b.at, want)
		}
		if s := q.Stats(); s.Sent != 10 {
			t.Errorf("got %+v", s)
		}
	})
}

// However a delivery is aborted, every event is counted once.
func TestHTTPAbort(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &backend{answer: func(n int, r *http.Request) (int, error) {
			if n <= 2 {
				return 200, nil
			}
			<-r.Context().Done()
			return 0, r.Context().Err()
		}}
		ctx, cancel := context.WithCancel(context.Background())
		q := NewQueue(ctx, fakeHTTP(httpConfig("http://test"), b), 100, Drop)
		for round := range 20 {
			q.Push(ctx, []*Batch{events(10, round)})
			synctest.Wait()
		}
		time.AfterFunc(3*time.Second, cancel)
		if err := q.Close(ctx); err != nil {
			t.Error(err)
		}
		if s := q.Stats(); s.Sent != 10 || s.Failed != 0 || s.Dropped != 190 {
			t.Errorf("got %+v", s)
		}
	})
}

func TestHTTPErrorsHideSecrets(t *testing.T) {
	cfg := httpConfig("http://user:hunter2@127.0.0.1:1/x?key=swordfish")
	cfg.Retries = 0
	cfg.Secrets = []string{"127.0.0.1", "${HOST}"}
	ctx := context.Background()
	q := NewQueue(ctx, NewHTTPSink(cfg), 100, Wait)
	q.Push(ctx, []*Batch{events(1, 0)})
	q.Close(ctx)
	err := q.Stats().FirstErr
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, secret := range []string{"hunter2", "swordfish", "127.0.0.1"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%q shows %s", err, secret)
		}
	}
	if !strings.Contains(err.Error(), "${HOST}") {
		t.Errorf("%q does not say where the connection failed", err)
	}
}

func TestLatency(t *testing.T) {
	var h histogram
	if got := h.summary(); got != (Latency{}) {
		t.Errorf("empty: %+v", got)
	}
	for i := range 1000 {
		h.add(time.Duration(i+1) * time.Millisecond)
	}
	got := h.summary()
	for _, c := range []struct{ got, want time.Duration }{
		{got.P50, 500 * time.Millisecond}, {got.P95, 950 * time.Millisecond}, {got.P99, 990 * time.Millisecond},
	} {
		if c.got < c.want || float64(c.got) > float64(c.want)*1.016 {
			t.Errorf("got %v, want %v or up to 1.6%% more", c.got, c.want)
		}
	}
	if got.Max != time.Second || got.Requests != 1000 {
		t.Errorf("got %+v", got)
	}
	h.add(1<<63 - 1) // must fit
	h.add(-1)
}

func BenchmarkHTTPSink(b *testing.B) {
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body) }))
	defer server.Close()
	cfg := httpConfig(server.URL)
	cfg.Batch, cfg.Connections = 500, 8
	batch := &Batch{}
	for d := range 512 {
		batch.Data = append(batch.Data, strings.Repeat("x", 129)+"\n"...)
		batch.Lines = append(batch.Lines, Line{Device: uint32(d), End: uint32(len(batch.Data))})
	}
	ctx := context.Background()
	q := NewQueue(ctx, NewHTTPSink(cfg), DefaultQueue, Wait)
	for b.Loop() {
		q.Push(ctx, []*Batch{batch})
	}
	q.Close(ctx)
	if s := q.Stats(); s.Sent != uint64(b.N)*512 {
		b.Fatalf("got %+v", s)
	}
	b.ReportMetric(float64(b.N)*512/b.Elapsed().Seconds()/1e6, "Mevents/s")
}
