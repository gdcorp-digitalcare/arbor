# The console's views: what its pages ask of the runtime

**Design · built 2026-11-09 · written by the owner with Claude sessions.**

**Status: handed to the runtime side 2026-11-08; served 2026-11-09 in three passes, fixed
2026-11-10 (the console agent's fifteen rows: `docs/console-handoff.md` "Console views, the fix
pass").** Served:
the session's `view/overview`, `view/topology`, `view/topology/actors/{name}`, `view/ledger`,
`view/ledger/{step}` (the step's drawer, 2026-11-10),
`view/chat`, `view/diagnostics` (and `view/diagnostics/turns/{trace_id}`) and `view/quality`;
the environment's `views/home`, `views/attention`, `views/apps`, `views/nodes`, `views/spend`
and `views/settings`; the app's `view/overview`, `view/sessions`, `view/deployments`,
`view/spend`, `view/revisions`, `view/compare` and `view/settings`; the catalog views
(`view/configuration`, `view/drift`, `view/capabilities`, `view/releases`,
`view/release-tree`, `view/release-diff`, now with `as_of`); and the quality module's (§4.1),
with the evals matrix's cell (`view/quality/evals/{eval}/grades`); every view carries `env`
(the catalog's and the quality module's since 2026-11-10). Still asks: the step drawer's
`/trace` (a turn's trace is `view/diagnostics/turns/{trace_id}`), a revision's own page beyond `view/configuration`
(`view/revisions/{rN}` as §4 lists it), and the fields each served view leaves out (the
handoff's "Left out" list). The served shapes, field by field, are in
`docs/console-handoff.md` "Console views, third pass" and "Console views of 2026-11-09";
where the console's mocks (`web/src/design/data/*Views.ts` on `design-kit`)
name a thing otherwise, main's name won (snake_case on the wire; `forked_from` for
`replayOf`, `end_reason` for `reason`, `cap_lines` for `spend.caps`, `epoch` for a turn's
number, `role` for a participant's seat, `external_id` for a session's label, `serving ·
unpublished` for an app's state, `up · stale` for a node's), the tables there list every
one, and a sentence the mocks carry (`what`, `head`, `detail`, `doing`) comes as the
structure it is written from. The companion of
`docs/console-handoff.md`, in the other direction: that file records what the runtime
changed under the console; this one records what the console's agreed pages need from
the runtime. The pages are designed in `docs/2026-11-07-design-console-pages.md` (on the `design-kit`
branch; one six-line card per page, every card stamped by the owner); this document is
self-contained so that whoever builds the views need not read the cards.

A page reads **one projection made for it**, a *view*, never the raw routes one by one:
`GET /v1/admin/views/{view}` for an environment's, or a `view/{page}` segment under the
entity (`/v1/admin/apps/{app}/view/quality`, `/v1/apps/{app}/sessions/{id}/view/overview`). The
console does not compose a page from five calls; where a view below says "one call",
that is the ask. Views are read-only; the verbs a page carries are the existing routes
and are named where they matter.

## 1. Conventions every view follows

- **One call per page** (its above-the-fold and its dominant element); a page's
  below-the-fold may be a second, paged call.
- **Lists page** with `limit` and `after`, answering `next`, as the CLI's lists do.
- **Cost on everything** that cost money: a session, a step, a grade, a run, a
  monitor's week, an arm; in micro-dollars as the meter keeps them.
- **Windows** are `24h · 72h · 7d · 14h · 1m` (the environment's Spend page's five), and a
  windowed number comes with the **prior equal span** (7d brings days 8–14) so the
  console draws a change without computing one.
- **A mean comes with its count** (`{mean, n}`), never alone; the console greys a mean
  below a readable `n`.
- **Tallies, not sorting**: a list is in its natural order (newest first, the declared
  order) and trouble is a count beside it; a view never reorders by severity.
- **Plain-words sources**: where a page renders a sentence from structure (an eval's
  matcher, a monitor's policy, a role map), the view gives the structure; the console
  writes the sentence.
- The error envelope and the facets are the API's (`docs/model.md` §4, §9).

## 2. Words: the console's and the API's

One word per thing, matching the CLI, with three deliberate exceptions:

| Console | API and CLI | Why |
|---|---|---|
| **Quality** (the app's section) | `arbor quality …` | the same word; the section holds evals, monitors, experiments, benchmarks, probes |
| **confirmation cases**, **Confirm** | `holdout` | the console's plainer words for the held-back share of an experiment's cases and the verb that grades them |
| **Environment** (the instance) | `fleet` in code and routes; `--env` in the CLI | the instance is the environment; the code's `fleet` is to be renamed; "fleet" never appears in the console |
| **what this environment supplies the app** (the app's Settings) | the per-app settings document of kind `environment` | the document kind collides with the instance's name; the console never names the kind |
| **candidate**, **replay**, **benchmark**, **run**, **grade** | the same | `docs/2026-11-08-design-eval-v2.md` |

## 3. The environment's views

| View | Page | Carries |
|---|---|---|
| `views/home` | Home (the hub) | per job entry its live number: apps; live sessions; **needs me** (held calls + failed + parked, across apps); spend today with its change; error rate; steps per second (the steps counter exists: `arbor.meter.steps` counts every committed step, beside `arbor.runtime.turns`; the served view reads the steps from the store); whether the environment is **new** (no app yet) |
| `views/home` (added by the page, 2026-11-09) | Home (the Overview) | the console's additions (web/src/design/data/envViews.ts): `asOf`; the head: the environment's name, the **version** the nodes run, its **health** (healthy, degraded: a node quiet or lost, a store unreachable), the **stores** (kind, backend, reachable), the oldest running node's start (*up 4d 2h*); **per app** its state, live sessions, needs-me count (the sessions' items), spend today and the default ingress → revision; live sessions and how many opened today; **needs me** across apps, each item as the app's view gives it plus its app; spend today **by the hour** across apps with yesterday's to the same hour; turns today and how many failed; steps today and steps/s (`arbor.meter.steps`); the **nodes** (id, state, version, sessions, last seen); the **recent** publishes and ingress moves across apps (app, publish or deploy, ingress, revision, release, when, who) |
| `views/attention` (added 2026-11-09) | Home (Needs me) | the failures that belong to **no session**, oldest first, each `{kind, app?, what, since, count?, routes.open}` (`what` in plain words, `routes.open` the console page that owns it): **webhook**, deliveries dead-lettered to an ingress's outbound target (the outbound module: `outbound_cursor.dead_letters`, `outbound_attempt`), to the app's Deployments; **schedule**, a schedule failing tick after tick (the schedules module: `schedules_run`'s last outcome and attempts, `schedules_firing`), to the app's Settings; **provider**, a model provider's circuit breaker open (the model gateway's breaker, `arbor.breaker.transitions`), to the provider's page under Settings; **node**, a warning a node raises about itself (`NodeReflection.Warnings`: `dev_secret`), to Nodes; **store**, a store the nodes cannot reach (coordination, ephemeral, artifact), to Nodes |
| `views/apps` | Apps | per app: the sheet's first line, `latest → rN`, the ingress kinds, open sessions, steps/s, spend today, a hazard tally (held, failed, parked); search over the last ten |
| `views/apps` (added by the page, 2026-11-09) | Apps | the console's additions (web/src/design/data/envViews.ts `EnvAppsView`): `asOf` and the environment's **head** (name, health, version); per app, by name (the page never reorders it for trouble), its **state** (serving, paused), what is live with the release and **who published it when**, the **last deploy** (ingress, revision, when, who), **every ingress** with its kind, whether it is public and the revision it resolves to now, the **roots** the live release declares with each one's kind and whether it is instanced (the row's kind marks), sessions opened today, **turns today and how many failed** (the row's error rate), and the tally split by kind with the failures outside sessions that name it (**webhook**, **schedule**, from `views/attention`); `app` for one app, whose row then carries its **items** (the sessions' needs-me items as the app's view gives them, and its attention items): the row's drawer |
| `views/spend` | Spend | spend by app over each window and its prior span; the totals strip (five windows with their change); burn rate per hour and the month projected against last month; spend by provider and model |
| `views/spend` and an app's `view/spend` (added by the pages, 2026-11-09) | Spend, the app's Spend | the console's additions (web/src/design/data/spendViews.ts): `asOf` and the head's names; the **window** a query parameter (`24h`, `72h`, `7d`, `14d`, `1m`), the strip carrying all five and the chart and tables the chosen one; the chart's **buckets** (an hour for 24h, three for 72h, six for 7d, twelve for 14d, a day for 1m, counted from the operator's midnight, the last still filling), each series with its prior span's buckets for the ghost and a **lane** (the identity colour the kit gives an actor, a fixed one per app and model); the burn rate as **per hour** over the last three whole hours, the month so far, projected at the last seven days' daily mean, and last month whole; the calls in the window **no price sheet priced** (`arbor.llm.unpriced`), since the figures understate while any; on the app's, the **cut** a query parameter too, the cut's rows largest first with tokens in and out and calls, the **model and tool money** (`model_micros`, `tool_micros`) and the **tools** (calls, spend); the **limits** as latest's revision pins them (`app.budget.*`, `app.steps.*`, `app.caps` and `actor.*.caps` as lines: counter, scope, actor, at, action, the key that sets it), so the caps block reads them in words and sends a change to the draft; the cap hits per line; per costly session whether it is **live** and whether a cap ended or parked it |
| `views/nodes` | Nodes | the nodes with their state, lease, load; per node the process metrics (`arbor.process.*`, `arbor.node.storage_bytes`) as series; the node's **runtime events tail** (`nodes/{id}/events`: poll, claim, held, turn_start/final, hibernate, lease_lost, evicted, sweep, pump, node_start/stop), never merged with anything else, there is no audit history |
| `views/nodes` (added by the page, 2026-11-09) | Nodes | the console's additions (web/src/design/data/envViews.ts `EnvNodesView`): `asOf` and the environment's **head**; per node (`NodeReflection` with `usecase.NodeStatus`'s `Stale` and `Storage`) its state (up, quiet: `Stale`, lost: its leases taken), version with commit, build time and platform, hostname, started, seen, the **residents by state** (in a turn, idle, held), sessions, the **placements** its residents' sessions are in, **steps/s on this node** (`arbor.meter.steps` by `node.id`), the process now (CPU as a share of a core, RSS, goroutines) and over its **last twelve reflections**, storage with the bytes absent where unmeasured, **each store as it reaches it** (ok, unknown, unreachable with since), its **warnings** (`Warnings`: code and reason), **leases lost** in the last hour; the **stores** once each (kind, backend, the address with its credential redacted, health and since, size where measured); the **placements** (name, the store it lives in, live sessions, which placer, the apps whose sessions are there: the placer is a function, so the view states what it saw, never a rule); the events of every node **merged**, newest first, each tagged by node (the card's below the fold) |
| `views/settings` | Settings (the table of contents) | the sections with counts: providers (configured, with health), access (`--operator-audiences`, `--audience-scopes`, the directory's identities and invites when the built-in issuer is on), tunables, the price sheet and reference |
| `views/settings` (added by the page, 2026-11-09, `2026-11-09-proposal-console-model.md` §2.17, §3.13–3.15, §4) | Settings | the console's additions (web/src/design/data/settingsViews.ts `EnvSettingsView`): `asOf` and the environment's **head**; **where the configuration came from** (the `--settings` file the nodes booted with and the oldest boot; the newest admin put across providers, the price sheet and tunables: when, who, what); per provider its API, the endpoint's **host** and a base URL that is a reference as the reference, the **credential as its reference** (`secret:<ref>`, `${NAME}`) or `[redacted]`, the headers' names only, the models with `offered`, reasoning and note, the listing and when, and its **breaker** (open with since: the `views/attention` provider item's source); the **price sheet resolved per model** (per million, and whether the sheet, the built-in sheet, the provider record's own price or nothing prices it: *unpriced*); per audience its scopes, whether it is an operator and whether the row is a default, an `--audience-scopes` row or reserved; the authenticator chain; identities with their first sign-in (`RedeemedAt`: no later sign-in is kept) and revocation; pending **invites with `expiresAt`**; per tunable its type, value, default, description, live or boot-only, who set it and when, and its **drift by node** (`NodeReflection.Config` against the set value); the reference's modules (resource or host, the operator's), features, `--http-allow` and the schema's key count |

## 4. An app's views

| View | Page | Carries |
|---|---|---|
| `view/overview` | Overview | the sheet (`sheet.md`) and the app's numbers: live sessions, needs me, spend today |
| `view/overview` (added by the page, 2026-11-08) | Overview | `asOf`; the head: the app's **state** (serving, paused), the default ingress with the revision and release it resolves to and **who published it when**, the counts of revisions and releases, the first publish; the **live sessions**' first page, most recent first (label, id, state, how many items wait in it, participants' count, spent, last activity) with the count and how many opened today; **needs me** across the sessions, each item as the session's view gives it plus the session's id and label; spend today **by the hour** with yesterday's to the same hour; turns today and how many failed; steps today and steps/s; the ingresses (name, kind, target, public) and the exposed roots, for *Open a session*; the ingresses' **recent changes** (ingress, revision, release, when, who); the **draft**'s change count, who staged it and when |
| `view/sessions` | Sessions | the list filtered (state, partition, revision, label, time range, text) and paged; the **state counts** for the chips (running, waiting on a human, parked, done, closed, archived); archived rows included when asked |
| `view/sessions` (added by the page, 2026-11-09, `2026-11-09-proposal-console-model.md` §2.1, §2.2) | Sessions | the console's additions (web/src/design/data/sessionsViews.ts): `asOf`; the head (the app's name, state, the default ingress → revision, the **retention**: days to archive and to purge, from `app.retention`; when the oldest session opened); the states **derived and named** (running, idle: no step in the live window, waiting: a held call on a human, parked: a parked root, closed, archived), counted under every other filter so a chip says what choosing it gives, and the **needs-me** count; per row the caller's **external id** (`external_id`, matched by the text with the label and an id prefix), the **kind** (live or replay, replays left out unless `replays` is asked for; a replay's `replayOf`), the **outcome** once closed (status, end reason, summary), the partition, the ingress and the exposed **root** it addresses, revision and release, placement (with the environment's **placement count**, so the column shows only past one), spent and cap, **steps**, opened, last activity, closed and **archived at**, the participants' count and the three most recently active (the row's marks), and its **needs-me items** as the session's view gives them (the row's drawer: the session Overview's above the fold, its verbs); the **facets** for the filter bar (ingresses, revisions, partitions); filters by `outcome` and `openedWithin` (24h, 7d, 30d); `id` for one session whatever the filters say (the drawer's read); `total` across pages; **`opened`**, the matched sessions counted by when they opened in step-aligned buckets (A7, `console-handoff.md`) |
| `view/deployments` | Deployments | per ingress: name, note, kind (`http`, `a2a`), public or private, the **target drawn** (a label, a revision, or a split with weights) and what it resolves to now; **configured vs observed** split, the observed share from telemetry (`session.ingress` × `bundle.revision` facets over the window); sessions through it, steps/s, created and last changed; the ingress's log |
| `view/deployments` (added by the page, 2026-11-09, `2026-11-09-proposal-console-model.md` §3.8, §2.12, §5) | Deployments | the console's additions (web/src/design/data/deploymentsViews.ts): `asOf`; the head (the app's name, state, the default ingress → revision, how many revisions); the **window** the observed shares are read over; per ingress whether it is the **system's** `latest`, the target as **routes** (the label it follows, the revision it gives now and that revision's **release**; on a split each route's weight and observed share), **created** (the log's first move) and **moved** (the newest: when, who, from, to; for a label target the label's move, its author taken from the publish), the **draft's pending move** for it (to, who staged it, when), the **entrances** it exposes (each root with its kind, whether instanced, and the roles it serves; `all` when it exposes every root) and the app's **role map** as structure (role → admits), its **outbound target** (name, host, dead letters across sessions and since when: the `views/attention` webhook item's source, which routes here), per ingress **opened today** beside open now and steps/s, and the **schedules** armed through it (spec in UTC, root, paused, next tick, last firing and its outcome and error, the failing streak) |
| `view/revisions` | Revisions | the revisions newest first: number, release, who, when, note, labels, serving ingresses, pinned sessions (and how many still running), the **change counts** against the previous (keys added, removed, changed; release bumped and how many files), the **benchmark profile** (green · yellow · red · not run, from §5); the **draft** (what it holds, who staged it, warnings and blocks, the experiment and candidate when staged by promote) or none; the **unpublished releases** |
| `view/revisions/{rN}` (and `/draft`) | the revision's page | the head; the **configuration tree**: every key with `default · override · effective`, its **home** (environment or not), its type and schema node, the **diff against the previous revision** on each row; for the draft the pending value; `prompt.<id>` values with the prompt's text; `role.*` grouped as access |
| `view/revisions/compare?a=rN&b=rM` | Compare | the full diff of two revisions: configuration key by key, and the file diff when the releases differ |
| `view/revisions/releases` | Releases | every release: version, when, who, build hash, the SDK built against, the **revisions pinning it** (none: unpublished), the change against the previous release in counts |
| `view/revisions/releases/{v}` | the release | the manifest's declarations (actors and definitions, tools, `uses`, schedules, label schema, exposure); the **file tree with source**; the **file diff** against the previous release |
| `view/revisions` and its children (added by the pages, 2026-11-09) | Revisions, the revision, Compare, Releases | the console's additions (web/src/design/data/revisionsViews.ts): `asOf` and the app's name and environment on each; the draft's **next number** (*Publish as r3*), and **per staged key who staged it, when, and through what** (`settings set`, `release`, an experiment's promote with its experiment and candidate): the catalog's draft keeps one `UpdatedBy` for the whole document; per revision the **warning count** it was published with (`Revision.Requirements`); the **keys** the search over keys suggests (the draft's, or latest's); on the revision's page per key its **type**, its **home**, the document its effective value comes from (default, environment, override) and the **default** beside an overriding value, the schema's **description**, the parent's removed keys as rows; the **roles the release declares** beside the role map; the `prompt.<id>` keys' **texts**, version, by, when and, for a tag, the version the tag names now; the app's release count; per release its **artifact size**, what it **declares** in a line (roots, schedules, `uses`) and whether its **contract changed**; on the release's page the manifest (actors with kind, model role and tools; roles; `uses`; schedules and what each posts; labels; exposed roots; endpoints; host imports) and the files with each one's change against the previous release (added, changed, removed, lines + and −) and its source |
| `view/settings` | Settings | the **environment document** for the app in groups: models (`model.<role>`, `actor.*.model`, with the provider), endpoints (`http.*` with credentials as `${NAME}` or `[redacted]`), **capabilities** (each `uses` the release declares marked granted or refused by `capability.*`), schedules (spec, next tick, last firing, paused), policy (`app.tools`, placement); per key *set by* (boot `--settings`, a put, a pause) and *since*; the **drift**: the keys whose effective value differs from what `latest` pinned |
| `view/settings` (added by the page, 2026-11-09, `2026-11-09-proposal-console-model.md` §2.17, §3.9, §5) | Settings (the app's) | the console's additions (web/src/design/data/settingsViews.ts `AppSettingsView`): `asOf`; the head (name, environment, state, the default ingress → revision); **latest** (the revision, when and by whom it was published: the drift's other side); the **document's version** and its last put (`SettingsDoc.Version`, `UpdatedAt`, `UpdatedBy`); per key its type, value (a credential as its reference), **what latest pinned** (absent: not pinned), the deploy's default where one exists, set by and since, the schema's sentence; per module **declared** (the release's `uses` and `arbor:*` imports) and **granted** (`capability.*`), with the hosts, scopes and apps a grant permits, the granted-but-undeclared ones included; per schedule its spec, the **ingress and root** it posts through, overlap, paused, next tick, last firing and outcome and error, the failing streak; **placement** (the placer and where, read-only); the pause and resume routes |
| `view/spend` | Spend (the app's) | spend over each window and its prior span **by cut**: actor (definition), model, revision, ingress, partition, **quality component** (monitors, experiment runs, confirmations, benchmark runs, probes); the strip and projection scoped to the app; **unit economics**: cost per session (median, p95) and per turn with their change; **cap hits** in the window; the **top sessions** by cost with revision, actor count, steps and a cost-per-step series; tokens in and out and calls beside each cut |

### 4.1 Quality

The model is `docs/2026-11-08-design-eval-v2.md`; the words are its. Items marked **(handed)**
were given to the evals agent in the session of 2026-11-08 and are repeated here so
one document holds them.

| View | Page | Carries |
|---|---|---|
| `view/quality` | Quality (the hub) | the **quality events** (handed): one list across components, each item its component, a one-sentence text and the id to link: an eval below threshold on a live revision (readable n only); a monitor clipped today, due pile growing, or off with dependents; an experiment's run finished, confirmed, or failed; a benchmark red on the newest revision; a long probe finished. The **component counts**: evals (count; failing on live revisions), monitors (on; graded this week; clipped), experiments (open; awaiting a run; ready), benchmarks (the newest revision's profile), probes (recent). **Quality spend by component** for the window with its prior span |
| `view/quality/evals` | Evals (the matrix) | evals × **live revisions** (those active ingresses target, each with its ingress names): per cell `{mean, n}` from monitors' grades over the window, the eval's threshold and readable `n`, tier (failing, not run: no monitor runs it, passing); a marker when an experiment is open on the eval |
| `view/quality/evals/{eval}` | the eval | the eval's structure for the plain-words rendering (matcher: when, window, context, once; checks; judge and its named scores; the grade rule; threshold; readable n); the **trend**: `{mean, n}` per live revision per bucket over the window, with **version change ticks**; the **measures** the same way; spend this week; **who uses it**: the monitors running it (on, sample, trigger) and the open experiments deciding by it; recent grades (session, revision, slice, grade, measures, cost); the versions with their diffs. **Find matches** is the module's route (handed): `POST …/evals/{eval}/matches` with the prefilter's bounds and a limit, paged hits of session, slice and preview |
| `view/quality/monitors` | Monitors | per monitor: the policy's structure (filter, sample rate, ceiling per hour, evals, trigger) for the sentence; on or off; this week's **matched · graded · clipped · due · spend**; the **evals run by no monitor** (handed) |
| `view/quality/monitors/{id}` | the monitor | the policy; **per day over 7 or 30 days**: matched, graded, clipped, due (handed: sample *after* match so these are countable), spend; per eval its `{mean, n}` this week; the **due list** (session, eval, due at, the reason: after, quiet since, at close) (handed); recent grades |
| `view/quality/experiments` | Experiments | per experiment: the question, base, current candidate (number, keys changed, dropped count), case count, the latest run's verdict (better on k of n deciding evals, mean delta), confirmed or not, cost; open and concluded |
| `view/quality/experiments/{id}` | the experiment | the **summary** (handed): the latest run's grid per deciding eval × arm (`{mean, n}`, delta vs the base, cost per arm, measures), the **eval versions** each run used, flagged when runs differ; the **confirmation** block (holdout grades) apart, empty until confirmed; the **lineage**: per deciding eval, per run, the best candidate's mean; the candidates strip; the gather (an eval's matcher + bounds; last run; new matches since); the run history |
| `view/quality/experiments/{id}/candidates` | Candidates | every candidate: number, keys changed (minified), the runs it was in, best delta, status (proposed, run, dropped, promoted); restore from dropped (handed) |
| `view/quality/experiments/{id}/cases` | Cases | the experiment's cases (when, session, slice, found by, tuning or confirmation, regression check); the gather's **new matches** not yet kept or skipped (handed: skip remembered) |
| `view/quality/benchmarks` | Benchmarks (the heat map) | benchmarks × the last N revisions (handed): per cell the **score** (one scalar), its **band** (green, yellow, red against the benchmark's two bands), run state (not run, running, done); the newest revision's profile; the serving revision marked |
| `view/quality/benchmarks/{id}` | the benchmark | the note, the bands, the cases (tuning, confirmation, regression checks), where the cases came from; the **history by revision**: the score and, per eval that fired, `{mean, n}` and cost; the runs |
| `view/quality` and its first children (added by the pages, 2026-11-09) | Quality, Evals, the eval, Monitors, the monitor | the console's additions (web/src/design/data/qualityViews.ts): `asOf` and the app's **head** (name, environment, state, the default ingress → revision) on each; on the hub, each quality event's **kind**, **tone** (bad, warn, note) and the link's words, every live grade this week and last as `{mean, n}`, and today's monitor spend; on the matrix, per row the eval's **version**, its *when* as structure with *once* (the row's `when lookup_order is called`), whether a **judge** grades it, **cost per grade** and the week's spend, how many monitors that are on run it; the cell's grades as their own read, `view/quality/evals/{eval}/grades?revision=&window=` (the cell's drawer: `{mean, n}`, the line, the newest grades); per grade the **checks** passed and the names of those that failed, and **partial** when its window could not close under the trigger; on the eval, who wrote the current version and when, the **benchmarks** whose cases it fires on; on a monitor, who turned it on or off and when (`toggled`), the **days this week it was clipped**, today's spend and its newest grade, its days since it began (up to 30) |
| `view/quality/runs/{run}` | the run (an experiment's or a benchmark's) | the grid: the owner's cases × arms (the baseline first), per cell the replay's grades (one per eval that fired) and **didn't fire** (handed); the footer by owner (the ranking and cost per arm; the score per arm against the bands); the head (owner, arms, who, progress, eval versions) |
| `view/quality/runs/{run}/{case}/{arm}` | the cell | the two transcripts (the arm's; the baseline's, and the original when the case came from a session), the **first divergence**; the grades under them with each check's expected and seen, the judge's scores and reasoning, the eval version; the step-by-step diff of the committed slots |
| `view/quality/probes` | Probes | per probe: who, when, the session and step, the change (minified), cost, what was kept (a case, an experiment, nothing); a probe's page is a cell with the left column fixed to the original; **probes are graded** by every eval that fires (handed) |
| the offline views (added by the pages, 2026-11-09) | Experiments, the experiment (and its Candidates and Cases), Benchmarks, the benchmark, Probes, the run, the cell | the console's additions (web/src/design/data/qualityViews.ts): `asOf` and the app's **head** on each list and page; on an experiment its **stage** (awaiting a run, a run to read, ready, concluded: one word for the list's totals and the hub's events, from its candidates and runs), who opened it and when, the newest live candidate with its **key count**, live and dropped counts, the cases as **tuning · confirmation**, the latest run's verdict (best candidate, weighted delta, better on k of n, cost), **confirmed** (when, and green or not), its spend so far; the author's **note**; the gather as **structure** (the eval, its *when*, the bounds: days, revisions, ingresses, labels; last gathered; new matches since); per deciding eval its **weight**, threshold and readable `n`; the objective's **cost weight**; per candidate who, when, its note, the **overlay as keys** (`from → to`), the runs it was in and its best delta; the scorecard's measures per cell; the lineage's best candidate per run named; the gather's **new matches** (session, slice, when, the grade); per case its **number** within its owner, **role**, **regression check**, the origin's revision, who kept it and when, **found by** (a grade with its eval and scalar, or a probe), **copied from** (another owner), the slice in one line, the evals that match it, and its **transcript lines** around the window (the prefix's last steps, the original outcome; the drawer's); per run its **number**, **kind** (run or confirm), arms with the baseline first, progress, cost, the eval versions and whether they **changed** from the owner's run before, the verdict or the score per arm; per run cell the replay's grades with each one's **reasoning** in a sentence, the evals that **didn't fire**, its cost; the cell's three columns (baseline, arm, original) around the **first divergence**; on a benchmark its bands, case count, who made it and when, **runs on every new revision**, per revision the serving ingresses, score and band, per eval `{mean, n}`, cost and the run; on Probes the **owners** a case may be kept into, and per probe its status, revision, the **outcome in a sentence** and its grades |

## 5. A session's views

| View | Page | Carries |
|---|---|---|
| `view/overview` | Overview | `asOf` (the read's time, which every relative time on the page is counted from) and the head with the environment's name (for the breadcrumb); the **status block**: spent and cap with the spend-so-far series; steps and the current turn; opened, elapsed, last activity; **needs me**: each held call (actor, call, arguments, since, who may answer; the answer routes; the client tool's declared **schema** for its answer, so the console's JSON editor validates before sending), each failed actor (reason, step), each park (reason; the unpark and caps routes); errors in the window; **participants** (identity, audience, seat, joined, last active (their last message or call), active (within the session's live window)); the pinned facts (app, release, revision, ingress, partition and mode, placement); **labels**; *graded by N evals*; the **mini topology**: each actor with state, spend, first step (the step it was spawned at; none: unknown), kind (actor, agent, relay or a2a) and whether it is instanced (declared with instances, one per key), last step; the recent activity tail; memory and documents as counts |
| `view/topology` | Topology | the tree: roots and children, the **edges** (children; `@root:<def>` peer bindings; subscriptions); per actor its state, current turn or what it waits on, own and inclusive spend, calls, tokens, last step and when; the console's additions (web/src/design/data/topologyViews.ts): the session's head (name, id, state, and the fact line's app, revision, release, ingress, partition, placement, opened and elapsed) and its labels, spent and cap and its step count, so the child page draws the session's full head, the Stand and the tree's totals without the overview; per actor its kind and whether it is instanced, its needs-me kind (held, failed, park), its step count, its inbox (waiting) and outbox (sent) counts, and its last five steps (step, time, what, cost) for the tree's drawer; for the graph, the entry (the root the ingress addresses, and the ingress's name) and the flows (one direction a row, an actor or the outside to an actor or the outside: messages, messages a minute, by kind), its live overlay |
| `view/overview` (added 2026-11-09, `2026-11-09-proposal-console-model.md` §2.5) | Overview | a held call's **deadline** (`expiresAt`, from `heldJSON`'s `expires_at`): *expires in 4m* on its row, in the warn ink under ten minutes |
| `view/overview` (added 2026-11-09, `2026-11-09-proposal-console-model.md` §2.5) | Overview | a held call's **prompt** (the tool's own words, `heldJSON`'s `prompt`): the row's second line in place of its arguments, and above the arguments in the answer drawer |
| `view/overview` (added 2026-11-09, `2026-11-09-proposal-console-model.md` §2.5) | Overview | a held call's **recipient** (`to`, `heldJSON`'s `to` in words: *role gm*, *participant p1*, *the operators*): *asked of …* on its row |
| `view/overview` (added 2026-11-09, `2026-11-09-proposal-console-model.md` §2.2) | Overview, Topology (the head) | the session's **outcome** once closed (`outcome`: status succeeded, failed, cancelled or closed; the end reason; the root's summary; null while open): the head's state word and a quiet line under the fact line |
| `view/overview` (added 2026-11-09, `2026-11-09-proposal-console-model.md` §2.1) | Overview, Topology (the head) | the session's **kind** (`kind`: live or replay) and a replay's origin (`replayOf`: session and step): a quiet *replay: of 0ee431f0@20* tag after the state, and *replay of <id>* first in the fact line |
| `view/overview` (added 2026-11-09, `2026-11-09-proposal-console-model.md` §2.16) | Overview | the budget's **mode** (`spend.mode`: normal, conserve, wrap_up, exhausted) and **on exhausted** (`spend.onExhausted`: finish or refuse): the spend card's foot line when not normal |
| `view/overview` (added 2026-11-09, `2026-11-09-proposal-console-model.md` §2.15) | Overview | every **cap** (`spend.caps`: money, steps, an actor's or subtree's, each with its limit, use, soft and wrap-up lines): the spend card's *of …* is the nearest by share used, the money cap in its tooltip when another is nearer |
| `view/overview`, `view/topology` (added 2026-11-09, `2026-11-09-proposal-console-model.md` §2.3, §2.6) | Overview, Topology | an actor's **retry** (`retry`: due at, attempt, of, exhausted, reason): *Retrying 2 of 5 · in 12s* as its state (the tree, the mini topology, the graph, the drawer); exhausted, *Retries exhausted*, and a failed item in needs me |
| `view/overview`, `view/topology` (added 2026-11-09, `2026-11-09-proposal-console-model.md` §2.4) | Overview, Topology | what the agent **says** of itself (`says`: status, summary, phase, the children it waits on, its inbox's refusals): the status line under the state (the tree, the mini topology, the graph), all of it in the drawer's Says block |
| `view/topology/actors/{name}` | the actor | its definition, current state, inbox by kind, bindings, its own ledger (its steps with costs), its working memory, its spend; the held call it holds |
| `view/topology/actors/{name}` (added by the page, 2026-11-09, `2026-11-09-proposal-console-model.md` §2.3–2.6, §2.8, §2.14–2.16) | the actor | the console's additions (web/src/design/data/topologyViews.ts `SessionActorView`): the session's head, labels and step count (the head and the Stand, as `view/topology`); the actor **as the tree's row** reads it (`view/topology`'s per-actor fields, so the Topology's drawer and the page read one shape); its **id** and **definition urn**; the step that **spawned** it and when; its **turns** and **failed turns** (`TurnCount`, `FailedTurns`); its **needs-me items** as the overview gives them (the held call whole: prompt, deadline, arguments, schema; a failure; a park with its routes); its **spend series** (its own after each of its steps), its **own caps** (`Agent.Caps`: actor and subtree, each with its use and its soft and wrap-up lines), the session's money cap and the budget's mode and on-exhausted; its **inbox** messages waiting (seq, kind, sender or speaker, written, and `dueAt` where `DeliverAt` is later than now, so due and scheduled are told apart), the **roles its door refuses** now and what it refused by role (count, last); its **outbox** sent by kind and the **pending** sends (`Send.At` later than now: kind, to, step, due); its **bindings**: the parent with what it hears (`ChildSpec.Report`), the children, the peer bindings and subscriptions touching it; its **claim** (`LeaseHolder`, `Epoch`, since, whether a turn holds it now); its **lifetime** (the wake policy in words, `lifetime.retry_wakes`, the idle limit, `MaxLifetimeAt`); the **notes** it wrote (key, text, step); its **state** document with the step and the release that wrote it (`StateRelease`); its **ledger**: every step's cost (the core), the held and failed marks, its last twenty steps as `view/ledger`'s rows |
| `view/ledger` | Ledger | the steps paged from *now* backwards: per step its actor and lane, kind, what it consumed and sent (so the console draws the **edges** from a send to its consume), its marks (held, failed, park, cap, label set, refusal), its cost; the **grade windows** on this session (eval, from, to, grade); a live tail |
| `view/ledger/{step}` | the step's drawer | the **four slots** (consumed, the recorded call and its result, sent, the new state) as structured values, the labels set, the cost, the payload raw |
| `view/ledger/{step}/trace` | the drawer's Trace tab | the **trace of the turn** that made the step (`session.id`, `turn.epoch`) as a span tree with timings and errors, **the step's span named** (`turn.step`), so the console highlights it |
| `view/ledger` (added 2026-11-09, `2026-11-09-proposal-console-model.md` §2.7, §2.8, §2.10) | Ledger | the console's additions (web/src/design/data/ledgerViews.ts): the session's head, its labels and its step count, so the child page draws the session's full head and the Stand without the overview; the actors as **lanes** (lane, kind, instanced, the step that spawned it, the step it closed at), so the margin draws a lane only while it lives; per step its **session-wide number** beside the kernel's (`epoch`, the step's number in the turn, `final`: the cards say *step 20*, the kernel numbers within a turn), its ledger position and whether it is a **fork point** (`fork_point`: where *Fork from here* is offered), its one **kind** (consumed, called, held, replied, sent, spawned, bound, remembered, parked, failed, closed, refused), each consumed message's sender (an actor, or the participant outside) and its **sending step** (the edge's other end, from `Message.ProcessedPos` and the send that wrote it), the recorded tool call's **state** (done, held, approved, denied, answered, failed), the sends with `spawn` and `via` (`@root:archivist`), each mark's **open** (it still waits on a human: the *needs me only* filter); the tail's state (following, reconnecting, ended) |
| `view/ledger/{step}` (added 2026-11-09, `2026-11-09-proposal-console-model.md` §2.5, §2.7) | the step's drawer | the step's actor with its lane and kind, the **node** that committed it (`StepCommit.Node`), the **model call** (model, provider, tokens, cost), the recorded call's held state (reason, since, who was asked, who answered) and its **attempts** (`CostCall.Attempts`); the **state diff** against the actor's step before (each key added, removed or changed, with its values) beside the whole new state; the notes; a timer's due time (`Send.At`, *wakes at …*); each consumed message whole (seq, id, sender and sending step, when, payload) |
| `view/ledger/{step}/trace` (added 2026-11-09) | the drawer's Trace tab | per span its **subject** (the tool, the model, the message kinds) and the error's words; each of the turn's step spans with its session-wide step, so another step's span opens that step's drawer |
| `view/chat` | Chat (the board) | the exposed roots; the participants and their seats; per root the **conversation** (participants' messages and the root's outbox in order, speakers by the speaker rule, attachments, a held call as a marker); for an **actor tile**, an actor's inbox and outbox as a live stream; in **dev mode** the identities the operator may act as; the post route per root |
| `view/quality` | Quality (on the session) | the **grades** on this session (eval, window, grade, measures, judge reasoning, monitor, cost); evals that **fired but were not graded** (sampled out, ceiling) so silence reads as policy; the **probes** forked from this session; the **cases** kept from it with the benchmarks and experiments holding them and the **runs** that replayed them; the grade-now route |
| `view/quality` (added by the page, 2026-11-09, `2026-11-09-proposal-console-model.md` §5) | Quality (on the session) | the console's additions (web/src/design/data/qualityViews.ts `SessionQualityView`): the session's head, labels and step count (as `view/ledger`); per grade its eval's **threshold** (the grade's colour) and the judge's reasoning in a sentence; per match not graded the eval, the slice, the **monitor** and the **reason** (sampled out, clipped, due, with when it is due); the app's **evals** by name (*Grade now*'s one choice); the probes from it as `view/quality/probes` gives them; per case kept from it the case whole (as an owner's) and its **replays** (run, owner, arm, the replay's mean, when); the **holders** (the benchmarks and experiments holding its cases) |
| `view/diagnostics` | Diagnostics | the **turns as traces** (actor, epoch, duration, steps, spans, error) with the span waterfall on demand; the **logs** filtered to the session with level and actor; the **exchanges** (outbound HTTP, model) with status and latency; the **outbound deliveries** with attempts and dead letters |
| `view/chat` (added by the page, 2026-11-09, `2026-11-09-proposal-console-model.md` §2.1, §2.4, §2.7–2.9, §2.12, §2.19) | Chat | the console's additions (web/src/design/data/chatViews.ts `SessionChatView`): the session's head, its labels and step count (the child page's full head and the Stand, as `view/ledger`); **you** (the operator's identity and audience, from the session read's `me`), so a tile outside dev mode says whether the operator may post; the **roles** (`roles`: name, the audiences admitted, `join`, `max`), the act-as picker's and the composer's source; per root the roles its **door refuses** now (`AgentState.Inbox`'s refuse), so the tile says a post will bounce before the operator types; the **actors** (name, lane, kind, instanced, whether an exposed root) for the actor tile's picker; per participant the short id, the **role** (the model's word, beside the overview's seat), the root joined at, last active and presence, and **left at** (kept, greyed); per item of a conversation or a stream a stable **id**, what it is (said, reply, message, call, held, refused, failed, joined, left), the message or outbox kind, the **step** that consumed or wrote it (the item's link to the Ledger), sender and addressee, the **speaker** (participant and role), the text when the payload has one, the payload whole (the item's drawer), the tool of a call, the detail of a quiet line, **attachments** (ref, name, type, size) and **for** (`Send.For`: who outside may read it); the tail's state (following, reconnecting, ended) |
| `view/diagnostics` (added by the page, 2026-11-09, `2026-11-09-proposal-console-model.md` §2.7, §2.11, §6) | Diagnostics | the console's additions (web/src/design/data/diagnosticsViews.ts `SessionDiagnosticsView`): the session's head, its labels and step count (as `view/ledger`); the **actors** (name, lane, kind, instanced) for the rows and the logs' actor filter; the card's **counts** (turns, failed turns, the p95 turn duration, warnings and errors among the log lines, the lines and exchanges in all); per turn its **trace id**, start, the session-wide **steps** it committed, its **cost** (the steps' sum), the **node** that ran it (`node.id`), the error's words, and its **spans** each with its **attributes** as stamped (the facets and the operation's: `llm.*`, `tool.name`, `message.kind`), the span drawer's; per log line its id (the cursor), the **step** it belongs to (the link to the Ledger: `LogLine.Step` is the turn's step, the console needs the session-wide one), the epoch, the source (runtime, loop, bundle, module) and the trace id; per exchange its **ref**, kind (model, http), actor, epoch and session-wide step, the model, provider and purpose, or the method, URL and status code, the latency, tokens and cost, the error, the request and response as stored and the **paths redacted** (so the drawer says what is hidden); per outbound target the entries, delivered, attempts, dead letters, the last push and the last failure's words; the **exporter** (name and a trace URL prefix) when one is configured, for *Open in trace tool* |

## 6. Gaps the pages assume and the runtime does not have

Each is a backlog item (`docs/tasks.md`) or a line in `docs/2026-11-08-design-eval-v2.md` §6:

- the **attention** sources (`views/attention`): dead letters across sessions by
  ingress target (the outbound store answers per session only), a schedule's
  failing streak and its start (`schedules_run` counts tries at one tick), the
  breaker's open keys with their since (in memory, no listing), a reachability probe
  per store (none exists; `/healthz` checks nothing); a node's warnings are on
  `nodes.list` already, without a first-seen time;
- for **Nodes** (`views/nodes`): store health per node and per store (the same
  missing probe: the page shows *unknown* until it lands), the **placements**
  with the store each lives in and the apps placed there (no listing: the
  placer is a function, `domain.Placer`, and the routed store's map is not
  exposed), a node's **process series** (the reflection holds the latest
  numbers only), **steps per node**, leases lost per node over a window, and a
  *lost* state beside `Stale`;
- for **Apps** (`views/apps`): the sheet's first line and the declared roots'
  kinds per app without reading every release's manifest, turns and failures
  per app (`arbor.runtime.turns` by `bundle.app`), and the attention tally per
  app (the same sources as `views/attention`);
- **ingress traffic from telemetry**: the observed split per ingress from the
  `session.ingress` and `bundle.revision` facets; steps per second by ingress (the
  turn metrics carry `session.ingress`; the steps counter above needs it too);
- a **label move's author**: the ingress log keeps who moved an ingress, a label
  keeps only when it moved, so a label-following ingress's *last moved by* is read
  from the publish that moved the label;
- the **ingress's kind** (`http`, `a2a`) on `catalog.Ingress`, which `2026-11-09-proposal-console-model.md`
  §3.8 lists and this branch's catalog does not carry;
- the **schedules by ingress**: a schedule's settings name its ingress, and its run
  (next tick, last firing, failing streak) is the schedules module's, so the view
  joins the two per ingress;
- **drift** between the effective environment document and what `latest` pinned (a
  put of that document mints no revision);
- **declared ∩ granted** capabilities: the release's `uses` read against `capability.*`;
- for the **Settings** pages (2026-11-09): a tunable's **drift by node** (the reflection's `Config` against the set value), the directory's **last sign-in** (only `RedeemedAt` is kept), and three commands the recipes have to name a route for: a tunable's put (`PUT /v1/admin/config/{key}`), an invite (`POST /v1/admin/identities/invites`), and a one-key write of an app's environment document (today `arbor settings replace --kind environment` puts the whole document);
- the **trace by step**: the turn's trace with the step's span named;
- the **quality events** list and **quality spend by component**;
- **grades by revision** on an ingress's page (two revisions behind one ingress, read
  side by side; not an experiment);
- the **benchmark score and bands**, the **heat-map view**, **run arms** as the owner's
  (one revision by default for a benchmark, several when asked), the **monitor's
  per-day counters**, **due grades with reasons**, **probes graded**, **didn't fire**
  per cell, **candidate restore**, **skip remembered** on a gather, the **confirmation**
  run (all in the evals brief);
- **saved session views** (later): the Chat board's state as a named view per app.

## 6.1 Composed reads the console refused (2026-11-09)

**Status (third pass, 2026-11-09; fix pass, 2026-11-10): every proposal below is served**,
the step's drawer `view/ledger/{step}` since the fix pass, under the names in the
handoff's table "Console views, third pass" (`docs/console-handoff.md`), with the fields no
read gives left out and named there; "Found while mapping the served views" is closed but for
the `--env-name` flag (the option `arbor.WithEnvironmentName` is built; the CLI's flag waits
for the merge) and a held call's answer result schema and the overview's graded-by, memory and
documents counts.

**Served since the console's asks, K1 (2026-11-10)** (the handoff's "Asks of 2026-11-10, K1" has
each shape): the Ledger's rows in short (a message's and a send's `preview`, a call's
`args_preview`, `result_preview`, `error` and `duration_ms`, the step's `model` with its text, the
tools it asked for and its tokens), cut from what the step read shows the same caller; the
results a step recorded, on its own row (`results`); what woke a turn (`woke`) and the actor a
hold waits on (`marks[].served_by`). Ledger and Chat page by steps (`?before_step=&limit=`, `limit` in
steps; `next: {before_step}`), the position cursor `before` removed. A step's own summary
(`summary`, its behavior's `ctx.summary`). An app's short summary (`head.summary`, `apps[].summary`, the bundle's
`summary` else the About's first sentence; `sheet_line` removed). The overview's sheet's actors with each one's
`description` (its `describe`). Deployments' roots with who may speak to each on each ingress
(`entrances.roots[].roles`). The node's public origin (`view/deployments` `origin`, `views/settings`
`source.public_url`, the recipes' `callback_url`).

**Served since the H2 follow-ups (2026-11-10)** (the handoff's "Handoff follow-ups, H2" has each
shape): the step drawer's state for any step, with its `before` and the `diff` between them;
Ledger rows' `changed`, `bound`, `remembered` and `closed` (§6.1's proposal, read off the row);
Environment and App Spend count an archived or purged session from the spend record, by the
hour it spent in; the draft's and the review's `staged` (per staged key who staged it and
when: Revisions' *per staged key who staged it*, without the *through what*); a Mac node's
current `process.rss_bytes`; App Sessions' and the app overview's rows' `labels` (the `name`
label names a session). Still not served: a compare of two sessions' end states side by side,
a row's one-word `kind` for bound, remembered and closed.

**Served since the H1 follow-ups (2026-11-10)**, of the fields the proposals below name and the
third pass left out (the handoff's "Handoff follow-ups, H1" has each shape): Ledger and Chat, a
send's due time (`sent[].deliver_at`, an item's `deliver_at`) and chat `for`; Diagnostics,
`exporter` (`{trace_url}`, no name) with each turn's `trace_url`, the exchanges of `kind: http`,
and the exchange read's `redacted`; the step drawer, its `http` calls; the actor's page, the
inbox's `due_at`, `ledger.totals` and `memory.notes`; App Sessions, an archived row's `outcome`;
Environment Apps, `roots[].kind: a2a`; Environment Nodes, a store's `address` and a placement's
`placer` and `store`; Environment Settings, the price put's `by` and an invite's
`invite_expires_at`; App Deployments, `labels[].moved_by`; a session's Quality on the module's own
route, `replay`. Still not served, each with its reason there: the step's node, the spans of
other nodes, the actor's whole-life inbox and outbox counts by kind.

**Wired (second pass, 2026-11-09)**, each page's API source on the served view, a mapper and a test
against a captured body (`web/src/design/data/api/__fixtures__/`); what a view lacks is omitted:

- Session Ledger: `view/ledger` (older pages by `next`, absent at the end; a held mark the node's,
  naming its call); its step drawer and `?step=` page `view/ledger/{step}` (third wiring pass,
  2026-11-10: the payloads, the calls with arguments and results, the model calls, the state's
  change and its document while still the actor's, the notes' bodies, the entries as recorded;
  the other actors' names from the timeline's row, since the step read names none); the node,
  the labels set and the state's diff are not on it; the step's trace still refuses (it would
  take diagnostics and then the turn's spans).
- An actor's page: `view/topology/actors/{name}` through `Session.actorView`, one read again since
  the fix pass: the other actors named from its `names`, who it sent to and heard from from
  `correspondents`; `names` is a map with no tree order or kinds, so the actors it names are
  drawn unlaned and the actor itself in the first lane (the Topology's lanes need the tree).
- Session Chat: `view/chat` (a hold is its `call_waiting` row since the fix pass; the node still
  sends `next` with `before_step: 0` on seed-echo's only page, 2026-11-10, which the page does
  not read: it does not page back).
- Session Diagnostics: `view/diagnostics`; an opened turn and its spans `…/turns/{trace_id}`. Since
  the fix pass a turn says how it ended (Crashed, Watchdog, Lease lost, Stale, Failed, Lost; Shut
  down and Stopped quiet, not failures) with its error's first line, a span its error's words;
  a turn no span on this node shows has no trace to open and no duration.
- Session Quality: `view/quality` on the session; since the fix pass a kept case shows its number
  and its runs' numbers (each a link to the run), and a replay session says what it replays
  (`quality.replay`: the run and its number, the owner, the case and its number, the arm, the
  repeat).
- App Sessions: `view/sessions` (the query onto its params, the next page by `next.after`).
- App Deployments: `view/deployments`.
- App Spend: `view/spend`; since the fix pass the quality spend (`quality.beside_micros`) is read
  beside the total, its share of the two together (`beside / (total + beside)`), as are the
  `cut=quality` rows; the mock's stays in the total.
- App Settings: `view/settings` (no `document` when the app has none since the fix pass: the fact
  line says so). Since the Connections pass (2026-11-10) two sections read routes of their own,
  each refreshed after its own writes: **Connections**, the signed-in person's
  (`GET /v1/apps/{app}/connections`, **C**: `@arbor/client`'s `connections.list`, added for it;
  Connect is `connections.authorize` with the page as `return_to`, Revoke `connections.revoke`),
  read again when the window regains focus; **Secrets**, the app's and under it
  (`GET /v1/admin/secrets?scope=app/<app>&under=1`, **O**; put, rotate and delete are
  `PUT`, `POST …/rotate` and `DELETE /v1/admin/secrets/{scope}/{name}`).
- App Revisions (the list): `view/revisions`.
- App Compare: `view/compare` (revision numbers only; `files` and `keys` always present since the
  fix pass, a release move with no file changed said as such).
- A revision, the draft, Releases, a release, Compare and the list name the environment from the
  view's `env` (third wiring pass, 2026-11-10), never the console's host; so does every Quality
  page, from the `env` at the top of each quality module view.
- Environment Apps: `views/apps`, the drawer `?app=`.
- Environment Nodes: `views/nodes`; a node's Memory is its resident set where the platform reads
  it, else its peak (`process.max_rss_bytes`, marked "peak": a Mac node never reads a current
  one), else its Go heap; the drawer adds the peak as a figure.
- Environment Spend: `views/spend`; a model's provider is the record its config named
  (`models[].provider`, absent for a config that says everything itself and on calls recorded
  before the fix pass), never the API (`models[].api`, not drawn).
- Environment Settings: `views/settings`; since the Connections pass (2026-11-10) also
  **Recipes** beside the providers (`GET /v1/admin/recipes`, **O**; `PUT` and `DELETE
  /v1/admin/recipes/{name}`, `POST …/{name}/register`) and **Secrets** after Access
  (`GET /v1/admin/secrets?scope=env`, **O**, `admin:write` like every secret route), each a section
  read on its own. The callback a provider is registered with is the node's public URL and
  `/v1/connections/callback` (named through `@arbor/client`'s `CONNECTIONS_CALLBACK_PATH`, since it
  is a public route); no view names the public URL, so the page shows the path and says what goes
  before it.
- Evals matrix cell drawer: `view/quality/evals/{eval}/grades`.
- Experiment: `view/quality/experiments/{id}` with its `/cases` for the matches; run drawer
  `view/quality/runs/{run}`; cell drawer `…/runs/{run}/{case}/{arm}`; benchmark
  `view/quality/benchmarks/{name}`.
- A session's Overview: `view/overview`; since the fix pass a held need names the step that staged
  it (`needs_me[].session_step`, drawn as `step N`) and the tail marks that step and its
  `call_waiting` row held.
- A held need's `state` (console ask S24, 2026-11-15): `waiting`, or `answered` once an answer to it has landed and the
  call has not left the actor's state, by the reading `GET …/calls` makes (`usecase.CallAnswers`); on every need that is a
  held call in `view/overview`, the actor view, `view/sessions` rows, the app's `view/overview` and `views/home` and
  `views/apps` items, and absent on a park or a failed actor; the need stays listed and every count is unchanged.
  The app's `view/overview` `needs_me`, `views/home` `needs_me` and `views/apps` `items.sessions` list the 50 newest
  needs, newest first, with `needs_me_total` / `sessions_total` beside them (cut when the total exceeds the list); `state` is
  read for those only.
- A connection's hold (the Connections pass, 2026-11-10): a held need's, an actor's need's and a
  Chat held row's `connection` and `url` (the row's from its `call_waiting` payload) give
  Connect, which opens `url` and, past its ten minutes, asks `connections.authorize` (**C**) for a
  fresh one first; the overview's `actors[].principal` names a bound actor's participant from the
  view's `participants` (the topology's and the actor's views carry no participants: there it is
  the participant's id); a ledger row's `acted_for` and the step read's entries give the Ledger's
  mark and the drawer's "acted for" lines (the ledger view's row does not carry `acted_for` yet).
- The first pass's optional fields: a held call's step from `session_step`, `may_answer` on the
  home's needs, the app overview's sheet, the environment's name on every head that carries it
  (and in the `--env` recipes), the catalog views' `as_of` and the configuration's key origin,
  `check` as `{blocking, warnings}`.

The owner's rule for the next console (`web/src/design`): a page reads **one** route. Where
one served view gives the page what it needs, the page is wired to it (2026-11-09: the
environment's Overview on `views/home` and `views/attention`, a session's Overview,
Topology and actor page on `view/overview` and `view/topology`, an app's Overview on its
`view/overview`, a revision, the draft, Releases and a release on `view/configuration`,
`view/releases` and `view/release-tree`; the Quality pages on the quality module's
views). Where it would take more than one read, the page's API source keeps refusing
with `unavailable.view_not_built`, and the projection it needs is written here for the
backend: per page the routes that exist, the fields of the page's type no single route
gives, and the proposed view. **No page below can be wired to one existing route.**

**Doors.** **O** is the console's operator fetch layer (`web/src/infra/api.ts`): a route of
class `operators`, or a participant route whose only action is `ledger.read`. **C** is
`@arbor/client` only: any other participant route (`ui/ui_test.go` fails a participant
route named anywhere in `web/src`, tests included). The client's `Session.view(name)`
names `'overview' | 'topology'` (`client/src/session.ts`); a new session view the console
should read through it is added there. `me.get` is class `anyone` (`httpapi/server.go:887`).

**Route rows.** The new `views/*` rows go beside `views.home` (`server.go:868`), or
`views.read` `GET /v1/admin/views/{view}` (`:871`) takes them (its metric views are
`process`, `runtime`, `llm`, `tools`, `sessions`: `usecase/read_view.go:21-25,85-101`; none
collides). The app's `view/*` rows need the same care, or `view.module.hub`
`GET /v1/admin/apps/{app}/view/{module}` (`:857`) takes them.

Wire conventions throughout: snake_case, `*_micros`, RFC 3339; every view carries `as_of`
(the catalog views do not today, so the console stamps the arrival: see "Found while
mapping" at the end). Lanes and every sentence are the console's.

### Session Ledger

- **Type and loader.** `SessionLedgerView` (`web/src/design/data/ledgerViews.ts:15`),
  `ledgerLoaders(id).api` (`data/ledger.ts:16-19`), read at `pages/session/Ledger.tsx:78`;
  the drawer's `stepLoaders` and `traceLoaders` (`ledger.ts:21-29`) are §5's
  `view/ledger/{step}` and `/trace`, not served either.
- **Routes today.** `GET /v1/apps/{app}/sessions/{id}/ledger` (`ledger.read`, participant
  `ledger.read`, `server.go:736`, O): `LedgerView` (`httpapi/views.go:107-133`):
  `{session: sessionJSON (handlers.go:101), agents: [agentJSON (handlers.go:267)], entries:
  [ledgerEntryJSON (ledger.go:22)], steps: [stepJSON (ledger.go:58), the steps of the rows,
  each with its pos], next: {after}}`, forward from `after`, its one cursor (a request naming
  `after_step` is refused), 200 rows by default, at most 1000
  (`usecase/read_ledger.go:31-38,59`). `GET /v1/apps/{app}/sessions/{id}/view/overview`
  (`view.session.overview`, C) and `GET /v1/apps/{app}/sessions/{id}` (`sessions.get`, C) for the head.
  `GET /v1/admin/apps/{app}/view/quality/sessions/{id}` (`view.module`, O):
  `SessionQuality.grades` (`module/quality/view_quality.go:1045`).
- **No single route gives.** From the session's read (C): `head.outcome` and
  `head.replayOf.step` (only `SessionView` sets them, `views.go:53-58`; absent on the
  listing-shaped `session` of `ledger.read`). No route: **paging backwards from now**
  (`ledger.read` pages forward; the head position, `GetSessionResult.Head`, is not on its
  body); **session-wide step numbers** (counted back from the meter's step count,
  `session_views.go:363-372`, right only on a page that ends at the head); `actors[].from`
  and `closedAt` as **steps** (`agentJSON` has `created_at`, `closed_at` as instants);
  `consumed[].fromStep` when the send is on an earlier page; `actors[].kind` (from the
  manifest, `session_views.go:589` `kindOf`, not on `ledger.read`). From the quality
  module (O): `grades`.
- **Proposed.** `GET /v1/apps/{app}/sessions/{id}/view/ledger?before=<session_step>&limit=`
  (`view.session.ledger`; §5 proposes it, `2026-11-08-design-console-views.md:138,141`), access
  `participants(sessions:read, ledger.read)` so the operator door may call it, `?follow=true`
  streaming `row` frames as `ledger.read`'s follow does:

  ```
  {as_of, head: SessionHead (as view/overview's), labels: [{key, value}], steps: {count},
   actors: [{id, name, kind: agent|actor|relay|a2a, instanced, spawned_step, closed_step?}],   // tree order
   rows: [{session_step, pos, at, agent, actor, epoch, step, final,
           kind: consumed|called|held|replied|sent|spawned|bound|remembered|parked|failed|closed|refused,
           consumed: [{kind, seq, from_agent?, speaker?: {participant, role}, from_step?}],
           call?: {tool, call_id, state: done|held|approved|denied|answered|failed},
           sent: [{kind, to_agent?, spawn?, via?, at?}], bound: [string], remembered: [string], changed: [string],
           marks: [{kind: held|failed|park|cap|label|refusal|spawn|close, detail, open?}],
           cost_micros, fork_point}],                       // oldest first within the page
   grades: [{eval, version, actor, from_step, to_step, value, threshold?}],
   next?: {before}}
  ```

### Session Activity

`GET /v1/apps/{app}/sessions/{id}/view/activity[?before_activity=&limit=&actor=]` (and its forward read,
`?after=<pos>[&state=][&count=true]`: S17, and S19's count, `docs/console-handoff/2026-11-16-activity-forward-count.md`)
(`view.session.activity`, participant `sessions:read` with `ledger.read`, as `view/ledger`; built 2026-11-11, AV,
`docs/2026-11-10-design-activity.md` §8): the session told as activities, paged by activities, newest last,
`limit` 1..500 (default 50), `actor` an actor's id or name. Served exactly as:

```
{as_of, head: SessionHead, labels: [{key, value}],
 people:  [{id, subject, name?, role, audience}],
 actors:  [{id, name, kind: agent|actor|workspace|relay, parent_id?, description?, inline?}],   // tree order
 activities: [{id,                      // "<actor id>:<epoch of its first turn>", stable
   actor, name, n,                      // the actor's n-th activity
   causes: [{kind: person|actor|schedule|service|start|timer, from?, schedule?, type?, preview?}],   // schedule: a tick's schedule, by name
   follows?: {activity, step},          // a timer of its own began it: the activity and session step that set it
   started_at, ended_at?,               // absent while it is open
   turns: [{epoch, woke?: LedgerWoke, outcome: replied|waiting|handed|failed|running|done,
            steps, first_step, last_step, started_at, ended_at?, cost_micros}],
   steps, cost_micros, tokens_in, tokens_out, model_calls, tool_calls, duration_ms?,   // V9: its acts' totals
   outcome: replied|waiting|waiting_on_person|failed|parked|running|done,
   expecting?: [{actor, name}],         // replied and still open: the children owing a report, the actors serving its calls
   acts: [Act],                         // in the order they happened to the actor
   quiet: [{kind: state_only|settled, count, steps: {from, to}, lead: Clause}],   // runs of turns that told nothing, in words (V12); the lead is never mechanical: always shown
   mechanical?,                         // only bookkeeping: a start with nothing else, a stop and its close, children's closes read
   needs?: Need, failure?: Failure}],
 next?: {before_activity},
 total: {activities, mechanical}}        // the read's activities in all (the actor filter's), and how many are bookkeeping (V13)

Act: {kind: heard|said|called|asked|asked_person|started|waited|sent|replied|noted|remembered|bound|
            changed|crashed|parked|refused|bounced|withdrawn|closed|judged,
      at, turn,                         // the epoch it happened in
      session_step?,                    // the step it happened at
      steps: [{from, to}],              // the runs of the actor's own steps that recorded it, each every session step from..to (V11); never empty but on a judged act whose window holds no step of its own; a step shared by several acts is in each
      lead: Clause, rest: [Clause], mechanical?, cause?,
      text?, text_cut?,                 // replied: the final reply whole (cut past 64 KiB); said, noted: a preview (none on a said act whose text is the reply: it reads "→ replied")
      model?, provider?, tokens_in?, tokens_cached?, tokens_out?, calls?: [tool],   // said: a model call, every time (V1)
      cost_micros?,                     // the act's own cost; an activity's cost is its acts' sum
      tool?, call_id?, args_preview?, result_preview?, error?, duration_ms?,
      to?, from?, type?, preview?,      // asked: type is the operation the send named (shell, read, ...)
      output?: [line], output_more?,    // asked of an inline actor: its output's first 3 lines, how many more
      waited_ms?, answered_by?, answer?: approved|denied|answered|timed_out,   // asked_person; an approval is the call's own act (type approval), its result on it (V15)
      children?: [name], ended?: reported|timed_out, missing?: [actor id],   // waited
      activity?,                        // started: the child's first activity
      workspace?: {repo, branch?, base?, head?},   // started: a workspace's open (V6)
      served?: {actor, name, steps, from_step?, to_step?, failed?},          // an inline actor's steps folded here
      batch?: [Cause], batch_more?,     // crashed: the batch its turn was claimed with (at most 8), how many more
      pending?,                         // closed: its own messages still pending
      timers?: [at],                    // the timers of its own its step set, when each is due
      event?, spent_micros?,            // a child_event's event (closed|parked|crashed|stalled|max_steps) and spend; a wake's kind (checkup|retry)
      end_reason?, limit?,              // a heard stop's reason (resolved|closed_by_client|terminated|idle|max_lifetime|...); the idle or lifetime limit it reached (V8)
      outcome?: {status, end_reason?, summary?},   // the session's outcome its step posted
      eval?, version?, score?, threshold?, passed?,                          // judged
      grade?: {id, source?: {kind, run?, run_kind?, probe?, monitor?}, from_pos, to_pos, at?},   // judged: the grade it reads (V14)
      window?: {actor?, turns: [epoch], from_step?, to_step?, whole?},       // judged: what it judged (V16)
      copy?: {kind: heard|outbox|relay, type, from?, from_kind: person|actor|outside},   // sent, heard: a copy of another message (V17)
      inbox?: {refuse: [role], reason?, message?},                           // heard: an operator's inbox control
      role?, reason?,                   // refused (type inbox): the role the door refused, the control's reason
      needs?: Need, failure?: Failure,
      refs?: {exchange?, http?: [ref], call_id?, grade?}}
Clause: {act, verb, parts: [{k: text|actor|person|tool|quote|code, v, id?}], tone?: bad|warn, mechanical?}   // actor and person parts carry the id
Need:    {kind: approval|answer|connection, call_id, tool?, prompt, prompt_by: app|node, to: {role?, participant?, operators?, anyone?}, since?}   // always why and who (V18)
Failure: {code, reason, retrying?, attempt?}
```

Every step of the session is told by one act's `steps` (an inline actor's by the `served` of the act
it is folded under) or one quiet run. `view/ledger` rows and the step read's `row` carry
`activity?: {id, key?}`: the activity holding the step and its act's `key`, the key the act carries on
`view/activity` (absent `key` for a quiet step). `view/ledger` also carries `turns: [{agent, actor, activity?, ...the turn above}]` for the
page's turns, and its `grades[]` carry `id`, `source` and `at` beside the window (the judged act's
`grade`); the quality module's `view/quality/sessions/{id}` serves each grade's `id` too. A post the
door refused is a ledger event row of its own, `refused_at_door {participant?, role, reason?,
message?, at}` (the actor its agent; never the refused text), told as a `refused` act of `type`
`inbox`.

### Session Chat

- **Type and loader.** `SessionChatView` (`web/src/design/data/chatViews.ts:25`),
  `chatLoaders(id).api` (`data/chat.ts:15-18`), read at `pages/session/Chat.tsx:66`.
- **Routes today.** `ledger.read` (O; message, outbox and event rows carry `speaker`,
  `ledger.go:45`; `agents[].inbox` holds the door's refusals, `handlers.go:305`);
  `sessions.get` (C; `session.me`, `roles`, `roots`: `views.go:59-61`); `GET
  /v1/apps/{app}/sessions/{id}/outbox` (`outbox.read`, C, `server.go:740`, `outbox.go:47`); `GET
  /v1/apps/{app}/sessions/{id}/roots/{name}/events` (`roots.tail`, C, `:767`, `sse.go:44`); `GET
  /v1/apps/{app}/sessions/{id}/participants` (`participants.list`, C, `:750`, `participantJSON`
  `participants.go:41`); `GET /v1/apps/{app}/sessions/{id}/artifacts/{ref}` (`artifacts.get`, C, `:773`);
  `GET /v1/me` (`me.get`, anyone, `me.go:22` `dev`); `view.session.overview` (C;
  `participants[].last_active_at`).
- **No single route gives.** From `sessions.get` only: `you` (the session's `me`), `roles`
  (name, admits, join, max). From `me.get`: `dev.on`. No route: `dev.actAs` (dev tokens are
  minted, never listed); `actors[].kind` (the manifest's). From `view/overview`:
  `participants[].lastActiveAt` (`ledger.read` has `joined_at`, `left_at` only). From
  `artifacts.get`, one read per ref: `attachments[].name`, `mime`, `bytes`. Only by joining
  the step's entries: `for` (`Send.For`, `EntryFor` `domain/binding.go:428`; not on the
  outbox row). Many reads: a long conversation (at most 1000 rows a read, forward only).
- **Proposed.** `GET /v1/apps/{app}/sessions/{id}/view/chat?before=<pos>&limit=` (`view.session.chat`;
  §5, `2026-11-08-design-console-views.md:144,148`), `?follow=true` for item frames, access
  `participants(sessions:read, ledger.read)` (every actor's inbox and outbox is the
  journal; a participant's own chat stays the client's `outbox.read`):

  ```
  {as_of, head, labels, steps: {count},
   dev: {on, act_as: [{subject, audience}]}, you: {subject, audience},
   roles: [{name, admits: [Admit], join: self|invite, max?}],
   roots: [{name, agent, kind, instanced, refuses: [role], post: "messages.post"}],
   actors: [{id, name, kind, instanced, root}],
   participants: [{id, subject, audience, role, root, joined_at, last_active_at?, left_at?}],
   conversations: [{root, items: [Item]}], streams: [{actor, inbox: [Item], outbox: [Item]}],
   next?: {before}}
  Item = {id, at, what: said|reply|message|call|held|refused|failed|joined|left, kind, session_step?,
          from_agent?, to_agent?, speaker?: {participant, role}, text?, payload, tool?,
          detail?: {code, reason}, attachments?: [{ref, name, mime, bytes}], for?}
  ```

  `active` is left out (the console judges it from `last_active_at`, as on the overview);
  `detail` is structure, never a sentence.

### Session Diagnostics

- **Type and loader.** `SessionDiagnosticsView` (`web/src/design/data/diagnosticsViews.ts:18`),
  `diagnosticsLoaders(id).api` (`data/diagnostics.ts:16-19`), read at
  `pages/session/Diagnostics.tsx:52`.
- **Routes today.** `GET /v1/apps/{app}/sessions/{id}/logs` (`logs.read`, participant `ledger.read`,
  `server.go:737`, O): `sessionLogJSON` (`logs.go:24`) `{id, at, level, msg, agent_id, epoch,
  step, trace_id, span_id, source, attrs}`. `GET /v1/admin/traces?session_id=`
  (`traces.query`, operators narrowed, `:851`, `handlers.go:1356`, O): `{spans: [spanJSON
  (handlers.go:1328)], logs: [logJSON (:1339)]}`, from **this node's** telemetry store only.
  `GET /v1/apps/{app}/sessions/{id}/exchanges/{ref}` and `…/http-exchanges/{ref}` (`exchange.get`,
  `exchange.http.get`, `ledger.read`, `:782-783`, O). `GET /v1/admin/sessions/{id}/outbound`
  (`sessions.outbound`, operators, `:724`, O): `ReadOutboundResult`
  (`usecase/read_outbound.go:60`), rows `OutboundIngress` (`:28`). `ledger.read` (the steps'
  `cost.calls` hold the exchange refs).
- **No single route gives.** Closest is `traces.query` (turns by `trace_id`, spans, logs). From
  `view/overview` or `ledger.read`: `head`, `labels`, `steps.count`, `actors`. From
  `ledger.read`: `traces[].steps` (session-wide) and `cost`; `logs[].step` as a session-wide
  step (`logs.read`'s is the turn's). No listing, one read per ref: `exchanges` (`request`,
  `response`, `redacted`). From `sessions.outbound`: `deliveries`. No route: `exporter`; the
  spans of turns that ran on another node.
- **Proposed.** `GET /v1/apps/{app}/sessions/{id}/view/diagnostics?limit=&after=`
  (`view.session.diagnostics`; §5, `2026-11-08-design-console-views.md:147,149`), access
  `participants(sessions:read, ledger.read)`, telemetry read fleet-wide; the spans a second
  read below the fold, `GET /v1/apps/{app}/sessions/{id}/view/diagnostics/turns/{trace_id}` →
  `{trace_id, spans: [Span]}` (the type's `DiagTurn.spans` becomes optional):

  ```
  {as_of, head, labels, steps: {count}, actors: [{id, name, kind, instanced}],
   counts: {turns, errors, p95_ms, logs, exchanges, warnings},
   turns: [{trace_id, agent, actor, epoch, started_at, duration_ms, session_steps: [int], cost_micros,
            status: ok|error, error?, node}],
   logs: [{id, at, level, agent?, actor?, msg, epoch?, session_step?, source: runtime|loop|bundle|module, trace_id?, attrs}],
   exchanges: [{ref, kind: model|http, at, actor, epoch, session_step, model?, provider?, purpose?, method?, url?,
                status_code?, latency_ms, tokens?: {input, output}, cost_micros, status, error?, request, response?, redacted: [path]}],
   deliveries: [{target, host, entries, delivered, attempts, dead_letters, last_at?, last_error?}],
   exporter?: {name, trace_url}, next?: {after}}
  Span = {span_id, parent_id?, name, subject?, start_ms, duration_ms, status, error?, session_step?, attributes}
  ```

### An actor's page (view/topology/actors/{name})

Wired to `view/topology`'s row for the actor (one read), so the page shows the row, its
parent, children, edges and the session's money cap, and omits the rest. What only an actor
view gives, and the page omits until §5's `GET /v1/apps/{app}/sessions/{id}/view/topology/actors/{name}`
(`view.session.actor`, the same access as `view/topology`) is built:

- `needs`: the actor's needs-me items with their calls (`view/topology` gives `needs` and the
  held tools' names only; `view/overview`'s `needs_me` has the items, a second read);
- `spawned.step` (the step that spawned it: the row has `created_at` only), `turns.failed`
  (`Agent.FailedTurns`), its own spend `series` (the row's `recent` is five steps);
- `inbox`: the waiting messages with sender, kind and `deliver_at`, the roles its control
  refuses now and what it refused by role (the row has `says.refused`, the last role only, and
  `traffic`, the tail's counts, not the inbox's waiting count);
- `outbox`: sent by kind over its whole life, and the sends committed but not delivered
  (`Send.At` later than now);
- `bindings.parent.report` (`ChildSpec.Report`), `claim` (`Agent.LeaseHolder`, epoch, since,
  open), `lifetime` (wake policy, `lifetime.retry_wakes`, idle, `MaxLifetimeAt`), `memory` (the
  memory module's working notes for it), `state` (`Agent.State`, the step and release that
  wrote it), `ledger` (every step's cost, the held and failed marks, its last twenty steps as
  `view/ledger` rows).

The topology row itself lacks one count every page draws: **the inbox's waiting count**
(`TopologyActor.inbox`; the Topology's In column shows a dash). Add `inbox: {waiting}` to
`usecase.SessionActor`.

### App Sessions (the list, its next page, its row's drawer)

- **Type and loader.** `SessionsView` with `SessionsQuery` (`web/src/design/data/sessionsViews.ts:78,46`),
  `appSessionsLoaders(name, query)` (`data/app.ts` → `api/sessions.ts:11`), read three ways
  (the list `pages/app/Sessions.tsx:112`, the next page `:449` with `after`, the drawer `:493`
  with `id`).
- **Routes today.** `GET /v1/sessions?app=&status=&partition=&label=k=v&kind=&limit=&after=`
  (`sessions.find`, operators `admin:read` narrowed, `server.go:710`, `handlers.go:594`, O):
  `SessionsView` (`views.go:22`) `{sessions: [sessionJSON], next}`, each row with `parked`
  when a root is parked. `view.app.overview` (O): `AppSessions`, `AppSessionRow`
  (`usecase/app_overview.go:66,74`), the first 20 live sessions only. `GET
  /v1/admin/apps/{app}/partitions` (`partitions.list`, `:809`, O).
- **No single route gives.** `sessions.find` has per row `id`, `external_id`, `status`, `kind`,
  `labels` (with `arbor.ingress`), `partition`, `release`, `revision`, `meter` (spent, steps),
  `budget_micros`, `created_at`, `closed_at`, `archive.at`, `participants`, `parked`, and
  filters by `label=arbor.ingress=<i>`. It lacks: from `view.app.overview`'s head, `head.state`
  and `live`; from `view.configuration`, `head.retention` (`app.retention`). No route:
  `head.since` (the oldest session's open); `counts` by derived state and `needsMe`; `total`;
  `facets`; `placements` (the environment's count); `row.state` derived (running, idle,
  waiting: needs the held calls and the last step); `row.needsMe` items; `row.lastActivity`;
  `row.participants.first` (the three most recently active); `row.root` (the exposed root's
  name; `entry_agent` is an id). From the single read only (C): `row.outcome`
  (`views.go:56`), `row.replayOf.step` (`:53-55`). No route filters by derived `states`,
  `needs_me`, `revision`, `outcome`, `opened_within` or `text` (label or external id
  contains it, id prefix).
- **Proposed.** `GET /v1/admin/apps/{app}/view/sessions?state=running,waiting&needs_me=&replays=&ingress=&revision=&partition=&outcome=&opened_within=24h|7d|30d&text=&id=&limit=&after=`
  (`view.app.sessions`; §4, `2026-11-08-design-console-views.md:82-83`), access `narrowed(admin:read)` judging
  the partition claim as `sessions.find` does; `id` returns that row whatever the filters say:

  ```
  {as_of, head: {name, state: serving|unpublished, live?: {ingress, revision, release},
                 retention: {archive_after_days?, purge_after_days?}, since?},
   counts: {running, idle, waiting, parked, closed, archived, needs_me},   // each under every filter but state
   facets: {ingresses, revisions, partitions}, placements, total,
   rows: [{id, external_id?, state: running|idle|waiting|parked|closed|archived, status, kind, forked_from?: {session, at, step},
           outcome?: {status, end_reason, summary?}, needs_me: [the view/overview needs_me item],
           participants: {count, recent: [participant id ≤3]}, partition?, ingress?, root, revision, release, placement,
           spent_micros, budget_micros?, steps, created_at, last_activity_at?, closed_at?, archived_at?}],
   next?}
  ```

### Environment Apps

- **Type and loader.** `EnvAppsView` with `EnvAppsQuery` (`web/src/design/data/envViews.ts`),
  `envAppsLoaders(query)` (`data/env.ts:18-21` → `api/env.ts`), read at
  `pages/environment/Apps.tsx:66`; the drawer reads it with `{app}` at `:302`.
- **Routes today.** `GET /v1/admin/apps` (`apps.list`, `server.go:840`, `admin.go:121`, O):
  `AppsView` (`views.go:261`), `appJSON` (`admin.go:14`) with `latest_version`,
  `latest_revision`, `exposed` (bare `domain.ExposedRoot{root}`, no kind:
  `domain/session_decl.go:51`), `sessions_running`, `roles`. `views.home` (O): `EnvHome.apps`
  (`usecase/env_views.go:79,104`). `views.attention` (O). Per app, one read each:
  `view.app.overview`, `GET /v1/admin/apps/{app}/ingress` (`ingress.list`), `GET
  /v1/admin/apps/{app}/sheet` (`sheet.get`).
- **No single route gives.** From `views.home`: `head.version`, `health`; per app `state`,
  `spentToday`. No route: `head.name` (the node knows no environment name); `stepsPerSecond`
  per app (only the environment's rate, `views.home` `steps`); the roots' `kind` and
  `instanced` (`exposed` names the roots only). One read per app: `sheetLine` (`sheet.get`);
  `live.publishedAt`, `publishedBy`, `lastDeploy`, `sessions.openedToday`, `turnsToday`, the
  tally by kind and the drawer's `items.sessions` (`view.app.overview`; `views.home` gives a
  total only); `ingresses[]` with `kind`, `public` and the revision each resolves to
  (`ingress.list`). From `views.attention`: `needsMe.webhook`, `schedule`, the drawer's
  `items.outside`.
- **Proposed.** `GET /v1/admin/views/apps[?app=][&tz=]` (`views.apps`; §3,
  `2026-11-08-design-console-views.md:67-68`), `operators(admin:read)`:

  ```
  {as_of, head: {version, health},
   apps: [{name, state, sheet_line?, live?: {ingress, revision, release, published_at, published_by?},
           last_deploy?: {ingress, revision, at, by?},
           ingresses: [{name, kind: http|a2a, public, revision}],
           roots: [{name, kind: actor|agent|relay|a2a, instanced}],
           sessions: {live, opened_today}, steps_per_second, spent_today_micros, turns_today: {turns, failed},
           needs_me: {held, failed, parked, webhook, schedule},
           items?: {sessions: [views.home needs_me item], outside: [views.attention item]}}]}   // items only with ?app=
  ```

### Environment Nodes

- **Type and loader.** `EnvNodesView` (`web/src/design/data/envViews.ts`), `envNodesLoaders`
  (`data/env.ts:23-26` → `api/env.ts`), read at `pages/environment/Nodes.tsx:60`.
- **Routes today.** `GET /v1/admin/nodes` (`nodes.list`, `server.go:841`, `admin.go:135`, O):
  `NodesView` (`views.go:273`), `nodeJSON` (`admin.go:71`): `NodeReflection`
  (`domain/fleet.go:10`: version, hostname, started_at, seen, residents with `session_id` and
  `state` (`:107-113`), claims, sessions, config, `warnings{code, reason, since}`,
  `stores{kind, backend, reachable, since, errors, last_error, checked_at}` (`:69`),
  circuits) plus `stale` and `storage`; `Metrics` stripped (`views.go:277`). `GET
  /v1/admin/nodes/{id}/events` (`nodes.events`, one read per node, `:842`,
  `nodeevents.go:44`). `GET /v1/admin/views/process?scope=fleet&by=node` and
  `…/views/runtime?by=node` (`views.read`, O). `views.home` (O).
- **No single route gives.** Derivable from `nodes.list` alone: residents by state,
  sessions, placements per node (the resident sessions' id prefixes), stores per node,
  warnings, storage, version, hostname, started, seen. It lacks: from `views/process`,
  `process` now and `series` (metric windows, not "the last twelve reflections"); from
  `views/runtime` (its 1h window), `leasesLost`. No route: `stepsPerSecond` per node (no view
  has `arbor.meter.steps` by `node.id`); the state `lost` (there is only `stale`);
  `stores[]` once each with `address` (credential redacted) and `bytes`; `placements[]`
  (name, store, sessions, placer, apps); `head.name`. One read per node: `events` merged.
- **Proposed.** `GET /v1/admin/views/nodes[?events_limit=]` (`views.nodes`; §3,
  `2026-11-08-design-console-views.md:71-72`), `operators(admin:read)`, the state word `up | stale | lost`
  (main's `stale` for the mock's `quiet`):

  ```
  {as_of, head: {version, health},
   nodes: [{id, state: up|stale|lost, version: NodeVersion, hostname, started_at, seen,
            residents: {turn, idle, held}, sessions, placements: [string], steps_per_second,
            process: {cpu, rss_bytes, goroutines}, series: [{at, cpu, rss_bytes}],
            storage: [{kind, backend, bytes?}], stores: [{kind, reachable, since?}],
            warnings: [{code, reason, since}], leases_lost_1h}],
   stores: [{kind, backend, address, reachable, since?, bytes?}],
   placements: [{name, store: {kind, address}, sessions, placer: by-app|custom, apps: [string]}],
   events: [{id, at, node, kind, fields}]}                               // merged, newest first
  ```

### Environment Spend

- **Type and loader.** `EnvSpendView` (`web/src/design/data/spendViews.ts:85`),
  `envSpendLoaders(window)` (`data/spend.ts:7-10` → `api/spend.ts:11`), read at
  `pages/environment/Spend.tsx:52`.
- **Routes today.** `GET /v1/admin/stats?by=app|model&window=1h|24h|7d|all` (`stats.fleet`,
  `server.go:876`, `stats.go:81`, O): `statsJSON`, `statsRowJSON` (`stats.go:21,41`), per key
  `spend.{model, tool, total, per_session}_micros`, calls and tokens on the metric-backed rows
  (windows `usecase/app_stats.go:69`). `GET /v1/admin/views/llm?by=app|model|provider&window=5m|15m|1h|24h`
  (`views.read`, O): `cost_micros`, `unpriced`, a `cost_micros_per_s` series
  (`read_view.go:94`, windows `telemetry/samples.go:158`). `views.home` (O): `spend_today`
  hourly.
- **No single route gives.** From `stats.fleet`, one read per window: the `strip`, but it has no
  `72h`, `14d` or `1m` window and no prior span. No route: `rate` (per hour, month to date,
  projected, last month); `chart.buckets` and `prior`; `apps[].prior`, `models[].prior`; the
  operator's day boundary for anything but today (`views.home` takes `tz`). From `views/llm`,
  24h at most: `unpriced`; `models` by provider and model.
- **Proposed.** `GET /v1/admin/views/spend?window=24h|72h|7d|14d|1m[&tz=]` (`views.spend`; §3,
  `2026-11-08-design-console-views.md:69-70`; §1's "14h" is `14d`, `spendViews.ts:22`), `operators(admin:read)`,
  store-backed like the home's figures (sessions plus `catalog.Spend` records), not the
  metric windows:

  ```
  {as_of, window, strip: [{window, spent_micros, prior_micros}],
   rate: {per_hour_micros, month_to_date_micros, month_projected_micros, last_month_micros},
   unpriced, chart: {start, bucket_ms, series: [{key, label, buckets: [micros], prior: [micros]}]},
   apps: [{name, spent_micros, prior_micros}], models: [{provider, model, spent_micros, prior_micros}]}
  ```

### Environment Settings

- **Type and loader.** `EnvSettingsView` (`web/src/design/data/settingsViews.ts:24`),
  `envSettingsLoaders.api` (`data/settings.ts`), read at `pages/environment/Settings.tsx:57`.
- **Routes today (all O but one).** `GET /v1/admin/providers` (`providers.list`,
  `provider.go:56`): `[usecase.ProviderView]` (`usecase/provider.go:38`), the redacted
  `catalog.Provider` with models and `sheet_price`. `GET /v1/admin/price` (`price.get`,
  `handlers.go:1299`). `GET /v1/admin/config` (`config.read`, `admin_config.go:60`):
  `configKeyJSON` (`admin_config.go:29`) with `nodes` and `drift` (a tunable's drift by node is
  served: §6's line on it can go). `GET /v1/admin/identities` (`identities.list`,
  `identities.go:145`): `identityJSON` (`:54`), `invited_at`, `redeemed_at`, no `expires_at`.
  `GET /v1/capabilities` (`capabilities.get`, public, `identities.go:260`): `auth.chain`,
  `audiences`, `modules`. `GET /v1/admin/reference/configuration` (`schema.go:26`).
  `nodes.list` (circuits, version).
- **No single route gives.** From `providers.list`: `providers` but `breaker`; from
  `nodes.list`: `providers[].breaker` (its circuits), `head.version`, `health`; from
  `price.get` with `providers.list`: `prices.rows` resolved per model with `from`; from
  `capabilities.get`: `access.issuer`; from `identities.list`: `access.identities`, and
  `access.invites` without `expiresAt`; from `config.read`: `tunables` (no `writable` flag);
  from `reference.configuration` and `capabilities.get`: `reference`. No route: `source` (the
  `--settings` file, the boot time, the newest put across providers, the price sheet and
  tunables); `access.audiences` with scopes and `from`; `access.operatorAudiences`.
- **Proposed.** `GET /v1/admin/views/settings` (`views.settings`; §3, `2026-11-08-design-console-views.md:73-74`),
  `operators(admin:read)`:

  ```
  {as_of, head: {version, health}, source: {file?, booted_at, changed?: {at, by, what}},
   providers: [ProviderView + {breaker: {state: closed|open|half_open|throttled, since?}}],
   prices: {put?: {at, by}, rows: [{provider, model, price?: ModelPrice, from: sheet|built-in|provider|unpriced, since?}]},
   access: {operator_audiences, audiences: [{audience, scopes, operator, from: default|flag|reserved}],
            issuer: {built_in, chain}, identities: [identityJSON], invites: [{subject, name?, audience, created_at, created_by, expires_at}]},
   tunables: {writable, rows: [configKeyJSON]},
   reference: {modules: [{name, kind: resource|host, operator}], features, http_allow: [string], schema_keys}}
  ```

### App Deployments

- **Type and loader.** `DeploymentsView` (`web/src/design/data/deploymentsViews.ts:36`),
  `appDeploymentsLoaders(name)` (`data/app.ts` → `api/deployments.ts:11`), read at
  `pages/app/Deployments.tsx:60`.
- **Routes today (all O).** `GET /v1/admin/apps/{app}/ingress` (`ingress.list`, `server.go:790`,
  `ingress.go:76`): `IngressesView` (`ingress.go:48`) `{app, ingresses: [ingressJSON
  (ingress.go:31): catalog.Ingress (catalog/ingress.go:30: name, target, kind, outbound,
  public, note, updated_by, updated_at) + effective]}`. `GET
  /v1/admin/apps/{app}/ingress/{name}/log` (`ingress.log`, one read per ingress, `:792`):
  `{moves: [catalog.IngressMove]}`. `GET /v1/admin/apps/{app}/schedules` (`schedules.list`,
  `:815`). `draft.get`, `labels.list`, `revisions.list`, `apps.list` (`roles`),
  `views.attention` (the webhook items), `view.app.overview`.
- **No single route gives.** `ingress.list` gives `name`, `note`, `kind`, `public`, the target's
  kind, label, revision or weights, and `outbound`'s target. It lacks: from `labels.list` and
  `revisions.list`, `target.routes[].revision` and `release` for a label target (`effective`
  is per root, by number only); from `ingress.log`, one read per ingress, `created`, `moved`,
  `log`; from `draft.get`, `pending`; from `schedules.list` joined by ingress, `schedules[]`;
  from `views.attention` (seven days), `outbound.deadLetters` and `since`; from `apps.list`,
  `roles` and `entrances` (`exposed`, no kind or roles per root); from `view.app.overview`,
  `head`. No route: `target.routes[].observed`; `traffic` (open, opened today, steps/s by
  ingress); `moved.by` for a label's move. (§6's "the ingress's kind" gap is closed:
  `catalog.Ingress.Kind`, `catalog/ingress.go:38`.)
- **Proposed.** `GET /v1/admin/apps/{app}/view/deployments?window=24h` (`view.app.deployments`;
  §4, `2026-11-08-design-console-views.md:84-85`), `operators(admin:read)`:

  ```
  {as_of, head: {name, state, live?: {ingress, revision, release}, revisions}, window,
   ingresses: [{name, note?, kind, public, system,
                target: {kind: label|revision|split, routes: [{via?, revision, release, weight?, observed?}]},
                entrances: {all, roots: [{root, kind, instanced, roles: [string]}]},
                outbound?: {target, host, dead_letters, since?},
                traffic: {open, opened_today, steps_per_second},
                created: {at, by?}, moved?: {at, by?, from, to}, log: [catalog.IngressMove],
                pending?: {to, staged_by?, staged_at},
                schedules: [{name, spec: {cron}|{every}, root, paused, next_at?, last?: {at, outcome: ok|failed, error?}, failing}]}],
   roles: [{role, admits: [domain.Admit]}]}
  ```

### App Spend

- **Type and loader.** `AppSpendView` (`web/src/design/data/spendViews.ts:190`),
  `appSpendLoaders(name, window, cut)` (`data/spend.ts:12-15` → `api/spend.ts:16`), read at
  `pages/app/Spend.tsx:68`.
- **Routes today (all O).** `GET /v1/admin/apps/{app}/stats?by=revision|ingress|actor|model&window=`
  (`stats.app`, `server.go:872`, `stats.go:70`): `statsJSON` (`stats.go:21`) rows with
  `spend.{model, tool, total, per_session}_micros`, `turns`, `steps`, `errors`, `calls`,
  `tokens`, `share`. `views/llm?app=`, `views/tools?app=` (`calls`, no cost:
  `read_view.go:97`). `view.configuration` (latest's `app.budget`, `app.steps`, `app.caps`,
  `actor.*.caps`). The quality hub (spend by component). `sessions.find?app=` (each meter).
- **No single route gives.** From `stats.app`, one read per cut: `rows` for `actor`, `model`,
  `revision`, `ingress`, no prior span, no `partition` or `quality` cut; `split` (model and
  tool micros). From `view.configuration`: `limits`. From the quality hub: `quality`. From
  `views/llm` (24h at most): `unpriced`. From `views/tools` (no money): `tools[].calls`. No
  route: `strip` across the five windows with priors; `rate`; `unit` (median and p95 per
  session, per turn, with changes); `capHits`; `chart`; `tools[].spent`; `top` with
  `perStep` series and `capped`.
- **Proposed.** `GET /v1/admin/apps/{app}/view/spend?window=24h|72h|7d|14d|1m&cut=actor|model|revision|ingress|partition|quality[&tz=]`
  (`view.app.spend`; §4, `2026-11-08-design-console-views.md:94`, additions `:70`), `operators(admin:read)`
  (`top[].label` becomes `external_id`, as main's name won):

  ```
  {as_of, head: {name}, window, cut, strip: [{window, spent_micros, prior_micros}], rate: (as views/spend),
   unit: {median_micros: {value, prior}, p95_micros: {value, prior}, per_turn_micros: {value, prior}, sessions: {value, prior}, turns: {value, prior}},
   quality: {spent_micros, prior_micros, components: [{name, spent_micros}]},
   cap_hits: {lines: [{key, counter, action, at, count}], sessions},
   limits: {revision, budget: {session_micros, soft_pct, wrap_pct, on_exhausted}, steps: {cap, grace},
            caps: [{counter, scope: actor|subtree|session, actor?, at, action: notify|tell|refuse|stop, key}]},
   split: {model_micros, tool_micros}, unpriced,
   chart: {start, bucket_ms, series: [{key, label, buckets, prior}]},
   rows: [{key, label, spent_micros, prior_micros, tokens_in, tokens_out, calls}],
   tools: [{name, calls, spent_micros}],
   top: [{id, external_id?, revision, actors, steps, spent_micros, capped, live, per_step_micros: [int]}]}
  ```

### App Revisions (the list), Compare, the app's Settings

The catalog views serve a revision, the draft, Releases and a release (wired); these three
pages need what none of them carries.

- **Revisions list** (`RevisionsView`, `web/src/design/data/revisionsViews.ts`, `api/revisions.ts`
  `revisionsList`). Today: `GET /v1/admin/apps/{app}/revisions` (`revisions.list`, O: the
  history only), `view.configuration` (one revision at a time), `draft.review`,
  `view.releases`. No single route: every revision's `published_at` and `published_by`, note,
  the labels and ingresses on it, the sessions pinned and running, the change counts against
  its parent, its warnings; the draft's summary; the unpublished releases; the keys the search
  suggests. Proposed `GET /v1/admin/apps/{app}/view/revisions` (`view.revisions`; §4,
  `2026-11-08-design-console-views.md:86`):

  ```
  {as_of, app,
   draft?: {base_revision, base_moved, release, next, staged_by, staged_at, note,
            changes: [{key, change, from, to}], warnings: [], blocks: [], ingress_moves: [{ingress, from, to}]},
   unpublished: [{version, created_at, created_by}],
   revisions: [{number, release, published_at, published_by, note, labels, ingresses, sessions: {pinned, running},
                changes: {added, changed, removed, release?: {from, to, files}, first?}, warnings}],
   keys: {in, keys}}
  ```

  (the benchmark profile stays with the quality module's heat map).
- **Compare** (`CompareView`, `api/revisions.ts` `compare`). `view.configuration` diffs a
  revision against its parent only. Proposed `GET /v1/admin/apps/{app}/view/compare?a=N&b=M`
  (`view.compare`; §4, `2026-11-08-design-console-views.md:88`):
  `{as_of, a: {revision, release}, b: {revision, release}, keys: [{key, change, from, to}], files?: [{path, change, plus, minus}]}`.
- **The app's Settings** (`AppSettingsView`, `web/src/design/data/settingsViews.ts`). Today:
  `view.drift` (only the keys that differ from latest's pin), `view.capabilities` (declared
  against granted), `GET /v1/admin/apps/{app}/settings` (the documents), `schedules.list`.
  No single route: the environment document's keys with value, pinned value, setter and
  since; the document's version and last put; the schedules with their runs; the live
  ingress; the placement. Proposed `GET /v1/admin/apps/{app}/view/settings`
  (`view.settings`; §4, `2026-11-08-design-console-views.md:92-93`):

  ```
  {as_of, app, state, live: {ingress, revision}, latest: {revision, published_at, published_by},
   document: {version, updated_at, updated_by},
   keys: [{key, type, value, pinned?, default?, set_by: boot|put|pause, since}],
   capabilities: <view/capabilities' readings>,
   schedules: [{name, spec: {cron}|{every}, ingress, root, overlap, paused, next_at?, last?: {at, outcome, error?}, failing}],
   placement: {placer, at}}
  ```

### Quality: a cell's grades, and a session's Quality

The quality module's views serve the hub, the evals matrix, an eval, the monitors, a monitor,
the experiments, the benchmarks and the probes (wired). Two pages need what no one route
gives (the experiment, a benchmark, a run and a cell have routes and are the console's own
remaining mapping, not a backend ask):

- **A cell's grades** (the Evals matrix's drawer: one eval × one live revision over the
  window). No route lists a cell's grades. Proposed
  `GET /v1/admin/apps/{app}/view/quality/evals/{eval}/grades?revision=&window=&limit=&after=`
  (the module's `view/{rest}`): `{as_of, eval, revision, window, threshold, readable_n, cell:
  {mean, n}, items: [grade row as view/quality/evals/{eval}'s recent grades], next?}`.
- **A session's Quality** (`pages/session/Quality.tsx`). `GET
  /v1/admin/apps/{app}/view/quality/sessions/{id}` exists, but it hangs under the app (the
  session page knows only the id: a second read to learn the app), and it lacks each grade's
  `threshold` and `readable_n`, the session's `external_id`, head, labels and step count.
  Proposed `GET /v1/apps/{app}/sessions/{id}/view/quality` (a session reader's, `ledger.read`, through
  `Session.view`) or an operator route that resolves the app from the id, adding `app`,
  `external_id`, the session head as `view/overview`'s, and per grade `threshold`,
  `readable_n`.

Also lacking on the served quality views: no view carries a session's `external_id` (grades
name sessions by id); the heads carry no app state or ingress; the evals matrix's rows carry no
matcher (`when`, `once`, judged) and an open experiment only as `experiment_open` (no id or
question); a monitor's `toggled` and the list's prior week's spend; a probe's fork point is a
ledger position, not a step; the experiments list gives a case total, not tuning and
confirmation apart.

### Found while mapping the served views

Fields the wired pages draw that their one view does not carry today (the page omits them;
each is an addition to a served view, not a new one):

- **The environment's name** (every head's eyebrow and breadcrumb, the `--env` in the
  recipes): the node knows none. The console names the environment by its own host; a
  recipe's `--env` then carries the host, which the CLI does not know. A node setting
  (`--env-name`, on `views/home`'s head and every view's) would close it.
- **`view/overview`** (the session's): a held call's **step** (the step that holds it); the
  answer's **result schema** (`params` is the call's declared params); the session's
  **graded by** count, **memory notes** and **documents** count (the quality, memory and
  artifacts modules' views own them: a summary line each on the overview, or the page
  drops them for good).
- **`view/overview`** (the app's): the **sheet** (`sheet.get` is its own route; the page says
  nothing rather than claim the release ships none).
- **`views/home`**: a held call's `may_answer` is absent on the home's needs (the session's
  view sets it), so the home cannot offer Approve.
- **The catalog views** carry no `as_of` (the console stamps the arrival); `view/configuration`
  carries no key **origin** (default, environment, override: it merges the three documents),
  no **description**, no revision **publish facts** or **labels**, and the draft's `next`,
  `staged_by` and `staged_at`; `view/release-tree` and `view/release-diff` no `created_at`,
  `created_by`, `sdk` or manifest. **Bug:** `usecase.CheckCounts` has no json tags, so
  `view/releases` sends `check` as `{"Blocking":0,"Warnings":0}` where the handoff says
  `{blocking, warnings}`.
- **`usecase.SessionActor`**: the inbox's waiting count (above).

## 7. What the console will not ask for

- **No mutation routes beyond the existing ones**: a page's verbs are the routes the CLI
  uses (`PUT caps`, the call's answer, unpark, terminate, archive, the draft's publish
  and discard, a schedule's pause and resume, a monitor's on and off, an experiment's
  run, confirm, promote, abandon, a candidate's drop and restore, a benchmark's run,
  keep and skip on a gather, the post to a root). Composition (a new monitor, a new
  eval, a candidate's overlay) is the CLI's; the console shows the recipe with the
  current values filled in, so field names should be stable.
- **No merged histories**: node runtime events stay the node's; the ledger stays the
  session's; there is no audit log to join them.
- **No price sheet on an app's page**: it is the provider's, under the environment's
  Settings.
