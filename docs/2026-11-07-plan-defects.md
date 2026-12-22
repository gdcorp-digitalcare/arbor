# The second defect pass (2026-11-07)

**Plan · built · written by the owner with Claude sessions.**

Before the next line of work (Agent2Agent as an ingress kind), the backlog's rows that
lose or misplace data today are fixed with a test each, in one pass, as the first pass
was (`docs/2026-11-04-plan-defects.md`). The owner's rule, 2026-11-07: address problems
before moving on to another line of work. The rows come from `docs/tasks.md` as it
stood at `77f7304a`; each is quoted here with its decision, so the builder reads one
document. §6 holds the decisions the build takes and its commits, written by the main
session from the builder's report.

Not in this pass: features (`ctx.llm.object`, a streamed typed reply, search
embeddings, CORS, a role choice at open, the outbound targets, schedule time zones) and
kept costs (a timer cannot be withdrawn; a message in the inbox can only be ignored).
The Langfuse sink row is a retirement, not a defect, and the explicit sink receiving
copies under `--exchanges off` is the documented behaviour of `WithExchangeSink`
(`config.go`); it stays where it is.

## 1. The loop

**P1. A call id is unique in the window, not in the whole conversation.** `loop.stamp`
(`loop/generate.go`) seeds its ids from the history it holds, so a provider that numbers
calls from zero can repeat the id of a call compacted out of the window. Since
2026-11-05 the call id is the tool's idempotency key (`ctx.idempotencyKey`,
`ToolCall.ID`, `_meta.idempotency_key`), so a repeat silently dedupes a real call.
*Decision:* the counter the ids are drawn from is the agent's, kept in the loop's own
state across compactions (beside what the loop already keeps for a typed reply's
attempts), never recomputed from the window; a fork's replayed calls keep the ids of
their own they were given. The test: a conversation compacted once, the provider
numbering from zero again, every id distinct.

**P2. A `beforeTurn` that answers swallows a held call's answer** when the batch
completes a held record: the batch never reaches the loop, so the answer is journaled
and not applied. Fixed for a pass (D3, `loop.passes`); open on a turn. *Decision:* as
for a pass: a batch that completes a held record applies the answer to the record
before the hook runs, so whatever the hook does with the turn, the call is settled with
its result in the journal and the next model call sees it. The hook's own answer still
stands as the turn's reply.

**P3. `budget_denied`, `guardrail_block` and `guardrail_warn` are promoted late.** The
script host promotes them from the loop's audit, so they commit with the turn's final
step and not where they happened, as `context_compacted` did before D3. *Decision:*
each lands in the step where it happened, the way D3 placed `context_compacted`; the
test reads the ledger positions.

**P4. A broken typed reply is a log line, not a ledger row.** `reply.invalid` is a loop
audit (`loop/reply.go`) and a count on the turn's span; the journal keeps the reply as
the model wrote it, and nothing on the ledger says the check refused it. *Decision:* a
ledger event `reply_invalid` (a new `domain.LedgerEvent*` constant, no store change)
in the step of the model call it refused, carrying the attempt number and each problem
as the note the model was given; the park at the end of the retries already carries
`invalid_reply`. The console learns of the event through `docs/console-handoff.md`
(one line, newest first).

**P5. A user message's `speaker` is stored twice.** The message's field decides
identity (`domain.Message.Speaker`, D1); the payload keeps a copy the platform writes
from the same value, read by `loop/window.go` `speakerOf`, the SDK and the console.
*Decision:* the field is the one place. `speakerOf`, the SDK and the console's read
sites move onto it and the payload copy is dropped (no-compat: no "read the copy if
present"). The console change is the one a gate forces (the read site and the
fixtures); note it in `docs/console-handoff.md`.

## 2. The kernel and the edge

**P6. A post that lands on a closing actor is accepted and discarded.** The store
refuses a message for a closed actor in the insert (`conflict.agent_closed`, D7); a
closing one still takes it and its close consumes it unread. The edge refuses a closing
actor by a read (`usecase/post_message.go`), so only a post that passes that read as
the terminate lands is lost, and the caller is told nothing. *Decision:* the rule of
the bounce (`docs/model.md` §2.2) extends to closing: a message for a closing or closed
actor is refused in the insert, in every store, under the same code
(`conflict.agent_closed`, the detail saying `closing`); an actor's send to a closing
actor bounces as a send to a closed one does; a closing actor's close consumes nothing
unread, because nothing lands. `coordtest` gains the scenario; the runtime fault test
drives the race (the terminate committing between the edge's read and the insert).

**P7. A root opened after an end commits is not refused.** The end's targets are
decided in its commit (`domain.ExpandEndSession`, D2), so a root opened before it is
ended; one opened after it, while the other actors are still closing, is not: a
participant whose first post or follow opens its own instance of an instanced root in
that moment gets a root nothing terminates, the session never closes, and under mode
`one` it keeps its partition. *Decision:* the candidate the row names:
`EnsureRootInstance` refuses with `conflict.session_closing` when every root of the
session is closing or closed, read in its own transaction (an end leaves exactly that;
a session whose last live root is closing for any other reason closes with it anyway).
The session's status and the partition's admission do not change.

**P8. The import's derived index credits a child's `child_event` to the child.** After
a child's closing step, `domain.DeriveActorIndex` lists the `child_event` row among the
child's own sends; the kernel indexes it to no one. It matters only for an import with
no `index` lines (found by the bounce's import test, 2026-11-05). *Decision:* the
derived index matches the kernel's: the row is indexed to no one. The bounce's import
test is extended to assert it.

## 3. The catalog and the surfaces

**P9. The schedules setting's key is spelled two ways.** The flat key is
`schedule.<name>.*` (`catalog/settings_schema.go`, `AppSettings.Schedules` stored under
`schedule`), as every family of the schema is singular (`role.`, `model.`, `actor.`,
`prompt.`, `tool.`, `var.`, `capability.`, `http.`); `arbor schedules`' help,
`sdk/src/bundle.ts`, `module/schedules/module.go`, `script/build/lint.go`,
`usecase/draft_checks.go`, `docs/model.md` §2.1 and §3.5 and `docs/2026-10-04-design-resource.md`
§6 write `schedules.<name>`. *Decision:* `schedule.<name>` everywhere; the bundle's
declaration stays `bundle({ schedules })` (a list of declarations, as `agents` and
`tools` are), and the setting is `schedule.<name>` (one schedule's tuning, as
`actor.<name>` is). `CLAUDE.md` is the main session's to fix.

**P10. The manifest's v1 `grants` and `params_schema` are still read.** `ParseManifest`
validates `grants` though no session takes access from them. *Decision:* removed from
the manifest, the SDK's bundle types, the checks and every seed or example that still
writes them; a manifest that carries them is refused as any unknown key is. The SDK
change bumps the evals app.

## 4. Tests

**P11. Seeds 17, 18 and 19 have no scenario in the e2e integration test.** It publishes
and counts them; each has a test of its own on `arbortest` (`seed_router_test.go`,
`seed_run_test.go`, `seed_reply_test.go`). *Decision:* one scenario each in
`e2e_integration_test.go`, in the shape of the seeds already there, through the API
with the scripted model: the router routes by its recorded decision, the run tool runs
a program whose calls are steps, the typed reply comes back `{text, value}`.

## 5. Order

P1, P2 and P6 first (the ones a user would meet), then P7, P3, P4, P5, then P9, P10,
P8, P11. A row whose fix touches a store (P6, P7) runs the whole integration suite in
the gate; the gate's rule does that by itself.

## 6. Decisions and commits

Built 2026-11-07 by one Opus agent (about 580k tokens, three gates, each running the
whole integration suite under race because a store changed), reviewed and merged by
the main session. Every row reproduced red first; none closed without a fix.

| Row | Test | Commit |
|---|---|---|
| P1 | `TestACallIDStaysUniqueAcrossACompaction` | `9c51256a` |
| P2 | `TestABeforeTurnAnswerSettlesTheHeldCallsFirst`, `TestASettleAppliesAHeldAnswerAndCallsNoModel` | `ae819533` |
| P3 | `TestAGuardrailNoticeLandsInItsCallsStep` | `c6bf3fbc` |
| P4 | `TestARefusedReplyIsALedgerNoteInItsStep` | `95adbe76` |
| P5 | `TestTheSpeakerIsTheMessagesField`, coordtest `APostOutsideCarriesItsSpeaker` | `6f7915ff` |
| P6 | coordtest `InsertForAClosingActor`, `BounceASendToAClosingActor`; `TestAPostRacingATerminateIsRefusedNotDiscarded` | `ddf6a9e5` |
| P7 | coordtest `InstancesRefusedWhileEveryRootCloses` | `6c367a9f` |
| P8 | coordtest `ImportDerivesTheIndexPastABounce` (extended) | `402f44f2` |
| P9 | `TestTheHelpSpellsTheScheduleSettingSingular` | `408a330c` |
| P10 | `TestTheManifestHasNoV1GrantsOrParamsSchema` | `ccc80037` |
| P11 | e2e scenarios `17-router`, `18-run`, `19-typed-reply`, on both stores | `d590fdbd` |

Decisions the build took where the brief left room:

- **P1 keeps a count, not an id counter.** The agent's state counts the calls its loop
  journaled (`arbor.calls.count`, `domain.CallsState`), committed with the response
  that journals them. The provider's id stands while the window holds every call the
  count says and the id is new to the window; once the window holds fewer, every id is
  the loop's own (`<agent>:<epoch>:<call>:<idx>`). Drawing every id from a counter
  would have replaced the provider's ids everywhere (128 loop tests pin them); keeping
  the ids taken would have put random text in the state and moved the evals' state
  hash. Found on the way and fixed with it: since every turn with calls now changes
  the agent's state, the loop's result state overwrote what a tool's `after` hook set
  during the turn (`setState`); the script host now lays the loop's state over the
  step's by the top-level keys the loop changed (`script.layerState`).
- **P2 settles in one loop run.** The host tells the SDK when a batch completes held
  calls; a `beforeTurn` that answers such a batch has the loop settle them first
  (`LoopRequest.Settle`, no model call) and the hook's answer is the reply. A resumed
  turn is not settled (its answers were applied when it was held).
- **P3** moved the notices into the loop's own records; the script host promotes
  nothing at the end of the turn any more.
- **P4** records the `reply_invalid` note (`{agent_id, attempt, problems}`) rather than
  emitting it; the refusal that uses up the retries gets one too; a reply refused in a
  later activation after a resume gets none, its step being committed.
- **P5**: a hook-rewritten batch takes its speaker from the delivered message, never
  from what the hook wrote; `posted_by` stays in the payload; the archive is format 12.
  The console's read sites moved onto the field (a gate-forced change, noted in
  `docs/console-handoff.md`).
- **P6**: the edge's own read still answers `conflict.session_closing` for a closing
  actor; the bounce reason stays `closed`; a binding's delivery to a closing actor is
  untouched. The refusal's detail says `closing`.
- **P7**: a session with no root row yet may still open one.
- **P10**: nothing refuses an unknown manifest key today, so a manifest that still
  carries `grants` is read as one without it rather than refused; the SDK never
  emitted either field.
- **P11**: the e2e node allows loopback so seed 17's experiments service can be a
  stand-in; the seed 17 scenario leaves the check-in timer to `seed_router_test.go`.

Contract changes: the agent state key `arbor.calls.count`; the SDK host ops
(`loop.passes` answers `settles`, `loop` takes `settle`; the wire message gains
`speaker`, the `user_msg` payload loses it); a message for a closing actor refused
with `conflict.agent_closed` (detail `closing`) and a send to one bounced;
`EnsureRootInstance` refusing `conflict.session_closing`; the budget and guardrail
notes in the step where they happened; the `reply_invalid` note; `speaker` on ledger
rows, outbox entries and `@arbor/client`'s `OutboxEntry` and `posted` frame; the
Postgres `outside_since` function's new column (an existing database is recreated,
as the no-compat rule says); archive format 12; the manifest without `grants` and
`params_schema`; the setting `schedule.<name>` everywhere. The evals app is 0.2.18.
