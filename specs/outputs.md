# Outputs

Covers F5 (truth), F6 (sinks), F8 (run report) and F9 (verify).

Each kind of record goes to its own sinks: events to `sink`, true positions to `truth`, fault records to `fault-log` (format in [faults.md](faults.md#fault-log)). All use the same sinks and JSON Lines format, except Tile38, which has its own format and takes only events.

## Event format

One JSON object per event, fields always in this order:

```json
{"id":"taxis-17","seq":42,"ts":"2030-01-01T06:00:41.300Z","lat":40.3701234,"lon":49.8372345,"speed":13.42,"heading":271.5}
```

| Field | Meaning | Precision |
| --- | --- | --- |
| `id` | Device | |
| `seq` | Report number, from 1 | Whole number |
| `ts` | Fix time by the device's clock | RFC 3339, milliseconds, UTC |
| `lat`, `lon` | Position | 7 decimals, about 1 cm |
| `speed` | m/s | 2 decimals |
| `heading` | Degrees clockwise from north | 1 decimal, 0.0 to 359.9; 360.0 is written as 0.0 |

With `show-faults: true`, for debugging, events hit by a fault get a last field with the fault keys, such as `"faults":["jump","skew"]`. A duplicate and its original both list `duplicate`. Other fields don't change. It is off by default, since a real backend would never see it.

## Sinks

| Sink | Address |
| --- | --- |
| File | `file://path` |
| Discard | `discard://` |
| Stdout | `stdout://` |
| HTTP | `http://`, `https://` |
| MQTT | `mqtt://host:port/topic`, `mqtts://` |
| Tile38 | `tile38://host:port/key` |

The set stays small. Other systems can be fed by transforming the output downstream.

A sink in the scenario is an address, or a mapping with `to` and settings:

```yaml
sink:
  - stdout://
  - to: https://example.test/ingest
    batch: 500
    headers: {Authorization: "Bearer ${TOKEN}"}
    when-slow: drop
```

- Several sinks can be used at once, and each gets every event.
- `--sink` on the command line takes an address only, so its settings are the defaults.
- `${NAME}` in a sink setting is read from the environment, so secrets stay out of scenario files. An unset name is an error. Values are never printed: addresses are shown as written, and errors with the name in place of the value. The password in a `user:password@` address is blanked.
- A setting that the kind of sink does not have is an error.

| Setting | HTTP | Tile38 | MQTT |
| --- | --- | --- | --- |
| `batch`, events | 500 | 500 | |
| `flush` | 1s | 1s | |
| `connections` | 8 | 8 | 1 |
| `timeout` | 10s | 10s | |
| `retries` | 3 | 3 | |
| `headers` | none | | |
| `qos` | | | 1 (0 or 1) |
| `username` | | | none |
| `password` | | none | none |

HTTP and Tile38 send a batch when it has `batch` events, or `flush` after its first event. In both, each device always uses the same connection, so its events arrive in order unless a fault reorders them.

### File

- If the file exists, the run stops before it starts, unless `--force` is given. This also applies to truth, the fault log and the report.
- Missing folders are an error.

### Stdout

Carries only one kind of record. Everything else goes to stderr, so output can be piped.

### HTTP

- Sends `POST` with JSON Lines, content type `application/x-ndjson`. Each line has the same bytes as in the file sink.
- Any 2xx counts as success. Connection errors, timeouts, 429 and 5xx are retried up to `retries` times, after waits of 250 ms, 500 ms and so on, doubling up to 10 s. Other statuses fail at once, also redirects. A failed batch is counted, and the run goes on.
- `timeout` is for one attempt.
- With a `queue` smaller than `batch` × `connections`, it can fill up before any batch does, and then waits for `flush`.
- A batch waiting for a retry holds back later batches on its connection.
- A retry after a timeout can deliver a batch twice. The run report counts retries, because such copies are not in the fault log.

### MQTT

- Uses the Eclipse Paho client. One event per message, as one JSON object.
- The topic can contain `{id}` and `{group}`: `fleet/{group}/{id}`.
- Without a port, 1883 is used, and 8883 for `mqtts`. `username` and `password` can also be part of the address.
- Each device always uses the same connection. Up to 100 events of a connection wait for the broker's answer at a time.
- A lost connection, or no answer within 10 s, opens a new one, after the same waits as for HTTP. All events without an answer are then sent again in order, so copies can arrive, but no event overtakes an earlier one the first time.
- After 4 attempts in a row without any progress, all events that wait for that connection count as failed, and the run goes on. A refused login fails at once.
- With `qos: 0` a message counts as sent once it is written, because the broker does not confirm it. It has no latency figures.

### Tile38

Writes each event as the device's current position in a Tile38 collection, to test geofences and position lookups under load:

```
SET fleet taxis-17 FIELD speed 13.42 FIELD heading 271.5 FIELD seq 42 FIELD ts 1893477641300 POINT 40.3701234 49.8372345
```

- The collection is the `key` in the address, and can contain `{group}`. The default port is 9851. The password can also be part of the address, as `tile38://:password@host:port/key`.
- As `truth` or `fault-log` it is an error, since it takes only events.
- Values have the same precision as in the JSON format, except `ts`, which is Unix time in milliseconds. `show-faults` has no effect here.
- Batches go over Tile38's Redis protocol, without waiting for each reply.
- An event counts as sent when Tile38 replies OK. An error reply counts it as failed, without a retry. After a connection error or timeout, or while Tile38 answers `LOADING` after a restart, the whole batch is sent again, up to `retries` times. If none of them gets through, the events that were answered still count by their answer, and the rest as failed. A refused login fails at once.
- Tile38 keeps only the latest `SET` for each device. Duplicates leave no trace, a late event overwrites a newer position, and `verify` cannot be used on it.

## Slow or failing sinks

A slow backend can only change when events are delivered, and whether they are.

- Each sink has its own queue, `queue: 100000` events by default, so a slow sink does not hold up the others until its queue is full.
- `when-slow` says what happens then:

| Value | Effect | Use |
| --- | --- | --- |
| `wait` (default) | The whole run waits, and the report says how far it fell behind | Bad-data tests: nothing is lost |
| `drop` | New events are dropped for that sink and counted | Load tests: the target load is held |

- `drop` together with `speedup: max` is an error. Such a run has no target pace, so it would drop most events.
- `truth` and `fault-log` always wait. `when-slow: drop` is an error there, because an incomplete reference is misleading.

## Run report

Printed to stderr at the end, and written as JSON with `--report path`:

- Seed, Gpulse version, scenario checksum and the command-line flags used: what is needed to repeat the run
- Reports taken, events emitted (with copies), and events lost while held
- Whether it was interrupted
- For each sink, including truth and fault log: sent, failed, dropped, retries
- Target and achieved events/s, and the longest time the run fell behind. The target is the events emitted over the wall time planned for them, and is left out with `speedup: max`. Achieved is the same over the time that generating took
- Drain: how long the sinks then still needed
- HTTP, MQTT and Tile38 latency: median, 95th and 99th percentile, maximum. A timeout counts as a request that took that long; one that could not connect does not count. For MQTT it is the time until the broker confirms an event, and `retries` counts events sent again. Percentiles are at most 1.6% too high
- Number of faults by type, and the probabilities drawn by `faults: random`

On stderr, what was already printed at the start is not repeated: the seed and other settings, and the drawn probabilities. The report file is created at the start of the run, and passwords in the flags are blanked.

During a run that is not `speedup: max`, one progress line every 10 seconds shows virtual time, events/s, failures and lag. There is no metrics endpoint.

On Ctrl+C the run stops generating, delivers what is already in the sink queues for at most 10 seconds, then writes the report. Events left after that count as dropped. Events still held inside devices by a fault are lost, as at a normal end.

## Verify

Compares the events your backend stored with the events the run emitted, which turns a bad-data run into a pass/fail CI test.

```sh
gpulse verify --sent out/events.jsonl --received stored.jsonl
```

- `--sent` is what a file sink wrote during the run. `--received` is an export from your backend as JSON Lines, where each line needs only `id` and `seq`. Order does not matter. Both are JSON Lines; a line without them, or a `--sent` file without events, is an error (exit code 2).
- It lists events that are:
  - **missing:** received less often than sent, so a lost copy counts too
  - **unexpected:** received, but never sent
  - **repeated:** received more often than sent
- Events of one device in a row with the same problem share a line, such as `seq 601-900`. Lines are ordered by problem, then device, then sequence number. At most `--limit` lines are listed for each problem, 100 by default and 0 for all. A last line has the totals, which count every copy.
- With `--dedup`, each event must be received exactly once, however often it was sent. This tests a backend that removes duplicates.
- It compares identity only, not positions or other values.
- The file sink sees every event, so events that failed or were dropped on the way to the backend show up as missing. Check the run report first.
- Exits 0 if nothing is found, 1 otherwise.

## Ground truth

Truth is where each device really was, before noise and faults. Off unless `truth` is set:

```yaml
truth: file://out/truth.jsonl
```

```json
{"id":"taxis-17","seq":42,"ts":"2030-01-01T06:00:41.300Z","lat":40.3701198,"lon":49.8372301,"speed":13.38,"heading":271.2,"mode":"moving"}
```

- Fields have the same meaning and precision as in events, but `ts` is the true virtual time, never the skewed clock. `mode` is `moving` or `stopped`.
- There is one record for every report, including those a fault suppressed or that were lost while held. It ends at a fatal error, as the device takes no more reports.
- Records are ordered by `ts`, then device.
- Join events to truth on `id` and `seq`. Duplicates give several events for one truth record. A truth record without an event was lost to a fault.
- Truth is never sent to the event sinks, so the system under test does not see it.
- **Use it to check whether positions are right:** the error left after smoothing or map matching, whether an outlier filter removes jumps and keeps good fixes, or whether geofence alerts, trip distance and stop detection match what the vehicle really did.
- **You don't need it to find loss, duplicates or wrong order.** `seq`, `verify` and the fault log cover those.
- **Size:** 10,000 devices at 1 Hz give 36 million records an hour, roughly 5 GB. For large runs, leave truth off and get it later by running the same scenario and seed with `--clean`.

## Acceptance checks

- A sink failure never changes generated content.
- File, stdout and HTTP output of the same run contain the same events.
- One device's events arrive over HTTP and Tile38 in emit order, including after retries.
- After a run without failures, Tile38 holds each device's last emitted event.
- For every event sink, sent + failed + dropped equals the number of events emitted. For truth, it equals the number of reports taken.
- With `drop`, a stalled sink does not slow the run or the other sinks.
- Ctrl+C delivers what is queued, waits at most 10 seconds, and still writes the report.
- Secrets never appear in the report, logs or errors.
- `verify` passes on a run's own output, including one with duplicates, and fails and names any event that is removed or added.
- Every telemetry event can be matched to its true position by device ID and sequence number.
- Turning truth on or off leaves the events byte-identical.
- A `--clean` run's events match the original run's truth records, for every `id` and `seq` in the original.
