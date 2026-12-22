# The quality program

**Plan · stands · written by the owner with Claude sessions.**

Written 2026-11-12. The owner's instruction of that day: quality is critical for a runtime this
complex, it cannot claim to be durable and have concurrency or distributed-system defects, and
the work below is to be carried through without waiting for a further word. This is the plan and
its record. It follows `docs/2026-11-12-plan-wake-path.md`, whose method it repeats.

## 1. The method

The wake path was twice predicted wrongly by reading it. Three steps fixed that, and found two
defects no hand-written test had (a store watch never reopened; two nodes running one actor at
once when a lease's renewals failed), and then a mistake in the first fix:

1. **Written down.** The part's promise in one sentence, then its states, its events and, for
   each pair, what happens and how long anything can wait: derived from the code with file and
   line, never from memory. Windows are listed with their bounds and whether a test covers them.
2. **Made visible.** What a failure dump must show for a wrong guess to be refuted in minutes: an
   event for each decision, the state readable. No behaviour changes.
3. **Tested as a whole.** An explorer over named points and events, asserting the document's
   table row by row, total (every combination has an entry), with faults as events. It lands
   green at the documented bounds; what exceeds its row or matches none is reported and never
   fixed in the same change or loosened. A reduced set on SQLite and Postgres, and a seeded walk
   in the nightly run.

Each fix that follows is its own change, with its test first, and tightens a row in the document
and in the explorer together. A decision that changes what the product promises goes to the
owner.

## 2. The areas, in order

### Q1. Reading while writing, on a single node

Single-node SQLite is what the owner runs. Known, unfixed (2026-11-11): one SQLite connection
lets a reader of a session's ledger hold up a step's commit; the pump that feeds a followed
stream runs inside the turn's path; a client's follow that reconnects. The promise to state:
what a reader may cost a writer, and what a follower is owed (order, no gap, no duplicate across
a reconnect) and by when. The events: a ledger read, a view read, a follow opened, cut and
resumed, an archive, a slow reader, a commit, concurrently. The stores: SQLite first, then the
ephemeral store's streams (memory, Redis).

### Q2. A call that waits for an answer

A held call: an approval, a client tool, external work, a call another actor serves, each with a
timeout. The most defects of any area so far (a timeout firing after the answer; a join that
never completed; calls left when their server was gone; the listing and the answer disagreeing
in 37 of 112 cells). The promise: a held call is answered exactly once or times out exactly
once, never both and never neither, across a crash, a re-host, a park, a replay and a session's
close; and it is listed to exactly those whose answer would be accepted. The events: an answer,
a second answer, the timeout, the holder's crash, a park and an unpark, the server's close, the
session's close, each at every point of the call's life.

**Built apart from Q2 (2026-11-21, the coordinator's word): K-7.** Q2 is not a live program; the stress harness's
part of it, held calls in the model and a kill between a call's hold and its answer (`domain/coordtest/stress`:
`held.go`, `held_gen.go`, `held_invariants.go`, `held_proof.go`; five situations; the invariants
`HeldCallsKeepTheirTimers` and `NoCallMessageAfterAClose`), was built on its own as K-7. The rest of Q2 (a second answer,
a re-host, a park, a replay, the server's and the session's close, at every point of a call's life) is unbuilt.

### Q3. Ending a session

Close, then archive, then purge: the one place the kernel removes rows. The promise: nothing
committed is lost before the archive holds it; nothing runs after a close; a module's owed
lifecycle call is made at least once; a failure at any point leaves a state the next attempt
completes. The events: a message, a timer, a turn in progress, a module's close failing, the
artifact store failing, a crash, a second node, at every step of the three.

Found first (2026-11-13, from the stress test's nightly Postgres run), before the part is written
down; its first assertions:

1. **A sender that has closed is told nothing.** Its message to a sibling, still unread when the
   sibling closes, is marked processed and bounced to no one (`domain.BouncesTo`; `docs/model.md`
   §2.2 "The bounce"). The model as written. Example: stress seed 2076400032, eleven operations:
   two roots, r3 sends r2 a message, r3 is killed, r2 is killed with it unread; seed 14 at 150
   operations is the same (r22 sends r21 two messages, both killed, r22 first). The stress test's
   invariant `NothingSentIsLostAtAClose` fails on both, on memory and SQLite alike: the invariant
   and the rule disagree. Stated, not yet judged.
2. **A terminate to a closing or closed actor ends its live descendants; the message alone is not
   stored.** The target stays as it is and hears nothing; each live descendant gets the kernel's
   terminate, as under a live target (`docs/model.md` §2.6). The memory store and the stress
   model did this; SQLite and Postgres did not store the message and stopped there, leaving the
   descendants open (stress seed 2076800113 at 150 operations, op 103; its shrunk trace of 48).
   What a real node had was a delay, not a leak: the descendants ran on and were closed by the
   sweeper at a child's idle or lifetime (by default 15 minutes after its last turn, six hours
   after its spawn at the most), by the session's terminate or by a kill, each of which walks the subtree through a
   closing or closed actor; the session stayed running until then. Fixed 2026-11-13 (branch
   `terminate-closing`): the contract scenarios
   `ATerminateToAClosingOrClosedChildEndsItsLiveDescendants` and
   `TerminatesToClosedAndLiveChildrenCloseInTheOrderSent` (`domain/coordtest/terminateclosing.go`)
   on every store, and the seed and the trace as fixed cases on every store (`stress.Fixed`,
   `TestStressFixed`).
3. **An actor's own close does not close its children.** An actor that commits `closing` itself,
   not by a terminate, leaves the children it spawned live, those of the closing step itself
   included, and its close turn commits `closed` with them live, on every store and in the model.
   They run on and are closed as the descendants above were: the sweeper at a child's idle, the
   session's terminate, a kill or an operator's terminate of the closed actor
   (`AnActorsOwnCloseLeavesItsChildrenLive`, `TheKernelsClosesReachThroughAClosedActor`). The
   model as built: `docs/model.md` gives the subtree rule to a terminate sent to an actor (§2.6) and
   to a spawn by an actor already closing (§2.4), never to an actor ending itself, and a child's
   default idle is the backstop for a child its parent did not close (§2.8 "Deadlines";
   `domain.DefaultChildIdle`). No document says in so many words that a parent's own close
   leaves its children open.

### Q4. What a caller is shown is what it may do

Not a state machine: a table. For every listing and the act it offers (calls and answers was the
first: `usecase/list_calls_test.go`), every kind of caller against every item: listed exactly
when the act would be accepted, with each stated exception named. One test per pair, found by
walking the route table for a listing beside an act.

## 3. Not in this program

The step's commit (five slots, the fold never re-run) has produced no finding and is left as it
is. The stores' contract suites are in good shape and the wake path's explorer found the three
stores identical. The workspace engine's quality is its own repository's.

## 4. Record

`docs/quality-report.md` is the full account, written to be read without the code: each area's
promise, how it is verified and where the check runs, what was found and what is open. The
table below is the index.

| Area | Document | Visible | Explorer | Findings |
|---|---|---|---|---|
| The wake path | `docs/wake-path.md` | 2026-11-12 | 2026-11-12, about 4,700 orderings | a watch never reopened (fixed); two turns at once on a lapsed lease (fixed, then corrected the same day) |
| Q1 | | | | |
| Q2 | | | | |
| Q3 | | | | a terminate to a closing or closed actor left its live descendants open on SQLite and Postgres (fixed) |
| Q4 | | | | calls and answers: 37 of 112 cells (fixed) |
