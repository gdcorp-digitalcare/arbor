# 2026-11-14: a graded session's Activity is served by the fold

`view/activity` of a session with grades now says `served: {by: "fold"}` where it said `{by: "reference", cause:
"grades"}`: the grades are placed at read time over the book's activities they judge
(`docs/activity-assembler-design.md` §9, "Step 6, the grades half"), so such a session may be followed on every
frame like any other. Nothing else served changed: the judged acts, their keys (`grade:<id>`), where they sit in an
activity and the forward read's resends when the grades move (`newer.state`) are as they were.

`{by: "reference", cause: "grades"}` still occurs, and the node's `books.reference.grades` still counts it, where no
book of the fold's is there to place the grades over: a session too large for the fold (its view/ledger says
`reference`/`oversized`), the one case the console will meet; a caller who may read only part of the ledger (no
route admits one today); and a node that keeps no books. Two readers of one session at once no longer cause it: the
grades are placed over a book from that book alone, whatever another reader's read did to the fold meanwhile. The
node figures' shape (`GET /v1/admin/nodes`, `views/nodes`) is unchanged.
