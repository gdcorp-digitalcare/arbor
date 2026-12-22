# Arbor bugs

Every open defect, gap, hygiene row, test gap and question: what is built and wrong, or built with a hole a user can fall into. Clear these without losing the features, which are in `docs/roadmap.md`.

Open, counted from the rows below across the whole file: **0 open P1, 6 open P2 and 80 open P3**, and 1 with no priority in its label. A row's priority is the first one its label names (its leading parenthesized notes and bold spans); `TestTheBacklogsCountLinesAreTheirRows` (tests/shipped) holds this line to the rows.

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
  **What (2) leaves (2026-12-15, `backend`; pull request 867, built on `store-fixes`, on `main` since the forward merge of 2026-12-15; (1) and the evict path stay open):** it
  detects at the stale branch of a commit, against the set of epochs this process minted per resident, and logs one
  error line an episode per actor; a new episode begins at this process's next claim of the actor. **The evict path
  is not covered:** a resident evicted by a notice is not checked, since the eviction notice carries no holder, so
  nothing there says who holds the actor.
- **P3 cost (batch 1, 2026-12-15; `backend`).** **The delete's foreign-key check on `message(to_agent)` scans
  `message`, and no index is added for it.** Measured that night: the check seq-scans `message`, 480 rows read for
  4 on the fixture. An index on `message(to_agent)` cured the scan, but it flipped `actor_ledger_page` to read
  40,200 `message` rows for a 200-row page without statistics, and it adds a btree insert per message, so it was
  not added. This row is here so that nobody adds it again without reading these figures: a cure has to hold
  `actor_ledger_page`'s plan with and without statistics, and weigh the insert cost.
- **P3 hygiene (the analysis of 2026-12-15, confirmed by `backend`).** **`KillSubtree` and `TerminateSubtree`
  (`domain.CoordinationStore`'s `Actors` methods, `domain/coordination.go`) have no non-test caller.** The only
  non-test code naming them is the stores' implementations (`store/memory/coordination.go`,
  `store/sqlite/coordination.go`, `store/postgres/coordination.go`, `store/routed/routed.go`, the chaos decorator
  in `chaos.go`) and the SQL function `kill_subtree` (`store/postgres/sql/002_procs.sql`); the contract suite and the
  stress harness are their callers (`domain/coordtest`). `backend` confirmed that no other production path leaves
  an actor closed without a final turn. Wanted, after the stability milestone: take both off the interface and keep
  them as the stores' test exports, or delete `kill_subtree` if no test needs what only it does.
- **P3 test gap (ST-19, 2026-12-14; `backend`; the coordinator's to schedule after the milestone).** **The lease
  promise's J clause is model-checked only where it breaks.** The promise allows the holder's offset to change by J
  since its reading, inside the budget (`docs/model.md`, row 401). In the spec's whole-tick clock steps, no J above 0
  is under T/24 at TTL 24, so the positive case (0 < J < T/24, no overlap) has been checked at no TTL: TTL 24's two runs
  (`−1, +1` and `0, 0`, J = 1) both break, as the budget says they may, and TTL 48's breadth-first run reached depth 30
  in 45 minutes against violations at depths 34 to 60, proving nothing (`specs/claim-commit-wake/README.md`, guess 2).
  No run contradicts the promise; its J part rests on the rule's arithmetic. The cure: a TTL 48 run on a machine with
  the memory and hours for it (a runner, not the laptop), or a model with a finer clock unit at TTL 24.
- **P3 cost (2026-11-23, the coordinator's review of pull request 681; `backend`).** **A fork reads each actor's state at its
  point by walking that actor's ledger back from its head** (`domain.ActorStateAt`, pull request 681) until it meets a
  state note at or before the point: an actor that never notes a state (an echo, a root that only calls tools) walks its
  whole ledger, and so does any actor of a fork far behind a long-running origin. RAN (a measure-tag probe, the machine at
  load 2.7 to 4.6, not quiet): one session of 90,003 rows, two actors whose steps noted no state, every actor's read at
  an early point and at the head alike, 0.68 s on memory, 0.47 s on SQLite, 0.44 s on Postgres. Correct, and a fork is
  an explicit act, so left as it is for now. The cheap forms: a read bounded from the point backward rather than from
  the head (the stores' backward page from a position), or the state at a point carried on the step's note as S2
  carries the activity (the next store branch's option B shape). The probe is `backend`'s, to land with the cure.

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
  page of sessions (`#12ff4e`, now `#21475d`: F-6 added `origin_app` and `origin_partition` to the session's select list, so the statement's text and key changed; the verdict is the same), analyzed young, on a fresh connection.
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
- (triaged 2026-11-16 (tsar): down to P3) **K-24.** **SQLite's half built on `store-fixes`, PR 506 (`PRAGMA optimize` at open and every 6 hours, the owner's yes 2026-11-20), on `main` since the forward merge of 2026-12-15; Postgres's half stays open as the row says.** **P3 gap (from the young-plan exposure, 2026-11-13; not to do now).** **A node refreshes statistics itself** (an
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
- **P3 gap (found giving a tail's heal its own statement on Postgres, 2026-11-13; `docs/read-write.md` §4.6).**
  **A backlog read of every session with delivered rows included is a query no caller makes and every store
  answers.** `StreamQuery{Session: "", Delivered: true}`: the memory store and SQLite answer it with rows, and on
  Postgres it is the one combination that still reaches `_stream_backlog_general`, the reference statement, whose
  plan is not asserted and walks the outbox. Refusing it on Postgres alone would make the stores differ, so it is
  answered there too. Wanted: the refusal in the domain, checked once before any store is reached (a `StreamQuery`
  with no session and delivered rows is not a query the model has), with a contract case that no store is ever asked
  it; the reference statement is then reached by its comparison tests alone.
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

- **P3 gap (2026-12-14, `devops`; the coordinator asked whether it is small: it is not, so a row).**
  **Nothing on the pool finds a job whose `queued` webhook was lost.** On 2026-12-14 the account's Lambda
  concurrency limit (10) throttled the webhook while about 25 events arrived at once (pull request 232's push and an
  integration dispatch). GitHub's `queued` event for `go (tests)` (job 151680409639) never reached the build queue,
  and GitHub never redelivers. The job waited 72 minutes with no runner until it was cancelled. The webhook was
  throttled 2 to 42 times a day in the week before. The module's job retry only re-sends jobs the webhook already
  queued, so it cannot see these. The quota increase to 1,000 (requested 2026-12-14) makes a loss rare, not
  impossible. A reconciler closes the class: every ten minutes, list each allowlisted repository's queued jobs that
  ask for `loa-ci` and are older than ten minutes, and send each to `loa-ci-queued-builds` in the webhook's own
  message shape (`installationId` 0 makes the scale-up look it up; its queued check drops a job that has started
  since).
  - **Why not small:** the module's job-retry Lambda is its own code at 8.1.0 and patching it means forking the
    module's lambdas. A new Lambda needs the GitHub App's key from SSM, a token per installation and a bundled zip,
    in a repository with no build or CI for Lambda code (loaapp/loa-ci). About a day with its tests.
  - **Until then:** devops's `~/.arbor/devops/stranded-jobs.sh` does the same for the runs devops watches (the
    nights, dispatched integration runs). The message shape was checked against the scale-up on 2026-12-14.

- **P3 hygiene (2026-12-14, `backend`, after the stability milestone; the coordinator's ruling: filed, not built now).**
  **`store/postgres` already sits in the integration job's warning band.** The guard `no package near its timeout`
  (pull request 232, `scripts/package-times.sh`) warns at 70% and fails the job at 90% of a package's 1,200 s
  timeout (840 s and 1,080 s). On main's last three integration runs, the test step alone, `store/postgres` took
  883 s on an m7g.2xlarge (run 49226568423) and 881 s on a c7g.2xlarge (run 49146463064), 73% each, about 200 s
  under the failure; 683 s (56%) on an m8g.2xlarge (run 49076353224) and 687 s (57%) on a c8g.2xlarge (run
  49297388175). The next slowest are `store/postgres/plans` at 49% and the root package at 40%
  (`docs/ci-verdicts.md`, "A package's time against its timeout"). The cure is a cheaper or a split package, as
  `store/postgres/plans` was split out of it, never a longer timeout. Done when `store/postgres` runs under 70% on
  a c7g and an m7g.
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

- **P3 gap (the store branch after `store-fixes`; ST-19, 2026-12-14; `backend`).** **The store judges a lease's end
  by its caller's clock.** `claim_agent` and `claim_due_agents` compare `lease_expires_at` with the caller's
  `p_now`, and the SQLite and memory stores do the same, so a claimer whose clock leads the store's takes a lease
  early, and the holder's widening (the row above) cannot see that skew. The cure considered, option (1): the store
  judges a lease's expiry by its own clock (`clock_timestamp()` on Postgres, and the equivalents on SQLite and
  memory), so only the holder's skew remains and the cap covers it. Its hazard: every lease end is still written
  from the holder's clock, so a store-clock expiry test against a holder-clock end moves the skew rather than
  removing it unless the end is written by the store's clock too; and the memory store's injected clock must follow.
  Its test is the specification first: `ClaimCommitWake.tla` with the claim judged at the store's clock, then the
  skew runs (`skew.sh`) showing no overlap for any claimer offset, then the stores' contract suite. What it would
  buy, by ST-19's budget (the row above): judging expiry at the store's clock removes P and E from P + E + J + Lt +
  Lc < T/12, but not Lt and Lc, so a tick's and a cancel's lateness stay the floor whatever the store does.
- **P3 gap (the coordinator, 2026-12-14; `backend`).** **The skew warning is given once a run.** A node whose clock
  drifts past the cap, is corrected, and drifts again says nothing the second time; only the gauge
  (`arbor.runtime.clock_offset_seconds`) shows it. Wanted: a line when a skew episode begins and one when it ends, as
  the store outage's log does. S; built after the milestone or when `runtime/clock.go` is next touched.
- **P2 gap (the outward read, 2026-12-15, found during batch 1's review of the step page; `backend`; a store change for batch 2).** **`outside_since`
  reads every row past `p_after` of the session before it cuts its page.** Its `LIMIT` applies after the `UNION ALL` of
  its branches (the emitted entries, the posts, the participant facts), so each branch reads all of its rows past
  `p_after` first: the outbox read's (`usecase.ReadOutbox`, `Bindings.OutsideSince`) first page on a participant's
  connect, which starts from position 0, costs the session's length, not the page's. Measured at the plan seed: 962
  rows read for a page of 400 from 0 (400 and 400 for a page from the middle and from the tail); at 240,800 steps,
  802, 400 and 400. The cure: `ORDER BY pos LIMIT` inside each branch, on Postgres and SQLite, with the memory store
  checked. Reds first: rows read from 0 on a session of a few thousand rows, bound at about three times the limit; a
  contract case that the pages from 0, the middle and the tail are identical across stores; the operator streams
  view's limit-1 read measured; plan tests and the whole grid.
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

- **K-80, P3 (2026-11-21, found measuring K-69's cure; `backend`; a store fix for the store branch's next batch).** **A heal's `other` statement grows with the outbox.** The heal's read of the stream's other rows (`_stream_backlog_stream`'s `other`) took 3.1 ms and 996 buffers for one row at 100,000 outbox rows, against 0.04 ms at 1,000 (`TestMeasurePostgresK26K27`, the machine quiet); it is what keeps the heal from flat after K-69's cure, in every state, the base's too (with no statistics the base and the cure are equal: 3.4 and 3.3 ms one behind, 5.0 and 4.8 ms 100 behind at 100,000 rows). Not traced: its plan at 100,000 rows is the first thing to read; any cure by the store rule.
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

- **K-63, P2, three of its rows built 2026-11-16 (with K-62).** **Rows 1 to 5 built on `store-fixes`: 491 (row 4), 492 (row 5, memory), 494 (row 1), 504 (rows 2 and 3, `Inbox.MessageByID`); on `main` since the forward merge of 2026-12-15. The rest of the row stays open as its text below says (the stale pass's list of what waits, `InsertMessage` returning `(seq, stored)` and memory's half of the keyed-route rule among it).** **Retries that are refused though the first attempt landed**, and a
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
- **P3 hygiene (2026-12-16, the second review of PR 893; `backend`).** **The minor findings of PR 893's review that were left alone.**
  (M2) A schedule paused by the settings at erase time gets no module hold, so if the setting is later flipped back it
  fires into the erased partition. (M3) A firing claimed before the pause lands can post once. (M5) Connections'
  Postgres `DeleteHolder` runs three statements on the pool, not in one transaction, and `connections_state` has no
  (app, holder, holder_key) index. (M7) `schedules_firing (session)`, `schedules_run (last_session)` and
  `quality_follow (app, partition)` are full indexes over mostly empty values; partial indexes `WHERE … <> ''` would be
  cheaper. (M9) A purger that keeps failing is retried forever, with no cap and no operator signal beyond the log.
  (M10) The SQLite stress seeds went from 3 to 4 with F-6 (`docs/flakes.md`): coverage of
  `binding-delivers-a-session-fact` now rests on the seed count, a larger budget and not a weaker assertion.
- **P3 gap (2026-12-16, the second review of PR 893; `backend`).** **A probe of a session the node no longer holds
  records no origin.** In `module/quality/probe.go`, the branch where the session's snapshot is `not_found` and a
  revision is given records no origin partition, so a partition's erase does not find that probe's case. (A case cut
  from a gone session cannot happen, since the capture needs the session.)
- **P3 gap (2026-12-16, the second review of PR 893; `backend`; docs or code, for backend's decision).** **What
  `complete` covers on the erase's answer.** `complete` says whether every module's purge-only call succeeded. It does
  not cover `traces_kept` or `keys_kept`, so an erase can answer `complete: true` with either present. The cure is a
  decision: say in `docs/model.md` what `complete` covers, or fold the two in.
- **P3 gap (2026-12-15, the purge inventory; `backend`).** **The in-memory trace store on other nodes keeps a purged
  session's spans and records.** `PurgeSession.Traces.EraseSession` (`usecase/purge_session.go`) reaches the fleet's
  Redis store, shared, and this node's memory store only (`docs/model.md`, the trace read); every other node's memory
  store is its own, bounded (50,000 spans, 25,000 records), and is not told. A failed erase has no owed row either: it
  is reported as `traces_erased: false` and retried only by a second purge call. A cheap guard is wanted (a warning
  when the node's trace store is memory and the node is part of a fleet, and a reflection fact), not a new channel.
- **P3 gap (2026-12-15, the zombie-turn reading; `backend`).** **Trace agent slots expire with the six-hour
  retention, not with the purge.** The fleet's trace keys share the session's slot and its agents' (`agent:<id>`
  traces and logs, an `erased` mark per session for the retention); `Traces.EraseSession` needs the agent ids, which are
  nil when the row was already gone, and finds the rest from the session's own index. A key written by a turn that
  outlives the close (G-8: `loop/history.go:251`, `script/vm.go:763`, no expiry once `MaxLifetimeAt` is past) is the
  open question; whether a close waits out live leases decides if the race exists, and the red is a turn still
  running at close whose write lands after the archive's sweep (`usecase/archive_session.go`), asserted after the
  archive and after a purge with the actor list missing. If it cannot fail this row stays P3 with the case as proof;
  if it fails it is P2 and the cure is an ephemeral write refused for a closed session, costed first.
- **P3 gap (2026-12-15, the batch 1 review; `backend`).** **SQLite's kernel has none of Postgres's `CHECK` enums on
  status and entry.** Postgres constrains `session.status`, `agent.status`, `session.kind`, `actor_ledger.entry` and the
  lifecycle call name (`store/postgres/sql/001_schema.sql:25,66,126,463,496`); SQLite constrains only `session.kind`
  (`store/sqlite/sqlite.go:231`), and its `status`, `entry` and `call_name` are `TEXT NOT NULL`. Today a bad value
  written by a bug is stored on SQLite and refused by Postgres as a constraint violation, so the stores differ
  where the contract suite writes no bad value; the domain's validators are the only guard on SQLite. Adding the
  checks to the `CREATE` is cheap (no migration: the database is deleted), and the schema comparison then asserts
  them.
- **P3 hygiene (2026-12-15, the purge inventory; `backend`).** **`ModuleSessionDeleted` fires at the archive and at the
  purge, and its name says less than that.** The call is made when a session's rows leave the kernel's tables
  (`ArchiveSession`) and again at the purge (`domain/resource_module.go:218`, the root's `modules.go:403`), every module's
  handler idempotent, so a module cannot tell from the call whether the data is still wanted by an archive. A comment
  at `SessionDeleted` says so (F-6's change); the rename (`session_archived`, or two calls) is a wire name and a
  stored `call_name`, so it lands everywhere at once, the `CHECK` above included. F-6 adds `session_purged`, which
  neither supersedes nor is superseded by `session_deleted`.
- **P3 gap (2026-12-15, PR 887's cuts; `backend`).** **The schema comparison does not report extra live sequences.**
  A sequence the database has and a fresh bootstrap does not is not a difference it names.
- **P3 hygiene (2026-12-15, PR 887's cuts; `backend`; latent).** **`diffIndexes` compares predicate trees with
  column numbers.** The expression trees of a partial index's predicate hold `attnum`s, which differ when a column
  was dropped and re-added; nothing in a fresh database has one, so it cannot refuse a good database today. The
  comparison maps column numbers to names, as the constraints' does.
- **P3 note (2026-12-15, PR 887's cuts; by design).** **SQLite refuses a statement edit that is not a layout
  difference.** The SQLite comparison reads each table's `sqlite_master.sql` against a fresh bootstrap's with the white
  space normalised, so a hand-edited `CREATE` of any kind is `conflict.schema_outdated`; that is the intent.

## Found by the forward of 2026-12-19 and the timing tests it led to

- **P3 hygiene (2026-12-19, PR 1000; `backend`).** **The named-watch test's poll loop can lose a race with the engine's
  output capture.** `TestAWaitByTheNameOfAWatchOnAHost` in `module/coding/remote_process_test.go`
  (its `for len(h.notices()) == 0 { h.poll(a) }` after `h.tell("go", "ack")`) moves the injected clock a minute per
  poll against a wait whose timeout is 600 s, so the loop can pass the deadline if the engine's capture of an
  already-printed line lags by ten or more polls. PR 1000 fixed the two tests that failed on a real runner (an exit
  wait; the first call after an idle stop) by moving the clock only after the real event was observed; this loop has
  the same shape, and the real event there is the output's capture. Direction: wait for the captured output through
  `process output` without moving the clock (bounded by `within`), then poll once.
- **P3 gap (2026-12-19, PR 992's seatbelt runs; `backend`).** **What a file snapshot adds to a shell command is not
  measured.** The stand-in Workspace daemon has the engine's snapshots off by default and only the conformance check
  turns them on (`daemontest.Config.Snapshots`): with them on, two tests of main's that start real processes beside an
  injected clock failed three times in three on the seatbelt runner and once on an integration runner, and passed
  with them off. The real daemon's default has them on. Direction: measure the start and the exit of a shell command
  with snapshots on and off, under Seatbelt and on an AgentCore host, and write a Workspace row if the cost is large.
  No run is owed from `devops`.
- **P3 gap (2026-12-19, PR 1006's review; `backend`; harmless today).** **A child's `held` event is dropped at a fork
  or an import.** The event (`child_event`, `event: held`: a child holds a call addressed to its parent) is a fact
  of the child's own that its spawn binding delivers; a fork copies a session's rows up to a point and an import
  reads an archive, and neither is checked to keep or re-deliver the event, nor the hold it tells of: a parent in
  a forked session may wait for a hold it was never told of. The hold itself is in the child's state and an
  operator still sees and answers it; a parent that missed the event does not ask its client. Built behavior to
  check: what a fork at a point after the hold, and an import of an archive with one pending, give the parent.
  `docs/2026-12-19-design-child-holds.md`.
- **P3 gap (2026-12-19, PR 981's review; `backend`; harmless today).** **The fork's blob scan adds an uncopied actor's
  required state reference.** `ScanFork` collects the state reference of every actor the fork lists, including one
  whose rows the fork does not copy, so the copy asks for a document it need not carry. Nothing reads the extra
  document, and a missing one is `not_found.fork_blob` only if the origin lacks it, which a purge of the origin's
  own home would cause; the scan should skip an actor the plan leaves out.
- **P3 gap (2026-12-19, the purge of a coding workspace; `backend`; ruled 2026-12-19).** **A purge removes the mirror's
  workspace branch but not the mirror's remote-tracking reference.** The ruling: a purge leaves the remote's branch
  (the remote is not the node's to erase from) and removes the bare mirror's own `refs/remotes/origin/arbor/<session>/…`
  reference, so the mirror holds nothing of the session; an erase deletes the remote branch only behind an opt-in
  setting. PR 976 built the mirror's branch and snapshot-ref removal (`RemoveWorkspaceRefs`); the remote-tracking
  reference is a small follow-up there.
- **P3 hygiene (2026-12-21, PR 1017's review; `backend`).** **`ledger_since_steps` fetches a column its main reader drops.**
  F-8 put the step's projection on the row (`turn_step.projection`) and the archive reads it through the ledger's
  step statement (`SnapshotQuery{Ledger: true}` builds each `LedgerEntry.Step` from `ledger_since_steps`, and the
  archive file's step rows are those entries'), so the statement selects it; the views' page (`get_session`, the
  ledger view) never uses it and the actor-ledger page leaves it out on every store. Cost: one nullable `jsonb`
  column on a hot read (NULL for steps that set none). Direction: split the read, one statement for the page the
  views walk and one for the archive's, each with its own plan pin (`#b83162` is the current key), if a measure
  shows the column costing on a session with many projections.
