# 2026-11-23: view/chat's and view/diagnostics' actors name their parent

`actors[]` on `view/chat` and `view/diagnostics` gains `parent_id`, the actor that spawned it, omitted on a root. This is
how `view/activity`, `view/ledger`, `view/topology` and `view/overview` already serve it.

| View | Field | Meaning |
|---|---|---|
| `view/chat` | `actors[].parent_id?: string` | the actor that spawned it; absent on a root (`root: true`) |
| `view/diagnostics` | `actors[].parent_id?: string` | the same |

No served fixture moved: none covers these two views.

What the console must honour: read the tree from `parent_id` on every view the same way. Treat an absent `parent_id`
as a root, never as an unknown parent.
