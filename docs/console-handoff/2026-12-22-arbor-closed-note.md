# 2026-12-22: a step that terminates says what it closed (the note `arbor.closed`)

A commit that moves actors to closing by a terminate now carries a note on its own step row, `arbor.closed`, naming each actor it closed. Before, the step named none of them: the kernel's terminate rows are each from the actor to itself, and only their position in the ledger said why seven actors closed together (K-11). Additive; a step that closes nothing carries no such note. The three stores write it the same way.

| Where | Change |
|---|---|
| a step's `notes` (the step drawer, the ledger's step rows, the Activity view's step) | gains a note `{type: "arbor.closed", body: [<actor id>, ...]}` on a step whose commit closed actors |

What the note's body is and which step carries it:
- The body is a JSON array of actor ids (strings), in the order the commit closed them: each actor the step sent a terminate to (in send order) followed by its live descendants (parents before children, level by level, oldest first); then, for an actor that was closing already, the children it spawned in the step; then the live descendants of the step's own close (an actor that commits its own closing ends its live subtree in the same commit). An actor that was closing or closed already is not named.
- It is on the step of the actor that sent the terminate, or that closed itself: the step the console already draws as the cause. It is the last note of the step.
- A fork or an import renames the ids in it as it does the ids in `arbor.bound`, so the copy's note names the copy's actors.

What the console may show:
- On a step with the note, "closed 3 actors" with the names as links to those actors' own steps, in the body's order; the actor's own terminate row stays where it is in the ledger.
- Nothing is needed when the note is absent; a client that ignores it loses nothing it showed before.
