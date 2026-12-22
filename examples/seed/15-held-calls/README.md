# 15 held calls

Builds on `11-participants` (a customer and an invited staff in one
conversation; here a `friend` of the customer may join too). A tool call's
outcome is a status: it completes, or it is **held**, waiting on a person's
approval, on the client, or on external work (docs/model.md §3.1 "Held calls"). Each kind
is one tool:

- `refund` asks for approval only when it needs one: under $100 it just runs;
  over $100 its handler returns `ctx.needsApproval(reason)`. On approve the
  handler runs again with `ctx.approved` set. The approval names no addressee,
  and this app declares participants, so it is the **operators'** (an
  employee or a service identity; since 2026-10-04, docs/model.md §3.1 "Held calls",
  the approval row): the customer sees that the refund waits, and for
  whom, but not its arguments, and may not approve it. A tool names someone
  else with `needsApproval: { to: { role: 'staff' } }` or
  `ctx.needsApproval(reason, { to: { role: 'staff' } })`.
- `pick_delivery_slot` is a client tool (`clientTool({...})`): the platform
  never runs it. The call goes to the customer who asked, and their answer
  is the call's result. After ten minutes it fails with a timeout the model
  reads.
- `start_export` starts a job and returns `ctx.pending({ correlation })`: the
  call waits until a service identity completes it (or whoever holds the
  call's `ctx.completionToken()`, which a real tool hands to its job).

The front agent also has a wake batch (`batch: { count: 2, within: '5s' }`):
customer messages are gathered for a moment, but an answer to a held call
wakes the agent at once.

Try, as the customer:

- "Please refund order 7, it was $40" — refunded at once.
- "Please refund order 8, it was $250" — the session waits: an operator's
  Chat tab shows a waiting-call card ("waiting on approval", the tool's
  reason as its prompt) with Approve / Deny; the customer's shows that it
  waits on the operators.
- "Please deliver order 9 on friday" — a card with a small form from the
  tool's parameters and "Send result".
- "Please export my orders" — a card with the job's correlation and Complete /
  Fail, for an operator.

Every held call is announced by one `call_waiting` outbox signal and answered
with one route:

    curl -X POST $ARBOR/v1/apps/$APP/sessions/$SESSION/agents/$AGENT/calls/$CALL_ID \
      -H "Authorization: Bearer $TOKEN" -d '{"approved": true}'          # approval
    curl ... -d '{"result": {"slot": "fri-09"}}'                          # client, external
    curl ... -d '{"error": "no slot fits"}'                               # client, external

(`$APP` is `seed-held-calls`: a session's routes are under its app.)

`GET /v1/apps/$APP/sessions/$SESSION/calls` lists what waits on the caller. The
Ledger shows `approval_requested` / `approval_granted` for the refund and
`call_requested` / `call_answered` / `call_timed_out` for the other two.
