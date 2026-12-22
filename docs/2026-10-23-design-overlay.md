# Overlays: one configuration, addressed by key

**Design · built · written by the owner with Claude sessions.**

> **The gateway removed (2026-11-06).** The configuration's `gateway.{name}.` keys and
> `AppSettings.Gateways` are gone, and the overlay's refused prefixes no longer list
> them. The design that removed it is `docs/2026-11-06-design-exposure.md`: the session declaration
> (`bundle({ session: { roles, partition, exposed } })`) says how an app's sessions are
> made and which roots the outside reaches, each root's `.participants` is its gate, and
> the ingress carries the protocol and the outbound target. `docs/model.md` is the
> system as it is; the text below is the record as built.

> **Brief, 2026-10-23.** Written the same day as `docs/2026-10-23-design-ingress.md`, from the second
> half of the owner's reasoning exercise: the parts of a forest that can be changed without
> a code release (prompts, models, tool text, vars, limits) exist in two shapes today, the
> revision's configuration and the evals' overlay, and a third object, the prompt store's
> tag, exists to translate one into the other. This brief makes them one: a configuration
> is a document of keys, an **overlay** is a sparse patch of the same keys, a revision
> carries the whole document, a variant or a probe carries a patch over a base revision,
> and promote is a merge. Values may be pointers, resolved when a session is created. The
> tuner's search space is a list of keys. The second reshape of the app page; it runs
> after the ingress brief, not with it. Nothing here touches the kernel's step, ledger or
> bindings; the pin at session creation stays the one moment anything is resolved.

## 1. The problem

The owner's scenario: a support agent on a cheap model fires `transfer_to_human` half the
time it should. The operator wants to try a few more capable models, a prompt tweak and a
better tool description, run them against the sessions that went wrong, and ship the
winner. Today that walks through three shapes of the same idea:

- **The configuration** (`domain.AppSettings`): a nested record with a field per concern
  (`prompts` by id pointing at the store, `agents.<name>.model`, `vars`, `caps`, `models`
  by role, and the admission: gateways, roles, budgets, retention). A revision
  carries it whole.
- **The overlay** (`domain.Overlay`): `prompts` by id giving text, `tools` by name giving
  description and parameters, `models` by agent name. Pinned over a trial's or a probe's
  definition at creation (`PinOverlay`), never written to the catalog.
- **The prompt store** (`catalog_prompt`, `catalog_prompt_tag`, six admin routes): versions
  and tags, reached from a revision only through a `prompts.<id>: store:<id>@<tag>`
  override. Promote (`module/evals/promote.go`) exists to translate an overlay into this:
  a store version, a tag named for the variant, a settings line that follows the tag, and
  `agents.<name>.model` for the model. It refuses a tool overlay outright
  (`conflict.evals_promote_tools`), because the configuration has no place for a tool's
  text, so the one knob the scenario most needs cannot be shipped.

Three more signs. `fromPromptService` and `WithPromptSource` are a third prompt source
with no implementation anywhere. The console's Configuration page mirrors the nested
record section by section, so the operator learns a tree to change one value. And the
four slots a variant can touch (prompt, model, tool text, and nothing else) are a
different list from what the configuration can change, so "what can I tune" has no
single answer.

## 2. What exists

> Corrected 2026-10-24 from a read of the code before V0 (`docs/2026-10-24-report-overlay-verification.md`);
> where this section and the code disagree, the code wins.

- `domain.AppSettings` (`domain/settings.go`): `Roles` (the role map, since the ingress
  program's R1, 2026-10-24), `Vars`, `Gateways` (a list overlaying the bundle's declarations by
  name; the name is required since R1), `Lifetime`, `Budget`, `Caps`, `Steps`, `Model`,
  `Models` (by role), `Agents` (`AgentTuning`: lifetime, model, guardrails, caps),
  `Capabilities`, `Guardrails`, `Ranger`, `Loop`, `Tools` (the mock policy), `Prompts` (id →
  reference), `Artifacts`, `Retention`, `HTTP`, `Schedules` (environment-only, read live).
  Validated by `ValidateSettings` against the manifest, which checks an `agents.<name>` key
  against every definition, agents and plain actors alike (V0's B5). `catalog.SettingsSchema()`
  is hand-written, kept in step with the type by a reflection drift test; the console's
  Configuration tab is one JSON editor over the whole document validated against the JSON
  Schema built from it, plus a form for the role map. There are no section pages.
- `domain.Overlay` (`domain/overlay.go`): `Prompts map[id]text`, `Tools
  map[name]ToolOverlay{Description, Params}`, `Models map[agent]ModelConfig`;
  `Check(manifest)`, `PinOverlay(params, manifest, overlay)`. Used by the probe, the fork,
  the import and every evals trial (`CreateSessionCmd.Overlay`, `ForkSessionCmd.Overlay`,
  `ImportSessionCmd.Overlay`). The overlay spells an agent's model `models.<agent>`, the
  configuration `agents.<name>.model` (V0's B7). The console's probe and fork modals overlay
  prompts only; it has no variant editor (variants come from the CLI and the route).
- Prompt references (`domain/prompt.go`): sources `file`, `store`, `service`;
  `PinnedPrompt{Version, Source, Text, Declared, Override, Overlaid}` written per declared id
  at creation (`pinPrompts`, `usecase/create_session.go`), then patched in place by
  `PinOverlay` (`Text`, `Overlaid`), which leaves `Version` and `Override` as the
  configuration's path wrote them (V0's B1); `loadPrompt(id)` and an agent's `instructions`
  read the pin. The `service` source has no implementation and no caller outside tests.
- The prompt store (`catalog/prompts.go`, the six `prompts.*` routes in `httpapi/server.go`,
  the console's Prompts tab and `promptOverride.ts`; no CLI). Its usage read counts the
  running sessions pinned to each version; which revisions point at a version or a tag the
  console derives itself from the newest revision views.
- Promote (`module/evals/promote.go` and the host's `evals_promote.go`, `POST
  …/m/evals/variants/{id}/promote`): refuses a tool overlay, writes a prompt overlay as a
  store version plus a tag `evals-<id>` plus a settings line, merges a model overlay into
  `agents.<name>.model`, and stages the app's live configuration (not the variant's base)
  onto the newest revision, then publishes (V0's B2, B3, B11, B12). The draft
  (`catalog.Draft`, whole document; `catalog.DiffConfiguration` by JSON path against the
  live configuration); the review's settings checks live in `ReviewDraft.checkRelease`.
- The run (`module/evals`): a trial re-resolves every prompt pointer at its own creation;
  the run records no resolutions (V0's B4). The run's objective, repeats and holdout
  (`docs/2026-10-21-design-eval.md` §10, built as E8).

## 3. The model

### 3.1 One configuration, flat keys

The configuration is one JSON document whose leaves are addressed by dotted keys. The
document's shape *is* the key space: a key is the path to a leaf, so the console, the
CLI, a patch and the schema all speak the same names.

| Prefix | Keys | Of |
|---|---|---|
| `app.` | `lifetime.*`, `budget.*`, `caps`, `steps.{cap,grace}`, `guardrails.*`, `ranger.*`, `loop.*`, `tools.mock`, `retention.*`, `artifacts.{kind}.*`, `model.*` (the app-wide model) | admission and limits |
| `gateway.{name}.` | `kind`, `path`, `agent`, `roles`, `grants`, `partition`, `events`, `outbound` | an entrance the bundle declares (`bundle({ gateways })`, `docs/2026-10-23-design-ingress.md` §3.1 as amended 2026-10-23); its declaration is the key's default, and the document cannot add a gateway the bundle did not declare |
| `role.{role}` | a list of admits, each `{audience?, attrs?}` or a bare audience | who holds a participant role in this deployment; the one place the deployment's identities meet the code's roles |
| `model.{role}.` | a `ModelConfig` per named role | the roles a bundle's defaults may name |
| `actor.{name}.` | `model.*`, `lifetime.*`, `guardrails.*`, `caps`, `tools.{tool}` (`true`/`false`: the agent may or may not load it) | one actor by its declared name; the model and tools keys are refused on an actor that is not an agent |
| `prompt.{id}` | a prompt reference or `{text}` | one declared prompt by its id, wherever it is used (an agent's instructions, `loadPrompt`, a skill) |
| `tool.{name}.` | `name` (what the model sees), `description`, `params.{p}.description` | one of the bundle's own tools by its declared name, for every agent that loads it |
| `var.{name}` | a string | a declared var |
| `schedule.{name}.` | `spec`, `partition`, `overlap`, `paused`, `ingress` | a declared schedule |
| `capability.{module}` | `false` or `{hosts}` | a refusal of a host or resource module |
| `http.{endpoint}.` | as today | an endpoint's URL and headers |

Prompts and tools are keyed by their own declared ids, not under the actor, because a
declaration may be shared: two agents may use `prompt.style`, three may load
`tool.transfer_to_human`, and a hook may `loadPrompt('style')`. The console shows, under
each actor, which prompt and tool keys it uses, so the operator's view is still "the
support agent's knobs" (§7). The declared tool name is the tool's identity; `tool.{name}.name`
changes what the model is shown and calls, and the loop maps the call back to the
declared handler, so no second id is needed.

### 3.2 An overlay is a patch of the same document

```
Overlay = map[key]value        // sparse; RFC 7386 merge semantics; null removes
```

- A **revision** carries the whole document over the bundle's defaults.
- A **draft** is the base revision's document plus the operator's edits: the whole
  proposed document, as today, so each revision inherits everything the one before it
  said plus what changed. Nothing is re-stated to be kept.
- A **variant** is a base revision plus an overlay. A **probe** is a one-off overlay.
  Both may patch `actor.*`, `prompt.*`, `tool.*` and `var.*` only; a key under `app.`,
  `gateway.`, `schedule.`, `capability.` or `http.` is refused (`req.invalid.overlay`,
  detail the key): a trial changes what the agent does, never who may enter or what it
  costs.
- **Promote** is `merge(draft, variant.overlay)`: the variant's keys staged into the
  draft verbatim, reviewed and published as a revision like any other change. No
  translation, no tag, no refusal by kind. A pending draft is merged into, not replaced,
  and the review shows the variant's keys as the draft's changes with "from variant v3 of
  run 12" as their note. **The base question** (owner, 2026-10-24, V0's B12): the variant
  was tested over its base revision, the draft sits over the newest; the keys between them
  may have moved. Promote has two forms and the operator chooses. `from: latest` (the
  default) merges the overlay over the draft as it is, and the answer carries the diff of
  the variant's base against the draft's base, key by key, as the warning `base_moved`
  ("tested on r12, staging over r14; these keys differ"), shown before the publish. `from:
  tested` stages the base revision's document with the overlay over it, so the review
  shows every key that reverts as a change the operator is choosing. The console offers
  the two and Cancel; the warning's diff is the same list either way. A promote is never
  refused for a moved base.
- The **tuner's space** is a list of keys or key prefixes a run allows the tuner to
  patch (§3.6).

### 3.3 Values are pointers or text, resolved at creation

The owner's rule: a value may point, and the pointer is resolved when a session is
created, not when the revision is published.

- `prompt.{id}` is `"file:prompts/foo.md"` (the bundle's own file, what the declaration
  gives by default), `"store:foo@v4"`, `"store:foo@stable"`, `"store:foo@latest"` (the
  store, by version or by tag), or `{"text": "…"}` (inline, a probe's or a variant's
  usual form, allowed in a revision too). The `service` source and `fromPromptService`
  are removed.
- `actor.{name}.model.*` names a role or a model as today; the fleet's price sheet and
  the provider list are consulted at creation as today.
- `tool.{name}.*` is text, inline.

The session pins what it resolved (`PinnedPrompt` shrinks to `{text, from}` where `from`
is the pointer as written and the version it resolved to) and never reads it again. A
pointer that does not resolve blocks the publish and fails creation
(`not_found.prompt`), as today.

The consequence, stated so it is chosen with eyes open: a revision whose prompt points at
a movable tag is not reproduced by its number alone. Two sessions of `r12` opened a day
apart may run different text if `stable` moved between them. The session's pin is the
record, and the revision view shows what each pointer resolves to now (§7). An evals
**run resolves every pointer once, when it starts**, and pins that resolution for all its
cells, so its variants are compared like with like and a tag moved mid-run changes
nothing; the run's summary records the resolutions. A tag is therefore the prompts' label:
the movable layer over versions, as a label is over revisions and an ingress over both.

### 3.4 The checks

A key is checked against the release it will run with, at publish (the draft's review),
at `arbor settings set`, and at a variant's or a probe's creation:

- **A key that names nothing in the release** (`prompt.greeting` with no such
  declaration, `actor.ranger.*` with no such actor) is a warning, `unused`, as the prompt
  override is today: a draft may precede the release that adds it.
- **A key of the wrong kind** (`actor.ledger.model` where `ledger` is an actor that is not
  an agent; `tool.get_time.description` where `get_time` is a platform tool;
  `tool.foo.params.bar.description` where `bar` is not a parameter) is a block,
  `req.invalid.settings` with the key.
- **A pointer that does not resolve** is a block.
- **A variant's or a probe's key outside its allowed prefixes** is `req.invalid.overlay`.
- **A value's shape** comes from the schema, which is generated from the document's type
  as today, and gives each key its type, its enum (a model, a role, a module), its
  bounds and its default.

### 3.5 What is configurable, what is tunable

Everything in the document is configurable: `actor.support.caps`, `app.steps.cap`, a
role's admits, a schedule's spec. The operator sets any key in a draft, and the
flat key is the address in the console, the CLI (`arbor settings set
actor.support.model.model=claude-sonnet-4-5`) and the SDK's defaults document.

Tunable is a property of a run, not of a key. A run's **space** names the keys the tuner
may patch. It defaults to empty: the tuner proposes nothing until the operator says what
it may touch. A key under `app.`, `gateway.`, `role.`, `schedule.`, `capability.` or `http.`
cannot be in a space, since a variant cannot patch it. A developer who wants to
recommend a space ships it in the bundle's defaults document (`arbor.yaml`), overridable
like any default. Nothing in the bundle's code says what may be tuned.

### 3.6 The run's space, and the scenario

```
Run {
  …
  Space    []string          // keys or prefixes: "actor.support.model", "prompt.support", "tool.transfer_to_human.description"
}
Variant { Base Revision|Label; Overlay map[key]value; … }
```

The scenario, in these words. The operator harvests the sessions where the transfer did
not fire into cases (E7's harvesting; today a case per prefix by hand) with a check that
`transfer_to_human` was sent. They open a run over that set with three variants, each a
base of `r12` and an overlay: `{actor.support.model.model: "claude-sonnet-4-5"}`;
`{prompt.support: {text: "…"}}`; `{tool.transfer_to_human.description: "…"}`. The run
grades each cell by the check and the objective ranks the variants by pass rate and
cost. If the operator hands the run to the tuner instead, the run's space is those three
keys, and the tuner proposes variants within it. The winner is promoted: its overlay is
merged into the draft, reviewed, published as `r13`, and the ingress splits `r12` and
`r13`.

**A variant is not a revision.** A revision is durable, numbered, reviewed, and the thing
a session pins for life. A variant is a base revision plus a patch, costs nothing in the
catalog, exists for the run, and dies with it unless promoted. A hundred variants are a
hundred rows in the evals' store; one revision is a publish. Only what wins becomes a
revision.

### 3.7 The pin

Session creation takes the revision's document, applies the trial's overlay if there is
one, resolves every pointer, and pins the effective definition: the manifest's bytes as
the build made them, plus the params the engine reads (`PinOverlay` today: the prompts'
text, the tools' text and parameters, the models per agent, the vars, the caps). The
loop reads only the pin. This is what happens today for the overlay's three slots; the
change is that the revision's own document goes through the same door, so there is one
resolution path, not two.

## 4. Invariants to verify

The method of `docs/2026-10-22-report-eval-verification.md`: one test per assumption against the code as it
is, red is a finding, recorded in `docs/2026-10-24-report-overlay-verification.md`.

| # | Assumption | Today |
|---|---|---|
| B1 | A variant's overlay and a revision's configuration change an agent's behaviour through one code path, and a value given either way pins identically. | two paths (`PinOverlay`, the settings' prompt pin) |
| B2 | Every key a variant may patch can be promoted into a revision without translation. | tool text refused (`conflict.evals_promote_tools`); prompts via store tag |
| B3 | A promoted variant's revision pins the same text, model and tool definitions its winning trials ran with. | prompts yes; tools impossible; model yes |
| B4 | A run's cells resolve each pointer to one version for the whole run. | pointers resolve per trial at creation |
| B5 | A key naming an actor that is not an agent is refused at publish when it is an agent's key. | `agents.<name>` accepted for any name? to verify |
| B6 | A tool's model-facing name can differ from its declared name and calls still reach the handler. | no such knob |
| B7 | A configuration key and its console path and its CLI flag share one spelling. | three spellings |
| B8 | A draft inherits every key of its base revision unless the operator changed it. | holds (whole document) |
| B9 | The `service` prompt source has no implementation and no caller outside tests. | holds; to be deleted |
| B10 | A tag moved after a revision is published changes what new sessions of that revision run, and the session pin records which version. | holds for prompts; stays by the owner's decision, with the run's exception (B4) |

## 5. The catalog

- **The document.** `domain.AppSettings` is reshaped to the key space of §3.1: singular
  containers keyed by name (`gateway`, `actor`, `model`, `prompt`, `tool`, `var`,
  `schedule`, `capability`, `http`), the app-wide fields under `app`. `Gateways` becomes a
  map by name (the name is already required: the ingress program's R1, 2026-10-24). The
  Go type stays a struct, so validation and the schema stay typed; the JSON tags are the
  keys. `catalog.SettingsSchema()` emits the flat list with each key's type, enum,
  default and home, generated from the type as today.
- **Keys as values.** `domain.Overlay` becomes `map[string]json.RawMessage` keyed by the
  flat key, with `Check(manifest)` (the prefixes, the kinds, the names), `Over(document)`
  (the merge), and a `Flatten`/`Unflatten` pair between the key map and the nested
  document (`jsonmerge` for the merge semantics). `ToolOverlay` and the three slots go.
- **The prompt store stays**: versions, tags, the six routes, `latest` maintained by the
  store. `PromptSource` and the `service` source are deleted. The store's "usage" read
  answers which revisions point at a version or a tag, as today.
- **The draft** stages keys; `DiffSettings` is by key; the review lists changes as `key:
  old → new`, with a prompt pointer change also showing the resolved texts' diff.
- **Promote** (`module/evals/promote.go`): merge the variant's overlay into the draft
  (creating one when none), note "variant v3 of run 12", return the draft; publishing is
  the operator's, in the review, as for any draft. The body takes `from: latest|tested`
  (default `latest`, §3.2); the answer is `{draft, base_diff: [{key, tested, latest}]}`
  and, when the list is not empty, the warning `base_moved`. `CodePromoteTools` and the
  tag-naming go; `CodePromoted` and `CodePromoteBase` stay.
- **The run** gains `Space []string` and `Resolutions map[key]resolved` (what each
  pointer resolved to at start). `Variant.Overlay` is the key map.
- **The pin**: `PinnedPrompt{Text, From, Version}`; `SessionParams` carries the effective
  tool definitions and models as `PinOverlay` writes them today.

## 6. The use cases, the API, the CLI, the client, the SDK

- **`CreateSession`, `ForkSession`**: one resolution path (§3.7): document, overlay,
  pointers, pin. `CreateSessionCmd.Overlay` is the key map.
- **`PutAppSettings`, `StageDraft`, `ReviewDraft`**: take the document or a patch of keys
  (`PATCH /v1/admin/apps/{app}/draft {overlay}` beside the whole-document `PUT`), check
  §3.4.
- **Evals**: `Run.Space`, the run's resolution at start, `Variant.Overlay` as keys;
  `POST …/variants/{id}/promote` returns the draft; the tuner (E7) proposes within
  `Space`.
- **Routes**: the settings and draft routes keep their paths with the new document; the
  prompt routes stay; `PATCH …/draft` is new.
- **CLI**: `arbor settings get [key]`, `arbor settings set key=value …` (stages into the
  draft; `arbor draft publish` publishes, since 2026-10-25), `arbor eval variant add --base r12 --set key=value …`,
  `arbor eval run --space key,…`; the prompt commands stay.
- **@arbor/client**: no change (the configuration is the operator's).
- **SDK**: `fromPromptService` removed from `prompts.ts`, the d.ts, the lint and the
  docs; the defaults document in `arbor.yaml` uses the flat keys; `apps/drafter` and
  `apps/evals` defaults rewritten; `apps/drafter/package.json` and
  `scenario_drafter_test.go` bumped together.
- **Root options**: `WithPromptSource` and `Deps.PromptSources` removed; `WithSecretResolver`
  and `WithExchangeSink` stay.

## 7. The console

- **Configuration** becomes one searchable list of keys, grouped by prefix with the
  schema's sections as headings: key, value, the bundle's default, where it is used (for
  a prompt or tool key, the actors that use it), a dot and the old value when staged.
  Typing a key or a word filters. The Picker gives values their sources (models, roles,
  prompt versions and tags, modules).
- **An actor's view** (under Topology or the actor's page) shows the actor's keys:
  `actor.support.*`, the `prompt.*` ids its instructions and skills declare, the
  `tool.*` it loads, each editable in place, staging into the draft. The owner's "flat-ish
  list" and the per-actor view are the same list, filtered.
- **Prompts** stays the store: versions, tags, which revisions and which keys point where,
  with "Use in configuration" staging `prompt.{id}: store:{id}@{tag}`.
- **The draft review** lists changes by key; a pointer change shows the texts' diff.
- **The revision view** shows the document as published and, beside each pointer, what it
  resolves to now and what it resolved to at publish.
- **Probe and variants** use the same key editor as Configuration, restricted to the
  variant prefixes; a variant on the run page is shown as its keys; promote says "staged
  into the draft" and links the review.

## 8. Renames and deletions

No aliases, no compatibility (`CLAUDE.md` "No backwards compatibility"); the play node's
settings are re-put from the apps' `arbor.yaml` defaults.

| From | To |
|---|---|
| `AppSettings.Gateways []Gateway` (the name already required since R1) | `gateway.{name}` map |
| `AppSettings.Agents map[string]AgentTuning` | `actor.{name}.*` |
| `AppSettings.Prompts map[id]ref` | `prompt.{id}` (a reference or `{text}`) |
| `AppSettings.Vars`, `Models`, `Model`, `Capabilities`, `HTTP`, the app-wide fields | `var.{name}`, `model.{role}`, `app.model`, `capability.{module}`, `http.{endpoint}`, `app.*` |
| `domain.Overlay{Prompts, Tools, Models}`, `ToolOverlay` | `domain.Overlay map[key]value` |
| `PinnedPrompt{Version, Source, Text, Declared, Override}` | `PinnedPrompt{Text, From, Version}` |
| `PromptFromService`, `fromPromptService`, `catalog.PromptSource`, `WithPromptSource`, `Deps.PromptSources`, `CreateSession.Prompts` | removed |
| promote's store version, tag `evals-<id>`, `prompts.<id>=store:…`, `agents.<name>.model`, `conflict.evals_promote_tools` | merge into the draft; `conflict.evals_promote_draft` becomes a merge, not a refusal |
| the Configuration tab's section pages | the key list |
| `arbor settings` subcommands by section | `settings get|set key=value` |

Kept on purpose: the prompt store and its tags; the draft as a whole document; the pin
at creation; the schema generated from the type; `Variant.Base` as a revision or label.

## 9. Build order

After the ingress program (its I1 to I5), because both rebuild the app page and the
gateway's shape (`gateway.{name}`, name required) is shared. Verification first. Estimated
at Opus rates: V0 250k; O1 400k; O2 450k; O3 350k; O4 450k; O5 250k; about 2.2M.

### V0. Verification

Owns `docs/2026-10-24-report-overlay-verification.md` and new tests only. One test per assumption in §4
against today's code. Red is a finding; nothing is fixed here. *Built 2026-10-24*
(`38240a8` to `7688bf1`; eight rows red, B12 the owner's, decided `e9d0c01`).

### Wave 1 (parallel)

| # | Task | Owns | Deliverable |
|---|---|---|---|
| **O1** The document and the overlay | `domain/settings.go`, `domain/overlay.go`, `domain/prompt.go`, `catalog/settings_schema.go`, `catalog/prompts.go` (delete `PromptSource`), `catalog/draft.go` (diff by key), `jsonmerge` if a flatten helper is needed there, their tests, `apps/drafter/arbor.yaml`, `apps/evals/arbor.yaml`, `examples/seed/*/settings.yaml` | §3.1's document, §3.2's overlay as keys with `Check`, `Over`, `Flatten`; §3.4's checks; the flat schema; the drafts' diff by key; every default and seed document in the new keys. *Built 2026-10-24* (`09428cb` to `1d0f4f4`; B5 closed) |
| **O2** The pin and the run | `usecase/create_session.go` and `fork_session.go` (one resolution path), `usecase/settings*.go`, `usecase/draft*.go` (`PATCH`), `module/evals/{promote,run,repeat}.go`, `module/evals/store/*` (`Run.Space`, `Resolutions`, `Variant.Overlay`), `evals_module.go`, `options.go` and `app.go` (delete the prompt source option), their tests | §3.3's resolution and the run's one resolution; §3.7's pin; promote as a merge; `Space` on the run; the V0 tests green, one commit per assumption. *Built 2026-10-25* (`684b3a5` to `190498e`; B1, B2, B3, B4, B6, B11, B12 closed) |
| **O3** The edges | `httpapi/{settings,draft,prompts}*.go`, `cli/{settings,eval,prompts}*.go`, `sdk/src/prompts.ts` and `index.ts` (delete `fromPromptService`), `script/build/lint.go`, `script/tsgen`, `apps/drafter/package.json` + `scenario_drafter_test.go`, `docs/scripting.md`'s prompt and settings sections, `docs/2026-10-10-design-application.md` §6 | §6's routes and commands; the SDK without the service source; the lint's prompt messages. *Built 2026-10-25* (`1fd7ae9` to `32a1500`; B7 closed, the last red test) |

### Wave 2 (after wave 1)

| # | Task | Owns | Deliverable |
|---|---|---|---|
| **O4** The console | `web/src/features/apps/configuration/*` (the key list), `features/apps/prompts/*`, `features/apps/draft/*` (by key, text diffs), `features/apps/revisions/RevisionPage.tsx` (resolutions), `features/session/fork/ProbeModal.tsx` and `probeRequest.ts` (the key editor), `features/evals/*` (variants as keys, promote's new answer), `features/topology/*` or the actor page (the actor's keys), `infra/adminTypes.ts`, `infra/adminQueries.ts`, `ui/kit/pickerSources.ts`, tests and fixtures | §7 *Built 2026-10-25* (`dd7ee12` to `803038d`; the key list is the tab's default, the JSON editor its second view: the integrator's call, `docs/2026-10-24-report-overlay-verification.md` "After the program") |
| **O5** Docs and scenario | `docs/model.md` §2.12 (overlay), §5.1 (the document, the draft), §5.2 (settings), §6 (prompts, CLI); `docs/core-model.md`; `docs/2026-10-04-design-catalog.md` (a note); `docs/2026-10-21-design-eval.md` §5.2 and §10 (the space); `docs/2026-10-04-design-resource.md` §7 (promote, tuning); `docs/history.md` (why one document, why pointers resolve at creation, why variants are not revisions); `docs/tasks.md`; `CLAUDE.md`; an `arbortest` scenario: the §3.6 story end to end (three variants over `r12`, a run with a space, promote, publish `r13`, a session of `r13` pins the winner's text, a tag move changes a new session of `r12` but not the run's cells) | the docs say what is true; one scenario holds the model; the play node's apps re-put. *Built 2026-10-25* (`58b88e0` to the closing of `docs/2026-10-24-report-overlay-verification.md`; the scenario is `scnOverlayStory`, on every store; the play node's re-put is left to the main session, which owns the node) |

### Integration (main session)

Stack O1 → O2 → O3, one gate, merge; O4 and O5 in parallel, one gate each; then the
closing table in `docs/2026-10-24-report-overlay-verification.md`.

## 10. Not in this brief

- **Harvesting** ("make a case of this session or step" in the console): E7's, needed by
  the scenario's first step; specified with E7.
- **The tuner agent** itself: proposes within `Space`, never promotes without the
  operator's yes (owner, 2026-10-22); E7.
- **Per-actor prompt text** (the same `prompt.style` differing between two agents): a
  declaration question for the bundle (declare two ids), not a key.
- **Removing the prompt store** in favour of inline text only: considered and declined by
  the owner; pointers and tags stay as the prompts' movable layer.
- **A schema for `var.*` values** beyond string: the bundle declares vars untyped today.

## 11. Decisions taken here, for the owner to overturn

- Prompts and tools are keyed by their declared ids (`prompt.{id}`, `tool.{name}`), not
  under `actor.{name}`, because declarations are shared; the actor's view is a filter.
- A variant may patch `actor.*`, `prompt.*`, `tool.*`, `var.*` and nothing else.
- A run resolves pointers once at start; everything else resolves per session at
  creation.
- Promote merges verbatim into the draft (inline text stays inline) and never publishes.
- A gateway's name becomes required, so a key can name it.
- The space defaults to empty and is a run's, with a recommended space shippable in the
  bundle's defaults document.
- (2026-10-24, V0's B12) Promote applies the overlay over the draft's base, the newest
  revision, by default, and warns with the key-by-key diff of the variant's tested base
  against it; `from: tested` stages the tested base's document plus the overlay instead,
  its reverts shown in the review; the operator chooses, nothing is refused. B3 reads "the
  overlay's keys pin as the trial ran them; every other key is the draft's, and the diff
  from the tested base is shown before the publish".
