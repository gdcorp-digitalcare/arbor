# 08 guarded

Adds a guarded tool to the watcher app. `refund` is a script tool declared
with `needsApproval: true`: when the model calls it, the turn pauses at the
call and nothing runs until a person approves or denies it. The seed's `settings.yaml` adds
a guardrail (`app.guardrails`), the operators' tool policy: a `warn` rule records every refund
call in the ledger with a reason, and `per_turn_cap` allows one refund per
turn. Rules can also `allow`, `block` (the model is told the call was refused),
`halt` (block and end the turn) or `approve` (require approval for a tool the
bundle did not mark).

Say "I'd like a refund for order 1042". The agent calls `refund` and the
session waits: the front agent shows "waiting on approval" in the Forest tab
and on the session's status badge.

In the Chat tab a waiting-call card shows the tool and its arguments, with an
optional note and Approve / Deny buttons. Approve and the call runs and the
agent tells the customer; deny and the model hears the refusal. Without the
UI, answer with the API:

    curl -X POST $ARBOR/v1/apps/$APP/sessions/$SESSION/agents/$AGENT/calls/$CALL_ID \
      -H "Authorization: Bearer $TOKEN" -d '{"approved": true, "note": "ok"}'

(`$APP` is `seed-guarded`: a session's routes are under its app.)

(`15-held-calls` shows the other two kinds of held call.) The Ledger shows the pause, the `guardrail_warn` event and the answer.
