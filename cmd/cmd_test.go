package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vugarli/gpuls/internal/report"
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

// The report and stderr must tell the same story as the files.
func TestHTTPRunAndReport(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GPULSE_TOKEN", "hunter2")
	var mu sync.Mutex
	var got []string
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer hunter2" {
			t.Errorf("got the header %q", r.Header.Get("Authorization"))
		}
		if requests++; requests%10 == 0 {
			w.WriteHeader(503)
			return
		}
		got = append(got, strings.SplitAfter(strings.TrimSpace(string(body))+"\n", "\n")...)
	}))
	defer server.Close()
	const text = `
bbox: "1,1,2,2"
duration: 2m
speedup: max
seed: 1
faults: random
sink:
  - file://events.jsonl
  - {to: "URL/hunter2", batch: 100, headers: {Authorization: "Bearer ${GPULSE_TOKEN}"}}
truth: file://truth.jsonl
fault-log: file://faults.jsonl
report: report.json
`
	if err := os.WriteFile("s.yaml", []byte(strings.Replace(text, "URL/hunter2", server.URL+"/${GPULSE_TOKEN}", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out := gpulse(t, "run -c s.yaml --entities 300")
	if code != 0 {
		t.Fatal(out)
	}
	read := func(name string) string {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	lines := func(name string) int { return strings.Count(read(name), "\n") }

	got = slices.DeleteFunc(got, func(l string) bool { return l == "" })
	want := strings.SplitAfter(strings.TrimSuffix(read("events.jsonl"), "\n")+"\n", "\n")
	want = want[:len(want)-1]
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the server got %d events that differ from the %d in the file", len(got), len(want))
	}

	var r report.Report
	if err := json.Unmarshal([]byte(read("report.json")), &r); err != nil {
		t.Fatal(err)
	}
	faults := uint64(0)
	for _, n := range r.Faults {
		faults += n
	}
	if int(r.Events) != lines("events.jsonl") || int(r.Reports) != lines("truth.jsonl") || int(faults) != lines("faults.jsonl") || faults == 0 {
		t.Errorf("the files do not match %+v", r)
	}
	if len(r.Sinks) != 4 || r.Sinks[1].Sent != r.Events || r.Sinks[1].Retries == 0 || r.Sinks[1].Latency == nil ||
		r.Seed != 1 || len(r.Checksum) != 64 || !slices.Equal(r.Flags, []string{"--config=s.yaml", "--entities=300"}) || r.RandomFaults == "" {
		t.Errorf("got %+v", r)
	}
	if shown := out + read("report.json"); strings.Contains(shown, "hunter2") {
		t.Errorf("the token is shown:\n%s", shown)
	}

	if code, out := gpulse(t, "run -c s.yaml --sink discard:// --truth discard:// --fault-log discard://"); code != 2 || !strings.Contains(out, "report.json already exists") {
		t.Errorf("exit %d: %s", code, out)
	}
	server.Config.Handler = http.NotFoundHandler()
	code, out = gpulse(t, "run -c s.yaml --duration 1s --force --sink http://bob:hunter2@"+server.Listener.Addr().String())
	if code != 1 || !strings.Contains(out, "first error: the server answered 404 Not Found") || strings.Contains(out+read("report.json"), "hunter2") {
		t.Errorf("exit %d: %s", code, out)
	}
}

// Tile38 must end up with the last event of each device, as the file has it.
func TestTile38Run(t *testing.T) {
	t.Chdir(t.TempDir())
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var mu sync.Mutex
	last := map[string]string{}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				var args []string
				for in := bufio.NewScanner(conn); in.Scan(); {
					if args = append(args, in.Text()); len(args) < 37 { // *18, then a length and a text each
						continue
					}
					arg := func(n int) string { return args[2*n+2] }
					mu.Lock()
					last[arg(2)] = fmt.Sprintf(`%s: "seq":%s, "lat":%s,"lon":%s,"speed":%s,"heading":%s}`, arg(1), arg(11), arg(16), arg(17), arg(5), arg(8))
					mu.Unlock()
					args = nil
					if _, err := conn.Write([]byte("+OK\r\n")); err != nil {
						return
					}
				}
			}()
		}
	}()
	code, out := gpulse(t, "run --bbox 1,1,2,2 --entities 300 --duration 2m --speedup max --seed 1 --report r.json --sink file://e.jsonl --sink tile38://"+l.Addr().String()+"/all-{group}")
	if code != 0 {
		t.Fatal(out)
	}
	data, err := os.ReadFile("e.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for _, line := range lines {
		id := strings.Split(line, `"`)[3]
		before, after, _ := strings.Cut(line, `"ts":`)
		_, seq, _ := strings.Cut(before, `"seq":`)
		_, position, _ := strings.Cut(after, ",")
		want[id] = "all-" + id[:strings.LastIndex(id, "-")] + `: "seq":` + seq + " " + position
	}
	mu.Lock()
	defer mu.Unlock()
	if len(want) != 300 || !maps.Equal(last, want) {
		t.Errorf("%d devices in Tile38, %d in the file, such as\n%s\n%s", len(last), len(want), last["device-0"], want["device-0"])
	}
	report, _ := os.ReadFile("r.json")
	if !strings.Contains(string(report), "latency") || !strings.Contains(out, fmt.Sprintf("sent=%d  failed=0  dropped=0  retries=0  latency", len(lines))) {
		t.Errorf("got %s", out)
	}
}

func TestProgressAndInterrupt(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ctx, stop := context.WithCancel(ctx)
	time.AfterFunc(1500*time.Millisecond, stop)
	var out bytes.Buffer
	root := newRoot()
	root.SetArgs(strings.Fields("run --bbox 1,1,2,2 --duration 0 --seed 1 --sink file://e.jsonl --report r.json"))
	root.SetErr(&out)
	defer func(d time.Duration) { progressEvery = d }(progressEvery)
	progressEvery = 400 * time.Millisecond
	if err := root.ExecuteContext(ctx); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "not-delivered=0  behind="); n < 2 {
		t.Errorf("%d progress lines in:\n%s", n, out.String())
	}
	data, err := os.ReadFile("r.json")
	if err != nil || !strings.Contains(string(data), `"interrupted": true`) {
		t.Errorf("got %s, %v", data, err)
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

func TestVerify(t *testing.T) {
	t.Chdir(t.TempDir())
	const text = `
bbox: "1,1,2,2"
duration: 2m
speedup: max
seed: 1
sink: file://sent.jsonl
faults: {duplicate: {probability: 0.05}, reorder: {probability: 0.05}, dropout: {per-hour: 20}}
`
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("s.yaml", text)
	if code, out := gpulse(t, "run -c s.yaml"); code != 0 {
		t.Fatal(out)
	}
	expect := func(args string, code int, contains string) {
		t.Helper()
		if got, out := gpulse(t, "verify --sent sent.jsonl "+args); got != code || !strings.Contains(out, contains) {
			t.Errorf("verify %s\nexit %d, want %d and %q in:\n%.500s", args, got, code, contains, out)
		}
	}
	data, err := os.ReadFile("sent.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	all := strings.SplitAfter(string(data), "\n")
	all = all[:len(all)-1]
	name := func(line string) string {
		var e struct {
			ID  string
			Seq uint64
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("  %s  seq %d", e.ID, e.Seq)
	}

	expect("--received sent.jsonl", 0, "missing=0  unexpected=0  repeated=0")
	unique := slices.Compact(slices.Clone(all)) // copies follow the original
	if len(unique) == len(all) {
		t.Fatal("the run has no duplicates")
	}
	write("unique.jsonl", strings.Join(unique, ""))
	expect("--received unique.jsonl --dedup", 0, "missing=0")
	expect("--received unique.jsonl", 1, "received 1 of 2")
	expect("--received sent.jsonl --dedup", 1, "received 2 times instead of 1")

	// Any single event that is removed or added is named.
	for _, i := range []int{0, len(all) / 2, len(all) - 1} {
		write("less.jsonl", strings.Join(slices.Delete(slices.Clone(all), i, i+1), ""))
		expect("--received less.jsonl", 1, "missing   "+name(all[i]))
		write("more.jsonl", string(data)+all[i])
		expect("--received more.jsonl", 1, "repeated  "+name(all[i]))
	}
	write("more.jsonl", string(data)+`{"id":"ghost","seq":3}`)
	expect("--received more.jsonl", 1, "unexpected  ghost  seq 3")

	expect("--received none.jsonl", 2, "none.jsonl")
	expect("--received s.yaml", 2, "s.yaml:2: is not a JSON object")
	expect("--received sent.jsonl --limit -1", 2, "--limit")
	expect("", 2, `"received" not set`)
}
