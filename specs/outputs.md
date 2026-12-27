# Outputs

Covers F5 (truth), F6 (sinks), F8 (run report) and F9 (verify).

Gpulse writes more than one kind of record, and each goes to sinks that accept that kind: events to `sink`, fault records to `fault-log`, and true positions to `truth`. All use the same sinks and JSON Lines format, except the Tile38 sink, which has its own format and takes only events.

## Event format

One JSON object per event for every sink except [Tile38](#tile38), fields always in this order:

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

Today: fields are named as in Go (`ObjectID`, `TS`, `Lat`) and numbers have full precision.

## Sinks

The set stays small. Other systems can be fed by transforming the output downstream.

| Sink | Address | State |
| --- | --- | --- |
| File | `file://path` | Exists |
| Discard | `discard://` | Exists |
| Stdout | `stdout://` | 1st to build |
| HTTP | `http://`, `https://` | 2nd |
| MQTT | `mqtt://host:port/topic`, `mqtts://` | 3rd |
| Tile38 | `tile38://host:port/key` | 4th |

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
- Stdout carries only one kind of record. Everything else goes to stderr, so output can be piped.
- `--sink` on the command line takes an address only, so its settings are the defaults.
- `${NAME}` in a sink setting is read from the environment, so secrets stay out of scenario files. An unset name is an error. Values are never printed.

### File

- If the file exists, the run stops before it starts, unless `--force` is given. This also applies to truth, the fault log and the report. Today a second run is appended.
- Missing folders are an error.

### HTTP

- Sends `POST` with JSON Lines, content type `application/x-ndjson`. Each line has the same bytes as in the file sink.
- A request goes out when it has `batch` events, or `flush` after its first event.
- Any 2xx counts as success. Connection errors, timeouts, 429 and 5xx are retried with growing waits, up to `retries` times. Other statuses fail at once. A failed batch is counted, and the run goes on.
- Each device always uses the same connection, so its events arrive in order unless a fault reorders them. A batch waiting for a retry holds back later batches on its connection.
- A retry after a timeout can deliver a batch twice. The run report counts retries, because such copies are not in the fault log.

| Setting | Default |
| --- | --- |
| `batch` | 500 |
| `flush` | 1s |
| `connections` | 8 |
| `timeout` | 10s |
| `retries` | 3 |
| `headers` | none |

### MQTT

- Uses the Eclipse Paho client. One event per message, as one JSON object.
- The topic can contain `{id}` and `{group}`: `fleet/{group}/{id}`.

| Setting | Default |
| --- | --- |
| `qos` | 1 (0 or 1) |
| `connections` | 1 |
| `username`, `password` | none |

With `qos: 0` a message counts as sent once it is written, because the broker does not confirm it.

### Tile38

Writes each event as the device's current position in a Tile38 collection, to test geofences and position lookups under load:

```
SET fleet taxis-17 FIELD speed 13.42 FIELD heading 271.5 FIELD seq 42 FIELD ts 1893477641300 POINT 40.3701234 49.8372345
```

- The collection is the `key` in the address, and can contain `{group}`. The default port is 9851.
- Values have the same precision as in the JSON format, except `ts`, which is Unix time in milliseconds. `show-faults` has no effect here.
- Commands are sent in batches over Tile38's Redis protocol, without waiting for each reply. A batch goes out when it has `batch` events, or `flush` after its first event.
- An event counts as sent when Tile38 replies OK. An error reply counts it as failed, without a retry. After a connection error or timeout the whole batch is sent again, up to `retries` times.
- Each device always uses the same connection, as with HTTP.
- Tile38 keeps only the latest `SET` for each device. Duplicates leave no trace, a late event overwrites a newer position, and `verify` cannot be used on it.
- It cannot be used for `truth` or `fault-log`.

| Setting | Default |
| --- | --- |
| `batch` | 500 |
| `flush` | 1s |
| `connections` | 8 |
| `timeout` | 10s |
| `retries` | 3 |
| `password` | none |

## Slow or failing sinks

A slow backend can never change event content. It can only change when events are delivered, and whether they are.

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
- Reports taken, events emitted, and events lost while held
- For each sink, including truth and fault log: sent, failed, dropped, retries
- Target and achieved events/s, and the longest time the run fell behind
- HTTP, MQTT and Tile38 latency: median, 95th and 99th percentile, maximum
- Number of faults by type, and the probabilities drawn by `faults: random`

During a real-time run, one progress line every 10 seconds shows virtual time, events/s, failures and lag. There is no metrics endpoint.

On Ctrl+C the run stops generating, delivers what is already in the sink queues for at most 10 seconds, then writes the report. Events left after that count as dropped. Events still held inside devices by a fault are lost, as at a normal end.

## Verify

```sh
gpulse verify --sent out/events.jsonl --received stored.jsonl
```

- `--sent` is what a file sink wrote during the run. `--received` is an export from your backend as JSON Lines, where each line needs only `id` and `seq`. Order does not matter.
- It lists events that are:
  - **missing:** sent, but not received
  - **unexpected:** received, but never sent
  - **repeated:** received more often than sent
- With `--dedup`, each event must be received exactly once, however often it was sent. This tests a backend that removes duplicates.
- It compares identity only, not positions or other values.
- The file sink sees every event, so events that failed or were dropped on the way to the backend show up as missing. Check the run report first.
- Exits 0 if nothing is found, 1 otherwise.

## Ground truth

Truth is where each device really was, before noise and faults. It is a separate kind of record with its own sink, and is off unless `truth` is set:

```yaml
truth: file://out/truth.jsonl
```

```json
{"id":"taxis-17","seq":42,"ts":"2030-01-01T06:00:41.300Z","lat":40.3701198,"lon":49.8372301,"speed":13.38,"heading":271.2,"mode":"moving"}
```

- Fields have the same meaning and precision as in events, but `ts` is the true virtual time, never the skewed clock. `mode` is `moving` or `stopped`.
- There is one record for every report, including those a fault suppressed or that were lost while held. A device that had a fatal error takes no more reports, so its truth ends there too.
- Records are ordered by `ts`, then device.
- Join events to truth on `id` and `seq`. Duplicates give several events for one truth record. A truth record without an event was lost to a fault.
- Truth is never sent to the event sinks, so the system under test does not see it.

**Use it to check whether positions are right:** the error left after smoothing or map matching, whether an outlier filter removes jumps and keeps good fixes, or whether geofence alerts, trip distance and stop detection match what the vehicle really did.

**You don't need it to find loss, duplicates or wrong order.** `seq`, `verify` and the fault log cover those.

**Size:** 10,000 devices at 1 Hz give 36 million records an hour, roughly 5 GB. For large runs, leave truth off and get it later by running the same scenario and seed with `--clean`.

Today: the config has a truth sink and a `Truth` record, but nothing fills them.

## Acceptance checks

- A sink failure never changes generated content.
- File, stdout and HTTP output of the same run contain the same events.
- One device's events arrive over HTTP and Tile38 in emit order, including after retries.
- After a run without failures, Tile38 holds each device's last emitted event.
- For every event sink, sent + failed + dropped equals the number of events emitted. For truth, it equals the number of reports taken.
- With `drop`, a stalled sink does not slow the run or the other sinks.
- Ctrl+C delivers what is queued, waits at most 10 seconds, and still writes the report.
- Secrets never appear in the report, logs or errors.
- `verify` passes on a run's own output, including one with duplicates, and names any event that is removed or added.
- Every telemetry event can be matched to its true position by device ID and sequence number.
- Turning truth on or off leaves the events byte-identical.
- A `--clean` run's events match the original run's truth records, for every `id` and `seq` in the original.
