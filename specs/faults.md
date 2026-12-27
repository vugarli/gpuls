# Faults

Covers F4. Faults change what a device reports or when it is sent, never where it truly is.

## Fault types

**Period** faults last for a time drawn from `duration`, in virtual time. **Single** faults hit one report. `a..b` means a value drawn evenly from that range; a single value is also accepted.

| Fault | Key | Kind | Settings and defaults | Effect |
| --- | --- | --- | --- | --- |
| Dropout | `dropout` | Period | `duration: 10s..2m` | New reports are lost |
| Fatal Error | `fatal` | Once per device | none | Sudden permanent stop: no more reports or faults, and held events are lost |
| Store-and-forward | `store-forward` | Period | `duration: 30s..10m`, `max-held: 1000` | Events are held, then sent in a burst, oldest first with their original timestamps, before the next live event. Above `max-held` the oldest are lost |
| Position jump | `jump` | Period | `duration: 1s..5s`, `distance: 50..500` m | Sudden offset, as with multipath. One offset is drawn and kept for the whole period. Speed and heading stay normal |
| GPS drift | `drift` | Period | `duration: 1m..10m`, `sigma: 30` m, `tau: 60s` | Correlated drift, first-order Gauss-Markov, on top of normal noise and from its own stream. Works with noise off too. Builds up from zero, because a sudden offset is a jump |
| Frozen fix | `frozen` | Period | `duration: 10s..5m` | The whole fix repeats, including speed and heading. Timestamp and sequence number advance |
| Clock skew | `skew` | Period or whole run | `duration: 1m..10m`, `offset: -5s..5s`, `ms-per-minute: 0` | Device timestamps step by `offset`; `ms-per-minute` makes the error grow while the fault lasts |
| Duplicate | `duplicate` | Single | `copies: 1` extra | Identical copies with the same sequence number, directly after the original |
| Reorder | `reorder` | Single | `delay: 2..5` reports | The event is sent `delay` reports late, so normally after a newer event. No visible effect if the reports in between are late or lost too |
| Null island | `null-island` | Period | `duration: 1s..10s` | Latitude and longitude become 0, nothing else |

The list is complete. Packet loss, malformed events, week rollover and low accuracy were considered and left out.

## Likelihood

The `faults` section configures faults for the whole fleet or for a group. Not given: no faults.

- Single faults use `probability`: the chance for each report.
- Period faults and `fatal` use `per-hour`: average starts per device in an hour of virtual time.
- A rule has either a likelihood or a fixed time `at`, never both. Only `skew` may have neither: it then lasts the whole run and can't have a `duration`.
- A rule cannot start again while it is active. If two rules of the same fault overlap on a device, the one that started first applies. The other is skipped and not logged.

`faults: random` draws each likelihood once per run from the master seed, on a stream of its own, so groups that use `random` share the same values and changing the seed changes how faulty the fleet is. Other settings use their defaults. The results are printed in the run report so they can be copied into a scenario. The ranges, drawn from evenly, are starting guesses:

| Faults | Range |
| --- | --- |
| Duplicate, reorder | `probability` 0 to 0.01 |
| Fatal error | `per-hour` 0 to 0.05 |
| All others | `per-hour` 0 to 2 |

## Fixed times and targets

```yaml
faults:
  dropout: {per-hour: 0.5, duration: 10s..2m}      # by chance, all devices
  duplicate: {probability: 0.001}
  frozen:                                          # list = several rules
    - {at: 10m, duration: 5m, devices: [taxis-7]}
    - {at: 30m, duration: 2m, group: trucks, share: 0.3}
```

- `at` counts from the start of the run. A single fault with `at` hits the first report from then on. A device that has not started yet at that time, because of `ramp-up`, skips the rule.
- `devices`, `group` and `share` limit a rule. Inside a group's own `faults`, `group` is not allowed.
- A top-level rule that names a group with its own `faults`, or a device in one, is an error, because it would never apply.
- `share: 0.3` picks each matching device with a 30% chance, by its own seed. In a small group the real share can differ noticeably.

## Limits

| Key | Allowed |
| --- | --- |
| `per-hour` | 0 to 3600, and at most one start in 10 ticks on average: 360 with a 1 s tick, 6 with a 1 min tick |
| `probability` | 0 to 1 |
| `share` | Above 0, at most 1 |
| `duration`, `tau` | Above 0 |
| `max-held` | 1 to 1,000,000 |
| `distance` | 0 to 1,000,000 m |
| `sigma` | 0 to 10,000 m |
| `offset` | -200000h to 200000h, enough for a GPS week rollover |
| `ms-per-minute` | -60,000 to 60,000 |
| `copies` | 1 to 1000 |
| `delay` | 2 to 1,000,000 reports. A delay of 1 would have no effect, because rule 5 would sort the two back into order |

A fault can start only once per tick, so a higher `per-hour` would give a rate that is more than 5% too low. For the same reason, `faults: random` needs a tick of at most 3 minutes.

## Determinism

Each device has a separate stream for each fault rule, derived from master seed, device, fault name and the rule's place in its list. Each stream advances at the same pace whether or not other faults are active, so adding one fault never moves another.

## Several faults at once

They combine in this order:

1. Position: drift, then jump, then frozen, then null island. The later one wins; drift and jump add up.
2. Time: clock skew.
3. Delivery: dropout, then store-and-forward, then reorder, then duplicate.

During a dropout or store-and-forward period nothing leaves the device, and events already held wait until the period is over. Events still held when the run ends are lost, and counted in the fault log and the run report.

## Fault log

`fault-log: file://out/faults.jsonl` takes an address like any other sink, but receives fault records instead of events, as JSON Lines. There is one record per fault, with the first and last report it covers:

```json
{"id":"taxis-7","type":"frozen","first_seq":601,"last_seq":900,"start":"2030-01-01T06:10:00.000Z","detail":{}}
```

- `start` is true virtual time, never the skewed clock.
- `detail` holds the drawn values, such as the jump distance or clock offset, and `lost`, the number of held events that were never sent.
- Records are written when the fault ends, ordered by end time, then device, then fault.
- Store-and-forward and reorder end, for the log, once their held events have been sent or lost, as `lost` is not known earlier. `last_seq` is not affected.
- An event held by both is counted as lost by store-and-forward while that holds it, and by reorder after that.
- For a fatal error both numbers are that of the first report that was not taken.
- A fault still active when the run ends or its device dies is logged with the device's last sequence number.
- A fault is logged even if another one hides it, for example a duplicate of an event lost in a dropout.
- A period that covers no report has no effect and is not logged.

## Acceptance checks

- Every injected fault is recorded in the fault log with device, sequence number and type.
- With noise off, every difference between an event and its truth record is explained by a log entry, and so is every truth record without an event.
- Enabling one fault leaves the log entries of all others unchanged. Fatal error is the exception, because it ends the device. So are `lost` and the time of writing: they depend on what other delivery faults lose or hold back.
- Over a long run, how often each fault starts is within 5% of the configured rate, counted over the time it was not already active.
- The truth output is the same with faults on and off, except that it ends earlier for a device with a fatal error.
- Each fault has a test showing its effect on a single device.
