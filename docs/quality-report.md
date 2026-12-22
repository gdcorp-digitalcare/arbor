# The quality report

Begun 2026-11-13, at the owner's asking. This is the standing account of what Arbor asserts
about its own behaviour under concurrency and failure, and how far each assertion has been
checked. It is written for three readers: a person deciding whether to trust the runtime, an
engineer who wants to see the evidence, and a model working out how to design actors on it and
what to expect of the system.

Each part of the runtime that has been through the program of `docs/2026-11-12-plan-quality.md` has a
section. A section states its **assertions**, numbered so that a test, a fix or a question can
cite one; says of each what it means in plain words, what someone building on Arbor may rely on
because of it, where it shows in the TypeScript API (what an app's or a client's author writes
and reads, and what they see when it fails), how it is verified and where that check runs, and
its state; then gives the part's history (what was found, the harm, the fix) and what is open.
Each assertion is a heading, so a document can link to it.

Where this report names a document, that document has the detail, derived from the code with
file and line. Where this report and the code disagree, the code wins and the report is fixed.
The report ships with the binary (`arbor docs`), so an agent working on an app can read it.

## Coverage at a glance

As of 2026-11-13. A part is "checked" when all three steps of §2 are done.

| Part of the runtime | Assertions | Written down | Visible | Explored | Defects found and fixed | Detail |
|---|---|---|---|---|---|---|
| The wake path: who takes a message, and when | WAKE-1 to WAKE-6 | yes | yes | yes | 3 | §3 |
| A call that waits for an answer | CALL-1 to CALL-7 | yes | not yet | not yet; each fix has its test | 6 | §4 |
| Reading while writing on a single node | READ-1 to READ-6 | yes | yes | not yet | 3 fixed, 5 open | §5 |
| Ending a session | not yet stated | not yet | not yet | not yet | | §6 |
| What a caller is shown is what it may do | CALL-5 so far | one table of several | n/a | n/a | 1 | §4, §6 |

This table is the part of the report meant to be lifted into Arbor's documentation when there
is a site for it, with the sections below as its detail.

An assertion's **state** is one of:

- **Verified**: an automatic check would fail if it stopped being true, across the orderings and
  faults the part's explorer covers.
- **Tested**: a test would fail if the specific cases written for it stopped being true; the part
  has no explorer yet.
- **Bounded**: true within a stated limit, which the entry gives.
- **Not kept**: the code does not do this today. The assertion is what was decided; the entry
  says what happens instead and what is planned.

## 1. Words used here

| Word | Meaning |
|---|---|
| Actor | The basic unit: an inbox, a ledger, a function that handles the next messages, and an outbox. An agent is an actor whose function is a loop around a language model. |
| Node | One running Arbor process. A single node on SQLite, or several on one Postgres database (a fleet). |
| Turn | One activation of an actor: it is handed a batch of messages and runs until it has nothing more to do for them. |
| Step | The unit of commit inside a turn. A step commits, together or not at all: the messages consumed, the result of a recorded call, the messages sent, the messages withdrawn, and the new state. Nothing an actor does is durable until a step commits it. |
| Epoch | A number that rises each time an actor is claimed anew. A commit from an older epoch is refused. |
| Lease | A node's claim on an actor for a time (30 seconds by default), renewed while the node holds it (every 10 seconds). Only the holder may commit. |
| Notice | A hint from the store that an actor has work. It is best effort and may be lost. |
| Poll | A node's periodic search (every second by default) for actors with due messages that nobody holds. It is what makes a lost notice harmless. |
| Resident | An actor a node is holding between turns, so its next message is taken without a new claim. |
| Park | An actor stopped until something lifts it: an operator's unpark, or for some reasons an answer or the passing of time. |
| Ledger | The durable, ordered record of everything committed in a session. |
| Outbox | The durable record of what an actor sent outward: replies, events, messages to people. |
| Tail | A live stream of one actor's outbox, with the model's text as it is typed. A cache in front of the outbox; it holds the last 1,000 entries for an hour. |
| Held call | A recorded call whose result does not come back in the step that made it: an approval a person must give, a tool a client runs, work another actor or an outside system does. It has a timeout. |
| Window | A stretch in which something can wait, be lost or happen twice. Every window found is written down with its bound, whether it is by design, and its test. |
| Ordering | One sequence of events applied at one point in a part's life. An explorer tries every ordering to a stated depth. |

### Where each assertion meets the API

The names an app's author (`@arbor/sdk`, in `sdk/src`) or a client's author (`@arbor/client`,
in `client/src`) writes, and where they are documented. An assertion not listed here has
nothing an author writes.

| Assertion | The names in code | Documented in |
|---|---|---|
| [WAKE-1](#wake-1-a-due-message-is-taken) | `ctx.send(ctx.self, type, body, { in, at })`, `ctx.wake({ in })`, `ctx.withdraw(handle)` | `docs/scripting.md` "Timers and withdrawal", "The hook ctx" |
| [WAKE-3](#wake-3-no-two-turns-of-one-actor-commit) | `ctx.state`, `ctx.setState` | `docs/scripting.md` "Actors", "The hook ctx" |
| [WAKE-4](#wake-4-a-node-stops-what-it-cannot-prove-it-holds) | none: `Ctx` carries no cancellation | this report |
| [WAKE-5](#wake-5-a-message-is-handed-again-only-after-a-turn-that-committed-nothing) | `ctx.call(name, fn)` and its `{ idempotencyKey }`; `arbor:http`'s `replayed` and an endpoint's `idempotency` | `docs/scripting.md` "Actors", "Outbound HTTP" |
| [CALL-1](#call-1-settled-at-most-once), [CALL-2](#call-2-never-decided-by-nobody) | `needsApproval`, `ctx.needsApproval(reason, { to })`, `ctx.approved` | `docs/scripting.md` "Held calls: approval, client tools, external work" |
| [CALL-3](#call-3-settled-at-least-once) | `clientTool({ timeout })`, `ctx.pending({ correlation, timeout })`; the `call_settled` frame's `settled: 'timed_out'` | the same; `client/README.md` |
| [CALL-4](#call-4-only-from-who-may-answer) | `{ to }` on an approval or a client tool, `ctx.completionToken()`, `session.answer(callId, { result, token })` | the same |
| [CALL-5](#call-5-listed-to-exactly-those-who-may-answer) | `session.calls()`, the `call_waiting` frame, `WaitingCall.arguments` | `client/README.md` |
| [CALL-6](#call-6-a-call-in-flight-at-a-crash-needs-no-person) | `ctx.idempotencyKey`, `annotations: { readOnly, idempotent, destructive, interrupted }`, the type `Interrupted`, `clientTool({ interrupted })`, `WaitingCall.interrupted` | `docs/scripting.md` "Script tools", "The hook ctx", "Outbound HTTP" |
| [CALL-7](#call-7-an-answer-that-settles-nothing-is-refused) | `ArborError` with `conflict.no_pending_call` or `conflict.no_pending_approval` | `docs/scripting.md` "Held calls: approval, client tools, external work" |
| [READ-1](#read-1-the-durable-record-is-followed-without-loss) | `session.follow()`, `session.follow({ from })`, `session.outbox({ after, limit })` | `client/README.md` |
| [READ-2](#read-2-a-tail-heals-itself) | `session.follow({ root, from })`, the `delta` and `gap` frames | `client/README.md` |
| [READ-3](#read-3-each-read-is-one-consistent-view) | `session.view(name)` | `client/README.md` |
| [READ-5](#read-5-a-live-entry-appears-promptly) | `session.follow({ pollMs })` | `client/README.md` |

## 2. How an assertion is checked

A part of the runtime is taken through three steps:

1. **Written down.** Every state, every event and, for each pair, what happens and how long
   anything can wait. Derived from the code. Every window is listed.
2. **Made visible.** The node records each decision of that part as an event and makes its state
   readable, and the test harness prints both when a wait runs out, so a wrong guess about a
   failure can be refuted from the dump.
3. **Tested as a whole.** An explorer drives the part through every ordering of its events at
   named points, faults included, and checks each against the written table. The table is
   total: a combination with no entry fails. An ordering that exceeds its row, or matches none,
   is reported; it is never fixed in the same change or made to pass by loosening a check.

A fix is its own change, with a test that fails without it, and tightens the written row and the
explorer together.

| Check | When it runs | What it guards |
|---|---|---|
| The explorers, on the in-memory stores | every pull request | every ordering of the part's events |
| The reduced sets on SQLite and Postgres | every pull request, in the integration job | that the real stores behave as the in-memory ones |
| The seeded walk on two nodes | nightly at a large budget of seeds; a small budget on every pull request | orderings nobody enumerated |
| Each fix's own test | every pull request | that the defect does not return |
| The contract suites | every pull request | that every implementation of a store keeps one contract, its failure modes included |
| The practice rules (`internal/boundaries`) | every pull request | the layering; no wall clock and no sleep in a test |

Nothing merges to `main` without its checks passing, and `main` is checked again after every
merge.

## 3. The wake path

*Which node takes a due message for an actor, and when.* Detail: `docs/wake-path.md` (twelve
states, seventeen events, twenty windows).

### Assertions

#### WAKE-1. A due message is taken

A message that is due for an actor that is neither closed nor parked, and that the actor's wake
policy accepts, is taken by a turn within one poll interval of the later of its coming due and
the end of the turn in progress.

- *In plain words*: a message does not sit unread. If the fast path (a notice) fails, the slow
  path (the poll) finds it within about a second.
- *What you may rely on*: you never need to re-send a message or build a watchdog for delivery.
  A timer an actor sets for itself fires within a second of its time.
- *In the TypeScript API*: a timer is a message an actor sends itself, due later:
  `ctx.send(ctx.self, type, body, { in })` (or `{ at }`) from an actor, `ctx.wake({ in, kind?,
  payload? })` from an agent's hook or tool handler. Each returns a handle, kept in the state;
  `ctx.withdraw(handle)` takes the message back while it is pending, committed with the step,
  and answers `{ withdrawn: false }`, never an error, when there was nothing to take back
  (`docs/scripting.md` "Timers and withdrawal"). From `examples/seed/24-debounce/app.ts`:

  ```ts
  if (ctx.state.wake) ctx.withdraw(ctx.state.wake);                  // the last wake is stale
  ctx.state.wake = ctx.send(ctx.self, 'settled', {}, { in: '10s' });
  // a later batch: act only on the wake this actor still means
  if (m.type === 'settled' && m.id === ctx.state.wake) { /* … */ }
  ```

  When it fails: in the three windows below a timer arrives late, by at most the rest of an idle
  hold; it is never early and never lost. Nothing is reported to the actor.
- *State*: **Bounded.** One poll interval holds in every ordering explored except three written
  windows, where a message for an actor a node is holding idle can wait out the rest of the
  idle hold (five minutes by default, shorter on a busy node): a notice lost for an idle
  resident (W1); another actor's delayed message coming due during a hold (W5); a store read
  failing while the hold is computed (W6). Each is bounded and tested at its bound.
- *Verified by*: `TestWakePathOrderings` (about 4,700 orderings, every pull request);
  `TestWakePathOrderingsOnSQLite`, `TestWakePathOrderingsOnPostgres` (325 each, integration
  job); `TestStressTwoNodesWakePathWalk` (nightly).

#### WAKE-2. On some node, whatever was lost

WAKE-1 holds whichever notices were lost, whatever the holding node was doing, and when the
store's watch itself is lost.

- *In plain words*: losing the connection that carries notices slows nothing for long; the node
  reopens it and, meanwhile, checks by itself.
- *What you may rely on*: a database connection that drops and returns does not need a restart.
- *In the TypeScript API*: nothing an author writes.
- *State*: **Verified.**
- *Verified by*: the explorer's lost-notice and watch-lost events; `runtime/watch_fault_test.go`;
  the contract case `Claims/ALostWatchClosesAndANewOneHears` on every store.

#### WAKE-3. No two turns of one actor commit

Only the holder of the current epoch can commit a step.

- *In plain words*: an actor's history has one author at a time. Two nodes can never both write
  it.
- *What you may rely on*: an actor's state and ledger are never forked or interleaved. You do
  not need locks around an actor's own state.
- *In the TypeScript API*: nothing to write. `ctx.state` (an actor's, committed when `receive`
  returns) and `ctx.setState(patch)` (an agent's, at the step's commit) belong to the actor
  alone; the SDK has no lock and needs none. A commit from a node that no longer holds the actor
  is refused inside the node (`conflict.stale_epoch`) and never reaches the author's code.
- *State*: **Verified.**
- *Verified by*: the epoch fence in every store's contract suite; the explorer's safety check on
  every ordering (epochs only rise; each message consumed exactly once).

#### WAKE-4. A node stops what it cannot prove it holds

A node gives up an actor at least a twelfth of the lease's time before the lease ends by its own
clock (2.5 seconds at the defaults), usually a renewal interval before (10 seconds), and cancels
its turn.

- *In plain words*: if a node loses the database for most of a lease, it stops working on the
  actor before another node could start.
- *What you may rely on*: two nodes do not run the same actor's code at once, provided the code
  stops when it is told to and the nodes' clocks agree to within 2.5 seconds.
- *In the TypeScript API*: not exposed. `Ctx` has no abort signal, and nothing in `sdk/src`
  tells a bundle that its turn was cancelled. What happens instead, read from the code and not
  yet tested against a lease given up: the node cancels the turn's context (`runtime/turn.go`,
  `errLeaseLost`), the host interrupts the bundle's code where it stands (`script/vm.go`,
  `guard`), and an `arbor:http` request in flight is abandoned, since it carries that context.
  A bundle's code therefore cannot ignore the cancellation, and sees nothing of it: the turn
  is gone, and the next node's turn takes over under WAKE-5 and CALL-6. A request already sent
  may have reached the service before the cut, so the rule is the one for a crash: pass the
  key (CALL-6). The behaviour that can ignore its cancellation is a Go tool, a `domain.LoopTool`
  whose `Call(ctx, call, args)` does not return once `ctx` is done.
- *State*: **Bounded.** A behaviour that ignores its cancellation can still overlap another
  node's turn. Nothing yet checks the nodes' clocks against each other.
- *Verified by*: `runtime/lease_lapse_test.go` (`TestTheMarginHoldsForALeaseProvenBetweenTwoTicks`
  and its like); the explorer's lapse orderings (W17, W20); the walk checks every lapse against
  the rule from the event's own fields.

#### WAKE-5. A message is handed again only after a turn that committed nothing

A message is consumed exactly once. It may be handed to the behaviour a second time only at a
later epoch, after a turn that committed no step consuming it.

- *In plain words*: if a turn crashes before saving anything, the next attempt sees the same
  messages. Once a step has saved, they are never seen again.
- *What you may rely on*: handling is at least once, consumption exactly once. Code that runs
  before the first commit of a turn may run twice; make outside effects safe to repeat (CALL-6).
- *In the TypeScript API*: what runs before a turn's first commit is an actor's `receive` up to
  its first recorded call, or an agent's `beforeTurn`. Record what must not repeat with
  `ctx.call(name, fn)`: the resumed turn gets the recorded result back without running `fn`,
  and `fn` is handed `{ idempotencyKey }`, the same when the turn runs again over the same batch
  (`docs/scripting.md` "Actors", the `ctx.call` row). An `arbor:http` call in a `receive` or a
  hook is recorded on its own: one recorded before the crash comes back with `replayed: true`
  and is not sent; one in flight at the crash is sent again, and an endpoint declared with
  `idempotency: 'Idempotency-Key'` puts a stable key in that header on every unsafe call
  (`docs/scripting.md` "Outbound HTTP"). From `script/actor_test.go`
  (`TestARecordedCallHandsItsFnItsKey`) and `sdk/test/http.test.ts`:

  ```ts
  // in receive: a resumed turn gets `ref` back without running fn again
  const ref = await ctx.call('notify', ({ idempotencyKey }) => notifyOnce(idempotencyKey));

  // every POST through billing carries a stable Idempotency-Key
  export default bundle({ app: 'desk', roots: [desk], session: { exposed: [desk] },
    http: { billing: { url: 'https://billing.example/api/v2', methods: ['POST'], idempotency: 'Idempotency-Key' } } });
  ```

  When it fails: nothing is reported; the code simply runs again over the same messages, with
  the same `m.id` on each.
- *State*: **Verified.**
- *Verified by*: the explorer's handing check on every ordering.

#### WAKE-6. The path is observable

Each work notice, with the actor's phase when it arrived; each resident's phase and until when;
a watch lost and restored; a lease lost and why: all are recorded as node events or readable
from the node, and the test harness prints them when a wait runs out.

- *In plain words*: when a message seems late, the node's own record says why.
- *In the TypeScript API*: nothing an author writes.
- *State*: **Verified** for the events named; a notice the store dropped has no event, by its
  nature.
- *Verified by*: `runtime/wakevisible_test.go`; `arbortest`'s wait-dump test.

### History

| Date | Found | Harm | Fix |
|---|---|---|---|
| 2026-11-11 | A message that came due between the wake policy's read and the idle window's computation sat behind the lease for the whole window | a late turn | `idleFor` takes the instant the policy was asked and re-asks |
| 2026-11-12 | A node whose store watch ended never opened another (W13) | messages for an idle resident waited up to five minutes for the rest of the node's life, with nothing logged | the watch is reopened with a backoff; residents read again at each poll tick meanwhile (pull request 59) |
| 2026-11-12 | With renewals failing for a lease's time, another node claimed while the first still ran its turn | a tool call with an outside effect could run twice | WAKE-4 (pull request 73) |
| 2026-11-12 | The first rule for WAKE-4 kept its margin only for a lease proven on a renewal tick | a lease taken between ticks could be given up with almost no margin | found by the walk the same day; corrected (pull request 75) |
| 2026-11-12 | The explorer's own check refused a message handed twice across epochs | none: by design | the check was corrected to WAKE-5 |

### Open

- The three long windows of WAKE-1 (W1, W5, W6). Each is a decision about whether to shorten it.
- A comparison of nodes' clocks, which WAKE-4 depends on.
- A renewal slower than a twelfth of the lease's time, twice running, makes a node give up every
  actor it holds. It wants a metric and a statement of what a fleet does when its database is
  slow.

## 4. A call that waits for an answer

*An approval, a client's tool, external work, a call another actor serves.* Detail:
`docs/held-calls.md` (ten states, twenty-seven windows and doubts, H1 to H27).

### Assertions

#### CALL-1. Settled at most once

A held call is decided once. A second answer, an answer after a timeout, or an answer that
arrives while the deciding turn is still running, decides nothing.

- *In plain words*: an approval cannot be applied twice, whatever the timing and whatever
  crashes.
- *What you may rely on*: an approved action runs once per approval. You do not need your own
  guard against a double approval.
- *In the TypeScript API*: a tool asks before every call with `needsApproval: true` (or
  `{ to }`), or only when it must by returning `ctx.needsApproval(reason, { to? })` from its
  handler; on approve the handler runs again with the same arguments and `ctx.approved` set to
  `{ by, note }`, and nothing the held run staged lands (`docs/scripting.md` "Held calls:
  approval, client tools, external work"). From `examples/seed/15-held-calls/app.ts`:

  ```ts
  handler: (args, ctx) => {
    const amount = Number(args['amount'] ?? 0);
    if (amount > 100 && !ctx.approved) return ctx.needsApproval(`a refund of $${amount} is over $100`);
    return { refunded: true, amount, approved_by: ctx.approved?.by ?? null };
  },
  ```

  When it fails: the handler still runs once per approval; a second answer is refused, or
  taken as the repeat it is (CALL-7). On deny the model reads `{"error": "denied by the operator: <note>"}`.
  Until 2026-11-14 a second answer that reached the door before the answering turn's first commit
  was accepted (202, a second message) and silently ignored: the holder still decided once, but
  its sender was told it had answered (`docs/held-calls.md` H1). Since then one answer lands per
  hold and the door tells every other one so.
- *State*: **Tested.** A crash in the answering turn, a park after the decision, and a duplicate
  answer are each covered.
- *Verified by*: `loop/held_crash_test.go` (`TestASecondAnswerAfterTheDecisionIsStaleOnResume`,
  `TestADecisionBehindAParkIsStillRead`); `usecase/held_door_test.go`;
  `tests/scenarios/scenario_answer_twice_test.go` (two answers before any turn takes either, on
  memory, SQLite and Postgres).

#### CALL-2. Never decided by nobody

A call is treated as decided only when a decision was recorded. A crash, a restart or a park
never turns "waiting" into "approved".

- *In plain words*: an action that needs approval does not run because something went wrong.
- *What you may rely on*: an approval gate holds across failures.
- *In the TypeScript API*: `ctx.approved` is `null` on every run of a handler that no recorded
  approval precedes, so the gate in CALL-1's example is the whole of it. When it fails: after a
  crash the call is held again and waits for its answer; it does not run.
- *State*: **Tested.**
- *Verified by*: `TestAnApprovalNobodyGaveIsNotTakenAsGivenAfterACrash`.

#### CALL-3. Settled at least once

A held call that nobody answers times out at or after its expiry (an hour by default; ten
minutes for a call to a workspace), including across a park.

- *In plain words*: a waiting call cannot wait for ever.
- *What you may rely on*: an actor is never stuck on a call. Design for the timeout as a normal
  outcome.
- *In the TypeScript API*: a client tool's wait is `clientTool({ timeout })` and external work's
  is `ctx.pending({ correlation, timeout })`, each default `'1h'`; an approval's is the node's,
  an hour, and is not set per tool. From `examples/seed/15-held-calls/app.ts`:

  ```ts
  agent('front', { instructions: 'Help the customer.' })
    .tool(clientTool({ name: 'pick_delivery_slot', description: 'Ask for a slot.', params: { type: 'object' }, timeout: '10m' }))
    .tool({ name: 'start_export', description: 'Export the orders.', params: { type: 'object' },
            handler: (_args, ctx) => ctx.pending({ correlation: 'export-1', timeout: '1h' }) });
  ```

  When it times out, the model reads an error result: `approval timed out`, `timed out: the
  client did not answer in time`, or `timed out: the external work did not complete in time`. A
  client following the session gets a `call_settled` frame with `settled: 'timed_out'`.
- *State*: **Tested**, with known slow cases: a call to an actor that has gone ends only at its
  timeout, not sooner (H11 to H14).
- *Verified by*: `runtime/held_park_test.go` (`TestAMaxRetriesParkKeepsAHeldCallsTimeout`,
  `TestAMaxRetriesParkKeepsAHeldCallsAnswer`).

#### CALL-4. Only from who may answer

An answer is accepted only from the call's addressee, an operator, or for external work the
holder of the call's token.

- *In plain words*: a call is answered by the person or system it waits on, or an operator.
- *In the TypeScript API*: who answers is declared where the hold is: `needsApproval: { to }` or
  `ctx.needsApproval(reason, { to })` (`'operators'`, `{ role }`, `{ participant }`), and
  `clientTool({ to })` (`'speaker'`, the default, `{ role }`, `{ participant }`, or `{ arg }`, a
  call's own argument naming the person). External work is answered by whoever holds
  `ctx.completionToken()`, which the handler hands to the job; the job's owner answers with the
  token (`@arbor/client`, from `client/test/client.test.ts`):

  ```ts
  await session.answer(callId, { result: { url: 'https://files.example/export.csv' }, token });
  ```

  When it fails: an answer from anyone else is refused `auth.forbidden` (403), its reason naming
  whom the call waits on.
- *State*: **Tested.**
- *Verified by*: `domain`'s `CheckCallAnswer` tests (`domain/held_test.go`); `usecase`'s
  post-message tests.

#### CALL-5. Listed to exactly those who may answer

A waiting call is listed to a caller exactly when that caller's answer would be accepted. One
stated exception: a parked actor's calls stay listed while answers wait for the unpark.

- *In plain words*: nobody is shown a call they cannot answer, and nobody who can answer is
  shown nothing.
- *In the TypeScript API*: a client lists what waits on it with `session.calls()`
  (`WaitingCall[]`: `callId`, `tool`, `reason`, `from`, `prompt`, `expiresAt`, and `arguments`,
  present only for a caller who may answer) and sees each new one as a `call_waiting` frame of
  `session.follow()`; a client that reconnects finds what waits on it this way
  (`client/README.md`). From `client/test/client.test.ts`:

  ```ts
  for (const call of await session.calls()) {
    if (call.reason === 'approval') await session.answer(call.callId, { approved: true, note: 'checked' });
  }
  ```

  When it fails: the stated exception, a call of an actor parked for a fault, stays listed and
  its answer is refused `conflict.parked` (detail `actor_parked` on `call_id`) until an operator
  unparks it. The `needs_me` of `session.view('overview')` can disagree with `calls()` (H19);
  trust `calls()`.
- *State*: **Tested** for the waiting-calls listing, by a table of every kind of caller against
  every call. **Not kept** by the session overview's `needs_me` (H19).
- *Verified by*: `usecase/list_calls_test.go`.

#### CALL-6. A call in flight at a crash needs no person

A tool call that had started and has no recorded result when its node died follows its tool's
`interrupted` setting. By default a read-only or idempotent tool is run again under the same
call id and idempotency key; any other has its outcome told to the model as unknown, with what
was called. Asking a person, or parking for an operator, happens only if the tool's author chose
it.

- *In plain words*: a crash in the middle of a tool call recovers by itself.
- *What you may rely on, and what to do*: every tool call carries a stable idempotency key. Pass
  it to your API so a repeat is harmless, declare the tool idempotent, and a crash costs
  nothing. If a repeat is harmful and cannot be made safe, leave the default (the model is told
  and can check) or choose `ask`.
- *In the TypeScript API*: a tool handler reads `ctx.idempotencyKey`, a `string | null`: the
  call's id as the model's response recorded it, the same on every run of this call (an
  approval's re-run, a `retry`'s attempts, the resume rule's re-run), another for another call
  and in a fork; null only in a hook, which has no call. A tool says what a call does with
  `annotations: { readOnly?, idempotent?, destructive?, interrupted? }` (`ToolAnnotations` in
  `sdk/src/types.ts`), `interrupted` of the type `Interrupted`, `'replay' | 'unknown' | 'ask' |
  'park'`; a client tool takes `clientTool({ interrupted })`. Absent, a `readOnly` or
  `idempotent` tool replays, destructive or not, a client tool replays (it is held for its client
  again), and any other, `destructive` included, reads `unknown` (`docs/scripting.md` "Script
  tools", "The hook ctx"). An MCP tool's default comes from its server's `readOnlyHint` and
  `idempotentHint`, the deployment's tools file sets it per server (`mcp[].interrupted:
  {<tool>: <setting>, "*": <setting>}`), and the call carries the key as
  `_meta.idempotency_key`. A Go tool sets `domain.ToolAnnotations{Idempotent: true}` (and
  `Interrupted`) on its `domain.LoopTool` and reads the key as `call.ID()`. From
  `sdk/test/annotations.test.ts`, `sdk/test/held.test.ts` ("reads its idempotency key from the
  call") and seed 17's `arbor:http` call:

  ```ts
  agent('desk', { instructions: 'Help the customer.' }).tool({
    name: 'charge',
    description: 'Charge the customer for an order.',
    params: { type: 'object', properties: { order: { type: 'string' }, amount: { type: 'number' } }, required: ['order', 'amount'] },
    annotations: { destructive: true, idempotent: true },   // true only because billing honours the key
    handler: async (args, ctx) => {
      const res = await endpoint('billing').post('/charges', {
        json: { order: String(args['order']), amount: Number(args['amount']) },
        headers: { 'Idempotency-Key': ctx.idempotencyKey ?? '' }, // never null in a handler
      });
      return { charged: res.ok, status: res.status };
    },
  });
  ```

  **A worked case: a destructive call the node died under.** `charge` sent its POST, the
  service charged the card, and the node died before the step that records the result
  committed. The next turn finds the call started, with no result, and:

  | The tool declares | What the next turn does | What the model, or a person, sees |
  |---|---|---|
  | `{ destructive: true }`: the default, `unknown` | does not run it | the model reads `outcome unknown: the runtime restarted while this call was in flight: charge was called with {"order":"o-42","amount":1200}. It may or may not have taken effect. Check whether it did before you call it again.` |
  | `{ destructive: true, idempotent: true }`: the default, `replay` | runs the handler again with the same `ctx.idempotencyKey`; the service answers with the first charge | the model reads the service's answer, as if nothing had happened |
  | `interrupted: 'ask'` | holds the call as an approval, with the addressee and timeout `needsApproval` would give it | a client sees `call_waiting` with `reason: 'approval'`, `interrupted: true` and the prompt `charge was in flight when the node restarted, and whether it took effect is unknown. Run it again? …`. `{ approved: true }` runs it again under the same key (with `ctx.approved` null: a handler that asks at run time asks again); `{ approved: false }`, or no answer within the hour, gives the unknown result with a note saying so; `{ result: {…} }` says it had already completed, and the model reads that result (`{ result: null }`: that it completed, its result not given) |
  | `interrupted: 'park'` | parks the actor (`parked_resume`) | an operator unparks it (`arbor admin session unpark --session <id> --agent <id>`); the next turn gives the unknown result with the note `The actor was parked on this call, and an operator unparked it.` |
  | `interrupted: 'replay'`, and a service that ignores the key | runs it again | a second charge |

  What to do: hand the key to the service and declare the tool `idempotent`. Or declare the
  endpoint with `idempotency: 'Idempotency-Key'` in `bundle({ http })`: every unsafe call
  through it then carries a stable key in that header (a hash of the tool call's id and the
  call's number in it, not `ctx.idempotencyKey` itself), and the tool can be declared
  idempotent on that. Where a repeat is harmful and cannot be made safe, leave the default: the
  model is told, and can check. `ask` and `park` put a person on the path. Inside a `run`
  program, an unknown call throws an error with code `tool.outcome_unknown`. A client answers
  an `ask` this way (`WaitingCall.interrupted`, from `client/test/follow.test.ts`):

  ```ts
  for await (const f of session.follow()) {
    if (f.type !== 'call_waiting' || !f.call.interrupted) continue;
    const charge = await findCharge(f.call.arguments);              // your own check
    await session.answer(f.call.callId, charge ? { result: charge } : { approved: true });
  }
  ```
- *State*: **Tested** (pull request 89, merging as this is written).
- *Verified by*: `loop/interrupted_test.go`.

#### CALL-7. An answer that settles nothing is refused

An answer to a call that is no longer waiting is refused, not accepted and dropped: with the
code `conflict.no_pending_call` (`conflict.no_pending_approval` for an approval). Once an answer
to the call has landed (from the moment the door takes it, before any turn reads it) and until
the call leaves the actor's state, the detail is `already_answered`, and the one exception is the
answerer's repeat of the answer it gave (the same content as the door normalises it), which is
202 with the stored message; after that the detail is `not_pending`, a repeat included. A caller
who answered with another answer is told that it already answered and its first answer stands;
another caller who reads the ledger is told who answered (a `by` detail); anyone else, that someone
else did.

- *In plain words*: an answerer is told when their answer came too late.
- *In the TypeScript API*: the refusal is an `ArborError` (409, not retryable) with the code
  `conflict.no_pending_call`, or `conflict.no_pending_approval` for an approval
  (`docs/scripting.md` "Held calls: approval, client tools, external work"). Its detail on
  `call_id` says which: `already_answered` once an answer to the call has landed and until the
  turn that took it is done (the answerer's own repeat is 202 instead), `not_pending` once that
  turn is done or the call timed out. `session.answer` on a call
  the client has not seen and cannot find among `calls()` throws `client.unknown_call` before
  any request. A client tool that `follow()` answers by itself drops a `conflict` refusal
  silently (another tab, or another participant, answered first); any other failure is a
  `tool_error` frame. From `client/test/client.test.ts`:

  ```ts
  try {
    await session.answer(callId, { approved: true });
  } catch (e) {
    if (e instanceof ArborError && e.hasCode('conflict')) showAlreadySettled(e.details);
    else throw e;
  }
  ```

  When it is not kept: an answer accepted while the timeout is already due returns success
  (202), and the call then times out. A client learns the real outcome from the `call_settled`
  frame that follows, whose `settled` is `timed_out`, not `approved` or `answered`.
- *State*: **Tested** for an answered call, before and after its decision commits (since
  2026-11-14: before that, a second answer that reached the door before the answering turn's
  first commit was accepted and ignored, H1). **Not kept** in other cases: an answer accepted
  while the call's timeout is already due loses to it and the answerer is not told (H3, H4, H10).
- *Verified by*: `usecase/held_door_test.go` (`TestPostMessage_AnAnswerAfterTheDecisionIsRefused`,
  `TestPostMessage_ASecondAnswerToAnInterruptedCallIsRefused`); `domain/held_test.go`
  (`TestCheckCallAnswerForAClientCall`); `tests/scenarios/scenario_answer_twice_test.go`
  (`TestAHeldCallAnsweredTwice*`, on memory, SQLite and Postgres).

### History

| Date | Found | Harm | Fix |
|---|---|---|---|
| 2026-11-10 | A call's timeout still fired after the call was answered | an empty turn each time | a step may withdraw a message it sent itself |
| 2026-11-10 | A join on children named by name never completed | a two-minute wait on every such request | each child resolved once, at the join |
| 2026-11-12 | The waiting-calls listing and who may answer disagreed in 37 of 112 combinations | an operator shown nothing it could answer; callers shown calls whose answer was refused | CALL-5 (pull request 56) |
| 2026-11-13 | An answer accepted between the decision and the turn's final step, then a crash, decided the call again (H6) | an approved call ran twice | CALL-1 (pull request 82) |
| 2026-11-13 | A resumed turn with no answer in its batch took the call as decided (H25) | a call needing approval ran unapproved | CALL-2 (pull request 82) |
| 2026-11-13 | A park left a decided call in the state with its timeout withdrawn (H26) | a fresh approval ran a destructive call again, or the actor passed every turn for ever | CALL-1 (pull request 82) |
| 2026-11-13 | A park at the retry limit consumed the answering turn's messages (H8) | an answer lost; a call that could never time out | CALL-3 (pull request 82) |
| 2026-11-13 | A destructive tool call in flight at a crash parked its actor, and after an unpark parked again | an operator needed for every such crash | CALL-6, by the owner's decision that the default path needs no person |

### Open

- Visibility and the explorer for this part.
- An answer accepted for nothing while a timeout is due (H3, H4, H10).
- A call to an actor that has closed or been lost waits out its timeout (H11 to H14).
- An inner call of the run tool that holds at run time has its answer read as an unknown outcome
  (found by reading; not yet run).
- An answer that itself makes the turn crash is kept by a park and crashes it again after each
  unpark (H27).

## 5. Reading while writing, on a single node

*What a reader costs a writer, and what a client following a session is owed.* Detail:
`docs/read-write.md` (every path, each store's connection and locking, fifteen windows).

### Assertions

#### READ-1. The durable record is followed without loss

A client following the outbox or the ledger from a position receives every entry after it,
exactly once and in order, across a reconnect and a restart.

- *In plain words*: the record of what happened can always be read completely.
- *What you may rely on*: the outbox is the source of truth for what an actor said. Rebuild any
  view from it.
- *In the TypeScript API*: `session.follow()` follows the session's whole outbox, from its start
  or from `{ from: <pos> }`, an outbox position (the follow reads strictly after it);
  `session.outbox({ after, limit })` reads one page, `{ entries, next, more }`. Every frame with
  a `pos` is a durable entry. One `follow()` reconnects by itself from the last position it saw,
  with a backoff (`connect({ reconnect })`); to resume across a restart of your own process, keep
  the last `pos` and pass it as `from` (`client/README.md`). The ledger follow,
  `GET /v1/apps/{app}/sessions/{id}/ledger?follow=true`, is a ledger reader's route and is not
  in `@arbor/client`. From `client/test/follow.test.ts`:

  ```ts
  import { connect } from '@arbor/client';

  const session = connect({ url: 'https://node.example', token }).sessions.get('shop', sessionId);
  let last = loadLastPos();                                 // your own store: 0 the first time
  for await (const f of session.follow({ from: last })) {
    if (!('pos' in f)) continue;                            // deltas and progress are live only
    apply(f);
    last = f.pos;
    saveLastPos(last);
  }
  ```

  When it fails: a follow that cannot reconnect throws an `ArborError`, at once on a refusal
  (the session gone, the grant lost) or after `reconnect.attempts` (8) ends in a row with
  nothing delivered; follow again from `last`. It never skips an outbox entry.
- *State*: **Tested** for outbox and ledger rows, and since 2026-11-13 for the ledger follow's
  steps: a ledger read has one cursor, a position, and its steps are the steps of the
  rows it read, so a step committed after another but stamped with an earlier time is sent
  like any other (W8, which skipped such a step for good while steps were paged by their
  commit time). Since 2026-11-21 the follow sends rows alone: a step is the `step` field of
  its row (carrying its `pos`), with no `step` frame, so a connection cut anywhere and
  resumed misses no step and is sent none twice.
- *Verified by*: `httpapi/outbox_test.go` (`TestReadOutboxFollows`), `httpapi/ledger_test.go`
  (`TestReadLedgerFollows`); `httpapi/ledger_steps_test.go`
  (`TestALedgerFollowLosesNoStepConnectedOrAcrossAReconnect`, `TestALedgerReadRefusesAfterStep`,
  `TestALedgerFollowSendsNoStepFrameAndEachStepOnceAsItsRow`,
  `TestALedgerFollowCutAfterAnyFrameAndResumedHoldsEveryStepOnce`);
  `usecase/steps_by_position_test.go` (`TestFollowLedgerSendsEveryStepOnce`,
  `TestEveryLedgerReaderIsSentEveryStepOnce`, `TestAnArchivedLedgerPagesEveryStepOnce`); the
  contract scenario `StepsAreReadByPosition` in `domain/coordtest/stepsbyposition.go`, on every
  store and the reference model (`TestTheModelReadsStepsByPosition`); `cli/stream_test.go`
  (`TestAnOutboxFollowResumesAfterItsLastEntry`, `TestALedgerFollowResumesAfterItsLastRow`); the
  client's reconnect, `client/test/follow.test.ts`.

#### READ-2. A tail heals itself

A client following an actor's tail from a position receives every durable entry after it,
exactly once and in order, however long it was away and whatever happened to the node. Only the
model's text as it is typed, which was never durable, may be skipped. A tail opened with no
position means "from now, and what the cache holds", and is not healed.

- *In plain words*: a chat window that reconnects is never silently missing a message. The tail
  is a cache in front of the outbox; when it lacks what a client asks for, the node reads it
  from the outbox.
- *What you may rely on*: reconnect to a tail with your last position and nothing is lost. Do not
  treat the typed-out text as a record; the finished message is.
- *In the TypeScript API*: `session.follow({ root, from })` follows one root's tail; `from` is
  the last id seen, `'<pos>-0'`, where `pos` is the entry's outbox position. Its frames are the
  durable ones (`message`, `call_waiting`, `call_settled`, `outcome`, each with a `pos`), the live
  ones (`delta`, the text as it is typed, and `tool_progress`, never replayed), and
  `{ type: 'gap', first }` (`client/README.md`). A client that passes `from` now receives every
  durable frame after it; the node fills a positioned tail from the outbox itself, so the `gap`
  frame is left for one case, a session archived or purged while it was being followed, and
  handling it as before (fill from the outbox) stays correct. A follow with no `from` means
  "from now, and what the cache holds"; ask the outbox for history. From
  `client/test/follow.test.ts`:

  ```ts
  for await (const f of session.follow({ root: 'desk', from: `${lastPos}-0` })) {
    if (f.type === 'delta') showTyping(f.text);                      // live only
    else if (f.type === 'gap') (await session.outbox({ after: lastPos })).entries.forEach(showEntry);
    else if ('pos' in f) { showFrame(f); lastPos = f.pos; }
  }
  ```
- *State*: **Tested** (built 2026-11-13). Every entry pushed to a tail says where the one before
  it was, so a tail that is handed an entry knows at once, and at no cost, whether it missed any;
  what the cache does not hold (a single node's restart, a trim past a slow reader, an expiry
  while away) is read from the durable record a page of 100 at a time and sent in order, then the
  tail goes on from the cache. An entry addressed to someone else stays hidden while still
  closing the hole.
- *Verified by*: the three windows W9 to W11 as orderings, with a failed push repaired while a
  tail is connected, an entry both healed and pushed, a heal longer than a page, and a healed
  frame equal byte for byte to the cache's, on the in-memory stream and on Redis
  (`usecase/tail_heal_test.go`, `usecase/tail_heal_integration_test.go`, `httpapi`'s tail
  tests); the store's read on memory, SQLite and Postgres (the contract case
  `StreamRowsAfterAPositionAndTheirPrev`). An Agent2Agent stream heals the same way, from the
  session's head as its task was read: a trim past it, a failed push repaired while it is
  connected, and a stream started on a cache that holds entries, on one that is gone, and before
  older entries are pushed late (`TestA2AStreamHealsATrimPastIt`,
  `TestA2AStreamThroughAFailedPumpAndTheRepump`, `TestA2AStreamStartsAtTheTasksReadNotTheCachesEnd`). A push
  config starts at the same read, on a cache that holds entries, on one that is gone, and before older entries
  are pushed late (`TestA2APushStartsAtTheTasksReadNotTheCachesEnd`); an ingress's declared target across a
  flushed cache is sent what it had not delivered, once (`TestADeclaredTargetAcrossAFlushedStream`).
- *Not covered*: `arbor run`'s follower and the test harness read the cache alone; both follow
  from now.

#### READ-3. Each read is one consistent view

A single read of the ledger, a view or a snapshot sees one moment of the session.

- *In plain words*: a read never shows half of a commit.
- *In the TypeScript API*: nothing an author writes. `session.view(name)` is a view composed of
  several reads; a step number in it can be off by one until the next read (W13).
- *State*: **Tested** on every store. A view that numbers steps from two reads can be off by one
  until its next read (W13).
- *Verified by*: the contract case `SessionSnapshotIsOneRead` (`domain/coordtest/sessionsnapshot.go`)
  on every store; `TestLedgerSinceIsOneSnapshot` (Postgres, integration job).

#### READ-4. A reader costs a writer a bounded, small wait

A commit waits behind a read for at most that one read.

- *In plain words*: watching a session does not stall the agent being watched.
- *In the TypeScript API*: nothing an author writes.
- *State*: **Bounded**, and measured, not enforced. On SQLite every call takes one lock, so a
  commit can wait behind a read. Measured on one laptop: about 100 nanoseconds with none or one
  client following; with four at 9,000 ledger positions a median of 58 microseconds and a worst
  case of 14 milliseconds. The store reports any wait past a quarter of a second as an event.
  The store's own read after every commit (the pump's read of what a stream has yet to be given)
  used to grow with the session and no longer does (2026-11-13): 106 microseconds at 1,000 and at
  9,000 ledger positions, where it was 82 and 184; with one entry to deliver, 0.30 milliseconds
  at both, where it was 0.33 and 0.43. For an app whose root is not exposed, every such read
  re-read every reply the root had ever made: 30 microseconds now at 9,000 positions, where it
  was 1.97 milliseconds. On Postgres the same read grew with the whole database, every session's
  rows, until 2026-11-13: 4.0 milliseconds beside 9,000 rows of other sessions, 1.2 now. A
  follower's own read at the tip still grows with the session (7 to 9 milliseconds at 9,000
  positions) and is the next cost to remove.
- *Verified by*: `store/sqlite/contention_test.go`, for the measurement's own correctness; no
  test asserts the bound.

#### READ-5. A live entry appears promptly

An outbox or ledger entry reaches a follower within a quarter of a second of its commit; a
tail's within one push.

- *In plain words*: a follower sees an entry about as soon as it is saved.
- *In the TypeScript API*: `session.follow({ pollMs })` sets how often the node looks for new
  outbox entries for this follow (50 to 5000 milliseconds; 250 by default); a tail is pushed and
  takes no setting (`client/README.md`). When it fails: only a tail is late (W6), by about
  70 seconds; the outbox follow is not.
- *State*: **Bounded.** A push that fails is repaired by the sweeper about 70 seconds later at
  the defaults (W6). An outbox row written outside a turn would get no push and wait the same
  (W7), and nothing writes one today: the one such row is a session's outcome when a store call
  closes the session itself, which a terminate never does and only a kill would, and no kill
  route exists yet. A terminate's close is an actor's commit, which pushes
  (`TerminateNeverClosesInItsOwnCall`, the kernel's contract suite, on every store).
- *Verified by*: `TestReadOutboxFollows`, `TestReadLedgerFollows`,
  `TestFollowLedgerPagesAndWaitsAtTheTip` (`usecase/follow_ledger_test.go`) for the poll;
  `TestSweeperRepumpsUnpumpedOutbox` (`runtime/node_test.go`) for the sweeper's repair.
- *What changed, 2026-11-13*: the push itself is cheaper and no longer grows with the session on
  SQLite (the figures are under READ-4; `docs/read-write.md` §4.6 has the table and the command
  that reproduces it), and a test asserts how the store finds the rows, so an index that stopped
  being used would fail it (`TestBacklogReadsSeekTheirRows`, `store/sqlite/backlog_plan_test.go`).
  The bound itself is unchanged: a failed push still waits for the sweeper.

#### READ-6. Contention is observable

How long a call waits for the SQLite store's lock apart from its work, who holds it, how many
wait; the backlog of entries not yet pushed; a push that fails; a tail that healed itself or
could not: each is readable or an event.

- *In plain words*: when watching makes the node slow, the node says where the time went.
- *In the TypeScript API*: nothing an author writes.
- *State*: **Verified** for the store's counters (pull request 85); **Tested** for the rest (pull
  request 94). A tail that healed says so (`tail_healed`: how many entries and why), and a gap it
  could not fill says so (`tail_gap`).
- *Verified by*: `store/sqlite/contention_test.go` (`TestContentionNamesTheHolderAndTheWaiters`);
  `runtime/storewait_test.go`; `runtime/backlog_visible_test.go`; `httpapi/tail_events_test.go`.

### History

| Date | Found | Harm | State |
|---|---|---|---|
| 2026-11-11 | The test harness's repeated ledger reads starved SQLite's commits | test stalls taken for a lost wake | the harness reads cheaply (pull request 35) |
| 2026-11-13 | A tail carries on silently when its stream lacks what was asked | a live view missing messages; the record intact | fixed 2026-11-13: a tail heals from the durable record (READ-2) |
| 2026-11-13 | An Agent2Agent stream began at the end of the task's cache and did not heal | an event lost to a trim; a task's earlier events pushed late sent as new, the task shown going back | fixed 2026-11-13: it heals, from the task's read (READ-2) |
| 2026-11-13 | An Agent2Agent push config began at the end of the task's cache | after a restart or an expiry, the task's whole history pushed to the receiver as new events | fixed 2026-11-13: it starts at the task's read (READ-2) |
| 2026-11-13 | A ledger follow's `step` frames page by commit time | a step skipped for good | fixed 2026-11-13: one cursor, a position; a page's steps are its rows' (READ-1) |
| 2026-11-13 | An outbox row written outside a turn gets no push | about 70 seconds, were it reached | not reached: every such write was listed, and only a kill, which has no route, leaves one; a test pins that a terminate does not (`docs/read-write.md` W7) |
| 2026-11-13 | A follower's read at the tip scans the session | 7 to 9 milliseconds at 9,000 positions, growing | open |
| 2026-11-13 | The store's read after every commit walked every session's outbox rows, and re-read every reply of a root no stream carries | 0.2 to 2 milliseconds a commit at 9,000 positions, growing | fixed 2026-11-13: two indexes and a read by actor; 0.1 milliseconds at any length |
| 2026-11-13 | The catalog, the directory, the secret store and the modules share SQLite's one connection without the store's lock | pool waits, not timed per call | a row in the backlog |

### Open

In order: the cost of a read at the tip (the pump's own read after a commit no longer grows with
the session on SQLite, since 2026-11-13, and a ledger page no longer reads its steps apart from
its rows: `docs/read-write.md` §4.6); taking reads off the store's lock. Then the explorer for
this part. The neighbour of READ-1, W8, was fixed on 2026-11-13; W7 turned out not to be
reached (READ-5).

## 6. Not yet begun

| Part | What it will assert |
|---|---|
| Ending a session: close, archive, purge | Nothing committed is lost before the archive holds it. Nothing runs after a close. A module's owed clean-up is made at least once. A failure at any point leaves a state the next attempt completes. |
| What a caller is shown is what it may do | CALL-5's table, for every listing and the act it offers. |
| Where an actor stops for a person | For each reason an actor parks, what the automatic answer is, by the owner's principle that the default path needs no one. Today an actor whose turn fails three times running parks (the retry limit, so that a broken actor does not thrash). |

## 7. The checks themselves

Found while doing the above, about the machinery and not the product:

- **The mutation sweep** (which breaks the code in small ways to see whether the tests notice) had
  failed every scheduled run for five weeks, each time for the runner and not for a result, and
  nobody was told. A run on a healthy machine on 2026-11-13 made 4,172 mutants of ten kernel and
  runtime files: 2,282 killed, and 160 that timed out and 8 that ran out of memory, counted as
  caught; 860 survived; 256 were on lines no test runs; 606 did not build. A score of 74%.
  `runtime/turn.go` and `runtime/node.go` were triaged first: every survivor sorted as
  equivalent, cosmetic, a missing assertion, untested behaviour or a possible defect, tests
  written for the groups that guard commits, leases, the retry and park rules and the watchdog,
  and two possible defects written down (a turn that runs past a stop when the read after the
  crossing commit fails; a negative `lifetime.maxRetries` that never parks).
  `docs/2026-11-12-report-mutation-triage-runtime.md` has the groups, the tests and what remains.
- **A cap's stop could be spent past** (found by the mutation sweep's triage; a defect of the
  product, the one row here that is not about the checks). The commit that crosses a stop
  parks the actor, but its answer does not say so: the turn learnt of it by reading the actor
  afterwards, and when that one read failed the turn ran its next step, which the store
  accepted on the parked actor, so a stop at 100 ended with 300 spent. Fixed in two layers: a
  failed read cuts the turn as the stop would (`TestAFailedReadAfterACrossingCommitCutsTheTurn`),
  and every store refuses a commit on a parked actor whose epoch has already committed a step,
  `conflict.cap_stopped`, which the turn ends on as a cut
  (`TestTheStoreRefusesACommitAfterTheCutWhenTheTurnMissedIt`; the contract scenario
  `CapStopRefusesTheCutEpochsNextCommit` in `domain/coordtest/meter.go`, on memory, SQLite and
  Postgres).
- **Tests that acted before the system had finished reacting** were the cause of every flaky
  kernel test of these days: tests that posted to an actor on seeing a turn end or a call
  return, while the actor was still giving up its lease or a watch was still closing. Each was
  fixed in the test by waiting for the fact; the harness is to gain helpers that cannot be used
  the wrong way. `docs/flakes.md` has each with its cause.
- **Embedded database servers left running** by tests that died are now registered and stopped
  by the next run.
- **Conflict markers** reached `main` once in a document; a check now fails a pull request that
  carries one.

## 8. What this report does not say

It covers the parts listed. The rule for what a step commits (the five things, together or not
at all) has been exercised by all of the above without a finding of its own, and the stores'
contract suites hold every store to one contract; neither has been through the three steps of
§2. Identity and access have their own designs and tests and are not part of this program. The
workspace engine's quality is its own repository's. A part not named here has been tested in the
ordinary way and no more.
