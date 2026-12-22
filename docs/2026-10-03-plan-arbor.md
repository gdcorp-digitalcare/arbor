# Arbor plan of action

**Plan · stands · written by the owner with Claude sessions.**

> **The gateway removed (2026-11-06).** The gateway kind and the v1 gateway this plan
> names (a protocol surface over a session) became the ingress's `kind`. The design that
> removed it is `docs/2026-11-06-design-exposure.md`: the session declaration (`bundle({ session: {
> roles, partition, exposed } })`) says how an app's sessions are made and which roots
> the outside reaches, each root's `.participants` is its gate, and the ingress carries
> the protocol and the outbound target. `docs/model.md` is the system as it is; the text
> below is the record as built.

Status: drafted 2026-09-29 against the code as it stands and `model.md` as
decided on 2026-09-28. `tasks.md` is the checklist; this document is the
order, the dependencies, and the definition of done for each step. When
the two disagree, fix `tasks.md`.

## 0. Goals (stated 2026-09-29)

Arbor, this repository, is the **framework**: nothing in it is specific to
any company. Four goals define done for the framework; everything else is
ported as a corporate **integration** in a separate repository that imports Arbor.

| # | Goal | Milestone |
|---|---|---|
| 1 | A vendor-neutral framework with sensible abstractions where a company layers in its own auth, tool registry, config source, pricer, and wire protocols | G1: the integration seams |
| 2 | Documentation for humans who do not like to read, giving the gist of why things are designed the way they are | G2: `why.md`, a tour, a decisions-at-a-glance page |
| 3 | Developer experience: an embedded UI (session list, session view, actor drill-downs, ledger timeline, step inspector, cost tree, traces) including the scripting IDE built for TLDR; telemetry from day one | G3: the UI |
| 4 | A local CLI runner for a single node | G4: `arbor run` |

### What is framework and what is integration

| Concern | Framework (Arbor) ships | Corporate integration adds |
|---|---|---|
| Authentication | `Authenticator` chain seam; `jwt`, `local`, `none` | `corporate` (the company's SSO JWT and service-account headers, SSO cookies, `X-Delegated-For`) |
| Authorization | `Authorizer` seam; audience → scopes from settings | AD-group mapping via the corporate feature-flag system |
| Tools | `ToolSource` seam; built-ins, MCP, sandbox tools; progressive loading | TLDR source wrapping TLDR's Go client |
| Prompts | `PromptSource` seam; `file` | the prompt service |
| Pricing | `Pricer` seam; null, YAML built-in sheet, live `Source` seam with in-memory cache | feature-flag and Redis sources; the gateway's cost headers |
| Model providers | `responses`, `chat`, `anthropic`; the gateway | none needed (gateways are endpoints in settings) |
| Wire protocols | `/v2` native API; `GatewayKind` seam for alternative surfaces | `care-v1` gateway kind |
| Settings source | files and the `PUT` endpoint | settings backed by the corporate feature-flag system |
| Stores | memory, SQLite, Postgres; memory and Redis ephemeral; local fs artifacts | S3 artifacts, MemoryDB IAM auth |
| Telemetry | OTEL, in-memory store, OTLP export, the embedded UI | Elastic APM, Langfuse sinks |

The rule: the framework ships at least one working implementation behind
every seam, the contract suite or conformance test for that seam, and a
documented registration point. An integration was then planned as a Go
module that imports Arbor, provides implementations, and composes its own
binary; that path was retired on 2026-10-18, and an application or an
integration is now a service above Arbor, reaching a node through the API and
`@arbor/client` (`docs/model.md` §6 "Applications above Arbor"). No integration code
lives in this repository; `model.md` §17.5, §18, and §19 keep the corporate
material as design references only.

### The one structural consequence (done 2026-09-29)

Go forbids another module from importing anything under `internal/`, so an
integration could not exist while every package lived there. The packages an
integration composes with are now exported (`domain`, `usecase`, `runtime`,
`script`, `store/*`, `httpapi`, `auth`, `telemetry`); `internal/` holds the
framework's own composition (`app`), its CLI, the retiring behaviors, and
the import-rule test. The module path is
`github.com/loaapp/arbor`, matching the repository. Still to
come: the public composition entry point (root package `arbor`), which
lands with the first injectable seams so its options are real.

## 1. Where we are going, in one paragraph

## 2. Sequencing principles

1. **Cost before features.** Every model call is priced from the first
   commit of the new loop; there is no "add cost later" step.
2. **One loop, then everything else.** Ledger endpoints, the v1 gateway,
   the SQLite store, and the UI all assume one behavior. Do not build on the
   two that exist.
3. **Protocol compatibility is a test, not a promise.** The v1 gateway is
   done when the v1 SDK's real client passes against a local node.
4. **Contract suites decide parity.** Anything with two implementations
   (stores, breakers, pricers, authenticators) ships with a suite that runs
   against both, in the unit tests wherever no external service is needed.
5. **Lift before writing.** ADK's Responses mapping and MCP conversion,
   TLDR's Sobek runtime, observability buffers, auth, feature-flag client,
   and admin UI skeleton are copied under their licenses before any
   equivalent is written.
6. **Keep the build green at every step.** Each work package lands in a
   state where `go build ./... && go test ./...` passes with no skipped
   tests.

Sizes: **S** under a day, **M** two to four days, **L** one to two weeks,
**XL** two to four weeks, for one engineer working with an agent.

## 3. Work packages

**Status, 2026-09-30** (the checklist with the detail is `docs/tasks.md`):

| WP | State |
|---|---|
| WP0–WP2 | done |
| WP3 loop engine | done: `loop/`, checkpoint per model call and tool result, resume by annotation, mid-turn drain, facets as baggage down to the gateway |
| WP4 script host over the engine | done except lifting TLDR's Sobek runtime (goes with the IDE): `--behavior script` is the default, ADK is gone, manifest-only bundles run the plain program, commit-time `TerminateSubtrees`/`Labels`, boot split, the cost record on every step |
| WP5 ledger as the read model | done: the `ledger_event` table (spawn, budget_denied, guardrail_block, context_compacted, model_failure, park at ledger positions), the step digest (`steps[].digest`, what the model saw), `/v2/sessions`, `/ledger` (+follow), `/costs`, event exposure per surface, `external_id`, `lifetime.idle`, the `outcome` event as an outbox row, `arbor admin session watch` over HTTP |
| WP6 auth seams | authenticator chain and authorizer done (`local` profile default); the GatewayKind seam remains |
| WP7 tool sources | registry, conformance suite, MCP source, `--tools`, the repeated-failure guardrail, tool cost (reported through the call's context, `_meta.cost_micros` from MCP, `ctx.cost` from sandbox tools, else the sheet's `tools:` per-call price) done; TLDR (integration) remains |
| WP8 local profile | done: `store/sqlite` on the contract suite, `--store/--ephemeral/--data-dir`, `arbor serve`, `arbor run`, kill -9 and resume; the composition root is the root package (`arbor.New` with the seams as options) |
| WP9 UI and IDE | the UI is the test bench (decided 2026-09-30): sessions, new-session form, forest, chat pane with live streaming and a composer, live ledger, step inspector, costs, traces done; next the fork button and step diff (with WP13); the scripting IDE (TLDR lift) later |
| WP10 coordination and context | `child_event` (parked, crashed, stalled, max_steps, closed), checkups, the context cache, and peer messaging (spawn-time groups, the delivery rule in every store, `send`, `broadcast`, `peer_msg` on subtree wiretaps), and the context module (working memory with artifact-backed placeholders, `recall`/`remember`, compaction as a provenance-linked prefix fold on the maintenance model) done; the self-wake maintenance activation and memory hygiene remain |
| WP11 fleet hardening | fleet-shared breaker, the live price sheet, metrics (calls, cost, unpriced, breaker transitions, turns; `/v2/admin/metrics` and OTLP), tool cost, budgets (pool, caps, modes, levers), bounds (tree depth, inbox) done; hedging (P2) remains |
| WP13 fork and replay | in progress (decided 2026-09-30, §20): `ForkSession` in every store, `usecase.ForkSession` (`--dev` only), `POST /v2/sessions/{id}/fork` and `arbor client fork` built 2026-10-02 with the loop's tool modes; next `arbor eval run` and ledger import; development and evaluation only |
| WP12 docs | continuous; README and `why.md` carry costs, budgets, memory, compaction and tool cost; settings examples under `examples/settings/` |


### WP0. Hygiene — S — no dependencies

Fix what is known broken before building on it.

- Honor `conflict.parked`: commit the park step, do not reclaim
  (`runtime/turn.go`, `internal/behavior/adk/turn.go`).
- Increment `failed_turns` on crash in both stores; park at
  `LifetimeConfig.MaxRetries`. Contract scenario.
- Declined checkpoints: return a declined signal so the behavior carries
  the entries, or buffer them in the runtime's pending set. Test under all
  three commit policies.
- One bundle hash: publish sha256(manifest‖artifact), verify at load.
- Move native routes from `/v1` to `/v2` now, while nothing is deployed
  (`httpapi/server.go`, CLI, tests, README).

**Done when:** the unit suite is green, a destructive-tool resume parks once
and stays parked, and a retry storm stops at the configured limit.

### WP1. Item model and providers — M — depends on WP0

The neutral format and the three providers, with no loop yet.

- `domain/items.go`: the Agents SDK item model (`message` with
  content parts, `function_call`, `function_call_result`, `reasoning`,
  `compaction`, `unknown`, `providerData`, `promptCacheBreakpoint`),
  JSON-identical to `@openai/agents-core` 0.18. Golden tests round-trip
  fixtures captured from the v1 SDK's history documents.
- `model`: `Provider{Generate, Capabilities}` over items and a
  streaming event type. Three implementations: `chat` on `net/http` (ported
  from the ADK adapter: accumulator, text tool-call recovery, think
  filter), `responses` on the official OpenAI Go SDK (items, reasoning
  round trip with encrypted content), `anthropic` on the official
  Anthropic Go SDK (thinking blocks and signatures in `providerData`,
  `promptCacheBreakpoint` to `cache_control`, request shaped per model
  family). SDK clients are constructed hermetically: nothing from the
  environment reaches an endpoint.
- Usage normalization to `{input, output, cache_read, cache_write,
  reasoning}` on every provider.
- One conformance suite run against all three providers over a fake HTTP
  server: text, parallel tool calls, streamed deltas with partial tool
  arguments, malformed tool calls as text, provider errors by class.

**Done when:** the conformance suite passes for all three and the
Anthropic provider round-trips a thinking block through `providerData`.

### WP2. Pricer and model gateway — M — depends on WP1

- `Pricer{Price(ctx, PriceRequest) (PriceResult, error)}`, null pricer,
  YAML pricer with the built-in sheet, and a live-source pricer over a
  `Source` seam (feature-flag and Redis implementations later; the seam and
  an in-memory cache with refresh now). Provider-returned cost wins.
- `Policy{Candidates, Strategy}` produced by the existing model-config
  layering (`usecase/create_session.go`) and pinned in `params.models`.
  Settings validation of candidate equivalence.
- `Gateway.Generate(ctx, Policy, Request) (Stream, Served, error)`:
  candidate selection, bounded jittered retries before any output,
  fallback within the call, provider-opaque items dropped on a provider
  switch, `Served{provider, model, rank, attempt, cost}`.
- `Breaker` seam over a vendored copy of `sony/gobreaker` (both candidate
  libraries read the wall clock directly; the copy takes an injected
  clock), keyed per endpoint and model, with the throttled state on
  `retry-after`. Node-local implementation. Fake-clock tests through the
  seam.
- Admission control: per-endpoint concurrency cap and token bucket.

**Done when:** a fake primary returning 503 fails over inside one call
with the fallback's model on `Served`; an unknown model prices as
`unpriced`, never zero; a breaker opens, half-opens, and closes under a
fake clock; the five cache and reasoning buckets price correctly for an
Anthropic and an OpenAI fixture.

### WP3. The loop engine — L — depends on WP2

`loop` implementing `script.LoopRunner`.

- Assemble items from the window (existing `LoadSteps` walk for now) and
  the batch; call the gateway; dispatch tools through the toolset
  decorator; checkpoint after every model response and every tool result
  (move `Checkpoint` handling and the stable id scheme from the adapter);
  resume by annotation (move `resume.go`); stall activity; spans with the
  facets plus `llm.*` and `cost.*`.
- Step cost record and `Served` model on every assistant item.
- Platform tools defined once: `spawn`, `join`, `send`, `wait`,
  `set_label`, `note_write`, `note_read`, `tool_search`, `tool_unload`.
- `ToolSource` registry: built-ins and sandbox tools first (MCP and TLDR
  are WP7). Progressive loading with the loaded set in agent state.
- Port the ADK package's tests to the engine; delete
  `internal/behavior/adk` and the ADK module dependency when they pass.

**Done when:** the existing in-memory end-to-end test runs through the
engine, a mid-tool-call crash resumes with the same tool-call id, and
`go.mod` no longer requires `google.golang.org/adk`.

### WP4. One behavior: the script host over the engine — M — depends on WP3

- `--behavior script` in `internal/app/behavior.go`: loader with `KV` =
  the ephemeral store, `LLM` = the gateway, `Loop` = the engine;
  `loader.Behavior(coord)` as the node's behavior. Manifest-only bundles
  run as hook-less bundles. Remove the `adk` and `echo` cases from the
  node (echo stays a test double).
- `--manifest` accepts a build dir.
- Boot-batch split in the runtime.
- `StepCommit.TerminateSubtree` and `StepCommit.Labels` applied by memory
  and `commit_step`; the host stages them. Contract scenarios.
- Lift TLDR's Sobek runtime (`compile`, `bridge`, `loop`, `instance`,
  `tsgen`, `tsgate`, `static`) under `script`, one VM per
  activation, Arbor's host protocol and protocol test unchanged on top.
- Cost record on the step commit: `turn_step.cost`, `agent.spent`,
  `session.spent` in both stores; contract scenario that session spend
  equals the sum over steps.

**Done when:** `examples/care-ts` runs end to end on a node with a real
model server, hooks fire in the sandbox, a `set_label` from a hook lands
on the session, and the demo scripts pass unchanged except for flags.

**Milestone M1 (WP0–WP4): one loop runs a TypeScript bundle with a priced,
fallback-capable model call on every step, and the extension seams are
exported (goal 1).**

### WP5. Ledger as the read model — M — depends on WP4

- `turn_step.pos` and `digest`; `ledger_event` table for `spawn`,
  `budget_denied`, `guardrail_block`, `park`, `outcome`, `model.fallback`,
  `reply.retracted`, `promoted`, `feedback`.
- `ReadLedger`, `LedgerSince` including steps and events; `ReadCosts` by
  path prefix; `FindSessions(labels, status)`.
- `/v2` routes: `GET /v2/sessions`, `/v2/sessions/{id}/ledger` (JSON and
  SSE), `/v2/sessions/{id}/costs`, `/v2/sessions/{id}/forest`. The
  conversational surface `/v2/agents/<agent>/…` mirroring v1's routes with
  item-level SSE events. `arbor admin session watch` moves onto HTTP.
- Retraction end to end: gateway emits, ledger records, SSE frame carries
  the retracted id, CLI tail renders it.
- `external_id` on create; `end_reason` on outcome; `lifetime.idle` in the
  sweeper.

**Done when:** `arbor admin session watch` no longer opens the stores, a forced
mid-stream fallback shows a `reply.retracted` event before the replacement
in the ledger, and session cost from `/costs` equals the sum of step costs.

### WP6. Edge auth seams and the gateway-kind seam — S/M — depends on WP5

Framework side only; the corporate integration implements the rest.

- `Authenticator` chain (`jwt`, `local`, `none`) producing `Identity`;
  `Authorizer` mapping to coarse scopes from settings; both exported.
- `GatewayKind` seam: a registered kind receives the session, the entry
  root's item stream, and the use cases, and serves its own routes at the
  mount path. The native `/v2/agents/<agent>/…` surface is itself one kind,
  which proves the seam. The `care-v1` kind, `session.promote`, `feedback`
  and `breadcrumb` events are specified in `model.md` §17.5 and §18 and
  built in the integration; the framework ships the ledger event kinds they need.

**Done when:** a test registers a toy gateway kind from outside the
package and serves a session through it, and the native surface is
implemented as a kind.

**Milestone M2 (WP5–WP6): the ledger is the read model, the `/v2` API is
real, and an integration can add a wire protocol without touching the core.**

### WP7. Tool sources — M — depends on WP3, parallel with WP5–WP6

- MCP source on the official Go SDK (stdio and streamable HTTP), with
  ADK's content conversion lifted; annotations from the server.
- The `ToolSource` seam exported with a conformance test an integration's source
  (TLDR) runs against; `needs_approval`-style remediations as
  hibernate-and-resume in the framework.
- Toolset guardrails: TLDR's verdict folding extended with `warn` and
  `halt`; cycle detection over `(tool, sha256(args))` history; per-turn
  caps. Guardrail blocks are ledger events and digest entries.

**Done when:** a bundle selects `github.*` from an MCP server and a tool
from a test source registered from outside the package by selector alone, a repeated identical failing
call is blocked on the configured count, and the block appears in the
ledger.

### WP8. Local profile — L — depends on WP4, parallel with WP5–WP7

- `store/sqlite` CoordinationStore ported from `store/memory` (WAL,
  single writer, in-process `WatchWork`), pure-Go driver, running the
  coordtest suite in the unit tests.
- `--store sqlite:<path> | postgres://… | memory`, `--ephemeral memory |
  redis:<addr>`, `--data-dir`; `--in-memory` becomes the memory pair.
- `arbor run <app.ts | dist | manifest> --input k=v [--settings]`: build
  in-process, publish, put settings, create session, post the task, tail,
  print the final reply, exit by outcome. `arbor serve --data-dir`.
- Local authenticator default; artifacts under the data dir; the built-in
  price sheet and null pricer as the local pricer chain.

**Done when:** `arbor run examples/care-ts --input customer_id=1` against
Ollama completes with exit 0 on a machine with no Postgres or Redis, and a
`kill -9` of the process mid-turn followed by `arbor serve` resumes the
session from the SQLite journal.

**Milestone M3 (WP8): the single-binary CI and personal-utility deployment
exists (goal 4).**

### WP9. Embedded UI and scripting IDE — L/XL — depends on WP5, parallel with WP8

Goal 3. Built from TLDR's `web/admin` skeleton (Vite into a `go:embed`
dir served at `/ui/`, same origin, bearer token or local auth), no CDN
dependencies.

- Views in order: **session list** (FindSessions with label and status
  filters, cost and model columns), **session view** (forest with status,
  phase, residency, spend per agent; the ledger timeline, interleaved and
  live over SSE, with fallbacks and retractions visible), **actor drill-down**
  (an agent's turns and steps; the step inspector with items, effects,
  digest, cost, serving model, and withheld items), **cost tree**, **traces**
  (TLDR's waterfall over the in-memory telemetry store).
- **Scripting IDE**: TLDR's Monaco editor and IDE kit over Arbor bundles:
  ambient d.ts for `@arbor/sdk`, tool d.ts generated from the node's
  `ToolSource` registry, build and test through the existing esbuild
  pipeline exposed as an endpoint, publish to the local store, run a
  session from the editor and watch it in the session view.
- Telemetry is the same store the CLI's `arbor trace` reads; the UI adds
  no second pipeline.

**Done when:** every demo script can be followed live in the browser
instead of `arbor admin session watch`; a bundle can be edited, built, published,
and run without leaving the UI; a fallback and a retraction are visible in
the timeline.

**Milestone M4 (WP9): the dashboard and IDE the whole effort was for
(goal 3).**

### WP10. Coordination and context — L — depends on WP5

- `child_event` messages and `checkup` wakes; peer messaging gated at
  spawn; context cache with the commit watermark.
- Then the context module design (§9): window strategy, compaction with
  provenance, working memory and `recall`, artifact placeholders with
  refs.

**Done when:** the fan-out demo wakes the parent on a child park instead
of the join timeout, and a hot agent's activation makes no `LoadSteps`
call.

### WP11. Fleet hardening (framework) — M — depends on WP2, WP6

- Fleet-shared breaker signal as the second `Breaker` implementation.
- Redis pricer source with in-memory cache; the live `Source` seam
  documented for an integration's config system.
- Metrics: a MeterProvider and the `budget.*`, `cost.*`, breaker
  transition instruments.
- Budget caps and modes (§10.2), the in-path policy, `SetBudgetCap`.

### WP12. Documentation for humans (goal 2) — S, continuous

- `why.md` (drafted 2026-09-29): the problem, the seven ideas, what you
  get, what Arbor is not.
- A tour: one demo followed in the UI with screenshots, ten minutes.
- Decisions at a glance: the §14 decisions log reduced to one line each
  with a link to the section.
- The README as a five-minute path: install, `arbor run`, open the UI.
- Refreshed as each milestone lands; a milestone is not done until its
  page in the tour exists.

### WP13. Fork and replay (§20) — M — depends on WP5, WP7

The ledger is the cassette. `ForkSession(from, at)` copies a session's
rows to a chosen position into a new session (contract-tested in all three
stores; artifacts read through the origin); the loop's `callTool` gains a
mode (`recorded` answers from the journal by name and arguments, `live` is
explicit and refused by destructive tools, `stubbed` takes an eval's
results); `POST /v2/sessions/{id}/fork` and `arbor client fork`; then
`arbor eval run scenario.yaml` (origin → fork point → injected messages →
assertions on the resulting step: reply, tool calls, outcome, cost,
events) and a ledger import so a transcript from anywhere can be forked.
A node capability, on in the local profile and off in production.

### Ported in the corporate integration (not in this repository)

`care-v1` gateway kind, `session.promote` wiring to the company's customer system, the TLDR
`ToolSource`, the `corporate` authenticator and AD-group authorizer, feature-flag
settings and pricer sources, the gateway cost-header transport, S3
artifacts, MemoryDB IAM, Elastic and Langfuse sinks, the prompt service.
Each has a seam, a neutral implementation, and a conformance test in the
framework before it is ported.

## 4. Order and parallelism

```
WP0 ─ WP1 ─ WP2 ─ WP3 ─ WP4 ══ M1 (goal 1 seams exported)
                          ├─ WP5 ─ WP6 ══ M2
                          │     ├─ WP9 ══ M4 (goal 3)
                          │     └─ WP10
                          ├─ WP7
                          └─ WP8 ══ M3 (goal 4)
WP11 trails WP2 and WP6. WP12 runs alongside every milestone (goal 2).
```

WP0 through WP4 are one track and should not be parallelized; each step
changes the ground the next stands on. After M1, three tracks can run at
once: the read model and UI (WP5, WP6, WP9), tools (WP7), and the local
profile (WP8). If only one track runs, the order is WP5, WP8, WP9, WP6,
WP7, WP10: ledger first because everything reads it, local runner second
because it is the deployment you will use daily and the UI's host, the UI
third because it is goal 3, then the seams the integration needs.

## 5. Risks and how each is contained

- **The loop rewrite regresses resume or checkpoint behavior.** The ADK
  package's three thousand lines of tests mostly test our logic; they are
  ported before the adapter is deleted, and the failover demo is the
  end-to-end check.
- **Provider quirks eat time** (Responses reasoning items, Anthropic
  thinking round-trips, cache breakpoints). Contained by the lifted ADK
  mapping for Responses and a conformance suite that every provider must
  pass before it is wired.
- **The v1 message model differs from raw Responses items in small
  ways** (`callId`, `function_call_result`). Contained by golden fixtures
  captured from real v1 history documents, tested in WP1.
- **SQLite concurrency surprises.** Contained by the single-writer design
  copied from the memory store and by the contract suite; two processes on
  one file is documented as unsupported.
- **Scope creep in the UI.** Contained by the view order: sessions and
  ledger timeline first, and TLDR's kit for the rest.

## 6. Decisions that remain open

- `failsafe-go` versus `sony/gobreaker` behind the breaker seam (an hour
  of evaluation in WP2).
- Whether `broadcast` for peer groups is a model tool or hooks-only (WP10).
- Retraction default for voice (§17.6): decide when voice ships.
- Hedging: P2, built when latency asks for it.
