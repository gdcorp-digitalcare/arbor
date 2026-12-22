# 2026-12-16: the consistency checker (`GET /v1/admin/check`, `POST /v1/admin/check/residue`)

Two new operator routes, one new optional field on the purge answer. Nothing is renamed or removed.

| Route / command | Scope | What it does |
|---|---|---|
| `GET /v1/admin/check?app=&partition=&check=&kind=&limit=&after=` (`arbor admin check run`) | `admin:read` | one call of the sweep: closed and archived sessions' positions, counters and state documents, the modules' orphan rows, stale owed calls |
| `POST /v1/admin/check/residue` (`arbor admin check residue`) | `admin:read` | **reads only** (a POST because an erase's ids do not fit a query): body `{app, partition, sessions[], imported_sessions[], actors[]}`, what an erase or a purge answered it removed, looked for again |
| `DELETE /v1/admin/sessions/{id}` (`arbor admin session purge`) | | new optional field `actors`: the ids whose per-actor ephemeral keys the purge removed; absent when none |

Both check routes answer `{findings, skipped, read, next?}`:

- `findings[]`: `{check, severity, app?, partition?, session?, actor?, what, detail}`. `check` is `orphan`, `residue`, `stale`, `blob`, `position` or `counter`; `severity` is `error` (a defect the node should not leave behind: show it as a failure) or `warn` (a loss its own rules allow, a state document whose put failed: show it quietly). `what` is a short code (`counter.turns`, `outbound.orphan`, `residue.blob`); `detail` is the sentence to show.
- `skipped[]`: `{session?, reason}`, sessions not looked at (`live`, `restarted: head moved`, an archive of another version) and one entry without a session when a part of the check could not run (the per-actor keys of an erase, the owed calls past the budget). A skip is not a finding and is not counted as one.
- `read`: the rows the call read, against its `limit` (default 5000, at most 50000: `req.invalid.params`, field `limit`).
- `next`: the cursor to pass as `after` for the next call; absent when the sweep is done. A cursor the node did not give, or of another version, is `req.invalid.params` with field `after`. The residue route has no cursor.

Errors: `409 conflict.check_running` (retryable) while another check runs on that node: show "a check is running" and let the operator ask again. `503 unavailable.check` on a node without the checker.

The CLI exits 1 when any finding is an `error` (a warning alone is 0), so a script can gate on it. The per-actor keys of an erased partition's sessions are not checked (the erase's answer names no actors, they expire): the residue answer says so in `skipped`.

No old name changed, so there is no table of renames. A console that ignores the new routes and the `actors` field loses nothing it showed before.
