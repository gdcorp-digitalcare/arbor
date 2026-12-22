# K-17's remainder and K-23, measured

**Report · stands · written by `backend`'s subagent (Sonnet).**

Written 2026-11-17 on the branch `k17-k23-measure`, from `origin/main` at `38f195f7`. It answers the brief of
that day: which statements on Postgres still keep a plan made on a young database, with figures, in the kernel
(K-17's remainder, Part A) and in the planes' and modules' Go statements (K-23's open question, Part B). No store,
runtime, procedure or schema file changed. The one new file is a test under the `measure` tag,
`tests/load/measure_k23_gostmts_test.go`, which runs in no per-push job. Machine: the owner's development
machine, embedded Postgres 17.5, Go 1.27.1, other sessions' work on it at the same time (the load average is beside
each run). The figures are this machine's and are not comparable to a runner's.

## 1. What was run, read and inferred

**Run.**

- Part A: `ARBOR_PLAN_SURVEY=full go test -tags integration -run '^TestTheYoungPlansOfEveryProcedureUsedGrown$' -count=1 -v -timeout 90m ./store/postgres/`.
  Load average at the start 5.12 6.98 18.98, at the end 3.89 6.21 17.74 (68.6 s). It passed: no cell of
  `youngPlanRed` changed, and the list was not edited.
- Part B, the figures: `go test -tags measure -run '^TestMeasureK23GoStatements$' -count=1 -v -timeout 120m ./tests/load/`.
  Load average 2.66 3.14 5.74 at the start, 3.34 3.05 4.62 at the end (7 min 11 s). The same with
  `MEASURE_K23_VARY=all` in front: 3.24 3.10 4.54 at the start, 5.80 4.03 4.57 at the end (3 min 34 s). Two
  earlier runs of the same file were stopped or superseded while the harness was fixed (a statement that ran for
  more than six minutes, which led to a 30 s `statement_timeout`; two loading faults in the sample rows); their
  figures are not used.

**Read.** `docs/tasks.md` (K-17, K-23), `docs/read-write.md` §4.6, `store/postgres/youngplan_red_test.go` and the
survey's log, `module/memory/store/postgres/keptplan_measure_test.go`, `tests/load/measure_pg_blobjoin_test.go`
(`newHeldStore`, `explain`, `autovacuumOffEverywhere`), and each store's `store_test.go`.

**Inferred (not measured).** That the contract suites reach the statements a node sends (they reach 244 distinct
statement texts across the ten stores; a search of the stores' source for `Query`, `QueryRow` and `Exec` counts
about 244 call sites, but the two are not matched one to one: seven stores' suites reach fewer texts than the search
finds sites, quality's reach more); that a statement run six or more times on a connection keeps the generic plan
this harness forces (pgx's default plans the first five executions for their values, then may settle on a generic
plan; the harness sets `plan_cache_mode = force_generic_plan` and does not measure the first five); and that
`enable_seqscan = off` on the pool would give a marked statement the plan the scans-off run shows. The standing
cost of that setting on these statements (a healthy read made slower) was **not measured here**; K-25's pull request
measured it for the kernel's Go reads only.

## 2. Part A: the kernel's red cells

The survey (`docs/read-write.md` §4.6) probes every procedure and the store's plain statements over a young
database in four states (no statistics, analyzed young, and each again with a `VACUUM` at round 2), grown to
2,022 agents, 9,868 messages, 8,127 outbox rows, 9,866 steps and 31,907 actor-ledger rows, and asks three
connections: held (planned young), fresh (a new connection, young statistics) and analyzed grown. A cell is
red when that connection's plan reads a share of a table out of proportion to what it returns.

**60 cells are red on the whole grid** (480 statement-state cells read; `youngPlanRed` holds 61 entries, one of
which, `commit_step`'s ordering of its sends, is green on the whole grid and red per push only). The sum of the
classes is 60:

| Class (K-17's remainder) | Cells | Distinct statements | Red on the held connection alone (the kept young plan itself) |
|---|---|---|---|
| Go statements | 14 | 12 | 8 |
| No index serves it | 20 | 10 | 0 |
| A choice by cost with scans off | 21 | 16 | 13 |
| The pump's page (accepted, K-18) | 5 | 2 | 1 |
| **All** | **60** | **40** | **22** |

By state: Go statements 11 analyzed young, 3 no statistics; no index serves it 10 and 10; by cost 16 and 5; the
pump's page 2 analyzed young, 1 no statistics, 2 with a `VACUUM` at round 2. (K-17's text said 17 Go cells; K-25's
procedures took some out, so 14 stand.) The cells that are red on a fresh connection or after an `ANALYZE` of the
grown database too are red whatever a connection keeps: those are the 38 not held-only. The 22 held-only cells are the
ones a connection's kept young plan alone makes, and they are the cells a cure of the kept plan (a setting, a
`DISCARD PLANS`) would clear.

**A Go statement: 14 cells, 12 statements, 8 red on the held connection alone.**

| Function | Statement (first words) | States red | Red on | The held connection's worst read |
|---|---|---|---|---|
| (the store's statement) | `SELECT agent_id, depth FROM v_session_forest WHERE session_id = $1` | no stats; young+ANALYZE | held,fresh,grown | Seq Scan on agent: 4,044 read = (2,022 + 0 removed) × 2 (100.0%) |
| (the store's statement) | `SELECT agent_id, due_count FROM v_due_work` | young+ANALYZE | held,fresh | Seq Scan on message: 9,868 read = (2 + 9,866 removed) × 1 (100.0%) |
| (the store's statement) | `SELECT agent_id, residency FROM v_residency WHERE session_id = $1` | young+ANALYZE | held | Seq Scan on agent: 2,022 read = (6 + 2,016 removed) × 1 (100.0%) |
| (the store's statement) | `SELECT binding_id FROM v_bindings WHERE session_id = $1` | young+ANALYZE | held | Seq Scan on binding: 2,024 read = (7 + 2,017 removed) × 1 (100.0%) |
| (the store's statement) | `SELECT e.pos, e.agent_id, e.epoch, e.kind, coalesce(e.payload, '{}'::j` | young+ANALYZE | held | Seq Scan on write_end: 17,995 read = (365 + 17,630 removed) × 1 (100.0%) |
| (the store's statement) | `SELECT e.pos, e.agent_id, e.epoch, e.kind, coalesce(e.payload, '{}'::j` | young+ANALYZE | held | Seq Scan on write_end: 17,995 read = (365 + 17,630 removed) × 1 (100.0%) |
| (the store's statement) | `SELECT id, app, release_version, status, grants, labels, params, creat` | no stats; young+ANALYZE | held,fresh | Index Scan using session_app_status_idx on session: 404 read = (4 + 400 removed) × 1 (100. |
| (the store's statement) | `SELECT id, app, release_version, status, grants, labels, params, creat` | young+ANALYZE | held | Seq Scan on session: 404 read = (1 + 403 removed) × 1 (100.0%) |
| (the store's statement) | `SELECT pos, entry FROM v_conversation_flow WHERE session_id = $1 AND p` | young+ANALYZE | held | Seq Scan on message: 9,868 read = (4 + 9,864 removed) × 1 (100.0%) |
| (the store's statement) | `SELECT s.partition, count(*)::int, (count(*) FILTER (WHERE s.status = ` | young+ANALYZE | held | Seq Scan on session: 404 read = (0 + 404 removed) × 1 (100.0%) |
| (the store's statement) | `SELECT seq, message_id, session_id, to_agent, from_agent, kind, payloa` | young+ANALYZE | held | Seq Scan on message: 9,868 read = (0 + 9,868 removed) × 1 (100.0%) |
| session_head | `SELECT greatest( (SELECT coalesce(max(greatest(m.seq, m.processed_pos)` | no stats | held,fresh | Seq Scan on outbox_event: 8,128 read = (8,128 + 0 removed) × 1 (100.0%) |

**No index serves it: 20 cells, 10 statements, 0 red on the held connection alone.**

| Function | Statement (first words) | States red | Red on | The held connection's worst read |
|---|---|---|---|---|
| _remove_rows | `SELECT 1 FROM ONLY "public"."message" x WHERE $1 OPERATOR(pg_catalog.=` | no stats; young+ANALYZE | held,fresh,grown | Seq Scan on message: 9,623 read = (0 + 9,623 removed) × 1 (97.5%) |
| _stream_backlog_general | `WITH page AS MATERIALIZED ( SELECT g.bound, g.id AS bid, a.session_id ` | no stats; young+ANALYZE | fresh,grown; held,fresh,grown | Index Scan using agent_pkey on agent: 2,022 read = (2,022 + 0 removed) × 1 (100.0%) |
| claim_due_agents | `WITH due AS ( SELECT m.to_agent, min(m.seq) AS oldest FROM message m W` | no stats; young+ANALYZE | held,fresh,grown | Index Scan using agent_pkey on agent: 2,022 read = (2,022 + 0 removed) × 1 (100.0%) |
| fork_session | `INSERT INTO actor_ledger (agent_id, idx, pos, entry, epoch, step) SELE` | no stats; young+ANALYZE | held,fresh,grown | Seq Scan on actor_ledger: 31,907 read = (630 + 31,277 removed) × 1 (100.0%) |
| fork_session | `INSERT INTO outbox_event (agent_id, epoch, idx, pos, kind, payload_ref` | no stats; young+ANALYZE | held,fresh,grown | Bitmap Heap Scan on outbox_event: 8,127 read = (120 + 8,007 removed) × 1 (100.0%) |
| fork_session | `INSERT INTO turn_step (agent_id, epoch, step, entries_ref, processed, ` | no stats; young+ANALYZE | held,fresh,grown | Bitmap Heap Scan on turn_step: 9,866 read = (244 + 9,622 removed) × 1 (100.0%) |
| fork_session | `SELECT coalesce(jsonb_object_agg(k, v), '{}'::jsonb) FROM (SELECT e.ke` | no stats; young+ANALYZE | held,fresh,grown | Bitmap Heap Scan on turn_step: 9,866 read = (244 + 9,622 removed) × 1 (100.0%) |
| fork_session | `SELECT p, bool_or(h) FROM ( SELECT m.seq AS p, true AS h FROM message ` | no stats; young+ANALYZE | held,grown | Index Scan using outbox_event_pkey on outbox_event: 8,127 read = (8,127 + 0 removed) × 1 ( |
| sweep | `SELECT 1 FROM session s WHERE s.id IN (SELECT x.session_id FROM agent ` | no stats; young+ANALYZE | held,fresh,grown | Bitmap Heap Scan on agent: 2,022 read = (0 + 2,022 removed) × 1 (100.0%) |
| sweep | `SELECT x.id, CASE WHEN x.max_lifetime_at <= p_now THEN 'max_lifetime' ` | no stats; young+ANALYZE | held,fresh,grown | Index Scan using agent_live_lifetime_idx on agent: 2,020 read = (0 + 2,020 removed) × 1 (9 |

**A choice by cost with scans off: 21 cells, 16 statements, 13 red on the held connection alone.**

| Function | Statement (first words) | States red | Red on | The held connection's worst read |
|---|---|---|---|---|
| _maybe_close_session | `EXISTS (SELECT 1 FROM outbox_event e JOIN agent a ON a.id = e.agent_id` | young+ANALYZE | held | Index Scan using outbox_pos_idx on outbox_event: 8,127 read = (0 + 8,127 removed) × 1 (100 |
| _maybe_close_session | `INSERT INTO lifecycle_call (session_id, app, partition, revision, modu` | young+ANALYZE | held | Index Scan using outbox_event_pkey on outbox_event: 8,127 read = (0 + 8,127 removed) × 1 ( |
| _remove_rows | `DELETE FROM ledger_blob b WHERE b.sha = ANY (v_refs) AND NOT EXISTS (S` | no stats; young+ANALYZE | held | Bitmap Heap Scan on turn_step: 9,622 read = (9,622 + 0 removed) × 1 (97.5%) |
| _remove_rows | `DELETE FROM ledger_origin o WHERE o.pos IN ( SELECT m.seq FROM message` | young+ANALYZE | held | Index Only Scan using outbox_pos_idx on outbox_event: 8,128 read = (8,128 + 0 removed) × 1 |
| _remove_rows | `DELETE FROM outbox_event ob USING agent a WHERE a.id = ob.agent_id AND` | young+ANALYZE | held | Index Scan using outbox_pos_idx on outbox_event: 8,128 read = (8,128 + 0 removed) × 1 (100 |
| _remove_rows | `DELETE FROM turn_step ts USING agent a WHERE a.id = ts.agent_id AND a.` | young+ANALYZE | held | Index Scan using turn_step_pkey on turn_step: 9,866 read = (9,866 + 0 removed) × 1 (100.0% |
| _remove_rows | `SELECT coalesce(array_agg(DISTINCT r.ref), '{}') FROM ( SELECT ts.entr` | young+ANALYZE | held | Index Scan using outbox_pos_idx on outbox_event: 8,128 read = (8,128 + 0 removed) × 1 (100 |
| actor_ledger_page | `SELECT l.idx, l.entry, l.pos, l.epoch, l.step, CASE l.entry WHEN 'step` | young+ANALYZE | held | Index Scan using message_pkey on message: 9,868 read = (9,868 + 0 removed) × 1 (100.0%) |
| actor_ledger_page | `SELECT l.idx, l.entry, l.pos, l.epoch, l.step, CASE l.entry WHEN 'step` | young+ANALYZE | held | Index Scan using ledger_event_pkey on ledger_event: 2,430 read = (2,430 + 0 removed) × 1 ( |
| fork_session | `SELECT coalesce(jsonb_object_agg(a.id, p_agents ->> a.id), '{}'::jsonb` | young+ANALYZE | held | Bitmap Heap Scan on ledger_event: 2,430 read = (5 + 2,425 removed) × 1 (100.0%) |
| fork_session | `SELECT x.id FROM binding x WHERE x.id IN (SELECT value FROM jsonb_each` | no stats; young+ANALYZE | fresh,grown; grown | Index Only Scan using binding_pkey on binding: 0 read = (0 + 0 removed) × 7 (0.0%) |
| fork_session | `UPDATE agent a SET ledger_head = h.head FROM (SELECT l.agent_id, max(l` | no stats; young+ANALYZE | held,fresh,grown; held,grown | Index Only Scan using actor_ledger_pkey on actor_ledger: 32,537 read = (32,537 + 0 removed |
| ledger_since_rows | `SELECT v.pos, v.entry, v.kind, coalesce(v.from_agent, ''), coalesce(v.` | young+ANALYZE | held | Index Scan using outbox_event_pkey on outbox_event: 8,127 read = (8,127 + 0 removed) × 1 ( |
| ledger_since_steps | `SELECT t.agent_id, t.epoch, t.step, t.entries, t.processed, t.final, t` | no stats; young+ANALYZE | fresh,grown; held,fresh,grown | Bitmap Heap Scan on turn_step: 246 read = (0 + 41 removed) × 6 (0.4%) |
| outside_since | `SELECT u.pos, u.entry, u.agent, u.kind, u.payload, u.for_whom, u.creat` | young+ANALYZE | held | Index Scan using outbox_event_pkey on outbox_event: 8,127 read = (8,127 + 0 removed) × 1 ( |
| session_steps | `SELECT t.* FROM turn_step_read t JOIN agent a ON a.id = t.agent_id WHE` | no stats; young+ANALYZE | held,fresh,grown; held,grown | Index Scan using turn_step_pos_idx on turn_step: 9,866 read = (9,866 + 0 removed) × 1 (100 |

**The pump's page (accepted, K-18): 5 cells, 2 statements, 1 red on the held connection alone.**

| Function | Statement (first words) | States red | Red on | The held connection's worst read |
|---|---|---|---|---|
| _stream_backlog_undelivered | `SELECT c.pos, c.kind, c.for_whom, c.trace_context, c.created_at, a.ses` | no stats; no stats +VACUUM; young+ANALYZE; young+ANALYZE +VACUUM | held,fresh,grown | Index Scan using agent_session_idx on agent: 2,022 read = (2,022 + 0 removed) × 1 (100.0%) |
| _stream_backlog_undelivered | `WITH page AS MATERIALIZED ( SELECT u.n, u.bid, u.sid, u.tstream, u.rpo` | young+ANALYZE | held | Index Scan using agent_session_idx on agent: 2,022 read = (2,022 + 0 removed) × 1 (100.0%) |


`Red on` is the connections the cell is red on (held; fresh; grown for analyzed grown); a cell with two entries
(`fresh,grown; held,fresh,grown`) has two states with different sets. The last column is the held connection's worst
read in the first state listed, rows read against the table's rows at that size.

## 3. Part B: the planes' and modules' Go statements

**Method.** For each of ten stores (catalog, directory, secrets, artifacts, coding, connections, memory,
outbound, quality, schedules) the store's own contract suite (`Run`) ran four times: no statistics, and with an
`ANALYZE` of the database before it and on every 50th release of the connection (so a plan is made after one,
over tables of a few rows), each with sequential scans on and off. Every subtest of a suite has its own database
(`integtest.NewPool`), with autovacuum off on every table from before the first row, and a pool of ONE connection,
so one connection plans every statement; it runs `plan_cache_mode = force_generic_plan`, with auto_explain at
`log_min_duration = 0`, nested statements and analyze on. A statement (by its text) is **marked** when, with scans
on, a plan reads a table by a sequential scan or by an index scan with no index condition (a walk of the whole
index), and with scans off the same statement reads that table by an index scan bounded by a condition.

**The figure.** For a marked statement, with the parameters it ran with: the table gets the rows the suite left (up
to 10 per table, loaded by `COPY`), a held connection (generic plans, `statement_timeout` 30 s,
`session_replication_role = replica`) prepares and runs it (its kept plan, made young, with no statistics or after
an `ANALYZE`), then every table it reads is grown to **100,000 rows by synthetic `INSERT … SELECT`**: each new
row is a copy of the table's first row with the trailing column of every unique index varied (a string
`<8 characters>~<n>`, an integer plus 10^6 plus n, a uuid from `md5`, a timestamp plus n ms); the rows share
their other columns, so a lookup by a key's leading parts (an app, a session) can match them all; no `ANALYZE`
after, foreign keys not checked. A second run (`MEASURE_K23_VARY=all`) varies every supported column of each unique
index, so keyed lookups are selective; both are reported. Then the held and a fresh connection (the plan made on
the grown table with the young statistics) run it 20 times each after a warm-up call; the median is the figure; rows
read come from one auto_explain run of each. A call past 30 s is cancelled and not repeated. A statement that
writes ran inside a transaction rolled back.

**Statements.** 244 distinct statement texts were reached across the ten stores; **174 are marked** in the
analyzed-young state and 6 of those in the no-statistics state too; **70 are not marked**, of which 57 have no scan of a table in any plan
the log shows (the log does not name them) and 13 read a table but are not marked (read from the plans, not
checked one by one: an index serves them with scans on, or no index bounds them even with scans off).

| Store | Statements seen | Marked, analyzed young | Marked, no statistics | Not marked (read no table) |
|---|---|---|---|---|
| catalog | 63 | 38 | 2 | 25 (17) |
| directory | 12 | 7 | 0 | 5 (4) |
| secrets | 12 | 8 | 1 | 4 (4) |
| artifacts | 11 | 8 | 0 | 3 (3) |
| coding | 20 | 16 | 1 | 4 (4) |
| connections | 15 | 11 | 2 | 4 (4) |
| memory | 16 | 13 | 0 | 3 (3) |
| outbound | 15 | 10 | 0 | 5 (3) |
| quality | 70 | 57 | 0 | 13 (12) |
| schedules | 10 | 6 | 0 | 4 (3) |
| **All** | **244** | **174** | **6** | **70 (57)** |

**Kept against fresh at 100,000 rows** (the 180 marked statement-state cells; "kept slower" is a held median at least
twice the fresh median and at least 0.5 ms more; "same" is the rest; the analyzed-young cells are 174 of the 180):

| Store (analyzed young) | Kept slower, last column varied | Same | Cancelled at 30 s | Not measured | Kept slower, all columns varied | Same | Not measured |
|---|---|---|---|---|---|---|---|
| catalog | 32 | 4 | 1 | 1 | 35 | 2 | 1 |
| directory | 7 | 0 | 0 | 0 | 7 | 0 | 0 |
| secrets | 6 | 2 | 0 | 0 | 7 | 1 | 0 |
| artifacts | 5 | 3 | 0 | 0 | 8 | 0 | 0 |
| coding | 12 | 4 | 0 | 0 | 13 | 3 | 0 |
| connections | 8 | 1 | 0 | 2 | 9 | 0 | 2 |
| memory | 4 | 7 | 2 | 0 | 13 | 0 | 0 |
| outbound | 5 | 5 | 0 | 0 | 7 | 3 | 0 |
| quality | 41 | 16 | 0 | 0 | 56 | 1 | 0 |
| schedules | 6 | 0 | 0 | 0 | 5 | 1 | 0 |
| **All** | **126** | **42** | **3** | **3** | **160** | **11** | **3** |

- **No statistics: 6 cells, 5 the same, 1 kept slower.** The five are list reads with no key to bound (an app's spend
  by day, a secrets list by kind, the waits past a deadline: 4.1 to 230 ms on both connections, the whole table read
  by both; 4.1 to 230 ms with the last column varied). The one kept slower is `DELETE FROM connections_state WHERE expires_at <= $1`: held 4.2 ms, fresh 0.2 ms
  (100,000 rows read against none). A table never analyzed is sized at ten pages at least, which is why a plan made
  with no statistics seeks.
- **Analyzed young, last column varied: 126 kept slower** with the held median 2.3 to 9.5 ms in eight stores
  (quality up to 175 ms and schedules up to 184 ms) against 0.03 to 0.23 ms fresh (those two stores up to 70.7 and
  65.1 ms). The quartiles of the held
  figure were 2.9, 4.3 and 6.4 ms, of the fresh 0.065, 0.076 and 0.20 ms. The held connection read all 100,000 rows in
  each of the 126.
- **Analyzed young, all columns varied: 160 kept slower**, held 2.2 to 16.4 ms (quartiles 2.7, 3.2, 5.9), fresh 0.033 to
  0.243 ms (quartiles 0.066, 0.071, 0.20); the held connection read all 100,000 rows in each, a fresh connection at
  most 8 rows. The ratio of the medians per cell ran from 11 to 205, median 38.
- **The statements that did not differ** read most of the table on a fresh connection too: lists with no key
  (`catalog_app_spend`, `catalog_settings WHERE app = $1`, a quality list by `app`), and, with only the last
  column varied, statements keyed by a prefix of a primary key whose last column carries the 100,000 values
  (an eval's versions: 100,000 rows with one app and name). With every column varied, 11 remain. A kept young plan
  is not the cause for these, and a pool-wide setting changes the plan (they are marked) without changing the work.
- **The largest ratios.** With the last column varied: `SELECT doc FROM quality_replay WHERE run, case_id, arm`
  8.8 ms against 0.035 ms (252 times), a `quality_grade` read by app and eval 15.8 ms against 0.074 ms,
  a `schedules_firing` read by app 12.6 ms against 0.077 ms, the `outbound_attempt` read in a derived table 9.5 ms
  against 0.058 ms. The statement of `catalog`'s prompts with their tags (a lookup of `catalog_prompt_tag` for
  each prompt, reading 300,000 rows on a fresh connection too) was cancelled at 30 s on the held connection with the
  last column varied (416 ms fresh), and ran 16.4 ms held against 0.11 ms fresh with every column varied. An
  `INSERT INTO memory_note` (it reads `memory_note_revision`) was cancelled at 30 s held with the last column varied
  (97 ms fresh) and ran 7.7 ms held against 0.24 ms fresh with every column varied; one `INSERT INTO
  memory_note_revision` was cancelled at 30 s on both connections with the last column varied, and ran 7.6 ms
  against 0.23 ms with every column varied. So the same kept plan cost from milliseconds to over 30 s on the same
  statement, depending on the data's shape. These times are a call's whole round trip.
- **Marked, not measured (3 cells, 3 statements).** `SELECT sheet … FROM catalog_price_sheet WHERE id = 1`: a table
  of one row by its constraint (`id = 1`), which cannot grow (and which a sequential scan reads rightly).
  `DELETE FROM connections_wait` (two statements, three cells): the suite leaves no row in `connections_wait` to
  copy.

## 4. What this does and does not say

- **Said by a measurement:** 22 of the kernel's 60 red cells exist only on a connection that kept its plan; 14 are Go
  statements the procedures' setting cannot reach; 174 of the 244 statements the ten stores' suites send from Go
  have, in a database of a few rows after an `ANALYZE`, a plan that reads the table whole and a scans-off plan that
  seeks it, and on a table grown to 100,000 rows the kept plan took 2.2 to 16.4 ms where a fresh connection took
  0.03 to 0.24 ms in 160 of them, and 2.3 to 184 ms against 0.03 to 70.7 ms in 126 on the other growth (the 3
  cancelled aside).
- **Not said:** that the setting costs a healthy read nothing on these statements (only the kernel's Go reads were
  measured, by K-25's pull request); what a node with autovacuum on loses, since autovacuum was off on every table
  (the exposure there is the first two minutes, §4.6); the first five executions of a statement on a connection
  (custom plans); statements the suites do not reach; data shapes other than these two; load, since one connection
  ran one statement at a time.
- **The K-23 condition** (each statement has a plan test under the setting, or a stated reason it needs none) is
  informed, not met, by this: the 57 statements with no scan of a table in the log need none by that reading, the 13 that read a table
  and are not marked were not checked one by one, and the 174 marked ones are the list a plan test under the
  setting would cover. This report is a measure, not such a test.
