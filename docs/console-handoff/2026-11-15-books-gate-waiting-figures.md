# 2026-11-15: A node says how many oversized book assemblies are waiting

A session whose book is over the node's whole books budget is assembled from its first row at each new head. Since
this change a node runs one assembly the guard sends to the reference's walk at a time (a book over the budget,
whether it is then kept or not), and the readers of one session share the assembly in flight.
Two figures on the node's reflection say when that queue bites, in `books` (`GET /v1/admin/nodes`, `views/nodes`):

- `books.waiting`: such assemblies queued at the node's gate now;
- `books.waits`: such assemblies that have had to queue since the node started.

Both are left out when zero, so a body without them is unchanged. The same as metrics: `arbor.views.books.waiting`
(a gauge) and `arbor.views.books.waits` (a counter); no new facet.

What a reader may now get: a read of the Ledger or Activity view that leaves while its book is being assembled or
queued (its request cancelled or timed out) is answered `unavailable`, retryable, as any done request is. No other
served body changed. Measurements: `docs/2026-11-15-report-oversized-book.md`.
