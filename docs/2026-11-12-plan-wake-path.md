# The wake path: a plan

**Plan · stands · written by the owner with Claude sessions.**

Draft, 2026-11-12. A plan, not a design: nothing here is built. It follows a day in which the
kernel's rule for what a step commits held without a single finding, and the part that decides who
takes a due message, and when, produced both of the kernel's findings and was twice predicted
wrongly by reading it.

## 1. Why

The wake path is the dance between a work notice, a lease, the poll and the resident that holds an
actor between turns (`runtime/dispatcher.go`, `node.go`, `turn.go`, `join.go`). What it must do is
simple to say and is said nowhere in one place. What it does is spread over comments in four
files. On 2026-11-11:

- A message that came due between the wake policy's read of the inbox and the idle window's sat
  behind a lease for the whole window (fixed: `idleFor` takes the instant the policy was asked).
- A notice that reaches a resident on its way to a hold of zero is dropped with it, and the
  message waits for the next poll tick (bounded, by design, and written down only in a comment).
- A notice the store drops for an idle resident waits out the idle window, up to five minutes,
  because the poll does not claim a leased actor (found by reading; never seen fail).
- Two stalls on CI were blamed on this path and were the test harness starving SQLite's lock.

The last is the reason for the plan as much as the first three: a part of the kernel whose
behaviour cannot be predicted by its owner is under-specified, however well it tests.

## 2. The promise

The plan's first product is this sentence, agreed, with its bound filled in from the code:

> A message that is due for an actor that is neither closed nor parked, and that the actor's wake
> policy accepts, is taken by a turn within one poll interval of the later of its coming due and
> the end of the turn in progress, on some node of the fleet, whatever notices were lost and
> whatever the resident was doing. No two turns of one actor ever run at once.

The second half is safety and is already enforced by the epoch fence and tested. The first half is
liveness and is today a consequence of several mechanisms that are each tested alone. The third
finding above breaks it as written (five minutes, not one poll interval), so the plan ends in at
least one decision.

## 3. Three tasks

### W1. The path written down as a state machine (`docs/wake-path.md`)

Derived from the code, with file and line, and checked against the tests that exist:

- **The states** of an actor as a node sees it: not held; lingering toward a claim; resident in a
  turn; resident in its idle hold; resident held because the policy declined; leaving (between
  unregister and release); forgotten with its lease left to another epoch or to the watchdog;
  lost.
- **The events**: a notice; a poll tick; a timer the resident set; the injected clock passing a
  due time; a turn's end, final or not; a lease lost; a renewal failing; shutdown.
- **For every state and event**: the transition; what becomes of a notice delivered in that state;
  who is responsible for the message afterwards (the resident, a linger, the poll, another node);
  and the bound on how long it can wait.
- **A table of windows**: every cell where the answer is "nobody until the poll" or longer, with
  its bound and whether it is by design.

Its acceptance is that the three findings above, and the unpark test's race of the same night,
can each be read off the table without reading the code.

### W2. The path made visible

A failure dump today cannot say whether an actor is resident or whether a notice was delivered;
both would have refuted the wrong guesses in minutes.

- A node event for a notice, with its outcome: woke a resident, started a linger, joined a linger,
  deferred because the node is full.
- The resident's state readable: for each actor a node holds, whether it is in a turn, in its idle
  hold or held by the policy, and until when. Through the node's own events and a read the
  harness's dump and the topology view can use; nothing on `domain.Step`, nothing on the store.
- `arbortest`'s timeout dump prints both.

Small, and before W3, since it is what makes W3's failures readable.

### W3. The promise tested as a whole

The runtime's harness already has fake timers, a gated behaviour and hooks. What is missing is
using them systematically and not one hand-built case at a time.

- **Named points** in the path where the harness can hold a resident: after a turn's commit,
  before and after the policy's read of the inbox, before the idle window is computed, before
  unregister, between unregister and release.
- **An explorer**: for a small set of events (a message inserted with its notice; the same with
  the notice dropped; a poll tick; the clock passing a due time; a second node's poll), every
  ordering against every named point, to a bounded depth. After each: let the node settle, fire
  one poll tick, and assert the promise (the message was taken) and safety (one turn at a time,
  epochs only rise).
- On the memory store in the unit suite; a reduced set on SQLite and Postgres under the
  integration tag, since the stores differ in when a notice is produced.
- A seeded random walk of the same events in the nightly stress run, whose failure prints its
  seed and W2's dump.

Pull request A, the explorer on the memory store, is built (`TestWakePathOrderings` in
`runtime/wakeexplore_test.go`, its oracle in `runtime/wakeoracle_test.go`); what remains is the
reduced set on SQLite and Postgres and the seeded walk in the nightly stress run.
The fault events are built as well (wake-path.md §5 W6, W7, W10, W11, W12 and W14 to W17: a failed read while the hold is computed or while asking, a linger whose claim fails, a full node, a watchdog end, a failed release, renewals failing past the lease, a crash, a cap's stop, a shutdown and notices before `Ready`).

W3 is built (2026-11-12). The reduced set runs on SQLite and Postgres under the integration tag
(`runtime/wakestores_integration_test.go`): 325 orderings per store, each over a fresh database, with the explorer's
oracle and assertions unchanged, and none differs from the memory store. On SQLite the ordering's bubble settles as
on the memory store, since SQLite raises its notices in process. On Postgres a listener waits in a network read and
no bubble can settle around it, so the store and its watches live outside the bubble, and the settle waits for a
sentinel notice to come back before it hands the queued notices to the node. A lost notice is the next one the store
raises for the actor, lost between the store and the node and counted. The seeded walk is
`TestStressTwoNodesWakePathWalk` (`runtime/wakewalk_test.go`): two nodes, two actors, six steps by default
(`ARBOR_STRESS_SEEDS`, `ARBOR_STRESS_OPS`), safety on the whole walk and liveness at quiescence; an overlap of
its gated behaviour with another node's turn is judged by the explorer's rule for the residue (wake-path.md §2,
W20) and counted, and every lapse is held to the rule's bounds. The walk found that the lapse's first rule left a
claim made between two renewal ticks almost no margin (seeds 1448 and 3529 at `ARBOR_STRESS_OPS=24`: given up
100 ms before the lease's end); pull request 75 corrected the rule (wake-path.md §7, W20), and both seeds are now
the residue.

What remains:

- The oracle bounds one actor held at one point of one node. A free walk (a second hold after a let-go, a second node
  that keeps hosting the actor, events while nothing is held) has no row, so the walk checks liveness only at
  quiescence after the table's longest bound, and checks no notice events.
- The fault sets' depth 2 (the residue orderings after a claim off the ticks among them) and the main set's depth 3
  run on the memory store only, and the notice sites the orderings do not reach are wake-path.md §8 item 3.

Every ordering that breaks the promise becomes a row in W1's table and one of two things: a fix,
as its own change with its test; or a bound written into the promise, decided by the owner.

## 4. Order, size and what it is not

W1, then W2, then W3, then the fixes W3 finds. One agent a task, each reviewed against the code by
the session that owns the kernel; `devops` reviews what touches the harness. It starts when the
open pull requests are under five, not before.

Not in this plan, each a backlog row of its own: the stream pump running inside a turn's path; a
single SQLite connection letting a reader of the ledger hold up a commit; the wake policy's own
semantics; the store's error classes. No behaviour changes in W1 or W2. W3 changes behaviour only
through the fixes it justifies, one at a time.

## 5. Decisions it will bring to the owner

- The bound in the promise: one poll interval, or something looser where a notice is lost.
- For a notice lost while a resident is idle: the resident reads its inbox again at each poll tick
  (cheap, and closes the five-minute window), or the poll tells residents which of them have due
  messages, or the window is accepted and stated.
- Whether a resident on its way out hands a pending notice on, or the next poll tick is the answer
  as today.
