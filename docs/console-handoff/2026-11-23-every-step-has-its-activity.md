# 2026-11-23: every step carries its activity note, arbor.activity

Every step a node commits now carries one more note, `arbor.activity` (`domain.NoteActivity`): which of its actor's
activities the step is in (an activity is the Activity view's unit, an actor's busy period), computed at the commit
and kept on the step. It is the step's own fact, served as such. Nothing else about a step changed.

| Where | What it looks like |
|---|---|
| a step's notes, in the raw ledger read (`GET /v1/apps/{app}/sessions/{id}/ledger`, a step's `notes`) | `{"type": "arbor.activity", "body": {"epoch": 3, "n": 2}}`, with `"open": true` while the activity is still open after the step; an inline actor's step (a workspace's, told inside the actor it serves): `{"type": "arbor.activity", "body": {"inline": true}}` |
| the body's fields | `epoch`: the epoch of the activity's first turn; `n`: its number among the actor's activities, from 1; `open`: present (true) while the activity is not over; `inline`: the actor is told inline and has no activity of its own |
| the activity's id | not in the note: it is `<actor id>:<epoch>`, the actor being the step's own (`domain.ActivityID`), the same id `view/activity` gives the activity |
| `view/ledger`'s rows | unchanged: a row's `notes` list (the note types) leaves `arbor.activity` out; the row's activity link (`activity`, `{id, key}`) stays as it is (a later change reads it off the note) |
| `testdata/views/ledger.operator.json` | the raw ledger fixture's steps carry the note |

What the console must honour: `arbor.activity` is on every step, so it is no fact chip of a step's own (as
`arbor.state` or `arbor.bound` may be); the console should not list it among a step's facts. A console that reads a
step's activity reads the row's `activity` link, or builds the id from the step's actor and the note's `epoch`.
