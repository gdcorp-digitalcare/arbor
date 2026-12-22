# 2026-11-16: a new series, how long the node's calls to its ephemeral store take

A new metric, served by the metrics read (`GET /v1/admin/metrics` lists it) like any other, with no
new route and no new shape: `arbor.ephemeral.call.duration_seconds`, a histogram in seconds (aggregations `p95`, `p50`, `p99`, as
any histogram's).

Its dimension is one new key, `ephemeral.op`, besides `node.id`. The values are the eleven methods of the ephemeral store, in
snake case: `append_stream`, `read_streams`, `stream_info`, `stream_expiry`, `hash_set`, `hash_get`, `hash_get_all`,
`hash_del`, `set`, `get`, `del`. Nothing finer: no key, session or outcome. A blocking read (a tail's wait for an append) is not
in it, so `read_streams` is the non-blocking read alone.

A rising tail of every operation together, while the readers' pool (`arbor.redis.pool.waits`, `.timeouts` by
`redis.pool=readers`) is quiet, means commands wait for a connection or the server is slow; a tail on one operation alone
points at that operation's payload or key. Nothing the console must do changes; a panel for it can list the series by name.

The series is read from the metrics component alone and is **not in a node's reflection** (the flat `metrics` map of the node's
row in the fleet hash carries no `arbor.ephemeral.*` entry): a view that reads a node's reflection will not find it there.
