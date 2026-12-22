# 2026-11-14: a closed session's outcome is on its row; `view/sessions` splits closed and archived by outcome (`closed_by`, `archived_by`, console ask A7; `domain/session.go`, `usecase/app_sessions.go`, `usecase/app_sessions_opened.go`)

A session's outcome is written once, by the write that closes it, on the session's own row (`domain.Session.Outcome`,
computed at the close from the entry actor's last step: the outcome event a hook staged, else the one the close
derives from the end reason). The sessions views read it off the row and no longer read a closed session's ledger for
it. A session not closed has none, and the outcome keeps its value when the session is archived.

**A node with an existing database needs it deleted**: the session table gained a column (`outcome`) and the archive
file format is 20 (the session row carries the outcome); no old database is migrated and no old archive is read.

## Served shapes

- `GET /v1/admin/apps/{app}/view/sessions` carries `closed_by` and `archived_by` at the top level, beside `counts`, and
  on every bucket of `opened`, beside the bucket's `counts`. Each has five keys, always present, zeros included:
  `succeeded`, `failed`, `cancelled`, `closed` (a session the sweeper ended because it went quiet or ran out its
  lifetime) and `none` (an ended session with no outcome, which the `outcome` filter never matches).

  ```json
  "closed_by":   {"succeeded": 3, "failed": 1, "cancelled": 0, "closed": 1, "none": 0},
  "archived_by": {"succeeded": 0, "failed": 0, "cancelled": 1, "closed": 0, "none": 0},
  "opened": {"buckets": [
    {"at": "2026-11-12T10:00:00Z",
     "counts": {"running": 0, "idle": 2, "waiting": 0, "parked": 0, "closed": 5, "archived": 0},
     "closed_by": {"succeeded": 3, "failed": 1, "cancelled": 0, "closed": 1, "none": 0},
     "archived_by": {"succeeded": 0, "failed": 0, "cancelled": 0, "closed": 0, "none": 0}}
  ]}
  ```

  The five of `closed_by` sum to `counts.closed`, in every bucket and at the top level; the five of `archived_by` to
  `counts.archived`. With `older` 0 each outcome's buckets sum to its top-level number (`older` stays one number,
  unsplit). `counts` is unchanged. The `outcome` filter narrows the split as it narrows the counts: with
  `outcome=failed` only `failed` is non-zero. This completes A7's nine states: the six chips of `counts`, with the
  closed sessions' outcomes in `closed_by`; the strip can colour the closed part of a bar from it.
- The outcome a row (`view/sessions` rows' `outcome`) and `GET /v1/apps/{app}/sessions/{id}`'s `outcome` serve is the
  same value as before, `{status, end_reason, summary?, artifacts?}`, now read from the row. The session's own row
  JSON (`GET /v1/sessions/{id}`'s `session`) gains no field: the outcome is served where it always was.

The fixture that holds it: `testdata/views/view.sessions.operator.json` (`ARBOR_WRITE_FIXTURES=1 go test -run
WebFixtures`), whose `closed_by` and `archived_by` the console's mapper tests may read.
