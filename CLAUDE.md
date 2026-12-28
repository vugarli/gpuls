# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

Gpulse is a deterministic GPS telemetry simulator / load tester. The goal is to mimic real-world telemetry by adding sensor noise and injecting faults. The module is `github.com/vugarli/gpuls`, while the CLI calls itself `gpulse`.

## Commands

```sh
go build -o bin/ ./cmd        # main package is ./cmd; bin/ is gitignored
go vet ./...
go test ./...
go test ./internal/sim -run 'TestCancel/delivers' -v   # single subtest
go test -race ./...           # needs gcc; on Windows put its bin folder first in PATH

# quick smoke run: unthrottled, no output
go run ./cmd run --bbox 49.75,40.35,49.90,40.45 --sink discard:// --duration 1m --speedup max --seed 1
```

# DOs
- Read only the relevant spec section, and limit long command output.
- Start from the Progress table in `specs/general.md` to see what is built and what is next, and update it with every feature change.
- Update `README.md` in the same commit whenever something a user sees changes: commands, flags, scenario keys, defaults, sinks, output format, exit codes, or how to build. It describes only what works today, so move a feature out of its "planned" note once it is built. Run the commands and examples you add or change.
-  Before finishing: run the test suite. Only mark the task `done` if all tests pass.


## Execution Workflow
- Read `/specs/general.md` and keep track of features and their state there.
- Don't push to remote repo




## Architecture

**Flow:** CLI flags/YAML → `scenario.Load` (all defaults and user-facing checks) → `openSinks` → `sim.Config` → `sim.NewEngine` → `Engine.Run`.

**Engine loop (`internal/sim/engine.go`):** `spawn` creates devices in device order, split into chunks of neighbours from one group (`chunk.go`). On each tick, workers claim chunks and run them in parallel, which also encodes the events; after all chunks finish, their batches are pushed in chunk order to every sink's queue. Each `sink.Queue` has its own goroutine and counts sent, failed and dropped events (`Engine.Stats`). A full queue blocks the tick loop with `Wait`, or drops new events with `Drop`. After a cancel, queued events get `DrainTimeout` to be delivered. The design is in `specs/architecture.md`; rejected options and reasons are in `specs/alternatives.md`, needed only to reconsider a decision.

**Determinism:** everything random must come from the device's own streams, `newPCG(seed, group, number, stage)` in `seed.go`; use a new `stage` string for an independent stream. Never use global rand or wall-clock time in simulation logic: wall time is only for `SimSpeedup` throttling. The output bytes must not depend on the worker count.

**Movement:** a `MoverFactory` builds one read-only `Mover` for all devices of a group; per-device state belongs in `Device`. `Start` prepares a new device, `Step` moves it by one tick. `RandomMover` uses `advance`, which reflects it off the `World` bounds. `follower` (`follower.go`) drives any `path` (`path.go`), whose braking limits are worked out once in `newPath`; a `pathSource` says which path comes next. Routes are one source (`route.go`), roads would be another.

**Noise (`noise.go`):** `advance` runs every tick and `apply` only changes the reported event, after truth is recorded. In `chunk.run`, anything random must first point `c.src.PCG` at one of the device's own streams.

**Faults (`faults.go`):** `changePeriods` starts and ends period faults before the report of the same tick, and `faultyReport` applies them and then sends, holds or loses the event. Each rule draws only from its own stream, also when another rule hides it, so adding a fault never moves another. Records go through `writeLog`; `finish` logs what is still active after the last tick.

**Sinks (`internal/sink`):** a sink receives encoded batches, which it shares with other sinks and must not change. `Encoder()` names the format it needs, and workers run each distinct encoder (`internal/record`) once per event. A sink with connections is a `RemoteSink`: `Send` only hands events over, and it calls `done` once for every event, delivered or not. `HTTPSink` (`http.go`) and `Tile38Sink` (`tile38.go`) send events in batches, which `batcher.go` fills, orders and retries for both. `MQTTSink` (`mqtt.go`) sends each event by itself. `MemSink` is for tests. Variety of sinks are meant to be kept small, as egress can be later transformed by DSPs for downstream. 

**Run report (`internal/report`):** built from `Engine.Totals`, `Pace` and `Stats` after a run. Chunks count into their own `Totals`; `Engine.Progress` is the only one that is safe during a run.

**CLI config:**
- `internal/scenario` reads flags and YAML through the same `read` calls, so both get the same checks. A top-level key that is also a flag is listed in `scenario.Flags`; a file-only key is added to the `known` keys of its section. A setting of a remote sink goes in `remoteKeys` and in the keys of its kind (`http.go`, `mqtt.go`, `tile38.go`).
- `${NAME}` is filled in where `value.env` is set, which is in sinks only. Never put the filled-in value in a message.
- Problems are collected with `loader.bad`/`add`, which name the line or flag, and are reported all at once.
- `SimSpeedup` is 0 for unthrottled (`max` in the CLI), and `SimDuration` is 0 for run until cancelled.
- Exit code 1 is only for `runError`, a problem during a run. Everything else exits 2.
- A new mover is wired in `scenario.go`. A new sink needs its address accepted in `loader.sink` (`scenario.go`) and has to be opened in `cmd/sinks.go`.


## Detailed spec of each architecture component is present in /specs/[component_name].md. Use those when working on related feature.

