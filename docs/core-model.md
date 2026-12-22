# Arbor: the core model

> This is the model. It was agreed on 2026-10-04 and the code follows it; the
> detailed reference is `docs/model.md`, whose §0 restates this page. How the code
> looked before the refactor: `docs/2026-10-04-note-core-model-mapping.md`. The design of the first
> step: `docs/2026-10-04-design-kernel.md`. The layer names were settled on 2026-10-05
> (`docs/history.md`).

## What it is

Arbor is a durable runtime for trees of actors. An actor is an inbox, a ledger,
a function that handles the next messages, and an outbox. It advances only by
committed steps. An agent is an actor whose function is an LLM loop.

It is a programming environment: a few durable primitives, and the bundle is the
implementor's domain code written on top of them. What the engine needs is the
kernel's. The business domain is the application's (its bundle).

A **node** is a running Arbor process. Nodes hold nothing between steps: any node
can pick up any actor.

## The flow

1. A message lands in an actor's inbox: from a person, another actor, or a timer.
2. The kernel decides when the actor wakes and with which batch of messages
   (the wake policy: debounce, messages that arrive together, messages that
   arrive mid-turn). A node claims the actor.
3. The kernel calls the actor's `receive` with its ledger and the batch. The
   handler works in one or more steps. Each step is committed before the next
   begins.
4. The node releases the actor. Nothing runs until the next message.

A crash loses at most the step in flight. Another node claims the actor and
continues after the last committed step.

The wake policy is the kernel's, written once, so it can be optimized in the
store. What to do with a batch is the handler's.

## What a step commits

Five things, atomically:

| Committed | Why |
|---|---|
| The messages consumed | They are never handled twice |
| The result of a recorded call | It happened once and may be costly or unrepeatable |
| Messages sent | Sending is atomic with the step that decided it |
| Messages withdrawn | A timer the actor no longer wants is taken back with the step that decided so |
| New state | The next step starts from it |

A step may withdraw a message it sent itself that is still pending: a timer
that has not come due, or one due and not yet consumed. It names the message
by the id it gave it when it sent it. The message leaves the inbox in the same
transaction and is never delivered; its row stays in the record, marked
withdrawn at a position of the commit, and the actor's own ledger indexes the
withdrawal, so a reader tells a withdrawn message from a consumed one. A
message another actor sent, or one addressed to another actor, is not the
step's to withdraw, and the commit is refused. One already consumed or
withdrawn, and an id the session does not know, are no error and change
nothing, so a retried step can repeat its withdrawal. A fork taken before the
withdrawal still holds the timer. This is how a held call's timeout goes away
once the call is answered, and how an actor debounces: each interrupting
message withdraws the wake it set and sets a fresh one.

New state is the actor's own state and status, its projection, and two things
about its session that the kernel keeps exact:

- **The projection.** An actor's state is private, like its ledger. Its
  projection is what it chooses to show of itself: `receive` returns it, the
  kernel stores it with the step, and whoever is allowed reads it without
  touching the state. A reader sees the last committed projection and whether
  the actor is receiving right now, which the kernel knows from the claim. An
  agent's projection is its status and summary.

- **Labels.** How sessions are found and filtered. An actor may update them from
  a step.
- **The meter.** Named counters a step adds to, such as money spent. The kernel
  sums them per actor and per session and holds them to caps.

## Replay

Replay folds what was recorded. It never re-runs a handler. This is event
sourcing: the handler decides once, the ledger keeps what it decided, and state
is a fold of the ledger.

The ledger is read through a reader that can start at any index, so an actor
that has summarized its past reads only from where the summary ends.

A **recorded call** is an async function whose result is committed to the ledger:
a checkpoint the handler chooses. A handler records a call when the result is
expensive, must not repeat, or must survive a crash mid-turn. A handler that
does everything in one step may reach outside without recording: if the node
crashes before the commit, the handler runs again with the same messages
(at-least-once).

What a step records is the behavior's own: each recorded entry carries a type
the behavior chooses, and the kernel ignores it. An agent's loop records its
model responses and tool results this way, and also its own notes about a turn
(the window was compacted, a skill was loaded, a model call failed). None of
these is a kind the kernel defines.

Any actor may make recorded calls. A **tool** is the agent's word for one: a
recorded call with a description and a schema, so a model can choose it.

## Sending

An actor sends in two ways:

- **To an address.** The message lands in that actor's inbox. A message to
  itself with a later time is a timer, and a later step may withdraw it while
  it is pending (above).
- **To its own outbox.** It emits, and does not need to know who is listening.

An actor may send only to addresses it holds: its own, its parent's, its
children's, any its parent gave it, and a root the bundle declared it may reach. Spawning is a send that creates a child
and returns its address. Any actor can spawn.

A send is never refused because its addressee has closed: it **bounces**. A message
to an actor that is closed when the step commits, or one still unread when its
addressee closes, comes back to its sender as an `undeliverable` message in the same
write, naming who did not take it and carrying the message. Every message is consumed
by a turn, refused to its caller, or bounced to its sender. A terminate, a boot, a
timer, a message to oneself and a binding's delivery never bounce, and a sender that
has closed is told nothing.

**Bindings** carry outboxes to inboxes. A binding watches an outbox, optionally
filters by type, and pushes what matches to a target, at least once.

| Binding | Made by |
|---|---|
| A child's outbox to its parent's inbox | Spawn |
| A root's outbox to the clients | The app's definition |
| One actor listening to another | A subscription the parent or definition allows |

So an event is an outbox entry with a type, and a subscriber is a binding. An
actor behaves the same as a root or as a child. Nobody reads another actor's
ledger: the ledger is private. Tools that watch a ledger, such as Supervisor, exist
for agent-style actors and are the exception.

A call that cannot finish within a step is two messages: a request emitted, and
the answer arriving later in the inbox. The kernel has no other notion of a held
call.

## Limits

Three different mechanisms, not to be confused:

| Kind | What it bounds | How |
|---|---|---|
| Meters | Quantities that add up: money, tokens, steps | Counted exactly in the commit; capped per actor and per session |
| Deadlines | Time: lifetime, idleness, a stalled turn, an unanswered call | Timers and leases |
| Structural limits | Shape: tree depth, children, inbox length | Checked when a step commits |

Latency is observed, not budgeted. It belongs to telemetry.

## Observability

Telemetry is the kernel's. A turn is a span (`arbor.turn`), each step in it a span
(`arbor.turn.step`), and a stream delivery a span (`arbor.kernel.deliver`); the
layers above add the loop's run, model calls and compaction (`arbor.loop.run`,
`arbor.loop.call`, `arbor.loop.compact`), the model gateway's attempts
(`arbor.llm.generate`), tool calls (`arbor.tool.call`), requests at the edge
(`arbor.http.<route>`) and module lifecycle calls (`arbor.module.<call>`), and every
layer stamps the same facets.

A turn is a trace, and a session never is: a conversation can run for thousands of
turns, and one trace holding all of it would grow past what a trace backend accepts.
Each turn starts its own root span and links to the trace context of the messages
that woke it; a session's turns are joined by the `session.id` facet (and its model
calls by the GenAI conversation id, which is the session id).

The meter is exported as metrics. Telemetry may drop or sample; the meter may not,
which is why caps rest on the meter and not on telemetry.

## Identity and access

Identity is the kernel's. Every message records the principal it came from, and
the kernel knows who is a participant of a session.

Access is split by grain:

- **Coarse, in the core.** A bundle declares roles and what each may do. The
  edge enforces them. The kernel keeps a participant and its role as a label.
- **Fine, in the bundle's code.** Whether this participant may do this thing to
  that thing is a business decision. The behavior sees a trustworthy sender on
  every message and decides in TypeScript. It also decides to whom it emits.

**A participant reads the outbox, never the ledger.** They read what the forest
sent outside, from the first entry to the latest (a browser that reloads gets
the whole conversation back), each entry admitted by its audience. The ledger is
read by operators, and by whoever an app grants that action to.

**Delegation is middleware's.** When a service acts for a person, the
authentication middleware at the edge turns the service's credentials and the
delegation context into one identity for that person. The kernel stamps that
identity as the sender and knows nothing about delegation. An identity may carry
typed data for the middleware on the other side (what an outbound tool call
needs to reach a downstream system as that person); middleware that knows the
type reads it, and the kernel does not look. What is stored with a message is
the principal; a secret is never written to the ledger.

Three floors hold whatever a bundle's code does: a ledger is private, an emit
addressed to one participant reaches no other, and a route nobody was granted is
closed.

## The forest, and where its definition comes from

A session is a tree of actors. Above the session sit the partition and the app.

The line between kernel and catalog is definition versus execution.

- **Execution is the kernel's.** A session is created from a pinned definition:
  the runtime shape of a forest, everything the engine needs to execute it. The
  kernel stamps the app, revision and partition on every row, which is how
  tenants are told apart and how telemetry is labelled. Its exact contents are
  settled during the refactor.
- **Definition is the catalog's.** Builds, releases, revisions, labels, ingresses,
  the configuration and prompts exist to produce a pinned definition. The configuration
  is one document of flat keys (`actor.support.model.model`, `prompt.support`,
  `tool.transfer_to_human.description`); a revision carries it whole, and a trial's
  overlay is a patch of the same keys put over it. Its values may point
  (`store:support@stable`), and every pointer is resolved once, when the session is
  created, into the pin (`docs/2026-10-23-design-overlay.md`). The kernel reads the pin only and
  never needs to know how one was made. From outside, a session is opened through an
  **ingress** (a named entrance beside the revisions: a label, a revision or a split,
  the protocol it speaks and where it pushes) at an **exposed root**, one the bundle's
  session declaration lists; the root's gate (`.participants`) and the configuration's
  role map decide who may open there and in which role. A root the declaration does not
  expose is internal, reached only by Arbor's own machinery (the evals module, a
  schedule's fire) and an operator on a development node. The session is stamped with its ingress, and the kernel never
  learns about routing (`docs/2026-10-23-design-ingress.md`, `docs/2026-11-06-design-exposure.md`).

## An agent is an actor

An agent's `receive` is the loop: build a context window, call the model, run
the tools it asks for, repeat until it replies. Every model call and tool call
is a recorded call. To build the window it draws on resources:

- **The compactor:** have we summarized, what is the summary, and which index
  does it reach? The agent reads its ledger from there.
- **Memory:** the notes relevant at this agent's scopes, usually as an index of
  key and description plus a recall tool.
- **Artifacts:** the gist of what is available.
- **Loaded skills and tools:** replayed from its own recorded load and unload
  calls, or kept in a store plugged in for the purpose.

None of this is in the kernel's ledger format. Different agent implementations
can layer in different resources, which is the point.

The simplest actor is a plain function over state and a batch of messages. An
agent is the sophisticated case built on it, not the base that simple cases
switch off. The library ships a second behavior over the actor beside the loop: the
relay, whose `receive` re-emits each message it receives to the audience that
message calls for, so several participants and agents can talk in one place where
each message decides who reads it (`docs/model.md` §3.6).

## Three layers

Arbor is three layers. The prior art for the whole stack is the Erlang VM and OTP:
the kernel is the VM's processes and mailboxes, the standard library is OTP, and an
application is what an Erlang team writes on both. The agent loop is a standard
behavior, as `gen_server` is to an Erlang process.

| Layer | What belongs | The test | How it is built | Consequence |
|---|---|---|---|---|
| The kernel | Forest, actor, inbox, wake policy, claim, step, ledger, outbox, bindings, identity and participation, labels, the meter, telemetry | It has to be atomic with a step, or the system is wrong | In the commit. Changes rarely. Its operations may be native to each store, proven by the contract suite. | Exactly-once. Small. Knows nothing about models. |
| The standard library | The agent loop, the model gateway, tools; resource modules: memory, artifacts, search, knowledge bases; the SDK's surface | It ships with Arbor but uses only what an outside module could use; delete it and the kernel's tests still pass; it can be swapped (a second loop is another library entry) | Reached from a handler through recorded calls. Declared by the bundle. Never implemented in store procedures. | The kernel runs without it. Resource writes are at-least-once and idempotent. |
| The application | Actors, agents, roles and settings, written in TypeScript by the implementor | Published at runtime, versioned by release, no Go | Built from sources into a bundle, the application's packaged form; pinned by a session as its definition | The implementor's domain, and nothing the engine needs. |

"Framework" is the casual word for the kernel and the standard library together:
everything that is not the implementor's application. It is not a fourth layer.

## Beside and around the layers

Three things are not layers and are never drawn as ones.

- **Middleware** sits around the edges, at fixed interception points: the inbound
  edge, the outbound read, before and after a model call, before and after a tool
  call. It covers coarse access and the read filter, guardrails, pricing and budget
  policy, and rate limits. It allows, denies or transforms, and owns no kernel state.
- **The catalog and the directory** sit beside the kernel. They decide what runs
  (builds, releases, labels, ingresses, settings) and who may sign in (managed identities);
  the kernel executes.
- **An application's own service** sits above the node: its own process and repo,
  reaching a node through the API and `@arbor/client`. There is one binary, `arbor`.

## Resources are modules

A resource holds state that more than one writer can change: another actor, an
operator, a participant, another session. No single journal holds its truth, so
it brings its own storage.

A resource is a module compiled into the node. A bundle declares which it uses;
a bundle cannot ship one. A module has six faces:

| Face | What it provides |
|---|---|
| To the kernel | One generic lifecycle interface: a session closes, is deleted, is forked. On a fork the resource decides what the new session sees: a copy, a reference, or nothing. |
| To handlers | Methods of its own, used from a step. A write is idempotent on the call's id. |
| To the edge | Routes, mounted under the app's path. The edge wraps every one with the caller check. |
| To the console | Views for its tab, built with the console. |
| To access | The actions it adds, which the bundle grants to roles in the one grant vocabulary. |
| To the configuration | Its section of an app's configuration (`coding.*`): a tagged struct the catalog composes beside the kernel's sections (`docs/configuration-model.md` §6). |

Extending Arbor means compiling it with your own code, modules and UI alike,
through the existing build. There is no dynamic loading.

**Memory is one resource.** Notes are notes. Scope is a filter over them: an
agent definition, one agent, a parent and its children, the session, the forest,
the partition, the app. Notes are curated: actors, operators and participants
may all write them. An agent's private working memory is the same resource at
the narrowest scope.

## What this changes

- The SDK inverts: `actor()` is the base, `agent()` builds on it. Hooks that
  short-circuit the loop become plain actors.
- The step commit shrinks to the five things above.
- Child reports, client delivery, taps and events become one mechanism: bindings.
- Most event kinds leave the kernel: they become recorded calls, agent state, or
  entries a library component emits.
- Working memory, notes and their scopes collapse into one memory resource.
  Artifacts and search become modules behind the same lifecycle interface.
- The visibility dialects in the manifest shrink to coarse grants; fine-grained
  rules move into bundle code.
- Store interfaces are cut along these constructs once the model is settled.
