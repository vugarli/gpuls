package sink

import (
	"context"
	"io"
	"os"

	"github.com/vugarli/gpuls/internal/record"
)

// WriterSink writes JSON Lines to a writer it does not own, such as stdout.
type WriterSink struct {
	w   io.Writer
	buf []byte
}

func NewWriterSink(w io.Writer) *WriterSink { return &WriterSink{w: w} }

func (*WriterSink) Encoder() record.Encoder { return record.JSON{} }

// Send joins the batches first, to make one write call instead of many.
func (s *WriterSink) Send(_ context.Context, batches []*Batch) error {
	s.buf = s.buf[:0]
	for _, b := range batches {
		s.buf = append(s.buf, b.Data...)
	}
	_, err := s.w.Write(s.buf)
	return err
}

func (*WriterSink) Close() error { return nil }

// FileSink appends JSON Lines to a file, which it opens on the first Send.
type FileSink struct {
	path string
	file *os.File
	out  *WriterSink
}

func NewFileSink(path string) *FileSink { return &FileSink{path: path} }

func (*FileSink) Encoder() record.Encoder { return record.JSON{} }

func (s *FileSink) Send(ctx context.Context, batches []*Batch) error {
	if s.file == nil {
		f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return err
		}
		s.file, s.out = f, NewWriterSink(f)
	}
	return s.out.Send(ctx, batches)
}

func (s *FileSink) Close() error {
	if s.file == nil {
		return nil
	}
	err := s.file.Close()
	s.file = nil
	return err
}
