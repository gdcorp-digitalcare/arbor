# Why Arbor is built the way it is

Two pages. Every idea below has a longer treatment in `model.md`; this is
the version for people who will not read that.

## The problem

Agent frameworks give you a loop: call the model, run the tools it asks
for, repeat. They stop there. Everything a production system needs around
that loop is left to you: what happens when the process dies mid-tool-call,
how a conversation ends, how a parent finds out a helper got stuck, what a
turn cost, why the agent did what it did, and how to run the same thing on
a laptop and in a fleet. Teams end up bolting on a workflow engine, a
second timer system, an analytics pipeline, and a hand-rolled "wake the
agent" endpoint. We did exactly that once. Arbor exists so nobody has to do
it twice.

## The seven ideas

**1. An agent is a row, not a process.** Nothing runs between turns. A
message arrives, a node claims the agent's row, runs one turn, commits, and
lets go. Idle agents cost nothing, a conversation can span days, and a
crashed node is just an expired lease that another node picks up. Agents in
one session can run on different machines. This puts Arbor in the Orleans,
Temporal, and Durable Functions family rather than the Erlang one, and it
fits work whose latency is dominated by model calls.

**2. The step is the unit of commit.** A turn is a sequence of steps, and
each step (one model response, or one batch of tool results) is committed
before the next begins. The model's requested tool calls are journaled
before any tool runs. So when a node dies mid-call, the next node knows
exactly which calls were in flight and decides by each tool's setting, with
no person needed by default: re-run the read-only and idempotent ones under
the same idempotency key, and tell the model any other has an unknown
outcome; a tool's author may choose to ask a person, or to park. Duplicated effects are confined to one
step. No other agent framework we know of gives you this without a
workflow engine underneath.

**3. One ledger, in causal order, is the record.** Every message, tool
call, reply, spawn, budget denial, guardrail block, fallback, and
retraction takes a position from one sequence at the moment it is
committed. Reading a session's ledger gives the interleaved story of every
agent in the forest, which is what a postmortem, an eval judge, and the
dashboard all need. There is no channel between agents that the ledger
cannot see. Coordination is allowed only where it can be observed.

**4. Hooks decorate the loop; nobody writes the loop.** An app is a
TypeScript bundle that declares agents, how they are wired, and hooks at
fixed moments (boot, before a turn, after a turn, when a child reports,
when the agent ends). The model loop itself, with its tool dispatch,
retries, checkpoints, and telemetry, is Go, the same for every bundle, and
never yours to get right. Settings (who may open sessions, prompt values,
which models, how the outside reaches an agent) are data, changed without
a release.

**5. Cost is recorded per call, from the first call.** Every model call
and every tool call produces a cost record with the provider and model that
actually served it, priced from a pluggable sheet unless the provider
returned a dollar amount. Rollups exist for an agent, an agent plus its
helpers, each root's tree, and the session, and every one of them can be
re-derived from the step rows. Budgets, when set, drive platform levers
(spawns, compaction, model choice) before they touch the conversation, and
the model is never shown a number it could optimize against.

**6. Models are a policy, not a choice.** An agent is pinned to an
ordered list of candidates and a strategy. The model gateway prices every
call, retries within a candidate, fails over to the next when a provider is
down, breaks circuits so a fleet learns once, and records which model
served each call so an eval never mistakes a fallback turn for a normal
one. If the customer already saw half a reply when the provider died, the
replacement is announced with a retraction, in the ledger and on the wire,
because a visible restart beats dead air.

**7. One binary, two profiles.** The same code runs as `arbor run app.ts`
on SQLite in a CI job, and as a Postgres and Redis fleet in production.
Three storage abstractions, each with an in-memory, a local, and a
production implementation, and one contract suite per abstraction that
every implementation must pass. That suite is what makes the second
profile safe to have.

## What you get

- One binary. `arbor run app.ts --task "…"` builds your TypeScript, runs
  the task in-process, streams what the agent says, and exits by the
  result; `arbor serve` is the same thing as a long-lived node on SQLite
  with the UI at `/ui/`; `arbor node` × N is the fleet on Postgres and
  Redis. Same code, same tests.
- A dashboard that shows the forest, the ledger as it happens, each step's
  entries and effects, what every call cost, and where the model switched.
  It reads the same `/v1` routes the CLI does.
- Failover you can demonstrate by killing a process mid-turn: the next
  process (or node) resumes from the journal, and a tool call caught
  mid-flight is handled by its annotation.
- Sessions that end exactly once, with a reason, on one sweeper, and one
  `outcome` event per session that a CI job or an eval reads.
- Models as a policy: candidates, retries, fallback, a breaker the whole
  fleet learns from, retraction of half-streamed text, and the serving model
  on every item in the record.
- Tools from anywhere by selector: the platform's, your bundle's, MCP
  servers, a company registry; every one with annotations and a cost record
  (what the tool reported, else the sheet's per-call price, else unpriced).
- Money as a first-class fact: every model and tool call priced at the
  commit, a pool per session and a cap per agent that no parent can mint
  past, and budget pressure that pulls the platform's levers (fewer spawns,
  earlier compaction) before it ever steers the conversation, and then as a
  directive rather than a number the model could game.
- Memory that forgets nothing it could be asked for: large results become
  artifacts behind placeholders, remembered facts and compacted spans stay
  one `recall` away, and every summary names what it covered.
- A TypeScript SDK that is functions and values, hooks around a loop you
  never write.
- An eval export that is the ledger, not a reconstruction of it.

## What Arbor deliberately is not

Not a fast in-process actor system: a hop between agents is a store round
trip and a commit, fine at model-call latency, wrong at hundreds of
messages a second. Not a workflow engine: there is no DAG, no activity
type, no replay; there are agents, messages, and commits. Not opinionated
about prompts, memory strategy, or tools: those are modules and sources
behind abstractions, and a company's versions of each are layered on from
outside the core.
