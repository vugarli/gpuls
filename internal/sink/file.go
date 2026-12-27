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

// FileSink writes JSON Lines to a file.
type FileSink struct {
	WriterSink
	file *os.File
}

// NewFileSink creates the file. If it exists, it is emptied with force, and
// otherwise the error is an os.ErrExist.
func NewFileSink(path string, force bool) (*FileSink, error) {
	mode := os.O_EXCL
	if force {
		mode = os.O_TRUNC
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|mode, 0o644)
	if err != nil {
		return nil, err
	}
	return &FileSink{WriterSink: *NewWriterSink(f), file: f}, nil
}

func (s *FileSink) Close() error { return s.file.Close() }
