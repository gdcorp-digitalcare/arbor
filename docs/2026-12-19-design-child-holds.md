# A child's held approval, answered by its parent

Type: design. Status: approved by the owner (2026-12-19, "Yes on the A2A push"), building. Option A of the v2 note; option B (a reviewer's verdict approves a push) is held.

## The problem

In seed 25 (the A2A coding agent) the foreman owns the A2A task and spawns a worker; the worker's `ws_push` is held for approval. Two rules kept the client out of it: the edge moves a task to `input-required` only for a call held by the task actor itself (a2a design §4), and a held call is shown and answered only to a caller who can post to the holding actor or is addressed by the hold (`Caller.MayAnswer`). The worker is a child that is not exposed, so the client saw neither. An operator answered, and the task stayed `working`.

## The decision

A hold may be addressed to the actor's parent: `CallAddressee{Parent: true}` (`to: {parent: true}` on a guardrail rule or a tool's approval).

- **The parent is told.** In the step that holds it, the loop publishes one `child_event` `held` (`domain.ChildEventHeld`, `ChildEvent.Hold`: call id, tool, prompt, arguments, expiry), a fact of the child's own that its spawn binding delivers to the parent, as it does `parked` and `closed`. Only an approval addressed to `parent`, from an actor with a parent. A root's hold waits for the operators as before.
- **No participant answers it at the door.** `Caller.addressed` never matches a parent, so `MayAnswer` and `CheckCallAnswer` admit an operator or the service only, the floor every hold has. The client of the task cannot see or answer the child's hold; it sees what the foreman relays.
- **The parent answers through the relay.** `usecase.AnswerChildHold` is what the parent's code calls, through the host module `arbor:relay` (`relay.answer({ child, callId, approved, note?, decision? })` and a recorded read `relay.hold({ child, callId })`, its own module apart from `arbor:node`: a different authority, no node policy to grant, imports domain, script and usecase only, `TestTheRelayModuleImportsOnlyWhatItIsListed`). The answerer and the session are the activation's own, never options (an option naming either is refused). The use case refuses unless the child is in the answerer's session and its parent is the answerer (so no sibling, grandparent or the child itself), and the call is an approval the child holds, addressed to `parent` (a hold with no addressee is anyone's who may post, not the parent's). Then it posts the answer through the ordinary door, so the door's rules stand (one winner, decided, timed out).
- **The row says who decided, from the message.** The code names the message that carried the decision (`decision`, the id of a message in its batch), never the person. The use case reads the message and accepts it only if it is in this session, was posted to the parent, and carries a participant's speaker (stamped by the door from the authenticated poster); the answer is then posted as that participant, delegated by the relay (`domain.Delegated`, the same mechanism as a service answering for a person): `by` is the participant's subject, `posted_by` the relay. With no `decision` the relay answers as itself. No new field on any row.
- **The event carries no argument.** The `held` event (id, tool, expiry) travels the parent's stream, so outbound targets and A2A could read it; the call's prompt and arguments do not ride it. The parent reads them with `relay.hold`, a recorded read that is on no stream, and builds the client's question from that.
- **A hold is neither a report nor an end.** The `held` event satisfies no pending join, fails none, marks no child reported and wakes no join; the child's real report afterwards lands as usual.
- **An allow rule's `to` fills in, never overrides.** The tool's own declared addressee wins; an `approve` rule's still wins over it (the operators' policy).
- **The app's code is the authority.** What bundle code passes to `relay.answer` decides the child's call. Code that builds `approved` from a model's output lets the parent's model approve what its child asked a person about. Seed 25 passes the client's own message and nothing else.
- **The door honours the parent's mark, and only the use case sets it.** `AnswerInput.ByParent` is not on the wire (`json:"-"`); `PostMessageCmd.AsParent` is set by `AnswerChildHold` alone, and no route builds a command with it. `CheckCallAnswer` admits a hold addressed to the parent when `ByParent` equals the holder's `ParentID`, else an operator or the service as for any hold. The relay's identity is a service subject `holds-relay`, constructed in the root and used for nothing else; presenting that subject at the edge needs an `admin:write` token (the service audience is handed out by a service or an admin only), and a service may answer any hold already (the floor), so nothing is gained by it.
- **No model reaches it.** A host module is not a tool: a model's program has no `require`, and a tool of the loop never names the relay (`TestNoModelToolReachesTheChildHoldRelay` lists the only files that name it).

The foreman's code (`relayHolds()` in the SDK's a2a helpers) does the rest: on `child_event` `held` it calls `ctx.task.needInput(...)` with the call's tool and arguments (never the model's prose), the task moves to `input-required`; the client's `SendMessage` with the `taskId` is a post the foreman receives; it answers the child's hold and the task returns to `working`. A cancel while `input-required` denies the hold; a refusal fails the task with the client's reason.

## What is not decided here

- Who approves stays a person. A reviewer's verdict approving a push to `arbor/*` branches is option B: a foreman policy over this same relay, no further kernel change, and the owner's call.
- A hold addressed to an ancestor by definition (a grandchild's reaching the task root) is not built; `parent` is the addressee for now.

## Served shapes

`CallAddressee.parent` (settings: `guardrails.rules[].to.parent`), the activity view's `NeedAddressee.parent` ("its parent" in the words and the CLI), and the `child_event` `held` payload.
