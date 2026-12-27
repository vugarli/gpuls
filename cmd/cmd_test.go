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
