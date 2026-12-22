# K-23: the cure for a plan kept from a young database, as built (report)

**Report · written by `backend` 2026-11-17.** These are the figures behind the build of the plan
`docs/2026-11-17-plan-k23-young-plans.md`, with the coordinator's rulings on its step 0. They were measured on a
development machine (an M5 Pro, embedded Postgres 17, autovacuum off), not a runner, one test process at a time.
Each statement below says whether it was measured, read in the code, or inferred.

## What was built

- **Go statements: pgx's `cache_describe` exec mode on the node's pool.** `postgres.ParsePoolConfig` and
  `postgres.NewPool` (`store/postgres/poolconfig.go`) set `QueryExecModeCacheDescribe` unless the URL names
  `default_query_exec_mode` itself, which keeps an operator's choice. The node opens through them (`external.go`:
  `openPostgres` and `Migrate`). The tests' pools do too (`store/integtest`), so the tests run the mode production
  runs. pgx caches each statement's description and sends every call as an unnamed statement with its parameters,
  so the server plans each call for its values and a connection keeps no generic plan of it (read: pgx v5.11.0's
  `conn.go`). A procedure's own statements are unaffected: plpgsql caches its plans whatever sends the outer call.
- **Three procedures: `SET plan_cache_mode = force_custom_plan`**, beside their `enable_seqscan = off`:
  `_remove_rows` (archive and purge), `outside_since` and `session_steps` (the snapshot). None is on a turn's path.
- **Not on `fork_session`, `_maybe_close_session` or `actor_ledger_page`** (the coordinator's rulings; see below).
- **K-23's condition, as a test.** `TestNoStatementOfThePlanesOrModulesIsSlowerKeptThanFresh`
  (`store/postgres/keptplan_k23_test.go`, integration, skipped unless `ARBOR_KEPT_PLANS=full`, a nightly job's).
  It runs the planes' and modules' contract suites on a connection that planned while the tables held a few rows
  after an `ANALYZE`, grows the tables, and asserts that no statement is slower kept than fresh (held median ≥ 2×
  fresh and ≥ 0.5 ms more).
- **The kernel's list.** The survey's `youngPlanRed` lost the cells that went green, with a dated paragraph.

## The cost of `cache_describe` (measured, step 0)

The same probes as the plan's, today's mode against `cache_describe`, alternated by run. Each figure is on minus off
in ms, the median of the by-run differences, each run the median of 50 calls after 12. The 7-run columns are the
measurement the coordinator ruled on. The 3-run columns are given beside them because at 2,000 actors they were
noisy (load average 3.1 to 3.3 for the 3 runs; 9.5 falling to 4.2 for the 7).

| Path | Off at 20,000 | 7 runs, 2,000 | 7 runs, 20,000 | 3 runs, 2,000 | 3 runs, 20,000 | Round trips per call |
|---|---|---|---|---|---|---|
| a commit of one reply | 0.85 | +0.008 | +0.016 | +0.003 | +0.013 | 1 / 1 |
| a three-step turn (3 commits) | 2.2 | +0.020 | +0.032 | +0.050 | +0.027 | 3 / 3 |
| a commit of three sends | 0.92 | +0.012 | +0.012 | +0.083 | −0.019 | 1 / 1 |
| a burst of 100 | 3.15 | +0.007 | +0.005 | +0.070 | +0.006 | 1 / 1 |
| the poll, nothing due | 0.19 | +0.040 | +0.042 | +0.042 | +0.043 | 3 / 3 |
| the poll, 5 due | 1.24 | +0.226 | +0.198 | +0.180 | +0.210 | 13 / 13 |
| `ClaimAgent` | 0.25 | +0.065 | +0.071 | +0.074 | +0.070 | 5 / 5 |
| the binder: a parent's claim | 0.26 | +0.076 | +0.067 | +0.078 | +0.064 | 5 / 5 |
| the binder: a parent's commit | 1.17 | 0.000 | +0.020 | +0.033 | +0.034 | 1 / 1 |
| the binder: an unrelated actor's commit | 1.14 | +0.020 | +0.024 | +0.010 | +0.071 | 1 / 1 |
| the sweeper's read | 0.60 | +0.013 | +0.038 | +0.018 | +0.029 | 1 / 1 |
| the pump's read | 0.70 | +0.008 | +0.016 | +0.014 | +0.010 | 1 / 1 |
| a heal page | 2.2 | +0.016 | +0.003 | +0.024 | +0.012 | 1 / 1 |

- **Round trips (measured).** Client socket writes and pgx's query and prepare tracer calls on the held connection:
  writes equal queries in both modes on every path, and prepares are 0 in steady state in both. So `cache_describe`
  adds no round trip. Today's mode held 8 named prepared statements on the connection; `cache_describe` held 0. The
  one-time describe on a statement's first call was not measured.
- **The cost (inferred).** About 0.014 ms for each statement sent, the outer statement's parse and plan. The commit
  cells over 7 runs are inside the band the plan named (+0.010 to +0.031 ms for an ordinary commit), but one: the
  three-step turn at 20,000 actors is +0.032 for its three commits, about 0.011 ms a commit.

## What it clears (measured)

**The survey's whole grid** (`ARBOR_PLAN_SURVEY=full`): **58 red cells to 41**. The per-push subset stays at 5.

- Go statements, 8 cells, each red on the held connection alone (a plan kept): "analyzed young" of `v_residency`,
  `v_bindings`, the two event reads (#1daf9f, #24a7e6), the session read #ebe274, `v_conversation_flow` and the
  message read #ffcf9f; "no statistics" of the session read #d69248.
- The procedures, 9 cells: `_remove_rows` 6 (analyzed young: its deletes of `ledger_blob`, `ledger_origin`,
  `outbox_event` and `turn_step` and its read of the refs; no statistics: the `ledger_blob` delete),
  `outside_since` 1, `session_steps` 2.
- No cell that was green turned red. One cell that was red widened; it is below.

**The planes' and modules' statements** (K-23's harness, then the new test): of 176 measured statements, the number
slower kept than fresh went from 121 (default growth) and 159 (every key column varied) on today's mode to **0** on
`cache_describe` in both shapes (step 0), and 0 in the new test's run (555 s). Four statements are not measured:
`catalog_price_sheet`, a one-row table by constraint, and three on `connections_wait`, which the suite leaves empty.
With the mode switched off the test fails (2 statements slower kept than fresh on `catalog` and `quality` alone).
The test names three exceptions by their reason, statements slow on a fresh connection too (about 3 to 7 ms against
0.05 to 0.09 ms for a fresh generic plan), which the rule does not count: `quality_grade` (#da7edc),
`quality_counts` (#c08d9e) and `schedules_run` (#88ddba).

## The three procedures' cost (measured, step 0, by procedure)

The attribute off against on, three runs a side alternated, median of 50 after 12, load average 2.3 to 2.7.

| Path | Procedure | 2,000 actors | 20,000 actors |
|---|---|---|---|
| `ArchiveSession` | `_remove_rows` | +0.354 ms | +0.400 ms |
| `DeleteSession` | `_remove_rows` | +0.077 (first run +0.382) | +0.395 |
| `OutsideSince`, 500 rows | `outside_since` | +0.315 | +0.306 |
| `SessionSnapshot` with steps | `session_steps` | −0.255 | +0.151 |

**`outside_since`'s caller.** Since K-15 (pull requests 397 and 407) the outbound module calls `Ledger.Since` each
time a cursor goes quiet at a new position, so on a busy node `outside_since` runs about once per delivered webhook
entry (read, the coordinator's correction), not only on recovery. Its +0.31 ms a call sits beside an outbound POST
over the network; the coordinator kept it in on that figure.

## What was left out, and where it went

- **`fork_session`** (the coordinator: out). The attribute costs +5.5 to +6.6 ms a fork of 600 replies (10.4 to 17.0
  ms at 2,000 actors, 17.0 to 22.5 at 20,000). It would clear three cells: "analyzed young" `#3259ff` (red held) and
  `#5f808c` in both states (red held and analyzed grown), and it would widen `#bcf287` (the binding read, analyzed
  young) to red on held as well. Its own row.
- **`_maybe_close_session`** (out, by the commit band). The four ordinary commit cells never call it (the server's
  call counts); the commit that closes the last actor of a session does, and the attribute costs +0.50 ms there
  (+0.49 to +0.53 on each of 7 runs, at both sizes). It would clear two cells, "analyzed young" `#2eb06b` and
  `#05ddd9`. Its own row.
- **`actor_ledger_page`** (ruled in, found to fail, taken out by the coordinator's word). With the attribute,
  `TestAPageOfALongActorLedgerReadsThePageNotTheLedger` fails in its no-statistics case "forward from the start": a
  custom plan on the young statistics believes 4 rows and reads the whole ledger for a page of ten (2,000 rows of
  `actor_ledger`, 800,000 rows removed by join filters, 189 ms). That test exists to stop exactly that plan, and
  its assertion stands. Its two cells ("analyzed young" `#62d987` and `#940949`, red held) stay in the list and have
  a row of their own. In step 0 the attribute made a forward page of 500 rows 11.8 to 12.1 ms faster.
- **The partition count widened** (the coordinator accepted it). The store's statement `SELECT s.partition,
  count(*)…` (#8239e5, analyzed young) was red on the held connection; it is now red on held and fresh. A fresh
  connection plans it for its values on the young statistics and takes a sequential scan of `session` (404 rows of
  404). That is a statistics plan in a young table, not a kept plan (inferred), so it goes to K-24's row.
- **Eight statements slower under `cache_describe` than under today's kept plan**, only across separate runs of the
  never-analyzed harness (step 0): seven in the default shape and one with every column varied, the worst the
  artifacts module's `DISTINCT ON (kind, name, scope)` at 164 ms against 2.8 ms. In each, a fresh generic plan is
  as slow as the `cache_describe` one, so the young plan kept was the lucky one, which depends on the harness never
  running `ANALYZE` after the growth (inferred). Statistics, so K-24's row, with these figures.
- **The cells no plan clears** stay in the rows that hold them: K-19 to K-22, the P3 fork and delete row, K-18. Of
  the 41 left, 6 are Go statements: `v_session_forest` in both states, and `v_due_work`, the session read #d69248 and
  the partition count analyzed young, and `session_head` with no statistics.

## What it does not answer

A node with autovacuum on; a runner's figures; the one-time describe on a statement's first call on a connection.
The root package's `-race` run took 550 s on this machine (passed with `-timeout 40m`; one run under load hit the
default 10 minutes). CI runs the root package in two shards, each with `-timeout 20m` (`devops`), and this change
sets no timeout. The new test runs nightly in the `kept plans` job of `stress.yml` (`devops`' pull request 430),
whose step fails if the test skips or does not run.
