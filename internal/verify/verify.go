// Package verify compares the events a backend stored with the events that a
// run sent, see specs/outputs.md.
package verify

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

const maxLine = 16 << 20 // bytes

// Problem is what can be wrong with an event.
type Problem int

const (
	Missing    Problem = iota // received less often than expected
	Unexpected                // never sent
	Repeated                  // received more often than expected
	problems
)

func (p Problem) String() string { return [problems]string{"missing", "unexpected", "repeated"}[p] }

// Finding is a run of events of one device with the same problem.
type Finding struct {
	Problem
	ID                 string
	First, Last        uint64 // sequence numbers
	Expected, Received uint32 // how often, for each event
}

func (f Finding) String() string {
	s := fmt.Sprintf("%-10s  %s  seq %d", f.Problem, f.ID, f.First)
	if f.Last > f.First {
		s += fmt.Sprintf("-%d", f.Last)
	}
	switch {
	case f.Problem == Missing && f.Expected > 1:
		s += fmt.Sprintf("  received %d of %d", f.Received, f.Expected)
	case f.Problem == Repeated, f.Problem == Unexpected && f.Received > 1:
		s += fmt.Sprintf("  received %d times instead of %d", f.Received, f.Expected)
	}
	return s
}

type Result struct {
	Sent, Received uint64           // lines read
	Count          [problems]uint64 // events by problem, counting every copy that is missing or too many
	Findings       []Finding        // by problem, then device, then sequence number
}

func (r *Result) OK() bool { return len(r.Findings) == 0 }

// WriteText lists at most limit findings of each problem, or all if limit is 0.
func (r *Result) WriteText(w io.Writer, limit int) error {
	out := bufio.NewWriter(w)
	var shown, hidden [problems]int
	for i, f := range r.Findings {
		if limit > 0 && shown[f.Problem] == limit {
			hidden[f.Problem]++
		} else {
			shown[f.Problem]++
			fmt.Fprintln(out, f)
		}
		if n := hidden[f.Problem]; n > 0 && (i+1 == len(r.Findings) || r.Findings[i+1].Problem != f.Problem) {
			fmt.Fprintf(out, "%-10s  %d more lines, use --limit 0 to see all\n", f.Problem, n)
		}
	}
	fmt.Fprintf(out, "sent=%d  received=%d", r.Sent, r.Received)
	for p, n := range r.Count {
		fmt.Fprintf(out, "  %s=%d", Problem(p), n)
	}
	fmt.Fprintln(out)
	return out.Flush()
}

// Input is a JSON Lines file. Name is for messages.
type Input struct {
	Name string
	io.Reader
}

// Compare reads both inputs. With dedup, every sent event should have been
// received once, and otherwise as often as it was sent.
func Compare(sent, received Input, dedup bool) (*Result, error) {
	r := &Result{}
	devices := map[string]*device{}
	read := func(in Input, lines *uint64, add func(*count)) error {
		return readEvents(in, func(id string, seq uint64) {
			d := devices[id]
			if d == nil {
				d = &device{}
				devices[id] = d
			}
			add(d.at(seq))
			*lines++
		})
	}
	if err := read(sent, &r.Sent, func(c *count) { c.sent++ }); err != nil {
		return nil, err
	}
	if r.Sent == 0 {
		return nil, fmt.Errorf("%s: has no events, so there is nothing to compare with", sent.Name)
	}
	if err := read(received, &r.Received, func(c *count) { c.received++ }); err != nil {
		return nil, err
	}

	for _, id := range slices.SortedFunc(maps.Keys(devices), compareIDs) {
		devices[id].each(func(seq uint64, c count) { r.check(id, seq, c, dedup) })
	}
	slices.SortStableFunc(r.Findings, func(a, b Finding) int { return cmp.Compare(a.Problem, b.Problem) })
	return r, nil
}

// check must be called in order of device and sequence number.
func (r *Result) check(id string, seq uint64, c count, dedup bool) {
	f := Finding{ID: id, First: seq, Last: seq, Expected: c.sent, Received: c.received}
	if dedup {
		f.Expected = min(1, c.sent)
	}
	switch {
	case f.Received == f.Expected:
		return
	case f.Expected == 0:
		f.Problem = Unexpected
	case f.Received < f.Expected:
		f.Problem = Missing
	default:
		f.Problem = Repeated
	}
	if f.Problem == Missing {
		r.Count[Missing] += uint64(f.Expected - f.Received)
	} else {
		r.Count[f.Problem] += uint64(f.Received - f.Expected)
	}
	if n := len(r.Findings); n > 0 {
		last := &r.Findings[n-1]
		joined := *last
		joined.First, joined.Last = seq, seq
		if joined == f && last.Last+1 == seq {
			last.Last = seq
			return
		}
	}
	r.Findings = append(r.Findings, f)
}

type count struct{ sent, received uint32 }

// device counts events by sequence number. A run numbers them from 1 without
// gaps, so nearly all fit in a slice, which keeps large files in memory.
type device struct {
	near []count
	far  map[uint64]*count
}

func (d *device) at(seq uint64) *count {
	size := uint64(len(d.near))
	if seq < size {
		return &d.near[seq]
	}
	if seq < 2*size+1024 {
		d.near = append(d.near, make([]count, seq+1-size)...)
		for s, c := range d.far {
			if s <= seq {
				d.near[s] = *c
				delete(d.far, s)
			}
		}
		return &d.near[seq]
	}
	c := d.far[seq]
	if c == nil {
		if d.far == nil {
			d.far = map[uint64]*count{}
		}
		c = &count{}
		d.far[seq] = c
	}
	return c
}

func (d *device) each(f func(seq uint64, c count)) {
	for seq, c := range d.near {
		f(uint64(seq), c)
	}
	for _, seq := range slices.Sorted(maps.Keys(d.far)) {
		f(seq, *d.far[seq])
	}
}

// compareIDs puts taxis-2 before taxis-10.
func compareIDs(a, b string) int {
	split := func(id string) (name, number string) {
		name = strings.TrimRight(id, "0123456789")
		return name, id[len(name):]
	}
	nameA, a2 := split(a)
	nameB, b2 := split(b)
	return cmp.Or(cmp.Compare(nameA, nameB), cmp.Compare(len(a2), len(b2)), cmp.Compare(a2, b2))
}

func readEvents(in Input, add func(id string, seq uint64)) error {
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 64<<10), maxLine)
	n := 0
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%s:%d: %s", in.Name, n, fmt.Sprintf(format, args...))
	}
	for lines.Scan() {
		n++
		line := lines.Bytes()
		if n == 1 {
			line = bytes.TrimPrefix(line, []byte("\ufeff")) // some exports start with this mark
		}
		if line = bytes.TrimSpace(line); len(line) == 0 {
			continue
		}
		var e struct {
			ID  *string `json:"id"`
			Seq *uint64 `json:"seq"`
		}
		if err := json.Unmarshal(line, &e); err != nil {
			var wrong *json.UnmarshalTypeError
			switch {
			case errors.As(err, &wrong) && wrong.Field == "id":
				return bad("id must be a text, not a %s", wrong.Value)
			case errors.As(err, &wrong) && wrong.Field == "seq":
				return bad("seq must be a whole number, not a %s", wrong.Value)
			}
			return bad("is not a JSON object")
		}
		if e.ID == nil || e.Seq == nil {
			return bad("needs an id and a seq")
		}
		add(*e.ID, *e.Seq)
	}
	n++
	if errors.Is(lines.Err(), bufio.ErrTooLong) {
		return bad("is longer than %d MB", maxLine>>20)
	}
	if err := lines.Err(); err != nil {
		return fmt.Errorf("%s: %w", in.Name, err)
	}
	return nil
}
