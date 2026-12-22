# The core model against today's code

**Note · stands · written by the owner with Claude sessions.**

> **Draft, 2026-10-04.** Companion to `docs/core-model.md`. It places what exists
> today against the model, so we can see what stays, what moves and what goes.
> Counts are from the code at `bf64f0a`, before the refactor; the names of the layers
> have since changed (`docs/core-model.md`).

Verdicts used below:

- **Keep**: already fits the model.
- **Reshape**: the idea stays, the form changes.
- **Move**: leaves the kernel for the standard library, a resource, middleware or the catalog.
- **Delete**: no longer needed under the model.

## 1. The kernel

### 1.1 The step commit: 21 fields become an envelope and 4 slots

`domain.StepCommit` today, field by field.

| Field | Verdict | Where it lands |
|---|---|---|
| `AgentID`, `Epoch`, `Step`, `Node` | Keep | The envelope: which actor, which claim, which step |
| `Processed` | Keep | Slot 1: the messages consumed |
| `Entries` | Keep | Slot 2: the result of a recorded call. Opaque to the kernel. |
| `Messages` | Keep | Slot 3: sent to another actor |
| `Spawns` | Reshape | Slot 3: a message that creates a child |
| `Outbox` | Keep | Slot 3: sent outside |
| `Events` | Reshape | Slot 3: sent to no one; delivered to subscribers |
| `TerminateSubtrees` | Reshape | Slot 3: a terminate message to children |
| `State`, `Status`, `Final` | Keep | Slot 4: the actor's new state and status |
| `Phase` | Move | Part of the actor's own state; a script-host idea |
| `Cursors` | Delete | Subscription cursors go when events arrive as inbox messages |
| `Effects` | Delete | Free-form JSON the runtime reads by a `"note"` string for crash history. Crash history becomes typed status. |
| `Labels` | Keep | Slot 4: session labels are the kernel's (decided 2026-10-04) |
| `TaskStatus` | Move | A status an agent publishes: an event |
| `Cost` | Reshape | Slot 4: a generic meter of named counters (decided 2026-10-04) |
| `Digest` | Delete | A read-model summary; derived from the entries |

The same set is copied through about seven structs today (`StepCommit`,
`StepOutput`, `CheckpointOpts`, `LoopResult`, the loop's `stage` and
`callEffects`, the script host's `effects`). One type carries the four slots end
to end.

### 1.2 Messages: 11 kinds become one message with a sender, an addressee and a due time

| Kind today | Verdict | Under the model |
|---|---|---|
| `boot`, `terminate`, `unpark` | Keep | Lifecycle messages the kernel itself sends |
| `wake` | Keep | A message to itself, later |
| `user_msg`, `client_event` | Reshape | A message from outside. The kind is the implementation's convention. |
| `child_report`, `child_event`, `peer_msg` | Reshape | A message from another actor. Same. |
| `wiretap` | Reshape | An event delivered to a subscriber |
| `note` | Move | The memory resource notifying a subscriber |

Held calls need no kind of their own: a request is a message sent outside, the
answer is a message from outside (today a `client_event`).

### 1.3 Events: 47 kinds, 10 of them the kernel's

| Group | Count | Kinds | Verdict |
|---|---|---|---|
| Kernel lifecycle | 10 | `spawn`, `park`, `unpark`, `turn_crashed`, `fork`, `forked`, `instance_opened`, `participant_joined`, `participant_left`, `participant_identified` | Keep: the kernel publishes them |
| Loop internals | 12 | `context_compacted`, `tools_changed`, `skill_loaded`, `skill_unloaded`, `artifact_pinned`, `artifact_unpinned`, `max_steps`, `redirect`, `interrupt`, `model_failure`, `state_snapshot`, `fork_replayed` | Move: recorded calls or agent state. `state_snapshot` is deleted. |
| Resource facts | 8 | `memory_write`, `memory_evict`, `memory_inherited`, `memory_extracted`, `note_write`, `note_delete`, `artifact_written`, `artifact_deleted` | Move: the resource publishes them |
| Held calls | 7 | `approval_requested`, `approval_granted`, `approval_denied`, `approval_timed_out`, `call_requested`, `call_answered`, `call_timed_out` | Move: the loop's; they are messages |
| Middleware facts | 7 | `budget_denied`, `budget_lever`, `budget_exceeded`, `guardrail_block`, `guardrail_warn`, `guardrail_cycle`, `guardrail_leaked_call` | Move: middleware publishes them |
| Published by an agent or app | 3 | `status`, `ranger.diagnosis`, `ranger.action` (and app kinds such as the RPG's roll) | Keep as events; not kernel-defined |

Delivery changes for all of them: today a reader follows the ledger by cursor
(`PeekTaps`, `ListSubscriptions`, the `Cursors` in a commit, the edge's follower).
Under the model a publish is fanned out to each subscriber as a message.

### 1.4 The actor row and the session row

Of the agent row's 27 fields:

| Verdict | Fields |
|---|---|
| Keep (kernel) | `ID`, `SessionID`, `ParentID`, `Path`, `DefinitionURN`, `Name`, `InstanceKey`, `Status`, `State`, `Epoch`, `LeaseHolder`, `LeaseExpiresAt`, `LastTurnAt`, `TurnCount`, `FailedTurns`, `MaxLifetimeAt`, `Idle`, `CreatedAt`, `ClosedAt` |
| Move (definition) | `Modules`, `Peers`, `StateRelease` |
| Move (agent implementation) | `Phase`, `Summary`, `TaskStatus` |
| Move (metering) | `SpentMicros`, `CapMicros` |

`State` carries eight platform-reserved keys today (`held`, `approval`, `join`,
`children`, `artifacts`, `snapshot`, `skills`, `tools`). All eight are the agent
implementation's. The kernel treats state as opaque.

Of the session row's 17 fields: `ID`, `ExternalID`, `EntryAgent`, `App`,
`Revision`, `Partition`, `Status`, `Participants` (as members), `CreatedAt`,
`ClosedAt` and `ForkedFrom` are the kernel's. `Params` is the pinned definition.
`Grants` is access data. `Labels` is tension 2. `SpentMicros` and `BudgetMicros`
are metering. `BundleVersion` is legacy and goes.

### 1.5 What already fits and does not change

- Claims, leases and epoch fencing.
- One fenced commit per step, with its fault tests.
- The wake policy (`runtime.WakePolicy`: linger, claim, merge mid-turn). It is
  already the runtime's; the model makes it the kernel's by name.
- The three engines composed only in the root package, enforced by a test.

## 2. The standard library

| Today | Verdict | Under the model |
|---|---|---|
| **The loop** (`loop.Engine`, reached as a host operation from inside a hook-driven agent) | Reshape | The `receive` of an agent-style actor. Its `run` object (54 fields, 187 methods) becomes a pipeline with fixed stages. |
| **Hooks that short-circuit the loop** (the RPG chronicler, the boot line, seed 02) | Reshape | Plain actors. `actor()` is the SDK's base; `agent()` builds on it. |
| **Compaction** (`context_compacted`, a summary in the journal) | Keep | The compactor: a recorded summary the agent reads back to |
| **Snapshots** (`state_snapshot`, `LatestLedgerEvent`, `ReadAgentFold`, `loop.snapshot_every`) | Delete | Built to bound folds of memory, notes, skills and pins from session events. With those out of the ledger there is nothing to bound. |
| **Working memory** (`remember`, `recall`, `memory_*` events, an index in the ephemeral store, `FoldMemory`) | Move | The memory resource, narrowest scope |
| **Notes** (two-axis scopes, boards in the ephemeral store rebuilt from the ledger, durable rows for partition and app) | Move | The same memory resource. Scope is a filter. Three write paths become one. |
| **Named artifacts** (index of 5 store methods, version rows, blobs, two doors) | Move | A resource. Closest to the model already. Writes become idempotent on the call id; its events are its own. Pins become agent state. |
| **Search and docs** (an index held per process) | Move | A resource, or a facility of the artifact resource |
| **Skills** | Reshape | The loaded set is agent state; skill bodies come from the definition |
| **Tools** (35 built in, the call handle, tool sources) | Keep | A tool is a recorded call a model can choose |
| **Held calls** (`held` in state, 7 events, `call_waiting`, answers as messages) | Reshape | Entirely the loop's. The kernel sees a message out and a message in. |
| **Subagents** (`spawn`, `join`, `close`, `send`, `broadcast`; a second spawn path in the script host with different rules) | Reshape | Spawn is the kernel's message. The loop adds the conveniences. The duplicate path goes. |
| **Model gateway and adapters** | Keep | Already contained; the loop never branches on a vendor |
| **Ranger** | Keep | A ledger watcher for agent-style actors |
| **Taps and wiretaps** | Reshape | Event subscriptions |
| **Fork and replay** | Reshape | The kernel copies the ledger; each resource decides what the fork sees |
| **Script host** (4 sync host functions, 13 async operations, 13 effect kinds) | Reshape | The handler runtime: `receive(ledger, messages)` and a context offering send, publish, recorded call and state, plus whatever resources the bundle declared |
| **Host modules** (`http`, `wake`, `wiretap`, `lifetime`, `artifacts`, `context`, `docs`, `notes`, `ranger`, `report`, `subagents`, `tools`) | Reshape | The half-built form of "the bundle declares what it uses" |

## 3. Middleware

| Today | Verdict | Under the model |
|---|---|---|
| About 30 caller helpers across `domain`, `usecase` and `httpapi` | Reshape | One caller value per request; every permission question is a method on it |
| The participant read filter, applied per route by about 7 helpers | Reshape | One outbound seam. Much of it disappears with the ledger private and events pub/sub. |
| Roles, seats, join rules, admission (`participant.go`, `admit.go`), `as` | Move | Bundle declarations enforced at the edge. The kernel keeps participant and label. *(Built in step 4c: `domain.Seats`; `as` became a delegation authenticator.)* |
| Guardrail rules, cycle detection, the leaked-call guard, max steps | Move | Loop interception points: before a tool call, after a reply |
| Budgets and cost (`StepCost`, spent and cap on agent and session, levers, `on_exhausted`) | Move | Metering. See tension 1. |
| Rate limits, breakers, quota handling | Keep | Already in the model gateway |
| Telemetry | Keep | Already cross-cutting |

## 4. The catalog and the directory

The coordination store's 73 methods fall on the lines the model draws:

| Side | Methods | Groups |
|---|---|---|
| Kernel | 35 | sessions and agents 8, participants 3, messages and subscriptions 4, claims 4, commit and steps 4, teardown 4, ledger reads 4, outbox 2, watches 2 |
| Catalog | 24 | builds, releases and revisions 9, legacy bundles 3, pointers 3, settings 2, prompts 7 |
| Directory | 6 | identities and invites |
| Resources | 8 | durable notes 3, named artifacts 5 |

The kernel's 35 shrink further: subscription cursors, cost reads and the
snapshot read go with the changes above. The final interface cut waits until the
model is settled.

One dependency runs the wrong way today: the engine reads the catalog while it
runs (`GetBundle` from nine use cases, the root package and the script host).
Under the model a session carries its pinned definition and the kernel never
asks the catalog anything.

The ephemeral store holds three things that are not rebuildable (the price
sheet, fleet tunables, agent scratch). The first two are configuration and move
to the catalog. Scratch becomes actor state or a resource.

## 5. What gets deleted

- The snapshot machinery, and the folds it bounded (`FoldMemory`, `FoldSkills`,
  `FoldPins`, the note-board restore).
- Seven fields from the step commit (`Phase`, `Cursors`, `Effects`, `Labels`,
  `TaskStatus`, `Cost`, `Digest`), and the copies of it in six other structs.
- About 37 event kinds as kernel concepts.
- Subscription cursors and the two ledger followers.
- The second spawn path, two of three note write paths, the second working-memory
  validation.
- The legacy bundle rows and the v1 `audiences` and `grants` fallback.
- The pattern of an agent with a hook that switches the loop off.

## 6. Tensions, and how each was settled (2026-10-04)

Settled in conversation after this mapping was written:

- **1, budgets:** the meter is core and exact; pricing and policy stay outside.
- **2, labels:** core; an actor may update them from a step.
- **3, memory:** accepted; it brings its own storage and a fork rule.
- **4, events:** bindings carry outboxes to inboxes (`docs/2026-10-04-design-kernel.md` §5).
- **5, the ledger:** a reader that starts at any index.
- **6, rules in procedures:** kernel operations may be native to a store, proven
  by the contract suite; features never are. Step 6 of the order below is dropped.
- **7, the RPG feed:** it will be rewritten on bindings.

The tensions as first written:

1. **Budgets need exact accounting; middleware owns no kernel state.** Today a
   cap holds exactly because spend commits with the step. Options: the commit
   carries one generic meter per step, or spend becomes a fold that can overshoot
   by one step.
2. **Session labels.** An agent sets them and telemetry reads them. A fifth thing
   in the commit, a published event the session folds, or a resource?
3. **Memory loses the free rebuild.** As a resource it needs durable storage of
   its own and a fork rule. The ledger no longer restores it.
4. **Events as inbox messages.** Fan-out cost with many subscribers, ordering,
   and how an outside listener resumes.
5. **`receive` gets the ledger.** For a long-lived actor it must be a reader, not
   the whole ledger in memory.
6. **Kernel rules live in Postgres procedures.** `commit_step` is 242 lines of
   plpgsql. Slimming the commit rewrites it, which is also the moment to keep the
   rules in Go and have each store only execute them.
7. **The RPG app read ledger rows** for its feed. As a service above Arbor it
   reads the outbox through `@arbor/client`.

## 7. A possible order

1. **The kernel boundary.** `actor()` as the SDK base and `receive` as the handler
   seam; the commit as four generic slots; events as pub/sub.
2. **Resources.** The lifecycle interface; memory as one resource (notes and
   working memory together); artifacts and search behind the same interface.
3. **The agent as an implementation.** The loop as a pipeline that draws on
   resources; held calls and subagents as loop conveniences; the folds and
   snapshots deleted.
4. **Middleware.** One caller value; roles out of the kernel; guardrails and
   metering at fixed interception points.
5. **The catalog.** The pinned definition; the store interfaces cut along the
   model.
6. **One copy of each rule.** Rules in Go; stores execute.
