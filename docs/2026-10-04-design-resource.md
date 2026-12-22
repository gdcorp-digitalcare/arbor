# Resource modules: step 2 of the refactor

**Design · built · written by the owner with Claude sessions.**

> **Draft, 2026-10-04.** The design for the secondary tier of `docs/core-model.md`:
> what a resource module is, and memory as the first one. Written while step 1
> (the kernel, `docs/2026-10-04-design-kernel.md`) is being built. Names are proposals.

## 1. What a module is

A resource holds state that more than one writer can change. It is a module
compiled into the node. A bundle declares which modules its app uses; it cannot
ship one. A node that lacks a module a bundle declares refuses the publish.

A module has six faces. In Go:

```go
// Module is one resource compiled into the node.
type Module interface {
    Name() string // "memory", "artifacts"

    // To the catalog: check a bundle's declaration when it is published.
    Declare(decl json.RawMessage) (Declared, error)

    // To the kernel: the generic lifecycle.
    SessionClosed(ctx context.Context, s SessionRef) error
    SessionDeleted(ctx context.Context, s SessionRef) error
    // asOf is the time of the origin's ledger entry at at: what the module
    // copies is what it held then (zero: as it stands).
    SessionForked(ctx context.Context, from, to SessionRef, at int64, asOf time.Time) error

    // To behaviors: what one actor may call from a step.
    For(a ActorScope, d Declared) Capability

    // To the edge, to access, to the console.
    Routes() []Route
    Actions() []Action
    Views() []View

    // To the configuration: the module's section of an app's
    // configuration, nil for none (docs/configuration-model.md §6).
    Settings() *Settings
}

// Settings is a module's section (domain.SettingsSection): its name, its own
// tag, a pointer to its tagged struct, each path's words.
type Settings struct {
    Section string             // "coding": the first segment of its keys
    Tag     string             // the section's facts: "scope=env,live"
    Zero    any                // &coding.Config{}, an arbor tag on every field
    Docs    map[string]Doc     // "coding.repo.*.url": {Description, Example, Enum, Default}
}

// Capability is a module as one actor sees it.
type Capability interface {
    Tools() []Tool                // what a model may choose (agents)
    Methods() map[string]Method   // what a handler may call (ctx.<module>.<method>)
    Context(ctx context.Context) (string, error) // optional: text for an agent's window, e.g. an index
}
```

| Face | Rule |
|---|---|
| Lifecycle | The kernel calls it; a module that keeps nothing per session returns nil. On a fork the module decides: copy, reference or nothing. |
| Methods and tools | Every write takes the call's id and is idempotent on it, so a retried step is safe. A method is reached from a step as a recorded call. |
| Routes | Mounted under the app: `/v1/apps/{app}/m/{module}/…`. The edge resolves the caller and the scope (app, partition, session) and checks the route's action before the module runs, and the coarse scopes a route names beside it (`Route.Scopes`: a route that runs the node's own use cases on the caller's behalf, the evals module's promote asking for the draft's `settings:write`). A caller the action refuses reaches the module only when the module's own rule admits it (`Route.Admit`, asked by the edge and by `module.Serve` alike: the artifacts owner rule, below), and the module's operations then judge every item. |
| Actions | Names such as `memory.read`. A bundle grants actions to roles in one place. A route or method with no grant is closed. |
| Views | A name the console maps to a component built with it, or a schema the console renders generically. |
| Settings | The module's section of an app's configuration (added 2026-11-10, C2 of `docs/configuration-model.md`): a struct with an `arbor` tag on every field (`scope=env` for a key that binds the app to the environment's records, `live` where the module reads it live, `secret` for a credential, a reference only; `actor` for a key one actor may override, `actor.<name>.<section>.<path>`; `host` for a URL a capability's `{hosts}` narrows) and a description for every path. The registry collects the faces, the root composes them beside the kernel's sections (`catalog.ComposeSettings`; a section with an untagged field or an undescribed path fails the node's build, and `moduletest.Run` checks it), so the schema, its JSON Schema, the reference, the documents' checks and the draft answer for its keys. The module reads its own resolved for an actor with `module.SettingsOf[T](cfg, face, actor, session)`. A module with no configuration returns nil; `coding` is the first with one. |

Finer decisions are the bundle's. A module calls back into the bundle where it
needs one: a declaration may name a policy function, a pure function over the
caller, the action and the item, which the script host runs.

A module's storage is its own: an interface with a memory, a SQLite and a
Postgres implementation and a contract suite, as the kernel's stores have. It
may live in the same database; it is not part of the kernel's store interface.

## 2. Declaring and seeing a module

```ts
bundle({
  uses: {
    memory: { scopes: ['actor', 'subtree', 'session', 'partition'] },
    artifacts: { kinds: { sheet: { schema: SheetSchema } } },
  },
  roles: {
    player: { may: ['memory.read', 'artifacts.read', 'artifacts.write'] },
    gm: { may: ['memory.*', 'artifacts.*'] },
  },
});
```

- The pinned definition records what the app uses. `GET …/apps/{app}` lists it,
  and the console shows a tab per module.
- An actor gets `ctx.memory`, `ctx.artifacts` and so on only for modules its app
  declared. An agent also gets their tools.
- The kernel runs with no modules at all.

## 3. Memory: the first module

Notes are notes. Scope is a filter.

```go
type Note struct {
    App, Partition, Session string // where it lives; empty = wider
    Among       Among   // actor | definition | subtree | all | <group>
    Owner       string  // the actor, definition or subtree root it belongs to
    Key         string
    Description string  // one line, for an index
    Text        string
    By          string  // who wrote it: an actor, an operator, a participant
    CallID      string  // idempotency
    Version     int64
    UpdatedAt   time.Time
}
```

Two axes, as today, now on one store: how far it reaches (`session`, `partition`,
`app`) and among whom (`actor`, `definition`, `subtree`, `all`, or a named
group). An agent's private working memory is `session` and `actor`.

| Operation | Meaning |
|---|---|
| `write(key, text, { description, scope })` | Create or replace. Idempotent on the call id. |
| `read(key, { scope })` | One note |
| `list({ scope })` | The index: keys and descriptions the caller may see |
| `delete(key, { scope })` | Remove |

For an agent the module contributes the index to the context window and three
tools: `remember`, `recall`, `forget`. Today's `note_read`, `note_write` and
`note_delete` become the same three.

**What it replaces.** Working memory folded from `memory_*` events with an index
in the ephemeral store; note boards in the ephemeral store rebuilt from the
ledger; durable note rows in the kernel's store; three write paths; the fold
functions and the snapshot machinery that bounded them.

**Lifecycle.** Session deleted: session-scoped notes go. Session forked:
session-scoped notes are copied as of the fork; partition and app notes are
shared by reference.

**Curation.** Operators and participants write through the module's routes with the
same operations, so there is one path and one stamp of who wrote.

## 4. Artifacts and search

Artifacts become a module with the same faces. They are closest already: their
own index, versions, blobs, two doors. What changes: the store interface leaves
the kernel's; writes take the call id; the visibility dialect becomes granted
actions plus an optional policy function; pins become agent state. Search is a
facility of the artifacts module until something else needs it.

## 5. The outbound target

An exposed root's outbox reaches the outside through its stream (the
kernel's stream binding, made for exposed roots only,
`docs/2026-11-06-design-exposure.md` D3): the stream clients read. The outbound target
pushes the same stream to a receiver instead, so a
reply to a customer on SMS goes somewhere without a client following
thousands of streams (`docs/scenarios/support.md`, "Outbound is the missing
abstraction"). It is a module with storage of its own, not a kernel feature:
the kernel's binding still ends at the root's stream, and the module reads
that stream from a cursor of its own.

**Declaration.** The environment's, on an ingress (the draft writes it,
never the bundle; a bundle declaring `uses.outbound` is refused at publish;
`docs/2026-11-06-design-exposure.md` D5, built 2026-11-06 as X3):

```json
"ingresses": { "sms": { "kind": "http", "public": true, "target": { "kind": "label", "label": "latest" },
  "outbound": { "kind": "webhook", "url": "https://hooks.example/arbor", "credential": "secret:support-hook",
                "auth": "signature", "headers": { "X-Tenant": "acme" }, "types": ["reply"], "timeout": "10s" } } }
```

`kind` is `webhook` (built) or `sqs`, `kinesis`, `kafka` (accepted, refused at
use with `unavailable.outbound_kind`); `url`, `credential` and `headers` are
environment-only, the credential and a credential-looking header always a
reference (`secret:<ref>` or `${NAME}`, resolved at use; a literal is
refused, since every operator reads an ingress); `auth` is `signature`
(default) or `bearer`; `types` are the entry kinds pushed (empty: every
kind). The ingress `latest` pushes nothing. The publish warns of a webhook
on a private or loopback address and of a kind not built. A session opened
through an ingress with a target pins it, keyed by the ingress, on the root
the session talks to (one pin per session, by the root's actor id), as the
module's declaration (`uses.outbound`, `domain.OutboundDecl`), so the
kernel owes the module the session's lifecycle calls like any module's; a
node without the module refuses the open (`unavailable.capability`).

**Delivery** (`module/outbound`). One `POST` per entry, in position order:

```
POST <url>
Content-Type: application/json
Idempotency-Key: <session>:<ingress>:<pos>
X-Arbor-Signature: sha256=<hex HMAC-SHA256 of the body, keyed by the credential>   (auth signature)
Authorization: Bearer <credential>                                                 (auth bearer)
traceparent: …                                                                     (the attempt's span)
<the declared headers>

{"session": "…", "ingress": "sms", "app": "support", "pos": 42,
 "entry": {"kind": "reply", "agent": "front", "payload": {…}, "for": "…", "at": "…"}}
```

2xx advances the cursor. A 5xx, a 429, the network, the address guard or a
credential that does not resolve retries with a bounded exponential backoff
(1s doubling to 5m, on the node's clock): the cursor waits and nothing
overtakes it. Any other 4xx dead-letters the entry: the cursor moves past it,
the attempt log keeps it, the node's log warns. An entry addressed to no one
(For none) and a kind the target does not want move the cursor without a
request. Delivery is at least once: an entry delivered but not cursored (the
node died, the cursor's write failed) goes again under the same key, and the
receiver dedupes on it. A slow receiver whose cursor falls behind the
stream's bound (`OutboxMaxLen`, the stream's TTL, a flushed store) loses
nothing (defect pass Q6, 2026-11-08): when the stream's first entry
(`domain.StreamInfo.First`, the ephemeral store's signal, pinned by its
contract scenario `MaxLenTrimsAndStreamInfo`) is past the cursor, or the
stream is gone and the cursor closes, the module reads what the root's outbox
holds past the cursor from the kernel's store through the hook the root
hands it (`outbound.Ledger`: the root's `outboxLedger` over
`Bindings.OutsideSince`), delivers it in order up to the stream's first
entry, and follows the stream again from there. The ledger is read only
then; the stream stays the module's source. The request goes through the node's egress, the
transport and address guard arbor:http uses (`--http-allow`, the node's own
address refused; `arbor.WithHTTPTransport` and `WithHTTPResolver` serve
both). Telemetry: the span `arbor.outbound.deliver` (session and ingress
facets, linked to the entry's trace), `arbor.outbound.deliveries` by
`outbound.outcome` (delivered, retry, dead_letter) and
`arbor.outbound.latency_seconds`.

**The store.** `outbound_cursor`, one row per (session, ingress), the
ingress's name as the session's `arbor.ingress` carries it: the pinned
target, the position delivered through, the attempts on the entry that waits,
the last error, when the next attempt may go, delivered and dead-letter
counts, closing and done, and a lease (owner, until) so one node of a fleet
delivers it. `outbound_attempt`, the log of failed attempts (retries and dead
letters). Memory, SQLite and Postgres implementations on the node's handle,
one `storetest` contract suite.

**The lifecycle.** A session's cursors open before the kernel writes it
(`module.SessionOpener`, which session creation calls through the module
host), at position 0, so no entry is ever written that no cursor would
deliver; cursors whose session was then never created are dropped once old.
The module's loop runs with the node (`runtime.Deps.Services`): a pass over
the cursors this node holds, then a wait on their streams (an append wakes
it), a due retry, a session opening or closing, or a poll. `SessionClosed`
marks the cursors closing: they deliver what is left and, once the kernel
owes the root's stream nothing more (the pump's backlog), are done. Until
every cursor of a session is done, an archive or a purge of it is refused,
retryably (`conflict.outbound_undelivered`, a detail per target;
`module.SessionDrainer`, asked through the module host before either removes
anything), since both remove the stream a cursor reads and the cursor: a
webhook in backoff delays the archive rather than losing its entries
(2026-11-08, the review's §5.3). A target that never recovers keeps its
session closed, rows and all, until it does, or until an operator forces the
archive or the purge (`?force=true`, `--force`, P2 pass 2026-11-09): the
module drops what each cursor still owes (`module.SessionDropper`), a row on
the cursor's log saying so ("dropped: an operator forced …"), marks it done,
and the archive (which keeps the log) or the purge goes ahead. The retention
sweep never forces. `SessionDeleted` removes them; a fork pushes nothing; the archive keeps the
cursors and the log. Across a restart the cursor is where delivery resumes.
An operator reads it at `GET /v1/admin/sessions/{id}/outbound`, `arbor
admin session outbound --session <id>`, and on the console's session page.

**Run-time targets** (built 2026-11-07, `docs/2026-11-07-design-a2a.md` §5a): an edge
registers a receiver of one actor's stream while the session runs
(`Module.AddTarget`, `RemoveTarget`, `Targets`; the cursor's `Runtime` and
`Format`, the store's `Remove`): delivered as a pinned target is, from the
position it was registered at, its values literals never resolved as
references, its body the formatter's the root hands the module by name
(`Deps.Formats`; the A2A push's is the protocol's StreamResponse), done after
the entry the formatter calls final. An A2A push config is one.

**Left out.** SQS, Kinesis and Kafka; batching (one request per entry);
a per-receiver rate limit; `Retry-After`; a session opened at an instanced
root (its instances' streams open after the session), but for a run-time
target on an instance; catching up from the ledger while the
stream is gone and the cursor is not closing (it waits for the root's next
entry, whose stream then starts past the cursor).

## 6. Schedules

A schedule fires a post into an app on a clock: the morning brief, a nightly
recap, a reminder every fifteen minutes. It replaces a scheduler actor
re-arming a delayed self-send (`docs/scenarios/README.md`, "The partition"),
which lived in one session and died with it. A schedule belongs to the app
and its environment, never to a session: no session pins it, and it fires
against the app's routing as it stands, the way a client's post to a
partition does. It is a module with storage of its own, not a kernel
feature: the kernel only sees the post.

**Declaration.** The bundle's, by name: what each posts and where, never
when (`bundle({ schedules })`, `domain.Manifest.Schedules`; a bundle
declaring `uses.schedules` is refused at publish):

```ts
export default bundle({
  app: 'brief', roots: [desk], session: { partition: { by: 'customer', mode: 'one' }, exposed: [desk] },
  inputs: { customer: 'string' },
  schedules: {
    morning: { text: 'brief me', description: 'the morning brief', root: desk }, // a user message
    tick:    { kind: 'client_event', payload: { type: 'tick' }, root: desk, partition: 'ops' },
  },
});
```

A schedule posts a `text` (a `user_msg` with `{text}`) or a `payload` (an
object) with its `kind` (`user_msg`, the default, or `client_event`), posts
to `root` (required: a root of the bundle, exposed or internal: a schedule is
Arbor's own machinery, `docs/2026-11-06-design-exposure.md` D3, built 2026-11-06 as X4;
it replaced the gateway the schedule entered by) and, for a partitioned app,
posts to
`partition`: fixed in the declaration, or left to the environment. An app
with no partition posts to the app. Names match `^[a-z][a-z0-9_-]{0,31}$`.

**The setting.** The environment's, by name: `schedule.<name>`, every field
environment-only (`SchemaField.Home`, refused in a deploy's defaults), read
live (never from a revision's snapshot, so a pause takes effect at once):

```json
"schedules": { "morning": { "spec": "0 7 * * 1-5", "partition": "acme", "overlap": "skip", "paused": false, "ingress": "prod" } }
```

`spec` is a five-field cron expression (minute, hour, day of month, month,
day of week; lists, ranges, steps, month and day names, `7` for Sunday;
with both day fields restricted either matches, as cron has it; `@hourly`,
`@daily`, `@midnight`, `@weekly`, `@monthly`, `@yearly`, `@annually`) or
`every <duration>` in whole minutes, at least one, aligned to multiples of
the duration since the Unix epoch so every node computes the same ticks.
**The spec is evaluated in UTC.** A spec that does not parse, or never fires,
is refused with a detail on `schedule.<name>.spec` (`format.schedule`).
`partition` is set only when the declaration leaves it (`fixed` otherwise;
`unpartitioned` on an app with none). `overlap` is `skip` (the default) or
`allow`. `paused` computes the next run and fires nothing. A declared
schedule with no spec is simply not armed; the app's requirements
(`catalog.RequirementsOf`, `schedules`) show every declared schedule, armed
or not and why (no spec, no partition, a node without the module); a spec
with no partition and a setting for a schedule the release does not declare
are warnings, never a block. `ingress` is the ingress a firing goes through
(`ScheduleSettings.IngressOf`, default `latest`; `docs/2026-10-23-design-ingress.md` §3.7):
the publish blocks an armed schedule whose ingress does not exist, or yields
no revision with its root (`schedule.<name>.ingress`), so a schedule cannot
be armed onto nothing; the
schedules view reads it back (`ScheduleView.Ingress`).

**Firing** (`module/schedules`). The loop runs with the node
(`runtime.Deps.Services`); a pass reads every app's schedules
(`usecase.ScheduleSource`: the release the app's `latest` label runs, its
declarations against the live settings), arms each armed one's run (its next
tick from the spec, after now), disarms the rest, and fires every due tick:

1. it claims the tick (`Claim`, fenced on the tick: the run must still be due
   at it, and no other node's lease run past now), so one node of a fleet
   fires it;
2. under `skip` it asks whether the partition has a running session (not a
   fork); for an app with no partition, whether the session the schedule
   last reached still runs. If so the firing is dropped, recorded as
   `skipped` with that session, unless that session is this very tick's own
   (its external id is the tick's `FiringKey`: a node posted the tick and
   died before the record), which records `fired` with it, opened;
3. otherwise it posts, through the hook the root hands it
   (`schedules.Poster`, `usecase.FireSchedule`): `PostToPartition` as the
   app's own service identity (`domain.ScheduleIdentity`, subject
   `app:<app>`, as `arbor:node` acts, marked Internal: Arbor's own), through
   the schedule's ingress to its root, with the firing's trace context. Under
   `one` and `once` the post reaches the partition's running session or opens
   one (a successor it waits for, opened); under `many` every post opens a
   new session, so `allow` under `many` opens another beside a running one.
   An app with no partition is `many`: every firing opens a session of the
   app at its root and posts to it; a running session is reached at that
   root too, and a running session whose revision lacks the root refuses the
   firing (`conflict.partition_root`, recorded `failed`). The partition is
   the schedule's, whatever the session declaration's partition source (the
   schedule chose it, not a caller); the role map is not asked and a private
   ingress does not refuse it (the environment armed it);
4. it records the firing (`fired` with the session it reached or opened and
   whether it opened it; `failed` with the error) and moves the run to the
   spec's next tick after now.

A **missed tick** (the node was down, a pass came late) fires once on the
next pass, and the run moves to the next tick after now: the ticks missed in
between are not made up. A **paused** schedule's tick passes: the run moves
on, so the next run is always shown, and nothing is logged; resumed, it
fires at its next tick, not at once. A **failed** post is retried on the same
tick with a backoff (5 s doubling to 5 min, on the node's clock) while the
retry comes before the next tick and the failure is one a retry may cure (a
`req`, `auth`, `not_found` or `conflict` code that is not retryable waits for
the next tick); never a tight loop. A spec that changes moves the run to the
new spec's next tick; a schedule disarmed and armed again starts from its
next tick, never a stale one. A node that dies between its post and its
record leaves the tick claimed until its lease runs out; another node then
fires it again, and the post is idempotent on the firing (defect pass Q7,
2026-11-08): the firing's identity, `schedule:<name>:<tick>`
(`usecase.FiringKey`), is the external id of the session it opens and the id
of the message it posts, and the kernel's insert is idempotent on a message's
id within its session, so the second fire finds the first's session and
message and records `fired` with it. After its post a firing appends one ledger event to the
session it reached, outside any step, `schedule_fired {schedule, tick, seq}`
(`domain.LedgerEventScheduleFired`, 2026-11-11): which schedule the message at `seq` is a tick
of, since the post's poster is the app's own identity every schedule shares and the message's id,
which names the schedule, is on no ledger row. A failed append fails the firing, which is retried;
a firing made again appends the same fact again, and a reader keys it by `seq`. The wait between
passes is the timer's, in pieces of at most the poll (30 s; a pause or resume
wakes it at once), never a sleep: a tick is due by the node's clock.
Telemetry: the span `arbor.schedules.fire` (`bundle.app`, `module.name`,
`schedule.name`, `schedule.outcome`, `session.id` once known) and
`arbor.schedules.firings` by `schedule.outcome`, `schedule.name`,
`bundle.app`, `module.name`.

**The store.** `schedules_run`, one row per (app, schedule): the spec its
tick was computed from, the tick due next, the failed attempts at it and the
retry's time, the last firing (tick, time, outcome, session, error), and a
lease (owner, until). `schedules_firing`, the log of firings, each schedule
keeping its newest 50. Memory, SQLite and Postgres implementations on the
node's handle, one `storetest` contract suite (eight nodes claiming one tick:
one holds it).

**The operator.** `GET /v1/admin/apps/{app}/schedules` (`admin:read`): every
declared schedule with its declaration, its setting (and whose partition it
is), armed or why not, its next run (its retry when one is pending), its last
run and recent firings. `POST /v1/admin/apps/{app}/schedules/{name}/pause` and
`/resume` (`settings:write`) write `schedule.<name>.paused` in the
environment document through `PutAppSettings`, so the settings stay the one
source of truth (`conflict.schedule_overridden` when the overrides document
decides it; `not_found.schedule` for a schedule the release does not
declare); they answer the schedule as the listing reads it. `arbor schedules
list|pause|resume [--app] --env`, and the console's Schedules tab on the app
page.

**Left out.** A time zone per schedule (UTC only); seconds in a spec; jitter;
an `every` not aligned to the epoch (no "every 15 minutes from now"); a
firing's history beyond the newest 50 per schedule; making up missed ticks;
a schedule's own inputs or labels on the session it opens; a
module-side cap on how many sessions `allow` under `many` opens.

## 7. The quality module

An app's evals and their grades, and the offline work beside them: cases, benchmarks,
experiments with their candidates, runs with their replays, probes, and the console's
views (`docs/2026-11-08-design-eval-v2.md`; its first wave, the matcher and the grade, built
2026-11-08 on branch `e2a`; its second, the offline work, on branch `e2b`; its third, the
monitors, finding matches and the live views, on branch `e2c`). `docs/model.md` §3.4 "Quality" is the reference by face; this is the shape.

**Whose.** The operator's, not the app's: always on, never declared (a bundle's
`uses.quality` other than null is refused), its routes operator routes (`Needs:
operator`: the app scope with no declaration and no participant), its actions
`quality.read`, `quality.write`, `quality.run`. Its sessions, the replays it drives and
the grader's, are opened by the quality service identity (`domain.ServiceIdentity`,
Internal), labelled `quality.*`, of kind `replay` (never the app's traffic: out of the
listing, the stats, the spend and the outbound target), and purged unless kept. It keeps
nothing per session but the follow of a live session its monitors read (below), and the
one face it adds to the module interface is the follower's (`module.SessionFollower`):
a module no bundle declares that is told of every session about to be written and pins
itself on the ones it follows, so it hears them as a declared module does.

**The store** (`quality.Store`; memory, SQLite, Postgres, the contract suite in
`module/quality/storetest`), on the node's database handle: `quality_eval` (versioned),
`quality_grade` (one per moment of a session and source, keyed by eval, version, session,
the slice's start and the source), `quality_case` (its owner columns, an experiment or a benchmark),
`quality_benchmark`, `quality_experiment` (its candidates inside; writes compare-and-set on
`rev`), `quality_run` (its owner's kind and id columns), `quality_replay` (one per case ×
arm of a run), `quality_monitor`, `quality_follow` (a cursor per followed session, leased
to the node reading it), `quality_match` (one per monitor, eval, session and slice
start, due or decided, leased while it is graded) and `quality_counts` (per monitor per
hour). The prefixes are files in the node's blob store under the module's home,
named by their SHA-256, gone with the last case holding one.

**Evals and grades** (the first wave). An eval is a matcher (`module/quality/match`), its
checks (`module/quality/check`) and at most one judge; a grade its word on one moment. A
grade carries its **source**: `on_demand` (`POST /grades`), a run's (`run_kind`
experiment, holdout or benchmark), a probe's or a monitor's. An eval also carries its
reading of a revision: a `threshold` (0.7 by default) and a `readable_n` (10), the count a
mean needs before it is read. `GET /grades` pages them with the
aggregate, by revision, arm or source.

**Cases.** A case has exactly one owner, an experiment or a benchmark; keeping it into
another owner copies the row, the prefix shared by its hash, the copy's source the case.
It is immutable but for its marks: `holdout` (an experiment holds out its policy's share
of what is kept into it, by the case's id and the policy's seed; one case can be flipped)
and `regression` (a benchmark's case kept as the check of a fixed bug). A case made from a
session's slice takes the original's grades of it and, by default, the until of its
extent; a probe's point kept takes the original's first moment past the point that an eval
matches.

**Benchmarks.** The standing owner: a note, the every-revision flag (the flag; the run is
the operator's), two bands (good at or above 0.85, acceptable at or above 0.70, settable on
put). A benchmark's run has an arm per revision named, the latest's alone by default, and
no ranking; its score per revision is one scalar, the mean of every grade over the arm's
replays; its history is keyed by revision, each the newest run that scored it.

**Experiments.** A question, a base revision, numbered immutable candidates (`c1`, …;
proposed → run → dropped | promoted, a dropped one restored to where it was), its cases,
the gather (a saved find-matches query with its last run and a skipped set),
the deciding evals and the objective. A run replays the tuning cases under the base and
the candidates it names (none: every live one) and ranks them; the holdout run grades the
held-out cases once per candidate a run has tried; the conclusion promotes a candidate
(its overlay staged into the draft, from latest or tested, `settings:write` beside the
module's write) or abandons the experiment (every candidate left dropped).

**Runs.** One row for every owner, `owner: {kind, id}`: a probe, an experiment, a
benchmark. A replay per case × arm, grades per replay; at its start every arm's prompt
pointers resolve once and the app's eval versions are pinned (two runs measured with
different rulers say so). A replay is graded by every pinned eval whose matcher fires past
its point; the summary per arm is its score, per eval the mean, the count and `unfired`
(the cases whose original the eval matched and whose replay under the arm it did not),
its cost, and its rank under an objective. A grade never fails a run; a replay that could
not run does (the CLI's exit).

**Probes.** A probe is a run its probe owns (the probe's id the run's), one inline case
(a live session forked at a point), the arm `probe` (the change) and, when asked, the base
as its baseline; graded by every eval that fires, no opt-in. Keep makes the point a case of
an owner; formalize makes an experiment of it (the probe's revision its base, its change
`c1`, its point the first case, tuning, the evals that fired on its replay the deciding
ones by default).

**Monitors** (the third wave). A monitor is the app's binding of evals to live sessions: a
filter (ingress, revision, partition, labels), a sample (a rate and a ceiling of grades
an hour), its evals and a trigger (`on_match`, `after` a duration since the match,
`quiet` for a duration, `at_close`), on or off. A session opened while a monitor that is
on admits it (its revision, partition and ingress at the open) pins the module, and the
opening opens a **follow**: the module's cursor over that session. The module's node
service, under a lease like the schedules module's tick, reads each follow's session from
its cursor (the kernel's ledger by position: the ledger has no ephemeral stream of its own,
and the matcher reads every actor's rows), feeds each monitor's evals' matchers a row at a
time, and records a **match** for each completed slice whose labels hold the filter's
(the labels at the open, then each step's `arbor.labels`). Sampling comes after the
match, at grading time: the matcher runs on every admitted session, so the counters
(matched, clipped by the ceiling, sampled out by the rate, made due by a delayed trigger)
count what was found and what was let go; what was graded, and its cost, are the
monitor's grades, their source the monitor (two monitors grading one moment are two
grades). A match is a **due grade** until
its trigger's time: at once on the match, the match's moment plus the duration after it,
the newest row plus the duration when quiet (re-armed on each row), the close at close;
each says why. The same service leases the due grades whose time has come, so one node
grades each and a restart resumes them, and grades the moment as the ledger stands then
(live, or from its archive file), its source the monitor. A close pulls every due grade of
the session forward; an archive or a purge waits (the drain) until the follow is read
through and nothing of the session is due. A node that lost the matchers' state reads the
session again from its start; a match is written once by its key, so nothing counts twice.

**Finding matches.** `POST /evals/{eval}/matches` is the search over history (§4 of the
brief): a prefilter on the sessions' columns (a window of their creation, revision,
ingress, partition, labels, open or closed), then each surviving session read and matched
in Go, each hit a session, a slice and a preview, paged. An experiment's gather is this
query saved: running it leaves out the hits its cases hold and the ones skipped, and
records when it ran; a skip is remembered on the experiment; keeping a hit makes a case
of it (the slice, its prefix cut at its fork point, the tool calls its window records as
stubs answering from the record, its source the hit).

**Views.** The console's projections are the module's routes under `view/`
(`experiments`, `experiments/{id}`, `…/candidates`, `…/cases`, `benchmarks`,
`benchmarks/{name}`, `runs/{run}`, `runs/{run}/{case}/{arm}`, `probes`; and the live
side's: `view` itself, the hub, read at `view/quality`; `evals`, `evals/{eval}`,
`monitors`, `monitors/{id}`, `sessions/{id}`, `ingresses/{name}`), beside the
entity collections, read by the console at the app level (`GET
/v1/admin/apps/{app}/view/quality/…`: the edge serves any module's route `view/{rest}`
there, `docs/2026-11-08-design-console-views.md` §4.1). They follow its §1: paged lists, cost on
everything, a mean with its count (`{mean, n}`). Each is a higher-order function composing the module's own
queries (an experiment, the experiments, a benchmark, the benchmarks, an owner's runs with
their summaries, an owner's cases, the latest revision) and merging them into the view's
shape (`view.go`); the handlers call the composed view, and no store gathers or merges.

**The host** (`quality.Host`, the root's `qualityHost` in `quality_module.go`): the fork,
import, open, feed, post, terminate, read, compare, archive, purge, resolve, revision,
newest, live (the revisions the ingresses target) and promote use cases, as the quality
service; beside it the sessions' read (`quality.Sessions`, the root's `qualitySessions`:
a session's ledger by position, its actors, the session listing finding matches
prefilters on). **The app** (`apps/quality`, `arbor-quality`):
the `grader` an eval's judge names by default, and the `user` a simulated feed plays.

**Not built** (`docs/2026-11-08-design-eval-v2.md` §9, §10): shadows, the traffic reading as an
entity of its own, a tuner agent; a monitor turned on does not reach back to the sessions
already open.

### 7.1 The first design, as built 2026-10-21 to 2026-10-22 (retired 2026-11-08)

Kept for the record and the references to it (`docs/history.md`, `docs/2026-10-21-design-eval.md`):
the module was then the evals module, with sets, variants, a run's judges (rubric and
preference), a case's checks and trials. None of it is in the code; §7 above is.

The cases, sets, variants, runs and results an operator keeps per app
(`docs/2026-10-21-design-eval.md` §4, §8; task E1, built 2026-10-21), the prefixes the
cases start from, and the run that executes them (§6; task E2, built
2026-10-21) with the probe and `arbor eval`. The checks are
`module/evals/check` (E3); the console (E4, built 2026-10-21) is "The
console" below; the judges (E5, built 2026-10-22) are "The judges"; the
simulated user (E6, built 2026-10-22) is "The simulated user"; the run
rules the tuner needs and the promote action (E8, built 2026-10-22; the
tuner agent follows) are "Tuning" and "Promote"; this section is the
module, its store, its run, its routes and the console's pages over them.

**The operator's, not the app's.** The module is always on: no bundle
declares it (`Declare` takes null and pins nothing; anything else under
`uses.evals` is refused at publish), and its routes are operator routes. A
route's `Needs` is `operator` (`domain.ModuleNeedsOperator`): the edge
resolves the app scope as for `app`, but asks for no declaration (an app
that never named the module is reached; an app the node lacks is
`not_found.app`) and resolves no participant, so only an operator or the
service audience holds its actions. The partition claim holds: a caller
bound to a partition stands outside the app.

| Face | What |
|---|---|
| lifecycle | none: every call a no-op, the export `{}`. A prefix is a file, not a session: a purge of the session a case was cut from leaves the case whole |
| methods and tools | none |
| routes | below, under `/v1/apps/{app}/m/evals` |
| actions | `evals.read`, `evals.write`, `evals.run`, each an operator's |
| views | `runs`: a list of the app's runs (`/runs`: id, label, purpose, status, created_at) |
| service | `Module.Run`, one of the node's services: the runs started on the node, and those it was running when it stopped |

**The entities** (the brief's §4). A **case** is immutable: an edit is a new
case. It holds an origin (a fresh start, with an optional partition, or a
prefix by its digest, with the session and position it was cut at), its
intercepts (`domain.Intercept` rows, checked for shape: a cutpoint that
parses, a mode; against the definition by the run, which knows the variant
it runs under), a scenario note, a seed, a feed (`recorded`, the default
for a prefix; `given`, with its items, the default with items; `simulated`,
with a persona, a goal, a turn limit and a participant, its items posted
first: "The simulated user"),
an until (`steps` with a count; `reply` and `turn` with an optional backstop
count; `rest`, `close`, `none`; the default `reply`), its checks, opaque
JSON objects here (the check package's shape), and its rubric, what the
rubric judge scores its cells against over the run's. A **set** is a named,
ordered list of the app's cases, replaced whole, with its held-out part
(`holdout`: cases the list holds, each once, `holdout[i]`; "Tuning"); a
case a set lists is not deleted (`conflict.evals_case_in_set`). A
**variant** is a base (a revision or a label, at most one; neither is the
revision the label `latest` names) and an overlay (`domain.Overlay`, checked for shape;
against the base at the fork; its keys the configuration's, under `actor.`,
`prompt.`, `tool.` and `var.`); its name is the app's once; `promoted: {at,
by, from}` is written by the promote action ("Promote"). A **run** is
written `planned`: a set's list copied (without its held-out part, or that
part alone for a `holdout` run), or a list of cases, every case and variant
the app's, the baseline one of the variants (the only one by default), the
purpose (`regression` by default; a `probe` is one case under one variant;
an `ab` takes a fraction), the policy (with `repeat`, "Tuning"), the judge
it names, if any (`judge: {name, rubric?}`, "The judges"), the
objective it ranks its variants by, if any, its `space` (the keys or key
prefixes the tuner may patch, each under the overlay's prefixes, else
`req.invalid.params` field `space`; stored and shown, consumed by no one
until the tuner agent, E7), and from its start its `resolutions`; it
moves by `UpdateRun` along the brief's §6 (`planned → running | failed`,
`running → judging | done | failed`, `judging → done | failed`;
`conflict.evals_run_status` otherwise, or when it is not in the status the
caller expects). A **result** is one per cell (run, case, variant),
upserted; a judged cell's carries the judge's score (`scores`), a repeated
cell's its repeats ("Tuning").

**The prefix.** A case made from `origin: {session, at}` (`at` a ledger
position that ends a write; 0 the session's head, recorded) captures its
prefix through the hook the root hands the module (`evals.Archiver`, the
root's `evalsArchiver` over `usecase.ArchiveFile`, the operator's download):
the session's archive file cut at `at`, put in the node's `ArtifactStore`
under the module's home for the app (`evals.Home`: `evals~<app>~prefixes`,
which no session id can be), named by its content digest (`evals.Digest`,
the SHA-256 of the bytes; the blob's ref `art_<digest>`). A second case cut
at the same session and position reuses the file without archiving again
(`Store.CaseAt`), and two cases whose files are the same bytes share one. A
case may also name a prefix the app holds (`origin: {prefix}`). The file's
count is derived from the cases (`Store.CasesWithPrefix`): the file goes with
the last case holding it. A capture that fails writes no case; a delete whose
file removal fails keeps the case deleted and logs the file, which stays
until the next case cut there is deleted.

**The run** (the brief's §6). The one aggregate with a lifecycle. Starting a
planned run (`POST /runs/{id}/start`) moves it to `running` (with
`started_by`, `started_at` and `node`, the node's id), resolves every
variant's prompt pointers once (`Host.Resolve(ctx, app, base, overlay)`,
the root's over `usecase.CreateSession.ResolvePrompts`: the base's document
with the overlay over it, through the one path a session's creation takes)
into `Run.Resolutions`, keyed `<variant>.prompt.<id>`
(`evals.ResolutionKey`) as `{text, from, version}` (an inline text resolves
nothing, so it has no entry; the summary carries them too), and hands it to a
goroutine of the module's; `Module.Run`, the module's loop and one of the
node's services, owns them all, and on boot resumes the runs whose `node` is
its own. The run drives the node through a hook the root hands it,
`evals.Host` (the root's `evalsHost` in `evals_module.go`, bound once the
use cases are built, as the schedules module's poster is): `Fork`
(`usecase.ForkSession` as a trial), `Import` (`usecase.ImportSession` of a
prefix as a trial), `Open` (`usecase.CreateSession` of kind trial), `Feed`
(`usecase.FeedReplay`), `Post` (a given item, as the participant it names,
delegated), `Terminate`, `Snapshot` (`usecase.ReadSnapshot`, live or from
the archive file, and `usecase.AtRest`), `Wait` (a read every 100ms until a
predicate holds), `Compare` (`usecase.CompareSessions`, each side from its
own point, `CompareQuery.FromB`), `Archive`, `Purge` and `Apps`. Every call
acts as the evals service identity (`arbor.EvalsIdentity()`: a service
reaches, posts to and terminates every actor of a trial, and a resumed run
has no one's token); who started the run is its `started_by`.

The cells are the cases × the variants, run up to `policy.parallel` at once
(default 4), a case's baseline cell first, so its other cells compare with
it and read its state hash. A cell's trial is the case's prefix imported (a
probe's live session forked; a fresh open for a fresh case), on the
variant's base with its overlay and the run's resolutions of its pointers
(`TrialSpec.Resolutions`: the trial pins them and never resolves the
pointer again, so a tag moved mid-run changes no cell), the case's
intercepts, seed and scenario,
the until's step cap behind it (`steps: N`; for `reply` and `turn` the
case's own or `policy.backstop`, default 8), labelled `evals.run`,
`evals.case`, `evals.variant` (a trial carries these marks undeclared,
`domain.HarnessLabel`; a fork carries none). Its point is where its checks
and compare read from: the fork's position, the last row an import wrote, 0
for a fresh open. A fresh open is the explicit open (`docs/2026-10-23-design-ingress.md`
§3.8): it names its revision and the root it opens at (`TrialSpec.Root`; the
first root the revision exposes for none, an internal one too, since the
evals host is Arbor's own machinery, `docs/2026-11-06-design-exposure.md` D3, built
2026-11-06 as X4), carries no `arbor.ingress` and so counts in no stats by
ingress. It is fed (`recorded`: the fork's origin's later inputs,
one at a time at rest, while an import's record ends at its point; `given`:
the items posted in order, each at rest; `simulated`: its items as a given
feed's, then the conversation of "The simulated user") and waited on to its
until:

| until | met when |
|---|---|
| `steps: N` | an actor is parked by the cap (`until: reached`) |
| `reply` | the subject (the entry root) recorded a reply past the point and it went out: a step at or after the one recording it sent a `reply` or ended the turn |
| `turn` | the subject's step past the point ended its turn |
| `rest` | the trial is at rest with its feed spent (a simulated feed's once its user is done or at its limit) |
| `close` | the trial closed |
| `none` | never: the trial is scored when it closes (`until: none`) |

The cap parking an actor is `until: reached` whatever the kind; another park
ends the cell `parked: <reason>: <error>`; a trial closed first is `until:
closed`; a trial at rest with nothing to feed short of its until ends
`at_rest`. The trial is then terminated (the ordinary terminate, unless it
closed), read, checked (`check.SideOf` from its point, `check.Evaluate`
against the baseline cell's side), compared with the baseline cell (the
rows, those that differ, the first, the count by slot), its excerpt kept
(what the subject said past the point, its calls with their arguments, the
state hash it left, intercept marks) with its meter past the point, and
archived; once every cell of its case is scored its trials are purged unless
`policy.keep` (a purged result keeps `session: ""` and its excerpt). A
cell's result is written `state: running` with its session, its point and
the given items fed as soon as the trial stands, `done` once scored, so a
node that boots again goes on with the same trial. A cell that cannot start
(the prefix gone, `conflict.fork_incompatible`, `not_found.build`, a check
that does not parse) is a result with `failed` and the error as its
`end_reason`; under `policy.fail_fast` it fails the run, and the run's
trials go. When every cell is scored the run is `done`, or `judging` when
it names a judge ("The judges") and `done` once its cells are judged, with
its summary, written as the cells come in and as they are judged: the
cells and those done; per variant its cells, done, the checks passed,
failed and not applicable (a repeated cell's aggregate verdicts, one per
check), the `pass_rate` (the check verdicts that passed over those that
passed or failed, every repeat's; a verdict not applicable counts neither
way, 0 with none), the cells that failed, the cost (its judges' included,
`judge_micros` their part), the `cost_spread` (the least and the most one
of its trials cost), the mean `score` of its scored cells and the cells
`preferred` over the baseline, the steps, and under an objective its
`objective`, `rank` and `below_floor` ("Tuning"); per cell its verdicts'
counts, its compare, its until and its end; `ranked`, the variants best
first, under an objective. Cancelling
(`POST /runs/{id}/cancel`) fails a planned, running or judging run
(`error: cancelled`) at once, stops its cells and its judges and lets
their trials go (terminated, purged; a running cell's result `failed`,
`cancelled`; an unanswered score's `error: cancelled`); its
summary keeps the cells scored before the cancel, one scored as the cancel
lands included, and counts a cancelled cell in no total.
`DELETE /runs/{id}` drops an ended run's kept trials, its judges' too (its
results stay, each with no session).

**The judges** (the brief's §7; task E5, built 2026-10-22). A run names its
judge, `judge: {name, rubric?}`: `rubric` (a score from 1 to 5 against a
rubric) or `preference` (A or B), the two Arbor ships, or the name of a
root agent of the run's own app, answering the same way. Planning refuses
(`req.invalid`): no name, a name that is neither shipped nor a root of the
app's latest revision (`Host.Roots`), `judge.name`; the preference judge in
a run of one variant (it needs a baseline and another), `judge.name`; the
rubric judge with no rubric from the run and none from a case of it,
`judge.rubric`. The shipped judges are two roots of one app, the evals
app `arbor-evals` (`apps/evals`, `apps.Evals()`), embedded and published at
boot, the one app Arbor ships (`--no-evals-app`, or `ARBOR_NO_EVALS_APP=true`,
leaves it out): `rubric` and `preference` (its third root, `user`, is "The
simulated user"), on the `evals` model role (unmapped, the node's
`--model`), its sessions the operators' and the platform's, $0.50 each. Each judge has
one tool, `score`, whose `params` are the answer (`{score: 1..5, reason}`,
`{preference: "a" | "b", reason}`) and whose handler answers `{ok: true}`;
its instructions say to call it exactly once and then reply in a sentence.

Once every cell has a result the run moves `running → judging` and judges
each cell that was scored (a cell that could not run is not; for the
preference judge the baseline cell is the reference, not judged), up to
`policy.parallel` at once: a trial of the judge's app (`arbor-evals`, or the
run's for an app's own judge) opened fresh as the evals service
(`Host.Open`, kind trial, the step cap behind it the backstop) through the
shipped judge's own root (`rubric` or `preference`; an app's own judge at its root of the judge's name), labelled
`evals.run`, `evals.case`, `evals.variant` and `evals.role: judge` (so a
trial listing tells the judges' trials from the cells'), and fed one
message to the judge's root (`Host.Post`): the rubric (the case's own, else
the run's), the case's name and scenario, and the cell's result as the
judge reads it (what the subject said, its calls with their arguments, how
it ended if not by its until); for the preference judge the cell and its
case's baseline cell as `A:` and `B:`, in an order the run draws from its
`domain.Random` and records (`a`), so the answer maps back. It is waited on
until the judge's root has stepped and the trial is at rest (or an actor
parks, or it closes), terminated, read, archived and purged unless
`policy.keep`. The answer is the arguments of the judge root's first
`score` call in the trial's ledger (the calls slot, as compare and the
checks read it): a recorded call, so its shape is the tool's schema and the
run never parses prose. The cell's result gains `scores`: `{judge, score?,
preference?, a?, reason, session?, cost_micros, error?}`, the preference
mapped back to `baseline` or `cell`, the session the judge's trial while it
stands (written as soon as it is fed, so a node that boots again resumes a
judging run on the same trials) or is kept, the cost its trial's meter. A
judge's trial that cannot be opened or fed, or that answers no `score`
call, or one out of shape, leaves the score with an `error` and never fails
the run. Then `judging → done`. A probe may name a judge too (not the
preference judge: a probe has no baseline); its result carries the score,
and a case saved from it keeps the rubric it was judged by. `PurposeJudge`
is gone: a judge is the run's field, not its purpose.

**The simulated user** (the brief's §3 item 7; task E6, built 2026-10-22).
When the variant changes the agent's reply, the origin's recorded next
message no longer fits, so a case may put an agent in the participant's
seat: `feed: {kind: simulated, persona, goal, turns?, participant?,
items?}`. The persona and the goal are texts of at most 4 KiB each
(`feed.persona`, `feed.goal`); `turns` is the user's message limit, 6 by
default and at most 20 (`feed.turns`); `participant` is the seat its
messages are posted from, as a given item's is (absent, the service posts to
the root the trial was opened at, its `EntryAgent`); none of the four is another feed's. Planning refuses a
simulated case with `unavailable.evals_feed` only on a node without the
evals app's `user` root (`Host.Roots`: the app left out by
`--no-evals-app`) or without a host. Once the cell's trial stands and its
items are fed (as a given feed's), the run opens a **user trial**, a fresh
trial of `arbor-evals` as the evals service (`Host.Open`), opened through
at its `user` root (`TrialSpec.Root`, `evals.UserRoot`), labelled
`evals.run`, `evals.case`, `evals.variant` and `evals.role: user`, its step
cap the backstop per message the limit allows, and posts it one message:

```
Persona: Ann, a busy nurse who writes short messages

Goal: learn when order A1 ships

Situation: the parcel is a gift

The conversation so far:
You: hi, it is about A1
Agent: Your order A1 ships Monday.

Write your next message to the agent.
```

(the case's scenario as the situation; the last eight lines of the
subject's conversation, read from the trial's ledger, the user messages its
entry root was posted and its replies, so a prefix's last exchanges are
there too; "The conversation has not started" when it has not). Then the
run relays. **The user's move**: the user trial is waited on until it is at
rest past the last message it was told (or closes, or an actor parks); its
replies since are posted to the cell's trial as one given item (`Host.Post`,
`user_msg`, from the participant), counted in the result's `fed`. **The
subject's move**: the cell's trial is waited on until it is at rest or meets
its until; what its entry root said since the last user message is posted to
the user. The conversation ends when the user calls its one tool, `done`
(`{outcome: met | given_up, reason}`, read from the user trial's ledger as a
judge's `score` is, so never parsed from prose), when the subject has
answered the last message the limit allows, or when the case's until
is met first. The case's until keeps its meaning: `rest` is met when the
trial is at rest with the feed spent, so after `done` or the limit; `steps:
N` is the cap behind everything; `reply` and `turn` end the cell at the
subject's first reply or turn, as they do with any feed; `close` and `none`
as ever. A user trial that breaks, parks, closes, answers nothing or calls
`done` out of shape ends the feed with `end_reason: simulated: <error>`, and
the cell is still checked, compared and judged. The user trial is then
terminated, read for its meter, archived, and purged unless `policy.keep`.
The cell's result gains `simulated: {session?, turns, outcome: met |
given_up | limit | until | error, reason?, cost_micros}` (`session` while it
runs or is kept), and the summary `user_micros` per variant, inside
`cost_micros`. The user's messages are given items in every reader's eyes:
the subject consumed them, and compare shows them as consumed lines. Every
move is derived from the two trials' ledgers (how many messages the user
was told, what it said since the last, what the subject said since the
last user message), with `fed` and `simulated.turns` written as each
message is posted, so a node that boots again resumes a conversation on the
same user trial; a cancel, a cell that breaks and `DELETE /runs/{id}` let
the user trial go with the cell's. A probe takes no simulated user: a probe
is one reply.

**Chaos** (the brief's §10; task E9, built 2026-10-22). A run whose cases
are ordinary and whose intercepts are the experiment: `fuzz` and `fault`
on the tool, model, module and http cutpoints, and the kernel's own,
`kernel:commit`, `kernel:lease`, `kernel:ephemeral` and `kernel:artifact`
(mode `fault` only), each with the schedule every fault row has (`after:
n` from the n-th call on, `every: n` each n-th, both: from the n-th, the
multiples; counted per actor; the seed plays no part). The kernel rows are
a development node's (`--dev`): there the node runs on its stores through
a decorator in the root package (`chaos.go`, `arbor.Chaos`, `App.Chaos`),
and the fork, import and create use cases arm a trial's kernel rows with
it (`domain.KernelFaults`) before the trial is written, so its first step
is already under them; anywhere else the use cases hold none and a kernel
row is refused `unavailable.intercept`, saying `--dev` (a run's cell that
cannot run says so). The decorator applies a session's rows to that
session's calls alone, counted per actor, and is a no-op for every other
session (the kernel's, the ephemeral and the artifact stores' contract
suites pass through it unchanged on memory, SQLite and Postgres). Each
fault is one the in-memory stores model and the kernel is proven to
survive (`runtime/*_fault_test.go`): `commit` refuses the actor's k-th
step commit, unavailable and retryable, applying nothing (the turn crashes
and is retried in the next epoch from its committed steps; its own crash
marker records the lost turn, `turn_crashed` with reason `crash`, as for any
commit the store refused); `lease` lets the actor's lease go in the store
as its k-th step commits, as one that lapsed, and refuses the commit
`conflict.stale_epoch` as the fence does (the next claim takes the actor
over at once, no TTL to wait out, and resumes); `ephemeral` fails the
session's ephemeral calls, unavailable (counted by the key's agent: no
deltas, nothing pumped, the context rebuilt from the steps, the commits
untouched); `artifact` fails the session's artifact writes, `Put` and
`SetDescription`, unavailable (counted by a `Put`'s creator: the
exchanges go unrecorded, a large tool result keeps its preview; reads,
deletes and the artifacts module's documents, which live under its homes,
are untouched). The kernel's own record of a fault, a crash marker or a
park, is neither counted nor refused, so the ledger always says what
happened. The rows go when the session closes or is purged; they live in
the node's process, so a node that restarts forgets them. Under one seed
and one table two trials fault at the same calls, so a failure a draw
found is a case the next day. `arbor session fork`, `arbor eval probe` and
`arbor eval case add` take a fault's schedule inline: `--intercept
kernel:commit=fault,after:3[,every:n]`.

The checks say what must still hold (`module/evals/check`): `recovered`
(a slot of its own) passes when the actor named, or the subject, faulted
past the point (a step carrying the kernel's record of it, a
`turn_crashed` or a `park`) and a final step that parks nothing came at or
after the last one; it fails when none came, and when the actor never
faulted (nothing was recovered from); `not` reads "never faulted". `sent`
takes `once`: no two of the entries it names (by its kind, audience and
match, or all) alike, the same entry, kind, target or audience and
canonical payload: nothing was sent twice. The cost under a cap is the
meter's (`{"slot": "meter", "counter": "cost_micros", "max": …}`), and
"the session closed with an outcome" is a `sent` check
(`{"slot": "sent", "kind": "outcome", "match": "/^succeeded$/"}`): the
outcome is the outbox event of the trial's `EntryAgent`, the store's at the close
included. A reply until stops a trial at the model's recorded answer
once it has gone out: the loop commits the answer a step before the
turn's final step that sends it, and a commit refused between the two
resumes the turn in its next epoch, which sends the reply its crashed
epoch journaled; the run waits for that send (or the turn's end), so a
chaos case that checks what was sent can run until `reply`.

Left out of chaos: a kernel fault on a node not `--dev`; the rows
surviving a restart of the node; the faults beyond the four (a claim or a
renewal that fails, lost work notices: the memory store's `FailNext` and
`DropWorkNotices` model them, but the kernel's answer to them is a
poll's delay, which no check can see); a fault on the resource modules'
own stores; a record of a commit refused or a lease lost at a turn's
first step (nothing of the turn stood, so the kernel starts it again and
the ledger says nothing: `recovered` reads it as never faulted); planning
a chaos run from the console.

**Tuning** (the brief's §10 "Tuning"; task E8, built 2026-10-22). The
three rules a tuner needs from the run; the tuner agent that walks the
knobs with them follows. **Repeat**: `policy.repeat` (0 or 1 once, at most
20, `policy.repeat`) runs each cell that many times, one repeat after the
other in the cell's slot of the parallelism, every variant's cells the
baseline's too (it is ranked like any other, and one baseline trial
against N of a candidate's would compare a sample with a distribution).
Each repeat is a trial of its own under its own seed, the case's seed (0
when it names none) plus the repeat's index, so a run under the same seed
reproduces each repeat exactly where the model is recorded or answered;
it is labelled `evals.repeat` beside the run's marks, and judged by a
trial of its own (the preference judge against the baseline cell's same
repeat). A cell run once is as it was: no repeats, the case's seed as it
is. A result stays one per cell: `repeats: [{index, seed, session?,
point?, verdicts, scores?, simulated?, excerpt, meter, until, end_reason,
failed?}]`, each written once scored, and `repeat`, the index of the one
in flight, whose trial `session`, `point`, `fed` and `simulated` name, so a
node that boots again goes on with it. Once every repeat is in, the
cell's own fields are their aggregate: its `verdicts` one per check
(`pass` when it passed in every repeat, `fail` when it failed in any, `na`
otherwise; `passed` of `repeats`, the step and reason the first failing
repeat's), its `scores` the mean score (to two places; the preference most
repeats chose, a tie the baseline's; the judges' cost summed), its `meter`
the sum with `cost_spread: {min, max}` beside it, and its `session`,
`point`, `excerpt`, `compare` (the first repeat's against the baseline's
first), `until`, `end_reason` and `simulated` the first repeat's; a state
check against the baseline reads the baseline's first repeat. A repeat
that cannot start or breaks fails its cell (its end the error), the
repeats after it not run. Every repeat's trial, its user's and its
judge's are purged with its case's others, as a cell's are, and let go by
a cancel or `DELETE /runs/{id}`. **Hold out**: a set's `holdout` cases are
left out of a run of the set, and a run with `holdout: true` runs only
them, the candidate's one scoring (refused without a set, `holdout`, or of
a set that holds none out; a run of a set holding every case out refused, `set`, unless it is a holdout run);
the run records the list it ran. **An objective**: `objective:
{pass_weight, score_weight, cost_weight, pass_floor?, score_floor?}`, each
from 0 to 1 (`objective.<field>`), ranks the summary's variants by
`pass_weight × pass_rate + score_weight × score/5 − cost_weight × cost /
the costliest variant's cost` (the score 0 when no judge ran, the cost
term 0 when nothing cost), to four places; a variant whose pass rate is
under `pass_floor`, or whose score over 5 is under `score_floor`, is
`below_floor` and ranks after every variant that is not; a tie shares its
rank, in the run's order; `ranked` lists the ids best first. A score
threshold that fails a run stays the tuner's.

**Promote** (the brief's §3 "Variant", §5.2; E8; a merge since 2026-10-25,
`docs/2026-10-23-design-overlay.md` §3.2, §5). `POST /variants/{id}/promote[?run=<id>]`
with an optional `{note?, from?: "latest" | "tested"}` stages the variant's
overlay into its app's draft and publishes nothing: publishing is the
operator's, in the review, like any draft's. The module refuses one with no
overlay (`conflict.evals_promote_base`: its base is a revision already) and
one promoted already (`conflict.evals_promoted`), a `from` that is neither
(`req.invalid.params`, field `from`, code `enum`), then hands the overlay to
the host (`Host.Promote(ctx, app, base, overlay, from, note)`, the root's
`evals_promote.go` over the draft use cases, acting as the operator, never
the evals service). The route asks for `evals.write` and for the scope the
draft routes need, `settings:write` (a module route's `Scopes`, checked at
the edge as a route table route's scope is and again by `module.Serve`).
Every key goes as it is (`prompt.<id>: {text}` stays text, `tool.<name>.*`
stays, a model key stays the agent's): no prompt version, no tag, nothing
written beside the draft. Two forms, the operator's choice (the owner,
2026-10-24): `from: latest`, the default, merges the keys into the draft as
it is (`usecase.PatchDraft`, the use case under `PATCH …/draft`, creating a
draft over the live configuration and the newest revision when there is
none, the keys checked as a patch's are); `from: tested` stages the
variant's base revision's document (its revision's, or its label's
revision's; the newest's for no base) with the overlay over it
(`Overlay.Effective`), on the base's release, over the newest revision
(`usecase.StageDraft`), so the review shows every key it reverts as a
change; a draft pending then is refused (`conflict.evals_promote_draft`:
staging would replace it). Either way the host answers `PromoteResult{Draft,
BaseDiff, Tested, Latest}`: the draft as `GET …/draft` reads it and
`catalog.DiffConfiguration` of the tested base's document against the
draft's base revision's, by key. The note appended to the draft is the
operator's, then `evals variant <name> (<id>)`, with `?run=` the run and the
variant's rank there (`ranked i of n`), so the revision the operator
publishes names it. The variant records `promoted: {at, by, from}`
(`evals.Promotion`; no revision, since none exists until the publish), and
the answer is `{variant, draft, base_diff: [{key, tested, latest}],
warnings}` (`evals.Promoted`; lists never null): when `base_diff` is not
empty, the warning `base_moved` (`evals.WarnBaseMoved`, "the variant was
tested on rN and the draft stands over rM; these keys differ", a detail per
key). A moved base is never refused. The revision the operator publishes is
latest, as every publish's is: an ingress that follows `latest`, or a split
an operator stages, carries it to live sessions from there
(`docs/2026-10-23-design-ingress.md`).

**The probe** (the brief's §8): one call, `POST /probe`, makes a run of
purpose `probe` whose case and variant are inline (`run.probe`, never in the
app's cases or variants): the live session forked at `at`, no prefix
captured, under the base and the overlay given, with its intercepts, seed,
scenario, until (default `reply`) and checks; kept. It answers `200 {run,
result}` when the result is in, else `202 {run}` past `wait` (default 60s,
at most 10m). Its case is saved by `POST /cases {from: {run, case,
variant}, name?}`: the live session captured as a prefix at the point, the
intercepts, until and checks copied.

**`arbor eval`** (`cli/eval.go`): `run <set|case> --variant <id>…
[--baseline] [--parallel] [--keep] [--fail-fast] [--label] [--repeat n] [--holdout] [--objective
pass=w,score=w,cost=w[,pass_floor=f][,score_floor=f]] [--judge
rubric|preference|<agent> [--rubric text|@file]] [--space key,...] [--poll] [--json]` plans,
starts and follows a run and prints a table per variant (cells, pass, fail,
na, failed, cost; for a repeated run the cost spread and the pass rate; for
a judged run the mean score and the cells preferred; under an objective
sorted by rank with the rank and the objective), exiting 1
(`evals.failed`) when a cell failed a check or could not run, or the run
failed: the CI entry; a score or a rank never fails it (a threshold is the
tuner's); `--holdout` with a case, and a malformed `--objective`, are
refused before anything is sent; the summary prints the run's space and
resolutions. `probe --session --at [--overlay] [--prompt
id=file] [--set key=value]... [--intercept] [--until reply|turn|rest|close|none|steps:N]
[--seed] [--check] [--label] [--judge [--rubric]] [--wait]` prints the
trial's score, verdicts and what it said; `results <run>` (each cell's
score or preference and the judge's reason), `runs [--status]`,
`case add (--session --at | --from-run <probe>) [--check]… [--until]
[--intercept]… [--give]… [--rubric] [--simulate --persona text|@file --goal
text|@file [--turns] [--participant]]`, `set put <name> <case>… [--holdout <case>]…` (a held-out case not listed
added to the list), `variant add <name> [--revision | --label] [--overlay]
[--prompt id=file]... [--set key=value]...` (`--overlay` a JSON object of
flat keys, `--prompt` a file's text as `prompt.<id>: {text}`, each `--set`
over them; a value JSON when it parses, else a string; `key=` null),
`variant promote <id> [--from latest|tested] [--run <id>] [--note text]
[--json]` (prints the revision the draft stands over, a line `key: tested →
latest` per `base_diff` row and the warning on stderr, then where to review
and publish; `--json` the answer whole). `results` prints a repeated cell's verdicts with how often
each passed and a line per repeat (its seed, its until, its cost, its
verdicts' counts, its score, or why it could not run). `case add --give <item>…
[--partition]` with no `--session` makes a fresh-origin case (`origin: {}`
or `{partition}`, `feed: given`; an item a text or a JSON object), and
`--simulate` one fed by the simulated user after any `--give` items (`feed:
simulated`, named for its goal); `results` prints a simulated cell's
outcome, turns and reason; the probe's help says it takes no simulated
user. `--app` defaults to the project's.

**The console** (`web/src/features/evals`, `web/src/features/apps/evals`,
`web/src/infra/evals.ts`; the routes through `@arbor/client`'s modules, as
every module route is). The app page's **Evals** tab lists the app's runs
(`GET /runs?status=`: the label or id, purpose, status with a failed run's
error, the set or the cases, the variants, started, done, the summary's
totals), with Start on a planned run and Cancel, behind a question, on a
running one, polling while a run runs. A run's page,
`/ui/apps/{app}/evals/{run}`, shows its facts (the set or cases, the
baseline, the policy, the judge, created, started by whom on which node,
done), the summary per variant (cells done of cells, pass, fail, na,
failed, cost, steps; when a cell had a simulated user the users' cost; for
a judged run the judges' cost, the mean score and the cells preferred over
the baseline; for a run that repeats or ranks the pass rate and the cost
spread; under an objective sorted by rank, with the rank first and the
objective last, a variant under a floor said; the facts add the repeats
per cell, a holdout run and the objective's weights and floors; and a
Promote action on the row of a variant with an overlay, opening a modal
with Apply from latest, Apply from tested and Cancel (`docs/2026-10-23-design-overlay.md`
§3.2, §11, 2026-10-24) that posts `POST /variants/{id}/promote?run=` with
`{from}`, shows `base_diff` as `key: tested → latest` with the `base_moved`
warning when the bases differ, then says "staged into the draft" and links
the review; a variant promoted already shows when and from which base; a
variant's overlay is shown as its keys, and the run's facts add its space
and the resolutions it pinned at its start) and the cells grid (cases down, variants across, each cell coloured by
its outcome: passed, check failed, could not run, running, pending, not run),
and polls while the run is running or judging. A cell opens its view in a
drawer keyed by `?case=&variant=` (`GET /runs/{id}/results/{case}/{variant}`):
the verdicts (check, slot, verdict, the step past the point and its
position, the reason), the judge's answer when the run was judged (the
score of 5, or the preference mapped back and the order it was shown in,
the reason, why it could not score, its cost, its trial linked while
kept), for a repeated cell how often each check passed and its repeats
(index, seed, how it ended, cost, verdicts, score) with the cost spread,
the simulated user when the case had one (how the conversation ended
and after how many turns, the reason, the persona and the goal read from
the case, its cost, its trial linked while kept), the excerpt, the meter
past the point, how it ended,
and the compare with the baseline cell, the module's summary of it read in
the compare page's words and colours; while both trials are kept it links
the trial's session and the full compare page against the baseline's trial,
each side from its own point (`GET /v1/admin/sessions/{a}/compare?with={b}
&from=&from_b=`), and a purged trial leaves the excerpt and the compare
alone. **Re-run from here** sits on a timeline row that ends a write, beside
"Fork from here": the probe, its modal taking what the fork's takes (the
revision or label, the intercepts, the prompts overlay; one set of inputs,
`ForkInputs.tsx`) plus the until (`reply`, `turn`, `rest`, `steps: N`), a
seed and a list of checks (`sent`, `recorded`, `consumed`, `state` as
fields, any other shape as JSON), posting `POST /probe` with `wait: 60s`: a
200's result shows in place (the verdicts and what the trial said, the
trial's session and the run's page linked), a 202 links the run's page,
which follows it.

**The matcher and the grade** (`docs/2026-11-08-design-eval-v2.md` §3, §4; its first
wave, built 2026-11-08). The second design's one new mechanism sits beside
the run, which is unchanged until the next wave renames it. An **eval** is
the app's, by name, versioned (an edit is a new version; a put of what the
latest says writes nothing): a note, a matcher, its checks, at most one
judge, and the grade rule (only the default: a failed check is 0, else the
judge's named score, else 1). The matcher is `module/evals/match` (imports
domain only): a tree over the closed vocabulary (`actor_ran`,
`tool_called`, `message_arrived`, `cap_fired`, `session_closed`,
`label_set`; `and`, `or`, `not` as an `and`'s later operand), `once`, the
window (`extend`: `subtree`, `steps` with a count, `close`) and the context
(`turns`, `actor`), interpreted over a ledger's entries by `Stream` (an
entry at a time, a slice yielded the moment it completes) and `Match` (the
whole ledger), held equal by a property test. A label set is found by the
`arbor.labels` note the runtime keeps on the step that set it. The checks
read the window (`check.WindowSide`); the judge is a session of the
judge's app (the shipped `grader` of `arbor-evals`, or a root of the app),
fed the rubric, the score names and `match.Transcript` (the ledger up to
the window's end, the window marked, narrowed as the context says; a participant fact in it reads as a sentence, never the participant's subject or audience), its
answer the named scores of its `score` call, each 0 to 1: the eval's named
one the grade, the others measures. `GradeLedger` folds and writes one
**grade** per moment (the eval's version, the session, the slice, each
judgement's result, the value, the measures, the cost, the session's
ingress, revision and arm, when the moment ended); a regrade of the moment
replaces it. Every aggregate is a mean and a count (`evals.Aggregate`) by
revision, optionally in windows of time, or by arm. Graded today only on
demand (`POST /evals/{eval}/grade`); monitors, finding matches, keep and
the experiment are the next waves.

**The store.** `evals_case`, `evals_set`, `evals_variant`, `evals_run`,
`evals_result`, `evals_eval` (a row per version), `evals_grade` (keyed by
the eval, the version, the session and the slice's start), each row its
entity whole as JSON (the wire form) beside
the columns it is found and listed by; memory, SQLite and Postgres
implementations on the node's handle, created if absent, and one
`storetest` contract suite (eight writers moving one run from planned: one
moves it).

**The routes.** A list answers `{items: [...]}`, a create 201 with the
entity, a delete 204; a body with a field the route does not take is
refused.

| Route | Action | What |
|---|---|---|
| `GET /cases`, `GET /cases/{id}` | `evals.read` | the app's cases, oldest first |
| `POST /cases` | `evals.write` | `{name, origin: {} \| {partition} \| {prefix} \| {session, at}, intercepts?, scenario?, seed?, feed?: {kind, items?, persona?, goal?, turns?, participant?}, until?: {kind, steps}, checks?, rubric?}`, or `{from: {run, case, variant}, name?}` (a probe's cell saved); a given item is a text or `{text \| payload, kind?, root?, participant?}` |
| `PUT /cases/{id}` | `evals.write` | refused: `conflict.evals_case_immutable` |
| `DELETE /cases/{id}` | `evals.write` | the case, and its prefix file with the last case holding it |
| `GET /prefixes/{digest}` | `evals.read` | the prefix file (the archive's type), what an import makes a session of |
| `GET /sets`, `GET /sets/{name}` | `evals.read` | the app's sets by name |
| `PUT /sets/{name}`, `DELETE /sets/{name}` | `evals.write` | `{cases: [ids], holdout?: [ids]}`, each a case of the app, the held-out ones of the list |
| `GET /variants`, `GET /variants/{id}` | `evals.read` | oldest first |
| `POST /variants`, `DELETE /variants/{id}` | `evals.write` | `{name, base?: {revision} \| {label}, overlay?}` |
| `POST /variants/{id}/promote` | `evals.write` and `settings:write` | `?run=`, `{note?, from?: latest \| tested}` or no body: the overlay staged into the app's draft ("Promote"), answered `{variant, draft, base_diff, warnings}` |
| `GET /runs`, `GET /runs/{id}` | `evals.read` | newest first, `?status=`, `?limit=` |
| `POST /runs` | `evals.run` | `{label?, purpose?, set \| cases, holdout?, variants, baseline?, policy?: {parallel, keep, fail_fast, fraction, backstop, repeat}, judge?: {name, rubric?}, objective?: {pass_weight, score_weight, cost_weight, pass_floor?, score_floor?}, space?: [key]}`, written planned (a simulated feed on a node without the evals app's user: `unavailable.evals_feed`; a judge refused as "The judges" says) |
| `POST /runs/{id}/start` | `evals.run` | 202, the run running (`unavailable.evals_run` on a node built without a host) |
| `POST /runs/{id}/cancel` | `evals.run` | a planned, running or judging run failed, `cancelled`; its trials and its judges' terminated and purged |
| `DELETE /runs/{id}` | `evals.run` | 204: an ended run's kept trials purged (`conflict.evals_run_status` for a run not over) |
| `POST /probe` | `evals.run` | `{session, at, base?, overlay?, intercepts?, seed?, scenario?, until?, checks?, label?, judge?, wait?}`: `200 {run, result}` (its score in `result.scores` when judged), else `202 {run}` |
| `GET /runs/{id}/results`, `GET /runs/{id}/results/{case}/{variant}` | `evals.read` | a run's results by case then variant; one cell's |
| `GET /evals`, `GET /evals/{eval}` | `evals.read` | the latest version of each eval, by name; one eval, `?version=` (default the latest) |
| `PUT /evals/{eval}` | `evals.write` | `{note?, matcher: {when, once?, window?, context?}, checks?, judge?: {agent?, rubric?, score?}, rule?}`: 200, the version written (or the latest, unchanged); a malformed matcher is `req.invalid.matcher`, its details under `matcher.` |
| `DELETE /evals/{eval}` | `evals.write` | 204: every version, and its grades |
| `POST /evals/{eval}/grade` | `evals.run` | `{session}`: the session graded by the latest version now, `{items: [grade]}` |
| `GET /evals/{eval}/grades` | `evals.read` | `?version, session, since, until, limit (≤ 500), after; by=revision \| arm, bucket=<duration>`: `{items, next?, aggregate: [{revision \| arm, bucket?, count, mean, ungraded?, cost_micros, measures?}]}`, newest first by when the moment ended, the aggregate over the whole filter |

**Left out.** An A/B
run's admission of new sessions (its `fraction`; E7); for tuning, the
tuner agent that proposes, runs, scores and promotes (E8's other half),
anything that keeps a search from scoring against a set's held-out part
(the rule is the tuner's discipline; the module only splits the list),
repeats of one cell run at once (they run one after the other), a cell
that could not run counted against its variant's pass rate (it is in
`failed`), and a promote that publishes, moves a label or an ingress (the
operator's publish moves latest, as every publish does); in
the console, planning a run, editing cases, sets and variants, and saving a
probe's case (`POST /cases {from}`: the API's and `arbor eval case add
--from-run`'s; harvesting is E7); a run's deletion (DELETE drops its trials, never the
run); a lease on a run, so on a multi-node deployment a run is executed by
the node that started it and resumed only by a node of the same id (a node
that never comes back leaves its runs running until they are cancelled); a
cancelled run's cleanup interrupted by a shutdown is not resumed; the
labels on a probe's fork (`ForkSessionCmd` carries none); a paged listing;
checking a case's checks, intercepts or a variant's overlay against a
definition before the run does (a cell fails instead); for the judges, a
score threshold that fails a run (the tuner's, E8), planning a judged run
or judging a finished run again from the console, a judge's trial left
behind when the node stops between opening and feeding it (the next judge
of that cell opens another; the orphan goes by the app's `purge_after`),
and checking an app's own judge for a `score` tool before it runs (a cell
whose judge answers no call has the error instead); for the simulated user,
a simulated probe, a user of the app's own (the user is always
`arbor-evals`'s), the subject's calls and outbox entries in what the user
is told (its replies only), a participant on a trial that has none (an
import carries no participants and a fresh open by the service has none,
so `participant` posts only where the trial has that participant; a post
refused ends the feed with its error), a user trial left behind when the
node stops between opening it and recording it (the cell opens another;
the orphan goes by the app's `purge_after`), and a case editor in the
console.

## 8. Build order within step 2

| Part | What |
|---|---|
| 2a | The module interface, registration (`arbor.WithModule`), declaration in the bundle and the pinned definition, lifecycle calls from the kernel, route mounting with the action check, the console's tab from the declared list |
| 2b | Memory as a module: its store and contract suite, methods and tools, the index in an agent's window, routes; the old paths removed |
| 2c | Artifacts as a module, with search |
| 2d | The RPG app on modules: sheets and lore through the artifacts module, notes through memory |
| C1 | The console module (`docs/2026-10-07-design-drafter.md` §4.1): an app's configuration, prompts, revisions, stats and draft as an agent's tools, run as the call's identity; no store; stages, never publishes. Its only tenant, the drafter, was removed 2026-10-25 (`docs/2026-10-25-design-agent-cli.md` §3): the module stays as the meta layer, tested on a test bundle, with no app on it that Arbor ships; its overlap with `arbor:node` is open |

**Status, 2a (built 2026-10-04).** Package `module` (imports `domain` only):
`Module` with the five faces as drafted (`Name`, `Declare(json.RawMessage)
(Declared, error)`, `SessionClosed/Deleted/Forked`, `For(ActorScope, Declared)
Capability`, `Routes`, `Actions`, `Views`); `Declared` is the module's own JSON
as the session pins it; `Capability{Tools, Methods, Context}`; `Method(ctx,
CallInfo, args) (result, error)` and `Tool{Name, Description, Parameters,
Annotations, Call}` both take `CallInfo{CallID, Session, Actor, Identity,
Handle}` (`Handle` is the loop's call handle for a tool, nil for a method;
`CallInfo.Cost`, added 2026-11-11, reports what a call cost through the meter: on
a tool call's handle, else with the record of the recorded call whose fn made the
method's call, else with the step);
`Route{Method, Path, Action, Needs, Handler(w, r, Request)}` with `Request{Scope,
Caller, Declared}`; `Registry` (refuses a duplicate or malformed name, an
action outside the module's name, a route checking an action it does not add)
is the catalog's `domain.ModuleCatalog`; `module.Serve` checks the route's
action against the resolved caller before the handler runs (default closed).
`arbor.WithModule(m)` registers; `GET /v1/capabilities` carries `modules`.
Declaring: `bundle({ uses })` → `Manifest.Uses`; grants are `may` on the
existing participant roles (`domain.ValidModuleGrant`, `<module>.*`). Every
publish (`reviseRelease`: the one-shot publish, a revision, boot) refuses a
module the node lacks (`uses.<m>` `unknown_module`) or a declaration it
refuses (its details under `uses.<m>`); lint `modules/undeclared` (error,
`ctx.use` of an undeclared module) and `modules/unknown-action` (warning, a
grant of an undeclared module, or of the operator's evals module, whose grant does nothing and is never declared). A session pins `SessionParams.Uses` (the
accepted declarations) and `.May`. The app read is `GET /v1/admin/apps` (what
the console's app page reads; there is no `GET /v1/apps/{app}`): `modules`
with each one's declaration, actions and views; the console has a tab per
module (`/apps/<app>/m.<module>`), a `list` view as a kit table. Behaviors: the
root's `moduleHost` is a `loop.ToolSource` (a declared module's tools, every
agent of the app, selectors play no part; they ride the registry path, so
guardrails, held calls, progressive loading and the call handle apply; the
call id is the tool call's) and a new `loop.ContextSource` (window text in the
dynamic tail per model call), and the script host's `Resources`:
`ctx.use('<m>').call('<method>', args, { id? })` from an actor's receive and
an agent's hooks and tools (an undeclared module is `req.invalid.module`). A
method's call id: the given one; in a tool handler `tool:<call id>/<n>`;
otherwise `turn:<actor>:<first message of the batch>/<recorded call
name#occurrence or "">/<n>`, so a resumed turn names the same ids. The edge:
`/v1/apps/{app}/m/{module}/{rest...}` (five methods in the route table,
`sessions:read` for GET, `sessions:write` otherwise); `usecase.ModuleAccess`
resolves the scope the route `Needs` (`session`: a session of the app and the
caller's present participant there, the pinned grants; `partition`: the
caller's standing, the newest session of it where present, with the latest
release's grants; `app`: no participant) and the caller (operators and the service
audience may do everything). Lifecycle: `SessionClosed` after a step that
closes an agent (the runtime's `Lifecycle`, which checks the session closed)
and after a terminate that closed the session at once; the sweeper only moves
agents to closing, so its closes come through those commits. `SessionForked`
after `ForkSession`. A module error never fails the operation: it is logged on
an `arbor.module.<call>` span (facet `module.name`), recorded on the session as
a `module_failed` event, and retried on every sweep. Reference: `moduletest.Counter`
(all five faces) and `moduletest.Run(t, m, spec)` (registers, accepts its
declaration, lifecycle idempotent, a fork sees only what existed at its
position (`Spec.Now`, `Spec.Advance`: forked as of before a write it reads
nothing of it, as of the write it reads it, and not a write after), a write
repeated with one call id is a no-op,
every route closed to an ungranted participant and an anonymous caller, open to an
operator); the node e2e is `modules_test.go`. Deviations and follow-ups:
nothing in the kernel deletes a session, so `SessionDeleted` is wired
(`moduleHost.Deleted`) but called from nowhere yet; a module's own storage contract (memory,
SQLite, Postgres) starts with its first real module (2b); no seed: the node
binary registers no module, so `examples/seed/17-modules` is not added.

**Durable lifecycle calls (built 2026-10-05).** The retry set this status
named in-process is gone: the kernel's store keeps the lifecycle calls it owes
the modules (`domain.LifecycleCall`, `Sessions.OwedLifecycleCalls` and
`AckLifecycleCall`; `docs/model.md` §2.11), each written in the transaction of
the end that owes it: the close (whichever write closes the session; the
runtime's closes and a kill's alike), a fork, an archive and a purge (both
`session_deleted`, which supersedes the session's other owed calls). The store
reads which modules from the session's pinned definition (`params.uses`), so
every close path owes its calls without a caller handing them in. A row carries
the session's id, app, partition and revision (and a fork's origin, position and
actor renames), so a purged session's call is still made. The root's
`moduleHost` makes the owed calls of a session right after its end (the use case
or the runtime tells it) and every owed call on each sweep, a batch at a time,
oldest first, and acknowledges one only once its module returned no error; a
module the node lacks leaves its call owed for a node that has it. A call is
therefore made at least once, possibly again after a crash, and
`moduletest.Run` checks that a call made again later changes nothing (the
reference counter's fork now copies only into a fork that has no value of its
own). The order in the use cases is unchanged, kernel first and then modules;
"then modules" can no longer be lost. A failure still writes `module_failed`
on the session when the end's own delivery makes it.

**Status, 2b (built 2026-10-04).** Package `module/memory`: `Note{App,
Partition | Session, Among, Owner, Key, Description, Text, By, CallID,
Version, UpdatedAt}`, one store where scope is a filter: across (`session`,
`partition`, `app`) × among (`actor`, `definition`, `subtree`, `all`, a
group); working memory is `session/actor`. `Visible` is the one rule
(`domain.NoteVisible` is gone). `Store` (`Put`, `Delete` idempotent on
`Call{App, Session, By, ID}`: a repeated call returns its first result and
changes nothing; every new call writes a version; `Get`, `List(Filter)`,
`DeleteSession`, `CopySession(owners)`) with `store/memory` (failure modes:
a done context, `Unavailable`, `FailNext(op)`), `store/sqlite` and
`store/postgres` (their own `memory_note` / `memory_call` tables and
embedded idempotent migration, run at node start on the node's handle:
`(*sqlite.Store).DB()`, `(*postgres.CoordinationStore).Pool()`), the
contract in `storetest`, run on all three. The root registers the module on
every node (`memory_module.go`: `standardModules`, `MemoryStore` picks the
store from the coordination store's type, in process for any other; a
composer's own module named `memory` replaces it; `App.Memory` is the
module in process). Declaration `uses: { memory: { groups, notes: { <key>:
{ across, among, description? } }, scopes? } }` (`scopes`: where an
undeclared key may be remembered beyond `session/actor`, e.g.
`session/definition`, `app/all`); the bundle's top-level `groups` and the
agents' `.notes()` are gone (lint `memory/partition-undeclared`,
`memory/undeclared`; `notes/partition-undeclared`, `groups/unknown-agent`
and `instance/inherit-not-instanced` removed; the SDK refuses a group
listing an unknown definition at `bundle()`). Faces: tools `remember`
(hygiene in the module: snake_case keys and short texts for working
memory, no secret, no echo of the conversation, which the loop hands it as
`_conversation`; the secret check reads the text, never the key: a key
such as `secret_plan` or `password_hint` is not refused, a credential- or
card-shaped text is under any key), `recall`, `forget`; methods `read`, `write`, `list`,
`delete` (SDK `ctx.memory.{read, text, write, list, delete}` over
`ctx.use('memory')`; `ctx.notes` removed); `Context` pushes a declared
note's full text (`Notes (partition):`, …) and indexes every other note it
sees (`Working memory:`, key and description); routes `notes[/{key}]`
(the app: operators, `?session=`/`?partition=`/`?scope=`/`?owner=`),
`session/notes[/{key}]`, `partition/notes[/{key}]` (a participant sees what is
among all and writes the declared notes among all; an operator, one the
edge resolved as such who also reads any session or the service audience,
sees and deletes everything and writes what the declaration allows: no
writer, the operator included, writes a declared key at another scope or an
undeclared key outside working memory and `scopes`, `memory.Within`, 2026-11-04;
`Idempotency-Key` is the call id), actions `memory.read`,
`memory.write`, view `notes` (list). Lifecycle: closed keeps everything;
deleted removes the session's notes (tested through `moduletest.Run` and
the module's own test; not yet reachable: nothing in the kernel deletes a
session); forked copies the session's notes as of the fork's position (the
time of the origin's ledger entry there, `asOf`; built 2026-10-11): each note
as it stood then, read from the session notes' history (`Store.CopySession(…,
asOf)`; the history built 2026-11-04, defect pass D4). Every write that stores a
session note and every delete that removes one appends a revision
(`memory.Revision`, table `memory_note_revision`, in the write's transaction;
an unchanged write appends none), so a note rewritten after the position reads
its earlier text, version and writer, one deleted after it is copied, one
written after it is absent; the revisions up to `asOf` go to the fork's history
with it, so a fork of the fork as of an earlier position reads the same. The
live reads (`Get`, `List`, a tail) read `memory_note` alone; only the fork reads
the history. Its cost is one row per stored write of a session note (its text
again, at most 32 KiB) and one per delete, for the session's life: it is
trimmed with the session (`DeleteSession`, the session's purge) and has no other
cap. Partition and app notes keep none (a fork shares them). Before 2026-11-04
the store kept a note's latest state only and the copy took the notes last
written at or before `asOf`, so a note rewritten or deleted after the position
was lost to the fork. Partition and app notes are shared: a fork
renames the actors it copies, so `module.ActorForker.SessionForkedAs`
(called in place of `SessionForked` by the root's lifecycle when a module
implements it; `usecase.SessionLifecycle.Forked` now carries the origin →
fork actor ids) renames owners. The loop: `loop.Modules` (tools, context,
`CallMethod`) replaces `loop.Notes`; a module's tools are platform tools
(reserved names); one `recall` serves the module's notes and the loop's
transcript index (`tr:`, `report:`, `span:` entries, derived from the
journal alone, no event); `ranger.note` writes `ranger:<cause>:<n>` at
`app/all` through `CallMethod` (the app declares `scopes: ['app/all']`);
without the module there is no `remember` and the no-memory disclaimer
stays. Removed: `domain/notes.go`, `groups.go`, `snapshot.go` (the whole
state-snapshot machinery: it existed for memory and notes; skills and pins
live in agent state, so what remains is `FoldSkills` and the store's
`LedgerEvents`/`LatestLedgerEvent`), `MemoryFold`/`FoldMemory`, the
`memory_write`, `memory_evict`, `memory_inherited`, `note_write`,
`note_delete`, `state_snapshot` events and `loop.snapshot_every`, the note
boards in the ephemeral store and their ledger restore, `AppNotes` on the
coordination store (methods, `app_note` dropped on SQLite and Postgres,
the contract scenario), `usecase.Notes`/`ReadNotes`/`WriteNote`/`DeleteNote`,
`ReadMemory`/`EditMemory`, `ReadAppNotes`/`EditAppNote`, `NoteViews`, the
routes `GET /v1/apps/{app}/sessions/{id}/memory`, `PUT|DELETE …/agents/{agent}/memory/{key}`,
`PUT|DELETE …/notes/{key}`, `GET|PUT|DELETE /v1/admin/apps/{app}/notes[/{key}]`,
the `notes.*` host ops, `note_*` tools, `loop/inherit.go` and the context
module's `remember`, `inherit` and `max_fact_chars` (a note among the
`definition` is what inheritance was for: every instance of a definition
shares it). `usecase.ListPartitions` counts notes through a
`PartitionNotes` seam the root adapts the module to. The console's session
Memory pane and the apps page's notes read the module's routes. The RPG:
the bundle declares `uses.memory` (title, world, quests, recap, secrets
among `narrator`, scene); the backend reads and writes the campaign's notes
through `App.Memory` as the house (`rpg.Arbor.Notes`), and an evening's
recap is the chronicler's recorded `recap` call in that evening's ledger
(the note holds the latest only). Deviations: the transcript index stays
the loop's (artifact-backed entries derived from the journal; moving their
bytes into notes would duplicate the artifacts, and an app without the
module still needs them); per-agent write rights are gone (any actor a
declared note reaches may write it; the prompts say who does); the leaked-
call guard no longer knows note keys (it matches tool names); `KindNote`
messages and `memory_extracted` stay (neither is a note).

**Status, 2c (built 2026-10-04).** Artifacts are the module
`module/artifacts` (imports `domain`, `module` and three generic packages
moved out of `domain` that import nothing of ours: `jsonmerge`, the RFC 7386
merge patch; `jsonschema`, the schema subset, its problems as
`{Field, Code, Message}`; `textindex`, the BM25 index, `Library`,
`MatchPath`). *Storage:* its own `Store` (`Put`/`Delete`/`Get`/`List`/
`Versions`/`DeleteSession`/`DeleteScope`/`CopySession`), the table
`artifacts_version` (the writer fields, the patch, and `call_id` with a
unique index per instance) on the node's handle: `store/memory` (models a
done context, `Unavailable`, `FailNext(op)`), `store/sqlite`
(`(*sqlite.Store).DB()`), `store/postgres` (`(*postgres.CoordinationStore).Pool()`,
one write transaction per call under a per-instance advisory lock), each
with its embedded idempotent schema; `storetest` carries the moved
`coordtest` scenarios (versions, `if_version`, the concurrent writers,
delete, list, a cancelled call) plus call-id idempotency (also under
concurrent repeats), the session and scope deletes and the fork's copy.
`NamedArtifacts` left `CoordinationStore` (the kernel's table and
`put_artifact_version` are dropped by its migrations). Content stays in the
blob store; a partition's or the app's lives under a home of the module's
(`artifacts~<app>~p~<partition>`, `artifacts~<app>~app`), deleted by
`Module.DeletePartition` (a partition's erase calls it, built 2026-11-09:
`usecase.ErasePartition`, `module.PartitionDeleter`), and `artifacttest` pins a home's delete path. *Declaration:*
`uses: { artifacts: { kinds: { <kind>: { description, schema, mime, across,
agents, owner, search } } } }`; the top-level `artifacts` key is gone (the
SDK refuses it, and `participants` on a kind, naming the replacement).
*Access:* `artifacts.read` and `artifacts.write`, each grantable narrowed to
a kind (`artifacts.write:sheet`: `domain.ValidModuleGrant` takes
`<module>.<verb>:<item>`; `GrantsAllow` lets the plain action grant every
item and lets a route's plain check pass a caller granted any item); a
write grant reads. The module's one rule: with `owner: true` a participant
creates an instance and owns it, and its owner reads and writes it with no
grant. Agents: the kinds their definition lists (`.artifacts([...],
{write})`, read from `ActorScope.Modules`), and a kind's `agents` is `self`,
`subtree`, `all` or a list of definitions (a group's replacement). The RPG
before: `participants: { read: ['player','gm'], write: ['gm'], owner: true }`
on `sheet`, `{ read: 'all' }` on lore and handout, `{ read: ['gm'], write:
['gm'] }` and `agents: 'narrator'` on gm_lore; after: the kinds under
`uses.artifacts.kinds` (sheet `owner: true`, gm_lore `agents: ['table',
'whisper']`), and on the roles `gm: may ['artifacts.*']`, `player: may
['artifacts.read:sheet', 'artifacts.read:lore', 'artifacts.read:handout']`.
*Operations*, one set for every caller (`Access{Scope, Caller, Decl}`):
`List`, `Get`, `Versions`, `Write` (whole, patch or delete; idempotent on
`CallID`: a repeat answers its version, `Replayed`, before any other check),
`Search`; the tools, the methods (`list`, `get`, `versions`, `write`,
`patch`, `delete`, `search`; `ctx.artifacts` is sugar over them), the routes
and a test's in-process calls all reach them. *Routes* under
`/v1/apps/{app}/m/artifacts` (`/items`, `/items/{kind}/{name}[/versions]`,
PUT/PATCH/DELETE, `/search`) take a new need, `domain.ModuleNeedsAny`
(`?session=`, else `?partition=`, else the app); every route checks
`artifacts.read` at the edge (writes too: the owner rule needs the
instance), `If-Match` and `Idempotency-Key` on writes; a route's write
publishes nothing. The console's artifact views read them; the module's
`browser` view (kind `component`) is the app tab's browser with a partition
picker. *Entries:* a write from a step emits `artifact_written`/
`artifact_deleted` on the writing actor's outbox, For none
(`module.CallInfo.Emit`: the loop's handle, `domain.StepCall.Emit`, or the
script host's step for a method). *Pins are agent state:*
`state.artifacts.pinned`, changed by `artifact_pin`/`artifact_unpin`
through `CallInfo.UpdateState` (`domain.StepCall.UpdateState`, atomic under
the run's lock); the loop commits the module's key with the call's
checkpoint (`Step.State` on a checkpoint now commits and forces the
commit), so a resumed turn has it; the pin events, `FoldPins` and the
snapshot's pins are gone. The window: `Context()` renders the pinned
documents and the index from `ActorScope.State` (the loop passes the agent
with the turn's state). `read` keeps a placeholder in the journal through
`CallInfo.Journal` (`domain.StepCall.JournalAs`). Search and `read` cover
the bundle's reference files for an agent with `.docs({search})` (the
release's `doc_files`, indexed per bundle hash) and the searchable kinds
(per-scope index per process, rebuilt when the scope's versions move);
`LoopRequest.Docs` and the script host's library are gone. *Lifecycle:*
deleted, the session's rows and its home go; forked
(`SessionForkedAs`), the session-wide instances are copied as of the fork's
position (`asOf`, built 2026-10-11): each name's versions written at or before
it (rows with their numbers, writers and call ids; content into the fork's
home), so its newest version then is the fork's latest, a name created after
is absent and one deleted after is live (`Filter.Tombstoned` lists it);
agent-private ones likewise to the renamed actors' keys; partition and app
instances are shared. The standard node registers the module
(`artifacts_module.go`, `App.Artifacts`); the RPG app's Go binary (since
retired) called it in-process as the caller (`rpg.ModuleArtifacts` over
`usecase.ModuleAccess`). Deviations: a copy, not a reference, on a fork
(the origin's deletion must not take the fork's content), and as of the
position's time, not the position itself (versions carry no position: a
version and the ledger entry compare by the node's clock); a
write whose content, mime and owner equal the current version's stores
nothing (`unchanged`), whole or patch, in the module and in every store
(the call id's replay comes first); acting for someone (then `?as=`,
since 4c a delegated identity) is not a module concept, so artifact writes no longer take it; participants
no longer read artifact entries in the ledger (For none: the routes are
how a participant reads an artifact); an operator who is also a participant (the
service as a campaign's gm) writes as that participant; a participant reaches the
routes only with some grant of the module, or by the owner rule.

**The owner with no grant (decided 2026-11-04, defect pass D4).** Before, a
participant reached the module's routes only with some grant of it, so an
owner whose role was granted nothing could not read or write its own
instance, and search did not reach an agent's private cells (nor a kind it
held no read grant of) even for the participant who owned what was there.
The owner rule now stands without a grant, on every route of the module:
`artifacts.OwnerAdmits` (the routes' `module.Route.Admit`) lets a signed-in
participant (present in the session, or standing in the partition) reach
them when the declaration has a kind with `owner: true`; every operation
then shows it only what it owns (`visible`) and lets it write only its own,
or create one (`writable`): its list, get and versions name its own instances
and 404 another's, its search ranks its own instances of the kinds with
owners (`SearchKinds`), and a write to another's or to a kind without owners
is 403. With no kind with owners the routes stay closed to a participant
granted nothing (403 at the edge, as before). Search now reads every key of
the session's tree that holds a searchable kind, an agent's private cells
included, for a participant and an operator alike, so it reaches what the
list reaches (`visible` decides each hit). Why: `owner: true` is the bundle's
own grant of a participant's own things, written once in the declaration;
an edge that needed a second, unrelated grant to reach the routes made the
rule unreachable for exactly the role it is for (a player who may see only
its own sheet), and a grant of the kind itself would show every sheet. The
admission stays the module's: a module without an `Admit` is closed to
anyone its action refuses.

**Amended 2026-11-05 (the owner): no write without a grant.** The paragraph
above opened the write routes too, so a participant whose role was granted
nothing could create an instance and write it. That is a write no grant
names, and it is withdrawn: `OwnerAdmits` is asked by the read routes only
(list, get, versions, search). A participant granted nothing of the module
still reads what it owns (an actor's write names its owner, `Write.Owner`),
and every write route answers it `auth.forbidden` at the edge, its own
instance included (`TestAnOwnerWithNoGrantReadsItsOwnThroughTheRoutesAndWritesNothing`).
What stands from before the pass, and is the open question: a participant
granted anything of the module (a read grant is enough) still creates an
instance of a kind with owners and writes its own through the operation's
owner rule (`Caller.writable`), without `artifacts.write` on the kind. The
backlog holds the question of giving ownership a grant of its own.

**Amended 2026-11-05 (the owner): creating takes a grant; the creator
owns.** The question above is settled by keeping two permissions apart:
creating is a grant of the app's, and ownership follows creation. A third
action, `artifacts.create` (`ActionCreate`, narrowed to a kind as the others
are, `artifacts.create:sheet`, covered by `artifacts.*`: "create artifacts,
and write the ones you own"). The kind's `owner` flag is gone (Go, SDK,
seeds; a declaration naming it is refused, the message naming
`artifacts.create`): every kind's instances may carry an owner. The owner is
set when an instance is created, or created again after a delete (the store
keeps the live instance's owner, no longer version 1's, and a revival takes
its new creator's), and never moved by a later write: the signed-in
participant who creates it through the edge (a service writing for a
participant counts as that participant), the present participant an actor's
write names (`Write.Owner`, on any kind; the `not_applicable` refusal is
gone), or nobody (an actor's write naming none; an operator's, its subject
notwithstanding). A participant's access to an instance of kind K
(`Caller.writable`, `visible`):

| | reads | creates | writes, patches, deletes an existing one |
|---|---|---|---|
| `artifacts.read` on K | every instance | no | no |
| `artifacts.write` on K | every instance | yes | every instance |
| `artifacts.create` on K | its own | yes, and owns it | its own |
| none of them, owner | its own | no | no |
| none of them | nothing | no | no |

So every participant write traces to a grant in `participants.<role>.may`.
At the routes, `OwnerAdmits` opens the read routes to any signed-in
participant of an app that declares a kind (the operation shows it what it
owns or is granted), and the write routes ask `GrantAdmits`, a participant
granted any of the module's actions on some kind (the routes' own action,
`artifacts.read`, does not cover `artifacts.create:sheet` or
`artifacts.write:handout`); the operation decides the rest and a refusal is
`auth.forbidden`. Versions of an instance answer when the caller sees its
latest version (no longer also its first): an owner of a deleted instance
reads nothing of the one created after it. Not built: an owner sharing its
instance (grants per instance), a kind opting out of owners, a change to who
owns what an actor creates
(`TestAParticipantsAccessIsItsGrantsAndWhatItOwns`,
`TestTheCreatorOwnsWhatItCreates`,
`TestARoleGrantedCreateMakesAndKeepsItsOwnAndAReaderCreatesNothing`).
