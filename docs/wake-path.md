# The wake path

The assertions this document is the detail of: [WAKE-1 to WAKE-6](quality-report.md#3-the-wake-path) in `docs/quality-report.md`.

This is the wake path written down as a state machine: which node takes a due message for an actor, and when,
through work notices, leases and claims, the poll, lingers and the resident that holds an actor between turns. It is
task W1 of `docs/2026-11-12-plan-wake-path.md`. It was derived from the code on 2026-11-12 at commit `22d495e1`, and checked
against the tests that exist then. Where it and the code disagree, the code wins. Line numbers are for that commit.
It changes no behaviour. The defects it found are in the table of windows (§5), not fixed; its one open
finding, two nodes running a turn of one actor at once, was fixed on 2026-11-12 (§7, W20), and the rows that
fix touched cite functions rather than lines.

The runtime is `runtime/dispatcher.go`, `node.go`, `turn.go`, `join.go`, `leases.go`, `watchdog.go`, `policy.go` and
`timers.go`. The store side is read from the memory store (`store/memory/coordination.go`); where SQLite or Postgres
behave differently on this path, the text says so.

## 1. The settings the bounds are written in

| Symbol | Setting | Default | Where | Live |
|---|---|---|---|---|
| P | `Config.PollInterval`, `runtime.poll_interval` | 1 s | `runtime/node.go:117`, `:327` | no (boot only, `domain/tunables.go:66`) |
| T | `Config.LeaseTTL`, `--lease-ttl`, `runtime.lease_ttl` | 30 s | `node.go:117`, `cli/commands.go:113` | no |
| T/3 | the renewal tick | 10 s | `runtime/leases.go` (`leases`) | follows T |
| T/6 | the lapse's margin m: at a tick a resident whose lease ends (proven + T, by the node's clock) in less than T/3 + T/6 is given up at that tick, since it cannot afford to wait for the next (W20) | 5 s | `runtime/leases.go` (`lapseMargin`, `lapse`) | follows T |
| T/12 | the renewal call's deadline, on the node's timers: a renewal that hangs past it is a failed renewal, and the cancel that follows the call lands at most T/12 after the verdict | 2.5 s | `runtime/leases.go` (`renewCallDeadline`, `renewDeadline`) | follows T |
| I | `Config.IdleHibernate`, `runtime.idle_hibernate` | 5 min | `node.go:118`, `tunables.go:128` | yes |
| R | `Config.MaxResidents`, `runtime.max_residents` | 256 | `node.go:117`, `tunables.go:120` | yes |
| H | a resident's hold: I × (1 − residents/R), cut to the next future-dated message in its inbox and to its batch's age deadline | at most I | `runtime/turn.go:269-278`, `runtime/join.go:56-95` | follows I, R |
| L | the wake policy's linger: 0 for a held call's answer and for a closing actor (its inbox takes nothing more); `debounceInitial` (0) for a user message or boot in the first `debounceAfterTurns` (1) turns; else `debounce` (300 ms) | 0 or 300 ms | `runtime/policy.go:56-64`, `domain/modules.go:205` | per definition |
| D | `Config.ClaimDelayBase` × residents, added to a notice's linger when the notice is not hinted at this node (an empty hint counts as another node) | 5 ms × residents | `dispatcher.go:97-99`, `node.go:119` | no |
| S, M | `StallTimeout`, `MaxTurnDuration` (the watchdog) | 2 min, 15 min | `node.go:119` | yes |

"Within P" below means "by the next poll tick": the dispatcher re-arms the poll from each tick
(`dispatcher.go:27`), so the next tick is at most P away, plus however long the poll's store calls take.

## 2. The promise

From `docs/2026-11-12-plan-wake-path.md` §2, its last sentence reworded as the owner decided on 2026-11-12 (it read "No two
turns of one actor ever run at once", which the code did not keep across nodes: §7):

> A message that is due for an actor that is neither closed nor parked, and that the actor's wake
> policy accepts, is taken by a turn within one poll interval of the later of its coming due and
> the end of the turn in progress, on some node of the fleet, whatever notices were lost and
> whatever the resident was doing. No two turns of one actor commit.

What keeps two turns of one actor from running at once is this: a node gives up a resident, and stops its turn,
that it can no longer prove it holds, at least LeaseTTL/12 (2.5 s at the defaults) before its lease's end by its
own clock, usually a renewal interval (10 s) before, and so before another node can claim the actor. How: at a
renewal tick it gives up any resident whose lease would end in less than a renewal interval plus LeaseTTL/6
(15 s), which leaves at least LeaseTTL/6 (5 s) at the verdict, and the renewal call ends at LeaseTTL/12, so the
cancel that follows it lands at most 2.5 s later. A resident proven by a renewal survives two failed renewals,
whether a tick reads late or early by less than LeaseTTL/6; one claimed in the second half of an interval can
survive three. A behaviour that does not honour its context can still overlap the next holder's turn until it
returns; that is what a recorded call's idempotency key is for. The same holds past a node's shutdown, which cancels the turn's context: a behaviour that ignores it overlaps the next holder's turn once the lease runs out unrenewed, and the old epoch's commit is refused (`TestAShutdownTurnHeldInTheBehaviorOverlapsTheNextHoldersAsTheResidue`). A renewal the store applied whose reply was lost
makes the node give up a lease the store kept, which is the safe side: the actor waits for the lease to run out.
The margin is a clock margin. The stores take `now` from the caller, so a lease's end is written by its holder's
clock and judged by a claimant's: the promise holds for nodes whose clocks differ by less than LeaseTTL/12 (2.5 s
at the defaults), not LeaseTTL/3, and nothing checks that difference yet (`docs/tasks.md`, the P2 row on a fleet's
clocks); a deployment that wants more raises LeaseTTL.

Beside it, the rule for handing a message to the behaviour (2026-11-12): a message is consumed exactly once; it may
be handed to the behaviour again only at a later epoch, and only after a turn that committed no step consuming it.
Handing is at least once by design, since a turn that commits nothing leaves the inbox as it was, and a recorded
call's idempotency key is what protects an outside effect.

Each clause and what is meant to keep it:

| Clause | Mechanism | Where |
|---|---|---|
| "a message that is due" | `Message.Due`: unprocessed and `DeliverAt` not after now. A store raises a work notice only for a message due when it is written; a future-dated message never gets one. On Postgres both times are at the microsecond (docs/read-write.md §3.2), so a message due at the instant of its write, whatever that instant's nanoseconds, raises one. | `domain/message.go:74`; memory `coordination.go:1348`, `:1838`; Postgres `sql/002_procs.sql:2065-2067` |
| "neither closed nor parked" | `Agent.Claimable` (not closed); `domain.ParkHolds` (a parked actor is claimed only for a terminate or an unpark), in the policy, in `ClaimAgent` and in `ClaimDue` | `domain/agent.go:110`, `domain/park.go:78`, `policy.go:93`, memory `coordination.go:1388`, `:1424` |
| "that the wake policy accepts" | `WakePolicy.ShouldClaim`, asked at the linger's claim, by the resident between turns, by the poll (`wants`), and before each mid-turn merge | `dispatcher.go:123`, `turn.go:322`, `dispatcher.go:229-246`, `turn.go:1148` |
| "taken by a turn within one poll interval of its coming due" | the poll: `ClaimDue` every P over every actor with due work and no live lease | `dispatcher.go:141-221`; memory `coordination.go:1395-1446` |
| "... of the end of the turn in progress" | a resident asks its policy again at once after a final turn (`nextTurn`), so a message that arrived during the turn is taken after L | `turn.go:126-131`, `:285-345` |
| "on some node of the fleet" | a lease no node renews expires after T and any node's poll may claim it; a release hands it back at once | `leases.go:40-99`, `node.go:627-635` |
| "whatever notices were lost" | notices are best effort: a store's work watch no longer drops one for want of room (§10; until 2026-11-16 a full 256-entry buffer did), but a notice is still lost when the listener is (the watch ended: W13), by `DropWorkNotices` in tests, or before `Ready`; the poll is named the durable fallback | memory `coordination.go:2803-2817`; `dispatcher.go:33-36`, `:139-140` |
| "whatever the resident was doing" | an idle hold is cut at the next future-dated message and the batch deadline (`idleFor`); a message that came due while the policy was being asked has the resident ask again (`missed`, `rewake`); a failed read while asking retries at P | `join.go:38-95`, `turn.go:133-136`, `:147-155` |
| "no two turns of one actor commit", and none run at once | the epoch fence on every commit; `claimMu`, a read-write lock, keeps a poll's re-host and a start from meeting (a resident's re-claim and a linger's claim take it shared, side by side: per actor, only a resident's own host asks for its re-claim, and a linger claims only while its token is the actor's entry in `Node.pending`; the poll takes it exclusively); a re-host waits for the previous host on the node (`hostAlone`); a lost resident's turn is cancelled; across nodes, a node gives up a resident whose lease it can no longer prove, a renewal interval before another node may claim it (the lapse, W20; §7 the finding it closed) | `node.go:256`, `:535-584`, `:605-617`; `turn.go:325-336`; `leases.go` (`renew`, `lapse`) |

The first sentence does not hold as written. The poll never claims an actor whose lease is live
(memory `coordination.go:1420`, Postgres `sql/002_procs.sql:1477`), and a resident renews its lease while it holds
(`leases.go:116-131`). So a message that only the poll could find, for an actor this node holds, waits until the
resident lets go. Several cells in §4 end that way (§5, W1, W5, W6, W13). The bound is also longer than P by L (and D),
since a claim lingers first. A definition's `debounce` larger than P breaks "one poll interval" on its own.

### The claim lock, and what it still costs (K-56)

`Node.claimMu` is a read-write lock. A resident's re-claim (`nextTurn`) and a linger's claim (`claimOne`) take it
shared, so a node starts its turns side by side; the poll takes it exclusively around `ClaimDue` and the claims it
leads to. Before 2026-11-16 all three took it exclusively, and a node started one turn at a time. What is left is
the poll's section, plain: once a poll interval, from the poll's `Lock` call to its `Unlock`, no new start begins
on that node. Every re-claim and every linger's claim waits for the readers already in the store to return (the
drain) and then for `ClaimDue` and the poll's decisions (the held part), which reads every actor that is not closed
and has no live lease, so it grows with the database (docs/read-write.md, `claim_due_agents`: 16 to 19 ms at 10,000
actors, 152 to 186 ms at 100,000, nothing due). Stage two (the poll outside any node-wide lock) is not built.

Measured 2026-11-16 on a development machine, two nodes on one Postgres, 200 sessions of 300 turns, `ClaimDue`
across the whole drive, 300 or so polls a size, the machine at a load average of 20 to 38 (its own drive and other
work), so the figures are for a loaded machine. The drain is the wait for the lock, the held part the time under it:

| actors in the database | drain p50 / p99 ms | held p50 / p99 ms | pause (call to let go) p50 / p99 ms | held part before the change, p50 ms |
|---|---|---|---|---|
| 200 | 43.6 / 133.8 | 23.9 / 98.4 | 71.9 / 179.6 | 2.2 |
| 2,000 | 27.9 / 131.5 | 19.8 / 78.0 | 53.4 / 172.3 | 6.7 |

(20,000 actors, extra, after only: drain 25.3 / 121.9, held 73.1 / 206.3, pause 102.2 / 290.9.) The held part is
longer after the change than before (2.2 ms against 23.9 ms at 200 actors) and why is not shown: the
node now runs beside the poll the turns its lock used to queue, on a machine loaded as above, and no profile of the
held part was taken. The lock before the change had the poll wait 360 ms at the median for the
turns ahead of it (drain p50 364 ms at 200 actors); that wait is the lock's cost the change removed.

Where an operator sees the residue: in `arbor.runtime.wake.duration_seconds` by `turn.via`. The routes that go
through a claim (`notice`, `resident_asking`, `resident_woken`) show it in their tail: a start that came due during
the poll's section waits up to the pause, so the tail of those routes reaches the pause's p99 (170 to 180 ms in the
loaded run above), once a second a node. `notice` also carries the linger (a mean of about 116 ms before and
after the change in the 200-session load, so its figure is the linger's and not the lock's); `poll` is the route the
poll's own claims take.

## 3. The states and the events

### 3.1 States of one actor as one node sees it

The plan's list is kept, split where the code behaves differently in two parts of one state, and extended by four
states (marked new).

| Id | State | What embodies it |
|---|---|---|
| N | Not held: no entry in `Node.residents` or `Node.pending`. The lease is free, another node's, or (N*) still this node's though no resident holds it. | `node.go:247-248` |
| G | Lingering toward a claim: `Node.pending[id]` is set and a `claimAfterLinger` goroutine waits L + D, then `claimOne` reads the inbox and asks the policy (before the lock), and under `claimMu`, shared, admits itself (the actor not resident, its token still the actor's entry in `Node.pending`, a slot counted over the residents and the claims in flight) and claims | `dispatcher.go:61-68`, `:73-104`, `:107-137` |
| W (new) | Registered and waiting for the previous host of the actor on this node to return: `resident.waiting`, `resident.prev`. Never renewed. | `node.go:500-521`, `:535-584`, `leases.go:117-119` |
| T | Resident in a turn: `resident.turn` true, `resident.cancel` set; with `onNewMessage` redirect or interrupt, `resident.notice` is the turn's listener | `turn.go:576-586`, `:694-696`, `:1190-1223` |
| A (new) | Resident asking, between turns: the `host` goroutine in `nextTurn` (reload, peek, an in-place linger of L, the policy, the re-claim) and then in `idleFor`. `asked` is the clock read before `nextTurn`. | `turn.go:121-136`, `:285-345`, `join.go:56-95` |
| I | Resident in its idle hold: `host`'s select loop over `ctx.Done`, `lostCh`, the hold timer, the retry timer and `wake`; `resident.held` false | `turn.go:141-211` |
| Hd | Resident held because the policy declined: the same goroutine and loop as I, entered from the poll's `hold` with `run` false, `resident.held` true until a turn runs. It asks once at once (A) before its hold. | `join.go:18-36`, `turn.go:107`, `:121`, `:579` |
| O (new) | On its way out: `host` has decided to hibernate (a hold of zero, the hold timer chosen by the select, a declined wake whose cut is zero) and has not yet unregistered. Still in `residents`, so a notice goes to its `wake` channel, which nothing reads again. | `turn.go:137-139`, `:166-168`, `:199-201`, `:241-242` |
| X | Leaving: unregistered, lease still this node's, release not yet made | `turn.go:241-243` (`hibernate`: unregister, then release) |
| F | Forgotten: unregistered after a turn that did not end final (but for a crash whose marker the store refused, which stays resident and waits: the F table's row for it). Released for a crash, a cap's stop and shutdown (then N); left to its TTL for a watchdog end, and for a lost or fenced lease, which is another epoch's (then N or N*) | `turn.go:215-226`, `:26-45` |
| Lo | Lost: `resident.lost` true and `lostCh` closed, from an evict notice for a newer epoch, a renewal that did not keep the lease, the lapse (the node can no longer prove the lease by its clock: W20), or the poll re-hosting the actor on this node; still in `residents` until its host notices | `node.go:605-617`, `leases.go` (`renew`, `lapse`, `onEvict`), `dispatcher.go:198-205` |
| Z (new) | No node running for it here: before `Run` has opened its watches (`Ready`), or after its context is done | `node.go:365-417` |

A parked actor is not a node state. On a node it is A then O straight after the park's final turn (`idleFor`
returns zero for it, `join.go:62-64`), and N afterwards, where only a terminate's or an unpark's claim takes it.

The reflection (`runtime/reflect.go`) reports each resident's coarse `state`, `turn` (T), `held` (Hd, and an Hd
resident while it asks) and `idle` (everything else registered), and beside it its `phase` (`runtime/phase.go`):
`waiting_for_previous_host` (W), `in_turn` (T), `asking` (A), `idle_hold` (I), `held_by_policy` (Hd), `leaving` (O,
and F while a turn that did not end final leaves the table: the two share the word), or `lost` (Lo, shown over any
of them), with `until`, the hold's end, in I and Hd. It also lists `lingering`, the actors in G, and `releasing`, the
actors in X, from the unregister until the release has returned. N, and F once it has left the table, are the
absence of an entry.

What else of the path is visible (W2 of the plan): a `notice` node event for every work notice that reaches the
node (e1), with its `outcome`: `resident` with the resident's phase at that instant as `state` (it does not say the
resident woke: in T the notice is buffered, in O it is lost), `linger_started`, `linger_joined` or `deferred_full`.
Like notices in a row are one event with a count. Notices are kept in a window of their own (the node events read
with `window=notices`), so they never push a lost lease or a lost watch out of the events' window; a notice
lost (e2) has no event, and shows as a due message with no notice beside it. The counter `arbor.runtime.notices` (by `notice.outcome`, one for every notice the dispatcher takes off the watch, exact where the events' queue is not; the outcome `merged` is not a notice taken but the notices the watch folded into one it handed over, §10) set against what the store sent is how a drop shows: sent = taken + merged, which the load run asserts on every node of every run. The histogram `arbor.runtime.wake.duration_seconds` (by `turn.via`: `notice`, `poll`, `resident_asking`, `resident_woken`: a resident that found work in its read at a turn's end, A, or waited in its idle hold, I, and was woken) is the wait from a message's due instant, or the end of the actor's previous turn if later, to its turn's start; its tail near P or near L + P on the poll's route is a dropped notice (`docs/model.md`, "The wait before a turn"). A `wake_residents` event says
a wake that was not a notice (e14) and its cause; `watch_lost` and `watch_restored` say the work watch's state.
`arbortest`'s timeout dump prints the residents with their phases, `lingering`, `releasing`, the notices and the
events.

### 3.2 Events

| Id | Event | What carries it |
|---|---|---|
| e1 | A work notice reaches the node | `WatchWork` channel, `dispatch`, `onNotice` (`dispatcher.go:20-25`, `:37-69`) |
| e2 | A notice is lost: the watch ended (a listener lost, or its notices raised while it was), `DropWorkNotices` (tests), or it was raised before `Ready`. A full buffer is no longer a cause: the watch keeps a set that is never full (§10, K-57) | memory `coordination.go:219`, `:2805-2817`; `dispatcher.go:21-23`; `node.go:415-416` |
| e3 | A poll tick, or `Kick` | `dispatcher.go:26-28`, `node.go:426-430` |
| e4 | The resident's hold timer fires (H, already cut to its own next timer or batch deadline) | `turn.go:141`, `:166-168` |
| e5 | The resident's retry timer fires (P after a failed store read while asking) | `turn.go:152-155`, `:169-179` |
| e6 | The resident wakes itself (`rewake`, after `idleFor` reports `missed`) | `turn.go:133-136`, `:195-198`, `:257-265` |
| e7 | The clock passes a future-dated message's due time. No store raises anything for it. | (no code: absence of a notice) |
| e8 | `Sessions.AdvanceClock` makes future-dated messages due, with a notice for each | memory `coordination.go:1198-1230` |
| e9 | The turn ends final (a park is final) | `turn.go:111-120` |
| e10 | The turn ends not final: crash, stopped (a cap), shutdown, watchdog, lease_lost, stale | `turn.go:112-114`, `:220-226` |
| e11 | The lease is lost: an evict notice for a newer epoch, a renewal that did not keep it (`lease_lost`, cause `not_kept`), the lapse (cause `lapsed`, e12), or the poll re-hosting | `leases.go` (`onEvict`, `renew`, `lapse`), `dispatcher.go:204` |
| e12 | A renewal fails (an error, or a call that hangs past its deadline of T/12): nothing is extended. The resident holds while it can afford to wait for the next tick; at the first tick where proven + T < now + T/3 + T/6 (with less than T/2 left: the second failure in a row for a lease proven on a tick, at 20 s at the defaults; the third for one claimed in the second half of an interval) it is lost (e11, cause `lapsed`): its turn cancelled, nothing released, at least T/12 before its lease's end. A kept renewal moves proven, so one failure followed by a kept renewal loses nothing | `leases.go` (`renew`, `lapse`, `lapseMargin`, `renewCallDeadline`) |
| e13 | Shutdown: `Run`'s context is done | `node.go:407-412` and every `ctx.Done` case |
| e14 | `WakeResidents`: the harness moved its clock (`arbortest`, through `memory.Clock.OnMove`; cause `asked`), a poll tick while the work watch is lost (`watch_lost`), or the watch back (`watch_restored`); each a `wake_residents` node event | `node.go` (`wakeResidents`), `dispatcher.go`, `arbortest/arbortest.go` |
| e15 | A release fails at hibernation | `node.go:627-635` |
| e16 | A store read fails while lingering or asking | `dispatcher.go:80-84`, `:118-122`, `:126-130`; `turn.go:292-296`, `:304-308`, `:335-340` |
| e17 | A future-dated message from someone else arrives (a step's send with `At`, which `domain.SendMessage` allows to any actor, `domain/step.go:390-409`) | no notice: memory `coordination.go:1838` |

## 4. The transition table

Columns: the event; the transition; what becomes of a notice delivered in this state; who is responsible for the
message afterwards; how long it can wait, from the event, before a turn takes it (assuming the policy accepts it and
the node is not full). "Poll" means any node's poll; "this poll" means this node's.

### N, not held

| Event | Transition | A notice here | Responsible after | Bound | Ref |
|---|---|---|---|---|---|
| e1 | → G, unless the node is full (residents + pending ≥ R), when it stays N | starts a linger; dropped if full | the linger; if full, the poll | L + D; if full, see W10 | `dispatcher.go:55-68` |
| e2 | stays N | lost | the poll | P | `TestLostNoticeTheNextPollFindsTheWork` |
| e3 | `ClaimDue`: → T (claimed), → Hd (policy declined), or stays N (parked and handed back at once, or none due, or no slot) | - | the turn or the held resident | 0 | `dispatcher.go:141-221` |
| e7 | stays N | none is raised | the poll | P after the due time | `TestPollClaimsDueTimer` (`node_test.go:778`) |
| e8 | as e1 | as e1 | as e1 | L + D | `TestAClockAdvancedWhoseNoticeIsLost` (lost notice: P) |
| N* (lease still this node's, no resident: a watchdog end, a failed release) and e1 | → G, and `ClaimAgent` re-claims the node's own live lease at once | starts a linger | the linger | L + D | memory `coordination.go:1453`; `TestAReleaseThatFailsAtHibernation` |
| N* and e3 | stays N*: `ClaimDue` skips a live lease, this node's too | - | the poll after the lease expires | up to T + P | `coordination.go:1420` |

### G, lingering toward a claim

| Event | Transition | A notice here | Responsible after | Bound | Ref |
|---|---|---|---|---|---|
| e1 | stays G | ignored. Before `claimOne`'s peek, the peek sees its message. After the peek, it is lost to this linger. | the linger; after the peek, the claimed turn's next ask, or the poll if the claim does not happen | L + D; or P | `dispatcher.go:51-54`, `:118` |
| linger ends, policy accepts, claim ok | → T (or W if a previous host is still here) | - | the turn | 0 | `dispatcher.go:126-136` |
| linger ends, policy declines | → N (no hold on this path) | - | the poll, which then holds it (Hd) | P | `dispatcher.go:123-125` |
| claim lost (another node holds a live lease) | → N | - | that node | its table | `dispatcher.go:131-134` |
| e16 (agent read, peek at the claim, claim) | → N | - | the poll | P | `TestANoticeWhoseAgentReadFails`, `TestAPeekThatFailsAtTheClaim`, `TestAClaimThatFailsOnANotice` |
| e13 | → Z | - | another node's poll, or this node after restart | P (another node) | `node.go:491-493` |

### W, waiting for the previous host

| Event | Transition | A notice here | Responsible after | Bound | Ref |
|---|---|---|---|---|---|
| previous host returns | renews once; kept → T; not kept → Lo, unregistered | buffered in `wake`; read when it first asks after its turn | the resident | the old call's return | `node.go:547-581`; `TestRehostWaitsForTheOldTurnToLeave` |
| e11, or the lapse: at a tick with less than T/3 + T/6 left of the lease it was claimed with, unrenewed (W20) | → Lo, unregistered without entering the behavior | dropped | the new holder, or the poll once the lease runs out | its table, or T + P | `node.go:552-559`; `TestARehostStillWaitingIsNotRenewed` |
| e13 | unregistered (no release) | dropped | another node, after T | T + P | `node.go:560-563` |

### T, resident in a turn

| Event | Transition | A notice here | Responsible after | Bound | Ref |
|---|---|---|---|---|---|
| e1 | stays T | buffered in `wake` (one slot); with redirect or interrupt also signals the turn. With `mergeMidTurn` the next step's drain takes the message if the policy admits it. | this turn's next step, or the resident's ask after a final end | the next step, or L after the turn ends | `dispatcher.go:39-49`, `turn.go:788-798`, `:1132-1162`; `TestMidTurnMerge` |
| e2 | stays T | lost; the message is still read | the drain before the next step, or `nextTurn` after a final end, which re-reads the inbox | as e1 | `turn.go:286-311` |
| e3 | stays T: `ClaimDue` skips the live lease; if the lease lapsed (renewals behind T, or a stalled turn no longer renewed) the poll re-claims it here: → Lo for this resident, and a new W or T | - | the re-hosted resident | 0 after the tick | `dispatcher.go:173-205`; `TestPollReclaimingALapsedResidentRehostsIt`, `TestPollRehostsStalledAgentAfterTTL` |
| e9 | → A | - | the resident | L | `turn.go:116-131` |
| e10 crash, stopped | → F, released → N | - | the poll (or a notice) | P | `turn.go:221-223`; `TestCrashEndsCrashAndReleasesEarly` |
| e10 shutdown | → F, released (after a detached commit of a finished step) | - | another node's poll | P | `turn.go:854-859`, `:1067-1077`; `TestShutdownEndsShutdownAndReleases` |
| e10 watchdog (retry policy) | → F, lease left to expire (renewal stopped at the abort) → N* | - | any poll once the lease expires; a notice on this node re-claims at once | T + P after the abort; L + D on a notice here | `turn.go:2011-2022`, `leases.go:123-125`; `TestStallLeaseExpiresAndAnotherNodeReclaims` |
| e10 watchdog (park policy) | a park is final: → A → O | - | as for a parked actor | - | `TestAParkAfterAStallHibernates` |
| e9, a crash parked at once under the retry policy: a `req.invalid` error that is not retryable (reason `invalid`), with `conflict.parked`, `internal.request_invalid` and a typed reply past its retries. No wider an exposure than before: the same crash parked after `maxRetries` runs, so it is not a new way for a caller to park an actor. On a resumed cut turn the park's step carries and consumes the unpark and is the cut turn's final step: the actor is parked with no turn left open | a park is final: → A → O, no crash marker | - | as for a parked actor | - | `turn.go` (`crashed`); `TestAnInvalidErrorParksOnTheFirstCrash`, `TestRequestInvalidParksOnTheFirstCrash`, `TestAResumedCutTurnThatCrashesInvalidParksAndClosesTheTurn`; the oracle's `idle=parked` |
| e9, a crash once the session's pool is spent, that would have been retried (`budget_exhausted`). No `turn_crashed` marker is written and the final step zeroes `FailedTurns`. On a resumed cut turn the batch is the unpark alone: consumed, and the crossing step is part of the finished turn | final, not a park: → A, the batch consumed, nothing re-run | - | the resident | L | `turn.go` (`budgetEnded`); `TestACrashingAgentStopsAtItsBudgetUnderFinish`, `TestABudgetEndWritesNoMarkerAndZeroesFailedTurns`, `TestAResumedCutTurnThatCrashesPastTheBudgetEndsTheTurn` |
| e10 lease_lost, stale | → F, nothing released | - | the newer epoch's holder | its table | `turn.go:1013-1021`; `TestEvictedTurnEndsLeaseLostWithoutReleaseOrFailure`, `TestStaleCommitEndsTurn` |
| e11 | → Lo; the turn is cancelled (`errLeaseLost`), commits nothing more, ends lease_lost | - | the newer holder | its table | `node.go:605-617`; `TestEvictCancelsRunningTurn`, `TestRenewReportingTheLeaseLostAbandonsTheTurn` |
| e12 | stays T while the lease is proven; at the first tick with less than T/3 + T/6 left → Lo, at least T/12 before the lease's end: the turn is cancelled (`errLeaseLost`), commits nothing, ends lease_lost, nothing released (W20) | buffered, dropped once lost | the poll (here or elsewhere) once the lease runs out in the store | T + P (W17) | `TestRenewErrorKeepsTheTurnRunning`, `TestFailingRenewalsGiveATurnUpAtTheMargin`, `TestARenewalThatHangsIsAFailedRenewal`, `TestARenewalAppliedWithItsReplyLostGivesTheResidentUp`, `TestTheMarginHoldsForALeaseProvenBetweenTwoTicks`, `TestALateTickDoesNotChangeTheFailuresSurvived`, `TestWakePathOrderings` (`renewals-lapse`, `renewal-fails`, the claims off the ticks) |
| e13 | the turn's step in flight commits detached, then as e10 shutdown | - | another node | P | `turn.go:1102-1111` |

### A, resident asking between turns

| Event | Transition | A notice here | Responsible after | Bound | Ref |
|---|---|---|---|---|---|
| e1 | stays A | buffered in `wake`. Before the peek in `nextTurn`, the peek sees the message. After it, the hold's select reads the buffered wake and asks again; unless the hold is zero, then see O | the resident; or the poll (W2) | L; or P after release | `turn.go:286-311`, `:180-187` |
| e7, e17 between `asked` and `idleFor`'s read | `idleFor` reports `missed`: `rewake`, then the hold's select asks again at once. If the hold is zero it hibernates instead (W3). | - | the resident; or the poll | L; or P after release | `join.go:78-83`, `turn.go:133-139`; `TestAMessageDueSinceThePolicyWasAskedIsReported` (on `idleFor` alone) |
| e2 for a message due at exactly `asked`, after the peek, hold H > 0 | not `missed` (the check is strictly after `asked`): → I with the full H | lost | the resident's hold timer, then the poll | the rest of H, then P: up to I + P (W18) | `join.go` (`idleFor`); `TestWakePathOrderings` |
| policy accepts, re-claim ok | → T at a new epoch, the lease never given up | - | the turn | 0 | `turn.go:330-344`; `TestIdleResidentWakesOnNotice` |
| policy declines, hold H > 0 | → I | - | the resident | see I | `turn.go:141-145` |
| policy declines, hold zero (parked; node full; batch deadline already passed) | → O → X | lost if it arrived after the peek | the poll | P after release | `turn.go:137-139`; `TestMaxResidentsBoundsClaims`, `TestMaxRetriesParkSaysNoRetriesLeft` (`park_test.go:108`) |
| e16 (reload, peek, re-claim) | with a positive hold, → I with a retry timer of P; with a hold of zero it hibernates (`idleFor` returns zero before a retry is armed): → O → X | buffered as e1 | the resident at its retry; with a hold of zero, the poll after the release | P | `turn.go:147-155`; `TestAResidentWhoseReloadFails`, `TestWakePathOrderings` |
| `idleFor`'s own reads fail (agent row, inbox) | → I with the full H: no cut, no `missed`, no retry | - | the resident at H | up to I + P (W6) | `join.go:58-61`, `:74-77`, `:88-91`; no test |
| e11 | if before the re-claim, `nextTurn` stands down under `claimMu` (shared; the poll's re-host holds it exclusively) → hold → `lostCh` → unregister | dropped | the new holder | its table | `turn.go:330-334` |
| e12 | as in I: lost at the first tick with less than T/3 + T/6 left (W20), then as e11; a re-claim that succeeds first moves proven | dropped once lost | the poll once the lease runs out | T + P (W17) | `leases.go` (`lapse`) |
| e13 | the in-place linger ends; the hold's select releases and unregisters | dropped | another node | P | `turn.go:159-162` |

### I and Hd, resident holding

The two behave the same; Hd differs in how it was entered and in its flag.

| Event | Transition | A notice here | Responsible after | Bound | Ref |
|---|---|---|---|---|---|
| e1 | → A (asks again; a declined ask pulls the hold in, never out) | wakes it | the resident | L | `turn.go:180-209`; `TestIdleResidentWakesOnNotice` |
| e2 | stays I: nothing reads the inbox; `ClaimDue` skips the live lease | lost | the resident's hold timer, then the poll | the rest of H, then P: up to I + P (W1) | `coordination.go:1420`; no test |
| e3 | stays I (lease live, renewed) | - | - | - | `leases.go:116-122`; `TestHeldResidentRenewsWithoutActivity` |
| e4 | → O → X → N | - | the poll | P after release (W4 when the hold was cut to a timer) | `turn.go:166-168`; `TestIdleHibernationReleasesLease`, `TestFutureWakeInInboxCutsIdleWindow`, `TestATimerRunsAsWhoSetIt`, `TestHeldTapBatchPassesOnTheTapsAge` |
| e1 buffered and e4 fired, both ready at the select | either branch: → A (asks again) or → O → X → N | read, or lost with the resident | the resident, or the poll | L, or P after release (W19) | `turn.go` (the hold's select); `TestWakePathOrderings` |
| e5 | → A without `idleFor` again: the old deadline stands | - | the resident | P | `turn.go:169-179`; `TestAResidentWhoseReloadFails` |
| e7 for a message in the inbox when the hold began | none: the hold was cut to it, so e4 follows at the same instant | - | the poll | P | `join.go:84-86` |
| e17 during the hold | none: no notice, no cut, the poll skips the lease | - | the hold timer, then the poll | the rest of H, then P: up to I + P (W5) | no test |
| e8 | as e1 (AdvanceClock notifies); its notice lost: as e2 | wakes it | the resident | L | `TestAClockAdvancedRunsATimerAtOnce` |
| e11 | → Lo → unregistered, nothing released | - | the new holder | its table | `turn.go:163-165` |
| e12 | stays I while the lease is proven; at the first tick with less than T/3 + T/6 left → Lo, and the hold's `lostCh` case unregisters it, nothing released (W20) | buffered, dropped once lost | the poll (this node re-hosts, another claims) once the lease runs out | T + P (W17) | `leases.go` (`lapse`); `TestAResidentBetweenTurnsIsGivenUpAtTheMargin`, `TestWakePathOrderings` |
| e13 | released, unregistered | - | another node | P | `turn.go:159-162` |
| e14 | as e1 | - | the resident | L | `node.go:438-447` |

### O, on its way out, and X, leaving

| Event | Transition | A notice here | Responsible after | Bound | Ref |
|---|---|---|---|---|---|
| e1 in O | continues to X → N | goes to `wake`, never read: lost with the resident | the poll | P after release (W2) | `dispatcher.go:39-49`, `turn.go:241-243`; `TestAnOperatorsUnparkTellsTheNode` avoids it (comment, `budget_test.go:78-93`) |
| e1 in X | continues to N; meanwhile a linger starts (not resident, not pending) and its `ClaimAgent` re-claims the node's own live lease, so the release that follows is stale and does nothing | starts a linger | the linger | L + D | `turn.go:234-243`, memory `coordination.go:1453`, `node.go:632`; no test (`TestRenewDoesNotLoseAReHostWaitingOnTheHibernatedHost` posts after the release) |
| release done | → N | - | the poll | P | `node.go:627-635` |
| e15 | → N*: the lease stays the node's for up to T | - | a notice here re-claims at once; otherwise the poll after T | L + D, or T + P (W12) | `TestAReleaseThatFailsAtHibernation` (notice case) |

### F, forgotten; Lo, lost; Z, no node

| State, event | Transition | A notice here | Responsible after | Bound | Ref |
|---|---|---|---|---|---|
| F released (crash, stopped, shutdown) | is N | as N | as N | P | as T, e10 |
| F released, an open turn that has failed before and is before its not-before (K-40, W24) | claimed by nothing: the linger's claim is refused; a due unpark or terminate claims at once | as N, ClaimDue passes it over | the poll once the clock passes the not-before | 5 s after the second crash for one failed turn, doubling to 60 s, then P | `domain.OpenTurnBackoff`; `TestWakePathOrderings` (`hold=forgotten/idle=crash-again`) |
| F unreleased (watchdog) | is N* | as N* | as N* | T + P, or L + D on a notice here | as T, e10 |
| not F: a crash its marker could not record (the store took the claim and refuses the actor's commits; nothing counts it, so the store's backoff never applies) | stays resident, lease kept and renewed, in A: waits `domain.OpenTurnBackoff` of the crashes in a row it could not record, then `nextTurn` | goes to `wake`, read by `nextTurn` at the wait's end | this resident at the wait's end | at once after the first, then 5 s doubling to 60 s; a lost lease or shutdown ends the wait (Lo, or released then N) | `turn.go` (`backOff`; `crashMarker` marks it, the next final turn clears the count); `TestACrashItsMarkerCouldNotRecordWaitsTheBackoffOnTheNode` |
| F after lease_lost or stale | is N, another epoch's lease | starts a linger whose claim is lost | the other holder | its table | `dispatcher.go:131-134` |
| Lo, any | the host unregisters it at its next check (`lostCh` in the hold, `errLeaseLost` in a turn, `claimMu`, shared, before a re-claim) | buffered, dropped | the new holder | its table | `node.go:605-617` |
| Z before `Ready` | - | notices raised before the watch opened are lost | the first poll, armed at `Run` | P after `Run` | `node.go:381-389`, `:415-416` |
| Z after shutdown | - | none received | other nodes | P | `node.go:361-364` |

## 5. The table of windows

Every cell where the answer is "nobody until the poll" or longer.

| # | Cell | Bound | By design? | Test |
|---|---|---|---|---|
| W1 | I or Hd, notice lost (e2; not for want of room in the watch since K-57, §10; its causes are the watch ended, a half-open listener (W13) and the faults): the resident never reads its inbox again, and the poll does not claim a leased actor | the rest of H, then P: up to I + P (5 min + 1 s at defaults; H shrinks as the node fills) | Not stated as such. `turn.go:147-151` and `docs/model.md` §2.3 "Residency" state it for a failed read, which retries at P; the lost-notice case is the plan's finding. | `TestWakePathOrderings` |
| W2 | O, a notice (e1) reaches a resident between its last inbox read and its unregister: a hold of zero (parked, node full, batch deadline passed), the hold timer chosen by the select, or a declined wake whose cut is zero | P after the release | Yes: `docs/flakes.md`, 2026-11-12 entry ("bounded by the poll interval, and by design today"); `budget_test.go:78-93` | `TestAnOperatorsUnparkTellsTheNode` orders around it; `TestWakePathOrderings` asserts the poll then claims |
| W3 | A, `missed` with a hold of zero: `rewake` is sent and the resident hibernates anyway | P after the release | Not stated | `TestWakePathOrderings` |
| W4 | I, the resident's own timer comes due: the hold ends at it and the resident hibernates rather than taking the turn | P after the due time | Yes: `join.go:44-47`; `docs/tasks.md` "An idle actor takes its due timer turn itself" (2026-11-09) | `TestFutureWakeInInboxCutsIdleWindow`, `TestATimerRunsAsWhoSetIt`, `TestWakePathOrderings` |
| W5 | I or Hd, a future-dated message from another actor arrives during the hold (e17), or before it in the gap the hold does not see: no notice, no cut, the lease is live | the rest of H after its due time, then P: up to I + P | Not stated | `TestWakePathOrderings` |
| W6 | A, `idleFor`'s own store reads fail: the full H, no cut to the own timers, no `missed`, no retry; a parked resident holds H instead of zero | up to I + P for an own timer or a missed message | Not stated | `TestWakePathOrderings` (`hold=asked/…/agent-read-fails`, `inbox-read-fails`; the parked resident at `idle=parked`) |
| W7 | G, the linger's policy declines, its claim fails, or a notice arrives after `claimOne`'s peek and the claim does not happen | P | Yes: `dispatcher.go:33-36` ("the poll tick is the durable fallback") | `TestAClaimThatFailsOnANotice`, `TestANoticeWhoseAgentReadFails`, `TestAPeekThatFailsAtTheClaim`, `TestWakePathOrderings` (`hold=lingering`: the claim's peek and the claim failing); the late-notice case: no test |
| W8 | N, notice lost | P | Yes: memory `coordination.go:2803-2804`, `runtime/notify_fault_test.go:10-13` | `TestLostNoticeTheNextPollFindsTheWork`, `TestAClockAdvancedWhoseNoticeIsLost`, `TestAPollThatFails`, `TestWakePathOrderings` |
| W9 | N, a future-dated message comes due for an actor no node holds | P | Yes: `dispatcher.go:139-140` ("the durable fallback for dropped notices and for timers") | `TestPollClaimsDueTimer`, `TestWakePathOrderings` |
| W10 | N, the node is full: the notice is dropped and the poll claims nothing (its limit is R − residents − pending) | until a slot frees on some node, then P. On one node no setting bounds it: a resident leaves at the end of its hold (up to I, holds computed before the node filled) or its turn (up to M). | Yes: `dispatcher.go:56-59` ("node full; notice deferred to poll") | `TestMaxResidentsBoundsClaims`, `TestFleetMaxResidentsBoundsClaims`, `TestWakePathOrderings` (`hold=full/idle=one-slot`) |
| W11 | T, e10 watchdog under the retry policy: the lease is not released | T + P after the abort; L + D if a notice reaches this node | Yes: `turn.go:44-45`, `docs/model.md` §2.3 "Residency" | `TestStallLeaseExpiresAndAnotherNodeReclaims`, `TestPollRehostsStalledAgentAfterTTL`; `TestWakePathOrderings` (`hold=forgotten/idle=watchdog`, the notice case among them; `idle=watchdog-parked`) |
| W12 | X, release fails | T + P without a notice; L + D with one | Yes: `turn.go:38-40` (a release is a latency optimisation) | `TestAReleaseThatFailsAtHibernation` (notice case); `TestWakePathOrderings` (`idle=release-fails`, held at leaving, unregistered and released) |
| W13 | the work watch ends (a Postgres listener whose connection drops, `store/postgres/coordination.go:939-948`). The node reopens it with a backoff (`runtime/watch.go`; node events `watch_lost`, `watch_restored`); while it is lost every notice is lost, so each poll tick has every resident read its inbox again (`wakeResidents`, cause `watch_lost`), and at its return the node polls and the residents read again at once (`watch_restored`). Until 2026-11-12 `dispatch` set the channel to nil and never opened another, so W1 applied to every message for an idle resident until the node restarted; pull request 59 fixed it. The evict watch is reopened the same way; while it is lost a stolen lease is found by the renewal within T/3 (`leases.go:94-97`). How long the node takes to know a listener is dead is §10's finding B: no health check of its own, so the kernel's TCP keepalive (about 150 s) when the peer is silent. | P, for a resident and for every other actor, while the watch is lost; at once at its return | Yes: `runtime/watch.go`, `dispatcher.go` (`dispatch`) | `TestLostWatchAnIdleResidentIsReachedWithinAPollInterval`, `TestLostWatchANonResidentIsFoundByThePoll`, `TestLostWatchAFailedReopenIsRetried`, `TestLostEvictWatchIsReopened`, `TestAWatchThatEndsLeavesThePoll`, `TestWakePathOrderings` |
| W14 | A or I, a failed store read while asking (e16) | P | Yes: `turn.go:147-151`, `docs/model.md` §2.3 "Residency" | `TestAResidentWhoseReloadFails`, `TestWakePathOrderings` (`hold=asking/…/agent-read-fails`, `inbox-read-fails`; `hold=hold/…/agent-read-fails`) |
| W15 | T, e10 crash or a cap's stop: released | P | Yes: `turn.go:41-44` | `TestCrashEndsCrashAndReleasesEarly`, `TestWakePathOrderings` (`hold=forgotten/idle=crash`, `idle=stopped`) |
| W16 | Z, notices raised before `Ready`; any node's shutdown | P after `Run`, or P on another node | Yes: `node.go:415-416`, `:361-364` | `TestShutdownEndsShutdownAndReleases`, `TestWakePathOrderings` (`hold=before_run`; `shutdown` in a turn and in the hold) |
| W17 | T, A, I or Hd, the lease runs out in the store unrenewed: renewals not run (`TestPollReclaimingALapsedResidentRehostsIt`), or failing (e12), when since 2026-11-12 the resident no longer holds once a tick finds less than T/3 + T/6 left (W20) and the message waits for the lease's end | T + P (re-hosted here or claimed elsewhere) | Yes: `dispatcher.go:173-177` | `TestPollReclaimingALapsedResidentRehostsIt`; `TestWakePathOrderings` (`renewals-lapse`, in a turn and in the hold: re-hosted here or claimed by another node) |
| W18 | A, after the policy declined and before `idleFor` reads the inbox, with a positive hold: a message whose due time equals the instant the policy was asked (`asked`) and whose notice was lost (e2) is not `missed`, and waits out the hold as in W1. The check is strict (`DeliverAt.After(asked)`, `join.go`) and must stay so: a message due at exactly that instant may be one the policy already saw and declined, and counting it as missed would ask again without end under a clock that does not move. | the rest of H, then P: up to I + P | Yes, with the lost notice as its cause: found by the explorer, 2026-11-12. In production it needs a post within the clock's resolution of that instant. | `TestWakePathOrderings` (`hold=asked/idle=positive/msg-dropped`) |
| W19 | I or Hd, a buffered wake and the hold's fired timer are both ready when the hold's select runs: it takes either. By the wake's branch the resident asks again and takes the message (L); by the timer's it hibernates and the poll claims it. The order is unspecified on purpose (Go's `select`), and nothing depends on it. | P after the release, usually sooner | Yes: `turn.go` (the hold's select); found by the explorer, 2026-11-12 | `TestWakePathOrderings` (41 orderings; those taken sooner are counted in its summary) |
| W20 | T, A, I or Hd, renewals failing (e12: errors, a call past its deadline of T/12, a reply lost after the store applied it): the node gives the resident up at the first tick that finds less than T/3 + T/6 of its lease left by its own clock, the verdict at least T/6 (5 s) and the cancel at least T/12 (2.5 s) before its end, usually a renewal interval (10 s) before, and so before another node may claim; the turn is cancelled and commits nothing, nothing is released, and the message waits as W17 says, since the lease still runs out in the store | T + P | Yes: the lapse (`leases.go`), owner's decision 2026-11-12 (§7) | `runtime/lease_lapse_test.go` (the eight consequences: a turn, one failure then a kept renewal, a hung renewal, a reply lost, the idle and held residents, a clock jump, a stalled turn, two nodes; and the margin for a lease proven between ticks, a late tick); `TestWakePathOrderings` (`renewals-lapse` in a turn and in the hold, `renewal-fails`, `idle=honours-cancel`, the claims 100 ms after a tick and past half an interval) |
| W24 | F, a crashed turn that has already failed once (`failed_turns` above 0) is claimed by nothing before its newest step's commit time plus 5 s doubling to 60 s (K-40: the first retry is at once; the rule lives in `ClaimDue` and `ClaimAgent` on every store, so a notice's linger, a resident's re-claim and the poll all meet it); a due unpark or terminate claims during the wait, as for a park | the not-before, then P | Yes: K-40, the coordinator's ruling 2026-11-17 | `TestWakePathOrderings` and `TestWakePathClosingOrderings` (`hold=forgotten/idle=crash-again`) |

The stress test (`runtime/stress_test.go`, `DropWorkNotices` at `:738`) drops notices at random and checks that at
quiescence nothing is left due. It moves the clock past every lease and timer before it checks, so it covers that
these windows end, never how long they are. The explorer (`TestWakePathOrderings`, `runtime/wakeexplore_test.go`)
now asserts each window's bound for the rows it reaches: it holds one resident at a named point of the path, delivers
a short sequence of events, and checks that each message is taken within the bound an oracle written from this table
(`runtime/wakeoracle_test.go`) gives for it. A reduced set of its orderings (325: depth 1 of every point,
configuration and event, depth 2 after a message, the parked table and depth 1 of the fault sets) runs over SQLite
and over Postgres under the `integration` tag (`TestWakePathOrderingsOnSQLite`, `TestWakePathOrderingsOnPostgres`,
`runtime/wakestores_integration_test.go`), with the same oracle and assertions, and every ordering lands in the row
it lands in on the memory store. A seeded walk (`TestStressTwoNodesWakePathWalk`, `runtime/wakewalk_test.go`) drives two
nodes and two actors through random holds, let-gos and events, the fault events among them, and checks safety on the
whole walk and, once everything is let go, that every message is taken by the end of the longest bound the table
gives (the rest of the hold and a poll, then the lease's TTL and a poll); the table cannot bound a free walk's
messages one by one. Where the walk's gated behaviour, which ignores its cancel, is still in a step that its node
gave up by the lapse when the other node's turn enters, the walk judges the overlap by the explorer's rule for the
residue (§2, W20) and counts it; any other double entry fails, and every lapse it meets is held to the rule's
bounds (judged with at least T/6 left, cancelled at least T/12 before the lease's end). The walk found the first
rule's gap for a claim made between two ticks (seeds 1448 and 3529 at depth 24, 100 ms of margin); pull request 75
corrected the rule (§7), and both seeds are now the residue.

None of the above makes an actor closing: no ordering of the first set has a terminate. §9 says what the promise is
for a closing actor and adds a set of orderings of its own, with its own pinned count, so the first set's proof is
untouched.

## 6. Acceptance check

Each of the plan's four cases read off the tables.

**(a) A message that came due between the policy's read and the idle window's computation.** Table A, rows e7/e17
"between `asked` and `idleFor`'s read". Before 2026-11-11 there was no `missed`: the message was future-dated to the
policy and already due to `idleFor`, so `nextTimer` (`join.go:110-118`, strictly after now) did not cut the hold at
it, no notice is ever raised for a future-dated message (§3.2 e7), and the poll skips the live lease (table I, e3).
The resident then sat in I for the whole H. Today `idleFor` takes `asked` and reports `missed` (`join.go:78-83`), and
`host` calls `rewake` (`turn.go:133-136`), so the hold's select asks again at once. The code agrees with the
description. Two qualifications the tables show: a hold of zero hibernates anyway (W3), and the test of the fix,
`TestAMessageDueSinceThePolicyWasAskedIsReported`, calls `idleFor` alone; the `rewake` in `host` has no test of its
own (the commit, `64deb29c`, names `TestPostgresParentAndChildOnTwoNodesNeverDeadlock` as where the miss showed,
but that test's cross messages are dated far in the future and never come due).

**(b) A notice that reaches a resident on its way to a hold of zero is dropped with it.** Table O, row "e1 in O", and
table A, row "policy declines, hold zero"; W2. The notice goes to `wake` (`dispatcher.go:45-48`), `host` hibernates
without reading it (`turn.go:137-139`), and the message waits for a poll after the release: at most P. The code
agrees, and is more precise in two ways. The window begins at the resident's last inbox read (the peek in `nextTurn`,
`turn.go:304`), not at the turn's end: a message inserted before that peek is taken in place. And it ends at the
unregister, not at the release: a notice in X starts a linger whose claim takes the node's own live lease (table O,
"e1 in X"). The same window opens whenever a resident hibernates (the hold timer picked by the select, a declined
wake cut to zero), not only for a hold of zero.

**(c) A notice the store drops for an idle resident waits out the idle window.** Table I/Hd, row e2; W1. Nothing in
the hold reads the inbox but a wake, the retry timer (only after a failed read) and the hold timer (`turn.go:157-211`),
and `ClaimDue` skips a live lease (memory `coordination.go:1420`). The code agrees. "Up to five minutes" is I at its
default; the bound is the rest of H plus P, H is I scaled down by the node's load and cut to the resident's own next
timer and batch deadline, so it is shorter when either is near. W5 and W13 are the same hold reached by other routes.

**(d) The unpark race.** A park is a final turn (table T, e9 → A). For a parked actor the policy declines everything
but a terminate or an unpark (`policy.go:97`), and `idleFor` returns zero (`join.go:62-64`), so A goes straight to
O. Read off table A and O: an unpark inserted before `nextTurn`'s peek is claimed in place (`ParkHolds` is false
with an unpark due, `domain/park.go:82-86`; `ClaimAgent` the same, memory `coordination.go:1388`); one inserted after
the peek and before the unregister is W2, and in the runtime's harness the poll's timer never fires, so it hangs; one
inserted after the unregister is taken by a linger. The test's comment (`budget_test.go:82-88`) says an unpark
"between the park's turn end and the hibernation would be lost"; the code narrows that to the part after the peek,
which is consistent with the flake's rate (6 of 240 under load, `docs/flakes.md`). Waiting on `hibernates`, as the
test now does, puts the insert in N, where the notice starts a linger. The code agrees with the description, with
that narrowing.

## 7. Closed finding: two nodes could run a turn of one actor at once

What it was. When a node's renewals failed for the lease's whole time while a turn was in its step, the lease
lapsed, and another node's poll claimed the actor at the next epoch and ran a turn while the first node's step was
still in the behaviour. The first node ended the turn `lease_lost` only when it heard the evict notice, and
committed nothing; the message was consumed once. A renewal that failed was logged and nothing else, so a node
never learned from its own clock that its lease had lapsed. The commit was fenced across nodes; the running of a
turn was not, so a tool call with an outside effect could run twice. Found by the explorer on 2026-11-12.

The fix (2026-11-12, the owner's decision: a node gives up a turn it can no longer prove it holds). Each resident
keeps `proven`, the `now` the node handed the last store call that gave or kept its lease (the claim that
registered it, a re-claim in `nextTurn`, a re-host's own renewal, a renewal that kept it); the stores write the
lease's end from that same `now`, so by the node's clock the lease ends at proven + T. After every renewal tick's
store call, whether it failed or not, and on a tick that renews nothing, every resident whose lease ends in less
than a renewal interval plus T/6 (T/3 + T/6, 15 s at the defaults) is lost as a renewal that did not keep it is:
its turn cancelled with `errLeaseLost`, its host told by `lostCh`, nothing released, and the node event
`lease_lost` with `cause: lapsed` (`runtime/leases.go`, `lapse`, `lapseMargin`). The renewal call runs under a
deadline of T/12 (2.5 s) on the node's timers (`renewCallDeadline`), so a renewal that hangs is a failed renewal,
and the cancel lands at least T/12 before the lease's end. At the defaults a resident proven on a tick is given
up at the second failed renewal in a row, at 20 s, ten seconds before another node may claim. W20 is its row.

The first rule, merged 2026-11-12 as pull request 73, gave a resident up at the last tick before its lease's end
(proven + T ≤ now + T/3). That is right only when proven falls on a tick; a claim or a re-claim falls anywhere
between two, so the margin it left was anywhere in (0, T/3]: a claim 100 ms after a tick was given up 100 ms
before its lease's end, and the cancel, which follows the renewal call, could land after it. The seeded two-node
walk found it the same day. It was corrected to the rule above: a tick gives a resident up iff it cannot afford
to wait for the next one, with the margin T/6 and the renewal's deadline cut from T/6 to T/12. Judging one tick
earlier (less than 2T/3 left) was not taken: a resident proven by a renewal sits on that line, and a tick reading
slightly late would give it up after one failed renewal.

The residue. A behaviour that does not honour its context, held in a call past the cancel, still overlaps the next
holder's turn until it returns; a recorded call's idempotency key is what protects an outside effect then. A
renewal the store applied whose reply was lost makes the node give up a lease the store kept (the safe side: the
actor waits for the lease to run out). The promise holds while the nodes' clocks differ by less than T/12 (2.5 s
at the defaults), and nothing checks that yet (§2).

The ordering that showed it, `hold=in_turn/idle=positive/renewals-lapse/poll-other-node`, is in the committed set
now (replay: `go test ./runtime/ -race -run '^TestWakePathOrderings$/^hold=in_turn$/^idle=positive$/^renewals-lapse$/^poll-other-node$'`).
The explorer's gate holds the first node's step in the behaviour whatever its context says, so the two turns
still meet there: the explorer asserts that the first turn was given up by the lapse at a verdict with at least T/6
left and cancelled at least T/12 before proven + T, and that the other node's turn entered at or after proven +
T, and counts the meeting as the residue (the
summary's `residue` line) rather than failing it; any other double entry fails. Its variant whose behaviour
honours its cancel, `idle=honours-cancel`, asserts strictly that the two never meet, as does
`TestTwoNodesNeverRunATurnOfOneActorAtOnceWhenRenewalsFail` in `runtime/lease_lapse_test.go`. The same three
orderings run with the claim 100 ms after a renewal tick and just past half an interval (`idle=claim-100ms-after-tick`,
`claim-past-half-interval` and their `-honours-cancel` variants), which the first rule fails.

## 8. What could not be determined by reading

1. Answered 2026-11-12 (pull request 59): a work watch that ends is reopened, and so is the evict watch (W13). The
   question was whether a node was meant to run on the poll alone until it restarted, since nothing in `dispatch`
   opened a new watch; it was not.
2. Is W5 reached in practice? `domain.SendMessage` dates any send by its `At`, to any actor, and the SDK's
   `SendOptions` (`at`, `in`) reach it; I did not find which shipped apps send a delayed message to another actor
   that is likely to be resident.
3. Do the SQLite and Postgres stores raise a notice on every path the memory store does? Answered in part
   2026-11-12 by the explorer's reduced set on both stores (§5): on the paths it reaches, each event's work notices
   show the node the notice events they show on the memory store (none where it raises none), a lost notice is one
   the store did raise, and every message of the 325 orderings is taken by its row's bound, none sooner but where
   W19's select may take either branch. Those paths are a due message's insert (a post, an operator's unpark), a future-dated one's (no notice),
   the session's creation before `Run`, a step's commit with no sends, the claims, renewals and releases, a crash's
   and a cap's stop's end, and another node's claim. Evict notices are not compared one by one. Answered in part
   2026-11-15 for a terminate (§9): `TerminateSubtree` raises one work notice on SQLite and on Postgres, as on the
   memory store, and a post to a closing actor raises none. Still open: the memory
   store's other notice sites, which no ordering reaches: a step's sends and spawns, a binding's deliveries,
   `AdvanceClock`, a fork, an import, a root instance, and the status changes that notify a parent or a
   sender. (Postgres's notices arrive later, on the listener's own connection; the explorer waits for them, so
   that difference is delivery, not what is raised.)
4. How long can a due actor wait behind others when `ClaimDue`'s limit (R − residents − pending) is smaller than what
   is due? The order is fixed (`domain.ClaimDueOrder`: unfinished first, then oldest due message), but the wait
   depends on the fleet's load and was not bounded here.
5. A message's `DeliverAt` is stamped by the clock of the node that wrote it (`domain/step.go:396-399`), and a
   resident compares it with its own clock. How skew between nodes moves the cuts and `missed` (a message due to
   one node and future-dated to another) was not worked out.
6. Is the promise meant to include the linger? L (a definition's `debounce`) and D (up to 5 ms × residents, applied
   to every notice with no hint, which includes every post, `dispatcher.go:97`) come before every notice's claim and
   are not bounded by P.
7. `claimAfterLinger` deletes `pending[id]` in a defer that runs after `register` has already deleted it
   (`dispatcher.go:74-78`, `node.go:517`). If the new resident hibernates and a second notice starts a second linger
   before that defer runs, the defer removes the second linger's entry, and a third notice could start a third.
   `claimMu` and the resident check in `claimOne` keep this from claiming twice; whether it can do more than waste a
   claim attempt was not determined. Answered 2026-11-16 (K-56), closed: a linger deletes only its own entry, and a linger that was overtaken claims
   nothing. With the lock shared, the entry alone would no longer keep two `claimOne` calls for one actor apart, so a
   linger's entry is a token (`Node.lingerSeq`): `claimAfterLinger` removes the entry only if it is still its own,
   and `claimOne` claims only while the entry is its own and the actor is not resident (`Node.admit`, under `n.mu`).
8. `TestPostgresParentAndChildOnTwoNodesNeverDeadlock` is said (commit `64deb29c`) to have shown the turn waiting a
   poll tick before the second form of the `missed` fix. Its messages are future-dated far ahead, so which message
   came due in the gap there could not be read from the test.

## 9. The closing actor

Added 2026-11-15 (task ST-12). The first set of orderings never made an actor closing, so its table was silent about
the status where the 5 November defect (a message accepted for an actor already closed, never consumed) and its
follow-up (a closing actor) lived, and where an old flake of the two-node stress test showed a closing actor with due
work under a live lease. This section reads the model and the code for what a terminate does to the wake path, writes
the promise for a closing actor in the form of §2 to §5, and gives the explorer's added set that holds the code to it.
The code was read at `4d56a530`; where it and this section disagree, the code wins. It changes no behaviour.

### 9.1 What a terminate is

`TerminateSubtree` (the use cases, the sweeper, a session's end and an `end_session` step all come to it, or to
`terminateBy` for the commit's own) moves a live actor (`initializing`, `running` or `parked`) to `closing` in one
write that inserts one `terminate` message due at once and raises one work notice, hinted at the lease holder
(memory `coordination.go` `transitionAt`; `domain.AgentStatus.Live`). An actor already `closing` or `closed` is left as
it is: no second terminate. The wake path then sees it as a message that is due at once, with three differences:

1. The policy always accepts it (`domain.AlwaysWakes`), and for a parked actor nothing is held back, since the actor is
   no longer parked: its status is `closing` (`domain.ParkHolds`, `idleFor`). The clause of `ParkHolds` that lets a due
   terminate through is therefore not reached by this path (§9.6, Q3).
2. A running turn never takes it (`drain` stops before the first terminate, `beforeTerminate`): the turn ends as it
   would have, and the claim the terminate brings runs the close.
3. A post after it is refused in the insert, not stored: `conflict.agent_closed`, with detail `closing` while the actor is
   closing (`domain.ErrAgentClosing`, P6), the code alone once it is closed. Nothing lands after the terminate, so the
   close consumes nothing unread by surprise.

The close is the claim whose batch holds the terminate: the behavior is handed it with every message due, and its step
moves the actor to `closed` (the loop lets a terminate go, and the host's step closes). That commit consumes the
batch, clears the lease (`LeaseHolder` empty, no expiry), marks every message still unprocessed in the inbox (a delayed
one not yet due among them) processed, bounces the ones other actors sent (`docs/model.md` §2.2, "the bounce"), and
closes the session with its last actor. A closed actor is never claimed (`Agent.Claimable`; the insert refuses it).

### 9.2 The promise for a closing actor

> A terminate for an actor that is not closed or closing makes it closing, and the close's turn takes the terminate
> within the bound a message due at once has in the same state (§4), on some node of the fleet, whatever notices were
> lost and whatever the resident was doing. The close commits once: the actor is then `closed` with no lease, every
> message of its inbox is consumed or marked processed, and its session closes with its last actor. A post after the
> terminate is refused in the insert. No turn of the actor runs after the close's, and no resident holds it once the
> close's commit has returned.

Events added to §3.2:

| Id | Event | What carries it |
|---|---|---|
| e18 | A terminate is delivered: the actor is `closing`, a `terminate` message is due, a work notice is raised | `TerminateSubtree`, `transitionAt` |
| e19 | The terminate's notice is lost (as e2) | `DropWorkNotices`, the watch ended |
| e20 | A post to the actor after e18 | `InsertMessage` refuses it: no message, no notice, no position |
| e21 | The close commits: a step with status `closed` | `CommitStep`; `Agent.ClosedAt` |

State added to §3.1:

| Id | State | What embodies it |
|---|---|---|
| Cl | Closed, and a resident still holds it: only where this node did not commit the close and no evict told it: a kill evicts, and every other close runs through an actor's own turn, so what is left is the renewal's fallback. The store has no lease for it, so the host's next renewal does not keep it; the renewal finds the agent closed and the host stands down quietly (no `lease_lost` event). A close this node's own step commits leaves no Cl: its host stands down when the turn ends (C11). | `leases.go` (`renew`, `agentClosed`), `turn.go` (`host`, `commit`) |

A closing actor in any other state of §3.1 is in that state: the node's view of it differs from a running one's only in
the policy (always accepted), in what a running turn may merge, in Cl, and in that a parked one is no longer held at zero.

### 9.3 The closing rows

The rows of the same form as §4. "A terminate" is e18 with its notice delivered, "a lost terminate" e19. For every state
not listed here the terminate lands in the row of §4 a message (e1, e2) lands in, with the bound the oracle gives it
(`wpTranslate` reads a terminate as a `msg`, a lost one as a `msg-dropped`; for a parked actor as the unpark, whose
rows a terminate shares, but for A at asked).

| # | Where | Event | Transition | Bound | Ref |
|---|---|---|---|---|---|
| C1 | N (no resident, no lease or this node's) | a terminate | → G → T: the linger claims, the batch holds the terminate and what is due, the close commits and its host stands down (C11) | L + D | `hold=none/idle=positive/terminate` |
| C1 | N | a lost terminate | stays N: the poll claims it | P | `hold=none/idle=positive/terminate-dropped` |
| C2 | G, lingering | a terminate or a lost one | the linger's claim peeks again and sees it | 0 | `hold=lingering/…` |
| C3 | T, in a turn (one step or more) | a terminate | the notice is buffered in `wake`; the turn's drain never takes it, but takes what came before it; the turn ends final; the resident asks, the policy accepts, the close claims in place | L after the turn's end | `hold=in_turn/idle=two-step/…`, `hold=in_turn/idle=positive/terminate` |
| C3 | T | a lost terminate | the resident's ask after the final end re-reads the inbox (as T/e2) | as above | same |
| C4 | A, I, Hd | a terminate | as e1: the wake makes the resident ask again; the policy accepts; the close claims in place, the lease never given up | L | `hold=hold/…`, `hold=asking/…` |
| C4 | I, Hd, A after the peek | a lost terminate | nothing reads the inbox until the hold ends (W1) | rest of H, then P | `hold=hold/idle=positive/terminate-dropped` |
| C4 | A at asked, the actor was **parked** | a terminate | the actor is closing now, so `idleFor` holds it the full H, not zero (`ParkHolds` is false): the buffered wake is read and the close claims in place | L | `hold=asked/idle=parked/terminate` |
| C4 | A at asked, the actor was parked | a lost terminate | the full H, then the hold's end and the poll (W21): where the lost unpark of §4 (W8) waits P | rest of H, then P | `hold=asked/idle=parked/terminate-dropped` |
| C5 | O, on its way out | a terminate | goes to `wake`, never read, as e1 in O (W2) | P after the release | `hold=leaving/…` |
| C5 | X, leaving | a terminate | a linger starts and re-claims the node's own live lease; the close runs on it | L + D | `hold=unregistered/…` |
| C6 | N* (a failed release, a watchdog end) | a terminate | a linger re-claims the live lease at once | L + D | `idle=release-fails`, `idle=watchdog` |
| C6 | N* | a lost terminate | the poll after the lease runs out (W11, W12) | T + P | same |
| C6 | F after a crash, a cap's stop, parked | a terminate | as N; the claim of an unfinished turn after a crash is the terminate's close as well | L + D, or P | `idle=crash`, `idle=stopped` |
| C7 | the node is full (W10) | a terminate | the notice is deferred to the poll; once a slot frees, the poll claims it (a full node holds no resident idle, so a close's host leaves at once there as it does everywhere since C11) | until a slot frees, then P | `idle=one-slot` |
| C8 | Lo, the lease lapsed (W20) | a terminate | buffered, dropped with the resident; the poll once the lease ran out claims it here (a new W) or on another node, where the close runs; the lost turn, if a behavior ignores its cancel, is the residue of §2 | T + P | `renewals-lapse/terminate/poll-other-node` |
| C8 | Z, the node shut down; before Run | a terminate | another node's poll; the first poll after Run | P | `shutdown/terminate`, `hold=before_run/…` |
| C9 | any, the work watch lost | a terminate | as a message (W13): the poll asks the residents again | P | `watch-lost/terminate` |
| C10 | any | a post (e20) after e18 | refused in the insert: `conflict.agent_closed`, detail `closing` until the close commits, then the code alone; nothing stored | 0 | `…/terminate/post-refused` |
| C11 | the close's commit returns (e21), on this node's own step | the turn ends final and `host` sees `Out.Status` closed on the committed step (`commit`, beside `streamBound` and `sessionMayHaveClosed`, whose pump and close notice have run by then) | the resident leaves the table as any does (`unregister`: the `unregistered` hook, the reflection's counts, the slot), at once; no release (the commit cleared the lease), no `lease_lost`, no `leaving` | 0 | `closing:` checks of `TestWakePathClosingOrderings`, `TestTheCloseStandsItsResidentDownAtOnce` |
| C13 | a child, any state of the first set (§4's points and holds), its parent held by another node | the parent's close: `TerminateSubtree` of the parent, or the parent's own step to `closing` (K-5, `endSubtree`), each its notices delivered or lost | the child rides its own terminate's row (C1 to C4): one write moves the subtree to `closing` top-down, each actor a `terminate` message and a notice hinted at its own lease holder; the child closes on this node, and its session stays open until the parent closes | the row the child's own terminate has | `TestWakePathClosingParentOrderings` (`child/…/parent-terminate`, `…/parent-closes`) |
| C12 | an actor closed by a hand other than this node's step (a kill, whose evict normally comes first) while this node holds it idle (Cl) | any event | nothing is due and nothing wakes it; the renewal finds the agent closed and the host stands down quietly | T/3; with the renewals failing, the lapse's verdict (under T) | `TestARenewalStillFindsAnActorClosedByAnotherHand` (a kill) |

What the explorer asserts of every ordering that has a terminate, beside §5's bounds: the terminate is taken by its
row's bound; the actor is `closed`; `LeaseHolder` is empty and the expiry gone; no message of its inbox is left
pending; its session is closed; the behavior was handed the terminate at least once, only in turns that saw the actor
`closing`, the last turn of the actor is a close's, and the terminate is consumed exactly once, handed again only at a
later epoch after a turn that committed nothing consuming it (§2: a close's turn the node gave up commits nothing, so
the behavior may be handed the terminate a second time); no resident holds it once the close's commit has returned; and a poll, another node's poll and the lease's TTL start no turn and no linger.

### 9.4 Windows added

| # | Cell | Bound | By design? | Test |
|---|---|---|---|---|
| W21 | A at asked, a parked actor, a terminate whose notice is lost: the actor became closing, so its hold is the full H, not the zero a parked actor has | up to I + P (the lost unpark of a parked actor waits P) | Not stated; a consequence of W1 and of `idleFor`'s parked check | `TestWakePathClosingOrderings` (`hold=asked/idle=parked/terminate-dropped`) |
| W22 | Cl: a resident holds an actor closed by another hand (not this node's step) in `idle_hold` until the renewal that finds the agent closed, which is quiet; it occupies a slot (R) meanwhile. A close this node's own step commits no longer has the window (C11; until 2026-11-15 it had it, 379 of the 680 closing orderings) | T/3 (10 s); with the renewals failing, the lapse's verdict (under T) | Yes: the renewal is the node's only way to learn it (C12) | `TestARenewalStillFindsAnActorClosedByAnotherHand` |
| W23 | I or Hd, a lost terminate: W1 as for any message. The state the stress test's old flake showed, "a closing actor with due work under a live lease", is this window, and is inside its bound | rest of H, then P | Yes, as W1 | `TestWakePathClosingOrderings` (`hold=hold/idle=positive/terminate-dropped`) |

### 9.5 Acceptance check

The closing set (`runtime/wakeclosing_test.go`, `TestWakePathClosingOrderings`) is 680 orderings (`wpClosingCount`):
the first set's 11 points and hold configurations, each a terminate alone and lost (2), crossed at depth 2 with six
events after it (a refused post, a poll, an own timer, another node's poll, the watch lost and restored) and eight
before it, and at depth 3 with four before and three after; the parked actor (the park policies, a cap's stop); the
faults of §5 that meet it (a failed release, the watchdog, the crash, the full node, the lapse, the shutdown, before
Run, the linger); and a turn of two steps, whose drain meets the terminate. `TestWakePathClosingOrderingsOnSQLite` and
`…OnPostgres` (the integration tag) run 103 of them each (`wpClosingStoreCount`, cut by what the stores can differ in:
the 54 orderings of one event, every closing event in every state, and of two only a terminate then a refused post
and a lost terminate then a poll, 49; the 577 left out only reorder node-side events the memory set runs whole, and
the full depth is not run on the SQL stores, the explorer reading no variable that asks for one; about 8 s on SQLite
and 10 s on Postgres alone, 13 s more in the package's integration run): every ordering lands in the row it lands in on the memory store, a lost
terminate is one notice the store raised, and a refused post raises none. **The closing parent's set** (`TestWakePathClosingParentOrderings`, 88 orderings, `wpChildCount`, added
2026-11-23): the actor under test is a child whose parent another node holds (`forestOpts.child`), at each of the
first set's 11 points and holds, and the parent's close reaches it, by `TerminateSubtree` of the parent or by the
parent's own step to `closing` (K-5), each with its notices delivered or lost (`DropWorkNotices` over the one write),
alone, then a refused post, and a lost one then a poll. The oracle reads each as the child's own terminate
(`wpAsTerminate`), and every one lands in that row. To the closing checks it adds the parent: still `closing` (another
node's) when the child has closed, the session open while it lives, and closed with it once that node's step closes
it. Held by two mutants of the memory store, each failing 44 orderings: an own close that does not end its
descendants, and a child's terminate that raises no notice. The whole set runs on SQLite and on Postgres too
(`TestWakePathClosingParentOrderingsOnSQLite`, `…OnPostgres`, the integration tag; all 88 green on both,
2026-11-23), where the subtree's close is one store write: a lost variant loses the child's notice there, and the
store must have raised exactly one for it.

A second seeded walk
(`TestStressTwoNodesWakePathClosingWalk`, 24 seeds by default, `ARBOR_STRESS_SEEDS` more) is the first walk with a
terminate among its steps and its own seeds (the first walk's draw nothing different), with the node's shutdown among its steps (Q4):
posts to a terminated actor are checked as refused, and every terminated actor is held to the list above at the end.
Run for 6000 seeds at depths 26 and 34 it found nothing; at depth 18 it showed one close turn handed the terminate twice
(a first turn given up by the lapse commits nothing), which §2's handing rule allows, and the check was corrected to it.
It found no ordering that breaks §9.2 and no finding.

What the explorer cannot reach, by its construction: its behavior is one step (or two in `idle=two-step`) and closes when
its batch holds a terminate; a terminate handed to a turn mid-way through a call, a held call's answer to a closing
actor, a parent this node holds closing with children it holds too (the closing parent's set has the parent on another
node), `TerminateSession` and the sweeper's terminate
(the same store write, a different caller), and `KillSubtree` (epoch bump, closed at once, an evict notice) are not
delivered.

### 9.6 Questions the model leaves open

Q1. Answered 2026-11-15 (branch `close-stands-down`): the host stands down when a step it committed moves the actor to closed (C11). It was a resident held idle until a renewal found the actor closed. A close whose commit applied with its reply lost ends its turn as a crash (the turn is forgotten, not final), so it never reached the hold; the renewal's discovery remains for the closes this node did not commit (C12).

Q2. Answered 2026-11-15: a lost terminate notice for an idle resident waits for the hold's end like any message, and that bound is W1's by design (W23 stays "Yes, as W1"). The resident cannot know the actor went closing except by the notice that was lost; nothing is harmed while it waits, since posts are refused from the terminate on; cutting the hold would need the renewal to carry the actor's status back to the node, a store change.

Q3. `domain.ParkHolds` lets a due terminate claim a parked actor, but a terminate to a parked actor makes it closing in
the same write, so the clause is never what claims it: with it removed no closing ordering fails. Is a due terminate for
a still-parked actor reachable (a terminate that reaches `terminateBy` is a commit's send to a parked target, which also
sets closing)? If not, the clause is dead and the policy's matching comment says more than the code needs.

Q4. Answered 2026-11-15: a shutdown's cancel is judged by the rule the lapse's is (§2, `wpResidue`): the overlap is accepted only when the shutdown cancelled the old turn's context before the other turn entered, the old turn committed nothing, and the entering turn is of a later epoch. `TestAShutdownTurnHeldInTheBehaviorOverlapsTheNextHoldersAsTheResidue` pins the ordering: the old epoch's commit is refused (the turn ends stale), the behavior was told to stop before the other node's turn entered, and the other node's turn commits. The closing walk draws the shutdown step again (3,000 seeds at depths 10 and 26: no failure).

## 10. The work watch's set (K-57, 2026-11-16)

A run on a runner dropped 72, then 251, of 4,200 work notices on one node at 200 sessions: every store gave the
work watch a channel of 256 and dropped a notice that found it full, silently, and a dropped notice for an idle
resident is W1 (up to the idle hold, five minutes by default). Since K-57 a store's work watch is a
`domain.NoticeMailbox`: a set of the notices put and not yet handed to the watcher, keyed by actor and node hint,
that is never full.

- `Put` never blocks and never drops. A notice for a key already waiting is merged into it and counted
  (`WorkNotice.Merged` on the one handed over, the mailbox's `Counts`). What waits is bounded by the distinct
  (actor, hint) pairs raised, never by a constant. Arrival order is kept for what is handed over. A merge is safe
  because a notice says only that an actor has something claimable, and the resident's wake is one slot anyway.
- A notice put after the one for its key was handed over is a new notice, never merged into it: message M1
  committed, its notice handed, the resident reads its inbox, M2 committed: M2's notice arrives (the contract case
  `ANoticeRaisedAfterOneWasHandedIsNotMergedIntoIt`, the order forced; the mailbox's own test).
- The channel the store returns (`<-chan WorkNotice`, unchanged) is the mailbox's conduit, 256 deep for speed: a
  notice raised with room in it reaches the watcher in the call that raised it. The mailbox has one goroutine, the
  pump, because a receive from a channel cannot make room by itself; it is the watch's, started by the store's
  `WatchWork`, and ends with the watch's context, with the mailbox's `Close` (the memory store's `DropWatches`, the
  SQLite store's `Close`, the Postgres listener's end), and the channel closes with it. The memory store keeps
  `DropWorkNotices`, `DropWatches` and `FailNext("WatchWork")` as faults armed on purpose.
- What bounds the set behind the channel, now that 256 is no bound: a key waits only between its first put and its
  handover, so at any instant the set holds at most one notice for each (actor, hint) pair raised since that pair
  was last handed over, that is, the actors with something newly raised for them times the hints raised for each
  (none, or the node of the commit that sent it, or the lease holder: `NodeHint` in the stores' `notifyWork`
  calls), at most the live actors times one plus the nodes of the fleet. `Merged` is counted once, on the notice
  that is handed over for its key: a merge increments the count of the waiting entry
  (`NoticeMailbox.Put`, the `w.Merged++` branch), the pump copies that entry out as it pops it, and a notice
  taken by the fast path (room in the conduit, nothing waiting) carries zero; so a reader never sees a count on
  a notice the mailbox still holds, and after the handover a put for the key is a new notice.
- Where the numbers are read. sent: the store raised it (the contract cases count their own raises; the load run
  reads the server's NOTIFY count on a LISTEN connection of the harness's own). taken: the dispatcher took it off
  the channel (`arbor.runtime.notices`, every outcome but `merged`). merged: the mailbox's count, carried on the
  notice that was handed over and added by the dispatcher to the same counter as outcome `merged`
  (`Metrics.NoticesMerged`). sent = taken + merged. No method was added to `domain.Claims` for it.
- The explorer (`TestWakePathOrderings`) does not model the watch's buffer; it models a lost notice as the
  fault `msg-dropped` (`DropWorkNotices`), which still exists, so its table is unchanged; only the rows that named
  the buffer as a cause changed.

The evict watch is unchanged: its buffer is 256 and it drops past it. Its bound is the lease renewal's interval,
`LeaseTTL/3`, 10 s at the defaults (`LeaseTTL` 30 s, `runtime/node.go`): a stale holder whose evict was lost finds
that its lease is not kept at its next renewal. A late evict is safe because of the epoch fence: the commit of a
turn by a holder of an older epoch is refused (`conflict.stale_epoch`), so the cost of a lost evict is a turn that
runs a renewal interval longer before it ends, never a second committed turn.

Two things read, not cured here:

A. After the Postgres listener's connection drops and the watch is restored, is every resident woken once after
the new LISTEN is in place? Yes. `listen` (`store/postgres/coordination.go`) subscribes before it returns, and
`dispatch` (`runtime/dispatcher.go`, the `w.retry` case) calls `w.reopen`, and only when it has succeeded `n.poll`
and `n.wakeResidents(WakeCauseWatchRestored)`; so a notice raised between the last poll tick while down and the new
LISTEN is found by that wake (residents re-read their inbox) or by the poll (everyone else). The first reopen
attempt is one poll interval (1 s) after the loss is seen, then doubling to 30 s while the database refuses.

B. How long can the listener's connection be dead before the node knows? There is no health check or application
ping on it: `listen` blocks in `conn.WaitForNotification(ctx)`, on a connection made by `pgx.ConnectConfig` from
the pool's config, whose dialer is `net.Dialer{}` (pgconn `makeDefaultDialer`) and so takes Go's default TCP
keepalive: idle 15 s, interval 15 s, 9 probes (`net/dial.go`, Go 1.27), about 150 s from the last answer to the
close of a connection whose peer went silent without a FIN or RST (a half-open connection: a dropped NAT entry, a
failed-over proxy). A connection the server closes or resets is seen at once. For those 150 s every notice is lost
and the node does not know (no `watch_lost`), so an idle resident's message waits as W1 says; at the end the watch
closes, the node reopens it (A) and wakes the residents. Not cured here.
