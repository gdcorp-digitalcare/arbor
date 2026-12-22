# 2026-11-18: view/sessions and view/revisions are exact at any size (`truncated` and `opened.complete_from` removed, `facets.more_partitions` added; `usecase/app_sessions.go`, K-16)

For `ui`. `view/sessions` no longer scans the app's newest 1,000 live and 1,000 archived sessions: the node's store counts,
buckets and pages them (`TallySessions`, `FindSessions`), so the numbers are of every session of the app at any size.

**Removed from the body**
- `truncated` (top level of `view/sessions`): gone. Nothing is partial any more, so the console shows no "read stopped short"
  note on this view.
- `opened.complete_from`: gone. Every bucket of the strip is complete; drop the incomplete-bucket treatment
  (`SessionsStrip.tsx`, `completeFrom` in `sessionsViews.ts`, `appWire.ts`, `api/sessions.ts`).
- `view/revisions`' `truncated`: gone, for the same reason (the `pinned` and `running` of each revision are the store's tally by
  revision and status). The `truncated` of `view/overview`, `view/spend` and the activity views belongs to other reads and is
  unchanged.

**Added**
- `facets.more_partitions` (bool, omitted when false): `facets.partitions` is at most 500 names, sorted; `more_partitions` is
  true when the app has more. A partition filter beyond the 500 is still typed in by hand.

**Changed meaning, same shape**
- `counts`, `closed_by`, `archived_by`, `total` and `opened` (its buckets, `older`, `from`) are exact at any size. They are
  counted under every filter but the states, as before; `total` is the sum of the chips in `state` (all of them with none).
- `facets.ingresses` and `facets.revisions` list every ingress and every revision of the app (the catalog's), including one no
  session used, no longer only those the scanned sessions carried. `facets.partitions` is over the app's partition scope and
  kind, never narrowed by the `partition` filter.
- `text` matches on ASCII case only: `A` to `Z` fold to `a` to `z` on both sides, any other letter is compared exactly (a
  non-ASCII capital does not match its lower-case form). The match is still the id's prefix, or the external id or a label value
  containing it; `%` and `_` in it are themselves.
- `needs_me[].may_answer` of a row is now the reader's (it was always false here): an operator answers an approval, a session's
  creator does not answer an operators' call. The counts do not depend on the reader.
- `head.since` is the oldest session of the app's scope (store-computed), `placements` the number of placements they are in.

**Fixture.** `testdata/views/view.sessions.operator.json`: `facets.revisions` is `[1, 2]` (the catalog's revisions) where it was
`[2]` (the revisions the one session pinned). Rewritten by `ARBOR_WRITE_FIXTURES=1 go test -run WebFixtures .`.
