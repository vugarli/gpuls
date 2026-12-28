package scenario

import (
	"slices"
	"strings"
	"time"

	"github.com/vugarli/gpuls/internal/sink"
)

// tile38Keys are the settings that a Tile38 sink has.
var tile38Keys = []string{"batch", "flush", "connections", "timeout", "retries", "password"}

// tile38 reads the settings of a Tile38 sink; from is nil if it only has an
// address. Messages do not repeat the address, which can hold a password.
func (l *loader) tile38(address value, text string, from section) *sink.Tile38Config {
	const example = "like tile38://localhost:9851/fleet"
	server, key, _ := strings.Cut(strings.TrimPrefix(text, "tile38://"), "/")
	host, user := l.server(address, server, "9851", example)
	if user.Username() != "" {
		l.add(address, "has a username, but Tile38 only takes a password, like tile38://:password@localhost:9851/fleet")
	}
	if key == "" {
		l.add(address, "needs the key of a collection, %s", example)
	}
	for _, p := range placeholder.FindAllString(key, -1) {
		if p != "{group}" {
			l.add(address, "has %s in the key, but only {group} can be filled in", p)
		}
	}
	password, _ := user.Password()
	return &sink.Tile38Config{
		Host:        host,
		Key:         key,
		Password:    read(l, from, "password", password, parseText).val,
		Batch:       read(l, from, "batch", 500, intBetween(1, 1_000_000)).val,
		Flush:       read(l, from, "flush", time.Second, positiveDuration).val,
		Connections: read(l, from, "connections", 8, intBetween(1, 1000)).val,
		Timeout:     read(l, from, "timeout", 10*time.Second, positiveDuration).val,
		Retries:     read(l, from, "retries", 3, intBetween(0, 100)).val,
		Secrets:     slices.Clone(l.secrets),
	}
}
