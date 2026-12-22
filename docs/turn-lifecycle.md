# The turn lifecycle, as state machines

Five machines, one per layer, drawn from `runtime/turn.go`, `runtime/policy.go`,
`runtime/join.go`, `runtime/leases.go`, `domain/park.go`, `domain/meter.go` and
`loop/pipeline.go`. `docs/model.md` §2.3, §2.4, §2.7, §2.9, §2.13 and §3.1 are the prose;
this page is the picture. Every block parses with Mermaid.

## 1. The actor row (durable, in the coordination store)

```mermaid
stateDiagram-v2
    [*] --> initializing: a root row at session creation, or a child row at a spawn, with a boot message
    [*] --> closing: a child row at a spawn by a closing actor, its boot then its terminate due
    initializing --> running: the boot step commits
    initializing --> parked: a park, or a stop cap, before the first turn ends
    initializing --> closing: a terminate message or a terminate cascade
    running --> running: turns, crashes resumed, retry wakes
    running --> parked: a park commits, or a commit reaches a stop cap
    parked --> running: an unpark commits, in a turn of its own or with the first commit of the cut turn it resumes
    running --> closing: a terminate message or a terminate cascade
    parked --> closing: a terminate message
    closing --> closing: a start, an unpark or a park a terminate overtook commits, the status dropped
    closing --> closed: the closing receive commits closed
    closed --> [*]: the row stays until its closed session is deleted
```

`parked` is a status set by a park's final step in the same commit as its `park`
fact, or by the commit that reaches a `stop` cap (`domain.HoldSends`), which need not
be final: it is the cut, and the turn stays unfinished. A parked actor is claimable by
nothing but a terminate or an unpark (`ClaimAgent` and `ClaimDue` alike; its
unfinished turn is not work), and a post to it is refused with `conflict.parked`. A provider failure within the retry wakes is not a
park: the actor stays `running` with a self-addressed retry wake pending. A crash
under `onCrash: retry` is not a status either: the next claim resumes the turn and the
store counts the resumed claim in `failed_turns` (not for a parked actor: a stop's cut
is no crash). The transitions are
`domain.ValidAgentTransition`. A terminate is the actor's last message: a running turn
never merges it (nor what came after it), so the turn ends as it would have and the
terminate's own claim, which finds the actor `closing`, closes it; a status that turn
commits after the terminate (a start, an unpark, a park) is dropped
(`domain.TerminateOvertakes`), and a child it spawns is born `closing`. The store
closes the session with its last live actor;
a closed session and every actor row it owns stay until an operator deletes it
(`DELETE /v1/admin/sessions/{id}`) or the app's `retention.closed_sessions` lets the
sweeper delete it (`docs/model.md` §2.13). An open session cannot be deleted.

## 2. Residency (one node, one actor, volatile)

```mermaid
stateDiagram-v2
    [*] --> unhosted
    unhosted --> held: ClaimAgent at a new epoch with a lease, the wake policy declines the due batch
    unhosted --> turn: ClaimAgent at a new epoch with a lease, the wake policy accepts the due batch
    held --> turn: a wake arrives and the policy accepts, re-claim at the next epoch
    turn --> turn: the final step committed and another batch is due, re-claim at the next epoch
    turn --> idle: the final step committed and nothing is due
    idle --> turn: a wake arrives and the policy accepts, re-claim at the next epoch
    idle --> unhosted: the idle window ends, hibernate and release the lease
    turn --> unhosted: the turn ended without its final step, forget the resident
    held --> unhosted: the lease is lost or the node stops
    idle --> unhosted: the lease is lost or the node stops
    turn --> unhosted: the lease is lost
```

The host loop is `runtime/turn.go` (`host`). The reflection reports a resident as
`turn`, `held` (claimed, the policy declined, never ran) or `idle` (after a final
turn, inside the idle window). The idle window is `runtime.idle_hibernate` scaled by
load, cut to the next timer in the inbox and the batch deadline; a parked resident
hibernates at once. The lease is renewed every third of its TTL for a held or idle
resident, and for a running turn only while it has shown activity within
`runtime.stall_timeout`; after a watchdog abort it is never renewed. Hibernation,
shutdown, a crash and a cap's stop release the lease; a lost lease, a stale commit and
a watchdog abort leave it to expire.

## 3. One turn (claim to final commit)

```mermaid
stateDiagram-v2
    [*] --> claimed: a Claim carries the due batch, the epoch, and the unfinished turn, every step since the last final one
    claimed --> parked: the resumed turn counts as a failure and failed_turns reached max_retries
    claimed --> receive: Receive is called with the activation
    receive --> step: the behavior returns its Turn
    step --> checkpoint: the behavior commits a recorded call, state or an effect before the turn ends
    checkpoint --> step: committed, the next checkpoint or step
    checkpoint --> cap_stop: the commit reached a stop cap
    step --> commit: Step returns what this step commits
    commit --> step: committed and not done, the next step with the merged messages
    commit --> final: committed with done
    commit --> cap_stop: the commit reached a stop cap
    cap_stop --> stopped: the crossing commit is the cut, nothing more is written, the node lets go
    step --> forced_final: the step count passed wake.maxSteps
    forced_final --> final: an empty final step with cap_reached for the steps counter
    checkpoint --> store_retry: a deadlock or serialization failure
    commit --> store_retry: a deadlock or serialization failure
    store_retry --> checkpoint: the store retries with jitter, up to five times
    checkpoint --> crash: a store error surfaced, nothing of the step written
    commit --> crash: a store error surfaced, nothing of the step written
    commit --> stale: the epoch fence refused the commit, another node owns a newer epoch
    receive --> crash: Receive failed or panicked, a marker step records turn_crashed
    step --> crash: the behavior failed or panicked, or a tool panicked, a marker step records turn_crashed
    step --> watchdog: no activity within the stall timeout, or past max_turn_duration
    step --> lease_lost: evicted or not renewed, nothing written
    step --> shutdown: the node stopped between steps, a marker step records it
    step --> parked: the behavior parks, its final step carries the park fact
    final --> [*]
    stopped --> [*]: the turn stays unfinished until the claim an unpark brings resumes it
    parked --> [*]
```

The step is the only unit: every commit carries what its step caused, and nothing
waits for the end of the turn. A checkpoint commits when it carries a recorded call,
state or a projection, or when the commit policy admits its effects; a declined one
rides ahead of the next commit. A crash loses at most the step in flight; the next
claim hands the behavior the unfinished turn through its own ledger, every epoch of
it however many claims it took, and resume is one rule: continue from the last
committed step. A panic in `Receive`, in `Step` or
on a tool's goroutine is recovered, logged with its stack and ends that one turn as a
`crash`; the node keeps running. The exits (`final`, `crash`,
`lease_lost`, `watchdog`, `shutdown`, `stale`, `stopped`) are stamped on the turn span
and metric; a park is a `final` exit with the parked flag.

## 4. A pass: the loop under a join or held calls

```mermaid
stateDiagram-v2
    [*] --> intake: the batch arrives at the loop
    intake --> pass: only child reports arrived and a joined child is still unreported
    intake --> pass: an answer arrived and another held call is still unanswered
    intake --> pass: only stale wakes or closes of children that already reported
    pass --> [*]: the batch is consumed and journaled, no model call, the turn ends
    intake --> turn: every joined child reported, or the join deadline wake arrived
    intake --> turn: every held call is answered or timed out
    intake --> turn: a user message or any other message arrived
    turn --> model_call: the window is assembled
    model_call --> tool_calls: the response holds tool calls
    tool_calls --> model_call: results journaled, within loop.max_calls
    tool_calls --> held: a call needs approval, runs on the client, or returned pending
    held --> [*]: the record, one call_waiting per call and a timeout wake commit, the turn ends
    tool_calls --> joined: a join call records what the turn waits for
    joined --> [*]: the join record and its deadline wake commit, the turn ends
    model_call --> reply: a final text reply
    reply --> [*]: the reply is emitted, the turn ends
```

Waiting is the behavior's: the wake policy reads no state, so a report under a join
or an answer to one held call of several claims the agent, and the loop passes until
the condition is met. The SDK's agent runs `report` and `beforeTurn` on a pass and
skips `afterTurn` and the reply.

## 5. Park, unpark and a cap's stop

```mermaid
stateDiagram-v2
    [*] --> running
    running --> parked: the runtime parks for crash, max_retries, stalled, max_turn_duration, request_invalid, invalid_reply or parked_resume
    running --> parked: a commit reaches a stop cap, the kernel writes the park fact with reason cap_reached
    running --> retrying: a provider failure, a retry wake is due after the backoff
    retrying --> running: the retry wake is due and the turn runs again
    retrying --> parked: the retry wakes are spent, the park says retry_exhausted
    parked --> running: an operator unparks, or a raised cap releases the stop, or the next message after an exhausted provider park
    parked --> closing: a terminate message
    closing --> [*]
```

A park is a final step: it consumes the batch, sends an `error` outbox row and
either a retry wake or a `child_event`, and writes the `park` fact. The unpark runs a
turn of its own that commits `running` and an `unpark` fact without running the
behavior. A stop cap holds the actor until the cap is raised (`PUT
/v1/apps/{app}/sessions/{id}/caps`), which unparks each actor the raised stop releases; when the
stop cut a turn (its crossing commit was not final), the unpark's claim resumes that
turn, and the turn's first commit carries the unpark (consumed, `running` and the
`unpark` fact) with what the behavior records.
