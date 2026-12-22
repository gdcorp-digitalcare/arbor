# 2026-12-16: a purge names each module's outcome (`modules`)

Two new optional fields on the purge answer (`modules`, and `kept` inside it) and one on a quality grade (`partition`), each absent when empty. Nothing is renamed or removed.

A purge now owes every module that keeps data for a purged session (the quality module's grades, for one) a call of
its own, `session_purged`, whether or not the session's app declared the module (a session graded on demand never
did). The call is made right after the purge and again by the node's sweep until it succeeds. `session_deleted`
still fires at an archive and at a purge; `session_purged` is the purge-only call.

| Route | Field | Type | Set when |
|---|---|---|---|
| `DELETE /v1/admin/sessions/{id}` (`arbor admin session purge`) | `modules` | array of `{module, ok, error?, kept?}` | one or more modules took the purge-only call. `ok` is false with `error` set when a module failed: the call stays owed and is made again by the sweep. Absent when no module implements it, or when the session was already gone |
| same | `modules[].kept` | `{what, count, ids, remove}` | the module keeps deliberate copies of the purged session's content past the purge: today the quality module's cases cut from the session (each holding a copy of a prefix of it), `ids` their case ids, `remove` how each is removed (delete the case, or erase its partition). Absent when it keeps none |
| quality grades (every route serving a grade) | `partition` | string, optional | the partition of the session graded, as it stood when graded; absent for an app with no partition and for a replay's grade. Added to `QualityGrade` in `web/src/infra/quality.ts` as a one-line gate fix (conductor's OK, 2026-12-16) |

What the console must honour:
- A failed entry is a warning on a purge that succeeded (`purged: true`); the node retries it, so there is no "purge
  again" action for it. Show the module name and the error text as they are.
- A `kept` entry is not a failure: the purge did what it does. Show it as a note that copies of the session's content
  remain (the count, and the case ids linking to their cases), with its `remove` text.
- A console that ignores the fields loses nothing it showed before.
