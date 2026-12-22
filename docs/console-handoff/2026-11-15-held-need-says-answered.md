# 2026-11-15: A held need says whether it is answered

Console ask S24. Each need that is a held call carries `state`: `waiting` while no answer to it has landed, `answered`
once one has (pending in the actor's inbox, recorded by a pass, or decided by the answering turn) and the call has not
yet left the actor's state. It is the reading `GET …/calls` makes (`usecase.CallAnswers`, one function for both), so the
two never disagree. A need that is not a held call (`failed`, `park`) has no `state`; webhook and schedule items are not
session needs and have none.

The need stays listed while answered; once the agent's turn takes the answer the call is out of the state and the need
is gone, as before. Offer nothing on an `answered` need; "answered, waiting for the agent" is the row's word.

Where it appears (`needs_me[]`, `needs[]` and `items.sessions[]` entries, the same `SessionNeed` body):
`view/overview` (session) `needs_me[]`; the actor view's `needs[]`; `view/sessions` rows' `needs_me[]`; the app's
`view/overview` `needs_me[]`; `views/home` `needs_me[]`; `views/apps` `items.sessions[]` (the app-named read).

Unchanged: who sees a need (the views list every need whoever reads them; `may_answer` says whether this reader may
answer it, and `state` is the same for every reader), and every count: `counts.needs_me`, `needs_me`,
`needs_me_sessions`, `needs_me.held`, the rows' `needs` word. An answered call counts as a need exactly as before.
Whether it should is the coordinator's ruling and is not built.

Cost, store calls counted on the memory store through the use cases (ran: `go test -tags measure -run
TestMeasureTheNeedsStateReads -v ./usecase/`): two added reads per agent with a held call that a view lists (`PeekDue`
and one `ActorLedger` page), none for a session scanned without one. The added calls follow the held calls listed, not
the sessions scanned. Each held call here is in the root's latest step, so the ledger read is one page; a call held
long ago with many steps since reads back further (`domain.StepsSinceHeld`, a page per `LedgerPage` steps; from the
code, not measured).

| view | 10 sessions | 100 | 1,000 |
|---|---|---|---|
| session `view/overview`, the actor view | 2 to 4 | 2 to 4 | 2 to 4 |
| `view/sessions` (the page's 50 rows), 1 session in 10 held | 12 to 14 | 102 to 112 | 1,002 to 1,012 |
| `view/sessions`, every session held | 12 to 32 | 102 to 202 | 1,002 to 1,102 |
| app `view/overview`, `views/home`, `views/apps` of one app, 1 in 10 held | 12 to 14 | 102 to 122 | 1,002 to 1,102 |
| the same, every session held | 12 to 32 | 102 to 202 | 1,002 to 1,102 |
| `views/apps` of every app (no items) | no change | no change | no change |

The last three views list at most 50 needs, newest first, and read `state` for those only
(`2026-11-15-needs-lists-newest-fifty.md`), so their added calls stop at 100.
