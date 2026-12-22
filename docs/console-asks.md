# The console: what it asks of the runtime

This file is the console's side of `docs/console-handoff.md`. The handoff is the backend
telling the console what the runtime changed under it; this is the console telling the
backend what its pages need and the views do not serve. The console writes the rows; the
backend answers them in the handoff, a section per wave, as it did for H1 to H3. A row
closes when the field is served and the console has wired it: it then moves to the closed
list below with the commit or the handoff section that served it. A row that turns out to
be served already is not an ask; it goes to the console's own to-dos.

Checked 2026-11-10 against `main` at 500a26c1 (the backend's truth: H1 to H4 merged) and
the console as committed on `design-kit` at ee908191, which is behind `main` by H2 and H4.
Where this file and the code disagree, the code wins.

The backend's K1 wave (docs/console-handoff.md "Asks of 2026-11-10, K1") served S7, S8, S9,
S10, S12, A3, A4, A5, A6 and E4; the console wired them on `design-kit` the same day, and
they are in the closed list.

Priorities: **blocks** (a page or a section of one cannot be drawn), **degrades** (the page
draws, but says less or says something wrong), **nicety**.

## The old console is gone (2026-11-11)

The Mantine console (`web/src/app`, `web/src/features`, `web/src/ui`, most of
`web/src/infra`, `web/src/test/fixtures.ts` and `node.ts`) is deleted, with Mantine, zod and
the PostCSS plugins it needed. The design kit's console is mounted at `/ui/` in its place
(`web/src/design/console/Console.tsx`): `/ui/` is the environment's Overview, then
`/ui/apps/{app}/…` (a session under its app, `/ui/apps/{app}/sessions/{id}/…`, as its routes
on the node are since the same day), `/ui/spend`, `/ui/nodes`, `/ui/settings`; there is no
environment-wide sessions page, and `/ui/sessions`, a session's old `/ui/sessions/{id}/…` or any
other path no page answers is a not-found page. The kit's story page is at `/ui/kit`. Nothing under `/ui/next` is kept. What
the old console could do and this one cannot yet is listed in `docs/console-pages.md`, "What
the old console did that this one does not yet". What the backend should know:

- **Files the Go side reads are kept where they were, and nothing else beside them.**
  `web/src/infra/api.ts` (`ui/ui_test.go` reads `API_BASE`), `web/src/infra/quality.ts` and
  `web/src/features/session/fork/checkShapes.json` (`quality_console_test.go`),
  `web/src/features/apps/configuration/jsonLocate.ts`
  (`cli/overlay_verification_test.go`, `TestAConfigurationKeyHasOneSpellingInTheSchemaTheCLIAndTheConsole`,
  reads its text), and the JSON under `web/src/test/fixtures/` (`web_fixtures_test.go`).
  `checkShapes.json` and `jsonLocate.ts` are now the only files in `web/src/features/`, and
  nothing in the console imports or reads them: the vitests that proved the probe's checks
  editor makes those shapes and the configuration editor's marker went with those editors, so
  the Go tests now hold files no console code uses. The fixtures likewise:
  no vitest reads them any more (the loader, `fixtures.ts`, is gone); `ARBOR_WRITE_FIXTURES=1`
  still writes them and the drift check still passes. Whether to keep, move or drop these is
  the backend's call; the console does not need them.
- **The invite link lands again (2026-11-11).** `directory.InviteURL`'s `/ui/join?code=…` is
  the console's `/join` (`web/src/design/console/Join.tsx`): it takes the code out of the
  address as it reads it, redeems it once through the client as an anonymous caller (`POST
  /v1/auth/redeem`, as the old page did), stores the token in `arbor.token` and lands on the
  Overview; a refused code shows the node's reason in plain words (`not_found.invite`,
  `conflict.invite_redeemed`, `auth.invite_expired` have their own sentences; any other code its
  reason) with a link to sign in with a token. The old page's optional name field is not
  rebuilt: the name the inviter gave travels in the invite.
- **Comments that name deleted files.** `cli/overlay_verification_test.go` names
  `web/src/features/session/fork/probeRequest.ts` (gone); `quality_console_test.go` names
  "the editor's test" beside `checkShapes.json` (gone).
- **`docs/console-handoff.md`'s opening is out of date.** It says the console "is being rebuilt
  in a session of its own" and points at `web/src/test/fixtures.ts` for which route each
  fixture came from; the rebuild is the console now, and that file is gone (each fixture's
  route is in `web_fixtures_test.go`).
- **The browser's token is written again (2026-11-11).** The bar's "you" is the node's `GET
  /v1/me` for this browser (through the client; the fixture on the mock source), and opens the
  sign-in drawer (`web/src/design/console/SignIn.tsx`, `?peek=sign-in`): who the node takes the
  browser for (subject, audience, scopes, partition), a token to paste (asked of the node's me
  first and stored in `arbor.token` only when it answers), and Sign out. A refused view's Sign in
  opens the same drawer. A loopback caller on the local profile still needs no token, and the
  chip shows who the node signed in. The drawer names `arbor admin token` (mint) and `arbor env
  token --env <env>` (print what `arbor env login` stored).

## Open asks

### Environment

| # | Ask | Route and field | The page today | Served today | Priority |
|---|---|---|---|---|---|
| E5 | A spend budget per window | `views/spend` and the app's `view/spend` `budget?` | The Tank on Spend draws no budget line: the view carries no cap for the window | Nothing to read: `domain.BudgetConfig` is a session's pool, `domain.Cap` scopes are actor, subtree and session (`domain/meter.go`); no setting holds an app's or the environment's money per day or month. Needs the owner's decision on the setting before a view can carry it | nicety |

```
// E5 (after the decision)
budget?: {key, micros, period: "day"|"month", spent_micros, action}
```

### App

| # | Ask | Route and field | The page today | Served today | Priority |
|---|---|---|---|---|---|
| A2 | A release's declarations and size on the list | `view/releases` `releases[].declarations`, `releases[].size` | Releases leaves out what a release declares and its size; a release's page reads its size from `view/release-tree` | `ReleaseViewRow` (`usecase/catalog_views.go`): version, digest, note, created, revisions, labels, check; `ReleaseTreeView` has `files` and `size`; `view/release-diff` has a declarations diff between two. No SDK version is recorded on a build (the catalog keeps none), so the SDK is not asked for here | nicety |

```
// A2
releases[]: {..., size, files, declarations: {roots: [name], schedules: [name], uses: [module]}}
```

### Session

**The ledger's storytelling is gone (2026-11-11).** The backend serves the narrative
(`view/activity`, AV) and the console draws it on the Activity page; the Ledger is the literal
record and `LedgerStory.ts` is deleted. S2, S3, S4, S5, S11 and S13 were served in AV and are
wired (the closed list). S1 and S6 are served too and stay open here only until the console
wires them: they belong to the Topology, the actor's page and Diagnostics, outside the
Activity brief that closed the others.

| # | Ask | Route and field | The page today | Served today | Priority |
|---|---|---|---|---|---|
| S1 | Participants on the topology and the actor | `view/topology` and `view/topology/actors/{name}` `participants[]` | A bound actor's principal is drawn as the participant's id, never their name, on Topology and the actor's page | `view/overview` `participants[]` (`usecase/session_views.go` `SessionParticipant`); `SessionTopology` and `SessionActorView` (`usecase/session_actor.go`) carry `actors[].principal` only | degrades |
| S6 | An exchange row's outcome and address | `view/diagnostics` `exchanges[]`: `status`, `latency_ms`, for `kind: http` `method`, `endpoint`, `path`, for `kind: model` `provider` | The exchanges table draws no status column and no latency, and an http row has no method or path until its exchange is opened one by one | `DiagExchange` (`usecase/session_diagnostics.go`): ref, kind, at, agent, actor, epoch, session_step, model, tokens, cost. The step read's `http[]` and `model[]` (`usecase/session_step.go` `StepHTTPCall`, `StepModelCall`) already hold each of these | degrades |
| S14 (served 2026-11-12: the listing shows a held call to a caller exactly when the node takes that caller's answer; the console still names the holder itself, which keeps working) | The waiting calls an operator may answer | `GET /v1/apps/{app}/sessions/{id}/calls` | An operator who is not a participant is listed no calls, though `view/overview` says `may_answer: true` for a call asked of the operators and the answer route takes the operator's answer. `@arbor/client`'s `session.answer(callId)` finds the holder through this listing, so it failed with "no call … waits on you in this session" (seen live 2026-11-11). The console now names the holder from the view (`answer(callId, a, {from})`), so nothing is blocked; a client without a view still cannot answer as an operator | `usecase/list_calls.go`: a call is listed only where the caller reaches the actor with `post` (`!posts` skips it before `MayAnswer` is asked); `Caller.Reaches` gives an operator `read` alone | P2 |
| S15 | A scheduled message is told apart from a delivered one | `view/chat` `streams[].inbox[]` (`deliver_at` is served) | An approval's timeout (`kind: wake`, `payload.kind: approval_timeout`, `deliver_at` an hour ahead) sits in the actor's inbox from the moment the call is held, and stays after the call was answered; the board reads it as something the actor was told. The console could dim a line whose `deliver_at` is ahead of `as_of`, but cannot tell one that was withdrawn | The item carries `deliver_at` and no word on whether it is pending, consumed or withdrawn | P3 |
| S17 | The Ledger's and Activity's views read forward from a position | `GET …/view/ledger?after=<pos>` and `GET …/view/activity?after=<pos>`: only what is newer than the position, in the view's own shape (whole rows; a row already shown that changed since is sent again), with the position to ask after next | Both views read from the newest step backwards only. The pages poll the newest page every five seconds, diff two snapshots to count what is new (`ledgerNewer`, `web/src/design/pages/session/Ledger.tsx`; `held.ts`), and on "show the new steps" read the newest page whole; on Activity that read replaces what was loaded, so earlier rows drop out of the list. With a forward read the pages stop polling: the ledger follow is the signal that there is more, and the view is read forward when the person asks or while Follow is on | `view/ledger` pages by `before_step`; `view/activity` by its own backwards cursor; neither takes a position to read after | P2 |
| S18 (served in PR 167: `pos` on every activity and act; open until the console reads it) | A position on Activity's activities and acts | `view/activity`: on each activity and each act, the `pos` of the ledger row it came from (an activity's the position of its newest row) | The page cannot say where it has read to, so it cannot ask S17's forward read or line an act up with the ledger follow's cursor. If the view already carries one, this row closes with the field's name | To be confirmed by the node's side: the Ledger view's rows carry `pos`; Activity's were not checked | P2 |
| S19 | How many acts are newer than a position | S17's forward read of `view/activity` with a count-only flag (`?after=<pos>&count=true`: `{acts, activities, next}` and no rows), if that is cheap to serve; else a frame of the view's own on the follow | The ledger follow's frames are steps, not acts, so the held indicator on Activity can say "new activity" but not "9 new acts" without reading the rows it is holding back | Nothing counts acts past a position | P3 |
| S20 | Knowing a row already shown has changed while its turn runs | What the ledger follow sends between steps for a running turn (the `agent` and `session` frames, the deltas), and whether that says an open row changed: a busy period's length, an open call, a hold answered | Once the poll goes (S17) nothing tells the page that an open row moved between steps. Until this is answered the pages re-read only their open rows on a slow timer, marked temporary in the code | To be answered by the node's side | P3 |
| S24 (served 2026-11-15 on branch `needs-state`: `state` on held needs; the ruling on the counts is open) | A need that already has its answer says so | On each need that is a held call, wherever the views list one (`view/overview` `needs_me[]`, the actor view's `needs[]`, the app's and the environment's lists): `state`, `waiting` or `answered`, from the reading `GET …/calls` uses since pull request 213. And a ruling on the counts: whether an answered need still counts in the `needs_me` tallies | Between an answer landing and the agent consuming it the views still list the call as a need, so the row offers Approve and Deny again and a second person's click gets the 409. With `state` the row stays, reads "answered, waiting for the agent" and offers nothing; dropping the need instead would make it vanish and come back if the agent parks before consuming. The console already holds its own viewer's answer from the write's response; this is for an answer given by someone else | `state` (`waiting` or `answered`) on each need that is a held call, in every view that lists one, by the calls listing's own reading (`usecase.CallAnswers`); the tallies are unchanged, an answered call still counts. Cost: two store reads (`PeekDue`, one `ActorLedger` page) per agent with a held call that a view lists, none for the sessions scanned, measured in `docs/console-handoff/2026-11-15-held-need-says-answered.md` | P3 |

```
// S1 (the overview's shape, SessionParticipant, read under the same rules as the overview's)
participants: [{id, subject, audience, role, name?, joined_at, left_at?}]

// S6
exchanges[]: {ref, kind, at, agent, actor, epoch, session_step, model?, provider?, tokens?, cost_micros,
              latency_ms?, status: "ok"|"error", code?,                      // an http status, or the error's code
              method?, endpoint?, path?}                                     // kind http
```

### Session: the Activity view, surveyed before the page is built (2026-11-11)

The backend's AV wave (docs/console-handoff.md "The Activity view, AV") serves S1 to S6, S11
and S13 above. Before building the page the
console read `view/activity` on the play node for the two sessions the backend named
(`seed-coding.cb223d2e…`, an agent with a workspace; `seed-team.7dcd8e78…`, three children and
a join), as text and as JSON. The account reads well: the coding session is a page a person
can follow from the message to the commit, and the team session shows the children under the
acts that started them. What follows is what the page cannot draw, or would draw wrong, from
the body as served. The follow-up wave already announced (`follows`, `expecting`,
`cause.schedule`, a crashed turn's causes, `activity.mechanical`, lifecycle messages in words)
is not repeated here; V7 and V8 depend on it.

V1 to V9 were served the same day (docs/console-handoff.md "The Activity view, AV", *Since the
merge*) and the page is built on them (2026-11-11, `web/src/design/pages/session/Activity.tsx`,
docs/console-pages.md §3.8.4a): they are in the closed list. V11 to V18 were served in the second
survey's wave (docs/console-handoff.md "The second survey, V11 to V18") and wired the same day:
they are in the closed list too. V10 stays open.

| # | Ask | What the body has today | Why the page needs it | Priority |
|---|---|---|---|---|
| V10 | A session with a hold and one with a failure to build against | Neither of the two sessions has a held approval, a parked or crashed turn, a refusal or a judgement, so `needs`, `failure`, `tone`, the `judged` act and `quiet[]` were not seen on a real body | Two more seeds named in the handoff (a held `ws_push` or approval left unanswered; a turn that fails and parks), or the ids of sessions on the play node that have them | blocks the page's review, not its build |

One thing that looked like the app's or the runtime's and not the view's: in the team session
`don-quixote-trans` ran `remember` (result `remembered: true, version 1`) and then `recall` of
the same key in the same turn, which answered `found: false, keys: []`. If a note written in a
turn is not readable until the step commits, the tool's reply should say so; if it should be
readable, this is a defect. (Answered in the handoff: the two calls were in one model response and
the recall raced the write; a response's recalls now run after its remember and forget calls. The
play node's `seed-team` session predates the fix and still reads *Recalled …: not found*.)

Agreed already and not asked again: the console draws `lead` and `rest` as they come, the
node's verbs are the page's verbs, commit order is the Ledger's job, and the session's pages
become Overview, Topology, Activity, Chat, Ledger, Quality, Diagnostics.

### Quality

| # | Ask | Route and field | The page today | Served today | Priority |
|---|---|---|---|---|---|
| Q1 | A case row's number and grades | `view/quality/experiments/{id}/cases` (and every cases page) `items[].number`, `items[].grades` | The experiment's Cases section is absent: the console does not map the rows without a number and a grade (`web/src/design/data/api/quality.ts` `experimentViewOf`) | `CaseRow` (`module/quality/view.go`) carries the slice, source and marks, not the grades `Case.Grades` holds (`module/quality/case.go`); a case's number exists only on the session quality view's `replay.case_number` (`module/quality/view_quality.go`) | blocks (the section) |
| Q2 | A candidate's change against its base | `view/quality/experiments/{id}` `candidates[].changes` | A candidate's lines say the value each key sets, never the value it replaces | `CandidateView` (`module/quality/report.go`): the candidate's `overlay` and `keys` | nicety |
| Q3 | An eval row's condition | `view/quality/evals` `rows[].when` | The matrix row says no condition; the eval's page reads its matcher | `EvalRow` (`module/quality/view_quality.go`): eval, version, threshold, readable_n, monitors, experiment_open, cells; the matcher is `Eval.Matcher` | nicety |

```
// Q1
items[]: {..., number, grades: [{eval, version, scalar, passed?}]}

// Q2
candidates[]: {..., changes: [{key, from?, to}]}    // from: the base revision's value; absent when the base leaves it unset

// Q3
rows[]: {..., when: "<the matcher in a line>"}
```

### CLI

The console hands complex or rare writes over as a command; these have no command to hand
over, or a stale one.

| # | Ask | Command | The page today | Served today | Priority |
|---|---|---|---|---|---|

### Sign-in and identity (2026-11-11)

The console's own sign-in (the token drawer, `/ui/join`) is now a development node's only, read off `me.dev`
(`docs/console-pages.md` "Sign-in"); a deployment signs people in through its own identity provider.

| # | Ask | Route and field | The page today | Served today | Priority |
|---|---|---|---|---|---|
| I1 (served and wired 2026-11-12: `capabilities.auth.sign_in.url`; the refused page links to it as given, with no way back added, since what an issuer expects of one is not agreed) | Where does an unauthenticated browser go on a deployment with an outside IDP? | A sign-in address the deployment configures, read by anyone: `GET /v1/capabilities` (public) `auth.sign_in?: {url}`, the console sending the browser there with its page as the way back | A view refused with `auth.unauthenticated` or `auth.forbidden` on a node that is not a development node says plainly that signing in is the deployment's, and offers nothing: no link, no redirect is invented | Nothing: the authenticator chain (`auth.Chain`, `--auth`) names no sign-in page, and `capabilities.auth` is `{chain, tiers, audiences}` (`httpapi/identities.go` `getCapabilities`) | degrades |
| I2 (served and wired 2026-11-11: `capabilities.dev.enabled` on the public `GET /v1/capabilities`, present on a development node alone) | The node's mode where `me` refuses | `GET /v1/capabilities` (public) `dev?: true`, as `me.dev` says it | `GET /v1/me` answers a browser with no token (the anonymous audience holds `sessions:read` by default, `auth.SessionScopes`), so the mode is known; but a held token the node no longer takes (a wiped play node), or a deployment whose `--audience-scopes` takes `sessions:read` from anonymous, gets a refusal, and then the console cannot tell a development node from any other: it keeps the token drawer reachable from the chip and the refused page, and `/ui/join` is not found | `me.dev` (`httpapi/me.go`), behind `me.get`'s `sessions:read`; `capabilities` carries no mode | degrades |
| I3 (served and wired 2026-11-12, as a top-level `me.name`, not `identity.name`: the chip shows it) | A development token's display name in `me` | `GET /v1/me` `identity?: {name}` for a token minted with `name` | Acting as someone minted with a name, the bar's mark keeps the name the console asked for, but the chip (the node's `me`) shows the subject, `dev-ana` | `POST /v1/dev/tokens` takes `name` only to make the subject (`domain.DevTokenRequest`); the token carries no name and `me.identity` is a managed identity's row alone | nicety |

## Not asks: the console's own to-dos

Each is served on `main` and dropped or not drawn by the console as committed (ee908191).
The handoff's index ("Handoff follow-ups of 2026-11-10, in one list") is the full list of
what H1 to H3 made available; these are the ones the checks above touched.

- **Nodes: a store's address, a node's and a placement's placer, a placement's store.**
  Served since H1 row 12 (`usecase/env_nodes.go`: `stores[].address`, `nodes[].placer`,
  `placements[].placer`, `placements[].store`); `web/src/design/data/api/env.ts` drops them
  ("no address: the view does not give one", "no store or placer"). Also `process.series`
  (H3), which the mapper skips ("the reflection holds the latest numbers only").
- **The breaker's history.** `arbor.breaker.transitions` (dimensions `breaker.circuit`,
  `breaker.state`) is stored like every metric (`telemetry.MetricStore.Record`), so
  `GET /v1/admin/metrics/series?name=arbor.breaker.transitions&breaker.circuit=<key>&agg=sum`
  draws a circuit's changes; the current state is already `views/attention`'s provider item
  and `views/settings` `circuits[]`.
- **Diagnostics: the exporter's link.** `exporter.trace_url` and `turns[].trace_url` (H1 row 10)
  are not mapped by `web/src/design/data/api/diagnostics.ts`.
- **The journal's H1 and H2 fields.** Not mapped: `sent[].deliver_at` and the inbox's
  `due_at` (H1 row 1), chat items' `for` (H1 row 2), `rows[].bound` and `rows[].remembered`
  (H2 row 2), the step read's `state.before` and `state.diff` (H2 row 1), the actor's
  `memory.notes` and `ledger.totals` (H1 rows 13, 8).
- **Settings and Deployments' authors.** `access.invites[].invite_expires_at` (H1 row 6;
  `settings.ts` still says "the directory keeps no expiry") and `view/deployments`
  `labels[].moved_by`.
- **A case's slice.** `CaseRow.slice` is served (`module/quality/view.go`); only the number
  and grades are asked (Q1).
- **A key's type on the app's Settings.** `GET /v1/admin/settings/schema` (`settings.schema`)
  gives every key's type; the page can read it beside `view/settings`.
- **A revision's publish facts.** `view/revisions` rows carry `published_at`, `published_by`,
  `labels`, `ingresses`, `sessions` and `warnings` (`usecase/app_revisions.go`); the revision
  page can take its head from its row there rather than leave it out.
- **The session's clock: its advance verb and the replay's clock.** `POST
  /v1/admin/sessions/{id}/clock/advance {by}` (operators, `admin:write`; refused
  `conflict.clock_fixed` unless a fork, a replay's or a `--dev` node's session) is a simple
  verb with a light form (a duration) a fork's or a dev session's page could offer; the replay's
  `advanced_ms` and `timers` (`POST /v1/apps/{app}/sessions/{id}/replay/next`, and a quality cell's replay
  and `repeats[]`) could say "the fork's clock advanced 1h, 1 timer fired" beside `end_reason`;
  the ledger's `clock_advanced` fact could mark the timeline. The head's `clock_offset_ms` is
  wired (the session's head says `clock +1d`); the rest is not (docs/console-handoff.md "A
  session's clock").
- **The ledger rows' H2 facts.** `rows[].changed`, `bound`, `remembered` and `closed` are on
  `view/ledger` (H2) and still unmapped by `web/src/design/data/api/ledger.ts` (the row's
  state keys are not served, so the sentence says *Updated its state* off the `arbor.state`
  note).
- **Stale comments.** `sessions.ts` ("an archived row's outcome … the view carries none":
  served, H1 row 5, and mapped), `diagnostics.ts`'s header (a delivery's count is
  `delivered`, mapped).

## Closed

| Ask | Served by |
|---|---|
| C3 Remove an ingress | Served as its own command, `arbor ingress rm <ingress> --yes [--note] [--app]` (handoff row C3). Deployments' *Remove it* step now quotes it (with `--yes`: it cannot be undone) in place of the draft route (`web/src/design/pages/app/Deployments.tsx`), 2026-11-11. |
| S2 `acted_for` on the ledger's rows | Served in AV: `rows[].acted_for` (always a list) and the step read's `row.acted_for`. The Ledger's row marks the step with the shielded person (`ActedForMark`) and the step's Commit lists "acted for ‹name›" (`web/src/design/data/api/ledger.ts` `ledgerStepOf`, `credentialedIn`). |
| S3 Actor names on the step read | Served in AV: `view/ledger/{step}` `names`. The step read names senders and addressees by them, so a step page opened by URL names everyone; the timeline's row lends names only to an older capture (`ledgerStepDetailOf`). |
| S4 The actors in tree order with their kinds | Served in AV: `roster[]` on the step read (and `view/topology/actors/{name}`). The step read gives the stepping actor its lane (tree order, as the timeline's) and kind (`ledgerStepDetailOf`); the actor's page does not read it yet. |
| S5 A call answered in a later step reads held | Served in AV: `rows[].calls[].state` done or answered with `result_step`, and the step read's `calls[].state`. The Ledger's *called* line says the state and *result at step N* (a link); a held step's Request and Response read its answer off `result_step` and that step's result (`LedgerRow.holdOf`), never by inference. |
| S11 Turn totals and a turn read | Served in AV: `view/ledger` `turns[]`, whole wherever they fall. The turn's page reads its summary (what woke it, its outcome, its steps, span and cost, its activity) and its rows; the pages' turns merge by actor and epoch (`data/ledger.ts` `mergePages`). |
| S13 What the ledger still leaves to inference | Served in AV: `consumed[].answers`, `woke.serves`, `speaker.name`. The Ledger's *consumed* line says *answering ‹call›* and a person by their name; the turn's page says the hold a serving turn serves. Nothing is inferred any more: the inference went with `LedgerStory.ts`. |
| V1 The model call as an act of its own, always | Served in AV's follow-up (docs/console-handoff.md "The Activity view, AV", *Since the merge*); wired on the Activity page 2026-11-11: every model call is a `said` act with its model, tokens, cost and time; the act's meta line and the drawer's Request and Response (`refs.exchange`). |
| V2 Every act names the steps that recorded it | Served in AV's follow-up (docs/console-handoff.md "The Activity view, AV", *Since the merge*); wired on the Activity page 2026-11-11: `steps` on every act but `judged`; each act links to the Ledger at its first step, and the Ledger's rows link back by `rows[].activity`. |
| V3 People as a part, with a name | Served in AV's follow-up (docs/console-handoff.md "The Activity view, AV", *Since the merge*); wired on the Activity page 2026-11-11: `people[].subject` and `name`, a `person` part with its id; drawn by name with its role and audience in the title. |
| V4 Actors named in a clause are `actor` parts | Served in AV's follow-up (docs/console-handoff.md "The Activity view, AV", *Since the merge*); wired on the Activity page 2026-11-11: `waited` names the children as `actor` parts; each a link to its page with its lane. |
| V5 An act sits in the activity it happened in | Served in AV's follow-up (docs/console-handoff.md "The Activity view, AV", *Since the merge*); wired on the Activity page 2026-11-11: an inline child's late close is an act of its parent's activity (`Saw`); no act has an empty verb (the mock's tests hold it). |
| V6 A workspace opened reads as opened | Served in AV's follow-up (docs/console-handoff.md "The Activity view, AV", *Since the merge*); wired on the Activity page 2026-11-11: `workspace` on the open; *Opened the workspace … on `app` at `<branch>`* drawn as served. |
| V7 One telling of the same thing at every depth | Served in AV's follow-up (docs/console-handoff.md "The Activity view, AV", *Since the merge*); wired on the Activity page 2026-11-11: the framework tools told by what they did, their JSON behind `mechanical`; the mechanics filter hides them. |
| V8 A stop says who asked and why | Served in AV's follow-up (docs/console-handoff.md "The Activity view, AV", *Since the merge*); wired on the Activity page 2026-11-11: `end_reason` and `limit` on a heard stop, drawn as served (*Was stopped: idle for 5m00s*). |
| V9 The activity's totals | Served in AV's follow-up (docs/console-handoff.md "The Activity view, AV", *Since the merge*); wired on the Activity page 2026-11-11: the activity's `tokens_in`, `tokens_out`, `model_calls`, `tool_calls`, `duration_ms`, in its header. |
| V11 An asked act's steps are the asker's own | Served in the second survey's wave (docs/console-handoff.md "The second survey, V11 to V18"); wired 2026-11-11: an act's `steps` are runs of its own actor's session steps, the workspace's in `served`; the step link and the act's label read them as served (the mock's tests hold every run to its actor's rows). |
| V12 A quiet run in words | Served in the second survey's wave; wired 2026-11-11: each `quiet[]` run is a muted line of its `lead` (*Took 3 turns that changed nothing*) and its steps; the page's own wording is gone. |
| V13 How many activities the session has | Served in the second survey's wave; wired 2026-11-11: the controls' count is the view's `total` (*12 activities, 4 bookkeeping hidden*, *…, 6 loaded* while older pages remain); the line the page counted under the account is gone. |
| V14 A `judged` act names the grade it reads | Served in the second survey's wave; wired 2026-11-11: `grade.id` (`refs.grade`) links the act to the session's Quality with the grade's drawer open (`?peek=grade:<id>`, `paths.sessionGrade`); the session Quality page now keys its grades by the served `grades[].id` (`data/api/quality.ts` `sessionQualityOf`). |
| V15 A held call does not read as running | Served in the second survey's wave; wired 2026-11-11: an approval is one `asked_person` act (`type: approval`), drawn on the attention edge while held, in the node's bad tone when denied or timed out; its verb opens the call's Request and Response; the wait is said once, in the node's rest clause. |
| V16 A judgement sits in the activity it judges | Served in the second survey's wave; wired 2026-11-11: a judgement's `window`, `steps` and `turn`; it links to its window's steps like any act, and the served-bodies test now holds every act to non-empty steps. |
| V17 A relay's messages in words | Served in the second survey's wave; wired 2026-11-11: a copy (`copy {kind, type, from?, from_kind}`) drawn a size down in the softer ink with the copy icon; its reads are bookkeeping as served. |
| V18 A need always says why and who can answer | Served in the second survey's wave; wired 2026-11-11: the needs block leads with `needs.prompt` (quoted when the app's, plain when the node's) and says who may answer from `needs.to` (*anyone who may post to it* for `anyone`); the page's *Waiting for … to approve …* is gone. |
| S7 Content in short on the ledger's rows | Served in K1: `consumed[].preview`, `sent[].preview`, `calls[].args_preview\|result_preview\|error\|duration_ms`, `model {provider?, model, text_preview?, tool_calls, tokens_in, tokens_out}`. The console takes them as served (`web/src/design/data/api/ledger.ts` `ledgerStepOf`; a JSON preview read for its telling value, `said`), and dropped the second read of `view/chat` a page and its join (`withChatPreviews`). A call's `error` stands as its result's words, marked bad; the model's name and tokens and a call's duration are on the step's icon title and in the drawer. |
| S8 A step's own summary | Served in K1: `rows[].summary` (the `arbor.summary` note, `ctx.summary`). It leads the step's sentence (`LedgerStory.sentenceOf`) and a served call's fold. |
| S9 A call's results on the row that recorded them | Served in K1: `rows[].results[]`. The page says *Ran ‹tool› → ‹result›* from the step's own results and no longer infers the step a tool ran on (`contextOf`'s `ranAt` and `handedAt` are gone); an answer's result is the *Got* clause's words. |
| S10 What woke a turn, and a served call's callee | Served in K1: `rows[].woke` and `marks[].served_by`. A turn's *woken by* is read off `woke`; an answer is paired with its hold by `woke.call_id`; a hold names its serving actor by `served_by` (by name) and folds that actor's turn under it; a hold that names no actor (an approval, a client tool) folds nothing and says no one. What is still inferred is S13. |
| S12 The ledger page by steps, not positions | Served in K1: `?before_step=&limit=` (steps), `next: {before_step}`; `before` gone. The console's cursor is `{beforeStep}` (`LedgerCursor`), a page is 200 steps (`LEDGER_PAGE_STEPS`, was `limit=1000`), *Load earlier steps* and the deep links (`?at=`, `?step=`, a turn's page) read back by it, and the mock pages the same way. |
| A3 A short summary of the app | Served in K1: the overview's `head.summary`, `views/apps` `apps[].summary` (`sheet_line` gone). The Apps list (rows, search, drawer) and the Overview's intro use it; the console's first-paragraph cut (`appSummaryOf`, `sheet.ts` `summaryOf`) is gone, a generic sentence standing in when it is absent. |
| A4 A line of description per actor | Served in K1: the overview's `sheet.actors[] {name, kind, place, description?}`. About this app's actor rows show the description under the line. |
| A5 Who may speak to each root, per ingress | Served in K1: `view/deployments` `ingresses[].entrances.roots[].roles [{role, admits}]` (under `entrances`, not on the ingress). Each root names its roles and whom they admit; the app-wide role map sentence is kept only for an older node whose roots carry no roles. |
| A6 The node's public origin on the deployments view | Served in K1: `view/deployments` `origin?`. An ingress's addresses begin with it; the `<node>` placeholder and its note stay when it is absent (the node has no `--public-url`). |
| E4 The node's public URL | Served in K1: `views/settings` `source.public_url?` (a *public URL* fact in the environment Settings head) and the recipes listing's `callback_url?` (Settings › Recipes shows the callback whole when given, the path and its note when not). |
| `mcp.call` in the step read | The step read's `recorded` carries the step's entries as recorded, an `mcp.call` event among them (`tools/mcp/mcp.go` `recordCall`); `credentialedIn` in `web/src/design/data/api/ledger.ts` reads it. A typed `mcp[]` beside `http[]` is not served; ask for it here if the drawer wants one. |
| The chat view's `next` with `before_step: 0` | d960a038 ("the journal's pages end at the first step": `view/chat`'s page that holds the first step takes the session's opening and is the last). One case remains: an opening of more than 1000 rows before the first step (`toStart`, `usecase/session_ledger.go`) still sends `next` with `before_step: 0`; the page should treat that as the end. |
| An explicit "running a turn" flag | Served: `actors[].receiving` (`domain.Receiving`: a live lease and an open epoch), the head's `state: running`, and `steps.turn.receiving` (`usecase/session_views.go`); `words.ts` reads `receiving`. |
| E1 Unpriced calls as an attention item | Served in PR 163 (`views/attention` `kind: unpriced`); wired in PR 173 (attention's drift and unpriced kinds on the Overview's Needs me). |
| E2 Tunable drift as an attention item | Served in PR 163 (`views/attention` `kind: tunable_drift`); wired in PR 173 (attention's drift and unpriced kinds on the Overview's Needs me). |
| E3 Sessions needing someone on an app's row | Served in PR 159 (`needs_me_sessions` on `views/home`, `needs_me.sessions` on `views/apps`); wired in PR 173 (an app's row counts the sessions that need someone). |
| A1 A session's labels wherever a row names one | Served in PR 159 (`labels` on `view/spend` `top[]` and on every `needs_me[]` item); wired in PR 173 (labels on needs and on Spend's costliest sessions). |
| A7 Sessions over time, for the strip above the list | Served in PR 144 (`view/sessions` `opened[]`); wired in PR 172 (the Sessions strip draws the node's opened buckets). |
| S16 The ledger page that holds a given step | Served in PR 169 (`view/ledger?around_step=N`); wired in PR 177 (a link to a step opens the Ledger's page around it, and later steps by the forward read). |
| S22 An act has a key that does not move | Served in PR 183 (`key` on every act of `view/activity`; the activity's id stable in PR 170); wired in PR 187 (links, the opened acts, the drawer, the rows and the count of new acts use the key). |
| S23 The Ledger row's link to its act names it by key | Served in PR 194 (`rows[].activity` is `{id, key?}`, `key` the act's key on `view/activity`; `act` is gone); wired in PR 207: the row's *in Activity* link is `?activity=<id>&act=<key>` (`web/src/design/pages/session/LedgerRecord.tsx`, `ledger.ts`). |
| S21 An interrupted call says so on the needs lists | Served in PR 151 (`interrupted` on every needs list); wired in PR 164 (interrupted needs on the Overview, the actor's page and the app and environment lists; Nodes reads one view). |
| C1 Set and unset a tunable | Closed by PR 160 (the `arbor admin config` commands exist); the console's lines quote them since PR 166. |
| C2 Manage identities | Closed by PR 160 (the `arbor admin identities` commands exist); the console's lines quote them since PR 166. |
| C4 `arbor release --help` names both kinds | Closed by PR 160 (`arbor release --help` names both ingress kinds); the console's lines say so since PR 166. |
| S25 A view says which path served it | Served in PR 222 (`served: {by, cause?}` on `view/ledger` and `view/activity`); wired in PR 231 (the follow's pace reads the latest read's `served`: every signal on `fold`, one a second on `reference` or when nothing is said; the 3,000-step threshold and the long-session poll are gone). |
