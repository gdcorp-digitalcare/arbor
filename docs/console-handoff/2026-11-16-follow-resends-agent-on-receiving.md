# 2026-11-16: The follow resends an agent's frame when `receiving` flips

The ledger follow (`GET …/ledger?follow=true`) now sends an actor's `agent` frame again when its `receiving` field
changes. The frame is the same body as before; no field is added. It builds the case the 2026-11-16 entry
(`follow-resends-agent-on-held`) listed as not signalled. The test is
`TestReadLedgerFollowResendsAnAgentWhenReceivingFlips`.

## When `receiving` flips

`receiving` is true while the actor's claim is live and its epoch has not committed a final step
(`domain.Receiving`). It is read each poll against the node's clock, so it changes with no commit:

- true: a claim is taken (before any step commits; the epoch and lease holder move with it).
- false: the lease is released, or the clock passes the lease's expiry. A lease that lapses on a node that died now
  sends the frame; before, nothing came until the next claim.
- A step inside a live lease changes nothing here; the frames are as before.

The frame arrives at the poll that notices (`?poll=`, 250 ms by default), not at the instant of expiry.

## What the page does

Nothing new: read forward as on any `agent` frame (`?after=<last newer.after>&state=<last newer.state>`, at most once a
second). A page that ticks a busy period's length from `started_at` while `receiving` is true may stop ticking when a
frame says `receiving` is false, and start again on one that says true; the next step's forward read corrects the
length.
