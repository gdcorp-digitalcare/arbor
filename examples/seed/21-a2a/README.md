# 21 a2a

A trip concierge an Agent2Agent client talks to (docs/2026-11-07-design-a2a.md). It
builds on `12-instances` (a root with an instance per key) and
`16-artifacts` (named documents).

An app is an A2A agent when it opts into the protocol's lifecycle, openly,
as a composition of two roots the `a2a()` builder wires:

```ts
const desk = a2a({ context: concierge, task: trip });
bundle({ roots: [...desk.roots], session: { roles, exposed: [...desk.exposed] }, ... });
```

- The `concierge` is the context agent: one per conversation (the A2A
  `contextId` is the session). It hears every task's start and transition as
  a `task_event` message over a peer edge the bundle adds, and keeps a log of
  them in its state. Its `describe` is the agent card's name, description and
  skill.
- The `trip` is the task actor: a root instanced by a key (`instance:
  'key'`), one instance per task, opened by the edge with the message that
  starts the task; its actor id is the task's id. `.a2aTask()` wraps its
  receive in the task behavior: the boot is `submitted`, the first post moves
  it to `working`, and the task moves only through `ctx.task`. The trip asks
  one question (`needInput`, `input-required`), and on the answer completes
  with an itinerary it stores as an artifact of the artifacts module
  (`complete([{ kind: 'itinerary', ... }])`), so the protocol's artifact is
  a real artifact a participant also reads through the artifacts routes. A
  request that names a submarine or the moon is rejected in its first step
  (`rejected`). A cancel is honoured (`canceled`). Neither root calls a model.

Every transition is an `a2a.status` entry on the task's stream and every
artifact an `a2a.artifact` entry; the task shows its state under
`arbor.a2a.task` in its projection (the console's actor view), and closes at
a terminal state.

## Try it

Seed it, then give the app an ingress of kind `a2a` (the draft's
`ingresses`, kind `a2a`, target `latest`), and point an A2A client at the
card:

    GET /v1/apps/seed-a2a/ingress/<name>/roots/concierge/agent-card.json

`SendMessage` with "Book me a trip to Lisbon" answers a task that is
`input-required` with the question; `SendMessage` with the task's id and
"next Friday" completes it with the itinerary.
