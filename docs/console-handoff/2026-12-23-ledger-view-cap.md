# 2026-12-23: `view/ledger` of a very long session is cut to its newest rows (`window`)

A cold read of a session whose ledger is longer than 10,000 rows (`usecase.DefaultLedgerColdCap`) loads only the newest rows, to bound its cost (S3b: 2.7 s memory, 3.8 s Postgres, 18 s SQLite over 100,002 rows). One additive field; nothing changes for a session within the cap.

| Where | Change |
|---|---|
| `view/ledger` body | gains `window` (absent for a session within the cap and a warm read; a cold forward read `?after=` carries it too): `{from_pos, from_step, relative?, rows}` |
| `window.from_pos` | the position of the first row loaded; the ledger before it is not in the view |
| `window.from_step` | the session step of the window's first step; no older step can be paged to |
| `window.relative` | true when steps are counted from 1 at `from_step` (a fork, or a meter short of the window): then `session_step` is not the session's own |
| `window.rows` | the ledger rows loaded |

What the console must honour:
- With `window`, say the history before `from_step` is not shown ("showing the newest N steps"); `next` is absent at the window's start, and `before_step` at or before `from_step` answers an empty page.
- `around_step` for a step before the window answers `404 not_found.step`, naming the session's own step number (never a window-relative one); offer the window's first page (`from_step`) instead.
- Rows near the window's start may lack what lay before it: a consumed message's speaker or sender, a call's tool, an activity link, a lane's spawning step. Treat absence as unknown, not as none.
- A read that finds a warm book (the same session read again soon) is served whole, without `window`: a client must accept either shape for one session.
- A forward read (`after`) of a cold long session is read from the window as well. When `window.from_pos` is past your `after`, rows between are missing: reload from the window.
