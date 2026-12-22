# 2026-11-21: an Activity act says what ended an actor (`end_cause`)

Closes the row left by `2026-11-16-own-close-ends-subtree.md`: the Activity read could not tell a child that
ended with its parent from a child an operator terminated.

An act gains one optional field, `end_cause`, on the act where an actor hears the kernel's terminate (kind
`heard`, `type` `terminate`, `end_reason` `terminated`). Nothing else changes shape, and no end reason is added.

```json
"end_cause": { "kind": "parent_closed", "parent": "<actor id>", "step": 12 }
"end_cause": { "kind": "terminated", "by": "<participant id, when the row names one>" }
```

- `parent_closed`: the terminate was written in the same write as the closing step of `parent` (an ancestor
  that closed). `step` is that step's session step, the number a step carries in the ledger and the Activity
  read (`session_step`). Link it as any other step reference.
- `terminated`: a terminate of its own, an operator's (a write with no step before it). `by` is the speaker the
  row names, when it names one; omitted otherwise.
- Absent on every other terminate (a sweeper's idle or lifetime stop, a close the actor sent itself, a
  terminate another actor sent).

The words change with it, so a console that prints the lead needs nothing:

| before | after |
|---|---|
| Was asked to stop: it was terminated (both) | Ended with its parent `<actor>` (`parent_closed`) |
| | Was terminated by an operator (`terminated`) |

An act that is a cause of its activity (`causes[]`) keeps its preview as before.
