# Arbor: the model

This is the detailed reference for Arbor as it is in the code. `docs/core-model.md`
is the short statement it expands; `docs/2026-10-04-design-kernel.md`, `docs/2026-10-04-design-resource.md`,
`docs/2026-10-04-design-agent.md`, `docs/2026-10-04-design-access.md` and `docs/2026-10-04-design-catalog.md` are the
designs behind it, each with the deviations its build left; `docs/history.md`
says why the model is shaped as it is; `docs/tasks.md` is the backlog; `docs/scripting.md`
is the author's guide to the SDK. When this document and the code disagree, the code
wins and this document is wrong. Each section ends, where needed, with a short list of
what is designed but not in the code.

The document follows the three layers (§0): the kernel (§2), the standard library over
it (§3: the agent loop, the model gateway, tools, resource modules, Supervisor), and the
application (§8, the authoring surface); with the middleware at the edges (§4: identity
and access, guardrails, pricing and budget policy, rate limits), then the catalog and
the directory beside the kernel (§5), deployment (§6),
observability (§7), the authoring surface (§8) and the error model (§9). §0 restates
the core model in one page and §1 is the glossary.

## 0. The core model in one page

Arbor is a durable runtime for trees of **actors**. An actor is an inbox, a ledger,
a function that handles the next messages (its **behavior**, `receive`) and an
outbox. It advances only by committed **steps**. An **agent** is an actor whose
behavior is an LLM loop. A **node** is a running Arbor process; nodes hold nothing
between steps, so any node can pick up any actor.

**The flow.** A message lands in an actor's inbox: from a person, another actor, or
a timer. The kernel's wake policy decides when the actor wakes and with which batch
(debounce, messages that arrive together, messages that arrive mid-turn). A node
claims the actor, calls its `receive` with its ledger and the batch, and the handler
works in one or more steps, each committed before the next begins. The node releases
the actor and nothing runs until the next message. A crash loses at most the step in
flight; another node claims the actor and continues after the last committed step.

**What a step commits**, atomically:

| Committed | Why |
|---|---|
| The messages consumed | They are never handled twice |
| The result of a recorded call | It happened once and may be costly or unrepeatable |
| Messages sent | Sending is atomic with the step that decides it |
| Messages withdrawn | A timer the actor no longer wants is taken back with the step that decides so |
| New state | The next step starts from it |

A step may withdraw a message it sent itself that is still pending (`Step.Withdraw`, by
the id it gave the message): it leaves the inbox in the commit's transaction and is never
delivered (§2.2 "Withdrawal").

New state is the actor's own state and status, its **projection** (what it chooses
to show of itself, read by whoever is allowed without touching the state), and two
things about its session the kernel keeps exact: **labels** (how sessions are found)
and the **meter** (named counters a step adds to, summed per actor and per session and
held to caps).

**Replay folds what is recorded; it never re-runs a handler.** A **recorded call**
is an async function whose result is committed to the ledger, a checkpoint the
handler chooses when the result is expensive, must not repeat, or must survive a
crash. What is recorded is the behavior's own: a **recorded entry** carries a type
the behavior chooses and the kernel ignores. A **tool** is the agent's word for a
recorded call with a description and a schema, so a model can choose it. The ledger
is read through a reader that starts at any index.

**Sending.** An actor sends to an address (another actor's inbox; itself with a
later time is a timer) or to its own outbox (it emits, and need not know who
listens). It may send only to addresses it holds: its own, its parent's, its
children's, and any its parent gave it. Spawning is a send that creates a child. A
**binding** carries an outbox to an inbox: it watches a source, filters by type, and
pushes what matches to a target, at least once. Spawn makes the child's outbox to
parent's inbox binding; the definition makes each exposed root's outbox to its
**stream**, what clients read; a behavior may subscribe to a source it holds. A call that
cannot finish within a step is two messages: a request emitted and an answer arriving
later. Nobody reads another actor's ledger.

**Limits** are three mechanisms: meters (quantities that add up, counted exactly in
the commit and capped per actor and per session), deadlines (lifetime, idleness, a
stalled turn, an unanswered call: timers and leases), and structural limits (tree
depth, inbox length, checked when a message is inserted or a step commits). Latency is
observed, not budgeted.

**Identity is the kernel's.** Every message records the principal it came from and
the kernel knows who is a **participant** of a session. Access is coarse in the core
(a bundle declares roles and what each may do; the edge enforces it) and fine in the
bundle's code (the behavior sees a trustworthy sender on every message and decides).
A participant reads the outbox, never the ledger. Exposure is the only surface: the
outside reaches the roots the app's session declaration exposes and the children they
expose, each actor's gate says which roles it takes posts from, and an internal root is
reached only by Arbor's own machinery (the quality module, a schedule's fire) and an
operator on a development node. Delegation is the authentication middleware's: a
service acting for a person becomes one identity for that person.
Three floors hold whatever a bundle does: a ledger is private, an emit addressed to
one participant reaches no other, and a route nobody holds a grant for is closed.

**The forest and its definition.** A session is a tree of actors; above it sit the
partition and the app. Execution is the kernel's: a session is created from a
**pinned definition**, the runtime shape of a forest, and every row carries the app,
revision and partition. Definition is the **catalog**'s: builds, releases, revisions,
labels, ingresses, the configuration (one document of flat keys, a replay's overlay a patch
of them) and prompts exist to produce a pinned definition, every pointer resolved once at
the session's creation, and the kernel reads the pin and never asks how it came to be.

**An agent is an actor.** Its `receive` is the loop: build a context window, call the
model, run the tools it asks for, repeat until it replies. Every model call and tool
call is a recorded call. To build the window it draws on resources: the compactor's
summary and the index it reaches, memory, artifacts, loaded skills and tools. None of
this is in the kernel's ledger format.

**Three layers.** The kernel (forest, actor, inbox, wake policy, claim, step, ledger,
outbox, bindings, identity and participation, labels, the meter, telemetry) has to be
atomic with a step: it lives in the commit, changes rarely, may be native to each store
and knows nothing about models. The standard library (the agent loop, the model
gateway, tools, resource modules, the SDK's surface) ships with Arbor but uses only
what an outside module could use: it is reached from a behavior through recorded
calls and declared by the bundle, and the kernel runs without it. The application is
what the implementor writes in TypeScript and publishes (actors, agents, roles,
settings): published at runtime, versioned by release, no Go; a bundle is its packaged
form. The framework is the casual word for the kernel and the library together. Not
layers: middleware (coarse access and the read filter, guardrails, pricing and budget
policy, rate limits) sits around the edges at fixed interception points and owns no
kernel state; the catalog and the directory sit beside the kernel (what runs, who may
sign in); an application's own service, when it has one, sits above the node and reaches
it through the API.

**Resources are modules.** A resource holds state more than one writer can change, so
it brings its own storage. A **module** is compiled into the node, declared by a
bundle (`uses`), and has six faces: a lifecycle to the kernel, methods and tools to
behaviors, routes to the edge, actions to access, views to the console, and its section
of the configuration (§5.3). Memory and
artifacts are the two modules that ship.

## 1. Glossary

One line per term; each defined once. Two words carry two senses in the code and are
disambiguated here.

| Term | Meaning |
|---|---|
| **Actor** | The basic unit: an inbox, a ledger, a behavior and an outbox; a row in the coordination store (`domain.Agent`, whose Go name predates the word) |
| **Agent** | An actor whose behavior is the LLM loop (`kind: agent` in the manifest; `actor` is the plain case) |
| **Relay** | An actor whose behavior, shipped with the SDK, re-emits each message it receives to the audience that message calls for (`relay: true` on an actor in the manifest, §3.6) |
| **Node** | One running Arbor process; holds leases, never state |
| **Session** | A tree of actors (a forest) created from a pinned definition; the unit of participation, labels and the session meter |
| **Partition** | An optional immutable key on a session, grouping an app's sessions, and a second address beside the session's id (a post to it reaches its running session or opens one, §2.1); a tenant is a separate deployment, never a row |
| **Partition mode** | How many of a partition's sessions may run at once and whether another opens after a close, declared in the bundle: `many` (the default), `one`, `once` (§2.1) |
| **App** | What a bundle declares, under a name; everything durable hangs off it |
| **Bundle** | The TypeScript sources of an app and what the node builds from them; one build per content digest; the application's packaged form |
| **Kernel** | The first layer: what has to be atomic with a step (actors, inbox, steps, ledger, bindings, the meter, identity, telemetry); §2 |
| **Standard library** | The second layer: what ships with Arbor but uses only what an outside module could use (the agent loop, the model gateway, tools, the resource modules, the SDK's surface); it can be swapped; §3 |
| **Application** | The third layer: what the implementor writes in TypeScript and publishes (actors, agents, roles, settings); published at runtime, versioned by release, no Go; §8 |
| **Framework** | The casual word for the kernel and the standard library together: everything that is not the implementor's application |
| **Beside and around the layers** | Not layers: middleware (fixed interception points, owns no kernel state, §4), the catalog and the directory (beside the kernel, §5), and an application's own service above the node (§6) |
| **Definition** | One actor's declared configuration in the manifest, named by URN `app:name:release` |
| **Pinned definition** | What a session carries of its app for life (`domain.Definition`): app, release, revision, partition and its mode, the build's digest, the manifest and the params |
| **Configuration** | An app's one settings document (`domain.AppSettings`), its leaves addressed by flat keys: the dotted path to a leaf, a container's entry name a segment (`actor.support.model.model`, `prompt.support`, `tool.lookup.description`, `app.budget.session_micros`); a revision carries it whole (§5.3) |
| **Overlay** | A sparse patch of the configuration's keys (`domain.Overlay`, RFC 7386: `null` removes), under `actor.`, `prompt.`, `tool.` and `var.` only; a replay's, a probe's or a candidate's, put over its revision's document before anything resolves (§2.12) |
| **Pin** | What a session resolved at its creation and reads for life instead of the catalog: the params of its pinned definition, a prompt's `PinnedPrompt{text, from, version}` among them (§5.2) |
| **Prompt pointer** | A prompt's value that names where its text is (`"store:<id>@<ref>"`, `"file:prompts/<id>.md"`), resolved when a session is created, not when a revision is published; the other form is inline, `{text}` (§5.3) |
| **Tag** | A prompt store's movable name for one version of a prompt (`stable`, `latest` the store's own): the prompts' label, so a revision pointing at one follows it in new sessions |
| **Behavior** | The one function the kernel calls when messages are due: `Receive(ctx, Activation)` returning a `Turn` whose `Step` is called until done |
| **Turn** | One claim of an actor: one epoch, one lease, a sequence of steps |
| **Step** | The unit of commit: consumed messages, a recorded entry, sends and new state, fenced by the epoch |
| **Checkpoint** | A step the behavior commits before the turn ends; the final step is the one that ends it |
| **Recorded entry** | What a step records of the behavior's own: opaque bytes under a type the kernel ignores |
| **Recorded call** | An async function whose result is committed as a recorded entry; a replayed turn returns it without running |
| **Note** | A typed record a step stores beside its recorded entries (`loop.<kind>`); never matched or delivered |
| **Ledger** | The session's ordered record (every message, consumption, outbox row, fact and step, by position) and each actor's own indexed view of it |
| **Reader** | The actor-local view of its ledger: head, forward from an index, backward from an index |
| **Message** | The one interaction primitive: a row in the inbox with a kind, a payload, a sender and a due time |
| **Timer** | A message to oneself with a later due time |
| **Bounce** | An `undeliverable` message the kernel writes back to an actor whose send its addressee will never take (closed at the commit, or closed before reading it); §2.2 |
| **Inbox control** | The roles whose user messages an actor refuses while it stays open: a key of its own state, set by its own step (`ctx.refuse`, `ctx.accept`) or an operator's write its next step applies; a refused post is `conflict.inbox_refused`; §2.2 |
| **Wake policy** | The kernel's rule for when a due batch claims an actor and what joins a running turn |
| **Claim** | A node taking an actor's lease at a new epoch, with the due batch and the unfinished turn's steps |
| **Epoch** | The fencing token bumped on every claim; a commit from an older epoch is refused |
| **Lease** | The node's time-bounded hold on an actor, renewed while the turn shows activity, and given up by the node at least `LeaseTTL/12` before its end once it can no longer prove it by its own clock |
| **Outbox** | What an actor emits: rows with a type and an audience, the actor's voice |
| **Fact** | An outbox row addressed to no one (`@none`): published, matched by bindings, never shown on a stream |
| **Binding** | A watch over a source's outbox, filtered by type, delivering to an actor's inbox or a stream |
| **Stream** | What an exposed root's outbox, with its exposed descendants', is delivered to for clients, resumed by position; an internal root has none (§2.6) |
| **Session declaration** | How an app's sessions are made, declared once per app (`bundle({ session: { roles, partition, exposed } })`, `domain.SessionDecl`): the participant roles and their seats, the partition with its mode and source, and the exposed roots (§2.1, §4.3) |
| **Exposed root** | A root the session declaration lists in `exposed`: the outside reaches it through an ingress, it carries the `http` module and a stream, and its entry says which platform signals its clients are shown (`events`) |
| **Internal root** | A root the session declaration does not expose: nothing that comes through an ingress posts to it, tails it or reads its outbox; Arbor's own machinery (the quality module, a schedule's fire) and an operator on a development node reach it |
| **Exposure** | The exposed roots and the children they spawn with `expose`: the only surface the outside reaches (`domain.IsExposed`: the actor carries the `http` module) |
| **Gate** | The roles whose posts an actor takes: its `.participants([...])`, default the principal role; the open grants them post and tail on an exposed root; `ctx.refuse` and `ctx.accept` are its run-time half (the inbox control) |
| **Role map** | The configuration's `role.<role>` keys (`domain.AppSettings.Roles`): who from outside holds which participant role, by audience and attribute; it names no root |
| **Ingress** | An app's named, addressable entrance beside its revisions (`catalog.Ingress`): a target (a label, a revision or a split), a `kind` (the protocol: `http`, or `a2a`, Agent2Agent, §5.1), an optional outbound target, public or private; a session is opened through an ingress at an exposed root, and every app has the system's `latest` (§5.1) |
| **Outbound target** | Where an ingress pushes the stream of the root a session opened through it talks to (`Ingress.Outbound`: a webhook today), at least once, idempotent on `<session>:<ingress>:<pos>`; the outbound module's cursor follows the stream (§3.4) |
| **Audience** (of an outbox row) | Who may read it: everyone, no one, one participant, or a role |
| **Prev** (of a stream row) | The position of the stream's row before it, delivered or not, whoever either is addressed to; 0 for the first. A follower tells a gap by it. Defined by the session's rows alone (the row's stream is the lowest-id stream binding that matches it); every store serves that one definition (`coordtest`'s generated case). Postgres reads it off the rows when no stream binding names types (each outbox row carries its actor's previous row with an audience, `prev_pos`, and each actor its last, `out_pos`, written in the commit that writes the row; `docs/read-write.md` §4.6) and still searches when one does, costing about 0.116 ms a row walked back to the first row the binding carries (1.4 s a read at 12,000 delivered rows when none is, `docs/2026-11-15-report-typed-stream-read.md`; nothing shipped makes a typed stream binding, `TestNothingMakesATypedStreamBindingUnannounced`); SQLite searches (bounded) and memory passes over the rows |
| **Audience** (of an identity) | The class of caller an authenticator produced (`anonymous` and `service` reserved, and `authenticated` in a role map's admit; any other id a deployment names); the role map admits audiences to roles |
| **Address** | What a send names: an actor id, the sender's outbox, no one, every actor of the session, a peers group |
| **Spawn** | A send that creates a child and makes its report binding |
| **Projection** | What an actor shows of itself, committed with the step; an agent's is its status, summary, phase and held calls |
| **Participant** | A person or system in a session's conversation, with a role and a seat; the stored audience is `participant:<id>` and the SDK's sender principal `participant` |
| **Role** | A seat kind the bundle declares: how many, who may join and how, what it may do (`may`) |
| **Caller** | One request's resolved standing against a session or app: identity, kind, participant, grants |
| **Operator** | A caller holding `sessions:read_all`; the service audience is the platform's machinery |
| **Scope** (coarse) | A token's permission string (`sessions:read`, `admin:write`); in prose "scope" means this |
| **Scope** (a module's) | Where a note or artifact kind lives: its reach (`session`, `partition`, `app`) and among whom; written in code font only |
| **Action** | A fine permission a role is granted: the session's (`session.post`), the kernel's (`ledger.read`, `session.upload`) or a module's (`memory.write`) |
| **Grant** (access) | A session's stored permission: a principal, actions, an actor or definition |
| **Grant** (address) | An address an actor holds beyond its structural ones (`Agent.Granted`, `Send.Grant`) |
| **Meter** | Named counters a step adds to; summed on the actor, its subtree and the session, in the commit |
| **Cap** | A counter, a scope (actor, subtree, session) and thresholds with an action: notify, refuse or stop |
| **Park** | A final step that sets status `parked`; nothing claims the actor but a terminate or an unpark |
| **Retry wake** | A self-addressed timer after a provider failure; the actor stays running between attempts |
| **Module** | A resource compiled into the node with six faces (the sixth its section of the configuration, §5.3); `memory` and `artifacts` ship |
| **Artifact** | A named, versioned document of the artifacts module (`sheet/ana@3`); in prose only this sense |
| **Blob** | A content-addressed byte string in the node's blob store (`art_…` ref); the kernel's sense of the Go word `Artifact` |
| **Exchange** | The record of one model call as made: request, response, usage, cost, the served candidate |
| **Catalog** | The plane beside the kernel that produces pinned definitions (`catalog/`, its own store): builds, releases, revisions, labels, ingresses, settings, prompts, the price sheet and the tunables |
| **Directory** | The edge's plane of managed identities and invites (`directory/`, its own store), read only by authentication and the operator's routes |
| **Retention** | How long an app keeps a closed session in the kernel's tables before the sweeper archives it (`app.retention.archive_after`), and an archived one before it purges it (`app.retention.purge_after`) |
| **Candidate** | A quality entity: an immutable overlay on its experiment's base revision, numbered `c1`, `c2`, …, tried by the experiment's runs; no revision until it is promoted, which merges its overlay into the draft (§3.4, `docs/2026-11-08-design-eval-v2.md` §3) |
| **Benchmark** | A quality entity: the standing owner of cases, scored once per revision (the mean of every grade over the run) against its bands (`docs/2026-11-08-design-eval-v2.md` §3) |
| **Monitor** | A quality entity: evals run over the live sessions a filter admits, sampled after the match (a rate, an hourly ceiling), each match graded when its trigger says (on the match, after a delay, once quiet, at close); its counters per day (`docs/2026-11-08-design-eval-v2.md` §3, §3.4) |
| **Replay** | A session of kind `replay`: one execution of a case under an arm, forked or imported from the case's prefix; never the app's traffic (§2.12 "Replays") |
| **Space** | A run's list of keys or key prefixes the tuner may patch (`Run.Space`, under the overlay's prefixes; empty, the default, lets it patch nothing) |
| **Trace** | One turn's spans under its `arbor.turn` root; a session is never one trace, its turns are joined by the `session.id` facet |
| **Supervisor** | A supervising root that wakes on parks, crashes and cap events of the other roots and acts within a small toolbelt |
| **Skill** | A loadable pair of a prompt and tools an agent may bring into context on demand |

## 2. The kernel

The kernel is what the commit guarantees: the forest, the actor row, the inbox, the
wake policy, claims and leases, the step, the ledger, the outbox and bindings,
identity and participation, labels, the meter and telemetry. It knows nothing about
models. Its operations may be native to a store (a Postgres procedure), proven by the
contract suite in `domain/coordtest`; a feature never is. The reference
implementation is `store/memory`; SQLite ports its Go logic; Postgres mirrors it in
plpgsql.

### 2.1 The forest: sessions, actors, instances, partitions

A **session** is a tree of actors created from a pinned definition. Its row
(`domain.Session`) carries `ID`, `ExternalID` (the opener's own key for the open, unique
per app; see "The external id" below), `EntryAgent` (the root the session talks to: the one its open named, else the first the session declaration exposes; `""` for an instanced root until its instance exists), the embedded pinned definition
(`domain.Definition`: `App`, `Release`, `Revision`, `Partition`, `PartitionMode`, `Build`, `Manifest`,
`Params`; §5.2), `Status`, `Grants` (access grants), `Labels`, `Meter` and `Caps`,
`Participants`, `ForkedFrom`, `CreatedAt` and `ClosedAt`, and the successor's links,
`Successor` and `Predecessor` (written by the transaction that creates the successor,
never changed after, never copied by a fork; "The successor" below). A session is `running`,
`closing` or `closed`. The store closes it with its last live actor (a fork whose
copied actors had all closed is born closed, §2.12) and writes one
`outcome` outbox row for it, derived from the end reason of its `EntryAgent` unless a hook
staged one; a closed or archived session's read carries it as `outcome: {status,
end_reason, summary?, artifacts?}` (2026-11-09). The same write keeps that outcome on the
session's own row (`Session.Outcome`, 2026-11-14): a fact of the session, computed at the close
from the entry actor's last step and kept by the kernel because the close is the kernel's
commit, so a listing reads it off the row and never opens a ledger (`view/sessions` counts and
filters by it). It is nil while the session is open; a fork born closed carries its copied
outcome row's, an import its archive's (archive format 20), and an archived session keeps it. A root whose definition declares `ends_session` (`endsSession: true`, roots
only, off by default) may end its own session from inside a turn (`ctx.endSession`, the
agent's `end_session` tool): one step commits its outcome, a terminate to every other
live root and to its own children, and its own closing, and the session closes with its
last actor as any close does, owing the modules the same lifecycle calls. The step does
not list those targets: it sends one terminate to `@end-session`
(`domain.EndSessionSend`), and the store expands it in the commit's own transaction over
the session's rows as it finds them there (`domain.ExpandEndSession`, each target once,
in creation order), so an instanced root opened while the ending turn ran is ended too. A closed
session stays until it is deleted (§2.13).

**The external id** (`ExternalID`, `external_id`; K-65). For an identified caller it is their own key for the
open: any value up to 256 characters, and an open that repeats it is answered with the session it first made. For an
anonymous caller it is more: the session token they are handed lives 24 hours and nothing refreshes it, so the
external id is the only thing that identifies them once it has expired, and it is a credential. It is at least 32
characters (`usecase.AnonymousExternalIDFloor`; shorter is `req.invalid.params`, field `external_id`, detail code
`too_short`), random, kept by the client, never a business key such as a ticket number, and with no window: an
anonymous caller returns by it for as long as the session lives, until the creator identifies (`participants` identify): the
creator is then the subject they signed in with, and the anonymous id no longer reaches the session (`conflict.duplicate`). A repeat of an open is answered, with the session, its
roots and (to an anonymous caller) a fresh token, only to the caller the first open recorded as its creator
(`domain.Session.OpenedBy`: the creator participant p1 compared through `domain.OpenerSeat`; a person a service acted
for is recorded as the person) and to an operator or a service holding the read-all scope, who are handed no token; anyone else is `conflict.duplicate`, which
names nothing of the session. A session's external id is served, on the session read, its views, a listing and the
ledger's session frame, only to its opener, to operators and to services holding the read-all scope (`Caller.SeesExternalID`): a participant who joined later
reads the session without the field; a service holding `sessions:read_all` (the default scopes of the `service` audience) reads every session and is told the id as an operator is, and is answered a repeat of an open the same way, with no token, while a service without that scope is one participant like another; a call a service makes for a person is judged as the person (`domain.Delegated`), so the service's scope does not reach "S for P" (`Caller.ReadsEveryExternalID`, `Caller.SeesExternalID`). The prefixes `key:`, `a2a:` and `schedule:` are reserved for the ids the node
derives (a keyed open, an A2A context, a schedule's firing): a caller's own that starts with one is
`req.invalid.params`, field `external_id`, detail code `reserved`. An app that admits no anonymous callers loses
nothing by any of this.

**Placement** (`docs/2026-11-07-design-placement.md`, built 2026-11-07): a session is placed
before its id is minted. The deployment's placer (`domain.Placer`, chosen at boot with
`arbor.WithPlacer` and never changed; the default `domain.PlaceByApp` places by the
app's name, folded into the pattern) answers for the app and the partition only, never
the session nor the caller, and the id is `<placement>.<uuid>` (`domain.PlacedID`; a
placement matches `^[a-z0-9][a-z0-9_-]{0,63}$`, so the first dot splits it,
`domain.PlacementOf`; an id with no dot is the default placement's, `""`).
`Session.Placement` is the id's: every store fills it, and the SQL stores generate a
`placement` column from the session id on every table whose rows name a session
(session, its subjects, agent, message, ledger_event, binding, write_end,
lifecycle_call) and on the memory, artifacts (by the session its scope names) and
outbound modules' session rows; nothing reads it yet. A fork keeps its origin's
placement and a successor takes its predecessor's (each is written in one transaction
beside the other's rows, so every store refuses one placed apart, `domain.PlacedWith`,
`req.invalid.params`); an import is placed anew by the importing node's placer (its app,
no partition), its archive keeping the origin's (archive format 13). `store/routed` is a
store over several handles routing every call by placement: the honesty test of the
abstraction (§2.11).

A **partition** is an optional, immutable key on a session grouping an app's
sessions; it has no row of its own. The session declaration names the string input
that is the partition and where an open takes its value from (`bundle({ session: {
partition: { by, from } } })`, `Manifest.Session.Partition`; `from` is `input`, the
default, `identity.subject`, `identity.attr:<name>` or `identity.partition`; from an
attribute, exactly one of its values: an identity carrying none or several of them is
`auth.forbidden`), one rule for the whole app; from `input` only an operator or the service audience may supply it. `identity.partition` is the
token's **partition claim** (§4.1, `docs/2026-10-04-design-access.md` §6): a BFF binds a minted
token to one partition, and the open takes it from there (a caller without one is
`auth.forbidden`, an input naming another partition `req.invalid.params`). Whatever the
source, a token carrying a claim stands in that partition alone: an open, a post to a
partition's address, a session, a listing or a module route anywhere else is
`auth.forbidden`. A tenant is a separate deployment, never a row.

**The partition's mode** (owner, 2026-10-11; built 2026-10-11) is declared in the
session declaration with the partition (`bundle({ session: { partition: { by: 'customer',
mode: 'one' } } })`; the string alone is `{ by }`; the manifest's `session.partition`,
`domain.Manifest.PartitionModeOf`), part of the contract when it is not the default,
and pinned on the session (`Definition.PartitionMode`): how many of the partition's
sessions may run at once, and whether another may open after a close. Three and no
more:

| Mode | Running at once | After a close | An open while one runs |
|---|---|---|---|
| `many` (the default, and the only behaviour before) | any number | anything opens | a new session; every post to the partition opens one too |
| `one` | at most one | the next post or open starts the next | refused, `conflict.partition_running` naming the running session |
| `once` | at most one, and one ever | a post or open is refused, `conflict.partition_closed` naming the session | refused, `conflict.partition_running` |

Only `running` counts as running: a `closing` session takes nothing and does not
hold a `one` partition (under `once` it is ended, as `closed` and `archived` are).
The rule is `domain.PartitionRefusal`, applied by the store inside the transaction
that creates the session (`Sessions.CreateSession`), so two opens of a `one`
partition yield one session in every store: memory under its lock, SQLite under the
store's lock, Postgres under a transaction-scoped advisory lock on the app's partition
(`_partition_admits`, called by `create_session`; the refusal's `session_id` detail
travels in the raised `DETAIL`). The mode that decides is the opening session's (its
release's); the sessions already there count whatever mode they were opened under. A
fork (§2.12) is an operator's copy reached by its id: it is never refused and never
counts. A purge forgets a session, and with it what it held of a `once` partition.
`CreateSession` reads the partition first and refuses what it can before building
anything; the store decides again as it writes.

**The partition address** (built 2026-10-11; through the ingress 2026-10-24,
`docs/2026-10-23-design-ingress.md` §3.5; to a named root 2026-11-06, `docs/2026-11-06-design-exposure.md` D4):
a session is addressed by its id, as ever, and a partition is a second address, named by
the ingress, the key and the root:
`POST /v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages`
(`usecase.PostToPartition`; `sessions:create`). The root is a definition name and there is
no default root (the use case refuses a post naming none, `req.invalid.params`, field
`root`). It takes a session message post's body (`{kind?, payload}`, the same
validation, artifacts by ref) and, for when it opens one, the open's `{params?,
labels?, steps?}` (`steps` is the open's steps cap over the settings', as a session open takes it; a post that reaches a running session ignores it); a body naming `ingress` or `revision` is `req.invalid.params` (the path names
them). The partition source is the session declaration's and the admission the root's
gate's (from `input` the key is the input's value, and only an operator or a service
chooses it; from the identity the key must be the caller's own, else `auth.forbidden`; an
app with no partition has no partition address, `req.invalid.partition`). Under `one` and
`once` it reaches the partition's running session (the newest running one that is not a
fork): that session's pinned revision must have the named root, else the post is refused,
`conflict.partition_root` with the details `revision` and `root` (the partition is still
on a revision without it, and the caller learns it instead of reaching another root);
when it does, the post goes to that root in the running session, by its definition name,
as the caller resolved against that session (a caller who does not reach that root is
refused as a post to it would be, and an internal root refuses whoever is not Arbor's own
machinery, `auth.forbidden`). A caller with no seat there whom the root's open rule admits,
judged at the running session's pinned revision and settings (`OpenRole`), is joined in
that role on the way in, as a self-join would seat them (built 2026-11-20, K-42.1), then
posts; the answer carries `joined`, the participant, when this post seated them. Refused
as a join would be, and with the refusal a post had before (no new code): a caller the rule
admits to no role, a role joined by invitation, an anonymous caller, a role at its max. A
service, which reaches every root, is not seated. An instanced root is reached through
the caller's own instance, by the root's mode as the session routes pick it
(`Roots.OpenRoot`, built 2026-11-21): a participant-mode root's row is the caller's
participant, a role-mode root's the caller's role, a label-mode root's the session's label
value, made on demand when the caller reaches the row it would make; `agent_id` is that
row's id and the answer carries `instance: {key, created}` (only for an instanced root).
A key-keyed root is still reached by its instance's id (`req.invalid.instance_key`; only
the ingress's `/instances` route opens one), as is a label-mode root whose label the
session does not carry. The plain session post
(`/v1/sessions/{id}/messages`) does not join anyone. The running session is the address first: a post lands in
it even when no revision the ingress yields would open at that root, and the running
session's revision answers for the root. With none running it opens a session through
the ingress at that root exactly as an open does (§5.1) and posts to the root; under
`once` after the close it is refused with `conflict.partition_closed`. Under `many` every
post opens a new session. Two posts racing to open a `one` partition land in one session:
the store refuses the second open and that post goes to the session that won. The answer
always carries the session: `{session_id, opened, app, release, revision, ingress,
partition, partition_mode, message_id, seq, agent_id}`, with the open's `roots`, `token`,
`participants` and `warnings` when it opened it (201; 202 when it reached a running one).
`GET /v1/apps/{app}/partitions/{key}` (`usecase.GetPartition`; `sessions:read`) answers
the partition's state, `{app, partition, mode, running_session, running_revision, roots,
sessions, ended}` (the running session's revision and the roots it exposes, so a refused
caller can see why), to an operator or a service, to a present participant of one of its
sessions, or to a caller whose own partition it is (the latest revision's session
declaration takes the partition from the identity, and the caller's is this one), judged
on the caller the edge resolves at the partition (`usecase.Callers.Partition`: its
standing there, the newest session of the partition where it is a present participant);
anyone else is refused by that caller (`Caller.Refuse`: 401 for an anonymous caller where
the app admits none, 403 otherwise). The
operator's partitions listing (`GET /v1/admin/apps/{app}/partitions`) carries the latest
release's `mode` and each partition's `running_session`; a session read carries
`partition_mode`. `@arbor/client` has `partitions.send(app, key, text, { root, ingress? })`
(a call naming no root is refused before any request) and `partitions.get`, the generated
app package `partitions` when the app declares one, the CLI `arbor session send
--partition <key> --root <name> [--ingress]`.

**The successor** (continue-as-new; owner, 2026-10-11; built 2026-10-11): a root that
ends its session (`ctx.endSession`, the agent's `end_session` tool) may name the session
that continues it, `{ successor: { params?, labels? } }`: the next session's inputs and
labels. The outcome carries the request (`domain.Outcome.Successor`). Under `once` it is
refused where the root calls (`req.invalid.successor`, `domain.SuccessorAllowed`: one
session ever); under `one` the successor is the partition's next running session; under
`many`, or with no partition, it is a linked new session. A fork names none (the store
owes nothing for a fork: an operator's copy continues nothing).

- *The close owes it.* The write that closes the session (whatever closes it: the
  root's last turn, a sweep, a kill) writes, beside the modules' `session_closed`, one
  lifecycle row of the kernel's own, call `session_successor` with no module, carrying
  the request (`domain.SuccessorCallOf`; Postgres in `_maybe_close_session`). It is the
  successor's open, owed with a binding's guarantee: a node that dies right after the
  close leaves it owed, and the next sweep makes it.
- *The row holds the partition.* While a session of a `one` or `once` partition owes
  its successor's open, the store refuses any other open there with
  `conflict.partition_continuing` (retryable, naming the ended session in `session_id`;
  `domain.PartitionRefusal`'s `continuing`, read from the owed rows in the create's
  transaction under the partition's lock). Before the close the predecessor is still
  `running` and holds the partition as any running session does; from the close the row
  holds it; from the successor's create the successor does. Nothing else opens in the
  partition at any point of the handover.
- *The successor's create links both rows.* The node's successor opener
  (`usecase.OpenSuccessor`, made by the module host right after the close and on every
  sweep, and by a post to the partition that meets `conflict.partition_continuing`)
  opens it with `Predecessor` set: the store judges the link
  (`domain.SuccessorLinkRefusal`: the predecessor exists, is the same app's, is in the
  same partition, has ended, is no fork, and has no successor yet, else
  `conflict.successor_exists` naming it) before the partition's mode, in which the
  predecessor never counts and a session that handed on counts neither as running nor
  as ended, then writes the successor with `Predecessor`, sets the predecessor's
  `Successor` and deletes the owed row, all in the one transaction that creates it
  (memory and SQLite under their locks; Postgres in `create_session`, the predecessor's
  row locked `FOR UPDATE` so two opens of one successor serialize, then the partition's
  advisory lock). A repeat (a sweep after a lost acknowledgment) finds the link and
  answers the successor.
- *How it opens.* On the same app, through the ingress the predecessor came through
  (its `arbor.ingress` label) at the predecessor's entry root, pinned on the revision
  that ingress gives at the open (a split draws again, among the revisions with that
  root; a successor may run a newer release than its predecessor, and its mode is its
  own release's); a predecessor of the explicit open (no `arbor.ingress`) continues on its
  own revision at its entry root. It opens in the predecessor's partition (the
  release's partition input is set to it, whatever the params say), as the predecessor's
  creator (participant `p1`, with the scopes the row kept: admitted by the settings as
  any open is), with the predecessor's other present participants under their ids and
  roles (a role the release no longer declares drops its holder), with the steps cap
  and the budget the settings give. A refusal no retry changes (the inputs no longer
  validate, the creator is no longer admitted, the predecessor was purged, the release
  declares no partition, the ingress is gone or private to a creator who is not
  privileged, or no revision it yields has the entry root) gives it up
  (`usecase.SuccessorGivenUp`): the row is settled, the partition is free, the node logs
  why. It never continues on a revision lacking its entry root. Anything else (a store or the catalog out of reach) leaves it owed.
- *Nothing is copied.* The successor's actors boot as any new session's do and read
  the partition's memory (§3.4); what the next session needs, the app writes there
  before it ends. The kernel carries the request's inputs and labels and nothing else.
- *Reads.* A session read and the listing carry `successor` and `predecessor`; a post to
  the partition reaches the successor once it runs (the partition's running session, as
  `GET /v1/apps/{app}/partitions/{key}` and the operator's partitions listing name it),
  and its answer carries `predecessor`; a post to the closed predecessor by id is
  refused as any post to a closed session (`conflict.session_closing`), with a
  `successor` detail naming the session that continues it. The console's session page
  shows "continued from …" and "continues as …" beside the fork badge; `arbor session
  get` prints both.
- *Left out:* an archive or a purge of the predecessor before its successor opened
  keeps the owed row (the opener links an archived predecessor and gives up on a purged
  one); an anonymous creator's successor is opened for a new anonymous creator whose
  session token reaches no one, so an anonymous caller does not post to the successor
  (the participants who carried over do); the console's Partitions tab shows a continuing partition as running
  nothing until the successor opens.

**Schedules** (owner, 2026-10-11; built 2026-10-11; `docs/2026-10-04-design-resource.md` §6): an
app's noun beside its partitions, never a session's. The bundle declares each by name
(`bundle({ schedules })`, `Manifest.Schedules`: a `text`, or a `kind` and `payload`; the
`root` it posts to, required, a root of the bundle, exposed or not, since a schedule is
Arbor's own machinery (the lints `schedules/no-root` and `schedules/unknown-root`, the
manifest's `required`); a fixed `partition` or none), the
environment arms it (`schedule.<name>: {spec, partition, overlap, paused, ingress}`,
environment-only, read live: `spec` a five-field cron expression or `every <duration>`,
**in UTC**; `ingress` the one it fires through, default `latest`), and the schedules
module fires each due tick once across the fleet (a lease per tick) as a post to the
partition through that ingress at the schedule's root: `PostToPartition` as the app's
own service identity (`app:<app>`, `domain.ScheduleIdentity`, which is Internal and so
reaches an internal root), the partition the schedule's whatever the session
declaration's source, the role map not asked and a private ingress not refused,
delivered to the root (in a running session, under the refusal above). The publish
refuses a schedule armed through an ingress that does not exist or yields no revision
with its root, so a schedule cannot be armed onto nothing (`docs/2026-10-23-design-ingress.md` §3.7). An app with no partition posts to the app: every firing opens a session of it
(it is `many`). `overlap: skip` (the default) drops a firing while the partition has a
running session (with no partition: while the session the schedule last reached runs),
recorded as `skipped`; `allow` posts anyway (under `one` into the running session, under
`many` beside it). A missed tick fires once on the next pass, a paused tick passes
without firing (the next run still computed), a failed post retries with backoff within
its tick. Read and paused at `GET /v1/admin/apps/{app}/schedules` and `POST
…/schedules/{name}/pause|resume` (which write `paused` in the environment document).
A second pause is the module's own: **a partition's erase pauses every schedule that fires into it**
(`schedules_run.paused_reason` = `partition_erased`, set by `usecase.ErasePartition` before anything is purged, even when the erase is then refused for a running session: the schedules stay paused until resumed,
through `SchedulePauses`), since a tick that fired after the erase would open a session there and bring the
partition back. It never writes the configuration: the declaration and `schedule.<name>.*` stay as they are.
The schedule reads as paused everywhere (`paused: true`, with `paused_reason: "partition_erased"`; `arbor schedule
list` says so), its tick passes, and a paused run is never claimed or leased. Only `arbor schedule resume` clears
it, an explicit act: the schedule then fires and re-creates the partition as any first fire would. Either the
settings key or the module's pause pauses a schedule; the erase's answer names what it paused
(`schedules_paused`) and what was paused already (`schedules_already_paused`).

An **actor** is a row (`domain.Agent`, the Go name predating the word):

| Field | Meaning |
|---|---|
| `ID`, `SessionID`, `ParentID`, `Path` | identity and place in the tree; `Path` is `/{root}/…/{self}`, set by the store |
| `DefinitionURN` | `app:name:release`, which definition the actor runs |
| `Modules` | the definition's host-module configuration, resolved at creation or spawn |
| `Status` | `initializing`, `running`, `parked`, `closing`, `closed` |
| `State` | the actor's private state, replaced on commit; opaque to the kernel |
| `Projection` | what the actor shows of itself, stored with the step that returned it |
| `Epoch`, `LeaseHolder`, `LeaseExpiresAt` | the claim: fencing token, node, lease |
| `LastTurnAt`, `TurnCount`, `FailedTurns` | turn accounting; `FailedTurns` is the turn's total of resumed unfinished epochs and resets on a finished turn; it is a total for the reflection, never the park's count (the park counts failures since the turn's last progress, below) |
| `Meter`, `Subtree` | own counters and the roll-up of the actor and its descendants |
| `Caps` | actor- and subtree-scoped caps |
| `MaxLifetimeAt`, `Idle` | the sweeper's deadlines |
| `Granted` | addresses held beyond the structural ones |
| `Name`, `InstanceKey` | a child's name, unique among its siblings; an instanced root's key |
| `Principal` | who the actor acts for: the app, or one participant by its id (`{kind, participant}`), set at creation, never changed (below) |
| `StateRelease` | the release that last wrote the state, stamped at every finished turn |
| `LedgerHead` | the newest index of the actor's own ledger |

Status transitions are `initializing` to `running` or `parked`; `running` to
`closing` or `parked`; `parked` to `closing` or `running` (the unpark); `closing` to
`closed` (`domain.ValidAgentTransition`). An actor is live while `initializing`,
`running` or `parked`.

**Roots and instances.** A root definition declares `instance: singleton |
participant | role | label:<key> | key`. Singleton roots get their rows at session
creation. An instanced root gets a row when a caller first addresses it by name
(`POST …/roots/{name}/messages`): the key is the caller's participant id, its role, or
the session's label value, the row is named `<definition>[<key>]`, and the store's
`EnsureRootInstance` is an atomic find-or-create of the open row for (session,
definition, key). A closing or closed instance is never reused; the `instance_opened`
fact names the one the new row follows. While every root of the session is closing or
closed (what an end leaves, its targets decided in its commit), it opens none:
`conflict.session_closing`, read in its own write (`domain.ErrSessionEnding`, defect pass
P7, 2026-11-07), so no root opened after the end outlives it; the session's status and
the partition's admission are unchanged. An instanced root may be exposed: a session
opened at it has no `EntryAgent` (`""`), since no instance exists yet, and its
instances are reached by name: a caller's by the root's name, and another root's by
`<definition>[<key>]` or `<definition>[*]` over a peer edge (below).

**Principals** (`docs/2026-11-10-design-connections.md` §1, built 2026-11-09). Every actor acts for
the app or for exactly one participant of its session, a fact of its row
(`domain.Agent.Principal`, `domain.ActorPrincipal{Kind, Participant}`), set when the row
is made and never changed, never inferred from who spoke. A root's comes from its
definition (`agents[name].principal`: `app`, the default, or `opener`) and the arrival
that made the row (`domain.RootPrincipal`): an opener singleton acts for the session's
creator (`p1`), an opener root in `participant` mode for the participant its key names,
and a root a schedule or a service opened, with no one's arrival behind it, for the app;
`opener` on a non-root or on a root instanced by role, label or key is refused at publish
(`not_root`, `shared_instance`). A child inherits its parent's unless the spawn's `for`
says `app` or names a present participant (`domain.SpawnPrincipal`, `req.invalid.params`
otherwise); the model's spawn tool takes no `for`. The row keeps the participant's id,
control data as a speaker's is; the subject is the session's participant row's
(`Session.PrincipalSubject`). The principal is not the speaker (§4.1): a turn runs as
who woke it, and an actor acts for whom its row says, whoever woke it.

A bound actor's own outbox entries commit for its principal unless they name an audience
or say `for: everyone` (`domain.ForEveryone`, committed as every participant):
`stampSends` applies `ActorPrincipal.OutboxAudience` to every send of the step, so a
reply, an emit, an interim reply and the loop's notes are its principal's, while a hold's
`call_waiting` and `call_settled` keep the hold's addressing and the outcome is
everyone's. Its live text is its principal's too (`Caller.HearsLive`, the tail and the
outbox follow). A call that acted for a participant records `acted_for`, the subject (a
tool result's `arbor.acted_for`, a `ctx.call` or host entry's `acted_for`, the
`arbor:http` exchange's): the ledger view reads it back per step (`acted_for`,
`domain.ActedForOf`), and the session read shows `principal` on every actor. The kernel
reads nothing else of it; the connections module (N2, N3) uses it at the egress: a
participant's credential is injected only into a call made by an actor whose principal
is that participant (`domain.CallerOfRecord`, built in N3); a credentialed record's
`acted_for` is whom the token acted for (none for the app's token standing in).

**A root instanced by a key** (`instance: key`, built 2026-11-07, `docs/2026-11-07-design-a2a.md`
§2.2): one row per key chosen when the instance is opened, never derived from the
caller: an actor per ticket, per order, per task. `POST
/v1/apps/{app}/ingress/{ingress}/roots/{root}/instances {session, key?}`
(`roots.instances.open`, `sessions:write`; `usecase.Roots.OpenInstance`) opens the
instance of the key in the session the body names (the app's, and when it came through an
ingress, this one; `req.invalid.params`, field `session`, otherwise), the key given or
minted by the node (`domain.CheckInstanceKey`: 1 to 128 characters, no whitespace and
none of `[ ] *`, else `req.invalid.instance_key`), and answers `{session_id, root, key,
agent_id, created}` (201 when it made the row, 200 when the key's open instance was
there). The caller must hold post on the row it would reach, as any open of an instance
asks: every participant the root's gate admits reaches each instance
(`domain.InstanceKeyMatches`), an internal root grants no one; a root of another mode is
`req.invalid.params` (field `root`). A post to an instance is by its actor id as any post
is; naming a key-keyed root (`…/roots/{name}/messages`) resolves no key
(`req.invalid.instance_key`, `domain.Caller.InstanceKey`). The CLI is `arbor session root
open --session <id> --root <name> [--key <k>]`, the actor id alone on stdout. Only a root
declares it (`not_root`, as for every mode). An actor's session is found by its id alone
(`usecase.ActorSession`) for an edge whose protocol names actors and not sessions.

**Peer edges.** A bundle may declare edges between any two of its roots, singleton or
instanced (`peers: [{from, to}]`; the SDK's `between` is two; refused only for an edge to
itself or one declared twice). An edge is a grant of the recipient's **definition address**,
`@root:<definition>` (`domain.RootAddress`), which stands for every root row of that
definition in the session: the singleton's, or each open instance's, whatever its key
(`domain.Holds`: the recipient has no parent and its definition is the one named). Every
row of the sending definition holds it (`Manifest.PeerGrants`): the open writes it on a
singleton's row, and `Roots.instance` on an instance's as the instance is made, so an
instance opened later holds its edges and is reached by them. It is held, never sent to
(a definition is not an addressee) and never handed on (a send's `Grant` refuses it). The
sender may send across an edge, never spawn or close across it. A send names the recipient
(`ctx.send`, a hook's `ctx.send`, the agent's `send` tool; resolved by
`domain.ResolveRootName` over the manifest, and by `domain.ResolveHeldRootName` over the
definitions the sender holds in the loop):

- `support`: a singleton's row;
- `assistant[p2]`: the open instance of `assistant` keyed `p2`; none open is
  `conflict.not_addressable`, since a send never makes an instance (one is made on a
  caller's first address, above);
- `assistant[*]`: every open instance, in creation order, one send each (a group is not an
  addressee); none open is no send and no error.

`ctx.instances('assistant')` lists the open instances (`[{id, key}]`, creation order) for a
behavior that wants to choose; the actor must hold the definition address. What a step
commits does not change: each send is one actor addressee.

### 2.2 Messages and the inbox

A message (`domain.Message`) is a row with a store-assigned `Seq` (global order), an
`ID`, the session, `ToAgent`, `FromAgent` (empty from outside), `Kind`, `Payload`,
`DeliverAt`, the producer's `TraceContext`, and once consumed `ProcessedAt`,
`ProcessedEpoch` and `ProcessedPos` (the ledger position of the consuming commit), or
once withdrawn the same three of the withdrawing commit and `Withdrawn`. A
message with a future `DeliverAt` is a **timer**. A delivery through a binding
carries `Via` (the binding, its maker, the entry kind, position, depth and source URN).
Beside it, `Speaker` (`{participant, role}`, nil for nobody in particular) is who spoke,
the platform's and never the sender's code's: a post from outside carries the caller's
participant, every message a turn sends carries the turn's speaker (§4.1 "The identity a
turn runs as"), and a binding's delivery carries its entry's. It is stored with the
message in every store (a `speaker` column of `message`, and of `outbox_event` for an
outbox row's, which no reader of the outside sees), shown on the ledger's message and
outbox rows (`LedgerEntry.Speaker`), and carried by a fork, an archive and an import.

| Kind | Meaning |
|---|---|
| `boot` | the first message of an actor: a spawn's send or a root's creation |
| `user_msg` | a client post; its payload is stamped with the speaker |
| `client_event` | a client-posted event, including a held call's answer (subtype `call_answer`) and session facts delivered to a root |
| `child_report` | a child's report, through its spawn binding |
| `child_event` | a child's abnormal or terminal transition to its parent: `parked`, `crashed`, `stalled`, `max_steps`, `closed` |
| `peer_msg` | an actor's message to its parent, a child or a peer |
| `wake` | a self-addressed timer; the payload's `kind` says which: `retry`, `checkup`, `join-timeout`, `approval_timeout`, `call_timeout` |
| `terminate` | close; the kernel sends it on a terminate cascade, the sweeper on a deadline |
| `unpark` | returns a parked actor to service |
| `inbox` | an operator's write of an actor's inbox control (below): the whole list of roles it refuses, applied by the host in the actor's next step |
| `undeliverable` | the kernel's bounce: a message an actor sent that its addressee will never take, back to its sender (below); never sent by an actor (`req.invalid`), never posted by a client |
| `wiretap` | a presentation kind only: nothing stores one; a definition-made binding's delivery is read as one by the wake config |
| `note` | defined; no kernel producer |

Every message from outside records its principal: `PostMessage` sets the message's
`Speaker` (the present participant and its role), the one place it is kept (the payload
carries no copy since defect pass P5, 2026-11-07; the SDK's `m.speaker`, the loop's
speaker tags, the ledger and outbox reads' `speaker` and the console read the field), and, for a
delegated identity, `posted_by` (who really called); a client payload naming either is
refused. An actor's own send
records its id as `FromAgent`. The inbox is bounded at the client door
(`domain.MaxInbox`, 1000 unprocessed rows: `conflict.inbox_full`, retryable). An insert
is idempotent on the message's id within its session (`Inbox.InsertMessage` answers the
stored message's seq and lands nothing new; coordtest `InsertIsIdempotentOnTheMessageID`):
a post made again under an id Arbor's machinery names (a schedule's firing,
`PostMessageCmd.MessageID`) lands once. A message
for a closed actor is refused by the store in the insert's own write
(`Inbox.InsertMessage`: `conflict.agent_closed`, not retryable; nothing stored, no
position taken), since a closed actor is never claimed again: a post that passed the use
case's read of the actor while it closed is refused, not stored and never consumed. A
closing actor refuses one the same way (defect pass P6, 2026-11-07: its close consumed
it unread), under the same code with a detail saying so (`domain.ErrAgentClosing`:
`{field: "agent", code: "closing", value: <id>}`), so a post that passed the edge's
read as the terminate committed is refused, not discarded; the edge's own read still
refuses a closing actor as `conflict.session_closing`. A `user_msg` from a role the
actor's inbox control refuses is refused at the door (`conflict.inbox_refused`, below).

**The bounce.** An actor's send is never refused because its addressee is closed (after
Erlang's monitors): it comes back. Every message is consumed by a turn, refused to its
caller, or bounced to its sender. Two writes bounce, deciding it with the same pure
functions on every store (`domain.Bounces`, `domain.BouncesTo`, `domain.BounceOf`; the
Postgres procedures mirror them as `_bounces`, `_bounce`, `_undeliverable`):

- **At the commit.** A send to an actor that is `closed` or `closing` at that commit (a
  closing one's close would consume it unread: defect pass P6) is not stored for
  it, takes no index of the sender's own ledger, and hands on none of its grants; in the
  same write the store inserts one `undeliverable` message for the sender. The commit
  succeeds.
- **At the close.** When an actor becomes `closed` (its own closing step or a kill),
  each message still unprocessed in its inbox (a delayed one not yet
  due among them) is marked processed as now, and each that another actor's step sent is
  bounced to that sender in the same write, after the close's own row (a child's
  `child_event`), in the order received.

Never bounced: a bounce, a terminate (any message of kind `terminate`; a terminate to a
closed or closing actor is simply not stored, and the live descendants it would close still
close, §2.6), a spawn's first message (known by its place, not
its kind: its id is `spawn:<child>`, `domain.SpawnMessageID`, whatever kind the spawn sent; a
root's boot comes from outside), a wake,
an unpark, a message an actor sent itself, a binding's delivery (`Via` set: a
subscription is not a send), and anything from outside (no sender). A sender that is
itself `closed` gets nothing (there is nobody to tell); a `closing` one still gets it,
and its own close consumes it without bouncing it again. The silent drop to a closed sender
is the intended behavior (the owner's decision, 2026-11-17, K-4): the message stays in the
addressee's ledger as processed at its close, and no bounce, event or count says more. It
is held on every store by the contract scenario `BounceNothingToAClosedSender`
(`domain/coordtest/bounce.go`) and in the stress harness by the invariant
`NothingSentIsLostAtAClose`, whose situation `SitCloseUnreadClosedSender` covers it. The bounce is a row of the
kernel's (no actor's ledger indexes it until its sender consumes it): `ToAgent` the
original sender, `FromAgent` the actor that did not take it, id `undeliverable:<the
original's id>` (one per message: a retried commit is refused by its step order, and a
close happens once), due at once, with the original's speaker and trace context (the
turn it wakes runs as whoever caused the send, §4.1), and a work notice for the sender;
the wake policy decides as for any kind. Its payload (`domain.Undeliverable`):

```json
{"reason": "closed", "to": {"id": "<addressee>", "definition": "<its definition's name>"},
 "id": "<the original message's id>", "kind": "<its kind>", "payload": <its payload>}
```

`reason` is an open set (`closed` today), so no reader may take `closed` to be the only
value; the inbox control below refuses posts from outside and bounces nothing. The bounce is its own record: it is a
message row of the session's ledger, listed by kind like any other (`LedgerSince`'s
`Kind`), carried by a fork (its ids re-keyed), an archive and an import. The agent loop
reads it to the model as one sentence, then the message: `[undeliverable] Your message
to researcher c-7 was not delivered: it has closed and will not come back, so it will
never read it. The message (peer_msg) was: <its text>`. A behavior reads it as any
message (the SDK's `Payloads['undeliverable']`, `Undeliverable`).

**Withdrawal** (`Step.Withdraw`, 2026-11-10). A step may take back a message its actor
sent itself that is still pending, a timer not yet due or one due and not yet consumed,
naming it by the id the actor gave it when it sent it (`Send.ID`; a session's message ids
are unique within it). The commit marks the message's row withdrawn in its own
transaction (every store: Postgres's `commit_step` takes the ids as `p_withdraw`), and it
is never delivered, claimed, counted as joined, or advanced to by the session's clock.
The row stays in the record: the ledger reads a `withdrawn` row (`domain.EntryWithdrawn`)
at a position of the commit, after the step's own row and before its sends, its `Seq` the
message's, and the actor's own ledger indexes it (`ActorWithdrawn`: received, recorded,
withdrawn, sent). A withdrawn message is never a `processed` one, so a reader tells a
consumption from a withdrawal by the row. A message another actor sent, or one the actor
sent to another actor, is not its to withdraw: the commit is refused
(`conflict.not_withdrawable`, not retryable, naming the first such id in the order the step names
them, and of that id's messages the lowest seq, on every store) and changes nothing. One consumed or withdrawn
already, and an id the session does not know, are no error and change nothing, so a step
run again repeats its withdrawal; a commit refused for any reason withdraws nothing. A
fork taken before the withdrawal holds the timer pending; a fork after it, an archive
(format 19) and an import read the withdrawal. The compare carries it among what the
step's write added. The loop withdraws its stale wakes (§3.1: a held call's timeout, an approval's, a join's deadline), and an actor
withdraws its own timers with `ctx.withdraw` (docs/scripting.md "Timers and
withdrawal").

**The inbox control.** An actor refuses the user messages of some of the app's roles while
it stays open: a root says "I take no more from the customer" without the session ending,
so the session keeps running, employees and children keep working, the record keeps
growing, and the app decides later whether to end the session or reopen the root. Each
box of an actor has a gate declared with the app and one the actor sets as it runs: the
outbox has its bindings and what the actor emits and for whom (and, on an exposed root,
the platform signals its clients are shown); the inbox has its gate, the roles of its
`.participants([...])`, which the open turns into grants by role, and this. Nothing runs on a node between steps, so the refusal is a committed
fact the door reads: a key of the actor's own state (`domain.AgentState.Inbox`, an
actor()'s and an agent's alike, the one key of an actor's state that is the platform's,
never shown in its `ctx.state`), projected as its status is (`domain.AgentProjection.Inbox`;
an actor's projection, its behavior's own, carries it under `inbox`, a key the host keeps).
It is `{refuse: [role…], reason?, message?, at, by}`: the roles whose user messages the
actor does not take, why (for the record, one line), the words a client may show a refused
poster (at most 500 characters), when, and who set it (`self`, the actor's own step, or
`operator`). An absent control accepts everyone; one that refuses nobody is removed.
The control works at the door and never on a message in hand: a refused post is not
stored, while a message already in the inbox
is the next step's to consume whole (a step has no acknowledgement to withhold), so the
only thing an actor can do with one is ignore it. The door records a refusal as an
`inbox_refused` platform message to the actor (`{role, at}`; the refused words are not
kept), which the host takes at the start of the actor's next step with no receive and
counts on the control: `refused: {count, role, at}` (`domain.InboxState.Refused`, the
last counted refusal's role and time), a committed fact of the actor's state that the
session read shows under the agent's `inbox`; a count writes no `inbox` entry, and
accepting everyone ends the control and its tally (2026-11-09). At most one record waits
per actor: its id is the actor's, its control's time and the tally committed
(`domain.InboxRefusalID`), so a refusal while one is unconsumed inserts the same id, which
the inbox answers with the stored message, and records nothing. So `count` counts the
refusals the actor's steps took, one per record: refusals that arrive while a record waits
are refused at the door all the same but not counted, and a refused caller cannot make the
actor step more often than its steps consume the record. Every step that changes it also emits an `inbox` entry for no participant
(`domain.InboxSend`: `{agent_id, refuse, reason?, message?, by, at}`, `refuse` empty when
the actor reopened), so a client following the session learns of the change without
reading the projection, and the ledger shows when the door changed; one entry per step,
the control as the step leaves it.

The actor sets it with `ctx.refuse(roles?, { reason?, message? })` and `ctx.accept(roles?)`
(docs/scripting.md), each an effect of the step that commits it: `refuse` adds roles (no
roles is every role the app declares, expanded at the call to the declared list: the
declaration is pinned on the session, so `accept(['employee'])` after `refuse()` reopens
one), keeps the words it is not given, and `accept` removes roles or, with none, clears
the list. A role the app does not declare (`domain.Manifest.ParticipantRoles`; `*` is not
a role) is `req.invalid` at the verb with the role's field. `ctx.agent.inbox` and
`ctx.actor.inbox` read it as of that point in the step, a verb earlier in the same step
reflected. An agent's hooks call them (and so a module's hooks, and an `afterTurn` reading
a client tool's result); from a tool handler they throw, and the model has no tool for it.
An operator sets the whole list from outside: `POST /v1/apps/{app}/sessions/{id}/agents/{agent}/inbox`
with `{refuse: [role…] | "all", reason?, message?}` (`admin:write`; `[]` or none accepts
everyone; `arbor admin session inbox`). The write is not a step of the operator's: it leaves a
platform message for the actor (kind `inbox`, `domain.InboxSet`) that always wakes it, and
the host takes it off the batch at the start of the actor's next step and applies it there
(by `operator`), the receive running only when something else came with it, so the model
is not called for it. A turn running when it lands never takes it (neither the merge
between steps nor the loop's own drain hands it on, as with a terminate): it waits for that
turn to end and starts the next. A parked, closing or closed actor refuses the write as a
post would be refused (`conflict.parked`, `conflict.session_closing`,
`conflict.agent_closed`). A resumed turn applies a write it had consumed again, which is no
change; a fork and an archive carry the control with the state.

`PostMessage` refuses a `user_msg` posted by a caller whose role (the speaker's the
message would carry, `domain.Caller.Poster`) the addressed actor's control lists:
`conflict.inbox_refused`, not retryable, its reason the control's `message` when it has
one, its details the `role`, the `reason` and the `message`; nothing is stored. A
`client_event` (a held call's answer, a client tool's result) still lands. A service and an
operator are not roles and are never refused, however they joined; a service posting as a
participant posts that participant's message. The store's write is not touched: a message
that passed the door while the closing step committed is consumed by the next turn as any
other (or, once the actor is closing, refused in the insert, `domain.ErrAgentClosing`). Sends between actors are not touched either: a child's report and a peer's send
land whatever the root says to customers. The session read, the agents list and a parent's
view of a child show the projection's `inbox` as they show the status (`domain.Shown`;
the children block's line ends `; refuses customer`), and `arbor session get` prints it.

**What an actor shows** (built 2026-11-07, a2a B2; `domain/shown.go`). A behavior the
library ships over an actor (the SDK's task behavior, §5.1) may project a value of its
own beside the actor's status, as the inbox control is projected: the script host's
`show` effect (`{key, value}`, the SDK's internal raw effect) stages it, the step keeps it
under the platform's key of the actor's state (`domain.AgentState.Shown`, an actor()'s and
an agent's alike) and writes it at the top level of the actor's projection under its key
(`domain.ProjectAgent` for an agent, laid over an actor's own projection whenever the step
commits one or changes what it shows; a `null` value removes it). A key is namespaced,
`<consumer>.<key>` (`domain.CheckShownKey`, at most 256 KiB), so it never meets the
projection's own fields; a participant's read of the projection keeps it
(`domain.ReadFilter`). The kernel stores both opaque and reads neither.

**A message that references artifacts.** A `user_msg` may name the session's stored
artifacts by ref: `POST …/messages` with `{kind: "user_msg", payload: {text,
artifacts: ["<ref>", …]}}`, the refs `POST /v1/apps/{app}/sessions/{id}/artifacts` returned (at
most 32). `PostMessage` checks each against the session's artifact store: a ref the
session does not hold, or one the caller may not read (`domain.Caller.ReadsBlob`), is
`not_found.artifact` and nothing lands; a list that is not of strings is `req.invalid`.
The message is stored with the refs. A plain actor reads them in `m.body.artifacts`
(the SDK's `user_msg` body); the agent loop gives the model the text and then one line
per ref, `[artifact <ref>: <mime>, <size> bytes, "<description>"]` (the description
where the artifact has one; `[artifact <ref>: unavailable]` when the store does not
answer), resolved as the message is consumed and journaled with it; the artifacts
module's `read` tool takes an `art_…` ref and reads the session's blob (a text one's
content, a binary one described). `@arbor/client`'s `send(text, { artifacts })`,
`arbor session artifact add <file>` and `arbor session send --artifact <ref>`, and the
console's composer (a paperclip that stores the file as it is picked) send them.

**A key on a post** (built 2026-11-16). A write whose first attempt applied and whose reply was lost would be
applied twice when a client repeated it, so every route that posts a message, a client event or a post to a
partition, and every route that opens a session, reads the request header `Idempotency-Key` (`domain.CheckIdempotencyKey`:
1 to 256 visible ASCII characters, else `req.invalid.params` with the detail field `Idempotency-Key`; the artifacts
and memory modules' routes read it the same way). Under a key the message's id is derived, never minted:
`usecase.KeyedMessageID` hashes the caller of record (the identity's subject, the subject of the service acting
for it, and for an anonymous caller its participant id), the target actor and the key, under the prefix `key:`, so
one caller's key never returns or collides with another's. The store's insert is idempotent on the id and answers
the stored message's seq whether a turn consumed it or not (every store, `tests/scenarios`'
`TestAKeyedPostRepeatedAfterItsTurn…`); the use case reads the ledger's head before the insert to tell a message
stored now from one stored before, and reads the stored one back: the same kind and payload is a repeat, answered
with the first attempt's `message_id` and `seq` and `repeated: true` (nothing is stored, woken or counted a second
time), another body is `conflict.idempotency_key` (409, not retryable; detail field `Idempotency-Key`). The
closed checks come before the insert, so a repeat after the session or the actor closed is refused as a first post
would be. An answer to a held call is one message per hold already (`usecase.CallAnswerID`) and takes no key.
A post to a partition derives the open's external id from the same key (`usecase.KeyedExternalID`: the caller of
record, the app, the ingress, the partition, the root and the key, under the reserved prefix `key:`; a caller's own
`external_id` that starts with it is `req.invalid.params`, field `external_id`), so one key is one session and one
message in every partition mode (a session opened this way lists with an `external_id` of `key:<hex>`); an open
under a key and no `external_id` takes the same derivation, and one with an `external_id` keeps it. An A2A send keys
its post by the client's `messageId`. **On an anonymous open the key is a bearer secret for ten minutes** (a repeat is answered
with the session and the first caller's session token only within `usecase.AnonymousKeyWindow` of its creation, then
`conflict.idempotency_key` with the detail code `expired`; a key under 32 characters is refused): mint it randomly, never
reuse it. **A client's retry after a timeout races the first attempt still in flight, which is the ordinary case:**
one stored message is exact, but the `repeated` mark and the different-body refusal are not exact in that race until the
store's insert reports whether it stored (K-63). **Without a key a retried post that applied is a second message;
that is the one case left.** `@arbor/client` and the CLI send a key on every such write (one per call or invocation, repeated by the
client when the outcome is unknown, `docs/console-handoff/2026-11-16-keyed-posts-and-opens.md`).

### 2.3 Claims, leases and the wake policy

A **claim** (`domain.Claim`) carries the actor row, the due batch and `Resume`: the
unfinished turn, when the actor's newest step is not final. **A turn is every step
since the actor's last final step**, across however many epochs it took (a resumed
turn that crashed or was cut again, a claim that ended with no commit), so `Resume`
is all of them, oldest first, the first carrying the batch the turn began with; a
behavior is handed the same turn (`Activation.Resume`, read through `Activation.Unfinished`;
the turn `domain.UnfinishedTurn` reads from its own ledger, which a caller other than the
runtime falls back to). A crash
therefore loses at most the step in flight, however often it happens: a recorded call
is answered from the ledger on every later claim, never run again. `ClaimAgent` bumps
the epoch, takes the lease for `LeaseTTL` (default 30 s) and, when it resumes a turn,
adds one to `FailedTurns` (not for a parked actor: its open turn is a cap's stop,
§2.7); a claim that stole an expired lease emits an evict notice to its holder. A
parked actor is claimed only when a terminate or an unpark is due (`domain.ParkHolds`),
never because its turn is unfinished: `ClaimAgent` refuses it otherwise. `ClaimDue`
returns actors with due messages or an unfinished turn whose lease is free or expired,
unfinished turns first, then oldest due message first (by its seq), then by id
(`domain.ClaimDueOrder`, one total order, so a limit cuts the same way in every
store), passing over parked actors the same way; in Postgres it is one `SKIP LOCKED`
query.

Work reaches a node two ways: a work notice (Postgres `LISTEN/NOTIFY` on
`agent_work`; in-process channels on the memory and SQLite stores) and the poll every
`PollInterval` (1 s). A lost notice costs one poll; the memory store's
`DropWorkNotices` proves it. Both paths serialize on the node's claim lock. A notice
whose node hint is another node waits a little longer per resident before claiming.

The **wake policy** (`runtime.WakePolicy`: `Linger` and `ShouldClaim`) reads the
inbox and the row, never the actor's state:

- **Linger**: zero when the batch answers a held call (an answer or its timeout
  wake); `debounceInitial` while the actor has run at most `debounceAfterTurns` turns
  and the batch holds someone waiting for a reply (a `user_msg` or the boot); else
  `debounce`. Events alone never take the fast path.
- **ShouldClaim**: something is due, the actor is not held by a park, and the
  predicates pass: a boot, terminate, wake, a client event the config names as
  `immediate`, a held call's message, or a report or event from a child a pending
  join waits on (§3.1) passes alone; otherwise `on` must match the
  batch and `batch {count, within}` must be reached (count, or the oldest message is
  `within` old). A count needs a window: the build refuses a batch with a count and no
  `within` (`agents.<name>.modules.wake.batch.within`, `required`), which would hold
  messages that never fill it.
- **Mid-turn merge**: with `mergeMidTurn`, the behavior may drain newly due messages
  the policy admits before a later step; the runtime drains before every step after
  the first. With `onNewMessage: redirect | interrupt` a notice also signals the
  oldest unconsumed due message the policy would admit to the running turn. Neither
  ever takes a terminate, nor anything that arrived after it: a terminate is the
  actor's last message, so the running turn ends as it would have, the terminate
  stays due, and the claim it brings (which finds the actor `closing`) hands the
  behavior the terminate with what followed it, runs its terminate handling once
  and closes the actor. A running turn that took it would consume it with a step
  that does not close (the loop lets a terminate go), leaving the actor `closing`
  with nothing due, which nothing claims again.
- **Retry hold**: while a retry wake is pending and not due, nothing but a boot, a
  terminate or a due retry wake claims the actor.

The config is the definition's `wake` host module: `debounce`, `debounceInitial`,
`debounceAfterTurns`, `mergeMidTurn`, `maxSteps`, `on`, `batch {count, within}`,
`onNewMessage` (`steer`, `redirect`, `interrupt`), `maxRedirects` (3), `immediate`.
The default is a 300 ms debounce after the first turn, merge mid-turn, 25 steps.

**Residency.** A node keeps one resident per held lease, in one of three states the
reflection reports: `turn` (running), `held` (claimed, the policy declined, never
ran) and `idle` (between turns in the idle window); an actor with no lease is
unhosted. Beside the state each resident has its `phase` on the wake path, the states of
`docs/wake-path.md` §3.1 in words: `waiting_for_previous_host` (W), `in_turn` (T),
`asking` (A), `idle_hold` (I), `held_by_policy` (Hd), `leaving` (O, and a turn that did
not end final on its way out), and `lost` (Lo) over any of them; `until` is the end of a
hold by the node's clock. The reflection also lists `lingering` (G: a notice lingers
toward a claim, no resident yet) and `releasing` (X: out of the table, the release not
yet returned). After a final turn the resident waits `idleHibernate` scaled by load
(5 min × (1 − residents/maxResidents)), cut to the next timer in its inbox and to the
batch deadline, then hibernates: unregisters, then releases. A parked resident
hibernates at once. A resident whose asking fails on a store call (its row's reload, the
inbox's peek, the re-claim) asks again at the next poll tick (`PollInterval`), not at the
next notice or the hold's end: the poll does not claim a leased actor, so the message
waits one tick. The lease is renewed every `LeaseTTL/3` for a held or idle
resident always, and for a running turn only while it has shown activity (a delta,
a commit, a checkpoint, a model call in flight, the behavior's `Activity`) within `stallTimeout` (2 min);
after a watchdog abort it is never renewed, so it expires by TTL and another node
reclaims through the unfinished-turn rule. A resident re-hosted on the node whose
previous turn there has not left the behavior (a call that ignores its context) waits
for it unrenewed: a call stuck past the TTL lets the lease expire and the actor go to
another node, and once the wait ends the resident renews once and gives the actor up
if the lease is no longer its own. A node gives up a resident it can no longer prove it
holds: each resident keeps the `now` the node handed the last store call that gave or
kept its lease (the claim, a re-claim, a renewal that kept it), from which the store
wrote the lease's end, and after every renewal tick, whether the renewal failed, hung
or was not made (a stalled turn, a waiting re-host), a resident whose lease would end
by the node's own clock in less than a renewal interval plus `LeaseTTL/6` (15 s at the
defaults), so that it cannot wait for the next tick, is lost as a renewal that did not
keep it is: its turn is cancelled, nothing is released, and `lease_lost` says `cause:
lapsed`. The renewal call runs under a deadline of `LeaseTTL/12` (2.5 s) on the node's
timers, so one that hangs is a failed renewal, and the cancel lands at least
`LeaseTTL/12` before the lease's end, usually a renewal interval (10 s) before: for a
lease proven on a tick that is the second failed renewal in a row, at 20 s; one claimed
in the second half of an interval can survive three. A claimer judges the lease's end by its own clock, so
two nodes never run a turn of one actor at once while every node's clock stays within
`LeaseTTL/24` of the store's at every moment (1.25 s at the defaults; a clock step counts
in full), and on the node holding the lease, the error of its offset reading, any change
in its offset since that reading, and the lateness of its renewal tick and of its cancel
together stay under `LeaseTTL/24`. The holder widens its give-up margin by its own
measured offset from the store, up to that cap, and the margin's `LeaseTTL/12` is one
budget that clock disagreement and lateness share: the specification
(`specs/claim-commit-wake/`, ST-19) finds no overlap while P + E + J + Lt + Lc <
`LeaseTTL/12` with P ≤ the cap (P the bound on every node's distance from the store's
clock, E the holder's measurement error, J the change in its offset since its last
reading, Lt and Lc its tick's and its cancel's lateness), and its README gives TLC's
exact rule, c − h ≥ T/12 + min(max(|h| − E, 0), cap) − Lt − Lc. The two halves trade: a
fleet on NTP, its clocks tens of milliseconds apart, leaves nearly the whole 2.5 s for
lateness. Keep the clocks synchronised; a deployment whose nodes can stall for longer
than a second or two raises `LeaseTTL`. Past the budget the epoch fence
still refuses the stale holder's commit, so the cost is a turn's work done twice, never
a ledger written twice; a behavior that does not honour its context can
still overlap the next holder's turn until it returns, which a recorded call's
idempotency key is for; one the store applied whose reply was lost gives up a lease the
store kept, the safe side.
A release is a latency optimisation,
never a correctness step: hibernation, shutdown, a crash and a cap's stop release; a
lost lease, a stale commit and a watchdog abort release nothing.

### 2.4 The turn and the step

The seam is `domain.Behavior.Receive(ctx, Activation) (Turn, error)` and
`Turn.Step(ctx, more []Message) (Step, error)`, called until a step says `Done`. The
**activation** carries the session, the actor row, the derived identity, the batch,
the delta sink (nil for an unexposed child), the meter view, the ledger reader, the
step number, an `Activity` callback for the watchdog, `Drain` (mid-turn messages, with
`mergeMidTurn`), `Interrupts` (the redirect or interrupt signal) and `Checkpoint`.

One **turn** is one epoch. The runtime opens the `arbor.turn` span, arms the
watchdog, reads the session, builds the activation and calls `Receive`; a boot turn
sees only the boot. Then it loops: past `wake.maxSteps` it commits an empty final
step carrying `cap_reached {counter: steps, scope: actor, action: stop, turn: true}`;
otherwise it drains the merge, runs `Step` under an `arbor.turn.step` span, commits
what the step returned, and ends when `Done`, when a cap stopped the actor (the
crossing commit is the cut: nothing more is written, §2.7), or when the node is
shutting down (the committed step stands; no further step runs). A turn that ends
without its final step is resumed by the next claim, so one turn may take several
epochs. Step numbers restart at 1 every epoch; a behavior is handed its unfinished turn,
every epoch of it, by the claim (`Activation.Resume`, the turn `domain.UnfinishedTurn` reads
from its own ledger).

**What a step commits** (`domain.Step`, in `domain.StepCommit{AgentID, Epoch, Step,
Node, Out}`):

| Field | Slot | What |
|---|---|---|
| `Consumed` | messages consumed | inbox seqs marked processed with this commit |
| `Recorded` | the recorded entry | the behavior's own bytes (the loop's items, an actor's `ctx.call` results); opaque, read back byte for byte in every store (Postgres keeps them as text, not jsonb) |
| `Notes` | the recorded entry | typed records beside it (`{Type, Body}`, `loop.<kind>`); stored on the step row, never matched or delivered |
| `Send` | messages sent | everything sent, in order: to an actor, to the outbox, to no one, a spawn, a terminate; a send to a child the step spawns comes after its spawn |
| `Subscribe` | messages sent | bindings this step makes, each targeting the actor itself |
| `Withdraw` | messages withdrawn | ids of pending messages the actor sent itself, taken back with this commit (§2.2 "Withdrawal"): another actor's message, or one to another actor, refuses the commit (`conflict.not_withdrawable`); one consumed or withdrawn already, or an id the session does not know, is nothing |
| `State` | new state | the actor's state, opaque and read back byte for byte; nil or empty keeps it |
| `Projection` | new state | what the actor shows; nil keeps it |
| `Status` | new state | a lifecycle transition; empty keeps it |
| `Labels` | new state | session label upserts |
| `Meter` | new state | counters added; the kernel adds `steps: 1` itself |
| `Done` | | ends the turn |

**Checkpoints.** A behavior may commit before the turn ends through
`Activation.Checkpoint(step, opts)`. A checkpoint commits when `opts.Call` is set (a
recorded call), when it carries `State` or `Projection`, or when the node's commit
policy says so (`every-event`, the default: any label, binding or send not to no one;
`every-model-call`; `on-effect`); a declined checkpoint's entries, meter, facts and
notes ride ahead of the next commit. A checkpoint's `Status` and `Done` are ignored;
a checkpoint after the turn is final, after a watchdog abort, or after a cap stop is
refused (`conflict.turn_final`); the script host does not hand that refusal to the
handler, which ends where it awaits with nothing to catch (§2.7).

**What the commit checks**, in every store, in this order: the commit's shape, before
the store reads anything (`domain.CheckCommitShape`: every send; every send to a child
the commit spawns after that spawn, since an actor holds a child's address once it has
spawned it (`domain.CheckSpawnOrder`); every binding a spawn or a subscription makes;
`req.invalid`), so a malformed commit is refused the same way whatever else is wrong
with it; the actor exists and is not closed; the
epoch fence (`conflict.stale_epoch`); the turn is not final and the step number is
the previous plus one (`conflict.turn_final`, `conflict.step_order`); the status
transition is valid; every spawn fits the tree depth (`conflict.tree_depth`,
`domain.MaxTreeDepth` 8 with the root at 1) and takes a free id; every binding is
well formed; every `To` is an address the actor holds (`conflict.not_addressable`,
whole step refused); every message it consumes is in its own inbox, due and not yet
consumed (`conflict.not_consumable`, whole step refused, not retryable, naming the first
such message in the order the step names them, on every store: a step consumes what a
claim or a drain handed it); then the meter and its caps. A park, a
start (initializing → running) or an unpark (parked → running) landing on an actor a
terminate already moved to `closing` leaves it closing (`domain.TerminateOvertakes`):
the commit stands with the rest of what it carries, and the terminate is still due.
A step that moves its actor to `closing` has the kernel write one `terminate` to it, due
at once, for its final turn, unless the step sends itself one (an actor ending itself,
reason `resolved`, `domain.TerminatesItself`): then that one is the only one.
A spawn by a `closing` actor is born `closing`, its terminate due after its boot: the
terminate reaches what a turn it overtook spawns.
**An actor's own close ends its subtree** (K-5, 2026-11-16, the owner's decision of 2026-11-13).
A commit that moves its actor to `closing`, by any road (the kernel's terminate for a closing
status; a terminate the step sent itself, `domain.TerminatesItself`; a terminate another actor
sent that the step consumed and for which the host commits `closing`), ends the actor's live
descendants in the same commit, by the walk a terminate takes, after the actor's own transition:
parents first, level by level, oldest first, each live descendant moving to `closing` with the
kernel's terminate from itself to itself (reason `terminated`, no new reason), one ledger position
and one work notice each. Each then closes in a turn of its own (a last turn, never a kill: no epoch
bump), so a child's last turn runs while its parent is `closing` or already `closed`. A child spawned
in the closing commit is born live and ends in it, its terminate after its boot; a child the step also
sent a terminate, or that `end_session` terminated, gets no second one (the walk skips what is not
live). The write ends at the last of those rows. An actor with no child writes what it always wrote.
The same rule holds on every store, and the stress model.
**What a child's last turn finds.** A send to a parent that is `closing` or `closed` is not stored
for it and is bounced to the child (the rule of the commit, above), the same on every store; the
binder still delivers a child's close (`child_event`) to a parent that is `closing` (its close drains
it), and skips a parent that is `closed`. The child's close does not wait on its parent: whatever the
parent held on it (a call awaiting its answer) is the parent's own state and goes with the parent.
(An import validates the shape of a session only, so it can still present a live actor under a closing
or closed one; the walks through such an actor, below, stay for it.) The spawn, actor message,
outbox, fact and label effects are applied, `Done` bumps `TurnCount`, resets
`FailedTurns`, stamps `LastTurnAt` and `StateRelease`, and the binder runs over what
the commit wrote.

**A close takes a position** (`domain.Agent.ClosedPos`, 0 while the actor lives). The
write that closes an actor records where on the session ledger it closed: a child's
close is its `child_event` row (by its own closing step or a kill alike); a root
closed by its own step closes at that step's row; a root killed writes no row of its
own and takes the next position for itself, one no row holds (positions are an order,
so a position without a row is fine). Nothing written in a closed actor's name later
(a fact a module appends, a message posted to it) moves it; a fork reads a close by
it alone (§2.12). Postgres locks the session row before the actor row (`FOR NO KEY
UPDATE`), so the commits of one session serialize; a deadlock or serialization
failure is retried inside the store up to five times with jittered backoff
(`conflict.store_retry` when it surfaces).

**The per-session commit ceiling, measured** (2026-10-05, `TestCommitCeiling` in
`store/postgres/commit_ceiling_test.go`, run with `ARBOR_COMMIT_CEILING=1`; not run by
default). `CommitStep` against embedded Postgres 17.5 on the same machine, Apple M5
Pro (18 cores, 64 GB), go1.27.1, one connection per committing actor; each step a ~2 kB
recorded entry, one outbox send and one message to a sibling, in turns of four steps
(the first consumes what the claim handed it, then a re-claim), 20 s per case:

| Case | Commits/s | p50 commit | p99 commit |
|---|---|---|---|
| 1 session, 1 actor | 1,196 | 0.60 ms | 0.78 ms |
| 1 session, 4 actors | 1,437 | 2.36 ms | 5.01 ms |
| 1 session, 16 actors | 1,324 | 11.56 ms | 18.55 ms |
| 16 sessions, 1 actor each | 10,414 | 1.18 ms | 1.58 ms |

A session tops out at roughly 1,300 to 1,500 commits a second however many of its
actors commit, while separate sessions scale; so a session with many busy actors shares
that ceiling among them, and each extra actor adds queueing on the session row to every
commit's latency (16 actors: about 12 ms each, some 80 commits a second per actor),
which matters only once a session's actors together commit far faster than model calls
let them. This is an accepted cost, not a defect (owner, 2026-11-04): the lock on the
session row is what makes the session's meter sums exact in the commit's transaction;
it changes only when a session's actors need more than the ceiling.

**A whole node under load, measured** (2026-11-09, `make load`: `tests/load`, build
tag `load`; each run is `arbor soak --load`, docs/soak.md "Load"; every run and its
method in `docs/load/2026-11-09.md` and `.json`, and after the fix to the actor's
ledger read below, the same matrix again in `docs/load/2026-11-09b.md` and `.json`,
each run alone with `ps` sampled every second to prove nothing else ran). On the owner's M5 Pro, 64 GB, with
nothing else running but the desktop and the owner's idle play node. The nodes run in
the test's process, each behind an httptest listener the driver reaches over loopback
HTTP, on the wall clock. The app is one agent answering in one model call, its wake
policy lingering on nothing (the `chat` preset's 300 ms debounce after the first turn is
a policy's wait, left out). The model is the scripted provider, so nothing calls a
network: it answers at once, or after a fixed 200 ms so the node's cost shows apart
from the model's. N sessions are opened at once (64 connecting at a time), each driven
through 20 turns, a turn posted only after the last one's reply arrives on the driver's
SSE tail of the root; N/5 more tails follow the first sessions. Turn latency is the
driver's clock, post to reply frame. Turns, steps and commits per second and the
step's and commit's latency are the node's own metrics (`arbor.runtime.turns`,
`arbor.meter.steps`, `arbor.runtime.step.duration_seconds`,
`arbor.runtime.commit.duration_seconds`), read before and after the drive; their
quantiles are interpolated in buckets. A step here is one commit: an answer takes two,
the model's response and the final reply. Delivery lag is a follower's receive minus
the row's commit start. Each configuration ran twice; the tables give the mean of the
two, before the fix and after it (no pair differs by more than 17% before or 15%
after). The three configurations:

- **SQLite**: modernc SQLite (WAL, synchronous NORMAL, one connection) on a temp file,
  the memory ephemeral and artifact stores (the local profile's kernel).
- **Postgres**: embedded Postgres 17.5 at its default configuration (fsync on) on the
  same machine, the node's pool at pgx's default (18 connections); **miniredis**, not
  Redis, as the ephemeral store, in the same process; the memory artifact store.
- **Two nodes**: two such nodes on one embedded Postgres database and one miniredis,
  one shared memory artifact store; sessions opened alternately through each node,
  either node claiming any turn.

| SQLite, before → after | turns/s | steps/s | turn p50 / p99 | commit p50 / p99 | lag p50 |
|---|---|---|---|---|---|
| 10 sessions, model at once | 155 → 350 | 309 → 698 | 60 / 120 → 28 / 41 ms | 4.3 / 23 → 2.3 / 5.8 ms | 7 → 4 ms |
| 50 sessions, model at once | 35 → 342 | 71 → 684 | 1.3 / 3.0 s → 142 / 196 ms | 27 / 97 → 3.5 / 8.7 ms | 52 → 6 ms |
| 200 sessions, model at once | 7 → 298 | 14 → 596 | 26 / 62 s → 647 / 964 ms | 139 / 489 → 3.6 / 16 ms | 262 → 6 ms |
| 10 sessions, model 200 ms | 44 → 45 | 88 → 90 | 222 / 243 → 222 / 231 ms | 2.3 / 10 → 2.5 / 9.6 ms | 3 → 4 ms |
| 50 sessions, model 200 ms | 36 → 215 | 72 → 430 | 1.2 / 2.9 s → 218 / 270 ms | 29 / 98 → 1.5 / 9.4 ms | 55 → 3 ms |
| 200 sessions, model 200 ms | 7 → 294 | 14 → 586 | 26 / 61 s → 618 / 992 ms | 156 / 489 → 6.9 / 45 ms | 304 → 11 ms |

| Postgres, miniredis, before → after | turns/s | steps/s | turn p50 / p99 | commit p50 / p99 | lag p50 |
|---|---|---|---|---|---|
| 10 sessions, model at once | 558 → 549 | 1,116 → 1,098 | 17 / 30 → 17 / 30 ms | 1.6 / 7.7 → 1.9 / 9.1 ms | 2 → 3 ms |
| 50 sessions, model at once | 740 → 731 | 1,480 → 1,462 | 60 / 109 → 64 / 99 ms | 1.6 / 4.9 → 2.0 / 8.6 ms | 6 → 6 ms |
| 200 sessions, model at once | 176 → 181 | 353 → 362 | 1.1 / 1.6 → 1.1 / 1.6 s | 4.4 / 26 → 6.9 / 25 ms | 59 → 76 ms |
| 10 sessions, model 200 ms | 44 → 45 | 88 → 90 | 227 / 240 → 222 / 234 ms | 3.5 / 19 → 2.0 / 16 ms | 4 → 3 ms |
| 50 sessions, model 200 ms | 202 → 206 | 403 → 412 | 239 / 276 → 235 / 269 ms | 1.5 / 6.2 → 1.7 / 9.0 ms | 4 → 4 ms |
| 200 sessions, model 200 ms | 125 → 135 | 249 → 270 | 1.3 / 2.5 → 1.3 / 2.1 s | 3.5 / 27 → 3.8 / 30 ms | 64 → 80 ms |

| Two nodes, one Postgres, miniredis, before → after | turns/s | steps/s | turn p50 / p99 | commit p50 / p99 | lag p50 |
|---|---|---|---|---|---|
| 10 sessions, model at once | 586 → 578 | 1,173 → 1,156 | 16 / 31 → 16 / 29 ms | 1.6 / 7.6 → 1.9 / 9.1 ms | 2 → 3 ms |
| 50 sessions, model at once | 573 → 703 | 1,147 → 1,406 | 72 / 147 → 51 / 134 ms | 1.6 / 4.8 → 1.7 / 8.8 ms | 6 → 5 ms |
| 200 sessions, model at once | 170 → 210 | 341 → 420 | 0.9 / 1.9 → 0.9 / 1.8 s | 1.7 / 8.4 → 1.8 / 9.3 ms | 104 → 78 ms |
| 10 sessions, model 200 ms | 44 → 45 | 88 → 90 | 227 / 242 → 221 / 230 ms | 3.6 / 18 → 2.0 / 11 ms | 4 → 3 ms |
| 50 sessions, model 200 ms | 208 → 206 | 417 → 412 | 232 / 267 → 233 / 272 ms | 1.5 / 8.0 → 1.7 / 11 ms | 3 → 4 ms |
| 200 sessions, model 200 ms | 236 → 170 | 472 → 339 | 370 ms / 1.2 s → 948 ms / 2.2 s | 2.1 / 18 → 1.7 / 8.4 ms | 21 → 79 ms |

Sessions were opened at 850 to 1,050 a second on SQLite at every load, and at 1,000 to
1,700 on Postgres at 50 and 200 at once (about 290 at 10, a burst too short to measure
a rate by); after the fix, the same (860 to 1,090 on SQLite, 940 to 1,690 on Postgres,
about 300 at 10).

What the numbers said about the ceiling above, before the fix. A whole node reached at
most about 1,500 commits a second (Postgres, 50 sessions), a seventh of the commit
procedure's 10,400 for 16 sessions, and the commit was not what stopped it: at 200
sessions the commit's median stayed at 2 to 4 ms on Postgres while throughput fell by
three quarters. What fell was the read of an actor's own ledger (`ActorLedger`, which
the loop runs at least twice a turn to rebuild the history and find an unfinished
turn): its cost grew with every row in the database, not the actor's own. On SQLite
the query plan materialized the `turn_step_read` and `outbox_read` views, so each read
scanned every step and outbox row of every session (79% of the node's CPU at 50
sessions, under a profile); on Postgres the join to the processed messages could not
use the partial `message_processed_pos_idx` (the join did not say `processed_pos > 0`)
and scanned the whole `message` table once per row of the actor's ledger (3.2 of 3.5 ms
of one read at 50 sessions, `EXPLAIN ANALYZE`), and it was the active query in 82% of
samples of `pg_stat_activity` at 200 sessions, with the Postgres server at about ten
cores and the node at two and a half.

After the fix (§2.5 "its own ledger": both stores now read it by seeks on the actor's
own rows), SQLite went from 155, 35 and 7 turns a second at 10, 50 and 200 sessions at
once to 350, 342 and 298, its commit's p99 from 489 ms to 16 ms at 200, and with a
200 ms model it now keeps up at 50 sessions (215 turns a second of an ideal 220) and
serves 294 at 200: a single-file node is no longer the configuration that falls first.
Postgres did not move (549, 731 and 181 against 558, 740 and 176), and for a reason the
fix uncovers rather than causes: at 200 sessions the Postgres server now runs at half a
core to three (it was about ten) and the node at one to four of eighteen, so neither is
busy, and a mutex profile of the node's process puts 60% of the contended wait in the
test harness's `integtest.ClockBridge`, which advances miniredis's clock
(`FastForward`) under one lock on every stream call, and 37% in miniredis's own
dispatch and blocking `XREAD`. So the Postgres configurations' ceiling at 200 sessions
is now the harness's stand-in for Redis, not Arbor; the per-session commit ceiling is
still not reached, and what Postgres with real Redis reaches is not measured. Two
nodes on one database match one at 50 sessions at once (703 turns a second against
731) and gain a little at 200 (210 against 181), and do not raise the ceiling with a 200 ms model at 200
sessions: the near twofold gain measured before the fix (236 against 125) did not
reproduce in the guarded rerun (170 against 135), with the shared miniredis the
likely limit of both, not profiled further.

What was not real. miniredis is a Go server in the test's process, not Redis, reached
through the harness's `integtest.ClockBridge` (which moves its clock on every call): its
blocking `XREAD` re-checks every blocked reader on each write, and the loop streams a
reply's words to the live stream inside the model call, which is why the scripted
model's call, instant on SQLite's memory stream at every load, averages 30 ms at 50
sessions and 0.5 s at 200 on the Postgres configurations; Redis under the same
followers is not measured. The Postgres is embedded on the same machine, not a managed
one with replicas, so a commit's network and replication are not in it. The nodes,
the driver and the database share one machine. And the bodies are small: twenty short
turns, a one-line answer.

These are the figures of that day's configurations. Since 2026-11-17 the load test has no configuration on
miniredis: K-68 showed it bounded the Postgres figures (one node, 200 sessions: 33 turns a second on miniredis,
1,086 on a real Valkey), so `postgres` and `two-nodes` were removed and `postgres-valkey` (one node) and
`two-nodes-valkey` (two nodes) run on a real Valkey server the test starts on loopback.

**The load test's targets** (the coordinator's ruling, 2026-11-15; the stability milestone's criterion 7 is
judged against them on the `two-nodes-valkey` configuration at 200 sessions of 20 turns, both models, two runs
each; until 2026-11-17 it was `two-nodes`, on miniredis, removed after K-68). The run is on the embedded Postgres,
both nodes on one database, with one real Valkey server the test starts as the stream store. The
report's head names the machine (`LOAD_MACHINE`), and a figure is read against that machine type and no other.

- **(a) No timeout and no error.** The driver's counts are zero. Asserted by `TestLoad`: a run that has one fails.
- **(b) Every session finished.** Every session the run opened is on the node, every turn was posted,
  consumed and answered, and no session has work left (a message not consumed, a turn not ended), read from each
  session's ledger at the end of the run. Asserted by `TestLoad`, which names the session. It does not see a
  lease a node still holds or the pump's delivery to a stream.
- **(c) The two runs agree.** The turns a second of a row's two runs are within 20% of the larger; the report
  marks a pair that is not. Latency is not in (c): the report prints both runs' p99 and marks a pair more than
  20% of the larger apart, as information. Read from the report, never asserted: a test does not fail on a
  wall-clock figure.
- **(d) Ceilings on the turn's p99 and the follower lag's p99** (set by the coordinator, 2026-12-13, under the
  owner's delegation of 2026-12-12): on an m8g.2xlarge, `two-nodes-valkey`, 200 sessions of 20 turns, read per
  drive and for both models, the driver's turn p99 at most 1,300 ms and the follower lag's p99 at most 400 ms. d is
  a regression line read from that machine class, not a promise to users about latency; a run on another instance
  type is refused by the workflow's machine check, never compared. Read from the report, never asserted. Set from
  three runs on `main` (6ae2e97e) on 2026-12-13, load runs 49077200356, 49081651445 and 49082500890, two drives a
  model each: the turn p99 with the model at once 944, 916, 901, 1,112, 951 and 839 ms, with the model at 200 ms
  900, 848, 864, 875, 874 and 964 ms; the follower lag p99 at once 185, 198, 146, 272, 189 and 163 ms, at 200 ms
  150, 144, 158, 155, 124 and 161 ms. The ceilings sit about 17% and 47% above the worst drive seen.

A failed run is still written to the day's report, with its problems listed. On the Postgres configurations
each run also records the outbox's row count and the pages of its two partial indexes at its start and its
end, with the server's autovacuum settings as it reports them (none is changed).

**Turn exits** (`domain.TurnEnd*`, stamped on the span as `turn.exit` and on the
`arbor.runtime.turns` metric):

| Exit | When | Written | Lease |
|---|---|---|---|
| `final` | a step with `Done` (a cap stop whose crossing step was final too); a forced final (`maxSteps`); the unpark turn; a park (`Parked` flag) | the final step | kept; the resident idles, or hibernates at once when parked |
| `stopped` | a commit before the final one crossed a cap's stop (§2.7) | nothing more: the crossing commit is the cut, the turn stays unfinished | released; nothing claims the actor until its unpark |
| `crash` | the behavior failed (an error, or a panic in `Receive`, `Step` or a tool's goroutine, logged with its stack), a store read failed, or the store refused or failed a step's commit (not the fence, not a lost lease) | a non-final marker step with `turn_crashed {reason: crash, error, policy, provider_error}`, so the resume counts toward `max_retries` (a commit refused for good, a conflict or an invalid commit that is not retryable, parks at once instead: `commit_refused`; when the store fails the marker too, nothing is written) | released early, so the retry resumes at the next poll; when the marker failed, kept instead: nothing counts that crash, so the node waits `domain.OpenTurnBackoff` of such crashes in a row (at once, then 5 s doubling to 60 s; the actor's next final turn clears the count) with the lease held, a warning naming the actor, and the poll cannot claim it meanwhile |
| `lease_lost` | the lease is stolen, not renewed, or no longer proven by the node's clock (given up at the margin) | nothing; the resuming turn records `turn_crashed {reason: lease_lost, recorded: resume}` | not touched |
| `watchdog` | no activity within `stallTimeout`, or past `maxTurnDuration` (15 min), under `onCrash: retry` | a marker `turn_crashed {reason: watchdog, watchdog: stalled | max_turn_duration}` | renewal stops; expires by TTL |
| `shutdown` | the node stopped between steps | a marker `turn_crashed {reason: shutdown}` when a step had committed | released |
| `stale` | the commit hit the epoch fence | nothing | not touched |

The activity record the watchdog samples is stamped by deltas, commits, checkpoints
and the behavior's `Activity`; the stall abort is bound to the sampled generation and
declines if progress landed meanwhile, while the turn budget is unconditional.

**A model call in flight is activity.** A provider that answers a non-streamed request says
nothing until its whole answer is ready (a non-exposed child's call, a typed reply, a
compaction, a mock tool's generation, `ctx.llm.text`), which can outlast `stallTimeout`, so
the loop marks the turn at the call's start and its end and every `domain.ModelCallHeartbeat`
(10 s, the interval of a tool retry's backoff, and the renewal's `LeaseTTL/3` at the defaults)
between, on the node's timers (`loop.Config.CallTimers`; a test's `WithRuntimeTimers`). The
watchdog and the lease renewal both see it, so such a turn is neither aborted `stalled` nor
reclaimed by another node, and the model is called once. The watch is in one place, the loop's
single door to the gateway (`loop/callwatch.go`), so no provider and no caller does it. What
bounds a call that never answers is its own deadline, `model.strategy.call_timeout` (§5.3), and the
turn's `maxTurnDuration` behind it.

### 2.5 The ledger

The **session ledger** is one order over everything that happened: every message's
arrival (`message`) and consumption (`processed`), every outbox row (`outbox`), every
fact (`event`) and every step (`step`), each at a position allocated inside the commit
that made it true, so ledger order is commit order. Every write that allocates a
position for a session takes the session's row first (on Postgres, `insert_message`,
`terminate_subtree`, `sweep` and `fork_session` included), so a session's positions
commit in the order they were allocated and a reader following by position never
passes a row that commits later below it (the concurrent stress test's follower,
`FollowerMissesNothing`). `Ledger.LedgerSince` pages it (one snapshot per read: a
commit is in a read whole or not at all, `TestLedgerSinceIsOneSnapshot`),
`LedgerEvents` narrows it to kinds; the steps are read through `SessionSnapshot`, by
position; a row copied by a fork keeps its origin position. It is the operator's record and the unit of
evaluation.

A read that needs more than one of these takes `Ledger.SessionSnapshot` instead: the
session row, its actors and its ledger head, and whichever of the ledger page, the
steps, some event kinds, the pending wakes, the outbox read and the bindings it asks
for, all in one snapshot (Postgres: one read-only repeatable-read transaction;
SQLite: one read transaction; memory: one lock; coordtest `SessionSnapshotIsOneRead`
lands a commit inside the read). The operator's ledger read (`GET
/v1/apps/{app}/sessions/{id}/ledger`, `usecase.ReadLedger`, its parks and pending retries
included), the outbox read, the session read, the sessions view and the tail read
through it. The ledger read has one cursor, a position: a page's steps are the steps of
its rows (a `step` row carries its step, at its own position), so a step comes with its
row, whatever its commit time. A follow sends rows alone (since 2026-11-21; it once sent
each step again as a `step` frame): a step is the `step` field of its `step` row's
`ledger` frame, carrying its `pos`, and the rule for a client is: a `ledger` frame's `id`
is the cursor; a reconnect resumes after it and repeats no row and no step. A step's commit time is the turn's clock, read before the store call, and is
not the order steps commit in.

Each actor also has **its own ledger**: an index local to the actor over the rows its
own steps wrote, in commit order and within a commit received, then recorded, then
sent. Rows nobody's step wrote (a fact appended outside a step, a close notice) take
no index. `domain.LedgerReader` is the behavior's view: `Head`, `From(index)` forward
and `Back(index)` backward, each an iterator of `ActorEntry{Index, Kind (received |
recorded | sent), Entry, Type, Epoch, Step, Pos, Seq, Body, From, To, At, Recorded}`,
paged 200 at a time over `Ledger.ActorLedger`. The loop reads its history through it
from the compactor's summary forward; an actor's `ctx.ledger` is the same reader.

`ActorLedger` is one statement on each SQL store: a seek on `actor_ledger`'s key
`(agent_id, idx)`, then one probe per entry on the row it points at, so its cost is the
actor's own entries read, never the database's other rows. Two things kept it from
that until the load test found them (§2.4, 2026-11-09). SQLite never flattens a view
that is itself a join into the right side of a `LEFT JOIN`, so a read through
`turn_step_read` and `outbox_read` built both views whole, every step and outbox row
of every session, on every read; the SQLite read joins the tables and their blobs
itself and applies the views' re-key from the agent's session. And
`message_processed_pos_idx` is partial (`processed_pos > 0`), which the join's
`processed_pos = l.pos` does not prove, so neither planner could use it for a
consumption (Postgres scanned the whole `message` table once per entry); both joins
now say `processed_pos > 0`. Pinned by `TestActorLedgerReadSeeksTheActorsOwnRows`
(SQLite's `EXPLAIN QUERY PLAN`: no scan, nothing materialized) and
`TestActorLedgerReadProbesTheActorsOwnRows` (Postgres's `EXPLAIN ANALYZE`: no
sequential scan, no table node reading more than the actor's own rows), each beside a
hundred other sessions (`coordtest.SeedConversations`), and by `BenchmarkActorLedger` on
both: a 100-entry read beside 1,000 other sessions of 20 turns takes 0.40 ms on SQLite
and 0.69 ms on Postgres, against 207 ms and 121 ms before.

A step row (`domain.TurnStep`) carries `AgentID`, `Epoch`, `Step`, `Pos`, `Entries`
(the recorded bytes), `Processed`, `Meter`, `Final`, `Notes` and `CommittedAt`.
`Steps.LoadSteps(agent, epoch)` reads one epoch's rows; the runtime's resume and the
loop's history walk both read them.

**Kernel facts** are outbox rows to no one, written by the store or the runtime;
everything else in the ledger under a named kind is a behavior's own entry or note:

| Fact | Written by | When |
|---|---|---|
| `spawn {child, definition, caps, granted}` | the store | a spawn commits |
| `instance_opened {agent_id, definition, key, previous}` | the store | an instanced root opens |
| `participant_joined`, `participant_left`, `participant_identified` | the store | a seat changes (session-wide, no actor) |
| `fork`, `forked` | the store | a fork is made: `fork` in the origin, `forked` first in the fork |
| `cap_reached {counter, scope, actor, at, spent, action, turn}` | the commit | a threshold is reached |
| `park {reason, error, step, retry_*}` | the runtime's final step, or the commit on a `stop` cap | an actor parks |
| `unpark {by, reason}` | the unpark turn | an actor returns to service |
| `turn_crashed {epoch, step, reason, error, recorded, policy, watchdog, provider_error}` | the runtime (a marker step), or the resuming commit | a turn ended without its final step |
| `child_event {child, template, event, status, exit_reason, spent_micros, error}` | the store (`closed`), the runtime (the rest) | a child's transition, delivered to the parent as a message |
| `module_failed {module, call, error, from, at}` | the root's module host, outside any step | a lifecycle call failed |

A behavior's emitted kinds (`status`, `heard`, the loop's `budget_denied`,
`guardrail_*`, `supervisor.*`, `memory_extracted`, `artifact_written`) are its own: the
kernel matches and delivers them like any outbox row and defines none of them.

### 2.6 Sending, addresses and bindings

A send (`domain.Send`) names `To`, a `Type` (the message kind, outbox kind or fact
kind), a `Body`, `At` (a later time to oneself makes a timer), `For` (the audience of
an outbox row), `Spawn` (a `ChildSpec`: the child's row, the types its parent wants
reported, extra bindings), `Grant` (addresses handed to the recipient), `Trace`,
an optional sender-chosen `ID` (else `<agent>:<epoch>:<step>:<i>`, `i` the send's place
among the sends as the step wrote them, before an `@end-session` expands; every store
numbers so), and `Speaker`, which
the runtime sets to the turn's speaker on every send to an actor or an outbox, whatever
the behavior wrote (a fact, to no one, carries none).

| Address | Form | Meaning |
|---|---|---|
| an actor | its id | the actor's inbox |
| the outbox | `@outside` | the sender's own outbox: an emit |
| no one | `@none` | a fact: matched by bindings, never shown on a stream |
| the session | `@session` | held, never sent to: every actor of the session is addressable; only a definition grants it (Supervisor) |
| the session's end | `@end-session` | held: every actor of the session may be sent a terminate, and nothing else; a terminate sent to it is the end, expanded by the commit into one per live root and own child; the session's open grants it to a root declared `ends_session` |
| another outbox | `@outside:<id>` | a root's outbox written by a holder of `@session` (Supervisor's reply) |
| a peers group | `@peers:<group>` | every sibling in the group; a broadcast is one insert per sibling |
| a root definition | `@root:<definition>` | held, never sent to: every root row of that definition (the singleton's, each instance's); a bundle's peer edge grants it (§2.1), nobody hands it on |

An actor **holds** its own address, its parent's and its children's, whatever is in
`Granted` (an actor id, `@session`, a peers group its parent put it in, a root definition the
bundle's `peers` edge grants), and the
children it spawns in the same commit. A terminate is a send of type `terminate` to a
child, or from a holder of `@session` or `@end-session` to any actor of its session
(`domain.MayTerminate`); the store moves the target's
subtree to `closing` and inserts one `terminate` message per actor. A target already
`closing` or `closed` stays as it is and the terminate to it is not stored, but its live
descendants close all the same (2026-11-13: SQLite and Postgres had left them open; since an
actor's own close ends its subtree, such descendants exist only in an imported session). A grant may hand
on an actor the sender holds, `@session` when held, or a peers group the recipient
already shares; `@end-session` and `@root:<definition>` are never handed on.

The address rule asks whether the sender holds the address, not whether the addressee
is alive: a send to an actor that is closed at the commit is legal, and is bounced
instead of stored (§2.2 "The bounce").

A **spawn** is a send with a `ChildSpec`: the store writes the child row at the
parent's path with status `initializing`, meters at zero and its `Caps`, records the
`spawn` fact, inserts the boot message and makes the **spawn binding**
(`spawn:<child>`): the child's outbox to the parent's inbox, for the types the spec
names, by default `child_report`, `child_event` and `cap_reached`, starting at the
current position. An exposed child is one its parent spawned with `expose`: the parent's
audience, the child's voice, the child's cost (the child's row carries its parent's `http`
module, so `domain.IsExposed` holds: its emits are outbox rows under its own id and its
deltas stream). Its emits reach the clients as its root's do: the stream binding of the
exposed root above it carries them to that root's stream, and the outbox read lists them under
the child's id; an unexposed child's outbox reaches only the bindings that watch it.

**Bindings** (`domain.Binding{ID, Session, Source, Types, Target, Made, Position,
StartNow}`):

| Source | Matches |
|---|---|
| one actor (`actor`), optionally with `Descendants` | that actor's outbox, or its subtree's |
| a definition (`definition`) | every root instance of that definition, as it opens |
| the forest (`forest`) | every root but the binding's own, with descendants |
| the session (`session`), optionally with `Roles` | the session's own facts: `participant_joined`, `participant_left`, `participant_identified`; with `Roles`, only the facts whose payload's `role` is one of them (`domain.FactRoleMatches`) |

| Target | Delivery |
|---|---|
| an actor | one inbox message per (binding, entry), id `bind:<binding>:<pos>`, from the source actor, of the entry's type, dated at the entry, carrying `Via` and the outbox row's `Speaker` |
| a stream (`stream:<root>`) | the durable outbox rows the pump appends to the root's stream in the ephemeral store, stream id `{pos}-0`; of the source's descendants only the exposed ones (`domain.IsExposed`) |

| Made by | Binding |
|---|---|
| spawn | `spawn:<child>`, the child's outbox to the parent, the spec's report types |
| the definition | each exposed root's stream (`domain.StreamBinding`: the root with `Descendants`, itself and its exposed descendants; the store makes it for an exposed root only, never an internal one); a `.wiretap()` source (an actor, a definition, or `*` for the forest); a session-facts binding for a root that admits roles, over those roles only |
| a behavior | `Step.Subscribe`: itself as the target, a source it holds (`domain.CheckSubscribe`); a non-actor source needs `@session` |

Bindings match on type (and a session source on its roles; a `heard` entry also on the kind of the message it heard,
when the binding names `heard:<kind>`, `domain.HeardType`: a `.wiretap()` with `inbound` kinds binds the heard entries of
those kinds alone, so two listeners of one source with different inbound kinds each hear their own; plain `heard`
hears every one, `domain.BindingTypeMatches`); a target never hears itself; a cross-session binding is
refused. The **binder** runs inside every store write that adds entries (a commit, a
kernel close, a participant joining, `AppendEvents`, an instance opening): Postgres as
one insert-select in `_deliver` over the entries past the position read at the start
of the call, memory and SQLite in Go over the positions the write allocated. Delivery
ids are unique, so a repeat is a no-op, and each delivered message carries a work
notice. A binding's `Position` is the session position delivered through; `StartNow`
makes a new binding start at the current position instead of delivering history.

**Audiences.** An outbox row's `For` is empty (everyone), `@none` (no one: a fact),
one participant (`participant:<id>`, built by `domain.ForParticipant`) or `role:<r>`. A root's stream carries every row
but facts and the SSE edge admits each row to its listener by audience
(`Caller.Admits`); the outbox read does the same. This is the floor under a whisper.
A reply with no audience reaches everyone who may read that root, not everyone in the
session: a participant reads a root, its outbox, its row and its subtree only if the
root's gate admits their role (the roles in its `participants`, or the principal role when it
names none), the rule the post path already keeps (`domain.Caller.ReadFilter`, which asks the
grants the open made for each admitted role: post and tail on that root). A customer's read of
a session carries nothing of a staff root, and a staff member's nothing of the customer's desk.
To let staff read what the customer's root says, admit staff in its gate (`.participants([...])`);
a role that no root admits reads no root. Operators, services and a role granted `ledger.read`
read every root.
The outbox read also lists what was posted to an actor from outside (a `posted`
entry: a user message or a client event) to every reader who reaches the actor, but
two kinds of post: an external call's completion is read by whoever posted it, and a
post to a relay (§3.6) by its poster alone (its speaker, or the service that posted
for it). A relay's re-emission is how everyone else reads such a post, under the
audience the message calls for, so a staff note or a whisper is not undone by the
post itself. A ledger reader reads every post. The use case decides it
(`usecase.ReadOutbox`), from the session's pinned definition (`AgentDef.Relay`); the
stores list every post alike.

**The reply to a post.** A `posted` entry carries its message's id (`OutsideEntry.MessageID`,
`message_id`, the id a post's 202 answers with), and `GET /v1/apps/{app}/sessions/{id}/messages/{mid}[?agent=<id>]`
(`messages.get`, `usecase.GetMessage`, through `Inbox.MessageByID`) answers that message with
`consumed_pos`: the ledger position of the step that consumed it (absent until a turn has).
Only its sender (the participant who spoke it, `Message.Speaker`) or an operator reads it, anyone
else is refused as every route refuses; a message of another session is `not_found.message`, and
so is one that was sent to another actor than `?agent=` names. The reply to a post is the entry
root's **first final reply past `consumed_pos`**, or the root closed: a turn already running
when the post landed ends after it, and a time or a position on the stream alone cannot tell
which post a reply answers. `arbor session follow --until reply`, `session chat` and `run` end by
that one rule (`cli/replyrule.go`), and `@arbor/client`'s `session.message(id)` is the read.

**The stream pump.** After a commit that touched a stream binding, the node reads
the backlog (`Bindings.StreamBacklog`, 500 at a time), appends each row to the root's
stream (`AppendStream` with the explicit id, `OutboxMaxLen`, `StreamTTL`), treating a
duplicate id as delivered, and marks it (`MarkDelivered`); the sweeper re-pumps rows
older than `RepumpAge`, 2 × `LeaseTTL` by default (a minute): a row its committing node
is still pumping is left to it, and one whose pump never ran (the node died after the
commit, or the commit applied and its reply was lost, so the node started no pump)
reaches its stream within about a minute, not a share of the stream's TTL. The stream
is outside the transaction: the durable rows are the record, the stream is how clients
read live.

**The outbound target.** An ingress may also push the stream of the root a session
opened through it talks to outside (`Ingress.Outbound`, written through the draft: a
webhook today, at least once, `Idempotency-Key: <session>:<ingress>:<pos>`). That is not
a binding target in the kernel: the kernel's binding ends at the root's stream, and the
outbound module (§3.4) follows the stream from a cursor of its own
(`docs/2026-10-04-design-resource.md` §5).

### 2.7 The meter and caps

A step's `Meter` is a map of named counters; the commit adds it plus `steps: 1` to
the step row, the actor's `Meter`, the `Subtree` sums of the actor and every ancestor,
and the session's `Meter`, in one transaction. Counter names are not the kernel's
business; the ones the loop, the script host and the budget policy use are:

| Counter | Added by |
|---|---|
| `steps` | the kernel, one per committed step |
| `cost_micros` | every priced model or tool call, in micro-dollars (a tool's own report, a hook's or a host module's `ctx.cost`, a resource module's method through `module.CallInfo.Cost`) |
| `model_micros`, `tool_micros` | the same, split by kind |
| `model_calls`, `tool_calls` | one per call |
| `unpriced_calls` | a call with no price |
| `tokens_in`, `tokens_out`, `tokens_cache_read`, `tokens_cache_write` | a model call's usage |
| `server_tool_<name>` (`server_tool_web_search`, `server_tool_web_fetch`) | a model call's uses of the provider's own tool (`Usage.ServerTools`; `domain.ServerToolCounter`) |

A **cap** (`domain.Cap{Counter, Scope, Thresholds [{At, Action}]}`) lives on the actor
row (`actor` and `subtree` scope: a child's from its spawn row, a root's from the
settings) or the session row (`session` scope: from the settings and the budget
policy). The settings give a cap two ways: `app.caps` app-wide (a session cap on every
session, an actor or subtree cap on every root) and `actor.<name>.caps` per
definition (actor or subtree only; a session cap there is refused at
`actor.<name>.caps[i].scope`), the actor as the operator's unit. A root takes the
app-wide caps, then its definition's; a child takes its allowance (a template's
`cap_micros`), then its definition's, at its spawn. The definition's are pinned by name
(`SessionParams.AgentCaps`, `agent_caps`), so the script host and the loop read them
from the session at spawn, never from the catalog, and a root instance opened later
takes them as the first roots did. The commit evaluates, nearest first, the actor's caps, its own subtree, each
ancestor's subtree, then the session (`domain.Crossings`): a threshold is reached when
the counter stood below `At` before the step and at or past it after.

| Action | What the commit does | Use |
|---|---|---|
| `notify` | writes one `cap_reached` fact after the step's own sends, which the spawn binding delivers to the parent; refuses nothing | a soft line: pressure to wrap up, a parent that takes over |
| `tell` | a session cap's only: `notify`, and the same body sent to the session's `EntryAgent` (the root it talks to) while it is live | the steps cap's first line: the root is told to end and continue |
| `refuse` | the same `cap_reached` fact (the parent hears every crossing, whatever its action); afterwards the meter view answers `Allows` with `conflict.cap_refused` for any further call that adds to the counter | the actor can still say it has run out |
| `stop` | the same fact, then a `park` fact with reason `cap_reached` and status `parked` for a running or initializing actor; that commit is the turn's last (the cut) | a hard cutoff |

The crossing step is always committed: its spend happened, and a model call's cost is
known only afterwards. A **stop is a cut**, as if the node had crashed right after the
crossing step: the crossing call's result is committed, the behavior is ended without
a catchable error (the script host ends the handler where it awaits; a Go behavior's
later checkpoints are refused and whatever step it returns is dropped), and nothing it
does after the crossing step commits. **The crossing commit is the cut; nothing else
is written**: the turn stays unfinished (its newest step is not final, unless the
crossing step was the turn's final one), the turn ends `stopped` (`domain.TurnEndStopped`,
never a `turn_crashed`), and the node lets go of the actor. The commit's answer does not
say whether it parked the actor, so the turn reads the actor back after any commit that
added to a counter a stop holds; when that read fails the turn is cut all the same (it
cannot tell, and does not carry on as if it had not stopped). The store holds the cut
itself: a commit on a parked actor whose epoch has already committed a step is refused
with `conflict.cap_stopped` (`domain.CheckNotCut`, on every store; every other park is a
final step, so such an actor is one a stop parked in this epoch), and a turn so refused
ends `stopped` too. A parked actor is claimed
only for a due unpark or terminate (`domain.ParkHolds`, in `ClaimAgent` and `ClaimDue`
on every store), never because its turn is unfinished, so a node that dies right after
the crossing commit leaves the same thing: a parked actor nothing claims. The unpark
that releases it is an ordinary claim that resumes the turn (§2.3): the behavior runs
with the actor back to running, over the cut turn's batch and what else is due; its
recorded calls are answered from the ledger, neither run nor counted again; and the
resumed turn's first commit carries the unpark (consumed, parked → running and the
`unpark` event) with what it records, a crash marker too, so a resumed turn that
crashes leaves a running actor whose next claim counts the failure. The unpark's own
claim counts none: a cut is the kernel's hold, not a crash. A `refuse` or `stop` keeps refusing while the counter stays
past the threshold. Raising a cap (`Sessions.SetCaps`, `PUT /v1/apps/{app}/sessions/{id}/caps`)
replaces a row's caps; the use case then unparks each actor the stop held.

A session cap's threshold may also be `tell` (a session cap only, refused on an actor or
subtree cap): `notify`, and the commit that reaches it also sends the same `cap_reached`
body to the session's entry root (`Session.EntryAgent`), while that root is live, as a
message in its inbox (its sender the committing actor; the message id the one a send of
the step's would take). It refuses nothing (`MeterView.Allows` passes it).

**The steps cap** (owner, 2026-10-11; built 2026-10-11): a session-wide cap on the
kernel's own `steps` counter, so a long-lived session (a partition's one running
session, a game, a conversation that never ends) is told to end, and continue as its
successor (§2.1), before it grows without bound. It is a policy over the meter, like the
budget: the settings give it (`app.steps: {cap, grace}`), an open may replace either
(`POST /v1/apps/{app}/sessions` body `steps`, `CreateSessionCmd.Steps`, the open's cap
and grace over the settings' where set), and the session pins it as one session cap on
`steps` (`domain.StepsConfig.Caps`): a `tell` at the cap and a `stop` at the cap plus
the grace. The default is none (no cap). An until (§2.12 "An until") is a second
session cap on `steps` beside it, one `stop` and no `tell`; the two coexist (whichever stop
is reached first holds), and `domain.StepsOf` reads the steps cap by its tell line, so it
never takes the until for it. `PUT /v1/apps/{app}/sessions/{id}/caps` replaces the session's caps
whole, an until's stop with the rest. The grace defaults to a tenth of the cap and
at least 10 steps (`domain.MinStepsGrace`): enough for a root to save what its successor
reads and end. At the cap the entry root is told, not refused: a `cap_reached` message
(`{counter: "steps", scope: "session", at, spent, action: "tell"}`; the SDK's
`isStepsCap(m)`, the loop's words "the session has reached its step limit: … end the
session now (end_session, naming a successor …)") and everything goes on. Past the grace
every actor that commits a step is held (`park`, reason `cap_reached`), so the session
stops as a whole; an operator sees the park on the session page and either raises the cap
(`PUT /v1/apps/{app}/sessions/{id}/caps`, which unparks each actor the stop held) or ends the session.
`domain.StepsOf` reads the pinned cap back; a ledger reader's session read carries it
(`steps: {cap, grace}`) beside the meter, the console's costs pane shows the steps against
it, and the meter's `arbor.meter.steps` metric counts every commit as it always has.

The behavior sees the meter through `Activation.Meter` (`domain.MeterView`: the rows
at the claim, the ancestors by id, plus what the turn staged): `Allows(counters)`,
`Spent(scope, counter)`, `Reached`, `Headroom(counter)`. The loop asks it before every
model call and tool call; the script host before `ctx.llm.text` and a `ctx.call` that
declares counters. Siblings' spend is as of the claim, so a refusal can land one call
late: a session-wide `refuse` cap a sibling's commit reached reaches a running turn at
its next call, and the call between is made. This is an accepted cost, not a defect
(owner, 2026-11-04): the commit's sums are exact (§2.4); only the view a running turn
asks before a call is as of its claim.

### 2.8 Labels, deadlines and structural limits

**Labels** are the session's declared, typed keys (`manifest.labels`: `string`,
`boolean` or `integer`, with `enum`, `pattern`, `max_length`, `mutable`, `required`),
validated at creation, upserted by a step's `Labels`, indexed for `FindSessions` and
stamped on the turn span as `session.label.<k>`. A replay also carries the harness's marks
undeclared (`domain.HarnessLabel`, the prefix `quality.`: the quality module's `quality.run`,
`quality.case`, `quality.arm`, `quality.role`, `quality.repeat`), on an import and a fresh open; a live session never does.

**Deadlines** are the lifetime config (`lifetime` host module and settings:
`max` 6 h, `idle` unset for a root and 15 min for a child, `onCrash` `retry`,
`maxRetries` 3, `retry_wakes` 5; a `maxRetries` of 0 is the default, and a negative
one is refused where the bundle and the settings are checked, since it would never
park, as is one above `domain.MaxRetriesCeiling`, 10: `req.invalid.params`, code `range`;
a lifetime in the settings replaces the bundle's lifetime module whole, so its count
wins), timers in the inbox and the lease. The sweeper, every
`SweepInterval`, terminates live actors past `MaxLifetimeAt` (`max_lifetime`) or idle
past `Idle` since their last turn (`idle`), makes the module lifecycle calls still
owed (§2.11), applies each app's retention (§2.13) and re-pumps old stream rows.

**Structural limits**: tree depth 8 (checked at the spawn's commit) and inbox length
1000 (checked at the client door). There is no per-actor children limit; the loop's
spawn tool caps spawns per turn (8).

### 2.9 Parks, retries and crashes

A **park** is a final step: it consumes the batch, sends an `error` outbox row
`{error, reason, step, crash?}` and either a retry wake or a `child_event`, then writes the
`park` fact and status `parked` (unless the actor is already closing). A park that ends a
crash (one parked at once, `onCrash: park`, `max_retries`) carries the last crash as
`crash: {code?, reason}` on both, the error's code when it had one and its reason as one
line of at most 300 bytes (`domain.CrashCause`; for `max_retries`, read back from the
resumed epoch's `turn_crashed` marker, which records the same `crash` when it is
written). Reasons:
`crash` (`onCrash: park`), `max_retries` (the turn's failures since its last step that
made progress reached the limit, see below; a marker of `lease_lost`, `shutdown` or `stale` does not count), `stalled` and
`max_turn_duration` (the watchdog under `onCrash: park`), `request_invalid` (every
candidate refused the request: parks at once whatever the policy), `invalid` (the
behavior failed with a `req.invalid` error that is not retryable, the bundle's own
fault, such as an actor with no receive, `req.invalid.no_receive`, or a module it does
not declare: parks at once whatever the policy; a plain throw with no code and a
retryable error keep their retries; no wider an exposure than before, since the same
crash parked after `maxRetries` runs, so it is not a new way for a caller to park an
actor), `invalid_reply` (a
typed reply broke its schema past its retries, §3.3: parks at once whatever the policy),
`commit_refused` (the store refused the turn's commit with a conflict or an invalid
commit that is not retryable: parks at once whatever the policy), `parked_resume` (a
tool call in flight whose tool chose `interrupted: park`, §3.1 "Resume"; by choice only,
since no default parks; the turn after an operator's unpark reads the call "outcome
unknown"), `model_unavailable` (below), `budget_spent` and
`rate_limited` (a limit at the edge, below) and `cap_reached` (the commit's). Nothing is written to the state; the read models lift the facts from
the `park` fact (`domain.Park`, `LastParks`). A parked actor is claimable by nothing but
a terminate or an unpark, and a post to it is refused with `conflict.parked` (an answer
to a call it holds also with the detail `actor_parked` on `call_id`, §3.1 "Held calls").

A **retry wake** is how a provider failure (rate limited with no wait named, a budget
spent on one candidate among others that failed otherwise, every breaker open) ends a
turn without a park: the actor stays `running`, and a
self-addressed `wake {kind: retry, attempt, reason, backoff, error}` is due after a
backoff of 1 min doubling to 30 min (5 min first, `domain.BudgetRetryBackoff`, when a
spent budget was part of the story), within
`retry_wakes` attempts; the next attempt is one more than the highest retry wake the turn
consumed since its last step that made progress (a step carries `arbor.retry` `{attempt}`
when it consumes a wake, so a later claim of the same turn finds it). Past the bound the park is final (`retry_exhausted`) and the next client
message lands behind an unpark. The session read shows a pending wake as the agent's
`retry: {attempt, of, reason, error, due_at}` (`of` is `retry_wakes`), and a final
provider park as `parked.retry_attempt` and `parked.retry_exhausted` beside `retry:
{attempt, of, exhausted: true, reason, error}` (2026-11-09). (A tool's own retry is another thing: attempts of one
call inside its turn, §3.1 "Retry on a tool".)

**A limit at the edge** (2026-11-11) is a model endpoint refusing for a limit rather than
failing: the model gateway's exhaustion says so (`domain.ModelLimit` through
`domain.ModelLimiter`, `domain.ModelLimitOf`), and the runtime, which never imports the
model package, reads it from the turn's error. Two:

- **A spent budget** (`limit.budget`): every candidate tried refused for budget (§3.2
  "Fallback"). Nothing would answer otherwise later, so the turn parks the actor for good
  with no retry wake (reason `budget_spent`), the batch consumed: nothing calls the endpoint
  again until something changes. The park and `error` events carry `code: limit.budget`,
  `message` (`domain.BudgetSpentMessage`: "This app's model budget is spent: <the provider's
  message>. An operator can raise it, or it resets at <resets_at>.", the reset only when the
  provider named one) and the provider's `details`; no header or credential is part of it.
  The next client message unparks it (`domain.Park.Resumable`) and tries once more, and the
  gateway's hold keeps that to at most one call per hold period however many messages
  arrive; an operator's unpark also releases the app's holds on the node that runs it
  (`runtime.Deps.Unparked`, the gateway's `ReleaseBudget`), so a topped-up tenant is not
  kept waiting. A mix (one candidate out of budget, another down) is not this: today's retry
  wakes. Against an endpoint that answers 402 to everything, one message costs one call per
  candidate (one per distinct endpoint), and nothing more until the next message.
- **A rate limit's wait** (`limit.rate`): every candidate was rate limited (or throttled, or
  out of budget) and one named a wait the gateway could not wait out in the call. A wait,
  not a failure: the turn parks with a wake due after exactly that wait, floored at 1 min
  (reason `rate_limited`, the batch kept for the wake, `message`
  `domain.RateLimitedMessage`), and the wake (`rate: n` beside its unchanged `attempt`)
  spends none of `retry_wakes`. Consecutive rate-limit wakes are bounded by
  `domain.RateLimitWakes` (10): past it the actor parks as paused (`code: limit.rate`,
  `domain.RateLimitedPausedMessage`), and the next message brings it back. Against an
  endpoint that answers 429 with `retry-after: 60` for ever, one message costs one call and
  then one per wake a minute apart: 11 calls over about ten minutes, then the pause. A rate
  limit that names no wait is retried with a backoff in the call and then takes today's
  retry wakes.

The session views tell a limit's park the same way everywhere: needs me and the actor read
`failed` with `code`, `message` and `details` (the actor's `park` block), the session
read's `parked` carries them, the Activity view's parked act's `failure` is `{code:
limit.budget, reason: <the message>, details}`, and the chat tells an `error` event as a
failure in the plain words. A pending rate-limit wake reads as `retry {attempt: n, of: 10,
code: limit.rate, reason: rate_limited, due_at}`. An `onModelFailure` hook's failure carries
`code` (the limit's, else the platform's), `reason` (the provider's words for a limit),
`retryable`, `class` (the model's: `transient`, `rate_limited`, `budget`, ...) and
`provider_code`; a hook that does not answer leaves the same park.

An **unpark** (`POST …/agents/{agent}/unpark`, `admin:write`; a raised cap; the next
message after an exhausted provider park) runs a turn of its own: it consumes the
unpark messages, commits `running` and an `unpark` fact, and runs no behavior; what
waited runs the next turn. When a cap's stop cut the actor's last turn (§2.7), the
unpark's claim resumes that turn: the behavior runs as in any resumed turn, and the
turn's first commit carries the unpark (consumed, `running` and the `unpark` fact)
with what the behavior records; there is no step of its own for it.

### 2.10 Participation

A session's **participants** (`domain.Participant{ID, Role, Subject, Audience, Scopes,
Name, JoinedAt, LeftAt}`) are kept on the session row; ids are `p1`, `p2`, … and never
reused. The kernel's operations are `JoinParticipant` (atomic against the role's
`max`), `LeaveParticipant` and `IdentifyParticipant` (an anonymous seat takes a
subject; the same subject's scopes are refreshed, §4.1); each writes a session-wide
fact, except a scopes refresh, which writes the row alone. Who may take a seat is middleware's
(§4.3); the kernel keeps the seat and stamps the speaker on every message.

### 2.11 The stores: eight interfaces

`domain.CoordinationStore` is the kernel's store: the union of eight interfaces, each
named for a construct, 44 methods in all. Only the composition root, the stores, the
contract suite and `arbortest` name the union; every consumer takes the interfaces it
reads (`internal/boundaries` fails anything else). The contract suite is one
`coordtest.Group` per interface, run on memory, SQLite and Postgres.

| Interface | Methods |
|---|---|
| `Sessions` (15) | `CreateSession(session, roots, boots, bindings)`, `GetSession(id)`, `ForkSession(cmd, now)`, `ImportSession(cmd, now)` (a session written from an archive, atomically, one lifecycle call owed per module that exports), `FindSessions(filter)`, `TallySessions(filter, query)` (the listing's aggregate: the counts, buckets and facets over the rows `FindSessions` pages), `ListPartitions(app)`, `SetCaps(session, agent, caps)`, `TerminateSession(session, now)`, `ArchiveSession(session, record)`, `DeleteSession(session)`, `OwedLifecycleCalls(session, limit)`, `AckLifecycleCall(session, id)`, `DeferLifecycleCall(session, id, at)`, `AdvanceClock(session, by, now)` (the newest: a session's clock; below) |
| `Actors` (6) | `ListAgents(session)`, `GetAgent(id)`, `EnsureRootInstance(instance, now)`, `TerminateSubtree(root, now)`, `KillSubtree(root, now)`, `Sweep(now)` |
| `Participants` (3) | `JoinParticipant(session, p, max)`, `LeaveParticipant(session, pid, now)`, `IdentifyParticipant(session, pid, subject, audience, scopes, now)` |
| `Inbox` (3) | `InsertMessage(m, now)`, `PeekDue(agent, now)`, `MessageByID(session, id)` (one message of a session by its id, the lowest `seq` if two were ever stored under one) |
| `Bindings` (4) | `ListBindings(session)`, `StreamBacklog(query)`, `MarkDelivered(binding, pos, now)`, `OutsideSince(session, after, limit)` |
| `Claims` (6) | `ClaimAgent(agent, node, ttl, now)`, `ClaimDue(node, ttl, limit, now)`, `RenewLeases(node, agents, ttl, now)`, `ReleaseLease(agent, epoch)`, `WatchWork()`, `WatchEvict()` |
| `Steps` (3) | `CommitStep(commit, now)`, `AppendEvents(session, events, now)`, `LoadSteps(agent, epoch)` |
| `Ledger` (4) | `LedgerSince(session, after, limit)`, `LedgerEvents(session, kinds, after, limit)`, `SessionSnapshot(query)` (a session's steps among its parts), `ActorLedger(session, agent, from, limit, backward)` (the embedded `ActorLedgers`) |

**The session's clock** (`Sessions.AdvanceClock(session, by, now)`, 2026-11-10, in place of
RT's `Inbox.MakeDue`): a session has a clock that can be advanced, as a rule engine's pseudo
clock is: the node's by default, moved forward by a caller, its timers firing as it passes
them. Every timer in Arbor is a message with a due time (a scheduled send, a wake an actor
set for itself, a join's deadline, a held call's or an approval's expiry, a retry; one
withdrawn is no longer pending, so the clock never advances to it), and the
stores compare the stored `deliver_at` with the caller's `now` wherever they ask what is due
(the actor's due read, the work scans, a commit's validation, the stats), so the offset never
enters a query: advancing by `by` moves every unprocessed message of the session due later
than `now` earlier by `by`, in one statement, and adds `by` to the session row's offset
(`domain.Session.ClockOffset`, `clock_offset_ms`); no due query, index or claim path changes.
A message that thereby becomes due at `now` raises its actor's work notice, as a message
inserted due does; one due already, and a processed one, is untouched; the relative order of
the moved dues is kept (one may land before its own arrival, and its ledger row then reads
due at arrival). A `clock_advanced` fact (`{by_ms, offset_ms, due}`, session-wide) records
each advance at the next position, so the ledger says when the session's time moved and the
offset is the sum of its facts. Answered with the new offset and how many messages became
due. `by` is a whole number of milliseconds above zero (`req.invalid` on `by`); refused,
changing nothing: `not_found.session`, `conflict.session_archived`. The session's row is
taken first, then its messages', as a commit takes them, so a claim or a commit is wholly
before or after it. Messages are handed to an actor in `seq` order, not due order, so a
caller that wants timers in due order advances stepwise, to each next due, letting the
session come to rest between (the replay does, §2.12). Callers: the replay, and the
operator's verb `POST /v1/admin/sessions/{id}/clock/advance {by}` (`admin:write`;
`usecase.AdvanceSessionClock`; `arbor admin session clock advance --session <id> --by 1h`),
refused `conflict.clock_fixed` unless the session is a fork or a replay's or the node is
`--dev`: a live production session's time is never moved. The session read and the
overview view carry `clock_offset_ms` when it is not zero. A fork, an import and a successor
start at zero; the archive (format 18) keeps the row's offset.

Left out: what a behavior sees as now. A turn's clock is the node's; the offset moves only
the stored dues. Making a turn read the node's clock plus the session's offset (so code that
stored a time and asks how long ago sees the advanced time, and a due it computes as `now +
d` is converted back before the commit) is not one seam: the script host's `Date.now()` is
the loader's clock behind every VM it builds (`script/vm.go` `newRuntime`,
`vm.SetTimeSource`), and `ctx.send`'s `in` is computed from it (`script/effects.go` `now`);
the agent loop reads its engine's clock in some thirty places, and the times it computes
are kept where a commit's sends cannot convert them: a held call's `ExpiresAt` in the
actor's hold state, its `call_waiting` signal and its `call_requested` fact
(`loop/held.go` `requestHolds`), a join's deadline in the join state and the wake message
it stages (`loop/subagents.go` `stageJoinWake`), the run tool's clock (`loop/program.go`),
task statuses; the runtime's own retry and crash wakes read the node's clock
(`runtime/turn.go`). The one commit point (`runtime/turn.go`'s `CommitStep`) could convert
`Send.At` and a staged message's `DeliverAt`, but not the times inside state documents and
facts that a later turn compares with its clock, so a partial conversion would mix frames.

**The lifecycle calls owed to the modules** (`domain.LifecycleCall`) are the kernel's
transactional outbox to the resource modules, with a binding's guarantee: at least
once. Each of a session's ends writes one row per module the session's pinned
definition says its app uses (`params.uses`), in the end's own transaction: the write
that closes the session (a commit, a kill, a terminate that finds no live actor, a
fork born closed) owes `session_closed`; `ForkSession` owes the fork `session_forked`,
with its origin, the position and how it renamed the actors it copied (before the
close's, when the fork is born closed, §2.12); `ArchiveSession` and
`DeleteSession` owe `session_deleted`, which removes the session's other owed module rows (a
close or a fork made after the module removed the session's rows would bring them
back). Beside them the close may owe one row of the kernel's own, `session_successor`
(no module; §2.1 "The successor"): the module host hands it to the successor opener, a
`session_deleted` leaves it, and the successor's create deletes it. A purge owes one more, `session_purged`
(`domain.ModuleSessionPurged`): the store writes it with an empty `Module`, since it belongs to no module the
session's app declared, and the module host makes it to every registered module that implements
`module.SessionPurger`, whatever the bundle's `uses` (a session graded on demand never declared the quality
module). `session_deleted` fires at an archive and at a purge, so a module that must keep what an archive
leaves drops it on `session_purged` alone; the two neither supersede nor remove each other. The call is
acknowledged once every purger succeeded; one that fails leaves the row owed, and the retry tells every purger
again, so a purger is idempotent and a session it knows nothing of is no error. The store reads the module names from the definition it already holds, so no
caller hands them in and every close path is covered. A row carries what its call
needs (the session's id, app, partition and revision), so it outlives the session's
rows: a purged session's call is still made. `OwedLifecycleCalls` lists them, of one
session or all: the calls never attempted first, oldest first (by an id that is never
reused), then the attempted ones by their last attempt, oldest first; `AckLifecycleCall`
removes one, idempotently, and `DeferLifecycleCall` records a call's failed attempt
(`attempted_at`), so a call the module host could not make (its module failed, or
the node lacks it) goes to the back of the line and a sweep of `lifecycleBatch` (256)
failing calls never starves a newer one. Postgres writes them in its procedures (`_owe_lifecycle`,
table `lifecycle_call`); memory and SQLite from `domain.LifecycleCallsOf`.

`SessionFilter` (for `FindSessions`) matches `App`, `ExternalID`, `Status` (empty: every
status but `archived`, which a listing shows only when it asks for it), `Labels`,
`Partition`, `Participant` (a present participant's subject, answered from an index),
`ClosedBefore` and `ArchivedBefore` (the retention sweep's questions), at most `Limit`
rows (default 100), newest first: `created_at` descending, then `id` descending. `After`
(a `domain.SessionCursor`, the last row's creation time and id: `CursorOf`) is a keyset
on that order (`MatchesAfter`; SQL `(created_at, id) < (?, ?)` over the index
`session_listing_idx`), so a page continues where the last ended whatever was created
since, two sessions of one instant are told apart by id, and the routed store merges
every handle's page from the same cursor (coordtest `FindSessionsPagesByKeyset`). The
route `GET /v1/sessions` takes it as `after` (opaque) and answers `next`, "" when the
page was not full; `arbor session list --after`.

**Placement and the methods** (`docs/2026-11-07-design-placement.md` §3, pinned by
`internal/boundaries` TestEveryStoreMethodIsRoutedLoopedOrCentral): every id the kernel
mints for a session carries the session's placement (`domain.PlacedID`): the session's
own, its actors' (the roots, an instance, a spawned child, a fork's and an import's new
ids) and its bindings' (a stream binding is `<root>:stream`, a spawn binding
`<child>:spawn`, every other minted with the placement), and every store refuses an
actor or a binding placed apart from its session (`domain.PlacedIn`,
`req.invalid.params`). So every method of the eight, of the catalog's, the directory's
and each module's store is *routed* (its arguments name a session, an actor, a binding,
or a lifecycle call by its session and id: `DeferLifecycleCall(session, id, at)`,
`AckLifecycleCall(session, id)`), a *loop* (`Sweep`, `ClaimDue`, `WatchWork`,
`WatchEvict`, `ListPartitions`, `FindSessions`, and `OwedLifecycleCalls` and
`StreamBacklog` of every session: run on every handle and merged, a handle that fails
leaving the others' answers standing; `ClaimDue` and the all-sessions `StreamBacklog`
start one handle further each call, and the backlog deals its limit out among the
handles in turn, so no handle's work waits behind another's) or *central* (the
catalog, the directory, the schedules' and the quality module's rows). The kernel's tables keyed
by an actor (`turn_step`, `outbox_event`, `actor_ledger`) generate their `placement` from
the actor id; `ledger_origin` (keyed by a fork's ledger position) and `ledger_blob`
(keyed by content) carry none. `store/routed` (a `domain.CoordinationStore` over a
default store and a placement → store table, with no state of its own) routes every
call by the id it is handed; it passes the whole contract suite over two memory stores
and the runtime's claim, commit, poll and sweep fault tests.

The catalog (`catalog.Store`) and the directory (`directory.Store`) are planes beside
the kernel with stores of their own (§5), in the same database when there is one
(their own `catalog_` and `directory_` tables on the kernel store's handle, placed by
the root's `CatalogStore` and `DirectoryStore`), in process otherwise. No code
assumes a catalog or directory write shares a transaction with a kernel write.

The other two store abstractions are the **ephemeral store** (`domain.EphemeralStore`:
streams with explicit ids and TTLs for the roots' streams, deltas and node events; hashes for
the fleet's reflections; plain keys for the per-actor scratch, the context cache and
the breaker's advisory opens; Redis or MemoryDB in a fleet, in-process otherwise;
nothing in it is authoritative) and the **blob store** (`domain.ArtifactStore`:
`Put(session, mime, bytes, by, now)` content-addressed and deduplicated per session or
home, `Get`, `Stat`, `SetDescription`, `List`, `Delete` (one blob), `DeleteSession`; a local directory with
JSON sidecars, or an S3 bucket (`store/s3`, built 2026-11-09: `--artifacts
s3://bucket/prefix`, the same layout as keys, `<prefix>/<home>/<ref>` and its `.json`
sidecar; credentials, region and an S3-compatible endpoint from the AWS environment,
path-style under an endpoint override; its contract suite runs under `integration`
against an in-process S3 stand-in, `gofakes3`). A blob store's failed read or write
is `unavailable` and retryable in every implementation, the local directory's I/O
failures included; only a sidecar that does not decode is `internal` (`artifacttest`
FailedPutLeavesNothing). A SQL store's driver error is classified once, by `storeerr`
(2026-11-11): `unavailable` only when the store could not be reached or the call could not
be carried, the driver's own answer (a result code, a SQLSTATE) the store's to map, anything
else `internal`. The Redis store's client errors are classified by the same three
(2026-11-16, K-51; `storeerr/rediserr`, which imports go-redis alone): the server not there and a
call that could not be carried (a refused dial, a closed client or pool, a pool timeout, a reset,
a cut or timed-out connection, EOF, a done context) and the replies in which the server says
"not now" (`LOADING`, `BUSY`, `CLUSTERDOWN`, `TRYAGAIN`, `MASTERDOWN`, `NOREPLICAS`, the client
ceiling, `MOVED` and `ASK` at a cluster client, and `READONLY` and `OOM`) are `unavailable` and
retryable; every other error reply is the server's own answer to the call (`CROSSSLOT`, `WRONGTYPE`,
`NOSCRIPT`, `NOAUTH`, `WRONGPASS`, `NOPERM`, a script's `ERR`, and a `MOVED` or `ASK` that
reaches a client that is not a cluster client) and the store reports it as `internal.store`,
not retryable; anything else is `internal`. **The line between the first two: `unavailable` is a call
that the same node with the same configuration can make again and expect to succeed; a refusal is one
that fails until someone changes the call or the configuration.** So `READONLY` (a failover answers it
on the old primary until the client has reconnected) and `OOM` (every key this store writes has an
expiry, so a server at its memory limit takes the same call later) are `unavailable`; a node pointed at
a replica for good, or a server that stays full, is then an outage that does not end. Either way the
reply's word is in the error's details (`reply`, lower case), so an operator tells a replica or a full
server from an outage; the reply's sentence, which can name a key or a user, stays under the cause and
never reaches a client. A reply is read by go-redis's typed check where it has one,
else by the word it opens with, never by its sentence. A refusal never heals by being sent again,
so nothing that retries an outage retries it; the memory store models it (`Refusing`, `Refuse`)
and the shared suite holds both stores to it (`ephemeraltest.RunRefusals`). A kernel store that cannot be reached (a closed database, a closed pool,
the memory store's `Unavailable`) answers every call `unavailable` and retryable, its watches
included, on all three (`coordtest` RunDown). Every abstraction has an in-memory
implementation that models its failure modes (a done context, `Unavailable`,
`FailNext`, `FailWhen`, `FailCommitWhen`, `DropWorkNotices`; the catalog's and the
directory's stores too) and a contract suite (`coordtest`, `catalogtest`,
`directorytest`, `ephemeraltest`, `artifacttest`).

The node's Redis client (`openRedis`, `external.go`; 2026-11-15) finds out by itself what
it was given: it asks the server it dialled (`INFO cluster`, `cluster_enabled:1`) and builds
the cluster client seeded with the address (or several comma-separated seeds) when the
server says it is one, else the single-node client, with the same options. The client never
sends a command again on its own (`MaxRetries` -1): a write whose connection broke after the
server had the command may have been applied, and an automatic-id append sent twice is two
entries (the cluster client's own retry loop is turned off by a hook that marks each command no-retry, which keeps MOVED and ASK followed), so a transient error reaches the caller as `unavailable` and the caller's own rule
decides (the pump's sweeper replays an explicit id; the live stream, the activity stream and
the fleet's trace writes drop the entry; the series writer tries again at its next tick). A
server that answers `INFO cluster` with an error reply (a Redis stand-in that lacks the section, an ACL that denies `INFO`) is refused at boot, naming the refusal and carrying the reply, never guessed single; a server that cannot be reached is a failed ping. A
server that is down is refused after one dial (timeout 2 s); a command's reply is waited for 5 s,
a blocking read, by the client's own rule, for its block plus ten seconds, which a cancelled
context does not shorten. The store bounds it (K-52): each 250 ms slice of a blocking read runs
under a context of slice plus two seconds (`BlockedReadBound`, 2.25 s), which a client built with
`ContextTimeoutEnabled` (the node's is) makes the read's deadline. A caller's cancel ends a read
parked on a healthy server within one slice; a reply the server holds (a cut that leaves the
socket open, `CLIENT PAUSE`) ends the call at the bound as `unavailable`, whether or not its caller has gone, and the connection,
whose read timed out, is closed and leaves the readers' pool, which dials a new one for the next
call.

### 2.12 Fork

`Sessions.ForkSession` copies a session into a new one up to a ledger position, the
rule being `domain.PlanFork` in all three stores. The use case
(`POST /v1/apps/{app}/sessions/{id}/fork {at, revision | label, replay, overlay, until, intercepts, seed, scenario}`,
`sessions:read_all`; a plain fork on a `--dev` node only, a replay on any node: "Replays"
below) allocates every id, so forks never collide: the session's, one per actor and one
per binding.

**A fork is taken only at the end of a write** (owner, 2026-10-05). A *write* is one
kernel transaction that adds rows to a session's ledger: a step commit (its
consumptions, the step, its sends, and the facts, deliveries and close the same
transaction makes), a post, a participant joining, leaving or identified, facts
appended outside a step, a kill, a terminate, a sweep's terminate, a root instance
opened, a fork's own `fork` fact on its origin, the session's creation. Every writer
takes the session's row first (§2.5), so a session's writes never interleave: each is
a run of its positions, and its *end* is the highest position it allocated. Each
store records the end of every write in the write's own transaction, one row per
write in a per-session record (`write_end (session_id, pos)` on SQLite and Postgres,
a slice per session in memory): memory and SQLite note each session's highest
position as they allocate it and write the row when the transaction ends; Postgres
inserts `currval('ledger_pos')` at the end of a procedure that allocated (a commit,
a post: its own position, a join, a fact, an instance, a kill or a terminate that
changed an actor), and the session's highest message or outbox position past the
one read after its row was taken for the two that may write in several sessions or
none (`terminate_session`, `sweep`). On the commit path that is one primary-key
insert, below the noise of the measurement (`TestCommitCeiling`, 2026-10-05, the
procedures before and after alternated twice on a loaded machine: one session, one
actor 1,040 and 1,080 against 1,041 and 1,063 commits a second, p50 0.69 ms either
way; sixteen sessions 9,546 and 9,975 against 9,842 and 8,958). `at` must be a write's end, else
the fork is refused `req.invalid.params` with the nearest write end before `at` and
after it as details (`fork_point.before`, `fork_point.after`, each a position in its
message, `domain.ForkPointsOf` reads them); nothing is chosen for the caller. The
ledger read says where a fork may be taken: every entry that ends a write carries
`fork_point` (`domain.LedgerEntry.ForkPoint`, from the store, in the read's
snapshot; a write whose last position is a killed root's close, which holds no row,
flags none). In the agent loop a write's end is a step boundary: after a model
response was recorded, after a tool result was recorded, after a reply was sent, and
after a message arrived and before the turn that consumes it (a post is a write of
its own), which is where the console's "retry from this message" forks: the last
write end before the message was consumed. A fork between two steps of a turn stands:
the copy resumes the unfinished turn, as after a crash.

What the fork gets: the roots and every child spawned at or before `at`; each actor's
**current** state (not its state at `at`), re-keyed; its epoch, turn count and meter
from the copied steps, failed turns zero, lifetime restarted; status as of `at`
(closed exactly when its close position is at or before `at`, `0 < ClosedPos <= at`,
whatever is written in its name after; closing when its terminate is at or before
`at`; parked when its last park at or before `at` is final; running; else
initializing), a copied close at the fork's position for it (a killed root's, which
has no row, keeps its place in the order); messages at or before `at`, consumed when
consumed at or before it (a commit's consumptions and its step are one write);
steps, outbox rows (marked delivered, so nothing is pumped again) and facts, each
keeping its origin position and its `fork_point`; the actor index of every copied
row; the origin's write ends up to `at`, at their fork positions (the last one, `at`'s,
the end of the fork's own write); bindings whose source and target are copied, each
delivered through the last fork position at or before its position or `at`, whichever
is lower (a binding goes on delivering after `at`); the session's labels, caps and
params (with `params.fork`), grants with every subject principal replaced by the
forker, the copied steps' spend as its meter, no external id and no participants. The
`forked` fact is the fork's first row and the `fork` fact the origin's record (a
write of the origin's own). Every actor id is replaced by whole-token substitution
(`domain.RekeyIDs`), in two ways. The structural columns, the actor rows (state,
modules, grants), the messages' and the facts' payloads are copied and re-keyed at
copy time. A step's entries and an outbox row's payload, the behavior's bytes and what
a fork would otherwise copy in bulk, are not copied at all: they live once per
content in the kernel's `ledger_blob` table (keyed by the SHA-256 of the bytes as
stored, `domain.BlobRef`; written with the row that names it, in its transaction), the
step and outbox rows name them (`entries_ref`, `payload_ref`), and the fork copies the
rows with the same refs, so a fork and its origin share the bytes. The fork's session
carries its id map and its last copied position (`fork_ids`, `fork_end`;
`domain.ForkRekey`), and every read that returns entries or payloads (the ledger, the
turn's steps, the actor's own ledger, the outbox reads, the snapshot and so the
archive) re-keys a row at or before `fork_end` and returns a later one as stored; the
store does it, so the engine never sees the difference. A fork of a fork composes the
maps at fork time (`domain.ComposeForkIDs`), one map covering every id a shared
document can hold. When a session's rows leave the kernel's tables (a purge, an
archive), the blobs they named that no remaining step or outbox row names go in the
same transaction, bounded to the departing refs (no sweep, no reference count): a
fork's or another session's copy keeps them alive. Artifact blobs are not copied
either: a ref the fork does not hold is read through the origin, up a chain of at most eight forks, each hop
only when the session below's own row names the origin (`forked_from`, which only the
kernel's fork writes; params alone grant nothing, and an import has none): the row, not the
origin's ledger, so a fork keeps reading an origin archived meanwhile (its rows gone, its
blob home kept until its purge); once the origin is purged its blobs are gone, and a ref
the fork does not hold reads `not_found` (2026-11-08, the review's §5.2). Each
module's lifecycle is told (`SessionForkedAs` with the id map) as of the position: the
use case reads the time of the origin's ledger entry at `at` (`ForkCmd.AsOf`), the fork's
`forked_from` carries it (`ForkOrigin.AsOf`; on a single-session read also `step`, the
fork point as a step of the origin, counted from the fork's copies,
`domain.ForkStepCount`) and so does every owed fork call
(`LifecycleCall.AsOf`), and a module copies what it held then (§3.4). Who answers the
fork's calls is its table of intercepts ("Intercepts" below; the loop's, §3.1). The use case reads nothing after the store's write: which actors the
fork copied is known from the origin beforehand (`domain.ForkCopies`), so a fork that
stands is never reported as failed and a retry never forks twice. A fork is born in
the state its actors put it in (`domain.ForkBornClosed`): when it copies at least one
actor and every one is closed as of `at` (a finished session forked at its end),
nothing would ever close it, so it is created `closed` in the same write, `closed_at`
the fork's time, with the copied outcome (the origin wrote it in the write that closed
its last actor, at or before `at`), and owes `session_forked` then `session_closed`;
it can be archived or purged at once, and terminating it is a no-op. Otherwise it is
born `running`. A fork that copies no actor (a session of instanced roots none of
which has opened) is born running, as its origin is: a session closes with its last
actor, and one with no actor row has had none. The route answers the fork's `status`
with its id; the CLI's `arbor session fork` names the nearest write ends when it is
refused. The use case tells the module host of the fork once; the host makes every
call the fork's session owes, a born-closed fork's `session_closed` with its
`session_forked`.

**Fork onto a revision** (2026-10-11). `ForkSessionCmd.Revision` or `.Label` (at most
one) names a revision of the origin's app (a label: the revision it names now); the fork
runs that revision's definition instead of the origin's: its release, build and manifest,
and params planned from its settings snapshot as a new session of that revision would be
(`CreateSession.PinFork`: the origin's inputs, partition and budget pool; a capability the
node lacks, a crash risk or settings that do not satisfy the bundle refuse it as they refuse
a session). `ForkCmd.Definition` carries it into the store (the app and the partition stay
the origin's; Postgres' `fork_session` takes it as `p_definition`). It is admitted when every
actor the fork copies still has its definition there: `catalog.DiffDeclarations(origin,
target)` removes none of the copied roots and the target manifest defines every copied
actor's definition; otherwise `conflict.fork_incompatible`, one detail per removed root or
missing definition (`{field: roots | definitions, code: removed, value: name}`) and the
diff's roots (`diff.roots.removed`, `diff.roots.added`). `params.fork.revision` (and
`.label`) record it. The use case reads the catalog for this; the engine never does: the
fork's pinned definition is what it runs. An actor's definition urn keeps the origin's
release in its version segment (nothing resolves a definition by it).

**An overlay** (2026-10-21; one configuration since 2026-10-25, `docs/2026-10-23-design-overlay.md`
§3.2; `docs/2026-10-21-design-eval.md` §5.2). An overlay (`domain.Overlay`) is a sparse patch of the
configuration's document (§5.3), keyed by the document's own flat keys, each with its value,
RFC 7386's semantics when it is merged (`null` removes the key, so the revision's or the
bundle's value holds). `ForkSessionCmd.Overlay`, `CreateSessionCmd.Overlay` and
`ImportSessionCmd.Overlay` carry it (`overlay` on the fork's body, on the open's, `POST
/v1/apps/{app}/sessions`, and on the import's), so a candidate is a base revision plus an
overlay and a hundred candidates write nothing to the catalog:

```json
{"actor.support.model.model": "claude-sonnet-4-5",
 "actor.support.tools.lookup": false,
 "prompt.support": {"text": "When the customer asks for a person, call transfer_to_human."},
 "prompt.style": "store:style@terse",
 "tool.transfer_to_human.description": "Hand the conversation to a person.",
 "tool.lookup.params.order.description": "The order's id, as the customer gave it.",
 "var.TONE": "warm"}
```

The keys are the configuration's, under four prefixes only (`domain.OverlayPrefixes`):
`actor.{name}.*`, `prompt.{id}`, `tool.{name}.*` and `var.{name}`. A key under `app.`,
`role.`, `model.`, `schedule.`, `capability.` or `http.` is refused: a replay
changes what an agent does, never who may enter or what it costs. There is one resolution
path (`docs/2026-10-23-design-overlay.md` §3.7): the session's creation takes the revision's document,
puts the overlay over it (`Overlay.Effective`: flatten, merge, unflatten), and resolves and
pins everything from that one document (§5.2), so a value given as an overlay and the same
value given as the revision's configuration pin identically. A prompt's value may be inline
(`{text}`, pinned `from: "text"`) or a pointer (`"store:<id>@<ref>"`, `"file:prompts/…"`),
resolved at creation like a configuration's. An agent's model keys say what a bundle's
defaults may (never `provider`, `base_url`, `api_key`, `headers`, `fallbacks`, `strategy`,
`limits` or `price`) and are merged over the agent's config, which must still resolve.
`tool.{name}.name|description|params.{p}.description` give one of the bundle's own tools
what the model is shown of it, never a handler (the code is the build's): the pin records
them (`params.tool_defs`) and the script host puts each over the bundle tool of that name,
never over a registry or platform tool; a model-facing `name` is mapped back to the
declared tool at the model's boundary (`loop/modelnames.go`), so the ledger records the
call under the declared name. `actor.{name}.tools.{tool}: false` withholds a tool from one
agent (`params.actor_tools`). The manifest's bytes stay the build's, so the parsed-manifest
cache keyed by the build's digest (`loop.PinnedDefinitions`) stays right. It is checked
against the definition (`Overlay.Check`) and refused `req.invalid.overlay`, one detail per
key, the detail's field the key: a key outside the prefixes (`prefix`), a malformed one or
a value of the wrong shape (`format`), a `null` (`required`), an empty or oversized text, a
prompt the bundle does not declare (`unknown_prompt`), an actor it lacks
(`unknown_agent`), a model or tools key on a plain actor (`not_an_agent`), a tool that is
not one of the bundle's (`unknown_tool`; a platform tool's name `reserved`), a parameter
the tool lacks (`unknown_param`), two tools shown to the model by one name
(`duplicate_name`), an undeclared var (`unknown_var`). A name the release does not declare
is refused here, where the configuration only warns (`unused`): an overlay names the
release of its base, which nothing precedes. An empty overlay is a no-op. An overlay
removes no root and no definition, so it cannot fail the compatibility check: a fork onto a
revision puts it over that revision's document, after the check; a fork or an import that
names no revision puts it over the origin's own revision's document, the origin's pinned
prompts kept as resolutions (a pointer the overlay leaves keeps the text the origin ran)
and the origin's own overlay under it, planned from what the origin's plan read beyond
that document (`SessionParams.Sources`, `domain.PlanSources`, pinned with every session:
the document's digest, the node's base model, each fleet provider its settings named),
never from the live fleet and node, and with the tools' schema hashes the origin pinned; a
provider the overlay names that the origin's plan did not is the fleet's. The revision
here must snapshot the document the origin ran (its digest): an import whose archived pin's
revision number runs other settings on this node is refused (`req.invalid.params`, detail
`revision`), as one whose build differs is. The model APIs a node serves are not a source:
they are what the node running the fork can call. Guardrails pin registry tools' schema hashes only
(`SessionParams.Tools`), so an overlaid script tool needs no re-pin. The record is `params.fork.overlay` on a fork
(`ForkParams.Overlay`) and `params.overlay` on a fresh session (`SessionParams.Overlay`),
and the session view shows it with the params. Compare never reads the overlay: it judges
the four slots a step commits (consumed, calls, sent, state), and the calls slot holds the
recorded calls, results and replies, never the request's instructions or tools, so an
overlay shows in compare only through what it changed in a step; the overlay itself is
read from the fork's record (decided 2026-10-22, `docs/2026-10-22-report-eval-verification.md` C8). A fork's
admission is the fork's; an open with an overlay is `--dev` only for a live session
(`CreateSession.Dev`), anywhere for a replay.

**An until** (2026-10-21; `docs/2026-10-21-design-eval.md` §5.4). `ForkSessionCmd.Until` and
`CreateSessionCmd.Until` (`domain.Until{Steps}`, the body's `until: {steps}`) bound how
far past its point a session may go, as a cap: one session cap on `steps` with a single
`stop` threshold and no `tell` (`Until.Cap`). On a fork the stop is at the steps the fork
carries plus N: the origin's steps committed through `at`, which is the fork's meter
(`domain.PlanFork` copies the copied steps' sums as the session's meter and the origin's
session caps; the use case sums `steps` over the origin's step rows through `at`), and it is
written in the fork's own transaction (`ForkCmd.Caps`, appended to the origin's caps; every
store, the contract scenario `ForkAddsCaps`; Postgres' `fork_session` takes `p_caps`). On
an open it is a stop at N from 0, beside the steps cap. The actor whose step reaches it is
parked after that step (`park`, reason `cap_reached`), as every stop holds, and so is any
other actor that commits after it: a stop, not a failure. There is no tell line, because a
tell would wake the session's entry root for one more model call. The record is `params.fork.until` or
`params.until`. The named untils (`reply`, `turn`, `rest`, `close`, `none`) are a run's,
resolved against the ledger with this cap behind them; the kernel builds only `steps`.

**Replays** (a session kind, 2026-10-21 as `trial`, renamed `replay` 2026-11-08;
`docs/2026-11-08-design-eval-v2.md` §3). A session's kind
(`domain.Session.Kind`, `domain.SessionKind`) is `live` (the app's traffic) or `replay` (an
experiment on it): a column on the session row in every store, set at creation or fork and
never changed (a store writes `live` for a session created with none and refuses any other
value, `req.invalid`). `ForkSessionCmd.Replay` (`replay: true` on the wire) forks as a replay
(`ForkCmd.Kind`); a fork of a replay is a replay whatever it asks; the origin and the position
are the fork's `forked_from`, and `params.fork.replay` records the request, but the kind is
the authority. A fresh session is a replay when `CreateSessionCmd.Kind` says so, which only a
caller in process does (the quality module); the open route never sets it. A replay is an
explicit open (§5.1) at a root (the subject's the first root the revision exposes; a
judge's `grader`; the simulated user's `user`), which may be internal,
since the quality host is Arbor's own machinery (`domain.ServiceIdentity`, Internal), and
carries no `arbor.ingress`. The kind is what the kernel does
differently:

| | `live` | `replay` |
|---|---|---|
| the session listing and the live pool | in | out unless asked for: `SessionFilter.Kind` (`""` or `live` the live sessions, `replay` the replays, `any` both; `GET /v1/sessions?kind=live\|replay\|any`), a store-side filter in every store (`MatchesKind`, SQL `kind = ?`); a partition's mode never refuses nor counts a replay (`PartitionRefusal`, `_partition_admits`), and a partition's running session is a live one |
| the spend record and the store-backed stats (by app, revision, ingress) | counted | never: the spend recorder skips it, the store's rows list live sessions only, and its series are left out of the activity the rows join |
| the metric-backed stats (by actor, model) | counted | never: a turn's spans, log lines and series carry the facet `session.kind` (the runtime's turn and step spans, its log lines and series, the loop's, the model gateway's attempts), and the stats leave every `session.kind=replay` series out |
| admission | the app's | any node, in or out of `--dev`; a plain fork stays `--dev` only |
| retention | the app's `archive_after`, `purge_after` | archived on close by the next sweep (`ApplyRetention`, whatever the app's `archive_after`); purged by the app's `purge_after` (a run that owns it, later) |
| the outbound target | as its ingress declares | never: the outbound module opens no cursor for a replay (`module.SessionRef.Kind`), so no stream of it is pushed |

The kind is on an archived session's row and in its archive's header (`archive.Version`
8). With no table its tools answer recorded and its model live ("Intercepts").

A replay may be **imported** as well as forked (§2.13 "Import"): an archive file, a case's
prefix written up to its point, becomes a replay on any node (`kind: replay` on the import,
admitted outside `--dev`), with no `forked_from` (no origin on that node) and
`params.import` in place of `params.fork`; it carries an overlay, an until, intercepts
(not `recorded`, a fork's), a seed and a scenario as a fork does.

**Intercepts** (2026-10-21; `docs/2026-10-21-design-eval.md` §5.3). Every recorded call is a cutpoint:
a behavior reaches the model, its tools, the resource modules and the outside world only
through recorded calls, so the places a replay can override without a change to the app's
scripts are exactly those calls, and an override is a policy on who answers one. A session
carries one table of them, `params.intercepts` (`domain.Intercepts`, a fork's and a fresh
session's alike: `ForkSessionCmd.Intercepts`, `CreateSessionCmd.Intercepts`; `intercepts`
on the fork's body and on the open's), each row a cutpoint and the mode that answers it:

```json
[{"cutpoint": "model", "mode": "recorded", "tolerate": ["instructions"], "through": 41, "strict": false},
 {"cutpoint": "tool:lookup", "mode": "stub", "values": [{"ok": true}, {"ok": false}]},
 {"cutpoint": "tool:quote", "mode": "fuzz", "invalid": true},
 {"cutpoint": "tool:summarize", "mode": "generate"},
 {"cutpoint": "module:memory.recall", "mode": "fault", "fault": {"kind": "unavailable", "retryable": true}, "every": 2},
 {"cutpoint": "http:api.example.com", "mode": "fault", "fault": {"kind": "timeout"}, "after": 3}]
```

| cutpoint | the calls it names |
|---|---|
| `model`, `model:<role>` | the agent's own model calls, every role's or one role's (`Manifest.Models`; a role's row over the every-model row); a compaction's, a summary's and a mock tool's calls go to the gateway except under `recorded` |
| `tool`, `tool:<name>` | the external tools' calls (the registry's, the bundle's, a skill's), every tool's or one's (a named row over the every-tool row); a module's tool only by a row naming it, except one that declares itself recorded (`module.Tool.Recorded`: the coding module's `ws_` tools, whose effects are a workspace's and a remote's), which is recorded like the registry's; never a platform tool (`domain.ReservedToolName`: `spawn`, `send`, `set_label`, ...), the actor's own voice, refused by the check |
| `module:<name>.<method>` | a module method a handler, a hook or `receive` calls through `ctx.use` |
| `http:<host>` | `arbor:http` calls to a host or a `*.<domain>` pattern (`domain.MatchHTTPHost`), the effect under a handler left running; an endpoint whose URL is a credential reference is matched only by an absolute call URL's host |
| `kernel:<fault>` | the kernel's edges, a `--dev` node's only (chaos, `docs/2026-10-21-design-eval.md` §10; elsewhere checked, then refused `unavailable.intercept`): faulted in the node's stores by the root's decorator (`chaos.go`, armed by the use case before the replay is written, `domain.KernelFaults`) for that session alone, counted per actor, the kernel's own crash markers and parks never: `commit` the actor's step commit refused, unavailable (the turn crashes and is retried in the next epoch); `lease` its lease let go as the step commits and the commit refused `conflict.stale_epoch` as the fence does (the next claim takes over at once); `ephemeral` the session's ephemeral calls unavailable (by the key's agent); `artifact` its artifact writes unavailable (by a `Put`'s creator); `fault` only, the fault's kind `error` |

| mode | the call is answered by | on |
|---|---|---|
| `live` | the real thing; in a fork a destructive tool (the coding module's `ws_push` among them) runs only under a row that names it exactly, `tool:<name>`: the every-tool row never opens one, and a tool's cutpoint is a name, never a pattern (`tool:ws_*` is refused), so only a deliberate row naming the one tool lets a fork reach the outside world through it | every cutpoint |
| `recorded` | the origin's record (below); needs a fork | `model`, `tool` |
| `stub` | `values`: one per call in order, the last repeated; a model's value is its reply (a string, or `{text, calls: [{name, arguments}]}`, at zero cost: `domain.CostStubbed`), an http call's its response (`{status (200), headers, json \| text}`) | every cutpoint |
| `generate` | `loop.GenerateResult`: the model in JSON mode given the tool's description, the arguments, its output schema and the session's `scenario`; needs an output schema the definition declares (`AgentDef.ToolOutput`) | `tool` |
| `fuzz` | `jsonschema.Fuzz` over the output schema under the session's seed: valid in shape, arbitrary in content; `invalid: true` draws one that breaks it (`jsonschema.FuzzInvalid`: a wrong type, a missing required property, an extra one where `additionalProperties` is false), which the output check refuses; needs an output schema | `tool` |
| `fault` | `fault` (`{kind, retryable, message}`, the kind the cutpoint's: a tool's `error` (`tool.failed`, the default), `timeout` (`unavailable.tool_timeout`) or `malformed` (a result that breaks the output schema); a model's `error`, the gateway's failure (transient when retryable, else malformed); an http call's `refused` (`http.connect`, the default) or `timeout`; a module's `unavailable` (`unavailable.module`, retryable by default)); `after: n` from the n-th call, `every: n` the multiples of n, both: the multiples from the n-th; a call the fault does not apply to takes the default | every cutpoint |

`domain.CheckIntercepts` checks the table against the definition the session runs (a fork's,
after its revision; at most one row per cutpoint; each field only on the mode that reads it)
and refuses `req.invalid.intercepts` with one detail per problem (`intercepts[i].cutpoint`,
`.mode`, `.values`, `.tolerate`, `.fault`, `.after`, ...). A bundle's script tools are its
code's, not the manifest's, so a tool name is checked against the platform's only and a name
the bundle lacks answers nothing; a module or a host is checked for shape. A cutpoint with no
row takes the session's default: the model live; a tool recorded in a fork, live in a fresh
session. A replay is the fork with the model's row recorded, which `arbor session replay`
sends; `at` 0 is admitted for it. A fresh session takes a table on a `--dev` node, or as a
replay anywhere; caller params may not set `intercepts`, `seed` or `scenario`.

Where each answers: a tool row in the before-call stage `intercepts` (`loop.interceptDecide`,
on the turn's goroutine and in call order), and `generate`, `fuzz` and `fault` in `runTool`
in the handler's place, so `before`, the output check and `after` run over every answer as
over the handler's; a model row where the replay sits (`loop.(*run).generator`); a module row
where the sandbox dispatches `module.call` (decided on the VM's goroutine, in call order); an
http row where the request would leave (`script/httpmod`, after the call is numbered): nothing
is sent, and the call is recorded as a real one with the answered response. Calls are counted
per actor: a tool's from its function calls in the actor's journal past the fork's position,
a model's from the exchanges the actor recorded, a module's or a host's from the actor's
`loop.intercepted` notes.

The marks. One name, `intercepted: <mode>`: on a tool result's item and a model response's
first item (`ItemMeta.Intercepted`, `arbor.intercepted`; a mock tool's generated answer is
`generate` too), on a model call's exchange (`Exchange.Intercepted`, beside `replayed` and
`replay_of`), on an http call's host entry, and as a `loop.intercepted` note
(`{cutpoint, mode, n, target}`) with the step for each module or http call a row names (live
for a call a fault let through). The mark is the step's record, never the conversation: a
request carries none (`window.go`). Compare lists each step's marks beside its slots
(`CompareStep.Intercepted`, never a difference) and counts them per side
(`CompareSide.Intercepted`).

The seed. `ForkSessionCmd.Seed` and `CreateSessionCmd.Seed` (`seed` on the wire, recorded as
`params.seed`) seed the session's draws: `domain.SeededFor(seed, parts...)`, a `SeededRandom`
keyed by FNV-1a over the seed and the parts that place a draw, never the session id, so two
replays of one case under one seed draw alike on any node. A tool call's `call.Random()` is
keyed by the actor's definition and the call's id, a fuzz by the definition, the cutpoint and
the call's id, the sandbox's `Math.random` per activation by the definition, the epoch and
the step it starts at. Without a seed the node's source stands (`arbor.WithRandom`).
`params.scenario` (`Scenario` on both commands) is the note a `generate` answer is steered by.

**Recorded** (the replay). A model row recorded answers the model calls from the origin's
exchanges (`domain.ExchangeReader`, `model/exchange.Reader` over the artifact store the
artifact sink writes): a decorator over the gateway the loop chooses per activation from the
pinned table (`loop/replay.go`; never a catalog read). Each call's request, as the gateway would
send it (the exchange's request view), is put in canonical form by part (the purpose, the
model, the instructions, the tools, the items, the options) by `domain.Canonical`: keys
sorted, the stream flag, a truncation's count, an item's id, accounting and provider data and
a tool's wire name left out, call ids and every UUID numbered by first appearance, RFC 3339
times replaced, a JSON document inside a string compared as JSON. It is matched against the
origin's successful exchanges of the same definition not yet answered from, oldest first; the
row's `tolerate` (`instructions`, `tools`, `model`, `options`) leaves those parts out of the
match against an exchange the origin made up to and including `through` (an origin position,
default the fork's: the exchanges its counterpart actor's steps there name), so a replay from
an earlier point onto a changed prompt is answered from the record up to the point under test
and goes live at its first call past it. Left at its default, `through` changes nothing a reader
can see on a fork that is then fed later turns: the exchanges up to the fork's position belong to
turns the fork copies rather than re-runs, so the leniency reaches none of its calls; it matters
on a replay from an earlier point with `through` given. A match answers with the recorded response and usage
at zero cost (`domain.CostReplayed`: priced, nothing spent); the fork's own exchange is marked
`replayed` with `replay_of`, which is how a later activation knows that record is spent. The
first miss is the **branch point**: the turn stages a `replay_branched` fact
(`domain.ReplayBranch`: the actor, its definition, epoch and call, the nearest recorded
request (the fewest differing parts, oldest first) and which parts differed, the first
differing item), commits it with the step that journals the call, and shows it on a root's
outbox; from then on every call of the session is live (a later activation reads the fact).
With the row's `strict` the call is refused instead and the turn ends the session: the fact,
an outcome `{status: failed, end_reason: replay_branched}` from the `EntryAgent`, and a
terminate to every live root. A session's view fills `params.fork.branch` from the fact (the
fork is written before its branch is found; the fact is the record), with its position. A
recorded tool answers an external tool's call whose name and arguments match a call in the
agent's journal with that result (the handler's, `arbor.handled`, which `after` runs over
again; a `fork_replayed {agent_id, tool, call_id, origin_call_id}` fact), runs an unrecorded
read-only call live, holds an unrecorded client tool's call for the client as any session
does (the platform never runs a client tool, so there is nothing to keep from running; in a
replay its answer is the origin's, fed; 2026-11-11), and refuses any other; in a replay it also serves what the origin's
counterpart actor (the same place in its forest, `domain.ForestPlaces`) recorded past the fork
point, so a replay from the start finds the results its copy did not carry (an archived
origin's are in its archive file and are not read). `recorded` on a module method or an http
host (an answer from the origin's recorded host calls) is not built.

A fork copies the messages that arrived at or before its position, so a replay needs the
origin's later inputs: `POST /v1/apps/{app}/sessions/{id}/replay/next` (`usecase.FeedReplay`,
operators, `sessions:read_all`) looks at the fork and, when it is at rest (every message to
a live actor consumed, every actor's newest step final), posts the next of the origin's
inputs from outside after the fork point (its posted user messages and client events, read
from its archive when it is archived), with the origin's kind and payload, to the fork's
actor standing where the origin's did (definition, name and instance key under its parent's
place). The fork's own posts after its position count as fed. The inputs, in the origin's
order, are also a held call's answer and a participant's join (defect pass Q4, 2026-11-08):
an answer (a client event of subtype `call_answer`, or the older `approval`) goes to the
fork's corresponding held call, the one at the same place among the actor's held calls as
its ledger's `call_waiting` rows show them (the fork's call ids are its own); a join
(`participant_joined`) is a join of the same subject in the same role. The places are among
the calls that wait on the outside, of whatever kind (2026-11-11: held calls of two kinds,
a client tool's then an approval, did not replay): a call that waits on an actor of the
session (a workspace's call, its `call_waiting` correlated to the workspace actor, which
answers it through the coding service) is the session's own, its answer neither fed from
the origin nor counted as fed in the fork, whose own workspace answers its own call (a push
a person approves and its workspace then does keeps its place for the person's answer); and
an origin's call the fork answered from the record (its `fork_replayed` names the origin's
call; never held in the fork) has no place, its answer passed, spent by the record (unless
the fork had been fed it before the record spent the call). Between two inputs the origin's clock moved by a gap,
and the fork's clock spends the same gap before the next input (**a replay's clock**,
2026-11-10, replacing RT's matching of the fork's timer to the origin's): the gap is read off
the origin's ledger times, from the row at the fork point to the first input after it, from
one input to the next, and after the last input until the origin's last row of its own (the
fork fact a fork leaves on it, and a fork's or an import's bookkeeping, aside). Once the fork
is at rest, what is left of the gap is the gap less the fork's real time since the input it
was last fed (the fed row's time; since the fork's creation before the first) and less what
its clock was advanced since then (its own `clock_advanced` facts past that row's position).
While the fork's earliest message not yet due (unconsumed, to a live actor whose wake policy
acts on it) is due within what is left, the replay advances the fork's clock to it
(`Sessions.AdvanceClock`, §2.11, the distance rounded up to a millisecond) and answers; the
next look, once the fork has taken it and rests again, spends the rest, so two timers in one
gap fire in due order, one advance each. Then it feeds the next input (after the last, it is
done). A timer the candidate set differently fires or not as it would have in the origin's
time: at half the origin's delay it fires, earlier; at double it does not fire before the next
input; none, nothing fires and the replay goes on. Nothing corresponds a fork's timer to an
origin's, so there is no divergence to record. A replay that cannot match an input (no such
call, a join the fork refuses) stops with its reason (`stopped`; a quality replay ends
`replay: <why>`, `quality.EndReplay`), never silently. The fork is at rest at `now` when every
message due by `now` to a live actor is consumed (a message not yet due, of any kind, is set
aside: `usecase.AtRest`). It answers `{fed: {pos, entry, agent, kind, payload}, left, at_rest,
done, branch, stopped?, advanced_ms?, timers?}` (`advanced_ms` and `timers`: its own
`clock_advanced` facts summed, how far the replay moved the fork's clock and how many messages
that made due; a quality cell and each repeat keep the same): done when nothing is left and the
fork rests, the fork has closed, a strict replay branched, or it stopped. Left out: a fork
copies its origin's pending timers with their stored dues, which are the origin's absolute
times, so one the origin set before the fork point is due by the fork's real time since the
origin's, not since the fork's creation.

**Compare.** `GET /v1/admin/sessions/{id}/compare?with=<other>&from=<pos>&from_b=<pos>`
(`usecase.CompareSessions`, operators, `admin:read`, and a ledger reader of each side,
`Caller.ReadsLedger`: `admin:read` alone is 403) sets two sessions' ledgers side by side:
each side's steps from `from` (default: the fork point when one is the other's fork, where
the fork's side is its own rows and its copies past `from`; else the start; `from_b`,
`CompareQuery.FromB`, reads B from a point of its own when neither is the other's fork, as
a quality run compares two replays imported from one prefix and the console's cell view
links to it), aligned by actor
definition and order (the n-th step of a definition's actors against the n-th), each judged
by the four slots a step commits in canonical form: the messages it consumed, its recorded
calls and results, what its write sent (a withdrawal among it, `withdrawn wake ...`; a
fork's own bookkeeping, `fork_replayed`, `replay_branched`, aside), and the state's hash. The runtime keeps that hash as a note on
every step that writes the state (`domain.StateNoteAfter`, `arbor.state`: `{sha256, before?}`,
the hash it became and the hash the actor had, so whether a step changed its state is read
off the step), and, the same way, the labels a step set (`domain.LabelsNote`, `arbor.labels`:
the session row keeps only each label's latest value; an eval's `label_set` reads the note,
2026-11-08) and the bindings it wrote (`domain.BoundNote`, `arbor.bound`: `[{binding,
address, actor, types?, op}]`, computed at the commit from the step's own spawns and
subscriptions, which are every binding a commit writes). A step's notes are the runtime's
record of what the step did, computed when it is written so that no read rebuilds it; a
resource module records its own as a fact on the call that did it (the memory module's
`memory.note` `{key, op, scope}`, never the note's text).

**A step that made no progress** carries the note `arbor.no_progress` `{reason}`
(`domain.NoProgressNote`). Any behavior may stamp it on a step that adds nothing the turn can
build on; the loop does on the step that journals an empty completion
(`reason: empty_completion`). A crash's marker step (the step whose `turn_crashed` event says
`recorded: crash`) is no progress by what it is, read back from the actor's own ledger
(`domain.CrashMarkerOf`), and carries no note. The runtime knows only that the step made no
progress, never why, nor that a model was involved. Its
reading is `domain.FailuresSince` and `domain.RetryAttemptSince`: a turn's failures, for
`lifetime.max_retries` and for the retry wake's attempt, are counted since the last step of
the open turn without the note, however many epochs the failures took. A turn that keeps
moving (a tool step, a reply's step between its failures) is not parked by their total; one
that moves nowhere (an always-empty model, an always-unavailable one, the two together) parks
after `max_retries` failures and then spends its `retry_wakes`. `FailedTurns` stays the
store's total of resumed epochs and the park no longer reads it. The park's reason names a
crash the person can read at once: "the model returned empty completions; crashed 3 times;
no retries left (lifetime.max_retries = 3)".

**A step that consumed a retry wake** carries the note `arbor.retry` `{attempt}`
(`domain.RetryNote`), the wake's attempt, written by the runtime. The next attempt is one more
than the highest one consumed since the turn's last progressing step, and the wake itself is
gone from the inbox once a step consumes it, so a later epoch of the same turn finds the
attempt only on that step.

**State by its hash** (2026-11-10). The actor row keeps only the newest state; a step keeps
the document it left once per distinct hash, in the session's home in the blob store beside
the exchange records: a step whose hash differs from the actor's previous one puts the
state's canonical JSON (`domain.StateDocument`, media type
`application/vnd.arbor.state+json`, created by `arbor.state`) under `domain.StateRef(hash)`
(`art_<sha256>`, the ArtifactStore's own content address) before its commit, and the
turn's first such put also keeps the state the turn was claimed with (an open's, a
spawn's, a fork's or an import's, which no step wrote). One state write is one blob put of
the document (a file on `store/localfs`, an object on S3; nothing on the kernel's store),
none for a step that writes the state it had. A put that fails is logged and the step
commits with its hash alone (the blob store down never fails a turn, as an exchange record
is lost and never the turn); the actor's next state change keeps the lost one as its
before. A commit lost after the put leaves a document no step names, harmless and removed
with the home. The step's drawer gives any step's document, its before's and the merge
patch between them (`usecase.StateDocs`, `jsonmerge.Diff`; no diff past 256 KiB on either
side); an archive carries the documents its steps name (format 17), an import restores
them, a fork reads its origin's (its own home first), a purge removes them with the home. It answers both sides (revision, status, replay,
steps, spend over the steps compared), the rows with the slots that differ (`missing` when a
side has no step), the first differing row and a replay's branch point. An archived side is
read from its archive file.

The reading is one piece of code, `domain.CanonicalSteps(snapshot, keep)` (with
`domain.PastPoint`, the rule that keeps a side's rows past a position, a fork's by its
origin's positions): each step's slots as parts (a consumed message's kind, sender and
payload; a recorded call's name and arguments, a result, a reply's text; a sent row's
entry, kind, target or audience and payload; the state's hash), each a rendering and a
value (`Canonical.Form`: the rendering as a decoded value, ids numbered alike), with the
step's meter. Compare renders its slot lines from it; an eval's checks
(`module/quality/check`, `docs/2026-10-21-design-eval.md` §7) match its parts, so a check and a
compare agree on what a step did.

The CLI: `arbor session fork --session --at [--revision | --label] [--replay]
[--intercept <cutpoint>=<mode>[:<json>]]... [--intercepts <file|->] [--tolerate parts]
[--through pos] [--strict] [--seed N] [--overlay <file|->] [--prompt <id>=<file>]
[--until-steps N]` (an `--intercept` row's JSON is a stub's value, a fault's `{kind, retryable,
message, after, every}` or a fuzz's `{invalid}`; `--intercepts` a JSON array of rows, the flags'
rows added to it; `--tolerate`, `--through` and `--strict` go on the model's recorded row;
`--overlay` a JSON object of the configuration's flat keys; `--prompt` gives one declared
prompt's text as `prompt.<id>: {text}` over it)
(was `arbor admin session fork`), `arbor session replay --session [--revision | --label]
[--at] [--intercept ...] [--tolerate] [--through] [--strict] [--seed] [--json]` (a replay fork
with the model's row recorded, fed until it rests or branches, then the branch point and the
compare summary) and `arbor session compare --session --with [--from] [--json]`. The console:
the fork modal takes a revision or a label, a replay, a small intercepts list (a cutpoint, a
mode, a value; the model's row there by default, strict and from-the-start on its recorded
mode), an overlaid prompt (one the session pinned, by its declared id, with its text) and an
until's steps beside the position; the compare page (`/sessions/{id}/compare/{other}`) shows both sides
from the fork point with their spend, the first difference and the branch point, linked from a
fork's session page and the fork modal's result.

### 2.13 A session's ends: archive, purge and retention

A session has three ends, in order (docs/2026-10-04-design-archive.md): **closed** (everything in
the kernel's tables), **archived** (its row, and one archive file in its home in the
blob store) and **purged** (nothing). Archiving is the default end; purging is always
explicit (an operator, or an app's `purge_after`).

`Sessions.ArchiveSession(session, record)` archives a closed session in one transaction
per store (Postgres: `archive_session`): the session must be closed
(`conflict.session_open`) and its ledger head still the position its archive was read
at (`record.Head`; a late write, such as a module's `module_failed` fact, moved it:
`conflict.archive_stale`); every row it owns but its own goes, as a purge removes them,
and the row becomes `archived` with its archive record (`Session.Archive`: the file's
ref, size, head and time). Archiving again with the same ref is a no-op, with another
`conflict.session_archived`. An archived session refuses every write that names it with
`conflict.session_archived` (a post to one of its former actors, a participant joining,
leaving or identified, a fact, caps, a terminate, an instance, a fork of it); its reads
answer as for a session with no rows, its row aside, which keeps its labels and
participants, so every filter still finds it.

The archive file (package `archive`) is gzip-compressed JSON Lines, streamed: a header
(the format, its version, the origin's definition, the session row, the head it was read
at), every actor as it ended, every binding, the whole ledger in position order (the rows
`LedgerSince` returns), each actor's own ledger (`index` lines, `domain.ActorIndexRow`:
which rows each actor's steps wrote, at which index, which the ledger's rows do not say),
the session's exchange with the outside (the rows `OutsideSince` returns: an emit's
audience and stream are not in the ledger's rows), and one line per module the app used
(`Module.SessionExport`). The header's definition (`archive.Definition`) is the origin's
pin by reference: its build digest, app, release and revision, what an import runs and
checks a revision against; a session row that leaves its definition out (a transcript
written outside) reads it from there. A reader refuses a version it does not know.
This node reads version 23 (`archive.Version`, whose comment lists what each version
added; 21: a step row's session step, an actor row's two session steps, an outbox row's
uncarried mark), and a transcript written outside carries 21 in its header like any
archive. An import of a file of another version is refused, `req.invalid.archive`, and a
session's stored archive of another version answers `conflict.archive_outdated` (the
session is purged). A golden file pins the format. Blobs are not copied: they stay in the session's home, beside the file, until the
purge.

`usecase.ArchiveSession` works in an order a second call can finish: the session must
be closed, and the modules done with it (`module.SessionDrainer`: an outbound target
still delivering refuses, retryably, `conflict.outbound_undelivered`, unless the
operator forces it, `?force=true` or `--force`, and the module drops what it owes on its
cursor log, `module.SessionDropper`); it is read whole (`SessionSnapshot`); each module exports what it keeps (a
failure stops here); the file is written (content-addressed); the ephemeral keys are
removed and an archive file of an earlier attempt is removed (a failure stops here, the
session still closed, so the retention sweep's next pass archives it again); the kernel
archives it, and a stale archive is read again, a few times (the archive owes each module
its `session_deleted` in the same transaction); then the owed calls are made
(`SessionDeleted`) and the keys are removed once more, best effort, for a delivery in
flight. Nothing that can fail for good is left after the archive commits. An archived session's ledger
and outbox reads (`ReadLedger`, `ReadOutbox`), its session view and costs (`GetSession`,
`ReadCosts`: the actors as they ended, with their meters) and a root found by name
(`roots.get`, `Roots.FindRoot`) are served from its file, in the same shape, paging and
access rules (slower than a live read); the waiting-calls list answers from the file's actors (none is live, so it is empty); participants and a blob or model exchange
read as before (the row and the blobs stay); a live tail is refused `conflict.session_archived`; the in-memory
logs are the node's, not the session's rows; `GET /v1/admin/sessions/{id}/archive` (`admin:read`,
and a ledger reader, `Caller.ReadsLedger`: the file is the ledger whole) downloads the file (`usecase.ArchiveFile`): an archived session's as stored, any other
session's (running or closed) written now from the session read whole, as the archive
reads it, and stored nowhere; `?head=<pos>` cuts it at that position, the end of a write
(`domain.Archive.Prefix`; `req.invalid.params` with the nearest write ends otherwise): a
case's prefix. `arbor session archive --session <id> [--at <pos>] -o <file|->` writes it
to a file.

`Sessions.DeleteSession(session)` purges a closed or archived session in one
transaction per store (Postgres: `delete_session`): the session row with its
participants, its actors, their inbox messages, steps, own ledgers and outbox rows, its
kernel facts, its bindings with their positions, and a fork's record of its rows'
origin positions. Nothing of another session is touched: a fork and its origin are
separate sessions, and a fork whose origin is purged keeps its `ForkedFrom`, naming a
session that reads `not_found`. A session that is neither closed nor archived is
refused with `conflict.session_open` (terminate it first) and nothing is removed; no
such session answers `purged: false`, so a second call is a no-op.

The purge use case (`usecase.PurgeSession`) works in an order a second call can finish:
the session must be closed or archived, and the modules done with it (as the archive
asks); its spend is recorded (a failure stops here
with nothing removed); its ephemeral keys are removed whatever its state
(`domain.SessionKeys`: the event stream and, per actor, the outbox and delta streams,
the context cache and the scratch, an archived session's actors read from its archive
file; a failure stops here with nothing removed); the
kernel removes its rows, owing each module the session's app uses its
`session_deleted` in the same transaction; the owed calls are made (`SessionDeleted`);
its spans and log records leave the node's trace store (`PurgeSession.Traces`, the trace
write side's `EraseSession`: the fleet's shared store and the node's own memory); then
its home leaves the blob store (exchanges, large tool results, uploads, the artifacts
module's content, the archive file). A blob failure is returned after the session is
gone, and the next call removes the blobs. A trace erase that fails fails nothing:
telemetry has no owed row to retry from, so the answer says so (`traces_erased: false`,
`traces_error`) and the next call, which finds no session, erases them. An archived session whose stored file is another
version of the format than this node reads (`conflict.archive_outdated` elsewhere) is purged all the same: its actors' ids
are read from the file by any version's reader (`archive.ActorIDs`) and their keys removed; when even that fails the purge
goes on and says which keys stay (`keys_error`, and `keys_kept` in an erase by partition). Right after the
purge the host makes the owed calls, `session_purged` among them, and the answer carries each purger's outcome
(`PurgeSessionResult.Modules`, served as the optional `modules` field: `[{module, ok, error?, kept?}]`, in name
order, absent when no module took the call or the session was already gone). A failed entry is a warning on a purge
that succeeded: the call stays owed and the node's sweep makes it again. The quality module drops the session's
grades as a live session, its matches, its follow and the probe runs of it (the grades a run took of a replay are
the run's own and stay). A case cut from the session is a deliberate copy that outlives a purge, removed by
deleting the case or erasing its partition: the cases stay with their prefix files, runs and replays, and the
module's entry names them (`module.PurgeKeeper`, `kept: {what, count, ids, remove}`), so an operator who purged to
remove content sees that copies remain and where; the schedules module clears the session id and error text from its firing log and keeps
the firings and runs themselves; the connections module removes the flows in progress and the held calls that
name the session, never a holder's authorization. A module's failed
`SessionDeleted` is logged on its `arbor.module.session_deleted` span and stays owed in
the store, made again on every sweep by any node, even one started after the node that
purged stopped; it is not recorded as `module_failed`, since the session's ledger is
gone.

Both are an operator's: `POST /v1/admin/sessions/{id}/archive` (`admin:write`,
answering `{session_id, archived, archive}`) and `arbor admin session archive --session
<id>`; `DELETE /v1/admin/sessions/{id}` (`admin:write`, answering `{session_id, purged,
blobs, keys, traces_erased, traces_error?, keys_error?, modules?}`), `arbor admin session purge --session <id> --yes`, and the console's Delete on
a closed session. `DELETE /v1/apps/{app}/sessions/{id}` is the participant's terminate, not a
purge. The console's session list filters by status, `archived` among them.

**Erase by partition** (built 2026-11-09, `usecase.ErasePartition`): a partition is the
tenant (`docs/2026-11-07-design-placement.md` §5), and erasing one removes it whole. Every session
of the partition, archived ones and replays included, is listed first, and so is every
import of its archives: an import is in no partition (§2.13 "Import"), but its rows are a
copy of the partition's ledger, so the erase finds it by the origin the import recorded
(`Session.OriginApp`, `OriginPartition`; `SessionFilter.OriginApp`, `OriginPartition`,
served by the partial index `session_origin_idx` on every store), a quality replay of a
case among them. Before that listing the modules end their own work in the partition (`module.PartitionQuiescer`: the quality module cancels the runs whose cases or probes hold the partition's content, or are fresh starts opened in it, and waits for them to settle), so a replay a run still holds does not refuse the erase. One that has not ended refuses the erase (`409 conflict.partition_running`,
a detail per running session, an import's included), with nothing removed. Then each is
purged through `PurgeSession` as above (its spend
recorded, its keys, rows, modules' session state, blobs and archive file), and each
resource module that keeps state across a partition (`module.PartitionDeleter`: the
memory module's partition notes, the artifacts module's partition instances and their
content, the quality module's cases, runs and grades, the connections module's statuses) removes it. The app's own notes and artifacts and every other partition stay. A
failure part way returns, and erasing again finishes it (the purged sessions are gone,
the modules' deletes are idempotent). It is an operator's: `POST
/v1/admin/apps/{app}/partitions/{key}/erase` (`admin:write`, answering `{app,
partition, sessions, imported_sessions?, blobs, secrets?, traces_kept?, keys_kept?, schedules_paused?,
schedules_already_paused?, module_failures?, complete}`, the two schedule fields each a list of `{app, name}` and `module_failures` a list of `{session, module, error}` (a module's purge call that failed for a purged session, or could not be confirmed, the module then `lifecycle`: it stays owed and the node's sweep makes it again on its own), `complete` always present, `false` when any purge call is in `module_failures` (the answer is 200 with the body, and `arbor admin partition erase` prints it and exits 6, so a pipeline does not take it for a clean success):
`sessions` are the partition's own and `imported_sessions` the imports of its archives,
purged with them; logged as `partition erased` with the app, the partition and the caller) and `arbor admin partition erase <app> <partition> --yes`. Before its first
listing the erase marks the partition erasing (`Sessions.MarkPartitionErasing`: its own row,
`{app, partition, until}`, never on the session) and clears the mark when it ends, on every
path, an error's included. While the mark stands `CreateSession` refuses an open into the
partition in the write that stores its row, on every store (memory's lock, SQLite's single
writer, Postgres's `create_session` after a shared advisory lock the mark's exclusive one
waits for): `409 conflict.partition_erasing`, retryable, the detail `partition` naming it. The
refusal is judged against the open's own `created_at`, so the store reads no clock. The mark
holds `usecase.ErasingMarkFor` (five minutes), sized for a crashed erase and renewed before
every listing, every purge and each module and secret step, so a long erase never outlives
it. A crashed erase leaves a mark that lapses at its `until`: opens are admitted again, what
it purged stays purged, and erasing again finishes the job. After the purges the
partition is still listed again until a listing finds nothing, a belt now: a session written
before the mark was set is purged too (one still running then refuses as above; one that keeps
coming refuses `409 conflict.partition_opening`); an open that would be written after the last
listing is refused by the mark. A router (`store/routed`) sends the mark to every handle, since
it holds no placer. An import of the partition's archive made after the last listing is not
stopped by the mark (an import is in no partition, so it takes none), and a later erase finds
it.

**Import** (2026-10-21; `docs/2026-10-21-design-eval.md` §5.5) is the inverse of archive: an
archive file becomes a new session on any node, at the archive's head, so a case's
prefix is a forkable session on a node that never had its origin (a CI node), and a
transcript from outside, written in the archive's shape, is one too. One shape, not a
second format: what an archive holds is what an import writes. A transcript from outside
may leave out what the kernel computes, and the import derives it: each actor's own
ledger (the `index` lines, `domain.DeriveActorIndex`), and the session's step numbers
(no step row carries `session_step`, no actor row its two session steps). The steps up to
the head are then numbered 1..k in position order, a step row whose meter has no `steps`
counts its one, and the session's counter is k. A file whose steps carry numbers is held
to them (1..k in position order, its counter at least k, its actors' fields matching on a
whole file), and one where some steps carry a number and some do not is refused, both
`req.invalid.archive` naming the step.

`Sessions.ImportSession(cmd, now)` writes it in one transaction per store (Postgres:
`import_session`, over rows planned in Go at positions drawn from `ledger_pos`). The rows
are `domain.PlanImport`'s, which is `domain.PlanFork` over the archive's rows
(`domain.ForkSourceOf`: the messages and their consumptions, the steps, the outbox rows,
the facts, the actors and bindings as they ended, the index, the write ends the entries
mark and the head): the rows a fork at the head would copy, under fresh ids (every
actor's, every binding's, re-keyed in every column and inside every document as a fork
re-keys them), at fresh positions in the archive's order. What makes it an import: no
`ForkedFrom` (no origin on this node), no partition (the archive's is its node's, recorded
as the import's *origin* instead: `Session.OriginApp` and `OriginPartition`, the archive's
session row's, or, for an import of an import, the first origin's, which its archive's row
carries; nothing is recorded for an archive that names no partition, a transcript from
outside; a fork of an import keeps them), no
rekey-on-read and no origin positions (the plan's re-keyed bytes are stored as the
session's own ledger blobs), the kind the command names (never the archive's), the
command's labels over the archive's, and an `imported` fact (`{digest, head}`) as its
first row where a fork has its `forked` one; nothing is written anywhere else. A session,
actor or binding id that exists is `conflict.duplicate`; a head that ends no write of the
archive is `req.invalid.params` with the nearest. What an archive does not keep reads as
its default: a message is due at its arrival (a timer pending at the head is due at once),
a binding's delivery reads as a message its source sent, an inbox drained at a close as
drained. A transcript with no `index` lines gets each actor's own ledger derived from the
rows (`domain.DeriveActorIndex`: per step its consumptions, the step, then what its actor
wrote after it in the same write, a message that repeats one of its outbox entries or facts
being a binding's delivery, and a bounce its close wrote and a child's `child_event` after
its closing step, with that event's delivery, being the kernel's, indexed to no one: defect
pass P8); an archive
the node wrote carries the kernel's own.

`usecase.ImportSession` (`ImportSessionCmd {App, File, Kind, Revision, Label, Overlay,
Until, Intercepts, Seed, Scenario, Labels}`) reads the file (`req.invalid.archive`: not an
archive this node reads, no head, no definition) and runs the archived pin by default:
the session row's definition as the file holds it, which needs the build's code on the
node (`domain.CodeSource` by digest: `not_found.build`, the digest in the detail; an
archive of another app runs only on a revision named). With a revision or a label it pins
that revision of the app as a fork onto one is (`PinFork`) and runs the fork's check over
the archive's actors (`forkCompatible`: `conflict.fork_incompatible`, the same details).
It carries what a fork carries, admitted as a fork and an open are: a live import is a
`--dev` node's (`auth.forbidden` otherwise), a replay is admitted anywhere; the overlay goes
over the revision's document (the named one, else the archive's own, its pins kept) after the check; the until's stop is at the archive's steps plus N; the
intercepts are checked as a fresh replay's (`recorded` is a fork's: there is no origin to
answer from); labels must be the definition's. `params.import = {digest, head, at,
origin_session?, revision?, label?, replay?, overlay?, until?}` records where it came from
(`origin_session` the first origin's session id, a fact for the reader that nothing filters on) (`at` is the time
of the archive's entry at its head), in place of the archive's own `params.fork` and
`params.import` (an imported fork is no fork here), with the table, seed and scenario
beside it; a caller's params may not set it. The importing subject replaces every subject
grant; the session has no participant of the archive's (as a fork has none of its
origin's).

The modules: each owed `session_imported` call (`LifecycleCall.Export`, one per module the
app uses, written in the import's transaction, with the archive's origin, its head and the
renames) carries what that module exported into the archive, kept byte for byte. A module
that keeps something per session implements `module.SessionImporter`
(`SessionImported(ctx, s, from, export, actors)`): the memory module writes the export's
session notes to the imported session (owners renamed; the versions start again), the
artifacts module its versions under the imported session's key (an agent-private
instance under its renamed actor's, numbers kept) with the content copied from the
archived session's home where the node holds it (an archive keeps no content, so on
another node a version's content reads `not_found`); outbound and schedules keep nothing
per session and are not called. The host makes the calls once the session stands
(`Lifecycle.Imported`), as it makes a fork's.

`POST /v1/apps/{app}/sessions/import?options=<json>` (operators, `sessions:read_all`, as
the fork route) takes the file as the body (`application/gzip` or the archive's own type),
the options `{replay?, revision? | label?, overlay?, until?, intercepts?, seed?, scenario?,
labels?}` as JSON in the query, and answers 201 with the session view (its `imported`
says where it came from) and `agents` (archived id to new id). `arbor session import
--app <app> <file|-> [--replay] [--revision n | --label l] [--intercept ...] [--intercepts
file|-] [--seed n] [--scenario s] [--overlay file|-] [--prompt id=file] [--until-steps
n]` sends it.

**Retention** is the app's live settings `app.retention.archive_after` and
`app.retention.purge_after` (a duration or `"never"`: `archive_after` absent or `""` is `domain.DefaultArchiveAfter`, 14 days; `purge_after` absent, `""` or `"never"` keeps archives for good; a bare `0` and a negative duration are refused),
read on every pass, never pinned. On every sweep the node runs `usecase.ApplyRetention`:
for each app, the sessions closed before now minus `archive_after` (`FindSessions` with
`ClosedBefore`, 100 per app per pass) are archived through `ArchiveSession`, and the
sessions archived before now minus `purge_after` (`ArchivedBefore`) are purged through
`PurgeSession`; one session's failure does not stop the others, and the next sweep
tries again.

**Not yet built**

- Caps wider than a session (a partition, an app), which need a counter shared
  between sessions.
- A kernel-level wait on several things; waiting is the behavior's (the loop passes).
- Spans for the claim and the commit; the runtime's spans are the turn, the step and
  the stream delivery (§7).

#### The consistency checker

The node checks its own rows against each other (`usecase.ConsistencyCheck`; the design and its rulings are
`docs/2026-12-16-design-consistency-checker.md`). It reads and reports and changes nothing: `GET /v1/admin/check`
(`arbor admin check run`, `admin:read`) sweeps, and `POST /v1/admin/check/residue` (`arbor admin check residue`,
`admin:read`, a POST only because an erase's ids do not fit a query string) looks again for what an erase or a purge
answered it removed.

The sweep covers the **closed and archived** sessions, which nothing writes, so one read of each is a fixed point; the
live ones are listed in `skipped`, never as findings. A closed session is read in snapshots of the ledger
(`Ledger.SessionSnapshot`, one read transaction each) a page at a time, and an archived one through its archive file
(`domain.SnapshotOfArchive`, the one adapter the archive's round trip test reads through too). What it checks:

- **positions** (`position`): the ledger's positions increase and none is past the head, a step consumed only rows
  before it, the session step numbers are dense, an actor's close and a binding's delivery are not past the head, an
  archive's head is the session row's;
- **counters** (`counter`): an actor's turn count, last session step and meter, and the session's meter, are what the
  steps in the ledger add up to (`domain.CheckSnapshot`);
- **blobs** (`blob`): the state documents the steps' notes name are in the blob store, looked for in the session's home
  and, for a fork, its origins' (as a read of the state is: an origin purged since took its documents with it, which
  is no defect); a missing one is a `warn`, since a failed put is lost and never the step; an archived session's
  archive file missing is an `error`;
- **orphans** (`orphan`): the rows a resource module keeps for a session the kernel does not have, by the module's
  own sweep (`module.SessionChecker`: the outbound module's cursors, the schedules' firings and runs, the quality
  module's follows), each asked twice before it is believed; a session that still owes a lifecycle call is not an orphan (a
  purge or an open mid-way: the stale check judges the retry), and an outbound cursor younger than an hour is a `warn`
  (a session open writes the module before the kernel); a finding names the app its row names, and a run scoped by `--app`
  leaves out another app's and demotes to `warn` one whose row names none (`--partition` scopes the sessions and the stale
  calls, not a module's own sweep); a module that cannot be reached (a retryable error) fails the call, and the cursor the caller holds resumes at the same module; one that fails for good is an `error` finding (`orphan.module_failed`, and `residue.module_failed` for a residue check), so a check that could not run never exits 0; a module says what it did not look at in `skipped` (the quality module's residue check needs the app: `arbor admin check residue` without `--app` says "quality: not checked, the answer names no app");
- **stale** (`stale`): an owed lifecycle call last attempted more than an hour ago and still owed. The owed calls have no
  creation time, so a call never attempted is not aged; the phase has its own cursor position (`stale_pos`, how many of the
  list it has read) and is done only when the list was read to its end, so a paged sweep
  finishes it across calls and a backlog of fresh calls does not hide the stale ones past it. Every row it reads counts against the budget (the list is read again from its start each call, so a call may exceed its budget by the rows before its place), and one sweep examines at most 5,000 owed calls, saying so in `skipped`.

A call reads at most `limit` rows (default 5000, at most 50000) and answers `next`, a cursor that carries where the
sweep stands, the session in hand and the running sums its counters need; a session whose head moved between two calls
starts again and is named in `skipped`. The cursor is bounded: it is the JSON of the sweep's place deflated behind a version byte (version 3; a cursor of another version, one that does not decode or inflate, or one that inflates past 64 KiB is `req.invalid.params`, field `after`), under 4 KB encoded (`usecase.MaxCheckCursorBytes`) at the worst realistic meters with at most 13 actors' running sums, so a session with more actors is read again from the start of its ledger once per batch of 13 (`domain.CheckAcc.Round`: each actor is folded in one round only, positions and blobs are judged in the first, the session's meter is the sum over the rounds) and `skipped` says so. A session whose cursor would still pass the bound is skipped from there, with a `position.cursor_oversize` finding (`warn`) and a `skipped` entry, and the sweep goes on. One check runs at a time on a node (`409 conflict.check_running`, retryable):
the lock is held per call, never per sweep, so two operators paging interleave. The residue check is paged by the same budget (`limit`, and `after` the cursor, in the POST body: the caller sends the whole
list of sessions, up to 200,000, every call, and the cursor refuses another list) and holds the node's lock for one page;
`arbor admin check residue` follows the cursors to the end, and a module's `skipped` entry may repeat per page. It looks, for each session an
answer names, for its row, its blobs, its session-level ephemeral keys, an owed call other than the purge-only one and
what each module still keeps; a purge's answer names its actors (`actors`), so their per-actor keys are looked for too,
but **an erase's answer names none** (the list is unbounded), so the per-actor ephemeral keys of an erased partition's
sessions are not checked: they expire (the outbox and delta streams an hour after their last write) and `keys_kept`
already reports a failed delete. The answer says so in `skipped`. The findings carry a severity, `error` or `warn`, and
`arbor admin check` exits 1 on any error. The stress harness has the same checks as an opt-in invariant
(`stress.ConsistencyInvariant`, `Budget.Consistency`), off in the nightly until it is switched on, and `arbortest.SweepConsistency` runs the sweep over a
test node.

### 2.14 Stress tests

The contract suite scripts one interleaving per scenario; the stress test
(`domain/coordtest/stress`) checks the kernel under random ones. A seeded generator
drives a small world (two open sessions, up to twelve actors, depth four, two nodes):
posts, claims and polls, commits by the claim's holder with random payloads (consume,
record, timers, sends to parent, children and granted addresses, emits to every kind
of audience, facts, spawns with caps and bindings, terminates, subscriptions, labels,
meter, state, projection, status), refused attempts (a stale epoch or holder, a step
out of order, a send or subscription to an address not held, a bad transition, a
duplicate spawn, a malformed send, a send to a child ahead of its spawn, a consume of
a message not due or already consumed, a stale release, deleting an open session, a fork inside a write or past the ledger, invalid
caps, a present subject joining), releases, renewals, crashes, time passing (leases
running out, timers falling due, claims at a lease's edge), terminate, kill, end,
sweep, archive (at the head read, at a head a late fact moved, of an open session),
writes to an archived session, purge, fork (at a write's end the ledger read marks), caps, participants joining, leaving and
identifying, the stream's backlog and delivery mark, facts appended outside a step,
the module host's delivery of the owed lifecycle calls (list, acknowledge, acknowledge
again); every end of a session whose app uses modules has each module's call owed or
acknowledged (`LifecycleCallsOwedOrAcked`); and no closed actor holds a message another
actor's step sent that no turn consumed and no bounce covers, unless its sender closed
first (`NothingSentIsLostAtAClose`, §2.2 "The bounce"; some sends to children are due
later, so a close bounces what is not yet due).

- **Sequential, exact** (`stress.Sequential`): each operation runs on the store and on
  a reference model (`stress.Model`, plain Go state answering every read of the eight
  interfaces), and the results and everything observable are compared, positions by
  their place among the rows (a store's sequence skips), the kernel's own message ids
  by shape; every observation also reads the session whole (`SessionSnapshot`) and
  checks it agrees with the reads made one call at a time. The model keeps its own
  record of write ends (after each operation, the highest position it gave each
  session it wrote in; a fork's, its origin's up to the fork point), so every read
  compares the store's `fork_point` flags with it. Memory in the unit run;
  SQLite and Postgres under `integration`.
- **Concurrent, invariants** (`stress.Concurrent`): two nodes and three clients drive
  one store at once on a clock every call moves, and a follower reads every
  session's ledger by position a page at a time (each page one `SessionSnapshot`); at
  quiescence (a scheduler drained every due actor) the invariants hold, the lease and
  the fence hold over the call log, every page held each step's consumptions with it
  (`SnapshotIsWhole`), and what the follower accumulated is the ledger one read
  returns (`FollowerMissesNothing`). Two more sessions are ended under the race: an
  archiver terminates each, reads it whole and archives it at the head it read
  (reading again when a late write made the archive stale, sometimes a fact it
  appended itself between the read and the archive), and purges some archived and
  some closed ones, while the nodes, the clients and a racer keep committing,
  posting, joining, appending facts and forking them. Every write that succeeded on
  an archived session is in its archive, the rest were refused
  (`ArchiveHoldsEveryWrite`); what the follower read of it is a prefix of the archive
  (`ArchiveIsWhatAFollowerRead`); it keeps its own row alone, and once every other
  session is purged (and the owed lifecycle calls, which outlive their sessions, are
  made) no kernel table holds a row but the sessions' own
  (`ArchivedLeavesOnlyItsRow`); a purge leaves nothing. A module host lists and
  acknowledges owed calls throughout, and `LifecycleCallsOwedOrAcked` holds over the
  closed, forked, archived and purged sessions at quiescence.
- **Two real nodes** (`runtime` `TestStressTwoNodes`, `TestStressTwoNodesPostgres`): two
  `Node`s on one store, a random behavior (fails, panics, takes long, waits for an
  answer a client posts, spawns, takes turns of two steps, drains mid-step as the loop
  does and lets a terminate it is handed go as the loop does, closes when its claim
  finds it `closing`) and faults (a failed commit, lost notices, a failed claim,
  renewal or release, a node stopped mid-turn), with terminates that land mid-turn
  (from inside a running turn, from the driver, and the session's own at the end):
  every posted message consumed once, one actor's behavior never running twice at
  once on a node, no call recorded twice, nothing left due, and the invariants on the
  final state.

The invariants (`stress.Invariants`, `stress.Quiescent` and the run's own checks):
positions unique; a message consumed by at most one step and never due again; each
actor's ledger 1..head with no gap, received then recorded then sent within a
commit, and agreeing with its steps; one delivery per binding and matching entry past
its start, none for an entry it does not match; the meter the sum of the steps, the
subtree its own plus its children's, the session's its actors'; a cap threshold
firing once, by the commit that reached it; a stop holding the actor until an unpark
or a terminate; sends only to held addresses; an entry for one participant reaching
no other; a refused operation changing nothing; one lease holder at a time and no
commit landing outside its epoch; nothing due and nothing unfinished at quiescence;
nothing stuck closing at quiescence (`ClosingCloses`: no actor `closing` with nothing
due and no turn to finish, no session `running` or `closing` with every actor closed
(and at least one), none `closing` with an actor that is not closing, no child spawned
after its parent's terminate left open); a purged session leaving no row in any table
and touching no other; an archived session keeping its row alone and refusing every
write that names it; a fork taken only at a write's end, equal to its origin up to its
position (every row up to it copied, each keeping its `fork_point`), each copy closed
exactly when its origin had closed by that position, born closed with one outcome
exactly when it has a copy and every copy is closed, and leaving the origin as it was.

A failure prints the seed, the store and a shrunk trace, and writes the trace to
`ARBOR_STRESS_OUT` (default the temp dir; on a failure the nightly run puts the failing
lines and the log's tail in its summary and keeps the directory on the hyperv host for 30
days, `~/ci-kept/stress/`, the path in the summary, and uploads it as an artifact for 14 days
when the artifact storage allows). `ARBOR_STRESS_SEEDS=n` runs n seeds,
`ARBOR_STRESS_FIRST` sets the first, `ARBOR_STRESS_SEED=n` replays one,
`ARBOR_STRESS_TRACE=<file>` replays a written trace, `ARBOR_STRESS_OPS` and
`ARBOR_STRESS_SHRINK` bound a run and its shrinking, `ARBOR_STRESS_INVARIANTS_ONLY=1`
leaves the model out (what the invariants catch alone). Violations found and not yet
fixed are listed in `knownViolations` in `domain/coordtest/stress/known.go` (the generator steers clear of exactly
their triggers) and in `docs/tasks.md`; the list is empty. `.github/workflows/stress.yml` runs thousands of seeds and the
race-enabled suites three times shuffled, every night and by hand. The push job
(`ci.yml`) runs the unit suite with the race detector and the integration suite
without it: a merge is checked on the laptop first (`make gate`, `scripts/gate.sh`:
lint, unit with race, the SDK, the client, the console, the build, then the whole
integration suite under race when the change touches a store, a contract suite, the
SQL or `go.mod`, the root package's end-to-end scenarios when it touches any other Go,
SDK, seed or app code, and nothing more for documents, the console or the CLI alone;
`INTEGRATION=1` forces the whole suite), so the push job is the net after it, and the
race-enabled integration run is the night's.

**Mutation sweep.** The stress tests check the kernel; the sweep checks the tests. It
injects one small bug at a time (a flipped comparison, a changed number, a removed
statement, a removed branch or loop body) into each kernel file in
`mutation/targets.tsv` (the domain's step, fork, meter, binding and agent state, the
memory store's coordination store, the runtime's turn, node, dispatcher and policy),
runs that file's test command (a few packages, no `-race`, `-failfast`) and counts
the outcome. **Killed**: a test failed. **Timed out**: the tests ran past five times
the unmutated run, 30 to 90 seconds (a mutant that hangs; counts as caught). **Out of
memory**: the tests were killed for passing the memory or process bound (below); a mutant
that removes a loop's exit or a bound allocates without limit, and counts as caught.
**Survived**: every test passed, so either
the tests have a hole there or the mutant changes nothing anyone can observe (an
equivalent mutant, or a log line or an error text). **Not covered**: no test runs the
line (from a coverage profile of the same command). A mutant that does not compile is
dropped. The tool is `go-mutesting` (the maintained avito-tech fork, version pinned in
`mutation/TOOL`), built from `mutation/mutesting`, a small module of its own (the root
module does not see it) whose go.mod repeats that version (the workflow checks the two
agree) and replaces `zimmski/osutil` with a copy whose four `syscall.Dup2` calls are
`Dup3`, since `Dup2` does not exist on linux/arm64 and no osutil release avoids it
(`mutation/mutesting/osutil/README.md`); `mutation/exec.py` runs one mutant, `mutation/run.sh` one shard of a
sweep, `mutation/report.py` merges the shards. No model is involved.

Each mutant's tests run under a hard bound, because a runaway mutant on a hosted runner
(16 GB) takes the machine down before the timeout fires (the first run lost 6 of 16
shards that way, all four whose logs survive on `domain/fork.go`). On Linux with cgroup
v2 `run.sh` proves it can read a limit back from inside a systemd scope and then `exec.py`
runs each mutant in its own (`MemoryMax` 4096 MB, `MemorySwapMax=0`, `TasksMax` 4096,
`OOMPolicy=kill`): the kernel kills the whole scope at the bound, whatever the mutant
does. It tries, in order, a scope of the user's own manager (`MUT_BOUND=ucgroup`,
`systemd-run --user --scope`, no root: it needs lingering, `loginctl enable-linger`, the
user bus, and the memory controller delegated to the user's slice; a pids controller
not delegated is said and tolerated), then a scope of root's through passwordless sudo
(`cgroup`), then the watchdog (`watch`); its first line and the done file's
`bound_note` say which it got and why a better one was refused, and the report opens
with it. `MUT_BOUND` set by hand is not probed; `MUT_REQUIRE_BOUND` (e.g. `ucgroup
cgroup`) fails the shard before its first mutant when the bound got is not listed. A cgroup limit, not `ulimit -v`/`prlimit`, which cap address space: the Go runtime
reserves far more address space than it uses, so a limit low enough to stop a runaway
kills healthy test binaries, and one high enough does not stop it. Elsewhere (macOS, or
Linux with neither scope) there is no kernel bound: `exec.py` polls the command's process group
every 0.25 s and kills it above the same memory or 400 processes, best effort (a fast
allocator can pass the limit between polls), and `run.sh` says which applies on its first
line. `GOMAXPROCS` and `go -p` are 2, so one mutant's `go test` neither uses every core
nor compiles many packages at once; the baseline peak for the heaviest target is about
0.4 GB, 4 GB is ten times that. The timeout stays.

A shard that dies still counts. `results-N.jsonl` gets one line as each mutant finishes
and `done-N.tsv` one line as each file does, each shard hands them on whatever happens
(`if: always()`, with step and job timeouts of 225 and 240 minutes: packed as its job
output `shard_N`, which needs no artifact storage, or past 120 KB kept on the hyperv host
under `~/ci-kept/mutation/`; `scripts/ci-kept.sh`), and the report job
runs whatever the shards did. A sweep with a dead shard opens `report.md` with "PARTIAL
SWEEP": the shards with no records, the shards that died part way and the files they
did not finish, whose counts are then a lower bound; the run is red but the report and
the summary exist.

`.github/workflows/mutation.yml` runs weekly (after Sunday's nightly Stress run ends; `docs/scheduled-work.md`) and by hand (Actions > Mutation > Run
workflow: `files`, comma-separated as in `targets.tsv` or `all`, and `shards`, the
number of matrix jobs). Its report is `report.md` (the totals per file, then every
surviving mutant with file, line, the change and the test command that ran), `totals.json`
and the raw records: `report.md` is the run's summary (its first 900 KB), the whole is kept
on the hyperv host for 30 days at the path the summary gives (`~/ci-kept/mutation/`), and
it is uploaded as the artifact `mutation-report` (30 days) when the organization's artifact
storage is not spent for the month; a refused upload is a warning, never the run's failure. The report
fails only when the tool breaks (a baseline that fails, a file with no mutants run),
never because mutants survive; the run is red too when a shard dies. Read a survivor as a question: would a test that failed on
this change be worth having? If yes, write it (a contract scenario for a store rule, a
runtime test for a turn rule); if the change is invisible, it is noise. A file's
score is killed plus timed out over those and survivors. Locally, with `go-mutesting`
on the PATH (`cd mutation/mutesting && go build -o "$(go env GOPATH)/bin/go-mutesting"
github.com/avito-tech/go-mutesting/cmd/go-mutesting`):
`mutation/run.sh out 0 1 runtime/policy.go && mutation/report.py out report` (the
mutants run in place and the file is put back after each; do not edit the file or run
other tests in the tree meanwhile).

**Where they run.** Every workflow (`ci.yml`, `stress.yml`, `mutation.yml`) runs on the
`loaapp` organization's self-hosted runners (`runs-on: [self-hosted, linux, arm64]`),
because the hosted runners' minutes ran out; self-hosted minutes are not billed. A push
made while the laptop is asleep waits in the queue until a runner is back (about a day
at most). They are six runners,
`mac-m5-1` to `mac-m5-6` (labels `self-hosted`, `linux`, `arm64`, `mac`), each a
systemd service as user `runner` in one isolated Ubuntu arm64 VM, `loaapp-runner`, on
the owner's laptop: 24 GB and 17 CPUs for the six, no file sharing with or network
path to the host, sudo without a password for `systemd-run` and `systemctl` only
(which is how the sweep gets its kernel bound). Six runners is why the sweep's default
is six shards (2 CPUs and at most 4 GB each). Not ephemeral: the Go module and build
caches and `~/.embedded-postgres-go` persist between jobs. A job waits in the queue
while the laptop sleeps and is dropped after about a day, so the schedules sit in the
evening (Pacific): stress nightly at 20:17; the sweep has no schedule of its own and follows Sunday's nightly. To re-register
a runner that was removed, in its directory (`~runner/runners/mac-m5-N`): stop and
uninstall the service (`sudo ./svc.sh stop`, `sudo ./svc.sh uninstall`), run
`./config.sh --unattended --url https://github.com/loaapp --token <token> --name
mac-m5-N --labels self-hosted,linux,arm64,mac --replace` with a token from
`gh api -X POST orgs/loaapp/actions/runners/registration-token` (an org admin, scope
`admin:org`; never printed), then `sudo ./svc.sh install runner` and
`sudo ./svc.sh start`. The host-side commands are kept outside the repo.

## 3. The standard library

The library is reached from a behavior through recorded calls and declared by the
bundle. The kernel runs without it. It ships two behaviors over the actor: the agent's
loop (§3.1) and the relay (§3.6).

### 3.1 The agent loop

An agent is an actor whose `receive` is the loop. The SDK's `agent()` supplies that
receive (§8): a batch holding a terminate runs the terminate hooks; a boot runs the
boot hooks, and a boot carrying a task is also the first turn; anything else runs
`report` (on a child report), `beforeTurn`, the loop as one host operation, then
`afterTurn` and the reply. A child report the loop merges mid-turn (drained at a step
boundary, §7.2) runs the `report` hook too, before the model reads it: the host wraps
the activation's `Drain` (`script/turn.go`, `reportDrained`) and calls the bundle's
`report` entry beside `receive`; a hook that throws fails the turn. The Go host (`script/actor.go`) runs an agent exactly as an
actor: one receive per step, the lifecycle the kernel's (the first turn commits
`running`; a terminate on a running or parked actor commits `closing`, then the next
step runs the receive over the whole batch and commits `closed`).

The engine (`loop.Engine`, `domain.LoopRunner`) is stateless per turn: every run
rebuilds from committed rows. It takes a `domain.LoopRequest` (the activation, the
resolved instructions, the pinned model policy, the messages, tool selectors, the
bundle's tools, skills, the default approval addressee) and returns a
`domain.LoopResult` (`Exit`, `Reply`, `Streamed`, `Passed`, the final step's entries,
meter, sends, notes, state and labels, and the turn's calls, usage, cost and audit).

**The pipeline.** A turn is one ordered table of stages (`loop/pipeline.go`), each a
function in its feature's file, pinned to this copy by
`TestThePipelineIsTheDocumentedOrder`. A turn-level stage decides `goOn`, `endTurn`
(with the result or the failure) or `nextCall`; a per-call stage decides `goOn`,
`answerCall` (a result without running) or `holdCall` (an approval holds it and every
call after it).

| Group | Stages, in order |
|---|---|
| prepare (once) | model policy; unfinished turn; tool table; history: the journal; history: compaction or window; intercepts; replay record |
| intake (the batch) | held calls answered; resume rule; stale wakes dropped; nothing new; child events held; join passes; batch consumed; join pass ends the turn; halted on replay; resumed reply; waiting or ended by a call; settled for a hook |
| per model call: window | conversation; loaded skills; modules and tool sources; working memory; speaker tags; children; supervisor mode; deferred tools; budget: conserve; budget: exhausted; cycle note; closing directive; leaked-call note; typed reply note; tool catalog |
| per model call: before | drain at the boundary; max steps; budget exhausted; meter allows; fold within the turn |
| the recorded model call | `generate` (a redirect makes the call again inside it) |
| per model call: after the reply | interrupted; closing call; failed; leaked-call note spent; typed reply note spent; empty completion; final reply; tool calls; tools interrupted; halted; a call ended the turn; cycle observed |
| per tool call: before | still held; decided without running; unknown tool; load after a run; repeated failure; policy; intercepts; identical-result stub; approval; client tool |
| the recorded tool call | `runTool`, the response's calls in parallel (`dispatch`, at most `loop.max_parallel_tools`, default 8), journaled in call order |
| per tool call: after | failure counted; cycle record |
| end of turn: state | join and children; loaded tools; loaded skills; status; module keys; held calls; call ids |
| end of turn: result | wrap-up lever |

**An empty completion** (no text, no tool call and no refusal, nothing but reasoning, after a
plain stop, as an open-weights model sometimes returns after its tool calls, or after a cut at the
output limit, a reasoning model whose thinking spent the whole budget: `loop.emptyCompletionCause`,
`stop` or `length`) is asked again within the turn,
twice at most (`loop.MaxEmptyAsks`, stage `empty completion`): a fresh request over the same
context, each an exchange of its own. Past the bound the turn fails, `unavailable.model_empty`
(retryable, `domain.CodeModelEmpty`: "the model returned an empty completion 3 times in a row; the
turn will be tried again", or for cuts "the model's output limit cut its answer before any text 3
times in a row (its thinking spent the budget)"; each re-ask's audit names the cause), the way a typed reply out of retries fails a turn: no reply is
written and the turn does not complete, so a run of empties is never taken for an answer. The
runtime treats it as any crash of a turn the model's absence causes: the turn is retried on the
crash backoff from its last committed step (a tool that already ran is not called again), and
after `lifetime.max_retries` such failures with no step that made progress between them (the empty completion's step carries `arbor.no_progress`) it stages a retry wake, and parks for good once `lifetime.retry_wakes` are spent. A chat provider's empty message is already a
failure the gateway retries (`model/chat`). A cut that did write text is the reply, as a
truncated answer still is one, with an audit `reply.cut` `{finish: length}` on its step. Until
2026-11-23 a cut with no text was taken for the reply, empty: a child completed with no report and
its parent waited for its idle sweep (the market-day soak). The empty completion's thinking is
journaled; the Anthropic provider sends no assistant message that is thinking alone, which the API
refuses ("The final block in an assistant message cannot be `thinking`").

**One builder.** Everything a step commits accumulates on one `stepBuilder`
(`loop/builder.go`), whose `commit` is the only caller of `Activation.Checkpoint`. A
checkpoint commits one model response (with its digest, the interim reply and
`tools_changed`) or one tool result (with the call's events, sends, labels and, when
the call changed it, the state), through `CheckpointOpts{ModelResponse, Call}`. The
final step is what `finish` returns to the host: the end-of-turn state stages, then the
result with the run's own effects (a join record and its deadline wake, timeout wakes,
checkup wakes, recovered spawns). The loop's recorded entries are the Agents SDK item
model (`domain.Item`): messages with typed parts, `function_call`,
`function_call_result`, `reasoning`, `compaction`; every assistant item carries
`ItemMeta` with the served candidate, usage, cost and the exchange ref.

**The loop's state** is `domain.AgentState` under the key `arbor` of the actor's
state: `phase`, `summary`, `status`, `skills`, `tools`, `held`, `join`, `children`;
the artifacts module's pins are its own key. The **projection** of an agent is
`domain.AgentProjection {status, summary, phase, held, inbox, join}`, derived from the state wherever
the state commits (`domain.ProjectAgent`; a held call's token hash stripped; `join` the
pending join, which the session read shows a ledger reader as the agent's `waiting_on`). A read
takes it through `domain.Shown` (the lifecycle's `parked` and `closed` over the
projected status) and `domain.Receiving` (a turn open: the lease is live and its
epoch is above `FinalEpoch`, the epoch of the actor's newest final step, which the
commit of that step writes on the row; a resident idling on its lease between turns
reads false, and so does a turn a crash left open once its lease lapses; a claim the
wake policy holds before it runs reads true). The
`set_status` tool, offered only to an agent with a parent, keeps the status in the
state and emits a `status` entry for no one.

**The window.** Five inputs compose every request, in this order: the instructions
(the stable prefix); the window (committed history from the newest summary on); the
journal (what this activation committed); pending (the batch and mid-turn messages
not yet committed); the dynamic tail (system items appended after the conversation,
never journaled); the tools. The history is read through the actor's ledger reader
newest first, down to `MaxEpochs` (200) and past the newest summary only as far as
what its fold kept (`domain.RebuildHistory`), or from the context cache in the
ephemeral store (`domain.ContextSnapshot` keyed by session and actor, used only when
its `ThroughEpoch` precedes the claim's epoch). A message delivered through a binding
is presented to the model as what it is: a child's report or event, a `heard` entry
as the source's inbound message, a definition binding's delivery as a wiretap
observation, a session fact as a client event (`loop/present.go`). User items carry
provenance prefixes (`[report from X]`, `[event from child X]`, `[message from X]`,
`[wake]`, `[client event]`, `[earlier conversation, summarized]`) and, on a root
admitting more than one role, the speaker's role and name.

The dynamic tail, in order: loaded skills (`[skill: <name>]` blocks); every module's
`Context` and every `ContextSource` the root wires; the working-memory index (the
transcript index: `tr:<tool>:<call>`, `report:<child>:<seq>`, `span:e<a>-e<b>` and
their positional keys, with `recall` to bring one back; a disclaimer while the agent
has no `remember`); the speaker-tag note on a multi-role root; the children block (one
line per open child: name, summary, template, status and age, whether its report is
awaited); the Supervisor mode line; the deferred-tools line; the budget directives
(`conserve` in `wrap_up` or `exhausted`, the exhausted directive on the last call); the
cycle note; the closing directive; the leaked-call note; a typed reply's retry note; then the tool catalog
(`tool_choice: none` when exhausted or closing).

**Compaction.** `prepareFold` asks the context strategy (`domain.ContextStrategy`:
`ShouldFold`, `Fold`, `AdmitReport`, pure; `loop.DefaultStrategy` or one registered
by name) once per activation, before the first call: fold when the items
exceed `window + compact_after` (40 + 20 by default; `compact_after` halves under
budget pressure) or the usage-anchored token estimate passes `max_input_tokens`, down
to `fold_to` (0.6) of it. The oldest prefix, cut so a call and its result never
split, is summarized by one model call (`arbor.loop.compact`, on the `maintenance`
model when set) and journaled as a **compaction item**: a user item of kind
`compaction` carrying `domain.Compaction{FromEpoch, ThroughEpoch, Items, Kept, Ref,
Key, UserTurns, Memory}`. The covered span is stored as a blob and indexed as
`span:e<from>-e<through>`; every user turn it covers is recallable by position
(`span:…#<pos>`), or carried verbatim when there is no blob store. The newest summary
heads the history until the next fold and the items its fold kept stay after it. The
record of a fold is the item, a `context_compacted` ledger event with the fold's record
(the span, the model, the trigger) and a `context.compacted` audit row. A fold the model answers with no
summary journals a model step with no items, stages a `context_fold_failed` note
(`domain.FoldFailedPayload`: the cause, the provider's stop reason and its word for it, the model, the items the
history held, how many the fold meant to cover) in that step, and logs the same; the cause is read from the response:
`content_filter` (a content filter, and Anthropic's refusal), `length` (the output limit cut it), `tool_call`,
`reasoning_only` (thinking and no text) or `empty`. The fold's request has its own output budget (4096 tokens) and,
on a candidate that names a reasoning level, the lowest every provider takes (`low`), whatever the agent's own are
(`foldPolicy`; the gateway sends the candidate's settings, never the request's). Every cause backs off alike. The window stands, trimmed by its rule. The fold is not asked again until the history has grown by
a slack (`compact_after`, as it stands under budget pressure) since the failed one, the slack doubled for each failure in
a row past the first and capped at 64 slacks (`domain.FoldFailure.FoldWait`; `Failures` is on the note); the loop reads the note back
from the journal (the context cache carries it, `ContextSnapshot.FoldFailed`) and a summary clears it and resets the count; a fold within
the turn follows the same rule. A fold the output limit cut (`finish: length`) that still has text is kept as the
summary, and its `context_compacted` note carries `finish: length`, so an operator can see it may be truncated. The operator sees the failed folds in the ledger view, a `loop.context_fold_failed`
note on the step of the model call that answered. After three failed folds in a row the loop folds
without the model (`foldWithoutModel`, `loop/compact.go`), so the history it loads is bounded again and nothing is
lost (§9): the covered span is stored as an artifact as a real fold's is (no artifact store, no free fold: the
window stands), the compaction item is a fixed text naming the span's key, its epochs and the user's turns by key
(`span:…#<pos>`, recallable verbatim), a later real summary folds over it as over any summary, and it costs nothing:
the item records no usage, no cost and no serving model, and its `context_compacted` note says `model: none` and
`cause: <the last failure's>`. The Activity view tells it as a noted act ("Folded turns 4–9 without the model: it
returned no summary (length)"); a fold a model wrote is shown as its model call, as before. Between folds the window trims in steps of `compact_after + 1` so
consecutive requests share their prefix. Within a turn (defect pass Q3, 2026-11-08) a
long tool-heavy exchange can outgrow the budget the fold before the turn kept: before
every model call after the first, the before-model stage "fold within the turn"
(`modelFoldInTurn`) estimates the history and the turn's journal so far and, past
`max_input_tokens`, folds them the same way (the strategy's cut, never splitting a call
from its result, never what is pending): the summary call, the compaction item journaled
in the turn's own steps with its note, the summary heading the history and the kept items
after it, and the call proceeds; a later activation reads it back by the same cover rule.
The budget defaults from the model: a model config's `context_window` (tokens; a
provider's model record states it, `catalog.ProviderModel.ContextWindow`, and a setting
overrides it) gives `max_input_tokens` when the context module leaves it unset
(`domain.DefaultInputBudget`: the window less `max_tokens` when that is under half of it,
else 0.8 of the window). A child report over `child_report_max_chars`
(4000) is admitted as a placeholder with a `report:<child>:<seq>` entry; a tool result
over 4 KiB is journaled as a placeholder `{kind, bytes, preview, ref, key}` with its
bytes in the blob store.

**The model call.** `generate` builds the request, calls the gateway under the
`arbor.loop.call` span (`loop.call` numbered per turn) and streams text deltas to the
activation's sink through the leaked-call filter; the gateway's retractions and
fallbacks are audited and, for an exposed agent, emitted as `retract` and `fallback`
outbox rows. The response's call ids are stamped `<agent>:<epoch>:<call>:<idx>`, the
assistant item takes the served candidate, usage, cost and exchange ref, and the
pending items plus the response are checkpointed as one model response. A response
holding both text and tool calls delivers the text as a `reply` outbox row marked
`interim: true` to a root or an exposed child (`app.loop.interim_text: reply | drop`,
pinned on the session). `tools_changed {agent_id, added, removed, hash}` is staged
whenever the offered set differs from the previous call's. Before each call: the
boundary drain, the per-turn `loop.max_calls` (25: past it the closing call runs with
tools off and the model's reply ends the turn), the budget's exhausted rule, and the
meter (`cap_refused` ends the turn with an `error {code: budget_exhausted}` row and no
reply). A failed call ends the turn as a failure; the SDK's `onModelFailure` hook may
answer instead and records `model_failure`. Every call, failed or not, is recorded as
an **exchange** (§7).

**Control tokens.** A chat template's own markers, printed by a model as text, are not
the reply and never go back to it (`loop/ctltokens.go`, before anything journals or
sends the text, and on the stream ahead of the leaked-call filter, so a token split
across deltas is never streamed half). A control token is `<` and `>` around a name of
`[a-z_][a-z0-9_]{0,31}` with a pipe inside the brackets on at least one side
(`<|im_end|>`, `<|start|>`, `<end_of_turn|>`); prose with a pipe is not one, and
nothing inside a code span or a code sample is touched. Gemma's thinking channel,
`<|channel>` ... `<channel|>`, is the model's thinking: the span between the two leaves
the reply and is kept as a reasoning item ahead of the message, never as assistant text.
A lone channel token and any other token are only dropped. A reply left with nothing
is an empty completion.

**Tool calls.** A tool is a `domain.LoopTool{Name, Description, Parameters,
Annotations, Call, RunsOnClient, Client, Keys, Retry}` with `ToolAnnotations{ReadOnly,
Idempotent, Destructive, Interrupted, EndsTurn, NeedsApproval, ApprovalTo}`. Each call gets a
handle (`domain.ToolCall`: `ID`, `Agent`, `RecordEvent`, `ReportCost`, `Random`,
`Progress`, `Approved`, `NeedsApproval`, `Pending`, `CompletionToken`; as a
`domain.StepCall` also `Emit`, `EmitFor`, `State`, `UpdateState`, `JournalAs`; as a
`domain.SendingCall` also `StageSend`, which a script tool's handler and hooks stage
their sends on: a message to another actor, a spawn, a close, an entry emitted outside
for a participant, while a reply, a report, an outcome, the session's end and what the
actor sends itself stay with the turn's final step) and
runs under `arbor.tool.call` with its arguments coerced by schema
(`domain.CoerceArguments`). Its outcome is a result the model reads, an error result,
or a hold. What the handle collected commits with the checkpoint that journals the
result, in call order; a progress frame reaches the live stream only, at most one per
250 ms. The meter is asked before every call; a refused call is an error result. A
call's cost is what the tool reported, else the tool pricer's, else unpriced.

**Retry on a tool** (built 2026-10-11, `domain.ToolRetry`, `loop/toolretry.go`). A
tool may declare a retry beside itself (`LoopTool.Retry`; a script tool's
`retry: {attempts, backoff: {initial, max, factor}, deadline}`, recorded in the
manifest as `agents[name].tool_retry` by tool name and checked at build): `attempts`
in all, the first included (2 to 10); the wait before each later attempt
`backoff.initial` (1 s) times `backoff.factor` (2, from 1 to 10) per attempt, at most
`backoff.max` (30 s, at most 5 min), each wait with equal jitter (half of it and a uniform draw of the other half, from the node's injected randomness, so the same seed waits the same); a `deadline` over every attempt and wait together
(2 min, at most 10 min). Absent, a tool runs once. The attempts happen inside the one
recorded call, before anything of it is journaled: an attempt that fails with a
`domain.Error` whose `Retryable` is true runs the tool again after the backoff, waited
on the engine's timers in pieces of at most 10 s with an activity stamp after each (so
the stall watchdog sees a busy turn); any other error, a hold, or success ends the
call. The deadline is a context deadline across the attempts, armed on the timers before
the first: an attempt still running when it passes is cancelled and fails with
`unavailable.tool_deadline` (a result the model reads, not the turn's failure), and an
attempt that would begin past it is not made. Each attempt has its own handle: what a
failed attempt recorded (events) or staged (sends, labels) is
dropped before the next attempt runs, its change to the agent's state (a module's key)
and the journal's placeholder it set are undone, and a script tool's handler loses what
it staged in the script host (`ctx.send`, `ctx.spawn`, a label, a module's event: the
handle tells the host the attempt was dropped, `domain.DroppableCall`), so a tool that
sent before it failed sends once; what it reported it cost carries over, and the last
attempt's is the call's; a failed attempt's `<module>.exchange` events are the exception, kept on the call's ledger entry marked `failed_attempt: <n>` so what was exchanged survives beside the attempt's code and reason;
progress coalesces over the whole call. When the call made more than one attempt, its
result's item carries them (`arbor.attempts`, `domain.ToolAttempt{n, at,
duration_ms, code?, reason?, retryable?}`, the last one's code empty when it
succeeded), the ledger view's call reads them (`steps[].cost.calls[].attempts`), and
the window leaves them out of the model's request as it leaves the cost. When every
attempt fails, the call's error is the last one. Never an event per attempt; a span
`arbor.tool.attempt` per attempt under the call's span. A crash between attempts
journals nothing of the call, so the re-run makes it again from its first attempt.
This is not the agent's retry (§2.9): that one is a new turn after a provider park;
this one is one call trying again within its turn. A script tool says a failure may
succeed later by throwing the SDK's `ToolError(reason, {code?, retryable})` or by
letting a host module's retryable error through (`HttpError`'s timeout or refused
connection).

**Held calls.** A call ends in a status: completed, failed, or **held** on one of
three reasons, kept in `AgentState.Held` (`domain.HoldState{Calls, Items, Answers}`):

| Reason | Held when | Answered by | The answer |
|---|---|---|---|
| `approval` | the tool is declared `needsApproval`, a guardrail rule says `approve`, or the tool asks at run time (`call.NeedsApproval(reason)`) | its addressee: a role, a participant, or the operators; the operators by default in an app that declares participants, else anyone who may post | `approve` runs the call (again, with `Approved()` true); `deny` is an error result with the note |
| `client` | a client tool (`RunsOnClient`): the platform never runs it | the addressee: the speaker who woke the turn, a role, a participant, or the participant a call's own argument names (`to: {arg}`) | the client's `result`, or its `error` |
| `external` | the tool started long-running work and returned `call.Pending(correlation, timeout)` | a service or operator, or the holder of the call's completion token | the completion's `result` or `error` |

An internal actor's external work is finished by Arbor's own machinery, an operator, or
the holder of the call's token: an app's backend posts nothing to an internal actor
through the API, so a service that needs to finish such work holds the token. An answer
to a call held by an actor parked for a fault (§2.9) is refused with `conflict.parked`
and the detail `{field: call_id, code: actor_parked, value: <call id>}` until the actor
is unparked (an operator reads the park's reason and error and that it must be unparked
first; a participant reads only that the agent is unavailable and the call can be
answered once it is available again), while the waiting-calls listing
(`GET /v1/apps/{app}/sessions/{id}/calls`, `usecase.ListCalls`) still shows the call: a park is a state that
passes, and a client that reconnects should find what waits on it. An actor parked by a
limit or the model being out of reach (`domain.Park.Resumable`) takes the answer as it
takes any message: an unpark lands ahead of it.
What a held call is owed, as the quality report states and checks it: settled at most once
([CALL-1](quality-report.md#call-1-settled-at-most-once)), never decided by nobody
([CALL-2](quality-report.md#call-2-never-decided-by-nobody)), and settled at least once, by its
timeout if by nothing else ([CALL-3](quality-report.md#call-3-settled-at-least-once)).

A declared approval holds it and every later call of the response; a client tool or a
run-time hold is held beside the calls that ran. What a held call staged depends on the
hold. An approval (or a client hold) runs the tool again when it is answered, so what the
first run staged is dropped, by the loop and by the script host alike: a handler that
returns `ctx.needsApproval` loses what it staged before (sends, spawns, labels, module
events), as a dropped attempt does, and the approved run stages it once. A pending hold
(`ctx.pending`, external work) never runs the handler again, since the completion is the
call's result, so what the handler staged commits with the step that records the hold: a
send that hands the work and the completion token to another actor is how a handler
delegates (owner, 2026-11-08). The holding step commits the record,
one `call_waiting` outbox row per call (`{call_id, tool, reason, agent_id, expires_at,
arguments, prompt, to, params, correlation}`; a reader who may not answer sees no
arguments), the `approval_requested` or `call_requested` note and a self-addressed
timeout wake (`approval_timeout` or `call_timeout`, 1 h by default), whose id the record
keeps (`HeldCall.Wake`): the step that takes the call's answer withdraws it
(`Step.Withdraw`), with the decisions' checkpoint or the turn's final step, and so does a
pass that records one answer of several, for that call alone; a crashed answering turn
that clears the record withdraws its calls' wakes. A timed-out call's wake is the one
consumed. No answered call's timeout ever comes due. The answer is a
`client_event` of subtype `call_answer` (`POST …/agents/{agent}/calls/{call_id}`:
`{approved, note}`, `{result}` or `{error}`), checked by `domain.CheckCallAnswer` and
stamped `by` and `posted_by`. One answer lands per hold: its message id is the call's
(`usecase.CallAnswerID`: the agent, the call id and the hold's timeout wake, so a call
held again takes a fresh one), and the inbox's insert, idempotent on the id on every
store, lands it once. The door reads the stored answer back and compares it with the one
given, as normalised (its kind, its note, `by`, and its result as a JSON value, so key
order and spacing do not count; `by` is the answerer, the participant a delegated service
acts for, and `posted_by` who carried it does not count): the same answerer's same answer is a repeat,
202 with the stored `message_id` and `seq`; any other answer, a different one from anyone
or the same one from another poster, is refused `conflict.no_pending_call`
(`conflict.no_pending_approval` for an approval) with the detail `already_answered` on
`call_id`, from the moment the first answer lands, before any turn reads it, until the
call leaves the actor's state; after that every answer, a repeat included, is refused with
the detail `not_pending`. The refusal's reason is true for its caller: the same answerer
with another answer reads that it already answered and its first answer stands (a detail
`{field: message_id, code: your_answer, value}`, its own stored message); another answerer
who reads the ledger is told who answered (a detail `{field: by, code: answered_by,
value}`); anyone else reads only that someone else answered. The waiting-calls listing (`usecase.ListCalls`) shows each call's `state`:
`waiting`, or `answered` once an answer has landed and until the call leaves the state. A turn that does not yet hold every call's answer
**passes**: it records the answers it has, consumes the batch and ends with no model
call (`LoopResult.Passed`); the completing turn applies every answer as one, journals
the decisions (`approval_granted | denied | timed_out`, `call_answered | timed_out`),
each with its `call_waiting`'s counterpart on the outbox, `call_settled` (`{call_id, tool,
reason, agent_id, settled: approved | denied | answered | timed_out, to?, by?}`, `by` the
answerer the decision names, absent for a timeout and for a reader who does not read the
ledger; for everyone, a
reserved kind, committed with the decisions; the SSE tail and the client's `call_settled`
frame carry it, so a participant learns a call is settled from a fact), runs the approved
calls and continues. The SDK's agent runs none of a turn's hooks
on a pass (`beforeTurn`, `turn`, `afterTurn`; `report` runs, a report arrived) and says
nothing: its host answers whether the batch passes before they would
(`domain.TurnPasses`). On the completing turn a `beforeTurn` that answers in the
model's place has the loop settle the record first (`domain.TurnSettles`,
`LoopRequest.Settle`: the answers applied and journaled with what waited, an approved
call run, no model call), and its answer is the turn's reply (defect pass P2,
2026-11-07).

**Children.** `spawn {template, task, name, summary, checkup_seconds}` (a template
of the `subagents` module: `{template, default, when, checkup, peers, cap_micros,
close_on_report}`) builds the child's row (name unique among siblings, else
`<template>-<n>`; summary from the task's first line; an allowance cap from
`cap_micros`; a peers group as a granted address) and stages a spawn send with the
boot `{task, from, from_urn}` and the first checkup wake; a spawn with the same
template and task as a running child answers the existing one; at most 8 spawns per
turn; the budget's `wrap_up` and `exhausted` modes deny spawns and `conserve` shrinks
the child's allowance. Reports and events arrive as messages through the spawn
binding. `join {children, timeout, message}` (`EndsTurn`) records what the turn waits
for in `AgentState.Join` with one deadline wake; a batch of nothing but reports that
leaves a joined child unreported is a pass; a report under a join, the deadline, or
anything else runs the turn with every report in view. A join names its children by
id or by the name the agent gave at the spawn, and each is resolved once, at the
join, to its id: the join, its deadline wake and what the wake policy reads keep ids
(reports arrive by id), the result reads back each child as the model named it, and a
name or id that is no child's is the tool's error naming the children the agent has.
In a response that spawns, `send`, `join` and `close` run after the spawns beside
them, so a name one of them gave is known (D8, 2026-11-10: a join by names ran beside
its spawns, kept the names, and waited out its timeout). A child whose definition
never reports (`domain.AgentDef.Reports`: the SDK's workspace, which answers its
parent's calls and sends no report) is never waited on: a join that names only such
children answers at once ("repo is a workspace: it does not report; use its tools")
and does not end the turn, a join of mixed children waits on the others and its result
says the same, and the children block shows such a child as "does not report, use its
tools", never "awaiting report". A relay reports (its summary, when it is closed), so a
join on one waits for its close. A join over children that
have all reported already (in the join's own turn, when the children were quick, or
an earlier one) records nothing and does not end the turn: no report would wake the
agent again, so the model reads the result and goes on. `close` sends terminates to
named children; `send` and `broadcast` reach the parent, a child or a peers group. A
`closed` event of a child that already reported is consumed silently. A lifecycle event (an idle close, a park) of a child that never reports and that no
join waits on, a workspace's, starts no model call: a batch of nothing but such events
(and reported children's closes) passes, the events journaled, so the agent's next real
turn reads them in its context ("[event from child …] closed"); beside anything that
runs the turn it is read with it. An event of a child still owed a report runs the turn,
since that report will not come (D8, 2026-11-10: a workspace's idle close woke its agent
into a second, unasked reply). Checkups are
rolling self-wakes carrying the child's status. The wrap-up lever closes reported
children the turn did not touch in `wrap_up` or `exhausted` (`budget_lever
{lever: close_idle_children}`).

**A joined child wakes its parent past `wake.on`** (2026-10-28, field report finding
11). The join's deadline wake names the children it waits on (`domain.JoinWakePayload`
`{kind: join-timeout, join, children, text}`), and while it sits unconsumed in the inbox
a `child_report` or `child_event` from one of them passes `on` and `batch` on its own,
as a held call's answer does (`domain.JoinedChildren` over the inbox,
`domain.WakesJoin`; `runtime.WakePolicy.ShouldClaim` is handed the inbox with the due
batch). The policy still reads only the kernel's rows, never the actor's state: the
wake row is the marker. A join that adds a child or moves its deadline is re-identified
with a new wake, so the wake always names every child joined, and the step that sets the
new wake withdraws the old one (`JoinState.Wake`, `Step.Withdraw`); the step that meets
the join withdraws its wake, so its children stop counting as joined with it. A report from any other child queues under `on` as before.

**Resume.** `prepareUnfinished` takes the unfinished turn the claim handed the activation
(`Activation.Resume`; `domain.UnfinishedTurn` over the ledger when the caller is not the
runtime: every step since the last final one, across however many epochs it took); the history
walk skips those epochs, which the resumed turn carries.
The resume rule, in its own order: a fork mode decides first; a call awaiting an
approval nobody gave is held again and stops the judging (it never ran). Every other
call was in flight (started, no result recorded) and follows its tool's interrupted
setting (`ToolAnnotations.Interrupted`, `domain.InterruptPolicy`; `LoopTool.OnInterrupt`
gives the effective one):

| Setting | What the resumed turn does |
|---|---|
| `replay` | runs it again under the same call id, which is its idempotency key; a client tool's call is held for the client again; a call that holds itself again is held |
| `unknown` | does not run it; journals "outcome unknown: the runtime restarted while this call was in flight: `<tool>` was called with `<arguments, cut at 200 bytes>`. It may or may not have taken effect. Check whether it did before you call it again.", and a note when there is one (why it was not run again) |
| `ask` | holds it as an ordinary approval (`HeldCall.Interrupted`, prompt `domain.InterruptedPrompt`): the addressee the tool's own approval would have, the approval timeout, `call_waiting` with `interrupted: true`, `approval_requested` likewise. Approved runs it again under the same call id (an operator's or a service's yes is also the approval on its handle, `ctx.approved = { by, note }`, so a gating handler does not ask again; any other answerer's carries nothing and the handler asks for its own audience); denied, or timed out, journals the unknown result with a note; a `{result}` answer without `approved` says it had already completed: that result, or with `null` a word that it completed, is what the model reads, and it is not run |
| `park` | ends the turn with `conflict.parked` before anything else of the resume runs (`parked_resume`, its error naming every such call); once an operator has unparked the actor, the next turn finds the park on the actor's own ledger since the call's step (`domain.ParkedOnResume`) and journals the unknown result with a note instead of parking again |

Absent, the default comes from the other annotations: a read-only or idempotent tool
replays, destructive or not, and a client tool replays (its call is held for the client
again); anything else, destructive included, reads `unknown`. An explicit setting always
wins. A value that is none of the four reads `unknown` (the manifest refuses one). So the
default path never waits on a person: an author who can make a repeat harmless (every
call carries a stable idempotency key) declares the tool idempotent, and `ask` and `park`
are the author's choice for a call whose repeat is harmful. Parks come first, then the
replays run, then the results are journaled in call order and the holds asked in call
order. A journaled final reply whose step is lost is re-emitted without a model call.
The quality report states the rule as
[CALL-6](quality-report.md#call-6-a-call-in-flight-at-a-crash-needs-no-person), with what an
author writes for it and its tests.

**Mid-turn messages.** `onNewMessage` is `steer` (the default: the message merges at
the next boundary), `redirect` (the model call in flight is cut, its streamed text
retracted, the message drained and the call made again; at most `maxRedirects`, never
while a tool runs; a `redirect {seq, call}` note) or `interrupt` (the turn ends with
exit `interrupted`, tool calls answered as interrupted, an `interrupt {seq}` note; the
message starts the next turn; while the agent has live children an interrupt is a
steer). A cut call's cost is counted, unpriced, with the next checkpoint, and named there by a `loop.cost_call` note (`domain.CostCallNote`, `"<model> (redirected)"` or `(interrupted)`), which the step's calls read with its items (`domain.StepCallsOf`; a hook's or a module's `ctx.cost` outside a tool call is named the same way, kind `ext`). A child
report among what a boundary drains (a steer's merge, a redirect's) runs the agent's
`report` hook before the model reads it, as a report in the turn's batch does.

**Intercepts** (`params.intercepts`, §2.12 "Intercepts"): the stage `intercepts` answers
an external tool's call by the table's row for it (a fork's default `recorded`: the
journal's result for a call of the same name and arguments, `fork_replayed {agent_id,
tool, call_id, origin_call_id}`, an unrecorded read-only call live, an unrecorded client
tool's call held, any other refused;
`live` runs it, a destructive tool refused in a fork unless a row names it; `stub` its values), and
`runTool` answers `generate`, `fuzz` and `fault` in the handler's place; the model's
row answers where the replay sits. Platform tools always run; the model is never told
it is in a replay.

**The loop's notes** (`domain.LoopEntries`): what the loop stages is stored as notes
of type `loop.<kind>` and, for a kind something outside must hear, also emitted as an
entry of that kind for no one.

| Recorded only | Recorded and emitted |
|---|---|
| `context_compacted` (with the compaction item's checkpoint: the span folded, the model, the trigger), `context_fold_failed` (the fold's model call answered with no summary: `{agent_id, cause, finish, finish_detail, model, items, covered}`), `skill_loaded`, `skill_unloaded`, `tools_changed`, `redirect`, `interrupt`, `fork_replayed`, `intercepted` (the script host's, §2.12 "Intercepts"), `max_steps`, `approval_requested`, `approval_granted`, `approval_denied`, `approval_timed_out`, `call_requested`, `call_answered`, `call_timed_out`, `reply_invalid` (a typed reply the check refused, with the step that journals it: `{agent_id, attempt, problems}`) | `model_failure` (the SDK host's: the loop failed and an `onModelFailure` hook answered; a turn nothing answered commits nothing, and the runtime records its failure), `budget_denied`, `budget_lever`, `guardrail_block`, `guardrail_warn`, `guardrail_cycle`, `guardrail_leaked_call`, `supervisor.diagnosis`, `supervisor.action`, `memory_extracted` (the script host's, from `ctx.extract`) |

The loop stages its own kinds where it acts, so each commits with the step that did it
(`context_compacted` with the compaction's checkpoint; `budget_denied`,
`guardrail_block` and `guardrail_warn` with the step of the call or model call they
refused or warned, their payload the loop's audit entry: before defect pass P3,
2026-11-07, the script host promoted them from the audit to the turn's final step). `model_failure` and
`memory_extracted` are the agent host's notes, of the same namespace: only the host
knows a hook answered for the model, or what `ctx.extract` handed over. A note never
reaches the model. The operator's ledger read carries them per step; the loop reads its
own `fork_replayed` notes back.

**Exits**: `completed`, `max_steps`, `cap_refused`, `interrupted`, `guardrail_halt`;
`provider_error`, `terminated` and `stalled` name the runtime's ends on a child's
report. The loop's defaults: `max_calls` 25 and `max_parallel_tools` 8 (live
tunables), `window` 40, `max_epochs` 200, `max_memory` 50, `max_repeat_failures` 3,
`approval_timeout` and the held timeout 1 h.

### 3.2 The model gateway

The gateway (`model/gateway`) is the in-process component between the loop and the
providers, a library in every node. It has four jobs, in order: price every call,
fail over, break circuits, retry. The loop never talks to a provider and never sees a
breaker; a provider never retries, breaks circuits, falls back or prices.

**Providers.** `model.Provider{Name, Capabilities, Generate(ctx, Request)
iter.Seq2[Event, error]}` over the neutral request (`Model`, `Instructions`, `Items`,
`Tools`, `Stream`, `Temperature`, `TopP`, `MaxTokens`, `Reasoning` from `none` to
`max`, `ToolChoice`, `Format` and `Schema`, `Structured`, `Options`: one API's fields, laid
over the body last) and the neutral item model. Three ship, each on
the vendor's official SDK or on `net/http`, constructed hermetically (nothing read
from the environment, the SDK's retries off), and held to one conformance suite
(`model/modeltest`) against a fake server:

| `api` | Wire | Serves |
|---|---|---|
| `responses` (default) | OpenAI Responses | OpenAI's models and the servers and gateways that implement the API (Ollama, LiteLLM) |
| `chat` | OpenAI Chat Completions | open-weight models behind llama.cpp, vLLM, Ollama; a hosted inference gateway's models; filters `<think>` and recovers text-encoded tool calls |
| `anthropic` | Anthropic Messages | Claude, with thinking and cache breakpoints first class; the request shape per model family |

A provider maps the neutral `reasoning` level to what its model accepts and reports
every such change (`Adjusted`); the chat provider does so from the model's profile (the sheet's `efforts`, below, which the gateway puts on the request): a level the profile does not list is sent as the nearest listed level below it, the lowest listed when none is below, never above what was asked, and the change is recorded; a model with no profile is sent the level as it is. A configuration whose agent reasons at a level its model lacks is warned of at write time (`unsupported_effort`), never refused. Provider-opaque items (encrypted reasoning, a signed
thinking block) carry `providerData.provider` and are sent back only to the provider
that made them. Every `Generate` goes through the wire-name mapping. The provider
registry (`providers.Registry.For(config)`) builds one client per endpoint key,
resolving `${NAME}` and `secret:<ref>` credentials at construction only, never
earlier (a `${NAME}` reads only a variable the node lists, `--env-refs`). Another API registers by name (`arbor.WithProviders`). Each API
package also lists the model ids an endpoint serves (`ListModels`; the registry's
`ListModels(config)` resolves the references the same way): `chat` and `responses`
read `GET {base_url}/models` (`data[].id`), `anthropic` `GET {base_url}/v1/models`
page by page, each with the endpoint's key and headers; a 404 is
`not_found.model_list` (the endpoint cannot list), an API with no lister the same.

**Headers that name the call** (2026-11-11). A header value, wherever headers are
configured (`--model-header`, a provider record's `headers`, `app.model.headers` and an
actor's `model.headers`, a fallback's), may hold the placeholders `{app}` (the calling
app's name) and `{partition}` (the session's partition key, empty outside one), written as
the route table writes a path variable. They are substituted per call before the value's
references resolve (`domain.ExpandHeaderPlaceholders`, in the registry's `endpointIn`), so
`x-loa-app: {app}` lets an endpoint that meters tenants attribute each call to its app; the
resolved headers are part of the client's fingerprint, so two apps on one node are two
clients. Both values are validated names that cannot hold `$`, `{` or `}`, so a substitution
never writes a reference; a `secret:<ref>` value takes no placeholder (the secret plane
resolves a reference in the call's own scope already); `${NAME}` stays an environment
reference, and braces around anything else are a literal. Any other `{name}`, or a
placeholder in a secret reference, is refused with `req.invalid` naming the key where
headers are validated: a model config, a provider record's put, the node's build for
`--model-header`.

A header value may also name a **credential source**, `${credential:<name>}`: a token the node mints (a command it runs, or its own client credentials), defined by the operator's `--credential-sources` file and never by an app's settings, filled in on each request by a transport around the endpoint's client, only over https to the source's declared hosts and ports and only for the apps it lists, never stored or logged (`docs/configuration-model.md` §11). It is written only in a model header of an app's configuration, never in a provider record or `--model-header`.

**Provider records** (`catalog.Provider`, docs/2026-10-08-design-providers.md) are the fleet's
endpoints by name (`cf`, `anthropic`, `local`), fleet configuration beside the price
sheet (`catalog_provider`, one JSON body per name, on the three stores): `name`,
`api`, `base_url`, `api_key`, `headers` (references or literals, read as
`[redacted]`, a `[redacted]` put back keeps the stored value), `note`, `models[]
{id, offered, price, note, reasoning}` (as last listed, with the operator's curation:
`offered` off by default), `listing` (`unavailable` when the endpoint cannot list),
`listed_at`, `updated_at`, `updated_by`. A refresh keeps the curation of ids still
served, drops ids gone and adds new ones un-offered; an endpoint that cannot list keeps
the ids the operator typed. Operators read them (`GET /v1/admin/providers`,
`/providers/{name}`, `/providers/{name}/models?offered=1`, a model with the read-only
`sheet_price` beside its `price`); `settings:write` puts (`PUT`, the record without
`name` and the stamps), deletes and refreshes (`POST /providers/{name}/refresh`);
`arbor admin provider set|get|list|rm|refresh`. A model config names one with
`provider` (§5.3).

**Connection recipes** (`domain.ConnectionRecipe`, `docs/2026-11-10-design-connections.md` §3) are the
environment's records of how a provider authorizes a connection, beside the providers
(`catalog_connection_recipe`, one JSON body per name, on the three stores): `name`, `kind`
(`oauth2`: `authorize_url`, `token_url`, `revoke_url?`, `client_id`, `client_secret` by
reference only, `scopes` it offers, `pkce` (absent: true), `token_auth` `basic` (the default)
or `post`, `authorize_params`; `mcp`: the server's `url` and the `client` its registration
found), `shipped`, `note`, `updated_at`, `updated_by`. A node loads the shipped templates
(`github`, `google`, `microsoft`, `atlassian`, `atlassian-mcp`) at boot where the name has no
recipe; an `oauth2` template is `complete: false` until an admin gives it the client
registered at the provider. `admin:read` reads (`GET /v1/admin/recipes`, `/recipes/{name}`),
`admin:write` sets and removes; `arbor admin recipe set|get|list|rm`. A bundle's declared
connection names one (`uses.connections.<name>.provider`, §3.4 "Connections").

**Structured output.** A typed reply (§3.3) asks each call for one JSON object that
matches a schema (`Format: json_schema`, `Schema`), and a candidate is asked one of two
ways, by its `structured` (`native` or `prompted`; unset, the API's default, which
`Capabilities.Schema` states). Native is the API's own structured output: `chat`'s
`response_format` and `responses`' `text.format` of type `json_schema` with the schema as
written, `strict: true` only when the schema meets OpenAI's rules for strict mode (every
object closed with `additionalProperties: false`, every property required, only `type`,
`properties`, `required`, `additionalProperties`, `items`, `enum`, `const`,
`description` and `title`; `model.OpenAIStrict`), not strict otherwise; the Messages
API's `output_config.format` beside the effort a reasoning level sets. The Messages API
does not take every schema (an object left open, a numeric or length bound, a format or a
`minItems` it lacks, a list of types, an annotation such as `default`): such a schema goes
out prompted, and the response's `Adjusted` says so. Prompted is text and nothing else
in the body: the instructions end with a paragraph asking for one JSON object that
matches the schema below, with nothing before or after it, and the schema
(`model.PromptSchema`, the one helper every provider uses); no JSON mode, which some
gateways refuse on a streamed call. Defaults: `responses` and `anthropic` native, `chat`
prompted, since `chat` is the API pointed at arbitrary upstreams and an open-weights
model behind a gateway does not honour a schema reliably. A provider's rejection of a
native schema is the invalid class as any rejected request is, its reason naming the
`structured: prompted` setting that avoids it. The author's schema is never rewritten;
whichever way a call went, the loop checks the reply itself. The exchange records the
schema asked for.

**Policy.** A `domain.ModelConfig` (`provider`, `model`, `api`, `base_url`, `api_key`, `headers`,
`temperature`, `top_p`, `max_tokens`, `reasoning`, `structured`, `options`, `fallbacks` up to 4,
`strategy`, `limits`, `price`) is layered (§5.3) and flattened into a pinned
`domain.ModelPolicy{Candidates, Strategy}` per agent name at session creation. A
fallback is its own endpoint: it inherits generation options only, never credentials
or headers. `options` is keyed by API (`{"anthropic": {"thinking": {...}}, "responses": {...}}`):
a candidate takes only its own API's entry (`ModelConfig.OptionsFor`, the default API's when it
names none), so a fallback on another API gets none of the primary's. Each key replaces the whole
top-level field of the request; `ModelConfig.Validate` refuses an API the node does not serve, a
field the provider builds itself (`domain.ModelOptionsReserved`: `model`, `messages`, `system`,
`tools`, `tool_choice`, `stream`, `input`, `instructions`) and a string value that is a `${...}` or
`secret:` reference (options are never resolved and never secret). A provider's model record
(`catalog.ProviderModel.Options`, the operator's, the same keyed map) sits below the settings'
options, which win key by key. The value's shape stays the API's to judge. `server_tools` is the provider's own
tools (Anthropic's `web_search` and `web_fetch`), keyed by API the same way (`ModelConfig.ServerToolsFor`, `model.Request.ServerTools`):
a list of tool objects, a layer's list for an API replacing the lower layers' whole, each an object with a non-empty
`type` and never a reference (`ModelConfig.Validate`). The Anthropic provider appends them after the agent's function
tools, a versionless type taking the version its model supports (one table in `model/anthropic`), keeps each server
block the API returns as an item of its own type, whole in `providerData` (`{provider, model, raw}`, a text block's
citations with its message), and sends them back in place; any other provider leaves such an item out
(`model.ForeignKept`). A `pause_turn` is `model.FinishPause`: the loop calls again with the response appended and no
new user item, at most `model.MaxPauseContinues` times in a row (`loop/pause.go`). The environment's
`capability.anthropic.server_tools` (`false`, or a list of versionless names) refuses what an app declares
(`domain.ServerToolDetails`, at the settings' put and a session's open); unset is on. `ModelStrategy`: `retries` 2 (0 to 5), `backoff` 200 ms doubling to
`max_backoff` 5 s with jitter, `idle_timeout` 3 min, `call_timeout` 10 min, `retract` true,
`fallback_on_refusal` true. `idle_timeout` (`model.strategy.idle_timeout`) is an idle bound on
an attempt that streams: no event from the provider for that long fails the attempt over, and
every event resets it (`model.EventStarted`, an output delta, a reasoning delta, and
`model.EventProgress`, the providers' sign of life for what shows nothing: a tool call's argument
fragment, a keep-alive, a signature), so a long generation whose tokens flow is never cut. A
request that does not stream (a typed reply, a compaction, a mock tool, `ctx.llm.text`: the
provider says nothing until its whole answer) has no attempt bound. `call_timeout`
(`model.strategy.call_timeout`, a setting like the rest of the strategy, pinned with the session)
bounds the whole call, every attempt and fallback of it, and is the only bound of a request that
does not stream: the loop cancels the call past it on the node's timers, and the call fails
`unavailable.model_timeout` (`domain.CodeModelTimeout`, retryable), which the turn takes as an
unreachable model (a crash retried under the failure policy, as a 503). The provider adds no
timeout of its own. The gateway's timers and the loop's watch of a call are the node's injected
ones when a test hands it its loops' timers (`arbor.WithRuntimeTimers`), the wall's otherwise. `ModelLimits`: `max_concurrent`, `per_minute`,
`max_queue` per endpoint, applied by an admission token bucket before the breaker.
Credentials ride up the layers only while the effective origin stays the same;
a layer that moves the endpoint starts with none.

**Fallback.** `Generate` walks the candidates in order. A candidate is passed over
(`open`, `throttled`, `half_open`, `saturated`, `failed`, `refused`) and the next
tried within the same call, the loop seeing one call that succeeded plus a
`model_fallback` event with the skipped candidate and the reason. A request a
candidate refuses as invalid or too long moves on at once, with no retry and nothing
counted against the endpoint; only when every candidate refused is the call
`internal.request_invalid`, which parks. A content-policy refusal of the request ends
the call: another model would read the same text. A provider's refusal that arrives as
a reply (`finish: content_filter`) is tried on the next candidate with
`fallback_on_refusal`, billed to it, and the last candidate's refusal is the answer.
After text has streamed, a candidate's failure retracts it (`reply_retract`) when the
strategy says so, else the call fails. A rate limit with a `Retry-After` within
`max_backoff` is waited out and retried; a longer one throttles the endpoint and the
call moves on; none is retried with a backoff from 1 s. A circuit a rate limit throttles
is passed over with that refusal and what is left of its wait, so a call inside the
throttle asks nothing and still says when to come back.

A provider's answer is read, not searched (`model.FromStatus`): its JSON body's own
error code and message (`{"error": {"code"|"type", "message", "details"}}`, an `error` or
`errors` list, an `error` string) and its `details` (`resets_at` among them) are kept on
the error beside the raw body. A code Arbor knows decides the class whatever the message
says (`model.ClassOfCode`: `limit.budget`, `insufficient_quota`,
`billing_hard_limit_reached` are a spent budget; `limit.rate`, `rate_limit_exceeded`,
`rate_limit_error` a rate limit); otherwise the status and the provider's words do (the
unambiguous phrases of a spent allowance; "quota exceeded" only from a body that is not an
error object and is not a 429, since a per-minute ceiling says it too).

A spent budget (class `budget`: a 402, such a code, or such words) is not retryable: the
candidate is passed over at once and its endpoint held for the calling app for
`BudgetHold` (5 min; a `Retry-After` honoured up to it; `resets_at`, which may be weeks
away while the budget's owner may raise it in an hour, is for the person and never waited
on), nothing counted against the breaker. Inside the hold the candidate is passed over
(`throttled`) with the refusal it answered and nothing is called. The hold is the
gateway's, by endpoint and app, so one app's spent budget does not hold another's calls on
the same endpoint; it is node-local, as the breaker's throttle is. An auth error is never
retried. When no candidate can serve, the error unwraps to the last failure that is not a
refusal; it is a limit at the edge (§2.9) when every candidate refused for budget, or when
rate limits with a wait were the whole story, and otherwise the runtime ends the turn with
a retry wake (§2.9) rather than a crash.

**Breaker.** One breaker per (endpoint, model), states `closed`, `open`,
`half_open`, `throttled`; trips on 5 consecutive failures or a 50 % failure rate over
at least 10 calls in a 30 s window; open for 10 s doubling to 5 min; half-open admits
2 probes; a vendored two-step breaker with an injected clock behind the
`breaker.Breaker{Allow, Throttle, State}` seam. The fleet variant adds an advisory
open in the ephemeral store (`fleet/health:<circuit>`, TTL twice the open period)
consulted when locally closed; a throttle is local only. Transitions are a log line
and the `arbor.breaker.transitions` metric, never a fact.

**Pricing.** Every call is priced or explicitly unpriced: a provider- or
gateway-returned cost first (`source: provider`, read from a cost header), then the
candidate's settings `price` (`settings`), then the pricer chain (one given with `WithPricer`, the live
sheet, the built-in sheet, then the prices typed on a provider record's models, by
exact id and the provider's API, sheet version `providers`: `price_sheet`), else `unpriced`, which the meter counts as
`unpriced_calls` and never as zero. A sheet (`model/price`) is YAML or JSON:
`version`, `models[] {provider, match, valid_from, efforts?, per_million {input, output,
cache_read?, cache_write?}, per_thousand?}`, `tools[] {match, per_call}`; `per_thousand` (the settings price's `tools`,
`domain.ModelPrice.Tools`) is the price of the provider's own tools' uses (`Usage.ServerTools`), dollars per 1,000 uses by
the tool's versionless name: the cost's `tools_micros`, in its total and so in `cost_micros` and `limit.budget`; a
tool used and not listed leaves the call unpriced, never free (`domain.ServerToolMicros`), and the built-in sheet lists
`web_search` at 10 and `web_fetch` at 0 for each Anthropic model; the longest match wins, a
provider-specific entry over a general one. `efforts` is the model's profile: the reasoning levels
(`none`, `low`, `medium`, `high`, `xhigh`, `max`) its provider documents it accepts, none listed
meaning unknown (the built-in sheet lists it only for `@cf/qwen/qwen3.8-27b` and `@cf/openai/gpt-oss-120b`,
each citing its documentation page); the first sheet in the chain (a configured one before the built-in) whose
entry lists efforts for the model decides. `cache_read` and `cache_write` are optional
(2026-10-28, `docs/2026-10-28-report-field-test.md` §2): absent, each is billed at the `input`
rate, and the effective sheet `GET /v1/admin/price` serves writes the assumed rate in,
marked; `input` and `output` are required. The live sheet is the catalog's
(`catalog.Config`, durable), put with `PUT /v1/admin/price` or `arbor admin price set`,
served from memory and read again every 30 s; with no live sheet the route answers the
built-in sheet (`X-Arbor-Price-Sheet: builtin`), never `not_found`. `domain.Cost{Priced, Total, Input,
Output, CacheRead, CacheWrite, Reasoning, Source, SheetVersion}` rides every
assistant item and cost record; reasoning tokens are priced at the output rate and
reported apart.

**Exchanges.** Every model call, failed or not, is recorded as made:
`domain.Exchange{v, ref, at, session_id, agent_id, definition_urn, epoch, step, call,
purpose (generate | compaction | llm_text), served, policy (credentials removed), request (oldest
items dropped past 4 MiB), response, usage, cost, latency_ms, streamed, error}`,
written synchronously as a blob of the session (`application/vnd.arbor.exchange+json`,
by `arbor.llm`) and read back at `GET /v1/apps/{app}/sessions/{id}/exchanges/{ref}` by a ledger
reader; the ref rides the item and the cost record. A hook's `ctx.llm.text` is one of
them (purpose `llm_text`, made through `loop.Engine.Text`): the script host records the
call as a host entry of its own step (module `arbor:llm`, key `text`: the text and its
cost record, the model served, usage, cost and the exchange's ref, which
`domain.CallsOf` reads), and a resumed turn gets the recorded text back without a
model call (in a tool handler the entry is an `llm.exchange` event on the call, and a
re-run handler calls again, as `arbor:http`'s do). Further sinks get a copy through a
tee: any given in code (`WithExchangeSink`).
`--exchanges off` and the live knob `exchanges` switch every sink off, the ones given in
code included. An outbound HTTP call of `arbor:http` keeps its own record the same way
(`domain.HTTPExchange`, `application/vnd.arbor.http-exchange+json`, redacted, always
written), read at `GET /v1/apps/{app}/sessions/{id}/http-exchanges/{ref}` under the same access.

**Not yet built**

- Hedging (`hedge_after`): a second candidate asked when the primary is silent.
- A fleet-wide throttle; the breaker's throttle and the budget hold are node-local, and an
  operator's unpark releases the app's budget holds on the node that runs it alone.

### 3.3 Tools and tool sources

A tool is a recorded call a model can choose. The loop builds its table per
activation from: the built-ins (`get_time`; `echo` and `wait` only behind
`--demo-tools`), the subagent tools (`spawn`, `join`, `close`), the peer tools
(`send`, `broadcast`), each declared module's tools (memory's `remember`, `recall`,
`forget`; artifacts' `artifact_*`, `read`, `search`), `set_label` for mutable labels,
`set_status` for a child, `end_session` for a root declared `ends_session`, Supervisor's tools for a supervisor, `run`
for an agent declared `.run()` (below), the registry's tools by the
definition's selectors, then the bundle's own script tools. The platform's names are
reserved (`domain.ReservedToolNames`: `spawn`, `send`, `join`, `close`, `broadcast`,
`set_label`, `set_status`, `end_session`, `recall`, `remember`, `forget`, `tool_search`, `tool_load`,
`tool_unload`, `skill_list`, `skill_load`, `skill_unload`, `search`, `read`,
`artifact_list`, `artifact_write`, `artifact_patch`, `artifact_delete`, `artifact_pin`,
`artifact_unpin`, `doc_search`, `doc_read`, `run`, and `supervisor.*`): the SDK refuses one at
definition time, the linter reports one, and the loop drops a registry or bundle tool
of a reserved name (audit `tools.reserved_shadow`).

**Sources.** `tools.Source{List(selectors), Call}` is the registry seam; the node's
`tools.Registry` composes sources, the later one winning a name: the platform's, MCP
servers addressed directly (`<server>.<tool>`), one given in code (`arbor.WithToolSource`),
the bundle's (`LoopRequest.Tools`). Selectors are exact names or `prefix.*`. Every tool
carries annotations; a tool with none is treated as mutative, which is what the resume
rule reads. A tool's dotted name is mapped at the wire only (`model.WireName`: `.`
becomes `__`, other characters escaped, long names hashed) and decoded through the
request's own table.

**The idempotency key** (built 2026-11-05). A tool call's key is its id, as the model
response recorded it, and every kind of tool reads it: a Go tool as `ToolCall.ID()`, a
script tool's handler as `ctx.idempotencyKey` (null in a hook), an MCP server as
`_meta.idempotency_key` on the call (beside the `_meta.cost_micros` a result may carry
back). The same call run again carries the same key: the resume rule's rerun of a
read-only or idempotent call (§3.1 "Resume", "under the same id"), an approval's
re-invocation, a `retry`'s attempts. Another call carries another: the loop stamps a
response's call ids unique in the conversation (`loop.stamp`), so a provider that
numbers each response's calls from zero (`call_0`) gets a fresh id
(`<agent>:<epoch>:<call>:<n>`) for one the window already holds, the calls running
under the id the journal records. The window is not the whole conversation (a fold or
the window's cut drops old calls from it), so the agent counts the calls its loop has
journaled in its own state (`arbor.calls.count`, `domain.CallsState`), committed with
the response that journals them and never recomputed from the window: a window holding
fewer calls than the count lost some, and from then on every id is the loop's own
(defect pass P1, 2026-11-07). A tool's hook that sets the state while the loop runs
keeps what it set: the loop's state is laid over the step's by the keys the loop
changed (`script.layerState`). A fork is another run: a response answered from the
origin's record gets fresh ids, so a tool the fork runs live never repeats the origin's
key (a fork re-keys actor ids, `domain.ForkRekey`, never call ids, which name no
actor). A script tool says what a call does with `annotations` (`ToolDef.annotations`:
`readOnly`, `idempotent`, `destructive`; the manifest's `agents.<a>.tool_annotations`,
checked at build: never `readOnly` with `destructive`, and none of the annotations a
turn sets from another surface), carried to the `LoopTool` the loop builds for it, so
the resume rule, the cycle guard and a fork read them as for any tool: a crash
mid-handler follows the tool's `interrupted` setting (§3.1 "Resume"), by default
running a read-only or idempotent one again under the same key, destructive or not,
and journaling any other "outcome unknown" without running it again; the key is what
lets the service it reached say whether that call landed, and what makes a repeat
harmless for a tool that declares `idempotent`. An MCP tool's default comes from its
server's hints (`readOnlyHint` or `idempotentHint` replays; `destructiveHint` counts only
for a fork), and the deployment's tools file may set it per server
(`mcp[].interrupted: {<tool>: <setting>, "*": <setting>}`). A client tool's call is answered
by the client, which reads the call id with the call (`call_waiting`); a mock tool is
answered by the model and runs nothing, so it has nothing to hand a key to.

**A tool's result: output, hooks, mocks** (`docs/2026-10-21-design-eval.md` §5.6, built
2026-10-21). A script, module or client tool may declare `output`, its result's JSON
Schema (the node's subset, `jsonschema/`; `domain.LoopTool.Output`, the manifest's
`agents.<a>.tool_output`), and two hooks around its handler, `before` (the arguments the
handler gets) and `after` (the result the model reads; the tool's state management).
The handler is the unit an answer stands in for: a fork's record or stub, a client's
answer, an external completion, a mock's generated answer. Whoever answers, the loop
runs `before`, takes the result, validates it against `output` (a break fails the call
with `tool.invalid_output`, not retryable: the model reads the error, never the result)
and runs `after` over it (`loop.runTool`, one place for every kind of tool), so the
agent's state is derived the same way from a stand-in as from the real call. The call's
record is its result item: the output the model read, its cost, and, when `after`
changed the result, the handler's result beside it (`arbor.handled`, `ItemMeta.Handled`),
which is what a fork's recorded mode replays (and `after` runs over again). A **mock
tool** is one with `output` and no handler (`LoopTool.Mock`, the manifest's
`mock_tools`): the loop answers it with the agent's model in JSON mode
(`model.Request.Format` `json`; `loop.GenerateResult`, a recorded model call: an
exchange, metered as a model call), its result item marked `arbor.intercepted:
"generate"` (the intercepts' mark, §2.12). The environment decides whether a node runs one: settings `app.tools.mock`
`generate` or `refuse` (the default), the refusal a blocking detail of the revision
check and of session creation (`domain.MockToolDetails`, field `tools.mock`, code
`refused`), as a refused capability is. Platform tools declare no output and are never
mocked.

**A typed final reply** (built 2026-11-06; `loop/reply.go`, `domain.ReplyDecl`,
`model/structured.go`; public prior art: the structured output of the OpenAI Agents SDK,
Pydantic AI's native and prompted output modes, LangChain's `response_format`). An agent
declared `agent(...).reply(schema, { retries? })` (the manifest's `reply: {schema,
retries}`: an object schema of the node's JSON Schema subset, the one a tool's `output`
uses; `retries` 0 to 5, default 2; checked at parse, the subset by lint
`agents/bad-reply`; never on an actor) holds the model to that schema for what it finally
says.

- *The request.* Every model call of the agent's turn asks for the schema
  (`model.Request.Format: json_schema`, `Schema{Name, Schema}`, the name the
  definition's), and no call streams: a fragment of JSON is of no use to a client, and a
  reply that fails the check would have to be retracted. The client gets the reply whole
  as one outbox entry when its step commits; interruption and redirect still cancel the
  call through its context, as they do a streamed one. Each candidate is asked natively
  or in its instructions by its `structured` (§3.2).
- *The check.* A final reply (a response with no calls) is read as JSON: the whole text,
  or failing that the one fenced block, or the outermost object in the text. It is held
  to the schema with the checker a tool's `output` uses. A reply that passes is the
  reply: `LoopResult.Reply` its JSON as extracted, `ReplyValue` the value. It is not
  screened as a leaked tool call (an object the schema admits could look like one); a
  reply that is not JSON as a whole is screened first, so a leaked call gets the guard's
  own retry, not one of the declaration's.
- *A retry.* A reply that breaks the schema costs one of the retries: the response stays
  journaled as the model wrote it, the next call's window carries a note naming every
  problem the checker found and never the value (a window source, after the leaked-call
  note), and the model is asked again. Each is audited (`reply.invalid`, with the attempt
  and the count of problems), counted on the turn's span (`reply.invalid`), and noted on
the ledger: a `reply_invalid` note in the step of the model call it refused, with the
attempt and each problem as the retry's note names it (defect pass P4, 2026-11-07; a
resumed turn's journaled reply, refused in a later activation, gets none).
- *Out of retries.* The turn fails with `model.invalid_reply` (the `model.<class>`
  family a failed call's exchange records), not retryable, with every problem in its
  reason and details, and no reply is sent. The agent parks at once, whatever the crash
  policy, with reason `invalid_reply` and an `error` entry that carries the failure (§2,
  the park's reasons): the loop already asked the model as often as the declaration
  allows, so running the turn again would spend every retry once more for the same
  answer. The batch is consumed. An agent that should answer anyway declares
  `onModelFailure`: the hook is handed the failure and may `ctx.answer(value)` in the
  model's place, and then the reply leaves typed and nothing parks.
- *Every path.* The closing call (the step budget spent, a cycle stopped) and the
  exhausted budget's one call are held to the schema with the same retries; a retry of a
  closing call is a closing call still (tools off, its directive), and a retry after the
  exhausted call is allowed past the budget's one call. A resumed turn whose journal ends
  with the reply re-emits it with its value, without a model call; a journaled reply that
  breaks the schema is asked again, with the note. A fork's recorded response is checked
  as a live one is. An interim reply (text beside calls) stays text, never checked.
- *The host.* The script host's emit is the one enforcement point: no final `reply`
  leaves a typed agent without a `value` that passes its schema, whoever wrote it (the
  loop, `ctx.answer(value)` from `beforeTurn` or `onModelFailure`, `afterTurn`'s edit of
  `result.value`, a hook's own emit); a reply marked `interim` is exempt. The entry is
  `{text, value}`: `text` the value's JSON, so the transcript, the CLI and every reader of
  text keep working. A typed child's report carries the same body, so its parent's
  `report` hook reads `value` and its model reads the text. The journal's assistant item
  is what the model wrote.
- *The contract.* The schema of each typed reply is in the app's contract by definition
  (`Contract.Replies`, omitted when there is none) and in the declaration diff's
  `replies` section; the retries are not.

**The run tool** (built 2026-11-05; `loop/program.go`, `script/program.go`, the seam
`domain.ProgramHost`; public prior art: CodeAct, the "code mode" tool calling several agent
SDKs document). An agent declared `agent(...).run({ maxCalls?, timeout? })` (the
manifest's `modules.run`: `max_calls` 1 to 500, default 50; `timeout` at most 10m,
default 60s) is offered `run`, whose argument is a short program the model writes:
JavaScript, the body of an async function. The script host runs it in a VM of its own,
made for the run (nothing of the bundle in scope: no `ctx`, so no send, spawn or state
write; no host object; no other agent's tools), with the agent's tools bound under the
global `tools`, nested by the dots of a name where every part is an identifier and no
shorter tool's name is a prefix of it (`await tools.billing.lookup({ id })`), by the
whole name otherwise (`tools['a.b']` beside a tool `a`; `domain.ProgramToolPaths`). A
batch of calls, a loop over pages or a filter over results is then one model response,
and what the model reads back is what the program returned. The tool's description
carries the callable tools as TypeScript (`script/tsgen` over each tool's parameters and,
where it declares `output`, its result), rendered again for every model call; nothing is
compiled at run time.

- *What a program may call*: the agent's table for the activation as the model is
  offered it, less `run` itself and the platform's own tools (`domain.ReservedToolName`,
  the line a fork's intercepts draw: `spawn`, `send`, `broadcast`, `join`, `close`,
  `end_session`, `set_status`, `set_label`, the tool and skill loaders, `supervisor.*`); the
  built-ins (`get_time`), the registry's and MCP tools, the bundle's script tools, a
  loaded skill's tools and a declared module's tools (memory's, artifacts', `search`,
  `read`, and the transcript's `recall`) are callable.
- *A load beside a run call.* A response that calls `run` and a loader (`tool_load`,
  `tool_unload`, `skill_load`, `skill_unload`) runs the loaders that come before the run
  call first, and the run call and the rest once they settled: the program may call what
  they loaded (the model's intent), and its table is the one at its start, kept to its
  end. A loader after the run call in the same response is not applied; its result is
  `{"loaded": false, "unloaded": false, "note": …}`, which tells the model to call it
  again in its next response (`loop/calls.go`, the before-call stage "load after a run").
- *Every inner call is a step.* An inner call goes through the loop's stages as a call of
  a response does (`judge`, `dispatchOne`, `settle`, the after-call stages: the tool's
  `before` and `after`, the output check, guardrail rules and caps, `max_repeat_calls`,
  the cycle guard, approvals and client tools, a fork's record and intercepts, mock tools,
  the meter, which counts it as a tool call, its `arbor.tool.call` span under the
  program's `arbor.tool.program` and its progress frames), and its outcome is committed
  at once as a step entry of role `run` (`{role: "run", run, id, kind: "call", phase:
  "done", name, args, output | error: {code, reason}, arbor: {cost}}`; a result past the
  threshold a placeholder, as a call's is), never a conversation item: the window holds
  the `run` call and its result, not the inner calls. A new role beside the host seam's
  `host`: the loop writes and matches these entries (the host seam's are the sandbox's),
  scoped to a run call, with a `begun` phase the host seam lacks. An inner call's id, its
  idempotency key (`ctx.idempotencyKey`, `ToolCall.ID`, `_meta.idempotency_key`), is the
  run call's id, a hash of its tool and canonical arguments and its occurrence among the
  program's calls of them (`<run id>.<hash>.<n>`), counted in the order the program made
  them, so two calls under `Promise.all` are told apart.
- *The program is data*: the `run` call's arguments, in the journal; the session pins
  its definition, so a resumed turn runs the code it ran before.
- *A crash.* `run` is annotated idempotent: it is safe to run again by construction, and
  the resume rule runs it again. The program runs from the top; a call with a record
  returns it and sends nothing. A call with no record that was in flight (a `begun` entry
  committed before it was dispatched, written only for a tool whose setting is not
  replay, since a rerun is what one of those gets anyway) follows the resume rule for
  its own tool's interrupted setting: replay runs it again under the same key; ask holds
  it as an interrupted approval (the run call held with it, as for any held inner call);
  park parks the actor, and after an operator's unpark reads unknown; unknown throws
  `tool.outcome_unknown` into the program (`loop.OutcomeUnknown`), recorded so a second
  resume takes the same branch.
- *Holds and stops.* A held inner call (an approval, a client tool, a hold its tool
  returned) stops the program and holds the `run` call unanswered, the held call in the
  record (`state.held` names the inner call: its tool, arguments and id, which the answer
  posts to); the answer resumes the turn, the program runs again from the top, recorded
  calls hand back their records and the held one its answer (an approved one runs under
  the id it waited under). A step the meter's stop cuts ends the turn the same way, and
  resumes by the same rule.
- *Time and chance.* `now()` (milliseconds) and `random()` are recorded the same way
  (`kind: "now" | "random"`, with the value), and the sandbox's `Date.now()`, `new Date()`
  and `Math.random()` read them, so a rerun cannot branch another way; a draw rides the
  next commit of the program (until then nothing computed from it has left the turn).
- *What comes back.* The return value, as JSON, is the `run` call's result under the rule
  every tool result follows: `{"result": <value>, "logs": [...]}`, the `console.log` lines
  kept (at most 50, 500 bytes each, 8 KiB in all). A program need not end in `return`: when
  its last statement is an expression (a call of a function it defined, `main()`, or the
  object it means as the answer) that expression's value is its value, as a notebook
  cell's is; when it does nothing but declare functions, its `main` (or the only one) is
  run; and one that still comes to nothing gets `"note"` beside a null result saying to
  end with a return (`script.impliedReturn`; seen live on 2026-11-05, a small model wrote
  both shapes and read null back). A thrown error is the call's error, with
  the line it threw at and the lines logged. An inner call that fails throws an `Error`
  the program may catch, with the tool error's `code` and `reason` (`tool.blocked` for a
  guardrail's refusal, `tool.unknown` for a tool a program may not call).
- *Limits.* Past `maxCalls` the next inner call throws `tool.max_calls`; past `timeout`
  the program is interrupted (a call in flight finishes and is journaled) and the `run`
  call fails. Both are tool errors the model reads; neither crashes the turn. Above them
  stands the stalled-turn watchdog: every inner call marks the turn active, and a program
  that makes none for the stall timeout is a stalled turn like any other.
- *Known cost.* A resumed program replays every recorded inner call before it reaches
  live work: ledger reads (the run call's epochs), nothing sent.

**Progressive loading.** When the selectors resolve to more than `threshold`
registry tools (24; `loading: all` disables), the model is offered the platform and
module tools, the bundle's, the `core` tools and the loaded set, plus `tool_search`,
`tool_load` and `tool_unload`; the loaded set (`AgentState.Tools`, least recently used
first, at most `max_loaded` 32) commits with the loading call; a deferred tool called
before it is loaded is a quiet block telling the model to load it. The tail says how
many more are available.

**Skills** are the same idea for knowledge: `manifest.skills[name] = {description,
prompt, tools}` (the prompt a declared prompt, so it ships with the bundle and is
pinned per session; the tools script tools), an agent listing the ones it may load
(`skills: [{name, loaded}]`, at most `max_skills` 3). `skill_list`, `skill_load` and
`skill_unload` are offered when an agent lists skills; a load past the bound is an
error, not an eviction; the loaded set is `AgentState.Skills` and commits with the
loading call; a loaded skill's prompt is a `[skill: <name>]` block of the tail, never
the instructions, and its tools join the offered set from the next call. A skill
tool called while its skill is unloaded is a quiet block.

**Reference files.** A bundle ships `docs/**/*.md` and `.txt` (at most 2 MiB) as the
manifest's `doc_files`; an agent with `.docs({search: true})` gets `search` and
`read` over them through the artifacts module's search (BM25, `textindex`), beside the
searchable artifact kinds.

### 3.4 Resource modules

A module (`module.Module`) is compiled into the node, registered with
`arbor.WithModule` (the memory, artifacts, console, outbound, schedules, quality, coding and connections modules by default), declared by a bundle
under `uses.<name>` and checked at every publish (`Declare`: an unknown module or a
refused declaration fails the publish under `uses.<name>`). A session pins the
accepted declarations (`SessionParams.Uses`) and the roles' grants (`May`).

| Face | Go | Rule |
|---|---|---|
| to the catalog | `Declare(decl) (Declared, error)` | validates and pins the bundle's declaration |
| to the kernel | `SessionClosed`, `SessionDeleted`, `SessionForked(from, to, at, asOf)` (asOf: the time of the origin's entry at `at`; zero: as the module stands); `ActorForker.SessionForkedAs(…, asOf, actors)`; `SessionExport(session) (json, error)` | owed by the kernel's store, written with the end that owes them (§2.11), made right after it and on every sweep, acknowledged once the module returned no error: at least once, so idempotent, also when made again later (a fork made again keeps what the fork wrote since; a close or a delete made again after the delete brings nothing back). A failure is logged, recorded as `module_failed` when the end's own delivery fails it (but a `SessionDeleted`'s: the ledger is gone) and stays owed. `SessionExport` is no owed call: it reads what the module keeps for a session for its archive (§2.13), the same bytes for the same state; its failure stops the archive, which is retried whole |
| to behaviors | `For(ActorScope, Declared) Capability{Tools, Methods, Context}` | a method is reached as `ctx.use('<m>').call(method, args, {id})`; a tool through the loop; `Context` is text for the window per call |
| to the edge | `Routes() []Route{Method, Path, Action, Needs, Scopes, Handler}` | mounted at `/v1/apps/{app}/m/{module}/…`, and a `GET` route under `view/` also at `/v1/admin/apps/{app}/view/{module}/{rest}` (operators only: the console's projections, `docs/2026-11-08-design-console-views.md`); `Needs` is `app`, `partition`, `session`, `any` or `operator` (the app scope of a module no app declares, the quality module's); `module.Serve` checks the route's action before the handler, default closed; `Scopes` are coarse scopes the caller must hold beside it, for a route that runs the node's own use cases on the caller's behalf (the quality module's conclude: `settings:write`), checked at the edge and again by `module.Serve` |
| to access | `Actions() []Action` | `<module>.<verb>`, grantable to roles as `may`, narrowed `<module>.<verb>:<item>` or `<module>.*` (the kernel's `ledger.read` takes no narrowing: publish refuses `ledger.read:<item>`; `session.upload` is the kernel's too) |
| to the console | `Views() []View{Name, Title, Kind (list | component), Route, Columns}` | a tab per declared module |

`CallInfo{CallID, Session, Actor, Identity, Handle, Emit, State, UpdateState, Journal}`
is what a method or tool receives. A write is idempotent on the call id: a tool's is
the loop's call id; a method's is the given id, `tool:<call>/<n>` inside a tool
handler, else `turn:<actor>:<first message>/<recorded call name#occurrence>/<n>`, so a
resumed turn names the same ids; a route's is `Idempotency-Key`. A module imports
`domain` and `module` only (the artifacts module also `jsonmerge`, `jsonschema`,
`textindex`; the console module `jsonmerge`; the outbound module the workspace module's `egress`, the address guard), its stores their module, and no module imports another
(`internal/boundaries`). `moduletest.Run` is the check every module's tests call.

The edge resolves the caller and the scope per request (`usecase.Callers.Resolve`):
`session` is a session of the app and the caller's seat there with the pinned grants;
`partition` is the caller's standing, the newest session of the partition where the
caller is a present participant, with the latest release's grants; `app` has no
participant; `any` picks by `?session=`, else `?partition=`, else the app. Operators
and the service audience pass every action.

**Memory.** Notes are notes; scope is a filter: how far a note reaches (`session`,
`partition`, `app`) and among whom (`actor`, `definition`, `subtree`, `all`, or a
declared group), written `<across>/<among>`; an agent's private working memory is
`session/actor`. A note (`memory.Note`) has `App`, `Partition` or `Session`, `Among`,
`Owner`, `Key`, `Description`, `Text`, `By`, `CallID`, `Version`, `UpdatedAt`.

| Declaration `uses.memory` | Meaning |
|---|---|
| `groups: {name: [definitions]}` | named sets of definitions a note may be among |
| `notes: {key: {across, among, description}}` | declared keys at a fixed place; their full text is pushed into every window that sees them |
| `scopes: ['session/definition', 'app/all']` | where an undeclared key may be remembered beyond working memory |

| Face | What |
|---|---|
| tools | `remember {key, text, description, scope}` (snake_case keys and short texts for working memory, no text shaped like a credential or a card number under any key, the key's name never read for it, no echo of the conversation), `recall {key}` (a missing key answers the keys it has), `forget {key}` |
| methods | `read`, `write`, `list`, `delete`, all over `{key, text, description, scope, owner}`; `ctx.memory.*` is sugar |
| context | the declared notes' text under `Notes (app | partition | session | shared with your parent and siblings | yours):`, then `Working memory:` as an index of key, scope and description |
| routes | `GET|PUT|DELETE /notes[/{key}]` at the app (an operator names `?session=` or `?partition=`), `/session/notes[/{key}]`, `/partition/notes[/{key}]`; `?scope=`, `?owner=`, `Idempotency-Key` |
| actions | `memory.read`, `memory.write` |
| view | `notes` (a list) |
| store | `Put`, `Delete` (idempotent on `{app, session, by, id}`: a repeated call returns its first result), `Get`, `List(filter)`, `DeleteSession`, `CopySession(owners, asOf)`; tables `memory_note`, `memory_note_revision` (a session note's history: one row per stored write and per delete, read only by a fork, trimmed with the session) and `memory_call` on the node's handle |
| lifecycle | closed keeps everything; deleted removes the session's notes; forked copies each session note as it stood at the fork's `asOf`, from the notes' history (one rewritten after the position reads its earlier text, one deleted after it is copied, one written after it is absent), with owners renamed and the history up to `asOf` carried, partition and app notes shared; export is the session's notes (`{"notes": [...]}`) |

Visibility is one rule (`memory.Visible`): same app; a session note from its
session, a partition note from its partition; among all for anyone; the others by
owner (the actor, its definition, its spawn group, its group's definitions). A
declared key is written at its declared place only, and an undeclared key in
working memory or at a scope `scopes` lists, by every writer (`memory.Within`, a
`req.invalid` with the `scope` detail `declared` or `not_allowed`; the operator
too since 2026-11-04, defect pass D4: an operator's `PUT` of a declared key with
`scope: "partition"` had stored an undeclared note at `partition/all`); a
participant writes declared notes among all; an operator any note the
declaration allows, an actor's working memory with its `owner`, and deletes any
note (a note an earlier declaration allowed is still removed). A write of identical text stores nothing
(`unchanged`); every other call writes a version. The `by` stamp is the actor id, or
`operator:<subject>`, or `participant:<subject>` for a participant.

**Artifacts.** Named, versioned documents: `kind/name@version`. A kind is declared
under `uses.artifacts.kinds.<kind>: {description, schema, mime, across (session |
partition | app), agents (self | subtree | all | [definitions]), search (none |
lexical | hybrid, which runs lexical)}` (no `owner`: every kind's instances may have
one, and the flag is refused); a kind with a schema is structured (one JSON
value, patched by RFC 7386 merge patch and validated after), otherwise text with a
mime, default `text/markdown`.

| Face | What |
|---|---|
| tools (for an agent whose definition lists kinds with `.artifacts([...], {write, maxPins})`) | `artifact_list {kind, prefix}`, `artifact_write {kind, name, content, if_version, owner}`, `artifact_patch {kind, name, patch, if_version}`, `artifact_delete`, `artifact_pin`, `artifact_unpin`, `read {ref, section}` (an artifact or a `docs/` path; the journal keeps a placeholder), `search {query, in, limit}` |
| methods | `list`, `get`, `versions`, `write`, `patch`, `delete`, `search`; `ctx.artifacts.*` is sugar |
| context | each pinned artifact as `[artifact: kind/name@v]` with its content (at most 2 pins, 8 KiB each), then an index of the names the agent may read, newest first, at most 30 |
| routes | `GET /items` (`?kind=`, `?prefix=`, `?mine=`), `GET|PUT|PATCH|DELETE /items/{kind}/{name}` (`?version=`, `ETag`, `If-Match`, `Idempotency-Key`, the body is the content), `GET /items/{kind}/{name}/versions`, `GET /search` (`?q=`, `?kinds=`); every route `Needs: any` and checks `artifacts.read` at the edge, the read routes also admitting a signed-in participant (`OwnerAdmits`), the write routes a participant granted any of the module's actions (`GrantAdmits`), the write rule inside |
| actions | `artifacts.read`, `artifacts.write`, `artifacts.create`, each narrowable to a kind (`artifacts.create:sheet`); a write grant reads; create creates an instance its creator owns and writes the ones the caller owns |
| view | `browser` (a component) |
| store | `Put`, `Delete`, `Get`, `List(filter)`, `Versions`, `DeleteSession`, `DeleteScope`, `CopySession`; the table `artifacts_version` with a unique call id per instance; content in the node's blob store under the session, or a home of the module's for a partition's or the app's (`artifacts~<app>~p~<p>`, `artifacts~<app>~app`) |
| lifecycle | deleted removes the session's rows (their content stays in the session's home, which the purge removes); export is every version of every instance in the session's tree (`{"versions": [...]}`); forked copies, as of the fork's `asOf`, each session-wide instance's versions written at or before it (its newest then is the fork's latest; a name created after is absent, one deleted after is live) and agent-private ones to the renamed actors, partition and app instances shared |

One set of operations serves every caller: `Write` replays a repeated call id before
any other check, refuses a stale `if_version` (`conflict.artifact_version`), stores
nothing when the content, mime and owner equal the current version's (`unchanged`),
holds a version to the kind's limits (256 KiB structured, 2 MiB text, 1000 names per
kind; settings may change them), answers what changed in a structured write, and
emits `artifact_written` or `artifact_deleted` on the writing actor's outbox for no
one. A participant's access to an instance of kind K (2026-11-05: creating takes a
grant; the creator owns): it reads it with `artifacts.read` or `artifacts.write` on K,
or as its owner (whatever its role is granted, nothing included); it creates one (no
latest version, or the latest a delete) with `artifacts.write` or `artifacts.create`
on K; it writes, patches or deletes an existing one with `artifacts.write` on K, or as
its owner holding `artifacts.create` on K. So every participant write traces to a
grant: an owner granted neither reads its own and writes nothing, and a role granted
only `artifacts.read` creates nothing. A write admitted only by creating or by
ownership is conditional on the version it was judged against, so a writer that
created (or deleted and created) the name in between makes it
`conflict.artifact_version`; a caller who sees an instance only as its owner is shown
the versions of that instance (those after the last delete before it), never an
earlier instance's of the name. The owner is set when an instance is created
(or created again after a delete, its new creator's) and never moved by a later
write: the signed-in participant who creates it through the edge (a service writing
for a participant counts as that participant), the present participant an actor's
write names (`owner`, on any kind), or nobody (an actor naming none, an operator). At
the routes a participant granted nothing of the module reaches the read routes
(`artifacts.OwnerAdmits`) and is shown only its own; a write through the routes needs
some grant of the module, its own instance included. Sharing by an owner is not built.
Search is BM25 over the live versions of the searchable kinds the caller may read
(and, for a participant, its own instances of any kind), per (app, scope,
kind), every key of the session's tree included (an agent's private cells, as the
list reads them), plus the bundle's reference files.

**Console.** An app's configuration, prompts, revisions, stats and draft, its code as
builds, and the fleet's model providers, as tools for an agent (`docs/2026-10-07-design-drafter.md` §4.1, §7.3), so an
agent drafts an app's changes, or writes a new app, as an operator does in the console: the
meta layer, an app that watches and mutates other Arbor apps from inside Arbor. Arbor ships
no app on it since the drafter, its only tenant, was removed (2026-10-25,
`docs/2026-10-25-design-agent-cli.md` §3); its tests run it on a test bundle, and its overlap with
`arbor:node` is open (`docs/tasks.md`). Declared `uses: { console: {} }` (anything else is
refused); no store, no lifecycle work, no routes, actions, views or methods. A tool
runs as `CallInfo.Identity` (a turn's identity, `domain.Activation.Identity`, rides
the turn's context) with the scopes the node's authorizer gives it, and is refused as
the edge's route for the same read or write is (`domain.Identity.Refusal`). The root
wires seven interfaces (`console.Sheets`, `Drafts`, `Prompts`, `Revisions`, `Stats`,
`Sources`, `Providers`) to the use cases (`console_module.go`, `console_sources.go`); nothing
publishes a revision.

| Tool | Answers | Scope |
|---|---|---|
| `read_sheet {app, release?}`, `read_reference {section?}` | `{markdown}` (unavailable until the sheet and the reference are built) | `admin:read` |
| `read_configuration {app}` | `{configuration, draft, staged_paths}`: the draft's document when one is staged, else the live one, without `version`, `updated_at` or any null field | `admin:read` |
| `list_prompts {app}`, `read_prompt {app, id, ref?}` | `{prompts: [{id, latest: "v4", tags, updated_at}]}`; `{id, version, text, tags}` | `admin:read` |
| `list_revisions {app}`, `read_revision {app, r}` | `{revisions: [{number, release, settings_version, labels, note, published_at}]}`; the revision view | `admin:read` |
| `read_stats {app, by, window}`, `review {app}` | the stats; the draft's review (no draft: an empty review, `changes: []`, no blocks); `review` is also the module's one method, for a bundle's code | `admin:read` |
| `list_providers {}`, `list_models {provider, all?}` | the fleet's model providers (`docs/2026-10-08-design-providers.md` §4): `{providers: [{name, api, note, listing, models_offered, models_listed}]}` by name (no endpoint, no credential; none: `[]`); `{models: [{id, offered, price, note, reasoning}]}`, the offered models only unless `all`, `price` `{input, output}` in dollars per million tokens (the price sheet's when it names the id, else the one typed on the provider; `null` when neither), `not_found.provider` | `admin:read` |
| `stage {app, patch: {configuration?, labels?, ingresses?, release?, note?}}` | `{draft, changes}`: an RFC 7386 merge patch over the draft's configuration (an object; a field the configuration lacks is refused), labels and ingresses set per entry (null drops one), release and note replaced; a draft is started on the live configuration and the newest revision when none is staged | `settings:write` |
| `discard {app}` | `{}` | `settings:write` |
| `list_apps {}` | `{apps: [{app, latest_release, latest_revision, saved_only}]}`: every app with a build; `saved_only` when it has no release | `admin:read` |
| `read_sources {app}` | `{entry, files: {path: text}, digest, created_at}`: the newest build's sources; `not_found.build` when none | `admin:read` |
| `write_sources {app, files, entry?}` | `{digest, ok, diagnostics}`: a build through the editor's use case (`usecase.Build`, neither flag), never a release; files are the whole set, entry defaults to `app.ts`; a failed build is not stored; a request the build refuses (entry not among the files) is a failed build with diagnostics | `admin:read` (the editor's Save) |
| `check_build {app}` | `{digest, ok, diagnostics}`: the newest build's sources built again | `admin:read` |
| `release {app, note?}` | `{release, digest}`: the newest build tagged as the next release (`Release`), refused (`req.invalid`, the errors in the reason) when it does not build clean | `bundles:publish` |
| `read_example {name?}` | `{name, readme, files}` of an example in the binary (`examples/seed/<NN-name>`, `care-ts`); none: `{examples: [{name, summary}]}` | `admin:read` |
| `read_guide {section?}` | `{section, markdown}`: one `## `, `### ` or `#### ` section of `docs/scripting.md` (embedded) up to the next heading of its level or above (a `## ` chapter to the next `### `), by its heading (number optional, case ignored), else loosely (a part of a heading, or each word beginning one of its words, plurals ignored: "models" is "Model roles"); none: `{sections}`; no match: `not_found.section` listing the headings | `admin:read` |

A staged draft never holds a null (a field a merge patch nulls inside a list it replaces
is dropped). The module's context face: an agent whose state names an app under the
module's key (`state.console.app`) has that app's
capability sheet (with the draft; cut per section) and configuration (the draft's, else
the live one) in its window at every model call, read as the turn's identity, a few
thousand tokens at most.

A diagnostic is `{file, line, col, code, message, severity, fix?}` (`docs/scripting.md`
"Linting"): `code` the lint rule, tsc's `TS<n>` or the stage, `message` what to change
(without the code's prefix), `fix` the text to write at the position when the rule knows it.

**Outbound.** The stream of the root a session talks to, pushed to a receiver outside
(`docs/2026-10-04-design-resource.md` §5). Declared on an ingress, never in a bundle
(`uses.outbound` in a bundle is refused at publish): the ingress's `outbound: {kind,
url, credential, auth, headers, types, timeout}`, written through the draft, `kind`
`webhook` (built) or `sqs`, `kinesis`, `kafka` (refused at use,
`unavailable.outbound_kind`); the credential and a credential-looking header are
references (`secret:<ref>`, `${NAME}`), never literals, since every operator reads an
ingress. A session opened through an ingress with a target pins it, keyed by the
ingress, on its entry root, as `uses.outbound` (`domain.OutboundDecl`).

| Face | What |
|---|---|
| lifecycle | `SessionOpening` (`module.SessionOpener`, before the kernel writes the session) opens the session's cursor, one per (session, ingress), at position 0; closed drains and marks done once the pump owes the root's stream nothing; deleted removes the cursors and the log; forked does nothing (a fork pushes nothing); export is the cursors and the log without the target |
| delivery | its own loop (`runtime.Deps.Services`): one `POST` per entry in position order, `Idempotency-Key: <session>:<ingress>:<pos>`, the body `{session, ingress, app, pos, entry: {kind, agent, payload, for, at}}`, `X-Arbor-Signature: sha256=<hex HMAC>` (or `Authorization: Bearer` with `auth: bearer`), the declared headers, the trace context; 2xx advances, 5xx, 429, the network, the guard or an unresolved credential retry with backoff (1s doubling to 5m), another 4xx dead-letters; through the node's egress (`egress`, `--http-allow`, `WithHTTPTransport`) |
| store | `Open`, `Cursors`, `Claim` (a lease per cursor: one node delivers it), `Advance`, `Fail`, `Close`, `Finish`, `Attempts`, `Remove` (one cursor and its log), `DeleteSession`; tables `outbound_cursor` (with `runtime`, `format`), `outbound_attempt` |
| run-time targets | an edge's receiver of one actor's stream, registered while the session runs (`Module.AddTarget`, `RemoveTarget`, `Targets`; `Cursor.Runtime`): delivered from the position it was registered at, its values literals the module never resolves as references (a client gave them), its body made by a formatter the root hands the module by name (`Deps.Formats`, `Cursor.Format`; the a2a kind's makes the protocol's StreamResponse), skipping what the formatter skips and done after the entry it calls final; the A2A push configs are these (§5.1) |
| reads | `GET /v1/admin/sessions/{id}/outbound` (operators), `arbor admin session outbound`, the console's session page; no routes, actions, views, tools or methods of its own |
| telemetry | span `arbor.outbound.deliver`, `arbor.outbound.deliveries` by `outbound.outcome`, `arbor.outbound.latency_seconds` |

**Schedules.** An app's schedules fired on the node's clock
(`docs/2026-10-04-design-resource.md` §6, §2.1 "Schedules"). Declared by the bundle at
`bundle({ schedules })` (`Manifest.Schedules`), never under `uses` (refused at
publish), armed by the environment's `schedule.<name>`; no session pins them. A
firing is Arbor's own machinery and may post to an internal root.

| Face | What |
|---|---|
| lifecycle | nothing per session beyond the firing log (every call a no-op, export `{}`); a purge (`module.SessionPurger`) clears the purged session's id and error text from the firings that reached it and keeps the firings and runs, the schedule's own history; a partition's erase pauses the schedules that fire into it (§2.1 "Schedules") |
| firing | its own loop (`runtime.Deps.Services`): reads every app's schedules (`usecase.ScheduleSource`: the latest release's declarations, the live settings), arms each armed one's run at the spec's next tick (UTC), fires each due tick through the root's hook (`schedules.Poster`: `usecase.FireSchedule`, `PostToPartition` as `app:<app>`), `skip` asking first whether a session runs; a missed tick fires once, a paused one passes, a failure retries with backoff (5s doubling to 5m) within its tick |
| store | `Arm`, `Runs`, `Claim` (fenced on the tick, a lease: one node fires it), `Record`, `Advance`, `Firings`; tables `schedules_run`, `schedules_firing` |
| reads | `GET /v1/admin/apps/{app}/schedules`, `POST …/schedules/{name}/pause` and `/resume` (operators), `arbor schedules`, the console's Schedules tab; no routes, actions, views, tools or methods of its own |
| telemetry | span `arbor.schedules.fire`, `arbor.schedules.firings` by `schedule.outcome`, `schedule.name` |

**Quality.** An app's evals and their grades, and the offline work beside them: cases,
benchmarks, experiments with their candidates, runs with their replays, probes, and the
console's views (`docs/2026-11-08-design-eval-v2.md`, built through its third wave;
`docs/2026-10-04-design-resource.md` §7). The operator's, not the app's: always on, never declared
(a bundle's `uses.quality` other than null is refused), its routes operator routes
(`Needs: operator`, `domain.ModuleNeedsOperator`: the app scope with no declaration and
no participant, so only an operator or the service holds `quality.read`,
`quality.write`, `quality.run`). Every route is under `/v1/apps/{app}/m/quality`.

| Face | What |
|---|---|
| lifecycle | a follower (`module.SessionFollower`): told of every session about to be written, it pins `uses.quality: {monitors, labels}` on a live one its monitors that are on admit (revision, partition, ingress), so the kernel tells it the opening (the follow opened at position 0), owes it the close (the follow marked closed, every due grade of the session pulled forward to now) and the delete (the follow dropped), and asks it the drain (refused, retryably, `conflict.quality_undrained`, until the follow is read through and nothing of the session is due); a fork does nothing; export `{}`; an archive and a purge both leave the cases cut from the session whole (a prefix is a file, not a session; a case is a deliberate copy that outlives a purge, removed by deleting the case or erasing its partition), and a purge (`module.SessionPurger`) removes the session's grades as a live session, its matches, its follow and the probe runs of it, its outcome naming the cases left (`module.PurgeKeeper`, `kept`); a partition's erase (`module.PartitionDeleter`) does the same for the cases whose origin is the partition and removes the grades, matches and follows that record it, and a step that fails leaves the cases standing so the next call finishes; benchmarks and experiments are the app's and stay |
| matcher | an eval's (`module/quality/match`, imports domain only): `when` a tree of `actor_ran {definition}` (a turn), `tool_called {name}` (the call to the step that took its result), `message_arrived {kind, root}` (the turn it woke), `cap_fired` (the step that reached it), `session_closed` (the whole ledger), `label_set {key, value}` (the step whose `arbor.labels` note set it), `and`, `or`, `not` (an `and`'s later operand); `once`; the window (`extend`: `subtree` until the parent's next step, `steps` N past, `close`) and the context (`turns`, `actor`); read by `Stream` (an entry at a time) and `Match` (whole), which agree; a slice is `{from, to, fork, actors, partial}` |
| grades | an eval (`quality_eval`, versioned; a note, the matcher, checks, at most one judge `{agent?, rubric?, score?}`, the default rule: a failed check 0, else the judge's named score, else 1) grades a session's reading (`GradeLedger`): each moment's checks against its window, the judge (the shipped `grader`, or a root of the app) asked once when none failed, fed the context with the window marked, its named scores 0..1 the grade and the measures; one `quality_grade` row per moment and source (keyed by session, version, slice start and the source's key: `on_demand`, `monitor:<id>`, `run:<id>`, `probe:<id>`; version, slice, verdicts, value, measures, cost, the session's ingress, revision and arm, its run, and its `source`: `{kind: on_demand}`, `{kind: run, run, run_kind: experiment \| holdout \| benchmark}` or `{kind: probe, probe}` or `{kind: monitor, monitor}`), a regrade from the same source replacing it, two sources' grades of one moment both kept; `POST /grades {eval, session}`, `GET /grades?eval=[&run][&live][&by=revision\|arm\|source]` (paged, with the aggregate: a mean and a count per group, `quality.Aggregate`) |
| cases | immutable but for their marks (`holdout`, `regression`; `PUT …/{owner}/cases/{case}`), each with exactly one owner, an experiment or a benchmark (`POST /cases {experiment \| benchmark, name, origin, slice?, intercepts?, seed?, scenario?, feed?, until?, holdout?, regression?}`); a slice of the session takes the original's grades of it and, by default, the until of its extent; keeping a case into another owner copies the row (`POST /cases/{id}/keep`), the prefix shared, the copy's `source: {case}`; a case's `source` is the grade, the probe or the case it came from; an experiment's case is held out by its policy's share by default, a benchmark's is tuning; a regression check is a benchmark's |
| monitors | `quality_monitor`: `{id, name?, note?, on, filter: {ingress?, revision?, partition?, labels?}, sample: {rate (0..1, 1 by default), ceiling? (grades an hour)}, evals, trigger: {kind: on_match \| after \| quiet \| at_close, duration?}}`; `GET /monitors` (paged), `GET/PUT/DELETE /monitors/{id}` (a put replaces every field but `on`; a new one is on), `POST /monitors/{id}/on` and `/off` |
| live reading | the module's node service (`WatchMonitors`, a pass each poll or wake, `PassMonitors`) leases the follows (`quality_follow`: the session's app, revision, partition, ingress, its labels as read, the monitors that admitted it, the position read through and its row's time, closed, done, the lease) and reads each session's ledger from its cursor through the root's `quality.Sessions` (the kernel's ledger by position), feeding each monitor's evals' `match.Stream`; a completed slice whose labels hold the filter's is a match (`quality_match`, keyed by monitor, eval, session and slice start, written once); a node that lost the matcher's state reads the session again from its start, writing nothing twice; the sample (a draw from the match's key) and the hourly ceiling decide at grading time, after the match; the counters (`quality_counts`, per monitor per hour, read by the day) keep what its grades cannot say: matched, clipped, sampled out, due; what it graded and spent are its grades (`source: {kind: monitor, monitor}`, `by=source` groups them `monitor:<id>`) |
| due grades | a match is due: `on_match` at once, `after` at the match's moment plus the duration, `quiet` at the session's newest row plus the duration (re-armed on each row), `at_close` at the close; each with its reason (`on match`, `after 24h since the match at …`, `quiet since …`, `at close`; `; the session closed at …` when a close pulled it forward); the service leases the due grades whose time has come (one node grading each, a restart resuming them) and settles each: dropped (its monitor gone or off), sampled out, clipped, graded (the session read as it stands then, live or archived, the moment at the match's slice start graded by the match's eval version), or tried again a minute later when it could not be (failed after 5); `GET /monitors/{id}/due` (soonest first) and `/graded` (newest first), paged |
| finding matches | `POST /evals/{eval}/matches {window?: {since?, until?}, revision?, ingress?, partition?, labels?, open?, limit?, after?}`: the sessions listed on their columns (created in the window, 7 days back by default), each read (live, or its archive file) and matched in Go; `{items: [{eval, version, session, revision, ingress, open, slice, matched_at, preview}], next?}`, newest session first; `POST /experiments/{id}/gather/run` runs the saved gather (its window back from now), the hits its cases hold and those it skipped left out, recording `last_run`; `POST /experiments/{id}/gather/skip {session, from}`; `POST /cases {experiment \| benchmark, hit: {eval?, session, from, to?}, name?}` keeps a hit (the eval's moment at `from`, or `from:to` cut at the write before it; its prefix; the tool calls its window records as stubs; `source: {hit}`) |
| prefix | a case made from `origin: {session, at}` archives the session cut at `at` through the root's hook (`quality.Archiver`: `usecase.ArchiveFile`) into the node's blob store under the module's home (`quality.Home(app)`), named by the SHA-256 of its bytes; a case cut at the same point reuses the file, the same bytes share one, and the last case holding it takes it |
| benchmarks | the standing owner of cases: a name, a note, `every_revision` (the flag; the run is the operator's), `bands {good, acceptable}` (0.85 and 0.70 by default); `PUT /benchmarks/{name}`; a run's arms are revisions, the latest's alone by default (`POST /benchmarks/{name}/runs {revisions?}`); its score per revision is one scalar, the mean of every grade over the arm's replays, read against the bands |
| experiments | a question, a base revision, candidates `c1`, `c2`, … (each an immutable overlay on the base; proposed → run → dropped \| promoted; `POST …/candidates/{c}/drop` and `/restore`), its cases, a gather (an eval and its bounds, its last run, a skipped set), the deciding evals and an objective (`{evals: [{eval, weight, floor?}], cost_weight}`), a holdout policy (`{share, seed}`); proposed → testing → concluded; `POST /experiments/{id}/runs {candidates?}` replays the tuning cases under the base and the candidates, ranked by the objective; `POST /experiments/{id}/holdout` grades the held-out cases once per candidate (`conflict.quality_holdout_given` after); `POST /experiments/{id}/conclude {promote: cN, from?, note?} \| {abandon: true}` (`quality.write` and `settings:write`) stages the candidate's overlay into the draft through `Host.Promote` (from latest, merged; from tested, the base's document with the overlay, refused over a pending draft), answering `{experiment, draft, base_diff, warnings}`; the promote is recorded as begun on the candidate (`promoting`: `{at, by, from}`) before the draft is staged and cleared when the conclusion is recorded, so a promote whose record failed is retried as asked (the same `from`): the host answers the draft pending as its own, whatever its note says, as it stands; writes are compare-and-set on the experiment's `rev` |
| runs | one row for every owner (`owner: {kind: probe \| experiment \| benchmark, id}`), a replay per case × arm, grades per replay; `planned → running → done \| failed \| cancelled`, run by the module's loop (a node service; a node resumes the runs it was running) through `quality.Host` (the fork, import, open, feed, post, terminate, read, compare, archive and purge use cases, as the quality service identity): at its start every arm's prompt pointers resolved once into `Run.Resolutions`, which every replay pins, and the app's eval versions pinned (`Run.Evals`); each replay graded by every pinned eval whose matcher fires past its point; a recorded feed (§2.12 "Replay") waits on no node clock for the origin's timers: the origin's time between its inputs is spent on the fork's clock (`Sessions.AdvanceClock`), each of the fork's timers within it firing as the clock passes it, and the replay's `advanced_ms` and `timers` are kept on the cell and its repeats, so an hour-long timer replays well inside `cell_timeout`; the summary per arm (its score, per eval mean, count, `unfired`: the cases whose original the eval matched and whose replay under the arm it did not, its cost and cost spread, its rank under the objective); `policy {parallel, repeat, keep, fail_fast, cell_timeout}`; `GET /runs[?owner=&id=&status=]`, `GET /runs/{run}`, and each owner's `…/runs/{run}`, `/replays`, `/cancel`, `DELETE` (purges kept replays) |
| probe | `POST /probes {session, at, revision?, overlay?, base?, intercepts?, seed?, scenario?, until?, label?, wait?}`: a run the probe owns (its id the run's), one inline case, the arm `probe` (the change) and, with `base`, the base as its baseline; kept; graded by every eval that fires; answered `200 {probe, replay, base?}` when in, else `202 {probe}`; `POST /probes/{id}/keep {experiment \| benchmark, name?}` keeps the point as a case (the original graded past the point); `POST /probes/{id}/formalize {question, evals?, objective?, holdout?}` makes an experiment of it (the probe's revision its base, its change `c1`, its point the first case, tuning; the evals that fired on its replay the deciding evals by default) |
| views | the console's projections (`docs/2026-11-08-design-console-views.md` §4.1), the module's routes under `view/`, each a composition of the module's queries (`view.go`, `view_run.go`), read by the console at `GET /v1/admin/apps/{app}/view/quality/{rest}` (the edge serves any module's `view/{rest}` there, operators only, the module's read action): `experiments` (the listing's rows: question, base, current candidate, dropped, cases, latest verdict, confirmed, cost), `experiments/{id}` (the summary: the latest tuning run's grid of deciding eval × arm, each `grade: {mean, n}` with its delta, the holdout block, the run history with each run's eval versions and cost, the lineage, the candidates), `experiments/{id}/candidates` and `/cases` (paged; the gather's new matches read now, neither kept nor skipped), `benchmarks?revisions=N` (the heat map: benchmarks × the last revisions, the serving one marked, each cell's state, score `{mean, n}` and band, the newest's profile), `benchmarks/{name}` (note, bands, cases, the history by revision, the runs), `runs/{run}` (head, the grid of cases × arms with grades and didn't-fire, the footer by owner), `runs/{run}/{case}/{arm}` (the transcripts, each also the text its row kept, `Replay.Transcript` and `Case.Transcript`, the window as a judge read it at grading time and at most 64 KiB, so a purged replay's still shows; the first divergence, the grades with each check's expected and seen, the step diff), `probes` (paged); and the live side (`view_quality.go`): `view/quality` itself (the hub, `GET /v1/admin/apps/{app}/view/{module}` serving the module's route `view`: the quality events `{component, id, kind, text, at}`, the component counts, the spend by component with the prior span; `?window=24h\|72h\|7d\|14d\|1m`), `evals` (evals × live revisions, those the app's ingresses target now, `quality.Host.Live`: per cell `{mean, n}` of the monitors' grades, cost, tier `failing \| not_run \| passing`; the eval's threshold and readable n, its monitors, an open experiment's marker; the evals no monitor runs), `evals/{eval}` (the eval as written, the trend per live revision per bucket, the versions with what each changed, the week's spend, its monitors, open experiments and benchmarks, recent grades paged), `monitors` (paged: each policy, this week's counters, its due count; the evals no monitor runs), `monitors/{id}?days=7\|30` (the counters per day, per eval `{mean, n}` this week, the due list, recent grades paged), `sessions/{id}` (its grades with the judge's reasoning and the monitor, its matches sampled out or clipped, those due, its probes, its cases and the runs that replayed them), `ingresses/{name}` (per eval the monitors' grades by the session's revision over the window and the prior span); lists page, everything costed, a mean always with its count |
| simulated user | a case's feed `{kind: simulated, persona, goal, turns?, participant?, items?}` puts arbor-quality's `user` root in the participant's seat: a replay of `arbor-quality` per cell (labelled `quality.role: user`) told its persona, goal and the conversation so far, its replies posted to the cell's replay and the subject's relayed back, until its `done` call (`met`, `given_up`), the turn limit (6 by default, at most 20) or the case's until; the replay keeps `simulated: {session?, turns, outcome, reason?, cost_micros}` |
| chaos | a case's intercepts as the experiment (`fuzz`, `fault`, and on a `--dev` node the `kernel:<fault>` cutpoints, §2.12 "Intercepts"), reproducible under its seed; an eval's checks say what must still hold (`recovered`, `sent` with `once`, the meter under a cap) |
| CLI | `arbor quality eval set \| list \| get \| rm \| grade \| grades \| matches`, `benchmark set \| list \| get \| rm \| case add\|rm\|list\|mark \| run <name> [rN]... \| runs \| history \| heatmap`, `case list \| get \| rm \| keep (<id> \| --from s --slice a:b [--eval e]) --into experiment:<id>\|benchmark:<name> \| add`, `experiment add \| list \| get \| rm \| candidate add\|drop\|restore\|list \| case list\|hold \| gather set\|run \| skip \| run \| holdout \| runs \| report \| conclude`, `probe add \| list \| get \| rm \| keep \| formalize`, `monitor set \| list \| get \| rm \| resume \| pause \| due \| graded`; every leaf `--json`; `benchmark run` exits 1 when a replay could not run (the CI entry), never on a grade |

**Coding.** A workspace is a clone of a repository on the node, worked on by an actor
(`docs/2026-11-09-design-coding-tools.md`, W1 built 2026-11-09, W2 2026-11-10: the shell, the
sandbox, processes, approvals and the browser; W3 2026-11-10: `patch`, `outline`, the
multi-edit, the partition on the row). A workspace is local, its clone on the node that
opened it, unless the environment says otherwise: with `coding.workspace.provisioner:
docker` it lives on a **host**, a container of the node's own Docker running a Workspace
daemon, reached over `workspace/1` (the HTTP workspace protocol W3 built and its providers
were retired on 2026-11-12; "Workspaces on a host" below). Declared `uses.coding: {}` (no
configuration: what a workspace may reach is the environment's `coding.*`, read at a
workspace's open and kept as its policy); refused by `capability.arbor:coding: false`;
a revision and a session of a bundle that uses it are refused where the environment
names no repository and no local clone (`coding.repo` required, `CrashRiskDetails`); the
requirements check warns of `coding.sandbox: none` and states the trifecta (untrusted
content, a credential by reference, a way out) until `coding.trifecta: acknowledged`.

| Face | What |
|---|---|
| lifecycle | an open places the tree (`gitws.Place`: a mirror's work tree under `--coding-home`, or a local clone's) and then records its row (a tree there with no row, which a crash between the two left, removed and placed again, never adopted); a workspace in use has an engine of its own (one engine is one workspace's: built on demand from the row, its state as files under `--coding-home`, closed at the close and at the node's stop, brought back at a node's start for a running process or a held wait); a close commits every open workspace's dirty tree as the final checkpoint (the engine's `Checkpoint`; its `Close` makes none), closes its engine and its row; a delete removes the work trees and the engines' states, then the rows; a fork (`SessionForkedAs`) gives each copied workspace actor a `forked` row (its origin, the mirror, the policy, no clone), which its first operation makes real at the head the actor's state records (`gitws.PlaceAt`), on `arbor/<fork session>/<name>`; export `{workspaces: [{actor, name, alias, remote, branch, base, head, state, origin}]}`, never a node path |
| git | `engine/gitws` (the workspace module's, `github.com/loaapp/workspace`): git a subprocess found on PATH at boot (absent, or no `--coding-home`: every open refused, `unavailable.git`, with the reason), its environment built from scratch (no system or global config, HOME the module's own, hooks an empty directory, `-c` overrides, identity and dates per call, so a commit's hash is the same for the same work at the same time); a bare mirror per remote under `--coding-home` fetched on every open into `refs/remotes/origin/*`; a `git worktree` per workspace on `arbor/<session short id>/<name>`; a local workspace (`coding.workspace.local`, under `--coding-roots`) a worktree of that clone, the person's checkout untouched; a checkout checkpoints a dirty tree first and keeps the head it leaves under `refs/arbor/saved/`; a push carries the alias's `auth` (a `secret:` reference, resolved at the call) for that call alone (a token down a pipe when git asks, to an `http` or `https` remote only; or a key file for the call), never the git process's environment, the clone's config, an argument or a record |
| files | `engine/files` (the workspace module's): the path rules (§3 of the brief: canonical resolution against the separator-terminated root, `O_NOFOLLOW` and the post-open check, a hard link outside, the protected write list, `deny_read`) and `read`, `write`, `edit` (one replacement, or `edits`: the order-independent multi-edit), `patch` (Codex's grammar, verified whole first), `outline`, `stat`, `list`, `glob`, `grep` (Go's RE2) with their caps, refusals and hints |
| sandbox | `engine/sandbox` (the workspace module's): every process of a workspace runs under the strategy the node chooses for `coding.sandbox` (`auto`: the strongest it has and `--coding-sandbox` allows; `seatbelt`: a deny-by-default profile per command, `sandbox-exec -p`; `bubblewrap`: the system read-only, new user (nested ones refused), pid, ipc, uts, cgroup and network namespaces, the proxy reached through the helper, this binary under `sandbox-helper`; `none`, which the node must list and which a repository's `auth` is refused with, at the settings' write and as `auth.forbidden.coding_unconfined` at a workspace's open and push: a command with no sandbox could rewrite the repository's git configuration and take the token; a node whose `--coding-sandbox` allows `none` (or whose sandboxes are unknown) refuses any workspace of a repository with `auth`, or whose `coding.env` holds a secret reference (an unconfined process could read the resolved environment), as `conflict.coding_node_unconfined` at its open and push, whatever its own sandbox, since another workspace's unconfined shell could rewrite the shared mirror's configuration), or is refused, `unavailable.sandbox` naming what is missing: the clone and the workspace's temp writable, the protected list and `deny_read` not, the node's home, the coding home and the other workspaces' directories hidden but for the workspace's mirror and the toolchains on the PATH, the network only through the proxy; detected at boot, on the node's reflection (`coding`), a warning when `none` is allowed |
| proxy | `engine/proxy` (the workspace module's): one HTTP CONNECT and SOCKS5 proxy per node, an endpoint per workspace (a loopback port, a Unix socket): a host `coding.network.allow` names (exact, `*.suffix`), resolved by the proxy and refused at an address the node's egress guard refuses; loopback only at the ports the workspace's own processes bound; refusals told in the command's result; a workspace's requests carry no connection's credential |
| shell | `shell(command, cwd?, timeout?, background?)`: `bash -c` in the clone (or `cwd` inside it), the environment built from scratch (the node's PATH, a HOME and TMPDIR of the workspace's, `PAGER=cat` and the non-interactive set, the proxy's variables, `coding.env` with its references resolved at the call and redacted from what comes back), stdout and stderr merged in order, the output's head and tail of `coding.shell.output_chars` with the whole kept in the engine's state (`read path="artifact:<ref>"`), killed past 64 MiB, the group killed at its timeout or, under `coding.shell.on_timeout: background`, made a process; a file printed whole is shown (the read-before-write rule); `coding.exec`. The check gate runs `coding.check.<language>` through it |
| processes | `shell` with `background` and `process(list \| output \| kill \| wait)`: a process lives on in the sandbox until it exits, is killed or the workspace ends; `wait until exit \| listening \| output` (with `pattern`) answers at once when it holds, else holds the agent's call in the module's store (`coding_wait`, through `module/coding/host`; the engine holds no call, and watches an output wait's pattern) until a notice reads the workspace engine's processes, its deadline passes, or the workspace closes; 8 per workspace, 4 commands at once, 64 per node (`engine.Limiter`, one per node); a process's whole output is its engine's state, read with `process output`; `coding.process` facts; the projection's `processes` |
| approvals | an agent's `ws_shell` judged before it is sent: a bash parse (`mvdan.cc/sh/v3/syntax`), every simple command of it against the destructive set and `coding.approve`, what does not parse held; an approval remembered for the session by the whole invocation; `ws_push` asked once a session; a participant's held command refused until confirmed (`$! cmd`); the engine judges every command again and runs a held one only under the approval the module hands it (`engine.Call.Approved`) |
| browser | `coding.browser: on` and `--coding-browser`: one playwright-mcp per workspace under its sandbox (a browser's Seatbelt policy), its network the workspace's proxy with loopback through it; `ws_browser_navigate \| snapshot \| click \| type \| press \| select \| wait \| console \| screenshot`; a screenshot stored under `coding.Home(app)` and answered as an image part (the loop hands the model the bytes); absent, `unavailable.browser` |
| behaviors | methods for the workspace actor alone (`open`, `close`, `checkpoint`, `answer` and one per operation; a refusal is a reply the agent reads, never a method error); tools for an agent whose `subagents` list `workspace` (`ws_<op>` with a `workspace` argument: a call stages the operation's send to the workspace with its id and the agent, never a token, and holds itself, `Pending` correlated to the workspace's id; the `answer` method answers only for the workspace the hold names, as the coding service; `ws_push` and a held `ws_shell` ask for approval first); window text naming the repositories |
| store | one store, `coding.Store` (memory, SQLite, Postgres, `module/coding/storetest`): `coding_workspace` (a row per workspace actor: session, app, partition, name, alias or local path, remote, mirror, clone, the engine's state directory, the node that holds the tree, branch, base, head, state `open \| forked \| closed \| pruned`, origin, policy, opened and closed at): `Create`, `Get`, `List`, `Materialize`, `SetHead`, `Close`, `Prune`, `Closed`, `Held`, `Delete`, `DeleteSession` (the session's rows, approvals and waits); `coding_approval` (a person's approval of an invocation, by session; `coding.ApprovalStore`): `RememberApproval`, `Approval`; `coding_wait` (an agent's call held on a process: the workspace, the process, the condition, the call, the deadline; `host.Store`): `AddWait`, `ListWaits`, `RemoveWaits`, `DueWaits`, `DeleteActor`. A workspace's processes are its engine's state (`engine/state/files`: a process's record, its whole output, the outputs and diffs it kept), not rows |
| routes | `GET /workspaces?session=` (`coding.read`; each with its processes, its live engine's); `POST /workspaces/{actor}/ops?session=` (`coding.write`): an operator's `status \| log \| diff \| checkout \| push \| process (list, output, kill)`, posted to the workspace by the coding service |
| service | the module's one loop: at its start the engines of the workspaces the node holds brought back where one is needed (their construction marks the processes a stop left lost), then every 500 ms each live engine's watch, in the order of its actor: the bound ports read (lsof on macOS, `/proc` on Linux, the helper's sockets under bubblewrap), the quota, the wake it owes; the engine's wake read as its events, and a notice to the workspace when something moved; the waits past their deadline (`DueWaits`) a notice each; the prune pass: work trees of workspaces closed longer ago than `coding.keep` (7 days) removed, their branches kept |
| CLI | `arbor session workspace list <session>`, `arbor session workspace status\|log [n]\|diff [path]\|checkout <ref>\|push\|processes\|kill <id> <session> <name>`; `arbor run` on a coding project sets `coding.workspace.local` to the project's directory, a root, and says which sandbox it found; flags `--coding-sandbox`, `--coding-browser`, `--coding-max-timeout`, `--coding-max-output`; for hosts `--coding-docker-image`, `--coding-docker-seccomp`, `--coding-docker-scope`, `--coding-host-*` (the operator's guide) |

**Workspaces on a host** (`docs/2026-12-15-design-remote-workspaces.md`, built 2026-12-16 to 2026-12-17;
operator's guide: `docs/docker-workspaces.md`). The workspace actor and its tools are the
same; where its tree and processes are is the **place** (`module/coding/place*.go`): the node's own
engines for a local workspace, a host's daemon for a remote one, every operation a call of the
daemon's `workspace/1` tools through a translation (`module/coding/remote`) that answers in the
engine's own reply shapes, so the actor, the facts and the agent's tools do not know which.

| Face | What |
|---|---|
| the choice | the environment's setting `coding.workspace.provisioner` (`scope=env`: a session, an actor and the bundle cannot set it, but any holder of `settings:write` can, as `coding.sandbox` and `coding.repo`; absent or `local`: the node's own engines) read at the open and kept as the row's placement; the backends a node has are its flags' (`--coding-docker-image` builds the Docker backend, none builds nothing and the remote path never runs); a backend the node lacks refuses the open, `unavailable.workspace_remote`, never opens local. The size of a host, `coding.workspace.host.{cpus, memory_mib, pids}`, is the environment's within the node's ceilings (`--coding-host-max-*`, `conflict.coding_host_size`); the image, the profile, the timings and the ceilings are flags, since they are the machine's |
| the row | `coding_workspace` carries a `host` placement beside the lifecycle `state`: backend, id, endpoint, `state` (`provisioning`, `open`, `stopped`, `lost`, `closed`), generation, a version the compare-and-set is on, a deadline, the next look, when it was made, last used and last saved, the hash of its token, whether the actor was told it is ready, and the lease of the node driving it. Never the token. A workspace opens `provisioning` and the open returns at once; the sweep (`Module.Run`, `Reconcile`) does the rest on whichever node holds the row's lease, one idempotent `advance` per row, every change a swap on the row's version, so two nodes cannot both win |
| the host | `provision.Provisioner` (`module/coding/provision`; Docker's `provision/docker`, the memory backend's `provision.Memory` for tests): `Provision` (idempotent per workspace), `Get`, `Stop` (keeps the disk), `Start`, `Destroy` (the disk too), `Status`, `List`. A host is returned with how to reach it beyond its endpoint (`Host.Access`, `provision.Transport`: the header the daemon's token rides in, a signer kind (none, or the backend's, looked up on the node by that name and never kept), and whether it is local: a bare URL, the published loopback of a local backend, is local; anything else is guarded and https); the row keeps it in its endpoint field (the bare URL for a local host such as Docker's, one JSON object otherwise), holds no secret, and takes it only from a provisioner. The MCP dialer and the control client both read it, so the address guard sees every dial and a signer wraps the guard's transport. Docker: one container and two named volumes per workspace, the daemon's port published to the machine's loopback, the Workspace deployment's seccomp profile and limits, labels by which the node finds only its own. The node tells the daemon its setup (`PUT /control/setup`: remote, ref, branch, author, `allow`, limits, `push`, `existing_branch`, the token's hash, the repository's credential) and polls `GET /control/status` until `ready`; the notice (`coding.host`, posted as the coding service) tells the actor once |
| the token | per workspace and generation, `HMAC-SHA256(key, workspace id, generation)` under a key kept as a node-owned record of the secret plane, a kind no reference reads (`coding-host-key`, beside the fleet's `fleet-key.*`; made if absent by one writer through the plane's node path, sealed; a node that stores secrets in clear refuses the backend at its boot): every node derives the same token, none stores it, the row keeps its hash, and no reference of any consumer resolves it (the resolver refuses node-owned names, a settings write that names one is refused); no reference of any consumer, a workspace's `coding.env` and repository `auth` among them, names the root key (the chain refuses it before anything is read, `req.invalid`, detail `root_key`). The key is read at each derivation: rotating or erasing it makes every host made before it unreachable, and such a host is lost with a reason naming the key (never rotate it) |
| the daemon's version | a host whose daemon reports (`engine_version` in its status) another Workspace version than the one the node links (the module's own version of its build information) is not opened: it is lost, `internal.workspace_host`, naming both. A daemon with no version (before v0.13.0), a `dev` build and a `dryrun-` build are refused too, the last two unless `--coding-host-allow-dev-build`. `scripts/workspace-image.sh` builds an image of exactly the linked version |
| the environment | `coding.env`, literals and `secret:` references, is resolved on the node at each shell command and sent in that command's `_meta` (`run.loa.workspace/env`), never in an argument, row, fact, recorded call, log or error, to a daemon whose image sets `shell.caller_env` (the script does). The daemon redacts each value from the command's output as `[NAME]`, and the node redacts again by its own label (`[coding.env.NAME]`) over the reply and every error. A reference written `${NAME}` (or a `secret:NAME` no record answers) reads the node's process variable only if the operator lists it (`--env-refs`; a `--dev` node's `.env` files), else the settings write and the open refuse it naming the variable and the flag (`req.invalid`, code `env_ref`), and a credential belongs in the secret plane (`secret:<name>`). A name the daemon refuses (`PATH`, `HOME`, `TMPDIR`, `*_PROXY`, `LD_*`, `GIT_*`, `SSH_*`, `XDG_*`, `BASH_*`, the interpreters' start-up variables and the Go runtime's, the daemon's table) or a literal of one to three bytes, or more than 32 variables, refuses the open naming the variable (`unavailable.workspace_remote.policy`); a reference whose value is refused is refused at the command (`unavailable.coding_env`); a host whose image takes none says so (`internal.workspace_host_policy`, the command not run). A host cannot tell a literal from a secret: every value is redacted as a secret on a host, so `echo $NODE_ENV` shows `[NODE_ENV]` |
| life | the first operation before the host is open is queued in the workspace actor's own state (up to 8 and 256 KiB; the actor answers them at the notice, or refuses each with the reason if the host is lost); an idle host (`--coding-host-idle-stop`, 30 minutes with no operation, held wait or running process) is saved and stopped, its disk kept, and the next operation starts it, slow once (a provisioner says what its hosts are like, `Provisioner.Capabilities`: `KeepsDisk`, `MaxLifetime`, `IdleEndsBy`, `StopStart`; Docker's are a kept disk and no end of its own. On a backend that keeps no disk the idle stop is a whole save, to the workspace's save ref `arbor/save/<session>/<name>` (`save_branch` in the setup; never its branch), and then a destroy, the row stopped with no handle, and the next operation builds a new host from the save ref, the notice saying that the disk is never kept; a save that fails or leaves paths out keeps the host up and is tried again; a changing call (a write, an edit, a patch, a shell command, a commit, a push, a process kill) is recorded before it is sent (`coding_call`: actor, call id, the host generation it was first sent to, the node that holds it and until when), and the first writer sends: a repeat for a host of another generation is answered, finally, `conflict.workspace_call_may_have_run` (the new host has no memory of the old one's call ids), one held by another node within its lease `unavailable.workspace_host.call_in_flight`, and a call that begins on a host the node is ending `unavailable.workspace_host.ending` (all retryable but the first); a read is sent again as always, and Docker's remote workspaces pay one small write per changing call; a host whose saves never succeed says so on its row (`host_save_failures`, `host_save_cause`, `host_ends_by`) and in the status, and a destroy that keeps failing is waited out with a backoff and a bound of 30 minutes, after which the next host is built beside the old one, which the orphan sweep ends (a backend that cannot list its hosts keeps the debt itself, `coding_owed_destroy`, and asks again until it is done or the host's own end has passed); a host the backend ends at a maximum lifetime is saved and recycled 15 minutes before it, a call in flight or a running process deferring it to about three minutes before; the boot refuses an idle stop that cannot fire before the backend's own idle end, and a workspace whose repository push is `none` is refused at the open there, `conflict.coding_host_unsaved`); a host that is gone (the container removed, the machine lost, a deadline) is lost, and the next operation builds a new one, in the next generation, from the ref the last save pushed (the save ref where the setup names one, else the branch; `existing_branch: open`), saying once what was not carried over; a close saves where it can and destroys the host when the save was whole, else stops it and keeps the disk until `coding.keep` (on a backend that keeps no disk nothing is kept: the host is left running, its save tried again every five minutes until it is whole or the backend ends it, and the reply says so); a session's delete or purge destroys the hosts of its workspaces first (a purge's `List` is asked only of the backends the session's rows used, bounded, and a provisioner that cannot be reached makes the purge and an erase answer `complete: false`, never destroy nothing in silence) and a sweep destroys hosts no workspace claims |
| approvals | the node judges every command before it is sent (a held command is never sent; the daemon runs `held_commands: run` and a `needs.approval` from it is `internal.workspace_host_policy`); the push prompt says the branch, the commit and a count of commits, never a path; `ws_push` asks once a session as locally; a save at close or idle stop pushes the workspace's own branch without a fresh approval on a backend that keeps its disk, and the save ref (never the branch) on one that does not, only where the repository's `push` is `branch`; only an approved push writes the branch there |
| what differs | refused: a fork, the browser (its `checkout` is the host's `git_reset`), a policy with `coding.check`, a `coding.sandbox` other than `auto` or `coding.browser: on` (`unavailable.workspace_remote.policy`, naming each key: the daemon's own configuration owns what it checks); `coding.paths.deny_read` and the protected names are sent in the setup and held by the host (its status counts must show exactly what was sent, else the host is not opened); a local clone (`{ local: true }`) is not opened on a host. Bounded: a call carries at most 64 KiB of text (a larger write is refused: make it in parts or with a command), a binary file and an image are refused by `read`, a command answers at the daemon's call bound (25 or 90 seconds) and goes on as a process the node waits on by polling (`--coding-host-poll`), the output of a running command is not streamed. Said differently to the agent: the diff of a change is unavailable ("the host cannot give the diff"), a path the owner hides is a count and never a name. Not saved: ignored files, the daemon's snapshots, running processes and their output, the record of answered call ids (a rebuilt host says so) |
| refusals | `unavailable.workspace_host` (not ready or not reachable, retryable, `host_state` in the details), `.starting` (the host is being started or built again: the operation waits, not retryable), `unavailable.workspace_remote` (no backend, token or way to reach a daemon on this node), `.policy`, `.checkout`, `.browser`, `.unsupported`, `.save`, `internal.workspace_host` (a daemon of another version, a tool it does not list, an answer out of its contract), `internal.workspace_host_policy` (a host that held a command or takes no environment), `conflict.coding_host_size`, `conflict.docker_remote_daemon`, `not_found.workspace_image` |
| routes | `GET /m/coding/workspaces?session=` shows each workspace's `host`: `{backend, id, state, generation, reason?, active_at?, saved_at?}` (the id is the backend's handle: a container's name), never the endpoint or anything of the token |
| tests | `module/coding/daemontest`, a stand-in daemon made of the Workspace module's own tool set and control routes over a real engine and git (the credential, the save, `existing_branch`, `restored`, a daemon that takes call environments or not, the daemon's version), and the Docker suites (`module/coding/provision/docker`, `module/coding/remote_docker_test.go`), which skip where `docker` is absent and fail where `ARBOR_REQUIRE_TOOLS` names it |

**Connections.** A holder's authorization of a downstream service, acquired by OAuth at the
edge and used at the egress (`docs/2026-11-10-design-connections.md`, N2 and N3 built 2026-11-10). Declared `uses.connections: {<name>:
{provider, scopes?, as?, role?}}` (`domain.ConnectionDecl`, `Manifest.Connections()`): the
recipe it authorizes through, the scopes, who holds it (`participant`, the default: the person
an actor acts for; `app`; `partition` with the `role` that authorizes it; or a list in order);
refused by `capability.arbor:connections: false`; a revision whose declared connection's recipe
is absent or a template with no client is refused (`connections.<name>.provider`), a scope the
recipe does not list warned of. The tokens are the secret plane's (§5.6), one record per holder
and connection, `{access, refresh?, expires_at, scopes, obtained_at}` at the holder's scope under
the connection's name; the module keeps none.

| Face | What |
|---|---|
| the flow | `Authorize` (a state kept by its SHA-256 for ten minutes, a S256 PKCE verifier sealed by the node's cipher, the recipe's authorize URL with the client, the scopes, the state and the callback `--public-url` + `/v1/connections/callback`; no public URL: `unavailable.public_url`), `Callback` (the state taken once, the code exchanged at the token URL with the verifier and the client's authentication as the recipe says, the record put the first time and rotated after, the status written; a provider's refusal `unavailable.connection_provider`, 502, in its words, never the code), `Refresh` (a token expiring within a minute refreshed by one node under the status row's lease and the record rotated; a refusal marks it expired: `not_found.connection`), `Expire`, `Revoke` (RFC 7009 when the recipe has a revocation URL, then the record and the status removed), `Status` |
| store | `connections_state` (the state's digest, the app, the holder and its key, the connection, the recipe, the session, the scopes, the sealed verifier, the redirect URI, `return_to`, created and expires at) and `connections_status` (per holder and connection: the recipe, the scopes, obtained and expires at, expired, whether a refresh token is held, the refresh lease; never a token): `PutState`, `TakeState`, `SweepStates`, `PutStatus`, `GetStatus`, `ListStatus`, `DeleteStatus`, `DeleteHolder`, `ClaimRefresh`, `FinishRefresh`; memory, SQLite, Postgres, `module/connections/storetest` |
| routes | the edge's own, not under the module's mount: `POST /v1/apps/{app}/connections/{name}/authorize` `{holder?, session?, return_to?}` → `{url, state, expires_at}`, `GET /v1/apps/{app}/connections?holder=&session=` → `{app, holder, connections: [{name, provider, holder, connected, scopes, obtained_at?, expires_at?, expired}]}`, `DELETE /v1/apps/{app}/connections/{name}?holder=&session=` → `{name, holder, at_provider}` (`sessions:write`, `sessions:read`; the use case decides the holder: the caller's own subject, the app for `admin:write`, the session's partition for a member of the declared role), `GET /v1/connections/callback?code&state` (public: 302 to `return_to`, or 200 "connected"; an unknown or expired state 404) |
| actions | `connections.read`, `connections.write`: a role reading or changing the session's partition's connection beside the declared role |
| lifecycle | nothing per session (a connection is its holder's); a participant's erase removes their statuses (`module.ParticipantDeleter`) as the plane destroys their records, a partition's erase the partition's; a purge (`module.SessionPurger`) removes the flows in progress and the held calls that name the session, whatever the holder, and a holder's erase now takes those too |
| service | the sweep of expired states, every five minutes |
| CLI | `arbor connection list \| authorize \| revoke [<app>] <name> [--as participant\|app\|partition] [--session <id>] --env <env>`; `arbor admin recipe set \| get \| list \| rm` |
| the seam | `domain.Credentials` (`Module.Credentials()`, the root's `App.Credentials`): `For(who, name, decl)` walks the declaration's holders for the caller of record (`domain.CallerOfRecord`: the acting actor's app, session, partition, principal and subject, and the tool call), a participant's only for an actor acting for one, a partition's only in a placed session, the app's always, the first with a live token (`Refresh`) winning; none, a hold for the first (`domain.ConnectionHold`: the authorize URL minted, addressed to the participant, the partition's role or the operators) and a wait kept when a tool call holds; no holder at all, `auth.forbidden.connection_principal`. `Live` is the walk without the hold (a listing), `Expire` a token the downstream refused, `Status` how a connection stands |
| egress | `arbor:http`: an endpoint `auth: {connection}` (refused at publish when undeclared) gets `Authorization: Bearer`, the entry and the exchange recording `connection`, `holder` and `acted_for` (the participant's subject; none for the app's or a partition's), a 401 expiring it. The MCP tool source: a server bound to a connection (the tools file's `connection`, or an `mcp` recipe of its URL that a declared connection names) keeps a session per (server, holder) with the holder's bearer, a listing per holder, an `mcp.call` event per call; closed when the bearer is refused (expired, the call held again), when no token is left, or idle 10 minutes |
| the hold | a tool call with no token is a client hold (`domain.ConnectionNeeded`, `HeldCall.Connection` and `URL`; `call_waiting` carries `connection` and `url`, the URL withheld from whoever may not answer, never in the ledger's `call_requested`); the callback takes the waits on the holder's connection (`connections_wait`) and answers each as `service:connections`; answered, the tool runs again (no approval on its handle); a refusal fails it; the timeout reads "timed out: the person did not connect <name> in time". `ctx.needConnection(name)` and `ctx.connections.status(name)` on both ctx kinds (a hook's or a receive's need throws `unavailable.connection_needed` with the URL); the A2A task's `auth-required` |
| mcp recipe | discovered and registered on its first authorize or `arbor admin recipe register <name> [--client-id]` (`POST /v1/admin/recipes/{name}/register`): protected-resource metadata (RFC 9728), the authorization server's (RFC 8414, else OpenID), S256 required, a public client registered dynamically (RFC 7591) with the node's callback, written into `recipe.client`; the token and refresh calls carry `resource` (RFC 8707) |
| tests | `module/connections/fakeprovider`, an OAuth 2.1 server in process (PKCE checked, the client's authentication, refresh, revoke, an error mode per endpoint), and `module/connections/fakemcp`, an MCP server over streamable HTTP checking the bearer on every request (its tools `whoami` and Atlassian's `searchJiraIssuesUsingJql`, answering a person's issues) with its authorization server (the two metadata documents, registration, authorize, token), both reached through a `RoundTripper` |

**Not yet built**

- Connections: the generated client package's declared connections; a connection's
  holds in a hook or a receive (they throw: no call to hold); a wait answered for a holder
  other than the hold's first; a credentialed host over TLS in a coding workspace.
- The outbound target's queues and streams (SQS, Kinesis, Kafka), batching, a
  per-receiver rate, a session opened at an instanced root (its instances' streams
  open after the session).
- Budgets and grants by partition, and placing a partition's sessions together (erasing
  one is built: §2.13 "Erase by partition").
- A declaration naming a policy function the script host runs for a module's finer
  decisions.
- Search beyond lexical: embeddings through the model gateway and hybrid ranking.

### 3.5 Supervisor

A supervisor is a root whose row carries the `supervisor` host module. It sleeps until an
actor of its session parks, crashes a turn or reaches a cap, inspects it, records a
diagnosis and, in heal mode, acts within a small toolbelt. It heals by replacement,
never resurrection: no supervisor tool unparks. The SDK's `supervisor({name, instructions,
model})` is `agent()` with the module, a forest wiretap for the `park`, `cap_reached`
and `turn_crashed` kinds, a wake on wiretap deliveries batched 5 within 5 s, the
`supervisor.*` selector and a memory index of 50. Its mode (`observe`, the default, or
`heal`) comes from settings (`app.supervisor: {mode}`) and is pinned on the session; the tail
says which. It holds `@session`, so it may address and terminate any actor of its
session and write a parked root's outbox.

| Tool | Mode | Does |
|---|---|---|
| `supervisor.inspect {agent_id}` | both | the actor's row in words: template, status, turns, failed turns, last turn, allowance in words, the budget mode, parked facts, a pending retry, the last 20 ledger rows with their notes, the newest exchange, its inbox control (`inbox_control`: the roles refused, why, since when, and the door's tally; absent when the inbox is open), the children |
| `supervisor.diagnosis {agent_id, summary, cause, action}` | both | records `supervisor.diagnosis` (cause `bundle_bug`, `tool_failure`, `provider`, `budget`, `user_input`, `unknown`) and ends the turn |
| `supervisor.note {cause, text}` | both | writes `supervisor:<cause>:<n>` at `app/all` through the memory module (the app must declare that scope: a build of a bundle with a supervisor and no `uses.memory.scopes` listing `app/all` is refused, `build/supervisor-notes`); past 20 of a cause the oldest is replaced |
| `supervisor.steer {agent_id, text}` | heal | a `peer_msg {text, from: supervisor}` to any open actor; records `supervisor.action` |
| `supervisor.terminate {agent_id, reason}` | heal | terminates a parked actor's subtree |
| `supervisor.reply {agent_id, text}` | heal | a `reply {text, by: supervisor}` on a parked root's outbox |

Every diagnosis and action is also a `supervisor` node activity event.

### 3.6 The relay

A relay is the second behavior the library ships over the actor, beside the loop: an
actor whose `receive` re-emits each message it receives to the audience that message
calls for. Several participants, and agents, send messages in, and the visibility of
each message is its own: its kind's declared audience, or what a hook decides, never
one rule for the whole relay. The SDK's `relay(name, config)` returns an actor
definition whose receive the SDK supplies (`sdk/src/relay.ts`), so a relay is an actor
to the runtime and the stores, with every property of one: its inbox control, its
labels, `endSession` on a root, `spawn` and `send`, its state, a parent's close, a
fork. The kernel does not change for it and reads nothing of it. The manifest flags
the definition (`AgentDef.Relay`, with `RelayKinds`, its kinds and their audiences,
a declared audience always a list of members there),
so the surfaces can name it: an agent's row on the session read, the ledger read and
its follow carries `relay: true`, `arbor session get` prints a `relay:` line for
each, and a parent's view of its children marks a relay child `(relay)`.

```ts
const lobby = relay('lobby', {
  roles: ['customer', 'employee'],                 // the roles that take part (.participants)
  messages: {
    text: {},                                      // for everyone, the default
    note: { for: { role: 'employee' } },           // every participant holding the role
    whisper: { for: { participant: 'to' } },       // the participant whose id the body's `to` holds
    aside: { for: [{ role: 'employee' }, { participant: 'to' }] }, // a list: an entry per member
  },
  readers: [coach],                                // a wiretap each, from the reader onto the relay
  writers: [coach],                                // a peer edge each, from the writer to the relay
  state: { count: 0 },
}).hooks({ boot, admit, audience, present, onMessage, summary });
```

**The wire shape.** A participant posts a message of a kind as a `user_msg` whose
payload's `kind` names it, the rest of the payload (less the platform's `speaker` and
`posted_by`) its body; a post with no `kind` is of the relay's first declared kind. An
actor sends the kind as the message's type and its body as the body. Anything else the
relay receives (a timer, a child's report, a client event, a binding's delivery) is no
relay message and runs no hook; a boot runs `boot` with the spawn's input, and a
terminate closes the relay after the batch's messages.

**The hooks** run in this order per message: `admit` (take it or drop it, silently;
default: every declared kind, and nothing else, so an undeclared kind is dropped unless
`admit` takes it), `audience` (`'everyone'`, `{ role }`, `{ participant }`, a list of
`{ role }` and `{ participant }`, or `'nobody'`; default: the kind's `for`, else
everyone; a role it names must be one of the relay's roles, or the receive throws),
`present` (the message whose
body is re-emitted: a redaction, an enrichment; default: as it came), the emit, and
`onMessage` (side effects: state, sends, spawns, `refuse` and `accept`). A hook that
returns nothing leaves that message's default. The audience maps onto what the outbox
addresses: everyone (`For` empty), one role (`domain.ForRole`), one participant
(`domain.ForParticipant`); `'nobody'`, an empty list, and a `{ participant: field }`
kind whose message carries no such field, re-emit nothing, and `onMessage` still runs.
An outbox entry has one audience, so a list re-emits the message once per member, in
order, each entry with that member's audience and the same body, `from`, `message_id`
and `message_pos`: one outbox entry per member, and a reader counts entries, not
messages. A member the list names twice gets one entry, and a participant who said the
message gets none (below). A declared `for` may be the same list, its `{ participant:
field }` members read from the body and dropped when the body has no such field. The
re-emitted entry is an outbox entry of the message's kind, its body what `present`
returned plus `from` (who said it: `{ participant, role }`, `{ actor, definition }`
for an actor, the host giving the relay each sender's definition, or `{ outside: true }`)
and `message_id` and `message_pos` (the original message's id and position, the `pos`
of its `posted` entry on the outbox read), so a reader knows who said it and a client
can thread on it and drop the duplicate of its own post.

**Posts.** A post to a relay is read by its poster alone on the outbox read and its
follow (a ledger reader reads every one; §2.6 "Audiences"): the re-emission is how
everyone else reads it, under its audience. The poster keeps its own `posted` entry,
so a message `admit` dropped, and a whisper, stay visible to the one who wrote them;
a poster in an everyone, a role or a single participant audience reads both, and
dedupes on `message_pos`. A list's poster reads only its post: the relay emits no
entry for the participant who said the message.

**Readers and writers.** The bundle wires each reader a wiretap onto the relay for its
declared kinds (outbound), so the reader hears every re-emitted entry as a wiretap
delivery, in its window as the loop presents any tap (§3.1). An actor binding is
inside the forest and receives an entry whatever its audience says, so a reader hears
a whisper too, and a message a list re-emitted once per entry it made (dedupe on
`message_id`). A relay emits no `heard` entries: what a listener hears of it is its
re-emissions. Each writer gets a peer edge to the relay, so its `send('lobby', kind,
body)` lands as a message of that kind. A wiretap watches a root and a peer edge joins
two roots, so a relay with readers is a root, a writer and its relay are roots, and a
reader reads one relay and declares no `.wiretap()` of its own (the bundle refuses
otherwise). A reader's reply is its own, on its own outbox or to its parent (an internal
root's outbox is read by no participant, only by a ledger reader and its listeners, so a
reader left out of `session.exposed` listens without speaking; seed 20's coach); only a
writer's send enters the relay.

**What stays: readers and writers are roots** (decided in the P2 pass, 2026-11-09). A spawned
relay has no readers and no writers of its own, and a reader reads one root relay. Lifting it
is more than wiring a wiretap and a peer edge at spawn time: (1) the bundle makes a reader's
wiretap at the session's creation, and a binding source watches a root or every root of a
definition; a binding onto a child would be made by its spawner's commit with a third actor,
the reader, as its target, which no maker writes today (a spawn's bindings target the child, a
subscription its subscriber); (2) a definition spawned many times (seed 20's breakouts) would
need a decision on whether a reader hears one instance or all of them, and an actor binding
receives an entry whatever its audience says, so a reader of every breakout would hear every
private conversation its list audience keeps to two members; (3) a writer's peer edge to an
instance is a grant of the child's address to another root, while a spawn grants addresses to
the child alone. Today the spawner is the reader of its relay: `ctx.spawn(relay, input, {
wants })` binds the types of the child's outbox it wants to itself, and it may forward them.

**A member never hears its own words back.** An agent that is both a reader and a
writer does not receive the re-emission of what it sent: its runtime (the SDK's agent
and actor receive) consumes a delivery from a relay's definition binding whose `from`
is itself unseen, before its hooks, its loop and its window, and a batch that held
nothing else runs nothing. The kernel delivers the echo as it delivers any entry, and
the ledger keeps it. A participant who is a member of a list audience gets no entry for
its own message: the relay skips it at the emit, since no reader's runtime drops an
entry for a participant (its post is how it reads its own words).

**A relay a parent spawns.** An agent, an actor or another relay may spawn a relay as
a child (`.subagents(breakout)`, `ctx.spawn('breakout', input)`). A relay is a place
people talk, so a spawned one is exposed unless the parent says `expose: false`: its
emits are outbox rows under its own id on the stream of the exposed root above it. A relay
child may declare roles (`.participants`, which only a root may otherwise), and those
roles hold post and tail on every exposed child of its definition: participant grants
by definition (`Grant.Definition` with no instance), which `Caller.Reaches` judges on
the row and `usecase.PostMessage` reads. A spawned relay's `everyone` is the session's
participants who read that root, not its members: a private breakout's `audience` hook
answers its members as a list (seed 20: `ctx.state.members.map((participant) => ({
participant }))`), so a participant who reads the root and is no member reads none of
it. When the parent closes it, the relay's closing step
runs its `summary` hook (a default `{ messages, closed_at }` without one: the number
of messages it re-emitted, its distinct `message_id`s, and the terminate's time) and emits a `child_report` `{ text,
value }` for no participant (`@none`), which the spawn binding delivers to the parent,
whose `report` hook reads `value`; a root relay reports to no one.

### 3.7 The workspace

The workspace is the third behavior the library ships over the actor, beside the loop
and the relay (and the A2A task): `workspace`, an actor definition whose receive the SDK
supplies (`sdk/src/workspace.ts`) and the coding module serves (§3.4 "Coding"). An agent
lists it among its subagents (`.subagents(workspace)`) and spawns one per repository it
works on (`ctx.spawn(workspace, { repo: '<alias>' | local: true, ref?, branch? })`, or
the model's spawn tool with the alias as the task); the manifest flags the definition
(`AgentDef.Workspace`; a bundle with one declares `uses.coding`). Its boot opens the
clone (`open`), each operation message (`read`, `write`, `edit`, `list`, `glob`,
`grep`, `shell`, `process`, `browser`, `status`, `diff`, `log`, `commit`, `checkout`,
`push`) is the module's method of
the same name as a recorded call of its step, and a terminate closes it (the final
checkpoint). Its state is the repository's: the branch, the head, dirty, and the content
hashes it showed, by path (the read-before-write rule: a write or an edit of a file it
has not shown is refused); it shows `arbor.coding.workspace` (`{repo, local, branch,
head, dirty, processes}`) in its projection. Each operation's fact is an outbox entry
of the workspace (`coding.open`, `coding.read` with the hash, `coding.write` and
`coding.edit` with the hashes before and after and the diff, capped at 64 KiB with the
whole under `coding.Home(app)`, `coding.commit`, `coding.checkout`, `coding.push`,
`coding.checkpoint`, `coding.close`, `coding.exec`, `coding.process`, `coding.browser`).
A process wait the module holds answers nothing in that step; the coding service's
notice (`{kind: "coding.process"}`, a post from outside) makes the next step read
what moved (`process notice`) and answer each held call whose condition holds. The asking call (`{id, agent}` on the message, no
token: the message is on the workspace's ledger) is answered through the module's host
(a `call_answer` client event the coding service posts, a privileged caller answering
an external hold) once the module found the agent's held call correlated to the
answering workspace; another workspace's answer is refused, `auth.forbidden`; a plain actor's send is answered by a `coding.result` message, a
participant's or an operator's post (`{ kind }`, or a text such as `commit fix the
sum`) by a `coding.result` entry. A method made again after a crash answers as the
first did, on the hash it was shown. `coding.checkpoint: turn` commits a dirty tree at
the end of every turn. The kernel reads nothing of it.

## 4. Middleware

Middleware sits at fixed interception points (the inbound edge, the outbound read,
before and after a model call, before and after a tool call), allows, denies or
transforms, and owns no kernel state.

### 4.1 Identity and the caller

`domain.Identity{Subject, Audience, Scopes, Attributes, Partition, Name, Issuer, Apps, Actor, Ext}` is what an
authenticator produces. `Anonymous()` is the null object (subject `anonymous`,
audience `anonymous`); `IdentityFrom(ctx)` never returns nil. An **audience** is any
id matching `^[a-z][a-z0-9_-]{0,31}$`; `anonymous` (no credentials, a minted session
token; never an operator), `service` (the platform's machinery; handed out only by
a service or an `admin:write` holder) and `authenticated` (no one's audience: in a role
map's admit, any signed-in caller) are reserved, every other audience is a
deployment's own and the core never branches on it. `Actor` is who really called when
the identity is delegated (`domain.Delegated(person, actor)`: the person's identity
carrying the actor's subject and audience). `Name` is a display name (a development
token's, a managed identity's row's, later an outside token's `name`), read by no rule:
`GET /v1/me` shows it, and a participant row takes it at an open and a self-join that
name none. `Ext` is opaque typed data for middleware
on the other side (what an outbound tool call needs downstream); the kernel never
reads it and it is never persisted, logged or exported.

**The partition claim** (built 2026-10-11, `docs/2026-10-04-design-access.md` §6). `Partition` is
the token's `partition` claim: the one partition its holder stands in, "" for none. A
BFF decides it once when it mints a participant's token (`auth.InPartition`, `arbor
admin token --partition <key>`); `Verify` reads it and no authenticator invents one; a
delegated identity keeps the actor's (`Delegated`). One rule decides,
`Identity.StandsIn(partition)`: nil without a claim or inside it, else `auth.forbidden`
(detail `{field: "partition", code: "partition_claim"}`); no partition is outside every
claim. It is a fact about the token, not a scope, so an operator's or a service's
token with a claim is bound too. It is asked by `ResolvePartition` (every open),
`Callers.Session` (a session outside the claim, before any finer check),
`Callers.Partition`/`Resolve` and `module.Serve` (module routes at partition scope, and
the place an app-scoped route names), `FindSessions` and `ListPartitions` (narrowed to
the claim; `?partition=` naming another is refused), `GetPartition` and
`CompareSessions`. `GET /v1/me` shows it. An operator route that names no session and
no partition (traces, metrics, views, stats, the fleet, the catalog, its writes) refuses
a bound token at the edge, as no partition's, unless its use case narrows to the claim
(the route table's `Narrows`: the session listing, the partitions' listing, the
explicit open, and the traces read by a `session_id` in the claim).

**The app claim and the outside identity** (built 2026-11-11, `docs/2026-11-11-design-identity.md`
§4.4, §6). An identity an outside issuer vouched for carries `Issuer` (the issuer's URL)
and `Apps` (the apps its token's audience names); the node's own callers carry neither.
One rule decides, `Identity.InApp(app)`: nil for an identity that names no apps or at
one of its apps, else `auth.forbidden` (detail `{field: "aud", code: "app_claim",
value: <the token's apps>}`); an outside identity naming no app stands at none. The edge
asks it once, in `authn`, on every route whose pattern names `{app}`, before the caller
is resolved: a token for another app is refused before any session is read, so it never
learns whether one exists (a token for the right app naming another app's session is
`not_found.session`, as for anyone). `usecase.Callers`, `module.Serve` and the use cases
never ask it. A public route under an app (the agent card) reads such a token as no
credential, as a stale one, and a public route with no `{app}` reads the identity as it
verifies. `FindSessions` narrows a listing to the token's apps (`?app=` naming another is
refused), and a delegated identity is held to its actor's apps as to its claim
(`Delegated`). The authorizer caps an identity with an `Issuer` to the session scopes
(`sessions:create`, `sessions:read`, `sessions:write`; no `packages:read`, never an
operator's or an admin's), whatever `--operator-audiences` and `--audience-scopes` say,
so it is never an operator or a service; and the admit step refuses it every route of
class `operators` whatever its scopes, 403 `auth.forbidden` with the detail `{field:
"issuer", code: "outside_identity"}` (on an admin route under an app the app claim is
asked first). The caller's own listing, `GET /v1/sessions?mine=true`, is anyone's and
stays open to it. An outside identity comes from the node's outside issuer
(`--identity-issuer`, §4.4) or from a composer's authenticator (`arbor.WithAuthenticator`);
neither is ever marked built-in.

| Coarse scope | Grants |
|---|---|
| `sessions:create`, `sessions:read`, `sessions:write` | the user scopes: open a session, read and act within one you reach |
| `sessions:read_all` | the operator's view: every session, and the ledger |
| `admin:read` | the admin reads: apps, builds, releases, revisions, settings, prompts, nodes, views, identities |
| `bundles:publish` | build with `publish: true`, publish a revision, move a label |
| `settings:write` | put settings, prompts, fleet config |
| `admin:write` | the union of the three above, and `identities:write` |
| `identities:write` | invite, revoke and reissue managed identities, and nothing else: a service that signs people up (below) |

The authorizer maps audience to scopes from deployment config (`--operator-audiences`,
default `employee,service`; `--audience-scopes`): an operator audience adds
`sessions:read_all` and `admin:read`, the service audience `admin:write` too, an
unnamed audience holds the user scopes, anonymous only the session scopes, and an
identity from an outside issuer at most the session scopes (above). A managed identity adds
its `scopes` attribute.

**`identities:write`** (built 2026-11-09) is narrower than `admin:write`, which implies it:
the invite, revoke and reissue routes are declared for it (the listing stays
`admin:read`'s). Its holder hands out only what it holds itself (`domain.MayHandOut`): an
invite, and a revoke or a reissue of an identity, is forbidden unless every scope that
identity gets, its audience's by the deployment's table and its `scopes` attribute's, is
the caller's, so it cannot mint an operator or take over one's identity. An `admin:write`
holder hands out anything, as before.

The **caller** (`domain.Caller{Identity, Kind, Participant, Grants, Scope, Session}`)
is resolved once per request by the edge (`usecase.Callers`: `Session`, `App`,
`Partition`, `Resolve` for module routes) and handed explicitly to every session use
case; app use cases read the identity from the context. Its kind (`domain.KindOf`) is
`service` by the reserved audience, `operator` by `sessions:read_all`, `participant` by
a present seat, else `outsider`; anonymous is never a service or an operator.
`Caller.AnonymousOK` says whether the scope supports anonymous callers (below); it
is resolved only for an anonymous identity.

**Arbor's own machinery** is told from the outside by `Identity.Internal`, set only by a
constructor in `domain` (`ServiceIdentity`, the quality host and the node's in-process
publishing; `ScheduleIdentity`, a schedule's firing), never from a token. `NodeIdentity`
(`arbor:node`, the app's own code calling the API in process) leaves it unset, and so
does every service token: an app's backend reaching the node through the API is outside,
like any client (`docs/2026-11-06-design-exposure.md` D3).

**The identity a turn runs as** (`domain.Activation.Identity`, put on the context the
behavior and its steps run with, so a tool, a module's call or a use case a step
reaches reads it with `IdentityFrom`) is the speaker of what woke the turn
(`runtime/turn_identity.go`), read from the messages' `Speaker` field (§2.2), never
from a payload. The rule (built 2026-11-04, the defect pass's D1):

1. **A message carries its speaker** on the field the platform writes: a post from
   outside the caller's participant, a binding's delivery its outbox row's.
2. **Every message a turn sends carries the turn's speaker**, whatever its kind and
   whatever the behavior set (`stampSends`): a forwarded user message, a spawn's boot,
   a report to its parent (an outbox row, whose speaker the spawn binding's delivery
   carries), a timer to itself, a message to a peer root. So a child's report carries
   who woke the child, and the chain holds through any depth. A fact (to no one)
   carries none.
3. **A turn runs as the speaker of what woke it.** The last user message in the batch
   that names a speaker decides (it is the one the agent is answering); with none, the
   last message of any kind that names one. When that speaker is a present
   participant, the turn runs as its `{Subject, Audience, Scopes}` from the session
   row's participants (no extra store read), and that speaker is the turn's. A user
   message posted for someone (`posted_by`) with no speaker runs as the poster's
   subject with the session's audience grant.
4. **The fallback is the principal**: a speaker who left or is unknown, or a batch that
   names nobody (a boot, a participant fact, a report from a turn nobody present
   woke), runs as the first present participant, in join order, in the principal role
   the pinned definition declares (§4.3; the implicit `user` of an app that declares
   none), with its row's `{Subject, Audience, Scopes}`; with none present, as the
   session's creator from its grants: the first subject grant's subject (else
   `session:<id>`) and the first audience grant's audience (else `anonymous`), with no
   scopes. Never a seat chosen by its id. Such a turn has no speaker, so what it sends
   carries none.

A user message's speaker is its field alone, on a post and on a forwarded message (a
speaker an actor writes into a payload is removed); the SDK, the loop's speaker tags
and the console read the field (defect pass P5). A participant row keeps the scopes
its identity carried (`Participant.Scopes`: what the authenticator gave that person,
their token's and their audience's together): the creator's at creation, a self-join's,
the identity an anonymous participant is identified as; an invitee's are unknown (none)
until they post. When the same subject posts with a different set, `PostMessage`
refreshes the row before the message lands (`IdentifyParticipant` with the subject the
participant already has: one write, no event; a service posting for the person does
not refresh it). The runtime decides no scopes of its own: it copies the row's, and
the other cases carry none; whoever decides access from the turn's identity unions in
the scopes its audience maps to as well (the console module's wiring does). Nothing
else reads the field: not the read filter, not a ledger event, not the participant on
the wire (`GET …/participants` never shows it). So two operators in one session act
each as themselves, with their own scopes, not as its creator.

**The speaker is not the principal** (`docs/2026-11-10-design-connections.md` §1). The identity a
turn runs as is who woke it; who an actor *acts for*, whose credentials its calls may
carry and whom its outbox speaks to by default, is its principal, a fact of its row set
at creation (§1 "Principals"). A turn a staff member woke on a desk bound to the customer runs
as the staff member and still acts for the customer: what it says is hers unless it says
`for: everyone`, and a connection it uses is hers. There is no `as:` argument.

**Anonymous callers: 401 or 403** (owner's rule, 2026-10-05). A route **supports
anonymous callers** when (1) the scopes the deployment gives the anonymous audience
(`DefaultAnonymousScopes`, `httpapi.Deps.AnonymousScopes`, the authorizer's
`--audience-scopes`) include the scope the route declares, and (2) the settings in
force admit the `anonymous` audience. Settings are frozen by app version: a route that
names a **session** reads that admission from the session's pinned definition
(`SessionParams.Anonymous`, what it was opened under, no catalog read), so publishing a
revision that stops admitting anonymous callers changes no session already open (an
operator who wants them stopped terminates them); a route that names an app's
**ingress** (opening a session through it, an instance, A2A, a partition's post) reads
the revisions the ingress's target yields, since a session opened there runs one of them
(any member of a split that admits them, its labels as they resolve now;
`usecase.Callers.Ingress`); a route that names only an **app** (an app-scoped module
route) reads the revision the app runs now (its latest, or `catalog.DefaultSettings`; an
app with no release has none). If either is missing the route does not support them, and an anonymous
caller is answered **401 `auth.unauthenticated`**: signing in is what would change the
answer. When both hold and a finer check refuses (no grant for the action on this
session, a role that may not do it, another participant's instance) the answer is
**403 `auth.forbidden`**: signing in as nobody in particular would not change it,
having the right grant would. An identity that is not anonymous is never answered 401
for lacking a scope or a grant (403); a bad or expired credential is 401 as before.
Operations that cannot be done by an unnamed caller at all (joining a session as
oneself, identifying a seat, `?mine=true`) are 401 for an anonymous caller. One
function decides: `Identity.Refusal(anonymousSupported, why)` (`Caller.Refuse` and
the open rule, `AppSettings.OpenRole` §4.3, are it); the route table's scope check,
its participants check, the module mount and the open rule all go through it.

| Method | Rule |
|---|---|
| `Privileged` | operator or service |
| `May(action)` | privileged passes; a module action by the role's grants; a session action by `Holds` |
| `Holds(action)` | a participant holds `session.read`; any grant naming the action whose principal is the role, the subject or the audience |
| `Reaches(action, actor)` | a service reaches everything; an operator reads every actor but posts, tails and ends only where the session grants it; a participant reads all it reaches and acts by its grants, a definition-scoped grant only on its own instance |
| `ReadsLedger` | privileged, or a role granted `ledger.read` |
| `May(session.upload)` | privileged, or a role granted `session.upload` (the attachment upload is its own grant; posting does not carry it) |
| `MayAnswer(call)` | the addressee, or anyone who may post when none is named; privileged for an external call |
| `ReadsBlob(blob)` | a ledger reader; else a blob a participant uploaded |
| `Admits(audience)` | a stream entry's audience against the caller's seat |
| `ReachesInternal(dev)` | an internal actor (one not exposed): a service whose identity is `Internal` (the quality host, a schedule's firing; `domain.ServiceIdentity`, `ScheduleIdentity`, never from a token), or an operator on a `--dev` node; never an app's backend through the API, nor `arbor:node`'s calls |
| `SeesInternal` | an internal actor's outbox and rows in the session's reads: privileged; a participant or an outsider sees exposed actors only |
| `Poster` | the speaker stamp: participant and role, `by`, `posted_by` from `Actor` |
| `InstanceKey(mode)` | the key an instanced root takes for this caller |
| `Refuse(why)` | `Identity.Refusal` with the scope's `AnonymousOK`: 401 for anonymous where unsupported, else 403 |
| `View(manifest)` | what the caller may do, the roles it may join, its instances |
| `ReadFilter` | the one seam every read a participant makes passes through: the forest it reaches; an actor row without state, meter or caps and with a held call's arguments only when it may answer; the session without params, grants, meter or caps; a park or retry without its cause |

### 4.2 Access at the edge

Every route declares who may call it (`httpapi.Access`); a route without a
declaration does not build. The edge checks the coarse scope, resolves the caller
against the session or app the path names, checks the class, and only then calls the
handler; no handler decides access. An anonymous caller refused at any of these steps
is told 401 or 403 by the rule in §4.1.

| Class | Admits | Routes |
|---|---|---|
| operators | a scope an operator holds (`sessions:read_all`, `admin:read`, `admin:write`, `bundles:publish`, `settings:write`; `admin:write` implies the admin reads) | 77: admin, builds, releases, revisions, labels, ingresses, settings, prompts, partitions, schedules, nodes, config, views, price, identities, traces, metrics, the session listing, the explicit open (`POST /v1/apps/{app}/sessions`), fork, unpark, caps, session delete |
| participant | a caller with one of the route's actions on the session (`session.read`, `session.post`, `session.tail`, `session.terminate`, `session.upload`, `ledger.read`) | 19: the session read, outbox, roots and their posts and tails, messages and a message's read (its sender's or an operator's, `GET …/messages/{mid}`), calls, blobs, participants list; the ledger, logs, exchanges and costs behind `ledger.read` |
| anyone | a scope, whoever holds it (anonymous included where the rule above holds) | 13: the open through an ingress and the partition's post to a named root (`sessions:create`), the partition's read (`sessions:read`; the use case admits an operator, a participant of one of its sessions, or a caller whose partition it is), join, leave, identify, me, the package registry's four (`packages:read`); the listing with `?mine=true` |
| module | the module route's own action, after `Callers.Resolve` | 5: `GET|POST|PUT|PATCH|DELETE /v1/apps/{app}/m/{module}/{rest...}` |
| public | no credentials needed; a bad credential reads as anonymous | 2: capabilities, redeem |

Two routes vary by request (`When`): the listing is an operator's unless `?mine=true`,
and the build route needs `bundles:publish` when its body publishes or releases.
With `?mine=true` the listing's read filter runs inside the use case:
`usecase.FindSessions.List` keeps the sessions where the caller's subject is a present
participant, reads each row through the caller's read filter and says per row whether
the caller reads its spend (a ledger reader of that session); the edge renders that
verdict and judges nothing itself. Acting for someone is the delegation header
(`X-Arbor-On-Behalf-Of: <subject>`, §4.4: a service anywhere, an operator on a `--dev`
node); a request carrying `?as=` is refused on every route, once, in the edge's admit
step (`req.invalid.params`, naming the header). The route table writes the full paths, `/v1/…` (the API is at
the root).

**What a participant reads.** A participant reads the **outbox**, never the ledger:
`GET /v1/apps/{app}/sessions/{id}/outbox` (`?after=`, `?limit=` up to 1000, `?agent=`,
`?follow=true` for SSE `entry` frames with the reached actors' `delta` and
`tool_progress` frames) answers, from any position, every stream row of an exposed actor
the caller reaches (an internal actor's outbox is an operator's or a service's to read), admitted by its audience (a `call_waiting` the caller may not answer
loses its arguments; another participant's instanced root is out of her reach, so what
it emits, even addressed to her, she does not read: what one participant's instance
means another to read goes through a root both reach, or a send to her instance,
`desk[<key>]`), every post from outside to an actor the caller reaches (an external call's
completion only to its poster) and the participant facts, as `{pos, entry: emitted |
posted | fact, agent, kind, payload, for, at}`. A `pos` is a ledger position, drawn from the
store's one sequence (`ledger_pos`) every session shares: it orders a session's entries
and `?after=` resumes at one, but a fresh session's first entry is not 1 and the numbers
between two of its entries may belong to other sessions. A root's SSE tail (`roots.tail`,
`events.tail`) is the same stream continuing at `{pos}-0`, with the live deltas. A tail
opened with a `?cursor=` receives every durable entry after it, exactly once and in
order, however long it was away and whatever happened to the stream (a trim, an expiry,
a restart of a single node): the stream is a cache, and the node heals from the durable
outbox what it does not hold (`docs/read-write.md` §4.4); only deltas may be skipped, and
a `gap` frame is sent only for rows the store no longer holds (a session archived or
purged while followed). A tail opened with no cursor means from now, and what the stream
happens to hold; history is the outbox read's. A tail
of an internal root is `auth.forbidden` to anyone but an operator or a service. The ledger, its follow, logs, exchanges and costs are a **ledger reader's**:
operators, the service audience, or a role granted `ledger.read` (the kernel's grant
namespace, which no module may take; no role holds it by default). A participant's
session read carries ids, the app, release and revision, status, participants, roles, labels
and each actor's projection and `receiving` flag, and nothing of the definition,
state, spend or a park's cause. The three floors are one test over every GET route a
participant can call: no step, recorded entry, another participant's whisper, entry
for no one, actor state, definition or spend field reaches it.

**The participant's client.** `@arbor/client` (`client/`, `docs/2026-10-10-design-application.md`
§9) is these routes as a TypeScript package for an app above Arbor, in the browser or in
Node: `connect({url, token})`, `sessions.open` (with `X-Arbor-Contract`, whose drift the
create response reports as a `contract_drift` warning), a session's `describe`, `send`,
`follow` (the outbox follow or a root's tail as typed frames, resumed from its last id),
`answer`, `calls`, `tools.on` (client tools answered while following), `events.emit`,
`participants`, `artifacts` and `close`, and the node's `me`, `redeem`, `capabilities`
and module routes. It names no operator route (`TestTheClientCallsOnlyParticipantRoutes`).

### 4.3 Participants, roles and seats

The session declaration declares the roles (`bundle({ session: { roles: {role: {max,
principal, join: self | invite, may: [actions]}} } })`; exactly one role is principal; an
app with none has the implicit role `user`, max 1, principal, self-join), and each root
declares its **gate**, the roles whose posts it takes (`.participants([...])`, default the
principal role; a relay's likewise). A gate names declared roles only (the lint
`participants/undeclared-role`). Settings say who holds a role, once per app, in the
**role map** (`role: {<role>: [admit, ...]}`, `domain.AppSettings.Roles`): a list of
admits, any one of which admits, each an audience (a bare string) or `{audience?,
attrs?}` matching the audience and every attribute the authenticator exposed
(`Identity.Attributes` is `map[string][]string`: an attribute carries several values, a
caller's groups, and an admit's value matches when it is one of them, compared whole,
never split). An admit's value is refused only empty, over 256 bytes or holding a
control character, so `Domain Users` is a value to admit. A managed identity's row keeps
one string an attribute (`rpg-dm, players`), split on spaces and commas into the
identity's values when the row is read (`directory.ManagedIdentity.AsIdentity`). The map
is data, not an expression, and names no root. Three audiences are reserved in it: `anonymous`,
`service` and `authenticated` (any signed-in caller).

**The open rule** (`domain.AppSettings.OpenRole`, `docs/2026-11-06-design-exposure.md` D1): a caller
may open a session at a root when the role map puts them in a role the root's gate
admits, and they take the first such role in the gate's order (`RoleOf`). The root is
the one the open names (an exposed one; an internal root is refused, `auth.forbidden`
with the detail `root`, code `internal`, to anyone but Arbor's own machinery and an
operator on a `--dev` node), else the first exposed. Otherwise `auth.forbidden` with the
detail `role`; an anonymous caller is `auth.unauthenticated` where no role an exposed
root's gate admits admits `anonymous` (`AdmitsAnonymous` over `ServedRoles`, the app's
half of `Identity.Refusal`) and `auth.forbidden` where one does but not at this root. A
schedule's firing is the app's own and is not judged, nor is a replay on an explicit
revision (the quality host's open, a privileged caller's): the role map says who of the
deployment may open the app, and an evaluation is none of them, so a fresh case runs on
an app whose role map admits only its users; either takes the role the map gives, else
the principal role (`CreatorRole`). An exposed root's `http` module admits the union of
the role map's admits of its gate's roles (`HTTPConfig.Admits`, `ExposureAdmits`), with
the platform signals its exposed entry gives (`events`).

**The grants an open makes** (`docs/2026-11-06-design-exposure.md` D1, D6). The creator holds
`session.read` and `session.terminate` on the whole session, and post and tail on the
root it opened at. Each exposed root's gate grants its roles post and tail on that root
(an instanced root's grant covers its instances, each only for the participant its key
names); a relay's gate grants its roles post and tail on every exposed child of its
definition; an internal root grants no one. In an app that declares no roles the
implicit role holds the creator's session-wide grants as well, and every exposed root
admits it. The configuration grants nothing: a role holds `session.grant` (who manages
the seats) or `session.terminate` only by its `may`, as it holds `session.upload` or a
module's actions; an operator and a service hold `session.grant` whatever the grants
say.

The ingress is asked before the open rule: a private one refuses an unprivileged caller
before the role map is read (`auth.forbidden`, detail `ingress`, §5.1).

`domain.Seats` is the one seam for every seat decision: `Join` (the role exists;
self-join needs a signed-in caller whose identity the role admits, joining in its own
audience; an invitation needs `session.grant` and an audience the inviter may hand
out), `Leave` (oneself or `session.grant`), `Identify` (an anonymous seat takes the
caller's subject with the session token as proof, or by `session.grant`) and `Open`
(the roles a seatless caller may take). What stays in the stores is what must be
atomic: the seat count under concurrency and one present seat per subject. The
creator takes seat `p1` at creation in the role the open rule gives
(`CreatorRole`); an anonymous creator's subject is `session:<id>` and the minted token
is returned once. A root that admits roles hears `participant_joined`, `_left` and
`_identified` of those roles through its session-facts binding (`BindingSource.Roles`,
the roles it admits): a join in a role it does not admit delivers it nothing and wakes
nothing (2026-10-28, field report finding 9; it was every role's before). A model reads such a fact as one plain sentence ("staff Richard joined", "customer signed in": `domain.ParticipantFactSentence`), never the participant's subject or audience, by any path: the agent's window and its compaction, the quality judge's transcript (`match.Transcript`, through `CanonicalStep.ModelConsumedLines`) and the supervisor's inspection; the ledger keeps the payload as it is, for the operator, compare and the console. A person reads it the same way: a participant's subject, audience and scopes are read by a ledger reader (an operator, a service, a `ledger.read` holder) and by that participant themself, and by nobody else (`domain.Caller.SeesIdentityOf`, one rule): everyone else reads a participant as its id, role and name, in the participants list, the session's row, view/overview and view/topology, and in a participant fact on the outbox and its follow and the root's tail, whose stored row stays whole. So a role granted `ledger.read` reads every participant's identity: an app author grants it only to a role that may. Grants derive from participation: a
present participant holds `session.read` and its role's grants; one who left holds
nothing.

The seats are three routes beside the listing (`GET /v1/apps/{app}/sessions/{id}/participants`):
`POST /v1/apps/{app}/sessions/{id}/participants {role, subject?, audience?, name?}` joins (no
subject: the caller; a subject: an invitation), `DELETE …/participants/{pid}` leaves, and
`POST …/participants/{pid}/identify {subject?, audience?}` identifies (the session token
in `X-Arbor-Session-Token` when the caller identifies themselves). From the shell they are
`arbor session join --session <id> --role <role> [--subject <id>] [--audience <a>]`,
`arbor session leave --session <id> [--participant <pid>]` (default: the caller's own
present seat) and `arbor session identify --session <id> --participant <pid>
(--session-token <t> | --subject <id> --audience <a>)`. An open's role is the open rule's;
a join names its role.

**Several participants in one browser** (2026-10-28, field report finding 10). On a
`--dev` node an operator holding `admin:write` mints a participant's token:
`POST /v1/dev/tokens {subject?, audience, name?}` answers 201 `{token, subject,
audience}`, a token through the node's issuer holding `sessions:create`,
`sessions:read` and `sessions:write` and no admin scope (`domain.DevTokenRequest`: no
subject takes `dev-<name>`; a reserved audience or a malformed subject is
`req.invalid`); off a `--dev` node the use case refuses it `auth.forbidden`, as a plain
fork. From the shell: `arbor dev token --subject <s> --audience <a> [--name <n>]`.
`GET /v1/me` says `dev: true` on a `--dev` node and `users: true` where the identities
plane runs. The console's session page says who you are on every node; on a `--dev`
node its tiles seat a minted participant ("join as": mint, then join as the token, or
the operator inviting the minted subject for an invite-only role) and the chat's
composer posts as any tile identity the browser holds ("speak as").

Every post names its speaker: `PostMessage` sets the message's `Speaker
{participant, role}` from the caller's present seat (the payload keeps no copy) and the
payload's `posted_by` from a delegated identity's actor; a client payload naming either
is refused. On a root admitting more than one role the model
reads `[role Name] text`.

### 4.4 Authentication and delegation

An **authenticator** (`domain.Authenticator`, `docs/2026-11-11-design-identity.md` §2) turns a
credential into an identity or steps aside. The edge reads the request's credential once
(`domain.Credential`: the Authorization header's scheme and token, the `DPoP` header as
sent, and whether the request came from loopback with no forwarding header) and refuses a
header that is not `<scheme> <token>` before any authenticator runs. A chain runs per node
(`--auth`, first handled wins): `users` (managed identities, always first), `jwt` (the
node's self-signed HS256 tokens, `--secret`), `local` (the data dir's `arbor.token` and
trusted loopback, the local profile's default with `jwt`), `none`; each handles the
`bearer` scheme alone (`local` also a credential-less loopback request). No credential is
anonymous; a credential presented that no authenticator handles is
`auth.unauthenticated` ("credential scheme not accepted"), never anonymous. An
authenticator given in code is added to the chain after `users`
(`arbor.WithAuthenticator`; `arbor.WithAuthorizer` sets the authorizer); only the node's
own authenticators may answer the reserved `service` audience (or anonymous, an empty
subject, `Internal`), and the chain refuses such an identity from an added one as
`internal.authenticator` (500). `auth.Static` is the in-memory authenticator with its
failures; `auth/authtest` is the contract suite every implementation passes. Public routes
authenticate leniently. The **issuer** mints session tokens (subject `session:<id>`,
audience anonymous, 24 h), user tokens (`arbor admin token`) and identity tokens
(`iid`, `gen`, 365 days by default), and refuses an identity token outside the `users`
authenticator.

**Delegation** wraps every chain: a caller authenticates as itself; with
`X-Arbor-On-Behalf-Of: <subject>` (which the edge reads into its own argument) it must be a service, or an operator on a `--dev`
node; the subject must resolve to a managed identity that is not revoked, else a
present participant of a session of this deployment; the result is one identity, the
person's, with `Actor` who really called. The kernel stamps it as the speaker and
`posted_by`. An in-process caller builds the same with `domain.Delegated`.

**Managed identities** (tier 2) are invites: an admin or a service mints a one-time
code with a TTL (24 h by default, 10 min for the bootstrap, at most 30 days) bound to
an audience and attributes; whoever redeems it (`POST /v1/auth/redeem {code, name}`)
gets a long-lived token Arbor issued and a row the node reads on every request, so a
revoke stops every token at once; reissue is revoke plus a fresh invite for the same
subject. Stores keep only the code's hash. On first start with `users` on and no
identity the node prints one setup URL (`<console>/join?code=…`); `arbor admin
bootstrap` mints one from the box. `arbor admin identity list | invite --audience <a>
[--name] [--attr k=v] [--ttl] | revoke <subject> | reissue <subject> [--ttl]` are the
operator's routes from the shell. The bootstrap admin holds `admin:write
sessions:read_all` through its `scopes` attribute, read from the row, never from the
identity's attributes. `GET /v1/me` shows the caller's own `attributes`, each a list (the
values roles admit on; `{}` for none), and a managed identity's row in `identity`, its
`attributes` the stored strings, and for an outside identity its `issuer` (the URL) and
`apps` (the apps its token names). The tiers the node advertises are `none` (local or none
in the chain), `local` (users), `custom` (one added with `WithAuthenticator`) and
`enterprise` (the outside issuer).

**The outside issuer** (`auth/oidc`, `docs/2026-11-11-design-identity.md` §4) is one OIDC issuer a
node trusts, named by `--identity-issuer <file>` (`ARBOR_IDENTITY_ISSUER`; YAML or JSON;
one issuer per node, a change takes a restart). The root reads the file at boot
(`oidc.ParseConfig`) and checks it (`Config.Check`, given the node's operator audiences and
audience scopes: an outside audience named an operator audience, or given by
`--audience-scopes` any scope beyond the session scopes, refuses the boot); a missing,
malformed or refused file refuses the boot with `req.invalid`, the detail naming the key and
the reason the file's path. `oidc.Provider` is a `domain.Authenticator` for the `bearer`
scheme that judges only a token whose `iss` is its issuer, verifies it through `go-jose/v4`
against the issuer's key set (ES256 or EdDSA, a `kid` required), and maps its claims to an
identity with a subject, an audience by the subject's kind, attributes, a name, an actor, a
partition, the `Issuer` and the `Apps` its `aud` names, and no scopes. The chain runs
`users`, then an authenticator added with `WithAuthenticator` (`custom`), then the outside
issuer (`oidc`, never marked built-in), then the rest in the order `--auth` gives
(`--auth users,local,jwt` with both reads `users, custom, oidc, local, jwt`); the tier it
produces is `enterprise`. Its HTTP client is the node's egress guard's
(`oidc.GuardedClient`), so an issuer on a private or loopback address needs
`--http-allow`. The key set's first fetch starts at boot (`Start`) and the boot does not
wait for it: outside tokens are 503 until a fetch succeeds (at once, never held, while that
first fetch is in flight), and the node warns `identity_issuer_unreachable` live, from a
failed attempt (its `since`) until the next success, none while the first fetch is pending;
the provider is closed at shutdown and on a
boot that fails after building it. The set is kept in memory,
refetched on an unknown `kid` at most once per `jwks_refetch` and at the response's
`max-age`, and while the issuer is unreachable a cached key verifies for up to
`jwks_max_stale`; a key set it cannot decide without is `unavailable.identity_issuer` (503).
The node says what it trusts: `GET /v1/capabilities` has `oidc` in `auth.chain`,
`enterprise` in `auth.tiers`, `auth.issuer` (the URL) and `auth.sign_in: {url}` when the
file names a sign-in page (the node never redirects to it); the reflection (`GET
/v1/admin/nodes`) has `issuer: {url, keys_fetched_at?, last_failure?, last_failure_at?, client_kid?}`. Every link of the
chain is counted (`arbor.auth.verify` by `auth.provider` and `auth.outcome`), and every
request to the issuer is an `arbor.auth.jwks` span with its host alone.
`auth/oidc/fakeissuer` is its issuer in process for tests, served on loopback by
`arbortest.ServeIssuer` for the node's end-to-end tests.

**The token source** (`tokens`, `docs/2026-11-11-design-identity.md` §9) is the node's own credential
at that issuer: `App.TokenSource`, a `domain.TokenSource` asked for an access token by
audience, app and scope. The root builds it when the node trusts an outside issuer and is
told the principal the fleet signs as (`--identity-client <subject>`, `ARBOR_IDENTITY_CLIENT`,
`Config.IdentityClient`, `service:<uuid>`; refused at boot without `--identity-issuer` or with
a space or control character, `req.invalid` on `identity_client`). It signs an ES256 client assertion with the fleet's key, posts a
`client_credentials` grant to the token endpoint (read from the issuer's discovery
document) through the egress guard, and caches each token in memory until it has two
minutes left, refreshing on the request path past two thirds of its life; every node fetches
its own. The fleet's keys are records of the secret plane at the environment scope
(`fleet-key.<kid>`, `fleet-key.active`, `arbor.FleetKeys`), sealed by the node's cipher; on a
node that stores secrets in clear the source refuses every request
(`unavailable.token_source`). The node ensures the fleet's key at boot, as a node service
off the boot's path (`tokens.Source.Ensure`, the path the first assertion takes, one key of
two nodes starting at once), so `arbor admin fleet-key list` shows it before any token is
asked for; the reflection's `issuer.client_kid` is the active key's `kid` as the source last
read it (at that ensure and at each assertion it signs, kept in memory, never a store read
per reflection), so a change of the active key made on another machine shows on a node at
its next assertion. While the key is not there the node warns `fleet_key_unavailable` live,
its reason naming the class (secrets stored in clear, from boot; the store unavailable,
tried again every 30 seconds), gone once the source has read the key. Enrolment and
rotation are the operator's, on the machine against the fleet's store as `arbor admin
bootstrap` is run (`arbor.OpenFleetKeys`, with the nodes' `--master-key-ref`; no route):
`arbor admin fleet-key list | add | set <kid> --active | rm <kid> --yes` (each `--json`,
the public JWK alone; `docs/2026-11-11-design-identity.md` §9.3). A failure is `unavailable.token_issuer` (retryable) or
`auth.token_refused` with the issuer's error as the detail's code; each request is an
`arbor.tokens.fetch` span by `token.audience` and `token.outcome`. Nothing consumes it yet:
the Uplink client's dial is its first consumer, still to be built.

### 4.5 Guardrails

The policy is settings' (`app.guardrails` app-wide, `actor.<name>.guardrails` for one
agent, resolved over the app's key by key: `rules` is one key, an agent's list replacing the app's
whole and `rules: []` dropping it; `per_turn_cap` merges by tool name, `cycles` by its own keys;
a scalar at its zero is unset, so an agent's `pin_signatures: false` or empty `leaked_calls` does not
turn the app's off, which fails closed), pinned per definition into the session's params:

| Setting | What |
|---|---|
| `rules: [{match: name | prefix.*, action: allow | warn | block | halt | approve, reason, to}]` | the first matching rule decides; `warn` runs the call and records `guardrail_warn`; `block` answers `blocked by policy: <reason>` and records `guardrail_block`; `halt` blocks it and every later call and ends the turn with exit `guardrail_halt` and an `error` row; `approve` holds the call for its addressee |
| `per_turn_cap: {tool | "*": n}` | a tool blocked past n calls in a turn |
| `max_repeat_calls: n` | identical calls (name and canonical arguments) blocked past n |
| `pin_signatures` | registry tools' schema hashes pinned at creation; a changed tool is offered but every call blocked |
| `cycles: {off, no_stubs, max_period (4, at most 8), repeats (3, at most 10)}` | an identical call whose result cannot have changed is answered from the earlier one (a stub); a repeating block of calls gets a note, then one more repetition ends tool use with `guardrail_cycle {action: stop}` and the closing call |
| `leaked_calls: retry | strip | off` | a tool call printed as text is caught before the reply leaves |

The leaked-call guard (`loop/leaked.go`, `loop/leakguard.go`) screens the final reply
before it leaves and sorts each leaked block by kind; the kind decides the action:

| Kind | What | Action |
|---|---|---|
| **call** | a tag named for a declared tool, a declared note key, `tool_call`, `function_call` or `tools` wrapping a JSON object; a JSON object, bare or alone in a code fence, naming a declared tool with its arguments; a line describing a call to a declared tool whose name is unmistakably an identifier, with the argument lines after it; a heading naming such a tool (a line that opens with the name and ends with a colon, or `name:`, `tool:`, `function:` naming it) over lines naming its parameters (`- **stat**: sharp`, `  stat: sharp`; the parameters are the tool schema's properties) | under `retry`, the reply is discarded and the model asked once more with a system note (the extra model call counts against the turn); a call that leaks again, or any call under `strip`, is stripped (a described call's whole line) |
| **prose** | a tag wrapping text the agent meant to say (`ask`) | never retried: the tags go, the text stays (unwrapped) |
| **secret** | a tag wrapping narrator-only prose: `secret`, `secrets`, or a declared note key (its singular or plural) | never retried: removed whole |
| **stray** | a call template's tag standing alone, wrapping no call: `<tools>`, `</tools>`, `<tool_call>`, `</function_call>` (not in inline code) | never retried: the tag is removed |

A tag that wraps narrator-only prose is a secret and is removed whole; the same tag
wrapping a JSON object is a call (retried, then stripped). Ordinary markup (HTML
elements, `think` and its kin) is never a text tag, a text tag inside inline code is
not looked at, an unclosed text tag passes, and a secret tag counts only when its
closing tag starts within 4 KiB of its opening. Tags are paired in one forward pass
with ASCII case folding, and a same-name tag nests (`<ask>a <ask>b</ask> c</ask>` is
one block). A code fence opens only at the start of a line and is a code sample unless
its whole content is one call naming a declared tool or note key; nothing inside a
sample is looked at. The screen is staged: prose blocks are unwrapped first, then tags
and objects are found in what that leaves, then described calls in what is left. The
closing call (past `max_calls`, a cycle stop) and a resumed reply are stripped, never
retried. Each block records `guardrail_leaked_call {tag, bytes, action}` (`retried`,
`stripped` or `unwrapped`), never its content.

What the guard cannot know, and lets through: a JSON object of a tool's arguments
with no name (`{"stat": "sharp", "reason": "…"}`), which reads exactly as JSON the user
asked for with the same keys; text beside a tool call that shows the model's reasoning
(an interim reply is prose: `loop.interim_text: drop` keeps it off the outbox); a call
described by a heading whose tool's name is no identifier (`roll`, `read`: no `_` or
`.`), or whose tool declares no parameters; and a printed call longer than the stream's
64 KiB hold (below).

While a reply streams, the stream runs the same stages: a segment that may open a
leaked tag, object or fence is held until it is classified, at most 4 KiB, or 64 KiB
when it reads as a call (a call tag around an object, an object opening with `name`,
`tool`, `function` or `type`, a fence whose content does), and a line that may describe
a call at most 2 KiB. A printed call longer than 64 KiB streams before the final screen
removes it (the limit: the retry's `retract` withdraws it, a strip leaves it on the
delta stream); a held block that is a leak is dropped, and
anything else streams as it was. A parity test runs every reproduction at several
chunk sizes. The streamed text can differ from the reply in whitespace only: the
stream keeps the spaces and blank lines around a dropped block, which the reply folds;
what each keeps is the same. When a discarded reply had streamed text, a `retract`
outbox row `{chars, reason: leaked_call, epoch}` withdraws it. The loop also bounds
repeated identical failures (3), the calls per turn (`loop.max_calls`), and a
deferred or unloaded tool's call.

### 4.6 Pricing and budget policy

The meter is the kernel's and exact; pricing (§3.2) and policy are outside it. The
policy is settings' `app.budget` (`session_micros`, `soft_pct` 80, `wrap_pct` 95,
`overage_pct` 10, `on_exhausted: finish | refuse`, `conserve_child_fraction` 0.25),
pinned on the session and translated at creation into one session cap on
`cost_micros`: `notify` at the soft and wrap lines, `refuse` at the pool under
`refuse` (the door turns a new message away with `conflict.budget_exhausted`, the
loop and `ctx.llm.text` refuse) and `notify` under `finish`, and `notify` one past the
pool plus the overage (the breach). The loop reads its **mode** from the same lines
on its meter view: `normal`, `conserve` (a child gets a fraction of the parent's
headroom; the children block asks to close idle children), `wrap_up` (the conserve
directive; spawns denied; reported children closed at the turn's end) and
`exhausted` (one last call with tools off under `finish`). A crash that would be
retried once the session's pool is spent (its mode `exhausted`, under either policy) is
not: the turn ends in a final step that consumes the batch, sends an `error` outbox row
`{code: budget_exhausted, reason, crash}` and a `budget_denied` entry `{lever: retry}`,
and the actor is not parked, so a retried run never gets the finish allowance again;
a crash before the pool is spent is retried as before. One turn's own spend under
`finish` is still not bounded by the pool (its last call, a tool's cost, a crash past
the line all land): an open question, the owner's. A template's `cap_micros`
is a subtree `refuse` cap on the child. The model is never told a number: pressure
reaches it as a directive. A denial is a `budget_denied` entry (`lever: model_call |
tool_call | spawn | retry`); a lever the platform pulled is `budget_lever`.

`GET /v1/apps/{app}/sessions/{id}/costs` (a ledger reader's) answers the session's
`spent_micros` (a lower bound while `unpriced_calls` is nonzero), `budget_micros`,
`mode`, `on_exhausted` (`finish` or `refuse`), `meter`, `caps`, `cap_lines` (every cap
of the session and its actors read against its counter, its lines named: `{kind (money |
steps | counter | actor | subtree), counter, scope?, limit, used, soft?, wrap_up?,
thresholds}`, `domain.CapLinesOf`) and per actor `definition` (its definition's name), `share`
(its own spend's part of the session's), `own` and `inclusive` spend, `meter`,
`subtree` and `caps`.

### 4.7 Rate limits and breakers

Rate limits, spent budgets and circuit breaking live in the gateway (§3.2): admission per
endpoint from `limits`, the breaker per (endpoint, model), `Retry-After` honoured, a
budget hold per endpoint and app, and, when nothing can serve, the runtime's park for a
limit at the edge or its retry wake (§2.9).

**Not yet built**

- The outbound delegation seam: an interceptor chain and a credential store keyed by
  what `Identity.Ext` carries; the node ships the seam on the identity only.
- A leak shaped otherwise than the guard knows (a bare object of a tool's arguments
  without its name, YAML).

## 5. The catalog and the directory

The planes beside the kernel are the catalog (5.1 to 5.4), the directory (5.5) and the
secret plane (5.6). The catalog produces pinned definitions; the kernel never asks how it came to be. It is
the `catalog` package: the record types (`Build`, `Release`, `Revision`, `Label`,
`Ingress`, `Source`, `PriceSheet`), `catalog.Store` with its own implementations
(`catalog/store/memory`, `sqlite`, `postgres`: tables `catalog_build`, `_release`,
`_revision`, `_label`, `_ingress`, `_ingress_log`, `_settings`, `_prompt`, `_prompt_tag`,
`_price_sheet`, `_tunable`, `_app_spend`, `_draft` on the node's database handle) and contract suite (`catalog/catalogtest`),
the checks that run at publish (`RequirementsOf`, `CheckRevision`, `CheckCrashRisk`,
`DiffDeclarations`), the settings form (`SettingsSchema`) and the prompt records; and
the use cases that build, release, revise, label and move ingresses. `runtime`, `loop`
and `script` never import it.

| Interface | Methods |
|---|---|
| `Builds` | `PutBuild`, `GetBuild`, `ListBuilds` |
| `Releases` | `CreateRelease`, `GetRelease`, `ListReleases` |
| `Revisions` | `CreateRevision`, `GetRevision`, `ListRevisions` |
| `Labels` | `PutLabel`, `DeleteLabel`, `GetLabel`, `ListLabels` |
| `Publishing` | `PublishBuild`, `ReviseRelease`, `PublishDraft`: a publish as one operation (5.1) |
| `Drafts` | `GetDraft`, `PutDraft`, `DeleteDraft`: an app's pending changes, one per app (`catalog_draft`, 5.1) |
| `Settings` | `PutAppSettings`, `GetAppSettings` |
| `Prompts` | `PutPrompt`, `GetPrompt`, `ListPrompts`, `ListPromptVersions`, `TagPrompt`, `UntagPrompt`, `ResolvePrompt` |
| `Config` | `PutPriceSheet`, `GetPriceSheet`, `ListTunables`, `PutTunable`, `DeleteTunable`: the fleet's configuration an operator puts, durable |
| `Ingresses` | `PutIngress`, `GetIngress`, `ListIngresses`, `DeleteIngress` (refusing `latest`), `IngressLog`: an app's ingresses and their moves (5.1) |

While a session runs, the one read of the catalog is the script host's code lookup
by digest (`domain.CodeSource`, which `catalog.CodeOf` implements); everything else a
running session needs is pinned on it. A missing thing is `not_found.build`,
`.release`, `.revision`, `.label`, `.ingress`, `.app_settings`, `.prompt` `.price_sheet` or `.draft`.

### 5.1 Builds, releases, revisions, labels, ingresses

| Thing | Identity | Made by | What it is |
|---|---|---|---|
| **Build** | the content digest: sha256 of the manifest and the bundled code (`domain.BundleHash`) | every save in the editor, boot, `arbor deploy` and `arbor dev watch` | immutable: the manifest, the artifact (the bundled JavaScript), the sources (`{entry, files}`), the source map and the contract hash (`domain.ContractOf(manifest).Hash()`); one row per digest per app |
| **Release** | a semver version the publisher carries (`1.2.0`, `0.1.0-dev.17`; no leading `v`), never assigned by the node | a developer: "I am ready" | a tag on one build with a note; never changes; the only thing a definition URN names (`app:name:<version>`) |
| **Revision** | `rN`, monotonic per app | an operator: publishes a release with the settings as they stand | a release and a settings snapshot, with the requirement warnings recorded at publish; what labels name and what a session pins |
| **Label** | a name (`latest`, `stable`, any `^[a-z0-9_-]{1,32}$` but `rN`) | a move; `latest` is moved by every publish to it | a revision, movable (a git tag over the revisions); it has no traffic meaning of its own: an ingress may follow it |
| **Ingress** | a name per app (`^[a-z0-9_-]{1,32}$`: a path segment) | an operator, through the draft; `latest` by the store | the address new sessions are opened through (`docs/2026-10-23-design-ingress.md`): a target (`label`: what the label names now; `revision`: fixed; `split`: weights summing to 100 over revisions and labels), a `kind` (the protocol: `http`, or `a2a` for an app that declares an A2A composition; `catalog.IngressKindAdmits` refuses any other), an optional `outbound` target (§3.4), `public` or private (only an operator or a service opens a private one), a note; it exposes the app, and which roots the outside reaches is the session declaration's; unversioned, every move logged |

Revision numbers are assigned by the store under a per-app lock; release versions never
are. `PutBuild` returns an existing digest's row unchanged.

**Release versions** (docs/2026-10-10-design-application.md §4). A release's version is
`BuildCmd.Version`, else the `version` of `package.json` at the sources' root; `Dev`
publishes a disposable prerelease `<base>-dev.N` (base the version, else package.json's,
else `0.1.0`; N one past the app's highest dev build on that base, the newest reused when
it is this build). A release without a version and not dev is `req.invalid.params` on
`version`. `arbor run`, boot `--app`, the embedded quality app, `arbor seed`, the console's
release and `arbortest` publish dev builds unless the sources carry a package.json
version (the quality app ships `apps/quality/package.json`). The rules, for Release and the
one-shot alike: the same digest under a released version reuses it; another digest is
`conflict.version_taken` (details: the version, the released digest, the given one, and
since 2026-10-28 `version`/`next`, the lowest version the build would be accepted under,
the next patch of the line or the next line when the contract changed, so one refusal
names the bump; no force, and the store re-checks it at write time); a version is semver or
`req.invalid.params`; and, but for a `-dev.N` prerelease, the contract may not change
within a line (the same major, below 1.0 the same major.minor): when the highest
released non-dev version of the new one's line has another contract hash, the release
is `conflict.contract_changed`, its details the lowest version that would be accepted
(the next major, or the next minor below 1.0) and the declaration diff's JSON. The
contract (`domain.Contract`) is what the layer above binds to: the exposed roots in
declared order (each with the platform signals its clients are shown), the roots (each
root's instance mode, the roles its gate admits, whether it ends its session), the
participant roles, the peer edges, the inputs and the partition, the artifact kinds and
their declarations, the client tools (name, description, params; the manifest's
`agents.<name>.client_tools`) and client events, each typed reply's schema by
definition (`replies`, omitted when there is none; not its retries), and what the bundle asks of the
environment (vars, labels, model roles, imports, the http endpoints and their methods);
never prompt text, instructions, internal definitions or doc files. Releases
list in semver order.

The one-shot publish (`publish: true`, used
by `arbor seed`, boot `--app` and `arbor run`) is build, release (reusing the release
under the version when it tags this digest), revision with the current
settings (reusing the target's or latest's when it is that release with that settings
version) and a label move (`latest` unless told otherwise). The editor's Save is a
build row only; Release tags it; the console's Code tab lists builds and releases and
publishes nothing (a revision is the draft's, `docs/2026-10-05-design-rollout.md` §3). A revision
publish (`POST /v1/admin/apps/{app}/revisions {release, label}`) is strict: what is missing
blocks (`req.invalid.settings`: a required var unset or invalid, an import needing a
grant, a prompt override its source lacks), what is unused or not admitted warns.
Each publish is one operation of the catalog's store (`Publishing`): `PublishBuild`
(the one-shot) and `ReviseRelease` (a revision and its label) make their writes in one
transaction (SQLite; Postgres under the app's publish lock; memory under its one lock),
deciding the reuse on rows they read themselves, so a failed publish leaves nothing, its
retry never mints a duplicate, and two racing for one app never both mint. The checks
run in the use case first; at write time the operation refuses, retryably, a settings
record that moved since the use case read it (`conflict.settings_moved`) and, when the
release was resolved from `latest`, a `latest` that moved to another release
(`conflict.label_moved`); the use case reads again and retries (up to 5 times).
Moving a label (`PUT …/revisions/{r}/labels/{label}`; `DELETE` removes one, never
`latest`; `GET …/labels` lists them) checks only that the revision exists; it changes
which revision an ingress that follows it gives new sessions, and nothing for running
ones.

**Ingresses** (built 2026-10-24, `docs/2026-10-23-design-ingress.md`). An ingress (`catalog.Ingress`)
lives beside the revisions, in `catalog_ingress` keyed (app, name), not in a revision (a
revision cannot say which revision runs); every write that changes one adds a row to
`catalog_ingress_log` (seq per ingress, the record before and after, `moved_by`,
`moved_at`), which outlives it. It is written only through the draft (below; the CLI's
`arbor ingress set` stages and publishes a one-change draft) and read at `GET
/v1/admin/apps/{app}/ingress` (latest first, then by name), `…/ingress/{name}` and
`…/ingress/{name}/log` (`admin:read`; `usecase.ReadIngresses`), each read carrying the
**effective split per exposed root** (`effective`: for each root a revision the target
yields exposes, the revisions that expose it, weights renormalized to 100). `catalog.Ingress.Validate` checks the
shape (`req.invalid.ingress`, details per field). **`latest`** is the system's: the store
writes it in the same operation as an app's first revision, on every path that mints one
(`CreateRevision`, `PublishBuild`, `ReviseRelease`, `PublishDraft`: the catalog's own rule,
not the caller's), following the label `latest`, of kind `http`, pushing nothing and
public; it is never deleted and keeps its target, its kind and no outbound target (only
`public` and `note` change; anything else is `conflict.ingress_system`), which is why
`arbor run`, the tests and the console open sessions naming no other ingress. An ingress
has one kind, and an app has one ingress per protocol it is reached by: a webhook target
and an `a2a` entrance are two ingresses, which may point at the same revision. The kinds
are `http` (the API as it stands) and `a2a` (Agent2Agent, below); a route of one
protocol through an ingress of the other is `conflict.ingress_kind`. **A kind's
admission** (`catalog.IngressKindAdmits`, a function the root hands the publishing and
reviewing use cases, as the schedules module is handed its poster) judges a revision's
manifest: the http kind admits every app, the a2a kind an app with at least one A2A agent
(`httpapi/a2a.Admits`). A draft that writes an ingress, or moves a label one follows,
is blocked under `ingresses.<name>.kind` (detail code `no_a2a_agents`, "no A2A agents in
this app: declare one with the a2a builder") over a revision its kind does not admit, and
a one-shot publish or a revision moving such a label is `req.invalid.ingress` with that
detail.

An a2a ingress requires a bearer token. A2A has no way for an anonymous caller to carry a session between requests, so Arbor does not accept anonymous A2A callers (the door answers 401); use an http ingress, with the anonymous audience admitted in the app's settings, for a public, anonymous surface.

**Agent2Agent, the a2a kind** (built 2026-11-07, `docs/2026-11-07-design-a2a.md`). An app is an
A2A 1.0 agent when it opts into the protocol's lifecycle as a **composition** of two
roots the SDK's `a2a({ context, task })` builder wires (docs/scripting.md
"Agent2Agent"): the **context agent**, a singleton root, the conversation (an A2A
`contextId` is the session), exposed with the annotations `a2a.role: context` and
`a2a.task: <task root>`; and the **task actor**, a root instanced by a key, one instance
per task (its actor id is the `taskId`), exposed with `a2a.role: task`, admitting the
same roles, with a peer edge to the context, over which it sends a `task_event` message
at each transition and artifact. The task's state is the SDK's task behavior's, declared
by the actor and never inferred: shown under `arbor.a2a.task` (`{state, message?,
artifacts, cancelRequested?}`, "What an actor shows"), every move an `a2a.status` entry
of the task's stream and every artifact an `a2a.artifact` one, the actor ending at a
terminal state. The edge (`httpapi/a2a.go`, `a2a_rpc.go`, `a2a_stream.go`,
`a2a_push.go`; the wire in `httpapi/a2a`) translates and holds no state:

- **The card**: `GET /v1/apps/{app}/ingress/{ingress}/roots/{root}/agent-card.json`
  (public; a private ingress shows it to an operator or a service only) at a context
  root (a task root is `not_found.root`, detail `not_a2a_agent`), derived from the
  revision the ingress routes the root to (`a2a.Card`): named and described by the
  context's `describe`; its skills the task root's own `describe`, then each described
  definition the task root may spawn (JSON out for a typed one), else the context's one,
  all replaced by `annotations['a2a.skills']`; its output modes text, JSON for a typed
  task, and the media type of each artifact kind the task writes; streaming and push
  notifications; a bearer JWT.
- **The operations**: JSON-RPC 2.0 at `POST …/roots/{root}/a2a` (`a2a.rpc`,
  `sessions:read`, each operation asking `sessions:write`, and `sessions:create` for a
  new context), `A2A-Version: 1.0` required (a header or a query parameter; absent is
  0.3, `VersionNotSupportedError`); a parse, version or operation error is a JSON-RPC
  error with a 200, authentication and authorization keep the API's status and
  envelope. `SendMessage` with neither id opens a context (a session through the
  ingress at the context root, `arbor.partition` and `arbor.inputs` from the message's
  metadata, idempotent on the caller's subject and `messageId`) and a task (an instance
  keyed by them, so a retried send reaches the task it opened), then posts the message
  (its text parts as `text`, its data parts as `data`, the `messageId` under
  `a2a.messageId`, which the behavior drops when repeated; `raw` and `url` parts are
  `ContentTypeNotSupportedError`); with a `contextId`, a task in that session; with a
  `taskId` (a live task of a context the caller is a party to), a post to it, or the
  answer of the held call its question names (an approval's `approved` from the data or a
  yes in the text, a client call's `result` the data or `{text}`). The answer is the task
  read from the actor's projection under the caller's membership once it is terminal or
  interrupted, up to 10 s (`returnImmediately`: its first transition, up to 2 s;
  `Deps.A2AWait`, `A2AFirstWait`), a parked task actor failed and one closed before a
  terminal state canceled after a cancel and failed otherwise (`a2a.TaskOf`); its
  history is the task's posts (a repeat once), its replies and its transitions'
  messages from the outbox read. `GetTask` reads the same; `ListTasks` the task
  instances of the caller's sessions through the ingress (or the `contextId`'s),
  newest first, a keyset `pageToken`, `pageSize` 1 to 100 (50); `CancelTask` posts the
  `cancel` client event and answers after the actor's next step, `canceled` or
  `TaskNotCancelableError`. `SendStreamingMessage` and `SubscribeToTask` answer the task
  first, then the task instance's stream (`usecase.Tail`) as status and artifact updates
  over SSE, closing only at a terminal state; `GetExtendedAgentCard` is
  `ExtendedAgentCardNotConfiguredError`. An id that is no task the caller reaches is
  `TaskNotFoundError`.
- **Push notifications**: `CreateTaskPushNotificationConfig` (and a `SendMessage`'s
  `taskPushNotificationConfig`) registers a run-time target of the outbound module (§3.4)
  on the task instance's stream from its end then, keyed `<ingress>#<task>#<id>`: one
  POST per later event, the protocol's StreamResponse, `Authorization: <scheme>
  <credentials>` from the config, its token as `X-A2A-Notification-Token`, at least once
  with `Idempotency-Key`, through the egress guard, ending after the terminal event.
  `Get`, `List` and `Delete` read and remove them.
- The span is `arbor.ingress.a2a.<method>` with the `session.ingress` facet. A production app adds `prod` fixed on a revision or following
`stable`.

**Drafts.** An app's draft (`catalog.Draft`, one row per app in `catalog_draft`;
`docs/2026-10-05-design-rollout.md` §3) is its pending changes: the whole configuration as
proposed (an `AppSettings`, not a patch), the code release to publish (its version; "":
the one the newest revision runs), label moves (`label → revision`, -1 removes) and
ingresses (`name → ingress`, null removes), with the bases it was started from (`base_settings`, the settings record's version;
`base_revision`, the newest revision) and a version the store bumps on every put.
`GET|PUT|DELETE /v1/admin/apps/{app}/draft` read, stage (whole) and discard it; a put
whose base the live record or the newest revision moved past is `conflict.draft_stale`
(not retryable; the details name the bases and the configuration fields that moved).
`PATCH …/draft {overlay, note?}` (`draft.patch`, `usecase.PatchDraft`, since 2026-10-25)
merges flat keys into it (`overlay` an object of the configuration's keys, RFC 7386:
`null` removes one, so the bundle's default holds), creating it over the live
configuration and the newest revision when there is none (201; 200 when it merged into a
pending one), and appends the note; it answers the draft as `GET` does. Any key of the
document may be patched (an operator's draft, not a candidate). The keys are checked against
the release the draft runs with as a put is (§5.3): a key naming nothing is the review's
warning `unused`; a key of the wrong kind or a pointer that does not resolve, when the
patch brings it, is `req.invalid.settings` with the key; `overlay` not an object is
`req.invalid.params`. `arbor settings set key=value …` stages through it, and an
experiment's conclusion merges a candidate's overlay through it (§3.4).
`GET …/draft/review` diffs it per kind (configuration by flat key, `key: from → to`, a list one change, redacted;
the release with its declaration diff; labels; ingresses, kind `ingress`), lists what
blocks (a stale base, a release that does not exist or that the node's modules refuse,
`ValidateSettings` and `CheckRevision`'s blocking against the chosen release, `latest`
moved by hand, a label naming a revision that does not exist; for the ingresses, each
under `ingresses.<name>.` (`usecase/draft_checks.go`): a malformed one
(`catalog.Ingress.Details`), deleting or retargeting `latest`, a target naming a revision
that does not exist or a label the app will not have once the draft's moves apply (labels
resolved after the draft's moves and the revision this publish mints included), a
system ingress moved off the label `latest` or off `http`, or given an outbound target,
and a label move that leaves an ingress following that label in that state; and an
armed schedule whose `ingress` does not exist or yields no revision with the schedule's
root) and what warns (`CheckRevision`'s warnings, which the revision records; an
ingress's outbound target the node would refuse or cannot deliver, a private or
loopback webhook or a kind not built, `catalog.IngressWarnings`). `POST …/draft/publish` reviews, refuses a stale base or any block
(`req.invalid.draft`), then calls `Publishing.PublishDraft`: in one transaction (SQLite;
Postgres under the app's publish lock, then its settings lock; memory under its lock),
on the draft version it reviewed (else `conflict.draft_stale`) and the settings version
it read (else `conflict.settings_moved`, retried), it writes the configuration as a new
settings version when it differs from the live record, mints a revision on the chosen
release when the configuration or the release differs from the newest revision's
(reusing the newest otherwise, so a draft of label moves mints nothing), moves `latest`
to a minted revision and the draft's labels (-1 deletes one), writes the draft's
ingresses after the label moves (each that changes logged; an ingress the draft does not
name is kept), and deletes the draft. A minted revision records the publish's `note`
(`{note}` on the publish; empty, the draft's own), returned as `note` on the revision
wire and the revision view; a reused revision keeps its own. Drafts are the operator's
(stage, discard and publish need `settings:write`; read and review `admin:read`); the
CLI is `arbor draft get|review|publish|discard --env <env> [--app <app>]`, in the project
group (`arbor settings set` stages into the draft; neither publishes by a flag).
In the console, the draft bar sits under the app page's header on every tab while a
draft exists (its pending count, Review and publish, Discard); the review is a page at
`/apps/{app}/draft` (the changes by kind, blocks and warnings, the code release picker
and note, both staged into the draft, and Publish, which lands on the new revision's
view). A stale base on publish moves the draft onto the published one, the fields that
moved taking the published values, and shows them before the operator publishes again.

The declaration diff (`GET …/releases/{v}/diff?from=`) lists per kind (vars,
inputs, labels, roles, imports, prompts, models, roots, peers, partition, kinds, client
tools and events, http, replies) what a release adds,
removes or changes and whether settings must satisfy it.
The revision view is one read (`GET …/revisions/{r}`, `usecase.GetRevision`, `arbor
revision get`): the revision with its redacted settings snapshot, requirements and note, its
release (note, digest, a manifest summary: the exposed roots, roles, roots, agents with kind, model and
instructions reference, `uses`, `imports`, `prompts`, `models`), the prompts as the
revision pins them (each declared id with its source, ref, the settings override and the
store version it resolves to today, `null` when the source cannot resolve it), the
labels on it, the counts of sessions that pinned it by status (counted from
`Sessions.Find` rows of the app: the filter has no revision term yet) and `previous`,
the next lower revision number or `null`. The console shows it at `/apps/{app}/r/{n}`
(the app as of that revision: code release and its diff to the previous revision's,
configuration and its diff, pinned prompts, module tabs from that release's `uses`,
who each exposed root admits, its sessions), with previous and next.

**Capability sheet.** One read per app and code release (`GET
/v1/admin/apps/{app}/sheet?release=<version>&draft=1`, `usecase.CapabilitySheet`; `GET
…/sheet.md` serves its Markdown as `text/markdown`; `arbor release sheet [<version>]
[--draft] [--json]`; operators; `docs/2026-10-07-design-drafter.md` §2) says what an app can do,
generated from the release and the configuration, nothing typed in: `{app, release,
revision, sections: [{key, title, text, rows: [{label, text, ok, cells}]}], markdown}`.
The release defaults to the one the newest revision runs (else the draft's when `draft=1`
names one, else the newest release). The configuration read is the draft's with
`draft=1` and a draft, else the newest revision's snapshot (`revision` is its number),
else the live record, else the defaults; `revision` is `null` for all but the second. The
sections: **about** (the `README.md` at the sources' root, else in `doc_files`, and the
release with its note); **actors** (each root in order, then the templates: kind, place
(exposed root, internal root, template and who spawns it), model role, the instructions' first line
or the prompt they read, participants, instance, the modules it reaches, spawns, wiretaps,
client events, docs, skills, registry selectors, and a `tool <name>` cell per tool its
model is offered with the description's first sentence and where it comes from: the
bundle's and client tools and the skills' read from the code as the build's linter reads
them, a module's from `module.Capability.Tools` for that agent; an actor has none);
**people** (each participant role with what admits it in the role map, `ok` when someone
can join it; each exposed root, the roles its gate takes posts from with who the role map
admits to them, and the signals its clients are shown); **a session** (inputs, labels, the partition); **prompts** (each
declared prompt: shipped, overridden, from the store or a service, with the store version
it resolves to today; `ok` when it resolves); **needs** (`catalog.RequirementsOf` against
the configuration: every var, every model role (`ok` unless its agents fall to the app's
or the node's model), capabilities absent or refused, prompts read from a store or a service or
overridden; `ok` when met); **configuration** (a row per field the configuration sets,
labelled by its JSON path, a sentence each, written from the field's
`catalog.SettingsSchema` description where no plainer one is written, and a last row:
everything else is the node's default). The configuration is redacted first and no
sentence prints a key or a header's value. The Markdown is a heading per section, a
bullet per row (a task-list box for a check) and its cells under it; the sheets of four
bundles are golden files (`usecase/testdata/sheets`, `ARBOR_WRITE_FIXTURES=1` rewrites
them).

A session pins a revision for life (`Session.Revision`, with its release in
`Session.Release`), decided once at creation by `CreateSession.resolveIngress`
(`docs/2026-10-23-design-ingress.md` §3.3), in the order of the address `POST
/v1/apps/{app}/ingress/{ingress}/sessions {root?, …}` (a body naming `ingress` or
`revision` there is `req.invalid.params`): **an ingress → a revision with the root.** The
ingress is read (`not_found.ingress`); a private one refuses a caller who is not
privileged (`auth.forbidden`, detail `ingress`; an operator or a service is). The root is
the one the body names, by its definition name, else the first root the session
declaration exposes. The revision is chosen from the target among the revisions that
have that root exposed (any root, exposed or not, for Arbor's own machinery and an
operator on a `--dev` node; `catalog.Ingress.Pick`): a label resolves to its revision
now, a fixed revision is itself, a split draws the caller's cohort (`CreateSession.Ramp`,
the node's injected randomness) over the eligible shares, their weights renormalized to
100, so a split between `r3` (exposing `desk` only) and `r4` (`desk` and `lobby`) sends
every session at `lobby` to `r4` and splits `desk` as declared (`docs/2026-10-23-design-ingress.md`
§3.4). None eligible is `conflict.ingress_root` (details `ingress`, `root`); a root the
revision has but does not expose is `auth.forbidden` (detail `root`, code `internal`); a
root it does not have is `not_found.root`. Then creation is as it was: the open rule
against the role map and the root's gate (§4.3), the grants, the partition source, the
forest from that revision's manifest, `EntryAgent` the root, the creator's post and tail
on it, the `http` module and the stream on each exposed root only. No header chooses a
revision. The session is stamped with the ingress under the reserved label
`arbor.ingress` (`domain.LabelIngress`, never accepted from a caller), and pins the
ingress's outbound target, when it has one, on its entry root. **The explicit open**
(`POST /v1/apps/{app}/sessions {revision, root?, …}`, an operator's or a service's: a
test harness, a fork, a what-if, a quality replay, `arbortest.OpenAt`) names the revision
and the root (default the first exposed), stamps no `arbor.ingress`, and refuses anyone
else (`auth.forbidden`, detail `revision`, naming the ingress path). A revision that does
not exist is `not_found.revision`, a label `not_found.label`. The
engine resolves a session's code by the pinned build's digest (`Session.Build`
through `domain.CodeSource`), keeping up to 64 loaded builds per node and the compiled
programs cached by digest; it never asks for a release. `Agent.StateRelease` records the release that last wrote an actor's
state, the placeholder for a future chain of migrations.

**Stats.** `usecase.AppStats` (`GET /v1/admin/apps/{app}/stats?by=revision|ingress|actor|model&window=1h|24h|7d|all`,
`GET /v1/admin/stats?by=app|model&window=`, `arbor stats`; operators) answers one
question, what a revision, an ingress, an app, an actor or a model has done
over a window. Revision, ingress and app are store-backed (`source: "store"`),
from three sources. The kernel's session rows give the counts: sessions opened in the
window, running now, ended (closed, archived and purged ones) and archived; a session's
ingress is its label `arbor.ingress`, "(none)" for a session no ingress opened (an
explicit open). The node's metric
windows give the turns, steps (`arbor.meter.steps`) and the errors (parks, turns that
ended `crash`, model calls that `failed`, tool calls `blocked` by a guardrail), grouped
by the `bundle.revision`, `session.ingress` and `bundle.app` facets a
turn's series carry; they are this node's account and reach back as far as
its ring does (24 h), so a longer window shows what the ring still holds. Spend is
the live rows' meters for sessions not yet ended and the spend record for every ended
one: `catalog.Spend` (`catalog_app_spend`: app, revision, ingress, day, sessions, model,
tool and total micros, a day's sessions those opened on it and its money what was spent
on it, with `catalog_app_spend_session` as the once-per-session marker, and
`catalog_app_spend_hour`, each session's money, tokens and calls by the UTC hour its
steps committed in, 2026-11-10: the spend pages count a session whose steps are gone,
archived or purged, from it, so they read the same before and after). The node records a
session's final meter when it ends, from the same deliveries as the modules'
lifecycle calls (the root's `spendRecorder` wraps the module host: the close, the
archive and the purge, and a sweep over the closed sessions it has not recorded; a
purge records before it deletes and is refused, retryably, while the record fails, since
no sweep finds a purged session), so a purge keeps what the session cost, a delivery made twice counts once, and a session
closed but not yet recorded is counted from its row until it is (`SpendRecorded`),
never twice. A window rounds a recorded session to its day. Per-session spend is the
total over the sessions opened. Every row carries its `share` of the result's
`total_micros`.

Actor and model are metric-backed (`source: "metrics"`): a session row's meter is the
session's and the spend record keeps no actor or model, so these rows are summed from
the instruments, the meter's `arbor.meter.<counter>` by `agent.definition_urn` (the row's
key is the definition's name: `narrator`; an actor grouping needs an app) and the model
gateway's `arbor.llm.cost_micros`, `calls` and `tokens` by `llm.provider` and `llm.model`
(`cf/llama-3.3`, a dated snapshot folded into its family). They are read the way the
views' fleet scope reads them, every fresh node's reflection (this node's store when
there is no fleet to read), so they are bounded by what a node reflects: a day at most,
and a wider window reads the day (`metric_window` says which), and a node gone stale
takes its account with it. A row carries the spend (an actor's model, tool and total
from the meter's `cost_micros`; a model's from the gateway's cost), `calls` (model and
tool), `tokens` (in and out), steps, turns and errors where the series carry them, its
`share` of the total ("the narrator averages 40% of a session"), and its spend per
session over `sessions`, the sessions the app (or every app) opened in the window the
metrics cover, which is the store's count. The rows rank by spend. A replay's series
(`session.kind=replay`) count in no row, metric-backed or store-backed (§2.12 "Replays").

**The package and the registry.** Every release carries an npm package
(`docs/2026-10-10-design-application.md` §8): at release (`Release` and `Publish`, dev prereleases
included) `usecase.Build` generates it from the release's manifest through a `Packager`
the root wires with `script/tsgen` (`tsgen.Package`: `package.json` with the
`@arbor/client` peer and `arbor: {app, contract}`, `index.d.ts` with the contract as types
(`Roles`, `Roots`, `Inputs`, `Kinds`, `ClientTools`, `ClientEvents`) and a typed binding
over `@arbor/client`, `index.js`, `contract.json`, a README), packs it deterministically
(`tsgen.Tarball`: sorted ustar entries under `package/`, mode 0644, zero mtimes, a gzip
with no name), writes the tarball into the node's `ArtifactStore` under the catalog's
home `catalog~<app>~packages` and records `catalog.Release.Package` (name, ref, sri
integrity, size); a reused release writes nothing. The name is `@arbor/<app>`, or the
scope `arbor.yaml` names (`scope:`, `BuildCmd.Scope`); an app whose name is no npm name,
or that would be `@arbor/client`, gets none. The node serves them read-only at `/npm/`
(`httpapi/registry.go`, `usecase.Registry`): `GET /npm/-/ping`, the packument at
`/npm/@scope%2Fname` and `/npm/@scope/name` (every released version whose package the
name names, `dist-tags` from the labels: a label's tag is its revision's release version),
and the tarball at `/npm/@scope/name/-/name-<version>.tgz`, for a caller holding
`packages:read`, which every audience holds by default except `anonymous` (npm sends the
`.npmrc`'s `_authToken` as a bearer). `@arbor/client` is served from the same registry:
`client.go` embeds its built `dist` (`make client`), the node packs it once at boot, and a
binary built without it answers `unavailable.client_not_built`.

The console reads releases through projections beside these collections, under
`/v1/admin/apps/{app}/view/…` (`usecase/catalog_views.go`, `docs/console-handoff.md`
"Catalog views for the console"): `view/releases` gives each release the revisions that
pin it, `unpublished` when none does; `view/release-tree` gives a release's sources as a
tree by directory; `view/release-diff` gives the files a release changed against the one
before it by version, each as a unified diff, beside the declaration diff.

`view/ledger` reads a session's ledger whole (its activities are assembled over every row) unless the
read is cold and the session is long: when the books keep nothing of the session and its ledger is
longer than `usecase.DefaultLedgerColdCap` (10,000 rows: a cold read of 100,002 rows took 2.7 s on
memory, 3.8 s on Postgres, 18 s on SQLite, of 10,002 rows 70 to 218 ms; `SessionViews.LedgerCap`),
the read loads the newest rows only, from the first write's start after the cut, and says so in
`window` (`from_pos`, `from_step`, `relative`, `rows`); a session within the cap and a warm book are served as before and carry no `window`. The forward read (`after`)
of a cold session past the cap is read from the window too (at most the cap's rows, never the whole ledger),
numbered by the session's own steps and carrying the `window`; an `after` older than the window is served from
the window's start (the rows between are not in the view: `window.from_pos` past `after` says the gap). Past the cap: session steps
are the session's own (the meter's `steps` less the window's steps; `relative: true` and counted
from 1 when the session is a fork, whose ledger holds steps its meter did not count, or the meter
holds fewer steps than the window; an import's meter is the sum of the step rows it carries, each one step: domain's
TestPlanImportMeterCountsTheStepsItCarries, so it counts as the ledger does), so a step's number does not change as the head grows; `before_step` at or before
`from_step` answers an empty page, `around_step` before it (or past the head) `not_found.step` naming the
session's own step number; the lanes, the
turns and the activity links are the window's (a lane's spawning step, a step's activity and a
served call's asker before the window are absent); the rows' earliest consumed messages' speakers,
senders and a call's tool, which lie before the window, are absent. The console handoff is
`docs/console-handoff/2026-12-23-ledger-view-cap.md`.

### 5.2 The manifest and the pinned definition

The build evaluates the bundle once for its data (`domain.Manifest`) and once for its
code. The manifest: `app`, `roots`, `session` (the session declaration: `roles`, each
`{max, principal?, join?, may?}`; `partition` `{by, mode?, from?}`; `exposed`, each
`{root, events?}`, at least one, in declared order, §2.1, §4.3), `agents` (each an `AgentDef`: `kind`
(`agent` or `actor`), `instructions` (a literal, `var:NAME` or
`prompt:<source>:<id>[@ref]`), `model` (a role), `defaults`, `modules` (the host
modules: `wake`, `wiretap`, `heard`, `lifetime`, `subagents`, `report`, `context`,
`docs`, `tools`, `supervisor`, `clientEvents`, `labels`), `initial_state`, `participants`
(its gate), `instance`, `skills`, `max_skills`, `tool_params`: the agent's own tools by name with their
parameters' names, which `tool.{name}.params.{p}` is checked against), `labels`, `vars`, `inputs`, `models`, `imports`
(written by the build from the code's `arbor:*` imports), `prompts` and
`prompt_files` (the build embeds `prompts/<id>.md`),
`skills`, `doc_files` (the build embeds `docs/**`), `uses`, `peers` (edges between singleton
roots, `{from, to}`), `http` (outbound endpoints), `schedules` (by name: a `text` or a `kind` and `payload`, a `root`, a fixed `partition`; never a spec, §2.1 "Schedules"). An actor carries no
instructions, model, defaults, skills, or `tools`, `context`, `docs` or `supervisor`
module. `ParseManifest` refuses the rest with one `req.invalid.params` detail per
field. The v1 fields `grants` and `params_schema` are gone (defect pass P10, 2026-11-07):
a manifest carrying them reads as one without, as any key the manifest does not know;
a session takes its role map and grants from settings only, and an
app with no settings runs on `catalog.DefaultSettings` (employees in every declared role,
no vars).

The **pinned definition** (`domain.Definition`, embedded in `domain.Session` and
stored on the session row) is the kernel's only view of an app. `CreateSession`
produces it from the catalog once and the session carries it for life; a fork keeps
it and adds its mark to the params.

| Field | What |
|---|---|
| `App`, `Release`, `Revision`, `Partition` | the app, its release (a semver version), the revision (`rN`), the partition; the kernel stamps the app, revision and partition on every row |
| `PartitionMode` | the partition's mode as the release declares it (`many`, `one`, `once`; "" with no partition): the store applies it when it creates the session (§2.1), reading nothing else |
| `Build` | the build's digest: the reference to the code (`domain.CodeSource`) |
| `Manifest` | the tree as the release declares it; `domain.ManifestOf` parses it (`not_found.definition` when a session carries none) |
| `Params` | `domain.SessionParams`, below |

The grants and caps a session holds are the session row's own (`Grants`, `Caps`,
`Agent.Caps`): resolved from the definition at creation and changed by the kernel's
operations after.

What a session pins as its params (`domain.SessionParams`), each from its source. The
source is one document: the revision's configuration with the session's overlay, if it has
one, put over it (`Overlay.Effective`, §2.12), every pointer in it resolved at creation
(`docs/2026-10-23-design-overlay.md` §3.7); a value given as an overlay and the same value given as the
revision's configuration pin identically, and the engine reads only the pin.

| Key | From |
|---|---|
| `vars` | `var.{name}`, else the declaration's default |
| `inputs` | the caller's params, validated against the declarations |
| `models` | the resolved model policy per agent name, roots and reachable templates (`actor.{name}.model.*` over the roles and the app-wide model; agents only) |
| `lifetimes` | the keys of `actor.{name}.lifetime` over `app.lifetime`'s, key by key, stamped over the bundle's lifetime module; the app-wide idle for roots only |
| `imports` | the host modules the bundle imports (the import is the grant) |
| `http` | each endpoint the bundle declares, merged with its settings (references kept) |
| `guardrails` | `actor.{name}.guardrails` over `app.guardrails`, key by key (`rules` one key) |
| `tools` | registry tools' schema hashes, when a policy pins signatures |
| `budget` | `app.budget`, the pool from the creation request or the settings |
| `supervisor` | the mode, when a root carries the supervisor module |
| `loop` | `interim_text` |
| `prompts` | every declared prompt, keyed by its declaration (`<source>:<id>`), as `PinnedPrompt{text, from, version}`: the text itself; `from`, the value as written that chose it (`file:prompts/<id>.md` for the shipped file, `store:<id>@<ref>` for a store pointer, `text` for an inline `{text}`); `version`, the store version it resolved to (0 for a file or a text). A session never reads a prompt again; a quality run's replay pins its run's resolution of a pointer instead of resolving it (`CreateSessionCmd.Resolutions`, `docs/2026-10-21-design-eval.md` §10) |
| `tool_defs` | `tool.{name}.*` by declared name (`ToolTuning{name, description, params}`): what the model is shown of one of the bundle's own tools, its model-facing `name` mapped back to the declared tool at the model's boundary |
| `actor_tools` | `actor.{name}.tools` by definition name: a tool set `false` is neither offered to the agent nor callable by it |
| `roles` | the role map: who holds each participant role (`AppSettings.RoleAdmits`), for self-join and the exposure |
| `anonymous` | whether the role map admits the `anonymous` audience to a role an exposed root admits (§4.1) |
| `uses`, `may` | the accepted module declarations and the roles' grants |
| `artifacts` | the settings' per-kind artifact limits |
| `exposure`, `root_caps` | for a bundle with instanced roots: each exposed instanced root's `http` module (an internal one has none) and the caps a root takes, so a later instance is made as the first roots were |
| `agent_caps` | `actor.{name}.caps` by definition name: a root's after `app.caps`, a child's at its spawn |
| `overlay`, `until` | what a fresh session was opened with, the record (§2.12); what runs is the pins above |
| `fork` | a fork's mark |

### 5.3 Settings, vars, model roles, prompts, capabilities

**Settings** (`domain.AppSettings`) are the per-environment layer a non-developer
changes without a release: one JSON document, the **configuration**, whose leaves are
addressed by **flat keys** (since 2026-10-25, `docs/2026-10-23-design-overlay.md` §3.1). A key is the
dotted path from the document's root to a leaf, a container's entry name a segment of its
own (`domain.Flatten`/`Unflatten`, `JoinKey`/`SplitKey`; a segment holding a dot or a
backslash escapes it with a backslash, which no declared name needs); a list (`app.caps`,
`role.<r>`) is one leaf, and so is a prompt's value whatever its form.
The console, the CLI, a draft's patch, an overlay, the schema and the review all speak the
same keys. The containers are singular and keyed by name:

| Prefix | Keys | Of |
|---|---|---|
| `app.` | `lifetime.*`, `budget.*`, `caps`, `steps.{cap,grace}`, `guardrails.*`, `supervisor.*`, `loop.*`, `tools.mock`, `retention.{archive_after,purge_after}` (read live, §2.13), `artifacts.{kind}.*`, `model.*` (the app-wide model) | admission and limits for the whole app |
| `role.{role}` | a list of admits, each `{audience?, attrs?}` or a bare audience | the role map, required: who holds each participant role, which with each root's gate decides who may open a session at which exposed root (§4.3) |
| `model.{role}.` | a model config | the bundle's model roles mapped to concrete configs |
| `actor.{name}.` | `model.*`, `lifetime.*`, `guardrails.*`, `caps`, `tools.{tool}` (`true`/`false`) | one actor by its declared name; `model` and `tools` are an agent's only |
| `prompt.{id}` | a pointer (`"store:<id>@<ref>"`, `"file:prompts/<id>.md"`) or inline `{"text": …}` | one declared prompt, wherever it is used (an agent's instructions, `loadPrompt`, a skill) |
| `tool.{name}.` | `name` (what the model is shown and calls), `description`, `params.{p}.description` | one of the bundle's own tools by its declared name, for every agent that loads it; never a platform tool |
| `var.{name}` | a string | a declared var |
| `schedule.{name}.` | `spec`, `partition`, `overlap`, `paused`, `ingress` | a declared schedule (environment-only, read live; `ingress` the one a firing goes through, default `latest`, checked at publish; §2.1 "Schedules") |
| `capability.{module}` | `false` or `{hosts}` | the environment's refusal of a host or resource module, or its narrowing to the listed hosts of a component with a URL (`arbor:http`'s endpoints, `arbor:coding`'s repositories) |
| `http.{endpoint}.` | `url`, `credential` and `headers` (references only), `timeout` | an endpoint the bundle declares |
| `coding.` | `repo.{alias}.*`, `workspace.local`, `sandbox`, `check.{language}`, … | the coding module's section (environment-only, read live; `actor.{name}.coding.check.*` an agent's own) |
| `actor.{name}.{section}.` | the section's keys it tags `actor` | one actor's override of a component's key |

A configuration in these keys, as a revision carries it:

```json
{"app":    {"budget": {"session_micros": 500000}, "retention": {"archive_after": "168h"}},
 "role":   {"customer": ["customer"], "staff": [{"audience": "employee"}]},
 "actor":  {"support": {"model": {"model": "cheap-1", "temperature": 0.2}, "tools": {"lookup": true}}},
 "prompt": {"support": "store:support@stable", "style": {"text": "Be brief."}},
 "tool":   {"transfer_to_human": {"description": "Hand the conversation to a person."}},
 "var":    {"TONE": "warm"}}
```

Prompts and tools are keyed by their declared ids, not under the actor, because a
declaration may be shared (two agents may use `prompt.style`, a hook may
`loadPrompt('style')`); an actor's view is a filter of the keys. **The checks**
(`domain.ValidateSettings`, `catalog.CheckRevision`), against the release a key will run
with, at a settings put, at the draft's review and its patch, and at the publish: a key
that names nothing in the release (`prompt.greeting` with no such declaration,
`actor.supervisor.*` with no such actor) is the warning `unused`, since a draft may precede the
release that adds it; a key of the wrong kind (`actor.<n>.model` or `.tools` on an actor
that is not an agent, `not_an_agent`; `tool.<n>.*` on a platform tool or a tool the bundle
lacks; `tool.<n>.params.<p>` where `p` is not a parameter; two tools shown by one `name`,
`duplicate_name`) is a block, `req.invalid.settings` with the key as the detail's field; a
prompt pointer that does not resolve is a block. An overlay is checked the same way and
refused, never warned (§2.12). Which revision a session runs is no setting: it is the
ingress's (§5.1), beside the revisions.

**Three documents** (`docs/2026-10-10-design-application.md` §5). The catalog keeps an app's
settings as three documents, each a partial `AppSettings` in JSON with its own version
(`catalog.SettingsDoc`, the `catalog_settings` table keyed by app and kind): the
**defaults** a deploy carries from the project's `arbor.yaml` (`defaults:`; written by the
build use case on release or publish, `BuildCmd.Defaults`, before the revision), the
**environment** values the node holds (`--settings` at boot, `PUT
/v1/admin/apps/{app}/settings/environment`), and the operator's **overrides** (`PUT
…/settings/overrides`; a published draft writes the overrides as the RFC 7386 patch of its
whole proposed configuration over the two below, `catalog.SettingsPatch`). The effective
settings are the three merged in that order (RFC 7386: an object merges key by key, `null`
removes a key, anything else replaces), with `Version` the sum of the documents' versions
(it grows with every put of any of them); `GET …/settings` reads them, `GET
…/settings/{kind}` one document. A put names its kind (`usecase.PutAppSettingsCmd`), bumps
that document's version (`conflict.stale_version` on a stale one), checks the document as
written (a shape on its own, `domain.ValidateSettingsDocShape`) and the effective
settings it makes against the release `latest` runs, and returns requirement warnings; a
secret may be written by reference (`${NAME}`, `secret:<ref>`) and a literal is shown back
as `[redacted]` and kept, from the same kind's stored document, when round-tripped. A
`secret:<name>` reference resolves through the secret plane's chain (5.6) in the call's
context, then the node's environment when the operator lists the variable (`--env-refs`;
`${NAME}` the same, docs/configuration-model.md §7); a write naming a variable the node does
not list, or reserves, is `req.invalid` (detail code `env_ref`).
A key set through the draft becomes an override once published, and `arbor pull`
carries the overrides into `arbor.yaml`, environment-only fields excepted; the environment
document is written only by the node's `--settings`, `arbor settings replace --kind
environment` and the schedules' pause and resume (`docs/2026-10-10-design-application.md` §5). A
`--settings` file (at boot, or `arbor run --settings` over a data directory) is put only
when it says something the stored environment document does not, and the revision
published after it reuses `latest`'s when that already runs them: a restart over
unchanged settings bumps no version and mints no revision.
**The tag, the policy, the resolver** (`docs/configuration-model.md` §5, built 2026-11-10,
C1). Every field of `AppSettings` and of every struct under it carries an `arbor` struct
tag: comma-separated facts, `scope=<levels>` with levels joined by `|` from `env` (the
environment document only), `app` (the defaults and the overrides too), `actor` (an
`actor.<name>.<path>` override) and `session` (a value given at a session's open or by a
session verb, pinned for that session alone), absent meaning the field above's (`app` at
the top); `live` (a session does not pin it); `secret` (a credential: redacted on read, a
reference only in a document); `required`; `host` (a URL whose host a capability's
`{hosts}` narrows, C2); `doc=<text>`. A sub-struct's facts hold for
everything under it unless a field says otherwise; a field with no tag fails a test, as
does every grammar mistake (an unknown level, an empty scope). The walk of the tags is a
value, `*domain.SettingsWalk`: `domain.KernelSettings()` the kernel's (once, behind a
`sync.Once`), `catalog.ComposeSettings(sections...)` the kernel's with the node's modules'
sections composed in (below), what the node builds once (`App.Settings`) and hands every
writer and reader; `walk.KeyPolicy(key)` answers
`Policy{Scopes, Live, Secret}` for any flat key, `actor.<name>.<path>`, `*` and `<list>[]`
segments included; `walk.Resolve(cfg, actor, session, key)` is the precedence of the
configuration model's §1 as code: the session's value when the key allows `session` and
one was given, else the actor's override (`domain.ActorKey`: `actor.<name>.<path>`, the
key without its `app.`, or `actor.<name>.<key>` for a component's) when it allows
`actor`, else the effective document's, else nothing, with the level it came from.
Today's facts: `scope=env` on a model's whole configuration (`model.<role>`, `app.model`
and `actor.<name>.model`, both `env|actor`), an endpoint's `url`, `credential` and
`headers`, `app.tools` (the mock policy), `schedule.*`, `capability.*` and `coding.*`;
`live` on `schedule.*`, `app.retention.*` and `coding.*` (a test holds the live families
to the tag); `secret` on a model's `api_key` and `headers`, an endpoint's `credential` and
`headers`, a repository's `auth`; `actor` on `app.lifetime`, `app.guardrails`,
`app.caps`, `app.model` and the actor section's members (`actor.<name>.tools` has no
app-wide key), and `coding.check`; `session` on `app.caps`, the first session key;
`host` on `http.*.url` and `coding.repo.*.url`.

**A component's section** (C2, `docs/configuration-model.md` §6, §10). A resource module
declares its configuration through a sixth face, `Settings() *module.Settings`
(`domain.SettingsSection`: the section's name, its own tag, a pointer to its tagged struct,
each path's words): `coding` is the first, the coding module's `coding.*`
(`module/coding.Config`, its tag `scope=env,live`). The registry collects the faces and the
root composes them (`catalog.ComposeSettings`, which refuses an untagged field or an
undescribed path, so a node with one does not build); the section composes into the one
tree, its JSON Schema and the reference beside the kernel's sections, and `KeyPolicy`, the
documents' checks, the draft, the overlay and the session level answer for its keys as for
the kernel's. An app's configuration holds a section as JSON by name
(`AppSettings.Sections`, a member beside the kernel's in the document's JSON form), the
walk checks what a document carries of it (`SettingsWalk.SectionDetails`: a section no
module declares, `unknown_section`; a member its struct has not; a key an actor may not
override, `scope`; a credential written as a literal, `format.secret_ref`; the struct's
own check, `domain.SettingsChecker`), and the module decodes its own resolved for an actor
(`module.SettingsOf`, each key as `Resolve` resolves one). **Per-actor overrides** are one
rule: a key a section tags `actor` has its `actor.<name>.<section>.<path>` counterpart (its
scopes less `session`), admitted wherever the kernel's are (`coding.check.<language>`: a
workspace keeps the checks of the agent that spawned it). The HTTP endpoints and the
schedules stay kernel sections (the node's own use cases join them to the bundle's
declarations), and `app.artifacts` stays the app object's key (the session pins it).

**Every writer asks the function.** A defaults document that sets a key whose scopes
leave out `app` is refused (`catalog.CheckDefaultsDoc`: `req.invalid.params`, code
`environment_only`, on the field whose scopes leave app out, a top-level map's entry
for `model.<role>`, `schedule.<name>`, `capability.<module>`; under `defaults.` from a
deploy); the environment document and the overrides refuse a key whose scopes allow
neither `env` nor `app` (`catalog.CheckSettingsDocScopes`, code `scope`; the overrides
carry environment keys, as the draft's publish writes them), and so does the draft's
patch; `arbor pull` never pulls a key the defaults may not carry; the overlay's admission
reads the actor level from the tags; the redaction hides what the tags mark `secret`
(`catalog.RedactSettingsDoc` from the schema, `domain.RedactSettings` held to the tags by a
test); the draft's review names each configuration change's `scopes` and `live`. **The
session level**: `sessions.open`'s `settings` (a flat-key object; `arbor session open
--set key=value`) takes a key whose scopes include `session`, refusing any other
(`req.invalid.params`, field `settings.<key>`, code `scope`, the key's scopes as the
value; `unknown_key` for a key the configuration lacks); the values are pinned on the
session (`SessionParams.Settings`) and read through `Resolve`. `app.caps` given there
replaces the app's caps for that session (a session cap on its row, an actor or subtree
cap on its roots), and `PUT /v1/apps/{app}/sessions/{id}/caps` is that key's live write on the
session's row.

**The schema** the console renders is `catalog.SettingsSchema`, generated: the paths,
types, scopes, live, secret and required from the walk of the tags, the descriptions,
examples, enums and defaults from a side table keyed by the same paths
(`catalog/settings_schema_text.go`; a path there with no field, or a field with no
description, fails a test). Every field's `path` is its flat key (`actor.*.model.model`,
`prompt.*`, `tool.*.params.*.description`, `app.budget.session_micros`; `*` a container's
entry name), so the schema is the key list with each key's type, enum, default, scopes,
live and secret; `SchemaField.Home` (`environment` where the scopes leave out `app`) stays
as a view of the scopes (C2 kept it: the console reads it). A component's section takes its
words from its face's `Docs`.
The same tree is the source of two generated documents: `catalog.SettingsJSONSchema` (a
JSON Schema, draft 2020-12, `$id` `https://loa.run/arbor/settings.schema.json`, served at
`GET /v1/admin/apps/{app}/settings/schema.json`; descriptions, examples, defaults and enums
from the tree, closed objects closed, a model config, lifetime and guardrails defined once
under `$defs`, `"x-arbor-secret": true` on exactly what redaction hides,
`"x-arbor-scope": [...]` and `"x-arbor-live": true` where they change from the field above,
`"x-arbor-home": "environment"` beside them) and the configuration reference
(`usecase.ConfigurationReference`, `GET /v1/admin/reference/configuration`: every field
with path, type, description, example, default, secret flag, scopes, live and home, in the
groups the Configuration page uses). Both are pinned by golden files. A
session takes its settings from its revision's snapshot, never the live row.

**Vars** are declared with a type and an optional default (`vars: {NAME: {type,
default, description}}`); a var is required exactly when it has no default.
Instructions read them as `var:NAME`, hooks as `ctx.session.vars`. **Inputs** are the
caller's params; **labels** the session's declared keys.

**Model roles.** A bundle names roles (`models: {role: {description, default}}`,
`default` another role to fall back to, no cycles) and never an endpoint; an agent's
`model` is a role. A model config is layered, lowest first: the node's flags
(`--model`, `--model-api`, `--model-base-url`, `--model-api-key`, `--model-header`,
`--model-idle-timeout`), the configuration's `app.model`, its `model.<role>` (the first
role down the agent's role chain that it maps), the bundle's per-agent
`defaults`, the configuration's `actor.<name>.model`; `options` (per API, then field by field) and `headers` merge key by
key, credentials ride up only while the origin stays. An unmapped role is a warning
only when nothing down its chain is mapped.

**Providers.** A settings model config (`app.model`, `model.<role>`,
`actor.<name>.model`, a fallback) may name a fleet provider record (§3.2) with
`provider`; its `model` is then an id the provider serves, and `api`, `base_url`,
`api_key` and `headers` are overrides on the provider's (rarely used). Without
`provider` they are the whole configuration (the local-model case). A
bundle's `defaults` may not name one. Resolution happens where the session's
definition is pinned (`planFromSettings`, `catalog.ResolveProviders`): each config that
names a provider becomes the provider's endpoint with the config's fields on top (and
the model's default `reasoning` when the config sets none), then the layering above
runs; the pinned config carries the provider's name (`model.provider` in telemetry,
§7). A provider that does not exist blocks a strict publish and the draft's review
(`req.invalid.settings`, `<field>.provider not_found`), is recorded on a non-strict
one, and refuses session creation the same way; a model the provider's list lacks is a
warning (`<field>.model not_listed`), never a block. A provider deleted later does not
touch a revision or a running session (the session pinned the resolved config). The
settings' JSON Schema gives `provider` an `enum` of the fleet's provider names (the
schema route reads them); the capability sheet says "the fast role runs qwen3.8-27b on
cf".

**Prompts.** The bundle declares a prompt and ships its default; the configuration gives
its value by declared id. `fromPrompt('style')` ships `prompts/style.md` as
`prompt:file:style`; a store reference in a bundle is a lint error
(`prompts/ref-in-bundle`: declare the prompt with `fromPrompt(id)` and give its value in
the configuration). `prompt.<id>` takes one of three forms: a store pointer
(`"store:<id>@<ref>"`, a version `vN` or a tag), a file pointer (`"file:prompts/<id>.md"`,
the bundle's own file, what the declaration gives by default), or inline text
(`{"text": "…"}`, a candidate's usual form, allowed in a revision too). The store
(`catalog_prompt`, `catalog_prompt_tag` tables; `PUT /v1/admin/apps/{app}/prompts/{id}`,
tags, `latest` maintained by the store, versions `vN`, at most 64 KiB) is reached only
through a store pointer; a pointer that does not resolve blocks the revision and fails
session creation (`not_found.prompt`). A pointer is resolved when a session is created,
never when a revision is published: a revision pointing at a movable tag is not reproduced
by its number alone (two sessions of `r12` a day apart run different text if `stable`
moved between them; owner, 2026-10-23, `docs/2026-10-23-design-overlay.md` §3.3), and the session's
pin is the record. A quality run is the exception: it resolves its arms' pointers once,
at its start (`docs/2026-10-21-design-eval.md` §10). Every declaration is pinned at creation
(`PinnedPrompt{text, from, version}`, §5.2) and never read again: the loop resolves
instructions from the pin, `loadPrompt(id)` in a hook reads by declared id, a skill's
prompt the same way.

**Capabilities are code.** The `arbor:*` host modules the bundle's code requires
(`Manifest.Imports`, recorded by the build; the build's lint refuses one the node does
not register) and the resource modules it uses (`Manifest.Uses`) are its declaration,
and the declaration is the grant: a session pins every module its bundle imports
(`SessionParams.Imports`) and the sandbox resolves only those. An environment may
refuse one with the environment-only `capability.<module>` setting, keyed by the module's import
specifier (`arbor:http`, `arbor:memory`: one name per module, host or resource), the one
enablement of every component: `false`
refuses it, `{"hosts": [...]}` allows a component with a URL to narrow (a field tagged
`host`) only to the URLs whose host is listed: `arbor:http`'s endpoints by their effective
URL (checked statically against the pinned URLs), `arbor:coding`'s repositories by
`coding.repo.<alias>.url`; a URL that is a reference, or has no host to read (a path on the
node), cannot be checked and is refused; `{hosts}` on a component with no such field is
refused where the document is written (`hosts_unsupported`). The requirements check lists each module
(`catalog.CapabilityRequirement{name, kind: host|resource, status: ok|absent|refused,
detail}`, against the node's capabilities, the host modules and resource modules it
has): absent or refused blocks a revision publish (`capabilities.<module>`) and refuses
session creation, `unavailable.capability` for absent and `auth.forbidden.capability`
for refused, details naming the module. `arbor:http` is the node's third: recorded outbound
HTTP to the endpoints a bundle declares (`bundle({ http })`, `Manifest.HTTP`), whose
settings (`http.<name>.{url, credential, headers, timeout}`) a session pins
(`SessionParams.HTTP`); each call is a step entry of role `host` or, in a tool handler,
an `http.exchange` event (docs/scripting.md "Outbound HTTP", docs/2026-10-10-design-http.md).
`arbor:node` is the fourth: Arbor's own API from actor code (stats, sessions and ledgers,
settings, prompts, revisions, labels, drafts, apps, nodes), the use cases called in
process and each answer the route's own body. It is the one module whose import is not
its grant: the environment states `capability["arbor:node"] = {"scopes": [...],
"apps": ["self" | "*" | <app>, ...]}` or the module is refused; the session pins it
(`SessionParams.Node`) and the module acts as `app:<app>` of the `service` audience with
those scopes only, on those apps, never changing the importing app's structure or any
app's capabilities. Its calls are recorded host calls as `arbor:http`'s are, replayed on
resume (docs/scripting.md "The node's API", docs/2026-10-11-design-node.md).

Three readings of the configuration serve the console and `arbor settings`
(`usecase/catalog_views.go`; nothing stored). The configuration tree
(`view/configuration`, `arbor settings tree`) is the settings schema instantiated over a
revision's pinned settings, each flat key with its default (the bundle's, else the
schema's), its override, its effective value and its home, beside the keys changed since
the revision before; the draft's tree marks what the draft would change. Drift
(`view/drift`, `arbor settings drift`) is every key the live configuration differs on from
what the `latest` revision pinned, since a put of the environment document or of the
overrides mints no revision. The capabilities reading (`view/capabilities`, `arbor release
capabilities`) puts each module a release imports or uses beside the environment's
`capability.*`: declared or not, granted, refused or unset, and how a revision of it would
stand.

### 5.4 The build pipeline

Arbor compiles; it never accepts prebuilt code. The node receives `{entry, files}` of
TypeScript (plus `README.md`, `prompts/*.md`, `docs/**`), from the editor (`POST
/v1/admin/build`), `arbor deploy` and `arbor dev watch`, boot `--app <dir>` and embedded app
sources (`AppSource{Name, FS, Entry, Settings}`), or `arbor run`. The pipeline: `tsc
--noEmit` when found, esbuild to one IIFE (`__arbor_app`, ES2020, `for await` lowered
for the sandbox, an external source map, `arbor:*` external), the source-stage lint,
the manifest extracted by evaluating the bundle, imports and prompt and doc files
written in, the declared-stage lint, `ParseManifest`, the manifest-stage lint, the
digest. `@arbor/sdk` resolves to `--sdk`, else the checkout's `sdk/src`, else the copy
embedded in the binary, so a node outside a checkout still builds. A build is a
function of its sources: the bundle and the map name an SDK module `@arbor/sdk/<path>`
whatever directory the app or the SDK sits in, so the same sources give the same
digest on every machine (`TestBuildIsAFunctionOfItsSources`). A thrown error in a
hook reads in TypeScript positions through the map. `arbor build` is a local
check and never publishes.

The linter's rules (name, severity, stage): `imports/unknown-host-module` E source;
`imports/bare-package` W source; `hooks/state-in-parallel` W source;
`actors/call-in-parallel` W source; `vars/undeclared` E manifest; `connections/undeclared` E manifest; `vars/default-type`
E declared; `vars/unread` W manifest; `inputs/undeclared` E manifest;
`tools/duplicate-name` E manifest; `tools/wire-name-collision` W manifest;
`tools/missing-description` W manifest; `wake/observer-with-instructions` W manifest;
`lifetime/in-bundle` W manifest; `labels/looks-sensitive` W manifest;
`log/looks-sensitive` W source; `models/endpoint-in-bundle` W declared;
`prompts/missing-file` E manifest; `prompts/ref-in-bundle` E manifest;
`prompts/undeclared-ref` W manifest; `prompts/file-unused` W manifest;
`prompts/load-undeclared` E manifest; `participants/undeclared-role` E declared;
`relay/undeclared-role` E declared; `participants/no-principal` E manifest; `participants/role-unused` W manifest;
`session/none-exposed` E declared; `session/not-a-root` E declared; `session/duplicate` E
declared; `schedules/no-root` E declared; `schedules/unknown-root` E declared; `instance/not-a-root` E declared; `instance/unknown-label` E declared;
`partition/unknown-input` E declared; `partition/not-string` E declared;
`skills/unknown-tool` E manifest; `skills/missing-prompt` E manifest; `skills/unused`
W manifest; `skills/tool-in-base` W manifest; `docs/too-large` E declared;
`docs/no-files` W manifest; `artifacts/unknown-kind`, `artifacts/docs-undeclared`,
`artifacts/unknown-agent`, `artifacts/bad-schema` E declared;
`artifacts/partition-undeclared` E manifest; `artifacts/hybrid-is-lexical` W manifest;
`clienttool/unknown-arg` E manifest; `modules/undeclared` E manifest;
`modules/unknown-action` W manifest; `memory/partition-undeclared` E manifest;
`memory/undeclared` E manifest; and, node-side, `prompts/store-missing` W.

### 5.5 The directory

The directory (`directory/`) is the edge's plane: who may sign in. It holds managed
identities (`directory.ManagedIdentity{Subject, Name, Audience, Attributes, CreatedBy,
CreatedAt, RevokedAt, InvitedAt, RedeemedAt, Generation}`; subjects `u_…`) and invites
(`directory.Invite{Code, Subject, Name, Audience, Attributes, CreatedBy, CreatedAt,
ExpiresAt, RedeemedAt}`, the code stored hashed) in `directory.Store`: `GetIdentity`
(the embedded `directory.Reader`, all the `users` authenticator holds), `PutIdentity`,
`ListIdentities`, `RevokeIdentity`, `PutInvite`, `RedeemInvite`; implementations
`directory/store/memory`, `sqlite`, `postgres` (tables `directory_identity`,
`directory_invite`) and the contract suite `directory/directorytest`. The rules are
`PlanInvite`, `PlanRedeem` (a redeemed code is `conflict.invite_redeemed`, an expired
one `auth.invite_expired`; the generation advances) and `PlanRevoke`. Only
authentication (the `users` authenticator's revocation check, the delegation lookup,
§4.4), the identity use cases and `arbor admin bootstrap` read it. Without `users` in
the chain the routes answer `unavailable.users`.

### 5.6 The secret plane

The secret plane (`secrets/`, built 2026-11-10, `docs/configuration-model.md` §7 and §10
"C3") is the environment's records of secrets by scope, a plane beside the catalog and
the directory in the node's database. One value comes from outside, the environment's
root key; everything else is a record, its value sealed by the node's cipher.

- **The records.** `secrets.Store` over `secret_record` (the scope's path, its kind and
  key, the app; the record's kind, `secret` or `key`; its name; the sealed envelope;
  its version; a rotation's previous envelope until its grace; created and rotated at,
  by whom): `secrets/store/memory`, `sqlite`, `postgres` on the node's handle, a
  compare-and-set write, the contract suite `secrets/storetest`; Postgres tells every
  change on the channel `arbor_secret` (`secrets.Watcher`). A scope is
  `domain.ScopeKey`: `env`, `app/<app>`, `app/<app>/partition/<key>`,
  `app/<app>/participant/<subject>`; a session has none of its own.
- **The plane.** `secrets.Plane` seals every value through the node's `domain.Cipher`
  under its scope, the record's id bound in: put (the next version), rotate (the
  previous value readable for `--secret-grace`, five minutes), get and list without the
  value, delete, erase a scope. The routes: `PUT|GET|DELETE
  /v1/admin/secrets/{scope}/{name}`, `POST …/rotate`, `GET
  /v1/admin/secrets?scope=&under=1`, all `admin:write`, none answering a value; `arbor
  admin secret set|list|rotate|rm`, the value from stdin, a file or a variable.
- **The chain.** `secrets.Chain` is the node's `domain.SecretResolver`: a
  `secret:<name>` resolves in the call's `domain.SecretContext{App, Partition,
  Subject}` most specific first (participant, partition, app, environment), then the
  node's environment or what `arbor.WithSecretResolver` wired; `secret:<kind>/<name>`
  pins one scope; a body that names no record (`kv/data/x`) is the fallback's. A cache
  per node keyed by the record's version, for 30 seconds, dropped on this node's writes
  and on another's through the watch. Its callers pass the session's app and partition:
  the model gateway (`model.Request.Credentials`, `providers.Registry.ForIn`, one client
  per endpoint as resolved), `arbor:http`, the coding module's repository `auth`; the
  outbound module's targets and a caller with no session resolve at the environment's
  scope.
- **The cipher.** `domain.Cipher` (`Encrypt` and `Decrypt` by scope and row id, an
  opaque `domain.Envelope`; `domain.Destroyer` optional), wired with `arbor.WithCipher`.
  Arbor ships `domain.IdentityCipher` (in clear; the default, with a warning at boot)
  and `secrets.EnvelopeCipher`: a random AES-256 key per scope, a key record at its
  scope wrapped by its parent's current key (the environment's by the root, an app's by
  the environment's, a partition's and a participant's by their app's), AES-GCM with
  the scope, the row's id and the key's id as associated data, keys cached for a
  minute. `Rotate` makes the next key, rewraps the children's and reseals the plane's
  records at the scope; the versions before stay to open what they sealed. `Destroy`
  removes the scope's keys and every key below it. The root comes from
  `--master-key-ref` (a reference the node's environment or the composer's resolver
  resolves; `secret:env/root` by convention), 32 bytes of base64.
- **Erase is key destruction.** Erase by partition ends with the plane: the partition's
  secrets and keys go, and the answer says so (`secrets: {scope, secrets,
  key_destroyed}`); `DELETE /v1/admin/apps/{app}/participants/{subject}/data`
  (`usecase.EraseParticipant`) does the same for a person.

**Not yet built**

- Migrations between releases (`migrate(state)` as a linear chain at the next claim)
  and a session upgrade.
- Whether a definition URN keeps the release number or moves to the revision.
- `domain` holds three things the catalog or the loop would: the provider item codec
  (`domain/items.go`, a cycle with the types that embed it), the vendor base URLs
  (credential scoping in `ModelConfig.Merge`) and `AppSettings` (the artifacts module
  and domain's rules read it).

## 6. Deployment

One binary runs in two profiles; the domain, runtime, use cases and edges are the
same, only the implementations behind the three store abstractions and a few adjacent
choices differ. The contract suites decide parity.

| | local, one process | cluster |
|---|---|---|
| Command | `arbor serve` (a long-lived node with the console), `arbor run <app>` (one task, in process) | `arbor node` × N |
| Coordination store | SQLite (`<data-dir>/arbor.db`: one process per file, one writer, WAL, stale leases cleared at open; the memory store's Go logic over tables); `memory` for tests | Postgres (stored procedures own every invariant; `LISTEN/NOTIFY` on `agent_work` and `agent_evict`) |
| Ephemeral store | in process | Redis, targeting MemoryDB in cluster mode: every per-session key carries a `{session}` hash tag; a hash write (`HashSet`: the field and the key's expiry) is one Lua script call, and the store uses no `MULTI` (the client leaves a refused transaction's replies unread on a pooled connection; `store/redis` has a test that fails on one) |
| Blob store | `<data-dir>/artifacts` (a directory, JSON sidecars) | the same local directory given by `--artifact-dir`, else in memory |
| Work discovery | in-process channels plus the poll | notify plus the poll |
| Telemetry | the in-memory store behind the console; OTLP optional | OTLP to a backend; the console reads the ledger from Postgres |
| Auth | `local,jwt`: loopback trust and the data dir's `arbor.token`; `users,local,jwt` adds managed identities | `jwt` against the environment's secret; `users` first for managed identities |
| TLS | plain HTTP on loopback | `--tls auto` (a local CA and a server certificate under `<data-dir>/tls`, re-signed 30 days before expiry, SANs for the host's names and addresses, a trust command printed once; `arbor session` and `admin` trust the CA without a flag) or `--tls-cert` and `--tls-key`; off the loopback plain HTTP needs `--insecure-http` |

Everything above the binary is opt-in, advertised and invisible until enabled: each
step up is a flag or a listed authenticator, shows in `GET /v1/capabilities`, and costs
nothing when absent. `--in-memory` is `--store memory --ephemeral memory`. Deleting the
data dir is the reset. The catalog's, the directory's and the secret plane's stores (and every resource
module's) live in the coordination store's database, on its handle, beside the
kernel's tables; with the memory store they are in process.

**No backwards compatibility.** Arbor is pre-release and keeps no stored data worth
migrating. Every store (kernel, catalog, directory, modules) creates its schema when it
is absent, idempotently (`CREATE … IF NOT EXISTS`, `CREATE OR REPLACE`), and does
nothing else: no migration of old rows, no backfill, no rename or drop of what an older
database had. A changed schema or stored shape means deleting the database and
creating it fresh: a node that opens a database an older build made refuses to start
(`conflict.schema_outdated`, `schema_check.go`: each store's table DDL is created in a
throwaway database and compared, table by table, column by column, with the live one, the indexes too, and on Postgres the kernel's routine signatures; it
only compares and refuses, it repairs nothing). A Postgres database whose routine or view bodies
are older than the binary's is `conflict.procedures_outdated` instead: the node never migrates at
open, and `arbor admin migrate` replaces them (tables, indexes and signatures decide first: those
answer `conflict.schema_outdated` alone). A renamed wire field, error code, flag, route or stored form is
renamed everywhere at once (console, CLI, SDK, client, seeds, tests); no alias is
kept beside it.

**Configuration** (`arbor.Config`; every flag has an `ARBOR_*` environment default and
a `.env` file is read first):

| Flag | Default | What |
|---|---|---|
| `--listen` | `:8080` (node), `127.0.0.1:8080` (serve) | the one listener |
| `--store` | `memory | sqlite[:path] | postgres://…`; empty uses `--postgres` | the coordination store; on Postgres the node's pool holds the larger of 4 and its CPUs unless the URL sets `pool_max_conns` (each node a pool of its own, so a fleet's connections are that times its nodes) |
| `--ephemeral` | `memory | redis:<addr>`; Redis beside Postgres, else memory | the ephemeral store |
| `--redis-readers` | 256 | the Redis client's pool for blocking reads: one connection for each open tail (below) |
| `--data-dir` | `~/.arbor` | the SQLite file, blobs, `arbor.token`, `tls/` |
| `--artifact-dir` | memory, or `<data-dir>/artifacts` with SQLite | the blob store |
| `--artifacts s3://bucket/prefix` | none | the blob store on S3 (`AWS_*` credentials; `AWS_ENDPOINT_URL_S3` for MinIO); not with `--artifact-dir` |
| `--auth` | `jwt`; serve and run `local,jwt` | the authenticator chain |
| `--secret` | a development secret | the HS256 key; under `users` the node warns (the log at boot, `dev_secret` on its reflection in `GET /v1/admin/nodes` and on `/healthz` read with an `admin:read` credential). A node's warnings are fixed ones the root decides at boot (since the run's start) and live ones read at each reflection and `/healthz` read (`runtime.Deps.LiveWarnings`, `httpapi.Deps.LiveWarnings`; cheap, never a store or network call), merged by `domain.MergeWarnings`: fixed first, a live one replacing a fixed one of its code in place, at most `MaxLiveWarnings` (8) live ones, each with its own `since`; the outside issuer's and the fleet key's (`fleet_key_unavailable`) are live (4.4), and so are the two of a node on Postgres that say its database is not maintained (`store_autovacuum_off`: the server's autovacuum or its statistics off, or tables of the node's schema with autovacuum disabled by storage parameter, named; `store_never_analyzed`: tables grown past a page and never analyzed on two reads in a row), from the store's account a node service reads once the node runs (never in the boot, which starts with nothing raised) and every five minutes by the node's clock and keeps, so the reflection and `/healthz` read memory (`store_maintenance.go`, `docs/read-write.md` §4.6) |
| `--master-key-ref`, `--secret-grace` | `secret:env/root` by convention, else in clear with a warning at boot; 5 min | the secret plane's root key (a reference, 32 bytes of base64) and a rotation's grace (5.6) |
| `--operator-audiences`, `--audience-scopes`, `--identity-token-ttl` | `employee,service`; none; 365 days | the authorizer and managed tokens |
| `--identity-issuer <file>` | none | the outside OIDC issuer (4.4): its file checked at boot against the two above, its key set fetched through the address guard (`--http-allow` for a private or loopback issuer) |
| `--identity-client <subject>` | none | the principal the fleet signs as at the outside issuer (`service:<uuid>`, 4.4): with `--identity-issuer` the node has a token source over the fleet's key (made by the first node at boot, sealed in the secret plane, so it needs `--master-key-ref`); refused without `--identity-issuer` |
| `--tls`, `--tls-cert`, `--tls-key`, `--tls-san`, `--insecure-http` | | above |
| `--model`, `--model-api`, `--model-base-url`, `--model-api-key`, `--model-header`, `--model-idle-timeout` | a local model over `responses` at `localhost:11434/v1`; 3 min | the base model layer |
| `--app <dir>` (repeatable), `--settings <file>` | | apps compiled and published at boot; a build error refuses the start |
| `--tools <file>`, `--demo-tools` | | the tool registry's sources; `echo` and `wait` |
| `--exchanges artifacts | off`, `--exchanges-otel metadata | content | off` | artifacts; metadata; none | the exchange record and its sinks |
| `--otlp` | none | the OTLP endpoint for traces, logs and metrics; a span about an app is exported with the app as its `service.name`, everything else with the node's (`OTEL_SERVICE_NAME`, default `arbor`) |
| `--node-events stream | off`, `--node-events-max`, `--node-events-ttl` | stream; 500; 1 h | the node's activity window |
| `--tunables fleet | static` | fleet | whether operators may change the live knobs |
| `--lease-ttl` | 30 s | the claim's lease |
| `--dev` | off | forks and acting for a participant |
| `--behavior script | echo` | script | the behavior that runs definitions |
| `--sdk` | the checkout's, else the embedded copy | where `@arbor/sdk` resolves |
| `--node-id` | `hostname-pid-<8 random hex>` | unique among live processes: two sharing one take each other's leases (K-86, K-87) |
| `--cors-origins` | none | the origins a browser app on another origin may call the API from (below) |

**A node id is unique among live processes.** The id a node claims and renews its leases under (`--node-id`,
`ARBOR_NODE_ID`, dev's `dev-<project>`; by default one made fresh at each start) is how the store tells one node's
lease from another's, so two live processes started with one take each other's leases, and nothing refuses the
second. They show as turns refused `conflict.stale_epoch` while no other node appears in an actor's `lease_holder`
(it names the shared id), an actor's epoch climbing turn after turn, and turns that start again without
finishing. A node that finds it, on a commit refused stale whose actor's row names its own id at an epoch it never
claimed, logs one error line an episode for that actor: "another live process carries this node's id" (K-87). Start
the second process under its own id.

**The Redis client's two pools** (`external.go`, `store/redis`). The node's client of the ephemeral
store holds two pools of connections to the one server (or cluster), with the same options. The
**commands' pool** serves every call but a blocking read: a turn's delta append, the pump's delivery,
the breaker's read, a hash write, a read that does not block. It is ten connections a CPU, go-redis's
own default (`redisCommandsPoolPerCPU`; on a cluster, one pool a server node), and bounds how many commands
are in flight to the server. The **readers' pool** serves the blocking reads, `XREAD` with a block, of the
node's tails (the SSE streams of a session, an Agent2Agent stream, the outbound module's wait): a blocking
read holds its connection for each slice (`blockSlice`, 250 ms) and a tail reads in slices as long as it
is open, so **each open tail costs one connection of this pool** (until one reader that a node fans out
to its tails is built, which it is not). With one pool, tails outnumbering the connections left no
connection for a command, and every command waited its turn behind a slice (2.3 s a model call at 200
sessions and 240 tails on two 8-core nodes, in a block profile). With two, when tails outnumber the
readers' pool **the tails wait for each other and a command never waits for a tail**.
`--redis-readers` (`ARBOR_REDIS_READERS`, `Config.RedisReaders`) sets the readers' pool; the default is
256 (`arbor.DefaultRedisReaders`), a fixed number and not a multiple of the CPUs, since tails are the
node's clients, not its cores': it is above the tails of a node in the load test (about a hundred and
twenty a node at 200 sessions on two nodes). Read it against the server's own limit on clients
(`maxclients`, 10,000 by default on Valkey and Redis; MemoryDB has its own): every node holds its
readers' pool and its commands' pool at once, so *nodes × (readers + 10 × CPUs)* must stay under it
(25 nodes of 8 cores at the default: about 8,400). A call that waits past its pool's timeout
(`PoolTimeout`, six seconds with the node's options: the five-second read timeout and one second) fails
as `unavailable` and is counted in `arbor.redis.pool.timeouts`; what each caller does with it is the
caller's (a delta is dropped, the pump leaves the entry to the sweeper, the breaker's read fails open,
a tail's stream ends and its client reconnects with its cursor). **The readers' pool's `timeouts` rising is the
sign that a node has more open tails than `--redis-readers`**: a tail that waited six seconds for a connection
ends its stream, and its client reconnects by its cursor and loses nothing; the commands' pool's `waits` and
`timeouts` stay at zero through it. The metrics are read from the store as the node opened it, so a `--dev`
node, whose stores run through the chaos decorator, reports them too.

**The duration of the node's calls to the ephemeral store** (`arbor.ephemeral.call.duration_seconds`,
built 2026-11-16, `ephemeral_timed.go`, K-55). The root wraps the ephemeral store, whatever it is (Redis, memory,
one handed in with `WithStores`), in a type that times each of its eleven methods by the wall and records one
observation in a histogram of seconds, whether the call failed or not. It has **one series an operation**
(`ephemeral.op`: `append_stream`, `read_streams`, `stream_info`, `stream_expiry`, `hash_set`, `hash_get`,
`hash_get_all`, `hash_del`, `set`, `get`, `del`) and the node, and nothing finer: no key, session, stream or
outcome. A **blocking read is left out**: its length is the tail's wait for an append, not the store's latency, so
`read_streams` is the non-blocking read alone. For a tail's health read the readers' pool instead: its `waits` and
`timeouts` in `arbor.redis.pool.*` (`redis.pool` = `readers`). The wrapper sits over the store as opened and
under the chaos decorator, so an injected fault is not a timed call, and the pools' counts and the store probe's
backend name still read the concrete store; the fleet's trace store and series make their calls through it, so
the trace writes are counted too. **What a rising tail means**: every operation's tail rising together while the
readers' pool is quiet means commands are waiting for a connection or the server is slow (K-55's shape: a delta's
append that waited seconds behind blocked readers, `append_stream` first under streaming); a tail on one
operation alone points at that operation's payload or key. **This series is read from the metrics component (the series) and is not in a node's reflection** (`telemetry.OmittedFromReflection`,
applied in `EncodeMetricSamples`): eleven histograms of five numbers in each of the four windows were about 23 KB a reflection,
rewritten on every reflect tick on the commands' pool (the one it measures). The fleet's series snapshot, which takes its
samples from the metric store and not from the reflection, carries it (about 2.9 KB a snapshot, 263 bytes an operation).
A call costs about 0.14 microseconds and no allocation to time on the memory store (Apple M5 Pro), and on Valkey 7.2.15 on
loopback (an m7g.2xlarge, three runs, every bare run before every timed one: indicative, not a bound) `AppendStream` 31.6
microseconds bare and 33.3 timed, `HashGet` 27.0 and 28.0, no added bytes or allocations; the per-call benchmarks are the
evidence. Every call of the node is timed, the modules' (the outbound module's reads) included, the blocking read apart.

**CORS** (built 2026-11-09, `httpapi/cors.go`). A browser app served from another
origin calls the node when its origin is listed (`--cors-origins`, `ARBOR_CORS_ORIGINS`,
`dev.cors` in `arbor.yaml`; none by default): each entry is an origin
(`scheme://host[:port]`, http or https, nothing after it) or `*`, which only a `--dev`
node takes (a bad entry refuses the start, `req.invalid` on `cors_origins`). The edge
answers the preflight itself (`204` with the methods, the request headers the API reads,
the platform's own and the trace context among them, and a ten-minute max age) and stamps
`Access-Control-Allow-Origin` with the caller's origin, `Vary: Origin` and the response
headers a page may read on every response of the API handler: the routes, their error
envelopes, the SSE streams, the registry under `/npm/` and `/healthz`. A listed origin is
allowed credentials (`Access-Control-Allow-Credentials: true`); `*` allows every origin
and never credentials. The console's own origin is always allowed: the node's
`--public-url`, and a request whose origin is the host it was sent to. An origin not
listed is sent nothing, and its preflight falls through to the API's `405` envelope.

**Fleet tunables** are a closed registry (`domain.TunableKeys()`: `runtime.idle_hibernate`,
`runtime.max_residents`, `runtime.stall_timeout`, `runtime.max_turn_duration`,
`runtime.poll_interval`, `runtime.lease_ttl`, `runtime.reflect_interval`,
`runtime.store_wait`, `loop.max_parallel_tools`, `loop.max_calls`, `node.events`, `exchanges`), each with a
type, a default and whether it applies live; their fleet-wide values are the
catalog's (`catalog.Config`, through `catalog.Tunables`) read on every reflect tick, or
are static from the flags. `GET /v1/admin/config` shows every key with its value, who set it, each
node's effective value and the drift; `arbor admin tunable list | set <key> <value> | unset <key>`
reads and writes them (`PUT` and `DELETE /v1/admin/config/{key}`). Every node writes its reflection (identity,
version, residents and their state, its effective config, a metrics snapshot) into
the fleet hash every `ReflectInterval` (2 s), and a rolling window of its own events
into `fleet/node-events:<id>`.

**URL layout** is fixed (`httpapi/paths.go`, `docs/2026-10-10-design-application.md` §9): `/v1/…` is
the API (every route of `httpapi.Routes()`, `httpapi.APIPrefix`), `/ui/…` the console
(`/ui/join?code=` redeems an invite), `/npm/…` held for the package registry (the API's
404 until it is built), `/healthz` the probe; there is no `/arbor` prefix. Exactly `/` redirects to the console and
any other path is the API's 404 envelope (`mux.go`). The route table and every client write the
full `/v1/…` paths; nothing adds a base.

**A session's routes are under its app** (2026-11-11): every route that names one
session is `/v1/apps/{app}/sessions/{id}/…` (`httpapi.SessionRoutes`), the session read
and the participant's terminate `GET|DELETE /v1/apps/{app}/sessions/{id}` among them, so
an edge in front of the node can refuse another app's session by its path and an outside
token's audience (`arbor:<app>`) is checked where the caller is authenticated. The
caller of each is resolved in one place (`usecase.Callers.SessionIn`): a session of
another app answers exactly as one that does not exist (`not_found.session`), before the
partition claim is asked. A route under an app that names a session in its body or query
(an instance's open, the A2A endpoint's context and task ids, a connection's `session`, a
module route's `?session=`) resolves it the same way against the path's app
(`app_session_refs_test.go` classifies every route under an app). The operator's listing across apps stays `GET /v1/sessions`
(`?id=` keeps the one session of that id, whatever its status), and the operator's
routes on a session stay under `/v1/admin/sessions/{id}/…`. No old path answers.

**The CLI** (`cli.Main`, `cli.NewRoot`; exit codes by error category: `req` 2, `auth`
3, `not_found` 4, `conflict` 5, `unavailable` 6, `limit` 7, cancelled 130). `arbor --help` groups
it: the project's commands (they find `arbor.yaml` upward from the working directory
and a node by `--env`, default `local`; `--server` and `--token` override), the node's,
and the operator's (inside a project `--env` too; `--server`, `--token` override; outside
one `http://localhost:8080`). Every leaf but the node's own takes `--json` (the route's
body; under it a failure is the error envelope as one JSON object on stderr), a list that
pages takes `--limit` and `--after` and answers `next`, and none prompts
(`cli/agent_surface_test.go`). A coding agent reads `docs/agent.md` (`arbor docs get
docs/agent.md`):

| Command | Does |
|---|---|
| `init --name <app> [--scope] [--dir] [--force]` | writes a project directory (`arbor.yaml`, `package.json`, an `app.ts` that runs, `prompts/`, `.gitignore`, `README.md`, and `AGENTS.md`, which points a coding agent at `docs/agent.md` and carries the permission recipe; `docs/2026-10-10-design-application.md` §3) |
| `env set --name --host`, `env list`, `env login --env (--code | --token-stdin)`, `env token --env` | the project's environments; a token lives under `~/.arbor/envs/<project>/<env>/token` (0600), never in the project |
| `dev watch [--once] [--port]`, `dev reset --yes [--force]`, `dev clone --from <env> --yes [--force]` | the project's local node (SQLite under `~/.arbor/projects/<name>/`, port in `.arbor/port`, default 8787; the node names its project in `X-Arbor-Project` beside `Server:`, and a project command on `local` refuses a node of another project, `conflict.other_project`): started in process unless one answers `/healthz`, a dev prerelease published under `latest` on every change; `reset` wipes it; `clone` replaces it with a copy of an environment's data directory on this machine (`data-dir:` on its `arbor.yaml` entry), refused while the local node runs (§7) |
| `deploy --env [--label | --no-label] [--no-publish] [--note]`, `deploy --env --release <v> --from <env>` | builds the project's sources on the environment's node and releases `package.json`'s version, then publishes a revision (strict: a missing environment value is printed with the `settings set` that supplies it); promotion by reference refuses a different digest (`conflict.digest_differs`) |
| `label set <label> --revision <n> --env`, `ingress set <name> --env (--revision | --label | --split r13=10,stable=90) [--kind http] [--outbound <json>] [--public\|--private] [--note]` | moves a label (no default: `latest` is named); moves (or creates) an ingress, as a one-change draft published at once (`conflict.draft_pending` when the app has a draft) |
| `settings set <key>=<value> ... [--null <key>] --env [--note]`, `settings get [<key>] --env [--kind]` | `set` stages flat keys into the app's draft (`PATCH …/draft`; a value is JSON when it parses, else a string; `key=` or `--null` removes one), the newest release with them when the draft would run an older one, and prints the review (`key: from → to`, the release move, blocks, warnings); it publishes nothing. `get` prints the effective settings (or the document `--kind` names) or one key's value or subtree (`not_found.setting` when absent) |
| `settings override <key>=<value> ... [--null <key>] --env` | writes the overrides document directly, outside the draft, with the version read (`conflict.stale_version`); publishes nothing |
| `settings schema [<prefix>] --env [--app]` | the configuration's keys, a line each (key or pattern, type, default, description), the patterns filled from the app's sheet (`GET /v1/admin/settings/schema`) |
| `draft get\|review\|publish\|discard --env [--app]` | the app's draft: print it, review it by key, publish it as one revision and move `latest` (`--note`), or drop it. A write with a different blast radius is its own command, never a flag on a safe one, so a coding agent's permission rules tell them apart by prefix (`docs/agent.md`) |
| `pull --env [--dry-run]` | the overrides into `arbor.yaml`'s defaults and each prompt they give (`prompt.<id>`: a store pointer's text, or an inline `{text}`) into `prompts/<id>.md`, never an environment-only field or a credential |
| `npm setup [--app]` | `.npmrc` (local) and `.npmrc.<env>` with `${ARBOR_NPM_TOKEN}`, never a token |
| `session open [--ingress] [--root]`, `send [--root] [--partition --ingress]`, `follow [--root]`, `outbox`, `call list`, `call answer`, `chat` | the participant routes from the shell (`--env`); `open` opens through the ingress (default `latest`) at the root `--root` names (default the first the app exposes) and prints the session id alone on stdout; `send --partition` requires `--root`, since a partition's address names its root; `open --revision N [--root r]` is the explicit open, an operator's |
| `schedule list`, `schedule pause <name>`, `schedule resume <name>` (`[--app] --env`) | the app's schedules (§2.1 "Schedules"): spec in UTC, partition, overlap, armed or paused, next and last run; pause and resume write `schedule.<name>.paused` in the environment document; a resume also clears the pause a partition's erase put on it (`paused_reason`) |
| `docs search <query>`, `docs get <path> [--heading]`, `docs list` | the repository's `docs/` shipped in the binary (the `docs` package, handed in with `arbor.WithDocs`), searched by section (BM25) |
| `serve`, `node`, `run <app-dir | app.ts> [--task] [--settings] [--until reply | closed]` | the profiles above; `run` builds in process, opens a session, posts the task, prints the reply and exits by the outcome |
| `release list\|sheet`, `label list\|set\|rm`, `ingress list\|get\|set\|log\|rm`, `revision get` (each takes `--app` outside a project) | the catalog as the operator sees it; `ingress get` prints the effective split per exposed root, `log` who moved it where and when |
| `build [dir]` | a local check of an app; never publishes |
| `settings replace <file> [--kind overrides\|environment] [--app]`, `admin price set\|get`, `admin migrate\|token\|bootstrap` | the settings document written whole and live, the price sheet, the Postgres schema, a minted token, the setup URL |
| `admin clone --data-dir <src> --to <dst> [--force]` | copies a single node's data directory offline: `arbor.db` with SQLite's backup (`VACUUM INTO`, never a file copy under a live WAL) and `artifacts/`, printed with sizes; a node running on the source (the lock `arbor.db.lock` it holds with its pid while its store is open) is `conflict.node_running` unless `--force`, a target holding a database `conflict.clone_target`; the token key and TLS files stay behind (`arbor.CloneDataDir`). A clone across nodes over the API is not built |
| `session list`, `session terminate --yes`, `admin session get\|unpark\|watch`, `session archive --session`, `session purge --session --yes` | operate sessions; `session archive` archives a closed session, `session purge` purges a closed or archived one (§2.13) |
| `session fork --session --at`, `session replay --session`, `session compare --session --with` | the operator's loop (§2.12): fork (onto a revision or a label, as a replay, with an overlay and an until), replay against the recorded exchanges, compare two sessions |
| `session archive --session [--at] -o`, `session import --app <file>` | a session's archive file (up to a position: a case's prefix) to a file, and a file imported as a new session on any node (as a replay outside `--dev`; §2.13 "Import") |
| `stats [--app] [--by] [--window]` | spend and sessions by app, revision or ingress; spend, calls and tokens by actor or model (from the nodes' metrics) |
| `seed [--only] [--reset]` | publishes the eighteen example apps |
| `soak --app [--root] [--live]` | drives scripted turns through a node and writes a report of latency, cost, calls and findings; refuses real spend without `--live` |
| `trace session | agent | id` | prints span trees with their logs from the node's telemetry store |

`cli.Main` takes no options; `cli.NewRoot`'s `arbor.Option` arguments are the tests'
seam (a scripted provider registry for `arbor run`), applied to every node a command
builds.

**The console** is a React, Vite, TypeScript and Mantine app served at `/ui/`
from `ui/dist` by `ui.Handler` (a "not built" page when empty; `--ui-dev` proxies to Vite):
sessions and a session page whose front page is the actor view (`/sessions/{id}`:
the session's topology with each node's own spend and its state in a line, the
projection's top-level keys, and on each edge the flow, messages a minute over the
loaded ledger window, derived from the ledger rows, with each direction's kinds on
hover; then every actor ranked by its own spend; an actor opens at
`/sessions/{id}/actors/{agentId}` into its state, its conversation and its slice of the
ledger, `?view=`), then chat, ledger, forest, costs (with the spend by definition),
traces, artifacts, inspector, participants, exchange drawer, fork, logs; topology, apps (releases and
revisions, the configuration as one JSON document in Monaco, checked against the app's
JSON Schema, whose every valid edit stages into the app's draft), prompts,
a tab per module, partitions, notes, activity), the artifacts browser, the editor (Monaco,
diagnostics, builds, types), the configuration reference, people, fleet (nodes, activity, config and drift), metrics, join. The console reviews; it
creates no app (`arbor init` starts one) and grows no editor beyond the one-key edit, a
coding agent making changes through the CLI (`docs/agent.md`). It reads only Arbor's API; a test
holds every `/v1` literal in its sources to the route table.

**Applications above Arbor.** Arbor is a runtime. An application on it is a service
above it with its own front door (its process, its repo, its UI and its users),
reaching a node through the API and `@arbor/client` (`docs/2026-10-10-design-application.md` §9)
as any participant or operator does, and publishing its apps as sources the node
compiles. The Go composition root (`arbor.New`, `Build`, `BuildWith` and the `With…`
options: `WithStores`, `WithCatalog`, `WithDirectory`, `WithClock`, `WithIDs`,
`WithRandom`, `WithTelemetry`, `WithProviders`, `WithSecretResolver`, `WithPricer`,
`WithToolPricer`, `WithToolSource`, `WithToolSearcher`,
`WithExchangeSink`, `WithAuthenticator`, `WithAuthorizer`, `WithTunables`,
`WithDescriber`, `WithCapability`, `WithModule`, `WithAppSource`, …) is the binary's and
the test harness's (`arbortest`), not an extension point; there is one binary,
`arbor`. The RPG app's first form, a second Go binary composing `arbor.New` and
`cli.Main`, was retired on 2026-10-18 (`docs/history.md`); the RPG app comes back as a
service above Arbor in its own repo. `GET /v1/capabilities` (public) advertises what
the node offers and the scope each needs: `users`, `dev`, `fork`, `prompts`,
`metrics`, `participants`, `exchanges`, `supervisor`, `seed`, any added with
`WithCapability`; the auth chain, tiers and audiences; the modules.

**Not yet built**

- The nightly archive's export (a bucket's lifecycle rule, or a job over the archive files
  by the query conventions in `docs/2026-10-04-design-archive.md` §2); the S3 store is built.
- A messaging-platform or voice ingress kind (`sms`, `email`, named and not designed).
- Agent2Agent's other direction (an A2A agent as a tool source), its HTTP+JSON and gRPC
  bindings, the extended card, and `auth-required`, `raw` and `url` parts
  (`docs/2026-11-07-design-a2a.md` §6). Not left out but decided (the owner, 2026-11-21): an A2A
  ingress always requires an identified caller with a bearer token, with no anonymous A2A (A2A has no way for an
  anonymous caller to carry a session between requests; use an http ingress, with the anonymous audience admitted, for a public surface); the door refuses an anonymous caller with `auth.unauthenticated` (401).
- The care v1 wire: a messaging-platform bridge is a service above Arbor
  (`docs/scenarios/support.md`), until an ingress kind carries its protocol.

## 7. Observability

Telemetry is dual-written: an in-memory store in every node (spans, logs and metric
samples) and OTLP exporters when `--otlp` is set (each signal skippable with
`OTEL_<SIGNAL>_EXPORTER=none`). What the node reads back goes through two interfaces
(`docs/2026-11-10-design-telemetry-read.md`): the trace read (`telemetry.TraceReader`: spans and
records by trace, session or agent, a session's records by cursor) and the metrics
component (`telemetry.SeriesReader`: a series of any stored metric by name). Each has
an in-memory implementation and the fleet's on the ephemeral store
(`telemetry/fleet`): on a fleet node (Redis) every node writes its session spans and
records (batched, about a second after a span ends, kept `--trace-retention`, 6 h) and
a snapshot of its series a minute (kept six hours), so a turn another node ran, or
another node's series, reads the same from any node. `--trace-store memory|redis`
chooses the trace read (empty: redis on a Redis ephemeral store); the metrics read
follows the ephemeral store. A purge erases the session's spans and records from the
trace store and leaves an erased mark that makes a store drop every span and record of
the session written after the erase: it lives the trace retention beside the exports' bound
(`telemetry.EraseMarkLifeFor`: `--trace-retention`, default 6 h, plus `telemetry.EraseMarkLife`,
182 s), so nothing of a purged session is stored again while a record of it could still be
alive. The node's memory store (what a single node on SQLite reads, `--trace-store memory`) keeps
spans and records by session, as queues of whole traces (`telemetry/storebuckets.go`): a session its
newest 2,000 spans and 1,000 records (120 to 220 turns of the shapes measured, 9 to 16.5 spans and 4
to 8.5 records a turn), the node 50,000 spans and 25,000 records of sessions in all, past which the
session written longest ago loses its oldest trace first, and what carries no session id (HTTP
request spans, the node's services, boot) a bucket of its own of 5,000 spans and 2,500 records that
neither evicts a session nor is evicted by one. A session is forgotten by those bounds only, the
least recently written first, and the trace written longest ago within it: a session idle for
hours is kept until the node's ceiling needs the room (`--trace-retention` is the fleet store's
age, not this store's). At those defaults the store holds at most about 120 MB (at 1.6 KB a span
and 1.46 KB a record, measured, with the default metadata mode); that is a count and not a byte
ceiling: with `--exchanges-otel content` a model call's span carries the prompt and the reply
(each attribute cut to 32 KiB, up to about 160 KiB a span) and the same count could hold up to
about 1 GB. A busy session cannot take another's newest turns, as one shared 10,000-span cap let
it (the soak's 16 of 663 turns). Its
erased marks are kept the default retention's life and pruned by age alone, never by their number. What is left: a record later
than that (a node stalled past it) is stored, and expires a retention after. The fleet's store keeps a span's structure, not a model call's content: the
attributes `--exchanges-otel content` adds (`telemetry.ContentAttributes`, one list the
renderers are tested against) are dropped at its write unless `--trace-store-content`,
since the data rules keep personal data out of shared telemetry; the node's memory and
the OTLP exporter keep them.

**The trace store's instance (K-84, 2026-12-13).** On a fleet the trace store writes to the kernel's ephemeral
instance unless `--trace-redis` (`ARBOR_TRACE_REDIS`) names an instance of its own, and a node whose traces share
the kernel's instance warns at boot. A fleet gives traces their own instance with `maxmemory` and
`maxmemory-policy allkeys-lru`. The trace store is bounded only by count and time:
- a session's index holds 1,000 traces, and a trace trimmed off it is deleted;
- a trace holds 2,000 entries;
- records hold 5,000 entries a session or agent;
- every key lives the retention after its last write.

So its size follows the load. ST-9's soak held 76 KB and 8 keys a turn, 14 GB for 2 hours of 86,000 turns an
hour; at the measured mean of 8.7 KB a trace, a session's traces come to about 8.7 MB. On the kernel's instance,
either no eviction lets traces take the memory the kernel's streams and leases need, or an eviction policy evicts
the kernel's keys beside the traces. On an instance of their own, the oldest traces go first and the kernel never
waits on them. A write the trace store refuses is swallowed off the commit path: it is counted
(`arbor.telemetry.trace_write_failures`, by `telemetry.signal`) and logged at most once a minute.

What the shared store keeps is filtered (`telemetry.TraceFilter`, in front of the fleet writer only; the node's
memory and the OTLP exporter keep every span):
- An HTTP request's span is kept when the node failed (status 500 or more, whoever asked), and when it refused a
  caller whose credential was verified (400 to 499, `identity.authenticated`), so the `traceId` of an error envelope
  resolves. A 4xx to a caller with no verified credential is never written.
- A turn's `arbor.ephemeral.call` and `arbor.store.query` spans are kept only when they failed or ran
  `telemetry.LeafCallThreshold` (10 ms). Their parent carries the counts and summed time of those left out
  (`arbor.trace.dropped.*`).
- `--trace-store-detail` keeps everything.

In ST-9's soak the lone requests were 45% of the store's bytes and the two call kinds 62% of a turn's entries.

Logs are slog
through the OTEL bridge, so every line carries trace and span ids and the facets; the
standard `log` package is routed in as `source=stdlog`. Payloads never enter
telemetry; placeholders do. The meter is exported as metrics (`arbor.meter.<counter>`)
and may not be dropped; telemetry may, which is why caps rest on the meter.

**Traces.** A turn is a trace; a session is never one. A conversation can run for
days and thousands of turns, and one trace holding all of it would grow past what a
trace backend accepts, so each turn starts its own: `arbor.turn` is a root span
linked to the producer span of every message in its batch (a message carries the
`traceparent` of the request or step that sent it). A session's turns are joined by
the `session.id` facet, and its model calls also by `gen_ai.conversation.id` (the
session id). Steps nest under the turn; sends are stamped with the step's span. An
HTTP request is a trace of its own too (`arbor.http.<route>`), which a posted
message's turn links to.

| Span | Where | Attributes beyond the facets |
|---|---|---|
| `arbor.turn` | the runtime, one per epoch | `turn.exit`, `session.label.<k>`, `participant.role`, `bundle.release`, `bundle.revision` |
| `arbor.turn.step` | the runtime, one per step | `turn.step`, `bundle.release`, `bundle.revision`, links to the merged messages |
| `arbor.kernel.claim` | the runtime, the turn's first span: the claim that gave the turn, its times the claim's (before the turn's own start) | `turn.via` |
| `arbor.kernel.commit` | the runtime, one per commit, under its step | an error status when the commit fails |
| `arbor.kernel.deliver` | the stream pump, under the committing step | |
| `arbor.loop.run` | the loop, one per turn | `budget.mode` |
| `arbor.loop.call`, `arbor.loop.compact` | the loop, one per model call | `loop.call`; the GenAI conventions (`gen_ai.operation.name`, `gen_ai.provider.name`, `gen_ai.request.*`, `gen_ai.response.*`, `gen_ai.usage.*`, `gen_ai.conversation.id`, `error.type`, `cost.micros`) and `langfuse.*`; with `--exchanges-otel content` the instructions and messages as JSON, cut to 32 KiB |
| `arbor.llm.generate` | the model gateway, one per attempt | `llm.provider`, `model.provider`, `llm.request_model`, `llm.candidate_rank`, `llm.attempt`, `llm.model`, `llm.outcome`, `llm.finish`, `llm.usage.*`, `llm.error_class`, `cost.*`; events `arbor.llm.fallback`, `arbor.llm.retract` |
| `arbor.tool.call` | the loop, one per tool call | `gen_ai.tool.name`, `gen_ai.tool.call.id`, `tool.held`, `cost.micros`, `cost.source` |
| `arbor.tool.program` | the loop, one per run of a `run` call's program, under the `run` call's `arbor.tool.call`; the program's inner calls' `arbor.tool.call` spans under it | `gen_ai.tool.name`, `gen_ai.tool.call.id` |
| `arbor.tool.attempt` | the loop, one per attempt of a tool that declares a retry, under its call's span | `gen_ai.tool.name`, `gen_ai.tool.call.id`, `tool.attempt`, `error.type` (a failed attempt's code) |
| `arbor.http.<route>` | the edge, one per request | `http.request.method`, `http.route`, `http.response.status_code`, `identity.subject` |
| `arbor.module.<call>` | the root's module host | `module.name` |

W3C trace headers are accepted inbound at the edge and injected on the LLM HTTP calls.

**Facets** are typed constants in `telemetry`, stamped identically on spans, logs and
metrics: `session.id`, `agent.id`, `agent.parent_id`, `agent.definition_urn`,
`agent.phase` (from the agent's state), `turn.epoch`, `turn.step`, `message.kind`,
`message.seq`, `node.id`, `bundle.app`, `bundle.release`, `bundle.revision`,
`session.ingress` (the ingress it was opened through, its label
`arbor.ingress`; none on an explicit open), `session.kind` (live or replay, §2.12 "Replays"), `identity.subject`, `participant.role`, `module.name`,
`model.provider` (the provider record a model call's config named, "" for none: on
the model gateway's attempt span and series, the loop's call span, tokens and latency, and
the loop's log lines of a call: a retraction, a cut, an exchange not recorded), `session.label.<k>`. A partition
value is never a facet.

**Metrics** carry, beside their own dimensions, only `node.id`, `bundle.app` and
`agent.definition_urn`, and on a turn's series (the runtime's turns, meter and parks,
the loop's) the `bundle.release` and `bundle.revision` its session pinned, the
`session.ingress` it was opened through (the stats group by it, §5.1) and its
`session.kind` (the stats leave a replay's out; the model gateway's series carry it too);
never a session or actor id:

| Instrument | Kind | Own dimensions | Recorded by |
|---|---|---|---|
| `arbor.runtime.claims`, `.hibernates`, `.lease.lost` | counter | | the runtime |
| `arbor.runtime.turns`, `.turn.duration_seconds` | counter, histogram | `turn.exit` | the runtime |
| `arbor.runtime.wake.duration_seconds` | histogram, seconds | `turn.via` (`notice`, `poll`, `resident_asking`, `resident_woken`), and `node.id` alone beside it: no app, definition, release, session or actor | the runtime: one for a turn at its start; read from the metrics component, not in a node's reflection |
| `arbor.runtime.lease.renew.duration_seconds` | histogram, seconds | `renew.outcome` (`ok`, `failed`, `deadline`), and `node.id` beside it | the runtime: one for every renewal call to the store, on the node's clock (K-14); `deadline` is a call that ran past LeaseTTL/12, counted as a failed renewal; a tick with no resident to renew makes no call and records nothing; in a node's reflection |
| `arbor.store.optimize.duration_seconds` | histogram, seconds | `optimize.trigger` (`open`, `periodic`), `optimize.outcome` (`ok`, `failed`), and `node.id` beside them | the root, on a SQLite store only: one for the run of `PRAGMA optimize` its open made (a file database; an in-process one makes none), kept by the store and recorded when the node runs, and one for every periodic run (every six hours by the node's clock, on its timers, never from a commit or the boot); how long the store's one connection was held, by the node's clock; `failed` is logged and the interval kept |
| `arbor.runtime.parks` | counter | `park.reason` | the runtime |
| `arbor.runtime.notices` | counter | `notice.outcome` (`resident`, `linger_started`, `linger_joined`, `deferred_full`) | the runtime: one for every work notice the dispatcher takes off the watch, by what became of it; the node alone, exact where the notice events' queue can drop |
| `arbor.runtime.wake.late` | counter | `wake.late.cause` (`hold_ended_with_due`, `missed_due`), and `node.id` alone beside it | the runtime (K-59): a late wake the node can tell apart from what it already reads, no store call added. `hold_ended_with_due`: a claim (the poll's or a notice's) of an actor this node's resident gave back at the end of its hold hands a message that came due after the resident's last read of its inbox and before it gave the lease back, so nothing woke the resident for it (a lost notice, W1, W18, W21, W23, or one that came as it left); one a claim, once; a message the policy read and declined, and one that came after the release, are not counted. `missed_due`: a message came due between the policy's read and the hold's (`idleFor`'s `missed`) and the resident asked again in place (late by moments). Per node: an actor given back by another node, or a claim past the hold's bound (`idle_hibernate`), is not counted; a lost watch (W13) is found by the resident's re-read in its hold and is not counted |
| `arbor.runtime.clock_offset_seconds` | gauge (s, signed: positive is the node behind the store) | `node.id` alone | the runtime, at each lease renewal: the store's own clock (`domain.StoreClock`: Postgres's `clock_timestamp()`, SQLite's database clock, memory's with its offset) less the node's at the call's midpoint. The lease's promise holds while every node's clock is within LeaseTTL/12 of the others' (`docs/wake-path.md` §2); past LeaseTTL/24 the node warns once a run. It reports only and refuses nothing; a failed read keeps the last offset. The node's reflection carries it as `clock_offset_ms` |
| `arbor.runtime.node_events.dropped` | counter | `node_events.window` (`events`, `notices`), and `node.id` alone beside it | the root's node event stream (L830): an event dropped before it reached its window, its queue (1,024 a window) full under a slow ephemeral store, the oldest first; the first drop of a run also logs one warning, and the run ends when the queue next drains. The window is a view, so nothing is retried; this says the view has a gap |
| `arbor.runtime.residents` | gauge | | the reflect tick |
| `arbor.meter.<counter>` | counter | | every commit |
| `arbor.llm.calls`, `.cost_micros`, `.unpriced` | counter, per attempt | `llm.provider`, `model.provider`, `llm.model`, `llm.outcome`, `llm.error_class`, `cost.source` | the gateway |
| `arbor.llm.tokens`, `.latency_seconds` | counter, histogram | `llm.token.direction`, `llm.provider`, `model.provider`, `llm.model`, `llm.outcome` (`served`, `failed`, `cut`) | the loop |
| `arbor.tool.calls`, `.latency_seconds` | counter, histogram | `gen_ai.tool.name`, `tool.outcome` (`ok`, `error`, `blocked`, `denied`, `held`) | the loop |
| `arbor.breaker.transitions` | counter | | the root |
| `arbor.process.cpu.seconds`, `.gc.pause_seconds`, `.memory.rss_bytes`, `.memory.heap_bytes`, `.goroutines`, `.fds` | counter, gauge | | the reflect tick |
| `arbor.node.storage_bytes` | gauge | `storage.kind` (`database`, `blobs`), `storage.backend` (`sqlite`, `postgres`, `localfs`, `s3`, `memory`) | the reflect tick |
| `arbor.redis.pool.connections`, `.idle`, `.waits`, `.timeouts` | gauge, gauge, counter, counter | `redis.pool` (`commands`, `readers`) | the reflect tick, from go-redis's own counters (a Redis ephemeral store only); connections in use is connections less idle; a wait is a call that had to queue for a connection, a timeout one that gave up; a cluster's pools are summed over its server nodes |
| `arbor.ephemeral.call.duration_seconds` | histogram (seconds) | `ephemeral.op` (the eleven methods of the ephemeral store; a blocking read is not timed) | the root's timing wrapper over the ephemeral store, one observation a call, failed or not; read from the series, not in a node's reflection; the tail of one operation or of all of them together (above) |

**The wait before a turn** (`arbor.runtime.wake.duration_seconds`, `docs/wake-path.md`): recorded once at a
turn's start, it is the time from the later of two instants to the turn's start on the node's clock: the earliest due
instant (`DeliverAt`) among the messages the turn's first step consumes (not the first by seq: a timer posted early
comes due late; after the boot's and the unpark's narrowing, so an unpark turn measures the unpark and not what waited
behind the park), and the end of that actor's previous turn (`Agent.LastTurnAt`, none for a first turn). The series
has one dimension of its own, `turn.via`, the route that started the turn, and carries the node and nothing else.
What a rising tail means on each route:

- `notice`: the wake path itself, from the message's due instant through the notice, the linger (included by design)
  and the claim to the turn.
- `poll`: turns the notice did not bring. A wait near the poll interval is the poll finding what no notice told of; a
  wait near the idle hold plus a poll, when a notice was dropped while a resident held its lease, is the signature of
  the dropped-notice defect (the resident hears nothing, the poll does not claim a leased actor, the hold ends, the
  poll claims it).
- `resident_woken`: the wake path to a held resident. The resident waited, in the idle hold (I in `docs/wake-path.md`),
  or asking (A) when its read found nothing and the notice came during it, which the hold then reads as a buffered
  wake; it was woken by a notice (or by the retry timer after a failed read: it waited too), and read. Counted from the
  message's due instant, so it is notice delivery, the resident's wake and its read. A rising tail is a slow wake of a
  held resident; a wake that is lost shows on `poll` instead. A spurious wake (the read finds nothing due) goes back to
  the hold, and the turn that finally starts is still `resident_woken`.
- `resident_asking`: the resident's own turnaround. Work was already waiting when its turn ended: its first read
  after the turn (A, the reload, the peek, the linger, the policy and the re-claim) found it without waiting. Counted
  from that turn's end; near zero and the most frequent. A resident that failed to read its own inbox would not show
  here (it retries as a woken one). A claim the policy held (Hd) whose first read finds work is this value too.

`notice` and `poll` are claims of an actor that was not resident on the node; the two resident values are a resident's
own read, split by whether it waited before it.

What it does not cover, in this order. A resumed turn (a cut turn's wait is the crash and the lapse, where a customer
waits longest: this figure does not cover it). A session whose clock was advanced (its instants are not the node's). A
turn with nothing due. The due instant is the poster's stamp, taken before its commit, so the figure includes the
posting commit's own wait for the store (a gap measured from the post's return does not). A difference between two
nodes' clocks moves every value (the end of a previous turn is stamped by whichever node ran it), and a negative one
is recorded as zero. The series is read from the metrics component (`telemetry.SeriesReader`); it is not in a node's
reflection.

**The node's storage** (`arbor.node.storage_bytes`): the root names what it opened
(`storage_metrics.go`, `telemetry.StorageSource`): `database` is the SQLite file with
its WAL, `blobs` the local artifact directory walked once per reflect tick, or an S3
blob store's bucket prefix listed at most every ten minutes (`s3`); a database
server reads zero under its backend (the node does not hold it, the
server's own monitoring does), the memory stores zero as `memory`. `GET
/v1/admin/nodes` carries each node's readings as `storage: [{kind, backend, bytes}]`
(`usecase.ListNodes`, decoded from the reflection), and the console's node page shows
one line per kind.

The in-memory sink samples every instrument into a ring per series (24 h, 8640
points) and the node publishes its account in its reflection. **Views** (`GET
/v1/admin/views[/{view}]?window=5m|15m|1h|24h&by=&scope=node|fleet`) are page
projections over them: `process`, `runtime`, `llm`, `tools`, and `sessions` from the
coordination store; fleet scope sums the fresh nodes' reflections. Beside them are the
console's page views (2026-11-09, `docs/2026-11-08-design-console-views.md`, the shapes in
`docs/console-handoff.md`): `views/home` and `views/attention` for the environment,
`view/overview` for an app, `view/overview` and `view/topology` for a session. A node's
reflection carries what the attention view reads: `stores` (every node pings the
coordination, ephemeral and artifact stores on its reflect tick: `{kind, backend,
reachable, since, errors, last_error?, checked_at}`), `circuits` (the model circuits not
closed, `{key, state, since}`, pushed by the breaker's state-change hook) and each
warning's `since`. On a SQLite coordination store it also carries `store_wait`, the store's
queue (`docs/read-write.md` §8): the call holding the store's lock and since when, the calls
waiting for it, the methods that waited longest (each its count and, for its wait for the lock,
its wait for the connection and its work, the sum and the largest), and the pool's waits for its
one connection. The store measures its calls by the node's clock under a lock of its own, never
the store's (`(*sqlite.Store).Contention`), and the root records the same totals as counters at
every sample: `arbor.store.calls`, `arbor.store.call.duration_seconds` (the work) and
`arbor.store.call.wait_seconds` (by `store.phase`, `mutex` or `connection`), by `store.method`.
Every node's reflection also carries `backlog` once its sweep finds any (`docs/read-write.md`
§4.3, §8): the outbox rows a stream binding has yet to append to its stream, as the sweep's own
read found them before its repump (rows older than the repump age, at most 500: `capped` when
the read was full), their count and the oldest's creation, and per session the same, the
sessions with the oldest rows first, at most 8 (`sessions_left_out` counts the rest); the read
is the coordination store's, every session's, so on a fleet every node reads the same rows.
And `followers`, how many follows its edge has open now by kind (`outbox`, `ledger`, `tail`),
counts only; and `books`, its activity books (`docs/2026-11-13-design-activity-assembler.md` §8, decision 8):
`held` and `bytes` (their estimates' sum) now, `evictions` and `oversized` (books over the whole
budget, served and not kept) since it started, and its `budget` in bytes (256 MB). **The streams of a session** (`GET /v1/admin/sessions/{id}/streams`, operators with
`admin:read`) set each stream binding's stream as the ephemeral store holds it (`length`,
`first`, `last`, and `expires_at`, the ephemeral store's `StreamExpiry`, a read of its own that no
tail makes, absent when it fails) beside its ledger: the binding's `position`, the position
`delivered` (the binding's when the row there is one the stream carries), its `backlog` (rows,
the oldest, the highest), the `ledger_highest` position it carries and `behind` when the
stream's last entry is below it; then the follows of the session open on this node, each its
kind, actor, cursor as last sent (a ledger follow's position, its one cursor), poll, open
time and reads, never who follows. The node keeps that registry in its edge
(`httpapi.Follows`): a follow enters it when its stream starts and leaves it when its handler
returns.

**Logs** for a session (`GET /v1/apps/{app}/sessions/{id}/logs?agent=&level=&after=&limit=`,
`?follow=true` for SSE `log` frames, a ledger reader's) come from the node's window,
with `source` `script`, `loop`, `runtime` or `node`; they are telemetry, not the
ledger. **Node events** (`GET /v1/admin/nodes/{id}/events`, `?follow=true`) are the
node's rolling window: `poll` (idle ticks coalesced), `claim`, `held`, `turn_start`,
`turn_final`, `hibernate`, `lease_lost` (`cause` `not_kept`, a renewal that answered
without the lease, or `lapsed`, given up at the margin), `evicted`, `sweep`, `pump`, `node_start`,
`node_stop`, `supervisor`, `watch_lost` and `watch_restored` (a store watch, `watch` `work` or
`evict`, ended under a live node and reopened; `attempts`), and `wake_residents` (the node
had every resident re-read its inbox: `cause` `watch_lost` on a poll tick while the work
watch is lost, `watch_restored` once it is back, `asked` from outside the node, a harness
that moved its clock; `residents`, how many), and `store_wait` (a call to a SQLite store that
waited for its lock at least `runtime.store_wait`, 250 ms: `method`, `waited`, and the
`holder` with how long it had `held`, read at the reflect tick and stamped when the call (a
run's last) began to wait), `pump_failed` (an append of an outbox row to its stream, or the
mark that it was delivered, failed on a binding: `session.id`, `agent.id` the stream's actor,
`position`, `stage` `append` or `mark`, and the error's `code`, never its text; the binding's
rows wait for the sweeper), and the tails' events, written by the edge through the node's window
(`runtime.Node.Event`), each with `session.id`, `agent.id` and the tail's `cursor` and never who
follows: `tail_healed` (a tail was sent from the durable outbox what its stream did not hold
past its cursor: `cursor` where the heal began, `count` the rows read from the store, sent or
hidden from the caller, `cause` `behind` (at the open, the cursor below the stream's first
entry), `empty` (at the open, the stream empty or gone) or `hole` (connected, an entry whose
`prev` is past the cursor)) and `tail_gap` (the store could not supply the rows between the
tail's `cursor` and `stream_first`, the entry the stream holds after them: the session's rows
left the kernel's tables while it was followed, archived or purged; the tail was sent a gap
frame). A work notice is a `notice` event (`outcome`:
`resident`, with the resident's `state` in the phase's words, `linger_started`,
`linger_joined`, `deferred_full`) in a window of its own beside the events,
`?window=notices`, so a run of notices never pushes another kind out of the events'.
Like `notice`, `wake_residents`, `store_wait` and `pump_failed` (one stream at one stage) events in a row are one, with `count`, `first` and
`last`; a run is written when an unlike event comes, when it spans ten seconds of the
clock, and at the node's stop. `GET /v1/admin/traces` (`arbor trace`), the session logs and
view/diagnostics read through the trace read. `GET /v1/admin/metrics` reads this
node's instruments now (`metrics`) and lists the stored metrics (`names: [{name, kind,
unit, dimensions}]`); `GET /v1/admin/metrics/series?name=&window=&step=&agg=&<dimension>=…`
(`arbor metrics series`) answers one metric's series, `{as_of, name, kind, unit, agg,
step_seconds, dimensions, series: [{dimensions, points: [[t, v]]}]}`: each step's
samples in `(end - step, end]`, a counter's rate or sum, a gauge's last or mean, a
histogram's p50, p95 or p99 from its buckets, filtered by equality on any of the
metric's dimensions (its series' attribute keys; an unknown one is `req.invalid`, an
unknown name `not_found.metric`). views/nodes' `process.series` is the component's: an
hour a minute a point per node.

**Not yet built**

- Spans for the claim, the receive and the commit.
- Trace propagation into the stores and tool calls; only the LLM HTTP calls inject.

### Test coverage

What each kind of test proves (`go test ./...` runs all but the Postgres ones;
`-tags integration` adds embedded Postgres and miniredis):

| Kind | Where | What it proves |
|---|---|---|
| Contract suites | `domain/coordtest` (a group per kernel interface), `catalogtest`, `directorytest`, `ephemeraltest`, `artifacttest`, each module's `storetest`, `telemetrytest` (the trace read, the metrics component) | Every store implementation behaves the same, failure modes included (`*test.RunFaults`); a difference is a bug in the abstraction |
| Stress | `domain/coordtest/stress` (§2.14) | The kernel's invariants hold under random interleavings, on every store |
| Unit | each package's `_test.go` | One rule, one use case or one handler against the in-memory stores and fakes |
| Property | `domain/*_prop_test.go`, `jsonmerge`, `jsonschema`, `loop/leaked_prop_test.go` | The pure rules over thousands of seeded random cases: model-config credential scoping, the caller's rules, merge patch, schema checks and coercion, the leak guard's stream/final parity (`ARBOR_PROPS_N`, `ARBOR_PROPS_SEED`) |
| Fault sweep | `tests/faults` (`faults_sweep_test.go`, `faults_archive_test.go`, `faults_reads_test.go`) | Each writing use case, archive and purge run with each store call it makes failing in turn (the kernel's, the catalog's, the directory's, the blob and ephemeral stores', a module's export and its `SessionDeleted`, the owed lifecycle calls' list and acknowledgment, the node's next sweep making what the command could not), then with each kernel call made under a done context: the store's error surfaces as retryable, nothing in between before and after is visible, the retry ends where a clean run does (the known gaps are listed in the test and in `docs/tasks.md`); each read the same way answers as with no fault or fails retryably |
| Runtime faults | `runtime/*_fault_test.go`, `store_faults_test.go`, `commit_failure_test.go` | The node under each kernel store call it makes failing, and made under a done context (`runtime/store_fault_test.go` holds the table of all 44 methods and where each is failed), lost notices, a down ephemeral or artifact store: no message lost or consumed twice, no actor left without a claim |
| Scenarios | `tests/scenarios` (`scenario_*_test.go`), run on memory, SQLite and (tagged) Postgres | Whole stories on a real node with the scripted model: parks, retry wakes and unpark; each cap action and its raise; invites, a concurrent redeem, revocation; delegation by header; the outbox rebuilt and followed; retention through the sweeper; a fork with both modules; a panic and its retry; a join under reports arriving apart; the SDK's actor behaviors; and two nodes on one Postgres continuing a crashed turn from code by digest |
| Floors | `tests/floors` (`floors_test.go`, `floors_matrix_test.go`; memory, SQLite, Postgres) | For every route in `httpapi.Routes()`, every method and every caller kind (operator, service, each role, a `ledger.read` role, an outsider, anonymous): the status class the route's declared access implies, and no step, recorded entry, state, definition, spend or other participant's entry in a non-ledger-reader's body |
| Chaos | `tests/chaos` | The chaos decorator over every store: a session's kernel rows fault that session's calls alone, and the stores' own suites pass through it unchanged |
| Seed end to end | `e2e_integration_test.go` | Every seed app's README scenario through HTTP on memory and on the real stores |
| Console | `web/src/**/*.test.ts`, `*.fixtures.test.ts` | The console's mappers over JSON captured from a real node (`web_fixtures_test.go` regenerates `testdata/views/` and fails when they drift from the server) |

## 8. The authoring surface

`docs/scripting.md` is the author's guide; this section says only how the SDK and the
script host sit on the model.

**The SDK** (`@arbor/sdk`, `sdk/src`, embedded in the binary) is functions and values.
`actor(name, {state, receive})` is the base: its `receive(ctx, batch)` runs once per
step over the batch, and what it returns is the projection. Its context is the kernel's
surface: `state` (committed with each step), `ledger` (`head`, `from`, `back`, read
with `for await`), `send(to, type, body, {at | in})`, `emit(type, body, {for})`,
`call(name, fn, {meter})` (a recorded call: on a replayed turn it returns the recorded
result without running `fn`), `spawn(definition, input, {name, summary, addresses,
wants, expose})` (`expose`: the child speaks to the clients on the stream of the
exposed root above it; a relay's default), `close(child)` (a child by address, handle or name, and its subtree; a closed
one is no error, any other address is refused), `subscribe(source, types)`, `setLabel`,
`self`, `parent`, `participants`,
`use(module).call(method, args, {id})` with `memory` and `artifacts` as sugar,
`llm.text`, `log`; and on each message `type`, `body`, `from`, `sender` (an actor, a
participant with its id and role, `{principal: 'participant', participant, role}`, or
outside), `via` for a delivery. `agent(name, {instructions, model, defaults,
state})` is the same definition core whose receive is the loop, with the builder
methods `.prompts`, `.tools` (selectors and progressive loading), `.tool` (a script
tool: `{name, description, params, needsApproval | {to}, runsOn: 'client', to,
timeout, handler}`), `.subagents`, `.wiretap`, `.heard`, `.labels`, `.wake`,
`.clientEvents`, `.context`, `.use`, `.participants` (the gate), `.instance`, `.skills`, `.docs`,
`.artifacts`, `.hooks` (`boot`, `beforeTurn`, `afterTurn`, `turn`, `report`,
`terminate`, `onModelFailure`). A hook's context adds `answer`, `spawn`, `wake`,
`terminate`, `setState`, `transition(phase)` (kept in the agent's state and shown in
its projection and the `agent.phase` facet), `cost`, `event`, `progress`, `approved`,
`needsApproval(reason, {to})`, `pending`, `completionToken`, `extract`, `outcome`,
`scratch`. `relay(name, {roles, messages, readers, writers, state})` is an actor whose
receive the SDK ships (§3.6), with `.hooks` (`boot`, `admit`, `audience`, `present`,
`onMessage`, `summary`) beside the actor's methods. `emit`'s `for` is a participant or
`{role}`, on an actor's context and a hook's alike. `bundle({app, roots, session, labels, vars, inputs, models, prompts, skills, uses,
peers, http, schedules})` discovers every definition from the roots and emits the
manifest; `session` is the session declaration (`{roles, partition, exposed}`). `skill`, `supervisor`, `clientTool`, `fromPrompt`,
`fromVar` and `extend` complete the surface. The SDK refuses a reserved tool name, a
top-level `artifacts` or `groups`, an undeclared model role and an undeclared artifact
kind at definition time.

**The script host** (`script/`, Sobek) runs a bundle in a fresh VM per activation:
`Date.now` reads the injected clock and `Math.random` the injected random source (a session's
seed's, `params.seed`, when it carries one: §2.12 "Intercepts");
`require('arbor:<module>')` links only during load, only the pinned imports; a
hook runs under a 30 s deadline; a tool handler's awaits interleave on the one VM with
each call's scope tracked. `activate(name, host)` yields an activation with
`instructions`, `receive`, `tools`, `callTool` (a tool's handler), `beforeTool` and
`afterTool` (its hooks, which the loop runs around the handler or around an answer in its
place); the host's sync `effect(kind, payload)` stages what a step commits (`emit`, `heard`, `replay`, `subscribe`,
`toolCost`, `event`, `hold`, `progress`, `extract`, `send`, `spawn`, `close`, `wake`,
`terminate`, `setState`, `transition`, `journalFirst`, `setLabel`) and the async
`call(op, args)` reaches the host operations (`record`, `ledger.head`, `ledger.read`,
`llm.text`, `loop`, `module.call`, `scratch.get | set | del`). An actor's recorded
calls replay from the unfinished turn read off its own ledger; a module call's id is
derived from the recorded call it runs inside, or the turn. An emit from a root or an
exposed child is an outbox row; an unexposed agent child's reply is its report. A
manifest-only bundle runs the same protocol with no hooks. The lifecycle is the
kernel's: the boot step commits `running`, a terminate commits `closing` then the
receive runs and commits `closed`.

**What a module may carry** (the module allow-list, built 2026-11-09, `script/allow.go`,
`sdk/src/modules/allow.ts`). A module attached to an agent (`.use()`, `.tool()` and every
agent method that attaches one) is a plain object the bundle builds, so what it may carry
is a positive list: its keys (`name`, `config`, `host`, `tools`, `extend`, `hooks`,
`delivers`, `refs`), a `host` from the fixed set the runtime reads (`wake`, `wiretap`,
`subagents`, `clientEvents`, `labels`, `context`, `supervisor`, `docs`, `artifacts`, `heard`,
`run`), hooks of the hook set (`boot`, `beforeTurn`, `afterTurn`, `turn`, `report`,
`terminate`, `onModelFailure`), each a function, and tools of the tool shape (`name`,
`description`, `params`, `output`, `before`, `needsApproval`, `annotations`, `runsOn`,
`to`, `timeout`, `retry`, `handler`, `after`). The SDK checks it at attach; the host
checks it again whenever a bundle loads (the build's evaluation and every activation), so
a module changed after its attach, or a bundle built against an SDK that did not check, is
refused too: `req.invalid`, a detail per module on `agents.<agent>.modules.<module>` with
code `allow_list`, naming the kind (`key`, `host`, `hook`, `tool key`) and the value. A
module stages only through `ctx`, and the host's `effect(kind, payload)` takes only the
kinds listed above (`script.EffectKinds`, the SDK's `EffectKind`, one list by test): any
other is refused with its kind named, so nothing reaches the journal or the model's items
but the SDK's own `journalFirst`. Left: a module declaring which of those kinds, state
keys and routes it stages, checked per module (the ctx a module's hooks get is the
agent's).

**The quality app.** Arbor ships one app of its own, written on this surface:
`apps/quality` (package `apps`, embedded in the binary), app `arbor-quality`, the grader and
the simulated user an eval run drives (`docs/2026-10-21-design-eval.md` §7, §9 E5, E6). It is the
quality module's machinery, not an authoring agent. `serve`, `node` and `dev watch` build
and publish it at boot beside their other apps (`cli`'s `bootConfig`, `cli/bootapps.go`;
`--no-quality-app` or `ARBOR_NO_QUALITY_APP=true` leaves it out); `arbor run` and
`arbortest.New` do not (a test asks with `arbor.WithAppSource(apps.Quality())` and
`App.Boot`). The boot publish is idempotent: an unchanged build reuses its release, and
`App.PutSettings` puts nothing when the stored settings already say the same, so a
restart mints no revision.

Arbor shipped a second app until 2026-10-25, the drafter (`arbor-drafter`: an agent
staging an app's changes from a chat, and a guided creator of new apps,
`docs/2026-10-07-design-drafter.md` §4.2, §7). It was removed with no replacement
(`docs/2026-10-25-design-agent-cli.md`): a coding agent in the app's repository makes the changes
through the CLI (`docs/agent.md`), and the console reviews them. An app may still watch
and mutate other apps from inside Arbor on the console module (§6 "Console") or
`arbor:node`; Arbor ships none.

## 9. The error model

One `domain.Error` for every failure: `Code` (hierarchical, dot-separated), `Reason`
(plain language), `Details` (a list; a validation detail carries `field` and a short
`code`), `Retryable` and a wrapped `Cause`. Errors are matched by code prefix
(`domain.HasCode`), never by string. Transport mapping happens only at the edge.

| Prefix | HTTP | Examples |
|---|---|---|
| `req.invalid` | 400 (`.unsupported_mime` 415, `.too_large` 413, `.method` 405) | `req.invalid.params` (one detail per field), `req.invalid.settings`, `req.invalid.partition`, `req.invalid.ingress` (an ingress's shape: name, target, weights, kind, an outbound target and its credential's reference; details per field), `req.invalid.successor` (a successor under `once`, or a link to a session that is not this one's to continue), `req.invalid.instance_key`, `req.invalid.module`, `req.invalid.artifact_content`, `req.invalid.artifact_too_large`, `req.invalid.overlay` (an overlay that names what the definition does not declare, §2.12), `req.invalid.intercepts` (a row that does not fit its cutpoint or the definition, §2.12 "Intercepts"), `req.invalid.archive` (an import's file that is no archive this node reads, or holds no head or no definition, §2.13 "Import") |
| `auth.unauthenticated` | 401 with `WWW-Authenticate: Bearer` | no or bad credentials on a route that needs them; an anonymous caller on a route that does not support anonymous callers (§4.1) |
| `auth.*` | 403 | `auth.forbidden` (a refusal by the partition claim carries a `partition_claim` detail, one by the app claim an `app_claim` detail, an operator route's refusal of an outside identity an `outside_identity` detail, §4.1), `auth.invite_expired` |
| `not_found.*` | 404 | `not_found.session`, `.agent`, `.instance`, `.route` (an API path no route serves), `.module`, `.definition`, `.build`, `.release`, `.revision`, `.label`, `.ingress`, `.root` (a root the chosen revision does not have, detail `root`), `.source`, `.app_settings`, `.price_sheet`, `.prompt`, `.prompt_tag`, `.note`, `.exchange`, `.identity`, `.invite`, `.schedule` (a schedule the latest release does not declare), `.quality_eval`, `.quality_case`, `.quality_benchmark`, `.quality_experiment`, `.quality_candidate`, `.quality_run`, `.quality_replay`, `.quality_probe`, `.quality_prefix`, `.quality_monitor`, `.quality_follow`, `.quality_match` (§3.4 "Quality") |
| `conflict.*` | 409 | `conflict.stale_epoch`, `.turn_final`, `.step_order`, `.invalid_transition`, `.agent_closed`, `.session_closing`, `.not_addressable`, `.tree_depth`, `.inbox_full`, `.cap_refused`, `.parked`, `.budget_exhausted`, `.inbox_refused` (a user message from a role the actor's inbox control refuses, details `role`, `reason`, `message`), `.duplicate`, `.duplicate_name`, `.stale_version`, `.store_retry`, `.stream_id`, `.participants_full`, `.participant_present`, `.session_principal`, `.no_pending_call`, `.artifact_version`, `.artifact_count`, `.invite_redeemed`, `.identity_revoked`, `.session_open`, `.partition_running`, `.partition_closed`, `.partition_continuing` (retryable: the partition is held for a successor about to open), `.partition_erasing` (retryable: the partition's erase is running; the detail `partition` names it) (the first three each naming the session in a `session_id` detail), `.partition_root` (a post to a root the running session's revision does not have, details `revision` and `root`), `.ingress_root` (an open through an ingress none of whose revisions has the root, exposed, details `ingress` and `root`), `.ingress_system` (deleting `latest`, or moving it off the label `latest`, off `http`, or giving it an outbound target), `.draft_pending` (`arbor release --ingress` while the app has a draft), `.successor_exists` (naming the successor in a `successor` detail), `.schedule_overridden` (a pause or resume the overrides document decides), `.quality_case_immutable` (a change of a case: an edit is a new case; its marks are the fields it changes), `.quality_experiment_changed` (another writer changed the experiment first), `.quality_experiment_concluded` (a change of a concluded experiment), `.quality_candidate_status` (a move its candidate's status does not have: a promote of one no run tried), `.quality_holdout_given` (a holdout run with no candidate left whose holdout is ungraded), `.quality_run_status` (a run's move its lifecycle does not have), `.quality_promote_draft` (a promote `from: tested` while the app has a draft pending: staging would replace it), `.quality_lease` (a follow's or a due grade's write by a node whose lease ran out), `.quality_undrained` (retryable: an archive or a purge of a session the monitors have not read through, or with a grade due), `.schema_outdated` (the node's boot on a database an older Arbor made: a table or column missing, extra or of another type than this binary creates, one detail per difference with `field` `<table>.<column>` and `code` `missing`, `extra` or `type`; the reason names the SQLite file or the Postgres database; the database is deleted, nothing migrates it; it now also names an index or a routine's signature that differs, `index <name> on <table>`, `routine <name>`) , `.procedures_outdated` (a database whose tables, indexes and signatures are this binary's but whose routine or view bodies are older: one detail per item, `field` `routine <name>` or `view <name>`, `code` `body`; the reason names the database and `arbor admin migrate`, which replaces them; a sibling of `.schema_outdated`, never a sub-code), `.archive_outdated` (a stored archive of another version of the format than this node reads, met when a session's archive is read; details `found` and `reads`; the session is purged) |
| `unavailable.*` | 503 | the store or the model out of reach (retryable), `unavailable.model_empty` (the model answered nothing three times in a row; the turn is retried), `unavailable.model_timeout` (a model call ran past `model.strategy.call_timeout`; the turn is retried), `unavailable.users`, `unavailable.fork`, `unavailable.import` (a node that reads no archives or resolves no builds), `unavailable.config`, `unavailable.intercept` (a `kernel:<fault>` row on a node not `--dev`), `unavailable.module` and `unavailable.tool_timeout` (an intercept's fault), `unavailable.schedules` (a node without the schedules routes), `unavailable.quality_run` (a run's start on a node built without the run's host), `unavailable.quality_feed` (a run of a simulated case on a node without the quality app's user, `--no-quality-app`) |
| `limit.*` | 429 (`limit.budget` 402) | `limit.budget` (a budget spent at the edge: the month's or a prepaid balance; never retryable), `limit.rate` (a request ceiling reached; retryable) |
| `internal.*` | 500 | `internal.request_invalid` (every candidate refused the request) |

The wire envelope on every interface is `{code, reason, details, retryable,
trace_id}`; `trace_id` is the request span's and never comes from domain; a cause is
never sent. The CLI maps the same categories to exit codes (§6).

