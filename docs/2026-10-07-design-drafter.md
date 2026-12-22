# Configuration as a document: the capability sheet, JSON mode and the drafter

**Design · superseded by 2026-10-25-design-agent-cli.md · written by the owner with Claude sessions.**

> **The gateway removed (2026-11-06).** The gateways the sheet and the drafter describe
> (their admission, audiences and paths) are gone; the sheet lists each exposed root and
> the roles its gate takes posts from. The design that removed it is
> `docs/2026-11-06-design-exposure.md`: the session declaration (`bundle({ session: { roles,
> partition, exposed } })`) says how an app's sessions are made and which roots the
> outside reaches, each root's `.participants` is its gate, and the ingress carries the
> protocol and the outbound target. `docs/model.md` is the system as it is; the text
> below is the record as built.

> **Retired in part, 2026-10-25.** §4.2 (the `drafter` bundle), §4.3 (the drafter in the
> console) and §7 (creating an app: the creator forest) are retired by
> `docs/2026-10-25-design-agent-cli.md`: Arbor ships no drafter and the console no longer creates apps.
> §2 (the capability sheet), §3 (JSON mode) and §4.1 (the `console` module) stand.

> **Brief, 2026-10-07.** Follows `docs/2026-10-05-design-rollout.md` (built 2026-10-05: the draft,
> labels, routes, the revision view, stats). The owner's finding after a second evening
> with the console: the configuration *document* is sensible (the RPG app's is a short
> JSON object) and the configuration *form* is not (fifteen sections, most of them never
> set). This brief replaces the form with three things: a page that says what an app can
> do, a schema-checked JSON editor, and an agent that drafts the changes. Owner decisions
> recorded here: the form is removed, not kept as a toggle; the drafter runs within the
> operator's own scopes and stages only, it never publishes; Arbor itself runs the drafter.

## 1. The finding

At the end of the day an operator is forming one JSON object, the configuration, and
publishing it with a code release as a revision. The form showed every field that *could*
be set, which for most apps is fifteen sections of defaults around four things that
matter: who may come in, which models, which prompts, what budget. The form made the
common case look like the hard case.

Two needs came out of it that the form never met:

- **Knowing what to ask for.** Before changing an app, a person needs a high-level
  overview of what the app is, what its actors do, who may use it and what it needs. An
  agent answers directed questions well; an overview is a page you read.
- **Making the change without the form.** Say what you want; something that knows the
  bundle, the prompts, the revisions and the rules produces the JSON; you review the diff
  and publish. In other systems the owner has called this an **AI drafter agent**.

## 2. The capability sheet

One page per app, per code release, generated from what the bundle declares, with the
bundle's own `README.md` as its opening. Nothing on it is typed in by an operator, so it
cannot drift from the code.

| Part | Source | Says |
|---|---|---|
| About | `README.md` shipped with the bundle (already rendered) | what the app is for, in the implementor's words |
| Actors | `manifest.roots`, `agents` | each root and template: agent or actor, its model role, the first line of its instructions (or the prompt id it reads), its tools with their descriptions (bundle tools, module tools, client tools), the modules it uses, what it spawns, what it wiretaps |
| People | `manifest.participants`, the gateways' admission | the roles, who may join as which, the gateways with their audiences and paths |
| A session | `manifest.inputs`, `labels`, `partition` | what a session takes when opened, the labels it keeps, how it is partitioned |
| Prompts | `manifest.prompts`, `prompt_files`, the configuration's overrides | each prompt the app reads: shipped, overridden by the store (which version), or a service's |
| Needs | `catalog.RequirementsOf` against the configuration | required vars, unmapped model roles, capabilities absent or refused, prompts a source cannot resolve: each with whether it is met |
| Configuration | the configuration document, read against `catalog.SettingsSchema` | the fields that are set, in prose ("sessions may spend $0.10; archived after 14 days; the `fast` role runs qwen3-30b through the gateway"), and one line: "everything else is the node's default" |

The sheet is one read, `GET /v1/admin/apps/{app}/sheet?release=vN` (default: the release
the newest revision runs, else the draft's, else the newest release, else, for an app with
builds and no release yet, its newest build, with `release` 0), returning a structured document (`usecase.CapabilitySheet`:
sections of rows, each row a label and either text or a small table) that the console
renders and the drafter reads. It is on the app's Overview above the stats, and in the
revision view for that revision's release. `arbor release sheet --app <app>` prints it as
Markdown, which is also the form the drafter is given.

A **configuration reference** is the other generated page: every field of
`SettingsSchema` with its description, type, example and default, grouped as the schema
groups them. It is the hover documentation in JSON mode (§3) and a page under the
Configuration tab's "Reference" link, so what *can* be set is readable without a form.

## 3. JSON mode

The Configuration tab becomes the document itself in Monaco (already in the console for
the code editor), with a JSON Schema generated from `SettingsSchema`
(`catalog.SettingsJSONSchema()`, served at `GET /v1/admin/apps/{app}/settings/schema.json`)
so Monaco gives validation, completion and hover docs from the same descriptions the
reference page shows. Rules:

- The editor shows the **draft's** configuration when a draft exists, else the live one;
  every valid edit stages (debounced `PUT …/draft`, as the form did); a document that does
  not parse or fails the schema is not staged and the error is shown inline.
- `conflict.draft_stale` and the review's blocks and warnings are shown as markers on
  the lines they name (the use case already names the field path; the editor maps a
  path to a line).
- Secrets round-trip as `[redacted]` and are kept by the node, as today; the editor marks
  a redacted value and refuses to stage a literal credential into a field whose schema
  says it is a secret (write `${NAME}` or `secret:<ref>`).
- A "Fill the defaults" action inserts a commented skeleton of the common four parts
  (audiences and gateways, model roles, prompts, budget) for an app whose configuration
  is empty; nothing else is scaffolded.
- The form (`features/apps/configuration/*Section.tsx`, `SchemaFields`, `Controls`,
  `ListRows`, `KeyValueRows`, the Pickers in it) is **removed**. The Prompts tab's
  Override…, the Revisions tab's Label as… and the Gateways tab's route editor stay:
  they stage the same document from where the thing is seen.

## 4. The drafter

An agent that makes the changes for the operator. It runs on Arbor: it is a bundle
shipped with Arbor, published at boot like the seeds, and its tools are a resource module
compiled into the node. The reasons: every change to an app's configuration then has a
session transcript (what was asked, what was read, what was staged, what it cost), the
drafter is metered and bounded like any agent, and it is the first system app, exercising
the framework on real work.

### 4.1 The `console` module

A standard-library resource module (`module/console`), declared by a bundle with
`uses: { console: {} }`. It has no store. Its tools, as one agent sees them:

| Tool | Does | Reads or writes |
|---|---|---|
| `read_sheet(app, release?)` | the capability sheet as Markdown (§2) | read |
| `read_configuration(app)` | the draft's configuration if a draft exists, else the live one, with what differs from the live one marked | read |
| `read_reference(section?)` | the configuration reference (§2) | read |
| `list_prompts(app)`, `read_prompt(app, id, ref?)` | the store's prompts and versions | read |
| `list_revisions(app)`, `read_revision(app, r)` | the revisions and one revision's view | read |
| `read_stats(app, by, window)` | the stats | read |
| `stage(app, patch)` | a JSON merge patch (RFC 7386, `jsonmerge`) over the draft: `configuration`, `labels`, `routes`, `release`, `note` | **the one write**: `StageDraft` |
| `review(app)` | the review: changes by kind, blocks, warnings (an app with no draft: an empty review, nothing changes and nothing blocks); also a method a bundle's code calls (`ctx.use('console').call('review', {app})`) | read |
| `discard(app)` | discards the draft | write, on the draft only |

A staged draft never holds a null: a field a merge patch sets to `null` inside a list it
replaces is dropped, and the configuration document read back omits an absent list. The
module's context face puts the app an agent's state names under `console.app` into its
window at every model call: its sheet (cut per section) and its configuration (§7.1).

There is no publish tool, and the module has no route or action that publishes. The
module imports only `domain` and `module` (`internal/boundaries`); it declares small
interfaces for what it needs (a sheet reader, a draft reader and stager, a prompt reader,
a revision reader, a stats reader, all over JSON) and the root wires the use cases into
them (`console_module.go` beside `memory_module.go`).

**Access.** A tool runs as the identity on the call (`module.CallInfo.Identity`, the
principal whose message woke the turn: the operator in the chat). The runtime takes it
from the speaker the platform stamped on the last user message of the batch (that
participant's subject, audience and scopes, `docs/model.md` §4.1 "The identity a turn
runs as": the scopes the operator's identity carried when they joined, refreshed when
they post with a different set, so a token granting more than the audience's row
counts); a turn no posted message woke runs as the session's creator. The root unions
in the scopes the node's authorizer gives that audience as well, and the use cases the tool calls
read that identity and decide with `domain.Identity.Refusal` as they do for the HTTP
edge. So the drafter can do exactly what the operator chatting with it can do, and
no more: an operator without `settings:write` gets a drafter that reads and explains but
whose `stage` is refused. No new scope, no service identity, no delegation beyond what
the kernel already stamps. A session of the drafter app is opened only through a gateway
admitting operator audiences.

### 4.2 The `drafter` bundle

`apps/drafter/app.ts`, shipped in the binary (`go:embed`, like the seeds), published at
boot as app `arbor-drafter` on every node (`--no-drafter` to leave it out). One agent,
`drafter`, instructions in `prompts/drafter.md`: the vocabulary of `docs/2026-10-05-design-rollout.md`
§2, the rule that it stages and the person publishes, the habit of reading the sheet and
the current configuration before proposing anything, the habit of saying what it staged
as a diff in words and pointing at the review, and refusing to invent a value it cannot
read (a model id, a secret). `uses: { console: {} }`, `.tool()` nothing of its own,
`model: 'drafter'` (a role the node maps; unmapped, the node's `--model`). Inputs: the
`app` the session is about, so one session drafts one app. Operators only.

### 4.3 In the console

The Configuration tab is two panes: the document (§3) and the drafter's chat. Opening the
tab opens, or resumes, the operator's drafter session for this app (one per operator per
app, found by its labels: `drafter.app`, `drafter.operator`). The chat is the session
page's exchange pane, reused: messages in, the outbox stream out, tool calls shown as
they are on any session. A `stage` by the drafter refreshes the document and the draft
bar. The session's cost shows in the pane's header, from the meter. Closing the tab
leaves the session; it closes on the app's lifetime like any other.

The drafter does not replace the review page: the diff, blocks, warnings and Publish are
where a person decides.

## 5. Tasks

As `docs/2026-10-05-design-rollout.md` §8: one worktree per task, disjoint files, the shapes above
as the contract, each task gating and committing on its branch. Opus for S1, C1 and C3;
Sonnet for the rest. Roughly 2M tokens in all.

### Wave 1 (parallel)

| # | Task | Owns | Deliverable |
|---|---|---|---|
| **S1** The sheet | `usecase/sheet*.go`, `httpapi/sheet*.go`, `cli admin sheet`, the sheet's Markdown writer | §2's read, per release, every part, with the needs computed; the Markdown form; tests per part on the memory stores against the seed apps (their sheets as golden files, so a bundle's declaration change is seen in its sheet). |
| **S2** The schema | `catalog/settings_jsonschema*.go`, `httpapi` `GET …/settings/schema.json`, `usecase/reference*.go`, `httpapi` `GET /v1/admin/reference/configuration` | `SettingsJSONSchema()` from `SettingsSchema` (a reflection test holds it to the struct as the schema's own test does; descriptions, examples, defaults, the secret marker on credential fields); the reference as a structured document; both pinned by golden files. |
| **C1** The `console` module | `module/console/*`, `console_module.go` (root), `internal/boundaries` list | §4.1: the tools with their schemas and descriptions, the narrow interfaces, `moduletest.Run`, the access test (an identity without `settings:write` has `stage` refused; nothing publishes); the root's wiring against the real use cases with an arbortest scenario: a bundle using `console` stages a patch and the draft has it. Depends on S1 for `read_sheet` only: stub the sheet reader behind the interface until S1 lands. |
| **W1** JSON mode | `web/src/features/apps/configuration/*` (replaced), the Monaco JSON setup | §3: the editor, staging, markers from the review and the stale conflict, redaction, the skeleton action, the "Reference" link; the form files deleted and their tests replaced; kit exceptions updated. Builds against S2's schema shape with a mock. |
| **W2** The sheet page | `web/src/features/apps/sheet/*`, the Overview's and the revision view's mounts, `features/apps/ReadmeSection.tsx` (folds into the sheet) | §2 rendered: the README first, then the parts; a "Needs" part with met/unmet marks; the reference page. Against S1's and S2's shapes with mocks. |

### Wave 2 (after C1, S1)

| # | Task | Owns | Deliverable |
|---|---|---|---|
| **C2** The drafter bundle | `apps/drafter/*`, its embed and boot publish, `--no-drafter`, the `drafter` model role | §4.2; `arbor build` on it in the gate; a scripted-model test that the drafter reads before it stages and stages a merge patch, not a whole document. |
| **C3** The chat pane | `web/src/features/apps/drafter/*`, the Configuration tab's second pane | §4.3: find-or-open the operator's session, the exchange pane reused, the document and draft bar refreshing on a `stage`, the cost in the header. |

Then: a live run on the play node (ask the drafter to override a prompt, split a gateway
and cap the budget; review; publish), and the sheet of the RPG app read by its owner.

## 6. Not in this brief

- The drafter editing a store prompt's text (a `write_prompt` tool): the next step once
  the first version has been used; the prompt page keeps its editor meanwhile.
- The drafter on a session ("why is this session stuck"): the same module with session
  reads; later.
- Approvals, or a second operator's review of a draft: the draft row has the fields;
  not built.
- Moving operator knobs (loop, ranger, caps, artifacts) out of the configuration into
  the bundle or the node: a model question the owner holds until the JSON mode has been
  used; the sheet's "everything else is the node's default" line is the first step.

## 7. Creating an app: the creator forest (2026-10-07)

The owner's second finding, after saving an app in the editor and finding no page for
it: creating an app should be a guided conversation, not a name modal and a template in
an editor. The first draft of this section had one agent following a fixed script; the
owner's objection (a deterministic workflow of questions is too inflexible) and his
suggestion (an agent per step, in Arbor's own terms) are the design: **a forest whose
root is a plain actor that routes, and whose children are one agent per step.**

### 7.1 The forest

The drafter app (`apps/drafter`) gains a second root, `creator`, reached through a second
gateway, `create`, operators only. One session creates one app.

- **The root is an actor, not an agent.** It holds the step order and the app's name once
  known, and nothing else of substance. It spawns the step's agent **exposed**
  (`ctx.spawn(step, { app }, { expose: true, wants: ['step.done'] })`: the parent's
  audience, the child's voice, the child's cost), so the step speaks to the operator
  itself, on its own outbox, and its words stream; the root never re-emits them (the
  first build re-emitted every reply whole, so nothing streamed, 2026-10-08). It forwards
  the operator's messages to the step (`ctx.send` to the child), and when the child
  reports its step done it closes it and spawns the next with a **kickoff** user message
  ("(begin: the operator has not spoken to you yet; …)"), so the next step speaks first:
  no "X is done. Next: Y" filler from the root. "Go back to people" is a report too: the
  child says `goto: people`, the root closes it and re-spawns `people`, whose kickoff says
  where the operator came from. The root's **projection** is the progress:
  `{ app, steps: [{ name, status: done|current|ahead, summary }], current,
  ready_to_publish, review: { changes, blocks, warnings } | null }` (the review read with
  the console module's `review` method once every step is done), which the console reads
  from the session like any actor's projection. No synthetic event.
- **The steps**, each an agent template with its own instructions (`prompts/create-<step>.md`)
  and only its step's tools:

  | Step | Asks and does | Tools |
  |---|---|---|
  | `purpose` | what the app is for, who talks to it, its name (checks the name is free); writes `README.md` | `list_apps`, `read_example`, `write_sources` |
  | `people` | roles, audiences, how a session opens; stages audiences, a gateway, roles | `read_guide`, `stage`, `read_configuration` |
  | `actors` | the agents and actors, what each does, what it spawns, what it must be able to do; writes `app.ts` (the bundle, tools, modules, client tools) | `read_example`, `read_guide`, `read_sources`, `write_sources`, `check_build` |
  | `prompts` | each agent's instructions, shipped as `prompts/<id>.md`; the model roles | `read_sources`, `write_sources`, `check_build`, `read_prompt` |
  | `limits` | budget, lifetime, model roles' mapping, retention; stages them. The mapping comes from the fleet's providers (`docs/2026-10-08-design-providers.md` §4): a provider and an offered model per role, with the prices in the proposal ("`fast` on `cf` · `qwen3-30b` at $0.30/M in, $0.90/M out"), staged as `models.<role>: {provider, model}` (and the model's default `reasoning`) after one confirmation; with no providers, the drafter's own mapping or the node's base model, and it says a provider would give a list | `list_providers`, `list_models`, `read_reference`, `read_configuration`, `stage` |
  | `build` | builds and checks, fixes diagnostics with the operator, tags the release when the operator says, runs the review | `read_sources`, `write_sources`, `check_build`, `release`, `review` |

  A step agent ends its step with a bundle tool, `finish_step({ summary, goto? })` (a
  summary up to 300 characters, a longer one cut, never refused), whose handler records
  the request in the agent's state; the agent's `afterTurn` hook then emits `step.done`
  (on its outbox; the spawn binding brings it to the root), and the root acts on it.
  **Every step knows the state without asking** (2026-10-08): the console module's
  context face puts the app's sheet so far (the newest build before any release, with the
  draft) and its configuration (the draft's, else the live one) into the window at every
  model call, bounded to a few thousand tokens, for an agent whose state names the app
  under `console.app` (the step agents set it at boot); the memory module puts the
  earlier steps' notes there (`uses: { memory }`, session scope, one declared note per
  step: `step.<name>`). So a step knows what was decided before it without the earlier
  conversation and without reading. Each step's instructions are eager (understand,
  propose defaults in one message, confirm, do, finish; one question only when something
  is undecidable; `limits` never asks for a model id, it proposes from the fleet's
  providers, else the drafter's own mapping or the node's base model) and carry the guide sections the step needs, copied
  line for line from `docs/scripting.md` and `docs/model.md` (a test holds each copied
  line to its section; each prompt stays under about 6k tokens); `read_guide` takes loose
  names for the rest.
- **What is written where**: sources go to builds (`write_sources` is the editor's Save:
  a build row, never a release); configuration goes to the draft (`stage`); nothing is
  published until the operator does. The operator may open the editor at any time; a
  step agent reads the sources back (`read_sources`) before it writes.
- **At the end**, the `build` step tags the release, stages it, reviews the draft and,
  when nothing blocks, tells the operator "ready to publish: press Publish"; the root's
  projection says `ready_to_publish`. The review page has the draft (configuration, and
  the code release it tagged) with Publish, which mints r1; only the person publishes.
  The app page then opens on its sheet.

What this exercises of the framework: spawn and close from an actor, an exposed child
speaking to the clients itself while its parent hears its `step.done`, working memory at session
scope, per-actor cost (the stats show what each step cost), and a fork at a step's spawn
("what if I had answered Actors differently"), all on a real job.

### 7.2 The page

`/apps/new` opens a session of the creator (`/apps/new?session=<id>` resumes one, and
the apps list shows creations in progress by the session's `creator.app` label). Two
columns, the left two fifths, the right three:

- **Left, top: the steps**, from the root's projection, as one row (a stepper): done,
  current (emphasized), ahead, each done step's one-line summary on hover (the current
  one's under the row); clicking a done step sends "go back to <step>".
- **Left, below: the chat** with the current step agent (the session's chat pane as a
  plain chat: the operator's messages and the replies, the root's or a step agent's own,
  each named by the step whose actor said it; a step agent's
  text streams in a live bubble as it replies; the root's kickoff to a step, a message
  starting "(begin:", is not shown; no spawn, report, status or tool-call lines, which
  the edits show; the bare composer: no agent picker, the root is the one addressee).
- **Right, top: what the app has so far**, as cards that open in a drawer. Files: the
  newest build's sources (the session's own newest write when it built that build, else
  the sources of the release that tags it; the node serves sources by release only),
  `app.ts` as code, `prompts/*.md` and `README.md` rendered. Configuration: the draft's
  sections that are set (the live record when there is no draft): audiences, gateways,
  roles, model roles, budget, lifetime, prompt overrides, each a small table, never the
  whole JSON. An "open in the editor" link once there is a build.
- **Right, below: the edits as they happen**: the forest's tool calls from the session's
  steps (every actor's, since the step agents are the ones working), newest last, each
  one line that opens: a write as the files it added, changed and removed with their
  diffs against the sources before it, a build check with its diagnostics, a stage as
  "field: from → to" lines, a release as its tag, `finish_step` as the step's summary, a
  refused call in red with its reason. Reads (`read_*`, `list_*`, `recall`) show only
  with "show reads". The person watches the agents work.

When the root's projection says every step is done, the left column ends in the
draft's review in brief (its changes, blocks and warnings, each block listed) and
**Publish**, inline (`POST …/draft/publish`; a block disables it), then "Published rN"
with **Open the app** and a link to the revision; the review page stays a link.

### 7.3 What it needs

- **Seven more `console` tools** (built: `module/console/sources.go`, `console_sources.go`): `read_sources(app)`, `write_sources(app, files)` (a build;
  returns the diagnostics), `check_build(app)`, `release(app, note)` (tags the newest
  build; only the `build` step holds it), `list_apps()`, `read_example(name)` (a seed's
  sources and README; the seeds are the examples) and `read_guide(section)`
  (`docs/scripting.md` by section). Sources are text; a write is idempotent on the call.
- **Diagnostics a model can act on**: each lint names its file, line and what to change
  (an audit of `script/build/lint.go`'s messages). The loop's quality is the
  diagnostics' quality.
- **The creator forest** in `apps/drafter`: the root actor, the six templates with their
  instructions, `finish_step`, the memory notes, the `create` gateway; a scripted-model
  scenario that walks every step (one message each) and ends with r1 published; a
  second that goes back a step.
- **The page**: `features/apps/create/*`, reusing the chat pane, the sheet rows and the
  review page; the diff view for writes. "New app" on the apps list opens it.
- If the SDK lacks a way for an actor to close a child, it gains one (`ctx.close(child)`),
  with a test; the agent's `close` tool shows the shape.

Nothing in the kernel. Three tasks: the console's source tools and the diagnostics audit
(Go), the forest (the bundle, TypeScript, maybe one SDK addition), the page (web); the
shapes above are the contract.
