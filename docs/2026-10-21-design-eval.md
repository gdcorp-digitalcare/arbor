# Evals: cases, variants, runs and trials

**Design · superseded by 2026-11-08-design-eval-v2.md · written by the owner with Claude sessions.**

> **Brief, 2026-10-21.** Written from the owner's finding that the slowest part of fielding a
> new version of an agent is finding out what it does: a prompt author who wants to know
> how the agent reacts to each of ten tool results at one point in one conversation has to
> run ten conversations. Arbor already has the pieces that make that cheap (a fork at a step
> boundary, a replay answered from the record, a trial kept out of the live pool, a compare
> of two ledgers step by step; `docs/model.md` §2.12, built 2026-10-11). This brief gives
> them a model to fit into: what a case, a variant, a run, a trial and a result are, what
> the kernel gains (little), where the rest lives (a resource module), and the order to
> build it in. The ledger stays the record; the four slots a step commits stay the thing a
> check reads. Where the kernel or the catalog is changed, the task that lands the change
> edits `docs/model.md`.

## 1. The problem

An agent is a prompt, a set of tools and a model, and the only way to know what a change
does is to run it. Today that means a conversation per hypothesis, driven by a person, at
the model's price and the person's speed. Three things make it slow:

- **the setup**: to test what the agent does at turn twelve, someone has to get it to turn
  twelve, every time;
- **the branching**: at a point where a tool's answer decides the path, each answer is
  another conversation; a person cannot try ten;
- **the judgment**: whether the new version did better is read off a transcript by eye.

Arbor's position is unusual. Every step of every session commits what the actor consumed,
what it recorded (every model call's request and response, every tool's result), what it
sent and what it became (`docs/core-model.md` "What a step commits"), and every agent in
the session writes to the same ledger. So a production session is already an eval case:
the situation is in the ledger, the fork can start the agent in its real state at any
write end, the record can answer the model calls before the point at no cost, and the
comparison is a diff of two ledgers. Other eval tools reconstruct a prompt's input from
traces and score a string. Arbor runs the agent's next step.

The goals, in the owner's words: evals must be very cheap, so that a hundred variants at
one point run in parallel and the results are collected and done; they must not grow the
database; and a trial must be a real session kind, something the engine treats differently,
not a field used for filtering.

## 2. What exists

`docs/model.md` §2.12 is the engine. This brief adds no second mechanism beside it.

| Piece | What it does today | Where |
|---|---|---|
| Fork | copies a session at a write end into a new one (fresh ids; the rows skinny, the bytes shared since 2026-10-21) | `ForkSessionCmd.At`, `Sessions.ForkSession` |
| Fork onto a revision | the fork runs another revision or label of the app, refused when it removes a copied actor's definition | `ForkSessionCmd.Revision`, `.Label` |
| Tool modes | the fork's tool calls answered from the record, live, or from stubs the caller gives per tool | `ForkSessionCmd.Tools`, `.Stubs` |
| Replay | the fork's model calls answered from the origin's exchanges until the first request that differs (the branch point, a `replay_branched` fact); strict ends it there | `ForkSessionCmd.Model`, `.Strict`, `loop/replay.go` |
| Feed | posts the origin's next input to the fork when it is at rest | `usecase.FeedReplay`, `AtRest` |
| Trial | a fork admitted on any node, kept out of the session listing and the spend stats, archived when it closes | `ForkSessionCmd.Trial`, the `arbor.trial` label |
| Compare | two ledgers side by side from a position, each step judged on its four slots in canonical form | `usecase.CompareSessions`, `domain.Canonical` |
| Caps | a counter held to thresholds at actor, subtree or session scope; `stop` parks the actor after the step that reached it | `domain.Cap`, `CounterSteps` |
| Archive | a closed session's rows written to one file up to a head position; read back for the feed | `archive.NewWriter(w, s, head)`, `archive.NewReader` |

What the backlog lists as left (`docs/history.md`, the capstone's build order, item 7): trial sets with a judge, the tuner
app that proposes variants, a replay host outside a node, `arbor eval run` over a scenario
file, and ledger import.

Two gaps this brief closes before anything is built on top:

- **A changed prompt branches at the first call.** Replay matches the whole request in
  canonical form, instructions and tools included, so a variant with a new prompt differs
  at call one, every call after it is live, and the fork pays for and re-randomizes the
  whole conversation up to the point under test. The fix is a replay that *tolerates* named
  parts (the instructions, the tools, the model, the options) up to the fork point, and
  branches only past it. §5.3.
- **A trial is a label.** The stats by actor and model still count trials, every filter is
  a label match, and an app's own label schema sits beside a reserved one. §5.1.

## 3. The use cases

Seven, in the author's and the operator's words. Each is a run (§4) of one shape.

1. **The probe.** I changed a prompt. Show me what the agent does at step twelve of
   yesterday's session with the new prompt, next to what it did. Seconds, pennies, again
   until it looks right. The inner loop; nothing is saved unless the author says so.
2. **The branch matrix.** At step twelve the agent calls a tool. Show me what it does when
   the tool returns nothing, an error, three results, a huge result; optionally crossed with
   two prompt variants. Same point, one cell per stub, one reply each.
3. **The regression set.** Before this revision ships, run the forty cases we have
   collected, each a real situation with inputs to feed and a statement of what should
   happen, against the candidate and against the current release. Pass or fail per case, a
   step-by-step diff on the failures. Runs in CI on every revision; a label moves only when
   the set passes.
4. **The live A/B.** Run one in ten new sessions, or forks of live ones, on the candidate
   in production and compare outcomes: cost, turns to resolution, a judge's score. The
   inputs are real, not replayed. This is what a trial on any node was built for.
5. **Scoring.** Deterministic checks first: this tool was called with these arguments, this
   state field holds this, the outbox says this, cost under this cap. Then a judge: a
   rubric, or "which of these two replies is better", applied by an agent.
6. **Harvesting.** An operator flags a session or a step that went wrong and it becomes a
   case, with a check that says what should have happened. A transcript from outside
   becomes a forkable session. A tuner agent proposes variants and cases.
7. **The simulated user.** When the variant changes the agent's reply, the origin's
   recorded next message no longer fits. A case can then put an agent in the participant's
   seat, with a persona and a goal, and the conversation runs for real. The expensive end,
   and the one where agents sharing a session pays: the simulated user is one more actor.

Not an eval: `arbor soak` makes sessions for load, not judgment.

The branch matrix, as the pieces move. The prefix costs nothing: its model calls are
answered from the record. Each cell pays for one tool stub (free) and one live reply.

```mermaid
sequenceDiagram
    participant A as author
    participant R as run (evals module)
    participant N as node
    participant M as model
    A->>R: case at write end P, stubs ×10, variant V, until reply
    loop one trial per stub
        R->>N: fork origin at P as trial (overlay V, intercepts: the tool stubbed, the model recorded to P, cap steps)
        N->>N: replay to P from the record (no model call)
        N->>N: tool call answered by the stub
        N->>M: the one live call past P
        M-->>N: reply recorded, step committed, cap stops the actor
        N-->>R: trial at rest
        R->>N: compare trial with origin from P, run checks
        R->>R: keep the result, purge the trial
    end
    R-->>A: ten results: the reply per stub, the diffs, the verdicts
```

## 4. The model

One sentence: a **case** is a situation, a **variant** is a hypothesis, a **run** is the
experiment, a **trial** is one execution and a **result** is the finding. The ledger of a
trial is the raw record; the result is what is kept when the trial goes.

```mermaid
erDiagram
    SET ||--o{ CASE : "orders"
    CASE }o--o| PREFIX : "starts from"
    CASE ||--o{ CHECK : "holds"
    RUN }o--o{ CASE : "runs"
    RUN }o--|{ VARIANT : "tries (one is the baseline)"
    RUN ||--o{ TRIAL : "owns"
    TRIAL ||--|| RESULT : "leaves"
    TRIAL }o--|| CASE : "executes"
    TRIAL }o--|| VARIANT : "under"
    VARIANT }o--o| REVISION : "based on"
    JUDGE ||--o{ RESULT : "scores"
    SESSION ||--o| TRIAL : "is one (kind = trial)"
    SESSION ||--o| PREFIX : "archived up to a position"
```

| Entity | What it is | Identity, owner | Lifetime |
|---|---|---|---|
| **Case** | a reproducible situation and an expectation: an origin (a fresh start, or a *prefix*), its *intercepts* (the stubs the next tool calls get, §5.3), a *scenario* note, a *seed*, a *feed*, an *until*, and *checks* | id; an app's | immutable; an edit is a new case; deleted explicitly |
| **Prefix** | an origin's ledger up to a position, held as an archive file in the module's artifact home; what a case forks from | content digest; the module's | shared by every case with the same origin and point; removed with the last case |
| **Variant** | what is being tried: a base (a revision or a label of the app) and an *overlay* (a patch of the configuration's keys under `actor.`, `prompt.`, `tool.` and `var.`) on top of it; a variant with no overlay is the base itself | id, a name; an app's | kept until deleted; promoting one merges its overlay into the app's draft, which the operator publishes as a revision, and the variant records the promote (since 2026-10-25) |
| **Set** | a named, ordered list of cases: the regression set | name per app | mutable; a run records the list it ran |
| **Run** | the experiment: cases × variants, one variant marked the baseline, plus a policy (keep trials or purge them, how many at once) | id, a label; started by an operator, a schedule or CI | planned → running → scored → done; its trials are gone when it is done unless kept |
| **Trial** | one execution: a session of kind `trial`, forked from a prefix or opened fresh, labelled with its run, case and variant | the session's id | born by the run, stopped by its until, read, then archived and purged by the run |
| **Result** | the finding per trial: the checks' verdicts, the judges' scores, the compare summary against the baseline cell, and a kept excerpt (what the subject said past the point, its state hash, its tool calls with their arguments) | (run, case, variant) | kept with the run |
| **Check** | an assertion over one of the four slots a step commits, in the canonical form compare uses; a value inside a case | positional | the case's |
| **Judge** | an agent definition with a rubric, in the app's bundle or shipped by Arbor, run as a trial of its own over one or two results; its score is a result's | definition name | the bundle's |

What is not an entity:

- **A probe** is a run of one inline case (the live session, a point, maybe stubs) and one
  variant, whose trial is kept until the author drops it or saves the case. The inner loop
  forks the live session directly; only a saved case holds a prefix.
- **A matrix cell** is a case: ten stubs at one point are ten cases sharing one prefix.
- **A purpose** (probe, regression, A/B, judge) is a field on the run, not a kind of
  session. The kernel treats every trial the same.

## 5. What the kernel gains

A kind, an overlay, a table of intercepts and an until; the inverse of archive; and two
additions to a tool's declaration. Nothing touches `domain.Step` or the step commit.

### 5.1 A session kind

`Session.Kind`, `live` or `trial` (`domain.SessionKind`), a column on the session row,
set at creation or fork and never changed. The reserved labels `arbor.trial` and
`arbor.fork_at` go, with `SessionFilter.Trials`, `TrialsOnly` and `MatchesTrial`
(replaced by a kind filter), under the no-compatibility rule. The kind earns its place by
what the kernel does differently:

| | `live` | `trial` |
|---|---|---|
| the session listing and the live pool | in | out unless asked for (`kind=trial`) |
| the spend record and the store-backed stats | counted | never |
| the metric-backed stats (by actor, by model) | counted | excluded by the `session.kind` facet, the gap item 7 left |
| admission | the app's | any node, in or out of `--dev`; a plain fork stays `--dev` only |
| retention | the app's `archive_after`, `purge_after` | archived on close by the next sweep; purged by its run, or by the app's `purge_after` when no run owns it |
| the outbound target and schedules | as declared | never: a trial's root streams are read by its run, not pushed (a trial is opened at a root, never through an ingress, so no outbound target is pinned) |

A fork is a trial when `ForkSessionCmd.Trial` is set, as now; a fresh session is a trial
when `CreateSession` is told so, which only the evals module and a run's A/B admission do.
The judge's sessions are trials of the judge's app. The facet is stamped on every span, log
line and metric of the session's turns (`telemetry`, promoted like the other facets).

### 5.2 An overlay

> **Reshaped 2026-10-25** (`docs/2026-10-23-design-overlay.md` §3.2, built O1 to O5). The overlay
> was a record of its own (`prompts` by id, `tools` by name, `models` by agent) and is now
> a patch of the configuration's own keys; promote was a translation into the prompt
> store and a publish, and is now a merge into the draft. What follows is the overlay as
> built.

`ForkSessionCmd.Overlay` (and `CreateSession`'s and `ImportSession`'s): a key map over the
configuration's document (`domain.Overlay`, RFC 7386: `null` removes), its keys the
configuration's flat keys under four prefixes only:

| Prefix | Keys |
|---|---|
| `actor.{name}.` | `model.*` (as a bundle's defaults may say it), `lifetime.*`, `guardrails.*`, `caps`, `tools.{tool}` (`false` withholds a tool) |
| `prompt.{id}` | inline `{"text": …}`, or a pointer (`"store:<id>@<ref>"`, `"file:prompts/<id>.md"`) |
| `tool.{name}.` | `name` (what the model is shown and calls), `description`, `params.{p}.description` of one of the bundle's own tools |
| `var.{name}` | a declared var's value |

A trial's session puts it over its revision's document and resolves and pins everything
from that one document (docs/model.md §2.12, §5.2), the same path a revision's own
configuration takes, so a value given either way pins identically (`domain.Definition` is
per session already, so this is an input to the pin, not a new record). A variant is then
a base revision plus an overlay, and a hundred variants write nothing to the catalog. An
overlay cannot remove a root or a definition, so it cannot fail the compatibility check a
fork onto a revision runs; it is checked against the definition (`Overlay.Check`) and
refused `req.invalid.overlay` otherwise, one detail per key: a key outside the prefixes,
a name the release does not declare (refused here, where the configuration only warns),
a model or tools key on a plain actor, a platform tool, two tools shown by one name. The
pinned definition records it (`params.fork.overlay`, or `params.overlay` on a fresh trial),
so a trial's session view says what it ran.

**Promote** (`POST …/variants/{id}/promote {note?, from?}`) is a merge, never a
translation: the variant's keys are staged into the app's draft verbatim (`prompt.<id>:
{text}` stays text, `tool.<name>.*` stays), nothing else is written (no prompt version, no
tag), and nothing is published: the operator reviews and publishes the draft like any
other change. The variant was tested over its base revision and the draft stands over the
newest, so promote has two forms and the operator chooses (owner, 2026-10-24): `from:
latest` (the default) merges the overlay into the draft as it is (`usecase.PatchDraft`,
creating one over the live configuration and the newest revision); `from: tested` stages
the base revision's document with the overlay over it, over the newest revision, so the
review shows every key it reverts as a change (refused while a draft is pending,
`conflict.evals_promote_draft`). Either way the answer is `{variant, draft, base_diff,
warnings}`: `base_diff` is the keys in which the tested base and the draft's base differ,
`[{key, tested, latest}]`, and when it is not empty the warning `base_moved` names them; a
moved base is never refused. The variant records `promoted: {at, by, from}`
(`evals.Promotion`), with no revision, since none exists until the operator publishes; the
draft's note names the variant, the run and its rank. A variant with no overlay
(`conflict.evals_promote_base`) and one promoted already (`conflict.evals_promoted`) are
refused.

### 5.3 Intercepts

Every recorded call is a cutpoint. A step commits the result of a recorded call, and a
behavior reaches the model, every tool, every module and the outside world only through
such calls (`docs/core-model.md` "Three layers"), so the places a trial can override
without a change to the app's scripts are exactly the recorded calls, by construction, and
an override is a policy on who answers the call. Today that policy is two fields with two
vocabularies (`ForkSessionCmd.Tools` recorded, live or stubbed with `.Stubs`; `.Model`
live or recorded with `.Strict`). They are replaced by one table on the trial,
`ForkSessionCmd.Intercepts` (and `CreateSession`'s for a fresh trial): a cutpoint and the
mode that answers it, recorded on the session as `params.intercepts`.

| cutpoint | the calls it names |
|---|---|
| `model` or `model:<role>` | the model calls of every role, or of one (the definition's model roles) |
| `tool:<name>` | a script or module tool's handler (§5.6); never a platform tool (`spawn`, `send`, `set_label`, …), which is the actor's own voice |
| `module:<name>.<method>` | a module method a handler, a hook or `receive` calls through `ctx` (`recall`, `artifact_write`, …) |
| `http:<host>` | `arbor:http` calls to a host, the effect under a handler that is left running |
| `kernel:<fault>` | the kernel's own edges, as the in-memory stores model them (`commit`, `lease`, `ephemeral`, `artifact`): chaos only (§10) |

| mode | the call is answered by | needs |
|---|---|---|
| `live` | the real thing | |
| `recorded` | the origin's record, as a replay today: a match in canonical form, the first miss past the point the branch point; `tolerate: [parts]` drops the named parts (`instructions`, `tools`, `model`, `options`) from the match up to and including the point, so a variant with a new prompt is answered from the record before the point and goes live at the first call past it; `strict` ends the trial at the branch point | a fork |
| `stub` | a value, or a list of values served per call in order, the last repeated | |
| `generate` | the model in JSON mode (`docs/2026-10-07-design-drafter.md` §3), given the tool's description, the arguments, its output schema and the case's *scenario* note ("the order shipped late"): a realistic answer, steered; not deterministic on its first run, recorded, so deterministic on every replay | an output schema |
| `fuzz` | a value drawn from the output schema under the trial's seed: valid in shape, arbitrary in content; `invalid: true` draws one that breaks the schema | an output schema |
| `fault` | a failure: a tool error (retryable or not), a timeout, a malformed result, a cap reached, or a kernel fault; `after: n` applies it from the n-th call, `every: n` to every n-th | |

A trial's defaults are today's: the model live, the tools recorded, which a replay fork
changes to the model recorded. `ForkSessionCmd.Seed` seeds the trial's `domain.Random`,
so `fuzz` and the sandbox's `Math.random` repeat under the same seed, and a result records
it. An intercepted call's record is marked as a replayed call is today (`replayed`,
`replay_of`; `intercepted: <mode>`), so compare can tell an answered call from a real one
and a run's summary can say what was mocked. Nothing changes in `domain.Canonical`; the
recorded mode drops the tolerated parts before it compares. The effect-level cutpoints
(`http`, `module`) are the finer tool: the handler runs, its parsing and error handling
are exercised, and only what it reached is answered. The whole-tool cutpoint is the
coarser and cheaper one, and needs the schema.

### 5.4 An until

How far past its point a trial may go. The primitive is a count of steps, and the kernel
enforces it as a cap: the fork (or the fresh open) writes a session-scope cap on
`CounterSteps` with a `stop` threshold at the session's steps at the point plus N, so the
actor that reaches it is parked after the step, with no extra model call. Four named forms
are sugar the run resolves against the ledger, with the step cap behind each as the
backstop:

| until | the trial stops when | enforced by |
|---|---|---|
| `steps: N` | N steps past the point have committed | the cap |
| `reply` | the subject's next model response is recorded | the run, watching the ledger; cap at a small N behind it |
| `turn` | the subject's turn ends (`Step.Done`) | the run; cap behind it |
| `rest` | the session is at rest: nothing unconsumed for a live actor, every newest step final (`usecase.AtRest`, the feed's predicate; deterministic, no timer) | the run |
| `close` | the session closes | nothing; the run waits |
| `none` | never: a live A/B runs until its participants are done | nothing |

When the run sees its until met it terminates the trial (the ordinary terminate; the
session closes with its outcome), reads it, scores it and lets it go. A parked actor under
the step cap is a stop, not a failure: the result records `until: reached`.

### 5.5 Import

The inverse of archive: `usecase.ImportSession` takes an archive file (`archive.Read`)
and creates a session from it with fresh ids (`domain.RekeyIDs`, as a fork does), of the
kind and app the caller names, at the archive's head position. A case's prefix is an
archive written up to its point (`archive.NewWriter` already takes a head), so forking a
case is importing its prefix as a trial. This is also the backlog's ledger import: a
transcript from outside, written in the archive's shape, becomes a forkable session. The
archive's header gains the origin's definition digest so an import onto another revision
runs the compatibility check a fork does.

### 5.6 Tools: the handler, its hooks and its output

A tool is declared as `params`, `handler` and its policy fields (`docs/scripting.md`
"Script tools"). Two additions make a tool mockable without an afterthought, and both
are the SDK's (`sdk/src`, so a drafter bump):

```ts
interface ToolDef<Ext = {}> {
  name: string;
  description: string;
  params: JsonSchema;
  output?: JsonSchema;                                   // the result's shape; validated on every call
  before?: (args: JsonObject, ctx: Ctx & Ext) => JsonObject | Promise<JsonObject>;
  handler?: (args: JsonObject, ctx: Ctx & Ext) => Json | Hold | Promise<Json | Hold>;
  after?: (result: Json, args: JsonObject, ctx: Ctx & Ext) => Json | Promise<Json>;
  // needsApproval, runsOn, to, timeout, retry as today
}
```

- **The handler is the unit an intercept replaces, and its result is what the step
  records.** `before` prepares the arguments; `after` shapes the result and does the
  tool's state management through `ctx`. Both are behavior code under `receive`'s rule:
  deterministic given their inputs, their own host calls recorded. On a replay, a stub, a
  generated or a fuzzed result, the hooks run again over the answered result, so the
  actor's state is derived the same way from a mock as from the real call. The SDK's docs
  say it plainly: effects and parsing in the handler, state in the hooks, because the
  handler is what a mock stands in for.
- **`output` is JSON Schema**, as `params` is, validated by the node's subset
  (`jsonschema/`); an author who writes Zod converts on their side as for `params`. The
  node validates every result against it, live or answered, so the real tool and its
  mocks are held to one contract, and a live result that breaks it is a tool error
  (`tool.invalid_output`, not retryable) the model never sees as garbage. `generate` and
  `fuzz` require it.
- **A mock tool** is a tool with `output` and no handler: like a client tool (`runsOn:
  'client'`, answered by the client), it is answered by someone else, here a generator or a
  stub. Whether a node runs one is the environment's decision through the revision check
  (`catalog.CheckRevision`, as a missing capability is refused): `tools.mock: generate |
  refuse` in the environment's settings, so a dev node answers it with the model and
  production refuses the revision. A prototype registers its tools with a description and
  a schema first, and writes the handlers when the flow is right.

```mermaid
flowchart LR
    M[model asks for tool t] --> B[before: args]
    B --> I{intercept for tool:t?}
    I -- live --> H[handler: effects through ctx,<br/>each a recorded call,<br/>each a cutpoint of its own]
    I -- recorded --> R[the origin's result]
    I -- stub / generate / fuzz --> G[the answered result]
    I -- fault --> F[the failure]
    H --> V[validate against output]
    R --> V
    G --> V
    V --> A[after: shape, state through ctx]
    A --> S[(step: the handler's result recorded)]
    F --> S
```

## 6. The run

The run is the one aggregate with a lifecycle. It belongs to the evals module and drives
the kernel through use cases the root hands it (`evals.Host`: fork, import, open, feed,
terminate, compare, archive, purge), the way the schedules module fires through its
`Poster`.

```mermaid
stateDiagram-v2
    [*] --> planned: a set or an inline case, variants, a baseline, a policy
    planned --> running: trials forked or imported, up to the policy's parallelism
    running --> running: a trial meets its until, is terminated, read, checked, compared; the next cell starts
    running --> judging: every cell has a result and a judge is named
    running --> done: every cell has a result and no judge
    judging --> done: the judge's trials have scored every result
    done --> [*]: trials archived and purged (unless kept); results and the summary stay
    running --> failed: a cell cannot be forked (incompatible, the prefix gone) or the run is cancelled
    failed --> [*]
```

- **Parallelism** is the policy's: cells are independent sessions and the node runs them
  concurrently, so the bound is the model gateway's rate, not the kernel. A multi-node deployment
  spreads them as it spreads any session.
- **Cost accounting**: a trial's spend is on its own session as always (a trial never enters
  the spend record); the run sums its cells' meters into its summary, so the author sees
  what the experiment cost. With a tolerant replay the prefix is free and a cell pays for
  the calls past its point.
- **What a hundred variants cost**: a hundred skinny row sets sharing one set of bytes
  (`ledger_blob`, 2026-10-21), a hundred live calls at the point, and after scoring, a
  hundred results of a few kilobytes each. The database holds the trials only while the
  run is running.
- **The A/B run** forks live sessions or admits fresh ones as trials on the candidate, with
  `until: none`, and scores by outcome when each closes; it is a run that may stay running
  for days, and its policy says what fraction of new sessions it takes.
- **Failure**: a cell that cannot start (the prefix is gone, the variant is incompatible
  with the copied roots) fails the cell, not the run, unless the policy says otherwise;
  a trial whose turn crashes is a result with `end_reason`, compared like any other.
- **Rest and the cell's deadline** (2026-10-28, `docs/2026-10-28-report-field-test.md` finding
  15). A trial is at rest (`usecase.AtRest`) when every live actor's newest step is final
  and every message to a live actor is consumed, except a message the actor's wake policy
  will not act on: one its `wake.on` excludes (and that neither always wakes, nor wakes
  immediately, nor answers a held call) waits for a listed kind and is never consumed
  without one, so it no longer keeps the trial from rest. Each actor's policy is its own
  row's (`domain.WakeOf`). The ledger row does not name the binding that delivered it, so
  `client_event` in `on` is taken to match any message from no actor and `wiretap` any from
  an actor: the guess errs toward not at rest. A cell has a deadline besides: the policy's
  `cell_timeout` (a duration, `5m` by default; `arbor eval run --cell-timeout`), from the
  trial's start on the node's clock to its end (at rest, its until, its feed done). Past it
  the cell fails with `end_reason` `timeout: the trial did not come to rest within 5m`,
  its trial terminated and purged as a failed cell's is, and the run goes on (fail fast
  applies as to any failure). A node that boots again resumes a running cell under the
  deadline its trial started with. A recorded feed does not wait out the origin's timers in
  real time (2026-11-10, `docs/model.md` §2.12 "Replay"): the origin's time between its
  inputs is spent on the fork's clock (`Sessions.AdvanceClock`), the fork's timers within it
  firing as the clock passes them, and the cell waits only for the fork to take each and
  rest; the replay's `advanced_ms` and `timers` are the cell's. A run that hangs anyway is cancelled with `arbor eval
  cancel <run>`: it is failed `cancelled`, and every cell of it not yet done, running or
  never started, ends failed `cancelled`.

## 7. Checks and judges

A **check** is one of four shapes, each over the canonical form compare already produces
(`domain.Canonical`: keys sorted, ids numbered by first appearance, times replaced), so a
check written against one trial reads the same against another:

| slot | the check says | example |
|---|---|---|
| consumed | the step consumed a message of this kind, from this place | "consumed a `tool_result` from `search`" |
| recorded | a call of this name was made with these arguments (subset match), or this response text matches | "`lookup_order` called with `{order_id}`", "the reply mentions the refund" |
| sent | an outbox entry of this kind, for this audience, matching this | "a `say` to the customer containing `apolog`" |
| state | this path of the actor's state holds this value, or the state hash equals the baseline's | "`$.escalated == true`" |

plus the meter: cost, calls or tokens under a cap. A check is scoped to the subject actor
by its place in the forest (`domain.ForestPlaces`), as compare aligns, and to the steps
past the point. A verdict is pass, fail or not-applicable, with the step it was judged on.

A **judge** is an agent definition with a rubric, run in a trial of its own that is handed
the result it scores (the kept excerpt and, when a baseline exists, the baseline's) and
answers a score and a reason as structured output. Arbor ships two: a rubric judge (a
score from 1 to 5 against a rubric the case names) and a preference judge (A or B with a
reason). An app may declare its own. A judge's trial is a session of the judge's app, so it
is out of the live pool and stats like any trial, and its cost is counted in the run's
summary.

### 7.1 The check reference

(2026-10-28, `docs/2026-10-28-report-field-test.md` findings 13 and 14; the code is
`module/evals/check`: `Check`, `slotFields`, `parse`, `Evaluate`.) A check is one JSON
object: its `slot`, the fields of that slot, and the common fields. A case's checks are
parsed when the case is written (`POST …/cases`, `arbor eval case add --check`, and the
probe's): a field no check has, or another slot's, refuses it with `req.invalid.check`
and a detail naming the check by index (`checks[1].agent: "agent" is no field of a
check`). The run parses them again at each cell.

The common fields:

| field | means |
|---|---|
| `slot` | required: `consumed`, `recorded`, `sent`, `state`, `meter` or `recovered` |
| `name` | the verdict's label; absent, one is made from the check (`sent reply to all matching refund`) |
| `actor` | the actor the check reads: a forest place as `domain.ForestPlaces` writes it (`/<definition>:<name>:<instance key>`, under its parent's place), else the first actor (in creation order) with that name or definition; absent, the session's entry root (`Side.actor`). A meter check reads the actor and its descendants |
| `not` | inverts pass and fail, never na; on `recovered`, "the actor never faulted" |

The slots, each with its fields (`slotFields`):

| slot | fields | passes when | example |
|---|---|---|---|
| consumed | `kind` (equal to the message's kind), `from` (the sender: a forest place, a name, a definition, or `client` for a message from outside); one at least | a step of the actor past the point consumed such a message | `{"slot":"consumed","kind":"user_msg","from":"client"}` |
| recorded | `call` (equal to a call's name) with `args` (an object: a subset of the call's canonical arguments, an array element by element at the same length, anything else equal), or `text` (a pattern over a reply's text); a call or a text, not both | a step recorded such a call or reply | `{"slot":"recorded","call":"lookup_order","args":{"order_id":"A1"}}` |
| sent | `kind` (equal to the entry's kind), `to` (the audience: `all`, a role by its name or `role:<r>`, `participant` for any one participant, or an actor (place, name, definition) for a message), `match` (a pattern over the payload's canonical rendering or any string in it), `once` (true: no two such entries alike, kind, audience and payload); one at least | a step sent such an entry (with `once`: none was sent twice) | `{"slot":"sent","kind":"reply","to":"customer","match":"/refund(ed)?/"}` |
| state | `path` (`$.a.b[0]`) with `equals` (JSON-equal; `null` is a value), or `hash: "baseline"` | the state the actor ended with holds the value at the path, or its hash equals the baseline cell's (na without a baseline) | `{"slot":"state","path":"$.escalated","equals":true}` |
| meter | `counter` (`cost_micros`, `calls` model and tool calls, `tokens` in and out, `steps`, or any counter a step's meter holds; lower snake case) and `max` (an integer, 0 or more), both required | the counter summed over the actor's and its descendants' steps past the point is at most `max` | `{"slot":"meter","counter":"cost_micros","max":20000}` |
| recovered | none | a final step that parks nothing came at or after the step carrying the actor's last fault (a `turn_crashed`, a park); it fails when the actor never faulted | `{"slot":"recovered","actor":"support"}` |

A **pattern** (`text`, `match`) is a substring, or a Go regular expression (RE2 syntax)
between slashes (`"/refund(ed)?/"`); the parser refuses one that does not compile. Every
other string field is compared for equality, `equals` as JSON, `args` as a subset. A check
passes on the first of its actor's steps past the point that holds it and fails on the
last when none does; it is na when no actor stands where `actor` says or the actor took
no step past the point (a meter check: neither it nor a descendant did).

## 8. Where it lives


A resource module, `module/evals` (`docs/2026-10-04-design-resource.md`), with the five faces:

- **lifecycle**: nothing to copy on a fork; on a session's archive, nothing; on a purge of
  an origin, the cases that hold prefixes from it are unaffected (they hold the file, not
  the session).
- **store**: `evals_case`, `evals_set`, `evals_variant`, `evals_run`, `evals_result`, with
  memory, SQLite and Postgres implementations and a contract suite, on the node's handle;
  prefixes in the node's `ArtifactStore` under the module's home.
- **routes**: cases, sets, variants, runs and results per app under the module's prefix;
  a run's results as a page; a probe as one call ("fork this session here with this overlay
  and these stubs, until reply") that returns the result when it is in.
- **actions**: `evals.read`, `evals.write`, `evals.run` (operator-class; a run forks
  sessions and reads their ledgers, so it acts with `sessions:read_all`).
- **views**: the run's summary (cells, verdicts, scores, cost) and a cell's compare.

Around it: `arbor eval` (`run <set|case> --variant … --baseline …`, `probe <session> --at
… --overlay …`, `case add`, `set …`, `results <run>`; the CI entry is `arbor eval run` with
a non-zero exit on a failed cell); a console page per run with the compare view per cell
and a "re-run from here" action on a step of the timeline that is the probe; the schedules
module to run a set nightly; the outbound module to post a run's summary to a webhook; the
drafter grows the tuner's job of proposing variants and cases from a chat
(`docs/2026-10-07-design-drafter.md`). The tuner is a shipped app acting within the operator's scopes,
as the drafter is; nothing in evals is a Go extension point. (Superseded 2026-10-25: the
drafter is removed and the tuner is the external coding agent over `arbor eval`, §9 E7.)

**Why in the runtime and not a service above it.** The stance for applications (`docs/model.md`
§6) would put the orchestration above the node, and the primitives it drives (the fork,
the replay, the intercepts, the caps, compare, the kind) have to be inside whatever sits
on top. The module ships in the binary for two reasons: `arbor eval run` on a fresh node is
one process with no dependencies, which is the CI story, and the judge is an agent, which
the node runs anyway. The condition that keeps this honest is the drafter's: the module
drives the kernel through the same use cases the operator routes expose, so an eval
platform of someone else's can be built above Arbor from the API with nothing missing.
The risk is the result store growing into a product with history and dashboards; it stays
small, and a run's results export as one file.

## 9. Build order

Four waves. The first two are small and land in the kernel and the loop; nothing in the
module is built until they do, because every use case above needs them.

### Wave 1: the kernel's and the SDK's (parallel, each its own task)

- **K1 Kind.** `Session.Kind`, the column in every store, the filter, the facet, the stats'
  exclusion, the retention rule; `arbor.trial` and `arbor.fork_at` removed; `ForkSessionCmd
  .Trial` and `CreateSession` set it. Edits `docs/model.md` §2.12 "Trials" and §5.
  Built 2026-10-21: as briefed, with `SessionFilter.Kind` `""`/`live` | `trial` | `any`
  (`GET /v1/sessions?kind=`, the operator's listing; the brief's `GET /v1/admin/sessions`
  is that route), a fork of a trial always a trial, a trial neither refused nor counted by
  a partition's mode, the kind in the archive header (version 7), and the facet edited in
  `docs/model.md` §7 (the stats in §5.1) rather than §5.
- **K2 Overlay and until.** `ForkSessionCmd.Overlay`, `.Until` (the step cap written at
  the fork), the same on `CreateSession`; `params.fork.overlay`; the validation and
  `req.invalid.overlay`. Edits §2.12 "Fork onto a revision".
  Built 2026-10-21: as briefed, with the overlay pinned into the params (the prompt pins'
  text, the models, `params.tool_defs` the script host puts over the bundle tool of that
  name), never the manifest; the bundle's script tools are not in the manifest, so a tool
  name is checked against the platform's (refused) and otherwise taken on trust (a name the
  bundle lacks overlays nothing); the until is `ForkCmd.Caps` in the fork's transaction,
  beside the steps cap; an open's overlay or until is `--dev` only for a live session; the
  docs are §2.12 "An overlay" and "An until" rather than "Fork onto a revision".
- **K3 Intercepts.** `ForkSessionCmd.Intercepts` and `.Seed` replacing `Tools`, `Stubs`,
  `Model` and `Strict`; the modes `live`, `recorded` (with `tolerate` in `loop/replay.go`
  and `strict`), `stub` and `fault` on the model, tool, module and http cutpoints; the
  call's mark; `arbor session fork --intercept`. `generate` and `fuzz` follow S1. Edits
  §2.12 "Replay" and §3.1.
  Built 2026-10-21: one table, `params.intercepts`, on a fork and a fresh trial alike,
  with `seed` and `scenario` beside it; `tool` and `model` with no name are every tool's
  and every role's row; a recorded row's `tolerate` holds through `through` (default the
  fork's position, so it matters for a replay from an earlier point); `recorded` on
  `module` and `http` and every `kernel:` cutpoint (`unavailable.intercept`) are not
  built; one mark, `intercepted: <mode>` (S1's `answered` renamed), on the record of the
  call it answered plus a `loop.intercepted` note for the sandbox's calls; the seed is
  keyed by the actor's definition and the call, never the session id; §2.12's "Tool
  modes" and "Replay" became "Intercepts" and "Recorded".
- **S1 Tools.** `output`, `before`, `after` and the handler as the recorded unit in the
  SDK (a drafter bump); the node's result validation (`tool.invalid_output`); mock tools
  and `tools.mock` in the environment's settings and the revision check; then `generate`
  and `fuzz`. Edits `docs/scripting.md` "Script tools" and §3.1. *Built 2026-10-21*, but
  `fuzz` (K3's mode, with the seed) and the `intercepted` mark: a mock's generated answer
  is marked `intercepted: generate` on its result item (K3's mark; S1 first wrote `answered`); the step records what the model read
  (`after`'s result) with the handler's beside it (`arbor.handled`) as the unit a replay
  answers with; a client tool's `before` runs when its answer arrives, so the client
  receives the model's arguments; JSON mode is a new `model.Request.Format` (the chat and
  responses APIs' JSON mode; Anthropic's instructions only), since §3 of the drafter's
  design names the editor's JSON mode, not the model's.

### Wave 2: import

- **K4 Import.** `usecase.ImportSession` over `archive.Read`, the header's definition
  digest, `POST /v1/apps/{app}/sessions/import`, `arbor session import`. Edits §2.13.
  *Built 2026-10-21*: one store method, `Sessions.ImportSession`, whose rows are
  `domain.PlanFork`'s over the archive's (`domain.PlanImport`); the header names the whole
  definition by reference (digest, app, release, revision; archive version 8) and the file
  gained each actor's own ledger (`index` lines, derived from the rows for a transcript
  without them), which the ledger's rows do not say and a trial's agent reads its history
  from; the options travel as JSON in `?options=` beside the file as the body; the
  imported session has no partition; modules restore through an optional
  `module.SessionImporter` (the owed `session_imported` call carries the export); `arbor
  session archive --at` writes a prefix (`GET …/archive?head=`), served for any session,
  not only an archived one.

### Wave 3: the module

- **E1 Store and entities.** Case (with prefix capture: archive the origin to its point
  into the module's home), variant, set, run, result; the contract suite.
  *Built 2026-10-21* (`docs/2026-10-04-design-resource.md` §7): as briefed, with the module the
  operator's and always on (no `uses.evals`; its routes a scope of their own,
  `Needs: operator`), the prefix captured through `usecase.ArchiveFile` and named by the
  SHA-256 of its bytes, a case cut at a point already captured reusing that file, a case
  a set lists not deletable, a run's status moves enforced by the store, and the run's
  start and cancel answering `unavailable.evals_run` until E2.
- **E2 The run.** The host hook, the lifecycle of §6, the untils of §5.4, parallelism,
  purge-after-score, the summary.
  *Built 2026-10-21* (`docs/2026-10-04-design-resource.md` §7 "The run"), with E4's probe call and
  `arbor eval`: as briefed, with the host acting as the evals service identity (the
  operator is the run's `started_by`), a cell's result written running so a node that
  boots again resumes its own runs on the same trials, a trial archived once scored
  and purged with its case's last cell, a prefix's recorded feed ending at its point (an
  import is no fork; a probe's fork replays its origin), the reply and turn backstop a
  policy field (`backstop`, default 8), the probe's case and variant inline on its run,
  `CompareQuery.FromB` for two trials of one prefix, and the run's marks as labels a
  trial carries undeclared (a probe's fork carries none).
- **E3 Checks.** The four shapes over the canonical form, scoped by forest place; verdicts.
  *Built 2026-10-21* as `module/evals/check` (`Parse`, `SideOf`, `Evaluate`,
  `Summarize`), the meter a fifth shape; the reading is compare's, moved to
  `domain.CanonicalSteps`; a step journals only the state's hash, so a state path is
  judged on the state the actor ended with, and a verdict names the actor's n-th step
  past the point with its position.
- **E4 Routes, CLI, console.** The probe call, `arbor eval`, the run page, "re-run from
  here" on the timeline. The probe call and `arbor eval` were built with E2.
  *Built 2026-10-21* (`docs/2026-10-04-design-resource.md` §7 "The console"): the app page's Evals
  tab, the run page with its summary and cells grid, the cell view (a drawer) whose
  compare is the module's summary with the full compare page linked while the trials
  are kept (the compare route gained `from_b`, `CompareQuery.FromB` on the edge, so the
  page reads each trial from its own point), and "re-run from here" beside "fork from
  here" on the timeline (not the raw ledger); planning a run and editing cases, sets
  and variants stay the CLI's and the API's.

### Wave 4: judgment and growth

- **E5 Judges.** The two shipped judges, the judge trial, scores in results.
  *Built 2026-10-22* (`docs/2026-10-04-design-resource.md` §7 "The judges"): as briefed, with the two
  judges one embedded app (the evals app, `arbor-evals` since E6, published at boot unless
  `--no-evals-app`), the answer
  a recorded call (each judge's one tool, `score`, whose arguments the run reads from the
  trial's ledger), the rubric the run's or the case's own, the preference judge's A and B
  drawn by the run's Random and mapped back to `baseline` or `cell`, a judge that cannot
  score an error on the cell and never a failed run, and the purpose `judge` removed (the
  judge is the run's field, any purpose may name one).
- **E6 The simulated user.** A feed kind that spawns a participant-playing actor bound to
  the subject's outbox, its replies posted as the participant, with a persona, a goal and
  a turn limit.
  *Built 2026-10-22* (`docs/2026-10-04-design-resource.md` §7 "The simulated user"): the user is not an
  actor in the subject's session but a trial of its own, of the shipped app (renamed
  `arbor-evals`, root `user`, `--no-evals-app`), driven by the run, which relays its replies
  to the cell's trial as given items (from the case's participant, else as the service) and
  the subject's replies back, until the user's `done` call, the limit or the case's until;
  `Result.Simulated` and the summary's `user_micros` keep what it did and cost.
- **E7 Harvesting and the tuner.** "Make a case of this step" in the console; the drafter's
  tuner proposing variants and cases; the A/B run's admission of fresh sessions.
  *Note 2026-10-25 (`docs/2026-10-25-design-agent-cli.md` §8): the tuner agent is retired as an
  in-house agent, with the drafter it was to live in. The tuner is the external coding
  agent, working over `arbor eval`: it reads `eval results`, proposes variants with `eval
  variant add --set`, runs them with `eval run --space`, and stages the winner with `eval
  variant promote`, under the person's permission rules (`docs/agent.md`). What follows
  of the tuner as a shipped app is superseded; the harvesting half stands.*
  *Decided 2026-10-23, not built.* The owner walked the jobs to be done for one fix (a
  support agent that should have transferred to a human and did not): gather the sessions
  that went wrong, pick the step before each went wrong, choose the variants to try, run
  them from that step with repeats, read the results, promote the best. The harvesting
  half is reshaped around a **collection**: a named, mutable list the operator curates
  before any case is captured, each item `{session, at?, note, added_by, added_at}` in
  the evals store (the `at` is "the step before it failed", the note says why; no
  structured reason yet). A collection is not a set: a set is captured cases, immutable,
  each a prefix copied out of the archive at `{session, at}` with the check template and
  the until applied; "make a set from this collection" is the capture, the set remembers
  its source collection, and a re-harvest captures only the items added since. The
  console adds a checkbox on the sessions list ("add to collection"), the same on a
  session's page, "add to collection at this step" on the timeline, a Collections tab,
  and the set page naming its source. **Search and collect** is a bulk static add of a
  label search's results (`label=k=v` on the sessions list), never a saved or live
  filter. The **collector** is a third root of `arbor-evals` given an objective and a
  pool (an app, a window, labels): it reads ledgers through the evals host and records
  one `collect` call per match with the `at` and a note, the run reading those calls from
  its ledger as it reads a judge's `score`; its items are marked as the agent's,
  removable by the operator, and capped. The tuner never promotes on its own (the owner
  wants an evolutionary mode later; it waits). The A/B admission is not a run rule: the
  ingress split (`docs/2026-10-23-design-ingress.md` §3.4) carries two revisions live and an
  observing run grades the closed sessions by revision; a variant is not a revision, it
  is promoted into a draft first (`docs/2026-10-23-design-overlay.md` §3.6).
- **E8 The tuner.** Repeats with seeds, the held-out part of a set, the objective and the
  ranking; the tuner's job in the drafter: propose, run, score, promote.
  *Built 2026-10-22 (the run rules and promote; the tuner agent follows)*
  (`docs/2026-10-04-design-resource.md` §7 "Tuning", "Promote"): as briefed, with a result still one
  per cell holding its repeats (each judged, the baseline repeating too), the seed the
  case's (0 when none) plus the index, the pass rate over passed and failed verdicts only,
  and the promote a draft published as the operator, a model overlay going to
  `agents.<name>.model` (an overlay's models are per agent) and a pending draft refused.
  *Promote changed 2026-10-25* (`docs/2026-10-23-design-overlay.md`, O2 and O3): it merges the
  variant's keys into the draft verbatim and publishes nothing, `from: latest|tested`,
  answering `base_diff` and the warning `base_moved` (§5.2); the run gained `space` and
  its resolution of every pointer at its start (§10).
- **E9 Chaos.** The `kernel:<fault>` cutpoints wired to the stores' fault switches on a
  `--dev` node, the `fault` schedule (`after`, `every`), the recovery checks.
  *Built 2026-10-22* (`docs/2026-10-04-design-resource.md` §7 "Chaos"): the kernel cutpoints are not
  the memory stores' switches but a decorator over whatever stores the `--dev` node runs on
  (the root's `chaos.go`, the same faults on memory, SQLite and Postgres), armed per trial
  by the fork, import and create use cases (`domain.KernelFaults`), counted per actor by
  step commit, the kernel's own crash markers and parks never faulted; a lost lease is the
  lease let go and the commit refused as the fence does; the schedule was already built on
  every cutpoint and is now proven on each; the recovery checks are `recovered` (a slot)
  and `sent`'s `once`, while "closed with an outcome" is a `sent` check of kind `outcome`
  and the cost a meter check, so neither is a shape of its own; `--intercept` takes
  `kernel:commit=fault,after:3` inline.

## 10. Tuning and chaos

**Tuning.** The destination is an app tuned for execution per dollar: reasonably accurate
and reliable, and cheap. The knob space is the configuration's keys: the model per agent
and per role, the prompts' text, the tools' text, the variables, the budgets, the
guardrails and the compaction settings are configuration, changed by a revision without a
script change, and the overlay (§5.2) brings the agent's part of it (`actor.`, `prompt.`,
`tool.`, `var.`) to a trial under the same keys. The tuner is an agent that walks that
space (since 2026-10-25 the external coding agent over `arbor eval`, not an agent Arbor
ships: §9 E7's note): propose a variant, run the set, score on the checks' pass rate, the
judges' scores and the cost, keep or discard, and promote the winner as a revision the
ingress ramp carries into production (`docs/2026-10-05-design-rollout.md`) while an A/B run measures
it live. Three rules it needs from the run:

- **Repeat.** Reliability is a distribution, so a run can repeat a cell N times; each
  repeat is a trial with its own seed, and a result aggregates them (pass rate, cost
  spread). A repeat under the same seed reproduces a cell exactly where the model is
  recorded or answered, and up to the model's own randomness where it is live.
- **Hold out.** A set names a held-out part the tuner never scores against while it
  searches, and the candidate it promotes is scored on it once. Tuning on a set overfits.
- **An objective.** A run may carry one: a weighted sum over pass rate, score and cost,
  with a floor on the first two; the summary ranks variants by it. The prior art is plain
  hyperparameter search and DSPy's prompt optimizers; nothing exotic.
- **A space** (built 2026-10-25, `docs/2026-10-23-design-overlay.md` §3.5, §3.6). Tunable is a
  property of a run, not of a key: a run's `space` (`Run.Space`, `arbor eval run --space
  key,...`) names the keys or key prefixes the tuner may patch (`actor.support.model`,
  `prompt.support`, `tool.transfer_to_human.description`), each under the overlay's
  prefixes (else `req.invalid.params`, field `space`). It defaults to empty: the tuner
  proposes nothing until the operator says what it may touch. It is validated, stored and
  shown; nothing consumes it until the tuner agent (E7) proposes variants within it. A
  developer who wants to recommend a space ships it in the bundle's defaults document.
- **One resolution per run** (built 2026-10-25, `docs/2026-10-23-design-overlay.md` §3.3). A run resolves
  every variant's prompt pointers once, when it starts (the base's document with the
  variant's overlay over it, `Host.Resolve`), into `Run.Resolutions`, keyed
  `<variant>.prompt.<id>` as `{text, from, version}` (an inline text resolves nothing),
  which the summary shows; every cell's trial pins that resolution and never resolves the
  pointer again, so its variants are compared like with like and a tag moved mid-run
  changes no cell. Outside a run a pointer resolves per session at its creation.

**Chaos.** The intercepts' `fuzz` and `fault` modes are the chaos tools, applied by a run
whose cases are ordinary and whose intercepts are the experiment: a tool that returns a
valid but arbitrary result, one that returns an invalid one, one that fails on the third
call, a model that times out, a cap reached early, a commit that fails, a lease that is
lost mid-turn (the kernel faults the in-memory stores model and `runtime/*_fault_test.go`
exercise). The checks say what must still hold: the actor recovered, the session closed
with an outcome, nothing was sent twice, the cost stayed under the cap. The seed makes a
chaos run reproducible, so a failure found by a random draw is a case the next day.

**The limit.** A branch inside a script is not a cutpoint, because the kernel never sees
it; the handler, its hooks and its effects are the grain. An author who wants to
intercept a decision of their own declares one, a named decision recorded as a call
(`ctx.decide(name, …)`), and it joins the table as `decision:<name>`. An extension, not
in this brief.

## 11. Not in this brief

- A declared decision cutpoint (`ctx.decide`), §10.
- A replay host outside a node (replaying an archive without a node) stays in item 7's
  left list; a case runs on a node.
- Statistical treatment of A/B outcomes (sample sizes, significance) is a judge's or an
  external tool's; the run keeps the numbers.
- Sharing cases between apps, and a public format for cases beyond the archive's shape.
- Cost: the Postgres re-key on read (`docs/history.md`, the capstone's build order, item 7) will show first on
  long-prefix trials read many times by compare; a cached re-key is the fix if it does.
