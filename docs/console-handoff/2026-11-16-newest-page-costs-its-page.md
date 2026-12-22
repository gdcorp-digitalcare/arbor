# 2026-11-16: the newest page of view/ledger costs its page on a kept book (`usecase/session_ledger.go`)

Nothing in the body moved: `view/ledger`'s newest page (no `after`, no `before_step`, the page the console opens) and its
`around_step` that falls on the newest page, and a `before_step` past the last step, serve the same bytes as before (a test
holds every query to the old algorithm, byte for byte; no served fixture under `testdata/views` changed).

**What changed is its cost on a long session whose book is kept** (an unchanged head, a book within the node's books budget,
the book already assembled): the page used to scan every row of the session in its own pass, 3.8 ms at 10,000 ledger rows and
about 46 ms at 100,000 (Apple M5 Pro, 110 MB of allocations at 100,000); it now costs the page's own steps, 2.3 ms at 10,000
and 2.7 ms at 100,000, 3.2 MB at both. So opening the Ledger of a long session no longer pays for its length.

**What did not change.** A `before_step` page and an `around_step` away from the newest steps keep the old walk (cost in
proportion to the session), so paging far back in a long session is as slow as before. A session whose book is not kept
(past about 75,000 ledger rows of the long ledger's kind, `served: {by: reference, cause: oversized}`) reads the whole ledger
and assembles the book on every read, whatever the page. A head that has moved assembles the book again before the page is cut.

**The interim rule** in `docs/console-handoff.md` (the forward read's entry): "So the console's interim rules stand: keep the
poll for long sessions, and read forward at most once a second while following". It is about a moved head, where a read costs
the assembly, and this change does not touch the assembly: the rule stands. What is relaxed is only the cost of opening the
Ledger (or re-reading its newest page) at a still head of a long session, which is now small; nothing the console must do changes.
