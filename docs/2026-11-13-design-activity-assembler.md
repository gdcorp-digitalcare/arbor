# The incremental assembler (2026-11-14)

**Design · built through step 4 2026-11-14 · written by the owner with Claude sessions.**

Drafted 2026-11-13, read against `origin/main` (and `origin/ledger-after` for the forward read); its decisions taken by
the coordinator on 2026-11-14 (§8); steps 1, 2 and 3 built 2026-11-14, step 4 2026-11-14, step 6's grades half
2026-11-14 (§9). Line numbers are `main`'s before step 1 (`ca0b673f`)
and drift: the function names are the reference. Where this document disagrees with the code, the code wins; where it
says "not determined", reading was not enough and a measurement or the owner is needed.

## 1. The problem

`view/ledger`, `view/activity` and the step read all start from `ledgerBook` (`usecase/session_activity_books.go:125-158`):
the session's whole ledger in memory and its activities assembled over it. A book is reused only when the session's
head and `bookPrint` (`:165-202`: the actors' status, epochs, receiving, held calls, names, the participants, parks,
retries, the session's status) are both unchanged (`:139-141`). Any new row, and any change of actor state without a
row, discards it: the rows past the old head are read (`:144`), appended to a copy of the whole ledger (`:148-149`),
and `assemble` (`usecase/session_activity.go:356-433`) runs again from the first row.

Measured at a head moved by one row: one view read costs 78 ms and 114 MB allocated at 10,000 ledger rows, and 1.08 s
and 1.17 GB at 100,000. About 85% of it is reassembly. The cost is linear in the session's length and paid per
request, not per change: the console's Ledger and Activity pages poll every five seconds, so each viewer of a running
session pays a full reassembly every five seconds, and two viewers pay it twice when their reads straddle a commit.
The forward read on `origin/ledger-after` (`usecase/session_ledger_forward.go`) keeps the cost: it runs `ledgerRows`
over the whole ledger again (`:36-37`) on top of the book. A floor on how often a book is rebuilt is being built
separately as a stopgap; this brief is the fix.

What a running session costs should be proportional to what changed (the new write, and the activities still open),
not to its length.

## 2. How `assemble` works today

`assemble` is one function over the whole ledger, in five phases. Line numbers are `session_activity.go` unless named.

1. **Setup** (`:357-371`). The read filter, `numberSteps` over every row (`session_ledger.go:586-595`: numbered back
   from the count, so a step's number is stable as the ledger grows), the inline actors (`inlineActor`, `:160-163`,
   from the pinned manifest), and the actors' list (`activityActors`, `:175-189`).
2. **`ledgerRows` over everything** (`:372-375`, `session_ledger.go:630-779`). One `LedgerRow` per step. It is itself a
   fold followed by a fix-up pass: the fold (`:658-740`) builds each row from its write, and the pass after it
   (`:746-777`) amends earlier rows from maps the whole fold filled: a call's result preview, error and duration
   (`results`), its result step (`resultStep`), its state (`states`, from later events), `Open` and a synthetic held
   mark (current held calls). This is the first look-ahead: a row's derived fields depend on rows after it.
3. **The index pass** (`:378-410`). The fork's origin positions; then per row: a schedule firing by its message
   (`fired`), the row that consumed each message (`processed`), every sent row by position (`sentRows`), step rows in
   order, each step's model exchange and HTTP exchanges. `processed` is not look-ahead in practice (a consumed
   message's processed row precedes its step in the same write, `session_ledger.go:688-689`), but `sentRows` is
   read by a step for rows after it in its own write (`:782`, `:919`, `:1549`): the walk's natural unit is the
   write, not the row.
4. **The walk** (`:411-430`). In position order: `step` (`:492-1000`) for every step row, `crash` (`:1578`), `park`
   (`:1679`), unpark, `inboxChanged` (`:1638`), `refusedAtDoor` (`:1659`). The walk keeps per actor its `actorFacts`
   (`:262-279`: the open activity, held calls, timers, children owing a report, crashed, parked, turn open, closing)
   and begins an activity when a turn starts on an actor whose facts are not open (`:505-508`). It makes acts and
   amends earlier ones in place as later rows arrive: a call's result fills the call's act (`result`, `:1346-1406`),
   an answer or approval decision fills the approval act and claims its step (`:543-560`), a served call's turns are
   folded under the asking act (`inlineStep`, `:1512-1576`), a join's end fills its waited act (`joins`), a door's
   refusals are named by the actor's next step (`door`, `:519-526`), an inline child's acts while its parent is idle
   wait for the parent's next activity (`waiting`, `begin` `:463-465`). These are folds: each amendment is to state
   the walk holds open, by id.
5. **`finish`** (`:1744-1866`) and **`settle`** (`:1869-2088`), once, after the walk. These are not folds:
   - an inline child's waiting acts get an activity of their parent's, with the id `parent:<current epoch + 1>`
     (`:1750-1754`), and the activities are sorted by first position (`:1755`). The same list (`m.waiting`) also
     holds an actor's own refusals at the door while it was idle (`refusedAtDoor`), so the synthetic activity is
     the actor's own as often as a parent's (until step 1 its id read the current epoch);
   - every pending model text is flushed (`:1754-1756`);
   - `Needs` comes from the actors' *current* held calls (`:1758-1791`);
   - a started child's act names the child's first activity (`:1793-1803`), a look-ahead;
   - grades are folded in as acts (`judge`, `:2241-2331`), from module state;
   - `settle` (`:1869`) runs once per activity with `last` (is it its actor's newest activity): it assigns unclaimed
     steps to a neighbouring act in the turn, looking both ways (`:1897-1924`), makes the quiet runs, each act's step
     runs, the totals (`+=` on the activity, `:1966-1967`, `:2076-2083`; with `Quiet`, `Turns` and every act's
     `Rest` appended, so it was not idempotent; it also filled the steps no act claimed into the walk's own claims,
     `ab.owner`, which the walk reads: `reply` and `flushPending` claim a step only when it is unowned), each turn's outcome, a crash's
     `Retrying` (looks at later turns and acts, `:1988-2010`), the activity's outcome and `Expecting`, `EndedAt`,
     `Mechanical` (`bookkeeping`, `:2124`), and every act's words (`writeAct`, `lead`/`rest`, `:2085-2087`);
   - the row links (`book.link`, `:1813-1853`) from the settled owners, and a served actor's turns' activity;
   - a turn with no outcome is done, or running when its actor is receiving now (`:1856-1864`).

So phases 2 and 4 are folds with in-place amendments by id; phase 5 is a whole pass that reads both ways and reads
current state. An incremental assembler keeps 2 and 4 as state and turns 5 into a per-activity settle run only for
what is still open, plus an overlay at read time.

## 3. The reads of current state

Every read below is of `GetSessionResult` (the session row, its actors, parks, retries) or the clock, taken at
request time, not of the ledger. Each must move to read time (an overlay) or be shown derivable from the ledger.

| Read | Where | What it decides | Proposal |
|---|---|---|---|
| actors' held calls (`domain.Shown(a).Held`) | `session_ledger.go:638-641`, `:764-773`; `session_activity.go:1758-1791` | a call's `open`, state `held`, the synthetic held mark; an act's and an activity's `Needs` | overlay |
| actor status parked | `session_ledger.go:928-937` (`markOpen`); `session_activity.go:2018-2021` | a mark's `open`; activity outcome failed/parked | overlay |
| parks' `Resumable` | `session_activity.go:2018` | failed vs parked | overlay |
| retries pending | `session_activity.go:2007` | a crash's `Retrying` on the last activity | overlay |
| receiving now (`domain.Receiving(a, now)`: lease and clock) and current epoch | `session_activity.go:1860`, `:1971`, `:2022` | a turn's and an activity's outcome `running` | overlay |
| current epoch in an id | `session_activity.go:1693` (`park` begins `actor:<current epoch>`), `:1753` (`finish`, `<current epoch + 1>`) | an activity's id | derived from the ledger in step 1 (§9): the park row's epoch; the actor's newest turn epoch in the ledger + 1 |
| `Agent.ClosedPos` | `session_ledger.go:735-737` | a row's `closed` | derivable: the closing row is in the write; else overlay (it is set once) |
| an actor exists (correlation) | `session_ledger.go:807`; `session_activity.go:712-718` | a held call served by an actor, `ServedBy` | derivable from spawn rows, or overlay (actors are never deleted) |
| names (`DisplayName`), template, parent, idle limit | `session_ledger.go:870`, `:944-948`; `session_activity.go:446`, `:828-835`, `:866`, `:1096`, `:1192`, `:1412`, `:1534`, `:1563`, `:2169-2178`, `:2333-2398` | an act's and a row's actor name, the act's words, who a send went to, `Expecting`'s order | static after creation except names; keep in state, rebuild the words of an act whose names changed (not determined: whether a name can change after creation) |
| participants and their names | `session_ledger.go:678`, `:334` (`fillSpeakers`); `session_activity.go:142`, `:1616`, `:2357-2380` | speakers, people, a schedule's identity | overlay (names) |
| the read filter (`ReadFilter(r.get.Agents)`) | `session_ledger.go:646`; `session_activity.go:357` | previews shown or not, which actors reach | see §4.6 |
| grades (quality module) | `session_activity.go:60-69`, `judge` `:2241` | judged acts; a second, uncached assembly whenever there are grades | overlay at read time over the settled acts (built, step 6, §9) |
| the manifest | `session_activity.go:150-172` | inline actors, kinds | static per session (pinned) |

## 4. The proposed shape

### 4.1 State kept on the book

Per session, beside the rows it already holds:

- the step numbering (`steps`: pos to session step) and the step rows in order;
- the `ledgerRows` fold's maps (`sentBy`, `speakers`, `states`, `asked`, `results`, `resultStep`, `tools`) and the
  built rows, with an index from call id to the rows that name it;
- the walk's state as it is today (`assembler`'s fields, `:290-341`), kept between folds instead of thrown away;
- per activity a dirty bit and its settled output (`Activity` with acts and words), settled lazily;
- the turn table (`book.turns`, `book.order`), `serves`, `joinAnswers`, and `link` per activity.

### 4.2 The fold

`apply(state, write)`: the unit is a write (the rows up to a fork point, `LedgerEntry.ForkPoint`), because a step reads
the rows after it in its own write (§2.3). The head's rows past the last fork point are not committed to the fold
until their write ends: the same code folds them into a layer only that book holds, and folds them again once their
write has ended (decision 2, as revised). The rule for the whole fold is decision 10 as built: the rows' fold never
amends a row, and the walk amends only its own private state, under its lock, while books hold settled copies that
are never amended.

For a write: number its steps, index its rows (phase 3's per-row work), build its ledger rows (phase 2's fold), amend
the earlier rows its rows name by call id (phase 2's fix-up, done per call instead of over every row: the index from
call id to rows), then walk it (phase 4). Every activity the walk touched (a new act, an amended act, a fact
changed) is marked dirty, and so is the previous last activity of an actor that began a new one (its `last` changed).

### 4.3 Settle without a whole pass

`settle` wrote into the activity (`+=`, appends); step 1 made it rerunnable (§9). It becomes a function from the walk's state of one activity to
a fresh `Activity`, so it can run again. A read settles only dirty activities, plus every activity whose outcome
depends on the overlay (an actor's last, or one with `Needs`). `finish`'s cross-activity steps become state: a
started child's first activity is set when the child's first activity begins; the inline child's waiting acts get
their parent's activity when the parent wakes (as today) or, at read time, an overlay activity (decision 4). The sort
by first position (`:1753`) is kept as an insertion in order.

Cost of a read: the new write's rows, plus the open activities' size, plus the page served. An open activity can be
long (a root that has run for days with a call outstanding), so the bound is the open activities, not O(1); §6 says
what to hold it to.

### 4.4 The overlay

At read time, over the settled output and the built rows: held calls (`open`, `held` marks, `Needs`), parked and
resumable, retries, receiving now with the current epoch (`running`), names, participants, grades. The overlay
touches only the rows and activities its inputs name (held calls by id, actors by id), and reads the same
`GetSessionResult` the read already makes. The print (`bookPrint`) stops deciding whether the book is reused; it only
says whether the overlay changed.

### 4.5 Memory, eviction, concurrency

The book already keeps the whole ledger (`bookEntry.rows`, `:51`); the assembled state adds the built rows and acts,
which it holds today too. The walk's maps are new. Measured in step 2 (§9): a book holds about 2.2 KB a row
retained, 217 MB at 100,000 rows (the 114 MB and 1.17 GB above are allocations, not what is kept); the books are
bounded by bytes since decision 8 was built (2026-11-14, §8): 256 MB a node, the least recently read evicted.

Today a book is never changed once assembled (`:20-22`), so reads share it without a lock. A folded book changes. The
proposal: one mutex per book entry; a fold, the settle of dirty activities and the copy of what a response needs
happen under it; the response is serialised after the lock is released, from copies of the page's rows and
activities only. Two readers at one head do the fold once (the second finds it done). The alternative,
copy-on-write state, costs a copy of the walk's maps per fold, which is the length-proportional cost again.

### 4.6 Callers who may not read the whole ledger

`ledgerBook` bypasses the books for a caller whose filter is not whole (`session_activity_books.go:126-133`), and
assembles from scratch with previews hidden (`shows`). Keep that path as it is (decision 5), measured.

Who such a caller is (corrected from the draft, which called them "role holders reading a part of a session"): the
filter is whole exactly when `Caller.ReadsLedger()` holds (`domain/participant_reads.go:31-35`): an operator, a
service, or a participant whose role is granted `ledger.read` (`domain/caller.go:163-165`). The three views on the
books (`view/ledger`, `view/ledger/{step}`, `view/activity`) are declared for participants holding `ledger.read`
(`httpapi/server.go:787-789`) and each starts with `journal` (`usecase/session_ledger.go:565-573`), which refuses a
caller unless `c.Against(session).ReadsLedger()`. So a role holder reaching the assembly reads the whole ledger, and
one without `ledger.read` is refused before it. The filtered path is reached only where the caller handed in reads
less than the same identity resolved against the session (`Against` rebuilds it from the identity alone), or on a node
built with no books (`u.Books == nil`). As far as the code shows that is rare: no counter or log tells how often it
runs today, so "measured" means adding one before deciding a book per filter.

### 4.7 Archive, purge, fork

Purge already forgets the book (`usecase/purge_session.go:191`). An archived session's ledger comes from its archive
file and stops growing: its book is folded once and never again. A fork is a new session with its own id and
creation, so its own book (the copied rows' `OriginPos` is handled in phase 3 already). A session's creation is part
of the key (`get`, `:88-98`), so an id reused by an import is never confused with the old one.

### 4.8 What a reader holds: an activity's id and an act's index

The console holds an activity by its id (its links `?activity=<id>&act=<i>`, `?acts=<id>#<i>`, `?peek=act:<id>:<i>`;
`mergeActivityPages`' `seen` map, `web/src/design/data/activity.ts:33-37`, on the rule "an id never moves"; the
held-events indicator, `activityNewer`, `web/src/design/pages/session/Activity.tsx:167-178`, which also counts new
acts as the growth of an activity's act list). Step 1 makes the id the ledger's (§9). The index is weaker: an
activity's acts do **not** only grow at the end as the ledger grows. Read from the code (this section's line numbers
are after step 1), the cases that insert,
remove or move an existing act:

- **A pending text becomes the reply.** A model step's text with no call waits as `pending`; at a ledger that ends
  there, `finish` flushes it as a said act (`flushPending`, `session_activity.go:1465-1491`). When a later step of
  the turn replies, the text is the reply's (`reply`, `:1446-1458`): the said act is gone and the replied act is
  appended at the end. At index i a said act becomes a replied act (checked: a text step, then a final step that
  replies), and any act appended between them moves down one.
- **The told text is cleared.** Where the model call's act told the pending text (`p.told`), the reply clears that
  act's text and marks it replied (`:1453`): same index, other words.
- **Judged acts.** Grades are module state, not ledger rows. `judge` (`:2308`) inserts a judged act before the
  first act of a later step (`:2380-2387`), shifting every later act, or appends it at the end (`:2395`), after
  which the walk's next acts at a longer ledger come before it, so its index moves at every growth of its activity.
- **The synthetic activity's start.** An inline child's (or a door's) acts while their actor is idle are an
  activity of their own at the ledger's end (`finish`); when the actor wakes, `begin` puts them first in its new
  activity (`:482`), so their indices hold and (step 1) the id holds, but its `StartedAt` and first position move
  to the actor's own first step, and the activities' order may change (an activity begun between them now sorts
  before it).

Inline folds (`inlineStep`), door refusals, crashes and parks append, and a quiet run is not an act. Nothing sorts
acts after the fact. So `&act=<i>` and the row key `<activity id>#<i>` can name another act after a growth, in the
cases above.

**Decided and built (2026-11-14, console ask S22): a stable key on every act.** Every act of `view/activity` carries
`key` (a string), made where the act is made, from the ledger alone, unique in the session, opaque to the console:

| Act | `key` |
|---|---|
| any act a row's walk makes (a step's heard, said, called, asked, replied, sent, started, noted, changed, closed, refused; an inline child's turn folded under its parent, `inlineStep`; a crash, a park, a door's refusal, from their event rows) | the row's position, then `.<n>` for the n-th act that row made past the first: `812`, `812.1`, `812.2` |
| a said act from a model's text with no call (`pendingText`) | reserved at its step's row when the text is met: the said act it is flushed as (`flushPending`, at a ledger that ends there or at the turn's next model call) takes it |
| the reply that takes a pending text (`reply`) | the pending text's: the said act the shorter ledger showed *is* the reply now (its words, `session_step` and `at` are the text's step); a reply with no pending text, its own row's; where the model call's act told the text (`p.told`), that act keeps its key and the reply is a new act with its own row's |
| a judged act (`judge`) | `grade:<grade id>`; a grade with no id, `grade:<eval>@<version>:<from_pos>-<to_pos>`, with `.<n>` for a second of the same |

The rule for a kind that changes: a page holding the key of an act it showed finds, at every later read, the act that
tells the same thing. A said act that becomes the reply keeps its key (one act replaced by another, the key handed
over); a called act that a later write shows held becomes asked or asked a person in place (the same act, the key
unchanged); a door's refusal gains its step when the actor's next step counts it (the same act). An act with no row
of its own does not exist: the synthetic activity of an idle actor's acts holds acts that each have their row (they
keep their keys when the actor wakes and its next activity takes them); quiet runs are not acts; a served call's
inline turns are folded into an act made at the inline actor's first step. No kind is an exception: the every-prefix
property (`usecase/session_activity_props_test.go`: an act present at a prefix has the same key at every longer
prefix, its kind the same or one of the changes above; keys unique in the session) holds on the 23 captured
fixtures, six generated sessions in the unit suite and 200 once, under every state of the grid. The ordinal is stable
because the walk makes a row's acts in the same order at every ledger that holds the row's whole write, the prefixes
being cut at write ends. Two limits, neither the key's: an act's *activity* can change under its key (an idle actor's
acts move into its next activity, under the same id but for an epoch passing unseen, §9 step 1); and a judged act's
key is only as stable as the grade's id in the quality module. A ledger row links its act by this key too
(`view/ledger`'s `rows[].activity: {id, key?}` and the step read's row, console ask S23, 2026-11-14; the index it
carried before is gone).

For step 4: the fold must produce the same keys. It must keep the per-row count of acts made and the pending text's
reserved key in its state, and a key is assigned when the act is made, never at settle time.

## 5. The proof of equality

The incremental result must equal the from-scratch one, and that matters more than the speed.

- **The reference.** `assemble` as it is today stays the reference, unchanged in behaviour except where §3 says it
  must first become prefix-stable (the two current-epoch ids). That change lands alone, with its own tests, before
  any fold.
- **Every prefix.** A test takes a ledger, and for every write end p folds the writes up to p incrementally and
  compares the served views (`Activity` whole and `Ledger` whole, JSON-equal) with the reference over rows ≤ p. Both
  sides get the same current state, so the test checks the fold, not the overlay. It is quadratic in the ledger's
  length, which is fine for fixtures of a few hundred rows.
- **Current state.** A ledger prefix has no recorded actor state, so the test supplies it: for each prefix, the
  states in a small grid (every actor idle; each actor receiving at its last epoch; each call the ledger leaves held
  held or not; each actor parked, resumable or not; a retry pending), applied identically to both sides.
- **Ledgers to run it on.** Real sessions are not used (decision 6, decided against for now); the input is the
  fixtures' captured ledgers and the generator, and what neither exercises is said (§9, step 2). The node fixtures of `activity_view_test.go` (scripted-model sessions through a whole
  node, about two dozen, the ones that write `cli/testdata/activity/*.json`): the test captures each fixture's ledger
  (the ledger read) as well as its view. `cli/testdata/activity/` holds views, not ledgers, so it cannot be the input.
  `archive/testdata/golden.jsonl` is one archive file. The stress generator (`domain/coordtest/stress/gen.go`) makes
  kernel ledgers with random interleavings but no model items; it exercises the walk's bookkeeping (crashes, parks,
  spawns, interleaved actors), not the acts' words: no model items, so no said, called, replied or pending-text acts,
  no held calls answered by a person, no grades. Real sessions: the play node's archive files would be the best
  input, but they hold real conversations, so using them needs the owner's word and a redaction (decision 6); the
  five sessions in `docs/activity/` kept only their printouts, not their ledgers.
- **Where it runs.** In the unit suite on the fixtures captured as test data (no node needed at test time), so it
  runs on every change to `usecase/session_activity*.go` or `session_ledger.go`.
- **Retiring the reference.** It is kept as long as the views change, since every change to the words or outcomes is
  made twice otherwise; the test makes the two agree. Decision 7.

### How the harness runs

The harness's walks (every prefix, every cut, every position, the harness's whole input set) are most of package
`usecase`'s time under `-race`, so CI runs them apart from the rest of the package. They stay in package `usecase`, whole and
under the race detector, since they reach its unexported state; what sets them apart is their name.

- **The prefix.** Every walk is named `TestWalk…` (`TestWalkEveryPrefix`, `TestWalkTheFoldIsTheLedgerRowsAtEveryCut`,
  …), and no other test is. Subtests keep their names.
- **The check.** `TestTheWalksAreNamedTestWalk` (`usecase/walks_named_test.go`) parses the package's test files (every
  build tag, the integration-tagged walks among them) and fails a top-level test that reaches a walk helper and is
  not named `TestWalk…`, or one named `TestWalk…` that reaches none. A test reaches a helper through any chain of the
  test files' functions, so a wrapper (`equalsReference`, `followMoves`, `foldInputs`, `walkInputs`) counts as the
  walker it wraps. The helpers are listed once, in that test: `prefixCases`, `harnessInputs`, `everyCut`,
  `checkBook`, `cutDiff`, `stateMoves`, `followRowByRow`, `ledgerForwardFrom`. A new walker joins that list; a new walk
  calls one and takes the prefix, or the check fails. CI selects by this prefix: change the check and the workflow
  together.
- **On CI.** The pattern is `USECASE_WALKS` in the `env:` of `.github/workflows/ci.yml`, and
  `go run scripts/goshard.go runsplit "$USECASE_WALKS" match|rest …` runs each side: the walks as a second step of
  the `go (tests)` leg, the rest of `usecase` as its own step of the `rest` leg. There is no `-skip` in CI. The tool
  records each side's names, and the required `go` job verifies that together they ran the package's list exactly,
  each test once; so a walk that lost its prefix would still run, on the other side, and the check above is what
  keeps it on the right one.
- **Locally.** The walks: `go test -race -run '^TestWalk' ./usecase/`. The fast part alone:
  `go test -race -skip '^TestWalk' ./usecase/`. A session that changed something else in `usecase` runs the fast
  part alone; one that touched the assembler, the fold or the harness runs both.
- **The ceilings.** The rest of `usecase` under ninety seconds; the walks' step under five minutes (the rule for any
  `-race` package), and the coordinator is told when it passes three. Both are read from the runners'
  logs, never from a local run: this machine's load moves a local figure by more than the margin.

## 6. The bound

A benchmark and a test, on a synthetic ledger built by repeating a fixture's writes with fresh epochs and positions
(no such builder exists; it is part of step 2):

- fold one new write at the head of a 10,000-row and of a 100,000-row session, then serve a forward read
  (`view/ledger?after=<head before>`, `view/activity?after=`) with one open activity of bounded size;
- the test asserts on allocations, not time (`testing.AllocsPerRun`): the 100,000-row figure is within 1.5 times the
  10,000-row figure, and under a fixed ceiling (proposed: 2,000 allocations and 1 MB for one write and its forward
  read, to be set from the first measurement). Time is reported by the benchmark only, since a test that measures
  wall time flakes on CI's loaded runners;
- the head moves: the benchmark folds a stream of writes, each followed by a read, so a regression that re-walks the
  open activity from its start per write shows as growth.

A running activity that is itself long is the honest limit: its settle is proportional to its own acts. The bound
holds per open activity, and the test states that.

Decided (2026-11-14): the bound is asserted on allocations, not time, with the head moving (a stream of writes, each
followed by a read), the 100,000-row figure within 1.5 times the 10,000-row one; time is the benchmark's report only.

## 7. Build order

Each step keeps `main` shippable.

1. **Make the reference prefix-stable.** The two current-epoch ids derived from the ledger (§3), and `settle` made a
   function that returns a fresh activity instead of mutating it. No behaviour change but the ids. About 150 lines.
2. **Capture ledgers and the equality harness.** The node fixtures write their ledgers as test data; the prefix
   test exists with incremental = reference (trivially green); the synthetic long-ledger builder and the benchmark
   measure today's cost and the retained size. About 400 lines, tests only.
3. **The ledger rows as a fold.** Phase 2 becomes `apply` over writes with the call-id index replacing the fix-up
   pass; `assemble` calls it once over everything, so behaviour is the same; the prefix test now compares a real
   fold. This is option (b)'s work. About 350 lines.
4. **The walk as a fold.** Phase 4's state kept between writes, phase 5 split into per-activity settle plus the
   overlay; still run from scratch per request behind the reference, the prefix test on in CI. About 600 lines. The
   riskiest step: `finish` and `settle` read across activities and both ways in time, and every such read must become
   state or overlay without a difference the fixtures do not happen to cover.
5. **Switch the books.** `ledgerBook` folds the new writes into the kept state instead of reassembling; `bookPrint`
   only decides the overlay; the per-entry lock. The forward read serves from the kept rows. About 200 lines.
6. **Remove the whole passes.** The forward read's second `ledgerRows` over everything goes; grades become an
   overlay, so a session with grades no longer assembles twice. About 150 lines. This is what removes the graded
   session's whole assembly: after step 4, `SessionViews.Activity` still calls `r.assemble(rows, grades)` on every read
   of a session with grades (`usecase/session_activity.go`), the reference's walk from the first row each time, not
   new with the fold and counted since 2026-11-14 (`books.reference.grades`). Step 5's remainder does not touch it;
   step 6 replaces that call with the book's own and the grades placed over its copies (`walkFold.grade`, the fold's
   half, built and held equal to the reference with grades added, removed and replaced, but only the tests fill it).
   *Its grades half built 2026-11-14* (§9, "Step 6"); the forward read's second `ledgerRows` was already gone with
   step 3.

Decided order (2026-11-14): step 1; then the activity forward read (`view/activity?after=`, beside the ledger's on
`origin/ledger-after`); then step 2 (tests only); then 3, 4, 5 and 6, each its own pull request, with the
every-prefix test green at each. For step 4: if the walk as a fold cannot be made equal to the reference at every
prefix without changing what the reference says, stop and report what differs before changing either.

## 8. Decisions

Decided by the coordinator on 2026-11-14.

1. **Fix the current-epoch ids in the reference first, as a behaviour change?** Yes: an activity's id must not
   depend on when it is read, incremental or not. Built as step 1 (§9).
2. **The head's rows past the last fork point: fold them or hold them back?** Decided (2026-11-14): hold them back
   and serve the tail by a from-scratch pass over that tail alone. A write is short, and a partial write's step would
   otherwise be folded twice. *Revised by the coordinator (2026-11-14), as built in step 3:* the tail is not served
   by a from-scratch pass over the tail alone, since the tail reads from earlier rows (a sending step, a speaker, a
   call's tool) and changes them (a result), so that pass is not the reference at that head. The fold commits through
   the last fork point; the rows past it are folded by the same code into a layer only that book holds, and folded
   again, into the fold, when their write ends.
3. **Settle lazily at read time, or eagerly at fold time?** Lazily, dirty activities only: yes. A fold with no
   reader costs nothing beyond its rows.
4. **An inline child's acts while its parent is idle: a synthetic activity at read time, or only once the parent
   wakes?** At read time, as an overlay, with the id fixed by decision 1: yes, so the view at every prefix matches
   the reference (whose start and order for that activity move when the parent wakes, §4.8).
5. **Filtered callers: keep from scratch?** Yes for now, measured (§4.6 says who they are: as far as the code shows,
   rare, and nothing counts them yet); a book per filter only if they are frequent.
6. **Real sessions as test input?** Decided against for now (2026-11-14). Redacted to structure (kinds, ids, items'
   types), as the data handling rules require of real conversations, they would add real interleavings but not the
   acts' words, which is where the assembler's cases are; and the play node's files are under `~/.arbor`, where no
   agent runs anything, so using them needs an export by the operator's session and a reviewed redaction tool. The
   input is the fixtures' captured ledgers and the generator (§9, step 2, says what each leaves out). Reopened if
   step 4's every-prefix test passes on the fixtures and the generator while a real session's view is later found
   to differ from the reference's.
7. **Keep the reference after the switch?** Yes: kept in tests as the specification of the views, retired by
   decision and not by default.
8. **Bound the books by bytes?** After step 2 measures the retained size. Measured (step 2, §9): a book of the
   one-turn fixture's turn repeated is about 2.2 KB a ledger row, 22 MB at 10,000 rows and 217 MB at 100,000 (the
   rows a quarter of it, the assembled book the rest), so 64 sessions of 100,000 rows would hold some 14 GB.
   Built (2026-11-14), bounded by bytes in place of 64 entries:

   - *The bound.* At most `usecase.DefaultBooksBudget`, 256 MB, of books a node (a constant; the root's
     `arbor.WithBooksBudget` sets another, zero or less the default, with no unbounded setting; `arbortest` runs
     with the default). After a put the books' estimates sum to at most it.
   - *The estimate* (`bookBytes`), made once when a book is assembled, off the rows and never by walking the
     heap: 1,600 bytes a ledger row plus twice the row's variable bytes (its payload, its step's entries, notes
     and processed seqs, its strings). `TestTheBookEstimate` logs it beside the live heap a kept book holds: 1.15
     of it at 10,000 rows of the long ledger (22.4 MB kept, 25.6 MB estimated) and 1.16 at 100,000 (221 MB,
     256 MB); over the 23 captured fixtures (each assembled 200 times) from 0.92 to 1.38. So it over-counts by up
     to 38% (the workspace fixtures, whose large step entries the book keeps less than twice of) and under-counts
     by at most 8% (`parked`, `wiretap`). It cannot under-count badly because the book is made from the rows: what
     it holds beyond a fixed share per row is drawn from those bytes (a model's text, a call's arguments), and the
     ratio of two covers the row's own copy and one derived copy.
   - *Eviction.* A put first drops the session's own older book, then evicts the least recently read others
     (a read the books served counts, the floor's held reads among them) until the total fits, never one whose
     session's assembly is in flight (that assembly puts its own when it lands, and it is kept if it fits); when
     the books in flight leave no room, nothing is evicted and the new book is not kept (counted as an eviction).
     All of it under the books' one mutex, inside the put; reads hold pointers to entries, so an evicted book
     still serves the reads already handed it.
   - *What an eviction costs.* The session's next reader pays one assembly from position 0 (the store read from
     0 and the assembly); under the floor, the evicted book's hold is gone with it, so that read assembles at
     once.
   - *A book over the whole budget by itself* is assembled, served to its readers and not kept (`oversized`).
     Every read of that session then assembles from 0; nothing protects the node but the single-flight (one
     assembly per session at a time, the others waiting for it, since a reader with no book in hand cannot be
     served a held one). The smallest protection, not built: keep such a session's floor `until` and its served
     book's read alone (no rows) and refuse, or serve the last view, inside it; at 256 MB it takes a session past
     some 115,000 ledger rows of the long ledger's kind (some 75,000 since step 4 keeps the walk's state, 2026-11-14,
     §9). Since 2026-11-14 the books' guard (§9, step 4) stands before this: a book over the budget only because of
     the walk's state is assembled and kept as it was before step 4, and only a book over the budget by that
     estimate too (past some 105,000 rows of the long ledger's kind) reaches this path.
   - *The gate and the shared flight (2026-11-15, `usecase/session_activity_gate.go`, `ActivityBooks.Gate`, built in the
     root with one place).* The assembly of a book over the budget with the walk's state (the guard's, whether its
     book is then kept or not) enters the gate, which admits one such assembly at a time across the node's
     sessions: it is the reference's walk over every row, and the node's heap held a session's worth of it for each
     at once (about 300 MB a session of 100,000 rows, measured). The decision is made twice: before the rows are
     read, from the session's head (never fewer than its rows) and the kept book's bytes, so a session plainly over
     does not read its rows before its turn; and after, from the rows, which is where a session with few rows and
     large payloads enters (its rows already read, which the gate does not bound), and where a book the fold will serve
     gives its place back. A book refused for placement is known only after its walk and is not gated. An
     assembly runs on a context of its own, and the readers of a session wait on it together: when it ends, a reader
     at the same head and state is handed its book (so N readers of a book that is not kept cost one assembly,
     where each assembled in turn), any other looks again. A reader waiting, at the gate or on the flight, leaves
     when its own context is done, with `unavailable` (retryable); the assembly goes on while any reader is left,
     and the last to leave cancels it (its ledger read or its place at the gate; a walk that has begun is not
     interrupted) and gives the gate back. An assembly that panics is recovered on the flight's goroutine (it
     would take the node down there) and raised again, with the stack taken at the recover, in every reader that
     waited (`flightPanic`), so the edge's recover logs it and answers as it does for any handler; the gate's place
     is given back and the next read starts a new flight. The figure: `books.waiting` (assemblies queued now) and `books.waits`
     (since the node started) on the reflection, `arbor.views.books.waiting` (gauge) and `arbor.views.books.waits`
     (counter). Measured in `docs/2026-11-15-report-oversized-book.md`.
   - *The estimate counted (2026-11-15, `usecase/session_activity_estimate.go`).* A book is estimated from what the
     walk keeps, summed, where it was a table of 3,000 bytes a row: the rows (their count, the step rows among
     them, their variable bytes: `bookShape`), the session's actors, and what the walk counted (acts, activities;
     the bytes of the strings the acts and activities hold, kept as each activity settles: `walkFold.strs`,
     `actStrings`). Each count has a fixed overhead, a named constant made of the sizes of the structs it stands for
     (`sizeLedgerEntry`, `sizeLedgerRow`, `sizeTurnStep`, `sizeAct`, `sizeActivityB`: `TestTheEstimateConstantsFollowTheStructs`
     fails when a field is added to one until the figure follows) and a measured part for what they point at; the walk's
     fold's (`folded`) counts two copies of each act and activity, the guard's book (`guarded`) one. The figures are
     fitted against a deterministic walk of the book's structures (a sizer in the tests: every allocation reachable
     from the entry, a shared one once, no heap reading) over the long ledger, tool-heavy sessions, small turns, tiny
     steps, large payloads and many actors, and `TestTheEstimateIsNeverBelowWhatABookKeepsNorWildlyAbove` holds each
     shape to estimate >= kept and <= 1.4 x kept, the captured fixtures (a few rows) to the floor. *The margin*: the
     sizer does not see the allocator's size classes, so against the collector's heap the estimate is 0.93 to 0.99 on
     the shapes of small objects (small turns, tool-heavy, tiny steps) and up to 1.30 on the long ledger and large
     payloads: the budget bounds an estimate, and can be overrun by about 7% on those three shapes (ruled: the floor
     is not the heap, which would put books that fit out). Counting costs nothing the
     benchmarks see (the fold's time a row, `BenchmarkTheViewsHeadMoving`, below). *What the guard decides from*: before the walk
     the acts are not known; it decides from the rows' counts (exactly, a lower bound of the estimate) and, for a session
     assembled before, what that assembly counted a row at (`ActivityBooks.hints`, forgotten with the session; kept
     only for a session whose fold the count put over half the budget, at most `bookHintsMax` of them, another
     session's note making room at the bound, so the session just counted always has its own; in memory, so a
     restart forgets them). A
     book it lets through that the count then finds over the budget is served with its walk's state let go and not kept
     (`oversized`), and the session's note makes every later assembly the guard's; before the count it could not
     happen, the decision and the put compared the same formula. That one let-through assembly is the fold's walk
     and is not gated (the gate is entered only when the rows' counts, or the note, say over the budget); after a
     restart each dense session is let through once again, several at once unbounded. The grades' one walk is not
     part of it.
   - *Seen by an operator.* The node's reflection carries `books: {held, bytes, evictions, oversized, budget}` (and
     `restarts` since 2026-11-14, decision 10)
     (`domain.NodeBooks`, filled by the root from `ActivityBooks.Reflect` at every reflection), and `views/nodes`
     carries it per node; the metrics `arbor.views.books.held` and `arbor.views.books.bytes` (gauges),
     `arbor.views.books.evictions` and `arbor.views.books.oversized` (counters), read at every sample.
   - *For step 5.* The fold keeps the walk's state beside the rows and the book; re-measure what it adds per
     ledger row (`TestTheBookEstimate`, `TestTheRetainedSizeOfABook`), refit `bookRowBytes` and
     `bookByteRatio`, and revisit the budget. (Re-measured with step 5's remainder, 2026-11-14: unchanged, §9.)
9. **How does a page learn that a read-time overlay changed?** Decided by the coordinator (2026-11-14); built
   2026-11-14 (below the five points). The cursor a view hands
   back is a position and a print of the state the view was overlaid with, `newer: {after, state}`, `state` opaque
   to the page (a short hash). A forward read sends both back (`?after=<pos>&state=<print>`); when the state it
   names is not the node's now, the read also resends the activities the overlay touches (the open ones: a claim's
   `running`, a pending retry, a resumable park, a held call's need) and nothing more. So the page needs no rule
   about frames: it reads forward on any frame and the read says what changed, by position or by state. Grades
   join the print (their count and newest time, or the head a grade was made at if the quality module records it),
   so a judged act is resent when a grade arrives. Cost: one comparison, and when the state moved, the open
   activities' settle, which the floor bounds. The every-prefix test is extended with it: at each prefix, for each
   state of the grid, a forward read from the previous prefix and state reproduces the full read (the harness's
   `prefixCases` walks those pairs).

   To settle when built, read from the code (2026-11-14):

   1. *Is `bookPrint` the right print?* It covers, per actor: id, parent, path, definition, name, instance key,
      status, epoch, final epoch, receiving now (`domain.Receiving(a, now)`, a bool), closed at, and each held
      call's id, reason, connection, tool, prompt, addressee and request time; the participants (whole: id, role,
      subject, audience, scopes, name, joined, left); the parks (whole); the retries' actor ids; the session's
      status. Coarser than the overlay: the session's status (the assembly never reads it; it moves once or twice
      in a session's life, with a row each time), a participant's scopes and join times (a join or leave writes a
      row anyway), a park's fields beside `Resumable` and its failure (written by the park row), and an epoch that
      moved while the actor is not receiving (a claim that lapsed before its first step: `running` needs
      receiving, so nothing served changes); the parent, path, definition and instance never change. None of these
      is frequent: no figure, since nothing counts them; every element that moves often (receiving, a held call,
      a park, a retry) changes a served field of the actor's last activity. Narrower than the overlay: only the
      grades, which the decision adds. The lease and the clock: the print holds `Receiving` as computed at the
      read's own instant, so a lease that lapses with no event flips it at the next read, as long as the print is
      computed per read (it is, `ledgerBook` `:237`) and never kept as of an earlier read; a lease renewed does
      not change it (the expiry is not in the print, only the bool).
   2. *One print for the session, or one per actor?* The overlay touches each actor's last activity (`settle`'s
      `last`: `running`, parked, failed, a retry's `Retrying`) and every activity with a `Needs`; an activity not
      its actor's last is not touched except through `Needs`. So the resend set for a moved print is at most one
      activity per actor plus those with a need. In the 23 fixtures: one to four actors, at most one activity not
      ended and at most one with a need. One print for the session resends every actor's last activity when any
      actor's state moves; a per-actor print would resend one. With a handful of actors the session print costs a
      few activities a change and needs nothing new; a per-actor print (a map of short hashes, or a print per
      actor folded into the cursor) is worth it only for sessions of many actors with frequent claims.
   3. *Under the floor:* a held book is served with the session read it was assembled from (`r.asOf(e.get,
      e.asOf)`), so the `state` handed back must be the held entry's print (`bookEntry.print`), not the print of
      the read in hand. That is coherent: the page's next read names the held print; once the hold ends the book
      is assembled at the node's current state, its print differs, and the read resends the open activities, so
      the change made during the hold arrives one read later. Handing back the current print would tell the page
      it holds an overlay it was never served, and the change would be lost.
   4. *The Ledger view:* its rows read current state too: a call's `open` and state `held`, the synthetic held
      mark and a mark's `open` (`markOpen`: held calls, a parked status), `closed` (`Agent.ClosedPos`, set once
      with the close's row), `ServedBy` (an actor exists), the actors' names, and the speakers' names
      (`fillSpeakers`, the participants). Of these, held calls, parked and names change with no row of their own,
      so view/ledger's `newer` needs the same state print, with the same resend rule over the rows the forward
      read already re-sends for a call or an actor (`refResentRows`' rule: rows naming the call, an actor's open
      marks).
   5. *Reading the grades for the print:* view/activity already reads the session's grades on every read
      (`session_activity.go:62`), and view/ledger's forward read does too (`session_ledger_forward.go:84`), so
      the grades' count and newest time cost no second read; a view that does not read them today (the step
      read) would add one module call.

   **Built (2026-11-14, branch `state-print`;** `usecase/session_view_state.go`, the forward reads, `ledgerBook`**).**
   The five points as built, and what came out differently:

   1. *The print.* `bookPrint` is used as it is, unnarrowed: the coarse elements (the session's status, a
      participant's scopes and joins, a park's fields beside `Resumable`, an epoch moved while not receiving) cost an
      occasional needless resend, never a missed one. `newer.state` is two halves, opaque to the page: the first 16
      hex of `bookPrint` and 8 hex of the grades' chain (since 2026-11-14: each grade, in the order made, digested
      onto the one before; the empty chain's link is the old print of no grade, so no served fixture moved), so the
      node tells which half moved, and whether the grades since a page's print are only added ones. It is computed per read; a lapsed lease flips it with no event (`TestALapsedLeaseMovesTheState`).
   2. *One print for the session.* As proposed: a moved overlay half resends, per actor, its last activity and its
      newest at the cursor, the activities holding its newest turn now and at the cursor, every activity with a need
      now, and every activity a row naming a call no row resolves is a step of (the need the earlier state may have
      shown). A moved grades half resends every activity holding a judged act; when the page's print is no link of the
      chain of grades now (a grade removed or replaced), every activity (below). No per-actor print (`docs/tasks.md`, P3).
   3. *Under the floor.* The held book's `bookEntry.print` is handed back with its session read; a forward read inside
      the hold returns nothing and the held `newer`, and the change arrives at the first read after it
      (`TestAForwardReadOfActivityUnderTheFloor`).
   4. *The Ledger view.* A moved overlay half resends the rows that read current state, from the book's index: the rows
      naming a call no row resolves (its `open`, its state `held`, the held mark the read adds), the rows naming a call
      held now, the rows with a `park` or `failed` mark, and each actor's newest turn now and at the cursor in
      `turns`. Names are left out: an actor's is fixed at its spawn (no route renames one) and a speaker's comes with
      the participant's join row.
   5. *Grades.* Both views already read them on every read; no second read, the step read untouched.

   *Can a grade be removed? Yes; closed 2026-11-14.* Checked in `module/quality`: its `Store` deletes grades in
   `DeleteEval` alone ("removes every version of the app's eval and every grade it took"; the SQLite store's
   `DELETE FROM quality_grade WHERE app = ? AND eval = ?`), reached by the eval's delete route (`routes.go`,
   `Module.DeleteEval`); `PutGrade` replaces a grade on its key (its session, version and window start: a regrade
   moves its time, its value, its window's end); `DeleteRun` takes runs and replays, not grades; a session's purge is
   the kernel's and leaves the module's rows. So a judged act can leave a page, or move, with no ledger row. The
   grades' half is a chain (above): a page's print that is a link of the chain now means only additions since, and
   the resend is the activities holding a judged act; any other (a removal, a replacement) resends every activity, the
   page swapping each in whole, so the applied page is the whole read (`TestARemovedGradeLeavesThePage`,
   `TestAReplacedGradeAndAnAddedOneLeaveThePageWhole`, `TestTheGradesPrintTellsAnAdditionFromARemoval`). A grade made
   with an earlier time than one the page holds (clocks apart between nodes) reads as a replacement: a whole resend,
   never a missed act. A cursor with no `state` is not told of a removal beyond the rule below (the activities
   holding a judged act now).

   A cursor with no `state` (or one the node did not make) moves both halves: a page that holds no print cannot know
   its overlay is current, so it is sent what the overlay touches. `state` without `after` is `req.invalid.params`.

   The property (`usecase/session_view_state_test.go`): from a (state, prefix) pair to the next, a forward read of
   either view from the earlier pair's `newer`, applied to the earlier whole read as the handoff tells the page, is
   the whole read at the later pair, on the 23 fixtures and six generated sessions: the prefix alone, the state alone
   and both, every state with its neighbours in the grid (14,406 moves; every ordered pair, 37,618, was run once with
   the same result). It found three gaps of the rows' own rules, now closed and not the overlay's: an actor's last
   activity at the cursor was not resent when a step of its own, or a new activity of its (an inline child's acts),
   ended its being last, which only a state that reads `last` shows (running, parked); a step no act claimed is linked
   looking both ways in its turn, so a turn that grew may link its earlier unclaimed steps anew (the view/ledger
   forward read now resends them); and the cursor may name a head past the session's snapshot (the ledger is read
   after the session, so a held call's result can be in the rows while the state still holds the call): `newer.after`
   is now never past `GetSessionResult.Head`, and the rows past it come again with their state. One named exception:
   *held resolved*, an earlier state holding a call its rows resolve, which no snapshot does (a hold is cleared in the
   commit that records its result) and the generator's captured state does; the diff is then that row's call and mark
   alone, which the test checks. The epoch passing unseen is in none of the harness's inputs.

   `at_least` (part of the same change): a view read names a ledger position it expects to see (the `seq` its own
   write got back). A held book whose head is behind it is not served when the session's snapshot head, read before
   the books are asked, has reached it: the book is assembled at once (or the reader waits on the assembly in flight).
   At or past the book's head, or past the session's head, the book in hand; so the same position twice inside the new
   hold assembles once, and a position far past the head cannot force an assembly
   (`TestAtLeastPassesTheFloorForTheCallersOwnWrite`).

   Cost: no new store read. The comparison is a string compare; a still forward read of view/ledger at 10,000 rows
   is 16.5 µs and 98 allocations (21 µs and 86 before; `turnsOf` now sorts the turns asked for instead of walking
   every turn), at a moved head 67 ms either way (the reassembly).

Decided (2026-11-14): an act's key (§4.8), built as console ask S22.

10. **The rule for the whole fold.** Decided by the coordinator (2026-11-14), after step 3: nothing folded is ever
    amended. What changes later of an earlier row or act is a fact with a position, read as of a book's head. One
    fold is shared by a session's books, so an older book serves exactly what it served, with no copy and no race.
    Step 3 follows it for the Ledger's rows (facts by call, `foldView.served`); step 4 follows it for acts. Recorded
    with it:

    - *The read lock.* The read lock each served row takes on the fold gets a test with readers and a folding writer
      under `-race` in step 4's pull request.
    - *The suite's ceiling.* `go test -race ./usecase/` stays under ninety seconds; past it, the long walks move to a
      package of their own, never sampled down.
    - *The end-to-end figure* is kept at each step: the Ledger read with the head moving (`BenchmarkTheLedgerRows`),
      112 ms before step 3, 69 ms after it, at 10,000 rows.
    - *A fold that restarts is counted.* A kept book whose fold cannot go on from its head folds again from the first
      row; the books count it (`books.restarts`, step 3 below).

    *The rule as built (steps 3 and 4, 2026-11-14).* Two halves, not one. The rows' fold never amends a row: what a
    later write changes of an earlier row is a fact with its position, resolved as of a book's head when the row is
    served (`foldView.served`). The walk does not hold facts by position: its state (`assembler`, the reference's own
    working state) is private and mutable, changed in place as the reference changes it, under the walk's mutex, by
    the one assembly in flight, and read by nobody else. What a book holds of it is a settled copy of each activity
    (`walkFold.settled`), made at the head it was settled at and never amended afterwards: a later write or a moved
    state settles a new copy for the next book. So a reader at an older head is never changed under it and never
    waits: it holds its copies and takes no lock (`TestWalkReadersOfOlderBooksWhileTheWalkFolds`, under `-race`, with the
    walk's mutex held throughout the older books' reads). Two things a copy keeps of the walk are the walk's own
    pointers, the claims of an act of another activity (`settled`, `owner`): they are compared, never dereferenced.
    What it costs: the walk's state and the copies kept beside the rows, 3.5 KB a ledger row of the long ledger
    against 2.2 KB before the fold (`TestTheRetainedSizeOfABook`), so the 256 MB budget holds some 75,000 such rows,
    not 115,000.

## 9. Built

**Step 1 (2026-11-14).** An activity's id depends on the ledger alone:

- `park` begins an activity (only when its actor has none yet: `f.cur == nil`) at the park row's epoch, the turn
  that wrote it (`LedgerEntry.Epoch`; every store keeps an event's epoch), else the actor's newest turn epoch the
  ledger names (`assembler.lastEpoch`: its steps, its crashed turns' epochs, its parks). Main read the actor's
  current epoch, which moves once it is unparked and claimed again: a later read gave the park's activity the id of
  the actor's next activity, two activities with one id.
- `finish` gives an idle actor's waiting acts (an inline child's, or its own door's refusals) the id
  `<actor>:<lastEpoch + 1>`. Main read `<current epoch + 1>`.
- Same form, `<actor>:<epoch>`. The ids that differ from main's are only those where the actor's current epoch was
  not the ledger's: a park-begun activity read after its actor moved on, and a waiting activity read while its
  actor was claimed past its last step (a turn in flight before its first step, a lapsed claim, an eviction). No
  fixture's id changed.
- Stable as the ledger grows: the park's always; the waiting activity's while the actor's next turn takes the epoch
  after its newest in the ledger, which is the rule a claim follows. It changes when an epoch passes with no row of
  the actor's (a claim lost before its first step committed and no `turn_crashed` written): the activity that takes
  the acts is then `<actor>:<that turn's epoch>`, since the ledger alone cannot know the skipped epoch beforehand. Step 2's every-prefix test carries it as a named case.
- `settle` derives everything it writes from nothing: it resets the activity's totals, quiet runs, turns, outcome,
  expecting, failure, end and duration, and every act's rest clauses, and fills the steps no act claimed into a map
  of its own (`activityB.settled`, which the links read) instead of the walk's claims. Settling twice gives the same
  activity (`TestSettlingTwiceGivesTheSameActivity`); one run's output is unchanged.

**Step 2 (2026-11-14).** Tests and test helpers only; no behaviour changed.

- *Captured ledgers.* `writeActivityFixture` (`activity_view_test.go`) also writes, under `ARBOR_WRITE_LEDGERS=1`,
  each fixture session's inputs to `usecase/testdata/ledgers/<name>.json`: the session row, its actors, parks and
  retries as `GetSession` read them, the read's instant, every ledger row (`domain.LedgerEntry` as Go encodes it,
  read back and encoded again to the same bytes before it is written; `TraceContext` blanked, random per run and
  never read by the assembly), the grades, and the activities and actors view/activity served at that instant. A
  workspace's commit reads as a fixed hash and a test's temporary directory as a path of the same length, so a
  preview cut from the rewritten rows is cut where the served one was. 23 sessions, 852 KB.
  `TestACapturedLedgerGivesBackItsView` holds that the inputs reproduce the served view, so a capture is whole.
  `team` and `team-closed` churn on a rewrite (their children's ids follow the order of concurrent spawns), as the
  bodies do.
- *The harness* (`usecase/session_activity_prefix_test.go`). A prefix is cut after every row that ends a write
  (`ForkPoint`) and after the head's open write: a write is one transaction, and a step reads its own write's later
  rows. `prefixCases` is every (state, prefix) pair of an input, in order per state, each with its read; a
  candidate (`activityCandidate`) is compared with the reference at every pair (`equalsReference`), the diff named
  by case, activity id, act index and kind, and field (`activityDiff`). The state grid: as captured; every actor at
  rest at its newest epoch the prefix names; each receiving (a live lease, an epoch past its final); the held calls
  the prefix names held; every actor parked, resumable or not; a retry pending for each. `TestWalkEveryPrefix` runs the
  reference as the candidate; `TestWalkTheHarnessCatchesADifference` proves a changed verb, a dropped activity, a moved
  id and a total off by one are caught.
- *Properties at every prefix* (`usecase/session_activity_props_test.go`), on the reference: an activity keeps its
  id; a closed activity (ended, and not its actor's last: `settle`'s `last`) keeps its content; an activity's and an
  act's `pos` never decrease (an act followed by kind, step, call and grade until S22's key). No `pos` or id
  violation besides the named one. Named exceptions, each a case:
  - *epoch unseen* (`TestWalkAnEpochPassingUnseenMovesTheIdleActsActivity`): front's idle acts are `front-1:2`; its next
    turn takes epoch 3 and the acts move to `front-1:3`, the id `front-1:2` gone (step 1's known case).
  - *idle-acts*: an activity of acts alone while its actor was idle (no turn of its own) is not closed though it
    ended: its actor's next activity takes the acts (decision 4). Found with it, in `inbox`: one that begins with a
    door's refusal starts at position 0 (`finish` begins it at `posOfStep` of an act with no step), so it sorts
    first in the session until its actor wakes. A defect of the reference, not changed here (fixed 2026-11-14,
    below; the exception is gone with it).
  - *late-result*: a call's result committed after its activity ended fills the call's act there (its duration,
    "Ran" for "Running", the result step's lesser facts as rest clauses). The generator makes it (a call neither
    answered in its turn nor held); the fixtures do not. The fold must amend a closed activity by call id.
  No grade or child's late report changed a closed activity in these inputs: the fixtures' grades land in the
  actor's last activity.
- *Inputs.* The 23 captures, and `genLedger` at six seeds of 30 writes (run once at 200 seeds of 40 writes: the
  same exceptions, nothing else). The generator makes model calls, held calls answered by a client, peer sends,
  crashes and parks, turns of several steps and an open head write; it does not make the acts' words beyond
  "lookup" and "done", approvals decided by a person, spawns, children, joins, inline children, door refusals,
  timers, schedules, workspaces, relays, copies, grades, or more than one participant. The fixtures cover those,
  one session each.
- *The long ledger* (`usecase/session_activity_long_test.go`): `repeatedLedger` repeats the one-turn fixture's
  customer turn with fresh positions, seqs and epochs. The reference, on this machine (loaded by other sessions):
  from scratch, 144 ms, 90 MB and 693,000 allocations at 10,000 rows, 1.7 to 2.2 s, 923 MB and 6.9 million at
  100,000; one write at the head then a view/activity read, the same (the book is assembled again: 144 ms and
  93 MB, 1.7 s and 945 MB). Retained (`TestTheRetainedSizeOfABook`, live heap after a forced collection): 5.8 MB of
  rows and 15.9 MB of book at 10,000 rows, 58 MB and 159 MB at 100,000: about 2.2 KB a row.
- The whole adds about 8 s to `go test -race ./usecase/` (13 s to 21 s, measured on a loaded machine).

**The door refusal's position (2026-11-14).** The activity `finish` makes of an idle actor's waiting acts began at
`posOfStep(acts[0].SessionStep)`. A refusal at the door has no step until the actor's next step counts it, so when
that activity began with one its first position was `stepPos[0]`, 0: it sorted first in the session (in `inbox`, at
the cut after the `refused_at_door` row, 36, `inbox-2:6` came before every other activity) until its actor woke. Its
`started_at` was already right (the act's own `at`, the event row's time). Fixed: an act with no step begins the
activity at its own row, `rowPos` (the event row's position, which `refusedAtDoor` keeps); an inline child's act
still begins it at its step's row. `TestWalkAnActivityBegunByADoorRefusalSortsWhereItHappened` holds it on `inbox`.
The served bodies did not move: no captured fixture was captured while such an activity was waiting (`inbox`'s
actor woke before the capture), so none of `cli/testdata/activity`, `usecase/testdata/ledgers` or
`testdata/views` changed. The forward read's `firstPos` comparisons (`newest`, `firsts`) read the right position
now; its tests pass unchanged.

The *idle-acts* exception is gone, not narrowed. The growth it also named (the actor's next activity takes the
waiting acts under the same id, decision 4) is no violation: the waiting activity is always its actor's last at the
read that holds it, so it is never closed, and the only case that broke "closed" was the wrong sort, which put an
earlier activity of the actor's after it. `expectedViolation` names one exception now, *late-result*, beside the
*epoch unseen* case of the ids property.

**A closed activity never changes, with one exception.** A late result (a call's result committed after its
activity ended, in a later turn's step: a call neither answered in its turn nor held) fills that closed activity's
act: its duration, "Ran" for "Running", the result step's lesser facts as rest clauses. A forward read resends the
activity, through the call's rows (the result's step links to the act that tells it, so the activity is resent).
The every-prefix test asserts the change is exactly that (the *late-result* case: the earlier activity with every
call act that gained a result taken from the later read is the later read); it does not read forward. What asserts
the resend: `TestWalkAForwardReadResendsAClosedActivityALateResultFilled`
(`usecase/session_activity_forward_internal_test.go`: gen-1's late result, the read forward from the cut before
it sends `back-1:1` again, equal to the whole read's, the result in its act), and in general
`TestWalkForwardReadsOfActivityFollowGeneratedSessions` (forward reads applied row by row equal the whole read at
every head, on generated sessions that make late results).

**Step 3 (2026-11-14): the Ledger's rows as a fold.** `usecase/session_ledger_fold.go`; the book's side in
`session_activity.go` (`activityBook.fold`, `servedRow`, `callRows`, `markedRows`, `assembledOver`), `ledgerBook`
(`session_activity_books.go`) and the forward read (`session_ledger_forward.go`). `ledgerRows` is unchanged and stays
the reference: the filtered caller's path (decision 5), the page-scoped passes (the newest page, the step read, the
actor read) and the specification the tests hold the fold to.

- *What the fold keeps* (`ledgerFold`, one per session, shared by its successive books, written under its mutex by
  the one assembly in flight): every row as its own write made it, never written again; each row's last position in
  its write (`spans`); what `ledgerRows`' pass carries forward (a message's sending step and speaker, a call's tool,
  the processed rows waiting for a step); the facts by call, each with its row's position (a state from an event,
  a hold's request kind, a result by actor and call with its step); the calls named and not resolved; the index
  (rows by call, an actor's rows with a held, park or failed mark, the parked rows); and the rows whose fold missed an
  actor or participant (`stale`). A book holds a view (`foldView`): the fold's first n rows, its head then, a layer
  for the head's open write, and the read it was made for.
- *How a later write amends an earlier row:* not by writing it. The fix-up pass becomes facts appended at greater
  positions, and a row is resolved when it is served (`foldView.served`): its calls' result preview, error and
  duration, state, result step (held read as done) and the held mark's detail are the newest facts at or before the
  book's head. So an older book sharing the fold serves exactly what it served before
  (`TestWalkAnOlderBookKeepsItsRowsAsTheFoldMovesOn`) with no copy of the rows per fold. This differs from §4.2, which
  amended the rows by call id in place: in place, a book read while the next one folds would race on the rows or
  show the next head's facts.
- *Each read of current state:* held calls (a call's `open`, its state `held`, the synthetic held mark) and a mark's
  `open` (held now, or its actor parked) are an overlay on the rows served, and on the index (the rows a held call
  marks, `foldView.extra`); `closed` is an overlay too, the row of the actor's own whose write holds `ClosedPos`
  (≤ one row a closed actor), not derived, since a snapshot can be behind its ledger; the names (an actor's, a
  speaker's), a peer send's `via` and `ServedBy` are kept as the fold read them, which is exact because each is fixed
  once its actor or participant exists, except where the fold did not find it (the session read before a commit that
  spawned a child or let a participant join and speak): those rows are `stale` and read again at serving and for the
  walk. The read filter: the fold is for whole readers only.
- *The walk* still runs from scratch over the book's rows (this step's scope): it reads every row as folded, since it
  reads none of the fields the facts or the overlay set, except the close and the names, for which it gets the served
  rows (`foldView.walked`). The every-cut test holds the walk over the fold equal to the walk over the reference.
- *The tail* (decision 2, as built): the fold commits through the last row with `LedgerEntry.ForkPoint` (the last row
  one kernel transaction added); its `head` is that row's position. The rows past it are folded by the same code into
  a layer of the book's own, reading through to the fold and never merged; the next book folds from the fold's head,
  so the write is folded again whole once it has ended. Not "the reference over the tail alone": that pass loses what
  the tail reads from earlier rows (a sending step, a speaker, a call's tool for `woke`) and what it changes of them
  (a result), so it is not the reference at that head. A kept fold is used only when the rows hold its head as a write's
  end (`ledgerFold.within`); else the book folds from the first row, a restart. A cold book folds from the first row with the
  same code, not the reference, and is no restart.
- *Restarts counted* (2026-11-14, decision 10): `usecase.restarted` decides, and `ActivityBooks.restarts` counts a
  kept book whose fold is not folded on: it has no fold (a book of the reference's), or its fold's head is not a
  write's end in the new rows. Neither is reached by the books' own path: every kept book is put with its fold, its
  rows are the next read's prefix as they were folded (a read sees whole writes, a row never changes once read, and
  none commits below a position read), and a fold advances only under its session's single flight before the book
  holding it is replaced; the floor serves a held book without folding, and a fork is another session with books of
  its own. So it is zero in normal running. The node's reflection carries it as `books.restarts` (`GET
  /v1/admin/nodes`, `views/nodes`), the metric `arbor.views.books.restarts` (a counter). Tests
  (`usecase/session_ledger_fold_restart_test.go`): the books' own path (cold, writes, a head past the last write's
  end, the actors moving, a book forgotten) restarts none; each condition driven restarts once, the rows served equal
  to the reference's.
- *Measured* (`BenchmarkTheLedgerRows`, M5 Pro, loaded by other sessions; the long ledger, one five-row write at the
  head, `view/ledger?after=` through the books with no floor): at 10,000 rows 112 ms, 93 MB, 706,000 allocations
  before, 69 ms, 55 MB, 416,000 after; at 100,000 rows 1.41 s, 951 MB, 7.04 million before, 1.13 s, 539 MB, 4.14
  million after. The fold of one write and the forward read's rows from it: 44 µs, 24 KB, 215 allocations at both
  lengths; the reference's pass it replaces, 51 ms and 290,000 allocations at 10,000 rows, 0.52 s and 2.9 million at
  100,000. Step 3 alone leaves the read proportional to the session: the walk, its step numbering and row map, and
  the copy of the whole ledger into the new entry are still made per moved head (step 4 and 5).
- *The bound* (`TestTheFoldOfANewWriteAllocatesForTheWrite`): one write folded and a forward read's rows served at
  1,004 and 10,004 rows, 215 allocations and 24,144 bytes (a run's median) at both, held under 1,000 and 64 KB and
  within 1.5 times; the reference's pass at 1,000 rows is 29,071. The fold alone: an end-to-end read is not bounded yet.
- *What the harness proves now:* the fold carried cut by cut, every row a cut (the write ends and inside every write,
  the open head write as a layer), is `ledgerRows` at every cut of the 23 captures, the six generated sessions and two
  built ones, under all seven states: the rows as served and the index (7,231 cuts,
  `TestWalkTheFoldIsTheLedgerRowsAtEveryCut`); from every write's end, folded from the first row under that cut's state
  and on to the next write's end and to the last row under theirs (2,451 pairs, three states,
  `TestWalkTheFoldFromAnyStartIsTheReference`); 200 generated seeds of 40 writes once (`ARBOR_FOLD_SEEDS=200`, 41 s),
  equal. `TestWalkEveryPrefix`'s candidate is the walk over a fold carried from prefix to prefix; the state property's
  books are folded the same way, every row once along a state's prefixes (asserted), its 14,406 moves equal with no
  exception: *held resolved* is gone (428 moves before), since the generator's held calls now leave with their
  results (`genLedger`). `TestAKeptBookFoldsOnlyTheNewRows` holds that `ledgerBook` folds only the rows past the kept
  fold (`ActivityBooks.folded`). The reference's own exceptions (*late-result*, *epoch unseen*) are as they were.
- *Built ledgers* (`builtFoldLedgers`, twice: as the actors stand, and with the snapshot behind its ledger so the
  workspace is not read): an approval timed out writes later (the call failed, the timer's woke naming the call's
  tool from an earlier write), a hold a person answers three writes after its turn, a hold served by a spawned
  workspace that then closes on its own step, a crash and park in one write and the unpark in a later one, a held
  call left held, and a head whose write has not ended.
- *The estimate:* the fold's per-row state did not move the long ledger's ratio (1.15 of kept at 10,000 and 100,000);
  it added about 4 KB a book whatever its length, now `bookFixedBytes`: over the 23 fixtures 0.95 to 1.35 of kept.
- `go test -race ./usecase/`: 29.8 s before, 37.9 s after, on this machine.
- *For step 4:* the fold's view is the rows the walk reads, in the same order at every head, and a row's position is
  the act key's base, so a walk folded over the same rows makes the same keys; the index (`callRows`, `markedRows`,
  the parked and unresolved rows) and the facts by call serve it as they are; `walked` names the rows whose overlay
  the walk reads. Still whole per moved head: `numberSteps`, the walk's row map, the entry's copy of `all`.

**Step 4 (2026-11-14): the activity walk as a fold.** `usecase/session_activity_fold.go` (`walkFold`, kept on the
rows' fold, `ledgerFold.walk`); the walk split in `session_activity.go` (`walkOver`, the reference: `newAssembler`,
`indexRows`, `walkRows`, `finish`; its lookups through `agentOf`, `isInline`, `participant`; its touches through
`mark`, `markAB`, `place`); `leadFrom` (`session_activity_words.go`). The reference's output is byte-identical (no
fixture moved: `cli/testdata/activity`, `testdata/views`, `usecase/testdata/ledgers`).

- *What it came to differently from §4, and why.* Decision 10 is kept by copies, not by facts per act. The walk's
  state (`assembler`: each actor's facts and open activity, the turns, the acts, the claims, the pending texts, the
  calls, joins, starts, the door, the waiting acts, the index maps) is the fold's working state, changed in place as
  the reference changes it and read by nobody but the fold, under its mutex. What a book holds is a settled copy of
  each activity (`walkFold.settled`: its acts copied, an act's `Served` and `Failure` cloned, its claims, turns and
  steps its own), made at the head it was settled at and shared by every later book until something it reads moves.
  An older book holds the copies it was handed and never takes the fold's lock. Facts by position for every act
  would have meant rewriting each of the walk's amendments (about forty sites) as a fact and a reader of it; copies
  of what changed cost what changed.
- *Each later change, and how it is expressed.* All are applied by the walk at their own row, as the reference does,
  and the activity holding the changed act is marked (`walkTrack.markAct`, by `actAB`, where each act is): settled
  again at the next book, a new copy at that head. A call's result, its answer, approval or timeout, a hold telling
  it asked (claims, `session_activity.go` `step`, the claims loop `m.mark`); a call's result committed after its
  activity ended (the *late-result* case: the same claim, the closed activity marked; asserted by the every-cut
  test); a served call's inline turns (`inlineStep`, `m.mark(fold)`); a join's end (`m.mark(j.act)`); a door's
  refusal counted (`m.mark(a)` in `step`); a boot's task on a started act; a held call's send naming the asked
  act's type; the pending text becoming the reply (the step's activity); `started` re-pointed by a spawn's result
  (the old act marked). Settle-time changes are recomputed on a copy at each settle, never on the walk's state:
  steps given to a neighbouring act, a crash's `Retrying`, the totals, the outcome, the words (`settle` runs on
  `walkFold.temp`, a copy of the activity with its turns its own; the walk's acts take only settle's own outputs,
  which the walk never reads). One thing in the reference was not rerunnable and is changed without changing its
  output: `leadOf` took an act's first lesser fact by shortening the act's own list, so a second settle lost it;
  `leadFrom` takes it from a copy of the list. That is a change to the reference's code (`writeAct` is the
  reference's), not to what it writes: its one caller wrote the shortened list's clauses as the rest, which is what
  `leadFrom` hands back (`TestAnActToldByALesserFactIsWrittenTheSameTwice`, `session_activity_words_test.go`: the
  lead and rest as before, and the same again on a second write, the act's facts untouched).
- *What dirties an activity.* The marks above and `place` (an act made in it, or moved into it: an idle actor's
  waiting acts at its next `begin`); and, read at each book, the overlay: each actor's last activity, an activity
  holding a turn of a receiving actor's epoch, one with a need, one with a started child's act, one given a judged
  act; and every activity whose copy was settled under an overlay (`walkFold.overlaid`) until it settles plain. A
  copy is kept by (the activity, the key of the overlay it was settled under: `overlayKey`); a key that is the same
  and no mark reuses it. Against the forward read's resend sets (decision 9): from each write's end to the next,
  under every state of the grid, every activity that changed was settled again and was resent
  (`TestWalkTheWalkFoldSettlesAgainWhatChanged`: 3,384 changes; the fold settled 3,968, of which 133 the forward read
  did not resend, each unchanged; the forward read resent 6,103). So the resend sets agree with what dirties.
- *Each current-state read* (§3's table), at each book, on the copies (`walkFold.overlayOf`), never in the walk's
  state: held calls as needs (`assembler.needs`, shared with `finish`) on the act's and the activity's copy; parks,
  resumable, retries, receiving now and the epoch, through `settle` itself on the activities the key names (each
  actor's last, a running turn's); a started child's first activity (`walkTrack.first`, else its idle activity) on
  the started act's copy; names and participants are fixed once an actor or participant exists, and a read that
  names one otherwise is not served by the fold (below); grades as judged acts on copies (`judge` takes the list and
  an `edit` that hands it a copy; in the reference the activity itself). Decision 4: an idle actor's waiting acts
  are an activity made at each book (`newActivity`, `idleStart`, shared with `finish`), its id the ledger's, never
  in the fold's state.
- *The reads the walk itself makes of the session* (actors, their definitions and names, participants, closes):
  the walk records the actors and participants it looked for and did not find (`walkTrack.missActor`, `missPerson`,
  and those a stale row names), and each actor's close it walked; a read that disagrees (an actor or participant
  then missed now there, one read changed or gone, a close at or before the fold's head not the one walked) walks
  the fold again from the first row (`walkFold.consistent`, `rebuild`, counted). A session read lagging its ledger
  is that case: the fold walked the write before the snapshot named its child, and the next read rebuilds. The same
  for a row that indexes what an earlier write's walk read without it (`walkTrack.late`): an HTTP exchange of an
  earlier write's step, which the reference reads from its whole index (no store writes one as far as the code reads:
  a tool's exchange is an event on its call's handle, committed with its step and after the step's row).
- *A schedule's firing after its turn is folded, not rebuilt* (2026-11-14). `FireSchedule` posts the message and then
  appends `schedule_fired` in a write of its own (`usecase/schedules.go`), so the root's turn can consume the message
  and commit first; `TestAFiringAfterItsTurnIsFoldedNotRebuilt` forces that order through the memory store (the
  firing's append held while the root's step commits, the views read in the window and after) and shows it real:
  before this change every such tick walked the session's fold again from the first row at its next read, whether or
  not a read fell in the window (the fold walks write by write, so the firing's write always comes after the step's).
  Now the walk records where it read a scheduled message's firing and found none (an activity's cause, a crash
  batch's entry, the heard act's fact: `firedSite`, `assembler.unfired`, the fold's walk only) and the firing's row,
  when it arrives, names the schedule there and marks those activities (`walkTrack.fire`, each slice replaced, never
  written in place, since a settled copy shares it). The reference is unchanged: at a cut between the turn and the
  firing it names no schedule, and after it, the schedule, which is what the fold serves at each
  (`TestALateFiringIsFoldedAtItsOwnRow` through the books, `built-late-schedule` at every cut under every state). The
  order of the two writes is not changed.
- *The fallbacks, counted by cause* (2026-11-14). Every branch that walks the fold again from the first row or leaves
  a book to the reference's walk counts one on the books (`walkFalls`), reflected as `books.rebuilds: {late,
  inconsistent}` and `books.reference: {open_write, older_head, broken, filtered, grades}` (`GET /v1/admin/nodes`,
  `views/nodes`) and the counters `arbor.views.books.rebuilds` and `arbor.views.books.reference` with `books.cause`.
  Where each is: `late` and `inconsistent`, `walkFold.ready` (`advance` false; `consistent` false); `open_write`,
  `older_head` and `broken`, `walkFold.ready`; `filtered`, `ledgerBook`; `grades`, `SessionViews.Activity`. Which can
  happen outside the harness: `inconsistent`, a session read lagging its ledger (the snapshot's actor listing is never
  partial: `GetSession` reads every actor of the session in one snapshot, with no limit, and a whole reader's filter
  passes them all, `ReadFilter.Forest`; actors are never deleted, only purged with their session); `grades`, every
  read of view/activity of a session with grades (until step 6); `filtered`, none today (journal admits only whole
  readers); `open_write`, none (a store's read ends at a write's end); `older_head`, none (a session's next book folds
  on from its kept fold's head, under its single flight); `broken`, none (each store builds a step row with its step,
  an import skips a step row with none, the archive keeps the step); `late`, none found. One test per cause drives it
  and holds the served views equal to the reference (`usecase/session_activity_falls_test.go`).
- *Each read says which path served it* (2026-11-14, console ask S25). view/ledger and view/activity carry `served:
  {by: fold|reference, cause?}`, taken from the same call that counts a fallback (`walkFalls.count`, over one list of
  causes, `bookCause`, whose names are `telemetry.BooksCause…`: a cause counted is a cause served,
  `TestEveryBookCauseIsCountedAndServed`), and kept on the book that call made (`activityBook.served`), so a book served
  again (at its head, or by the floor's hold) says the path that built it. A rebuild (`late`, `inconsistent`) is the
  fold's path (`by: fold`): a one-off whole walk after which the fold goes on from its head, and a lagging snapshot
  costs one per close it lagged, not one per read. A cold first read is the fold's first walk from empty (`fold`), not
  a fallback; a book of the guard's says `reference`/`oversized` while it serves; a filtered caller's book
  `reference`/`filtered`; view/activity of a session with grades `reference`/`grades` while its Ledger says the book's.
  The field is set on the view outside the assembled content (the forward read's equivalence and the fold's
  equalities compare the content). Tests: `usecase/session_views_served_test.go`.
- *The walk's print of an actor compares instants* (2026-11-14): `walkPrint` printed `MaxLifetimeAt` and `CreatedAt`
  with `%v`, so one instant read in another Location, or with a monotonic reading one read had and another not, made
  every read inconsistent; it prints `UnixNano` now (`TestAnInstantInAnotherLocationIsTheSameRead`).
- *The tail.* Not a layer: a book whose rows hold the head's open write (and a book at an older head than the
  fold's, or rows with a step row with no step) is the reference's walk over the rows' fold's view
  (`walkFold.ready` false, counted: `books.reference.open_write`). A store's read never ends inside a write (a write is one
  transaction, and its last row is its end), so it is the harness's cuts inside writes alone; a layer of the walk
  would need its state copy-on-write, which is the walk rewritten.
- *Act keys:* the walk makes them, so the fold makes the reference's (the props test untouched and green; the
  every-cut test compares keys among every field).
- *Step 5's switch landed with step 4, not after it.* Step 4 was to run the fold behind the reference, from scratch
  per request; it does not. The forward-read property (`TestWalkAForwardReadFollowsTheStateAndThePrefix`, 14,406 moves)
  had to exercise the fold's path, not only the reference's, and its books are made the way `ledgerBook` makes them:
  the walk's fold hangs off the rows' fold, `assembledOver` with a fold's view serves the fold's book, and
  `ledgerBook`, which already passed the view since step 3, serves the fold's books in the node. `TestWalkEveryPrefix`
  runs on the fold unchanged. The benchmarks' before sets `ActivityBooks.walk` (a func field only the tests fill) to
  the reference's walk. What remained of step 5 then (the book a read is handed made again at every read, the
  entry's copy of the ledger, `bookPrint`) was built the same day: "Step 5's remainder" below.
- *The proof.* The inputs: the 23 captures, six generated sessions, step 3's two built ledgers, and ten built here
  (`builtWalkLedgers`), under the grid's seven states and a lagging read (the snapshot behind by the prefix's last
  write: the actors it first named, the participants it let join and the closes it made not read). Every cut (every
  row: write ends, inside writes), the book (activities field for field, the links, the turns with their activity,
  outcome and order, the serves, the join answers, each turn's activity and claimed steps) is the reference's:
  11,024 cuts, 4,912 served by the fold (the rest inside writes), 24 rebuilds, all the lagging read's (32 before the
  late firing was folded)
  (`TestWalkTheWalkFoldIsTheReferenceAtEveryCut`). From every write's end, a cold book there folded to the next write's
  end, three on and the last row, under five states: 7,835 (start, cut) pairs. Strides of one to three writes at
  every offset, each head read under one state and again under the next (the state alone moving): 3,708 reads; on
  the second read 2,253 activities were the same copy and 1,916 settled again. Served from the fold alone
  (`walkFold.serve`, the newest page; a test file's since 2026-11-14, which nothing in the node calls): the reference
  at every write's end. 200 generated seeds of 40 writes once
  (`ARBOR_FOLD_SEEDS=200`, 16 s): 152,728 cuts, equal. The named exceptions are as they were (*late-result* in the
  props test, *epoch unseen*); the late result is now a mark on the closed activity, settled again at its head.
- *Built ledgers, per area* (each also under the lagging read): an inline child serving its parent across writes
  and a workspace's coding facts as the act's words (`built-workspace-again`); a spawn and a join that times out,
  twice (`built-join-again`); refusals at the door before the actor's first step, while it works and after
  (`built-door`); a park, an unpark, a park again (`built-parks`); a crash mid-turn and its retry, twice
  (`built-crashes`); timers set and withdrawn, twice (`built-timers`); a schedule's firing after the turn that read
  its message (`built-late-schedule`, folded at the firing's row since 2026-11-14, a rebuild before); an approval
  asked of a person and answered, twice
  (`built-approval-again`); grades for closed activities, one ending mid-activity (`built-grades`), and grades
  removed, replaced and added again at one head (`TestWalkAGradeRemovedAndReplacedAtOneHead`); the relay's
  re-emissions, twice (`built-relay-again`). `TestTheBuiltWalkLedgersMakeWhatTheyAreBuiltFor` holds each shape.
  Two of them found defects of the fold, fixed: `built-door` an idle actor's activity missing when no activity
  existed yet (the book's list was nil); the grade removal a copy with judged acts reused for a read with none.
  Neither was the reference's.
- *Concurrency* (`TestWalkReadersOfOlderBooksWhileTheWalkFolds`, under `-race`): four readers re-read every book
  published so far (whole and forward) while one assembly folds on, each equal to the reference at its own head;
  with the walk's mutex held (by the test since 2026-11-14, the folding assembly stopped at it before its next book;
  the hook that stopped the fold inside its mutex with a channel send is gone), every reader reads every older book to
  the end before the mutex is let go. Nothing in the fold sends on a channel or waits while holding it.
- *The bound* (`TestTheWalkFoldOfANewWriteAllocatesForTheWrite`, the fold called directly): one write folded, the
  newest page of 50 and what changed served: 505 allocations and 266 KB a write at 1,004 and 10,004 rows (held
  under 1,000 and 512 KB, within 1.5 times); the reference's walk at 1,000 rows is 71,024. The honest limit
  (`TestALongOpenActivityCostsItsOwnSize`): an open activity is settled again at each write that grows it, at its
  own size: 508 allocations and 295 KB a write at 15 acts, 11,918 and 6.2 MB at 1,500.
- *Measured end to end* (`BenchmarkTheViewsHeadMoving`, one write at the head, then a forward read through the
  books, no floor, a 1 GB budget; M5 Pro, loaded): view/ledger 74 ms, 55 MB, 420,000 allocations before and
  1.4 ms, 3.6 MB, 6,750 after at 10,000 rows; 0.70 s, 543 MB, 4.18 million before and 16 ms, 33 MB, 61,000 after
  at 100,000. view/activity 70 ms before, 1.8 ms after at 10,000; 0.99 s before, 21 ms after at 100,000. Still
  proportional to the session: the book a read is handed (`walkFold.bookOf`: every activity's copy in one list, the
  links, the turns, the serves; the rows' index), the entry's copy of the whole ledger, the forward reads' loops
  over every activity. That is step 5.
- *The books' size.* The walk's state is kept now: 3.5 KB a ledger row of the long ledger (2.2 KB before), 35 MB at
  10,000 rows and 347 MB at 100,000 (`TestTheRetainedSizeOfABook`, measuring an entry as `ledgerBook` keeps it).
  The estimate is refit: 3,000 bytes a row (1,600) and 12 KB a book (4 KB); 1.13 and 1.14 of kept on the long
  ledger, 1.03 to 1.48 over the fixtures (the workspace's the most over). So 256 MB holds some 75,000 rows of the
  long ledger's kind with the walk's state; a session past it is the guard's (below).
- *The 100,000-row figures and the real budget* (measured 2026-11-14, `BenchmarkTheViewsHeadMoving` with a
  `budget=` dimension, five reads each, M5 Pro at a load of about 28). The 16 ms and 21 ms above were measured under a
  1 GB budget, which keeps the 100,000-row book; under the node's own 256 MB it is oversized at every read
  (`oversized/read` 1.0). Per read, one write at the head then a forward read: view/ledger 23 ms and 34 MB under
  1 GB, 1.68 s, 1.25 GB and 7.3 million allocations under 256 MB; view/activity 28 ms and 35 MB, and 1.67 s and
  1.25 GB. Before the fold (the reference's walk on a kept book, which the step 3 estimate of 1,600 bytes a row kept
  at 100,000 rows under 256 MB): 0.95 s, 544 MB, 4.1 million allocations for view/ledger, 0.87 s and 545 MB for
  view/activity. So past the budget a read now costs about 1.8 times the time and 2.3 times the bytes it cost before
  the fold: the store read from the first row, the rows' fold and the walk's from scratch, and a settled copy of every
  activity, all thrown away (the reference's walk under 256 MB is the same 1.7 s and 1.13 GB: the estimate, not the
  walk, decides oversized). At 10,000 rows the budget changes nothing (1.9 to 2.6 ms either way for the fold). The
  row in `docs/tasks.md` (P1, after step 6) is the cure's; the guard below restores the cost before the fold.
- *The guard* (2026-11-14, `ledgerBook` in `usecase/session_activity_books.go`). The rule: after the store read and
  before either fold is advanced, the books compare `bookBytesOf(rows, raw)`, the estimate a book with the walk's
  state is kept by (12 KB, 3,000 bytes a row and twice the rows' variable bytes, the kept book's sum plus the new
  rows', `bookEntry.raw`), with the whole budget. That is the very figure `put` compares, so the guard can never say
  fits for a book `put` then finds oversized. Over it, the walk's fold is not built (a kept fold's walk state is
  dropped there, `walkFold.drop`, and freed with the books still holding its copies; a session's rows only grow, so
  once past it stays past), and the book is the reference's walk over the Ledger's rows' fold (step 3, kept as
  before): the book as it was before step 4, kept by that book's own estimate (`referenceBookBytesOf`, step 3's
  figures, 4 KB and 1,600 bytes a row, always below the walk's). So such a session's cost, its floor's hold and its
  single flight are what they were before the fold: its book is kept and folded on by the rows' fold, the walk run
  from the first row at each new head. Only a book over the budget by the reference's estimate too is assembled and
  not kept, as before (`oversized`). Each guarded assembly counts `books.reference.oversized`
  (`arbor.views.books.reference` with `books.cause` `oversized`); `oversized` keeps its meaning (a book assembled and
  not kept), and every one of those is a guarded assembly too, so `reference.oversized` minus `oversized` is the
  guarded books kept. The guard's book retains 1.64 KB a row of the long ledger (164 MB at 100,000 rows) against
  an estimate of 2.56 KB (1.56 of kept, `TestTheBookEstimate`): step 3's figures, kept as they were, so 256 MB
  keeps some 105,000 rows of that kind. Tests: `TestTheGuardAtTheBoundary` (a budget at some 290 rows: one write
  under, folded and kept by the walk's estimate, counted as before; one over, the reference's book, the walk's fold
  never built, `reference.oversized` 1; both views the reference's), `TestASessionGrowingPastTheBoundary` (the walk's
  state dropped at the write that crosses, each later head the reference's), `TestABookOverTheBudgetIsServedAndNotKept`
  (its budget now one byte under the reference's estimate). That budget is a changed test input: at the old
  budget, one byte under the walk's estimate, the guard keeps the book the test expected refused, so the budget
  moved below the reference's estimate, and every assertion is kept (`reference.oversized` added beside them). Measured (`BenchmarkTheViewsHeadMoving`, the node's own
  256 MB budget, one write at the head then a forward read, five reads, M5 Pro at a load of 11 to 15; per read):

  | rows | view | before the guard | after the guard |
  |---|---|---|---|
  | 10,000 | view/ledger | 1.37 ms, 3.66 MB, 755 allocations | 1.35 to 1.69 ms, 3.65 MB, 741 to 765 |
  | 10,000 | view/activity | 1.66 ms, 3.70 MB, 744 | 1.39 to 1.44 ms, 3.70 MB, 737 to 742 |
  | 100,000 | view/ledger | 1.47 to 1.51 s, 1.25 GB, 7.31 million (oversized) | 0.67 to 0.82 s, 544 MB, 4.12 million (guarded) |
  | 100,000 | view/activity | 1.51 to 1.54 s, 1.25 GB, 7.31 million (oversized) | 0.69 to 0.80 s, 545 MB, 4.12 million (guarded) |

  At 100,000 rows the bytes and allocations are the figures before the fold (544 MB, 4.1 million); the time is
  below the 0.95 s measured then at a load of about 28. At 10,000 rows the folded path is unchanged.
- *Two of the fold's fields* (2026-11-14). `walkFold.resettled` (the activities the last book settled again) is
  gone from the fold: only tests read it, and they now read a copy that is not the one the last book held (the fold
  hands an activity's held copy on while nothing it reads moved; an idle actor's is new at every book). The
  figures it gave are unchanged (3,961 settled again, 126 of them not resent). `walkTrack.unfired` keeps an entry
  for a scheduled message consumed with no firing row; one whose firing never comes stays, since a firing may come
  at any later write and still names an activity long closed (no settle may drop it). It is bounded by the
  session's scheduled messages consumed with no firing and dies with the walk's state (a rebuild, the guard's drop,
  the book evicted or forgotten), said at its declaration.
- *Test time.* `go test -race ./usecase/` 40 s at this change (38 s without its tests; 67 s once `main`'s newer
  tests came in by the merge, on this machine loaded by other sessions). The long walks (every cut, every start,
  strides, what is settled again, the served page, the bound, the long activity, the 200 seeds) are under the
  `integration` tag (`session_activity_fold_walks_test.go`, `…_fold_bound_test.go`), which CI's integration job runs
  without `-race` (3 s): with them the race suite was past ninety seconds. A package of their own would need the
  harness (which reaches the walk's unexported state) exported. The unit suite still holds the fold at every
  write's end under every state through `TestWalkEveryPrefix` and the state property. Since 2026-11-14 it also runs a
  fixed, named share of the every-cut walk under `-race` (`TestWalkTheWalkFoldAtEveryCutOfTheBuiltLedgers`, the list
  `everyCutSubset`: each of the ten built ledgers under one state, every state of the grid and the lagging read at
  least once; never drawn at random, so a failure reproduces), beside the readers' test; under the integration tag
  every walk stays whole (every input under every state), 5 s without `-race`. Measured that day on this machine, at
  loads of 20 to 111 on 18 cores from other sessions, so the wall time is the load's: `go test -race ./usecase/`
  326 s at a load of 111 and 134 s at about 30 before these tests, 107 s at about 20 after; CPU 252 to 258 s user
  before, 268 s after (the subset about 4 s of it, 1.2 s of wall in parallel). The ninety-second ceiling could not be
  checked on a machine this loaded.
- *For step 5:* (built 2026-11-14: "Step 5's remainder" below) make the book a view of the fold, not a copy (the
  activities, links and turns read under the fold's lock or kept by version), so a read costs its page; keep the
  entry's rows as the fold's; `bookPrint` only decides the overlay; revisit the budget for the walk's state. *For step 6:* view/activity with grades still
  assembles from the first row (`SessionViews.Activity` calls `assemble`); the fold already takes grades (an
  overlay on copies, held equal with grades added, removed and replaced), so step 6 is that call and the forward
  read's second pass.

**Step 6, the grades half (2026-11-14).** `usecase/session_activity_grades.go`; `walkFold.settle` keeps on each
book what places grades over it (`bookJudge`), `SessionViews.Activity` calls `graded` where it called `assemble`. The
fold's state and its settled copies know nothing of grades: `walkFold.grade` and the test seam that filled it
(`judgeOnCopies`) are gone, and so is a copy "settled with judged acts" (`output`'s `judged` key). Revised the same
day (the coordinator's rulings A to E): the first build placed grades under the walk's mutex and only while the walk
was where the book left it, else fell back to a whole reference assembly; a reader of a book taking the fold's lock
broke the rule step 4 was accepted on (a reader of a book never waits on the fold), and the fallback was a silent
whole assembly on exactly the session several people watch. The book now carries what `judge` needs.

- *What the book carries* (`bookJudge`, `session_activity_grades.go`, made by `walkFold.judgeOf` when the book is
  settled, under the walk's mutex, and never changed after). Everything `judge` and the settle after it read of the
  walk's live state, as immutable data: (1) the walk's step rows to the book's head (`judgeStep`: position, session
  step, actor, turn epoch, commit time, the walk's activity holding the step, compared only, with its first position,
  and whether the step changed the actor's state), a capped prefix of `walkFold.steps`, a list the walk only appends
  to (at each book, from the step rows past its end) and starts afresh at a rebuild or a drop, so a later book's
  appends lie past every older book's end; it replaces `judge`'s reads of `stepRows`, `lrows` (the step rows' actor,
  epoch, step and time, which no later row changes) and `stepOf` (set once, when the step is walked), and settle's of
  `stepPos` (`actPos`) and of an activity's `changed` (a quiet run's kind); (2) each actor's open facts as settle
  reads them for its last activity (`lastFacts`: `actorFacts.open` and, when open, `expecting`), in place of the
  walk's `facts` and `calls`; (3) the read the book was settled for (`sessionRead`: the actors, the parks, the
  retries, the clock). Beside it, each settled copy now keeps the two fields of its activity settle reads that it did
  not (`replied`, and `waiting`, cloned only when the activity has a turn that ended waiting); the turns and their
  steps (`stepsOf`) are the book's own (`b.turns`, `b.agentTurns`), and the activity copies are the book's. Its cost,
  measured (`TestTheBookEstimate`, the long ledger): 42 bytes a ledger row at 10,000 rows and 36 at 100,000 (4,001 and
  40,001 step rows: about 100 bytes a step row with the list's slack), nothing measurable an activity (its `waiting`
  is cloned only where it has one; `replied` fits the struct's padding), and a map of the actors' facts a book. The
  books' estimate is unchanged (3,000 bytes a row; kept 35.7 MB against 39.6 estimated at 10,000 rows, 1.11).
- *What the overlay does.* At a read of view/activity with grades (read once per view read, as before), over the book
  the read is handed, from that book alone (`bookJudge.place`): the reference's own `judge` runs over the book's steps
  (`bookSteps`, its `gradeSteps`; the reference's walk is its own, `assembler.window` and `holder`), the activity it
  reads for a step's holder the book's copy (found by the copy's first position and the walk's activity it was
  settled from, `copyIndex`), each judged act placed into a fresh copy of that copy (`settleCopy`: its acts, their
  failures and served copied, its turns copied, its claims naming the new acts); each activity a grade judged is then
  settled again on that copy by an assembler holding nothing of the walk's (`assembler.judging`: `openFacts`,
  `changedAt` and `posOfStep` read the book's capture), as its actor's last when it is the last of its actor's in
  the book's order, and the book's list is cloned with those copies swapped in at their index. Every other activity
  is the book's own copy (the same pointer, asserted). `judge` changed in form only: it reads steps through
  `gradeSteps`, compares a window step's holder with the walk's activity it chose (or the activity it fell back to),
  and asks for the activities in order (`all func()`) only for a grade whose window holds no step of an activity's.
- *No reader takes the fold's lock.* By construction: `place` takes a `*bookJudge`, the book's copies, its turns and
  the grades, and no type reachable from those parameters is the walk's fold, the rows' fold, a fold view, an
  assembler, a book or a mutex (`TestAPlacementHoldsNoWayToTheWalk`, by reflection; the one opaque field allowed is
  an identity's extension data). The counter of placements (`walkStats.judged`) is a counter of its own the books
  share with the walk, never the walk. And at run time: several readers place grades over books at every head of one
  moving graded session (`built-grades-cases`) while one assembly folds the walk on, under `-race`, each placement
  afresh and equal to the reference's with the grades at its own head; with the walk's mutex held by the test (the
  fold stopped at it), every reader places over every book published, to the end, before it is let go
  (`TestReadersPlaceGradesOverTheirBooksWhileTheWalkFolds`, the hold of `TestWalkReadersOfOlderBooksWhileTheWalkFolds`).
  A book whose walk moved on before its grades were placed (a newer head, the same head under another state, a
  rebuild, a drop) is placed over by the fold all the same, served `fold`, counted nowhere, equal to the reference's
  (`TestABookWhoseWalkMovedOnIsStillPlacedOverByTheFold`, replacing `TestABookWhoseWalkMovedOnIsGradedByTheReference`:
  the contract changed as ruled).
- *Every field a grade can change, and how each is reproduced.* The judged act itself (`judge`, `session_activity.go`
  `:2754-2853`: its key, kind, `at`, eval, version, score, threshold, `passed`, grade, refs, window, session step and
  turn; its place in the act list, inserted before the first act of a later step, `:2843`, or appended, `:2851`): made
  by the same code. What `settle` derives from the judged acts, so the copy is settled again: the judged act's `steps`
  (its window's steps of its activity's actor, `:2428`), `pos` (`actPos`; with no step of its actor in its window, the
  window's end, `:2541`) and words (`writeAct`, `:2561`); the activity's `pos` (the max over its acts, `:2542`), its
  `mechanical` (`bookkeeping`: a judged act is not, `:2537`), and for an activity with no turn of its own (an idle
  actor's acts) its `ended_at` and `duration_ms` (its last act's time, `:2531`, `:2556`). Nothing else: a judged act
  claims no step (settle's neighbour fill reads the claims, never the act list), so the links, the turns and their
  outcomes, the totals, the outcome, `needs`, `failure` and a crash's `retrying` are the book's; the swapped book
  shares them (its `turnOf` still names the book's copies, read only by view/ledger's forward read, which is never
  graded). So *`settle` depends on judged acts*: yes, for those fields, and the overlay settles the judged activities
  again on their copies, never the walk's.
- *What is cached.* On each fold's book (`activityBook.graded`), the last book with grades placed over it, by a digest
  of the grades as given (`gradesKey`). A second read at the same head and grades costs that digest. One per book,
  dropped with it. *Counted in the bound* (since the revision): its estimate (`gradedBytesOf`: the swapped list's 8
  bytes an activity, and 3 KB and 1 KB an act for each judged copy) is charged, when it is stored, to the kept entry's
  estimate and the books' total (`gradedCache.charge`, set by `ledgerBook` on the book it keeps;
  `ActivityBooks.charge`), evicting the least recently read other books as a put does; a cache that cannot fit beside
  its book (over the whole budget with it, or the books in flight leave no room) is not kept, the graded book served
  all the same and placed again at the next read; a book no longer kept is charged nothing (its cache lives as its
  readers hold it, as the book does) (`TestTheGradedCacheIsCountedInTheBooksBound`). Measured against the retained
  heap (`TestTheBookEstimate`, the long ledger, ten grades and a thousand, one step of a turn each): at 10,000 rows
  0.08 MB kept and 0.09 MB estimated (1.06), 6.77 MB and 7.18 MB (1.06); at 100,000 rows 0.23 MB and 0.23 MB (1.01),
  6.92 MB and 7.33 MB (1.06); the entry with its cache estimated at 1.28 to 1.36 of what it keeps. A book of the
  reference's (the guard's) is never cached graded: that would be a second whole book outside the budget.
- *The two notions of "the grades changed"*, side by side. The cache's key, `gradesKey`: SHA-256 of the grades' JSON
  in the order given, every field, since `judge` places them in order (two grades on one activity are appended in
  that order; two with no id take their keys `.1` in that order), so an order is part of what it makes. The state
  print's grades half, `gradesPrint` (decision 9): the last link of a chain over the grades sorted by time and id, a
  page's step fields dropped, cut to 32 bits, enough to tell a page its grades moved and whether by additions alone.
  The key is at least as fine: whenever the print's half moves, the key moves, so a cached book is never served for
  grades a forward read was told moved (`TestTheGradedCacheKeyIsAtLeastAsFineAsTheStatePrint`: over the grades axis,
  none, one, two, the first replaced, the first removed, all, none, with two reversed, all reversed and a page's step
  fields set beside it, every one of the 100 pairs). The pairs that move the key and not the print's half are the
  same grades in another order, or with a page's step fields (eight of them); each costs a placement again (the cache
  misses) and nothing else, and each placement is the reference's with its own order. Four of those eight place
  differently (judge's order, the reference's too): a forward read is not told of a change of order alone. *So the
  order is now a function of the set* (the coordinator's ruling, the last pass): the root's hook (`sessionGrades`,
  `gradeOrder`) sorts by the window's first position ascending, the eval's name ascending, then the version's number
  descending and the source's key descending (the grade's key, `Grade.Key`, descending field by field; its version
  is zero-padded, so its bytes count versions as a person does, but the fields are compared, not the key's text),
  `matched_at` out of it; the overlay and the reference receive that same slice. A changed result: two grades of one
  eval at one position were newest-matched first; a regrade that moves only `matched_at` now moves nothing
  (`TestSessionGradesAreOrderedByTheirSet…` on the memory store, SQLite and, under the integration tag, Postgres;
  `docs/console-handoff/2026-11-14-grade-order-and-graded-causes.md`). The eight pairs remain as inputs to the
  key's test, and from the node only a page's step fields could make one (the hook sets none): a changed key from
  the node is a changed set. Grades that do not encode (a score that is not a finite number) have no key: placed
  afresh at every read, never cached, counted (`ActivityBooks.Unkeyed`); no store of the quality module can hold
  one, since every store writes a grade as JSON (`module/quality/store/*/store.go`, `enc`), which refuses NaN and
  infinities, and an eval's threshold is checked to lie in [0, 1] (`module/quality/eval.go:289`).
- *Where the reference's walk is still the read* (`graded`; one cause a read): a book of the guard's (a session too
  large for the walk's fold) or a node with no books, `grades`; a filtered caller's book (its own, for what it may
  read; no route admits one today), counted once as `filtered` by `ledgerBook` and served so (it was counted twice);
  a book the fold's own fallback made (`open_write`, `older_head`, `broken`: none reached by a read of the node's),
  which carries nothing to place grades over, `grades_no_judge`; and a placement that cannot find a judged
  activity's copy in its book (not reached: every step a book captured is held by an activity it copied),
  `grades_not_placed` (`TestAFilteredCallersGradedReadIsCountedOnce`, `TestAGradedReadOfAFallbackBookIsGradesNoJudge`,
  `TestAPlacementThatCannotFindItsCopyIsGradesNotPlaced`). The race path (a book whose walk moved on) is gone. There
  it is the reference's walk with the grades over the Ledger rows the book holds (`walkOver(rows, grades, b.fold,
  b.rows)`) where the book has them; else `assemble` as before. `books.reference` gains `grades_no_judge` and
  `grades_not_placed` (`GET /v1/admin/nodes`, `views/nodes`; no served fixture carries the map); view/activity of a
  graded session says `served: {by: "fold"}` (`docs/console-handoff/2026-11-14-graded-activity-served-by-fold.md`).
  The grades' branch of `assembledOver` and the placements' counter are the tests' now (`assembledOverGraded`,
  `assembledOverCounted`, the seams file); a placement's settles are not counted in the walk's `settles`.
- *A graded oversized session.* Its book is the guard's (the reference's walk over the rows' fold, kept, counted
  `reference.oversized` once a head); each read of view/activity then walks again with the grades over the kept rows,
  counted `reference.grades` once a read: it walks from the first row on every read (the P2 row in `docs/tasks.md`, parked).
  Since 2026-11-16 a read of an over-budget session that is not kept walks once, with the grades in the guard's walk
  (1.2 s against 2 s at 100,000 rows); a kept guard's book is still walked once more, with them, on its first read.
  At 100,000 rows: 1.53 s, 1.07 GB, 8.2 million allocations a read with the head moving (2.27 s, 1.48 GB, 11.1
  million before, when the graded read folded the rows from the first again); 1.34 s, 1.07 GB, 8.2 million
  re-measured after the revision at a load of 9 to 11.
- *The proof.* Inputs with grades: the `judged` capture (the only one of the 23 with grades: two), `built-grades`
  (step 4's: grades for closed activities, one ending mid-activity, a whole-session one) and a new one,
  `built-grades-cases` (`builtGradeCases`, `usecase/session_activity_grades_test.go`; in `builtWalkLedgers`, so every
  walk of the fold runs it, and in `everyCutSubset` under `held`): the capture's refund twice more (four activities)
  with eleven grades, one for each case: on a closed activity; a window ending mid-activity, so at the cut after it
  the activity is open and the act is inserted before later acts; two grades on one activity (one appended, one with
  no threshold and no verdict); a window holding no step of its actor (its act's `pos` its window's end, appended);
  two with no id (keys `grade:noid@1:<from>-<to>` and its `.1`, no value); a threshold not met; the whole session.
  `TestTheBuiltGradeLedgerMakesWhatItIsBuiltFor` holds each shape. The walks (`TestWalk…`, unit suite, `-race`): every
  cut of the three under every state of the grid and the lagging read, the overlay the reference's walk with the
  grades at its cut: 816 cuts, 384 books placed over, the rest the cuts inside writes (`open_write`, the reference's
  with grades); the grades axis, one book at each write's end of each input under each state, its grades moved with
  no row (none, one, two, the first replaced on its key, the first removed, all, none: a grade arriving and one
  replaced or removed between two reads): 2,496 reads, each the reference's, no other activity copied, and from one
  read to the next only activities holding a judged act in either changed; the forward read with the grades as a
  third axis (from each prefix's grades, none, the first removed, the first replaced, one arrived, to the next
  prefix's and between them at one prefix; view/activity told what moved as `Activity` tells it, `movedFor`, now one
  function both call): 9,828 moves, every applied page the whole read; act keys at every write's end (unique in an
  activity, a judged act's its grade's, every key there at every longer prefix). The state print's property
  (`TestWalkAForwardReadFollowsTheStateAndThePrefix`, 14,406 moves) is untouched and green, and every walk of steps
  3 and 4 now holds the overlay (its books' grades go through `graded`). No difference from the reference was found,
  and no exception was added.
- *The warm read* (`TestAWarmReadOfAGradedSessionPlacesNothingAgain`, through the books): the second read at a head
  and its grades settles nothing, places nothing and makes no book (the fold's counts unchanged), the placed book is
  the one in hand, and `books.reference` stays zero; new grades at the same head place them again over the same book.
  `TestAGradedSessionIsTheFoldsAndCountedOnlyWhereTheFoldCannotPlaceIt` replaces step 4's
  `TestAGradedSessionIsCountedAsTheReferenceAtEveryRead`, and `TestAGradedSessionsActivityIsServedByTheFold` its
  served twin: the contract changed, so did the two tests, and nothing else.
- *The bound* (`TestTheGradesOverlayAllocatesForTheJudgedActivities`, integration tag; the head moving four writes a
  placement, ten grades each one turn of the ten activities before the head): the placement (`bookJudge.place`, from
  the book alone) 789 allocations and 91,608 bytes at both 1,000 and 10,000 rows; the whole (digest, placement,
  swapped list) 806 allocations, 94,936 and 99,736 bytes (the list's 8 bytes an activity the only part that grows,
  as the read's own list of its activities does); held within 1.5 times and under 3,000 allocations and 1 MB placed.
  (Before the revision: 743 and 104,808 the placement, 760 the whole.) A thousand grades at 18,000 rows: 71,614
  allocations and 8.2 MB placed: linear in the grades (about 72 allocations and 8 KB a judged activity). A grade's
  window is scanned step by step (`judge`), so one over the whole session costs the session's steps; the long
  ledger's are a turn each.
- *Measured* (`BenchmarkTheGradedActivityHeadMoving`, the node's own 256 MB budget, ten grades on the first turns, one
  write at the head then a forward read, five reads, M5 Pro at a load of 11 to 15; before is `main` at this branch's
  base with the same benchmark):

  | rows | before (the reference's walk with the grades per read) | after |
  |---|---|---|
  | 10,000 | 169 ms, 95 MB, 705,000 allocations | 1.6 ms, 3.8 MB, 1,324 allocations (`reference/read` 0) |
  | 100,000 (oversized: the guard's) | 2.27 s, 1.48 GB, 11.1 million | 1.53 s, 1.07 GB, 8.2 million (`reference/read` 1) |

  Re-measured after the revision (the book carrying what `judge` needs; load 9 to 11): 10,000 rows 1.3 ms, 3.8 MB,
  1,348 allocations (`reference/read` 0); 100,000 rows 1.34 s, 1.07 GB, 8.2 million (`reference/read` 1).

- *Test time* (this machine, loaded by other sessions; CI's figures are read from the runner's log): `go test -race
  -skip '^TestWalk' ./usecase/` 19.6 s at a load of 12; `go test -race -run '^TestWalk' ./usecase/` 87 s at 12 to 14
  (72 s at 11 before this change; 313 s of CPU against 233 s, the four new walks about 80 s of it, the forward read
  with the grades the most); the integration walks 7 s. After the revision: 17 s at a load of 12 to 19 (the three new
  tests under a second); the walks 73 s at 12 to 17 (296 s of CPU); the integration walks 6 s.
- *What remained of steps 5 and 6.* No whole pass is left in a read of a graded session at a head the fold serves.
  What remained was step 5's (the book a read is handed, made again at every read that folded, and cloned once more
  by the graded read's `swapped`; the entry's full copy of the ledger; `bookPrint` deciding reuse), built the same
  day (below). What still remains is a session past the walk's budget: the guard's, walked from the first row per
  head, and per read when graded (the P2 row in `docs/tasks.md`, parked).

**Step 5's remainder (2026-11-14).** `usecase/session_activity_persist.go` (the shared structures),
`usecase/session_activity_fold_version.go` (`walkFold.settle` and the pass that links); `rowLog` in
`session_activity_books.go`. Four parts, committed separately on the branch `assembler-step5`:

- *(b) The entry's rows are the fold's, shared.* A session's books hold one buffer of the ledger's rows (`rowLog`,
  `extendRows`): the book that holds every row the buffer's log has claimed extends it in place, past every other
  book's end (a slice of the same array, longer), and any other copies into a buffer with a quarter of room to grow.
  No reader sees a write (a book reads only below its own length). `TestTheBooksShareTheLedgersRows`.
- *(a) The book is a version of the fold.* What a book of the walk's fold holds (`activityBook.pv`, a
  `bookVersion`) is immutable and shared with the books before and after it: the activities as a list in chunks of
  128 (`actList`: a head copies the chunks it changed and the chunk table, every other chunk is the book before's; the
  idle actors' activities, a book's own, are laid among them by their position, never kept), and the indexes a book
  reads by key (the links, the turns, their activity and order, an actor's turns, the serves and the join answers) as
  stacks of maps (`layers`: a head adds one map of its changes and merges the newest into the one below while it is
  at least half its size, so a key is found in a few maps and a change is copied about log n times; `over` lays a
  book's own changes on a version without keeping them). The fold keeps the version the last book was made at
  (`walkFold.shape`); `settle` settles again only what the walk touched (`walkTrack.dirty`), what an overlay touched
  before (`overlaid`) or touches now (each actor's last, a turn running, a need, a started child) and every new
  activity, and adds to the indexes only what those copies and the turns the walk touched (`walkTrack.turns`, the
  serves and joins it made) change. Readers take no lock of the fold's: a version is never written after it is made
  (`TestWalkReadersOfOlderBooksWhileTheWalkFolds` unchanged and green under `-race`). The reference's book holds the
  same things as plain slices and maps, read through the same accessors (`activities()`, `turn`, `turnAct`,
  `turnIndex`, `agentKeys`, `linkOf`, `servesOf`, `joinOf`). The graded read's `swapped` replaces its judged copies
  in the same list (`actList.replaced`: the chunks it touches are copied, the rest shared), and its estimate
  (`gradedBytesOf`) follows.
  - *Found building it.* The first version only added links and claims, and `TestWalkTheWalkFoldAtEveryCutOfTheBuiltLedgers`
    (built-workspace-again, held) failed at cut 52: an act that serves an inline actor's steps gives them up between
    heads (its range goes from steps 8 to 10 to none), so a version must be able to take a link back; and the first
    claimant of a served step is the first *act* in the first activity, not the last to be settled. A copy that
    leaves out a link, a served link or a claim its old copy made (`walkFold.retracts`) takes the links of every
    activity again (`relink`: the walk's old pass over the whole list, counted `walkFold.relinks`, not reflected);
    the served links are kept with their claimant's activity and act (`servedLink.before`). Both held at every cut
    after.
  - *The tests that read a fold's book.* `bookDigest` and some fifteen other test files read the fields the fold's book no
    longer fills (`b.all`, `b.link`, `b.turns`, ...) through the accessors now (`activities()`, `linkMap()`, ...,
    `session_activity_persist_test.go`): every assertion is unchanged, the digest's text for a book is the same text
    (an extra or a missing link still shows as a line). Two tests that call `bookJudge.place` call `placeOver`, the
    same placement over a book's accessors (`place` stays as the maps' form, the tests' and the harness's).
  - *The new tests.* `TestTheBooksShareTheirSettledActivities` (two books at successive heads of a 4,000-row
    session: all but at most two of the activities are the very same copy, the first chunk of the list is the same
    array, the rows are, a settled turn is the same turn); `TestABookAtAMovedHeadAllocatesWhatMovedNotTheSessionsLength`
    (one write read at 2,000 and at 20,000 rows, the median of 21 reads: 164 KB and 262 KB, 1.6 times for ten times
    the rows; before, the bytes a read takes were the session's, 3.7 MB at 10,000 rows). They are not walks (they do
    not walk the harness: `TestTheWalksAreNamedTestWalk`), so they are not named `TestWalk…`; every walk is the
    existing one, and each is green.
- *(c) `bookPrint` decides only reuse, and the overlay's work is the overlay's.* A book is kept for a session head and
  a print (the actors as they stand, the participants, the parks and retries). It must stay the key, since it holds
  what the walk checks its state against (`consistent`) as well as what the overlay reads, and a participant that
  moved at an unmoved head must not be served the old book. What changed is what a moved print at an unmoved head
  costs: the folded part is reused (the settled activities, the indexes, the rows' fold, the shared rows) and
  `ledgerBook` reads no ledger row for it (a book that holds every row the session read names, `e.head >=
  r.get.Head`, reads none again): a read of the state alone is the overlay's settle over the fold.
  `TestAStateAloneMovingTheBookIsTheOverlayOverTheFold` (an actor parks: no row read, the rows the same array, at most
  three activities settled again of a 2,000-activity list, the first chunk shared).
- *(d) The estimate.* Measured, as the entry is kept when a session is read head by head (the rows' buffer with its
  room to grow, the version kept): 3,503 bytes a row at 10,204 rows and 3,450 at 100,204, with the rows' payloads
  counted once (the estimate's 1.13 and 1.15 of kept; `TestTheBookEstimateHoldsForABookGrownByHeads`, new, which
  also asserts the estimate is never below what is kept), and `TestTheBookEstimate`'s cold book is unchanged (35.7 MB
  at 10,004 rows, 1.11 of kept; 350 MB at 100,004, 1.13): what the versions share is what a book made cold held
  once anyway, and the new state (the index of the walk's activities, the layers) is as large as the maps it replaces.
  So `bookRowBytes` (3,000), `bookByteRatio`, `bookFixedBytes` and the guard stand. One figure was refit:
  `gradedBytesOf`, which charged 8 bytes an activity for the cloned list, now charges the chunk table and the chunks
  the judged copies are in (10 grades at 100,000 rows: 0.08 MB estimated against 0.07 kept, 1.20 of kept, where it
  was 0.23 MB, 3.3; the other figures within 1.06 to 1.22).
- *Measured* (`BenchmarkTheViewsHeadMoving` at 10,000 rows, fold, 1 GB budget, and `BenchmarkTheGradedActivityHeadMoving`,
  one write at the head then a forward read, 60 reads, M5 Pro at a load of 3 to 5; before is `main` at this branch's
  base, the same benchmark, run in a worktree of it):

  | read at 10,000 rows, head moving | before | after |
  |---|---|---|
  | view/ledger | 0.86 ms, 3.68 MB, 749 allocations | 0.15 ms, 94 KB, 693 |
  | view/activity | 1.04 ms, 3.73 MB, 745 | 0.37 ms, 147 KB, 689 |
  | view/activity, ten grades | 1.11 ms, 3.85 MB, 1,346 | 0.44 ms, 255 KB, 1,294 |

  At 100,000 rows under a 1 GB budget view/activity is 4.6 ms and 865 KB a read after (40 reads). The bytes are
  what moved, not the session's: the 255 KB of the graded read are the placement's (ten grades), the rest of both
  reads is the benchmark's own ledger read and the fold's write.
- *Left.* The readers still pass over the activities: `SessionViews.Activity` builds `shown` and its totals over every
  activity (about 0.8 MB at 20,000 activities of the 865 KB), `activityForward` cuts by a binary search of the rows
  for each, `overlaidActivities` and `newestTurns` walk every actor's turns; they are the view's, not the book's, and
  they are why the bytes of a read still grow (1.6 times for ten times the rows). `walkFold.readState` sorts the
  started children at every book and `judgeOf` copies the actors' facts: each is the number of actors or children,
  not of rows. The relinks are not
  counted anywhere an operator reads. The P2 row (parked) stands for a session past the budget: the guard's book is the
  reference's walk over the rows' fold, as before.
- *Test time.* `go test -race ./usecase/` 80 s wall at a load of 5 (311 s of CPU; the figure before this step, 107 s, was at a load of about 20 and could not be held to the
  ceiling); `go test -tags integration -run TestWalk ./usecase/` 5 s.

**The harness's known reach.** The generator does not exercise the acts' wording, approvals, spawns, joins, inline
children, door refusals, timers, schedules, workspaces, relays or grades; the 23 captured fixtures do, one session
each, and only at the prefixes those sessions happen to pass through. The filtered-caller path is uncovered: the
harness reads as an operator, so a caller who may not read the whole ledger (§4.6) is not checked at any prefix.
The rule: when a fold step touches one of those areas, it adds a fixture (a captured session or a built ledger kept
as a named case) for it in that step's pull request, rather than rely on the 23. Step 4 added ten
(`builtWalkLedgers`, its entry above) and a lagging read for every input; step 6 one for the grades
(`built-grades-cases`), which the generator still does not make.
