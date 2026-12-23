# The second store branch (plan, 2026-11-23)

**Plan · proposed · `backend`'s · for the coordinator, with four questions for the owner · read against `main` at
`3e64193b` and `store-fixes` at `fed394a0`.** `store-fixes` (`docs/2026-11-20-plan-store-branch.md`) is frozen until
its merge after 4 December, and the rows that wait for the store branch after it are collecting in `docs/bugs.md`. This
is their plan: every such row, an order that gives each store one schema change rather than several, the decisions
that are the owner's, and what the branch inherits from `store-fixes`' checklist. Each fact says whether it was read in
the code or the backlog (READ), measured (RAN, with where), or inferred (INFERRED). Nothing here was run for this plan.

## What the branch holds

These are the rows `docs/bugs.md` marks for "the next store branch", "the first store branch after `store-fixes`
merges", or "the store branch's next batch" (READ, on both `main` and `store-fixes`), and the store-window items no
branch has taken yet. A row already built on `store-fixes` closes at its merge and is not here (K-63, K-60's items 6
and 7, K-69, K-79, K-82, K-83, the held-call answer H5, the partition's erasing mark, and the Activity figures' newest
steps, d2717549).

| # | row | size | what it changes, on which store | depends on |
|---|---|---|---|---|
| 1 | **The give-up margin widens with the measured skew** (P2, the coordinator 2026-11-22) | S | the runtime only: a resident is given up at LeaseTTL/12 + \|offset\| before its lease's end, capped at LeaseTTL/3. No store changes. | `domain.StoreClock` and the offset reading (`store-fixes`, pull request 589) |
| 2 | **The four places the stores differ, the dead code, `ParkHolds`' terminate clause** (P3, the store window's step 1, the owner's yes 2026-11-16, never built) | S each, M together | (a) `EnsureRootInstance` stores a root on Postgres, a procedure; (b) an empty message id refused `req.invalid` on all three stores, or in the domain before any; (c) an outbox row with no body stores no blob on Postgres, the commit procedure; (d) memory clones the archived session's record. The memory store's `contains` and `containsStr` go. `ParkHolds`' terminate clause **stays** (2026-11-23, RAN): the kernel's terminates (a session's, `TerminateSubtree`, a commit's terminate send to another actor) make a parked actor closing in the same write, each held by a contract case on every store, but a terminate that is only a message reaches the clause: one inserted into the inbox, or one the parking commit sends the actor itself (it stays parked with the terminate due, on memory, SQLite and Postgres). | nothing past `store-fixes` |
| 3 | **Option B: the fork re-keys a step's notes, then the activity note carries the open state** (P2, the coordinator 2026-11-22; the claim of an activity open since far back) | M | B1: `domain.PlanFork` re-keys the ids inside a copied step's notes (memory, SQLite), and Postgres' `fork_session` re-keys `t.notes` as it re-keys entries (a procedure). B2: `arbor.activity` gains the open ids (held calls, owed children; about 40 bytes an id), so a claim of a long-open activity reads one page instead of rebuilding about 8 µs a row (RAN, 2026-11-22: about 0.8 s at 100,000 rows). B2 changes no store; it waits for B1 because a fork must re-key those ids. No schema change: notes are JSON on every store. | `store-fixes`' fork changes (8ef23831, 4b547e9f: the re-key in one pass) |
| 4 | **S3b: `view/ledger`'s cold read bounded** (P2, 2026-11-23), with the console's `last.session_step` for an actor outside the tail (the line ui added to S3b's row) | L | The session step's ordinal without counting every earlier step, then the page read by its cursor. Form (a): a column on the step row (SQLite and Postgres `turn_step`, memory's row), written at the commit from the session's steps counter. Form (b): a count read, a new `CoordinationStore` method. Either way, the view's parts each read a bounded page (S3b's row lists them). **Before the branch opens** (the coordinator, 2026-11-23): that a fork's steps keep their numbers and its counter continues from them becomes a fork contract case on every store, checked, not inferred. | Question 1 |
| 5 | **S3b's fold context stamped at the write** (from S3b's row: a consumed message's sender, a call's tool, the speakers, read today from rows anywhere before the page) | M | Notes on the step that consumes or records each fact, so the page's fold needs no earlier rows. No schema change (notes); the runtime's commit computes them, as it does the activity note. | Question 4 |
| 6 | **K-80: a heal's `other` statement grows with the outbox** (P3, on `store-fixes`' bugs.md, "for the store branch's next batch") | S to M | Postgres: `_stream_backlog_stream`'s `other` (3.1 ms and 996 buffers for one row at 100,000 outbox rows, against 0.04 ms at 1,000; RAN 2026-11-21). Not traced: its plan at 100,000 rows comes first; perhaps an index. | `store-fixes`' K-69 cure |
| 7 | **K-17's remaining Go statements** (P2, the young-plan cells the procedures' setting cannot reach) | M | Postgres: 6 Go cells red on a fresh connection (`v_session_forest` both states, K-22; `v_due_work`; the session read #d69248; the partition count, K-24; `session_head`), each cured by a statement shape or an index, measured by the plan survey. | the survey on `store-fixes`' merged head |
| 8 | **K-59 (e) or (f): a node's idle residents' due work in one read, or on the lease renewal** (P2, ruled 2026-11-19: decided after 3 December on `arbor.runtime.wake.late`) | M | (e) a new store method; (f) the renewal answers it. Each is a store change on every store. | the 3 December count, then Question 3 |
| 9 | **SQLite's commit that closes a session scans the outbox** (P3, row "Three costs that grow with the store"; RAN 2026-11-23, `TestMeasureSQLiteSessionClose`) | S | SQLite only: `maybeCloseSession`'s outcome reads (`outcomePayloads`, twice, and `recordOutcome`'s count) filter `outbox_read`/`outbox_event` through `agent` by `a.session_id`, and both plans are a `SCAN` of the whole outbox: p50 1.16, 1.74 and 10.8 ms at 1,000, 10,000 and 100,000 messages (`store-fixes` the same, 10.8 ms). Read by the row's own `session_id` (the payload read as `outboxReadSelect` and its joins with `WHERE o.session_id = ? AND o.kind = ?`) they seek `outbox_session_pos_idx`: 0.60 and 0.62 ms at 1,000 and 100,000, measured on a local copy of `store-fixes` and reverted. Postgres needs nothing: its three reads in `close_session` and `_keep_outcome` seek (`agent_session_idx`, then `outbox_pos_idx`, 0.005 to 0.03 ms; its close 3.9 ms p50 at 100,000). No schema change past K-82. | K-82 (`outbox_event.session_id`, `store-fixes`) |

Not on the branch, though they name a store: K-21, the fork's whole-table reads, the chain-join, the two plan tests'
custom plans, the general backlog combination and the outbox rows no stream carries (the 2026-11-13 survey's P3 rows,
accepted as they are or waiting for a load that shows them, READ), and the usage index beyond one `FindSessions` pass
(P2 hygiene, "when an app outgrows it", with no measure yet). Each would join a later branch on its own measure.

## The order, and one schema change for each store

`turn_step` is the one table a row here changes (item 4 (a)), and every SQL store checks its tables against a fresh
bootstrap at open (`schema_check.go`): a column or an index added to a store means every database of that store is
deleted once. So everything that changes a table rides in one pull request, and the rest are procedure or Go changes,
which the check does not see. This is one deletion per database, not one per item.

| step | what | stores | schema |
|---|---|---|---|
| 0 | `store-fixes` merges into `main`; the branch is cut from that merge | | |
| 1 | item 1, the skew margin. **On `main`, right after `store-fixes` merges, not on the branch** (decided, the coordinator, 2026-11-23: Question 2) | none | none |
| 2 | item 2, the stores' four differences and the clause | all three | none (procedures and Go) |
| 3 | item 3 B1, the fork's notes, then B2, the open ids in the note | all three (B1); none (B2) | none |
| 4 | **the schema batch**: item 4's column (form (a), decided), and item 6's, item 7's and item 9's columns or indexes if their measures call for one | SQLite, Postgres, memory's row | **one change** |
| 5 | item 4's read side (the page by its cursor, the parts read bounded), then item 5 | the read paths; notes | none |
| 6 | item 8, if the 3 December count calls for it and the owner says yes | all three | none for (f); (e) maybe |

Step 2 goes first because it is small and touches every store, which warms the branch's nightly on known ground.
Option B is next because a measured cost already backs it. The schema batch waits until its index measures are in,
so the indexes join the column in one pull request instead of following it.

## The owner's rulings (2026-11-23, through the coordinator)

1. **Question 1: (a).** The session-step ordinal is stored on the step's row (`TurnStep`, `turn_step`), written in
   the commit that already adds 1 to the session's `steps` counter.
2. **A principle for the stores, in the owner's words:** "anything that can be precomputed should [be]. I'm not
   looking for a highly normalized schema. The pristine model lives in code; the db should include anything it needs
   in tables to optimize for performance and reliability."
   - **Question 4 follows from it:** the fold's context is stamped at the write, as notes on the step that consumes
     or records each fact. Its share is measured first, as recommended.
   - **The line it keeps:** `domain.Step`, what a behavior returns, stays clean. A precomputed fact belongs to the
     stored row (`TurnStep` and the tables), computed at the commit. CLAUDE.md's wording is the coordinator's to
     take to the owner; it is not edited here.

**The plan re-read against the principle.** Each place a read derives, at query time, something the write could
store. A candidate isn't built until its item is: each is measured, and lands in the step its item names (a column
in the schema batch, step 4).

| where | the read today | the candidate the write could store | item |
|---|---|---|---|
| the session-step ordinal | counted from the session's earlier steps on a cold `view/ledger` read | a column on `turn_step` (decided, Question 1) | 4 |
| the fold's context (a consumed message's sender, a call's tool, the speakers) | rows anywhere before the page | notes on the consuming step (decided, Question 4) | 5 |
| a long-open activity's open ids (held calls, owed children) | rebuilt from rows, about 8 µs a row | the ids in the `arbor.activity` note (B2) | 3 |
| a session's outcome (SQLite) | the outbox scanned for `outcome` rows, three times at each close | the session row's `outcome` and a has-outcome flag, written by the commit that emits the outcome; the close reads the row | 9 |
| a stream's heal (`_stream_backlog_stream`'s `other`, K-80) | a statement that grows with the outbox | a per-stream "pumped through" position kept on the binding or a stream row, if the plan of 100,000 rows shows the statement can't be bounded by an index alone | 6 |
| K-17's cells: the partition count (K-24), the session forest (K-22), the due work | counts and walks at read | the partition's session count kept at create and close; a forest depth or root on the agent row; due work as below | 7 |
| an idle resident's due work (K-59 (e)) | a read per resident, or none (a lost notice waits) | an actor's next-due time on its agent row, written by every insert and consume, so (e) is one indexed read | 8 |
| a session's figures (`TallySessions`' counts by state and outcome; "Usage beyond one `FindSessions` pass", P2) | aggregated over the listing's rows on each read | counts by app, state and outcome kept at create, close and archive, in a row of their own | not on the branch: its own measure first |

## Questions for the owner (one at a time)

**Question 1 (decided 2026-11-23: (a)). S3b: how does a page learn its first step's number in the session without counting every earlier
step?** Today `view/ledger` reads the session's whole ledger on a cold read (18 s at 100,000 rows on SQLite, 3.8 s on
Postgres; RAN 2026-11-21), and the step number is one of the five things that hold it there.

- (a) **Stamp the ordinal on the step at the commit.** The store knows it: the session's `steps` counter
  (`domain.CounterSteps`), which every commit already adds 1 to. The rule it meets is CLAUDE.md's "do not add a
  feature-specific field to `domain.Step`". The case for it: the ordinal is the kernel's own count of its steps, not a
  view's, and would sit on the stored row (`TurnStep`), not on what a behavior returns (`Step`). Cost: about 8 bytes a
  step, one column on `turn_step`, written in the commit that already updates the counter. A fork copies steps whole,
  so a fork's steps keep their numbers and its counter continues from them (INFERRED today; a fork contract case on every store checks it before the branch opens).
- (b) **A count read.** A new `CoordinationStore` method, "the steps of a session before a position" (the store has 45
  methods after `store-fixes`). The rule it meets is CLAUDE.md's: a consumer takes the interfaces it uses, and the
  union is the owner's to grow. Cost: a count over an index range on SQL. That count grows with the session, so it
  bounds the read only partly (INFERRED; Postgres counts by visiting the index's entries).
- **Recommended: (a).** It is O(1) at the read and costs a few bytes at the write, and the number it stamps is
  already the kernel's: the console names it "session step", and the meter counts it. (b) moves the count into the
  store without bounding it.

**Question 2 (the coordinator's, not the owner's). Decided 2026-11-23: `main`.** Does the skew margin (item 1) go to
`main` right after `store-fixes` merges, or ride the branch? `main`: it changes no store, and the branch's two weeks of
nightlies would hold a lease-safety cure for nothing.

**Question 3 (after 3 December, only if the `wake.late` count calls for K-59).** Bound a lost notice for an idle
resident by (e), a node's idle residents' due counts in one new store read, or by (f), the lease renewal answering
whether an actor has due work (a bound near the renewal's 10 s, no new read)?

- **The rule:** (e) is a new `CoordinationStore` method, the owner's; (f) changes what an existing method answers.
- **Recommended: (f).** It adds no read and no method, and the renewal already runs once every 10 s per node. The
  numbers are on K-59's row (RAN 2026-11-19 and 2026-11-23).

**Question 4 (decided 2026-11-23: (a), from the owner's principle). S3b's fold context: stamp it at the write, or read it by id?** A page's rows need facts written
anywhere before them: who sent a message the page's steps consume, which tool a call named, the speakers.

- (a) **Stamp each fact as a note** on the step that consumes or records it, computed at the commit as the activity
  note is.
- (b) **Read each by id** when the page needs it: a message by its seq, a call by its id. These are bounded reads, but
  one or more per page.
- **The rule:** neither adds a field to `domain.Step`, since notes are the step's own typed records. (a) grows each
  step's notes by the facts it consumes; (b) adds reads per page.
- **Recommended: (a)**, with S3a's lesson applied: measure the fold's share at 100,000 rows on every store first (0.47
  s on memory, RAN 2026-11-23), and stamp only what the page's fold reads.

## What it inherits from `store-fixes`' checklist

`store-fixes`' merge checklist (`docs/2026-11-20-plan-store-branch.md`, "How the branch runs", held by the coordinator
since pull request 650) carries over whole, with three changes.

**What carries over:**
- **Each pull request into the branch:** it carries the change on every store it touches, its contract cases, its
  plan tests and its before-and-after measurement, plus a dispatched integration run on its head and the coordinator's
  word.
- **`main` merged into the branch:** at least daily, and at once when a merge touches a store, the commit path or
  `domain/coordtest`.
- **Before the branch merges to `main`:**
  - two weeks of green nightlies on the branch after its last store change, including two Sunday nights;
  - a whole integration run, the plan survey's `all`, and one mutation sweep, all on the branch's head merged with
    `main`;
  - the coordinator's word;
  - the operator note on databases to delete or old procedure signatures to drop.

**What changes:**
- **The branch's name and its nightly.** `stress-branch.yml` dispatches the nightly on `store-fixes` by name. For a
  successor that is `devops`' change, a branch name in a workflow. Proposed name: `store-fixes-2`.
- **No date gate.** `store-fixes` waits for 4 December, the milestone. This branch waits only for its own checklist.
- **One more gate, from item 3:** the activity hook's equal-acts check run over a fork's and an import's notes on
  every store, and the claim of a long-open activity measured before and after, on every store.

**What does not carry over:** `store-fixes`' own item gates (the keyed post's re-measure, K-69's flat probe, K-32's
probe) and its merge note's specifics (`MessageByID`, CLAUDE.md's method count). This branch's merge note says instead
which databases its one schema change deletes.

**Changed 2026-12-23 (the owner: "lets go with your recommendation").** The count is seven green nightlies, not fourteen, counted from the merge of the final store batch (target 2026-12-27; the milestone about 2027-01-03). `docs/roadmap.md`, criterion 3, holds the ruling and the list of what waits until after the milestone; the checklist above is as it was written.
