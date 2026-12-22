# 2026-11-14: grades in one order for one set, and two new causes under `books.reference`

**A changed result: the order of a session's grades.** The node now hands a session's grades (to view/ledger's
`grades` and to view/activity's judged acts) in one order that depends only on which grades there are: the window's
first position ascending, then the eval's name ascending, then, for one eval at one position, the later version
first (by its number: version 10 before version 9), then the source's key descending. Before, grades of one eval
at one position came newest-matched first (`matched_at`, the end of the grade's window), so a regrade could
reorder them. Where that order shows: two grades of one eval that start at the same position.

Example: eval `tone` version 1 grades the window 12 to 20 and version 2 the window 12 to 15, both in one
activity. Before: `grade:…/0000000001/…` was listed and placed first (its window ends later, so it was matched
later), then version 2's; its judged act was appended to the activity first. After: version 2's first, then
version 1's, at every read. A regrade that moves only when a grade was matched moves nothing now: the same list,
the same view, the same `newer.state`.

**Two new causes.** `served.cause` on view/activity and the node's `books.reference` (`GET /v1/admin/nodes`,
`views/nodes`) gain:

- `grades_no_judge`: a graded read of a session whose kept book the fold's own fallback made (`open_write`,
  `older_head`, `broken`), so its grades are placed by a whole walk at every read. Like those three, rare: worth a
  report if a session keeps saying it.
- `grades_not_placed`: a placement that could not find a judged activity in its book. Should never appear; a
  defect if it does.

`grades` now means only a session too large for the fold (its view/ledger says `reference`/`oversized`) or a node
that keeps no books. A caller who may read only part of the ledger is counted once, as `filtered` (it was counted
`filtered` and `grades` for one read). `books.reference` reads:
`{"open_write": 0, "older_head": 0, "broken": 0, "filtered": 0, "grades": 0, "grades_no_judge": 0,
"grades_not_placed": 0, "oversized": 0}`; the console's `WireBooksReference` lacks the two new keys.
