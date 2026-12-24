# Writing Arbor bundles

Status: **the author's guide, read against `sdk/src` and `script/` with the
model rewrite (`docs/model.md` §8 is the model's view of it).** The API is
provisional but its shape is decided; §4 lists what is still genuinely open.

## Actors

The basic unit of a bundle is an **actor**: a function over its state and a
batch of messages (docs/core-model.md, docs/2026-10-04-design-kernel.md §9). The kernel
wakes it when messages are due, calls `receive(ctx, batch)` once, and commits
what it did as a step: the messages consumed, what it sent, its new state.
An **agent** is an actor whose function is the model loop; everything from
§1 on is about agents.

```ts
import { actor, bundle, isMessage } from '@arbor/sdk';

export const counter = actor('counter', {
  state: { n: 0 },
  async receive(ctx, batch) {
    ctx.state.n += batch.length;
    for (const m of batch) {
      if (!isMessage(m, 'user_msg')) continue;
      const answer = await ctx.call(`answer:${m.id}`, () => ctx.llm.text(m.body.text));
      ctx.emit('reply', { text: answer });
    }
  },
}).wake('chat');

export default bundle({ app: 'counter', roots: [counter], session: { exposed: [counter] } });
```

| Member | What it is |
|---|---|
| `ctx.state` | The actor's state, a plain object. Whatever it holds when `receive` returns is committed with the step; the next batch starts from it, on whichever node claims the actor. `actor(name, { state })` is the first value |
| `ctx.ledger` | The actor's own ledger: `head()`, and `from(index)` / `back(index)` read with `for await` from any index |
| `ctx.send(to, type, body, { at, in })` | A message to an address the actor holds: its own (`ctx.self`; later is a timer), its parent's (`ctx.parent`), a child's, or one granted to it. A root's definition or name is an address when an edge of `bundle({ peers })` grants it. Any other throws `conflict.not_addressable`; the type `undeliverable` is the kernel's and throws `req.invalid`. A send to an actor that has closed, or that closes before reading it, comes back as an `undeliverable` message (below). Returns the message's id, its handle (`''` for a send to every instance, `'name[*]'`): keep it in `ctx.state` to withdraw a timer later |
| `ctx.withdraw(handle)` | Take back a message the actor sent itself that is still pending, committed with the step ("Timers and withdrawal" below): `{ withdrawn: true }` when it left the inbox, `{ withdrawn: false }` when there was nothing to take back (received already, withdrawn already, a message to another actor, an unknown handle), which is no error. A send to itself staged earlier in the same step is unstaged |
| an `undeliverable` message | The bounce (docs/model.md §2.2): a message this actor sent came back because its addressee is closed and will never read it. `from` is that addressee; `isMessage(m, 'undeliverable')` narrows the body to `Undeliverable`: `{ reason, to: { id, definition }, id, kind, payload }`, the original message's id, kind and payload. `reason` is `'closed'` today and an open set. A terminate, a boot, a timer, a message to itself and a binding's delivery never bounce |
| `ctx.emit(type, body, { for })` | An entry on its own outbox: its parent and the clients listening receive it; `for: '<participant id>'` (or `{ participant }`) reaches that participant only, `for: { role }` every participant holding the role; an actor that binds to the outbox receives it whatever `for` says |
| `ctx.call(name, fn, { meter })` | A recorded call: runs `fn`, commits its result as a step, returns it. When the node crashed after the call, the resumed turn runs `receive` again over the same batch and the call returns the recorded result without running `fn`. `fn` is handed `{ idempotencyKey, use }`, the call's key as a tool handler's `ctx.idempotencyKey` is its call's: `turn:<actor>:<first message>/<name>#<occurrence>`, built on the host, the same on a resumed turn over the same batch, another for the next call of the name and in a fork; hand it to what you change outside, and a module call inside `fn` is idempotent on it followed by its number (`…/<n>`). A recorded call in flight at a crash (`fn` ran, its result's commit did not land) always runs again, with the same key: an actor's call has no `interrupted` setting (that is an agent's tool's), so hand the key to what you change outside; a recorded result is returned without running `fn` again. `use(name)` is `ctx.use` bound to this call: a module call made through it is committed with this call whatever else is in flight. When recorded calls overlap (`Promise.all` of two `ctx.call`s), `ctx.use` cannot tell which one encloses the code and throws (the enclosing call is ambiguous); use the handle's `use`, `ctx.call('a', async (c) => c.use('x').call(…))`. `meter` (`{ api_calls: 1 }`) declares what it counts on the kernel's meter: a cap that refuses one of those counters refuses the call before `fn` runs (`conflict.cap_refused`), and the counts commit with the result. What a crash before the first commit costs, and what the key is for: [WAKE-5](quality-report.md#wake-5-a-message-is-handed-again-only-after-a-turn-that-committed-nothing), [CALL-6](quality-report.md#call-6-a-call-in-flight-at-a-crash-needs-no-person) |
| `ctx.spawn(definition, input, { name, summary, addresses, wants, expose })` | A child from a definition the bundle reaches (normally through `.subagents()`); the actor holds its address at once. `addresses` hands the child addresses this actor holds; `wants` names the types of the child's outbox it wants (default: its replies and its closing report). An exposed child is one its parent spawned with `expose`: the parent's audience, the child's voice, the child's cost (its replies and emits are its own outbox entries for the clients, its tokens stream, and wanting `reply` is wanting those). A relay is exposed unless `expose: false` ("Relays") |
| `ctx.close(child)` | Close a child and its whole subtree, committed with the step (the agent's `close` tool, for an actor): its address, the handle `spawn` returned, or its name. A child already closed is no error; an address that is not this actor's child throws `conflict.not_addressable` |
| `ctx.subscribe(source, types)` | Receive the outbox entries of `source` of `types` (default: all), from now on. `source` is an address it holds, or `{ actor, descendants }` (that actor and, with `descendants`, everything spawned under it). Three sources reach past the addresses an actor holds and need `@session` (only a session's supervisor holds it; anyone else is refused `conflict.not_addressable`): `{ definition, descendants }` (every root instance of one of the bundle's root definitions, the ones opened later included), `{ forest: true, descendants }` (every root of the session but its own) and `{ session: true }` (the facts the kernel writes with no actor: participants joining, leaving, identified) |
| `ctx.call` at a cap's stop | The call that crosses a `stop` threshold is committed and counted; the handler then ends where it awaits, with nothing to catch, and nothing it would have done after the call commits. When the cap is raised the turn resumes as after a crash: `receive` runs again over the same batch and the call returns its recorded result |
| `ctx.setLabel(key, value)` | A session label the actor declares mutable with `.labels()` |
| `ctx.summary(text)` | The step's own one-line summary for the console's ledger (`ran npm test: 14 passed`): the step's `arbor.summary` note, at most 120 characters (cut), one a step, the last call winning; plain text, read by whoever reads the ledger, so never a secret |
| `ctx.endSession({ status?, summary?, successor? })` | A root declared `endsSession: true` ends the whole session with this step (the hook ctx's row below). `successor: { params?, labels? }` names the session that continues this one: opened by the kernel once this one has closed, in the same partition (see "Partitions") |
| `ctx.refuse(roles?, { reason?, message? })`, `ctx.accept(roles?)`, `ctx.actor.inbox` | The inbox control (docs/model.md §2.2 "The inbox control"), committed with the step: `refuse` adds roles whose user messages the actor does not take while it stays open (no roles: every role the app declares, expanded now), `accept` removes them (no roles: everyone). A refused role's post comes back `conflict.inbox_refused` with `message` as its reason. `ctx.actor.inbox` is `{ refuse, reason?, message?, by?, at? }` as of this point in the step (`refuse` empty when it accepts everyone); the platform keeps it beside the actor's state, never in `ctx.state`, and in its projection under `inbox`. An undeclared role throws `req.invalid`; a message from another actor, a client event, a service and an operator are never refused |
| `isStepsCap(m)` | The steps cap's notice: a `cap_reached` message (`{ counter: 'steps', scope: 'session', at, spent, action: 'tell' }`) the session's entry root (its `EntryAgent`, the root it talks to) receives at the cap. Save what the next session needs and end naming a successor before the grace runs out and the session is held |
| `ctx.self`, `ctx.parent`, `ctx.actor`, `ctx.session`, `ctx.participants`, `ctx.log`, `ctx.llm.text` | Who it is, the session, its participants, a log line, one model call |
| `ctx.use(module).call(method, args, { id })`, `ctx.memory.*` | A resource module the bundle declares in `uses`; a write is idempotent on its call id, derived from the recorded call it runs inside (`<name>#<n>`) or the turn. Which recorded call encloses `ctx.use` is read from the calls in flight, so it is refused when two are in flight and neither encloses the other (the error: two recorded calls are in flight; use the call's own handle, `c.use`). A `ctx.call` counts as inside another only when it starts before the other's first `await`. Throws: `await Promise.all([ctx.call('a', async () => ctx.use('x').call('m')), ctx.call('b', async () => ctx.use('x').call('m'))])`, and `ctx.call('outer', async () => { await step(); await ctx.call('inner', async () => ctx.use('x').call('m')); })`. The rewrite, always correct: `ctx.call('a', async (c) => c.use('x').call('m'))`, each call's module work through its own handle |
| on each message: `type`, `body`, `from`, `sender`, `id`, `seq`, `at`, `via` | `from` is the sending actor's address (`''` from outside); `sender` is the principal it came from: `{ principal: 'actor', actor }`, `{ principal: 'participant', participant, role }` (a participant: its id and role) or `{ principal: 'outside' }`. `isMessage(m, 'user_msg')` narrows the body. `via` is set on a delivered entry: the binding's maker (`spawn`, `definition` for a `.wiretap()`, `behavior` for `ctx.subscribe`), the entry (`outbox` or `event`), `pos`, `depth`, `sourceUrn`; the message is the entry itself, of the type the source emitted |
| what `receive` returns | The actor's **projection**: what it shows of itself (any JSON). The kernel stores it with the step on the actor's row, and a reader (the session read, the console, its parent) reads it, with `receiving` (true while a turn is running on it: claimed and not yet through its final step; a resident idling between turns reads false), without touching its state, which stays private. Returning nothing keeps the previous one (docs/core-model.md "What a step commits"). It is a `JsonResult` ("Script tools": the rule), so branches of different shapes type-check and an undefined key is left out |

### Timers and withdrawal

A message an actor sends itself due later is a timer, and a later step can take it back
while it is pending: `ctx.send` (and an agent's `ctx.wake`) returns the message's id, a
handle the actor keeps in its state, and `ctx.withdraw(handle)` withdraws it with the
step's commit (`Step.Withdraw`, the fifth thing a step commits: docs/core-model.md "What
a step commits"). The message's row stays in the ledger and a `withdrawn` row follows the
step that took it back; it is never delivered, a fork taken before the withdrawal still
holds it, and a replay's clock never advances to it. A debounce, "act once things have
been quiet for ten seconds" (seed 24, `examples/seed/24-debounce`):

```ts
const desk = actor('desk', { state: { pending: [] as string[], wake: '' } })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) {
        ctx.state.pending.push(m.body.text);
        if (ctx.state.wake) ctx.withdraw(ctx.state.wake); // the last wake is stale
        ctx.state.wake = ctx.send(ctx.self, 'settled', {}, { in: '10s' });
      } else if (m.type === 'settled' && m.id === ctx.state.wake) {
        ctx.emit('reply', { text: `Got ${ctx.state.pending.length}: ${ctx.state.pending.join(' / ')}` });
        ctx.state.pending = [];
        ctx.state.wake = '';
      }
    }
  });
```

Three messages inside the window make one answer: each step withdraws the wake the one
before it set and sets its own, in one commit, and only the last wake arrives. A recurring
tick stops the same way: the step that is told to stop withdraws the tick it set last.
`ctx.withdraw` answers truthfully from what the host keeps of the actor's own timers (the
ids of its sends to itself still pending, beside its state under the platform's key,
never in `ctx.state`): `{ withdrawn: false }` for a handle already received (the timer
came, in this batch or an earlier one), already withdrawn, sent to another actor, or
unknown, and then nothing reaches the kernel, so a step run again repeats it. Only a
message the actor sent itself can be withdrawn; the kernel refuses another actor's.
How late a timer can arrive, and why it is never lost: [WAKE-1](quality-report.md#wake-1-a-due-message-is-taken).

Capabilities an actor declares stay where they are: `.artifacts()` gives `ctx.artifacts`, `.subagents()` `ctx.subagents`;
`.labels()`, `.wake()`, `.wiretap()`, `.clientEvents()`, `.participants()`,
`.instance()`, `.describe()`, `.a2aTask()` and `.use()` (a module without tools or hooks) work as they do on an agent. Give `receive` after them,
`actor(name, { state }).receive((ctx, batch) => ...)`, and its
ctx is typed with what they add. What only a loop uses (`instructions`,
`tools`, `skills`, `docs`, `context`, `prompts`, `hooks`) is an agent's.

**Peer roots.** Two roots of a session may message each other when the bundle
declares an edge between them:

```ts
bundle({
  app: 'support', roots: [front, assistant, wiretap],
  session: { exposed: [front] },
  peers: [
    { from: assistant, to: front },        // one way: assistant may send to front
    // or { between: [front, assistant] }: both ways (two edges; beside the line above, a duplicate)
  ],
})
```

Each end is a root of the bundle, singleton or instanced, as its definition or
its name (`bundle()` throws on any other end, an edge to itself, or an edge
twice). An edge grants sending only: never spawning or closing across roots.
It is a grant of the recipient's definition (`@root:<def>`, model.md §2.1,
2026-10-28), written on the sender's row at the open and on each of its
instances when the instance is made, so the sender names the recipient as
`front` (the singleton), `assistant[p2]` (the open instance with that key;
none open throws `conflict.not_addressable`, a send never creates one) or
`assistant[*]` (one send per open instance, none sends nothing);
`ctx.instances(assistant)` lists them (`{id, key}`). An agent's `send` tool
takes the same spellings and its description names the peers it may reach.
The message wakes the recipient under its own wake
policy like any inbox message, and the recipient sees it as from the sending
actor (`m.from`, `sender.principal: 'actor'`; an agent sees a message from the
sender, named, as a sibling's `send` reads). The manifest carries the edges as
`peers: [{ from, to }]`.

A step that does everything at once may reach outside without recording: if
the node crashes before its commit, `receive` runs again with the same batch
(at-least-once). Record a call (`ctx.call`) when its result is expensive,
must not repeat, or must survive a crash; give calls made together distinct
names (lint `actors/call-in-parallel`). The quality report states the rule as
[WAKE-5](quality-report.md#wake-5-a-message-is-handed-again-only-after-a-turn-that-committed-nothing).

A listener hears what another actor **emits**, never what it received. To
hear what an actor or an agent heard (the RPG chronicler hearing the
players), the source emits it: each inbound message of a declared kind it
consumes is a `heard` entry for no participant, `{ type, from, sender, body }`.
A listener's `.wiretap(table, { inbound: ['user_msg'] })` declares that for
the table (its binding then also takes `heard`); `agent(...).heard(['user_msg'])`
declares it on the agent itself, for a listener the bundle does not name. An
actor reads the delivery as it is (`m.type === 'heard'`, the message in
`m.body`); an agent's hooks read it as a `wiretap` message with
`direction: 'in'`, as before.

Who emits what (`domain.Manifest.HeardKinds`): a source emits the kinds its own
`.heard()` declares and the inbound kinds of every wiretap that covers it (one
naming it; `"*"`, when it is another root; one taking descendants, when it is no
root, since a child is spawned by a template the code names at run time and the
manifest cannot say which a source spawns). A listener hears the `heard` entries
of its own inbound kinds: its binding names each (`heard:<kind>`) and matches the
heard message's kind, so two listeners of one source with different inbound kinds
each hear their own set, though the source emits both.
A manifest-only program (no code) emits none.

**Use `agent()` instead** when a model should decide what to do: an agent's
receive is the runtime's loop (build the context window, call the model, run
the tools it asks for, repeat until it replies), every model and tool call is
a recorded call, and its hooks (`beforeTurn`, `afterTurn`, `turn`,
`onModelFailure`, `boot`, `report`, `terminate`) extend it. An agent with no
instructions whose hooks do all the work is an actor written the long way:
write `actor()`.

## 1. Read this first

An Arbor app is a small team of agents that talk to a customer, to each
other, and to tools. Three kinds of people touch it, and each one edits a
different thing:

| Who | Edits | Changes when |
|---|---|---|
| Platform developers | the runtime and this SDK | rarely |
| App developers | the **bundle**: a TypeScript file that declares the agents and how they are wired | every release |
| Prompt engineers and operators | the **settings**: a small config per environment | any time, no release |

**A bundle declares the shape of the app.** It says which agents exist,
what each one is for (its instructions), which tools it may use, which
other agents it may start or watch, and what it needs from the outside
world. The bundle is code: it is versioned, built, and published like any
other software. Concretely a bundle declares:

- **Agents.** Each has a name, instructions and, optionally, a model
  *role* (`model: 'fast'`; settings map roles to concrete models).
  Instructions are either a literal string, a prompt the bundle ships
  (`fromPrompt('dm_intro')`: `prompts/dm_intro.md`, the default, which an
  operator may replace in the configuration's `prompt.dm_intro` with a store
  prompt and version or a text, without a release; see "Prompts" in §3), or
  a reference to a settings var (`fromVar('FRONT_PROMPT')`).
- **Wiring.** Which agents an agent may spawn as helpers (`subagents`),
  and which agents watch another's conversation (`wiretap`).
- **Roots and the session declaration.** The agents that start with every
  session, and how the app's sessions are made, once: the participant roles
  and their seats, the partition, and which roots the outside world may
  reach (the exposed roots; the others are internal). Each root says which
  roles it takes posts from (its gate, `.participants([...])`).
- **Labels, vars, inputs.** Labels are searchable tags on a session
  (`sale_captured`, `channel`); a session's name is, by convention, its
  `name` label, which the console shows on a list row when the session has
  one. Vars are values from settings: a var with a
  `default` runs on it unless settings override it, a var without one is
  required. Inputs are values the caller supplies when a session starts
  (`customer_id`). Declaring them in the bundle means everything that
  reaches an agent has a known name and type.

The rule behind every declaration (docs/model.md §6): **a bundle runs with
its own defaults plus the settings it declares as required; everything
outside the bundle is an override, never a dependency.**
- **Hooks.** Optional code that runs at fixed moments of an agent's life
  (when it boots, before and after it thinks, when a helper reports, when
  it ends). Hooks let a developer add deterministic behavior around the
  model without replacing it.

**Settings say how a bundle runs in one environment.** Settings are data,
not code: who holds each participant role (the role map, which with each
root's gate decides who may open a session at which exposed root), the
values of the vars, the models, how long an agent may live, and which bundle
version is live (the ingress's, beside the settings). A
change to settings takes effect on the next session. If a change would alter
the bundle's schema (a new label, a new var, a new agent), it belongs in the
bundle and needs a release; everything else belongs in settings.

When a session starts, the runtime reads both: the bundle for the shape, the
settings for the values, plus the caller's inputs. It pins all three to the
session, so an agent's definition never changes mid-conversation.

**The loop is never yours to write.** The model loop (context, model call,
tool dispatch, retries, checkpoints) runs in Go inside the runtime, the same
for every bundle. Hooks decorate it at fixed moments; `turn(ctx, next)` may
wrap it, and `next()` is the runtime's loop. `docs/model.md` §6 "Where the
loop lives" is the decision. A prompt reference names its source (store,
file, or service) and is pinned at session creation; "Prompts" in §3 has
the rules.

## 2. Authoring

The worked example is `examples/care-ts/app.ts`, built in-process by the Go test
`TestCareTSEndToEnd`:

```ts
// The care app (docs/model.md §6): a front agent with host tools, a
// researcher it may spawn, an observer that wiretaps the front agent, and a
// supervisor that supervises the forest (wakes when an agent parks, crashes or
// exhausts its budget; `supervisor: { mode }` in settings says what it may do).
import { actor, agent, bundle, fromVar, supervisor } from '@arbor/sdk';

// The researcher keeps its working notes in scratch through one script tool:
// `.tool(def)` is `.use({ name: def.name, tools: [def] })` without the wrapper.
const researcher = agent('researcher', { instructions: fromVar('RESEARCHER_PROMPT'), model: 'fast' }).tool({
  name: 'note',
  description: 'Keep a note for the rest of this task; returns every note so far.',
  params: { type: 'object', properties: { text: { type: 'string' } }, required: ['text'] },
  handler: async (args, ctx) => {
    const notes = ((await ctx.scratch.get('notes')) as string[] | undefined) ?? [];
    notes.push(String(args['text'] ?? ''));
    await ctx.scratch.set('notes', notes, { ttl: '1h' });
    return { notes };
  },
});

const front = agent('front', { instructions: fromVar('FRONT_PROMPT'), model: 'fast', state: { turns: 0 } })
  .tools('dns.*', 'billing.lookup')
  .subagents(researcher)
  .labels({ sale_captured: { type: 'boolean', mutable: true } })
  .wake('chat')
  .hooks({
    boot: (ctx) => ctx.emit('reply', { text: `hello from ${ctx.agent.urn}` }),
    beforeTurn: (ctx) => {
      ctx.setState((s) => ({ ...s, turns: ((s['turns'] as number) ?? 0) + 1 }));
      const last = ctx.messages[ctx.messages.length - 1];
      if (last?.kind === 'user_msg' && last.payload.text === 'ping') return ctx.answer('pong');
    },
    afterTurn: (_ctx, result) => {
      if (!result.streamed && result.reply) result.reply = result.reply.trim();
    },
    terminate: (ctx) => ctx.log('info', 'front closing', { turns: ctx.agent.state['turns'] ?? 0 }),
  });

// An observer actor: no model, ever. It wakes on taps only, ten at a time or
// every ten seconds, and records them in its state.
type Observer = { notes: string[] };
const observer = actor('observer', { state: { notes: [] } as Observer })
  .wiretap(front, { descendants: true, outbound: ['reply'] })
  .wake({ on: ['wiretap'], batch: { count: 10, within: '10s' } })
  .receive((ctx, batch) => {
    for (const m of batch) if (m.via?.made === 'definition') ctx.state.notes.push(m.type);
    ctx.log('debug', 'observed', { notes: ctx.state.notes.length });
  });

export default bundle({
  app: 'care',
  roots: [front, observer, supervisor({ model: 'smart' })],
  // The outside talks to front; the observer and the supervisor are internal.
  session: { exposed: [front] },
  vars: { FRONT_PROMPT: 'string', RESEARCHER_PROMPT: 'string' },
  inputs: { customer_id: 'string' },
  // The memory module: tone, the tone the front agent settles on, shared
  // with its spawn group (session/subtree); the model writes it with
  // remember. 'app/all' is the supervisor's app notes.
  uses: {
    memory: {
      notes: { tone: { across: 'session', among: 'subtree', description: 'the tone this conversation settled on' } },
      scopes: ['app/all'],
    },
  },
  // Model roles: the bundle names roles, never endpoints or vendor model ids. Settings map them
  // (`models: { fast: {...}, smart: {...} }`); a role nobody maps runs on the node's base model.
  models: {
    fast: { description: 'cheap, quick replies' },
    smart: { description: 'careful reasoning over evidence', default: 'fast' },
  },
});
```

The app has four definitions. `front` is the one exposed root: it runs on the `fast` model role,
reaches the host tools its selectors name (`dns.*`, `billing.lookup`), may spawn
`researcher` (found through `.subagents()`, so it is in the bundle without being a
root), declares a label the model may set, and wakes under the `chat` preset. Its
hooks: `boot` greets, `beforeTurn` counts turns in state and answers `ping` itself (no
model call), `afterTurn` trims a reply that did not stream, `terminate` logs.
`researcher` has one script tool, `note`, which keeps its notes in scratch. `observer`
is an `actor()` (see "Actors"), so the model is never called for it, and its
`receive` does the work over the taps from `front` and everything spawned under it
(delivered entries, `m.via.made === 'definition'`: the replies it emits), woken ten taps
at a time or every ten seconds, its notes kept in its state. `supervisor({ model: 'smart' })` is the forest's supervisor
("Supervisor" in §3); its notes need the memory module's `app/all` scope, which
`uses.memory.scopes` allows, beside the declared note `tone` that `front` shares with
its spawn group. `uses` is typed for every module Arbor ships (`BundleUses`): `memory`
(`MemoryDecl`) and `artifacts` (`ArtifactsDecl`) take a configuration, `coding`
(`CodingDecl`) and `console` (`ConsoleDecl`) take `{}` (their configuration is the
environment's: `coding.*`), and `outbound`, `schedules` and `quality` are typed `never`,
since a bundle never declares them (an ingress names an outbound target, `bundle({
schedules })` the schedules, and quality is the operator's). Where the build finds a
tsc, its type check refuses such a declaration as you write it; it is the author's
convenience, and a build that finds no tsc says in its result that the check was not
made (the warning `typecheck/skipped`). What refuses one is the publish: `outbound` by
the publish's own check (`environment_only`), `quality` and `schedules` by their
modules' check ("the bundle declares modules this node does not accept"); a module a deployment adds is declared by its name
with whatever JSON it takes (the index signature). `observer` and the supervisor are internal. Both vars are required (no
`default`), so settings set `FRONT_PROMPT` and `RESEARCHER_PROMPT` before a session
opens; `customer_id` is an input the caller supplies. `models` declares the two roles,
and `smart` falls back to `fast` when settings map only `fast`.

Rules `bundle()` enforces so mistakes fail at build, not at session
creation: every agent reachable from the roots is included exactly once,
and two different definitions with one name is an error; `session` is
`{ roles?, partition?, exposed }`, an exposed entry a root (its definition or
its name) or `{ root, events?, annotations? }` (the build's lint refuses a bundle with roots
that exposes none, an exposed entry that is not a root, and a root exposed
twice); a top-level `participants` or `partition` throws, naming where it
lives (`session.roles`, `session.partition`); every `fromVar()` must name a declared var; string references
(`subagents({ template: 'x' })`, `wiretap('x')`) must resolve to an agent
in the bundle; label specs declared by two agents must agree; a module is
attached to an agent at most once; an agent's `model` must be a declared
role; an `.artifacts()` kind must be in `uses.artifacts.kinds`;
`.participants()` only on a root or a relay; a top-level `artifacts` or `groups` key
throws, naming `uses.artifacts.kinds` and `uses.memory.groups`.

Build and publish: **Arbor accepts sources only** (model.md §6 "Build and
publish"). A node compiles every version itself and stores the manifest, the
artifact, the source map and the very `.ts` files it built from; nothing
built elsewhere is accepted.

```
arbor build examples/care-ts                        # local check: diagnostics, never publishes (--out dir to inspect)
arbor dev watch                                     # in a project (arbor init): the local node builds and publishes
                                                    # a dev prerelease on every change
arbor deploy --env test                             # in a project: the sources to POST /v1/admin/build (release),
                                                    # then a revision; the node builds
arbor serve --app examples/care-ts                  # or at boot: build, publish as latest when the hash changed
ARBOR_APPS=examples/care-ts,../other arbor node     # the same, from the environment (comma-separated)
arbor run examples/care-ts --task "..."             # in-process: the same build use case, a local store
```

`--app` builds each directory (entry `app.ts`) when the node starts and moves
`latest` when the hash differs from latest's; an unchanged build reuses the
version (and attaches this build's sources and source map, once, to a
version published before sources-only). A build error is logged with its
diagnostics and the node refuses to start. The boot log line `app built`
carries the version, hash, file count, build time and warnings. `@arbor/sdk`
resolves to `--sdk` (default: `sdk/src/index.ts` found upward from the
working directory); only `.ts` files travel (node_modules, `dist` and
dot-directories are skipped), so an app cannot import npm packages or JSON on
a node.

The hash is the node's, over the manifest and artifact it built. Sources are
part of the version record, not of the hash: two formattings of the same
TypeScript that bundle to the same bytes share a version (the first one's
sources are kept).

The Go builder and `sdk/bin/arbor-build` (node) run the same pipeline and are
local checks only; the Go test `TestCareTSEndToEnd` builds the example
in-process, so `go test ./...` needs no node.

The stored sources are read back by
`GET /v1/admin/apps/{app}/releases/{version}/source`, so the editor opens any release
to start the next one. `arbor deploy --env <env> --no-publish [--note …]` builds
and tags a release without publishing it; `arbor deploy --env <env>` releases and
publishes a revision and moves `latest` (`docs/2026-10-10-design-application.md` §6). Moving
a label without rebuilding is `arbor label set latest --revision 3 --env prod`
(`PUT /v1/admin/apps/{app}/revisions/{r}/labels/{label}`). Which revision a new
session gets is its **ingress**'s (docs/2026-10-23-design-ingress.md): every app has `latest`,
following the label `latest`; `arbor ingress set prod --revision 3 --env prod`
(or `--label stable`, `--split r3=90,r4=10`, `[--kind http] [--outbound <json>] [--private]`)
moves or creates another as a one-change draft, and `arbor ingress list|get|log`
reads them. An ingress also carries the protocol a session is reached through (its
`kind`: `http`, or `a2a` for an app that declares an A2A composition) and, optionally, an outbound target that pushes the
stream of the root a session talks to (a webhook). A client opens through an ingress at
an exposed root (`POST /v1/apps/{app}/ingress/{ingress}/sessions {root?}`,
`@arbor/client`'s `sessions.open(app, { ingress, root })`, `arbor session open
--ingress prod --root desk`; no root is the first the app exposes); a tester's canary is
a private ingress, and an operator may open a revision outright (`arbor session open
--revision 4 --root desk`). Labels name revisions
(model.md §5.1 "Builds, releases, revisions, labels, ingresses"), only new sessions
follow them through an ingress, and running sessions keep the revision they were
created on.

A hook that throws reports TypeScript positions through the version's source
map, the bundle's position kept in parentheses:

```
phase turn: Error: boom
	at beforeTurn (app.ts:6:11) (bundle.js:765:13(7))
	at runTurn (@arbor/sdk/src/runtime.ts:118:23) (bundle.js:442:26(30))
```

## 3. API reference

### Definitions

```ts
agent(name, { instructions?, model?, defaults?, state?, endsSession? }): AgentDef
  instructions: string | fromPrompt(id) | fromVar(NAME)
                // emitted as-is, "prompt:file:<id>", "var:<NAME>"
                // fromPromptFile(id) is fromPrompt(id)'s deprecated alias; fromPrompt(id, {ref}) emits the
                // retired "prompt:store:<id>@<ref>" that the linter refuses (prompts/ref-in-bundle)
                // (the deprecated prompt(id) emits a sourceless "prompt:<id>": never pinned, passed through)
  model:        string                                // a model role declared in bundle({ models }): 'fast', 'smart'
  defaults:     ModelDefaults                         // generation knobs ({temperature, topP, maxTokens, reasoning, structured, options: { <api>: {field: value} }, serverTools: { <api>: [webSearch(), webFetch()] }}) over the role's model;
                                                      // naming model/api here is the warning models/endpoint-in-bundle
  state:        JsonObject                            // durable state at spawn (manifest initial_state)
  endsSession:  boolean                               // a root may end its whole session (ctx.endSession, the end_session tool); a non-root throws at bundle()
extend(def, { name?, instructions?, model?, defaults?, state? }): AgentDef   // a new definition; modules and hooks copied
```

`agent()` returns a frozen value. Every method below returns a **new**
definition; the original is unchanged. The ctx type accumulates as
capabilities are attached, so `.hooks()` last sees everything (`ctx.subagents`
exists only after `.subagents()`, and TypeScript knows). A definition is a
value you chain from, never one you spread or clone: its methods live on its
prototype, so `{...def}` or `Object.assign({}, def)` gives an object without
them. To vary a definition, chain from it or use `extend()`.

| Method | Manifest | Gives the model | Gives hooks |
|---|---|---|---|
| `.tools(...selectors, { loading?, threshold?, core?, maxLoaded? }?)` | `modules.tools = { select, loading?, threshold?, core?, max_loaded? }` | host tools the loop runner resolves (`'dns.*'`); past `threshold` (24) resolved tools, progressive loading: the `core` tools, the loaded ones, and `tool_search`/`tool_load`/`tool_unload` (see "Progressive tool loading") | — |
| `.subagents(...defs \| { template, default?, when?, checkup?, peers?, capMicros?, closeOnReport? })` | `modules.subagents = { templates }` (`close_on_report`) | the loop's own (the module is config only, model.md §6): `spawn` (`template`, optional when a template is the default or the only one; `task`; optional `name` and `summary`; each template's `when` is in its description), `join`, `close`, `send`, `broadcast` (the last two also come with a parent or a peer group); `send`, `join` and `close` take a child's name in place of its id (in a response that spawns they run after the spawns, so a name given beside them is known; a `join` on a name or id that is no child's answers with an error naming the children) | `ctx.subagents.{templates, spawnDefault(args, opts?)}` |
| `.wiretap(source \| '*', { descendants?, inbound?, outbound?, events? })` | `modules.wiretap = { source, descendants?, events?, inbound?, outbound? }` | — | `wiretap` messages; `'*'` taps every agent of the session (no definition is looked up or discovered through it); `inbound` defaults to `user_msg` and `child_report` (and `peer_msg` with `descendants`), `outbound` to `reply` and `child_report`, and a tap with `events` takes no defaults; `events` taps ledger event kinds (`park`, `turn_crashed`, an extension's `x.y`), delivered with `direction: 'event'` and `kind` = the event kind |
| `.heard(['user_msg'])` | `modules.heard = { kinds }` | — | emits each consumed inbound message of these kinds as a `heard` outbox entry for no participant, so a listener bound to this agent hears what it heard (see "Actors") |
| `.labels({ k: 'string' \| 'boolean' \| 'integer' \| LabelSpec })` | `modules.labels = { keys }` and merged into `manifest.labels` | the loop's `set_label` for keys marked `mutable` (config only) | `ctx.setLabel` |
| `.wake('chat' \| 'voice' \| WakeConfig \| { policy, options? })` | `modules.wake` | — | — |
| `.wake({ on: ['wiretap'], batch: { count: 10, within: '10s' } })` | `modules.wake.on`, `.batch` | — | when to activate: only the listed kinds wake the agent (boot, terminate and its own timers always do); a batch holds until `count` are due or the oldest has waited `within` (a `count` needs a `within`: the SDK throws and the build refuses a count alone, `agents.<name>.modules.wake.batch.within` `required`, since a batch that never fills would hold its messages for good). An agent with no instructions is script-only: hooks run, the model is never called |
| `.wake({ batch: {...}, immediate: ['end_visit'] })` | `modules.wake.immediate` | — | `client_event` subtypes that wake the agent on their own, past `on` and `batch` (the debounce still applies). An answer to a held call needs no listing: it always wakes the agent at once (model.md §7.3c) |
| `.clientEvents({ subtypes })` | `modules.clientEvents` | — | `client_event` messages |
| `.context({ maxMemory?, maintenance?, compactAfter?, compaction?, maxInputTokens?, foldTo?, childReportMaxChars?, strategy? })` | `modules.context` (`max_input_tokens`, `fold_to`, `child_report_max_chars`, `strategy`) | `recall` comes with the loop wherever there is something to recall (`remember` and `forget` with the memory module: see "Memory"); compaction of what leaves the window is on by default (`maintenance` names the model it runs on). The context strategy (model.md §9) folds when the items outgrow the window by `compactAfter`, or the usage-anchored token estimate passes `maxInputTokens` (0 = items only), down to `foldTo` (0.6) of it; a child report over `childReportMaxChars` (4000; negative = no cap) is admitted as a placeholder plus a `report:<child>:<seq>` entry; folded user turns stay recallable as `span:e<a>-e<b>#<pos>`; `strategy` names one registered on the node (default `"default"`) | — |
| `.run({ maxCalls?, timeout? })` | `modules.run = { max_calls?, timeout? }` | the runtime's `run`: one call whose argument is a program over the agent's tools (see "The run tool") | — |
| `.reply<T>(schema, { retries? })` | `agents[name].reply = { schema, retries }` | every call asks for the schema; no text streams; a final reply that breaks it is asked again, `retries` (2) times at most (see "A typed reply") | `result.value` in `afterTurn` (typed `T`), `ctx.answer(value)`; the reply is `{ text, value }` |
| `.tool(def)` | `modules[def.name] = {}` (a module without config) | the one script tool `def` describes; chain once per tool | — (the handler gets the hook ctx; see "Script tools") |
| `.tool(clientTool({ name, description, params, to?, timeout? }))` | `modules[def.name] = {}`; the activation's tool list carries `runs_on: "client"`, `to`, `timeout` | an ordinary tool the platform never runs: a call is held for the client, whose answer is its result (see "Held calls") | — |
| `.use(module)` | `modules[module.name] = module.config` | `module.tools` (a reserved platform tool name, e.g. `spawn`, `send`, `set_label`, `recall`, `supervisor.*`, is refused at definition time: "spawn is a platform tool"; model.md §6) | `module.extend(ctx)` |
| `.participants(['customer', 'staff'])` | `agents[name].participants` (absent: the principal role) | with more than one role, every user message prefixed with its speaker (see "Participants") | `ctx.participants`; a root only, called once; it grants nothing (who holds a role is the settings' role map, `role.<role>`) |
| `.instance('singleton' \| 'participant' \| 'role' \| 'key' \| \`label:${key}\`)` | `agents[name].instance` (absent: singleton) | — | a root's route mode (see "Route modes"); a non-root is `instance/not-a-root`, an undeclared label is `instance/unknown-label`; called once |
| `.principal('app' \| 'opener')` | `agents[name].principal` (absent: the app) | — | who a root's rows act for (see "Principals"): `ctx.principal`; a bound actor's outbox is its principal's by default; a non-root is `principal/not-a-root`, a role-, label- or key-instanced root `principal/shared-instance`; called once; also on an `actor()` |
| `.describe({ summary?, description?, tags?, examples? })` | `agents[name].describe` | — | what the definition says of itself to the edges that meet it: an A2A card's name, description and skill, the generated package's documentation, the console (see "Agent2Agent"); also on an `actor()`; called once |
| `.a2aTask({ onReply?, replyArtifact?, onCancel? })` | `agents[name].modules['a2a-task']` for an agent (an actor's receive is wrapped) | the task behavior around the loop: what a final reply means (`onReply`), the tools `complete_task` and `request_input` under `'tool'` | `ctx.task` (see "Agent2Agent"); also on an `actor()`; called once; wired with its context by `a2a()` |
| `.skills([combat, { skill: travel, loaded: true }], { maxLoaded? })` | `agents[name].skills = [{name, loaded?}]`, `max_skills?`; `manifest.skills[name]` | `skill_list`, `skill_load`, `skill_unload`; a loaded skill's tools; its rules as a `[skill: <name>]` block of the tail (see "Skills") | — (a skill's tool handlers get the hook ctx) |
| `.docs({ search: true, paths? })` | `modules.docs = { search, paths? }` | `search`, `read` over the shipped `docs/**` files (see "Reference files and search") | — |
| `.artifacts(['sheet', 'handout'], { write?, maxPins? })` | `modules.artifacts = { kinds, write?, max_pins? }`; the kinds in `manifest.uses.artifacts.kinds` | `artifact_list`, `artifact_pin`, `artifact_unpin`, `read`, `search` (searchable kinds); with `write`, `artifact_write`, `artifact_patch`, `artifact_delete`; pinned artifacts and an index of names in the tail (see "Artifacts") | `ctx.artifacts.get / list / versions / put / patch / delete / search` |
| `.hooks({...})` | — | — | see below; calling again merges by name |

Presets: `chat` = `{ debounce: '300ms', debounceInitial: '0ms', debounceAfterTurns: 1, mergeMidTurn: true, maxSteps: 25 }` (new messages mid-turn steer, the default);
`voice` = the same with no linger (`debounce: '0ms', debounceAfterTurns: 0`) and `onNewMessage: 'redirect'` (a message
that arrives while the model is answering cancels that call and it is made again with the message; model.md §7.2a).
`onNewMessage: 'interrupt'` ends the turn instead; `maxRedirects` (default 3) caps a turn's redirects. A `{ policy, options }`
argument is emitted flattened (`{ policy, ...options }`) and names a runtime wake policy; the runtime ignores it today.

Not in the bundle, by design: an endpoint's URL and credential, who holds which role (the role map), `lifetime`, tool `guardrails`. They are settings (`lifetime.maxRetries` is 0, the default 3, to 10; each lifetime key a setting gives goes over the bundle's key by key, the others kept). An ingress's outbound target is the deployment's too, written through the draft.

Tool `guardrails` (the configuration's `app.guardrails`, and `actor.<name>.guardrails` for one agent, resolved over the app's key by key with `rules` as one key; model.md §6 "Tool guardrails"):

```yaml
app:
  guardrails:
    rules: [{ match: 'dns.*', action: warn }]   # allow | warn | block | halt | approve; first match decides
    per_turn_cap: { '*': 10 }
    max_repeat_calls: 3
    pin_signatures: true
    cycles:              # on by default; every field optional
      max_period: 4      # the longest repeating block of calls detected (1–8)
      repeats: 3         # repetitions before the model is told (2–10); one more ends tool use for the turn
      no_stubs: false    # true: run every repeated call (cycle detection stays on)
      off: false         # true: no stubs, no cycle detection
```

Within a turn, a call identical to an earlier one (tool and arguments) whose result cannot have changed is answered
with a stub naming the earlier call; a block of calls repeated `repeats` times brings a note into the model's next
requests and a `guardrail_cycle` ledger event; one more repetition and the turn closes with one tools-off call, as it
does at `maxSteps` (a `max_steps` ledger event): the user always gets a reply. Tool arguments a model wrote as strings
(`"1"`, `"true"`) reach handlers as the types their schema declares, where the conversion is exact.

A child spawned from a `.subagents()` template (the `spawn` tool or a hook's `ctx.spawn`) idles 15 minutes without a
turn before the sweeper closes it (`domain.DefaultChildIdle`), unless the settings give the template its own
`actor.<template>.lifetime.idle`; the app-wide `app.lifetime.idle` is the roots' and does not reach children. The parent
should still close children it is done with (`close`); under budget pressure the platform nudges it, then closes
reported children itself (model.md §7.3a).

Every child has a **name**, unique among its parent's children, and a one-line **summary** of what it was made for
(model.md §7.3a). The model's `spawn` takes `name` (`^[a-z0-9][a-z0-9_-]{0,31}$`, e.g. `dns-ttl`) and `summary` (one
line, at most 120 characters); a hook passes them as `ctx.spawn(template, args, { name, summary })`. Without a name
the child is `<template>-<n>` (n counts this parent's children of that template, closed ones included); without a
summary it is the first line of the task (`args.task`), cut to 120 characters. A name a sibling already has is
refused, naming that sibling. Every agent with a parent gets the **`set_status({ text })`** tool: one line (at most
120 characters) saying what it is doing now, committed with the call (a `status` ledger event, on the agent row,
in the parent's children block and the operator UI). The platform sets `reported` (when the child's report
commits), `parked` (a park for good) and `closed` itself. Roots get no `set_status`.

#### Progressive tool loading

The last argument of `.tools()` may be an options object:

```ts
agent('support').tools('crm.*', 'billing.*', { threshold: 20, core: ['crm.lookup'], maxLoaded: 16 })
```

When the selectors resolve to more than `threshold` tools (default 24), the model is not offered all
of them: it gets the platform and capability tools, the bundle's own script tools, the `core` tools
(names or selectors), the tools it has loaded, and `tool_search({query, limit?})`,
`tool_load({names})` and `tool_unload({names})`. The system tail says how many more exist. A loaded
tool is offered from the next model call on and stays loaded for the conversation (it lives in agent
state at `state.tools`), up to `maxLoaded` (default 32, least recently used out first). A deferred
tool called without loading it is not run; the model is told to load it. `loading: 'all'` offers
every resolved tool on every call.

#### Skills

A **skill** is a loadable pair: a context fragment (the skill's rules, a declared prompt) plus
the tools that go with them. Progressive tool loading changes which *tools* the model sees;
a skill changes which *knowledge* it sees, and brings its tools along (model.md §6 "Skills").

```ts
import { agent, bundle, fromPrompt, skill } from '@arbor/sdk';

const combat = skill('combat', {
  description: 'Resolving fights: initiative, attacks, harm',  // what skill_list shows the model
  prompt: fromPrompt('combat-rules'),                           // ships prompts/combat-rules.md
  tools: [strike, initiative],                                  // script tools, offered only while loaded
});
const narrator = agent('narrator', { instructions: fromPrompt('narrator') })
  .skills([combat, { skill: travel, loaded: true }], { maxLoaded: 2 });
export default bundle({ app: 'rpg', roots: [narrator], session: { exposed: [narrator] } }); // bundle({ skills: [...] }) declares unlisted ones
```

- **Declaration.** `skill(name, { description, prompt, tools? })` returns a frozen value. The
  name is a lower-case letter then up to 31 of `a-z`, `0-9`, `_`, `-`; the description is
  required; `prompt` must be a declared prompt (`fromPrompt`): it ships
  as `prompts/<id>.md`, is pinned at session creation like every prompt, may be given another
  value in the configuration (`prompt.combat-rules: store:combat-rules@stable`), and is listed as a
  requirement (`domain.RequirementsOf`). `tools` are ordinary script tool definitions (the
  `.tool()` shape; a platform tool name throws) that are **not** in the agent's base list.
- **The agent.** `.skills([...], { maxLoaded? })` lists the skills the agent MAY load, once.
  None is loaded at start unless listed `{ skill, loaded: true }`; `maxLoaded` (default 3)
  bounds how many are loaded at once. Two different skills of one name, or a skill tool named
  like a different tool of the agent, throw at `bundle()`.
- **Manifest.** `skills: { combat: { description, prompt: "prompt:file:combat-rules", tools:
  ["strike", "initiative"] } }`, and on the agent `skills: [{ name: "combat" }, { name:
  "travel", loaded: true }]` plus `max_skills` when set. `domain.ParseManifest` refuses an
  agent listing an undeclared skill, a prompt that is not a prompt reference, a reserved tool
  name.
- **What the model gets** (only an agent that lists skills): `skill_list()` → `{skills:
  [{name, description, loaded, tools}], max_loaded}`; `skill_load({name})` → `{skill, loaded,
  already, tools}`, a tool error past the bound ("at most 2 skills are loaded at once
  (loaded: …); skill_unload one first"); `skill_unload({name})` → `{skill, unloaded}`. The
  names (`skill_*`, and `search`, `read`, `artifact_*`, with the retired `doc_*`) are reserved
  platform tools.
- **Effect of a load.** From the next model call on, the skill's tools are offered and its
  prompt text is a labelled block of the **dynamic tail**, first after the conversation:
  `[skill: combat]\n<the pinned text>`, one block per loaded skill in load order. Never in
  the instructions: the instruction prefix stays byte-stable, so a provider's prompt cache
  survives loads and unloads. Unload removes both. A skill tool called while its skill is not
  loaded is not run; the model is told to `skill_load` it first.
- **State and the ledger.** The loaded set lives in agent state, `state.skills = {loaded:
  [...]}` (`domain.SkillsState`), committed with the turn's final step; a crashed turn replays
  its journaled `skill_load`/`skill_unload` results. Every change is a ledger event
  `skill_loaded` / `skill_unloaded` `{agent_id, skill}`, committed with the call that made it
  (a loaded-at-start skill is recorded once, `initial: true`, on the first activation), so the
  loaded set folds from the ledger alone (`domain.FoldSkills`) and the oracle holds: the
  request rebuilt from the ledger is the one recorded. The Memory tab shows each agent's
  loaded skills and the events; the exchange drawer draws a skill block apart.

#### Reference files and search

A bundle may ship reference text (a rule book, a policy manual) beside its code, and an agent
may search it instead of carrying it in its context:

```ts
const narrator = agent('narrator', { instructions: fromPrompt('narrator') })
  .docs({ search: true, paths: ['docs/rules/**'] });   // paths optional: every file by default
export default bundle({ app: 'tale', roots: [narrator], session: { exposed: [narrator] }, uses: { artifacts: {} } });
```

`search` and `read` are the artifacts module's tools (see "Artifacts"): the app declares the
module, with no kinds when it has none (`uses: { artifacts: {} }`; lint
`artifacts/docs-undeclared` otherwise).

- **Files.** Every `.md` and `.txt` under the app's `docs/` directory, at any depth
  (dot-files and dot-directories skipped), travels with the sources
  (`usecase.CollectBundleSources`) and is embedded by the build as `manifest.doc_files`
  (path relative to the app → text), versioned with the release like prompt files. At most
  2 MB in all (`domain.MaxDocFilesBytes`; lint `docs/too-large`, and the manifest is refused
  at publish).
- **`search({query, in?, limit?})`** → `{query, results: [{source, ref, section, snippet, score}]}`:
  the best sections (default 5, at most 20) of everything the agent can search: the reference
  files (`source: "docs"`, `ref` the file's path) and the searchable artifact kinds it lists
  (`source` the kind, `ref` `kind/name@version`; see "Artifacts"); `in` narrows to sources
  (`["docs"]`, `["handout"]`). A `.md` file splits into sections at its Markdown headings
  (outside code fences), each carrying its heading path (`Combat > Initiative`); a `.txt` file is
  one section. Ranking is lexical, in Go: BM25 (k1 1.2, b 0.75) over lower-cased
  letter-and-digit tokens with a small stop list and plurals folded (`rules` → `rule`), a
  section's heading words counted twice; a section matching no token is not returned; across
  sources, ties order by source, then ref, then section, so one query answers the same way every
  time. The snippet is at most 600 characters of the section, around the first matching word.
- **`read({ref, section?})`** → for a reference file `{path, heading, text, truncated?}`: one
  section with its subsections (the heading path or its last part, case-insensitive), or the
  whole file with no section; cut at 6 KB with a marker. A missing heading lists the file's
  headings. For an artifact (`kind/name[@version]`), see "Artifacts".
- `search` and `read` replace `doc_search` and `doc_read` (renamed, not aliased; the old names
  stay reserved for a release).
- `paths` narrows both tools' reference files to matching files: `**` spans directories, other segments are
  globs, and a pattern with no wildcard is a file or a directory (`docs/rules`). The index is
  built once per bundle (app and release) and cached by the node beside the compiled program.

#### Artifacts

A **named artifact** is a document an agent pulls on demand: a character sheet, a handout, a
house rule book. It is the node's **artifacts module** (docs/2026-10-04-design-resource.md §4): more than
one writer changes it (an agent, a participant, an operator, another session), so no journal holds its
truth. The app declares the module and its **kinds** once (`uses.artifacts`); instances are named
at run time (`sheet/ana`, `handout/map-of-the-vale`).

```ts
const sheet = {
  schema: { type: 'object', properties: { name: { type: 'string' }, hp: { type: 'integer', minimum: 0 } }, required: ['name', 'hp'] },
  across: 'partition',
};
const table = agent('table', { instructions: fromPrompt('table') })
  .participants(['gm', 'player'])
  .artifacts(['sheet', 'handout'], { write: ['sheet'], maxPins: 2 });
export default bundle({ app: 'rpg', roots: [table], inputs: { campaign: 'string' },
  session: {
    roles: {
      gm: { max: 1, principal: true, may: ['artifacts.*'] },
      player: { max: 6, may: ['artifacts.create:sheet', 'artifacts.read:handout'] },
    },
    partition: 'campaign',
    exposed: [table],
  },
  uses: { artifacts: { kinds: { sheet, handout: { across: 'partition', search: 'lexical' } } } } });
```

- **Kinds.** `uses: { artifacts: { kinds: { <kind>: { description?, schema?, mime?, across?,
  agents?, search? } } } }` (`{}`: the module with no kinds, for `search` and `read` over
  the shipped reference files alone). A kind is a lower-case letter then up to 31 of `a-z`, `0-9`,
  `_`, `-` (`docs` is reserved); a name a letter or digit then up to 127 of letters, digits, `_`,
  `-`, `.`. With a `schema` the kind is **structured**: one JSON value, validated against the
  schema on every write, changed with a JSON merge patch (RFC 7386: an object merges key by key,
  `null` removes a key, anything else, arrays included, replaces) validated *after* it is applied.
  The schema language is a subset: `type` (a name or a list), `properties`, `required`,
  `additionalProperties` (a boolean or a schema), `items`, `enum`, `const`, `minimum`, `maximum`,
  `minLength`, `maxLength`, `pattern`, `minItems`, `maxItems`; annotations (`title`,
  `description`, `default`, `examples`, `format`, `$schema`) are ignored; any other keyword is
  refused (`artifacts/bad-schema`). Without a schema the kind holds text of `mime` (default
  `text/markdown`), written whole.
- **Which agents see an instance.** `across` (`session`, the default; `partition`; `app`) ×
  `agents` (`all`, the default; `self`; `subtree`; or a list of definitions, an agent or its name,
  which is what a bundle group was: `agents: [table, whisper]`). An agent sees a kind at all only
  when its `.artifacts()` lists it, and writes only the kinds its `write` lists.
- **Which people.** Granted on the roles, with the module's actions: `artifacts.read`,
  `artifacts.write` and `artifacts.create`, each on every kind or narrowed to one
  (`artifacts.read:sheet`, `artifacts.create:sheet`), or `artifacts.*`. `read` reads every
  instance; `write` creates, writes, patches and deletes every instance (and reads); `create`
  creates an instance and writes, patches and deletes the ones you own. Every kind's instances may
  have an **owner**, set when the instance is created (or created again after a delete) and never
  moved: the participant who creates it, or the one an agent names (`artifact_write({ owner: 'p2'
  })`, on any kind), or nobody (an agent naming none, an operator). An owner reads its own whatever
  its role is granted, and writes it only holding `create` (or `write`) on the kind: an owner whose
  role is granted neither reads and writes nothing, and a role granted only `read` creates nothing.
  Operators and the service audience read and write everything. The kind's old `owner: true` is
  refused, naming `artifacts.create`; so is the older `participants: { read, write }` dialect.
- **Versions.** Every write is a new version, idempotent on its call id (a retried step writes
  once: the tool call's id, a method's, a route's `Idempotency-Key`); `ifVersion` / `if_version` /
  `If-Match` is the version you last read (0: the name must be new), and a stale one is refused
  (`conflict.artifact_version`). A patch without one is applied to the newest version (re-read and
  re-applied if another writer landed in between), never over it; a write (whole or patch) that
  changes nothing stores nothing (`unchanged`). A delete is a tombstone version: the history stays, a later write
  revives the name. Caps: 256 KB per structured version, 2 MB per text one, 1000 live names of a
  kind per scope; settings change them per kind (`app.artifacts.sheet.max_bytes`, `app.artifacts.sheet.max_count`).
- **The model's tools** (the agent's `.artifacts()`): `artifact_list({kind?, prefix?})`;
  `read({ref: "sheet/ana"})` (or `"sheet/ana@3"`) → `{ref, kind, name, version, mime, content}`
  for this turn, while the journal keeps a placeholder `{kind: "artifact", artifact:
  "sheet/ana@3", bytes, preview, ref}` (later turns read the placeholder and may read again);
  `artifact_write({kind, name, content, if_version?, owner?})`, `artifact_patch({kind, name,
  patch, if_version?})`, `artifact_delete({kind, name, if_version?})` over the `write` kinds; a
  schema violation is a tool error naming the field ("sheet does not fit its schema: hp must be at
  least 0"). `artifact_pin({kind, name})` keeps one in the window at its **latest** version
  (`[artifact: sheet/ana@4]` and the content), from the next call on, at most `maxPins` (2) at
  once and 8 KB each; `artifact_unpin` takes it out. The window also lists the names the agent can
  read, newest first (at most 30, and a count of the rest). Pins are the agent's own state
  (`state.artifacts = { pinned: [...] }`), committed with the call that pins.
- **Entries.** A write from a step (a tool, a method) puts `artifact_written {agent_id?, kind,
  name, scope, version, ref, bytes, by, owner?, patch?, partition?}` (the patch when it is at most
  8 KB) or `artifact_deleted` on the writing actor's outbox, for no participant: facts and
  references, never content. A route's write records nothing in any ledger: the version row does.
- **Code.** `ctx.artifacts.get(kind, name, { version? })` → `{ content, info } | undefined`,
  `.list({ kind?, prefix? })`, `.versions(kind, name)`, `.put(kind, name, content, { ifVersion?,
  owner?, id? })`, `.patch(kind, name, patch, { ifVersion?, id? })`, `.delete(kind, name, { ifVersion?, id? })`,
  `.search(query, { kinds?, limit? })`: sugar over `ctx.use('artifacts').call(<method>, args)`
  (methods `get`, `list`, `versions`, `write`, `patch`, `delete`, `search`).
- **Over HTTP**, the module's routes under `/v1/apps/{app}/m/artifacts`, scoped by
  `?session=<id>` (a present participant of it), else `?partition=<p>` (your standing: your
  participant record in the newest session of the partition you sat in), else the app
  (operators): `GET /items?kind=&prefix=&mine=1` → `{items}`; `GET /items/{kind}/{name}[?version=]`
  → `{artifact, content}` (its version as `ETag`); `GET /items/{kind}/{name}/versions` →
  `{versions}`; `PUT` (the content whole, `Content-Type` its mime), `PATCH` (a merge patch),
  `DELETE`, each with optional `If-Match` and `Idempotency-Key`; `GET /search?q=&kinds=&limit=` →
  `{results}`, filtered to what you may read. `created_by` is the participant's id; every version
  also carries `by_role`, `session_id` and the `patch` that made it (`by_subject` and `owner`,
  the writer's and the owner's subjects, for operators; `by_you` and `yours` for you). A participant
  writes a session-wide kind through a running session only (`conflict.session_closing`).

### Bundle

**The app's summary.** `bundle({ summary })` is the app in one line of plain text, at most 160
characters and no line break (the SDK and the publish refuse more): what the console's lists and
the app's overview say of it. Optional: without it they read the About's (the README's) first
sentence, its Markdown stripped.

```ts
bundle({ app, summary?, roots, session, labels?, vars?, inputs?, models?, prompts?, skills?, uses?, peers?, http?, schedules? }): Bundle
  // session: { roles?, partition?, exposed: [root | { root, events?, annotations? }] }, at least one exposed root
  Bundle.manifest(): Manifest        // {app, roots, session, agents, labels?, vars?, inputs?, models?, prompts?, skills?, uses?, peers?, http?, schedules?} = domain/manifest.go
                                     // (the build adds imports, prompt_files and doc_files; an actor() is agents[name].kind = 'actor')
  Bundle.activate(name, host)        // what the Go loader calls; not for app code
```

`session` is the **session declaration** (docs/2026-11-06-design-exposure.md D2, D3): how the
app's sessions are made, once for the app. `roles` are the participant roles and their
seats ("Participants" below; absent, the implicit role `user`); `partition` is the
input a session is filed under, its mode and where an open takes its value from
("Partitions" below); `exposed` lists the roots the outside may reach, in order, each
its definition or its name, or `{ root, events }` with the platform signals its clients
are shown (`events: { fallback?, retract?, tool_progress? }`: the model's fallback
notices, its retractions, tools' progress; by default a retraction is shown, a fallback
is not, and tools' progress only on a root whose gate admits operators' audiences
alone). The first exposed root is where an open
naming no root lands. A root not listed is **internal**: nothing that comes through an
ingress posts to it, tails it or reads its outbox, whatever role the caller holds, and
an app's own backend reaching the node through the API is outside too. Arbor's own
machinery is inside: the evals module opening a trial, a schedule firing, and an
operator on a development node may address an internal root.

```ts
const desk = agent('desk', { instructions: fromPrompt('desk') }).participants(['customer', 'employee']);  // its gate
const lobby = relay('lobby', { roles: ['customer'], messages: { text: {} } });
const coach = agent('coach', { instructions: fromPrompt('coach') }).wiretap(desk);                       // internal
export default bundle({
  app: 'support',
  roots: [desk, lobby, coach],
  session: {
    roles: { customer: { max: 2, principal: true }, employee: { max: 3 } },
    exposed: [{ root: desk, events: { retract: true } }, lobby],   // coach is internal
  },
});
```

The settings' role map (`role: { <role>: [admits] }`, the keys `role.<role>`) says who
holds each role: a caller opens a session at an exposed root when the map puts them in
a role the root's gate admits, and takes the first such role (a private ingress refuses
first, before the role map is read). Which revision runs is the ingress's, never the
bundle's; which protocol a session is reached through is the ingress's `kind`.

`labels`, `vars`, and `inputs` share one spec vocabulary: `type` (`string` |
`boolean` | `integer`), `enum`, `pattern` (RE2, strings only), `max_length`,
`mutable`, `required`, `description`. The shorthand `'string'` is
`{ type: 'string' }`.

#### Vars with defaults

```ts
bundle({ ..., vars: {
  GREETING: { type: 'string', default: 'Hello', description: 'the opening line' },  // optional
  API_BASE: 'string',                                                               // required
  RETRIES:  { type: 'integer', default: 3 },                                        // emitted as "3"
} })
```

A var with a `default` (vars only) is optional: sessions pin the settings'
value when there is one, else the default (`SessionParams.Vars` holds the
resolved value; `fromVar()` and `ctx.session.vars` read it). A var without
one is **required**, whatever its `required` flag says: settings must set it
before a revision can be published or a session opened (`var.NAME
required`). The default must be of the var's type (the SDK throws) and fit
its own `enum`/`pattern`/`max_length` (`vars/default-type`); `required: true`
beside a default throws. In the manifest a default is its wire string
(`{"type": "integer", "default": "3"}`); a hand-written manifest may spell it
as a JSON boolean or number, and may still use the bare type string
(`"API_BASE": "string"`).

#### Model roles

```ts
const front = agent('front', { instructions: fromPrompt('style'), model: 'fast' });
const deep  = agent('deep', { model: 'smart', defaults: { temperature: 0.2 } });
bundle({ ..., models: {
  fast:  { description: 'cheap, quick replies' },
  smart: { description: 'careful reasoning', default: 'fast' },   // falls back to fast when unmapped
} })
```

A bundle names model **roles**, never endpoints or vendor model ids; settings
map each role to a concrete `ModelConfig` (`model.fast: { model, api,
base_url, headers, fallbacks, ... }`). An agent's model is layered, lowest
first: the node's base → settings `app.model` → settings `model.<role>` (the
role, else the first role down its `default` chain that settings map) → the
bundle's `defaults` (generation knobs) → settings `actor.<name>.model`. A
role nothing maps adds nothing, so the bundle runs on the app's (or the
node's) model: an unmapped role is a publish warning (`model.<role>
unmapped`), never a block. Role names are a lower-case letter then up to 31
of `a-z`, `0-9`, `_`, `-`; an agent naming an undeclared role, a `default`
naming no other declared role, or a cycle throws.

#### Participants

The humans (and systems) in a session's conversation, each holding a role
the app declares (model.md §4 "Participants"):

```ts
const front = agent('front', { instructions: fromPrompt('front') })
  .participants(['customer', 'staff'])                       // its gate: the roles whose posts it takes
  .clientEvents({ subtypes: ['participant_joined', 'participant_left'] });
export default bundle({
  app: 'support', roots: [front],
  session: {
    roles: {
      customer: { max: 1, principal: true },                 // join: 'self' (the default)
      staff: { max: 2, join: 'invite', may: ['memory.read', 'session.upload'] }, // a session.grant holder names the subject; `may` grants module actions, `session.grant`, `session.terminate` and the kernel's `ledger.read` and `session.upload` (uploading a blob is its own grant, not carried by posting)
    },
    exposed: [front],
  },
});
```

- **Roles** (`bundle({ session: { roles } })` → `manifest.session.roles`, `join`
  spelled out): a role name is a lower-case letter then up to 31 of `a-z`,
  `0-9`, `_`; `max` (present holders at once) is a whole number ≥ 1;
  exactly one role is `principal` (turns derive their identity from it);
  `join` is `self` (a caller the role map admits joins by entering) or
  `invite`. The SDK throws on each at definition time. An app with no
  `session.roles` has one implicit role, `user` (max 1, principal, self):
  the single-creator model exactly, and every exposed root admits it.
- **`.participants([...])`** on a root → `agents[name].participants`: the
  root's **gate**, the roles whose posts it takes; default (absent) is the
  principal role alone. A non-root throws (a relay excepted, "Relays"). A
  role the bundle does not declare is `participants/undeclared-role`. The
  open grants each role of an exposed root's gate post and tail on that
  root; an internal root's gate grants no one. `ctx.refuse` and
  `ctx.accept` are the gate's run-time half (the inbox control).
- **Settings say who holds a role**, once per app (the role map, `role: {
  customer: [anonymous, customer], staff: [employee, { attrs: { groups:
  staff } }] }`: any admit of the list admits; an admit is an audience, or
  `{ audience?, attrs? }` matching all it names); a caller opens a session
  at an exposed root when the map puts them in a role the root's gate
  admits. The configuration grants nothing beyond that: a role's further
  session actions are its `may`.
- **The speaker.** Every message a participant posts (a `user_msg` or a
  `client_event`) carries `m.speaker = { participant: 'p2', role:
  'staff' }` on the message itself, stamped by the server (a client cannot
  set it in a payload, nor `posted_by`); a message from a non-participant
  (an operator) has none. The field is the one place it is kept (defect
  pass P5, 2026-11-07: the payload's copy is gone), and it alone decides
  whom a turn runs as: a speaker a behavior writes into a payload is
  removed (a forwarded user message carries the forwarding turn's on its
  field) or decides nothing (any other kind); an actor's `sender` reads it. Everything a turn sends (a spawn, a report, a timer, a
  message to another actor) carries the speaker who woke the turn, so a
  parent reading its child's report runs as the person whose message
  started the chain (docs/model.md §4.1).
  A trusted backend posting for a participant (its own credentials and
  the participant's subject in `X-Arbor-On-Behalf-Of`: a `service`
  identity always, an operator only on a `--dev` node; the delegation
  authenticator makes it that participant's identity) is stamped with the
  participant's speaker and `posted_by: <its subject>` (the payload's).
  Typed on `Message` as `speaker?: Speaker`.
- **What the model reads.** For a root admitting **more than one** role,
  each user message is prefixed with its speaker: `[staff Sam] can you
  check the invoice?` (role, then the participant's name when the session
  has one), `[customer] hi`, and `[operator] …` for a message with no
  speaker. The prefix is part of the item's rendering, so it carries into a
  fold's summary prompt and into recall. A client event with a speaker
  reads `[client event] [player Wren] …` there. A single-role root's items
  are unchanged, byte for byte.
- **Joins and leaves** reach every root admitting the role as `client_event`
  messages of subtype `participant_joined`, `participant_left` or
  `participant_identified` (`{type, participant, role, …}`), nothing
  special: subscribe with `.clientEvents()`.

#### Route modes

How many rows a root has, and which one a caller reaches (model.md §4
"Route modes"):

```ts
const table = agent('table', { instructions: fromPrompt('table') })
  .participants(['player', 'dm']);                                  // one shared row
const whisper = agent('whisper', { instructions: fromPrompt('whisper') })
  .participants(['player'])
  .instance('participant');                                         // one row per player
export default bundle({
  app: 'rpg', roots: [table, whisper],
  session: { roles: { player: { max: 6 }, dm: { max: 1, principal: true } }, exposed: [table, whisper] },
});
```

- **`singleton`** (default, absent): one row, made with the session, that
  every admitted participant talks to — the group case (a `table` several
  players and a DM share).
- **`participant`** / **`role`** / **`` `label:${key}` ``**: one row per
  key, made on demand the first time someone addresses it, named
  `<definition>[<key>]` (`whisper[p2]`). `participant` keys on the caller's
  own participant id (each player's `whisper` is theirs alone); `role` keys
  on the caller's role (every holder of a role shares one instance); a
  label keys on the session's current value of a label the bundle declares
  (`instance/unknown-label` otherwise). Only a root has instances
  (`instance/not-a-root` on anything else). A caller reaches an
  instanced root the same way as any other: `POST
  /v1/apps/{app}/sessions/{id}/roots/{name}/messages` resolves (and, on first address,
  creates) the caller's own key; a participant-keyed or role-keyed root
  only ever resolves to *that caller's* instance — there is no way to
  address someone else's. An instance is a root in its own right: no
  parent, its own ledger and forest entry (shown with its key), idles out
  under the definition's `lifetime` like any root, and counts as the
  definition's own rows for budgets.
- **`key`**: one row per key chosen when the instance is opened, never
  derived from the caller (an actor per ticket, per order, per task):
  `POST /v1/apps/{app}/ingress/{ingress}/roots/{root}/instances {session, key?}`
  (the node mints a key when none is given; the same key finds the open
  instance) answers the instance's actor id, and posts reach it by that id;
  `arbor session root open --session <id> --root <name> [--key <k>]` from the
  shell. Every participant the root's gate admits reaches each instance; the
  root's name opens none (`req.invalid.instance_key`). The `a2a()` builder's
  task root is one.
- What an instance remembers is its own (`session/actor`). A note among
  the `definition` (`remember(key, text, { scope: 'session/definition' })`,
  allowed by `uses.memory.scopes`, or a declared note) is shared by every
  instance of the definition: a staff member who takes over a
  `participant`-keyed `assist` from a departed colleague reads what the
  earlier instance kept.

#### Principals

Every actor acts for someone (docs/2026-11-10-design-connections.md §1): the app itself, or exactly
one participant of its session. That is its **principal**, a fact of its row, set when the
row is made and never changed, never inferred from who spoke. A participant's connection
(a person's OAuth tokens to a service, the connections module) is used only by a call
made by an actor whose principal is that person; there is no `as:` argument anywhere.

```ts
const assistant = agent('assistant', { instructions: fromPrompt('support') })
  .participants(['customer', 'staff'])
  .principal('opener');                 // acts for the customer whose arrival created it

const seat = actor('seat', { receive: (ctx, batch) => { /* ... */ } })
  .instance('participant')
  .principal('opener');                 // each player's seat acts for its player
```

- **The declaration** is a root's: `.principal('app')` (the default, no participant's
  credentials) or `.principal('opener')`, the participant whose arrival created the row:
  the session's creator (`p1`) for a singleton root, the person whose instance it is for a
  root in `participant` mode, whoever opened it. A root a schedule or a service opened has
  no such person and acts for the app. A non-root that declares it is
  `principal/not-a-root`; a root instanced by role, label or key (a row everyone it admits
  shares) is `principal/shared-instance`. The manifest carries `agents[name].principal`.
- **A child inherits** its parent's principal. `ctx.spawn(def, input, { for: 'app' })`
  drops it; `{ for: 'p2' }` binds the child to another present participant (a shared root
  sending one person's work to that person's worker); anyone else throws
  `req.invalid.params` (field `for`). A child the model spawns (the `spawn` tool) always
  inherits: the model never chooses who an actor acts for.
- **`ctx.principal`** reads it, on an actor's ctx and an agent's hook ctx alike:
  `{ kind: 'app' }` or `{ kind: 'participant', participant: 'p1' }` (the participant's
  id, never the subject; `ctx.participants` names them).
- **A bound actor's outbox is its principal's.** Its replies, emits and the platform's
  notes on its outbox are for its principal unless they name another audience
  (`{ for: 'p2' }`, `{ for: { role } }`) or say `{ for: 'everyone' }`; its streamed tokens
  reach its principal alone. A hold's `call_waiting` and `call_settled` keep the hold's own
  addressing, and the session's outcome is everyone's. A relay's audiences are declared
  (each kind's, its `audience` hook's), so the principal's default never narrows them: a
  relay a bound actor spawns inherits its principal and still re-emits `text: {}` to
  everyone. An app-principal actor's default is unchanged: everyone who may read that root, which is
  every participant whose role the root's gate admits (a participant reads a root only if its gate
  admits their role, so to let staff read the customer's root, admit staff in its `.participants([...])`). An actor inside the forest (its parent, a binding)
  receives the entry whatever it says.
- **A call that acted for a person says so**: a tool call's result on the ledger, a
  `ctx.call` record and an `arbor:http` exchange carry `acted_for` (the participant's
  subject, never a token), and the session read shows `principal` on each actor.

**What this does not do.** A bound actor reports to its parent, and a shared parent may
repeat what it heard to the room. The credential is safe; the disclosure is the model's
judgement. A multi-participant agent relies on the model's judgement for what it repeats,
which may disclose one participant's data to another; the structural protections are the
principal, the default-private outbox of a bound actor and the reply-to-the-asker rules,
and a developer who needs a guarantee keeps per-person data in per-person actors and never
routes it through a shared one.

#### Partitions

A partition is a group of an app's sessions sharing a key (model.md §2 "The
hierarchy"): the campaign a tabletop evening belongs to, the customer
account a support contact is about. The session declaration names which
declared string input is the partition (the input becomes required) and
where an open takes its value from, one rule for the app:

```ts
export default bundle({
  app: 'rpg', roots: [table, whisper],
  inputs: { campaign: 'string' },
  session: {
    roles: { player: { max: 6 }, dm: { max: 1, principal: true } },
    partition: { by: 'campaign', from: 'input' },  // the string alone is { by }; partition/unknown-input, partition/not-string otherwise
    // from: 'identity.subject'                   // every caller gets their own partition
    // from: 'identity.attr:campaign'
    // from: 'identity.partition'                 // the partition claim a BFF minted into the token
    exposed: [table, whisper],
  },
});
```

A session is in one partition or none, set at creation and never changed
(a fork keeps it); a value matches `^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`.

From `input` (the default), a caller without an operator scope or the `service` audience
supplying the input is `auth.forbidden`, so an untrusted client never picks
a partition. From the identity, anyone the role map admits opens a session in
their own partition, and the input (if sent) is replaced by the derived
value, so `session.inputs.campaign` is what the session is filed under.

From `identity.partition`, the partition is the token's **partition claim**:
the BFF in front of the node decides once which partition a person stands in
and mints their token bound to it (`arbor admin token --partition <key>`, or
`auth.InPartition` in Go). A caller whose token carries none is
`auth.forbidden`, and an input naming another partition is
`req.invalid.params` (the claim decides; it is not overwritten). Whatever the
app's source, a bound token stands in its partition alone: the node
refuses it an open, a post to another partition's address, a session, a
listing (`?partition=`) or a memory or artifacts route anywhere else
(`auth.forbidden`), operator scopes or not (`docs/2026-10-04-design-access.md` §6). The
partition is on the session read (`partition`), filters `GET
/v1/sessions?partition=`, and `GET /v1/admin/apps/{app}/partitions` lists
an app's partitions with session counts, last activity, and durable note
counts. It is not a telemetry facet. What it is for today: notes shared
across a partition (see "Memory").

The partition's **mode** says how many of its sessions may run at once and
whether another opens after a close (model.md §2.1); declare it with the
input as `{ by, mode }`:

```ts
export default bundle({
  app: 'support', roots: [desk], inputs: { customer: 'string' },
  session: { partition: { by: 'customer', mode: 'one' }, exposed: [desk] },   // 'many' (the default), 'one', 'once'
});
```

`many` is any number running, every open a new session. `one` is at most
one running: a second open is refused (`conflict.partition_running`, naming
the running session) until it closes. `once` is one session ever: after it
ends, an open is refused (`conflict.partition_closed`, naming it). A
partition is also an address, named by the ingress, the key and the root:
`POST /v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages`
(`partitions.send(app, key, text, { root, ingress })` in `@arbor/client`,
`arbor session send --partition <key> --root <name> [--ingress]`; the root is always
named, by its definition name) reaches the partition's running session or opens one
through the ingress at that root, and answers with the session's id. A post to a
running session goes to the named root; when that session's revision does not have
the root (the partition is still on a release without it) it is refused,
`conflict.partition_root`, never delivered to another root.

**A successor.** Under `one` (or `many`, or with no partition) a root that
ends its session may name the next; the conversation goes on there, and the
next post to the partition lands in it:

```ts
// uses: { memory: { notes: { story_so_far: { across: 'partition' } } } } in bundle()
const desk = actor('desk', { endsSession: true }).receive(async (ctx, batch) => {
  for (const m of batch) {
    if (isStepsCap(m) || (isMessage(m, 'user_msg') && m.body.text === 'new chapter')) {
      await ctx.memory.write('story_so_far', 'what happened so far'); // a partition note: the successor reads it
      ctx.endSession({ summary: 'chapter one', successor: { params: { chapter: 2 } } });
      return;
    }
  }
});
```

The successor opens through the ingress its predecessor came through, at the
predecessor's entry root, on the revision that ingress gives then (so moving `prod`
rolls the partition forward at its next chapter); an ingress gone, private, or no
longer reaching that root gives the successor up and frees the partition.

Between the close and the successor's open the partition is held for it: an
open there is refused with `conflict.partition_continuing` (retryable), and a
post to the partition opens the successor itself and lands in it. The session
read carries `successor` and `predecessor`.

**The steps cap.** The settings' `app.steps: { cap, grace }` (or an open's
`steps`) caps the session's committed steps (model.md §2.7): at the cap the
session's entry root receives `cap_reached` (`isStepsCap(m)`; an agent root hears it in
words) and is not refused; past the grace (default a tenth of the cap, at
least 10 steps) every actor that commits is held until an operator raises the
cap or ends the session. The default is no cap.

#### Schedules

A schedule posts into the app on a clock (`docs/2026-10-04-design-resource.md` §6): the
morning brief, a nightly recap. The bundle declares what each posts and where;
the environment says when, so the code never carries a time:

```ts
export default bundle({
  app: 'brief', roots: [desk, digest],
  inputs: { customer: 'string' },
  session: { partition: { by: 'customer', mode: 'one' }, exposed: [desk] },
  schedules: {
    morning: { text: 'brief me', description: 'the morning brief', root: desk },              // a user_msg {text}
    tick: { kind: 'client_event', payload: { type: 'tick' }, root: 'digest', partition: 'ops' }, // an internal root, a fixed partition
  },
});
```

```yaml
# the environment's settings (never arbor.yaml's defaults: schedule.* is scope=env, read live)
schedule:
  morning: { spec: "0 7 * * 1-5", partition: acme }   # weekdays 07:00 UTC
  tick: { spec: "every 15m", overlap: allow, ingress: prod }   # through prod (default: latest)
```

A schedule posts a `text` or a `payload` with its `kind` (`user_msg`, the
default, or `client_event`), to its `root` (required: a root of the bundle, its
definition or its name, exposed or not, since a schedule is Arbor's own machinery; the
lints `schedules/no-root` and `schedules/unknown-root` say so at build), through the
environment's `ingress` (default `latest`; the publish refuses one that does not exist
or yields no revision with the root).
On a partitioned app it posts to its `partition`: the declaration's, or the
environment's when the declaration leaves it; on an app with no partition
every firing opens a new session. The `spec` is a five-field cron expression
or `every <duration>` (whole minutes), **evaluated in UTC**; a declared
schedule with no spec does not fire. A firing is a post to the partition as
the app's own service identity (`app:<app>`): under `one` it reaches the
running session or opens one. `overlap: skip` (the default) drops a firing
while the partition has a running session; `allow` posts anyway. The root
receives an ordinary message; nothing in the code knows a clock fired it. A
missed tick fires once when the node is back; `paused: true` (or `arbor
schedule pause`, the console's Schedules tab) stops firing without
disarming. Replace a scheduler actor that re-arms a delayed self-send with a
schedule: it outlives any one session.

### Prompts

A prompt is text kept apart from code (instructions, or anything a hook
reads), versioned, and **pinned into the session at creation**: a session
never re-reads a prompt, so a running conversation never sees one change.

**The bundle declares the prompt and ships the default; the configuration gives its value by key.**
`fromPrompt('style')` ships `prompts/style.md` with the bundle: that text is
what every session pins unless the app's configuration gives the key
`prompt.style` another value (`prompt.style: store:style@stable`). The
value lives in the configuration only, so a bundle never depends on anything
outside itself ("the bundle should always work, even when wrong"); there is
no implicit precedence between sources.

| Source | Where the text lives | Ref |
|---|---|---|
| `file` | the bundle's own `prompts/<id>.md`, embedded by the build: the default | none: a file has one version, the one built |
| `store` | the node's prompt store (versions and tags, edited in the UI); named by a `prompt.<id>` pointer | `latest` (default), a tag (`stable`), or `v<N>` |

The configuration's `prompt.<id>` (docs/2026-10-23-design-overlay.md §3.3) takes one
of three forms, the same in a revision's document, a variant's or a probe's
overlay, and `arbor settings set prompt.<id>=…`:

| Value | Pins |
|---|---|
| `"store:<id>@<ref>"` (`@ref` optional: `latest`) | the store's version the ref names when the session is created |
| `"file:prompts/<name>.md"` | a file the bundle ships (the default's own pointer is `file:prompts/<id>.md`) |
| `{"text": "…"}` | the text itself, inline: a variant's or a probe's usual form, allowed in a revision too |

Ids are a lower-case letter then up to 63 of `a-z`, `0-9`, `_`, `-`
(`dm_intro`); refs use the same alphabet, at most 32. The SDK validates
both at definition time.

```ts
import { agent, bundle, fromPrompt } from '@arbor/sdk';
import { loadPrompt } from 'arbor:prompt';

const dm = agent('dm', { instructions: fromPrompt('dm_intro') })          // "prompt:file:dm_intro": prompts/dm_intro.md
  .prompts('npc_voice')                                                    // used at run time: prompts/npc_voice.md
  .hooks({
    beforeTurn: (ctx) => {
      const voice = loadPrompt('npc_voice');                               // the pinned text, by declared id
      ctx.log('info', 'voice loaded', { chars: voice.length });
    },
  });
export default bundle({ app: 'rpg', roots: [dm], session: { exposed: [dm] } });
```

```yaml
# the configuration: replace the shipped dm_intro with the store's, at its stable tag
prompt:
  dm_intro: store:dm_intro@stable      # or store:dm_intro@latest, store:dm_intro@v3, { text: "…" }
```

(`arbor settings set prompt.dm_intro=store:dm_intro@stable` stages the same key
into the app's draft.)

- **`fromPrompt(id)`** is instructions: the runtime replaces it with the
  pinned text before the loop runs, as it does `var:`. It declares the
  prompt `{id, source: "file"}`, and the build requires `prompts/<id>.md`
  (`prompts/missing-file`). `fromPromptFile(id)` is its deprecated alias.
  `fromPrompt(id, { ref })` — the retired explicit store reference — still
  emits `prompt:store:<id>@<ref>`, and the linter refuses it
  (`prompts/ref-in-bundle`: a bundle names no store version; declare the
  prompt with fromPrompt(id) and give its value in the configuration).
- **`.prompts(...)`** on an agent, or `bundle({ prompts: [...] })`, declares
  the prompts code loads at run time: a bare id (`'npc_voice'`, a shipped
  file) or `{ id, source, ref? }` (source `file` or `store`). Calling it again
  adds. (`'store:x'` still declares an explicit store prompt, which every
  session then needs from the store; prefer a shipped default.)
- **`bundle()`** collects every declaration into `manifest.prompts`
  (`[{"id", "source", "ref"?}]`), once per source and id; one source and id
  at two refs throws (a session pins one version of each).
- **`loadPrompt(id, { source?, ref? })`** from `arbor:prompt` (no grant: it
  reads the app's own pinned data) is a synchronous lookup **by the declared
  id**: the shipped default, or what the configuration's `prompt.<id>`
  pinned in its place. `source` names the declaration when an id is declared from two
  sources (without it that throws `say which`); a prompt the session did not
  pin throws `… is not pinned for this session: declare it with
  .prompts('<id>')`; a `ref` must be the one the bundle declared. Call it in
  a hook or a tool: while the build evaluates the bundle there is no
  session, so a top-level call fails the build.
- **`prompts/<id>.md`**: the build reads every `.md` directly under the
  app's `prompts/` directory (not subdirectories) into
  `manifest.prompt_files[id]` and declares each one the bundle did not as
  `{id, source: "file"}`, so `loadPrompt(id)` works for any shipped file. A
  file name that is not a prompt id fails the build. Whatever
  `prompt_files` the bundle's `manifest()` returns is replaced.
- **The configuration's value** (`prompt.<declared id>`, one of the three
  forms above) applies to every declaration of that id. A key that names no
  declaration of the release is the warning `unused` (a draft may precede the
  release that adds it). A pointer its source cannot resolve **blocks**
  publishing a revision (`prompt.<id>`, `not_found`) and fails session
  creation (`not_found.prompt` / `not_found.prompt_tag`), as a missing store
  prompt always did.
- **Pinning.** `CreateSession` resolves every declaration (and every
  `prompt:` instruction reference) once, through the configuration's value
  when it gives one, else the declaration's own source, with a variant's or a
  probe's overlay over the revision's document first (one path), and writes
  `session.params.prompts = {"<source>:<id>": {text, from, version?}}`, keyed
  by the declaration, `from` the pointer as written that chose the text
  (`text` for an inline one) and `version` the store version it resolved to
  (none for a file or a text): `style` given `store:style@stable` pins
  `"file:style": {text, from: "store:style@stable", version: 3}`, and
  `prompt:file:style` instructions read it. A pointer to a movable tag is
  resolved per session, so two sessions of one revision may pin different
  texts; an evals run resolves every pointer once at its start and its cells
  pin that resolution. A turn whose instructions name a prompt the session did not pin
  fails with `not_found.prompt` naming the key (session creation refuses
  that first).

### Hooks

The runtime owns the loop; hooks decorate it and never shadow it silently.

| Hook | When | May |
|---|---|---|
| `boot(ctx)` | the boot turn; no loop. A spawned child's boot that carries a task (`args.task`) is also its first turn: `boot` runs, then the turn's hooks and the loop over the task | greet, seed state |
| `beforeTurn(ctx)` | before the loop | rewrite `ctx.messages` (the loop sees the result); `return ctx.answer(text)` to skip the loop: the only way |
| `turn(ctx, next)` | around the loop | middleware; `next()` runs the default loop and returns a `TurnResult`, which the hook must return. Rare |
| `afterTurn(ctx, result)` | after the loop, before commit | edit `result.reply` (ignored when `result.streamed`), stage effects, set state; a typed agent's `result.value` is the checked value, replaced or edited here (the text follows it; a value that breaks the schema fails the step at the emit) |
| `report(ctx)` | a `child_report` is in the batch, before `beforeTurn`; and one that arrives while the turn runs, merged at the next step boundary, before the model reads it (`ctx.messages` is what was merged) | deterministic fan-out without asking the model; mid-turn, what it stages is the step's, as a tool handler's is, and a throw ends the loop and fails the turn |
| `terminate(ctx)` | the final turn; no loop | extraction, outcome events |
| `onModelFailure(ctx, failure)` | the gateway exhausted every candidate, or a typed reply ran out of its retries (`model.invalid_reply`) | `return ctx.answer(text)` to reply in the model's place and commit; return nothing and the failure stands (crash policy). `failure` is `{ code, reason, retryable }`; it is in the step's record either way |

Order within a turn: `report` (if a child report arrived) → `beforeTurn` →
`turn(next)` → the loop → `afterTurn` → the reply is emitted. The `report`
hook runs for every child report: one that arrives while the loop runs is
merged at the next step boundary (model.md §7.2) and the hook runs over what
was merged before the model reads it, its state change and sends staged on
the step as a tool handler's are. Module hooks
run before the developer's at each point; the first `beforeTurn` answer
wins; `turn` hooks nest with the first attached outermost. A hook that
throws fails the step; nothing it staged is committed and the runtime's
crash policy applies: under `onCrash: retry` the turn runs again at once, up to
`lifetime.maxRetries` times (3 by default, at most 10), then the actor parks
(`max_retries`). An error the node refused with a `req.invalid` code that is
not retryable (a module the bundle does not declare, `req.invalid.module`; an
actor with no receive, `req.invalid.no_receive`) is not retried: the actor parks
at once (reason `invalid`). Once the session's budget is spent a crash is not
retried either: the turn ends with an `error` entry `{code: budget_exhausted}`.
Either park, and that entry, carry `crash: {code?, reason}`.

Waiting is the agent's own (docs/2026-10-04-design-agent.md decision 1): the kernel
wakes an agent for whatever arrives, and the loop **passes** a batch that does
not complete what the agent waits for. While a `join` is pending, a batch of
nothing but child reports that leaves a joined child unreported is consumed
and journaled, the join is pruned, and the model is not called; the report
that completes the join (or the join's deadline, or anything that is not a
report) runs the turn, which reads every report. While calls are held, a
batch that does not answer every held call (an answer or a timeout each,
counting the answers an earlier pass recorded) passes: the answers it brought
are recorded in the agent's state, what else it brought waits with the
record, and the turn that completes the record applies every answer before
the model runs. A pass is no turn of the agent's: it runs `report` (a report
arrived) and none of a turn's hooks (`beforeTurn`, `turn`, `afterTurn`), the
loop consumes and records the batch, and nothing is said. The host says it is
a pass before the hooks would run (`domain.TurnPasses`: the held calls in the
state and the batch, or the pending join and the batch's reports), so a
`beforeTurn` that answers never keeps a held call's answer from the loop. On the
turn that completes the record, a `beforeTurn` that answers still has the loop
settle it first (`domain.TurnSettles`): the answers are applied and journaled, an
approved call runs, no model is called, and the hook's answer is the reply.

A delivery reaches an agent as the entry itself; its hooks read it as they
did before bindings: a `.wiretap()` delivery as a `wiretap` message
(`WiretapPayload`), a session fact (`participant_joined`, ...) as a
`client_event` whose payload's `type` is the fact, a child's report and
notices as they are.

An agent's projection is built for it from its own state: its status
(`set_status`, the host's `reported`), its summary, its phase
(`ctx.transition`) and the calls it waits on. The loop's own notes about a
turn (the window was compacted, a skill was loaded, a held call was asked or
answered, a model call failed, a guardrail acted) are recorded on the step
that made them as notes of type `loop.<kind>`, not as events; the console
shows them in the step's activation. What something outside must hear (a
model failure, the guardrail and budget notices, the supervisor's diagnoses and
actions, an extraction) is also emitted as the entry of that kind it was.

`TurnResult<V>` is `{ reply?: string; value?: V; streamed: boolean; answered: boolean }`;
`value` is set only on a typed agent, `V` the reply's type ("A typed reply").
`streamed` means the runner already delivered the reply to the client as
tokens, so it is final. Hooks and tool handlers may be sync or async;
everything on `ctx` that only stages an effect is sync, everything that is
I/O on the node (`scratch`, `memory`, `llm`) is async.

### The hook ctx

| Member | Shape | Does |
|---|---|---|
| `ctx.session` | `{ id, vars, inputs, labels, params }` | pinned at creation; `vars` from settings, else the bundle's defaults; `inputs` from the caller |
| `ctx.agent` | `{ id, urn, name, parentId, status, phase, state, inbox }` | this agent's row at claim; `state`/`phase` follow `setState`/`transition` within the turn; `inbox` (read-only, `{ refuse, reason?, message?, by?, at? }`, `refuse` empty when it accepts everyone) is the inbox control as of this point in the step, a `refuse` or `accept` earlier in it reflected |
| `ctx.participants` | `readonly ParticipantInfo[]` = `{ id, role, name?, present }[]` | the session's present participants, in id order (a participant who left is not listed); no subject or audience reaches the sandbox. Empty for a session with none |
| `ctx.messages` | `AnyMessage[]` | the batch, typed by kind: `m.kind === 'user_msg'` gives `m.payload.text` and `m.speaker?` (`{ participant, role }`, the message's own), `child_report` gives `{ text, value?, exit_reason? }` (`value` a typed child's reply), `wiretap` gives `WiretapPayload`, `wake` gives `{ kind?, payload? }`, `undeliverable` gives `Undeliverable` (a message this agent sent that came back: `{ reason, to: { id, definition }, id, kind, payload }`; the model reads it as one sentence naming who did not get it, then the message). Assignable in `beforeTurn` |
| `ctx.answer(text \| value)` | → `Answer` | return it from `beforeTurn` (or `onModelFailure`) to reply without the loop; a typed agent's (`.reply(schema)`) answer is its value, `ctx.answer({ ... })`, and text there throws, as an object does on any other agent |
| `ctx.emit(kind, payload, { for })` | effect | **hooks only**: the agent speaking. `for` addresses one participant (`'<id>'` or `{ participant }`) or a role (`{ role }`), as an actor's emit does; default everyone. A root (exposed or not) or an exposed child → outbox event; an unexposed child → `child_report` (`reply` as is, others wrapped `{kind, payload}`); `outcome` is an outbox event from anyone. The platform's own kinds (`error`, `status`, `call_waiting`, `call_settled`, `approval_required`, `retract`, `fallback`, `tool_progress`) are refused; `reply`, `outcome` and kinds of your own are yours. Inside a tool handler it throws: a tool returns a result, records an event (`ctx.event`) or reports progress (`ctx.progress`); only the agent speaks to clients |
| `ctx.send(to, kind, payload)` | effect | message to an agent id, `'parent'`, or a root a peer edge reaches: a singleton's name (`'bot'`), one open instance (`'assistant[p2]'`; none open throws `conflict.not_addressable`, a send never opens one) or every open instance (`'assistant[*]'`, one message each, none when there are none). From a hook it commits with the step; from a tool handler with the checkpoint that journals the call (as a Go tool's sends do), so a long turn's early sends do not wait for its end; a spawn and a close from a tool handler likewise |
| `ctx.instances(definition)` | async → `{ id, key }[]` | the open instances of an instanced root this agent reaches by a peer edge, in creation order: the members `'<definition>[*]'` reaches, for a hook that chooses |
| `ctx.cost(micros, { name?, source? })` | effect | from a tool handler: what the call cost, reported on the call's handle when the handler returns and recorded against the call; from a hook: an `ext` record on the step (`name` default `hook`) |
| `ctx.progress(text)` | effect | **tool handlers only**: what the call is doing ("searching…"), for whoever watches the agent now: a `tool_progress` frame `{call_id, tool, text}` on its live stream, never journaled, never on the ledger or in the outbox. At most one frame per call per 250 ms (the rest dropped), text cut at 200 characters, and only on an exposed root that passes progress on (its exposed entry's `events.tool_progress`; default: a root whose gate admits operators' audiences only). From a hook it throws |
| `ctx.needsApproval(reason, { to? })` | → `Hold` | **tool handlers only**: `return ctx.needsApproval('refund over $100')` holds the call for a person's approval (see "Held calls"); `to` names the addressee (`'operators'`, `{ role }`, `{ participant }`); on approve the handler runs again with `ctx.approved` set, so nothing the held run staged lands; settled once, and never by a crash: [CALL-1](quality-report.md#call-1-settled-at-most-once), [CALL-2](quality-report.md#call-2-never-decided-by-nobody) |
| `ctx.pending({ correlation, timeout? })` | → `Hold` | **tool handlers only**: `return ctx.pending({ correlation: jobId, timeout: '30m' })` holds the call for long-running work; the completion is its result (default timeout 1h). The handler never runs again, so what it staged before the hold (a send, a spawn, a label, an event) lands with the step that holds the call. Only the handler holds: a `before` or `after` that returns a hold fails the call; the timeout always comes: [CALL-3](quality-report.md#call-3-settled-at-least-once) |
| `ctx.approved` | `{ by, note } \| null` | **tool handlers only**: the approval this invocation carries; null on a first run and in hooks |
| `ctx.idempotencyKey` | `string` in a handler (`ToolCtx`), `null` in a hook | **tool handlers only**: this call's idempotency key, the call's id as the model response recorded it (`docs/model.md` §3.3): the same on every run of this call (an approval's re-invocation, a `retry`'s attempts), another for another call or in a fork; hand it to what you change outside (`headers: { 'Idempotency-Key': ctx.idempotencyKey }`); `string` in a handler, `null` in hooks. What a crash does with the call, and what the key saves: [CALL-6](quality-report.md#call-6-a-call-in-flight-at-a-crash-needs-no-person) |
| `ctx.completionToken()` | `string` | **tool handlers only**: this call's completion token: hand it to the job you start; its holder may answer the call |
| `ctx.event(kind, payload)` | effect | a state transition of your own extension, not a log line: you must be able to rebuild your state from your events. `kind` is namespaced lower snake case (`tldr.toolset_loaded`, `^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`), `payload` JSON of at most 64 KB; a bad one throws and nothing is staged. Lands in the ledger as an event: from a hook with the step, from a tool handler with the checkpoint that journals the call (like `call.RecordEvent` on a Go tool's `domain.ToolCall` handle) |
| `ctx.summary(text)` | effect | the step's own one-line summary for the console's ledger (`looked up order 42`): the step's `arbor.summary` note (`{text}`, at most 120 characters, whitespace folded, cut at a character), one a step, the last call winning (the commit keeps the last). From a hook it lands on the step the hook's effects commit with; from a tool handler on the checkpoint that journals the call's result (a Go tool records it as `call.RecordEvent("arbor.summary", {text})`). Never emitted; plain text that whoever reads the ledger reads, so never a secret. The shipped behaviors write their own: the workspace (`ran go test ./...: exit 1`, `edited slug/slug.go (+3 −1)`, `pushed arbor/s1/repo to app`, from its facts, never a file's content), the relay (`relayed text to role employee`), the A2A task (`task working → completed`). The agent loop writes none of its own: the ledger row's `model.text_preview` says what the model said |
| `ctx.spawn(template, args, { name?, summary? }?)` | effect → `{ id, name }` | child of a definition in this bundle; id and name generated eagerly (see "names" above: a taken or invalid name throws) |
| `ctx.wake({ in, kind?, payload? })` | effect → handle | self-addressed timer; returns its handle (the message's id), as `ctx.send` does; how late it can be: [WAKE-1](quality-report.md#wake-1-a-due-message-is-taken) |
| `ctx.withdraw(handle)` | effect → `{ withdrawn }` | from a hook or a tool handler: take back a `wake` or a `send` to this agent's own id that is still pending ("Timers and withdrawal"); `false` when there was nothing to take back, never an error |
| `ctx.terminate(childId?)` | effect | see below |
| `ctx.setState(patch \| fn)` | effect | durable state, replaced at commit. A patch is a shallow merge: a key it holds `undefined` is left as it is, `null` is a value, and a nested object replaces the old one whole (an undefined key inside it is dropped by the encoding). A function maps the current state to the whole new one, so a key it returns `undefined` is dropped from the state |
| `ctx.transition(phase)` | effect | the agent's phase: kept in its own state (`AgentState.Phase`), shown in `ctx.agent.phase`, its projection and the `agent.phase` facet |
| `ctx.setLabel(key, value)` | effect | key must be declared `mutable` by `.labels()`; validated on the host |
| `ctx.refuse(roles?, { reason?, message? }?)` | effect → the control | **hooks only** (a tool handler throws; the model has no tool for it): refuse the user messages of these roles while this agent stays open (docs/model.md §2.2 "The inbox control"). A refused role's post comes back `conflict.inbox_refused`, `message` (at most 500 characters) its reason, and nothing lands; the session keeps running. A second call adds its roles and keeps the words it is not given; no roles is every role the app declares, expanded to the list now (`refuse()` then `accept(['employee'])` reopens one). A role the app does not declare throws `req.invalid`. A client event, a child's report and a peer's send still land; a service and an operator are never refused. The control is kept in the agent's own state (`setState` neither clobbers nor drops it) and its projection, and the step emits one `inbox` entry when it changed it. An operator sets the same from outside (`arbor admin session inbox`, by `operator`) |
| `ctx.accept(roles?)` | effect → the control | **hooks only**: take these roles' user messages again, or everyone's with no roles |
| `ctx.scratch.get/set/del` | async | per-agent ephemeral cache with TTL (Redis in production); not durable state |
| `ctx.memory.read/text/write/list/delete` | async | the memory module's notes, for an app that declares `uses.memory` (see "Memory"); every write idempotent on its call id |
| `ctx.use(module).call(method, args, { id? })` | async | any module the bundle declares in `uses`; the call id is `tool:<call>/<n>` inside a tool handler, else `turn:<agent>:<first message>/<label>/<n>` |
| `ctx.extract(facts)` | effect | at most 100 `{ subject, predicate, object, valid_from?, valid_to?, source? }` facts (`subject` and `predicate` required), each field at most 400 characters, recorded as one `memory_extracted` entry |
| `ctx.outcome({ status, end_reason?, summary?, artifacts? })` | effect | the session's outcome, emitted as the `outcome` outbox kind (`end_reason` defaults to `resolved`) |
| `ctx.endSession({ status?, end_reason?, summary?, artifacts?, successor? }?)` | effect | **a root declared `endsSession: true` only** (in `agent()`'s or `actor()`'s config; a non-root declaring it fails the build): ends the whole session with this step. The outcome is recorded (`succeeded`/`resolved` unless it says otherwise; left out after an `outcome()` in the same step, the hook's stands), every other live root and this actor's children are terminated with their subtrees, this actor closes, and the session closes with its last actor. Anyone else throws `req.invalid`. `successor: { params?, labels? }` names the session that continues this one (continue-as-new, model.md §2.1 "The successor"): the outcome carries it, and the kernel opens it once this session has closed, in the same partition (its partition input overruled), through the same ingress at the same entry root, on the revision the ingress gives then, as this session's creator with its present participants; under a `once` partition it throws `req.invalid.successor`. Nothing is copied: write what the next session needs to the partition's memory before ending. An actor's ctx has it too; the model of a declared agent gets the `end_session` tool (`summary?`, `status?`, and `successor?` unless the partition runs once), which no other agent sees. `terminate()` ends the caller and, in the commit, its live descendants (an actor's own close ends its subtree, model.md §2.8); a child with `close_on_report` that closes on its first report ends its own sub-children the same way |
| `ctx.log(level, msg, attrs?)` | sync | slog on the node, stamped with session, agent, epoch and step facets, trace and span ids, and `source=script`; readable at `GET /v1/apps/{app}/sessions/{id}/logs` |
| `ctx.llm.text(prompt)` | async | a one-shot model call under the node's base policy, recorded as the loop's are: its exchange (purpose `llm_text`) and a host entry of its own step carrying its `llm` cost record (model, usage, cost, the exchange's ref); a resumed turn gets the recorded text back without calling the model (`script.LLM` returns the text with what served it, what it cost and the exchange) |

There is nothing ambient in the sandbox: no `fetch`, `setTimeout`,
`console`, `require`, `process`. `Date.now()` reads the injected clock and
`Math.random()` the injected random source: the node's, or, when the session carries a
seed (`params.seed`, a trial's: docs/model.md §2.12 "Intercepts"), one seeded by it per
activation, so a trial's draws repeat under one seed.

**The principle: `ctx` is turn-scoped effects; capabilities with authority
are `arbor:*` imports.** Everything on `ctx` either stages something the
step commits (`emit`, `send`, `spawn`, `event`, ...) or reads what the turn
already has. Anything that reaches beyond the turn with authority (the
network, secrets, a vendor API) is a host module the bundle imports from
`arbor:*`, and the import is the grant (docs/2026-10-10-design-application.md §5): the
build records the bundle's imports in the manifest (`imports`,
bundle-level), a session pins every one of them, and the sandbox resolves
only what the session pinned. An environment may refuse a module with the
settings' `capability.<module>` (`capability.arbor:http: false`, or
`{"hosts": [...]}` to allow it only to some hosts); session creation then
fails first, `auth.forbidden.capability` with a detail
`capability.arbor:x`, and a module the node does not have fails it with
`unavailable.capability`, so neither is a mid-conversation surprise.

| Module | Reaches outside | Exports |
|---|---|---|
| `arbor:crypto` | no (pure) | `sha256(data)`, `hmacSha256(key, data)`, `randomUUID()` |
| `arbor:prompt` | no (reads the session's pinned prompts) | `loadPrompt(id, { source?, ref? }?)` (see "Prompts") |
| `arbor:http` | yes | `endpoint(name)`, `request(req)`, `isHttpError(e)` (see "Outbound HTTP") |
| `arbor:node` | yes (the node's own API, in process; needs a policy) | `node`, `isNodeError(e)` (see "The node's API") |
| another registered module (`script.Modules.Register`) | as it says | its own |
A module that delivers its own message kind types it by augmenting
`Payloads`: `declare module '@arbor/sdk' { interface Payloads { ticket: { id: string } } }`.

### Outbound HTTP

The sandbox has no `fetch`. A bundle reaches an HTTP API through
`arbor:http`, and only the endpoints it declares (docs/2026-10-10-design-http.md):

```ts
import { endpoint, request, isHttpError } from 'arbor:http';

const billing = endpoint('billing');   // throws when the bundle declares no "billing"
const res = await billing.get('/invoices/42', { query: { expand: 'lines' } });
if (!res.ok) ctx.log('warn', 'billing said no', { status: res.status });

export default bundle({ app: 'support', roots: [desk], session: { exposed: [desk] }, http: {
  billing: { url: 'https://billing.example/api/v2', auth: { header: 'Authorization', prefix: 'Bearer ' },
             methods: ['GET', 'POST'], idempotency: 'Idempotency-Key', timeout: '10s' },
} });
```

The declaration never holds a secret. The app's settings grant the module
(`imports: ["arbor:http"]`) and give each endpoint its environment's values,
`http.<name>.{url, credential, headers, timeout}`; a credential is
`secret:<ref>` or `${VAR}` (resolved where it is used, never stored resolved; `${VAR}` reads a
process variable only when the node lists it, `--env-refs`, and the plane is the home of a
credential)
or a literal, which every read shows as `[redacted]`. A session pins the
declaration and the settings together, so it never sees a URL change.

An endpoint has `get`, `head`, `delete`, `options`, `post`, `put` and `patch`,
each `(path, { query, headers, json | body, timeout, maxBytes })`; `request({
endpoint, method, path | url, ... })` is the same call in full, and an
absolute `url` must be on the endpoint's origin or one of its declared
`hosts`. A path stays under the endpoint's URL. A call may not set `Host`,
`Content-Length`, `Connection`, `Transfer-Encoding`, `Cookie` or the
credential's header. The answer is plain JSON: `{ ok, status, headers,
contentType, bytes, text?, json?, bodyRef?, exchange, replayed }`. A non-2xx
status is an answer, not an error; an `HttpError` (`isHttpError(e)`, with
`code`, `reason`, `retryable`) is a call refused or failed:
`req.invalid.http`, `not_found.http_endpoint`, `auth.forbidden.http_host`,
`conflict.cap_refused`, `unavailable.http_credential`,
`unavailable.http_timeout`, `unavailable.http_connect`,
`conflict.http_response_too_large`.

**Each call is recorded.** In a receive or a hook it is a recorded call of
its own, with no `ctx.call` around it: a step entry of role `host` (the
console's ledger shows it as "HTTP GET billing /invoices/42 → 200 · 182 ms"),
committed at once. A turn resumed after a crash gets each recorded answer
back, matched by the request (method, URL, body) and its occurrence in the
turn, with `replayed: true` and nothing sent; a call with no record runs.
A timeout or a failure to connect is recorded too, so the resumed turn takes
the same branch. In a tool handler the tool call is the record, as for a Go
tool: the exchange is an `http.exchange` event on the call, and a crash
mid-handler leaves the call to the loop's resume rule, which reads the
tool's `annotations` ("Script tools"): by default a read-only or idempotent
tool runs again under the same key, destructive or not; any other is
journaled "outcome unknown" and not run again (unless its `interrupted`
setting asks a person or parks), and the service may have seen it (hand it `ctx.idempotencyKey` so a later look-up or
a repeat can name the call; an unsafe call to an endpoint that declares
`idempotency` carries a stable key in that header; [CALL-6](quality-report.md#call-6-a-call-in-flight-at-a-crash-needs-no-person) works the case through). The request
and the response as made, redacted, are an artifact of the session
(`GET /v1/apps/{app}/sessions/{id}/http-exchanges/{ref}`, a ledger reader's read).

**Limits.** A call reaches the public internet over https and nothing else:
loopback, private, link-local (the cloud metadata address among them) and
CGNAT addresses are refused, after resolution and again at connect, unless
the operator allows them (`--http-allow <CIDR|host:port>`, which also allows
plain http there); the node's own address is refused even then (`arbor:node`
is the in-process way to the node). Redirects are followed only on the same
origin, at most three. Bodies: 1 MiB out, 5 MiB in (`--http-max-*-bytes`,
`maxBytes` lowers it); a timeout is the call's, else the endpoint's, else
10s, at most `--http-max-timeout` (60s). A call adds to the meter:
`http_calls`, `http_bytes_out`, `http_bytes_in`, and per endpoint
`http_calls.<name>` and `http_bytes_in.<name>`, which the settings' `app.caps`
cap like any counter (a reached refuse threshold refuses the call before it
is sent). Every call has a span `arbor.egress.request` carrying the trace
context outward (`traceparent`; baggage only to an allowed host).

### Connections

A connection is an authorization the app needs to reach a downstream service as someone:
a person's Jira, the app's GitHub, a tenant's directory (docs/2026-11-10-design-connections.md). The
bundle declares each by its own name; the environment holds the recipes (how a provider
authorizes, an admin's record) and, once a holder authorized, the tokens, in its secret
plane. Code never sees a token.

```ts
export default bundle({ app: 'support', roots: [desk], session: { exposed: [desk] },
  uses: {
    connections: {
      jira:   { provider: 'atlassian', scopes: ['read:jira-work', 'write:jira-work', 'offline_access'] },
      github: { provider: 'github', scopes: ['repo'], as: 'app' },
      team:   { provider: 'microsoft', as: 'partition', role: 'admin' },
    },
  },
});
```

- `provider` names a recipe: one Arbor ships (`atlassian`, `atlassian-mcp`, `github`,
  `google`, `microsoft`; an admin completes it with the client registered there) or the
  environment's own. A publish is refused while a declared connection's recipe is absent or
  not completed (`connections.<name>.provider`); a scope the recipe does not list is a
  warning.
- `scopes` is what the authorization asks for: declare the least the app needs. A
  connection that declares none gets the provider's defaults, which at Atlassian were twenty
  scopes, write among them (the live test, `docs/live/connections-atlassian-2026-11-10.md`
  §8), so its publish warns (`connections.<name>.scopes` `none`: "the provider's defaults
  apply; declare what the app needs") and `arbor release capabilities` says "no scopes
  declared". A change of scopes needs each holder's new consent (revoke, connect again).
- `as` is who holds it: `'participant'` (the default: the person an actor acts for, its
  principal), `'app'` (one authorization for the whole app, by an admin), `'partition'` (one
  per tenant, by a member of `role`; the app must be partitioned), or a list of them in
  order.
- The names are a literal union: `ConnectionName<typeof b>` is `'jira' | 'github' | 'team'`
  for the bundle above.
- Seed 23 (`examples/seed/23-connections`) is the worked example: each person's own worker
  reading their own Jira through Atlassian's remote MCP server (`provider: 'atlassian-mcp'`),
  a shared desk routing to it, a schedule asking each present person's worker.

A holder authorizes through the node: `POST /v1/apps/{app}/connections/{name}/authorize`
answers the provider's URL; the provider sends the browser back to the node's callback
(`--public-url` + `/v1/connections/callback`), which stores the tokens.
`GET /v1/apps/{app}/connections` is the holder's status (connected, the scopes granted,
when it was obtained and expires, whether it expired, and `refresh`: whether a refresh
token is held; never a token); `GET /v1/apps/{app}/connections/declared` is what the app
declares (`{name, provider, as, scopes, role?}`), no holder read; `DELETE
/v1/apps/{app}/connections/{name}` revokes. From a terminal: `arbor connections
list|authorize|revoke --env <env>` (list prints "refresh token held" or "no refresh
token"). A token expiring within a minute is refreshed by the node at its next use, one node
under a lease, the record rotated and `obtained_at` moved; a refresh the provider refuses
marks the connection expired, and the next use holds until the holder authorizes again.

A front end renders its connect buttons through `@arbor/client` before any call holds:

```ts
const arbor = connect({ url, token });
const declared = await arbor.declaredConnections('support');      // [{ name, provider, as, scopes, role? }]
const session = await arbor.sessions.open('support');
const mine = await session.connections();                 // [{ name, connected, expired, refresh, scopes, expiresAt?, … }]
const { url: link } = await session.connect('jira', { returnTo: location.href });
location.assign(link);                                    // the provider, then the node's callback, then returnTo
```

**Using a connection** (N3). Code names a connection; the node adds the token at the
egress, outside the sandbox and the ledger, for the holder the actor's principal picks:

```ts
const jira = endpoint('jira');               // http: { jira: { url, auth: { connection: 'jira' } } }
const r = await jira.get('/rest/api/3/myself');  // Authorization: Bearer <the holder's token>
```

- An `arbor:http` endpoint with `auth: { connection: 'jira' }` gets `Authorization: Bearer`
  at send time (no settings credential; a call may not set the header). The record says
  which connection and whose token it carried (`connection`, `holder`, and `acted_for`
  when it was a participant's), never the token. A 401 from the downstream expires the
  connection: the next call holds again.
- An MCP server of the node's tools file bound to a connection (`connection: jira` on the
  entry, or an `mcp` recipe of the server's URL that a declared connection names) is one
  session per holder with their bearer; its tools are listed per holder, and each call is
  recorded as an `mcp.call` event with the holder and `acted_for`.
- The holders are tried in the declaration's order (`as: ['participant', 'app']`): a
  participant's only for an actor acting for one, a partition's only in a placed session,
  the app's always; the first with a live token is used. A person's own token wins when
  she has one, the app's stands in otherwise, visibly (holder `app`, no `acted_for`).
- **The principal rule, as the model meets it**: an actor acting for the app asking for a
  participant-only connection is refused before anything leaves,
  `auth.forbidden.connection_principal`, "this actor acts for the app, not a participant;
  send the work to the participant's actor". Give each person their own worker
  (`.instance('participant').principal('opener')`) and send it the work. There is no `as:`
  argument anywhere: the model never names a holder.

**The hold.** A call whose holder has no live token does not fail: in a tool handler the
tool call is held for the holder (a client hold addressed to the participant, the
partition's role, or the operators for the app's), the `call_waiting` signal carrying
`connection` and `url` (the authorize link, withheld from anyone who may not answer the
call). The holder opens the link; the node's callback stores the tokens and answers every
call waiting on that holder's connection; the tool runs again with the token. The model
sees a pending result, then a result. Past the hold's timeout (an hour) the call reads
"timed out: the person did not connect jira in time". An A2A task waiting on a
connection its caller authorizes reads `auth-required` with the link.

```ts
handler: async (_args, ctx) => {
  await ctx.needConnection('jira');          // onboarding: holds the call until connected
  return { me: (await jira.get('/rest/api/3/myself')).json };
}
```

- `ctx.needConnection(name)` asks ahead of any call: connected, it resolves with the
  status; not, in a tool handler the call holds (as above); in a hook or an actor's
  receive, which have no call to hold, it throws a `ConnectionNeeded`
  (`isConnectionNeeded(e)`, `code: 'unavailable.connection_needed'`) carrying `connection`
  and `url`: tell the person, and the next message after they connect finds the token.
  An `arbor:http` call in a receive throws the same.
- `ctx.connections.status(name)` is `{ name, holder, connected, expired?, scopes?,
  expires_at? }`, never a token.
- Both take only declared names when the app registers them:
  `declare module '@arbor/sdk' { interface Register { connections: typeof connections } }`
  over a `const connections = {...} as const satisfies ConnectionsDecl` the bundle uses.

### The relay: a parent answers its child's hold

`arbor:relay` is how a parent's code answers an approval its child holds for it
(docs/2026-12-19-design-child-holds.md). The child's approval is addressed to its parent
(`to: { parent: true }` on a guardrail rule: `approve`, or `allow` for the approval the
tool asks for itself), the parent is told in the step that holds it (a `child_event` with
`event: 'held'`, the call's id, tool and expiry, never its arguments or prompt: the event travels a stream),
reads the call, asks whoever decides, and answers:

```ts
import { relay } from 'arbor:relay';
await relay.hold({ child, callId })                                  // { call_id, tool, prompt?, arguments?, expires_at }
await relay.answer({ child, callId, approved, note?, decision? })    // decision: the id of the message that carried it
```

The answerer and the session are the activation's own, never options (an option naming
one is refused). Only the child's parent answers, and only a hold addressed to it
(`auth.forbidden` otherwise; `conflict.no_pending_approval` when it is no longer waiting). The
person a decision is attributed to is never named by the code either: `decision` is the id of the
message that carried it (`m.id` of a message in the batch), and the answer is attributed to that
message's speaker, read from the message, which must have been posted to this actor by a participant of
the session (`auth.forbidden` otherwise); the answer row then says who decided (`by`) and who passed it
on (`posted_by`). With no `decision` the relay answers as itself. An operator still answers any hold. Both
calls are recorded, like the node's. The SDK's `relayHolds({ answer: (a) => relay.answer(a), hold: (a) => relay.hold(a) })`
does the asking for an A2A task (`ctx.task.needInput`) and reads the caller's reply. The import is the
grant; `capability.arbor:relay: false` refuses it.

**The app's code is the authority.** What bundle code passes to `relay.answer` decides the child's call.
Code that builds `approved` from a model's output (a reply, a tool result a model shaped) lets the parent's
model approve what its child asked a person about. Seed 25 passes the A2A client's own message and nothing
else; an app that wants a policy writes it in the open, in its code.

### The node's API

`arbor:node` is Arbor's own API from actor code: a health monitor reading
its stats and sessions, an assistant tuning its own settings and prompts, a
steward reading another app's sessions and staging its drafts
(docs/2026-10-11-design-node.md). The module calls the use cases in process, never
the node's HTTP API, and each answer is the API's own body for the route,
so the console and actor code read one shape.

```ts
import { node, isNodeError } from 'arbor:node';

await node.stats({ app?, by?: 'app' | 'revision' | 'ingress' | 'actor' | 'model', window? })
await node.sessions.find({ app?, status?, label?, partition?, limit? })
await node.sessions.get(id); await node.sessions.costs(id)
await node.sessions.ledger(id, { after?, limit? }); await node.sessions.terminate(id)
await node.settings.get(app?, kind?)            // 'effective' (default), 'defaults', 'environment', 'overrides'
await node.settings.put(app, patch, { kind?, publish?, note? })
await node.prompts.list(app); .get(app, id); .put(app, id, text); .tag(app, id, tag, version)
await node.revisions.publish(app, { note?, release? }); await node.revisions.list(app); await node.releases.list(app)
await node.labels.set(app, label, revision); await node.labels.list(app)
await node.drafts.get(app); .stage(app, draft); .review(app); .publish(app, { note? }); .discard(app)
await node.apps.list(); await node.nodes.list(); await node.sheet(app)
```

Where a call takes an app, `undefined` or `null` is the importing app.
`settings.put` merges the patch into the document (RFC 7386: `null`
removes a key; `overrides` by default, `environment` allowed, never the
deploy's `defaults`), stores it on the version it read, and publishes a
revision of the release latest runs (strict, as the operator's publish,
with the note) unless `publish: false`: the answer is `{settings,
revision}`. `drafts.stage` takes the body of `PUT …/draft`.

**The import is not the grant.** Acting on the node with no bound would
make any app an administrator, so the environment states the policy:

```json
{ "capability": { "arbor:node": { "scopes": ["admin:read", "settings:write"], "apps": ["self"] } } }
```

`scopes` are the coarse scopes the module acts with (the route's own
scope is checked, as the edge checks it: `admin:write` implies
`admin:read`, `settings:write` and `bundles:publish`); `apps` the apps it
acts on, `self` (the importing app), `*` (every app) or a name. With no
policy, or one without scopes, the module is `refused`: a revision publish
is blocked and session creation fails with `auth.forbidden.capability`.
The session pins the policy; the module acts as `app:<app>` of the
`service` audience with those scopes and no others, so every write says
which app made it. A call is refused before it runs, and nothing is
recorded: a scope the policy lacks is `auth.forbidden`; an app it does not
name, a structural change of the importing app itself (`labels.set`,
`drafts.stage`, `.publish`, `.discard`: an app may tune itself, only another
app may change its structure) and a write of `capability.*` (in a settings
patch or a draft) are `auth.forbidden.capability`. `apps.list` lists only
the apps the policy reaches. A `NodeError` (`isNodeError(e)`) carries
`code`, `reason`, `retryable` and `details`; a use case's own refusal
comes through as it would over the API.

**Each call is recorded**, as an `arbor:http` call is: in a receive or a
hook a step entry of role `host` (`module: "arbor:node"`, `method`, `app`,
`args`, the answer inline or, past 16 KiB, as an artifact), committed at
once; in a tool handler a `node.exchange` event on the call. The record of
a settings write keeps the patch as the API shows a document, a literal
credential redacted and a reference kept as a reference. A turn resumed
after a crash gets each recorded answer back, matched by the method, the
arguments (canonical JSON) and the occurrence, without calling the use case
again: reads and writes alike. A crash inside a tool handler leaves the
call to the resume rule, as for an HTTP call there: "outcome unknown" (its
writes may have landed, and the handler is not run again) unless the tool
declares itself read-only or idempotent (it runs again under the same key)
or its `interrupted` setting says otherwise (`ask`, `park`). A call adds `node_calls` and
`node_calls.<method>` to the meter (a reached refuse threshold refuses it)
and has a span `arbor.node.call` with `node.method` and `node.app`.

### Modules

`.use()` accepts anything with the `Module` contract from `docs/model.md` §6:

```ts
interface Module<Ext = {}> {
  name: string; config?: Json; host?: 'wake' | 'wiretap' | 'subagents' | 'clientEvents' | 'labels' | 'context' | 'supervisor' | 'docs' | 'artifacts' | 'heard' | 'run';
  tools?: ToolDef<Ext>[]; extend?: (ctx: Ctx) => Ext; hooks?: Hooks<Ext>; delivers?: MessageKind[];
  refs?: AgentRef[];   // definitions this module wires to; the bundle discovers them
}
```

The built-in capabilities are modules built by the agent methods; `schedule()`
(a `schedule` tool that stages a wake) is the example of a plain one.

### Memory

Notes are the **memory module**'s (docs/2026-10-04-design-resource.md §3): every node
has it, and an app reaches it by declaring it once, in `bundle({ uses })`.
Notes are notes; scope is a filter. A scope is two axes: **across** which
sessions (`session`, the default; `partition`, every session of the app in
this session's partition; `app`) and **among** which actors of them
(`actor`, the writer; `definition`, every instance of the writer's
definition; `subtree`, the writer's spawn group: its parent and the
parent's children, a root's group being itself and its own children; `all`,
the default; or a **group** the declaration names). `actor` and `subtree`
cross no session. An agent's private working memory is `session/actor`.

```ts
export default bundle({
  ..., session: { partition: 'campaign', exposed: [table, whisper] },
  uses: {
    memory: {
      groups: { narrator: [table, whisper] },            // definitions or their names
      notes: {
        world: { across: 'partition', description: 'where the story stands' },
        secrets: { across: 'partition', among: 'narrator' },
        scene: {},                                         // session/all
      },
      scopes: ['session/definition', 'app/all'],           // optional: where an undeclared key may be remembered
    },
  },
});
```

A **declared** note is pushed: its full text is in the tail of every agent
it reaches (`Notes (partition):`, `Notes (partition, narrator):`, …). Any
other key is **indexed**: its key and description are in the tail under
`Working memory:`, its text one `recall` away. Keys are 1–128 characters
with no whitespace or `/`; a bad declaration throws in `bundle()`, and the
node's module checks it again at publish. A partition note in a bundle
that declares no `partition` is `memory/partition-undeclared`, and a write
where the session is in no partition is refused (`req.invalid.partition`).

Every agent of an app that declares memory gets three tools: `remember(key,
text, description?, scope?)` (a declared key is written at its declared
scope; any other key is working memory, or a scope `uses.memory.scopes`
allows), `recall(key)` (a note, or an entry of the transcript index:
`tr:`, `report:`, `span:`), `forget(key)`. A model's `remember` is held to
the hygiene rules (short snake_case keys and texts for working memory,
never a text shaped like a credential or a card number, whatever its key's
name, never an echo of the conversation); a declared note is the
app's and is not held to the length or echo rules. Without the module an
agent has no `remember` and its tail says it has no durable memory.

Bundle code reaches the same operations with `ctx.memory` (a typed surface
over `ctx.use('memory')`; `memory/undeclared` when the bundle does not
declare the module):

```ts
ctx.memory.read(key, { scope? }): Promise<MemoryNote | undefined>
ctx.memory.text(key, { scope? }): Promise<string | undefined>
ctx.memory.write(key, text, { description?, scope?, id? }): Promise<{ key, scope, version, written }>
ctx.memory.list({ scope? }): Promise<MemoryNote[]>
ctx.memory.delete(key, { scope?, id? }): Promise<{ key, scope, deleted }>
```

Every write is idempotent on its call id (the tool call's, the recorded
call's, or the turn's), so a retried step writes once. The module keeps
its own store (memory, SQLite or Postgres tables beside the kernel's); the
ledger records nothing for a note. Operators and participants write through the
module's routes (`/v1/apps/{app}/m/memory/…`: `notes`,
`session/notes?session=`, `partition/notes?partition=`; actions
`memory.read`, `memory.write`); a participant sees the notes among all and
writes only the declared ones among all. A session's notes go when the
session is deleted and are copied to a fork (as they stand when the fork is
made, each actor's to its new id); partition and app notes are shared.

### Supervisor

The forest's supervisor (docs/tasks.md §9) is one definition the SDK builds:

```ts
import { supervisor } from '@arbor/sdk';
bundle({ app: 'care', roots: [front, observer, supervisor()], session: { exposed: [front] } });   // the supervisor stays internal
supervisor({ name?, instructions?, model? })   // instructions are appended to the built-in ones; model is a role ('smart')
```

It is an ordinary agent, so `supervisor().hooks({...})` and the other methods still apply. It emits:

| Module | Config | Why |
|---|---|---|
| `supervisor` | `{}` | the marker: the runtime offers the `supervisor.*` platform tools only to an agent that carries it |
| `wiretap` | `{ source: '*', descendants: true, events: ['park', 'cap_reached', 'turn_crashed'], inbound: [], outbound: [] }` | it hears nothing until an agent of the session parks, crashes a turn, or reaches a cap (a budget line among them) |
| `wake` | `{ on: ['wiretap'], batch: { count: 5, within: '5s' } }` | a burst of parks is one activation |
| `tools` | `{ select: ['supervisor.*'] }` | `supervisor.inspect`, `supervisor.diagnosis`, `supervisor.note`, and in heal mode `supervisor.steer`, `supervisor.terminate`, `supervisor.reply` |
| `context` | `{ max_memory: 50 }` | its notes (`supervisor.note`, `supervisor:<cause>:<n>`) are the memory module's at `app/all`: the app declares `uses: { memory: { scopes: ['app/all'] } }`, or the build refuses the bundle (`build/supervisor-notes`) |

The instructions tell it to inspect once, name the cause (bundle bug, tool failure, provider, budget,
user input), write a one-line diagnosis, and in heal mode heal by replacement (steer the parent to
re-spawn with a corrected task, terminate a parked agent whose work is done or lost, answer for a
parked root honestly); never to unpark, invent, or spend on speculation.

What it may do is **settings**, not bundle: `app.supervisor.mode: observe | heal`, `observe` by
default. In `observe` it is offered only the read and record tools (`inspect`, `diagnosis`, `note`);
`heal` adds the acting ones. The platform states the mode at the end of its instructions, so one
bundle serves both. The leash is its `app.supervisor.cap_micros` in settings: a supervisor that spends past it is
stopped like any other agent, so a storm of parks cannot become a storm of spend.

### Relays

A relay (docs/model.md §3.6) is the second behavior the SDK ships over the actor, beside the
agent's loop: an actor whose receive re-emits each message it receives to the audience that
message calls for. `relay()` returns an actor definition, so everything of `actor()` applies
after it (`.wake`, `.labels`, `.instance`, `.artifacts`, `.subagents`, `.wiretap`), its ctx is an
actor's, and it is a root or a child alike. Seed `20-relay` is the worked example.

```ts
import { agent, bundle, relay } from '@arbor/sdk';

const coach = agent('coach');
const lobby = relay('lobby', {
  roles: ['customer', 'employee'],
  messages: {
    text: {},
    note: { for: { role: 'employee' } },
    whisper: { for: { participant: 'to' } },
  },
  readers: [coach],
  writers: [coach],
  state: { count: 0 },
}).hooks({
  admit: (ctx, m) => (m.body.text === '' ? false : undefined),
  onMessage: (ctx, m) => { ctx.state.count += 1; },
});
```

| Config | What it is |
|---|---|
| `roles` | The participant roles that take part: `.participants(roles)`. A relay child may declare roles, which only a root may otherwise |
| `messages` | The kinds it takes, at least one, each with its audience: `{}` (everyone), `{ for: { role } }` (every participant holding the role), `{ for: { participant: '<field>' } }` (the participant whose id the message body's field holds; none, and nobody reads it), or `{ for: [ ... ] }`, a list of those (an entry per member; a `participant` member whose field is absent is skipped; empty, nobody). A kind is a lower-case name; the platform's own (`reply`, `user_msg`, `child_report`, ...) are refused. A role the bundle's `session.roles` does not declare, or the relay's `roles` do not list, is the linter's `relay/undeclared-role` |
| `readers` | Definitions that hear every re-emitted entry: the bundle gives each a wiretap onto the relay for its kinds. The relay is then a root, and a reader reads one relay and declares no `.wiretap()` of its own |
| `writers` | Definitions whose `ctx.send('<relay>', kind, body)` lands: the bundle gives each a peer edge to the relay. Both are roots |
| `state` | The state a new relay starts with |

| Hook | Runs | Default |
|---|---|---|
| `boot(ctx, input)` | at its boot, with the spawn's input | nothing |
| `admit(ctx, m)` | per message, first: `true` takes it, `false` drops it silently | every declared kind; an undeclared one is dropped |
| `audience(ctx, m)` | `'everyone'`, `{ role }`, `{ participant }`, a list of `{ role }` and `{ participant }` (an entry per member), or `'nobody'` (not re-emitted; an empty list too). A role must be one of the relay's `roles`, or the receive throws | the kind's `for`, else everyone |
| `present(ctx, m)` | the message whose `body` is re-emitted (redact, enrich) | as it came |
| `onMessage(ctx, m)` | after the emit: state, sends, spawns, `ctx.refuse` / `ctx.accept` | nothing |
| `summary(ctx)` | a child relay's close: what its parent receives; returns a `JsonResult` ("Script tools": the rule) | `{ messages, closed_at }` |

A hook that returns nothing leaves that message's default. A message (`RelayMessage`) is `{ id,
pos, kind, body, from, at, message }`: `from` is `{ participant, role }`, `{ actor, definition }`
or `{ outside: true }`, and `message` the actor message it came as.

**The wire shape.** A participant posts a message of a kind as a user message whose payload
carries `kind` (`POST …/messages` with `{ "payload": { "kind": "note", "text": "…" } }`); no `kind`
is the first declared kind, and the rest of the payload, less `speaker` and `posted_by`, is the
body. An actor sends the kind as the type: `ctx.send('lobby', 'note', { text })`. The relay
re-emits an outbox entry of the kind, its body `present`'s body plus `from`, `message_id` and
`message_pos` (the original message's id, and its position: the `pos` of the post's `posted`
entry, by which a client drops the duplicate of its own post). The post itself is read by its
poster alone on the outbox read (a ledger reader reads every one): everyone else reads the
re-emission, under its audience.

**A list audience.** An outbox entry has one audience, so an audience that is a list re-emits the
message once per member, in order, each entry with that member's `for` and the same body, `from`,
`message_id` and `message_pos`: one outbox entry per member, so a reader counts entries, not
messages (a reader agent hears a list's message once per entry; dedupe on `message_id`). A member
named twice gets one entry. The participant who said the message gets none: a list's poster reads
its own post and no echo. This is how a breakout is private:

```ts
const breakout = relay('breakout', { roles: ['customer', 'employee'], messages: { text: {} }, state: { members: [] as string[] } })
  .hooks({
    boot: (ctx, input) => { ctx.state.members = (input as { members: string[] }).members; },
    admit: (ctx, m) => ('participant' in m.from && ctx.state.members.includes(m.from.participant) ? undefined : false),
    audience: (ctx) => ctx.state.members.map((participant) => ({ participant })),
  });
```

A spawned relay's `everyone` is every participant who reads the root above it; with the list,
only the members read it.

**A member never hears its own words back.** A reader that is also a writer never receives the
re-emission of what it sent: its receive consumes it unseen, before its hooks and its loop. A
participant in a list audience gets no entry for what it said (the relay skips it at the emit). A
reader hears a whisper too (an actor inside the forest receives an entry whatever its audience
says); its reply is its own, on its own outbox. A reader that is no exposed root speaks to no
participant: nobody reads an internal root's outbox but a ledger reader and its listeners
(`session.exposed`), so it listens without speaking by being left out of `exposed`, and reaches
people only by writing to the relay. An exposed reader's reply reaches whoever reads it.

**A relay a parent spawns** (`.subagents(breakout)`, `ctx.spawn('breakout', input)`) is exposed
unless the parent says `expose: false`, and its roles post to it by its id. When the parent
closes it, its `summary` is the parent's `child_report` (`{ text, value }`, for no participant;
without one, `{ messages, closed_at }`, the messages counted by their distinct `message_id`);
an agent parent reads `value` in its `report` hook. The manifest flags a relay (`relay: true`,
`relay_kinds`), and the session read, `arbor session get` and a parent's view of its children
name it; the manifest carries a declared `for` as a list (`[{ role }]` for `{ role }`).

### Workspaces

A workspace (docs/model.md §3.7, docs/2026-11-09-design-coding-tools.md) is a behavior the SDK ships
over the actor: a clone of a repository on the node, worked on by an actor whose receive
calls the coding module. List it among an agent's subagents and declare the module; the
repositories are the environment's (`coding.repo.<alias>.url`, `.ref`, `.auth`, `.push`),
never the bundle's. Seed `22-coding` is the worked example.

```ts
import { agent, bundle, workspace } from '@arbor/sdk';

const fixer = agent('fixer', { instructions: 'Fix the failing test in the repository app.' })
  .subagents(workspace);

export default bundle({ app: 'fixer', roots: [fixer], session: { exposed: [fixer] }, uses: { coding: {} } });
```

**The spawn.** `ctx.spawn(workspace, { repo: 'app', ref?, branch? }, { name: 'repo' })` from a
hook, or the model's spawn tool (template `workspace`, the alias as its task: `app`,
`app@v1.2` or `local`, and a name). `{ local: true }` works beside the dev node's own clone
(`coding.workspace.local`, which `arbor run` sets to the project's directory), in a work
tree of its own. The workspace clones on `arbor/<session>/<name>` (or the spawn's
`branch`, never the branch it opens at); a refused open is shown in its projection
(`error`) and every operation after it answers the reason.

**The tools, as the model sees them.** An agent that lists the workspace gets one tool per
operation, each with a `workspace` argument (the name it spawned it with; omitted when one
is open) and nothing to compose: `ws_read(path, offset?, limit?)` (numbered lines, 2000
lines or 50 KiB, a notice with the next offset), `ws_write(path, content)` (the whole
content; a placeholder such as `// rest unchanged` is refused), `ws_edit(path,
old_string, new_string, replace_all?)` (must match once; trailing whitespace and
typographic quotes forgiven; a miss answers the closest lines; the result shows the
region), `ws_list(path?, depth?)`, `ws_glob(pattern, path?, limit?)`, `ws_grep(pattern,
path?, include?, mode?, limit?, offset?)` (RE2), `ws_status`, `ws_diff(ref?, path?)`,
`ws_log(limit?)`, `ws_commit(message, paths?)`, `ws_checkout(ref)` (a dirty tree is
committed as a checkpoint first) and `ws_push` (a person approves the first push of a
session). A call
is a message to the workspace carrying the call's id and the agent (no completion token:
the message is on the workspace's ledger) and a held call (`call_waiting` with reason
`external`, its correlation the workspace's id) until that workspace answers it, through
the coding module, which answers as its service and refuses another workspace's answer; the result is the operation's `{ text, ... }`, a refusal
its error.

**It never reports.** A workspace answers its agent's calls and sends no report, so there
is nothing to `join` on: a join that names only workspaces answers at once (`repo is a
workspace: it does not report; use its tools`) and the turn goes on, a join of a workspace
and children that do report waits only on those, and the agent's children block shows
the workspace as `does not report, use its tools`. Its lifecycle (an idle close, a
park) wakes no model call either: the event is recorded and the agent's next turn reads
it (`[event from child …] closed`), so a workspace closing after the task's reply is no
second reply.

**Patch, outline and the multi-edit** (W3). `ws_outline(path?)` lists a file's or a
directory's definitions with their lines (functions, methods, types, classes, exported
names; at most 500), to choose what to read. `ws_edit(path, edits: [{old_string,
new_string, replace_all?}])` makes several replacements in one file in one call: each is
found in the file as it was read (their order does not matter), each that matches is
applied, and the result says of the others `no_match`, `ambiguous` or `overlap` (two edits
touching the same text, both refused); the file is written and checked once. An agent on a
GPT model (OpenAI's `responses` or `chat` API with a `gpt-`, o-series or codex id) gets
`ws_patch(patch)` in place of `ws_edit` and `ws_write`: Codex's grammar (`*** Begin Patch`,
`*** Add File:`, `*** Delete File:`, `*** Update File:` with `*** Move to:`, `@@` lines,
` `/`-`/`+` lines, `*** End of File`, `*** End Patch`), every hunk checked before a byte is
written, `Success. Updated the following files:` with `A`/`M`/`D` lines, or `apply_patch
verification failed: …` with the closest lines. The environment says otherwise with
`coding.tool.patch.enabled` (and `actor.<name>.coding.tool.patch.enabled` for one agent).
Every workspace is local: its clone is on the node that opened it.

**The shell, as the model sees it.** `ws_shell(command, cwd?, timeout?, background?)` runs
one command with `bash -c` inside the workspace's OS sandbox (Seatbelt on macOS,
bubblewrap on Linux, as the environment's `coding.sandbox` and the node allow; without
one nothing runs, `unavailable.sandbox`). The description tells the model it is
stateless (a `cd` or an export means nothing to the next call; give `cwd`) and not
interactive (`PAGER=cat`, `CI=1`; pass `--yes`, `--no-input`, `git --no-pager`). It
answers the exit code and stdout and stderr merged in order, about 30,000 characters as
the head and the tail, the whole output stored and read back with `ws_read
path="artifact:<handle>"`; a timeout (default 120 s, at most 600) leaves the command
running as a background process the model may wait on (`coding.shell.on_timeout`),
`background: true` starts one on purpose (a dev server) and answers its id at once.
The child's environment is built from scratch: the node's PATH, a HOME and a TMPDIR of
the workspace's own, the proxy's variables, and `coding.env` (a reference resolved at
the call, its value redacted from what comes back). The network is only the workspace's
proxy: the hosts `coding.network.allow` names, and on loopback the ports its own
processes bound. Writes outside the workspace, to `.git` and to the protected files are
refused by the OS; a file printed whole (`cat calc.go`) counts as shown.

**Processes.** `ws_process(action, id?, until?, pattern?, timeout?)`: `list` (each one's
id, state, ports), `output` (the last 100 lines, or paged), `kill` (its group), `wait`
until `exit` (the exit code), `listening` (the loopback port it bound: open
`http://localhost:<port>`) or `output` with a `pattern` (the first matching line). A
wait that does not hold yet keeps the call held, at no cost to anyone, until the
module's watcher sees the condition (or the wait's timeout, answered as a timeout
result, never an error). Code follows the workspace's `coding.process` entries instead.

**Approvals.** A `ws_shell` the rules hold asks a person first, as `ws_push` does: the
destructive set (`rm -r` outside the build directories, `git push`, `git reset --hard`,
`git clean -f`, `git checkout -- .`, `chmod -R`, `curl … | sh`, `mkfs`, `DROP`, `TRUNCATE`)
and the environment's `coding.approve` patterns, judged on every command of a chain, a
pipe, a substitution or a loop after a shell parse; what does not parse is held. An
approval holds for the session, for that whole invocation and nothing else. A
participant posting a held command to an exposed workspace is the one asked: it is
refused until they post it again with `confirm: true` (or `$! <command>`).
`app.guardrails` and `per_turn_cap` apply to the `ws_` tools as to any.

**The browser.** Where the environment sets `coding.browser: on` and the node names a
runtime (`--coding-browser`), the model also gets `ws_browser_navigate`, `snapshot` (the
page's accessibility tree as text: read it rather than a screenshot), `click`, `type`,
`press`, `select`, `wait`, `console` and `screenshot`, one playwright-mcp per workspace
under its sandbox, its network the workspace's proxy. A screenshot is kept for the
person and handed to the model as an image (a tool result may carry parts: `{ parts:
[{ type: 'input_text', … }, { type: 'input_image', image: { artifact, scope } }] }`).

**Read before write.** A file may be written over or edited only when this workspace has
shown its current content: `ws_read` records the content's hash in the workspace's state.
An unread file answers `conflict.unread_overwrite`, a file that changed since
`conflict.stale_read` (read it again); an edit whose old string still matches uniquely
goes through over a drifted file and says so. A checkout forgets what was shown.

**From code.** A plain actor sends the operation itself, `ctx.send(ws, 'commit', { message
})`, and the answer arrives as a `coding.result` message `{ op, ok, result | error }`; a
participant (or an operator, `arbor session workspace status <session> <name>`) posts `{
kind: 'status' }` or a text (`commit fix the sum`, `checkout 3f2a91c`, `log 5`, `diff
calc.go`, `push`, `$ go test ./...`) to an exposed workspace and reads a `coding.result`
entry; an operator also lists and kills its processes (`arbor session workspace
<session> <name> processes`, `kill p1`). The workspace
shows `arbor.coding.workspace` (`{ repo, local, branch, head, dirty, processes }`) and emits
each operation's fact (`coding.read`, `coding.edit` with the hashes and the diff,
`coding.commit`, `coding.push`, `coding.exec`, `coding.process`, `coding.browser`, ...).

### Describe, annotations and Agent2Agent

**`describe`** is what a definition says of itself to the edges that meet it, on an
`agent()` and an `actor()` alike: `.describe({ summary, description, tags, examples })`
(a summary one line of at most 200 characters, a description at most 8000, at most 32
tags and 32 examples). An Agent2Agent card reads it, so does the generated client
package's README and the console. **`annotations`** on an exposed root are an opaque
dictionary for an edge that needs tuning the core should not understand:
`session: { exposed: [{ root, annotations: { 'a2a.provider': { organization: 'Example' } } }] }`,
keys `<consumer>.<key>`, values any JSON, 16 KiB per root; the kernel stores them and
never reads them. The a2a ingress reads `a2a.role`, `a2a.task` (the builder writes
them), `a2a.skills`, `a2a.provider`, `a2a.documentationUrl` and `a2a.iconUrl`.

**Agent2Agent** (docs/2026-11-07-design-a2a.md; docs/model.md §5.1 "Agent2Agent"). An app is an
A2A agent when it opts into the protocol's task lifecycle, openly, as a composition of
two roots, and an ingress of kind `a2a` refuses an app without one:

```ts
import { a2a, actor, agent, bundle } from '@arbor/sdk';

const concierge = actor('concierge', { state: {} })            // the context agent: one per conversation
  .participants(['customer'])
  .describe({ summary: 'Trip concierge', tags: ['travel'] })
  .receive((ctx, batch) => { /* task_event messages: each task's transitions */ });
const trip = agent('trip', { instructions: 'Book the trip the customer asks for.' })
  .artifacts(['itinerary'], { write: ['itinerary'] })
  .a2aTask({ onReply: 'tool' });                                // the task actor
const desk = a2a({ context: concierge, task: trip, annotations: { 'a2a.provider': { organization: 'Example' } } });

export default bundle({
  app: 'travel',
  roots: [...desk.roots],
  session: { roles: { customer: { max: 1, principal: true } }, exposed: [...desk.exposed] },
  uses: { artifacts: { kinds: { itinerary: { mime: 'text/markdown' } } } },
});
```

`a2a({ context, task, annotations? })` returns `{ context, task, roots, exposed, peers }`:
the context root a singleton (one instanced otherwise throws), exposed with
`a2a.role: 'context'` and `a2a.task: '<task>'` (plus the implementer's `a2a.*`
annotations); the task root re-made `instance('key')` with the context's roles (a task
that declares other roles, or another `.instance()`, throws; so does a context that is
itself a task), exposed with `a2a.role: 'task'`; and a peer edge from
the task to the context, which the bundle adds itself. Both must be the bundle's roots.
The edge opens one task instance per task (its actor id is the task's id) and posts the
messages to it; the context agent hears each transition and artifact as a `task_event`
message (`{ task, state, message?, artifact? }`, `TaskEvent`) and keeps what carries
across tasks.

**The task behavior** (`.a2aTask()`) owns the task's state, declared, never inferred:
`ctx.task` (`TaskApi`) in an agent's hooks and tools and an actor's receive. The state is
shown under `arbor.a2a.task` (`TASK_STATE_KEY`) in the actor's projection,
`{ state, message?, artifacts, cancelRequested? }`, and every move is an `a2a.status`
outbox entry (`{ state, message?, final }`) and a `task_event` to the context:

| call | from | to |
|---|---|---|
| (the boot) | | `submitted` |
| (a post arrives: a user message, a held call's answer) | `submitted`, `input-required` | `working` |
| `ctx.task.needInput(message)` | `working` | `input-required` |
| `await ctx.task.complete(artifacts?)` | `working`, `input-required` | `completed`, then the actor ends |
| `ctx.task.fail(reason)` | any live state | `failed`, then the actor ends |
| `ctx.task.reject(reason)` | `submitted`, `working` | `rejected`, then the actor ends |
| `ctx.task.cancel()` | any live state | `canceled`, then the actor ends |
| `await ctx.task.artifact(artifact, { append?, lastChunk? })` | `working` | unchanged: an `a2a.artifact` entry |

Any other move throws an error whose `code` is `a2a/illegal-transition` (`nextState` is the
pure check), a failure of the step, never a silent fix. A message is text or
`{ parts: [{ text } | { data }], call? }`. An artifact is text, `{ text, name? }`,
`{ data, name? }` (inline parts, not stored) or `{ kind, content, name? }`: an artifact
of a kind the app declares, written through the artifacts module (the task definition
lists it with `.artifacts([...], { write })`), so the protocol's artifact is a real
artifact a participant also reads through the artifacts routes (its `artifactId` the
name, its part the content, text or data, with the kind's media type). A message carrying
`a2a.messageId` that the task took already is dropped before the implementer's code sees
it (a retried send). A `cancel` client event (`CANCEL_EVENT`) is the behavior's: the
task is canceled unless `onCancel(ctx)` returns `false` (then an `a2a.cancel_refused`
entry, and the edge answers `TaskNotCancelableError`); the implementer's code does not
see it. A terminate before a terminal state ends the task `canceled` after a cancel,
`failed` otherwise.

For an agent the behavior is a module around the loop. A held client tool call or
approval aimed at the caller (not the operators) moves the task to `input-required`
with the call as its message (`message.call: { callId, tool, reason, params? }`), and
its answer moves it back to `working`. What a final reply means is `onReply`'s:
`'complete'` (the default) makes it the task's artifact (a text part; under
`replyArtifact: '<kind>'` an artifact of that kind; a typed reply's value a data part)
and completes the task; `'input'` makes it a question (`input-required`); `'tool'` gives
the model `complete_task({ result })` and `request_input({ question })`, and a reply
with neither called is asked again (a self-addressed `a2a.nudge` wake, twice at most,
then it is a question). A turn holding only what the behavior took (a cancel, a repeat)
runs no model. An actor's receive is wrapped the same way: the boot starts the task, the
batch's posts move it to `working` before the receive runs, the cancels and repeats are
taken out, and the receive decides with `ctx.task`. Seed `21-a2a` is the worked example
(a model-free concierge).

### Script tools

A one-off tool does not need a module. `.tool(def)` is sugar for
`.use({ name: def.name, tools: [def] })`: the manifest shows
`modules[def.name] = {}` as for any module without config, the runtime lists
the tool next to the capability tools, and the handler runs in the sandbox
with the same ctx hooks get, including what earlier capabilities added
(`ctx.subagents` after `.subagents()`). Chain it once per tool; the calls
register in order, and a second tool of one name throws at definition time
(`tool "x" is already defined on agent "a"`), as do a name outside
`^[a-zA-Z0-9_-]{1,64}$`, an empty description, `params` that is not an
object schema, an `output` that is not one, a `before` or `after` that is not a
function, a tool with no handler and no `output` (below), and `annotations` that
are not `{ readOnly?, idempotent?, destructive? }` booleans with an optional `interrupted`
of `'replay'`, `'unknown'`, `'ask'` or `'park'`, or say both `readOnly` and
`destructive`.

```ts
interface ToolDef<Ext = {}> {
  name: string;            // ^[a-zA-Z0-9_-]{1,64}$
  description: string;     // what the model reads
  params: JsonSchema;      // { type: 'object', properties?, required? }
  output?: JsonSchema;     // the result's shape: every result is held to it (see "Output, hooks and mocks")
  before?: (args: JsonObject, ctx: Ctx & Ext) => JsonResultObject | Promise<JsonResultObject>;  // the handler's arguments
  handler?: (args: JsonObject, ctx: Ctx & Ext) => JsonResult | Hold | Promise<JsonResult | Hold>; // absent: a mock tool
  after?: (result: Json, args: JsonObject, ctx: Ctx & Ext) => JsonResult | Promise<JsonResult>; // what the model reads; the tool's state
  needsApproval?: boolean | { to: ApprovalTo }; // every call waits for a person's yes before it runs; `to` names who
  runsOn?: 'client'; to?: ClientToolTo; timeout?: Duration; // a client tool (see "Held calls")
  retry?: ToolRetry;       // try again on a retryable failure (see "Retry on a tool")
  annotations?: { readOnly?: boolean; idempotent?: boolean; destructive?: boolean;  // what a call does (below)
                   interrupted?: 'replay' | 'unknown' | 'ask' | 'park' };           // what a crash mid-call does (below)
}
```

**What you return and what you are handed.** A value Arbor hands you (a tool's arguments, a
payload, a message's body, `after`'s `result`) is `Json`. A value you hand Arbor to encode is
`JsonResult`: the same, except an object's value may be `undefined`, at any depth, and Arbor leaves
that key out (`{ a: 1, b: undefined }` arrives as `{ "a": 1 }`). That is why a function with two
differently shaped returns (`{ error }` and `{ refunded, amount }`) type-checks, where TypeScript
would otherwise give each branch the other's keys as `?: undefined` and `Json` refuse them. Every
value you hand Arbor is a `JsonResult` (`JsonResultObject` where it must be an object): a tool's
`handler`, `before` and `after` returns, an actor's `receive` return, a relay's `summary` and the
body its `present` returns, a recorded call's return (`ctx.call`), the payloads of `ctx.emit`,
`ctx.send` and `ctx.event`, `ctx.answer`'s value, a spawn's arguments (`ctx.spawn`), a wake's
payload (`ctx.wake`), a module call's arguments, and `ctx.setState`'s
patch and the state its function returns. In a `setState` patch an undefined key leaves that key as it
is; `null` is a value.

`annotations` say what a call does to the world, and what the resume rule does with a
call that was in flight when the node died: started, and no result recorded
(`docs/model.md` §3.1 "Resume"), as they do for a registry or MCP tool. `interrupted`
says it, one of four values:

| `interrupted` | What the turn after the crash does with the call |
|---|---|
| `replay` | runs it again, under the same call id and `ctx.idempotencyKey` (a client tool's call is held for the client again) |
| `unknown` | does not run it; the model reads that the call was interrupted, what was called with which arguments, that it may or may not have taken effect, and to check before repeating it |
| `ask` | holds it as an approval, with the addressee and timeout `needsApproval` would give it and a prompt that says it was in flight when the node restarted: approved runs it again under the same key, with `ctx.approved = { by, note }` set from that answer when an operator or a service gave it (a handler written `if (!ctx.approved) return ctx.needsApproval(...)` then skips its own ask; another answerer's yes carries nothing, so the handler asks again for its own audience); denied or timed out reads `unknown`, with a note; `{ result }` (null when not known) says it had already completed, and the model reads that instead |
| `park` | parks the actor (`parked_resume`) for an operator; the turn after the operator unparks it reads `unknown` and goes on |

Absent, the default comes from what the tool already declares: `readOnly` (it changes
nothing) or `idempotent` (a repeat under the same `ctx.idempotencyKey` does no more than
the first call) replays, destructive or not; anything else, `destructive` included, reads
`unknown`. The default never waits on a person, which is what you want when nobody is
watching. Arbor hands every call a stable idempotency key; pass it to the service the
tool changes (`headers: { 'Idempotency-Key': ctx.idempotencyKey }`) so a repeat is
harmless, declare the tool `idempotent`, and a crash costs nothing. A tool that cannot
make a repeat harmless should not say `idempotent`. Choose `ask` or `park` only when a
repeat is harmful and you cannot make it safe: each makes a person part of the path.
The quality report states this as [CALL-6](quality-report.md#call-6-a-call-in-flight-at-a-crash-needs-no-person), with a destructive call the node died
under followed through each setting.

`destructive` on its own says only that a fork never runs the tool. A fork runs a
read-only tool live where its origin has no record. The annotations are recorded in the
manifest (`agents.<a>.tool_annotations`) and checked at build. A client tool takes
`interrupted` too (`clientTool({ ..., interrupted })`; default `replay`, held for its
client again). `needsApproval` has its own field; nothing else is the author's to
annotate.

#### Output, hooks and mocks

A tool is mockable by construction (docs/2026-10-21-design-eval.md §5.6). **The handler is the unit
something else may stand in for**: a fork's recorded or stubbed answer, a client's answer,
an external completion, a mock's generated answer, and later an eval's intercepts. Around it
the tool may declare:

- **`output`**, the result's JSON Schema, of the node's subset (type, properties, required,
  additionalProperties, items, enum, const, minimum, maximum, minLength, maxLength, pattern,
  minItems, maxItems; lint `tools/bad-output` refuses any other keyword). Every result is
  validated against it, the handler's and every answer in its place alike, so the real tool
  and its stand-ins are held to one contract. A result that breaks it fails the call with
  `tool.invalid_output` (not retryable, not tried again): the model reads the error naming
  what is wrong, never the result. An author who writes Zod converts on their side, as for
  `params`. The build records it in the manifest (`agents.<agent>.tool_output.<tool>`, a
  client tool's also in `client_tools[].output`).
- **`before(args, ctx)`** gets the model's arguments and returns the arguments the handler
  (or the answer in its place) gets: defaults, normalization. It runs again whenever the
  call's result is settled (a held call answered in a later turn, a replay), so it computes
  and keeps no state.
- **`after(result, args, ctx)`** gets the result, once it fits `output`, and `before`'s
  arguments, and returns what the model reads. This is where the tool's state goes
  (`ctx.setState`, `ctx.event`, `ctx.cost` all land on the call): it runs over a stand-in's
  answer exactly as over the real one, so the agent's state is derived the same way. It never
  runs over an error. When it changes the result, the call's result item keeps the handler's
  result beside it (`arbor.handled`): that is what a replay answers the call with, and
  `after` runs over it again.

Both hooks are behavior code under `receive`'s rule: deterministic given their inputs, their
host calls part of the tool call; neither may hold the call (`ctx.needsApproval` and
`ctx.pending` are the handler's). The rule for what goes where: **effects and parsing in the
handler, state in the hooks, because the handler is what a mock stands in for.** A tool that
sets state in its handler loses it whenever something answers in the handler's place.

```ts
const order = { type: 'object', properties: { id: { type: 'string' }, status: { enum: ['open', 'shipped'] } }, required: ['id', 'status'] };

agent('front', { instructions: 'x', state: { orders: {} } }).tool({
  name: 'lookup_order',
  description: 'Look one order up by id.',
  params: { type: 'object', properties: { id: { type: 'string' } }, required: ['id'] },
  output: order,
  before: (args) => ({ ...args, id: String(args['id']).trim() }),
  handler: async (args) => (await endpoint('orders').get(`/orders/${String(args['id'])}`)).json, // effects and parsing
  after: (result, _args, ctx) => {                                                                 // state
    const o = result as { id: string; status: string };
    ctx.setState({ ...ctx.agent.state, orders: { ...(ctx.agent.state.orders as object), [o.id]: o.status } });
    return result;
  },
});
```

**A mock tool** is a tool with `output` and no `handler`: like a client tool it is answered
by someone else, here the agent's model in JSON mode, given the tool's description, the
arguments (`before`'s) and the output schema, and asked for a realistic result
(`loop.GenerateResult`). The answer is held to `output` like any other, `after` runs over it,
and its result item is marked `arbor.intercepted: "generate"` with the model call's cost and
exchange: it is a recorded model call like any other, metered as one and answered from the
record on a replay. The manifest names it (`agents.<agent>.mock_tools`). Whether a node runs
one is the environment's decision, as a capability's is: settings `app.tools.mock` is
`generate` (a dev node: the model answers) or `refuse` (the default: a revision with a mock
tool is refused at the operator's publish, field `app.tools.mock` code `refused`, and so is a
session of one). `tools.mock` lives in the environment document only. A prototype registers
its tools with a description and a schema first, and writes the handlers when the flow is
right.

```ts
agent('front', { instructions: 'x' }).tool({ name: 'ship_order', description: 'Ship an order.', params: { type: 'object' }, output: order });
```

A platform tool (`spawn`, `send`, `set_label`, …) has no output schema and is never mocked.

#### Retry on a tool

A tool that calls something flaky declares a retry beside itself; nothing in the
handler changes but what it throws:

```ts
import { agent, ToolError } from '@arbor/sdk';
import { endpoint } from 'arbor:http';

agent('front', { instructions: 'x' }).tool({
  name: 'fetch_order',
  description: 'Fetch one order by id.',
  params: { type: 'object', properties: { id: { type: 'string' } }, required: ['id'] },
  retry: { attempts: 3, backoff: { initial: '500ms', max: '4s' }, deadline: '20s' },
  handler: async (args) => {
    // an HttpError timeout or refused connection is retryable as thrown
    const res = await endpoint('orders').get(`/orders/${String(args['id'])}`);
    if (res.status === 503) throw new ToolError('the order service is busy', { retryable: true });
    if (res.status === 404) throw new ToolError('no such order', { code: 'tool.not_found' }); // not retryable: fails at once
    return res.json;
  },
});
```

```ts
interface ToolRetry {
  attempts: number;                                                  // in all, the first included: 2 to 10
  backoff?: { initial?: Duration; max?: Duration; factor?: number }; // 1s, 30s (at most 5m), 2 (1 to 10)
  deadline?: Duration;                                               // over every attempt and wait: 2m, at most 10m
}
```

The attempts happen inside the one recorded call, before the step commits: the tool runs
again only when it failed with an error that says the same call may succeed later (a
`ToolError` thrown with `retryable: true`, or a host module's retryable error let through:
`HttpError`'s `unavailable.http_timeout` and `unavailable.http_connect`); any other thrown
error fails the call at once, as it would without a retry. The wait before attempt *n* is
`initial × factor^(n-2)`, at most `max`. The deadline bounds everything: an attempt still
running when it passes is cancelled (its error `unavailable.tool_deadline`) and an attempt
that would begin past it is not made. A failed attempt's `ctx.event`s are dropped; what it
reported with `ctx.cost` adds to the call's; its progress reaches the stream as any other.
When the call made more than one attempt, its result carries them (each with its number,
time, duration and error), and the console's ledger shows them under the call; the model
reads only the last attempt's result or error. The shape is checked where the tool is
declared and the bounds at build (`req.invalid.params`, field
`agents.<agent>.tool_retry.<tool>.…`). `ctx.send`, `ctx.spawn` and the other staged effects
of the hook ctx are not undone when an attempt fails: a tool with a retry should return its
outcome rather than stage it before it can fail. Not the agent's retry (a turn parked when
no model could answer, woken later): that one is a new turn.

```ts
const researcher = agent('researcher', { instructions: fromVar('RESEARCHER_PROMPT') })
  .tool({
    name: 'note',
    description: 'Keep a note for the rest of this task; returns every note so far.',
    params: { type: 'object', properties: { text: { type: 'string' } }, required: ['text'] },
    handler: async (args, ctx) => {
      const notes = ((await ctx.scratch.get('notes')) as string[] | undefined) ?? [];
      notes.push(String(args['text']));
      await ctx.scratch.set('notes', notes, { ttl: '1h' });
      return { notes };
    },
  })
  .tool({
    name: 'fetch_doc',
    description: 'Fetch one knowledge-base document by id.',
    params: { type: 'object', properties: { id: { type: 'string' } }, required: ['id'] },
    handler: async (args, ctx) => {
      ctx.cost(250); // what this call cost, in micro-dollars; rolls into the session's spend
      return { text: await ctx.llm.text(`summarize doc ${String(args['id'])}`) };
    },
  });
```

### A typed reply

`.reply(schema, { retries? })` declares the JSON Schema of what the agent finally says
(`docs/model.md` §3.3 "A typed final reply"): the reply is one JSON object the app's code
can act on, not prose. The schema's root is `{ type: 'object' }`, of the subset a tool's
`output` uses (lint `agents/bad-reply` refuses any other keyword); `retries` (0 to 5,
default 2) is how many further model calls a reply that breaks the schema may cost. Call
it once; an actor has no model and no `.reply()`.

```ts
type Triage = { category: 'billing' | 'bug' | 'other'; urgency: 'low' | 'high'; needs_human: boolean };

const desk = agent('desk', { instructions: 'Classify the customer message.' })
  .reply<Triage>({
    type: 'object',
    properties: { category: { enum: ['billing', 'bug', 'other'] }, urgency: { enum: ['low', 'high'] }, needs_human: { type: 'boolean' } },
    required: ['category', 'urgency', 'needs_human'],
    additionalProperties: false,
  }, { retries: 2 })
  .hooks({
    afterTurn: (ctx, result) => {
      if (result.value?.needs_human) ctx.send('humans', 'ticket', result.value); // checked: never a fourth category
    },
  });
```

- *What the loop does.* Every model call of the turn asks for the schema: natively where
  the candidate's `structured` is `native` (the default on the `responses` and
  `anthropic` APIs), in the instructions where it is `prompted` (the default on `chat`).
  Nothing streams. The final reply is read as JSON (the whole text, the one fenced
  block, or the object in the prose around it) and checked; one that breaks the schema
  is asked again with a note naming each problem, and past the retries the turn fails
  with `model.invalid_reply` and the agent parks at once (reason `invalid_reply`),
  unless `onModelFailure` answers with a fallback value.
- *What a hook sees.* `afterTurn`'s `result.value` is the checked value (typed `T` with
  `.reply<T>()`), `result.reply` its JSON. Replace or edit `result.value` and the text
  follows; a value that breaks the schema fails the step when it is emitted, and an edit
  of the text alone does not stand. `ctx.answer(value)` from `beforeTurn` or
  `onModelFailure` answers with the value; text there throws.
- *What a client receives.* One `reply` outbox entry, `{ text, value }`: `text` the
  value's JSON (what the transcript and the CLI show), `value` the object. It arrives
  whole when the step commits; there are no deltas for it.
- *What a parent receives.* A typed child's `child_report` carries the same body: the
  parent's `report` hook reads `m.payload.value`, its model reads the text.
- *The one rule.* No final `reply` leaves a typed agent without a `value` that passes its
  schema, whoever wrote it: the host checks every emit (`ctx.emit('reply', { text })`
  from a hook of a typed agent throws).
- *The contract.* The schema is part of the app's contract (a changed schema is a
  contract change, shown in the declaration diff's `replies`); `retries` is not.

### The run tool

`.run({ maxCalls?, timeout? })` gives the agent the runtime's `run` tool (`docs/model.md`
§3.3 "The run tool"): the model may answer with a short program instead of a call at a
time. It is off unless declared; `maxCalls` is how many tool calls one program may make
(default 50, at most 500), `timeout` its wall clock (default `'60s'`, at most `'10m'`).
`run` is a reserved tool name: no script tool may take it, and the linter reports one.

```ts
const analyst = agent('analyst', { instructions: '...' })
  .tool(ordersPage).tool(customerGet)
  .run({ maxCalls: 60, timeout: '30s' });
```

A program is JavaScript, the body of an async function, and the model writes it; the
tool's description shows the model the tools as TypeScript:

```js
const spent = {};
for (let page = 1; page; ) {
  const { orders, next } = await tools.orders_page({ page });
  for (const o of orders) spent[o.customer] = (spent[o.customer] ?? 0) + o.total;
  page = next;
}
return Object.entries(spent).sort((a, b) => b[1] - a[1]).slice(0, 3);
```

What a program has, and nothing else (it runs in a VM of its own, not the bundle's):

| Name | What it is |
| --- | --- |
| `tools.<name>(args)` | a tool of the agent, as an async function of one object of arguments (as the model would send them); nested by the dots of a registry name (`tools.billing.lookup`), or `tools['a.b']` where that cannot nest. The platform's own tools (`spawn`, `send`, `join`, `close`, `broadcast`, `set_label`, `set_status`, `end_session`, the loaders, the supervisor's) and `run` are not there; a module's tools (`remember`, `recall`, `artifact_*`, `search`, `read`) are |
| a failed call | throws an `Error` with `code` and `reason` (the tool's error; `tool.blocked` for a guardrail's refusal, `tool.max_calls` past the cap, `tool.unknown` for a tool the program may not call, `tool.outcome_unknown` for a call in flight at a crash that is neither read-only nor idempotent), which the program may catch |
| `now()`, `random()` | the time in milliseconds and a number in [0, 1), recorded: the same when the program runs again; `Date.now()`, `new Date()` and `Math.random()` read them |
| `console.log(...)` (and `info`, `warn`, `error`, `debug`) | lines that come back beside the result: at most 50, 500 bytes each, 8 KiB in all |
| `return value` | the run call's result, `{"result": value, "logs": [...]}`; a thrown error is the call's error, with its line. Without a `return`, a program that ends on an expression (`main()`) has that expression's value, and one that only declares functions has its `main` run; a program that comes to nothing reads `"note"` saying to end with a return |

Every call the program makes is the agent's tool call as if the model had made it: its
`before` and `after`, its output schema, the guardrails, approvals, a client tool's hold,
the meter, a fork's record. Each is a step of its own (a `run` entry in the ledger; the
console's Activity tab shows one row per call: `program orders_page {"page":1} → ok`),
and a crash mid-program resumes it: the program runs again from the top, every call it
already made hands back its record without running, and a call in flight at the crash
follows its tool's `annotations` ("Script tools"). A held call (an approval, a client tool)
stops the program and holds the turn; the answer runs the program again, and the held call
hands back its answer. Keep a program's work in its calls and its return value: it has no
ctx, sends nothing and changes no state but through its tools. The cost of a resume is
the replay: a resumed program reads every recorded call back before it reaches live work.
`examples/seed/18-run` answers one question with and without it.

### Held calls: approval, client tools, external work

A tool call's outcome is a status (model.md §7.3c): a result, an error, or
**held**, waiting on a person's approval, on the client, or on external
work. A held call ends the turn; the client is told once per call with a
`call_waiting` outbox signal `{call_id, tool, reason, agent_id, arguments?,
prompt?, to?, params?, correlation?, expires_at}`; the answer wakes the agent
at once (whatever its wake batch) and the turn resumes with the answer as
the call's result. Every reason times out (default 1h) with an error result
the model can narrate around ([CALL-3](quality-report.md#call-3-settled-at-least-once)).

```ts
import { agent, clientTool } from '@arbor/sdk';

const front = agent('front', { instructions })
  // approval, asked only when needed: under $100 it just runs
  .tool({
    name: 'refund', description: 'Refund an order.',
    params: { type: 'object', properties: { order: { type: 'string' }, amount: { type: 'number' } } },
    handler: (args, ctx) => {
      const amount = Number(args['amount']);
      if (amount > 100 && !ctx.approved) return ctx.needsApproval(`a refund of $${amount} is over $100`);
      return { refunded: true, by: ctx.approved?.by ?? null };
    },
  })
  // a client tool: the platform never runs it; the customer's screen answers
  .tool(clientTool({
    name: 'pick_delivery_slot', description: 'Ask the customer to pick a delivery slot.',
    params: { type: 'object', properties: { day: { type: 'string' } } },
    to: 'speaker',      // default; or { role: 'customer' }, { participant: id }, or { arg: 'for' }
    timeout: '10m',
  }))
  // a client tool addressed per call: its `for` argument names who answers
  .tool(clientTool({
    name: 'ask_signature', description: 'Ask a person in the conversation, by name, to sign for an order.',
    params: { type: 'object', properties: { for: { type: 'string' }, order: { type: 'string' } }, required: ['for', 'order'] },
    to: { arg: 'for' },
  }))
  // external work: start the job, hand it the token, return pending
  .tool({
    name: 'start_export', description: 'Export the orders.', params: { type: 'object' },
    handler: (_args, ctx) => {
      const jobId = startJob(ctx.completionToken()); // your system completes the call later
      return ctx.pending({ correlation: jobId, timeout: '1h' });
    },
  });
```

- **Approval.** `needsApproval: true` (or `{ to }`) on the definition asks before every
  call runs (a guardrail rule with action `approve` does the same for a
  registry tool); `return ctx.needsApproval(reason, { to? })` asks from the handler,
  only when it must. An approval that names no `to` is the operators' in an
  app that declares `session.roles`, else anyone who may post. On approve the handler is invoked again with the same
  arguments and `ctx.approved = { by, note }`; asking again once approved
  is an error result. On deny the result is `{"error": "denied by the
  operator: <note>"}`. Nothing the handler staged before returning the hold
  lands (it did not finish). An approval is applied once, and a crash never
  stands in for one: [CALL-1](quality-report.md#call-1-settled-at-most-once), [CALL-2](quality-report.md#call-2-never-decided-by-nobody).
- **Client tools.** `clientTool({...})` is attached like any tool. The
  model sees an ordinary tool. The call goes to `to`: the speaker who woke
  the turn by default (anyone who may post when no participant spoke), a
  role, a participant, or **per call** `{ arg: '<name>' }`: the call's own
  argument of that name carries a participant id or display name, resolved
  (trimmed, case-insensitive) against the session's present participants
  when the call is held, and the call waits on that participant (`to:
  {participant}` in `call_waiting`, the ledger and the listing). A value
  that names nobody, or more than one participant, fails the call at once
  with an error the model reads, listing who is present (`"Zed" names no
  participant present; name one of: Bo (p2, friend); …`); nothing is held.
  Lint `clienttool/unknown-arg` refuses an `arg` that `params` does not
  declare. Only the addressee answers, or a service delegated for them
  (`X-Arbor-On-Behalf-Of: <subject>`: `by` is the participant, `posted_by`
  the service);
  an employee or service identity answering as itself may still answer for
  them (`by` and `posted_by` both itself). The `call_waiting` signal
  carries the arguments and the tool's `params`, from which a client builds
  its form. Who may answer, and what a crash does with a client call:
  [CALL-4](quality-report.md#call-4-only-from-who-may-answer), [CALL-6](quality-report.md#call-6-a-call-in-flight-at-a-crash-needs-no-person).
- **External work.** `return ctx.pending({ correlation, timeout? })` after
  starting the job, through what the handler calls outside (`arbor:http`) or
  through a send that hands the job and the completion token to another
  actor. Unlike an approval, the handler never runs again (the completion is
  the call's result), so what it staged before the hold (a send, a spawn, a
  label, an event) lands with the step that records the hold. A service or
  operator identity completes the call, or whoever holds
  `ctx.completionToken()` (kept hashed; pass it as `token`).
- **Answering**, for every reason: `POST
  /v1/apps/{app}/sessions/{id}/agents/{agent}/calls/{call_id}` with `{approved,
  note?}` (approval) or `{result}` / `{error}` (client, external; `token?`).
  `GET /v1/apps/{app}/sessions/{id}/calls` lists what waits on the caller. A
  wrong answer is `req.invalid`; one for a call that is not waiting is 409
  (`conflict.no_pending_approval` / `conflict.no_pending_call`); a caller
  who may not answer it gets 403. One answer lands per hold: the same
  answerer's same answer again is 202 with the stored message (a retry is
  safe), and any other answer once one has landed is 409 with the detail
  `already_answered` (`not_pending` once the call has left the agent). What the listing shows and to whom, and
  what a late answer meets: [CALL-5](quality-report.md#call-5-listed-to-exactly-those-who-may-answer), [CALL-7](quality-report.md#call-7-an-answer-that-settles-nothing-is-refused).
- **Several held calls** of one response are all asked at once (a declared
  `needsApproval` call keeps its older rule: it and the calls after it
  wait, and two of them are asked one at a time); the turn resumes when
  every one is answered or timed out.
- **Wake batches.** An answer to a held call always wakes the agent at
  once: no debounce, past `on` and `batch`. For other client events that
  must not wait for a batch, list their subtypes:
  `.wake({ batch: { count: 10, within: '10s' }, immediate: ['end_evening'] })`.

A Go tool does the same through its handle: `return nil,
call.NeedsApproval(reason)`, `return nil, call.Pending(correlation,
timeout)`, `ok, by, note := call.Approved()`, `call.CompletionToken()`;
a client tool is a `domain.LoopTool` with `RunsOnClient: true` and
`Client: domain.ClientTool{To, Timeout}`.

### How the host runs a bundle (Go, `script`)

```go
loader, _ := script.NewLoader(script.Options{Clock, IDs, KV?, LLM?, Loop?, Log?, HookTimeout?, KVTTL?, Modules?, Agents?, Random?, Resources?})
app, _   := loader.Load(manifest, artifact)   // *script.App implements domain.Behavior
behavior := loader.Behavior(code)             // code is a domain.CodeSource: each session's pinned build, by digest
```

Per activation: a fresh Sobek VM, the bundle evaluated, the definition
resolved by the middle segment of `agent.definition_urn`, `var:NAME`
instructions replaced from `session.params.vars` (a missing var fails the
turn with `req.invalid.params`) and `prompt:<source>:<id>` from the session's
pinned prompts (`not_found.prompt` when it pinned none; a legacy sourceless
`prompt:x` passes through),
and `bundle.activate(name, host)` called. Per step:

| Agent status | Batch | Runs | Commit |
|---|---|---|---|
| initializing | boot (+ anything queued before it) | `boot` over the boot message(s); then a normal turn over the rest in the same step (a spawned child's boot that carries a task is itself its first turn) | `running`, final |
| running | ordinary | `report` → `beforeTurn` → `turn`/loop → `afterTurn` | unchanged (or `closing` after `terminate()`), final |
| running | contains `terminate` | nothing | `closing`, not final → step 2 |
| closing | anything | `terminate` | `closed`, final |

**An actor** (`actor()`, kind `actor` in the manifest; the activation's
`kind` says the same, and a mismatch fails the activation) has no phases:
the host calls `activation.receive(batch)` once per step that runs a receive and commits the
state it returns (`script/actor.go`, protocol at its top). Its lifecycle
is the kernel's, as above: initializing commits `running` after `receive`
over the boot; a terminate on a running actor commits `closing`, then
`receive` runs over the whole batch (the terminate in it) and commits
`closed`. `ctx.call` reads a resumed turn's recorded results back from
the unfinished turn the claim hands the activation (`Activation.Resume`, the
turn `domain.UnfinishedTurn` reads from `Activation.Ledger`; entries `{"role":"call","name","result"}`) and the
batch the unfinished turn had from the same ledger (the step that
recorded the call consumed it), and records through
`Activation.Checkpoint` with `CheckpointOpts.Call`, which commits under
every commit policy. Nothing is journaled for an actor's emits.

**The loop seam.** The sandbox calls back into Go through the `loop` host
op, so `turn(ctx, next)` can wrap it. `domain.LoopRunner.Run` receives a `LoopRequest`: the
activation (session, agent, identity, batch, deltas, meter, ledger, checkpoint),
the resolved instructions, the pinned model `Policy`,
`ToolSelectors` (from `.tools()`), the messages as `beforeTurn` left them, the
bundle's tools (`Tool.Call` runs the handler in the VM), the skills and the
default approval addressee. With checkpoints only its `FinalEntries` join this step; its `Reply` goes back to the sandbox,
which emits it after `afterTurn`; `Streamed` says the runner already
delivered it, so the emit does not stream it again and edits are ignored.
Without a runner an agent with instructions journals
`{"role":"system","note":"no loop runner installed"}`.

**Tool calls in the loop.** The calls of one model response run together
(Promise.all: bounded by the engine's `MaxParallelTools`, default 8), and
once every one has settled their results are journaled in call order, one
checkpoint each, so the journal and a resume read exactly as if they had
run one by one. Two sandbox tools in one response run interleaved at their awaits on the
one VM, each entry serialized, and the host tracks which call a resumed
await belongs to, while Go tools beside them run in parallel. Every agent has
`get_time`; the demo pair `echo` and `wait` (a slow read-only tool, there so
failover can be shown mid-call) is offered only when the node runs with
`--demo-tools` (`ARBOR_DEMO_TOOLS=1`), since a real model wastes calls on it.

**Known gaps recorded here on purpose.**
- *Boot batches.* The runtime hands the boot turn only the boot message (§3)
  and delivers whatever else was due in the turn that follows. The host
  still runs a normal turn over any non-boot messages it is handed, so a
  runtime that does not split never consumes a message silently.
- *Host operations and deadlines.* Each VM entry runs under `HookTimeout`;
  a host operation (a store call, the model loop) runs under the step's
  context instead, since the loop has its own budget. A promise nothing can
  settle is an error, not a hang.
- *The turn's cancellation.* A turn the node gives up (its lease no longer
  proven) is cancelled through the same context: the VM is interrupted and a
  host call in flight abandoned. `ctx` carries no signal, so a bundle neither
  reads it nor can ignore it; a Go tool's `Call` must return when its context
  is done. [WAKE-4](quality-report.md#wake-4-a-node-stops-what-it-cannot-prove-it-holds) has the rule and its bound.

**Boundary.** Everything crossing Go↔JS is a JSON string (`host.effect`,
`host.call` → Promise, `host.log`, `host.journal`); the protocol is
documented at the top of `script/vm.go` and pinned by
`script/protocol_test.go` with a hand-written bundle.

### Building from the editor (`POST /v1/admin/build`, `GET /v1/admin/sdk/types`)

The operator UI's editor builds through the node (the one way any version
is made: model.md §6 "Build and publish"), with the pipeline
`arbor build` runs (`script/build`: esbuild into one IIFE, the
manifest evaluated in the sandbox, tsc when one is found) behind
`usecase.Build`. The files are written to a per-request temporary directory,
built, and removed; `@arbor/sdk` resolves to the SDK the node knows
(`--sdk` / `ARBOR_SDK`, default `sdk/src/index.ts` found upward from the
working directory), so an editor sends sources only, no `node_modules` or
`tsconfig.json`. Without a `tsconfig.json` among the files the typecheck
runs over a generated one (the SDK's compiler options, `@arbor/sdk` mapped);
without a tsc it is not made, and the build's result says so: a diagnostic of
severity `warning` and code `typecheck/skipped`, naming in words where the node looked (never a directory of the node: those are on
its reflection's `typecheck.looked`, for operators)
(`node_modules/.bin` beside the app and above it, beside the SDK and above it, then
`PATH` and Homebrew's `/opt/homebrew/bin` and `/usr/local/bin`) and how to install
one. A warning fails no build and no publish; the type check is the author's
convenience where a tsc exists, and what a publish refuses, its own checks refuse
(the modules' among them), with or without it. The node says at boot whether it has a tsc of its own
(a log line, and `typecheck` on its reflection and on `views/nodes`, beside
`sdk_types`, whether the binary embeds the SDK's declarations). `arbor:*` host modules are
esbuild externals: typed by `script/tsgen`, resolved by the sandbox.

`POST /v1/admin/build` (`build.run`, admin:write; employees and services):

```jsonc
// request
{"app": "care",            // optional: the manifest must declare this app
 "entry": "app.ts",        // the entry's path among files
 "files": {"app.ts": "...", "lib/x.ts": "..."},   // relative paths, 4 MB total
 // neither flag: Save (build + lint + the build row; admin:read)
 "release": true, "note": "adds tenants",              // build + tag release vN (bundles:publish)
 "publish": true, "label": "latest"}   // the one-shot: + revision + label; label defaults to latest
// response, always 200 once the shape is right
{"ok": false,
 "manifest": null,         // the manifest object when ok
 "bundle_bytes": 0, "hash": "",
 "diagnostics": [{"file": "app.ts", "line": 2, "col": 7, "message": "TS2322: ...", "severity": "error", "code": "TS2322"}],
 "duration_ms": 70,
 "build": null,            // {"digest", "reused"} when ok: the build row ("unchanged" when reused)
 "release": null,          // {"version", "note", "reused"} on release or publish
 "published": null}        // {"app", "version", "revision", "label"} on publish
```

Every successful build stores `{entry, files}` as the build's source and its
source map beside it, read back for a release by
`GET /v1/admin/apps/{app}/releases/{version}/source` (`releases.source`;
admin:read) as `{"app", "version", "hash", "entry", "files": {path: text},
"source_map"?: "<JSON v3 as a string>"}` (`source_map` absent when the
version has none); a build stored without sources is `not_found.source`, an
unknown release `not_found.release`. `hash` in the build response is the
node's, over what it built; the request carries none.

A build with errors is `ok: false` with its diagnostics (tsc, esbuild, the
manifest evaluation, a manifest naming another app), not a 4xx: the
diagnostics are the product. Lines and columns are 1-based; 0 means the
stage had no position. Only a malformed request (no entry, no files, entry
not among the files, a path that escapes, more than the size bound) is
`req.invalid`.

`GET /v1/admin/sdk/types` (`sdk.types`, admin:read) returns the ambient
declarations the editor loads into Monaco, `{"files": {path: source},
"version"}`, the version doubling as the `ETag` (a matching `If-None-Match`
is a 304). The files are `arbor.d.ts`, generated from `tsgen.HostModules`
(`declare module "arbor:crypto" { sha256, hmacSha256, randomUUID }`,
`declare module "arbor:prompt" { loadPrompt }` and `declare module
"arbor:http" { endpoint, request, isHttpError }` and `declare module "arbor:node" { node, isNodeError }` today; a host
module added to the sandbox is added there with the same signatures), and
the SDK's own `.d.ts` under `node_modules/@arbor/sdk/` (`index.d.ts`,
`agent.d.ts`, `modules/host.d.ts`, ...), emitted by `make sdk-types`
(`tsc -p sdk/tsconfig.types.json`) into `script/tsgen/sdkdts/` and embedded.
Registering each file with Monaco as `file:///<path>` makes `import ... from
'@arbor/sdk'` resolve as tsc resolves it. A binary built without
`sdk-types` serves `arbor.d.ts` alone and logs a warning at boot; its
`arbor --version` ends `sdk-types: missing (make sdk-types)` (`sdk-types:
embedded` otherwise), and `make release` refuses to build one.

### Linting

The build lints every bundle (`script/build/lint.go`; `build.LintRules()`
lists the rules with their docs so a UI can show them). Lint diagnostics are
ordinary build diagnostics: the message starts with the rule name
(`imports/bare-package: ...`, as tsc's start with `TS2322: `), `Rule` holds
it, and they appear in the editor's diagnostics panel and in `arbor admin
build` / `arbor run` as `warning: app.ts:2:21: imports/bare-package: ...`. An
`error` blocks the build (`req.invalid`, "lint failed"); a `warning` does
not. Facts come from two places: the esbuild metafile (every import of every
file of the app, what was bundled and its size) and, once the manifest has
been evaluated and validated, the manifest plus the modules and tools the
SDK attached to each agent (`script.DescribeAgents`). Source rules run before
the bundle is evaluated; declared rules on the manifest the bundle emitted,
before it validates (for a cross-reference `ParseManifest` also refuses, so
the error points at the source instead of the entry); manifest rules after
`domain.ParseManifest`. The
linter does not repeat what `ParseManifest` checks (roots, entry is a root,
`var:NAME` instructions, wiretap sources, label/var/input specs) or what the
SDK throws at definition time; those already arrive as diagnostics on the
entry. A finding from source carries its file, line and column; one from the
manifest points at the agent's `agent('name'` (or the tool's `name: '...'`)
when it can be found, else at the entry with no position.

**Diagnostics.** Every diagnostic, a lint's or a stage's, is `{file, line, col,
code, message, severity, fix?}` on the wire (the editor's build response, and
the console module's `write_sources` and `check_build`, which a model reads).
`code` names what emitted it: the lint rule (`prompts/missing-file`), tsc's
`TS<n>`, or the stage (`esbuild`, `manifest`, `prompts/file-name`,
`prompts/store-missing`, `build/app`, `typecheck/skipped`: the type check was not
made, a `warning`). The message says what to change in one
sentence, not only which rule it broke ("prompts/style.md is missing: add the
file with the prompt's text, or change fromPrompt('style') to name a prompt
the app ships"), and `fix`, when the rule knows it, is the text to write at
the position instead (`prompts/ref-in-bundle`: `fromPrompt('<id>')`). A test
pins it over every rule (`TestEveryLintSaysWhatToChange`): each is tripped by
a case, names its file, and opens a clause with what to do.

| Rule | Severity | Stage | Catches |
|---|---|---|---|
| `imports/unknown-host-module` | error | source | `import ... from 'arbor:x'` where no host module `arbor:x` is registered on the node (the built-ins plus any registered). The import of one that exists is its grant; an environment's refusal (`capability.<module>`) is the requirements check's, not here |
| `imports/bare-package` | warning | source | a bare package import esbuild bundled (not relative, not `@arbor/sdk`, not `arbor:*`); names the package and its size in the bundle. Allowed in a local build, but a node build receives `.ts` files only, so the import fails there, and the sandbox has no Node or browser globals |
| `hooks/state-in-parallel` | warning | source | `.setState(` inside the arguments of `Promise.all(` / `allSettled` / `any` / `race`: each call replaces the staged state, so parallel branches race. **Heuristic** over the source text (comments and strings ignored): may flag a safe call, misses state set through a helper |
| `actors/call-in-parallel` | warning | source | an actor's `ctx.call(` (a string-named recorded call) inside the arguments of `Promise.all(` / `allSettled` / `any` / `race`: a resumed turn hands recorded results back by name in call order, and calls made together record in the order they finish, so two of one name can come back swapped. Only in a bundle with an `actor()` (an agent's recorded calls are its tools). **Heuristic** over the source text |
| `modules/undeclared` | error | manifest | `ctx.use('<module>')` with a literal name the bundle's `uses` does not declare: a session reaches only the modules its app declares, so the call is refused at run time (docs/2026-10-04-design-resource.md §2). **Heuristic** over the source text |
| `connections/undeclared` | error | manifest | `ctx.needConnection('<name>')` or `ctx.connections.status('<name>')` with a string literal the bundle's `uses.connections` does not declare: the call would be refused at run time (`not_found.connection`). The publish refuses it as `req.invalid.params` ("lint failed"), detail field `lint`, code `connections/undeclared`, the message naming the connection and the declared ones. Regex over the source (comments and strings ignored): a name built at run time passes and stays the call-time check's; an endpoint's `auth: { connection }` is in the manifest and `domain.ParseManifest` refuses an undeclared name there |
| `modules/unknown-action` | warning | manifest | a role's `may` names an action (or `<module>.*`) of a module `uses` does not declare: the grant reaches nothing. Whether a declared module has the action is the node's to say |
| `vars/default-type` | error | declared | a var's `default` its own spec refuses (not of its type, outside its `enum`, not matching its `pattern`, longer than `max_length`): the default is what sessions run on when settings set nothing; points at the var's key |
| `vars/unread` | warning | manifest | a declared var nothing reads: no `fromVar('NAME')` instructions, no `session.vars.NAME` in source (the same regex as `vars/undeclared`); the operator is asked for it for nothing |
| `models/endpoint-in-bundle` | warning | declared | an agent's model `defaults` naming `model`, `api` or `base_url`: a bundle names a model role (`agent(name, { model: 'fast' })`) and settings map it; a `model` in defaults also overrides what settings map the role to |
| `vars/undeclared` | error | manifest | `session.vars.NAME` / `session.vars['NAME']` in source with NAME not in `bundle({ vars })`. Regex over the source: reads through a destructured or aliased object are not seen |
| `inputs/undeclared` | error | manifest | the same for `session.inputs.NAME` and `bundle({ inputs })` |
| `session/none-exposed` | error | declared | a bundle with roots that exposes none (`session: { exposed }`): the exposed roots are the only ones the outside reaches (docs/2026-11-06-design-exposure.md D3); points at `session`, else `roots` |
| `session/not-a-root` | error | declared | an entry of `session.exposed` that is not one of the bundle's roots; points at `exposed` |
| `session/duplicate` | error | declared | a root listed twice in `session.exposed`; points at `exposed` |
| `schedules/no-root` | error | declared | a schedule naming no `root`: a tick posts to one root of the bundle, exposed or not; points at the schedule |
| `schedules/unknown-root` | error | declared | a schedule whose `root` is not one of the bundle's roots; points at the schedule |
| `instance/not-a-root` | error | declared | `.instance(...)` other than `singleton` on an agent that is not a root; points at the `.instance(` call |
| `instance/unknown-label` | error | declared | `.instance('label:<k>')` names a label `bundle({ labels })` does not declare |
| `principal/not-a-root` | error | declared | `.principal('opener')` on an agent that is not a root: a child acts for its parent's principal, or for whom its spawn's `for` names; points at the `.principal(` call |
| `principal/shared-instance` | error | declared | `.principal('opener')` on a root instanced by role, label or key, a row shared by everyone it admits; only a singleton or a `participant`-mode root acts for its opener |
| `tools/duplicate-name` | error | manifest | two tools of one name on one agent across `.tool()` and `.use()`, or a script tool named like a runtime tool (`get_time`, or a reserved platform tool: `spawn`, `send`, `set_label`, `recall`, `remember`, `forget`, `skill_*`, `search`, `read`, `artifact_*`, `doc_*`, `run`, `supervisor.*`, ...; model.md §6) |
| `tools/wire-name-collision` | warning | manifest | two tools of one agent (the runtime's platform tools, or two of the bundle's own) with different names that encode to the same name on the wire (`domain.WireToolName`, model.md §6: `.` becomes `__`, other characters are escaped); a provider could not tell the calls apart |
| `tools/missing-description` | warning | manifest | a module tool with an empty description (`.tool()` requires one; `.use()` does not) |
| `wake/observer-with-instructions` | warning | manifest | `wake.on` lists only `wiretap` (plus kinds that always wake) but the agent has instructions: every batch of taps spends a model call. A script-only observer is an `actor()`; this rule reads agents only, and an agent carrying the `supervisor` marker is exempt |
| `lifetime/in-bundle` | warning | manifest | a module named `lifetime` or `http`: those are settings, and the host ignores them in a bundle |
| `labels/looks-sensitive` | warning | manifest | a declared label key matching (case-insensitive) email, phone, ssn, social, card, pan, cvv, address, dob, birth, passport, license, iban or account: labels are stored and queried in the clear, so PII belongs in payloads |
| `log/looks-sensitive` | warning | source | a `ctx.log(` call whose attrs object literal has a key matching the same list. **Heuristic** over the source text |
| `prompts/missing-file` | error | manifest | a shipped prompt (`fromPrompt('id')`, `prompt:file:id`, a `file:` declaration) with no `prompts/<id>.md`: the bundle ships every prompt's default text |
| `prompts/ref-in-bundle` | error | manifest | a store prompt pinned at a ref by the bundle (`fromPrompt('id', { ref })`, `.prompts('store:id@stable')`, `prompt:store:id@ref`): a bundle names no store version; declare the prompt with fromPrompt(id) and give its value in the configuration (`prompt.<id>`: a store or file pointer, or `{text}`), shipping `prompts/<id>.md` |
| `prompts/undeclared-ref` | warning | manifest | a literal `prompt:store:<id>` instructions string no declaration names; the store may still have it, so it is not an error: declare the prompt with fromPrompt(id) and give its value in the configuration |
| `prompts/file-unused` | warning | manifest | a shipped `prompts/<id>.md` nothing uses (no `fromPrompt`, no declaration, no skill, no literal `loadPrompt('<id>')`): every session pins text nobody reads |
| `prompts/load-undeclared` | error | manifest | `loadPrompt('<id>')` (or with a literal `source`), the id literal, for a prompt the bundle does not declare: the session never pins it, so the call always throws. A call built from variables is not seen |
| `participants/undeclared-role` | error | declared | a root's `.participants([...])` names a role the session declaration's `roles` does not declare (or, with no `session.roles`, anything but `user`); points at the role in the `.participants(` call |
| `relay/undeclared-role` | error | declared | a relay's kind whose audience names a role (`messages: { note: { for: { role: '<role>' } } }`) `session.roles` does not declare: nobody can hold it, so every message of the kind is re-emitted to no one; points at the role |
| `participants/no-principal` | error | manifest | the bundle declares `session.roles` and no root admits the principal role (every root lists roles and none names it): the participant turns derive their identity from has no one to talk to |
| `participants/role-unused` | warning | manifest | a declared role no root admits: someone may join in it, but no agent hears them or lists them in `ctx.participants` |
| `partition/unknown-input` | error | declared | `bundle({ session: { partition: '<input>' } })` names an input `bundle({ inputs })` does not declare; points at the `partition:` key |
| `partition/not-string` | error | declared | the partition input is not a `string` input |
| `memory/partition-undeclared` | error | manifest | `uses.memory` declares a note `across: 'partition'` (or allows a `partition/…` scope) in a bundle that declares no `session.partition`: there is no partition to share it across, and the write would be refused at run time (`req.invalid.partition`) |
| `memory/undeclared` | error | manifest | source calls `ctx.memory.<op>(…)` and the bundle's `uses` does not declare the memory module: the call would be refused at run time (`req.invalid.module`) |
| `skills/unknown-tool` | error | manifest | a skill names a tool the bundle does not define: neither one the skill carries (`skill(name, { tools })`) nor a tool of an agent listing the skill. Skills carry script tools; a registry tool is selected with `.tools()` |
| `skills/missing-prompt` | error | manifest | a skill whose prompt is a shipped file (`fromPrompt('<id>')`) with no `prompts/<id>.md`: its rules are what a session pins (reported here instead of `prompts/missing-file`) |
| `skills/unused` | warning | manifest | a skill declared (`bundle({ skills })`) that no agent lists in `.skills([...])`: nobody can load it, yet every session pins its prompt |
| `skills/tool-in-base` | warning | manifest | a skill's tool that the agent listing the skill also has as a base tool (`.tool()`, `.use()`): offered whether the skill is loaded or not |
| `docs/too-large` | error | declared | the reference files under `docs/` are over 2 MB in all (`domain.MaxDocFilesBytes`); names the largest files |
| `docs/no-files` | warning | manifest | an agent searches the reference files (`.docs({ search: true })`) but the app ships none under `docs/` (or none its `paths` match): `search` would find nothing there (with no files at all the runtime does not offer them as a source) |
| `artifacts/unknown-kind` | error | declared | a definition lists an artifact kind (`.artifacts(['<kind>'])`) that `uses.artifacts.kinds` does not declare, or the bundle does not declare the artifacts module; points at the definition |
| `artifacts/docs-undeclared` | error | declared | a definition opts into reference search (`.docs({ search: true })`) in a bundle that does not declare the artifacts module, whose tools `search` and `read` are: declare `uses: { artifacts: {} }` |
| `artifacts/unknown-agent` | error | declared | an artifact kind's `agents` lists a definition the bundle does not have; points at the kind |
| `artifacts/bad-schema` | error | declared | a structured kind's `schema` outside the supported subset (a keyword such as `oneOf` or `$ref` is refused rather than silently not enforced); names the keyword and where |
| `artifacts/partition-undeclared` | error | manifest | an artifact kind `across: 'partition'` in a bundle that declares no `session.partition`: every write would be refused at run time (`req.invalid.partition`) |
| `artifacts/hybrid-is-lexical` | warning | manifest | a kind with `search: 'hybrid'`: hybrid search is stage ii, so the kind is searched lexically for now |
| `clienttool/unknown-arg` | error | manifest | a client tool addressed per call (`to: { arg: '<name>' }`) whose `params` declares no property of that name: the model never fills it, so every call fails ("no participant named"); points at the tool's name |
| `approvals/undeclared-role` | error | manifest | an approval addressed to a role the bundle does not declare (`needsApproval: { to: { role } }` on a tool, pointing at the tool's name; `ctx.needsApproval(reason, { to: { role } })` in a handler, found when the role is written literally): nobody can hold the role, so the call waits until it times out |
| `tools/bad-output` | error | manifest | a tool's `output` schema outside the supported subset (a keyword such as `oneOf` or `$ref` is refused rather than silently not enforced); points at the tool's name |
| `agents/bad-reply` | error | manifest | an agent's typed reply (`.reply(schema)`) whose schema is outside the same subset; points at the `.reply(` call |
| `prompts/store-missing` | warning | node | a `store` prompt the bundle declares (`manifest.prompts[]`, or a `prompt:store:` reference) that the node's coordination store cannot resolve for the app at that ref (default `latest`): sessions fail to open (`not_found.prompt`) until it is put. Not in `LintRules()`: `usecase.Build` checks it, only when the node has a store, and a warning since the operator may put the prompt right after publishing (`arbor seed` puts a directory's `prompts.yaml` before it builds) |

Adding a rule is one entry in `LintRules()` (name, severity, stage, doc, a
check function over the facts), one case in `lint_test.go`'s table, and one
row here (a test checks every rule is in this table).

## 4. Remaining DX questions

Only choices that are genuinely open. Everything the first cut asked about
constructor shape, variadic modules, ctx narrowing, `'handled'`, `kv` vs
`state`, message typing, hook composition, and `defaults` in the manifest
has been decided by the shape above.

1. **Should agent-declared labels default to `mutable`?** The model.md
   example writes `.labels({ sale_captured: 'boolean' })`; with the spec as
   written that declares a label the agent cannot set, since only `mutable`
   keys get `set_label`. The example here spells out `{ type: 'boolean',
   mutable: true }`. If an agent declaring a label almost always means "I
   set this", the shorthand should imply `mutable: true` and bundle-level
   `labels` should stay immutable by default.
2. **Where a session starts.** Settled (2026-11-06, docs/2026-11-06-design-exposure.md):
   the session declaration lists the exposed roots, an open names the root it
   talks to or takes the first exposed, and a post to a partition always names
   its root.
3. **What `beforeTurn` may do to context.** It can rewrite `ctx.messages`;
   `.context({...})` configures the window and compaction but gives the hook
   no surface over the window or recall. Whether that is `ctx.context` on the
   same hook or a separate hook is open.
4. **Tool schemas.** Plain JSON schema objects; handlers receive
   `JsonObject` and cast. Fine at two tools, tedious at twenty; a schema
   library would pull a dependency into the sandbox bundle.
5. **Wake policies.** `{ policy, options }` is emitted flattened (`{ policy, ...options }`) and the
   runtime ignores it. The named policies (join, interrupt escalation) and
   their options are the runtime's open item, and the SDK type should be
   generated from them rather than invented here.
6. **`emit` routing on a child.** `reply` travels to the parent as is,
   other kinds are wrapped `{kind, payload}`. The asymmetry exists so a
   scripted child and a model child produce the same `child_report`; a
   typed `report()` may read better than overloading `emit`.
