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
	"time"

	"github.com/vugarli/gpuls/internal/record"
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

// HTTPSink posts JSON Lines.
type HTTPSink struct {
	batcher
	cfg     HTTPConfig
	clients []*http.Client // one for each connection
}

func NewHTTPSink(cfg HTTPConfig) *HTTPSink {
	s := &HTTPSink{cfg: cfg, batcher: batcher{
		batch: cfg.Batch, flush: cfg.Flush, maxRetries: cfg.Retries, hide: strings.NewReplacer(cfg.Secrets...),
	}}
	for range cfg.Connections {
		// A transport of its own is what gives each one its own connection.
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.MaxConnsPerHost = 1
		client := &http.Client{
			Transport:     t,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		s.clients = append(s.clients, client)
		s.connect(func(ctx context.Context, r request) {
			s.done(r.events, s.retry(ctx, func() (bool, error) { return s.post(ctx, client, r.body) }))
		})
	}
	return s
}

func (*HTTPSink) Encoder() record.Encoder { return record.JSON{} }

func (s *HTTPSink) Close() error {
	err := s.batcher.Close()
	for _, c := range s.clients {
		c.CloseIdleConnections()
	}
	return err
}

// post makes one attempt, and tells whether another one makes sense.
func (s *HTTPSink) post(ctx context.Context, client *http.Client, body []byte) (again bool, err error) {
	cfg := &s.cfg
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(body))
	if err != nil {
		return false, errors.New(s.hide.Replace(plain(err).Error()))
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
	resp, err := client.Do(req)
	if errors.Is(err, context.DeadlineExceeded) {
		s.latency.add(time.Since(start))
		return true, fmt.Errorf("no answer within %v", cfg.Timeout)
	}
	if err != nil {
		return true, errors.New(s.hide.Replace(plain(err).Error()))
	}
	// A connection can only be used again once its answer was read.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	s.latency.add(time.Since(start))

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
