# K-23 (with K-17's remainder): the cheapest cure for a plan kept from a young database (plan)

**Plan · to the coordinator before any build · written by `backend` 2026-11-17.** Measured on a development
machine (an M5 Pro, embedded Postgres 17), one run at a time. The load average is printed beside each figure in
the outputs; it was 2.1 to 4.1. Nothing is built. Each statement below says whether it was measured, read in the
code, or inferred.

## What was measured: the pool-wide setting (`plan_cache_mode = force_custom_plan` on every connection)

**It cures a kept plan** (measured: the survey's whole grid run as built and twice with the setting, the same
result both times; K-23's harness at both growth shapes):

- **The survey.** Of its 58 red cells on today's `main`, 24 clear. Of the 22 red on the held connection alone (the
  plan a connection kept), 21 clear.
- **K-23's statements.** The marked statements from the planes and modules that were slower kept than fresh go
  from 125 (default growth) and 157 (every key column varied) to **0**.

**It is too dear on the hot path** (measured: off and on interleaved, three runs a side, at 2,000 and 20,000
actors). It replans every statement inside every procedure on every call:

| Path | Off | On |
|---|---|---|
| a commit of one reply | 0.8 ms | 2.5 to 3.1 ms |
| a three-step turn's commits | 2.1 ms | 7.0 to 8.0 ms |
| a claim | | +0.2 to 0.3 ms |
| the poll with 5 due | | +0.9 ms |
| the binder's commits | | +1.2 to 2.0 ms |
| the pump's read | | +0.6 ms |
| a heal page | | +0.4 to 0.8 ms |

The poll with nothing due and the sweeper's read are unchanged. That is about three times the cost of a commit:
not acceptable, and not proposed.

**What the setting cannot clear: 32 cells stay red with it.**

- **Go statements:** `v_session_forest`, `v_due_work`, the session list, the partition count and `session_head`.
- **No index serves the read:** `fork_session`'s copies, `sweep`'s two statements, `_remove_rows`' check on
  `message`, and `_stream_backlog_general`.
- **A choice by cost with scans off:** `fork_session`'s binding lookup and `ledger_head` update, `ledger_since_rows`
  and `ledger_since_steps`.
- **The pump's page,** which the owner accepted (K-18).

The setting moves two cells to red that were green: `_stream_backlog_stream` and `ledger_since_rows`, both with no
statistics. These are reads no plan avoids at that size: each needs its own fix or an accepted cost.

**The planes' and modules' statements that stay slow even with a custom plan.** Against the fresh generic plan,
11 statements (default growth) and 25 (every column varied) are still slower:

- artifacts' `DISTINCT ON (kind, name, scope)`;
- quality's `quality_grade`, `quality_run`, `quality_match` and `quality_counts` reads;
- outbound's cursor and attempt reads;
- memory's deletes;
- catalog's prompt read;
- schedules' run read.

Inferred, not shown: a custom plan believes the young statistics' most-common values (one `app` covers every row)
and chooses a scan. That is a statistics problem, not a kept plan, so it is K-24's kind (a node refreshing its
statistics) or each statement's own fix.

## The proposal: the setting only where it pays

### (a) Go statements: pgx's `cache_describe` exec mode on the node's pool

- **How (read in the code, pgx v5.11.0's `conn.go`):** `default_query_exec_mode=cache_describe`, or the pool
  config's `DefaultQueryExecMode`.
- **What it does (read):** pgx caches only each statement's description and sends every call as an unnamed
  statement with its parameters. The server plans every call for its values and keeps no generic plan.
- **What it does not touch:** a procedure's own internal statements. The plpgsql plans cache independently of how
  the outer statement is sent. So `commit_step`'s statements keep their generic plans with the
  `enable_seqscan = off` they carry today.
- **The cost (inferred):** one parse and plan of the outer statement per call. For a commit that statement is a
  trivial `SELECT … FROM commit_step(…)`.
- **The cure (inferred from the measured `force_custom_plan` on Go statements):** the 160 slower statements, the
  survey's held-only Go statement cells, and K-25's and K-23's Go readers.

### (b) Procedures with a held-only cell, off the commit path: a function-scoped setting

The function attribute `SET plan_cache_mode = force_custom_plan` goes on:

- `fork_session`, `_remove_rows` (archive and purge), `actor_ledger_page`, `outside_since` and `session_steps`.

Measured under the pool-wide setting, it clears their held-only cells. Its cost falls only on those calls: a fork,
an archive, a purge, a ledger page and the snapshot, none of them on a turn's path.

**`_maybe_close_session` is the open question.** `commit_step` calls it (read), so its setting would cost
commits. It is measured on its own in step 0 and kept only if the commit stays inside the `prev` band (+0.010 to
+0.031 ms). Otherwise its two cells get their own fix.

### (c) The rest: each its own fix, or an accepted cost

- **The 32 cells no plan clears.** They are listed above and in `youngPlanRed` with their reasons. They become
  their own rows, or join the rows that already hold them (K-21, K-22, the P3 fork and delete rows, K-18).
- **The 11 to 25 statistics-driven statements.** They are listed for K-24's question; a node refreshing its
  statistics is its cure.

### (d) Not proposed: a shorter connection lifetime

It bounds how long a young plan lives without curing it. The node's pool already lives an hour at most (pgx's
default; read). With (a) and (b) there is nothing left for it to bound. It is kept as the fallback if (a)'s cost
is refused.

## K-23's condition ("a plan test per statement, or a stated reason")

- **For the planes and modules:** K-23's measure harness becomes an integration test.
  - Each store's contract suite is run on a connection that planned young, with the pool's own exec mode, then
    every marked statement is grown and timed.
  - It asserts that no statement is slower kept than fresh by the harness's rule (≥ 2× and ≥ 0.5 ms).
  - The statistics-driven ones are listed in it by name with their reason.
  - It runs nightly, not per push. The harness's run is minutes: measured at 7 min 11 s for one growth shape.
- **For the kernel:** the survey asserts the new red list, with every cell that cleared removed and its reason
  dated.

## Steps, the stop conditions, the size

0. **Measure, before any build (a measurement slot, about an hour):**
   - `cache_describe` on the pool: the same hot paths as above, interleaved, three runs a side. **Stop** if a
     commit costs more than the `prev` band, or any hot path more than its spread.
   - Its effect on K-23's harness and the survey's Go cells.
   - `_maybe_close_session`'s attribute on a commit.

   The figures come to you before step 1.
1. **(a)** One pull request: the pool's exec mode (`external.go`, `pgxpool.New`'s config) and the integration test
   from K-23's harness. A store change: auto-merge off, yours.
2. **(b)** One pull request: the function attributes, the survey's list updated, and plan tests for the procedures.
   Auto-merge off, yours.
3. **(c)** The rows: docs.

**Size: M.** No schema change, and no change to a statement's text.

**What it does not answer:** a node with autovacuum on, or a runner's figures.
