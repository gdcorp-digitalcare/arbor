# The console, page by page

**Design · stands · written by the owner with Claude sessions.**

How the operator console's pages are decided, before any is drawn. The
design kit (`web/src/design`, its README) settles the look and the shell;
this document settles what is on each page and why. It is worked top down,
from the home page through the hierarchy, one page at a time, and a page is
drawn in the kit only once its card here is agreed.

Where this document disagrees with the API, the API wins (`httpapi/server.go`
is the route table; the modules' routes are in `module/<name>`).

## What the old console did that this one does not yet

The old console (Mantine; `web/src/app`, `web/src/features`, `web/src/ui`) was
retired on 2026-11-11 and its sources deleted; this console is mounted at
`/ui/` in its place. It reads the node on nearly every page, but the only
writes it sends are Settings' recipes, secrets and connections
(`data/api/plane.ts`), a session's post, held-call answers and joins (`data/api/sessionWrites.ts`), and on a
development node an invite's redeem and a participant's token (sign-in, below). Every other verb either logs the route it would call
(`console.info('[console] …')`) or hands over a command or an agent prompt.
What the old console could do and this one cannot yet, by area (old paths are
as they were under `web/src`; "logs its route" means the verb is drawn and
wired to nothing):

| Capability | Old location | Here |
|---|---|---|
| **Sign-in and identity** | | |
| Nav shown by capabilities and scopes | `app/nav.ts` | Missing. The rails are fixed rows |
| Invite, revoke, reissue an identity | `features/people/PeoplePage.tsx` | Read only (Settings › Access, with a change guide) |
| **Environment** | | |
| Every session in the environment, by status; open one from there | `/sessions`, `features/sessions/SessionsPage.tsx` | Removed by decision (2026-11-11): sessions are found under their app; `/ui/sessions` is the not-found page |
| Any admin metrics view, by window | `features/metrics/*` | Partial: Spend (environment and app) only |
| The configuration reference (every key the schema has) | `features/reference/ConfigurationReferencePage.tsx` | Missing |
| Fleet tunables set and unset | `features/nodes/FleetConfigPanel.tsx` | Read only (Settings › Tunables, with a change guide) |
| Fleet and node metrics tables | `features/nodes/FleetMetrics.tsx`, `NodeMetrics.tsx` | Partial: a node's CPU and memory on Nodes |
| Model providers: add, change, delete, refresh models | `/providers`, `features/providers/*` | Read only (Settings › Model providers; breaker health on Nodes) |
| **Apps** | | |
| Open a session in an app (root, inputs, labels, budget) | `features/apps/NewAppSessionModal.tsx` | Logs its route (the app Overview's Open a session) |
| Create an app from a template in the editor | `/editor/:app` | Partial: a command and an agent prompt |
| The app's topology from its manifest | `features/topology/AppTopology.tsx` | Partial: the About lists the actors; the graph is a session's only |
| Partitions list | `features/apps/PartitionsTab.tsx` | Partial: a partition filter on Sessions and Spend |
| A resource module's own tab | `features/apps/ModuleTab.tsx` | Missing |
| The app's memory notes | `features/apps/NotesSection.tsx` | Missing |
| The app's and a partition's artifacts | `features/artifacts/*` | Missing |
| **Configuration and shipping** | | |
| Edit the configuration (keys or JSON, checked against the schema) into the draft | `features/apps/configuration/*` | Read only (the revision's key tree); changes are an agent prompt |
| Draft review, Publish and Discard | `/apps/:app/draft`, `features/apps/draft/*` | The review is drawn; Publish and Discard log their routes |
| Labels: set, move, remove | `features/apps/revisions/RevisionsTab.tsx` | Read only; changes are an agent prompt |
| Ingress page (target, split, traffic, log) and its edits | `/apps/:app/ingress/:name`, `features/apps/ingress/*` | Partial: the Deployments cards; the ingress's page says not built; edits are an agent prompt |
| Prompts: edit the text, tag a version | `features/apps/PromptsSection.tsx`, `PromptDetail.tsx` | Read only (a prompt's text in the revision's drawer) |
| Pause and resume a schedule | `features/apps/schedules/SchedulesTab.tsx` | Logs its route (the app's Settings) |
| A release's file contents | `features/apps/code/*` | The releases and their trees are read; a file's text is on the mock only |
| **Editor** | | |
| Edit an app's code (Monaco, tabs, local drafts, the SDK's types) | `/editor/:app`, `features/editor/*` | Missing |
| Build and its diagnostics | `features/editor/useBuild.ts` | Missing |
| Tag a code release | `features/editor/ReleaseDialog.tsx` | Missing |
| **A session** | | |
| Post a message as a participant | `features/session/ChatPane.tsx` | Built (Chat's composer: `roots.post` through the client, as whoever the console is) |
| Answer, approve or deny a held call | `features/session/ChatPane.tsx` | Built (`call.answer` through the client: Approve and Deny an approval, Answer… a note or a client call's result, Decline a client call or a connection's hold; the Overview, the actor's bar, the app's Needs me, the answer drawer) |
| Attach files to a message | `features/session/Attachments.tsx` | Missing |
| Join and leave as a participant | `features/session/ParticipantsRow.tsx` | Partial: on a development node, Join as a role (Chat) and Act as a participant (the Overview); Leave is missing |
| Invite someone as a tile (invite, redeem, seat) | `features/session/tiles/inviteAsTile.ts` | Missing |
| Live chat and logs (the node's SSE follows) | `useSessionLive.tsx`, `logs/LogsPane.tsx` | Partial: the views are read again on an interval, not followed |
| Terminate | `features/session/TerminateButton.tsx` | Logs its route |
| Delete (purge) | `features/session/DeleteSessionButton.tsx` | Missing |
| Fork from a step, with an overlay and intercepts | `features/session/fork/ForkModal.tsx` | Logs its route (the Ledger's step) |
| Probe: try a change from a step | `features/session/fork/ProbeModal.tsx` | Logs its route (the Ledger's step, the session's Quality) |
| Compare two sessions side by side | `/sessions/:id/compare/:other` | Missing |
| Memory notes: list, edit, forget | `features/session/memory/MemoryPane.tsx` | Missing (an actor's memory is on the mock only) |
| Artifacts: browse, read, download | `features/session/ArtifactsPane.tsx` | Missing |
| Costs by definition and the model calls' list | `features/session/CostsPane.tsx` | Partial: the Overview's cost, Topology's spend, Diagnostics' exchanges |
| **Quality** | | |
| Start, cancel, drop trials of a run | `infra/evals.ts` | Partial: Run on an experiment or a benchmark logs its route; no cancel or drop |
| A run's page (cells, a case by a variant) | `/apps/:app/evals/:run`, `features/evals/RunPage.tsx` | Partial: the run and the cell are drawers; their pages say not built |
| Promote into the draft | `features/evals/PromoteModal.tsx` | Logs its route (the experiment) |

### Sign-in (built 2026-11-11; a development node's since the same day)

A deployment attaches its own identity provider and signs people in its own way, so the console's
sign-in (the token drawer, the invite page) is a development node's auxiliary, never a product
surface (owner, 2026-11-11). The bar's "you" is who the node takes this browser for: `GET /v1/me`
through `@arbor/client` (`console/identity.ts`), with the token the browser holds, or with none,
which a local node signs in from loopback and any other node answers as the anonymous audience
(it holds `sessions:read` by default, so `me` answers a browser with no token); on the mock source
it is the kit's fixture, as a development node. `me.dev` is the mode:

- **On a node that says it is not a development node** there is no token drawer (not even at
  `?peek=sign-in`), no `/ui/join` (it is the not-found page; the code still leaves the address) and
  no act-as control: the chip only names who the node takes you for, and a view refused with
  `auth.unauthenticated` or `auth.forbidden` says that signing in is the deployment's, with no
  button. Where the node names the deployment's sign-in page (the public capabilities'
  `auth.sign_in.url`, present when its outside issuer has one) the words link to it, as the node
  gives it: the console adds no way back, since what an issuer expects of one is not agreed.
- **While the node will not say** (its `me` refused: a token it no longer takes, or a deployment
  whose anonymous audience may not read `me`), the chip and a refused page still open the drawer,
  so a stale token can be replaced or forgotten; `/ui/join` stays not found.
- **On a development node** the bar carries a quiet *Development node* mark, and the chip opens the
  drawer (`console/SignIn.tsx`, at `?peek=sign-in`). It leads with **Act as** (primary: the
  operator is signed in already and comes here to be someone else): an audience, and a name or a
  subject; `POST /v1/dev/tokens` through the operator's door with the operator's own token mints
  that participant's token, and the console acts as them at once. Under it, who the node takes you
  for (subject, name, audience, scopes, partition, where the token is), `arbor admin token …` and
  `arbor env token --env <env>` to copy, a password field and Save, and Sign out (tertiary, asked
  first). A pasted token is shown to the node's me first and stored in localStorage `arbor.token`
  only when the node takes it; the field is uncontrolled and cleared on Save.

**Acting as someone.** The minted token is held in the page's memory alone (`infra/token.ts`): never
storage, the markup, an address or a log, so a reload, a sign-out, a saved token, a redeemed invite
or **Back to operator** forgets it. While it is held, the client (`infra/client.ts`'s `arbor`:
what a participant does: a post, an answer, a join, who am I, their connections) speaks with it. The
console's own pages keep the operator's token: the operator's door (`infra/api.ts`: the journal, the
admin routes, the Chat and Ledger views) and a session's Overview, Topology and actor views
(`operatorSession`), since the view the node composes for a participant who reads no ledger has no
spend or steps and the page could not be drawn from it. The bar says so at every level, in the warning's ink: *Acting as customer · Ana*
and **Back to operator** (on a phone the button alone, the chip naming who). A page refused to who
the console acts as says so and offers Back to operator. The contextual controls mint and switch the
same way: **Act as** on each participant of a session's Overview (their subject and audience; not
on your own row or a participant who left), and **Join as** each role on a Chat tile, which also
joins the session in the role.

An invite's link, `/ui/join?code=…` (`console/Join.tsx`, outside the shell, a development node's
only), takes the code out of the address as it reads it, redeems it once as an anonymous caller
(`POST /v1/auth/redeem`), stores the token it answers and lands on the Overview; a code the node
refuses shows its reason in plain words and a link to sign in with a token instead.

## 1. Entities and their roots

Four roots, each the consistency boundary of what hangs off it, read from the
route table on 2026-11-07.

**Session** (`/v1/apps/{app}/sessions/{id}`; found with `GET /v1/sessions`, operators only)

- Actor (`…/agents/{agent}`): inbox, messages, unpark, its events tail
- Root (`…/roots/{name}`): an exposed root, by name, with its own tail and
  post; the only place the outside reaches a session
- Call (`…/calls`; `…/agents/{agent}/calls/{call_id}` to answer): the held calls
- Ledger (`…/ledger`), outbox (`…/outbox`), logs (`…/logs`)
- Exchange (`…/exchanges/{ref}`), HTTP exchange (`…/http-exchanges/{ref}`)
- Costs (`…/costs`), caps (`PUT …/caps`)
- Participant (`…/participants`: join, leave, identify)
- Blob (`…/artifacts/{ref}`: the kernel's uploads, not the module's documents)
- Fork (`POST …/fork`), replay (`…/replay/next`), compare (`/v1/admin/sessions/{id}/compare`)
- Lifecycle: terminate (`DELETE`), archive and the archive file, purge, outbound deliveries (all admin)
- Carried, not routed: the pinned definition (app, release, revision, partition
  and its mode), labels, placement (the id is `<placement>.<uuid>`, the
  placer's decision before the id is minted)

**App** (`/v1/admin/apps`; everything under `/v1/admin/apps/{app}/…`)

- Build, release (`releases/{version}`: manifest, source, diff), revision
  (`revisions/{revision}`; publish), label (`revisions/{r}/labels/{label}`)
- Ingress (`ingress/{name}`, its log): a target (a label, a revision or a
  split), a kind (the protocol; `http` built, A2A arriving at
  `…/roots/{root}/agent-card.json`), public or private, an optional outbound
  target. There is no gateway: a session is opened through an ingress at an
  exposed root.
- Session declaration (in the bundle, read through the manifest): the roles
  and their seats, the partition and its mode, the exposed roots
- Settings (`settings`, `settings/{kind}`: environment, overrides;
  `schema.json`), draft (`draft`: get, stage, patch, review, publish, discard)
- Prompt (`prompts/{id}`, its tags, its usage)
- Schedule (`schedules`; pause, resume)
- Partition (`partitions`; `/v1/apps/{app}/partitions/{key}`; a post to a
  partition's root through an ingress)
- Sheet (`sheet`, `sheet.md`: the app's one page), stats (`stats`)
- Session open and create (`/v1/apps/{app}/ingress/{ingress}/sessions`,
  `/v1/apps/{app}/sessions`, import)

**Environment** (`/v1/admin/…`, nothing under an app): the whole deployment
of Arbor, the thing the CLI's `--env` names and the breadcrumb's root shows;
the code and the routes still call it the fleet, and "fleet" in the console
would promise CPU and RAM, which are a node's. (An app's `settings/environment`
document is the other sense of the word, and it stays inside the app.)

- Node (`nodes`; `nodes/{id}/events` is the journal, one per node)
- Provider (`providers/{name}`, its models, refresh), the price sheet
  (`price`), the environment's config (`config/{key}`: the tunables)
- Identity (`identities`: invite, reissue, revoke); `/v1/me`; dev tokens
- Stats (`stats`), metrics (`metrics`), the named metric views
  (`views/{view}`), traces (`traces`)
- Reference: the configuration reference, the SDK types, the settings
  schema, capabilities
- Build (`POST build`: a sources-only build)

**Modules** (`/v1/apps/{app}/m/{module}/…`; each its own store, scoped
`session | partition | app`)

- memory: note (`notes/{name}`, `session/notes`, `partition/notes`; scopes
  such as `partition/all`, `session/actor`)
- artifacts: item (`items/{kind}/{name}`), its versions, search
- evals: case, set, variant (promote), run (plan, start, cancel; results per
  case × variant), probe, prefix
- schedules and outbound: no routes of their own; read through the app's
  `schedules` and the session's `outbound`

**Not entities on the wire**

- Gateway: removed. The gate (which roles' posts an actor takes) is the actor's.
- Tenant: a separate deployment, never a row; placement is a session fact.
- Node: leases and events, never an organizing level.
- Trace: queried by facet; a session is joined by `session.id`, never one trace.
- Caller, operator, audience: a request's standing, not a stored thing.

## 2. The frame: jobs, and the card

A page is a pair: an entity (the address, the breadcrumb) and a job (what the
operator came to do there). The entity gives the URL and the way down; the
job gives the stopping rule, which is what keeps a page from growing tabs.

The jobs, each a moment with a trigger:

| Job | The question | Time shape | Verbs |
|---|---|---|---|
| Watch | is it alive, does anything need me? | live | none; hands off |
| Answer | a session is waiting on a human | live | approve, refuse, terminate, raise a cap, unpark |
| Diagnose | why did this happen? | history | fork from here, compare |
| Account | where did the money go? | a window | none |
| Find | the one from Tuesday with that label | any | open, copy a reference |
| Ship | what is live, is the pending change right? | recent | none; light traffic controls on an ingress's page, maybe |
| Evaluate | did the change make it better? | recent | promote, cancel a run |
| Converse | poke it and see | live | say, speak as a role, open a session |
| Administer | who may sign in, what models, what it costs | rare | invite, revoke, mint a token |

Cross-cutting, not jobs: jump to anything, and hand over a reference (every
noun has a stable address and a copy action; the palette carries both).

The matrix is the site map; a filled cell is a page, an empty one is a
decision made in bulk.

| | Watch | Answer | Diagnose | Account | Find | Ship | Evaluate | Converse | Administer |
|---|---|---|---|---|---|---|---|---|---|
| environment | `/` (the hub) | in `/` | `/nodes` | `/spend` | `/apps` | | | | `/settings` (providers, access, tunables) |
| app | `/apps/{app}` | in it | | `…/spend` | `…/sessions` | `…/deployments`, `…/revisions` | `…/evals` | open a session | |
| session | `/apps/{app}/sessions/{id}` | `…/held` | `…/activity`, `…/ledger` | the core | | | | `…/chat` | |
| actor | inside the session's Watch | | its slice of the ledger | | | | | | |

**The card.** Every page answers the same six lines, in this order, and a
page is drawn only from its card:

1. **Question**: the one thing the operator came to know or do.
2. **Dominant**: the element that takes most of the region and answers it.
3. **Above the fold**: what must be seen at 1440×900 to be done; below it,
   only what you drill into.
4. **Vitals**: the three numbers that define this entity (the same on every
   page of the level). They were drawn in the rail's foot first; the owner
   moved them out (2026-11-08: a page's own cards carry its figures, and the
   rail's foot is kept for global context, the theme switch and the signed-in
   identity), so a level's Overview shows them as its first cards and the
   other pages of the level repeat only the ones they are about.
5. **Verbs**: the actions on the page, or none.
6. **Not here**: what the entity has that this page refuses, and which page
   has it.

Below the card, one line each for the reads and for 768 and 390. A page
reads a projection made for it, a view under `/v1/admin/views/{view}` (or a
`view/{page}` segment under the entity), never the raw routes one by one:
the entity list above is there so the cards name the model as it is, not
so the pages map onto the API. What a view must carry falls out of the
card; writing the view is the runtime side's work, listed in
`docs/tasks.md` when a card is agreed.

**Peek and drill** (owner, 2026-11-08). Deep in a hierarchy, a page gets a
**drawer** as well: the guiding principle is depth, so a page three or
more levels under its section (an experiment's run, a run's cell, a
benchmark's case) opens from its parent as a drawer first and as a page on
request, while a section's top pages are pages only. A drawer is the
page's **above-the-fold and nothing below it**, rendered by the same
component stopping at the fold, read-only except for a one-choice verb's
light form (a held call's answer, §3.8.3), with *Open page* at the top.
Drawers **deep-link**: an open drawer is URL state (the parent's path with
the child named), so a link reopens the parent with the drawer open, and
*Open page* is the child's own URL. A drawer loads only what it shows (a
heavy child, such as a transcript, loads the window it peeks at, and the
page loads the rest).

**A list in the band is a sample** (owner, 2026-11-09, on real data: the
environment Overview listed all 23 apps beside its metrics and pushed the page
down). A list that sits in the band beside the metrics grid shows at most
seven rows, in the page's priority order, then one quiet line `+N more`
linking to the list's own page; the full list, its filters and its paging
belong to that page.

**A reference is a link** (owner, 2026-11-09, on real data). Every mention of
an Arbor entity on a page — an app, a revision, a release, an ingress, a
placement, a partition, an actor, a session, a node — links to that entity's
page, in the sentence's own face with a quiet underline, or opens its peek
drawer where the entity is deep enough to have one (§2 peek and drill), the
drawer carrying *Open page*. The copyable id tag stays a copy control beside
a linked name, never the link itself.

**Drawers share one layout** (owner, 2026-11-09). The kit's drawer is a
composition every peek uses: a head (the kind as an eyebrow, the title, its
id tag, its state word, *Open page* at the right, the close), an optional tab
strip, a body of sections — a facts list (label · value rows), a figure row
(unboxed), a list, a read-only document — and a foot that holds the verbs, if
the peek has any: the verbs that act on the peeked entity live nowhere else
in a drawer. One exception, decided when the layout landed: a list inside a
drawer keeps a row's own verbs on the row (a session peek's needs-me rows
with Approve · Deny · Answer…), as the same list has them on its page, since
a foot cannot say which row it means.

**A session's name is its `name` label, by convention (2026-11-10).** Nothing in the runtime names a
session. Where a session has a `name` label, a head and a row show it as the session's name; where it
has none, they show the short id and nothing stands in for it. The external id is the caller's key and
is shown as itself, never as the name. The session's own views carry its labels, and so do the list
rows of `view/sessions` and the app's `view/overview` sessions band (since 2026-11-10); the spend
views' top sessions and a need with its session still read an optional `name`, which the backend has
yet to serve.

**Fifteen rules from the owner's review of the environment's pages (2026-11-10).** They hold on every
page; the shared pieces that carry them are in the kit and the shell. Rule 2 was amended, and rules 9
and 10 added, on the owner's second look the same day; rule 3 was amended and rules 11 to 15 added on
his review of the app's pages, the same day.

1. **Live, visibly.** Every view is read again on an interval on either source (the mock every 3 s,
   a node every 5 s; paused in a hidden tab), never again after a refusal (it would not change), and
   every 30 s after another failure. The bar carries one refresh indicator for the page's reads
   (`RefreshMark`, `data/ViewRefresh.tsx`): "Updated 4s ago", ticking; a turn of its glyph on each
   read (still under reduced motion); "Not updating" with the reason when reads fail; a click reads
   again now. Relative times on the page are told against the view's `asOf`, so they move on each read.
2. **A page says what it is.** Under the head's fact line, the page's intro (`PageIntro`): at most two
   brief sentences that stand alone, on what the page is, folding in the single most useful thing to
   look for only where it fits naturally. No "What to look for" line and no More: nothing in it is
   hidden or clamped. Its treatment is a quiet callout, a sibling of Needs me's container (a rule at
   its start, the soft paper under it) in the neutral ink (`--rule-strong`), never the hazard's, so
   Needs me stays the only thing that looks like it needs you; a small info glyph leads it, the text
   in the normal ink at the console's size, about 80 characters a line. A tab's intro (Settings) is
   the same component, so there is one look; where a page's intro and a tab's both show, the page's
   is cut to one sentence and the search and the tab strip sit between them, so they never stack.
   Always shown; no dismissal. Plain words, no slogans, no jargon unglossed.
3. **A page is titled by itself.** An environment page's title is the page's name (Environment for the
   Overview, Apps, Spend, Nodes, Settings), with no health word beside it; the environment's name shows
   once, as the breadcrumb's first crumb at every level (`EnvCrumb`, folding in what was the bar's chip),
   its dot coloured from the name with the kit's roles (prod, production, prd, live the bad ink, the
   name too; staging, stage, preprod, uat the hazard's; any other a lane by the name's hash), the health
   a steady dot and word after it where the level reads it (the environment's pages). App and session
   pages keep their entity's name as the title.
4. **Motion means exception.** A healthy steady state (serving, up, healthy) is a steady pale dot and
   its word. A Status pulses only when asked (`pulse`): something changing now that the operator should
   notice (a session or an actor running a turn, a tail following, a node that stopped reporting).
5. **No figure in a level's head.** The Stand and the Tank left the environment's and the app's
   Overview and Spend heads; the first band sits right under the head. The kit's `PageHead` keeps an
   optional `banner` slot for a future wide, low illustration (no taller than the head's text, gone at
   768), drawn only when given.
   *Amended the same day (the owner's cyanotypes):* **the head's accent is a cyanotype plate, one per
   page.** Every routed page's head carries its own plate by Anna Atkins (1840s British algae, ferns,
   a sedge, a flowering plant; public domain, each source recorded in
   `web/src/design/assets/cyanotypes/SOURCES.md`) in the banner slot (`Cyanotype`; the page → plate map
   is `web/src/design/figure/plates.ts`, no two pages share one, a test holds both). The blue ground is
   transparent and the plate is the page's ground (owner, 2026-11-11): the specimen alone, painted faint in
   the page's ink behind the page, against the content's top right corner with no margin, fading to
   nothing leftward and downward. It takes no room: the head has its whole width and is as tall as its
   text. Gone at 768. Decorative only:
   hidden from assistive technology, never a link, never the only carrier of meaning, no motion. The
   session's head carries it where the Stand (and the actor page's Bench) stood; the line drawings stay
   in the kit, unused by heads.
6. **Counts name what they count** and match what is listed: "4 model providers", "8 models priced, 1
   not", "7 modules"; a section with two lists counts each.
7. **Plain vocabulary.** Where a word is the runtime's own state name (parked, held, stale, circuit
   open, dead-lettered), the page shows a plain word and keeps the runtime's term in a title, a tooltip
   or brackets.
8. **No dead tables.** A table of short names and numbers is as wide as its columns (the name column
   max-content with a floor, the numbers close after it, a share bar a fixed run), never stretched across
   the page with a void between a name and its money.
9. **A list of things is not a row of badges.** A badge (a boxed `Tag`) is for a single state or kind
   (a provider's API kind `responses`, `dev secret`, `operator`, a module's kind, a person's
   audience); a list of values (scopes, ingress kinds, features, attributes) is a `CodeList`: each
   value in the code face, spaced, no boxes, wrapping between values, a long one (a URL scope)
   breaking anywhere rather than overflowing. The Access tab's scopes were the model.
10. **What is changed outside the console says how, on request.** Where a tab is read-only and changed
   by the CLI, a flag or a route, a secondary button beside its counter at the right, *How do I
   change this?*, opens the kit's drawer (`ChangeGuide`, at `?peek=change:<tab>`): one sentence on how
   the thing is changed, then the steps, each a sentence and its command to copy (the kit's
   `Command`, as Create app's are); where there is no CLI command yet, the step says so plainly and
   shows the route. Never a "To change it" block at the tab's foot. A tab changed in place (the
   recipes' add and register, the secrets' put and rotate) keeps its controls and gets no button,
   unless it also has changes that are commands only.
11. **List pages are in the breadcrumb.** The trail names every level and the list each was found in,
   each a link but the last: `local › Apps › support › Deployments`, `local › Apps › support ›
   Sessions › support-main › Ledger`, `… › Revisions › r2`, `… › Topology › front`. At 390 the trail
   collapses to the way up, named (`‹ Apps`), after the environment's dot.
12. **A section with nothing to say is not drawn.** Needs me with nothing waiting has no heading and no
   "nothing waiting" (the environment's, an app's, a session's, a session's peek); an app with nothing
   live, opened or spent today shows one quiet line instead of a band of zeros, and what it is comes up.
13. **A row's default action opens its page.** The row's name is the link (a middle or a cmd-click
   opens a new tab) and a click on the row goes there too; a peek drawer stays only where it offers
   what the row does not, behind a small control at the row's end.
14. **Guidance offers a prompt before a command.** The console is for people, and the CLI is mostly
   driven by a person's coding agent: how to change a thing is a prompt to copy (`AgentPrompt`: plain
   English naming the app, the thing and the goal, pointing at the Arbor CLI and `arbor docs`), the
   command it comes down to disclosed under it (*What it will run*). The change guide's steps take
   either. An operator's own commands (a provider's put, a flag and a restart) stay commands.
15. **An app's long text is rendered as Markdown.** A README, a sheet's prose, a sheet's line in a row:
   the kit's `Markdown` (marked's tokens to React elements, never HTML; headings demoted under the
   page's section; http, https and mailto links only; markup and images as their own text).

## 3. The pages, top down

Worked in the order the operator meets them: the home page, then the rest of
the environment's pages, then an app's, then a session's. A page not yet agreed is
listed with its question only.

### 3.1 Home: Watch the environment (`/`)

Rail: *Overview*. The first page after sign-in, and a hub: everything on it
exists to get the operator to the next page. Two audiences, served by two
states of the one page rather than two pages.

1. **Question**: for a new operator, what is this thing and how do I start;
   for an experienced one, is the system healthy and active, and what should
   I be dealing with right now?
2. **Dominant**: the operator's jobs, laid out generically, each entry
   carrying the live number that would pull you into it: *Needs me* (held,
   parked, failed; the oldest named), *Apps* (how many, how many live
   sessions), *Spend*, *Nodes* (how many heard), *Settings*. The job entries are the way to every other
   environment page; an app entry is the way down.
3. **Above the fold**: the health strip first: spend (today, with the rate),
   usage (live sessions, steps per second, calls per minute), and errors
   (failed turns and parks, as a rate); it has to say "alive *and* active",
   not merely up. Then the job entries. Later, anomalies join the strip as
   the thing that turns it from numbers into an alert.
4. **Vitals**: spend today · error rate · steps per second.
5. **Verbs**: none on the hub. Every entry is a link. The new-operator state
   is the exception: it names the CLI commands to copy (init, deploy, open a
   session), the console's part of getting started being to show the first
   session arrive.
6. **Not here**: details of anything. No session list, no app rows with
   their own columns, no node table, no spend by window: each is one click
   away on its own page. The hub shows a number and a reason to click.

The new-operator state is the page with no apps: the strip is empty, the
entries are replaced by the getting-started steps, and the first deploy
turns it into the hub. It is a state of the data, not a setting.

Reads: the page's view, composed of the environment's stats and the rates (`arbor.llm.calls`, `arbor.llm.cost_micros`, `arbor.runtime.parks`;
there is no steps counter yet, only `arbor.runtime.turns`, and a turn may
hold many steps: the counter is in the backlog, and turns stand in until it
lands), the apps, the nodes,
and for *Needs me* the sessions in the waiting states across apps.

768: the strip wraps to two rows, the entries to one column. 390: the strip
is the three vitals, then the entries.

### 3.2 Apps (`/apps`): Find on the environment, the way down

Rail: *Apps*. The way down; the page is about finding an app and going in.

1. **Question**: what apps do I have, and what does each do?
2. **Dominant**: the app list, one row per app: its name, what it does (the
   first line of its sheet, `sheet.md`), what is live (`latest → r2`, and
   how long ago that was published), its ingress kinds (`http`, `a2a`),
   open sessions, steps per second, spend today. A row with trouble carries
   the hazard mark with its counts (*12 held · 3 parked · 1 failed*): there
   can be hundreds, so the mark is a tally, never "one item". The list does
   not reorder for it, so it stays scannable.
3. **Above the fold**: the list, whole. A search and filter box appears only
   past ten apps (the same threshold the breadcrumb's app switcher uses).
   One line under the title says what an app is, short enough to cost
   nothing on a repeat visit; the paragraph version is the empty state.
4. **Vitals**: the environment's (spend today · error rate · steps per second).
   The per-app numbers are the row's columns.
5. **Verbs**: *Create app*, which opens the recipe: the CLI commands with
   this node's environment filled in (`arbor init <name>`, `arbor deploy
   --env <env>`), to copy. It is the one verb, and it is there to say that
   creating is the CLI's. The same recipe is the empty state's body.
6. **Not here**: everything about one app (its releases, settings, draft,
   evals, sessions): one click into the row. No aggregates, as cards or as
   a totals row: the hub has the live totals and Spend the windowed ones,
   and anything more waits for a need (owner, 2026-11-07).

Reads: the page's view, composed of the apps, each one's sheet line,
ingress kinds, latest revision and publish time, and stats.

768: the description and the ingress kinds fold under the name, numbers
stay in columns. 390: two lines per row (name and what is live; sessions,
steps/s and spend), the totals row kept.

### 3.3 Spend (`/spend`): Account the environment

Rail: *Spend*. The bill-reading page; the app's own Spend is the tuning page.

1. **Question**: how is our burn rate, is it alarming, and where is the
   money going? ("Are we going to be fired for this?")
2. **Dominant**: spend over time by app, one line per app, with the prior
   period ghosted behind it so a rise is seen, not computed; the window is
   picked from 1 d · 72 h · 7 d · 14 d · 1 m and the ghost is the same span
   before it (7 d shows days 8 to 14 behind days 1 to 7: this week against
   last week).
3. **Above the fold**: the totals strip: spend in each of the five windows,
   each with its change against the prior equal span, and the burn rate
   (per hour now, and the month projected at this rate against last month);
   the projection is the "alarming" answer. Any spend alert or anomaly sits
   in the strip, as on the hub; today that is a window whose change is
   large, later a detector. Then the chart.
4. **Vitals**: the environment's (spend today · error rate · steps per second);
   the vitals do not change by page, and here spend is already the page.
5. **Verbs**: none that mutate. Each app in the chart and the table links
   to that app's Spend. A future "stop spend" (pause the model providers)
   would belong on this page, where the operator is when they need it, as
   a confirmed verb with its blast radius stated; it is the one planned
   exception to mutations leaving the console, and it is not built.
6. **Not here**: the price sheet, which belongs to the provider, and the
   providers themselves (Settings); spend by
   revision, by actor and the costly sessions (an app's Spend); a session's
   cost (its core); caps (an app's settings); tokens and calls as such,
   which are causes and belong beside the app's breakdown.

Below the fold: spend by app as a table over the chosen window (the chart's
numbers, with the change), then spend by provider and model, since "what
did we pay each provider" has no other home.

Reads: the page's view, composed of spend by app and by provider and model
over each window and its prior span, and the current rate.

768: the strip wraps, the chart keeps its width. 390: the strip is the
chosen window's total, its change and the projection; the chart becomes the
by-app table.

Built 2026-11-09 at `/spend` (`?window=24h|72h|7d|14d|1m`, 7 d by
default), on the mock source; the API source awaits `views/spend`. Since the
owner's review (2026-11-10) the head has no figure (the Tank left it) and the
strip's window cards are the window's choice, each a button, the chosen one
selected.
Departures: the strip marks a window whose change passes +50 % in the
hazard's ink (the detector is later); the chart's last bucket is hollow
while it fills; the tool money, which no provider is paid, is a line under
the provider table; the calls no price sheet priced are said under the
chart (`2026-11-09-proposal-console-model.md` §7 item 11).

### 3.4 Nodes (`/nodes`): Watch the nodes

Rail: *Nodes*. The infrastructure: the nodes and what they are made of.
Not "Fleet", which the code uses: in LLM parlance a fleet is a collection
of agents, and the page is machines.

1. **Question**: are the nodes healthy, and how loaded is each?
2. **Dominant**: the node list, one row per node: id and version, last
   heard (and the heartbeat turning bad), residents (actors in a turn,
   idle, held), steps per second, CPU, memory, storage (database and blob
   bytes), uptime since `node_start`.
3. **Above the fold**: the nodes, whole; there are few. A node that has
   gone quiet or lost leases is marked and named first in a line above the
   list, the one place the list's order bends.
4. **Vitals**: the environment's three (spend today · error rate · steps
   per second), as on every page of this level. The rail's vitals belong
   to the level, not the page: they are the same wherever you are inside
   the environment, as an app's are the same on each of its pages.
5. **Verbs**: none; a node is run and stopped from its own machine. A row
   opens the node's page: its process metrics over time (`arbor.process.*`:
   CPU, memory, goroutines, GC pause), its storage, and its own activity.
6. **Not here**: anything about an app or a session; audit history. The
   node tail is telemetry and is never merged with an audit log (owner,
   2026-11-07). What happened on this environment in order (publishes,
   ingress changes, invites, terminations, operator actions) has no source
   today; if it is wanted it is a new environment-level log, its own page,
   in the backlog as a question.

Below the fold: the nodes' activity, live, merged across nodes and tagged
by node (`nodes/{id}/events`: polls that found work, claims, holds, turns
starting and ending with their steps, hibernations, lost leases, evictions,
sweeps, pumps; a short rolling window that expires). It is what makes the
page feel active rather than merely up; the node's page shows the same
stream for one node, beside its process charts.

Reads: the page's view, composed of the nodes, their heartbeats, residents,
storage, the current process numbers, and the merged activity window.

768: the row keeps id, heard, residents, steps/s; the rest fold under.
390: two lines per node.

### 3.5 People: not a page; Access, under Settings

Identity is the edge's: an authenticator turns a credential into a
`domain.Identity` (subject, audience, scopes), and the deployment brings
its own IdP. Arbor creates no people. What it holds at the environment
level is authorization: which audiences are operators and which scopes
each audience gets (`--operator-audiences`, `--audience-scopes`), and the
service identities with their tokens. The directory (managed identities,
invites, reissue, revoke, `/v1/auth/redeem`, dev tokens) is the built-in
issuer's, a construct of the local and development environment, present
only when no external IdP is configured.

So there is no People page. *Access* is a section of Settings:

- the audience → scopes mapping as it is in effect, with the operator
  audiences marked; read-only, since it is deployment configuration, with
  the flag or key to change it named beside it (the recipe);
- the service identities and their tokens (mint, revoke);
- the managed identities and invites, with Invite, Reissue and Revoke,
  shown only when the built-in issuer is on: a state of the environment,
  as the hub's new-operator state is, not a setting.

"Who is this person in a session" is answered at the session (its
participants, and identify), never globally. Per-app admission (the role
map, which audiences a role admits) is the app's settings, not this page.
The rail is *Overview · Apps · Spend · Nodes · Settings*.

### 3.6 Settings (`/settings`): Administer the environment

Rail: *Settings*. A table of contents; each entry drills into the thing
that is configured, and the thing's own page decides what is editable.

1. **Question**: how is this environment configured, and where do I change
   a given thing?
2. **Dominant**: the sections as a stack, each with its count and its one
   line: Providers (4 · anthropic, cloudflare, ollama, …), Access (2
   operator audiences · built-in issuer on), Tunables (3 keys set), Reference
   (the configuration reference, the SDK types, the settings schema, the
   capabilities).
3. **Above the fold**: all the heads; nothing else.
4. **Vitals**: the environment's.
5. **Verbs**: none on the contents page. Each section's page carries its
   own, and what is editable there depends on the component: a provider's
   models refresh and its price sheet may be put; access mints and revokes
   service tokens and, with the built-in issuer, invites; a tunable is put
   by key. What a page cannot change in place it names the CLI command or
   flag for (the recipe).
6. **Not here**: anything per app (its settings, overrides, role map,
   draft: the app's pages); the nodes (Nodes).

Section pages, each its own card when it is drawn: `/settings/providers`
and `/settings/providers/{name}` (endpoint, models, price sheet, the
future pause), `/settings/access`, `/settings/tunables`,
`/settings/reference`.

768 and 390: the stack, unchanged.

The environment's row is agreed (2026-11-07): *Overview · Apps · Spend ·
Nodes · Settings*; the journal is a node's tail; there is no people page.

Built 2026-11-09 at `/settings` (the view's four sections; a path under it marks its
row). Since 2026-11-10 (the Connections pass) it carries two sections that read their own
routes and are not in the contents: **Recipes** beside the providers (a ruled list: name ·
kind · ready or a shipped template to complete · the scopes as a code list · the client, present or
not, and the client secret's reference · the last put; the callback to register at a
provider above it (whole from the listing's `callback_url` when the node has a public URL, since K1;
else the path and what goes before it); Edit and Add a recipe open a drawer form at `?peek=recipe:<name>` /
`?peek=recipe:new` that refuses a literal client secret; Delete asked first; Register beside
an `mcp` recipe with no registration, a client id optional, a refusal's reason shown) and
**Secrets** after Access (the environment scope's records, never a value; Put, Rotate and
Delete as light forms, the value in a password field cleared after). These are the admin's
light forms the mutations rule keeps in the UI.

Since the owner's review (2026-11-10) the page is tabs (`?tab=`; a path under /settings opens
its tab): Model providers, Prices (the price sheet, its own tab), Connections (the recipes, the
callback URL prominent), Access, Secrets, Tunables, Modules; the contents' tiles are gone, each tab
carrying its count and its hazard's mark, each panel its own intro (the page's `PageIntro`) and,
where the tab is changed outside the console, *How do I change this?* beside its counter (rule 10:
Model providers, Prices, Access, Tunables, Modules; not Connections or Secrets, changed in place). The search counts its matches
per tab and points from a tab with none at the ones with some.

### 3.7 An app's pages

The level's rail: *Overview · Operations · Sessions · Deployments · Revisions · Quality ·
Spend · Settings*. Deployments is Ship (the ingresses and their traffic);
Revisions is the one lifecycle of the configuration (the draft as the
working copy, the published history, each revision's configuration tree,
the releases as a child list with a page per release; §3.7.4); Quality is Evaluate (the evals, the
monitors, the experiments, the benchmarks, the probes; renamed from Evals
2026-11-08 to match the CLI's `arbor quality` group, §3.7.5); Settings is
what this environment supplies the app (models, endpoints and credentials,
capabilities, schedules: the keys that do not change by revision; §3.7.7),
not the environment's own. Today's tabs fold as: code → Revisions (the
releases, a child list, a release's source on its page); configuration and prompts →
Revisions (the tree; a change stages into the draft); schedules →
Settings; partitions → Sessions; ingress → Deployments; revisions →
Revisions; topology → Overview's Actors; the module tabs → Sessions'
filters or Settings (capabilities).

The level's vitals: **live sessions · needs me · spend today**. Steps per
second and the error rate are the environment's; inside one app the three
glances are how many are running, how many are stuck, what it costs.

#### 3.7.1 Overview (`/apps/{app}`): Watch the app

Rail: *Overview*, with *Operations* directly under it. An introduction to the app, not a wall of
state (owner, 2026-11-07): the page that makes `/apps/support` different from `/apps/cairn` at a
glance. How the app is running is the Operations page's; the Overview only sums it up and links there.

**Question**: what is this app, what is it made of, and how is it set up? **Verbs**: *Open a session*
(an ingress and a root; a light form in a drawer, `?peek=open`). Nothing is published, configured or
settled here.

As built (the owner stamped this layout on 2026-11-15, from the variants tried the day before;
`pages/app/Overview.tsx`, over `data/sheet.ts`, which reads the node's generated capability sheet
back into its sections and rows):

1. **Introduction band**: a tinted band across the content's width: the app's name with its state, the
   fact line (environment, ingress, when and by whom it was published, the counts of revisions and
   releases), and the app's own summary in a larger face (the overview's `head.summary`: the bundle's
   declared one, else the README's first sentence; a generic sentence where there is none).
2. **Operations bar**, flush under the band (`OpsBar.tsx`): one thin row, the whole of it a link to
   Operations. Its segments: what needs the reader (the count and the oldest named, else "Nothing needs
   you"), spend today with its hours as a small graph, sessions (live and opened today), steps (today,
   per second, and the error rate), then the way to Operations. Only spend has a graph, because the
   view serves a series for the hours of spend and none for sessions or steps.
3. **Left column**: the README (the sheet's About, rendered as Markdown at the prose measure, the
   summary's sentence cut where it opens the first paragraph since the band said it), then
   Requirements, Configuration and Prompts, each a table.
4. **Right column**, after one hairline: Participants (a table of the roles and their access), Actors
   (a table: the name, the type in words beside its mark, and what it is for), Sessions (the rules every
   session runs under, as key and value with a muted line saying what each key is) and Recent
   deployments (ingress, revision, by, when, with the way to Deployments). Sections are parted by
   space, not rules; a table's rows keep their hairlines. An app with nothing published says so where
   the columns would be.
5. **Section help**: a section's head may carry an info button that opens a reference drawer for that
   section (what it shows and the words it uses; `console/Help.tsx`, the topics in
   `pages/app/overviewHelp.ts`, the open topic in `?help=`).

Operations (`/apps/{app}/operations`, `pages/app/Operations.tsx`) holds what the Overview once showed
below its head: needs me across the sessions with its verbs, the live sessions beside spend today (with
its hours), live sessions, the needs-me count, the error rate and steps per second, then the recent
deployments and the Revisions line. The rail's Operations entry carries the needs-you count in the
hazard's ink, and the app level's shell draws the same bar, thinner, above every other app page except
the Overview and Operations.

Responsive: at 1440 and 1024 the band spans the content and the two columns are equal; at 768 and 390
the columns become one (the README and its setup, then the facts) and the band's padding and name get
smaller. The bar is one line at 1440 and 1024, wraps to two at 768 and keeps needs you, spend and the
link at 390.

An app's summary also appears on the Apps list (`views/apps` `apps[].summary`).

#### 3.7.2 Sessions (`/apps/{app}/sessions`): Find in the app

Rail: *Sessions*. The first unbounded list, and the one the palette's
session search is scoped to, so its filters are the vocabulary.

1. **Question**: which session? The one from Tuesday with that label; the
   ones stuck right now; the ones in partition `acme`.
2. **Dominant**: the session list, newest first: label and id, state
   (running, waiting on a human, parked, done, closed, archived),
   partition, the revision it is pinned to, placement, opened when, last
   activity, spend, participants.
3. **Above the fold**: the filters, always present here, in a narrow
   column beside the list (chosen by the owner 2026-11-12 from three
   layouts): the search (label, an id's start, the caller's external id);
   the states as a list with their counts right-aligned (*Running 4 ·
   Waiting 1 · Parked 1 …*; several at once, none chosen is every state
   but archived); needs me only and show replays; then ingress, revision,
   partition, when it opened, and an ended session's outcome while closed
   or archived is chosen, each a labelled list of its options. Over the
   list, a strip charts when the listed sessions opened (a histogram over
   the list, as Kibana draws one): a bar per time bucket stacked by state,
   a quiet time axis, a legend of the states present, each bar named by its
   bucket and its count by state; its caption says it draws the listed rows
   (*Opened · the 25 listed of 33*), since the view serves only those. Then
   the list, in every other pixel of the width: the session's label alone
   in its cell, its id a column of its own, a replay's mark a Kind column
   shown with the replays.
4. **Vitals**: the app's.
5. **Verbs**: none on the list beyond opening a row and copying its
   reference. Import a session is a recipe, not a button.
6. **Not here**: anything inside a session; the needs-me queue as such
   (Overview and the hub show it; here it is a filter); a closed session's
   archive and purge (its own page).

Archived sessions are in the same list, greyed, hidden by default until
the filter asks for them: the row stays as the index after archive, so the
list is honest about history. Partitions are metadata on a session, not a
container inside the app (owner, 2026-11-07): a column, a filter and a
group-by here, and a partition's own small page
(`/apps/{app}/partitions/{key}`: its mode, its running session, its
history) reached from the column. Today's Partitions tab becomes that.

Reads: the page's view: the sessions filtered and paged, with the state
counts for the column.

1440: the column and, beside it, every column but steps and opened (the
strip says when). 1024: the column stays; the list keeps the state, the
session, spent, last activity and the peek control. 768: the column
collapses into a *Filters · n* disclosure above the strip
(`?filters=shown`), its groups side by side; the list keeps the external
id, ingress and revision too. 390: the disclosure's groups stack; the list
keeps the state, the session and last activity; anything wider scrolls in
the list's own frame.

Reworked 2026-11-10: the kit's `PageHead` with an intro (what a session is); a row's default action
opens the session's page (its label the link, a click on the row too, a modifier a new tab), and the
peek drawer stays behind a small control at the row's end, since it carries what the row does not
(the release, the cap, how long it ran and how it ended, needs me with its verbs). Reworked
2026-11-12: the filter column and the strip replaced the filter bar above the list and its narrow
drawer (`?peek=filters`).

#### 3.7.3 Deployments (`/apps/{app}/deployments`): Ship

Rail: *Deployments*. The model's chain (`docs/model.md` §5.1): a build
(code by digest) → a release (a developer's semver tag on one build) → a
revision (`rN`: a release plus a settings snapshot; what a session pins) →
an ingress (the address sessions are opened through; it points at one or
more revisions, directly, through a label, or by a split). "Deployment" is
the act of getting a release served through an ingress, which is what this
page is about. Revisions are referenced here and have their own page.

1. **Question**: what is alive, through which ingress, how much traffic is
   flowing through each, and is a split doing what it was told?
2. **Dominant**: the ingresses as a list of cards, not a table: each card
   headed by the ingress's name and its note (its description, so what
   each one is for is read on this screen), and drawn as its routing: the
   ingress on the left, edges to the revisions it serves on
   the right, through a label where it follows one (`prod → stable → r3`);
   on a split, each edge carries the configured weight and the observed
   share side by side (*50 % · 31 %*), and a mismatch beyond a tolerance is
   marked (the "told 50/50, getting 30/70" case). Beside the drawing, the
   card's numbers: kind (`http`, `a2a`), public or private, created and last
   moved (by whom), sessions open through it now, sessions opened today,
   steps per second through it.
3. **Above the fold**: the cards, whole; an app has few ingresses. A
   pending ingress move in the draft is one line on the card it would change ("the
   draft moves this to r4"), linking to the draft on Revisions.
4. **Vitals**: the app's.
5. **Verbs**: none on this page. Retargeting, splitting and publishing are
   the CLI's, documented in place (the recipe: `arbor ingress set
   prod --split r3=50,r4=50`). The one caveat, to decide when it is
   carded: an ingress's own page may carry light traffic-allocation
   controls (nudging a split's weights, retargeting to a label), since
   that is a terminate-class verb done while watching the numbers.
6. **Not here**: the revisions themselves and the draft (Revisions); the
   configuration's values (Settings); evals; the sessions opened through
   an ingress (Sessions, filtered).

The ingress page (`/apps/{app}/deployments/{ingress}`) is the detail: the
routing drawn large, traffic over a window per revision (configured vs
observed), the ingress log (every move, who, when), its outbound target,
and the A2A card when its kind is `a2a`.

Reads: the page's view: the ingresses with their notes, their targets
resolved to revisions and effective splits, the draft's ingress moves, and
per ingress the open and opened-today counts, steps per second and the
observed share per revision. The traffic numbers come from telemetry, not
from the sessions: `session.ingress` is already a facet beside
`bundle.revision`, so a view over the metrics gives configured against
observed per ingress and revision (`docs/tasks.md`).

768: the cards one per row, the drawing above the numbers. 390: the
drawing narrows to ingress → revision names with the two percentages; the
numbers two lines.

Built 2026-11-09 at `/apps/:app/deployments` on the mock source; the API
source awaits the app's `view/deployments`. The cards are one a row at every
width (the drawing and the numbers side by side need the row). Drawn beyond
the card, quiet under each drawing: the entrances with who may enter at each
(the role map in words), the outbound target with its dead letters (where the
Home's webhook item lands, `2026-11-09-proposal-console-model.md` §3.8's LEVEL? note) and the
schedules firing through the ingress (their pause and arming stay Settings').
The recipe is one CLI line per ingress under the cards, its current target
filled in. No verbs and no log on this page, as the card says: the log is the
ingress page's (`/deployments/{ingress}`, not built), the card shows the first
and the newest move.

Reworked 2026-11-10 around the owner's question, how do I reach this app and what is its public
surface? The thing is an *ingress* everywhere on the page, and the intro says what one is. Each card
leads with how you reach it: what it points at as a sentence (`This ingress points at the revision
labelled latest, currently r2 (release 0.1.0-dev.1).`), the address a client uses, copyable, from the
route table (http: `POST <node>/v1/apps/{app}/ingress/{ingress}/sessions {"root": …}`, and for a
key-instanced root `…/roots/{root}/instances`; a2a: per exposed root its card `GET
…/roots/{root}/agent-card.json` and endpoint `POST …/roots/{root}/a2a`), beginning with the node's
public origin (`origin`, since K1) or, when the node has no `--public-url`, `<node>` a placeholder with
its note; then the roots it reaches, each its kind and who may speak to it (its roles and whom they
admit, per root in the revision the ingress resolves to, `entrances.roots[].roles` since K1; the app's
role map said once only for an older node that names none).
The drawing captions each piece (ingress, label, revision, release). Under the cards, **What you can
do** with the picked ingress (a card's *What can I do with it?* picks it): move it, split it, add one,
make it public or private or change its kind, set or stop its outbound webhook, remove it (not
`latest`; no CLI command, the draft's route said plainly), each a sentence and a prompt for a coding
agent with its `arbor ingress set …` line disclosed. The shown addresses are joined from their
segments, not written as `/v1` literals, since `ui_test.go` reads a literal as a call and these are
participant routes the console never calls. Asks: a CLI command to remove an ingress (the origin and
the roles per root were served in K1); `arbor release`'s help (now `arbor ingress set --help`) still says `--kind http` is "the one built" though the catalog takes
`a2a`.

#### 3.7.4 Revisions (`/apps/{app}/revisions`): what the app runs, what is about to change, what changed before

Rail: *Revisions*. Rewritten 2026-11-08 after the owner saw the seam: the
draft and the published revisions are **one lifecycle** (edit the next
revision; publish it; it joins the history), and the earlier plan split
them across two sibling pages, Settings for the editing and Revisions for
the history, with the draft on both. One page now: the draft is the
**working copy**, pinned above the history, and the configuration tree is
the detail view of any revision, the draft included (git's shape: working
copy, then commits). A revision is a release plus the configuration it
pinned, so its page has the configuration, and the **releases** are a
child list beside the revisions with a page per release.

The draft is one per app, staged by `arbor settings set`, by `arbor
release`, or by an experiment's promote; `arbor draft publish` turns it
into `rN`.

1. **Question**: what does this app run, what is about to change, and what
   changed before?
2. **Dominant**: the revision list, newest first: `r6 · 2 h ago · release
   1.5.0 · by local · "tighten triage prompt"`, its labels (`latest`,
   `stable`), which ingresses serve it now, the sessions pinned to it (and
   how many still running: a running session on an old revision is the
   thing one forgets), what changed from the one before as a **minified
   diff** (*+2 keys · ~1 key · release 1.4.0 → 1.5.0, 3 files*, or *release
   unchanged*: a code-only and a settings-only revision read differently at
   a glance), and its **benchmark profile** (*3 green · 1 yellow · 0 red · 1
   not run*, the heat map's row, linking to Benchmarks). A row opens the
   revision's page.
3. **Above the fold**: the **draft, pinned as the working copy**: what it
   would change (the keys; a promote names its experiment and candidate),
   who staged it and when, its warnings and anything that would refuse to
   publish, with **Publish** and **Discard** right there; or *nothing
   staged*. Under it the unpublished releases line (*1.5.1 released by
   local, not in a revision*, linking to its code). A **search box over
   keys** that lands in the tree of the draft (or of `latest` when nothing
   is staged) with the key highlighted: with flat keys in the hundreds,
   "where is `triage.model`" is the job more often than browsing. Then the
   list.
4. **Vitals**: the app's (live sessions · needs me · spend today).
5. **Verbs**: **Publish** and **Discard** the draft (one-choice, confirmed;
   a publish mints a revision and says which). **Compare**: pick a revision,
   then the target, in a modal, and see the full diff between the two,
   configuration and code; the row's minified diff is the summary, Compare
   is the whole, and it lives here because this is where the siblings are
   seen. Moving a label is the CLI's, named in place.
6. **Not here**: the ingresses and their traffic (Deployments); the
   environment's values for this app, models, endpoints, capabilities,
   schedules (Settings, §3.7.7: they do not go through the draft); the
   experiments that produced a candidate (Quality; the draft says "staged by
   promote of c3 of *faster transfers*").

**The revision's page** (`…/revisions/rN`, and `…/revisions/draft`: the
same page, two states). The head: the release, when and by whom, its note,
the labels, the serving ingresses, the pinned sessions; for the draft, who
staged it and the verbs. Then the **configuration tree**: the schema tree
(`catalog.SettingsSchema`), one row per key with *default · override ·
effective*, the key's **home** marked (a key homed in the environment shows
its effective value here and links to Settings, since it does not change
through the draft), the diff against the previous revision marked on its
rows (for the draft: the pending values marked), prompts as `prompt.<id>`
rows with a drawer for the text; the `role.*` keys as an **Access** group
read as sentences (*`escalate` admits attribute `tier=enterprise`*) beside
the seats the release declares: the role map is revisioned on purpose
(owner, 2026-11-08: a release can add a role, so the map for it must land
in the same publish). Editing a key is the CLI recipe with the
current value filled in (`arbor settings set prompt.triage=… --env prod`,
which stages into the draft), shown on both states, because "I want to
change this" starts from looking at what runs today. The draft's page adds
what the review shows today: each changed key before and after, the blocks
and the warnings, the release it would take, the ingress moves.

**Releases** (`…/revisions/releases`, and `…/revisions/releases/{version}`),
children of Revisions, read-only (owner, 2026-11-08: code changes need a
home in the app, as a view, not an editor, and it is the releases, a list
and a drill-down, not a "code" tab). A release is a semver on a build; a
revision pins one. The **list**: every release newest first, its version,
when and by whom, the build hash, the SDK it built against, which revisions
pin it (*r5, r6*, or **not in a revision**, marked: the unpublished line
above the fold links here), and what changed from the previous release in
a line (*3 files · +1 tool · a new actor*). The **release's page**: the
head (version, build, SDK, when, the revisions that pin it); what the
bundle declares (the actors and their definitions, the tools, `uses`, the
schedules, the label schema, the exposure); the **file tree with the
source** (Arbor keeps a release's sources beside its artifact); and the
**diff against the previous release**, file by file. The revision's page
links to its release; Compare on two revisions whose releases differ
shows the file diff beside the configuration diff. Depth three, so a
release opens as a drawer from the list and from a revision (the head and
the file list) and as a page for the tree and the diff (§2). Not a rail
entry: a release matters through the revisions that pin it, and the list
lives beside them.

Reads: the page's view: the revisions with their releases, labels, serving
ingresses, pinned-session counts, change counts and benchmark profiles;
the draft's summary and review; the unpublished releases. The revision's
view: the pinned configuration with the three columns and homes, the diff.
Compare reads the two revisions' diff. Releases read the releases with
the revisions pinning them, and a release's manifest, sources and file
diff.

Retired here (2026-11-08): the **Variants** tab and the variant's page that
were under Revisions. The candidate (the variant renamed) lives inside its
experiment (§3.7.5, Candidates), and the settings-as-a-document page that
was to be §3.7.7 is this page's tree.

768: the row drops the serving ingresses and the benchmark profile to a
disclosure. 390: two lines per revision (number, age and note; release and
change count), the draft line kept; the tree one column (effective) with
the others in a drawer.

Built 2026-11-09 at `/apps/:app/revisions` (the list), `…/revisions/rN`
and `…/revisions/draft` (the revision's page), `…/revisions/releases` and
`…/revisions/releases/{v}`, on the mock source; the API source awaits the
views. Departures: Compare is a drawer (`?peek=compare:r1..r2`), the kit's
one dialog, not a modal, picked by two boxes in the history; the tree's row
is the effective value with the document it comes from as a tag, the default
and the parent's value in the row's facts (its chevron), not three columns;
at 390 the tree keeps key and value with the tags under them.

Since 2026-11-10 every head of the section is the kit's `PageHead` with an intro (what a revision is,
the draft, a release, one release's page); the draft's block and the revision's configuration carry
*How do I change this?* (`?peek=change:draft`, `?peek=change:config`: stage with `arbor settings set`,
review, publish, each a prompt for a coding agent with its command), and a key's facts say how to
change it as a prompt with its `arbor settings set` line disclosed.

#### 3.7.5 Evals (`/apps/{app}/evals`): Evaluate

Rail: *Evals*. The model (`docs/2026-10-21-design-eval.md` §4): a case is a situation
(an origin, stubs, a feed, an until, checks), a set is an ordered list of
cases (the regression set), a variant is a hypothesis (a base revision or
label plus an overlay), a run is the experiment (cases × variants, one the
baseline, with a purpose: probe, regression, A/B, judge), a trial is one
execution (a real session of kind `trial`), a result is the finding kept
per cell. A probe is a run of one inline case and is the author's inner
loop, CLI-shaped.

**Pending the evals refactor** (owner, 2026-11-08). The cards below were
agreed against the model as built; the model was then redesigned and the
second brief agreed the same day: `docs/2026-11-08-design-eval-v2.md`. Its nouns, which
these cards will be re-walked against: an **eval** is a matcher (when; the
window judged and the context the judge reads) plus judgements and a grade
rule, yielding **grades** (one scalar each, with measures) wherever it
matches; a **monitor** grades live sessions by filter, sample and trigger;
a **probe** is the ad hoc what-if; an **experiment** is the formal one and
the container of the offline work (candidate, gather, its cases,
the deciding evals, runs, conclusion, promote); a **benchmark** is a
standing set of cases run against each new revision, its score tracked; a
**run** is an experiment's or a benchmark's cases under arms; a
**replay** one case under one arm; *variant* is **candidate** and lives
inside an experiment. What that does to the pages here: the live matrix's
cell becomes the monitors' mean grade and count; the Variants tab under
Revisions (below) goes, replaced by an **Experiments** page of the app;
the runs, run and cell pages become the experiment's children; the probe's
page gains *formalize*. The rail entry is renamed **Quality** (owner,
2026-11-08: the CLI groups these commands as `arbor quality *`, and one
word serves both; it also frees "Evals" to mean the list of evals inside
it); the URLs below move to `/apps/{app}/quality/…`. Quality's landing page
is the live matrix; its children Evals, Monitors, Experiments, Benchmarks,
Probes. The re-walk is complete (2026-11-08): the current cards are the
ones from **Experiments** onward, at the end of this section.

**Superseded cards.** From here to Experiments the cards were agreed
against the model as built (eval with its case set, variants, runs with
purposes, trials). They are kept as the record of the layouts the re-walk
preserved (the two-column cell, the grid, the transposed matrix, the probe
as a cell) and are not current: read the cards at the end of the section.

The console's noun is the **eval** (owner, 2026-11-08): an eval is what the
operator names and runs, and it contains its case set and its runs. The
model's `set` is the eval's case set; "set" stays in the API and the docs.
(Today one eval is one set; if an eval comes to hold several sets, that is
a model addition, not a page change.)

Why the old page was a mess: it was the run's grid, the cell's view, the
variants with promote and the tuning controls on one URL, and it treated
runs of every purpose alike.

Two rules for every evals page (owner, 2026-11-08). **Cost everywhere**: a
run, a cell, a trial each show what they cost, as a column or a figure,
since cost is the number that gets the most attention. **Twice the
explanation**: every evals page says in plain words what the thing on it
is and what is happening (what a run is, what the baseline is, why a cell
is empty, what a probe was for), inline and in the kit's prose style, not
behind a help icon; the model is the least familiar in the console and the
pages carry that weight. A probe, in those words: the author's quick
question, "with this prompt, what does the agent do at step twelve of
yesterday's session?", answered by one trial forked from that session and
compared to what it did; seconds and pennies, fired from the CLI, kept
only if the author saves it as a case.

1. **Question**: is what is live tested, and did it pass?
2. **Dominant**: the live matrix, transposed so the long axis is vertical:
   a column per live revision (every revision an active ingress serves,
   headed `r3 · prod`, `r4 · canary, latest`), a row per eval, each cell
   the last run of that eval against that revision: pass rate (or, for a
   judged eval, the delta against its baseline), when; empty is "not run",
   the alarm. A cell opens the run; a row opens the eval.
3. **Above the fold**: the roll-up per live revision as the header row
   (*r3 · prod: 38 of 40 pass · 1 failing · 1 not run*), then the rows,
   ordered by what needs attention: failing on any live revision, then not
   run against one (the newest live revision first, since it is the
   unknown), then passing, oldest run first; by name within a tier. A row
   moves only when its tier changes. Past ten evals, a filter bar: the
   tiers as chips with counts, free text over the name.
4. **Vitals**: the app's.
5. **Verbs**: none. Running an eval against a revision, adding cases,
   promoting: the CLI, named in place; an empty cell's recipe is that
   command filled in (`arbor eval run <eval> --revision r4`).
6. **Not here**: a run's grid and cells (the run's page), promote (the
   run's page, on a variant), the cases (the eval's page), A/B and probe
   runs (the runs page), the draft (Revisions).

Child pages: the eval (`…/evals/{eval}`); its runs
(`…/evals/{eval}/runs`) and every run of the app (`…/evals/runs`), one
component, the app-wide one with an eval column (owner, 2026-11-08: "why
not both"); a run, canonically under its eval
(`…/evals/{eval}/runs/{id}`); a cell (`…/runs/{id}/{case}/{variant}`); the
eval's cases (`…/evals/{eval}/cases`, the full list; the eval's page shows
the first rows) and a case (`…/cases/{id}`); the probes (`…/evals/probes`: the probe runs bucketed on their own, off the
runs list; owner, 2026-11-08). The variants live under Revisions (§3.7.4), since a
variant is a candidate revision; the eval pages link to them. For the URLs
to hold, a run names an eval or it is a probe (an ad hoc A/B is then an
eval whose cases are live forks); that rule is put to the module in
`docs/tasks.md` in place of a third, "ad hoc" kind.

The words, each with one meaning: **eval** (the yardstick: a case set and
its runs), **case** (one situation and its checks), **run** (one
experiment: cases × variants), **variant** (the change being tried: a base
plus an overlay; the candidate), **baseline** (the variant it is compared
against), **trial** (one execution of one case under one variant, a real
session; a run has one per cell, and a variant's trials across runs are
what its page aggregates), **cell** (a trial's place in a run's grid and
its result), **probe** (the author's one-off question). Agreed so
far: the evals page, the eval's page, runs, the run; the cell, the case and
the probes are to be reviewed.

##### The eval (`/apps/{app}/evals/{eval}`)

At a glance, how the app does on this eval; the drill-down is under its runs.

1. **Question**: what does this eval test, how has it done across
   revisions, and where is it failing?
2. **Dominant**: the trend: pass rate (or baseline delta) over the eval's
   runs, revisions on the x-axis (two runs against `r3` are two points at
   `r3`, so flakiness shows as vertical spread), the live revisions marked.
   Under it the eval's runs, newest first: what it ran against (a revision
   or a variant), the headline, failing cases, when, who or what started it
   (operator, schedule, CI). A row opens the run.
3. **Above the fold**: the eval's note and its standing on each live
   revision (its row of the matrix, repeated so the page stands alone);
   **how this eval judges**: its judges and their rubrics, the objective it
   ranks by ("resolution in fewer turns, cost under X"), its holdout (the
   cases kept back for a candidate's one true scoring): the expectation is
   the eval's, in plain words (owner, 2026-11-08); the trend; the first
   runs. Below: the first of the cases (the full list is `…/cases`), in the set's order (a
   stable sort; the failure count across the eval's runs is a column, and
   a case that keeps failing is marked, so the broken and the flaky are
   seen without the list moving), each a line (`#12 · from session 0ee4 at
   step 20 · checks: lookup_order called with order · reply mentions
   carrier`). A case opens its own small page (origin, stubs, feed, until,
   the checks in full, the session it came from).
4. **Vitals**: the app's.
5. **Verbs**: *Run*, with one picker: the revision (or a variant) to run
   against, the newest untested live revision preselected; defaults for
   the rest. It is the one eval verb in the console, because the "not run
   against r4" cell asks for exactly one choice; anything more (policy,
   several variants, keeping trials) is the CLI's recipe, and
   `arbor eval run` stays the CI entry. An eval does not run against a
   session: the session → eval direction is harvesting a case from a step,
   and that verb sits on the session's page. Adding cases: the CLI.
6. **Not here**: a run's grid and cells (the run's page), promote (the
   run's page), variants (reached from the runs that used them), other
   evals.

##### Runs (`/apps/{app}/evals/runs`, and the eval's `/apps/{app}/evals/{eval}/runs`)

Agreed 2026-11-08; the headline column's shape (one column read by purpose,
or several) is to be settled when the page is drawn live.

1. **Question**: what has this eval run lately, what is running now, and
   what did each run say?
2. **Dominant**: the runs, newest first: status (running with progress,
   done, failed, cancelled), purpose (regression, A/B, judge; probes hidden
   unless asked), on the app-wide page the eval (or *ad hoc*, marked, for
   a run that names no set), what it ran against (a revision, or the variants
   compared), the headline (pass rate; the winner and its margin; the
   judge's mean), the run's cost, when, who or what started it (operator,
   schedule, CI). A row opens the run.
3. **Above the fold**: running runs first as the live block with their
   progress, then the list; a filter bar from the start (purpose, status,
   revision, started-by, a time range), probes off by default.
4. **Vitals**: the app's.
5. **Verbs**: *Cancel* on a running row. Starting one is the eval's Run or
   the CLI.
6. **Not here**: the grid (the run's page), the trend (the eval's page).

A run's cost is a column: every trial is real model calls, and this is
where "the nightly regression costs $4" is seen; the app's Spend shows
evals as a line of their own, since trial sessions would otherwise hide in
the app's total.

##### The run (`/apps/{app}/evals/{eval}/runs/{id}`)

Agreed 2026-11-08, with Promote moved off it (below).

1. **Question**: what happened in this experiment, cell by cell, and which
   variant won?
2. **Dominant**: the grid: a row per case in the set's order, a column per
   variant with the baseline first and marked; each cell its verdict
   (pass, fail, the judge's score, the compare against the baseline cell),
   coloured only by state. The objective's ranking of the variants as the
   footer, the winner marked, cost and turns per variant beside the score,
   so "better" is read against "dearer".
3. **Above the fold**: the run's head (its purpose, what it ran against,
   who started it and when, status with progress while running: cells done
   of total, the current cell) and the ranking; then the grid's first rows.
4. **Vitals**: the app's.
5. **Verbs**: *Cancel* while running. Not Promote: one run is one piece
   of evidence about a variant, and the decision to ship it is made over
   the variant's whole record, on the variant's page; a column header
   links there ("in 3 runs; see its record").
6. **Not here**: a trial's innards (a cell links to its trial session, a
   session page), the variant's definition in full (its page), the eval's
   history (the eval's page).

##### The case (`/apps/{app}/evals/{eval}/cases/{id}`)

Agreed 2026-11-08. A case is an example, usually of something that went
wrong, captured so it can be replayed; the expectation is the eval's (its
judges and objective), and a case's own checks are only the specifics that
example can state, which many harvested cases will not have.

1. **Question**: what happened here, how is it replayed, and does it keep
   failing or flaking?
2. **Dominant**: the situation, read as an example: where it starts (fresh,
   or forked from session `0ee4` at step 20, with that conversation up to
   the point, constrained like the cell's columns), and what happened
   originally past the point, the failure it captured, marked. Then how it
   is replayed: the stubs the next tool calls get (`lookup_order → {
   status: "shipped", carrier: "DHL" }`), the feed (the messages fed in
   after the point), the until (when the trial stops). Then its own
   checks, when it has any, each in plain words and in canonical form
   (*`lookup_order` is called with `order: A-20481`*; *cost under $0.10*).
3. **Above the fold**: a plain sentence ("case #12 *late order lookup*,
   harvested from session 0ee4 at step 20 by local on 3 Nov; in 2 evals;
   failed 4 of its last 10 trials"), the situation, the replay. Below: its
   checks, then its history, a row per trial of this case, newest first
   (the run, the variant, pass or fail, cost, linking to the cell), so a
   flaky case shows as alternating verdicts and a broken one as a straight
   run of failures.
4. **Vitals**: the app's.
5. **Verbs**: none. A case is immutable (an edit is a new case); adding or
   deleting is the CLI's, named in place. *Open the origin session* is a
   link.
6. **Not here**: the eval's trend and judging (the eval's page), the run's
   grid, the prefix as bytes (the module's archive file, not the operator's).

768: unchanged. 390: the origin conversation constrained tighter, the
replay as a list.

##### The cell (`/apps/{app}/evals/{eval}/runs/{id}/{case}/{variant}`)

Agreed 2026-11-08. The most important evals surface: the candidate's
output beside what it is compared against, and the judgement under it, so
the operator can judge the judge (a probabilistic test, not a
deterministic one).

1. **Question**: what did the candidate do differently, and was the
   judgement of it right?
2. **Dominant**: two columns from the fork point: on the left what it is
   compared against, on the right what the candidate did; each the
   conversation past the point (the agent's replies, the user's or
   simulated user's messages, the tool calls with arguments, in order),
   height constrained with scrolling inside and *Expand* for the full
   length, the first divergence marked in both. The left column toggles
   between **baseline** (the base revision's trial on the same case and
   stubs; the default, the comparison the run made and the judge saw) and
   **original** (what the origin session did past that step, when the case
   came from one).
3. **Above the fold**: a plain sentence of what this is ("case #12 *late
   order lookup*, from session 0ee4 at step 20, under variant *shorter
   triage* against baseline `r3`; failed 1 of 3 checks; $0.04"); the two
   columns; then the judgements: each check with pass or fail, what it
   expected and what it saw; the judge's score with its reasoning in full,
   directly under the evidence it judged.
4. **Vitals**: the app's.
5. **Verbs**: none. *Open the trial session* is a link, present when the
   run kept its trials. (A future verb, "the judge was wrong", recording
   an override on the result, is a model add; noted only.)
6. **Not here**: the grid (the run), the case's full definition (its page;
   the head links to it), the variant's overlay (its page).

Below the fold: the step-by-step diff of the committed slots (state
written, tool arguments as structured values), and the kept excerpt raw.

768: the two columns stay side by side, narrower. 390: the columns stack,
candidate first, each constrained, the toggle kept.

##### Probes (`/apps/{app}/evals/probes`, and `…/probes/{id}`)

Agreed 2026-11-08. A probe is the ad hoc experiment: "what would happen at
this step if I changed this one thing?", one trial forked from a real
session, nothing saved unless the author says so. It is also where the
regression set and the candidates come from when the author works from
real sessions: its situation can become a case, its change a variant, and
the path is probe → case and/or variant → run → the variant's scorecard →
promote → draft → revision.

1. **Question**: what has someone been trying lately, what did it cost,
   and what came of it?
2. **Dominant**: the probes, newest first, each a line in plain words: who,
   when, the session and step forked, the change (the overlay as a
   minified diff), its cost, and what was kept from it (a case, a variant,
   both, nothing), linking on. A row opens the probe.
3. **Above the fold**: a plain line of what a probe is; the probes for the
   window (today by default) and their total cost; a filter by who and by
   session.
4. **Vitals**: the app's.
5. **Verbs**: on the list, none (probing is the CLI's inner loop, the
   recipe shown). On the probe's page, the two next steps as light forms
   with a CLI path beside each (owner, 2026-11-08): *Keep as case* (into
   which eval; the situation and its stubs become the case, the original
   outcome marked as what went wrong) and *Keep as variant* (a name; the
   change becomes the candidate, the natural move).
6. **Not here**: the eval runs (Runs), the cases (the eval's cases).

The probe's page is the cell page reused with the left column fixed to
**original**; no checks and no judge unless the author asked for one.

The module has no "keep as variant" or "keep as case" operation on a probe
today (a probe is a run with an inline overlay; a variant and a case are
made separately); both are in `docs/tasks.md`.

##### Experiments (`/apps/{app}/quality/experiments`): Evaluate, Ship

Written against `docs/2026-11-08-design-eval-v2.md` (agreed 2026-11-08); the first of
the re-walked cards. An experiment is the formal what-if: a candidate (a
change to the configuration on a base revision), the cases gathered by a
condition, the evals that decide, its runs, and a conclusion; candidates
are immutable and numbered, dropped when they do not work out, and the
holdout is graded once for the verdict (the brief's §4, "the
experiment is a loop").

1. **Question**: what changes are we trying, and is any of them ready to
   promote?
2. **Dominant**: the open experiments, newest first, one row each: the
   question in its author's sentence; the base (`r3`) and the current
   candidate (`c3`, N keys changed; how many dropped before it); how many
   cases gathered; the latest run's verdict against the baseline (*better
   on 4 of 5 deciding evals, +0.12 mean*; *not run yet*), with its cost.
   Concluded experiments greyed and hidden by default, as archived sessions
   are.
3. **Above the fold**: one line of totals: open · awaiting a run · ready
   (confirmed: the confirmation cases graded, green on every deciding eval;
   a nudge, never a gate: promotion stays a human verb); and a plain-words
   paragraph, what an experiment is and its steps (probe → formalize →
   gather → run → drop or promote), because this is the page a newcomer
   meets the idea on.
4. **Vitals**: the app row's (live sessions · needs me · spend today).
5. **Verbs**: *New experiment* as a CLI recipe (`arbor quality experiment
   add …`; the usual entrance is *formalize* on a probe). Nothing else;
   promote lives on the experiment's page.
6. **Not here**: runs, cases, candidates' diffs, the grades themselves (one
   level down); monitors and benchmarks (their own pages).

Stamped 2026-11-08.

**Words on these pages.** The brief's *holdout* (`docs/2026-11-08-design-eval-v2.md`
§4: a share of the experiment's cases never replayed while iterating, graded
once for the verdict) is called **confirmation cases** in the console, and
grading them is **Confirm**; the brief's word stays in the API and the CLI.
The owner kept the idea ("great practice", 2026-11-08) and the experiment
holds back a default share.

##### The experiment (`/apps/{app}/quality/experiments/{id}`): Evaluate, Ship

1. **Question**: where is this experiment, is quality going up, and do I
   run, promote, or stop?
2. **Dominant**: two halves of one block. Left, the **scorecard** of the
   latest run: rows the deciding evals, objective-weighted first; columns
   the baseline (the experiment's base) and each live candidate, dropped
   ones hidden; a cell the mean grade and count with its delta against the
   baseline, coloured by the delta; measures as thin rows under their eval;
   cost per column. Set apart under it, the **confirmation band**: the same
   columns on the confirmation cases, *not confirmed yet* until asked, the
   verdict when it is. Right, the **lineage**: per deciding eval a small
   line across runs, the baseline flat, the best candidate of each run as
   the point, run numbers on the axis, so "going up or down over the
   epochs" is read before any number is. Same data, two readings.
3. **Above the fold**: the question as the title, with the base (`r3`); the
   live candidates as a strip (`c3` · 4 keys changed, `c4` · 2 keys
   changed), each opening a drawer with the minified diff; the gather in
   plain words (*when triage runs and the label `refund=disputed` is set;
   last 30 days; 14 cases kept, 3 new matches since*) linking to the cases;
   spend so far; the *confirmed* mark. Below the fold: the run history (one
   line per run: when, which candidates, verdict, cost; a drawer for the
   summary, drill to the grid), the deciding evals with their weights, the
   conclusion block once concluded (which candidate, the revision its
   overlay became, when).
4. **Vitals**: the app row's (live sessions · needs me · spend today).
5. **Verbs**: **Run** (a fresh result; default all live candidates against
   the baseline, a picker to narrow), **Confirm** (grades the confirmation
   cases; an explicit act, so its cost is deliberate), **Promote** on a live
   candidate (concludes; confirm; stages the overlay into the draft as
   today), **Abandon**. Candidate and case manipulation live on their list
   pages, not here. Every verb shows its CLI equivalent (`arbor quality
   …`).
6. **Not here**: dropped candidates and their CRUD (Candidates), the cases
   and the gather's match review (Cases), a run's grid and its cells (the
   run), the evals' definitions and matchers, live-session grades: this
   page is offline evidence only.

Drawers for the peek, children for the drill: drawers on the candidate
strip (the diff) and the run history (the summary), children for
everything with a page of its own. Children: `…/candidates` and
`…/candidates/{cN}` (the full diff against the base; its runs), `…/cases`
(the experiment's cases, with the gather's new matches to keep or skip) and
`…/cases/{case}`, `…/runs/{run}` (the grid; the old run page),
`…/runs/{run}/{case}/{candidate}` (the cell: original left, candidate
right, grades under each).

Later (backlog, "post-run analysis"): the trend across runs read for
whether it has stalled at a local maximum, by the driving agent through
the CLI; the lineage drawing is where that reading would land.

Stamped 2026-11-08.

##### Candidates (`/apps/{app}/quality/experiments/{id}/candidates`): Evaluate

1. **Question**: what have we tried, and what is live?
2. **Dominant**: every candidate, newest first, dropped ones greyed and
   shown (this is the history page): number, keys changed as a minified
   diff, which runs included it, its best delta against the baseline, its
   status.
3. **Above the fold**: the base once (`r3`); live · dropped counts.
4. **Vitals**: the app row's.
5. **Verbs**: **New candidate** (the probe's change form over the settings
   keys, on the experiment's base; the CLI recipe beside it, `arbor quality
   candidate add`), **Drop**, **Restore**. One-choice verbs; the candidate
   is immutable, so there is no edit.
6. **Not here**: scores in detail (the run), the full diff (the candidate's
   page: the full diff against the base, the runs it was in).

Stamped 2026-11-08.

##### Cases (`/apps/{app}/quality/experiments/{id}/cases`): Evaluate, Find

1. **Question**: what examples is this change tested against, and are there
   more out there?
2. **Dominant**: the experiment's cases: when, the session it came from, the
   slice in one line, the grade (or probe) that found it, tuning or
   confirmation.
3. **Above the fold**: the gather in plain words; *N new matches since the
   last gather* with **Gather** and the match review inline (keep or skip
   per hit, a drawer previewing the slice).
4. **Vitals**: the app row's.
5. **Verbs**: **Gather** (re-runs the saved query), **Keep / Skip** on a
   match, **Remove**, **Mark as confirmation**. The CLI recipe beside
   each.
6. **Not here**: the case's full transcript (the case page), grades under
   candidates (the run).

Stamped 2026-11-08.

##### Monitors (`/apps/{app}/quality/monitors`): Watch, Account

A monitor is the binding (`docs/2026-11-08-design-eval-v2.md` §3, §4): *which* live
sessions (the filter), *how many* (the sample and the ceiling), *which*
evals, *when* (the trigger). It is the only thing in the system that
spends judge money on its own, unattended, so its pages are about coverage
and cost as much as findings; the findings belong to the evals' pages.

1. **Question**: what are we watching on live sessions, what is it costing,
   and is anything not covered?
2. **Dominant**: the monitors, one row each: name; the policy as one plain
   sentence (*grades Triage handoff and Customer sentiment on sessions
   through `web` labelled `tier=enterprise`, 1 in 10 up to 50 an hour, 24h
   after the match or at close*); on or off; this week's numbers: graded ·
   matched (so the coverage is visible: *312 of ~3,100*) · **clipped by the
   ceiling** (the days it hit the cap) · due now · spend. Off monitors
   greyed, shown.
3. **Above the fold**: the week's totals: spend on monitors, grades taken,
   due now; and the line the matrix depends on, *N evals are run by no
   monitor*, each named (that is where the matrix's "not run" tier comes
   from). Then the plain paragraph: what a monitor is, why it samples, what
   "due" means, that every grade costs a judge call.
4. **Vitals**: the app row's (live sessions · needs me · spend today).
5. **Verbs**: **On / Off** per row (`monitor resume|pause`). **New monitor** as a CLI recipe (`arbor
   quality monitor set …`): four choices (filter, sample, evals, trigger)
   is past the one-choice rule.
6. **Not here**: the grades and trends (the eval's page), the sessions
   (Sessions), the due list in detail (the monitor's page).

Stamped 2026-11-08.

Built 2026-11-09 at `/apps/:app/quality/monitors` on the mock source.
Departures: the row's verb reads *Turn off* / *Turn on*; the newest grade
stands in a column (the brief's "last fired": a monitor fires nothing, it
grades); at 390 the per-row verb goes to the monitor's page.

##### The monitor (`/apps/{app}/quality/monitors/{id}`): Watch, Account

1. **Question**: is this monitor covering what it should, within what it
   may spend, and what is waiting?
2. **Dominant**: the policy in action, by day over 7 or 30 days: matched
   sessions, graded (the sample), **clipped** (matched but not graded
   because the ceiling was hit), due (waiting on the trigger), stacked per
   day, with spend as a line. This is where you see that a trend on the
   eval's page is standing on 1 in 10, or that Tuesdays are always clipped.
   A ceiling silently biases the data (the busy hours are the ones cut), so
   clipped is the first number after graded, never a footnote.
3. **Above the fold**: the policy sentence broken into its four parts in
   plain words (which sessions · how many · which evals · when), each with
   a *why this matters* line; per eval it runs, the mean grade this week
   with its count, linking to the eval's page for the trend. Below the
   fold: the **due list** (session, which eval, due when, the trigger
   reason: *quiet since 14:02*), and recent grades (when, session, eval,
   grade, cost), each opening the session at the slice.
4. **Vitals**: the app row's.
5. **Verbs**: **On / Off**. Everything else (the sample, the ceiling, the
   trigger, the evals) is a CLI recipe shown inline with the current values
   filled in (`arbor quality monitor set <id> --ceiling 100`): each is one
   field, but together they are the edit form we said we would not build
   (the settings-modal lesson, `feedback-console-ux`), and the recipe with
   the values filled in gives a non-CLI user a copy-paste path.
6. **Not here**: the eval's definition or matcher (the eval), grades
   aggregated across monitors (the eval), experiments and benchmarks.

Stamped 2026-11-08.

Built 2026-11-09 at `/apps/:app/quality/monitors/{id}` on the mock
source. Departures: the spend by day is its own small chart under the stacked
days, not a line on a second axis (one axis per chart), with each day's
matched count under its bar since matched dwarfs the sample; 7 or 30 days is
a view switch on the page; the due list is the view's (soonest first).

##### Quality (`/apps/{app}/quality`): Watch, Account, Evaluate

The section's landing is a **hub**, as Home is for the environment
(§3.1): Quality has five components (Evals, Monitors, Experiments,
Benchmarks, Probes) and the landing is the gateway to all of them, not the
old Evals page rebuilt in place. The matrix (evals × live revisions)
moves one level down to the Evals list, where it is that page's default
view.

1. **Question**: is the app's quality healthy right now, what in any
   quality component needs me, and what is quality costing?
2. **Dominant**: the **attention list**, one list across all five
   components with the tally rule applied (nothing reordered by severity;
   trouble is marked): an eval below its threshold on a live revision
   (from monitors, readable counts only); a monitor clipped today, or its
   due pile growing, or off while evals depend on it; an experiment whose
   run finished and awaits reading, or is confirmed and ready to promote,
   or whose run failed; a benchmark red on the newest
   revision; a long probe that finished. Each line names its component,
   says what in one sentence, and links into it. The empty state is a
   sentence, not a blank.
3. **Above the fold**: the five **component entries** as the section's
   navigation, in the order Evals · Monitors · Experiments · Benchmarks ·
   Probes, each with live numbers and its own trouble tally: Evals (count;
   failing on live revisions), Monitors (on; graded this week; clipped),
   Experiments (open; awaiting a run; ready), Benchmarks (the newest
   revision's profile: green · yellow · red · not run), Probes (recent). Beside them the
   **quality spend** this week split by component (monitors, experiment
   runs, confirmations, benchmark runs, probes), the total and its delta
   against last week. Then the plain paragraph: the five things in one
   sentence each, and that monitors and their evals are the live-traffic
   ones. Monitors are first among equals by placement, not by hiding: the
   attention list gives a live-traffic failure and a finished run one line
   each ("don't sleep on experiments", owner).
4. **Vitals**: the app row's (live sessions · needs me · spend today).
5. **Verbs**: none. In the new state (no evals yet) the page is the
   explanation plus the CLI recipe for the first eval, as Home does for
   the first app.
6. **Not here**: the matrix (Evals), any component's detail,
   configuration, measures and trends.

Module ask (for the handoff): the attention list wants one **quality
events** view (one call) rather than five component queries.

Stamped 2026-11-08.

Built 2026-11-09 at `/apps/:app/quality` on the mock source; the API
source awaits `view/quality`. Departures: the figures are a CardGrid of the
mean grade this week against last, the grades taken, and the quality spend
split by component (the split goes at 390); the five entries carry their
one-line explanation; Experiments, Benchmarks and Probes link to pages not
built yet (the next pass).

##### Evals (`/apps/{app}/quality/evals`): Evaluate, Watch

The matrix, re-walked from the Evals page stamped earlier in this section
against the old model; the layout survives, the cell's meaning changes,
and the hub parts moved up to Quality.

1. **Question**: on the revisions serving right now, which evals are
   failing, and what evals are there?
2. **Dominant**: the **matrix**, transposed as agreed: columns the live
   revisions (the set targeted by active ingresses, each headed with its
   ingress names), rows the evals in three tiers, *failing · not run ·
   passing*, stable order within a tier. A cell is the monitors' **mean
   grade and count** for this eval on this revision over the window
   (default 7 days), coloured against the eval's threshold; a cell with
   too few grades to read is grey with its count (*n=3*), never coloured
   (a mean of two grades coloured red is a false alarm with a colour; the
   readable count is the eval's, default 10). Rows page vertically when
   evals are many; the columns never scroll.
3. **Above the fold**: the window switch (24h · 7d · 30d); the *not run*
   count linking to Monitors (that tier means no monitor runs the eval,
   not that it passed); a marker on a row when an experiment is open on
   that eval. Then the plain paragraph: what an eval is, what a grade is,
   where the numbers come from (sampled real sessions through monitors).
4. **Vitals**: the app row's.
5. **Verbs**: none; the window switch is a view. **New eval** as a CLI
   recipe (`arbor quality eval add …`).
6. **Not here**: offline results (the experiments' runs: the earlier card's
   "latest bench beside it" goes, the matrix is live truth only, and
   mixing sampled-real with replayed-synthetic in one grid invites the
   wrong read), measures (the eval's page), the grades themselves, any
   configuration.

Stamped 2026-11-08.

Built 2026-11-09 at `/apps/:app/quality/evals` (`?window=24h|7d|30d`,
7 d by default; a cell's drawer at `?peek=cell:<eval>:<revision>`, its grades
newest first, each into the session's Ledger at the slice) on the mock
source. Departures: a cell is coloured against the eval's line in three
steps (passing; *close*, within 0.05 over it; under it, with the hazard's
mark) rather than a continuous scale, since the card colours by the
threshold; rows carry what a grade costs and the week's spend; the
experiment marker is a flask on the row; rows do not page (six evals).

##### The eval (`/apps/{app}/quality/evals/{id}`): Watch, Answer, Find

Re-walked against the brief; the old card's Run verb and the cases under
the eval are gone (an eval runs nothing; cases belong to experiments and benchmarks).

1. **Question**: what does this eval test, and how are real sessions doing
   on it, over time and by revision?
2. **Dominant**: the **trend**: mean grade over the window, one line per
   live revision, the count shown as a band (thin where few grades);
   vertical ticks where the eval's version changed, labelled `v2 → v3`,
   because a step in the line at a tick is the ruler moving, not the app.
   Under it the **measures** as small multiples (sentiment, accomplished,
   …), same axes, same ticks. Live grades only; offline grades live on
   their experiments.
3. **Above the fold**: the eval **in plain words**, generated from its
   parts and written for a layman: *When the triage actor runs, the slice
   from its turn to the parent's next step is judged. Checks: the handoff
   names an order. Judge: the "handoff quality" rubric, reading the whole
   conversation before the slice, answering a quality score and a
   sentiment. Grade: the checks must pass; then the judge's quality score.
   Passing is 0.8 or more; a number needs 10 grades to be read.* Beside it
   the current numbers (the matrix row: mean and count per live revision
   this week), judge spend this week, and **who uses it**: the monitors
   that run it (on or off, sample, trigger in a phrase) and the open
   experiments that decide by it, each a link. Below the fold: recent
   grades (when, session, revision, grade, measures, cost; each opens the
   session at the slice), the version history with each change as a diff,
   and the author's note (what it tests and why).
4. **Vitals**: the app row's.
5. **Verbs**: **Find matches**, a view, not a mutation: pick a window (and
   a revision or a label if wanted) and see the sessions the matcher fires
   on, each with a preview drawer; from a hit, **Keep into a benchmark** (pick
   one: one choice) with the CLI recipe beside it. Editing
   the eval (condition, scope, judge, rule, threshold) is a CLI recipe with
   the current values filled in (`arbor quality eval set …`), which makes a
   new version. No Run.
6. **Not here**: the monitor's policy (its page), experiments' offline
   results (theirs), the cases (benchmarks), the matrix (Evals).

Why it is drawn this way (owner: "perfect, including your three
arguments"):

- **Version ticks on the trend** are the one new drawing. Grades record
  the eval version, so the console can mark the change; without it an
  edit to the rubric reads as a regression in the app, and someone chases
  it for a day.
- **Find matches lives here even though the gather lives on experiments.**
  "Where else did this happen" is a question about the condition,
  independent of any change: the Find job, and what seeds benchmarks.
  The experiment's gather is the same route saved with bounds; this is the
  same route, unsaved.
- **The plain-words paragraph is generated, not authored.** The author
  writes the note (why); the console renders the what from the matcher,
  the judgements and the rule, so it can never drift from what actually
  runs. The section's "twice the explanation" rule is met by having both.

Stamped 2026-11-08.

Built 2026-11-09 at `/apps/:app/quality/evals/{eval}` on the mock
source; the API source awaits `view/quality/evals/{eval}`. Departures: **Find
matches** is a CLI recipe, not the drawer, until its route (`POST
…/evals/{eval}/matches`) lands, and *Keep into a benchmark* with it; the trend
is fixed at 14 days by day (no window switch); the version history lists each
change in a line, not as a diff; the definition is shown read-only
(`JsonInput`) under the generated words, and the benchmarks whose cases it
fires on join *who uses it*.

##### Benchmarks (`/apps/{app}/quality/benchmarks`): Ship, Evaluate

A benchmark (`docs/2026-11-08-design-eval-v2.md` §3) is a fixed set of cases about
one thing (the support agent on domain issues; on hosting; on billing),
scored on every revision. Its **score is one scalar**, the mean of all
grades over its run (every case, every eval that fired), read against the
benchmark's own two **bands** (good ≥, acceptable ≥; defaults 0.85 and
0.70), so a cell is green, yellow or red. The bands belong to the
benchmark, not the eval: the eval's threshold says what a good grade is,
the bands say what an acceptable and a good score are for this domain,
because "yellow is fine here" is a judgement about the domain's
difficulty (owner, 2026-11-08: "it should basically compose to one scalar
value, and we should have what the thresholds actually mean for that
value").

The page is a **matrix**, the same instrument as Evals with the axes the
other way round, by one rule: the many axis is vertical. Evals × live
revisions has many evals and few live revisions; benchmarks × revisions
has a handful of benchmarks and a growing history. Reading down a column
is the trend; across a row, a revision's profile.

```
            domains   hosting   billing   handoff
   r6  ▸     ■ .91     ■ .74     ■ .88     ■ .62      newest; ▸ serving
   r5        ■ .90     ■ .71     ■ .85     ■ .58
   r4        ■ .86     ■ .69     ■ .85     ■ .55
   r3        ■ .86     ■ .66     □ not run ■ .51
```

1. **Question**: across everything we score revisions on, where is each
   revision strong and weak, and is it getting better?
2. **Dominant**: the **heat map**: columns the benchmarks, rows the
   revisions newest first (the serving one marked), a cell the benchmark's
   score for that revision coloured against its bands, the number inside;
   *not run* an empty cell. Rows page down into history; the columns never
   scroll. "It's yellow and acceptable, but is it turning green" is read
   down the column before any number is.
3. **Above the fold**: the newest revision's one-line profile (*r6: 3
   green · 1 yellow · 0 red · 0 not run*) and whether it is serving; then
   the plain paragraph: what a benchmark is, that yellow can be the
   accepted state of a hard benchmark, that a drop is a regression, that
   nothing blocks (the operator points the ingress).
4. **Vitals**: the app row's (live sessions · needs me · spend today).
5. **Verbs**: **Run** on a *not run* cell (one choice: that revision on
   that benchmark). A run may score several revisions at once (a backfill
   when a benchmark is new, a re-measure after an eval's version changed,
   two release candidates side by side), each its own row: the CLI recipe
   (`arbor quality benchmark run <name> r3 r4 r5`). **New
   benchmark** as a CLI recipe (`arbor quality benchmark set`); the usual
   entrance for cases is *Keep into a benchmark* from an eval's matches or
   an experiment's cases.
6. **Not here**: what a benchmark is made of (its page), per-eval detail
   (its page), the grid (the run).

Stamped 2026-11-08.

##### The benchmark (`/apps/{app}/quality/benchmarks/{id}`): Answer, Ship

1. **Question**: what does this benchmark measure and why, and how has
   each revision scored on it?
2. **Dominant**: the **history by revision**, this benchmark's column
   opened up: rows the revisions newest first; the benchmark's score first
   (the matrix cell), then one column per eval that fires on its cases,
   the mean and count coloured by that eval's threshold, so a yellow score
   decomposes into *which* evals hold it there; cost per row.
3. **Above the fold**: **what it measures and why**: the author's note
   first (*the support agent on domain issues: transfers, DNS changes,
   expiry*), then the generated line (*48 cases, 40 tuning · 8
   confirmation, from Triage handoff and Customer sentiment matches, 6 kept
   from the "faster domain transfers" experiment; runs on every new
   revision*) and the bands (*green ≥ 0.85, yellow ≥ 0.70*). Below the
   fold, the **subcomponents**: the cases (when, session, the slice in a
   line, found by, tuning or confirmation, *regression check* when
   marked), the evals involved with their thresholds, the run list.
   Children: the run (the grid), the case.
4. **Vitals**: the app row's.
5. **Verbs**: **Run** (pick the revisions: one or more, default the newest
   not yet scored; each a row); **Remove** a case; **Mark as confirmation**;
   **Mark as regression check**; **Runs on every new revision** on/off.
   The bands and the note via a CLI recipe with current values (`arbor
   quality benchmark set …`).
6. **Not here**: a case's transcript (the case), the grid (the run),
   adding cases (from an eval's matches or an experiment's cases).

Stamped 2026-11-08.

##### The children, re-nouned: the run, the cell, the case, the probes

One pass over the four child pages agreed against the old model (above,
superseded). The layouts stand; what follows is the delta. Stamped
2026-11-08.

**The run** (`…/experiments/{id}/runs/{run}` and
`…/benchmarks/{id}/runs/{run}`; one component, two parents).

- Question: *what happened in this run, cell by cell, and which arm
  scored better?*
- The grid: rows the owner's cases (confirmation cases a separate band on
  a Confirm run); columns the arms, the **baseline first and marked** (the
  experiment's base, or the benchmark's serving revision), then the
  candidates or the new revision. A cell is the replay's **grades**: one
  chip per eval that fired (the scalar, coloured by the eval's threshold),
  and a *didn't fire* mark where an eval matched the original but not the
  replay, counted in the footer ("fired on 9 of 12").
- The footer: an experiment's run, the objective's ranking with cost per
  arm; a benchmark's run, the benchmark's score per arm against its bands.
- The head: the owner, the arms, who started it, progress while running,
  and the **eval versions** it was graded by, flagged when they differ
  from the previous run.
- Verbs: *Cancel*. Not Promote (the experiment's).
- **Gone**: the app-wide Runs page and the per-eval Runs page. Runs are
  listed on their owners (the experiment's run history, the benchmark's
  history by revision); an eval has no runs.

**The cell** (`…/runs/{run}/{case}/{arm}`).

- Two columns as before; the left toggles **baseline** (default) and
  **original**; "variant" is the arm.
- Under the evidence, **the grades** in place of "the judgements": per
  eval that fired, its checks pass or fail with expected and seen, the
  judge's scores (the grade marked, the measures beside it) with its
  reasoning in full, the eval version. An eval that matched the original
  but not this replay says so in a line.
- Verbs: none; "the judge was wrong" stays a noted future override.

**The case** (`…/experiments/{id}/cases/{case}` and
`…/benchmarks/{id}/cases/{case}`).

- Question: *what happened here, how is it replayed, and how has it
  scored?*
- Dominant: the situation, the prefix up to the fork point with the
  **window** marked as the part that gets judged, the original outcome
  past it; then the replay record (tool answers from the record; the until
  the window's extent). **No checks of its own**: the expectation is the
  evals', and the page shows, generated in plain words, *which evals match
  this case* ("Triage handoff fires here; Customer sentiment fires at
  close"). Specifics that matter generally become an eval's check; one
  that mattered for one example was a pointer, which the model removed.
  The original outcome is kept for the eye, not the machine.
- Above the fold: the sentence gains its **role** (tuning · confirmation ·
  regression check) and its **provenance** (found by grade X of eval E;
  kept from probe P; copied from the "faster transfers" experiment); then
  the history, a row per replay (run, arm, grades).
- Verbs, all one-choice: *Mark as confirmation*, *Mark as regression
  check*, *Remove*, *Copy into a benchmark* (pick one). The content stays
  immutable.

**Probes** (`…/quality/probes`, `…/probes/{id}`).

- The list is unchanged except "what was kept" reads *a case · an
  experiment · nothing*.
- The probe's page is the cell with the left column fixed to **original**,
  and one real change: **a probe is graded**: every eval whose matcher
  fires on the replay grades it, no "unless the author asked". That is the
  model (an eval grades wherever it matches) and it is what makes a
  probe's result readable at all; the author controls cost by which evals
  exist and how narrow their conditions are, not per probe. The cost shows
  on the probe like any grade.
- Verbs: *Keep as case* (into a benchmark: pick one), and **Formalize** (a
  new experiment: the change becomes `c1` on the session's revision as the
  base, the point its first case, the evals that fired its deciding evals
  by default). *Keep as variant* is gone.

**Peek and drill.** Drawers for the run, the cell and the case in addition
to their pages (owner, 2026-11-08), under the convention in §2: a drawer is
the page's above-the-fold and nothing below it, read-only, *Open page* at
the top, deep-linked. The run's drawer leads with the footer (the ranking
or the score per arm) and then the grid's first rows; the cell's loads only
the window around the first divergence (the transcripts are the one heavy
thing in the section; *Expand* opens the page); the case's shows the
sentence with role and provenance, the window in the prefix's last steps,
the original outcome and the evals that match it, no history. The probe's
page stays a page only: it is a cell with the left column fixed, arrived
at deliberately.

Built 2026-11-09 on the mock source: Experiments (`/apps/{app}/quality/experiments`), the experiment (`…/experiments/{id}`; Run a drawer form at `?peek=form:run`, Confirm, Promote and Abandon asked inline; a candidate's diff at `?peek=candidate:cN`), its Candidates (Drop, Restore) and Cases (Gather, Keep, Skip; Mark as confirmation and Remove in the case's drawer), Benchmarks (the heat map; Run on a not-run cell) and the benchmark (Run picks revisions at `?peek=form:run`; Runs on every new revision as a switch), Probes (Keep as case at `?peek=form:keep.<probe>`, Formalize asked inline, on the rows: the probe's page is not built). The run, the cell and the case are drawers on their owners (`?peek=run:<id>`, `?peek=cell:<run>:<case>:<arm>`, `?peek=case:<id>`); their pages are not built, so *Open page* lands on a not-built line. A run's scorecard cell is its mean and count, coloured by its delta; a benchmark's eval column reads its run's mean against the eval's line whatever the count (the run is the whole set). Every verb logs its route; the API source awaits the evals module's views.

#### 3.7.6 Spend (`/apps/{app}/spend`): Account the app

Rail: *Spend*. The environment's Spend (§3.3) is the bill-reading page:
by app, by provider and model, the projection, the future *stop spend*.
This is the **tuning page**: where in this app the money goes, and what
would change it. The two divide by granularity (owner, 2026-11-08: "as
long as we have the right granularity for both"): the environment page
never shows actors, revisions, sessions or quality; this page never shows
other apps, providers as such, or the price sheet.

1. **Question**: where does this app's money go, which actor, which model,
   which revision, and what does a session cost us?
2. **Dominant**: the same instrument as the environment's Spend (spend over
   time; the five windows 1 d · 72 h · 7 d · 14 d · 1 m; the prior span
   ghosted behind), scoped to the app, with a **cut switch**: *by actor*
   (default) · *by model* · *by revision* · *by ingress* · *by partition* ·
   *by quality component*. One chart, six cuts: the reader learned one
   drawing on the environment page and keeps it here. Actor first because
   it is the tuning lever (which agent's prompt, which agent's model); a
   cost regression shows as a line jumping at a revision boundary in any
   cut, and the benchmark's cost column already answers "did rN get
   dearer".
3. **Above the fold**: the totals strip (the five windows with their
   deltas, the burn rate, the month projected) scoped to the app; the
   **unit economics** beside it, cost per session (median · p95) and cost
   per turn over the window with their deltas, the number you tune toward
   (totals rise with traffic; cost per session says whether the app got
   more or less efficient, and p95 catches the runaway sessions the median
   hides); the **quality line**, what monitors, experiment runs,
   confirmations, benchmark runs and probes cost this week as a share of
   the total, so replays cannot hide in the app's bill (they are real
   money and stay in the total, marked, rather than carved out into a page
   nobody opens); the **cap tally**, how often the app's caps fired in the
   window (a fired cap is spend you did not make and a session that ended
   badly). Then the chart.
4. **Vitals**: the app row's (live sessions · needs me · spend today).
5. **Verbs**: none that mutate. The caps link to the app's Settings; *stop
   spend* is the environment's, not the app's.
6. **Not here**: the price sheet (the provider's), the providers
   (environment Settings), the caps' values (app Settings), a session's own
   cost breakdown (its page), other apps (environment Spend).

Below the fold: the tables for each cut over the window (spend, its change,
and the causes beside it, tokens in and out and calls, which the
environment page refused and sent here); then the **costly sessions**: the
top ten by cost in the window, each with its revision, actor count, steps
and a small cost-per-step line, so one expensive turn is told from a long
grind, linking to the session.

Reads: one view: spend by each cut over each window and its prior span,
the per-session distribution, the quality split, the cap counts, the top
sessions.

768: the strip wraps, the chart keeps its width. 390: the strip is the
chosen window, the unit economics and the quality line; the chart becomes
the by-actor table.

Stamped 2026-11-08.

Built 2026-11-09 at `/apps/:app/spend` (`?window=` as the
environment's, `?cut=actor|model|revision|ingress|partition|quality`), on
the mock source; the API source awaits the view; the head's figure is the
Tank, the window's spend as water, with no budget line since the view carries
no cap for the window. Departures: the caps link
to the revision's tree (`…/revisions/rN?key=app.budget.session_micros`) and
each limit's *Change…* to the draft at its key, not to the app's Settings,
since `app.budget`, `app.steps` and the caps are revisioned
(`2026-11-09-proposal-console-model.md` §3.9); the limits are a block in words below the
tables (session cap · conserve · wrap up · on exhausted · steps cap, then
each cap line with how often it fired), so the chart stays above the fold;
the cut switch holds six options where the kit's Segmented asks for five
at most; the cut's table is the chosen cut's, not all six, with the tools
(calls, spend) and the model and tool money beside it (§7 item 14); the
per-token figure is per 1M tokens, the money over the tokens, not the price
sheet's. Five lines are named at their ends (the method says four), since
the lanes are muted and an app's five actors fold to no fewer.

#### 3.7.7 Settings (`/apps/{app}/settings`): what this environment supplies the app

Rail: *Settings*. Not the configuration a revision carries (that is
Revisions, §3.7.4, the draft its working copy): this page is the
**environment's values for this app**, the keys whose home is the
environment (`SchemaField.Home`, `x-arbor-home: environment`), which a
deploy may not set and a publish does not mint a revision for. The
catalog keeps them as the per-app document of kind `environment`
(`catalog_settings`, keyed by app and kind; `PUT
/v1/admin/apps/{app}/settings/environment`; the node's `--settings` at boot
writes one per app). The document's kind shares its name with the instance
we call the environment; the page says "what this environment supplies
this app" and never names the document by its kind (owner, 2026-11-08:
"these would be things that don't change by revision"). What is
instance-wide, the providers and their keys, the price sheet, tunables,
access, stays under the environment's Settings (§3.6).

1. **Question**: what does this deployment supply to this app and permit
   it, models, credentials, endpoints, capabilities, schedules, independent
   of any revision?
2. **Dominant**: the document as a tree in five groups. *Models*:
   `model.<role>` and `actor.<name>.model`, role → provider and model, the
   actors' overrides. *Endpoints*: `http.<endpoint>.*`, the url, the
   credential as `${NAME}` or `[redacted]`, the headers. *Capabilities*:
   each `uses` the release declares, marked **granted** or **refused** by
   `capability.*`; a declared-but-refused one is a hazard, since sessions
   cannot open; this is the one place "which modules this app may use"
   lives, as declared by the release ∩ granted by the environment.
   *Schedules*: `schedule.*`, the spec, the next tick, the last firing,
   paused. *Policy*: the mock policy (`app.tools`), placement (read-only,
   the Go main's). Columns: *value · set by* (boot `--settings`, an
   operator's put, a schedule's pause) *· since*.
3. **Above the fold**: the plain paragraph (these values do not make a
   revision and are the deployment's, not the app's); the **drift line**,
   whether the effective environment values differ from what `latest`
   pinned (*2 keys changed since r6 was published; the next publish pins
   them*), because a model changed here and not yet pinned is the kind of
   thing that surprises people; the refused-capabilities tally beside it.
   Then the tree.
4. **Vitals**: the app's.
5. **Verbs**: **Pause / Resume** a schedule (one-choice). Everything else
   is the recipe with the current values filled in (`arbor settings replace
   --kind environment …`); credentials are never displayed and the recipe
   shows the reference form. The recipe is visibly different from the
   Revisions tree's `arbor settings set`, which is the point: one makes a
   revision, the other does not.
6. **Not here**: anything revisioned (the Revisions tree, which still shows
   these keys with their home marked and a link here, so a search finds
   them); the providers' own definitions and keys (environment Settings →
   Providers); ingresses (Deployments); partitions as data (Sessions).

If the page stays thin in practice it folds into Overview as a section
without a model change; it is drawn as a page because the refused
capabilities and the drift line are operator-facing hazards that want a
tally in the rail.

Module ask (for the handoff): a put of the environment document does not
mint a revision; the console needs the diff between the effective
environment values and what `latest` pinned (the drift line), and the
declared-vs-granted reading of `uses` against `capability.*`.

Stamped 2026-11-08.

Built 2026-11-09 at `/apps/:app/settings` (the view's groups; *Change…* at
`?peek=change:<key>`). Since 2026-11-10 (the Connections pass) two sections follow the
groups: **Connections**, the signed-in person's (a ruled list: name · provider · connected,
expired or not · the scopes as tags · obtained and expires; Connect, a fresh authorize link
opened in a new tab, and Revoke, asked first, on the row; read again when the window
regains focus, since the callback sends the browser back; never a token), and **Secrets**,
the app's and every scope under it (a record below the app names its scope; Put, Rotate and
Delete as on the environment's). Since 2026-11-10 the head's plain line is the kit's intro, the state
a steady dot, and *Change…* offers a prompt for a coding agent first, the environment document's put
disclosed under it, then the document and the put as before.

### 3.8 A session's pages

The deepest level, and the one with the most existing design to pull from:
the kit's three parked layouts (Split, Column, Tabs) and the fixture
(`support-main` on `r2`: five actors, 36 steps, one held call, one failure,
$0.0023 of a $0.10 cap) are the first data point, not the design. The
model's components first, so the pages fall out of them (owner,
2026-11-08: "let's identify the major model components of session; that
way we break it down effectively").

A session is its app's: every page of it is under the app, `/ui/apps/{app}/sessions/{id}/…`,
as its routes on the node are `/v1/apps/{app}/sessions/{id}/…` (2026-11-11,
docs/console-handoff.md "A session's routes are under its app"). Every link to a session carries
the app of the row it was built from; a session's old address, `/ui/sessions/{id}/…`, is the
not-found page, with no redirect.

#### 3.8.1 The components

From `docs/model.md` §2 and the route table; each with the job it serves
and the one page that is its home.

**The forest** (§2.1)

| Component | What it is | Job | Home |
|---|---|---|---|
| Session | the tree of actors sharing a ledger space; pinned to app · release · revision · partition (and its mode) · placement (`<placement>.<uuid>`); opened through an ingress at an exposed root | Watch | Overview |
| Actors | roots and their children; each an inbox, a ledger, a behavior, an outbox, state; an agent is the LLM case | Watch | Topology; the actor's page |
| Exposed roots | the roots the outside reaches by name; where participants post | Converse | Chat |

**An actor's parts** (§2.2–2.6, 2.9)

| Component | What it is | Job | Home |
|---|---|---|---|
| Inbox | messages waiting, by kind and seq; the wake policy decides when a turn starts; refuse and accept at the door | Diagnose | the actor's page |
| Turn, epoch | one claim, one trace; many steps | Diagnose | Ledger (lanes); Diagnostics (the trace) |
| Step | the unit of commit: consumed · the recorded call's result · sent · new state (and the labels set) | Diagnose | Ledger (the node; a drawer with the four slots) |
| Recorded call | a tool or model call recorded in a step; **held** when it waits on a human (an approval) or the outside (a client tool) | Answer | Overview (needs me, the answer); Ledger (the mark) |
| Outbox | what the actor said to participants; the actor's voice | Converse | Chat |
| State | the behavior's own, committed per step | Diagnose | the actor's page (current); Ledger (per step) |
| Bindings | who it can send to: children, `@root:<def>` peers, subscriptions | Diagnose | Topology (the edges); the actor's page |
| Park | an actor stopped by policy: cap exhausted, retries out, `on_exhausted`; unpark resumes | Answer | Overview (needs me); the actor's page |
| Failure | a turn that failed; retries | Diagnose | Overview (needs me); Ledger (the mark) |

**Money and limits** (§2.7–2.8)

| Component | What it is | Job | Home |
|---|---|---|---|
| The meter | spend per step, per actor, inclusive up the tree | Account | Overview (first); the row's vitals; Topology (per node) |
| Caps | the session's budget; `PUT caps` raises it | Account, Answer | Overview (the verb) |
| Labels | the declared schema, set by steps; the matcher's extensible condition | Find | Overview (above the fold); Sessions' filters |
| Deadlines, structural limits | tree depth, message size, time | Diagnose | Ledger (the refusal mark) |

**People** (§2.10)

| Component | What it is | Job | Home |
|---|---|---|---|
| Participants | who is in: identity, audience, seat; join, leave, identify; the speaker rule | Converse | Overview (who is participating); Chat (the speakers) |
| The operator acting | posting to a root, answering a call, terminating | Answer, Converse | Overview, Chat |

**Lifecycle** (§2.12–2.13)

| Component | What it is | Job | Home |
|---|---|---|---|
| Open → closed → archived → purged; terminate | the ends; archive moves the rows to one file, the session row stays as the index | Administer | Overview (Terminate, Archive) |
| Fork | a new session from a prefix; the mechanism under replays and probes | Evaluate | Ledger (Fork, Try a change here) |

**Observability**

| Component | What it is | Job | Home |
|---|---|---|---|
| Traces | a turn is a trace; `session.id` joins them | Diagnose | Diagnostics |
| Logs | slog lines with the facets | Diagnose | Diagnostics |
| Exchanges | recorded outbound HTTP, model exchanges | Diagnose | Diagnostics (the list); Ledger (from the step) |

**What modules add**

| Component | Module | Home |
|---|---|---|
| Working memory, notes | memory | the actor's page; Overview (a line) |
| Documents, blobs | artifacts; the kernel's uploads | Overview (a line); Chat (attachments) |
| Outbound deliveries | outbound | Diagnostics |
| Grades | evals (`docs/2026-11-08-design-eval-v2.md`) | Overview (*graded by N evals*); Ledger (the window marked) |

Every component has one home. Held is not a page: a session holds zero to
two calls, so a page for them is empty almost always; they are Overview's
needs-me block, and the queue across sessions is the Sessions list's
*waiting* filter.

#### 3.8.2 The row

Rail: **Overview · Topology · Activity · Chat · Ledger · Quality · Diagnostics**
(since 2026-11-11). Overview is
Watch, the question "what is going on in this session" (owner,
2026-11-08: "not the topology, unless that is significant, but cost, held
calls, errors, number of steps, who's participating"); Topology is the
shape with telemetry on it, a child because knowing the shape alone tells
you nothing, and paired with what each node is doing it earns its page;
Activity is Diagnose for people, the session told as sentences the node
writes (§3.8.4a); Chat is Converse, one conversation per exposed
root; Ledger is Diagnose literally, every step in commit order with what it
recorded, and where the Quality verbs live because it is where the detail
is; Quality is what the evals said about this session and what has
been tried from it; Diagnostics is traces, logs and exchanges. The actor's
page is a child of Topology, not a rail entry.

The level's vitals: **spent of cap · steps · needs me**: the money, the
work, and what is waiting on a human (held calls, failed actors, parks).

**The session's head is on every page of the row** (owner, 2026-11-09):
the eyebrow — `Session` on the Overview, `Session · Topology` on a child
page, which therefore has no title row of its own — the name with its
copyable id and state, the one fact line (app · revision · release ·
ingress · partition · placement · open since), the label tags, the page's
cyanotype plate at the right (§2 rule 5), and an **action bar of the page's own verbs**: the lifecycle
verbs (Terminate; Archive once closed) are the Overview's, and a child page
with no verbs has no bar. What a child page adds (Topology's tally line)
follows the head as a quiet line.

#### 3.8.3 Overview (`/apps/{app}/sessions/{id}`): Watch the session

1. **Question**: what is going on in this session?
2. **Dominant**: the **status block**, read in one look: **spent of cap**
   first, with the burn so far as a small line; steps and the current
   turn; elapsed and last activity; **needs me**: each held call with
   approve and deny inline and *answer* (a client tool's form, in a
   drawer), each failed actor with its reason, each park with *unpark* and
   *raise cap*; errors in the window; **who is participating** (*Ana,
   customer, joined 16:04*; the operator when acting); the pinned
   revision and the ingress, the partition, the placement; *graded by N
   evals* when monitors touched it.
3. **Above the fold**: the head sentence (*support-main · support r2
   through `latest` · placed store-east · open 1m 25s*); the **labels**
   and the essential metrics (cost, steps, errors, waiting) as the first
   line under it (owner: "above the fold is cost and labels and other
   essential metrics"); the status block; then the **mini topology**: the
   tree in miniature with telemetry on each node (state tone, spend, last
   step), as the way into Topology, never the picture itself (owner: "a
   mini view of topology is totally fine; I just don't want it to
   dominate"). Below the fold: recent activity, the ledger's tail across
   actors, read-only, each to its step; memory and documents as lines.
4. **Vitals**: the row's.
5. **Verbs**: approve, deny, answer, unpark, raise cap, each on the thing
   it resolves (one-choice); **Terminate** (confirmed, the blast radius
   stated: N actors, the held call dropped); **Archive** when closed. Fork
   is not here: the reason to fork is on a step (Ledger).
6. **Not here**: the edges and what each actor is doing (Topology), the
   steps (Ledger), the conversations (Chat), traces and logs
   (Diagnostics), an actor's inbox and state (its page).

Stamped 2026-11-08.
Built 2026-11-08 at `/apps/:app/sessions/:id` on the mock source; the API source awaits `view/overview`. Since 2026-11-10 a connection's hold (a held call that waits on a person to connect a provider) reads "waiting for a person to connect ‹name›" in needs me with **Connect ‹name›** (its link in a new tab, noopener; a link past its ten minutes renewed through the authorize first), **Decline** (fails the call through the answer route, logged as Deny is) and *Details…* (the held call's drawer, whose foot has the same verbs); no link on the hold, no Connect. The mock's connection hold is on the session whose id names `connect` (`/apps/support/sessions/sess-connect`); the actor's page and the Chat's held line carry the same verbs.

#### 3.8.4 Topology (`/apps/{app}/sessions/{id}/topology`): the shape, with telemetry

1. **Question**: how is this session wired, and what is each actor doing?
2. **Dominant**: the **tree with its edges**: roots and children, the
   `@root:<def>` peer edges and the subscriptions drawn; each actor its
   state, its current turn or what it is waiting on, own and inclusive
   spend (the Ring beside it), calls, last step and when. Trouble is a
   coloured node, never a row sorted to the top.
3. **Above the fold**: the whole tree; a legend line for the edge kinds.
4. **Vitals**: the row's.
5. **Verbs**: none; an actor's verbs are on its page.
6. **Not here**: the steps (Ledger), the status summary (Overview).

Child: **the actor** (`…/topology/actors/{name}`): its definition, state
(current), inbox (waiting messages by kind), bindings, its own ledger
(its steps, as rings and as a core), its memory, its spend; verbs
*unpark*, and *answer* on a call it holds. Depth three: a drawer from the
tree (state, spend, last step) and the page.

Stamped 2026-11-08.
The actor child built 2026-11-09 at `/apps/:app/sessions/:id/topology/actors/:name` on the mock source (the eyebrow `Session · Actor`; the verbs in the head's action bar; the head's accent its cyanotype plate (§2 rule 5; the Bench stood there until 2026-11-10); the drawer's parts shared, `pages/session/ActorPeek.tsx`); the API source awaits `view/topology/actors/{name}`.

Since 2026-11-10 (the Connections pass) a bound actor's row in the tree, its drawer's head and the actor page's title row carry its principal: the person, shielded, by the participant's name where the view names them (the participant's id where it does not; never the subject). An actor of the app's has no mark.

#### 3.8.4a Activity (`/apps/{app}/sessions/{id}/activity`): Diagnose, told for people

The owner called the first Ledger opaque ("the so what of Arbor and the UI is
killing it") and asked to read a session like an account: "I got a message…
read it… called the model… got a result… called a tool". The node now writes
that account (`view/activity`, AV, docs/console-handoff.md "The Activity
view, AV"), and this page draws it as it comes: the node's verbs are the
page's words; the console adds only drawing (an icon per `clause.act`, the
tone, the mechanics filter, the links). Numbered 3.8.4a so the sections after
it keep their numbers; on the rail it sits between Topology and Chat.

1. **Question**: what happened in this session, in words?
2. **Dominant**: **one table of acts** (laid out so on 2026-11-12, after the
   owner chose between three variants: "the problem with the activity rows is
   that each is a unique structure … I would love to see a variant that was
   more uniform"). An **activity** (one actor's busy period, idle to idle) is
   a **section header row** in the table's own columns, set off by weight and
   the room and strong rule above it, never a box: when it began, the actor
   (its lane's dot, a link to its page), *Activity 2* after the actor's kind
   mark, what woke it (*Woken by Mara*, *Woken by front*, *At its start*, from
   `causes`) and the totals that have no column (*10 turns · 8 model calls · 8
   tool calls*), its span, its cost, its steps (*2–41*, a link to the Ledger
   at the first), how it ended (*Replied*, *Waiting for a person*, *Failed*,
   *Stopped* for parked, *Done*; *Running* pulses); its tokens are not in the
   table. Every **act** is a row with the same eight cells in the same order
   (the owner's order, 2026-11-12: time, actor, action, summary, outcome,
   steps, cost, took):
   **time**; **actor**; **action**, the act's icon (by `clause.act`, as
   before) and a short fixed phrase from a closed vocabulary, the same words
   for the same kind of act every time and never a name, a quote or a value
   (`ACTIONS` in `pages/session/ActivityWords.ts` is the whole list, with
   `actionOf` the rule: *Read message*, *Heard report*, *Was started*, *Asked
   model*, *Ran tool*, *Asked actor*, *Asked a person*, *Started actor*,
   *Opened workspace*, *Replied*, *Reported back*, *Sent copy*, *Crashed*,
   *Parked*, *Judged*, *Bound*, …); **summary**, what the action was about:
   the node's `lead` clause after its verb (a closing *by*, *for* or *to*
   kept: *by extender with the task “…”*), its parts as served (an actor a
   link with its dot, a person by name with their role in the title, a tool
   and a code value in the mono, a quote), then the `rest` clauses after a
   middot (*Approved by ops after 3m12s*), on one line, cut with an ellipsis;
   **outcome**, the kit's status mark and one word only where the act ended
   in a way worth one (*Waiting* while held for a person, *Running* while a
   call has no result, *Denied*, *Timed out*, *Failed* for a failed call, a
   crash or a failed judgement, *Passed*, *Refused* at the door, *Stopped* for
   a park), empty for an ordinary act; **steps**, the first run of steps
   (*6–7, …* where there are more; the link's name says them all) as a link
   to the Ledger at the first (`paths.ledgerAt`); **cost**; **took**, a call's
   or a model call's time (a held call's wait is its rest clause, not said
   twice). The model's name and a model call's tokens are never in a row:
   both are in the opened row.
   A **child's activity** follows the `started` act that names it
   (`act.activity`): its header row and its acts, the actor cell indented (no
   deeper past the fourth level); a workspace has no activities of its own, its
   work is the acts that asked it (`served`, `output`). Rows spanning the
   table: what an activity waits on a person for, under the act that holds the
   call (the attention block of the Overview's Needs me: `needs`, why, its
   `prompt` quoted when it is the app's reason and plain when it is the node's
   words; *Who may answer:* from `needs.to`; since when; *Answer it on the
   Overview*); why it failed, the same block in the bad ink (`failure`: the
   reason, the code, retrying or after N attempts); a timer's activity's
   *Began on the timer set at step 22 in front's activity 5* (`follows`); each
   quiet run in the node's words (`quiet[].lead`, its steps a link), shown with
   the mechanics off as the CLI shows it; *Still waiting on recheck*
   (`expecting`). A copy (`act.copy`) is drawn in the softer ink with the copy
   icon; a refusal at the door (`refused`, `type: inbox`) in the node's warn
   tone; the door's count of it (`type: inbox_refused`) is bookkeeping.
3. **Above the fold**: the session's head and the page's intro, then the
   **marble strip** across the width (`values/MarbleStrip.tsx`, captioned
   *Core sample*, the owner's name for the idea; chosen 2026-11-12 over a
   strip of coloured states: "Marble with dashed lines is fire"), fed from the
   activities and their acts (`pages/session/ActivityDrawings.ts`). One kind
   of line: an actor a thin line in its lane colour from the act that
   started it to its close, a short vertical bar where the view says it
   closed (its `closed` act, so an actor that closes at the loaded span's very
   end still gets its bar), dashed in the waiting colour while it waits on a
   person (from the held call to the answer, or now). One kind of mark: an act
   a marble of one size (9 across), filled in the lane colour (a tool call, a
   spawn, a reply), hollow and ringed in the waiting colour for a held call,
   the marble diagram's X in the failure colour for a failure; marbles that
   would touch are stacked into one, drawn as the weightiest, with their count
   at its right. A click on a marble marks its act, on a wait its activity;
   a one-line legend (*event · needs a person · failed · waiting · closed*).
   Under it, the
   **band** at the left, the Sessions filter column's width: the actors as a
   filter list (the dot, the name, its activities on the loaded pages at the
   right; one at a time, the view's own `actor` query, `?actor=`), *Show
   mechanics* (`?mechanics=1`, off by default) and the node's count (the
   view's `total`: *12 activities, 4 bookkeeping hidden*, *…, 4 of them
   bookkeeping*, *…, 6 loaded*), *Clear the filters*; under them each actor's
   **figures** on the loaded activities the mechanics show: its name, and
   under it ONE line in four columns aligned down the band (one grid, every
   row a subgrid of it; never wrapped, the name cut with an ellipsis, a
   figure never; a line wider than the band scrolls in its own frame):
   **busy**, the time inside its turns, at a glance in its largest unit
   (*48s*, *12m*); **steps a minute while busy** (its steps over its busy
   minutes, one decimal, *23.5/m*; a dash under ten seconds busy); its
   **model calls**, **tool calls** and **actions** as one plain *18/5/15*, no
   icons (what counts as which is `ACTION_COUNT` in
   `pages/session/ActivityWords.ts`, one entry per action of the vocabulary:
   an action is a thing the actor itself did that was recorded and is neither
   a model call nor a tool call, a spawn, a message or a copy sent, another
   actor asked, a reply or a report back, a close, a binding, a memory or
   state change, a withdrawal; what it received or what happened to it, its
   notes, a wait, a judgement and bookkeeping are not counted); its
   **spend**, at the right. A one-line legend under the heading, in the
   band's small secondary text over the four columns: *busy · steps/m ·
   model/tool/act · cost* (*act*, since *model/tool/action* does not fit the
   band's width beside the other three); each figure is titled and named in
   full (*48 seconds busy*, *23.5 steps a minute while busy*, *18 model
   calls, 5 tool calls, 15 actions*, *spent $0.0014*). The quiet total at their
   foot in the same columns (*All actors*, *on the loaded pages* while older
   pages remain). The activity count is the filter list's alone, and tokens
   are not in the band. Beside the band, *Load
   earlier activities* by the view's cursor (`next.before_activity`) or *The
   session began here*, then the table. With the mechanics off, `mechanical`
   activities, acts and clauses are hidden.
   **New acts are held**, as on the Ledger: a read that brings new acts or
   activities, or changes an activity already drawn (an outcome arriving),
   redraws nothing, neither the table, the marble strip, the band's figures
   and counts nor the scroll; an indicator held to the viewport's foot over
   the table (a zero-height sticky strip, so it takes no room; a polite live
   region) says *3 new acts*, *1 new activity* or *1 activity updated*, and
   its click shows everything at once and scrolls the table's last row into
   view. The first read, the actor filter, *Show mechanics*, earlier pages
   and a link to an activity the snapshot does not hold show the live read.
   **Follow** (`?follow=on`, off by default, a switch at the right of the
   table's top line, beside *Load earlier activities*): each read drawn as
   one update with the table's last row pinned to the viewport's foot in the
   same frame; a scroll away from the end, any click in the table or the
   strip (a row, the newest's too, a marble) or focus moving into them turns
   it off.
4. **An act opened in place**: its action is a button (`aria-expanded`) that
   opens the row under it (`?acts=<activity>#<i>,…`, so an opened row can be
   linked to): the sentence whole as the node wrote it, the model and its
   provider, the tokens in (cached) and out, the cost and the time in full, a
   shell's output (`output`, *N more lines in the Ledger*), the whole text of
   a reply as Markdown, and its ways on: *steps 6–7, 11 in the Ledger*, *The
   request and the response* (the act's drawer, `?peek=act:<activity>:<index>`:
   the Ledger's own Request and Response panes, a model call's from its
   exchange, a tool call's from the step read where it holds the call by its
   id, else what the act carries in short; *Open in the Ledger* at the top),
   *the grade* for a judgement (the session's Quality with the grade's drawer
   open, `paths.sessionGrade`), *A link to this act*.
5. **Deep link**: `?activity=<id>` (and `&act=<key>`) reads back until the
   activity is loaded, scrolls to it and marks it: the header row, or with an
   act the act's row; a mechanical activity or act asked for so is shown. The
   Ledger's rows link here by `rows[].activity {id, key?}` (*in Activity*; `key` is the act's, as `view/activity` serves it, so the link is `?activity=<id>&act=<key>`),
   the Ledger's turn page by its activity (*its activity ›*).
6. **Vitals**: the row's. **Verbs**: none; the answer is the Overview's.
7. **Not here**: the commit order and what each step recorded (Ledger), the
   conversation as prose (Chat), traces and logs (Diagnostics).

Reads: `view/activity?limit=50[&before_activity=][&actor=]`, paged from the
newest backwards; a model call's exchange and a step's read for the act's drawer.
Responsive (the band by the shell's 768, the columns by the table's own width,
dropping took, then the time, then the cost, then the actor and the steps, and
at 390 the words of the action and the outcome, never their marks; the page
never scrolls sideways): 1440 the band beside the table with every column, the
summary about 345 wide; 1024 the band stays, the table action, summary and
outcome (a header row names its actor in its summary); 768 the band folds into
*Filters* above the table, its groups side by side, the table actor, action,
summary, outcome, steps and cost; 390 the groups stack, the table the action's
icon, the summary and the outcome's mark.

Built 2026-11-11 at `/apps/:app/sessions/:id/activity` on both sources; brought up to
the second survey's wave (V11 to V18, docs/console-handoff.md "The second
survey, V11 to V18") the same day. The mock's three stories carry the whole
shape (an approval waiting with the app's reason in the coding session and one
with the node's words in the support session's `lookup-order`, one granted and
one denied in the support session's `front`, a judgement with its window and
grade in each, a copy to `archivist`, a refusal at the door in the support and
team sessions, a quiet run, the totals; on the mock source *the grade* opens
the session's Quality without a drawer, since the mock's Quality grades are
not the stories' grades: a console to-do, harmless on the node, where both
read the module's grade key): the coding session
(`/apps/code-fixer/sessions/sess-coding/activity`: a workspace's work folded, a shell's
output, a crashed reviewer nested, a push waiting on a person, a quiet run, a
judgement, a bookkeeping start), the team session (`sess-team`: three
researchers and a join, their stops and closes as bookkeeping, a refusal, a
crash, a retry and a park with the crash's batch, a timer's activity
`follows`, an open activity expecting a running child) and the support session
(any other id, over its 36 steps); the coding and team sessions' heads and
breadcrumbs carry their own name and app (`slug-fix` in `code-fixer`,
`reading-list` in `book-club`). Its head's plate is the 36th, Atkins's *Alaria
esculenta* (`alaria-esculenta.webp`, added 2026-11-11, its source in
`SOURCES.md`).

#### 3.8.5 Ledger (`/apps/{app}/sessions/{id}/ledger`): Diagnose the session, literally

Rebuilt 2026-11-11 as the literal record. The account the owner asked for is
the Activity page's (§3.8.4a), the node's own sentences; the console's
storytelling (`LedgerStory.ts`: the turn grouping and its continued blocks,
the folds of a served call, the inference of which message answered which
hold) is deleted. Three pages now read a session: Chat, Activity, Ledger.

1. **Question**: what exactly did each step commit, in what order?
2. **Dominant**: the **rows**, a table of one line a step in commit order
   across every actor, nothing grouped, folded or hidden (chosen 2026-11-12
   from two layouts: "so much better than what we currently have"), with the
   **lane graph** in a band at its left (the owner, of the graph: "chef's
   kiss"). A row's columns: the open button, the step's number, its time, who
   stepped (the lane-dotted name), its turn and its step in it (*4 · 2*),
   what it consumed (kind and sender), its recorded calls (the tool, in the
   hazard's ink while held, the cardinal when it failed), the model and its
   tokens, what it sent (kind and addressee), the state keys it changed, bound
   or remembered, its marks (held, failed, parked, cap, acted for, as icons in
   their own column, never a chip in a text column) and its cost; mono for
   ids, numbers and times, sticky small-capital heads, hairline rules. The
   columns drop by the table's width (under about 960: model, state, turn,
   time; under 640 the cost; under 480 consumed and call). A row opens in
   place (`?expand=<n>,<n>`, its button or a click on the row; Escape closes
   it) to its **record**, a line a slot, the slot's name small and in capitals
   beside it: *summary* (the behavior's own line), *consumed* (each message's
   kind, its sender, *sent at step 6*, *answering toolu_03*, in short),
   *model* (model, tokens, what it said, *chose ws_push*), *called* (each
   call: tool, arguments, its state, its result in short, *result at step
   12*: S5's `result_step`), *result* (each call result the step recorded, how
   long it took), *sent* (each message: kind, addressee or the outbox, a
   peer's address, *spawning it*, a timer's due time, in short), *withdrew*,
   *state* (*changed* and the keys where known; bound, remembered, *closed its
   actor*), *notes* (the behavior's own note types); then its ways on: *step
   20 whole* (its page), *lookup-order's turn 1* (the turn's page), *commit*
   or *commit and model exchange* (the step's drawer), **in Activity** (the
   act that tells it on the Activity page, `rows[].activity {id, key?}`: the
   act that owns the step; a quiet step's link names its activity alone; a
   workspace's rows the asker's asked act). A grade window is a line above
   its first shown step: the eval (to the session's Quality), *judged triage's
   steps 3–15:* and the grade (*0.6, below its 0.7* in the hazard's ink);
   the range is in its words, where the old margin drew a bracket.
   The **lane graph** (`graph/LaneGraph.tsx`, one SVG beside the table in its
   scroll box): a lane an actor in its lane colour while it lives (20 apart
   up to six actors, compressed to keep the band at six lanes' width down to
   10 apart at twelve; past that the band grows and the box scrolls
   sideways); a pip a step on its row's line (a dot, a square for a tool
   call, a triangle for a held call, a diamond for a failure); a spawn a solid
   branch off the parent's pip, a close a merge back; a message a dashed
   curve from the step that sent it to the step that consumed it, one not yet
   consumed a dashed line to an open ring. A pip or a branch selects its
   step; the graph is one tab stop, the arrows move between pips, Enter
   selects; a hovered row lights its pip and lane, a hovered pip its row.
3. **Above the fold**: the session's head and the page's intro ("The ledger
   is the literal record of this session: every step each actor committed, in
   commit order, with what it consumed, called, sent and saved. For the same
   session told as sentences, read its Activity."), the filters in one row
   (actors; kind: all, calls (a recorded call or a model call), messages,
   state; needs me only; a step jump; the count in words, *steps 12–41 of
   41*), then ONE quiet line of jumps in the small secondary text, *held at 20
   · failed at 32*: the steps holding a call for a person and the steps that
   failed, in the marks' own words, each a link that selects its step as a
   pip does; nothing is drawn when there are none. No strip: the owner,
   2026-11-12, "Maybe ledger doesn't get the marbles. We have the commit tree
   view which tells a better story" (the lane graph); the marble strip is
   the Activity page's. The rows open at their end in
   their own box; *Load earlier steps* at its top (and a scroll to the top),
   the reader's place kept. **New steps are held** (the owner, 2026-11-12:
   "I would prefer if nothing happens in the UI until you click that
   button"): a read that brings newer steps, or changes a step already
   drawn, redraws nothing, neither the rows, the graph, the jump line, the
   counts nor the scroll, wherever the reader is; an indicator over the
   box's foot (an overlay, so it takes no room and its count changes in
   place; a polite live region) says *3 new steps*, *3 new steps, 1
   updated* or *1 step updated*, and its click shows everything held at
   once and scrolls to the end, the one moment the layout moves. The
   reader's own acts show the live read: the first read, a filter, earlier
   pages, a link or a jump to a step the snapshot does not hold. **Follow**
   (`?follow=on`, off by default, a switch at the end of the filters' row)
   is a `tail -f`: each read drawn as one update with the box pinned to its
   end in the same frame, nothing held; a scroll away from the end, any
   click in the box (a row, the newest's too, a pip, a link or a button in
   a row), focus moving into it or a selected step turns it off, and only
   the switch turns it on again (applying what was held). Under the box, a
   line only when the session has ended or its stream is reconnecting.
   Selection is `?at=<n>`: a pip, a branch, a jump link, the step jump or
   opening a row selects; the row is marked, its pip ringed; a link with
   `?at=<n>` reads back until it holds the step (the Activity's, the turn
   page's and the step page's way here).
   `?peek=step:<n>` and `?step=<n>` read back likewise. At 390 the filters
   are a Filters button (a drawer) and the band hides behind a Graph toggle
   (`?graph=shown`).
4. **The step's drawer** (`?peek=step:<n>`) and **page** (`?step=<n>`): its
   record (the row's lines), then its calls as **Request** and **Response** as
   before (a held call's answer with the step that recorded it, read off the
   served `result_step` and that step's result), the commit's slots, the Trace
   tab. The step read's own `names` (S3) name senders and addressees and its
   `roster` (S4) gives the stepping actor its lane and kind, so a step page
   opened by URL names everyone. The page's parents: *‹ Ledger*, its turn, *in
   Activity*.
5. **The turn's page** (`/apps/{app}/sessions/{id}/ledger/turns/{actor}/{epoch}`): the
   node's turn summary (`view/ledger` `turns[]`, S11): what woke it (*Woke to
   the answer of ws_shell*, *Woke to a message from front, serving …*), how it
   ended, its steps and their numbers, its span, its cost, *its activity ›*;
   its rows in the Ledger's table (no graph, no grade windows), each opening
   in place as there; *‹ Ledger* to the Ledger at its first step; the actor's
   turn before and after.
6. **Vitals**: the row's (spent of cap · steps · needs me).
7. **Verbs**, all on a step, all one-choice: **Fork**, **Try a change
   here**, **Keep as case**, as before. None mutate the session.
8. **Not here**: the session told as sentences (Activity), the conversation
   as prose (Chat), the traces across turns (Diagnostics), an actor's current
   state (its page), the status summary (Overview).

Reads: `view/ledger` paged from now backwards by steps (`limit=200` steps a
page, `before_step` the older page's cursor), its rows carrying their content
in short (K1) and, since AV, `activity`, `acted_for`, `calls[].result_step`,
`consumed[].answers`, `woke.serves`, `withdrawn`, `changed`, `bound`,
`remembered`, `closed`, with the page's `turns[]`; a step's commit with its
`names` and `roster`; a model call's exchange; the trace for (session, epoch)
on the mock only.

Stamped 2026-11-08. Built 2026-11-09 at `/apps/:app/sessions/:id/ledger`.
Rebuilt 2026-11-10 as an account; rebuilt 2026-11-11 as the literal record,
the account moved to Activity; laid out 2026-11-12 as the dense table with the
lane graph beside it and the jump line over it. The mock's coding session
(`/apps/code-fixer/sessions/sess-coding/ledger`) has an agent `extender`, its workspace
`ext`, a reviewer that fails, a push waiting on a person; the team session
(`sess-team`) three researchers, a refusal, a park and a running child. A step
that acted for someone (`acted_for`) has the shielded person among its marks,
and the step's Commit lists "acted for ‹name› through ‹connection›".

#### 3.8.6 Chat (`/apps/{app}/sessions/{id}/chat`): Converse, as a board of tiles

The kit's Workbench specimen, as the page. Not one conversation but a
**board of tiles**, two kinds (owner, 2026-11-08):

- a **conversation tile**: one exposed root × one participant identity.
  In dev mode (the dev node's act-as) the seat and the identity are picked
  in the tile, so two tiles on the same root as *Ana · customer* and *Sam
  · employee* play both sides of a handoff; in a production environment
  the tile posts as yourself only and the picker is absent.
- an **actor tile**: a non-root actor's **inbox and outbox** as they move,
  what it is being asked and what it says, chosen by picking the actor.
  Explicitly not its ledger (the Ledger's and the actor's page's): it is
  the wiretap on the conversation the actor is having.

1. **Question**: what is being said in this session, with whom, and what
   do I want to say?
2. **Dominant**: the tiles. A conversation tile: the participants'
   messages and the root's replies in order, each speaker named by the
   speaker rule, attachments inline, a held call as a quiet line in the
   flow (*waiting on approval*) since the participant sees the wait too;
   the composer under it with the identity it posts as. An actor tile: two
   columns, in and out, live.
3. **Above the fold**: the board; *Add a tile* (a root and an identity, or
   an actor); the default board is one conversation tile per exposed root.
4. **Vitals**: the row's.
5. **Verbs**: **Post** from a conversation tile (the one conversational
   mutation the console has always owned); **Join / Leave** as a
   participant when the seat admits you; in dev mode **act as** on the
   tile; add, remove and arrange tiles.
6. **Not here**: actor-to-actor messages as commits (Ledger), the step
   detail (Ledger), an actor's state and ledger (its page).

Later (backlog, "saved session views"): the board is the state a saved
view would hold. The driving agent sets it up through the CLI (`arbor
session view put <name> --tiles …`), templated by actor and root names so
it applies to any session of the app; the console opens Chat with the
app's default view or the one picked. "A dashboard view of a conversation
for quick testing, without setting the session view up every time"
(owner). The board is drawn so a view is its serialized state.

Stamped 2026-11-08.
Built 2026-11-09 at `/apps/:app/sessions/:id/chat` on the mock source (the board in the URL, `?tiles=root:front,actor:triage`; an actor tile its inbox and outbox side by side, `inbox:` and `outbox:` one side alone; the add drawer at `?peek=add`, an item's at `?peek=item:<id>`); Leave waits on the view naming the operator's seat.

Changed 2026-11-11 (the development node's act-as, "Sign-in" above; for the owner to confirm): the identity is
the console's, not the tile's. A tile no longer picks one (the third part of a root's token, `root:front:employee`,
is gone, and with it the mock's act-as list): it posts as whoever the console is, which the bar always names. On a
development node its foot leads with **Join as** each role the session has (an audience the role admits by
itself): the node mints that identity (`dev-<role>`), the console acts as it, and it joins the session in the role
(a role entered by invitation is the operator's to hand out). Playing both sides of a handoff is two turns of Join
as, one after the other, rather than two tiles at once: one browser is one identity at a time, so the bar is never
wrong about who is speaking. **Post** is wired: `roots.post` through `@arbor/client`'s `session.send`, the node's
reason under the box when it refuses.

#### 3.8.7 Quality (`/apps/{app}/sessions/{id}/quality`): Evaluate, on this session

1. **Question**: what did the evals say about this session, and what has
   been tried from it?
2. **Dominant**: the **grades** on this session: per eval that fired, the
   grade and its measures, the window as *steps 18–24* (linking to the
   Ledger's bracket), the judge's reasoning in a drawer, the monitor that
   took it, the cost; *fired, not graded* where sampling or a ceiling
   skipped it, so the reader knows the silence is policy.
3. **Above the fold**: a one-line verdict (*3 evals fired · 2 passing · 1
   below threshold*), then the grades. Below the fold, **what has been
   tried from here**: the probes forked from this session (their change,
   their result), the cases kept from it and which benchmarks and
   experiments hold them, and the runs that replayed those cases (the
   "benches run against this session", owner), each linking into the
   app's Quality.
4. **Vitals**: the row's.
5. **Verbs**: **Grade now** (one chosen eval on this session; for a
   session no monitor sampled); **Try a change here** and **Keep as case**
   with the session's close as the point (the same verbs the Ledger offers
   on a step).
6. **Not here**: the eval's definition (the app's Quality), the probe's
   two-column view (the probe), the ledger.

Stamped 2026-11-08.
Built 2026-11-09 at `/apps/:app/sessions/:id/quality` on the mock source (the grade's reasoning at `?peek=grade:<id>`, Grade now's one choice at `?peek=grade-now`; Try a change here and Keep as case log their routes at the session's last step); the API source awaits the session's `view/quality`.

#### 3.8.8 Diagnostics (`/apps/{app}/sessions/{id}/diagnostics`): Diagnose, the telemetry

1. **Question**: what did the runtime do under this session, and where did
   the time and the failures go?
2. **Dominant**: the **turns as traces**: one row per turn (actor, epoch,
   duration, steps, span count, error), opening the span waterfall
   (`arbor.turn.step`, `arbor.llm.generate`, the tool calls) with the
   facets; the failed turn's row marked.
3. **Above the fold**: the counts (turns, errors, p95 turn duration); the
   three sub-views as tabs: *Traces*; *Logs*, the slog lines filtered to
   `session.id`, with level and actor filters; *Exchanges*, the outbound
   HTTP and model exchanges with status and latency, and the outbound
   deliveries with attempts and dead letters.
4. **Vitals**: the row's.
5. **Verbs**: none; *Open in trace tool* when an exporter is configured.
6. **Not here**: the steps as commits (Ledger; a step's drawer shows its
   own trace), spend as such (Overview: a trace shows latency, the ledger
   shows money).

Stamped 2026-11-08.
Built 2026-11-09 at `/apps/:app/sessions/:id/diagnostics` on the mock source (`?tab=logs|exchanges`, a turn's spans at `?open=<trace id>`, a span's drawer at `?peek=span:<trace>:<span>`, an exchange's at `?peek=exchange:<ref>`; *Open in trace tool* in the span's drawer when the view names an exporter); the API source awaits `view/diagnostics`.

The row, final: **Overview · Topology · Ledger · Chat · Quality ·
Diagnostics**; the actor's page a child of Topology. With it the
inventory is complete: every page of the console has a stamped card.
