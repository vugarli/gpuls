package sink

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vugarli/gpuls/internal/record"
)

// tile38 is a small server that reads commands of the Redis protocol. Tests
// send SET device:round, which is shorter than what the encoder writes.
type tile38 struct {
	net.Listener
	mu       sync.Mutex
	conns    int
	commands int
	events   []string          // that were answered with OK
	devices  []map[string]bool // by connection
	password string
	answer   func(n int, event string) string // can be nil; n counts from 1, "" closes the connection
}

func newTile38(t testing.TB) *tile38 {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &tile38{Listener: l}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	return s
}

func (s *tile38) serve(conn net.Conn) {
	defer conn.Close()
	s.mu.Lock()
	place := s.conns
	s.conns++
	s.devices = append(s.devices, map[string]bool{})
	s.mu.Unlock()
	loggedIn := s.password == ""
	in := bufio.NewScanner(conn)
	for in.Scan() { // *2
		var args [4]string
		for i := range args { // a length and a text each
			in.Scan()
			args[i] = in.Text()
		}
		reply := s.handle(place, args[1], args[3], &loggedIn)
		if reply == "" {
			return
		}
		if _, err := conn.Write([]byte(reply + "\r\n")); err != nil {
			return
		}
	}
}

func (s *tile38) handle(place int, command, arg string, loggedIn *bool) string {
	if command == "AUTH" {
		if *loggedIn = arg == s.password; !*loggedIn {
			return "-ERR invalid password"
		}
		return "+OK"
	}
	if !*loggedIn {
		return "-ERR authentication required"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands++
	reply := "+OK"
	if s.answer != nil {
		reply = s.answer(s.commands, arg)
	}
	if reply == "+OK" {
		s.events = append(s.events, arg)
		device, _, _ := strings.Cut(arg, ":")
		s.devices[place][device] = true
	}
	return reply
}

func (s *tile38) config() Tile38Config {
	return Tile38Config{Host: s.Addr().String(), Key: "fleet", Batch: 5, Flush: time.Second, Connections: 1, Timeout: 5 * time.Second, Retries: 3}
}

// sets is like events, but with commands.
func sets(n, round int) *Batch {
	plain, b := events(n, round), &Batch{}
	for i, text := range strings.Fields(string(plain.Data)) {
		b.Data = record.AppendCommand(b.Data, "SET", text)
		b.Lines = append(b.Lines, Line{Device: uint32(i), End: uint32(len(b.Data))})
	}
	return b
}

func sendSets(t *testing.T, cfg Tile38Config, devices, rounds int) Stats {
	t.Helper()
	ctx := context.Background()
	q := NewQueue(ctx, NewTile38Sink(cfg), 1000, Wait)
	for round := range rounds {
		q.Push(ctx, []*Batch{sets(devices, round)})
	}
	if err := q.Close(ctx); err != nil {
		t.Error(err)
	}
	return q.Stats()
}

func TestTile38(t *testing.T) {
	t.Parallel()
	server := newTile38(t)
	server.password = "hunter2"
	cfg := server.config()
	cfg.Password, cfg.Connections = "hunter2", 3
	s := sendSets(t, cfg, 12, 50)
	if s.Sent != 600 || s.Failed+s.Dropped+s.Retries != 0 || s.Latency.Requests != 120 {
		t.Errorf("got %+v", s)
	}
	checkOrder(t, server.events, 12, 50)
	if server.conns != 3 {
		t.Errorf("%d connections, want 3", server.conns)
	}
	for _, d := range server.devices {
		if len(d) != 4 {
			t.Errorf("a connection carried the devices %v, want a third of them", d)
		}
	}
}

// A batch is sent again as a whole, so copies arrive, but in order.
func TestTile38Reconnects(t *testing.T) {
	t.Parallel()
	server := newTile38(t)
	server.answer = func(n int, _ string) string {
		if n%67 == 0 {
			return ""
		}
		return "+OK"
	}
	s := sendSets(t, server.config(), 10, 20)
	if s.Sent != 200 || s.Failed+s.Dropped != 0 || s.Retries == 0 || server.conns != int(s.Retries)+1 {
		t.Errorf("got %+v after %d connections", s, server.conns)
	}
	var first []string
	seen := map[string]bool{}
	for _, e := range server.events {
		if !seen[e] {
			seen[e] = true
			first = append(first, e)
		}
	}
	checkOrder(t, first, 10, 20)
}

// After a restart, Tile38 refuses all commands until it has read its data.
func TestTile38Loading(t *testing.T) {
	t.Parallel()
	server := newTile38(t)
	server.answer = func(int, string) string {
		if server.conns <= 2 {
			return "-LOADING Tile38 is loading the dataset in memory"
		}
		return "+OK"
	}
	s := sendSets(t, server.config(), 5, 3)
	if s.Sent != 15 || s.Failed+s.Dropped != 0 || s.Retries != 2 {
		t.Errorf("got %+v", s)
	}
	checkOrder(t, server.events, 5, 3)
}

func TestTile38Failures(t *testing.T) {
	for name, c := range map[string]struct {
		change       func(*tile38, *Tile38Config)
		sent, failed uint64
		retries      uint64
		message      string
	}{
		"rejected events": {func(s *tile38, _ *Tile38Config) {
			s.answer = func(_ int, event string) string {
				if strings.HasPrefix(event, "3:") {
					return "-ERR invalid argument"
				}
				return "+OK"
			}
		}, 4, 1, 0, "Tile38 answered ERR invalid argument"},
		"wrong password": {func(s *tile38, cfg *Tile38Config) {
			s.password, cfg.Password = "right", "wrong"
		}, 0, 5, 0, "the login was refused: ERR invalid password"},
		"no password": {func(s *tile38, _ *Tile38Config) {
			s.password = "right"
		}, 0, 5, 0, "Tile38 answered ERR authentication required"},
		"another server": {func(s *tile38, _ *Tile38Config) {
			s.answer = func(int, string) string { return "HTTP/1.1 400 Bad Request" }
		}, 0, 5, 0, "the server does not answer like Tile38"},
		"always lost halfway": {func(s *tile38, cfg *Tile38Config) {
			cfg.Retries = 1
			s.answer = func(_ int, event string) string {
				if strings.HasPrefix(event, "2:") {
					return ""
				}
				return "+OK"
			}
		}, 2, 3, 1, "closed"},
		"lost, then unreachable": {func(s *tile38, cfg *Tile38Config) {
			cfg.Retries = 1
			cfg.Secrets = []string{"127.0.0.1", "${HOST}"}
			s.answer = func(_ int, event string) string {
				if strings.HasPrefix(event, "2:") {
					s.Close()
					return ""
				}
				return "+OK"
			}
		}, 2, 3, 1, "${HOST}"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := newTile38(t)
			cfg := server.config()
			c.change(server, &cfg)
			s := sendSets(t, cfg, 5, 1)
			if s.Sent != c.sent || s.Failed != c.failed || s.Retries != c.retries || s.Dropped != 0 {
				t.Errorf("got %+v", s)
			}
			if s.FirstErr == nil || !strings.Contains(s.FirstErr.Error(), c.message) || strings.Contains(s.FirstErr.Error(), "127.0.0.1") {
				t.Errorf("got the error %v", s.FirstErr)
			}
		})
	}
}

// silentTile38 accepts connections and never answers.
func silentTile38(t *testing.T) Tile38Config {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return Tile38Config{Host: l.Addr().String(), Key: "fleet", Batch: 5, Flush: time.Second, Connections: 1, Timeout: 100 * time.Millisecond, Retries: 1}
}

func TestTile38Timeout(t *testing.T) {
	t.Parallel()
	s := sendSets(t, silentTile38(t), 5, 1)
	if s.Failed != 5 || s.Sent != 0 || s.Retries != 1 || s.Latency.Requests != 2 || s.FirstErr.Error() != "no answer within 100ms" {
		t.Errorf("got %+v", s)
	}
}

func TestTile38Abort(t *testing.T) {
	t.Parallel()
	cfg := silentTile38(t)
	cfg.Timeout = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	q := NewQueue(ctx, NewTile38Sink(cfg), 1000, Drop)
	for round := range 30 {
		q.Push(ctx, []*Batch{sets(10, round)})
	}
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	if err := q.Close(ctx); err != nil {
		t.Error(err)
	}
	if s := q.Stats(); s.Dropped != 300 || s.Sent+s.Failed != 0 {
		t.Errorf("got %+v", s)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %v", took)
	}
}

// The commands and replies of a huge batch do not fit in the network buffers.
func TestTile38HugeBatch(t *testing.T) {
	t.Parallel()
	server := newTile38(t)
	cfg := server.config()
	cfg.Batch, cfg.Timeout = 1_000_000, 30*time.Second
	const devices = 200_000
	ctx := context.Background()
	q := NewQueue(ctx, NewTile38Sink(cfg), devices, Wait)
	q.Push(ctx, []*Batch{sets(devices, 0)})
	q.Close(ctx)
	if s := q.Stats(); s.Sent != devices || s.Latency.Requests != 1 {
		t.Errorf("got %+v", s)
	}
}
