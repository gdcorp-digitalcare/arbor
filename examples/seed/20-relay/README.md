# 20 relay

A lobby where two customers and the staff talk, and where each message
decides who reads it. It builds on `11-participants` (two roles in one
conversation) and on `17-router` (a peer edge between roots).

The `lobby` is a relay (docs/model.md §3.6 "The relay"): an actor whose
receive Arbor ships, as it ships the agent's loop. It re-emits each message
it receives to the audience that message calls for, and the kinds it takes
are declared with their audiences:

```ts
relay('lobby', {
  roles: ['customer', 'employee'],
  messages: {
    text: {},                                  // for everyone
    note: { for: { role: 'employee' } },       // the staff see it, the customers do not
    whisper: { for: { participant: 'to' } },   // the body's `to` names the one reader
  },
  readers: [coach],
  writers: [coach],
});
```

A participant posts a message of a kind as a user message whose payload
names it: `{ "kind": "note", "text": "…" }` (no `kind` is the first declared,
`text`). The lobby re-emits it as an outbox entry of that kind, its body the
message plus `from` (who said it) and `message_id` and `message_pos` (the
post it was), so a client can thread on it and drop the duplicate of its own
post. The post itself is read by its poster alone: everyone else reads the
re-emission, under its audience, so a note never reaches a customer by way
of the post.

The `coach` agent is a reader and a writer. As a reader it hears every
entry the lobby re-emits (a wiretap onto the lobby, made by the bundle),
and one model call folds what it heard into a one-line running summary in
its state. As a writer it may send into the lobby (a peer edge, made by the
bundle): when its line begins "NOTE: ", it sends the rest as a `note`, which
the lobby re-emits to the staff. The coach never hears its own note back.
It answers its line as its reply too: the coach is no exposed root, so its
reply reaches no participant (its own outbox, which the ledger keeps); the
staff read its words through the lobby.

The `desk` agent opens a breakout when an employee asks: `/breakout` (with
the first customer) or `/breakout p2`. The breakout is a relay the desk
spawns; a spawned relay is exposed, so the roles it declares post to it and
an entry it re-emits for everyone reaches every participant who reads the
desk. Its boot input names its two members, its `admit` hook drops anyone
else's messages, and its `audience` hook answers the members as a list:

```ts
audience: (ctx) => ctx.state.members.map((participant) => ({ participant })),
```

An outbox entry has one audience, so a list re-emits each message once per
member, each entry for that member, with the same body, `from` and
`message_id` (a reader counts entries, not messages). The member who said
it gets no entry: their own post is how they read it. So the customer reads
the employee's words, the employee the customer's, and the other customer,
who reads the desk, reads nothing of the breakout. On the employee's
`/done` the desk closes it, and the breakout's `summary` hook reports
`{ messages, members }` to the desk, whose `report` hook keeps it in its
state as `last_breakout`.

Try it: open a session at the `lobby` root as a customer and post
`{ "kind": "text", "text": "I was charged twice and I want my money back!" }`;
join as an employee and read the lobby: the coach's note is there, and the
customer's read has no note. Post `{ "kind": "whisper", "text": "we are on
it", "to": "<the customer's participant id>" }` as the employee. Then post
`/breakout` to the desk, write to the breakout's id as the customer and the
employee (the other customer's read has none of it), and post `/done`.

Where to look:

- **The outbox**: the lobby's `text`, `note` and `whisper` entries, each with
  its audience (`for`: none, `role:employee`, `participant:<id>`) and its
  body's `from` and `message_id`. Each participant's outbox read holds only
  what its audience admits, and only its own `posted` entries. The
  breakout's entries are `participant:<id>` each, one per member a message
  reached.
- **The coach's state**: `summary`, its last line. Its ledger has the lobby's
  entries delivered to it (`via` its wiretap) and the `note` it sent.
- **The agents list**: the lobby and the breakout say `relay`; `arbor
  session get` prints a `relay:` line for each, and the desk's view of its
  children marks the breakout `(relay)`.
- **The desk's state**: `last_breakout`, the breakout's summary, after `/done`.
