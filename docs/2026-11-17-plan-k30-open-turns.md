# K-30: the poll finds its actors without reading every actor (plan)

**Plan · to the coordinator before any build · written by `backend` 2026-11-17.** Item 1 of the store window
(`docs/2026-11-15-proposal-store-window.md`), Large, with the owner's yes. Rows: K-30, and the poll's part of
K-20. K-67's pause is measured beside it, because the poll holds the node's claim lock across this statement.
Nothing here is built. Each figure below says whether it was measured, read in the code, or inferred.

## What is wrong (measured before this plan; the window proposal's probes, this machine)

`ClaimDue` reads every live actor on every poll tick of every node: one tick a second, `PollInterval`. It reads
them whether anything is due or not.

| Store | 1,000 actors | 10,000 actors | 100,000 actors |
|---|---|---|---|
| Postgres | 1.5 ms | 14.7 ms | 152 ms |
| SQLite (under its one lock) | 21.7 ms | 221 ms | |
| Memory | | 140 ms | |

The figures at 2,000 and 20,000 actors, which the coordinator asked for, were **not measured**. Step 0 below
measures them.

What each store does, read in the code:

- **Postgres** (`claim_due_agents`, `002_procs.sql`): it walks `agent` and calls `_unfinished(a.id)`, a probe of
  `turn_step`, once for each actor that is not closed and whose lease has lapsed.
- **SQLite** (`ClaimDue`, `store/sqlite/coordination.go`): it loads every actor that is not closed, then sends a
  `due` query and an `unfinished` query for each one.
- **Memory**: for each actor it scans every message (`due`), so the work grows with actors times messages.

## The fact the side table holds

**`agent_open_turn` holds an actor exactly when that actor's newest committed step, in any epoch, is not
final.** This is today's `_unfinished`, read in the code on all three stores. The side table only stores it
instead of computing it on every poll.

- The fact depends only on `turn_step`, so every writer of `turn_step` keeps it, in the same transaction.
- Nothing else writes it. A close, a park, a lease or a terminate does not touch it.
- A closed actor that was cut off mid-turn stays in the table until its session is archived. The poll filters
  it out by status, as it does today. Those rows are few: only actors closed mid-turn and not yet archived.

The window's probes measured two forms of the mark (`measure_probesc_*`):

- **A column on `agent`:** it defeated the in-place update of the actor's row on the commits that flip it.
  Three-step turns went from 88% to 70% updated in place.
- **The side table:** in-place updates were exactly as built, and the cost on a commit was within what a row's
  `prev` cost (-0.029 to +0.085 ms).

So the side table is the form to build.

## Every writer, on every store (read in the code)

| Writer | Postgres | SQLite | Memory | What it does to the table |
|---|---|---|---|---|
| A commit | `commit_step` (its `INSERT INTO turn_step`) | `CommitStep` (`stepInsert`) | `CommitStep` (`s.steps[key] = append…`) | not final: insert if absent; final: delete |
| A fork | `fork_session` (copies of `turn_step`) | `writePlan`, the fork's branch | `ForkSession` | for each copied actor whose newest copied step is not final: insert |
| An import | `import_session` | `writePlan`, the import's branch | `ImportSession` | the same as a fork |
| Archive and purge | `_remove_rows` (`DELETE FROM turn_step …`) | `removeRows` | `removeRows` (`delete(s.steps, k)`) | delete the session's actors |
| Routed | none of its own | | | each handle keeps its own table; `ClaimDue` already fans out over the handles |

I searched for writers in every store's non-test code. Postgres has four statements that write `turn_step`. SQLite has three, one of them in a shared helper. Memory has four.

A commit already holds the actor's row lock on Postgres, so the insert or delete happens under that lock. A
fork and an import write actors no other transaction can see yet. `_remove_rows` holds the session.

**Postgres's commit needs care.** The newest step is the one the commit writes, but it is not always the newest
for the actor: a zombie's step at an older epoch is refused by the epoch fence before it is written. So "the
step just written is the newest" holds for every step that is accepted. The plan test below checks that claim
instead of trusting this reading.

## What the poll reads after

**Postgres.** The candidates are the union of two sets:

- the actors with a due message (`message_inbox_idx`, partial on unprocessed messages, as today's `due` CTE reads
  it);
- `agent_open_turn`.

Each candidate is then joined to `agent` by its key. The filters are the same as now: not closed, lease free or
lapsed, and the parked rule. The order is the same as now: open turns first, then the oldest due message, then
the id. It takes `FOR NO KEY UPDATE SKIP LOCKED` as now. `_unfinished` stays in `claim_agent`, where it is one
key probe, for `failed_turns`.

The probes built this on a copy, and it chose the same ids in the same order as today in four states, at 100,
1,000 and 10,000 actors. It took 0.07 to 0.25 ms against 14 ms at 10,000 (measured). With no statistics, at 100
and 1,000 actors, the copy's plan still walked the actors' key (measured), so the plan test below covers that
state.

What the due half still reads: **every unprocessed message, due or not** (read in the code: the partial index
leads with `to_agent`). Timers far in the future count too. That grows with pending work, not with the
database. A by-time index is proposed only if step 2's figures show it matters.

**SQLite.** The same union, then a load of each candidate actor, then the Go filter and `domain.ClaimDueOrder` as
now.

The due half needs an index SQLite lacks: `message_to_idx` leads with `to_agent` and holds processed rows, so
reading the due set through it is a walk of every message (inferred from the index's columns, not measured).
The proposal: `message_pending_idx ON message (deliver_at, to_agent) WHERE processed_at IS NULL`, created if
absent. Its cost on an insert and on a consuming commit gets measured.

**Memory.** It gets the set, and a single pass over the messages for the due half instead of a scan per actor.
Its cost still grows with messages: it is the test store (K-28's kind), and its behaviour is what must match.

## The contract cases (`domain/coordtest`, the `Claims` group; first, as a test-only PR, green today)

These cover the writers the poll is not yet tested through. Each one is a poll (`ClaimDue`) with nothing due and
the lease lapsed, so only the open turn can make the actor work. Existing cases already cover a turn across
epochs and a parked actor's open turn: `ResumeIsEveryStepSinceTheLastFinal` and
`AParkedActorIsClaimedOnlyToComeBack`.

1. `APollFindsAForksOpenTurn`: fork at a position inside an actor's turn. The fork's copy of the actor is claimed
   with the copied steps as its resume.
2. `APollFindsAnImportsOpenTurn`: the same through `ImportSession`, with the newest step not final.
3. `APollPassesOverATurnFinishedInALaterEpoch`: a turn cut at epoch 1 and finished at epoch 2 is not work.
   Today's case asserts this for one epoch.
4. `APollPassesOverAnActorClosedMidTurn`: an actor terminated mid-turn is never claimed.
5. `APollAfterAnArchiveFindsNothingOfTheSession`: archive a session with an open turn; the poll returns none of
   its actors.

Each store gets a consistency test of its own (integration for Postgres; unit for SQLite and memory). After a
seeded random walk of commits, forks, imports and archives, the side table equals the fact computed from
`turn_step` the old way. This is the shape of `TestTheBinderDeliversWhatTheOldBinderDelivered` from K-61: the
old text is kept in the test as the reference.

Plan tests on Postgres:

- `claim_due_agents` reads no `agent` row but its candidates, with no statistics and after `ANALYZE`, on a kept
  plan (auto_explain on the store's own connection), at 2,000 and 20,000 actors;
- the side table's index is read by key, and a dead-tuple churn case (10,000 open-and-close turns, no vacuum) is
  measured, not asserted.

## The measurement (before is step 0, after is each store's step)

**Sizes and states.**

- 2,000 and 20,000 actors.
- Nothing due; 5 due; 3 open turns with a lapsed lease; one open turn whose lease was handed back.
- On Postgres, with no statistics and after `ANALYZE`.

**What is measured.**

- **The poll:** the median of 50 calls and the rows read on each relation, using `TestMeasureProbesBPoll` with
  `MEASURE_ACTORS=2000,20000`.
- **A commit:** one reply, a three-step turn, three sends, a burst of 100. Before and after, interleaved, three
  runs a side (`measure_probesc_mark`).
- **The actor row's in-place updates** on Postgres.
- **SQLite's new index:** its cost on an insert and on a consuming commit.
- **K-67's pause:** drain, held part and pause, p50 and p99, using `claim_sections_measure_test.go` at 2,000 and
  20,000 actors, two nodes on one Postgres.
  - It runs on a quiet machine, and the load average is printed beside each row.
  - First it answers K-67's open question: why the held part's median at 200 actors went from 2.2 to 23.9 ms
    after K-56.

**What stops the build.** Any of these sends it back to the coordinator:

- a commit cost outside the `prev` band (+0.010 to +0.031 ms on an ordinary commit, +0.105 to +0.170 ms on a
  burst);
- a fall in in-place updates;
- a poll that is not flat between 2,000 and 20,000 actors.

## Steps (each its own pull request, auto-merge off, the coordinator's, except step 1)

| Step | What | Pull request |
|---|---|---|
| 0 | The "before" figures above, on this machine, quiet. No code. | A report, docs-only |
| 1 | The five contract cases, green on every store today | Test-only, auto-merge on |
| 2 | Postgres: the table in `001_schema.sql`, the four writers, `claim_due_agents`, the consistency test, the plan tests, the "after" figures | Store change |
| 3 | SQLite: the table (`WITHOUT ROWID`), the writers, `message_pending_idx`, `ClaimDue`, its consistency test, its figures | Store change |
| 4 | Memory: the set, the one-pass due read, its consistency test | Store change |
| 5 | K-30 and K-20's poll part closed in `docs/tasks.md`, with the figures; K-67 restated on its new held part | Docs-only |

Size: **L**, as the proposal said. Steps 2 and 3 are M each, step 4 is S. This is the last store change of the
window, so criterion 3's two weeks count from step 4's merge.

## A ruling needed: a database with open turns at the upgrade

The table is created empty if absent. On a database that existed before step 2, an actor that is mid-turn at
the upgrade, with its lease lapsed and nothing due, is never claimed again: the poll no longer looks at
`turn_step`. This is inferred from the design, not tried.

The repository's rule (no backfills; an old database is deleted) covers it if every deployed node starts
fresh. The play node and the runners are devops's. The alternative is a one-time fill from `turn_step` in the
schema file, which the rule forbids.

Proposed: keep the rule, and tell devops at step 2's merge that the play node's database is deleted at its next
deploy.
