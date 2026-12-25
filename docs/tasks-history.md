# Arbor backlog, closed rows

The rows of `docs/tasks.md` that were closed, done, fixed or built when it was split (2026-11-20), word for word, under the headings they sat under; `docs/history.md` keeps the decisions and git the rest. A row closed later moves here from `docs/bugs.md` or `docs/roadmap.md`.

The backlog's preamble as it stood:

> Open work only, grouped by layer (the kernel, the standard library, middleware, the catalog and directory, the application), one or two sentences per item, each with its source:
> a design document's status section, a live report's defect id, or a known cost named
> in `docs/model.md`. Finished work is not kept here; `docs/history.md` keeps the
> decisions and git keeps the rest. Console work is not kept here either: the console is
> being rebuilt in a session of its own, and every runtime change it must follow is
> recorded in `docs/console-handoff/`, a file per change (`docs/console-handoff.md` holds the
> entries before 2026-11-14 and the rule). Reorder here, nowhere else.

## Across the layers (the backlog's opening rows)

- (closed 2026-11-20 by design, the coordinator's ruling: the partition is the app's tenant key and unbounded, and `telemetry.Dims` refuses unbounded dimensions as it refuses session and agent ids, so no series carries it; a tenant's usage and cost are read from the ledger and the meter, the read the row on usage beyond one `FindSessions` pass names; spans and log lines keep `session.partition`) **P2 gap (the telemetry read side, 2026-11-10).** No metric carries `session.partition`, so a
  series cannot be filtered by it.
- (closed 2026-11-20 by the coordinator: nothing of its list is left; what `docs/console-handoff.md` still lists as not served is held by the rows that name it (chat attachments, a series by partition, the committing node on a step, the actor's whole-life inbox and outbox counts, `view/compare`), and a purged session's spend by actor, model, tool or partition is kept in the handoff alone) **P1 feature.** **Console views, the pages' projections** (`docs/2026-11-08-design-console-views.md`, 2026-11-08): the
  page-level views the console's stamped cards read, one call per page under the `view` segment, as
  higher-order use cases over the domain's. Built 2026-11-09 (`009306cf`, the console agent's handoff
  of that day): the session's `view/overview` and `view/topology`, the environment's `views/home` and
  `views/attention` (dead letters across sessions, failing schedules, open breakers, node warnings
  with a first-seen time, a store reachability probe), the app's `view/overview`, the session read's
  eight missing fields, the quality views (§4.1). Left: the app's `view/sessions`, `deployments`,
  `revisions` and its children, `settings`, `spend` (the catalog views of `20d2cb5f` re-homed under
  them); the environment's `views/apps`, `spend`, `nodes`, `settings`; the session's `view/ledger`
  with the trace by step, `chat`, `diagnostics`.
  The rest landed by 2026-11-10 (the third pass, the fix pass), and the console's two lists of
  what the views still lacked were worked through the same day in three waves (`a9b47620` H1 the
  reads that needed no kernel decision, `dfebd4ee` H3 the trace read and the metrics component,
  `docs/2026-11-10-design-telemetry-read.md`, `9d83531a` H2 the state per step, a step's facts written at the
  commit, spend that outlives a purge, per-key staging authors); `docs/console-handoff.md` opens with
  the index by page and what is still not served.

## Arbor stability, the current milestone

In the shape of `loa-docs/Tracking.md` (2026-11-14): what the milestone is done by, what is being built, what is
next in rank, what waits and why, what is finished. One line per task: an id never reused (`ST-n`), the task, its
size (S a day or less, M several days, L needs the owner's yes with an estimate), its owner, its status, and where
its detail is. The detail stays in the rows of "The kernel" below and in the documents they name; this section
copies none of it. The rows of "The kernel" were sorted by this shape on 2026-11-15 (ST-6): each open P1 and P2 has an
id (`K-n`) and a line under criterion 1 below; the finished ones are listed under Done.

### On deck (ranked)

- **ST-7.** The mutation sweep's survivors on the ten kernel files (criterion 6). M, `backend`, done 2026-11-15:
  the ten files are triaged (`runtime/turn.go` and `runtime/node.go` on 13 November; `runtime/dispatcher.go`,
  `runtime/policy.go`, `domain/agentstate.go`, `domain/meter.go`, `domain/binding.go` and `domain/step.go` in
  `docs/2026-11-15-report-mutation-triage-kernel-a.md`: 260 mutants classed, 179 killed by new tests, 8 already
  killed by tests written since, 54 equivalent, 15 cosmetic, 4 that no longer build; `domain/fork.go` in
  `docs/2026-11-15-report-mutation-triage-kernel-b.md`: 163 classed, 117 killed by new tests, 9 already killed,
  28 equivalent, 9 that no longer build; `store/memory/coordination.go` in
  `docs/2026-11-15-report-mutation-triage-kernel-c.md`: 293 classed, 151 killed by new tests (fifty contract
  cases green on memory, SQLite and Postgres, eight unit tests of the memory store's injectors), 12 already
  killed, 108 equivalent, 2 cosmetic, 6 that no longer build, 4 whose line is gone, 10 left with their reasons). The rule for "equivalent" (the coordinator's, 2026-11-15): only where the
  code itself makes the outcome the same; a reason that rests on a store's refusal names the contract case that
  pins it on the three stores (`domain/coordtest/downstream.go` holds the ones written for it). The findings are in
  "Found by the mutation sweep's triage (2026-11-13)" below: a commit with no live claim, four places where the
  stores differ, two notes on the fork rule.
  "Found by the mutation sweep's triage (2026-11-13)" below.
### Done

- **ST-6.** The kernel's rows sorted by this shape (2026-11-15; documents only; this pull request): 15 finished rows
  and decisions moved out to the subsection below, 48 open P1 and P2 rows given ids K-1 to K-48 with their table under
  criterion 1, P3 rows and rows not told apart from their evidence left as they were.
- **ST-12.** The wake path's explorer makes an actor closing: a terminate, its lost notice, a post after it and
  the close's commit as events; 680 orderings on the memory stores, 103 on each of SQLite and Postgres, a second
  walk; the promise for a closing actor as rows in `docs/wake-path.md` §9. No ordering failed. Four questions it
  left are a row at the head of "The kernel".
- **ST-15.** A fork's and an import's `out_pos` read one row an actor, with its plan test: pull request 282.
- **ST-14.** The Redis store's hash write as one script call; no transactional pipeline in the store: pull
  request 280.
- **ST-13.** A typed stream binding's read: measured (pull request 275), its cost and bound stated, the row P3,
  and a test that fails when anything but `domain.StreamBinding`, a fork's copy and the stores' row scans builds
  a binding with a stream target (`TestNothingMakesATypedStreamBindingUnannounced`): this pull request.
- **ST-5.** A row's `prev` written with the row (pull requests 268, 270, 272; the plan tests' package split, 273),
  and the upkeep of the pump's page planned (274), measured and not built (its step 4 closed as measured, no
  build: `docs/2026-11-15-report-pump-page-upkeep-measure.md`). The pump's page's P1 row stays open as a decision
  with the owner.
- **ST-11.** The runtime's two-node stress test's old failures, each with its cause (criterion 2): the same report.
- **ST-4.** The six untraced stress seeds and the data-race series, each traced (criteria 2 and 4):
  `docs/2026-11-15-report-stress-seeds-and-races.md`.
- **ST-3.** Long sessions: the oversized book bounded in memory (the gate and the shared flight, the counted
  estimate); its row is P2 and parked: pull request 265 and the one after it.
- **ST-2.** The runtime tests' tick waits for its consequence, 25 sites converted (criterion 5): pull request 263.
  The console's ask S24, `state` on held needs, and the needs lists cut at 50: pull request 264.
- **ST-1.** A purge's erase leaves a mark, and a trace store drops what arrives late: pull request 261.
- The wake path's Postgres setup ends when a connection is refused, and its relays are admitted by the server's
  connection limit (criterion 5): pull request 252.
- A commit reads only the messages it names: pull request 227.
- The plan tests in a package of their own: pull request 223.
- A held call takes one answer: pull request 213.
- A node warns of a Postgres nobody maintains: pull request 197.
- Every procedure that reads a table runs with sequential scans off: pull request 193.
- Three runtime tests that acted before the node's goroutine had made its call: pull requests 192, 203, 210.
- The stress harness's false alarms: pull request 186.

### Finished kernel rows, moved out by ST-6 (2026-11-15)

- K-9, a renewal carrying an older time: the row's premise was wrong (every store sets the expiry from the
  renewal's own time, so an older time shortens the lease); pinned on all three stores, with another node's claim
  past the shortened expiry granted at a higher epoch, by `ARenewalCarryingAnOlderTimeShortensTheLease`
  (`domain/coordtest/renewolder.go`): the probes' pull request.
- K-10, the inbox cap: held at the client door only (`conflict.inbox_full`), as `docs/model.md` says; a commit's
  sends, a timer, a retry wake, a bounce, a child's close event and report, a kill, a terminate, a fork's and an
  import's copies all land past it, and memory, SQLite and Postgres agree on each: `InboxCapByPath`
  (`domain/coordtest/inboxcap.go`; on SQLite not under the race detector, where filling the cap alone takes 5 s):
  the probes' pull request.
- K-38, the per-session ordering on Postgres: all 23 procedures that draw a position take the session's row
  first, or are called only by one that has, or create the session: `TestEveryProcedureThatDrawsAPositionTakesTheSessionRowFirst`
  (`store/postgres/sessionlock_test.go`), shown to fail on four mutations: the probes' pull request.
- K-35, a session's book assembled again from scratch on every write: the assembler's steps 1 to 6 (pull request
  249 and the commits before it; `docs/2026-11-13-design-activity-assembler.md` §9), shown by
  `TestTheWalkFoldOfANewWriteAllocatesForTheWrite` and `TestAForwardReadAllocatesForWhatIsNew`.
Each row's own text said it was done; each was checked against `origin/main` (the pull request, its test or its
symbol). The detail of each is in the document its row cited (`docs/read-write.md` §4.6 mostly), and in git.

- A SQLite prev that skipped a delivered row (P2 defect): pull request 270; its generated contract case, 272.
- A terminate to a closing or closed child left its live descendants open (P1 defect): pull request 161.
- A judged act has no position (P2 gap): closed by the state print, pull request 185.
- An act has no stable key (P2 question): `key` on every act of `view/activity`, pull request 183.
- Two nodes could run a turn of one actor at once (P1 defect): pull request 73, the margin corrected in 75.
- The pump's read of one session read every outbox row of the database on Postgres (P1 gap): pull request 136.
- A commit's check of what it consumes read the whole of `message` (P1): pull request 227.
- The sweeper's kept plan depended on the `agent` table's size (P1 gap): pull request 178.
- A tail's heal read every outbox row of the database past its cursor (P1 gap): pull request 142.
- `_deliver` scanned the whole outbox for a commit of a session with an actor-target binding (P1 gap): pull
  request 139.
- `outside_since` read every outbox row past `p_after` (P2 gap): pull request 139.
- The backlog read's `others` step read the actor's whole outbox (P1 bug): pull request 139.
- Every id column has its key's collation (P2 hygiene): pull request 139.
- A filtered caller never gets the cached book (P2 test owed, struck through): pull request 208.

#### Decisions recorded in kernel rows

- `outbox_unpumped_idx (created_at)` dropped, since no plan reads it (P1 decision, the coordinator's, 2026-11-13):
  pull request 178; written in `docs/read-write.md` §4.6 and in the comment beside `outbox_unpumped_pos_idx` in
  `store/postgres/sql/001_schema.sql`.

## The kernel

- (closed 2026-12-16 by the forward merge of `store-fixes` into `main`: pull request 893, the import records its origin, the erase finds sessions by it, quality deletes its partition, a purge tells every module through `session_purged`, and retention reports `KeysError`) **F-6, P1 bug (2026-12-15, the copy and erase sweep; `backend`; the cure is in progress on `store-fixes`, branches
  `erase-by-origin` and `erase-quality`, and the row closes when it flows forward to `main`).** **A partition's erase
  misses the sessions imported from its archives, and the quality module keeps rows and files of the partition.**
  `PlanImport` clears the session's partition twice (`domain/import.go:497` on the source, `:509` on the plan), and
  `ErasePartition` finds sessions only by `SessionFilter{App, Partition}` (`usecase/erase_partition.go:238`), so an
  import of a partition's archive, whole or a prefix (every quality replay is one), is never found by that
  partition's erase and its ledger outlives it. A fork keeps its origin's partition (`domain/fork.go:696`), so forks
  are erased with it; imports are the hole. The quality module implements no `DeletePartition` (only artifacts,
  memory and connections do): a kept case still holds the partition's prefix file under `quality.Home(app)` (a full
  archive file cut at a point, named by its SHA-256) and `Case.Transcript` (up to 64 KiB of the original's text), and
  its grades and matches name the session. All stores, and the quality module on every store. The smallest red: open a
  session in partition p, close and archive it, import the archive, capture a quality case from it, `ErasePartition`;
  the import and the case are still there. The cure under way (the coordinator's ruling): the import records its
  origin partition and the erase also finds sessions by it, and the quality module gets `DeletePartition` with the
  case's origin recorded. It carries G-13's residue: retention's purge drops `KeysError` (`usecase/purge_session.go:412`),
  so the sweep never reports keys that stayed. Priority P1 until it is cured.
- (closed 2026-12-16 by the forward merge of `store-fixes` into `main`: pull request 893, a partition's erase pauses the schedules that fire into it, `schedules_paused`, until an operator resumes them) **P3 gap (2026-12-15, the erase inventory; `backend`).** **A schedule fires into a partition after its erase.** A
  schedule's partition lives in the app's settings (`schedule.<name>`, `domain/settings.go`), and the schedules
  module has no `DeletePartition`, so the erase neither removes nor pauses it. While the erase runs
  `MarkPartitionErasing` (`usecase/erase_partition.go:225`) refuses `CreateSession` into the partition in the write
  that would store the row, `conflict.partition_erasing`, retryable (`domain/coordination.go:511`); the mark lasts
  `ErasingMarkFor` (5 minutes, `:121`), renewed before every listing, purge, module and secret step, and cleared on
  every path when the erase ends (`:145-152`), and a crashed erase's lapses at its until. The fire is a failure the
  module retries with backoff within its tick (`module/schedules/module.go:23`), so a tick that falls inside the erase
  is refused and one after it succeeds: the schedule's next firing opens a session in the erased partition and
  recreates it. The schedule's `last_session`, each firing's `session` id and its error text stay (opaque ids, a
  bounded few per schedule). Decide whether an erase pauses the schedules that name the partition.
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull request 871, the activity note carries its open state) **P2 gap (the coordinator, 2026-11-22; for the first store branch after `store-fixes` merges; `backend`).** **A claim
  of an actor whose activity has been open since far back rebuilds it from the actor's rows.** Every step carries its
  activity note (`domain.NoteActivity`, `{epoch, n, open}`, written at the commit, Activity stamping S2), which holds
  nothing a fork changes: a fork copies notes as they are and re-keys only entries and outbox payloads. So a claim
  whose actor's newest note says its activity is open rebuilds the open facts (the calls held, the children owed a
  report) from the actor's own ledger since the activity's first step (`domain.ReadActivity`), linear, about 8 µs a
  row: about 0.8 s at 100,000 rows of one open activity on SQLite and Postgres (0.9 s on memory), once a residency, at
  the claim, under the turn's watchdog (each page stamps the turn's progress). An idle actor's claim reads one page
  (0.6 ms). The cure: the fork re-keys a copied step's notes as it re-keys its entries (`domain.PlanFork` for the memory
  and SQLite stores; `fork_session`'s copy of `t.notes` in Postgres, a procedure change, hence the store branch), then
  the note carries the open state itself (the held calls' and the owed children's ids), and the claim of a long-open
  activity reads one page. Its cost: about 40 bytes a step for each id open (a supervisor waiting on 40 children,
  about 1.6 KB a step). Measured before and after on every store, with the fork's and the import's notes in the
  equal-acts hook.
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull requests 860 and 875) **K-88 P2 defect (ST-9's soak, 2026-12-14; `backend`; built on `store-fixes`, pull request 860, closes at its
  merge).** **Step commits deadlock on Postgres, and a burst outlasts the five retries.** The 24-hour soak on `main`
  at ea2bd5e5 (run st9-20261213T1556Z, the care app on Postgres and Valkey) logged `deadlock detected (SQLSTATE
  40P01)` all day at 12 to 44 an hour: commit retries 289 at attempt 1, 23 at 2, 4 at 3 and 4 at 4; `archive_session`
  212 at attempt 1 and 3 at 2; `renew_leases` 1. In one burst (2026-12-14 03:41:22 to 29Z) four commits gave up after
  five attempts (`conflict.store_retry`), each a `care:observer` agent's step 1 in a different session; all four were
  run again and finished (each next turn started at 03:41:29.43 and was final by 29.585), and nothing parked: a
  give-up commits a crash marker that consumes nothing, so the batch is delivered again on the next claim.
  **The cause, each cycle reproduced red before its cure** (`store/postgres/blobdeadlock_test.go`): A, a commit's
  `_blob_put` (FOR KEY SHARE, held, in the step's order) against an archive's `_remove_rows` (`ORDER BY sha FOR
  UPDATE`), one-blob commits joining through the tuple lock's queue (`TestBlobOrder_CommitAndArchiveNeverDeadlock`);
  B and C, `renew_leases` holding each agent row it renewed while it waited for the next, against a commit's
  ancestors and against the subtree walks and a commit's recipient and grant writes
  (`TestAgentOrder_CommitAndRenewNeverDeadlock`, `TestAgentOrder_TerminateAndRenewNeverDeadlock`); D, a closing
  commit's outcome blob put after its other blobs (`TestBlobOrder_ClosingCommitAndArchiveNeverDeadlock`); E,
  `import_session` putting in row order (`TestBlobOrder_ImportAndArchiveNeverDeadlock`). **The cure** (pull request
  860): one lock order for every locker of the kernel's rows, written at the head of
  `store/postgres/sql/002_procs.sql` ("THE LOCK ORDER (K-88)": the session row, then agent rows, then blobs last by
  sha), with the locker table in pull request 860's description. `commit_step` names its blobs by `_blob_sha` and
  puts them all at its end, once each, in sha order, the closing session's outcome included; `renew_leases` is a
  procedure that commits each row; `import_session` puts its blobs last in sha order. No row may name a blob the
  store does not hold (no foreign key says so): checked after every commit of the contract suite and the stress
  harness, `TestBlobInvariant_EdgeBodiesAreNamedAndPut`, and `TestForkAndArchiveLeaveNoDanglingBlob`. Measured: 0
  deadlocks in `TestBlobStress_*` (about 15,000 calls); the load test's commit p50 flat and p99 38.0 to 24.9 ms
  (pull request 860's figures). The cure restarts the store branch's count of nights. The next soak keeps Postgres's
  log (the soak kit's notes).
  **Corrected (2026-12-15, `backend`): pull request 860 said the schema check refuses a database with an old
  routine; it did not, except in one case.** `TestSchemaCheckPostgres_AnOldRoutineIsRefused` covers only an older
  routine with a different argument list, which sits beside the new one and which the check reports as an extra
  routine; the test never goes through a migrate, since its pool migrates before the old function is added. Not
  detected before pull request 875: a routine with the same name and arguments and another return type (the migrate
  stopped on SQLSTATE 42P13 with a raw internal error, some procedures already replaced), a routine whose kind
  changed (42809), and a routine whose body is older under the same signature. A node's open never applies
  `002_procs.sql`: `serve`, `node`, `run` and `dev watch` never migrate, and `arbor admin migrate` is the one command
  that does. So a node at that head would have run a database's older `commit_step`, `import_session` and `_blob_put`
  without a word, and K-88's deadlock would have come back. **Pull request 875 (open, into `store-fixes`) cures it:**
  a node's open refuses older bodies as `conflict.procedures_outdated`, naming `arbor admin migrate`, and a
  signature, table, column or index difference as `conflict.schema_outdated`, before any `CREATE OR REPLACE`. **A
  database migrated before K-88 must be migrated again with `arbor admin migrate`, or deleted, before a node at this
  head opens it.**
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull request 500) **K-78, P2 bug (2026-11-20, found by K-42's ruling 4; `backend`; the cure on the store branch).** **Built on `store-fixes`, PR 500 (`session_app_partition_created_idx`); closes when the branch merges to `main`, still open on `main`.** **On SQLite with no
  statistics, a partition's page of running sessions reads the app's sessions, not the partition's.**
  `FindSessions{App, Partition, Status: running}` plans `SEARCH s USING INDEX session_app_created_idx (app=?)`, the
  app's rows in creation order with the partition a filter, on a table never analyzed. With statistics, it seeks
  `session_app_partition_idx (app=? AND partition=?)`. The SQLite store never runs `ANALYZE`, so the first state is every
  SQLite node's. Measured (this machine, best of 20, one app of 200 partitions): 0.31 ms at 1,000 sessions, 2.6 ms at
  10,000 and 13.3 ms at 40,000 never analyzed, against 0.06 to 0.13 ms analyzed, linear in the app's sessions. The same
  statement is `partitionRefusal`'s (`usecase/create_session.go`), on every exclusive partition open and partition
  post, and `GetPartition`'s running session. Postgres seeks the partition's index in every state
  (`TestAPartitionsStateReadsThePartitionByItsIndex`). The cure is the statement's shape on SQLite (`INDEXED BY`, or
  an order the planner cannot take from `session_app_created_idx`), not statistics: whether the SQLite store runs
  `PRAGMA optimize` is K-24's question, the owner's (the coordinator, 2026-11-20). Its test is
  `TestAPartitionsStateSeeksThePartition`'s page in the state "young, never analyzed", which it skips until then.
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull request 583) (triaged 2026-11-16 (tsar): down to P3) **K-7.** **P3 gap in the stress harness (2026-11-13).** **Built on `store-fixes`, pull request 583 (held calls modelled, a kill during one generated, two invariants; generator 8); it closes when the branch merges to `main`, still open on `main`.** **A kill during a held call is not generated: the harness does not
  model held calls** (a step that holds a call, its answer, a kill between them). It is the second half of
  `docs/2026-11-12-plan-quality.md` Q2 and is built with it.
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull request 586) **P3 gap.** **Built on `store-fixes`, pull request 586 (the erase's erasing mark, `Sessions.MarkPartitionErasing`, the 45th method); it closes when the branch merges to `main`, still open on `main`.** **A session opened in a partition while it is erased is not erased** (F5): the erase
  lists, refuses while one runs, then purges; one opened mid-erase survives.
  **Narrowed 2026-11-21 (`cli`), not closed.** The erase lists, refuses a running session, purges, and repeats until a listing is empty (at most five rounds; past them `conflict.partition_opening`), so a session opened and ended during the erase is purged too. It cannot be proven closed: an open in a non-exclusive partition passes its checks (`partitionRefusal` does nothing there) and writes its row later (`Coord.CreateSession`), so one admitted before the last empty listing and written after it survives (`TestErasePartitionKeepsASessionWrittenAfterTheLastListing` pins that, to flip with the cure). The cure is an `erasing` mark on the partition that the open checks in the transaction that writes its row: a store change, for the store branch's next batch (the coordinator, 2026-11-21).
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull request 578, and pull request 667 for the figure that says when a bound left it short) **P3 gap (found closing W8, 2026-11-13; older than it).** **Activity's figures keep a session's first 10,000
  steps of the two-day window, where its own comment says the newest** (`usecase/activity.go`, `ActivitySteps`; the
  store's read cuts from the low end, by commit time before 2026-11-13 and by position since, which is the same end).
  A session with more than 10,000 steps in two days has its latest steps left out of the day's spend and turns, the
  ones a reader of today's figures wants. Wanted: the cut keeps the highest positions, with a test past the limit.
  **Built 2026-11-21 (`backend`, branch `store-activity-newest-steps`, into `store-fixes`).** `SnapshotQuery.StepLimit` keeps the highest positions, still read in position order, on every store and in `StepsOfRows` (the contract case `StepsAreReadByPosition`, past the limit, with and without a window, and on a ledger page); `session_steps` chooses the newest keys first and joins the blobs of those alone. The limit is a field (`EnvViews.ActivitySteps`, `ReadView.MaxSteps`; 0 = 10,000) so the use cases' tests use 5. `view/sessions` (`ReadView.sessions`, the same limit) had the same defect and is fixed too. **After that merge (the coordinator, 2026-11-23):** a figure the bound may leave short says so, a `truncated` mark read off a session's snapshot coming back full (its steps at the limit), with a console-handoff line. A cure in `usecase` that read the actors' ledgers back from their heads was built on pull request 667 and taken out of it, since the store's cure makes it a second read.
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull requests 497 and 499) (triaged 2026-11-16 (tsar): accepted, to build) **K-32.** **Built on `store-fixes`, PRs 497 (d: SQLite's age-bounded read takes the `prev` shortcut, about 27 to 2.6 ms) and 499 (a: `StreamQuery.Skip`, a sweep reads past a dead stream); closes when the branch merges to `main`, still open on `main`.** **P2 gap (found measuring the outage shape, 2026-11-13; `docs/read-write.md` §4.6).** **A backlog read that returns
  500 rows costs tens of milliseconds on both stores, and a recovery is paced by the sweep's tick.** On Postgres a read
  of 500 rows costs 17 to 41 ms whatever the index; the outbox's scan is under 1 ms of it, and most of the rest is
  matching each row to its stream binding (one lookup a row, the lateral over `binding`) and the `prev` chain. On SQLite
  the statement finds the same 500 in 1.4 to 6 ms, but the store's read that returns them costs 36 to 56 ms, main's and
  the sweeper's index's alike (each row's binding match, its `prev` and its decoding; about 8 ms of CPU a read, most in
  the `prev` search's page reads, the rest off the CPU and not broken down). The recovery of a 50,000-row backlog, at
  today's cost: 100 reads of 500; measured, a read of 500 (SQLite 47 to 54 ms, Postgres 26 to 41 ms, as built), a
  mark per row (`MarkDelivered`: SQLite 110 to 129 µs, Postgres 109 to 152 µs) and an append per row on the in-memory
  ephemeral store (about 1.1 µs, `TestMeasureMemoryStreamAppend`; Redis not measured); multiplied out, about 105 to
  120 ms a batch on SQLite and 80 to 120 ms on Postgres, so about 11 to 12 s and 8 to 12 s of work for the 100
  batches. The sweeper takes one batch of 500 a tick (`runtime/pump.go`, `Sweep`), and the tick is `SweepInterval`,
  whose default is ten poll intervals, 10 s (`runtime/node.go`: `PollInterval` 1 s, `SweepInterval = PollInterval *
  10`), so the recovery takes about 100 ticks, some 17 minutes of wall time, after the rows pass the repump age (60 s),
  for some 11 s of work; a session's own pump, after a commit of that session, drains that session's rows sooner. The
  store's contract promises the cross-session read in global position order (`domain.StreamQuery`: "in position
  order; a caller pages by asking again after the last position"), while its only caller, the sweeper, needs each
  stream's own order (`deliver` stops a stream at its first failure; `domain.BacklogOf` only counts); a per-stream
  order is what would let a recovery be read in parallel. Not changed here. Known with it: on Postgres a
  connection's first call of the sweeper's read after an `ANALYZE`, planned for its arguments on a small outbox,
  reads its page by an index of undelivered rows but scans the outbox sequentially in its `prev` step; the plan the
  connection keeps does not (`TestTheSweepersReadSeeksOnlyTheUndeliveredRows` asserts the page's part alone for that
  first call). `prev` is where the per-row cost is on both stores. When this row is taken, the read's time off the
  CPU on SQLite is broken down before a cure is proposed. Known since K-33's cure (pull request 297, 2026-11-15):
  the sweeper's pass now reads past a stream whose delivery fails, but ends after four batches in a row that
  delivered nothing (`sweepStallBatches`, `runtime/sweepdrain.go`), so a dead stream with more than 2,000 undelivered
  rows ahead of the other streams' rows, by position, still holds theirs until it recovers (500 before that change).
  The bound is kept because without it a stream store that is wholly down would have every node read its whole
  backlog each tick up to the pass's budget. The cure is the store's, not the runtime's: a read that skips a stream,
  or the per-stream order above.

  Left open at P2 as measured (the coordinator 2026-11-17): the remaining cost is each row's binding match and decoding;
  the cure would be a design change, a stream's binding resolved once per stream rather than per row, not built.

  Measured 2026-11-17 (`cli`, `TestMeasureK32PumpStates`, `TestMeasureK32SweeperStates` (`tests/load/measure_k32_states_test.go`),
  and, as they were, `TestMeasureSweeperBacklogShapeOnPostgres`, `TestMeasureSweeperBacklogShape`, `TestMeasureSweepDrain`),
  after pull requests 270 and 272: Postgres, a read returning 500 rows through `StreamBacklog` as built, autovacuum off on
  every table, "kept" a held connection that made 12 reads on the quiet database before the outage (no statistics), "none"
  planned afresh with no statistics, "analyzed" planned afresh after `ANALYZE`; median of runs of calls.

  | Read | Rows behind | Kept | None | Analyzed | Plan (all three) |
  |---|---|---|---|---|---|
  | pump's (one session, 1,000 positions, 600 own undelivered rows) | 9,000 delivered rows of others | 20.6 ms | 21.2 ms | 10.7 ms | `outbox_unpumped_agent_pos_idx` 500 rows, `ledger_blob_pkey` 500 |
  | pump's | 90,000 | 21.1 ms | 17.8 ms | 7.1 ms | same |
  | sweeper's (120 quiet sessions, outage of 50,000 delivered then N undelivered) | 5,000 | 12.5 ms | 12.3 ms | 12.4 ms | `outbox_unpumped_pos_idx` 500 rows, `ledger_blob_pkey` 500, one `outbox_pos_idx` read of 1 row per row for `prev` |
  | sweeper's | 50,000 | 12.6 ms | 12.2 ms | 12.2 ms | same |

  The plan is the same index in every state, at every size (the kept plan is no worse than a fresh one; statistics
  change the pump's time by a factor of two through its per-row statements, 1,512 statements a read without them and
  1,014 with, not through a scan). The cost is per row returned (about 25 to 40 µs a row: the binding match, the blob
  and the `prev` lookup, about 1,000 nested statements a read), not per row behind: 12.6 ms at 50,000 undelivered rows as
  at 5,000. The earlier cell table, re-run as is (`TestMeasureSweeperBacklogShapeOnPostgres`, 500 rows, as built):
  9.1 to 9.2 ms at 50,000 deliverable and 12.6 to 14.5 ms at 5,000 (+5,000 unbound), so 9 to 15 ms, below the 17 to 41 ms of
  2026-11-13. SQLite (`TestMeasureSweeperBacklogShape`, the store's read): 25.4 to 29.2 ms (was 36 to 56 ms), the
  statement alone 0.8 to 3.0 ms. The recovery (`TestMeasureSweepDrain`, 50,000 rows, 50 sessions): SQLite 2 passes, 5.9 s
  of work (longest pass 5.1 s); Postgres on miniredis 2 passes, 7.4 s (longest pass 5.0 s); the drain now takes a pass of
  about 5 s per Sweep call where the 2026-11-13 estimate was 100 ticks of 500 rows (why two passes carry 50,000 rows was not read). Who pays: the sweeper's read is the sweep's, background (every
  `SweepInterval`, 10 s), so a read of 12 ms of a 10 s tick is 0.1 percent of one connection; the pump's read is per commit
  that wrote for the outside, after the commit (`runtime/pump.go`; not read here whether a caller waits on it), 7 to 21 ms
  on Postgres and about 25 ms on SQLite when a session has 500 rows to deliver (the one-row case was not re-measured). Matters? No customer-visible cost at a reachable size: a burst of 500 rows to
  the outside costs the session's pump one 7 to 25 ms read.
  Broken down 2026-11-20 (`docs/2026-11-20-report-k32-backlog.md`): on SQLite the age bound alone forces the 500 `prev` statements (92 percent of a 23 to 27 ms read, no time off the CPU); the same read without the bound returns the identical entries in 2.2 to 3.2 ms.
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull request 587) **K-79, P2 gap (2026-11-20, found by K-34's plan tests; `backend`; a store fix for the store branch's next batch).** **Built on `store-fixes`, pull request 587 (SQLite's read past a head visits only what it returns); it closes when the branch merges to `main`, still open on `main`.** **The
  books' read past a head reads more than the rows past it on SQLite.** `LedgerSince` (a followed Ledger page polls it on
  every frame) seeks, never scans (`TestTheLedgerReadPastAHeadScansNoTable`, never analyzed and analyzed), but two of its
  reads visit rows they do not return. Read from the plans and counted on the test's seed (one session of 200 turns at a
  head 30 positions from its end, 100 sessions of 3 turns written after it), not timed: the message read
  (`session_id = ? AND (seq > ? OR processed_pos > ?)`, `store/sqlite/coordination.go`, `ledgerSince`) plans `SEARCH
  message USING INDEX message_session_idx (session_id=?)`, the `OR` keeping `seq` out of the index's range, so it visits
  all 402 of the session's messages to return 8, on every poll, however near the head; the outbox read (`pos > ? AND
  agent_id IN (SELECT id FROM agent WHERE session_id = ?)`) plans `SEARCH o USING INTEGER PRIMARY KEY (rowid>?)`, the
  positions past the head in every session with the session's agents filtered after (a bloom filter), 303 rows visited
  for the session's 3, in proportion to what the whole database wrote since the head. The event read seeks
  `ledger_event_session_idx (session_id=? AND pos>?)` here, but in a first probe (analyzed, the session written last) it
  planned the same database-wide `rowid>?` range. A cure, not designed: the message read as two seeks (`seq > ?` on
  `message_session_idx`, `processed_pos > ?` on an index by session), and the outbox's by the session's agents and
  position (`outbox_agent_pos_idx` is partial, `for_whom <> '@none'`, so it cannot serve every row). Postgres has its plan
  test (`store/postgres/plans/blob_readers_plan_test.go`).
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull request 582) **P3 gap (held calls, 2026-11-14; `docs/held-calls.md` H5, its "Left").** **Built on `store-fixes`, pull request 582 (`Message.IfLedgerHead`, refused `conflict.actor_moved`); it closes when the branch merges to `main`, still open on `main`.** **An answer posted while the call's
  timeout decides it can land and be dropped.** The door reads the steps since the hold, then inserts; a decision
  by the timeout wake committed between the two lands the answer (202) and the loop drops it as stale. Closing it
  needs the door's read and the insert in one store transaction, or the insert refusing a message to a call whose
  record a later step cleared: a store change: the second, built on the branch.
- (closed 2026-12-14 by pull request 851, the coordinator's merge word: the default id is `<host>-<pid>-<8 random hex>`; a configured id shared by two processes stays open as K-87) **K-86 P2 defect (ST-19's guess 4, 2026-12-14; `backend`).** **Two live processes under one node id each take
  the other's live leases.** A node's id is `--node-id` or `ARBOR_NODE_ID` (`cli/commands.go`), dev's
  `dev-<project>` (`cli/dev.go`), and by default was `<host>-<pid>` (`app.go`); nothing at boot checks whether an id
  is live. Three ways to share one: two containers on the host's network (both run as pid 1 under the host's
  hostname, so both defaulted to `<host>-1`), a fixed `ARBOR_NODE_ID` carried into a second replica or a restart
  while the old process still runs, and two `arbor dev watch` of one project on one database. What the stores check:
  `claim_agent` refuses a live lease only when `lease_holder <> p_node`, so a claim under the holder's own id takes a
  live lease at once, bumps the epoch and raises no evict (the memory and SQLite stores the same); `renew_leases`
  matches `lease_holder = p_node` alone, so the first process's renewals keep succeeding and its lapse and zombie
  verdict never fire; `commit_step` locks the agent's row and refuses an epoch not the current one. What still
  holds: one writer per epoch (each epoch is minted by one claim and returned only to its caller; the loser's next
  commit is refused stale, `testCommitFence`), so no message is consumed twice and the ledger is never written twice.
  The cost: a work notice lets the second process claim an actor the first holds mid-turn, and the first's next
  re-claim takes it back the same way, so both are in a turn of one actor with no time bound, turns are run twice
  (a tool call's outside effects with them) and a busy actor can stall. **The default's part is cured** on `main`
  (the coordinator's ruling, 2026-12-14): the default is `<host>-<pid>-<8 random hex>` (`node_id.go`,
  `TestTwoNodesOnOneHostAndPidGetDifferentIDs`); the configured id's part is K-87. Closed by pull request 851.
- (closed 2026-12-14 by the coordinator's ruling: the cure, pull request 827, its contract case on memory, Redis and Valkey, and the hour's measure are on `main` and on `store-fixes`; criterion 9's sentinel day will confirm it under a schedule) **K-85, P2 bug (2026-12-13, found reading for criterion 9, ST-17; `backend`; in criterion 1, the coordinator
  2026-12-13; cured on `main` now, the coordinator's ruling of 2026-12-13, so the branch's nightlies run behind it;
  measured).** **A single node's ephemeral store never forgot a key nobody reads again.** A node on SQLite opens the
  memory ephemeral store (`app.go`, `openStores`, `--ephemeral memory`), which evaluated a key's TTL only when the key
  was read again or deleted (`store/memory/ephemeral.go`: `liveStream`, `liveHash` and `Get` dropped an expired key;
  nothing swept).
  - **The design it broke** (READ): the kernel's ephemeral keys live by their TTL, and a session's purge deletes
    them.
    - The keys are an agent's outbox stream and deltas (`StreamTTL`, 1 h), and a turn's context (the agent's
      remaining lifetime).
    - A close or an archive leaves them to their TTL, so a late reader can still read a stream's tail.
    - The purge deletes them (`usecase/purge_session.go`, `removeKeys`, twice).
    - On Redis and Valkey the server expires them; the memory store broke the TTL half. With the default retention
      (archive after 14 days, purge never), a single node's finished sessions' keys stayed for the node's life.
    - The cure keeps to that half.
  - **Measured before the cure** (RAN, `tests/load/measure_k85_ephemeral_test.go`, build tag `load`): one node on
    SQLite with the memory store, the scripted model and the injected clock, 300 sessions over a simulated hour (3
    turns each, then terminated).
    - The store held 903 keys at the hour, 3.01 a finished session, about 4.2 KB each in this fixture's short
      replies; real replies are larger.
    - With the clock moved 3 h past the streams' TTL and five more sessions' calls, it still held 918: nothing was
      released.
  - **The cure** (`store/memory/ephemeral.go`): an expiry index ordered by due instant, and a bounded sweep.
    - The sweep runs at the start of every call that passes a `now`, the clock the node runs on: the node calls the
      store all the time, so no timer, goroutine or wall clock of its own.
    - It looks at no more than 64 index entries a call and never walks the maps.
    - An entry of a key since deleted or replaced is discarded; one of a key rewritten with a later TTL moves to it.
    - A swept key signals no waiter, as `Del` does.
  - **The contract** (`ephemeraltest`'s `ExpiredKeysAreForgottenUnread`): a stream, a hash and a value written with a
    TTL, never read, and the clock advanced past it are gone from the store's count after unrelated calls, while a
    key with no TTL stays. It runs on memory, on Redis (miniredis) and on Valkey through the clock bridge, where it
    passes by the server's own expiry.
    - The store's count is a probe each store offers (`ephemeraltest.Counter`), forwarded by the timed and chaos
      wrappers.
    - `store/memory`'s own tests hold the 64-a-call bound and the stale entries.
  - **Measured after** (RAN, the same test):
    - At the hour: 902 keys, the TTLs not yet due.
    - 3 h on: 317. The 305 context keys outlive the streams by design, living the agent's remaining lifetime.
    - 36 h further: 17, the last sessions' keys and the node's own streams.
    - The heap barely moves, since the node's SQLite rows are most of it; the key and byte counts are the proof.
- (closed 2026-11-23 by `backend`, the coordinator's word: built, `TestWakePathClosingParentOrderings`, 88 orderings of a child whose parent another node holds, the parent's terminate or own close reaching it at each of the first set's points; every one lands in the child's own terminate row; `docs/wake-path.md` §9.3 C13 and §9.5) **P3 gap (2026-11-16, with K-5).** **The wake-path explorer does not reach a closing parent with children**: it
  would need a second actor with its own events and the parent's subtree walk. Noted in `docs/wake-path.md` §9.
- (closed 2026-11-23 by `backend`, the coordinator's word: built, `TestForgedBundleReachesNoMCPToolItsManifestDoesNotSelect` (an MCP server of the tools file, its tool reached with the selector and never without; red with every source handed every tool) and `TestForgedBundleReachesArborNodeOnlyWithinItsPolicy` (another app's sessions auth.forbidden.capability, a write without its scope auth.forbidden, neither reaching a use case; red with the scope check removed)) **P3 hygiene.** **The forged bundle's MCP path is untested** (the forged-bundle pass, 2026-11-14, `docs/2026-11-14-report-sdk-type-rules-survey.md`): `TestForgedBundleReachesNoToolItsManifestDoesNotSelect` proves a manifest that drops its `.tools()` selector reaches no tool of a static source; no MCP server is configured in it, so the MCP source's tools stand on the selector's own test (every source is handed the same selectors, `loop/loop.go` buildTools). Also untested from a forged bundle: `arbor:node`'s policy (`capabilities["arbor:node"]`: scopes, apps) beyond the import's refusal.


- (closed 2026-11-23 by `backend`, the coordinator's word: measured, RAN, `TestMeasureOwnCloseOnANode`, one node, 3 runs a store: with `ClaimDelayBase` 0 the 100-child close is unchanged (memory 320 to 329 ms, SQLite 697 to 699, Postgres 673 to 705, against 322 to 328, 684 to 714, 636 to 688), since the children are not resident and the delay is per resident: the hint's share is nil. The time was the policy's 300 ms debounce, which a closing actor now skips (pull request of 2026-11-23, `closing-no-linger`): 34 to 38, 389 to 392, 328 to 370 ms) **P3, S (2026-11-16, with K-5).** **The notices of a cascaded close carry no node hint** (each child's own
  lease holder, empty for a child no node holds), so the node that committed the close claims each child after
  the delay a notice not hinted at it takes (`ClaimDelayBase` times its residents), where a spawn's boot notice
  carries the committing node. By reading, the hint should be the committing node; not changed, and its share
  of the second it takes 100 children to close is not measured apart from the claims' own.
- (closed 2026-11-23 by `backend`, the coordinator's word: each now has a test, red under the triage's mutant: `TestAResidentLostBeforeItsTurnStartsRunsNoTurn` (through a new hook, `turnStarting`, before `runTurn`'s lock; a focused test, the explorer's orderings not extended), `TestAThreeEpochResumeReadsOnlyItsOwnEpochsMarker`, `TestAResidentWhoseAskFailsTwiceAsksAgainAtTheNextTick`, `TestASendsSpeakerAndBodyAreShapedAtTheCommit`, `TestADeltaCarriesTheEpochInDecimalFromEpochTen`; and the dead code removed, `Node.wait` and `errUnregistered`, the latter READ: every unregister runs on the host's goroutine after `runTurn` has returned and cancelled its context) **P3 gap.** Left untested by the triage, each needing more than a test file: a lease lost between the
  claim and the turn's start (wants a hook; the wake path's explorer is its place); a resume across three
  epochs; two store failures in a row while holding; the speaker stamped on facts and outbox bodies; the
  delta stream's epoch from epoch 9 on. And dead code to remove: `Node.wait` has no caller, and
  `errUnregistered` is never the cancel cause of a live turn.

- (closed 2026-11-23 by `backend`, the coordinator's word: built, the grace waited on the root's timers (`WithTimers`, `graceFor` in `lifecycle.go`; ten seconds kept), and `TestRunClosesTheStoresWhenTheGraceRunsOutAndNotBefore` (`shutdown_order_test.go`) runs it out with a stuck poll and no wall-clock wait, red with the grace back on `context.WithTimeout` and with the stores closed before the wait) **P3 gap.** **The shutdown's grace has no test seam** (found 2026-11-11, pinning the root's
  shutdown order). `TestRunClosesTheStoresOnlyAfterTheNodeStopped` holds that the stores close
  after the node has stopped and that nothing calls the kernel's store after; that they close only
  after the components' grace is untested, since `shutdownGrace` (`lifecycle.go`, ten seconds) is a
  constant behind a real `context.WithTimeout`. The seam: the grace as a value of the app (an
  option, as the clock and the timers are), waited on the injected timers, so a test can let it
  run out without a wall-clock wait and assert the stores close then and not before.
- (closed 2026-11-23 by `backend`, the coordinator's word: built by pull request 681, a fork and an import start each actor from its state at the point (`domain.StatesAt`, `ActorStateAt`, `StatesForFork`; `Archive.Prefix` per actor), red before and green after on every store; the noted-hash gap it found closed by pull request 685 (`keepState`). No contaminated result: the play node held no case, benchmark or experiment at the fix (2026-11-23, read only, all 26 apps); older databases are pre-release data, not relied on) **P1 bug (2026-11-23, found tracing a flake of `TestQualityEntitiesThroughTheRoutes`; `backend`; the coordinator's class).** **A
  fork, and a case's replay, start each actor from its state as it was later, not at the point.** READ:
  `domain.PlanFork` rebuilds a copied actor's status from the rows at the point, but its state is `a.State`, the
  origin's current one, unless `ForkCmd.States` names it (`domain/fork.go`, the copied actors; Postgres'
  `fork_session` the same, `p_states ->> id` else `v_a.state`). No caller fills `States`: the fork use case hands an
  empty map (`usecase/fork_session.go`) and an import none (`domain.PlanImport`), and an archive's prefix carries its
  actors "as they are" (`domain.Archive.Prefix`). `States`' own comment says why: "agent state is a snapshot, not
  journaled per step", true before H1 and not since (every step's `arbor.state` note carries its hash, the documents
  are kept by hash in the session's home, and an archive carries every document its kept steps name). RAN: a counter
  actor cut at 1 and run on to 3, forked at the cut, holds 3 and answers its next message 4; the archive cut at the
  point, imported (a case's prefix becoming its replay), the same; red on memory, SQLite and Postgres
  (`scnForkStartsFromTheActorsStateAtThePoint`, `scnAnImportedPrefixStartsFromTheActorsStateAtThePoint`, on branch
  `fork-state-at-point`, landing with the cure). **What it touches:** every fork of a session that ran on past its
  point, and every case captured from a session that ran on past its point before the capture: the replay starts from
  later state, so the quality module's runs, grades and experiments over such cases may be contaminated, and their
  results are not trustworthy where the origin ran on after the capture. **The order (the coordinator):** the red
  tests, then the cure, then the prefix's binding clamp (the flake's own cause, built on `archive-bytes-flake`, not
  pushed). **The cure (M):** each copied actor's state is the document of its last step at or before the point (its
  `arbor.state` hash), from the session's home for a fork and from the archive's documents for an import; an actor
  with no step by the point keeps its boot state; a missing document refuses the fork or the import (never the
  current state as a fallback), with a code naming the actor and the hash. No archive format change: the archive
  carries the documents already. **Finding the contaminated cases:** a case whose prefix carries, for an actor, a
  state whose hash is not the hash of that actor's last step at or before the case's point was captured from later
  state; a read-only check can list them (each case's prefix, its actors, the hashes), marking nothing until the
  owner says.



- (closed 2026-11-23 by `backend`, stale, RAN: each of the three now fails with its stamp or filter removed. `TestCheckpointStampsActivity` with the checkpoint's stamp gone, `TestDeltasAndCommitsStampActivity` with the delta's or the commit's ("no stall: the delta reset the window"), three runs each; since the tick handle (1cb4ba56, 2026-11-14) its `Fire` waits for the watchdog's pass. `TestAnInterruptTurnListensAndItsBatchDoesNotSignal` with `fresh`'s batch filter gone, five runs ("only the new message signals")) **P3 gap.** Two existing tests assert less than they appear to (`TestCheckpointStampsActivity`,
  `TestDeltasAndCommitsStampActivity`): each checks that the watchdog has not cancelled the turn right
  after firing its timer, before the watchdog has read it, so each passes with the stamp removed. The
  three stamps are now covered through the renewal (`runtime/activity_renewal_test.go`); the two tests
  should wait for the watchdog's read. `TestAnInterruptTurnListensAndItsBatchDoesNotSignal` has the same
  shape.

- (closed 2026-11-23 by `backend`, branch `p3-gaps`: both now tested for a lapsed lease. `TestALapsedLeaseInterruptsTheActorsTypeScript` (root): a TypeScript actor that spins forever, its renewals refused until the node gives it up, is interrupted and its message's next turn runs (with the VM's interrupt disabled the test hangs); a Go call that ignores its context is the re-host tests', `TestAReHostThatGaveUpLeavesTheWaitToTheNextHost` and its siblings, whose stuck step ignores its context under a lapsed lease) **P3 gap.** **A node giving up an actor interrupts TypeScript where it stands**, so an app's code
  cannot ignore its cancellation; WAKE-4's residue is a Go tool whose `Call` ignores its context.
  Nothing tests either for a lapsed lease.

- (closed 2026-11-23 by `backend`, branch `p3-gaps`: the re-host's renewal has the tick's deadline, `renewDeadline`; `TestAReHostsRenewalThatHangsEndsAtTheTicksDeadline`, red without it) **P3 gap.** **`hostAlone`'s own renewal has no deadline** (2026-11-12): a re-host's one renewal, made once
  its previous host has left, runs without the deadline the renewal tick's has (LeaseTTL/12).

- (closed 2026-11-21 with pull request 574: heldChecks' closed-actor clauses shown on every store by scripted calls, the clients' kills logged and checked, the contract case of a closing step or a parent's kill; SQLite's per-push seeds measured and kept) (triaged 2026-11-16 (tsar): down to P3) **K-8.** **P3 gaps in the concurrent stress mode's lease checks (2026-11-13; `concurrent.go`, `heldChecks`).** RenewHeld's
  clause for a closed actor is shown to catch a store only on memory and only with two breaks at once (a close
  already clears the holder, so dropping the closed filter alone changes nothing): on SQLite and Postgres it is
  argued, not shown. The clients' kills and terminates are not in the call log, so a renewal of an actor closed that
  way is not checked. And SQLite's per-push run is one seed, so its counts of the concurrent situations move with
  the scheduler (the commit fenced by another node's claim was seen as low as 1).
- (closed 2026-11-21 with pull requests 571 and 574: the eight situations named, counted and directed, 571; with K-8's) (triaged 2026-11-16 (tsar): down to P3) **K-6.** **P3 gaps in the stress harness (found naming its situations, 2026-11-13; `domain/coordtest/stress/cover.go`).**
  **Situations the invariants exist for that the generator does not count**, so nothing says a run reached them:
  `RefusedChangesNothing`'s illegal classes one by one; `DeleteTouchesNoOtherSession` with a second session holding
  rows; `ForkCopiesItsOrigin` for a fork born closed; `LifecycleCallsOwedOrAcked` with `session_forked` owed;
  `DeliveredExactlyOnce` for session-fact and forest bindings; `CapsFireOnce` at the subtree and session scopes;
  `ClosingCloses` through `TerminateSession`; the concurrent mode's `ArchiveIsWhatAFollowerRead`. Each becomes a
  named situation the per-push `coverage` subtest asserts, with the generator directed at it.
- (closed 2026-11-21 with pull request 565: a fed answer goes in under the fork's call's answer id, `usecase.CallAnswerID`; one that landed first stops the feed, naming the call and the answerer) **P3 gap (held calls, 2026-11-14; `docs/held-calls.md` H28).** **A replay's feed puts answers into a fork past
  the door.** `usecase.FeedReplay` inserts the origin's answers under minted ids, so the one-answer rule (H1,
  `usecase.CallAnswerID`) does not hold inside a fork: a person answering a fork's call while a fed answer is
  pending lands a second message, which the holder ignores. If ever wanted: feed an answer under
  `usecase.CallAnswerID(to, mine[n])` (the fork's own held call, its wake read from the fork's state, which the feed
  already reads as `snap`), so the fork's door dedupes and compares as the origin's does; no store change.
- (closed 2026-11-21 with pull request 551: a crash its marker could not record waits on the node, the resident keeping its lease, `domain.OpenTurnBackoff` of such crashes in a row, a warning naming the actor; `TestACrashItsMarkerCouldNotRecordWaitsTheBackoffOnTheNode`) **P3 gap.** **A total commit outage still re-runs the turn every poll** (the review pass, `docs/2026-11-08-report-refactor-review.md` §2.1): a refused step commit is a crash with its marker, so `max_retries` bounds it, but when the store refuses the marker too nothing can be recorded and the turn re-runs until the store answers. No durable bound exists without a write; a node-local backoff per actor would slow it. Decide whether it matters.
- (closed 2026-11-20 with pull request 515: the SQLite plan tests asked for, `TestTheLedgerReadPastAHeadScansNoTable`, the message, outbox, event and step reads past a head, never analyzed and analyzed, no scan of any table; what the plans read past the rows they return is K-79) **K-34.** **P2 question (to `backend`, 2026-11-14; console ask S17, `docs/console-handoff.md` of that day).** **A followed
  Ledger page makes the books' read past a head the hot path.** `view/ledger?after=` is polled on every `ledger` or
  `agent` frame, and on a book at an older head it reads `LedgerSince` past that head (`usecase/session_activity_books.go`,
  `ledgerBook`). Wanted: plan tests of that read on SQLite and Postgres at a large session's head, in particular
  SQLite's message read (`session_id = ? AND (seq > ? OR processed_pos > ?)`, `store/sqlite/coordination.go:1968`) and
  its outbox read (`pos > ? AND agent_id IN (SELECT id FROM agent WHERE session_id = ?)`, `:1983`), whose index cover
  was not confirmed.
  **The stale pass (2026-11-20).** Postgres has its plan test of `LedgerSince` (`store/postgres/plans/blob_readers_plan_test.go`); SQLite still has no EXPLAIN test of the message or the outbox read, now at `store/sqlite/coordination.go` 2240 and 2255.
- **K-52.** **P2 gap, partly finished (the same report; the down server closed by pull request 296, the cancelled blocking read open).** **A down Redis costs a node about 1.5 s a call**: the client's defaults
  retry three times and dial five times a connection; 14 calls against a stopped server took 20.8 s, and 0.03 s
  with no retry and one dial. `openRedis` (`external.go`) uses the defaults, and a cancelled context does not end
  a call the server is holding: it returns at the client's read timeout (5.0 s). Wanted: the node's client set so
  a down server is refused at once as `unavailable` and a done context ends the wait. S; the node's client, with
  K-49.
  **Built 2026-11-15 (ST-16 step 2, pull request 296)**: the client's options are stated: no retry of a command, one
  dial a connection (20 dials and 1.7 s a call before, 1 dial after), dial, read and write timeouts. What the
  options cannot do: a blocking read whose reply never comes returns only after its block plus ten seconds (the
  client's rule); a cancel of a read parked on a healthy server ends within the store's own 250 ms slice. Doing
  better is a change in `store/redis`: with K-51, in the store window. That remainder is what keeps this row open
  (`TestRedisClient_ADownServerIsRefusedAfterOneDial` holds the part that is closed).
  **The remainder cured 2026-11-16 (pull request 344).** Each slice of a blocking read runs under a deadline of
  its own, the slice and two seconds (`BlockedReadBound`, 2.25 s): a reply the server holds ends the call there
  as `unavailable`, where the client's own rule was the block plus ten seconds, and the connection is discarded;
  a cancel on a healthy server still ends within one slice. Shown on a real server with its clients paused,
  by the deadline the store set on the socket, never by a time.
- **K-53.** **P2 gap, closed 2026-11-15 (pull request 296; first written as P3 from the same report, inferred from the code, not run).** **An `AppendStream` with an automatic id,
  retried after its reply was lost, would append twice**: a call whose connection is cut after the server
  received it is applied and reported `unavailable` (shown for the hash write, which is idempotent). An explicit
  id is fenced by the stream. To show first, on the real server's cut-after-write fault.
  **Shown 2026-11-15 (ST-16 step 2): it is real, so P2, and fixed with K-52 (pull request 296).** With the connection cut
  after the server received the command, an automatic-id append returned no error and the stream held TWO
  entries, on a single server (the client's retries) and again on a cluster (the cluster client's own retry
  loop, beside `MaxRetries`); an explicit id gave one entry and a misleading `conflict.stream_id`. Four callers
  append with an automatic id: the turn's live stream, the activity stream, the fleet's traces and series. Now
  one entry and `unavailable` in both: no client retry, and on a cluster a hook that marks every command
  no-retry, which keeps `MOVED` and `ASK` redirects. The cost: a transient network error drops a live fragment,
  an activity entry or a batch of spans where it used to be resent (and could be doubled). Held by
  `TestRedisClient_ALostReplyIsNotSentAgain` and `TestRedisClient_ALostReplyIsNotSentAgainOnACluster`, on a real
  server (skipped per push until ST-16's step 3).
- **K-49.** **P2 gap, closed 2026-11-15 (pull request 296; found by `backend` writing the plan for the Redis store on a real server, 2026-11-15).** **A node cannot
  reach a Redis cluster of more than one shard.** `openRedis` (`external.go`) builds a single-node client
  (`goredis.NewClient(&goredis.Options{Addr: addr})`) from the one address of `--redis <addr>` (or `--ephemeral
  redis:<addr>`); the store itself takes a `goredis.UniversalClient` (`store/redis/ephemeral.go`) and its keys carry the
  `{session}` hash tag, and the layout says the store targets cluster mode (MemoryDB). Built in ST-16's step 2, after
  step 1's report. S to M.
  **Built 2026-11-15 (ST-16 step 2, pull request 296)**: `openRedis` asks the server it dialled whether it runs in
  cluster mode (`INFO cluster`) and builds the cluster client if so; one configuration endpoint or several
  comma-separated seeds. Shown on a real three-primary cluster: red before (`MOVED` on the second shard), the
  ephemeral contract suite green through the node's own client after
  (`TestRedisClient_AClusterIsFoundByAskingTheServer`, `TestRedisClient_ClusterContractThroughTheNodesClient`). The
  tests need a real server and skip per push until ST-16's step 3; K-1 stays open for that.
- **P2 defect (found by the explorer's closing orderings, ST-12, 2026-11-15; fixed the same day).** **A host kept a
  resident for the actor its own step had closed** until a renewal found it closed: up to a third of the lease,
  longer while renewals failed, below the node's resident limit (at the limit the idle hold is zero and the
  resident left at once). Nothing can come due for a closed actor. The host now stands down when the step it
  committed closed the actor: no release (the commit cleared the lease), no `lease_lost` event. A close whose
  commit applied with its reply lost ends as a crash and forgets the resident at once, as before; the
  renewal's discovery of a closed actor is left for a close made by another hand. `docs/wake-path.md` §9 (C11,
  C12, W22); `runtime/close_standdown_test.go`.
- **K-1.** **Closed 2026-11-17 (pull requests 392, 393).** **P1 gap (found fixing the Redis store's hash write, 2026-11-15).** **The Redis store's contract is proven only
  on miniredis.** No test, the integration job's and the nightlies' included, runs a real Redis, and none runs
  cluster mode (hash tags, routing by key, a script's `KEYS`), which is what MemoryDB is. So the hash write's
  script (pull request 280) has not been run on a real server by anyone: this machine has no Redis either (no
  `redis-server` or `redis-cli`). Wanted: the ephemeral store's contract suite and the fleet's trace and series
  suites against a real Redis and against a cluster, in a job of their own. M, `backend` with `devops` for the
  runner's server (ST-16); not started without the coordinator's word.
  **Run on a real server, 2026-11-17 (`cli`).** The suites ST-16's step 1 wrote (`store/redis/valkey_*_integration_test.go`,
  `telemetry/fleet/valkey_integration_test.go`, the root's `redis_client_integration_test.go`) were run under the
  integration tag with `-race` against Valkey 7.2.15, built from `scripts/build-valkey.sh`'s pinned source: all green, on
  one server and on a three-node cluster. That covers the ephemeral contract (`TestValkey_EphemeralContract`,
  `TestValkeyCluster_EphemeralContract`), the faults a real server can make (`TestValkey_Faults`, `TestValkeyCluster_Faults`), the
  hash write's script after a restart and across slots, `CROSSSLOT`, a slot moved between two commands, `MOVED` at a
  single-node client, the fleet's trace suite on both, and the node's client (`TestRedisClient_*`: a cluster found by asking,
  one dial to a down node, a lost reply never sent again). No case green on miniredis was red on Valkey: no finding.
  Times on this machine: `store/redis` 58 s, `telemetry/fleet` 12 s, the root's `TestRedisClient_` 29 s, the build about
  22 s on a runner. Without the clock bridge (`ARBOR_VALKEY_UNBRIDGED=1`, a classification run whose failures are its point)
  five cases need the synthetic clock on both shapes: `BlockingReadAcrossKeys`, `Hash`, `KV`, `StreamExpiry`, `StreamTTL`.
  **Closed 2026-11-17 with pull request 393 (`devops`):** the `integration` job builds Valkey 7.2.15, sets
  `ARBOR_VALKEY_SERVER` for its one `go test -tags integration ./...` step and fails on a server of its own left
  running. Its first run ran the suites and skipped none: `store/redis` 66 s (1.5 s on miniredis alone), `telemetry/fleet`
  14 s (1 s), the root package 27 s more (`TestRedisClient_`), all green. What remains is the plan's step 4, replicas
  and a failover (nightly), not this row.
- (closed 2026-11-17 (its pull request: the contract cases `AnInsertedMessageIsReadableAtItsSeqAtOnce` (Inbox group, `domain/coordtest/readableatonce.go`), on the memory, routed, SQLite and Postgres stores)) **K-2.** **P2 gap (found reading the held call's door, 2026-11-14).** **No contract case says a message inserted is
  readable at its seq at once.** The door reads an answer back through `LedgerSince(seq-1, 1)` the moment the
  insert returns (`usecase/post_message.go`, `storedAnswer`), which leans on a message's seq being its ledger
  position and on the row being visible before any step. The three stores' scenario tests show it holds; the
  contract suite (`domain/coordtest`) should say it in its own words, on every store.
- (closed 2026-11-17 (its pull request: the contract cases `ClaimAgentAfterAReleaseTakesAHigherEpoch`, `ClaimDueAfterAReleaseTakesAHigherEpoch` and `AClaimAfterAHibernateAndAWakeTakesAHigherEpoch` (Claims group, `domain/coordtest/epochafterrelease.go`), on the memory, routed, SQLite and Postgres stores)) **K-3.** **P2 gap (for `backend`; found citing the forward reads' newest-turn lookup, 2026-11-14).** **No contract case
  asserts that a claim after a release takes a higher epoch.** `domain/coordtest/suite.go` holds the bump on a
  re-claim by the holder (`ClaimAgent`, `testClaimAgent`), on a steal (`ClaimAgentStealsExpiredLease`,
  `testClaimSteal`) and the fence after a steal (`CommitStepFencesStaleEpoch`, `testCommitFence`), and
  `RenewAndReleaseLeases` (`testLeases`) asserts that a release does not bump it; none asserts that `ClaimAgent` (and
  `ClaimDue`) after `ReleaseLease` returns an epoch strictly greater than the released one, on every store. The
  Activity forward read's `newestTurns` (`usecase/session_view_state.go`) assumes an actor's turns' epochs rise in the
  order they began across every claim, a hibernate and a wake among them.
- **K-4.** **P2 decision (Q3's first findings, 2026-11-13; the owner's).** **A rule of ending, stated and to be judged**
  (`docs/2026-11-12-plan-quality.md` Q3): a sender that has closed is told nothing of its message a sibling never read (the
  first assertion).
  **Closed 2026-11-17, the owner's decision:** "If the sender closed too, then silently dropping is OK, but we should
  record this as intended behavior." Recorded in `docs/model.md` §2.2 "The bounce": the message stays in the addressee's
  ledger as processed at its close, and nothing is bounced to the closed sender. Held by `BounceNothingToAClosedSender`
  (`domain/coordtest/bounce.go`, every store) and `NothingSentIsLostAtAClose` with `SitCloseUnreadClosedSender` (the
  stress harness). The disagreement Q3 first reported was the harness's own false alarm (pull request 186).
- **K-5.** **P1, decided 2026-11-13 by the owner; built 2026-11-16 in the store window; closed with pull request
  366.** **An actor's own close ends its subtree, as a terminate does.** A commit that moves its actor to
  `closing`, by any road, ends its live descendants in the same commit, after its own transition, by the walk a
  terminate uses, each with the kernel's terminate and the reason `terminated`; before, they stayed live until
  the sweeper's child idle, a lifetime or a session's terminate (Q3's third assertion, reversed). On the three
  stores and in the stress model (generator version 4); `docs/model.md` §2.8 has the rule and the one rule for
  a child's last send to a closing or closed parent. A cascaded ending counts as no failure (outcome
  `succeeded`, no failed turn). The closing commit on this machine: with no child +45 µs on SQLite and about
  +50 µs on Postgres, flat in the session's size; with 100 descendants 0.32 to 6.8 ms on SQLite and 16.2 to
  23.0 ms on Postgres. From the closing commit to the last of 100 children closed, on one node: about 0.34 s on
  the memory store, 0.76 s on SQLite, 0.92 to 1.06 s on Postgres. Postgres's lock order was raced 1,000 rounds
  against every other writer of the subtree with no deadlock. With it, `_subtree`'s recursive step, which read
  every row that has a parent, became a probe by parent (a plan test red first; six cells of the young-plan
  survey went green). What it left, each a row below: the cascaded notices carry no node hint; the Activity
  read cannot tell an ending with its parent from an operator's terminate; the wake-path explorer does not
  reach a closing parent with children; K-61.
- **K-61, P1, customer impact (2026-11-16, found by K-5's measurements; the coordinator's class; fixed now under
  the owner's rule, after K-57 and K-56's cure; a plan to the coordinator first; not shown yet for a child's or
  an unrelated actor's commit).** **On Postgres the binder reads the session's actor-target bindings times the
  session's actors on a commit, to deliver nothing.** `_deliver`, called at the end of every `commit_step`,
  joins the session's entries past a position to its bindings; in the plan captured (no statistics) the join
  is driven from the bindings and walks every actor of the session for each. Agent rows read by one ordinary
  commit of a parent: 9 with no child, 10,019 with 10 children and 100,109 with 100 in a session of 1,000
  actors, 200,109 in a session of 2,000; about 20 ms and 222,016 buffer hits. A spawn makes one such binding
  a child, so a supervisor with 100 workers pays it; by reading the procedure takes the session and not the
  actor, so every actor's commit in that session would pay the same, which the measure has to show before the
  plan. SQLite and the memory store do not have the product (an ordinary commit of that parent is flat there).
  The load test never showed it: its sessions have one actor. The cure, sized: S to M, one procedure, by the
  store rule; the same set of deliveries proved side by side with the old procedure over generated sessions.
  **Built 2026-11-16** (`store/postgres/sql/002_procs.sql`, `_deliver` only: its entries CTE `e` is `AS MATERIALIZED`, so
  the join driven from the bindings reads it once, not once per binding). Agent rows read by one ordinary commit
  (`TestMeasureRowsByCall`, embedded Postgres, this machine), before and after:

  | session | children | parent's commit | a child's commit | an unrelated actor's commit |
  |---|---|---|---|---|
  | 101 | 100 | 10,209 to 210 | 10,114 to 115 | n/a |
  | 1000 | 0 | 9 to 9 | n/a | 9 to 9 |
  | 1000 | 100 | 100,109 to 1,109 | 100,014 to 1,014 | 100,009 to 1,009 |
  | 2000 | 100 | 200,109 to 2,109 | 200,014 to 2,014 | 200,009 to 2,009 |
  | 1000 | 10 | 10,019 to 1,019 | 10,014 to 1,014 | 10,009 to 1,009 |

  The mean time of a commit (`TestMeasureCommitTime`, 200 commits each, no statistics, this machine's clock): in a
  session of 1,000 with 100 children, an unrelated actor's 18.34 ms to 0.99 ms and the parent's 18.33 ms to 0.94 ms; with
  no child 0.79 and 0.73 ms to 0.82 and 0.74 ms. The same deliveries are proved side by side
  (`TestTheBinderDeliversWhatTheOldBinderDelivered`: the old text kept as `_deliver_old` by the test alone, eight
  named seeds of generated sessions, each run from several `p_after` and from each binding alone, with the session's
  deliveries cleared or half kept; the messages, binding positions and notices equal), and the rows by
  `TestABindersCommitReadsTheSessionsActorsOnceNotOncePerBinding`. What is left: a commit still reads the session's
  actors once (about the session's size in agent rows, 1,009 at 1,000), because the outbox has no session column and the
  entries are found through the actors. Reading the outbox by position (`pos > p_after` on the primary key, the actors
  probed by key for the entries found only; with `p_after = 0` the old read) takes it to 109, 14 and 9 rows and the
  commit to 0.85 and 0.80 ms (measured), but `TestTheOutboxReadsOfASessionsActorsSeekByActor` asserts that `_deliver`'s read
  seeks by `outbox_pos_idx` and never walks `outbox_event_pkey`, the shape this would replace. Left by the
  coordinator's ruling (2026-11-16): 0.99 to 0.85 ms does not pay for changing a standing assertion; taken up if a
  session of many thousands of actors shows it. A note, not a change: `_insert_binding`'s call with `p_after = 0`
  now holds the session's whole history in the materialized set for one statement (it read the same rows before;
  now they are held at once).

- **K-13.** **Closed 2026-11-16: `TestWakePathOrderings` explores the config `stopped-crash` (`runtime/wakeunparkcrash_test.go`, twelve
  orderings; the first resume's Receive fails; an unpark inserted after the first claim's read is the poll's, not the
  marker's).** **P2 hygiene (wake path; found reading a test's flake, 2026-11-13, `docs/flakes.md`).** **The explorer had no
  ordering for an unpark carried across a crash.** W15 explores a crash (`wpCrash`) and a cap's stop then its unpark
  (`wpStopped`) apart, never a cut turn whose resume crashes before it commits anything (the crash marker consumes
  the unpark), then the second resume of the same open turn, nor the unpark's own notice racing a poll for the
  claim. Wanted: a config that stops at the first commit and fails the resumed turn's `Receive`, explored over the
  unpark, the unpark's notice dropped, and the poll's tick, then the fault events. Its oracle: the first resume is
  claimed by the notice or the poll, each claims at most one epoch per release, the marker carries the unpark
  exactly once, the actor is left running and unfinished with nothing due, and the next claim is the poll's,
  counting the failed turn from the second resume on.
- (triaged 2026-11-16 (tsar): kept at P2, not scheduled; closed 2026-11-19) **K-14.** **P2 gap.** **The renewal's deadline under a slow store** (2026-11-12, with the lapse). Since the lapse a
  node needs one renewal to complete within LeaseTTL/12 (2.5 s at the defaults) at least every two ticks; a
  database that answers renewals more slowly than that for twenty seconds makes every node give up every
  resident at once, and the turns run again once the leases have run out (before, a slow renewal was
  tolerated up to the lease's time). That is the safe side, and the log says it ("renew leases ran past
  its deadline; counted as a failed renewal"). Wanted: a metric of how long a renewal takes, and a decision
  on what a fleet does in a brownout.
  The deadline's behavior was pinned 2026-11-16 by `TestRenewalsSlowerThanTheDeadlineGiveEveryResidentUpAtOnce`
  (three residents given up at once at the second slow tick, claimable again only when their leases run out, the
  old epoch fenced), `TestASlowRenewalBetweenInTimeOnesLosesNothing` and
  `TestTheRenewalDeadlineIsATwelfthOfTheConfiguredLeaseTTL` (12 s, 30 s and 90 s TTLs; one nanosecond either side
  of the deadline), all in `runtime/lease_deadline_test.go`.
  The metric was built 2026-11-18: `arbor.runtime.lease.renew.duration_seconds` by `renew.outcome` (`ok`, `failed`,
  `deadline`: a call that ran past LeaseTTL/12) and `node.id`, one sample for each renewal call to the store, its
  time read from the injected clock around the call (`runtime/leases.go`, `telemetry.Metrics.Renewed`); buckets
  from 1 ms to 30 s with 2, 2.5 and 5 s around the default deadline; a tick with no resident to renew records
  nothing; tests in `runtime/lease_renew_metric_test.go` and `lease_renew_series_node_test.go`.
  **The brownout, decided 2026-11-19 (the coordinator): kept as is.** A store slow but answering (renewals past
  LeaseTTL/12 for two ticks) still makes a node give every resident up at once, the safe side. The first step, if
  the metric shows `ok` renewals above 1 s under load: a node that takes no new claims while its renewals are slow
  and keeps its residents (local, no store call). Declined: a longer deadline while the store answers, since it
  weakens the margin the fence's proofs rest on (the lapse's, LeaseTTL/6). Closed.
- **P2 hygiene (2026-11-12; done 2026-11-12, branch `claim-audit`).** **The runtime's tests that claim an actor
  for a second node by hand**: every test of `runtime` that claims for another node by hand (`ClaimAgent` or
  `ClaimDue` for `nodeB`, `"node-b"` or `nodeBoot`, the helper `sourceReplies` among them; not the explorer's
  synctest files) was read for the shape `TestStallLeaseExpiresAndAnotherNodeReclaims` had (pull request 72:
  a `Fire` leaves the first node's poll tick to run after the test moved the clock, and that poll claims the
  actor first). 32 tests read (seven of them the Postgres pair's, whose boots claim before either node
  starts); one had the shape and one another race, both proved by forcing the order and fixed in the test
  alone: `TestRenewalFollowsActivityAndAStalledLeaseExpiresByTTL` (its `Fire` for the
  watchdog fires the poll tick too; node a is now stopped before the clock passes the lease, as in pull request
  72), and `TestARehostStillWaitingIsNotRenewed` (the work notice of a message posted to the stuck actor,
  routed only after the re-host was given up, started a linger whose claim took the actor back for node a
  before node b's `ClaimDue`; the test now waits for that notice through the node's notice hook). The other 30
  claim before the node starts, after it stopped (the stall test since pull request 72), with no timer fired
  and no work due that the node could act on, against a live lease the poll skips, or with a store time ahead
  of a clock the node reads unmoved. None left.
  Two more tests of the lease's renewal were made to wait for what they assert on in the same change, after
  they went red on main's run for pull request 75: `TestRenewErrorKeepsTheTurnRunning` (it moved the clock
  before the failed renewal had logged, which fired the call's deadline and changed the line) and
  `TestAResidentBetweenTurnsIsGivenUpAtTheMargin` (it read a held resident's phase while the post's notice
  could still be on its way).
- **P3 gap (found indexing the pump's read, 2026-11-13; done on both stores 2026-11-13; `docs/read-write.md` §4.6).**
  **The sweeper's backlog read across every session walked the outbox's key.** It now seeks the rows not yet delivered
  in position order and stops at its limit, on both stores, by a second partial index over the same rows as the
  per-actor one, `outbox_unpumped_pos_idx (pos) WHERE pumped_at IS NULL AND for_whom <> '@none'` (named in SQLite's
  statement, the store running no `ANALYZE`; on Postgres the sweeper's case a statement of its own in `stream_backlog`,
  its test of a row not yet delivered a literal). Two indexes over the same rows on purpose: after an outage of the
  stream store, the per-actor index would have this read sort the whole backlog every tick. Asserted by
  `TestTheSweepersReadSeeksOnlyTheUndeliveredRows` in `store/sqlite/backlog_plan_test.go` and, with no statistics and
  after `ANALYZE`, in `store/postgres/plans/sweep_plan_test.go`. `outbox_unpumped_idx (created_at)` was dropped on
  2026-11-13 (the decision row below).
- **K-16.** **P1 gap, closed 2026-11-18 by pull requests 437 (every store: `Sessions.TallySessions`, the filters, the
  paging, the indexes and the plan tests) and 438 (the view and the revisions page read them; `truncated` and
  `opened.complete_from` gone, every count exact).** The figures are in `docs/2026-11-18-report-k16.md`: 4 to 5 times
  faster than before up to 10k sessions, and at 100k over the targets, which is K-73. The text below is the row as it
  was. The Sessions view (`view/sessions`) scans at most `AppSessionsScan` (1000) live and 1000 archived
  sessions of an app and filters in Go, so past that its `counts` and `opened` are of the scanned set only
  (`truncated`, `opened.complete_from`): correct for an app of hundreds, silently partial past it. It needs the derived
  state on the session row, or a listing that can filter by it in the store; `counts` and `opened` then become store
  aggregates with an index on `(app, created_at)` and plan tests on SQLite and Postgres (`docs/read-write.md` §4.6).
  Not built. Done 2026-11-14 (a closed session's outcome on the row): the close writes the session's outcome on its row
  (`Session.Outcome`, every store, archive format 20), `view/sessions` and `GET …/sessions/{id}` read it off the row
  (no ledger read per closed session), and A7's `closed_by` / `archived_by` split of `opened` is served from it. What
  remains of the row: the filters (state, ingress, revision, text, outcome), the paging and the `counts` / `opened`
  aggregates still run in Go over the scan, and need the store to filter and aggregate with an index on
  `(app, created_at)` and plan tests.
- **K-18.** **Closed 2026-11-15: accepted by the owner, not fixed** (his words: "Close the 'pump's page' as accepted").
  **The pump's page reads the subject's delivered history.** On Postgres, after an outage or with a slow follower,
  on a node otherwise near idle, the pump's read walks the actor's delivered history by `outbox_pos_idx`: about
  0.7 ms a read normally, 1.4 ms at 12,000 delivered rows (measured), about 6 ms at 100,000 (a line through two
  measured sizes, not measured). The rows returned are right; nothing a person waits on changes. The cure, if it
  is ever wanted: `REINDEX INDEX CONCURRENTLY` of the two partial outbox indexes, 4 to 100 ms beside writers.
  Not built, on record as the alternatives: the backlog table (L, a store change) and a per-actor lower bound on
  position (M, unmeasured). It comes back only with a measurement that shows a person or a throughput figure
  affected. `docs/read-write.md` §4.6; `docs/2026-11-15-report-pump-page-upkeep-measure.md`;
  `TestThePumpsPageAfterAnOutageReadsAsRecorded` keeps the recorded plan.
- **K-20.** **P3 gap (the same survey; P1 until 2026-11-19, when the owner accepted it as it is; closed).** **The poll reads every live agent.** `claim_due_agents` (`WITH due AS ( SELECT
  m.to_agent, min(m.seq) …`, both states: with sequential scans off a walk of `agent_pkey`, 2,022 rows; the row below
  for its cost at size) and `sweep`'s two statements (`SELECT 1 FROM session s WHERE s.id IN (SELECT x.session_id FROM
  agent x WHERE x.status IN …` and `SELECT x.id, CASE WHEN x.max_lifetime_at <= p_now …`, both states: every live
  agent, 2,022 rows, by a bitmap of `agent` or `agent_live_lifetime_idx`, the `OR` of the idle test keeping the partial
  index from bounding the read).
  **Measured 2026-11-15** (the same proposal, items 1 and 2): the poll with K-30; the lifetime sweep 2 ms at
  10,000 actors and 17 to 22 ms at 100,000 on Postgres, 28 and 280 ms at 1,000 and 10,000 on SQLite. S to split
  its two tests, M with an indexed idle expiry.
  **The split, built 2026-11-16 (pull request 330, the store window's item 2; figures this machine's, nothing
  due):** the sweep's one test with an `OR` is two reads on Postgres and SQLite, the actors past their lifetime
  and the actors idle past their limit, walked in the one order as before; no index, no schema change; memory
  was one pass already. SQLite: 39.3 to 0.46 ms at 1,000 live actors, 397 to 3.9 ms at 10,000. Postgres: the
  call's time is unchanged within the spread between runs (2.4 to 2.3 ms at 10,000 analyzed, 28.6 to 32.1 ms at
  100,000); what changed is that the lifetime half reads only the due actors by `agent_live_lifetime_idx`
  (pinned by `TestTheLifetimeSweepReadsTheActorsPastTheirLifetimeByTheIndex`), while the idle half still reads
  every live actor, on both stores. So the sweep's part of this row is cured on SQLite and remains on Postgres
  as the idle half's read: an indexed idle expiry (a stored expiry a commit would keep; M) is not in the
  owner's yes and waits for the coordinator's word after these numbers. The poll's part is K-30's.
  **Accepted as it is 2026-11-19 (the owner, by the coordinator).** The idle half on Postgres reads every live actor,
  29 to 32 ms at 100,000 live actors with nothing due, once a sweep (every 10 s); SQLite and memory are cured. The
  indexed idle expiry was declined: the expiry follows the actor's last turn, so it is a column every commit
  updates, and an index on it would cost every commit its in-place update of the actor row, the update K-30 found
  keeps a commit inside its band. Closed, moved to P3.
- **K-23.** **P1 gap, closed 2026-11-17 by pull request 431 (raised from P2 by the coordinator on 2026-11-16, on the measurement below; first written on the young-plan cure, 2026-11-13; `docs/read-write.md` §4.6, *A plan made young
  and kept*).** **Plain statements from Go keep a young plan too.** The procedures' setting reaches only what runs inside
  a procedure; every statement a store sends from Go is prepared by pgx and kept per connection
  (`QueryExecModeCacheStatement`, 512 statements a connection, pgx v5.11.0's default; the server's custom plans for the
  first five executions, then a generic plan it may keep): 235 call sites in the planes and modules (catalog 62,
  directory 16, secrets 12, artifacts 17, coding 20, connections 21, memory 22, outbound 19, quality 32, schedules 14) and
  42 in the kernel (`coordination.go`, `actorledger.go`, `lifecycle.go`, `import.go`; the survey's remaining Go cells
  are listed in `youngPlanRed`). Shown on one: the memory module's `Get` kept as a `Seq Scan` from a 3-row table, 7.4 ms
  at 100,003 rows against a fresh connection's 74 µs (`TestMeasureAPreparedStatementKeptYoung`). The exposure on a node
  with autovacuum on is the same two minutes as the procedures' was. The pool-wide `enable_seqscan = off` was refused
  for its standing cost (it holds for every statement of every store, the ones that ought to read a small table whole
  among them). Devices that exist and cost less, named from pgx's source (`conn.go`), not measured:
  `QueryExecModeCacheDescribe` (the URL's `default_query_exec_mode=cache_describe`) caches only the statement's
  description and sends each call as an unnamed statement with its parameters (Parse, Bind, Execute in one round trip),
  so the server plans every call for its values and keeps no generic plan: one round trip as now, a plan per call;
  `QueryExecModeDescribeExec` the same with no cache, two round trips a call; `QueryExecModeExec` one round trip, text
  parameters, no description, a plan per call. Or unloading once: `Conn.DeallocateAll` on each connection after the
  first analyze drops pgx's caches and the server's prepared statements (statements only, not the procedures' plans),
  and PostgreSQL's `DISCARD PLANS` on a connection marks every plan it caches for planning again, the procedures' and
  the foreign-key checks' included.
  **Measured 2026-11-16 (for K-25's remainder; a development machine; the report is the measurement's, branch
  `k25-go-readers-measure`, never merged).** `enable_seqscan = off` on every connection of the store's pool
  costs nothing measurable on a healthy read (a 500-row `LedgerSince` 2.74 to 2.78 ms against 2.75 to 2.92) and
  changes the kept plan of 10 of the 14 plain statement shapes the survey covers, every one for the better:
  `LedgerSince`'s statement from 300,699 rows of `outbox_event` read to 8,127; an actor's ledger "back from
  head" probe from 2,012 ms to 17 ms; the survey's red list from 61 to 56 cells. None got slower beyond the
  spread. So the pool-wide setting, refused in 2026-11-13 for a standing cost nobody had measured, is the cure.
  What is NOT measured is the other planes' and modules' statements, which share the node's pool (about 194
  call sites by a search): only the memory module's `Get` was (a 7.2 ms sequential scan to 129 µs by index).
  **The condition before the setting goes on the pool:** each of those statements has a plan test under the
  setting, or a stated reason it needs none. M. The two statements K-25 left (`LedgerSince`, the actor's
  ledger) become procedures first, as their own change, and leave this row.
  **Four reads K-25's procedures still make, measured 2026-11-16 (pull request 347; a development machine), to
  be looked at with this row; (a) first.** By a comparison on the same fixtures they read what `main`'s Go
  statements read, or less, in every plan. (a) `ledger_since_rows`, a late page of a long session, on a kept or
  generic plan with or without statistics: 815 rows of `message` and 798 of `write_end` for 10 returned, in a
  session of 3,603 ledger rows: the session's length a page; only a first call after an `ANALYZE` is bounded
  (19 rows). By reading only: this is NOT the cause of the parked long-sessions row (the cliff near 105,000
  ledger rows), which is the node's budget for an Activity book held in memory (`usecase`); they share only
  that both cost in proportion to a session's length, so curing (a) does not move that row. (b)
  `ledger_since_steps` is bounded by the page only with statistics (6 rows of `turn_step` for a page of 6;
  800, every step of the session's actors, without). (c) A page of a long actor's ledger reads every step of
  that actor with its blob and every message it consumed (400, 402 and 400 for a page of 10 of a 2,000-entry
  ledger). (d) The claim's `resume_steps` reads every step of the actor whatever it returns (234 rows for a
  call returning none; 0.09 ms kept on an actor of 400 steps; the figure for an actor of 2,000 steps is to be
  measured).
  **Measured 2026-11-17 (the ten stores' contract suites, `tests/load/measure_k23_gostmts_test.go`, load average 2.66
  at the start and 3.34 at the end of 7 min 11 s, and 3.24 and 5.80 for the second run; a development machine;
  `docs/2026-11-17-report-young-plans-remaining.md`).** Of the 244 distinct statements the suites send from Go through a
  pool of one connection (generic plans), **174 are marked**: with scans on, after an `ANALYZE` of a few rows, a plan
  reads the table by a sequential scan or a whole-index walk, and with scans off it seeks it by an index bounded by a
  condition (catalog 38 of 63, directory 7 of 12, secrets 8 of 12, artifacts 8 of 11, coding 16 of 20, connections 11
  of 15, memory 13 of 16, outbound 10 of 15, quality 57 of 70, schedules 6 of 10); 70 are not, 57 of them with no
  table scan in any plan. With no statistics only 6 are marked (a never-analyzed table is sized at ten pages, so its
  plans seek), and 5 of the 6 took the same time on a fresh connection (they read most of the table either way). Grown to 100,000
  rows by synthetic `INSERT … SELECT` (the trailing column of each unique index varied, the rest copied from the
  table's first row, no `ANALYZE` after), the kept plan against a fresh connection's, median of 20 calls: with every
  column of each unique index varied, 160 of 174 were slower kept, the held connection 2.2 to 16.4 ms (quartiles
  2.7, 3.2, 5.9) reading all 100,000 rows against 0.033 to 0.243 ms (0.066, 0.071, 0.20) reading at most 8, 11 the
  same (a list with no key) and 3 not measured; with only the last column varied, 126 slower, the held 2.3 to 184
  ms against 0.03 to 70.7 ms fresh, 42 the same (rows sharing their leading key parts, a list), 3 cancelled at 30 s
  on the kept plan (one statement of the catalog's prompts with their tags, an `INSERT INTO memory_note` and a
  `memory_note_revision` insert; 416 ms, 97 ms and cancelled on a fresh connection) and 4 cells in all not measured
  (`catalog_price_sheet`, a one-row table by constraint; `connections_wait`, which the suite leaves empty). So the
  pool-wide setting would change the plan of 174 statements here; in the second run the held
  connection's median was 11 to 205 times the fresh connection's (median 38). Not measured: the setting's standing cost on
  these statements (K-25 measured the kernel's Go reads only), the first five executions of a statement on a
  connection, a node with autovacuum on, and the statements the suites do not reach. The condition above (a plan
  test under the setting, or a stated reason, for each statement) is still open.
  **The three cancelled at 30 s, through the stores' own calls (2026-11-17; `tests/load/measure_k23_thirty_test.go`,
  load average 2.1 to 3.8; a development machine).** None reaches 30 s at shapes an app makes: the 30 s came from the
  measure's synthetic rows (every key column shared but the last), on a connection that never replanned. The
  catalog's `ListPrompts` over one prompt of N versions, kept young against fresh: 1,000 versions 51 against 5.7 ms;
  10,000 versions 4.6 s against 20 ms (the kept plan's subquery for each prompt's newest version scans the table
  once a row: 10,000 x 10,000 rows); at 100,000 the held connection had replanned onto the key (`Index Only Scan
  Backward`), 416 ms on every connection. The memory module's `CopySession` (a fork's copy of a session's notes),
  one note written N times: 1,000 revisions 204 against 6.4 ms (its anti-join scans `memory_note_revision` for the
  target session once a revision); 10,000 and 100,000 the same on every connection (60 to 800 ms, the work's own
  size). N notes written once: 1,000 213 against 16 ms; 10,000 and 100,000 the same on every connection (148 ms to
  2.3 s). The exposure is a pool connection that planned while the tables were a few rows, for that connection's
  life: the node's pool is `pgxpool.New` with pgx's default, a connection lives at most an hour (read, not measured
  on a node). Who it reaches: an operator listing an app's prompts once the app holds about a thousand prompt
  versions, and a fork (a replay among them) of a session with about a thousand note revisions, slower by 9 to 30
  times for up to that hour. Cure: each statement a small rewrite (the newest version by `DISTINCT ON` or a
  lateral `LIMIT 1`; the anti-join probed by the target's key), S each, or the pool-wide setting this row's
  condition is about.
  **Both cured 2026-11-17 (the coordinator's order, ahead of K-30's step 4; this row's two measured cases).**
  Postgres: `ListPrompts` takes each prompt's newest version by `DISTINCT ON` and its tags aggregated once, and
  `CopySession` reads the notes the target already has once (a `MATERIALIZED` set) for its check; SQLite's
  `ListPrompts` takes the newest by `max()` over the app's rows read once by the key (SQLite's `CopySession` reads
  the revisions into Go and has no such check). On a plan kept from a young database, one listing of 2,001
  versions read 4,006,002 rows of `catalog_prompt` before and 2,001 after, and one copy of 1,024 revisions read
  2,056,192 rows of `memory_note_revision` before and 4,096 after, for one note rewritten and for notes written
  once alike (`TestListingPromptsReadsEachVersionOnceOnAKeptYoungPlan`,
  `TestCopyingASessionReadsEachRevisionOnceOnAKeptYoungPlan`, integration, red before; SQLite's plan by
  `TestListingPromptsReadsEachVersionOnce`). The per-statement condition above stays open for the rest.
  **Built 2026-11-17 (its pull request; `docs/2026-11-17-report-k23-cure.md`; a development machine).** Go
  statements: the node's pool, and the tests' pools, open in pgx's `cache_describe` mode
  (`postgres.ParsePoolConfig`; a URL that names `default_query_exec_mode` keeps its own), so the server plans every
  call for its values and a connection keeps no generic plan: no extra round trip (counted), about 0.014 ms a
  statement, a commit of one reply +0.008 to +0.016 ms and a three-step turn +0.020 to +0.032 ms for its three
  commits over 7 runs, the poll with 5 due +0.2 ms, a claim +0.07 ms. Procedures: `SET plan_cache_mode =
  force_custom_plan` on `_remove_rows` (+0.35 to +0.40 ms an archive or purge), `outside_since` (+0.31 ms a call,
  about once per delivered webhook entry on a busy node since K-15's quiet cursor) and `session_steps` (−0.26 to
  +0.15 ms a snapshot). The survey's whole grid 58 red cells to 41 (8 Go statements, 9 procedure cells), per push 5
  to 5. The condition: `TestNoStatementOfThePlanesOrModulesIsSlowerKeptThanFresh` (integration, nightly under
  `ARBOR_KEPT_PLANS=full`): 176 statements measured, 0 slower kept than fresh (121 and 159 on the old mode); three
  statistics-driven exceptions named in it (`quality_grade`, `quality_counts`, `schedules_run`). Left out by the
  coordinator's rulings, each its own row: `fork_session` (K-70), `_maybe_close_session` (K-71),
  `actor_ledger_page` (K-72). The statistics plans it showed went to K-24's row.
- **K-33.** **P2 gap, closed 2026-11-15 (pull request 297; found measuring the outage shape, 2026-11-13; the row above has the figures).** **After an outage of the
  stream store a node recovers at the pace of its sweep's tick, not of the work: about 17 minutes for some 12 seconds
  of work at 50,000 rows.** The sweeper delivers one batch of 500 a tick, every 10 s. The default path should need no
  one to wait on a tick. Proposed: when a sweep's batch comes back full, the sweeper reads and delivers again at
  once, until a batch is short or a budget of time for the tick is spent, yielding between batches so that the
  store's mutex on SQLite and the pool on Postgres are never held by it for long and other work runs between them.
  To be said in its plan: what bounds it (the budget, the yield); what a second node sweeping the same backlog does
  (an append is refused for a position the stream already holds and the row is counted delivered, so two nodes
  deliver no entry twice; whether they waste each other's reads); and the 50,000-row recovery measured end to end
  before and after on both stores, with Redis as the stream store on the Postgres side, since the in-memory append
  flatters it.
  **Built 2026-11-15 (pull request 297, the runtime only; no store call changed).** A sweep whose backlog read comes
  back full reads again within the same pass, after the last position read (`StreamQuery.After`), and delivers
  (`drainBacklog`, `runtime/sweepdrain.go`). A pass ends at a short batch, at the node's context done, at a failed
  read, after four batches in a row that delivered nothing (four reads against a stream store that is down), or at
  its budget: half the sweep interval on the node's clock, checked between batches. A binding whose delivery failed
  stays stopped for the rest of the pass, so no later row of its stream overtakes the failed one. The tick's other
  duties still run once, first. No yield is added: the pass holds nothing of the node between two store calls, so a
  commit waits behind one store call. Two nodes on one backlog put each entry in its stream once and coordinate
  nothing; their duplicate reads are bounded by the cursor and the budget. Nine tests in
  `runtime/sweepdrain_test.go` on the memory stores with the clock, eight of them red on the one-batch pass.
  Measured (2026-11-15, this machine, load average 2.6 to 2.9, 50,000 rows over 50 sessions through a node's own
  `Sweep`; `tests/load/measure_sweep_drain_test.go`, tag `measure`): 100 passes before and 2 after, on SQLite with the
  in-memory stream store (work 6.17 s before, 6.09 s after) and on embedded Postgres with miniredis, not a real
  server (7.42 s, 7.35 s); to be run again on a real server when ST-16's step 3 lands. What is left is on K-32's row:
  a dead stream with more than 2,000 rows ahead of the others'.
- **P3 decided, then reversed.** **A timer cannot be withdrawn** (a known cost, kept: owner,
  2026-11-04), reversed 2026-11-10: a step may withdraw its own pending messages (`Step.Withdraw`;
  the P1 defects row above).
- (closed 2026-11-20 by the coordinator: closed as decided, pull requests 432 and 250) **K-12.** **P1 gap (found from two tests that fail in a fresh worktree, 2026-11-13; the build pipeline's and deploy's, so
  `cli`'s).** **A build with no `tsc` skips the type check.** Said since 2026-11-14 (the coordinator's ruling: say
  it, change no behaviour): the skip is a diagnostic in the build's result (`typecheck/skipped`, a `warning`, naming
  where the finder looked and what to install), carried on `POST /v1/admin/build`, `arbor deploy` (text and `--json`),
  `arbor dev watch`, `arbor build` and the console module's answers; a warning fails no build and no publish. The node
  says at boot whether it has a `tsc` of its own (a log line; `typecheck` on its reflection and `views/nodes`), and the
  finder looks in Homebrew's `/opt/homebrew/bin` and `/usr/local/bin` after `PATH` (a node launchd starts). The two
  tests say "no tsc" up front: `TestScriptBuilderEndToEnd`'s type-error half and `TestVerify_QualityTheTypeRefuses`
  need a tsc through `tooltest`, and `TestVerify_QualityIsRefusedAtThePublishWithoutATypecheck` is the bundle the type
  refuses on a node with none (the module check refuses it at the publish). `make release` fails without the SDK's
  declarations, and `arbor --version` ends `sdk-types: embedded|missing`. Still open with the owner: whether an
  environment may require the check (refuse a publish it could not make) or the binary embeds a checker, so a node
  without `tsc` and a node with it stop disagreeing about a bundle; and a survey (in progress) of the rules that live
  only in the SDK's types, with no publish-time check behind them.
  **Closed 2026-11-17 as decided** (the owner's ruling of 14 November): no rule lives only in the types, and a publish is
  never refused for lack of `tsc`. What the survey found is `cli`'s, each its own pull request: a publish-time check
  of a connection name the bundle did not declare, and the SDK's enum drifts (reasoning `xhigh` and `max`, api
  `anthropic`) with the quality app's version bump.
- (closed 2026-11-20 by the coordinator: pull request 332) **K-19.** **P1 gap (the young-plan survey after the cure, 2026-11-13; `docs/read-write.md` §4.6; red after an `ANALYZE` of the
  grown database too, so no plan cures them).** **A commit's path reads a whole table in two statements.**
  `_check_bindings`' duplicate check (`SELECT e ->> 'id' FROM jsonb_array_elements(_jsonb_array(p_bindings)) e WHERE
  EXISTS (…binding…)`, cells "no statistics" and "analyzed young": a `Bitmap Heap Scan on binding` of all 2,024 rows,
  the `EXISTS` planned as a hashed subplan over the whole table for an estimate of 100 elements, though `binding`'s key
  serves each probe) and `_maybe_close_session`'s terminate reason (`SELECT m.payload ->> 'reason' FROM message m WHERE
  m.to_agent = v_entry AND m.kind = 'terminate' …`, both states: `Index Scan using message_pkey` reading all 9,868
  rows, no index of `message` by `to_agent` but the partial ones), on the commit that closes a session.
  **Measured 2026-11-15** (the same proposal, item 3): still true after the sequential-scan setting: a commit
  that spawns reads the whole `binding` table twice (1.0 to 1.2 ms a statement at 10,000 bindings) and the
  terminate's reason walks every older message (0.65 to 0.90 ms at 10,000). S, Postgres.
  **Closed 2026-11-16 (pull request 332, the store window's item 3; figures this machine's).** The duplicate
  check probes `binding` by its key once an element (a scalar subquery no plan can hash the table for): a
  commit that spawns an actor with a binding 4.1 to 0.92 ms at 10,000 bindings. The terminate's reason, and a
  fork's test of whether an actor heard a terminate, read a new partial index, `message_terminate_idx`
  (`to_agent, seq` where the kind is terminate; a message's kind never changes, so no row leaves it): the
  commit that closes a session 2.08 to 1.37 ms at 10,000 messages, analyzed. The index's cost on an insert, a
  terminate and a consuming commit is inside the spread between rounds. Six of the survey's expected-red cells
  are green and gone from its list. Held by `TestTheDuplicateCheckOfBindingsProbesTheTableByKey` and
  `TestTheReasonASessionEndedIsReadFromTheEntryRootsTerminatesAlone`. SQLite was bounded for both.
- (closed 2026-11-20 by the coordinator: pull requests 339 and 347) **K-25.** **P1 gap (found measuring the sweeper's flipped plan, 2026-11-13; `docs/read-write.md` §4.6).** **With distinct
  message bodies, a plan kept while `ledger_blob` held few rows joins it by a scan per row.** Every figure in §4.6
  until then was measured with bodies sharing one blob. With each reply its own `ledger_blob` row (5,005 undelivered,
  49,752 blobs), the sweeper's read with its plan kept after an `ANALYZE` that saw 7 blobs took 4.42 s a call on the
  asserted plan (a nested loop over a `Seq Scan` of `ledger_blob` with a join filter, 49,752 rows × 500 loops, 24.9 M
  rows removed, in the page step and again in `others`) and 26.7 s on the flipped one; with no statistics 51 and
  169 ms. The pump's and the heal's reads use the same view (`outbox_read`) and are not yet measured. To be measured
  with distinct bodies before any cure. Since the sweeper's read is a loop (2026-11-13), its page step reads
  `ledger_blob` once a chunk (a hash join, 55,007 rows at 5,005 undelivered); in the same shape the read still takes
  0.69 s at 5,005 rows and 0.93 to 1.10 s at 50,005 (the old read 1.38 s and 1.79 s, and 9.47 s and 4 min 38 s with its
  flipped plan), the rest in its others step, which reads `outbox_read` as before (inferred from the page step's
  figures; `docs/read-write.md` §4.6, *The sweeper's read, a loop*). Not cured. A member of the young-plan row above
  (*A plan made young and kept*), where its figures with the pump's read and the heal are.
  **Re-measured 2026-11-15** (the same proposal, item 4): the row's 4.4 s on its cited shape is 27 ms today, but
  a scan of `ledger_blob` per row is still reached: a connection that analyzed a quiet database with one shared
  body and swept twelve times, then an outage of distinct bodies, then a sweep: 12.5 million rows read for 500
  returned at 25,000 blobs (1.5 s). A red plan test is kept for the cure. S to M, Postgres.
  **Cured for the procedures' readers 2026-11-16 (pull request 339, the store window's item 4; figures this
  machine's).** The scan was reached with sequential scans off because the kept plan walked the WHOLE key
  index of `ledger_blob` with the reference as a join filter, once a row: an index scan, so the setting did not
  forbid it. `outbox_read` and `turn_step_read` now read each row's blob in a lateral subquery by key, which
  the planner neither flattens nor reorders: the red sequence 43.6 to 13.5 ms at 1,602 blobs and 579 to
  14.0 ms at 25,002; the ordinary reads unchanged within the spread. Cured, each with a plan test red before:
  the sweeper's read, the pump's, the heal, a session's whole backlog, `load_steps`. **Still open: the two
  readers the store sends from Go, `LedgerSince` and the actor's ledger**, which the procedures' setting does
  not reach: the same sequence still gives them a sequential scan of `ledger_blob` a row. Their red test is on
  the branch `k25-go-readers-red`. Their cure is K-23's question (statements from Go keep a young plan; the
  window's item 8, to be measured): a lookup function carrying the setting cures them at about 0.7 to 1.0 ms
  more on a 500-row `LedgerSince` and needs the conventions' test to allow it; the coordinator's to rule.
  **The remainder cured 2026-11-16 (pull request 347; figures this machine's).** Three cures were measured
  first. The lookup function for the blob was dropped, and what it showed is the row's lesson: it turned the
  blob's red test green while a 500-row `LedgerSince` stayed at 277 to 284 ms (372 to 421 before), because the
  same kept plan read `outbox_event` by a sequential scan once a row. **The remainder was never only the
  blob, and a red test that watches one scan can pass over a second.** The two reads are procedures now, like
  every other reader, with the setting (`ledger_since_rows` and `ledger_since_steps`, still in `LedgerSince`'s
  one repeatable-read transaction and merged by position in Go; `actor_ledger_page`): the red sequence at
  25,007 blobs 361 to 4.40 ms (`LedgerSince`) and 77 to 2.02 ms (the actor's ledger); a healthy page of 1, 10
  and 500 rows unchanged within the spread on a kept plan (0.47 → 0.46, 0.54 → 0.52, 2.91 → 2.81 ms analyzed),
  one first call 0.6 ms slower (a 10-row `LedgerSince` on a fresh connection after an `ANALYZE`). The red test
  (`TestTheLedgerReadsReadNoTableOnceForEachRowTheyReturn`) reads EVERY relation of every statement's
  plan and is red under the dropped cure; it forbids a read once a row and allows a table read once over. What the cured plans still do, by cost with scans off, is read one
  index once over (red cells of the survey): K-23's kind, not a read a row. One more reader with the same
  disease was found and cured in the same change: the session snapshot's own statement of a session's steps
  (`stepsQuery`, sent from Go) read `ledger_blob` once a row on a kept plan (2,240,164 rows for 244 returned
  in the survey's database); it is the procedure `session_steps` now, and the claim's `resume_steps` carries
  the setting too. The survey had hidden it in one cell with `LedgerSince`'s step rows: a cell's key was a
  statement's first 90 characters, and four cells stood for nine statements; the key now ends in a hash of
  the whole text (66 red cells on the whole grid, 11 per push). The coordinator's reading of the first form
  found a regression before it merged: the actor's ledger's backward bound was an `OR` with a parameter, a
  filter on a generic plan (1,990 rows of a 2,000-entry ledger read for a page of 10); each shape is its own
  statement now, held by `TestAPageOfALongActorLedgerReadsThePageNotTheLedger`. Left, measured and not cured
  (as the Go statements did before, by reading; they go with K-23): on a kept or generic plan
  `ledger_since_rows` reads a session's messages and write ends whole for a late page (815 and 798 rows for
  10 returned in a session of 3,603 rows); a page of a long actor's ledger reads every step of the actor with
  its blob; `resume_steps` reads every step of the actor whatever it returns.
- (closed 2026-11-20 by the coordinator: pull requests 404, 410, 411 and 414) **K-30.** **P1 gap (found reading the kept plans, 2026-11-13; raised to P1 by the coordinator 2026-11-13; `docs/read-write.md`
  §4.6; its turn comes after the heal's statement, ahead of the sweep's drain).** **`claim_due_agents` scans every
  agent of the database** on each claim tick, on the wake path of every node (a fleet reaches 10,000 agents long before
  anything else on this list matters), 122 rows in the test, both ways, unchanged by the collation: no index
  serves `status <> 'closed' AND (lease_holder IS NULL OR lease_expires_at <= p_now)` (with sequential scans off the
  generic plan is still a `Seq Scan`); closed agents stay in the table until their session is archived. It runs on
  every poll tick of every node with a free slot (`runtime/dispatcher.go`, `poll`, `ClaimDue` with the free slots as
  its limit), and the tick is `PollInterval`, 1 s by default (`runtime/node.go`). Measured
  (`TestMeasurePostgresClaimDueAgents`; nothing due, every agent live and idle): 1.8 to 2.1 ms at 1,000 agents, 16 to
  19 ms at 10,000, 152 to 186 ms at 100,000, about 1.5 to 1.9 µs an agent; it matters from about 10,000 live agents
  (2% of each second, per node) and is heavy at 100,000 (15 to 19%).
  **Measured 2026-11-15** (`docs/2026-11-15-proposal-store-window.md`, item 1): the poll reads every actor, due or
  not: Postgres 0.33 / 1.5 / 14.7 / 152 ms at 100 / 1,000 / 10,000 / 100,000 actors; SQLite 2.2 / 21.7 / 221 ms
  under its one lock; memory 140 ms at 10,000. The cure tried on a copy: due messages plus a mark for an
  unfinished turn, by a partial index. L across the three stores (M on Postgres alone). In the store window.
  **Closed 2026-11-17 (pull requests 404 Postgres, 410 SQLite, 411 memory; the plan
  `docs/2026-11-17-plan-k30-open-turns.md`; figures a development machine's).** `agent_open_turn` holds the
  actors whose newest step, in any epoch, is not final, kept by every writer of the steps in its transaction
  (a commit at the flips, a fork's and an import's copied actors, an archive's and a purge's removal); the poll
  reads its candidates, the actors with a due message and those in the table, each by its key (on Postgres an
  array first: joined to the candidates, a plan with no statistics still read 1,235 of 2,000 actors; on SQLite
  a named partial index of the pending messages, `message_pending_idx`). The poll with nothing due, before and
  after, at 20,000 actors: Postgres 28.4 to 0.68 ms (0.25 ms once the consumed messages' index entries are
  vacuumed, flat with 2,000), SQLite 433 to 0.038 ms, memory 591 to 0.022 ms. On two nodes on Postgres and
  Valkey at 20,200 actors, `ClaimDue`'s statement inside the poll's hold of the claim lock 57.4 to 0.74 ms at the
  median and the pause 81 to 16 ms. A commit's cost inside the band of a row's `prev` in every cell; the actor
  row's in-place updates the same. Held by step 1's contract cases (a fork's, an import's and a closed actor's
  open turns), `coordtest.OpenTurnWalk` on every store against the old selection, and the plan tests
  `TestThePollReadsItsCandidatesNotEveryAgent` (Postgres) and `TestThePollSeeksItsCandidates` (SQLite). The
  reports: `docs/2026-11-17-report-k30-before.md`, `-step2.md`, `-step3.md`, `-step4.md`. A database made
  before the change has an empty table (no backfill): an actor mid-turn at the upgrade with nothing due is not
  resumed.
- (decided 2026-11-20 by the coordinator, P3: `_stream_backlog_general` stays, as the comparison tests' reference) **P1 decision (found building the heal's statement, 2026-11-13; the coordinator's).** **Whether
  `_stream_backlog_general` goes.** Since the heal's statement it is reached only by `stream_backlog` with no session and
  `Delivered` (every session's rows, delivered or not), which no product reader, contract scenario or test helper reads;
  the comparison tests call it by name as the reference the three statements are held to. Left in place.
- (closed 2026-11-20 by the stale pass: cured by pull request 344, as its own text says) **K-51.** **P2 gap (found by the Redis store's suites on a real server, ST-16 step 1, 2026-11-15;
  `docs/2026-11-15-report-redis-store-on-a-real-server.md`).** **Every error reply of the Redis server is reported
  `unavailable`, retryable**, by the store's `wrap` (`store/redis/ephemeral.go`): `READONLY`, `OOM`, a script's
  error, `CROSSSLOT`, `MOVED` and `ASK` with redirects off. A refusal that will never succeed cannot be told from a
  server that is down, and a caller that retries `unavailable` retries it for ever. Wanted: the server's own
  answers classified as the SQL stores' are (`storeerr`'s three classes), with the fault cases a real server can
  make. S to M; a store change (Redis only). Not built: with ST-16's step 2 if the coordinator rules so.
  **Cured 2026-11-16 (pull request 344, the store window's item 6).** The store asks a classifier of the
  client's errors (`storeerr/rediserr`, beside the SQL drivers') and says one of three: the server could not be
  reached or said "not now" (a dial, a cut, a timeout, a done context, `LOADING`, `BUSY`, `CLUSTERDOWN`,
  `TRYAGAIN`, a redirect a cluster client follows, and `READONLY` and `OOM`, which a failover and a full
  server answer and which pass with nobody changing the call or the configuration): `unavailable`, retryable;
  the server's own answer to this call, which fails until the call or the configuration changes (`CROSSSLOT`,
  `WRONGTYPE`, a script's error, `NOAUTH`, `NOPERM`, a redirect sent to a client that cannot follow it):
  `internal.store`, not retryable; the reply's word in the details either way and its sentence under the
  cause only; anything else: `internal`. Matched on the client's typed errors and the
  reply's first word, never its sentence. Shown on a real Valkey for each reply the harness can make, and in
  the shared suite's refusals on memory (a new fault, `Refuse`), miniredis and Valkey. No caller retries by the
  code, so none retried a refusal for ever before or fails a turn now; what a client sees differently is in the
  pull request.
- (closed 2026-11-20 by the stale pass: pull request 412, `_stream_prev_search` takes no bitmap scan) **K-26.** **P2 gap (found measuring the heal's statement, 2026-11-13; `docs/read-write.md` §4.6).** **With no statistics
  `_stream_prev` reads every earlier row of the actor.** Its chunk of 64 is read by a bitmap scan of `outbox_pos_idx`,
  which cannot stop at the chunk: 10,002 rows for a heal one row behind (and the pump's read) at 90,000 positions.
  Corrected 2026-11-14 (the pump's page's probe): it does not stop after the first `ANALYZE` in a long session among
  short ones: the kept and the generic plan read the actor's whole earlier history at 1,200 delivered rows, and the
  generic plan at 12,000 (the kept plan at 12,000 seeks 10). Unchanged here, on main and as built alike. The heal's page step has the same shape with no
  statistics (seen 2026-11-13 under the sweeper's probe, `TestTheHealsReadKeepsItsPlanWhateverTheTablesSize`, not
  fixed): a Bitmap Heap Scan of `outbox_pos_idx` reads all of an actor's rows after the cursor and sorts them, 19 read
  for a page of 7, where after `ANALYZE` an Index Scan reads 7; the same with and without a `VACUUM` mid-seed.

  Measured 2026-11-17 (`cli`, `TestMeasurePostgresK26K27`, `tests/load/measure_pg_k26_k27_test.go`; embedded Postgres, one
  actor (the exposed root) with 1,000, 10,000 and 100,000 outbox rows, 50 a commit, all but the last delivered; plans read
  off the connection that keeps them; no statistics = autovacuum off everywhere before the seed, never analyzed; kept = a
  held connection planned at 150 rows after an `ANALYZE`, the table grown with no statistics since). `_stream_prev`'s
  statement, which `StreamBacklog` runs for the heal one row behind and 100 behind and for the pump's read alike (the
  rows read are the same for all three):

  | Session's stream binding | Rows | No statistics | After ANALYZE | Kept young plan |
  |---|---|---|---|---|
  | names no types (`_stream_prev`'s seek) | 1,000 / 10,000 / 100,000 | Index Scan `outbox_pos_idx`, 1 row, 0.00-0.01 ms | the same | the same |
  | names types (`_stream_prev_search`'s chunk) | 1,000 | Index Scan Backward, 10 rows, 0.00 ms | Index Scan Backward, 10 rows, 0.00 ms | Index Scan Backward, 10 rows, 0.01 ms |
  | | 10,000 | **Bitmap Heap Scan, 9,999 rows, 1.5 ms** | Index Scan Backward, 10 rows, 0.01 ms | Index Scan Backward, 10 rows, 0.02 ms |
  | | 100,000 | **Bitmap Heap Scan, 99,999 rows, 16.6 ms (5,535 buffers)** | Index Scan Backward, 10 rows, 0.01 ms | Index Scan Backward, 10 rows, 0.01 ms |

  Reproduced as written, only for a session with a typed stream binding, and only with no statistics at 10,000 rows and
  up: the whole `StreamBacklog` of the pump's read (one undelivered row) is 0.64, 2.0 and 15.6 ms at the three sizes
  with no statistics against 0.65, 0.66 and 0.83 ms after `ANALYZE`. Who pays: the pump's read, after every commit that
  wrote for the outside (so once per reply of that actor), and every page of a heal; it grows by about 0.16 ms per 1,000
  rows of the actor's history, so 100,000 rows cost under 20 ms and a node whose outbox was never analyzed (autovacuum
  analyzes after 10% and 50 rows) is the only place it shows. Not a customer-visible cost at a reachable size; it stays a
  gap in the plan's shape, cured by a statistics-free path (or `ANALYZE` after a bulk load). Not measured here: the
  2026-11-14 case of a long session among short ones after the first `ANALYZE`. Found beside it, the heal's page with
  statistics: see K-27's table.
  Cured 2026-11-17 (`cli`; `_stream_prev_search` takes `SET enable_bitmapscan = off` beside `enable_seqscan`): the prev's seeks and the search read `outbox_pos_idx` with no statistics at 1,000, 10,000 and 100,000 rows, no Bitmap Heap Scan in any cell of `TestMeasurePostgresK26K27`; the after-`ANALYZE` and kept-plan cells are unchanged (a prev seek of 0.002 to 0.007 ms).
- (closed 2026-11-20 by the stale pass: pull request 412; the remainder after `ANALYZE` is K-69) (triaged 2026-11-16 (tsar): accepted, to build) **K-27.** **P2 gap (the pump's page's probe, 2026-11-13).** **A heal's first call with no statistics reads every row after its
  cursor.** `_stream_backlog_stream`'s page on a first call before any `ANALYZE` is a Bitmap Heap Scan of
  `outbox_pos_idx`: 1,205 and 12,005 rows from 0 in the long shape, 105 at 100 behind, then a Sort; the kept and
  generic plans read the page alone.

  Cured 2026-11-17 (`cli`; `_stream_backlog_stream` takes `SET enable_bitmapscan = off` beside `enable_seqscan`, as `_stream_prev_search`): the page's no-statistics cells are all Index Scan `outbox_pos_idx` at 1,000, 10,000 and 100,000 rows, first call from 0 and 100 behind (before, a Bitmap Heap Scan at 1,000 rows, 47.7 ms and 9,921 buffers from 0, 6.6 ms 100 behind); 1,000 rows from 0 now 6.2 ms, 100 behind 6.1 ms. The kept-plan cells are unchanged. The after-`ANALYZE` cells did not change and are K-69.

  Measured 2026-11-17 (`cli`, `TestMeasurePostgresK26K27`, `tests/load/measure_pg_k26_k27_test.go`; the same seed and
  states as K-26). `_stream_backlog_stream`'s page (its scan of the outbox, the page's 100 rows and the range read of the
  rows between them, hence 200 read for a page of 100), the statement's time under `auto_explain` (the whole call is
  1.9-4.9 ms except where marked):

  | Heal's call | Rows | No statistics | After ANALYZE | Kept young plan |
  |---|---|---|---|---|
  | first call from 0 | 1,000 | **Bitmap Heap Scan `outbox_pos_idx`, 1,100 rows, 47.7 ms (9,921 buffers; whole call 10.8 ms)** | Index Scan `outbox_event_pkey`, 200 rows, 6.3 ms | Index Scan `outbox_pos_idx`, 200 rows, 10.0 ms |
  | | 10,000 | Index Scan `outbox_pos_idx`, 200 rows, 6.7 ms | Index Scan `outbox_event_pkey`, 200 rows, 6.5 ms | Index Scan `outbox_pos_idx`, 200 rows, 10.3 ms |
  | | 100,000 | Index Scan `outbox_pos_idx`, 200 rows, 6.6 ms | Index Scan `outbox_event_pkey`, 200 rows, 6.5 ms | Index Scan `outbox_pos_idx`, 200 rows, 10.5 ms |
  | 100 behind | 1,000 | Bitmap Heap Scan, 200 rows, 6.6 ms | Index Scan `outbox_event_pkey`, 200 rows + 900 removed, 6.7 ms | Index Scan `outbox_pos_idx`, 200 rows, 10.4 ms |
  | | 10,000 | Index Scan `outbox_pos_idx`, 200 rows, 7.2 ms | **Index Scan `outbox_event_pkey`, 200 rows + 9,900 removed, 8.7 ms (14,846 buffers)** | Index Scan `outbox_pos_idx`, 200 rows, 10.6 ms |
  | | 100,000 | Index Scan `outbox_pos_idx`, 200 rows, 8.9 ms | **Index Scan `outbox_event_pkey`, 200 rows + 99,900 removed, 32.1 ms (140,502 buffers)** | Index Scan `outbox_pos_idx`, 200 rows, 12.4 ms |

  The gap as written reproduces only at 1,000 rows (a Bitmap Heap Scan of the whole actor, 1,100 rows read: 48 ms under
  `auto_explain`, 10.8 ms the whole call); from 10,000 rows with no statistics the page is an Index Scan that reads the
  page alone, and a kept young plan reads the page alone at every size. The measurement found the reverse shape: after
  `ANALYZE` the planner walks `outbox_event_pkey` for a heal near the end (a heal one row behind removes 99,999 rows by
  filter at 100,000 rows: 26.5 ms, 139,483 buffers; 100 behind 32.1 ms), growing by about 0.3 ms per 1,000 rows of the
  actor's history, with the page's 100 rows; from 0 it is fine because the pkey order matches. (A one-actor database, so
  the pkey walk costs what the actor's rows cost; with other sessions' rows between the actor's it is the K-23 shape.) Who
  pays: the heal's page, once per page of a heal (a tail's open and a lagging follower), not each entry, and the pump
  never (its read is the unpumped index, 0.8-1.4 ms at every size, 4.8 ms for a kept plan at 100,000 rows). Not a
  customer-visible cost at a reachable size (32 ms at 100,000 rows, a heal being rare), but it is linear in the actor's
  whole history, so at about a million rows it would pass 300 ms; worth a row of its own if the heal's page is cured.
- (closed 2026-11-20 by the stale pass: pull request 416, `_owed_calls_of` reads one statement per shape) **K-31.** **P2 gap (found reading the kept plans, 2026-11-13; `docs/read-write.md` §4.6).** **`owed_lifecycle_calls` cannot
  seek a session in its kept plan:** a SQL function inlined in the store's prepared statement, its `(p_session = '' OR
  c.session_id = p_session)` is a `Seq Scan` of `lifecycle_call` in the generic plan; the table holds only calls still
  owed (empty in the test, so no figure). Unchanged by the collation (`lifecycle_call.session_id` was "C" already).

  Measured 2026-11-17 (`cli`, `TestMeasureK31OwedPostgres`, `TestMeasureK31OwedSQLite`, `tests/load/measure_k31_owed_test.go`):
  the one-session read (`deliver`'s: a session's two owed calls among N rows across N sessions; autovacuum off on every
  table), median of runs of 30 calls, and the every-session read (`Retry`, limit 256). "kept" is a held connection that made
  8 reads at 10 rows, then used as the table grew (no statistics); "none" and "analyzed" are planned afresh
  (`plan_cache_mode = force_custom_plan`).

  | Owed rows | State | One session | Every session | Plan node, one session (rows read) |
  |---|---|---|---|---|
  | 10 | kept / none / analyzed | 55 / 92 / 109 µs | 72 / 96 / 97 µs | Seq Scan (2, 8 removed) / Index Scan / Seq Scan |
  | 1,000 | kept / none / analyzed | 96 / 63 / 88 µs | 322 / 344 / 363 µs | Seq Scan (2, 998 removed) / Index Scan / Bitmap Heap |
  | 10,000 | kept / none / analyzed | 355 / 92 / 84 µs | 1.6 / 1.5 / 1.5 ms | Seq Scan (2, 9,998 removed) / Bitmap Heap / Index Scan |
  | 100,000 | kept / none / analyzed | 2.87 ms / 98 / 99 µs | 14.1 / 12.8 / 12.7 ms | Seq Scan (2, 99,998 removed) / Bitmap Heap / Index Scan |

  So the finding holds for a kept plan only: it is a `Seq Scan` of the whole table, 2.9 ms at 100,000 owed rows (the
  sort over the rows that pass is trivial); a plan made for the call (a custom plan, with or without statistics) seeks the
  session through `lifecycle_call_session_idx` at about 0.1 ms at every size. SQLite has the same function shape and no
  seek: `SCAN lifecycle_call` + temp B-tree, with or without `ANALYZE`, 40 µs at 10 rows, 93 µs at 1,000, 0.48 ms at 10,000
  and 5.3 ms at 100,000 (every-session read 14 ms); SQLite prepares per call, so it has no kept plan to worry about, only
  the scan. Who pays: the one-session read runs on the request path of a session's end (`usecase.TerminateSession` calls
  `Lifecycle.Closed` and waits for `deliver`; the archive and purge call `Deleted` the same way, and `runtime`'s
  `sessionMayHaveClosed` runs it after a step's commit on the turn's goroutine); `Retry`'s every-session read is the
  sweep's (background, 12.7 to 14 ms at 100,000, a scan by its nature). Matters? Not at a reachable size: the table holds
  only calls still owed, normally a handful; at 10,000 owed rows (a module failing for 10,000 sessions) a close waits
  0.35 ms more on a kept Postgres plan, at 100,000 about 2.8 ms (SQLite 5 ms). No customer-visible cost; the cure
  (`session_id = p_session` as a separate statement for each case, or a plan the index serves) is a nicety.

  Cured 2026-11-17 (`cli`): one statement a shape, as the stream reads were split for the same trap. `owed_lifecycle_calls`
  chooses by IF between `_owed_calls_of` (`WHERE c.session_id = p_session`, seeking
  `lifecycle_call_session_idx`) and `_owed_calls_all`; SQLite's `OwedLifecycleCalls` builds a statement with the
  `WHERE` only for a named session (`SEARCH lifecycle_call USING INDEX lifecycle_call_session_idx`, no `SCAN`). The same
  rows, order and limit. Pinned by `TestTheOwedCallsReadOfASessionSeeksItsRowsInAKeptPlan`
  (`store/postgres/plans/owed_plan_test.go`: a held connection's 12 reads, the table grown from 10 to 20,000 rows after the
  eighth; red before, the kept and the generic plan a `Seq Scan` with 20,008 rows removed) and
  `TestOwedLifecycleCallsOfASessionSeekItsRows` (`store/sqlite/owed_plan_test.go`). The probe, kept cell, one session, before
  and after: 10 rows 55 / 61 µs, 1,000 rows 96 / 55 µs, 10,000 rows 355 / 37 µs, 100,000 rows 2.87 ms (`Seq Scan`, 99,998
  removed) / 63 µs (`Index Scan` using `lifecycle_call_session_idx`, 2 rows read); the every-session read is unchanged by
  design (3.6 ms at 100,000 after, 14 ms before in the earlier run).
- (closed 2026-11-20 by the stale pass: a record, not a gap; `BenchmarkAForwardReadOfTheLedger` keeps its `moving` and `still` cases) **P2 hygiene (2026-11-14).** **The forward read's first measurement was of an unchanged head.** The 23 ms and
  261 ms first given for a forward read (10,000 and 100,000 rows) were read at a head that did not move, where the
  book is reused; a followed page meets a moved head on almost every read, and pays the assembly (the row above). The
  rule: a benchmark of a read through the books moves the head, with the unchanged head beside it as a second case
  (`BenchmarkAForwardReadOfTheLedger`: `moving`, `still`).
- (closed 2026-11-20 by the stale pass: measured 2026-11-19 and closed, not to build; pull request 469, its probe fixed by 475) (triaged 2026-11-16 (tsar): kept at P2, not scheduled) **K-39.** **P2 gap (found making the SQLite store's queue visible, 2026-11-12; `docs/read-write.md` W2).** **The planes
  and the modules take the SQLite store's one connection without its mutex, and are not timed per call.** The
  catalog, the directory, the secret plane and the modules open their stores on the kernel's handle
  (`(*sqlite.Store).DB()`); while one of them holds the connection a kernel call waits for it holding the
  store's mutex, and every other kernel call waits behind that. The kernel's own calls are measured now
  (`store_wait` on the reflection, the `store_wait` event); theirs show only as the pool's wait count and
  duration, which are not small: 15 waits and about 51 ms in one short test session, from the catalog alone.
  A wrapper at the driver cannot name the caller, and timing each call is a change in each plane and module.
  Wanted: their calls timed and named, or a connection of their own.
  Shown 2026-11-17: no correctness fault (`store/sqlite/sharedhandle_test.go`:
  `TestAPlaneWaitsOutAKernelTransactionAndNeverRunsInsideIt`, `TestAKernelWriteWaitsOutAPlaneTransactionAndLandsAfterIt`,
  `TestAKernelCallCancelledWhileWaitingOnAPlaneIsUnavailable`, `TestAPlaneCancelledWhileWaitingOnAKernelTransactionLeavesItAlone`,
  `TestManyKernelWritesAndPlaneWritesNeverTearOrLose`, and `TestVacuity_ABusyHolderOutsideThePoolDoesSurfaceBusy`, which
  shows a holder outside the pool does give SQLITE_BUSY, so the others are not vacuous); one connection hands itself to one
  holder, a transaction holds it to its end, so a plane's statement never runs inside a kernel transaction nor the reverse,
  a waiter blocks in the pool (`Pool.WaitCount`), not in SQLite, no write is lost or torn, and a kernel call cancelled while
  it waits on a plane returns `unavailable` (retryable) and frees the mutex; the cost is the wait (as the row says).
  **Measured 2026-11-19 and closed** (`tests/load/measure_k39_shared_handle_test.go`, tag `measure`, `TestMeasureK39SharedHandle`;
  a development machine in the quiet slot, 3 rounds, each running both arms in alternating order, the median of rounds).
  - **The arms.** Every plane and the memory module are on the kernel's handle ("shared", as built), or on a handle of
    their own, a second SQLite file ("separate"). The root's options allow that with no change outside the test.
  - **The workload.** One agent per session, each turn reading the catalog and making a memory `recall` and
    `remember`. The scripted model answers at once. 200 turns per session, 5 warm-up turns discarded.
  - **1 session:** turn p50 7.26 / 7.25 ms and p99 10.55 / 10.54 ms (shared / separate), 134.6 / 133.9 turns a second;
    the kernel's pool waited 3 times, 0.48 ms in all. No cost.
  - **4 sessions:** turn p50 22.4 / 21.6 ms and p99 31.1 / 29.0 ms (each round: 30.0 to 32.4 against 28.6 to 29.1);
    176 / 182 turns a second (172 to 176 against 181 to 183). The kernel's pool waited 5,650 times for 1.87 s in the
    shared arm and never in the separate one. Yet the kernel's own mutex wait was no lower in the separate arm (mean
    0.73 / 0.84 ms a call), and nor were its calls' p99 (5.6 / 5.9 ms): SQLite's one writer serializes the work
    either way, and the wait moves from the pool to the mutex.
  - **What it costs:** 3 to 4% of throughput and about 2 ms at a turn's p99, at four sessions each turning as fast as
    a scripted model allows. A real turn waits on a model for hundreds of milliseconds to seconds, so the share is
    smaller still.
  - **The verdict:** a connection of the planes' own, or timing each plane's call, is not worth its change on a
    single-node store. The row is closed. Reopen it if a SQLite deployment runs many concurrent sessions with fast
    turns.
- (closed 2026-11-20 by the stale pass: pull request 417, `domain.OpenTurnBackoff`) (triaged 2026-11-16 (tsar): kept at P2, not scheduled) **K-40.** **P2 gap.** **No backoff between retries of a crashed turn** (the forged-bundle pass, 2026-11-14, `docs/2026-11-14-report-sdk-type-rules-survey.md`): a turn that crashes under `onCrash: retry` is run again at the next claim, at once, `lifetime.maxRetries` times (3 by default, at most `domain.MaxRetriesCeiling`, 10), then parks. Three immediate reruns of a deterministic failure cost little, but a provider's bad minute is retried three times inside that minute and then parks, the opposite of what a retry is for (a provider failure the gateway classifies already takes a retry wake; this is every other crash). Proposal: a backoff on the session's clock (a self-addressed retry wake per crash, so tests never sleep), the park after the last. `TestForgedBundleRetryBoundStopsAtTheCeiling` and `crashCost` (`forged_bundle_test.go`) assert the clock never moves today and change with it.
  **Option B tried and withdrawn (2026-11-17, `cli`; the coordinator's ruling).** B parked a crashed turn with a
  self-addressed retry wake on the session's clock (5 s doubling to 1 min, bound `lifetime.maxRetries`), as a provider
  park does: the crash ended with a final step. The check made first passed, but for the LLM loop only: an agent's
  history keeps its committed items once each across a final step (`TestAProviderRetryWakeKeepsTheCommittedItemsOnce`,
  `TestAProviderRetryWakeAtStepOneBringsTheBatchAgain`, never pushed); a provider park only ever happens to the loop.
  For a script actor B breaks `docs/model.md` §2.3's resume (recorded calls answered from the ledger, the same
  batch): `scnResumeAcrossTwoCrashes` failed ("call one ran 3 times", where the contract says once, and the retried
  behavior read `abc|` for `abc|go`, its batch consumed by step 1), and `scnPanicOnceThenRetry`,
  `scnParkRetryAndUnpark`, `scnSDKBehaviors` and three Activity tests failed with it. A script's recorded calls must
  never run again on a retry. Holding the resume on the crashed node (C) is not taken either. **The cure:** the crash
  keeps its non-final marker, and the claim of an unfinished turn honors a backoff (a not-before the marker sets):
  a store change on every store (`ClaimDue`, `ClaimAgent`, the resumed claim's `FailedTurns`), `backend`'s, after
  K-30's step 4 (the open-turn table, `agent_open_turn`, is its natural place).
  **Closed 2026-11-17 (pull request 417; the plan `docs/2026-11-17-plan-k40-crash-backoff.md`, the coordinator's
  rulings in it; figures `docs/2026-11-17-report-k40.md`, a development machine's).** An actor whose turn is open is
  not claimed before its newest step's commit time plus `domain.OpenTurnBackoff(failed_turns)`: 0 for a first
  retry (a crash, a deploy's cut and a dead node resume at once, as before), then 5 s doubling to 60 s; derived, on
  the claim's own clock, no new field; a due terminate or unpark claims during the wait, anything else waits. The
  rule is in every store's `ClaimDue` and `ClaimAgent`, which every claim route reaches (the crashed resident is
  forgotten); held by seven contract cases, the wake-path explorer's `crash-again` state on three stores (W24), the
  `CrashBackoff` scenario (a script's recorded call runs once) and the stress model. Twenty-one existing tests that
  asserted the retry at once now move their clock to the store's not-before (listed in the pull request). The poll
  with no open turn is unchanged within the spread; with three open turns waiting, about 0.03 ms more on Postgres
  and 0.06 ms on SQLite, flat with the database. A chaos replay on a `--dev` node waits real time on a repeated
  crash, by the node-time ruling.
- (closed 2026-11-20, built) **K-77, P2 bug (2026-11-20, the owner's ruling on K-43's third point; not built).** **A partition post's open takes no steps cap.** An open made by a post to a partition skips the steps cap every other open applies; it takes the same caps as any open.
  **The stale pass (2026-11-20).** The settings' steps cap does apply to a partition post's open (`usecase/create_session.go`); what it lacks is the open's own cap, since `PostToPartitionCmd` carries no `Steps`.
  **Built 2026-11-20 (`cli`).** `PostToPartitionCmd.Steps` reaches the open the post makes (a post reaching a running session ignores it); the route's body takes `steps` as the session open's does; `@arbor/client` 0.2.2. Tests: `TestPostToPartition_AnOpenTakesTheOpensStepsCap`, `TestPostToPartition_ANegativeStepsCapIsRefused`, `TestPostToPartitionRouteTakesSteps`.
- (closed 2026-11-21 by the coordinator, latent: no use case calls `KillSubtree`; the rule stands for whoever builds a kill route: the use case is handed a pump from the root, with the test of an outcome on a connected tail and on one that connects just after, with no sweep) **P3 gap (found listing the outbox's writers, 2026-11-13; `docs/read-write.md` W7).** **A use case that reaches
  `KillSubtree` must pump the session afterwards.** A kill that closes a session's last live actor writes the
  session's outcome row in the store call itself, outside any commit, and only a turn's commit pumps: the outcome
  would reach a tail by the sweeper alone, about 70 seconds later at the defaults. No use case calls `KillSubtree`
  today (the dev node's chaos decorator and the routed store pass it through), so nothing is built; whoever builds
  a kill route hands the use case a pump from the root and adds the test (an outcome on a connected tail, and on
  one that connects just after, with no sweep).
- (closed 2026-11-21, built) **P3 console row (2026-11-16, with K-5; `docs/console-handoff/2026-11-16-own-close-ends-subtree.md`).** **The
  Activity read cannot tell a child ended with its parent from a child an operator terminated**: the row is the
  same; the ledger's write tells them apart (the cascaded terminates are in the parent's closing write) and the
  Activity read does not carry it. An act's cause, not a new end reason.
  **Built 2026-11-21 (`cli`).** A heard terminate's act carries `end_cause`, read off the rows the write already holds: `{kind: parent_closed, parent, step}` ("Ended with its parent …") when the terminate is one of a parent's closing write, `{kind: terminated, by?}` ("Was terminated by an operator") when it is a write of its own (`usecase/session_activity.go`; `TestAChildEndedWithItsParentSaysSo`, `TestAChildAnOperatorTerminatedSaysSo`).
- (closed 2026-11-21, built) **P3 hygiene.** **A check's expected and seen are its name and reason** (wave 2): the verdict
  type has no separate fields for them; the cell view wants both. Add them to the verdict.
  **Built 2026-11-21 (`cli`).** `check.Verdict` carries `expected` and `seen` beside `name` and `reason`, filled for every check kind (`na` has no `seen`); the run's cell view (`CheckRow`) reads them and carries `name` and `reason` too (`TestVerdictCarriesExpectedAndSeen`, `TestARunsCellView`; `docs/console-handoff/2026-11-21-check-verdict-expected-seen.md`).
- (closed 2026-11-21, built) **P3 polish (found closing W8, 2026-11-13; `docs/read-write.md` §4.4).** **A ledger follow sends each step
  twice: in its `step` row's `ledger` frame and again as a `step` frame.** The frame carries nothing the row does not,
  and it is why a follow needs a rule about frame order and a repeat after a reconnect. Who reads `step` frames
  today: the CLI's `arbor admin session watch` (`cli/watch.go`), which prints them; the console does not follow
  `/ledger` (it reads `view/ledger`), and `@arbor/client` has no ledger follow. Wanted, when the console's and the
  CLI's readers are next touched: the follow sends rows alone and the readers take a step from its row.
  **Built 2026-11-21 (`cli`).** The ledger follow sends rows alone (`httpapi/ledger.go`); `arbor admin session watch` prints a step from its `ledger` row, the same line as before, and `@arbor/client` 0.2.4's `followLedger` reads a step from `frame.entry.step` (`TestALedgerFollowSendsNoStepFrameAndEachStepOnceAsItsRow`, `TestALedgerFollowCutAfterAnyFrameAndResumedHoldsEveryStepOnce`, `TestWatchPrintsAStepFromItsLedgerRow`; `docs/console-handoff/2026-11-21-ledger-follow-rows-only.md`).
- (closed 2026-11-22, built) **P1 defect, customer impact, M, owner `cli`, unblocked (2026-11-21, found by `devops` recording cast 1; the coordinator's ruling; raised from P2 and unblocked 2026-11-22: it stops a new user at step 4 of docs/getting-started.md, whose first agent reply arrived after `follow --until reply` had ended, so it is fixed when found rather than waiting on the store branch's clock; `backend` lifts `Inbox.MessageByID` from `store-fixes` onto `main` with its contract tests on every store, then `cli` builds the cure below).** **When the cure lands, switch docs/getting-started.md steps 4 and 5 back from `--for 30s` to `--until reply` and drop its note.** **`arbor session chat --until reply`, and `session follow --until reply` for a caller without `ledger.read`, can end before the reply.** Pull request 601 made follow and run end on the entry root's step that consumed the post, read from the ledger, so a ledger reader waits right. chat still ends on the first `reply` event after the send, and a participant's follow still on `last_turn_at` at or past the post's time: a turn already running when the post landed (the one the join woke) ends after it and is taken for the answer.
  Cure, as ruled: the message's own route, `GET …/sessions/{id}/messages/{mid}` (wherever the route table's nouns put it), answers `consumed_pos`, the message row's `processed_pos` (absent or 0 until consumed), through `Inbox.MessageByID` (the store branch's 44th method; no new method, no column); only the message's sender or an operator may ask, and the message must be addressed where the caller says. The post's 202 already carries `message_id`. follow (ledger readers and participants alike), run and chat end with one rule: the first final reply of the entry root past `consumed_pos`, or the root closed; 601's ledger loop goes onto it, its red test kept. One change, no alias: the route table's `Access` line, httpapi, `@arbor/client`, the CLI, the docs. Tests: the gate (another participant may not ask), the race for a participant and for chat, a reply that lands late from an earlier turn, a timer consumed after the post, a closed root ending the wait.
  **Built 2026-11-22 (`cli`).** A `posted` entry of the outbox carries its message's id (`OutsideEntry.MessageID`, every store: the memory and SQLite reads fill it from the row they already read, Postgres's `outside_since` returns it as `message_id`; `TestAPostOutsideCarriesItsMessageID` in the contract suite, the stress generator's version 8), and `GET …/sessions/{id}/messages/{mid}[?agent=]` (`messages.get`, `usecase.GetMessage` over `Inbox.MessageByID`) answers it with `consumed_pos` to its sender or an operator (`TestGetMessageRefusesAnotherParticipant`, `TestGetMessageRefusesAMessageAddressedElsewhere`, `TestGetMessageAdmitsAnOperator`, `TestGetMessageAdmitsTheSender`, `TestGetMessageIsConsumedPastTheTurnRunningWhenItLanded`). `follow --until reply` (ledger readers and participants alike, no ledger read), `session chat` and `run` end by one rule, `replyRule` (`cli/replyrule.go`): the first final reply of the entry root past `consumed_pos`, or the root closed (`TestSessionFollowUntilReplyIgnoresATurnRunningAtThePost` is 601's case kept on the new rule, `TestChatIgnoresAReplyOfATurnRunningAtTheSend`, `TestSessionFollowUntilReplyIgnoresATurnOfATimerBeforeThePostIsConsumed`, `TestSessionFollowUntilReplyEndsWhenTheRootCloses`, `TestSessionFollowUntilReplyWaitsForItsOwnPost`); `@arbor/client` 0.2.5 reads it as `session.message(id)`; docs/getting-started.md uses `--until reply --for 60s` again (`docs/console-handoff/2026-11-22-posted-entry-carries-message-id.md`).

- (closed 2026-12-17, built) **P1 security (2026-12-17; `backend`).** **The fleet's private key was reachable by an app's `secret:` reference.** **Closed with pull request 930 (`backend`); the forward to the other line is pull request 933.** The node's own secret names are reserved against an app's reference, they are a record kind of their own (`secrets.KindNode`) no reference reads, and a header value is resolved by `secrets.ResolveTemplate` over `domain.SplitReferences`, which resolves the references as written and never passes a substituted placeholder to a resolver.
- (closed 2026-12-17, built) **P1 security (2026-12-17; `backend`).** **The node's process environment was readable by an app's reference.** `${NAME}` and the `secret:` fallback read any variable of the node's process, `ARBOR_SECRET` among them. **Closed with pull request 936 (`backend`); the forward is pull request 938.** The process is asked only for names the operator lists (`secrets.Env`'s allowlist), the writers, the manifest check (`ManifestEnvRefDetails`) and the use time each refuse an unlisted name, and a padded name is never read.
- (closed 2026-12-17, built) **P1 security (2026-12-17; `backend`).** **The root key's reference was reachable through an embedder's resolver.** **Closed with pull request 940 (`backend`); the forward is pull request 942.** `domain.NamesRootKey` compares a reference with the root key's (`--master-key-ref`, or the convention `secret:env/root`) by identity in any spelling, and the chain refuses it before the plane, the environment or an embedder's resolver is asked; the writers refuse it (detail `root_key`). A resolver that reaches the same secret under another name must not be given the root key (`WithSecretResolver`'s doc).
- (closed 2026-12-17, built; the forward is pending) **P2 bug (2026-12-17; `backend`).** **An agent's first `ws_shell` was not held by `coding.approve` before the workspace's row existed.** **Closed with pull request 943 (`backend`); the forward is pull request 944, pending.** `approvePatterns` takes the settings' `coding.approve` (as the open writes it) when the row is not yet there, and a failed row read fails the call retryable and sends nothing.
- (closed 2026-12-18 with pull request 947: the harness's end check read a node that was still running; it now runs after `cancel(); <-done`, so the note and the walk are compared on a settled ledger) **P2 bug (2026-12-17, found in a full `-race` run on the root-key branch; `backend`; `docs/flakes.md`, the entry
  for `TestScenariosOnSQLite/AForkOfAnOpenActivityOwesItsOwnChildren`).** **An activity note at the write and the
  Activity walk at the read can disagree about a forked open activity's owed reports.** The harness's end check
  (`arbortest.go:281`, `requireActivityNotes`, in the node's cleanup) failed once: in the origin session
  `scouts.…010`, the lead's note at step 32 says it is owed reports by scouts 012 and 013, while the walk puts
  013's report before step 32 and expects only 012. The scenario's own assertions held, and the test then passed
  10 of 10 under `-race -count=10`. The scouts keep running while the test forks, so one ordering of 013's report
  against the lead's step at 32 makes the note (computed when the step is written) and the walk (computed when it
  is read) differ. One of the two computations is wrong, and finding which is the work: it may be an ordering
  defect in how a step's owed set is taken at the write, or in how the walk places a report that lands at the same
  moment. Not a test to quieten (the coordinator, 2026-12-17). Start from the scenario
  (`tests/scenarios/scenario_activity_note_test.go`) with a harness that pins the two orderings of 013's report.

## The standard library

- (closed 2026-12-18, built: a stdio server's environment is built from scratch, `stdioEnv`: a minimal base of PATH, HOME, TMPDIR, USER, LOGNAME, the locale and TZ from the node, then the entry's own `env`; `TestAStdioServerGetsAMinimalEnvironmentNotTheNodes`) **P2 gap (2026-12-17, found by the recheck of the environment-reference pass; `backend`).** **A configured stdio
  MCP server inherits the node's whole process environment.** `tools/mcp/mcp.go:798` sets `cmd.Env = os.Environ()`,
  so the child holds `ARBOR_SECRET`, the database URLs and any cloud credentials the node was started with. The
  command comes from the operator's tools file, never from settings or a bundle, so no app reaches it, and
  `internal/boundaries`' list of environment readers names the file for that reason (its reason text there says the
  file expands references, which it does not; correct it with the cure). A third-party MCP server the operator
  configures nevertheless holds the node's secrets. Cure: build the child's environment from scratch, as
  `tools/mcp/command.go` does, plus the server's declared `env`, and say in the tools file's documentation that a
  server sees nothing else. Agreed as P2 by the coordinator, built next after the activity-note question below; S.
- (closed 2026-11-23 by `backend`, branch `p3-gaps`: no caller hands `invoke` a nil staging (every `runTool` caller passes its call's bucket), so the branch was unreachable; it is gone, and each attempt stages into its own bucket always) **P3 gap (left from the tool retry's row when it closed, 2026-11-20).** **When the loop's staging is nil, a tool handle's events go straight to the run's and are not per attempt**, so a failed attempt's events are not dropped in that case (`loop/toolretry.go`).

- **P2 gap, S, owner `backend`, done 2026-11-22 (found by the coordinator reading cast 08's Sonnet record: 117 calls, about 1,450 input tokens each, `cache_read` and `cache_write` 0 on every one).** **No request ever asks the provider to cache a prompt prefix.** The Anthropic provider honours a part's `promptCacheBreakpoint` (`model/anthropic/anthropic.go`, `cacheControl`; `model.Capabilities.CacheControl`), but nothing outside two tests sets one: not the loop, not the SDK (no `sdk/src` surface names it), not the shipped apps. The instructions become system blocks with none (`textBlock(s, nil)`), and the tools carry none. So every call on Anthropic pays the whole prompt at the input rate and its latency, and a turn's later calls (after each tool result) resend the same prefix uncached. The usage and the price sheet already read and price cache reads and writes (`domain.Usage`, `ModelPrice.CacheRead`/`CacheWrite`).
  Wanted: the provider marks the stable prefix itself when the request carries no breakpoint of its own: one at the end of the system blocks (with the tools before them), and one at the end of the newest message, so the conversation so far is read from the cache on the next call (Anthropic allows four). A prefix below the model's minimum is simply not cached, so the marks are safe on a short prompt. A cache write costs more than plain input, so a one-call session pays slightly more; any turn with a tool call or a second message gains it back. Tests: the request's blocks carry `cache_control` where named, an explicit breakpoint is kept and not doubled, the providers without `CacheControl` send none; a cast re-run reads `cache_read` above 0 from the second call.
  **Done 2026-11-22 (`backend`):** the Anthropic provider marks the end of the system blocks (the last tool when there is none) and the end of the newest message when a request marks no breakpoint of its own (`model/anthropic/anthropic.go`, `cacheDefault`); a request's own marks are sent alone, more than four refused before sending, no TTL named (five minutes). Live on claude-sonnet-5-5 through the gateway (`TestLiveThePromptCacheIsWrittenThenRead`, tag `live`): call 1 wrote 5,445 tokens (2.43 s), call 2 read 5,445 and wrote 22 (1.44 s).
### The loop

- (closed 2026-11-21, split by the coordinator's ruling: the owner wants bugs before features, and the row's two open parts are new capability, not wrong behaviour. An operator's word on a parked call's outcome and an MCP tool's `interrupted` setting in an app's configuration are rows of `docs/roadmap.md` (the standard library, the loop), each with its proposal; the console's label of an interrupted approval is a console-handoff entry for `ui` (`docs/console-handoff/2026-11-21-interrupted-approval-label.md`; `HeldCall.Interrupted` is on the wire); an approved rerun that crashes again is asked again by decision, as the row said) **P2 gap.** **The interrupted setting, left out** (built 2026-11-13: a call in flight at a crash
  follows its tool's `interrupted`, replay, unknown, ask or park, `docs/model.md` §3.1 "Resume";
  the defaults need nobody; `docs/held-calls.md` §2.3). Left out: an unpark carries no word on the
  call, so the operator cannot say "it completed" for a parked call (the turn reads unknown; an
  `ask` call can be answered `{result}`); the console shows an interrupted approval as any approval
  until it reads `interrupted` (`docs/console-handoff.md`); a deployment sets an MCP tool's setting
  in the tools file only, not in an app's configuration; an approved rerun that crashes again is
  asked again (a new interruption, by decision).
- **P1 feature, built.** **A replay's timers** (owner, 2026-11-08, after Q4): a replay could not
  advance a timer, so a cell waited for the fork's own timer in real time, bounded by the cell
  timeout, and an hour-long approval timeout hit it. Built 2026-11-10 as a session's clock (`sc`,
  replacing `rt`'s `Inbox.MakeDue` and its matching of the fork's timer to the origin's as the
  n-th of its class): `Sessions.AdvanceClock`, the store's 43rd method, moves a session's
  messages not yet due earlier in one statement and records the offset on the session row and in
  a `clock_advanced` fact; the replay spends the origin's time between inputs on the fork's clock,
  advancing it to each of the fork's timers within the gap, so a timer the candidate set
  differently fires or not as it would have in the origin's time and nothing diverges; the
  operator's and the app author's verb is `POST /v1/admin/sessions/{id}/clock/advance` (`arbor
  admin session clock advance`), on a fork, a replay's session or a dev node. Left open: what a
  behavior sees as now is still the node's clock (not one seam: the script host's clock, the
  loop's deadlines kept in state and facts; `docs/model.md` §2.11 lists them); a fork's copied
  timers keep the origin's absolute dues.
- (closed 2026-11-20 with pull request 483: the call this turn decided takes its answer, any decision, not only an interrupted approval's, `r.hold.decided`; a resumed turn's decisions keep the crash branch; `TestRunAnInnerCallHeldAtRunTimeTakesItsAnswer`, approved and denied under no setting, ask and park, and `ctx.pending` answered by a result, red on main before the fix) **P1 defect, read, not run.** **A run program's inner call that holds at run time
  (`ctx.needsApproval`, `ctx.pending`) on a tool whose setting is not replay** writes its `begun`
  entry before it runs, and the hold does not clear it; on the answer the program runs again and
  the inner call's record is begun with no outcome, so the resume rule's in-flight branch takes it
  (read "outcome unknown", or asks, or parks) instead of the answer (`loop/program.go`, `call`).
  The interrupted approval's own answer is excepted (`callDecision.interrupted`); the general case
  wants the same exception for any call this turn decided (`r.hold.decided`, not the crash branch).
  Found 2026-11-13 while building the setting; no test exercises a run-time hold inside a program.
- (closed 2026-11-20, built) **P2 gap.** **Retry on a tool, left open** (2026-10-11, `docs/model.md` §3.1; the duplicate
  send fixed 2026-11-08, `c5c4bdd1`: a failed attempt is dropped whole, the script host's
  sends, spawns, labels and module events with the loop's state change and journal
  placeholder, `domain.DroppableCall`): no jitter on the backoff; the retry is code-only (no
  environment setting tunes it) and not in the contract; a failed attempt's
  `<module>.exchange` event is dropped with its other events, so the ledger keeps its code
  and reason, not its exchange; when the loop's staging is nil a handle's events go straight
  to the run's and are not per attempt.
  **Built 2026-11-20 (`cli`).** The backoff is jittered (equal jitter, the wait in [base/2, base], drawn from the run's seeded random, `loop/toolretry.go`), and a failed attempt's `<module>.exchange` events are kept, marked `failed_attempt: n`, while its other events stay dropped (`TestTheBackoffIsJitteredFromTheInjectedRandom`, `TestAFailedAttemptsExchangeIsKeptAndMarked`). The retry's environment setting moved to `docs/roadmap.md` as a feature; the nil-staging edge stays a P3 row in `docs/bugs.md`.
- (closed 2026-11-20, built) **P2 hygiene.** **A program's wall clock is real time.** The `run` tool's `timeout` is a
  `context.WithTimeout`, as a hook's is, not the injected clock, so a test cannot move it
  (2026-11-05).
  **Built 2026-11-20 (`cli`).** `script.Options.WithTimeout` derives the program's and a hook's deadline; the root sets it over the node's timers (`timeoutOn`, `clock.go`), the wall clock when none are given. Tests: `TestProgramTimeoutIsTheSeams`, `TestRunTimeoutFollowsTheNodesTimers`.

### Resource modules

- (closed 2026-11-21 with pull request 534: a module's tool declares itself recorded (`module.Tool.Recorded`, `domain.LoopTool.Recorded`), the loop treats it as an external tool, and a fork answers it from the origin's record; every `ws_` tool is recorded, so a replay sends nothing to a fresh workspace; `ws_push` is destructive, and a live fork runs a destructive tool only where a row names it (`tool:<name>`), the every-tool row not enough; the probe scenario that re-runs a workspace names `tool` and `tool:ws_push` live; `TestForkAnswersAModulesRecordedToolFromTheOrigin`, `TestForkAnswersAHeldRecordedModuleToolWithoutStagingOrHolding`, `TestALiveForkRunsADestructiveToolOnlyWhereARowNamesIt`) **P2 gap (coding toolset, W1).** **A module's tool is never answered from the record in a replay**
  (`loop/fork.go`: only the registry's and the bundle's tools are recordable), so a replay of a
  session that used a workspace sends the `ws_` calls to a fresh workspace, which performs them
  again; a fork with live tools is right. A loop change: a module tool declares itself recordable
  and a replay answers it from the origin's record, as it answers a registry tool's (the W1 builder
  stopped at the rule against loop changes, 2026-11-09).
- (closed 2026-11-20 with pull request 513: the loop keeps its one blocked read while the store serves it; refused once as CROSSSLOT (internal.store, reply `crossslot`), it waits on each session with a read of its own for the module's life, the first answer ending the rest; at most `Deps.WaitSessions` sessions at once, an eighth of `--redis-readers` (32 at the default 256), those whose streams carried entries most recently first; a session past the bound is delivered at the next pass, at most the poll (5 s) late; `TestOnAClusterTheLoopWaitsOnEachSessionApart` and, on a real Valkey cluster, `TestOnAValkeyClusterEverySessionIsDeliveredWithoutThePoll`, both red on main) **P2 gap (found by the Redis store's suites on a real cluster, ST-16 step 1, 2026-11-15; read in the code, not
  run; `docs/2026-11-15-report-redis-store-on-a-real-server.md`).** **The outbound module's wait reads the cursors of
  every session in one call, which a Redis cluster refuses** (`module/outbound/deliver.go`: one blocking
  `ReadStreams` over all sessions' keys; a cluster answers `CROSSSLOT` when two are in different slots). The wait
  then logs a warning and falls back to its poll interval, so deliveries are late by that interval on every
  cluster of more than one session. Wanted: a wait per slot or per session, or one the store can serve on a
  cluster. S to M; the module's, no kernel store change.
- **P3 deferred.** **An owner cannot share its instance** (deferred by the owner, 2026-11-05, until a
  use case asks). Built that day (`2c27d04` to `a55d8b2`; `docs/2026-10-04-design-resource.md` §4,
  the second amendment): creating takes a grant (`artifacts.create[:<kind>]`, or
  `artifacts.write`), whoever creates an instance owns it on every kind (the
  `owner: true` flag is gone), an owner writes its own only while its role holds
  `create` on the kind, and an owner with no grant (an actor's write named it) reads
  its own and writes nothing. Sharing would be grants per instance in the module's
  store, share and unshare operations, and the kind as the ceiling. Also open: who
  owns what an actor creates stays "whoever its write names, else nobody"; an
  anonymous participant granted `create` makes an instance nobody owns.
- **P1 program, built.** **The configuration model** (`docs/configuration-model.md`,
  2026-11-10, §5 to §8; the owner's: struct tags, one function, components with one shape, secrets by
  scope): C1 the `arbor` struct tag (`scope=env|app|actor|session`, `live`, `secret`) on every section
  of `domain.AppSettings`, `domain.KeyPolicy` and `domain.Resolve`, the schema tree generated from the
  walk, every writer asking the function, the session level as `--set` for tagged keys; C2 the
  module's `Settings()` face, the sections moved into their modules and composed by the catalog,
  `actor.<name>.<component>.*` generic, `capability.<component>` the one enablement; C3 the secret
  plane (`secrets.Store`, the resolver chain, the records' routes and CLI, the per-scope keys and the
  envelope on the payload codec's seam, erase by key destruction), on which the connections module then
  builds. §9 holds the owner's decisions. Built 2026-11-10 (C1 `b31911cc`, C2 `e2e3a5aa`, C3 `558a5cc9`;
  §10 holds the builders' decisions); the payload codec's envelope over the cipher is the content
  encryption row's.
- **P1 feature, built.** **The coding toolset** (owner, 2026-11-09; `docs/2026-11-09-design-coding-tools.md`, written the
  same day from the research in `docs/research/coding-tools-2026-11-09/`; ordered above content
  encryption and replay timers for a real use case): a `coding` resource module with a workspace
  abstraction (local first; `path`, `git` and `empty` providers), seven Go tools (`file_read`,
  `file_write`, `file_edit`, `file_list`, `glob`, `grep`, `shell`) and `process` with a held
  `wait`, path rules and a protected list, the shell only under Seatbelt or bubblewrap with a
  domain-allowlist proxy and an allowlisted environment, approvals by parsed invocation,
  checkpoints as git the agent cannot reach, the `git` provider's branch and `deliver`, and the
  browser through `playwright-mcp` so an agent can see the web app it runs. W1 the workspace and
  file tools, W2 the shell, sandbox and browser, W3 `patch`, the outline and the multi-edit; the
  remote workspace (Cloudflare's sandbox) the next program. Built 2026-11-10 (W1 `988f7b6c`'s line,
  W2 `c2a266a4`, W3 `8914ad2f`: the partition on the row, `patch`, `outline`, the multi-edit, the
  workspace protocol `docs/workspace-protocol.md` with its client, reference server and conformance
  suite, the `docker` and `cloudflare` provider records, `arbor workspace-server` and its Dockerfile;
  §9 holds the decisions). Left, with the reason in §9: tree-sitter (cgo), the node's own local
  workspaces not yet behind the protocol interface, no Cloudflare Worker (Loa Edge Services'),
  preview URLs and the browser for a remote workspace, remote notices forgotten across a node
  restart until the workspace's next command, streamed output unread by the node, and the held
  calls of a workspace its provider lost whole (its disk gone) never answered. The
  conformance suite runs outside a test since 2026-11-11 (built 2026-11-11, branch
  `ws-conformance`): `arbor workspace-server conformance --endpoint <url>` runs its checks
  (seventeen since the held notice) against any server, its own seeded repository over git's smart HTTP or the caller's
  (`--repo`), for the Worker's implementer (`docs/workspace-protocol.md` §11); its first run
  against a real `arbor workspace-server` found the proxy's socket path past 104 bytes under a
  long `--root` (every shell failed), fixed the same day. The protocol, its providers and the
  conformance command were retired on 2026-11-12 (the row under "Loa Workspace").
- (closed 2026-11-20 by the stale pass: built 2026-11-17, as its own text says) (was K-15 in the kernel's table; not a kernel row, second read 2026-11-15) **P2 gap (found proving a declared outbound target across a restart, 2026-11-13;
  `TestADeclaredTargetAcrossAFlushedStream`, `module/outbound/catchup_test.go`).** **After a restart that flushed
  the stream cache, an outbound target's entries that were pumped but not yet delivered wait for the session's next
  new entry, or its close.** The module catches a cursor up from the ledger only when a read of the stream returns
  entries or the cursor is closing (`lost`, `module/outbound/deliver.go`), so on a quiet session a webhook's delivery
  is late with no bound; nothing is lost. Wanted: the module's start catches each cursor up from the ledger without
  waiting for a new entry, with a test on a quiet session.
  **Built 2026-11-17 (customer impact; `cli`, the coordinator's ruling).** Red first: `TestAQuietSessionsEntriesArriveAfterAFlushedStream`
  (an hour of passes after a restart left the in-flight entry undelivered). A cursor whose stream read returns nothing
  reads the ledger past its position once per position since the module started (`Module.checked`), whatever the
  stream holds, at most a batch of such reads a pass (`TestQuietCatchUpsAreBoundedPerPass`); a restart reads again.
  Also `TestAQuietCursorReadsTheLedgerOncePerPosition` and `TestAQuietCursorWhoseStreamLacksTheInFlightEntryIsCaughtUp`
  (the stream present, the entry only in the ledger). Its cost: one ledger read each time a cursor goes quiet at a new
  position. Every node without `--redis` keeps its streams in memory, so every restart there flushed them. A cursor's mark goes with it: a finished cursor or a deleted session leaves none (`TestACursorsCatchUpMarkGoesWithIt`).
- (closed 2026-11-21, built) **P2 bug (split from the schedules' left-outs when they moved to `docs/roadmap.md`, 2026-11-20).** **Under `skip` with a
  partition, a firing made again after a node's death records `skipped`, not `fired`**, though its message landed once:
  the repeat finds the first attempt's session running. The run's record says the tick did not fire when it did.
  **Built 2026-11-21 (`cli`).** A tick's post opens its session with `ExternalID = FiringKey(schedule, tick)`, so `Poster.Running` (`usecase/schedules.go`) answers whether the running session is this tick's own from the session it already reads, no new store read; when it is, the firing records `fired` with that session (`Opened` true), and an earlier tick's running session still skips (`TestAFiringMadeAgainAfterANodesDeathIsFiredNotSkipped`, `TestARunningSessionOfAnEarlierTickStillSkips`).

### The model gateway

- (closed 2026-11-20, built) **P2 hygiene.** **The Langfuse ingestion sink** retires with its API; the OTLP path is the one that
  stays. (The sinks `WithExchangeSink` adds ignoring `--exchanges off` was fixed 2026-11-08,
  `ff4a97c0`: every sink sits behind the switch.)
  **Built 2026-11-20 (`cli`).** The sink is removed: `model/langfuse`, `Config.Langfuse*`, the `--langfuse-*` flags and `ARBOR_LANGFUSE_*`; Langfuse is reached through the OTLP exporter, which stays (`README.md`, `docs/model.md`; `docs/console-handoff/2026-11-20-langfuse-sink-removed.md`).

- **P2 bug, S, owner `backend`, done 2026-11-22 (found while building slice 2 of `docs/2026-11-22-design-model-options.md`: an item another provider kept whole is refused by a provider that cannot carry it).** **A provider refuses an item of an unknown type that another provider stamped, so a fallback after a search fails the call.** `messages()`'s `default:` in `model/anthropic/anthropic.go`, `input()`'s `default:` in `model/responses/responses.go` and the loop in `model/chat/chat.go` answered `invalid` to every item whose type the item model does not name, unless it was their own and kept whole (Responses). A Responses primary that ran its hosted `web_search` and then fell back to Anthropic (or the reverse, with Anthropic's `server_tool_use` and `web_search_tool_result` once kept) sent the fallback an item only its producer can carry, and the fallback refused the whole request, so the call failed exactly when the fallback was needed. Foreign reasoning was already left out (`TestForeignReasoningIsNotSent`); these items were not.
  **Done 2026-11-22 (`backend`):** `model.ForeignKept(item, own)` says an item of an unnamed type is stamped by another provider; the three providers leave such an item out and send the rest. An unnamed item with no stamp at all, and one of the provider's own with nothing to send back, stay refused. Tests: `TestAnotherProvidersKeptItemIsLeftOut` in `model/anthropic`, `model/responses` and `model/chat`; `TestOpaqueItems` no longer lists a foreign stamped item among the refused.


## Middleware

(closed 2026-12-14 as built: `auth/oidc`, built 2026-11-12 as ID1 to ID5, `docs/2026-11-11-design-identity.md`; `domain.AuthTierEnterprise` is produced for an outside issuer's tokens; what remains, a group mapped to operator scopes, is the row of `docs/roadmap.md` on an outside issuer's tokens) - **P2 feature (P1 with an enterprise customer).** **An OIDC authenticator** (auth tier 3); the `enterprise` tier name exists and is never
  produced.

## The catalog and the directory

- (closed 2026-11-20 by the coordinator: built 2026-11-17, key by key; the zero-key limit is accepted as the row writes it) (was K-41 in the kernel's table; not a kernel row, second read 2026-11-15) **P2 gap.** **A settings lifetime replaces the bundle's lifetime block whole** (the forged-bundle pass, 2026-11-14): `domain.AppSettings.LifetimeFor` pins `actor.<name>.lifetime` (else `app.lifetime`) and `SessionParams.StampLifetime` writes it over the bundle's `lifetime` module, so a settings lifetime without a `maxRetries` takes the default 3, not the bundle's count, and the same for every other lifetime key. That breaks the configuration model's rule that one function resolves a key (`domain.Resolve`: session, then `actor.<name>.<path>`, then the document, `docs/configuration-model.md` §5): the lifetime is resolved as a block, not key by key. Evidence: `TestForgedBundleRetryBoundStopsAtTheCeiling` (settings `maxRetries` 2 against the manifest's 10 parks after 2).
  **Built 2026-11-17, customer impact (`cli`).** Red first: `TestCreateSession_ALifetimeKeyFromSettingsKeepsTheBundlesOthers`
  (a bundle's `lifetime.max` 10m and settings giving only `actor.two.lifetime.retry_wakes`: the session got the default
  6h, so sessions closed hours early or ran hours long). `domain.LifetimeConfig.Over` puts each key the settings set over
  the base's; `AppSettings.LifetimeFor` resolves `actor.<name>.lifetime` over `app.lifetime` key by key (only a root
  takes the app-wide idle); the stamp at a root's open and at a child's spawn (`domain.StampLifetimeModule`) merges the
  pinned keys over the bundle's lifetime module; the pin holds only the keys the settings give (the defaults apply at
  the read, `domain.LifetimeOf`, which now defaults `max` too: a module without one, a bundle's that omits it or settings' keys stamped where the bundle declared none, lived zero, its root past its lifetime at birth, `TestCreateSession_ALifetimeWithoutAMaxLivesTheDefault`, `TestALifetimeModuleWithoutAMaxReadsTheDefaultMax`, the spawn's in `TestSpawnStampsThePinnedLifetime`). `TestALifetimeResolvesKeyByKey`. **Known limit, accepted:** a key set to its zero
  (`idle: 0`, `maxRetries: 0`) cannot reset a bundle's non-zero key, since zero is "unset" in this shape; fixing it
  takes a pin that records which keys were set (a pointer per field, or the set keys as raw JSON) and the same in the
  settings' decode.

  **The class, surveyed 2026-11-17 (tests only; `usecase/config_keys_survive_test.go`, `domain/config_keys_survive_test.go`, `catalog/config_keys_survive_test.go`, `module/coding/config_keys_survive_test.go`).** Each test sets one key and checks the others survive.

  | place | key set | others survive? | test |
  |---|---|---|---|
  | the exposure's http module (`sessionPlan.stamp`) | none: the bundle's `http` module is deleted at the stamp | not this class: the module is the declaration's alone (`Events` from the session declaration, `Admits` from the roles' settings, two disjoint sources, `usecase/create_session.go` stamp's comment: "the exposure is the declaration's, never the bundle's modules") | none |
  | models: `actor.<name>.model`, `model`, an overlay | `max_tokens`, `temperature`, `reasoning` alone | yes (`ModelConfig.Merge` is by field; options by key) | `TestKeysSurvive_AModelKeyFromSettingsKeepsTheBundlesAgentDefaults` |
  | lifetime across bundle, `app.lifetime`, `actor.<name>.lifetime`, an overlay key | one of `maxRetries`, `retry_wakes` | yes (K-41's fix; the spawn's stamp too) | `TestKeysSurvive_TheLifetimeLayersEachKeepTheOthersKeys`, `TestKeysSurvive_ASpawnedChildsPinnedLifetimeKeepsTheTemplatesOtherKeys` |
  | caps (`app.caps`, `actor.<name>.caps`, a session's `app.caps`) | a list | not this class: a list replaces by design (docs/model.md: a session's caps replace the app's; configuration-model.md §5 point 3: actor caps come after the app's), and a bundle declares no caps | none |
  | module sections (`module.SettingsOf`, `actor.<name>.<section>.*`) | `coding.check.<lang>`, `coding.tool.patch.enabled` | yes; the coding section is the only one with an `actor`-tagged key (memory and the other modules' sections have none) | `TestKeysSurvive_AnActorsCodingKeyKeepsTheAppsSection` |
  | the settings documents (defaults, environment, overrides) | one key under `actor.<n>.model`, `lifetime`, `coding.check` | yes (RFC 7386) | `TestKeysSurvive_TheSettingsDocumentsMergeKeyByKey` |
  | the overlay's apply, `PATCH …/draft`, a promote | one key under an actor's model, lifetime, guardrails, a section | yes (`Overlay.Effective`, `PatchDraft`; a promote calls both) | `TestKeysSurvive_AnOverlayKeyKeepsItsSiblingsInTheDocument`, `TestKeysSurvive_APatchOfOneKeyKeepsItsSiblingsInTheDraft` |
  | overlay against overlay (`Overlay.With`, a fork's `originOverlay(origin).With(cmd.Overlay)`) | the later overlay gives `actor.one.model` as an object, the earlier gave `actor.one.model.temperature` | RED, finding, not fixed: the earlier overlay's deeper key beats the later overlay's object (`Unflatten` puts the shorter key first and merges the longer over it) | `TestKeysSurvive_ALaterOverlaysObjectBeatsAnEarlierOverlaysDeeperKey`, in an uncommitted `domain/k41_class_red_test.go` |
  | an http endpoint (`PinHTTP`) | the settings' `url` alone, or `timeout` alone | yes | `TestKeysSurvive_AnHTTPEndpointKeyFromSettingsKeepsTheDeclarations` |
  | guardrails (`actor.<name>.guardrails` over `app.guardrails`) | one key | no, by design: documented as a replace ("replaces the app-wide tool policy for this agent", `domain/settings.go`; docs/model.md "`actor.{name}.guardrails`, else `app.guardrails`"); configuration-model.md §5 point 3 leaves a merge to each component | none |
  | artifacts limits (`artifacts.<kind>.*`), schedules (`schedule.<name>.*`) | one key | not this class: the bundle declares no limits; a schedule's partition the bundle fixes is refused (`CodeScheduleFixed`), not replaced | none |

  Left: `docs/scripting.md` (the line on `lifetime`: "a lifetime set for an actor replaces the bundle's whole") is stale after this row's fix; `domain.Overlay.ModelPatches` has no caller outside its tests.
  **The stale pass (2026-11-20).** Its "Left" items (the scripting page's line, `ModelPatches`) are done; the accepted zero-value limit and the overlay-against-overlay finding remain.
- (closed 2026-11-20, accepted by the coordinator: code shape with no effect on a user; it moves when the agent's types move to the loop) **P2 hygiene.** **What `domain` still holds of others'**: the provider item codec (`domain/items.go`:
  domain's own types embed `Item` and `Item` reaches back into domain, a cycle until
  the agent's types move to the loop), the vendor base URLs (`ModelConfig.Merge`
  scopes credentials to the effective origin and `CreateSession` merges in `usecase`,
  which cannot reach the gateway) and `AppSettings` (the artifacts module reads an
  app's limits from it outside a session, and domain's rules take it).
  (`docs/2026-10-04-design-catalog.md` §5 5d.)
- (closed 2026-11-21 by the coordinator, as by the rule: CLAUDE.md's "Validation & auth" has session use cases take a `domain.Caller` and app use cases read the identity from the context; `CreateSession` is an app use case, and its own comment says why, an app's caller is nothing a store resolves) **P2 hygiene.** **`CreateSession` takes its caller from the context** (`domain.IdentityFrom`) where
  the other session use cases are handed a `domain.Caller` explicitly. (Noticed in the
  model update; `usecase/create_session.go`.)
- (closed 2026-11-21, accepted by the coordinator: a hygiene wish with no defect behind it; the seeds publish and run as they are) **P3 hygiene.** **`seed` as a project per example**: it still publishes `examples/seed/NN-name`
  directories with their settings files (2026-10-11).

## Deployment and observability

- (closed 2026-11-23 by `backend`, stale: built by pull request 658, 0d023b0e: each call of the ephemeral store is a span `arbor.ephemeral.call` under its caller's, made only under a span that records (`ephemeral_timed.go`); the trace row closed with it, pull request 668) **P3, S, owner `backend`, not built (2026-11-16).** **Spans for the ephemeral store's calls.** There are none
  today in `store/redis` or `store/memory`: the metric above says how long and by which operation, not which
  turn waited. A span on a Redis call is a cost question (a span for each delta append is one for each token
  burst), to be decided with a measurement of a turn with and without them, not assumed.

- (closed 2026-11-23 by `backend`, branch `trace-row`, the coordinator's word: read against the code. The trace now rides on: the model's HTTP calls; the HTTP module (`script/httpmod/call.go`), the outbound module and the schedules (`outbound_module.go`, `schedules_module.go`); the Postgres store, each statement a client span under its caller's (`store_trace.go`, `StoreTracer`, pull request 658), with nothing sent to the server by design: a trace comment in a statement would make every call's text its own plan key (K-23); the ephemeral store, each call a span `arbor.ephemeral.call` (`ephemeral_timed.go`, 658), a write one Lua call, so a span a call and no Redis command spans are wanted, and Redis carries no trace context of its own; and, from this change, an MCP server over HTTP: the root hands the MCP source a client whose transport injects the request's trace context (`tools.go`, `traceTransport`; `TestAnMCPToolCallOverHTTPCarriesItsTrace`, red without it). Not carried: an MCP server over stdio, which has no headers; the call's span is the node's own, and a trace in the request's `_meta` waits for the protocol to name one) **P2 hygiene.** **Trace propagation into the stores and tool calls**; only the LLM HTTP calls inject.
  **The stale pass (2026-11-20).** The HTTP module, the outbound module and the schedules now inject the trace too; the Postgres and Redis stores still do not.

- (closed 2026-11-21 with pull request 567: the erased mark lives the trace retention beside the exports' bound, `telemetry.EraseMarkLifeFor`; the single node's marks pruned by age alone; the residual written in `docs/model.md`) **P3, size S, owner `backend`, not built.** **A late record of a purged session is stored again once the erase mark has lapsed.**
  A purge's erase leaves a mark first (`telemetry/fleet/traces.go`, `mark`; `telemetry.EraseMarkLife`, `telemetry/traces.go`:
  (`TraceExportBatch` 1 s + `TraceExportTimeout` 30 s + `TurnEndAllowance` 1 min) times `EraseMarkMargin` 2, 182 s) and the
  trace store drops what arrives for the session while it stands. A node stalled longer than that after the erase (a turn's
  last log line, or a log batch still in export) can store one late record: the mark has lapsed and the write is taken as any
  other. A `turn final` log record (`runtime/turn.go`) holds ids and a step number and no payload; a late span holds the span's
  attributes, which are the facets (session, agent, definition, phase, epoch, step, message kind and seq, node, bundle app,
  release and revision) and what the step adds, with a model call's content attributes dropped unless
  `--trace-store-content` is on (`WithoutContent`, `telemetry/genai.go`). Such a record expires at the trace retention like any
  other: every write of the store goes through `append`, which sets `TTL: s.retention` (`telemetry/fleet/traces.go:131-134`; the
  trace's key, the session's and the agent's indexes, the session's and the agent's logs), the Redis store applies it with
  `PEXPIRE` on every append (`store/redis/ephemeral.go:143`), the memory store sets the key's expiry on every append
  (`store/memory/ephemeral.go:204`), and a retention of zero or less is the 24 h default (`NewTraces`, `telemetry/fleet/traces.go:113`),
  so no key is written without one; the single node's memory store is bounded by count (`telemetry.NewStore(max)`, `trim`). Found by
  the flake `TestTraceRead_APurgeErasesTheSessionsTracesFromTheFleet` (closed 2026-11-16, cured by pull request 261). A cure, if a
  purge must be absolute: a tombstone kept for the retention's length, or the purge fencing the session's writers; not designed.
  Written 2026-11-16 (cli, on tsar's word).
- (closed 2026-11-20 with pull request 533: `arbor.kernel.claim`, the turn's first span, its times the claim's (the notice's, the poll's or a resident's re-claim, with `turn.via`; an idle poll records none), and `arbor.kernel.commit` under each step's span, the delivery staying under the step; `docs/model.md` §7's table; `TestTheClaimAndTheCommitHaveSpans`, red on main) **P2 hygiene.** **Spans for the claim and the commit**; the runtime's spans are the turn, the step
  and the stream delivery (`arbor.kernel.deliver`). (`docs/model.md` §7.)
- (closed 2026-11-20, done by K-68 (pull request 374): the load test has no configuration on miniredis and so no `integtest.ClockBridge`; its Postgres configurations, `postgres-valkey` and `two-nodes-valkey`, run on a real Valkey the test starts, and `docs/model.md` §2.4 says so with K-68's figures (33 turns a second on miniredis, 1,086 on a real Valkey); the stale pass's line that the bridge still bound them was read in `tests/load` and holds no longer: nothing there names it) **P2 hygiene, deferred.** **The load test's Postgres configurations are bound by the test harness** (the ledger
  fix's rerun, 2026-11-09, `docs/load/2026-11-09b.md`; the owner, 2026-11-09: no more load runs until the
  CI runners are off this laptop and it is free): after the fix the database uses 0.5 to 3 cores
  and the node 1 to 4 of 18, and a mutex profile puts 60% of the lock waiting in `integtest.ClockBridge`
  (miniredis's clock moved under one lock on every stream call) and 37% in miniredis itself. Drop the
  bridge from the load configurations (the load runs on the wall clock) or run real Redis, rerun
  `make load`, and update `docs/model.md` §2.4 and the site.
  **The stale pass (2026-11-20).** The miniredis configurations are gone and the load test runs on a real Valkey (K-68, pull request 374); `integtest.ClockBridge` still binds the Postgres configurations.
- **P2 gap, built (the Atlassian live test, 2026-11-10).** **Connections' loose ends**: a connection that declares no
  scopes gets the provider's whole default set (Atlassian: twenty, write among them): warn at publish and
  declare the read scopes in seed 23; whether a refresh token came is not on the status and the refresh
  path is unexercised live; an operator cannot terminate a session through the API (the route is a
  participant's with the `terminate` action); the verification script's `Bearer ` marker must exempt
  `${…}` references; the generated client package does not expose the declared connections. Built
  2026-11-10 as N5 (`3c88c7a1`: the publish warning `connections.<name>.scopes none`, refresh exercised
  on the injected clock and `refresh` on the status, `POST /v1/admin/sessions/{id}/terminate`, the
  script's exemptions with a Go test, the client's `declaredConnections`, `session.connections()` and
  `session.connect()`).
- **P1 feature, built.** **The connections module** (owner, 2026-11-08; the brief `docs/2026-11-10-design-connections.md`,
  2026-11-10): principals first (an actor acts for at most one participant, declared `app` or `opener`,
  inherited by children unless the spawn's `for` says otherwise; the default-private outbox; `acted_for`
  on the call record), then the recipes (`oauth2` pre-registered and `mcp` discovered with dynamic
  registration) as environment records, the flow at the edge (authorize, the callback on the public
  URL, tokens in the secret plane by holder, refresh under a lease, revoke, status), the egress
  injection (`arbor:http`, the MCP source's per-holder sessions; the coding proxy's removed 2026-11-14), the hold on first
  use and `ctx.needConnection`, the `as` holders in order, and the Atlassian remote-MCP live test with
  two participants each seeing their own issues. N1 to N4 in §9. Built 2026-11-10 (N1 `f00f7aad`, N2
  `780295eb`, N3 `3fd9b346`, N4 `cd4f8bd9` and the live run in `docs/live/connections-atlassian-2026-11-10.md`
  §8, N5 `3c88c7a1`; §10 holds what landed). Left: "each sees only their own issues" needs two
  accounts, not proven live; the hold's timeout message and the A2A `auth-required` proven only in process.
## The authoring surface, console and examples

- (the coordinator's P3, 2026-11-22; never a row of `docs/bugs.md`) **Closed, not built 2026-11-22: an actor's `last` from its own ledger head (S).**
  The session views' `last` and `traffic` are the tail's alone (`usecase/session_views.go`), so an actor whose steps all
  precede the tail has neither (the P2 "no steps" row in `docs/bugs.md`). The cure weighed was `last` read by one backward
  seek of the actor's own ledger (`ActorLedger`, backward), with `traffic` left as the tail's. Measured
  (`tests/load/measure_actor_last_test.go`, build tag `measure`; Apple M5 Pro, a quiet machine, 40 actors with one quiet
  since its first step, median of 7):

  | store | rows | the tail read (500 rows) | one seek | 40 seeks |
  |---|---|---|---|---|
  | memory | 14,512 | 0.17 ms | 0.0005 ms | 0.43 ms |
  | SQLite | 14,512 | 2.6 ms | 0.16 ms | 7.5 ms |
  | Postgres | 14,512 | 3.1 ms | 0.09 ms | 6.0 ms |
  | memory | 97,504 | 0.71 ms | 0.0005 ms | 2.9 ms |
  | SQLite | 97,504 | 17.3 ms | 0.15 ms | 7.6 ms |
  | Postgres | 97,504 | 6.7 ms | 0.39 ms | 17.1 ms |

  Cheap, a seek only for the actors with no step in the tail, but not built: a step outside the tail has no
  `session_step` (its number across the session needs a count of the step rows before it, which no store method has),
  and the console reads `last.session_step`; what is left, `at`, is the row's `last_turn_at`, which the P2 row's cure
  already reads (the coordinator's word).

- (was K-37 in the kernel's table; not a kernel row, second read 2026-11-15) **Done 2026-11-16: the newest page of `view/ledger` costs its page on a kept book (S).**
  It cost in proportion to the session (3.9 ms at 10,000 ledger rows, 46 ms and 105,000 allocations at 100,000, at an unchanged head).
  Three whole-session loops in `SessionViews.Ledger` made it: `stepPage` (`session_ledger.go`), which re-read the ledger in hand
  through `inMemory` from its start in `stepScanPage` pieces (each piece scanning every row) to count steps and cut the page;
  `countSteps(all)`, on the newest page's test and on `around_step`; and `fillSpeakers`, which built a map of every message of
  the session the first time a consumed message carried no speaker. Now the total is the book's row count
  (`len(book.rows)`, one row a step: nothing new kept), the newest page is cut from the end of the ledger by `newestStepPage`
  (the writes from the end until the newer ones hold the limit: the drop rule of `stepPage`, which it keeps for `before_step`),
  and a speaker is found by a binary search of the ledger in hand. Measured on an Apple M5 Pro, kept book (the benchmark
  raises the books' budget: past about 75,000 rows of this kind the default holds none), three runs:
  10,000 rows 3.8 ms, 14.4 MB, 32,174 allocations before, 2.3 ms, 3.2 MB, 24,008 after; 100,000 rows 45.6 to 47.2 ms,
  110 MB, 105,330 allocations before, 2.7 ms, 3.2 MB, 23,981 after: the page's own 200 steps, whatever the session. Proved by
  `TestTheNewestPageEqualsTheReference` (the old algorithm kept in the test file: the served body byte for byte for the
  newest page, every `before_step`, every `around_step`, at seven limits, with and without books) and
  `TestTheNewestPageAllocatesForItsPageAlone` (the allocations equal at 10,000 and 100,000), `BenchmarkTheNewestPageOfTheLedger`.
  **Cured:** the newest page, `around_step` where it falls on the newest page, and a `before_step` past the last step.
  **Not cured:** a `before_step` page and an `around_step` that is not the newest (still `stepPage`'s walk, about 0.4 us
  a row or worse; a step-to-position index on the book would cure them, not asked for); a session whose book is not kept
  (oversized: the whole ledger is read and the book assembled on every read, the long-sessions row above); a head that
  moved (the book is assembled again first: the assembly's cost, unchanged). `docs/console-handoff/2026-11-16-newest-page-costs-its-page.md`.
- (closed 2026-11-20, accepted by the coordinator: latent, since only a root relay can have readers; a reader below the root reopens it) **P2 gap, latent.** **A reader agent's wiretap hears a list-audience message once per entry** (2026-11-07):
  dedupe on `message_id`; only a root relay can have readers today, so it cannot happen
  yet.
- (closed 2026-11-20, built) **P2 gap (found building console ask E3, 2026-11-13; `usecase/activity.go` `gatherActivity`).** **The environment's
  views see only the running sessions and those opened or closed since the day before**, so a session stuck in
  `closing` that opened earlier counts on `view/sessions` (`counts.needs_me`, its needs listed) and not on the app's
  row (`views/home` `needs_me_sessions`, `views/apps` `needs_me.sessions`) or the hub's needs list. Beside it: a
  session stuck in `closing` for more than a day is itself something an operator should be shown, which is the
  quality plan's Q3 (ending a session, `docs/2026-11-12-plan-quality.md`) again.
  **Built 2026-11-20 (`cli`).** `gatherActivity` lists the app's `closing` sessions of any age beside the running ones and keeps each, so `views/home`, `views/apps` and the hub's needs list count a session stuck in `closing` as `view/sessions` does (`TestAClosingSessionOlderThanADayStillNeedsMeOnTheEnvironmentsViews`). A session stuck in `closing` past a day shown as such stays the quality plan's Q3.
- (closed 2026-11-20, built) **P2 gap.** **The ranger's `inspect` does not show an actor's inbox control** (2026-11-06).
  **Built 2026-11-20 (`cli`).** `ranger.inspect` carries `inbox_control` (`refuses`, `by`, `reason` and `since` when kept, and the door's `refused` tally) read by `domain.InboxOf`, the door's own reading; absent for an open inbox (`TestRangerInspectShowsTheInboxControl`).
- (closed 2026-11-22, built) **P2 gap, M, owner `cli` (2026-11-21, found by `devops` recording cast 3; the coordinator's word).** **A project command can reach another project's local node unchecked.** `local`'s host is a port (`project.localPort`: `ARBOR_DEV_PORT`, `.arbor/port`, `dev.port`, 8787), and whatever answers there is taken as this project's node: in cast 3 an agent's read-only commands landed on another session's node at 8787, and a write would have changed it. The node does not know which project it serves (`dev watch` starts it with its data under `~/.arbor/projects/<name>/`, nothing more).
  Wanted: the node a `dev watch` starts names its project (a config field `dev watch` sets; `/healthz` says it, a header beside `Server:`), and a project command resolving `local` refuses a node that names another project, with a plain error naming both and how to reach the right one (`conflict.other_project`, not retryable). A node started without a project (`serve`, `node`, a node `dev watch` found already answering) names none and is not checked. Tests: a mismatch refused before any request but the probe, a match and an unnamed node passing; the probe's cost once per command, not per request.
  **Built 2026-11-22 (`cli`).** A node's responses name its project in `X-Arbor-Project` beside `Server:` (`httpapi.ProjectHeader`, from `httpapi.Deps.Project`, from `Config.Project`); `dev watch`'s node config sets it to the project's name (`localNodeConfig`), and `serve`, `node` and a node `dev watch` found already answering set none. A project command resolving `local` (`nodeClient`) probes `GET /healthz` once, lazily before the client's first request (`client.ready`, one `projectCheck` shared by the client's copies, so once per command, not per request), and a node naming another project is `conflict.other_project` (not retryable): "the node at <host> serves the project <other>, not <this>: set ARBOR_DEV_PORT or dev.port in arbor.yaml to the port of <this>'s node, or run arbor dev watch in <this>'s directory"; the other project's directory is not known to the node, so the reason cannot name it. A node that names none, or does not answer (the command's own request then fails as `unavailable.local_node`), passes. `--server` names a node outright and is not checked: the row's words are a command resolving `local`. Tests: `TestAProjectCommandRefusesAnotherProjectsLocalNode` (refused, nothing but the probe reaches the node), `TestAProjectCommandAcceptsItsOwnAndAnUnnamedNode`, `TestAServerGivenOnTheCommandLineIsNotChecked`, `TestTheProbeIsOncePerClient` (`cli/project_node_test.go`), `TestTheLocalNodeNamesItsProject`, `TestEveryResponseNamesTheNodesProject` (`httpapi`).
- (closed 2026-12-12 (`backend`, on the coordinator's word): cured by 71267fc3 on 2026-11-21, held by `web/src/design/data/api/__tests__/keys.test.ts`; the commit added this row as in progress beside the cure) **P2 bug, M, owner `ui`, in progress (2026-11-21, found building the Topology's groups on `devops`'s market-day run; the coordinator's word).** **The console keys a session's actors by name, and a name repeats across parents**, so on the Actor, Activity, Ledger, Chat, Diagnostics and Overview pages eight `stock` lookups (one under each `case`) read as one actor: one actor's history mixed with seven others', and a link to `stock` opens whichever the node finds first. A name is unique only among its siblings (`domain/agentname.go`); every view's mapper maps ids to bare names (`namesOf`, and maps of its own). Pull request 609 keyed the Topology page alone by id.
  Wanted: one key per actor for the session, its name where unique, else qualified by its parent's key (`stock (case-p8)`; a name has no space or bracket, so no key is another actor's name), used by every view's mapper, the filters, the drawers and the links; the actor page resolving a qualified key to its id (the actor route takes an id). Tests: market-day's repeated names through each page's mapper, and a link to each opening its own actor.
- (closed 2026-12-12 (`backend`, on the coordinator's word): cured by 0be9483e on 2026-11-21, held by the topology tests on `market-day-topology-later.json`; the commit added this row as in progress beside the cure) **P2 bug, S, owner `ui`, in progress (2026-11-21, seen by `cli` on market-day's Topology; the coordinator's word).** **An actor whose steps are all older than a view's tail reads "no steps"** on the Topology's table and drawer, the session Overview's topology and the Actor page, and its outbox a bare dash, though it has steps (desk: 159). The node's `last` and `traffic` are the tail's alone (`usecase/session_views.go`, `ActorLast`, `ActorTraffic`), and once the clock's ticks fill the tail desk has neither; the console took their absence for no steps. Not a regression of 608 or 609: `inventory` read the same on the first capture.
  Cure: such an actor says when its last turn ran (`last_turn_at`, the whole ledger's), its dash says it was not counted. Its step number outside the tail is the node's to serve, if wanted.

## Found by the coverage audit (2026-10-04)

Each has a test that pins today's behavior or a failing test body in the audit report;
the source is the test named.

- **P1 defects (found by reading the stories, 2026-11-10).** *Closed*: all four fixed 2026-11-10,
  three by D8 (`docs/2026-11-10-design-activity.md` §5: the join by names, the join on a workspace, a workspace's
  close waking its agent) and the fourth by WD, the owner having chosen option (1) below: a step
  withdraws its own pending messages as the fifth thing it commits (`Step.Withdraw`, a `withdrawn`
  ledger row, archive format 19), the loop withdraws the wakes it set once they can only arrive
  stale, and the SDK has `ctx.withdraw` (seed 24, the debounce). What D8 left, for the record: a held call's timeout wake still fires after the call was
  answered and takes an empty step (fifteen on one coding task), and so does a join's deadline wake
  after the join was met and an approval's after it was answered. The kernel has no way to withdraw a
  pending message and a step may consume only a due one (coordtest's "not yet due"), so the honest
  fix is a kernel operation, which D8 was not to add. The options, for the owner: (1) a step retires
  its own pending self-messages (a kernel slot or an `Inbox` method, in three stores, with a coordtest
  group and a ledger form for a withdrawn message): every such empty step goes; (2) a step may consume
  a not-yet-due message it sent itself (the pinned "not yet due" contract changes, and the loop needs
  the wake's seq, which it does not know); (3) no kernel change: one timer per actor for all its holds,
  re-armed while holds remain, expiries read by the clock (domain/held.go, the loop, the wake policy,
  `domain.TurnPasses`, the replay timers): fewer empty steps (one per timeout window, fifteen to about
  two), never none; (4) the wake policy reads the actor's state and claims nothing for stale timers
  (reverses docs/2026-10-04-design-agent.md decision 1, and an unconsumed join wake keeps its children counted
  as joined).
- **P1 feature, built 2026-11-10 (K1).** The console's first asks (`docs/console-handoff.md` "Asks of
  2026-11-10, K1"): previews on the ledger's rows, a call's results, what woke a turn, who serves a
  hold, the ledger paged by steps, a step's own summary (`ctx.summary`), the app's summary, an
  actor's description, roles per root per ingress, the node's public origin. Left from the console's
  asks document (on its branch): S1 to S6, S11, E1 to E3, E5 (a spend budget per window: the owner's
  decision), A1, A2, Q1 to Q3, C1 to C4; S5 first (a call answered later still reads held).
- **P2 defect (found building the withdrawal, 2026-11-10; fixed 2026-11-11).** Held calls of two
  different kinds in one origin (a client tool's, then an approval) did not replay; two of one kind
  did. The replay fed the origin's answer to the fork's call at the same place among the actor's
  held calls, which assumed the fork held every call the origin held; in a fork a tool's default is
  recorded, and a client tool's call with no record (a live model: nothing past the fork point is
  served) was refused, never held, so every later answer shifted a place (the client's result
  answered the approval, denied for want of `approved`; the approval's found no call). Two
  approvals of a live tool are both held, so they lined up. Fixed in the loop and the replay: a
  fork holds an unrecorded client tool's call for the client (`loop.recordedAnswer`; the platform
  never runs it), and `usecase.FeedReplay` passes an origin's answer the fork's record spent (its
  `fork_replayed` names the origin's call), takes the places among the calls that wait on the
  outside, and leaves out a call that waits on an actor of the session (a workspace's, answered by
  its own workspace in the fork; before, the fork's own workspace answers counted as fed, and a
  candidate that asked its workspace once more than the origin fed the approval to the wrong call);
  the older `approval` answer is mapped too. The stories in
  `tests/scenarios/scenario_replay_held_test.go` (a client call and an approval in either order,
  held together and answered the other way round, three holds, one timed out, the model recorded,
  seed 22's workspace calls with its push's approval), unit tests in
  `usecase/replay_held_test.go` and `loop/fork_test.go`. Left: a fork answers a call it made
  before, by name and arguments, from its own journal (its own live result is taken as the record):
  a client tool asked twice with the same arguments in a fork is held once and answered from the
  fork's first answer the second time, and the origin's second answer then finds no call. Left
  too: the replay does not check that the fork's call at a place is of the origin's tool, so an
  intercept that settles a client tool's call without holding it (a stub, a fault) still shifts
  the places after it. Decided (owner, 2026-11-11): waiting is correct. A client tool's call
  nobody answers in a fork waits for its timeout as it would in any session, never an error at
  once; what drives a fork accounts for it.
- **P2 feature, built 2026-11-10 (the console's CLI asks, C1 to C4).** `arbor admin tunable
  list|set|unset` (the fleet's tunables), `arbor admin identity list|invite|revoke|reissue`,
  `arbor ingress rm <ingress> [--app <app>]` (a one-change draft, published) and
  `arbor ingress set --help` naming both ingress kinds; no route or field moved
  (`docs/console-handoff.md` "CLI asks of 2026-11-10, C1 to C4").
- **P2 feature, built 2026-11-10 (the command tree follows the model).** Every command renamed to the model's nouns and five record verbs (list, get, set, add, rm), no alias kept: `docs/2026-11-10-proposal-cli-rename.md` is the brief and holds every before and after; the console's table is in `docs/console-handoff.md`.
- **P2 feature, built 2026-11-11 (the classifier of a store's driver errors, branch `storeerr`).**
  `storeerr` is the one rule every SQL store's helper will call: `unavailable` (retryable) only when
  the store could not be reached or the call could not be carried, `Driver` for the driver's own
  answer (handed back typed, the store's to map), anything else `internal`, the zero class.
  `storeerr/sqliteerr` (database/sql over modernc.org/sqlite) and `storeerr/pgerr` (pgx and
  pgxpool, by SQLSTATE: class 08, 57P01 to 57P03 and 53300 unavailable) each import their own
  driver alone; their tests produce every case for real (the package docs hold the table).
  Moved onto it 2026-11-11 (branch `stores-down`): the directory's, the secret plane's and the
  catalog's SQLite and Postgres stores (their `fail` calls the classifier; each suite has
  `RunDown` and `RunProgrammingError`); then the module stores (`modules-down`) and the kernel's
  (branch `kernel-down`): `store/sqlite`'s `fail` and `store/postgres`'s `mapErr`.
- **P1 defect (found comparing the stores, 2026-11-11; fixed 2026-11-11, branch `kernel-down`).** The
  kernel's SQLite store answered a closed database as `internal` on all 41 data methods
  ("sqlite begin: sql: database is closed") where the memory and Postgres stores answer `unavailable`,
  and both real stores granted a watch on a store that was down (Postgres's listener opens a
  connection of its own, beside the closed pool). `coordtest.RunDown` calls all 42 methods (43 since `TallySessions`, 2026-11-18) on a store
  that cannot be reached (the count checked by reflection) and runs on the memory (`Unavailable`, new),
  SQLite, Postgres and routed stores; both real stores classify through `storeerr`, and their watches
  ping first, so a node started on a closed store fails its start. On Postgres a Scan, argument or
  encode bug is now `internal` (it was `unavailable`, retried) and class 08, 57P01 to 57P03 and 53300
  `unavailable` (they were `internal.store`). The runtime needed no change (`runtime/closed_store_test.go`),
  and the root's shutdown order is pinned (`shutdown_order_test.go`). Its siblings: the directory's
  sweep (pull request 16) and the planes' and modules' (branches `stores-down`, `modules-down`).
- (closed 2026-11-20, built) **P2 gap (the coding toolset's live run, 2026-11-10).** Found running seed 22 on the play node against a
  private repository (clone over ssh with a deploy key, edits, `go test` under Seatbelt, a commit, the
  push held and approved; the patch tool on the extender): the node's default open-weights model
  returned empty content three times in a row after its tool calls and the turn ran out of retries
  (the same task completed on Sonnet through the gateway: say in the seed's README that a coding app
  wants a stronger model, and look at whether an empty completion should retry before it counts as
  a crash); an agent that spawns a workspace and waits on it sits out the whole join timeout (two
  minutes), because a workspace never reports: a workspace's open should answer the join, or the
  spawn of a workspace should not be joinable; changing a seeded app's model from the CLI took an
  override, a staged key, a publish and a new session (the override and the stage are the same
  intent). Not yet run live: a background process, the browser.
  **Closed 2026-11-20 (`cli`).** Each part: the seed's README says a coding app wants a model that holds tool calls (`examples/seed/22-coding/README.md`); an empty completion (a plain stop with nothing but reasoning) is asked again within the turn twice at most (`MaxEmptyAsks`, the stage `empty completion`, `loop/cycles.go`; `TestAnEmptyCompletionIsAskedAgainWithinTheTurn`, `TestAnEmptyCompletionPastTheBoundEndsTheTurnAsItDid`); a join on a workspace answers at once since D8 (`70c13be3`, `TestAJoinOnAWorkspaceAnswersAtOnce`); a model change on a published app taking a new revision is the pinning rule (the Activity view's row, closed the same day).
(closed 2026-11-11 by the build; moved 2026-12-14) - **P1 feature (owner, 2026-11-10).** **The session's activity** (`docs/2026-11-10-design-activity.md`, drafted as "the
  story", with five real sessions told by it in `docs/activity/`): a second reading of the ledger for
  people, served by the node as `view/activity` and printed by `arbor session activity`: activities
  (an actor's busy period, idle to idle, its cause the batch that woke it), acts in a fixed vocabulary, a call another actor serves told as one line on the asker, the
  pairing (a call with its result, a hold with its answer, a join with its end) done once on the
  server. The raw ledger stays as it is. The owner decided its §6 the same day (Activity; a model-less
  actor that only serves calls is told inline; three console pages). Build after the stories' defects.
  **Built 2026-11-11 (AV), `docs/2026-11-10-design-activity.md` §8:** `view/activity`, the rows' `activity` link and `arbor session activity`.

## Loa Edge Services (2026-11-11)

- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull request 589) **P2 gap (the lease lapse, 2026-11-12).** **Built on `store-fixes`, pull request 589 (`domain.StoreClock`, read at each renewal: the gauge `arbor.runtime.clock_offset_seconds`, the reflection's `clock_offset_ms`, one warning a run past LeaseTTL/24; nothing refused); it closes when the branch merges to `main`, still open on `main`.** **The clocks of a fleet's nodes are not compared.** The
  stores take `now` from the caller, so a lease's end is written by its holder's clock and judged by a
  claimant's, and a node gives a resident up at least LeaseTTL/12 before its lease's end by its own
  clock (`docs/wake-path.md` §2, W20): the promise that two nodes never run a turn of one actor at once
  holds only while their clocks differ by less than LeaseTTL/12 (2.5 s at the defaults), and nothing
  checks that. Wanted: a node reports its clock against the store's at each renewal, and the fleet warns
  at a fraction of the margin.
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull requests 826 and 848) **P2 gap (the coordinator, 2026-11-22; `backend`).** **Built on `store-fixes`, pull requests 826 and 848 (row 401: the lapse margin widens with the measured skew, up to a cap of LeaseTTL/24 (848, after ST-19; T/8 before it), and one warning a run past the cap, saying which way the clock is off; a SQLite node compares no store clock); it closes when the branch merges to `main`, still open on `main`.** **A node's lease margin does not widen with the skew it
  measures.** The promise that two nodes never run a turn of one actor at once held only while their clocks differ
  by less than the give-up margin, LeaseTTL/12 (`docs/wake-path.md` §2, W20); pull request 589 measures each node's
  offset from the store at every renewal and warns, and refuses nothing (the coordinator's ruling: warn, never
  refuse, so one bad clock never stops a fleet). The cure as built: a node gives a resident up at LeaseTTL/12 +
  min(|offset|, LeaseTTL/24) before its lease's end by its own clock, the offset its last measured one. ST-19's
  specification (`specs/claim-commit-wake/`) found the first statement of the promise wrong: the widening covers
  only the holder's own skew, while a claimer judges the lease's end by its own clock (`claim_agent`:
  `lease_expires_at > p_now`), so a claimer ahead of the store by T/12 broke it inside the old T/8 cap. TLC's rule,
  in every run at T/8 and T/24: two nodes are in a turn of one actor at once exactly when the claimer's clock leads
  the holder's by T/12 + min(|holder's offset|, cap) or more. **The promise as it stands:** no two nodes are inside
  a turn of one actor at once while every node's clock stays within LeaseTTL/24 of the store's at every moment (a clock
  step counts in full), and on the node holding the lease, the error of its offset reading, any change in its offset
  since that reading, and the lateness of its renewal tick and of its cancel together stay under LeaseTTL/24 (as
  `docs/model.md` words it). ST-19's guesses 1 to 3 made those four parameters of the spec (E, J, Lt, Lc): T/12 is one
  budget shared by clock disagreement and lateness, no overlap while P + E + J + Lt + Lc < T/12 with P ≤ cap (J the
  holder's offset change since its last reading), and TLC's exact rule is c − h ≥ T/12 + min(max(|h| − E, 0), cap) −
  Lt − Lc (the spec's README, every run's counts; J checked at one TTL, 24). That is the sufficient
  condition promised, not the exact bound: by TLC's rule a holder behind the store breaks it too (h = −T/8, c = 0
  gives T/8 ≥ T/12 + T/24), and some pairs past T/24 still hold. Past it the epoch fence still keeps a stale commit out, so the cost is a turn's work done twice, never a
  ledger written twice. Its tests: `runtime/clock_offset_test.go` (one missed renewal
  survived at every skew up to the cap, the margin widening each way, stopping at the cap with the warning, a failed
  clock read keeping the widened margin, the warning's direction) and `runtime/lease_lapse_test.go`'s harness.
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull requests 622 and 654) **K-81, P2 (2026-11-21, found measuring `view/ledger`; `backend`; not traced).** **Built on `store-fixes`, pull requests 622 (a page costs its limit on SQLite and memory, to a measured width) and 654 (K-82: the session columns, a page of any width); it closes when the branch merges to `main`, still open on `main`.** **SQLite reads a long session's
  ledger at about 150 µs a row.** A cold `view/ledger` read of one session of 100,002 ledger rows took 18.0 to 18.3 s on
  SQLite against 3.8 s on Postgres and 2.7 s on memory (the table in the row below), the same rows read; the assembly
  being memory's figure, SQLite's reading is inferred at about 15 s, some 150 µs a row against Postgres's about 10. Read
  as a defect, not a design cost (a statement per row, a decode, or a scan without its index): the cause is the first
  thing to find, and which reads share its path (the ledger follow, the archive's write, the step read). The probe,
  measure-tagged, is in `backend`'s scratchpad, the before and after of its cure.

  | rows | budget | memory | SQLite | Postgres |
  |---|---|---|---|---|
  | 10,002 | default 256 MB | 70 ms | 218 ms | 162 ms |
  | 100,002 | default 256 MB (served oversized) | 2.73 s | 18.0 s | 3.78 s |
  | 100,002 | 1 GB (kept) | 2.70 s | 18.2 s | 3.81 s |
  | 100,002 | over (1 MB) | 2.66 s | 18.3 s | 3.73 s |
  | 100,002 | warm (book kept) | 3 ms | 44 ms | 9 ms |

  A 100,000-row book is about 340 MB and passes the default budget, so it is served oversized and never kept; the
  over-budget path costs a kept book's first build. Inferred: the assembly is about 2.7 s at 100,000 rows (memory's),
  Postgres adds about 1 s of reading, SQLite about 15 s (K-81). Its cure is the owner's to open: the long-sessions
  entry of `docs/roadmap.md` (the authoring surface), where write-time stamping is a candidate. Stamping built as S2
  (pull request 661); the bounded read is the S3b row above, which this row waits on.
(closed 2026-12-14 as built, but for the node's client, which stays its own row) - **P1 feature (owner, 2026-11-11).** **The Uplink protocol** (`docs/uplink-protocol.md`, to write): a
  reverse HTTP tunnel over a WebSocket the node dials, so a node with no inbound port has a public
  origin. Arbor owns the contract, as with the workspace protocol: the document, a reference edge in
  Go and a conformance suite the edge's implementation must pass. Decided: it carries HTTP and
  understands no protocol above it (A2A, MCP, an OAuth callback and inbound mail ride it as requests);
  a closed set of ten frames (`hello`, `welcome`, `open`, `head`, `data`, `end`, `reset`, `ping`,
  `pong`, `goaway`), a frame added only where HTTP cannot say it; no flow control in version 1 (a
  declared body cap, a reset when a slow reader overflows a bound, large content by reference); a
  tunnel addressed to a tenant and app, a hostname per app; what it exposes derived from the app's
  public ingresses, never a hand-kept list; a fleet id in `hello` so two databases never serve one
  app; nothing the edge must remember between messages beyond what it attaches to the socket.
  **Built:** the contract `uplink/`, the reference edge `uplink/edge` (`arbor uplink-edge`) and the conformance suite `uplink/uplinktest`, with `docs/uplink-protocol.md`. The node's client (`uplink/client`) is not built and is the next row of `docs/roadmap.md`.

Loa Edge Services (LES, its own repo, built by another session) is the cloud side an Arbor node can
attach to: Inference, Identity, Uplink, Email and Sandboxes. Its design is kept outside this repo. What
it asks of Arbor, as decided with the owner on 2026-11-11:

- **P2 gap, done 2026-11-12 (identity ID6).** The token source's drift warning takes its limit from
  the issuer file's `assertion_skew` (default 5 seconds, the first issuer's tolerance;
  `tokens.Config.DriftLimit`, the old 30-second constant gone), and a refusal's log line names the
  drift measured on its own response (`drift_seconds`). Not taken: an `iat` dated back, which helps
  only a clock that is ahead and hides a wrong clock instead of naming it.
- **P3 gap, done 2026-11-12 (identity ID7).** **The fleet key's boot service retries untested.** The
  root's own waits (`pause`: the fleet key's retry after `fleetKeyRetry`, the secret chain's watch
  starting again) are on the node's timers, `arbor.WithTimers` (`Deps.Timers`, a `runtime.TimerSource`,
  default `SystemTimers`); `arbortest.WithFakeTimers` arms them on `Node.Timers` over the node's clock.
  `TestTheFleetKeysBootServiceTriesAgainAfterTheRetryInterval` fails the store once at boot, sees no
  attempt before the interval, and at it the key ensured and `fleet_key_unavailable` gone, no token asked for.
- **P3 gap, done 2026-11-12 (identity ID7).** `TestTwoNodesMakeTheEnvironmentKeyAtOnceOnARealStore`
  (`fleet_key_integration_test.go`, the integration tag) boots two nodes from two goroutines on one
  SQLite file and on one Postgres database, each with a secret store of its own, and a shared gate
  holds each one's first write of the environment scope's wrapped key, then of `fleet-key.active`,
  until both have arrived. The key is made on the boot's path (the token source's probe of the
  cipher). On both stores one write of each lands and the other answers `conflict.secret_version`;
  one key of each remains and each node reads the other's: no defect.
- **P1 feature (owner, 2026-11-11; built 2026-11-11).** **A session's routes under its app**: `/v1/apps/{app}/sessions/{id}/…`
  for every route that names one session. A session is a child of its app, and a path that names the app
  lets the edge refuse a request for another app's session by its path and lets an outside token's
  `aud` (`arbor:<app>`) be checked where the caller is authenticated; both designs found the gap.
  The node still checks that the session is the app's. The operator's listing across apps stays
  where it is. No alias: the route table, `@arbor/client`, the CLI, the console (the console
  session's to follow), the seeds and the tests move in one change. After the Activity view merges,
  before the Uplink client.
  Built: the route table under `httpapi.SessionRoutes`, the caller resolved in one place
  (`usecase.Callers.SessionIn`, a session of another app `not_found.session`, a test walking every
  session route); `@arbor/client`'s `Session` carries its app (`sessions.get(app, id)`); the CLI's
  session commands resolve the app (`--app`, the project's, the operator's listing by id through the
  new `GET /v1/sessions?id=`, else the refusal); the console follows on the same branch
  (`docs/console-handoff.md` "A session's routes are under its app (2026-11-11)").
- **P1 defect (found writing `docs/uplink-protocol.md` §3.4, 2026-11-11; fixed 2026-11-11).**
  `@arbor/client` took a stream that ended cleanly for a follow that finished (`client/src/follow.ts`
  `pump` closed on a clean end and reconnected only on an error). Arbor's tails and outbox follows
  never end on purpose (no terminal event; the node ends one only on a failed read or at shutdown),
  and through an edge a cut stream reaches the caller as an ordinary end, so a follow stopped with
  no error. Fixed in the client: every end, clean or dropped, is a cut, reconnected from the last
  delivered position (`after=` or `cursor=`, `Last-Event-ID` beside it) with the same backoff; the
  backoff starts over only once a stream delivered an event or the node's keep-alive, so an
  endpoint that answers and ends at once is backed off and given up on after `reconnect.attempts`
  (`client.network`, "the stream ended"); the caller's abort, a refusal and the attempts still end
  it (`client/test/follow.test.ts`). With it, `httpapi`'s `writeJSON` marshals first and sets
  `Content-Length`, so a cut answer is a short read; a value that cannot be marshalled answers the
  internal envelope (500) instead of a 200 with a truncated body, logged by the route middleware
  with the request's context (`httpapi/errors.go`, `statusWriter` in `httpapi/server.go`). The
  modules' route writers (artifacts, memory, quality, coding, the counter), the workspace reference
  server's, the settings JSON Schema, the price sheet and the sheet's Markdown carry their length
  too. The console's follows: `docs/console-handoff.md` "A follow's stream that ends is a cut"
  (the rule only: the old console's follows went with it, and the new one follows nothing yet). Left: the CLI's own reader
  (`cli/http.go` `streamOpened`) takes a clean end as the end and never reconnects, which `arbor
  session follow`, `arbor admin session watch`, `arbor chat` and the soak tails share.
- **P2 feature, done 2026-11-12 (the console's asks I1 to I3, 2026-11-11; `docs/console-asks.md`).**
  Each landed with the identity build. I2: `capabilities.dev` on the public `GET /v1/capabilities`
  (served already; pull request 11 added the test). I3: a top-level `name` on `GET /v1/me`, a
  development token's too (ID3, pull request 25). I1: `capabilities.auth.sign_in {url}` from the
  issuer file's `sign_in` (ID5, pull request 32). The handoff's sections say each shape.
- **P1 feature, built 2026-11-12 (ID6 and ID7: `domain.TokenSource`, package `tokens`, `arbor admin
  fleet-key`; its first consumer, the Uplink's dial, is ID8).** **Token acquisition**: the node holds a private key made on the node, signs a client
  assertion and refreshes a short-lived token itself (each node its own, no coordination); used for
  the Uplink from the start, for the model provider's key later (a static secret reference
  today).
- **P2 cleanup, done 2026-11-11 (the old console is gone; `docs/console-asks.md`, its dated section).** The
  console session deleted the Mantine console and kept, untouched, the files Go tests read. The
  backend's call on each: `web/src/features/session/fork/checkShapes.json` and
  `web/src/features/apps/configuration/jsonLocate.ts` are read by `quality_console_test.go` and
  `cli/overlay_verification_test.go` and by no console code, so those tests prove an agreement
  with nothing: drop the two files with the parts of the tests that read them (the new console's
  editors bring their own check when they exist). `web/src/infra/api.ts` (`ui/ui_test.go`) stays,
  it is live. The JSON under `web/src/test/fixtures/` (`web_fixtures_test.go` writes it and checks
  its drift) is read by no vitest now: keep the generator, since it is the record of each view's
  served body, and offer the console the bodies for its mapper tests as it already uses
  `cli/testdata/activity`; move them out of `web/` if it declines. Fix the comments that name
  deleted files and the opening of `docs/console-handoff.md` (the rebuild is the console now; a
  fixture's route is in `web_fixtures_test.go`). `directory.InviteURL`'s `/ui/join` is right.
  Done (branch `console-cleanup`): the two files and `web/src/features/` deleted, with
  `TestConsoleChecksEditorShapesParse`, `TestConsoleChecksEditorRefusalsAreTheNodes` and the
  jsonLocate assertion of `TestAConfigurationKeyHasOneSpellingInTheSchemaTheCLIAndTheConsole`;
  the fixtures moved to `testdata/views/` (`git mv`; the generator keeps its name); the
  comments and the handoff's opening fixed.
- **P2 feature (the Loa CLI standard, owner 2026-11-11), built 2026-11-11 (branch `cli-yes`).**
  **`--yes` on destructive commands** (purge, rm, discard and their like; a command refuses without
  it and never prompts when stdin is not a terminal). The standard took Arbor's verbs, exit codes
  and a dot-directory on every system. One helper, `destructive` in `cli/confirm.go`, on every leaf
  whose effect no other command undoes: every `rm`, `admin session purge`, `admin partition erase`,
  `draft discard`, `dev reset`, `dev clone`, both `terminate`s, `admin identity revoke` and
  `reissue`, `connection revoke`, `session workspace kill`. Without `--yes` a terminal without
  `--json` is asked once (`y` or `yes` runs it); anything else refuses before a request,
  `req.invalid.params` on the field `yes`, exit 2. `TestEveryDestructiveCommandTakesYes` holds the
  set by verb; the recipe's ask list gained `dev clone`, `connection revoke`, `session workspace
  kill` and the `quality … rm` leaves; the console's list is at the top of
  `docs/console-handoff.md`.
- (closed 2026-11-20 by the coordinator: the inbox control and the refusal at the door are told in words; the third part is the pinning rule, a published revision's session keeps its pinned settings, and a new revision is the CLI's answer) **P2 gap (the Activity view read live, 2026-11-11).** Three things real sessions showed after the
  follow-ups merged: an operator's inbox control (`inbox`) is still told as its JSON, the one
  framework message the lifecycle's words missed; a post refused at the door (`conflict.inbox_refused`)
  never becomes a message, so the activity has no act for it and an operator asking why a customer
  got no answer finds nothing (the refusal could be a ledger event the view tells); and a parked
  turn could not be made on a published app from the CLI, since an override of a model key does
  not reach a session of a published revision without a new one.
  **The stale pass (2026-11-20).** The inbox control and a refusal at the door are told in words now (`usecase/session_activity_words.go`); the third part, a parked turn made from the CLI on a published app, is not shown fixed.
- (closed 2026-11-20, built) **P2 defect (found building the workspace's cost, 2026-11-11; P1 once an actor runs recorded
  calls at once).** The SDK reads the enclosing `ctx.call` from one variable of its own, so two
  recorded calls whose functions run at once (`Promise.all`) can have what one's function reports
  (a module method's cost) committed with the other's record. The fix: the recorded call's
  identity is carried by the call, passed to what runs inside it, never read from a variable of
  the SDK's. It needs `sdk/src`, and so the quality app's version bump.
  **Built 2026-11-20 (`cli`).** A recorded call's handle carries its own `use(name)`, bound to its label, so a module call made through it is committed with its own record whatever else runs at once. `ctx.use` reads the calls in flight and is refused (an error naming the handle's `use`) when they are not one chain; a `ctx.call` counts as nested in another only when it starts before the other's first `await`, since after one it cannot be told from a sibling without async-context tracking the host does not have. The quality app 0.3.24. Tests: `sdk/test/resources.test.ts` (overlapping calls through their handles, `ctx.use` refused when ambiguous, one call and a nested call, the shared counter).
- (closed 2026-11-21, accepted by the coordinator: one store read per app is fine while a token names a few apps; it reopens when an outside issuer's tokens name many apps, or the listing's time grows with them) **P3 (from the review of ID3, 2026-11-11).** `GET /v1/sessions` for an identity held to apps reads
  the store once per app and merges (`usecase.FindSessions.inApps`). Fine while a token names a few
  apps; if an issuer ever lists many, the filter takes a list of apps and the store answers in one
  call.
- (closed 2026-12-12 by the coordinator into the S3b row (`view/ledger`'s cold read reads the session's whole ledger, the next store branch): the same cold read) **P2 gap (the Activity view's build, 2026-11-11).** `view/ledger` and the step read assemble the
  session's activities over the whole ledger to link a row to its act. The follow-up wave keeps
  the assembly per session and ledger head; the better answer is the loop stamping a step with its
  activity at the write, read off the row as every other fact of a step is.
  **Measured 2026-11-21 (`backend`, the coordinator's ruling: measure before closing; kept open, over its 1 s line).**
  The books (kept per session and head) and K-37 built the follow-up wave; what is left is a cold read, a book not yet
  kept, which reads the whole ledger. One session seeded as `coordtest.SeedConversations` (two actors, a message, a
  reply, an event and a step a turn), the newest page through `usecase.SessionViews.Ledger`, fresh books, best of 3,
  the machine quiet, every cold read fetching the whole ledger:

## Loa Workspace (2026-11-12)

The workspace engine leaves `module/coding` for a project of its own (`loaapp/workspace`; the owner,
2026-11-12; `docs/2026-11-12-design-workspace.md` points at the design and the plan). Arbor's part:

- **P1 defect, fixed 2026-11-13 (owner's decision).** **A workspace with no sandbox could steer its
  push and take its token.** The module's clone, fetch and push (`gitws.Push`, `Mirror`) rest on a
  confined command being unable to write the repository's git directory or its mirror's (the engine
  proves it under a confinement). Under `coding.sandbox: none` (a node must list `none` in
  `--coding-sandbox`) a command could set `url.*.insteadOf` or a credential helper in the mirror's
  configuration, and the next push or fetch followed it with the token. Now a repository's `auth` is
  refused with `none`: the settings' check refuses the pair at the write on both keys
  (`coding.repo.<alias>.auth`, `coding.sandbox`, code `unconfined`), and a workspace's open (before
  the credential is resolved or anything placed) and its push answer
  `auth.forbidden.coding_unconfined`, saying why and what the operator changes, as the Workspace
  daemon refuses a credential with no sandbox. A repository with no `auth` works under `none` as
  before, its push included: `push` defaults to `branch`, and with no credential there is no token
  to take. Not covered, by design of `none`: a `coding.env` secret is a command's to use there.
- **P1 temporary, done 2026-11-14 (branch `workspace-v090`, the bump to the workspace engine's v0.9.0).**
  **Arbor's own refusal of protected paths at the push is removed; the engine's guard replaces it.**
  `module/coding/push_guard.go`, its three calls, its tests (`push_guard_test.go`, the root's
  `coding_push_guard_test.go`), the clause of `ws_push`'s description and the handoff entry are gone;
  `module/coding/push_protected_test.go` shows the engine refusing a protected path at each door a push
  leaves by (docs/2026-11-09-design-coding-tools.md §4 "The engine's guard of protected paths"). Never a second check.
- **P2 done 2026-11-16 (the bump to the engine's v0.10.6).** `conflict.check_failed` replaces `req.invalid.check_failed`;
  Arbor passes the engine's code through, so the change was `module/coding/check_test.go`'s one string
  (the code moved from category req, HTTP 400 and exit 2, to conflict, HTTP 409 and exit 5).
- **P2 gap, done 2026-11-14 (branch `coding-home-owned`).** **A node does not refuse a coding home
  another running node holds.** Built (docs/2026-11-09-design-coding-tools.md §9 "A node owns its coding
  home"): at its start (`App.Run`, `arbor run`, the harness) a node takes a `flock` on
  `<coding home>/lock` (empty, no pid), released by the operating system when the process dies,
  and refuses to start with `conflict.coding_home` naming the home when another holds it, on any
  database. With the lock held, the start also sweeps a work tree whose actor file names an actor
  with no row that keeps it; a tree with no actor file is kept and logged.
- **P1 decision, done 2026-11-12 (owner).** **The HTTP workspace protocol is retired, whole.**
  Removed: `workspace-protocol/1` and `docs/workspace-protocol.md`; its contract, client,
  reference server and conformance suite (`module/coding/workspace`, `remote`, `remote/local`,
  `remote/server`, `workspacetest`); the module's remote workspaces (`remotews.go`, the
  `coding_remote` rows and `coding.RemoteStore`); the catalog's workspace provider records
  (`catalog.WorkspaceProvider`, `catalog_workspace_provider`, `/v1/admin/workspace-providers`);
  the setting `coding.workspace.provider`; the docker and cloudflare provider kinds;
  `arbor workspace-server`, its `conformance` command, `arbor admin workspace-provider` and
  `deploy/workspace-relay`. Arbor has local workspaces only (a node that shares a fleet still
  refuses one, `conflict.coding_fleet`); `module/coding/remotestore/*` keep the session's
  approvals alone until the module's own store of workspaces, approvals and waits replaces them.
  The first remote workspace will be the Workspace daemon of `loaapp/workspace`, reached over
  `workspace/1` (MCP); no date. The protocol's open defects went with it, the engine's to the
  workspace project's backlog. `module.CallInfo.Cost` (a module method's cost on its recorded
  call) stays in the module interface with no caller among Arbor's modules today.
- (closed 2026-11-20 by the coordinator: done, the engine lives in `loaapp/workspace`, pull requests of 2026-11-12 and 2026-11-13) **P1 feature (owner, 2026-11-12).** **Step a: the engine split from the module, in place** (`cli`).
  `module/coding` becomes an engine package (a library: constructed from a configuration, no listener,
  no globals, a seam to add a tool with a declared result, wrap a baseline operation, read its events
  and run a command under its confinement) and Arbor's module over it. No behaviour changes; the
  conformance suite passes as it does today.
- (closed 2026-11-20 by the coordinator: done, the engine lives in `loaapp/workspace`, pull requests of 2026-11-12 and 2026-11-13) **P1 feature (owner, 2026-11-12).** **Step b: the engine imports nothing of `domain`** (`cli`): its
  own error type, mapped to `domain.Error` by the module, and its own hooks. An `internal/boundaries`
  rule holds it there until the move.
- (closed 2026-11-20 by the coordinator: done, the engine lives in `loaapp/workspace`, pull requests of 2026-11-12 and 2026-11-13) **P1 feature (owner, 2026-11-12).** **The move** (`cli` with the `workspace` session; `devops` for
  the private module in CI): the engine and its leaves go to `loaapp/workspace` with their history;
  Arbor imports the module at a pinned version.
- (closed 2026-11-20, built) **P2 gap, in part (found 2026-11-14, closing the browser's secrets; in part 2026-11-14, branches
  `coding-runtime-dir`, `coding-runtime-sweep` and `coding-home-owned`).** **A workspace's runtime
  directory outlives it.** Built (docs/2026-11-09-design-coding-tools.md §9 "The runtime directory" and "A node
  owns its coding home"): `runtime-dir` in the coding home, the actor file, the guard, the removal
  at a session's archive or purge, the sweep at the node's start, the runtime root removed at a
  clean stop when it holds no key, and `arbor run`'s temporary coding home taking its runtime root
  with it. Open: **the removal at a workspace's close, a session's close and the prune**,
  to be done with the bump to the workspace engine's next version, on the engine's word that every
  process of the workspace has ended. In v0.8.1 the engine's `drop` (`engine/env.go`) kills a
  foreground command's group and does not wait for it, ends its wait for the background processes
  when the context ends, and never kills a process that left its group. That version should also
  remove `out/` in `drop` (`engine/shell.go` `startWith` makes it), a change in `loaapp/workspace`.
  **The stale pass (2026-11-20).** The engine is at v0.10.6 now; the removal at a workspace's close, a session's close and the prune is still open (the directory goes only with a session's deletion).
  **Built 2026-11-20 (`cli`).** A workspace's close and its session's close already removed the directory once the engine (v0.9.0 and after) answered that everything ended (`closeEngine`, `module/coding/live.go`); the prune now removes it too, under the guard (`module/coding/module.go`, `Prune`). Tests: `TestACloseRemovesTheWorkspacesRuntimeDirectory`, `TestASessionsCloseRemovesTheWorkspacesRuntimeDirectory`, `TestThePruneRemovesARuntimeDirectoryACloseLeft`. A close the engine answers `Unfinished` leaves it for the next start's sweep (its test is the P3 row below).
- (closed 2026-11-20, built) **P2 gap, open.** **Arbor's push does not read the repository's configuration before it runs.**
  The engine's gated operation (`engine.Config.Remote`) refuses a repository whose configuration
  sets a steering key. It is a second hold beside a confinement, no hold alone (with no confinement
  a command writes the configuration between the check and the run): move `ws_push` onto it when
  push is next touched.
  **Built 2026-11-20 (`cli`, with `workspace`; a security fix).** The workspace engine v0.11.1 (its PR 175) refuses a push through `Do`, `PushPlan` and `gitws.Mirror` with `conflict.git_config`, naming the key, before any credential is carried, when the clone's or the shared mirror's configuration sets a steering key or the tree's origin no longer matches its mirror; Arbor's `ws_push` keeps its one path (ssh, deploy keys, local remotes) and is held by `TestWsPushOfASteeredConfigurationIsRefusedAndReachesNothingElse`. Beside it (pull request 519), a node whose `--coding-sandbox` allows `none`, or whose sandboxes are unknown, opens no credentialed workspace (`conflict.coding_node_unconfined`).
- (closed 2026-11-21, built) **P3 gap (found 2026-11-14, closing the push's refusal of protected paths).** **The CLI shows a refused post to an
  exposed workspace as its code and reason only.** The CLI's reader of the workspace's `coding.result`
  (`workspaceResult`, `cli/session_workspace.go`) drops the error's details, so the paths a refusal names are not
  printed; they are in the envelope, and the console shows them. Wanted: the reader keeps the details and the
  command prints them beneath the reason.
  **Built 2026-11-21 (`cli`).** `workspaceResult` keeps the error's details, so the command prints each beneath the reason through the CLI's own `printError`, and `--json` carries `error.details` (`TestSessionWorkspaceRefusalKeepsItsDetails`).
- (closed 2026-11-21, built) **P3 gap, open (2026-11-14, from `coding-home-owned`).** **A detached writer's leftovers after
  a purge are swept by nobody.** A detached process can recreate files under a purged workspace's
  tree path; the start's tree sweep keeps a tree with no actor file, so nothing removes them.
  Candidate: keep a fileless tree only if its `.git` file names this coding home's mirror as a
  registered worktree, and sweep it otherwise. The test it needs first: that a recreated directory
  can never look like a registered worktree. The cure for the process itself is the workspace
  engine's (its sweep by marker).
  **Built 2026-11-21 (`cli`).** The start's tree sweep keeps a work tree with no actor file only when this coding home's mirror registered it (its `.git` a plain `gitdir:` file into `<home>/mirrors/<n>.git/worktrees/<entry>`, every step a real directory, the entry's `gitdir` naming this tree back) and removes the rest under the existing guard, never outside `<home>/clones` and never through a link (`module/coding/treesweep.go`; `TestARecreatedDirectoryNeverLooksLikeARegisteredWorktree`, `TestTheTreeSweepRemovesWhatADetachedWriterRecreated`). Under a confined sandbox a writer in a tree cannot write the mirror, so it cannot forge the back-pointer; under `none` it can, and such a node holds no credentials (pull request 519).
- (closed 2026-11-21, built) **P3 gap.** **A fork made from a head that left paths out does not say so**, and a prune or a purge drops a
  workspace's tree with its left-out paths and logs nothing about them (the row's `left_out` is the record).
  The design asks both (§4's table): the fork's open reply from the origin's row, one log line with the session
  and the names at the drop.
  **Built 2026-11-21 (`cli`).** A fork's row takes its origin's left-out set as it stood at the fork, marked `inherited` (inside the row's existing `left_out` JSON, no new column); the fork's open reply and its status name the paths in the fork's words (left out of the origin's checkpoint, not in this tree, to be recreated or supplied by a person) until the fork's own checkpoint replaces the set; a prune or a purge that drops a tree with left-out paths logs one line with the session, the workspace and the names (`TestAForksOpenReplyNamesWhatItsOriginLeftOut`, `TestAForkNamesTheSetItWasForkedWith`, `TestAForksStatusSaysWhoseLeftOutSetItIs`, `TestADroppedTreeLogsWhatItsCheckpointLeftOut`, `TestAForksDropLogsItsOriginsSet`).
- (closed 2026-11-21, built) **P3 bug (the coordinator, 2026-11-14).** **A step's summary prints counts a resumed change never measured**
  (`cli`). The workspace engine's fact for a change resumed after a crash can carry `diff_unavailable: true` with no
  `added` or `removed` (workspace module v0.8.1), and the SDK's step summary (`sdk/src/workspace.ts`,
  `workspaceSummary`) is built from those counts, so such a step reads "+0 −0". Decided: it says the diff is
  unavailable, and never prints counts that were not measured. Fixed the next time `sdk/src` is opened for another
  reason, with the embedded quality app's version bump and its pinning test (`quality_judge_test.go`) in that same
  change.
  **Built 2026-11-21 (`cli`).** `workspaceSummary` says "diff unavailable (resumed after a crash)" for a fact with `diff_unavailable` or no measured counts, and a patch with some files unmeasured sums the measured and says how many are not; quality 0.3.28 (`sdk/test/summary.test.ts`).
- (closed 2026-11-21, a test) **P3 gap.** **The `Unfinished` branch of the close's runtime removal has no test**: a workspace whose engine
  answers `*engine.Unfinished` at the bound keeps its directory and logs kind, process and pid; a test needs a
  process the engine cannot end inside `CloseBound` (10 s on the engine's timer, `Config.After`).
  **Closed 2026-11-21 (`cli`), a test.** `TestAnUnfinishedCloseKeepsTheRuntimeDirectoryAndLogsWhatWasLeft` (`module/coding/process_test.go`) fires the engine's `CloseBound` through the module's `Deps.After` while a detached child holds the output open: the close answers `Unfinished`, the runtime directory stays, and one Warn line names the process and its pid, no command line.
- (closed 2026-11-21, CI) **P3 test gap (2026-11-20, from pull request 519; `devops`).** **The failed browser start's secret test skips on Linux CI.** `TestCodingAFailedBrowserStartKeepsNoSecret` holds a `coding.env` secret, so since pull request 519 it runs confined: on Linux under bubblewrap, which needs `sandbox-helper`, named by `ARBOR_TEST_CODING_HELPER`; `ci.yml` does not export it for the root shards, so the test skips there (before, it ran under `none`, which 519 refuses for a workspace holding a secret). It runs on macOS under seatbelt. Closes when the root shards build an arbor binary and export the variable, and the test is seen running on Linux.
  **Closed 2026-11-21 (`cli`), as built.** Pull request 532 builds the arbor binary in the root shards and exports `ARBOR_TEST_CODING_HELPER`; `main`'s full run 44935292544 (284ba7a9, `go (root-1)` and `go (root-2)` on AWS) is green with one skip in all, `TestCodingTheBrowserForReal`, so `TestCodingAFailedBrowserStartKeepsNoSecret` ran confined under bubblewrap and passed. Its skip's reason no longer says CI does not export the helper.

## Found by the mutation sweep's triage (2026-11-13)

The first full mutation sweep since 6 October ran on 2026-11-13 (`docs/2026-11-12-report-mutation-triage-runtime.md` has
the triage of `runtime/turn.go` and `runtime/node.go`). Reading the survivors found two things that are
the product's and not the tests':

- **P1 defect, fixed.** **A turn could run past a cap's stop.** After the commit that crosses a stop
  threshold the kernel parks the actor, and the turn read the actor to learn of it (`runtime/turn.go`,
  `metered`); when that one read failed the turn carried on, and every store accepted a later commit at
  the same epoch on the parked actor (a stop at 100 ended with 300 spent). Fixed 2026-11-13: a failed
  read cuts the turn as the stop would, and every store refuses a commit on a parked actor whose epoch
  has already committed a step (`domain.CheckNotCut`, `conflict.cap_stopped`), which the turn ends on
  as a cut. Held by `runtime/cap_stop_read_test.go` and the contract scenario
  `CapStopRefusesTheCutEpochsNextCommit`. The commit's own answer still does not say it parked the
  actor; that would change `CommitStep` on every store.
- **P2 defect, fixed.** **A negative `lifetime.maxRetries` meant "never park".** Nothing validated the
  field, so a turn that always crashed was retried for ever. Fixed 2026-11-13: refused as `range` in a
  bundle's `modules.lifetime` and in the settings' `app.lifetime` and `actor.<name>.lifetime`
  (`TestANegativeMaxRetriesIsRefused`); 0 keeps the default (`TestAZeroMaxRetriesTakesTheDefault`). A
  negative `retry_wakes` parks for good at once and is left as it was.
## Found by the load test on a runner (2026-11-16)

The runs and what was read from them are in `docs/load/2026-11-16.md` (the first, a failed baseline) and
`docs/load/2026-11-16b.md` (the second, which counted the work notices), `-16c.md` (the third, clean on K-54's
cure) and `-16d.md` (the fourth, on a real Valkey server, with the profile that found K-55).

- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull request 588; K-80 stays open) **K-69, P2 (2026-11-17, found measuring K-27; `cli`; open).** **After `ANALYZE`, a heal far behind on a long actor walks `outbox_event_pkey` and removes the actor's whole history by filter.** `_stream_backlog_stream`'s page, 100 behind: 99,900 rows removed and 32.8 ms at 100,000 rows (140,000 buffers), 9,900 and 8.7 ms at 10,000, 900 and 7.0 ms at 1,000; one row behind is the same (99,999 removed, 25 ms at 100,000). The plan node is `Index Scan using outbox_event_pkey on outbox_event o`, `Filter: (for_whom <> '@none' AND agent_id = (x.*).id AND ROW(agent_id, pos) > ROW((x.*).id, p_after))`. The kept young plan and the no-statistics plan read `outbox_pos_idx` and the page alone. Two rewrites of the page's lateral were tried on 2026-11-17 and measured with `TestMeasurePostgresK26K27`; neither changed the plan, so neither is kept: (1) `ORDER BY o.agent_id, o.pos` beside the row comparison; (2) the actor as a plain column of the driving subquery (`x.id AS aid`, `o.agent_id = w.aid AND (o.agent_id, o.pos) > (w.aid, p_after)`) with that ordering. The same 99,900 removed at 100,000 rows after both. A third rewrite was tried 2026-11-17 and reverted: the actor's rows in a lateral of their own (`FROM (SELECT ... FROM outbox_read x WHERE x.agent_id = actor AND x.pos > p_after AND ... ORDER BY x.pos OFFSET 0) o`, the binding lateral and the stream test after it, the page's LIMIT outside). It did move the probe's figure (100,000 rows, 100 behind, after `ANALYZE`: 32.8 ms to 4.7 ms; first call from 0 5.0 ms), but not to `outbox_pos_idx`: the plan was `Index Scan using outbox_event_pkey on outbox_event o`, `Index Cond: (pos > $3)`, `Filter: (for_whom <> '@none' AND agent_id = (x.*).id)`, the cursor now a plain index condition on the key with the actor a filter, cheap in the probe only because one session wrote the outbox. `TestTheHealsReadSeeksOnlyTheStreamsActorsRows` (a session holding most of the outbox, analyzed, one row behind) failed on it: 400 rows removed by filter, the key walked from the cursor, the very plan the row comparison exists to prevent. The lateral's own ORDER BY/LIMIT could not be used as the general statement's `others` does, since the stream's test of the matched binding follows the rows and a limit inside it would change the page. The remaining cure: a per-actor plpgsql loop the way `_stream_prev_search` searches, not built (heals are rare; the coordinator 2026-11-17). The loop is the cure's brief's. It is a cost of about 30 ms at 100,000 rows and grows with the actor's history, on a node whose outbox was analyzed and whose tail is far behind; the cure is the loop or a cheaper rewrite, and it needs the plan survey's grid after it. **Two more tries on 2026-11-20 (`backend`, the store branch; neither kept; the branch `k69-actor-loop` holds both, measured, not for merge).** The coordinator's bar: flat to 100,000 rows, and a short actor's page and commit inside their bands in every state. Both pass the heal's equivalence and plan tests and the stream suites. Measured with `TestMeasurePostgresK26K27`, the heal's whole call, against `store-fixes`: (1) The per-actor plpgsql loop above (`_stream_page_of`): each actor's rows 64 at a time by the row comparison, each row matched to its binding and returned one by one. 100,000 rows after `ANALYZE`: one row behind 26.48 to 2.89 ms, 100 behind 28.05 to 14.05 ms, the actor's reads on `outbox_pos_idx` with nothing removed. But every 100-row page cost about 7 ms more, in every state (1,000 rows, first call from 0: 1.9 to 2.7 ms became 9.5 to 9.7 ms), at about 70 µs a row matched one by one against about 20 µs set-based: it fails the short actor's band. (2) A per-actor chunk read set-based: the chunk's last position by the keys alone, then the chunk's rows matched to their bindings in one statement per actor (its actor and cursor parameters), returned by `RETURN QUERY`. Two alternated rounds a side, within 0.3 ms of each other. 1,000 rows: inside the band in every state, better than the base with no statistics and with the kept plan (100 behind 2.0 to 2.7 ms became 1.8 to 2.1 ms); one row behind 0.15 to 0.2 ms slower. 100,000 rows after `ANALYZE`: one row behind 27 to 5.2 ms, 100 behind 28 to 6.5 ms. But not flat: 5 to 6.7 ms in every state at 100,000 rows against 1 to 2.3 ms at 1,000, and slower than the base there with no statistics and with the kept plan (one row behind 2.9 to 5.1 ms, first call from 0 1.9 to 5.8 ms). Its plans read the same 100 rows by `outbox_pos_idx` with nothing removed at both sizes; what grows is their cost (the page's statement 4.9 to 9.2 ms under explain, 2,020 to 2,406 buffers), inferred to be the chunk read twice (by its keys, then through `outbox_read`), not measured further. A cure still open: the second variant without the key-only read (the chunk's own last row as the next cursor). **Cured on the store branch 2026-11-21 (`backend`, pull request 588; it closes when the branch merges):** that variant, the chunk read once through `outbox_read` and the next cursor its own last row. After `ANALYZE` at 100,000 rows one behind 29.4 to 3.5 ms and 100 behind 30.7 to 5.0 ms (the page 100 rows read, 0 removed, 2,631 buffers against 140,502); every state equal or faster at 1,000 rows; results equal. The bar, honestly: a short actor inside its bands in every state, met; flat to 100,000, met for the page and not for the heal as a whole (3.5 to 5 ms at 100,000 against 0.8 to 2 ms at 1,000), the growth the base's too (with no statistics the two are equal) and inferred to be the heal's `other` statement: K-80.
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull request 654) **K-82, P2 (2026-11-22, found measuring K-81's cure; `backend`; built on the store branch, PR 654, 2026-11-22: the session columns, one seek a session, the switch deleted; a page of 1000 of 1,000 actors at 100,000 rows 113.8 → 6.2 ms, the write side flat).** **A wide session's ledger page still costs its rows on SQLite.** K-81 reads a page's outbox rows and steps by a seek per actor (`outbox_event` and `turn_step` have no session column), which costs more than the read of every row past the head once a session has more than a few actors, so a session wider than `ledgerPerActorMax` (8, `store/sqlite/coordination.go`) reads them as before K-81, O(rows past the head). Measured on a quiet machine (`TestMeasureLedgerWidthCrossover`, medians of 5, a page of 1000): 1,000 actors and 15,000 rows, 130 ms per actor against 19 ms whole; 100,000 rows, 217 against 114 ms. With the switch a wide page reads as before K-81: 1,000 actors and 15,000 rows, a page of 1000 from row 50, 24 ms before K-81, 121-153 ms with K-81 and no switch, 19 ms by the read the switch takes (two quiet runs, not one). The switch gives up per actor's win on narrow-but-not-tiny sessions read in small pages (32 actors, 100,000 rows, a page of 100: 18 ms per actor, 112 ms whole). The cure: a `session_id` column on `outbox_event` and `turn_step` with `(session_id, pos)` indexes, one seek a session; it deletes `ledgerPerActorMax`, its switch and the width scenario's straddle check (`TestTheLedgerWidthScenarioStraddlesTheSwitch`). The memory store keeps each session's rows apart and has no switch (1,000 actors: 1.3 ms a page, against 3.3 ms before K-81).
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull request 657) **K-83, P2 (2026-11-22, found measuring K-81's cure; `backend`; built on the store branch, its pull request beside K-82's PR 654, 2026-11-22: each source's first rows by the session's index, the session columns held by a composite foreign key; a page of 1000 at 100,000 rows and 1,000 actors 565 → 4.9 ms, a page's buffers flat in length and width in custom and generic plans).** **A ledger page on Postgres costs the session's rows, more for a wide one.** `ledger_since_rows` and `ledger_since_steps` (`store/postgres/sql/002_procs.sql`) are one `ORDER BY pos LIMIT` over the session's union view (`v_conversation_flow`) and its steps joined by actor; the page's time grows with the session (`TestMeasurePostgresLedgerWidth`, medians of 5): two actors, a page of 100, 2.5-13 ms at 15,000 rows and 22-72 ms at 100,000; a page of 1000 at 100,000 rows, 360-440 ms at 64 actors and 430-573 ms at 1,000. Not traced: the procedures' plans (`EXPLAIN (ANALYZE, BUFFERS)` of their statements at 100,000 rows, two and 1,000 actors) are the first thing to read; any cure by the store rule, every store measured.
- (closed 2026-12-15 by the forward merge of `store-fixes` into `main`: pull requests 488 and 489) **K-60, P2, measure first; reading only until K-57 and K-56 are up (2026-11-16, with K-56,
  `docs/load/2026-11-16f.md` and `-16i.md`).** **What a turn costs.** **Items 6 and 7 built on `store-fixes`, PRs 488 and 489; they close when the branch merges to `main`, still open on `main`.** A turn of one message and one reply on
  Postgres is 26.7 round trips, 185 statements inside them and 21 ms of the server's execution time, and about
  12 ms of the node's and the driver's CPU; the server took about half the machine. To read first, none a
  finding yet: three `actor_ledger_page` calls a turn (1.2 ms and 415 blocks each; the agent loop's history
  load is the first suspect, not traced); `commit_step` at 5.2 ms and 170 blocks a call, a third of it the
  per-commit meter, caps and labels writes; five inbox selects a turn; and on the node the bundle's
  activation (`loadBundle`, `Modules.link`, 9 to 11% of the process's CPU: whether it is per turn is the first
  thing to say). Any cure is a plan to the coordinator; the two in a store procedure go by the store rule.
  Noted 2026-11-18 (K-72's measurement): every turn makes three backward `actor_ledger_page` reads from the head
  (page 200); whether the turn needs three is a cheaper question than how each is planned.
  **Read 2026-11-19 (code only), and the coordinator's rulings the same day.** Two of the three reads were
  the unfinished turn the claim already held (`Claim.Resume`): `script/actor.go`'s `newActorTurn` and the loop's
  `prepareUnfinished` each called `domain.UnfinishedTurn`; the third is the history walk (`loop/history.go`),
  needed once. The other costs read: `commit_step`'s cap evaluation runs on every commit and its labels write
  runs with nothing to write (the node sends `'{}'`, not NULL); of a notice-claimed turn's five inbox reads,
  `idleFor` repeats `nextTurn`'s and `claimOne` repeats the linger's when the delay is 0; the bundle is
  activated in a fresh VM every turn (the design), and the allow-list check is compiled every turn. The order
  ruled: (1) the claim's Resume handed to the behavior, (3) the allow-list check compiled once, (2) the two
  repeated inbox reads dropped only where the lost-notice fault tests prove each a pure repeat; later, a
  smaller first page for the history read and a profile of the bundle's activation; after the store freeze,
  NULL for empty labels and no cap evaluation where no scope holds a cap (store changes). A design, not a
  patch: the context cache written through the turn's own epoch at its end, so the history walk lags no turn.
  **(1) built 2026-11-19 (pull request: `k60-resume`).** `domain.Activation` carries the claim's `Resume` and
  `ResumeGiven` (only the runtime sets it, so its nil is "no unfinished turn" and is never read again);
  `Activation.Unfinished` is the one read, the ledger's only for a caller other than the runtime. Held by
  `coordtest`'s resume cases (the claim's `Resume` equals `UnfinishedTurn` after a first claim, a cut turn, two
  crashes across epochs, a crash marker, a claim at the K-40 backoff, an unpark, a final step and a batch of
  `ClaimDue`, on every store) and `script/actor_resume_test.go` (recorded calls replayed exactly once across
  two crashes). 100 one-message, one-reply turns on Postgres, three alternated runs a side: `actor_ledger_page`
  3.00 to 1.00 calls a turn, 1.65 to 1.76 ms to 0.91 to 0.97 ms of ledger time a turn; `commit_step` unchanged
  within the runs' spread.
  **Items 6 and 7, measured and built on the store branch, 2026-11-20 (`backend`; `store-fixes`, pull requests 488
  and 489).** A correction first. The plan (`docs/2026-11-20-plan-store-branch.md`) proposed skipping item 7's
  evaluation when a commit adds nothing to the meter. No commit adds nothing: `commit_step`'s `v_added` always
  carries `steps: 1`, a cappable counter, so the meter's updates of the agent, every ancestor's subtree and the
  session run on every commit by design. What item 7 skips is "no scope holds a cap" alone. Item 6, Postgres only:
  the store sent `'{}'` for no labels, so `commit_step` updated the session's row a second time on every commit
  (SQLite and memory already skip it). Now the store sends NULL and the procedure's guard adds `p_labels <> '{}'`.
  Measured: 1,930 to 1,846 bytes of WAL a commit (−4.5%), 1.131 to 1.121 ms a commit. On the K-60 probe (100 turns,
  three alternated runs a side), `commit_step`'s median was 1,599 to 1,726 µs before and 1,597 to 1,654 µs after,
  inside the spread. Item 7: building the scopes and evaluating `_cap_crossings` with no cap anywhere cost 89 µs a
  commit. The guard (the actor's and the session's caps in hand, an `EXISTS` over the ancestors' caps that probes
  `agent_pkey`) costs 4.4 µs, and a child's claim and commit went from 1.19–1.27 ms to 1.08–1.17 ms, about 0.10 ms
  (8%), in two rounds of three runs a side. The coordinator ruled it built though a turn's spread would hide it:
  the band rule exists so noise cannot hide a regression, not to refuse a saving a deterministic measure shows.
  Held by `CapOnOneScopeAloneStillActs` (every store: the actor's, an ancestor's three levels up and the
  session's cap each notify and stop as before) and `TestTheCapGuardProbesTheAncestorsByTheirKeys`.
  **The smaller first page, built 2026-11-20 (`backend`; pull request 526).** Counted first: on 100 one-message,
  one-reply turns with the context cache on, the history walk made one `ActorLedger` read a turn, `limit=200` back from the head,
  and used 6 of the entries (the epoch it skips and the one before; derived from the walk's rule, not wrapped), the page full
  from about turn 50. A walk back from the head now reads `domain.LedgerFirstPage` (16) first and doubles to the reader's page;
  forward reads and reads back from an index keep the page. Measured on the K-60 node probe (4 workers, 200 turns each, two
  alternated runs a side, allocations counted, the machine not quiet so no time is claimed): SQLite 93,879 and 92,552 to 88,474
  and 88,842 allocations a turn (−4.9%), 9.91 and 9.77 to 9.45 and 9.48 MB a turn (−3.8%); the memory store −1.5% allocations,
  −3% bytes. Postgres not measured: the coordinator's rule was either side visibly lower. Held by
  `TestABackwardWalkFromTheHeadStartsWithASmallPage` (domain) and `TestALongConversationsTurnReadsItsHistoryInOneSmallRead` (a turn
  past a whole page reads one page of 16; red on main, 200).
  **The bundle's activation, profiled 2026-11-21 (`backend`); nothing built, by the coordinator's ruling.** Read: the bundle
  is activated once a turn, at `Receive` (`runtime/turn.go`, before the step loop), not once a step, each time in a fresh
  VM; its compiled program is cached by digest (`script/loader.go`), so what a turn pays is the bundle's evaluation.
  Measured, the support-desk app (173 KB bundle), 3,000 activations, two runs with the machine held quiet: 580 and 573 µs
  an activation at the median (p99 1.43 and 1.36 ms), of which `RunProgram` (the SDK's and the app's top level) 481 and
  472 µs (82 to 83%), `checkAllowList` 44 and 45 µs (8%), the SDK's `activate` in JS 36 and 37 µs (6%), the rest under 3%;
  17,743 allocations and 1.24 MB an activation (22,396 and 1.59 MB on the same probe 2026-11-18, cause not traced). On a
  node (4 workers × 500 turns on SQLite, the CPU profile focused on the node's turn stacks), activation was 0.34 of
  2.91 s and 0.29 of 2.72 s, 11 to 12%, as the row first said. Two cautions on that run: Go's CPU profile undercounts on
  macOS (the focused profile gives about 170 µs a turn against the probe's 580), so its shares are read and its absolute
  times are not; and the probe's own `WaitQuiet` rereads the whole ledger at each poll and took 63% of the profile, so
  the run gives no turn's wall time or allocations. Ruled (the coordinator): the allow-list check stays per turn (about
  1% of a turn, not worth touching a check in the stability push); the fresh VM a turn stays (isolation); a smaller SDK
  evaluation is a roadmap P3 line (the standard library), profiled by JS function first. The probe is the measure-tagged
  branch `k60-bundle-measure` (`script/measure_k60_test.go`, `tests/load/measure_k60_node_test.go`). What is left of the
  row is items 6 and 7, which close when `store-fixes` merges.
  Noted 2026-11-18 (K-67's step 0b): the node's Postgres pool holds pgx's default `MaxConns`, the larger of 4 and
  the node's CPUs (`postgres.NewPool` sets no size), so on a fleet sharing one Postgres the connections multiply by
  the node count. A deployment sets it in the store's URL with `pool_max_conns` (pgx v5.11.0
  `pgxpool/pool.go:346`, `:373-385`), now written beside `--store` in `docs/model.md`.
  **The stale pass (2026-11-20).** Items 1 and 3 are built (pull requests 451, 452) and item 2 has its proof (453); left: a smaller first page of the history read, a profile of the bundle's activation, and no labels or cap work where nothing holds one. The first page and the profile are done since (pull request 526; the profile above).
  **The history read removed, 2026-11-23 (`backend`; branch `k60-history-page`; the coordinator's word: build it
  only at 10% of a turn on some store).** Measured first (cli's quiet slots, 100 messages after 60 turns, a message's
  `arbor.turn` spans, `turn_history_measure_test.go`): the read of 16 back from the head was 28 µs of 5.8 ms on memory
  (0.5%), 0.9 to 1.5 ms of 13 to 15 ms on SQLite (6 to 10%), 1.4 to 1.5 ms of 11.5 to 12.3 ms on Postgres (12%). Built:
  the runtime hands a turn the steps its resident committed at the epoch before (`domain.Activation.Prior`), only when
  every commit there succeeded and the claim's epoch is the next one; the loop reads them in place of the ledger when
  the context cache leaves exactly that epoch (pull request 665, merged 2026-11-23; a resident's record capped at 256 KiB).
  After, on every store: no history read a turn (was 1). A message's turns at the median, three alternated pairs of 300
  messages: Postgres 16.46 to 14.23, 15.56 to 13.98 and 17.31 to 13.10 ms (the read was 1.7 ms); SQLite 25.35 to 23.93,
  27.81 to 24.18 and 28.65 to 22.71 ms (the read 4.4 to 4.9 ms); memory unchanged. What is left of the row: no labels or
  cap work where nothing holds one (store changes, the next store branch).
- (closed 2026-11-21 with pull request 562: each drop counted on `arbor.runtime.node_events.dropped` by `node_events.window`, the first of a run warning once, the run ended at the next drain; `TestADroppedNodeEventIsCountedAndARunOfThemWarnsOnce`) **P3 (found 2026-11-16, reading the root's `activity.go` for the load run's count; not fixed).** **The node's
  event window drops its oldest waiting events silently.** Node events reach their window through a queue of
  1,024 per window (`nodeEventPending`); past it the oldest is dropped, with no count and no line, and an
  append that fails is logged at Debug only. That is by design for a view ("a stalled store costs memory once
  and never blocks the node"), but nothing says that it happened, so a reader of the window cannot tell a quiet
  node from one whose events were dropped, and a count made from events is not exact under a slow stream
  store. Not shown to have happened: the load run now prints the metric `arbor.runtime.notices` beside the
  events' count and says where they differ. The cure, if wanted: a counter of dropped events (and a node event
  for the first of a run of drops). S, the root and `telemetry`; no store.
- (closed 2026-11-21 as measured, the coordinator's rule: under 5% of the model call, nothing built. Measured by `backend` (`tests/load/measure_l611_test.go`, on the measure branch `l611-measure`): a real model's stream (Ollama, gemma4:12b, six runs of about 250 words) with each text fragment appended as the runtime's `deltaSink` does, to a real Valkey on loopback: 293 to 322 fragments a call, appends summed 148 to 189 ms (p50 0.46 to 0.59 ms, max 1.6 ms), 0.55 to 1.00% of the model call (median 0.89%); against the streaming window alone (the call less its first fragment's wait) 2.9 to 4.1%. The loop forwards only text and its leak filter may join fragments, so the count is an upper bound. Read: the append inside the call is backpressure, a slow stream store slowing the turn rather than queuing its output. Left as it is; a faster model or a store across a network raises the share, and the coalescing writer proposed (one goroutine a turn, fragments joined while an append is in flight, flushed before every other stream write of the step) is the cure if a measure ever shows it past 5%.) **P3 (2026-11-16, with K-55; a question, not started).** **A turn's streamed text is appended to the stream
  store inside the model call's span**, synchronously, so the stream store's latency is the model call's in
  every figure (`arbor.llm.latency_seconds`, the exchange's `latency_ms`) and a slow stream store slows the
  turn. Whether the append belongs inside the span, and whether it should hold the turn at all, is to be
  decided; S to M once decided.
- **K-55, P1, closed 2026-11-16 (found that day by the load test on a real Valkey server, `docs/load/2026-11-16d.md`;
  shown by a block profile; cured by pull request 342; shown on a runner, `docs/load/2026-11-16e.md`).** **A node's stream appends wait for a connection of its one Redis pool, which
  its own open SSE tails hold in blocking reads.** `openRedis` set no pool size, so go-redis's default held: 10
  connections a CPU. Every tail reads its streams with a blocking `XREAD` in slices and holds its connection for
  the slice. With more open tails than connections the pool is always empty, and every command waits its turn
  behind blocked readers: a turn's streamed text (appended inside the model call), the pump's delivery, the
  breaker's read, the tails' own reads. Measured at 200 sessions and 240 tails on two 8-core nodes: a turn's
  mean 3.1 s of which the model call's span 2.3 s with a model that answers in 200 ms; the profile puts 2.30 of
  the span's 2.53 hours of summed delay in `pool.(*ConnPool).waitTurn`, and 5.05 hours of it in the whole
  process (the report has the table). The same on miniredis and on Valkey, on the runner and on a development
  machine held to 8 cores. It is the product's: any node with more open tails than ten a core has it, with any
  provider; nothing is lost, every turn on the node is seconds slower and its tails lag. Past the pool's
  timeout (6 s with the node's options) a wait became a retryable `unavailable`, and by reading no turn failed
  and no breaker opened for it: a delta's append was dropped at Debug (`runtime/turn.go`, `deltaSink.append`);
  the pump left the row for the sweeper with a `pump_failed` event; the breaker's read failed open to the
  node's own breaker after waiting; a tail's read ended its SSE response and the client reconnects by its
  cursor. So it was slow, with deltas lost from the live stream at worst, not wrong.
  **Cured by pull request 342 (2026-11-16; figures a development machine's, 200 sessions, two nodes, Valkey, the
  200 ms model):** blocking reads take their connections from a pool of their own (`--redis-readers`,
  `ARBOR_REDIS_READERS`, 256 by default: each open tail costs one until one reader a node fans out, and tails
  past it wait for each other, never a command); the commands' pool stays at 10 a CPU. A turn's mean 3,192 to
  216 ms, the model call's span 2,306 to 205 ms, 58 to 793 turns a second. Held by the shared ephemeral suite's
  `BlockedReadersLeaveCommandsAlone` (memory, a real Valkey, a three-primary cluster) and by
  `TestValkey_CommandsNeverWaitBehindReaders` (the commands' pool's wait count is zero with 8 readers parked;
  88 on one pool). The pools' counters are metrics (`arbor.redis.pool.connections`, `.idle`, `.waits`,
  `.timeouts`, by `redis.pool`). **Closed on the runner's run** (an m7g.2xlarge, so no ceiling is read from it):
  the node's turn 49 to 52 ms at the mean with a model that answers at once and 265 to 287 ms with the 200 ms
  model (1,992 to 3,134 before, on an m8g), the model call's span 8 and 207 ms, 197 to 232 turns a second.
  Two answers owed with it. What in the commit's histogram had waited: nothing of Redis: it covers the Postgres
  `CommitStep` alone; in the profile before the cure a commit waited 8.8 ms for a connection of the node's
  Postgres pool (pgx's default of 8 on 8 cores, which the two nodes of the load test SHARED until pull request 362: 8 between them, not 8 a node as first written here) and 1.2 ms after, of a commit's mean of 2.35 ms; who held
  those connections before is not shown (a block profile shows who waits). And a wrapped store still reports
  the pools: the root reads them from the store as it opened it, before the chaos decorator
  (`opened := stores`, `app.go`).
- **P3 gap, S, closed 2026-11-16 (found with K-55).** **There is no duration metric for the ephemeral store's calls**
  (`arbor.store.call.*` is the SQLite store's alone). One histogram by method would have shown K-55 in the
  first report's table. **Built:** `arbor.ephemeral.call.duration_seconds`, a histogram of seconds (the form of
  `arbor.runtime.commit.duration_seconds`; twelve bounds from 50 microseconds to 5 seconds) by `ephemeral.op`, one
  series for each of the interface's eleven methods; the root's `timedEphemeral` (`ephemeral_timed.go`) records
  one observation a call, failed or not, over the store as opened and under the chaos decorator; a blocking
  `ReadStreams` is not timed (its length is the tail's wait; the readers' pool's `waits` and `timeouts` are the
  tails' health); the fleet's trace store and series call through it. Cost on the memory store: about +0.1 microsecond
  and no allocation a call (`AppendStream` 444 to 449 ns bare, 547 to 549 timed, 3 allocs both; `HashGet` 19.3 ns bare,
  161 to 163 timed, 0 allocs both); those per-call figures are the evidence. A benchmark of a scripted turn on a whole
  node proves little (the turn is dominated by the harness's wait, about 300 ms; 304.2 to 304.5 ms untimed against 304.1
  to 304.6 ms timed), and is not offered as evidence. The Valkey benchmark (`BenchmarkEphemeralCallValkey`, integration
  tag) on an m7g.2xlarge, Valkey 7.2.15 on loopback, three runs, every bare run before every timed one (so indicative, not a
  bound; bench run 43848994717 at commit f3684d37): `AppendStream` 31.6 microseconds bare, 33.3 timed; `HashGet` 27.0 bare, 28.0
  timed; no added bytes or allocations. Owed: the same benchmark with the two interleaved. Every call of the node to its
  ephemeral store is timed, the modules' included (the swap is made before any module is built; the outbound module's reads
  are in the series), a blocking read apart. **The series is not in a node's
  reflection** (`telemetry.OmittedFromReflection`): eleven histograms were about 23 KB a reflection, rewritten every
  reflect tick; it is served from the metrics component, and one snapshot of the fleet's series grows by about 2.9 KB
  (263 bytes an operation). For scale, a node's whole reflection after some turns is 38.5 KB, 36.4 KB of it metrics in 216
  entries, 20.3 KB of those 80 histogram entries (16 series in four windows).
- **K-54, P1, closed 2026-11-16 (found that day; cured in the store by pull request 318; the runner's run on
  that cure alone is clean: `docs/load/2026-11-16c.md`, 4,000 replies of 4,000 in each of four runs, 4,200
  notifications sent and taken on each node).** **On Postgres a message due at the call's own now was not due at it, and raised no work notice,
  when the instant had more than half a microsecond past the microsecond.** An instant reached the procedures
  by two roads: a parameter, which pgx cuts down to the microsecond, and a column of a JSON row, which Postgres
  rounds to it. So `deliver_at <= p_now` was false for a message due "now": `insert_message` raised no notice,
  and a peek, a claim or a commit at that same instant did not see the message as due (the same test in
  `due_messages`, `claim_agent`, the due scan, `commit_step` and `advance_clock`). On a node whose clock has
  nanoseconds (every Linux node; a Mac's has none, which is why no local run showed it) about half the posts
  raised no notice; an actor idle on a node then waited for the rest of its idle hold (wake path W1, up to five
  minutes), an actor no node held for the next poll. Nothing was lost. Shown by the load test on a runner
  (113 to 182 of 4,000 turns a run with no reply in two minutes; the server sent about 2,190 notifications for
  4,000 posts) and by contract cases red on Postgres at 600 and 999 ns (`domain/coordtest/notifyrounding.go`:
  a posted message, a commit's send, a spawn's boot, a session's and an instance's boots, an advanced clock;
  green on memory and SQLite). The cure: every instant the Postgres store puts in a JSON row is cut to the
  microsecond, as a parameter is (`usec`; `TestEveryTimeInTheJSONIsAtTheMicrosecond` fails on a time field that
  goes another way). Beside it, merged the same day: the node's clock at the microsecond as a change of
  its own (pull request 319), which keeps every store from being handed such an instant by the node at all; a read of the other Postgres stores found no place where the two roads give a wrong answer.
- **K-56, P1, customer impact (2026-11-16; found by the load test on a runner, shown by a block profile,
  `docs/load/2026-11-16f.md`; restated and raised from P2 by the coordinator the same day; fixed now under the
  owner's rule, a plan to the coordinator before a line, built after K-57).** **A node starts its turns one at
  a time: every turn's start waits at one mutex, `claimMu`, which the node holds across a store call.**
  `nextTurn` (`runtime/turn.go`) calls `ClaimAgent` under it for every turn of every resident, `claimOne`
  (`runtime/dispatcher.go`) holds it across its inbox read and its claim, and the poll across `ClaimDue` once
  a second (K-30's statement). On an 8-core runner at 200 sessions the waiting for it was 3,389 s over 4,000
  turns, 847 ms a turn, of a driver's turn of 786 ms at the mean; a node's throughput does not rise with its
  cores (two nodes turned over 215 to 226 turns a second whatever was asked). Before the cure, mean ms, two
  nodes (draw 4, the statements' extension on); the cure's proof is this table again:

  | model | sessions | driver's turn | node's turn | difference | turns/s |
  |---|---|---|---|---|---|
  | 200 ms | 10 | 240 | 232 | 7 | 41 |
  | 200 ms | 50 | 274 | 248 | 26 | 177 |
  | 200 ms | 200 | 883 | 324 | 559 | 216 |
  | at once | 10 | 55 | 44 | 11 | 173 |
  | at once | 50 | 226 | 75 | 151 | 215 |
  | at once | 200 | 823 | 77 | 746 | 226 |

  It is not the Postgres pool (4 or 32 connections a node moved the stretch from 788 to 750 ms) nor Redis (no
  wait in either pool). First read as 200 sessions queued for a machine at its limit: that was `backend`'s and
  the coordinator's explanation, and the block profile killed it as the mechanism (the law it rested on holds
  for any closed load). The machine was 80 to 92% busy as well, so what a node does once the mutex is gone is
  not known. The cure, sized and not designed: M, the runtime only, no store change; the exclusion the mutex
  is for (a resident's re-claim against the poll's re-host of the same actor) is per actor, not per node. The
  latency ceilings (target d) wait for it, and will be set on an arrival rate, not on a closed load.

  **Built 2026-11-16, stage one.** `claimMu` is a read-write lock: a resident's re-claim and a linger's claim
  take it shared, the poll exclusively; a linger's inbox read moved ahead of the lock; a linger's entry in
  `pending` is a token, so a linger deletes only its own entry and an overtaken one claims nothing (a behaviour
  change, `docs/wake-path.md` §8 question 7 closed); a claim in the store holds one of the node's slots. Tests:
  `runtime/claim_shared_test.go`. Measured on a development machine, not a runner (two nodes, Valkey, 200
  sessions at once, three runs each side): the wake's mean on the resident routes fell from 149 to 159 ms to 28
  to 49 ms, the notice route's stayed at about 116 ms (the linger, not the lock), and turns a second went from
  1,039 to 1,074 to 1,116 to 1,123. SQLite at 200 sessions lost nothing (no error, no timeout) and turned over
  305 to 312 a second against 311 to 314. One node on Postgres at 200 sessions ran at about 33 turns a second on
  both sides, with connection resets in the third run of each: not this change's, not explained, and to be read
  on its own. Not run: 10 and 50 sessions and the two-node table after the scope was cut, and the "before" side
  at 20,000 actors. The runner's proof (run 43892479315, draw 4's shape, an m7g.2xlarge, two nodes on Valkey, one
  run): at 200 sessions with the model at once the driver's turn went from 823 to 736 ms at the mean and turns a
  second from 226 to 249 (with the 200 ms model, 883 to 760 ms and 216 to 240), the machine 87 to 88% busy on both
  sides, so there the machine and not the lock is the ceiling. The node's own turn went from 77 to 512 ms: the
  wait moved from the lock into the turn, and where in the turn is not shown. The wake's fall by route is
  measured on the development machine only; the runner's report carries no wake by route.

- **K-70, P2, class proposed (2026-11-17, out of K-23 by the coordinator's ruling; `backend`; closed 2026-11-19 with pull request 443).** **`fork_session`'s
  plans kept young.** Three survey cells: "analyzed young" `#3259ff` (the agents' map, red held) and `#5f808c` (the
  positions' `bool_or`, red held and analyzed grown) in both states. `SET plan_cache_mode = force_custom_plan` on the
  procedure clears all three but costs +5.5 to +6.6 ms a fork of 600 replies (10.4 to 17.0 ms at 2,000 actors, 17.0 to
  22.5 at 20,000), and widens the binding read `#bcf287` to red held as well. A fork (a replay among them) is not a
  turn's path, but that cost was refused. The cure is per statement, beside the P3 fork row's whole-table copies.
  `docs/2026-11-17-report-k23-cure.md`.
  Built 2026-11-18: the two statements are run by plpgsql `EXECUTE` of a constant text, every value through `USING`, so
  each is planned for its values on each call; the binding read `#bcf287` is static and as it was. All three cells
  are green and none turned red. A fork of 600 replies costs +1.11 ms at 2,000 actors and +0.27 ms at 20,000 (the
  medians of three alternated runs a side; the runs drift as forks accumulate, −2.0 to +2.8 ms).
- **K-71, P2, class proposed (2026-11-17, out of K-23 by the commit band; `backend`; closed 2026-11-19 with pull request 443).** **`_maybe_close_session`'s
  plans kept young.** Two cells, "analyzed young" `#2eb06b` (the outbox's `EXISTS`) and `#05ddd9` (the lifecycle
  call's insert), red held. The function attribute clears both and costs +0.50 ms (+0.49 to +0.53 on each of 7 runs)
  on the commit that closes the last actor of a session, the only commit that calls it (the server's call counts; the
  ordinary commits never do). Its own fix: the two statements' shapes, measured on that commit.
  Built 2026-11-18: both statements by `EXECUTE` of a constant text, every value through `USING`; both cells green.
  The closing commit costs +0.19 ms at 2,000 actors and +0.25 ms at 20,000 (1.35 to 1.60 ms, steady on all three
  runs), inside the attribute's +0.50; the four ordinary commits still never call it and did not move.
- **K-73, P2, closed 2026-11-18 by the coordinator's ruling (out of K-16; `cli`; pull requests 441 and 448).**
  **The Sessions view at 100k sessions against its targets**, p50 under 50 ms on Postgres and under 150 ms on
  SQLite (a stop, not a tuning goal). With K-16 alone it was 311 ms on Postgres and 724 ms on SQLite (20% of the app
  live).
  - Pull request 441 counts ended and live sessions in separate passes, each sought by `session_app_status_idx`, and
    folds the strip into the counts.
  - Pull request 448 adds `session_app_ended_idx`, a partial covering index. It makes the ended counts index-only,
    aggregated by hash: the `OFFSET 0` fence, held by a plan test. An expression index on the outcome's status never
    gave an index-only scan on Postgres. The index's cost on a close was not measurable: 0.418 ms with and without it
    on Postgres, 0.475 / 0.471 ms on SQLite.
  - Pull request 448 also hydrates the page in one `SessionSnapshot` over its sessions (`SnapshotQuery.SessionIDs`;
    no new method).

  The final figures (p50 at 100k; 20% / 5% live; Postgres VACUUM ANALYZEd; `docs/2026-11-18-report-k16.md` has the
  steps):

  | Shape | Postgres | SQLite |
  |---|---|---|
  | default | 54 / 35 ms | 271 / 214 ms |
  | states=waiting | 55 / 37 | 275 / 221 |
  | outcome=failed | 13 / 15 | 156 / 167 |
  | text | 358 / 352 | 277 / 273 |
  | page 3 | 53 / 34 | 272 / 215 |
  | opened within 24h | 4.3 / 3.7 | 121 / 119 |

  **The outcome (the coordinator's ruling, not taken to the owner).**
  - **Postgres is done.** It meets 50 ms at the fixture's 5% live and is 4 ms over at 20%, and a real app holds
    under 0.5% live: a root's default life is 6 hours.
  - **SQLite is accepted as it is.** 214 to 271 ms at 100,000 sessions is a single-node deployment's operator page,
    at a size SQLite is not meant to carry.
  - **The text search is left as it is**: 358 ms on Postgres, 277 ms on SQLite. What a prefix match would and would
    not find is in the report.
  - Stored state and bounded counts were not built and do not go to the owner.

  **Found with the index: an index-only scan needs the visibility map.** With autovacuum off and no VACUUM after the
  seed, the index-only scan read the heap for every row and the index gained nothing (93 / 83 ms, the same as
  without it). After a VACUUM, Heap Fetches is 0. So on a node that inserts many sessions and never vacuums them
  (autovacuum off, or behind), the ended counts fall back to the heap. That is K-24's question (whether a node keeps
  its own statistics and upkeep), and it is written there.
- **K-74, P2, customer impact, opened and closed 2026-11-19 (K-60's heap probe; `backend`).**
  **A fold the model answers with no summary is asked again every turn.** When the model answered the compaction
  request with no text (a tool call, or empty), `compact` logged a warning, journaled a model step with no items and
  returned no summary; the next turn found the window over its slack again and asked again, a paid model call a turn,
  for as long as the model kept answering so. The probe (`TestMeasureK74Heap`, the memory store, one worker, a
  responder that answers the fold with a `digest` call) counted 0.93 fold requests a turn over 200 turns and 0.99
  over 1,000, 4.95 steps a turn, and a tool-call turn that grew from 4.4 MB to 157 MB of allocation over 1,000 turns.
  - **The cause.** `settleHistory` (`loop/compact.go`) asked the strategy on every activation and nothing recorded
    that the last ask had failed. What was sent was already bounded: the failed fold falls to `windowKeep`, the
    trim-in-steps rule, so a request held at most window + slack items (9 of a window of 4 and a slack of 4, over 60
    turns, with the fold failing every time, before and after the change). What grows is what is loaded: the history
    since the newest summary, whole, read from the context cache and written back each turn (`loadHistory`), so every
    turn costs the length of the history.
  - **The fix** (`loop` and `domain` types only; no store, schema or procedure): a fold with no summary stages a
    `context_fold_failed` note (`domain.FoldFailedPayload`) in the step that journals it; `loadHistory` reads the
    newest note back from the walked steps (the context cache carries it as `ContextSnapshot.FoldFailed`; a summary
    clears it); `foldBackedOff` refuses the fold, between turns (`settleHistory`) and within one
    (`modelFoldInTurn`), until the history has grown by a slack, doubled for each failure in a row past the first and capped at 64 slacks (`compactAfter`: the module's, or half the
    window, halved under budget pressure) since the failed ask. The window is trimmed as before meanwhile. The
    operator sees each failure as a `loop.context_fold_failed` note on the step of the model call, in the ledger view.
  - **Doubling, and the length note** (the coordinator's rulings 2 and 3): the wait doubles per failure in a row,
    capped at 64 slacks, and a summary resets it; a length-cut summary with text is kept and its
    `context_compacted` note carries `finish: length`.
  - **The fold without the model** (ruling 1; its own pull request): after three failed folds in a row the next is
    made with no model call. The span is stored as an artifact, the summary item is a fixed text naming its key, its
    epochs and the user's turns by key, `recall` reaches all of it, and a later real summary folds over it. It records
    zero cost and no usage; its note says `model: none` and the last failure's `cause`. With the fold failing every
    time, the history the loop loads stays within about window + 4 slacks (the test's bound is 4 + 1 + 1 + 2 + 3 + 1
    + 3 items for a window of 4 and a slack of 1). The Activity view tells it as a noted act; the console reads the
    note only as a step note's type in the ledger (`loop.context_compacted`, its body in the step drawer) and names
    no compaction anywhere, so it shows the free fold as any other fold, `model: none` in the body.
    The probe at 1,000 turns with the fold failing every time (memory store, one worker): 0.141 fold requests a turn,
    4.19 steps, 73,327 allocations and 8.85 MB a turn, and 10.8 MB a turn at turns 991 to 1000 (49.6 MB and 93.0 MB
    after the back-off alone, 81.6 MB and 157.3 MB before): flat, as it is with a fold that succeeds (8.8 MB, 10.3 MB).
  - **Why it was empty** (the owner's addition). The note and the log carry the cause, read from the response
    (`model.Response.Finish`, `FinishDetail`, its output): `content_filter` (also Anthropic's `refusal`,
    `model/anthropic/anthropic.go:947`; chat's `content_filter` and responses' `incomplete` with that reason),
    `length` (`max_tokens`, `length`, `max_output_tokens`), `tool_call`, `reasoning_only`, `empty`. A length cut or
    reasoning only is the request's shape: the fold inherited the agent's own `MaxTokens` and `Reasoning`
    (`maintenancePolicy`, `loop/compact.go`; the gateway overwrites the request's with the candidate's,
    `model/gateway/gateway.go:627`), and a reasoning model spends its thinking from the same output limit (Anthropic's
    budget family adds the thinking budget to `max_tokens`, `model/anthropic/family.go`; chat's Cloudflare floor
    `cfReasoningMinTokens`, `model/chat/chat.go:66`, exists because such a model returns `content: null` when the
    limit is too small), so it can return no text. The fold's candidates now carry `MaxTokens` 4096 and, where they
    name a reasoning level, `low` (`foldPolicy`). `low` and not `none`: chat and responses send the level as given
    and not every reasoning model takes `none`; Anthropic maps it (`none` to disabled thinking, or effort low on the
    models that cannot do without), and takes `low` as an effort or a thinking budget. A candidate that names no
    reasoning keeps none: a level sent to a model without reasoning is refused by some providers. A model that
    reasons by default with no level named is not reached by this.
  - **Figures** (the probe, memory store, tool-call turn, one worker, same machine, before then after):

    | Turns | Fold requests a turn | Steps a turn | Allocs a turn | Bytes a turn |
    |---|---|---|---|---|
    | 200 | 0.930, then 0.190 | 4.95, then 4.21 | 182,744, then 117,976 | 19.7 MB, then 13.8 MB |
    | 1,000 | 0.986, then 0.198 | 4.99, then 4.20 | 719,197, then 370,717 | 81.6 MB, then 49.6 MB |

    Bytes a turn at turns 991 to 1000: 157.3 MB, then 93.0 MB. With a fold that succeeds the same probe is flat (8.8
    MB a turn over 1,000, 10.3 MB at turns 991 to 1000).
  - **Left open by the first pull request, closed by the fold without the model (above).** With the fold failing
    the loaded history grew without bound (the cost a turn is linear in it, as the last row above shows).
  - The harness's own `WaitQuiet` ledger reads were 32.6 MB of the probe's 76 MB (the test's, not the node's).
  - **Item 3, an item's bytes within a call (built 2026-11-19, `loop` only; `backend`).** The call keeps the JSON of
    the request's items (`itemWire`, `loop/wire.go`): the digest (`digestWith`) and the exchange record
    (`requestViewOf`) marshal each item once; the exchange record takes the bytes only for the very slice the digest
    was made from, so a fold's request or a renamed copy is marshalled by itself. Nothing carries to the next call.
    Two other halves of item 3 were tried and dropped. (a) Not putting the context cache when it already says what
    the activation would put: in a steady session every activation is a new epoch and the epoch before it holds the
    last turn's items, so every snapshot is one epoch longer than the one read and is put; the skip saved nothing
    (its put count was unchanged). The cache's write is K-75. (b) Reusing an item's bytes across the calls of a turn,
    by position while `reflect.DeepEqual` said the item was unchanged: it saved 83,720 bytes a turn more (1.3% of a
    turn), but its copy of the items is shallow, so a change made in place to a nested field (a part's text, an
    `Extra` entry, a field of the meta through its pointer) would have been served stale bytes; a test showed it. A
    search of `loop/`, `model/` and the item's `domain` code found no such write (every write to a nested field is to
    a fresh copy or to a response's own items before they are journaled: `journal.go:54`, `strategy.go:215`,
    `window.go:439`, `modelnames.go:78`, `wirename.go:122`), but a deep copy costs about what it saves, and a digest
    that is wrong when a later change writes in place is not worth 1.3%.
  - **Figures, item 3** (the probe: memory store, tool-call turn, fold answered, no ledger wait, one worker, 1,000
    turns, one run a side, `origin/main` then this branch): 6,564,664 then 6,230,368 bytes a turn (40,399 then 39,111
    allocs; 5.1% fewer); turns 1 to 10 3,534,691 then 3,417,200 bytes, turns 991 to 1000 7,717,140 then 7,338,512
    (growth 4.18 MB then 3.92 MB). With the cross-call reuse of (b) the same probe read 6,146,648 bytes a turn and
    38,480 allocs. From the heap profiles of the first run (`alloc_space`, whole run): `requestView` 577 MB and
    `digestOf` 341 MB (918 MB) became, with the cross-call reuse, `requestViewOf` 247 MB and `itemWire.marshal` 247
    MB; `writeContextCache` is 818 MB and `readContextCache` 449 MB on both. Marshalling an item
    (`BenchmarkItemMarshal`): 1.7 microseconds and 2.5 KB for a short text, 1.3 and 2.0 for a tool call, 12.9 and
    23.6 for a long tool result; the equality check of (b) was 0.5 to 0.57 microseconds and no allocation.
- **K-76, P2, customer impact, opened and closed 2026-11-19 (K-75's walk; `backend`; the coordinator's order during the
  store freeze).** **`actor_ledger_page` re-reads a materialized join per returned row when the planner believes the
  actor is small.**
  - **Found (RAN, the K-75 walk probe).** The page joined the actor's ledger rows to `turn_step_read`, the outbox, the
    events and the messages, then ordered and limited. With no statistics, or statistics the actor post-dates, the
    planner believed 24 to 34 rows and made a nested loop over a `Materialize` of each join, rescanned for every row
    returned: about 1.03 million join-filter rows for a page of 200 at 8,184 rows (110 to 430 ms), and on a mature
    database where one long actor post-dates the statistics, 1.43 s at 8,000 rows and 18.9 s at 30,000, on every
    turn of that actor (the history walk reads one backward page from the head). After an `ANALYZE` that saw the
    actor it was an index scan of `actor_ledger_pkey`, 1.7 to 2 ms. K-72's `EXECUTE` did not cure it.
  - **The cure.** The page is a `MATERIALIZED` expression over `actor_ledger` alone (`agent_id = p_agent`, the bound,
    `ORDER BY idx`, `LIMIT` the page, the session check beside), and the joins run over its rows only, ordered as
    before; the same shape for the backward page from the head, from a bound and the forward page. Two additions the
    matrix required: `SET enable_bitmapscan = off` on the function (with no statistics the page itself was a bitmap scan
    of the whole actor sorted top-N: 1,000 rows for 200, as `_stream_prev_search`'s and the pump's page, K-26 and K-27),
    and the outbox's join a lateral probe with `OFFSET 0` (`outbox_read` is a view over three joins; on a plan kept
    young it was materialized and rescanned per row: 400,320 rows removed by join filters at 10,000). The function's
    signature, columns, order and the meaning of a limit of 0 are as they were; `CREATE OR REPLACE`, no other procedure.
    SQLite and memory are not changed: their walks are flat on the same ledgers (SQLite 3.3 to 3.7 ms at 1,000 turns,
    memory 0.4 to 1.0 ms, K-75).
  - **Tests.** `TestAnActorLedgerPageIsReadFirstOnEveryStatisticsState`: four page shapes (back from the head, back
    from a bound, forward from the start and from the middle) on four statistics states (none; young, kept on a held
    connection, then grown; analyzed; mature: 500 sessions analyzed, then one actor the statistics never saw), at 1,000
    rows in the ordinary step and 10,000 and 30,000 in full mode (`scripts/plan-survey.sh 60m ledger`: 700 s on this machine, the plain call 282 s), a fresh
    connection's first call and the generic plan, and the kept plan: the ledger read at most the page and 15 rows,
    each joined relation at most a probe a page row a slot (or its table once), no join filter that passes a table for
    every row of the page; and the new text's rows equal the old text's (kept in the test as a reference) for every
    shape, bounds at the head, the middle and the start, a page and the unlimited read (1,000 rows; 10,000 in full
    mode), and an actor under another session. RAN: on the old text 42 of the 48 cells were red (no statistics,
    young and mature: all 12 each; analyzed: the generic plan at 1,000, 10,000 and 30,000 from the head, and 1,000
    for each shape); on the new text none. Seeded through the store's commit path (a claim and a commit a turn).
    The survey (`ARBOR_PLAN_SURVEY=full`): 45 red cells on `main`, 43 now; `#62d987` and `#940949` left
    `youngPlanRed`, no green cell turned red. The 1,000-row cells alone take 9.7 s without `-race`.
  - **Figures (RAN, the K-75 scale probe, one actor of one step a turn, five ledger rows a turn, 200-row page from the
    head, autovacuum off; ms, held = a connection whose plan was made at 100 rows):**

    | ledger rows | main: held / fresh call 1 / fresh generic | branch: held / fresh call 1 / fresh generic |
    |---|---|---|
    | no statistics, 1,005 | 3.30 / 20.4 / 3.19 | 0.88 / 3.71 / 0.83 |
    | no statistics, 10,005 | 27.8 / 728 / 26.3 | 0.95 / 3.79 / 0.98 |
    | no statistics, 30,005 | 84.1 / 6,328 / 80.1 | 0.98 / 3.89 / 0.93 |
    | mature, 1,005 | 3.17 / 18.8 / 3.21 | 0.96 / 5.49 / 1.03 |
    | mature, 10,005 | 27.6 / 1,272 / 25.5 | 1.00 / 4.08 / 0.90 |
    | mature, 30,005 | 82.0 / 11,168 / 80.4 | 0.99 / 4.16 / 0.90 |

    After an `ANALYZE` at 30,000 rows the page is 1.4 to 1.7 ms on `main` and 2.1 to 2.3 ms on the branch (no
    statistics database; 1.0 to 1.5 ms on the mature one): the analyzed plan costs the branch about 0.6 ms more than
    the old index scan there (one run each; not repeated).
  - **A turn (RAN, `measure_k70_72_turns_test.go`, a node on Postgres, 10 sessions of 10 turns, three runs a side,
    alternated):** one page call a turn on both sides. The page's time a turn: `main` 1,009, 930, 932 us; branch 893,
    890, 902 us. `commit_step`: median `main` 1.80, 1.85, 1.90 ms, branch 1.89, 1.73, 1.81 ms; p99 `main` 8.90, 8.84,
    9.78 ms, branch 8.69, 9.02, 9.08 ms. The commit band did not move.
  - **Not measured:** a real turn at 10,000 rows or more on the branch (the figures above are the page's own call);
    the walk on the load harness at 1,000 real turns after the change; autovacuum on.
  - **Criterion 3.** A store change: the count restarts at this pull request's merge (the coordinator, 2026-11-19).
- **K-57, P1, customer impact (2026-11-16, found by the load test on a runner; built the same day; closed with
  pull request 368).** **A work watch dropped every notice that found its 256-notice buffer full**, on all
  three stores, silently: a runner lost 72 and then 251 of 4,200 on one node at 200 sessions. A dropped notice
  to an actor idle on a node left its message unanswered for the rest of its idle hold (W1: up to five minutes
  and a second at the defaults). The cure: the watch's buffer is a set, `domain.NoticeMailbox`, that never
  blocks and never drops; a notice for an actor and node hint that already has one waiting is merged into it
  and counted, a notice put after its key was handed over is a new one (a message committed after the inbox
  was read always raises its own), and what waits is bounded by the live actors times the hints, not by a
  constant. The merged count rides on the notice handed over (`WorkNotice.Merged`, counted once) and the node
  adds it to `arbor.runtime.notices` as the outcome `merged`: what a store raised is what the node took plus
  what the watch merged, asserted by the contract cases on the three stores and by the load test on every node
  of every run. Each watch has one goroutine, its pump, gone at the watch's end (tested for each end). A
  closing commit over 300 children (K-5 makes that burst ordinary) loses none. The memory store keeps
  `DropWorkNotices` and `DropWatches` as faults a test arms; the evict watch keeps its buffer (a late evict is
  bounded by the renewal, 10 s at the defaults, and safe by the epoch fence). `InsertMessage` and a commit with
  one send did not move on any store. Its proof on a runner is the load test's own assertion at 4 connections
  a node, where node-one took 3,949 of 4,200. What it left: K-59 (an idle resident reading its inbox each
  poll) and K-64.
- **K-64, P1, customer impact (2026-11-16, read for K-57; the coordinator's class; built right after K-56's
  cure is up).** **A Postgres LISTEN connection that goes half-open is not noticed for about 150 s.** A
  Postgres failover, or a host that vanishes, sends no FIN: the node's pool reconnects in seconds and commits
  flow again, while each listener stays deaf until the kernel's keepalive fails its read. Read in pgx as the
  module pins it: the listeners are made by `pgx.ConnectConfig` on pgconn's default dialer, a plain
  `net.Dialer` ("rely on GOLANG KeepAlive settings"), so Go's defaults apply (15 s idle, 15 s between probes,
  9 probes: about 150 s, by that arithmetic and not measured), and `WaitForNotification` reads with no
  deadline. Nothing pings these connections. The node holds three, made the same way:
  the work watch (`agent_work`): every notice in that time is lost with no `watch_lost` event, so an actor
  idle on the node answers its message only at the end of its idle hold; the evict watch (`agent_evict`): an
  evicted resident keeps running a turn its commit is fenced from, until its next renewal (10 s at the
  defaults): wasted work, nothing lost; the secret plane's watch (`arbor_secret`): a secret that was rotated or
  erased is still served by this node from its cache after the erase, for the cache's lifetime (30 s at the
  default, `secrets.DefaultCacheTTL`; the entry is read again then whatever the watch does, so the deafness
  adds nothing past it). A connection the server closes or resets is seen at once, and after a lost watch the
  node reopens the LISTEN, then polls and wakes every resident, so nothing raised while it was down is missed.
  The cure, S: a ping from each watch's loop each poll interval with a deadline, a failure taking the existing
  lost-watch road, driven by the injected timer; a keepalive on the dialer beside it as a second line only;
  tested with a connection that goes silent behind a proxy in process.

  **Built 2026-11-16.** `domain.ListenerPing` is the loop the three listeners share: it waits for a
  notification on a context a tick ends, and at the tick pings the same connection under a deadline; a ping
  that fails or is late ends the watch as a lost connection does (its channel closes while the caller's context
  is live, so the node's lost-watch road reopens it). Read in pgx v5.11.0: a context's end during
  `WaitForNotification` sets a deadline on the connection and sends no cancel request (the default
  `DeadlineContextWatcherHandler`), and a timeout leaves the connection usable (`peekMessage` closes it only on
  another error), so the tick costs one empty round trip and no reconnect. The defaults: a tick every second
  (the node's default poll interval) and a 5 s deadline, so a half-open watch is noticed in about 6 s, not
  about 150 s (arithmetic, not measured); no keepalive was added to the dialer. The triggers are handed in
  (`WithListenerPing` on the coordination store and on the secret store), and the tests fire them. Tests: a
  connection that goes silent behind a proxy in process ends the work, evict and secret watches at the ping
  and a watch that hears survives the ticks (`store/postgres/listener_ping_test.go`,
  `secrets/store/postgres/store_test.go`); the memory store's fault of a silent watch (`SilenceWatches`,
  ended by `PingWatches`) and its contract scenario (`ASilentWatchIsEndedByThePing`); a node that sees its
  silent watches lost at the ping, reopens them and is woken by a notice after
  (`TestSilentWatchIsLostAtThePingAndReopened`).
- **K-58, P2, closed 2026-11-16 (pull request 360; with K-56; the coordinator's class; `cli` builds it after its histogram of the
  ephemeral store's calls, a plan to the coordinator first).** **Nothing measures the time from a message's
  commit to the start of the turn that takes it** (the node's metrics are the turn, the step, the commit and
  the model call; the wake path's visibility is events, not durations). It is the one figure an operator would
  have seen K-57 with, and the one a customer feels; K-56's wait sits in that stretch. `cli`'s pull request
  360 is its build, merged: `arbor.runtime.wake.duration_seconds` by `turn.via` (notice, poll,
  resident_asking, resident_woken; `runtime/wake.go`), from the later of the earliest due instant of the
  messages the turn's first step consumes and the end of the actor's previous turn, to the turn's start. A
  message posted or sent now is due at the instant it was written, so for it the wait is from its write to the
  turn (the commit's own time included); a timer's is from its due instant. Not recorded: a resumed turn, a
  session whose clock was advanced. A metric on existing facets, no store call; a node's reflection omits it.
- (closed 2026-11-20 by the stale pass: pull request 374, the harness's miniredis, not the node) **K-68, P2 until read (2026-11-16; found by K-56's measurements; nothing built or read now).** **One node on
  Postgres at 200 sessions turns over about 33 turns a second, and its third run fails with connection resets.**
  The load test's `postgres` configuration (`tests/load/load_test.go`): one node in the test's process on the
  embedded Postgres, miniredis in the same process as the stream store, the memory store for artifacts; run
  with `LOAD_PG_POOL=32`, the model at once, three runs, on a development machine. Before K-56's change: a
  driver's turn of 5,953 ms at the mean, 34 / 33 / 33 turns a second, the third run failed with connection
  resets. After: 6,109 ms, 34 / 34 / 21, 50 "connection reset by peer" errors in the third run. In the same
  session two nodes on that Postgres with Valkey as the stream store turned over 1,039 to 1,123 turns a second,
  and SQLite 305 to 314. It is unexplained: whether the cause is the harness (miniredis, one process) or the
  node is not known, and no cause is offered. If it is the node it is customer impact, and it is the first
  thing taken when the ramp-down ends.

  **Read 2026-11-16, closed: the harness, not the node.** A configuration `postgres-valkey` (one node, the same
  embedded Postgres, ONE real Valkey 7.2.15 as the stream store, the node's client built by `arbor.OpenStores`)
  separates miniredis from the node's use of Postgres. 200 sessions at once, `LOAD_PG_POOL=32`, one run each,
  the development machine at a load average of 3 to 5:

  | configuration | turns/s | driver's turn, mean ms | node's turn, mean ms | message committed to first commit, ms | pool's wait a turn, ms | empty acquires | errors |
  |---|---|---|---|---|---|---|---|
  | postgres (miniredis) | 33 | 6,035 | 5,984 | 5,383 | 46.7 | 36,927 of 64,720 | 0 |
  | postgres-valkey | 1,086 | 179 | 12.1 | 173 | 2.4 | 5,706 of 76,828 | 0 |
  | postgres-valkey, again | 1,093 | 178 | 12.0 | 172 | 2.6 | 5,765 of 76,957 | 0 |
  | two-nodes (miniredis) | 132 | 1,375 | 1,366 | 1,225 | 7.0 (both nodes) | 11,064 of 80,887 | 0 |

  The stream store is the only difference between the first two rows. The commits took 24 ms a turn with
  miniredis, so Postgres was not slow; the pool's waits rose because turns were held longer. How miniredis
  costs this (the harness's note: its blocking XREAD rechecks every blocked reader on each write) was not
  profiled. The connection resets of the first measurement did not recur and are not explained. The `postgres`
  and `two-nodes` configurations stay as they are, and their figures at 200 sessions say nothing of the node.
- (closed 2026-11-20 by the stale pass: pull request 473) **K-72, P2, class proposed (2026-11-17, out of K-23 by the coordinator's ruling; `backend`; open).**
  **`actor_ledger_page`'s plans kept young.** Two cells, "analyzed young" `#62d987` and `#940949`, red held. The
  function attribute clears them, and a forward page of 500 rows was 11.8 to 12.1 ms faster with it, but with no
  statistics a custom plan of the page believes 4 rows and reads the whole ledger for a page of ten (2,000 rows of
  `actor_ledger`, 800,000 removed by join filters, 189 ms): `TestAPageOfALongActorLedgerReadsThePageNotTheLedger`,
  "forward from the start", which exists to stop that plan and stands. Its cure keeps that test green.
  Tried 2026-11-18 and not kept (the procedure is as it was):
  - The backward pages, from the head and from a bound, by `EXECUTE` of a constant text. `#62d987` went green, and a
    backward page of 500 rows was 11.4 to 12.0 ms faster (14.3 to 3.0 ms). But every turn of one message and one
    reply reads three backward pages from the head (page 200), and planning each call cost +0.46 ms: +1.4 ms a turn
    (1.8 to 3.2 ms), about three times the run-to-run spread of a turn's `commit_step` time (about 6.1 ms a turn),
    so past the commit band (the coordinator, 2026-11-18). The 12 ms a 500-row page would gain on a long ledger is
    the reason to come back, with a cure that costs a short ledger's page nothing.
  - The forward page by `EXECUTE`: `TestAPageOfALongActorLedgerReadsThePageNotTheLedger` fails (2,000 rows read for
    a page of ten). Its two rewrites: the page in a limited subquery got the same plan (a bitmap scan and a sort);
    a recursive walk of the index made its joins' plans read whole tables
    (`TestActorLedgerReadProbesTheActorsOwnRows`, 6,006 rows of `ledger_event`).
  - **Closed 2026-11-19 by K-76**: the page read first, by the actor's key, and the joins over those rows. Both cells
    are green; `TestAPageOfALongActorLedgerReadsThePageNotTheLedger` and the 1,000-row plan test stand, green. The
    cost the `EXECUTE` had (+1.4 ms a turn) is not there: a turn's page read is 0.89 ms against 0.93 ms.
- (closed 2026-11-20 by the coordinator: measured, neither design is worth building on its figures; the history walk's growth it found is K-76's, cured on `main` by pull request 473) **K-75, P2, not built (2026-11-19; K-74's item 3; `backend`).** **The context cache's write grows with the
  session.** `loadHistory` puts the whole `ContextSnapshot` (the items since the newest summary, their epochs, the
  recall table, the tool set, the failed fold) on every activation that finds a complete epoch, and in a steady
  session that is every turn: the snapshot is one epoch longer than the one it read. In the K-74 probe (memory
  store, tool-call turn, 1,000 turns) `writeContextCache` is 818 MB of the run's 6.4 GB, about 0.8 MB a turn at that
  length, and `readContextCache` (the decode) 449 MB, about 0.45 MB a turn; both grow with the history. A put that
  is skipped when the cache already says what it would put saves nothing here (K-74's item 3, tried and dropped).
  - **Two designs, neither built.** (1) Put every few epochs: an activation writes the snapshot only when the cached
    one is some epochs behind, and the reader walks the gap from the journal (the walk already starts at
    `ThroughEpoch+1`); the write falls by the factor, the read-and-walk rises by up to that many epochs. (2) Splice:
    the activation has the cached bytes it just read, so build the new snapshot's JSON from them and the newly walked
    items' marshalled bytes rather than marshalling every item again; the put's size is the same, its marshalling
    and allocation fall. Neither needs a store method (the cache is `Get` and `Set`).
  - **Before either is picked up**, each is to be measured on SQLite and Postgres, where the walk of an epoch is a
    ledger read and not a map lookup, and the put is a row. The memory store's figures above are not enough.
  **Measured 2026-11-19** (a prototype and probe on the branch `k75-measure`, never to be merged; the K-74 probe's
  tool-call turn, one worker, 1,000 turns, three runs a design a store). The cache is the node's ephemeral store
  (`loop.Config.ContextCache`): in memory on the memory and SQLite configurations, Redis in a fleet (miniredis stood
  in; no real Valkey measured), never the coordination store, so SQLite against Postgres moves only the walk. A turn's
  whole-run time, the median of three:

  | store | main | a put every 4 epochs | every 16 | splice |
  |---|---|---|---|---|
  | memory | 4.10 ms | 4.23 | 5.13 | 4.00 |
  | SQLite | 10.65 ms | 10.81 | 11.57 | 10.41 |
  | Postgres (memory ephemeral) | 54.76 ms | 54.02 | 54.42 | 54.17 |
  | Postgres (miniredis) | 54.52 ms | 55.31 | 55.73 | 54.71 |

  At 1,000 turns the write is a marshal of about 0.4 ms (118 KB) and a `Set` of 6 to 11 µs in memory (151 µs on
  miniredis): 8% of a memory-store turn, 3% of SQLite's, 0.3% of Postgres's. The read (`Get` and the decode, about
  0.83 ms and 0.45 MB a turn on every store) costs about twice the write, and neither design lowers it (splice raises
  it about 0.15 ms). The splice's bytes matched a fresh marshal on all 1,000 puts a store (a compaction among them not
  checked). Risks for a reader, READ: a put every k epochs leaves a reader (another node, a resume) to walk up to k
  epochs, the cover rule over a fold or a failed fold inside the gap tested today for a gap of one only; a splice keeps
  an older encoder's bytes for the life of the entry. **Not built**: neither is worth it on these figures; if one is
  wanted, the splice, with a byte-identity test against a fresh marshal and a compaction case; a put every k epochs
  only if a real Valkey shows the 118 KB put is the cost. Two things larger than either: the read (a per-node memo of
  the decoded snapshot by session, agent and `ThroughEpoch` would remove it; not measured), and **the history walk on
  Postgres**: one epoch's walk 1.19 ms at turns 1 to 10 and 118.5 ms at turns 991 to 1,000, the turn 14.98 to 133.8
  ms, against 0.4 to 1.0 ms (memory) and 3.3 to 3.7 ms (SQLite) at the same length. INFERRED: K-72's backward page from
  the head (`#62d987`) planned on a young table and kept by the connection, reading the ledger whole; taken to the
  coordinator as possible customer impact, to be diagnosed before anything is built.
  **Closed 2026-11-20.** The history walk's growth on Postgres (1.19 ms an epoch at turns 1 to 10, 118.5 ms at 991 to 1,000) was the backward ledger page with no statistics, K-76, cured on `main` by pull request 473 (the page read first) in every statistics state; no row of its own.

## Found by the first honest shuffled nightly (2026-11-13)

- (closed 2026-11-20 with pull request 520: the reflect loop's timer became the harness's on 2026-11-16 (`8ee9ae4a`, `Node.ReflectNow`), which cured the pinned-definition test's `ListTunables` read; now the runtime's whole timer source is injectable from the root (`arbor.WithRuntimeTimers`, `runtime.Deps.Timers`) and an arbortest node arms every loop of its own on fake timers over its clock under `arbortest.WithFakeRuntimeTimers` (`Node.RuntimeTimers`: advance the clock, then `Fire`); opt-in, not the default, since the tests that wait for the poll or the sweeper wait for them in real time as a served node does, and a test moves to it when it needs nothing of the node to run on the wall's time (`docs/flakes.md`, "a real timer beside an injected clock"); `TestFakeRuntimeTimersHoldTheNodesLoopsToTheTest`, red without the root's wiring) **P2 hygiene.** **A test node's timers are the wall's, though its clock is injected.**
  `arbortest.New` injects a memory clock, but the root never hands the runtime a timer source, so
  the node takes `runtime.RealTimers()` (`runtime/node.go`, `New`) and every loop of its own fires in
  real time: the claim poll (`PollInterval`, 1s; `runtime/dispatcher.go`), the lease renewal
  (`LeaseTTL / 3`, 10s; `runtime/leases.go`), the sweeper and the pump's re-pump (`SweepInterval`,
  10s; `runtime/pump.go`), the reflect loop (`ReflectInterval`, 2s: the fleet's tunables read from the
  catalog, the metrics sampled, the stores probed, the reflection written; `runtime/reflect.go`), the
  turn watchdog (stall and budget; `runtime/watchdog.go`), a resident's linger and hold before it
  hibernates (`runtime/turn.go`), the node's cancellable timers (`Node.timer`), the reopen backoff of
  a lost store watch (`runtime/watch.go`). The loop's and the model
  gateway's waits (a tool's wait, a tool retry's deadline and backoff, the LLM's retry) are
  `SystemTimers{}` in `behavior.go`, also real. `arbortest.WithFakeTimers` overrides only the root's
  own waits (`arbor.WithTimers`: the fleet key's retry, the secret chain's watch); none of the above
  is overridden, and no option sets `ReflectInterval`. So any test asserting that nothing reached a
  store is exposed once it runs past two seconds, as the pinned-definition test was (it read
  `ListTunables` on 18 October and 10, 11 and 13 November, each run 2.13 to 2.77s). Wanted: the
  runtime's timer source injectable from the root and set by arbortest (or the reflect interval at
  least), so a test drives these loops by the clock it already holds.
  **The stale pass (2026-11-20).** The reflect loop's timer is injected (`WithReflectTimers`); the poll, lease, sweeper, watchdog and linger loops still fall back to `RealTimers()`, and the loop's and the gateway's timers are real.
The nightly Stress workflow runs `go test -race -shuffle=on -count=3`; its failures were hidden for
five weeks, and the logs of its forty runs (`~/.arbor/devops/stress-logs/`) were read on 2026-11-13.
Two tests were fixed that day (`TestTheEngineRunsOnThePinnedDefinitionAndCodeByDigest`, whose node
now runs static tunables, and `TestAReplayCountsInNoStatsOnANode`, which now waits until the node has
counted every ended turn before it reads the stats); none of the others reproduced under its seed on
this machine.

- **P2 hygiene, M, `backend`, built 2026-11-16 (shape (a)).** **The reflect loop's timer is the harness's on a test
  node.** `runtime.Deps.ReflectTimers` (nil, as on every real node: the loop arms on `Deps.Timers` as before; `loopTimer`
  picks it for the reflect loop alone), `arbor.WithReflectTimers`, and `arbortest` hands every node a source that never
  fires from the wall (`arbortest/reflect.go`); `Node.ReflectNow()` delivers the tick over an unbuffered channel and
  returns when the runtime has told the source the pass is done (`runtime.ReflectObserver`: a `ReflectTimers` source that
  implements it is told once at the end of each pass's `writeReflection`, the start's included, whether the write was made,
  refused or skipped; a failed write returns like any other), `ReflectArms` and `ReflectPasses` say what armed and finished,
  `WithRealReflectTick` opts a test back onto
  the real tick (none needed it). Tests moved to the explicit call: `TestTheLiveExchangesKnobSwitchesEverySink` and
  `TestTheClosingCallOfATypedTurnIsHeldToTheSchema` (a set tunable read), `TestWebFixtures` (`awaitReflection`), the
  hand-made `reflectNow` helper of `stats_model_test.go` and `console_session_test.go` (replaced by the method),
  `TestTheNodesViewCarriesTheProcessSeries`, `TestTheNodesViewCarriesTheResidentMemory`,
  `TestTheEnvNodesViewThroughANode`, the two views/nodes reads of `typecheck_node_test.go`. Left on the real tick:
  `knobs_live_test.go` (builds with `arbor.New`, no harness: it is the real node's path). Still real on a test node: the
  dispatch poll, the lease renewal, the sweeper and pump, the watchdog, lingers and the loops' tool and model waits;
  they decide when work happens, not what a sample or a reflection says, and a fake source for them would stop every
  test's dispatch; the broader row above stays open for them. The row's original reading follows. **The reflect loop's timer is real in
  the test harness, a class of flake**, and the part of the row above that has shown itself. A node's reflect loop
  (`runtime/node.go:497-498`, `loopTimer(loopReflect, ReflectInterval)`, re-armed at `runtime/reflect.go:120`;
  default 2 s, `node.go:129`) arms on `runtime.Deps.Timers`, which the root never sets (the `runtime.New` call,
  `app.go:961`), so it is `RealTimers()` (`node.go:422-423`) on every node arbortest builds, though the clock is
  injected; `arbor.WithTimers` (`options.go:82-88`) covers only the root's own waits (`app.go:315`, `444-446`). Each
  pass samples the metrics, reads the tunables, probes the stores and writes the reflection, so a test that runs past
  two seconds of wall time and asserts on any of those sees a different answer than a faster run. Two sightings,
  cured one test at a time: `TestTheConsoleViewsThroughANode` (the `unpriced` warning, `docs/flakes.md`, 2026-11-14,
  cause not read there; pull request 333 per the brief, not checked against the log) and
  `TestTheEngineRunsOnThePinnedDefinitionAndCodeByDigest`, which has no `docs/flakes.md` entry: it is named in the
  row above and in the 13 November stress section (its reads of `ListTunables` on runs of 2.13 to 2.77 s), the same
  cause (the reflect loop's tunables read), cured by static tunables. The cure is Medium, in one of two shapes. (a) A
  timer source for the reflect loop alone: one optional field on `runtime.Deps` (the loops share one `TimerSource`,
  and fake timers for all of them would stop every test's dispatch poll, lease renewal and sweeper), a root option,
  arbortest setting it, and an explicit "reflect now" for the tests that need the reflection. (b) arbortest turning
  the loop off (`ReflectInterval` 0) with the same explicit call. Either changes how tests that relied on the real
  tick get their reflection: counted by grep, 14 tests in 8 root-package files on arbortest nodes read the nodes
  view, the tunables, the fleet hash or sampled metrics (`console_app_views_test.go` 2, `console_fixes_test.go` 3,
  `telemetry_read_test.go` 2, `typecheck_node_test.go` 3, `web_fixtures_test.go`, `stats_model_test.go`,
  `pinned_definition_test.go`, `tunables_test.go` 1 each), and three files under `tests/` (`chaos`, `faults`) read the
  fleet hash or the tunables; the runtime package's own tests already drive their reflect loop on fake timers. (a)
  touches the runtime's Deps; (b) does not.
- (closed 2026-11-21 by the coordinator: not seen since; runs that ran it, all `ok`, no `--- FAIL:` naming it (read whole by `devops`, 2026-11-21): the full CI runs 44212248344, 44565020181, 44587258125, 44687478185, 44792356313, 44875310311; scheduled CI 44212643330, 44340149954, 44429842232, 44559972562; the shuffled stress nightlies 43414296553, 43585827088, 43706916460 (13 to 15 November). There was no CI nightly before 18 November, and stress skipped these packages from 16 November.) **P2 hygiene (load).** **`TestScenariosOnSQLite` timed out in three subtests**: `OutboxRebuild`,
  `SeedDebounce` and `SeedCoding`, each a 20-second `WaitLedger` timeout, on 10 and 11 November in
  both the unit and the integration suites, on nights the shuffled suites ran on the host beside the
  stress jobs. No order pattern (a different subtest each night), and seed 1794395260504473002 passed
  three times on 2026-11-13. The nightly of 13 November, with the suites run one at a time and the
  host's memory fixed, is the retest.
  **The stale pass (2026-11-20).** `docs/flakes.md` records the harness's fix of 2026-11-12 for OutboxRebuild and SeedCoding; SeedDebounce is not named there. Closeable once the nightlies since are read green.
- (closed 2026-11-21 by the coordinator: not seen since; runs that ran it, all `ok`, no `--- FAIL:` naming it (read whole by `devops`, 2026-11-21): the full CI runs 44212248344, 44565020181, 44587258125, 44687478185, 44792356313, 44875310311; scheduled CI 44212643330, 44340149954, 44429842232, 44559972562; the shuffled stress nightlies 43414296553, 43585827088, 43706916460 (13 to 15 November). There was no CI nightly before 18 November, and stress skipped these packages from 16 November.) **P2 hygiene.** **`TestLoadOnTheMemoryStores` saw one frame short** (9 November, run 42610896185,
  job 129138736939, the integration suite, seed 1794235904182822491): all nine replies arrived
  (`drive  9 posts 35.3/s, 9 replies 35.3/s, 0 timeouts`) but the soak follower (`cli/soak`) printed
  `follow 2 frames, lag p50 0.67, p95 0.82, p99 0.82, max 0.82 ms (mean 0.74, n 2)` and the test's
  "the follower saw its session's three replies" read 2. The seed passed three times on 2026-11-13.
  If it is not load, it is a follower that misses a final frame; if the nightly shows it again it
  goes to `backend` with the trace.

## Found by the reading of the tests that skip (2026-11-14)

- **P1 hygiene, done 2026-11-14.** **A confinement test skipped in silence on a runner that could
  not sandbox.** CI's `must-sandbox` step proved a runner had bubblewrap, and every confinement
  test was still free to skip where its sandbox was not detected (a per-strategy loop by omission).
  One helper owns the decision now, `module/coding/sandboxtest` (`Decide`, pure, and `Need` and
  `Available` over a `testing.TB`): `ARBOR_REQUIRE_SANDBOX` unset skips as before; set to a strategy
  (CI: `bubblewrap`), a test that would skip for that strategy fails, naming the variable and what
  the probe answered; another strategy still skips; a value naming no probed strategy (a list
  among them) fails every test that consults it. `module/coding`'s `strategies()` and the push
  guard's bubblewrap test, the root's `TestTheNodeReportsItsSandboxes` and the CLI's
  `TestRunSetsTheLocalWorkspace` go through it: six tests fail on a Mac with the variable set to
  `bubblewrap`.
- (closed 2026-11-20 by the stale pass: the CI side built by `fe011309`, the `must-tools` step on every job that runs Go tests) **P2 hygiene, built 2026-11-14 (the CI side open).** **Eleven other skips of something CI has, or
  is supposed to have, would be silent** (git above all, 73 tests and subtests of `module/coding`
  alone; python3 for the coding scenario's dev server; tsc, node and bash; and
  `TestDeclarationsTypecheck`, which skips on every CI run today: `tsgen_test.go:81: SDK declarations
  not built (make sdk-types)`). One helper owns them now, `tooltest` (`Decide`, pure; `Need`, `Has`,
  `Path`, `At`, `HasAt` over a `testing.TB`): `ARBOR_REQUIRE_TOOLS` unset skips as before; a list of
  names (`git,tsc,node,bash,python3,sdk-types`; the known names are `tooltest.Names()` and
  `tooltest/names.txt`, held equal by a test) turns a named tool's absence into a failure saying
  what its probe answered (an executable is run for its version, found as its test finds it); a
  name the helper does not know fails every test that consults it. Every site of the document's
  category (a) goes through it, the two silent `return`s among them (the scenario's python3, the
  SDK half of `TestGenerate`), now a visible skip or a failure. `ARBOR_REQUIRE_SANDBOX` takes a list
  the same way (a nightly run on a Mac will set `seatbelt`). Open, the workflow's: the `must-tools`
  step that proves each tool and exports the variable from `tooltest/names.txt`, and a step that
  builds the SDK's declarations (`make sdk-types`) before the Go jobs' tests, so `sdk-types` can be
  declared. The list, with the platform and opt-in skips beside it, is
  `docs/2026-11-14-report-test-skips.md`.

## Found by the retry of a client's write (2026-11-16)

- **K-62, P1, customer impact, closed 2026-11-16 (the keyed-posts change).** **A client's write whose first attempt
  applied and whose reply was lost was applied twice when it was retried.** Four cases, one defect (a write with no key
  cannot be told from a new one): (1) a plain post of a message (`POST …/agents/{agent}/messages`,
  `…/roots/{name}/messages`) minted a fresh message id on every request (`usecase.PostMessage` took
  `PostMessageCmd.MessageID` only from the node's own machinery, the schedules), so a retry stored a second message
  and woke a second turn; (2) a post to a partition did the same, and under mode `many` (the default) also opened a
  second session; (3) an open with no `external_id` opened a second session; (4) the shipped client marked a send whose
  reply was lost `retryable: true` and sent no key, so the obvious caller's loop, `while (err.retryable) send again`,
  made the second message itself. The A2A edge keyed the context's open and the task's instance by the client's
  `messageId` but posted without a key, so a retried `message/send` stored the message again (the behavior dropped it
  after a turn had run). What a client saw: a 5xx or a dropped connection for a message that had landed; on the
  repeat, a 202 for a second message. The stores were not the cause: every store's `InsertMessage` is idempotent on
  (session, message id) and answers the stored seq, consumed or not (the held call's answer already relies on it).
  **The cure** (no store change): an `Idempotency-Key` header on every route that posts a message or a client
  event, posts to a partition or opens a session, checked by one function (`domain.CheckIdempotencyKey`, which the
  artifacts and memory routes call too); the message's id derived from the caller of record, the target and the key
  (`usecase.KeyedMessageID`); the repeat told from a first insert by the ledger's head read before the insert and
  the stored message read back, the same body answering the first attempt's `message_id` and `seq` with
  `repeated: true` and nothing stored, woken or counted a second time, another body `conflict.idempotency_key`
  (409, not retryable); a partition post's open takes an external id derived from the key under the reserved prefix
  `key:` (a caller's own `external_id` with it is refused), so one key is one session and one message in every
  mode; an open under a key and no `external_id` takes the same; the A2A send keys its post by the client's
  `messageId`; `@arbor/client` 0.2.0 mints one key per call, repeats a write whose outcome is unknown (no answer, a
  timeout that is not the caller's abort, a 5xx) up to three attempts under the same key, and throws an error that
  is not `retryable` with `key` and `retry()` when it gives up; the CLI's `session open` and `session send` send a
  key, print it and take `--key`. Without a key a retried post that applied is a second message: the one case left.
  **The tests**: `TestAKeyedPostRepeatedAfterItsTurnInMemory|OnSQLite|OnPostgres` (the store gate, by message id and
  by key, after a turn consumed the first), `TestPostMessage_AKeyedPostRepeatedLandsOnce`,
  `TestPostMessage_AKeyIsTheCallersOwn` (a person, a service, a service acting for the person), `TestPostToPartition_AKeyedPostRepeatedInEveryMode`,
  `TestAPostWhoseReplyWasLostIsNotAppliedTwice` (the first post applied and answered 503; the repeat answered the first
  message; no second turn), `TestA2ARetriedSendStoresOneMessage`, `client/test/keyed.test.ts` and
  `TestSessionCommandsSendAnIdempotencyKey`. `TestACloseThatAppliedWithItsReplyLost` is the node's own commit with its
  reply lost, not a client's retry: these tests are the first to retry a client's write after a lost reply.
- **K-65, P1, customer impact, closed 2026-11-16 (the opener-only change).** **An open's external id was a credential
  nobody was told was one.** Found by reading, while K-62 was reviewed, the answer to "can one open reach another's
  session by a plain external id?" (moved here from K-63's row). `docs/model.md` called the external id "the caller's own idempotency key" and nothing more.
  The session token lives 24 hours and nothing refreshes it, so the plain external id is an anonymous caller's only way
  back after a day: a credential, and a developer will put a ticket number in it. `CreateSession.existing` answered any
  caller who gave an id by app, id and kind alone, and minted any anonymous caller the creator's session token; and the
  id was served to everyone who could read the session (the session read, the overview's head, a listing of a
  participant's own sessions, the ledger's session frame). **What was reachable before, exactly** (read in the code, run
  in the tests below on the old code): (1) anonymous to anonymous: the creator's seat, every action the app grants a
  creator (the minted token's subject `session:<id>` is the creator's participant and grant), by knowing or guessing the
  id; (2) anonymous to an identified creator's session: the session's id, its exposed roots by name and id and its
  instances, and a token carrying only what the app grants the anonymous audience; (3) identified to identified:
  disclosure of the session's id, roots and the whole participants list (subject, role, audience, name) to another
  identified caller, no token, and the app's open seat by `participants.join` made reachable by the leaked id (read, not
  run), when the role's join mode is self; the same answer also carried the session's external id, app, release,
  revision, ingress, partition and mode. **The cure, no store change:** (A) `existing` answers a session only to its
  opener, by one function, `domain.Session.OpenedBy`, which compares the caller with participant p1 as the open recorded
  it, through `domain.OpenerSeat`, the same derivation the open uses to write the creator: an anonymous caller matches a
  session whose creator is anonymous, an identified one the creator's subject; "service S acting for person P" is
  recorded as P (the record keeps the person, not the service), so S for P and P repeat each other's open and S for
  another person is another caller; a service's own open and a schedule's firing repeat as their own subject, the A2A
  open for its caller's subject; an operator (the scope that reads every session, `Caller.Kind`) and a service holding `sessions:read_all`
  (`Caller.ReadsEveryExternalID`: the one predicate, which `SeesExternalID` and so `existing` and every read ask) are
  answered as before and handed no token, while a service without that scope is another caller, and a call a service
  makes for a person is judged as the person (`domain.Delegated`); anyone else is `conflict.duplicate`, `ErrExternalIDTaken`, which names no session, root, token,
  participant or instance, and the store's own duplicate refusal (which names the session that holds the id) is replaced
  by it on the race path. (B) The external id is served only to its opener, operators and services holding the read-all scope (`Caller.SeesExternalID`:
  `ReadFilter.Session` for the session read, the overview's head and the participant's listing; `seenBy` for the
  ledger's session frame); a participant who is not the creator reads the session without the field. (C) An anonymous
  open's own `external_id` is at least 32 characters (`AnonymousExternalIDFloor`; `req.invalid.params`, field
  `external_id`, detail code `too_short`); an identified caller keeps any id; no window on the plain id; the floor is on
  what the caller gave, never on a derived id. (D) A caller's `external_id` starting `key:`, `a2a:` or `schedule:` is
  `req.invalid.params`, detail code `reserved`; the node's own opens pass theirs through `CreateSessionCmd.WithNodeExternalID`
  (a method that sets an unexported field, so no request body reaches it; the schedule's open is `scheduled`, which
  already skipped the check). **The tests:** `usecase/opener_test.go` (one per caller kind, the reads, the prefixes, the
  floor), `opener_http_test.go` (the open route and the session read on a node), `a2a_anonymous_test.go` (a second
  anonymous caller through the A2A route gets the same 403 as the first and nothing of the first's: its open does find the
  first's session, since both are anonymous, but the token is dropped and `OpenInstance` forbids, so no task, context,
  history, artifact or token; and another subject with the same `messageId` opens its own context),
  `TestFireSchedule_AFiringMadeAgainLandsOnce`. A service holding the read-all scope reads the id as an operator does (an app's own backend finds a customer's session by the app's key); the coordinator ruled it so after the first build hid it from services. What is left, not built: `conflict.duplicate` still tells any caller the app's role map admits at an open that an external id is taken (an identified caller's ids have no floor, so a short one can be probed for existence, nothing more); the cure would be uniqueness per opener, a store change. Also: K-66.
- (closed 2026-11-21, decided by the owner: "an A2A ingress always requires an identified caller with a bearer token; no anonymous A2A, and no in-protocol token convention"; the door's 401 is already the behaviour, so nothing to build) **K-66, P2, first part built 2026-11-16, the design question open (opened 2026-11-16, with K-65).** **An anonymous caller cannot use an a2a ingress today, and its attempt
  leaves an orphan session.** Found: the A2A edge keys the context's open and the task's instance by `keyOf(subject,
  messageId)`, and an anonymous caller's subject is the one string `anonymous`; the route admits anyone with the session
  scope on a public ingress; the open drops the session token (`rpcCall.open` returns the session id only), so the caller
  is resolved as `anonymous`, which matches no participant or grant, and `OpenInstance` refuses `auth.forbidden`; each
  attempt leaves the session it opened. The design document does not promise anonymous callers; it lists them as left out:
  "**Anonymous and public callers.** The card requires a bearer token. A public ingress (`Ingress.Public`) mints a session
  token at open today; an A2A client has no slot to receive it, so a public A2A root waits for a convention."
  (`docs/2026-11-07-design-a2a.md`). Two parts: (now, S, its own pull request right after K-65) an a2a ingress refuses an
  anonymous caller at the door, before any session is made, `auth.unauthenticated`, saying an a2a ingress needs an
  identified caller today; (later, not built, a design question) how an anonymous A2A caller is identified across requests
  (a context-bound token, or none ever).
  **First part built 2026-11-16.** `a2aRPC` (`httpapi/a2a_rpc.go`) refuses an anonymous identity first, before the body is
  read: `Identity.Refusal(false, …)`, so `auth.unauthenticated`, HTTP 401, the API's envelope (not a JSON-RPC error),
  reason "sign in: an a2a ingress needs an identified caller today". It is one place for every JSON-RPC method (send,
  streaming send, get, list, cancel, subscribe, the push configs); the card route is another and stays public. The card
  already advertised only a bearer scheme as required (`httpapi/a2a/card.go`), so it promised nothing the door refuses
  and did not change. No anonymous caller could complete an exchange before, so nothing that worked is refused. Tests:
  `a2a_anonymous_test.go` (`TestA2AAnAnonymousCallerIsRefusedAtTheDoor`: send, a second send with the same message id,
  streaming send, get and list refused 401, no session made, an identified caller's send opens its context and task, the
  card served to an anonymous caller). Open: the second part.
  **The stale pass (2026-11-20).** Part one is built (`httpapi/a2a_rpc.go` refuses an anonymous caller at the door); how an anonymous A2A caller is identified across requests is a design question still open.

## Found while writing the quality report's API entries (2026-11-13)

- (closed 2026-11-21 with pull requests 545 and 560: the client's ledger follow and its refused answers in 545; a denial's text says who denied in 560, `denied by the operator` only for a privileged answer, else `denied by the participant`, `TestADenialSaysWhoDenied`) **P3 gap.** **The ledger follow is not in `@arbor/client`** (READ-1's ledger half has no client
  API); the client's automatic answering of client tools drops a `conflict` refusal silently; a denial's text
  says "denied by the operator" when a participant denied (`loop/held.go`, `backend`'s). An approval's timeout
  set per tool moved to `docs/roadmap.md` as a feature (2026-11-21).
  **Two parts built 2026-11-21 (`cli`, `@arbor/client` 0.2.3).** `session.followLedger()` follows the participant ledger route; a refused automatic answer, a `conflict` included, is a `tool_error` frame on `follow()`. Left: the denial's text (`backend`'s).
- (closed 2026-11-20, built) **P2 defect.** **An interrupted call that was approved to run again asks a second time** when its
  handler also gates on `ctx.needsApproval`: the rerun's `ctx.approved` is null (CALL-6, `ask`).
  Wanted: the rerun carries the approval, or the report and `docs/scripting.md` say plainly that it
  does not.
  **Built 2026-11-20 (`cli`).** The approved rerun carries the approval (`loop/held.go`, `interruptedDecision`: `{by, note}` of the person who approved it), so `ctx.approved` is set and a handler gating on `ctx.needsApproval` runs without a second ask; a denial, a timeout and a `{result}` answer are unchanged. The handler's own `needsApproval({to})` is not compared with the ask's audience (the tool's `approvalTo`, which is normally the same; `docs/held-calls.md` §2.3). Tests: `TestAnInterruptedCallApprovedCarriesItsApprovalToTheHandler`, `TestAnInterruptedCallDeniedDoesNotRunTheGatedHandler`.
- (closed 2026-11-20, built) **P2 defect.** **`ctx.idempotencyKey` is typed `string | null` inside a tool handler**, where it is
  never null (it is null only in a hook), so the one-liner the SDK's own comment and
  `docs/scripting.md` give (`headers: { 'Idempotency-Key': ctx.idempotencyKey }`) does not
  type-check. The documents now write `ctx.idempotencyKey!`. Wanted: a handler's context typed with
  a non-null key, and the SDK's comment corrected (a change under `sdk/src`, so with the quality
  app's version).
  **Built 2026-11-20 (`cli`).** A tool handler's context is `ToolCtx` (`Ctx` with `idempotencyKey: string`), a hook's stays `Ctx` (`string | null`); `docs/scripting.md` drops the `!`; quality 0.3.27. Test: `sdk/test/idempotencykey.test.ts`.
- (closed 2026-11-21, a test and the docs) **P3 gap.** **`interrupted` covers an agent's tool calls only.** An actor's own recorded call
  (`ctx.call`) that was in flight at a crash always runs again, with its key; read from the code,
  no test. Wanted: a test, and a sentence in `docs/scripting.md`.
  **Closed 2026-11-21 (`cli`), as built.** `TestARecordedCallInFlightAtACrashRunsAgainWithTheSameKey` (script) holds it: a call whose result's commit did not land runs again on the resumed turn with the identical key; `TestARecordedCallRunsOnceAndIsNotRerunOnResume` holds the recorded half; `docs/scripting.md`'s `ctx.call` row says both.


- **P3 gap, S, owner `cli`, not built (2026-11-22, the coordinator's review of pull request 638).** **The project-node probe fails open for the whole command.** A project command resolving `local` makes one `GET /healthz` (`client.ready`, `cli/http.go`, a `sync.Once`) before its first request and refuses a node that names another project (`conflict.other_project`). A probe that times out (1 s) or errors once passes for every later request of that command: today the command's own request then fails the same way, but a node slow to its first answer and quick after lets the rest through unchecked.
  Wanted: an unanswered probe is not a pass; it is retried before the next request (bounded, once per request at most) until it answers, and an answer without the header is the pass. Tests: a probe that times out then answers with another project refuses the second request; a probe that never answers leaves each request failing as today.
  **Closed 2026-12-14 with pull request 838 (`cli`), as built.** `client.ready` keeps a mutex-guarded `projectCheck` that settles only on an answer: a probe that timed out or failed at the transport leaves the check open, so the next request probes again (one probe per request at most), and an answer settles it for the command (`conflict.other_project` if it names another project, a pass otherwise, an answer without the header included). `TestAnUnansweredProbeIsRetriedBeforeTheNextRequest` and `TestAProbeThatNeverAnswersLeavesEachRequestFailing` (cli/project_node_test.go) hold it.
- **P3 gap (2026-11-23, the market-day soak's trace read; `backend`; the coordinator's class).** **The memory trace
  store keeps the newest 10,000 spans for the whole node** (`telemetry.NewStore`, `StoreMax`), so one busy session
  evicts every other session's spans, and its own early turns. In the soak of 2026-11-23 a session read back 16 of its
  663 turns and none of its 116 model calls (the 11-22 baseline kept 508 of 663). The ephemeral store's spans
  (0d023b0e, +42% spans a turn, RAN) brought it on sooner; leaving those out on a memory store is its own pull
  request. The cure here is to retain by time or per session, as the fleet's read does (`--trace-retention`).
  Measure first: the spans a turn on each app shape, and the memory a retention by time would hold.
  - **Measured 2026-12-14** (`backend`; `TestMeasureTraceMemory`, `tests/load/measure_trace_memory_test.go`, `go test -tags
    load -run TestMeasureTraceMemory ./tests/load/ -v`; arbortest nodes on the memory stores and the scripted model, 20
    turns of one session a shape, the node's store given a cap of 5 M so nothing is evicted; main d3c97dfe). MEASURED:
    | shape | spans a turn | records a turn | bytes a span (heap) | bytes a record (heap) | turns of one session in 10,000 spans |
    |---|---|---|---|---|---|
    | chat, one model call | 9.0 | 4.0 | 1,346 | 1,277 | 1,111 |
    | one tool call, two model calls | 14.2 | 6.2 | 1,595 | 1,455 | 706 |
    | a spawn, a join and the child's turn | 16.5 | 8.5 | 1,439 | 1,319 | 607 |

    The bytes are the heap a deep copy of the store's spans holds (an upper bound: the store shares some strings); the
    struct estimate is 1,248 to 1,356 a span and 1,103 to 1,169 a record. A session's first turn writes 22, 27 and 47
    spans (the open and the session's first claims included). By name, a turn is `arbor.kernel.commit` 22 to 31% (2.2 to 5.5 a turn),
    `arbor.llm.generate` and `arbor.loop.call` 10 to 14% each, `arbor.turn` and `arbor.turn.step` 7 to 12% each,
    `arbor.kernel.claim` and `.deliver` 5 to 12% each, `arbor.tool.call` 7 to 12%. **There is no `arbor.ephemeral.call`
    and no `arbor.store.query` span on a memory-store node: 0%** (the memory ephemeral store makes none since
    2026-11-23, and the SQLite store has no tracer; store_trace.go is Postgres's), and the harness calls use cases, not
    HTTP, so `arbor.http.*` is not measured here (one span a client request, K-84's figure). Both signals are capped at
    10,000 apiece, so the records evict as the spans do. The soak's 16 of 663 turns is this cap shared by 50 sessions:
    10,000 / 50 = 200 spans a session, at 9 to 16 a turn (care app), about 12 to 22 turns.
    COMPUTED from those (a turn is 16.8, 30.9 and 34.1 KB for the three shapes, spans and records together; the tool
    shape's figures below, the others within about half to 1.1 times): 20 turns of one session are 193, 296 and 360
    spans, so 10,000 spans hold 51, 33 and 27 whole sessions of 20 turns, and one busy session alone fits 600 to 1,100
    turns.
    | load, shape of tools | window | turns | spans | records | MB |
    |---|---|---|---|---|---|
    | 50 sessions, a turn a minute (3,000 turns/h) | 1 h | 3,000 | 43 k | 19 k | 91 |
    | | 6 h | 18,000 | 256 k | 112 k | 544 |
    | | 24 h | 72,000 | 1.02 M | 446 k | 2,175 |
    | the soak (86,000 turns/h) | 1 h | 86,000 | 1.22 M | 533 k | 2,597 |
    | | 6 h | 516,000 | 7.3 M | 3.2 M | 15,585 |
    | | 24 h | 2.06 M | 29.3 M | 12.8 M | 62,339 |

    Chat is 0.54 of those megabytes and the subagent shape 1.1. A retention by time alone is no bound: at a person's
    rate it holds 0.5 GB at 6 h and 2 GB at 24 h, at the soak's rate 2.6 GB an hour.
  - **Proposed 2026-12-14, awaiting the coordinator's word (nothing built).** Choose (c), a per-session cap and a
    node-wide ceiling, with the age cut the fleet already has, and no filter in front of the memory store.
    - **Rule.** The store keeps spans and records by session (a bucket for those with no `session.id`), each bucket
      a queue of whole traces, a trace the spans of one trace id, so an eviction never leaves half a turn. A session
      keeps its newest 2,000 spans and 1,000 records (about 120 to 220 turns of the three shapes). The node keeps at
      most 50,000 spans and 25,000 records. Past the ceiling the victim is the least recently written session, its
      oldest trace first (a list of sessions by last write: one move-to-front a write, O(1)); a session being written
      is never the victim while another is idle. A session idle for `--trace-retention` (6 h, read by the memory
      store too) is dropped from the same list's head. The knobs are the existing flag and two new ones
      (`--trace-memory-spans`, `--trace-memory-records`; the per-session cap is a fixed fraction, one twenty-fifth of
      the ceiling), never required.
    - **Memory bound at the defaults.** 50,000 spans at 1.6 KB and 25,000 records at 1.46 KB: at most about 120 MB
      (116 MB at the worst measured bytes; today's 10,000 and 10,000 hold 27 MB), against a node's other heap. A
      hundred sessions of 20 turns of the heaviest shape (36,000 spans) fit whole; 50 sessions a turn a minute fit
      about an hour, 1,000 spans each, about 60 to 110 turns a session.
    - **Read-back of one session beside a busy one.** Its newest traces stay until the node is over the ceiling, and
      then it is the busy session's neighbours that are idle and oldest that go first, the busy session itself stopping
      at 2,000 spans (its own oldest traces go, never another's newest). Under (a) alone the idle sessions' memory is
      unbounded in count (a node of many sessions); under (b) alone a busy session evicts whole other sessions once
      the ceiling is hit, as today but by time, and the bound is the ceiling alone.
    - **Cost a write.** One map lookup by session id (already read for the erased mark), an append to the session's
      queue, a move-to-front, and a trace-id to session map entry per new trace; evictions amortize to O(1) a span
      evicted. No walk of the store on a write. A by-trace read is one map lookup and a walk of one session's queue,
      where today it is a walk of everything; a by-session read walks one queue.
    - **The contract.** `TraceReader` already says a span is read "until the store's retention or bound drops it", so
      no clause changes; the suite gains the bound as a shared case (below). One difference stays: the memory store's
      unit is spans and records, the fleet's is traces in the session's index (1,000) and entries in a trace (2,000),
      so the shared case asserts only what both hold: a quiet session's newest traces survive a busy session's
      flood, and what a session reads back is whole traces and a suffix (the newest) of what was written, oldest
      first by start. The records' cursor (Log.Seq, node-monotonic) is unchanged: a reader paging past an evicted
      record loses it and repeats none.
    - **The K-84 filter stays fleet-only.** On a node whose traces are in memory with the memory ephemeral store and
      SQLite (the owner's first deployment) it would drop nothing: the shares of `arbor.ephemeral.call` and
      `arbor.store.query` measured there are 0%. Only a Postgres or Redis node with `--trace-store memory` would gain
      from it (K-84's about 15 and 8 spans a turn, about 23 on top of 9 to 16, a 2.4 to 3.5 times fuller store), a
      combination not measured here; the ceiling bounds it anyway, and the coordinator's ruling of 2026-12-13 (the
      memory store keeps every span) stands unless that combination is run.
    - **Tests the build needs.** (1) `telemetrytest.RunTraces` gains `bound` cases with a small cap taken from the
      store's factory (memory: the caps; fleet: its index count): a quiet session's newest traces survive a busy
      session's flood on both; a session reads back whole traces and a newest suffix, oldest first; spans and
      records are bounded alike; the cursor of a record that was evicted pages on without repeat; erase and its mark
      still hold after eviction. The one difference is the cap's unit, stated in the case. (2) A memory-store test
      that a busy session cannot evict another's newest traces below the ceiling, and that over it the idle session's
      oldest trace goes first. (3) A bound test: a million-span write sequence over 1,000 sessions leaves at most the
      ceiling and the per-session cap, in spans and in records, and the trace-id index holds no trace the store has
      dropped. (4) An age test on a fake clock: a session idle past `--trace-retention` is gone, one written since is
      not. (5) A cost test: the write's allocations per span stay constant as the store fills (a benchmark with an
      allocation bound, not a timing). (6) The soak's read-back as a node-level test: 50 sessions of 20 turns on the
      care app read back every turn of every session at the defaults.
  **Closed 2026-12-14 with pull request 843 (`backend`), as built.** The node's in-memory trace store keeps spans and records by session, as queues of whole traces (`telemetry/storebuckets.go`): a session its newest 2,000 spans and 1,000 records (`telemetry.MemorySessionSpans`, `MemorySessionLogs`), the node 50,000 spans and 25,000 records of sessions (`MemoryNodeSpans`, `MemoryNodeLogs`; about 120 MB at the worst measured bytes a span and a record without prompt content, 27 MB before; a count and not a byte ceiling: with `--exchanges-otel content` a model call's span holds up to about 160 KiB, so the same count could hold about 1 GB, which the store neither drops nor bounds), and what carries no session id (HTTP request spans, the node's own services, boot, lines of the standard library's logger with no span) a bucket of its own, 5,000 spans and 2,500 records, neither evicting a session nor evicted by one. Past the ceiling the least recently written session loses its oldest trace first; a session is forgotten by these bounds only (an idle one is kept until the ceiling needs the room; `--trace-retention` is the fleet store's), and a trace still being written is the last of its session to go. No new flag. The soak-like read-back (50 sessions of 20 turns on the tool-call shape sharing the store): 0 of 50 sessions read back all 20 turns under the old node-wide 10,000 (12 to 17 turns each), 50 of 50 at the defaults. `telemetrytest.RunBound` holds the shared cases on memory and the fleet (the named differences: the cap's unit, spans against traces, and that the fleet forgets a session by age and memory by ceiling), `telemetry/store_retention_test.go` the memory store's own.

- **P3 gap.** **A store closed under a running node costs a failed poll a tick** (found 2026-11-11,
  `runtime/closed_store_test.go`): for as long as the store is closed the dispatcher's poll fails
  once a tick and logs a line for it; over 60 ticks on a closed SQLite store, ClaimDue 60,
  RenewLeases 2 to 3, Sweep and StreamBacklog 5 to 6 each, 76 to 79 log lines. Bounded, never a tight
  loop, and the node stops when asked; for whoever next touches the poll: a backoff on an
  `unavailable` ClaimDue, or one line per outage instead of one a tick.
  **Closed 2026-12-14 with pull request 846 (`backend`): one line per outage; no backoff, the poll's timing unchanged.** The poll's ClaimDue, the renewal, the sweep and the sweeper's backlog read each log once when the store becomes unavailable to them and once when it answers again, with the failed count and the outage's length (`runtime/outage_log.go`); an error that is not `unavailable` is still logged every time.

## Closed by the forward merge of 2026-12-22 (the copy and erase sweep, groups g1 and g3, F-2, F-5, F-12)

- (closed 2026-12-22 by the forward merge of `store-fixes` into `main`: pull request 1007 (g1), carried to `main` by the forward 1022: a fork and an import re-key every note that names a renamed id (`domain.RekeyNotes`, Postgres `_fork_rekey_note`)) **F-1, P2 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g1).** **A fork or an import re-keys the
  activity note only, so a loop decision note keeps the origin's call id.** `domain/fork.go:829` calls
  `RekeyActivityNote` for `arbor.activity` alone; every other note is copied as stored (`n := st`, `:825`):
  `loop.approval_*` and the `call_requested`, `call_answered` and `call_timed_out` notes, whose `call_id` is
  `<agent>:<epoch>:<calls>:<idx>` (`loop/generate.go:336`). Postgres's `fork_session` calls only
  `_fork_rekey_activity_note` (`002_procs.sql:4453`). The readers are `DecidedCalls` (`domain/held.go:151`) and
  `StepsSinceHeld` (`:186`). Consequence: a held call, a decision note committed in a non-final step, a fork or
  import at that point: the state's held record is re-keyed and the note's call id is not, so a second answer to the
  call is accepted or `StepsSinceHeld` reads to the start of the ledger. All stores. Same root as F-9 and F-4.
- (closed 2026-12-22 by the forward merge of `store-fixes` into `main`: pull request 1007 (g1), carried by the forward 1022: the `arbor.bound` note is re-keyed with the agent and binding ids) **F-4, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g1).** **The `arbor.bound` note names
  the origin's ids in a fork.** `domain/bound.go:30` holds `{Binding, Address, Actor}`, the note is copied as is
  (`domain/fork.go:825`) and binding ids never go through a note re-key. Display only (the session ledger view reads
  it). Red: fork a session with a spawn and read the step's note in the fork. All stores. Same fix as F-1.
- (closed 2026-12-22 by the forward merge of `store-fixes` into `main`: pull request 1007 (g1), carried by the forward 1022: the replay notes are re-keyed, so a fork of a replay fork keeps them) **F-9, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g1; the effect on replayed results not
  run).** **A fork of a replay fork loses the replay notes.** `loop/fork.go:255` skips a note whose `AgentID` is not
  this agent's, and the notes copied into the second fork name the first fork's agent (F-1's copy), so F2's loop
  ignores F1's `fork_replayed` notes; `usecase/replay_session.go` takes the note's `AgentID` too. Fixed by F-1's fix.
- (closed 2026-12-22 by the forward merge of `store-fixes` into `main`: pull request 1007 (g1), carried by the forward 1022: Go keeps the activity note's unknown fields as Postgres does, and every stored note kind is decoded with `DisallowUnknownFields`) **G-5, P3 latent divergence (2026-12-15, the copy and erase sweep; `backend`; cure group g1).** **The Go and the SQL
  re-key of the activity note differ on a field the struct lacks.** `RekeyActivityNote`
  (`domain/activitynote.go:88`) unmarshals into `ActivityNote` and marshals again, dropping unknown fields and
  omitting empties; Postgres's `_fork_rekey_activity_note` (`002_procs.sql:231`) writes `body || rekeyed lists`, which
  keeps them. No field exists outside the struct today and no test pins either side. A case that unmarshals every
  stored note with `DisallowUnknownFields` is owed (test-only, not in 871).
- (closed 2026-12-22 by the forward merge of `store-fixes` into `main`: pull request 1017 (g3), carried by the forward 1022: an instanced root opened after the fork point is not copied (its `instance_opened` event past At)) **F-7, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g3).** **A fork at an earlier point
  copies an instanced root opened after it.** `ForkCopies` (`domain/fork.go:326`) takes an agent with no parent
  (`:329`) whatever its spawn position, and Postgres's twin tests `parent_id IS NULL`; `Agent.InstanceKey`
  (`domain/agent.go:76`) marks the instanced roots. Red: open an instanced root after At, fork at the earlier At: the
  fork holds it, status initializing, and it is never born closed. All stores.
- (closed 2026-12-22 by the forward merge of `store-fixes` into `main`: pull request 1017 (g3), carried by the forward 1022: `TurnStep.Projection` and `Agent.InitialProjection`, and a fork or an import shows an actor's projection as of its point) **F-8, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g3).** **A fork copies an actor's
  projection and module exports as they are now, not as of At.** The agent is copied whole (`n := a`,
  `domain/fork.go:724`): `Projection` is not re-keyed and is the end value, `Granted` is kept for non-actors, and
  `Modules` are re-keyed but are end values. `Prefix` documents that its module exports are as they are. Red: an
  agent whose projection or export changes after At, forked at At, shows the later value. All stores.
- (closed 2026-12-22 by the forward merge of `store-fixes` into `main`: pull request 1017 (g3), carried by the forward 1022: `Binding.Created`, the write's own last position, and a fork keeps a binding only if it was made at or before its point) **F-11, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g3).** **A fork at an earlier point
  copies a binding made after it.** `ForkBindingCopied` (`domain/fork.go:1000`) tests the target alone and a `Binding`
  has no creation position (`domain/binding.go`), while `:909` clamps its position with `mapCursor`. Red: a copied
  actor subscribes (`Step.Subscribe`) after At; the fork at the earlier At delivers from the fork point. A binding to
  a child spawned after At is excluded already (its target is not copied). All stores.
- (closed 2026-12-22 by the forward merge of `store-fixes` into `main`: pull request 991 (fork_session batch), carried to `main` by the forward 992: the `arbor.state` note's hash follows the re-keyed document) **F-2, P2 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g2).** **A fork re-keys the state
  document but copies the `arbor.state` note's hash of the origin's document.** The state is re-keyed at
  `domain/fork.go:749` and the note copied at `:825`; `StateAt.Check` (`domain/stateat.go:35`) compares the hash of
  the current state with the noted one when no later note exists, and an archive's `Prefix` calls the same check
  (`domain/import.go:597`). Consequence: fork F1 of O where an agent's state names a copied agent id (its children)
  and that agent never changes state, then fork F1 at a head, or take a prefix of an archive of F1: `internal`
  "written outside a step". Where a later note exists the check is skipped and the state read returns the origin-id
  document. All stores (domain-level).
- (closed 2026-12-22 by the forward merge of `store-fixes` into `main`: pull request 991 (fork_session batch), carried by the forward 992: a message id a behavior chose is re-keyed in a fork) **F-12, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g5; narrow).** **A message id a behavior
  chose, holding an agent id, is not re-keyed in a fork.** `domain/fork.go` keeps `m.ID` (only `Via` messages are
  re-minted, `:924`) and `SendID` (`domain/step.go`) embeds the agent id; the state is re-keyed (the token rule), the
  message id is not, so `Step.Withdraw(id)` in the fork finds nothing (an unknown id is no error) and the timer
  fires. Callers of `MessageByID` take client ids and are unaffected. All stores.
- (closed 2026-12-22 by the forward merge of `store-fixes` into `main`: pull request 981 (F-5 (A)), carried by the forward 992: a fork copies its state documents and placeholders before its rows, so its origin's purge no longer takes them) **F-5, P3 gap (2026-12-15, the copy and erase sweep; `backend`; the cure is a decision, after F-6).** **A fork
  reads its origin's blob home through `ForkedFrom`, and the origin's purge deletes that home.** A fork copies no
  state document or tool-result placeholder: it reads them through its origin (`usecase/state_docs.go:32-57`, up to 16
  hops; `loop/fork.go:357-381`), and `PurgeSession` deletes the origin's whole home (`usecase/purge_session.go:280`)
  and looks for no forks. After it the fork's reads are `not_found`, its archive leaves the states out silently
  (`usecase/archive_session.go:199-208`), a prefix of that archive is refused (`ErrStateNotKept`) and a fork of the
  fork has no state. The loop's comment states the behavior as intended. An integrity bug, not an erasure one: the
  origin's data is gone, as an erase wants, and ledger blobs are reference counted and safe. All stores (the
  artifact store is shared). The smallest red: fork O as F, purge O, archive F and cut a prefix at a step whose state
  F never rewrote. Two options, to be costed: a fork copies the state documents and placeholders its copied steps
  name, at the fork (bytes, the cost the read-through avoided); or a purge refuses or warns while live forks read
  through the origin. The coding mirror row below depends on the choice, since a fork's workspace branch is the
  same question for git.

## Closed by the forward merge of 2026-12-23 (the stores' differences, K-11, the keyed retries, the A2A hold)

- (closed 2026-12-23 by the forward merge of `store-fixes` into `main`: arbor-archive#1023, carried by the forward 1032: the terminating step writes the `arbor.closed` note, the actors it closed, on the three stores (`docs/console-handoff/2026-12-22-arbor-closed-note.md`); the note's unbounded id list is the P3 row "Cap the `arbor.closed` note's id list") (triaged 2026-11-16 (tsar): down to P3) **K-11.** **P3 gap (found fixing the terminate to a closing child, 2026-11-13; its reader is the Activity view).** **The step
  that terminates does not say what it closed.** A commit whose terminate closes a subtree writes, in one write, what
  it consumed, its step, then one `message terminate` row per actor closed, each from that actor to itself with
  reason `terminated`, in subtree order. The step's own row and its notes name none of them, the sender's own ledger
  does not, and no terminate row points back at the step: a person reading the ledger can tell why seven actors
  closed only from where the rows sit and that they share a write. What a step did is computed when it is written
  and read off the row, so this belongs on the step as a note (as `arbor.labels` and `arbor.bound` are): the actors
  this step's terminate closed. When built: the three stores, a contract case, and an entry
  under `docs/console-handoff/`.
- (closed 2026-12-23 by the forward merge of `store-fixes` into `main`: arbor-archive#1006: the task's held call below its own actor is answered through the relay, `to: parent`) **P2 gap (2026-12-13, found reading for criterion 9, ST-17; `backend`; outside criterion 1's count, it rides with
  criterion 9, the coordinator 2026-12-13; the choice is made when criterion 9 starts, with the owner if it changes
  what a role or an approver is).** **An
  A2A task cannot answer a held call below its own actor.**
  - What the code does (READ, `main` d7a51de1):
    - A task goes input-required for a call held on its own actor and not addressed to the operators
      (`sdk/src/a2a.ts`, `heldForCaller`).
    - The ingress answers only such a call, and only for a caller `MayAnswer` admits (`httpapi/a2a_rpc.go`,
      `heldFor`).
    - An approval a module asks for (`ws_push`) is addressed by `approvalDefault` (`script/turn.go`): the operators
      when the app declares roles, anyone who may post when it declares none.
  - So the owner's first use case works only when the agent that pushes is the task's own actor, in an app with no
    roles.
  - A push by another agent under the task ("one or more Arbor agents"), or in an app with roles, waits for an
    operator, and the A2A caller never sees it.
  - Choices, not chosen:
    - (a) The task surfaces a held call of its subtree as its own input-required, addressed to its caller, and the
      ingress answers it there.
    - (b) An approval a task's descendants ask is addressed to the task's caller (a role, or the participant), so
      `MayAnswer` admits it, and the task relays it.
    - (c) The scenario keeps the pushing agent the task's own actor, and the subtree case waits.
  - The shape that works today (the task's own agent pushes, in an app with no roles) may be all the owner's first use
    needs: he described the outside agent directing one or more agents, which can be one task each.
- (closed 2026-12-23 by the forward merge of `store-fixes` into `main`: arbor-archive#1023, carried by the forward 1032: a commit with no live claim behind it is refused on every store, the contract cases `ACommitAtEpochZeroIsRefused`, `ACommitAfterTheClaimIsReleasedIsRefused` and `ACommitUnderALapsedLeaseIsNotTheStoresToRefuse`) **P3 (found 2026-11-15 by the triage of `domain/agentstate.go`; the coordinator's class). A step committed with
  no live claim behind it is accepted by every store.** Shown at epoch 0: the contract case
  `Steps/ACommitAtEpochZeroIsRefused` (a commit at epoch 0 on a freshly created actor, expected refused as a
  conflict with nothing written) is red on memory and SQLite (run 2026-11-15) and was red on Postgres when the
  triage first wrote it: no error, the state written. The case is kept on the branch `epoch0-red-case`, not merged,
  for the fix to start from. By reading only, not tested: the same holds at any epoch for an actor whose claim was
  released or has lapsed, since all three stores' `CommitStep` compares the commit's epoch with the actor's and
  none looks at the lease (memory `if a.Epoch != c.Epoch`; SQLite the same comparison; Postgres `commit_step`,
  `IF ag.epoch <> p_epoch`); the lapsed-lease rule is the runtime's. Also by reading: no path of the runtime
  commits without a claim, so nothing reaches it today. The two mutants of `store/memory/coordination.go` lines
  1535 and 3011 are left alive for it. The cure is `CommitStep` on every store: S on each. In the store window, step 1
  (the owner's yes, 2026-11-16; its item 10).
- (closed 2026-12-23 by the forward merge of `store-fixes` into `main`: (a) Postgres `ensure_root_instance` stores a root, (b) an empty message id is refused (`domain.CheckMessageID`), (d) memory's `cloneSession` copies through `domain.Outcome.Clone` and the dead `contains` and `containsStr` are deleted: arbor-archive#1031; (c) the outbox row with no body: arbor-archive#1023; all four carried by the forward 1032) **P3, found 2026-11-15 by the triage of `store/memory/coordination.go`: four places where the stores differ.**
  Each was a contract assertion red on one store, so it is not committed. Each is S and a store change (the
  memory store included: the nightly count of criterion 3 restarts on any store change). All four, and the dead
  code named at the end, are in the store window, step 1, with its item 10 (the owner's yes, 2026-11-16). The report (`docs/2026-11-15-report-mutation-triage-kernel-c.md`, "Findings") has the
  case, what was expected and what was seen.
  (a) Postgres's `EnsureRootInstance` stores the parent id the caller passes; memory and SQLite store a root.
  The cure is the Postgres procedure. By reading: the one caller (`usecase/root_instance.go`) builds the
  instance with `rootRow`, which sets no parent, so no caller passes one today.
  (b) Two messages with an empty id are two rows on memory and one on SQLite and Postgres (idempotent on `""`).
  Neither is the contract: an empty id is to be refused (`req.invalid`) on all three stores, since the id is the
  idempotence key. By reading: every caller of `InsertMessage` outside the tests sets an id (`PostMessage`
  mints one when its caller gives none) and no domain check refuses an empty one before the store, so the
  difference is reachable only by a direct caller of the store.
  (c) An outbox row committed with no body stores a blob on Postgres and none on memory and SQLite. The cure is
  the Postgres commit procedure.
  (d) Memory only: a read of an archived session hands back the row's own `Archive.Outcome`, so a reader that
  writes to it changes the stored row (`cloneSession` copies the record, not what it points to).
  Not a defect, recorded so it is not found again: a lifetime `Idle` of one nanosecond is kept by memory and
  SQLite and not by Postgres, which keeps microseconds. And dead code to remove with the window: `contains` and
  `containsStr` in the memory store.
- (closed 2026-12-23 by the forward merge of `store-fixes` into `main`: the last remainder, a lease's end on memory and SQLite, is `domain.LeaseEnd` (commit 0ee5fdfb, 2026-11-21) with the contract case `ALeasesEndIsWholeMicroseconds`; every other instant of the row was cut earlier, as the row says) **P3 (2026-11-16, from the list made for the clock's change, arbor-archive#319; by reading, no build).**
  **An instant a node makes that is not its clock's own can still carry a sub-microsecond part:** a send's `at`
  from actor code (the host parses nanoseconds; the SDK emits milliseconds), `now + in` for a send or a wake
  where `in` is a duration string with `ns` or `us`, a retry or a rate wake computed from a provider's
  Retry-After (float seconds), a held call's or an approval's expiry and an actor's lifetime when a bundle or a
  setting declares the duration with `ns` or `us`, the rows of an imported archive (memory and SQLite keep
  nanoseconds), and on memory and SQLite a lease's end (`now + ttl`). Harmless on Postgres since pull request
  318 (the store cuts every instant to the microsecond); otherwise a difference between the stores in what a
  time reads back as. The cure, if wanted: such instants cut where they are made (`domain`), S.
  **In part 2026-11-21 (`cli`).** Cut to the microsecond where they are made: a declared `Duration` at its parse (a send's and a wake's `in`, a held call's timeout, a lifetime's `max`), a send's `at` and `now + in` in the host, a wake's and a child's lifetime end, and an imported archive's rows (`domain.Micro`, `domain.MicroRows`, `PlanImport`). **Cut 2026-12-14 (`backend`, PR 840):** a held call's and an approval's expiry from a Go-side timeout (`loop/held.go`, `requestHolds`: `domain.Micro(now.Add(timeout))`, its timeout wake and the approval's deadline follow it). The Retry-After wake needed no change: `model/errors.go`'s `wholeMicros` already rounds the wait up to the microsecond (2026-11-21), and the gateway's `now + wait` adds it to the clock's own whole-microsecond now. Left, for the store branch: a lease's end on memory and SQLite (a store change).
- (closed 2026-12-23 by the forward merge of `store-fixes` into `main`: rows 1 to 5 are built and on `main` (arbor-archive#491 (row 4), 492 (row 5, memory), 494 (row 1, the draft publish key `PublishKey`), 504 (rows 2 and 3, `Inbox.MessageByID`) and the artifacts route of 2026-11-19); the one piece left unbuilt is a publish that mints no revision, which keeps no key, so its retry stays `not_found.draft`, accepted by the coordinator 2026-11-19) **K-63, P2, three of its rows built 2026-11-16 (with K-62).** **Rows 1 to 5 built on `store-fixes`: 491 (row 4), 492 (row 5, memory), 494 (row 1), 504 (rows 2 and 3, `Inbox.MessageByID`); on `main` since the forward merge of 2026-12-15. The rest of the row stays open as its text below says (the stale pass's list of what waits, `InsertMessage` returning `(seq, stored)` and memory's half of the keyed-route rule among it).** **Retries that are refused though the first attempt landed**, and a
  rule for the keyed routes that differ. K-62 covers the posts and the opens; these are the rest, found while reading
  the routes for it:

  | retry of | refused as | why | cure | size |
  |---|---|---|---|---|
  | an answer to a held call, after its turn settled it | `conflict.no_pending_call` | the door reads the call's hold in the actor's state, which the settling turn removed | find the answer by call id in the actor's ledger, no new field | M; **built 2026-11-16** (`PostMessage.answerSettled`: the ledger read newest first, at most 1,000 entries, only on this refusal; the same answer from the same answerer is a repeat answered by its seq, `message_id` empty since the ledger keeps no message id; another is refused already_answered; none found, the refusal as it was) |
  | a draft's publish | `not_found.draft` | the first publish consumed the draft; the revision records no key | record the key on the revision and answer it | M |
  | a participant's join | `conflict.participant_present` | the first join made the row | answer the row the subject holds, with the same role | S; **built 2026-11-16** (`JoinParticipant.Join`: the same role, audience and name answers the row, `"repeated": true` on the body, status 201 as before; another role or name stays conflict.participant_present) |
  | an open with a key after the first session was archived | `conflict.duplicate` | `existing` does not find an archived session by its external id | find it in the archive's index | S; **built 2026-11-16** (`CreateSession.existing` looks once more with status archived; answered under the same opener checks, `existing`, no roots, the token minted as for a live one) |
  | a keyed post after the first one's session closed | the closed refusal | the closed checks come before the insert: wanted for a new post, a repeat could be answered with the stored message | read the stored message first (a ledger read by id) | M |
  | a keyed post the first attempt's checks admitted and the retry's refuse | `conflict.budget_exhausted`, `conflict.inbox_refused`, `conflict.parked` | the checks are made again on the retry | the same read first | M |

  | the store's `InsertMessage` answering whether it stored (`backend`) | the race below, and the extra read | the keyed post reads the ledger head before the insert (`SessionSnapshot`: a repeatable-read transaction on Postgres) to tell a repeat from a first insert, and reads the stored message back; a client's retry racing the first attempt can look like a first insert | the insert returns (seq, stored): one round trip, no head read, no race | M (a store change, every store) |

  Measured (`tests/load/measure_keyed_post_test.go`, tag `measure`, 30 posts a mean, median of 3 runs, store calls only: `GetAgent` and `InsertMessage`, plus `SessionSnapshot` for a keyed one; the session's rows are ledger events): SQLite 200 rows 139 us unkeyed and 294 us keyed, 20,000 rows 129 us and 248 us; Postgres 200 rows 245 us and 549 us, 20,000 rows 248 us and 551 us. Two calls unkeyed, three keyed; the snapshot costs about 0.12 to 0.30 ms and did not grow with 20,000 ledger events. It does grow with pending messages, which `session_head` reads: `SessionSnapshot` alone on Postgres (`tests/load/measure_snapshot_head_test.go`, median of 30 calls) took 0.47 ms on a session of about 200 ledger rows and 1.50 ms on one of 20 actors with 1,000 pending messages each (20,000), a ratio of 3.2, still well under 10 ms. It is the cost (a) would remove.

  **The race is the ordinary case, not a rare one.** A client's retry after a timeout races the first attempt, which may still be in flight. One stored message is exact (the store's insert is idempotent on the id). The `repeated` mark and the different-body refusal are not exact in that race until (a): the head read can be taken after the first attempt's insert landed but the first attempt's own head was read before, or the reverse, so the loser of the race may answer as a first insert (unmarked) and a different body may be answered as the first's instead of refused.

  **The plain external id** (a caller's own id answering any caller, its serving, the reserved `a2a:` prefix) is K-65's, closed 2026-11-16.

  And one rule for every keyed route: the artifacts and memory routes replay a key regardless of content (a repeat
  with another body stores nothing and answers the first's result), where a post is refused with
  `conflict.idempotency_key`. **Built 2026-11-19 for artifacts** (the route only; module code, no store change): a
  retried call id with other content is refused `conflict.idempotency_key`. Memory's half and rows 1 to 4 wait for the
  store freeze; `docs/2026-11-19-plan-k63-remaining.md` is their plan, with the coordinator's rulings (rows 2 and 3:
  `InsertMessage`'s `(seq, stored)` first, a 44th method only with the owner's yes). **Rows 1, 4 and 5 built on the store branch, 2026-11-20** (`store-fixes`: 491 row 4; 492 row 5's memory half, the routes only, the tools and a behavior's methods keeping first-wins, since a recorded call reruns on resume and may write new text under the same id; 494 row 1). Row 1's lookup reads `ListRevisions` in Go on every keyed publish: fine while an app's revisions are hundreds and publishes rare; the unique `(app, publish_key)` index is there to answer it by key, and a catalog store method for that is the cure if an app ever carries thousands (the coordinator, 2026-11-20). **A decision, not a gap:** a redeemed operator invite stays refused: its
  token is never handed out a second time, and the recovery is a new invite.
  **The stale pass (2026-11-20).** Built: the answer settled, the join's repeat, the archived session's open and the artifacts route's `conflict.idempotency_key`; left, waiting on the store freeze: the draft publish key, the keyed post's repeats after a close or a refusal, the memory module's half and `InsertMessage` returning `(seq, stored)` (`docs/2026-11-19-plan-k63-remaining.md`).

## Closed 2026-12-24 (the purge of a coding workspace: the mirror holds nothing of the session)

- (closed 2026-12-24: arbor-archive#976 built the engine's operation and the purge's removal of the mirror's branch and snapshot refs (`RemoveWorkspaceRefs`, the purge record and its sweep), arbor-archive#981 settled F-5 (a fork copies what its origin held), and Workspace v0.14.4 (loaapp/workspace PR 4) with arbor PRs 9 and 10 removes the mirror's remote-tracking ref too) **P2 gap (2026-12-15, the purge inventory; `backend`; its own change after F-6, which needs the workspace engine's
  operation below and F-5's choice).** **A purge leaves a coding workspace's branch, snapshot refs and objects in the
  bare mirror.** `SessionDeleted` (`module/coding/module.go:590-614`) drops the live engine, `removeTree`
  (`:398`: `Git.Remove` of the worktree and `os.RemoveAll` of the state directory), the runtime directory and the rows,
  and `removeTree`'s own comment says the branch stays. The branch `arbor/<session>/<name>`, its snapshot refs and
  every object they reach stay in the mirror under `--coding-home` (or in the person's clone under `--coding-roots`)
  after the purge and after a partition's erase, which finds no coding row, since `coding_workspace.partition` is
  never queried. The tree and state going at archive is by the module's design; the branch surviving a purge is not
  an erasure. `SessionPurged` is the one place that can erase it, since `SessionDeleted` repeats at the purge after
  the archive made it. **What coding needs from the workspace engine** (`loaapp/workspace`, the coordinator's): one
  operation that, under the mirror's lock, deletes one workspace's branch and its snapshot refs, expires the reflogs
  that name them, prunes the objects no ref reaches, and reports what it removed and how long it took, so the purge
  can record it and a long prune is seen. **A fork's branch depends on F-5's choice:** if a fork copies what its
  origin held, its branch must not share the origin's objects with a purge in mind, or the operation must keep the
  objects another workspace's ref still reaches (a prune that reaches no ref does exactly that); if a purge refuses
  while forks read through, there is nothing to delete here until the forks go.
- (closed 2026-12-24: Workspace v0.14.4 (loaapp/workspace PR 4, 88daa1b2) makes `RemoveWorkspaceRefs` remove the mirror's remote-tracking ref by default (`PruneOptions.KeepRemoteTracking` keeps it), arbor PRs 9 (main) and 10 (store-fixes) bump to it, and `TestAPurgeRemovesTheMirrorsRemoteTrackingRefAndLeavesTheRemotesBranch` (`module/coding/purge_test.go`) holds it; the remote's own branch is untouched) **P3 gap (2026-12-19, the purge of a coding workspace; `backend`; ruled 2026-12-19).** **A purge removes the mirror's
  workspace branch but not the mirror's remote-tracking reference.** The ruling: a purge leaves the remote's branch
  (the remote is not the node's to erase from) and removes the bare mirror's own `refs/remotes/origin/arbor/<session>/…`
  reference, so the mirror holds nothing of the session; an erase deletes the remote branch only behind an opt-in
  setting. PR 976 built the mirror's branch and snapshot-ref removal (`RemoveWorkspaceRefs`); the remote-tracking
  reference is a small follow-up there.

## Closed by the forward merge of 2026-12-24 (the final store batch: the outward read and the ledger view's cold read)

- (closed 2026-12-24 by the forward merge of `store-fixes` into `main`: arbor#7, the final store batch, carried to `main` by arbor#11: `outside_since` reads a page, not the session (`ORDER BY pos LIMIT` inside each branch on Postgres, a chunked read on SQLite; rows read for a page of 10 from position 0 fell from 1,500 outbox, 1,501 message and 300 ledger_event rows to 10, 2 and 1, asserted at most three times the limit; contract case `OutsidePagesAreTheHistorysSlices`)) **P2 gap (the outward read, 2026-12-15, found during batch 1's review of the step page; `backend`; a store change for batch 2).** **`outside_since`
  reads every row past `p_after` of the session before it cuts its page.** Its `LIMIT` applies after the `UNION ALL` of
  its branches (the emitted entries, the posts, the participant facts), so each branch reads all of its rows past
  `p_after` first: the outbox read's (`usecase.ReadOutbox`, `Bindings.OutsideSince`) first page on a participant's
  connect, which starts from position 0, costs the session's length, not the page's. Measured at the plan seed: 962
  rows read for a page of 400 from 0 (400 and 400 for a page from the middle and from the tail); at 240,800 steps,
  802, 400 and 400. The cure: `ORDER BY pos LIMIT` inside each branch, on Postgres and SQLite, with the memory store
  checked. Reds first: rows read from 0 on a session of a few thousand rows, bound at about three times the limit; a
  contract case that the pages from 0, the middle and the tail are identical across stores; the operator streams
  view's limit-1 read measured; plan tests and the whole grid.
- (closed 2026-12-24 by the forward merge of `store-fixes` into `main`: arbor#7, the final store batch, carried to `main` by arbor#11: the bounded cure, not the redesign: a cold `view/ledger` read of a session past 10,000 rows loads its newest rows only and says so (`window`, `usecase.DefaultLedgerColdCap`; `docs/model.md`, `docs/console-handoff/2026-12-23-ledger-view-cap.md`); the redesign, with the session step numbers and the fold's context stamped on the rows, is not built) **P2 gap (S3b of the Activity stamping, 2026-11-23, `backend`; the next store branch; the cure is a decision, not
  made here).** **`view/ledger`'s cold read reads the session's whole ledger, whatever page it serves.** S2 (pull request
  661) stamps each step's activity at the commit; S3a, which would have bounded only the activity walk by the notes, was
  dropped (the coordinator, 2026-11-23): measured over usecase's 100,004-row fixture in memory (medians of 3), the walk is
  0.60 s and the rows' fold 0.47 s, so S3a saved at most about 0.6 s of the cold reads above (2.7 s memory, 3.8 s
  Postgres, 18 s SQLite) for a Large change to the books. What holds the read to the whole ledger (READ,
  `usecase/session_ledger.go`, `SessionViews.Ledger`), and what each part needs without it:
  - **the session step numbers** (`numberSteps`: a row's step as its ordinal among the session's steps, counted from the
    end of `all`): the ordinal of the page's first step. Needs the ordinal on the row, or a count of the steps before a
    position.
  - **the total** (`len(book.rows)`, what `countSteps(all)` counts): the session's step count. The session's meter
    keeps `steps` (`domain.CounterSteps`, every committed step); whether it equals the ledger's step rows across a fork
    and an import is not checked (INFERRED it may not: a fork copies steps without committing them).
  - **`around_step`**: a step's position from its ordinal; the same need as the numbers.
  - **the newest page's cut** (`newestStepPage`): the last `limit` steps, cut at a write's fork point. A backward page
    read by position (the stores' limited ledger reads, K-81, K-82) answers it, with the ordinal from the total.
  - **the lanes** (`lanes`): each actor's spawning step (the parent's spawn event) and its last step. The spawn step is
    the session step of an earlier row, so it needs the ordinal too; the last step needs a per-actor newest read.
  - **the fold's context** (`ledgerFold`, 0.47 s at 100,000 rows): a consumed message's sender (`sentBy`), a call's tool
    (`tools`), the speakers, read from rows anywhere before the page. Needs each fact stamped at the write (on the step
    that consumes or records it) or a lookup by id.
  - **the activity walk** (0.60 s): the page's activities from the notes (`{epoch, n}`), each walked over its own window
    (S3a, folded in here).
  - **an actor's `last.session_step` outside the tail** (the console's ask, 2026-11-23: `last: {session_step, at}` for
    every actor with steps, on `view/topology`, `view/overview` and the actor view): the actor's newest step is one
    backward page of its own ledger, but its session step is the ordinal, so it is served for the tail's actors alone
    until the ordinal is; `{at}` alone was declined (it adds nothing over `last_turn_at`).
  Two candidate forms for the ordinal, each against a rule the owner rules on: **(a)** the session step ordinal stamped
  at the commit (the store knows it from the session's steps counter). CLAUDE.md: "Do not add a feature-specific field
  to `domain.Step`"; a session ordinal is arguably the kernel's own fact, a ruling for that branch's design. **(b)** a
  count read (steps before a position): a new `CoordinationStore` method, the owner's. Measured on every store before
  and after, the worst case (one activity open for the session) beside the friendly shape, with the equal-acts hook.

## Closed 2026-12-25 (K-84, on the second soak)

- (closed 2026-12-25: the cure is arbor-archive#816 and #817 (the fleet's trace store is bounded); the second soak st9-20261224T1544Z, on `main` 31cf9f7 at the shipped defaults, finished clean per devops: 2,003 passes all exit 0, no crash, park, guardrail denial or model failure, Valkey flat at 5.21 to 5.48 GB from hour 2 (the first soak's baseline held 14.2 GB), RSS at most about 6.2 GB; its records (hourly.csv, passes.log, stats) are in S3 under that run's prefix) **K-84, P2 gap (2026-12-13, found by ST-9's soak; `backend`; cure built on `main`, pull requests 816 and 817, measured 2026-12-13; it closes when criterion 8's rerun at the shipped defaults is clean; joins criterion 1's list by the coordinator's ruling,
  though not kernel code, since it shares the kernel's Valkey).** **The fleet's trace store has no bound but time,
  and its time is 24 hours.** With the default `--trace-store redis` a node writes every span and record of a
  session's turns to the ephemeral store (`telemetry/fleet/traces.go`: a stream per trace, an index and the records
  per session and per agent), each key living `--trace-retention` after its last write (24 h,
  `telemetry.DefaultTraceRetention`), bounded only by entry counts per stream (2,000 a trace, 1,000 traces an index).
  Only a purge erases a session's traces sooner (`usecase/purge_session.go`), and the default retention never purges.
  - **Measured.** ST-9's soak on an m8g.2xlarge (main ea2bd5e5, Valkey 7.2): 50 sessions at once of the care app on a
    200 ms stub model, back-to-back passes of 20 turns. Valkey went from 1.3 MB to 7.53 GB in the first hour and to
    14.12 GB in the second, then held at 14.2 GB and 1.62 M keys. It holds there only because the soak's settings
    purge each session about 2 h 10 min after its last turn (idle close 10 min, archive after 1 h, purge after 1 h),
    and the purge erases its traces.
  - **Per turn** (MEASURED from the 298 pass reports and Valkey at 19:18Z, devops): about 86,000 turns and 4,300
    sessions an hour once steady, every turn answered. About 9,300 sessions live in the store (their purge window)
    hold 14.24 GB: about 1.53 MB a session, 76 KB and 8 keys a turn, about 131 MB a session-hour at the soak's
    1,720 turns a session-hour.
  - **What makes it up** (MEASURED, sampled; names and attribute keys only). 93% of the bytes are the per-trace
    streams (1.52 M keys, 13.2 GB); the session and agent records 1.8 GB; the indexes 0.3 GB; the kernel's own
    keys 0.25 GB. Of the trace streams, by a 5,000-key sample:
    - 82% of the keys and 45% of the bytes are lone HTTP request spans: one entry, each about 4.8 KB, most of it a
      stream's node and not its span (`arbor.http.ledger.read` 54% of them, `messages.post` 16%, `costs.read` 15%,
      `exchange.get` 13%). Each is a trace of its own, since a post's turn is a linked trace, not the same one.
    - 12% of the keys and 48% of the bytes are turns, 30 entries or more, about 35 KB each. 62% of a turn's entries
      are `arbor.ephemeral.call` (about 15 a turn) and `arbor.store.query` (about 8).
  - **Against a real deployment** (INFERRED from the per-turn figure). A person's chat turn a minute is about
    4.6 MB a session-hour, so a node with 50 people busy at once writes about 230 MB an hour and holds about 5.5 GB at
    a 24-hour retention. A workload that is not a person (schedules, actors talking to actors, an eval run) can run
    at the soak's rate: 50 sessions would hold about 158 GB at 24 hours. Neither number has a ceiling the operator can
    set, and the store is the kernel's own Valkey. When it fills, the kernel's streams and leases fail with it (with
    no `maxmemory`, the box's memory; with an eviction policy, the kernel's keys are evicted beside the traces).
  - **The default's bound.** A session's index of traces is capped by count (1,000, `MaxIndexEntries`) and each trace
    by entries (2,000), so without a size read a session's traces are bounded by count only: 1,000 traces at the
    measured mean of 8.7 KB is about 8.7 MB a session, plus its records (at most 5,000 entries, a measured mean of
    93 KB). The worst case (1,000 traces of 2,000 entries) has no useful ceiling, which is why the instance's own
    bound below is the cure and not a lower count.
  - **Cure** (the coordinator's word, 2026-12-13, on 1 to 3 and A; no store change before it):
    1. The trace store gets an address of its own (`--trace-redis`, default the ephemeral store's), so an operator
       can give it `maxmemory` with `allkeys-lru` while the kernel's instance never evicts. A node whose traces share
       the kernel's instance warns at boot.
    2. The default retention goes from 24 h to 6 h. A trace is read while a turn is being looked into, and a day-old
       turn is still in its ledger.
    3. A trace trimmed off its session's index is deleted with it, not left to its TTL. Today the index's trim
       orphans the older traces' streams.
    - A. The kernel is never telemetry's victim. Spans and records reach the store through OTEL's batch processors,
      off the commit path, so a trace write cannot fail a turn today. But a failed write is counted nowhere and is
      logged once per failure. The cure counts it on a metric, logs it once per interval, and adds a test that a
      refusing or hanging trace store leaves a turn's commits alone.
    4. The second pull request (the coordinator, 2026-12-13). The fleet store alone filters; the OTLP exporter and
       the node's in-memory store keep every span.
       - It keeps an `arbor.http.*` span for any status from 500, whoever asked, and for 400 to 499 only when the
         caller's credential was verified (`identity.authenticated`), so a trace id handed out resolves. A 4xx to
         no verified credential is never written.
       - It leaves out a turn's leaf `arbor.ephemeral.call` and `arbor.store.query` spans unless they failed or ran
         10 ms (`telemetry.LeafCallThreshold`). Their parent carries the left-out calls' counts and summed duration
         (`arbor.trace.dropped.*`).
       - `--trace-store-detail` keeps everything.
    No per-session byte cap: it needs a size read on every write, and the instance's own bound does the same job.
  - **Measured after the cure** (MEASURED, devops, 2026-12-13): an hour at ST-9's load on `main` fcb9b27d, with the
    shipped trace defaults (6 h, the filter on, traces on the kernel's instance, no outside issuer, since the fake
    issuer is test code). 99,000 turns, every one answered, nothing stuck.
    - Valkey held 2.88 GB and 204,000 keys at the hour, against 7.53 GB and 835,000 keys for ST-9 at the same age:
      62% less memory and 76% fewer keys.
    - The trace streams were 1.97 GB, about 20 KB a turn against 71, and all of Valkey about 29 KB a turn.
    - The lone request streams are gone: 3 of 500 sampled hold one entry, against 82% of the keys before. A turn's
      stream holds a median of 15 entries.
    - Ephemeral calls kept fell from 740 in 50 turn streams to 7 in 500, and the parents carry the dropped counts.
    - At this run's purge window the same load would settle near 6.2 GB (INFERRED, 2.88 GB × 2.17 h), against
      14.2.
  - **The default's bound, from the measure** (INFERRED). With no purge, traces live their 6 h:
    - at the soak's rate (an automated workload) about 17 GB for 50 sessions;
    - for 50 people at a turn a minute, about 0.5 GB.
    A fleet bounds the first with `--trace-redis` and the instance's `maxmemory`. The session index's cap of 1,000
    traces is not reached at this load (a trace a turn, 20 turns a session), and at the measured 13 KB a trace it
    bounds a session near 13 MB, so lowering it would save nothing measured: it stays.
  - **What is left** is the records' footprint, a row of its own below (P3).
  - **Closes when** criterion 8's rerun (on `main` after `store-fixes` merges, at the shipped defaults) is clean.
