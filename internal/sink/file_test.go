package sink

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFileSink(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	write := func(force bool, sends ...[]*Batch) error {
		s, err := NewFileSink(path, force)
		if err != nil {
			return err
		}
		for _, batches := range sends {
			if err := s.Send(context.Background(), batches); err != nil {
				t.Fatal(err)
			}
		}
		return s.Close()
	}
	check := func(want string) {
		t.Helper()
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("got %q (%v), want %q", got, err, want)
		}
	}

	if err := write(false, []*Batch{batch("a\n"), batch("b\n", "c\n")}, []*Batch{batch("d\n")}); err != nil {
		t.Fatal(err)
	}
	check("a\nb\nc\nd\n")

	if err := write(false); !errors.Is(err, os.ErrExist) {
		t.Errorf("existing file: got %v", err)
	}
	check("a\nb\nc\nd\n")

	if err := write(true, []*Batch{batch("e\n")}); err != nil {
		t.Fatal(err)
	}
	check("e\n")
}

func batch(lines ...string) *Batch {
	b := &Batch{}
	for i, l := range lines {
		b.Data = append(b.Data, l...)
		b.Lines = append(b.Lines, Line{Device: uint32(i), End: uint32(len(b.Data))})
	}
	return b
}
