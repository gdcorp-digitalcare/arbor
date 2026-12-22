# 2026-12-15: a partition's erase pauses the schedules that fire into it

New optional fields, each absent when empty. Nothing is renamed or removed.

A schedule whose partition is erased would fire into it at its next tick and bring the partition back. The erase now
pauses it first, in the schedules module's own state (the app's configuration, `schedule.<name>.paused` included,
is not written). It reads as paused until an operator resumes it.

| Route | Field | Type | Set when |
|---|---|---|---|
| `POST /v1/admin/apps/{app}/partitions/{key}/erase` | `schedules_paused` | array of `{app, name}` | the erase paused these schedules (they fire into the partition). Absent when none |
| `POST /v1/admin/apps/{app}/partitions/{key}/erase` | `schedules_already_paused` | array of `{app, name}` | these fire into the partition and were paused before (by the settings, or an earlier erase): not the erase's doing. Absent when none |
| `GET /v1/admin/apps/{app}/schedules` (and the settings view's `schedules`) | `paused_reason` | string | `"partition_erased"` when the module holds the schedule paused; `paused` is then `true` as well. Absent otherwise (a pause by the settings has none) |

What the console must honour:
- There is one state, paused. `paused_reason` only says why; do not draw a second state.
- After an erase, list `schedules_paused` as what was stopped and say that an operator resumes each by hand.
  Resuming is the existing `POST …/schedules/{name}/pause|resume` (`resume`): it clears both the settings key and
  this pause, and the schedule then fires and re-creates the partition as any first fire would. A pause by the
  settings is not cleared by anything but a resume either.
- `schedules_already_paused` is informational (they did not need pausing).
- The pause comes before the erase's running-session check, so an erase refused with `409 conflict.partition_running`
  has already paused the partition's schedules (the refusal's body does not list them): they stay paused until an
  operator resumes them, so a console that offers the erase should say so before it is confirmed.
