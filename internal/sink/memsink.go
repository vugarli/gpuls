package sink

import (
	"bytes"
	"context"
	"sync"

	"github.com/vugarli/gpuls/internal/record"
)

// MemSink keeps the output in memory, for tests.
type MemSink struct {
	mu   sync.Mutex
	data []byte
}

func (*MemSink) Encoder() record.Encoder { return record.JSON{} }

func (s *MemSink) Send(_ context.Context, batches []*Batch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range batches {
		s.data = append(s.data, b.Data...)
	}
	return nil
}

func (*MemSink) Close() error { return nil }

func (s *MemSink) Bytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Clone(s.data)
}
