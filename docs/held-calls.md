# A call that waits for an answer

The assertions this document is the detail of: [CALL-1 to CALL-7](quality-report.md#4-a-call-that-waits-for-an-answer) in `docs/quality-report.md`.

This is the held call written down: how a recorded call ends in a hold rather than a result, what answers it, what
times it out, and what becomes of it when the node, the holder or the answerer does something else meanwhile. It is
task Q2, written in the form of `docs/wake-path.md`: a proposed promise, the kinds of held call, their states and
events, a transition table and a table of windows. It was derived from the code on 2026-11-12 at commit `add169ca`,
and checked against the tests that exist then. Where it and the code disagree, the code wins. Line numbers are for
that commit. It changes no behaviour and adds no test. The defects it found are in the table of windows (§6), not
fixed. One of them (H6) was confirmed by a throwaway test in the loop's harness, run once and deleted; every other
finding is read from the code. Amended 2026-11-13 for the interrupted setting (§2.3): a call in flight at a
crash follows its tool's `interrupted` (replay, unknown, ask, park), and the rows that name the resume rule say so.

The loop's side is `loop/held.go`, `loop/calls.go`, `loop/resume.go`, `loop/subagents.go` (joins) and
`loop/program.go` (the run tool). The domain's is `domain/held.go`, `domain/pass.go` and `domain/step.go` (the
withdrawal). The door is `usecase/post_message.go`, the listing `usecase/list_calls.go`. The kernel side is read from
the memory store (`store/memory/coordination.go`); where SQLite or Postgres differ on this path, the text says so.
The modules that answer calls are `module/coding` (with `module/coding/host`) and `module/connections`.

## 1. The promise

Proposed here; the code states parts of it in comments and tests, never as one sentence:

> A held call is settled exactly once: by one answer or by its timeout, never both and never neither, whatever
> happens to the node, the holder or the answerer, until the holder closes. An answer is accepted only from who may
> give it. A call is listed to exactly those whose answer would be accepted. An accepted answer is the one that
> settles the call, or the answerer can learn that it was not. A settled call's timeout never comes due. Every
> client that was shown the call waiting is shown it settled.

Each clause, what is meant to keep it, and whether it holds at `add169ca`:

| Clause | Mechanism | Where | Holds today? |
|---|---|---|---|
| settled at most once | the loop's `decide` takes the first message that resolves the call, recorded answers first, then the batch in seq order; later ones in the same batch are consumed and ignored; an answer for a record already cleared is dropped as stale; a resumed turn whose unfinished epoch journaled the decision (`domain.DecidedCalls`) decides nothing again | `loop/held.go:183-187`, `:309-363`; `loop/subagents.go:1445-1454`, `:1611-1626`; `loop/held.go` `answerHeld` | For the holder, yes. Until H6 was fixed, a second accepted answer in the batch of a turn resumed after the decision decided the call again, and an approved call in flight ran again |
| settled at least once | a timeout wake per call, staged with the holding step, due at `ExpiresAt` (1 h by default); a final park leaves a held call's answer and timeout wake unconsumed (`heldMessagesKept`, `runtime/turn.go`) | `loop/held.go:562-589`; `domain/held.go:75-76` | By timeout only, no, for a call to an actor that will never answer (H11 to H14, H21). Until H8 was fixed, a max-retries park consumed the timeout wake too |
| never both | the timeout wake is withdrawn by the step that takes the answer; one consumed in that step is no error | `loop/held.go:169`, `:199-200`, `:259`, `:268`; `domain/step.go:619-635` | For the holder, yes. From outside, no: an answer accepted while the wake is due loses to it (H3, H4, H10) |
| only from who may | `domain.CheckCallAnswer` and `mayAnswer` against the committed state; the edge's scope and the post's reach checks | `domain/held.go:455-553`; `usecase/post_message.go:53-213`; `httpapi/server.go:808` | Yes |
| listed to exactly those | `ListCalls` asks `answerReaches` and `Caller.MayAnswer`, the question the post asks; a table test holds the two together per caller, actor and call | `usecase/list_calls.go:43-91`; `usecase/list_calls_test.go:203` | For `ListCalls` and the cases its table covers, yes, with the parked exception by decision. Not for the session overview's `needs_me` (H19), not across the edge's scopes (H20) |
| an accepted answer settles it, or the answerer learns otherwise | none in general: the door checks the committed state, never the inbox. `call_settled` says how the call was settled but not by whom | `domain/held.go:459-468`; `loop/held.go:205-209` | No (H1, H2, H3, H4, H5, H7) |
| a settled call's timeout never comes due | `Step.Withdraw` (WD, 2026-11-10) | `loop/held.go:199-200`, `:259` | Yes for answers the loop takes. A close drains the wake rather than withdrawing it, which is the same outcome |
| shown settled to whoever was shown it waiting | `call_settled` on the outbox, committed with the decisions | `loop/held.go:203-209`, `:256-270` | Not when the holder closes with the call held (H18) |

## 2. The kinds of held call

### 2.1 What every kind shares

A call ends completed, failed, or held (`domain/held.go:14-40`). There are three reasons, `approval`, `client` and
`external` (`domain/held.go:42-49`); every kind below is one of them.

- **Holding.** The calls of a response are judged in order (`loop/calls.go:106-131`). A declared approval holds its
  call and every call after it (`callApproval`, `loop/held.go:802-808`). A client tool holds its call without running
  it (`callClient`, `:812-818`). A tool that runs and returns a `domain.Hold` is held after the run (`settle`,
  `loop/calls.go:254-268`). An approval or client hold drops what the run staged. A pending (external) hold keeps it,
  so the send that hands the work to another actor commits with the hold (`keepHeldStaging`, `loop/calls.go:293-301`).
- **The record.** `requestHolds` (`loop/held.go:536-637`) appends a `HeldCall` to the record (`domain.HoldState`,
  `domain/held.go:191-239`). For each call it stages a self-addressed `wake` (`approval_timeout` or `call_timeout`,
  `{kind, call_id, text}`) due at `ExpiresAt`, and keeps the wake's id in `HeldCall.Wake` (`:580-588`). It also emits
  one `call_waiting` outbox entry (`:591-612`) and records `approval_requested` or `call_requested` (`:613-634`). An
  external call with a token keeps only the token's hash (`:570-572`).
- **The holding step.** It is the turn's final step (`r.b.ending`, `loop/calls.go:95-97`), so the record, the wake,
  `call_waiting`, the events and a pending hold's sends commit together or not at all. The state carries the record;
  the projection is rebuilt from it (`loop/builder.go:265`, `script/effects.go:1136-1141`) without the token hash
  (`domain/agentstate.go:159-164`).
- **The answer.** It is a `client_event` of subtype `call_answer`, through `POST …/agents/{agent}/calls/{call_id}`
  (`httpapi/handlers.go:1106-1134`, `httpapi/server.go:808`) or any post of that subtype. `usecase.PostMessage`
  checks it with `domain.CheckCallAnswer` (`usecase/post_message.go:201-212`). The call must be in the agent's
  committed state (`domain/held.go:459-468`), the answer must fit the reason (`:471-518`), and the answerer must be
  allowed (`mayAnswer`, `:530-553`). It lands normalized and stamped with `by` and `posted_by`.
- **The wake policy.** An answer or a timeout wake lingers zero and passes `on` and `batch` on its own
  (`runtime/policy.go:56-64`, `:105-111`). A parked actor is not claimed for it (`domain.ParkHolds`,
  `domain/park.go:78-88`, asked at `runtime/policy.go:97-99`).
- **The pass.** While the record holds a call that the batch, together with the answers recorded before, does not
  resolve (`HoldState.Completes`, `domain/held.go:403-423`), the turn passes. It records each resolving message in
  `HoldState.Answers`, withdraws that call's wake, keeps every other message as an item, and makes no model call
  (`loop/held.go:156-180`). The call stays in `Calls`: a recorded answer does not take it out of the record or the
  projection (asserted by `TestAnAnswerToOneOfTwoPassesUntilTheOtherArrives`, `loop/held_test.go:281`). The SDK's
  agent asks the same question first (`domain.TurnPasses`, `domain/pass.go:62-76`).
- **The completing turn.** It decides every call (`loop/held.go:181-221`, `decide` at `:297-365`). The answers that
  are results are journaled in one checkpoint. That checkpoint also carries the decisions' events, one `call_settled`
  per call and the withdrawal of every call's wake (`:256-264`); approved calls then run (`:271`). The checkpoint
  consumes the claimed batch, since a turn's first commit carries what it claimed (`runtime/turn.go:711-714`, `:965`).
  It does not change the state: a mid-turn checkpoint commits the claimed state, so the record stays as it was
  claimed until the turn's final step (`loop/builder.go:259-266`; asserted by
  `TestACrashInTheAnsweringTurnReadsTheWaitedMessagesOnce`, `loop/held_test.go:425`).
- **Stale messages.** An answer or timeout wake that resolves nothing in the record is dropped from the batch
  (`loop/subagents.go:1445-1454`). A batch of nothing else ends with no model call and an audit line
  `approval.stale` (`:1611-1626`), which is a log line only (`script/effects.go:233-240`).

### 2.2 Each kind

| Kind | Reason | Held by | Record kept | Answered by, through | Timeout | Handed to the model |
|---|---|---|---|---|---|---|
| Declared approval (the tool's `needsApproval`, a guardrail's `approve`) | approval | `callApproval` → `approvalHold` (`loop/held.go:509-515`, `:802-808`) | state | its addressee (`ApprovalTo` of the tool or rule, else `LoopRequest.ApprovalTo`: the operators in an app with participants), or an operator or service as itself; `call_answer {approved, note}` | `Engine.approvalTimeout`, 1 h (`loop/held.go:82-87`, `:563-564`) | approved: the call runs with `Approved()`; denied: `{"error":"denied by the operator[: note]"}`; timeout: `{"error":"approval timed out"}` (`loop/held.go:318-353`) |
| Run-time approval (`ctx.needsApproval`, `ToolCall.NeedsApproval`, `domain.ApprovalFrom`) | approval | `settle` → `heldOutcome` (`loop/held.go:683-686`); script host `script/vm.go:454-500` | state, `Dynamic` | as above | 1 h | approved: the tool runs again with the approval on its handle; asking again after approval fails the call (`loop/held.go:683-686`) |
| Client tool, addressed at declaration | client | `callClient` → `clientHold` (`loop/held.go:475-489`, `:812-818`) | state, `Params` | the participant or role it names, else the speaker who woke the turn (`:482-486`), else anyone who may post; an operator or service for them; `call_answer {result}` or `{error}` | the tool's `Client.Timeout`, else 1 h (`:562-567`) | the client's result, shaped by the tool's hooks and output schema (`shapeAnswer`, `:278-293`); `{error}` → `{"error": note}`; timeout: "timed out: the client did not answer in time" |
| Client tool, addressed by an argument (`to: {arg}`) | client | `clientByArg` makes it a tool that holds itself; the addressee is resolved to a participant id when it runs (`loop/held.go:438-471`) | state | that participant | as above | as above; a name that resolves to nobody fails the call (`TestAnUnknownOrAmbiguousAddresseeFailsTheCall`) |
| External work (`ctx.pending`, `ToolCall.Pending`) | external | `settle` → `toolHold` (`loop/held.go:518-532`) | state, `Correlation`, `TokenHash` | an operator, a service, or whoever holds the completion token (`domain/held.go:543-550`); `call_answer {result}` or `{error}` (+`token`) | the tool's, else 1 h | the completion as the result (`AnswerComplete`); timeout: "timed out: the external work did not complete in time" |
| Connection hold (a credential not yet authorized: `arbor:http`, `ctx.needConnection`, MCP) | client | `credentials.For` writes a `connections_wait` row, then returns a `ConnectionHold` (`module/connections/credentials.go:43-65`); `domain.ConnectionNeeded` (`domain/held.go:581-585`); the loop at `loop/held.go:688-692` | state (`Connection`, `URL`), and `connections_wait` keyed by (session, agent, call) with its own expiry | the OAuth callback: `answerWaits` posts `{result: {connected}}` for every unexpired wait on (holder, connection) as `service:connections` through `PostMessage` (`module/connections/flow.go:322-351`, `connections_module.go:86-104`) | 1 h for both the call and the row, measured from two different instants (H17) | a `result` answer on a connection hold runs the tool again, whatever the result says (`loop/held.go:329-333`); timeout: "timed out: the person did not connect … in time" |
| A workspace's `ws_<op>` | external | `callTool` stages the op to the workspace with `{call: {id, agent}}` and returns `Pending(<workspace id>, OpTimeout)` (`module/coding/tools.go:303-306`) | state, `Correlation` = the workspace's id, no token; for a process wait also a `coding_wait` row (`module/coding/host/host.go:201-256`) | the workspace actor: its op's reply, or for a held process wait a notice, through the `answer` method, which checks the agent holds that call correlated to this workspace (`module/coding/methods.go:159-221`), then posts as the coding service (`coding_module.go:370-394`); a refused `no_pending_call` becomes `{answered: false}` | `OpTimeout`, 10 min for every op (`module/coding/tools.go:37`); a process wait's own deadline (default 120 s, capped) is answered by the workspace as `timed_out: true` (`host.go:258-273`, `:524-562`) | the op's result, or `{error}`; timeout: as external work |
| `ws_push` and a destructive `ws_shell` | approval, then external | `Module.approval` asks `NeedsApproval` unless a person approved this key in the session (`module/coding/tools.go:388-423`) | state; the approval remembered in `coding_approval` | the loop's approval, as a run-time approval; then the op holds as above | 1 h, then 10 min | as above |
| An inner call of the run tool | any | `pr.hold` stops the program; `runProgram` returns `Hold{Reason: holdProgram}`; `heldOutcome` takes the inner holds (`loop/program.go:294-297`, `:469-478`; `loop/held.go:681-682`) | state, the inner call's id | as its own kind | as its own kind | the run call is run again; the program re-runs and reads the decision for the inner call (`loop/program.go:344-402`) |
| An interrupted call (a call in flight at a crash whose tool's `interrupted` is `ask`, §2.3) | approval | `resume` → `interruptedHold` (`loop/resume.go`) | state, `Interrupted`, `Prompt` (`domain.InterruptedPrompt`) | as a declared approval of the tool (`ApprovalTo`, else the request's default); `call_answer {approved, note}`, or `{result}` alone: it had completed | `Engine.approvalTimeout`, 1 h | approved: run again under the same call id, no approval on its handle; denied or timeout: "outcome unknown: …" with a note; a result: that result (null: a word that it completed) (`interruptedDecision`, `loop/held.go`) |
| An A2A task root's input | the root's own holds | no hold of its own: the SDK's task composition reads the agent's held calls (`sdk/src/a2a.ts:469-565`) | | the A2A caller, when the task is `input-required` and `Caller.MayAnswer` (`httpapi/a2a_rpc.go:551-593`), through `PostMessage` | the call's | as the call's kind |

Two things that wait are not held calls:

- **A join on children** records what it waits for in `AgentState.Join` with one deadline wake (`loop/subagents.go`:
  `run.join` `:1111-1180`, `joinState` `:1513-1542`, `stageJoinWake` `:1547-1559`). It resolves each child to its id
  once, at the join (`:836-848`), and skips children that never report (`:863-869`). A report or a child's event
  prunes it, the deadline clears it, and a batch of reports that leaves a child unreported passes
  (`domain/pass.go:36-54`). The step that meets or moves it withdraws its wake (`loop/subagents.go:1523-1527`). The
  wake policy lets a joined child's report past `on` and `batch` by reading the deadline wake in the inbox
  (`domain.JoinedChildren`, `domain/modules.go:693-711`). It is here because two of the five known defects were in it.
  The comment at `domain/modules.go:690-691` ("a join met before its deadline leaves its wake until then") predates
  the withdrawal and no longer holds.
- **A typed reply being retried** is another model call in the same turn, counted in memory (`loop/reply.go:47-53`,
  `:97-131`). No wake, no timeout, no record. Out of retries the turn fails `model.invalid_reply` and parks
  (`runtime/turn.go:1617-1622`).

A relay, `arbor:node` and a plain `actor()` make no holds (`sdk/src/relay.ts:240`; `nodemod/config.go:49-90`;
`script/actor.go:192` clears holds for agents only).

### 2.3 The interrupted call as a held approval

A call in flight when its node died (started, no result recorded) follows its tool's `interrupted` setting
(`domain.ToolAnnotations.Interrupted`, `LoopTool.OnInterrupt`; `docs/model.md` §3.1 "Resume"). By default it
needs nobody: a read-only or idempotent tool replays, destructive or not, a client tool's call is held for its
client again, and anything else reads "outcome unknown". `ask` and `park` are the author's choice.

With `ask`, the resume rule holds the call as an ordinary approval: `requestHolds` writes a `HeldCall` of reason
`approval` with `Interrupted` set and the prompt `domain.InterruptedPrompt` ("… was in flight when the node
restarted, and whether it took effect is unknown. Run it again? …"), addressed as the tool's own approval would
be (`toolset.approvalTo`, else `LoopRequest.ApprovalTo`), with the approval timeout and its wake, one
`call_waiting` with `interrupted: true` and one `approval_requested` with the same mark. Everything of §2.1
holds for it unchanged: the pass, the completing turn, the door's checks (who may answer is the approval's rule;
an answer once the decision is committed is refused `already_answered`, H5), the listing, the crash branch (H6,
H25, H26). The answers:

- `{approved: true}`: the call runs again under the same call id, which is its idempotency key
  (`callDecision.rerun`). Only an operator's or a service's yes also carries the approval to the handler
  (`ctx.approved = {by, note}` from the answer): such an answerer may answer any hold, so it grants the handler's own
  hold nothing it could not, and a handler that gates on `ctx.needsApproval` does not ask a second time. The door
  stamps the class on the answer (`CallAnswer.ByPrivileged`, set by `CheckCallAnswer` from `Caller.Privileged`, never
  the client's). Any other answerer (the ask's role, a participant) was judged for the ask's audience alone and
  carries nothing: `ctx.approved` stays null, and the handler asks again for its own audience and runs only on that
  audience's answer. With the SDK pattern `if (!ctx.approved) return ctx.needsApproval(...)`, a carried approval skips
  the handler's own ask, which is why only an operator's or a service's carries.
- `{approved: false}`, or the timeout: it is not run; the model reads the "outcome unknown" result with a note
  that a person declined, or that nobody answered in time.
- `{result}` with no `approved`: it had already completed. `CheckCallAnswer` takes a result on an approval only
  for an interrupted call, from the same answerers; the decision is `call_answered`. The result stands in the
  handler's place (shaped by the tool's hooks and output schema); `null` says only that it completed, and the
  model reads that, unshaped.

A second crash while it is held is H25's case: no decision is journaled, so the turn passes and the call is
asked once. A crash while the approved rerun runs is a new interruption: the crash branch takes the decision,
the call is in flight again, and the resume rule asks again.

With `park`, the turn parks (`parked_resume`) before anything else of the resume runs. A park never touches the
state and an unpark is the operator's word that they have looked: the next turn finds the `park` fact of reason
`parked_resume` on the actor's own ledger since the step that journaled the call (`domain.ParkedOnResume`) and
journals the "outcome unknown" result with a note instead of parking again.

## 3. The states

| Id | State | What embodies it |
|---|---|---|
| S | Staged: the call returned a hold, or was judged held, in a step not yet committed. A pending hold's sends, a connection's wait row and any token the tool handed out already exist. | `run.hold.held`, `stepBuilder.staged.sends` (`loop/held.go:543-589`); `connections_wait` (`credentials.go:55-62`); the token (`domain/toolcall.go:81-84`) |
| H | Held: the holding step committed. | the call in `AgentState.Held.Calls` and the projection's `held`; its wake pending, not due; `call_waiting` on the outbox; `call_requested` or `approval_requested` on the ledger |
| Hd | Held, timeout due: the wake is due and not consumed. | the wake row due (`domain/message.go`, `Message.Due`) |
| A | Answered, not consumed: an accepted answer in the inbox. The state still holds the call. | a `call_answer` message, unprocessed |
| R | Recorded by a pass: the answer or the timeout wake is in `HoldState.Answers`; the call is still in `Calls`. Another call of the record is unresolved. | `HoldState.Answers` (`domain/held.go:235-238`) |
| K | Decided: the completing turn's checkpoint committed the result (or the approval), its `call_settled`, the withdrawal of its wake and the consumption of the batch. The final step has not committed: the state and projection still show the call held. | the checkpoint's step row; `loop/held.go:256-264`; the state as claimed (`loop/builder.go:259-266`) |
| C | Settled: the final step committed a state without the call. Its outcome is one of approved, denied, answered, timed out. | `AgentState.Held` without it; `call_settled {settled}` on the outbox |
| X | Abandoned: the holder closed with the call held. The closing step clears the record; nothing is settled. | `script/actor.go:187-197`; the wake drained at the closed transition (memory `coordination.go:2027-2033`, SQLite `:1476-1483`, Postgres `002_procs.sql:519-525`) |
| P | Held, holder parked. Answers are refused for a fault park, or let through behind an unpark for a resumable one; the wake is not claimed until an unpark. | `Agent.Status = parked`; `usecase/post_message.go:120-131`; `domain.ParkHolds` |
| O | Orphaned: held while the actor that serves it (a workspace) is closing, closed or lost. Nothing will answer it; only its timeout settles it. | the workspace's row and status; no code marks it |

## 4. The events

| Id | Event | What carries it |
|---|---|---|
| a1 | An answer from someone who may give it | `PostMessage` → `CheckCallAnswer` accepts, the message lands (`usecase/post_message.go:201-256`) |
| a2 | A second answer to the same call | as a1 |
| a3 | An answer from someone who may not | `c.Refuse` (no post grant, `:76-78`); internal actor (`:100-105`); `auth.forbidden` from `mayAnswer` (`domain/held.go:542`, `:550`) |
| a4 | An answer to a call that is not in the committed state (never held, not yet committed, already cleared) | `conflict.no_pending_call` or `conflict.no_pending_approval`, not retryable (`domain/held.go:459-468`) |
| t1 | The timeout comes due | the wake's `DeliverAt` passes; the poll or a resident takes it (`docs/wake-path.md`) |
| t2 | The timeout and an answer are due in one batch | both in the claimed batch, in seq order (memory `coordination.go:2994-3005`, SQLite `rows.go:370`, Postgres `due_messages` `002_procs.sql:1352-1363`) |
| m1 | Another message arrives while held (a user message, a report, a bounce) | any post or send |
| c1 | The holder's turn crashes before the holding step commits (or its lease is lost, or its commit is stale) | `runtime/turn.go:1040-1060`; the next claim resumes (`domain.UnfinishedTurn`) |
| c2 | The completing turn crashes after its decisions checkpoint, before its final step | as c1 |
| c3 | The completing turn crashes before its decisions checkpoint | as c1; the batch is not consumed |
| p1 | The holder is parked for a fault (for example max retries) | `runtime/turn.go:785-789`, `park` `:1808-1819` |
| p2 | The holder is parked for a limit (`Park.Resumable`) | `domain/park.go:139-141` |
| p3 | The holder is unparked | `usecase/unpark.go:69-85`; the unpark is a turn of its own, what else is due follows (`runtime/turn.go:726-746`) |
| w1 | The serving workspace closes (local), is terminated, closes remotely, or its provider loses it | `module/coding/module.go:458-496`, `open.go:245-269`, `remotews.go:328-332`, `remote/local/provider.go:284-291` |
| x1 | The holder is terminated or closes | `script/actor.go:182-197` |
| x2 | The session closes | `TerminateSession` (memory `coordination.go:2290-2317`) marks every live subtree closing in one write; each actor then closes as x1 |
| x3 | The session is archived, or purged | `usecase/archive_session.go`, `usecase/purge_session.go`; only a closed session |
| r1 | A replay of the session, a fork | `usecase/replay_session.go:138-291`, `domain/fork.go:788-812`, `loop/fork.go:283-310` |
| n1 | The node restarts | everything of the loop's hold is in the store; the coding module's remote watch flag is in memory (`module/coding/remotews.go:226-262`) |

## 5. The transition table

Columns: the event; what follows; what the answerer is told; what the holder eventually sees; the reference.

### S, staged

| Event | Transition | Answerer told | Holder sees | Ref |
|---|---|---|---|---|
| the holding step commits | → H | - | - | `loop/held.go:30-36` |
| a1 (a token handed out by the tool, or a connections callback for an earlier authorization of the same holder, answers before the commit) | stays S | `conflict.no_pending_call`, not retryable; the coding module would answer `{answered:false}`, but its op send is staged with the hold and cannot arrive first | the call's timeout (H7) | `domain/held.go:459-468`; `module/connections/flow.go:335-350` |
| c1 | the staging is lost: record, wake, `call_waiting`, a pending hold's sends. The resume rule holds a declared approval again (new wake id); every other call follows its tool's `interrupted` (§2.3): replay holds a client call again and re-runs any other, which may hold again (a read-only or idempotent tool by default); unknown journals "outcome unknown" (any other tool by default, a run-time hold among them); ask holds it as an interrupted approval; park parks. A connection's wait row stays until its expiry. | - | a new hold, or a result | `loop/resume.go:26-140`; `TestResumingALostHoldAsksAgain` (`loop/stepfinal_test.go:135`), `TestResumingALostClientHoldAsksAgain`, `TestResumingALostPerCallHoldAsksAgain` |

### H, held

| Event | Transition | Answerer told | Holder sees | Ref |
|---|---|---|---|---|
| a1 | → A | accepted (202, the message's seq) | - | `usecase/post_message.go:252-256` |
| a3 | stays H | `auth.forbidden`, or `auth.unauthenticated` for an anonymous caller where signing in would change the answer | nothing | `domain/held.go:530-553`; `TestACallIsListedExactlyWhereItsAnswerIsAccepted` |
| a4 (a call id it does not hold) | stays H | `conflict.no_pending_call` | nothing | `TestAnswerCallRefusesACallThatIsNotPending` (`httpapi/approval_test.go:19`) |
| m1 | a pass: the message waits in `HoldState.Items`; no model call | - | it, after every call is settled | `TestAMessageWhileCallsAreHeldPasses` |
| m1, a bounce of the op sent to a closed workspace | a pass, as any message; the call stays held | - | the timeout, 10 min later (H11) | `domain/undeliverable.go:9-18`; `domain/held.go:382-388` |
| t1 | → Hd | - | - | - |
| p1, p2 | → P | - | - | `runtime/turn.go:1808-1819` |
| w1 | → O for a `ws_` call to that workspace. A local close answers the agent's held process waits `timed_out: true, reason: "the workspace closed"`; no other kind of call is answered | for a process wait: answered | the close's answer, or the timeout | `host.go:571-605`, `open.go:245-269`; `TestAHeldWaitIsAnsweredAtTheClose` (`module/coding/waits_test.go:48`) |
| x1 | → X | later answers: `conflict.session_closing` ("agent is closing") or `conflict.agent_closed` | - | `usecase/post_message.go:106-111` |
| x2 | as x1, for every actor; later answers `conflict.session_closing` | | | `:79-89` |
| r1 (fork) | the fork copies the pending wake and the record; a client call it holds waits for its timeout (owner's decision); a replay feeds the origin's answer to the fork's call at the same place among the calls that wait on the outside | - | the fed answer, or its timeout | `usecase/replay_session.go:265-291`, `:339-436`; `TestFeedReplay_*` (`usecase/replay_held_test.go:83-354`), `TestForkRecordedHoldsAClientCallItHasNoRecordOf` |
| n1 | nothing changes; a remote workspace's process wait is not watched until the workspace's next reply (an open P1 row) | - | - | `docs/tasks.md` (P1 defects, 2026-11-11, item 1) |

### Hd, timeout due

| Event | Transition | Answerer told | Holder sees | Ref |
|---|---|---|---|---|
| claimed alone, the record has no other unresolved call | → C, timed out | - | the timeout's text | `loop/held.go:349-362`; `TestATimedOutApprovalIsADenial`, `TestAClientToolsTimeoutIsAnErrorResult`, `TestATimedOutCallStillTimesOut` |
| claimed alone, another call of the record unresolved | → R: the wake is recorded; the call stays in `Calls` and is still listed | later answers: accepted (H4) | timed out, when the record completes | `loop/held.go:156-180` |
| a1 before the claim | the answer lands; both are due (t2) | accepted | timed out: the wake has the lower seq (H3) | `loop/held.go:309-362` |
| p1 before the claim | → P; the wake waits until an unpark | - | - | `domain/park.go:78-88` |
| claimed, and the turn parks for good (max retries, a crash under `onCrash: park`, a refused request) | → P; the wake is left pending with the call, as an answer is (H8) | - | timed out after the unpark | `runtime/turn.go` `parkLimit`; `TestAMaxRetriesParkKeepsAHeldCallsTimeout` |

### A, answered, not consumed

| Event | Transition | Answerer told | Holder sees | Ref |
|---|---|---|---|---|
| claimed, completes the record | → K, then C | - | the answer | `loop/held.go:181-273`; `TestAClientToolIsHeldForTheClientAndItsAnswerIsTheResult`, `TestAnApprovedCallRunsThenTheLaterOnesThenTheModel`, `TestADeniedCallIsAnsweredWithoutRunning`, `TestExternalWorkIsHeldUntilItCompletes` |
| claimed, another call unresolved | → R; its wake withdrawn | - | the answer, when the record completes | `loop/held.go:162-174`; `TestAPassWithdrawsTheAnsweredCallsTimeoutOnly` |
| a2 | stays A | accepted | the first answer; the second consumed with it and ignored (H1) | `loop/held.go:309-310` |
| t1 (the wake comes due before the claim) | t2 | - | timed out (H3) | as Hd |
| c3 (the completing turn crashes before its checkpoint) | stays A; the next claim takes the batch again | - | the answer | `docs/wake-path.md` §2, the handing rule |
| p1: the answering turn crashed `max_retries` times before its checkpoint, and the park consumes its batch | → P with the call still in the record; the park consumes the rest of the batch but leaves the answer, and the wake if it was in that batch, pending (`heldMessagesKept`). Before the fix both were consumed (H8) | the answer was accepted | after an unpark, the answer (or the timeout, if the wake came due first) | `runtime/turn.go` `parkLimit`; `TestAMaxRetriesParkKeepsAHeldCallsAnswer`, `TestAMaxRetriesParkKeepsAHeldCallsTimeout` (`runtime/held_park_test.go`) |

### R, recorded by a pass

| Event | Transition | Answerer told | Holder sees | Ref |
|---|---|---|---|---|
| the last unresolved call is answered or times out | → K, then C | - | every call decided together | `TestAnAnswerToOneOfTwoPassesUntilTheOtherArrives` |
| a2 (or an answer after the recorded timeout) | the call is still in the committed state, so the answer is accepted and recorded too | accepted | the first recorded (H2, H4) | `loop/held.go:162-174`, `:183-187` |
| still listed | the projection lists the call as waiting; nothing says it is answered | - | - | `domain/agentstate.go:159-164`; `usecase/list_calls.go:59` |

### K, decided

| Event | Transition | Answerer told | Holder sees | Ref |
|---|---|---|---|---|
| the final step commits | → C | - | - | `loop/held.go:212-220`, `:642-654` |
| a1 or a2 | the state still holds the call, so it is listed; the door reads the steps since the calls were held as well (`domain.StepsSinceHeld`, `domain.DecidedCalls`) and refuses the answer once the decision has committed. Before the fix it was accepted and dropped later (a mid-turn drain, `interrupt.go:238`, `:293`, or the next turn as stale); one that lands between the door's two reads is refused too: the insert carries the head of the actor it judged the answer against (`Message.IfLedgerHead`, H5) | `conflict.no_pending_call` (or `…_approval`), detail `already_answered` on `call_id` | nothing (H5) | `usecase/post_message.go`; `TestPostMessage_AnAnswerAfterTheDecisionIsRefused` (`usecase/held_door_test.go`) |
| c2, no new answer in the batch | the resumed turn finds the decision in the resumed epoch's steps (`domain.DecidedCalls`; before H25 was fixed, any resumed epoch with no resolving message in the batch counted): it clears the record, withdraws every wake again, marks approved calls run and gives the rest to the resume rule (each by its tool's `interrupted`, §2.3: by default a read-only or idempotent one runs again, any other reads "outcome unknown"; `ask` asks again, `park` parks) | - | the result, or "outcome unknown" | `loop/held.go:131-155`; `TestACrashWhileRunningAnApprovedCallResumesLikeAnyCrash`, `TestACrashInTheAnsweringTurnReadsTheWaitedMessagesOnce` |
| c2 with an answer accepted during K in the batch | the resumed epoch's steps carry the decision notes (`domain.DecidedCalls`), so the crash branch is taken whatever the batch holds: the answer is consumed, audited `approval.stale` and dropped, and the turn goes on as in the row above. Before the fix the branch was skipped (`fromBatch`) and the call decided again: an approval ran the call again outside the resume rule, a result's events and `call_settled` were staged again (H6) | - | the result, or "outcome unknown", or the park | `loop/held.go` `answerHeld`; `TestASecondAnswerAfterTheDecisionIsStaleOnResume`, `TestASecondResultAfterTheDecisionIsStaleOnResume` (`loop/held_crash_test.go`) |
| x1 | the closing turn clears the record | - | - | `script/actor.go:192-197` |

### C, settled; X, abandoned

| State, event | Transition | Answerer told | Holder sees | Ref |
|---|---|---|---|---|
| C, a1 or a2 | stays C | `conflict.no_pending_call` (or `…_approval` for `{approved}` alone) | nothing | `domain/held.go:459-468` |
| C, a stale wake (none should exist: withdrawn) | dropped, no model call | - | nothing | `TestAStaleCallTimeoutWakeRunsNoModelCall`, `TestAStaleApprovalTimeoutEndsTheTurnQuietly` |
| X, any answer | refused: `conflict.agent_closed`, `conflict.session_closing`, or the archived session's code | refused | - | `usecase/post_message.go:79-111` |
| X, the clients | `call_waiting` stays the last word; `ListCalls` hides a closed actor's calls | - | - | H18 |
| X, x3 | an archived session has no pending wake; the coding module's waits go with `SessionDeleted`; `connections_wait` rows stay until they expire | - | - | `usecase/archive_session.go:302`; `module/coding/module.go:501-539`; `module/connections/module.go:251` |

### P, holder parked

| Event | Transition | Answerer told | Holder sees | Ref |
|---|---|---|---|---|
| a1, fault park | stays P; the call stays listed (by decision) | `conflict.parked` with `{field: call_id, code: actor_parked}`; a participant reads only that the agent is unavailable | - | `usecase/post_message.go:259-297`; `TestPostMessage_AnswerToAParkedActorsCall`, the parked half of `TestACallIsListedExactlyWhereItsAnswerIsAccepted` |
| a1, resumable park | an unpark lands ahead of the answer | accepted | after the unpark's turn, the answer, unless the wake is due too (H10) | `:121-131`, `:229-233`; `TestPostMessage_AnswerToAResumablyParkedActorsCall` |
| t1 | the wake waits | - | - | `domain.ParkHolds` |
| p3 | the unpark's own turn; then the next turn takes what is due, the wake among them | - | timed out, if the wake came due during the park, even though answers were refused (H9) | `runtime/turn.go:726-746` |

### O, orphaned

| Event | Transition | Answerer told | Holder sees | Ref |
|---|---|---|---|---|
| the op was unread at a local close, or sent after it | bounced to the agent as `undeliverable`; the bounce is no held-call message, so the turn passes and the call stays held | - | the timeout, 10 min (H11) | `domain/undeliverable.go`; `module/coding/tools.go:321` skips only closed workspaces, not closing ones |
| a remote workspace closes | the node answers no waits (`closeWorkspace` returns none for a remote) and the provider deletes them | - | the timeout (H12) | `module/coding/module.go:489-491`; `remote/local/provider.go:284-291` |
| the provider lost the workspace | the notice reads `not_found.workspace`, the node stops watching, nothing is answered | - | the timeout (H13; open in `docs/tasks.md`) | `module/coding/remotews.go:328-332` |
| the session closes | the module closes the workspace and drops the answers: the agents close too | - | X | `module/coding/module.go:458-482` |

## 6. Windows and doubts

Every cell where a call could be settled twice, time out after being answered, be answered after timing out, never
settle, or be listed to someone whose answer is refused (or hidden from someone whose answer would be accepted).
"Read" means the finding is read from the code and not run.

| # | Cell | What happens | Prevented? | Test |
|---|---|---|---|---|
| H1 | A, a2: two answers before the turn consumes | fixed (2026-11-14): an answer lands under the call's own message id (`usecase.CallAnswerID`: the agent, the call id and the hold's timeout wake, so a call held again takes a fresh one), and the store's insert, idempotent on the id on every store, lands one; the door reads the stored answer back and compares it with the one given, as normalised (kind, note, `by`, the result as a JSON value; `by` is the answerer the door stamps, the participant a delegated service acts for, and `posted_by` does not count): the same answerer's same answer is a repeat, 202 with the stored message; any other answer (a different one from anyone, or the same from someone else) is refused `conflict.no_pending_call` (`…_approval`) with `already_answered`, in words true for its caller: the same answerer reads that it already answered and its first answer stands (`your_answer`, its own message id); another who reads the ledger, who answered (`answered_by`); anyone else, that someone else did. Before: both accepted with two message ids, the first in seq order settled, the second consumed and ignored with no word to its sender | yes, for the holder and the answerer | `TestAHeldCallAnsweredTwice{InMemory,OnSQLite,OnPostgres}` (`tests/scenarios/scenario_answer_twice_test.go`: eleven cases, the answering turn's window, a call held again) |
| H2 | R, a2: a call answered in a pass, answered again | accepted and recorded; the first recorded wins. The call stays listed as waiting until every call of the record is settled, which can be an hour | for the holder, yes; the listing shows a call whose answer is already taken | `TestAnAnswerToOneOfTwoPassesUntilTheOtherArrives` asserts the call stays held; nothing on a second answer |
| H3 | t2: the timeout and an answer due in one batch | the wake was inserted at the holding step, so its seq is lower: the call times out though the answer was accepted. The door never compares `ExpiresAt` | for the holder, settled once; the answerer reads `call_settled: timed_out` if it follows the outbox | no test puts both in one batch |
| H4 | R by timeout: one call of several times out while others wait | the wake is recorded, the call stays in `Calls`, stays listed, and its answers are accepted and then lose to the recorded wake | no | no test |
| H5 | K: between the decisions checkpoint and the final step (the approved calls running, the model's whole reply) | the state still holds the call, so it is listed. The door now also reads the actor's steps since the calls were held and refuses an answer to a call they decided: `conflict.no_pending_call` (or `conflict.no_pending_approval`), not retryable, reason "tool call … is already answered; it is not waiting for …", detail `already_answered` on `call_id`. Before, the answer was accepted though `call_settled` was already emitted, and dropped later. Since 2026-11-14 the answerer's repeat in this window is 202 with the stored message, and the listing shows the call `state: answered` until the final step (it said waiting before). Closed 2026-11-21 (the store branch): an answer posted between the door's read of the steps and a decision by the call's timeout was accepted (202) and dropped as stale by the loop. The door's insert now carries the actor's `LedgerHead` it read (`Message.IfLedgerHead`, an insert-time precondition of `InsertMessage`, never stored, `json:"-"`), checked in the insert's own transaction on every store after the id probe (a repeat of the stored answer is answered first); a head that moved is refused `conflict.actor_moved` (retryable), and the door reads the agent and the steps again, up to three tries: a decided call is refused `already_answered`, an undecided one lands, and a head that moves on every try ends in the retryable `conflict.actor_moved`, never a 202. Only an actor's commits move its head (its rows are written at the commit: received at consume, recorded, sent), not an insert, a claim or a release, so two answers to different calls of one actor both land. Left (H3's ordering, not this window): a decision committing after the insert, when the timeout turn claimed first and its batch lacks the answer, is the wake winning over an answer already accepted (H3) | the refusal, yes (checked after who may answer, so it tells nothing to who may not); the listing, no (by design of the checkpoint's state, `loop/held_test.go:414-424`) | `TestPostMessage_AnAnswerAfterTheDecisionIsRefused` (`usecase/held_door_test.go`), `TestPostMessage_ADecisionBetweenTheReadAndTheInsertRefusesTheAnswer`, `…AHeadThatMovesOnEveryAttemptEndsInActorMoved` (`usecase/held_door_race_test.go`), `IfLedgerHead*` (`domain/coordtest/ifledgerhead.go`) |
| H6 | K, c2 with an answer accepted during K | fixed: the deciding checkpoint's notes record each decision with its call id, and a turn reads them off the steps since the calls were held (`domain.DecidedCalls` over `domain.StepsSinceHeld`, since H26; at first over `resumeSteps`). A call they decided is never decided again: the crash branch of `answerHeld` is taken whatever the batch holds, the further answer is consumed, audited `approval.stale` and dropped, and the approved call in flight goes to the resume rule (by its tool's `interrupted`: by default a mutative call reads "outcome unknown"; one whose tool says park parks). Before, a resolving message in the batch skipped the crash branch and the call was decided again: `wipe` and `note2` ran a second time, and a result-bearing call got a second decision event and `call_settled`. The door now refuses such an answer too (H5). The crash branch is taken on a journaled decision only (H25) | yes | `TestASecondAnswerAfterTheDecisionIsStaleOnResume` (no second answer, another answerer, the same answer, a denial; mutative and destructive), `TestASecondResultAfterTheDecisionIsStaleOnResume` (a client tool, external work), `loop/held_crash_test.go`; `TestDecidedCallsReadsTheDecisionNotes` |
| H7 | S, a1: an answer before the holding step commits | refused `conflict.no_pending_call`, not retryable. Reached by external work whose tool hands its completion token to a job that finishes before the commit (the token is drawn during the run, `domain/toolcall.go:81-84`, and the doc says to hand it out), and by a connections callback for an earlier authorization by the same holder, which takes every wait on (holder, connection) including one written by a call not yet held (`credentials.go:55-62`, `flow.go:335`). The call then waits out its timeout; for the connection, though the person connected | no | no test |
| H8 | A or Hd, p1: a max-retries park consumes the batch of the answering turn | fixed: a park for good (no retry wake staged: max retries, a crash under `onCrash: park`, `parked_resume`, a refused request, a spent budget) consumes its batch but for the answers and timeout wakes of calls the claimed state holds and no step of the resumed epoch decided (`heldMessagesKept`, `runtime/turn.go`; `domain.DecidedCalls`). They stay pending; the parked actor is not claimed for them (`domain.ParkHolds`), and the turn after the unpark takes them: the answer settles the call, or the wake times it out however late the unpark. Before, the park consumed them: the accepted answer was lost with the call still held, and with the wake gone nothing timed the call out. What the park still consumes is what settles nothing: a stale answer, or one for a call decided before the crash (H6), which the ledger shows consumed by the park's step. The door's rule is unchanged (an answer to a fault-parked actor's call is refused until the unpark, H9, H10, H22) | yes | `TestAMaxRetriesParkKeepsAHeldCallsAnswer`, `TestAMaxRetriesParkKeepsAHeldCallsTimeout` (`runtime/held_park_test.go`) |
| H9 | P, fault park longer than the call's timeout | answers refused while parked; at the unpark the next turn times the call out | by design for the refusal (the listing keeps the call, `usecase/list_calls.go:17-24`); the timeout after the unpark is not discussed anywhere | refusal: `TestPostMessage_AnswerToAParkedActorsCall`; the unpark's timeout: no test |
| H10 | P, resumable park, the wake already due | the answer lifts the park and loses to the wake (H3) | no | no test |
| H11 | O: a `ws_` call to a workspace that is closing or closed | the op is bounced; the bounce settles nothing; the agent waits 10 min | no | no test |
| H12 | O: a remote workspace closes with process waits | unanswered; 10 min | no | no test |
| H13 | O: the provider lost the workspace whole | unanswered; 10 min | no; open (`docs/tasks.md:276`, and the P1 rows of 2026-11-11, item 4) | `TestAHeldNoticeOfADeletedWorkspaceIsNotFound` covers the notice's code only |
| H14 | n1: a remote process wait across a node restart | not watched until the workspace's next reply; ends at 10 min | no; open (`docs/tasks.md`, P1 rows of 2026-11-11, item 1) | no test |
| H15 | the coding module's answer has no message id | fixed by H1's (2026-11-14): every answer through the door lands under the call's own id, so a workspace step that posts again on its re-run makes a repeat (202, the stored message), never a second answer | yes | the door's repeat cases (H1) |
| H16 | connections: a callback's answer refused (the actor parked, closing, its session closed) | the wait was already taken, so the answer is never retried; the call times out after an unpark though the connection stands. A wait whose call settled another way stays until the sweep (every 5 min) or the next callback, which is refused and logged | no | `TestTheCallbackAnswersTheCallsWaiting` counts a refused answer as unanswered (with a fake host); none through the real host |
| H17 | connections: the wait row expires an hour after `credentials.For`, the call an hour after `requestHolds` | a callback in between finds no wait; the call times out | no; the gap is the rest of the holding turn's calls | no test |
| H18 | X: the holder closes with calls held | no `call_settled`; clients shown `call_waiting` never see it settled; `ListCalls` hides it, the post refuses | no | no test |
| H19 | the session overview's `needs_me` (`view/overview`, a participant route) | `may_answer` is `Caller.MayAnswer` alone (`usecase/session_views.go:641`, `usecase/activity.go:173-189`), not the post's reach: a call held by a subagent, which is internal (only a relay's child is exposed, `loop/subagents.go:494-498`), unaddressed or addressed to a participant, is shown to that participant with `may_answer: true`, and the post refuses it as internal (`usecase/post_message.go:100-105`). The participant read filter keeps arguments by the same rule (`domain/participant_reads.go:110-130`). Read; the visibility of the subagent to the participant was read from `ReadFilter` (`domain/participant_reads.go:30-57`), not run | no | no test; `TestACallIsListedExactlyWhereItsAnswerIsAccepted` covers roots only, through `ListCalls` |
| H20 | the edge's scopes: the listing needs `sessions:read`, the answer `sessions:write` | an audience whose configured row lacks `sessions:write` (an operator audience among them) is listed calls it cannot answer. The defaults give every audience both (`auth/scopes.go:30-38`) | by the defaults only | no test: the table test calls the use cases, not the edge |
| H21 | a call addressed to a participant, or a client call, held by an internal actor (a subagent) | only an operator or a service can answer it (`usecase/post_message.go:100-105`); its addressee never can, and nothing tells the subagent's author | not determined whether intended (§9) | no test |
| H22 | P, listed but refused | by decision (2026-11-12): a park passes, the call stays visible | yes, by design | `TestACallIsListedExactlyWhereItsAnswerIsAccepted`, parked half |
| H23 | a connection hold answered by its addressee through the answer route with any `result` | the tool runs again without a credential and holds again: a new call id, a new wait | harmless loop, the person's doing | no test |
| H24 | a step that consumes a wake and withdraws it in one commit | consumption first, then the withdrawal skips it, in all three stores | yes | no coordtest scenario consumes and withdraws one message in one commit |
| H25 | a resumed epoch, a record held, no resolving message in the batch and no decision journaled: a turn that passed (or would have) crashed with a marker step (`runtime/turn.go` `marker`), so the epoch has a step | fixed: `answerHeld` takes the crash branch only when the resumed epoch's steps journal a decision of a call of the record (`domain.DecidedCalls`); with none, the turn reads the record as on any turn (it passes, the call still held). Before, the branch was taken on `!fromBatch` alone: an approval never answered was treated as approved, so the resume rule re-ran a read-only or idempotent tool that needs approval without asking, read "outcome unknown" for a mutative one, and cleared the record. The fixtures of `TestACrashWhileRunningAnApprovedCallResumesLikeAnyCrash` and `TestACrashInTheAnsweringTurnReadsTheWaitedMessagesOnce` now commit the crashed checkpoint with its notes, as the runtime commits it; their assertions are unchanged. No other caller infers a decision from a batch without an answer: the other readers of `resumeSteps` (`recoverSpawns`, `intakeChildEvents`, `intakeJoinPasses`, `journaledReply`, the history and fork walks) read it as "this turn resumes one" or for its journal, and the SDK's resumed messages are marked and filtered (`script/actor.go`, `sdk/src/runtime.ts`) | yes | `TestAnApprovalNobodyGaveIsNotTakenAsGivenAfterACrash` (`loop/held_crash_test.go`) |
| H26 | P after K: a park for good once the record was decided (the resume rule's `parked_resume` for an approved call in flight whose tool says `interrupted: park`, or a max-retries park of a turn resumed after the decision) | fixed by reading, the park unchanged: a park never touches the state, so the decided record stays in it, its wake withdrawn, its decision behind the park's final step. The loop and the door now read the decision from the steps since the calls were held (`domain.StepsSinceHeld`: the actor's ledger back from its head to the step whose notes request a call of the record, the `approval_requested` or `call_requested` note the holding step commits with the record; then `domain.DecidedCalls`), not from the steps since the last final one. The read is bounded by the hold (its passes, its crash markers, its parks; nothing before it), and costs nothing with no call held. The first turn after the unpark treats a call so found as the crash branch does: an answer in its batch is stale; the record is cleared and the call goes to the resume rule. A call whose tool says park finds its own park on the ledger since its step (`domain.ParkedOnResume`) and reads "outcome unknown" with a note, as a mutative one does: the record cleared and the model handed the turn. (Until 2026-11-13 it parked again, the model not called, the record left as it was, and every unpark parked again; and every destructive tool parked, there being no setting.) It is never asked again and never run on a fresh approval, and the turn never passes on the stale record. The door refuses a fresh answer as for H5. Before, after an unpark a new approval was accepted and ran the destructive call a second time, and with nobody answering the agent passed every turn. Left: the runtime's park (`heldMessagesKept`) still reads only the resumed epoch's steps, so it may keep an answer for a call decided behind an earlier park; the loop then drops it as stale | yes | `TestADecisionBehindAParkIsStillRead` (a new approval, nobody answering; destructive `parked_resume`, mutative max-retries; `loop/held_crash_test.go`), `TestPostMessage_AnApprovalAfterAParkOfADecidedCallIsRefused`, `TestPostMessage_TheDoorReadsNoFurtherBackThanTheHold` (`usecase/held_door_test.go`) |
| H27 | P, kept (a max-retries park, not the resume rule's: the interrupted setting does not reach it, and its unpark is not read as a word on any call): an answer that itself makes the answering turn crash (a hook that shapes it throws on that result) | since H8's fix the park keeps it pending, so the turn after each unpark takes it again, crashes again, and after `max_retries` resumes parks again, keeping it again. An operator sees the actor parked `max_retries` each time (its park event and `error` outbox entry carry the crash's error; `turn_crashed` rows name the batch with the answer's seq), the call still listed as waiting, and answers to it refused `conflict.parked`. What they can do: fix the bundle and unpark (the kept answer then settles the call); or terminate the actor; there is no operation that drops one pending message, and the call's timeout wake, if it is also pending and due first, settles the call on the next unpark instead | by design (an accepted answer is not dropped silently); no operator verb to discard the answer | none |
| H28 | a replay's feed (`usecase.FeedReplay`, the quality host's `Feed`) of an origin whose call took two answers | the feed inserts the origin's inputs into the fork as they happened, past the door (`usecase/replay_session.go` `FeedReplay`): a second answer the origin's door took (before H1's fix) or refused (after it, so it is not an input) is replayed as it was. An answer to a held call goes in under the fork's own call's answer id (`usecase.CallAnswerID`, from the record the fork's state holds), as the door writes one (built 2026-11-21, the coordinator's word): a person answering the fork's call after it is the door's repeat or refusal, never a second message, and one that landed between the feed's read and its insert stops the feed with the call and the answerer named | for the holder, yes; a person answering a fork, yes | `TestFeedReplay_AnAnswerIsFedUnderTheForksCallAnswerID`, `TestFeedReplay_AForksCallAnsweredByAnotherStopsTheFeed` |

The two windows that could do harm beyond a wasted answer were H6 (a second run of an approved call) and H8 (a call that
never times out); H25, found while fixing H6, was a third (an approval never given, taken as given after a crash). H3, H4 and H10 tell an answerer "accepted" for an answer that never counts. H11 to H14 and H21 are
calls nobody will answer, settled by a timeout up to an hour later.

## 7. The five known defects, read off the tables

1. **A call's timeout still firing after the call was answered.** The cell was A → C: the step that took the answer
   left the wake pending, and it came due into an empty step later (fifteen on one coding task). WD (merge
   `3b1a57c6`: `0d648259` the kernel's `Step.Withdraw`, `5b95acf2` the loop) made a withdrawal the fifth thing a step
   commits; the loop withdraws a call's wake with the step that records its answer in a pass
   (`loop/held.go:169`) or decides it (`:199-200`, `:259`), and a crashed answering turn withdraws them again
   (`:141`). Joins got the same (`loop/subagents.go:1523-1527`). The same shape elsewhere: a `connections_wait` row is
   not withdrawn when its call settles another way (H16), harmless since its answer is refused; the holder's close
   drains its wakes rather than withdrawing them, which is the same outcome. A different shape of the same promise is
   open: a timeout recorded in a pass leaves the call listed and answerable (H4).
2. **A join on children named by name never completing.** The join's cell "a report prunes the join" never matched:
   the join kept the names, the reports came by id, and the join ran beside the spawns that named them. D8, 1
   (`4b4d6bd0`) resolves each child once, at the join, and runs `send`, `join` and `close` after a response's spawns
   (`loop/calls.go:345-351`). The held calls do the same resolution at the hold: a per-argument client call resolves
   its participant to an id (`loop/held.go:456-471`), and a `ws_` call's correlation is the workspace's id
   (`module/coding/tools.go:306`). I found no held call that keeps a name where an answer brings an id.
3. **An agent waiting on a workspace that never reports.** A join (not a held call) on a workspace: its cell "a
   report prunes the join" could not occur, since a workspace never reports. D8, 2 (`70c13be3`) gave a definition
   `Reports()` and skips such children (`loop/subagents.go:863-869`). The same shape, a wait on an actor that will
   never answer, remains for held calls: a `ws_` call to a closing or closed workspace (H11), a remote close (H12), a
   lost workspace (H13), a restart (H14), and a call its addressee cannot reach (H21). Each ends only at its timeout.
4. **Calls left held when the actor that serves them was gone.** This is state O. I did not find the commit that
   fixed it, nor a backlog row closing it (§9). What the code does today: the holder's own close clears its record
   (`script/actor.go:192-197`, the defect pass's "a closed agent asks nobody anything"); a local workspace's close
   answers its agents' held process waits (`module/coding/host/host.go:571-605`, `open.go:245-269`, since `500e9daf`);
   nothing else settles a call whose server is gone. The bounce of the op is the fact that would let the agent settle
   it, and the loop does not read it as one (`domain/held.go:382-388`).
5. **A listing of waiting calls that disagreed with who may answer them, in 37 of 112 combinations.** The cell was
   "listed to someone whose answer is refused, or hidden from someone whose answer is accepted": `ListCalls` asked
   only the post grant, so an operator with no seat was listed nothing and a service was listed an internal actor's
   calls. S14 (`d63d4556`) has the listing ask `answerReaches` before `MayAnswer`, and the table test (8 callers × 2
   actors × 7 calls) holds them together. The same shape remains where the fix did not reach: the session overview's
   `needs_me` and the participant read filter (H19), the edge's scopes (H20), and every window where the listing and
   the door both say "waiting" for a call whose answer is already taken (H2, H4, H5).

## 8. What a failure dump or the Activity view cannot show

`arbortest`'s `WaitDump` prints each actor's status, epoch and lease, and every pending message with its kind, sender,
due time and whether the store calls it due (`arbortest/waitdump.go:31-84`). The Activity view tells a hold and its
answer as one act from the ledger's events (`usecase/session_activity.go:689-760`), and a withdrawal as a lesser fact
(`:910-919`). Neither shows, today:

- **The record itself.** No dump prints `AgentState.Held`: which calls the actor holds, their `ExpiresAt`, their
  `Wake` ids, their addressees. A pending `wake` in the dump does not say which call it times out.
- **Answers recorded by a pass.** `HoldState.Answers` is state only. The ledger has the consumed `client_event`, but
  the Activity view tells the call as waiting until the completing turn, and nothing says one of its answers is in
  hand.
- **Answers that lost.** A second answer, an answer that lost to its timeout, an answer dropped as stale: each is a
  consumed `client_event` and, for the stale one, an `approval.stale` log line (`loop/subagents.go:1619`,
  `script/effects.go:233-240`). No ledger row says "this answer was ignored", and `call_settled` does not name who
  settled the call.
- **Who was told what at the door.** A refused answer (`conflict.no_pending_call`, `auth.forbidden`,
  `conflict.parked`) leaves no row; only the inbox control's refusal is recorded at the door
  (`usecase/post_message.go:159-177`).
- **The modules' waits.** `coding_wait`, `coding_approval` and `connections_wait` are in their modules' stores; neither
  the dump nor the view reads them. The coding module's `{answered: false}` is in the workspace's recorded call
  result only; the connections callback's unanswered count is a log line (`module/connections/flow.go:342-346`).
- **The server's state beside the call.** Neither says that a `ws_` call's workspace is closed, closing or lost, or
  that the op came back bounced, beside the call that waits on it.
- **The crash branch.** That a completing turn resumed through the crash branch (`approval.resumed` audit,
  `loop/held.go:142`) is a log line, and so is the `approval.stale` audit of an answer it dropped. (Before H6 was
  fixed, a re-decision after a crash showed as a second `approval_granted` event and a second `call_settled`, with
  nothing marking it as a repeat.)
- **The node's in-memory remote watch** (`module/coding/remotews.go`), which decides whether a remote wait is ever
  noticed.

To diagnose a call stuck or settled twice, one needs the record with its wake ids beside the pending messages, every
answer that reached the holder with what became of it (taken, recorded, ignored, stale), the door's refusals, and the
module's own rows for the call.

## 9. What could not be determined by reading

1. Which commit fixed "calls left held when the actor that serves them was gone"? I searched the log for held, answer,
   close, gone and served, and found only the local close's process waits (`500e9daf`). Is that the fix meant, or is
   the defect the holder's close clearing its record (`script/actor.go:192-197`)?
2. Should an answer be refused once the call's `ExpiresAt` has passed, or once the call is recorded in a pass or
   decided? Today the door reads the committed state only, so H1 to H5 and H10 are accepted. Is "accepted" meant to
   mean "will settle the call"?
3. Is the crash branch's condition (`!fromBatch && len(resumeSteps) > 0`, `loop/held.go:131`) meant to hold when the
   resumed batch carries a second answer? H6 says it does not; should the decision be read from the resumed epoch's
   journal instead of from the batch? (Answered by the H6 fix: a journaled decision takes the branch whatever the
   batch holds. Its `!fromBatch` half is gone too, H25.)
4. Is a call addressed to a participant, or a client call, legitimate on an internal actor (a subagent)? If so, should
   the post let its addressee answer it, as an operator may (H21)?
5. Should the bounce of a `ws_` op settle the call that sent it (H11), and should a remote close answer its waits as a
   local close does (H12)?
6. Should the holder's close emit `call_settled` for each call it clears (H18), and with what `settled`?
7. When the max-retries park consumes a batch carrying an answer or a timeout wake (H8), is the answer meant to be
   lost? Should the park keep held-call messages unconsumed, as it does a retry wake (`runtime/turn.go:1869-1879`)?
   (Answered by the H8 fix: it keeps them, for calls still held and undecided. If the answer is what makes the turn
   crash, the turn after the unpark crashes on it again and parks again, keeping it again.)
8. The coding module's `answer` returns a Go error for any refusal but `no_pending_call` (`module/coding/methods.go:217`).
   What the workspace's turn does with that error (a crash, a retry, a park of the workspace) was not traced.
9. Is the session overview's `needs_me` meant to list only what the reader may answer, or everything waiting with a
   flag (H19)? It lists everything; the flag disagrees with the door for internal actors.
10. A resumed external hold that the resume rule re-runs (`loop/resume.go:85-96`) draws a new token. Does the work the
    crashed epoch started, holding the old token, ever reach the call? I read that it cannot (the old hash never
    committed), and did not find whether that is stated.
11. What a fork's held call's `ExpiresAt` means against a fork's advanced clock (`Sessions.AdvanceClock`) was not
    worked out.
12. A connection hold whose holding step is lost (c1): the resume rule re-runs the tool only if its `interrupted`
    is replay (by default, read-only or idempotent); otherwise the call reads "outcome unknown" (or is asked, or
    parks) and its `connections_wait` row is left to expire. Whether a non-idempotent HTTP call should hold again
    was not determined.
13. Whether any schedule (`domain/schedule.go:255`) ever posts a `call_answer` was not traced.
