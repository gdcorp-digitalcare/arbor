# 02 state and a recorded call

Adds state, a recorded model call and a var to the echo actor. (The directory
keeps its old name, `02-hooks`: hooks are an agent's, and seed 03 is the first
agent.)

- **State.** `actor('front', { state: { turns: 0 } })` is the state a new
  actor starts with; `receive` changes `ctx.state` and whatever it holds when
  receive returns is committed with the step. The next batch starts from it,
  on whichever node claims the actor.
- **A var with a default.** Type `ping`: the reply is `pong` and no model is
  called. The reply is a var, `PING_REPLY`, declared with a default (`{ type:
  'string', default: 'pong' }`): the bundle runs on its default, and settings
  may override it (`vars: { PING_REPLY: 'pong!' }` in the Settings tab, then
  publish a revision) without a release. A var declared without a default is
  required: the app cannot publish a revision or open a session until
  settings set it.
- **A recorded call.** Ask a real question: the actor asks the model once
  with `ctx.call('answer:<message id>', () => ctx.llm.text(...))`. The call's
  result is committed as a step of its own before the actor goes on, so if
  the node dies after it, the next claim runs `receive` again over the same
  batch and `ctx.call` returns the recorded answer without asking the model
  again.

Every message also emits a `turn_done` entry on the actor's outbox (`model`:
whether the model was asked; `chars`: the reply's length), next to the reply.
Press "Terminate session": the actor receives the `terminate` message in its
last batch and logs how many turns it took.

In the Ledger, the `ping` step has no model exchange; the question's turn has
two steps, the recorded call (its entries hold the answer) and the step that
replies. The Logs tab has the `turn done` and `front closing` lines.
