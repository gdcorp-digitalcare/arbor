# 2026-12-14: a single node's trace read is kept by session

On a node whose traces are in memory (`--trace-store memory`, every single-node SQLite deployment) the trace read no
longer keeps the newest 10,000 spans for the whole node. Nothing on the wire changes: the same routes, the same shapes.
What a read returns changes.

| What | Before | Now |
|---|---|---|
| a session's spans and records | whatever of the node's newest 10,000 spans and 10,000 records were its own: a busy neighbour could leave a session none of its turns | its newest 2,000 spans and 1,000 records, 120 to 220 turns, whole traces: the oldest trace goes first, never half a turn |
| the node | 10,000 spans, 10,000 records | 50,000 spans and 25,000 records of sessions; past that the session written longest ago loses its oldest trace first |
| spans of no session (HTTP request spans, boot, the node's services) | in the same 10,000 | their own bucket, 5,000 spans and 2,500 records |
| a session nobody writes to | kept until pushed out | kept until the node's ceiling needs the room (the least recently written session goes first); `--trace-retention` is the fleet store's age and does not apply |

What the console must honour: a session's trace list on a memory node may begin after the session's first turn (the
oldest traces are gone), and a session whose traces were pushed out by busier ones may have none. Show
that as "older traces are not kept", never as an error. The memory the node holds for this is at most about 120 MB without prompt content (a count of 50,000 spans, not a byte ceiling: with `--exchanges-otel content` it can be far more).
