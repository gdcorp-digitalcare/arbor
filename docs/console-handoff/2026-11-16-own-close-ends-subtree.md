# 2026-11-16: an actor's own close ends its subtree (kernel; `docs/model.md` §2.8)

Nothing served changes shape. What changes is when children end. A commit that moves an actor to `closing`
(its own step, by any road) now ends its live descendants in the same commit, as an operator's terminate of it
would: each moves to `closing` with a `terminate` message from itself to itself, reason `terminated`, and then closes
in a turn of its own. Before, they stayed live until the sweeper's child idle (15 minutes), a lifetime, or a
session terminate.

What the console will show:
- the Actors page: a parent and its children leave `running` together; the children are `closing` in the
  parent's closing commit, and `closed` a turn later, not minutes later;
- the Activity page: each such child's act reads "Was asked to stop: it was terminated" (a kernel terminate
  from itself to itself, reason `terminated`), the same words as a child an operator terminated;
- a session whose root closes itself closes as soon as its last descendant has, with the entry root's reason.

How to tell an ending with its parent from an operator's terminate, off the ledger: a row alone does not say
(the terminate row is the same: from the child to the child, reason `terminated`). The ledger's write does: the
cascaded terminates are in the same write as the parent's closing step (the rows after the parent's `step` row
and its own terminate, up to the write's end, `ForkPoint`), the parent's `step` row first. The Activity read
does not carry the write's boundary or the parent's step with an act, so it cannot tell them yet. That is a
row for the Activity view (an act's `cause`: the parent's closing step), not a new end reason.

Fixture: the contract cases `Steps/OwnClose…` and `AnActorsOwnCloseEndsItsSubtree`
(`domain/coordtest/ownclose.go`, `terminateclosing.go`).
