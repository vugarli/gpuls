package record

import (
	"strings"
	"testing"
	"time"
)

func TestTile38Event(t *testing.T) {
	e := Event{
		ID: "big-taxis-17", Seq: 42, TimeMs: time.Date(2030, 1, 1, 6, 0, 41, 3e8, time.UTC).UnixMilli(),
		Lat: 40.3701234, Lon: -9.8372345, Speed: 13.42, Heading: 271.5, Faults: 1, // which has no effect
	}
	for key, want := range map[string]string{
		"fleet":                   "fleet",
		"{group}":                 "big-taxis",
		"a b/{group}-{group}/{x}": "a b/big-taxis-big-taxis/{x}",
	} {
		// like the example in specs/outputs.md
		args := []string{"SET", want, "big-taxis-17", "FIELD", "speed", "13.42", "FIELD", "heading", "271.5",
			"FIELD", "seq", "42", "FIELD", "ts", "1893477641300", "POINT", "40.3701234", "-9.8372345"}
		if got := string(Tile38{Key: key}.AppendEvent(nil, &e)); got != string(AppendCommand(nil, args...)) {
			t.Errorf("key %s: got %q", key, got)
		}
	}
	if got := string(AppendCommand([]byte("x"), "AUTH", strings.Repeat("p", 12))); got != "x*2\r\n$4\r\nAUTH\r\n$12\r\npppppppppppp\r\n" {
		t.Errorf("got %q", got)
	}
}
