# Arbor bugs

Every open defect, gap, hygiene row, test gap and question: what is built and wrong, or built with a hole a user can fall into. Clear these without losing the features, which are in `docs/roadmap.md`.

Open, counted from the rows below across the whole file: **0 open P1, 18 open P2 and 70 open P3**, and 1 with no priority in its label. A row's priority is the first one its label names (its leading parenthesized notes and bold spans); `TestTheBacklogsCountLinesAreTheirRows` (tests/shipped) holds this line to the rows.

Split from `docs/tasks.md` on 2026-11-20 (the owner, through the coordinator): defects, gaps and hygiene in `docs/bugs.md`, features, programs and decisions in `docs/roadmap.md`, closed rows word for word in `docs/tasks-history.md`. Each row keeps its id (`K-n`, `ST-n`), its words and the heading it sat under, so a link to a row resolves by its id in one of the three.

Every row opens with its triage (owner and the main session, 2026-11-08): a priority,
P0 (breaks a promise the kernel makes, or leaves a failure unexplained; fixed before the
next feature program), P1 (the foundation's proof and its known holes), P2 (real, not
urgent), P3 (later, or when a use case asks); and a type, bug (built behavior that is
wrong), gap (a built feature with a hole a user can fall into), feature, hygiene (tests,
documents, code shape), decision or deferred. A row that bundles a design's left-outs
carries the priority of its most pressing item and names it. The order inside a
priority is not meaningful yet. The P1 program is `docs/2026-11-08-plan-defects.md`; its review (R1, `docs/2026-11-08-report-refactor-review.md`, 2026-11-08) added the rows that cite it; the fourteen promise breaks it found were fixed the same day (`docs/history.md`, "The review pass").

## Across the layers (the backlog's opening rows)


## The kernel

- **K-87 P3 gap (K-86's remainder, 2026-12-14; `backend`).** **A configured node id shared by two live processes
  is not detected.** `--node-id`, `ARBOR_NODE_ID` and dev's `dev-<project>` are taken as given, so K-86's overlap
  remains for two processes started with one. Two cures, neither built: (1) a boot presence check, a lease-like row
  per node id renewed with the node's leases and refused to a second live process, a store change for the store
  branch after `store-fixes`; (2) detection in the runtime alone: on a commit refused stale, read the actor's row,
  and if `lease_holder` is this node's id while the epoch is none this process claimed for that actor, another live
  process carries the id (a different id's claim would have changed the holder; this process's own re-claims and
  re-hosts are epochs it minted), one error line an episode naming the id. (2) reads only the holder and epoch every
  store keeps and the epochs the node already holds per resident, so it is sound on memory, SQLite and Postgres
  alike; S. **(2) is built with the first store branch after `store-fixes`, before (1)** (the coordinator,
  2026-12-14: a read on every stale refusal changes the path the stress nights count, for a misconfiguration
  neither of the owner's first two uses, both single node, can hit). The operator note owed: a node id must be unique among live processes; two sharing one show as turns
  refused `conflict.stale_epoch` with no other node in `lease_holder`, an actor's epoch climbing turn after turn, and
  turns that start again without finishing.
- **P3 cost (2026-11-23, the coordinator's review of pull request 681; `backend`).** **A fork reads each actor's state at its
  point by walking that actor's ledger back from its head** (`domain.ActorStateAt`, pull request 681) until it meets a
  state note at or before the point: an actor that never notes a state (an echo, a root that only calls tools) walks its
  whole ledger, and so does any actor of a fork far behind a long-running origin. RAN (a measure-tag probe, the machine at
  load 2.7 to 4.6, not quiet): one session of 90,003 rows, two actors whose steps noted no state, every actor's read at
  an early point and at the head alike, 0.68 s on memory, 0.47 s on SQLite, 0.44 s on Postgres. Correct, and a fork is
  an explicit act, so left as it is for now. The cheap forms: a read bounded from the point backward rather than from
  the head (the stores' backward page from a position), or the state at a point carried on the step's note as S2
  carries the activity (the next store branch's option B shape). The probe is `backend`'s, to land with the cure.

- **K-78, P2 bug (2026-11-20, found by K-42's ruling 4; `backend`; the cure on the store branch).** **Built on `store-fixes`, PR 500 (`session_app_partition_created_idx`); closes when the branch merges to `main`, still open on `main`.** **On SQLite with no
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
- **P3 question (the inbox cap's probe, 2026-11-15; for the coordinator).** **A kill of a child that never read N
  messages from its parent writes N bounces into the parent's inbox, past the cap**, on all three stores: a full
  child inbox can double its parent's. The cap is the client door's by the model, and a bounce is a platform
  message "bounded by the step" (`domain/bounds.go`); whether a kill's bounces should be bounded is not said.
- **K-50.** **P3 gap (found by `backend` writing the same plan, 2026-11-15).** **No TLS and no credentials on the node's
  Redis client:** it reaches only an unencrypted, open server (`goredis.Options{Addr: addr}` and nothing else; the
  `redis:<addr>` spec has no place for a user, a password or a certificate). Before any fleet deployment; not built in
  ST-16; it touches the configuration and the secret plane.
- **P3 hygiene (the explorer's closing orderings, ST-12, 2026-11-15; `docs/wake-path.md` §9; classed by the
  coordinator).** **What the closing explorer left.** (a) A terminate to a parked actor makes it closing in the
  same write (every producer comes to `TerminateSubtree` or `terminateBy`), so the terminate clause of
  `domain.ParkHolds` is a defence no path reaches today: not wrong, not removed (the SQL stores carry the same
  rule; a removal rides the next store change after the milestone). Wanted: a contract case per producer (a
  terminate to a parked actor, a commit's terminate send to a parked target, a session's terminate) asserting
  closing in the same write on all three stores, if none exists, and the comment on `ParkHolds` saying so. S.
  (b) Not made by
  the explorer, so the table is silent there: a kill, a session's terminate, the sweeper's terminate, a closing
  parent with children, a terminate during a held call. Closed without a task: a lost terminate notice for an
  idle resident waits the idle hold and a poll, as any message does (W1), by design (§9.6). Done: the walk's
  residue rule accepts a shutdown's cancel as it does a lapse's, narrowly (the shutdown cancelled the turn's
  context before the overlap, and the overlapped turn committed nothing), held by a pinned ordering
  (`runtime/wakewalk_shutdown_test.go`).
- **P3 gap (found by pull request 272's first run on a runner, 2026-11-15; older than it; measured in
  `docs/2026-11-15-report-typed-stream-read.md`).** **A typed stream binding's read grows with the session's
  delivered history.** The read walks the actor's earlier rows until the first the binding carries: worst measured
  1.4 s a pump read at 12,000 delivered rows (139 ms at 1,200) when no earlier row is carried, linear in the rows
  walked. No shipped path makes one (the store's stream bindings for exposed roots are untyped; every typed binding
  in the product targets an actor), so it is P3. The tripwire is `TestNothingMakesATypedStreamBindingUnannounced`
  (`internal/boundaries/typed_stream_test.go`). First step for whoever ships a creator: the search run as one
  statement per chunk (244 ms where the search took 1,386 ms at 12,000 rows, still linear), with its kept and
  generic plans checked, before it ships.
- (triaged 2026-11-16 (tsar): down to P3) **K-7.** **P3 gap in the stress harness (2026-11-13).** **Built on `store-fixes`, pull request 583 (held calls modelled, a kill during one generated, two invariants; generator 8); it closes when the branch merges to `main`, still open on `main`.** **A kill during a held call is not generated: the harness does not
  model held calls** (a step that holds a call, its answer, a kill between them). It is the second half of
  `docs/2026-11-12-plan-quality.md` Q2 and is built with it.
- (triaged 2026-11-16 (tsar): down to P3) **K-11.** **P3 gap (found fixing the terminate to a closing child, 2026-11-13; its reader is the Activity view).** **The step
  that terminates does not say what it closed.** A commit whose terminate closes a subtree writes, in one write, what
  it consumed, its step, then one `message terminate` row per actor closed, each from that actor to itself with
  reason `terminated`, in subtree order. The step's own row and its notes name none of them, the sender's own ledger
  does not, and no terminate row points back at the step: a person reading the ledger can tell why seven actors
  closed only from where the rows sit and that they share a write. What a step did is computed when it is written
  and read off the row, so this belongs on the step as a note (as `arbor.labels` and `arbor.bound` are): the actors
  this step's terminate closed. When built: the three stores, a contract case, and an entry
  under `docs/console-handoff/`.

- **P3 hygiene.** **The S3 store's contract suite against a real endpoint** (F4): it runs against
  gofakes3 under the integration tag; a switch in `store/s3/artifact_integration_test.go` would point
  it at MinIO or S3 when one is at hand.
- **P3 gap.** **Built on `store-fixes`, pull request 586 (the erase's erasing mark, `Sessions.MarkPartitionErasing`, the 45th method); it closes when the branch merges to `main`, still open on `main`.** **A session opened in a partition while it is erased is not erased** (F5): the erase
  lists, refuses while one runs, then purges; one opened mid-erase survives.
  **Narrowed 2026-11-21 (`cli`), not closed.** The erase lists, refuses a running session, purges, and repeats until a listing is empty (at most five rounds; past them `conflict.partition_opening`), so a session opened and ended during the erase is purged too. It cannot be proven closed: an open in a non-exclusive partition passes its checks (`partitionRefusal` does nothing there) and writes its row later (`Coord.CreateSession`), so one admitted before the last empty listing and written after it survives (`TestErasePartitionKeepsASessionWrittenAfterTheLastListing` pins that, to flip with the cure). The cure is an `erasing` mark on the partition that the open checks in the transaction that writes its row: a store change, for the store branch's next batch (the coordinator, 2026-11-21).
- **P3 gap (found closing W8, 2026-11-13; older than it).** **Activity's figures keep a session's first 10,000
  steps of the two-day window, where its own comment says the newest** (`usecase/activity.go`, `ActivitySteps`; the
  store's read cuts from the low end, by commit time before 2026-11-13 and by position since, which is the same end).
  A session with more than 10,000 steps in two days has its latest steps left out of the day's spend and turns, the
  ones a reader of today's figures wants. Wanted: the cut keeps the highest positions, with a test past the limit.
  **Built 2026-11-21 (`backend`, branch `store-activity-newest-steps`, into `store-fixes`).** `SnapshotQuery.StepLimit` keeps the highest positions, still read in position order, on every store and in `StepsOfRows` (the contract case `StepsAreReadByPosition`, past the limit, with and without a window, and on a ledger page); `session_steps` chooses the newest keys first and joins the blobs of those alone. The limit is a field (`EnvViews.ActivitySteps`, `ReadView.MaxSteps`; 0 = 10,000) so the use cases' tests use 5. `view/sessions` (`ReadView.sessions`, the same limit) had the same defect and is fixed too. **After that merge (the coordinator, 2026-11-23):** a figure the bound may leave short says so, a `truncated` mark read off a session's snapshot coming back full (its steps at the limit), with a console-handoff line. A cure in `usecase` that read the actors' ledgers back from their heads was built on pull request 667 and taken out of it, since the store's cure makes it a second read.
- **K-17.** **P3 gap (P2 until 2026-12-12, accepted by the coordinator: what remains is three Go statements' young-plan cells, `v_due_work`, the session read #d69248 and `session_head`, beside K-22 and K-24, already P3; P1 until 2026-11-19, when the owner moved it; what remains is K-72 and K-24) (found by the blob join and the survey, 2026-11-13; cured for the procedures 2026-11-13; `docs/read-write.md`
  §4.6, *A plan made young and kept*).** **A plan a connection makes while its tables are a page each, after an
  `ANALYZE`, is sequential scans, and the connection keeps it while the tables grow.** Every cached plan: plpgsql's
  statements, foreign-key checks, and every statement pgx prepares. Measured before the cure: the pump's read 0.40 to
  0.46 s at 100,000 bodies (fresh 0.9 ms), a heal 100 rows behind 2.5 to 3 minutes, an actor-ledger page 4 minutes; on
  a node with autovacuum at its defaults the window was the first two minutes. The coordinator chose the procedures'
  setting (candidate (a)): every plpgsql procedure of `002_procs.sql` that reads a table carries `SET enable_seqscan =
  off` (49 of them; held by `TestEveryProcedureThatReadsATableRunsWithSequentialScansOff`), which reaches the
  functions they call and the foreign-key checks they fire. The survey's list (`youngPlanRed`) went from 249 cells to
  69 (a commit's path 63 to 7, the pump, the heal and the sweeper 17 to 8, the claims and the poll 15 to 8, the ledger
  reads 15 to 9, operator views 6 to 6, the rest 133 to 31); the quiet and outage figures stayed as built. What
  remains: the Go statements (17 cells, the P2 row below), the cells no index serves (the rows below, 38 cells red
  after an `ANALYZE` of the grown database), and choices by cost with scans off that a young plan keeps (a walk of a
  whole index: `commit_step`'s check of what it consumes (closed 2026-11-14, below), the `_subtree` of `_terminate_by`, `_terminate_subtree` and
  `kill_subtree`, `outside_since`, the sweeper's page, `_maybe_close_session`'s two outbox reads, `_remove_rows`'
  deletes, two of the fork's), listed with their plans in §4.6; and the pump's page (its own P1 row below).
  **Measured 2026-11-17 (the survey's whole grid, `ARBOR_PLAN_SURVEY=full`, load average 5.12 at the start and 3.89 at
  the end of its 68.6 s; a development machine; `docs/2026-11-17-report-young-plans-remaining.md`).** No cell of
  `youngPlanRed` changed. 60 cells are red on the whole grid (480 statement-state cells read): Go statements 14 cells
  (12 statements; 11 analyzed young, 3 with no statistics), no index serves it 20 (10 statements), a choice by cost
  with scans off 21 (16 statements) and the pump's page 5 (2 statements; K-18, accepted). 22 of the 60 are red on the
  held connection alone, the plan a connection kept (Go statements 8, a choice by cost 13, the pump's page 1, no
  index serves it none); the other 38 are red on a fresh connection or after an `ANALYZE` of the grown database too.
  The held connection's Go statements read the table whole: `agent` 2,022 rows (4,044 for `v_session_forest`),
  `message` 9,868, `write_end` 17,995 for 365 returned, `session` 404, `binding` 2,024, `outbox_event` 8,128 (no
  statistics). The text above said 17 Go cells; K-25's procedures took some out. Not measured: any cure of the 22.
  **After K-23's build (2026-11-17).** 41 cells are red on the whole grid, 7 of them on the held connection alone
  (counted from `youngPlanRed`): `actor_ledger_page`'s two (K-72), `_maybe_close_session`'s two (K-71), one of
  `fork_session`'s (K-70), `ledger_since_rows` and `_stream_backlog_undelivered`'s page. 6 Go cells remain, each red on
  a fresh connection too: `v_session_forest` in both states (K-22), `v_due_work`, the session read #d69248, the
  partition count (K-24) and `session_head`.
  **The stale pass (2026-11-20).** K-72 is closed (pull request 473) and K-24 and K-22 are P3, so what remains is the Go statements' cells and the pump's page (K-18, accepted).
  **`session_head` green (2026-11-22, `backend`).** Its cell is gone: the head is the session's newest `write_end` row, one backward probe of that table's only index in every state (one read; the full survey, `ARBOR_PLAN_SURVEY=full`). Every writer of a session position records its end there (`TestEveryWriteOfASessionPositionRecordsItsEnd`, over the procedures' sources), and the contract suite checks the heads after every case (`requireSessionHeadsAfter`).
  **A fourth statement (2026-12-14, `backend`, the coordinator: P3, accepted):** `SessionSnapshot`'s session read over a
  page of sessions (`#12ff4e`), analyzed young, on a fresh connection.
  - With young statistics its plan is a near tie between an index scan of `session_pkey` and a sequential scan of the
    session table. The index's height decides it, set by when dead index entries are taken back (`docs/flakes.md`,
    2026-12-14).
  - A real young node pays a sequential scan of its session table on a page view: microseconds at these sizes.
  - It lasts only until autoanalyze gives the table real statistics, past 50 rows plus 10% of it, so about a node's
    first 50 sessions. After that the index is chosen (analyzed grown: 9.84 against 18.61).
  - The survey takes the cell's colour from the measured height (`sessionPkeyHeight`) rather than holding one colour.
  - A store change was not worth a restart of the count for this cost (the coordinator).
- **K-21.** **P3 gap (the same survey; P1 until 2026-11-17, when the owner accepted it as it is).** **The sweeper's chunk match reads every agent.** `_stream_backlog_undelivered`'s match
  statement (`SELECT c.pos, c.kind, c.for_whom, … a.session_id AS sid, p.pa…`, cells "no statistics", "analyzed young"
  and both VACUUM-mid-seed states): a hash join over a walk of `agent_pkey`, 2,022 rows, where the chunk's few agents
  could be probed by key (a choice by cost, every state).
  **Measured 2026-11-15** (the same proposal, item 5): 0.6 to 1.0 ms at every size, bounded at 100,000 actors;
  it reads one whole table, a different one by cost, at 100 to 10,000. Two planner settings on a copy read 5
  rows a table. S, small benefit: proposed to be accepted as it is and moved to P3. **Accepted as it is and moved to
  P3 by the owner, 2026-11-17.**
- (triaged 2026-11-16 (tsar): down to P3) **K-22.** **P3 gap (the same survey; operator and console reads).** **`v_session_forest` and the ledger's step rows read in
  proportion to the database.** `v_session_forest` (`SELECT agent_id, depth FROM v_session_forest WHERE session_id =
  $1`, both states: its recursive CTE walks every root, a `Seq Scan on agent` of 2,022 rows, a Go statement); the step
  rows the ledger reads share with the claim's resume steps and the snapshot (`SELECT t.agent_id, t.epoch, t.step, …`,
  both states: `turn_step_pos_idx` walked over 8,222 of 9,866 rows after the grown `ANALYZE`, from `LedgerSince` from 0
  and the snapshot's steps; on the commit's path the resume steps are red only kept young).
- **P3 gap (the same survey; rare paths).** **A fork copies by whole-table reads, a delete checks `message.to_agent` by
  a scan, and the general backlog statement walks every agent.** `fork_session`'s eight statements (both states: the
  `INSERT INTO actor_ledger … SELECT` a `Seq Scan` of 31,907 rows; the `INSERT INTO outbox_event` and `INSERT INTO
  turn_step` copies, the meter's `jsonb_object_agg(k, v)`, the positions' `SELECT p, bool_or(h)`, all by
  `outbox_event_pkey` or `turn_step_pos_idx` over the whole table; `SELECT x.id FROM binding x WHERE x.id IN (SELECT
  value FROM jsonb_each_text(v_bids))` over `binding_pkey`; `UPDATE agent a SET ledger_head` over `agent_pkey`; `v_term`
  over `message_pkey`): no index by session on `actor_ledger`, `turn_step` or the outbox; `_remove_rows`' foreign-key
  check of `message.to_agent` on a delete (both states: `Seq Scan on message`, 9,623 rows: no index of `message` by
  `to_agent` alone, so the setting's penalty leaves the scan); `_stream_backlog_general` (both states, no caller: a walk
  of `agent_pkey`).
- (triaged 2026-11-16 (tsar): down to P3) **K-24.** **SQLite's half built on `store-fixes`, PR 506 (`PRAGMA optimize` at open and every 6 hours, the owner's yes 2026-11-20); it closes when the branch merges to `main`; Postgres's half stays as the row says.** **P3 gap (from the young-plan exposure, 2026-11-13; not to do now).** **A node refreshes statistics itself** (an
  `ANALYZE` of the kernel's tables after its first minutes, or when a table has grown past a factor since): it would
  shorten the window of a plan made young; it removes nothing, since a connection planning before it still keeps
  what it made, and autovacuum behind (§4.6) is the case it would help.
  **Added 2026-11-17 (K-23's build; `docs/2026-11-17-report-k23-cure.md`).** Plans a fresh connection makes for the
  call's values on young statistics, which K-23's cure does not touch: (1) eight statements were slower under
  `cache_describe` than under the old mode's kept plan, across separate runs of a harness that never analyzed after
  its growth, the artifacts module's `DISTINCT ON (kind, name, scope)` first at 164 ms against 2.8 ms; in each a fresh
  generic plan was as slow. (2) The partition count (`SELECT s.partition, count(*)…`, #8239e5, analyzed young)
  widened from red held to red held and fresh: a sequential scan of `session`, 404 rows of 404. (3) The kept-equals-
  fresh test's three exceptions, slow on a fresh connection too (3 to 7 ms against 0.05 to 0.09 ms for a fresh
  generic plan): `quality_grade`, `quality_counts`, `schedules_run`. A node's own `ANALYZE` after growth is the
  cure this row names.
  **Added 2026-11-18 (K-73, pull request 448).** An index-only scan needs the visibility map as well as the
  statistics. The Sessions view's ended counts are an index-only scan of `session_app_ended_idx`. With autovacuum off
  and no VACUUM after 100k inserts it read the heap for every row, and the index gained nothing (93 / 83 ms at 20% / 5%
  live, the same as without the index). After a `VACUUM` it read none (54 / 35 ms). A node's own upkeep, if this row is
  ever built, would cover `VACUUM` of an insert-only growth beside its `ANALYZE`.
- (triaged 2026-11-16 (tsar): down to P3) **K-28.** **P3 gap (the pump's page's report, 2026-11-13; a test store).** **The memory store sorts and walks the whole outbox on
  every stream read** (`StreamBacklog` clones and sorts every session's rows and walks the session's rows for each
  binding's prev, delivered rows included). It is the test store, so the cost is test time on every push; cure when
  next touched (per-actor structures and a prev kept apart).
- (triaged 2026-11-16 (tsar): down to P3) **K-29.** **P3 gap (the young-plan survey, 2026-11-13).** **A survey cell is red per push and green on the whole grid**
  (`commit_step`'s `SELECT coalesce(array_agg(x ORDER BY …` over its sends): a probe changes the plan the held
  connection keeps, so the per-push subset is not exactly a subset of the grid. The likely cure is a connection per
  probe in the per-push run; its cost (connections made, time) to be stated before it is built.
- **P3 gap (found measuring the heal's statement, 2026-11-13; `docs/read-write.md` §4.6).** **The general, the pump's
  and the sweeper's statements join the chain back to the page**, which the planner may make a nested loop over the
  chain for each page row when the page is estimated small (its limit a parameter): about 0.3 ms a page of 100 in the
  heal's case before its statement stopped doing so; the pump's bursts may pay the same, not measured apart.
- **P3 hygiene (found removing the look-alikes, 2026-11-13; to convert later).** **Two plan tests EXPLAIN the store's
  own statement with its arguments bound, not the plan a node's connection keeps.** None of `store/postgres`'s plan
  tests (and no module's or plane's Postgres test) EXPLAINs a look-alike written out with literals any more, but these
  two read only the plan made for their arguments (a custom plan), never the generic one pgx's prepared statement
  settles on after five executions: `TestActorLedgerReadProbesTheActorsOwnRows` (`store/postgres/actorledger_plan_test.go`:
  `EXPLAIN (ANALYZE)` of `ActorLedgerQuery` four ways; asserts the entries read, no `Seq Scan` of any table, no table
  node reading more than the actor's 15 entries and 8, and `message_processed_pos_idx` in the plan) and
  `TestStepReadsSeekAnIndex` (`store/postgres/steps_plan_test.go`: `EXPLAIN` of `StepsQuery` and `StepRowsQuery`, four
  reads; asserts `turn_step_pkey` (or `turn_step` at the tip) in the plan and no `Seq Scan on turn_step`). Wanted: read
  the plans the store's own connection runs (auto_explain on the store's pool, as
  `TestMeasurePostgresActorLedgerRead` does), first execution and eleventh. (Measured for the actor ledger: the first is
  custom, the eleventh generic, with the same access paths at 800 to 1,000,000 rows.)
- (triaged 2026-11-16 (tsar): accepted, to build) **K-32.** **Built on `store-fixes`, PRs 497 (d: SQLite's age-bounded read takes the `prev` shortcut, about 27 to 2.6 ms) and 499 (a: `StreamQuery.Skip`, a sweep reads past a dead stream); closes when the branch merges to `main`, still open on `main`.** **P2 gap (found measuring the outage shape, 2026-11-13; `docs/read-write.md` §4.6).** **A backlog read that returns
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
- **P3 gap (found giving a tail's heal its own statement on Postgres, 2026-11-13; `docs/read-write.md` §4.6).**
  **A backlog read of every session with delivered rows included is a query no caller makes and every store
  answers.** `StreamQuery{Session: "", Delivered: true}`: the memory store and SQLite answer it with rows, and on
  Postgres it is the one combination that still reaches `_stream_backlog_general`, the reference statement, whose
  plan is not asserted and walks the outbox. Refusing it on Postgres alone would make the stores differ, so it is
  answered there too. Wanted: the refusal in the domain, checked once before any store is reached (a `StreamQuery`
  with no session and delivered rows is not a query the model has), with a contract case that no store is ever asked
  it; the reference statement is then reached by its comparison tests alone.
- **K-79, P2 gap (2026-11-20, found by K-34's plan tests; `backend`; a store fix for the store branch's next batch).** **Built on `store-fixes`, pull request 587 (SQLite's read past a head visits only what it returns); it closes when the branch merges to `main`, still open on `main`.** **The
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
- **P3 gap (measured 2026-11-13; `docs/read-write.md` §4.6, §9 question 4).** **Outbox rows no stream carries stay
  in the backlog for good.** A root that is not exposed (no stream binding) sending to the outside, not for no one,
  writes a row that no stream binding matches; nothing marks it delivered, so an index of undelivered rows keeps it
  for good, and the sweeper's read meets every such row on every tick, in proportion to their number (on SQLite about
  40 µs for each session that holds them plus about 1 µs a row: 1.65 to 3.0 ms for 500 of them at 9,000 positions,
  against 20 to 67 µs with none, the same with the sweeper's index by position). Real runs of the load test show none (1,000 and 4,000 outbox rows, none undelivered, on SQLite and
  Postgres). What would trigger the work: the backlog the node reflects staying above zero with nothing deliverable.
  The cheap cut, the sweeper keeping in the node the position below which it found nothing deliverable, is not safe
  in a fleet: a stream binding written later, by another node's commit, can make an old row deliverable, and the
  remembering node cannot know; it must not be proposed again without an answer to that. The alternative is the
  commit writing such a row as needing no delivery, which has the same question inside the store, where the
  transaction that writes the binding can answer it.
- (triaged 2026-11-16 (tsar): down to P3) **K-44.** **P3 defect (`backend`, later; found 2026-11-13 by console ask Q1's fixtures).** **An archive cut twice from one
  session is not byte-identical**, so a case's prefix hash differs between two captures of the same point, and two
  cases cut from the same prefix may never share a file (`usecase.ArchiveFile`, `archive/`; the fixtures zero the
  `prefix` field in `web_fixtures_test.go`). It also means an archive's hash cannot tell that two archives of one
  session are the same. The first question: what differs between the two files (a timestamp in the header, the order
  of the rows, or the compression)?
  **Answered 2026-11-23 (`backend`, RAN: the flake of `TestQualityEntitiesThroughTheRoutes`, run 45148406797, both
  archives gunzipped and diffed field by field).** Not the header, the order or the compression: the archive's
  contents. `domain.Archive.Prefix` kept the actors and the bindings "as they are", so a prefix carried each binding's
  live delivery cursor (11 and 15 for one cut at 11, the only difference in that run) and each actor's live state,
  status, epoch, turn count, meter and last turn. Pull request 681 gives each actor its state at the head (a P1: the
  state was also what a replay started from); pull request 686 cuts each binding's cursor at the head (exact for a
  fork, `PlanFork`'s `mapCursor`). **Left:** the actors' other fields, still copied live. A fork and an import rebuild
  them from the rows at the point, so only the bytes, and so a case's digest, can differ between captures before and
  after the session ran on (the coordinator's class: bytes, not contents). The cure: `Prefix` writes those fields as
  the fork's plan would read them at the head. **Sized 2026-11-23 (`backend`, READ; the coordinator: stays open):** an import runs
  through `PlanFork`, which rebuilds epoch, turns, meter and lease from the rows but still reads each actor's live
  status (closing or closed, with "terminated by the point") and closed position, so normalising those fields in
  `Prefix` would not be exact: the cure is `PlanFork`'s per-actor derivation as a shared function both call (M,
  inside the fork planner). A prefix also keeps the actors spawned after its head, which `ForkCopies` would drop:
  bytes too. Left until a case's duplicate digest matters.
- **P3 hygiene.** **An end needs an Agents reader, which only tests lack.** The script loader's
  `Options.Agents` and the loop's `Config.Agents` are nil only in the build's loaders
  (`builder.go`, `cli/build.go`, which run no turns) and in tests; `behavior.go` wires the
  coordination store into both on every node, so a declared root's end with neither is an
  `internal` error rather than a silent end of the root alone. (`script/effects.go`,
  `loop/endsession.go`, 2026-10-10.)
- **P3 hygiene.** **`LedgerEvents` stays on the kernel's store** for park facts and the loop's fork
  and spawn facts; three methods sit where they are least wrong (`SetCaps`,
  `TerminateSession`, `AppendEvents`). (`docs/2026-10-04-design-kernel.md` 3d;
  `docs/2026-10-04-design-catalog.md` §5 5a.)

- **P3 gap (held calls, 2026-11-14; `docs/held-calls.md` H5, its "Left").** **Built on `store-fixes`, pull request 582 (`Message.IfLedgerHead`, refused `conflict.actor_moved`); it closes when the branch merges to `main`, still open on `main`.** **An answer posted while the call's
  timeout decides it can land and be dropped.** The door reads the steps since the hold, then inserts; a decision
  by the timeout wake committed between the two lands the answer (202) and the loop drops it as stale. Closing it
  needs the door's read and the insert in one store transaction, or the insert refusing a message to a call whose
  record a later step cleared: a store change: the second, built on the branch.

- **P3 hygiene and gap (2026-12-17, ST-21a part two: the consistency checker's open items after pull request 906;
  `backend`; `docs/2026-12-16-design-consistency-checker.md`).** **What the first pull request left for its second.**
  The four modules not yet checked: connections, coding, memory, artifacts. From the first review (all notes,
  unchanged by the fixes):
  - 11: the listing is re-read once per session checked (`usecase/check.go:357-377`) and every row counted again,
    so for small closed sessions over half the budget goes on the listing; hold the page across sessions in a
    call, or count only rows consumed.
  - 12: the budget undercounts (`:415-428`: `probes` counts one per ref, `hasState` makes up to 16 `GetSession` and
    32 `Stat` calls per ref; `module/check.go:39-49` counts ids, each costing up to 2 `GetSession`).
  - 13: a moved head drops this call's findings only (`run.findings[:mark]`, `:407-411`), so earlier calls'
    findings of the session come again, and the restarts have no bound.
  - 14: the cursor is not bound to the command's filters (`:100-110`); resuming with other `--app`, `--partition`,
    `--kind` or `--check` mixes two sweeps. Store them and refuse a mismatch (`req.invalid.params`, field `after`).
  - 15: a module returning the same `Next` with `Read: 0` spins inside one call (`:284-303`); refuse a `Next`
    equal to the `After` it was given.
  - 16: exit 1 is shared with every other failure (`cli/admin_check.go:224`, `cli/root.go:139-143`), and a
    finding's `internal.check_failed` reads as a node fault; a dedicated code and exit.
  - 17: the smaller points: the "per-actor keys not checked" entry for a purge with no actors; the strict residue
    body (`httpapi/check.go:62`) against `docs/model.md`'s "takes an erase's answer"; `DoResidue` with no sessions
    answers 200; `hasState` (`:456-459`) treats a purged origin as present.
  From the rechecks:
  - N1: the stress guard (`store/memory/stress_guard_test.go`, `setsConsistency`) finds a `Consistency:` key in the
    test function's own literal only, so a helper or `b.Consistency = true` passes it, and it covers one package;
    a string check on `Consistency` in every non-test file would hold.
  - N4: the stale phase's position is a count (`StalePos`), and a call re-attempted between two calls moves to the
    end of the owed list, so it can be read twice as well as missed.
  - N5: scope is partial: under `--partition` alone module orphans carry no partition and stay errors; schedules
    orphans carry no app and appear as warnings under `--app`; `orphan.module_failed` is not scoped.
  - N6: round-based re-reads multiply the cost: a session of N actors reads its ledger `ceil(N/15)` times, about
    12.5 million rows for 2,000 actors and 100,000 rows; counted, noted in `skipped`, not bounded.
  - N7: the blob probe is built whenever `Blobs` is set (`:522`), so `--check counters` still issues `Stat` calls,
    and `blob.unreadable` skips the `want` filter.
  - N8: the residue cursor binds the id list only, not `actors`, `app` or `partition`; `Blobs.List` and `GetSession`
    errors from the residue fail the call instead of becoming findings; the "no app" skip repeats on every page;
    a retryable error mid-CLI loses earlier pages' findings.
  - N9: `HasLiveGrade` (`module/quality/store/{sqlite,postgres}/live.go`) filters `run = ''` after the
    `(app, session)` index, so a session with many replay grades reads them all.
  - Deferred by the coordinator: the adaptive per-session actor batch (the fold's cap of 15 actors is fixed).
- **P3 gap (2026-12-18, ST-21a part two, task 4 of the checkers' brief: left out by the builder of pull request 952; `backend`; `docs/2026-12-16-design-consistency-checker.md`).** **The memory and artifacts modules' partition and app axis is not checked.** The session axis is (orphans, young, residue), but a purge or an erase of a partition or an app leaves the check nothing to compare the modules' partition notes, partition-scope artifacts and app-scope rows against. Not built because `domain.CheckResidueSet{App, Partition, Sessions}` does not say whether the set came from an erase or a purge: a purge also carries the partition, and partition notes and instances legitimately remain after a purge, so a check keyed on the set alone would flag every purge. The cure sits outside the modules: a field on the set, such as `Erased bool`, set only by the erase path in `usecase/check.go`, and `PartitionExists` (in the design, not yet on `module.CheckHost`) so a module can tell a live partition from a gone one. The store reads are small and need no new index (the sweeps already lead with `(app, ...)`). P3 because the session axis catches the rows a session owned, and the partition axis only matters after an erase that failed half way; M.
- **P3 gap (2026-12-18, ST-21a part two, task 5: left out by the builder of pull request 952; `backend`).** **The coding module's orphan tree under `--coding-home` is not checked.** The checker reads the workspaces' rows, approvals and waits, so a row with no session is found; the case it cannot see is a tree on disk whose row is gone and whose session is purged. A tree's path is `clones/<app>/<short session>-<name>-<digest>`, and mapping a short session back to a session id needs the coding runtime's own naming (`module/coding/treesweep.go`), which the checker's task could not touch. The node's start already runs `sweepTrees`, which catches a tree by its actor file; the unseen tree is the one with no actor file left. Cure: a check in the coding module that lists the clones directory through the same naming `treesweep.go` uses and reports a tree no row claims, a finding and never a removal; S to M.
- **P3 gap (2026-12-18, found reading main's pull request 956 against pull request 952; `backend`).** **The coding checker does not yet know `coding_call` and `coding_owed_destroy`.** Pull request 956 (on `main`) added the two tables. A `coding_call` row legitimately outlives a closed workspace up to the prune, and an owed destroy outlives a purge until it is done or reaches its `ends_by`, so a checker that treated either as residue or as an orphan would report a healthy node. When the branch carrying 956 meets the checker (the next checker round that reaches the coding module, `module/coding/sessioncheck.go` and the store's `SessionsAfter`/`SessionRows`), the checker learns both: the rows are judged against the prune and against `ends_by`, and a row past its end is the finding. Until then the checker does not read them.
- **P3 hygiene (2026-12-18, pull request 952's rechecks, notes N1 to N3, and its builder's left-outs; `backend`).** **Small points of the four module checkers.** (1) Skipped scopes are counted twice across calls: when an artifacts call stops at its budget, the scopes it fetched past that point were already added to `Read` and are fetched again by the next call (`module/artifacts/check.go`, `read += k.Rows`). The safe direction (over-counting), so no behavior to change; a comment would do. (2) The per-app probes are not counted in `Read`: an app with no session scope costs a `min(app)` seek and an empty range probe each call, and the sweep crosses every such app before it fills a page. Bounded by the number of apps, never by rows; say so in the checker's document. (3) The order of apps differs between stores for mixed-case names: `min(app) WHERE app > $1` and `app = $1` use the database's collation on Postgres, while the memory store and SQLite compare bytes, so "Care" and "care" sort differently. Each store is consistent with its own order and no cursor crosses stores, so nothing is missed; the contract suite's apps are lower case and would not notice. (4) Artifacts: a session id that is a prefix of another with a character below `/` after it (`s1` and `s1-2`) can be reported twice across pages; not possible with `<placement>.<uuid>` ids. The memory inspector keys an app by session id per page, the same note. (The builder's N7 is not recorded in the notes this row was written from.)
- **P3 hygiene (2026-12-18, the rechecks of the environment-reference allowlist, the root-key identity rule and the node's secret names, pull requests 936, 938 and 930; `backend`).** **Test and guard gaps left open after the three secret-reading fixes.** All are notes the rechecks accepted as nits; none is a hole today. (1) `TestTheEnvironmentIsReadOnlyWhereListed` (`internal/boundaries/env_refs_test.go:105`) fails for an unlisted reader only: an entry whose file stopped reading the environment stays listed without complaint, a directory entry (`cli`) admits every file under it, and `os.ExpandEnv` and `syscall.Getenv`/`Environ` are not matched. Fail on an entry that matches no reader and add those three. (2) The coding module's env tests hand it a resolver built from `secrets.Env` directly, so nothing checks that `coding_module.go` gives it the node's chain (`deps.Secrets`); a regression to a bare resolver would pass. A root test that opens a workspace through a node with a counting `WithEnvLookup` and a `coding.repo` auth of `${UNLISTED}` closes it. (3) `domain.SplitReferences` (`domain/secrets.go`) and `secrets.ResolveRef` each decide what a reference is, from the same `envRef` and `secret:` prefix; a new reference form added to one and not the other would let a header part pass as literal text. A drift-guard test: for each form `ResolveRef` reads, `SplitReferences` marks it a reference. (4) `TestPlaceholdersAreExpandedOnlyWhereListed` sees only callers of `ResolveTemplate`; a consumer expanding `{app}` with its own `strings.Replace` is not caught. Flag the placeholder strings (`"{partition}"`) in non-test code outside `domain` instead. (5) `domain.RootKeyForm` (the root-key identity rule) does not fold a leading slash: `/kv/data/root` against a root `kv/data/root`, and the reverse, are misses the test documents; SSM names begin with `/` and many Vault clients accept either spelling, so a resolver that treats them alike is the embedder's alias class, but trimming a single leading `/` on both sides is as cheap as the trailing one. A pin folds once (`env/env/root` folds to `env/root`); no change, stated for the record. The embedder's duty (a resolver that aliases one secret under several paths must not serve the root key) is in `WithSecretResolver`'s doc and `docs/configuration-model.md` section 7.

## The standard library

- **P2 gap (2026-12-13, found reading for criterion 9, ST-17; `backend`; outside criterion 1's count, it rides with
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
### The loop

- **P3 gap (2026-11-22, the coordinator's ruling on PR 627; `backend`; left as it is).** **A lone `<|channel>` opener keeps the thoughts after it in the reply.** The control-token strip (`loop/ctltokens.go`) drops a paired `<|channel>…<channel|>` span from the reply into a reasoning item; an opener with no closer (a response cut short, a template that never closes the channel) loses only the token, and the model's thinking after it stays in the reply's text, journaled and sent back on the next request. Left so on purpose: guessing where the thinking ends would cut answers that are not thinking. A cure would need the provider to say the channel was open at the end (a finish reason, a stop sequence) and is not designed.

### The model gateway


### Resource modules


## The catalog and the directory

- **P3 hygiene (P2 until 2026-12-12, the coordinator: no app is near it, and `TallySessions` has landed since).** **Usage beyond one `FindSessions` pass** when an app outgrows it: an index on pinned
  revisions or a count kept at creation and close.
- **P3 hygiene (2026-12-17, from the rechecks of pull requests 930 and 936; `backend`).** **Four guards around
  secret references are missing.** (a) Nothing holds `domain.SplitReferences` to `secrets.ResolveRef` and
  `ExpandEnvRefs`: a new reference form added to one and not the others would let a header part pass as a literal
  (a test that, for each form `ResolveRef` reads, asserts `SplitReferences` marks it a reference). (b)
  `TestPlaceholdersAreExpandedOnlyWhereListed` sees only callers of `ResolveTemplate`, so a consumer that
  substitutes `{partition}` with its own `strings.Replace` passes (flag the placeholder strings in non-test code
  outside `domain` and `secrets`). (c) `TestTheEnvironmentIsReadOnlyWhereListed` fails for an unlisted reader but
  not for a stale entry (a listed file or directory that no longer reads the environment), and does not match
  `os.ExpandEnv`, `syscall.Getenv` or `syscall.Environ`. (d) No root test drives the coding module's resolver
  wiring (`deps.Secrets` in `coding_module.go`): the coding tests hand the module a resolver built from
  `secrets.Env`, so a regression to a bare resolver there would pass; a node with a counting `WithEnvLookup` and
  a `coding.repo` auth of `${UNLISTED}` written past the store would close it. Each is cheap; none is a live hole.

## Deployment and observability

- **P3 gap (2026-12-14, found while bounding the memory trace store; the coordinator's ruling: not built now).**
  **With `--exchanges-otel content` the memory trace store's bound is a count, not bytes.** The store keeps 50,000
  spans and 25,000 records of sessions (pull request 843), about 120 MB at the measured bytes of the default
  `metadata` mode. In `content` mode a model call's span (`arbor.llm.generate`) also carries the instructions, the
  input and output messages and Langfuse's copies of them (`telemetry.ContentAttributes`), five attributes each cut
  to 32 KiB (`DefaultGenAIContentCap`): about 160 KiB a span. The memory store sees them all and drops none; the
  fleet's store drops them unless `--trace-store-content`. Model calls are 10 to 14% of a turn's spans, so 5,000 to
  7,000 such spans inside the 50,000 ceiling could hold about 1 GB. It is opt-in and off by default (`metadata`).
  - Cures, not chosen: (a) the memory store drops the content attributes at its write unless `--trace-store-content`,
    as the fleet's does (`telemetry.WithoutContent`), so its bound holds in bytes; (b) a ceiling that counts attribute
    bytes beside the span count, evicting as the count does.
- **P3 (CI, not built; tsar 2026-11-14): `go (rest)` is the suite's longest leg on an AWS runner.** 7 min 48 s on
  run 43582861548 (3 min 44 s when the same leg landed on the hyperv host), and 7 min 16 s before `usecase`'s
  walks left it, so the walks were not its length. Its test step is 349 s on eight cores, held by three packages
  under `-race`: `store/sqlite` 235 s, `loop` 141 s, `store/memory` 131 s (`cli` 53 s and `script` 31 s follow).
  The cut, when wanted: `store/sqlite` to a leg of its own, or the three together, leaving `rest` near four
  minutes; the leg's packages come from `go list`, so the cut is two exact-path lines in `ci.yml` and no test
  moves. It waits behind the integration job's timeout guard, since reruns and that timeout cost the sessions
  more than the suite's wall time does. If `rest` passes nine minutes on any run, it moves up (`devops` tells
  tsar).
- **K-84, P2 gap (2026-12-13, found by ST-9's soak; `backend`; cure built on `main`, pull requests 816 and 817, measured 2026-12-13; it closes when criterion 8's rerun at the shipped defaults is clean; joins criterion 1's list by the coordinator's ruling,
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
- **P3 cost (2026-12-13, found measuring K-84's cure; `backend`; past the milestone, the coordinator: no build before
  `store-fixes` merges and criterion 8's rerun is clean, and not in criterion 1's count).** **The fleet's trace store
  keeps each log record three times.** After K-84's cure the records are a third of Valkey: 0.97 GB of 2.88 at an
  hour of ST-9's load (`{agent:*}:logs` 0.51 GB, `{<session>}:telemetry:logs` 0.46 GB; MEASURED, devops, main
  fcb9b27d). `WriteLogs` (`telemetry/fleet/traces.go`) appends each record to its trace's stream, its session's records
  and its agent's records (READ). DEBUG and INFO lines were 1,855 of 6,141 sampled trace entries, about 30%
  (MEASURED).
  - Two cures, not chosen:
    1. One copy with two index entries: the record kept once, and the session's and agent's streams holding its
       place, so a read follows the reference.
    2. A level floor for the shared store, with a flag, as `--trace-store-detail` does for spans: DEBUG (or DEBUG
       and INFO) left out of the fleet store, while the node's memory and the OTLP exporter keep every line.
  - Either needs its own measure, at ST-9's load, against K-84's figures.

## The authoring surface, console and examples





## Found by the coverage audit (2026-10-04)

Each has a test that pins today's behavior or a failing test body in the audit report;
the source is the test named.


## Loa Edge Services (2026-11-11)

Loa Edge Services (LES, its own repo, built by another session) is the cloud side an Arbor node can
attach to: Inference, Identity, Uplink, Email and Sandboxes. Its design is kept outside this repo. What
it asks of Arbor, as decided with the owner on 2026-11-11:

- **P2 gap (the lease lapse, 2026-11-12).** **Built on `store-fixes`, pull request 589 (`domain.StoreClock`, read at each renewal: the gauge `arbor.runtime.clock_offset_seconds`, the reflection's `clock_offset_ms`, one warning a run past LeaseTTL/24; nothing refused); it closes when the branch merges to `main`, still open on `main`.** **The clocks of a fleet's nodes are not compared.** The
  stores take `now` from the caller, so a lease's end is written by its holder's clock and judged by a
  claimant's, and a node gives a resident up at least LeaseTTL/12 before its lease's end by its own
  clock (`docs/wake-path.md` §2, W20): the promise that two nodes never run a turn of one actor at once
  holds only while their clocks differ by less than LeaseTTL/12 (2.5 s at the defaults), and nothing
  checks that. Wanted: a node reports its clock against the store's at each renewal, and the fleet warns
  at a fraction of the margin.
- **P2 gap (the coordinator, 2026-11-22; `backend`).** **Built on `store-fixes`, pull requests 826 and 848 (row 401: the lapse margin widens with the measured skew, up to a cap of LeaseTTL/24 (848, after ST-19; T/8 before it), and one warning a run past the cap, saying which way the clock is off; a SQLite node compares no store clock); it closes when the branch merges to `main`, still open on `main`.** **A node's lease margin does not widen with the skew it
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
  a turn of one actor at once while every node's clock is within LeaseTTL/24 of the store's, either way (as
  `docs/model.md` words it). That is the sufficient condition promised, not the exact bound: by TLC's rule above a
  holder behind the store breaks it too (h = −T/8, c = 0 gives T/8 ≥ T/12 + T/24), and some pairs past T/24 still
  hold. Past it the epoch fence still keeps a stale commit out, so the cost is a turn's work done twice, never a
  ledger written twice. Its tests: `runtime/clock_offset_test.go` (one missed renewal
  survived at every skew up to the cap, the margin widening each way, stopping at the cap with the warning, a failed
  clock read keeping the widened margin, the warning's direction) and `runtime/lease_lapse_test.go`'s harness.
- **P3 gap (the store branch after `store-fixes`; ST-19, 2026-12-14; `backend`).** **The store judges a lease's end
  by its caller's clock.** `claim_agent` and `claim_due_agents` compare `lease_expires_at` with the caller's
  `p_now`, and the SQLite and memory stores do the same, so a claimer whose clock leads the store's takes a lease
  early, and the holder's widening (the row above) cannot see that skew. The cure considered, option (1): the store
  judges a lease's expiry by its own clock (`clock_timestamp()` on Postgres, and the equivalents on SQLite and
  memory), so only the holder's skew remains and the cap covers it. Its hazard: every lease end is still written
  from the holder's clock, so a store-clock expiry test against a holder-clock end moves the skew rather than
  removing it unless the end is written by the store's clock too; and the memory store's injected clock must follow.
  Its test is the specification first: `ClaimCommitWake.tla` with the claim judged at the store's clock, then the
  skew runs (`skew.sh`) showing no overlap for any claimer offset, then the stores' contract suite.
- **P3 gap (the coordinator, 2026-12-14; `backend`).** **The skew warning is given once a run.** A node whose clock
  drifts past the cap, is corrected, and drifts again says nothing the second time; only the gauge
  (`arbor.runtime.clock_offset_seconds`) shows it. Wanted: a line when a skew episode begins and one when it ends, as
  the store outage's log does. S; built after the milestone or when `runtime/clock.go` is next touched.
- **P2 gap (the coordinator, 2026-11-22; for the first store branch after `store-fixes` merges; `backend`).** **A claim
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
- **P2 gap (S3b of the Activity stamping, 2026-11-23, `backend`; the next store branch; the cure is a decision, not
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
- **K-81, P2 (2026-11-21, found measuring `view/ledger`; `backend`; not traced).** **Built on `store-fixes`, pull requests 622 (a page costs its limit on SQLite and memory, to a measured width) and 654 (K-82: the session columns, a page of any width); it closes when the branch merges to `main`, still open on `main`.** **SQLite reads a long session's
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
## Loa Workspace (2026-11-12)

The workspace engine leaves `module/coding` for a project of its own (`loaapp/workspace`; the owner,
2026-11-12; `docs/2026-11-12-design-workspace.md` points at the design and the plan). Arbor's part:

- **P3 hygiene (2026-11-14).** **CLAUDE.md's account of the coding module is stale against main** in
  one sentence (the approval rules' `approve.go`, now the engine's), and its Layout block has two
  overlapping `module/coding/` entries. The list, with each claim, what replaced it and what removed
  it, is `docs/2026-11-14-report-claude-md-stale.md`. The correction is the owner's to order: CLAUDE.md is his
  instructions file, and no session edits it on another session's word.

## Found while writing the quality report's API entries (2026-11-13)

Each read from the SDK's and the client's sources while documenting where the report's assertions
meet the TypeScript API (`docs/quality-report.md`); none is fixed.


## Found by the mutation sweep's triage (2026-11-13)

The first full mutation sweep since 6 October ran on 2026-11-13 (`docs/2026-11-12-report-mutation-triage-runtime.md` has
the triage of `runtime/turn.go` and `runtime/node.go`). Reading the survivors found two things that are
the product's and not the tests':

- **P3 (found 2026-11-15 by the triage of `domain/agentstate.go`; the coordinator's class). A step committed with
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
- **P3, found 2026-11-15 by the triage of `store/memory/coordination.go`: four places where the stores differ.**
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
- **P3 test gap, found 2026-11-15 by the same triage.** Three mutants of the memory store are left alive
  (`entriesAfter`, lines 632 and 637, and `deliverTo`, line 698): the first two show only for a binding whose
  position is behind an entry that matches it and was never offered to it, the third only for an entry at
  exactly a binding's position. By reading, not tested: within a store every
  entry is offered to the bindings at its write, and a commit that adds a binding at a position of its own
  writes its rows after the entries the binding is behind, so an archive the node itself writes cannot hold
  one; a hand-made archive can, so the question is what an import checks of a binding's position, not the
  store's delivery. Not read: a binding whose source is the subscribing commit's own rows.
- **Test gap, M, found 2026-11-15 by the triage of `domain/fork.go`; not a condition of criterion 6.** Postgres
  writes a fork by its own procedure (`fork_session` and `_fork_*`), where memory and SQLite call
  `domain.PlanFork`; the unit tests the triage added (`domain/fork_edges_test.go`, `domain/fork_plan_test.go`) hold the Go plan only. By reading the names and
  fixtures, not by a coverage run: the contract's fork cases reach a fork at a write end and mid-turn, inside a
  spawning commit, of a closed session, a closed entry and a closed child, a parked actor kept parked, caps
  added, a fork onto a definition, a replay's kind, the refusals, the state a fork is born in, and what a fork
  keeps of bounces, withdrawals, speakers, notes, placement and principals. Only the unit tests reach: which
  message stays pending in a fork made mid-conversation, a closed actor's drained inbox, a binding's cursor
  mapped to the fork's positions, a row of an actor that is not copied, a park or an unpark read by its
  position (and a park with a retry wake), a fork of a fork composing its rekeys, and the rekey's reading of an
  id's characters. The cure is those fixtures built through the store as contract cases. Part C added five fork
  cases built through the store (`domain/coordtest/creates.go`), which is a start on the fixtures; the size is
  still M by reading.
- **P3, found 2026-11-15 by the triage of `domain/fork.go`. `ForestPlaces` gives an actor more than 64 parents
  deep a place that depends on the order the actors are listed in.** The climb is cut at 64 and the memo keeps
  the cut place of an actor first reached deep in a chain, so a leaf-first list and a root-first list differ
  (`TestAPlaceClimbsAtMostSixtyFourParents` pins the cut). What depends on it, by reading the callers:
  the match of a fork's actors to the origin's by place (`usecase/replay_session.go`, `loop/fork.go`) and the
  quality checks' places (`module/quality/check/evaluate.go`). An origin and its fork are listed in the same
  order, so the two agree. Not read: whether anything bounds a forest's depth below 64.

## Found by the load test on a runner (2026-11-16)

The runs and what was read from them are in `docs/load/2026-11-16.md` (the first, a failed baseline) and
`docs/load/2026-11-16b.md` (the second, which counted the work notices), `-16c.md` (the third, clean on K-54's
cure) and `-16d.md` (the fourth, on a real Valkey server, with the profile that found K-55).

- **P3, S to measure, owner `cli`, measure and decide, not built (2026-11-16, on tsar's word).** **What a node's
  reflection carries against what its readers use.** Measured 2026-11-16 on a node that ran turns: one reflection is
  38,472 bytes, of which the metrics are 36,427 bytes in 216 entries, and histograms 20,300 bytes in 80 entries (16
  series, each in four windows of five figures). Every node writes it to the fleet hash every reflect tick (2 s) on
  the commands' pool. Its readers: `views/nodes` (the process's figures, the meter's steps a second and the leases
  lost, from two of the four windows), the nodes' listing (the storage figures), and the runtime view (a turn's p50
  and p95); to be listed whole before anything is cut. Two series already stay out of it and are read from the
  metrics component: the ephemeral store's calls (`arbor.ephemeral.*`, which would have added about 23 KB) and the
  wake's wait (`arbor.runtime.wake.*`, when it lands). To decide with a measurement: which entries no reader of the
  reflection uses, whether histograms belong in it at all or only in the series, and whether every tick must carry
  the metrics or only every Nth.
  **Cuts A and B built 2026-11-21 (`cli`).** The encoder carries only the series a reader decodes, from one set both read (`telemetry/reflection.go`, `ReflectedBy`, `ReflectedSeries`; held by `TestEveryReaderOfTheReflectionAnswersAsItWouldFromTheWholeAccount`), and no histogram's `sum`: 40,844 to 21,526 bytes a reflection (the probe, `docs/2026-11-21-report-reflection-readers.md`). Held by the coordinator: C (the 15m window stays) and D (until A and B are measured on real traffic).
- **P3 (2026-11-16, from the list made for the clock's change, pull request 319; by reading, no build).**
  **An instant a node makes that is not its clock's own can still carry a sub-microsecond part:** a send's `at`
  from actor code (the host parses nanoseconds; the SDK emits milliseconds), `now + in` for a send or a wake
  where `in` is a duration string with `ns` or `us`, a retry or a rate wake computed from a provider's
  Retry-After (float seconds), a held call's or an approval's expiry and an actor's lifetime when a bundle or a
  setting declares the duration with `ns` or `us`, the rows of an imported archive (memory and SQLite keep
  nanoseconds), and on memory and SQLite a lease's end (`now + ttl`). Harmless on Postgres since pull request
  318 (the store cuts every instant to the microsecond); otherwise a difference between the stores in what a
  time reads back as. The cure, if wanted: such instants cut where they are made (`domain`), S.
  **In part 2026-11-21 (`cli`).** Cut to the microsecond where they are made: a declared `Duration` at its parse (a send's and a wake's `in`, a held call's timeout, a lifetime's `max`), a send's `at` and `now + in` in the host, a wake's and a child's lifetime end, and an imported archive's rows (`domain.Micro`, `domain.MicroRows`, `PlanImport`). **Cut 2026-12-14 (`backend`, PR 840):** a held call's and an approval's expiry from a Go-side timeout (`loop/held.go`, `requestHolds`: `domain.Micro(now.Add(timeout))`, its timeout wake and the approval's deadline follow it). The Retry-After wake needed no change: `model/errors.go`'s `wholeMicros` already rounds the wait up to the microsecond (2026-11-21), and the gateway's `now + wait` adds it to the clock's own whole-microsecond now. Left, for the store branch: a lease's end on memory and SQLite (a store change).
- **P3 test gap (2026-11-16, the same reading; inferred from a search of the suites, not from reading each).**
  **The planes' and the modules' store suites use whole-second fixtures, so none of them could detect a loss of
  resolution** (the catalog, the directory, the secret plane and each module's `storetest`). The read of their
  Postgres stores found no place where an instant reaches SQL by two roads, and one compare-and-set on a time
  (a schedule's next tick, whole seconds or minutes today). The cure: one case a suite that writes an instant
  with a sub-microsecond part and says what reads back, on each store. S a suite.
  **Found 2026-11-21 (`cli`), the case written in eight suites.** They disagree: the memory and SQLite stores keep nanoseconds in secrets, directory, catalog, schedules, artifacts, coding, connections and outbound (the memory module's memory store too); Postgres truncates to microseconds in those but for directory's `redeemed_at` and `revoked_at` and every field of schedules, whose `Claim` (`NextAt.Equal(tick)` in Go) refuses a sub-µs tick as written; quality's suite asserts exact nanoseconds. Ruled (the coordinator): microseconds, the kernel's contract, on every store, truncated on write, quality following, schedules' claim compared at microseconds; built on a branch off `store-fixes` (`store-us-truncation`, `cli`), and this row closes with the branch.
- **P3 (found 2026-11-16, measuring K-19's cure on the other stores; not fixed, not traced).** **Three costs
  that grow with the store and are not K-19's two reads:** the memory store's close of a session loops over
  every actor, every outbox row and every message of the store (`maybeCloseSession`, `recordOutcome`,
  `outcomeOf`): 0.145, 1.74 and 21.9 ms at 1,000, 10,000 and 100,000 messages; the memory store's commit that
  spawns grows from 0.12 to 1.4 ms at 10,000 bindings, and it is not the binding check (a map); SQLite's
  commit that closes a session is 0.92, 1.23 and 3.85 ms at 1,000, 10,000 and 100,000 messages, which its two
  bounded statements do not explain. Memory is the tests' store; the SQLite figure wants a trace before a
  class. Figures this machine's. **Traced 2026-11-23 (`backend`, RAN, `TestMeasureSQLiteSessionClose` and
  `TestMeasurePostgresSessionClose`):** SQLite's close is 1.16, 1.74 and 10.8 ms p50 at 1,000, 10,000 and 100,000
  messages (a seed with more rows of every kind than the first figures'), 74% of it in `maybeCloseSession`'s
  outcome reads, each a `SCAN` of the whole outbox through `agent`; read by the row's session it is 0.6 ms at
  either size. That cure is item 9 of `docs/2026-11-23-plan-store-branch-2.md` (after K-82). Postgres seeks
  (3.9 ms at 100,000). The memory store's two costs stay as they are.
- **P3 question (2026-11-23, the load pair `docs/load/2026-11-23.md`; `backend`; for the coordinator).** **A node now
  admits as many turns at once as `max_residents` and its pools allow**, since K-56 and K-57's cure took claimMu
  off a turn's start: on one M5, two nodes at 200 sessions held about 160 turns in flight against about 35 before
  (Little's law on the figures), each turn about 4x longer inside (an instant model call 31 to 119 ms, a commit 4
  to 17 ms) for 20% more turns a second and a user's turn 16% shorter. A profile pair (RAN) puts it in the Postgres
  pool: per-turn CPU fell (11.2 to 9.1 ms), and the wait for one of a node's 32 connections rose from 3 to about 82 ms
  a turn (40,431 empty acquires, 329 s, against 5,576 and 12 s): the pool's size is the knee. Whether a ceiling below 256, tied to the
  pool's size, is worth having is a measure on the AWS pool once it is back (after 1 December), not a defect: no
  figure a user sees got worse at 200 sessions.
- **P3 measure (2026-11-23, the same pair; `backend`).** **At 50 sessions with the model at once, main's driver
  tail is worse** than 11-16i's commit on the same machine: p95 +11%, p99 134 to 191 ms (+42%), with the mean better
  (91 to 82 ms). Two runs a commit; recheck with more runs on the AWS pool after 1 December before reading it as a
  regression.
- **P3 test gap, S (2026-11-16, with K-51).** **`CLUSTERDOWN` and `LOADING` are classified from a made reply
  only**, never forced on a real server. `CLUSTERDOWN` could be forced on the three-primary harness (stop one
  primary, or drop a slot's owner, and wait for the cluster's state to say `fail`) if that state can be awaited
  as a condition read from the servers and not as a wall-clock wait; not tried. If it cannot, this row closes
  with that said.
- **K-67, P3 (P2 until 2026-12-13, when the coordinator moved it: since K-30 the pause no longer grows with the database, and criterion 7's three runs, 200 sessions on a runner, had no timeout and a wake chain p99 of 0.52 to 0.74 s; the runner measurement below stays its open step), beside K-30 (the coordinator, 2026-11-16; K-56's stage two; not built).** **Once a
  poll interval no turn starts on a node from the poll's `Lock` call to its `Unlock`.** Every re-claim and every
  linger's claim waits for the claims already in the store to return (the drain) and then for `ClaimDue` and the
  poll's decisions (the held part), and `ClaimDue` is K-30's scan, so the held part grows with the database.
  Measured 2026-11-16 on a development machine at a load average of 20 to 38, two nodes on one Postgres, 200
  sessions of 300 turns, about 300 polls a size, idle actors seeded:

  | actors | drain p50 / p99 ms | held p50 / p99 ms | pause p50 / p99 ms |
  |---|---|---|---|
  | 200 | 43.6 / 133.8 | 23.9 / 98.4 | 71.9 / 179.6 |
  | 2,000 | 27.9 / 131.5 | 19.8 / 78.0 | 53.4 / 172.3 |
  | 20,000 | 25.3 / 121.9 | 73.1 / 206.3 | 102.2 / 290.9 |

  Why P2: the coordinator's line (the pause's p50 past 50 ms at 2,000 actors) was a test of growth with the
  database, and the pause is longer at 200 actors (71.9 ms) than at 2,000 (53.4 ms) on a machine at a load
  average of 20 to 38, so load decided the figure and the line proved nothing; only the 20,000 row shows the
  held part growing. Before stage one the held part was 2.2 ms (200) and 6.7 ms (2,000) at the median, and the
  poll itself waited 311 to 364 ms for the lock. The first thing its read takes, on a quiet machine: why the
  held part's median grew from 2.2 to 23.9 ms at 200 actors after the change (not shown, no profile). The cure, sized and not designed: M,
  `ClaimDue` outside the exclusive section and the decisions inside it, with an epoch rule (the poll's claim
  epoch against the resident's proven epoch) so a re-claim and a re-host of one actor cannot both stand. An
  operator sees the pause in the tail of `arbor.runtime.wake.duration_seconds` on the routes through a claim.
  **Restated 2026-11-17 on K-30's figures (`docs/2026-11-17-report-k30-step2.md`; two nodes on Postgres and
  Valkey, 200 sessions of 300 turns, the model at once, one run a cell, a development machine).** With
  `ClaimDue`'s statement timed apart inside the held part, at 20,200 actors before K-30: the statement 57.4 ms at
  the median (121.8 at the 99th), the poll's decisions 8.1, the drain 5.2, the pause 81.1; after K-30: the
  statement 0.74 ms (12.5), the decisions 3.6 (72.2), the drain 8.2 (121.6), the pause 15.6 (156.8). At 2,200
  actors after: the pause 22.2 ms at the median. So the held part no longer grows with the database: what is
  left of the pause is the drain and the decisions, whose tails (the 99th percentile past 120 and 70 ms) are
  this row's. The question above (why the held part grew from 2.2 to 23.9 ms at 200 actors after K-56) is
  answered in part: on today's `main` at 2,200 actors before K-30 the held part was 26.7 ms at the median, of it
  the statement 6.0 and the decisions 19.5, so the growth was in the decisions, not the statement; after K-30
  the held part was 5.6 ms (the statement 0.80, the decisions 3.5) in a run whose drain was 9.7 ms against 32.3.
  Why the decisions took 19.5 ms in one run and 3.5 in the next is not shown (one run each, no profile).

  **Restated 2026-11-17 and 2026-11-18 on steps 0 and 0b, parked (the coordinator, 2026-11-18).** Measured on the
  development machine (18 CPUs), two nodes on one embedded Postgres with Valkey, 200 sessions of 300 turns, the
  model at once, three runs a size alternated, measure-tag files only (branch `k67-measure`, pushed, not merged),
  the load average 19 to 36 driven by the runs. Medians across runs, p50 / p99 ms:

  | actors | drain | held | the statement | `ClaimDue` outside it | `PeekDue`, `ReleaseLease` in the section |
  |---|---|---|---|---|---|
  | 2,200 (step 0) | 57.7 / 212.1 | 34.0 / 163.8 | 1.70 / 39.0 | 30.2 / 149.6 | 0 / 0 |
  | 20,200 (step 0) | 42.9 / 203.2 | 24.7 / 168.4 | 1.75 / 44.4 | 17.4 / 135.0 | 0 / 0 |

  Step 0b split the call outside the statement with pgxpool's acquire tracer: at 2,200 and 20,200 actors the
  poll's acquire wait is 40.0 and 62.6 ms at the median (153 and 156 at the 99th), and `Begin`, `fillClaim`'s
  reads, `Commit` and the rest about 2 ms together. The drain is the same wait: the `ClaimAgent` calls' acquire
  is 41.8 and 58.0 ms of totals of 54.1 and 69.8. Every other caller waits as long (`commit_step` 54.5 and 56.7,
  the pump, `PeekDue` and the rest 28 to 56). The pool holds `MaxConns` 18 (pgx's default, max(4, NumCPU); nothing
  sets it, K-60), all 18 acquired at the median when the poll calls `Lock`, with 80 to 105 goroutines a node
  waiting, each kind holding 1 or 2: the connections are busy with many short calls, not a few long holds. One
  probe a size at 36 connections a node: at 20,200 actors the poll's acquire fell to 5.6 ms and the held part to
  34.9; at 2,200 the acquire fell to 23.9 but the drain rose to 96.0 and the statement to 5.3; turns a second
  were 181 to 185 in every run, the probe's among them (191 to 194 in step 0; step 0b's stack reads cost about
  5%). So the pause is not the poll's defect: it is one victim of a saturated machine, two nodes and Postgres on
  18 CPUs (inferred: more connections move the wait into the server; the server's side was not measured). The
  binder does not appear among the callers because it is not one: it is `_deliver`, a SQL function performed
  inside `commit_step`'s statement (`store/postgres/sql/002_procs.sql`: `commit_step` and eleven other callers),
  so it never acquires a connection of its own.

  The next step, and the only one: one measurement on a runner with Postgres on its own instance (two nodes on
  one m7g, the database on another), only when a runner slot is cheap. The poll's own pool (or a priority for
  its call) is the candidate cure only if that measurement shows the pause on an unsaturated machine; no cure is
  built before it, and the pool's size is not changed.

- **K-69, P2 (2026-11-17, found measuring K-27; `cli`; open).** **After `ANALYZE`, a heal far behind on a long actor walks `outbox_event_pkey` and removes the actor's whole history by filter.** `_stream_backlog_stream`'s page, 100 behind: 99,900 rows removed and 32.8 ms at 100,000 rows (140,000 buffers), 9,900 and 8.7 ms at 10,000, 900 and 7.0 ms at 1,000; one row behind is the same (99,999 removed, 25 ms at 100,000). The plan node is `Index Scan using outbox_event_pkey on outbox_event o`, `Filter: (for_whom <> '@none' AND agent_id = (x.*).id AND ROW(agent_id, pos) > ROW((x.*).id, p_after))`. The kept young plan and the no-statistics plan read `outbox_pos_idx` and the page alone. Two rewrites of the page's lateral were tried on 2026-11-17 and measured with `TestMeasurePostgresK26K27`; neither changed the plan, so neither is kept: (1) `ORDER BY o.agent_id, o.pos` beside the row comparison; (2) the actor as a plain column of the driving subquery (`x.id AS aid`, `o.agent_id = w.aid AND (o.agent_id, o.pos) > (w.aid, p_after)`) with that ordering. The same 99,900 removed at 100,000 rows after both. A third rewrite was tried 2026-11-17 and reverted: the actor's rows in a lateral of their own (`FROM (SELECT ... FROM outbox_read x WHERE x.agent_id = actor AND x.pos > p_after AND ... ORDER BY x.pos OFFSET 0) o`, the binding lateral and the stream test after it, the page's LIMIT outside). It did move the probe's figure (100,000 rows, 100 behind, after `ANALYZE`: 32.8 ms to 4.7 ms; first call from 0 5.0 ms), but not to `outbox_pos_idx`: the plan was `Index Scan using outbox_event_pkey on outbox_event o`, `Index Cond: (pos > $3)`, `Filter: (for_whom <> '@none' AND agent_id = (x.*).id)`, the cursor now a plain index condition on the key with the actor a filter, cheap in the probe only because one session wrote the outbox. `TestTheHealsReadSeeksOnlyTheStreamsActorsRows` (a session holding most of the outbox, analyzed, one row behind) failed on it: 400 rows removed by filter, the key walked from the cursor, the very plan the row comparison exists to prevent. The lateral's own ORDER BY/LIMIT could not be used as the general statement's `others` does, since the stream's test of the matched binding follows the rows and a limit inside it would change the page. The remaining cure: a per-actor plpgsql loop the way `_stream_prev_search` searches, not built (heals are rare; the coordinator 2026-11-17). The loop is the cure's brief's. It is a cost of about 30 ms at 100,000 rows and grows with the actor's history, on a node whose outbox was analyzed and whose tail is far behind; the cure is the loop or a cheaper rewrite, and it needs the plan survey's grid after it. **Two more tries on 2026-11-20 (`backend`, the store branch; neither kept; the branch `k69-actor-loop` holds both, measured, not for merge).** The coordinator's bar: flat to 100,000 rows, and a short actor's page and commit inside their bands in every state. Both pass the heal's equivalence and plan tests and the stream suites. Measured with `TestMeasurePostgresK26K27`, the heal's whole call, against `store-fixes`: (1) The per-actor plpgsql loop above (`_stream_page_of`): each actor's rows 64 at a time by the row comparison, each row matched to its binding and returned one by one. 100,000 rows after `ANALYZE`: one row behind 26.48 to 2.89 ms, 100 behind 28.05 to 14.05 ms, the actor's reads on `outbox_pos_idx` with nothing removed. But every 100-row page cost about 7 ms more, in every state (1,000 rows, first call from 0: 1.9 to 2.7 ms became 9.5 to 9.7 ms), at about 70 µs a row matched one by one against about 20 µs set-based: it fails the short actor's band. (2) A per-actor chunk read set-based: the chunk's last position by the keys alone, then the chunk's rows matched to their bindings in one statement per actor (its actor and cursor parameters), returned by `RETURN QUERY`. Two alternated rounds a side, within 0.3 ms of each other. 1,000 rows: inside the band in every state, better than the base with no statistics and with the kept plan (100 behind 2.0 to 2.7 ms became 1.8 to 2.1 ms); one row behind 0.15 to 0.2 ms slower. 100,000 rows after `ANALYZE`: one row behind 27 to 5.2 ms, 100 behind 28 to 6.5 ms. But not flat: 5 to 6.7 ms in every state at 100,000 rows against 1 to 2.3 ms at 1,000, and slower than the base there with no statistics and with the kept plan (one row behind 2.9 to 5.1 ms, first call from 0 1.9 to 5.8 ms). Its plans read the same 100 rows by `outbox_pos_idx` with nothing removed at both sizes; what grows is their cost (the page's statement 4.9 to 9.2 ms under explain, 2,020 to 2,406 buffers), inferred to be the chunk read twice (by its keys, then through `outbox_read`), not measured further. A cure still open: the second variant without the key-only read (the chunk's own last row as the next cursor). **Cured on the store branch 2026-11-21 (`backend`, pull request 588; it closes when the branch merges):** that variant, the chunk read once through `outbox_read` and the next cursor its own last row. After `ANALYZE` at 100,000 rows one behind 29.4 to 3.5 ms and 100 behind 30.7 to 5.0 ms (the page 100 rows read, 0 removed, 2,631 buffers against 140,502); every state equal or faster at 1,000 rows; results equal. The bar, honestly: a short actor inside its bands in every state, met; flat to 100,000, met for the page and not for the heal as a whole (3.5 to 5 ms at 100,000 against 0.8 to 2 ms at 1,000), the growth the base's too (with no statistics the two are equal) and inferred to be the heal's `other` statement: K-80.
- **K-80, P3 (2026-11-21, found measuring K-69's cure; `backend`; a store fix for the store branch's next batch).** **A heal's `other` statement grows with the outbox.** The heal's read of the stream's other rows (`_stream_backlog_stream`'s `other`) took 3.1 ms and 996 buffers for one row at 100,000 outbox rows, against 0.04 ms at 1,000 (`TestMeasurePostgresK26K27`, the machine quiet); it is what keeps the heal from flat after K-69's cure, in every state, the base's too (with no statistics the base and the cure are equal: 3.4 and 3.3 ms one behind, 5.0 and 4.8 ms 100 behind at 100,000 rows). Not traced: its plan at 100,000 rows is the first thing to read; any cure by the store rule.
- **K-82, P2 (2026-11-22, found measuring K-81's cure; `backend`; built on the store branch, PR 654, 2026-11-22: the session columns, one seek a session, the switch deleted; a page of 1000 of 1,000 actors at 100,000 rows 113.8 → 6.2 ms, the write side flat).** **A wide session's ledger page still costs its rows on SQLite.** K-81 reads a page's outbox rows and steps by a seek per actor (`outbox_event` and `turn_step` have no session column), which costs more than the read of every row past the head once a session has more than a few actors, so a session wider than `ledgerPerActorMax` (8, `store/sqlite/coordination.go`) reads them as before K-81, O(rows past the head). Measured on a quiet machine (`TestMeasureLedgerWidthCrossover`, medians of 5, a page of 1000): 1,000 actors and 15,000 rows, 130 ms per actor against 19 ms whole; 100,000 rows, 217 against 114 ms. With the switch a wide page reads as before K-81: 1,000 actors and 15,000 rows, a page of 1000 from row 50, 24 ms before K-81, 121-153 ms with K-81 and no switch, 19 ms by the read the switch takes (two quiet runs, not one). The switch gives up per actor's win on narrow-but-not-tiny sessions read in small pages (32 actors, 100,000 rows, a page of 100: 18 ms per actor, 112 ms whole). The cure: a `session_id` column on `outbox_event` and `turn_step` with `(session_id, pos)` indexes, one seek a session; it deletes `ledgerPerActorMax`, its switch and the width scenario's straddle check (`TestTheLedgerWidthScenarioStraddlesTheSwitch`). The memory store keeps each session's rows apart and has no switch (1,000 actors: 1.3 ms a page, against 3.3 ms before K-81).
- **K-83, P2 (2026-11-22, found measuring K-81's cure; `backend`; built on the store branch, its pull request beside K-82's PR 654, 2026-11-22: each source's first rows by the session's index, the session columns held by a composite foreign key; a page of 1000 at 100,000 rows and 1,000 actors 565 → 4.9 ms, a page's buffers flat in length and width in custom and generic plans).** **A ledger page on Postgres costs the session's rows, more for a wide one.** `ledger_since_rows` and `ledger_since_steps` (`store/postgres/sql/002_procs.sql`) are one `ORDER BY pos LIMIT` over the session's union view (`v_conversation_flow`) and its steps joined by actor; the page's time grows with the session (`TestMeasurePostgresLedgerWidth`, medians of 5): two actors, a page of 100, 2.5-13 ms at 15,000 rows and 22-72 ms at 100,000; a page of 1000 at 100,000 rows, 360-440 ms at 64 actors and 430-573 ms at 1,000. Not traced: the procedures' plans (`EXPLAIN (ANALYZE, BUFFERS)` of their statements at 100,000 rows, two and 1,000 actors) are the first thing to read; any cure by the store rule, every store measured.
- **K-60, P2, measure first; reading only until K-57 and K-56 are up (2026-11-16, with K-56,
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
- **K-59, P3 (P2 until 2026-12-12, when the coordinator accepted (a), as it is; reopened by any `missed_due` on `arbor.runtime.wake.late`. The nightly stress runs `go test`, not a node, and the series store keeps hours, not weeks, so the count is read where a node runs long: the play node and `backend`'s market-day soak, weekly by `backend` (`arbor metrics series arbor.runtime.wake.late --where wake.late.cause=missed_due`), in the same pass as the nightly's result) (2026-11-16, with K-57; after K-57 and K-56; its first step is a measurement).** **An idle
  resident could read its inbox each poll**, as every resident already does while the work watch is lost
  (`wakeResidents`): it would bound a lost notice (W1), a lost watch (W13) and W18 by the poll's interval and
  not by the idle hold. Its cost is one inbox read a resident a second (256 a second a node at a full node,
  on Postgres through the node's pool); "by design" in `docs/wake-path.md` §9.6 was that cost's decision. The
  first step: the inbox read's time and the pool's wait at 16, 64 and 256 residents on each store, and a
  turn's time beside it. Not weighed before that.
  **Measured 2026-11-19** (a probe on the branch `k59-measure`, measure tag, not merged; this machine, 18 CPUs,
  load average 4 to 8). A woken idle resident makes four store calls (`GetAgent` and `PeekDue` in `nextTurn`, then
  again in `idleFor`); every resident at once, as `wakeResidents` does, per poll and per node:

  | store | residents | a poll's burst | share of a 1 s poll | a commit's median, quiet → during the burst |
  |---|---|---|---|---|
  | memory | 200 / 2,000 | 0.7 / 19.7 ms | 0.1% / 2.0% | 0.002 → 0.002 / 0.007 → 0.007 ms |
  | SQLite | 200 / 2,000 | 20.7 / 218 ms | 2.1% / 21.8% | 0.30 → 5.9 / 0.31 → 48 ms |
  | Postgres, pool 18 | 200 / 2,000 | 8.8 / 86.5 ms | 0.9% / 8.7% | 1.82 → 3.7 / 2.01 → 21.8 ms |
  | Postgres, pool 4 | 200 / 2,000 | 14.4 / 145 ms | 1.4% / 14.5% | 1.83 → 5.7 / 2.0 → 33 ms |

  On Postgres at 256 residents (the default `MaxResidents`; 2,000 is past what a node holds as shipped) a poll makes
  1,020 acquires, 1,002 of them waiting; SQLite's reads queue behind its one connection. What it buys: a lost notice
  for an idle resident (W1, W18, a lost terminate) waits up to the idle hold plus a poll (about 5 min 1 s at the
  defaults; READ from `docs/wake-path.md`), and one poll with the read. On the fake clock with notices dropped, a
  harness hold of 4 min: the turn started 4 min 1 s after the post today and 1 s after it with the read (the read
  stood in for by `WakeResidents()` at the tick). W13, a watch the node knows it lost, is one poll already; the
  gain there is the half-open listener (about 150 s unnoticed). How often a notice is lost is not measured.
  The options: (a) as it is; (b) every idle resident every poll (the table); (c) a slice of them each tick, k
  ticks to the bound; (d) one `PeekDue` for a woken resident instead of four calls; (e) one read of a node's idle
  residents' due counts (a store change, after the freeze); (f) the lease renewal saying whether an actor has due
  work (a store change, after the freeze; a bound near the renewal's 10 s with no new read). Recommended: (c) with
  (d), outside the stores: a fifth of the idle residents a tick with one read each, the bound about 5 s, about a
  twentieth of (b)'s cost (on Postgres at 256 residents about half a millisecond of store time a second,
  INFERRED); not (b), whose four calls a resident scale badly; (e) or (f) after the freeze.
  **K-59, the ruling and its count (2026-11-19).** The design is (c) with (d) of the measurement (a slice of the
  idle residents a tick, one `PeekDue` each), and it is **not built in the stability window**: it changes the wake path
  the nightlies are proving, for a gain whose frequency nobody has measured. The missing number is built instead, a
  metric and no change to a wake: `arbor.runtime.wake.late`, by `wake.late.cause` (`hold_ended_with_due`,
  `missed_due`; `docs/model.md`). Its count over the nightlies and the play node decides after 3 December whether the
  design is built; (e) and (f) wait for the freeze to end.
  A note for later (the coordinator): `lateWake` takes `n.mu` once a claim, on the claim path K-56 freed; it is a
  map probe and should not show, but if the claim section's measure ever moves, look there first.
  **The stale pass (2026-11-20).** `arbor.runtime.wake.late` is built (pull request 471); the tick's slice is a decision waiting on the count after 3 December, not a defect.
  **Measured again 2026-11-23** (`backend`, the same probe at 16, 64 and 256 residents, 15 rounds, cli's quiet slot at load
  4.2 to 5.5): a poll's burst at a 1 s poll is 0.1% (memory, 256), 0.2 / 0.7 / 2.9% (SQLite, 16 / 64 / 256) and 0.1 /
  0.3 / 1.0% (Postgres, pool 18; 1.6% at pool 4, 256); on Postgres at 256 a burst makes 1,020 acquires, about 1,000 of
  them waiting (2.2 s of waits summed at pool 18), as on 2026-11-19. A whole turn (insert, claim, commit, release) with
  bursts running back to back against none: SQLite 1.1–1.4 to 30.9 ms at 256 and 1.2–1.3 to 9.0 ms at 64, Postgres 3.2–3.3 to 11.2–13.7 ms at 256
  (pool 18) and 18.9–19.1 ms (pool 4); at 16 to 64 residents a turn pays a few milliseconds. The ruling stands. If the
  design is taken up after 3 December, the form to measure first is (d) one `PeekDue` a resident, the residents
  staggered across the interval rather than in a burst, and an interval that scales with the residents to a duty
  budget. **`idleFor`'s second read is deliberate, not a repeat to drop**: after `nextTurn` it reads the agent and the
  inbox again, which finds a message that lands between the policy's read and the hold with its notice lost
  (`missed`, a rewake, `wake.late`'s `missed_due`). Reusing `nextTurn`'s read fails the wake-path explorer's `hold=asked`
  orderings and `TestAMessageDueBetweenTheAskAndTheHoldIsCountedMissed` (tried 2026-11-23, not kept).

## Found by the first honest shuffled nightly (2026-11-13)

The nightly Stress workflow runs `go test -race -shuffle=on -count=3`; its failures were hidden for
five weeks, and the logs of its forty runs (`~/.arbor/devops/stress-logs/`) were read on 2026-11-13.
Two tests were fixed that day (`TestTheEngineRunsOnThePinnedDefinitionAndCodeByDigest`, whose node
now runs static tunables, and `TestAReplayCountsInNoStatsOnANode`, which now waits until the node has
counted every ended turn before it reads the stats); none of the others reproduced under its seed on
this machine.


## Found by the reading of the tests that skip (2026-11-14)


## Found by the retry of a client's write (2026-11-16)

- **K-63, P2, three of its rows built 2026-11-16 (with K-62).** **Rows 1 to 5 built on `store-fixes`: 491 (row 4), 492 (row 5, memory), 494 (row 1), 504 (rows 2 and 3, `Inbox.MessageByID`); they close when the branch merges to `main`, still open on `main`.** **Retries that are refused though the first attempt landed**, and a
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

## Found by the copy and erase sweep (2026-12-15)

The sweep read every path that copies a session (fork, import, prefix, replay, the outside transcript) and every
component an erase or a purge should reach, at `store-fixes` `79707581`, by reading; nothing was run. A row below is
REAL by that reading, and each names the red a builder writes first. "All stores" means memory, SQLite and
Postgres, since each builds a fork from `domain.PlanFork` or its SQL twin. Lines are `main`'s as filed. The cure
groups are the sweep's order: g1 note bodies re-keyed (F-1, F-4, F-9, G-5), g2 the state hash (F-2), g3 point-in-time
fields (F-7, F-8, F-11), g4 F-13 and F-14, g5 F-12, g6 the test-only G-1 and G-9. g1 and g3 are serial, since both
touch `fork_session` and `PlanFork`.

- **F-1, P2 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g1).** **A fork or an import re-keys the
  activity note only, so a loop decision note keeps the origin's call id.** `domain/fork.go:829` calls
  `RekeyActivityNote` for `arbor.activity` alone; every other note is copied as stored (`n := st`, `:825`):
  `loop.approval_*` and the `call_requested`, `call_answered` and `call_timed_out` notes, whose `call_id` is
  `<agent>:<epoch>:<calls>:<idx>` (`loop/generate.go:336`). Postgres's `fork_session` calls only
  `_fork_rekey_activity_note` (`002_procs.sql:4453`). The readers are `DecidedCalls` (`domain/held.go:151`) and
  `StepsSinceHeld` (`:186`). Consequence: a held call, a decision note committed in a non-final step, a fork or
  import at that point: the state's held record is re-keyed and the note's call id is not, so a second answer to the
  call is accepted or `StepsSinceHeld` reads to the start of the ledger. All stores. Same root as F-9 and F-4.
- **F-2, P2 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g2).** **A fork re-keys the state
  document but copies the `arbor.state` note's hash of the origin's document.** The state is re-keyed at
  `domain/fork.go:749` and the note copied at `:825`; `StateAt.Check` (`domain/stateat.go:35`) compares the hash of
  the current state with the noted one when no later note exists, and an archive's `Prefix` calls the same check
  (`domain/import.go:597`). Consequence: fork F1 of O where an agent's state names a copied agent id (its children)
  and that agent never changes state, then fork F1 at a head, or take a prefix of an archive of F1: `internal`
  "written outside a step". Where a later note exists the check is skipped and the state read returns the origin-id
  document. All stores (domain-level).
- **F-4, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g1).** **The `arbor.bound` note names
  the origin's ids in a fork.** `domain/bound.go:30` holds `{Binding, Address, Actor}`, the note is copied as is
  (`domain/fork.go:825`) and binding ids never go through a note re-key. Display only (the session ledger view reads
  it). Red: fork a session with a spawn and read the step's note in the fork. All stores. Same fix as F-1.
- **F-5, P3 gap (2026-12-15, the copy and erase sweep; `backend`; the cure is a decision, after F-6).** **A fork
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
- **F-7, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g3).** **A fork at an earlier point
  copies an instanced root opened after it.** `ForkCopies` (`domain/fork.go:326`) takes an agent with no parent
  (`:329`) whatever its spawn position, and Postgres's twin tests `parent_id IS NULL`; `Agent.InstanceKey`
  (`domain/agent.go:76`) marks the instanced roots. Red: open an instanced root after At, fork at the earlier At: the
  fork holds it, status initializing, and it is never born closed. All stores.
- **F-8, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g3).** **A fork copies an actor's
  projection and module exports as they are now, not as of At.** The agent is copied whole (`n := a`,
  `domain/fork.go:724`): `Projection` is not re-keyed and is the end value, `Granted` is kept for non-actors, and
  `Modules` are re-keyed but are end values. `Prefix` documents that its module exports are as they are. Red: an
  agent whose projection or export changes after At, forked at At, shows the later value. All stores.
- **F-9, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g1; the effect on replayed results not
  run).** **A fork of a replay fork loses the replay notes.** `loop/fork.go:255` skips a note whose `AgentID` is not
  this agent's, and the notes copied into the second fork name the first fork's agent (F-1's copy), so F2's loop
  ignores F1's `fork_replayed` notes; `usecase/replay_session.go` takes the note's `AgentID` too. Fixed by F-1's fix.
- **F-11, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g3).** **A fork at an earlier point
  copies a binding made after it.** `ForkBindingCopied` (`domain/fork.go:1000`) tests the target alone and a `Binding`
  has no creation position (`domain/binding.go`), while `:909` clamps its position with `mapCursor`. Red: a copied
  actor subscribes (`Step.Subscribe`) after At; the fork at the earlier At delivers from the fork point. A binding to
  a child spawned after At is excluded already (its target is not copied). All stores.
- **F-12, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g5; narrow).** **A message id a behavior
  chose, holding an agent id, is not re-keyed in a fork.** `domain/fork.go` keeps `m.ID` (only `Via` messages are
  re-minted, `:924`) and `SendID` (`domain/step.go`) embeds the agent id; the state is re-keyed (the token rule), the
  message id is not, so `Step.Withdraw(id)` in the fork finds nothing (an unknown id is no error) and the timer
  fires. Callers of `MessageByID` take client ids and are unaffected. All stores.
- **F-13, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g4; outside transcripts only).** **An
  imported actor row with zero times is swept at once.** `domain/fork.go:766` sets
  `now.Add(a.MaxLifetimeAt.Sub(a.CreatedAt))`, and the sweep terminates `max_lifetime_at <= now`. The kernel's agents
  always set both times (`create_session.go`, `effects.go`, `subagents.go`), so only an outside archive whose rows
  carry zero times is hit: the agent is born at now and swept at once. All stores.
- **F-14, P3 bug (2026-12-15, the copy and erase sweep; `backend`; cure group g4; partial).** **An import reads an
  outbox row's audience from its Outside row alone.** `domain/import.go:246-296` takes `For` from `forOf`, built from
  the Outside rows; `LedgerEntry.For` (v16) is never read, and `Via` and message ids are dropped. Red: an archive
  whose outbox row has `For` a participant and no Outside row imports as `ForNone`. The rest is by design and
  documented. **A limit that stays (PR 982's review):** an empty `For` is also the "every
  participant" zero value, so a row addressed to everyone that no stream carried imports as `@none` and is hidden from
  journal readers, as before (the comment sits at the fallback in `ForkSourceOf`, `domain/import.go`). Whether the quality module's point arithmetic holds across an import is not checked.
- **G-1, P3 test gap (2026-12-15, the copy and erase sweep; `backend`; cure group g6, test-only).** **Most
  contract cases do not assert that the counter equals the steps.** `checkCounterIsSteps` is called at five sites in
  `domain/coordtest/import.go` and `checkSessionSteps` at 14 in `sessionstep.go`; the activity note, placement, inbox
  cap, open-turn walk, own-close and withdraw cases call neither. No product bug found; the assertion is missing.
- **G-5, P3 latent divergence (2026-12-15, the copy and erase sweep; `backend`; cure group g1).** **The Go and the SQL
  re-key of the activity note differ on a field the struct lacks.** `RekeyActivityNote`
  (`domain/activitynote.go:88`) unmarshals into `ActivityNote` and marshals again, dropping unknown fields and
  omitting empties; Postgres's `_fork_rekey_activity_note` (`002_procs.sql:231`) writes `body || rekeyed lists`, which
  keeps them. No field exists outside the struct today and no test pins either side. A case that unmarshals every
  stored note with `DisallowUnknownFields` is owed (test-only, not in 871).
- **G-9, P3 test gap (2026-12-15, the copy and erase sweep; `backend`; cure group g6, test-only).** **The archive's
  golden pins the format keys but not the non-zero shapes.** `archive/archive_test.go`'s `gen` (its own generator, seed
  42) holds the v21 fields (`SessionStep`, `Spawned` and `LastSessionStep`, `Uncarried`) but `Outcome` null,
  `ClockOffset` 0, `Caps` null, `FinalEpoch` 0 and `Successor` empty. Wanted: entries that set them.
- **P2 gap (2026-12-15, the purge inventory; `backend`; its own change after F-6, which needs the workspace engine's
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

## Found by the reviews of pull requests 972 and 981 (2026-12-18)

- **P3 gap (2026-12-18, PR 981's review; `backend`).** **A fork's kept blob home with no session row has no owner.**
  When a fork's write fails with an unknown outcome (unavailable, internal, a deadline), the fork's blob home is kept,
  because the write may still be in flight and the fork may commit afterwards (`usecase/fork_session.go`,
  `dropForkBlobs` and `forkStands`). Nothing sweeps a home that no session row names: the consistency checker's
  residue check inspects only the session ids it is given, and `ArtifactStore` has no way to list homes. The bytes
  stay until someone finds them. Direction: an `ArtifactStore` listing of homes, plus a node service or the checker's
  blob walk that removes a home with no row once it is older than a bound longer than any fork's deadline (a named
  constant with its reason).
- **P3 gap (2026-12-18, PR 981's review; `backend`).** **A 10,000-ref fork's cost on S3 is unmeasured.** A fork
  copies each blob ref with two `CopyObject` requests, 8 in flight, up to `MaxForkBlobs` = 20,000 refs. The localfs
  figures are in PR 981's body, but the store-wide lock serialises localfs, so pooling shows nothing there. Direction:
  measure against real S3 or a fake that injects latency, and set `MaxForkBlobs` and the worker count from the
  result.
- **P3 hygiene (2026-12-18, PR 972's review; `backend`).** **Two follow-ups to the kept-plans test.** (S2) The rows
  figure misses index entries rejected inside an index scan, index-only heap fetches, sorts and hashes: add shared
  buffers hit plus read from `EXPLAIN (ANALYZE, BUFFERS)` as a second measure of a plan's work. (S2b) Nothing tests
  that the rows are computed correctly from real EXPLAIN text: captured plans as fixtures, not numbers. Where:
  `store/postgres/keptplan_k23_test.go`, `kpAccesses` and `kpWorse`.
