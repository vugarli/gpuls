package scenario

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// loader collects problems, so that all of them can be reported at once.
type loader struct {
	file     string
	problems []problem
	tick     setting[time.Duration] // needed to check fault rates
	secrets  []string               // values from the environment, each followed by its ${NAME}
}

type problem struct {
	line int // 0 for flags and missing keys
	text string
}

// value is a setting as written, and where.
type value struct {
	name string // the full key, such as groups[0].speed-max, or the flag
	flag bool
	env  bool // ${NAME} stands for an environment variable, also in what it contains
	node *yaml.Node
}

// resolved follows a YAML alias to what it stands for.
func (v value) resolved() *yaml.Node {
	n := v.node
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

type section map[string]value

// setting is a checked value.
type setting[T any] struct {
	value      // where it was set, for messages
	val   T    // the default if not set or not ok
	set   bool // written by the user
	ok    bool // valid, so that checks against other settings make sense
}

func byDefault[T any](v T) setting[T] { return setting[T]{val: v, ok: true} }

// A parser returns the rule that the text breaks, or "".
type parser[T any] func(string) (T, string)

func read[T any](l *loader, from section, key string, def T, parse parser[T]) setting[T] {
	return readOver(l, from, key, byDefault(def), parse)
}

// readOver returns base if the section does not have the key.
func readOver[T any](l *loader, from section, key string, base setting[T], parse parser[T]) setting[T] {
	v, set := from[key]
	if !set {
		return base
	}
	s := setting[T]{value: v, val: base.val, set: true}
	text, ok := l.text(v)
	if !ok {
		return s
	}
	parsed, rule := parse(text)
	if rule != "" {
		l.bad(v, "%s", rule)
		return s
	}
	s.val, s.ok = parsed, true
	return s
}

// add reports a problem with v.
func (l *loader) add(v value, format string, args ...any) {
	p := problem{text: v.name + ": " + fmt.Sprintf(format, args...)}
	if !v.flag {
		p.line = v.node.Line
		p.text = fmt.Sprintf("%s:%d: %s", l.file, p.line, p.text)
	}
	// Groups can inherit the same bad combination from the top level.
	if !slices.Contains(l.problems, p) {
		l.problems = append(l.problems, p)
	}
}

// bad reports a problem with the text of v, which it repeats.
func (l *loader) bad(v value, rule string, args ...any) {
	l.add(v, "%s %s", v.resolved().Value, fmt.Sprintf(rule, args...))
}

// missing reports a top-level key that has to be given.
func (l *loader) missing(key, why string) {
	where := "--" + key
	if l.file != "" {
		where = l.file + ": " + key
	}
	l.problems = append(l.problems, problem{text: where + ": " + why})
}

func (l *loader) err() error {
	if len(l.problems) == 0 {
		return nil
	}
	slices.SortStableFunc(l.problems, func(a, b problem) int { return cmp.Compare(a.line, b.line) })
	lines := make([]string, len(l.problems))
	for i, p := range l.problems {
		lines[i] = p.text
	}
	return errors.New(strings.Join(lines, "\n"))
}

// parse returns the top node of the file, or nil if it is empty.
func (l *loader) parse(data []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc, second yaml.Node
	err := dec.Decode(&doc)
	if err == io.EOF {
		return nil, nil
	}
	if err == nil {
		switch err = dec.Decode(&second); err {
		case io.EOF:
			err = nil
		case nil:
			return nil, fmt.Errorf("%s:%d: only one YAML document is allowed", l.file, second.Line)
		}
	}
	if err != nil {
		text := strings.TrimPrefix(err.Error(), "yaml: ")
		if rest, ok := strings.CutPrefix(text, "line "); ok {
			return nil, fmt.Errorf("%s:%s", l.file, rest)
		}
		return nil, fmt.Errorf("%s: %s", l.file, text)
	}
	if root := doc.Content[0]; root.Kind != yaml.ScalarNode || root.ShortTag() != "!!null" {
		return root, nil
	}
	return nil, nil // only comments
}

// section reads a mapping and reports the keys that don't belong in it. It
// returns nil if v is not a mapping.
func (l *loader) section(v value, known, later []string) section {
	n := v.resolved()
	if n.Kind != yaml.MappingNode {
		if v.name == "" {
			v.name = "scenario"
		}
		l.add(v, "must be a list of keys and values")
		return nil
	}
	out := section{}
	for i := 0; i < len(n.Content); i += 2 {
		key := n.Content[i]
		name := key.Value
		if v.name != "" {
			name = v.name + "." + key.Value
		}
		at := value{name: name, node: key}
		_, twice := out[key.Value]
		switch {
		case twice:
			l.add(at, "is given twice")
		case slices.Contains(known, key.Value):
			out[key.Value] = value{name: name, env: v.env, node: n.Content[i+1]}
		case slices.Contains(later, key.Value):
			l.add(at, "is not implemented yet")
		default:
			l.add(at, "unknown key")
		}
	}
	return out
}

// items returns the entries of a list. A single value counts as a list of one.
func (l *loader) items(v value) []value {
	n := v.resolved()
	if n.Kind != yaml.SequenceNode {
		return []value{v}
	}
	if len(n.Content) == 0 {
		l.add(v, "must not be empty")
	}
	out := make([]value, len(n.Content))
	for i, item := range n.Content {
		out[i] = value{name: fmt.Sprintf("%s[%d]", v.name, i), flag: v.flag, env: v.env, node: item}
		if v.flag {
			out[i].name = v.name
		}
	}
	return out
}

func (l *loader) text(v value) (string, bool) {
	n := v.resolved()
	switch {
	case n.Kind != yaml.ScalarNode:
		l.add(v, "must be a single value")
	case n.Value == "" || n.ShortTag() == "!!null":
		l.add(v, "has no value")
	case v.env:
		return l.expand(v, n.Value)
	default:
		return n.Value, true
	}
	return "", false
}

var envPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// expand fills in environment variables. Messages must only show the text as
// written, as the values can be secret.
func (l *loader) expand(v value, text string) (string, bool) {
	ok := true
	out := envPattern.ReplaceAllStringFunc(text, func(ref string) string {
		val, set := os.LookupEnv(envPattern.FindStringSubmatch(ref)[1])
		if !set {
			l.add(v, "%s is not set in the environment", ref)
			ok = false
		} else if val != "" {
			l.secrets = append(l.secrets, val, ref)
		}
		return val
	})
	return out, ok
}

func parseInt(s string) (int, string) {
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, "must be a whole number"
	}
	return v, ""
}

func intFrom(lowest int) parser[int] {
	return func(s string) (int, string) {
		v, rule := parseInt(s)
		if rule == "" && v < lowest {
			rule = fmt.Sprintf("must be at least %d", lowest)
		}
		return v, rule
	}
}

func numberUpTo(highest float64) parser[float64] {
	return func(s string) (float64, string) {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || !(v >= 0 && v <= highest) {
			return 0, fmt.Sprintf("must be a number from 0 to %v", highest)
		}
		return v, ""
	}
}

func parseText(s string) (string, string) { return s, "" }

func parseDuration(s string) (time.Duration, string) {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, "must be a time like 100ms, 30s or 5m"
	}
	if d < 0 {
		return 0, "must not be negative"
	}
	return d, ""
}

func positiveDuration(s string) (time.Duration, string) {
	d, rule := parseDuration(s)
	if rule == "" && d == 0 {
		rule = "must be above 0"
	}
	return d, rule
}

// short writes 5m instead of 5m0s.
func short(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
