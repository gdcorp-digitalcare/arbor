# Access: step 4 of the refactor

**Design · built · written by the owner with Claude sessions.**

> **The gateway removed (2026-11-06).** The Gateway stream this brief names is a root's
> stream, an exposed root's only, and a partition's source is the session declaration's,
> not a gateway's. The design that removed it is `docs/2026-11-06-design-exposure.md`: the session
> declaration (`bundle({ session: { roles, partition, exposed } })`) says how an app's
> sessions are made and which roots the outside reaches, each root's `.participants` is
> its gate, and the ingress carries the protocol and the outbound target.
> `docs/model.md` is the system as it is; the text below is the record as built.

> **Draft, 2026-10-04.** Step 4 of reshaping the code to `docs/core-model.md`:
> the tertiary tier at the edge. Identity is the kernel's. Access is coarse in
> the core and fine in the bundle's code. Three floors hold whatever a bundle
> does: a ledger is private, an emit addressed to one participant reaches no other,
> and a route nobody was granted is closed.

## 1. Where we are

- About 30 helpers each answer part of "who is this caller relative to this
  session", spread over `domain`, `usecase` and `httpapi`. Some are written in
  handlers.
- The read filter for participants is one rule applied route by route by about
  seven helpers. It works by letting a participant read the ledger and removing
  what they may not see.
- Two floors are not whole: a participant can read ledger rows, and an entry
  addressed to one participant is private on the live stream but readable through
  the ledger route.
- Module routes already do it the intended way: `usecase.ModuleAccess` resolves
  the caller and the scope once, and the route's action is checked before the
  module runs.

## 2. The design

**One caller.** The edge resolves a `Caller` once per request, the way module
routes do today, for every route:

```go
type Caller struct {
    Identity    domain.Identity  // a delegated one is the person's, its Actor who really called (4c)
    Kind        CallerKind       // operator | service | participant | outsider
    Participant *Participant     // id, role, subject: set when Kind is participant
    Scope       Scope            // app, partition, session it was resolved against
}

func (c Caller) May(action string) bool   // coarse: the role's grants; operators and services, everything
func (c Caller) ReadsLedger() bool        // operators, services, a role granted ledger.read
```

Every permission question becomes a method on it. The helpers go.

**The route table says who may call.** Each route declares one of: operators
only; a participant with an action; anyone signed in; public. Nothing is decided in
a handler. A route with no declaration does not build.

**What a participant reads.** A participant reads what the forest sent outside, not a
filtered ledger:

- the Gateway stream of each root they reach, live and from any earlier
  position, with each entry admitted by its audience;
- what they themselves posted;
- module routes their role was granted.

The ledger routes, exchanges, logs, costs by actor and an actor's state are
operators'. This makes two floors structural instead of filtered, and deletes
the allowlist machinery (`ParticipantReadsEntry` and its relatives).

**Roles.** A bundle declares roles: the seats (how many, who may take one, how)
and what each may do. Joining and admission run as edge middleware. The kernel
keeps a participant and its role as a label, and stamps the sender on every message.

**Fine decisions are the bundle's.** A behavior sees the sender on every
message and decides. It chooses the audience of everything it emits.

## 3. Parts

| Part | What |
|---|---|
| 4a | The `Caller`, resolved once at the edge for every route; the route table declares access; the helpers and the handler-level checks removed. Defects fixed on the way: park and retry error text reaching participants; invite codes stored in clear; `arbor run` writing to stores past the use cases. |
| 4b | A participant's read is the Gateway's history and their own posts. Ledger reads become operators'. The participant allowlist code goes. The RPG feed and the console's participant views move to it. |
| 4c | Roles, seats, joining and admission as one middleware; the kernel's participant operations reduced to participant and label. |

## 4. Decided (owner, 2026-10-05)

1. **A participant never reads the ledger. They read the outbox**, from the first
   entry to the latest, each entry admitted by its audience. The ledger is read
   by operators, and by whoever an app grants the action to (`ledger.read`, in
   the same grant vocabulary as module actions; granted to no role by default).
2. **Delegation is the authentication middleware's.** A service acting for a
   person presents its own credentials and a delegation context; an
   authenticator in the chain turns them into one identity for that person,
   carrying who really called as an attribute. The `as` parameter and the
   acting-for rule leave the caller and the use cases (and a request that
   still carries `as` on a session's or module's route is refused at the
   edge, `400 req.invalid.params`, naming the header: 2026-10-05). An identity may carry
   typed data for middleware on the other side (credentials a tool call needs
   downstream); the kernel does not look at it, and it is never written to the
   ledger: what is stored with a message is the principal.
3. **Words.** "Participant" everywhere; "member" is not used.

Tightened by the 4a build and kept unless the owner objects: only
`sessions:read_all` makes a caller an operator; an operator reads every session
but acts inside one only where granted.

## 5. Status

**4a built (2026-10-04).**

- **The `Caller`** is `domain.Caller` (`domain/caller.go`): `Identity` (the
  participant's own when acting for one), `Kind` (`KindOf`: service by the
  reserved audience, operator by `sessions:read_all`, participant by presence,
  else outsider; anonymous is never an operator or a service), `Participant`
  and its role's module `Grants`, `Scope`, `Acting`, and the `Session` it
  was resolved against, and `AnonymousOK` (the scope supports anonymous
  callers: 401 or 403 for an anonymous refusal, docs/model.md §4.1). Its methods are the rules, one each: `May`
  (coarse: operators and services pass, else `Holds`, or a module action
  by the role's grants), `Holds` (what the session's grants give the
  caller anywhere), `Reaches` (the route-mode rule on one actor),
  `MayOnSession`, `ReadsLedger`, `MayAnswer`, `ReadsBlob`, `Admits` (a
  Gateway entry's audience), `ActFor` (acting for a participant: a service
  always, an operator in `--dev`; posts, answers, root reads and module
  routes alike), `Poster`, `InstanceKey`, `AdmittedTo` (the app's
  audiences), `View`, `Against` (judged again on a newer read of the
  session, for streams and followers), and `ReadFilter`, the one seam every
  read a participant makes passes through (`Forest`, `Agent`, `Session`,
  `Park`, `Retry`, `Entries`, `Entry`, `Outbox`, `Steps`, `Logs`,
  `Instances`).
- **Resolved** once per request at the edge (`httpapi/access.go`, `admit`)
  by `usecase.Callers` (`Session`, `App`, `Resolve` for module routes, which
  replaced `usecase.ModuleAccess`; the `?as=` it once took is gone and
  refused, decision 2), and **passed explicitly**:
  every session use case takes it (`Do(ctx, caller, …)`; the session id is
  the caller's scope), as do `ParkedRoots`, `Tail` and `Blobs` (new: the
  SSE tail and the blob routes' decisions moved out of the handlers). A
  test in process resolves its callers with `App.Callers`. `CreateSession` builds
  its app caller (`domain.AppCaller`) from the identity in ctx: an app
  caller needs no store.
- **The route table** declares access on every route (`httpapi.Access`,
  pinned by `TestRouteAccess`; `New` panics on a route without one):
  operators with an operator scope (45 routes: admin, ledger, costs, unpark,
  caps, fork with `sessions:read_all`, the sessions listing, builds), a participant
  with actions (15: session, logs, participants list, roots, posts,
  answers, calls, blobs, exchanges, tails), anyone with a scope (5:
  create, join, leave, identify, me; and `sessions.find` with
  `?mine=true`), module (5, the module route's own action), public (2). `When` variants carry the two
  request-dependent ones (`sessions.find ?mine`, `build.run` publish or
  release). No handler decides access.
- **Removed:** about 37 helpers (`Identity.ReadsAnySession`, `Operator`,
  `RequireOperator`, `RequireAudience`, `ReadsJournal`; `Session.Allows`,
  `AllowsAgent`, `AllowsAny`, `MayRead`; `CallerViewOf`, `PosterOf`,
  `ActAs`, `InstanceKeyFor`, `ListenerAdmits`, `MayAnswerListing`,
  `Answerer`, `operatorAudience`, the five `ParticipantReads*`/`SeesAgent`
  functions, `ModuleCaller`; `usecase`'s `requireOperator`, `readsCode`,
  `actingAs`, `mayReach`, `visibleForest`, `agentVisible`,
  `visibleInstances`, `seenAgents`, `visibleLedgerEntries`, `visibleSteps`,
  `visibleLogLines`; the edge's `requireScope`, `anyOf`, `admits`,
  `outboxDataFor` and the handler checks in `findSessions`, `runBuild`,
  the blob handlers, `tailEvents`, `tailRoot`) and the twelve
  `RequireOperator` calls in use cases. Kept: `PresentParticipant` (the
  participation lookup the stores use too).
- **Defects fixed:** a park's and a retry's reason and error (a provider's
  body) reached participants through the session, root, ledger and listing
  reads and a refused post (`TestAParticipantReadsNoParkCause`,
  `TestAParticipantReadsNoParkOrRetryCause`, `TestPostMessage_RejectedOnParkedAgent`);
  invite codes are stored as `code_hash` on all three stores (existing
  invites are invalidated); `arbor run` posts, follows, tails and ends
  through the use cases (`TestRunGoesThroughTheUseCases`); the second
  acting-for rule is gone (`TestModuleAccessResolvesTheCallerAndTheScope`);
  and, from the live run (docs/2026-10-04-report-live-rpg-kernel.md D7), a
  participant's session read carried the pinned definition: a participant now reads
  the session without params or grants (`TestAParticipantReadsNoDefinition`);
  ids, the app and revision, status, participants, labels (control data,
  public by contract), meter and caps stay.
- **Audit of `Routes()`:** every read a participant can make passes the filter;
  the participants list and the session's participants are not filtered
  (the conversation's parties), as before.
- **Deviations from §2:** `May` is the coarse question (operators and
  services pass), but at one actor an operator reads everything and posts,
  tails or ends only where the session grants it (or, in `--dev`, acting
  for a participant), so an instance stays its participant's; the service reaches
  every actor. An admin-class scope alone no longer makes a caller an
  operator of sessions or modules (only `sessions:read_all` does); a
  service without `sessions:read_all` now reads any session.

**4b and 4c built (2026-10-04).** The words follow decision 3: `Caller.Member`
is `Caller.Participant`, the kind `member` is `participant` (`CallerParticipant`),
the route class `Members`/"member" is `Participants`/"participant", the
artifacts module's `MemberCaller` is `EdgeCaller`; the stored audience form
`member:<pid>` (`EntryFor`, `domain.ForMember`), the SDK's `sender.principal:
'member'` and the memory module's `by: "member:<subject>"` predate 4a and
stay (they are data and the SDK's surface, not this part's).

- **The outbox read** (4b, decision 1). `CoordinationStore.OutsideSince`
  (memory, SQLite, Postgres `outside_since`; `coordtest`
  `OutsideReadsTheGatewaysPostsAndFacts`, `OutsideRefusesADoneContext`; the
  memory store's `FailNext("OutsideSince")`) is the session's exchange with
  the outside from position `after`: every outbox row a Gateway binding of
  the session carries, delivered to its stream or not (the durable rows the
  pump appends, never For none), every `user_msg` and `client_event` posted
  to one of its actors from outside, and its participant facts
  (`participant_joined|left|identified`, which the participants list shows
  every reader anyway). `usecase.ReadOutbox` reads it as the caller: an
  emitted entry of an actor it reaches, admitted by its audience
  (`Caller.Admits`: all, its role, itself; operators and services every one
  but none; a role granted `ledger.read` is still a participant here), a
  `call_waiting` without arguments, schema or correlation for one who may
  not answer (`Caller.OutboxPayload`); a post to an actor it reaches; the
  facts. An actor it reaches is a root whose gate admits its role (post or tail on it, as the
  post path asks) and that root's subtree; a reply with no `for` reaches everyone who may read
  that root, not everyone in the session. Kept from the ledger read before 4b: a participant reads the other
  participants' posts to a root they share (the conversation), but an
  external call's `complete` answer only when they posted it. `Next` is
  the last position fetched (hidden entries included, so the cursor never
  stalls), `More` a full page. Route: `GET /v1/apps/{app}/sessions/{id}/outbox`
  (`outbox.read`, participant + `session.read`; `?after=`, `?limit=` up to
  1000, `?agent=` one actor's line), `{entries: [{pos, entry: emitted|posted|fact,
  agent, kind, payload, for?, at}], next: {after}, more}`; `?follow=true`
  streams `entry` frames (id = position) and the reached exposed actors'
  `delta`/`tool_progress`. The root tails (`roots.tail`, `events.tail`) are
  the same Gateway entries continuing: their stream ids are `{pos}-0`.
  `arbor session outbox --session <id> [--after]` reads it, `arbor session follow` follows it.
- **Uploading is its own grant** (owner, 2026-10-05). `POST /v1/apps/{app}/sessions/{id}/artifacts`
  (the attachment upload; not the artifacts module) is a participant route needing
  `session.upload` (`domain.ActionUpload`), a role's `may` like `ledger.read`
  (`session` is the kernel's second grant namespace, which no module may take); the
  route's declaration and `usecase.Blobs.Put` ask the same question (`Caller.May`),
  operators and services pass, and a role that may post but was not granted upload is
  refused 403 with a reason that names `session.upload`. It replaces the old rule
  (the route admitted a role that posts anywhere, the use case demanded post on the
  whole session).
- **The ledger is not a participant's.** `ReadLedger` (and its follow),
  `ReadLogs`, `GetExchange` and `ReadCosts` refuse anyone who does not read
  the ledger (`Caller.ReadsLedger`: operators, services, or a participant
  whose role is granted `ledger.read`, `domain.ActionLedgerRead`, in the
  module actions' vocabulary: `may: ['ledger.read']` or `'ledger.*'`; no
  role holds it by default; `ledger` is the kernel's grant namespace, which
  no module may take and the linter does not warn about). The route table
  says so: `ledger.read`, `logs.read`, `exchange.get` and `costs.read` are
  participant routes needing `ledger.read` (operators and services pass
  `May`); `sessions:read_all` now holds `sessions:read` at the edge.
  `ReadFilter` keeps only what the participant read models need: the
  forest it reaches, an agent row without its state or projection's call
  arguments for calls it may not answer, the session row without its
  definition, a park or a retry without its cause.
- **Deleted:** `ReadFilter.Entries`, `Entry`, `Steps`, `Logs`, the
  `message`/`event` allowlists and `Outbox` as a ledger filter (its rule is
  `Caller.OutboxPayload`), the read filter in `ReadLedger`, `ReadLogs` and
  `ReadCosts`, and their tests (`TestParticipantReadsTheConversation`'s row
  table, the approval-event cases, `TestAParticipantsLedgerIsTheConversation`,
  `TestReadLedgerHidesAnotherInstance`,
  `TestReadLedgerCursorAdvancesPastHiddenRows`, restated on the outbox).
- **Consumers.** The RPG feed reads `ReadOutbox` as the caller (the player,
  the GM, an operator), not the ledger as the house; the roll tool emits
  its roll with an audience (`domain.StepCall.EmitFor`, new): an open roll
  one `rpg.roll` entry for all, a secret roll one entry for all with no
  numbers and no reason and one `ForRole("gm")` with the numbers. A request
  whose `expires_at` passed unanswered reads as timed out (the
  `call_timed_out` fact is the journal's). The house still reads the
  ledger for one thing: the chronicler's recorded `recap` call (an ended
  evening's recap exists only in the journal). The console's chat tiles
  read the outbox (`useConversationLive`); its operator views keep the
  ledger. `arbor chat` already read the tail.
- **The floors as a test** (`TestTheFloorsHoldOnEveryRouteAParticipantReads`):
  every GET route of `httpapi.Routes()`, called as a participant with each
  path parameter filled (and `?follow=true`, `?mine=true`), returns no
  step, recorded entry, another participant's whisper, entry for no one,
  actor state or definition; the routes she reads are pinned (`calls.list`,
  `capabilities.get`, `events.tail`, `me.get`, `outbox.read`,
  `participants.list`, `roots.get`, `roots.tail`, `sessions.find` with
  `?mine`, `sessions.get`). Writing it found the projection carrying held
  calls' arguments to a participant; the read filter now screens the
  projection too.
- **Roles in one seam** (4c). `domain.Seats` (the session and the manifest it
  pins) decides every seat: `Join` (role exists; self-join: signed in, the
  role joined by self, admitted by audience or attribute, the caller's own
  audience; invitation: `session.grant`, an audience the inviter may hand
  out), `Leave` (oneself or `session.grant`), `Identify` (oneself with the
  session token's proof, or `session.grant`), `Open` (the roles a seatless
  caller may take, which `Caller.View` lists). The three participant use
  cases are that seam then the kernel's operation. What stays in the
  stores is what must be atomic: the seat count under concurrency (`max`,
  checked inside `JoinParticipant`'s write, `coordtest`
  `ParticipantsConcurrentJoinsAtMax`) and one present seat per subject
  (`PlanJoin`, `PlanIdentify`), plus never reusing an id. The creator's seat
  at creation is still chosen in `CreateSession` from the settings
  (`AppSettings.CreatorRole`): creation is not a join through the seam.
- **Delegation is authentication's** (decision 2). `as=` and
  `Caller.ActFor`/`Acting` are gone from the caller, the use cases
  (`Callers.Session(ctx, sessionID)`, `ModuleRequest` without `As`) and the
  routes. `auth.Delegation` wraps the node's authenticator chain (every
  node, an authenticator added with `WithAuthenticator` too): the caller authenticates as
  itself; with `X-Arbor-On-Behalf-Of: <subject>` it must be a service, or
  an operator on a `--dev` node, judged with its scopes as the node's
  authorizer gives them (`auth.Delegate`); the subject must resolve
  (`auth.Subjects`: a managed identity that is not revoked, else a present
  participant of a session of this deployment); the result is ONE
  identity, the person's (its audience and attributes; its scopes the
  authorizer's by its audience), with `Identity.Actor` (`domain.IdentityRef`:
  subject and audience only) who really called. The kernel stamps it as
  before: speaker from the person's seat, `posted_by` from `Actor`. An
  in-process caller builds it with `domain.Delegated(person, actor)` (the
  RPG house acting for a player). Tests restated on delegation: domain
  `TestADelegatedIdentityIsThePerson` (was `TestActFor`) and the caller
  table's delegated case; auth `TestDelegationTurnsAServiceAndASubjectIntoThePerson`,
  `TestSubjectsResolveManagedIdentitiesAndParticipants`; httpapi
  `TestPostingOnBehalfOfAParticipant`, `TestAnswerCallPerCallAddressee`,
  the roots test's operator delegation outside `--dev`; usecase
  `TestPostMessage_AServiceActsAsAParticipant` and the other `call(...,
  "p2", ...)` uses (through `auth.Delegate`), `TestOperatorDelegatesForAParticipantInDev`,
  the module route's delegated caller; the e2e's signature answered for
  Bo; the RPG app's roller (since retired with its Go binary).
- **The identity's extension.** `Identity.Ext []domain.Ext{Type, Data}`
  (`ExtOf`, `WithExt`): opaque typed data for middleware on the other side.
  The kernel never reads it, and it is never persisted: what is stored with
  a message is the principal (subject, audience, actor). `Ext` formats,
  marshals and logs as its type only, and `Actor` is an `IdentityRef`, so a
  delegated identity carries the person's extension, never the service's.
  Intended use: credentials a downstream tool call needs are resolved by an
  outbound interceptor (a tool source or a module's call path the
  deployment wires) from a store the deployment provides, keyed by what the
  extension carries; Arbor ships the seam, not an implementation. Pinned
  by `TestAnIdentitysExtensionIsNeverPersistedLoggedOrExported` (no ledger
  row, step, session or agent row, outbox entry, span or log line of a
  session driven over HTTP by an identity carrying one holds its data).
- **Deviations.** Costs by actor moved with the journal: `costs.read` is a
  ledger reader's (before: `admin:read` at the route, the read filter in
  the use case). The outbox read carries participant facts beside what the
  roots sent (the RPG feed and the console show who came and went; no new
  information: the participants list is every reader's). The live stream
  for posts is the outbox follow (`?follow=true`), which polls like the
  ledger follow; a root's SSE tail carries only its Gateway entries.
  `call_answered` and `call_timed_out` are the journal's; since the P2 pass
  (2026-11-09) the loop also emits `call_waiting`'s closing counterpart on
  the outbox, `call_settled` (`{call_id, tool, reason, agent_id, settled,
  to?}`), so a participant learns a call is settled from a fact (test:
  `TestAHeldCallsSettlementIsAnOutboxFact`).

## 6. The partition claim

**Decided with the owner 2026-10-11** (`docs/history.md`, the capstone's build order, item 9): a partition claim
on a minted participant token, read by a gateway source; the BFF decides once,
and the node refuses an open, a post or a partition-scoped read anywhere else
(`auth.forbidden`). **Built 2026-10-11.**

- **The claim.** A user token may carry `partition` (the JWT claim, beside
  `sub`, `aud`, `scopes`): the one partition its holder stands in. The BFF
  mints it (`auth.InPartition(key)`, an option of `Issuer.MintUserToken`, for
  a BFF minting in Go; `arbor admin token --partition <key>` from
  the secret); no route of the node mints a bound token (the identity routes
  mint managed identities' tokens, which carry none). `Verify` reads it onto
  `domain.Identity.Partition` ("" = none) and refuses a malformed one
  (`auth.unauthenticated`); no authenticator invents one. A delegated
  identity keeps the actor's claim (`domain.Delegated`): a bound service
  acting for someone stays bound.
- **The one rule.** `domain.Identity.StandsIn(partition) error`: nil without
  a claim, or when the partition is the claim; otherwise `auth.forbidden`,
  the detail `{field: "partition", code: "partition_claim", value: <the
  claim>}`. No partition at all (a session or an app that has none) is
  outside every claim. The claim is a fact about the token, not a scope: an
  operator's or a service's token with a claim is bound by it too; a token
  without one behaves exactly as before. The rule narrows, never widens.
- **Where it is asked**, never in a handler:
  - `domain.ResolvePartition` (every open, `CreateSession` and the
    partition address's open): whatever the gateway's source, the
    partition an open lands in must be the claim's; an app with no
    partition refuses a bound caller.
  - `usecase.Callers.Session`: a session outside the claim is refused
    before any finer check (reading, following, joining, posting,
    answering, the admin routes by session, a fork, a module route at the
    session's scope); `not_found.session` still comes first.
  - `usecase.Callers.Partition` and `Resolve` (its `standing`): a module
    route at partition scope; at the app scope, where the module picks
    the place from `?partition=` or `?session=` (the memory module's
    `/notes`), a bound caller names its own partition or a session in it,
    and naming neither is the app, outside the claim (`Callers.appPlace`).
  - `module.Serve`: the resolved scope's partition, or at the app scope the
    `?partition=` the request names (an in-process caller of `Serve` is held
    too).
  - `usecase.FindSessions`: a bound caller's listing (the operator's and
    `?mine=true`) is narrowed to its partition, and `?partition=` naming
    another is refused; `usecase.ListPartitions` lists the claim's alone.
  - `usecase.GetPartition` and `usecase.CompareSessions` (both sides).
  - The edge (`httpapi` `admit`, P2 pass 2026-11-09): an operator route that
    names no session and no partition is no partition's, so a bound token is
    refused there before its handler (`StandsIn("")`), unless the route is
    declared `Narrows` (its use case judges the claim: `sessions.find`,
    `partitions.list`, `sessions.create`, and `traces.query`, which admits a
    bound caller by `session_id` alone, resolved through `Callers.Session`).
    Test: httpapi `TestAPartitionClaimRefusesTheOperatorWideRoutes`, and the
    end-to-end test's operator-wide reads.
  The partition address's post reaches its running session through
  `Callers.Session`, and its open through `ResolvePartition`, so both hold.
- **The gateway source.** `gateways[].partition.from: identity.partition`
  (beside `input`, `identity.subject`, `identity.attr:<name>`): the open
  takes the partition from the claim; a caller without one is
  `auth.forbidden` (the detail `{field: "partition.from", code:
  "partition_claim", value: "identity.partition"}`), and an input naming
  another partition is `req.invalid.params` on the input (the app said the
  claim decides; the identity's other sources overwrite the input instead).
- **Views.** `GET /v1/me` carries `partition` when the token has one; the
  client's `me()` (`Me.partition`); `arbor env login` says "bound to
  partition <key>" (and `--json` a `partition`); the console's token dialog
  shows a `partition <key>` badge beside the scopes.
- **Tests.** domain `TestIdentityStandsIn`, `TestResolvePartitionFromTheClaim`,
  `TestResolvePartitionTheClaimNarrowsEverySource`,
  `TestDelegatedKeepsTheActorsClaim`; auth `TestUserTokenCarriesThePartitionClaim`
  and the malformed claim at mint and verify; usecase `TestPartitionClaim_*`
  (open, every source, the partition address, `Callers.Session`, the
  listings, the partition's state, compare, module scopes); module
  `TestServeHoldsThePartitionClaim`; httpapi `TestGetMeShowsThePartitionClaim`;
  end to end `TestThePartitionClaimHoldsAtTheEdge` (every refusal over HTTP,
  operator and participant, and the admissions inside) and the client's
  `TestTheClientSDKPartitionClaim`; cli `TestAdminTokenPartitionClaim`,
  `TestEnvLoginShowsThePartitionClaim`; the console's `TokenDialog.test.tsx`.
- **Left out.** The operator-wide reads that name no session or partition
  (metrics, views, stats, the fleet, the catalog's routes) are refused to a
  bound token rather than narrowed to its partition (since 2026-11-09): the
  metrics and the spans carry no partition facet to narrow by, and the
  catalog is the app's, not a partition's. A managed
  identity's token (`--auth users`) carries no claim (bind such a person with
  `identity.attr:<name>` instead). An anonymous session token carries none.
  Who may mint a bound token is whoever holds the secret, as for every token.
