# A review of the whole refactor (2026-11-08)

**Report · stands · written by the owner with Claude sessions.**

The P1 program's R1 (`docs/2026-11-08-plan-defects.md` §2): a cold read of the kernel after the
October refactor by a second model (one Opus coordinator over five readers, about 1.1M
tokens, read-only against main at `0da0bcc6`), findings only, each confirmed by a reading
cited or a probe test run outside the tree. The owner reads it; the findings became backlog
rows the same day (`docs/tasks.md`, "the review's" rows, the promise breaks at P0). The
probes are not in the repository; a finding's fix carries its own test. The report follows
as written, with the scratch paths shortened.

---


Main checkout at 0da0bcc6, read-only (`git status` clean at the end). Probe tests were run without touching the tree:
- overlays (`go test -overlay`) in `scratchpad/ov/` (use with `scratchpad/mine/o1.json`, `o2.json`, `ov/overlay.json`, `ov/overlay2.json`);
- a separate probe module in `scratchpad/probe/` that points at the repo with a `replace` line;
- runtime probes in a `git archive` copy of HEAD at `scratchpad/copy/runtime/zz_review{1,2,3}_test.go`.

All scratch paths are under `<the review session's scratch directory>/`. Baselines: `go test ./runtime/` is ok, `go test ./internal/boundaries/` is ok, and `go test -tags integration -run TestCoordinationStore_Contract ./store/postgres/` is ok (47s).

What holds up, in one paragraph:
- **The step commit is atomic in all three stores.** Memory runs every check under one lock before it applies anything. SQLite uses one transaction, with notices sent after it commits. Postgres uses one `commit_step` call.
- **Fencing and consumed checks** behave the same in every store.
- **Crash points.** No crash point between a claim and a commit loses a message or consumes one twice.
- **Catalog and directory stores** touch only their own tables and never share a `*sql.Tx` with the kernel.
- **Code by digest.** `CodeSource` is by `(app, digest)` over immutable builds.
- **Imports.** runtime, loop and script import no catalog (`TestLayering`).
- **Archive and purge** remove every kernel table's rows in all three stores (`TestDeleteSessionLeavesNoRow`).

The findings follow.

---

## 1. The kernel's store

### 1.1 Postgres turns `limit 0` into 1000 on the ledger reads; fork depends on 0 meaning all
- **Promise:** `store/postgres/coordination.go:1446`: "limit 0 reads every one". `ForkCopies` copies "every child spawned at or before At" (`domain/fork.go:305`, model.md §2.12). Memory and SQLite treat 0 as no limit.
- **Code:** `store/postgres/coordination.go:1343-1345` (`LedgerSince`), `:1361-1363` (the inner read SessionSnapshot uses), `:1439-1441` (`LedgerEvents`) and `:1486-1488` (`StepsSince`) all do `if limit <= 0 { limit = 1000 }`. `usecase/fork_session.go:184` calls `LedgerEvents(ctx, origin.ID, [spawn], 0, 0)`.
- **What is wrong:** on Postgres, a session with more than 1000 spawns loses every child after the 1000th from `forkCompatible`, from `res.Agents` and from the rename map handed to the modules' `Forked`. Module data such as memory notes is then not copied for those children. The suite never writes more than 1000 rows.
- **Confirmed:** probe `TestLimitZero` (1500 events). Output: memory and SQLite give `LedgerEvents=1500` and `LedgerSince=1503`; Postgres gives `1000` and `1000`. I re-read the lines above.
- **Severity:** breaks a promise.
- **Fix:** make 0 mean unlimited on Postgres, and add a coordtest scenario with more than 1000 rows.

### 1.2 Postgres numbers blank send ids before the `@end-session` expansion; the others number after it
- **Promise:** `domain/step.go:278`: SendID is "unique, and the same in every store".
- **Code:** `store/postgres/coordination.go:599-606` computes the ids in Go over `c.Sends()` before `commit_step` expands `@end-session`. Memory (`store/memory/coordination.go:1517`) and SQLite (`store/sqlite/coordination.go:891`) number the sends after `ExpandEndSession`.
- **Confirmed:** probe `TestEndSessionShiftsLaterSendIDs`. The wake's id is `care.r0:2:1:2` on memory and SQLite and `care.r0:2:1:1` on Postgres, and the `undeliverable:<id>` ids differ with it. `coordtest/endsession.go:131` gives its trailing send an explicit id, so it misses this.
- **Severity:** breaks a promise.
- **Fix:** expand in Go before numbering (or number in SQL after the expansion), and add the scenario.

### 1.3 Postgres does not keep the "opaque" State and Recorded bytes as given (fixed)
- **Promise:** model.md §2.4: Recorded is "the behavior's own bytes … opaque". kernel-design §3: State is "opaque to the kernel".
- **Code:** `store/postgres/sql/002_procs.sql:1599` takes `p_state jsonb` and `p_recorded jsonb`. `jsonArg` (`coordination.go:1074`) keeps the old state for a non-nil empty State; memory overwrites it.
- **Confirmed:** probe `TestOpaqueBytes`. `{"b": 1, "a": 2.50, "a": 3}` came back as `{"a": 3, "b": 1}` (duplicate key dropped, keys reordered). Memory and SQLite returned the bytes unchanged. The suite compares with JSONEq, so it cannot catch this. I found no consumer that breaks on it (not confirmed).
- **Severity:** inconsistency.
- **Fix:** store bytea or text, or document the normalisation and assert it in coordtest.

### 1.4 ClaimDue's documented order (unfinished turns first) is not what any store does, and no scenario asserts the order (fixed)
- **Promise:** `domain/coordination.go:496-500` and model.md §2.3: "Those with an unfinished turn come first, then by oldest due message."
- **Code:** each store sorts by the oldest due message whenever the actor has one; an unfinished turn sorts first only when its inbox is empty.
  - `store/memory/coordination.go:1318`, which also breaks ties unstably: it ranges over a map and uses `sort.Slice` at `:1323`.
  - `store/sqlite/coordination.go:728`.
  - `002_procs.sql:1424`: `ORDER BY coalesce(due.oldest, 0)`.
- **Confirmed:** by reading. The three stores agree with each other, not with the docs.
- **Severity:** untested promise.
- **Fix:** order by `(not unfinished, oldest, id)` in every store (or reword the docs), and add an ordering scenario with a limit.

### 1.5 store/routed: the all-sessions StreamBacklog is neither fair nor tolerant, unlike the router's other loops (fixed)
- **Promise:** model.md §2.11 and placement-design: a loop method is "run on every handle and merged", "so no handle's work waits behind another's" (the text says this of Sweep and ClaimDue).
- **Code:** `store/routed/routed.go:322-342` walks the handles in a fixed order, stops at the first error (`return nil, err`), and cuts the result to `q.Limit`. The re-pump calls it with `Limit: 500` (`runtime/pump.go:128`).
- **What is wrong:** if handle 0 holds 500 or more unpumped rows, the other handles are never re-pumped. If any one handle is unavailable, re-pumping stops on every handle.
- **Confirmed:** by reading.
- **Severity:** inconsistency.
- **Fix:** rotate the start (`r.turn`), give each handle a share of the limit, and skip a failed handle as Sweep does.

### 1.6 Memory store's kernel-terminate message id differs from SQLite and Postgres (fixed)
- **Code:** `store/memory/coordination.go:1813` builds `terminate-<id>-<len(s.messages)+1>`. SQLite (`store/sqlite/coordination.go:1319`) and Postgres (`002_procs.sql:505`) use the message's seq.
- **Confirmed:** by reading. No scenario asserts the id.
- **Severity:** inconsistency.
- **Fix:** build the id from the seq that `insertMessage` assigns.

### 1.7 Nits
- **SQLite `:memory:`:** `store/sqlite/sqlite.go:51` says ":memory:" "lives as long as the Store". Line 83 actually opens `file::memory:?cache=shared`, so every such store in a process shares one database. Confirmed by probe `TestTwoMemoryStoresShare` (true). Fix: use a unique `file:<rand>?mode=memory&cache=shared` URI, or correct the comment.
- **Method table:** model.md §2.11 lists "Sessions (12)" and omits `ImportSession`. The interface has 13 methods, which is how the total reaches 42. Fix the table.

## 2. The runtime

### 2.1 A refused commit never counts toward `lifetime.max_retries`: the turn re-runs, model calls and all, about once a second, forever
- **Promise:** model.md §2.9: a park happens on "`max_retries` (resumed unfinished epochs reached the limit; a marker of `lease_lost`, `shutdown` or `stale` does not count)". The §2.4 turn-exits table says a `crash` exit writes "a non-final marker step with `turn_crashed {reason: crash, …}`".
- **Code:**
  - `runtime/turn.go:805-808`: a failed `t.commit` returns `exitOf(err)` (a crash) and writes no marker. The checkpoint path through `t.fatal` and a failed marker commit (`:1582`) do the same.
  - On the next claim, `silentCrash` (`:1569`) records the end as `lease_lost`, and `countsAsFailure` (`:1544`) returns false when there is no marker. The `max_retries` check at `:721` therefore never fires.
  - When nothing committed in the epoch, `FailedTurns` is not incremented either.
- **What is wrong:** a commit the store always refuses (a non-retryable `conflict.*`, or a commit-only outage) re-runs the behavior every PollInterval with no bound. The ledger also calls it `lease_lost`.
- **Confirmed:** `TestReviewRefusedCommitLoops` (copy, zz_review1), with `max_retries=2` and the final step refused 10 times. Output: "six turns, never parked". I re-ran it.
- **Severity:** breaks a promise.
- **Fix:** on a commit failure that ends the turn, write the crash marker on a detached context, or count the failure some other way. Park on a non-retryable refusal.

### 2.2 A re-hosted resident waiting on a turn that ignores cancellation renews its lease forever
- **Promise:** model.md §2.3: "after a watchdog abort it is never renewed, so it expires by TTL and another node reclaims through the unfinished-turn rule".
- **Code:**
  - `runtime/node.go:449-471`: `hostAlone` waits on `prev` with no bound.
  - `runtime/dispatcher.go:198-219`: the new resident is registered before that wait.
  - `runtime/leases.go:109-111`: `renewable` is true while `r.act == nil`.
- **What is wrong:** a Go tool or host call that never returns pins the actor to this node until the process restarts. No other node can claim it, so it needs a human.
- **Confirmed:** `TestReviewRehostWaitingHoldsLeaseForever` (copy, zz_review2) passes while asserting the bad state: `holder=node-a … epoch=3 residents=1`, "node B ClaimDue got 0 claims", "no turn has run since the re-host". I re-ran it.
- **Severity:** breaks a promise.
- **Fix:** don't renew a resident still in `hostAlone`, or bound the wait (by MaxTurnDuration) and then give the lease up.

### 2.3 The renewal loop can declare a freshly claimed resident a zombie (fixed)
- **Code:** `runtime/leases.go:43-93`. The loop snapshots the ids, calls `RenewLeases`, then looks up `n.residents[id]` again (`:69`) without comparing it with the resident or epoch it snapshotted.
- **What is wrong:** if the resident hibernates and the agent is re-claimed in between, the new resident is `lose()`d. Its turn never runs, and you get a false lease-lost record plus about a TTL of delay.
- **Confirmed:** `TestReviewRenewLosesAFreshResident` (copy, zz_review3). The log shows WARN "lease not renewed; resident is a zombie" with `turn.epoch=3`, although the hibernated resident was epoch 2. I re-ran it.
- **Severity:** inconsistency (narrow window).
- **Fix:** snapshot the `*resident` with each id, and call `lose` only if it is still that resident.

### 2.4 No fault knob models "applied, but the reply was lost"; the late re-pump makes it costly (fixed)
- **Promise:** CLAUDE.md: "In-memory impls must model failure modes, not just the happy path". Every knob in `store/memory/coordination.go:72-134` is documented as "applying nothing".
- **Code and what is wrong:** this is the real ambiguous case on Postgres (COMMIT sent, connection lost), and no runtime test covers it.
  - On `ClaimAgent` (`dispatcher.go:126-130`), the lease is held by no one for a TTL, and `FailedTurns` is bumped on a resume.
  - On `CommitStep` (`turn.go:805`), no pump runs, so the outbox waits for `RepumpAge`. That defaults to StreamTTL/10, about 6 minutes, and nothing overrides it outside runtime/. A final reply can reach live followers 6 minutes late.
- **Confirmed:** by reading, and a grep for any applied-then-fail knob found none.
- **Severity:** untested promise.
- **Fix:** add `FailCommitAfterApply` and `FailNextAfterApply(op)` with runtime tests. Make RepumpAge a small multiple of LeaseTTL.

### 2.5 Fault-knob coverage gap: ephemeral `FailWhen` (fixed)
- **Code:** `runtime/reflect.go:66-97` calls `HashSet`/`HashDel`, which are never failed in a runtime test. Every other knob the runtime reaches has one.
- **Confirmed:** by grepping the knob uses across `runtime/*_test.go`.
- **Severity:** untested promise (low).
- **Fix:** add a reflect fault test using `FailWhen`.

### 2.6 "Tests never sleep" is broken, and not enforced
- **Code:** wall-clock waits sit on the passing path:
  - `runtime/node_test.go:934` (`time.After(100ms)`);
  - `runtime/retry_test.go:215` (50ms);
  - `runtime/stress_test.go:500` (`settle`, 20ms);
  - `runtime/tunables_test.go:57` (50ms × 40);
  - `domain/ephemeraltest/suite.go:170,194` (`time.Sleep(30ms)` inside a contract suite, plus `time.Now`/`time.Since` at `:175,180`).
- **Confirmed:** by grep.
- **Severity:** inconsistency.
- **Fix:** use the node's hooks or `FakeTimers.Pending`, and add an AST check (see 7.1).

## 3. Catalog and directory beside the kernel

### 3.1 A purge can lose a session's spend record for good (kernel delete, then catalog write)
- **Promise:** `spend_record.go:14-25`: "a node that died between a close and the record still records it … the next delivery or sweep records it". rollout-design §6: what a session cost "survives its purge".
- **Code:**
  - `usecase/purge_session.go:90-106` deletes the session row first, then calls `Lifecycle.Deleted`, which is when `spend_record.go:69-72` records the spend.
  - The retry, `spendRecorder.Retry` (`:76-88`), finds sessions with `FindSessions{closed|archived}`, so it never sees a purged session.
  - The owed module calls `moduleHost.Retry` re-delivers do not reach the spend recorder (Go embedding gives no virtual dispatch).
  - The sweep also sees only the newest 500 sessions (`spendSweepBatch`).
- **Confirmed:** overlay test `TestReviewSpendLostWhenPurgedBeforeRecorded` (`ov/spend_review_test.go`). I re-ran it and it fails: the spend is never recorded.
- **Severity:** breaks a promise.
- **Fix:** record the spend before `DeleteSession` and refuse the purge if that fails, as the archive's Export already does. Or make it an owed lifecycle call kept with the kernel's rows.

### 3.2 Evals promote writes the catalog draft, then the module store; a failure after a `from: tested` stage is unrecoverable by retry (fixed)
- **Promise:** catalog-design §4.2 / CLAUDE.md: no code assumes a catalog write shares a transaction with another write.
- **Code:** `module/evals/promote.go:156-163` calls `Host.Promote` (StageDraft) and then `Store.PromoteVariant`.
- **What is wrong:** a retry is refused with `conflict.evals_promote_draft` by its own draft (`evals_promote.go:49-51`). The operator has to discard the draft by hand. The `latest` path recovers.
- **Confirmed:** by reading.
- **Severity:** inconsistency (low).
- **Fix:** have a `tested` retry recognise a draft whose note names this variant, and finish the record.

## 4. The pinned definition

### 4.1 Anonymous admission at an ingress reads `latest`, not the revision the ingress opens
- **Promise:** model.md §4.1 (about line 3302) and `usecase/callers.go:57-60`: the latest settings are "the ones a session is opened under". Since ingress-design §3.3, a session opens on its ingress's target, so the two disagree.
- **Code:** `usecase/callers.go:62-87` (`anonymousOK` → `labeledRevision(…, LabelLatest)`), applied at `httpapi/access.go:56,133-137` on `POST /v1/apps/{app}/ingress/{ingress}/sessions`. The instances, A2A and partition-post routes use the same path.
- **Confirmed:** overlay test `TestReviewAnonymousOpenThroughIngressReadsLatest` (`ov/anon_ingress_review_test.go`). The ingress targets r2, which admits anonymous callers; latest is r3, which does not. The open returns 401 `auth.unauthenticated`, and the control with latest=r2 passes. I re-ran it (expected 201, got 401).
- **Severity:** breaks a promise.
- **Fix:** admit against the ingress's target revisions (for a split: any eligible revision), and update §4.1.

### 4.2 An evals run resolves prompts once but a variant's base label once per cell
- **Promise:** overlay-design §3.3: "a run resolves every pointer once, when it starts … so its variants are compared like with like".
- **Code:**
  - `module/evals/run.go:282` resolves the prompts from `v.Base` once.
  - `run.go:1042` passes the unresolved `v.Base` to every cell.
  - `evals_module.go:296-308` calls `GetLabel` per cell; Fork (`:223`) and Import (`:246`) pass the label through to `revisionOrLabel`.
- **What is wrong:** a publish mid-run splits the run across two revisions, and the later cells carry prompt pins resolved against the old one. Only a moving tag is tested (`scenario_overlay_test.go:302`).
- **Confirmed:** by reading.
- **Severity:** breaks a promise.
- **Fix:** resolve each base to a revision number at the run's start, store it on the run, and give each cell `Base{Revision: n}`.

### 4.3 An overlay-only fork or import re-plans from the live fleet, node and tool sources (fixed)
- **Promise:** `usecase/fork_revision.go:162-169`: "the fork runs what the origin ran with cmd's keys over it". model.md §2.12: the overlay goes over "the origin's own revision's document".
- **Code:**
  - `CreateSession.PinFork` → `u.plan` (`usecase/create_session.go:889-911`) re-reads the providers (`catalog.ResolveProviders`, `catalog/provider.go:273-285`), the node's BaseModel and ModelAPIs, and the tool schema hashes (`pinSignatures`, `:1123`). Only the prompts are carried over from the origin.
  - The import (`usecase/import_session.go:243-259`) checks only the build digest, so a same-build revision with different settings is used silently.
- **Confirmed:** by reading.
- **Severity:** inconsistency.
- **Fix:** for an overlay-only fork, plan over the origin's pinned params. For an import, compare the settings snapshot, not only the build.

## 5. Deletion

### 5.1 A retention archive that fails in step 6 (`finish`) is never finished, and the purge skips the keys of an archived session
- **Promise:** archive-design §3: "a failure at any point leaves something a second call finishes". model.md §2.13: purged means "nothing".
- **Code:**
  - `usecase/archive_session.go:154-180`: `finish` runs after `Coord.ArchiveSession` has committed.
  - `usecase/purge_session.go:196,219`: `ApplyRetention` lists only closed sessions.
  - `usecase/purge_session.go:81-89`: the purge removes ephemeral keys only if the session is closed.
- **What is wrong:** a failed `eph.Del` leaves the context cache behind for good (no TTL without `MaxLifetimeAt`, `loop/history.go:218-222`). A failed Artifacts List or Delete in `finish` leaves a stale archive file.
- **Confirmed:** overlay test `TestReview_RetentionArchiveStep6FailureLeavesKeys` (`ov/review_test.go`, run with `mine/o1.json`). Output: "status after first pass: archived", "context key still present after second pass: true", "purged: map[care:1]", then FAIL "the context key outlives the purge". I re-ran it.
- **Severity:** breaks a promise.
- **Fix:** let PurgeSession remove an archived session's keys using the actor ids in its archive file. Have the retention sweep re-run `finish` for archived sessions.

### 5.2 Archiving the origin cuts a running fork off from the origin's artifacts
- **Promise:** model.md §2.13 (about line 1420): "a ref the fork does not hold is read through the origin … only when the origin's ledger holds the `fork` fact". archive-design §2: blobs "stay there until the session is purged".
- **Code:** `loop/fork.go:355-397`: `forkedFrom` reads the fork fact from the kernel ledger (`domain.SessionEvents`). Archive removes those rows (`store/sqlite/coordination.go:1692+`, pg `_remove_rows`).
- **What is wrong:** after the origin's default 14-day archive, a running fork's recall fails. After a purge, the bytes are gone as well.
- **Confirmed:** overlay test `TestReview_AForkOfAnArchivedOriginReadsItsArtifacts` (`ov/fork_review_test.go`, run with `mine/o2.json`). It returns `not_found.artifact … "s2/art_…"`, and the same test without the archive passes. I re-ran it.
- **Severity:** breaks a promise.
- **Fix:** check the fork against the fork's own `ForkedFrom` plus the origin's row, not the origin's live ledger. Decide (and document) what a purge does to its forks.

### 5.3 Archiving or purging before outbound has drained drops deliveries silently
- **Promise:** resource-design §5: after `SessionClosed` the cursors "deliver what is left and, once the kernel owes the root's stream nothing more, are done"; delivery is at least once.
- **Code:**
  - `usecase/archive_session.go:96-118` checks only that the session is closed.
  - Owing `session_deleted` deletes the session's other owed calls, including a not-yet-made `session_closed` (`store/sqlite/lifecycle.go:22-27`, pg `_owe_lifecycle`).
  - `module/outbound/module.go:317` deletes the cursors.
  - `finish` deletes `OutboxStreamKey` (read at `module/outbound/deliver.go:116`).
- **What is wrong:** an operator's "archive now", a short `archive_after`, or a webhook still in backoff loses entries, and nothing records the loss.
- **Confirmed:** by reading (not run).
- **Severity:** breaks a promise (narrow, operator-reachable).
- **Fix:** refuse an archive or purge (retryably) while the outbound cursors are not done or outbox rows are unpumped, through a module quiesce hook, unless the caller forces it.

### 5.4 A purge racing an archive can leave the archive file behind (not run) (fixed)
- **Code:** the archive runs snapshot → `Artifacts.Put` → `Coord.ArchiveSession` (`usecase/archive_session.go:96-115`). The purge runs `DeleteSession` → `Artifacts.DeleteSession` (`usecase/purge_session.go:90-110`). If the purge lands between the archive's snapshot and its Put, the Put re-creates the home. `ArchiveSession` then returns `not_found`, and nothing removes the file; retention never lists the session again.
- **Confirmed:** by reading only.
- **Severity:** inconsistency (likelihood uncertain).
- **Fix:** have the archive use case delete its own file on `not_found` after the Put.

Checked and fine:
- Every kernel table is removed by archive (except the session row and `session_subject`) and by purge, in all three stores.
- Module tables are removed, except where they only reference sessions by design (schedules, evals).
- `session_deleted` is owed twice (once by archive, once by purge), and every module's `DeleteSession` is idempotent.
- The placement generated columns are unused by deletes and indexes, as S1 says.

## 6. Access

### 6.1 An `admin:read` holder without `sessions:read_all` can read whole ledgers through compare and archive_file
- **Promise:** model.md §4.1 scope table: `sessions:read_all` is "the operator's view: every session, and the ledger"; `admin:read` covers apps, builds, … nodes, views, identities. core-model: "a ledger is private" (one of the three floors).
- **Code:**
  - `httpapi/server.go:680` (`sessions.archive_file`) and `:704` (`sessions.compare`) are `operators(domain.ScopeAdminRead)`. The Operators class checks only the scope (`httpapi/access.go:44-46`).
  - Both handlers discard the caller (`httpapi/handlers.go:699`, `httpapi/fork.go:111`).
  - `usecase/compare_sessions.go:156` reads with `Ledger: true, Steps: true`; `ArchiveFile.Do` (`usecase/archive_session.go:337`) takes no caller.
  - By contrast, `ReadSnapshot` refuses without `c.ReadsLedger()`.
  - The tests always grant both scopes together (`httpapi/purge_session_test.go:94,106`).
- **Confirmed:** by reading (the route table and access.go re-read).
- **Severity:** breaks a promise.
- **Fix:** pass the Caller in and require `c.ReadsLedger()`, or declare both routes `operators(sessions:read_all)`.

### 6.2 Session use cases that take no Caller (besides CreateSession)
- **Promise:** access-design §5: "every session use case takes it (`Do(ctx, caller, …)`)".
- **Code:**
  - `PurgeSession.Do(ctx, id)`: `usecase/purge_session.go:64`.
  - `ArchiveSession.Do`: `usecase/archive_session.go:64`.
  - `ArchiveFile.Do`: `:337`.
  - `ReadOutbound.Do`: `usecase/read_outbound.go:70`.
  - `UnparkAgent.Do`: `usecase/unpark.go:45`.
  - `SetCaps.Do`: `usecase/set_caps.go:45`.
  - `CompareSessions.Do`, which reads `IdentityFrom`: `usecase/compare_sessions.go:156`.

  The edge resolves a session caller for each and the handler drops it (`httpapi/handlers.go:642,664,699,727,741,789`; `httpapi/fork.go:111`). In-process callers get no partition check at all.
- **About CreateSession:** it is defensible as an app use case, since no session exists yet and access-design records the choice. But it rebuilds an AppCaller (`usecase/create_session.go:296-297`) and recomputes the anonymous admission that the edge already resolved and threw away.
- **Confirmed:** by reading.
- **Severity:** breaks a promise.
- **Fix:** take the edge's Caller in each; for Compare, resolve side B through `Callers.Session`.

### 6.3 Access decided in handlers
- **Promise:** model.md §4.2 and access-design §5: "No handler decides access." The comment in `httpapi/access.go:30` says the same.
- **Code:**
  - `httpapi/handlers.go:493`: `createSession` checks `c.Privileged()` in the handler, although its comment says "the use case decides who is privileged". The route is `operators(sessions:create)`, a user scope.
  - `httpapi/a2a_rpc.go:190-199` applies the A2A party rule (Participant nil and not privileged, plus an ingress-label match).
  - `httpapi/a2a.go:44` refuses a private ingress unless the caller is privileged.
  - `httpapi/ingress.go:192-201`: `openInstance` resolves `Callers.Session` and checks the app and ingress label.
- **Confirmed:** by reading (I re-read `handlers.go:488-496`).
- **Severity:** breaks a promise.
- **Fix:** move these rules onto `domain.Caller` methods or into the Roots/A2A use cases.

### 6.4 `Callers.Partition` is unused in production; `GetPartition` builds its own caller and refusal (fixed)
- **Code:**
  - The only caller of `Callers.Partition` is `usecase/partition_claim_test.go:229`.
  - `callerOf` (`httpapi/access.go:107-126`) has no partition case.
  - `GetPartition.mayRead` (`usecase/post_partition.go:313-330`) uses `IdentityFrom`, builds an AppCaller and calls `Refusal(false,…)`. It always answers 401 for an anonymous caller, regardless of what the app admits. Whether an anonymous caller can hold standing in a partition is uncertain.
- **Confirmed:** by reading and grep.
- **Severity:** inconsistency.
- **Fix:** resolve `Callers.Partition` at the edge and pass it to `GetPartition`.

### 6.5 Use cases build `auth.forbidden` directly instead of `c.Refuse`
- **Promise:** model.md §4.1: "One function decides: `Identity.Refusal(…)` (`Caller.Refuse` …)".
- **Code:** about 30 `domain.Forbidden(...)` calls in usecase/, for example:
  - `post_message.go:71`;
  - `root_instance.go:50,100,153`;
  - `read_outbox.go:90,105,110`;
  - `tail.go:77`;
  - `blobs.go:29,41,48`.
- **What is wrong:** this is visible on the two routes that resolve the session caller after `admit`, against latest (`roots.instances.open` and `partitions.post`). An anonymous caller at a session whose pinned settings refuse anonymous callers gets 403 where the rule says 401.
- **Confirmed:** by reading (not run).
- **Severity:** breaks a promise (edge case).
- **Fix:** replace `domain.Forbidden` with `c.Refuse(why)` in the session use cases.

### 6.6 Nits
- **Module routes check the action twice.** `httpapi/access.go:192-200` re-implements `module.Route.Admits`, and `module.Serve` checks it again (`module/registry.go:272-279`). That is two copies of one rule. Fix: let `module.Serve` be the only check.
- **A fine rule in nodemod.** "A structural method may not act on the importing app" (`nodemod/call.go:121`) belongs on `domain.NodePolicy`.

## 7. domain's own rules and internal/boundaries

### 7.1 Claimed in CLAUDE.md but not enforced; two are broken
- **"No `time.Now()` or `uuid.New()` outside app."** Nothing enforces it, and it is broken:
  - `tools/mcp/mcp.go:105-113` has a `wallClock` fallback (the root does pass a clock);
  - `store/localfs/artifact.go:229` names temp files from `time.Now().UnixNano()`.
- **"Tests never sleep."** Broken; see 2.6.
- **Held, but unenforced:** "No math/rand in a tool", "no fmt.Println outside CLI" and "no feature-specific field on domain.Step".
- **Confirmed:** by grep; `go test ./internal/boundaries/` is ok.
- **Severity:** untested promise.
- **Fix:** add AST checks for `time.Now`, `uuid.New*`, `time.Sleep` and `math/rand` outside the root, cli and test helpers. Use the injected IDs in localfs.

### 7.2 Holes in the layering table
- **Code:** in `internal/boundaries/boundaries_test.go`:
  - `allowed["module"]` lets the `module` package import any `module/<name>`, because of the `under()` prefix match, and `TestModulesStayApart` skips it.
  - `store/routed` has no entry, so it is unconstrained, although CLAUDE.md says a kernel store imports only domain.

  Both hold today.
- **Confirmed:** by reading.
- **Severity:** untested promise.
- **Fix:** give `"module"` the exact set `{"domain"}`, and add `"store/routed": {"domain"}` to the table and to the list of packages that must exist.

### 7.3 The domain checks cover only package `domain` and only the exact import `"os"`
- **Code:** `internal/boundaries/domain_test.go:19` and `context_test.go:31` read `domain/` alone.
  - `domain/coordtest/stress/run.go:54-66` reads `os.Getenv("ARBOR_STRESS_*")`.
  - `domain/coordtest/stress/known.go:16` declares `var KnownViolations = map[string]string{}`, an exported mutable variable.
  - `os/exec` or `syscall` would also pass the check.
- **Confirmed:** by reading.
- **Severity:** nit (CLAUDE.md is ambiguous about subpackages).
- **Fix:** narrow the wording to package `domain`, or walk the subpackages with explicit exemptions.

### 7.4 CLAUDE.md omits `module/console` from the import exceptions
- **Code:** the boundaries test allows `"module/console": {"domain","module","jsonmerge"}`. CLAUDE.md lists the exceptions for artifacts, outbound, schedules and evals only, so "change the test and this list together" is already out of step.
- **Confirmed:** by reading.
- **Severity:** inconsistency.
- **Fix:** add `module/console` to CLAUDE.md.

---

## The three to fix first

1. **2.1, a refused commit loops forever.** It is unbounded spending of model calls on the kernel's hottest path. The `max_retries` backstop exists to prevent exactly this, and it silently never fires; the ledger even misreports the cause as `lease_lost`. The fix is small and local to `runtime/turn.go`.
2. **2.2, a re-hosted resident holds its lease forever.** It is the one crash path that leaves an actor stuck until a human restarts the node, and it defeats the watchdog's documented "expires by TTL" fallback. The fix is a guard in `renewable` or a bounded wait in `hostAlone`.
3. **6.1, `admin:read` reads ledgers through compare and archive_file.** It breaches one of the three floors ("a ledger is private") for a scope documented as not covering ledgers, and it is a two-line change to the route table. Close it before any deployment hands out `admin:read` alone.

Next in line: 1.1 (Postgres silently truncates at 1000 rows and fork depends on it), 3.1 (spend lost on purge) and 4.1 (ingress admission against latest).

Done.
