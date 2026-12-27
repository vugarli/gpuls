package scenario

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vugarli/gpuls/internal/sink"
	"gopkg.in/yaml.v3"
)

// httpKeys are the settings that only an HTTP sink has.
var httpKeys = []string{"batch", "flush", "connections", "timeout", "retries", "headers"}

// http reads the settings of an HTTP sink; from is nil if it only has an address.
func (l *loader) http(address value, text string, from section) *sink.HTTPConfig {
	u, err := url.Parse(text)
	if err != nil || u.Hostname() == "" {
		// Does not repeat the address, which can hold a password.
		l.add(address, "needs a server, like http://localhost:8080/path")
	}
	return &sink.HTTPConfig{
		URL:         text,
		Header:      l.headers(from),
		Batch:       read(l, from, "batch", 500, intBetween(1, 1_000_000)).val,
		Flush:       read(l, from, "flush", time.Second, positiveDuration).val,
		Connections: read(l, from, "connections", 8, intBetween(1, 1000)).val,
		Timeout:     read(l, from, "timeout", 10*time.Second, positiveDuration).val,
		Retries:     read(l, from, "retries", 3, intBetween(0, 100)).val,
		Secrets:     slices.Clone(l.secrets),
	}
}

var headerName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

func (l *loader) headers(from section) http.Header {
	out := http.Header{}
	v, given := from["headers"]
	if !given {
		return out
	}
	var names []string // any name is known
	if n := v.resolved(); n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			names = append(names, n.Content[i].Value)
		}
	}
	sec := l.section(v, names, nil)
	for _, name := range names { // in file order
		header := sec[name]
		if !headerName.MatchString(name) {
			l.add(header, "is not a valid header name")
			continue
		}
		key := http.CanonicalHeaderKey(name)
		if _, twice := out[key]; twice {
			if slices.Index(names, name) == slices.IndexFunc(names, func(o string) bool { return http.CanonicalHeaderKey(o) == key }) {
				continue // section has already reported it
			}
			l.add(header, "is given twice")
			continue
		}
		text, ok := l.text(header)
		if ok && strings.ContainsFunc(text, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f }) {
			l.add(header, "has a character that a header can't contain")
		}
		out[key] = []string{text}
	}
	return out
}

// HidePassword blanks the password in an address, or in a flag with one.
func HidePassword(address string) string {
	return passwordPattern.ReplaceAllString(address, "${1}xxxxx@")
}

// A pattern also works for a URL that is not valid.
var passwordPattern = regexp.MustCompile(`(://[^/?#@:]*:)[^/?#]*@`)
