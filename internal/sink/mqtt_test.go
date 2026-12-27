package sink

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eclipse/paho.mqtt.golang/packets"
)

// broker is a small MQTT server.
type broker struct {
	net.Listener
	mu       sync.Mutex
	conns    []net.Conn
	connects []*packets.ConnectPacket
	topics   []string
	bodies   []string
	// Both can be nil. refuse gets the number of the connection, from 1, and
	// drop that of the message.
	refuse func(n int) byte
	drop   func(n int) bool // closes the connection instead of an answer
	silent bool             // accepts messages, but never confirms them
}

func newBroker(t testing.TB) *broker {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &broker{Listener: l}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			b.mu.Lock()
			b.conns = append(b.conns, conn)
			b.mu.Unlock()
			go b.serve(conn)
		}
	}()
	return b
}

func (b *broker) serve(conn net.Conn) {
	defer conn.Close()
	in := bufio.NewReader(conn)
	for {
		p, err := packets.ReadPacket(in)
		if err != nil {
			return
		}
		switch p := p.(type) {
		case *packets.ConnectPacket:
			b.mu.Lock()
			b.connects = append(b.connects, p)
			n := len(b.connects)
			b.mu.Unlock()
			ack := packets.NewControlPacket(packets.Connack).(*packets.ConnackPacket)
			if b.refuse != nil {
				ack.ReturnCode = b.refuse(n)
			}
			if ack.Write(conn) != nil || ack.ReturnCode != 0 {
				return
			}
		case *packets.PublishPacket:
			b.mu.Lock()
			b.topics = append(b.topics, p.TopicName)
			b.bodies = append(b.bodies, string(p.Payload))
			n := len(b.bodies)
			b.mu.Unlock()
			if b.drop != nil && b.drop(n) {
				return
			}
			if p.Qos > 0 && !b.silent {
				ack := packets.NewControlPacket(packets.Puback).(*packets.PubackPacket)
				ack.MessageID = p.MessageID
				if ack.Write(conn) != nil {
					return
				}
			}
		case *packets.PingreqPacket:
			_ = packets.NewControlPacket(packets.Pingresp).Write(conn)
		case *packets.DisconnectPacket:
			return
		}
	}
}

func (b *broker) config() MQTTConfig {
	return MQTTConfig{Host: b.Addr().String(), Topic: "fleet/{group}/{id}", QoS: 1, Connections: 1,
		Groups: []DeviceGroup{{"taxis", 3}, {"empty", 0}, {"trucks", 1000}}}
}

// publish sends rounds of events for devices through a queue.
func publish(t *testing.T, cfg MQTTConfig, devices, rounds int) Stats {
	t.Helper()
	ctx := context.Background()
	q := NewQueue(ctx, NewMQTTSink(cfg), 1000, Wait)
	for round := range rounds {
		q.Push(ctx, []*Batch{events(devices, round)})
	}
	if err := q.Close(ctx); err != nil {
		t.Error(err)
	}
	return q.Stats()
}

func TestMQTT(t *testing.T) {
	for _, qos := range []byte{0, 1} {
		b := newBroker(t)
		cfg := b.config()
		cfg.QoS, cfg.Connections = qos, 3
		cfg.Username, cfg.Password = "bob", "hunter2"
		s := publish(t, cfg, 10, 50)
		if s.Sent != 500 || s.Failed+s.Dropped+s.Retries != 0 || (s.Latency.Requests == 500) != (qos == 1) {
			t.Errorf("qos %d: got %+v", qos, s)
		}
		// With QoS 0 nothing tells when the broker has read it all.
		for range 100 {
			b.mu.Lock()
			n := len(b.bodies)
			b.mu.Unlock()
			if n == 500 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		b.mu.Lock()
		checkOrder(t, b.bodies, 10, 50)
		for i, body := range b.bodies {
			device, _, _ := strings.Cut(body, ":")
			want := map[string]string{"0": "fleet/taxis/taxis-0", "2": "fleet/taxis/taxis-2", "3": "fleet/trucks/trucks-0", "9": "fleet/trucks/trucks-6"}[device]
			if want != "" && b.topics[i] != want {
				t.Fatalf("event %s went to %s", body, b.topics[i])
			}
		}
		ids := map[string]bool{}
		for _, c := range b.connects {
			ids[c.ClientIdentifier] = true
			if c.Username != "bob" || string(c.Password) != "hunter2" || !c.CleanSession {
				t.Errorf("got %v", c)
			}
		}
		if len(b.connects) != 3 || len(ids) != 3 {
			t.Errorf("%d connections with %d IDs, want 3", len(b.connects), len(ids))
		}
		b.mu.Unlock()
	}
}

// After a lost connection, everything that was not confirmed is sent again.
// Copies can arrive, but no event is lost or overtakes an earlier one.
func TestMQTTReconnects(t *testing.T) {
	b := newBroker(t)
	b.drop = func(n int) bool { return n%150 == 0 }
	b.refuse = func(n int) byte {
		if n == 1 {
			return 3 // unavailable, for now
		}
		return 0
	}
	s := publish(t, b.config(), 10, 50)
	if s.Sent != 500 || s.Failed+s.Dropped != 0 || s.Retries == 0 {
		t.Errorf("got %+v", s)
	}
	var first []string
	seen := map[string]bool{}
	for _, body := range b.bodies {
		if !seen[body] {
			seen[body] = true
			first = append(first, body)
		}
	}
	checkOrder(t, first, 10, 50)
	if len(b.connects) < 4 {
		t.Errorf("%d connections", len(b.connects))
	}
}

func TestMQTTGivesUp(t *testing.T) {
	t.Run("wrong password", func(t *testing.T) {
		b := newBroker(t)
		b.refuse = func(int) byte { return 5 }
		s := publish(t, b.config(), 5, 1)
		if s.Failed != 5 || s.FirstErr == nil || len(b.connects) != 1 {
			t.Errorf("got %+v after %d connections, want no second attempt", s, len(b.connects))
		}
	})
	t.Run("always lost", func(t *testing.T) {
		b := newBroker(t)
		b.drop = func(int) bool { return true }
		s := publish(t, b.config(), 5, 1)
		if s.Failed != 5 || s.Sent != 0 || len(b.connects) != 4 {
			t.Errorf("got %+v after %d connections, want 4", s, len(b.connects))
		}
	})
	t.Run("unreachable, hides secrets", func(t *testing.T) {
		b := newBroker(t)
		b.Close()
		cfg := b.config()
		cfg.Secrets = []string{"127.0.0.1", "${HOST}"}
		s := publish(t, cfg, 5, 1)
		if s.Failed != 5 || s.FirstErr == nil || strings.Contains(s.FirstErr.Error(), "127.0.0.1") {
			t.Errorf("got %+v", s)
		}
	})
}

func TestMQTTAbort(t *testing.T) {
	b := newBroker(t)
	b.silent = true
	ctx, cancel := context.WithCancel(context.Background())
	q := NewQueue(ctx, NewMQTTSink(b.config()), 1000, Drop)
	for round := range 30 {
		q.Push(ctx, []*Batch{events(10, round)})
	}
	time.AfterFunc(200*time.Millisecond, cancel)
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

// A connection that is lost while nothing is sent costs no event and no retry.
func TestMQTTIdleConnectionLoss(t *testing.T) {
	b := newBroker(t)
	ctx := context.Background()
	q := NewQueue(ctx, NewMQTTSink(b.config()), 1000, Wait)
	for round := range 3 {
		q.Push(ctx, []*Batch{events(5, round)})
		for q.Stats().Sent < uint64(5*(round+1)) {
			time.Sleep(time.Millisecond)
		}
		b.mu.Lock()
		b.conns[len(b.conns)-1].Close()
		b.mu.Unlock()
		time.Sleep(50 * time.Millisecond) // for the client to notice
	}
	if err := q.Close(ctx); err != nil {
		t.Error(err)
	}
	if s := q.Stats(); s.Sent != 15 || s.Failed+s.Dropped+s.Retries != 0 || len(b.connects) != 3 {
		t.Errorf("got %+v after %d connections", s, len(b.connects))
	}
	checkOrder(t, b.bodies, 5, 3)
}

func BenchmarkMQTTSink(b *testing.B) {
	for _, qos := range []byte{0, 1} {
		b.Run([]string{"qos=0", "qos=1"}[qos], func(b *testing.B) {
			cfg := newBroker(b).config()
			cfg.QoS = qos
			ctx := context.Background()
			q := NewQueue(ctx, NewMQTTSink(cfg), 1000, Wait) // a long one would hide the speed at first
			batch := events(500, 1)
			for b.Loop() {
				q.Push(ctx, []*Batch{batch})
			}
			q.Close(ctx)
			b.ReportMetric(float64(b.N)*500/b.Elapsed().Seconds()/1e3, "kevents/s")
		})
	}
}
