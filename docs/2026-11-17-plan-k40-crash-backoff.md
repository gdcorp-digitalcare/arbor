# K-40: a crashed turn's retry waits a backoff (plan)

**Plan · approved by the coordinator 2026-11-17 with the rulings folded in below; to build after K-30's step 5 ·
written by `backend` 2026-11-17.** K-30's step 6. The shape was
agreed by the owner and the coordinator: the crash keeps its non-final marker, the backoff sits on the unfinished
turn, every claim route honors it, a new message waits too, and the due time is derived. Nothing here is built.
Each fact below says whether it was read in the code, measured, or inferred.

## What happens today (read in the code)

When a turn crashes under `onCrash: retry`:

- It commits a non-final marker step (`runtime/turn.go`, `crashMarker`).
- The node forgets the resident and hands back its lease (`forget`: a crash releases).
- The actor is in `agent_open_turn` (K-30), so the next poll claims it at once. The next claim counts one
  failure (`failed_turns + 1` in `claim_agent` and the other stores' `claim`).
- When `failed_turns` reaches `lifetime.maxRetries` on a resumed claim, the runtime parks it (`turn.go`, near line
  822).
- A final step resets `failed_turns` to 0 (`commit_step`; memory and SQLite the same).

## The rule

An actor whose turn is open is not claimed before **its not-before**:

```
not_before = (the newest step's committed_at) + backoff(failed_turns)
backoff(0) = 0;  backoff(n) = min(5 s × 2^(n−1), 60 s) for n ≥ 1
```

(The coordinator's ruling: the first retry is immediate, as today; only a turn that crashes again backs off.)

**How `failed_turns` counts** (read in the code): it goes up by one at the claim that resumes an unfinished turn
(not at the crash, and not for a parked actor), and back to 0 at every final step. So when a turn first ends
without its final step (a crash, a deploy's cut, a dead node), `failed_turns` is still 0, and it is resumed at once.
If it fails again after that resume, `failed_turns` is 1, and it waits 5 s; then 10 s, 20 s, and so on up to the
cap. The formula fits the counting as it stands, with no change to it.

- The rule reads only `turn_step` (the newest step's time) and `agent.failed_turns`. It adds no column and no
  field.
- With the default `maxRetries` of 3, a deterministic crash is retried at once, then after 5 s and after 10 s,
  then parks: 15 s against today's three immediate retries. This is arithmetic, not measured.
- The cap of 10 retries (`domain.MaxRetriesCeiling`) spreads over 0 + 5 + 10 + 20 + 40 + 60 × 5 seconds, about
  six minutes.

### (1) Every claim route

Every route reaches the store's `ClaimDue` or `ClaimAgent` (read in the code):

- the poll;
- the work notice (`claimOne`);
- a linger's claim;
- a resident's re-claim in `nextTurn`. After a crash there is no resident, because the node forgot it, so this
  route meets the rule only through the store.

The rule therefore lives in those two store calls, on every store:

- **Postgres:** `claim_agent`, and `claim_due_agents`' filter on its candidates. The newest step of each open-turn
  candidate is a key probe of `turn_step`.
- **SQLite:** `claim` and `dueCandidates`.
- **Memory:** `claim` and `dueCandidates`.

`ClaimAgent` before the not-before answers "not claimed", as for a lease held elsewhere. The work notice and the
linger already treat that as "someone else's". The poll picks the actor up within one poll interval after the
not-before (1 s by default; read, not measured).

**The explorer.** The wake-path explorer gains the state "open turn before its not-before" on every store, with
the assertion that no ordering of a notice, a linger, a resident's re-claim and a poll claims it before its time.
`docs/wake-path.md` gains the row.

### (2) A message that arrives during the wait

It waits too. Before the not-before, the actor is not claimed, whatever is due. So a chatty session still backs
off.

**The exception (ruled):** a due **terminate** claims during the wait, as in the parked rule (`domain.ParkHolds`):
a close always wins. An evict reaches no actor through a message: it is the store's notice to the node that lost a
lease, raised by a claim (`notify_evict`), not a message kind. So there is nothing to except for it.

**Following `ParkHolds`' shape, not separately ruled:** a due **unpark** claims too. A parked actor's open turn (a
cap's stop) is resumed by its unpark, and an operator's unpark should not wait a backoff. If you would rather not
include it, the unpark waits.

### (3) Derived, and the one decision it leaves

The rule is derived; there is no stored field. Its clock is the claim's `now`, the node's injected `domain.Clock`,
so tests advance it and never sleep.

**Ruled: derived, on node time.** A session's `AdvanceClock` does not move the not-before. Replays use it to skip
a session's waits (`usecase/replay_session.go`). With the first retry immediate, a replay meets a backoff only on a
crash that repeats.

**The other open turns** fall under the same formula with no special case:

- **A node that died mid-turn:** `failed_turns` is 0 at the cut, so it resumes as soon as its lease lapses, as
  today.
- **A turn cut by a graceful shutdown:** `failed_turns` is 0 at the cut, so it resumes at once, as today.
  - The exception is a turn that was already a resumed retry when it was cut. It waits its next backoff (5 s and
    up), because it is counted the same as a crash.
  - Telling those cases apart would need the marker's reason, which the kernel does not read.

## Tests

**Contract cases** (`domain/coordtest`, Claims), each on the clock the case holds:

- `ClaimDue` passes over an open turn before its not-before and takes it at the not-before exactly (as a lease's
  expiry counts at its instant).
- `ClaimAgent` refuses before the not-before and takes it after.
- A user message due during the wait claims nothing.
- A due terminate claims at once.
- The backoff is 0 at `failed_turns` 0, then 5 s, doubling, and caps at 60 s.
- A final step resets it: the next crash is resumed at once again.
- A due unpark claims a parked actor's open turn at once.

**The explorer's new state** on the three stores.

**Runtime tests.** A crashing script actor under `onCrash: retry` resumes at once, then after 5 s and after 10 s on
the node's clock, and parks after the third, with its recorded calls run once (the script resume of `docs/model.md` §2.3 that
option B broke: `scnResumeAcrossTwoCrashes` stays green as it stands).

**Existing assertions that change (accepted by the coordinator: they asserted the defect):**

- `TestForgedBundleRetryBoundStopsAtTheCeiling` and `crashCost` (`forged_bundle_test.go`) assert that the clock
  never moves between retries.
- With the backoff, they advance the clock by each not-before.
- The pull request names them.

## Measured before and after

- A commit is not touched.
- The poll at 2,000 and 20,000 actors on each store, nothing due, plus 3 open turns in backoff. The candidates'
  read gains a key probe of `turn_step` per open turn.
- K-30's figures are the baseline.

**What stops it:** a poll that is no longer flat, or that is slower by more than the spread between runs.

## Steps and size

**M.** It touches every store, the contract cases, the explorer and the runtime's tests. There is no schema change.

1. The contract cases and the explorer state. They are red today, so this is one pull request with the stores'
   change.
2. Postgres, SQLite and memory together, because a contract case cannot be green on one store alone.
3. The runtime tests, with the changed assertions.
4. The figures.

Everything goes in one pull request: auto-merge off, yours.
