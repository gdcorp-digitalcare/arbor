# Rollout: code releases, configuration, revisions and gateways

**Design · stands · written by the owner with Claude sessions.**

> **The gateway removed (2026-11-06).** The gateways this brief routes traffic on, and
> their admission, are gone; the ingress had already taken their routing (2026-10-24).
> The design that removed it is `docs/2026-11-06-design-exposure.md`: the session declaration
> (`bundle({ session: { roles, partition, exposed } })`) says how an app's sessions are
> made and which roots the outside reaches, each root's `.participants` is its gate, and
> the ingress carries the protocol and the outbound target. `docs/model.md` is the
> system as it is; the text below is the record as built.

> **Superseded in part (2026-10-24).** §4, §6 and §7 are superseded by the ingress brief,
> [`docs/2026-10-23-design-ingress.md`](2026-10-23-design-ingress.md), built through its I5: which revision a new
> session gets is an ingress's (a named binding beside the revisions), not a gateway's
> route; the canary header and `catalog_route` are gone. The rest (the draft, revision
> navigation) stands. `docs/model.md` §5.1 is the catalog as it is.

> **Brief, 2026-10-05.** Written from the owner's first real session with the console
> (the care app, prompt overrides, releases). Everything worked; the editing story did
> not. This brief fixes the vocabulary, gives the console one editing model, moves
> traffic routing onto gateways, and divides the work into tasks that can run in
> parallel. `docs/model.md` §5 is the catalog as it is; where this brief changes it,
> the task that lands the change edits §5. Nothing here touches the kernel.

## 1. What went wrong

Each page writes straight to its own store: the Prompts tab to the prompt store, "Edit
Settings" to the settings record, "Publish revision" to the revision table, a pointer
move to the pointer table. The revision, which is the only thing a session can run, is a
separate ceremony the operator has to know about. Overriding one prompt took four
places (the bundle's default, a store prompt with the same name, the settings modal's
ninth section, a publish from the releases table) and nothing on the way said so.

The model under it is right: a session pins code and configuration together, for
life, and that pin is the revision. What is wrong is that the console shows the app as
a mush of "current settings, current pointers, newest release" instead of as a series
of revisions with a draft on top. The fix is one editing model: **stage changes
anywhere, see them in one place, publish them as one revision.** (The owner's
reference is Akamai's property manager; git's working tree and commit is the same
shape.)

Two more things were found half-built: the traffic ramp (a kernel-side draw with no
operator surface and no reporting) and revision navigation (a revision exists but the
console cannot show the app as of one).

## 2. Vocabulary

The console says these words and no others for these things. The API keeps its names
where they already match; renames are listed in §7.

| Word | What it is | Who makes it | Identity |
|---|---|---|---|
| **Build** | the compiled bundle | every save in the editor, boot, `arbor run` | content digest |
| **Code release** | a build the developer tagged as ready, with a note | a developer | `v3`, monotonic per app |
| **Configuration** | everything an operator changes without a code release: audiences, vars, model roles, prompt overrides, budgets, lifetimes, guardrails, imports, retention, and the gateways' admission (what `AppSettings` holds today) | an operator, through the draft | `#7`, the settings record's version, shown as the configuration's number |
| **Draft** | the pending changes to the configuration, the code release and the routing, not yet published | an operator, from any tab | one per app |
| **Revision** | what a session runs: one code release and the configuration as it was when published. A session pins its revision for life. | publishing the draft | `r12`, monotonic per app; shown as "r12 · code v3 · configuration #7" |
| **Label** | a name on a revision, movable: `stable`, `canary`, anything. `latest` is kept by the system on the newest revision. | an operator, through the draft | `^[a-z0-9_-]{1,32}$` |
| **Gateway** | where sessions come from: a surface of one root agent with a path, audiences, roles, and a **route** that says which revision a new session gets | an operator, through the draft | its name |

"Pointer" and "ramp" are retired. A label is a git tag; a route is what a pointer with a
ramp was trying to be, moved to where traffic actually enters.

The app page is organized by these words, in this order, as tabs:

`Overview · Code · Configuration · Revisions · Gateways · Prompts · Sessions · <module tabs>`

- **Code**: builds and code releases, "Editor ↗", the declaration diff between two
  releases. The developer's tab. Nothing here publishes.
- **Configuration**: the settings, as a page with left navigation over the schema's
  sections (`catalog.SettingsSchema`), every field editing the draft. No modal, no
  per-section save.
- **Revisions**: the list, newest first, each a row "r12 · code v3 · configuration #7 ·
  labels · published by · when · sessions"; a row opens the revision view (§5).
- **Gateways**: each gateway's admission and route, with its traffic (§4, §6).
- **Prompts**: the store (§3.3).

## 3. The draft

### 3.1 What a draft holds

One draft per app, in the catalog (`catalog_draft`, one row per app):

```
Draft {
  App              string
  BaseSettings     int                 // the configuration version the draft was started from
  BaseRevision     int                 // the newest revision when it was started (0 if none)
  Settings         domain.AppSettings  // the configuration as proposed (whole document, not a patch)
  Release          int                 // the code release to publish; 0 = the one the newest revision runs
  Labels           map[string]int      // label -> revision to move it to; -1 removes the label
  Routes           map[string]Route    // gateway name -> proposed route (§4)
  Note             string
  UpdatedBy, UpdatedAt
}
```

The draft is a whole proposed configuration, not a list of operations: the diff is
computed against the base, so two edits to one field are one change, and discarding
is deleting the row. Prompt overrides are configuration (`settings.prompts`), so an
override staged from the Prompts tab is the same edit as one staged from the
Configuration tab.

### 3.2 Operations

| Use case | Route | What |
|---|---|---|
| `GetDraft` | `GET /v1/admin/apps/{app}/draft` | the draft, or `not_found.draft` |
| `StageDraft` | `PUT /v1/admin/apps/{app}/draft` | create or replace, with `base_settings` checked against the live record (`conflict.draft_stale` when the configuration was published under it; the console reloads the draft onto the new base and shows the fields that moved) |
| `ReviewDraft` | `GET /v1/admin/apps/{app}/draft/review` | the diff per kind (configuration fields, code release, labels, routes), the revision checks (`catalog.CheckRevision`: what blocks, what warns) and the requirement warnings against the chosen release. Read-only. |
| `PublishDraft` | `POST /v1/admin/apps/{app}/draft/publish` | one `Publishing` operation (`catalog.Publishing.PublishDraft`): write the configuration (new version), mint the revision on the chosen release, apply the label moves and the routes, delete the draft. One transaction on SQLite and Postgres under the app's publish lock, as `ReviseRelease` is today. Refuses a stale base (`conflict.draft_stale`) and anything `ReviewDraft` blocks. |
| `DiscardDraft` | `DELETE /v1/admin/apps/{app}/draft` | |

`PutAppSettings`, `ReviseRelease` and the pointer put stay for the CLI, seeds and
`arbor run` (the one-shot publish is unchanged: build, release, revision, `latest`),
but the console never calls them directly: the console's only write to the
configuration, the labels and the routes is the draft. A direct put while a draft
exists does not touch the draft; the draft's next stage or publish sees the moved
base and refuses.

A route or label that names a revision that does not exist blocks the publish; a
gateway whose root is not in the chosen release blocks; a prompt override the store
cannot resolve blocks (as today). Warnings (an unmapped model role, an unused var) are
shown in the review and do not block.

### 3.3 In the console

- A **draft bar** under the page header on every tab of the app page, whenever a draft
  exists: "3 pending changes · Review and publish · Discard". It is the one place
  publishing happens.
- **Review** is a page (not a modal): the diff by kind with the old and new values, the
  blocks (red, with the field) and the warnings, the code release picker (defaulting
  to what the newest revision runs; the declaration diff from that release to the
  chosen one is shown inline when they differ), a note, and Publish. After
  publishing, the page lands on the new revision's view.
- **Configuration tab**: the schema's sections as left navigation; a field edited
  stages into the draft at once (debounced put); a field in the draft shows a dot and
  its old value on hover; the section's entry in the navigation shows its count.
- **Prompts tab**: a prompt the bundle ships appears in the list with its source
  ("shipped with code v3") and an **Override…** action, which creates the store prompt
  prefilled with the shipped text (if none exists), opens it for editing, and stages
  `prompts.<id>: store:<id>@latest` in the draft. A store prompt's page explains in one
  line what a tag is for ("name a version so a configuration can follow it:
  `store:style@stable` moves only when you retag") and shows which revisions pin which
  version (the usage read, as today). Saving a store prompt is a new version of the
  store prompt, never a change to any revision; the list makes that visible
  ("v4 · latest; r12 pins v3").
- **Gateways tab**: each gateway's route is edited here and staged (§4).
- Labels are moved from a revision's row ("Label as… stable") and staged.

## 4. Gateways route traffic

> **Superseded (2026-10-24)** by [`docs/2026-10-23-design-ingress.md`](2026-10-23-design-ingress.md) §3 and §5: the route, its kinds and its canary became the ingress (target, gateways, public), and the gateway is the entrance only; kept as the record of what was built first.

### 4.1 The rule

A new session's revision is decided by the gateway it comes through, once, at
creation; the session keeps that revision for life (unchanged: `Session.Revision`).
Nothing routes after creation. So an "ingress" needs a routing policy on exactly one
operation, Create Session, and the kernel never learns about routing.

```
Route {
  Kind     "follow" | "fixed" | "split"
  Label    string                 // follow: a label; new sessions get what it names now (default "latest")
  Revision int                    // fixed
  Split    []{Revision int, Weight int}   // weights sum to 100; each may name a label instead: {Label}
  Canary   *{Header string, Allow []string}  // optional on any kind: a caller may name a revision in this header
}
```

- **follow** is today's behavior (`latest`), and the default for a new gateway. A
  production gateway should be **fixed** or follow `stable`.
- **split** replaces the ramp: "r53 at 50, r52 at 50", or by label "`canary` 10,
  `stable` 90" so moving a label moves the traffic. The draw is the caller's cohort
  as today (`CreateSession.Ramp`, injected, deterministic in tests).
- **canary** lets a caller choose: the header (default `x-arbor-revision`) names a
  revision (`r52`) or a label; the gateway admits it only when `Allow` lists that
  revision or label (`["r52", "canary"]`) or is `["any"]`. A header the gateway does
  not admit is `auth.forbidden` with the detail naming the header, not a silent
  fallback: a tester must know their canary did not take. The SDK's client takes a
  `revision` option that sets the header.

An operator or a service (`sessions:write_all` or an admin-class scope) may name a
`revision` in the Create Session body on any gateway, and in the operator's
`POST /v1/admin/sessions`; a test harness and the what-if fork need that. Everyone
else chooses only through a canary the gateway admits.

### 4.2 Where a gateway lives

A gateway's **admission** (kind, path, agent, audiences, grants, roles, partition
source, events) stays in the configuration and so in the revision's snapshot: a
session keeps the admission it was opened with (the rule from 2026-10-05, `docs/model.md`
§4.1). Its **route** does not belong in a revision (a revision cannot say which
revision runs), so routes live beside the revisions in the catalog, one row per
gateway (`catalog_route`: app, gateway, route JSON, updated), written only by
`PublishDraft` and the pointer-era CLI (`arbor admin route`). A route for a gateway
the chosen revision's configuration does not define is a publish block.

The one read on the hot path (`CreateSession.resolveRevision`) becomes: gateway → route
→ revision. `latest` stays a label the store maintains on the newest revision, so an
app with no routes behaves exactly as today. Pointers' `ramp_pct` is deleted (no
compatibility: `feedback-no-backwards-compat`); the pointer table becomes the label
table (`catalog_pointer` → `catalog_label`, `Label`, `Revision`).

### 4.3 What it gives

Gateways are named by the operator and there are as many as the app wants; Arbor
assigns no meaning to a name. "Dev, test and prod" is one way to use them; "one
gateway per feature branch, each following its own label" or "one per customer, each
fixed" are others, and nothing in the console or the catalog knows which an operator
chose. Promotion is "move `stable` to r53" or "set this gateway's route to r53" in one
draft, reviewed and published with the configuration change that went with it. A
canary is a header a tester sets. A rollout is a split, watched in the Gateways tab
(§6), finished by setting the route fixed.

## 5. Revision navigation

A revision is the sha; labels are the tags. The console gets one view of the app **as
of a revision**, at `/apps/{app}/r/{n}`:

- the header: "r12 · code v3 · configuration #7 · stable, latest · published by … ·
  sessions 41 (3 running)";
- its code release (manifest, sources, the diff to the previous revision's release);
- its configuration, read-only, with the diff to the previous revision;
- its prompts as pinned (source and version per declared id);
- its modules (the `uses` and `imports` of that release's manifest): the module tabs
  on this view read from this revision's manifest, which answers "what did r9's
  memory look like": the module's views are per app today and take a revision
  filter where the module keeps the revision (session rows carry it; notes do);
- its gateways' admission as snapshotted;
- its sessions (the sessions list filtered to the revision).

`GET /v1/admin/apps/{app}/revisions/{r}` returns all of that in one read (the
revision with its settings as today, plus the release's manifest summary, the pinned
prompt resolution, the labels on it, and session counts). The app page's tabs stay
"now" (the newest revision plus the draft); the revision view is the time machine.

## 6. Reporting by revision and gateway

> **Superseded (2026-10-24)** by [`docs/2026-10-23-design-ingress.md`](2026-10-23-design-ingress.md) §6: the stats also group by ingress, and the spend record carries the ingress beside the gateway; kept as the record of what was built first.

The ramp was unobservable. The Gateways tab and the revision view show, for a window
(1h, 24h, 7d, all):

| Column | Source |
|---|---|
| sessions opened, running, closed, archived | session rows (`Sessions.Find` with the revision and gateway filters; the gateway is a label stamped at creation, `arbor.gateway`) |
| turns, steps | telemetry metric windows (`telemetry.MetricWindows`), already faceted by `bundle.revision` |
| errors: parks, crashes, model call failures, guardrail denials | the same windows; parks and crashes also from actor rows |
| spend: model, tool, total; per session | the meter sums on session rows, grouped |

One query (`usecase.AppStats`, `GET /v1/admin/apps/{app}/stats?by=revision|gateway&window=`)
serves both tabs and the **cost rollup by app** the owner asked for (`by=app` on
`/v1/admin/stats`); the rollup is the same group-by one level up. Totals survive
purge: a session's final meter is recorded at close by a lifecycle call into a small
`catalog_app_spend` table (app, revision, gateway, day, sessions, micros by kind),
and the live rows cover the sessions not yet closed. A split is then two rows side by
side, with error and spend rates, which is what deciding a rollout needs.

**2026-10-28 (field report, findings 2, 5, 6).** The spend the stats report is priced
by the sheet the node serves. A price sheet entry (and a settings `price`, and the
prices typed on a provider's models) needs `input` and `output`; a `cache_read` or
`cache_write` left out is billed at the entry's input rate (`domain.ModelPrice.Effective`).
The node stores the sheet as the operator wrote it and serves the effective one:
`GET /v1/admin/price` (`arbor admin price get`) writes each assumed rate in, marked
`# assumed: the input rate`, and on a node with no live sheet answers 200 with the
built-in sheet the pricer falls back to (`X-Arbor-Price-Sheet: builtin`, its own version
in `X-Arbor-Price-Sheet-Version`; `live` otherwise), never `not_found`. The model and
actor rows (`by=model`, `by=actor`, source `metrics`) are each node's own metrics since
it started, kept in memory: a restart empties them while the session rows and their
meters survive, so a session priced before the restart shows on its meter and not in
the model rows. A metric-backed row counts no sessions of its own; the result's
`sessions` is the denominator (`TestStatsByModelMatchTheSessionMeter`,
`TestStatsByModelStartOverWithTheNode`).

## 7. Renames

> **Superseded (2026-10-24)** by [`docs/2026-10-23-design-ingress.md`](2026-10-23-design-ingress.md) §8: its renames and deletions replace this table's route rows; kept as the record of what was built first.

No aliases, no compatibility (`CLAUDE.md` "No backwards compatibility"). Everywhere in
the same change: console, CLI, SDK, seeds, docs, tests.

| From | To |
|---|---|
| `Pointer{Label, Revision, RampPct}`, `catalog_pointer`, `PUT …/pointers/{label}`, `arbor admin pointer` | `Label{Label, Revision}`, `catalog_label`, `PUT …/revisions/{r}/labels/{label}` and `DELETE`, `arbor label` |
| `ramp_pct` on the one-shot publish and the revise | removed (a seed or `arbor run` publishes `latest`; routes are an operator's) |
| "Release" in the console | "Code release"; the tab is "Code" |
| "Settings" in the console | "Configuration"; the modal is gone |
| `GatewaysSection` of the settings form (admission only) | stays in Configuration; routes are the Gateways tab |
| `POST /v1/admin/apps/{app}/revisions {release, label, ramp_pct}` | stays for the CLI as `{release, label}`; the console publishes the draft |

## 8. Tasks

Each task is one worktree, one agent, disjoint files; the API shapes above are the
contract between them, so the web tasks build against the shapes, not against the Go
tasks' branches. Every task gates (`gofmt`, `go vet`, unit, integration where it touches
a store, `pnpm test`, the kit test) and commits on its branch; the main session
cherry-picks in wave order. Each task also edits its own part of `docs/model.md` §5
and `docs/scripting.md`, and no other.

Suggested models: Opus for the catalog tasks and the two largest web tasks (W3, W6),
Sonnet for the rest. Roughly 300 to 600k tokens an Opus task, half that for Sonnet:
the whole set is in the order of 4 to 5M tokens, so it is two or three sittings of a
Max plan week, not one.

### Wave 1 (all parallel)

| # | Task | Owns | Deliverable |
|---|---|---|---|
| **G1** Draft | `catalog/draft.go`, `catalog/store/*/draft*.go`, `catalog/catalogtest/draft.go`, `usecase/draft*.go`, `httpapi/draft*.go`, `cli` (`arbor admin draft get/publish/discard` then; `arbor draft` since 2026-10-25) | §3.1 record on the three stores with the contract suite; `Publishing.PublishDraft` in one transaction with the stale-base refusal and a racing-publish test; the five use cases and routes with an access matrix; the review's diff per kind. Does not touch gateways or labels beyond writing `Labels` and `Routes` through the interfaces G2 defines (G2's shapes are in §4; stub the route store call behind an interface in `catalog` and let G2 fill it). |
| **G2** Routes and labels | `catalog/label*.go`, `catalog/route*.go`, their stores and suites, `usecase/create_session.go` (`resolveRevision` only), `httpapi` session-create and the label/route routes, `cli admin label/route`, seeds, `sdk` client `revision` option | §4 and §7: pointers become labels, `ramp_pct` goes, `Route` with follow/fixed/split/canary, the `x-arbor-revision` header with the admit rule and its 403, the operator's explicit `revision`, the arbortest scenario "three gateways, three routes, a canary header, a split draw". |
| **G3** Stats | `usecase/app_stats.go`, `httpapi/stats*.go`, `catalog_app_spend` (catalog store + suite), the close-time lifecycle call that records spend, `cli stats` | §6: one query by app, revision and gateway over a window; spend that survives purge; a test that a purged session still counts. Stamps the gateway's name on the session at creation (a label, `arbor.gateway`; coordinate the key with G2 by name only). |
| **G4** Revision view | `usecase/get_revision.go`, `httpapi` `GET …/revisions/{r}` | §5's one read: revision, settings, release manifest summary, pinned prompt resolution, labels, session counts. Small; a Sonnet task. |
| **W1** Kit: Picker | `web/src/ui/kit/Picker.tsx`, `kit/index.ts`, `kit/__tests__`, `web/AGENTS.md` §4 | One autocomplete component (Mantine `Combobox` underneath) with typed sources: prompt ids, prompt versions and tags, code releases, revisions, labels, gateways, model roles, audiences, note kinds. Keyboard, free text where the source allows, "create new…" where it does. The kit test fails a raw `Select`/`Autocomplete` outside the kit for these sources. Migrate the existing version picker in `PromptRefsSection` to it. |
| **W2** Vocabulary and small fixes | headings, subtitles and copy across `features/apps/*` except the files other tasks own; `AppActivity.tsx` | §2's words everywhere; Activity not collapsible; the Releases header's roll-up text removed; one sentence of explanation at the top of each tab ("A revision is what a session runs: …"). Lands first so the others rebase on the words. |
| **W3** Configuration page | `features/apps/settings/*` (rename to `configuration/`), the draft client (`features/apps/draft/api.ts`, the shape in §3.1 and §3.2) | The modal replaced by a page with left navigation over the schema's sections; every field stages into the draft (debounced `PUT …/draft`); the dot and old value on a staged field; counts in the navigation; secrets still redacted. Built against a mocked draft API until G1 lands; its tests mock it. |
| **W4** Prompts | `PromptsSection.tsx`, `PromptDetail.tsx`, `promptOverride.ts` | §3.3's prompt flow: shipped prompts listed with source and Override…; the store prompt page's one-line tag explanation and "r12 pins v3"; overrides staged, not written. |
| **W5** Code and Revisions tabs | `features/apps/releases/*` (split into `code/` and `revisions/`), `AppsPage.tsx` (tab structure) | The Code tab (builds, code releases, diff, Editor ↗, nothing publishes); the Revisions tab list; the revision view at `/apps/{app}/r/{n}` against G4's read, with the module tabs reading from the revision in view; labels shown as tags and "Label as…" staging. |

### Wave 2 (after G1, G2, G3 land)

| # | Task | Owns | Deliverable |
|---|---|---|---|
| **W6** Draft bar and review | `features/apps/draft/*` except `api.ts`, `DiffView.tsx` | The draft bar on every tab; the review page (diff by kind, blocks, warnings, release picker with the declaration diff, note, Publish); landing on the new revision; the stale-base reload. |
| **W7** Gateways tab | `features/apps/gateways/*`, `GatewaysSection.tsx` (admission editing stays; moves under Configuration) | The route editor (follow / fixed / split with weights / canary allow-list), staged; per-gateway stats from G3 for the window; the split shown as rows side by side. |
| **W8** Overview and the cost rollup | `features/apps/Overview*`, `features/metrics/*` (the app rollup card) | Per-revision and per-gateway stats on Overview; the cost rollup by app on the Metrics page. |

### Integration (main session)

Cherry-pick W2 first, then wave 1 in any order, then wave 2; one end-to-end scenario
in `arbortest` after wave 2: publish a draft that overrides a prompt, moves `stable`
and splits a gateway 50/50, open sessions through it, read the stats, open the revision
view of each side. Then the play node is rebuilt on a fresh database (the schema
changes: `catalog_draft`, `catalog_label`, `catalog_route`, `catalog_app_spend`).

## 9. Not in this brief

- Folders under `prompts/` (ids with `/`): nothing needs it yet; the id grammar is
  kernel-visible (`domain.ValidPromptID`), so it waits for a real case.
- A fork onto another revision ("what if I had made this turn with the new prompt"):
  it needs G2's explicit `revision` and lands with the fork work, not here.
- Routing by anything but a header and a draw (a caller attribute, a partition): a
  `Route.Kind` to add later; the shape allows it.
- Multi-app drafts, approvals or a review by a second operator: the draft row has the
  fields for an approver later (`UpdatedBy`); not built.
