# ST-21a: the in-node consistency checker

Type: design. Status: approved with rulings, building (2026-12-16). The "Rulings (2026-12-16)" section below overrides the text where they differ.


Worktree st21a, branch st21a-checker at 2730aed8. Design only; nothing was built or run.

## Flags for conductor (read first)

1. **No new method on a kernel interface is needed.** Every kernel read of checks 1 to 6 exists:
   `Ledger.SessionSnapshot` (domain/snapshot.go:87, the SnapshotReader interface), `Sessions.FindSessions`
   (domain/coordination.go:412), `Sessions.OwedLifecycleCalls` (:480), `ListPartitions`, `ListAgents`, the blob
   store's `List`/`Stat` (domain/artifact.go:37-50), and `Archives.Read` (usecase/archive_session.go:281).
   One *optional* new read would make the stale-owed check cheaper: nothing here requires it (see c.3).
2. **(Ruled: (a), `Actors` on the purge's answer only; see Rulings.) The spec's "keys the answer returned" is not enough for residue of per-actor ephemeral keys.** The answers carry
   only counts (`PurgeSessionResult{Purged, Blobs int, Keys int, ...}`, usecase/purge_session.go:106) and session ids
   (`ErasePartitionResult.Sessions, ImportedSessions`, usecase/erase_partition.go:116). Per-actor keys
   (`domain.SessionKeys(session, actorIDs)`, domain/ephemeral.go:36) need actor ids, which are gone once the rows are
   purged. Ruling needed: either (a) add `Actors []string` to `PurgeSessionResult` (a result-shape change in usecase,
   not the kernel; I recommend it, `u.actors` at purge_session.go:277 already has them), or (b) residue checks only the
   session-level keys (`EventStreamKey(session)`), kernel rows, blobs and module rows. I assume (a) below.
3. **Spec issue, counters:** a counter fold per actor needs the actor's whole history, which may exceed the row
   budget. Recommend a cursor that carries running accumulators (e below). It is sound only because the default scope
   is closed and archived sessions, which are immutable; a head that moved restarts the session.
4. **Orphan check needs a kernel-side "does this session exist" and the module cannot ask the kernel** (a module
   imports domain and module only). Resolved with no new method: the module face hands the module a `CheckHost`
   (c.1) whose `SessionExists` is `GetSession` underneath.

## a. Reads per check

| # | check | reads (existing) |
|---|---|---|
| 1 | orphans | the module's own store (its pages of distinct session / partition / app); kernel side `GetSession` (coordination.go:~391 `GetSession`), `ListPartitions(app)` (usecase/list_partitions.go:41), catalog app lookup. All via `CheckHost`. |
| 2 | residue | per session id from the answer: `GetSession` must be `not_found`; `SessionSnapshot` of it is absent; `Artifacts.List(session)` empty (domain/artifact.go:44, a per-session home); `Ephemeral.Get`/`StreamInfo` of `SessionKeys(session, actors)` (domain/ephemeral.go:130-155, known keys only, no scan); `OwedLifecycleCalls(session, 0)` has no row but the purge-only call; each module's own residue through the face (c.2); the secret plane `ScopeErased` (domain/cipher.go:247) is checked through `secrets.Chain` for an existing scope key; traces through `TraceReader` by session. |
| 3 | stale owed | `OwedLifecycleCalls(ctx, "", limit)` (:480). **Gap:** `LifecycleCall` has `AttemptedAt` (session_lifecycle.go:75) but no creation time, so "older than a bound" can only mean `AttemptedAt` older than the bound, or never attempted and its session closed/archived/purged long ago (`Session.ClosedAt`, `Archive.At`). Stale = `AttemptedAt != nil` and older than bound (a failing call), or never attempted and the node's own sweep (modules.go:488, batch `lifecycleBatch`) has had its turn. Needs no kernel change: use `domain.OwedOrder` and cap at the budget. If the owner wants true age, a `created_at` column on lifecycle_call is a kernel schema change; do not ask for it in ST-21a. |
| 4 | blobs exist | `SessionSnapshot{Ledger, Steps}` rows name blobs (state `domain.StateRef(sha)` = `art_<sha>`, domain/step.go:142-156; outbox payload and message artifact refs); then `Artifacts.Stat(session, ref)` per ref (batch by distinct ref). Archived: `Archives.Read` then `Stat` of its refs and of `Session.Archive.Ref`. |
| 5 | positions exist | same snapshot: every referenced position (`ForkedFrom.At`, binding positions, outbox `pos`, a step's consumed messages, `ClosedPos`, `LastSessionStep`, `SpawnedSessionStep`, domain/agent.go:78-88) is a row in `Entries`/`Steps` of the same snapshot. Pure in-memory over rows already read. |
| 6 | counters = counts | per `Agent`: `TurnCount`, `FailedTurns`, `LedgerHead`, `Meter` vs the fold of its step rows; `Session.Head` vs `SessionSnapshot.Head` (snapshot.go:98-110, "the highest position any row holds"). Same snapshot. |

**New method on a kernel interface: none.** `SessionSnapshot` already takes many ids and a page of ledger
(`AfterPos`, `Limit`), so the checker pages by position.

## b. Snapshots

Yes, already provided, by the code the checker must reuse and not re-implement:
- Postgres: `SessionSnapshot` opens `BeginTx{IsoLevel: RepeatableRead, AccessMode: ReadOnly}`, store/postgres/coordination.go:1654 (the doc comment at :1645-1648 states it; `LedgerSince` does the same at :1494).
- SQLite: `s.run(ctx, "SessionSnapshot", func(t *tx) error {...})`, store/sqlite/coordination.go:2482, one read transaction under the store's lock; `BetweenSnapshotReads` is the existing hook that proves the isolation in both stores' tests.
- Memory: store/memory/coordination.go:3051 (under its mutex).
- Routed store: forwards to the session's handle (store/routed/routed.go:247 pattern), so one snapshot stays on one placement.

What a snapshot does **not** cover: the blob store, the ephemeral store and a module's tables are separate reads at other
instants. That is why closed and archived sessions are the default (nothing writes them) and why a finding about a blob is
re-read once before it is reported (a retry, not a transaction). No smaller or more honest way exists; do not invent a
cross-store transaction.

## c. The module face

### c.1 Signature (module/module.go, beside PartitionQuiescer at :398)

```go
// SessionChecker is a module that checks the rows it keeps for sessions, partitions and apps
// against the kernel. It reads and reports; it changes nothing. A pass is bounded by Budget rows
// and resumes at the cursor it hands back.
type SessionChecker interface {
	CheckRows(ctx context.Context, h CheckHost, q CheckQuery) (CheckPage, error)
}

// CheckQuery: What is one of the checks a module can run ("orphans", "residue", "stale").
type CheckQuery struct {
	What    string
	After   string       // the module's own opaque cursor, "" to start
	Budget  int          // rows it may read, > 0
	Residue *CheckResidue // set when What == "residue": the answers' ids
	Now     time.Time    // the node's clock, for a bound
}
type CheckResidue struct{ App, Partition string; Sessions, Actors, Participants []string }

// CheckHost is the kernel facts a module may ask, read only (the root builds it over the stores).
type CheckHost interface {
	SessionExists(ctx context.Context, id string) (bool, error)  // GetSession, not_found = false
	PartitionExists(ctx context.Context, app, partition string) (bool, error) // ListPartitions
	AppExists(ctx context.Context, app string) (bool, error)      // catalog
}

type CheckPage struct {
	Findings []domain.CheckFinding
	Next     string // "" when the module is done
	Read     int    // rows read, for the budget
}
```
The finding type is domain's (g). `module` imports only `domain`, so the face stays inside the import rules; no module imports another.

### c.2 Who implements it in ST-21a

| module | tables | orphan read | residue read |
|---|---|---|---|
| quality | quality_case, _grade, _match, _follow, _run, _replay (module/quality/store/sqlite/schema.sql) | `quality_grade (app, session)` idx :117, `quality_match (app, session)` :162, `quality_follow (app, partition)` :140, `quality_case (origin_app, origin_partition)` :30 (partial) | cases hold copies by design: reuse `KeptAfterPurge` (module/module.go:343, quality/erase.go:350); a case named in `PurgedKept.IDs` is expected, others are findings |
| schedules | schedules_run, schedules_firing | `schedules_firing (session)` :42, `schedules_run (last_session)` :43 | same two indexes |
| connections | connections_state, _status, _wait | `connections_state (session)` :25; `connections_wait` has `(app, holder, holder_key, name)` only | status rows by `(app, holder)` for an erased participant |
| coding | coding_workspace, _approval, _wait | `coding_workspace (session, opened_at, actor)` :33, `coding_wait (session)` :65 | an open workspace row or an orphan tree under `--coding-home` of a purged session |
| memory | memory_note, _revision, _call | `memory_note (app, session_id)` :24 | notes at a partition scope (`DeletePartition`) |
| artifacts | artifacts_version | scope index `(app, scope)` :35; the session scope is by that | partition instances left after `DeletePartition` |
| outbound | outbound_cursor, outbound_attempt | `outbound_attempt (session_id, id)` :49; cursor keyed by (session, ingress) | cursors and attempts of a purged session |

Memory and artifacts also check the *partition* and *app* axis (a partition note whose partition has no sessions and no
declaration is only an orphan when the partition is erased; ask `PartitionExists` and report `warn` when partitions are
never listed as erased, `error` only for residue after an erase).

### c.3 Indexes that need adding (each plan-tested on SQLite and Postgres)
An orphan sweep reads *distinct* session ids, a cursor read of the form `SELECT DISTINCT session ... WHERE session > $after ORDER BY session LIMIT $n`. Tables with a leading-`session` index serve it. These need one:
- `quality_grade`, `quality_match`: the existing indexes lead with `app`; the sweep per app is `(app, session)`, served (no new index).
- `connections_wait`: no session column; orphan by `(app, holder)` needs a sweep of the table by primary key. At wait-table size (held calls, short-lived) a bounded scan under the budget is acceptable; do not add an index.
- `memory_note`: `(app, session_id)` serves a per-app sweep. Partition orphans: no partition index; flagged `needs index` only if the table grows past the plan test's bound.
- `artifacts_version (app, scope)` serves.
So: **no new index is required for ST-21a**, with `connections_wait` a documented bounded scan. Each module adds one plan test that names its statement and asserts an index scan (Postgres EXPLAIN, SQLite `EXPLAIN QUERY PLAN`), following the plan tests in store/postgres/plans.

## d. Residue and the route

**Keys the answers return, concretely.**
- `PurgeSessionResult` (purge_session.go:106): `Purged bool, Blobs int, Keys int, TracesErased, TracesError, KeysError, Modules []ModuleOutcome`. Names nothing but counts and `Modules[].Kept` (`PurgedKept{What, Count, IDs, Remove}`, resource_module.go:250). The session id is the *request's*, not the answer's. This is the gap in flag 2.
- `ErasePartitionResult` (erase_partition.go:116): `App, Partition, Sessions, ImportedSessions, Blobs, Secrets *ScopeErased{Scope, Secrets, KeyDestroyed}, TracesKept, KeysKept, SchedulesPaused, SchedulesAlreadyPaused, ModuleFailures, Complete`.
- So the check's input is `{app, partition?, sessions[], imported_sessions[], actors?, scopes[]}`. Everything the checker uses is an id the caller already holds; nothing is stored node side (no tombstone).

**Route shape.** Two routes:
- `GET /v1/admin/check?app=&partition=&check=orphans,stale,blobs,positions,counters&limit=&after=&kind=closed|archived` (no `all`): the general sweep, a read, query params only.
- `POST /v1/admin/check/residue`: body `{app, partition, sessions[], imported_sessions[], actors[], scopes[]}`, answer the same page shape. It is a POST because the id list is unbounded and a GET body is wrong, but it **reads only**; the route table marks it `operators(domain.ScopeAdminRead)` with a comment saying so (the route-table test that ties POST to a write scope needs a check: if `TestRoutesWriteScopes` or its like refuses a POST on a read scope, add this route to its documented exceptions list, as the quality `eval matches` POST at cli/agent_surface_test.go:46 already is a read POST). **Recommend this.** A `residue=` query on GET would cap at URL length.
Both answer `{findings, skipped, read, next, truncated}`.

## e. Pagination

- **Order:** apps (sorted), then sessions via `FindSessions` (newest first, `Status: SessionStatusAll`, `After *SessionCursor`, `Limit`, domain/session.go:218-286), then per session the checks, then the module pass. A session is never split between calls unless it alone exceeds the budget.
- **Cursor:** opaque base64url of JSON `{v:1, app, phase, session, actor, pos, mod, modcursor, acc}`, `acc` the running per-actor sums the counter fold needs (turns, failed, meter) and `head` the snapshot head at the first page; a head that moved on resume restarts that session (with its findings dropped, a `skipped` entry noting it). The cursor is not signed (an operator route, no secret in it) but its `v` is checked.
- **Budget:** counts rows *read from the stores* (session rows + agents + ledger entries + steps + blob Stats + module rows), not findings. Default 5000, max 50000 (`req.invalid.params` field `limit` above it). A call stops at the first session boundary past the budget, or inside a huge session at an entry boundary (`pos`).
- **`next`:** the cursor, absent when the sweep is done; the CLI prints it as the other paged commands do and `--after` takes it. `truncated` is not needed: absent `next` means complete.
- **Live sessions:** a `skipped: [{session, reason: "live"}]` list in the answer, **not** findings and not info findings. Reason: a finding means "fix me" and the console counts them; a skipped list is "not looked at". (Ruled 2026-12-16: there is no `kind=all` in 21a; live sessions are only listed in `skipped`.)

## f. Concurrency

An in-process mutex on the use case (`sync.Mutex.TryLock`), refused with `domain.Conflict("check_running", ...)` (code `conflict.check_running`, retryable, details name the holder's start). Per node is enough: the checker changes nothing, so two nodes running one is wasted load, not a hazard; the budget bounds a node's load. A fleet-wide guard would need a lease row in the kernel's store (forbidden as a feature method) or the ephemeral store; not worth it. One caveat: a page is stateless over the cursor, so the lock is held per call, not per sweep; two operators paging interleave. State this in the docs; do not add session state.

## g. The new code

**domain** (domain/check.go, new): `type CheckFinding struct { Check, Severity, App, Partition, Session, Actor, What, Detail string }` (json `check, severity, app, partition, session?, actor?, what, detail`), consts `CheckSeverityError="error"`, `CheckSeverityWarn="warn"`, check names `CheckOrphan, CheckResidue, CheckStale, CheckBlob, CheckPosition, CheckCounter`, `CheckSkipped{Session, Reason}`. No `known` field. Room for ST-21b: `Check` is an open string, `What` free text, so conservation and the state-hash re-fold are new check names, not a new shape.
**usecase** (usecase/check.go): `CheckConsistency{Coord domain.Sessions + domain.SnapshotReader, Blobs domain.ArtifactStore, Ephemeral domain.EphemeralStore, Modules ModuleChecker (the root adapts the registry, as PartitionEraser at erase_partition.go:20), Archives Archives, Clock}`; `Do(ctx, CheckCmd) (CheckPage, error)` and `DoResidue(ctx, ResidueCmd)`. The generic checks 4 to 6 are a pure function `CheckSession(snap SessionSnapshot, blobs BlobProbe) []CheckFinding` that the contract suite and the stress harness (phase 2) call directly. It lives in `domain` (it only reads values), so a store's contract suite can import it without importing usecase.
**root:** checker_module.go adapts the registry to `ModuleChecker` (modules that implement `module.SessionChecker`, name order) and builds the `CheckHost`.
**httpapi:** two entries in the route table beside httpapi/server.go:885: `{Route{GET, "/v1/admin/check", "check.run", operators(domain.ScopeAdminRead)}, (*Server).checkRun}` and `{Route{POST, "/v1/admin/check/residue", "check.residue", operators(domain.ScopeAdminRead)}, ...}`; a handler file httpapi/check.go, shape validation only (limit is an int, kind is one of three), the answer a `CheckView`.
**cli:** `arbor admin check` (leaf of the `admin` group, a mass noun per the CLI rules) with `--app, --partition, --check, --kind, --limit, --after, --json`; `arbor admin check residue --from erase-result.json` reads the erase's `--json` answer, so the operator pipes it: `arbor admin partition erase care acme --yes --json | arbor admin check residue --from -`. Both carry an example and a `| jq` line; add `"arbor admin check": "GET /v1/admin/check?...&after=&limit="` to `pagedCommands` (cli/agent_surface_test.go:44) and to `listCommands`. It is an operator's command: **not** in `agentAllow`/`agentAsk` (cli/init.go) nor docs/agent.md. Exit code: 0 with no findings, 1 with any `error`, so CI can gate; `warn` alone is 0.
**docs:** docs/model.md admin section (the checker, the finding shape, the paging, `conflict.check_running`); docs/README.md index entry for this design; docs/tasks pointers (ST-21a row) in docs/bugs.md/roadmap.md.
**console handoff** `docs/console-handoff/<date>-admin-check.md`: new route `GET /v1/admin/check` and `POST /v1/admin/check/residue`, the finding shape, `skipped`, `next`, severity chips, `conflict.check_running` is retryable (show "a check is running"), no old names (nothing renamed).

## h. Tests

- **A red test per check on all three stores**, defects seeded by hand with the store's own writes or a raw handle: (1) a module row for a purged session (write the row after `DeleteSession`); (2) a session purged, then one blob `Put` back, one ephemeral key `Set` back, and one module row left; (3) an owed call with `AttemptedAt` an hour old, via `DeferLifecycleCall`; (4) delete a state blob (`Artifacts.Delete`) a step names; (5) a step whose `ForkedFrom.At` names no row (a store-level seeding hook, as `coordtest` already does for fork rows); (6) bump `TurnCount` by one through a raw UPDATE in the store test (the memory store: an exported test seam). Each runs in a shared suite `domain/checktest` (or `coordtest/check.go`) against memory, SQLite and Postgres, so a difference between stores is a bug in the abstraction (CLAUDE.md).
- **Per-module**: one seeded orphan per module in its `storetest`, via the face, plus the plan test of its sweep statement.
- **Plan tests** (store/postgres/plans, store/sqlite): every new module statement (c.3) asserts an index scan; the kernel adds none.
- **Snapshot proof**: reuse `BetweenSnapshotReads` to show a commit between the parts does not change a finding.
- **Use case**: unit tests on the memory stores: `conflict.check_running` (hold the lock, call again), the budget (a 1-row budget pages through every session and `next` ends), cursor restart on a moved head, live sessions skipped, residue with and without actor ids.
- **Edge/CLI**: a route test per route (`httpapi/check_test.go`), the access floors (`tests/floors`) for both routes, the agent-surface tests, `TestEveryDestructiveCommandTakesYes` unaffected (read only), a docs test that the route is in docs/model.md.
- **Phase 2 hook** (stress harness, domain/coordtest/stress/observe.go:42-112): after each stress run, the harness calls `domain.CheckSession` over `Observe`'s snapshot of every session, and fails on any `error` finding; the fork/import reflection walk and the archive fixed-point test call the same function, so checks 4 to 6 are written once.

## i. Size and order

**Size:** Medium. About 1,800 lines of Go plus tests: domain types and `CheckSession` (~250), use case and pagination (~450), module face and seven small module checkers (~500), routes, CLI and docs (~300), the shared suite (~300). No schema change, no kernel interface change.
**Order (red first):** 1. `domain/check.go` types and the shared suite with the six seeded defects, red on all three stores. 2. `CheckSession` (checks 4 to 6) green. 3. The use case and the pagination and the mutex, with its unit tests. 4. `module.SessionChecker` and the root adapter; the modules one by one (outbound, schedules, quality, connections, coding, memory, artifacts) each with its seeded orphan red then green and its plan test. 5. Residue (and the `Actors` addition to `PurgeSessionResult` if ruled). 6. Routes, access floors. 7. CLI leaf, docs, console handoff, the stress-harness hook.

**What I think the spec has wrong, or leaves open:**
1. "Keys the answer returned" (flag 2): the answers do not carry actor ids; residue of per-actor keys cannot be checked without them.
2. Stale owed calls cannot be aged by creation (flag 3 in a.3): `LifecycleCall` has no creation time; the bound applies to `AttemptedAt` only.
3. "One snapshot per session" covers kernel rows only; blobs and module tables are separate reads. Acceptable for closed and archived sessions, and the note says so.
4. Checks 4 to 6 on an **archived** session read the archive file, not the kernel (its rows left, `ArchiveSession` coordination.go ~:419); that is a check of the archive, and the "archive round trip fixed point" in phase 2 is the same read. Use `Archives.Read` and run `CheckSession` over the `domain.Archive` converted to a snapshot (one adapter, ~60 lines).
5. `conflict.check_running` as a *per-node* mutex lets two operators on two nodes run at once; harmless (read only), so no lease.


## Rulings (2026-12-16)

The conductor approved the note to build, with these rulings, which override the text above where they differ.

- **a. Actors on the purge's answer.** `usecase.PurgeSessionResult` gains `Actors []string` (the ids whose per-actor keys the purge removed). The partition erase's answer does **not** gain actor ids: the list is unbounded. For an erase the residue check covers kernel rows, blobs, session-level keys (`EventStreamKey`), owed calls and module rows. **The per-actor ephemeral keys of an erased partition's sessions are not checked**: the erase does not name the actors, and those keys expire (the outbox and delta streams an hour after their last write), and `keys_kept` already reports a failed delete. A purge's residue check does cover them, from `Actors`.
- **b. The residue route** is `POST /v1/admin/check/residue`: read only, `operators(admin:read)`, with a comment in the route table saying so; a route test that ties POST to a write scope is widened by a named exception list of one route, never by changing the scope. The CLI: `arbor admin check residue --from <file|->` takes an erase's answer; `--session <id>` (repeatable) with `--actor` (repeatable) and `--app` covers a purge, since the purge's answer does not name its session.
- **c. The cursor carries the accumulators.** A cursor that does not decode, or names a version other than 1, is `req.invalid.params` with field `after`. A moved head restarts that session and the answer says so in `skipped` (reason `restarted: head moved`).
- **1. No `kind=all`** in 21a. The check answers for closed and archived sessions and lists live ones (running, closing) in `skipped`.
- **2. Stale owed calls** use the `AttemptedAt` bound as written; no creation column.
- **3. No schema change, no change to an existing SQL statement.** New read statements are allowed, each with a plan test. A need for an index or a column stops the build and is reported.
- **4. The stress-harness hook** (a run fails on an `error` finding) is built and proven in tests (`stress.CheckObserved`), but is **not** switched into the nightly: that is a separate one-line change on the conductor's word.
- **5. One archived-session adapter**: `domain.SnapshotOfArchive`; the checker and the archive fixed-point test use it.
- **6. Size.** If the change passes about 2,500 changed lines, the module face lands with outbound, schedules and quality only; connections, coding, memory and artifacts are a second PR.

### What the build decided

- Severity: `error` for a defect the node should never leave (an orphan module row, residue after a purge, a position or counter that does not add up, a stale owed call); `warn` for a state blob the store lost (a failed put is lost and never the step, so a missing state blob is possible without a bug).
- The pure function is `domain.CheckSnapshot` (checks 4 to 6 over one session's snapshot, paged by position with `domain.CheckAcc` carried in the cursor); `CheckSession`'s name in the note.
- Modules sweep distinct session ids past their own cursor (`SELECT DISTINCT session ... WHERE session > $after ORDER BY session LIMIT $n` on an existing leading-session index; each statement has a plan test) and ask the host whether the session exists, re-asking once before a finding is reported.
- The face's types live in `domain` (`CheckHost`, `CheckRowsQuery`, `CheckRowsPage`, `CheckResidueSet`), not in `module`, since `usecase` may not import `module`; `module.SessionChecker` and the two helpers every checker calls (`module.CheckOrphanSessions`, `module.CheckResidueSessions`) are in `module/check.go`. `CheckHost` has `SessionExists` alone: the note's partition and app existence were left out (nothing in the three first modules needs them).
- The CLI is `arbor admin check run` (the sweep, a leaf with `--json`, `--limit`, `--after`) and `arbor admin check residue`, since the rules check leaves and a group with its own run would not be one. The residue input is `--from` an erase's or a purge's answer, `--session`, `--actor`, `--app`; a purge's answer carries `actors` for it.
- A state document is looked for through a fork's origins, as `StateDocs.Read` reads it. A first version looked in the session's own home only and the real-node sweep (`arbortest.SweepConsistency`) found every fork's copied steps flagged: a false finding, fixed with a test (`TestCheck_AForksStateDocumentsAreLookedForInItsOriginsHome`).
- The stress hook is `stress.ConsistencyInvariant`, added by `Facts.Consistency` (set from `Budget.Consistency`, which no environment variable sets) and skipping archived sessions, whose rows are in the archive file.
- A defect is seeded through a wrapper over the memory store's `SessionSnapshot` (the use case's tests) and by hand-built snapshots (`domain`'s), not by a shared suite over the three stores' own writes: the checks are over values, the stores' reads are the existing `Ledger.SessionSnapshot` contract, and the real-node sweep proves them sound on what a kernel writes.

- Position checks left out: `ForkedFrom.At` (a fork's origin position), the outbox `pos` of a step's sends and `SpawnedSessionStep` positions are not checked, and a turn's `FailedTurns` are not folded into the counters check (check 6). The binding positions are (`position.binding`, on the last page of a closed session's ledger and on an archive's whole file; the closed-session query asks for the bindings on every page, since the last is known only after it is read, and counts them in the budget).

- Orphans and scope (review fixes): `CheckHost` also has `OwesLifecycleCalls`; `module.CheckOrphanSessions` skips a session that owes a call, and an `OrphanInspector` gives a row's app and whether it is younger than `module.OrphanGrace` (an hour; outbound's cursor `CreatedAt`; a young one is a `warn`). `--app` filters the stale calls and a module's findings by the app they name (a finding that names none becomes a `warn`); `--partition` filters the sessions, the stale calls and findings that name a partition, and does not scope a module's own sweep.

- A module that cannot be checked: a retryable error fails the call (the cursor is stateless, so the caller's last `after` resumes at the same module); a non-retryable one is an `error` finding (`orphan.module_failed`, `residue.module_failed`). One session's own unreadable data (an archive that does not decode, a snapshot or a blob probe that fails for good) is an `error` finding (`blob.archive_unreadable`, `position.unreadable`, `blob.unreadable`) and the sweep goes on to the next session; only a retryable store error fails a call.

- The stale phase pages: the owed list has no page of its own (no new statement), so the cursor's `stale_pos` is how many calls were read, and a call reads `stale_pos` plus its budget (at least one more) from the start of the list and looks at the new ones; the phase ends on a short read. Every row read, the ones read again included, counts against the call's budget, so a long list ends a call with a cursor, and a call may read more than its budget by the rows before its place (its `read` says what it read). A sweep's reads grow with the square of the list, so one examines at most `DefaultStaleCap` (5,000) owed calls and `skipped` says when the list was longer (one row past the cap is read to tell; a list of exactly the cap's length has no skip), and that the never-attempted calls sort first, so the ones not examined are the most recently attempted. A call acknowledged between two calls moves the rest up, so a stale call may be missed by one sweep and found by the next.

- The cursor is bounded (review S9, version 3 since its shape changed (2 was plain JSON, 3 is deflated behind a version byte, inflated through a 64 KiB limit); ruling (c)'s version rule held: another version is `req.invalid.params`, field `after`). A session with more actors than the cap (13) is folded in rounds: round r folds the actors r*13 to r*13+12 in id order over the whole ledger, then the ledger is read again from its start for the next batch. Sound because each actor is folded in one round only (nothing is counted twice), the session's meter is the sum of the rounds' (`CheckAcc.Total`), the position and blob checks run in round 0 alone, the rounds are fixed by the session's actor list (a moved head restarts the session), and it ends after ceil(actors/13) rounds. The cost is that many reads of the ledger, counted in the budget, and a `skipped` entry naming the session.

- The residue check pages (review S10): `limit` and `after` in the POST body, a cursor over the list the caller sends whole (`residueCursor`: the index of the next session, the list's length and a short hash of its ids, so another list is refused), at least one session a call, the modules asked about the page's sessions alone, `MaxResidueSessions` 200,000 with a 16 MiB body. The quality module's grade probe is one read by session, `Store.HasLiveGrade` (`SELECT 1 FROM quality_grade WHERE app = ? AND session = ? AND run = '' LIMIT 1` on the existing `quality_grade_session (app, session)` index, a plan test on both drivers), where it was a `ListGrades` per eval. No schema change.

- A blob probe that fails for good is one `blob.unreadable` finding for the session in a call: the later refs of that call are not probed.

- The cursor's size is measured (review S2, round 5): the worst realistic case (uuid-shaped random ids, the kernel's 15 counters and four `server_tool_*` counters at random ten-digit values per actor, `Total`, the session fields and the listing cursor), deflated and in base64url: 1 actor 860 bytes, 2: 1,088, 4: 1,550, 8: 2,470, 12: 3,386, 12: 3,386, 13: 3,619, 14: 3,846, 15: 4,071, 16: 4,298, 32: 7,962. Uncompressed it was 1.2 KB plus 0.83 KB an actor (16 actors 14.5 KB). `MaxCheckCursorBytes` is 4,096, so `DefaultCheckActorCap` is 13, the largest whose worst cursor stays under 90 percent of the bound (`CheckCursorTargetBytes`, 3,686; 13 actors are 3,666, 14 are 3,892), and a test asserts the encoded length against that target and that 14 does not fit. A cursor that still passes the bound (a session of unusual ids or counters) is never an error: the session is skipped from there with a `position.cursor_oversize` finding (`warn`, naming the encoded size, the session's app and partition) and a `skipped` entry, and the sweep goes on.

### Built in this change, and what is left for a second

Built: the domain checks and types, the use case (cursor, budget, lock, skipped list, stale, residue), the module face, the checkers of **outbound, schedules and quality**, the two routes, the CLI, the docs, the console note, the test-side sweep and the stress invariant (off).

Left, for a second change (ruling 6, the first passed about 2,500 changed lines): the checkers of **connections, coding, memory and artifacts**, each as the three built (a store read past a cursor on an index that leads with the session, its plan test, a `CheckRows`), and the partition and app axis of the memory and artifacts modules. Not built either: the trace store's residue (a session's spans by `TraceReader`) and the secret plane's scope check.
