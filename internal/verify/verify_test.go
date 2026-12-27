package verify

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// lines turns "a-1:5 a-1:6" into JSON Lines.
func lines(events string) string {
	var out strings.Builder
	for _, e := range strings.Fields(events) {
		id, seq, _ := strings.Cut(e, ":")
		fmt.Fprintf(&out, `{"seq":%s,"extra":[1],"id":"%s"}`+"\n", seq, id)
	}
	return out.String()
}

func compare(sent, received string, dedup bool) (*Result, error) {
	return Compare(Input{"sent", strings.NewReader(sent)}, Input{"received", strings.NewReader(received)}, dedup)
}

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		name, sent, received string
		dedup                bool
		want                 string
	}{
		{"same, in another order", "a-1:1 b:1 a-1:2", "a-1:2 a-1:1 b:1", false, "sent=3  received=3  missing=0  unexpected=0  repeated=0\n"},
		{"copies", "a:1 a:1 a:2", "a:1 a:2 a:1", false, "sent=3  received=3  missing=0  unexpected=0  repeated=0\n"},
		{"copies removed", "a:1 a:1 a:2", "a:2 a:1", true, "sent=3  received=2  missing=0  unexpected=0  repeated=0\n"},
		{"copies not removed", "a:1 a:1 a:2", "a:1 a:2 a:1", true,
			"repeated    a  seq 1  received 2 times instead of 1\nsent=3  received=3  missing=0  unexpected=0  repeated=1\n"},
		{"copy lost", "a:1 a:1 a:1", "a:1", false,
			"missing     a  seq 1  received 1 of 3\nsent=3  received=1  missing=2  unexpected=0  repeated=0\n"},
		{"nothing received", "a:1 a:2", "", false, "missing     a  seq 1-2\nsent=2  received=0  missing=2  unexpected=0  repeated=0\n"},
		{"all kinds, by device number", "a-10:1 a-10:2 a-10:3 a-10:5 a-9:4 a-9:5 b:1", "a-10:5 b:1 b:1 b:1 c:7 c:7 a-9:9000000000000000000", false,
			`missing     a-9  seq 4-5
missing     a-10  seq 1-3
unexpected  a-9  seq 9000000000000000000
unexpected  c  seq 7  received 2 times instead of 0
repeated    b  seq 1  received 3 times instead of 1
sent=7  received=7  missing=5  unexpected=3  repeated=2
`},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, err := compare(lines(c.sent), lines(c.received), c.dedup)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := r.WriteText(&out, 0); err != nil {
				t.Fatal(err)
			}
			if out.String() != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", out.String(), c.want)
			}
			if clean := strings.HasPrefix(c.want, "sent"); r.OK() != clean {
				t.Errorf("OK is %v", r.OK())
			}
		})
	}
}

// Numbers far ahead of the others move to the slice when it reaches them.
func TestSequenceNumbersInAnyOrder(t *testing.T) {
	var up, down strings.Builder
	for i := range 20_000 {
		fmt.Fprintf(&up, "a:%d ", i+1)
		fmt.Fprintf(&down, "a:%d ", 20_000-i)
	}
	for _, c := range [][2]string{{up.String(), down.String()}, {down.String(), up.String()}} {
		if r, err := compare(lines(c[0]), lines(c[1]), false); err != nil || !r.OK() {
			t.Errorf("got %v, %v", r, err)
		}
	}
}

func TestLimit(t *testing.T) {
	r, err := compare(lines("a:1 a:3 a:5 a:7"), lines("b:1"), false)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := r.WriteText(&out, 2); err != nil {
		t.Fatal(err)
	}
	const want = `missing     a  seq 1
missing     a  seq 3
missing     2 more lines, use --limit 0 to see all
unexpected  b  seq 1
sent=4  received=1  missing=4  unexpected=1  repeated=0
`
	if out.String() != want {
		t.Errorf("got:\n%s", out.String())
	}
}

func TestInputs(t *testing.T) {
	good := lines("a:1")
	// What exports from other tools can look like.
	if r, err := compare(good, "\ufeff\r\n {\"id\":\"a\",\"seq\":1}\r\n\r\n", false); err != nil || !r.OK() {
		t.Errorf("got %v, %v", r, err)
	}
	for _, c := range []struct{ sent, received, want string }{
		{"", good, "sent: has no events, so there is nothing to compare with"},
		{good, good + "\nid,seq\n", "received:3: is not a JSON object"},
		{good, "[1]", "received:1: is not a JSON object"},
		{good, `{"id":"a"}`, "received:1: needs an id and a seq"},
		{good, `{"id":"a","seq":null}`, "received:1: needs an id and a seq"},
		{good, `{"id":7,"seq":1}`, "received:1: id must be a text, not a number"},
		{good, `{"id":"a","seq":"1"}`, "received:1: seq must be a whole number, not a string"},
		{good, `{"id":"a","seq":-1}`, "received:1: seq must be a whole number, not a number -1"},
		{good + strings.Repeat("x", maxLine+1), good, "sent:2: is longer than 16 MB"},
	} {
		if _, err := compare(c.sent, c.received, false); err == nil || err.Error() != c.want {
			t.Errorf("got %v, want %s", err, c.want)
		}
	}
}
