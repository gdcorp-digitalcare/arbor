# Hermes Agent vs Arbor

**Note · stands · written by the owner with Claude sessions.**

Status: comparison notes, 2026-09-13. Input to the decisions log in
[`model.md`](./model.md), not a spec. Reviewed against
[NousResearch/hermes-agent](https://github.com/NousResearch/hermes-agent) at
commit `ee44529` (2026-09-13, MIT). File paths below are relative to that
repo; nothing from it is copied here.

## 1. Bottom line

Hermes is a single-user personal agent: one Python process, SQLite as the
system of record, subagents as in-process threads, and a very large product
surface (20+ chat platforms, seven sandbox backends, TUI, desktop app, editor
protocol). Arbor is a multi-tenant runtime for hundreds of concurrent agents
with Postgres as the coordinator.

Nothing in Hermes's coordination layer transfers. What does transfer is the
turn-loop and context-management detail, because that layer is orthogonal to
how agents are scheduled, and Hermes has clearly paid for each rule with a
production incident (many of its comments cite the issue number). Several of
its invariants independently converge on choices already in `model.md`, which
is useful validation.

Two Hermes-wide invariants frame everything below:

- **Per-conversation prompt caching is sacred.** The system prompt is
  byte-stable for the life of a conversation; the only sanctioned mutation of
  sent history is compaction. Anything that must arrive mid-conversation rides
  a user message or a tool result, never the system prompt.
- **The core is a narrow waist.** Every model tool is sent on every call, so
  a new core tool is the last resort; capability arrives as a skill, a gated
  tool, or a plugin.

## 2. Where the designs meet

| Dimension | Hermes | Arbor (`model.md`) | Verdict |
|---|---|---|---|
| Unit of durability | Persist-before-execute: the assistant tool-call row is flushed before any tool runs, each tool result is flushed as it lands, and a failed flush ends the turn (`agent/turn_tool_round.py`, `agent/tool_executor.py`) | Step commit after the model call and its tool calls (§7.2) | Hermes is finer-grained. See §3.1. |
| Concurrency fence | Cross-process SQLite lease; the holder string is threaded into every mid-turn write so a stale holder's append fails in the same transaction; keyed by the compression-lineage root, not the session id (`agent/turn_facade_lease.py`, `hermes_state_compression.py`) | Epoch bumped on claim, checked at `commit_step` | Equivalent. Arbor's is simpler. |
| Stall handling | Liveness watchdog separate from lease renewal. Lease loss cancels unconditionally; a stall cancels only if no progress landed since the sample. On abort it stops renewing so the lease expires and another process reclaims (`agent/turn_liveness.py`) | "Model hangs: step deadline" (§8) | Gap in Arbor. See §3.2. |
| Busy inbox | One pending slot plus an overflow FIFO per session; 0.35 s same-sender text debounce; media bursts merged, text never merged; `interrupt` demoted to `queue` while subagents are live or compaction is in flight (`gateway/run_busy.py`, `gateway/platforms/base.py`) | Durable mailbox, per-agent wake policy, merge at the next step boundary (§7.2) | Arbor's is stronger. Hermes's escalation ladder is worth a wake-policy knob. See §3.9. |
| Subagents | In-process threads with a fresh conversation; structured result dict; summary capped at half the parent's remaining headroom, spilled to a file above that; depth derived by the runtime, the model's `role` argument is ignored; async completions surface as a new turn, never mid-turn (`tools/delegate_tool*.py`, `tools/async_delegation.py`) | Child rows, `child_report` messages, mid-turn merge allowed (§7.3) | See §3.4. |
| Prompt layout | Three cache tiers, `stable` then `context` then `volatile`; memory is a frozen snapshot refreshed only at compaction (`agent/system_prompt.py`) | Context window order in §9 | Same shape. Validation. |
| Compaction | User turns never summarized; a regex-harvested anchor index appended to every summary; length-truncated summaries discarded; hysteresis before a cache-breaking rewrite; compaction framed as deferred retrieval through `session_search` (`agent/context_compressor.py`) | Summary plus working memory and `recall(key)` (§9) | See §3.3 and §3.5. |
| Timers | Cron jobs in JSON, `next_run` advanced before dispatch, a `pending_slot` stamp covering the advance/claim window, retries only when the failed run made zero model calls (`cron/`) | Timers are messages with `deliver_at` (§7.4) | Arbor's is simpler and stronger. The zero-spend retry rule transfers. See §3.1. |
| Tools | One dispatch seam with pre/post hooks and middleware; guardrails as a pure function over call history; three-layer spillover; progressive tool disclosure via `tool_search` (`model_tools.py`, `agent/tool_guardrails.py`) | Toolset decorator through TLDR (§7.2) | See §3.6 and §3.8. |
| Telemetry | Content-free monitoring plane, per-event attribute allowlist, resource values rejected if redaction changes them, fail-closed redactor (`agent/monitoring/`) | Facets on every span, placeholders never payloads (§10) | Aligned. See §3.7. |

## 3. Ideas worth taking

Ordered by expected payoff for Arbor.

### 3.1 Journal requested tool calls before executing them

Arbor's failure table says duplicate tool effects are "confined to one step"
because a crashed step reruns whole, including a fresh model call that returns
new tool-call ids. The idempotency key `{agent}:{epoch}:{step}:{tool_call_id}`
is therefore not stable across a retry.

Hermes flushes the assistant row carrying the tool calls before any tool runs,
and treats a failed flush as fatal for the turn ("resume must see the executed
block if a destructive tool restarts Hermes"). If Arbor's step journal gains a
row at that point (entries so far plus the requested tool calls), reclaim can
re-execute the same tool calls with the same ids instead of re-asking the
model. Two refinements fall out:

- Classify tools by effect (Hermes: `agent/tool_result_classification.py`,
  `NO_EFFECT_TOOL_NAMES`). If every requested tool in the interrupted step is
  effect-free, retry blindly; otherwise apply the definition's policy.
- Hermes's cron retries only when the failed run made zero model calls, on the
  argument that "nothing executed, nothing spent, so re-running cannot double a
  side effect." The same rule replaces the coarse per-definition retry-or-park
  knob with an evidence-based one.

Lands in: `TurnStep`, `CommitStep`, the `lifetime.onCrash` policy.

### 3.2 Gate heartbeats on progress, not on goroutine liveness

Principle 4 in the design notes says "the heartbeat is liveness," but a wedged
think phase heartbeats happily forever and holds its lease. Hermes separates
the lease refresher from a watchdog that samples an activity timestamp stamped
by every model call, tool call, and streamed delta. On a stall the watchdog
cancels the turn and then stops renewal, so the lease expires by TTL and any
node reclaims. Two details worth keeping:

- The abort is bound to the sampled `(generation, activity_ts)` and declines
  if progress landed in between, so a slow tool is never killed by a stale
  observation.
- Lease loss and stall have different epistemics. Lease loss is a fact and
  cancels unconditionally; a stall is an inference and must survive
  revalidation.

Lands in: node lease manager, `RenewLeases`, the agent goroutine's
`context.Context`.

### 3.3 Verbatim user turns and a mechanical anchor index in every summary

Hermes never summarizes what the human typed, only what the agent did: "compact
the derived material, keep the source of truth." Its rationale is that
instructions cannot be reconstructed from the work that followed, and a
paraphrase of "use the existing retry helper" is how an agent confidently does
the forbidden thing six turns later.

Every compaction summary also gets an LLM-free regex harvest of exact
identifiers (issue numbers, commit SHAs, branches, paths, error strings,
handles, URLs) with per-category caps, ranked by frequency, and a footer naming
the exact `session_search` call that re-reads the archived region. Compaction
is framed as deferred retrieval, not loss.

This maps directly onto Arbor's working memory. Compaction can emit `fact:` and
`ref:` entries mechanically, and the anchor list is the recall index. Three
small rules travel with it:

- Discard any summary that stopped on `finish_reason=length`; a truncated
  checkpoint would be fed into every later summary.
- Require a minimum reclaim before any rewrite of sent history, then arm a
  re-trigger mark so cache-breaking rewrites stay episodic.
- When a placeholder replaces something the model believes is still loaded,
  say so in the placeholder text and include the literal recall call (Hermes's
  `[SKILL_PRUNED: ... reload with skill_view(name='X')]`).

Lands in: the `context` module, `onMaintain`, the placeholder format in §9.

### 3.4 Budget child reports against the parent's remaining context

Hermes caps each subagent summary at half the parent's remaining headroom split
across the batch, floor 2000 chars, ceiling 24000, and spills the full text to a
file the parent can read. The stated target is the "N children collectively
blow the parent's window, compression and 429 death spiral."

Arbor already has artifacts; add the headroom-relative inline preview so a
fan-out cannot push the parent into compaction. Two more items from the same
code are worth copying into the spawn contract:

- An optional `output_schema` on spawn. The child sees it up front; on
  validation failure the parent sends exactly one bounded correction turn
  carrying the errors, without re-pasting the schema.
- An `exit_reason` on the report that distinguishes `completed`,
  `max_iterations`, and a provider error, and never reports a provider
  rejection as budget exhaustion.

Lands in: `subagents` module, `child_report` payload, §7.3.

### 3.5 Usage-anchored token accounting

Hermes anchors the context estimate to the provider's last real
`prompt_tokens`, adds a bytes/4 estimate of only the messages appended since,
and keys the anchor by a content fingerprint over the provider-visible fields
so any rewrite of history fails closed to full estimation. Object identity is
rejected as the key because the transcript is re-read from the database every
turn.

Arbor commits per step, so the anchor is simply `(epoch, step)` and the
fingerprint is unnecessary. A related rule: right after a compaction, a rough
over-threshold estimate should wait one request for real usage rather than
re-compact a prompt that already fits.

Lands in: the `context` module's window assembly.

### 3.6 Tool guardrails as a pure decorator

`agent/tool_guardrails.py` is a side-effect-free function over recent call
history returning `allow`, `warn`, `block`, or `halt`. It catches:

- consecutive identical failures (same tool, same argument hash);
- identical results from idempotent tools (no progress);
- repeating cycles of period 2 to 4 over a 64-entry history, which a plain
  streak counter misses because an A, B, A, B replay resets it;
- per-turn hard caps on expensive tools, checked before the call.

Signatures are `(tool, sha256(canonical args))`, so metadata never carries
argument values. From the second byte-identical result the context copy is
replaced by a stub pointing at the first tool-call id; the tool still runs, so
polling semantics survive. Hard stops default off on attended surfaces and on
for unattended ones.

Lands in: the toolset decorator in §7.2, with attended/unattended chosen per
audience.

### 3.7 Fail-closed redaction and a redaction-idempotence test for facets

Arbor stamps `session.label.<k>` on every span, log, and metric, and labels are
caller-supplied. Hermes accepts a telemetry attribute only if redacting it
leaves it unchanged, and a broken redactor emits `REDACTION_UNAVAILABLE` rather
than the raw string. Its trace uploader refuses the upload outright if
redacting tool arguments yields invalid JSON.

Apply the idempotence check at label-set time in `CreateSession` and make the
facet redactor fail closed.

Lands in: `CreateSession` validation, `internal/telemetry`.

### 3.8 Programmatic tool calling

Hermes's `execute_code` lets the model write a script that calls tools over a
local RPC channel; only the script's stdout enters context. Multi-step
pipelines collapse into one turn at near-zero context cost. Host-side guards:
an allowlist of callable tools intersected with the session's enabled tools,
a per-execution call budget where only dispatched calls count, stdout capped
with the middle spilled to disk, and terminal parameters that could start
persistent processes stripped silently.

Arbor already runs tool handlers inside Sobek. A `script` module where the
model writes a JavaScript snippet against a stub of the `ctx` tools, executed
in the same sandbox, with only the return value journaled, is the natural
equivalent.

Lands in: a new module; the toolset decorator provides the budget and
allowlist.

### 3.9 Interrupt escalation as a wake-policy knob

Hermes has three levels with different blast radii: `steer` (queue text, no
cancel, delivered as a standalone user row after the next tool result),
`redirect` (cancel only the in-flight model request, keep completed work,
rebuild the same iteration with the correction), and `interrupt` (cancel the
turn, its tool workers, and its subagents). During tool execution a redirect
degrades to a steer ("never kill a tool to deliver guidance"). Restarts from
redirects are bounded per turn so a runaway cannot refund budget forever.

Arbor's mid-turn merge is `steer`. A `redirect` option (`mergeMidTurn:
'next-step' | 'cancel-model-call' | 'queue'`) is cheap to add because the
think phase is write-free. Hermes's demotion rule, interrupt becomes queue
while children are live, is a policy line in the same place.

Lands in: wake policy (open item in §14).

### 3.10 Smaller items

- **Hard character budgets on curated memory** (2200 chars for agent notes,
  1375 for the user profile) with an instruction to consolidate rather than
  skip the save, and a rule that entries are declarative facts, never
  imperatives, because imperatives get re-read as directives later.
- **Do-not-capture rules for extracted memory**: never persist
  environment-dependent failures, negative claims about tools ("these harden
  into refusals the agent cites against itself for months after the problem
  was fixed"), transient errors that resolved, or an unresolved failure
  sequence dressed up as a validated workflow. Worth a line wherever
  `remember` and `onTerminate` extraction are specified.
- **Cross-check the model's claimed writes against the actual diff.** Hermes's
  skill curator reconciles the model's structured summary of what it changed
  against the before/after filesystem rather than trusting it.
- **Cache-parity forks for background work.** Hermes runs its post-turn memory
  review on the main model, replaying the live context so it hits the warm
  prefix cache, and only uses a cheaper model when the review would be
  cold-cache anyway. Price this before committing `onMaintain` to a cheap
  model by default.
- **Frozen yolo flag.** Hermes reads its approval-bypass env var once at
  import so nothing running in-process can escalate by mutating the
  environment. The Sobek sandbox already gives Arbor this property; keep it.
- **Two delivery postures per side-effect class.** Cron delivery marks a claim
  whose worker died as `unknown` and never retries ("losing a delivery is
  safer than duplicating it"); chat replies are redelivered with a visible
  recovered marker. Arbor's outbox pump dedupes by stream id so it needs
  neither, but the principle applies to tool effects.

## 4. What not to take

- The single-process, in-process-thread model, SQLite as coordinator, and the
  filesystem sentinel for fleet pause. Postgres rows, epochs, and
  `terminate_subtree` already cover these.
- Queue-by-default busy handling. Arbor's durable mailbox with merge at the
  step boundary is strictly better; Hermes only reaches for a single pending
  slot because a session is one thread.
- Cron as a subsystem. Timers as messages with `deliver_at` is the simpler
  model, and `claim_due_agents` is the durable fallback Hermes rebuilds by
  hand with `pending_slot` stamps and heartbeat files.
- The reflection-based phase dispatcher that binds loop phases by parameter
  name. It is a Python answer to a Python god-file problem.
- Mixture of Agents, the skill curator, and the general "expand aggressively at
  the edges" posture. Arbor's surface is the agent definition, not the
  product.
- Prompt caching as an absolute. Arbor's window order in §9 is already
  cache-optimal; the remaining question is per-provider cache breakpoints,
  which belongs in the model adapter, not the domain.

## 5. Suggested follow-ups

1. Decide §3.1 (journal tool calls before execution) before `CommitStep` is
   finalized in Postgres; it changes the `TurnStep` row shape.
2. Add the activity timestamp and stall watchdog (§3.2) to the node runtime
   alongside the lease manager; it is a small change now and a migration
   later.
3. Fold §3.3 and §3.5 into the `context` module design when it is written.
4. Everything else is additive and can wait for the module it belongs to.

## 6. Verdicts (2026-09-14)

Reviewed against Arbor as built (stores, runtime, edge, CLI, wiretap
subscriptions). Each item says what changes in Arbor and where it is
tracked; the decisions log in `model.md` §13 records the accepted ones.

| Item | Verdict | Fit and what changes |
|---|---|---|
| 3.1 Journal tool calls before executing | **Accept, generalized** | The unit of commit becomes the event: model response (with requested tool calls), tool result batch, staged effect, final. Implemented as a `Checkpoint` callback the runtime hands the behavior through `TurnContext`; the ADK model decorator calls it when the model returns tool calls. No `Behavior` or schema change. Resume replays by tool annotation (TLDR propagates MCP annotations): read-only re-execute, mutative "outcome unknown", destructive park. Supersedes `onCrash: retry\|park` as the primary policy. Must land before the ADK adapter. |
| 3.2 Stall watchdog | **Accept** | Real gap: the lease manager renews unconditionally and there is no step deadline. Three knobs at three levels: per-call timeout and bounded retries in the model adapter (ADK is stateless per turn, so this cannot live there); an activity-gated stall timeout on the turn where deltas, tool start/finish, and model responses count as progress; an absolute `maxTurnDuration` so leases are never bumped forever. Abort bound to the sampled generation; lease loss cancels unconditionally, a stall must survive revalidation. |
| 3.3 Verbatim user turns, anchor index | **Accept as context-module rules** | User messages are kept verbatim or replaced by a placeholder plus a `msg:` working-memory entry; never paraphrased. Summaries cover the agent side and carry a mechanical `ref:` harvest. Discard length-truncated summaries; minimum reclaim before rewriting sent history; placeholders name the literal `recall` call. Recorded in `model.md` §9; built with the context module. |
| 3.4 Child report budgeting | **Adapt** | Headroom-relative inline preview with the full report as an artifact ref is the existing placeholder scheme applied to `child_report`. `exit_reason` (`completed`, `max_steps`, `provider_error`) is added to the report contract now. `output_schema` with one bounded correction turn waits for the TypeScript template layer. Hermes's "never mid-turn" is its single-thread constraint; Arbor merges at step boundaries, never inside a model call, which is the same guarantee. |
| 3.5 Usage-anchored token accounting | **Accept, simplified** | Anchor is `(epoch, step)`; the journal is rebuilt every activation so no fingerprint is needed. Wait one real request after a compaction before compacting again. Part of the pluggable `ContextStrategy`. |
| 3.6 Tool guardrails as a pure decorator | **Accept** | Lands in the toolset decorator: allow/warn/block/halt over the turn's call history, `(tool, sha256(args))` signatures, identical-result stubs, cycle detection, per-turn caps. Attended/unattended is per-definition config, not per audience. |
| 3.7 Fail-closed label redaction | **Accept, replaced by a stricter mechanism** | Labels are declared in the app manifest with type, enum/pattern, max length, and `mutable`. `CreateSession` rejects unknown keys and bad values, so redaction is unnecessary. A `labels` module adds `set_label` for mutable keys as a staged effect. `FindSessions` and `arbor session list --label` search by them. |
| 3.8 Programmatic tool calling | **Out of scope for Arbor** | Belongs to TLDR, which already sandboxes code with per-tool authz and proxies MCP calls. Arbor exposes it as an ordinary tool. |
| 3.9 Interrupt escalation | **Accept as a wake-policy setting; defer with the wake-policy design** | `onNewMessage: steer \| redirect \| interrupt`. Steer is today's mid-turn merge; redirect cancels only the in-flight model call and keeps committed steps; interrupt is an evict. Redirect degrades to steer during tool execution; redirects capped per turn; interrupt degrades to queue while children are live. Explained plainly in `model.md` §14. |
| 3.10 Memory rules, cache-parity forks | **Accept** | Declarative-facts-only, do-not-capture rules, and character budgets go into the context module and `remember` contract. Cache-parity forks decide that compaction is a framework component with access to the live prefix, running right after the turn on the same node. |
| 3.10 Frozen flag, two delivery postures, skill-curator diff check | **Skip** | The sandbox already freezes capabilities; explicit stream ids already make the pump idempotent; there is no skill curator. |
| §4 What not to take | **Agree** | Same reasoning as the alternatives section of the original design notes. |
| §5 Sequencing note on 3.1 | **Disagree, harmlessly** | `CommitStep` is already final in Postgres and it does not matter: a checkpoint row is an ordinary non-final step with different entries. No schema change. |

Task tracking: `docs/tasks.md`.
