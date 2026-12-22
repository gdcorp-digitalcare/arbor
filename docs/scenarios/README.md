# Scenarios

Three end-user scenarios, written from first principles and not from the
console as it is, to find out what Arbor must be for real apps. Each is a set
of chairs (the people who sit down and use the thing) in the owner's prose,
followed by the decisions that chair settled once the story was mapped onto
what the kernel, the catalog and the modules can and cannot do.

| Scenario | App | Chairs |
|---|---|---|
| [rpg.md](rpg.md) | A tabletop RPG site: a narrator, a facilitator, players | builder, operator, participant |
| [support.md](support.md) | FlavaTown.ai customer support: a customer assistant, a Townie assistant, a lifecycle actor, humans in a queue | developer, customer + Townie |
| [arborclaw.md](arborclaw.md) | A personal assistant on one laptop: scheduled reports, notes, a dashboard, a coach | developer, operator, user (all one person) |

The decisions sections in each file are the record. This file is the view
across them: what every chair asked for, how often, and where each ask lands.
Where any of it disagrees with the code, the code wins; where it disagrees
with the older design documents, the scenarios win.

## What every chair asked for

Seven patterns hold across all three apps.

1. **Nobody but the operator sees Arbor.** Every participant chair is the
   app's own UI on the client SDK: the RPG site, the support widget and the
   Townie console, the assistant's dashboard. Arbor's console is the
   runtime operator's view and nothing else. Which Arbor nouns an app shows
   its users (the assistant shows "prompt" and "memory", the RPG site shows
   none) is the app's call.
2. **The plain actor is the workhorse.** Front routes the customer, the
   lifecycle actor keeps the clocks, the scheduler re-arms timers and
   spawns jobs, the dashboard's state actor absorbs clicks. None of them
   calls a model. The agent is the special case, and the sustainable app is
   one where most steps cost nothing on the meter.
3. **Authority is pulled, never pushed.** A refund, a credit, a dice roll,
   a `claude -p` run: each is a held call that the addressed participant
   answers. No authorization codes, no messages that carry power. The one
   push that was asked for (the Townie assistant changing the customer
   assistant's model) stays open until a second app wants it.
4. **Continuity lives in the modules, not in the session.** Sessions are
   short: an evening of play, one contact, one command, one scheduled job.
   What spans them is the partition (a campaign, a customer), memory at
   partition or app scope, artifacts (chronicles, case summaries,
   dossiers, reports) and labels (queues, priority, status). The one
   session that never closes holds a scheduler and grows by a few steps a
   day. A year of use is a chain of sessions in one partition, not one
   session.
5. **Completion.** All three apps need a root to end its own session from
   inside a turn: the wrap-up, the 30-minute ticket-and-close, the finished
   command. Decided for the RPG, declared on the actor, off by default,
   roots only.
6. **The layer above has three shapes, one contract.** A website with a BFF
   in front of it (support's customer side), a client that talks to Arbor
   directly (the Townie console, the RPG site), and a glue daemon on the
   same machine (the assistant). All of them hold a token, open sessions,
   follow streams, answer held calls, and read artifacts through the same
   generated types.
7. **Operators tune and troubleshoot.** They rarely change anything that
   is not a code change in disguise. The spine is cost, actor, session,
   conversation, fork, compare. Settings are reached from the session the
   operator is looking at, and most of the settings surface shrinks to
   overrides. The lens they reach for is the actor, not the ledger.
8. **An app may tune itself; only another app may change its structure.**
   Steering at run time lives inside the session as actors: the wiretap,
   the observer, the lifecycle actor. An app's own actors may write its
   overrides and memories, never its code. Structural change (the topology
   or the code is wrong) is another app's doing, under a grant: the drafter
   today, a steward that watches an app's sessions, stages drafts, trials
   them against the record and asks a human to release, tomorrow.

The rule for where Arbor stops, from the assistant's developer chair, fits
all of this: Arbor acts only inside a step, on a message that woke an actor
(a timer counts). Everything that must happen with no message in flight is
the integration's. Everything that is an actor's doing, the record of it, and
the operator's view of that record is Arbor's.

## The partition

A partition is a key on a session and nothing more, and the scenarios made
it carry three jobs.

- **Continuity.** Memory and artifact kinds at partition scope, read by the
  next session's actors when they wake; standing in the partition is how a
  participant reaches them before their next session exists. Built.
- **Locality.** The shard key, the hash tag, the unit of retention and
  archive policy, what a cold query pins to. Every row already carries it;
  nothing to build but the policy.
- **An authorization boundary.** It is one by construction when the gateway
  takes the partition from the identity, since a participant then can never
  stand in another. From an input it is only as strong as the app. Gap: a
  partition claim on a minted participant token and a gateway source that
  reads it, so the BFF decides once and the node enforces everywhere.

Which is a workflow and a run in Temporal, and the comparison is worth
keeping as prior art, not as a vocabulary. Arbor's replay is the stronger
of the two (the fold replays the record and never re-runs code), so
deterministic workflow code, its patching API and the sandbox's
non-determinism rules are not borrowed; injected clock, random and the
record give the same guarantee by construction. Around the run, these ideas
are borrowed, under Arbor's own names:

| The idea (Temporal's name) | Arbor today | Arbor's shape and name |
|---|---|---|
| Address the workflow, not the run (signal-with-start) | The BFF finds or opens the session, then posts | **Partition addressing**: post to a partition and the node routes to its active session or opens one. The app declares its **partition mode**: `one` (at most one running session; a second open is refused naming it; a post after a close opens the next, and a root may name its successor), `many` (the default: every open and every post a new session, addressed by id), `once` (one session ever per key; after it closes a post or open is refused naming it). Named plainly, not after Spring, and apart from a root's `instance: singleton`, which is another thing |
| Continue-as-new, forced at the history limit | Nothing; a session may grow for a year | **A successor**: a root ends its session naming a successor in the same partition, linked on the row, state carried by memory; a steps counter on the meter whose cap nudges the app to do so |
| Schedules: a spec, an overlap policy, pause, a visible next run | A scheduler actor re-arming a delayed self-send | **A schedule**, declared in the bundle, its spec an environment setting, firing as a post to a partition; the operator sees and pauses it |
| Activity retry policy and schedule-to-close timeout | A tool call fails once; progress is the heartbeat | **Retry** on a tool: attempts, backoff and a deadline declared where the tool is |
| Query | The state an actor committed with its last step | **An actor's state**, read as it is (`actor.state()` in the client SDK, the state panel in the console). No projection: the state is what the actor keeps, and a view of it is the actor's job or a module's |
| Update | A held call, answered | Not borrowed. A held call has an answer; Arbor claims no update semantics beyond that |
| Signals, activities, child workflows, search attributes, worker versioning, Nexus | Messages, tools, children, labels, the catalog with pinned revisions, `arbor:node` | Nothing to borrow; already here under Arbor's names |

## What each ask landed on

Status: **exists** as written; **shaped** means it exists in a different
shape than the story assumed and the story was corrected; **decided** means
agreed in a scenario, not built; **gap** means asked for and absent;
**deferred** means one app wants it and the rule is to wait for a second.

### Kernel

| Ask | Asked by | Status | Note |
|---|---|---|---|
| Durable timers | support, assistant | exists | A delayed send to oneself; cannot be withdrawn yet (the actor ignores the wake) |
| Children by template, reports, a grandchild judge | support, assistant | exists | A child per subagent category, a child per scheduled job |
| Peer edge, wiretap, batch wake policy | support | exists | The whisper; ten events or ten minutes |
| Held calls: approval, client tool addressed to a participant | all three | exists | Refund, credit, Accept/Reject, dice, `claude -p` on the laptop |
| Progress from a tool to watchers | support | exists | The widget's "looking up the policy" |
| Labels set by an actor; sessions listed by label | support | exists | The queue, "needs attention", three chilies |
| Meter caps and conserve mode | support, rpg | exists | The flood and the credits |
| Partition | rpg, support | exists | The campaign, the customer |
| Entry per participant; a reply addressed to one participant | rpg, support | exists | Turn-taking, the handoff |
| A plain actor as entry, router, scheduler or state | support, assistant | shaped | Front is the entry, not a rebinding: nothing retargets a participant's entry mid-session |
| Join and leave as client events; a participant status | rpg, support | shaped | "Checking out" and a transfer request are message kinds the app defines |
| Injected randomness | rpg | exists | The narrator's own rolls |
| A root ends its own session | all three | shaped | A root may already terminate itself with an outcome, and a session closes with its last actor. Missing: the declaration (off by default, roots only), ending a session while other actors are live, and the agent tool. First kernel item |
| Fork in production as an isolated trial; fork onto a revision or label | rpg | decided | Fork is dev-mode only today and runs the origin's revision; it also copies module state as of the call |
| A per-actor cap | assistant | gap | The meter caps a session; "no one workload blows the budget" needs the actor |
| A message that references artifacts | assistant | gap | A user message carries text only; images and files go to artifacts first |
| Partition addressing and partition mode | support, assistant | gap | Post to a partition; the node routes to the active session or opens one; `one`, `many` or `once` per app (decided 2026-10-11, docs/tasks.md item 9) |
| A successor session; a steps cap | all three | gap | A year of use as a chain of sessions in one partition |
| A partition claim on a participant token | support | gap | Makes the partition an authorization boundary when it is not identity-sourced |
| Retry on a tool | support, assistant | gap | Attempts, backoff and a deadline declared where the tool is |
| Schedules as a declared noun | assistant | gap | Declared in the bundle, spec per environment, fired as a message to a partition, visible and pausable |
| Steering another actor's levers from a peer | support | deferred | Candidate: an actor adjusts its own levers from a hook when a granted peer asks |

### Library and modules

| Ask | Asked by | Status | Note |
|---|---|---|---|
| Memory at session, partition and app scope | all three | exists | History, the campaign, preferences |
| Artifacts: kinds with schemas, bytes with a mime, search | all three | exists | Chronicles, the close view, case summaries, the agreement, reports, dossiers; media need no new storage |
| `arbor:http`: recorded outbound HTTP under a grant, credentials by secret ref | support, assistant, rpg | gap | Every integration is a tool in an actor; today the only way out is a held call something outside completes. The most-wanted gap |
| `arbor:node`: Arbor's own API from actor code under a grant | assistant (twice), rpg's tuner | gap | A health monitor, a self-tuning assistant and a tuner app all want stats, ledgers, overrides and prompts from inside an actor. Native: the module calls the use cases in-process, never the node's HTTP API |
| Outbound target on the gateway (webhook, SQS, Kafka, Kinesis) | support | gap | A new binding target kind, at least once, idempotent on the entry; a hosted assistant would be the second app |
| A queue module; a partition-level meter | support, rpg | deferred | The queue is a label query; credits are the product's |

### Catalog, CLI and the dev cycle

| Ask | Asked by | Status | Note |
|---|---|---|---|
| Builds, releases, revisions, labels, per-gateway routes with splits | rpg | exists | The operator's story ends on a split the catalog already has |
| Exchange records (the model call as made) | rpg, assistant | exists | "Why did this tool call return that" |
| Semver bundles from `package.json`, promoted by reference; revisions monotonic per environment; `release` moves a label | rpg | decided | Release versions have no lineage today |
| Three kinds of settings: defaults in the repo, environment values on the node, overrides pulled back | rpg, assistant | decided | The assistant writes overrides from inside a conversation and `arbor pull` shows them |
| Local-first: an embedded node that is also the npm registry; environments by name; an on-laptop production node is a named environment, not the dev node | rpg, assistant | decided | |
| The filesystem-first CLI (`init`, `env`, `dev watch`, `deploy`, `release`, `settings`, `pull`, `npm setup`, `session`, `docs`) | rpg, assistant | decided | The largest single build item; today's CLI is serve, node, run, client, admin, seed, soak, trace |
| Per-app npm package: generated types, bound contract, dist-tags | all three | decided | Both support UIs share one contract; the dashboard and the RPG site each build on theirs |
| Replay against recorded exchanges; compare; trials as sets of forks; a tuner app | rpg | decided | Where the operator's energy goes |
| A per-actor model override | rpg | gap | A model is an environment value by role; the narrator shares its role |
| Clone a single-node database and blob directory | assistant | gap | One verb; the per-session archive is the cross-node form |
| The CLI as an agent's tool: non-interactive, JSON, exit by error category, docs inside | rpg, assistant | decided | Error categories already map to exit codes |

### Console and product

| Ask | Asked by | Status | Note |
|---|---|---|---|
| Cost rolled up by actor | rpg | gap | Stats group by app, revision and gateway |
| Calls per day by provider and model | assistant | gap | The facet is on every span; the grouping is missing |
| The node's storage as a metric | assistant | gap | Database and blob size |
| A narrative session view with the ledger behind it; a compare view | rpg | decided | The operator's spine |
| The console's URLs as a contract an app deep-links to | assistant | decided | A session, a step, a call, a prompt, a revision |
| What the follow stream must carry | rpg, support | decided | Replies to one participant, client tool requests, artifact changes, participant status, spend, progress, whispers and labels for the audiences allowed to see them |

## What this asks of the console

The exercise began as a question about the console. The three scenarios
answer it without once walking the console as it is.

- The console is the runtime operator's view. The chat pane, the join page
  and the creation wizard are the layer above wearing the console's clothes;
  each scenario builds its own, on the client SDK, and the assistant's
  builder never opens the console in the development loop at all.
- Its spine is spend and sessions. Spend by app, revision, actor and model;
  sessions by label and partition, each opening into a narrative view with
  the ledger, the exchanges and the held calls behind it, and fork and
  compare one step away.
- A session's front page is the actor view: the topology with flow on the
  edges (messages per minute) and spend and state on the nodes, each node
  opening into that actor's state, its conversation and its slice of the
  ledger. Every span already carries the actor, its parent and the message
  kind, so this is a view over data the node has. Definitions (the revision, its labels and splits,
  the overrides, the prompts) are a side panel reached from a session, and
  the split belongs on the version, not on a gateway tab.
- Its URLs are an API. The assistant's dashboard links into it for one
  call or one prompt, so each noun needs a stable address.
- Authoring leaves it. Code lives in a project directory and arrives by
  deploy; the editor and the drafter become a workspace for a hot fix, not
  the front door.

## Build order the scenarios imply

Counted by how many apps want each item, and by what blocks the chairs
from being played for real.

1. `arbor:http`. Three apps, and no integration story without it.
2. Completion, declared on the actor. Three apps; mostly there, the grant and the whole-session end are the work.
3. The client SDK, the per-app package and the npm registry on the node.
   Three apps; the participant chairs cannot be built without it.
4. The filesystem-first CLI and the local node, with environments by name.
   Two apps; the builder chairs cannot be played without it.
5. The actor as a unit the operator can see and bound: cost by actor, a
   cap per actor, a model override per actor. Two apps, three asks.
6. `arbor:node`. Three wants across two apps.
7. The operator's loop: replay from recorded exchanges, fork in
   production as a trial, compare. One app, but it is where the operator's
   time goes.
8. The outbound target. One app today; the hosted assistant is the second.
9. The partition's borrowings: partition addressing and mode, the
   successor and a steps cap, the partition claim, schedules, retry on a
   tool.
10. The small ones: stats by provider and model, storage as a metric, the
    clone verb, a message with artifact references, withdrawing a timer, a
    fork that copies module state as of the position.

Left open on purpose: steering another actor's levers, a queue module, a
partition meter, and what an app other than the assistant calls Arbor's
nouns when it shows them.
