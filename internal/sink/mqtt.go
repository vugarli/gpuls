package sink

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"

	"github.com/vugarli/gpuls/internal/record"
)

const (
	mqttWindow  = 100              // most events of a connection that wait for the broker
	mqttTimeout = 10 * time.Second // to connect, and for an answer
	mqttRetries = 3                // attempts after the first one, without any progress
)

// DeviceGroup tells which devices there are, in device order.
type DeviceGroup struct {
	Name  string
	Count int
}

type MQTTConfig struct {
	Host               string // with port
	TLS                bool
	Topic              string // can contain {id} and {group}
	QoS                byte   // 0 or 1
	Connections        int
	Username, Password string
	Groups             []DeviceGroup
	// Texts to hide in errors, each followed by what to write instead.
	Secrets []string
}

// MQTTSink publishes every event as a message of its own. Each device belongs
// to one connection, which sends its events in order.
//
// Paho can reconnect by itself, but then reports messages as delivered when it
// sends them again. So a lost connection is replaced here, by a new client.
type MQTTSink struct {
	cfg     MQTTConfig
	hide    *strings.Replacer
	conns   []*mqttConn
	done    func(n int, err error)
	running sync.WaitGroup
	retries atomic.Uint64
	latency histogram
}

type mqttConn struct {
	sink *MQTTSink
	id   string // the client ID

	mu      sync.Mutex
	pending []message // not confirmed yet, in order
	closed  bool

	wake chan struct{} // pending or closed changed
}

type message struct {
	device uint32
	body   []byte // part of a batch
	sent   bool   // at least once
}

func NewMQTTSink(cfg MQTTConfig) *MQTTSink {
	s := &MQTTSink{cfg: cfg, hide: strings.NewReplacer(cfg.Secrets...)}
	// A broker disconnects a client when another one uses the same ID, so two
	// runs must not share them.
	unique := make([]byte, 4)
	_, _ = rand.Read(unique) // never fails
	for i := range cfg.Connections {
		s.conns = append(s.conns, &mqttConn{
			sink: s, wake: make(chan struct{}, 1),
			id: "gpulse-" + hex.EncodeToString(unique) + "-" + strconv.Itoa(i),
		})
	}
	return s
}

func (*MQTTSink) Encoder() record.Encoder { return record.JSON{} }

func (s *MQTTSink) Start(ctx context.Context, done func(n int, err error)) {
	s.done = done
	for _, c := range s.conns {
		s.running.Go(func() { c.run(ctx) })
	}
}

// Metrics counts events that were sent again as retries. There is no latency
// with QoS 0, as the broker does not answer.
func (s *MQTTSink) Metrics() (uint64, Latency) { return s.retries.Load(), s.latency.summary() }

func (s *MQTTSink) Send(_ context.Context, batches []*Batch) error {
	parts := make([][]message, len(s.conns))
	for _, b := range batches {
		from := uint32(0)
		for _, l := range b.Lines {
			i := l.Device % uint32(len(parts))
			parts[i] = append(parts[i], message{device: l.Device, body: b.Data[from : l.End-1]}) // without the newline
			from = l.End
		}
	}
	for i, c := range s.conns {
		c.mu.Lock()
		c.pending = append(c.pending, parts[i]...)
		c.mu.Unlock()
		signal(c.wake)
	}
	return nil
}

func (s *MQTTSink) Close() error {
	for _, c := range s.conns {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		signal(c.wake)
	}
	s.running.Wait()
	for _, c := range s.conns {
		// Only an aborted connection leaves something behind.
		if n := len(c.pending); n > 0 {
			s.done(n, context.Canceled)
		}
	}
	return nil
}

// topic fills in the device's names.
func (s *MQTTSink) topic(device uint32) string {
	n := int(device)
	for _, g := range s.cfg.Groups {
		if n < g.Count {
			t := strings.ReplaceAll(s.cfg.Topic, "{group}", g.Name)
			return strings.ReplaceAll(t, "{id}", g.Name+"-"+strconv.Itoa(n))
		}
		n -= g.Count
	}
	return s.cfg.Topic // not reached, as every device is in a group
}

func (s *MQTTSink) hidden(err error) error { return errors.New(s.hide.Replace(err.Error())) }

// run keeps a session open and moves the pending events through it. The first
// flying ones of them have been handed to the session.
func (c *mqttConn) run(ctx context.Context) {
	var s *mqttSession
	flying, failures := 0, 0
	defer func() {
		if s != nil {
			s.close(ctx.Err() == nil)
		}
	}()

	failed := func(err error, again bool) {
		s, flying = nil, 0
		if !again || failures == mqttRetries {
			c.confirm(c.waiting(), c.sink.hidden(err))
			failures = 0
			return
		}
		select {
		case <-time.After(min(maxWait, firstWait<<failures)):
		case <-ctx.Done():
		}
		failures++
	}

	for ctx.Err() == nil {
		waiting := c.waiting()
		if waiting == 0 {
			if c.isClosed() {
				return
			}
			select {
			case <-c.wake:
			case <-ctx.Done():
			}
			continue
		}
		if s != nil && flying == 0 && !s.client.IsConnectionOpen() {
			s.close(false) // lost while idle, which harms no event
			s = nil
		}
		if s == nil {
			var err error
			var again bool
			if s, again, err = c.connect(ctx); err != nil {
				failed(err, again)
				continue
			}
		}
		flying = c.launch(s, flying)

		select {
		case <-s.acks:
			n := 1 + drain(s.acks)
			c.confirm(n, nil)
			flying -= n
			failures = 0
		case err := <-s.broken:
			// All acks came before it.
			if n := drain(s.acks); n > 0 {
				c.confirm(n, nil)
				failures = 0
			}
			s.close(false)
			failed(err, true)
		case <-c.wake:
		case <-ctx.Done():
		}
	}
}

func drain(c <-chan struct{}) (n int) {
	for {
		select {
		case <-c:
			n++
		default:
			return n
		}
	}
}

func (c *mqttConn) waiting() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending)
}

func (c *mqttConn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed && len(c.pending) == 0
}

// launch hands events to s until the window is full, and returns how many are
// in it.
func (c *mqttConn) launch(s *mqttSession, flying int) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	for ; flying < min(mqttWindow, len(c.pending)); flying++ {
		m := &c.pending[flying]
		if m.sent {
			c.sink.retries.Add(1)
		}
		m.sent = true
		s.out <- *m // has room for the whole window
	}
	return flying
}

// confirm removes the first n events, which were delivered or given up.
func (c *mqttConn) confirm(n int, err error) {
	c.mu.Lock()
	clear(c.pending[:n])
	c.pending = c.pending[n:]
	if len(c.pending) == 0 {
		c.pending = nil
	}
	c.mu.Unlock()
	if n > 0 {
		c.sink.done(n, err)
	}
}

// connect also tells whether another attempt makes sense.
func (c *mqttConn) connect(ctx context.Context) (s *mqttSession, again bool, err error) {
	cfg := &c.sink.cfg
	o := mqtt.NewClientOptions()
	o.SetClientID(c.id)
	o.SetProtocolVersion(4) // 3.1.1; otherwise a failure is tried again with 3.1
	o.SetAutoReconnect(false)
	o.SetConnectTimeout(mqttTimeout)
	o.SetDialer(&net.Dialer{Timeout: mqttTimeout})
	o.SetWriteTimeout(mqttTimeout)
	o.SetUsername(cfg.Username)
	o.SetPassword(cfg.Password)
	o.SetLogger(slog.New(slog.DiscardHandler))              // the default one is slow
	o.SetConnectionLostHandler(func(mqtt.Client, error) {}) // the default one prints
	if cfg.TLS {
		host, _, _ := net.SplitHostPort(cfg.Host)
		o.SetTLSConfig(&tls.Config{ServerName: host})
		o.AddBroker("mqtts://" + cfg.Host)
	} else {
		o.AddBroker("mqtt://" + cfg.Host)
	}

	client := mqtt.NewClient(o)
	token := client.Connect()
	select {
	case <-token.Done():
		err = token.Error()
	case <-time.After(mqttTimeout):
		err = fmt.Errorf("no answer within %v", mqttTimeout)
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err == nil {
		return newMQTTSession(c.sink, client), false, nil
	}
	go client.Disconnect(0)
	for _, refused := range []error{
		packets.ErrorRefusedBadProtocolVersion, packets.ErrorRefusedIDRejected,
		packets.ErrorRefusedBadUsernameOrPassword, packets.ErrorRefusedNotAuthorised,
	} {
		if errors.Is(err, refused) {
			return nil, false, err
		}
	}
	return nil, true, err
}

// mqttSession is one connected client. It has goroutines of its own because
// Publish can block for a while on a connection that is breaking.
type mqttSession struct {
	client mqtt.Client
	out    chan message
	acks   chan struct{} // one for each event of out, in order
	broken chan error    // at most one, after which nothing follows
	quit   chan struct{}
}

type flight struct {
	mqtt.Token
	since time.Time
}

func newMQTTSession(sink *MQTTSink, client mqtt.Client) *mqttSession {
	s := &mqttSession{
		client: client,
		out:    make(chan message, mqttWindow), acks: make(chan struct{}, mqttWindow),
		broken: make(chan error, 1), quit: make(chan struct{}),
	}
	flights := make(chan flight, mqttWindow)
	go func() {
		for {
			select {
			case m := <-s.out:
				since := time.Now()
				flights <- flight{client.Publish(sink.topic(m.device), sink.cfg.QoS, false, m.body), since}
			case <-s.quit:
				return
			}
		}
	}()
	go func() {
		timeout := time.NewTimer(mqttTimeout)
		defer timeout.Stop()
		for {
			select {
			case f := <-flights:
				timeout.Reset(mqttTimeout - time.Since(f.since))
				select {
				case <-f.Done():
				case <-timeout.C:
					s.broken <- fmt.Errorf("no answer within %v", mqttTimeout)
					return
				case <-s.quit:
					return
				}
				if err := f.Error(); err != nil {
					s.broken <- err
					return
				}
				if sink.cfg.QoS > 0 {
					sink.latency.add(time.Since(f.since))
				}
				s.acks <- struct{}{}
			case <-s.quit:
				return
			}
		}
	}()
	return s
}

// close waits until the broker was told, if the connection still works.
func (s *mqttSession) close(works bool) {
	close(s.quit)
	if works {
		s.client.Disconnect(1000)
	} else {
		go s.client.Disconnect(0)
	}
}
