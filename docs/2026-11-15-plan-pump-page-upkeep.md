# The upkeep of the pump's page: a plan

**Plan · abandoned 2026-11-15 after step 1, see `docs/2026-11-15-report-pump-page-upkeep-measure.md` · written by `backend`.**

Written 2026-11-15, the last pull request of ST-5. Nothing here is built. It plans the node service that rebuilds the
two partial outbox indexes when they have bloated, so that `TestThePumpsPageAfterAnOutageReadsAsRecorded` can turn
green. Its facts are `docs/read-write.md` §4.6 (*The pump's page and its plan test*, *The pump's page from a node's own
writes*, *What heals it and what does not*), §10 and `docs/tasks.md` (ST-5, the P1 row on the pump's page). Where a
figure is not quoted from there it says "to measure" and names the measurement; where a Postgres fact was run it says
what was run (section 12), and where not, "from Postgres's documentation, not checked here".

## Decisions for the coordinator

1. **Is the upkeep on by default?** Yes (the owner's rule: the default path never needs an operator). Off by a live
   tunable `runtime.index_upkeep` (enum `on`, `off`, default `on`), read at each reflect tick like `runtime.store_wait`.
2. **Tunable or constant for the rule?** Constants, in the root's service file. The only knob is the on/off one. A
   threshold an operator sets wrongly turns a cure into a loop; the measurement of section 2 sets the numbers once.
3. **The threshold.** An index is bloated when its file is at least 32 pages and more than four times the pages its live
   rows need (live rows divided by 40 an agent index page, by 150 a position index page), counted up to 10,000 live
   rows; at 10,000 live rows the index is not judged (the backlog is large, the index is big for a reason). The
   smallest red measured is 133 pages for 5 live rows (§4.6), so 32 sits 4x below it. Its flip point is not measured:
   step 1 measures it, and the numbers are changed there if it lands below 32.
4. **The cadence.** Five minutes by the node's clock, in its own service beside `store_maintenance.go`, not inside the
   maintenance read (that one reads twice before it warns; this one acts on one read). A bloated index costs a pump
   read 0.16 to 1.64 ms more (§4.6), so five minutes is cheap. No nudge from the sweeper in v1.
5. **The lease.** A session-level Postgres advisory lock on the rebuilding connection (section 3). No table, no module's
   table, no schema change; it goes with the connection if the holder dies.
6. **The warning's name.** `store_index_bloated`, live, in the family of `store_autovacuum_off` and
   `store_never_analyzed`. Raised only for what the node cannot cure: a role that cannot rebuild, or a rebuild blocked on
   six passes in a row. Not raised for a bloat the next pass will cure.
7. **The build waits for your yes** (ST-5's last clause). Step 1 (measure) is small and changes no product file; steps
   2 and 3 are the build.

## 1. What is wrong, in one paragraph

Every outbox row passes through `outbox_unpumped_agent_pos_idx` and `outbox_unpumped_pos_idx` (written undelivered,
then marked). Their files grow with every row that ever passed and do not shrink: after an outage or with a slow follower
the agent index holds 133 to 217 pages for 5 live rows, against 2 pages after a rebuild (§4.6, the sequences table).
The planner costs an index by its file, so after `ANALYZE` the pump's page reads the subject's whole delivered history by
`outbox_pos_idx` (1,200 rows at 1,200 delivered, 12,000 at 12,000). Ordinary traffic, autovacuum and `VACUUM` do not heal
it; `REINDEX INDEX CONCURRENTLY` of both indexes does, on every plan and on a connection holding its red plan, in 11 to 42
ms (§4.6, the upkeep table). The red is in `store/postgres/plans/streams/pump_page_outage_test.go` (`pumpPageOutageRed`, six cells).

## 2. The trigger (question 1)

**What a node reads.** For each index: `pg_relation_size(index) / 8192` (a catalog and file-size read; the maintenance read
already does it for tables, `store/postgres/maintenance.go`), and the live undelivered rows, counted with a cap:
`SELECT count(*) FROM (SELECT 1 FROM outbox_event WHERE pumped_at IS NULL AND for_whom <> '@none' LIMIT 10001) x`. One
statement serves both indexes, since both hold the same rows. Cost: two catalog reads and an index read of at most 10,001
entries. Run on a scratch table: 5 live rows counted in 0.33 ms (section 12); the cap's worst case is to measure on the
real table at 10,001 live rows.

**The rule**, per index, with `live = min(count, cap)`:

    bloated  =  count < cap
             and pages >= floor
             and pages > 4 * ceil(live / perPage)

with `floor = 32`, `cap = 10,000`, `perPage = 40` for the agent index and `150` for the position index. All four are
constants (decision 2). The per-page figures are deliberately low (a low figure expects more pages, so fewer false
triggers). Observed on the scratch table with 37-character ids (section 12): a healthy, built-by-inserts agent index held
about 69 entries a page (120,000 live rows, 1,746 pages) and about 120 after a rebuild (997 pages); the position index
about 363 (330 pages). At these constants a healthy agent index is then about 0.58 of the pages the rule expects (1,746
against 120,000 / 40 = 3,000) and the position index about 0.41 (330 against 800), and the rule asks for 4x: a margin of
about seven times. (That scratch table sat above the cap, where the index is not judged; the same ratio under the cap is
to measure in step 1, with a healthy index under 10,000 live rows.)

**The rule and its constants live in one place**, the root's service: a pure function over the facts the store reports
(pages, live rows, validity, the leftovers). The store judges nothing. The function is tested in the unit suite.

**Against the flip.** §4.6 measured red at 133 pages (slow follower, 1,200 delivered), 135 (12,000), 145 and 217
(outage), 160 (after 5,000 more turns); and green at 2 pages for 41 live rows (`pumpSeed`). Nothing between 2 and 133 was
measured, so the flip point is **to measure** (step 1: grow the index by churn to 4, 8, 16, 32, 64 and 128 pages, `ANALYZE`,
read the page step's plan on the first call, the kept plan and the generic plan, for both the outage shape and the
slow-follower shape). 32 is a guess 4x under the smallest known red; it moves if the measurement says so. **The flip is
not pages alone**: in §4.6, on one seed, a backlog of 1 reply read the partial index and a backlog of 5 lines read the
delivered history. So step 1 measures the flip over the index's pages AND the subject's backlog (1, 5, 50, 500 rows), in
both shapes. **How long the cure lasts** is to measure too, and could change the design: after a rebuild, ordinary traffic
(delivered the pump's way) and the slow-follower shape, with autovacuum at its defaults, recording the index's pages and
the page's plan over turns until the rule trips again, in rows passed and in time at the load test's rate. The position
index's pages in the outage are not quoted in §4.6 (the test logs them: "after the outage and the sweep"): read them from
that log in step 1; whether a bloated position index changes any plan is also to measure (the sweeper's chunk reads it).

**One rule or two.** One rule, two parameter sets, judged separately and rebuilt separately: the two indexes have different
entries per page, and the position index is the sweeper's, not the pump's page's. Both are rebuilt when either trips if
the agent index is the one that tripped (they bloat together, §4.6: both blocks 2 after); the position index alone is
rebuilt alone.

**Hysteresis.** Three things, in order of strength:
- The cap. During an outage the backlog is large, the count reaches the cap, nothing is judged, nothing is rebuilt. The
  rebuild happens after the drain, which is when the page turns red (§4.6: the red state is after the sweeper's marks).
- A minimum gap of 30 minutes per index per node, and after a rebuild that failed by timeout or lock, the gap doubles up
  to an hour. Node-local memory; across a fleet the lease serializes and the rule itself is state-based, so at worst each
  node does one rebuild an interval.
- The rule is a state test, not an event: an index that is not bloated is never touched, so a table that bloats again
  at once is rebuilt at most once an interval, and each rebuild costs 11 to 42 ms (§4.6).

## 3. Who rebuilds (question 2)

Candidates found, and why they do or do not fit a job of the store itself:
- The schedules module's run lease (`module/schedules`, its own tables `schedules_run`, `schedules_firing`): a module's
  table. A store-native job may not use it.
- The quality module's leased cursor (`quality_follow`), the connections module's refresh lease on its status row
  (`ClaimRefresh`, `module/connections/refresh.go`): the same, modules' tables.
- The kernel's lease (`Claims`: `ClaimAgent`, `RenewLeases`, `ReleaseLease`): a lease on an actor. It has no row for a
  job of the database, and a feature does not add a method to `CoordinationStore` (CLAUDE.md).
- **A Postgres advisory lock.** The store already takes advisory locks for its own jobs (the catalog's and the directory's
  schema and numbering, `catalog/store/postgres/store.go`: `pg_advisory_xact_lock(hashtext(...))`). A session-level
  `pg_try_advisory_lock(hashtext('arbor.index_upkeep.' || <the schema's name>))` on the connection that runs the rebuild fits (the
schema's name in the key: two Arbor schemas in one database do not hold each other up): no table, no new
  schema, one winner, and it is released when that connection's backend ends.

**What the lease is:** the advisory lock, taken with `pg_try_advisory_lock` on a connection the pass takes out of the
pool for itself. A node that does not get it does nothing this pass and says nothing. Two reasons it is safe even if the
lock were skipped: `REINDEX CONCURRENTLY` of two indexes of one table takes `ShareUpdateExclusiveLock` on the table, which
conflicts with itself: a second one waited and was cancelled by `lock_timeout` with SQLSTATE 55P03 (section 12). The lock
only saves the second node the wait and the duplicate work. Finding a leftover needs no lock; removing one does.

**When the holder dies mid-rebuild.** The lock belongs to the backend that runs the `REINDEX`, so it lives as long as
that backend does: an orphaned backend still rebuilding keeps the lock and no one else rebuilds or cleans up under it. When
the backend is gone (cancelled, terminated, or finished) the lock is gone, and the next pass of any node takes it and
finds what is left (section 5). Whether a backend whose client vanished stops its `REINDEX` by itself is
`client_connection_check_interval`'s question: from Postgres's documentation, not checked here. Either answer is safe.

**A pooler in transaction mode** (PgBouncer and the like) breaks a session lock, and `SET` on a connection. The node's
connections are direct today (`store/postgres`: `pgxpool`); a deployment behind a transaction pooler loses the lease and
keeps the table-lock conflict above. To state in the document the builder writes to the operators.

## 4. The rebuild (question 3)

The judgement and the search for leftovers are plain pooled reads, every pass. Only a pass that has something to rebuild
or to drop takes a connection for itself: taken from the pool with `Acquire`, then `Hijack`ed and closed at the end of the pass (a pool returns a
connection with its `SET`s: in the scratch run a `statement_timeout` set for one check was still in force when the next
check got that connection back; one `SET` there is one too many in a shared pool): `SET lock_timeout = '10s'`,
`SET statement_timeout = '2min'`, take the advisory lock, `REINDEX INDEX CONCURRENTLY <index>` for each tripped index, one
after the other, outside a transaction block (inside one it is refused: SQLSTATE 25001, checked). The index names come from
`pg_class` joined to `pg_index` for the table `outbox_event` and the schema the maintenance read resolves (`Schema`), never
built from a string the node was given.

**Locks and waits.** `REINDEX CONCURRENTLY` held `ShareUpdateExclusiveLock` on the table and the index (checked): it blocks
no insert, update or delete, only schema changes, `VACUUM` and another rebuild of the table. It waits for transactions
that hold an older snapshot (a `virtualxid` ShareLock not granted while a `REPEATABLE READ` transaction was open, checked).
While it waited, an insert and a mark on the table took 0.27 to 0.88 ms (checked, scratch table). So a long transaction
makes the rebuild wait, not the writers. The bound is `statement_timeout`: 2 minutes (a constant; a rebuild at 120,000
rows takes 65 ms without waiting, section 12). Whether `lock_timeout` also bounds the wait for old snapshots is **not
checked** (the check was confounded by a leftover `statement_timeout`; to measure in step 1). The statement timeout is
the bound that was checked: it cancelled a waiting rebuild at 300 ms.

**What it costs writers.** §4.6, six goroutines committing and reading beside each upkeep: 11 to 42 ms for the rebuild, the
slowest commit 9.4 to 30 ms (the load's own, the same with `ANALYZE` alone), at 1,200 and 12,000 delivered over 20 rounds
and 1,200 over 100 rounds (about 100,000 rows through the index); WAL 43 to 162 KB. At **1,200, 12,000 and 120,000
undelivered rows** (the backlog the cap lets the rebuild skip, and which the 120,000 case is for) the writers' latency
during a rebuild is **to measure** in step 1, six committers, median and worst of the commits beside. Scratch, no
writers: rebuilding both indexes took 1.1 and 1.5 ms at 1,200 live rows, 1.8 and 5.2 ms at 12,000, 15.9 and 65.3 ms at
120,000 (section 12). The cap means the upkeep never runs at those backlogs; the measurement is the bound for a node that
is rebuilt after one.

## 5. An interrupted rebuild (question 4)

Checked: a rebuild cancelled by `statement_timeout` (SQLSTATE 57014) and one whose backend was terminated (the client sees
57P01) each left `<index>_ccnew`, `pg_index.indisvalid = false` and `indisready = true`, beside the original, which stayed
valid. `indisready` true means writers still maintain the leftover until it is dropped: it costs every outbox write, so
it is removed at once. `DROP INDEX CONCURRENTLY <name>_ccnew` removed it (checked), and the retry succeeded.

- **Finding it** (at boot, before the first judgement, and at the start of every pass, under the lock):
  `SELECT c.relname FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE NOT i.indisvalid AND i.indrelid =
  'outbox_event'::regclass AND c.relname LIKE '%\_ccnew%'`. A non-owner reads `pg_index.indisvalid` (checked).
- **Removing it**, only by the lock holder (so never under a rebuild that is still running: that rebuild's backend would
  still hold the lock), with `DROP INDEX CONCURRENTLY` on the same connection. The boot does the finding and the removal
  too, but takes the lock first and never waits for it.
- **Retry.** The next pass, the rule still true, the gap doubled (section 2).
- **A leftover that cannot be removed** is a warning. The role may rebuild yet not drop: with `MAINTAIN` on the table a
  rebuild succeeded and `DROP INDEX` was refused with SQLSTATE 42501 "must be owner of index" (checked, section 12).
  `store_index_bloated` then says: "an invalid index <name> was left by an interrupted rebuild and this node's role
  cannot drop it; run `DROP INDEX CONCURRENTLY <name>`".

## 6. A role that cannot rebuild (question 5)

Checked on Postgres 17.5: a role with `SELECT, INSERT, UPDATE, DELETE` on the table and no ownership is refused by
`REINDEX INDEX CONCURRENTLY` with **SQLSTATE 42501**, "permission denied for index <name>"; `REINDEX TABLE` the same
("permission denied for table"). `GRANT MAINTAIN ON <table>` (a 17 privilege) and membership in `pg_maintain` each made
the rebuild succeed. So the need is ownership of the table or `MAINTAIN` on it. The node's role owns the tables when it
ran the migrations (the tests migrate with the pool's own role, `integtest.NewPool`); a deployment migrated by an admin
and run by a smaller role is the case.

- **Detect, then try rarely.** The first 42501 from a rebuild sets "cannot rebuild" in the node's memory and raises the
  warning. While the warning stands the node tries again at the longest gap (an hour), so a grant made by the operator is
  picked up without a restart, as the warning's own words promise. (A probe by `has_table_privilege(..., 'MAINTAIN')` is possible and is from
  Postgres's documentation, not checked here; the error is checked and is what the node trusts.)
- **The warning.** `store_index_bloated`, raised while the rule says bloated and the node cannot cure it. Its words:
  "The outbox's partial indexes are bloated (<index> is N pages for M live rows), which makes the pump's page read a
  session's delivered history. This node's role cannot rebuild them. As the table's owner run `REINDEX INDEX
  CONCURRENTLY <index>;` for each, or `GRANT MAINTAIN ON outbox_event TO <role>;` (Postgres 17) and the node does it."
  The index names, the sizes and the role's name are in the reason; the table and index are the schema's.
- **Cleared** at the first pass that judges the index healthy (an operator rebuilt it); it logs "cleared: ..." as
  `store_maintenance.go` does. The path is the existing one: `domain.NodeWarning` held in memory by the service and
  returned from `liveWarnings` (`identity_issuer.go`) to `runtime.Deps.LiveWarnings` and `httpapi.Deps.LiveWarnings`,
  so it is on the reflection (`GET /v1/admin/nodes`), on `/healthz` for `admin:read`, and in `views/attention` as a
  `node` item (`usecase/env_views.go`: `nodeItems`, one per code, the nodes named). `MaxLiveWarnings` is 8: four live
  codes exist, this is the fifth.
- Also raised, with other words, when a rebuild was blocked (timeout 57014 or lock 55P03) on six passes in a row (about
  30 minutes at five-minute passes, longer with the doubling): "a long transaction keeps the rebuild from finishing".

## 7. SQLite and memory (question 6)

Nothing runs. The service exists only for a store that says it can (the `maintenanceReader` pattern: an optional interface
`*postgres.CoordinationStore` implements; SQLite and memory do not, so the holder is nil and no warning is ever raised).
SQLite's pump read is asserted to seek `outbox_unpumped_agent_pos_idx` with no scan, no sort, no walk of the key
(`store/sqlite/backlog_plan_test.go`, `TestBacklogReadsSeekTheirRows`, after `ANALYZE`, on a seed of 101 sessions). SQLite's
planner costs from `sqlite_stat1` row estimates, not the index's file size, and its pump statement is not a plan kept per
connection; so the planner's input that goes wrong here is not there. That test seeds young and does not churn; a
SQLite file aged by an outage was **not measured**: step 1 adds that read (the same outage sequence on SQLite, the plan and the
rows read), so that "SQLite does not have it" is shown and not read off the planner's documentation.

## 8. What else it cures (question 7)

The kept-plan family of §4.6 and `youngPlanRed` (`store/postgres/youngplan_red_test.go`, 68 cells on the whole grid). The
upkeep cures the one cause: partial-index file size. Cells by cause:

| Red cells | Cause | Cured by upkeep |
|---|---|---|
| `pumpPageOutageRed`, six cells (`pump_page_outage_test.go`) | the agent index's size | **yes**: §4.6, the page reads the backlog alone after `REINDEX`, on the first call, the kept plan and the generic plan, and on a connection holding the red plan |
| `pumpPageRed`, the SQL-written seed (`pump_page_test.go`) | the same cause on a seed no store path writes | **unknown**: §4.6 says the `REINDEX` heals the pump's seed; this seed's heal is not recorded. To measure: run that test's seed through the rebuild |
| the slow-follower sequences (§4.6, 1,200 and 12,000) | the same | **yes**, by the same table (the upkeep table was measured on the outage seeds; the follower seeds are red the same way, to confirm in step 3's test on both shapes) |
| `_stream_backlog_undelivered` (4 cells: no statistics, analyzed young, and the two `VACUUM at round 2` variants; `redByCost`) | the sweeper's chunk, read by cost with scans off, on a young seed | **unknown**: the cells' state is young tables, not churn; to measure: run the survey after a `REINDEX` of both indexes |
| `_stream_backlog_general` (`redNoIndex`) | matched in Go; no index serves it | no |
| `fork_session` and `import`'s inserts into the outbox, `claim_due_agents`, `sweep`, `_maybe_close_session`'s terminate reason, `_remove_rows`' key-for-update, `_check_bindings` | no index serves the read, or tables other than the outbox | no (they do not read the partial indexes by their text; plans not re-read here) |
| the Go statements (`redGo`: the views, `session_head`, the store's `SELECT … FROM v_…`) | a plan made young and kept, sent from Go, which the procedures' `SET enable_seqscan = off` does not reach | no |
| `outside_since`, `_remove_rows`' delete of the outbox by session, `_maybe_close_session`'s `EXISTS` over the outbox (`redByCost`, held) | by cost, a plan kept from the young tables | **unknown**: they read `outbox_event` by the full index or the key, not the partial ones, by their text; confirm by the survey after a rebuild |
| the plan made young and kept in general | a statement planned at a page and kept for the connection's life | no; `enable_seqscan = off` (§10, 2026-11-13) cured the sequential-scan kind; what is left is the checked-in list. A rebuild invalidates plans of statements that name the rebuilt index (section 12, the oid changed and the held statement ran) but the others stay |

## 9. Observability (question 8)

Names in the existing scheme; no new facet (none: no domain entity gains an id; `module.name` and `node.id` already
stamp). Span `arbor.store.reindex` around each rebuild (attributes: `store.index`, `store.pages_before`, `store.pages_after`,
`store.live_rows`, `store.outcome`: `rebuilt`, `refused`, `blocked`, `timeout`, `failed`), and `arbor.store.upkeep` around
a pass. The telemetry constants beside `MetricStoreCalls` in `telemetry/facets.go`: a counter
`arbor.store.reindex.count` by `store.index` and outcome, a histogram of seconds `arbor.store.reindex.duration_seconds`,
a counter `arbor.store.index_leftover.removed`, and a gauge-like read of the pages per index
(`arbor.store.index.pages`, observed by the service from its last read, not by the metrics scrape; a scrape never reads
the store). Logs, in context (`InfoContext(ctx, ...)`, `TestLogLinesCarryTheirContext`): one line per rebuild ("rebuilt
outbox_unpumped_agent_pos_idx: 217 pages to 2, 18 ms"), per refusal (the SQLSTATE, once), per leftover removed, per warning
raised or cleared (the shape `store_maintenance.go` uses). The index names are the schema's, never user data.

## 10. The tests that would hold it (question 9)

| Test | Where | What |
|---|---|---|
| the outage turns green | `store/postgres/plans/streams/pump_page_outage_test.go`: `TestThePumpsPageAfterAnOutageReadsAsRecorded`, edited | after one pass of the service on `outageSeed`, the page step reads the backlog alone on all six cells; `pumpPageOutageRed` is replaced by the green expectation, the test's name changes with it (and `docs/tasks.md`'s P1 row closes, by the pull request) |
| the rule on seeded sizes | the root's unit suite (a pure function: no Postgres) | over (pages, live, which index): the floor, 4x, the cap (120,000 live rows: not judged), both parameter sets, a healthy index UNDER the cap not tripped (its pages from step 1's measurement), a 997-page index with 5 live rows tripped |
| the service's own logic | the root's unit suite, against an in-memory fake of the optional interface that models the failures (refused, blocked, timed out, a leftover, a leftover that cannot be dropped) | the gap and its doubling, six blocked passes, the warning raised and cleared, `off`, the retry at the longest gap after a refusal, no connection taken on a pass with nothing to do |
| two nodes, one rebuild | the root's test with two services on one Postgres and fake timers | a third connection holds the advisory lock: both services do nothing; released: exactly one rebuild (the index's oid moves once), the other finds it healthy |
| an interrupted rebuild's leftover | `store/postgres/upkeep_test.go` | an old-snapshot transaction open, the test cancels the rebuild's backend when `pg_stat_activity` shows it waiting (`pg_cancel_backend`): `_ccnew` invalid is found, dropped, and the next pass rebuilds; no sleep, the wait is on the activity read in a loop of reads bounded by a context |
| a role without the right | the same, the wake path's setup test's shape (`CREATE ROLE`, a pool with its user: `TestMaintenance_ARoleWithNoRights`) | 42501 once, no second try, the warning raised with the index names, cleared after the owner rebuilds; with `GRANT MAINTAIN` the node rebuilds; the non-droppable leftover raises the other words |
| nothing on SQLite and memory | the root's test | the service is not started, `warnings()` is empty, no `store_index_bloated` ever |
| the slow follower's shape | `plans` | the same turn to green on `outageSeed`'s follower variant (§4.6, "a slow follower") |
| unchanged | the stress and contract suites, `TestKeptPlansOfTheThisOrAllProcedures`, the young-plan survey | none edits them; the survey is re-run after step 3 and its list is changed only if a cell moves, with its reason |

The service's cadence is read through the injected clock and timers (`m.clock`, `m.timers.After`), as `storeMaintenance.run`
does, so no test waits; the tests never sleep (`TestTestsNeverSleep`).

## 11. Steps, sizes, and when the builder stops (question 10)

1. **Measure** (S, `tests/load`, the `measure` tag; no product file). The flip point (section 2); the writers' latency
   during a rebuild at 1,200, 12,000 and 120,000 undelivered rows; whether `lock_timeout` bounds the wait for old snapshots;
   the position index's pages in the outage and what a bloated one changes; the SQLite outage read; the cap's cost at 10,001
   live rows, and the capped count on a bloated index before any vacuum; the flip over pages and the subject's backlog (1, 5,
   50, 500), in both shapes; how long the cure lasts (section 2). Before and after, on Postgres, in the outage and the slow-follower shapes at 1,200 and 12,000 delivered: the
   pump's read's rows read and time (baseline §4.6: 1.55 ms against 1.39 and 2.96 against 1.32; 455 against 314 and 616
   against 182 buffers), taken again here as the "before" of step 3.
2. **The store's part** (M, `store/postgres`, an optional interface beside `Maintenance`): `IndexHealth(ctx)` (pages, live
   rows, validity, the leftovers), `RebuildIndexes(ctx, names)` (the connection, the lock, the timeouts, the classification of
   42501, 55P03, 57014), the leftover removal; `upkeep_test.go`'s cases. No SQL file changes (nothing is created: no
   schema, no table, no procedure).
3. **The service** (M, the root): `store_index_upkeep.go` beside `store_maintenance.go` (`run`, `refresh`, `apply` in its
   shape; `liveWarnings` takes it), the constant `WarningStoreIndexBloated`, the tunable `runtime.index_upkeep`, the
   telemetry names, the outage test turned green, a file in `docs/console-handoff/` (the shape of the 2026-11-14 one), and
   the documents (`docs/read-write.md` §4.6, `docs/model.md`'s warnings row, `docs/tasks.md`'s rows). Measured after: the
   pump's read after one pass in both shapes.

Each a pull request; 2 and 3 only on your yes, after step 1's report (a dated record). The build is two M pull requests
where ST-5's estimate said one M: inside the L the owner approved. **The builder stops and comes back** if: a rebuild stalls the writers past
1 s (the slowest commit beside it was 9.4 to 30 ms in §4.6: a bound of 100 ms for the commit median and 1 s for the worst
is the line); a kept plan on a held connection does not pick the rebuilt index up on its next call (the checks here say it
does, section 12, and §4.6 measured the heal on the held connection; if the page is still red there, the plan needs a
reconnect and the design changes); the flip point is below 8 pages (the floor is then wrong, and a rebuild would run
too often); ordinary traffic trips the rule again inside the 30-minute gap after a rebuild (a rebuild that holds for a
minute in thirty is not the cure, and the backlog table goes back to the coordinator); `lock_timeout` does not bound the old-snapshot wait and `statement_timeout` is the only bound; the position
index's bloat changes a plan the rule does not see; the survey's red list moves for a reason other than the outbox's.

## 12. Postgres facts, run and not run

Run on the embedded Postgres 17.5 of `store/integtest` in a scratch integration test (a table with the same two partial
indexes and the full one, columns `pos`, `agent_id` (37 characters), `pumped_at`, `for_whom`; the file is deleted, it was
not committed); the pump's tables were not used for sizes.
- `REINDEX INDEX CONCURRENTLY` in a transaction block: SQLSTATE 25001, "cannot run inside a transaction block".
- Locks of a rebuild waiting behind an old `REPEATABLE READ` snapshot: `ShareUpdateExclusiveLock` on the table, the index and
  `<index>_ccnew`; a `virtualxid` `ShareLock` not granted. An insert and a mark beside it: 0.27 to 0.88 ms.
- A second rebuild of an index of the same table while one waited, `lock_timeout` 300 ms: SQLSTATE 55P03 after 302 ms.
- `statement_timeout` 300 ms behind an old snapshot: 57014 after 302 ms, leaving `<index>_ccnew`, invalid, ready; the
  original valid. A terminated backend (57P01 to the client): the same leftovers on both indexes. `DROP INDEX CONCURRENTLY`
  of them: ok; the retry: ok.
- The plan a held connection keeps: a prepared statement run seven times, the index rebuilt from another connection (its
  oid 16774 to 16775), the next call ran with no error and its plan was an Index Only Scan of the rebuilt index. This shows
  the kept plan is not stranded; it does not show the red plan turned green, which is §4.6's measurement (quoted), not
  repeated here.
- Sizes (scratch): at 1,200, 12,000 and 120,000 live rows the position index 6, 35, 330 pages and the agent index 16, 153,
  1,746; after a rebuild 6, 35, 332 and 12, 103, 997. After marking all but 5 delivered and `VACUUM`: 332 and 997 pages,
  unchanged (the file never shrinks); a rebuild: 2 and 2 pages, 13.9 ms for both. `pg_relation_size` reads the file, the
  size the planner costs (the planner using it is from Postgres's source, not checked here; consistent with §4.6's cure).
- Privilege: 42501 for a role with DML rights only (index and table forms); `GRANT MAINTAIN` ok and the rebuild ok;
  `GRANT pg_maintain` ok and the rebuild ok; `DROP INDEX` as that role: 42501 "must be owner of index"; the role reads
  `pg_index.indisvalid`.
- `server_version` 17.5.

Not run, from Postgres's documentation: whether a backend notices a dead client mid-`REINDEX` (`client_connection_check_interval`);
whether `lock_timeout` bounds the wait for old snapshots; `has_table_privilege(..., 'MAINTAIN')`; who owns the new index
when a `MAINTAIN` holder rebuilds; behaviour behind a transaction-mode pooler; a managed Postgres's own reindex policy.

## 13. What it leaves (question 11)

- **The window** between bloat and the next pass: up to five minutes plus a rebuild, a pump read costing 0.16 to 1.64 ms
  more (§4.6: 1.55 against 1.39 ms at 1,200, 2.96 against 1.32 at 12,000; rough, at load 16 to 24). A nudge from the
  sweeper when it drains would close it, and is not taken: `runtime` imports `domain` and `telemetry` only, and the sweeper
  reads 500 rows a tick, so the drain itself takes minutes (§10, the next item, the sweeper's drain).
- **The cap's blind spot**: a node whose backlog stays above 10,000 live rows is never judged. It is not red then (the
  index is big for a reason); to measure in step 1 whether a 10,000-row backlog with a bloated tail is red.
- **A deployment with its own reindex policy** (a managed Postgres, a DBA's cron): the node still judges and, finding it
  healthy, does nothing; a deployment that wants to own it sets `runtime.index_upkeep` to `off`, and then gets the warning
  only if its own job fails to keep up (the warning is raised for bloat the node will not cure, and `off` is that).
- **Alternatives not taken.** `pg_repack`: an extension, a role, a binary outside the node; the node's default path needs
  none of them. A backlog table replacing both partial indexes (candidate A, §4.6): bounded in every red cell and the write
  within the spread, but a table every commit, fork, import and archive must keep consistent; the coordinator reopened it
  and the upkeep cures the same state in milliseconds. `VACUUM`: measured not to heal (§4.6). A `fillfactor` or an index
  with a different shape: not measured.
- **Not cured**: the red cells of section 8 marked no or unknown; the prev search's red on a typed stream binding
  (`_stream_prev_search`, §4.6, B's remainder).
