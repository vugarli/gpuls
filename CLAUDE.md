# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

Gpulse is a deterministic GPS telemetry simulator / load tester. The goal is to mimic real-world telemetry by adding sensor noise and injecting faults; noise, faults and truth capture are still TODOs in `chunk.run`. The module is `github.com/vugarli/gpuls`, while the CLI calls itself `gpulse`.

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


## Architecture

**Flow:** CLI flags/YAML → `options.simConfig()` → `sim.Config` → `sim.NewEngine` (applies defaults, then validates) → `Engine.Run`.

**Engine loop (`internal/sim/engine.go`):** `spawn` creates devices in device order, split into chunks of neighbours (`chunk.go`). On each tick, workers claim chunks and run them in parallel, which also encodes the events; after all chunks finish, their batches are pushed in chunk order to every sink's queue. Each `sink.Queue` has its own goroutine and counts sent, failed and dropped events (`Engine.Stats`). A full queue blocks the tick loop with `Wait`, or drops new events with `Drop`. After a cancel, queued events get `DrainTimeout` to be delivered. Reasons and alternatives are in `specs/architecture.md`.

**Determinism:** everything random must come from the device's own streams, `newPCG(seed, group, number, stage)` in `seed.go`; use a new `stage` string for an independent stream. Never use global rand or wall-clock time in simulation logic: wall time is only for `SimSpeedup` throttling. The output bytes must not depend on the worker count.

**Movement:** a `MoverFactory` builds one read-only `Mover` for all devices of a group; per-device state belongs in `Device`. `Step` updates the heading and calls the shared `advance`, which moves the device and reflects it off the `World` bounds.

**Sinks (`internal/sink`):** a sink receives encoded batches, which it shares with other sinks and must not change. `Encoder()` names the format it needs, and workers run each distinct encoder (`internal/record`) once per event. `MemSink` is for tests. Variety of sinks are meant to be kept small, as egress can be later transformed by DSPs for downstream. 

**CLI config:**
- YAML keys are the flag names and are applied through the flag set, so a new flag in `addFlags` is automatically a config key. Flags given on the command line win over the file.
- CLI validation is deliberately stricter than the engine, which replaces some zero values with defaults. `SimSpeedup` is 0 for unthrottled (`max` in the CLI), and `SimDuration` is 0 for run until cancelled.
- Both the engine and the CLI reject a bbox with a coordinate of exactly 0.
- A new mover or sink must also be wired into the CLI: `simConfig` in `cmd/options.go` or `newSinks` in `cmd/sinks.go`.


## Detailed spec of each architecture component is present in /specs/[component_name].md. Use those when working on related feature.

