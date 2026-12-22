# 2026-11-22: the ranger is the supervisor, and its guide act is steer

The agent that watches a session's forest and diagnoses or heals it is renamed from `ranger` to `supervisor`, everywhere
and with no alias. Its `guide` act (a message to any open agent of the session) is `steer`. Both names are said by
what the thing does. Nothing else about it changed: the modes (`observe`, `heal`), the tools' parameters and the
ledger rows' fields are as they were.

| Where | Old | New |
|---|---|---|
| module / capability | `ranger`, `capability.arbor:ranger` | `supervisor`, `capability.arbor:supervisor` |
| SDK function | `ranger()` | `supervisor()` |
| settings keys | `app.ranger.mode`, `actor.<n>.ranger.*`, and the rest of the `ranger.*` section | `app.supervisor.mode`, `actor.<n>.supervisor.*`, the same section |
| ledger events | `ranger.diagnosis`, `ranger.action` | `supervisor.diagnosis`, `supervisor.action` |
| the action's `action` field | `guide` | `steer` (`diagnosis`, `terminate`, `reply` unchanged) |
| tools | `ranger.inspect`, `ranger.note`, `ranger.diagnosis`, `ranger.guide`, `ranger.terminate`, `ranger.reply` | `supervisor.inspect`, `supervisor.note`, `supervisor.diagnosis`, `supervisor.steer`, `supervisor.terminate`, `supervisor.reply` (on the wire, `supervisor__inspect` and so on) |
| tool selector | `ranger.*` | `supervisor.*` |
| peer message sender | `from: ranger` | `from: supervisor` |
| the heal mode's words | "heal may also guide, terminate a parked agent, or answer for a parked root" | "heal may also steer, terminate a parked agent, or answer for a parked root" |
| topology `NodeKind` (`web/src/design/graph/graph.ts`) | `'ranger'` | `'supervisor'` |
| topology node field | `rangerMode` | `supervisorMode` |
| the nodes view's event kind and label | `ranger` | `supervisor` |
| seed directory and app | `examples/seed/09-ranger`, app `seed-ranger` | `examples/seed/09-supervisor`, app `seed-supervisor` |
| console fixtures | `session-overview-ranger.json`, `view-diagnostics-ranger.json`, `view-diagnostics-ranger-restarted.json`, `view-diagnostics-turn-ranger-failed.json`, `view-ledger-ranger.json` | the same names with `supervisor` |

What the console must honour: the console's own sources (`web/src`) are renamed in the same change, including the
topology graph, the nodes page's event label, the settings mock's words and the fixtures above; the settings form's
schema serves the new keys. A console build that reads `ranger` anywhere (an event kind, a node kind, a settings key)
will find none.
