# The telemetry read side: traces and metric series (2026-11-10, H3; H4 the purge's erase and content)

**Design · built · written by the owner with Claude sessions.**

OpenTelemetry standardizes how a node writes its telemetry, and the node already
exports over OTLP beside an in-memory store it queries. The read is Arbor's own: the
diagnostics views, `arbor trace`, a session's logs and the console's node page all ask
the node something about what it recorded. Until this wave each of them read the
in-memory store of the node that answered, so a turn another node ran was invisible
there, and a series over time existed only as the views' hand-made sparklines of one
node.

The owner's decisions (2026-11-10): the trace read is an abstraction with an
implementation per use case, in memory for one node and on Redis for a fleet (a cache
of traces and spans for a period, shared by every node; a search backend is a poor
read store for traces), with composites later (Redis in front of Elastic). Metrics are
a general component: a series for whatever is stored, by its id, filtered by
dimensions; the nodes page's process series is its first consumer, not its definition.

Both live in `telemetry` (the interfaces, the shared reading, the in-memory
implementations) and `telemetry/fleet` (the fleet's, on `domain.EphemeralStore`), with
their contract suites in `telemetry/telemetrytest`. `telemetry` still imports nothing
of ours; `telemetry/fleet` imports `domain` and `telemetry`; the suites import
`telemetry` (`internal/boundaries`).

## 1. Where the fleet's store lives

The fleet's implementations are written against `domain.EphemeralStore` (its streams,
hashes and TTLs), not against a Redis client. On a fleet node that store is
`store/redis`, so every key lands under its hash tag (`arbor:{<tag>}:<name>`), cluster
mode included; in the unit suite the memory ephemeral store runs the same code, with
its failure modes (`Unavailable`, `FailNext`) for the fault scenarios; the integration
build runs the same suites on miniredis. No store interface grew for this: the kernel's
eight are untouched, and the ephemeral store's methods are the ones it had.

## 2. The trace read

```go
type TraceReader interface {
	TraceSpans(ctx context.Context, q TraceQuery) ([]Span, error)   // by trace, session or agent
	TraceLogs(ctx context.Context, q TraceQuery) ([]Log, error)
	SessionLogs(ctx context.Context, q SessionLogQuery) ([]SessionLog, error)
}
type TraceWriter interface {
	WriteSpans(ctx context.Context, spans []Span) error
	WriteLogs(ctx context.Context, logs []Log) error
}
```

The methods are what the callers ask, no more: `GET /v1/admin/traces` (and `arbor trace
session|agent|id`) reads spans and records by a trace, a session or an agent
(`TraceQuery{TraceID, SessionID, AgentID}`, every field set must match); view/diagnostics
reads a session's spans for its turns and a trace's spans for the turn view; the session
logs read (`GET /v1/apps/{app}/sessions/{id}/logs`, the diagnostics view's lines) pages one
session's records by cursor. The cursor is the reader's own wire form, opaque to the
caller (the memory store's bare sequence number, the fleet's stream id `<ms>-<n>`);
`domain.LogQuery.After` was already opaque.

**What an implementation guarantees** (`telemetrytest.RunTraces`, run against every one):

- a span or a record that carries a `session.id` or an `agent.id` facet, once written,
  is read by its trace, its session and its agent with every attribute as written,
  until the store's retention or bound drops it;
- spans come oldest first by start, then span id; records in arrival order; a session's
  records page forward without loss or repeat, and a record stamped earlier but written
  later still reads after the cursor of one already read;
- a store that is down fails every read and write and keeps nothing written while down;
  what it held before is there after; one failing call fails that call alone;
- it never answers more than the span carried: no attribute is added, and a store keeps
  no payload the in-memory store would not (no PII beyond what spans carry now); a shared
  store may keep less (the fleet's drops a model call's content, below);
- an erase by session (`TraceWriter.EraseSession`, the purge's) leaves nothing of the
  session readable by its trace, its session or any agent of it, those named and those on
  its own spans and records; another session's stay; a session never held is no error; a
  store that is down fails the erase and keeps what it held.

A store may keep more than the guarantee: the in-memory store keeps a node's spans of no
session too.

**The in-memory store** (`telemetry.Store`) is the existing store behind the interface,
bounded by count (10,000 spans and 10,000 records a node). Its `Down` and `FailNext`
model the failure modes for the suite.

**The fleet's store** (`fleet.Traces`) is written by the node that recorded the spans:
`Telemetry.ExportTraces` registers a batch processor for spans and one for records
beside the in-memory store and the OTLP exporter (the exporter is as it was), so a span
reaches the shared store about `TraceExportBatch` (one second) after it ends, off the
span's end. It keeps a span or a record with a `session.id` or an `agent.id`; a span of
neither (a health probe's request, a node's sweep) stays in the node's own memory. It
keeps a span's structure, not a model call's content (§2.2). The keys:

| Key | Holds | Bound |
|---|---|---|
| `{trace:<trace_id>}:entries` | the trace's spans and records, as JSON entries | `MaxTraceEntries` 2,000 (the oldest go) |
| `{<session>}:telemetry:traces` | the session's trace ids, once per batch | `MaxIndexEntries` 1,000 |
| `{<session>}:telemetry:logs` | the session's records in arrival order (the cursor is the entry's id) | `MaxLogEntries` 5,000 |
| `{agent:<agent>}:traces`, `{agent:<agent>}:logs` | the same for an agent | as above |

A trace has a slot of its own and a session's index and logs sit in the session's slot
beside its streams, so a session's spans are one read of its index and one read per
trace it names, never a multi-key read across slots. Every key expires
`--trace-retention` (default 24 h) after its last write.

**The root's choice** (`telemetry_read.go`): `--trace-store memory|redis` (env
`ARBOR_TRACE_STORE`); empty is redis where the ephemeral store is Redis and memory
otherwise. `redis` on another ephemeral store runs the fleet's code on it (what a test or
a single process does). Every reader goes through `App.Traces`: the admin traces route,
view/diagnostics and its turn view, and the session logs read (`SessionLogs`, the
`domain.LogReader` over it). A test with two nodes on one miniredis
(`telemetry_read_test.go`) proves a turn node A ran reads from node B, in the store, the
diagnostics view and the turn's trace view.

### 2.1 The purge's erase (H4, 2026-11-10)

`telemetry.TraceWriter` gained `EraseSession(ctx, session, agents)`. The in-memory store
drops every span and record whose `session.id` is the session or whose `agent.id` is one
of its agents (those named, and those found on the session's own entries). The fleet's
reads the session's index, its records and each trace the index names (for the agents on
them, beside those named) and each agent's index (for its traces), then deletes every
trace found whole (a trace is one turn of one session), each agent's index and records,
the session's records and, last, its index, so an erase a failure stopped part way is
finished by the next one.

`usecase.PurgeSession.Traces` calls it after the kernel's rows are gone and the owed
module calls are made, with the session's agents (the kernel's, or an archived session's
archive file's). The root hands it the node's in-memory store and, on a fleet node, the
fleet's store too (`traceErasers`). The purge has no owed-work path for telemetry: the
kernel's owed lifecycle calls are module rows written in the delete's transaction, and
the trace store is no module, so a failure fails nothing. It is reported in the purge's
answer (`traces_erased: false`, `traces_error`, saying to purge again), and a second
purge, which finds no session, erases them again (as it removes blobs again). An erase by
partition reaches it through the same purge and names the sessions whose traces stayed
(`traces_kept`); an erase by participant purges no session and erases no trace.

Telemetry of the session still arrives after the erase: a turn logs "turn final" and ends
its span after the commit the purge saw, a batch waits up to `TraceExportBatch` to be
written, and one node cannot flush another's. So the erase first leaves an erased mark
(before it deletes anything; a mark that cannot be written fails the erase) and a trace
store drops every span and record of a marked session that is written to it. The mark's
life, `telemetry.EraseMarkLife`, is stated from its terms (the batch wait, the export's
timeout and a generous allowance for a turn's end, which no code bounds, times a margin),
not measured; after it the session id is written again. The memory store keeps the marks
by the node's clock (`Store.SetClock`); the fleet's keeps each in a key of its own in the
session's slot (`fleet.ErasedKey(session)`, one field holding the mark's end), set by one
`HashSet` that gives the key `EraseMarkLife` to live, so the store's expiry removes it and
nothing prunes. A write reads one `HashGet` per distinct session in its batch and none for a
batch that names no session; a mark found past its end is deleted (one `HashDel`, best
effort). Not one shared hash: every node would read one slot, and the mark of a session nobody
writes to again would never lapse out of it.

### 2.2 Exchange content stays out of the fleet's store (H4, 2026-11-10)

With `--exchanges-otel content` a model call's span carries the instructions and the
input and output messages (`gen_ai.system_instructions`, `gen_ai.input.messages`,
`gen_ai.output.messages`, `langfuse.observation.input|output`), a retraction's event
its withdrawn text (`llm.retracted_text`) and a cut one `llm.content_truncated`. Those
are `telemetry.ContentAttributes()`, one list: a test renders a call in both modes and
fails when content mode stamps an attribute not on it. The fleet's store drops them at
its write (spans and records alike; a span's events are not stored by either store)
unless `--trace-store-content` (`Config.TraceStoreContent`, env
`ARBOR_TRACE_STORE_CONTENT=1`, default false). The data rules keep personal data out of
shared telemetry, and that store is read by every node for its retention. The OTLP
exporter and the node's own in-memory store keep the content as before, so a single node
behaves as it did.

**A second implementation** (Elastic, a vendor's trace API) implements the three reads
and passes `RunTraces`, its faults included. **A composite** (the shared store in front
of a slower backend) is a `TraceReader` over two: it reads the cache and, for a trace the
cache no longer holds, the backend, and it must keep the guarantees as one store (a
span answered once, never from both; the cursor of a session's records stays one
reader's, so a composite pages from one of them, not across). Its write side is the
node's exporter as today: the cache is written by `ExportTraces`, the backend by OTLP.
None is built.

## 3. The metrics component

```go
type SeriesReader interface {
	MetricNames(ctx context.Context) ([]MetricInfo, error)
	MetricSeries(ctx context.Context, q SeriesQuery) (SeriesResult, error)
}
type SeriesWriter interface {
	RecordSeries(ctx context.Context, at time.Time, latest []MetricSeries) error
}
```

A series is read by the metric's name (the ids `telemetry` names, `arbor.meter.<counter>`,
the modules' instruments: whatever the store holds), over a window back from now in
steps, filtered by equality on any subset of its dimensions. A metric's dimensions are
the attribute keys its series carry, `node.id` always among them (a series that names no
node reads as the node that recorded it); a filter on any other key is
`req.invalid`. `session.partition`, which the brief named, is no metric's dimension: a
partition is a tenant key and no instrument stamps it (`docs/model.md` §7 "a partition
value is never a facet"), so the component refuses it as it refuses any unknown key.

**Each step** is the samples in `(end - step, end]`, the ends aligned to the step (a
point's time is its step's end, in Unix seconds; the step now falls in has no point until
a sample lands in it), aggregated as the kind says: a counter's increase over the step
(`sum`) or that over the step's seconds (`rate`, the default), read against the last
sample before the step; a gauge's `last` sample in the step (the default) or the `mean`
of them; a histogram's `p95` (the default), `p50` or `p99` from the increase of its
buckets over the step (`MetricSample.Quantile`). A step with nothing to read has no
point: no sample, a counter with no sample before it (unless the series begins there:
OpenTelemetry makes a series at its first measurement, so a series' first sample is its
increase when nothing of it was dropped, `MetricSeries.Fresh`), a histogram with no
observation. A negative increase is a reset and reads as the new value. At most 1,440
steps (`MaxSeriesPoints`). The reading is one function every implementation shares,
`telemetry.ReadSeries`, over the raw cumulative series each one hands it.

**What an implementation guarantees** (`telemetrytest.RunSeries`): the listing names every
metric the store holds a series of with its kind, unit and dimensions; the reads above,
step by step; an unknown name is `ErrUnknownMetric` (`not_found.metric`), an unknown
dimension `ErrUnknownDimension`, an aggregation the kind does not admit or a step out of
range `ErrSeriesQuery` (both `req.invalid`); a store that is down fails both reads, one
failing call that call alone. The suite samples a minute apart, the coarsest resolution
an implementation may keep.

**The in-memory component** (`telemetry.MemorySeries`) is the node's `MetricStore`, the
ring of points per series the reflect tick samples into (24 h, 8,640 points, 10 s apart).

**The fleet's** (`fleet.Series`) is what the nodes already reflect, kept long enough for
a series: after every sample (`Metrics.OnSample`) a node appends a snapshot of its
series' cumulative values to `{fleet}:metrics:<node>`, at most one per
`SeriesResolution` (a minute: the first sample in a minute is kept, the rest coalesce
into it), and stamps `{fleet}:metric-nodes` with the time; any node reads every node
stamped within the retention. **The cost**: `MaxSeriesEntries` (360) snapshots a node,
six hours at a minute; a snapshot is about the node's series count times 150 bytes, so a
node with 200 series keeps about 30 KB a snapshot and 10 MB in all. A longer window reads
what is kept; the in-memory component on each node still holds its own day.

**The root's choice**: the fleet's where the ephemeral store is Redis, the node's own
otherwise (no flag: the metrics read follows the ephemeral store, as the trace read does
by default).

**The route**: `GET /v1/admin/metrics/series?name=&window=&step=&agg=&<dimension>=…`
(`metrics.series`, operators with `admin:read`; window and step are Go durations, default
an hour in sixty steps; every other parameter is a dimension, one value each), answering
`{as_of, name, kind, unit, agg, step_seconds, dimensions, series: [{dimensions, points:
[[t, v]]}]}`. `agg` is beside the brief's fields: the aggregation the answer applied.

**Where the brief and the code disagreed** (the code won):

- `GET /v1/admin/metrics` already answered `{metrics}`, this node's instruments now, which
  `arbor soak --load` reads. It keeps that body and gains `names: [{name, kind, unit,
  dimensions}]`, the component's listing, rather than being replaced by it.
- The CLI verb is `arbor metrics series <metric>` (and `arbor metrics list`), not `arbor
  stats series`: `arbor stats` alone is a read of its own, and the CLI's rule is that a
  group alone prints its help (`TestAGroupRefusesAnUnknownSubcommand`), so a subcommand
  under it would change what `arbor stats` does.

**What did not move onto the component**: the admin views' sparklines
(`usecase.ReadView.series`: a sum of every matching series at each sample time, a rate
between consecutive samples), the nodes page's numbers (the reflections' five-minute and
one-hour windows), the stats and the spend. Each would answer a different body on the
component (points at step ends rather than at samples, steps rather than windows), and
the brief moves a read only where its body stays.

## 4. The nodes page

`views/nodes` gains `nodes[].process.series` (`usecase.NodeProcessSeries`): over the
view's fixed `NodeSeriesWindow` (an hour) at `NodeSeriesStep` (a minute), `cpu` (cores,
the rate of `arbor.process.cpu.seconds`), `rss_bytes`, `max_rss_bytes`, `heap_bytes`,
`goroutines` and `storage_bytes` by `storage.kind`, with `window_seconds` and
`step_seconds`. One read a metric for the whole fleet, split by `node.id`; a metric no
node recorded (the resident set off Linux) reads as no points; absent when the node
reads no component.

## 5. Left out

- A trace of no session or agent (an HTTP request alone) is not shared: on a fleet node
  `arbor trace id <trace>` of one reads nothing. The reader does not union the node's
  own memory with the fleet's; that is a composite's.
- The fleet's writes are one ephemeral-store call per entry (on Redis an `XADD` and a
  `PEXPIRE`): a turn of fifty spans and its log lines is a few hundred calls a second,
  off the turn's path. A pipeline per batch would cut them; it is not built.
- Spans of the stores' calls and of the claim, as `docs/model.md` §7 lists.
- Grouping or summing across series (`by=`): the component answers one series per
  attribute set; the views that sum keep their own reading.
- A composite trace reader and a trace backend other than the two here.
