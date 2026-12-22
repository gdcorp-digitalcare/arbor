# 19 typed reply

A support desk whose agent answers with data, not prose, and closes itself
to the customer when a person must take the ticket over. It builds on a
one-agent chat, on `11-participants` (two roles) and on `17-router` (a peer
edge from a root to a plain actor).

The `desk` agent reads a customer's message and replies with one JSON
object: a `category` (billing, bug, account or other), an `urgency` (low,
normal or high), a one-sentence `summary` and `needs_human`. The object's
shape is declared once, as a JSON Schema with an enum and a required list:

```ts
agent('desk', { instructions: '…' }).reply<Triage>(triage, { retries: 2 })
```

Arbor holds the model to it. Every model call of the desk's turn asks for
the schema (on a chat-API model the schema goes out in the instructions; on
the responses and anthropic APIs it is the API's own structured output, and
`app.model.structured` in the settings chooses either way). The final reply
is read as JSON, from the whole text, a fenced block or the object in the
prose around it, and checked against the schema. A reply that does not
match is asked for again, with a note naming each problem, at most twice;
past that the turn fails with `model.invalid_reply` and the agent parks.

The `afterTurn` hook reads the checked value (`result.value`, typed as
`Triage`) and sends it to `queues`, a plain actor that counts tickets per
category and emits a `handoff` entry for one that needs a person. Because
the value has passed the schema, the actor never meets a sixth category or
a missing field: the type is the contract between the model and the code
that acts on what it said.

A ticket that needs a person also closes the desk to the customer while
the session stays open (docs/model.md §2.2 "The inbox control"). The hook
calls `ctx.refuse(['customer'], { reason, message })` once the ticket is on
its way: the queue's handoff goes on, an employee who joins the session can
still write to the desk, and the customer's next message comes back
`conflict.inbox_refused` with the desk's message as its reason. Nothing of
it is stored. An employee who has taken the ticket over posts `/reopen`: the
desk's `beforeTurn` calls `ctx.accept(['customer'])` and answers with no
model call, and the customer is heard again. An operator can do the same
from outside with `arbor admin session inbox --session <id> --agent <desk>
--accept`.

Try it: open a session at the `desk` root as a customer and post "I was
charged twice for my renewal and I want my money back!", then post again;
join as an employee and post `/reopen`.

Where to look:

- **The outbox**: one `reply` entry, `{ "text": "{…}", "value": { "category":
  "billing", … } }`. `text` is the JSON as the model wrote it; `value` is
  what a client or a parent reads. Nothing streams: the reply arrives whole
  with the step that commits it.
- **The queues actor**: its state counts the ticket under `billing`, and its
  outbox has a `handoff` entry with the category, urgency and summary.
- **The desk's inbox control**: an `inbox` entry on the ledger (`refuse:
  ["customer"]`, `by: "self"`) when the desk closes, another (`refuse: []`)
  when it reopens; the session read shows the desk's `inbox` beside its
  status, and `arbor session get` prints it.
- **Exchange drawer** (the desk's model call): the request's `format` is
  `json_schema` with the schema beside it; a prompted call's instructions end
  with the schema. A reply that broke the schema stays in the journal as the
  model wrote it, and the next call's window carries the note.
- **The node's log** (Diagnostics): a broken reply is a `loop audit` line
  with the event `reply.invalid`, its attempt and its count of problems, and
  the turn's span counts them (`reply.invalid`). A turn that ran out of
  retries parks the agent: an `error` entry with the reason `invalid_reply`
  that names `model.invalid_reply` and each problem.
