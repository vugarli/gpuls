package sink

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestFileSink(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	s := NewFileSink(path)
	for _, batches := range [][]*Batch{{batch("a\n"), batch("b\n", "c\n")}, {batch("d\n")}} {
		if err := s.Send(context.Background(), batches); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "a\nb\nc\nd\n" {
		t.Errorf("got %q", got)
	}
}

func batch(lines ...string) *Batch {
	b := &Batch{}
	for i, l := range lines {
		b.Data = append(b.Data, l...)
		b.Lines = append(b.Lines, Line{Device: uint32(i), End: uint32(len(b.Data))})
	}
	return b
}
