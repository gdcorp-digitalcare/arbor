# 2026-11-20: a call's answer says whether an operator or a service gave it

`GET /v1/apps/{app}/sessions/{id}/calls` (and every read of a stamped call answer) carries a new field on an answer: `by_privileged: true` when the answerer was an operator or a service (the class that may answer any hold). It is stamped by the node at the door from the resolved caller, never taken from the client, and omitted when false.

Why: an interrupted call (`interrupted: 'ask'`) approved to run again now carries the approval to the tool's handler (`ctx.approved`) only when `by_privileged` is set; any other answerer's yes carries nothing, and a handler that gates on `ctx.needsApproval` asks again for its own audience (`docs/held-calls.md` §2.3).

What the console may do: show who answered as an operator or service where it shows an answer; nothing needs to change for the field to be harmless.
