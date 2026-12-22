# 2026-12-13: the shared trace store keeps less of a healthy turn

The fleet's trace store (the ephemeral store's traces, `--trace-store redis`, what every node reads a session's
trace from) no longer keeps every span (docs/bugs.md K-84). The node's own in-memory store and the OTLP exporter
are unchanged and keep everything. On a node with `--trace-store memory` the console sees no difference.

| What | Before | Now, in the shared trace read |
|---|---|---|
| an HTTP request's span, `arbor.http.<route>` | every request a session's caller made, each a trace of its own | kept when the node failed (status 500 or more, whoever asked) and when it refused a caller whose credential was verified (400 to 499), so the `traceId` of an error envelope still resolves; a 4xx to a caller with no verified credential is never kept |
| a turn's `arbor.ephemeral.call` and `arbor.store.query` spans | every call (about 15 and 8 a turn) | kept only when it failed or ran 10 ms or more (`telemetry.LeafCallThreshold`) |
| the parent of calls left out (usually `arbor.turn.step`) | | carries `arbor.trace.dropped.ephemeral_calls` and `arbor.trace.dropped.ephemeral_ms`, `arbor.trace.dropped.store_queries` and `arbor.trace.dropped.store_ms` (counts and summed milliseconds, as strings like every attribute) |
| every HTTP span | `identity.subject` | also `identity.authenticated` (`"true"` or `"false"`) |
| the retention | 24 h | 6 h (`--trace-retention`) |

`--trace-store-detail` (`ARBOR_TRACE_STORE_DETAIL`) on a node turns the filter off and keeps every span as before.

What the console must honour:
- A healthy turn's trace has fewer spans. Where the console showed store and Redis calls under a step, it shows the
  step's dropped counts and time instead, e.g. "15 ephemeral calls, 8 queries, 31 ms". It never shows them as
  missing data or an error.
- A session's trace list no longer has an entry per read or post the client made. A session with no turn yet may
  have no traces at all.
- A trace a span names as its parent may be absent when that parent was a healthy HTTP request. The turn's trace is
  linked to its request and stays: the link's target may now be missing.
