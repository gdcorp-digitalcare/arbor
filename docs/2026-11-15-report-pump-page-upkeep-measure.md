# The upkeep of the pump's page, step 1: what was measured

**Report · stands · written by `backend`.**

Written 2026-11-15, on the branch `upkeep-measure`. It answers the "to measure" list of
`docs/2026-11-15-plan-pump-page-upkeep.md` (section 11, step 1). No product file changed; the measures are test files
under the `measure` tag in `tests/load/` (`measure_pg_upkeep_*_test.go`, `measure_sqlite_upkeep_test.go`), which run in no
per-push job, not in `integration`, not in `scripts/plan-survey.sh`. Machine: the owner's M5 Pro, embedded Postgres 17.5,
Go 1.27.1; load average 2.2 to 7.1 at the runs (each table says its own). Seeds are built as a node does: rows written
undelivered by the store's own commit, marked by the sweeper's path (`StreamBacklog` of 500, `MarkDelivered`) or in bulk by
`mark_delivered`, or by the pump's read and mark after each reply. Ids are a node's (36-character roots) unless a table
says "short" (the load seeds', which are the sizes of `docs/read-write.md` §4.6). Not wall-clock-comparable to a runner.

## 1. The stops

**Two of the six stop conditions were met; the other four were not.**

- **Stop 1 (item 3): ordinary traffic re-trips the rule within what 30 minutes passes. Met, in all four runs.** After a
  rebuild of both indexes, the agent index's rule (floor 32 pages, over 4x the pages 5 live rows need) trips at **3,000
  rows passed**, in the pump's-way traffic and in the slow follower's, with autovacuum off and at its defaults. The load
  test's Postgres rates (`docs/load/2026-11-09b.md`: 765 turns a second at 50 sessions at once, 182 at 200, 134 at 200 with
  a 200 ms model) pass 3,000 rows in 3.9 s, 16.5 s and 22 s, if a turn puts one row through the partial indexes (the
  load app answers one line a turn; the rows were not counted). Thirty minutes at 182 a second is 327,600 rows. The
  index kept growing to 4,237 pages (pump, off) and 2,076 (follower, on). This is not a plan flip: see section 4.
- **Stop 5 (item 2): the rule misses a red cell. Not met** (0 of 22 red cells in 216 read; all red cells are over the
  rule). **Stop 2 (flip below 8 pages): not met** (the smallest flip is 129 pages). **Stop 3 (writers): not met**
  (section 6). **Stop 4 (`lock_timeout`): not met**, it bounds the wait (section 7). **Stop 6 (the position index's bloat
  changes a plan the rule does not see): not met**, with a finding in section 8.
- **A finding that bears on the same stop 1:** the rule trips long before the plan is hurt. The plan reads the history
  only at 129 pages or more (section 3), while the rule trips at 32. So "the rule re-trips" does not say "the page is
  red again"; the page was red again in the slow-follower shape at 15,000 rows with autovacuum off (section 5), and not in
  330,000 rows in the pump's way.

## 2. Answers, item by item, and what each changes in the plan

| Item | Answer | Changes |
|---|---|---|
| 1. The flip | Smallest agent-index pages at which any plan read the delivered history: 129 to 130 (backlog 1, history 1,200), 192 to 302 (backlog 5), 512 to 768 (history 12,000); never for backlogs 50 and 500, at up to 1,025 pages. Not pages alone (section 3). | The floor of 32 stays 4x under the lowest flip. |
| 2. The rule against it | No miss. 118 of 216 cells are rules that trip with every plan green ("needless"), from 32 pages up. Healthy under the cap: agent pages are 0.25 to 0.46 of live/40, position pages 0.45 to 0.75 of live/150: 5x to 16x under the rule's 4x line (section 4). | Constants hold for misses; they over-fire (section 4). |
| 3. How long the cure lasts | 3,000 rows to the rule; 15,000 rows (follower, autovacuum off) to the plan; none seen in 330,000 rows (pump; follower with autovacuum on, on stale statistics). | The coordinator's stop. Section 5. |
| 4. Writers during a rebuild | Commit median 1.5 to 1.9 ms during against 0.7 to 1.5 before; worst 3.8 to 7.7 ms. Stop line far away. | None. |
| 5. `lock_timeout` | Bounds the old-snapshot wait: 55P03 after 10.00 s. | The plan's open question is closed. |
| 6. The position index | No sweeper plan changes; the pump's page plan does. | Section 8. |
| 7. The capped count | 0.003 ms at 5 live rows to 1.3 ms at 10,001; a bloated index adds no more than the first call's heap fetches. | The cap's cost is closed. |
| 8. The "before" | 0.82 to 0.83 ms at 1,200 delivered and 1.37 to 1.44 ms at 12,000 bloated, 0.69 to 0.73 rebuilt; 300 and 638 buffers against 173 and 175. | Baselines for step 3. |
| 9. SQLite | No such defect: the seek stays 5 entries. | The plan's section 7 gap is closed. |

## 3. The flip over the index's pages and the subject's backlog (items 1, 2)

Method: seed (1,000 other sessions of 20 replies; four subjects with 1,200 or 12,000 delivered replies, one for each of the
backlogs 1, 5, 50, 500); read each subject's page at the seed's own state; rebuild both indexes; grow the agent index by the
shape's churn to about 0, 4, 8, 16, 32, 64, 128, 192, 256 pages (history 12,000: 0 to 1,024); at each stage write the
backlog (one commit of lines), `ANALYZE`, read the page step's first call, kept plan and generic plan, remove the backlog.
"P" is the partial index by actor (the pump's plan), "Q" the partial index by position alone (the backlog of every
session, filtered to the actor), "H" the delivered history by `outbox_pos_idx`. A red is H. Command, with the shape and
history in the environment: `MEASURE_UP_SEQ=outage MEASURE_UP_HISTORY=1200 go test -tags measure -p 1 -run
'^TestMeasurePostgresUpkeepFlip$' -count=1 -v -timeout 60m ./tests/load/` (`MEASURE_UP_STAGES`, `MEASURE_UP_LONG=0` for
short ids). Load 2.2 to 3.6. 216 cells read on long ids, 16 more on short ids at the seed's own state.

Every red cell (long ids; agent / position pages; the plans that read H):

| Backlog | History 1,200, outage | History 1,200, slow follower | History 12,000 (both shapes) |
|---|---|---|---|
| 1 | 129 / 26 (kept, generic); 192 / 37; 256 / 51 | 130 / 30 (kept, generic); 192 / 44 | outage 512 / 112 (first); slow follower 768 / 190 (all three) |
| 5 | 256 / 51 (all three); the seed, 304 / 70 | 192 / 44 (first); 260 / 56 (first); the seed, 239 / 69 | outage 512 (kept, generic), 768 (all three), the seed, 952; slow follower 302 (the seed), 512, 768, 1,025 |
| 50 | none | none | the seed (outage, 952 / 188) only |
| 500 | none | none | none |

**The flip is a state of the table, not of one index.** The smallest pages at which any plan read the history are 129 pages
for a backlog of 1 and 192 to 302 for 5, at 1,200 delivered; 512 to 768 at 12,000. A backlog of 50 or more never read the
history above the seed's own state.
The same grid is green at 128 pages for backlogs 5, 50 and 500 and red for 1: the planner's choice moves with the
subject's rows, the position index's pages (26 to 56 in the red cells), and `ANALYZE`'s figures, not with the agent
index's pages alone. **§4.6's one data point is reproduced and sharpened** (`TestMeasurePostgresUpkeepBacklogRepro`,
the outage and the slow follower, 1,200 delivered, short ids, 143 and 135 agent pages, each read three times): on one
seed a backlog of **1** (a reply or a line) reads P, a backlog of **2, 3, 5** lines or 5 replies reads H on all three plans,
**10** lines reads P on the first call and H on the kept and generic; §4.6's order (1 reply, delivered, then 5 lines) and
the swapped order give the same. The kind of the row does not matter, the count does. A rerun of the same cell gives the
same plans (the table is under `ANALYZE`'s 30,000-row sample, so it is exact).
**Other sessions' live rows protect it** (`TestMeasurePostgresUpkeepElsewhere`): at 207 to 239 pages, 1,200 delivered,
backlogs 1 and 5 read P with 100, 1,000 or 9,000 live rows elsewhere; the same state with none reads H on the kept and
generic plans. The red needs a node whose whole backlog is nearly empty: the state after a drain.

## 4. The rule against that (item 2)

Constants: floor 32 pages, over 4x the pages the live rows need at 40 (agent) and 150 (position), counted to 10,000.
- **Misses (red cell, rule says healthy): none.** 22 red cells in 216; every one is at 129 pages or more.
- **Needless (rule trips, every plan green): 118 of 216**, from 32 pages up (the 32-page stage, backlogs 1, 5, 50, then
  the 64, 128, 192, 256 stages for backlogs 5, 50, 500). The rule is a wide margin, 4x under the lowest flip. Its cost is a
  rebuild of 5 to 100 ms (section 6) when it fires, so a needless rebuild is cheap; it matters for section 5.
- **A healthy index under the cap** (`TestMeasurePostgresUpkeepHealthy`, 300 sessions, a reply a commit, nothing delivered):
  at 1,000 live rows 11 agent pages (36-char ids) against live/40 = 25: **0.44**; at 9,000 live, 104 pages against 225:
  **0.46**; at 10,001, 106 against 250: **0.42**. Short ids: 0.28, 0.31, 0.25. The position index: 5, 27, 30 pages against
  live/150 = 6.7, 60, 67: **0.45 to 0.75**. The rule expects 4x; a healthy index sits at 0.25 to 0.75, so the margin is
  5x to 16x. After 5,000 replies of ordinary traffic (the pump reads and marks each), the same ratios hold at the same
  live counts, with the position index at 16 and 18 pages for 5 and 1,000 live. A rebuild of a 9,000-row index gives 76
  agent and 27 position pages (against 104 and 27 grown), 47 on short ids.
- **What the data supports:** the constants miss nothing and the per-page figures (40, 150) are low enough that a healthy
  index never trips. They over-fire against the plan's flip by a factor of 4 (32 against 129), which was intended. If the
  coordinator wants the rule to trip only near the flip, the data supports a floor of 96 to 128; it would still miss nothing
  in these 216 cells, but its margin below the lowest flip would be 1x. Not proposed; see section 5 for why neither
  floor makes the cure last.

## 5. How long the cure lasts (item 3), the stop

Method (`TestMeasurePostgresUpkeepCureLasts`): the outage seed (1,000 others of 20 replies, a subject with 1,200
delivered, 36-char ids), both indexes rebuilt (`REINDEX INDEX CONCURRENTLY`), then traffic to 330,000 rows (what 30 minutes
pass at 182 a second) or until both events and twice their rows: "pump" (a reply, read and marked before the session's next,
six at a time) or "follower" (the others' replies marked in bulk after each round, one session giving its marks every 100
turns). At every 1,000 rows (5,000 after 50,000): a backlog of 5 lines, both pages, the live count, the rule, three plans.
"On" is the server's autovacuum at its defaults (`integtest.NewPool`), "off" every table's autovacuum disabled.
**With "on" the readings run no `ANALYZE` of their own**: a first version did, and a manual `ANALYZE` took the lock
autovacuum needs: it ran not once in 4 minutes of traffic with 350,000 dead tuples (measured, the test's `upAnalyze`
note). In "on" the plans therefore read the statistics autoanalyze keeps, which lag the traffic.

| Run | Rows to the rule (agent) | to the rule (position) | to a plan reading H | Index at the end (agent / position pages) | Autovacuum |
|---|---|---|---|---|---|
| pump, off (1,985 rows/s, load 6.0) | 3,000 (2 s) | never | none in 330,000 | 4,237 / 5 | 0 |
| pump, on (2,265 rows/s, load 7.1) | 3,000 (1 s) | never | none in 330,000 | 3,250 / 7 | 1 vacuum + 1 analyze at 149 s; one more in the 24 s waited |
| slow follower, off (1,608 rows/s) | 3,000 (3 s) | 15,000 | **15,000 (kept, generic), 17,000 (first), 24,000 to 30,000** | 307 / 63 at 30,000 | 0 |
| slow follower, on (1,259 rows/s, load 4.7) | 3,000 (2 s) | 15,000 | none in 330,000 (statistics stale) | 2,076 / 379 | 3 vacuums, 3 analyzes in 263 s |

At the load test's rates: 3,000 rows is 3.9 s (765 a second), 16.5 s (182), 22 s (134); 15,000 rows is 19.6 s, 82 s, 112 s.
The wait after the traffic (autovacuum on, bounded at 150 s): pump, 24 s until a new vacuum, dead tuples 70,506 to 0; the
slow follower, 150 s with no new vacuum (vacuums 3 to 3, analyzes 3 to 4, dead 39,828 to 40,133). **Autovacuum does not shrink an index** (2,076 pages after three vacuums; whether it let later inserts reuse pages was not measured).

Read: the rebuild cures the page for as many rows as the agent index takes to grow past the rule's 32 pages (3,000),
and for the plan, for the slow follower's shape, 15,000 rows (about 20 to 110 s at the load rates); in the pump's way the
plan stays green, because the position index stays 2 to 7 pages and the plan takes Q, which reads the whole backlog, here the subject's 5 rows (that the page's own walks keep that index small is a guess, not shown). So **the cure is not durable under the
rule as designed**: a rebuild every 30 minutes (the plan's gap) leaves the shapes that flip red for most of the gap. Not
measured: whether the plan flips in the "on" runs on fresh statistics (readings there use autoanalyze's lagging ones), and
rows at 765 a second in time (the harness ran at 1,259 to 2,265 rows a second, so the 30-minute row counts were passed at
the load test's slower rates, not its fastest).

## 6. Writers during a rebuild (item 4)

`TestMeasurePostgresUpkeepWriters`: 300 other sessions leave 1,200, 12,000 and 120,000 undelivered rows (50 replies a
commit; agent index 16, 137, 1,568 pages; position 6, 39, 373). Writers commit through the store (`CommitStep` timed;
the pump's read and marks after each commit not): one session a reply a commit (1,500 commits), six sessions (300 each),
and a burst of 100 replies a commit (120). Before: the writers alone. During: the same writers while the two indexes are
rebuilt one after the other, back to back for as long as the writers run (a rebuild every moment: the worst case).
Load 3.3 to 4.6. Times in ms.

| Undelivered | Writers | Before: median, p99, worst | During: median, p99, worst | Rebuild of both: passes, median, worst |
|---|---|---|---|---|
| 1,200 | one session | 0.72, 0.86, 3.7 | 1.67, 1.90, 3.9 | 1,492, 4.0, 9.7 |
| 1,200 | six sessions | 1.43, 1.75, 4.5 | 1.92, 2.24, 7.5 | 122, 11.1, 16.3 |
| 1,200 | burst of 100 | 3.82, 5.82, 6.1 | 4.55, 5.91, 6.4 | 237, 7.9, 15.7 |
| 12,000 | one session | 0.72, 0.86, 3.7 | 1.77, 1.99, 3.8 | 585, 9.7, 12.8 |
| 12,000 | six sessions | 0.87, 1.05, 4.5 | 1.97, 3.23, 7.7 | 82, 16.3, 20.7 |
| 12,000 | burst of 100 | 3.34, 5.23, 5.4 | 4.74, 6.42, 6.6 | 121, 16.5, 20.6 |
| 120,000 | one session | 1.30, 1.62, 4.8 | 1.49, 2.02, 4.6 | 61, 79.1, 84.4 |
| 120,000 | six sessions | 1.51, 1.79, 5.2 | 1.78, 3.01, 7.6 | 13, 91.9, 100.0 |
| 120,000 | burst of 100 | 4.09, 4.95, 5.8 | 4.84, 6.10, 6.7 | 24, 79.3, 83.6 |

The stop line (median over 100 ms, worst over 1 s) is two orders away. A rebuild at 120,000 undelivered rows takes 79 to
100 ms for both indexes while writers run.

## 7. `lock_timeout` and an old snapshot (item 5)

`TestMeasurePostgresUpkeepLockTimeout`: every connection its own (`pgx.ConnectConfig`); one holds a REPEATABLE READ
transaction after a read; the rebuilding one `SET`s its timeouts and confirms them with `current_setting`.

| lock_timeout | statement_timeout | Fired | After | SQLSTATE | Backend waited on | Left behind |
|---|---|---|---|---|---|---|
| 10 s | 2 min | **lock_timeout** | 10.00 s | 55P03 | `Lock` / `virtualxid` (ShareLock) | `outbox_unpumped_agent_pos_idx_ccnew`, invalid, ready; the original valid and ready |
| 0 | 5 s (control) | statement_timeout | 5.00 s | 57014 | the same | the same |

So `lock_timeout` does bound the wait; it is no longer "not checked". The leftover is as §5 of the plan says (invalid,
ready: writers keep maintaining it until it is dropped); `DROP INDEX CONCURRENTLY` removed it and the retry with no old
snapshot took 1 ms on that small table.

## 8. The position index (item 6)

Its pages: outage seed 60 to 70, slow follower 60 to 69, at 5 live (history 1,200); 183 to 188 at history 12,000. In the
pump's-way churn it stays 2 to 7 pages; in the follower's churn it grows 2 pages a 1,000 rows. The functions whose text
holds the partial indexes' predicate are `_stream_backlog_general`, `_stream_backlog_session`,
`_stream_backlog_undelivered_chunk` and `mark_delivered`. The sweeper's page (500 and 2) in the plans a connection makes
(first, kept, generic): **the same plan in every state** (bloated both, agent rebuilt, position rebuilt, both rebuilt):
`outbox_unpumped_pos_idx` in order, 11 and 5 rows read, none removed, no heap fetch, 1.0 to 1.1 ms for the store's read.
A bloated position index changes no sweeper plan. It changes the pump's page plan:

- both bloated (253 / 60): H on all plans (1,200 removed);
- agent rebuilt alone (2 / 60): P, no row removed, 0.69 ms;
- position rebuilt alone (253 / 2): **Q** (the position partial index, 0.68 ms): the page flips to a plan that reads the
  backlog of every session, harmless at 5 live and not at a large backlog.
So the position index decides which plan the page takes when the agent index is bloated, and the rule does see it (60
pages for 5 live trips its rule), but a rebuild of the position index alone moves the page from H to Q. Not unseen by the
rule, so not a stop; worth knowing: the plan's "rebuilt alone" case for the position index is not a cure of the same kind.

## 9. The capped count (item 7)

`SELECT count(*) FROM (SELECT 1 FROM outbox_event WHERE pumped_at IS NULL AND for_whom <> '@none' LIMIT 10001) x`,
`EXPLAIN (ANALYZE, BUFFERS)` 51 times on one connection: the first execution and the median of the next 50. Healthy
(`TestMeasurePostgresUpkeepHealthy`): 5 live rows 0.005 ms first, 0.003 median, 1 buffer (a seq scan of a small table;
after 5,000 replies of ordinary traffic an index-only scan of the agent index, 6 buffers, 5 heap fetches); 1,000 live
0.098 / 0.094 ms, 26 buffers; 10,001 live 0.94 / 0.93 ms, 254 buffers (a seq scan), 1.29 / 1.30 ms and 9,878 buffers
by an index-only scan after ordinary traffic. Bloated, no vacuum (`TestMeasurePostgresUpkeepCappedBloated`): 5 live rows,
outage 0.050 / 0.015 ms, 60 buffers (an index-only scan of the whole 60-page position index for 5 rows), slow follower
0.139 / 0.014, first 1,060 buffers and 1,005 heap fetches (the dead entries visited once, then later calls 60 buffers
and 5 fetches: it walks the dead entries once, then they are marked); 1,000 live 0.97 / 0.80 ms (outage, a seq scan,
615 buffers) and 0.21 / 0.15; 10,001 live 1.64 / 1.31 and 1.47 / 1.31 ms. After a rebuild: 5 live, 2 buffers, 0.002 to
0.003 ms; 10,001 live 1.59 / 1.30. So the count is at most 1.7 ms at the cap and at most 0.14 ms (first call, bloated) below 1,000 live; a bloated
position index makes the 5-live count walk its pages once (up to 1,060 buffers) and 60 pages after.

## 10. The pump's read, before and after (item 8)

`TestMeasurePostgresUpkeepBefore` (the §4.6 seeds, short ids, `redCost`: the store's read, median of 50 after 5; the page
step's time; the buffers of the whole call; two runs each; load 3.5 to 5):

| Shape | Delivered | Bloated: read ms, page step ms, buffers | Rebuilt (rebuild 5 to 10 ms) |
|---|---|---|---|
| outage | 1,200 | 0.82, 0.65 to 0.69, 300 (5 rows read, 1,200 dropped) | 0.73, 0.58, 173 (5, 0 dropped) |
| outage | 12,000 | 1.37 to 1.39, 1.20, 638 (12,000 dropped) | 0.72, 0.55 to 0.57, 175 |
| slow follower | 1,200 | 0.82 to 0.83, 0.66 to 0.68, 295 | 0.73, 0.58 to 0.60, 173 |
| slow follower | 12,000 | 1.41 to 1.44, 1.29 to 1.32, 741 | 0.69, 0.57, 175 |

§4.6 had 1.55 against 1.39 and 2.96 against 1.32 ms (load 16 to 24) and 455 against 314, 616 against 182 buffers: the shape is the same, the times are about half at a quieter machine, the buffers fewer (300 against 455, 173 against 314 at 1,200).

## 11. SQLite (item 9)

`TestMeasureSQLiteUpkeepOutage`: the outage shape through the store (1,000 other sessions of 20 replies, a subject with 1,200
and 12,000 delivered, nothing delivered, then the sweeper's path, a backlog of 5 lines; 21,205 and 32,005 outbox rows). The
pump's read (median of 50) is 0.28 ms as the outage leaves it, 0.37 to 0.43 after `ANALYZE` and after `REINDEX` of both
partial indexes, at both sizes. The plan of the subject's actor read, in every state, is
`SEARCH o USING INDEX outbox_unpumped_agent_pos_idx (agent_id=? AND pos>?)` and the seek covers 5 index entries; the
partial indexes are 1 page each by `dbstat` (SQLite removes an entry when the row is marked). SQLite has no such
defect.

## 12. Proposed changes to the plan, for the coordinator (the plan is not edited)

1. **The stop is met: a rule that rebuilds on the agent index's pages does not make the cure last.** The index passes 32
   pages 3,000 rows after a rebuild; the page flips in the slow follower's shape 15,000 rows after one. A rebuild every
   30 minutes cures about 1 to 6 percent of the gap in that shape (20 to 112 s of 1,800). The choices, for you to decide: a shorter gap (the
   rebuild is 4 to 100 ms and commits are not held: section 6), a trigger on the observed risk (the page read itself, not
   the pages), or candidate A again (§4.6's backlog table).
2. **Raise the floor only with the gap in view:** the lowest flip is 129 pages, the rule trips at 32, no miss in 216 cells
   and 118 needless trips. A floor of 128 would pass the 3,000-row mark and trip near 12,000 to 15,000 rows, the same
   order as the slow follower's flip.
3. **The flip depends on the subject's backlog and the node's other live rows:** red needed a node whose whole backlog was
   a handful (100 live rows elsewhere made P in cells that were H with none) and a backlog of 1 to 10 (50 and 500 never
   read H). The upkeep's design note should say the red is a state of an idle node.
4. **Cadence and the capped count:** the count is at most 1.7 ms at the cap, so five minutes costs nothing; the cap blind
   spot of section 13 of the plan is not red here either: with 9,000 live rows elsewhere every plan read P.
5. **`lock_timeout` is a bound:** the plan's open question (sections 4 and 12) closes: 55P03 after 10.00 s, leaving an
   invalid, ready `_ccnew` as with `statement_timeout`.
6. **A rebuild of the position index alone moves the page from H to Q** (section 8): the rule's "position alone" case is
   not a cure for the page.
7. **A reading must not `ANALYZE` by hand in a measure of autovacuum** (measured, section 5): the plan's service must not
   either.
8. **SQLite's gap is closed** (section 11).

## 13. Commands, and what was not measured

Commands (each `go test -tags measure -p 1 -count=1 -v -timeout …`, one process at a time, binary built once with `-c`):
`TestMeasurePostgresUpkeepFlip` (eight runs on long ids: outage and slow follower at 1,200 and 12,000, the latter also to
1,024 pages; four at the seed's state on short ids), `…UpkeepBacklogRepro`, `…UpkeepElsewhere`, `…UpkeepHealthy`,
`…UpkeepCappedBloated`, `…UpkeepCureLasts` (`MEASURE_UP_MODE=pump|follower`, `MEASURE_UP_AV=on|off`,
`MEASURE_UP_WAIT=150`), `…UpkeepWriters`, `…UpkeepLockTimeout`, `…UpkeepPosition`, `…UpkeepBefore`,
`TestMeasureSQLiteUpkeepOutage`. The cure runs were waited on in the foreground. The autovacuum wait is `pg_sleep(1)` a
second, bounded by the count (150 at most) and only in `…CureLasts` under the measure tag, as that test says. Checks:
`go build ./...`, `go vet -tags 'integration measure' ./tests/load/`, `go test ./tests/shipped/` and `go test -race
./internal/boundaries/...` pass, and `go test -tags integration -list '.*' ./tests/load/ | grep -c Measure` is 1 with and
without the new files.

Not measured: the plan flip in the autovacuum-on runs on fresh statistics (their readings used autoanalyze's); traffic
at 765 rows a second (the harness's rate was 1,259 to 2,265); a managed Postgres's own policies; a transaction-mode
pooler; the 12,000-history seeds past 1,025 pages; a table over `ANALYZE`'s 30,000-row sample for the 1,200 shapes (the
12,000 shapes are over it, 68,000 rows, and their cells are noisier); whether one row a turn passes the partial indexes
in the load test; the flip at ids longer or shorter than 36 and 5 characters; `REINDEX` with the page held by a reader
on the old plan (the plan's section 12 and §4.6 have it).
