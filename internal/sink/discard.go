package sink

import (
	"context"

	"github.com/vugarli/gpuls/internal/record"
)

// DiscardSink throws events away, to measure generation and encoding.
type DiscardSink struct{}

func (DiscardSink) Encoder() record.Encoder              { return record.JSON{} }
func (DiscardSink) Send(context.Context, []*Batch) error { return nil }
func (DiscardSink) Close() error                         { return nil }
