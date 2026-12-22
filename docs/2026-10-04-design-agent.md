# The agent as an implementation: step 3 of the refactor

**Design · built · written by the owner with Claude sessions.**

> **Draft, 2026-10-04.** Step 3 of reshaping the code to `docs/core-model.md`.
> The kernel (`docs/2026-10-04-design-kernel.md`) and resource modules
> (`docs/2026-10-04-design-resource.md`) are built. This step makes the agent what the model
> says it is: an actor whose `receive` is the LLM loop, with nothing of the loop
> left in the kernel. Sections marked **Decide** need the owner's call.

## 1. Where we are

An actor runs through one `receive`. An agent does not yet: the Go host still
runs it in phases (boot, turn, terminate), and several loop ideas still sit in
the kernel as transitional pieces.

| Still in the kernel | What it is | Where it goes |
|---|---|---|
| `Step.Phase` | The script host's phase | The agent's own state |
| `Step.TaskStatus`, and `Summary`, `TaskStatus`, `Phase` on the actor row | What an agent says it is doing | An emitted `status` entry, and the agent's state |
| `Activation.Resume` | The unfinished turn's steps | Read from the ledger reader |
| `Binding.Received` | A listener hearing what another actor received | The agent emits what it heard |
| `domain.Presented` | Delivered entries dressed as `child_report`, `wiretap`, `client_event` | The loop reads entries as they are |
| The wake policy reading `join` and `held` from an agent's state | "Do not wake until every child has reported / every call is answered" | **Decide 1** |
| `FoldSkills`, `skill_*` and `tools_changed` events, `LedgerEvents`, `LatestLedgerEvent` | Loaded skills and tools rebuilt from events | The agent's state |
| Twelve loop event kinds written as kernel facts | `context_compacted`, `max_steps`, `redirect`, `interrupt`, `model_failure`, … | The loop's own emitted entries, or nothing |

## 2. Parts

| Part | What |
|---|---|
| 3a | **One `receive` for an agent.** The SDK's `agent()` supplies a `receive` that handles the lifecycle messages (boot, terminate) and runs the hooks around the loop. The Go host runs agents exactly as it runs actors. `Step.Phase` and `Activation.Resume` go. |
| 3b | **The loop's state is the agent's state.** Loaded skills, the tool catalog, pins, held calls and children live in the agent's state and commit with each step. The skill and tool events, their fold and the two store reads behind it go. Status becomes an emitted `status` entry; `Step.TaskStatus` and the three columns go. |
| 3c | **The loop as a pipeline.** The `run` object (54 fields, 187 methods) becomes a short sequence of stages with one builder for the step. Stages: build the window (journal from the reader, the compactor's summary, each module's context), before the model call, the recorded model call, after the reply, and per tool call: before, the recorded call, after. Guardrails, the cycle and leaked-call guards and the meter check become stage functions registered in order. |
| 3d | **Held calls and children as loop conveniences.** A held call is a request emitted and an answer received; a child is a spawn and a report through its binding. The loop keeps what it is waiting for in its state. `Presented` and `Binding.Received` go: an agent that others listen to emits what it heard (`heard` entries, for no participant), so a listener binds to its outbox like any other. |

3a and 3b are mechanical. 3c is the large one and is behavior-preserving by
intent: the oracle tests (a rebuilt request equals the recorded one) and the 274
loop tests through the real engine are its proof. 3d removes the last kernel
knowledge of the loop.

### The order of the stages (3c)

Order is behavior, so it is written in one place: the table in
`loop/pipeline.go` (`pipeline`, set in `init`), and this copy of it. Each
stage is a function its feature's file defines.

| Group | Stages, in order | Shape |
|---|---|---|
| prepare (once) | model policy; unfinished turn; tool table; history: the journal; history: compaction or window; intercepts; replay record | `func(ctx, *run, *ModelPolicy) error` |
| intake (the batch) | held calls answered; resume rule; stale wakes dropped; nothing new; child events held; join passes; batch consumed; join pass ends the turn; halted on replay; resumed reply; waiting or ended by a call; settled for a hook | `func(ctx, *run, *intake) decision` |
| per model call: window | conversation; loaded skills; modules and tool sources; working memory; speaker tags; children; supervisor mode; deferred tools; budget: conserve; budget: exhausted; cycle note; closing directive; leaked-call note; typed reply note; tool catalog | `func(ctx, *run, *window)` |
| per model call: before | drain at the boundary; max steps; budget exhausted; meter allows; fold within the turn | `func(ctx, *run, call) decision` |
| the recorded model call | `generate` (a redirect makes the call again inside it) | |
| per model call: after the reply | interrupted; closing call; replay branched, strict; failed; paused; leaked-call note spent; typed reply note spent; empty completion; final reply; tool calls; tools interrupted; halted; a call ended the turn; cycle observed | `func(ctx, *run, *reply) decision` |
| per tool call: before | still held; decided without running; unknown tool; load after a run; repeated failure; policy; intercepts; identical-result stub; approval; client tool | `func(ctx, *run, *callPlan) verdict` |
| the recorded tool call | `runTool`, the response's calls in parallel (`dispatch`), journaled in call order | |
| per tool call: after | failure counted; cycle record | `func(*run, *callPlan)` |
| end of turn: state | join and children; loaded tools; loaded skills; status; module keys; held calls; call ids | `func(*run) bool` |
| end of turn: result | wrap-up lever | `func(ctx, *run, *LoopResult)` |

A turn-level stage decides `goOn`, `endTurn` (with the result or the
failure) or `nextCall` (make the next model call now); a per-call stage
decides `goOn`, `answerCall` (a result without running) or `holdCall` (held;
an approval holds it and every call after it). What every step commits
accumulates on one builder (`loop/builder.go`, `stepBuilder`), whose `commit`
is the only caller of `Activation.Checkpoint`. The hooks around the loop
(report, beforeTurn, afterTurn) stay in the SDK's agent receive.

## 3. Decided (owner, 2026-10-05)

1. **Waiting for several things: the behavior decides.** `join` records what it
   waits for in the agent's state. Each child's report arrives as a message.
   `receive` checks the condition against what has arrived; when it is not met it
   passes: a small step that consumes the arrivals and makes no model call. The
   same holds for held calls. The kernel's wake policy stops reading an agent's
   state. A generic wait in the kernel stays a possible optimization; it would be
   hard to make uniform across stores.
2. **Status is a projection.** `receive` returns what the actor shows of itself;
   the kernel stores it with the step and serves it with a receiving flag taken
   from the claim (`docs/core-model.md`, "What a step commits"). An agent's
   projection is its status and summary. The state stays private.
3. **The loop's event kinds become recorded entries.** One kernel-ignored kind of
   entry with a type the behavior chooses. `context_compacted`, `skill_loaded`,
   `skill_unloaded`, `tools_changed`, `redirect`, `interrupt`, `model_failure`,
   `fork_replayed`, and the guardrail and budget notices are recorded in the
   agent's own ledger under a loop type. The kernel defines none of them. What
   something outside must react to is emitted as well.

## 4. Status

**Status, 3a and 3b (built 2026-10-04).** *One receive.* The Go host runs an
agent exactly as an actor (`script/actor.go`, one `actorTurn` for both; the
phased `turn` in `script/turn.go` is gone): the lifecycle is the kernel's
(the first turn commits running; a terminate on a running or parked actor
commits closing, then the next step runs the receive over the whole batch
and commits closed), and the definition's `receive(messages)` runs once per
step. The SDK's `agent()` activation supplies that receive
(`sdk/src/runtime.ts`): a batch holding a terminate runs the terminate
hooks; a batch holding a boot runs the boot hooks, and a boot carrying a
task is also the first turn; anything else (and an empty batch, which only a
resumed turn has) runs report, beforeTurn, the loop and afterTurn. What the
phase told the host is now a property of the batch or a reply field: the
loop host op answers `ran`, and the receive asks the host to journal what no
loop saw with a `journalFirst` effect (indexes into the batch), so the
transcript reads as before. The manifest-only `plainProgram` speaks the same
protocol. `Step.Phase` and `Agent.Phase` are gone from domain and the three
stores (Postgres `commit_step` lost `p_phase`, the column is dropped with
`CASCADE` and `v_session_forest` is made again without it); the bundle's
`ctx.transition(phase)` writes the phase into the agent's own state, and the
`agent.phase` facet is kept, stamped by the loop from that state (the
runtime no longer stamps it). `Activation.Resume` is gone: a behavior reads
its unfinished turn with `domain.UnfinishedTurn(ctx, ledger, id, epoch)` (the
previous epoch's committed steps when the last is not final, the same rule
as the claim's), the loop once at the start of `Run` (from the bound reader,
or one over its journal store), the script host in `newActorTurn`, which
re-reads the consumed messages and hands them to the receive marked
`resumed`: an actor replays its recorded calls over the same batch, an
agent's receive reads the lifecycle off them while the loop, continuing from
its journal, is not handed them again. `Claim.Resume` stays: it is the
runtime's own (crash accounting, the turn_crashed marker).

*The loop's state is the agent's state.* One typed home, `domain.AgentState`
under the state key `arbor`: `phase`, `summary`, `status`, `skills`,
`tools`, `held`, `join`, `children`. It lives in `domain` because the wake
policy reads `held` and `join` (Decide 1, unchanged) and the read models read
the rest; nothing in the kernel's stores reads it. The accessors
(`HeldOf`/`WithHeld`, `JoinOf`, `ChildrenOf`, `SkillsOf`, `ToolsOf` and their
writers) keep their names over the one key; `withStateField` survives only
to set that key. No old loose key is read: the legacy `approval` record and
its migration test went, and the fixtures were moved to the new shape.
Skill and tool loads (`skill_load`, `skill_unload`, `tool_load`,
`tool_unload`) and `set_status` mark their call as changing the agent's
state, so the call's result commits the state with it (`stepStateBase`
overlays the loaded skills, the tool set and the status); the journal replay
of `skill_load`/`tool_load` results on resume is gone. `skill_loaded`,
`skill_unloaded` and `tools_changed` are still emitted for the record
(Decide 3 is open), but nothing rebuilds state from them: `domain.FoldSkills`
is gone, and so is `CoordinationStore.LatestLedgerEvent` (method, three
stores, its contract scenario). `LedgerEvents` stays: `usecase` reads parks
with it, and `domain.SessionEvents` (the loop's fork marks and spawn facts)
pages through it.

*Status.* `set_status` keeps the status in the agent's state and emits a
`status` entry (`domain.StatusSend`, to no participant) with the call's result;
the script host does the same with `reported` when an agent child's step
carries its report. `Step.TaskStatus`, `StepCommit`'s status send, and the
row's `summary`, `task_status_*` columns are gone from domain, the stores,
the procedures and the contract suite; the runtime sets no status (parked,
unparked and the store's closed went). A read takes status, summary and
phase through `domain.StatusOf`, `SummaryOf` and `PhaseOf`: the kept status,
with the lifecycle's `parked` (at the last turn) and `closed` (at the close)
over it. The session read and the agents list (`httpapi`), the parent's
children block and checkups, and the ranger's inspect read them so; the wire
shape is unchanged, so the console and the CLI did not change. A child's
summary is written into its initial state at spawn (an agent child's; an
actor child's state is the bundle's alone, so it carries none). `status` was
not added to what a parent's spawn binding hears: the parent reads its
children's rows, and every `set_status` would otherwise wake it.

Deviations: an agent's hooks and loop still receive today's presentation of
deliveries (`domain.Presented`); only an actor's receive gets the entries as
they are, until 3d. A boot and other messages in one batch run one loop turn
(before: two). The closing step journals nothing; the batch is journaled with
the terminate hooks in the closed step. Without a ledger reader (a host that
binds none over a store that cannot read one) the loop resumes nothing.

**Also in this part (live defects D1, D8 of docs/2026-10-04-report-live-rpg-kernel.md).**
D1: a model's text beside tool calls is delivered as a `reply` outbox entry
marked `interim: true`, screened by the leaked-call guard and committed with
the model response (so before its calls run, and never again on a resume);
only an agent whose reply reaches the outbox (a root or an exposed child)
delivers one, since a child's reply is its report. Setting
`loop.interim_text: reply | drop` (default `reply`), pinned on the session
(`SessionParams.Loop`). D8: the loop consumes a timeout wake of a
call no longer held without a model call or a reply (pinned by a test). Since
2026-11-10 the wake is withdrawn at answer time (`Step.Withdraw`, the fifth
thing a step commits, `docs/core-model.md`), so it no longer comes due.

**Status, 3d except the pipeline (built 2026-10-04).** *The projection
(decision 2).* `domain.Step.Projection` is stored on the actor row with the
step (`Agent.Projection`, all three stores; contract scenarios in
`domain/coordtest/projection.go`: round trip, none keeps the previous, a stale
commit keeps the old, a spawn's child carries its own, fork carries it; the
memory store's failed commit keeps it). An actor's `receive` returns its
projection (`sdk/src/actorRuntime.ts`; returning nothing keeps it). An agent's
is `domain.AgentProjection {status, summary, phase, held}`, built from its
state by `domain.ProjectAgent` wherever the state commits: the loop's
checkpoints, the SDK host's output, a spawn's child row. Reads take it through
`domain.Shown` (the lifecycle's parked and closed over its status) and
`domain.Receiving` (the lease): the session read and the agents list
(`httpapi`, adding `projection` and `receiving`), the calls list, a parent's
children block and checkups, the ranger's inspect; the participant read
filter strips a held call's arguments from the projection as from the state.
`StatusOf`, `SummaryOf` and `PhaseOf` are gone; the agent's own phase facet
reads its state.

*Waiting is the behavior's (decision 1).* The wake policy reads no state. The
loop passes (`LoopResult.Passed`, no model call, the step ends the turn) a
batch that does not complete what it waits for. A join: a batch of nothing but
child reports leaving a joined child unreported is consumed and journaled and
prunes the join (`run.joinPasses`); anything else, the deadline, or the last
report runs the turn, which reads every report (from the journal and the
batch). Held calls: what a turn needs is every call of the record answered or
timed out, by this batch or an answer an earlier pass recorded
(`HoldState.Answers`, `HoldState.Completes`); until then the turn passes,
recording the answers and keeping the batch's other messages as items, and
the completing turn applies every answer as one claim with all of them did
before. The SDK's agent skips `afterTurn` and the reply on a pass
(`report` and `beforeTurn` have run). Tests: `loop/join_pass_test.go`
(three reports one at a time: two passes, then one model call reading all
three; together: no pass; a user message or the deadline: no pass),
`TestAnAnswerToOneOfTwoPassesUntilTheOtherArrives` and
`TestAMessageWhileCallsAreHeldPasses` (loop), `TestAPlainActorWaitsOnTwoChildren`
and `TestAPassSkipsAfterTurn` (script). Runtime tests restated without state:
`TestDefaultPolicyReadsNoJoin`, `TestPollClaimsAJoinedAgentForEachReport`,
`TestMidTurnMergeTakesAReportUnderAJoin`, `TestDefaultPolicyReadsNoHeldCalls`,
`TestIdleIsCutAtTheHeldCallsTimeoutWake`,
`TestAnAnswerToAHeldCallWakesABatchingAgentAtOnce`,
`TestActivityHeldWhenThePolicyDeclines` (now a wake batch);
`TestJoinDeadlineWakeClaimsHeldAgent` and `TestUserMessageWakesHeldAgent` went
(nothing is held for a join), `TestClosingClearsAPendingApproval` moved to the
script host (`script/actor.go` clears held calls on the closed step).

*The loop's notes (decision 3).* `domain.LoopEntries` turns what the loop (or
the SDK's agent host) stages into notes of type `loop.<kind>` and, for a kind
something outside must hear, also the entry of that kind for no participant.
Recorded only: `context_compacted`, `skill_loaded`, `skill_unloaded`,
`tools_changed`, `redirect`, `interrupt`, `fork_replayed`, `max_steps`,
`approval_requested|granted|denied|timed_out`,
`call_requested|answered|timed_out`. Recorded and emitted: `model_failure`,
`budget_denied`, `budget_lever`, `guardrail_block|warn|cycle|leaked_call`,
`ranger.diagnosis`, `ranger.action`, `memory_extracted`. The loop reads its
`fork_replayed` notes back through its own ledger reader; the ranger's inspect
lists a step's notes; the operator's ledger read carries them on each step
(`steps[].notes`); the console lays them out as rows of the activation
(`noteEntries`; the pane's labels are `loop.*`, the chat's answer lines and the
inspector's replays read them). A note never reaches the model
(`TestANoteDoesNotChangeTheRequest`).

*The last kernel knowledge (part 4).* `domain.Presented` went: the loop
presents a delivery itself (`loop/present.go`), and the SDK's agent() presents
it to its hooks the same way (`sdk/src/present.ts`) and journals what no loop
saw as it read it. `Binding.Received` went: `agent().heard(kinds)` declares
the inbound kinds an agent emits as `heard` entries `{type, from, sender,
body}` for no participant, and a listener's `.wiretap(src, { inbound })` maps
onto it (`domain.Manifest.HeardKinds`; its binding also takes `heard`). What an
existing bundle notices: an actor reading a `.wiretap()`'s inbound now gets
`type: 'heard'` with the message in `body` (the RPG chronicler changed); an
agent's hooks see what they saw; `beforeTurn` and `report` run on a pass and
`afterTurn` does not; a report under a join, or an answer to one held call of
several, now wakes the agent (a pass) instead of waiting in the inbox.
(Defect pass D3, 2026-11-04: an `actor()` emits heard entries too, as the SDK's
agent does; the other two deviations stand, written in `docs/scripting.md`
"Actors" as the rule.)
Deviations: with descendants, a wiretap's inbound kinds are emitted as heard
by every non-root definition (the manifest does not say which a source
spawns); a listener hears every kind its source emits as heard, not only its
own inbound kinds; heard entries are emitted by the SDK's agent only (a
manifest-only program and an `actor()` emit none); the loop passes inside the
SDK's receive, so the hooks before the loop run on a pass. (Defect pass D3,
2026-11-04: no longer. The SDK's agent asks its host first (`loop.passes`,
`domain.TurnPasses`), and a pass runs `report` alone: a `beforeTurn` that
answered had kept a held call's answer from the loop. Defect pass P2, 2026-11-07: on
the completing turn too: the host also says the batch settles the held calls
(`domain.TurnSettles`), and a `beforeTurn` that answers has the loop settle them first,
`LoopRequest.Settle`, with no model call.)

**Status, 3c (built 2026-10-04).** *The loop as a pipeline.* Behavior is
unchanged: no assertion of the suite changed (the 279 loop tests, the oracle
tests, the script and runtime suites, the e2e on both stores, the RPG
app's Go binary, since retired); the only test edit is the `ChildrenTail` construction helper in
`loop/export_test.go`. A turn is the table in `loop/pipeline.go` (copied in
§2, "The order of the stages"): prepare, intake, then per model call the
window sources, the before-model stages, the recorded call (`generate`) and
the after-reply stages, which run each response's calls through the
before-call stages (`judge`), the recorded calls (`dispatch`, `settle`) and
the after-call stages (`journalCalls`); the end-of-turn state stages and the
wrap-up lever close it. `Engine.Run` is the table read in order (33 lines,
from 228); `execute` is five short functions (from 206). Stage shapes are
plain function types with an explicit decision (`goOn`, `answerCall`,
`holdCall`, `endTurn`, `nextCall`); each feature's stage functions live in
its own file. *One builder.* `stepBuilder` (`loop/builder.go`) holds what the
turn's steps commit: the staged effects, the result being accumulated
(recorded entries, final entries and meter, sends, notes, audit, model
accounting), the agent's state, what module tools changed of it, the status,
the children closed, `ending`, and the meter view. `stage` and `callEffects`
are one type, `effects` (a call's bucket and the run's); a checkpoint is a
`record`, and `stepBuilder.commit` is the only caller of
`Activation.Checkpoint`; `finish` runs the end-of-turn state stages and
`stepBuilder.result` builds the final step. *The turn.* `run` went from 57
fields to 16 (the engine, the request, the agent, the logger, its bounds,
the tool table, the builder, the conversation, the model calls, and the
feature state other stages read: memory, held calls, children, the closing
call, the leaked-call guard, the new-message policy, the ranger's note
lock); feature state is a struct owned by its file (`holdTurn`,
`childTurn`, `closing`, `memoryState`, `rangerTurn`; the fork mode, the
external set, the previous tool set and the repeat-failure counts went onto
the tool table). Methods on the turn: 179 to 174 (nine went to the builder;
the 62 stages are functions); the longest function is now `loadHistory`
(118 lines), then `call` (113), `answerHeld` (111), `spawn` (98, from 153:
`newChild` builds the row). `loop.go` was split by concern (`history.go`,
`resume.go`, `request.go`, `generate.go`, `calls.go`, `budget.go`,
`journal.go`, `turn.go`). Kept inline, with the reason: the redirect makes
the model call again inside `generate` (as a stage it would re-run the
before-model checks for one call number); the resume rule's re-execution
(`resume`) judges in its own order (fork, approval, then each call in flight
by its tool's interrupted setting: park, ask, re-run, outcome unknown) with none of the before-call guards; `answerHeld`
runs as one intake stage and replays through `execute`; a tool call's
metering stays in `journalTool` between the journal and the commit (the
breach's `error` send precedes the commit's facts); holds are asked once per
response, sorted, after the journal (`journalCalls`); the interim reply and
`tools_changed` stay in `generate` (they commit with the model response's
checkpoint). Defects noticed, not fixed: `forkJournal` counts the skipped
resumed epoch against `MaxEpochs`, and reads the journal through
`Steps.LoadSteps` a second time beside the history walk (no context cache);
`stepStateBase` starts a checkpoint's state from the claimed state, so a
mid-turn state checkpoint carries the held record as claimed until the final
step. (Defect pass D3, 2026-11-04: a fork's activation reads its journal once,
the record and the history from one walk (`walkJournal`); the epoch bound is
the history's, the resumed epoch among the `MaxEpochs`, which is the rule and
not a defect. The claimed held record in a mid-turn checkpoint is kept: it is
what a crash in the answering turn resumes from; what it did wrong, adding the
messages that waited with the record to the window a second time when the
crashed turn had journaled them, is fixed in `answerHeld`.)
