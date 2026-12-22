# One window of store changes: what it would hold, what it buys, what it costs

**Proposal · approved in part by the owner on 2026-11-16 (see "What was approved" below); nothing in it is built
yet · written by `backend`.**

Written 2026-11-15. The stability milestone's third criterion is two weeks of nightly stress green on every
store, counted from the last store change. So store changes are gathered into one window and land together;
after it the stores are closed to anything but a P0 until the two weeks have passed. This is the list for that
window, each item with what was measured, what it touches and a size (S a day or less, M several days, L
several steps or a change to a kernel store's shape). The whole is **L**, which needs the owner's yes before a
line is written. Figures are this machine's (an M5 Pro, embedded Postgres 17.5), measured by the probes of
2026-11-15 (`tests/load/measure_probesb_*_test.go`, the `measure` tag) unless a row says otherwise; none is a
runner's.

## What was approved, and when (2026-11-16, the owner's word through the coordinator)

"Yes smalls, and then item 1." One window, in this order; nothing of it starts before the notify fix below has
merged and its runner run is clean.

0. **First, outside the window's list: the Postgres notify fix.** A message due at the call's own now raised no
   work notice on Postgres when the instant had 500 ns or more past the microsecond (found by the load test on a
   runner, `docs/load/2026-11-16b.md`; P1). The owner's word on it the same day: "YES, of course we must fix
   it now." The store's cure first, then a runner run that shows it, then the node's clock at the microsecond
   as its own change.
1. **The small window**, one pull request an item, each measured before and after on every store it touches
   and plan-tested, each to the coordinator before it merges:
   - item 2's split of the lifetime sweep's two tests (its index is NOT in this yes: after the split's numbers,
     say whether it is still worth it);
   - item 3 (K-19);
   - item 4 (K-25), starting from its red plan test (branch `k25-red-plan-test`);
   - item 6 (K-51), and with it the store part of K-52 (a cancelled blocking read);
   - item 7 (K-5): a plan to the coordinator before a line, since a contract case changes;
   - item 10, added after this proposal was written: a step committed with no live claim behind it is accepted
     by every store (`docs/tasks.md`, "Found by the mutation sweep's triage"; its red case is on branch
     `epoch0-red-case`), with the P3 riders the triage of the memory store found (the four places where the
     stores differ, the dead code).
2. **Then item 1** (K-30, K-20): the side table of actors with an unfinished turn, on all three stores. It is
   Large and has the owner's yes: a plan to the coordinator first (the steps, the plan tests, what is measured
   on each store, what stops it), then built in steps.

Not in this yes: item 2's index (above); item 5 (stays as it is); item 8 (to be measured when a slot is free,
no store change, the figures brought back); item 9, added after this proposal was written (K-16, the Sessions
view's scan: the owner's separate decision).

The stability milestone's third criterion (two weeks of nightly stress green) is counted from the merge of the
window's last store change; `docs/tasks.md` keeps the date.

## What it buys, in one paragraph

An idle node stops reading the whole database every second. Today every node's poll reads every actor: on
Postgres 1.5 ms a poll at 1,000 actors, 15 ms at 10,000, 152 ms at 100,000, each second, on each node; on
SQLite 22 ms, 222 ms at 10,000, holding the store's one lock while it reads, so every other store call waits.
That is the largest cost in the kernel that grows with the database and not with the work. The rest of the
window removes four smaller reads of the same kind, makes the Redis store say what its server said, and
changes one rule the owner already decided.

## The items

| # | Row | What is wrong, measured | The cure's shape | Stores | Size |
|---|---|---|---|---|---|
| 1 | K-30, K-20 | **The poll reads every actor**, due or not: Postgres 0.33 / 1.5 / 14.7 / 152 ms at 100 / 1,000 / 10,000 / 100,000 actors (5 due cost 0.8 ms more at any size); SQLite 2.2 / 21.7 / 221 ms under its one lock; memory 140 ms at 10,000. An idle node spends 15 ms of database time a second at 10,000 actors and 154 ms at 100,000 (arithmetic on the medians; a fleet was not run), and every node pays it. | Find the due actors from the due messages, plus a mark on the actor that it has an unfinished turn, read by a partial index. Tried on a copy: the same ids in the same order as today in the four states checked, reading 4 actors by the index and 9 by key. A simpler form (due messages plus lapsed leases) is fast and WRONG: it misses an actor whose unfinished turn gave its lease back. Not measured: what the mark costs a commit, and what flipping it does to the actor row's in-place updates. | Postgres; SQLite and memory too, since both scan everything and no store may differ | **L** (M on Postgres alone) |
| 2 | K-20, the lifetime sweep | Reads every live actor in two statements each sweep (every 10 s): 2 ms at 10,000, 17 to 22 ms at 100,000; SQLite 28 ms at 1,000, 280 ms at 10,000. Its lifetime half already reads nothing by its index; the idle half has no indexed expiry. | Split the two tests; an indexed idle expiry. | Postgres, SQLite | S to split, **M** with the index |
| 3 | K-19 | **A commit that spawns an actor reads the whole `binding` table, twice**: 0.13 to 0.2 ms a statement at 1,000 bindings, 1.0 to 1.2 ms at 10,000. And the terminate's reason walks every older message: 0.07 to 0.11 ms at 1,000, 0.65 to 0.90 ms at 10,000. Still true after the sequential-scan setting. | Probe the bindings by key once; a partial index for terminate messages. | Postgres (SQLite's two are bounded; memory's close loops over every message) | **S** |
| 4 | K-25 | **A sweep after an outage can read `ledger_blob` once per row.** Reached by: a connection that analyzed a quiet database with one shared body and swept twelve times, then an outage of distinct bodies, then a sweep: 390,000 rows read for 500 returned at 1,600 blobs (49 ms), 12.5 million at 25,000 blobs (1.5 s). Not with fresh statistics, a fresh connection or distinct bodies from the start. (The row's old 4.4 s on its cited shape is 27 ms today.) | A keyed lookup of each blob in that step. Not tried. A red plan test is ready and lands with the cure. | Postgres | **S to M** |
| 5 | K-21 | The sweeper's chunk match reads one whole table, a different one by cost, at 100 to 10,000 actors: 0.6 to 1.0 ms at every size, bounded at 100,000. | Two planner settings on the function: 5 rows a table at every size, 0.56 to 0.59 ms. | Postgres | **S**; small benefit: I would accept it as it is and move it to P3 |
| 6 | K-51 | **The Redis store reports every answer of its server as "unavailable, try again"**: a read-only replica, out of memory, a script's error, a key in the wrong slot. A refusal that will never succeed is retried for ever. Found on a real server (`docs/2026-11-15-report-redis-store-on-a-real-server.md`). | Classify the server's answers as the SQL stores' are. | Redis | **S to M** |
| 7 | K-5 | **An actor's own close does not end its children**; a terminate does. The owner decided on 2026-11-13 that it should. A contract case asserts the old rule and changes with the fix. | The close's step ends the subtree as a terminate's does. Not planned in detail yet: a plan to the coordinator first. | Memory, SQLite, Postgres | **M** |
| 8 | K-17's rest, K-23 | Statements sent from Go (not procedures) keep a plan made on a young database, as the procedures did before the sequential-scan setting. Not measured by these probes. | To measure first; the same setting on the store's connections if it holds. | Postgres | **S to M**, after its measurement |

Riding in the same days, not store changes and not counted against the two weeks: the node's Redis client
(K-49: it cannot reach a cluster of more than one shard; K-52: a server that is down costs 1.5 s a call, and a
cancelled wait does not end; K-53: a retried append may land twice), S to M together; and the outbound module's
wait on a cluster, S to M.

## The whole

- **Size: L.** Item 1 is L by itself because it changes how all three stores find due work and adds a mark every
  commit may write; items 2 to 8 are six S or M pieces. In the sizes' own terms that is about two to three
  weeks of this line, one Sonnet subagent at a time, each piece measured before and after on every store it
  touches and plan-tested, as the earlier store changes were.
- **What must be measured before item 1 is written**: the mark's cost on a commit (the earlier change of this
  kind, a row's prev, cost 0.01 to 0.03 ms on an ordinary commit and 0.1 to 0.17 ms on a burst of 100), and
  whether flipping it on the actor's row costs more than that. If it does, the window stops and comes back.
- **When criterion 3 would then count from**: the merge of the window's last store change. If the owner says
  yes this week, the window closes in about three weeks and the two weeks of nightlies end about five weeks
  from the yes. The count that started on 2026-11-15 15:42 UTC (pull request 282) is given up.
- **A small window (the coordinator's (a), added 2026-11-15)**: item 2's split, items 3, 4, 6 and 7, and not
  item 1. M at its upper edge: about a week and a half (item 7 is M by itself, on all three stores, with a plan
  first and a contract case that changes; items 4 and 6 are S to M each); a week without item 7. The nightlies
  would end about three and a half weeks from the yes. Item 1 would stay a P1 row that says who it hurts (a node
  with thousands of sessions live at once), its cure (the side table) and its measured cost, due before such a
  deployment and not part of this milestone.
- **The alternative**: leave the stores as they are, let the count started on 2026-11-15 run, and accept items
  1 to 5 as stated costs. Item 1 is the one that hurts: at 10,000 actors an idle SQLite node holds its store
  lock a fifth of every second. Items 6 and 7 are a wrong answer and a decided rule, not costs, and would wait
  for after the milestone.
- **A middle way**: item 1 on Postgres and SQLite, items 3, 4, 6 and 7, and nothing else: still L, about two
  weeks, and it removes the cost that grows fastest, the two that sit on a commit's and an outage's path, the
  wrong answer and the decided rule. Items 2, 5 and 8 become stated costs.

## After the gate's two probes (2026-11-15; `tests/load/measure_probesc_*_test.go`)

**The mark's cost on a commit is inside what a row's prev cost.** Three runs a side, interleaved with the store
as built, each a median of 50, at 100 and 10,000 actors. The mark only flips in a turn of more than one step
(twice: set at the first step, cleared at the last); a one-step turn, a commit with sends and a burst never flip
it.

| Store | One reply | Three steps (the whole turn) | Three sends | Burst of 100 |
|---|---|---|---|---|
| Postgres, 100 actors | +0.001 ms | +0.008 | -0.007 | -0.021 |
| Postgres, 10,000 actors | +0.001 | +0.023 | +0.001 | +0.024 |
| SQLite, 100 actors | +0.019 | +0.046 (+0.015 a commit) | +0.023 | +0.052 |
| SQLite, 10,000 actors | -0.003 | +0.042 (+0.014 a commit) | +0.015 | +0.050 |

Against the prev's +0.010 to +0.031 ms on an ordinary commit and +0.105 to +0.170 ms on a burst: inside in every
cell on Postgres (where a cell's own spread between runs is as large as the differences), and on SQLite inside
but for the three-step turn taken as a whole, which is inside per commit. SQLite's figures are an upper bound:
the copy wrote the mark with a trigger, a second update where the product would fold it into the commit's own.

**As an indexed column the mark defeats the actor row's in-place update on the commits that flip it** (Postgres,
1,000 sessions, 10,000 actors): one-step turns unchanged (3,890 of 5,000 updates in place, with and without);
three-step turns fall from 3,240 in place to 2,571 (88% to 70%), about one more heap page and one more index
page over the 1,000. **As a small side table** (the actors with an unfinished turn, written only at the flips):
in-place updates exactly as built, the cost inside the prev's in every cell (-0.029 to +0.085 ms), and the poll
on a copy returns the same ids in the same order in all four states at 100, 1,000 and 10,000 actors: 0.07 to 0.25
ms where it is 14 ms today at 10,000. The side table is the form to build. (At 100 and 1,000 actors with no
statistics the copy's plan still walked the actors' key: a plan test's subject.)

So the gate is passed: item 1 stays in the window.

**What "every actor" is, for the user.**

- The poll reads closed actors too, but they are cheap: at 10,000 actors of which 9,000 are closed and not yet
  archived, 2.5 ms on Postgres (13.8 ms with all live) and 21 ms on SQLite (210 ms). The cost is per LIVE actor.
- An archive removes a session's actors from the table. It is automatic: a closed session is archived 14 days
  after its close by default (`domain.DefaultArchiveAfter`), by the node's own sweep, every 10 s, up to 100
  sessions an app a pass. Actors close by themselves too: a default lifetime of 6 hours, children idle out at 15
  minutes. An operator does nothing. (An earlier message of mine said the archive had no default: wrong.)
- Actors per session, read from the shipped examples' manifests (not opened): the simplest app 1; the support
  desk (`19-typed-reply`) 2 roots and no spawns; `care-ts` 3 roots and what its model spawns. So 1,000 live
  actors is 500 to 1,000 sessions OPEN AT ONCE, and 10,000 is 5,000 to 10,000.
- Arithmetic, not a measurement: with the defaults the table levels off at about (sessions a day) x (actors a
  session) x 14.25 rows: 2,850 at 100 sessions a day of a two-actor app, nearly all of them closed, which the
  poll passes over cheaply. The cost in item 1 is paid by a node with thousands of sessions live at the same
  time, not by a node that has merely seen thousands.

**The lifetime sweep on SQLite** (item 2): the split alone helps. As built 26 ms at 1,000 actors and 272 ms at
10,000, under the store's lock, every 10 s; split in two statements with no new index 0.13 + 0.15 ms and 1.2 + 1.5
ms (still a scan each, in proportion to the actors); with a partial index on the lifetime and an index on the
idle expiry 0.004 and 0.005 ms, flat. The sweep's Go side would be rewritten to use them. So item 2's S step is
worth having by itself on SQLite; what the index costs a commit is not measured.

## What is not known

What the mark costs a commit; the poll after `ANALYZE` with nothing due, and with closed actors in the table; a
real fleet of several nodes; the sweeper's candidate at 100,000 actors; why the memory store's commit with
bindings went from 0.08 to 0.9 ms between two sizes. Runner times for any of it.
