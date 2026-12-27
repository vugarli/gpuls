package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

// gpulse runs a command line and returns its exit code and output.
func gpulse(t *testing.T, line string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	root := newRoot()
	root.SetArgs(strings.Fields(line))
	root.SetOut(&out)
	root.SetErr(&out)
	if err := root.ExecuteContext(context.Background()); err != nil {
		return exitCode(err), out.String() + err.Error()
	}
	return 0, out.String()
}

// Truth can be left off in a large run and made later with --clean.
func TestCleanRunEqualsTruth(t *testing.T) {
	t.Chdir(t.TempDir())
	const args = "run --bbox 1,1,2,2 --duration 20s --speedup max --seed 1 "
	for _, line := range []string{
		args + "--sink file://noisy.jsonl --truth file://truth.jsonl",
		args + "--sink file://clean.jsonl --clean",
	} {
		if code, out := gpulse(t, line); code != 0 {
			t.Fatal(out)
		}
	}
	read := func(name string) string {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	clean := read("clean.jsonl")
	if strings.ReplaceAll(read("truth.jsonl"), `,"mode":"moving"}`, "}") != clean {
		t.Error("the clean run differs from the truth")
	}
	if read("noisy.jsonl") == clean {
		t.Error("the first run has no noise")
	}
}

// The same must hold with faults, for every report that the faulty run took.
func TestCleanRunCoversFaultyTruth(t *testing.T) {
	t.Chdir(t.TempDir())
	const text = `
bbox: "1,1,2,2"
duration: 5m
speedup: max
seed: 1
sink: file://events.jsonl
faults: {fatal: {at: 1m, share: 0.5}, frozen: {per-hour: 60}, skew: {offset: 1h}}
`
	if err := os.WriteFile("s.yaml", []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"run -c s.yaml --truth file://truth.jsonl --fault-log file://faults.jsonl --show-faults",
		"run -c s.yaml --sink file://clean.jsonl --clean",
	} {
		if code, out := gpulse(t, line); code != 0 {
			t.Fatal(out)
		}
	}
	lines := func(name string) []string {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	clean := map[string]bool{}
	for _, l := range lines("clean.jsonl") {
		clean[l] = true
	}
	truth := lines("truth.jsonl")
	if len(truth) >= len(clean) {
		t.Errorf("%d truth records and %d clean events: no device had a fatal error", len(truth), len(clean))
	}
	for _, l := range truth {
		if !clean[strings.ReplaceAll(l, `,"mode":"moving"}`, "}")] {
			t.Fatalf("not in the clean run: %s", l)
		}
	}
	if l := lines("events.jsonl")[0]; !strings.Contains(l, `"faults":["skew"]`) {
		t.Errorf("--show-faults does not show the skew: %s", l)
	}
	if n := len(lines("faults.jsonl")); n < 100 {
		t.Errorf("only %d fault records", n)
	}
}

func TestExitCodesAndFiles(t *testing.T) {
	t.Chdir(t.TempDir())
	const quick = "run --bbox 1,1,2,2 --duration 2s --speedup max --seed 1 "
	expect := func(line string, code int, contains string) {
		t.Helper()
		if got, out := gpulse(t, line); got != code || !strings.Contains(out, contains) {
			t.Errorf("gpulse %s\nexit %d, want %d and %q in:\n%s", line, got, code, contains, out)
		}
	}

	expect("init s.yaml", 0, "Wrote s.yaml")
	expect("init s.yaml", 2, "already exists")
	expect("validate -c s.yaml", 0, "valid")
	expect("validate -c s.yaml --tick 0", 2, "--tick: 0 must be above 0")
	expect("run --nonsense", 2, "unknown flag")

	expect(quick+"--sink file://a.jsonl", 0, "sent=200")
	first, err := os.ReadFile("a.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	// One existing file must stop the run before it creates the other.
	expect(quick+"--sink file://b.jsonl --sink file://a.jsonl", 2, "a.jsonl already exists")
	if _, err := os.Stat("b.jsonl"); err == nil {
		t.Error("b.jsonl was created")
	}
	expect(quick+"--sink file://b.jsonl --truth file://a.jsonl", 2, "a.jsonl already exists")
	expect(quick+"--sink discard:// --truth file://t.jsonl", 0, "truth file://t.jsonl  sent=200")
	expect(quick+"--sink file://a.jsonl --force", 0, "sent=200")
	if again, err := os.ReadFile("a.jsonl"); err != nil || !bytes.Equal(again, first) {
		t.Errorf("a repeated run with --force gave another file (%v)", err)
	}
}
