# The store branch (plan, 2026-11-20)

**Plan · not built · `backend`'s · for the coordinator to rule on · read against `main` at `a242a480`.** The owner's
recap of 2026-11-20 puts five store rows on one long-lived branch, kept merged with `main`, built by `backend` and
merged after `main`'s milestone of 4 December: K-63, K-60 items 6 and 7, K-69, K-32 and K-42's fourth ruling (the
partition's counts at the store). Each fact below says whether it was read in the code (READ), measured (RAN, with
where), or inferred (INFERRED). Nothing here was run for this plan.

## How the branch runs

**The release branch (the owner, 2026-12-15).** "I want to start adding new features to Arbor. Can we just use
branching and make the stablity build its own release branch and have testing target that?" `store-fixes` is that
release branch, under the same name. Stability fixes land on it first and are merged forward into `main`, regularly;
features land on `main` only and never go back. The nightly, the soak and the count stay on `store-fixes`, and the
milestone is a tag on it. `stress-branch.yml` therefore no longer asks whether the branch has a commit `main`
lacks: after the first forward merge `main` holds every commit of it, so that condition would have declined every
night until the next fix landed, with no red anywhere. It dispatches the night whenever the branch exists and has
had no night's run in 20 hours. `main` keeps its own backstop for its features: the scheduled full runs at 06:23
and 18:23 UTC and the weekly stress. The bullets below are the branch as first planned; where they speak of the
branch merging into `main`, read the forward merges.

- **The branch.** `store-fixes`, cut from `main`. Each item is its own pull request into `store-fixes`, not into
  `main`. `main` is merged into it at least daily, and at once when a merge to `main` touches a store, the
  loop's commit path or `domain/coordtest`.
- **A pull request into the branch** carries the change on every store it touches (memory, SQLite, Postgres, and
  `store/routed` for a kernel method). It also carries its contract cases in the store's suite, its plan tests on
  Postgres, and the measurement the store rule asks for (before and after, on each store it changes). It needs a
  dispatched integration run on its head (`gh workflow run ci.yml --ref <branch> -f only=integration`) and the
  coordinator's word, as a store pull request into `main` does today.
- **The nightly.** `stress-branch.yml` dispatches `stress.yml` on the branch's head once a night, at 03:00 UTC
  from the EventBridge rule (below), with the weekly legs on Sundays (UTC). It first ran at the end of `main`'s
  Mutation run or at 02:07 UTC (2026-11-22, pull request 649); both triggers are gone.
- **The merge to `main`** is one pull request after 4 December. It restarts the stability count, as any store change
  does. The coordinator holds its checklist (2026-11-22), and the merge waits for every line:
  1. Two weeks of green nightlies on the branch: consecutive runs that happened, after the branch's last store
     change. A night with no run counts for nothing, and a store change sets the count back to zero. The two weeks
     include two Sunday nights with the weekly legs.
  2. A whole integration run on the branch's head (`gh workflow run ci.yml --ref store-fixes -f only=integration`).
  3. The plan survey's `all` part on the branch's head.
  4. One mutation sweep on the branch's head, at the end, not weekly
     (`gh workflow run mutation.yml --ref store-fixes -f files=all -f shards=6`, about six hours on the hyperv host).
     Its report goes to `backend` before the merge.
  5. The coordinator's word.
  6. `main` merged into `store-fixes` first, with items 2 to 4 run on that merged head, not on the branch before it.
  7. The operator note in the merge pull request's description: a long-lived Postgres database needs deleting, or
     each changed procedure's old signature dropped by hand (as for `outside_since`, pull request 635), since the
     code carries no `DROP`.

## The count's nights (devops)

Item 1's count, a line per night, kept by `devops` (conductor, 2026-12-14). A night is named by the UTC date its
stress run was created, one per date; the cron's "02:07 UTC" has started between 10:09 and 12:21 UTC every night it
ran, so a night's date is its run's, not the cron's. A night that counts is dispatched before any result exists for
that date, on the head the cron would have used, with the schedule's own plan (a hand dispatch takes
`nightly=true`, which plans as the schedule would and is titled "Stress, the nightly"); it is never a rerun chosen
after the fact. The count starts at the first green night on a head with K-85 and row 401 (6ae71424 or later).

**The hour (conductor, 2026-12-14):** loaapp/loa-ci's EventBridge rule (`loa-ci-nightly-schedule`, loa-ci pull
requests 9 and 10) dispatches `stress-branch.yml` at **03:00 UTC** each day, which runs the spend guard and the
once-a-night check first. It replaced devops's hand dispatch at 03:00 UTC and GitHub's cron, which started 8 to 17
hours late in December: it first fired on 2026-12-15 (run 49451450519, 03:00:26Z, declining on that date's night
already run), and the cron and the `workflow_run` trigger on Mutation left `stress-branch.yml` after it. The
trigger went because it dispatched a stray night: pull request 860's own stress run ended in Mutation run
49418398648, whose end started stress-branch run 49418438949, which dispatched 49418488319 on the old head e744a63f
at 23:21:31Z; it was cancelled at once and is no night. devops checks at 03:10 UTC that the rule's run started and
dispatches by hand only if none did. K-88 (the lock order of the commit and the lease renewal, pull request 860)
restarted the count, and the batch of the two unbuilt P2 store rows restarts it again (the owner, 2026-12-14):
until the batch's last merge, each night is a regression check on `store-fixes`'s head, recorded below as before
the batch, and night 1 is the first green night on the head that carries that merge.

**A job that never got a runner (conductor, 2026-12-14):** until the account's Lambda concurrency quota was raised
from 10 to 1000 (granted 2026-12-14 20:23Z), the webhook could be throttled and a pool job's `queued` event lost. GitHub never
sends it again, so the job waits with no runner until its timeout. devops watches each night
(`~/.arbor/devops/stranded-jobs.sh`): a pool job queued 20 minutes with no runner gets the lost event sent to the
build queue again. Each one is recorded in its night's row (job, minutes queued). A night red only because a job
never started is not a red night of the count: it is rerun whole the same date and recorded as such. This applies
only to a job that never started, never to one that ran. The row also gives that night's webhook throttle count
for the first nights on the raised quota, to show it at 0; the watch stays as the backstop.

| Night (UTC date of the run) | Run | Head | How it started | Verdict |
|---|---|---|---|---|
| 2026-12-14 | 49202749332, created 03:04:31Z | 6ae71424 | by hand, `nightly=true`: stress-branch's 20-hour rule took the timing run 49129620680 (by hand, 2026-12-13 15:44Z) for the night's, so the cron would have dispatched nothing (pull request 833 changes the rule); the plan printed "Tonight (workflow_dispatch, UTC weekday 1): the night's dispatch (nightly) on a day that is not a Sunday (UTC)." with memory, postgres and runtime, and the survey not run (its inputs green since c21b15050f1788cd), the schedule's plan for a Monday | **green**, the first: memory 99 min (c7g), postgres 105 (m8g), runtime 4, kept plans 11; the count starts here |
| 2026-12-15 | 49419094694, created 2026-12-14 23:25:04Z | 34d903ed (K-88, pull request 860) | by hand, `stress.yml` with `nightly=true`, at once on K-88's merge (conductor); the plan printed "Tonight (workflow_dispatch, UTC weekday 1): the night's dispatch (nightly) on a day that is not a Sunday (UTC)."; no job stranded, webhook throttles 0 (the first night on the raised quota). The rule's 03:00Z run declined on it. Not a night: 49418488319 (e744a63f, the Mutation chain, 23:21:31Z), cancelled | **green**, before the batch: memory 99 min, postgres 102, runtime 3, plan survey 37 (its inputs changed with K-88), kept plans 13 |
| 2026-12-16 | 49706336443, created 03:00:44Z | 355164ee | by the rule: `loa-ci-nightly-schedule`'s run 49706289804 dispatched it ("stress.yml dispatched on store-fixes (head 355164ee) as the night's run"), the first night on pull request 885's check; the plan printed "Tonight (workflow_dispatch, UTC weekday 3): the night's dispatch (nightly) on a day that is not a Sunday (UTC)."; no job stranded, webhook throttles 0, loa-ci-redeliver 57 passes and nothing to redeliver (its first night) | **green**, before the batch: memory 82 min (m8g.2xlarge), postgres 135 (c7g.2xlarge: races `ok` 8,064.4 s, `./store/postgres` with TestBlobStress `ok` 35.6 s), runtime 4 (m8g), plan survey 37 (m8g), kept plans 17 (c7g) |
| 2026-12-17 | 49964004690, created 03:00:45Z | ece0f197 (Workspace v0.13.0, pull request 912) | by the rule: `loa-ci-nightly-schedule`'s run 49963955464 dispatched it ("stress.yml dispatched on store-fixes (head ece0f197) as the night's run"), the first night on Workspace v0.13.0; the plan printed "Tonight (workflow_dispatch, UTC weekday 4): the night's dispatch (nightly) on a day that is not a Sunday (UTC)."; no job stranded, webhook throttles 0; loa-ci-redeliver failed its passes from 05:17Z to 05:28Z on a delivery id past 2^53 (loa-ci pull request 14, applied 05:31Z; its next pass redelivered the one delivery, whose job no longer waited) | **green**, before the batch: memory 101 min (m7g.2xlarge), postgres 133 (m7g.2xlarge: races `ok` 7,927.8 s, `./store/postgres` with TestBlobStress `ok` 35.4 s), runtime 5 (c7g), plan survey 43 (c7g), kept plans 16 (m7g) |
| 2026-12-18 | 50213807270, created 03:00:45Z | facc0916 (pull request 950) | by the rule: `loa-ci-nightly-schedule`'s run 50213759935 dispatched it ("stress.yml dispatched on store-fixes (head facc0916) as the night's run"); the plan printed "Tonight (workflow_dispatch, UTC weekday 5): the night's dispatch (nightly) on a day that is not a Sunday (UTC)."; no job stranded, webhook throttles 0, loa-ci-redeliver redelivered nothing | **red**, kept plans only: TestNoStatementOfThePlanesOrModulesIsSlowerKeptThanFresh, quality's keyed delete of an eval 162 ms kept against 70 ms fresh (#8bc0c9, a first sighting, `docs/flakes.md`, backend's); before the batch: memory 102 min (m7g.2xlarge), postgres 133 (c7g.2xlarge: races `ok` 7,929.0 s, `./store/postgres` with TestBlobStress `ok` 35.3 s), runtime 5 (m7g), plan survey 43 (c7g), kept plans 18 (c7g) |
| 2026-12-19 | 50434998488, created 03:00:44Z | 37a1c648 | by the rule: `loa-ci-nightly-schedule` dispatched it; the first night with the kept-plans test split in two steps (PR 975) and the consistency invariant on the memory leg's `TestStressSequential`; no job stranded, webhook throttles 0, loa-ci-redeliver 56 passes and nothing to redeliver | **green**, before the batch (a green night, not night 1 of the count: store merges are still to come, 981 and 982 and the store batches): memory 102 min (c7g.2xlarge, `ConsistencyChecksHold` held), postgres 131 (c7g.2xlarge: races `ok` 7,841.6 s, `./store/postgres` with TestBlobStress `ok` 35.0 s), runtime 4 (c7g), plan survey 44 (m7g), kept plans 11 and 19 (c7g.2xlarge; the two steps: past-leading 650 s, the last column grown 1,115 s); no `DATA RACE` |

The 12-14 cron (02:07 UTC) started run 49344955545 at 17:13:41Z, 15 hours late. Its spend guard passed (the first
unattended pass, which retired the laptop's guard), and its dispatch job declined: "store-fixes has had tonight's
run (49202749332): nothing dispatched".

8cd17f25 (2026-12-14, pull request 848: the skew cap from T/8 to T/24 after ST-19, and the skew warning's direction)
does not restart the count (the coordinator's ruling): a constant and a log line, nothing that acts at zero skew.

Pull request 851 (K-86, merged to `main` 2026-12-14, reaching this branch with the merge after it) does not restart
the count either (the coordinator's ruling): it changes only how a node's default id is minted
(`<host>-<pid>-<8 random hex>`), the string a node is known by, and nothing a claim, a renewal or a commit does.

The K-88 cure (the kernel's lock order: commit_step puts its blobs last in sha order, the closing outcome included;
`renew_leases` a procedure committing each row; import sorting its puts) is a store change, so it restarts the count:
the count starts again at the first green night on the head that carries it. The night of 2026-12-14 on 6ae71424
stays in the table as a record and no longer counts.

Pull request 846 (merged to `main` 2026-12-14, reaching this branch with pull request 853) does not restart the count
either (the coordinator's ruling): it changes how often the periodic calls' failure path logs (one line per outage,
one at recovery), and nothing those calls do, retry or return.

## The items, in the order proposed

### 1. K-60 item 6: no session write for a commit with no labels (Postgres only), S

**READ.** `commit_step` (`store/postgres/sql/002_procs.sql:3089`) runs
`UPDATE session s SET labels = s.labels || p_labels` whenever `p_labels` is a JSON object. The store's Go side
(`store/postgres/coordination.go:611-614`) turns a nil `c.Out.Labels` into `{}`, so the update runs on every commit.
SQLite (`store/sqlite/coordination.go:1539`) and memory (`store/memory/coordination.go:2006`) already skip an empty map.

**INFERRED.** In Postgres an `UPDATE` that changes nothing still writes a new row version of `session` and its WAL. So
every step of every actor of a session writes that session's row.

**The cure.** Send NULL when the map is empty (the Go side), and guard the procedure with `p_labels <> '{}'::jsonb`,
so a direct caller is covered too.

**The test.** A contract case is not the right holder, since the stores already agree on the result. The holder is a
Postgres test that a commit with no labels leaves `session`'s row version unchanged (`xmin` read before and after),
red on `main`.

**Measurement.** `commit_step`'s time and blocks a turn, 100 one-message turns, three alternated runs a side, on the
K-60 probe (`k60-resume-measure`).

### 2. K-60 item 7: no cap evaluation where no scope holds a cap (Postgres first), S

**READ.** On every commit, `commit_step` (`002_procs.sql:2803-2814`) builds the scopes (the actor, its subtree, each
ancestor's subtree read from `agent`, the session) and runs `_cap_crossings` over them, whatever the caps. A scope
with no caps yields no rows, but the ancestor read and the JSON building still run.

**The cure.** Skip the build and `_cap_crossings` when the commit adds nothing to the meter, or when the actor's, the
session's and every ancestor's caps are empty. The second test needs the ancestors' caps, so it needs the read. The
first needs no read, and the two can combine.

**Still to read:** what SQLite and memory do (`domain.Crossings` is the Go side). If they evaluate every scope
anyway, the change there is the same guard.

**The test.** The cap contract cases already pin crossings and stops on every store (READ: `coordtest`'s cap group by
name; the cases themselves not yet read). Add one case: a commit that adds to a counter no scope caps reaches nothing
and writes no `cap_reached`, so the guard cannot drop a real crossing.

**Measurement.** As item 1, in the same runs, each item measured alone.

### 3. K-63: the retries refused though the first attempt landed, M each

`docs/2026-11-19-plan-k63-remaining.md` is the plan, with the coordinator's rulings. One finding today answers the
rulings' open condition, for rows 2 and 3.

**The finding (READ).** The coordinator preferred `InsertMessage` returning `(seq, stored)`, if that could also answer
rows 2 and 3, over a 44th method `Inbox.MessageByID`. It cannot.

- Memory's `InsertMessage` (`store/memory/coordination.go:1390-1435`) answers a held id before it checks anything else.
  After that it checks only the actor (closed, closing, addressable) and the inbox's size.
- It does not check the session's status, the budget, an inbox control or a park. Those refusals are the use case's,
  made before the insert (`usecase/post_message.go`, per the K-63 plan).
- An insert tried first, to learn whether a keyed post is a repeat, would therefore store a first post that those
  checks should have refused.
- The insert's answer comes too late to exempt a repeat from the checks. Rows 2 and 3 need a read by id before them:
  `Inbox.MessageByID`, and with it the owner's yes for CLAUDE.md's method count.
- SQLite and Postgres were read in the K-63 plan to keep the same order (the id first, then the actor's checks).

**The pull requests, in order:**

- **(a)** Row 4 (`InsertMessage` returns `(seq, stored)`) on every store.
- **(b)** Rows 2 and 3: `MessageByID` and the keyed post's reorder. Only with the owner's yes. Without it, (a) is
  built alone and rows 2 and 3 stay refusals, recorded as such.
- **(c)** Row 5's memory half (the `memory_call` digest).
- **(d)** Row 1 (the catalog's `publish_key`).

(c) and (d) are planes' and modules' stores, independent of the kernel's, and can go in either order.

### 4. K-42, ruling 4: `GetPartition` counts at the store, S, and maybe not a store change

**READ.** `GetPartition.Do` (`usecase/post_partition.go:302-308`) calls `ListPartitions(ctx, app)`, every partition of
the app with its counts, and picks the one asked for in Go. `Sessions.TallySessions` already takes
`SessionFilter.Partition` (`domain/session.go:213`), served at the store. A listing with `Partition` and
`Status: running` names the running session.

**The cure.** `GetPartition` reads the tally and the one running session for its partition, and no longer lists the
app's partitions. If the stores serve the partition filter by an index (to read: the tally's plan on Postgres and
SQLite), this is a use-case change with no store change, and it can go to `main` now rather than wait for the branch
(question 1).

**To check against the listing's semantics, before it is built:**

- what `PartitionSummary.Sessions` counts (archived, forks, replays) against the tally's filter (`Status`, `Kind`);
- ruling 2's "forks never count";
- ruling 3's "an archived session keeps a `once` partition used".

**The test.** A use-case test over a partition with running, closed, archived and forked sessions: the counts equal
the listing's on every store. A Postgres plan test that the tally for one partition does not read the app's other
partitions.

### 5. K-69: a heal far behind on a long actor, M

**READ** (the row, `docs/bugs.md`). After `ANALYZE`, `_stream_backlog_stream`'s page walks `outbox_event_pkey` and
filters the actor's whole history:

- RAN by `cli` with `TestMeasurePostgresK26K27`: 32.8 ms and 99,900 rows removed at 100,000 rows.
- Three rewrites of the lateral were tried and not kept.
- The cure the row names is a per-actor plpgsql loop, the way `_stream_prev_search` searches: a cursor on the actor's
  rows past `p_after`, by `outbox_pos_idx`, each tested against the binding, stopping at the page's limit.

**Tests.**

- `TestTheHealsReadSeeksOnlyTheStreamsActorsRows` must stay green. It is the test that failed the third rewrite.
- A matrix in the shape of K-76's (`store/postgres/actorledger_pagefirst_test.go`): 1k, 10k and 30k rows; no
  statistics, analyzed, and mature with a new long actor; held plan and fresh connection. Its 1k cells run in the
  ordinary step and the rest under `ARBOR_PLAN_SURVEY=full`.
- The plan survey's `grid` part after it.

**The gate.** Before building, a probe on the K-69 shape from 1k to 100k rows: if the loop is not flat where the
statement grows, it is not built.

### 6. K-32: a backlog read of 500 rows costs tens of milliseconds, M to L, a measurement first

**READ** (the row). A read of 500 rows costs 17 to 41 ms on Postgres and 36 to 56 ms on SQLite, most of it each row's
binding match and its `prev` search. A recovery of 50,000 rows is paced by the sweep's tick, about 17 minutes of wall
time for about 11 s of work. The row asks for two things before a cure is proposed:

- the SQLite read's time off the CPU, broken down;
- a choice between a read that skips a dead stream and a per-stream order. The per-stream order would change
  `domain.StreamQuery`'s promise of a global position order. Its only caller is the sweeper (READ, the row).

**The first pull request into the branch** is the measurement alone, merged as docs, per the freeze's rule: reads and
plans only. It holds the off-CPU breakdown on SQLite, the per-row costs on Postgres at 500, 5,000 and 50,000 rows
behind, and a cure proposal with its figure for the coordinator.

**A cheaper step not on a store (INFERRED, to weigh):** the sweeper taking more than one batch a tick while each batch
delivers. `runtime/pump.go`'s `Sweep` and `sweepdrain.go`'s stall bound are the runtime's. It shortens the recovery's
wall time without changing the read's cost (question 4).

## Order and sizes

| order | item | size | stores | gate |
|---|---|---|---|---|
| 1 | K-60 item 6, no session write for empty labels | S | Postgres | before and after, `commit_step` a turn |
| 2 | K-60 item 7, no cap evaluation without caps | S | Postgres; SQLite and memory to read | the same runs |
| 3a | K-63 row 4, `InsertMessage` `(seq, stored)` | M | all four | the keyed post's measurement re-run |
| 3b | K-63 rows 2 and 3, `MessageByID` | M | all four | the owner's yes for the 44th method |
| 3c | K-63 row 5, memory's digest | M | the memory module's three | its suite |
| 3d | K-63 row 1, `publish_key` | M | the catalog's three | its suite |
| 4 | K-42.4, the partition's counts | S | none, if the tally's plan is indexed | the counts equal the listing's |
| 5 | K-69, the heal's per-actor loop | M | Postgres | the probe is flat; the matrix; the survey |
| 6 | K-32, a measurement, then a cure proposal | M to L | SQLite and Postgres | the coordinator's choice of cure |

Items 1 and 2 go first because they are small, touch every commit and are measured in the same runs. K-63 waits on one
yes. K-69 and K-32 are the largest, and each is gated on a probe.

## Questions for the coordinator (one decision each)

1. **K-42.4 off the branch?** If the tally serves the partition by an index on every store, it is a use-case change with
   no store change. Recommend: it goes to `main` now, as a use-case pull request with a plan test, and leaves the
   branch's list.
2. **K-63 rows 2 and 3 need `Inbox.MessageByID`** (the finding above): `(seq, stored)` cannot answer them, since the
   refusals come before the insert and the insert checks none of them. Ask the owner for the 44th method, or record
   rows 2 and 3 as accepted refusals? Recommend: ask, since a lost reply on a closed session is a customer's retry.
3. **K-60 item 7's guard:** "the commit adds nothing" (no read) or "no scope holds a cap" (the ancestors' read)?
   Recommend: both, in that order. Most commits of a turn with no model call add nothing (INFERRED, to count on the
   probe), and the rest pay the read only when they add.
4. **K-32's runtime half:** take more than one batch a tick while batches deliver? It is not a store change and could go
   to `main`. Recommend: plan it with K-32's measurement and rule on both together, since the cure the row asks for
   may make it moot.
5. **K-69's gate:** is "flat from 1k to 100k where the statement grows" the bar, or must the loop also cost a short
   actor nothing (K-72's commit-band rule)? Recommend: both. A heal is rare, but the same procedure serves every
   stream's backlog page.
6. **The nightly on `store-fixes`:** a scheduled integration and stress run on the branch is `devops`'s to set up and
   cost. Recommend: ask them for one run a night on the branch's head while it differs from `main`.

## Notes for the branch's merge to `main` (drafted 2026-11-20, for after 4 December)

What the merge brings, by pull request into `store-fixes`:
- 488: K-60 item 6, no labels, no second session-row write.
- 489: K-60 item 7, no cap evaluation where no scope holds a cap.
- 491: K-63 row 4, `InsertMessage` returns `(seq, stored)`.
- 492: K-63 row 5, memory's request digest, the routes only.
- 494: K-63 row 1, the draft publish's key.
- 497: K-32 (d), SQLite's age-bounded read takes the `prev` shortcut.
- 499: K-32 (a), `StreamQuery.Skip`, a fairness defect between customers.
- 500: K-78, SQLite's partition index carries the listing's order.
- `store-activity-newest-steps` (the bugs row "Activity's figures keep a session's first 10,000 steps"): `StepLimit` keeps the newest steps, a changed read on every store. **A changed contract for the other sessions:** `SnapshotQuery.StepLimit`, with or without `StepsCommittedSince`, and `StepsOfRows` keep the highest positions (a ledger page's own highest), still returned in position order; `StepLimit 0` is every step as before. Callers that gain the fix: the activity figures (`gatherActivity`: the day's spend, turns, steps, and the spend views), and `view/sessions`' rows (their spend and last-active time are now the newest steps'). Gives `CoordinationStore` no method and stays at 44 on `store-fixes`; the use cases' limit is a field (`EnvViews.ActivitySteps`, `ReadView.MaxSteps`), 0 = 10,000. `session_steps` (Postgres) is a `CREATE OR REPLACE` of the same signature: nothing to do on an old database.
  - *Plans.* SQLite: `agent_session_idx`, then `turn_step`'s key by agent, a temp b-tree for `ORDER BY pos DESC LIMIT`, and the outer sort reads that result (`SCAN (subquery-2)`, the limited rows, not a table); never `turn_step_pos_idx`, never analyzed and analyzed, for a session of 600 steps and for the old 3-step session among 150 others (`TestTheNewestStepsOfASessionSeekItsActorsKeys`). Postgres: a first design, `ORDER BY t.pos DESC LIMIT` in a subselect over `turn_step_read`, was red in that test: the planner walked `Index Scan Backward using turn_step_pos_idx` and read 2,102 rows of `turn_step` to find a session of 6 (all three plans). The cure is the proc choosing the keys first from `turn_step` with `ORDER BY t.pos + 0 DESC` in a `MATERIALIZED` CTE, and joining `turn_step_read` to those keys; plans: `turn_step_pkey` by the session's agents, no `turn_step_pos_idx`, no sequential scan, no statistics and analyzed, first call, kept and generic.
  - *Measured* (the kernel's store, 100 other sessions of 200 turns beside a 12,200-step session and a 6-step one, ANALYZEd; the whole read of `session_steps` or its statement, rows drained, three alternated runs a side, a laptop; the test is in the author's scratchpad, not committed). Big session, limit 10,000, 10,000 rows both ways: SQLite 40.8, 40.9, 42.0 ms before and 49.6, 49.9, 50.6 ms after; Postgres 23.3, 24.0, 25.6 ms before (49,597 buffers) and 31.6, 32.0, 32.9 ms after (80,847 buffers; EXPLAIN ANALYZE 23.8 against 28.5 ms). The cost is the second sort (SQLite) and the second read of the kept steps by key (Postgres), about 8 to 9 ms on a 10,000-row read. Small session in a big table, 6 rows: SQLite 60, 67, 353 microseconds before, 75, 77, 144 after; Postgres 311, 359, 561 before, 329, 396, 470 after: no change.
- 587: K-79, SQLite's ledger read past a head visits only what it returns (the message read as two seeks, the outbox read by its partial indexes).
- K-81 (this branch's `sf-k81-sqlite-read`): a ledger page on SQLite and memory costs its limit, not the session. Each source is read to its first `limit` rows past the head, the head is read by a seek of each source, and the snapshot's event-kinds read seeks its index. A session wider than `ledgerPerActorMax` (8) reads its outbox rows and steps as before, pending K-82. Postgres is unchanged (K-83). **A changed contract for the other sessions:** none; the contract suite's `LedgerPagesJoinToTheWholeRead` and `LedgerPagesOfEveryWidthAreTheWholeRead` hold every store's pages to its whole read.
- K-63 rows 2 and 3: `Inbox.MessageByID`, the 44th method of `domain.CoordinationStore` (the owner's yes, 2026-11-20), and a keyed post's repeat answered before any refusal. **CLAUDE.md's count of the store's methods (43, `Sessions.AdvanceClock` the newest) becomes 44, `Inbox.MessageByID` the newest: the coordinator's edit, at the merge.**
- H5 "Left" (held calls): **a kernel contract change, no new method (`CoordinationStore` adds none; 45 on the branch with `MarkPartitionErasing`).** `domain.Message` gains `IfLedgerHead *int64` (`json:"-"`): an insert-time precondition of `InsertMessage`, never stored, archived, exported or copied by a fork. When set, the insert is refused `conflict.actor_moved` (new code, retryable) if the target's `LedgerHead` is another value; the id probe comes first, so a repeat of a held id is answered as before. Only the client door's answers to held calls set it. Checked inside the insert's own transaction, serialized with commits on every store: Postgres's session row lock (`FOR NO KEY UPDATE`), taken by `insert_message` at `store/postgres/sql/002_procs.sql:2191` before its head check (`:2199`) and by `commit_step` at `:2639` before it reads and moves `ledger_head` (`:2878`, `:3061`); SQLite's single writer (`store/sqlite/sqlite.go:39` the store mutex, locked in `run` at `:481`, and `SetMaxOpenConns(1)` at `:110`), the head read (`store/sqlite/coordination.go:718`) and the insert in one `run` transaction, as the commit's head move (`:1252`) is in another; memory's store mutex (`store/memory/coordination.go:22`, locked by `InsertMessage` at `:1397` and by `CommitStep` at `:1751`, whose `own` moves the head at `:1881`), the check at `:1418`. No column, no new function, no migration (`insert_message` keeps its signature, so `CREATE OR REPLACE` replaces it). Measured (median of 400 `InsertMessage` calls each way, alternating, three runs; `coordtest.MeasureAnswerInsert`, tag `measure`): memory 1.08 / 1.00 / 1.17 µs without the field against 1.13 / 1.00 / 1.21 µs with it; SQLite 122.5 / 117.3 / 115.2 µs against 123.1 / 116.8 / 115.7 µs. Postgres 197.7 / 210.2 / 196.5 µs against 198.7 / 213.8 / 196.9 µs. Its plan test (`TestInsertMessagesHeadCheckSeeksTheAgentKey`, 200 other conversations, analyzed): the head check's statement is an `Index Scan using agent_pkey` in the first call's plan, the kept plan and the forced generic one.
- `Sessions.MarkPartitionErasing`, the 45th method (the owner's yes, 2026-11-21; PR into `store-fixes` from `store-partition-erasing-mark`): a partition's erase marks it, and `CreateSession` refuses an open into a marked partition inside the write that stores the session, `conflict.partition_erasing` (retryable), closing the escape `TestErasePartitionKeepsASessionWrittenAfterTheLastListing` pinned (now `TestErasePartitionRefusesAnOpenWrittenAfterTheLastListing`). The mark is its own table (`partition_erasing`), never on `session`; a mark past its `until` (judged against the session's `created_at`) refuses nothing; the erase renews it (`usecase.ErasingMarkFor`, five minutes) and clears it on every path. `store/routed` sends it to every handle. Measured, an open's median over 3000 (memory, SQLite) and 1500 (Postgres) opens in 30 partitions, three alternated runs a side: memory 15.1 us before, 14.9 after; SQLite 171.8 before, 173.0 after; Postgres 173.3 before, 180.6 after (+7 us, a shared advisory lock and a primary-key read; the before runs alone spread 19 us). **CLAUDE.md's count of the store's methods (44 on this branch) becomes 45, `Sessions.MarkPartitionErasing` the newest: the coordinator's edit, at the merge.**

Each was measured and approved on its own. The merge PR needs a whole integration run, the plan survey's `all` part and the coordinator's word, and it restarts the stability count.

**What an existing database does with it.** The schema is applied at every boot, created if absent, never migrated. A database made before the merge therefore keeps what it had: a `CREATE TABLE IF NOT EXISTS` adds no column to a table that exists, and a `CREATE OR REPLACE FUNCTION` cannot change a function's return type. READ in the schema files:

| change | store | on a database made before the merge |
|---|---|---|
| `catalog_revision.publish_key`, and the unique index `catalog_revision_publish_key ON catalog_revision (app, publish_key)` (494) | SQLite and Postgres catalogs | The index's `CREATE` fails at boot ("no such column"), and every revision read names the column: **the node does not boot.** |
| `memory_call.digest` (492) | SQLite and Postgres memory module | The memory module's call reads and writes name the column: **the memory module fails** (at boot, if its schema step reads it, else on the first keyed call). Not run against an old database. |
| `insert_message` returns `TABLE (seq, stored)` (491) | Postgres | `CREATE OR REPLACE` is refused on the old function's return type: **the migration fails at boot.** |
| the backlog procedures take `p_skip text[] DEFAULT '{}'` (499) | Postgres | `CREATE OR REPLACE` with a new argument list makes a second overload, and the old six-argument ones stay. The node always calls the seven-argument ones with `p_skip`, so it works. A hand-written six-argument call on such a database may be refused as ambiguous (inferred, not tried). |
| `message_by_id` (K-63 rows 2 and 3) | Postgres | A new function: created at boot. |
| `PRAGMA optimize` at open and every 6 h (the owner's yes, 2026-11-20) | SQLite | No schema change. The first open after the merge analyzes a never-analyzed database: measured 6.0–6.6 ms at 100,000 sessions and agents. Then every 6 h on the node's timers. The play node gets statistics at that first boot. |
| `session_app_partition_created_idx` (500) | SQLite | Created at boot on an existing database, since its columns exist. The old `session_app_partition_idx` stays, unused and harmless. |
| `partition_erasing` and `mark_partition_erasing`, `_partition_not_erasing` (this change) | SQLite and Postgres | A new table (`CREATE TABLE IF NOT EXISTS`) and new functions, created at boot on an existing database; `create_session` is replaced by `CREATE OR REPLACE` of the same signature. Nothing to do. |
| `turn_step_agent_pos_idx ON turn_step (agent_id, pos)` (K-81) | SQLite | Created at boot on an existing database, since its columns exist (`CREATE INDEX IF NOT EXISTS`). Nothing to do. Measured: +1.1% on a commit's median (800 commits × 9 reps). |
| `turn_step.session_id` and `outbox_event.session_id` (`NOT NULL`, each its agent's session), `turn_step_session_pos_idx` and `outbox_session_pos_idx` on `(session_id, pos)`; `turn_step_agent_pos_idx` (K-81) and `outbox_none_agent_pos_idx` (K-79) dropped (K-82) | SQLite | New columns on existing tables: the schema check refuses a database made before the merge (`conflict.schema_outdated`, naming both columns). **Delete it**, as the no-backwards-compatibility rule says. |
| `turn_step.session_id` and `outbox_event.session_id` with `FOREIGN KEY (agent_id, session_id) REFERENCES agent (session_id, id)`, `agent_session_id_key UNIQUE (session_id, id)`, `turn_step_session_pos_idx`, `outbox_session_pos_idx`, `message_session_processed_idx`; `ledger_since_rows` and `ledger_since_steps` rewritten, `turn_step_read` and `outbox_read` joining the session by the row's column (K-83) | Postgres | New columns and a new constraint on existing tables: the schema check refuses a database made before the merge (`conflict.schema_outdated`). **Delete it**, as the no-backwards-compatibility rule says. |
| `commit_step`'s guards (488, 489), `_stream_prev` and the SQLite read (497) | both | `CREATE OR REPLACE` of the same signatures, or Go code: nothing to do. |
| `session.fork_rekey_one_pass`, and `_fork_rekey` in one pass beside `_fork_rekey_seq` and `_fork_rekey_overlaps` (577: a fork of a fork re-keyed twice) | Postgres | The fork procedure writes the column and the copied rows' reads name it: on a database made before the merge **every fork and every read of a fork's copied rows fails** (no such column) until it exists. The functions are created or replaced at boot. |
| every plane's and module's store keeps a time to the microsecond (secrets, directory, catalog, and the memory, artifacts, coding, connections, outbound, schedules and quality modules; `store-us-truncation`) | memory, SQLite, Postgres | Go code only, no schema change (the Postgres columns were `timestamptz` already, and the two directory columns that read back nanoseconds did so because the store returned the Go value it had planned, not the row; the fix is the write). Times a SQLite database wrote before this change may carry nanoseconds (its columns hold unix nanoseconds, and quality's and the catalog's JSON documents hold the instant as written); they read back as they were written, and a rewrite cuts them. A memory store has no database. Nothing to do: no data worth keeping, per the no-backwards-compatibility rule. Postgres's JSON documents (the catalog's drafts, ingresses, providers and recipes; quality's records) may likewise hold nanoseconds in text from before. |

**Which databases that is:**
- **The play node** (SQLite, `~/.arbor/play/arbor.db`; devops's, with 28 releases in its catalog). 494 and 492 touch it: the node will not boot until `catalog_revision` has `publish_key` and `memory_call` has `digest`. 491 and 499 do not touch it; they are Postgres functions.
- **Any long-lived Postgres:** a database made before the merge, which refuses 491's migration and lacks 494's and 492's columns. The CI runners' databases are fresh per run (embedded Postgres), so they are not affected. The local brew Postgres 17 `arbor` database named in CLAUDE.md's Housekeeping is one if a node runs on it; whether one does is not known here.
- **Any other SQLite node with a database made before the merge**, as for the play node.

**What to decide at the merge** (the coordinator, with the owner): for each such database, whether it is deleted, as the no-backwards-compatibility rule says, or mended by hand as an operator's act, not code:
- SQLite: `ALTER TABLE catalog_revision ADD COLUMN publish_key TEXT NOT NULL DEFAULT ''`, and the same for `memory_call.digest`, before the boot.
- Postgres: also `DROP FUNCTION insert_message(jsonb, timestamptz)` before the boot.
- Postgres: also `ALTER TABLE session ADD COLUMN fork_rekey_one_pass boolean NOT NULL DEFAULT false` before the boot (577; a fork made before it reads by the fast pass, as one with placed ids would).

The play node's catalog is why the coordinator asks the owner rather than deleting it. Nothing in the code does either.

**Changed 2026-12-23 (the owner: "lets go with your recommendation").** The count is seven green nightlies, not fourteen, counted from the merge of the final store batch (target 2026-12-27; the milestone about 2027-01-03). `docs/roadmap.md`, criterion 3, holds the ruling and the list of what waits until after the milestone; the checklist above is as it was written.
