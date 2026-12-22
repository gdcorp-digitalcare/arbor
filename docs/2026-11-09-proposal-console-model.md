# The console, from the model up

**Proposal · stands · written by the owner with Claude sessions.**

Proposed by the agent, 2026-11-09; attention levels await the owner's stamp. The
owner stamped the top ten gaps (§7) the same day, and six of them, the session's,
landed on 2026-11-09 (Pass A): a held call's deadline, prompt and recipient (§7
item 1); a closed session's outcome (2); live or replay (4); the budget's mode, on
exhausted and the caps (6, with item 10's caps in the spend card); a pending retry
(7); the agent's own words (8). Their rows name the page they landed on. The views
carry them; the node does not yet return every one (the backend handoff lists
which).

The console's pages were designed from their cards (`docs/2026-11-07-design-console-pages.md`) and
the views they read (`docs/2026-11-08-design-console-views.md`). Both start from the operator's job,
so a property of the model that no card names is invisible: nobody decided to
leave it off, it was never on the table. This document starts from the other end.
It lists the entities of the model, every exported field of each, and says for each
whether the console should show it, how loudly, and on which page.

Where the fields come from: the Go structs, read on `main` at `e3cb2907`
(2026-11-09). This branch's own copy of the Go predates the exposure change (the
gateway is gone, `Manifest.Session` declares roles, partition and exposed roots),
the placement field on the session and the trial → replay rename; the cards follow
`main`, so this document does too. Where a field exists only on the wire (the
route's JSON, `httpapi/handlers.go`), the row says *wire*.

Files read for the rows (on `main` unless marked): `domain/` `session.go`,
`session_decl.go`, `definition.go`, `outcome.go`, `agent.go`, `agentstate.go`,
`inbox.go`, `held.go`, `park.go`, `step.go`, `message.go`, `ledger.go`,
`coordination.go`, `participant.go`, `admit.go`, `identity.go`, `binding.go`,
`meter.go`, `cost.go`, `budget.go`, `steps_cap.go`, `capability.go`,
`capabilities.go`, `archive.go`, `artifact.go`, `fork.go`, `import.go`,
`manifest.go`, `settings.go`, `outbound.go`, `intercept.go`, `fleet.go`,
`tunables.go`; `catalog/` `catalog.go`, `ingress.go`, `label.go`, `draft.go`,
`prompts.go`, `settings_docs.go`, `settings_schema.go`, `provider.go`, `spend.go`;
`directory/directory.go`; `usecase/list_nodes.go`, `usecase/read_costs.go`;
`httpapi/handlers.go` (`sessionJSON`, `agentJSON`, `heldJSON`, `parkJSON`,
`retryJSON`, `roleJSON`, `callerViewJSON`), `httpapi/ledger.go`
(`ledgerEntryJSON`, `stepJSON`), `httpapi/views.go` (`StatsView`, `SessionView`,
the costs view, `LedgerView`); `telemetry/facets.go`, `telemetry/telemetry.go`,
`telemetry/samples.go`; `module/memory/store.go`, `module/outbound/store.go`,
`module/schedules/store.go`, `module/quality/` (entity structs by name); and on
this branch `web/src/design/data/views.ts`, `appViews.ts`, `topologyViews.ts`.
Not read in depth: `runtime/` (what a step commits is read from `domain/step.go`
and `domain/meter.go`), the other use cases, the modules' fields. A `CODE:` note
marks where the code and the documents disagree; the code wins.

## 1. How to read it

Each entity gets one line of what it is, then a table:

**Property** is the Go field, with the wire name in brackets where it differs.
**Shown?** is whether a stamped card or view shows it today (*yes*, *partly*, *no*).
**Attention** is the proposal, one of five levels:

| Level | Means |
|---|---|
| **primary** | answers the page's question; seen first, above the fold, large |
| **secondary** | the next thing read: the band's cards, a table's main columns, the head's facts |
| **tertiary** | facts, quiet text, drawer rows; there when looked for |
| **peek** | only in a drawer, a hover or a disclosure; never on the page's face |
| **never** | not shown in the console: internal, derivable from something shown, or the CLI's |

A level is for one entity on one page: the same field can be primary on one page
and peek on another, and **Where** names the page (its § in `2026-11-07-design-console-pages.md`) the
level is for; a second page follows a semicolon. A property not listed for a page
is *never* on that page. **Note** carries two kinds of flag:

- `GAP:` the cards and views do not show a property I believe matters;
- `LEVEL?:` the property is shown, but I think at the wrong level.

Abbreviations for pages: *S-Ov* the session's Overview (§3.8.3), *Topo* Topology
(§3.8.4), *Actor* the actor's page under it, *Ledger* (§3.8.5), *Chat* (§3.8.6),
*S-Q* the session's Quality (§3.8.7), *Diag* Diagnostics (§3.8.8), *A-Ov* the app's
Overview (§3.7.1), *Sess* Sessions (§3.7.2), *Dep* Deployments (§3.7.3), *Rev*
Revisions (§3.7.4) and *Rel* its releases, *Q* the app's Quality (§3.7.5), *A-Sp* the
app's Spend (§3.7.6), *A-Set* the app's Settings (§3.7.7), *Home* (§3.1), *Apps*
(§3.2), *Spend* (§3.3), *Nodes* (§3.4), *Set* the environment's Settings (§3.6).

## 2. The kernel

### 2.1 Session

A keyed run of an app's tree of actors, pinned to one revision for life: what an
operator opens, watches and ends. `domain.Session`, with the pinned
`domain.Definition` embedded.

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `ID` (`id`) | `<placement>.<uuid>` | the session's address | yes | tertiary | S-Ov; Sess | the label is the name; the id is for copying |
| `Placement` | string, from the id | which store holds it | yes | tertiary | S-Ov; Sess | LEVEL?: the head sentence (*placed store-east*) makes it primary and Sess gives it a column; with one placement it is noise. Show it only when the environment has more than one placement |
| `ExternalID` (`external_id`) | string | the calling system's own key for it (a ticket number) | partly | secondary | Sess (search); S-Ov (facts) | Sess §3.7.2 (landed 2026-11-09): a mono, quiet column, matched by the search with the label and an id's start, and the drawer's first fact (`rows[].externalId`). S-Ov's facts and the palette are still a GAP |
| `EntryAgent` (`entry_agent`) | actor id | the root whose reply is the answer and whose outcome is the session's | no | tertiary | Topo | GAP (low): mark the entry root in the tree |
| `Definition.App` (`app`) | string | the app | yes | tertiary | S-Ov | the breadcrumb carries it |
| `Definition.Release` (`release`) | semver | the code it runs | yes | secondary | S-Ov | |
| `Definition.Revision` (`revision`) | int (rN) | code plus configuration, pinned for life | yes | secondary | S-Ov; Sess | |
| `Definition.Partition` (`partition`) | string | the key (tenant, customer) the session belongs to | yes | secondary | S-Ov; Sess | |
| `Definition.PartitionMode` (`partition_mode`) | `one`·`many`·`once` | whether the partition's sessions may run side by side | yes | tertiary | S-Ov | |
| `Definition.Build` | digest | the compiled code, by hash | no | peek | S-Ov (revision fact's drawer) | the release names it |
| `Definition.Manifest` | JSON | the tree as declared | no | never | — | read through Rel |
| `Definition.Params` (`params`) | JSON | what settings decided and the session pinned: models per actor, prompts, budget, roles | no | peek | S-Ov | GAP: "which model did this session actually run" has no home; the Rev tree shows the revision, not a fork's mark or an import's overlay |
| `Status` (`status`) | `running`·`closing`·`closed`·`archived` | where it is in its life | yes | primary | S-Ov; Sess | CODE: Sess's chips (running, waiting, parked, done, closed, archived) are not the kernel's set; *parked* is an actor's status, *waiting* is derived from held calls, *done* is a closed session's outcome (§2.2). The view must name its derivation |
| `Kind` (`kind`) | `live`·`replay` | real traffic, or a replay an eval made | partly | secondary | Sess (filter); S-Ov (head) | S-Ov §3.8.3 and every session page's head (landed 2026-11-09): a replay carries a quiet *replay: of 0ee431f0@20* tag after its state and *replay of <id>* first in its fact line (`head.kind`, `head.replayOf`); nothing for live. Sess §3.7.2 (landed 2026-11-09): replays left out unless *Show replays* asks (`query.replays`), a quiet `replay` tag on the row and *replay: of …* in its drawer |
| `Grants` | []Grant (§2.10) | who besides participants may act on it | no | peek | S-Ov (participants drawer) | GAP (low) |
| `Labels` (`labels`) | map key → value | the app's declared tags, set by steps; `arbor.ingress` set by the platform | yes | primary | S-Ov; Sess (filters) | |
| `Meter` (`meter`) | counters (§2.15) | the sums of everything counted | partly | primary | S-Ov | only cost and steps reach the view; tokens and calls are per actor on Topo only |
| `Caps` (`caps`) | []Cap (§2.15) | limits on counters, session scope | partly | primary | S-Ov | S-Ov §3.8.3 (landed 2026-11-09): `spend.caps` carries every cap with its use, and the spend card's *of …* names the nearest by share used (*of 500 steps*, the money cap in its tooltip). The cap drawer with each threshold is still a GAP (§7 item 10) |
| `CreatedAt` (`created_at`) | time | when it opened | yes | secondary | S-Ov; Sess | |
| `ClosedAt` (`closed_at`) | time | when it closed | partly | secondary | S-Ov; Sess | read as *elapsed*; the instant itself is a fact |
| `ForkedFrom` (`forked_from`) | {session, at, as_of} | a fork's origin and the position it was taken at | no | secondary | S-Ov (head) | GAP: a fork diagnosed without its origin is half a story; link to the origin's Ledger at `at` |
| `Participants` (`participants`) | []Participant (§2.9) | everyone who joined, present or left | yes | secondary | S-Ov; Chat | |
| `Archive` (`archive`) | {ref, size, head, at} | where its archive file is | partly | tertiary | Sess (greyed row); S-Ov | Sess §3.7.2 (landed 2026-11-09): the archived chip shows the rows, greyed; the drawer says *archived 2d ago* (`rows[].archivedAt`) and the head the retention. When it will be purged is still a GAP |
| `Successor` (`successor`) | session id | the session that continues this one | no | secondary | S-Ov (head) | GAP: a `one`-mode partition hands over to its successor; the old session must link forward |
| `Predecessor` (`predecessor`) | session id | the session this one continues | no | secondary | S-Ov (head) | GAP: as above, backward |
| *wire* `budget_micros` | int | the money pool it pinned | yes | primary | S-Ov | is the *cap* of *spent of cap* |
| *wire* `steps` | {cap, grace} | the steps cap read from Caps | partly | secondary | S-Ov | S-Ov §3.8.3 (landed 2026-11-09): a `steps` cap in `spend.caps`, read like any other |
| *wire* `imported` | {digest, head, at, revision, label, replay, overlay, until} | an imported session's origin | no | secondary | S-Ov (head) | GAP: joins the fork line (*imported from archive … at …*) |
| *wire* `parked` | {agent_id} | a root the runtime parked (listing) | yes | primary | Sess (state) | read as the *parked* state |
| *wire* `me` | caller's view | what you may do here | partly | never | — | drives which verbs render, never shown as data |
| *wire* `roles` | role → {max, principal, join, admits} | the roles and who may take them | partly | tertiary | Chat (Join) | the seat picker reads it |
| *wire* `roots` | name → actor id | the exposed roots | yes | secondary | Chat | one tile per root |
| *wire* `instances` | def → rows | the instanced roots' rows | yes | secondary | Topo | |

### 2.2 Outcome

How a session ended, written once at close by its entry root or the sweeper
(`domain.Outcome`, the `outcome` event).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Status` | `succeeded`·`failed`·`cancelled`·`closed` | whether it ended well | yes | primary | S-Ov (closed state); Sess (state column) | S-Ov §3.8.3 and every session page's head (landed 2026-11-09): a closed session's state word is its outcome's status in its tone (`head.outcome.status`), and so is Sess's state column (§3.7.2, landed 2026-11-09: `rows[].outcome`). CODE: the session read (`sessionJSON`) does not carry it; it lives only as the `outcome` ledger event, so the view must lift it |
| `EndReason` | `resolved`·`transferred`·`closed_by_client`·`idle`·`max_lifetime`·`terminated`·`crashed` | why it ended | partly | secondary | S-Ov; Sess (filter) | S-Ov §3.8.3 (landed 2026-11-09): `head.outcome.reason`, the quiet line under the fact line when there is no summary; Sess's drawer the same. Sess filters by the outcome's status (`query.outcome`); a filter by the end reason waits for a select in the kit (seven values) |
| `Summary` | string | the root's own one-line account | yes | secondary | S-Ov | S-Ov §3.8.3 (landed 2026-11-09): `head.outcome.summary`, the quiet line under the fact line |
| `Artifacts` | []ref | documents the ending names | no | tertiary | S-Ov | GAP (low) |
| `Successor` | spec | the successor the root asked for | no | tertiary | S-Ov | the session's `Successor` link is the shown form |

### 2.3 Actor

An inbox, a ledger, a behavior and an outbox; an agent is the LLM case
(`domain.Agent`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `ID` (`id`) | string | the actor's address | partly | peek | Actor | the name is shown; the id for copying |
| `SessionID` (`session_id`) | string | its session | no | never | — | the page is the session's |
| `ParentID` (`parent_id`) | string | its parent; none for a root | yes | secondary | Topo (nesting) | |
| `Path` | `/{root}/…/{self}` | where it sits in the tree | no | never | — | the tree draws it |
| `DefinitionURN` (`definition_urn`) | `app:name:version` | which declared actor it is | yes | tertiary | Actor; Topo (drawer) | |
| `Modules` (`modules`) | name → config | its wiring: wake policy, lifetime, wiretap, tools | partly | tertiary | Actor | the card says *its definition*; show the wake policy and lifetime in words |
| `Status` (`status`) | `initializing`·`running`·`parked`·`closing`·`closed` | its lifecycle | yes | primary | Topo; S-Ov (mini) | |
| `State` | JSON | the behavior's private state | partly | peek | Actor; Ledger (step drawer) | the card shows it on Actor; LEVEL?: private by design (the projection is what an actor shows), so a disclosure, not the page's face |
| `Projection` (`projection`) | JSON | what the actor shows of itself | partly | secondary | Topo; Actor | the agent's part is §2.4; a library behavior's `shown` keys are not named by any card. GAP |
| `Epoch` (`epoch`) | int | which claim (turn) it is on | partly | tertiary | Topo (*turn 5*); Diag | |
| `LeaseHolder` (`lease_holder`) | node id | the node running it now | partly | tertiary | Actor | GAP: "which node is this on" is the first question when a node is sick; link to Nodes. Actor §3.8.4 (landed 2026-11-09): the State block's Claim (`claim.node`, epoch, since, held now or the last turn's); the link to Nodes waits for that page |
| `LeaseExpiresAt` | time | when that lease lapses | no | never | — | Nodes shows lost leases |
| `LastTurnAt` (`last_turn_at`) | time | when it last ran | yes | secondary | Topo (*last step and when*) | |
| `TurnCount` (`turn_count`) | int | turns it has taken | no | tertiary | Actor | |
| `FailedTurns` (`failed_turns`) | int | turns that crashed and resumed | partly | secondary | Topo; Actor | S-Ov shows a failed actor; a count above zero on a running actor (a flaky one that recovered) is not shown. GAP |
| `FinalEpoch` | int | its last finished turn | no | never | — | `receiving` is the readable form |
| `Meter` (`meter`) | counters | its own sums | yes | secondary | Topo (*own*, calls, tokens) | |
| `Subtree` (`subtree`) | counters | its and its descendants' sums | yes | secondary | Topo (*inclusive*) | |
| `Caps` (`caps`) | []Cap | its actor and subtree caps | partly | secondary | Actor | GAP: a child's allowance is a subtree cap; when it stops the child the parent page should show the cap it hit. Actor §3.8.4 (landed 2026-11-09): the spend card's *of …* and the State block's Budget, each cap with its soft and wrap-up lines (`spend.caps`) |
| `MaxLifetimeAt` | time | when the sweeper ends it, whatever happens | partly | tertiary | Actor | GAP: a deadline on a running actor is something an operator plans around. Actor §3.8.4 (landed 2026-11-09): the State block's Lifetime, *ends in 55m* (`lifetime.maxLifetimeAt`) |
| `Idle` | duration | how long it may go without a turn before it is ended | partly | tertiary | Actor | GAP: as above, with the time left. Actor §3.8.4 (landed 2026-11-09): the Lifetime's idle limit (`lifetime.idleMs`); the time left is not counted yet |
| `Granted` | []Address (§2.14) | addresses others handed it | partly | tertiary | Actor (bindings) | Topo draws peers; granted addresses (a peer group) are not named. GAP (low) |
| `Name` (`name`) | string | its handle among siblings | yes | primary | Topo | |
| `InstanceKey` (`instance_key`) | string | an instanced root's key | yes | secondary | Topo | |
| `StateRelease` | semver | the release that last wrote its state | no | peek | Actor | GAP (low): after an upgrade, a state written by an older release is the cause of odd behavior |
| `LedgerHead` | int | its own ledger's newest index | no | never | — | the step count is the readable form |
| `CreatedAt` (`created_at`) | time | when it was spawned | partly | tertiary | Topo (*first step*) | |
| `ClosedAt` (`closed_at`) | time | when it closed | no | tertiary | Actor | |
| `ClosedPos` | int | ledger position of its close | no | never | — | the Ledger marks it |
| *wire* `parked` | {reason, error, step, at} | why it is parked | yes | primary | S-Ov (needs me) | §2.6 |
| *wire* `retry` | {attempt, reason, error, due_at} | a retry wake pending after a provider outage | yes | primary | S-Ov (needs me); Topo | Topo §3.8.4, S-Ov §3.8.3 (landed 2026-11-09): `retry` on the actor; the state reads *Retrying 2 of 5 · in 12s* (the tree, the mini topology, the graph's node and hover card, the drawer), *Retries exhausted* once spent, which joins needs me as a failed item |
| *wire* `held` | []HeldCall | calls waiting on someone | yes | primary | S-Ov | §2.5 |
| *wire* `receiving` | bool | a turn is open on it now | yes | secondary | Topo (*doing*) | |
| *wire* `relay` | bool | it is a shipped relay | yes | tertiary | Topo (kind mark) | |
| *wire* `definition` | string | its definition's name | yes | tertiary | Topo | |

### 2.4 Agent state and projection

What the agent loop keeps between steps (`domain.AgentState`, under the `arbor` key
of the actor's state), and what it shows of it (`domain.AgentProjection`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Phase` (`phase`) | string | the bundle's own phase marker (*triage*, *drafting*) | yes | secondary | Topo; S-Ov (mini) | Topo §3.8.4 (landed 2026-11-09): `says.phase`, in the drawer's Says block |
| `Summary` (`summary`) | string | what the actor was made for, in a line | yes | secondary | Topo (drawer); Actor | Topo §3.8.4 (landed 2026-11-09): `says.summary`, in the drawer's Says block. Actor §3.8.4 (landed 2026-11-09): the State block's Says |
| `Status` (`task_status`) | {text, at, by} | what it says it is doing now | yes | primary | Topo (*doing*) | Topo §3.8.4, S-Ov §3.8.3 (landed 2026-11-09): `says.status`, the state cell's second line in place of the kernel's *turn N* (the tree, the graph's node, the mini topology), and first in the drawer's Says block |
| `Skills` | loaded skills | which skills it has loaded | no | tertiary | Actor | GAP (low) |
| `Tools` | tool set | the tools offered to the model now | no | tertiary | Actor | GAP: progressive loading means "could it call X at step 20" is not in the definition |
| `Held` | {calls, items, answers} | the held calls and what came back | yes | primary | S-Ov | §2.5 |
| `Join` | pending join | children it is waiting on | yes | secondary | Topo (*doing*) | Topo §3.8.4 (landed 2026-11-09): `says.waitingOn`, *waiting on lookup-order* in the drawer's Says block |
| `Children` | reported children | which children reported | no | tertiary | Actor | |
| `Inbox` (`inbox`) | {refuse, reason, message, at, by} | roles whose messages it turns away | partly | secondary | Topo; Chat (tile) | Topo §3.8.4 (landed 2026-11-09): `says.refused`, *refused 2 messages, the last from employee* in the drawer's Says block. Chat's tile is still a GAP: a root refusing a role makes a participant's post bounce; the tile must say so before they type |
| `Calls` | {count} | tool call ids handed out | no | never | — | bookkeeping |
| `Shown` | key → JSON | a library behavior's own projection keys | no | tertiary | Actor | GAP: a relay's or A2A actor's state the console cannot read otherwise |

### 2.5 Held call

A recorded call waiting on a human or the outside (`domain.HeldCall`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `CallID` (`call_id`) | string | the call's id | yes | peek | S-Ov | needed by the answer route |
| `Tool` (`tool`) | string | which tool is waiting | yes | primary | S-Ov; A-Ov | |
| `Reason` (`reason`) | `approval`·`client`·`external` | what it waits for | yes | secondary | S-Ov | |
| `Arguments` (`arguments`) | JSON | what the model asked the tool to do | yes | primary | S-Ov | the thing approved |
| `Prompt` (`prompt`) | string | the tool's own reason for asking | yes | primary | S-Ov | S-Ov §3.8.3, A-Ov §3.7.1 (landed 2026-11-09): `prompt` on the held item, the needs-me row's second line in place of its arguments, and above the arguments in the answer drawer |
| `To` | {participant, role, operators} | who is asked to answer | yes | secondary | S-Ov; A-Ov | S-Ov §3.8.3, A-Ov §3.7.1 (landed 2026-11-09): `to` on the held item in words (*asked of the operators*) on the row's meta line and in the answer drawer |
| `Params` | JSON Schema | a client tool's answer form | yes | peek | S-Ov (answer drawer) | |
| `Correlation` | string | an external job's reference | no | tertiary | S-Ov | GAP (low): the id to look up in the other system |
| `TokenHash` | hash | the completion token's hash | no | never | — | private |
| `Dynamic` | bool | the tool asked at run time | no | never | — | |
| `RequestedAt` (`requested_at`) | time | since when | yes | secondary | S-Ov (*since*) | |
| `ExpiresAt` (`expires_at`) | time | when it times out unanswered | yes | primary | S-Ov; A-Ov; Home | S-Ov §3.8.3, A-Ov §3.7.1 (landed 2026-11-09): `expiresAt` on the held item, *expires in 4m* at the right of the row's meta line, in the warn ink under ten minutes. Home's is still a GAP |

### 2.6 Park and retry

An actor stopped by policy, read from its park event (`domain.Park`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Reason` | `crash`·`max_retries`·`parked_resume`·`request_invalid`·`invalid_reply`·`stalled`·`max_turn_duration`·`cap_reached` | why it stopped | yes | primary | S-Ov; Topo | |
| `Error` | string | the cause in plain words | partly | secondary | S-Ov | the view has `reason` only; the sentence should ride with it |
| `Step` | int | the step it parked at | no | tertiary | S-Ov (link to Ledger) | |
| `At` | time | when | yes | secondary | S-Ov (*since*) | |
| `RetryAttempt` | int | which retry it is on | yes | secondary | S-Ov | Topo §3.8.4, S-Ov §3.8.3 (landed 2026-11-09): `retry.attempt` of `retry.of`; see §2.3 `retry` |
| `RetryAt` | time | when the next retry wakes it | yes | primary | S-Ov | Topo §3.8.4, S-Ov §3.8.3 (landed 2026-11-09): `retry.at`, *in 12s*; see §2.3 `retry` |
| `RetryExhausted` | bool | retries are spent; only an operator brings it back | yes | primary | S-Ov | S-Ov §3.8.3, Topo §3.8.4 (landed 2026-11-09): `retry.exhausted`, *Retries exhausted* in the bad ink, and a failed item in needs me with Open step |

### 2.7 Step

The unit of commit: what one step consumed, recorded, sent and became
(`domain.Step`; its envelope `domain.StepCommit`; the stored row `domain.TurnStep`;
`domain.Note`, `domain.Send`, `domain.ChildSpec`; a recorded call's cost
`domain.CostCall`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Step.Consumed` (`processed`) | []seq | the messages it took in | yes | primary | Ledger (drawer: *consumed*) | |
| `Step.Recorded` (`entries`) | JSON | the result it recorded: the model call, the tool call and its answer | yes | primary | Ledger (drawer) | |
| `Step.Notes` (`notes`) | []Note | the behavior's typed notes (`loop.context_compacted`, `arbor.state`, `arbor.labels`) | partly | tertiary | Ledger (drawer) | the labels note is the *label set* mark; others are not named. GAP: see the loop's events, §2.11 |
| `Step.Send` | []Send | everything it sent, in order | yes | primary | Ledger (drawer: *sent*; the edges) | |
| `Step.State` | JSON | its new state | yes | peek | Ledger (drawer) | |
| `Step.Projection` | JSON | its new projection | no | never | — | Topo shows the current one |
| `Step.Status` | AgentStatus | a lifecycle change | partly | tertiary | Ledger (mark) | |
| `Step.Labels` | map | labels it set | yes | secondary | Ledger (mark, drawer) | |
| `Step.Meter` (`meter`) | counters | what it added | yes | secondary | Ledger (cost) | |
| `Step.Done` (`final`) | bool | it ended its turn | partly | tertiary | Ledger | the lanes show turns |
| `Step.Subscribe` | []Binding | subscriptions it made | no | tertiary | Ledger (drawer) | Topo draws the edge; the step that made it is not shown |
| `StepCommit.AgentID` (`agent_id`) | string | whose step | yes | secondary | Ledger (lane) | |
| `StepCommit.Epoch` (`epoch`) | int | which turn | yes | tertiary | Ledger; Diag | |
| `StepCommit.Step` (`step`) | int | its number in the turn | yes | tertiary | Ledger | LEVEL?: the cards number steps across the session (*step 20*); the kernel numbers within a turn. The view must say which |
| `StepCommit.Node` | node id | the node that committed it | no | peek | Ledger (drawer) | GAP (low) |
| `TurnStep.Pos` | int | its position in the session ledger | partly | peek | Ledger | the fork point |
| `TurnStep.CommittedAt` (`committed_at`) | time | when | yes | secondary | Ledger | |
| *wire* `cost` | counters and calls | the money, per call | yes | secondary | Ledger (drawer) | |
| *wire* `digest` | StepDigest | a one-line reading of the entries | yes | secondary | Ledger (node label) | |
| `Note.Type` / `Note.Body` | string / JSON | a note's kind and content | partly | peek | Ledger (drawer) | |
| `Send.To` | Address | where it went | yes | secondary | Ledger (edge) | |
| `Send.Type` | string | the kind sent | yes | secondary | Ledger | |
| `Send.Body` | JSON | the content | yes | peek | Ledger (drawer) | |
| `Send.At` | time | a timer's due time | no | secondary | Ledger; Actor | GAP: a send dated later is a timer; the drawer should say *wakes at 17:00* |
| `Send.For` | audience | who outside sees an outbox entry | no | tertiary | Ledger; Chat | GAP: a reply for one participant only is invisible as such in Chat's tile for another |
| `Send.Spawn` | ChildSpec | it created a child | yes | secondary | Ledger (spawn); Topo | |
| `Send.Grant` | []Address | addresses handed on | no | peek | Ledger (drawer) | |
| `Send.Trace` | W3C context | its trace | no | never | — | Diag joins it |
| `Send.ID` | string | the message id | no | never | — | |
| `Send.Speaker` | Speaker | who the turn spoke as | partly | tertiary | Ledger; Chat | Chat names speakers; the Ledger does not. GAP (low) |
| `ChildSpec.Agent` | Agent | the child's row | yes | secondary | Topo | |
| `ChildSpec.Report` | []type | what the parent hears from it | no | peek | Actor (bindings) | |
| `ChildSpec.Bindings` | []Binding | the child's own subscriptions | partly | peek | Topo (edges) | |
| `CostCall.Kind` / `Name` | llm·tool / model or tool | what was called | yes | secondary | Ledger (drawer) | |
| `CostCall.Usage` | tokens | token usage | yes | tertiary | Ledger (drawer) | |
| `CostCall.Cost` | money | its price | yes | secondary | Ledger (drawer) | |
| `CostCall.Exchange` | ref | the recorded exchange | yes | tertiary | Ledger → Diag | |
| `CostCall.Attempts` | []attempt | a tool's retries | no | tertiary | Ledger (drawer) | GAP: three attempts behind one call explain a slow step |

### 2.8 Message

The one interaction primitive: what lands in an inbox (`domain.Message`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Seq` | int | its global order | no | never | — | |
| `ID` | string | its id | no | peek | Ledger (drawer) | |
| `SessionID` | string | its session | no | never | — | |
| `ToAgent` | actor id | the addressee | yes | secondary | Ledger (edge); Chat (actor tile) | |
| `FromAgent` | actor id, "" for outside | the sender | yes | secondary | Ledger; Chat | |
| `Kind` | `boot`·`user_msg`·`child_report`·`child_event`·`peer_msg`·`wake`·`terminate`·`unpark`·`client_event`·`note`, module kinds | what sort of message | yes | secondary | Ledger (filter); Actor (inbox by kind) | |
| `Payload` | JSON | the content | yes | peek | Ledger; Chat (as prose) | primary in Chat, as the conversation |
| `DeliverAt` | time | when it is due; later than now is a timer | partly | secondary | Actor (inbox) | GAP: Actor shows the inbox by kind; due and scheduled must be split, the scheduled with their times. Actor §3.8.4 (landed 2026-11-09): the Inbox block's rows, a scheduled one *due in 5m* (`inbox.waiting[].dueAt`) |
| `TraceContext` | W3C | its trace | no | never | — | |
| `CreatedAt` | time | when it was written | yes | tertiary | Chat; Ledger | |
| `ProcessedAt` | time | when a step took it | partly | tertiary | Ledger (the edge's end) | |
| `ProcessedEpoch` / `ProcessedPos` | int | the consuming turn and position | partly | never | — | drawn as the edge |
| `Via` | Delivery (§2.12) | the binding that delivered it | no | peek | Ledger (drawer) | GAP (low): "why did this actor hear that" |
| `Speaker` | {participant, role} | who spoke | yes | secondary | Chat | |

### 2.9 Outbox entry

What an actor said to the outside or published as a fact (`domain.OutboxEvent`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `AgentID` | actor id | whose outbox | yes | secondary | Chat | |
| `Epoch` | int | the turn that wrote it | no | never | — | |
| `Pos` | int | its ledger position | no | never | — | |
| `For` | audience | who outside may read it | no | tertiary | Chat | GAP: see `Send.For` |
| `Kind` | string | `message`, `status`, `cap_reached`, a module's | yes | secondary | Chat; Ledger | |
| `Payload` | JSON | the content | yes | primary | Chat | |
| `TraceContext` | W3C | its trace | no | never | — | |
| `CreatedAt` | time | when | yes | tertiary | Chat | |
| `PumpedAt` | time | when the stream got it | no | peek | Diag | GAP (low): an entry committed but not pumped is a stuck stream |
| `Speaker` | Speaker | the turn's speaker | partly | tertiary | Chat | |

### 2.10 Ledger entry

One row of the session's ordered history (`domain.LedgerEntry`) and of one actor's
own ledger (`domain.ActorEntry`): the timeline's source.

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `LedgerEntry.Pos` (`pos`) | int | its position | partly | tertiary | Ledger | |
| `LedgerEntry.Entry` (`entry`) | `message`·`processed`·`outbox`·`event`·`step` | which sort of row | yes | secondary | Ledger (filter) | |
| `LedgerEntry.Kind` (`kind`) | string | the message, outbox or event kind | yes | secondary | Ledger (marks) | |
| `LedgerEntry.FromAgent` / `ToAgent` | actor ids | sender and addressee | yes | secondary | Ledger (edges) | |
| `LedgerEntry.Seq` (`seq`) | int | a message's seq | no | never | — | |
| `LedgerEntry.Payload` (`payload`) | JSON | the content | yes | peek | Ledger (raw) | |
| `LedgerEntry.At` (`at`) | time | when | yes | tertiary | Ledger | |
| `LedgerEntry.Epoch` (`epoch`) | int | the turn | yes | tertiary | Ledger | |
| `LedgerEntry.TraceContext` | W3C | its trace | no | never | — | the Trace tab reads by facet |
| `LedgerEntry.Step` (`step`) | TurnStep | a step row | yes | primary | Ledger | §2.7 |
| `LedgerEntry.OriginPos` (`origin_pos`) | int | in a fork, its position in the origin | no | peek | Ledger | GAP: a fork's Ledger should mark where the copy ends and the fork's own steps begin |
| `LedgerEntry.ForkPoint` (`fork_point`) | bool | a fork may be taken here | partly | never | — | decides where *Fork* is offered |
| `LedgerEntry.Speaker` | Speaker | a message's speaker | partly | tertiary | Ledger | |
| `ActorEntry.Index` | int | its place in the actor's own ledger | no | never | — | |
| `ActorEntry.Kind` | `received`·`recorded`·`sent` | in, recorded, out | yes | tertiary | Actor (its ledger) | |
| `ActorEntry.Entry` / `Type` | strings | the row and its kind | yes | tertiary | Actor | |
| `ActorEntry.Epoch` / `Step` / `Pos` / `Seq` | ints | where it was written | partly | never | — | |
| `ActorEntry.Body` | JSON | its content | yes | peek | Actor | |
| `ActorEntry.From` / `To` | ids | sender, addressee | yes | tertiary | Actor | |
| `ActorEntry.At` | time | when | yes | tertiary | Actor | |
| `ActorEntry.Recorded` | TurnStep | the whole step | yes | peek | Actor | |

### 2.11 Platform events

The kernel's and the loop's typed facts on the ledger (`domain` ledger event kinds).
One row per kind, since each is a mark the Ledger could draw.

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `spawn` | event | a child was created | yes | secondary | Ledger | |
| `park` / `unpark` | event | stopped by policy / back in service, and by whom | yes | primary | Ledger (mark); S-Ov | the unpark's `by` (operator or message) is not shown. GAP (low) |
| `cap_reached` | CapReached (§2.15) | a threshold was crossed | yes | secondary | Ledger (mark) | |
| `turn_crashed` | {epoch, step, reason, error, recorded, policy, watchdog, provider_error} | a turn ended without its final step | yes | primary | Ledger (failed mark); Diag | the reason (`lease_lost`, `watchdog`, `stale`) distinguishes a node's fault from the bundle's; LEVEL?: show it on the mark, not only in Diag |
| `guardrail_block` / `guardrail_warn` | event | a tool call blocked, or allowed and flagged | no | secondary | Ledger (mark) | GAP: a blocked call is a refusal the model then worked around; it must be a mark |
| `budget_denied` / `budget_lever` | event | the loop refused or pulled a budget lever (closed idle children) | no | secondary | Ledger (mark); S-Ov | GAP: children closed by the budget, not by the app |
| `context_compacted` | event | the window was folded into a summary | no | secondary | Ledger (mark) | GAP: the first suspect when an agent "forgets" |
| `model_failure` | event | every model candidate failed | no | primary | Ledger (mark); S-Ov (errors) | GAP |
| `reply_invalid` | event | a typed final reply failed its schema | no | secondary | Ledger (mark) | GAP |
| `status` | TaskStatus | the agent's status line changed | no | tertiary | Ledger | the latest is §2.4 |
| `tools_changed`, `skill_loaded`, `skill_unloaded` | events | the offered tools changed | no | tertiary | Ledger (filter) | GAP (low) |
| `memory_extracted` | event | facts handed to an outside memory service | no | tertiary | Ledger | |
| `participant_joined` / `_left` / `_identified` | event | the people changed | partly | secondary | Chat (quiet line); Ledger | |
| `fork` / `forked` | event | a fork was taken here / this session is one | no | tertiary | Ledger | GAP: the origin's Ledger should show where forks were taken, linking each |
| `outcome` | Outcome (§2.2) | how it ended | yes | primary | S-Ov | S-Ov §3.8.3 (landed 2026-11-09): §2.2 |

### 2.12 Participant, speaker, roles

A person (or system) in the conversation, holding one role (`domain.Participant`,
`domain.Speaker`, `domain.ParticipantRole`, `domain.SessionRole`, `domain.Admit`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Participant.ID` | `p1`, `p2`… | the seat-holder's short id | no | peek | S-Ov | |
| `Participant.Role` | string | the role held | yes | secondary | S-Ov; Chat | the view calls it *seat* and means the actor; LEVEL?: the model's word is role, and a role is not an actor |
| `Participant.Subject` | string | the identity's subject | yes | tertiary | S-Ov | |
| `Participant.Audience` | string | the kind of caller (`customer`, `employee`) | yes | secondary | S-Ov | |
| `Participant.Scopes` | []string | the scopes a turn they woke runs with | no | peek | S-Ov (drawer) | GAP (low): "what could this turn do on their behalf" |
| `Participant.Name` | string | display name | yes | primary | S-Ov; Chat | |
| `Participant.JoinedAt` | time | joined | yes | tertiary | S-Ov | |
| `Participant.LeftAt` | time | left | no | tertiary | S-Ov | GAP: the list should keep those who left, greyed, not drop them |
| `Speaker.Participant` / `Role` | strings | who spoke, as what | yes | secondary | Chat | |
| `ParticipantRole.Max` | int | how many may hold it at once | no | tertiary | Rel; Chat (Join) | |
| `ParticipantRole.Principal` | bool | the role turns derive identity from | no | tertiary | Rel | |
| `ParticipantRole.Join` | `self`·`invite` | how it is entered | no | tertiary | Rel; Chat | |
| `ParticipantRole.May` | []action | module actions the role is granted | no | tertiary | Rev (Access group) | GAP: "may the customer write artifacts" belongs beside the role map |
| `SessionRole.Admits` | []Admit | the audiences and attributes admitted, as pinned | partly | tertiary | Rev (Access); Chat | |
| `Admit.Audience` / `Attrs` | audience / map | one admission entry | yes | tertiary | Rev (as sentences) | |

### 2.13 Grant

A permission on a session beyond the role map (`domain.Grant`, `domain.Principal`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Principal.Kind` / `Value` | `subject`·`audience`·`role` / string | who it is for | no | peek | S-Ov (participants drawer) | GAP (low) |
| `Actions` | []`session.read`·`post`·`tail`·`terminate`·`grant` | what they may do | no | peek | S-Ov | |
| `AgentID` | string | one actor only, or all | no | peek | S-Ov | |
| `Definition` / `Instance` | strings | scoped to an instanced root's rows | no | never | — | |

### 2.14 Binding and delivery

A push from one outbox to a target: children to parents, roots to their stream,
subscriptions (`domain.Binding`, `domain.Delivery`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `ID` | string | its id | no | never | — | |
| `Session` | string | its session | no | never | — | |
| `Source.Kind` | `actor`·`definition`·`forest`·`session` | what it watches | partly | secondary | Topo (edge kind); Actor | Topo draws peers and subscriptions; forest (a wiretap on everything) and session facts are not drawn. GAP |
| `Source.Actor` / `Definition` / `Descendants` / `Roles` | strings, bool | the watched actor or definition, its subtree, the roles | partly | tertiary | Actor | |
| `Types` | []string | which emitted kinds it carries | no | tertiary | Actor | GAP (low): an edge that carries only `status` reads differently from one that carries everything |
| `Target.Actor` / `Target.Stream` | ids | an actor's inbox, or a root's stream | partly | tertiary | Topo | |
| `Made` | `spawn`·`definition`·`behavior` | who made it | partly | tertiary | Topo (legend) | |
| `Position` | int | delivered through which position | no | peek | Actor | GAP (low): a binding far behind the head is a stuck delivery |
| `StartNow` | bool | creation instruction | no | never | — | not stored |
| `Delivery.*` | binding, made, entry, pos, depth, source_urn | what a delivered message carries | no | peek | Ledger (drawer) | see `Message.Via` |

### 2.15 Meter, caps, cap reached

Named counters every step adds to, summed per actor, subtree and session, and the
thresholds held against them (`domain.Meter`, `domain.Cap`, `domain.Threshold`,
`domain.CapReached`; counters in `domain/cost.go`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `steps` | counter | steps committed | yes | primary | S-Ov (vital); Topo | |
| `cost_micros` | counter | money spent | yes | primary | S-Ov; A-Sp; Spend | |
| `model_micros` / `tool_micros` | counters | the model's share, the tools' share | no | secondary | S-Ov; A-Sp | GAP: "is it the model or the tools" is the tuning question; A-Sp cuts by model but never splits model from tool money. A-Sp (landed 2026-11-09): `split` under the chart, tools a series of the model cut, and a tools table (`tools`) |
| `model_calls` / `tool_calls` | counters | calls made | partly | tertiary | Topo (calls); A-Sp (causes) | |
| `unpriced_calls` | counter | calls no price sheet could price | no | secondary | S-Ov; A-Sp; Spend | GAP: unknown is not zero; a spend figure with unpriced calls behind it understates, and must say so beside the figure. Spend and A-Sp (landed 2026-11-09): `unpriced`, said under the chart while above zero |
| `tokens_in` / `tokens_out` | counters | tokens | partly | tertiary | Topo; A-Sp (causes) | |
| `tokens_cache_read` / `_write` | counters | cached tokens | no | tertiary | A-Sp | GAP (low): the cache hit rate is a tuning lever |
| `Cap.Counter` | string | which counter it holds | partly | secondary | S-Ov; Actor | |
| `Cap.Scope` | `actor`·`subtree`·`session` | whose sum | no | tertiary | S-Ov; Actor | |
| `Threshold.At` / `Action` | int / `notify`·`tell`·`refuse`·`stop` | where it acts and how | no | secondary | S-Ov (cap drawer) | GAP: a soft line (notify at 80 %) and a hard stop are one cap; *spent of cap* shows one number and hides which line comes next |
| `CapReached.Counter` / `Scope` / `Actor` / `At` / `Spent` / `Action` / `Turn` | the crossing | which line was crossed, by whom, at what sum | partly | secondary | Ledger (cap mark); A-Sp (cap tally) | |

### 2.16 Budget and steps cap

The money policy pinned at open, translated into caps, and the modes the loop reads
(`domain.BudgetConfig`, `domain.BudgetMode`, `domain.StepsConfig`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `SessionMicros` | int | the session's pool | yes | primary | S-Ov (the cap) | |
| `SoftPct` / `WrapPct` | percent | where *conserve* and *wrap up* begin | no | tertiary | S-Ov (cap drawer); Rev | |
| `OveragePct` | percent | the allowance a turn in flight may overrun by | no | tertiary | S-Ov (cap drawer) | |
| `OnExhausted` | `finish`·`refuse` | what a new message does once the pool is spent | yes | secondary | S-Ov | S-Ov §3.8.3 (landed 2026-11-09): `spend.onExhausted`, the spend card's foot once exhausted (*exhausted · new messages are refused*, or *a new message gets one last reply*) |
| `ConserveChildFraction` | fraction | a child's share in conserve mode | no | never | — | Rev tree has it |
| `BudgetMode` (derived) | `normal`·`conserve`·`wrap_up`·`exhausted` | how the loop is behaving because of money | yes | primary | S-Ov (beside spent of cap) | S-Ov §3.8.3 (landed 2026-11-09): `spend.mode`, the spend card's foot line when not normal (*conserving · wraps up at $0.0900*). CODE: `GET /v1/apps/{app}/sessions/{id}/costs` already returns `mode`, `unpriced_calls` and each actor's `caps` |
| `StepsConfig.Cap` / `Grace` | ints | the session's step limit and its grace | partly | secondary | S-Ov | S-Ov §3.8.3 (landed 2026-11-09): the cap as a `steps` entry of `spend.caps`; its grace is not shown |

### 2.17 Capabilities

Two things share the word: what the node offers (`domain.Capabilities`, read by
`GET /v1/capabilities`) and what an environment grants an app
(`domain.CapabilityPolicy`, the `capability.*` keys).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Capabilities.Features` | []{name, scope} | features on: users, dev, fork, prompts, metrics, participants, exchanges, ranger, seed | partly | tertiary | Set (Reference) | drives which verbs render (Fork in dev only) |
| `Capabilities.Auth` | {chain, tiers, audiences} | how sign-in works here | partly | secondary | Set (Access) | the built-in issuer's state |
| `Capabilities.Modules` | []ModuleInfo | the resource modules compiled in | no | tertiary | Set (Reference) | GAP (low) |
| `CapabilityPolicy.Allow` | bool | the module is granted or refused | yes | primary | A-Set (refused tally) | |
| `CapabilityPolicy.Hosts` | []string | hosts `arbor:http` may reach | yes | secondary | A-Set | |
| `CapabilityPolicy.Scopes` / `Apps` | []string | what `arbor:node` may do, on which apps | partly | secondary | A-Set | |

### 2.18 Archive

A closed session's rows moved into one file; the session row stays as the index
(`domain.SessionArchive`, the file `domain.Archive`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `SessionArchive.Ref` | blob ref | where the file is | no | peek | S-Ov | |
| `SessionArchive.Size` | bytes | its size | no | tertiary | S-Ov | |
| `SessionArchive.Head` | int | the ledger position it was read at | no | never | — | |
| `SessionArchive.At` | time | when it was archived | no | tertiary | Sess (greyed row); S-Ov | GAP: see `Session.Archive` |
| `Archive.Version`, `Session`, `Head`, `Actors`, `Bindings`, `Entries`, `Index`, `Outside`, `Modules` | the file's contents | everything the session was | no | never | — | read through the pages as for a live session |

### 2.19 Blob

The kernel's uploads in a session (`domain.Artifact`; not the artifacts module's
documents).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Ref` | `art_<sha256>` | its address | no | peek | Chat | |
| `SessionID` | string | its session | no | never | — | |
| `Mime` | string | its type | yes | tertiary | Chat (inline) | |
| `Bytes` | int | its size | no | tertiary | Chat | |
| `Description` | string | a model's description of an image | no | peek | Chat (hover) | GAP (low): what the model "saw" |
| `CreatedBy` | actor or subject | who uploaded it | partly | tertiary | Chat | |
| `CreatedAt` | time | when | partly | tertiary | Chat | |

### 2.20 Fork and import origin

Where a session came from when it was not opened fresh (`domain.ForkOrigin`,
`domain.ImportParams`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `ForkOrigin.Session` | id | the origin | no | secondary | S-Ov (head) | GAP: §2.1 `ForkedFrom` |
| `ForkOrigin.At` | position | where it was taken | no | secondary | S-Ov (link to the step) | |
| `ForkOrigin.AsOf` | time | the origin's moment | no | tertiary | S-Ov | |
| `ImportParams.Digest` / `Head` / `At` | archive digest, position, time | the archive it came from | no | tertiary | S-Ov | GAP |
| `ImportParams.Revision` / `Label` | rN / label | what it was imported to run | no | tertiary | S-Ov | |
| `ImportParams.Replay` / `Overlay` / `Until` | bool, overlay, stop | an import as an experiment | no | tertiary | S-Ov | |

### 2.21 Kernel faults

The chaos rows a dev node arms on a replay (`domain.KernelFaults`): one row, since
the console never edits them.

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| armed faults | `kernel:<fault>` rows on a replay | failures injected on purpose | no | secondary | S-Ov (replay head); Q (the cell) | GAP: a replay that failed because a fault was armed must say so, or a chaos test reads as a defect |

## 3. The catalog

### 3.1 App

Not a stored row: an app is a name with builds, releases, revisions, ingresses,
settings and a draft under it. The properties are what the views compose.

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| name | string | its address and title | yes | primary | Apps; A-Ov | |
| sheet | Markdown (`sheet.md` of the live release) | what it does, in its own words | yes | primary | A-Ov; Apps (first line) | |
| state | serving · paused | whether new sessions open | yes | secondary | A-Ov | |
| what is live | `latest → rN`, when, by whom | the default ingress's revision | yes | secondary | A-Ov; Apps | |
| counts | revisions, releases, first publish | its history in a line | yes | tertiary | A-Ov | |
| needs me | tally | waiting on a human across its sessions | yes | primary | A-Ov; Apps; Home | |
| hazards outside sessions | refused capabilities, failing outbound targets, failing schedules | the app is broken where no session shows it | partly | primary | A-Ov; Apps; Home | Home's needs me (`views/attention`, 2026-11-09): a webhook dead-lettering and a schedule failing every tick are items there, each naming its app, and count on the app's row; A-Set has the refused tally. Still GAP on A-Ov's needs-me |

### 3.2 Build

One compile of an app's sources, content-addressed (`catalog.Build`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `App` | string | its app | no | never | — | |
| `Digest` | hash | the build's identity | yes | tertiary | Rel | |
| `Manifest` | JSON | what it declares | yes | secondary | Rel (page) | §3.4 |
| `Artifact` | bytes | the compiled program | no | never | — | |
| `Source` | {entry, files} | the sources | yes | secondary | Rel (file tree) | |
| `SourceMap` | bytes | the map back to the sources | no | never | — | |
| `Contract` | hash | the hash of what clients bind to | no | secondary | Rel (list) | GAP: a release whose contract changed breaks the application above; mark *contract changed* on the release row. Rel (landed 2026-11-09): `contractChanged`, a warn tag on the row and a line in the drawer |
| `CreatedAt` / `CreatedBy` | time / subject | built when, by whom | partly | tertiary | Rel | |

### 3.3 Release

A semver tag on a build, the only thing an app selects (`catalog.Release`,
`catalog.PackageRef`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `App` | string | its app | no | never | — | |
| `Version` | semver | its name | yes | primary | Rel; Rev | |
| `Digest` | hash | its build | yes | tertiary | Rel | |
| `CreatedAt` / `CreatedBy` | time / subject | when, by whom | yes | secondary | Rel | |
| `Note` | string | the publisher's note | no | secondary | Rel | GAP: the list has a change line, not the author's own words |
| `Package.Name` / `Ref` / `Integrity` / `Size` | npm package | the client package generated from its contract | no | tertiary | Rel (page) | GAP (low): the line an application developer copies |

### 3.4 Manifest and session declaration

What a release declares (`domain.Manifest`, `domain.SessionDecl`,
`domain.ExposedRoot`, `domain.AgentDef`). Read on the release's page.

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `App` | string | the app | no | never | — | |
| `Roots` | []name | the roots booted at open | yes | secondary | Rel | |
| `Session.Roles` | role → ParticipantRole | the roles and their seats | yes | secondary | Rel; A-Ov (sheet) | |
| `Session.Partition` | {by, mode, from} | what partitions sessions and how | yes | secondary | Rel | |
| `Session.Exposed` | []{root, events, annotations} | the roots the outside reaches | yes | secondary | Rel; A-Ov | |
| `Agents` | name → AgentDef | every actor definition | yes | primary | Rel | below |
| `Labels` | name → LabelSpec | the label schema | yes | secondary | Rel | §3.5 |
| `Vars` / `Inputs` | name → LabelSpec | what settings / the opener must supply | no | secondary | Rel; Rev | GAP: a required var unset blocks publish; the Rev tree shows it only as a key |
| `Models` | role → ModelRole | the model roles (`fast`, `smart`) | partly | secondary | A-Set (models) | |
| `Imports` | []`arbor:*` | host modules imported | no | tertiary | Rel; A-Set | GAP: `arbor:http` and `arbor:node` need grants; the import is why |
| `Prompts` / `PromptFiles` | decls / id → text | prompts used and shipped | partly | tertiary | Rel; Rev (`prompt.*`) | |
| `Skills` | name → SkillDecl | skills | no | tertiary | Rel | GAP (low) |
| `DocFiles` | path → text | reference files | partly | tertiary | Rel (file tree) | |
| `Uses` | module → decl | the resource modules used | yes | secondary | Rel; A-Set | |
| `Peers` | []PeerEdge | the declared root-to-root edges | partly | tertiary | Rel; Topo | |
| `HTTP` | name → endpoint decl | the outbound endpoints | yes | secondary | A-Set (endpoints) | |
| `Schedules` | name → decl | what each schedule posts | yes | secondary | A-Set | |
| `AgentDef.Kind` / `Instructions` / `Model` / `Defaults` | strings, JSON | the actor's kind, its prompt, its model role, its model defaults | partly | secondary | Rel (actors) | |
| `AgentDef.Modules` / `InitialState` | name → config, JSON | its wiring, its first state | partly | tertiary | Rel | |
| `AgentDef.Participants` / `Instance` / `EndsSession` | []role, string, bool | the roles it admits, its instance rule, whether it ends the session | no | tertiary | Rel | GAP: *ends the session* is a power worth naming |
| `AgentDef.Skills` / `MaxSkills` | []skill, int | the skills it may load | no | tertiary | Rel | |
| `AgentDef.ClientTools` | []{name, description, params, output} | tools a client answers | no | secondary | Rel | GAP: every client tool is a future held call |
| `AgentDef.ToolRetry` / `ToolOutput` / `ToolAnnotations` / `ToolParams` / `MockTools` | per-tool maps | retries, output schemas, annotations, pinned params, mocks | partly | tertiary | Rel | the card says *the tools* |

### 3.5 Label schema

The app's closed set of session labels (`domain.LabelSpec`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Type` / `Enum` / `Pattern` / `MaxLength` | the value's shape | what a value may be | partly | tertiary | Rel; Sess (filter's picker) | an enum label's filter should offer its values |
| `Mutable` | bool | a step may change it after it is set | no | peek | Rel | |
| `Required` | bool | every session carries it | no | peek | Rel | |
| `Default` | string | a var's default | no | tertiary | Rev | |
| `Description` | string | what the label means | no | peek | S-Ov (hover on a label) | GAP (low): the label's meaning beside its value |

### 3.6 Revision

A release plus a settings snapshot, `rN`, what sessions pin (`catalog.Revision`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `App` | string | its app | no | never | — | |
| `Number` | int | `rN` | yes | primary | Rev; S-Ov | |
| `ReleaseVersion` | semver | the code it pins | yes | secondary | Rev | |
| `SettingsVersion` | int | the settings record it snapshotted | no | never | — | the diff is the readable form |
| `Settings` | AppSettings | the configuration it pinned | yes | primary | Rev (the tree) | §3.9 |
| `Requirements` | []Detail | what the settings left unsatisfied when it was published | no | secondary | Rev (list row; head) | GAP: a revision published with warnings runs with them; the row should carry the warning count, the head the list. Rev (landed 2026-11-09): `warnings` on the row, `head.warnings` on the revision's page |
| `Note` | string | the publisher's note | yes | secondary | Rev | |
| `CreatedAt` / `CreatedBy` | time / subject | published when, by whom | yes | secondary | Rev; A-Ov | |

### 3.7 Label

A movable name on a revision (`catalog.Label`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `App` | string | its app | no | never | — | |
| `Label` | string | `latest`, `stable` | yes | secondary | Rev; Dep | |
| `Revision` | int | what it names | yes | secondary | Rev; Dep | |
| `UpdatedAt` | time | when it last moved | no | tertiary | Rev | GAP (low): ingresses log their moves; labels keep only the latest time, and a label moving under a following ingress changes traffic |

### 3.8 Ingress

An app's named binding to the outside: which revision a new session gets
(`catalog.Ingress`, `catalog.IngressTarget`, `catalog.IngressShare`,
`catalog.IngressMove`, `domain.OutboundTarget`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `App` | string | its app | no | never | — | |
| `Name` | string | its address | yes | primary | Dep | |
| `Target.Kind` / `Label` / `Revision` | label·revision·split | what it points at | yes | primary | Dep (the drawing) | |
| `Target.Split` | []{revision or label, weight} | a split's shares | yes | primary | Dep (*50 % · 31 %*) | |
| `Kind` | `http`·`a2a` | the protocol | yes | secondary | Dep; Apps | |
| `Outbound` | {kind, url, credential, auth, headers, types, timeout} | where its sessions' replies are pushed | partly | secondary | Dep (ingress page) | the card names it on the ingress page only; LEVEL?: an ingress that pushes to a webhook behaves differently from one clients read; show *pushes to hooks.example.com* on its card |
| `Public` | bool | anyone admitted may open, or only operators and services | yes | secondary | Dep | |
| `Note` | string | what it is for | yes | secondary | Dep | |
| `UpdatedBy` / `UpdatedAt` | subject / time | last moved by, when | yes | tertiary | Dep | |
| `IngressMove.Seq` / `Before` / `After` / `By` / `At` | the log | every move | yes | tertiary | Dep (ingress page); A-Ov (recent changes) | |

### 3.9 Settings document and the configuration

An app's configuration as three documents of flat keys (`catalog.SettingsDoc`:
defaults from the deploy, the environment's, the overrides), merged into
`domain.AppSettings`. One row per top-level group.

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `SettingsDoc.Kind` | `defaults`·`environment`·`overrides` | which document | partly | tertiary | Rev (tree: default · override · effective); A-Set | the console never names the environment kind |
| `SettingsDoc.Doc` | JSON | its keys | yes | secondary | Rev; A-Set | |
| `SettingsDoc.Version` / `UpdatedAt` / `UpdatedBy` | bookkeeping | who changed it last | partly | tertiary | A-Set (*set by · since*) | |
| `role` (`Roles`) | role → []Admit | the role map | yes | secondary | Rev (Access group) | |
| `model` / `actor` (`Models`, `Actors`) | model configs, per-actor tuning | which models, per role and actor | yes | secondary | A-Set (Models) | |
| `prompt` (`Prompts`) | id → value | prompt pointers | yes | secondary | Rev (`prompt.*`) | |
| `tool` (`Tools`) | per-tool tuning | tool overrides | partly | tertiary | Rev | |
| `var` (`Vars`) | name → value | the bundle's vars | yes | secondary | Rev | |
| `schedule` (`Schedules`) | name → spec, partition, overlap, paused | when schedules fire | yes | secondary | A-Set | |
| `capability` (`Capabilities`) | module → policy | what the app is granted | yes | primary | A-Set | |
| `http` (`HTTP`) | endpoint → url, credential ref, headers | outbound endpoints | yes | secondary | A-Set | |
| `app.lifetime` | lifetime config | idle and max lifetime, retries | partly | tertiary | Rev | |
| `app.budget` / `app.caps` / `app.steps` | budget, caps | the money and step limits | partly | secondary | Rev; A-Sp (links) | CODE: the cards (§3.3, §3.7.6) send caps to the app's Settings, but `budget`, `caps` and `steps` are `AppWideSettings` keys with no environment home: revisioned, so they live in Rev. A-Sp (landed 2026-11-09): `limits`, the block in words, linking the revision's tree and each line's *Change…* to the draft at its key |
| `app.guardrails` / `app.ranger` / `app.loop` / `app.tools` | policies | loop and tool policy | partly | tertiary | Rev; A-Set (`app.tools`) | |
| `app.retention` | retention | when closed sessions archive and purge | partly | secondary | Rev; Sess | Sess §3.7.2 (landed 2026-11-09): the head's fact line (*closed sessions archived after 7 days · never purged*, `head.retention`). Rev is still a GAP |
| `app.artifacts` / `app.model` | limits, app-wide model | | partly | tertiary | Rev | |
| `Version` / `UpdatedAt` | record bookkeeping | | no | never | — | |

### 3.10 Settings schema field

One key of the settings form (`catalog.SchemaField`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Path` | flat key | the key | yes | secondary | Rev (tree) | |
| `Type` / `Enum` | control shape | its kind of value | yes | tertiary | Rev | |
| `Required` | bool | must be set | no | secondary | Rev | GAP: a required key unset is a block; mark it in the tree |
| `Home` | `any`·`environment` | where it may live | yes | tertiary | Rev (home mark) | |
| `Default` | string | its default | yes | tertiary | Rev | |
| `Description` / `Example` | strings | what it means | no | peek | Rev (hover) | GAP (low): the schema has the sentence; the tree should use it. Rev (landed 2026-11-09): a key's hover and its facts |
| `Fields` | []SchemaField | its children | yes | never | — | the tree's nesting |

### 3.11 Draft

The app's one working copy, published into the next revision (`catalog.Draft`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `App` | string | its app | no | never | — | |
| `Version` | int | the draft's own counter | no | never | — | guards publish |
| `BaseSettings` / `BaseRevision` | ints | what it was started from | partly | secondary | Rev (draft block) | shown as *stale* when the base moved; name the revision it started from |
| `Settings` | AppSettings | the proposed configuration | yes | primary | Rev (draft) | as the diff |
| `Release` | semver | the release it would publish | yes | secondary | Rev (draft) | |
| `Labels` | label → rN or remove | label moves | partly | secondary | Rev (draft) | GAP (low): the card names ingress moves, not label moves |
| `Ingresses` | name → ingress or delete | ingress moves | yes | secondary | Rev; Dep (*the draft moves this to r4*) | |
| `Note` | string | its note | yes | secondary | Rev | |
| `UpdatedBy` / `UpdatedAt` | subject / time | staged by, when | yes | secondary | Rev; A-Ov | |

### 3.12 Prompt

A versioned prompt in the store (`catalog.Prompt`, `catalog.PromptTag`,
`catalog.PromptSummary`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Prompt.ID` / `Version` / `Text` | the prompt | its text at a version | partly | secondary | Rev (`prompt.<id>` drawer) | |
| `Prompt.By` / `CreatedAt` | who wrote it, when | | no | tertiary | Rev (drawer) | |
| `PromptTag.Tag` / `Version` | movable tag | `stable`, `canary` | no | tertiary | Rev (drawer) | GAP: a pointer to a tag moves under a running revision's next session; the drawer must say which version the tag names now. Rev (landed 2026-11-09): the prompt drawer says it (`PromptRef.tag.now`) |
| `PromptSummary.Latest` / `Tags` / `UpdatedAt` | listing | | no | tertiary | Rev | |

### 3.13 Provider and model

A model endpoint and what it serves (`catalog.Provider`, `catalog.ProviderModel`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Name` | string | its name | yes | primary | Set (Providers) | |
| `API` | `responses`·`chat`·`anthropic` | which wire API | yes | tertiary | Set | |
| `BaseURL` | url or `${VAR}` | where it is | yes | secondary | Set | |
| `APIKey` / `Headers` | references, redacted | credentials | yes | tertiary | Set (as `[redacted]`) | |
| `Note` | string | | partly | tertiary | Set | |
| `Models` | []ProviderModel | what it serves | yes | secondary | Set | |
| `Listing` / `ListedAt` | status, time | how and when the models were last listed | no | tertiary | Set | GAP (low): a stale listing explains a missing model |
| `UpdatedAt` / `UpdatedBy` | | | no | tertiary | Set | |
| `ProviderModel.ID` / `Offered` | id, bool | the model and whether apps may pick it | yes | secondary | Set | |
| `ProviderModel.Price` | price | the fallback price | yes | secondary | Set | |
| `ProviderModel.Note` / `Reasoning` / `ContextWindow` | text, default reasoning level, tokens | | no | tertiary | Set | GAP (low): the context window decides when compaction runs |

### 3.14 Price sheet, tunables, spend record

The environment's configuration and its money record (`catalog.PriceSheet`,
`domain.Tunable`, `domain.TunableValue`, `catalog.SpendRecord`, `catalog.SpendRow`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `PriceSheet.Sheet` / `UpdatedAt` / `By` | the sheet | prices per model | yes | secondary | Set (Providers) | |
| `Tunable.Key` / `Type` / `Default` / `Description` / `Enum` | the registry | every knob a node has | yes | secondary | Set (Tunables) | |
| `Tunable.Live` | bool | applied while running, or only at boot | no | secondary | Set; Nodes | GAP: a boot-only knob set but not yet restarted is drift (§3.15) |
| `TunableValue.Value` / `UpdatedAt` / `By` | the set value | | yes | secondary | Set | |
| `SpendRecord.*` (session, app, revision, ingress, opened, model/tool micros) | per ended session | what ended sessions cost, kept past purge | yes | secondary | Spend; A-Sp | the source of the windows; replays never in it |
| `SpendRow.*` (app, revision, ingress, day, sessions, micros) | per day | the daily sums | yes | secondary | Spend; A-Sp | |

### 3.15 Node

A running Arbor process, as it reports itself (`domain.NodeReflection`,
`domain.NodeVersion`, `domain.NodeResident`, `domain.NodeEvent`,
`usecase.NodeStatus`).

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `ID` | string | its name | yes | primary | Nodes | |
| `Seen` / *status* `Stale` | time, bool | last heard; gone quiet | yes | primary | Nodes | |
| `StartedAt` | time | up since | yes | tertiary | Nodes | |
| `Version.*` (version, commit, built_at, image, provider, metadata) | build and platform | what it runs | yes (version) | secondary | Nodes | GAP (low): two nodes on different commits is a rollout in progress; mark a mixed fleet |
| `Hostname` | string | the machine | no | tertiary | Nodes (page) | |
| `Config` | key → value | its effective value per tunable | no | secondary | Nodes; Set (Tunables) | GAP: a node whose value differs from the environment's has drifted; the reflection says so and no card reads it |
| `Residents` | []{agent, session, definition, epoch, state} | the leases it holds | yes | secondary | Nodes (*residents*) | per state only; the node page should list them, linking to the sessions |
| `Claims` / `InFlight` / `Sessions` | ints | leases, in a turn now, distinct sessions | partly | secondary | Nodes | |
| `Metrics` | samples | its instruments | yes | secondary | Nodes (CPU, memory, storage) | §6.2 |
| `Warnings` | []{code, reason} | what the node warns about itself (`dev_secret`) | yes | primary | Nodes; Home (needs me) | Home's needs me (`views/attention`, 2026-11-09): a *node* item per warning, to Nodes; the reflection has no first-seen time for its *since* |
| *status* `Storage` | []{kind, backend, bytes} | database and blob sizes | yes | secondary | Nodes | |
| `NodeEvent.At` / `Node` / `Kind` / `Fields` | the runtime tail | what it did | yes | tertiary | Nodes (below the fold) | |

## 4. The directory and the edge

### 4.1 Identity

Who a request is, as the edge resolves it (`domain.Identity`). Never stored by
Arbor unless the built-in issuer made it.

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Subject` | string | who | yes | tertiary | rail foot; S-Ov (participants) | |
| `Audience` | string | what kind of caller | yes | tertiary | Set (Access) | |
| `Scopes` | []string | what it may do | partly | tertiary | Set (Access, the mapping) | |
| `Attributes` | map | facts the authenticator exposed (`tier=enterprise`) | no | peek | S-Ov (participant drawer) | GAP (low): the role map admits by attribute; seeing the attribute explains an admission |
| `Partition` | string | the one partition a token stands in | no | peek | S-Ov (participant drawer) | |
| `Internal` | bool | the platform's own machinery | partly | tertiary | S-Ov; Ledger | the evals service acting in a replay should read as the platform, not a person |
| `Actor` (delegation) | identity | the service acting for the person | no | tertiary | S-Ov (participants) | GAP: *Ana, via support-bff* |

### 4.2 Managed identity and invite

The built-in issuer's rows (`directory.ManagedIdentity`, `directory.Invite`),
present only without an external IdP.

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `Subject` / `Name` / `Audience` / `Attributes` | who they are | | yes | secondary | Set (Access) | |
| `CreatedBy` / `CreatedAt` | invited by, when | | partly | tertiary | Set | |
| `RevokedAt` | time | tokens refused from then | yes | secondary | Set | |
| `InvitedAt` / `RedeemedAt` | times | pending or signed in | yes | secondary | Set (*pending*) | |
| `Generation` | int | which reissue is current | no | never | — | |
| `Invite.Code` | string | the one-time code (only at creation) | yes | primary | Set (the invite's result) | shown once, then never |
| `Invite.ExpiresAt` | time | when the code lapses | no | secondary | Set | GAP: an invite about to lapse is why someone cannot sign in |
| `Invite.Subject` / `Name` / `Audience` / `Attributes` / `CreatedBy` / `CreatedAt` / `RedeemedAt` | the invite | | partly | tertiary | Set | |

## 5. The modules

One row per entity, each with its home page. Each module keeps its own store.

| Entity | Module | What it is (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| Note | memory | a remembered fact: key, text, scope (session, actor, partition, app), owner, version | partly | tertiary | S-Ov (count); Actor | GAP: a count is not enough on Actor; the notes an actor wrote and read are its memory, shown as a list there, and the partition's notes need a home (the partition page, §3.7.2) |
| Document and version | artifacts | a named, versioned document of a declared kind, with its owner | partly | tertiary | S-Ov (count); Chat | GAP: no card lists the documents or their versions; a drawer from the count, and the app's documents under Sessions' filters |
| Cursor and attempt | outbound | how far a session's stream has been pushed to a webhook, each attempt with its status | yes | secondary | Diag (deliveries); Home (needs me) | Home's needs me (`views/attention`, 2026-11-09): dead letters by target are a *webhook* item, to the app's Deployments; the store answers per session only, so the tally across sessions is the backend's. Still GAP on A-Ov's needs-me and Dep's ingress card |
| Run and firing | schedules | a schedule's next tick, failed attempts, last firing and its outcome | yes | secondary | A-Set (schedules); Home (needs me) | Home's needs me (`views/attention`, 2026-11-09): a schedule failing tick after tick is a *schedule* item, to the app's Settings; its streak and start are not stored (attempts count one tick). Still GAP on A-Ov's needs-me |
| Eval | quality | a matcher and judgements folded into a grade, versioned | yes | primary | Q (evals) | Q-Evals and the eval (landed 2026-11-09): the matrix row (version, condition in words, a mean and count per live revision, cost per grade) and the eval's page (the matcher and judgements in plain words, generated, and read-only as its definition; the trend with version ticks; who uses it) |
| Grade | quality | one eval's verdict on one slice, with measures and cost | yes | primary | S-Q; Ledger (window); Q | Q (landed 2026-11-09): summed into every `{mean, n}` on the hub, the matrix, the eval and the monitor; listed on the eval, the monitor and a matrix cell's drawer, each row to the session's Ledger at the slice's first step. S-Q (landed 2026-11-09): the session's grades with their window into the Ledger and the reasoning in a drawer, and the matches *fired, not graded* with their reason; a replay's grade is the same row (a run's cell, a probe's chips). Still GAP on the Ledger's grade windows (its mock names evals the quality mock does not) |
| Monitor | quality | evals bound to live sessions by a filter, a sample and a trigger | yes | secondary | Q (monitors) | Q-Monitors and the monitor (landed 2026-11-09): the policy as one sentence and in four parts, the week's graded of matched, clipped, due and spend, On/Off |
| Match (live follow) | quality | a session a monitor matched, due to be graded | yes | tertiary | Q (the monitor's due list) | the monitor's due list (landed 2026-11-09): session, eval, due when, the trigger's reason in words |
| Case | quality | a kept slice of a ledger, owned by an experiment or a benchmark | yes | secondary | Q; S-Q (kept from here) | Q and S-Q (landed 2026-11-09): listed on an experiment's Cases and a benchmark's page (number, kept, session at the slice, found by, role), its drawer the sentence with role and provenance, the window in the prefix's last steps and the evals that match it; Mark as confirmation, regression check and Remove in the drawer. Its own page waits |
| Benchmark | quality | a standing set of cases scored per revision against two bands | yes | secondary | Q; Rev (profile) | Q (landed 2026-11-09): the heat map (revisions down, benchmarks across, the score in its band) and the benchmark's page (note, bands, the score by revision against its bands, the history decomposed by eval, cases, runs). Still GAP on Rev's profile |
| Experiment | quality | a question, a base, candidates, an objective, runs, a conclusion | yes | secondary | Q | Q (landed 2026-11-09): the list by stage and the experiment's page (the scorecard against the base, the confirmation band, the lineage, the run history; Run, Confirm, Promote, Abandon) |
| Candidate | quality | an overlay on the base, numbered and immutable | yes | secondary | Q (candidates); Rev (draft *staged by promote*) | Q (landed 2026-11-09): the strip and its diff drawer on the experiment, the Candidates page with Drop and Restore. Still GAP on Rev's *staged by promote* |
| Run and arm | quality | one execution of an owner's cases under arms | yes | secondary | Q (runs) | Q (landed 2026-11-09): listed on its owner; its drawer the footer (the ranking, or the score per arm in its band) and the grid's first rows, the eval versions flagged when they moved. Its own page waits |
| Replay | quality | one case under one arm: a session of kind replay | partly | tertiary | Q (the cell) | Q (landed 2026-11-09): the cell's drawer (baseline or original beside the arm around the first divergence, the grades under them). GAP: the replay session itself must carry its run and case in its head (§2.1 `Kind`) |
| Probe | quality | an ad hoc what-if from a session's step | yes | secondary | S-Q; Q (probes) | Q and S-Q (landed 2026-11-09): the list (change, outcome, grades, cost, what was kept) with Keep as case and Formalize on a probe nothing was kept from; the session's probes on S-Q. The probe's own page waits |
| App state | console | the console module's per-app state | no | never | — | the module's own |

## 6. Telemetry

### 6.1 Facets

The typed attributes stamped on spans, logs and metrics (`telemetry/facets.go`).
They are the console's join keys more than its display; one row per facet.

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `session.id` | string | joins a session's turns | yes | never | Diag (filter) | the join, not a display |
| `session.kind` | live·replay | | no | tertiary | Diag | |
| `session.ingress` | string | the ingress it was opened through | yes | secondary | Dep (observed split) | |
| `session.partition` | string | the partition | partly | tertiary | A-Sp (by partition) | |
| `session.label.<k>` | string | a declared label | partly | tertiary | Diag (filter) | |
| `agent.id` / `agent.parent_id` / `agent.definition_urn` | strings | the actor | yes | tertiary | Diag | |
| `agent.phase` | string | the bundle's phase | no | tertiary | Diag | see §2.4 |
| `turn.epoch` / `turn.step` | ints | the turn, the step | yes | never | Ledger (Trace tab join) | |
| `message.kind` / `message.seq` | | | no | never | — | |
| `node.id` | string | the node | partly | tertiary | Diag (span rows) | GAP (low): show which node ran a turn |
| `bundle.app` / `bundle.release` / `bundle.revision` | strings | the code | yes | tertiary | Diag; A-Sp (by revision) | |
| `identity.subject` / `participant.role` | strings | who woke it | no | tertiary | Diag | |
| `module.name` | string | a module's span | no | tertiary | Diag | |
| `model.provider`, `llm.*` (provider, model, request_model, candidate_rank, attempt, finish, error_class, outcome, usage.*) | strings, ints | a model call | partly | tertiary | Diag (exchanges); A-Sp (by model) | `llm.outcome` *fell_back* means a call ran on a model nobody configured first. GAP: a fallback tally on A-Sp |
| `cost.micros` / `cost.source` / `cost.sheet_version` | | a call's price and its source | partly | tertiary | Ledger (drawer) | |
| `gen_ai.*`, `langfuse.*` | | the standard and exporter attributes | no | never | — | for outside tools |

### 6.2 Metric samples and instruments

What a node counts (`telemetry.MetricSample`: name, kind, attrs, value, sum,
bounds, buckets, p50, p95, p99) and the instruments behind the views.

| Property | Type / shape | What it means (plain words) | Shown? | Attention | Where | Note |
|---|---|---|---|---|---|---|
| `MetricSample.*` | a sample's shape | | no | never | — | the views read them; the console never shows a sample raw |
| `arbor.llm.calls` / `arbor.llm.cost_micros` | counters | model calls, their money | yes | secondary | Home; Spend | |
| `arbor.llm.unpriced` | counter | calls nobody could price | no | secondary | Spend; Set (Providers) | GAP: see `unpriced_calls` |
| `arbor.llm.tokens` / `arbor.llm.latency_seconds` | counter, histogram | tokens, latency by model | partly | tertiary | A-Sp; Diag | |
| `arbor.tool.calls` / `arbor.tool.latency_seconds` | counter, histogram | tool calls by outcome | no | tertiary | Diag; A-Sp | GAP (low): a tool's failure rate across the app |
| `arbor.breaker.transitions` | counter | a provider's circuit opened or closed | no | primary | Home (needs me); Set (Providers) | Home's needs me (`views/attention`, 2026-11-09): an open breaker is a *provider* item, to the provider's page; its state is in memory with no listing, so the view waits on the backend |
| `arbor.runtime.turns` / `turn.duration_seconds` | counter, histogram by exit | turns and how they ended | yes | secondary | Home; Diag | |
| `arbor.runtime.step.duration_seconds` / `commit.duration_seconds` | histograms | a step's and a commit's time | no | tertiary | Nodes | GAP (low): commit time is the store's health |
| `arbor.meter.<counter>` | counters | the meter as a metric; `arbor.meter.steps` counts steps | partly | primary | Home (steps/s) | CODE: `2026-11-07-design-console-pages.md` §3.1 and `2026-11-08-design-console-views.md` §6 say there is no steps counter; on `main` `arbor.meter.steps` counts every committed step, and `arbor.runtime.step.duration_seconds` exists beside it |
| `arbor.runtime.claims` / `parks` / `lease.lost` / `residents` / `hibernates` | counters, gauge | the node's lease work | partly | secondary | Nodes; Home (parks) | |
| `arbor.process.*` (cpu, rss, heap, goroutines, gc pause, fds) | counters, gauges | the process | yes | secondary | Nodes | |
| `arbor.node.storage_bytes` | gauge | database and blob bytes | yes | secondary | Nodes | |
| `arbor.outbound.deliveries` / `latency_seconds` | counter, histogram by outcome, ingress | webhook pushes | partly | secondary | Diag; Dep | GAP: per ingress on Dep's card, from this counter |
| `arbor.schedules.firings` | counter by outcome, schedule | schedule firings | partly | secondary | A-Set | |

## 7. Gaps found

The `GAP:` rows above, ordered by how much I think they matter: first what changes
an operator's decision in the moment, then what explains behavior, then what is
merely complete. Items 1, 2, 4, 6, 7 and 8 landed on 2026-11-09 (the status line).

1. **A held call's deadline** (`HeldCall.ExpiresAt`) and the tool's own reason (`Prompt`): the Answer job is time-bound, and *expires in 4 min* with *refund exceeds the auto limit* is what the approver needs. S-Ov's needs-me, A-Ov's, the hub.
2. **A closed session's outcome** (`Outcome.Status`, `EndReason`, `Summary`): no card says whether a closed session went well or why it ended; Sess's *done* has no kernel meaning without it. S-Ov's closed state, Sess's state column and a filter.
3. **The external id** (`Session.ExternalID`): the key the person asking about a session actually holds. Sess's search and the palette, S-Ov's facts.
4. **The session's kind, live or replay** (`Session.Kind`): replays are hidden by default, so one reached by a link reads as traffic. Sess's filter, S-Ov's head (*replay of case 12 in run 7*).
5. **Failing machinery outside any session**: outbound targets dead-lettering, schedules failing every tick, an open provider breaker, a node's `dev_secret` warning, a store unreachable. Drawn 2026-11-09 on Home's needs me from `views/attention` (`2026-11-08-design-console-views.md` §3; the page `web/src/design/pages/environment/Overview.tsx`), each item naming its app when it has one and counted on the app's row; the sources the view needs are `2026-11-08-design-console-views.md` §6. A-Ov's needs-me and Apps' tally still to follow.
6. **The budget mode** (`BudgetMode`, with `OnExhausted`): past 95 % the agent stops spawning and steers to finish, and under `refuse` new messages are turned away; the operator sees the behavior without the cause. S-Ov, beside *spent of cap*.
7. **A pending retry** (`retry`, `Park.RetryAt`, `RetryExhausted`): an actor waiting out a provider outage looks idle and healthy, and an exhausted one will not come back alone. S-Ov's needs-me, Topo's state.
8. **The agent's own words** (`AgentState.Status`, `Summary`, `Phase`, `Join`, `Inbox`): Topo's *doing* is the kernel's view; the agent's status line, its task, its phase, *waiting on 3 children* and *refusing customers* answer "what is each actor doing" better. Topo and its drawer, Chat's tile for the inbox control.
9. **Lineage** (`ForkedFrom`, `imported`, `Successor`, `Predecessor`, the `fork` events): a fork, an import or a hand-over read without its other end is half a story. S-Ov's head, the origin's Ledger.
10. **Caps other than the money cap** (`Session.Caps`, the steps cap, `Agent.Caps`, the threshold lines): a steps stop or a child's allowance parks an actor exactly as the money cap does, and the soft line before a hard stop is invisible. S-Ov's cap drawer, Actor.
11. **Unpriced calls** (`unpriced_calls`, `arbor.llm.unpriced`): a spend figure with unpriced calls behind it is too low, and must say so. Spend, A-Sp, S-Ov.
12. **The loop's own ledger events as marks** (`guardrail_block`, `model_failure`, `context_compacted`, `reply_invalid`, `budget_lever`): each explains a turn that went strangely and none is a Ledger mark. Ledger's marks strip.
13. **A revision's publish warnings** (`Revision.Requirements`) and required keys unset (`SchemaField.Required`, `Manifest.Vars`): a revision runs with what it was published with. Rev's row and head, the tree.
14. **Model versus tool money** (`model_micros`, `tool_micros`): the first split when tuning cost. A-Sp, S-Ov.
15. **Timers** (`Message.DeliverAt`, `Send.At`): an actor's scheduled wakes are invisible; the inbox by kind mixes due and future. Actor, Ledger's drawer.
16. **Lifetime deadlines** (`MaxLifetimeAt`, `Idle`): when the sweeper will end a running actor. Actor.
17. **A release's contract change** (`Build.Contract`): the change that breaks the application above. Rel's list.
18. **The pinned params** (`Definition.Params`): which models and prompts this session actually ran, including a fork's or an import's overlay. S-Ov, a peek from the revision fact.
19. **Node configuration drift** (`NodeReflection.Config`, `Tunable.Live`): a node not running the environment's value. Nodes, Set's Tunables.
20. **Which node an actor is on** (`LeaseHolder`): the first question when a node misbehaves. Actor, linking to Nodes.
21. **Archive and retention** (`SessionArchive.At`, `app.retention`): when a session was archived and when it will be purged. Sess's greyed rows, S-Ov.
22. **Push audience** (`Send.For`, `OutboxEvent.For`): a reply meant for one participant is invisible as such in another's tile. Chat.
23. **A flaky actor that recovered** (`FailedTurns` above zero on a running actor). Topo.
24. **The ingress's outbound target on its card** (`Ingress.Outbound`, `arbor.outbound.deliveries` by ingress). Dep.
25. **Memory and documents as lists, not counts** (memory notes, artifacts versions). Actor, S-Ov's drawer, the partition page.
26. **Invite expiry** (`Invite.ExpiresAt`). Set's Access.
27. The rest, each flagged *GAP (low)* in its row: participants who left, a participant's scopes and attributes, delegation, grants, a label's description, label moves in the draft, the release note and package, the tool set loaded, skills, a library behavior's `shown` keys, binding types and positions, a message's delivering binding, the unpark's author, a provider's listing freshness and context windows, a mixed-version fleet, the node that ran a turn, commit time, a tool's failure rate, cache hit rate, armed kernel faults on a replay.

### 7.1 Already projected, not asked for

The likeliest gaps are the ones the API already answers: the field is on a route's
JSON today and the console's view types (`views.ts`, `appViews.ts`,
`topologyViews.ts`) leave it out. Each is a view's field to add, not runtime work.

| Projected by | Field | Dropped by | Gap above |
|---|---|---|---|
| `heldJSON` (session and actor reads) | `prompt`, `to`, `correlation`, `expires_at` | `NeedsMeItem` | 1 |
| `sessionJSON` | `external_id` | `SessionOverviewView.head`, `AppSessionRow` | 3 |
| `sessionJSON` | `kind` | both session views, `AppSessionRow` | 4 |
| `sessionJSON` | `forked_from`, `imported`, `successor`, `predecessor` | `SessionOverviewView.head` | 9 |
| `sessionJSON` | `steps` (the steps cap), `caps` beyond cost | `SessionOverviewView.spend` | 10 |
| `sessionJSON` | `archive` | the session list | 21 |
| costs view (`GET …/costs`) | `mode`, `unpriced_calls`, per-actor `caps`, `meter` | `SessionOverviewView`, `TopologyActor` | 6, 10, 11, 14 |
| `agentJSON` | `retry` | `NeedsMeItem`, `TopologyActor` | 7 |
| `agentJSON` | `task_status`, `summary`, `phase`, `inbox` | `TopologyActor` | 8 |
| `agentJSON` | `failed_turns`, `turn_count`, `lease_holder` | `TopologyActor` | 20, 23 |
| `parkJSON` | `error`, `step` | `NeedsMeItem` (park: `reason` only) | 7 |
| `stepJSON` | `notes`, `digest`, `cost` | the ledger view is not typed yet | 12 |
| `ledgerEntryJSON` | `origin_pos`, `fork_point` | the ledger view is not typed yet | 9 |

The `LEVEL?:` rows, for the same stamp: placement prominence on S-Ov and Sess;
Sess's *done* state; the actor's private state on its page's face; the step number's
meaning (per turn or per session); *seat* for a role; the ingress's outbound target
only on its page; the caps' pointer to the app's Settings when they are revisioned;
a crash's reason only in Diag.
