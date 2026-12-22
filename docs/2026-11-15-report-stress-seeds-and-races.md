# The nightly's failed stress seeds and its data-race reports, each traced

**Report · stands · written by `backend`.**

The stability milestone asks that every failing stress seed be traced to a cause and fixed (six of 6 to 12
November were untraced) and that the data-race series of 16 October to 5 November be explained. Both are read
here from the nightly's kept job logs (40 nightlies, 5 October to 13 November, kept by `devops` outside the
repository), by counting and by replay, not by sampling. The race series and the ten seeds of the stores' stress
harness hold no product defect that is still open. Reading the same logs for every failed stress test found four
older failures of the other harness, the runtime's two-node stress test, and one more is in `docs/flakes.md`:
four have a product defect since fixed as their cause, one the test's driver, fixed the day it failed.

## The data-race series: one race, in the contract suite's own helper, fixed on 5 November

- 1,322 `WARNING: DATA RACE` reports in 41 job logs (20 of the shuffled integration job, 21 of the shuffled unit
  job), runs 38239575126 to 42015488933.
- Every report is the same race: the contract suite's id counter, `coordtest.id()`, then at
  `domain/coordtest/suite.go:216-219`. All 2,644 racing lines (a read or write and its previous access, for each
  report) are those four lines. Two scenarios that open sessions from several goroutines drew ids at once:
  `testSuccessorWinsItsPartition` and `testPartitionModeConcurrentOpens`.
- No report has a frame of product code: every frame is in `domain/coordtest` or Go's `testing`.
- Fixed by `0dd0a8ca` (2026-11-05: "the suite's id counter is atomic"); on `main` it is `counter.Add(1)`. The ten
  kept nightlies after the last run with a report have none.

## The stores' stress harness: every failed seed accounted for

Ten seeds of the stores' harness (`domain/coordtest/stress`: `TestStressSequential`, `TestStressConcurrent`) failed
in the kept nightlies, all of 6 to 13 November; none before.

| seed | test, store | reported | cause | where |
|---|---|---|---|---|
| 2076400032 | sequential; memory, SQLite, Postgres | `NothingSentIsLostAtAClose` | the harness: its position normalizer folded two row-less close positions into one | pull request 186, a fixed case |
| 2076301401 | sequential; memory | the same | the same false alarm | below |
| 2076500114 | sequential; SQLite | the same | the same | below |
| 2076600418 | sequential; Postgres | the same | the same | below |
| 2076800625 | sequential; memory | the same | the same | below |
| 2076900119 | sequential; Postgres | the same | the same | below |
| 2076900735 | sequential; memory | the same | the same | below |
| 2076800113 | sequential; Postgres | `state` | a product defect: a terminate to a closing or closed child left its live descendants open on SQLite and Postgres | fixed, pull request 161, a fixed case |
| 2077000256 | concurrent; memory | `LeaseExclusive` | the harness: its lease rule was wrong | pull request 186 |
| 2076600164 | concurrent; Postgres | `could not create directory "base/53019"` | the runner: the embedded Postgres's data directory was removed under it | `docs/flakes.md`, 9 November |

### The six, traced by replay

Pull request 186 replayed past seeds by seed on its corrected harness and saw them pass. That proved nothing for
these: a seed means the same run only on the generator of its own commit, and the generator's sequence has
changed since. So each was reproduced at its nightly's own commit and its trace, not its seed, replayed.

| seed | store | nightly's commit | reproduced there | its trace on today's `main` (memory / SQLite / Postgres) | at the nightly's commit with the normalizer's correction alone |
|---|---|---|---|---|---|
| 2076301401 | memory | d1903be | yes, the log's trace exactly (285 lines) | pass / pass / pass | passes |
| 2076500114 | SQLite | b4be078 | yes (17 lines) | pass / pass / pass | passes |
| 2076600418 | Postgres | 4b8b160 | yes (15 lines) | pass / pass / pass | passes |
| 2076800625 | memory | b9314ca | yes (238 lines) | pass / pass / pass | passes |
| 2076900119 | Postgres | a07108a | yes (166 lines) | pass / pass / pass | passes |
| 2076900735 | memory | a07108a | yes (25 lines) | pass / pass / pass | passes |

In every trace the sender of the unread `peer_msg` was killed first and its receiver next, both closing at
positions no ledger row holds, with no row between them. The old normalizer, which knew only the rows' positions,
gave the two closes one value, so "its sender closed first" read false and the invariant demanded a bounce nobody
owed. The corrected normalizer (pull request 186: every actor's close position is a point of its own) keeps the
order. The sender did close first in each, so none of these hides a real loss.

| seed | the sender's close | the receiver's close | rows before both |
|---|---|---|---|
| 2076301401 | r59, a kill in the teardown | r60, the next operation | 9 |
| 2076500114 | r17, a kill in the teardown | r18, the next operation | 8 |
| 2076600418 | r3, a kill, operation 9 | r2, a kill, operation 10 | 6 |
| 2076800625 | r92, a kill in the teardown | r93, the next operation | 13 |
| 2076900119 | r38, a kill in the teardown | r39, the next operation | 40 |
| 2076900735 | r3, a kill, operation 15 | r2, a kill, operation 19 | 11 |

No fixed case was added: the shape is the one `seed2076400032-two-roots-closed-back-to-back` already holds on
every store.

What the replays needed that is not the fix: to replay a trace by file at the nightlies' commits, the replay's
liveness check had to be skipped (as the shrinker's own replays do), in a scratch change never committed. A first
attempt that drained the trace as pull request 186's replay does reproduced five of the six and was dropped.

## The runtime's two-node stress test: four failures in the nightlies

The same logs hold four failures of `runtime`'s own stress tests (`runtime/stress_test.go`: two real nodes on
one store, another harness with its own small seeds). They were read from the logs, the test and the repository's
history; none was replayed.

| date | run, job | test and seed | what it said |
|---|---|---|---|
| 2026-10-07 | 37606750760, stress (runtime) | `TestStressTwoNodesPostgres/seed37` | `ParkHolds: kid-1755 was parked at 174, and epoch 2 step 1 consumed [195 (user_msg)] with no unpark or terminate` |
| 2026-10-11 | 38130666236, stress (runtime) | `TestStressTwoNodes/seed13` | `posted message 230 was consumed 0 times` |
| 2026-10-18 | 39110152399, shuffled (integration) | `TestStressTwoNodes/seed2` | the same assertion (expected 1, actual 0) |
| 2026-11-05 | 42015488933, stress (runtime) | `TestStressTwoNodes/seed98` | `posted message 28 was consumed 0 times` |

**"A posted message was consumed 0 times": a product defect, traced and fixed on 5 November.** When it fires the
run is quiet: the check runs only after the driver's quiesce has seen three rounds with no live actor holding due
work, no parked actor and no unfinished turn. So it is neither the test giving up early nor a lost wake. The
cause is the defect pass's D7 (`docs/2026-11-04-plan-defects.md`, "D7, the stress failure explained", commits
`0548dad` to `e9c5859`), which started from the same message on a gate run of 4 November (seed 1): the driver
reads the open actors and then posts, and an actor terminated from inside a turn can close between the two; the
store accepted a message for an actor already closed, a closed actor is never claimed, and nothing consumed it.
The edge's post had the same window. Fixed in the stores' insert (`conflict.agent_closed`, the contract case
`Inbox/InsertForAClosedActor`), and for a closing actor on 7 November (`ddf6a9e5`). D7 reproduced the message 3
runs in 10 with a 3 ms sleep at the driver's post, and 20 of 20 passed with the fix.

The three nightly sightings are tied to it by the identical assertion and their dates, not shown seed by seed
(the logs of that time print no recipient's row): all three ran before the fix (the nightly of 5 November ran
commit `6446431`, of 4 November 23:30, eight hours before `0548dad`), and no kept nightly since has a failure of
`TestStressTwoNodes`. On `main` the failure prints the recipient's row, what is due for it and the driver's last
40 actions, so a second cause would say what it is.

**`ParkHolds` on Postgres, seed 37, 7 October: a product defect since fixed, by a path read from the code.** The
invariant is the same today as at the nightly's commit (`05ba08f`), and so are the claims' clauses for a parked
actor on every store: no claim takes a parked actor for an ordinary message, then or now. The failing step
(epoch 2, step 1) consumed only the user message, and a claim of a parked actor would have carried an unpark or a
terminate in its batch; so that claim met an actor already `running`: something had un-parked it without an
unpark. One path at `05ba08f` does that: a turn crosses its stop cap at a checkpoint commit, which parks the
actor; the turn's read-back of its row fails (a node stopping cancels its context) and at that commit a failed
read was only logged; the turn's next commit, of the same epoch, carries `running` and is accepted, since
nothing refused a commit on an actor parked in that epoch; it consumes nothing, so the invariant passes over it;
the next claim takes the user message on a `running` actor. Closed by `468882d6` (pull request 112, 12 November:
"a cap's stop holds when the turn cannot read it"): a later commit of the cut epoch is refused
(`conflict.cap_stopped`) on every store and in the stress model, and the turn takes a failed read as a cut
(the contract case `CapStopRefusesTheCutEpochsNextCommit`, `runtime/cap_stop_read_test.go`). The kept log has no
line of the failed read, so that seed 37 took this path is not shown; that no other path un-parks an actor
without an unpark was read from the claims and the commits' checks, not run.

**"The nodes did not come to rest", seed 1, 9 November: the test's driver, fixed the same day; not the disk.**
The failure is in the mutation sweep's logs (run 42599826348, the baseline of `domain/step.go`, commit `96ddac6`,
0.01 s). Six and a half hours later `e1e34aad` said what it was: "At one CPU both memory-store stress tests
failed every run: quiesce's 600 rounds ran in about 40 ms, and the end found actors closing with due work under
node-a's lease", the driver's `settle` returning before the nodes' goroutines had been scheduled, so the driver
kicked, ticked and checked ahead of them; with a wait put back the same runs passed, so no actor was stuck in
the kernel. Since that commit a run on the memory stores is a `synctest` bubble and `settle` is `synctest.Wait`.
The host's "no space left on device" came sixteen minutes later and is a separate event. On today's `main`,
400 seeds of `TestStressTwoNodes` pass under `-race` (seed 1 among them; a seed is deterministic there). For the
record: the wake path's explorer and walk never make an actor `closing`, so their table is silent about closing
actors, not clean; and over Postgres the driver's `settle` still reads what is in flight (its ticks have waited
for each pass since pull request 263), with no failure of this kind in the kept nightlies.

(One more failure in the logs is not a seed's: on 2026-10-19 `store/postgres`'s stress tests failed at 0.00 s in
`integtest`'s setup, the embedded Postgres not started.)

## What this leaves

Nothing of these is open: every failed stress seed in the kept logs has a cause, and each cause is fixed. Two
rest on inference and say so above (the three "consumed 0 times" sightings by their assertion and dates; seed
37 by a path read from the code). A seed of the stores' harness that fails from here on is read under the third
criterion (two weeks of nightly stress green on every store); since pull request 186 a failure is printed with
its generator's version and writes its trace, so it can be replayed without its commit.
