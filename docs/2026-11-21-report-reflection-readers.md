# What a node's reflection carries against what its readers use (report, 2026-11-21)

**Report · measure and propose, nothing built · for the coordinator to rule on · read against `main` at `209ae903`.**
This answers the P3 row "What a node's reflection carries against what its readers use" in `docs/bugs.md` (owner
`cli`, 2026-11-16). Each fact says whether it was read in the code (READ) or run (RAN, with how). Nothing here changes
product code; the probe is a test file under the `measure` build tag.

## The short answer

- The reflection is read, in whole, by four readers, and every one of them goes through one function,
  `telemetry.DecodeMetricSamples` (READ: six call sites, listed below). So the list of what is read is complete.
- Of the 220 metric entries a node that ran turns writes, 125 belong to series no reader decodes (RAN: 24,862 bytes
  left of 40,844 when they go). Dropping them needs no reader to change.
- The histograms' `sum` is read by nobody; the 15m window is read only by the generic fleet view
  (`GET /v1/admin/views/{view}?scope=fleet`), whose default window it is and which nothing in this repository calls.
- Carrying the metrics only every Nth tick is the larger cut (about 80 percent) and needs the readers' staleness
  rule looked at; it is a second decision, after the series are settled.

## The readers

The reflection is `domain.NodeReflection` (`domain/fleet.go:13`), built by `Node.Reflection` and written whole as
JSON by `writeReflection` (`runtime/reflect.go:138`, with `Metrics` set from `metricsSnapshot`, `reflect.go:187`) to
the fleet hash every `ReflectInterval` (2 s, `runtime/node.go:129`). The metrics are the `Metrics` map: one entry per
number, keyed `name{attrs}@window#figure` (`telemetry/samples.go:200`, `EncodeMetricSamples`). A counter has the
figure `v` in each of the four windows (5m, 15m, 1h, 24h); a gauge has `v` under the window `now`; a histogram has
`count`, `sum`, `p50`, `p95`, `p99` in each window. Two families are already left out
(`telemetry.OmittedFromReflection`: `arbor.ephemeral.`, `arbor.runtime.wake.`).

`ListNodes` (`usecase/list_nodes.go:60`) is the one reader of the hash; everyone below reads the nodes it returns.
The six decoders:

| # | Reader | Where | Series, window, figure it reads |
|---|---|---|---|
| 1 | `views/nodes` (the Nodes page), the process's figures | `usecase/env_nodes.go:233` | window 5m: `arbor.process.cpu.seconds` (v), `arbor.process.memory.rss_bytes`, `.max_rss_bytes`, `.heap_bytes`, `arbor.process.goroutines` (the gauges, under `now`), `arbor.meter.steps` (v, steps a second) |
| 2 | `views/nodes`, the leases lost | `usecase/env_nodes.go:249` | window 1h: `arbor.runtime.lease.lost` (v) |
| 3 | The nodes' listing, the storage figures | `usecase/list_nodes.go:47` (`storageOf`, called at `:79`) | `arbor.node.storage_bytes` (gauge, `now`); the listing's JSON then drops `Metrics` (`httpapi/views.go:277`) |
| 4 | The fleet scope of the generic views, `GET /v1/admin/views/{view}?scope=fleet&window=` (default window 15m) | `usecase/read_view.go:251`, fed through `aggregate` (`:300`) and `finish` (`:376`) | any of the four windows the caller names. `process` view: every `arbor.process.*` (cpu, rss, heap, goroutines, gc pause, fds). `runtime` view: `claims`, `turns`, `hibernates`, `parks`, `lease.lost`, `residents` (v), `turn.duration_seconds` (count, p50, p95). `llm` view: `calls`, `cost_micros`, `unpriced`, `tokens` (v), `latency_seconds` (count, p50, p95, p99). `tools` view: `calls` (v), `latency_seconds` (count, p50, p95) |
| 5 | The stats by actor and by model, fleet source (`arbor stats`, `GET …/stats`, the console module's `Stats`, `arbor:node`) | `usecase/app_stats.go:361` (`metricBacked`) | the named window, else 24h: `arbor.runtime.turns` (v, by `turn.exit`), `arbor.runtime.parks` (v), `arbor.meter.*` (`steps`, `cost_micros`, `model_micros`, `tool_micros`, `model_calls`, `tool_calls`, `tokens_in`, `tokens_out`), `arbor.llm.calls`, `cost_micros`, `tokens` (v), `arbor.llm.latency_seconds` (count, by outcome `failed`), `arbor.tool.calls` (v, outcome `blocked`) |

Rows 1 to 3 are the console's Nodes page and the nodes listing, the path the row named. Rows 4 and 5 are readers the
row did not list. The row's "runtime view (a turn's p50 and p95)" is row 4's `runtime` view. The console
(`web/src`) calls none of the generic views (`views/process`, `/runtime`, `/llm`, `/tools`): it reads `views/nodes`
(`web/src/design/data/api/env.ts:204`), `views/spend`, and the stats route. Nothing in `cli/`, `client/` or `sdk/`
calls them either (READ: grep). `docs/console-handoff.md:2173` records that the Nodes page does not use
`views/process`. So row 4 is an API with a route, tests (`usecase`, `httpapi`) and no caller in this repository.

Not readers: `arbor soak` reads `GET /v1/admin/metrics`, the node's own store, not the reflection
(`cli/soak/load.go:640`); the load test, `arbortest/waitdump.go` and `coding_module.go` read the reflection's other
fields, never `Metrics`.

### Field by field: who reads each series

The series a node that ran turns carried (RAN, below), with its readers by number from the table.

| Series | Readers | Figures read | Note |
|---|---|---|---|
| `arbor.process.cpu.seconds` | 1, 4 | v, 5m for 1; any for 4 | |
| `arbor.process.memory.rss_bytes`, `.max_rss_bytes`, `.heap_bytes`, `arbor.process.goroutines` | 1, 4 | gauge | `max_rss` only by 1 |
| `arbor.process.gc.pause_seconds`, `arbor.process.fds` | 4 | v / gauge | no reader but the generic view |
| `arbor.meter.steps` | 1, 5 | v | |
| `arbor.meter.cost_micros`, `model_micros`, `tool_micros`, `model_calls`, `tool_calls`, `tokens_in`, `tokens_out` | 5 | v | |
| `arbor.meter.unpriced_calls` | none | | `countMeter` ignores it (`app_stats.go:470`) |
| `arbor.runtime.turns`, `parks` | 4, 5 | v | |
| `arbor.runtime.claims`, `hibernates`, `residents` | 4 | v / gauge | |
| `arbor.runtime.lease.lost` | 2, 4 | v (1h for 2) | |
| `arbor.runtime.turn.duration_seconds` | 4 | count, p50, p95 | `sum` and `p99` not read |
| `arbor.runtime.step.duration_seconds`, `arbor.runtime.commit.duration_seconds` | none | | `feeds("runtime")` takes them (prefix) and `aggregate` has no case for them |
| `arbor.runtime.notices`, `arbor.runtime.lease.renew.duration_seconds`, `arbor.runtime.node_events.dropped`, `arbor.runtime.wake.late` | none | | same: the prefix feeds them, nothing counts them |
| `arbor.llm.calls`, `cost_micros`, `tokens`, `unpriced` | 4, 5 (`unpriced`: 4) | v | |
| `arbor.llm.latency_seconds` | 4, 5 | count (5), p50 p95 p99 (4) | `sum` not read |
| `arbor.tool.calls` | 4, 5 | v | |
| `arbor.tool.latency_seconds` | 4 | count, p50, p95 | `sum`, `p99` not read |
| `arbor.node.storage_bytes` | 3 | gauge | |
| `arbor.redis.pool.*` (connections, idle, timeouts, waits) | none | | read from the metrics component |
| `arbor.views.books.*` (reference, rebuilds, evictions, oversized, restarts, waits, waiting, bytes, held) | none | | the books' own account is `NodeReflection.Books` already |

One figure is never read anywhere: a histogram's `sum` (nobody reads `MetricSample.Sum` in `usecase` or `httpapi`;
`MergeHistograms` adds it up and nothing uses it). `p99` is read only for the `llm` view's latency.

## The measurement

**How.** A probe, `measure_reflection_size_test.go` (package `arbor_test`, build tag `measure`, so it never runs in
the normal suite): `twoNodes` boots two nodes on one shared memory store and miniredis, node A publishes
`examples/seed/03-labels` and runs three sessions with the scripted model through to a reply and quiet, the clock
advances two minutes three times with a reflect each, and the probe reads node A's field of the fleet hash back and
encodes it as the fleet reads it. It sizes each entry as its key and value in JSON and groups them by series, window
and figure. Run: `go test -tags measure -run TestMeasureReflectionSize -v .` Two runs, 2026-11-21, on `main` at
`209ae903`; the full output is the scratchpad files `refl-measure.txt` and `refl-measure2.txt`.

**Today.**

| | Run 1 | Run 2 |
|---|---|---|
| The reflection | 40,594 bytes | 40,844 bytes |
| Of it, the metrics | 36,835 bytes in 216 entries | 37,085 bytes in 220 entries |
| Of it, everything else (the reflection with `Metrics` left out) | 3,747 bytes | 3,747 bytes |
| Histogram entries | 20,724 bytes in 80 entries | same |
| Counters and gauges | 16,111 bytes in 136 entries | 16,361 bytes in 140 entries |

The difference between the runs is one counter (`arbor.runtime.notices` outcomes), which depends on timing. The row
of 2026-11-16 measured 38,472 bytes, 36,427 of them metrics in 216 entries, histograms 20,300 in 80 entries; the
size has not moved, and the probe reproduces it within 6 percent. One correction to the row: the 80 histogram
entries are 4 series (turn, step, commit, llm latency) times 4 windows times 5 figures; the row's "16 series" counts
a series once per window.

By series (run 1, bytes of metrics, entries):

| Series | Bytes | Entries |
|---|---|---|
| `arbor.llm.latency_seconds` | 6,134 | 20 |
| `arbor.runtime.turn.duration_seconds` | 5,106 | 20 |
| `arbor.runtime.commit.duration_seconds` | 4,790 | 20 |
| `arbor.runtime.step.duration_seconds` | 4,694 | 20 |
| `arbor.views.books.*` (nine series) | 4,027 | 55 |
| `arbor.llm.tokens` | 2,348 | 8 |
| `arbor.meter.*` (eight) | 4,258 | 24 |
| `arbor.runtime.turns`, `claims`, `notices`, `residents` | 2,124 | 17 |
| `arbor.llm.calls`, `unpriced` | 1,660 | 8 |
| `arbor.redis.pool.*` | 703 | 10 |
| `arbor.process.*` | 802 | 12 |
| `arbor.node.storage_bytes` | 189 | 2 |

By window: 5m, 15m, 1h and 24h carry 51 or 52 entries and about 9,000 bytes each; `now` (the gauges) 12 entries and
860 bytes. By figure: `v` 16,111 bytes; `p50` 4,180; `p95` 4,300; `p99` 4,244; `count` 4,016; `sum` 3,984.

**What this node does not show.** It ran one app with one model and no tool call, so the `arbor.tool.*` series are
absent and the `llm`, `meter` and `runtime.turns` entries are one set. Those scale with the number of apps,
definitions, models and tools a node serves; the cut series below (step, commit, books, redis pool, notices) are a
fixed count per node. So the cuts' saving is a floor on a busy node, and the share falls as the node serves more.

## The proposal

Each cut is on top of the one before, measured by the same probe on run 2 (the probe prints the cuts; the reflection
without metrics is 3,747 bytes). A node-hour is 1,800 ticks.

| Cut | Metrics | Reflection | Saved a tick | Saved a node-hour |
|---|---|---|---|---|
| Today | 37,085 bytes, 220 entries | 40,844 | | |
| A: drop the series nobody decodes | 21,103 bytes, 95 entries | 24,862 | 15,982 (39 percent) | 28.8 MB |
| B: A and the histograms' `sum` | 18,947 bytes, 87 entries | 22,706 | 18,138 (44 percent) | 32.6 MB |
| C: B and the 15m window | 14,342 bytes, 67 entries | 18,101 | 22,743 (56 percent) | 40.9 MB |
| D: C, the metrics carried every 5th tick (10 s), in a field of their own | | about 6,620 a tick on average | about 34,200 (84 percent) | about 61.6 MB |

(The per-hour figures are per node, written once each on the commands' pool; the read side is `ListNodes`, which reads
every node's field on every console poll, so a fleet of N nodes costs the reader N times the reflection.)

**A, drop the series no reader decodes (no reader changes).** Stop encoding: `arbor.runtime.step.*`,
`arbor.runtime.commit.*`, `arbor.runtime.notices`, `arbor.runtime.lease.renew.*`, `arbor.runtime.node_events.*`,
`arbor.meter.unpriced_calls`, `arbor.redis.pool.*`, `arbor.views.books.*`. The mechanism exists:
`reflectionOmits` in `telemetry/samples.go:187` is a list of name prefixes, and `arbor.ephemeral.` and
`arbor.runtime.wake.` are on it; the cut adds eight prefixes and moves the doc comment. Prefixes are the wrong shape
long term: a series a node adds later reaches the reflection by default. The better form is an allow list of the
names the six decoders read (a `telemetry` constant list the decoders and the encoder share, so a new reader adds its
name beside its code); that is a small change to the same function. What each reader reads instead: nothing changes
for the four readers, since none decode these series. The series stay in the node's own store, in
`GET /v1/admin/metrics` and in the metrics component (`ReadMetricSeries`; the redis pool and the books were already
documented as read there).

**B, drop `sum` (no reader changes).** `EncodeMetricSamples` stops writing `#sum`; `DecodeMetricSamples` leaves
`Sum` zero; `MergeHistograms` is unaffected for the quantile path. Two tests read it back
(`telemetry/samples_test.go`, `runtime/metrics_test.go`) and change with it. Also free: `p99` of the turn and tool
histograms (only the `llm` view reads `p99`), about 1,000 bytes more; not counted above because it needs the encoder
to know which series, which the allow list in A can carry.

**C, drop the 15m window (needs a ruling).** Rows 1, 2 and 5 read 5m, 1h and 24h; the 15m window is only row 4's
default. Decision for the coordinator: the generic fleet views have no caller in the repository. Options:
(i) drop the 15m window from the reflection and make a fleet-scope view's default 1h (a request for `window=15m` at
fleet scope answers `req.invalid` naming the windows it has); (ii) move row 4 to the metrics component
(`ReadMetricSeries` reads one metric by name over a window and a step from every node's snapshots, one a minute, six
hours), which also frees the 1h window of everything but `lease.lost`, but that component holds six hours and the
stats at 24h (row 5) stay on the reflection; (iii) keep 15m. I recommend (i) as the cheap one; it needs the owner of
the generic views (`cli`, who owns this row) to say that a fleet view at 15m is not wanted.

**D, every Nth tick, in a field of its own (a design, not a trim).** Everything a reader decodes is a window of 5
minutes or more except the process gauges and the storage gauge, so a figure ten or twenty seconds old is not
visible on any reader (the Nodes page's `Stale` is `3 × ReflectInterval`, which is the non-metric part). Split the
node's entry into two fields of the one hash: the reflection every tick (3,747 bytes: residents, leases, stores,
warnings, books), and the metrics under `<node>:metrics` every 5th (10 s) or 10th (20 s) tick. `ListNodes` still
reads one `HashGetAll`; it joins the two fields by node; a node whose metrics are older than the others' is shown as
now (the `Stale` rule stays on the main field). The saving is the metrics part divided by N: with C and N = 5, the
average tick writes about 6,620 bytes. The TTL is the same ten intervals of the main field; the metrics field needs
at least ten of its own intervals or it expires between writes (the hash's TTL is on the key, not the field, so one
refresh covers both, READ: `HashSet` takes `10 * ReflectInterval` for the key). Risk: a reader that expects metrics
and the reflection to be of the same instant (none does today); the gauges `arbor.node.storage_bytes` would be up to
N ticks late. Not recommended until A to C are in and the number is measured again.

### What I would do

A and B together, now, as one small change with its tests (the allow list; the two tests that read `sum`). That is
18 KB a tick, 32.6 MB a node-hour, and moves no reader. Rule on C separately, and leave D until the number after A
to C is measured on a node that serves real traffic (a reflection with `arbor.tool.*` and several apps in it).

### Left to the coordinator

1. A and B: build as stated (allow list, drop `sum`)? Its owner is `cli` per the row; the encoder is in `telemetry`
   and `runtime` (`backend`'s), so it needs a word on who builds it.
2. C: is a fleet-scope generic view at a 15m window wanted by anyone? If not, option (i).
3. D: wanted at all, and at N = 5 or 10?
4. The probe: kept in the repository under the `measure` tag (`measure_reflection_size_test.go`), as the load test's
   probes are, or deleted when this is read.

## What I did not do

- No reader was run against a real fleet node with traffic; the numbers are one scripted node with three sessions
  and no tool calls. The tool series are read from the code, not measured.
- I did not measure the Redis side (the hash write's cost on the commands' pool, or `ListNodes`' read time per
  node); the bytes are the proxy the row used.
- The metrics component's retention (six hours) was read from `docs/2026-11-10-design-telemetry-read.md:226` and
  `telemetry/fleet/series.go`, not run.

## After A and B (2026-11-21)

Built: the encoder carries only the series some reader decodes, and no histogram's `sum`; C and D are held (the 15m
window and the every-tick write stay).

**The shared set.** `telemetry/reflection.go`: `ReflectedBy(reader)` is one reader's series, by exact name
(`ReaderNodesProcess`, `ReaderNodesLeases`, `ReaderNodeStorage`, `ReaderFleetViews`, `ReaderStats`),
`ReflectedSeries()` their union, and `EncodeMetricSamples` carries exactly that union (`OmittedFromReflection` is its
negation; the old `reflectionOmits` prefix list is gone). The decoders read their names from telemetry's constants,
the same ones the lists are made of: `usecase/read_view.go`'s `m…` constants are now aliases of `telemetry.Metric…`,
`usecase/app_stats.go`'s `mMeter` and `mMeterSteps` likewise, `usecase/env_nodes.go` reads `telemetry.MetricMeterSteps`,
`usecase/list_nodes.go` already read `telemetry.MetricNodeStorage`. No prefix family is a member: the meter's counters
are listed one by one (`telemetry.MetricMeterSteps`, `…CostMicros`, …) so `arbor.meter.unpriced_calls` stays home.

**The guard.** `usecase/reflection_readers_test.go`
(`TestEveryReaderOfTheReflectionAnswersAsItWouldFromTheWholeAccount`) builds a node's whole account (every `Metric…`
name `telemetry/facets.go` declares, the meter's counters, each as a counter, a gauge and a histogram with its sum,
two attribute variants), encodes it twice (carrying everything, and through the encoder) and runs every reader on both
(the four fleet views by every dimension and window, the Nodes page, the nodes listing's storage, the stats by actor
and by model); the answers must be equal. A reader that asks for a name the encoder omits answers differently and
fails. Red shown: with `MetricRuntimeHibernates` taken out of the fleet views' list the test fails (`view runtime by
"node" at 5m`: `hibernates` 285 lost); restored. `telemetry/samples_test.go` checks the encoder against the lists and
that no `#sum` key is written.

**After figures** (the probe, run 2026-11-21 after the change; `refl-measure` output in the scratchpad file
`rc2-measure.txt`):

| | Before (run 2) | After |
|---|---|---|
| The reflection | 40,844 bytes | 21,526 bytes |
| Metrics | 37,085 bytes in 220 entries | 18,959 bytes in 87 entries |
| Everything else | 3,747 bytes | 2,555 bytes (timing of the run; the metrics are the comparable part) |

The metrics match the report's prediction for B (18,947 bytes, 87 entries). The probe's "CUT A" and "CUT B" rows now
equal "as is" (built); its "CUT C" row, 14,353 bytes in 67 entries, is the held cut. Views and fixtures: no served
body changed (`ARBOR_WRITE_FIXTURES=1 go test -run TestWebFixtures .` left the tree clean).
