# 2026-12-15: an erase by partition names the imports it purged (`imported_sessions`)

One new optional field, absent when empty. Nothing is renamed or removed.

An import of a partition's archive (a quality replay of a case is one) is a session in no partition, but its rows
are a copy of the partition's ledger. The erase of a partition used to miss it; it now finds each import by the
origin the import recorded and purges it with the partition's own sessions.

| Route | Field | Type | Set when |
|---|---|---|---|
| `POST /v1/admin/apps/{app}/partitions/{key}/erase` (`arbor admin partition erase`) | `imported_sessions` | array of session ids | one or more imports of the partition's archives were purged with it. `sessions` stays the partition's own; the imports are named apart. Absent when none |

What the console must honour:
- An import of the partition that has not ended refuses the erase, as one of the partition's own does
  (`409 conflict.partition_running`, a detail per running session, the import's id among them): terminate it first.
- `traces_kept` and `keys_kept` may now name an import's id too.
- A session row served by a session read has no new field; the origin is on the row the stores keep and in the
  archive (format 22), and the listing filter (`SessionFilter.OriginApp`, `OriginPartition`) is the node's.

## `module_failures`

One more optional field, absent when empty.

| Route | Field | Type | Set when |
|---|---|---|---|
| `POST /v1/admin/apps/{app}/partitions/{key}/erase` | `module_failures` | array of `{session, module, error}` | a module's purge call (`session_purged`) failed for a session the erase purged. The failed call stays owed and the node's sweep makes it again. Absent when none |

What the console must honour: list it beside `traces_kept` and `keys_kept`, with no retry action (the
node's sweep retries each owed call on its own, so say so in a sentence: "these purge calls are owed and the node
retries them"). It is no longer a quiet warning on a success: see `complete` below. A failure to read the owed
calls at all, and a node whose lifecycle does not report them, are one failure with the module `lifecycle`
("the purge-only call is owed, not confirmed"), never an empty list.

## `complete`

One more field, always present (a bool): the answer says whether the erase finished cleanly.

| Route | Field | Type | Set when |
|---|---|---|---|
| `POST /v1/admin/apps/{app}/partitions/{key}/erase` | `complete` | bool | `true` when every purge call to the modules succeeded; `false` when any is in `module_failures`. The status is still 200 and the body is the answer |

What the console must honour: when `complete` is `false`, show the erase as done with calls still owed (an amber
state, not green), list `module_failures`, and say the node retries them itself. `arbor admin partition erase`
prints the same body and exits 6 (unavailable) in that case.

## A refused or failed erase names the schedules it paused

The erase pauses the partition's schedules before it checks anything, so a refusal (`409
conflict.partition_running`, `409 conflict.partition_opening`) or a failure after that leaves them paused. The error
envelope's `details` now carries one entry per paused schedule: `{field: "schedules_paused", code: "paused", value:
<schedule name>, message: "... arbor schedule resume <name> --app <app>"}`. Show them with the refusal.

## Resume answers more

`POST /v1/admin/apps/{app}/schedules/{name}/resume` clears the schedules module's own hold (a partition's erase)
even when `schedule.<name>.paused` is set in the overrides. The answer (the schedule as listed) gains two optional
fields: `module_hold_cleared` (true when it lifted the hold) and `still_paused_by` (`"overrides"` when the
overrides still pause the schedule: only a change there resumes it). A resume with nothing held and the overrides
deciding is still `409 conflict.schedule_overridden`.

## A case's `origin` gains `app`, and a case cut from a copy carries its first origin

`GET …/quality/cases` and the case bodies: `origin` is `{prefix, session, at, app?, partition?}`. For a case cut from
a session, `app` and `partition` are where that session's ledger first came from: the session's own, or the origin
of the import or restored archive it is (a replay of a case, an archive imported into another app). `app` is absent
for a fresh start, whose `partition` is only where its replays open and which holds none of that partition's
content: a partition's erase leaves it alone. A client never sets `origin.app` (`req.invalid`, field
`origin.app`), as it never set `origin.partition` for a session's case. A probe's inline case carries the same.
The partition's erase now removes the cases (and probes) that hold its content in whichever app they live.
