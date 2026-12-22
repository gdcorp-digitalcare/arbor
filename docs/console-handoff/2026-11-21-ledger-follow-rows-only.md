# 2026-11-21: a ledger follow sends rows alone

For `ui`, `cli` and any reader of `GET /v1/apps/{app}/sessions/{id}/ledger?follow=true`. The console does not follow `/ledger`, so nothing in
`web/` changes; this is for anyone who does.

**Removed.** The follow's `step` frame (`event: step`). Each step was sent twice, in its `step` row's `ledger` frame and again as a `step`
frame just before it. The frame carried nothing the row did not, and it is why a follow needed a rule about frame order and a repeat after a
reconnect. No alias is kept.

**How to read a step now.** From its row: a `ledger` frame whose `entry` is `"step"` carries the committed step as its `step` field
(`agent_id`, `epoch`, `step`, `pos`, `entries`, `processed`, `meter`, `cost`, `digest`, `final`, `notes`, `acted_for`, `committed_at`), the
same body the `step` frame had, with `pos` equal to the row's `pos` (the frame's `id`). The rest of the stream is unchanged: `session`,
`agent`, `ledger`, `delta`, `tool_progress`.

**The cursor rule is simpler.** A `ledger` frame's `id` is the cursor; resume with `after=<id>`. Every row after it is sent, every step once:
a reader no longer drops a repeated step by `pos`.

**Readers changed in the same change.** `arbor admin session watch` prints a step from its row, in the line it printed before (`✎ <actor> step
<epoch>.<step> final|checkpoint: …`); `--json` prints the frames as they arrive, so a `{"event":"step"}` line is gone and the step is in the
`ledger` line's `data.step`. `@arbor/client` 0.2.4: `followLedger()` no longer yields `{ type: 'step' }` frames (the `LedgerFrame` type lost
that member); a step is `frame.entry.step` of a `ledger` frame whose `frame.entry.entry` is `"step"`.

The non-follow ledger read (`GET …/ledger`) is unchanged: its `steps[]` and each row's `step` are as they were.
