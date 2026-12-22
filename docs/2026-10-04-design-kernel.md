# Kernel design: step 1 of the refactor

**Design · built · written by the owner with Claude sessions.**

> **The gateway removed (2026-11-06).** The kernel's `Gateway` binding target is the
> root's stream (`BindingTarget.Stream`, `StreamBacklog`, `stream:<root>`), made for an
> exposed root only; the gateway the name came from is gone. The design that removed it
> is `docs/2026-11-06-design-exposure.md`: the session declaration (`bundle({ session: { roles,
> partition, exposed } })`) says how an app's sessions are made and which roots the
> outside reaches, each root's `.participants` is its gate, and the ingress carries the
> protocol and the outbound target. `docs/model.md` is the system as it is; the text
> below is the record as built.

> **Approved in outline, 2026-10-04.** The first step of reshaping the code to
> `docs/core-model.md`. It defines the kernel's boundary: the handler seam, the
> step, sending, bindings, the meter and labels. Nothing here is built. The
> owner's decisions are in §11. Build order: §12.

## 1. Scope

**In step 1**

- The handler seam: `receive(ledger, messages)`, with a ledger reader.
- The step: four slots, in every store and in the contract suite.
- Sending: to an address, or to the outbox. Addresses an actor holds.
- Bindings: one mechanism for child to parent, root to clients, and listeners.
- The meter and labels as the kernel's.
- The SDK inverted: `actor()` as the base, `agent()` on top of it.

**Not in step 1**

Memory, notes, artifacts and search keep working as they do today. They move
behind the resource interface in step 2. The loop's internals stay as they are,
except that its output maps onto the new step. Access middleware is step 4.

Existing behavior may break during the step. Git history is the safety net.

## 2. The handler seam

The seam exists today as `domain.Behavior` and `domain.Turn`. Its shape is right.
What changes is what crosses it.

Three words that are easy to blur:

| Word | What it is | How many |
|---|---|---|
| Behavior | The actor's function, `receive`. The kernel calls it. | Exactly one per actor |
| Hook | An optional callback that one implementation offers inside itself. `agent()` offers `beforeTurn` and `afterTurn`. | The kernel has none |
| Interception point | A fixed place where the core's middleware wraps a call | A short fixed list |

```go
// Behavior is what an actor does: the one function the kernel calls when
// messages are due. Every actor definition has exactly one. (The name is
// today's, and the actor model's.)
type Behavior interface {
    Receive(ctx context.Context, in Activation) (Turn, error)
}

// Turn is one activation. The kernel calls Step until the step says it is done,
// passing any messages the wake policy let in since the last step.
type Turn interface {
    Step(ctx context.Context, more []Message) (Step, error)
}

type Activation struct {
    Actor   ActorRef     // id, definition, parent, name, state, status
    Session SessionRef   // id, app, revision, partition, labels, the pinned definition
    Ledger  LedgerReader // this actor's own ledger
    Batch   []Message    // everything the wake policy delivered
    Meter   MeterView    // spent and caps, for this actor and its session
    Active  func()       // tells the watchdog the turn is alive
}
```

Compared with today's `TurnContext`: `Resume []TurnStep` goes, because a handler
that needs its unfinished turn reads the ledger. `Deltas` (the live stream) and
the derived identity stay as they are.

### The ledger reader

```go
type LedgerReader interface {
    Head() int64                       // index of the newest entry
    From(index int64) LedgerIterator   // forward, from any index
    Back(from int64) LedgerIterator    // backward, from any index
}

type Entry struct {
    Index int64      // this actor's own sequence, starting at 1
    Kind  EntryKind  // received | recorded | sent
    Step  StepRef    // epoch and step that committed it
    Body  json.RawMessage
    At    time.Time
}
```

An index is local to the actor. Today a position is session-wide, which is what
forces a reader to page through other actors' rows. A session-wide order is still
kept for operators and for fork.

A compaction resource (step 3) stores a summary and the index it reaches. An
agent asks it for both and reads `From(index)`.

## 3. The step

```go
type Step struct {
    Consumed []MessageID      // slot 1
    Recorded *Recorded        // slot 2: at most one result of a recorded call
    Send     []Send           // slot 3
    State    json.RawMessage  // slot 4: opaque to the kernel
    Status   Status           //         running | waiting | closing | closed
    Labels   map[string]string //        upserts on the session
    Meter    map[string]int64  //        added to named counters
    Done     bool             // the turn ends with this step
}

type Recorded struct {
    Kind string           // the implementation's own tag: "model", "tool", ...
    Body json.RawMessage  // opaque to the kernel
}

type Send struct {
    To      Address         // an actor; empty means the sender's own outbox
    Type    string          // e.g. "reply", "report", an app's own type
    Body    json.RawMessage
    At      time.Time       // later = a timer when To is the sender itself
    For     ParticipantRef       // outbox only: addressed to one participant, or to all
    Spawn   *ChildSpec      // set when this send creates a child
}
```

What the kernel checks at commit, in every store: the epoch fence; that each
`To` is an address the actor holds; the structural limits; the meter against its
caps. Nothing else.

Where a step's bytes go (2026-10-21, `docs/model.md` §2.12 "Fork"): the kernel's
tables are `session`, `agent`, `message`, `turn_step`, `outbox_event`,
`ledger_event`, `binding`, `ledger_origin`, `write_end`, `actor_ledger`,
`lifecycle_call` and `ledger_blob`. `Recorded` (the step's entries) and an outbox
send's `Body` are stored in `ledger_blob`, once per content (the SHA-256 of the bytes
as stored), written in the commit's transaction; `turn_step.entries_ref` and
`outbox_event.payload_ref` name them, and every read joins them back
(`turn_step_read`, `outbox_read` in the databases). A fork copies the refs and reads
its copies re-keyed (`session.fork_ids`, `fork_end`). Message and fact payloads,
notes, meter, state and modules stay inline. The session row also carries its kind (`session.kind`, `live` or `trial`, set at
creation or fork and never changed; `docs/model.md` §2.12 "Trials"), which the listing,
the partition's mode and the retention sweep read in the store.

What leaves today's `StepCommit`: `Phase`, `Cursors`, `Effects`, `TaskStatus`,
`Cost`, `Digest`. `Spawns`, `Outbox`, `Events` and `TerminateSubtrees` become
`Send`. `Labels` stays. `Cost` becomes `Meter`.

A parked actor is a status the kernel sets when a turn fails for good. It is not
something a step asks for.

## 4. Addresses

An actor row carries the set of addresses it holds: its own, its parent's, each
child's, and any its parent passed in the child's spec. This replaces `Peers` and
the `MayAddress` rule. A send to an address not held is refused at commit.

Spawning returns the child's address in the next activation's batch, as the
kernel's acknowledgement. A parent may hand that address to another child in a
message.

## 5. Bindings

Today's `Subscription` is already most of a binding: a source, kinds to match, a
cursor. Bindings generalize it and absorb the outbox pump and the child report.

```go
type Binding struct {
    ID       string
    Source   Source    // one actor, or an actor and its descendants, or a definition
    Types    []string  // outbox types to match; empty = all
    Target   Target    // an actor's inbox, or a Gateway
    Position int64     // delivered through this outbox index
}
```

| Made by | Binding |
|---|---|
| Spawn | The child's outbox to the parent's inbox. The child's spec names the types the parent wants; the default is its replies and its closing report. |
| The pinned definition | Each root's outbox to a `Gateway`, which is what clients read. (Arbor already calls the place where outside meets a root a gateway.) |
| A handler | `subscribe(source, types)`, allowed only for sources the actor holds an address for |

**Delivery.** After a commit, the binder matches new outbox entries against
bindings and inserts one message per match into the target inbox, keyed by
binding and outbox index so a repeat is a no-op. A `Gateway` is a stream an
outside listener resumes by index. Order is kept per source.

A store may do the match inside the commit. Postgres can do it as one
insert-select, which is the optimization worth having. The memory and SQLite
stores do it in Go. The contract suite pins the result, not the method.

This replaces `UnpumpedOutbox`, `MarkPumped`, `PeekTaps`, `ListSubscriptions`,
the cursors in a commit, the wiretap message kind and the child-report insert.

**Private lines.** An outbox entry addressed `For` one participant is delivered to
that participant's listeners only. This is the floor that makes a whisper safe
whatever the bundle's code does.

## 6. The wake policy

Unchanged in behavior. It stays one interface in the runtime, working on the
inbox: how long to linger, whether to claim, what to let in mid-turn. The
handler gets the batch it produces.

One simplification follows from bindings: "wait until every child has reported"
is today a special case in the policy that reads the agent's state. It becomes an
ordinary handler decision: the reports are messages, and the handler ends its
turn until the last arrives.

## 7. The meter, labels and limits

**The meter.** A step adds to named counters. The kernel keeps the sums on the
actor row and the session row and rolls an actor's spend up to its ancestors.
Counter names are not the kernel's business. The model gateway reports money and
tokens; the kernel itself counts steps.

**Caps are configured, not fixed.** A cap names a counter, a scope and one or
more thresholds, each with an action:

```go
type Cap struct {
    Counter    string       // "money", "tokens", "steps", ...
    Scope      CapScope     // actor | subtree | session
    Thresholds []Threshold
}

type Threshold struct {
    At     int64
    Action CapAction  // notify | refuse | stop
}
```

| Action | What the kernel does | Use |
|---|---|---|
| `notify` | Emits `cap_reached` on the actor's outbox and flags it in `Activation.Meter`. Refuses nothing. | A soft cap: pressure to wrap up, or a parent that takes over |
| `refuse` | Refuses any further recorded call that adds to that counter. Other steps go on. | The actor can still say it has run out |
| `stop` | Ends the turn after the step that reached it and holds the actor until the cap is raised. Tells the parent. | A hard cutoff |

A soft cap with a hard stop behind it is two thresholds on one cap. A forced
transfer is not a kernel feature: the parent hears `cap_reached` through its
binding and acts.

The crossing step is always committed. Its spend happened, and a model call's
cost is only known afterwards.

| Scope | Counts | Set in |
|---|---|---|
| Actor | That actor alone | The child's spec (its allowance, then its definition's `agents.<name>.caps`, pinned), or for a root the settings' `caps` then its definition's |
| Subtree | An actor and its descendants, through the roll-up | The same |
| Session | The whole forest: the global cap | The pinned definition (the settings' `caps`, the budget) |

Wider scopes (a partition, an app) would need a counter shared between sessions.
They are left out of step 1.

**Labels.** Upserted on the session row by a step. Indexed for finding sessions,
and stamped on telemetry as today.

**Deadlines** are timers and leases, as today: lifetime, idleness, a stalled
turn.

**Structural limits** are checked at commit: tree depth, children per actor,
inbox length.

## 8. Telemetry

Kernel spans: `arbor.kernel.claim`, `.receive`, `.step`, `.commit`, `.deliver`.
Facets as today, with `actor.id` beside `agent.id` during the change. Each
meter counter is exported as a metric. A handler's own spans nest under
`.step`.

## 9. The SDK

```ts
// The base: a function over state and a batch of messages.
export const counter = actor('counter', {
  state: { n: 0 },
  receive(ctx, batch) {
    ctx.state.n += batch.length;
    ctx.emit('count', { n: ctx.state.n });
  },
});

// A listener: what the RPG's chronicler is today, without an agent around it.
export const chronicler = actor('chronicler', {
  state: { lines: [] as string[] },
  async receive(ctx, batch) {
    for (const m of batch) if (m.type === 'reply') ctx.state.lines.push(m.body.text);
    if (batch.some((m) => m.type === 'evening_ended')) {
      const recap = await ctx.call('summarize', () => ctx.models.text(prompt(ctx.state.lines)));
      ctx.emit('recap', { text: recap });
    }
  },
});

// An agent is an actor whose receive is the loop.
export const table = agent('table', { instructions, tools, model: 'fast' });
```

The context an actor gets:

| Participant | Meaning |
|---|---|
| `ctx.state` | The actor's state, committed with each step |
| `ctx.ledger` | The reader |
| `ctx.send(to, type, body, { at })` | To an address |
| `ctx.emit(type, body, { for })` | To its own outbox |
| `ctx.call(name, fn)` | A recorded call: runs `fn`, commits the result, returns it. On replay of an unfinished turn it returns the recorded result without running `fn`. |
| `ctx.spawn(definition, input)` | Creates a child |
| `ctx.subscribe(source, types)` | Adds a binding |
| `ctx.setLabel(key, value)` | A session label |
| `ctx.sender` on a message | The principal and participant it came from |

`agent()` is written in terms of these. Its hooks (`beforeTurn`, `afterTurn`,
`onNewMessage`, `onModelFailure`) remain as the agent's own extension points.

## 10. How it is proved

- **Contract suite**, on memory, SQLite and Postgres: the four-slot commit; the
  epoch fence; a send to an address not held is refused; spawn by a plain actor;
  binding delivery exactly once per binding and index, across a crash; `For`
  delivery; meter sums and roll-up; a cap refused; label upsert and find;
  the reader from an arbitrary index; the session-wide order for operators.
- **Fault scenarios** for each new operation, as the rules in `CLAUDE.md` require.
- **Runtime tests** with the injected clock: batch delivery, mid-turn merge, a
  crash between steps resumes from the ledger.
- **Seeds:** 01 and 02 rewritten as plain actors; the rest run unchanged through
  `agent()`.

## 11. Decided (2026-10-04)

1. **Caps** are configurable thresholds with `notify`, `refuse` or `stop`, at
   actor, subtree and session scope (§7).
2. **Binding filters** match on types only. A receiver filters further in code.
   Revisit if delivery volume needs it. (Two exceptions since: a session source's
   roles, and a heard entry's heard kind, `heard:<kind>`, P2 pass 2026-11-09.)
3. **Ledger indexes:** each actor has its own sequence, encoded in the ledger,
   beside the session-wide order. Like a log's global offset and a consumer's
   own position.
4. **Names:** `Behavior` and `Receive`, `Step`, `Send`, `Binding`, `Gateway`,
   and `actor` for the basic unit with `agent` kept for the LLM case.

## 12. Build order within step 1

Each part ends with the gate green.

| Part | What | Depends on |
|---|---|---|
| 1a | Actor-local ledger indexes and the reader, in all three stores | Nothing. Additive. |
| 1b | The step: four slots, `Send`, addresses. Stores, procedures, contract suite, runtime, script host, the loop's output. | 1a |
| 1c | Bindings, replacing subscriptions, the outbox pump and the child report | 1b |
| 1d | The meter and caps, replacing spent and cap fields and the budget events | 1b |
| 1e | The SDK inverted: `actor()`, `ctx.send`, `ctx.emit`, `ctx.call`; seeds 01 and 02 as plain actors | 1b, 1c |

**Status, 1a (built 2026-10-04).** Each commit gives every row the agent owns
the next index of its own ledger (received, then recorded, then sent), kept in
an `actor_ledger` table on all three stores beside `Pos`, with the head on the
agent row. Readers: `domain.LedgerReader` (`Head`, `From`, `Back`) over
`CoordinationStore.ActorLedger`, bound to the turn as `TurnContext.Ledger`. The
loop reads its history through it. Deviations: within a commit, `Pos` now
follows the same order (consumptions before the step; before, the step came
first), so a fork at any position keeps each agent's index unbroken; a fork
keeps a consumption only with the step that made it; rows written outside a
step (`AppendEvents`, the terminate cascade, close notices, the outcome) take
no index. The old session-wide `domain.LedgerReader` is now `SessionLedger`.

**Status, 1b (built 2026-10-04).** One `domain.Step` (`Consumed`, `Recorded`,
`Send`, `State`, `Status`, `Labels`, `Done`; transitional `Cursors`, `Cost`,
`Phase`, `TaskStatus`) is what a behavior returns, what a checkpoint takes and
what `StepCommit` (the envelope `AgentID`, `Epoch`, `Step`, `Node` plus `Out`)
carries; `StepOutput`, `Spawn` and `TerminateSubtrees` are gone. Everything a
step sends is one ordered `[]Send`, the order of its ledger indexes: to an
actor (a spawn is a send with a `ChildSpec`; a terminate to a child closes its
subtree, the message the parent's indexed row, the grandchildren's the
kernel's), `ToOutside` (outbox rows), `ToNoOne` (event rows). Addresses:
`Agent.Granted` replaces `Peers` and `domain.Holds` replaces `MayAddress`; a
send or grant of an address not held is refused whole with
`conflict.not_addressable` in all three stores (Postgres `_holds` and a
set-based `commit_step` taking the sends as one jsonb array and the depth limit
from Go). The seam is `Behavior.Receive(ctx, Activation)` and `Turn.Step(ctx,
more)`. `Effects` went: crash history is the typed `turn_crashed` payload of
the marker step, read back from the agent's ledger; the loop's audit is logged
except the denials, which stay events. `Digest` went from the step: it rides
on the model response's item and is read with `domain.DigestOf`. Deviations:
`Send` also carries `ID` (a sender-chosen message id; the store makes one
otherwise) and a transitional `Idx` (the outbox stream id until 1c); a grant
at spawn is the spawn send's `Grant`, not a `ChildSpec` field; peer groups are
granted addresses (`@peers:<group>`, held by every participant, so a later sibling
joins by name) and the ranger holds `@session` (its definition's grant), which
also lets it write a root's outbox (`OutsideOf`, transitional); a terminate
sent to anyone but a child (or by the ranger) is an ordinary message;
`Activation.Resume` stays (the loop and the script host resume from it).

**Status, 1c (built 2026-10-04).** `domain.Binding` (`Source`: one actor,
with `Descendants` its subtree; every root instance of a `definition`; the
`forest` but one root's tree; the `session`'s own facts; `Types`; `Target`:
an actor or a `Gateway`; `Made`: spawn, definition, behavior; `Position`;
`StartNow` at creation, else the history is delivered at once) replaces
`Subscription`, its cursor, `Tap`, `PeekTaps`, `ListSubscriptions`,
`Step.Cursors`, the tap merge and tap candidacy in the runtime and the
stores, and the store's child-closed insert. Every store write that adds
entries (a commit, a kernel close, a participant joining, `AppendEvents`,
an instance opening) runs the binder in its own transaction: each new
outbox row, event row (`ToNoOne` is an entry `For: none`) and, transitional,
each message the source consumed (`Binding.Received`, for today's inbound
wiretap) is matched (`domain.MatchBinding`) and delivered to an actor as one
inbox message per (binding, entry) (`DeliveryMessage`, id
`bind:<binding>:<pos>`, unique; `Message.Via` names binding and entry), in
entry order, with a work notice. Memory and SQLite match in Go over the
positions the write allocated; Postgres in `_deliver`, one insert-select
over the entries past the position read at the start of the call (others'
committed entries in range re-deliver nothing: the id is unique; the
order is an ORDER BY in the subquery feeding `nextval`) and a `start_pos`
column a commit never moves. Spawn makes `spawn:<child>` (types
`ChildSpec.Report`, default `child_report`, `child_event`); a child's report
(`domain.ReportSend`, the script host's and echo's) and its `child_event`
notices (the runtime's, the kernel's close) are entries of its own outbox.
The definition makes each root's `gateway:<root>` (the store, with the
root), its wiretap module's binding (`"*"` is a forest source, an instanced
root's name a definition source, so a later instance needs no new row) and,
for a root admitting participants, a binding to the session's facts
(`participant_joined`, `_left`, `_identified`; `notifyRoots` is gone). A
behavior binds with `Step.Subscribe` (`domain.CheckSubscribe`: itself, a
source it holds, a child the same step spawns included). The pump remains for the Gateway only: the stream is the
ephemeral store, outside the transaction; `GatewayBacklog` and
`MarkDelivered` replace `UnpumpedOutbox` and `MarkPumped`, stream ids are
`{pos}-0`, so `Send.Idx`, `OutboxEvent.Idx` and `RangerOutboxIdxBase` are
gone; an entry `For` one participant or role reaches only listeners it admits
(`domain.ListenerAdmits`, at the SSE edge). Fork copies bindings with
positions mapped and re-keys deliveries. Until 1e reads deliveries itself,
the runtime presents them to today's behaviors as before
(`domain.Presented`: wiretap, child_report, client_event). Deviations:
`Received` keeps the chronicler hearing the players (the model has no
binding over what an actor received); bindings match on type only, so a
root admitting any role now hears every role's joins (it filtered by role
before); a child has no Gateway (only roots are tailed by clients); the
participant ledger read does not filter by `For` yet (`LedgerEntry` carries
none).

**Status, 1e (built 2026-10-04).** `actor(name, { state, receive })` is the
SDK's base unit (`sdk/src/actor.ts`, `actorRuntime.ts`): its ctx is
`state` (committed with each step), `ledger` (`head`, `from`, `back`, read
with `for await`; the build lowers async iteration for the sandbox),
`send(to, type, body, { at, in })`, `emit(type, body, { for })`,
`call(name, fn)`, `spawn(definition, input, { name, summary, addresses,
wants })`, `subscribe(source, types)`, `setLabel`, `self`, `parent`, and
on each message `type`, `body`, `from`, `sender` (`actor`, `participant` with
its role, or `outside`) and, for a delivery, `via` (the binding's maker and
entry); `.notes()`, `.artifacts()`, `.subagents()`, `.labels()`, `.wake()`,
`.wiretap()`, `.clientEvents()`, `.participants()`, `.instance()` work as on
an agent, and `.receive(fn)` gives the receive typed by them. `agent()` is
the same definition core with `handler: loopReceive`: its receive is the
loop with its hooks around it, unchanged for every existing bundle. The
manifest's `AgentDef.Kind` (`actor`; absent reads as agent) is validated by
`ParseManifest` (an actor carries no instructions, model, defaults, skills,
or tools/context/docs/ranger module); the activation's `kind` must agree.
The script host runs an actor's receive once per turn (`script/actor.go`;
lifecycle as an agent's: running after the boot, closing then closed on a
terminate), presents a binding's delivery as the entry itself
(`script.Delivered` undoes `domain.Presented`), refuses a send, grant or
subscription to an address not held where it is made, journals nothing
for its emits, and keeps an actor child's own emit types on its outbox
(its reply stays a report). `ctx.call` records through `Checkpoint` with
the new `CheckpointOpts.Call`, which commits under every commit policy; a
resumed turn reads the recorded results from `Resume` and the batch the
unfinished turn had from the actor's own ledger, so `receive` runs again
over the same batch and the call returns its result without running.
Lint: `actors/call-in-parallel`. Seeds 01 and 02 are plain actors; the RPG
chronicler is an actor that also says the evening's opening line, so the
table (an agent) no longer starts its history with an assistant turn (the
RPG app's feed shows the chronicler's replies on the table's line).
Deviations: the Go host still drives an agent in phases (boot, turn,
terminate) around the loop host op; one `receive` for both is step 3.
`wants` maps `reply` to `child_report` (a child's reply rides as its
report, an agent child's other types are still wrapped in it); without
`wants` the default spawn binding delivers an actor child's replies, not its
other types.

**Status, 1d (built 2026-10-04).** `Step.Meter` (`domain.Meter`, named
counters) replaces `Step.Cost`; a commit adds it plus the kernel's own
`steps` (`Step.Committed`) to the step row, the agent's `Meter`, the
`Subtree` sums of the agent and every ancestor, and the session's `Meter`,
in its transaction on all three stores (memory and SQLite in Go under their
one writer; Postgres in `commit_step`, which now locks the session row
before the agent's, so commits of one session serialize on the sums and a
child's roll-up never meets its parent's terminate in the other order).
`domain.Cap {Counter, Scope, Thresholds [{At, Action}]}` lives on the agent
row (actor and subtree caps: a child's from its spawn row, a root's from
the settings) and the session row (session caps). The commit evaluates the
caps of the agent, its own subtree, each ancestor's subtree nearest first,
then the session (`domain.Crossings`; Postgres `_cap_crossings`, same
order) and writes, after the step's own sends, one `cap_reached {counter,
scope, actor, at, spent, action}` per threshold newly reached, to no participant
(`ToNoOne`), which the spawn binding delivers (`cap_reached` joins
`DefaultReportTypes`); a `stop` reached by a commit that adds to its counter
holds a running agent: status parked with a `park` fact, reason
`cap_reached` (`domain.HoldSends`). The crossing step is always committed.
`Activation.Meter` (`*domain.MeterView`: the rows at the claim, the
ancestors read by id, plus what the turn stages) answers `Allows(counters)`
(`conflict.cap_refused` on a reached refuse or stop), `Spent`, `Reached`,
`Headroom`. The loop asks it before every model call (exit `cap_refused`)
and tool call (a refused result); the script host before `ctx.llm.text`
and before a `ctx.call(name, fn, { meter })` that declares counters, whose
counts commit with the result. After a commit that may reach a stop the
runtime reads the row back; held, the turn ends after that step with an
empty final one (`stopFinal`; a checkpoint returns `conflict.turn_final`).
The runtime's per-turn `max_steps` publishes `cap_reached {counter: steps,
scope: actor, action: stop, turn: true}` on its forced final step (a
root's limit is no longer silent; a child's parent also still gets its
`child_event`). `CoordinationStore.SetCaps` (and `PUT /v1/apps/{app}/sessions/{id}/caps`,
admin:write, `usecase.SetCaps`) replaces a row's caps; raising a stop
leaves an unpark (by `cap`) for each agent it no longer holds.
`telemetry.Metrics.Metered` exports each counter as `arbor.meter.<name>`.
Counters: `steps` is `domain`'s kernel; the cost counters (`cost_micros`,
`model_micros`, `tool_micros`, `model_calls`, `tool_calls`,
`unpriced_calls`, `tokens_in`, `tokens_out`, `tokens_cache_read`,
`tokens_cache_write`, `domain.ModelMeter`, `domain.ToolMeter`) are the cost
record's, in `domain/cost.go` beside `Cost` and `Usage`: the loop, the
script host and the budget's translation in `usecase` all name them, and
`domain` is the one package all three may import. Budget settings as caps
(`BudgetConfig.Caps`, pinned at creation with the pool in
`params.budget.session_micros`): one session cap on `cost_micros` with
`notify` at the soft line (conserve) and the wrap line (wrap_up), the pool
as `refuse` under `on_exhausted: refuse` (the door, the loop and
`ctx.llm.text` refuse) and `notify` under `finish` (the loop's one last
call, tools off), and `notify` one past the pool plus the overage (the
breach, which was `budget_exceeded`); the loop reads its modes from the
same lines on its view (`BudgetConfig.ModeOf`). A template's `cap_micros`
is a subtree `refuse` on `cost_micros` (`AllowanceCap`; no clamp: a child's
spend counts against every ancestor's allowance). Settings take `caps` too
(session caps pinned on the session, actor and subtree caps on each root).
`budget_denied` and `budget_lever` are the loop's own entries;
`budget_exceeded` is gone. `ReadCosts` reads the rows (`own` from `Meter`,
`inclusive` from `Subtree`) and adds `meter`, `subtree`, `caps`; agent and
session reads carry `meter`, `subtree` (an agent's) and `caps`, and the
session read `budget_micros` (now derived), to a ledger reader only
(`domain.Caller.ReadsLedger`: an operator, a service, a role granted
`ledger.read`; since 2026-10-05 anyone else reads none of them, the sessions
listing with `?mine=true` included); the `spent_micros` and `cap_micros`
aliases are gone (2026-10-04); a ledger step adds `meter` and
keeps `cost`, read from the meter and the entries (`domain.CallsOf`: a
model response's item now carries its exchange ref, a tool result's its
cost). Deviations: the per-call record left the kernel; what no item
records is named by a `loop.cost_call` note on the step (P2 pass,
2026-11-09: a cut call, an extension's `ctx.cost` outside a tool call;
a hook's `ctx.llm.text` was already named by its host entry), read with the
items by `domain.StepCallsOf`; the `inclusive` spend counts
descendants a participant may not see; the meter view sees siblings' spend
as of the claim (a refusal can come one call late); SQLite and Postgres
sums start from zero on a database from before.

**Status, step 2 part 2b (built 2026-10-04; docs/2026-10-04-design-resource.md §8).**
Memory left the kernel: the ledger records nothing for a note, and the
state-snapshot machinery that bounded its rebuild is gone with the
`memory_*`, `note_*` and `state_snapshot` events, `AppNotes` on the
`CoordinationStore` and the ephemeral note boards. `usecase.SessionLifecycle.Forked`
carries the fork's actor ids (a module whose state names actors renames
them, `module.ActorForker`).

**Status, 2c (built 2026-10-04; docs/2026-10-04-design-resource.md §8).** Named
artifacts left the kernel: `NamedArtifacts` is off `CoordinationStore` (its
table and procedure dropped, its `coordtest` scenarios moved to the
artifacts module's `storetest`), and `usecase.Artifacts`, the four doors'
routes, `loop/artifacts.go`, `script/artifacts.go` and
`domain/named_artifact.go` are gone. Two kernel seams were added for any
module: `domain.StepCall` (the loop's tool handle: `Emit` an entry For none
with the call's result, `State`/`UpdateState` of the actor's own key, which
a checkpoint now commits as `Step.State`, forcing the commit, and
`JournalAs`), and `Activation.Checkpoint` honoring `State`. A module's
`ActorScope` carries the actor's definition configuration (`Modules`) and
its key of the state (`State`); `CallInfo` carries `Emit`, `State`,
`UpdateState`, `Journal`. Deviation: pins no longer replay from the
journal; they commit with the pin's own call.

**Status, step 3 parts 3a and 3b (built 2026-10-04; docs/2026-10-04-design-agent.md §4).**
An agent runs through one `receive` like any actor: the phased script-host
turn, `Step.Phase`, `Agent.Phase` and `Activation.Resume` are gone (a behavior
reads its unfinished turn with `domain.UnfinishedTurn`; `Claim.Resume` stays
the runtime's). The loop's state is `domain.AgentState` under one key of the
agent's state, committed with the step that changes it; `FoldSkills` and
`LatestLedgerEvent` are gone; `Step.TaskStatus` and the row's summary and
task-status columns are gone from the kernel, status being an emitted
`status` entry plus the agent's state, read through `domain.StatusOf`.
Deviations are listed there.


**Status, step 4 part 4a (built 2026-10-04; docs/2026-10-04-design-access.md §5).**
One `domain.Caller` (identity, kind operator/service/participant/outsider, the
participant and its role's module grants, the scope, `Acting`, the session it
was resolved against) is resolved once per request by the edge
(`usecase.Callers`: `Session`, `App`, `Resolve` for module routes; the
`as=` `Session` first took is gone: delegation is the
`X-Arbor-On-Behalf-Of` header, docs/2026-10-04-design-access.md §4 "Decided" 2) and
handed explicitly to every session use case
(`Do(ctx, caller, …)`); the route table declares access for every route
(`httpapi.Access`: operators, participant with actions, anyone with a scope,
module, public; `When` variants for `?mine=` and a publishing build) and a
route without one does not build. The participant read filter is one seam,
`Caller.ReadFilter`. Fixed: park and retry causes reached participants; invite
codes stored in clear (now `code_hash` on all three stores; existing
invites are invalidated); `arbor run` wrote to the stores; a participant's
session read carried the pinned definition (D7). Deviations: an operator
reads every actor but posts, tails and ends only where the session grants
it (a service reaches everything); `CreateSession` builds its app caller
from the identity in ctx (an app caller needs no store); admin-class scopes
no longer make a caller an operator for sessions or modules (only
`sessions:read_all` does).

**Status, step 4 parts 4b and 4c (built 2026-10-04; docs/2026-10-04-design-access.md §5).**
A participant reads the outbox, never the ledger: `CoordinationStore.OutsideSince`
(three stores, Postgres `outside_since`, `coordtest` scenarios) is the
session's exchange with the outside from any position (the Gateway's
durable rows, delivered or not, never For none; posts from outside; the
participant facts), read through `usecase.ReadOutbox` (audience admission,
call_waiting without arguments for who may not answer) at `GET
/v1/apps/{app}/sessions/{id}/outbox` (paged by position; `?follow=true` continues it,
and a root's tail continues its Gateway at `{pos}-0`). The ledger, its
follow, logs, exchanges and costs are a ledger reader's: operators, services,
or a role granted `ledger.read` (`domain.ActionLedgerRead`, the module
actions' vocabulary; `ledger` is the kernel's grant namespace); the route
table declares them so. The participant allowlist over the ledger is
deleted; `domain.StepCall.EmitFor` lets a tool emit an entry with an
audience (the RPG roll). Roles: `domain.Seats` is the one seam for join,
leave, identify and open roles; the stores keep the atomic seat count and
one seat per subject. Delegation: `as=` and `Caller.ActFor` are gone;
`auth.Delegation` wraps every node's chain and turns a service's (or a
`--dev` operator's) credentials plus `X-Arbor-On-Behalf-Of` into the
person's identity with `Identity.Actor`, stamped as `posted_by`;
`domain.Delegated` is the in-process constructor. `Identity.Ext` carries
typed data for middleware, never persisted, logged or exported. Words:
`member` became `participant` in code (`CallerParticipant`, `Caller.Participant`,
the `participant` route class). Deviations: costs moved with the journal;
the outbox read includes participant facts; the stored `member:<pid>`
audience form and the SDK's `principal: 'member'` predate 4a and stay.

**Status, step 3 part 3d (built 2026-10-04; docs/2026-10-04-design-agent.md §4).** The
kernel knows nothing of the loop. A step commits the actor's projection
(`Step.Projection`, opaque, on the actor row: `agent.projection` on all three
stores, `commit_step` takes `p_projection`; nil keeps the previous one) and
typed notes beside its recorded items (`Step.Notes`, `domain.Note{Type,
Body}`, `turn_step.notes`, `p_notes`; read back on `TurnStep.Notes` through
`LedgerSince`, the steps reads and the actor ledger reader; the kernel matches
and delivers nothing from them). The wake policy reads the inbox and the row,
never the state: `JoinOf`/`HeldOf`, `joinMet`, `HeldHolds` and the state's
deadline cuts in `idleFor` are gone (a join's and a held call's timeout wakes
are inbox timers like any other); an answer or a timeout wake lingers not at
all, read off the message (`domain.IsHeldCallMessage`). `domain.Presented` is
gone: every behavior gets a delivery as the entry itself, and a wake config's
`on: ['wiretap' | 'client_event']` matches a definition binding's delivery or
a session fact (`domain.WakeKindMatches`). `Binding.Received` is gone (the
column, the binder's received entries, its contract scenario): an agent emits
what it heard (`heard` entries, `domain.TypeHeard`). The runtime no longer
clears held calls on close (the SDK's agent host does). Deviations:
`receiving` was the lease, so an idle resident still holding its lease read as
receiving (fixed in the 2026-11-04 defect pass: the lease and a turn open, the
claim's epoch above the row's `final_epoch`); `CoordinationStore.LedgerEvents` stays (callers: `usecase/parks.go`
for park facts, `domain.SessionEvents` for the loop's reads of the kernel's
`fork` and `spawn` facts).

**Status, step 3 part 3c (built 2026-10-04; docs/2026-10-04-design-agent.md §2, §4).**
The loop is a pipeline: one ordered table of stages (`loop/pipeline.go`,
copied in docs/2026-10-04-design-agent.md §2 and pinned to it by
`TestThePipelineIsTheDocumentedOrder`), each stage a function in its
feature's file, and one step builder (`loop/builder.go`) whose `commit` is
the only caller of `Activation.Checkpoint`. Strictly behavior-preserving: no
test assertion changed, and nothing outside `loop/` changed. The turn object
went from 57 fields to 16 and its longest function from 228 lines to 118.
Deviations: the redirect, the resume rule's re-execution, the held calls'
answering, a tool call's metering and the response's holds stay inline at
their exact places (docs/2026-10-04-design-agent.md §4 says why); methods on the turn
went only from 179 to 174, since the features' tools and helpers are still
its methods.

**Status, step 5 part 5a (built 2026-10-04; docs/2026-10-04-design-catalog.md §5).**
`domain.CoordinationStore` is the union of ten interfaces (`Sessions`,
`Actors`, `Participants`, `Inbox`, `Bindings`, `Claims`, `Steps`, `Ledger`,
`Catalog`, `Directory`), every one of its 65 methods in exactly one, with
signatures unchanged. Only the root package, the stores, `domain/coordtest`
and `arbortest` name the union in a field or parameter
(`TestCoordinationStoreOnlyAtTheRoot`); every use case, the runtime
(`runtime.Store`, seven of the eight), the edge's defaults and the root's
module host and definition lookup take the interfaces they use. The
contract suite is one `coordtest.Group` per interface (subtests
`<Interface>/<Scenario>`), each also run on a value holding only its group's
type. Behavior-preserving: no test assertion changed. Deviations:
`domain.Identities` is renamed `Directory`; `Prompts` and `ActorLedgers` stay
as the sub-interfaces `Catalog` and `Ledger` embed; three use cases lost a
`Coord` they never read (`GetExchange`, `ReadLogs`, `ListParticipants`).

**Status, step 5 parts 5e and 5d (built 2026-10-04; docs/2026-10-04-design-catalog.md
§5).** 5e: `Sessions.DeleteSession` removes a closed session and every row
it owns in one transaction per store (Postgres `delete_session`), refusing
an open one with `conflict.session_open` and answering `false` for none;
`usecase.DeleteSession` removes the session's ephemeral keys first and its
blobs after, and tells the modules (`SessionDeleted`; a failure is logged
and retried on the sweep, not recorded on the gone ledger);
`DELETE /v1/admin/sessions/{id}`, `arbor admin session delete`, the
console's Delete on a closed session; `retention.closed_sessions` applied
by the node's sweeper (`runtime.Retention`). Deviation: the route is under
`/v1/admin`, since `DELETE /v1/apps/{app}/sessions/{id}` is terminate. 5d: the
settings schema, requirement and revision checks, declaration diff and
prompt records went to `catalog`, the environment lookup to `secrets`, the
metric samples to `telemetry`, and domain's exported variables became
functions; the item codec, the vendor base URLs and `AppSettings` stay
(a cycle or a behavior change; reasons in the code).

**Status, test coverage (built 2026-10-04).** An audit by package and by feature, then
the missing tests, none of them in the kernel's stores (whose stress test is its own
part). End-to-end scenarios (`scenario_*_test.go`) run the same stories on memory,
SQLite and Postgres: a park on an unreachable model, its retry wake, a final park and
an operator's unpark; each cap action, the parent hearing it and a raise releasing a
stopped actor; invites with a concurrent redeem and a revocation; delegation by header
with its audit trail; the outbox rebuilt from zero in pages, resumed and followed, never
showing another participant's whisper; retention through the sweeper; a fork with both
modules outliving its origin; a tool panic and its retry; three joined children
reporting apart (passes ask the model nothing); the SDK's actor behaviors; and two nodes
on one Postgres, the second continuing a crashed turn from code by digest. The floors
matrix (`tests/floors/floors_matrix_test.go`) checks every route, method and caller kind against the
route's declared access and the read floors on all three stores; a fault sweep
(`tests/faults/faults_sweep_test.go`) fails each store call of each writing use case in turn; property
tests cover model-config credential scoping, the caller's rules, merge patch, schema
checks and the leak guard; the console's mappers are tested over fixtures a Go test
captures from a real node and checks for drift. Fixed on the way: `jsonschema.Check`
accepted a `required` that `additionalProperties: false` forbids without `properties`;
the Costs pane ordered LLM calls by epoch across agents; the SDK documented a repeated
memory call id as answering `written: false` (it answers what its first call did).
Deviations: the gaps found and not fixed are in `docs/tasks.md` ("Found by the coverage
audit"), each pinned by the test named there.
