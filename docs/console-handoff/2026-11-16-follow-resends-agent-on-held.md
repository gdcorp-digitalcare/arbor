# 2026-11-16: The follow resends an agent's frame when what it holds changes (console ask S20)

The ledger follow (`GET …/ledger?follow=true`) now sends an actor's `agent` frame again when its `held` list changes: a
call held, a call taken out of the state when its answer is consumed, an approval marked interrupted. Before, a step
that only held or released a call (no new epoch, lease holder or turn count) sent no frame. The frame is the same
body as before; no field is added. The test is `TestReadLedgerFollowResendsAnAgentWhenWhatItHoldsChanges`.

## What the follow carries for a running turn

Nothing is committed between a turn's steps, so between steps the follow carries only these, and none says a row moved:

- `delta` and `tool_progress` frames, for an actor with an HTTP-exposed module only (`domain.IsExposed`): streamed
  model text and a tool's progress, from the moment the stream opened, never replayed. They are not in the ledger and
  carry no position; they say a turn is live, never that a shown row changed. Other actors send none.
- `agent` frames, which come from the actors' rows and are read each poll. They move at a claim (epoch, lease holder),
  at a step (phase, task status, held, retry, park) and at the end of a turn (turn count, status). `receiving` and the
  lease's expiry are not compared, so a lapsing lease sends nothing.
- `ping` comments.

At each committed step the follow sends, in this order: an `agent` frame if the agent changed, then the step's `step`
frame, then a `ledger` frame (id = its position) for each of its rows. A `session` frame comes only on a status change
or a participant joining, leaving or being identified.

## What the page does, per case

On any `ledger`, `step` or `agent` frame, read forward: `?after=<last newer.after>&state=<last newer.state>`, at most
once a second, and apply the body as the 2026-11-14 entry says. Do not re-read open rows on a timer for these cases.

1. A busy period (activity) grew. It grows only by committed rows, so a `ledger` frame arrives with the step. The
   forward read resends the activity (whole, by `id`). Between steps it does not grow; the page may tick its length
   locally from `started_at` while the actor's `receiving` is true, and the next step's read corrects it.
2. An open call (held or running) closed. A running tool call closes in a committed step (its result row): `ledger`
   frames, and the forward read resends the row and the activity holding the call. A held call closes the same way
   when its answer is consumed: the step's `agent` frame comes with `held` without it (new with this change), then the
   rows. The state print moves with it, so the read resends the rows and activities naming a call no row had
   resolved.
3. A hold was answered. The answer is a message, so its row arrives as a `ledger` frame first: the forward read
   shows the answer and, through the state, the need as `answered` (S24) while the call is still held. When the
   agent's turn takes the answer, the step that does it sends the `agent` frame (held without the call) and its rows.
   Read forward on each.

Not signalled: a tool that is running between steps does not tell a non-exposed actor's page anything; the open call
shows as open until its step commits, with no frame in between. The lease lapsing on a node that died sends no
`agent` frame until the next claim; the forward read's state print does see a lapsed claim, but only when a read is
made. The smallest thing that would signal both: an `agent` frame when `receiving` flips (compare it in
`agentChanged`, one line, no store change; it flips at the poll that notices, not at the instant of expiry). Not built.

2026-11-16: the "not signalled" part above is built: see `2026-11-16-follow-resends-agent-on-receiving.md`.
