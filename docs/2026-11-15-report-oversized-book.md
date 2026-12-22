# An oversized session's book: measured, and the plan (2026-11-15)

**Report · stands · written by `backend`.**

Measured 2026-11-14 on the branch `oversized-book` (the measurement tests live there, tag `measure`: `usecase/session_activity_oversized_measure_test.go`
and `usecase/session_activity_oversized_serve_measure_test.go`; they are not on main). The coordinator ruled on the plan on 2026-11-15: step 3 (the gate and
the shared flight) is built, section 6 below; step 1 (the estimate) is next; the rest is parked, with the reason that no session of that size is in use.

No product file changed by the measurements.
All times are local (M5 Pro, 18 cores, 64 GB, go1.27.1), load average 2.1 to 3.4 at every run (stated in the command output;
one run started with a 4-minute busy-wait of mine on one core in its first minute: the 300,000-row 256 MB benchmark, whose three counts
agree within 1%). Benchmarks: `-benchtime=5x` (3x at 300,000 under 256 MB), `-count=3`; the spread is given.
Retained bytes = live heap after two GCs with the object held (`heapInUse`, as `TestTheBookEstimate`), a part's share = the fall in the
heap when that part is dropped from a kept entry that is otherwise whole. Run: `OB_ROWS=... go test -tags measure -run TestMeasure...`
(add `integration` for the serve file); `OB_SHAPE=k3|k12|k1` picks another fixture shape; `-bench BenchmarkOversizedHeadMoving`.
The fixture is the long ledger (5 rows an activity, 3 acts an activity) unless a shape is named.
The benchmark's node (`fastNode`) reads ledger pages by binary search; **the store's own read cost is not measured anywhere here**.

## 1. Where the bytes are (measured)

A kept entry of the long ledger, retained B/row, rows included (100,004 rows, 20,001 activities; 300,004 rows in brackets; 10,004 gave the same within 3%):

| holder | B/row | MB at 100k | what it is | needed to serve |
|---|---|---|---|---|
| the rows (`bookEntry.rows`, the fixture's payloads) | 584 [582] | 58 | LedgerEntry + step + payloads, the books' own copy | newest head: a tail window and positions; see §2 |
| Ledger rows' fold (`foldData d`, LedgerRow) | 321 [285] | 32 | the view/ledger rows, byCall/marked indexes | fold's next row and forward reads |
| walk: maps by position/step (`m.steps, stepPos, lrows, processed, sentRows, stepAt, made, prevAt, calls...`) | 252 [290] | 25 | per-row indexes of the whole past | next row: only where an open fact names them |
| walk: its activities, acts, track (`m.book.all`, `t.actAB`...) | 1,246 [1,251] | 125 | the working Activity/Act objects (an `Act` is 1,040 bytes, an `Activity` 320, an `activityB` 496) | next row and the newest head |
| settled activity copies (`bookVersion.list`, `walkFold.out`) + the book's rest | 994 [999] | 99 | a second, settled copy of every activity and its acts | the newest page; older heads |
| settled indexes (layers: turns, links, serves) | 71 [94] | 7 | by-step links, turns | pages of any depth, linkRows |
| judge capture (`bookJudge`, `walk.steps`) | 36 [38] | 4 | grades' placing | placing grades |
| **whole** | **3,504 [3,540]** | 350 [1,062] | 14,606 B an activity | |

The same dropped in the other order (walk first) gives the walk's state 348 B/row and the settled copies 2,270 B/row: the walk's
activities are shared by the settled side's keys, so the pair (walk activities + settled copies) is 2.2 KB/row either way
(settled-first: 1,246 + 994). The `Act` struct is the cost: 6,001 acts per 10,000 rows, held twice (walk, settled copy), 1,040 bytes each
before their strings.

Other shapes (same code, `OB_SHAPE`, 100,000 rows, retained incl. rows): turns of 3 tool steps 4,998 B/row (16,667 activities,
`m.calls` 295 B/row: resolved calls are never dropped); turns of 12 tool steps 5,504 B/row (`m.calls` 473 B/row, `d` 957 B/row).
These are bigger than the long ledger because an act is about one row, where the long ledger has 1.67 rows an act.

**What stays proportional to the session in every one of these**: all of it. The walk's state is not "open facts": the
by-position maps, `m.calls`, `t.actAB`, the activities and acts of every activity ever walked are all in it (fields over 64 KB at
100k rows: steps, stepPos, lrows, processed, sentRows, turnOf, stepOf, stepAt, prevAt, made, stepRows, agentTurns, exchanges, book, calls;
the track alone is 119 MB = 1.19 KB/row). The part that carries the next row's open state (facts, started, joins, door, waiting, lastStep,
lastEpoch, count, pending) is each under 64 KB at 100,000 rows (measured by omission from that list, long ledger): it is small, but the
objects it points into (an open call's act, an open activity) are among the history's.

Needed at the newest head only, by reading the code (inference, not measured): the walk's open facts and the activities they point
into, the newest page's activities (limit 50), the totals, the Ledger fold's tail and its byCall/marked indexes for rows a new row
resolves. Needed only for older heads or deep history: the settled copy of every activity (a book of an older head, or a page
before the newest: `Activity`'s `shown` pass reads every activity for the totals and the actor filter, `activityForward` iterates every
one), the settled links by step (`view/ledger` `linkRows`, any page), the judge capture (grades), the rows before the page (`stepPage`,
`fillSpeakers`, `countSteps`: see below).

## 2. What each read touches (from the code, with measured cost where I ran it)

| read | touches | cost, book kept (budget 16 GB), 100k / 300k rows, moved head |
|---|---|---|
| view/activity forward (`?after`) | every activity (`shown`, `posWriteEnd` each, `Each()`), `b.resent` on the fold's byCall/marked, rows `all[lo:hi]` | 3.4 ms, 867 KB / 15 ms, 2.3 MB (3 runs 3.34 to 3.50; 14.9 to 16.1) |
| view/activity newest page | every activity (totals), the last 50 | 0.4 to 0.48 ms, 1.06 MB / 1.3 ms, 2.5 MB |
| view/activity, ten grades, forward | the above + `placeOver` over the book's judge capture and the judged copies | 3.4 ms, 978 KB / 15.3 ms, 2.4 MB |
| view/ledger forward | `book.rows` (d) by write end, `resent` indexes, `linkRows` | 0.13 ms, 100 KB / 0.14 ms, 127 KB |
| view/ledger newest page | **all rows**: `inMemory(all).stepPage` scans from row 1 in pages of 1,000 (and that in-memory reader itself passes over `all` each page), `countSteps(all)`, `fillSpeakers` | 42 ms, 105 MB, 117k allocs / 320 ms, 310 MB, 320k allocs |
| view/ledger a page deep in history (`before_step`, here the middle) | the same scan to the page | 23 ms, 54 MB / 164 ms, 157 MB |
| view/ledger/{step} (`Step`) | `ledgerBook` never lagging, `stepWrite` from the rows, `linkOf` | not measured |

So even with every book kept, view/ledger's non-forward pages are proportional to the session (and quadratic in the harness, 7.6 times for
3 times the rows), independent of the book. That is a second thing the row does not name (it is not the oversized cliff, but a windowed
book cannot help view/ledger's newest page until it stops scanning `all`).

Which candidate can serve which read:
- (a) fold state + newest N activities/rows, older read again from the store: newest page, forward reads, ledger forward: yes;
  deep pages: need the rows from the store by step (an index step -> pos) and the links of the page's steps (see C); the totals and the actor filter
  need the activities' count by actor kept as counters (a map, not the activities).
- (b) settled activities kept compactly: measured encodings below; any read that iterates every activity (`shown`, forward) would decode all
  of them unless the iterated fields (id, actor, pos, mechanical, step set) are kept beside the blobs.
- (c) shrinking the objects: `Act` is a 1,040-byte union of about 50 kind-specific fields; split into a small common part and
  a pointer to a per-kind part. Not built or measured; the headroom is the 6,001 acts per 10,000 rows held twice, 12.5 MB of the 23.4 MB the
  walk and the settled copies hold at 10,004 rows (53%) before the strings they point at; I did not measure what a slim Act weighs.

Candidate settled encoding (measured, `TestMeasureASettledActivityEncoded`, long ledger, 100,004 rows, 20,001 activities): the wire struct
`public()` as JSON 1,872 B an activity = 374 B/row (against 994 B/row for the settled copies in memory); gzip each alone 648 B an
activity = 129 B/row; gzip in chunks of 128 activities 84 B an activity = 16 B/row. The last is a best case of this fixture's repetition (the
same turn copied 20,000 times) and says nothing of a real session; real compressibility is not measured. The by-step links as JSON add 34 B/row.
Decoding cost not measured.

## 3. Candidates

### Today (baseline, measured)
Read at a moved head, 5 rows a read, view/activity forward (view/ledger forward and the newest pages are within 7%):

| rows | budget 256 MB | rows read from the ledger | retained by the books |
|---|---|---|---|
| 100,000 | 0.604 to 0.608 s, 524 MB, 4.12 M allocs (guard's book **kept**: estimate 256.0 MB vs 268.4 MB) | 5 | 222 MB retained (2,224 B/row incl. rows; estimate 256 MB) |
| 300,000 | 3.29 to 3.32 s, 3.27 GB, 21.07 M allocs (guarded, **not kept**) | **300,014 every read** | 0 |
| 100,000, ten grades | 1.207 to 1.215 s, 1.05 GB, 825k allocs | 5 | the guard assembles (0.6 s) then `graded` walks again with the grades: twice |
| 300,000, ten grades | 5.19 to 5.22 s, 4.88 GB, 33.4 M allocs | 300,014 | |

The edge by the estimate is 106,004 rows (estimate 271.4 MB > 268.4 MB; kept at 104,004: 266.2 MB). Cold fold of the long ledger is 11.4 us a row
(1.14 s at 100,000, 3.47 s at 300,000, 3 runs within 1%).

### A. The fold at its head only; the budget counts the fold's state
Measured: fold state alone (rows + `d` + walk maps + walk activities, no settled copies, no judge) = 584 + 321 + 252 + 1,246 = **2,403 B/row**
(1,819 without the rows) from the table above; so 268.4 MB holds **about 111,000 rows** (2,403 B/row) of the long ledger's kind (by this
arithmetic from measured parts; the settled copies would be made at read time from the walk's activities on demand). Taken with the other shapes
(5,000+ B/row whole), A saves the settled copies, 1.1 KB/row, or 22% to 31%, whatever the shape: the edge moves from some 75,000 to 111,000 rows,
and the guard's own edge (106,000) is not passed. Read cost at a moved head from the existing test reader `walkFold.serve` (fold advance + the newest page and
what changed, no book; the fold's cost only, no ledger read or view around it, 30 heads): **100,004 rows 0.45 ms median (min 0.42, max 2.06), 856 KB,
567 allocs; 300,004 rows 1.31 ms (1.22 to 1.74), 2.6 MB, 759 allocs**. It grows with the activities (its `prev` map is built from every activity
each read: 3 times the rows, 2.9 times the time). With ten grades: 1.87 ms, 2.46 MB / 6.95 ms, 8.2 MB (every activity's copy is made in order and the
grades placed over them). The view around it (totals pass, `activityForward`'s loops) is the 3.4 ms / 15 ms of the table in §2, not the 0.45.
Grades: the fold has what `judgeOf` captures (36 B/row), so a graded read no longer walks from the first row; but the placement reads every
activity's copy, so it is O(activities) at each read (1.9 / 6.9 ms), not O(rows walked).
A alone does not give a bounded memory per session: it moves the cliff by 1.5 times.

### B. Estimate the guard's book at what it retains
The row's claim "1.64 KB retained" (`TestTheBookEstimate`, 164 MB at 100,004 rows) is true but **excludes the rows** (its base is taken after
the fixture is built). The entry a book is kept as holds the rows too: retained incl. rows (`TestMeasureTheGuardsEdge`, long ledger):

| rows | retained | of 268.4 MB | estimate now | |
|---|---|---|---|---|
| 100,004 | 222.4 MB (2,224 B/row) | 0.83 | 256.0 MB | kept |
| 106,004 | 234.0 MB | 0.87 | 271.4 MB | not kept |
| 140,004 | 305.0 MB | 1.14 | 358.4 MB | |
| 150,004 | 332.5 MB | 1.24 | | |
| 160,004 | 358.0 MB | 1.33 | | |
| 170,004 | 377.4 MB | 1.41 | | |

So an estimate of 1.64 KB would keep books to about 160,000 rows where they retain 358 MB, **1.33 times the budget**; an estimate that is true (2.2 KB with
rows) puts the edge at about 120,000 rows (268.4 MB / 2.2 KB; arithmetic, the crossing is between 106k (234 MB) and 140k (305 MB)). The read cost of a kept guard
is the reference's walk, linear: 0.605 s at 100,000 rows; at 150,000 it would be about 0.9 s (extrapolated, not run). B gains 14,000 to 54,000
rows at the same cost per read and keeps the cliff after it.
The risk, measured on other shapes (100,000 rows for the long and small turns and tiny steps, a tenth of the rows for the large payloads;
retained incl. rows against `referenceBookBytesOf` / `bookBytesOf`):

| shape | guard retained | guard estimate (now) | folded retained | folded estimate (now) |
|---|---|---|---|---|
| long ledger (5 rows an activity) | 222.6 MB, 2,226 B/row | 256.0 (1.15 of kept) | 350.5 | 396.0 (1.13) |
| small turns (4 rows, 4 acts an activity), 100,000 rows | 272.3 MB, 2,723 B/row | 180.8 (**0.66**) | 463.2 | 320.8 (**0.69**) |
| many tiny steps (15 rows an activity), 100,005 rows | 342.8 MB, 3,428 B/row | 193.7 (**0.57**) | 550.3 | 333.7 (**0.61**) |
| few large payloads, 10,000 rows of 20 KB | 347.7 MB | 618.1 (1.78) | 418.4 | 632.1 (1.51) |
| few large payloads, 10,002 rows, 3 steps of 50 KB | 935.6 MB | 1,685.7 (1.80) | 1,242.3 | 1,699.7 (1.37) |

**The estimate is already low today by up to 1.8 times** for sessions where an act is about one row (the fixture the 3,000 B/row was fitted on has 1.67 rows an act),
for the folded book as for the guard's: a 256 MB budget can be 1.5 to 1.75 times over. Lowering the guard's to 1.64 KB would make that 2 to 2.1 times for those
shapes. The estimate scales with acts, not rows; the large-payload shapes are over-estimated (it counts raw twice; retained is about 1.1 to 1.25 times the raw
bytes: the rows hold them once).

### C. A windowed book
Not buildable as a product change from here; what I measured to price it:
- The settled copies are 1.07 KB/row of 3.5 and are not the only O(session) thing: the walk's working state is 1.5 KB/row and holds every
  activity, so a window over the settled copies leaves A's 2.4 KB/row. A real window needs the walk to **freeze** closed, resolved activities (drop their
  acts from the walk, keep the compact form and an index), which means dropping `t.actAB`/`m.calls` entries and the by-position maps for
  them: the late-result and late-firing amendments (the design's §9 step 4: "a call's result committed after its activity ended") reach old acts through `m.calls`;
  an activity with an unresolved call has to stay thawed. This is a rewrite of the walk's retention, not a book change. Not measured; the number it could reach
  is: rows 584 + `d` 321 + frozen JSON 374 (or 129 gzipped each) + residual indexes, about 1.3 KB/row (inference from the measured parts), so 268 MB holds 200,000 rows,
  and a window of settled activities makes it constant only if rows and `d` are windowed too.
- A page deep in history without a checkpoint: cold fold costs 11.4 us a row (`TestMeasureTheColdFold`), so a window of K = 5,000 rows is 57 ms of folding
  (plus reading the K rows from the store: not measured). A checkpoint of "the fold's state at that point" is the same size as the history before it
  (1.5 to 1.8 KB/row of walk and fold state, 150 to 180 MB at 100,000 rows), so a checkpoint every K rows as a full copy costs n^2/K bytes and is out. It prices
  only as the bounded carry state (open facts: each under 64 KB at 100,000 rows of the long ledger, measured by omission; `m.calls` was not small
  for tool-heavy shapes: 29.5 MB at 100,000 rows of k=3, 47.3 MB of k=12), which the walk does not separate today. Unknown: whether the carry state can be separated cleanly (needs reading every use of `m.calls`, `stepOf`, `t.actAB`).
- What deep reads need if the rows leave memory: `view/ledger` before_step reads all rows from 1 today (23 ms / 164 ms); a step -> position index (8 B/step) and a read of the page from the store would make it
  proportional to the page. Store cost not measured.

### Memory across sessions (measured, `TestMeasureConcurrentOversizedReads`, view/activity, 256 MB budget, 100,004-row sessions, cold first reads)
Nothing bounds it. Distinct sessions N = 1, 2, 4, 8 at once: peak heap over its baseline 383, 599, 1,215, 2,432 MB (about 300 MB a session, the garbage
of each assembly included), wall 1.16, 1.23, 1.26, 1.60 s (the cores are free). With a gate on concurrent assemblies (tried from outside, around the read):

| | gate 1 | gate 2 | none |
|---|---|---|---|
| N = 4: wall / peak heap | 4.61 s / 854 MB | 2.45 s / 907 MB | 1.26 s / 1,215 MB |
| N = 8: wall / peak heap | 9.26 s / 874 MB | 4.88 s / 1,269 MB | 1.60 s / 2,432 MB |

A gate of one holds the peak near 0.86 GB at any N and makes the last of N readers wait (N-1) assemblies (here 1.16 s each). It costs a waiter as much as the
assembly is long: 0.6 s at 100,000 rows, 3.3 s at 300,000.
**A finding the row does not state: the single flight does not share an unkept result.** Four readers of one 300,004-row session (not kept):
latencies 3.51, 7.0, 10.5, 14.0 s, `assembled 4, unkept 4`: each waiter finds no entry when the flight lands and assembles in turn, 4 whole assemblies and 1.6 GB peak.
Same four on a 100,004-row session (kept): all four answered at 1.16 s, 1 assembly. Widening the flight so that waiters take the flight's own book (it is
immutable once served) would make M viewers cost one assembly. Not built; cost is the book living until its last waiter is served.

## 4. Grades on an oversized session, per candidate
Today every read of a graded oversized session walks twice (the guard's assembly, then `graded`'s `walkOver` with the grades: 1.21 s vs 0.605 s at 100,000 rows; 5.2 s vs 3.3 s at 300,000).
- A: stops walking from the first row. The graded read places the grades over copies made from the walk's activities (the test reader's graded serve: 1.87 ms at 100k, 6.95 ms at 300k),
  because the fold keeps the walk's step capture (36 B/row) and the activities `placeOver` needs. Why: `bookJudge` is made from the walk's state (`walkFold.judgeOf`), which the guard drops and A keeps.
  The cost per read is still every activity's copy made in order (O(activities)).
- B: no. Estimating more truly changes only whether the guard's book is kept; it still has no judge capture, so a graded read is the reference's walk, 1.2 s at 100k.
- C: yes if the window holds the walk's state and the judge capture for the activities a grade judges; a grade judging a frozen activity needs it thawed (decode + settle), cost not measured.
A cheap piece independent of the candidates: a graded read of a guarded book walks twice (1.21 vs 0.605 s): the grades could be passed into the guard's own walk (`walkOver(..., grades, ...)` already takes them), saving half at 100,000 rows. Not built.

## 5. The plan (as proposed; section 6 says what was ruled and built)

### The plan as written (the ruling is in section 6)
Not B on its own (its stated edge, 160,000 rows, retains 1.33 times the budget; the estimate is already low by up to 1.8 times for acts-per-row shapes, and fixing that comes first),
and not A or C as a cure: the walk's state grows with history, so they move the edge, they do not remove it. Do, in this order, what is measured to pay:
1. **Make the estimate true** (retained incl. rows, by acts and rows and raw, not by rows): the budget is wrong today for tool-heavy sessions (0.57 to 0.69 of retained) and
   B's change is only safe after it. Also count the guard's rows.
2. **A**: when a book would be over the budget, keep the walk's fold, drop the settled copies and serve from the fold at its head (the test reader `walkFold.serve`
   is the prototype: 0.45 ms and 856 KB at 100,000 rows, 1.3 ms at 300,000, against 0.6 s and 3.3 s). The budget counts the fold's state (about 2.4 KB/row of the long ledger,
   up to 4.2 KB/row of tool-heavy shapes beside the rows' 0.5 KB). Edge: some 111,000 rows of the long ledger's kind (about 60,000 of tool-heavy ones), still a cliff after it.
3. **Gate and share**: a bound on concurrent assemblies of the books' (gate 1 keeps the peak at about 0.86 GB; N readers wait (N-1) assemblies), and the single flight handing its
   book to its waiters (4 readers: 14 s and 4 assemblies now; one assembly).
4. **The grades**: place over the fold (A gives it) and, for the guard's book that remains, walk once with the grades.
5. The real cure, **freezing** (C): the walk's retention, which needs its own design brief (what an unresolved call pins; the late-result and late-firing paths; rows and `d`
   windowed with a step -> position index; slimming `Act`). It is Large, and its number (about 1.3 KB/row, 200,000 rows) is inference from the parts measured.

What stays proportional to the session after steps 1 to 4: the fold's 2.4 KB/row, the rows in memory (0.5 KB/row here, the payloads' bytes in a real session), the view's own passes over all
activities (3.4 ms at 100k, 15 ms at 300k) and view/ledger's non-forward pages (42 ms / 320 ms). Next edge: about 111,000 rows by retained (an estimate that counts the walk's state the entry holds).

### Steps and sizes
| step | size | files (all `usecase/`) |
|---|---|---|
| 1. an estimate by acts, rows, raw, the guard's rows included; a test per shape (`shapedLedger` is the fixture) that the estimate is never below retained | M | `session_activity_books.go` (`bookBytesOf`, `referenceBookBytesOf`, the constants), `session_activity_long_test.go` |
| 2. A: over the budget, keep the walk fold with no settled copies; `ledgerBook` serves from `walkFold.serve`'s kind of read (promote the test seam to product); `put` keeps by the fold's estimate; the guard stays above it as the last resort | L | `session_activity_books.go`, `session_activity_fold.go`, `session_activity_fold_version.go`, `session_activity.go` (`Activity`, `activityForward` read through an interface, not a book), `session_activity_grades.go` |
| 3. a gate on assemblies; flight hands the book to its waiters | S to M | `session_activity_books.go` (`fly`, `land`, `peek`) |
| 4. grades: walk once in the guard's path | S | `session_activity_grades.go` (`graded`), `ledgerBook` |
| 5. view/ledger non-forward pages from a step -> position index, not `inMemory(all)`, if the rows leave memory | M | `session_ledger.go` (`stepPage`, `fillSpeakers`, `countSteps`) |
| 6. freezing (C) | L, its own brief first | the walk, the fold, the version |

Counters: `books.reference.oversized` becomes "served from the fold without a book" (a new cause), `evictions`/`oversized` unchanged, add a gate wait counter and the flight's shared reads; the books' `Bytes` reflect the new estimate (all `domain.NodeBooks`, `telemetry` books metrics).

### Tests that would hold it
- Equality with the reference's walk on generated sessions: `TestWalkTheWalkFoldIsTheReferenceAtEveryCut`, `TestWalkTheWalkFoldFromAnyStartIsTheReference`, `TestWalkTheWalkFoldAcrossStatesAndStrides`,
  `TestWalkTheWalkFoldOnManyGeneratedSessions`, `TestWalkServingFromTheWalkFoldIsTheReference` (the last already holds `walkFold.serve` to the reference's newest page, with grades) and `TestWalkEveryPrefix`,
  all `TestWalk*` (integration tag); the guard's own: `TestTheGuardAtTheBoundary`, `TestASessionGrowingPastTheBoundary`. Step 2 extends the third from "newest page" to the views' reads (forward, ledger forward, graded).
- Budget: `TestTheBooksStayWithinTheirBudget`, `TestABookOverTheBudgetIsServedAndNotKept`, `TestTinyBudgetConcurrentReadersGetTheirOwnBooks`; add the estimate-never-below-retained test per shape (step 1) and a test that concurrent oversized
  reads of N sessions hold at most the gate's.
- Floors (benchmarks with a ceiling in the style of `TestTheWalkFoldOfANewWriteAllocatesForTheWrite`): a read at a moved head of a 100,000-row session under the 256 MB budget allocates within a small multiple of a 10,000-row one;
  today it is 524 MB against 3.7 MB.

## What I could not determine
- The store's read of 100,000 to 300,000 rows (an unkept book reads them all each time: 300,014 rows a read at 300,000): not measured, the benchmarks' ledger is memory.
- Whether the walk's carry state can be separated from the history (needed for C and for any checkpoint): needs a reading of every use of `m.calls`, `stepOf`, `t.actAB`; not done.
- A slim `Act`'s weight and a settled blob's decode cost: not measured. Gzip ratios on a real session: not measured (the fixture repeats).
- Candidate A end to end (view included): only the fold's own part was run (`walkFold.serve`); the view's passes at 300,000 rows (15 ms) are measured on the kept fold's path, not on an A path that does not exist.
- B's read cost past 106,000 rows with the book kept: extrapolated (linear), not run, since the estimate cannot be changed without a product edit.
- view/ledger/{step} (`Step`) cost on a large session; shapes beyond the five I built (workspaces, relays, children, approvals, 23 captured fixtures show 0.94 to 1.41 of kept for the folded estimate at a few rows, which says nothing at scale).
- The peak heap includes uncollected garbage (it is what a node with GOGC 100 shows, not the live set); the gate was tried from outside the books.

## 6. As ruled: step 3 built (2026-11-15)

Ruled: build the gate and the shared flight first, then the estimate; the grades' one walk and everything else parked ("no session of that size in use").
Built on the branch `book-gate`: `usecase/session_activity_gate.go` (`AssemblyGate`, `SlotGate`, `NewAssemblyGate`), `usecase/session_activity_books.go`
(`flight`, `begin`, `join`, `leave`; `ledgerBook` waits on a flight and `assemble` is its work), the root's `books.Gate = usecase.NewAssemblyGate(1)`
(`app.go`), and the figure on the reflection and the metrics.

- **What is gated.** The assembly of a book over the budget with the walk's state kept (the guard's decision, `bookBytesOf(rows, raw) > budget`): the reference's walk
  over every row, whether its book is then kept by the smaller estimate (a session between 75,000 and 105,000 rows of the long ledger's kind) or not. The coordinator's
  wording was "a book that will not be kept"; the guarded book that is kept is gated too, since it walks every row at every head and holds 500 MB while it does,
  which is the cost the gate is for. A book the fold serves is never gated (`TestAKeptBooksAssemblyIsNeverGated`). A book refused for placement is known only
  after its walk and is not gated.
- **Where it is decided.** Twice. Before the rows are read, from the session's head (a position is never below the count of rows) and the kept book's bytes; so a session plainly
  over the budget enters before it reads. After the rows are read, from their count and bytes (the guard's own test): a session with few rows and large payloads enters here, its rows
  already read, which is what the gate does not bound (its rows are read at once by every such reader); a book the first test sent to the gate that the rows say the fold will serve gives its place back before it is walked.
- **The reference counting.** (1) A flight is one goroutine on a context of its own (the starter's values, not its cancel) with `refs` readers; the starter is the first. (2) A reader that finds a flight in the session
  joins it (`refs`+1) unless it is `gone`; one that finds it `gone` waits for it to unwind, then looks again and begins its own. (3) A reader whose context is done before the flight ends
  leaves (`refs`-1) and gets `unavailable`, retryable, at once; the flight goes on for the rest. (4) The reader that takes `refs` to zero marks the flight `gone` and cancels its context; the assembly stops at its next ledger read or at the gate
  (a walk that has begun is not interrupted), and its deferred gate release gives the place back. (5) The flight leaves the books only when its work has returned (after the book was put), so a session's fold is never advanced by two assemblies;
  a reader at the same head and print is handed the flight's book, any other looks again (at the kept book, or a new flight).
- **The figure.** `books.waiting` (assemblies queued at the gate now) and `books.waits` (since the node started) on the node's reflection (`GET /v1/admin/nodes`, `views/nodes`; both omitted when zero), and the metrics
  `arbor.views.books.waiting` (gauge) and `arbor.views.books.waits` (counter), read at every sample. No new facet.
- **Tests, red first** (`usecase/session_activity_gate_test.go`; the red commit is 5687afdb): the shared flight (eight readers of one unkept book: 8 assemblies and 8 books before, 1 and one book after), the gate (the second assembly never queued before),
  a queued reader leaving with its own context, the last reader leaving freeing the gate (the other session queued behind it ran; never queued before), one reader leaving a shared flight (green before and after: it holds what existed), a kept book never gated (green before and after),
  the gate itself. `-race -count=50` clean.

Measured after, local, load average 4.4 to 5.3 (the machine was busier than at the first measurement), three runs of each; 100,004-row sessions, view/activity, 256 MB budget, cold first reads, distinct sessions at once (peak heap over its baseline: runtime/metrics heap objects, garbage included):

| sessions at once | before: peak heap, wall | after: peak heap, wall |
|---|---|---|
| 1 | 330 to 384 MB, 1.19 s | 373 to 386 MB, 1.18 s |
| 2 | 601 to 654 MB, 1.21 to 1.23 s | 623 to 641 MB, 2.36 to 2.37 s |
| 4 | 1,140 to 1,264 MB, 1.27 s | 880 to 899 MB, 4.73 to 4.75 s |
| 8 | 2,383 to 2,543 MB, 1.62 s | 807 to 866 MB, 9.50 to 9.54 s |

The peak no longer grows with the sessions (one assembly's garbage and the one kept book, about 0.85 GB); the last of N waits N-1 assemblies (1.18 s each here). Four readers of one 300,004-row session (not kept):

| | before | after |
|---|---|---|
| latencies | first 3.60 to 3.64 s, median 10.8 to 10.9 s, last 14.4 to 14.6 s | all four at 3.57 to 3.62 s |
| assemblies, peak heap | 4, 1,597 to 1,599 MB | 1, 1,128 to 1,155 MB |

What is left: the rows of an unkept session are read, whole, by each assembly in turn (300,014 rows a read at 300,000 rows; the store's cost not measured); the assemblies of different sessions queue (a waiter waits as long as the one in front);
a graded read of a guarded book still walks twice; the estimate is still low for sessions with about one act a row (step 1, next).

## 7. After the estimate (2026-11-15, step 1 built)

The estimate is counted: summed from what the walk keeps, where it was 12 KB + 3,000 bytes a row + twice the rows' bytes (the guard's book 4 KB + 1,600 + twice).
Built on the branch `book-estimate` (`usecase/session_activity_estimate.go`; the account of what is counted and the constants is in `docs/2026-11-13-design-activity-assembler.md` §8, decision 8).

- **What is counted.** The rows (count, step rows, variable bytes), the session's actors, the acts and activities the walk made, and the bytes of the strings they hold (kept as each
  activity settles, so counting costs only what changed). Each count has a named constant: the sizes of the structs (`unsafe.Sizeof`-pinned by a test) and a measured part for what they point at.
  The walk's fold keeps two copies of each act and activity (the walk's and the settled one), the guard's book one.
- **Held to a deterministic size.** A sizer in the tests adds up every allocation reachable from a kept entry (struct sizes, string and slice lengths, a shared object once; no heap reading). Against it, estimate over
  kept, for the long ledger, small turns, tool-heavy, tiny steps, payloads of 500 bytes, large payloads (20 KB, and 50 KB with 3 steps) and the long ledger with 400 actors, at 2,000 and 6,000 rows:
  the walk's fold 1.07 to 1.32 (the large 20 KB payloads the top), the guard's book 1.04 to 1.25; the captured fixtures (9 to 69 rows, where the fixed part dominates) 1.08 to 1.38 and 1.05 to 1.42.
  The test holds every shape to at least 1.0 and at most 1.4 (the fixtures to at least 1.0). The GC-based figure (the measure tests, the book live, 4,000 and 12,000 rows) is the estimate over the heap: 0.94 to 1.30 for the walk's fold and 0.93 to 1.10 for the guard's book. It is under 1.0 (0.93 to 0.99)
  for the shapes of small objects (small turns, tool-heavy, tiny steps, at 12,000 rows): the sizer reads 8 to 11% under the heap there (size classes) and the estimate is 6 to 10% over the sizer. A few percent under the heap
  there, against 0.55 to 0.69 for the old estimate (section 3), is the margin the ruling's test (floor: the sizer) leaves; raising the figures to the heap would put the long ledger and the large payloads at 1.3 and above.
- **What the guard decides from.** Before the walk the acts are not known. It decides from the rows' counts (exact, and a lower bound of the estimate) and, for a session assembled before, what that assembly counted a row at.
  A book it lets through that the count then finds over the budget is served with its walk's state let go and not kept (counted in `oversized`), and the next assembly is the guard's from the note.
  Before, the decision and the put compared the same formula, so the case did not arise. It costs one walk of the fold, once, for a dense session the rows alone do not show to be (the cold fold is 11 us a row).
- **The fold's time.** The same benchmark and the same fixture on the branch before and after, three runs each, load average 3.2 to 4.9 (`BenchmarkTheViewsHeadMoving/rows=10000/.../fold/budget=1GB`, 300 reads each): view/ledger 161 to 164 us before, 156 to 162 us after;
  view/activity 426 to 436 us before, 417 to 433 us after; at 100,000 rows view/ledger 510 to 529 us before, 502 to 522 us after, view/activity 4.05 to 4.08 ms before, 3.97 to 4.04 ms after. The cold fold of the long ledger (`keptBook`): 11.3 to 11.4 us a row before, 11.0 to 11.1 after (10,000 and
  100,000 rows, three runs). Counting is not measurable beside the walk, so it is counted, not tabled.
- **How many rows fit in 256 MB**, from sessions of 12,000 rows (the estimates and the sizer are linear in the rows past a few hundred); the rows where a book stops being kept, by the old estimate, the counted estimate, and what the books keep (the sizer):

| shape | walk's fold: old / counted / kept | guard's book: old / counted / kept |
|---|---|---|
| long ledger | 73,276 / 66,894 / 80,939 | 118,639 / 107,064 / 132,187 |
| small turns (4 rows a turn) | 83,620 / 59,269 / 65,414 | 148,350 / 104,176 / 113,743 |
| tool-heavy (3 tool steps a turn) | 82,084 / 53,919 / 59,044 | 143,581 / 93,287 / 99,919 |
| tiny steps (12 tool steps a turn) | 80,333 / 48,658 / 52,936 | 138,308 / 82,914 / 87,612 |
| payloads of 500 bytes | 56,990 / 42,206 / 48,772 | 81,111 / 66,564 / 73,862 |
| large payloads, 20 KB | 4,245 / 4,399 / 5,790 | 4,342 / 6,095 / 6,800 |
| large payloads, 50 KB, 3 steps | 1,579 / 1,726 / 2,031 | 1,592 / 2,402 / 2,642 |

  The old estimate kept books past what 256 MB holds for every shape but the long ledger and the large payloads (80,000 to 148,000 rows of the tool-heavy shapes against 49,000 to 100,000 kept); the counted one stops them before, by 5 to 25% (the margin of the ratio above).
  For the long ledger it is lower than before (66,894 against 73,276): the old figure was fitted to that fixture alone and the counted one is a little above what that book keeps (80,939).
- **Existing tests that changed**, each because the estimate is not the number it was, none because a behavior did (listed for the coordinator, who ruled the estimate must be true):
  - `session_activity_bound_test.go`: `oneBook()` (the fixture's book: 34,096 bytes old, 58,625 counted; the budgets the tests build from it follow), `TestABookOverTheBudgetIsServedAndNotKept` (its budget, one byte under the guard's estimate: now read from the counted guard's), `TestForgettingABookFreesItsBytes` (the book's bytes it expects: the counted ones). Assertions unchanged.
  - `session_activity_falls_test.go`, `session_views_served_test.go` (three places) and the floor test beside it: a budget "one byte under the walk's estimate" cannot be said from the rows: the books are now built over the guard's book's estimate with the session's note set (`guardedBooks`), which is the state the guard decides from after a first assembly. Assertions unchanged.
  - `session_activity_guard_test.go`: `TestTheGuardAtTheBoundary` (the boundary of the walk's fold is the counted estimate: 1,050,554 bytes for the 277-row session, 877,602 old; the over case is a noted session whose guard's book, 625,973, just fits: 472,340 old) and `TestASessionGrowingPastTheBoundary` (same assertions, the figures from the counted estimates). A new test, `TestADenseSessionTheRowsDoNotShowIsHandledOnce`, holds the handled case.
  - `session_activity_long_test.go`: `TestTheBookEstimate` logs the counted estimates (no assertion). `session_activity_gate_test.go` (mine): its setup asserts the counted estimates.
- **The grades' one walk** did not come for free: the guard's walk is made inside the assembly, where the grades are not read, and a graded read still walks the reference again (1.2 s against 0.6 s at 100,000 rows). Still parked.
