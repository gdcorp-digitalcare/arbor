# Arbor roadmap

Every open feature, program, design question and decision, and the stability milestone's plan (its criteria and its `ST-n` lines). The defects are in `docs/bugs.md`.

Open, counted from the rows below across the whole file: **3 open P1, 39 open P2 and 41 open P3**, and 29 with no priority in its label (the milestone's criteria and lines, and the owner's notes). A row's priority is the first one its label names (its leading parenthesized notes and bold spans); `TestTheBacklogsCountLinesAreTheirRows` (tests/shipped) holds this line to the rows.

Split from `docs/tasks.md` on 2026-11-20 (the owner, through the coordinator): defects, gaps and hygiene in `docs/bugs.md`, features, programs and decisions in `docs/roadmap.md`, closed rows word for word in `docs/tasks-history.md`. Each row keeps its id (`K-n`, `ST-n`), its words and the heading it sat under, so a link to a row resolves by its id in one of the three.

Every row opens with its triage (owner and the main session, 2026-11-08): a priority,
P0 (breaks a promise the kernel makes, or leaves a failure unexplained; fixed before the
next feature program), P1 (the foundation's proof and its known holes), P2 (real, not
urgent), P3 (later, or when a use case asks); and a type, bug (built behavior that is
wrong), gap (a built feature with a hole a user can fall into), feature, hygiene (tests,
documents, code shape), decision or deferred. A row that bundles a design's left-outs
carries the priority of its most pressing item and names it. The order inside a
priority is not meaningful yet. The P1 program is `docs/2026-11-08-plan-defects.md`; its review (R1, `docs/2026-11-08-report-refactor-review.md`, 2026-11-08) added the rows that cite it; the fourteen promise breaks it found were fixed the same day (`docs/history.md`, "The review pass").

## Across the layers (the backlog's opening rows)

- **P3 feature (conductor, 2026-12-19).** **An `arbor admin` command for an AgentCore runtime**, in Go over the AWS SDK the
  node already links, to replace `scripts/agentcore-runtime.py` (which needs Python and boto3 only because the AWS CLI cannot
  say a runtime's allowed ports): create (image, role, the idle timeout and maximum lifetime, a size), set the bootstrap hash,
  delete, each waiting until the runtime is ready, taking the profile's credentials from the SDK's default chain. The guide in
  `docs/agentcore-workspaces.md` ("Your laptop") says so.
- **P3 feature (conductor, 2026-12-20).** **`assume_role` on the `aws_web_identity` credential source**: a named role the
  node assumes (STS `AssumeRole`, its session cached by the source) before it asks for the web identity token, so the
  token's `sub` is that role's session and not the node's own role. The first version signs with the node's default AWS
  credential chain and nothing else (`docs/2026-12-20-design-credential-sources.md`, question 3). One more field of the
  declaration (`role_arn`, an optional `external_id`), its validation, a second call in `credentials/awsfed` and the
  fake STS's `AssumeRole`; the token still cannot outlive the assumed session.
- **P2 feature (owner, 2026-11-10).** **Chat attachments**: photos and files on a turn, an upload
  becoming an artifact the turn references and offloads, tools for an agent to receive it, a root
  declaring whether it accepts them. A design discussion first.
- (moved from `docs/bugs.md` 2026-11-21 by the coordinator: features, not defects) **P3 gap.** The trace read's composite (a cache in front of a search backend, the owner's end state
  for a fleet: Redis in front of Elastic); the committing node on a step row; the actor's whole-life
  inbox and outbox counts by kind; `view/compare` of two sessions' end states side by side.

## Arbor stability, the current milestone

In the shape of `loa-docs/Tracking.md` (2026-11-14): what the milestone is done by, what is being built, what is
next in rank, what waits and why, what is finished. One line per task: an id never reused (`ST-n`), the task, its
size (S a day or less, M several days, L needs the owner's yes with an estimate), its owner, its status, and where
its detail is. The detail stays in the rows of "The kernel" below and in the documents they name; this section
copies none of it. The rows of "The kernel" were sorted by this shape on 2026-11-15 (ST-6): each open P1 and P2 has an
id (`K-n`) and a line under criterion 1 below; the finished ones are listed under Done.

### Done when (owner-approved, 2026-11-14)

- [ ] 1. No open kernel P1 or P2.
  Criterion 1 reads from `main` directly: the forward merge of 2026-12-15 brought `store-fixes`, the release branch,
  into `main`, and every row whose fix was built there and is whole closed with it. **Accepted past the milestone by
  the coordinator, 2026-12-13** (under the owner's delegation of 2026-12-12), and still P2: S3b, `view/ledger`'s cold
  read of the session's whole ledger, at 100,000 rows 2.7 s on memory, 3.8 s on Postgres and 18 s on SQLite (RAN
  2026-11-21), the first read of a session only (the books are kept after); K-81, on `main` since the forward merge,
  takes most of SQLite's reading (INFERRED, about 3 to 5 s). Its cure is batch 1's C and E on `store-fixes` (the
  session step on the row, built by pull request 881, then the read side). The other row accepted that day, a claim of
  an actor whose activity had been open since far back rebuilding it from the actor's ledger, closed with the forward
  merge: pull request 871 makes the activity note carry its open state, so the claim reads one page (528 ms to 381 µs
  on Postgres). K-84 (the trace store's bound, 2026-12-13) is cured on `main` and closes on the second soak. K-67 was
  moved to P3 on 2026-12-13 by the coordinator (its row in `docs/bugs.md`, with the figures of criterion 7's three
  runs) and is out of the count.

  **Open kernel P1 and P2 rows (criterion 1 counts these), one count from `docs/bugs.md` as of 2026-12-23: 0 open P1
  and 3 open P2 (K-84, S3b and the outward read).** K-63 closed 2026-12-23 and left the table (its rows 1 to 5 are on
  `main`; the one piece left unbuilt, a publish that mints no revision and so keeps no key, was accepted by the
  coordinator on 2026-11-19; the row is in `docs/tasks-history.md`). `docs/bugs.md` holds three open P2 rows in all: these
  three. The rule (the coordinator, 2026-12-14): criterion 1 counts `docs/bugs.md`'s open kernel P1 and P2
  defects and nothing else, so this table cannot drift into counting features. K-84 joins by the coordinator's ruling of
  2026-12-13: it is not kernel code, but it shares the kernel's Valkey. The states are the rows' own words. The coding mirror's P2 (a
  purge leaves a workspace's branch and objects in the bare mirror; not kernel code) closed on 2026-12-24, with Workspace v0.14.4
  (its row is in `docs/tasks-history.md`). The A2A
  task's held call below its own actor closed 2026-12-23 (pull request 1006, `to: parent`, the relay; its row is in
  `docs/tasks-history.md`). The copy and erase sweep's rows (F-1 to F-14, G-1 to G-9) are in `docs/bugs.md`, "Found by the copy and erase sweep"; its P1 (F-6) closed on 2026-12-16 and its two P2s (F-1, F-2) on 2026-12-22 (pull requests 1007 and 991, carried by the forwards 1022 and 992; the rows are in `docs/tasks-history.md`), and the rest of the sweep's rows, all P3, stay outside it. The forward merge of 2026-12-16 closed F-6 and the schedules row after an erase (moved to `docs/tasks-history.md`). The forward merge of 2026-12-15 closed K-78, K-32, K-79, K-81, K-82, K-83, K-69, K-60, the
  clocks row, row 401, K-88 and the claim rebuild row (moved to `docs/tasks-history.md`). `store-fixes` is the release
  branch now: a fix lands there first and reaches `main` by the next forward merge, and a row built there closes when
  it has. `docs/2026-11-20-plan-store-branch.md` holds the branch's checklist and the count's nights.

  | Row | State (from its row in `docs/bugs.md`) |
  |---|---|
  | K-84, the fleet's trace store has no bound but time | Cured on `main` (pull requests 816 and 817), measured 2026-12-13; closes on the second soak (criterion 8's rerun at the shipped defaults). |
  | S3b: `view/ledger`'s cold read reads the session's whole ledger | Accepted past the milestone by the coordinator, 2026-12-13 (the paragraph above), still P2; its cure is batch 1's C and E on `store-fixes`. |
  | The outward read: `outside_since` reads every row past `p_after` before it cuts its page | Filed 2026-12-15; a store change for batch 2 on `store-fixes`. |

  **Closed since the last count.** K-86 (two live processes under one node id each took the other's live leases;
  found by ST-19, 2026-12-14) closed 2026-12-14 by pull request 851: the default id now carries a random suffix;
  a configured id's remainder is K-87, P3, outside the count. K-85 (a single node's ephemeral store never forgot a key nobody read again) closed
  2026-12-14 by the coordinator's ruling: the cure (pull request 827), its contract case on memory, Redis and Valkey,
  and the hour's measure are on `main` and on `store-fixes`. Criterion 9's sentinel day will confirm it under a
  schedule.

  **Outside the count.** K-17, K-59 and K-67 are
  P3 in `docs/bugs.md` (K-17 and K-59 since 2026-12-12, K-67 since 2026-12-13) and are not counted.

  **Held by this file as P2, not defects, and not holding the milestone** (the coordinator, 2026-12-14):
  - K-34 is closed: answered 2026-11-20 by pull request 515. SQLite's plan tests of the reads past a head
    (`TestTheLedgerReadPastAHeadScansNoTable`) found no table scan; what those plans read beyond the rows they return
    is K-79, built on `store-fixes` and closed by the forward merge of 2026-12-15 (`docs/tasks-history.md`). Its line below is updated.
  - K-42, the partition address: what remains is K-78, counted in `docs/bugs.md`.
  - K-43, the successor: the successor's GA item, a feature by the owner's ruling of 2026-11-20.
  - K-46, placement after the build: a feature, waiting for a customer or the load test.
  - K-47, caps wider than a session: a feature for GA.
  - K-75, the context cache's write: measured on every store, neither design moves a 1,000-turn turn by more than about
    2%, so it is not built, by decision.

  **What follows up to the table is the count's history as it was written**, kept for the dates; where it disagrees with
  the table above, the table and `docs/bugs.md` win.

  **As it stands (2026-11-15, after the probes, the owner's decision on K-18 and ST-16's step 1): 10 open P1, of
  which one waits for the owner (K-12), and 28 open P2** (K-51 and K-52 are new from the Redis store's suites on a
  real server; closed 2026-11-15: K-49 and K-53, raised to P2 when shown, by pull request 296, and K-33 by pull
  request 297; K-52 is partly finished and counted open for the remainder). Closed since the second read: K-18 (accepted by the owner, not fixed), K-35
  (cured), and three that a probe showed to hold, each pinned by a test: K-9, K-10, K-38. The six rows that are not
  the kernel's have moved under their own headings and are out of this count; their lines below say where.
  Since 2026-11-16: K-54 (P1, found by the load test on a runner) was opened and closed the same day (pull
  request 318, and the runner's run after it clean), so the count is again 10 open P1 and 28 open P2. K-55 was opened the same day (11 open P1); K-19 closed with pull request 332 (10); K-23 was raised from P2 to P1 on its measurement (11 open P1 and 27 open P2). Triaged 2026-11-16 (tsar): nine P2 rows went down to P3 (K-6, K-7, K-8, K-11, K-22, K-24, K-28, K-29, K-44), so the count is 11 open P1 and 18 open P2 (counted by the rows as they stand: K-2, K-3, K-4, K-13, K-14, K-26, K-27, K-31, K-32, K-34, K-39, K-40, K-42, K-43, K-46, K-47, K-51, K-52); P3 rows are not counted. K-55 closed the same day (pull request 342 and the runner's run on it), and that run opened K-56 (P2), K-57 (P1, customer impact), K-58 and K-59 (P2): 11 open P1 and 21 open P2. K-25 closed with pull request 347 (10 open P1). K-56 was restated on a block profile and raised to P1, customer impact, and K-60 (P2) opened with it: 11 open P1 and 21 open P2. K-61 (P1, customer impact) was opened by K-5's measurements and K-64 (P1, customer impact) by the reading for K-57: 13 open P1; K-5 and K-57 close with their pull requests (11 when both have merged); K-51 and K-52 close with pull request 344 (19 open P2 when it has merged). K-62 (P1, customer impact) was opened and closed the same day by the keyed-posts change, so the P1 count is as it was; K-63 (P2, not built) is new with it. K-65 (P1, customer impact) was opened and closed the same day by the opener-only change (the P1 count is as it was), and K-66 (P2, not built) is new with it. K-56's stage one is built, and K-67 (P2, the poll's pause it leaves) and K-68 (P2 until read, one node on Postgres at 200 sessions) are new with it: one P1 fewer and two P2 more when K-56's pull request has merged. K-56 closed with pull request 373; K-68 closed on its read (the harness), one P2 fewer. Recounted from the rows 2026-11-17, after K-5 (pull request 366), K-57 (368), K-66 (372), K-64 (375), and K-51 and K-52 (344) closed: **9 open P1** (K-1, K-12, K-16, K-17, K-20, K-21, K-23, K-30, K-61) **and 20 open P2** (K-2, K-3, K-4, K-13, K-14, K-26, K-27, K-31, K-32, K-34, K-39, K-40, K-42, K-43, K-46, K-47, K-59, K-60, K-63, K-67), 29 in all. K-58 closed with pull request 360 (its row closed after), one P2 fewer. K-2 and K-3 closed (the contract cases, test-only), two P2 fewer: **9 open P1 and 18 open P2** (the 20 above without K-2 and K-3), 27 in all. Recounted from the rows 2026-11-17, after K-1 (pull requests 392 and 393), K-4 (the owner's decision), K-13 (the explorer's `stopped-crash`) and K-30 (pull requests 404, 410, 411) closed: **7 open P1** (K-12, K-16, K-17, K-20, K-21, K-23, K-61) **and 16 open P2** (K-14, K-26, K-27, K-31, K-32, K-34, K-39, K-40, K-42, K-43, K-46, K-47, K-59, K-60, K-63, K-67), 23 in all; K-20 stays open for the lifetime sweep's idle half on Postgres. K-40 closed with pull request 417, and K-69 (P2, `cli`'s) is open: recounted from the rows 2026-11-17, **7 open P1** (K-12, K-16, K-17, K-20, K-21, K-23, K-61) **and 16 open P2** (K-14, K-26, K-27, K-31, K-32, K-34, K-39, K-42, K-43, K-46, K-47, K-59, K-60, K-63, K-67, K-69), 23 in all.

  **Recounted 2026-11-17 from the rows below** (a row is open unless its status or its last column says closed; the
  rows that are not the kernel's and the P3 rows are not counted): **6 open P1** (K-12, K-16, K-17, K-20, K-21, K-23)
  **and 14 open P2** (K-14, K-32, K-34, K-39, K-40, K-42, K-43, K-46, K-47, K-59, K-60, K-63, K-67, K-69), 20 in all.
  Closed by this recount against their merged pull requests: K-26 and K-27 (412), K-31 (416), K-41 (399, its class by
  401 to 403), K-61 (381). K-14 closed 2026-11-19 (its renewal-time metric, and the brownout decided: kept as is);
  pull request 388 pinned its deadline's behaviour. K-40 stays open until its pull request (417) merges.
  K-23 closes with its pull request (2026-11-17), and K-70, K-71 and K-72 (P2, classes proposed) are new with it:
  5 open P1 and 17 open P2 when it has merged, counted from this recount's lists. The owner ruled the same day (by the
  coordinator): K-12 closed as decided, K-21 accepted as it is and moved to P3. With K-23 closed by pull request 431,
  **3 open P1** (K-16, K-17, K-20) **and 17 open P2**. K-16 closed with pull requests 437 and 438 (2026-11-18), and
  K-73 (P2) is new with it: **2 open P1** (K-17, K-20) **and 18 open P2**. K-70 and K-71 closed with pull request 443
  (2026-11-19). The owner ruled the same day (by the coordinator): K-20 accepted as it is and moved to P3, K-17 moved
  to P2: **0 open P1 and 17 open P2**. K-73 closed by the coordinator's ruling with pull request 448
  (2026-11-18): **0 open P1 and 16 open P2**. K-14 closed 2026-11-19 (pull request
  456): **0 open P1 and 15 open P2**. K-74 (P2, customer impact) opens and closes with its pull requests
  (the fold's back-off, then the fold without the model), so it changes neither count. K-75 (P2) is new with K-74's item 3: **0 open P1 and 16 open P2**.
  K-39 closed 2026-11-19 on its measurement (the coordinator's rule: closed if it does not matter): **0 open P1 and
  15 open P2**. K-72 closes with K-76's pull request (2026-11-19), and K-76 (P2, customer impact) opens and closes
  with it: **0 open P1 and 14 open P2**.

  **Second read (2026-11-15)**, each open row checked against `main` as it is today (the verdict per row is in the new
  last column; the evidence per row, with files, lines and test names, is in the read's own record, kept outside this file): of the 48, **39 are still open (9 P1, 30 P2), 1 is
  cured (K-35), 6 are not kernel rows (K-15, K-36, K-37, K-41, K-45, K-48: where each belongs is in its line) and 2
  wait for the owner (K-12, K-18)**. K-49 (P2) is new from this read, so **9 P1 and 31 P2 are open, 40 in all**; K-50
  is P3 and is not counted. No row was moved or reclassed by it: the coordinator rules on that. K-9's premise is found
  wrong (the memory store and Postgres do shorten a lease on a renewal with an older time; SQLite not read), and K-17 and K-26 are partly cured.

  | id | class | row | size | owner | status | second read (2026-11-15) |
  |---|---|---|---|---|---|---|
  | K-1 | P1 | The Redis store's contract is proven only on miniredis | M | `cli`, `devops` for the job | closed 2026-11-17 (pull request 393: the `integration` job builds Valkey 7.2.15 and runs the real-server suites; pull request 392, the run) | closed |
  | K-2 | P2 | No contract case says a message inserted is readable at its seq at once | | | closed 2026-11-17 (its pull request: the contract cases `AnInsertedMessageIsReadableAtItsSeqAtOnce` (Inbox group, `domain/coordtest/readableatonce.go`), on the memory, routed, SQLite and Postgres stores) | closed | closed |
  | K-3 | P2 | No contract case asserts a claim after a release takes a higher epoch | | `backend` | closed 2026-11-17 (its pull request: the contract cases `ClaimAgentAfterAReleaseTakesAHigherEpoch`, `ClaimDueAfterAReleaseTakesAHigherEpoch` and `AClaimAfterAHibernateAndAWakeTakesAHigherEpoch` (Claims group, `domain/coordtest/epochafterrelease.go`), on the memory, routed, SQLite and Postgres stores) | closed | closed |
  | K-4 | P2 | A rule of ending, stated and to be judged (Q3's first assertion) | | | closed 2026-11-17: the owner's decision, recorded in `docs/model.md` §2.2 "The bounce" | closed |
  | K-5 | P1 | An actor's own close ends its subtree, as a terminate does | | | closed 2026-11-16 (pull request 366, on the three stores and the stress model) | closed |
  | K-6 | P3 | Stress harness situations the generator does not count | | | not ranked | still open; triaged 2026-11-16 (tsar): down to P3 |
  | K-7 | P3 | A kill during a held call is not generated | | | not ranked | still open; triaged 2026-11-16 (tsar): down to P3 |
  | K-8 | P3 | The concurrent stress mode's lease checks | | | not ranked | still open; triaged 2026-11-16 (tsar): down to P3 |
  | K-9 | P2 | A renewal with an older time never shortens a lease (a question) |  |  | closed 2026-11-15 | closed: the stores shorten the lease, by design; pinned on all three by the Claims case `ARenewalCarryingAnOlderTimeShortensTheLease` |
  | K-10 | P2 | The inbox cap is held by one path only (a test owed) |  |  | closed 2026-11-15 | closed: the cap is the client door's, as the model says; every other path lands past it and the three stores agree: the Inbox case `InboxCapByPath` |
  | K-11 | P3 | The step that terminates does not say what it closed | | | not ranked | still open; triaged 2026-11-16 (tsar): down to P3 |
  | K-12 | P1 | A build with no `tsc` skips the type check (partly finished) | | | closed 2026-11-17 as decided (the owner's 14 Nov ruling) | closed: no rule lives only in the types, and no publish is refused for lack of `tsc`; the two checks owed are `cli`'s |
  | K-13 | P2 | The explorer has no ordering for an unpark carried across a crash | | | closed 2026-11-16 (the explorer's config `stopped-crash`) | closed |
  | K-14 | P2 | The renewal's deadline under a slow store | | | closed 2026-11-19: the renewal's time is a metric (`arbor.runtime.lease.renew.duration_seconds`), and the brownout decided by the coordinator (kept as is; see the row); the deadline's behaviour pinned 2026-11-16 by pull request 388 (`runtime/lease_deadline_test.go`) | still open; the deadline's behavior pinned 2026-11-16 by TestRenewalsSlowerThanTheDeadlineGiveEveryResidentUpAtOnce, TestASlowRenewalBetweenInTimeOnesLosesNothing and TestTheRenewalDeadlineIsATwelfthOfTheConfiguredLeaseTTL (runtime/lease_deadline_test.go); the metric built 2026-11-18 (branch `k14-metric`); still open: the brownout decision; triaged 2026-11-16 (tsar): kept at P2, not scheduled |
  | K-15 | P2 | An outbound target's entries wait after a restart that flushed the stream cache |  | `cli` | moved under "Resource modules"; built 2026-11-17, customer impact, closes when its pull request merges | not a kernel row: the outbound module |
  | K-16 | P1 | The Sessions view scans at most 1000 and filters in Go | | `cli` | closed 2026-11-18 (pull requests 437 and 438; figures in `docs/2026-11-18-report-k16.md`) | closed; its 100k figure is K-73 |
  | K-17 | P3 | A plan made young and kept (cured for the procedures; the remainder open) | | | P3 since 2026-12-12 (accepted by the coordinator: three Go statements' young-plan cells remain, beside K-22 and K-24); not counted (`docs/bugs.md`) | P3, out of criterion 1's count |
  | K-18 | P1 | The pump's page reads the subject's delivered history |  |  | closed 2026-11-15: accepted by the owner, not fixed | closed |
  | K-19 | P1 | A commit's path reads a whole table in two statements | | | closed 2026-11-16 (pull request 332, the store window's item 3) | closed |
  | K-20 | P3 | The poll reads every live agent | | | closed 2026-11-19, accepted as it is by the owner: the poll's part closed with K-30; the lifetime sweep's idle half on Postgres stays (29 to 32 ms at 100,000 live actors, every 10 s), the indexed idle expiry declined | closed; moved to P3 2026-11-19 (the owner) |
  | K-21 | P3 | The sweeper's chunk match reads every agent | | | accepted as it is by the owner 2026-11-17 (0.6 to 1.0 ms, bounded at 100,000 actors) | still open; moved to P3 2026-11-17 (the owner) |
  | K-22 | P3 | `v_session_forest` and the ledger's step rows read in proportion to the database | | | not ranked | still open; triaged 2026-11-16 (tsar): down to P3 |
  | K-23 | P1 | Plain statements from Go keep a young plan too | M | `backend` | closed 2026-11-17 (pull request 431; its three procedures' remainder went to K-70, K-71 and K-72) | closed (2026-11-17, pull request 431: `cache_describe` on the pool, three procedures' attribute, the kept-equals-fresh test nightly; `docs/2026-11-17-report-k23-cure.md`) |
  | K-24 | P3 | A node refreshes statistics itself | | | parked: not to do now (the row); K-23's statistics plans added 2026-11-17 (the row) | still open (parked); triaged 2026-11-16 (tsar): down to P3 |
  | K-25 | P1 | With distinct message bodies, a kept plan joins `ledger_blob` by a scan per row | | | closed 2026-11-16: the procedures' readers by pull request 339, the two reads sent from Go by pull request 347 (they are procedures now, and the snapshot's steps statement with them) | closed |
  | K-26 | P2 | With no statistics `_stream_prev` reads every earlier row of the actor | | | closed 2026-11-17 (pull request 412: `SET enable_bitmapscan = off` on `_stream_prev_search`; untyped prev by #272) | closed |
  | K-27 | P2 | A heal's first call with no statistics reads every row after its cursor | | | closed 2026-11-17 (pull request 412: `SET enable_bitmapscan = off` on `_stream_backlog_stream`) | closed |
  | K-28 | P3 | The memory store sorts and walks the whole outbox on every stream read | | | not ranked | still open; triaged 2026-11-16 (tsar): down to P3 |
  | K-29 | P3 | A survey cell is red per push and green on the whole grid | | | not ranked | still open; triaged 2026-11-16 (tsar): down to P3 |
  | K-30 | P1 | `claim_due_agents` scans every agent of the database | L | `backend` | closed 2026-11-17 (pull requests 404 Postgres, 410 SQLite, 411 memory: the side table `agent_open_turn`; the plan `docs/2026-11-17-plan-k30-open-turns.md`) | closed |
  | K-31 | P2 | `owed_lifecycle_calls` cannot seek a session in its kept plan | | | closed 2026-11-17 (pull request 416: one statement per shape on Postgres and SQLite, so a kept plan seeks the session) | closed |
  | K-33 | P2 | After an outage of the stream store a node recovers at the pace of its sweep's tick | | `backend` | closed 2026-11-15 (pull request 297) | still open at the second read; cured since: `TestASweepDrainsAnOutageBacklogInOnePass` (`runtime/sweepdrain_test.go`, unit) |
  | K-34 | P2 | A followed Ledger page makes the books' read past a head the hot path (a question) | | `backend` | closed 2026-11-20 (pull request 515: no table scan in the reads past a head; what they read past their rows is K-79) | answered |
  | K-35 | P1 | A session's book is assembled again from scratch on every write (partly finished) |  |  | closed 2026-11-15 | cured (accepted by the coordinator): `TestTheWalkFoldOfANewWriteAllocatesForTheWrite`, `TestAForwardReadAllocatesForWhatIsNew` |
  | K-36 | P2 | A session past about 100,000 ledger rows walks from its first row at each new head |  |  | moved under "The authoring surface, console and examples" | not a kernel row: the Ledger and Activity views |
  | K-37 | P2 | The newest page of `view/ledger` costs in proportion to the session |  |  | moved under "The authoring surface, console and examples" | not a kernel row: the console's views |
  | K-38 | P2 | The per-session ordering on Postgres is kept by every procedure remembering the lock |  | `backend` | closed 2026-11-15 | closed: every drawer of a position takes the session's row first: `TestEveryProcedureThatDrawsAPositionTakesTheSessionRowFirst` |
  | K-39 | P2 | The planes and the modules take the SQLite store's one connection without its mutex | | `cli` | closed 2026-11-19 on its measurement: at 1 session no cost; at 4, 3 to 4% of throughput and about 2 ms at a turn's p99 | closed; measured 2026-11-19 (`tests/load/measure_k39_shared_handle_test.go`) |
  | K-40 | P2 | No backoff between retries of a crashed turn | M | `backend` | closed 2026-11-17 (pull request 417: the open turn's claim honors a derived backoff on every store and route; the plan `docs/2026-11-17-plan-k40-crash-backoff.md`) | closed |
  | K-41 | P2 | A settings lifetime replaces the bundle's lifetime block whole |  |  | closed 2026-11-17 (pull request 399: a lifetime resolves key by key; its class by 401, 402 and 403) | closed (not a kernel row: the configuration model) |
  | K-42 | P2 | The partition address, left open | | | not ranked | still open |
  | K-43 | P2 | The successor, left open | | | not ranked | still open |
  | K-44 | P3 | An archive cut twice from one session is not byte-identical | | `backend` | not ranked | still open; triaged 2026-11-16 (tsar): down to P3 |
  | K-45 | P2 | Completion, declared on the actor |  |  | moved under "The standard library" | not a kernel row: the standard library and SDK |
  | K-46 | P2 | Placement, after the build | | | parked: waits for a customer or the load test (the row) | still open (parked) |
  | K-47 | P2 | Caps wider than a session | | | not ranked | still open |
  | K-48 | P2 | Evals, second design, what is left (partly finished) |  |  | moved under "Resource modules" | not a kernel row: the quality module |
  | K-49 | P2 | A node cannot reach a Redis cluster of more than one shard | S to M | `backend` | closed 2026-11-15 (pull request 296) | new, found by `backend`; cured: `TestRedisClient_AClusterIsFoundByAskingTheServer`, `TestRedisClient_ClusterContractThroughTheNodesClient` (root package, integration, on a real server; they skip per push until ST-16's step 3) |
  | K-50 | P3 | No TLS and no credentials on the node's Redis client | | | not built in ST-16; before any fleet deployment | new, found by `backend`; P3, so criterion 1 does not count it |
  | K-51 | P2 | Every error reply of the Redis server is reported `unavailable`, retryable | S to M | `backend` | closed 2026-11-17 (pull request 344, the store window's item 6) | new 2026-11-15 (ST-16 step 1) |
  | K-52 | P2 | A down Redis costs a node about 1.5 s a call; a cancelled context does not end a held call | S | `backend` | closed 2026-11-17 (the client's part by pull request 296, the blocking read's bound by pull request 344, the store window's item 6) | new 2026-11-15 (ST-16 step 1) |
  | K-53 | P2 | An automatic-id append whose reply is lost was sent again and landed twice (shown) | S | `backend` | closed 2026-11-15 (pull request 296) | raised from P3 2026-11-15: shown on a real server; cured: `TestRedisClient_ALostReplyIsNotSentAgain`, `TestRedisClient_ALostReplyIsNotSentAgainOnACluster` (root package, integration, on a real server; they skip per push until ST-16's step 3) |
  | K-54 | P1 | On Postgres a message due at the call's own now was not due at it and raised no work notice, on a clock with nanoseconds (shown) | S | `backend` | closed 2026-11-16 (pull request 318; the runner's load run on it alone clean: `docs/load/2026-11-16c.md`) | new 2026-11-16 (the load test on a runner) |
  | K-55 | P1 | A node's stream appends wait for a connection of its one Redis pool, which its own SSE tails hold in blocking reads (shown) | S | `backend` | closed 2026-11-16 (pull request 342; the runner's run on it, `docs/load/2026-11-16e.md`) | closed |
  | K-56 | P1 | A node starts its turns one at a time: every turn's start waits at one mutex (`claimMu`) held across a store call (shown) | M | `backend` | closed 2026-11-16 (pull request 373, stage one: the lock shared by every start, exclusive for the poll; the runner's proof read); what is left is K-67 | new 2026-11-16 (the load test; restated on the block profile, `docs/load/2026-11-16f.md`) |
  | K-57 | P1 | A work watch dropped the notices that found its 256-notice buffer full: 72 and 251 of 4,200 on a runner (shown) | S to M | `backend` | closed 2026-11-16 (pull request 368, on the three stores: the watch's buffer is a set that is never full) | closed |
  | K-58 | P2 | Nothing measures the time from a message's commit to the start of the turn that takes it | | `cli` | closed 2026-11-16 (pull request 360: `arbor.runtime.wake.duration_seconds` by `turn.via`) | closed |
  | K-59 | P3 | An idle resident could read its inbox each poll, bounding a lost notice by the poll and not the idle hold | | `backend` | P3 since 2026-12-12 (the coordinator accepted (a), as it is; reopened by any `missed_due` on `arbor.runtime.wake.late`); not counted (`docs/bugs.md`) | P3, out of criterion 1's count |
  | K-61 | P1 | On Postgres the binder reads the session's actor-target bindings times its actors on a commit, to deliver nothing (shown for a parent's, a child's and an unrelated actor's commit) | S to M | `backend` | closed 2026-11-16 (pull request 381: `_deliver`'s entries read once) | closed |
  | K-62 | P1 | A client's write whose first attempt applied and whose reply was lost was applied twice when it was retried: a post, a post to a partition, an open, the client's own retry (customer impact) | M | `cli` | closed 2026-11-16 (the keyed-posts change; the store gate and the keyed tests on memory, SQLite and Postgres) | customer impact (the coordinator, 2026-11-16) |
  | K-63 | P2 | Retries that are still refused though the first attempt landed, and the keys the artifacts and memory routes replay without comparing content (a table) | S to M a row | `cli` | three rows built 2026-11-16 (the answer after the settle, the join, the archived open); the artifacts half of the keyed-route rule built 2026-11-19 (module code); the rest wait for the store freeze, planned in `docs/2026-11-19-plan-k63-remaining.md` with the coordinator's rulings | new 2026-11-16 (with K-62) |
  | K-64 | P1 | A Postgres LISTEN connection gone half-open is not noticed for about 150 s: the work watch is deaf with no `watch_lost`, and the evict and secret watches with it | S | `backend` | closed 2026-11-16 (pull request 375: each watch pings its own connection once a second under a 5 s deadline, on the work, evict and secret watches) | new 2026-11-16 (read for K-57) |
  | K-65 | P1 | An open's external id was a credential nobody was told was one: `existing` answered any caller, handed any anonymous caller the creator's token, and the id was served to everyone who could read the session (customer impact) | M | `cli` | closed 2026-11-16 (the opener-only change) | customer impact (the coordinator, 2026-11-16) |
  | K-66 | P2 | An anonymous caller cannot use an a2a ingress today, and its attempt leaves an orphan session | S now, a design question later | `cli` | closed 2026-11-16 (pull request 372: an anonymous caller is refused at the door, before any session); the design question stays in its section and is not counted | new 2026-11-16 (with K-65) |
  | K-67 | P3 | Once a poll interval no turn starts on a node while the poll holds the claim lock across `ClaimDue` | M | `backend` | P3 since 2026-12-13 (the coordinator: since K-30 the pause no longer grows with the database; criterion 7's three runs had no timeout); not counted (`docs/bugs.md`) | P3, out of criterion 1's count |
  | K-68 | P2 | One node on Postgres at 200 sessions turned over about 33 turns a second (a driver's turn of about 6 s), before and after K-56's change | | `backend` | closed 2026-11-16: the harness's miniredis, not the node (the same node with a real Valkey, 1,086 and 1,093 turns a second); the third run's connection resets did not recur and are not explained | new 2026-11-16 (K-56's measurements) |
  | K-70 | P2 | `fork_session`'s three cells a plan kept young; the attribute that clears them costs 5.5 to 6.6 ms a fork | | `backend` | closed 2026-11-19 with pull request 443 (the two statements by `EXECUTE` of a constant text, +0.27 to +1.11 ms a fork) | new 2026-11-17 (K-23) |
  | K-71 | P2 | `_maybe_close_session`'s two cells a plan kept young; the attribute that clears them costs 0.50 ms on the commit that closes a session | | `backend` | closed 2026-11-19 with pull request 443 (the two statements by `EXECUTE` of a constant text, +0.19 to +0.25 ms on the closing commit) | new 2026-11-17 (K-23) |
  | K-72 | P2 | `actor_ledger_page`'s two cells a plan kept young; a custom plan on young statistics reads the whole ledger for a page | | `backend` | closed 2026-11-19 by K-76 (the page read first, by the actor's key): both cells green, the forward page's test kept | closed |
  | K-73 | P2 | The Sessions view at 100k sessions against its targets (50 ms on Postgres, 150 ms on SQLite) | | `cli` | closed 2026-11-18 by the coordinator's ruling (pull requests 441 and 448): Postgres 54 / 35 ms, done; SQLite 271 / 214 ms, accepted | closed |
  | K-74 | P2, customer impact | A fold the model answers with no summary is asked again every turn | | `backend` | closed 2026-11-19 (pull requests 460 and 461): the fold's own output budget and effort, a back-off doubling per failure (capped at 64 slacks) with the `context_fold_failed` note and its cause, and after three failures a fold without the model that loses nothing; a tool-call turn with a fold that never succeeds, 1,000 turns on the memory store: 81.6 MB a turn on main, 49.6 with the back-off, 8.85 with the model-free fold | new 2026-11-19 (K-60's measurement) |
  | K-75 | P2 | The context cache's write grows with the session | | `backend` | measured 2026-11-19 on every store: neither design built (each moves a 1,000-turn turn by about 2% at most); the walk on Postgres is the finding | new 2026-11-19 (K-74's item 3) |
  | K-76 | P2, customer impact | `actor_ledger_page` re-reads a materialized join per returned row when the planner believes the actor is small | | `backend` | closed 2026-11-19: the page read first by the actor's key (a `MATERIALIZED` expression), the joins over its rows, the outbox's join a lateral probe, no bitmap scan; the walk is flat at 0.9 to 1.0 ms from 1,000 to 30,000 ledger rows (kept plan; 84 ms and 6.3 to 11.2 s fresh at 30,000 before) | new 2026-11-19 (K-75's walk) |
  | K-84 | P2 | The fleet's trace store has no bound but time, and its time is 24 hours | | `backend` | open: found by ST-9's soak 2026-12-13 (bugs.md, "Deployment and observability"); cure proposed, waiting on the coordinator's word | joins this list by the coordinator's ruling (2026-12-13): not kernel code, but it shares the kernel's Valkey |
  | K-85 | P2 | A single node's ephemeral store never forgets a key nobody reads again |  | `backend` | closed 2026-12-14 by the coordinator's ruling (pull request 827: the cure, its contract case on three stores, the hour's measure) | the kernel's ephemeral store on a single node |
- [x] 2. Every failing stress seed is traced to a cause and fixed: the stores' harness's ten of 6 to 13 November
  (the six untraced among them the harness's false alarm that pull request 186 corrected) and the runtime's
  two-node stress test's five (four a product defect since fixed, one the test's driver):
  `docs/2026-11-15-report-stress-seeds-and-races.md`, which says where a cause rests on inference. A seed that
  fails from here on is criterion 3's.
- [ ] 3. (Seven nights since 2026-12-23, as the last paragraph of this item says.) Two weeks of nightly stress green on every store, with no unexplained failure. Counted from the merge of
  the last store change: the first nightly that counts is the one that runs after it, and the fourteenth green
  one ends the count. A later store change starts it again. **The count is not running (2026-11-16):** it had
  started at pull request 282's merge (2026-11-15, 15:42 UTC) and was started again by pull request 318 (K-54,
  the Postgres store's instants at the microsecond), merged 2026-11-16 at 04:06 UTC; and the
  owner approved the store window the same day (`docs/2026-11-15-proposal-store-window.md`, "What was
  approved"), so the count that ends the criterion starts at the merge of the window's last store change.
  **The store freeze (the owner, 2026-11-19, by the coordinator)** starts when pull requests 443 (K-70, K-71; merged
  2026-11-19 at 00:29 UTC) and 448 (K-73) have both merged; the count starts at the later of the two merges, and
  this criterion is met at the fourteenth green nightly after it. Under the freeze no store, schema or procedure
  changes; tests, documents, the console, the CLI and everything outside the stores go on. A defect found by the
  nightlies or by anyone is fixed as always, customer impact first; a fix that is a store change goes to the
  coordinator first, since it starts the count again. **K-76 (2026-11-19, customer impact, the coordinator's ruling
  during the freeze)** is a store change (`actor_ledger_page`, `CREATE OR REPLACE`): the count restarts at its
  pull request's merge.
  **The freeze's terms are superseded by the store branch's rules (the coordinator's rulings of 2026-12-13 and
  2026-12-14), which this file does not date further.** The count now runs on `store-fixes`'s nightlies. It starts at
  the first green night on a head carrying K-85 and row 401 (`store-fixes` 6ae71424, 2026-12-14, the coordinator's ruling),
  and the nights table in `docs/2026-11-20-plan-store-branch.md` is the record.
  **The milestone shrinks (the owner, 2026-12-23, to the coordinator's recommendation: "lets go with your recommendation").**
  The count is **7 green nights, not 14**, counted from the merge of the last store change, as the criterion always
  counted. That last store change is now named: **the final store batch** (the outward read, `outside_since`; the purge's
  mirror residue; the ledger view's cold-read cap, S3b), target merged by 2026-12-27, so the first nightly that counts is
  the one after it and the seventh green one, about **2027-01-03**, ends the count and the milestone. The fourteen above and
  the two Sunday nights of the store-branch checklists are as they were written; the 2026-12-23 ruling replaces their length.
  **After the milestone (owner, 2026-12-23), listed and not deleted**, each row staying in `docs/bugs.md` where it is:
  the outbox rows no stream carries ("Outbox rows no stream carries stay in the backlog for good"); Postgres batch 3 (three
  Postgres statement costs: K-22, `v_session_forest` and the ledger's step rows in proportion to the database, inside
  K-17's row; the fork's whole-table reads and the delete's scan of `message(to_agent)`; and the general, the pump's and the
  sweeper's statements, which join the chain back to the page); SQLite's part of "Three costs" (815: its outcome reads by
  the row's `session_id`); K-28, the memory store's outbox sort; g6, the copy and erase sweep's test-only rows (G-1, G-9,
  G-14); and the cost of a fork's walk back for an actor's state ("A fork reads each actor's state at its point by walking
  that actor's ledger back from its head"). K-84's closing rerun (criterion 8 at the shipped defaults) is `devops`' and stays.
- [x] 4. The data-race series of 16 October to 5 November is explained: 1,322 reports in 41 job logs, every one
  the contract suite's own id counter, fixed by `0dd0a8ca` (the same report).
- [x] 5. No test fails only on a slow machine. Met when (the coordinator's ruling, 2026-12-12, on `backend`'s proposal):
  (1) every entry of `docs/flakes.md` whose cause is a wall-clock wait or a harness's timing is fixed with a
  deterministic test, or has a named owner and an open pull request; (2) three full `go test -race -shuffle=on -tags
  integration ./...` runs are green on a 2-vCPU hosted runner (GitHub's `ubuntu-latest`, x64; the coordinator, 2026-12-13) with `GOMAXPROCS=2`, each on a commit that was green on a
  big runner; (3) one of the three runs beside a CPU hog on both cores. A failure there that passes on a big runner
  is fixed in the test, never by a longer wait.
  **Conditions (2) and (3) are met (the coordinator, 2026-12-13)**, by runs 3 and 4 on one commit, `main` a08241e8,
  whose 18:23 full run was green on the big runners (`.github/workflows/slow-machine.yml`):
  - **Run 3, beside the CPU hog** (`stress-ng --cpu 2`): run 49157026502, `go test` 214 min, every package ok.
  - **Run 4, no hog:** run 49180247973, `go test` 94 min, every package ok.
  - **Run 1, no hog, supporting evidence:** run 49084614801 on 6ae2e97e, `go test` 95 min, green.
  - **Run 2, the hog, red:** run 49094084161 on 6ae2e97e, `go test` 213 min.
    - Two scenarios failed, `TestScenariosInMemory/AnAlwaysEmptyModelParks` and
      `ProgressIsNotParkedByTheTotalOfFailures`.
    - The cause was the harness's clock jump under a live lease. 6ae2e97e predates its fix, pull request 796
      (`docs/flakes.md`, the `AnAlwaysCutModelParks` entry).
    - The same tests were green on the fix in runs 3 and 4.
  **Condition (1) is met (2026-12-13).** Its one open entry, `TestQualityEntitiesThroughTheRoutes` (`docs/flakes.md`,
  2026-11-23, owner `backend`, read as a candidate defect), had its cause found and fixed the day it was seen. A
  prefix kept each binding's live delivery cursor (11 and 15 for one cut at 11). Pull request 686 cuts it at the head,
  held by `TestAnArchivePrefixCutsItsBindingsCursorsAtItsHead`; the entry was never marked fixed, and is now.
- [x] 6. The mutation sweep's survivors on the ten kernel files are triaged and their weak tests strengthened.
  Done 2026-11-15 (ST-7): all ten files triaged, four reports; what the triage found is in "Found by the mutation
  sweep's triage (2026-11-13)" below, none of it a condition of this criterion.
- [ ] 7. The load test at 200 sessions on two Postgres nodes is within its targets (`docs/model.md` §2.4, "The
  load test's targets": a and b asserted by the run, c and d read from the report). **d set 2026-12-13** (the
  coordinator, under the owner's delegation): on an m8g.2xlarge, per drive, both models, turn p99 at most 1,300 ms
  and follower lag p99 at most 400 ms. Met on `main` (6ae2e97e) by three runs, 49077200356, 49081651445 and
  49082500890: 12 drives, no timeout or error, every session finished, each pair within 11% on turns a second, the
  worst turn p99 1,112 ms and follower lag p99 272 ms. **Ticked only after** the same three-run read is green within
  d on `main`'s head after `store-fixes` merges, since the branch changes the stores.
- [ ] 8. A 24-hour soak is clean: no leak, no stuck session. **Where it runs** (the coordinator, 2026-12-13, under the
  owner's authorization of 2026-12-12 to put CI on AWS within $150): on a dedicated m8g.2xlarge on demand, not the
  play node, which is SQLite on a laptop that sleeps, while the hourly outbox record needs Postgres. The node is
  `arbor serve` from `main`'s head at the start (after `store-fixes` if it has merged), on Postgres 17 and a real
  Valkey, with no redeploy mid-run; the model is a loopback stub of the chat API at 200 ms; 50 sessions at once in
  back-to-back `arbor soak` passes, every session closed when idle, archived and purged within the day; the box
  stops itself at 26 hours, and each hourly record leaves it as it is written. Clean means RSS and goroutines level
  off after the third hour, the outbox's unpumped count returns to its floor each hour, no turn goes unanswered,
  and every stuck count (an inbox message overdue by five minutes, a held lease expired two minutes, a closed
  session past its archive time) is zero at every reading. A failed run is read before a rerun.
- [ ] 9. The owner's first two use cases each run 24 hours as a scripted scenario on a single node, clean (added by the
  owner, 2026-12-13: "My priorities are getting Arbor uh like literally rock solid so that I can start using it for
  actual use cases." and, to the coordinator's proposal, "Add the ninth criterion."). Each runs on a single node on
  SQLite, since a node that shares a fleet refuses a workspace, with a stub model and stub outside services. It ends
  clean by criterion 8's reading: every task or firing answered, nothing stuck, heap and RSS level, the stores
  bounded, no unexplained error. ST-17 builds it, after criteria 1 to 8 are met (the owner, 2026-12-13).
  - **The coding agent commanded from outside.**
    - An A2A client opens tasks in a context at a steady rate, several at once.
    - Each task's agent opens a workspace on a repository alias (a local bare repository), reads, edits, commits
      and calls `ws_push`.
    - The push holds, the task goes input-required, and the A2A client answers it. The push lands, and the task ends
      with its artifact. Workspaces are closed and pruned.
    - The faults a real run meets: a task cancelled mid-turn, the client's approval retried, and a node restart
      mid-run with live workspaces and held waits.
  - **The sentinel.**
    - A schedule fires every minute with overlap skip. The agent queries a stub HTTP endpoint through `arbor:http`
      with a secret credential, and on a scripted fraction of firings posts to a stub webhook.
    - Later in the run, a firing opens a workspace on the repository alias with push none and greps it.
    - The faults: the stub down for a stretch, and a missed tick across a restart.

### Active

Three things run (2026-12-14):
- **The `store-fixes` two-week count** (criterion 3; `docs/2026-11-20-plan-store-branch.md`, the nights table).
- **ST-19, the TLA+ specification,** started 2026-12-14 by the coordinator's word; its first version is in
  `specs/claim-commit-wake/` with its first result (its row below).
- **The `#12ff4e` survey investigation (the cell is `#21475d` since F-6 changed the statement's select list; the verdict is the same):** one red cell of the young-plan survey (`docs/flakes.md`, 2026-12-14), its cause
  unknown, its statistics being added by `backend`; the coordinator rules on it.

On deck is ranked below; ST-16 closed 2026-12-14 (its row).

### On deck (ranked)

- **ST-16.** The Redis store's contract on a real Redis and in cluster mode. **Closed 2026-12-14** (the coordinator's
  word on `backend`'s read of the code and CI). Step 1, the suites on a real server (2026-11-15,
  `docs/2026-11-15-report-redis-store-on-a-real-server.md`); step 2, pull request 296 (2026-11-15, K-49 and K-53);
  step 3, the `integration` job building a real Valkey (`df5e6d01`, 2026-11-16; K-1 closed 2026-11-17 by pull
  request 393). Since then the cluster tests (`TestRedisClient_AClusterIsFoundByAskingTheServer`,
  `TestRedisClient_ClusterContractThroughTheNodesClient`, `TestRedisClient_ALostReplyIsNotSentAgainOnACluster`) run in
  every `integration` job (`main`'s twice-daily full run, every dispatched run, a release's gate) on a three-primary
  cluster `store/integtest`'s `StartValkeyCluster` forms from that binary. A cluster that does not form fails the test;
  it never skips where `ARBOR_VALKEY_SERVER` is set, and the job sets it.
- **ST-8.** The load test at 200 sessions on two Postgres nodes against its targets (criterion 7). M, `backend`
  with `devops` for the runner, started 2026-11-15: the run asserts what is not a time and records, with
  autovacuum at its defaults, the two partial outbox indexes' pages and the outbox's row count at its start and
  its end (pull request 305; the hourly record is ST-9's). The run is on miniredis and the embedded Postgres,
  stated at the report's head. Three runs on a runner of its own (an m8g.2xlarge, `devops`), 2026-11-16: the
  first two missed targets a and b and found K-54; the third, on K-54's cure, meets a, b and c
  (`docs/load/2026-11-16.md`, `-16b.md`, `-16c.md`). Target d was set 2026-12-13 and met on `main` (6ae2e97e) by three runs
  (criterion 7 above has the figures). Left: criterion 7 is ticked only after the same three-run read is green on
  `main`'s head after `store-fixes` merges. `docs/load/`; `tests/load`.
- **ST-9.** A 24-hour soak (criterion 8, on a dedicated box, said there). S, `devops` runs it, `backend` reads it. The baseline 24-hour soak ran 2026-12-13 to 14 on a dedicated AWS box (`main` ea2bd5e5) and found K-84; the counting rerun follows the `store-fixes` merge (criterion 8).
  The outbox's record where the node's store is Postgres: the two partial indexes' pages and the outbox's row
  count at the start, each hour and the end (whether the agent index levels off against the table is not known:
  it grew to 3,250 to 4,237 pages in 330,000 rows). The hourly record is this row's alone since 2026-11-15.
- **ST-17.** Criterion 9's two scenarios. L, approved by the owner (2026-12-13), `backend`. Parked: it starts after
  criteria 1 to 8 are met (the owner, 2026-12-13: "we only need to write this down now. We can finish kernel
  stability tasks first."), and once the coordinator has read this row. No fix for the rows below is built ahead of
  the kernel work unless it is a P1. **The owner's instruction of 2026-12-14:** "Anything you can tackle without my
  intervention, please do it. We have a bunch of p2 bugs we could be fixing. Also, lets review the roadmap." K-85 and
  the work after it are built under it.
  - **What the code answers first** (READ, `main` d7a51de1, 2026-12-13):
    - **Can the A2A caller approve the push?** Only when the agent that pushes is the task's own actor and the
      approval names no operators.
      - An approval a module asks for (`ws_push`, `NeedsApproval`) is addressed by `approvalDefault`
        (`script/turn.go`): the operators in an app that declares roles, anyone who may post in one that declares
        none.
      - The task goes input-required only for a call held on its own actor and not addressed to the operators
        (`sdk/src/a2a.ts`, `heldForCaller`).
      - The ingress answers only such a call, and only for a caller `MayAnswer` admits (`httpapi/a2a_rpc.go`,
        `heldFor`, reading the task actor's projection alone).
      - So a task whose agent pushes itself, in an app with no roles, works today. A push by another agent under the
        task (the owner's "one or more Arbor agents") is never offered to the A2A caller and waits for a person.
        That was a gap row in bugs.md ("An A2A task cannot answer a held call below its own actor"), closed
        2026-12-23 by pull request 1006 (`to: parent`, the relay).
    - **Does any test combine an A2A task with the `ws_` tools, or a schedule with an agent that has a workspace?**
      None. Every test file naming A2A, or a schedule, was read for `ws_` calls; the two that matched were false
      matches.
    - **Does K-84's cure hold on the single node?** Its trace store is the node's memory, capped at 10,000 entries
      a signal (`telemetry.NewStore`), and its metric store is capped by points and a day's retention: both are
      bounded. But a single node's ephemeral store is the memory one (`app.go`, `openStores`), which expires a key
      only when the key is read again or deleted (`store/memory/ephemeral.go`). The kernel's ephemeral keys (the
      outbox's streams, the context, the deltas) are left to their TTLs and never deleted, so a finished session's
      keys stay for the node's life. That is K-85 in bugs.md, P2, found by this read: a schedule firing every
      minute for a day would show it.
  - **What exists:**
    - `arbor soak` (sessions, turns over SSE, followers; `cli/soak`), the loopback chat-API stub of ST-9 (devops',
      outside the repository), and ST-9's readings.
    - The schedules, coding, outbound and connections modules; the A2A ingress and the SDK's task; `arbor:http`
      with secret references.
  - **What is new:**
    1. An A2A driver in the soak: JSON-RPC `SendMessage` in a context, task states followed, input-required
       answered, a cancel mid-turn, an answer retried.
    2. A stub outside service: a query endpoint, a webhook, and a down window it is told.
    3. A scripted stub model that makes tool calls (the `ws_` tools, `arbor:http`) by a script keyed on the
       conversation, through the chat API's tool calls.
    4. The two scenario apps, a local bare repository fixture, and the run harness: a restart mid-run, the
       readings (heap, RSS, goroutines, each store's rows, the ephemeral store's keys, the workspace trees on disk)
       and the clean report.
  - **Where and what it costs:**
    - Not a GitHub hosted runner: its job stops at 6 h.
    - An m8g.large on demand (2 vCPU, 8 GB, about $0.09 an hour), one a scenario, both at once, with ST-9's hard
      stop and records to S3: about $2.20 a run, $4.40 the pair. A rerun is read first.
    - Bubblewrap is needed on the box for the workspace's sandbox.
- **ST-18.** A trial of Amazon Ergo as the coding agent's model. S, `backend`. Parked with ST-17 (the owner, 2026-12-13).
  - What is known (the coordinator's web search, NOT verified against AWS's documents): an open-weights coding model
    on Bedrock, reached only through an inference profile (`us.amazon.ergo-1.0` or `global.amazon.ergo-1.0`) with a
    Bedrock API key as a bearer token. It is text-only, and it always reasons before answering.
  - Arbor has no Bedrock provider. The untested route is the chat or responses provider with a `base_url` at
    Bedrock's OpenAI-compatible endpoint.
  - The trial: one coding-agent session, a small task in a workspace, about an hour.
  - It would show whether the existing provider carries the model's tool calls and its reasoning without a new
    provider. The P3 row on a model's thinking left in the reply (a lone `<|channel>` opener) may bear on it.
  - The owner makes the key when it is time, and no key is asked of him before then. Its tokens count in the CI AWS
    budget.
- **ST-19.** A TLA+ specification of the claim, commit and wake protocol. M, `backend`. Parked: after criteria 1 to 8,
  and before or beside criterion 9's build only if the coordinator says so then (the owner, 2026-12-13, to the
  coordinator's recommendation: "write that into the roadmap (your TLA recommendation + extend the explorer to the
  commit path)"). Started 2026-12-14 by the coordinator's word.
  - **First version, 2026-12-14:** `specs/claim-commit-wake/` (its README: what is modelled, how to run TLC by hand,
    every run with its counts). Read from `store-fixes` at 0a32d2b4. **First result:** two nodes could run a turn of
    one actor at once with each clock inside the T/8 skew cap, since the lapse's widening covers only the holder's
    skew while a claimer judges the lease's end by its own clock; TLC's rule is an overlap exactly when the claimer
    leads the holder by T/12 + min(|holder's offset|, cap) or more. The cure, the cap at T/24, is pull request 848
    on `store-fixes`; the promise is restated in `docs/bugs.md` (row 401) and `docs/model.md`, and the store-side
    cure is a P3 row there. With clocks agreeing, the faults, timer and send runs finish with no error.
  - **The five modelling guesses, answered 2026-12-14:** guess 4 (a node id shared by two live processes) was
    K-86, fixed on `main` (pull request 851: the default id carries 8 random hex); guess 5 (a commit in flight
    across the cancel) is closed by the code (the commit checks the epoch under the agent row's lock, not the
    lease's end); guesses 1 to 3 (the offset's measurement error, a clock step between readings, a late tick and
    a late cancel) are the spec's `MeasureErr`, `StepMax`, `LateMax` and `CancelLate`, and give the budget: T/12
    is shared by clock disagreement and lateness, no overlap while P + E + J + Lt + Lc < T/12 with P ≤ the cap (P bounding
    every clock at every moment, J the holder's offset change since its last reading; J checked at one TTL, 24: a
    TTL 48 run stopped unfinished at 68,868,022 distinct states, depth 30, with no violation).
    No code changed; the promise is reworded as that budget in `docs/model.md` and `docs/bugs.md` (row 401).
  - **Remaining:** liveness (M: time made relative to now and clamped, epochs and steps normalized, fairness on
    the poll, the commit, the crash marker and hibernation); not started until the coordinator says.
  - **What.** One specification, kept to a few hundred lines, of the one protocol everything rests on:
    - claims and leases with epoch fencing;
    - the step commit (messages consumed, the recorded call's result, messages sent, messages withdrawn, new
      state);
    - the wake path (work notices, the watchdog, the lapsed-lease rule);
    - the faults the stores already model: a crash, a lease expiring, a commit applied with its reply lost, a
      dropped notice.
    Two nodes, two actors, small bounds, checked with TLC.
  - **Invariants to start from:**
    - no two nodes commit a step at the same epoch;
    - no message is consumed twice or lost;
    - a retried commit is idempotent (K-63's class);
    - a withdrawn timer never fires;
    - as liveness, a pending message eventually wakes its actor.
  - **Scope:** that protocol only, not the modules, the loop, the catalog or the stores' SQL.
  - **Why.** It finds design bugs in interleavings no test happened to hit (the lapsed-lease rule and K-63 were that
    class), and it becomes the precise statement of what `docs/core-model.md` says in prose.
  - **What it does not do:** check the Go or the procedures. ST-20 holds the shipped code to the same invariants.
  - **Cost:** a few days of agent work and a review, no spend beyond tokens.
  - **Decided when it starts:** where it lives (a `specs/` directory) and how TLC runs (in CI or by hand).
- **ST-20.** The wake-path explorer extended to the claim and commit path, with ST-19's invariants as its
  assertions, so the model and the shipped code are held to the same rules. M, `backend`. Parked with ST-19, and
  after it, since the spec supplies the invariants; if the spec changes an invariant, the explorer follows.
  - **What the harness already gives** (READ, `runtime/wakeexplore_test.go`, `wakeoracle_test.go`, `wakewalk_test.go`,
    `wakestores_integration_test.go`, about 4,800 lines):
    - a resident held at a named point of the wake path;
    - a generated, pinned set of event orderings (4,652);
    - each ordering in a `synctest` bubble that settles with no wait on time;
    - an oracle written from `docs/wake-path.md`'s table, with safety asserted always;
    - a reduced set (325) over SQLite and Postgres under `integration`;
    - a seeded two-node, two-actor walk with the fault events.
  - **What is new:**
    - hold points on the claim and the commit (claimed with no step yet, inside a commit before and after its
      apply, a reply lost);
    - the commit path's events (a commit applied with its reply lost, a lease lapsing mid-step, another node's
      claim);
    - assertions from the spec's invariants (one commit an epoch, each message consumed once, a retried commit
      idempotent, a withdrawn timer never due);
    - the ordering count pinned again;
    - the reduced set over both SQL stores.
- **ST-21a.** A consistency checker a live node runs, under the stability milestone. M, `backend`. After F-6 merges;
  built together with the copy and erase sweep's generic checks (its known-exceptions table stays in the tests).
  Owner, 2026-12-16 (through the conductor): "Yeah, so I want to add that milestone." and "deployment will often
  have a database that's inaccessible, so I'll have to have an admin route to pull the ledger and make these
  assertions."
  - A use case that reads through the stores and the module interface and reports findings, changing nothing; the
    tests call it, and so do an operator route and command: `GET /v1/admin/check` (operators) and `arbor admin check`
    (`--json`, pages with a cursor).
  - The checks run inside the node, which has the stores; the route returns findings, never the ledger. A finding is
    `{check, severity, app, partition, session?, actor?, what, detail}`, severity `error` (an invariant broken) or
    `warn` (stale, past a bound); the route never hides a finding.
  - Bounded per call: a row budget and a cursor of (session, actor, position). One check at a time per node, a
    second refused retryably (`conflict.check_running`). Every statement is plan-tested on both SQL stores; the
    ephemeral store is read by the session's key patterns only.
  - A module contributes its own checks through a new optional face of the module interface, so the kernel reads no
    module's tables.
  - Each session is checked in one snapshot (REPEATABLE READ on Postgres, one read transaction on SQLite). By
    default closed and archived sessions are checked, and a live one is reported as skipped.
  - Its checks: orphans (a module row whose session, partition or app is gone; the standing sweep); erase and purge
    residue, run with the keys the erase or purge answer returned (nothing in any store or blob home carries them,
    but what a module's PurgeKeeper names; no tombstone is kept); owed lifecycle calls older than a bound.
- **ST-21b.** The checker's costlier checks, after ST-21a. M, `backend`. Conservation of messages per actor (sent =
  consumed + pending + withdrawn), and the ledger against state (each step's recorded state hash re-checked), on
  request per session; `--live` checks a running session's conservation under one snapshot, where a step's commit
  is atomic.
- **ST-10.** The switch of the tests' Postgres that does not wait for the disk: finish the trial and measure it on
  a runner. S, `backend`, stopped mid-trial on branch `pg-test-durability` (`synchronous_commit` stays on: with it
  off a plan test read a different heap fetch count).

### Parked

- The remakes of `_maybe_close_session` and `_subtree`, and the poll's and the sweeper's reads of every agent:
  behind the items above in the coordinator's order; not sized yet (ST-6 gives each its line).
- An actor's own close ends its subtree (decided by the owner, 2026-11-13): after the P1s above, a plan first.

## The kernel

- **P3 decision (the state print, 2026-11-14).** **One print per session, not per actor** (decision 9's second point):
  any actor's claim moves the print, and each actor's last activity is resent. Worth a per-actor print only for
  sessions of many actors with frequent claims; nothing counts them yet.
- **P3 decision (the lease lapse, 2026-11-12).** **The alternative not taken: judging each resident at the exact
  instant.** A timer per resident at proven + T − m, rather than the verdict at the renewal ticks, would give a
  constant margin and always two attempts, at the cost of more machinery in the lease loop (a timer re-armed at
  every claim and every kept renewal). To be taken up if the bound (at least LeaseTTL/12 before the lease's end)
  ever needs to be tighter.
- **P3 feature.** **A module declaring its own allow-list subset** (F3, 2026-11-09): the host checks one
  list of what any module may stage; a per-module subset would need the host to know which module
  staged an effect, and a module's hooks get the agent's `ctx`.
- **K-42.** **P2 gap.** **The partition address, left open** (2026-10-11, `docs/model.md` §2.1): a post that reaches a running session as a caller
  with no seat there is refused as any post would be (no join on the way in); forks
  neither count nor are reached (an operator's copy, by id); a purge forgets what a
  `once` partition held (the partition has no row); `GetPartition` counts from the
  app's whole partition listing. Point (1), the join on the way in, is built (2026-11-20): `usecase.PostToPartition` seats a caller the root's open rule admits at the running session's revision. The address also reaches a caller's own instance of an instanced root, by the root's mode, made on demand (built 2026-11-21, `usecase.PostToPartition` through `Roots.OpenRoot`; the answer carries `instance`).
  **The owner's rulings (2026-11-20, through the coordinator).** (1) Build it: the partition address joins a caller the root's gate and policy admit (instanced roots by participant type, role-based access), the original intent. (2) Forks never count against a partition's rules, in any mode: closed as designed. (3) A purge frees a `once` partition and an archive keeps it used: closed as designed. (4) `GetPartition`'s counts at the store: built 2026-11-20 with no store change (`TallySessions` of the partition by revision and status, and `FindSessions` of its running sessions; `TestGetPartitionCountsAtTheStoreAsTheListingDoes`, the plan tests `TestAPartitionsStateReadsThePartitionByItsIndex` and `TestAPartitionsStateSeeksThePartition`); its one plan left, the SQLite running page with no statistics, is K-78 in `docs/bugs.md`.
- **K-43.** **P2 gap.** **The successor, left open** (2026-10-11): an archive or purge of the predecessor
  before the successor opened (the row survives an archive and links; a purge gives it
  up); an anonymous creator's successor (its token reaches no one); the partition post's
  open takes no steps cap; the successor runs the routing's latest revision even when an
  operator pinned its predecessor's.
  **The owner's rulings (2026-11-20, through the coordinator).** (1) A predecessor purged before its successor opens drops the owed successor: accepted. (2) For GA, the predecessor's final stream entry carries the successor's id and a token for it, readable only by the predecessor's token holder (otherwise an anonymous creator's successor reaches no one). (3) The partition post's open taking no steps cap is a bug: the same caps as any open, K-77 in `docs/bugs.md`. (4) The successor follows the latest revision, not a pin: kept.
- **P3 decision (the coordinator, 2026-11-20, from K-42.1; the owner's).** **Should a role or gate tightened after a
  session opened apply to joins into running sessions?** Today a join is judged by the session's pin, never the app's
  current settings: a self-join reads the role admits the session pinned at its open (`domain.RoleAdmits`), and the
  partition address's join (K-42.1, pull request 502) the role map of the session's pinned revision (`OpenRole`), so
  the two never disagree; a change to the role map (`role.*`, no `live` tag) reaches only sessions opened after it.
  A session keeping the definition it opened with is the model's rule, and removing access mid-session is a revoke:
  `DELETE /v1/apps/{app}/sessions/{id}/participants/{pid}` by a `session.grant` holder. The alternative: the stricter
  of pin and current, for the address and the self-join alike.
- **K-46.** **P2 feature.** **Placement, after the build** (`docs/2026-11-07-design-placement.md` §7, 2026-11-07; S1 to S4
  built): the Postgres router over several handles and the placement table in the
  catalog (a key or a range to a handle name; the handles' connection strings in the
  node's environment) wait for a customer or the load test. Left by the build, each a
  row when it is wanted: the module stores routed (a note or an artifact scoped to an
  app or a partition has placement "" until the placer reaches the module store);
  ledger positions, the owed-call order and `ClaimDue`'s priority hold within a handle
  only; `ledger_origin` and `ledger_blob` carry no placement (a fork's position map, a
  shared content-addressed blob); external-id uniqueness per app holds while one app is
  one placement (a hashing placer needs it per placement); a fork onto another app's
  definition keeps the origin's placement; the session views show no `placement`; the
  §3.5 and §3.6 of the design are statements on the boundaries test, not tests (the
  listing's keyset cursor landed 2026-11-08, Q8).
- **K-47.** **P2 feature.** **Caps wider than a session** (a partition, an app) need a counter shared between
  sessions; per partition, they are the tenant's (`docs/2026-11-07-design-placement.md` §5).
  (`docs/2026-10-04-design-kernel.md` §7.)
  **The owner's rulings (2026-11-20, through the coordinator).** For GA: per partition first, app-wide later.
- **P3 decision.** **A child has no stream**: only roots are tailed by clients. (`docs/2026-10-04-design-kernel.md`
  1c.)
- **The console's views, in one document.** `docs/2026-11-08-design-console-views.md` (2026-11-08) lists every
  projection the console's stamped page cards read, by level (the environment's, an app's with its
  Quality section, a session's), with what each carries, the conventions a view follows, the words
  table (console vs API) and the gaps the pages assume. The catalog's part is the row above; the
  quality module's part is in `docs/2026-11-08-design-eval-v2.md` §6; the rest (the hub views, spend by cut,
  the session's overview, topology, ledger with the trace by step, the chat board, diagnostics) is
  not yet a row of its own.
- (moved from `docs/bugs.md` 2026-11-21 by the coordinator: features, not defects) **P3 watch (2026-11-17, from K-12).** **An embedded type checker.** The owner's goal is to ship Microsoft's Go
  TypeScript compiler (TypeScript 7, `microsoft/TypeScript`) in Arbor once it has a public Go API, so every node checks
  a bundle's types the same way. Checked 2026-11-17: none is public (its packages are all under `internal/`; the
  programmatic API is said to come in 7.1). Look again at each TypeScript 7 release.
- **P2 decision (2026-12-18, found by the event-loop sweep after pull request 961; `backend`; for the coordinator to rule).** **A late model call's cost is lost from the ledger.** A model response that arrives after its turn sealed or ended has its checkpoint refused, `conflict.turn_final` (`turnRun.checkpoint`, `runtime/turn.go:1186`; the declined branch at `:1174` drops it silently). The trace: the gateway returns the response and `loop.run.call` records the exchange in its defer (`loop/generate.go:60-152`); `llmCost` prices it (`loop/exchange.go:422`) and the loop's own result meter takes it (`generate.go:95`); `checkpointModel` (`loop/journal.go:28`) goes through `stepBuilder.commit` to `checkpoint`, which adds the meter to the in-memory `MeterView` (`turn.go:1155`) before the guard refuses, and nothing writes that view back. The script host ignores `res.Meter` whenever a checkpoint exists (`script/turn.go:156-170`) and discards the result on error. So the call's tokens and `cost_micros` never reach a step row: `Metrics.Metered` (`turn.go:1827`, committed steps only), the session's `Meter` and `catalog_app_spend` (built from the session's final meter, `usecase/spend_record.go:141-142`) all miss it, and a turn resumed after a cancel by shutdown or lease loss calls the model again and pays again, only the second call on the ledger. The cost survives elsewhere: the exchange record (`domain.ExchangeSink`, `recordExchange`, `loop/exchange.go:140-215`, written with `WithoutCancel`, present unless `Config.Exchanges` is `off`), the gateway's metrics (`arbor.llm.calls`, `arbor.llm.cost_micros`, `model/gateway/gateway.go:806-811`) and the call span's GenAI attributes (`exchange.go:204-211`). A call aborted before any response is recorded nowhere (outcome `aborted`, `gateway.go:815`); the provider may bill partial usage. **Recommendation (backend's; the coordinator leans toward it and has not ruled):** commit a meter-only marker for a response that arrived, since the money was spent: a step that consumes and sends nothing and carries only the meter, written where the checkpoint is refused as final, so the session meter and the spend roll-up count it and a resume does not hide the first call. Against it: it adds a write on a path that is already refusing a write, and a sealed turn's ledger is otherwise final. The alternative is to leave the ledger exact to committed work and read late cost from the exchange record, which a spend report would then have to join. The ruling is the coordinator's.
- **P3 decision (2026-12-18, the purge's review, PR 976; `backend`; **ruled (conductor, 2026-12-19): as recommended**; the first half is built (PR 976), the tracking-ref removal and the opt-in erase are not).** **Should a purge or an erase also delete a coding workspace's pushed branch on the remote?** A branch the workspace pushed is also in the node's mirror as a remote-tracking ref (`refs/remotes/origin/arbor/<session>/<name>`) and on the remote. The purge removes the workspace's own refs and neither of those, so for pushed work the commits stay in the node's mirror and a fetch would bring them back. Recommended ruling (the coordinator agrees): a purge leaves the remote's branch (the remote is the person's repository and a pushed branch is published work) and removes the mirror's remote-tracking ref so the node stops pinning it, as a small follow-up PR; an erase (a partition's or a participant's erasure, where the promise is that the subject's data is gone) deletes the remote branch behind an opt-in setting such as `coding.erase.remote_branches`. The purge's own record is a file under `--coding-home` and the checker reports an owed record older than `PurgeRecordBound()`; that needs no row.
  **Ruled (conductor, 2026-12-19):** a purge leaves the remote's branch and removes the mirror's remote-tracking ref (`refs/remotes/origin/arbor/<session>/…`), as a small follow-up PR after 976; an erase deletes the remote branch only behind an opt-in setting (for example `coding.erase.remote_branches`, off by default). Open: the follow-up PR for the tracking ref, and the erase setting.

## The standard library

- **P3 performance (from K-60's activation profile, 2026-11-21).** **A smaller evaluation of the bundle at each
  turn's activation.** Every turn evaluates its bundle in a fresh VM (the design, kept), and evaluating it is 82% of an
  activation, about 480 µs of 580 on the support-desk app (`docs/bugs.md` K-60). Nothing says yet which of the SDK's
  or the app's top-level code costs it: a profile of `RunProgram` by JS function comes before any change (lazy SDK
  definitions are one candidate). Worth taking up when a turn's CPU matters more than now.
- (was K-45 in the kernel's table; not a kernel row, second read 2026-11-15) **P2 feature.** **Completion, declared on the actor** (`docs/scenarios/rpg.md` participant's chair,
  `support.md` developer's chair; not built). A root may already terminate itself with
  an outcome and a session closes with its last actor; the declaration (off by default,
  roots only, on the sheet), ending a session while other actors are live, and the
  agent tool are not there.
  **The owner's rulings (2026-11-20, through the coordinator).** For GA.

### The loop

- **P2 feature (split from the bugs' interrupted-setting row, 2026-11-21).** **An operator's word on a parked call's
  outcome.** A call in flight at a crash whose tool says `park` ends the turn (`conflict.parked`, the runtime's
  `parked_resume`); once an operator unparks the actor the call reads unknown (`loop/resume.go`, `domain.ParkedOnResume`,
  `InterruptedUnparked`): the operator cannot say "it completed, here is its result" or "run it again" (an `ask` call can
  be answered `{result}`). Proposal (`backend`, about M): `domain.UnparkPayload` gains `Calls`, by call id, an outcome
  (`completed` with a result, or `rerun`); `ParkedOnResume` returns it; `resume` reads completed as the call's result, rerun
  as the replay policy, none as unknown as now; the unpark route's body takes it, and the CLI's unpark a flag per call
  (`cli`'s, or `backend`'s).
- **P2 feature (split from the bugs' interrupted-setting row, 2026-11-21).** **An MCP tool's `interrupted` setting in an
  app's configuration.** A deployment sets an MCP tool's `interrupted` (replay, unknown, ask, park) in the tools file
  only. Proposal (`backend`, S to M): a settings key, tagged with its scope (app, actor) through `domain.KeyPolicy` and its
  words in `catalog/settings_schema_text.go`, applied by the loop over the tool's own annotation. Open question: the
  `tool.<name>.*` keys are overlay text (name, description, parameter descriptions,
  `docs/2026-10-23-design-overlay.md` §3.1); does a behaviour key sit beside them (`tool.<name>.interrupted`) or on a path
  of its own (`tools.interrupted.<name>`)?
- **P2 feature.** **The generated client package does not type a root's reply.** `script/tsgen` types
  roots, roles, client tools and events; a typed reply's `value` is `unknown` to a
  client until the package carries the schema's type (the contract has the schema:
  `Contract.Replies`).
- **P3 feature.** **Registry tools in a skill**; a skill carries script tools only. (`docs/model.md`
  §3.3.)
- **P3 feature.** **A `transfer` outbox kind** with a payload an external router reads.
- **P2 feature.** **`onBudgetExhausted`** as a hook (allow, hand off, extend) over `on_exhausted`.
- **P3 feature.** **The Supervisor**: its learned rules into a decision rather than the tail; a root's own
  allowance from settings; a webhook ping beside the activity feed; proposing a bundle
  fix through the build API. (`docs/model.md` §3.5; the `app/all` scope is checked at
  build since 2026-11-08, Q5.)
- (moved from `docs/bugs.md` 2026-11-20 by the coordinator: a built design's left-outs, features rather than defects) **P2 gap.** **Replay and fork, left open** (2026-10-11, `docs/model.md` §2.12; answers, joins
  replayed and timers waited for 2026-11-08, Q4; a replay's clock is its own row above):
  a case captured from `{session, at}` is an imported prefix and replays nothing (only a
  probe feeds a fork); the replay reads the origin's exchanges whole once per
  activation (an index by definition, or a cache per fork, when sessions grow long); a
  fork onto another release keeps the origin's release in its actors' definition urns;
  `params.fork.branch` is filled on read from the fact, not written; a Node replay host
  (replaying outside a node); Postgres re-keys a fork's copied rows on read with
  `_fork_rekey_json` (a regexp per id), so a long fork with many actors pays that per
  read.
- **P3 feature (moved from the tool retry's row in `docs/bugs.md`, 2026-11-20).** **An environment setting for a tool's retry** (attempts, backoff); today the retry is code only and not in the contract (`docs/model.md` §3.1).

### The model gateway

- **P3 feature.** **A typed reply never streams.** A typed agent's model calls are not asked to stream
  and its reply reaches the client whole with its step (2026-11-06): a fragment of JSON
  is of no use as text. Streaming the object as it fills (a partial value per delta, as
  several frameworks do) is not built.
- **P2 feature.** **A text call cannot ask for a schema.** `ctx.llm.text` (`loop/text.go`) returns text;
  the request's schema and the check a typed reply uses (`model.Structured`,
  `loop/reply.go`) are there for a `ctx.llm.object(schema)` to reuse.
- **P3 feature.** **Hedging** (`hedge_after`), off by default, as the half-open probe strategy.
- **P2 feature.** **A fleet-wide throttle**; the breaker's quota throttle is node-local.
- **P3 feature.** **The breaker's half-open probe pulling the next retry wake forward** needs a notice
  from the gateway into the runtime.
### Resource modules

- (was K-48 in the kernel's table; not a kernel row, second read 2026-11-15) **P2 deferred.** **Evals, second design, what is left** (`docs/2026-11-08-design-eval-v2.md`, agreed 2026-11-08; the owner: "we need to
  get this eval system resolved"): the eval as a predicate over the ledger that yields grades, the
  module renamed quality with the CLI area `arbor quality`, the experiment as the container of the
  offline loop (immutable numbered candidates on the experiment's base, cases with one owner and a
  holdout share, benchmarks as the standing set, runs
  graded by every eval that fires, probes with keep and formalize), monitors with a trigger and a
  due-grade service, finding matches and keeping them as cases, grades by revision for the
  ingress's page. Built in three waves, each gated and merged: wave 1 the matcher and the grade
  (`4455cf24`, §10); wave 2 the quality module, the renames, experiments, benchmarks, probes, the
  run loop and the app-level views (`00431c38`); wave 3 monitors with the live reading and sampling after the match, the trigger and the
  due-grade service, finding matches with keep and skip, the hub and the remaining views
  (`aed6a615`). Built; what the design leaves for later (§9: shadows, the traffic reading, the
  tuner) and the P2 rows from the waves stay. Console pages are the console session's; every wire change is accounted in
  `docs/console-handoff.md`. Later, recorded in §9 and not rows yet: shadows, the traffic reading,
  the tuner.
  **The owner's rulings (2026-11-20, through the coordinator).** After GA (shadows, the traffic reading, the tuner). Hill climbing becomes its main loop: make a change, measure it, promote a revision if it improves, tune again (from feedback the owner heard).

- **P3 feature.** **A declaration naming a policy function** the script host runs for a module's finer
  decisions. (`docs/2026-10-04-design-resource.md` §1.)
- **P3 feature.** **Search stage two**: embeddings through the gateway, hybrid ranking, BM25 alone
  without an embedder.
- (moved from `docs/bugs.md` 2026-11-20 by the coordinator: a built design's left-outs, features rather than defects) **P2 gap.** **`arbor:http`, left open** (2026-10-10, `docs/2026-10-10-design-http.md` "Built"): forks (§3
  of that design), `price_micros`, the per-endpoint rate, the two lint rules, the
  `HTTPCalled` latency metric and `HTTPExchange.Replayed` (the runtime-level test
  through `arbortest` with an injected transport is `http_runtime_test.go`). The
  sheet's `missing_env` probe reads the environment from the root (`http_module.go`)
  beside `secrets.Env`; one reader would be cleaner.
- (moved from `docs/bugs.md` 2026-11-20 by the coordinator: a built design's left-outs, features rather than defects) **P2 gap.** **The outbound target, left open** (2026-10-11, `docs/2026-10-04-design-resource.md` §5; the
  catch-up from the ledger built 2026-11-08, Q6): SQS, Kinesis and Kafka (validated,
  refused at use); batching; a per-receiver rate and `Retry-After`; an instanced root's
  outbound; a stream gone while its cursor is not closing waits for the root's next entry
  before the catch-up runs; a fork pushes nothing.
- (moved from `docs/bugs.md` 2026-11-20 by the coordinator: a built design's left-outs, features rather than defects) **P2 gap.** **Schedules, left open** (2026-10-11, `docs/2026-10-04-design-resource.md` §6; a firing made
  again after a node's death lands one session and one message since 2026-11-08, Q7): a
  time zone per schedule (UTC only); seconds and jitter; an `every` not aligned to the
  epoch; making up missed ticks; under `skip` with a partition, a fire made again finds
  the first's session running and records `skipped`, not `fired`, though its message
  landed once; inputs or labels of the session a firing opens; a cap on how many
  sessions `allow` under `many` opens.
- (moved from `docs/bugs.md` 2026-11-21 by the coordinator: a built design's left-outs, features rather than defects) **P3 gap.** **`arbor:node`, left open** (2026-10-11, `docs/2026-10-11-design-node.md` "Built"): steward
  trials against recorded sessions; a tool handler's calls replayed on resume (they
  re-run with the handler); a lint rule for an import with no policy in the target
  environment; routes, providers, config and identities from the module; no
  `drafts.patch` (`nodemod/config.go`: an app tuning itself stages a whole draft).

## Middleware

- **P2 feature (auth-required moves to the connections module).** **Agent2Agent (A2A)** (owner, 2026-11-05; designed 2026-11-07 and built 2026-11-08,
  `docs/2026-11-07-design-a2a.md` §8): an opt-in composition in TypeScript (a context agent and a
  task root instanced by key, the `a2a` builder, a declared lifecycle), the `a2a`
  ingress kind translating the wire onto it, every 1.0 operation, streaming, push
  through the outbound module's run-time targets, seed 21, the reference Python SDK
  passing live. Left by the design (§6): the tool source (Arbor calling an A2A agent,
  a remote task as a held call), the other bindings (gRPC, REST), public callers,
  `auth-required`, raw and url parts, the caller-credential seam. Left by the build
  (§8): `statusTimestampAfter`, the `acceptedOutputModes` check, `historyLength` on
  `SendMessage`, the agent's `working` entry committing only with the turn's final
  step (a checkpoint before the model call would commit it early).
- **P2 feature.** **A transport through Loa Edge Services** (owner, 2026-11-09;
  `loaapp/loa-edge-services`, nothing built there yet): the loaapp relay for Arbor nodes on
  Cloudflare's infrastructure, so an app is reached through the edge, A2A first and maybe
  the native API, without the node holding a public address. Arbor's side, to settle in a
  brief once the edge repo has a shape: how a node registers with the edge and keeps the
  connection it dials (outbound, so no inbound port); which routes the edge forwards (an
  a2a ingress's card and RPC, the http kind's open, post and stream); how the edge's
  identity reaches the node (the edge terminates the client's credential and signs its
  own, mapped at the node as any audience is); how `--public-url` and the card's interface
  URL name the edge. A protocol stays an ingress kind; the edge is a transport in front of
  one, never a kind of its own.
- **P2 feature.** **A lint for a client tool's `to: {role}`** naming an undeclared role; the approval's
  is built (`approvals/undeclared-role`, the defect pass D5).
- **P2 feature.** **No role choice at open** (2026-10-10, `docs/2026-10-10-design-application.md` §9): the role
  map and the root's gate decide the creator's role (`AppSettings.CreatorRole`:
  `OpenRole`, else the principal role), and `sessions.open` and `arbor session open`
  take none; the generated package wants the caller to choose among the roles the root
  admits (`sessions.open(..., {as})`, `session open --as`).
- **P3, folds into the connections module.** **The outbound delegation seam**: an interceptor chain and a credential store keyed
  by what `Identity.Ext` carries; the node ships the seam on the identity only.
  (`docs/2026-10-04-design-access.md` §5 4c.)

## The catalog and the directory

- **P3 feature.** **The ingress: left out** (`docs/2026-10-23-design-ingress.md` §10). Routing by a caller
  attribute or by partition (a fourth `Ingress.Target.Kind`; the shape allows it,
  nothing needs it yet). A hostname or a path per ingress (an ingress that is itself an
  HTTP surface on the node, with its own host, is a deployment question). The observing A/B run: an
  evals run over an ingress's closed sessions by revision (`docs/2026-10-21-design-eval.md` §9 E7;
  the split is the ingress's, the grading the evals'). Approvals on an ingress move (a
  second operator; the draft's approver fields exist, nothing reads them). The role
  map's form and the Ingress tab's forms are the console's (`docs/console-handoff.md`). Closed here: a metric carrying the ingress (I2's stats by
  ingress counted spend only; the `session.ingress` facet, I5, counts turns and steps).
- **P3 feature.** **Overlays: left out** (`docs/2026-10-23-design-overlay.md` §10). E7's harvesting (a case made of a
  session or a step from the console; today cases are added by hand) and the tuner agent
  that proposes variants within a run's `space` (stored and shown, consumed by nothing
  yet) and never promotes without the operator's yes; per-actor prompt text (one
  `prompt.style` differing between two agents: a declaration question, declare two ids);
  a schema for `var.*` values beyond a string (vars are declared untyped). Noticed while
  building: `arbor:node` has no `drafts.patch` (`nodemod/config.go`; an app tuning
  itself stages a whole draft); the
  prompt store's usage read counts running sessions by pinned pointer, not which
  revisions point at a version or a tag (the console derives those itself).
- **P3 deferred.** **Migrations between releases** (`migrate(state)` as a linear chain at the next
  claim) and **session upgrade** (`POST …/upgrade`, `upgraded` row, prompts re-pinned,
  the linter refusing root renames under a pending approval), deferred until the
  product is nearly complete; unpark as part of it (`parked_resume` confirmed by the
  operator: built for the resume rule's park 2026-11-13, the turn after an operator's unpark reads
  the call in flight "outcome unknown", `domain.ParkedOnResume`).
- **P3 design.** **The first production release's migration path** (`CLAUDE.md` "No backwards compatibility": versioned,
  approved migrations whose entry point is the node's schema check). The owner, 2026-12-15: "Yes, I agree that we should keep the
  migration separate from the server deployment. And in the event that it has to happen, I think that is maybe a reasonable kind of staged
  upgrade where if you have to support live code, you have to migrate version to version, kind of like Kubernetes." So the path is to
  be designed as staged, version-to-version upgrades: each release's code runs against the previous release's schema and procedures.
  A node never migrates at its start; `arbor admin migrate` is the one command.
  An operator sees two answers when a node's open refuses a database: `conflict.procedures_outdated` (the procedures'
  bodies are older: run `arbor admin migrate`) and `conflict.schema_outdated` (a table, column, index or routine
  differs from the bootstrap: delete the database, or drop the extra index or routine). K-88's row is closed
  (`docs/tasks-history.md`), so the line is here only.
- **P3 decision.** **Whether a definition URN keeps the release number** or moves to the revision.
- **P2 feature.** **Fleet-level model endpoints** named in `/v1/admin/config` and selected by name per
  app, with per-app keys the exception.
- **P2 feature.** **Param JSON schema validation; manifest validator warnings.**
- **P3 feature.** **Derived apps** as the tenancy primitive for a customer whose configuration differs;
  a library of agents shared across apps, when two apps want one.
- (moved from `docs/bugs.md` 2026-11-20 by the coordinator: a built design's left-outs, features rather than defects) **P2 gap.** **The filesystem workflow, left open** (2026-10-11, `docs/2026-10-10-design-application.md`
  §3, §6, §7): a deploy clearing an override its pulled default now equals (§5); `dev
  watch`'s test run (`test/` against recorded sessions); `settings set` with no `--env`
  editing `arbor.yaml`; promotion carrying the origin's defaults as they were at
  release (it carries the origin's current defaults document); the toolchain recorded
  on a build (promotion compares digests only).

## Deployment and observability

- **P3 feature.** **An idle actor takes its due timer turn itself** (seen fixing `TestATimerRunsAsWhoSetIt`,
  2026-11-09): today an idle actor hibernates and the poll claims the timer's turn, so production waits
  up to one poll interval (1 s) for it; the actor could take the turn itself. Two tests pin the current
  behaviour, so it is a contract change for the owner to call.
- **P1 feature.** **Content encryption** (owner, 2026-10-02; reaffirmed 2026-11-08, order against the
  connections module undecided): a codec over the stores encoding the content columns
  and nothing else. Content is the user's and the model's text and the tool results
  (messages, outbox entries), the model's items with the tool calls' arguments (the
  journal), the actor's state and projection (the compaction summary), memory notes,
  artifact content, the evals cases' captured prefixes and the archive file's rows;
  control stays clear (ids, kinds, positions, statuses, epochs, timestamps, costs,
  labels, the meter, the catalog, the directory). Envelope encryption with a key per
  placement (the tenant) wrapped by a master key, the session id as additional
  authenticated data; a stateless decorator in the shape of `store/routed`, applied at
  every seam the content crosses (the kernel's stores, the module stores, the
  ephemeral stream, the artifact store, the archive writer), with an honesty test in
  `internal/boundaries` classifying every store method and the contract suites run
  against the wrapped store. Decide the memory module's lexical index (encode it, or
  say the vocabulary is clear); check no Postgres procedure reads inside a content
  column; telemetry stays clear and free of content (the scrubber seam). A design
  brief first, the field list the thing to get right once.
- **P3 feature.** **A voice ingress kind.** The care v1 wire and a messaging-platform bridge are not
  ingress kinds: each is a service above Arbor (`docs/scenarios/support.md`).
- **P2 feature.** **A week's spend by actor needs a store of its own** (2026-10-11): the metric-backed
  rows (`by=actor|model`) reach back a day (a node reflects 24 h at most) and lose a
  node's account when it goes stale; the spend record keyed by definition, or the
  meter's series kept longer.
- **P3 feature.** **A clone across nodes over the API** (`arbor admin clone` is offline, single-node,
  on one machine); the S3 artifact store and Postgres read zero in the storage gauge
  (`arbor.node.storage_bytes`: the node does not hold them).
- **An ingress traffic view** (owner, 2026-11-08): the console's deployments page shows
  each ingress's configured split beside the observed one (told 50/50, getting 30/70),
  from telemetry, not from the sessions: `session.ingress` and `bundle.revision` are
  facets on every turn's spans and samples, so a named view over the metrics gives,
  per ingress and revision over a window, sessions opened, steps and the share; a
  console page reads a view made for it (`docs/2026-11-07-design-console-pages.md` §2, §3.7.3).
- **Shadows** (owner, 2026-11-08, "a killer feature"): an experiment's candidate graded
  on live inputs while serving nothing, forked from live sessions at the fork point as
  they run; one step (the model call alone, graded against the original's decision; at
  the fork point or in lockstep at every branch point, the first divergence marked),
  the window from the intercept record, or the window with tools' declared mocks.
  `docs/2026-11-08-design-eval-v2.md` §9; after the refactor lands.
- **Post-run analysis of an experiment** (owner, 2026-11-08; no action now): over
  successive runs, is quality going up or down, and has it stalled at a local maximum
  of what this change can reach? A reading over the lineage (the per-eval trend across
  runs the experiment's page draws), likely by the driving agent through the CLI after
  a run; feeds the tuner's stopping rule (`docs/2026-11-08-design-eval-v2.md` §9).
- **Saved session views** (owner, 2026-11-08; later): the session's Chat page is a board
  of tiles (a conversation tile per exposed root × participant identity, with act-as in
  dev mode; an actor tile for a non-root actor's inbox and outbox). A saved view is the
  board's state, templated by actor and root names so it applies to any session of the
  app, put by the driving agent through the CLI (`arbor session view put <name> --tiles
  …`) and opened by the console as the app's default or by name: "a dashboard view of a
  conversation for quick testing, without setting the session view up every time".
  `docs/2026-11-07-design-console-pages.md` §3.8.6.
- **P3 feature.** **Shared-module extractions** from the owner's other services: in-memory
  observability, a corporate authenticator, a feature-flag client, the cost-header
  transport.
## The authoring surface, console and examples

- (was K-36 in the kernel's table; not a kernel row, second read 2026-11-15) **P2 gap, parked (the owner's to open, with the large-ledger work; no session of that size in use; measured 2026-11-15, `docs/2026-11-15-report-oversized-book.md`).**
  **A session past about 100,000 ledger rows walks from its first row at each new head, bounded in memory.** Its book
  is over the whole books budget with the walk's state, so the guard assembles it by the reference's walk (0.6 s at
  100,000 rows, 3.3 s at 300,000, local figures); past the guard's own edge it is not kept either. Built 2026-11-15:
  one such assembly at a time on a node and the readers of a session sharing the assembly in flight (pull request
  265: peak heap at eight sessions of 100,000 rows read at once 0.81 to 0.87 GB, 2.4 to 2.5 GB before), and the
  budget's estimate counted from what the walk keeps (`usecase/session_activity_estimate.go`: the edge by shape is in
  the report's §7). What the gate does not bound, accepted: a session of few rows and large payloads reaches the gate
  with its rows already read (no figure measured for the rows times payload at which several at once would hurt); a
  book refused for placement is known only after its walk and is not gated; a walk that has begun is not interrupted
  by a cancel; the one let-through assembly of a dense session (one the rows' counts say fits and the walk's count
  says does not) is the fold's walk and is not gated, the gate being entered only when the rows' counts or the
  session's note say over the budget; and the notes are in memory, so after a node's restart every dense session is
  let through once again, and several at once then are not bounded (the size of that class, the row counts between
  which the rows alone say it fits and the count says it does not, was not measured). The cliff is at about 105,000 ledger rows of the long
  ledger's kind (where a book passes the node's books budget with the walk's state; the design's figure,
  `docs/2026-11-13-design-activity-assembler.md`, step 4's guard; the report's §7 gives the edge by shape); step 5 (pull
  request 249) changed neither the estimate nor the cliff. The long-sessions cure is not started: it is the owner's to
  open, parked with the large-ledger work. The two cures, each Large: freezing closed activities (a brief of its own;
  the real cure), and serving an over-budget book from the fold alone (moves the edge only to about 111,000 rows, a
  cliff still). A third candidate (2026-11-21, the coordinator's word), Large: the loop stamping each step with its
  activity at the write, read off the row as every other fact of a step is, so a cold read links a row to its act
  without assembling the session (it overlaps freezing closed activities: both make a closed activity a fact of the
  ledger rather than a fold's result). The cold read measured the same day, in `docs/bugs.md` (the Activity view's
  build): 2.7 s on memory, 3.8 s on Postgres and 18 s on SQLite at 100,000 rows (K-81), a 100,000-row book past the
  default budget. The newest page of view/ledger scanning every row of a kept book was done 2026-11-16 (its row, K-37 below).
  **Done 2026-11-16: a graded oversized read walked twice (S), now once.** The guard's walk (`assemble`, the oversized
  case) made the book without grades, then `graded` walked the whole ledger again to place them. The reader's grades
  are now fetched first and handed to the one walk of the flight (`ledgerBook`'s `grades`, `activityBook.gradesKey`); a
  reader whose grades differ looks again, and a book the count says fits (kept, so the ungraded walk's) is still walked
  a second time, as before. Same served bytes (the reference's walk with the grades, over the same fold view), same
  causes (`reference.oversized` and `reference.grades` once a read), the book still not kept, the gate and the shared
  flight unchanged; the books' estimate counts the book without its judged acts, so the keep or refuse decision is the
  ungraded book's. The band at the budget's edge was measured 2026-11-16: grades change no count (a judged act is one act
  in an activity before it settles, and settling reads it only for step runs, a position, a bool and an outcome that a
  reachable shape never flips; no activity splits, merges or appears, no counted string changes but the judged act's own,
  which the count takes out), and `TestTheKeepOrRefuseOfAGradedReadIsTheUngradedBooksAtTheEdge` pins the decision at the
  ungraded count less one byte, at it and one more, and a write (three rows) shorter and longer at that budget, for a
  node that knows nothing of the session and one holding its note, over four orders of first reads (graded, ledger, and
  each then the other): kept exactly when the ungraded book is within the budget, whichever read came first; the same
  decisions and counters before pull request 335 (only the walks, which it added, differ). Measured,
  `BenchmarkTheGradedActivityHeadMoving/rows=100000` (100,005 rows, a forward read after a write, local, three runs):
  1.91 to 2.33 s and 1.66 GB (11.1 million allocations) a read before, 1.16 to 1.23 s and 1.13 GB (7.0 million) after.
  `TestAGradedReadOfAnOversizedSessionWalksItsLedgerOnce` counts the walks. A use-case row: it does not hold the
  stability milestone's criteria.
  **The owner's rulings (2026-11-20, through the coordinator).** For GA or after, restated: paginate the Activity view at the source. The activity summary is built incrementally as steps are written and stored, so a page reads its page (today the book is assembled over the whole session and, past about 100,000 rows, rebuilt from the first row on each read). A store change, after the freeze.
- **P3 decision.** **Readers and writers must be roots** (2026-11-06; kept 2026-11-09 with its reason in `docs/model.md` §3.6: a reader of a breakout relay spawned many times would hear every private breakout, so lifting it needs the owner's call on scope): a spawned relay cannot have a
  listening agent, a reader reads one relay and declares no wiretap of its own, and a
  writer and its relay are both roots (the bundle refuses the rest). Lifting it means
  wiring a wiretap and a peer edge at spawn time rather than at the session's creation.
- **P3 feature.** **The relay's audience hook could name actors** (the owner's fan-out question,
  2026-11-06): an audience of actor addresses would send to inboxes instead of re-emitting,
  which makes a fan-out to agents that are not readers a hook result. A `router` (one
  message to one of several targets by a rule; seed 17 by hand) is the other behavior
  worth shipping if a second one earns its place; broadcast and fan-out are relays.
- **P3 feature.** **A message in the inbox can only be ignored.** A step consumes its batch whole; there
  is no acknowledgement to withhold and no selective receive that leaves a message for a
  later step (the owner's observation, 2026-11-06; nothing needs it today).
- **P3 (E7 only remains).** **Evals** (`docs/2026-10-21-design-eval.md`, 2026-10-21): cases, variants, runs, trials and results
  over fork, replay and compare; the kernel gains a session kind, an overlay, a table of
  intercepts on every recorded call (live, recorded with tolerate, stub, generate, fuzz,
  fault; a seed), an until and import (the ledger import: built 2026-10-21, K4, an archive
  file or a transcript in its shape imported as a session on any node, `docs/model.md`
  §2.13 "Import"); a tool gains before/after hooks
  and an output schema, and may be a mock (SDK, an evals-app bump); then the evals module,
  `arbor eval`, the judges, the simulated user, the tuner and chaos. Four waves in §9; the
  tuner is now the external coding agent (above).
- **P2 feature.** **Support-forest gaps**: a wake guard on a label, the `suggestion` outbox kind and its
  feedback event, the `examples/support-ts` capstone.
- (moved from `docs/bugs.md` 2026-11-20 by the coordinator: a built design's left-outs, features rather than defects) **P2 hygiene.** **The agent's surface: what the program left open** (`docs/2026-10-25-design-agent-cli.md` §8; the
  program, A1 to A6, is built: `5a37e9f`, `c51e8d3` A1; `a46e9d4`, `ea2646d` A2 and A3;
  `5bdf136`, `4492bc2` A4; `e4b2a84`, `19efc8b` A5; `2ed7825` A6). The drafter it retired
  replaced the configuration form with the sheet, JSON mode and an agent
  (`docs/2026-10-07-design-drafter.md`, 2026-10-07); the sheet and the draft stay, the agent is the
  external coding agent over the CLI (`docs/agent.md`). Open:
  - **The console module and `arbor:node`**: two in-process surfaces for nearly the same
    calls (drafts, prompts, revisions, labels, the sheet), the console module's only
    tenant now a test bundle. Fold them, and settle the module's name; a later brief.
  - **A shipped meta app**: an app that watches and mutates Arbor apps, as an external
    service over the API or a bundle on the console module. The owner's to write, if at
    all; nothing in Arbor needs to change for either.
  - **E7 as the external agent**: the tuner is the coding agent over `arbor eval`
    (`docs/2026-10-21-design-eval.md` §9 E7's note); E7's harvesting half (collections, the
    collector, "make a case of this step") and the A/B admission are still unbuilt.
- (moved from `docs/bugs.md` 2026-11-21 by the coordinator, deferred: test plumbing, about 3,000 lines, L, with no defect behind it) **P3 hygiene.** **Move `e2e_integration_test.go` and `app_test.go` onto `arbortest`**.

## The RPG app, a service above Arbor (its own repo, later)

The RPG app returns as its own process and repo, reaching a node through the API and
`@arbor/client` (`docs/scenarios/rpg.md`); its bundle publishes as any app's sources do.
Its earlier form, a second Go binary, is kept at a git tag (`docs/history.md`).

- **P3.** **The layered narrator**: a design still to do for the app's bookkeeping, a pass or a
  second agent proposing sheet and lore changes after each turn, so state does not
  rest on the narrator's memory. (`docs/2026-10-05-report-live-rpg-kernel-third.md` N2.)
- **P3.** **The table**: the doubled "Previously: Previously," boot line; campaigns as
  partitions throughout; sheets and the rule book as skills; rule search; a
  session-zero world builder; an AI player; the roll as an outbox event.
  (`docs/2026-10-05-report-live-rpg-kernel-third.md` N2, N10;
  `docs/2026-10-04-report-live-rpg-kernel-rerun.md` N1, N2.)

## Found by the coverage audit (2026-10-04)

Each has a test that pins today's behavior or a failing test body in the audit report;
the source is the test named.

- **P2 feature (the budget raise); the ledger-read grant P3.** **Peer edges, follow-ups (2026-10-08):** ~~a keyed peer edge for instanced roots
  (`guide[p2]` to `front[p2]`)~~ closed 2026-10-28 by peer edges by definition
  (`docs/2026-10-28-report-field-test.md` §3, caac48f and 167639a: an edge grants
  `@root:<definition>`, and a send names `front[p2]` or `front[*]`); a ledger-read grant as a future tool, with a parent
  checking in on a child as the case for it (owner: not built now; the wiretap is the one
  way); raising a session's budget in place (the creation page's spent-budget notice names
  no action).
- **P2 feature.** **Benchmarks and experiments account for a held client call** (owner,
  2026-11-11, from the decision above). A replay whose simulated user answers no held call now
  waits on an unrecorded client tool's call until its timeout or the cell's deadline, as a live
  approval already does there. Open: who answers it (the simulated user, a stub the case
  carries, the origin's answer where the origin has one), what the cell's deadline should be
  against the call's timeout, and how a cell that ended on such a wait reads in the summary.
## Loa Edge Services (2026-11-11)

Loa Edge Services (LES, its own repo, built by another session) is the cloud side an Arbor node can
attach to: Inference, Identity, Uplink, Email and Sandboxes. Its design is kept outside this repo. What
it asks of Arbor, as decided with the owner on 2026-11-11:

- **P1 feature.** **The node's Uplink client**: the dial, reconnect with backoff, requests replayed
  into the node's own handlers, opt-in per app; the node's public origin becomes a value per app
  (it is one flag, `--public-url`, today); the OAuth callback through one URL per tenant, the app
  named by a prefix of the `state` the node mints.
- **P1 feature, built 2026-11-12 but its last sentence (ID1 to ID5, `docs/2026-11-11-design-identity.md`).** **An
  outside issuer's tokens** (this is the OIDC authenticator row above, now with its first issuer): one issuer per node beside the built-in authenticators; `iss`, `tid` and `aud`
  (`arbor:<app>`) checked; the subject verbatim, its kind (`user:`, `agent:`) picking the audience by
  the node's configuration; `groups` exposed as attributes that roles admit on, which needs a role's
  attribute admission to match one of several values; `act` as the delegating actor; a verified
  token enough to be a participant; `scope` ignored; an edge `service:` principal never Arbor's
  `service` audience. Later: a group mapped to operator scopes, so an edge token opens admin routes.
- **P2 feature (owner, 2026-11-11).** **A fleet's configuration drift.** Nothing stops two nodes on one
  database from being started differently (one with a memory stream store beside a shared Postgres,
  a different trace store, a different master key reference, an older binary), and the mistake
  shows only when a request lands on the wrong node. Each node reports its effective configuration
  with the snapshot it already publishes for the fleet's metrics, and the fleet view compares them
  and flags a difference in what must match. This is the general answer; the Uplink document's own
  refusal of a second socket on such a fleet goes in its favour.
- **P2 design (owner, 2026-11-11).** **What an app costs, in one place.** Every cost that can be
  attributed is recorded at the finest level it can honestly be attributed to, by whatever incurs
  it. A step's: through the kernel's meter, on the ledger, as model spend is and as a tool already
  may (`domain.ToolCall`'s cost report); a workspace operation's sandbox time is the next one (the
  workspace protocol's reply carries `cost: {micros, duration_ms}` and the workspace actor
  reports it on the recorded call; built 2026-11-11, the row below). A session's or an actor's with no step to carry it (a sandbox idle between
  calls): reported against the session at its close or by the hour. An app's (a tunnel's object
  awake for open streams, stored blobs): one row an app, a source and an hour in the app's spend by
  the hour (`catalog_app_spend_hour` gains the source), never a row an action. The reporter owns
  its interval and keeps the database quiet: a cost of cents an hour is one row an hour. For the
  edge's products the node pulls the edge's usage by the hour and writes those rows; the console
  shows them beside model spend. Where the edge's inference ledger and the node's price-sheet
  estimate disagree, the edge's is the bill.
- **P2 feature (the edge's `usage/1`, 2026-11-11).** **A budget reached at the edge.** The edge stops an
  app's or a tenant's work when its monthly budget or its prepaid balance is spent, and says so in
  Arbor's envelope: `limit.budget` with 402, and 429 `limit.rate` past an app's request ceiling.
  Arbor's side: (1) (built 2026-11-11: `domain.LimitBudget`, `domain.LimitRate`, status 402 and 429, exit 7, the client and the documents) `limit` becomes a category of the error model (`httpapi`'s status mapping, the
  CLI's exit code, `@arbor/client`, the documents), never retryable for a budget; (2) `uplink/1`
  gains the `reset` code `over_budget` (not retryable) and nothing in `welcome`, replacing the
  plan-limit idea recorded earlier; (3) (built 2026-11-11 for the model provider:
  `model.Error`'s provider code, message and details read from the body, `model.ClassBudget` not
  retryable, the gateway's `BudgetHold` per endpoint and app, `domain.ModelLimit`, the park
  `budget_spent` with no retry wake and `code: limit.budget` and `domain.BudgetSpentMessage`,
  the operator's unpark releasing the hold (`runtime.Deps.Unparked`), a rate limit's wait as a
  wake that spends no retry (`domain.RateLimitWakes`), `{app}` and `{partition}` in a model
  header; `docs/model.md` §2.9 "A limit at the edge", §3.2) a 402 from the model provider or
  the blob store is not a failure to retry or fail over: the model gateway parks the actor with the
  reason, as its own `conflict.budget_exhausted` does.
  Left: the blob store's 402 is not read this way; the budget
  hold and the rate memory are node-local, and an operator's unpark releases the holds of the
  node that runs it alone (another node keeps its hold up to five minutes); a budget hold is
  per endpoint and app, so a `tenant_budget` refusal is met once per app on the endpoint; the
  breaker's throttle after a rate limit is per circuit, not per app; the console follows the
  new shapes (`docs/console-handoff.md`, 2026-11-11).
  Arbor's own budgets (a session's and an app's cap on metered spend) stay as they are, the finer
  of the two; the edge's is the ceiling in dollars a month.
- **P2 feature.** **The edge's usage, pulled by the hour**: the node reads `usage/1` from the last hour
  it stored to `closed_through` with the fleet's token (audience `edge:usage`) and writes one row
  an app, a product and an hour into the app's spend by the hour.
- **P2 note (the edge's addresses, 2026-11-11).** The edge's usage read is at
  `https://usage.loa.run/v1/t/<tenant id>/apps/<app>` and takes a token asked for one app
  (`edge.usage:read`, `app=<app>`): the hourly pull asks a token an app. Identity is at
  `https://id.loa.run`, a tunnel at `<app>--<tenant>.loauplink.dev` with the subprotocol `uplink.1`.
- **P2 design (with the attachments row above).** **Large content by reference.** An upload is two
  steps everywhere: ask for a target, put the bytes, then send the reference. Where the bytes land
  is a landing place, never the artifact store itself (a node's own address, its object store by a
  signed URL, or LES's blob store when the node is behind an Uplink). The node adopts the content at
  the door, before the message is committed: it fetches, checks the size, type and SHA-256 against
  what the root accepts, writes it as an artifact owned by the sender, and deletes the landed copy.
  The ledger names only the adopted artifact by its hash, so a replay never reads a landing place.

## Loa Workspace (2026-11-12)

The workspace engine leaves `module/coding` for a project of its own (`loaapp/workspace`; the owner,
2026-11-12; `docs/2026-11-12-design-workspace.md` points at the design and the plan). Arbor's part:

- **P3 feature (owner, 2026-11-12; not planned).** **An Arbor fleet serves one app through the Uplink**
  (`tsar`). Possible, and not being built: the owner's view is that a fleet of nodes and the Uplink
  serve two audiences, an enterprise and a hobbyist. The edge's answer, kept for the day it is wanted
  (2026-11-12): no new frame and no new field; one sentence of `docs/uplink-protocol.md` §2.7 changes
  (prefer the newest among sockets of one node id, which is the reconnect rule; across nodes pick the
  one with the fewest open streams); no request may need a particular node, so a followed stream is
  read by cursor from the shared store; the rate ceiling is per app and a fleet does not raise it.
- **P2 feature (owner, 2026-11-12).** **The `ws_` tools remember a file's version** (after the MCP
  binding): the module keeps the version each agent was last shown and names it in the edit, so the
  engine stays stateless and a model never carries a hash.
## Found by the load test on a runner (2026-11-16)

The runs and what was read from them are in `docs/load/2026-11-16.md` (the first, a failed baseline) and
`docs/load/2026-11-16b.md` (the second, which counted the work notices), `-16c.md` (the third, clean on K-54's
cure) and `-16d.md` (the fourth, on a real Valkey server, with the profile that found K-55).

- **P2 design row, M to L (2026-11-16, with K-55; not started).** **One blocking reader a node that reads for
  all its tails and fans out**, so N open tails cost one connection of the stream store, not N. Until then
  each open tail costs a connection of the readers' pool and the pool's size is the ceiling on a node's tails.

## Found while writing the quality report's API entries (2026-11-13)

- **P3 feature (moved from the client row in `docs/bugs.md`, 2026-11-21).** **An approval's timeout set per tool**: today it is the node's, one for every held approval.

