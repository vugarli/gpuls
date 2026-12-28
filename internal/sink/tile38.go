package sink

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/vugarli/gpuls/internal/record"
)

// Tile38Config has no defaults, every field but Password and Secrets must be set.
type Tile38Config struct {
	Host        string // with port
	Password    string
	Key         string        // the collection, can contain {group}
	Batch       int           // most events sent at once
	Flush       time.Duration // most time an event waits for its batch to fill up
	Connections int
	Timeout     time.Duration // of one attempt
	Retries     int
	// Texts to hide in errors, each followed by what to write instead.
	Secrets []string
}

// Tile38Sink sets the current position of each device, with one command per
// event. A batch is written without waiting for the replies in between.
type Tile38Sink struct {
	batcher
	cfg   Tile38Config
	links []*tile38Link
}

// tile38Link is one connection, which is opened when it is needed.
type tile38Link struct {
	sink *Tile38Sink
	conn net.Conn // nil if there is none
	in   *bufio.Reader
}

// replies counts the answers to the commands of a batch, which come in order.
type replies struct {
	ok, rejected int
	why          error // of the first rejected one
}

func NewTile38Sink(cfg Tile38Config) *Tile38Sink {
	s := &Tile38Sink{cfg: cfg, batcher: batcher{
		batch: cfg.Batch, flush: cfg.Flush, maxRetries: cfg.Retries, hide: strings.NewReplacer(cfg.Secrets...),
	}}
	for range cfg.Connections {
		l := &tile38Link{sink: s}
		s.links = append(s.links, l)
		s.connect(l.deliver)
	}
	return s
}

func (s *Tile38Sink) Encoder() record.Encoder { return record.Tile38{Key: s.cfg.Key} }

func (s *Tile38Sink) Close() error {
	err := s.batcher.Close()
	for _, l := range s.links {
		l.close()
	}
	return err
}

func (l *tile38Link) deliver(ctx context.Context, r request) {
	// If no attempt gets through, what the best one has achieved still counts.
	var best replies
	err := l.sink.retry(ctx, func() (bool, error) {
		got, again, err := l.attempt(ctx, r)
		if got.ok+got.rejected > best.ok+best.rejected {
			best = got
		}
		return again, err
	})
	if best.ok > 0 {
		l.sink.done(best.ok, nil)
	}
	if best.rejected > 0 {
		l.sink.done(best.rejected, best.why)
	}
	if left := r.events - best.ok - best.rejected; left > 0 {
		l.sink.done(left, err)
	}
}

// attempt sends a batch once. An error means that replies are missing, and
// again whether another attempt makes sense.
func (l *tile38Link) attempt(parent context.Context, r request) (got replies, again bool, err error) {
	s := l.sink
	ctx, cancel := context.WithTimeout(parent, s.cfg.Timeout)
	defer cancel()
	failed := func(err error) error {
		l.close()
		switch {
		case parent.Err() != nil:
			return parent.Err()
		case ctx.Err() != nil:
			return fmt.Errorf("no answer within %v", s.cfg.Timeout)
		case errors.Is(err, io.EOF):
			return errors.New("the server closed the connection")
		}
		return errors.New(s.hide.Replace(err.Error()))
	}

	fresh := l.conn == nil
	if fresh {
		conn, err := new(net.Dialer).DialContext(ctx, "tcp", s.cfg.Host)
		if err != nil {
			return got, true, failed(err)
		}
		l.conn, l.in = conn, bufio.NewReader(conn)
	}
	conn := l.conn
	stop := context.AfterFunc(ctx, func() { conn.Close() }) // ends all reads and writes
	defer func() {
		if !stop() {
			l.close()
		}
	}()

	if fresh && s.cfg.Password != "" {
		if _, err := conn.Write(record.AppendCommand(nil, "AUTH", s.cfg.Password)); err != nil {
			return got, true, failed(err)
		}
		refused, err := l.reply()
		if err != nil {
			return got, !errors.Is(err, errNotTile38), failed(err)
		}
		if refused != "" {
			return got, false, failed(errors.New("the login was refused: " + refused))
		}
	}

	start := time.Now()
	// Replies are read at the same time, as both sides would wait for each
	// other once they fill the buffers in between.
	written := make(chan error, 1)
	go func() {
		_, err := conn.Write(r.body)
		written <- err
	}()
	for range r.events {
		var rejected string
		if rejected, err = l.reply(); err != nil {
			break
		}
		if rejected == "" {
			got.ok++
			continue
		}
		if got.rejected == 0 {
			got.why = errors.New(s.hide.Replace("Tile38 answered " + rejected))
		}
		got.rejected++
	}
	if err == nil {
		<-written // every command was answered, so this has ended too
		s.latency.add(time.Since(start))
		return got, false, nil
	}
	if parent.Err() == nil && ctx.Err() != nil {
		s.latency.add(time.Since(start))
	}
	again = !errors.Is(err, errNotTile38)
	err = failed(err)
	<-written // the closed connection ends it
	return got, again, err
}

var (
	errNotTile38 = errors.New("the server does not answer like Tile38")
	errLoading   = errors.New("Tile38 is still loading its data") // after a restart, so it passes
)

// reply reads the answer to one command. rejected is the text of an error reply.
func (l *tile38Link) reply() (rejected string, err error) {
	line, err := l.in.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return "", errNotTile38
	}
	if err != nil {
		return "", err
	}
	text := strings.TrimRight(string(line), "\r\n")
	switch {
	case text == "+OK":
		return "", nil
	case strings.HasPrefix(text, "-LOADING"):
		return "", errLoading
	case strings.HasPrefix(text, "-") && len(text) > 1:
		return text[1:], nil
	}
	return "", errNotTile38
}

func (l *tile38Link) close() {
	if l.conn != nil {
		l.conn.Close()
		l.conn, l.in = nil, nil
	}
}
