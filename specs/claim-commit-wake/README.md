# The claim, commit and wake protocol in TLA+

**Spec (roadmap ST-19) · written 2026-12-13 · read from `origin/store-fixes` at
`0a32d2b4be1622bd39c87e5852bc036eac1be774`.** Every action below was read from that head. Where `main`
(`c04f9d7a` when read) still differs in what the spec models, the next section says so, so the spec need not be
rewritten when `store-fixes` merges.

**ST-19's first result:** on the head read, two nodes could run a turn of one actor at once with each node's
clock inside the skew cap (T/8) of the store's, because the skew widening covers only the holder's own offset; with
the cap at T/24 (the coordinator's cure, 2026-12-13, modelled by `SkewCapDiv = 24`) no overlap is found while the
claimer's clock leads the holder's by less than T/12 plus the holder's widening.

**Which code.** The actions are still read from `store-fixes` at `0a32d2b4`; the one change modelled ahead of the
code is the cure's cap, `skewCap = T/24` (`runtime/clock.go`, T/8 at that head), a constant here
(`SkewCapDiv`: 8 is the head read, 24 the cure). Every config sets 24; the T/8 results below were run with 8.

This is a specification of the kernel's claim, commit and wake protocol, checked with TLC. It is not a check of
the Go or of the procedures: it states what the code was read to do, and TLC checks that statement. ST-20 holds
the shipped code to the same invariants.

## Where `main` differs from the head read

From `git diff origin/main...origin/store-fixes` over `runtime/`, `domain/` and the stores' claim, commit and
renew paths:

| What | On `store-fixes` | On `main` | In the spec |
|---|---|---|---|
| The lapse's skew widening | `runtime/clock.go` (`skewCap` = T/8, `skewLocked`, `compareClock` at the end of each tick); `runtime/leases.go` `lapse`: the line is now + T/3 + T/6 + `skewLocked()` | no `clock.go`; the line is now + T/3 + T/6 | `Skew(n)` in the lapse (`RenewEnd`); on `main` it is 0 (`ReadAtStart = {FALSE}` and no reading, or all offsets 0) |
| A lease's end | `domain.LeaseEnd(now, ttl)`: both cut to the microsecond, in `claim`, `RenewLeases` and `lapse` | `now.Add(ttl)` | not modelled (whole ticks) |
| `Inbox.InsertMessage` | takes `Message.IfLedgerHead` (a held call's answer, refused `conflict.actor_moved` when the actor's head moved) | no precondition | not modelled |
| `commit_step` (Postgres) | skips the caps' evaluation when no scope holds a cap (K-60 item 7) | always evaluates | caps not modelled |
| memory `CommitStep` | `noteProcessed`, `addStep`, `addEvent`, `addOutbox` (indexes) | appends | same behaviour; not modelled |

`claim_agent`, `claim_due_agents`, `renew_leases`, `release_lease`, `_open_turn_waits`, the memory store's
`ClaimAgent`, `ClaimDue`, `dueCandidates`, `ReleaseLease`, `notifyWork`, `notifyEvict`, and `runtime/turn.go` and
`runtime/dispatcher.go` are the same on both.

## What it models

- Two nodes, two actors (A1 and A2); A1 may send A2 a message (`x`) and set itself a timer (`t`), which a later
  step may withdraw. Two outside posts, `p1` to A1 and `p2` to A2.
- The store: each actor's epoch, lease holder and lease end; its committed steps (epoch, step, final); the inbox
  rows (pending, consumed, withdrawn; deliver-at; the consuming epoch).
- Claims with epoch fencing: a claim bumps the epoch, takes the lease to `now + TTL`, refuses another node's live
  lease (ClaimDue skips any live lease), raises an evict when it takes the lease from another node.
- The step commit, atomic in the store, checked as the store checks it (epoch, turn final, step order, consumed
  messages own, pending and due), applying consumed, the step row, withdrawn, sends and (abstractly) state.
- Each node: its residents (in a turn, held between turns, crashing toward its marker), the renewal tick at T/3
  (`TickStart`, `RenewEnd`: the renewal, the zombie verdict, the lapse with its margin T/6 and the skew widening,
  the clock reading), evict notices, work notices, the poll, the watchdog's abort, hibernation and release.
- Time: discrete ticks. Real time `rt` is also the store's clock (StoreNow); node `n` reads `rt + off[n]`, a
  constant offset (no drift, no jumps). Every store call takes `now` from its caller's clock, as the code does.
- Faults: a node crash (residents lost, nothing released, it restarts under the same id), a lease running out
  (renewals that fail, or a turn the renewal passes over), a commit applied with its reply lost
  (`FailCommitAfterApply`), a commit that applies nothing (`FailNextCommit`), a renewal applied with its reply
  lost, a dropped work notice, a dropped evict notice, a failed clock reading, a post retried under its id.

What it does not model: the modules, the agent loop, the catalog, bindings and the pump, the meter and caps,
parking, closing and terminate, spawns, the wake policy (linger, debounce, declined batches, the poll's hold),
mid-turn merges, shutdown, the open turn's backoff (K-40), `hostAlone`'s wait, the SQL. Nothing here checks the Go.

## How to run

```sh
export TLA2TOOLS=/path/to/tla2tools.jar JAVA=/path/to/java   # downloads nothing
./run.sh MC_faults.cfg     # the faults run (about 9 minutes here)
./run.sh MC_timer.cfg      # the timer run (seconds)
./run.sh MC_send.cfg       # the send run (about 19 minutes here)
./skew.sh 0,1 0,2 0,3 -3,0 -4,0 -5,0 -1,1   # the skew runs, one per pair of offsets
TTL=48 MAXTIME=56 TAG=_t48 ./skew.sh -2,5 2,5   # the same at a finer tick; CAPDIV=8 for the head read's cap
```

`run.sh` parses with SANY, then runs TLC with 4 workers (`WORKERS`) under a wall-clock guard (`LIMIT` seconds,
default 1800), its states directory under `$TMPDIR`. `skew.sh` writes `MC_skew.cfg` once per pair (offsets in
ticks against the store's clock; a `.cfg` takes no negative number, so they pass through a bias) and leaves each
run's output in `$OUT`. Nothing in this directory is Go, and no package reads it.

| File | What |
|---|---|
| `ClaimCommitWake.tla` | the spec |
| `MC.tla` | the model: the node symmetry, the offset sets, the witnesses |
| `MC_faults.cfg` | one post to A1; a crash per node, a lost commit reply, a commit that applies nothing, the watchdog; clocks agree; TTL 6 |
| `MC_timer.cfg` | one post to A1; A1's timer, set and withdrawn or consumed; a lost notice; clocks agree; TTL 6 |
| `MC_send.cfg` | one post to A1; A1's send to A2; a lost notice; clocks agree; TTL 6 |
| `MC.cfg` | the timer and the send together (does not finish in 30 minutes here) |
| `MC_faults_t12.cfg` | `MC_faults.cfg` at TTL 12 (does not finish in 30 minutes here) |
| `MC_skew.cfg` | the skew run: one post, renewals that fail, two clocks apart; TTL 24 |
| `skew.sh` | runs `MC_skew.cfg` per pair of offsets |
| `trace-*.txt` | TLC's output for each violation found (below) |

## Results

TLC 2026.12.13, 4 workers, on the development machine (shared, loaded), breadth-first.

### The skew runs at the cure's cap, T/24 (`SkewCapDiv = 24`)

Notation: the holder's clock at store + h, the claimer's at store + c, in ticks. `PostBy = 0` (the post at real
time 0; the claim may still come at any time after it). A pair runs both ways round (either node may hold), and
`ReadAtStart = {TRUE}`.

At TTL 24 (a tick is T/24: the cap is 1 tick, T/12 is 2):

| h, c | c − h | The rule below says | Result | States / distinct | Depth | Time |
|---|---|---|---|---|---|---|
| +1, 0 | −1 | holds | no error | 55,466,538 / 11,226,402 | 55 | 2 min 57 s |
| −1, 0 | +1 | holds | no error | 55,142,886 / 11,171,282 | 55 | 2 min 56 s |
| +1, +1 | 0 | holds | no error | 28,378,067 / 5,756,273 | 55 | 1 min 27 s |
| −1, +1 | +2 | holds (2 < 3) | no error | 54,310,972 / 11,019,508 | 55 | 2 min 47 s |
| +1, +3 | +2 | holds (2 < 3) | no error | 42,065,809 / 8,446,431 | 55 | 2 min 14 s |
| −1, +2 | +3 | breaks at the boundary (3 = 3) | **violated** (`trace-cap24-m1-2.txt`) | 13,414,348 / 2,903,709 | 34 | 45 s |
| −1, +3 | +4 | breaks (4 > 3) | **violated** (`trace-cap24-m1-3.txt`) | 10,116,159 / 2,208,869 | 33 | 40 s |
| +1, +4 | +3 | breaks at the boundary (3 = 3) | **violated** (`trace-cap24-1-4.txt`) | 10,495,672 / 2,230,603 | 35 | 35 s |

At TTL 48 (a tick is T/48: the cap is 2 ticks, T/12 is 4), `MaxTime` 56:

| h, c | c − h | The rule below says | Result | States / distinct | Depth | Time |
|---|---|---|---|---|---|---|
| −2, +5 (claimer just over T/12) | +7 | breaks (7 > 6) | **violated** (`trace-cap24-t48-m2-5.txt`) | 149,630,304 / 32,199,423 | 54 | 8 min 12 s |
| +2, +5 (claimer just over T/12) | +3 | holds (3 < 6) | no error | 388,923,254 / 80,133,944 | 81 | 20 min 10 s |
| +2, +8 | +6 | breaks at the boundary (6 = 6) | **violated** (`trace-cap24-t48-2-8.txt`) | 122,230,177 / 25,562,490 | 56 | 6 min 37 s |
| +2, 0 (run 1) | −2 | holds | no error | 514,436,182 / 106,390,342 | 81 | 27 min 00 s |
| −2, 0 (run 1) | +2 | holds | no error | 544,507,055 / 112,711,389 | 81 | 28 min 23 s |
| +2, +3 (run 2, claimer just under T/12) | +1 | holds | no error | 456,753,289 / 94,548,239 | 81 | 23 min 52 s |
| −2, +3 (run 2, claimer just under T/12) | +5 | holds (5 < 6) | no error | 467,926,132 / 96,932,078 | 81 | 24 min 29 s |

`+2, +7` was started and stopped unfinished (not reported); the rule says it holds (5 < 6).

**The rule TLC agrees with** in every run above, at T/8 and at T/24: two nodes are in a turn of one actor at once
exactly when `c − h ≥ T/12 + min(|h|, cap)` (`=` is the discrete boundary: the holder's cancel and the
claimer's claim at one instant). **The coordinator's arithmetic** is right up to its last step: no overlap iff
c − h < T/12 + |h| (for |h| within the cap). That reduces to c < T/12 for h ≤ 0, but to **c < T/12 + 2h for
h > 0**, not c < T/12. So c < T/12 is sufficient (the holder's skew, either way, up to the cap, is covered for any
claimer less than T/12 ahead of the store), and TLC found no overlap with c < T/12 in any run; but "only a claimer
ahead by T/12 or more breaks it" does not mean every such claimer breaks it: with the holder ahead (h = +cap) a
claimer just over T/12 ahead holds (`+1, +3` at TTL 24; `+2, +5` at TTL 48), and it breaks only at
c ≥ T/12 + 2h (`+1, +4`). Run 3's "expected to break" is therefore met for h = −cap and not for h = +cap.

### The skew runs at the head read's cap, T/8 (`MC_skew.cfg` then, TTL 24, a tick T/24: 1.25 s at the default 30 s)

Run before the cure with `PostBy = 2` and the cap written as T/8.

One actor with work, renewals free to fail or skip it, no other fault; the offsets are each node's clock against
the store's. The lapse gives a resident up at the first tick with less than T/3 + T/6 + `skewLocked` left of its
lease by its own clock (the verdict) and cancels it at most T/12 later; another node may claim once its own clock
reads the lease's end.

| Offsets (ticks) | In T | Result | States / distinct | Depth | Time |
|---|---|---|---|---|---|
| 0, 0 | 0, 0 | no error | 77,196,829 / 15,605,473 | 55 | 3 min 53 s |
| 0, +1 | 0, +T/24 | no error | 102,523,348 / 20,767,346 | 55 | 5 min 16 s |
| −1, +1 | −T/24, +T/24 | no error | 124,961,634 / 25,383,288 | 55 | 13 min 15 s |
| 0, +2 | 0, +T/12 | **`NoTwoInTurn` violated** (`trace-skew-0-2.txt`) | 34,786,691 / 7,485,612 | 35 | 1 min 53 s |
| 0, +3 | 0, +T/8 (the cap) | **`NoTwoInTurn` violated** (`trace-skew-0-3.txt`) | 30,870,749 / 6,725,403 | 34 | 1 min 40 s |
| −3, 0 | −T/8 (the cap), 0 | no error | 144,317,014 / 29,419,652 | 55 | 14 min 52 s |
| −4, 0 | −T/6, 0 | no error | 142,802,064 / 29,071,580 | 55 | 10 min 35 s |
| −5, 0 | −5T/24, 0 | **`NoTwoInTurn` violated** (`trace-skew-m5-0.txt`) | 29,389,652 / 6,465,025 | 30 | 1 min 34 s |

`OneNodePerEpoch` and `CommitsUnderALiveLease` held in every skew run (the epoch fence holds whatever the
clocks; a violation stopped the run, so those runs checked them only up to it).

What the traces show (read from the TLC output; the rule below is mine, checked by these eight runs only):

- `0, +3` (`trace-skew-0-3.txt`): n1, whose clock agrees with the store's, claims at 0 (lease end 24). Its
  renewals do not keep the lease (the trace's renewal asks for nothing, as for a stalled turn; a failing renewal
  is the same to the lapse). Its tick at 19 gives the resident up (24 < 19 + 8 + 4 + 0), but the cancel may land
  up to the call's deadline, 21. n2, 3 ticks ahead, reads 24 at real time 21 and claims: both in a turn. n1
  widens by nothing (its offset is 0); n2's widening is about its own residents and never reaches its claims.
- `0, +2` (`trace-skew-0-2.txt`): the same at the boundary: verdict at 20 with T/6 left, the cancel at 22 = the
  end less T/12, n2 two ticks ahead claims at real time 22. Both happen at one discrete instant, which the spec
  orders either way; in continuous time it is the edge of "less than T/12" (wake-path §2).
- `−5, 0` (`trace-skew-m5-0.txt`): n1, 5 ticks behind the store, claims at real time 0 (its clock reads −5, so the lease
  ends at 19); its widening is capped at 3, so its verdict at its 12 (real 17) leaves 7 = T/6 + 3, the cancel up
  to its 14 (real 19), and n2, at the store's clock, claims at real 19.

So, in this model, two nodes run a turn of one actor at once exactly when the claimant's clock leads the
holder's by at least T/12 plus the holder's widening, `min(|holder's offset|, T/8)`:

- the widening helps only when it is the holder whose clock is off the store's (`−3, 0` and `−4, 0` hold, past
  the T/12 the unwidened margin allows); from the holder's side it breaks at 5T/24 behind, two ticks (T/12) past
  the cap;
- a claimant whose clock leads the store's gets no help from anything: it breaks at T/12 ahead (`0, +2`), inside
  the cap, while the holder's clock agrees with the store's. Each node's measured offset stays within the cap in
  `0, +2` and `0, +3`, and the second warning (`clockCapWarned`, "two nodes may run a turn of one actor at once")
  is never given there; the first (past T/24) is, on n2.

This is a kernel finding, not the spec's error, as far as I can read: the stores take `now` from the caller
(`claim_agent(p_now)`, `renew_leases(p_now)`, `dispatcher.go` `poll`: `now := n.d.Clock.Now()`, `claimOne`: `at
:= n.d.Clock.Now()`), so a claimant judges the lease's end by its own clock, and the only compensation for skew is
in the holder's lapse (`leases.go` `lapse`: `line := now.Add(ttl/3 + lapseMargin(ttl) + n.skewLocked())`).
`docs/bugs.md`'s skew row says "The promise then holds for any skew under the cap"; `runtime/clock.go`'s
`clockWarnAt` comment says T/12 is "the most two nodes' clocks may differ by". The model agrees with the second
and not the first when the skew is the claimant's. Who should compensate (the claimant, by judging the end at
`now + its offset`, or the store, by judging with its own clock) is not this spec's to say.

### The protocol runs (clocks agreeing)

Every invariant of the table below, and `EpochsRise`, checked in each; node symmetry on.

| Config | What | Bounds | Result | States / distinct | Depth | Time |
|---|---|---|---|---|---|---|
| `MC_faults.cfg` | one post to A1; a crash per node, a commit applied with its reply lost, a commit that applies nothing, the watchdog; renewals failing or applied with their reply lost; dropped evicts | TTL 6, MaxTime 8, MaxEpoch 3 | **no error, complete** | 85,533,100 / 15,012,710 | 40 | 8 min 51 s |
| `MC_timer.cfg` | one post to A1; A1's timer set, then withdrawn or consumed; a lost work notice | TTL 6, MaxTime 8, MaxEpoch 2 | **no error, complete** | 2,794,590 / 551,284 | 35 | 9 s |
| `MC_send.cfg` | one post to A1; A1's send to A2 and the commit's notice; a lost work notice; both actors running | TTL 6, MaxTime 8, MaxEpoch 2 | **no error, complete** | 399,459,338 / 56,741,504 | 40 | 18 min 50 s |
| `MC.cfg` | the send and the timer together | TTL 6, MaxTime 8, MaxEpoch 2 | no error found; stopped unfinished | 255,261,809 / 42,617,405 explored, 11,124,673 on the queue | 23 reached | 15 min |
| `MC_faults_t12.cfg` | as `MC_faults.cfg` | TTL 12, MaxTime 13, MaxEpoch 3 | no error found; stopped unfinished | 119,660,185 / 23,240,815 explored, 3,329,354 on the queue | 25 reached | 13 min |

Run 4 of the cure (clocks agreeing, `SkewCapDiv = 24`): `MC_timer.cfg` 2,794,590 / 551,284, depth 35, 9 s, and
`MC_faults.cfg` 85,533,100 / 15,012,710, depth 40, 4 min 04 s, both no error and the same counts as at T/8, as
they must be: with every offset 0 no node reads a skew, so the cap is never used. `MC_send.cfg` was not re-run for
the same reason.

Earlier builds of the spec (before the evict watch and the commit log were made compact) were also stopped
unfinished with no error; they are not reported. At TTL 6 the call's deadline (T/12) rounds to 0, so the cancel
lands at the verdict; at TTL 12 it is 1. The runs that finished are the TTL 6 ones.

"Reached": each run is only as good as what it reaches, so each fault and path was confirmed reachable by a
witness invariant (in `MC.tla`) that TLC found violated: in `MC_faults.cfg` a lost commit reply (`NoLostReply`),
a commit that applies nothing (`NoFailedCommit`), a crash (`NoCrash`), and two nodes committing different epochs
of one actor (`NoHandover`); in `MC_timer.cfg` a withdrawal (`NoWithdrawal`) and the timer consumed
(`NoTimerConsumed`).

One witness held: `NoStaleRefusal` (no resident is in a turn while the store's epoch has moved past its own)
was never violated in the whole of `MC_faults.cfg` (85,533,100 / 15,012,710, complete). With clocks agreeing, the
lapse (and the evict, and the renewal's zombie verdict) always takes a turn away before another node's claim, so
a turn's commit never reaches the epoch fence in these bounds; the fence is the backstop the skew traces need (in
each, n1 is still in its turn at epoch 1 when n2 claims epoch 2, and n1's commit would be refused stale). The
same witness on `MC_send.cfg` was stopped unfinished (12,340,268 distinct, no violation).

### Liveness

Size: **M**. It needs time made relative (lease ends, deliver-at, `proven` and the tick timers kept as offsets from
now, clamped past the largest comparison, so `Advance` is unbounded and the state space finite), epochs and step
numbers normalized (only their order and equality matter, as they now grow without bound), fairness on the poll,
the commit, the marker and hibernation, and a check that the abstraction preserves the lapse's comparisons. No
code is read anew for it.

Not checked. `FairSpec` and `PendingIsTaken` are written but were not run: with time bounded by `MaxTime`, every
behaviour ends with time stopped and leases unexpired, so TLC would report a pending message at the bound as a
violation that says nothing about the protocol. A liveness check needs time abstracted (leases and timers relative
to now, unbounded), which this spec does not do yet.

## Actions and the code they model

| Action | Models | Where |
|---|---|---|
| `Post(m, n)` | a post: the insert, idempotent on the message's id; a due message raises a work notice to every node's watch (or the notice is lost) | `usecase/post_message.go` `PostMessage.Do`; `store/memory/coordination.go` `InsertMessage` (:1482), `notifyWork` (:3273), `DropWorkNotices`; Postgres `insert_message` (`002_procs.sql`:2381) |
| `PostRetry(m)` | a post retried under its id after a lost reply: the stored row is answered, none added (K-63's class) | memory `InsertMessage` (the id probe first); `docs/2026-11-19-plan-k63-remaining.md` |
| `Claim(n, a, "notice")` | a work notice starts a linger whose claim is `ClaimAgent` | `runtime/dispatcher.go` `onNotice` (:61), `claimAfterLinger`, `claimOne` (:150); memory `ClaimAgent` (:1581), `claim` (:1682); Postgres `claim_agent` (:2530) |
| `Claim(n, a, "reclaim")` | a resident's next turn: the same node re-claims, bumping the epoch | `runtime/turn.go` `host` (:106), `nextTurn` (:372), `prove` (`node.go`:859) |
| `Claim(n, a, "poll")` | the poll's `ClaimDue` over actors with due work or an open turn and no live lease; re-hosts a resident whose lease lapsed here (`lose(prev)`) | `dispatcher.go` `poll` (:223); memory `ClaimDue` (:1608), `dueCandidates`; Postgres `claim_due_agents` (:2583) |
| `NoticeTaken(n, a)` | a notice that wakes a resident, or a linger that claims nothing | `dispatcher.go` `onNotice` (the resident's `wake`), `claimOne`'s declines |
| `Commit(n, a, ch, o)` | a step's commit: `o` = ok, lost (applied, reply lost), fail (applies nothing); on an error, a stale epoch ends the turn (no release), anything else is a crash | `turn.go` `runTurn`, `build`, `commit` (:1568), `commitFailed` (:1241), `exitOf`; memory `CommitStep` (:1835); Postgres `commit_step` (:2820) |
| `Marker(n, a)` | the crash marker at the same epoch and step, then the release unless fenced stale | `turn.go` `crashMarker` (:2067), `marker` (:2091), `forget` (:232), `release` (`node.go`:903); memory `ReleaseLease` (:1773); Postgres `release_lease` (:2681) |
| `WatchdogAbort(n, a)` | the watchdog's abort: the marker, no release (W11) | `runtime/watchdog.go` `watchdog`, `abortTurn`; `turn.go` `timedOut` (:2426) |
| `Hibernate(n, a)` | a held resident leaves the table, then releases at its epoch | `turn.go` `hibernate` (:322), `node.go` `unregisterReleasing`, `release` |
| `TickStart(n)` | the renewal timer fires (at T/3, re-armed from the tick) and the tick reads `now` | `runtime/leases.go` `leases` (:28), `renew` (:73) |
| `RenewEnd(n, S, o)` | the rest of the tick: `RenewLeases(node, S, ttl, now)` (ok, fail, reply lost), a resident it did not keep is a zombie, then `lapse(now)` with the line now + T/3 + T/6 + `skewLocked()`, then `compareClock` (may fail) | `leases.go` `renew`, `lapse` (:230), `lapseMargin`, `renewCallDeadline`; `runtime/clock.go` `skewCap`, `skewLocked` (:36), `compareClock` (:56); memory `RenewLeases` (:1743); Postgres `renew_leases` (:2660) |
| `Evict(n, a)` | an evict notice for a newer epoch loses the resident; the watch may drop it | `leases.go` `onEvict` (:333); memory `notifyEvict` (:3287); Postgres `_notify_evict` |
| `Crash(n)` | a node dies and restarts: residents gone, nothing released, watches lost, no clock reading | `runtime/node.go` `Run` (a new process) |
| `Advance` | time passes; a tick fires within `LateMax` of its timer, and the rest of a tick ends within T/12 of its `now` | `renewCallDeadline`, `renewDeadline` |

## Invariants

| Name | Statement | ST-19's |
|---|---|---|
| `OneNodePerEpoch` | every epoch of an actor is committed by one node | (1) |
| `OneCommitPerStep` | each (epoch, step) of an actor is committed at most once | (1) |
| `CommitsUnderALiveLease` | no commit is applied unless the store shows the lease held by its node and unexpired at the commit's `now` | (1) |
| `NoDoubleConsume` | no message is consumed twice | (2) |
| `NoneLost` | a message is consumed exactly when the store's commit consumed it, and exists exactly when it was inserted | (2) |
| `RetriedCommitIdempotent` | after a commit applied with its reply lost, the node's next commit at that (epoch, step) applies nothing | (3) |
| `PostIdempotent` | a post retried under its id adds no row (`PostRetry` was in the early, unfinished runs only; it changes nothing in the store by construction, so the finished runs set `MaxPostRetries = 0`) | (3), K-63 |
| `WithdrawnNeverFires` | a withdrawn timer is never consumed, and no turn of an epoch after the withdrawal holds it | (4) |
| `EpochsRise` (property) | epochs only rise | (5) |
| `NoOddRefusal` | the store refuses a commit for no reason but a stale epoch | (the model's own check) |
| `NoTwoInTurn` | no two nodes are inside a turn of one actor at once (the lapse's promise, wake-path §2, W20; `clock.go`) | the coordinator's addition |

`PendingIsTaken` (a pending message is eventually consumed or withdrawn, under `FairSpec`) is written; see the
results for whether it was checked.

## Where the spec guessed

Each is a question for the code, with where I looked.

1. Is a node's clock a constant offset from the store's? The spec has no drift and no jump
   (`runtime/lease_lapse_test.go` `TestAClockJumpLosesOnlyWhenTheRenewalFails` tests a jump; the spec does not).
2. Does `compareClock` measure the offset exactly? The spec takes the measured offset to be the true one; the
   code takes the midpoint of a call that may last up to T/12 (`runtime/clock.go` `compareClock`), so its error is
   up to half the call's asymmetry, which the widening does not allow for.
3. Is the store's clock ever used to judge a lease? The spec says no: every claim, renewal and commit takes the
   caller's `now` (`claim_agent`, `claim_due_agents`, `renew_leases`, `commit_step` take `p_now`;
   `dispatcher.go` `poll` passes `n.d.Clock.Now()`); `StoreNow` (`clock_timestamp()`) is read only by
   `compareClock`.
4. Does a turn consume its whole claimed batch in its first step? The spec says yes; mid-turn merges (`drain`), a
   boot-only first turn and a declined batch are not modelled (`turn.go` `runTurn`, `drain`).
5. Does the crash marker's own store call always return? The spec's marker either applies or is refused; a
   marker that fails (`markerLost`, `backOff`'s wait holding the lease) is not modelled (`turn.go` `crashMarker`,
   `backOff`).
6. Is the crash policy retry? The spec follows `DefaultLifetime` (`OnCrash: retry`, `domain/modules.go`:320); the
   park path (`commitFailed` with `refusedForGood` or `OnCrash: park`) is not modelled.
7. Does the open turn's backoff (K-40, `_open_turn_waits`, memory `claim`) matter to safety? The spec claims
   without it, which only adds behaviours.
8. Does the poll's hold matter (a claim the policy declines, `dispatcher.go` `poll` `d.hold`)? Not modelled.
9. Does a re-host replace the old turn at once? The spec does; the code registers the new resident waiting for the
   previous host (`node.go` `registerSlot`, `hostAlone`) and renews once before entering the behaviour.
10. Which residents does a renewal ask for? The spec lets it ask for any subset (`renewable`: a stalled turn, an
    aborted one, a waiting re-host and a lost one are left out, `leases.go`).
11. Is the renewal's store write, its verdict and the lapse one step? The spec makes them one action anywhere
    within T/12 of the tick's `now`, with the store's end at `now + TTL` and `proven := now` for a kept lease (the
    code's rule, `r.proven.Equal(proven[id]) || now.Before(r.proven)`, comes to the same in an atomic step).
12. Is only the newest evict per actor worth keeping? The spec keeps one per (node, actor), the highest epoch,
    since `onEvict` acts only when the resident's epoch is lower (`leases.go` `onEvict`).
13. Does a crashed node restart under the same `NodeID`? The spec assumes so; then `claim()` lets it take its
    own still-live lease back at once (`holder == node`). `runtime/node.go` `Config.NodeID`; not confirmed how
    the binary picks it on restart.
14. Can a commit's work notice be lost? Only the post's notice is lossy in the spec (`MaxDropped`); the
    commit's notices (`x` to A2) always arrive. The poll covers both either way.
15. Whose clock dates a message? The writer's: the poster's node for a post, the committer's for a send
    (`domain.SendMessage`, `insertMessage`); consumption is checked at the committer's `now`.
16. Can a commit in flight when its resident is lost still apply? In the spec the commit is atomic, so one that
    applies is ordered before the loss; the code checks `commitCtx` at the commit's start only (`turn.go`
    `commit`), and the store's epoch fence decides the rest.
17. Does the timer withdrawn in the step that consumes it stay consumed? Yes in the spec, as in memory
    `CommitStep` (`if m.ProcessedAt != nil { continue }`).
18. Do ticks fire on time? The reported runs use `LateMax = 0`; a late tick narrows the lapse's margin
    (`clock.go`'s comment on `skewCap` reserves T/24 for it), and the spec can take it (`LateMax`).
19. Is the clock read at the start of a run? The skew runs start with the offset read (`ReadAtStart = {TRUE}`):
    the widening in effect, the generous case for the holder.
20. Does the lapse's guarantee survive the coarse clock of the finished protocol runs? At TTL 6 the call's
    deadline (T/12) rounds to 0 and the cancel lands at the verdict, a little kinder than the code; the TTL 12
    faults run (deadline 1) found nothing in the part it explored, and the skew runs use TTL 24 (exact).
21. Is a node's `now` for a claim read when the claim is made? The spec reads it in the claim's own action; the
    code reads it just before the store call (`claimOne`: `at := n.d.Clock.Now()`, `poll`: `now` at the poll's
    start, before `ClaimDue` and its per-claim decisions), so a claim may land later than its `now`, which only
    makes a claimant later, not earlier.

### The five guesses most likely to hide a second finding

1. **2, the offset's measurement.** `compareClock` takes the midpoint of a call that may last T/12; its error is up
   to half the call's asymmetry, as large as the whole cure's cap (T/24). A holder that under-measures its own skew
   widens too little, and the spec, which measures exactly, cannot see it.
2. **1, constant offsets.** The widening is the last reading, up to a renewal interval old; a clock step (NTP, a
   VM resumed) between the reading and the verdict moves the holder's offset with nothing to cover it, and the
   spec has no step.
3. **18, ticks on time.** A tick that fires late (a GC pause, a loaded runner) reads its `now` late and finds less
   of the lease left than the line assumed when it kept the resident a tick earlier; the code reserves T/24 for it
   (`skewCap`'s comment), and the cure spends that same T/24 on skew. All reported runs use `LateMax = 0`.
4. **13, a restarted node keeps its `NodeID`.** If two live processes ever share a node id (a replacement started
   while the old one is partitioned, not dead), both renew the same lease (`renew_leases` checks the holder's id,
   not the epoch), neither is fenced until another node claims, and both run turns. The spec's crash only kills.
5. **16, a commit in flight across the cancel.** The spec's commit is atomic; the code's `commit` checks
   `commitCtx` only at its start; the lease's loss cancels the call's context (`turn.go` `commit`: "lease lost
   during commit"), but a statement already sent may still apply, after the holder gave the resident up and after
   the lease's end, until another node claims (the store fences by epoch only). That is `CommitsUnderALiveLease`'s ground, which the atomic commit cannot reach.

### Where `specs/` sits

No Go file, so no package. A change under `specs/` is no `wholePrefixes` entry and no `readers` tree in
`scripts/affected/main.go`, so CI selects only the always-run packages (`internal/boundaries`, `tests/shipped`),
which walk the whole tree for `.go` and `_test.go` files and find none here. `TestNoTestsBuildReadsTheRepositoryRoot`
and `TestTestsReadNoDocumentsOrConsole` (`internal/boundaries/test_inputs_test.go`) guard the heavy packages
against reading `docs/`, `web/`, `sdk/` or the root through esbuild; neither lists the root's directories, and no
test keeps such a list, so a new top-level directory is allowed. It changes the root's listing, which no heavy
package's test opens (that is what the two tests hold). CLAUDE.md's layout block does not name `specs/`; adding it
there is the owner's to approve.
