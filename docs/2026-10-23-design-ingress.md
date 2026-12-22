# Ingress: how an app meets the outside world

**Design · built · written by the owner with Claude sessions.**

> **The gateway removed (2026-11-06).** The gateway this brief describes (the bundle's
> entrance to one root, its settings, the ingress's gateway list, the
> `gateways/{gateway}` path segment) is gone; the ingress stays, with a `kind` and an
> `outbound` target added. The design that removed it is `docs/2026-11-06-design-exposure.md`: the
> session declaration (`bundle({ session: { roles, partition, exposed } })`) says how an
> app's sessions are made and which roots the outside reaches, each root's
> `.participants` is its gate, and the ingress carries the protocol and the outbound
> target. `docs/model.md` is the system as it is; the text below is the record as built.

> **Brief, 2026-10-23.** Written from the owner's reasoning exercise over the whole model
> (app, bundle, settings, revision, gateway, prompt, tool, actor, agent, case, set, run,
> result) after the evals' fourth wave. The exercise found that the way a session is
> addressed from outside is incoherent: four ideas each pick a revision or a root in a
> different order, and when they disagree the build chooses instead of refusing. Two of
> those choices hand a caller the wrong agent today (§1). This brief gives the outside
> world one model, the **ingress** your scenarios already use by name
> (`docs/scenarios/rpg.md`: "labels are the movable names on revisions, and an ingress
> targets a label, a revision, or a split across either"; `docs/scenarios/support.md`: the
> customer audience has its ingress and the Townie audience its own), states its
> invariants as assumptions to verify before anything is built, and divides the work.
> `docs/2026-10-05-design-rollout.md` §4, §6 and §7 are superseded by this brief; the rest of that
> brief (the draft, revision navigation) stands. Nothing here touches the kernel's step,
> ledger or bindings; the kernel still never learns about routing.

## 1. The problem

The owner's flow for an agent is: create an app, write the bundle, publish a revision,
add cases and run them until the prompts are right, bind the revision to the outside
world, integrate. The last step is the one with no object. Today it is spread over four:

- **The gateway** (`domain.Gateway`, `settings.gateways[]`, in a revision's
  configuration) defines an entrance: one root agent, the audiences it admits, the
  grants, the roles, the partition source, the outbound target. It also carries, through
  a **route** beside the revisions (`catalog.Route`, `catalog_route`, kinds follow, fixed,
  split, with a canary header), which revision a new session runs. A thing that is
  versioned with the code decides which version runs.
- **The label** (`catalog.Label`) is a movable name on one revision, a git tag. Except
  that a route may follow it, which gives it traffic meaning through the back door.
- **The entry root** (`Manifest.Entry`, `Session.EntryAgent`) is a third address: the
  root a session "is opened to talk to", used when no gateway is named, by the creator's
  grant, by the partition post and by a fallback.
- **The partition address** (`POST /v1/apps/{app}/partitions/{key}/messages`) uses the
  gateway named on the post only when the post opens a session, and ignores it after.

Two consequences, both read from the code, neither covered by a test:

1. **A gateway can be aimed at a revision that lacks its root.** The publish checks a
   route's gateway against the configuration being published, not against the revision
   the route targets (`usecase/draft_checks.go` `routeBlocks`). At creation the gateway
   is found in the newest configuration, the route picks a revision, and when that
   revision does not define the gateway the opening falls back to the entry root's
   gateway (`usecase/create_session.go:318-321`). A customer who comes through the
   customer gateway, routed to a revision that removed the customer root, is given the
   support agent, labeled as if they had come through the customer gateway.
2. **A partitioned post ignores its gateway.** Under partition mode `one`, a post naming
   gateway `b` that reaches the running session is delivered to the session's entry root
   (`usecase/post_partition.go:120-138`; the mode test asserts "the post goes to the
   entry"). The customer's message lands in the support agent's inbox, 202, no warning.

Smaller signs of the same thing: a session's exposure is keyed by root agent, so with
two gateways on one root the last one wins (`create_session.go:877-882`); the creator's
post and tail grant targets the manifest's entry, not the gateway's root the session
was opened through (`:872-874`); a successor re-resolves through its predecessor's
gateway and takes whatever that gateway's route gives now; the evals open every trial
of `arbor-evals` through the gateway of its entry root, so the simulated user's trial is
stamped `rubric`; a schedule's gateway name is only pattern-checked at publish and fails
at fire time.

The owner's question that exposed it: "same app, two roots, each with their own gateway
that point to different versions; one gateway might point to a revision that doesn't
have the other root." The model's answer should have been "that cannot be expressed".
Instead the build expresses it and then guesses.

## 2. What exists

Everything below stays unless §8 lists it.

- A **revision** is one code release and the configuration as published
  (`catalog.Revision`, `rN`). A session pins its revision for life
  (`domain.Definition`). The configuration holds the gateways' admission: root, kind,
  path, audiences, grants, roles, partition source, events, outbound.
- A **label** is a movable name on a revision (`catalog_label`); `latest` is kept by the
  store on the newest revision. Labels are moved through the draft.
- The **draft** stages configuration, code release, label moves and routes, reviewed
  and published as one revision (`docs/2026-10-05-design-rollout.md` §3).
- **Session creation** (`usecase.CreateSession`) resolves the revision, pins it, plans
  the forest from the manifest and the configuration, stamps `arbor.gateway`.
- The **partition address** reaches a partition's running session or opens one; the
  **successor** reopens a partition's next session through the predecessor's gateway;
  a **schedule** fires a post to a partition through a named gateway.
- **Stats** by revision and by gateway (`usecase.AppStats`, `catalog_app_spend`).
- The **outbound module** keys its cursor by (session, gateway id); the kernel's
  **Gateway binding** (`gateway:<root>`) is the stream a root's outbox is delivered to.
  Both keep their names and are untouched: the first is per gateway of the revision, the
  second is the kernel's own word for a root's client stream, and they coincide per
  root.

The inventory behind this brief (every file, route, command, type, test and doc line
that touches these ideas) was taken on 2026-10-23 and is the source of §9's file lists.

## 3. The model

Three things on the outside of an app, and only the last two move:

| | What it is | Versioned | Moves |
|---|---|---|---|
| **Revision** | one code release and one configuration; holds the **gateways** | yes, `rN` | never |
| **Label** | a name on one revision | no | by the operator, through the draft |
| **Ingress** | a named, addressable binding: a target (label, revision or split), the gateways it exposes, public or not | no; its moves are logged | by the operator, through the draft |

### 3.1 The gateway is the entrance

*Superseded 2026-11-06 by `docs/2026-11-06-design-exposure.md` (built as X1 to X4): there is no
gateway. Its jobs moved apart: the gate is the actor's (`.participants(roles)`, the
grants made from it at the open), the session declaration says once how an app's
sessions are made (`bundle({ session: { roles, partition: { by, mode, from }, exposed }
})`, each exposed entry with its `events`), the exposure list is the only surface (a
root not listed is internal, reached by Arbor's own machinery and, on a development
node, an operator), and the ingress carries the protocol (`kind`, `http`) and the
outbound target. The routes name the ingress and the root, never a gateway
(`POST /v1/apps/{app}/ingress/{ingress}/sessions`, the root in the body;
`POST /v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages`). What
follows is the design as it was built through I6, kept as the record.*

A gateway is the definition of one entrance to one root, and nothing else: `Name`,
`Kind`, `Path`, `Agent`, `Roles`, `Grants`, `Partition`, `Events`, `Outbound`. It lives
in the revision, because the root it names is in the code and the admission a session
opened with must be the one it keeps. A gateway says nothing about which revision runs.
`Gateway.ID()` is its name, which is required.

*Amended 2026-10-23, after V0 found that a gateway's audiences were never asked of the
caller who opened through it (`docs/2026-10-23-report-ingress-verification.md` A10).* The owner's rule for
code versus settings: the code knows the coarse kind of caller it serves, never the
deployment's specifics. So:

- **The bundle declares the gateways**: `bundle({ gateways: [{ name, actor, roles,
  kind?, path?, events?, partition? }] })`. An entrance is part of the app's shape, like
  its roots and its roles; a deployment cannot add one. The declaration is the default of
  the configuration's `gateway.{name}.*` keys (`docs/2026-10-23-design-overlay.md` §3.1), so a
  revision's settings or an overlay may change a gateway's path, partition source,
  outbound target or roles, but a gateway the bundle does not declare is not in the
  document. `roles` names the participant roles the entrance serves; a role named only
  on a gateway is declared implicitly with the defaults (max 1, self join). The build's
  lint refuses a gateway whose `actor` is not a root. `Manifest.Entry` goes: the first
  declared gateway is the default one the SDK, `arbortest.Open` and the console use.
- **The configuration maps roles to identities**, once per app, under `role.{role}`: a
  list of admits, OR across the list and AND within one, each `{audience?, attrs?}`
  (`domain.Admit` grows the combined form; a bare string is still an audience). An admit
  matches when the audience matches and every attribute matches, a list-valued attribute
  matching when it contains the value. Three audiences are reserved: `anonymous` (no
  credentials), `service` (the platform's machinery) and `authenticated` (any signed-in
  caller, new here). The mapping is data, not an expression: nothing to parse, lint or
  render but a list.
- **Audiences leave the gateway and the app.** `Gateway.Audiences` and
  `AppSettings.Audiences` are deleted (`AdmitAudiences`, the principal-role shorthand in
  `RoleAdmits`, and the app-level open check at `create_session.go:288` with them).
  What they did is derived: the root's HTTP exposure admits the union of the admits of
  the gateway's roles; an app admits `anonymous` (the 401 versus 403 rule of
  `Identity.Refusal`) when any gateway's role admits that audience.
- **The open rule**: a caller may open a session through a gateway when the app's role
  map puts them in a role that gateway serves, and they take that role. The bundle's one
  `principal` role stays as the default for anything that does not name a role (the
  `creator` grant principal, a root's `.participants()` default). A gateway serving no
  role the caller holds is `auth.forbidden` with detail `gateway`.
- **Left alone this round**: a bundle grant's `audience:<name>` principal is the same
  leak (code naming a specific) and goes with the overlay program's bundle changes, where
  `role:<role>` becomes the only principal a bundle names.

### 3.2 The ingress is the address

```
Ingress {
  App      string
  Name     string            // ^[a-z0-9_-]{1,32}$ ; a path segment and a label value
  Target   {Kind "label" | "revision" | "split"; Label; Revision; Split []{Label | Revision, Weight}}
  Gateways []string          // gateway ids it exposes; empty = every gateway of the chosen revision
  Public   bool              // false: only an operator or a service may open through it
  Note     string
  UpdatedBy, UpdatedAt
}
```

- **Target.** A label (new sessions get what it names now), a fixed revision, or a
  split of weights summing to 100 over revisions and labels. The same three kinds the
  route had, moved to where they belong. Routing by a caller attribute is a fourth kind
  for later; the shape allows it.
- **Gateways.** The entrances the ingress serves, by id. An ingress that exposes one
  gateway is the support scenario's "the customer audience has its own ingress"; an
  ingress exposing all is the dev door.
- **Public.** A public ingress may be opened by any caller its gateway admits. A
  private one only by an operator or a service (`sessions:write_all` or an admin-class
  scope). A tester's canary is a private ingress, or a public one named for them. This
  replaces the canary header and its allow list.
- **`latest`**, the system's. Every app has an ingress named `latest` that follows the
  label `latest`, exposes every gateway and is public; the store creates it with the
  app's first revision and refuses to delete it; an operator may make it private. It is
  why `arbor run`, the tests and the console open sessions without naming one, as
  today. A production app adds `prod` fixed on `r12` or following `stable`.

### 3.3 The address

A participant opens a session, or posts to a partition, by naming the ingress and the
gateway in the path:

```
POST /v1/apps/{app}/ingress/{ingress}/gateways/{gateway}/sessions
POST /v1/apps/{app}/ingress/{ingress}/gateways/{gateway}/partitions/{key}/messages
```

The order of resolution is the order of the path:

1. **The ingress** is read (`not_found.ingress`). A private ingress refuses a caller who
   is not privileged (`auth.forbidden`, detail `ingress`).
2. **The revision** is chosen from the target: a label resolves to its revision, a fixed
   one is itself, a split draws the caller's cohort once (`CreateSession.Ramp`, injected,
   deterministic in tests) **among the revisions of the split that define the named
   gateway**, the weights renormalized over them (§3.4).
3. **The gateway** is read from the chosen revision's configuration (`not_found.gateway`
   naming the revision when it is not there, which the publish checks make impossible
   for a reachable ingress). From here on creation is as today: admission, grants, the
   partition source, the forest from that revision's manifest.
4. **The pin.** The session pins the revision as today and is stamped with two labels,
   `arbor.ingress` and `arbor.gateway`. Both are reserved from callers.

An operator or a service may still open a session on an explicit revision and gateway
without an ingress, for a test harness, a fork, a what-if, an evals trial:
`POST /v1/apps/{app}/sessions {revision, gateway, …}` requires a privileged caller and
both fields (a gateway named in the body is read from that revision), stamps
`arbor.gateway` only, and is the route the evals host and `arbortest.OpenAt` use. A
caller who is not privileged gets `auth.forbidden` there, and is told the ingress path.

The gateway's `Path` stays what it is, a display string the app's own front end mounts;
nothing in Arbor routes on it.

### 3.4 The draw is per gateway

An ingress may split between revisions that do not define the same gateways: `r4` added
a root and its gateway `b`, `r3` has only `a`, and the operator wants `a` ramped ten
percent onto `r4` while `b` goes out. The draw is made when a session opens and the
caller has named the gateway, so it draws only among the revisions that have it:

| Gateway | Ingress says | Eligible | Effective |
|---|---|---|---|
| `a` | r4 at 10, r3 at 90 | r3, r4 | r4 at 10, r3 at 90 |
| `b` | r4 at 10, r3 at 90 | r4 | r4 at 100 |

The reverse holds when a revision removes a gateway: its sessions draw among the
revisions that still have it until the operator retires it. One ingress, one address,
one split declared; each gateway sees the part of it that can exist, and the console
shows the effective split per gateway (§7).

### 3.5 The partition address resolves the same way

A post to `…/ingress/{ingress}/gateways/{gateway}/partitions/{key}/messages`:

- **Nothing running** (or mode `many`): opens a session through the ingress and gateway
  exactly as §3.3, then posts to that session's gateway root.
- **A running session** (mode `one`, or the successor's hold): the running session's
  pinned revision must define the named gateway, else the post is refused,
  `conflict.partition_gateway`, with details `revision` and `gateway`: the partition is
  still on a revision that has no such entrance, and the caller learns it instead of
  reaching someone else's agent. When it does define it, the post is delivered to that
  gateway's root in the running session, by root name, and the caller must reach that
  root as any post (`Caller.Reaches`). The gateway is honored after creation, not only at
  it.
- The partition source is the named gateway's, as today; a token's partition claim rules
  as today (`docs/2026-10-04-design-access.md` §6).

### 3.6 The entry root is not an address

When a caller names no gateway on a path that has none to name (`arbor run`,
`arbortest.Open`, the console's plain "New session"), the default gateway is the first
the bundle declares (§3.1 as amended; `Manifest.Entry` is deleted). Every other use of
"the entry" goes to the session's gateway root:

- `Session.EntryAgent` is defined as **the root of the gateway the session was opened
  through** (which `33d308f` already made true for singleton roots) and is set from the
  gateway in every open, instanced roots included (the instance's row id once it exists;
  until then the definition's name, as the instance plan does today). The kernel reads of
  it (the outcome on close, the steps-cap tell, the fork's remap) are unchanged in code
  and now mean the gateway's root.
- The creator's post and tail grant (`creatorEntry`) targets the gateway's root, not the
  manifest's entry.
- A session's exposure is keyed by gateway id, not by root agent, so two gateways on one
  root each keep their surface (`plan.exposure`, `SessionParams.Gateways`).

### 3.7 The successor and the schedules

- **A successor** opens through its predecessor's ingress and gateway
  (`arbor.ingress`, `arbor.gateway`), in the predecessor's partition, and so takes the
  revision the ingress gives at that moment (a split draws again; a successor may run a
  newer release than its predecessor, as today). An ingress that is gone, private to a
  caller who is not the predecessor's creator, or no longer exposing the gateway, is a
  refusal no retry changes: the successor is given up and the partition freed, as
  `SuccessorGivenUp` does for a missing gateway today. A predecessor opened without an
  ingress (an explicit open) continues on its own revision and gateway.
- **A schedule** fires through an ingress and a gateway. The bundle declares the gateway
  (`schedule.<name>.gateway`, default the first declared) as today; the settings entry that
  arms it gains `ingress` (default `latest`). The publish checks that the ingress exists
  and exposes a gateway at least one target revision defines, so a schedule cannot be
  armed onto nothing.

### 3.8 The evals

A trial is an explicit open (§3.3's privileged path) and names its gateway: the subject's
trial the gateway of the case's origin (the origin session's `arbor.gateway`, or the
first declared when it has none), the judge's trial `rubric` or `preference`, the simulated
user's `user`. Trials carry no `arbor.ingress` and stay out of the stats, as today.
*Amended 2026-11-04 (the defect pass, D5):* a trial's explicit open is not judged by the
role map (as a schedule's firing is not); the trial takes the role the map gives the
service, else the principal role, so a fresh case runs on an app that admits only its
users (`docs/2026-10-25-report-walkthrough-cli.md` §1 item 1). The
evals' A/B question (`docs/2026-10-21-design-eval.md` §9 E7) is answered by this model: routing a
share of live sessions is the ingress's split, and an observing run that grades an
ingress's closed sessions by revision is the evals' part, specified when E7 is.

## 4. Invariants to verify

Each is an assumption of intended behavior, to be held by a test against the code as it
is before anything is built (the method of `docs/2026-10-22-report-eval-verification.md`: red is a finding,
recorded with the commit that closes it; a test that is green today stays as the
regression). The verification pass writes `docs/2026-10-23-report-ingress-verification.md`.

| # | Assumption | Today |
|---|---|---|
| A1 | A session is never opened on a revision whose configuration does not define the gateway it was opened through. | fails (the fallback, `create_session.go:318-321`) |
| A2 | A post to a partition's running session through gateway `g` is delivered to `g`'s root, or refused when the session's revision does not define `g`. | fails (`post_partition.go:120-138`) |
| A3 | The creator of a session opened through gateway `g` holds post and tail on `g`'s root. | fails when the entry is another root (`:872-874`) |
| A4 | Two gateways on one root each keep their own surface (path, roles, events) in the session's exposure. | fails (keyed by agent, `:877-882`) |
| A5 | A publish refuses an ingress whose exposed gateway no target revision defines, and a label move that would leave an ingress following it in that state. | no ingress yet; the route check looks at the wrong configuration (`draft_checks.go` `routeBlocks`) |
| A6 | A split draws only among the revisions that define the named gateway, weights renormalized. | no such rule |
| A7 | A session carries which ingress and gateway opened it, and stats group by both. | gateway only |
| A8 | A successor reopens through its predecessor's ingress and gateway, and is given up when either is gone or no longer admits it. | gateway only |
| A9 | A schedule cannot be armed onto a gateway no target revision of its ingress defines. | pattern check only (`domain/schedule.go:212`) |
| A10 | A private ingress refuses an unprivileged caller with `auth.forbidden`; a public one admits a caller the app's role map puts in a role its gateway serves, who takes that role (§3.1 as amended). | canary header instead; the gateway's audiences never asked at the open (`:288`) |
| A11 | Only an operator or a service opens a session on an explicit revision, and must name a gateway of that revision. | revision yes; gateway optional, defaulted from `latest`'s configuration |
| A12 | A trial of `arbor-evals` for the simulated user is opened through the `user` gateway and has the `user` root as its entry. | fails (stamped `rubric`) |
| A13 | `Gateway.ID()` is unique within a configuration and is the id the ingress, the session label, the spend row and the outbound cursor all carry. | holds |
| A14 | Nothing in Arbor routes on `Gateway.Path`. | holds |

## 5. The catalog

- **`catalog.Ingress`** (§3.2) with `Validate` (name pattern, target shape, weights sum
  to 100, gateway ids match `GatewayNamePattern`), `Normalized`, `Targets()` (the
  revisions a target can yield, labels resolved by the caller), `Pick(draw, eligible)`.
  The `Ingresses` store interface: `PutIngress`, `GetIngress`, `ListIngresses`,
  `DeleteIngress` (refusing `latest`), `IngressLog(app, name)`.
- **Tables** in the two idempotent schema files (`catalog/store/sqlite/schema.sql`,
  `catalog/store/postgres/schema.sql`): `catalog_ingress (app, name, target JSON,
  gateways JSON, public, note, updated_by, updated_at)` keyed `(app, name)`;
  `catalog_ingress_log (app, name, seq, before JSON, after JSON, by, at)`, one row per
  publish that changed the ingress. `catalog_route` is deleted from both files.
  `catalog_app_spend` and its session table gain an `ingress` column beside `gateway`.
- **The draft** (`catalog.Draft`): `Routes map[string]Route` becomes
  `Ingresses map[string]*Ingress` (nil removes). `PlanDraftPublish` writes them after
  the label moves; `DiffIngresses` replaces `DiffRoutes`; the review shows them by kind
  `ingress`. The publish blocks (`usecase/draft_checks.go`): a malformed ingress (its
  details under `ingresses.<name>.`), a target naming a revision that does not exist or
  a label the app will not have after the draft's moves, an exposed gateway that no
  target revision defines (evaluated against the revisions the targets yield, the one
  this publish mints included), a label move that leaves any ingress following that
  label exposing a gateway its new revision lacks, deleting `latest`, a schedule setting
  whose `ingress` does not exist or does not reach its gateway. Warnings: an ingress
  whose split has a revision that defines none of its gateways (dead weight), a gateway
  no ingress exposes.
- **`CheckRevision`'s** "gateway agent is not a root of the release" stays a block as it
  is in `ValidateSettings`; the ingress check is in addition.
- **The `latest` ingress** is written by the store when the app's first revision is
  published (`Publishing.PublishBuild`, `ReviseRelease`, `PublishDraft` alike: the
  catalog's own rule, not the caller's) and never deleted.
- **catalogtest** gains the `Ingresses` group and faults for every method; the `Routes`
  group goes.

## 6. The use cases, the API, the CLI, the client, the SDK

- **`CreateSession`**: `resolveRevision` becomes `resolveIngress` (§3.3's four steps);
  `CreateSessionCmd` gains `Ingress` and loses `Header`; `Gateway` is required with
  `Revision` on the explicit path; the fallback at `318-321` is deleted; the open asks
  the gateway's roles against the app's role map and the creator takes the role (§3.1 as
  amended; the app-level audience check at `:288` goes); the exposure is
  keyed by gateway id and admits the union of the gateway's roles' admits; the creator's
  grant targets the gateway's root; `EntryAgent` is
  the gateway's root; stamps `arbor.ingress` and `arbor.gateway`.
- **`PostToPartition`**: takes `Ingress` and `Gateway`; §3.5's refusal and delivery;
  `PartitionState` reports the running session's revision and its gateways so a caller
  can see why a post was refused.
- **`OpenSuccessor`** (`continueFrom`): the predecessor's two labels; given up as §3.7.
- **`FireSchedule`**: the settings entry's `ingress`; the arm-time check in the publish.
- **`AppStats`**: `by=ingress` beside `by=gateway`; the spend record carries both.
- **Routes** (`httpapi/server.go`): the two ingress paths of §3.3 (`sessions:create`;
  the partition get stays at `GET /v1/apps/{app}/partitions/{key}`); `POST
  /v1/apps/{app}/sessions` becomes the privileged explicit open; `GET
  /v1/admin/apps/{app}/ingress` (`admin:read`), `GET …/ingress/{name}`, `GET
  …/ingress/{name}/log`; writes go through the draft only (the CLI's `arbor ingress set`
  stages and publishes a one-change draft, as it does for a label today). Deleted:
  `…/routes`, `…/gateways/{name}/route`, the `x-arbor-revision` header.
- **CLI**: `arbor ingress list|get|log`; `arbor ingress set prod --revision
  12 | --label stable | --split r13=10,stable=90 [--gateways a,b] [--private]` (the
  label-moving form is `arbor label set`); `arbor session open --ingress --gateway`, `session send
  --partition --ingress --gateway`; `arbor stats --by ingress`; `admin route` deleted;
  `session open --revision` becomes the explicit open (operator token).
- **@arbor/client**: `OpenOptions.ingress` and `.gateway` (both default `latest` and the
  app's entry gateway, resolved by the node); `PartitionSendOptions` the same; the open
  and the partition send call the ingress paths; `SessionView.ingress`. The client still
  names only participant routes (`client_routes_test.go`).
- **SDK**: `bundle({ gateways })` declares the entrances (§3.1 as amended: name, actor,
  roles, kind, path, events, partition; `entry` is deleted; a role named only on a
  gateway is declared implicitly), `script/build/lint.go` checks the actor is a root and
  the roles exist, `Manifest.Gateways` carries them and the configuration's
  `gateway.{name}.*` defaults come from them; the configuration's `role.{role}` is the
  role map; the schedule setting's schema gains `ingress`. `types.ts`'s successor
  comment says "the same app, ingress and gateway". The two shipped apps (`apps/drafter`,
  `apps/evals`) declare their gateways and roles, and the settings the node publishes
  for them at boot carry the role map.
- **The evals host**: `Open` takes the gateway (§3.8); `TrialSpec.Gateway`.
- **arbortest**: `Open` goes through `latest` and the entry's gateway; `OpenAt(revision,
  gateway)` is the explicit path; `PutIngress` stages and publishes one.

## 7. The console

The Gateways tab becomes the **Ingress** tab, and the words are the model's:

- **The list**: each ingress as a row, "prod · fixed r12 · gateways: customer, townie ·
  public · 1,204 sessions / 24h", `latest` first and marked the system's.
- **An ingress**: the target editor (label, revision, or split with weights; the
  Picker's sources), the gateways it exposes (chips, from the union of its target
  revisions' gateways, a gateway missing from some target marked "r3 only"), public,
  note; every edit stages into the draft. Below it the **effective split per gateway**
  (§3.4) as the operator will see it, and the traffic for the window by revision and by
  gateway (the stats of §6), the two sides of a split as rows side by side. The log at
  the bottom: who moved it where, when.
- **The draft review** shows ingress changes by kind beside labels, configuration and
  code, and the blocks of §5 in the same red as today's.
- **The revision view** keeps its gateways section (admission as snapshotted) with one
  sentence: "which ingress serves this revision is on the Ingress tab", and lists the
  ingresses whose target can yield it.
- **New session** (the console's own open) names `latest` and the entry's gateway, and
  says so in the modal; the drafter and the creator keep their gateways and go through
  `latest`.
- **The session page** shows ingress and gateway beside the revision in the header; the
  sessions list can filter by either.

## 8. Renames and deletions

No aliases, no compatibility (`CLAUDE.md` "No backwards compatibility"); the play node
is rebuilt on a fresh database.

| From | To |
|---|---|
| `catalog.Route`, `GatewayRoute`, `Routes`, `catalog_route`, `catalog/route.go`, the three stores' `route.go`, catalogtest `Routes` | `catalog.Ingress`, `Ingresses`, `catalog_ingress`, `catalog_ingress_log` |
| `Draft.Routes`, `StageRoute`, `ChangeRoute`, `DiffRoutes`, review kind `route` | `Draft.Ingresses`, `StageIngress`, `ChangeIngress`, `DiffIngresses`, kind `ingress` |
| `catalog.RevisionHeader` (`x-arbor-revision`), `Canary`, `AllowAny`, `CreateSessionCmd.Header` | removed; a private ingress, or the explicit open |
| `GET/PUT/DELETE /v1/admin/apps/{app}/gateways/{name}/route`, `GET …/routes` | `GET /v1/admin/apps/{app}/ingress[/{name}[/log]]`; writes through the draft |
| `POST /v1/apps/{app}/sessions` (anyone with `sessions:create`, `gateway` and `revision` optional) | the privileged explicit open, `revision` and `gateway` required; participants use `POST /v1/apps/{app}/ingress/{ingress}/gateways/{gateway}/sessions` |
| `POST /v1/apps/{app}/partitions/{key}/messages` with body `gateway` | `POST /v1/apps/{app}/ingress/{ingress}/gateways/{gateway}/partitions/{key}/messages` |
| `arbor admin route …`, `arbor release --gateway/--split/--canary-*`, `session open --revision` (header) | `arbor ingress …`, `arbor ingress set …`, `session open --ingress --gateway`; `--revision` is the explicit open |
| the creation fallback to the entry root's gateway; "the post goes to the entry" | refusals: `not_found.gateway` naming the revision; `conflict.partition_gateway` |
| `arbor.gateway` alone | `arbor.ingress` and `arbor.gateway` |
| the Gateways tab | the Ingress tab |
| `schedule.<name>` settings without an ingress | `ingress` (default `latest`) |
| `AppSettings.Audiences`, `Gateway.Audiences`, `AdmitAudiences`, the principal-role shorthand in `RoleAdmits`, the app-level audience check at the open | the bundle's `gateways[].roles` and the configuration's `role.{role}` map (`{audience?, attrs?}` admits; `authenticated` reserved); the exposure and the anonymous rule derived |
| `Manifest.Entry`, `bundle({ entry })`, `entryRoot(m)` | `bundle({ gateways })`, `Manifest.Gateways`; the first declared gateway is the default |
| `Gateway.Roles map[role][]Admit` (per gateway) | `Gateway.Roles []string` (the roles served); the admits live once, under `role.{role}` |

Kept on purpose: the gateway's name and `ID()`, the outbound module's (session, gateway)
key, the kernel's Gateway binding and its name, `Session.EntryAgent` as a field, a
bundle grant's `audience:<name>` principal (until the overlay program).

## 9. Build order

Verification first, then two waves. Each task is one worktree, one agent, disjoint
files, the API shapes above as the contract; each gates fully and commits on its branch;
the main session stacks and gates once per wave. *Sequencing amended 2026-10-24:* Go
compiles the whole tree, so a store interface method or a deleted type cannot land ahead
of its users. Wave 1 is therefore **I1 and R1 in parallel** (R1 is the §3.1 amendment:
the bundle's gateway declarations and the role map, whose files are disjoint from the
catalog's), then **I2**, then **I3**; I1 only adds, I2 moves the use cases off the routes,
and I3 deletes `catalog.Route`, its stores, its suite and its tables once nothing names
them. Each task edits its own part of
`docs/model.md` and no other. Estimated at Opus rates: V0 about 300k; I1 400k; I2 600k;
I3 500k; I4 450k; I5 300k; about 2.5M in all (the role-map amendment of §3.1 added about
200k across I2, I3 and I4).

### V0. Verification (one task, before any build)

Owns `docs/2026-10-23-report-ingress-verification.md` and new `*_test.go` files only; changes no
production code. One test per assumption of §4 against today's code, named for the
assumption (`TestASessionIsNeverOpenedOnARevisionLackingItsGateway`, …). Red tests are
findings, recorded with the file and line of the cause; green tests stay as the
regression. It may find more than §4 lists (the successor's re-draw, the schedule's
gateway, the instanced root's entry); each new finding is a new row. Nothing is fixed
here.

### Wave 1 (I1 and R1 in parallel, then I2, then I3)

| # | Task | Owns | Deliverable |
|---|---|---|---|
| **I1** The catalog | `catalog/ingress.go`, `catalog/store/{memory,sqlite,postgres}/ingress.go`, both `schema.sql`, `catalog/draft.go`, `catalog/publish.go` (the `latest` ingress), `catalog/spend.go`, `catalog/catalogtest/{ingress,draft,spend}.go`, `catalog/catalog.go`; `catalog.Route` and `Draft.Routes` stay until I3 | §5: the record, its validation and `Pick`, the two tables and the log, the draft's `Ingresses` beside its `Routes`, the publish plan, the `latest` ingress written with the first revision, the spend's `ingress` column; the contract suite and its faults on all three stores |
| **R1** The declared gateways and the role map (§3.1 as amended) | `domain/manifest.go` (`Gateways`, `Entry` deleted), `domain/settings.go` (`Audiences` deleted on the app and the gateway, `Gateway.Roles []string`, `Roles map[string][]Admit` on the app, `EffectiveGateways`), `domain/admit.go`, `domain/identity.go` (the anonymous rule), `usecase/create_session.go` (the open rule at `:288`, the creator's role, the exposure's admits; not the ingress), `script/build/lint.go`, `script/tsgen`, `sdk/src/{types,bundle}.ts`, `apps/drafter`, `apps/evals` and the settings published at boot, the seeds, every fixture writing `audiences` or `entry`, `web/src` types and the gateway and settings forms (minimal: typecheck and the forms), `docs/model.md` §4.3 and §5.3, `docs/scripting.md`'s bundle options; closes V0's `TestAGatewayAdmitsWhomItsAudiencesAdmit` | the bundle declares its entrances and the configuration maps roles to identities; every test, seed and shipped app on the new shape; the gate green |
| **I2** The opens | `usecase/create_session.go`, `usecase/post_partition.go`, `usecase/successor.go`, `usecase/schedules.go`, `usecase/draft_checks.go`, `usecase/draft.go`, `usecase/app_stats.go`, `usecase/spend_record.go`, `usecase/routes.go` (delete), `domain/settings.go` (`LabelIngress`; `Audiences` deleted, `Gateway.Roles []string`, `role.{role}`), `domain/admit.go` (the combined admit, `authenticated`), `domain/manifest.go` (`Gateways`, `Entry` deleted), `domain/identity.go` (the anonymous rule derived), `domain/schedule.go`, `catalog/settings_schema.go` (the schedule's `ingress`), `module/evals/host.go`, `evals_module.go` (`Open` with the gateway), `module/evals/{run,judge,simulate}.go` (naming theirs), their tests | §3.3 to §3.8 and §6's use cases: `resolveIngress`, the per-gateway draw, the two stamps, the exposure by gateway id, the creator's grant, `EntryAgent` as the gateway's root, the partition post's refusal and delivery, the successor, the schedule's ingress, the publish blocks of §5, stats by ingress; the V0 tests turned green, one by one, each in its own commit naming the assumption. Builds against I1's interfaces (agreed in §5; stub the store behind the interface until I1 lands) |
| **I3** The edges | `httpapi/{server,handlers,partitions,ingress,draft,stats}.go` (delete `routes.go`), `cli/{ingress,release,session,stats,commands}.go` (delete `routes.go`), the seeds, `client/src/{types,client,wire,session}.ts` and `client/test`, `client_routes_test.go`, `client_e2e_test.go`, `client_partition_e2e_test.go`, `sdk/src/types.ts` and `sdk/src/bundle.ts` (`bundle({ gateways })`, `entry` deleted), `script/build/lint.go`, `script/tsgen`, `apps/drafter/app.ts`, `apps/evals/app.ts` and the settings published at boot, `apps/drafter/package.json` and `scenario_drafter_test.go` (bump together), `arbortest/arbortest.go` (`OpenAt`, `PutIngress`), `docs/2026-10-10-design-application.md` §6 and §9 | §6's routes, commands and client options; the access matrix of every new route; the CLI's one-change draft for `arbor release --ingress`; `TestTheCLICallsOnlyKnownRoutes` and `TestTheClientCallsOnlyParticipantRoutes` green; the client's e2e through the ingress path and the partition path |

### Wave 2 (after wave 1)

| # | Task | Owns | Deliverable |
|---|---|---|---|
| **I4** The console | `web/src/features/apps/ingress/*` (replaces `gateways/*`), `features/apps/draft/*` (the ingress kind), `features/apps/revisions/RevisionPage.tsx` (the sentence and the list), `features/apps/overview/*` (stats by ingress), `features/apps/NewAppSessionModal.tsx`, `features/session/*` (header, list filter), `infra/adminTypes.ts`, `infra/adminQueries.ts`, `ui/kit/pickerSources.ts`, `app/routes.ts`, their tests, `web/src/test/fixtures` via `web_fixtures_test.go` | §7; `ui_test`'s route literals green; the effective split per gateway computed in `logic.ts` from the ingress and its target revisions' gateways and held by a test |
| **I5** Docs, scenario, node | `docs/model.md` §2.1 (partition address, successor, schedules), §5.1 (the ingress, the tables, the session's revision rule), §6 (CLI), §7 (facets); `docs/core-model.md` glossary; `docs/scripting.md` (partitions, schedules, §2 and §4); `docs/2026-10-05-design-rollout.md` (a note at §4, §6, §7 pointing here); `docs/2026-10-04-design-resource.md` §6 and §7's gateway sentences; `docs/history.md` (why the ingress, why the draw is per gateway, why the entry root is not an address); `docs/tasks.md`; `CLAUDE.md`; `arbortest/routes_test.go` and `scenario_rollout_test.go` rewritten as the ingress scenario (two roots, two gateways, an ingress splitting r3 and r4 with `b` on r4 only, a partition post refused on r3 and delivered on r4, a successor rolling forward, stats by ingress); `telemetry` facet `session.ingress` | the docs say what is true; one end-to-end scenario holds the model; the play node is rebuilt on a fresh database and the owner's apps re-published |

### Integration (main session)

Stack I1 → I2 → I3, one gate, merge; then I4 and I5 in parallel, one gate each. After
I5, `docs/2026-10-23-report-ingress-verification.md` gets its closing table (each assumption, its test,
its commit), as `docs/2026-10-22-report-eval-verification.md` has.

### After the program (2026-10-24)

| # | Task | Owns | Deliverable |
|---|---|---|---|
| **I6** The path always names the gateway; a schedule names its own | `httpapi/{server,ingress,partitions}.go` (`sessions.open_default` and `partitions.post_default` deleted), `usecase/{create_session,post_partition,schedules,draft_checks,types}.go`, `domain/{schedule,gateway_decl,manifest,contract}.go`, `script/build/lint.go` (`schedules/no-gateway`, `schedules/unknown-gateway`), `script/tsgen/package.go` (the `Gateways` type), `client/src/{client,types}.ts`, `cli/{session,soak,run}.go` and `cli/soak`, `web/src` (the New session modal, the app page's open, the customer tile, the sessions page's open, `adminTypes.ts`), `arbortest/arbortest.go` (`FirstGateway`), `sdk/src/bundle.ts` with `apps/drafter/package.json` and `scenario_drafter_test.go` (0.1.7 → 0.1.8), every test calling the gateway-less paths, the docs' sentences | no route, use case, client, CLI or console call resolves a gateway the caller did not name: an ingress open or a partition post naming none is `req.invalid.params` (field `gateway`, code `required`), refused before any request by the client, the CLI and the console; the gateway-less paths are the API's 404 envelope; a schedule's declaration requires its gateway (the manifest's `required`, the lint's two rules, the SDK's type), with no first-declared fallback anywhere a schedule fires or is checked |

## 10. Not in this brief

- **Routing by caller attribute or by partition** (an `Ingress.Target.Kind` to add; the
  shape allows it; nothing needs it yet).
- **A hostname or path per ingress** (the app's own front end mounts the path today;
  `Gateway.Path` stays display). An ingress that is itself an HTTP surface on the node,
  with its own host, is a deployment question for later.
- **The observing A/B run** (`docs/2026-10-21-design-eval.md` E7): an evals run over an ingress's
  closed sessions by revision; specified with E7 now that the ingress exists to name.
- **Renaming the kernel's Gateway binding** to avoid the word's double use: the two
  coincide per root and the kernel's word is in the stored procedures; left alone.
- **Instanced roots as gateway targets with their own ingress rules**: an instance is
  reached through its singleton root's gateway as today.
- **Approvals on an ingress move** (a second operator): the draft's approver fields
  exist; not built.

## 11. Decisions taken here, for the owner to overturn

- The address carries the ingress and the gateway in the path, not the body, because
  the owner wants the URL to name the thing a client is bound to.
- `latest` is a public system ingress on every app, so the dev path needs no step.
- An ingress exposes gateways by id; empty means all.
- The draw is per gateway, renormalized; a split's dead weight is a warning, not a
  block.
- The explicit open stays on `POST /v1/apps/{app}/sessions`, privileged, both fields
  required; participants never use it.
- `Session.EntryAgent` keeps its name and becomes the gateway's root everywhere.
- (2026-10-23) The gateways are the bundle's declarations and the role map is the
  configuration's, once per app, as a list of admits rather than an expression;
  `authenticated` is a reserved audience; the bundle's `audience:` grant principal waits
  for the overlay program.
- (2026-10-24) The path always names the gateway; I3's gateway-less routes removed, the
  gateway required on the ingress path in the use cases, the client, the CLI and the
  console; a schedule names its gateway (I6).
- (2026-10-24) A session opened through an instanced root's gateway has `EntryAgent` ""
  until an instance exists (a name is no agent id; the Postgres outcome on close
  references `agent (id)`) (I2).
- (2026-10-24) The explicit open requires its gateway only when the revision's bundle
  declares gateways; one that declares none has none to name (I2).
