# Flake log

**Pull request and run numbers before 2026-12-23** (the swap to a fresh-history repository): the documents cite them as the old repository numbered them, and that repository is now `loaapp/arbor-archive`. "Pull request 961" and "run 50434998488" mean `arbor-archive`'s; this repository numbers its own from 1.

Every intermittent failure on a pull request or on `main`, with the sequence that produced it, its cause and its
fix, so the pattern stays visible. A flake on a loaded runner that passes locally under `-race` is a test that
depends on an order or on time: the fix is the test (or the product, when the order is one a user can hit), never a
longer wait and never a skip. Newest first.

**Stress seeds (2026-12-16, F-6, pull request 893):** the stress generator is version 12, with new fingerprints, and the SQLite stress seeds go from 3 to 4, because with 3 the generator no longer reached `binding-delivers-a-session-fact`. That is a larger budget, not a weaker assertion, and coverage of that case now rests on the seed count.

A failed required check is read before it is rerun: a rerun that passes proves nothing about the first attempt, and
the first attempt's log is the only evidence there is. Read it (`gh run view <run> --attempt 1 --log-failed`), say
here or to the test's owner what it showed, then rerun.

A timeout on a slow AWS runner is not a flake of a test. Until the pool's Graviton2 types are gone (decided
2026-11-14, `docs/ci-verdicts.md`, "The AWS pool's two speeds"), a job whose "Set up job" step says
`Instance type: c6g.2xlarge` or `m6g.2xlarge` runs 1.5 to 1.9 times slower than the others, and a package that
needs two thirds of its timeout elsewhere is killed there ("panic: test timed out after 20m0s"; `store/postgres`
on pull request 202). Read the instance type first; if it is one of those two and the failure is a timeout, rerun
it and tell `devops` the run, and do not send it round as a flake.

An AWS runner's own logs, since 2026-11-22 (loaapp/loa-ci pull request 3): CloudWatch keeps two groups for 7 days,
`/github-self-hosted-runners/loa-ci/user_data` (the boot) and `…/kernel_warn` (the kernel's warning-and-above lines:
an OOM kill, an I/O or file system error, a hung task; at most 256 KiB an instance), each with one stream per
instance id. Syslog and the runner agent's `_diag` log are no longer shipped: syslog was 82% of the account's log
ingestion, and a job's own log is in GitHub. When an investigation needs either (a runner that lost its connection,
a failure the kernel's warnings do not explain), ask `devops` to turn it back on: its entry goes back into
`runner_log_files` in loa-ci's `runners/main.tf` (the comment there gives both) and an apply, for the
investigation only.

## The patterns so far

- **A pool job queued behind a sibling.** The AWS pool's scale-up launches a runner for every job GitHub shows as
  queued, and its retry check sends a still-queued job back to it about once a minute. A matrix capped with
  `max-parallel` below its size on the `loa-ci` label shows its held legs as queued for as long as their siblings run,
  so each minute launches a runner that never gets a job, until AWS's recursive loop detection cuts the chain
  (2026-12-13 below). No pool job caps its matrix (`internal/boundaries`, `TestNoPoolJobWaitsQueuedBehindASibling`):
  every leg has an instance of its own; a leg that must follow another says so with `needs`, which GitHub does not
  queue until it can run.
- **A real timer beside an injected clock.** The test moves the injected clock; something in the node runs on a real
  timer and lands between the move and the next act (the sweeper, a resident's idle hold). Make the order certain:
  call the thing yourself (`Node.Sweep()`, `Node.WakeResidents`), and put a rule the test does not mean to exercise
  out of reach.
- **A scripted model that reads the newest message.** Anything another actor sends an agent reaches its model as a
  user message: a child's report, a peer's message, a child's lifecycle event, a wake. The loop drains its inbox
  before every model call after the first, so such a message can land between two calls of one turn, and then
  `scripted.LastUserText` returns it and `scripted.CalledSinceUser` forgets every call made before it. The helpers
  are safe for an agent nothing else messages, and for calls whose answer comes back as the call's result (a held
  call, an approval, a workspace's `ws_` tools); they are not safe for any call the agent makes after starting
  something that will message it, unless a join in the same response as the spawns takes the reports. Decide from
  the whole request instead: any user message that asks for the thing, any call of the tool in the items, a
  report's text anywhere; or spawn and join in one response, so no report can come between them. Then write the
  test: hand the responder the request in the order a loaded runner would produce, the report before the call,
  assert the branch you meant, and see it fail on the old responder.
- **A test that asserts one order of two actors.** Two actors racing (a child's close and its parent's turn that
  reads its report) may land in either order, and the node is right in both. Give each order its own test, and
  force it by holding a model call on a gate the test opens only after it has seen, in the ledger, what must come
  first; an order with nothing to hold between its two events cannot be forced from a test, so say so.
- **A check that allows a remote peer a moment and a local one none.** A close handshake is answered before the
  reader returns; the count is briefly stale in process too.
- **A wait that polls must poll cheaply.** A test's wait shares the store with the node it waits on. On SQLite that
  is one connection behind one lock, so a wait that re-reads a session's whole ledger every 10 ms holds the lock
  most of the time, and every commit of the node queues behind it. The harness's waits now ask a small read whether
  the session moved and read whole only when it did. Write a new wait the same way.
- **A cached package is not run.** Go's test cache answers for a package whose recorded inputs did not change, so a
  flake in it is seen less often on pull requests. A quiet pull request is not proof; the nightly stress run runs
  everything, three times, shuffled.
- **A span is recorded when it ends.** That is later than the commit a wait on the ledger sees. A test that reads
  spans right after such a wait must wait for the spans of the turns it means.
- **In the runtime's own harness, timers are fake.** A message for an actor that has just parked is inserted after
  the actor has hibernated, or driven through the helper that kicks on every hibernate: the notice of an insert that
  lands while the resident is on its way out is spent on it, and no poll comes to claim the message. Three tests
  have met this, the latest new with pull request 82; `runtime/budget_test.go` shows the wait to copy.
- **A tick that waits for one loop.** A test's tick that waits only for the dispatcher's poll lets the turn end
  before the renewal's and the sweeper's goroutines have run. Wait until every loop whose timer fired has armed its
  next.
- **A launcher written one way by one tool.** A test helper that depends on how a package manager happened to write
  a launcher script works on one machine and not another (pnpm 10's shim on the runners, pnpm 12's locally).
- **A job with no log and a lost runner is not a test.** On the AWS runners it is a spot interruption (the
  instance's state reason says so); on the hyperv host that night it was the VM out of memory. Read the runner's
  end before the test.
- **Firing every due timer fires the node's own loops too.** A test that trips a watchdog that way also runs the
  node's poll or renewal; stop the node, or account for the loops the test does not mean to run, before the clock
  moves.
- **A spy that sees a call begin has not seen it end.** Wait for the whole effect the assertion reads (the log
  line after the call, the notice routed by the dispatcher), not the first sign of it.
- **A port found free is free for that instant.** Binding `:0` and closing it yields a port from the kernel's
  ephemeral range; a neighbour's `:0` listener can be handed the same number before the test binds it again. Do
  not hold such a number across separate binds.
- **A test that can hang gets a guard of its own** on each step that should be immediate, so it fails in seconds
  saying what it waited for, not at the package's timeout.
- **Load a machine with copies of the test binary**, not shell busy loops: they stop when the tests do.
- **Cleanups run last registered first.** A cancel registered before a test server that is made lazily runs after
  the server's Close, which waits for ever on the handler nobody has cancelled yet: make the server first.
- **A Worker's test file with isolated storage stays well under a hundred tests.** Under vitest-pool-workers with
  storage isolated per test, a test's time grows with how far down its file it runs; at 37 tests no test reached
  0.3 s, at over a hundred the last took 6 to 33 s. Split such a file by subject.

## 2026-12-22 root package `TestABadFileRefusesTheBootAndABadReloadKeepsTheSources` (main's full run, `go (root-1)`): a data race on the test's own log buffer; first sighting, test fixed by pull request 1025, backend (ws-agentcore)

A test defect, not a runner's: the test (`credential_sources_test.go`, from pull request 1014) read a `bytes.Buffer`
log while the node's typecheck goroutine wrote to it. `TestAPlantedTokenIsInNoExchangeSpanOrLog` shared the buffer
and raced the same way (`-race -count=150 -cpu 2,8` reproduced it there).

- **Sighting 1**: run 50989727797 (main's 06:23Z full run, by the rule, head 5e48be1d), attempt 1, job `go (root-1)`
  (157417269529) on loa-ci-i-068bf0350f2e37244: `WARNING: DATA RACE` through `credential_sources_test.go` (lines
  106, 123, 229 to 240). The run's verdict job `go` (157426510630) failed with it. Not through `activity_note.go:51`.
- **Fix** (ws-agentcore, test-only): pull request 1025 swaps both buffers for `syncBuffer`.
- **Status**: open until pull request 1025 lands; then closed. A `DATA RACE` through this file on a run whose base
  includes it is a new finding for backend.

## 2026-12-21 arbortest `TestADumpWhileTheStoreIsHeldPrintsWhatItCan` (main's full run, `go (rest)`): the dump read "holder: none, waiters: 1" where a named holder was expected; first sighting, test fixed by pull request 1020, backend (ws-bump-012)

The test's gate is a transaction on the store's one connection, so the holder at that moment is whichever call took
the store's mutex first: often a node call (`PeekDue`, stuck without a deadline), sometimes one with a deadline (for
example `SessionSnapshot`, which hands the mutex to the next waiter when its context ends). A dump read in that
hand-over sees a waiter and no holder; on a loaded runner the waiter can be milliseconds from taking the mutex.

- **Sighting 1**: run 50868509235 (main's 18:23Z full run, by the rule, head 3e9a2004), attempt 1, job `go (rest)`
  (157009045220) on loa-ci-i-006939697c20d24b0: `arbortest/waitdump_test.go:334` and the logged dump. The run's own
  verdict job `go` (157020935174, on loa-light-2) failed with it. Did not reproduce in 100 local runs.
- **Fix** (ws-bump-012, test-only): pull request 1020 takes the dump again until it names a holder, bounded by the
  guard, with the gate held throughout.
- **Status**: open until pull request 1020 lands; then closed. A failure of this test on a run whose base includes it
  is a new finding for backend.

## 2026-12-21 infra: a loa-ci runner lost its link to GitHub 45 minutes into a stress leg (job `stress (sqlite-1-of-2)`); first sighting, open, devops

No test result exists for the leg: the job's annotation is "The self-hosted runner lost communication with the
server", its `stress` step never finished, and its log is gone (BlobNotFound).

- **Sighting 1**: run 50830582318 (stress by dispatch, branch `g3-fork-at`, head 9a3d1d25), job `stress (sqlite-1-of-2)`
  (156911035746) on loa-ci-i-0c8add091b4a14d31 (runner id 16238, arm64, pool `loa-ci`), 16:00:18Z to 16:45:22Z on
  2026-12-21. The job's `runnerName` is in the jobs API (`runner_name`), not in the run view.
- **Probable cause**: the ephemeral spot instance went away mid-job (a reclaim). Unproved: the instance's
  termination record needs the loa-ci sign-in, which has lapsed on purpose; it is read when a second loss, or
  another job's, makes it worth the sign-in.
- **What to do with one**: rerun that job only, after the run completes (backend does it); it is never a test
  failure and goes to no test's owner. A second loss on the same job or the same pool is a runner fault: tell
  devops with the run.
- **Status**: open.

## 2026-12-20 module/coding `TestAnOutputWaitMatchesWhatWasPrintedBeforeItWasAsked` (main's full run, integration): the test indexed `waits[0]` after a line was captured between the held answer and the notice; first sighting, test fixed by pull request 1012, backend (ws-bump-012)

The test asks an output wait and is answered `Held` (the line is not captured yet), then calls `notice` and
indexes `waits[0]`. A line captured between the held answer and the notice is answered by that notice, which removes
the wait, so the list is empty: `index out of range [0] with length 0`.

- **Sighting 1**: run 50662696421 (main's 18:23Z full run, by the rule, head 2de82d32), attempt 1, job `integration`
  (156328880940) on loa-ci-i-07dfe14b32d900f44: the package `module/coding` panicked at `remote_process_test.go:816`.
  Not a change of that head's own: the test is older than the head.
- **Cause and fix** (ws-bump-012, reproduced with the line delivered in that window): test-only. Pull request 1012
  makes the test wait for the host's capture to hold the line (the process output action) before it asks, and it
  indexes nothing.
- **Status**: open until pull request 1012 lands; then closed, and a panic of this test on a run whose base includes
  it is a new finding for backend.

## 2026-12-19 module/coding `TestAnExitWaitOnAHostIsAnsweredWhenTheProcessEnds` (the seatbelt job, on the owner's laptop): the wait's timeout beat a real process's exit, and the package hit its 15-minute limit; sightings 50520456493, 50528938966 and 50530649019, fixed by pull request 1000, closed 2026-12-19, backend

`TestAnExitWaitOnAHostIsAnsweredWhenTheProcessEnds` (`module/coding/remote_process_test.go:209`) starts a real shell
process (`read x < go; exit 3`) and polls it beside an injected clock, so a loaded machine lets the wait's timeout
beat the process's exit. Same family as `TestAWaitOnAHostIsAnsweredWhenTheHostIsLost`: a real timer beside an
injected clock. The seatbelt job's runner (`m5-seatbelt`, user `loa-runner`) is the owner's laptop, where the
sessions' local test runs share the CPU.

- **Sighting 1**: run 50520456493 (pull request 992, the forward of `store-fixes` into `main`, 45360281), attempt 1,
  job `seatbelt` (155884526571) on `m5-seatbelt`, 17:58 to 18:14Z: the wait answered "process p1 is still running
  after the wait's timeout (until exit did not hold)" where the test expects the exit with code 3; and
  `go test -count=1 -timeout 15m ./module/coding/...` hit its limit (900 s), where the package took 5 min 15 s in run
  50367409938 (pull request 976's seatbelt run). 30 of 30 pass locally without load. Backend read it first and
  reran the failed job once.
- **Sighting 2 (same cause, integration)**: run 50530649019 (the forward branch `forward-store-fixes-1219`, 9961c319,
  by dispatch), job `integration` (155916214606) on loa-ci-i-08a5b84f35db615d3:
  `TestTheFirstCallAfterAnIdleStopWaitsForTheHostAndIsAnswered` (`remote_actor_test.go:307`), 21.33 s. Backend's
  cause: main's two timing tests need a stand-in daemon without snapshots (its option landed on the forward);
  fixing those tests is backend's, next.
- **The load**: the sessions' local runs overlapped the job (load averages near 5 on that machine even when idle).
- **Fixes**: the test, backend's own small pull request to `main` after 992 (the wait's timeout must not race a real
  process exit, with a red under CPU load first); and the job, pull request 993 (it waits at most ten minutes for
  no other user's `go` or `*.test` process, and its test limit is 25 minutes).
- **Also seen**: run 50528938966 (the forward), the same exit-wait test.
- **Fixed**: pull request 1000 (merge commit e2942b82 on `main`, 22:54Z, 2026-12-19): both tests move the injected
  clock only after the real event is observed; each was red first (3 of 3) and 30 of 30 green with snapshots forced
  on. Pull request 993 (d6a30da3) made the seatbelt job wait for a quiet laptop and gave its tests 25 minutes.
- **Status**: closed 2026-12-19. A failure of either test on a run whose base includes e2942b82 is a new finding: it
  goes to backend with the run. The named-watch test's poll loop (`remote_process_test.go`, about line 506) is a
  separate row, backend's.

## 2026-12-18 runtime: a host operation's late `Checkpoint` commits on a `turnRun` concurrently with the runtime's end commit (data race, `activity_note.go:51`); three sightings, fixed by pull request 961, closed 2026-12-18, backend

Two goroutines commit on one `turnRun`: a host operation's late `Checkpoint` reaches `commit`
(`runtime.(*turnRun).checkpoint`, `turn.go:1183` → `commit`, `turn.go:1647` → `activityNote`, `activity_note.go:27`
→ `activityOf`, `activity_note.go:51`) while the runtime's own end commit runs on the same turn. The race detector
fails whichever test is running; it is not that test's or that pull request's code.

- **Sighting 1**: run 50221541910 (pull request 953 into `store-fixes`, 08d18285), attempt 1, job `go (root-1)`
  (154890166828) on loa-ci-i-0a5cd7a680ad2fcba (an m7g.2xlarge), package `github.com/loaapp/arbor`, test
  `TestTheOutboundWebhookCarriesWhoAnswered`: two `WARNING: DATA RACE`, "race detected during execution of test".
  Attempt 2 passed.
- **Sighting 2**: run 50268825081 (pull request 962 into `main`, 4aeb824c), attempt 1, job `go (rest)`
  (155045828775) on loa-ci-i-0ecf786e7737d7ad8 (a c7g.2xlarge), package `module/coding`, test
  `TestAHostNoticeThatFailsOnceDoesNotStrandTheWorkspace`: the same two races, the same frames. Attempt 2 passed.
- **Sighting 3**: run 50285710383 (pull request 964 into `main`, 29a80ca8), attempt 1, job `go (root-1)`
  (155103151344) on loa-ci-i-06565949d21daa04e (an m7g.2xlarge), package `github.com/loaapp/arbor`, test
  `TestTheOutboundWebhookCarriesWhoAnswered` again: the same race through `turn.go:1183` and `activity_note.go:51`.
  Not that pull request's code.
- **Fix**: pull request 961 into `store-fixes` ("a cancelled step waits for its host operations; a sealed turn refuses
  their commits"), merged into `store-fixes` as a40b11ff; forwarded to `main` by pull request 966, d5781f94.
- **Status**: closed 2026-12-18, when the forward (pull request 966, d5781f94) landed on `main`. A `DATA RACE`
  through `activity_note.go:51` on a run whose base includes d5781f94 (`main`) or a40b11ff (`store-fixes`) is a new
  finding, not this entry: it goes to backend with the run.

## 2026-12-18 store/postgres `TestNoStatementOfThePlanesOrModulesIsSlowerKeptThanFresh` (the release branch's night, kept plans): quality's keyed delete of an eval, 162 ms held against 70 ms fresh; first sighting, open, backend

Run 50213807270 (the 03:00Z night, started by the rule), job `kept plans` (154938053342) on
loa-ci-i-0fad3df63671e72b1 (a c7g.2xlarge), 05:59:24Z to 06:16:58Z, on `store-fixes` at facc0916. 201 statements
measured, 6 not measured; one failed the rule at `keptplan_k23_test.go:1163`: `quality | analyzed young | #8bc0c9 |
held 162.141 ms | fresh 70.449 ms | fresh generic 67.919 ms | DELETE FROM quality_eval WHERE app = $1 AND name = $2`.
Load average 3.45 at the test's start (the instance up 0 min), 1.08 at its end.

- **Not the shape of `#60ebec`** (the entry of 2026-12-17 below): that was a sub-millisecond statement failing only
  the 0.5 ms margin. Here the statement is slow on a fresh connection too: 70 ms for a delete by its key points at
  the delete's own work (cascades or foreign-key checks on quality's tables), not at a held plan.
- **Same family**: `quality | #595cbe` (`SELECT doc FROM quality_match … ORDER BY matched_at DESC`), printed beside
  it again as slow on a fresh connection too (held 223.8 ms, fresh 223.8 ms), as on main's night of 2026-12-17.
  Backend reads both (backend's report, 2026-12-18).
- **The count**: this is the release branch's night, so it is a red night.
- **Status**: open, first sighting; backend's. Nothing was rerun. A repeat goes to backend with the run.

## 2026-12-17 tests/scenarios `TestScenariosOnSQLite/AForkOfAnOpenActivityOwesItsOwnChildren`: the origin's activity note owes a scout the walk says has reported; first sighting, local only, open, backend

- **Seen**: by backend, locally in a full `-race` run behind the slot, on the root-key-refs branch (secrets only,
  on store-fixes 969fa3c0; nothing in it touches activity or the scenarios). Not yet on a CI run. The scenario
  itself passed (1.97s); the harness's end check failed, `arbortest.go:281` (`requireActivityNotes`, run in the
  node's cleanup): in the origin session `scouts.…010`, "the note of scouts.…011 at 32 says it is owed a report by
  scouts.…013; the walk expects [scouts.…012]" and "owes [012 013] with no call held". The test then passed 10 of
  10 under `-race -count=10`, and in an earlier full run of the same branch. Nothing was rerun on CI.
- **What it says**: the failing note is the origin's, not a fork's. The lead's step at 32 was written with both
  scouts owed, while the Activity view's walk, read at cleanup, has scout 013's report before that step. The node
  keeps running the scouts while the test forks, so one ordering of 013's report against the lead's step at 32
  makes the note (computed at the write) and the walk (computed at the read) disagree. Which of the two is wrong
  is backend's to find; the scenario's own assertions all held.
- **Status**: open, first sighting; backend's.

## 2026-12-17 model/gateway `TestEveryEventResetsTheIdleBound`: the old bound fires in the moment between arming the new one and handing it over; two sightings, fixed by pull request 986 (07b5a512), closed 2026-12-19, backend

- **Seen**: run 50066470824, job `go (rest)` (154350942388), on loa-ci-i-04f2f4eba8dc716ce (a c7g.2xlarge), 13:50:28Z.
  The head was pull request 930 at 58ecae4e (secrets and placeholder resolution; nothing under `model/gateway`).
  `gateway_test.go:924`: "the attempt ended: err <nil> events [response_started output_text_delta reasoning_delta
  reply_retract response_done]". The package passed on the PR's three later heads (5357f4f4, 1825c51c, d345d86c),
  and nothing was rerun (backend's report).
- **Sequence and cause**: the gateway's `reset` (`model/gateway/gateway.go`, the attempt's idle bound) arms a fresh
  timer with `Timers.After`, then hands it to the watching goroutine over `next`. The test's fake timers signal
  `armed` from inside `After`, so the test's `armed()` returns and its next `advance(2 * time.Minute)` can run
  before `next <- fresh`. The watcher still holds the previous event's timer, whose deadline (1 min left) that
  advance passes. It fires, finds `next` empty and cancels the attempt as idle, which is what the events show after
  the reasoning delta. The cause is the test's order: `armed` says a timer exists, not that the watcher has taken
  it. On the wall clock the same window is nanoseconds against a 3 min bound, and no user can hit it.
- **Fix** (backend's to choose): the test waits until the watcher has taken the fresh timer before it advances
  (a hook on the take), or `reset` hands over the timer before the harness can see it armed. Never a longer wait.
- **Sighting 2**: run 50369140649 (pull request 982 into `main`, g4-import-times-audience), attempt 1, job `go (rest)`
  (155391324662) on a c7g.2xlarge, 2026-12-18 19:24Z: the same failure at `gateway_test.go:924`, the same events
  ending `reply_retract response_done`, in 0.00 s. Not that pull request's code.
- **True cause** (backend, from the second sighting): it was not only the test's order. In the gateway itself the
  watcher goroutine could cancel a healthy attempt in the instant between `reset` arming the new idle bound and
  handing it over, and the gateway then retried silently. A user could have met it, as a retried attempt the events
  do not show.
- **Fix**: pull request 986 into `store-fixes`, merged as 07b5a512; its forward to `main` follows.
- **Status**: closed 2026-12-19, when the forward (pull request 992, merge commit 30298c42, 20:44Z) landed on `main`
  with `store-fixes` up to 99734b26: 07b5a512 is an ancestor of `main`. Sightings 50066470824 (pull request 930)
  and 50369140649 (pull request 982). A failure at `gateway_test.go:924` on a run whose base includes 07b5a512 is a
  new finding: it goes to backend with the run.

## 2026-12-17 module/coding `TestAWaitOnAHostIsAnsweredWhenTheHostIsLost`: the wait times out before the lost host answers it; the test races its own clock, open, fix assigned by conductor

- **Seen**: by backend, locally under `-race -count=20` behind the slot, not yet on a CI run. `origin/main` failed 2 of 20;
  the forward branch 2 of 20 to 9 of 20, with the same cause. At `remote_process_e2e_test.go:177` the wait answered
  "timed out: the external work did not complete in time" where the test expects "process p1 was lost … host was
  lost".
- **Since**: pull request 915 (rws-7-processes, d8bed7bb), which added the test.
- **Sequence and cause**: the test crashes the host, makes the held wait due and reconciles, then calls `pollUntil`,
  which advances the injected clock 16 s a turn until the agent has two answers. When the lost host's answer has not
  landed by the time a turn's advance passes the wait's own timeout, the timeout answers first. The cause is the test
  (a clock moved past a deadline the test does not mean to exercise; "A real timer beside an injected clock" above).
- **Not** Workspace v0.13.0's: `main` runs v0.12.0.
- **Status**: open; conductor assigns the fix.

## 2026-12-17 store/postgres `TestNoStatementOfThePlanesOrModulesIsSlowerKeptThanFresh` (`main`'s night, kept plans): one sub-millisecond cell over the bar, the outbound cursor's locking read; first sighting, open, devops

Run 49974936883, job `kept plans` (154124527190) on loa-ci-i-0e208345e26dd5b97 (an m7g.2xlarge), 07:23:52Z to
07:40:52Z, on `main` at cf3b5729. 203 statements measured; one failed the rule (held median at least twice fresh and
0.5 ms more): `outbound | analyzed young | #60ebec | held 1.461 ms | fresh 0.519 ms | fresh generic 0.460 ms |
SELECT session_id, ingre ... FROM outbound_cursor WHERE session_id = $1 AND ingress = $2 FOR UPDATE`. Load average 5.14
at the test's start, 1.08 at its end.

- The same night, the release branch's kept plans (run 49964004690, job 154084901046, an m7g.2xlarge, ece0f197) read
  the same cell `held 0.531 ms | fresh 0.525 ms`, green. Between ece0f197 and cf3b5729 nothing under
  `module/outbound`, `store/postgres/sql` or the test changed. Earlier readings of the cell: 0.119 against 0.113 ms,
  0.611 against 0.614 ms.
- The fresh generic plan (0.460 ms) is as fast as the fresh one, so a held generic plan does not explain 1.461 ms; the
  measure is wall clock over 20 runs of a sub-millisecond statement, on a runner busy at the test's start.
- Not a failure, printed beside it: `quality | #595cbe` slow on a fresh connection too and not in
  `keptPlanStatisticsDriven` (main only; the release branch printed none).
- **Status**: first sighting, read as timing and accepted so (conductor, 2026-12-17); no rerun, since a rerun that
  passes proves nothing. Main's red does not touch the count (the release branch was green).
- **Standing rule (conductor, 2026-12-17)**: a second red on `#60ebec`, or a first red of the same shape on any other
  cell (a sub-millisecond statement failing only the absolute 0.5 ms margin under load), goes to backend as a defect
  of the test's measure, not of the plan: the comparison should then rest on what a loaded runner cannot move (the
  plan's shape and buffer counts, or the best of several timed runs), not on one wall-clock sample.

## 2026-12-14 store/postgres `TestTheYoungPlansOfEveryProcedureUsedGrown` (integration, store-fixes merge 37721904): one extra red cell, the session-row read's fresh plan a Seq Scan; session_pkey's height, the survey now reads it, closed 2026-12-14, backend

Run 49189500111, job `integration` on loa-ci-i-03dff806db627d24a (a c7g.2xlarge spot), started 01:07:49Z, on
`store-fixes-merge-k85` at 37721904 (pull request 828: `main` into `store-fixes`, K-85, no SQL). Every subtest passed;
the closing exact match on the survey's red cells (`youngPlanRed`) failed on one cell it does not hold:
`analyzed young | (the store's statement) | SELECT id, app, release_version, status, grants, labels, params,
created_at, closed_at, me… #12ff4e` (now `#21475d`) = `red: fresh`, a Seq Scan on `session` (404 rows read for 4 kept) on a fresh
connection. The same cell was green (an Index Scan on `session_pkey`) in pull request 821's integration run
49172381013 on e9cc4852, on a c8gd.2xlarge; between the two heads only code without SQL changed. Backend's read (the
young-plan family is backend's, K-17): the planner's choice on a borderline cell, not a regression; the statement is
`SessionSnapshot`'s session-row read. A second run on the same head is dispatched as information; conductor rules
whether the survey accepts either outcome for this cell.

The cause is unknown. The candidates being checked (conductor, backend): autovacuum or autoanalyze racing the survey's
own ANALYZE; a generic against a custom plan on the fresh connection; the order the subtests seed in; a difference in
the embedded Postgres's minor version. The runs differed in instance: red on a c7g.2xlarge (Graviton3, the pool's
slowest type); green on a c8gd.2xlarge (Graviton4, 821's head) and, on the red run's own head 37721904, green end to
end on an m8g.2xlarge (integration run 49195464722, dispatched as information). Until the cause is in hand (conductor, 2026-12-14), a nightly red
on exactly this cell (`#12ff4e`, now `#21475d`; `analyzed young … red: fresh`) and nothing else goes to conductor with the
statistics the survey prints (backend is adding them, test-only) before anyone calls the night red or green; conductor
rules on it once.

**Cause (proved 2026-12-14, `backend` with `devops`):** the height of `session_pkey` when the fresh connection plans.
- **The cell's name (2026-12-16):** F-6 (pull request 893) added `origin_app` and `origin_partition` to the session's select list, so the statement's text and key changed: `#12ff4e` is now `#21475d`. The verdict is unchanged (red: held, fresh), and a red under either name is the same cell. The old name stays in this log for history.
- Ten full surveys on a c7g.2xlarge (`survey12ff4e-20261214T0219Z`, ceca22fe, five alone and five in CI's survey
  step, Postgres 17.5 in all) were red in 2 of 10: run 4 (loaded) and run 9 (alone).
- With young statistics the page read of sessions is a near tie, and the survey's arithmetic print shows what moved.
  In both reds the index path's startup cost is 0.27, against 0.14 in the greens. That's one more B-tree level, which
  the planner charges at 50 × cpu_operator_cost. It lifts the index path from 9.21 to 13.60, past the sequential
  scan's 11.49 or 12.54.
- Everything else was the same: the session table's pages (run 9 red at 12 pages, run 1 green at 12), its statistics,
  the settings, the server version, autovacuum and autoanalyze (never ran), and generic plans (none prepared).
- The height is physical and set by timing: the dead index entries the session rows' updates leave, and how many
  bottom-up deletion takes back before a leaf splits. A real young node lands either side the same way, so the cell
  is K-17's fourth statement (P3, accepted; `docs/bugs.md`).

**Withdrawn on evidence** (so nobody treads them again):
- The session table's page count. Padding it to exactly 10, 11, 12, 13 and 14 pages, after the seed and again just
  before the fresh plan, left the cell green every time.
- A heavier dead-version load. A snapshot held through the whole growth (227 pages) left it green and moved about ten
  unrelated cells.
- Load, autovacuum, generic plans and a minor version, as above.

**Cure, test-only (the coordinator's ruling):** the cell's expected colour is a function of what the survey measured,
not "either passes".
- The survey reads the page read's index-path startup cost on session_pkey on the fresh connection, with sequential and
  bitmap scans off so only the index scan is left. A bitmap index scan's line starts at 0 and does not show the
  descent.
- It classifies that cost by bands a level apart (`sessionPkeyHeight`). Where the list expects the cell's fresh column
  green, as on `store-fixes`, that column must be red exactly on the taller tree.
- A cost in neither band fails, naming the planner's arithmetic.
- On `main`, before the branch merges, the list already expects the cell red on both connections. There the tie is a
  sequential against a bitmap scan (11.49 against 12.99), which the height does not enter, so the list stands.
- Held by `TestTheSessionPkeysHeightIsReadFromItsStartupCost`.
- From this change's merge to `store-fixes`, conductor's interim rule ends: a red on this cell is a red.

## 2026-12-13 `main`'s weekly stress, `stress (sqlite)`: the leg outgrew its timeout on a c7g (281 minutes against go test's 280); not a hang, not a test; the leg split in two

Run 49129618351 (`main` at 217fed49, dispatched with the weekly legs), job `stress (sqlite)` on
loa-ci-i-0c2fad003ecef897f, a c7g.2xlarge spot (Graviton3), 16:29 to 21:10Z: `panic: test timed out after 4h40m0s`,
`store/sqlite` at 16800.254 s, the running test `TestStressConcurrent (1h17m20s)`, so the tests before it had taken
about 3 h 23 min. The goroutine dump is a busy test, not a stuck one: two goroutines runnable, one running, seven on
`sync.Mutex.Lock`, one on a `WaitGroup.Wait`, one in a `select`, and the test's main goroutine in its `chan receive`
for the 77 minutes of the running test. The same leg on `store-fixes` the same afternoon passed in 248 minutes on a
c8g.2xlarge (Graviton4); on the hyperv host it took 242 to 272 minutes. One leg of 200 seeds fits no limit on the pool:
go test's 280, the job's 300, the instance's 330-minute life.

The cure (devops, conductor's rule): sqlite runs in two halves of its seeds on two instances, the plan deciding each
half's range so that together they are exactly the one leg's seeds (`scripts/scheduled-inputs.sh`, `stress_legs`;
`scripts/workflows`, `TestTheSqliteHalvesRunExactlyTheOneLegsSeeds`), and every stress leg carries its own timeouts:
twice the slowest time seen, never under a c7g's, go test's a few minutes under the job's so the dump prints. Not pinned
to a CPU generation: the split holds on any type the pool hands out.

## 2026-12-13 the AWS pool: two held stress legs sent the scale-up round its retry loop until AWS stopped it; not a test; the caps dropped

AWS's recursive loop detection stopped `loa-ci-scale-up` (its notice to the owner, 19:16Z). The chain: scale-up, the
`loa-ci-job-retry` queue (a 60 s delay), the job-retry Lambda, the `loa-ci-queued-builds` queue, scale-up again. Its
jobs: the weekly `shuffled (unit)` legs of the two timing runs, 49129618351 (`main`) and 49129620680 (`store-fixes`),
created 15:45:38Z, held by `max-parallel: 1` behind their integration legs until 16:11 and 16:19Z. GitHub showed them
as queued, so job-retry sent each back 16 times (15:46 to 16:03Z) and every pass launched a spot runner that found no
job: 13 runners, 150 instance-minutes, about $0.29 with their disks (Lambda, SQS and logs under half a cent). AWS cut
each chain at 16:03Z; the build queue has no dead-letter queue, so the two cut messages are received and dropped again
every 120 s until its 24 h retention ends them. No job lost a runner, nothing else was queued, and the scale-up
launched normally all evening. The first weekly legs on the pool (hyperv ran them before 2026-12-12); not loa-ci
pull request 5. The cure: the shuffled matrix and mutation's sweep run their legs at once (the caps were the shared
host's), the pattern above, and in loa-ci a dead-letter queue, an alarm on dropped recursive invocations and a retry
count under AWS's cut.

## 2026-12-13 root `TestTheBootDoesNotWaitOnTheIssuer` (integration, store-fixes merge 91f83d87): the fake issuer saw two key fetches, not one; the harness's, fixed 2026-12-13, backend

Run 49153440586, job `integration` on loa-ci-i-06ae7a58d2bdc08d9 (a c7g.2xlarge spot), started 19:29:34Z, dispatched on
`store-fixes-merge-1213` at 91f83d87, a merge that changes no Go under the identity code:
`identity_issuer_test.go:566`, expected 1, actual 2, "the boot's one fetch, landed". Every other package passed. No
other failed `ci.yml` or `stress.yml` run since 2026-11-20 (38 runs, every failed job's log) has this test's failure,
so this is the first seen. Backend's read, not proved yet: the outside token's 503 path verifies while the boot's
fetch is held, and a second fetch starts after the hold's release rather than joining the single-flight, a race of
the held fetch and the request on a loaded runner. The identity code is backend's (ID1 to ID7); backend chases it
after K-84 part 2.

**Cause** (`backend`, proved): not the request; the harness. `arbortest`'s `AwaitIssuer` called the provider's
`Refresh`, which joins a fetch in the air but starts a new one when none is. After `release()`, the boot's held fetch
can land before the test's goroutine reaches `AwaitIssuer`, and on a loaded runner it did: `Refresh` then fetched a
second time. **Fix**: `Provider.Await` joins a flight in the air, returns when the set is held, and fetches only a
set never got (or whose last attempt failed); `AwaitIssuer` calls it. `auth/oidc`'s
`TestAwaitJoinsTheFlightAndFetchesNothingOnceLanded` lands the boot's fetch first, then awaits. It was red under
`Refresh`'s rule (2 fetches), and green after.

## 2026-12-13 runtime `TestAFailedWithdrawalLeavesTheTimerPendingUntilTheResumeCommitsIt/one_handle` (store-fixes nightly, shuffled unit): the node resumed the crashed turn before the test read the inbox; the test's order; fixed 2026-12-13, backend

Run 49129620680 (store-fixes at 7832e98d, the nightly's `shuffled (unit)` leg, an m7g.2xlarge), 16:22:40Z:
`withdraw_fault_test.go:61`, `"[]" should have 1 item(s), but has 0`, the check "a failed commit withdraws
nothing: the timer is still pending". The log shows the order: epoch 3's commit fails (the injected deadlock), its
crash marker commits, and epoch 4 starts (`resume=1`) and commits the withdrawal at .137, all before the test reads
`pending()`, and before its `h.node.Kick()`, which it never reached. A crash hands the lease back at once
(`Node.forget`, runtime/turn.go: release on `TurnEndCrash`, a latency optimisation) before `onTurnEnd` tells the
test, so the agent is claimable, and still due, the moment the test hears the crash; on a loaded runner the node's
own claim wins the race to the inbox. The test assumes nothing resumes until its kick. 600 runs locally under
`-race` (`-cpu 1,4`, the same commit) passed, as a race of this shape does on an idle machine. The same test is on
`main`, whose nightly passed it the same hour.

The fix is the test's (a real dispatch beside the test's acts, the first pattern above): hold the resume until the
check (the scripted behavior can block the third start, or read the inbox inside the crash hook), never a wait.
Sent to `backend`, the runtime's owner.

**Fix** (`backend`): the test holds every step after the failing one (the scripted behavior's `before` hook,
released once `pending()` has been read), so a resume the node claims on its own cannot commit the withdrawal
before the check, whoever claims it. 100 runs under `-race` and the package under `-shuffle=on` passed. The
node's own early claim did not happen on an idle M5 (a probe waiting for it timed out 40 of 40), so the race is
not forced here; the hold makes the check's order independent of it.

## 2026-12-13 loaapp/circles `test/mail-reach.test.ts` MR2 on the arm64 pool: a third of the runs red at line 116; the pool's disk, cured by TMPDIR on tmpfs

- **Seen** (devops): circles `main` 49127284597 (30327da, 15:22Z), its first run after circles pull request 201
  moved the test job from the hyperv host (x64) to the AWS pool (arm64). The job ran alone on an m7g.2xlarge. 1 of
  894 tests failed: MR2 ("requires explicit mail_reach on new same-owner agents"), "expected undefined to match
  object" at `test/mail-reach.test.ts:116`, the stand-in's grants read just after the RPC. Pull request 202's head
  failed in the same file (the stand-in's group state read as undefined).
- **Measured** (devops, conductor's ruling): six dispatched runs of the test job at 30327da on throwaway branches.
  - Uncapped: 49127806988 (m7g, green, 121 s), 49127811522 (c7g, MR2 red, 120 s), 49127816353 (c7g, green, 122 s).
  - With vitest capped at `--maxWorkers=4`: 49128361273 (m8g, green, 107 s), 49128363711 (m7g, MR2 red, 122 s),
    49128367127 (c7g, green, 125 s).
  - With main's run and pull request 202's, that is four reds, all in MR2's file, every one at line 116, the
    file's first test. No other test failed. The cap left the rate at one in three, and the instance type did
    not decide it, so the cure is the test, not the placement and not a worker cap. Owner: `circles-backend`,
    who is reproducing it on branch `mr2-repro/1`.
- **Cause** (`circles-backend`, proved 2026-12-13): the disk, not the test. The Workers test pool keeps each
  Durable Object's SQLite (and R2) under `os.tmpdir()`, `/tmp/miniflare-<hash>/do/…`, with an fsync per commit. On
  the pool `/tmp` sits on the root volume. One box (m7g.2xlarge), the same code, run 49133878048: the whole suite
  three times on the root volume came out 3 of 3 red (the long MR2 test past its 15 s; a store's flush 808 ms on
  average, 60 s at most), and three times with `TMPDIR=/dev/shm/…` 3 of 3 green (246 ms on average, 479 ms at most).
  The file alone was 60 of 60 green: only the whole suite's eight-way parallelism queues enough fsyncs. My first
  six runs were the same effect, MR2 being the first test to cross the line. That is why the worker cap changed
  nothing.
- **The volume** (devops): every pool runner boots a 40 GB gp3 root volume (`root_volume_size_gb`, loaapp/loa-ci)
  at gp3's baseline, 3,000 IOPS and 125 MB/s, with no IOPS or throughput set. Two runs of the suite with `vmstat`
  and `/proc/diskstats` beside it (circles 49133816283 on a c8gd.2xlarge, green; 49133818761 on an m7g.2xlarge,
  red): the CPU about 85% idle on average, at most 3 to 5 tasks runnable and 1 to 2 blocked, I/O wait at most 13
  to 20%. On the c8gd, about 67,000 writes in the suite's 104 s, some 640 write IOPS on average, each taking
  about 1.5 ms. The suite is bound by each fsync's latency on network storage, not by the volume's IOPS ceiling, so
  more provisioned IOPS would not cure it. (The c8gd's own local NVMe was not used: the pool mounts nothing on it.)
- **The rule**: a suite on the Workers test pool (vitest-pool-workers, miniflare, workerd) that runs on the AWS pool
  sets `TMPDIR` to a fresh directory on `/dev/shm` in its own CI step, and fails if `/dev/shm` is not tmpfs:
  `storage=$(mktemp -d /dev/shm/<name>.XXXXXX); trap 'rm -rf "$storage"' EXIT; export TMPDIR=$storage` (circles
  pull request 206, `.github/scripts/one-suite.sh`). Do it in the step, not in the runner's environment: arbor's Go
  suites share the pool and keep embedded Postgres under the temp directory, and on tmpfs they would fill memory
  (/dev/shm is half the box's RAM, 8 GB on a c7g.2xlarge). Any repository whose workerd suite moves to the pool
  needs this line first. loa-edge-services' Identity reds on pull request 283 ("storage not isolated: an earlier
  test lost its connection") are being tried against the same line.
- **Noise, not a cause**: every run, green ones included, logs 3 to 8 workerd lines `[vitest-worker]: Timeout
  calling "resolveId"` (or `"fetch"`), sometimes followed by `abortAllDurableObjects` and an alarm scheduler
  `SQLITE_CANTOPEN`. These lines turn up in green runs on Graviton (m7g, m8g, c7g) as often as in red ones. Don't
  chase them as a failure's cause; read the run's `FAIL` lines.

## 2026-11-27 loa-edge-services `main`, "Deploy identity": wrangler's fetch failed after the upload; not a test

- **Seen** (reported by `edge`): run 46065025526 at d77cc30, on hyperv-i9-5. "Apply database migrations"
  succeeded; `wrangler deploy` (4.84.1) uploaded loa-identity at 20:50:06Z, then 14 s later said "A fetch request
  failed, likely due to a connectivity issue" and `✘ [ERROR] fetch failed`.
- **Read**: the step after the upload, on the path from the hyperv host to Cloudflare's API. Cloudflare's status
  page shows nothing for that time. Two later pushes to `main` were cancelled by the next, and the newest,
  6afe408 (run 46066327324), deploys Identity again (its deploy legs were under way as this was written); the
  failed run was not rerun.
- **Next**: a second one from the hyperv host in a week puts it with the host's path to GitHub (2026-11-23,
  below) as a question of the host's network.
- **Second one** (2026-11-28): loa-web's deploy, below, the same `fetch failed` from wrangler on the same runner
  about five hours later. With the stalled npm request there too, it is now a question of the host's network,
  put to the owner (the host is his).

## 2026-11-27 loaapp/circles (local): back-to-back runs of vitest-pool-workers left thousands of loopback sockets in TIME_WAIT, and the next run could not connect; open

- **Seen** (reported by `mail`): `workers/circles`' `pnpm test` (vitest 2.1.9, vitest-pool-workers 0.8.71) on the
  owner's laptop about 19:00 UTC, load average about 10. Not seen in CI. After three full runs and one
  single-test run in about 12 minutes, the next full run had five tests in a row in `test/mcp.test.ts` time out
  at 15,000 ms, and the run after it failed within seconds before any test ran.
- **What it said**: `connect(): Can't assign requested address; address = 127.0.0.1:<port>` 13 times, then
  `Fallback service failed to fetch module ... Connection refused` 12 times.
- **The count**: `netstat -an -p tcp` showed 6,263 sockets in TIME_WAIT against 118 established; 100 s later, 21,
  and the same code passed (433 tests). macOS gives outgoing connections 16,384 ports (49152 to 65535) and holds a
  closed one in TIME_WAIT for twice its MSL of 15 s.
- **Reading**: each run opens thousands of short loopback connections between workerd and the pool, which sit in
  TIME_WAIT once closed; which side opens them, and whether they could be kept open, is not found. Many such runs
  close together on one machine, from one session or several, can use up the ports a new connection to the same
  address needs. That fits the fallback refusal below, seen while other sessions ran the same pool.
- **Runners**: the hyperv host's four heavy runners share one VM and so one port range, and run these suites back
  to back; they have not shown it. If they do, the error above is the sign.
- **Workaround**: about two minutes between full local runs. Owner: `mail`.
- **Confirmed** (reported by `edge`, loa-edge-services, the same afternoon, about 12:40 to 13:00 machine time):
  the vitest-pool-workers packages failed partway, a different one each run (sandboxes at 42 of 125 and 70 of
  100, uplink, witness, meter, llm-gateway; `origin/main` too, in meter), with workerd's `jsg.Error: internal
  error`, `Isolated storage failed. There should be additional logs above.`, `ERR_RUNTIME_FAILURE` or no tests.
  One said it outright: `{ errno: -49, code: 'EADDRNOTAVAIL', syscall: 'connect', address: '127.0.0.1', port:
  55684 }`, with 4,109 sockets in TIME_WAIT against 126 established. Load average 6 to 7, spikes to 18. Ruled
  out: memory (5 MB of swap), file limits (11k of 491k), stray workerd processes, two packages at once (they run
  one at a time). Each package passes alone, and a full run passes at load 4 to 5. So workerd's own loopback
  connects fail when the machine's ephemeral ports are spent, and the "internal error" and "isolated storage"
  lines are what that looks like from inside. `edge`'s gate now waits for fewer than about 1,000 in TIME_WAIT.
  Widening the range (`net.inet.ip.portrange.first`) or shortening `net.inet.tcp.msl` is the host's
  configuration, the owner's to decide.
- **Not this, and deterministic** (`edge`): in miniflare, an R2 object read with `get()` whose body is never
  consumed breaks isolated storage; check existence with `head()`.
- **Second count** (reported by `mail`, about 21:05 UTC, `workers/circles`): `pnpm test` straight after `pnpm
  fixtures` (one vitest file) failed with 11 lines of `Can't assign requested address`, and `netstat -an | grep
  -c TIME_WAIT` read 15,957, nearly the whole range of 16,384. After up to 200 s it read 3,026 and the rerun
  passed (481 tests, no such line): a run passes well above zero, somewhere under 6,000. What else was opening
  sockets then, and the runners' own counts, were not read.
- **Third** (reported by `edge`, 11-28, loa-edge-services `workers/identity`, `pnpm exec vitest run`,
  vitest-pool-workers, worktree `me-not-found`): two runs in a row failed before any test, "Test Files 29 failed
  (29), Tests no tests", every file with the fallback service's `connect(): Connection refused`; TIME_WAIT read
  9,325 at the second, load average 8 to 16. After a bounded wait to under 3,000, the next run started at 822 and
  passed (29 files, 453 tests). A run just before, at higher load, ran all 453, so it is the sockets, not the load.
- **Who makes them** (devops, the same evening, a first reading): of 1,163 sockets in TIME_WAIT, 1,026 were
  loopback connections to 127.0.0.1:8939, a `wrangler dev --local` workerd that a loa-web Playwright e2e run
  serves its pages from, its clients the browser's processes. The count held at about 990 over 20 s, and a closed
  socket lives 30 s in TIME_WAIT (MSL 15 s), so that one e2e run closes about 33 connections a second and holds
  about 1,000 by itself. The rest of a peak of 9,000 to 16,000 is the vitest-pool-workers suites (the counts
  above), several running at once from different sessions. Whether the browser or workerd could reuse
  connections (keep-alive) is not found.
- **Guard until then**: before a vitest-pool-workers run, wait (bounded) for TIME_WAIT under 3,000 (`edge`'s
  gate; `netstat -an -p tcp | grep -c TIME_WAIT`). The lasting fix is the owner's: a wider ephemeral range
  (`sudo sysctl -w net.inet.ip.portrange.first=32768`, until a restart) or a shorter `net.inet.tcp.msl`.

## 2026-11-30 loa-edge-services "Sandbox image": the image check's two timestamps raced, "the authority came whole at 1700 ms; trusted at 1687"; the check, not the change

- **Seen** (reported by conductor, read by devops): run 46500088826 (a dispatch on `agy/mail-mcp-cors`, a mail-only
  change), attempt 1, job "Sandbox image" 142135509913 on GitHub's `ubuntu-latest`, step "Build the image and ask
  each tool for its version": `FAIL the authority came whole at 1700 ms; trusted at 1687`. conductor reran the
  failed job.
- **Read** (devops): `workers/sandboxes/scripts/check-image.sh:264-274` fails when the store's "trusted" stamp is
  earlier than the test's "arrived" stamp. The two are taken by different processes: the writer notes "arrived"
  once its write has returned, and the store can trust the whole authority within that window. A 13 ms gap
  is that measurement, not a command racing a half-written authority. It's a test that measures time on a loaded
  machine (CLAUDE.md's rule): the fix is the check's, by stamping "arrived" before the write's last byte, or by
  checking order through the store's own record and not two clocks. Owner: `edge`.

## 2026-11-30 tests/scenarios `TestScenariosInMemory/AnAlwaysCutModelParks` (shuffled, integration): after a park and a clock jump the root lost its lease every epoch and never parked again; the harness's, fixed 2026-12-12

- **Seen** (devops): stress run 46346557335 (the night's dispatch at 03:21Z, main), leg `shuffled (integration)` on
  hyperv-i9-1, 03:21:40 to 03:48:06Z, `go test -race -tags integration -shuffle=on -count=1 ./...`,
  `-test.shuffle 1796009049132712945`. `scenario_empty_exhaust_test.go:185`: "arbortest: timed out waiting on the
  ledger" (21.64 s) in `driveToPark`. Every other package passed. Seed and trace kept as
  `stress/46346557335-1-shuffled-integration`. The run was then cancelled at 04:45Z, on conductor's word, for a
  release waiting on the heavy runners, so its stress legs did not finish.
- **What the ledger shows**: the scripted model always ends on `FinishLength` while thinking. Epochs 2 to 4 each
  crash `unavailable.model_empty` after three calls, as the test expects, and at row 25 the root parks, with a retry
  wake (attempt 1, backoff 1m). After that wake, epochs 6 and 7 crash the same way. Then, from epoch 8 on, every
  turn crashes `lease_lost` at step 1 (`"recorded":"resume"`): 114 `lease_lost` rows, and no second park, so the
  test's wait never ends. `driveToPark` moves the injected clock to each retry's `DueAt` (`n.Clock.Set`) and kicks
  the node.
- **Read** (devops, not proved): a lease that lapses for good once the clock has jumped. Each new epoch's lease is
  already past its end when its first step commits, so the turn is fenced and resumed again and again. Whether the
  shuffled order (an earlier test in the package leaving the shared clock or node in some state) or the jump itself
  is the trigger is not known. The seed reproduces the order. Owner: `backend` (the kernel's leases), conductor to
  route. Stress is paused until the 12-03 usage reset, so no rerun yet.
- **Cause** (`backend`, 2026-12-12, proved): the harness, not the kernel. `WaitLedgerAdvancing` (and `WhileAdvancing`)
  run `advanceToNotBefore` every 10 ms tick, which jumped the injected clock to an open turn's not-before
  (`OpenTurnNotBefore(newest step's CommittedAt, FailedTurns)`, 5 s doubling to 60 s) whenever the agent's newest step
  was not final. A turn in flight has that too: each step the running epoch committed set a later not-before, and on a
  loaded host the tick caught each one, so the clock moved 30 s and more past the claim with no renewal between, and the
  next renewal gave the lease up (`lapse`). The next epoch resumed the unmarked one as `lease_lost`, which never counts
  toward `lifetime.max_retries`, and the jumps repeated under it: no second park. No node's clock jumps under a live
  turn, so the kernel's leases are not at fault. Read from the run's ledger dump (epoch 8 commits three model steps and
  no marker; every later epoch one resume step). Alone the scenario passed 40 of 40 under `-race`.
- **Fix**: `advanceToNotBefore` does not move the clock while this node holds a live lease on the agent (a recorded
  crash releases its lease, so a turn waiting its backoff still advances; another holder's lease, a stopped node's, may
  still be jumped past). `arbortest`'s `TestAdvanceLeavesALiveLeaseAlone` holds it: a second epoch's second model call
  held in flight, FailedTurns 1; red before the fix (the clock moved 5 s under the live lease), green after.
- **In production** (read, not run; the coordinator's question): one real jump of a node's clock under a live turn
  (a paused VM, a laptop asleep, an NTP step) lapses one lease and costs one `lease_lost` resume, and is bounded: the
  next claim runs the behavior (its max-retries park skips a `lease_lost` ending, `countsAsFailure`, `runtime/turn.go`)
  on a lease renewed at its real cadence, so the turn finishes or fails on its own count; the one jump's cost is that
  the store's `FailedTurns` counts the epoch (the open-turn backoff, 5 s doubling to 60 s) and `domain.FailuresSince`
  counts it toward `lifetime.max_retries` should the turn crash again before it makes progress. A second `lease_lost`
  needs a second lapse (another jump, or renewals failing for the whole margin), so nothing loops on one jump.
- **Seen again, commit predates the fix** (`backend`, 2026-12-13): slow-machine run 49094084161 (GitHub's hosted
  `ubuntu-latest`, 2 vCPU, GOMAXPROCS=2, `stress-ng --cpu 2` beside `go test -race -shuffle -tags integration ./...`)
  on 6ae2e97e, which is older than the fix's merge (67687c5e). Two scenarios of the same family failed, both driven
  through `advanceToNotBefore`: `TestScenariosInMemory/AnAlwaysEmptyModelParks` (72 model calls, expected 54: two
  extra runs before the park) and `TestScenariosInMemory/ProgressIsNotParkedByTheTotalOfFailures` (2 crash markers,
  expected at least 3: a crash recorded as `lease_lost` leaves none). Every other package passed. Not a new failure:
  the CPU hog slowed the turns enough for a jump to land inside one. The check is the same hog run on a commit with
  the fix (criterion 5's run 3).

## 2026-11-29 loa-web e2e on `main`: the Browser checks outgrew their 12-minute bound; not a test; raised to 15

- **Seen** (reported by `circles-web`, recorded at conductor's ask): two main runs red on the step's limit with every
  test passing. Run 46318204134 (03ced67, pull request 219), job `e2e` 141522582327 on loa-ci-i-0ffac7719a71fe196:
  the last test passed, the 1,256th, then "The action 'Browser checks' has timed out after 12 minutes". Run
  46320740650 (710b396, pull request 221), job 141528220455 on loa-ci-i-06f16a7fdd16f0148: "1257 passed (12.2m)",
  then the same. Deploy was skipped both times.
- **Read** (devops): the suite's own growth. The step took 10.5 to 11.3 minutes on the eight green main runs before
  them, 20:02 to 22:26Z, and 12.2 minutes on both of these. Each was a fresh AWS machine, so the runner isn't the
  cause. loa-web pull request 222 (314b85a) raises the step to 15 minutes and the job to 26. That leaves about
  three minutes of growth, so the next fix is to split the suite (shards or a second job), not another raise.
- **Also**: after the timed-out step, "Orbit perf (one worker)" failed at its first line, `rm -rf playwright-report
  test-results`: "cannot remove 'test-results/.playwright-artifacts-1/traces/resources': Directory not empty".
  The machine is fresh for each job, so it isn't left from another job: the step that timed out left a process
  still writing a trace into that directory while `rm` ran. The fix is the perf step's: write to a directory of
  its own (`--output` and the report's directory), so nothing needs removing, or let the browser step end its
  processes before the next one starts. Owner: `loa-web`.

## 2026-11-29 every repo's light jobs queued 20:00 to 20:30Z behind 10-minute backup checks on the one light runner; not an outage; a second light runner

- **Seen** (reported by `loa-web`, then conductor): from about 20:00Z every job asking for hyperv-light queued: loa-web's
  main runs 46303956546 and 46305524710, pull request 205's run 46305411060 (the fix for a crash on the Circle page,
  customer impact), arbor's `changes`, loa-edge-services' deploys, Circles' deploy.
- **First read, wrong** (devops): "hyperv-i9-5 has taken no job since 20:02Z", the runner down or wedged. The
  in-progress job devops read showed no runner name, and devops did not list i9-5's jobs across every repo before
  saying so. That read is in loa-web pull request 207, arbor 778, loa-edge-services 187 and circles 161.
- **What it was** (the owner's agent on the host, then checked against the jobs): every runner online. i9-5 ran
  loa-edge-services' "The checks catch broken copies" (`backup-identity.yml`, about 10 minutes, on its pull requests)
  three times back to back: 20:01:52 to 20:12:48Z (run 46304161242), 20:12:56 to 20:22:37Z (46305032707) and 20:28:30
  to 20:39:52Z (46306635294). Every 25-second light job in four repos waited behind those runs, up to 20 minutes.
  Separately, loa-edge-services' "Deploy sandboxes" waited about 27 minutes for GitHub's `ubuntu-latest`.
- **Done**: the four pull requests above route their light jobs by a repository variable (loa-web, loa-edge-services
  and circles `LIGHT_RUNNER`, arbor `CI_LIGHT_LANE`, each a JSON list of labels; unset, hyperv-light), set to loa-ci
  for the night. That added light capacity, so the routing helped, for that reason. On the owner's word one hyperv
  runner moves to the light workload: hyperv-i9-3 carries hyperv-light alone, i9-1, i9-2 and i9-4 hyperv alone
  (arbor pull request 779 admits i9-3 in the light guards). Since 21:19Z the variables are unset, and light jobs
  land on i9-3 and i9-5, heavy ones on i9-1, i9-2 and i9-4. The ten-minute check moved to the heavy lane in
  loa-edge-services pull request 191 (a321e72): on hyperv with a ci-slot and a pnpm store per runner, on pull
  requests only for the backup's code, its workflows and the migrations; its first run took slot 2 on hyperv-i9-2.
  "Copy, fetch back, restore" stays light.
- **Lesson** (devops): before calling a runner down, list the jobs it ran across every repo. A runner that is busy
  looks the same in one repo's queue. Owner: devops for the runners, `edge` for the backup check's lane.

## 2026-11-29 loa-web e2e, `e2e/circle-rings.spec.ts:81`: an agent's sparkle read its name before the stub had set it; a race in the test; fix sent

- **Seen** (reported by `circles-web`, recorded on conductor's word): loa-web pull request 201's run 46298741525,
  "what the pointer is on › an agent's sparkle says its agent, its task and how long; a mark says its words":
  `expect(name).not.toBe("")` at line 85 received `""`. It passed on main's run 46298540431.
- **Read**: a race in the test, not the page or the runner. `withAgent` sets the agent's name inside the route
  handler, as the Arbor view's response passes through; `open()` returns on the shell's paint, which can come
  before that response, so `named()` read the name before it was set. Which came first decided the result.
- **The fix** (sent to `loa-web`): read the name after the sparkle exists, after
  `await expect(sparkle).toHaveCount(1)`, with no new wait. Owner: `loa-web`.
- **The same file, another case** (reported by `loa-web`): main run 46323510014 (373e223), "a quiet circle … every
  project is a still ring": `expect(projects).toBe(3)` received 0. The count was read once with `page.evaluate`,
  before the web-first wait for the rings, so it was the same kind of race. Fixed in loa-web pull request 229:
  both counts are now `toHaveCount(3)`, which waits. A count read once, before a web-first wait, is the pattern
  to look for in the rest of the file.

## 2026-11-29 loa-web e2e, `e2e/orbit-perf.spec.ts:122`: the new `orbit:paint` gate's first flake, a 39.7 ms frame beside the job's other three workers; the perf cases, moved to one worker

- **Seen** (reported by `edge` and `orbit`, read by devops): run 46217718265, attempt 1, job `e2e` 141205582987 on
  loa-ci-i-0953db3aa15b89386, about 02:59Z, loa-web pull request 154 (branch edge-inference-1.7, head 06c0825),
  which touches only src/edge. "on a phone › Survey to Watch to Survey, the stage's height easing, 4x slower CPU":
  "the Orbit's own paint, max" received 39.7 against `< 33`; its p95 was 7.4 ms, and a 51 ms long task fell in the
  same window. 925 other tests passed. edge reran the job (attempt 2).
- **Read**: the first flake of the gate loa-web pull request 135 put on the Orbit's own User Timing measure (the
  entry of 2026-11-28 below). One frame in 364 went far over; on the same base the phone case's max has been 10.8 to
  32.2 ms. An AWS runner holds one job, so the contention is the job's own: `fullyParallel` with four workers
  in CI, three other tests running beside the perf cases, which are serial only among themselves.
- **Fix** (conductor's ruling, no spend): loa-web pull request 156, merged 2026-11-29: the main step skips
  `orbit-perf.spec.ts` (`E2E_SKIP_PERF`, `testIgnore`; local `pnpm e2e` still runs it), and a step of its own runs it
  after the rest with `--workers=1` and the same bounds, with its own 5-minute limit and report artifact; Browser
  checks has 12 minutes, the job 22. Its run 46218890295: 921 tests on 4 workers, none of them perf; then "Running 5
  tests using 1 worker", 49 s; `orbit:paint` p95 3.4 to 3.8 ms at rest and 6.8 on the phone, max 4.3 to 4.9 and
  11.3, no long task of 20 ms or more (beside three workers on #155's merge run: p95 6.4 to 10.1, max up to 17.2).
  The dedicated perf runner is closed unless this step flakes. Owner: `orbit` with `loa-web`.

## 2026-11-29 loa-edge-services, Identity `claims.test.ts`: hundreds of direct calls into the Worker from one test lose a connection on CI's Linux workerd, "Network connection lost"; fix in review

- **Seen** (reported by `edge`, read by devops): twice, "reads of the admin API are capped at 300 a minute for one
  tenant, …", with workerd's "Error: Network connection lost.": run 46218356314, job 141207438946 on hyperv-i9-4,
  03:01Z, pull request 155 (head 4cccf00), with 50 reads at once; then run 46219160803, `main` at 890076e, job
  "Typecheck + dry-run deploy" 141209826235 on hyperv-i9-2, 03:11Z, with the reads one after another, after
  "disconnected: stream disconnected prematurely". It passes locally on macOS.
- **Read** (edge's): not calls at once, as this entry first said: on CI's workerd (Linux, 1.20250906.0), hundreds
  of direct calls into the Worker (the `toWorker` pattern the Circles fix below brought in) from one test
  invocation lose a connection part way, about 6.5 s into the 300 reads. Through `SELF.fetch` each call is its own
  invocation and it does not happen. The test's own, not the runner's.
- **Fix**: loa-edge-services pull request 156: that test's reads go back to `SELF.fetch`, a named exception in the
  guard, until a seeded count replaces them so no test makes hundreds of calls. For anyone copying `toWorker`: no
  test makes hundreds of direct calls. Owner: `edge`.
- **Answered** (devops's probe, 2026-11-29, loa-edge-services branch devops/probe-direct-calls, deleted after):
  it is the VM's CPUs oversubscribed, not ports, versions or bindings alone. Read-only, on hyperv-i9-1 to i9-3
  (Linux 6.8.0-149, 16 CPUs, 16 GB; local ports from 32768; `tcp_tw_reuse=2`; conntrack limit 262,144):
  - pass 1 (run 46267502125), one suite at a time, Identity and Sandboxes six times each: all passed. One Identity
    run leaves about 19,000 loopback sockets in TIME_WAIT (the pool opens a connection per binding call), and the
    VM's count sat at 22,000 to 28,300; Sandboxes' two lost connections each round are expected by its tests.
  - pass 2 (46268214381), two suites at once, three rounds: all passed, TIME_WAIT to 32,000, load up to 20.
  - pass 3 (46268703333), the CI job's `pnpm test` in four copies at once, two rounds before devops cancelled it:
    every copy lost connections (52 to 130 each) and failed Identity tests, mostly "what a resource is told" (the
    GRANTS_CIRCLES binding's calls), with TIME_WAIT only 781 to 3,616 and memory above 13 GB free; the load was 26 to
    34 on 16 CPUs. It also starved Circles pull request 152's run on hyperv-i9-2 (13:43 to 13:47Z, `resolveId`
    timeouts), devops's doing, owned to circles-backend.
  So workerd's links to the pool's own servers drop when the VM runs at about twice its CPUs, and the same load gives
  Circles' `resolveId` timeouts. Two such suites at once are safe, four are not; the remedy proposed to conductor is a
  limit on how many run at once on the VM, no host change.
- **The question, as listed** (2026-11-29 at edge's ask): why a direct call into the Worker from a test loses
  its connection on CI's Linux workerd (1.20250906.0) under load or after many calls, and never through `SELF.fetch`
  nor on macOS. The signature, from run 46261237921 (hyperv-i9-2, 12:18 to 12:20Z, a loaded VM; edge kept the log):
  `kj/async-io.c++:60: disconnected: stream disconnected prematurely`, then `Uncaught (in promise) … Network
  connection lost.` and `api/streams/internal.c++:2212: disconnected: pump canceled`, 7 such lines, 7 of 508 tests
  failed, 6 in authorize-connections. To find out: the same file on a quiet VM, then with the VM loaded on purpose,
  on Linux and macOS, counting calls per test to the first loss; a minimal Worker outside Loa if it repeats, for
  workers-sdk. Meanwhile edge moves the heavy authorize-connections tests to `SELF.fetch` with a per-test call
  guard (conductor's ask).
- **Another data point, on a VM under ordinary load only** (reported by `edge`, its log kept): `main` run 46263683819 at
  e6b2ac1, "Typecheck + dry-run deploy" on hyperv-i9-1, 12:42:35 to 12:47:20Z: sandboxes' `test/lifecycle.test.ts` >
  "a save the platform keeps for thirty days > is taken again while a sandbox stays awake and only reads…" timed out
  at 15 s, 1 of 215, with workerd's "Network connection lost" and "the daemon could not list its tools". No stress
  leg ran then; beside it on the VM were only pull requests' jobs (loa-edge-services' daemon tests on hyperv-i9-2,
  arbor's build, web, client and sdk on i9-2 to i9-4, light jobs on i9-5). So the loss needs less load than a stress
  leg. edge reran the job for main's green, not as proof.

## 2026-11-29 loaapp/circles, workers/circles/test/mcp.test.ts: "mail" tests time out at 15 s because the pool's `SELF.fetch` slows with every call in a run; not the runner; the tests, fixed

- **Seen** (reported by `circles-backend`): locally on the laptop, 2026-11-29 about 01:15 to 01:35Z, three full
  suites in a row each failed one test at the 15 s timeout: twice "mail > is the same four things through the API,
  and the home page carries it" (their branch), once "mail > is listed from every circle in one call, or from the
  circles named" (main's code); 557 to 562 other tests passed; either test alone takes about 4 s. Then on CI (read
  by devops): run 46216581341, main at ff7b104, job "Typecheck, tests, dry-run build" 141201973586 on hyperv-i9-3,
  02:39Z, the first of those two at 15000 ms; 1 test file failed, 13 passed. Not rerun.
- **Read** (circles-backend's, measured): `SELF.fetch` in `@cloudflare/vitest-pool-workers` gets slower with each
  call in a run. 600 calls to a 404 path average 31 ms, the later ones 92 ms, where the Worker's `fetch` called
  directly stays under 1 ms. A test late in a long file pays for every call before it. Not sockets: TIME_WAIT peaked
  at 840 early in the file, while calls were fast, and was 6 to 10 through the slow part. Not load: it failed at a
  load average of 2. So not the runner, and no runner change. Versions: @cloudflare/vitest-pool-workers 0.8.71,
  vitest 2.1.9, workerd 1.20250906.0.
- **Fix**: Circles pull request 129, merged; main green and deployed at c791b63. The tests call the Worker's
  exported `fetch` through one helper; six calls stay on `SELF.fetch` on purpose, and a guard test fails any file
  that makes more. The job went from 3 min 38 s (run 46216581341, failing) to 2 min 2 s (run 46217395237, green);
  circles-backend reads the suite itself at 196 s to 42 s on the runner, and 200 to 234 s to 32 s on the laptop.
- **Same cause, likely**: loa-edge-services' Identity entry of 2026-11-27 below (a test's time grew with its place
  in a file; split into files), on the same pool version. Identity has 27 test files calling `SELF.fetch`, and
  five other Workers there use it too. Told to `edge`.
- **Upstream**: worth a report to `@cloudflare/vitest-pool-workers`, with a small repro and nothing of ours in it.
  First check whether a current version still does it, since 0.8.71 is several versions behind. A public issue
  is a post under the owner's name, so filing it is his call; `circles-backend` writes the repro for him.

## 2026-11-29 loa-web e2e, pull request 159: a second spot instance taken back mid-step, "lost communication"; not a test

- **Seen** (reported by `orbit`, read by devops): run 46222669021, attempt 1, job `e2e` 141220915026 on
  loa-ci-i-04d6aa4409848ce21, 04:00:05Z to 04:14:06Z: "Browser checks" started at 04:01:05Z and never ended; the
  perf step and the uploads never ran; no log kept; annotation "The self-hosted runner lost communication with the
  server." orbit reran the job.
- **Read**: the instance (c8gd.2xlarge, spot, launched 03:59:32Z) is `terminated`,
  `Server.SpotInstanceTermination`, "Service initiated (2026-11-29 04:04:16 GMT)": three minutes into the tests.
  The same as pull request 149's below. CloudTrail shows four `BidEvictedEvent`s on the pool since 02:00Z (02:04:56
  twice, 02:15:11, 04:04:16), against two in the two days before; both reported ones were c8gd.2xlarge. A rerun is
  right. devops watches the count; if evictions keep that rate, the pool's instance types are devops's to look at.

## 2026-11-29 loa-web e2e, pull request 149: "Browser checks" never ended and left no log; the spot instance was taken back under it; not a test

- **Seen** (reported by `orbit`, read by devops): run 46214280745, job `e2e` 141194969601, head 5043667 (one
  constant: the Orbit's pixel-ratio cap, 2.5 to 2), on loa-ci-i-0111017e0766de406. Every step up to Chromium
  passed by 02:10:07Z; "Browser checks" started then and never ended; the job was cancelled at 02:29:18Z, "The job
  has exceeded the maximum execution time of 15m0s"; the upload never ran, and the job's log answers BlobNotFound.
  The next run on the same change, 46216187096, passed in normal time.
- **Read**: the instance (c8gd.2xlarge, spot, launched 02:08:48Z by loa-ci-scale-up) is `terminated`, state reason
  `Server.SpotInstanceTermination`, "Service initiated (2026-11-29 02:15:11 GMT)": AWS took it back five minutes
  into the tests. With the runner gone, nothing sent the step's log or its end, and GitHub closed the job only at
  its time limit. The pattern at the top of this file: a job with no log and a lost runner is not a test.
- **Fix**: none in loa-web; a per-test timeout or a flushed reporter would not have helped, since the machine
  itself was gone (the config already has a 30 s test timeout and the `list` reporter). A rerun is right for this one,
  and it was already made by the next push.

## 2026-11-29 loa-web e2e (local): all 866 tests finished, then Playwright, wrangler and workerd sat idle and never exited; the installed Chrome is newer than Playwright's, run on the bundled Chromium

- **Seen** (reported by `circles-web`; local, in a scratch copy, no log read by devops): 2026-11-29 about 01:39Z,
  Playwright with `--workers=2` and its webServer `wrangler dev --local`. Every test finished; then the playwright,
  wrangler and workerd processes sat at 0% CPU for over 5 minutes, until circles-web killed them by PID.
- **Read**: e2e/playwright.config.ts starts the server as `pnpm exec wrangler dev --local …` and sets no
  `gracefulShutdown`, so Playwright should kill the process it started at the end. Whether it did, and which of
  pnpm, wrangler and workerd kept Playwright waiting, is not read. The next sighting should run with
  `DEBUG=pw:webserver` and list the processes' parents (`ps -o pid,ppid,command -p <pids>`) before any kill.
- **Guard**: circles-web's runs carry `--global-timeout`. Owner: `loa-web`.
- **Cause** (found by `orbit` and `loa-web`, 2026-11-29; local only): `E2E_CHANNEL=chrome` runs the installed
  Google Chrome, 158.0.8127.89, while Playwright 1.56.1 is built for Chromium 141.0.7390.37; a worker cannot close
  the newer browser, so the suite never ends, and "Timed out waiting Ns for the test suite to run" is exactly that.
  The "teardown for plugin begin" line after it comes only because the deadline had passed, so wrangler and the
  webServer are not at fault, and the `gracefulShutdown` reading above was beside the point. loa-web confirmed it:
  the same tests on the bundled Chromium ended by themselves (30 tests in 25.1 s on two workers). CI uses only the
  bundled Chromium. **Fix**: run local e2e without `E2E_CHANNEL` (loa-web pull request 179, the README). An installed
  Chrome keeps updating ahead of Playwright; moving Playwright is the other lever. The lid-close hang below is a
  different one.
- **Seen again, a different hang** (reported by `circles-web`, 2026-11-29, with `DEBUG=pw:webserver` and the `ps`
  taken before the kill): the run stopped mid-way while the laptop's lid was closed, the last line a wrangler GET
  of a font about 05:19Z, no test result after it. Eight processes (playwright's node, wrangler, workerd, esbuild),
  1 h 47 min old, all at 0% CPU. `--global-timeout=1500000` never fired: Node's timers run on the monotonic clock,
  which macOS stops while the machine sleeps, so a sleep is time no timeout counts. A local suite run across a lid
  close can hang past any timeout of its own; don't start one when the lid may close, or watch it by the wall
  clock. Not seen in CI, where runners don't sleep.

## 2026-11-28 loa-ui (local), `pnpm test`: two DOM tests failed under load, by wall time or a single frame; names not kept; fix in review

- **Seen** (reported by `sites` at conductor's request; a local run, no log kept, so devops read nothing): main at
  21961e9 (0.15.7), right after its merge, with the kit playground (vite) and a headless browser running. 2 failed,
  91 passed; 12 reruns straight after and 30 more under load were clean.
- **Read** (sites's): which two is not known. A mutant that delays every timer and frame by 1.5 s
  (`pnpm test:mutant`, `KIT_SLOW_MS=1500`) fails four of main's tests, the likely set:
  shell.dom.test.tsx "opens on Enter, walks the arc…" (waits one animation frame);
  api-reference.dom.test.tsx "adds no second main landmark…" (waits one `setTimeout(0)`); and data.dom.test.tsx's
  EditSheet "stays open with no message above the actions when the save returns false" and "stays open and says
  why when the save fails" (`findBy`/`waitFor` on their 1 s wall-clock default; the likeliest pair). The same
  family as loa-web's `findBy`/`waitFor` entry below: tests that wait on time, not on the work.
- **Fix**: loa-ui pull request 73 (branch tests-off-the-clock, waiting for conductor's merge word): fake timers for
  every DOM test and a `settle()` that runs what is scheduled until the page is still. Under the mutant, main fails
  4 and 73 passes 93. Owner: `sites`.

## 2026-11-28 loa-web e2e, `e2e/orbit-perf.spec.ts`: the frame gate timed each rAF callback end to end, so it measured a shared runner's wall time; fix in review

- **Seen** (reported by `orbit` at tsar's request, read by devops): two runs on AWS runners, each
  "a frame's own work, p95" at line 55 against `< 12`:
  - run 46196084698, job `e2e` 141137614060 on loa-ci-i-04fd3f0a922bf4590, 22:26Z, pull request 135 (branch
    orbit-perf-gate): "Watch, at rest, 4x slower CPU", received 12.3;
  - run 46192955307, job `e2e` 141127969760 on loa-ci-i-04ab37c7470abbcbc, 21:49Z, branch circles/task-pages:
    "Decide, at rest, 4x slower CPU", received 12.1.
  On a laptop the same cases sit at 2 to 5 ms.
- **Read**: the gate timed every requestAnimationFrame callback from its start to its end, so a frame's cost
  included whatever else the runner's CPU was doing; under 4x throttling a busy neighbour is enough to pass 12 ms.
  Same family: pull request 119's phone case failed four times in four on main-thread long tasks of 50 to 64 ms,
  and main's own code showed a 50 ms task on the runner (draft 129). Not the change under test.
- **Fix**: loa-web pull request 135 (in review): every perf case gates on the Orbit's own User Timing measure,
  `orbit:paint`; long tasks are logged, not gated. If `orbit:paint` itself flakes on CI, tsar takes a dedicated
  perf runner to the owner with devops's price. Owner: `loa-web` with `orbit`.

## 2026-11-28 loa-web, `src/shell/auth/auth.test.ts`: a regex over the stored sign-in state matches random base64url text by chance; open

- **Seen** (reported by `orbit`, read by devops): run 46191330677, attempt 1, job `check` 141122538982 on
  hyperv-i9-5, 21:24Z, for draft pull request 132, which touches nothing of sign-in. "sign-in › asks for Circles as
  the resource, with an S256 challenge, and remembers the full URL", line 37, `expect(JSON.stringify(pending))
  .not.toMatch(/at-|rt-/)`: `expected '{"state":"nijuB515mYmWjvHxCue8xA","ve…' not to match /at-|rt-/`. 700 other
  tests passed.
- **Read**: the test means "no access or refresh token was stored", but it runs a regex over the JSON of the
  pending sign-in, which holds a random state and a PKCE verifier in base64url, whose alphabet has `-`. Any three
  random characters are `at-` or `rt-` with chance 2 in 64^3, so over the state's and the verifier's 60 or so
  places it fails about once in 2,000 runs, more if other random fields are stored. Not load, not the runner.
- **Fix**: loa-web's test: compare the stored values with the stub's token values (equal, or starting with them),
  or check the keys, not a regex over the whole document. Owner: `loa-web`.

## 2026-11-28 loa-web (local), `vitest run`: tests that wait on a stubbed fetch at `findBy`/`waitFor`'s 1 s default fail under load; open

- **Seen** (reported by `loa-web`): local gate runs in its scratch copy about 12:10 to 12:16 local time, load average
  34 to 38, on `main` at 26b7b2b and on its branch. Three full parallel runs each failed 1 to 4 tests; each passes
  alone. Not new, no CI run.
  - `src/shell/routes.test.tsx`, "the route table": "circles.mail opens at /circles/mail", "circles.api opens at
    /circles/api" (which routes fail varies), "keeps the query a view owns, so a refresh restores it" (`Unable to
    find heading "Search"`);
  - `src/operator/tenant.test.tsx`, "shows what the tenant is and what it spent";
  - `src/operator/writes.test.tsx`, "with a read-only token, sends nothing…";
  - `src/operator/operators.test.tsx`, "shows an operator's id as an id until their name arrives, then the name".
- **Read**: each races the wall clock: a stubbed fetch resolves on its own time and the assertion waits at most 1 s.
  A loaded machine loses the race; the test's fault, not the machine's.
- **Fix** (tsar's ruling): the stubbed fetch resolves under the test's control, so nothing waits on the clock.
  Owner: `loa-web`, after its key-page pull request.
- **The load then** (devops, 12:18 local): load average 42. Beside one loa-web e2e run (`--workers=4`, from
  `loa-web/.claude/worktrees/edge-pages`, six minutes old, not a loop) and Chrome, ten orphaned `yes > /dev/null`
  processes had run for about 16 hours, their working directory `circles/workers/circles` and their parent
  launchd: a load generator left behind. Put to `mail` and tsar to clear by PID. No CI runner works on the laptop.
- **Cleared** (`circles-backend`, its own): started at 04:17:02Z on 11-28 as load for a Circles fixtures check,
  ten `yes > /dev/null &` in a zsh subshell ended by `kill $(jobs -p)`, which killed nothing and hid it. Killed by
  PID about 20:20Z; none is left. So the laptop carried about ten busy processes from 04:17Z to 20:20Z on 11-28:
  local timeouts reported in that span (this entry, the Playwright load note above) had that load under them.
  They opened no sockets, so they did not cause the TIME_WAIT port exhaustion. Its rule now: load it starts has
  its own timeout and is killed by recorded PID, then confirmed.
- **Seen again** (reported by `edge`, loa-web's `edge-pages` worktree, 11-28, load average 21 to 41 with another
  session's e2e running): the same three `routes.test.tsx` tests ("circles.mail opens at /circles/mail" twice,
  `expected null not to be null`) and `writes.test.tsx`'s read-only token test, plus one more of the same kind:
  `src/circles/circles.test.tsx` › "circles.memories and circles.memory" › "changing a memory on its page writes a
  new one in its place and opens it; the old one says what replaced it". Each passed in a later run, which proves
  nothing about them; the fix above covers them.

## 2026-11-28 the owner's laptop: `playwright install chromium-headless-shell` downloads, then hangs unpacking; a fix by hand

- **Seen** (reported by `edge`; other sessions have downloaded it again since 11-27): the download reaches 100%, then
  `~/Library/Caches/ms-playwright/chromium_headless_shell-1194/chrome-mac` stops at four files
  (`headless_command_resources.pak`, `icudtl.dat`, `libEGL.dylib`, `vk_swiftshader_icd.json`), `__dirlock` stays,
  and `oopDownloadBrowserMain.js` hangs for over an hour. The zip is whole (`unzip -t` passes); copies are left at
  `$TMPDIR/playwright-download-*/playwright-download-chromium-headless-shell-mac15-arm64-1194.zip`. Why Playwright's
  own unpacking stalls is not found.
- **Fix by hand**: stop the hung install by the PID you started (never `pkill`); `rm -rf
  ~/Library/Caches/ms-playwright/chromium_headless_shell-1194 ~/Library/Caches/ms-playwright/__dirlock`; make that
  directory again, and in it `/usr/bin/unzip -q <the zip>` and `touch INSTALLATION_COMPLETE`. Then
  `chrome-mac/headless_shell --version` says Chromium 141.0.7390.37, and loa-web's full e2e passed, 737 of 737.
- **Under load** (`edge`): at a load average about 30, loa-web's e2e at the default worker count had 14 timeouts;
  `--workers=4`, as CI runs it, was clean. macOS has no `timeout`; `perl -e 'alarm N; exec @ARGV' <command>` bounds
  a run. Owner: `edge`, for the note; no CI run is affected.

## 2026-11-28 hyperv-i9-5, the host's one light runner: a light job waited 25 minutes for it (13:53Z to 14:18Z), every repository's light jobs behind it; back by itself or the owner, cause not read

- **Seen** (devops, the CI watch's queued line): arbor's job 140999990642 ("Stress, the store branch", its
  `dispatch` job, labels `[self-hosted, linux, x64, hyperv-light]`) queued at 13:53:27Z with no runner, still
  queued at 14:17Z. hyperv-i9-5's last finished job in any loaapp repository was loa-edge-services' "Live smoke
  (post-deploy)", done at 11:44:39Z; it has taken nothing since. The heavy runners went on working (hyperv-i9-1
  finished a job at 13:53:19Z).
- **Read**: the runner is offline, or online and not taking work; which, devops cannot read (the runner list
  needs admin:org). It is the fourth kind of fault from that VM in a day, after the calls out that never answered
  (the artifact service, npm, Cloudflare's API, circles.loa.run; the entries above), and the first that took it
  out of service. Every repository's light jobs wait on it: loa-web's check and deploy, Circles' deploy and smoke,
  loa-edge-services' deploy legs, arbor's light jobs.
- **Next**: the owner restarts actions-runner-5 if he can reach the VM, else at his look on Sunday (loa-docs
  issue 5). Light jobs are not moved to the heavy runners' labels without tsar's word. devops tells tsar when
  hyperv-i9-5 takes a job again. Owner: the owner, for the host.
- **Back** at 14:18:28Z: the queued job started on hyperv-i9-5 and finished. So the runner was out for at least
  the 25 minutes that job waited; whether it was out from 11:44Z is not known, since no light job asked for it
  between then and 13:53Z. Whether it came back by itself or by the owner's restart, and why it went, are for the
  owner's look at the VM.

## 2026-11-28 loaapp/circles (local), workers/circles: "is not yet in the mailbox for a moment after it is sent" races the outbox's real one-second delay; open

- **Seen** (reported by `mail`): `test/mcp.test.ts`, "mail > is not yet in the mailbox for a moment after it is
  sent, and the refusal says to look again", in a full `pnpm test` on the owner's laptop about 04:10Z, branch
  `preference-replace`, which touches neither mail, the outbox nor the test. No CI run. The rerun passed, 547 of
  547.
- **Read**: the test sends a message, then expects `read_message` to be refused because the mailbox has not been
  told yet, which holds only while the circle's outbox delay (`OUTBOX_DELAY_MS`, 1,000 ms) has not run out. The
  read came more than a second after the send and got the message. A test that races a real timer, so a loaded
  machine, CI's included, loses it: the test's fault, not the runner's.
- **Fix** (offered to tsar by `mail`, not yet made): hold the circle's alarm off for that test, so the delay
  cannot run out before the read. Owner: `mail`.

## 2026-11-29 the hyperv VM, 11:51 to 12:25Z: two heavy arbor stress legs at once starved every runner on it, the light one too; three repositories' checks failed; the legs moved out of the day

- **Seen** (devops, from the reports of `edge`, `circles-backend`, `orbit` and `loa-web`): hyperv-i9-1 to i9-5 are
  one VM. Arbor's store-fixes nightly (run 46250932104, dispatched 10:09Z) ran its "plan survey" (up to 170 min,
  embedded Postgres) on hyperv-i9-1 from 11:51Z; at 12:03:13Z main's Stress run 46260241110 (its 03:17Z cron,
  started by GitHub nearly nine hours late; a Sunday, so the weekly legs) began `shuffled (integration)` on
  hyperv-i9-2. In that window:
  - loa-edge-services, Identity's suite: run 46260265945 job 141338083526 on hyperv-i9-3, 12:03 to 12:05Z, 13 tests
    in 7 files, 8 with workerd's "Network connection lost", the rest counts a few short (edge's figures; the first
    attempt's log was gone after the rerun); then run 46261237921 on hyperv-i9-2, 12:18 to 12:20Z, 7 of 508, 6 in
    authorize-connections, "Network connection lost" (edge kept that log).
  - loaapp/circles, pull request 148 (head 308f405), run 46260882046: on hyperv-i9-4 at 12:10Z vitest's pool lost its
    socket to workerd before any test ("socket hang up … ECONNRESET"); its rerun on hyperv-i9-3 at 12:12 to 12:15Z ran
    every file about a hundred times slower (ranked.test.ts 8.6 s for 6 tests, under 0.2 s on the laptop), five tests
    past the 15 s timeout and `[vitest-worker]: Timeout calling "resolveId"`.
  - loa-web `main` on hyperv-i9-5, the light runner: `check` failed at dab42cd (run 46260581360, attempts 1 and 2)
    and e1e983e (46260832611), 2 to 3 different tests each time; every check on that runner passed until 11:57Z.
- **Read**: the VM, starved by the two heavy legs, not the tests or the runners' state. Proof: with the stress run
  cancelled (12:14Z), loa-web's main passed on hyperv-i9-5 with the same pnpm store (46260832611 attempt 3, 12:17Z).
  The "A React Element from an older version of React was rendered" line in loa-web's logs is noise: Swagger UI's
  own pre-bundled React in routes.test, six times in the green run 46254748281 too. What the load brought out in
  loa-web is its own: tests waiting on `findBy`/`waitFor`'s 1 s and a typed 17-key input past vitest's 5 s, fixed on
  loa-web's branch tests-off-the-clock-2 (`ready()`, a paste, the API reference mocked; with fetches held 2 s its
  files pass 114 of 114, main's fail 16).
- **Done** (conductor's rulings): both stress runs cancelled; loa-web pull request 186 checks the runner's pnpm store
  (`pnpm store status`, a changed store moved aside and installed again) and fails naming a second react or
  react-dom at the install; arbor pull request 765: a scheduled Stress run that GitHub starts at 06:00 UTC or later
  stops at its plan, the night's run is a 03:17 dispatch (`nightly=true`, from loa-backup-trigger once its token
  reaches arbor, the owner's step; by hand until then), and stress-branch.yml dispatches nothing 06:00 to 18:00 UTC
  but by hand. If heavy and light still meet outside those hours, the stress legs on the AWS pool (about $15 a month)
  is the owner's yes.
- Owner: devops for the lanes; each repository for what the load brought out in its tests.

## 2026-11-29 loa-edge-services, blobs and meter: two test files' setups raced to apply the same migrations on shared storage, "table blobs already exists"; the tests, fixed

- **Seen** (reported by `edge`, its log kept): run 46260265945 attempt 2, job 141339770006 on hyperv-i9-3, 12:09:33 to
  12:10:41Z: `D1_ERROR: table blobs already exists` in blobs' harness.test.ts.
- **Read** (edge's): loa-edge-services pull request 160 gave blobs and meter a second test file; their storage is
  shared (`isolatedStorage: false`), so the two files' setups can apply the migrations at once. The tests', not the
  runner's.
- **Fix**: loa-edge-services pull request 171, `singleWorker` for those two suites. Owner: `edge`.

## 2026-11-29 loaapp/circles: a vitest `provide` value well past 100 KB makes vitest-pool-workers fail before any test runs; not a flake, by size; worked round

- **Seen** (reported by `circles-backend`, read by devops): run 46245807412, "Restore a circle from its copy", a
  dispatch from `main` at 9949e1c, 09:07Z, job 141292572296 on a GitHub-hosted runner. The pieces of 23,575, 68,594
  and 17,327 bytes replayed; the one of 172,447 bytes ended "FAILED: the replay did not finish (exit 1)". In
  circles-backend's runs the log shows `Error: read ECONNRESET … Emitted 'error' event on WebSocket instance` (ws),
  and no test is reported, since none started.
- **Read** (circles-backend's, measured; pool 0.8.71, vitest 2.1.9, macOS and Linux alike): a provided JSON value
  of 58 KB passes, 136 KB and 274 KB fail, every time; on the runner a real 69 KB passed and 172 KB failed.
  Provided values go to the Worker's runtime in one message with the config. The exact limit (between 58 and
  136 KB) and whose it is, the pool's or workerd's, are not measured. Not a flake: it repeats by size alone.
- **Way round**: Circles pull request 142: write the data to a file, point a `resolve.alias` at it in the vitest
  config, and `import` it in the test; modules travel another way, and a 2 MB JSON loads. Other repos: devops's
  search of loaapp finds no other `provide` in a vitest config (llm-gateway's match is a comment). Owner:
  `circles-backend`.

## 2026-11-29 arbor `main`, the scheduled full run: two AWS jobs queued 43 minutes with no runner; the instances launched for them went to other jobs

- **Seen** (devops's CI watch, 07:06Z): run 46233291834 (the 06:23 full run), `go (root-2)` 141253843258 and
  `go (sqlite-2)` 141253843429, `[self-hosted, linux, arm64, loa-ci]`, queued from 06:24:36Z; the other 13 jobs
  passed. No AWS instance was running at 07:06Z.
- **Read**: the pool's scale-up launched one ephemeral instance per queued event at 06:25 and 06:26 (6 of 40
  runners in use, no errors); an ephemeral org runner takes whichever job with its labels comes first, so jobs
  queued at the same moment (loa-web's, loa-edge-services') can take the instances meant for these two. The
  job-retry Lambda rechecked one job at 06:27:52Z and neither of these two again. The pool's, not a test's.
- **Done**: the run cancelled and its two jobs rerun (attempt 2, 07:09Z); both passed on new instances
  (loa-ci-i-0b8afcec49f2391de, loa-ci-i-092493b491b167bba). The CI watch's 22-minute "queued with no runner" alarm
  is what caught it. If it recurs, the job-retry settings in loaapp/loa-ci are devops's to look at.
- **Again, 2026-11-30** (devops's CI watch, 18:46Z): run 46483825292 (the 18:23 full run), `go (walks)` queued from
  18:24:03Z with no runner while its 14 sibling jobs got instances and passed. It was cancelled, and the job
  rerun at 18:47Z took loa-ci-i-0e18e828065d9a10c within a minute. The pool's logs were not read: the AWS sign-in
  had expired. That's twice in two days on the scheduled full run, so it recurs. The job-retry settings in
  loaapp/loa-ci are to be looked at after the 12-03 usage reset (devops; task tsk_s43btrv5t7w1dm3s
  in the CI project).

## 2026-11-29 loa-web `main`, deploy on hyperv-i9-5: wrangler's "A fetch request failed, likely due to a connectivity issue"; that runner's eleventh and twelfth lost calls

- **Seen** (reported by conductor, read by devops): run 46229210307 at 46166b6, job `deploy` 141245620212 on
  hyperv-i9-5, 05:48:14Z to 05:48:39Z, with check and e2e green: npm's fetches passed at 05:48:21Z, then at
  05:48:37Z wrangler warned "A fetch request failed, likely due to a connectivity issue" and the deploy failed.
- **Read**: the same as the ten faults counted in the entry below and its neighbours, the VM's path out, now
  eleven since 2026-11-27 on hyperv-i9-5 alone. Counted toward the owner's look at that VM's network (Sunday).
  The next main run's deploy, run 46236394243 at fc5197f, passed on the same runner (job 141266143565, 07:18:04Z).
- **Twelfth** (reported by conductor, read by devops): run 46262485278 at ae40aa1 (pull request 186's merge), job
  `deploy` 141349006664 on hyperv-i9-5, 12:45:04 to 12:45:42Z, after check and e2e passed: at 12:45:39Z wrangler
  "A fetch request failed, likely due to a connectivity issue", then "fetch failed". Nothing heavy was on the VM then
  (the stress legs had been cancelled at 12:14 and 12:25Z).
- **The count for the owner's look** (hyperv-i9-5, calls out that failed or never answered; runs in the entries named):
  1. 11-27 20:50Z, loa-edge-services "Deploy identity", wrangler's fetch (46065025526);
  2. 11-27 20:57 to 21:06Z, loa-web `check`, GitHub's artifact service six minutes, then a hang (46066952188);
  3 to 6. 11-27 21:20Z, 22:02Z, 11-28 01:01Z and 01:27Z, loa-web's preview deploy, npm's registry not answering
     (46068749395, 46073639262, 46090936259, 46092671904);
  7. 11-28 02:18:52Z, Circles' live smoke, a curl to circles.loa.run (46096557842);
  8. 11-28 02:28 to 02:37Z, loa-web's lockfile upload to GitHub's artifact service (46097963000);
  9. 11-28 08:42 to 08:45Z, loa-web's `check` upload, the same (46127006235);
  10. (counted on 11-28 in the entry of the third upload, with the above);
  then the runner offline 11-28 13:53 to 14:18Z (its own entry);
  11. 11-29 05:48:37Z, loa-web's deploy, wrangler's fetch (46229210307);
  12. 11-29 12:45:39Z, loa-web's deploy, wrangler's fetch (46262485278);
  13. 11-29 16:06:21Z, loa-edge-services' live smoke, a fetch to the gateway (46281004227; below);
  14. 11-29 16:53:21Z, loa-web's deploy, GitHub's artifact service on download (46285255799; below);
  15. 11-29 19:43:23Z, loa-web's `lock`, actions/checkout's git fetch from GitHub (46302467428; below);
  16. 11-30 about 20:00Z, loa-edge-services' live smoke, a chat completion through the gateway (46499329210; below).
  Each time the same calls passed from the laptop and on the runner's next run.
- **Thirteenth, and not on hyperv-i9-5** (reported by `edge`, read by devops): loa-edge-services run 46269975892 (pull
  request 174), job "Typecheck + dry-run deploy" 141368470923 on hyperv-i9-3, a heavy runner of the same VM. Tests
  passed 13:55:26 to 13:56:43Z; "Dry-run deploy all workers" then printed nothing from 13:56:43Z until edge cancelled
  the run after 14:07Z, with the VM otherwise quiet (at 14:07Z the only job on it). `wrangler deploy --dry-run`
  bundles locally, but may send its metrics, check npm for a newer wrangler, and reach Cloudflare's API with the
  step's token; none had a bound, and the log shows none of them, so which call hung is not known. If it was one of
  those, the fault is the VM's path out, not one runner's: for the owner's look. Bounded since loa-edge-services pull
  request 175 (77dc408): the job 30 minutes, the tests 15, the dry run 5 with `WRANGLER_SEND_METRICS=false`. Owner: devops for the runner.
- **Fourteenth** (reported by `edge`, read by devops): loa-edge-services run 46281004227 on `main` at c17c966 (pull
  request 178, help text only), job "Live smoke (post-deploy)" on hyperv-i9-5, 16:05:42 to 16:06:35Z. Every check
  before it passed against the same deployed gateway (multi-modal, tools, reasoning, Workers AI streaming); then
  "markup math: user_cost ≈ internal_cost × 1.25" got `fetch failed` after about ten seconds with no answer
  (16:06:21 to 16:06:31Z). A call out that never answered, not a wrong price: the thirteenth on hyperv-i9-5, the
  fourteenth on the VM. edge reran the job for main's green, which shows nothing either way. Bounded since
  loa-edge-services pull request 179 (15181dd): every smoke fetch goes through one wrapper, 30 s a call, and a
  failure says `<method> <url>: <why> (<cause>)` with undici's cause code (ECONNRESET, UND_ERR_CONNECT_TIMEOUT, …),
  so the next lost call names where it went and how it failed. Its first smoke (main run 46282769543) passed all 16
  checks, the slowest about 7 s.
- **Fifteenth** (reported by `loa-web`, read by devops): loa-web run 46285255799 on `main` at 26151d9 (pull request
  194's merge), job `deploy` 141420205050 on hyperv-i9-5. `actions/download-artifact@v4` for `dist` (2.0 MB) was
  redirected to its blob URL at 16:53:21Z, then nothing came until the step's 3-minute bound ended it at 16:56:20Z.
  check (same runner) and e2e (AWS) passed; the next two main runs deployed green (46285506513 at f1c335f,
  46288819989 at 01ef375). The artifact service again, after the uploads of 11-27 and 11-28: the fourteenth on
  hyperv-i9-5, the fifteenth on the VM.
- **Sixteenth** (reported by `loa-web`, read by devops): loa-web run 46302467428 (pull request 200), job `lock`
  141470251996 on hyperv-i9-5. `actions/checkout@v4`'s fetch of `origin +b8d399b` started at 19:43:23Z and timed
  out after 2 minutes, at 19:45:23Z. A git fetch from GitHub this time, the fifteenth on hyperv-i9-5 and the
  sixteenth on the VM. loa-web reran the failed job.
- **Seventeenth, probably** (reported by `edge`, read by devops): loa-edge-services run 46499329210 on `main` at
  81fc2a6 (pull request 208's merge), attempt 2, "Live smoke (post-deploy)" on hyperv-i9-5 from 20:00:17Z, step
  `pnpm smoke:llm-gateway`: "POST https://inference.loa.run/v1/chat/completions: no answer in 30 s" (the bound
  from loa-edge-services pull request 179). The gateway's GET /health and POST /v1/echo-tid passed in the same
  step, and inference's /health answered in 0.14 s just after. Attempt 3 passed on hyperv-i9-3, the chat
  completion included. "Probably" because a chat completion also waits on the model, so a slow model answer looks
  the same. No undici cause was printed, so the request was sent and nothing came back within 30 s. The sixteenth
  on hyperv-i9-5.
- **The same run's attempt 1** (reported by `edge`): "Deploy sandboxes" on GitHub's `ubuntu-latest` failed in
  `wrangler deploy`: "A request to the Cloudflare API (/accounts/***/containers/me) failed", during the container
  deploy. A rerun of the failed jobs deployed it. This was Cloudflare's containers API seen from GitHub's runner, not
  the hyperv VM, so it isn't counted above. Both reruns are recorded here, as two reruns to green aren't a record on
  their own. Owner: `edge` for the smoke and the deploy, devops for the runner.

## 2026-11-28 loaapp/circles `main`, "Live smoke (post-deploy)" on hyperv-i9-5: a curl to circles.loa.run timed out one second after the same host answered; one of that runner's network faults

- **Seen** (reported by `mail`, read by devops): run 46096557842 at 9f9ca1d, attempt 1, job 140831565356 on
  hyperv-i9-5. Step "An MCP client is told where to sign in", 02:18:52Z to 02:19:02Z: `curl -fsS --max-time 10
  https://circles.loa.run/.well-known/oauth-protected-resource` said `curl: (28) Connection timed out after 10003
  milliseconds`. The step before it, a curl of `/health` on the same host, passed at 02:18:51Z; the Deploy job
  before it, on the same runner, passed. From the laptop minutes later every endpoint answered in under 0.4 s. The
  smoke job's one rerun passed.
- **Read**: a connection from this runner that never opened, like the npm, wrangler and artifact-service calls in
  the loa-web and edge entries below and above: six faults on hyperv-i9-5 in about six hours, across Cloudflare,
  npm and GitHub, with the same calls passing from the laptop and on the next run. It is that VM's path out, the
  owner's to look at (Sunday). Moving light jobs to the heavy runners needs a runner label (admin:org, which devops
  lacks) or pausing the runner on the host (the owner's word), so neither was done.
- **The wait**: run 46097819624 (9853a73)'s Deploy job queued at 02:26:40Z and started on hyperv-i9-5 at 02:40:49Z.
  The host's one light runner was held from 02:27:55Z to 02:37:58Z by loa-web's hung lockfile upload (the
  artifact entry below), now bounded at 3 minutes.
- Owner: devops for the runner, `mail` for the smoke.

## 2026-11-28 loa-web e2e (local), branch sidebar-room: an operator page's three-hop stubbed sign-in outran the 5 s locator wait under load; open

- **Seen** (reported by `loa-web`, recorded at tsar's ask): a local Playwright run on the owner's laptop about
  02:00Z, branch `sidebar-room` (pull request 86). No CI run. `e2e/routes.spec.ts:61`, "390px ›
  /edge/operator/accounts/<id> has no sideways scroll": `main[data-route-id]` did not appear within 5 s. The page
  was still in the stubbed sign-in's hops (`/auth/callback` with `code=stub-code`, then `code=stub-code-admin`),
  the silent hops for the circles, me and admin tokens not yet done.
- **Read**: load. A second full e2e suite was running on the same machine at the time, on another port. Routes,
  operator and sidebar rerun alone: 342 passed. The operator pages' three hops against a 5 s locator wait are
  the narrow part.
- **If it shows up in CI**: the fix is loa-web's (a longer wait for the operator pages' first paint, or fewer
  hops), not the runner's. Owner: the `loa-web` session.
- **Wider** (reported by `circles-web`): `routes.spec` and `a11y.spec` both, on Edge's operator and tenant pages
  (`/edge/operator/*`, `/edge/tenants/*`), `expect(locator).toBeVisible() failed` at about 6 s, in local full runs
  while other sessions' suites shared the laptop; reruns pass (12 of 12, 11 of 11). Seen twice by `loa-web`, on
  `/edge/operator/accounts` and `/clients`. Still none in CI. Fix under way by `loa-web` with `orbit`: a longer
  first-paint wait for the operator routes.
- **Seen again** (reported by `edge`, `edge-pages` worktree, 11-28, load average 21 to 41): at `--workers=4`,
  `a11y.spec` › "axe, dark" › `/edge/operator/clients/<client>` and `/edge/operator/resources`, and `operator.spec`
  › "an operator" › "sees the operator page, read with the operator token", each timing out at 5 s on
  `main[data-route-id]` after the stub's sign-in hops; earlier, at the default worker count, 14 `a11y` cases
  (Circles and operator pages), all waiting on `main[data-route-id]` after `/auth/callback`. The same narrow part;
  the orphaned load above was under these too.
- **Seen on a Circles page, after the operator wait was lengthened** (reported by `circles-web`, 2026-11-29; local,
  `--workers=2`, branch circles/downgrade-final-focus at 0b041c7, kit 0.16.0, circles-api 0.22.0): `a11y.spec.ts:15`
  › "axe, light" › `/circles/c/<circle>/memories?state=due`, in `open()` (stub.ts:502), `main[data-route-id]` not
  visible within the 5 s non-operator first-paint wait, "element(s) not found". 931 of 932 passed; the same URL
  passed in dark, in routes (light and dark) and at 390px in that run; the a11y memories cases alone,
  `--repeat-each=3`, 84 of 84. So the narrow part is not only the operator pages' hops: any page's first paint can
  pass 5 s on a loaded laptop. Still none in CI. Owner: `loa-web` with `orbit`.
- **The memories case closed, not the page's** (reported by `circles-web`, 2026-11-29, on conductor's word): the
  navigation itself failed with `net::ERR_INCOMPLETE_CHUNKED_ENCODING`. Local workerd cut the HTML document short
  under load, so the app never booted and there was no first paint to wait for. Never seen in CI (none in the last
  15 failed runs); 84 of 84 alone. circles-web has proposed to `loa-web` that `open()` name a cut-off document in
  its error. The operator pages' first-paint wait above stays open.

## 2026-11-28 loaapp/circles, pull request 110 on hyperv-i9-3: vitest started but never ran a test file, every worker timing out on "resolveId"; open

- **Seen** (reported by `mail`, read by devops): run 46090878477 at 2c5425c, attempt 1, job 140811231103
  "Typecheck, tests, dry-run build" on hyperv-i9-3. Its tests step ran 01:00:43Z to 01:10:56Z and was killed by
  its 10-minute limit. Vitest started; no test file ran; from 01:02:09Z the log is 200 lines of
  `[vitest-worker]: Timeout calling "resolveId"` for `workers/circles/src/index.ts` until the limit. No `Can't
  assign requested address` line, so not the port exhaustion above. Attempt 2 of the same commit passed, its tests
  step 2 min 11 s.
- **Read**: not found. `mail` ran Circles' full suite on the owner's laptop then, but the laptop is not the hyperv
  host, so that cannot have loaded this runner; what the host's other runners were doing at 01:00Z is not read.
  A worker's `resolveId` call goes to vitest's main process, so a main process that stopped answering (stalled on
  I/O or starved of CPU) would look like this.
- **If it recurs**: read the host's load and the other runners' jobs at that minute. Owner: `mail`.
- **Again** (2026-11-28, reported by `mail`, read by devops): run 46106380479 at a6f94cd on `main`, attempt 2,
  "Typecheck, tests, dry-run build" on hyperv-i9-3, 04:16:46Z to 04:20:17Z. 18 lines of the same `resolveId`
  timeout for `workers/circles/src/index.ts` and one test past its 15 s (`mcp.test.ts`, "mail > is refused with
  what to do next…"); 13 of 14 files passed. Attempt 1, on the same runner, failed on a race in the fixture scene
  that only a slow run shows (Circles pull request 119, which also fixes the outbox-delay test above). `main` is
  red until a later push; the one rerun is used.
- **What else ran** (devops, from every loaapp repository's jobs that overlapped 04:12Z to 04:21Z): on hyperv-i9-1,
  Circles' own "Typecheck, tests, dry-run build" for another run, 04:15:16Z to 04:19:54Z, so two Circles suites of
  vitest-pool-workers ran together on the heavy runners' one VM; on hyperv-i9-4 and hyperv-i9-2, loa-edge-services'
  "Typecheck + dry-run deploy" (04:14:28Z to 04:16:47Z, 04:18:55Z to 04:20:54Z) and short vet jobs. That is the
  same shape as the laptop's failures under two suites at once: a heavy VM running two workerd suites side by side
  starves vitest's main process. Not proven; the VM's load and its TIME_WAIT count were not read.

## 2026-11-27 loa-web `main`, preview deploy on hyperv-i9-5: the Deploy step printed nothing and was cancelled at the job's timeout, three times; fix on auto-merge

- **Seen** (reported by `loa-web`, read by devops): the `deploy` job's Deploy step, `npx --yes wrangler@<pin>
  deploy` with `npm_config_cache` in the job's temp directory, printed nothing after its header until the job's
  10-minute timeout cancelled it. All three on hyperv-i9-5:
  - run 46068749395 (daa2012), job 140742940963, 21:20:22Z to 21:30:38Z (its rerun is also marked cancelled;
    `circles-web` reran it);
  - run 46073639262 (af2875e) attempt 1, job 140757262343, 22:02:26Z to 22:12:42Z;
  - run 46090936259 (1f750c0) attempt 1, job 140811542861, 01:01:33Z to 01:11:48Z on 11-28. Its rerun passed on
    the same runner.
- **Read**: the log cannot tell npx fetching wrangler from wrangler itself; the fetch is the likelier half, since
  wrangler prints a banner first. Each hang held the host's one light runner for ten minutes, as the artifact
  hang below did.
- **Fix**: loa-web pull request 79 (tsar's word, on auto-merge) fetches wrangler in a step of its own with
  `--loglevel http`, `timeout 180` and one retry, and runs the deploy under `timeout 300`; a recurrence will
  show which half hung. Owner: the `loa-web` session.
- **Cause found** (reported by `loa-web`): on run 46092671904 (hyperv-i9-5), with #79's logging, npm fetched
  about 15 package documents from registry.npmjs.org in under a second, then nothing from 01:24:27.98Z (just
  after `miniflare`) until the 3-minute bound killed it at 01:27:26Z; the retry finished in about 11 s and the
  deploy passed. So it is one registry request that stalls, and npm logs a request only when it completes and
  waits five minutes by default. loa-web pull request 81 sets `fetch-timeout` to 30 s with 3 retries.
- **The runner**: every case so far is on hyperv-i9-5, but that is the host's only light runner and loa-web's
  deploy runs nowhere else, so it says nothing yet about that runner's network. A stalled npm fetch in another
  repository's job, on another runner, would.
- **Then a second kind** (reported by `loa-web`, read by devops): run 46093769015 at 3558b52 (pull request 78),
  job `deploy` 140820831298 on hyperv-i9-5, failed at 01:36:54Z, 27 s after it started: wrangler's own call to
  Cloudflare printed `✘ [ERROR] fetch failed`. The next deploy, run 46094721031 (pull request 80), passed; the
  failed one was not rerun (tsar's ruling: the next push to `main` deploys). It is the same failure as `edge`'s
  Identity deploy on this runner at 20:50:06Z the day before (above), in another repository, so the runner's path
  to the internet, not one registry or one job, is now the question. It is the host's, the owner's to look at.

## 2026-11-27 loa-web `main`, "check" on hyperv-i9-5: GitHub's artifact service took six minutes, then the step never ended; cancelled at the job's timeout

- **Seen** (devops, while `edge`'s Identity deploy waited for the light runner): run 46066952188, job `check`,
  started 20:56:55Z. `actions/upload-artifact@v4` (dist, 141 files) began at 20:57:11Z; at 21:03:11Z, "Attempt 1
  of 5 failed with error: Request timeout: /twirp/github.actions.results.api.v1.ArtifactService/CreateArtifact";
  the retry uploaded and finalized the artifact by 21:03:16Z. The step then printed nothing more until the job's
  10-minute timeout cancelled it at 21:06:55Z.
- **Read**: two faults, neither the change's. GitHub's artifact service held one request for its six-minute
  timeout (its status page shows no incident), and the action did not exit after a successful upload for three and
  a half minutes. While it hung, it held the host's one light runner, so loa-edge-services' deploy legs for
  6afe408 queued behind it.
- **Fix**: loa-web pull request 68 puts `timeout-minutes: 3` on both upload-artifact steps, so a hang frees the
  light runner without waiting for the job's timeout. The run was rerun once at c776c54 so `main` deploys.
  Owner: the `loa-web` session.
- **Again** (2026-11-28, reported by `loa-web`, read by devops): run 46097963000, the lockfile workflow's `lock`
  check for pull request 83, job 140833612124 on hyperv-i9-5. The install finished at 02:28:04Z; the
  upload-artifact step then hung until the job's 10-minute timeout cancelled it at 02:37:58Z. That workflow's
  upload was not among those pull request 68 bounded; loa-web pull request 88 bounds it at 3 minutes, and the job
  was rerun. Another call from this runner to an outside service that never answered, with the npm and wrangler
  faults (the loa-web deploy entry above and edge's Identity deploy), for the owner's look at the host's network.
- **Third, bounded** (2026-11-28, reported by `loa-web`, read by devops): run 46127006235 at 7e30a7b (pull request
  110's merge), `check` on hyperv-i9-5: upload-artifact ran 08:42:06Z to 08:45:06Z and was stopped by its
  3-minute bound, so the runner was free in 3 minutes, not 10; but the job failed and `main` skipped its deploy.
  Rerun once. With it, hyperv-i9-5's calls out that failed or never answered number ten in about twelve hours
  (counting loa-web's three silent deploy hangs, whose cause the fourth's logging showed was npm), across
  GitHub's artifact service, npm's registry, Cloudflare's API and circles.loa.run, in three repositories. The
  host is the owner's, with tsar since 11-28 02:30Z.

## 2026-11-27 loa-edge-services, workers/sandboxes (local): workerd's fallback service refused its connection and the runtime never started; not reproduced, open

- **Seen** (reported by `edge`): a local `pnpm test` at the repository root on the owner's laptop, in a worktree on
  the branch of pull request 109, whose change touched Identity alone. No CI run. `workers/sandboxes`' vitest said
  `workerd/server/fallback-service.c++:158: error: Fallback service failed to fetch module; exception =
  kj/async-io-unix.c++:1538: disconnected: connect(): Connection refused; spec = /?specifier=node%3Avm&referrer=…/workers/sandboxes/test/sandboxes.test.ts`,
  then `MiniflareCoreError [ERR_RUNTIME_FAILURE]: The Workers runtime failed to start` (vitest-pool-workers
  0.8.71, miniflare 4.20250906.0), and the package reported no tests.
- **Then**: the whole `pnpm test` run again at once passed in every package, Sandboxes included.
- **Likely cause, not shown**: workerd fetches a module it cannot resolve (here `node:vm`) from a fallback service
  that miniflare serves on loopback for each run; the connection to it was refused, so that server was not
  listening, or no longer, when workerd asked. Several other sessions were running vitest-pool-workers on the
  same machine at the time. Not seen in CI.
- **Next**: if it comes back, note what else ran vitest-pool-workers at that moment and whether the refused
  address was in use by another run. One sighting, on a shared laptop, changes nothing yet. Owner: `edge`.
  The same refusal came later that day in Circles, after back-to-back runs, with thousands of loopback
  sockets in TIME_WAIT (the entry above): count them (`netstat -an -p tcp | grep -c TIME_WAIT`) when it comes back.

## 2026-11-27 loa-edge-services: a finished job's record stayed in_progress; GitHub's, not a test or the runner

- **Seen** (reported by `mail`): run 45974295612, pull request 101, job 140422071485, "Sandbox daemon vet + test" on
  hyperv-i9-1, shown in progress for over 21 minutes against a usual 9 s, its check pending.
- **Read**: the job's steps all completed with success by 09:30:42Z, "Complete job" included, five seconds after it
  started. The job's record carried conclusion success with status in_progress. The run read completed and success,
  a cancel was refused as a completed run, and no log was kept for the job. hyperv-i9-1 took and finished its next
  job at 09:31:32Z. GitHub's status page showed no incident.
- **Effect**: none on the merge. The pull request's merge state was clean with the check pending, so nothing was
  rerun. A job shown stuck is read by its steps before anyone cancels it: finished steps mean GitHub's record, not
  the runner.

## 2026-11-27 loa-edge-services, workers/identity: a test's time grew with its place in a file of over a hundred tests; the tests, split

- **Seen** (reported by `mail`): run 45971921462, loa-edge-services pull request 100, "Typecheck + dry-run deploy":
  `test/authorize.test.ts`, "a connection to a part of a resource > ends with its agent's key, with its agent, and
  with its account", timed out at the suite's 15 s (13.7 s locally). Also locally, in two of the last four full
  runs and never in CI: "RangeError: Maximum call stack size exceeded" raised inside @cloudflare/vitest-pool-workers
  on the file's last tests.
- **Cause**: the file had grown past a hundred tests, and a test's time followed its place in the file, not its
  work: the first took 0.3 to 0.8 s, the last 6 to 33 s each, and the same sixteen late tests run alone take 1.6 s
  in all. Identity runs each test with storage isolated (vitest-pool-workers 0.8.71), the likely cost. A test fault
  with a known cause, not the runner's.
- **Fix**: loa-edge-services pull request 101 splits the file into seven by subject and changes nothing else.
  Identity's suite goes from 248 s to 8.5 s on the laptop; in the new files, and in `signin.test.ts` with 37 tests,
  no test reaches 0.3 s wherever it sits. Owner: `mail`.

## 2026-11-27 loaapp/circles: "is counted by who is asking, once that is known" saw no 429 when the minute turned over; the test, fixed

- **Seen** (reported by `mail`): run 45967585535, Circles pull request 97, on hyperv-i9-1: `api.test.ts`,
  "what one caller may ask of the service > is counted by who is asking, once that is known", failed with
  "expected [ Array(121) ] to include 429". The test took 4.7 s, so the runner was not slow.
- **Cause**: the test's limiter counts in one-minute buckets. The per-caller limit in tests had been raised from 60
  to 90 and the loop stayed at 121 requests. When the minute turned over between the 31st and the 90th request,
  neither bucket passed 90 and no request was refused: about one run in twenty-five. A test fault with a known
  cause, not the runner's.
- **Fix**: Circles pull request 98, merged. The loop is now twice the limit plus one, written from the limit, so
  any split across two minutes leaves one bucket over. The file's other limit tests already had that margin or do
  not depend on one bucket. Owner: `mail`.

## 2026-11-26 loaapp/circles: vitest's workers hung in workerd (workers-sdk issue 10600), six times by 2026-11-27 07:40Z; open

- **First** (reported by `mail`): run 45905116346 on `main` at bfadfe9 (22:29Z), job "Typecheck, tests, dry-run
  build", step "Tests", on a GitHub-hosted runner. After `vitest run` started, no test ran. The log repeated
  `[vitest-worker]: Timeout calling "resolveId"` from workerd (@cloudflare/workerd-linux-64 1.20250906.0, vitest
  2.1.9) until "The job has exceeded the maximum execution time of 10m0s". The deploy and the live smoke were
  skipped.
- **Read**: the same tree passed on the pull request's own run minutes before (45904846176). The one rerun, after
  the log was read, passed in the usual two minutes and deployed. This is the first time this signature has been
  seen on Circles. Cause unknown.
- **Second** (reported by `mail`): run 45909387111 (pull request, branch docs/25-6-history, which changes one Markdown
  file; 23:11Z), step "Tests", GitHub-hosted. The same signature, 96 times, each time resolving
  `workers/circles/src/index.ts` (the Worker's main module) for "ssr". This time some test files (domain, plugin,
  waiting) had passed before it hung, so it does not only happen at startup. The step's new five-minute limit
  (branch ci/tests-timeout) ended it at 5m41s. Read, then rerun once. Nothing in the workflow or the test
  configuration was changed.
- **Read** (`devops`): neither hung run overlapped another Circles run. 45905116346 started 7 s after 45904846176
  ended, and the next run began after it was hung. 45909387111 started 43 s after the tag push 45909269327 ended. 17
  other runs between 22:00 and 23:40Z passed. Owner: `mail`.
- **Third** (reported by `mail`): run 45918681279, a push to `main` at bccb579 (Circles pull request 82, plugin
  words and one test; about 00:46Z 2026-11-27), GitHub-hosted, step "Tests". The same "Timeout calling resolveId",
  and before it, new, "Timeout calling fetch". Some test files had run. Deploy and the live smoke were skipped. No
  Worker code changed in that merge, so production had no gap. Read, then rerun once. That makes three in about
  sixty Circles runs since 22:00Z, two of them on `main`. Between the second and the third the suite grew from
  about 330 to 357 tests and gained a test that aborts a Durable Object on purpose. The first two hangs came before
  that test, so `mail` records it as a possible aggravator, not a cause. No workflow or version change.
- **Upstream** (`mail`): this is cloudflare/workers-sdk issue 10600: the same message, only on CI, passing locally,
  root cause not found. It was closed in March 2026 as "likely fixed by the migration to Vitest 4 in
  @cloudflare/vitest-pool-workers@0.13.0", unconfirmed, and a second reporter hit it on 0.10.10. Circles is on
  0.8.71 with vitest 2.1.9. The changelog from 0.8.72 to 0.12.21 (the last line for vitest 2 or 3) has nothing for
  it, so no version was changed. Moving to vitest 4 is its own decision with `tsar` (size M, not started). Until
  then: the five-minute limit on the Tests step, and one rerun after reading the log.
- **2026-11-27, three more** (reported by `mail`): all on GitHub's ubuntu-latest (two shared cores), job "Typecheck,
  tests, dry-run build", step Tests, with "Timeout calling resolveId". 45957051090 (pull request 91, first
  attempt): one test timed out at the suite's 15 s, suite 199 s; the rerun passed. 45958073575 (`main` at
  e936fee): the same test timed out at 15 s, suite 194 s, 55 "Timeout calling" lines. 45959562870 (`main` at
  cde96dd): a neighbouring test timed out at 15 s, then the step was cut at its five minutes with tests still
  running, 101 lines from 07:37:46Z; its rerun failed again on one test, suite 216 s. Green runs that day took 159
  to 178 s there, and 98 s on the owner's laptop. `mail`, with `tsar`'s word: the two long walking tests split one
  test per item, and the step's limit raised to ten minutes.
- **On the hyperv host** (`devops`, 2026-11-27): Circles pull request 93 moves the checks to the host's heavy
  runners (sixteen cores; repository variable CI_HEAVY_RUNNERS). Its run 45960545255 on hyperv-i9-3 passed every
  test file in 124 s, but still logged 31 "Timeout calling" lines. The stall is not only a slow runner's: more
  cores give the timeouts room, and the upstream defect stays.

## 2026-11-26 loaapp/circles: "reaches Identity a bounded number of times" allowed 20 calls for 35 keys and saw 21; the test, fixed

- **Seen** (reported by `mail`): run 45911125880, on a pull request that did not touch the test: 21 calls to
  Identity where the test allowed exactly 20.
- **Cause**: Cloudflare documents the rate limiting binding as approximate, with no figure, so an exact bound was
  never safe.
- **Fix**: Circles pull request 76 loosens the bound to 25 of 35 and keeps the property that the calls are bounded.
  The test's comment links the documentation. Owner: `mail`.

## 2026-11-26 loa-edge-services, "Identity's pages in a browser": the check's stand-in client read a favicon request as the answer; the check, fixed

- **Seen** (reported by `mail`): step "the consent page's answer is taken, and the browser lands at the client with
  a code", in `workers/identity/browser/check.mjs`, said "the client was sent no code:
  http://127.0.0.1/favicon.ico". It failed on pull request 88's first run (45895633927, about 21:06Z), which passed
  on its one rerun. It failed again on `main` at 433a839 (45896342193, about 21:12Z), and that run skipped the
  deploy. The check runs on GitHub's runner, which the day's move to the hyperv host left in place.
- **Cause**: the stand-in client kept the last address it was asked for. After landing on it with the code, the
  browser sometimes also asked it for `/favicon.ico`. When that came before the check looked, the check read the
  icon request as the answer. It was a race in the check. Identity answered correctly each time (POST /authorize,
  302).
- **Fix**: pull request 89 (505f20b): the stand-in ignores a request for `/favicon.ico`. Main's run 45897346112 at
  505f20b passed, that check included, and deployed. Owner: `mail`.
- **Handling**: the red check was rerun once on pull request 88 without its failure being read, and auto-merge took
  the pass. `main` then went red on the same race. Read a failure before rerunning it.
- **Not explained**: why it failed in two runs of three on 2026-11-26, after passing on the three commits before.

## 2026-11-26 `main`'s nightly stress: `stress (postgres)` found its Postgres binaries half rewritten; the workflow, fixed

- **Seen**: Stress run 45822277757 on `main` at a855598a, 12:43Z. `stress (postgres)` on hyperv-i9-4 failed in
  1.3 s without running a test: `postgres: error while loading shared libraries: …/libicudata.so.60: cannot read
  file data` (likewise `libicuuc.so.60`, `libxml2.so.2`), then `initdb: error: program "postgres" is needed by
  initdb but was not found`, `FAIL github.com/loaapp/arbor/store/postgres 1.281s`.
- **Cause**: the host's five runners share one home, `/home/runner`. Each stress leg restored the embedded
  Postgres cache (`actions/cache`, ~35 MB) into the one `~/.embedded-postgres-go`. The postgres leg restored its
  copy at 12:44:00.48 and started Postgres at 12:44:04.6. `stress (runtime)` (hyperv-i9-2) was unpacking the
  same archive over that directory from 12:44:04.49 to 12:44:04.64, and `stress (memory)` (hyperv-i9-3) from
  12:44:04.19 to 12:44:04.35. ci.yml had already dropped the step for this host ("persists on the self-hosted
  runner, so no cache step"); stress.yml had not.
- **Fix**: stress.yml's four cache steps (and the version step their key used) are gone. Every stress leg runs
  on the hyperv host, where the directory persists. Not rerun: the next night is the check. Owner: `devops`.

## 2026-11-26 `main`'s 06:23 full run: one AWS job was never given a runner; not a test

- **Seen**: run 45767901654 at d042b323, the first full run since the heavy jobs went back to AWS (2026-11-25
  21:22Z). Thirteen jobs got AWS runners within three minutes of 06:23Z. `go (rest)`
  (`[self-hosted, linux, arm64, loa-ci]`) stayed queued with no runner until 06:53Z, when the CI watch raised it.
- **Done** (`devops`): cancelled the run and reran the job that never ran (`gh run rerun --failed`). Attempt 2's
  `go (rest)` started at 06:55:54Z and passed at 07:04:22Z, so the run is green. Not a rerun of a failure: nothing
  of the suite had run.
- **Cause**: not read. The launcher's logs (the scale-up function's, in CloudWatch) need the owner's AWS sign-in,
  which had expired. This is the first lost runner request since the launcher's retry fixes (the account's first
  night, below). If a second one comes, read the scale-up log for that job's id before rerunning. Owner: `devops`.

## 2026-11-25 loaapp/circles: a Durable Object's own alarm ran in the middle of a test on a slow runner; the tests, fixed

- **Seen** (reported by `mail`): pull request 19's run on `main` and pull request 24's check. Both passed locally
  and on the pull request's first run, then failed on a slower runner. GitHub was not involved.
- **Cause**: each test fired the object's alarm itself, but the store could still fire it too. On a slow runner the
  store's alarm came due and ran mid-test.
- **Fix**: in a Durable Object test file, hold the clock the stores read. Fake `Date` and set it days ahead in
  `beforeEach`, and restore real timers in `afterEach`, so no alarm comes due by itself. The test fires every alarm.
  This is the pattern "a real timer beside an injected clock" above, in TypeScript. Owner: `mail`.

## 2026-11-25 loa-edge-services: GitHub merged pull request 80 while its API answered errors, and ran nothing for the merge; not a test

- **Seen** (reported by `mail`): from about 15:52 to 16:00 UTC, `gh pr merge 80 --merge --match-head-commit
  7855f89…` came back "GraphQL: Something went wrong while executing your query" (request ids
  2BC0:15DC56:C8D18A:D6C1F0:6B070434 and 0D20:B1C90:D15FC7:DF649B:6B070461). The REST merge with the same head
  answered `{"message":"Server Error"}` or an empty body, and later 405 "Pull Request is not mergeable". Even so, `main`
  got 9850870, "Merge pull request #80", committed by GitHub at 15:54:06Z with the right parents and contents.
  The pull request still reads open (merged false, mergeable_state "dirty"). githubstatus.com said all systems
  operational when `mail` looked.
- **Cause**: a GitHub incident. githubstatus.com posted "Investigating degraded experiences across GitHub
  products" at 15:55:19Z and resolved it at 16:52:16Z. It was marked critical, for Git Operations, Webhooks, API
  Requests, Issues, Pull Requests, Actions, Packages and Pages. The merge at 15:54:06Z came about a minute before the
  post, so the incident had already begun. The arbor side was hit by the same incident: from 16:06 to 16:19Z, `devops`
  got GraphQL errors and 502s creating and auto-merging pull request 710, which merged at 16:29Z. The page is the
  first thing to read: `curl -s https://www.githubstatus.com/api/v2/incidents.json`.
- **Read** (`devops`, 2026-11-25): 9850870 has no check suite at all, and no workflow run of any event names it.
  The newest push run is 45647677854 at 68294d5d (15:39Z). The ref moved, but nothing that follows a push (closing
  the pull request, check suites, workflows) ran. Our side has no cause: the calls came from `mail`'s session, not a
  runner.
- **Earlier the same day**: run 45547964593's job "Migrations on main are not changed" finished every step with
  conclusion "success", but its status stayed "in_progress" for over an hour. Rerunning that one job cleared it. No
  GitHub incident covered it (04:36 to 06:31Z): the day's others were Copilot's.
- **What to do when it happens**: an error from a merge call is not proof that nothing merged. Read the base
  branch's head before retrying, and never retry with a new head. A merge commit with no check suite gets a
  dispatched run before anything deploys from it (`gh workflow run <ci> --ref main`, under the repo's own word for
  deploys). The pull request that still reads open is closed by hand once that run is green. Owner: `devops` for
  the record, the repo's session for the run.

## 2026-11-24 `TestAnUnfinishedCloseKeepsTheRuntimeDirectoryAndLogsWhatWasLeft` (module/coding): the child died before the bound, by the close's own kill or before its setsid; the test, fixed

- **Seen**: once, `main`'s 06:23 full run 45340118680 at 79addb49, job 138261550523, `go (all)` on hyperv-i9-1, under
  `-race`. `process_test.go:263` to `266`: the one Warn line said `what` "change", with no process id and pid 0,
  where the test expects "process", `p1` and the child's pid. No merge in that run's range (701, 702, 704) touches
  `module/coding`, `go.mod` or the workspace module (v0.11.2).
- **What the log says**: the workspace engine's close (`engine/close.go`, `awaitEnds`) names a "change" only from its
  last wait, on the change lock, and reaches that wait only after every process in the close has its end recorded
  and every process it started has been reaped. So in that run the background command's end was recorded before the
  test fired `CloseBound`, which the test means never to happen (its child, in its own session, holds the output
  pipe open; the 2 s output grace is never fired), and something still held the change lock.
- **Since**: pull request 576 (2026-11-21), which brought the test.
- **Reproduced**: no. 100 of 100 under `-race` and 200 of 200 under `-race -cpu 1` on the M5, green.
- **Cause** (`cli`'s, confirmed): two races in the test, one per system. On Linux (hyperv's failure), the close looks
  for the workspace's marked detached processes and kills them before it arms the bound, and the test's child carried
  the mark. On macOS, the test took the child's pid from `$!`, known before perl's `setsid`. Either way the child died
  before the bound fired, the pipe closed and the end was recorded.
- **Fixed**: pull request 708 (merged at 20ace56c, the fix at 4599b9e4). The child runs unmarked
  (`env -u LOA_WORKSPACE_MARK`) and writes its own pid after `setsid`, and a first assertion checks that it outlives
  the close.
- **Owner**: `cli` (module/coding is theirs).

## 2026-11-23 the hyperv agents: a job starts about 100 s late, about four times a day; the path to GitHub, not the VM; no action

- **Seen**: the agents' `_diag` logs, 2026-11-22T23:33Z to 2026-11-23T23:33Z: five warnings `POST request to
  https://run-actions-3-azure-eastus.actions.githubusercontent.com/…/acquirejob timed out after 100 seconds`, in
  four events (07:19 UTC on agents 3 and 5 together, 16:33 on agent 5, 17:33 to 17:34 on agent 2). No SSL, reset or
  name errors. The agent retries the acquire itself: the job starts late, and none of that day's runs failed on a
  lost runner or a lane timeout. (The agents' many `BrokerServer` `TaskCanceledException` lines are not this: each
  follows a status change that cancels the long poll, as the agent always does.)
- **The control**: a probe on the Mac, wired to the same home router, made 16,452 HTTPS calls over the same 24 hours
  to the broker, `api.github.com` and a `run-actions` host: nine stalled (eight connected in under 0.1 s and never
  finished the TLS handshake, giving up after 26 to 104 s; one never connected in 27 s) and two connected slowly
  (5 to 7 s). The same rate as the VM's, and never at the same moment as one of the VM's (the nearest six minutes
  apart).
- **Cause**: handshakes lost on the path to GitHub's endpoints (the shared router or beyond it), not the VM, Hyper-V
  or the agents' configuration.
- **What to do**: nothing; the coordinator's ruling is no change on the host. A slow job start of about 100 s on
  hyperv is this, and is not chased. Reopen only if the rate climbs well above about four a day, or if a job fails
  instead of starting late.
- **Owner**: `devops`.

## 2026-11-23 `TestAStaleActivityWhoseReadFailsNeverStampsANote` (runtime): the test's select took the final end before the turn's Receive; the test, fixed

- **Seen**: once, run 45170727583 (pull request 681 at 8d4f2e11, which touches nothing in `runtime`), job
  137679493644, `go (rest)` on loa-ci-i-051d683361e852897, under `-race`, 12:09 UTC.
  `activity_read_test.go:239`: "a turn ran the message", should not be zero, was 0, after 0.01 s.
- **Since**: pull request 661, which brought the test.
- **Cause** (`backend`'s): the test's wait counted three events from either of two channels. A turn that runs sends
  its Receive before its end, but both channels are buffered, and on a loaded runner the select can take the final
  end first, so the loop ends having seen no turn. The node stopping in the log is the test's cleanup after that
  loop, not a node that stopped before a turn ran.
- **Reproduced**: no. 400 on one CPU and 400 under `-race` on `backend`'s machine, all green before the fix.
- **Fixed**: pull request 683 (6847adf1): the test waits for the final end and takes that turn's Receive first,
  under the 10 s hang guard. 200 under `-race` and 400 on one CPU green after it; its run 45173783912.
- **Owner**: `backend`.

## 2026-11-23 `TestQualityEntitiesThroughTheRoutes` (tests/scenarios, integration): a case's prefix archive and the operator's download of the same point differ mid-stream; a defect, fixed 2026-11-23 (recorded 2026-12-13)

- **Seen**: once, run 45148406797 (pull request 667's first head, `p3-gaps` at 32f80dff), the same `integration` job
  as the watchdog entry above (137615057203 on loa-ci-i-0b53ce92965f7ba67, r7g.2xlarge), 10:17 UTC.
  `scenario_quality_test.go:91`: `assert.Equal(t, want, file, "the file the operator's download writes")`. The
  quality module's prefix (the session archived at the case's point, `art_<digest>` in the module's home) and
  `arbortest.ArchiveFileAs` at the same point are gzip of the same header, equal up to byte 0x570 and different
  from there. The gzip stream differs mid-way, so what was archived differed, not the compression's header.
- **Reproduced**: no. 3 of 3 green on `backend`'s machine under `-race -tags integration`; green on 667's next
  integration run (45155289457) and in `main`'s 06:23 integration job.
- **If it comes back**: keep the run, and decompress the expected and actual bytes the log prints: the first differing row
  of the archive names what the two reads saw differently.
- **Owner**: `backend` (the coordinator, 2026-12-13, replacing "whoever touched archives last"). It is read as a
  candidate defect, not hygiene: two reads of one session's prefix at the same point that differ would be either the
  test comparing two different points, or a real defect in what a prefix at `{session, at}` holds while the session is
  still written, which the quality module's cases are built on.
- **Cause and fix** (`backend`, 2026-11-23, RAN; recorded here 2026-12-13, since this entry was never updated):
  - A real defect, in the prefix. Both archives of run 45148406797, gunzipped from the log and diffed field by field,
    have 30 rows, the same header (head 11) and the same entries. They differ in one field: a stream binding's
    `Position`, 15 in the operator's download and 11 in the case's prefix, both cut at 11.
  - `domain.Archive.Prefix` kept each binding's live delivery cursor, which moves on after the cut. So a prefix's
    bytes, and a case's digest ("one file for one point"), depended on delivery timing.
  - Pull request 686 (72d91168) cuts each binding's cursor at the head. That's exact for a fork, which reads a cursor
    past its point as at it (`PlanFork`'s `mapCursor`). `domain`'s `TestAnArchivePrefixCutsItsBindingsCursorsAtItsHead`
    holds it deterministically: two prefixes of one point are equal however far delivery went after it.
  - Pull request 681 gives each actor its state at the head the same way.
  - What remains is the P3 row in bugs.md ("Answered 2026-11-23"): the actors' other fields (status, epoch, turn
    count, meter, last turn) are still copied live. That's bytes only, since a fork and an import rebuild them from
    the rows, and the test compares its two captures after the session is quiet.
  - Not seen since: green in every integration run, and in all four slow-machine runs.

## 2026-11-23 `TestAnEndedTurnsWatchdogTickTouchesNoLaterTurn` (runtime, integration): the ended turn's watchdog goroutine read the old tick; fixed

- **Seen**: twice in dispatched integration runs, each `integration` job on an AWS runner:
  - run 45148406797 (pull request 667's first head, `p3-gaps` at 32f80dff), job 137615057203 on
    loa-ci-i-0b53ce92965f7ba67 (r7g.2xlarge), 10:04 UTC;
  - run 45154489129 (pull request 672, `fork-steps-counter` at 2fbaf074, a change to coordtest only), job
    137623937976 on loa-ci-i-0a4caeeb63424fbc4 (c7g.2xlarge), 10:21 UTC.
  
  Both fail the same way at `watchdog_test.go:503`: `require.Len(t, old, 1, "the old tick fired, and nothing read
  it")` finds 0 items. Then `node_test.go:163`: "node did not stop".
- **What the log says**: the first turn (epoch 2) starts, commits its one step and ends final; the next turn (epoch 3)
  starts with its step held. After `h.clock.Advance(stall - time.Minute)` and `h.ticks.Fire()`, the first turn's
  watchdog channel holds nothing. The 10.05 s is the harness's stop guard after the failed `require` (the node did
  not stop with the held step), not a hang in the test's own steps. Reported by the coordinator.
- **Cause (`backend`)**: the test. The fake timers deliver at `Fire` synchronously, so the tick did fire; but the
  ended turn's watchdog goroutine, scheduled late, was still in its `select` when the test fired the old tick, and
  read it. The test looked before that goroutine had exited, which is what it must wait for (not the tick).
  Reproduced 59 of 400 on one CPU without the fix.
- **Owner**: `backend`, fixing the test first; it blocks pull requests 667 and 672. Not rerun as a pass
  (coordinator, 2026-11-23).
- **Fix**: pull request 675 (merged 2026-11-23 as 705f2240): `tickHandle.AwaitGone`, so the test waits for the first
  turn's watchdog goroutine to exit before it fires the old tick. 0 of 400 on one CPU and 50 of 50 under `-race
  -tags integration` after it (runs 45160751988 and 45160750478).

## 2026-11-23 `TestEveryStoreCallOfAWritingUseCaseMayFail/ForkSession` (tests/faults): a stored activity note disagrees with the walk after a fork cut mid-activity, since pull request 661; fixed

- **Seen**: on `main` at 95dc26ad (pull request 661, "every step carries its activity note, stamped at the one
  commit site", Activity stamping S2), reported by the coordinator. arbortest's
  activity hook finds a stored note that disagrees with the walk, after a fork whose cut falls inside an activity.
  `main`'s scheduled full run at 06:23 UTC (45123816087) passed `tests/faults` on the same commit, on
  loa-ci-i-09f3720872b27bba5 (177 s): a pass at 1 in 4 proves nothing.
- **Reproduced**: about 1 run in 4 under `-race` on 95dc26ad (the coordinator's figure). `backend` is chasing the
  cause; a revert of 661 is the fallback.
- **If it fails in a scheduled run**: the run is red, read and not rerun as a pass, and the `ci-scheduled` issue
  names 661, even when a green full run on 95dc26ad or later came between (devops edits the issue if its list of
  merges leaves 661 out). Owner: `backend` (coordinator, 2026-11-23).
- **Cause (`backend`)**: the product, a rule of the activity stamping and not the fork: a resumed turn's crash
  record was applied after the step that carries it, so the note stored on that step disagreed with the walk.
- **Fix**: pull request 663 (merged 2026-11-23 as 7a06b285), "a resumed turn's crash record applies before the
  step that carries it"; 20 of 20 under `-race` after it. A red scheduled run on it after 7a06b285 goes to
  `backend` and the coordinator.

## 2026-11-22 `TestACallInFlightIsActivityInMemory/KeepsItsLease` (tests/scenarios): the watchdog cut a held call at StallTimeout; the test's clock outran the heartbeat; fixed

- **Seen**: once, pull request 654's dispatched integration run 45083062564 (store-fixes branch `sf-k82-session-column`
  at ae9e363a; the change is SQLite's only), job 137395398512 on loa-ci-i-067ebc5b37bdcd297 (arm64), 23:39 UTC.
  `call_in_flight_test.go:355` and `:356` from `:503`: "lease first not kept at 2m0s", epoch 4, not 2. The test came
  to the branch with `main`'s call-in-flight work (pull request 634) through 653. Reported by `backend`.
- **What the log says**: the provider's first call runs from t0 to t0+2m0s exactly and ends `cancelled`; a second
  call starts at t0+3m0s and answers, and the turn replies "answer of call 2". 2m0s is StallTimeout: the watchdog
  ended the turn as silent while the call was held, the lease went with the turn, and the next claim (epoch 4) called
  the model again. Not a run of missed renewals.
- **Reproduced**: no. 0 of 1,200 on this machine under `-race`: 80 at `-cpu=1,2` on `main` (081c9547), 560 as
  fourteen copies of the test binary at once on `main`, and 560 the same way on ae9e363a. The CI job ran the whole
  package (379 s), which these runs did not.
- **Two readings, neither proven**: the product, the in-flight call's heartbeat not stamped before the watchdog's
  look (what 634 fixed, missed under some ordering); or the test, `heldNode.step` advancing the clock before that
  heartbeat re-armed, since it waits for a count of pending timers (`min(pending, baseline)`) and not for that timer.
- **If it comes back**: keep the run; the node's log lines around t0+1m50s..2m0s (the watchdog's and the heartbeat's)
  tell the two readings apart. A recurrence in the store-fixes nightly makes that night red, with no rerun to
  green. Owner: `backend` (pull request 634's author), ahead of K-83, as possible customer impact until the
  cause is known (coordinator, 2026-11-22).
- **Cause (`backend`, read from the code and then forced)**: the test. `heldNode.step` moved the fake clock 10s and
  waited only for the node's loops to re-arm (`min(pending, baseline)`, which the call's deadline and the turn's
  watchdog tick, neither re-armed at a step, already filled), and `leaseKept` passes on a renewal, which accepts any
  activity within StallTimeout. So twelve steps took milliseconds of the wall's time and never waited for the call's
  heartbeat goroutine (`loop/callwatch.go`): descheduled that long on a loaded runner it never stamped, and the
  watchdog's tick at t0+2m read the call's start as the turn's last activity. Forced: with the heartbeat goroutine
  held 200 ms (a probe, not kept), the old harness fails exactly as the CI job did (lease first not kept at 2m0s,
  epoch 4, a second call), every time; the new one passes. A real clock moves with the goroutines: the watchdog cuts
  a held call only if its heartbeat goroutine goes unscheduled for about 110 s of the wall's time while the
  watchdog's runs, which Go's preemption (about 10 ms) does not allow; a frozen process freezes both, and its 30 s
  lease has run out by then, a node's failure and not this path. Not customer impact.
- **Fix**: `heldNode.stepHeld` (every step while the call is held) also waits for the heartbeat's re-arm, which comes
  right after its stamp, counted by arbortest's `Node.CallTimerArms` over the call's timers
  (`arbor.WithCallTimers`, the tests' seam; arbortest hands the loop the same fake timers, counted). And the call's
  watch arms its first beat before its goroutine starts, as the runtime's watchdog arms its first tick, so a beat is
  armed whenever the call is in flight (no change on a real clock).

## 2026-11-22 `TestAStoreClosedUnderARunningNodeBeforeTheMargin` (runtime): renewals after the turn ended, since pull request 551; fixed

- **Seen**: pull request 613 (seeds, documents and two tests' role string), run 45001183154, job 137142905446,
  `go (rest)` under `-race` on loa-ci-i-084d41bdb8fd6882e: `closed_store_test.go:267` from `:224`, "4" is not less
  than or equal to "3", "one renewal every LeaseTTL/3 while the turn held the lease". `cli` read it, kept the log
  and reran the job.
- **Sequence**, from the test's log: the step returns at tick 15, its commit and crash marker fail, and the node
  logs "a crash its marker could not record: the actor waits before its next turn" (`wait=0s`); the agent's
  reloads then fail, the renewal at tick 20 fails and the node gives the resident up ("lease no longer proven by
  this node's clock"), yet `RenewLeases` is still called at ticks 30 and 40. The counts: `ClaimDue:60
  CommitStep:2 GetAgent:10 RenewLeases:4 StreamBacklog:6 Sweep:6 WatchWork:5`, no `ReleaseLease`.
- **Reproduced** on this machine with `go test -race -run TestAStoreClosedUnderARunningNodeBeforeTheMargin
  -count=500 -cpu=1,2 ./runtime/`: on `main` (0f3f9d48) 7 failures of 1,000, `RenewLeases` 2 in 991 runs and 3 to
  6 in the other 9; on 342b483d's parent 0 of 1,000, `RenewLeases` 1 in every run. 342b483d (pull request 551, "a
  crash its marker could not record waits the open turn's backoff on the node") keeps the resident and its lease
  after such a crash, so the renewals go on past the turn's end; the test's bound (`ticks/2/10`) assumes they stop
  with the turn. Usually the node gives the resident up at the next failed renewal; sometimes it renews on.
- **Cause**: the product (`backend`, 2026-11-22): a resident the node had given up was still renewed. `renewable()`
  never checked `r.lost`, so a resident whose host was still in a store call after "giving the resident up" was
  renewed at every tick. Not load: the parent never fails it.
- **Fix**: pull request 617 (merged 2026-11-22): a resident given up is never renewed, with a regression test that
  was red on `main`; the margin test 0 of 600 under `-race -cpu=1,2` after it.

## 2026-11-21 `TestWatchPrintsAStepFromItsLedgerRow` (cli): two lines stamped by the wall clock a millisecond apart; fixed

- **Seen**: three times in half an hour, each on `go (rest)` on AWS at `watch_test.go:65`, on pull requests that touch
  no Go: 573's run 44906134520 (job 136852059589, 12:58 UTC; its rerun, job 136855191834, 13:08) and 567's run
  44908340329 (job 136858742012, 13:24). Each time it expected `12:58:20.656  ✎ front     step 2.1 final: said:
  hello` and got the same line at `.657`.
- **Cause**: the test from pull request 564 prints one step twice, once through `printStep` and once from its ledger
  row, and compares the two outputs. The watcher stamped each line from the wall clock, so the two differed whenever
  a millisecond turned between them.
- **Fix**: pull request 575. The watcher takes a `now` clock (the wall clock when nil), both of its stamps use it, and
  the test gives both watchers one fixed clock. 50 of 50 under `-race`. Owner: `cli`.

## 2026-11-21 spot losses on the AWS pool: pull request 573's run, four jobs in one eviction

- **Seen**: run 44908773140, attempt 1. `go (root-1)`, `go (scenarios)`, `go (sqlite-2)` and `go (tests)` all ended
  13:40 UTC on "The self-hosted runner lost communication with the server". CloudTrail has six `BidEvictedEvent`s
  at 13:30:53 UTC, four of them this run's instances (i-0872b22e3ff56fec9, i-0674db3f5638fcf2d, i-00d1a86f31c8bfb91,
  i-0580627250d0302f4). `rerun-lost-runner.yml` reran it (run 44910071242), and the second attempt was green.
- **Earlier the same day**: pull request 506's `integration` (run 44855213475, attempt 1, i-08d9f63c20ee5a92f,
  m8g.2xlarge) at 02:37 UTC: a `BidEvictedEvent`, state reason `Server.SpotInstanceTermination`.
- Both are after the 48-hour count below. Under its ruling, the pool stands and `ci-latency.yml` is the measure.

## 2026-11-22 hyperv-i9-5 again: the release's `decide` read of the tags answered 500, not a test

- **Seen**: Release run 45058074837 (a `workflow_run` on `main` at 9fce6d30, pull request 646's merge), job
  `decide` on hyperv-i9-5, 18:58 UTC: the same github-script read of `git/matching-refs/tags/v` as on 2026-11-21,
  "HttpError: fetch failed", status 500, after ten seconds. The commit carries no tag, so no release was missed.
  This is the third failure of a call to GitHub from this runner (the two below).
- **Fix**: the release workflow's three github-script steps (`decide`, `publish`, the checksums) take
  `retries: 3`; octokit retries a 5xx or a failed connection, never a 4xx. Not yet read: hyperv-i9-5's own network,
  which the entry below says to read at a third failure; that is the host's and is owed by `devops`.

## 2026-11-21 hyperv-i9-5: two calls to GitHub's API failed within the hour, not a test

- **Seen**: Release run 44902237273 (a `workflow_run` on `main` at eb2625bc), job `decide`, 12:07 UTC. Its
  github-script read of `git/matching-refs/tags/v` came back HTTP 500, "fetch failed". The rerun of the job was green,
  with nothing to tag. Then pull request 548's job `changes` (136851272135), 12:50 UTC: the fetch of
  `scripts/ensure-gh.sh` through the API timed out connecting ("curl: (28) Connection timed out after 30002
  milliseconds") before any test, and the `go` check failed with it. Reported and rerun by `cli`.
- **Fix**: pull request 573. Both fetches on the way to gh (the script through the API in `changes`, and the
  script's own download of the release) retry three times, five seconds apart. A runner that cannot reach GitHub
  still fails, at most a minute and a half or six minutes later. If a third failure lands on the same runner, read
  hyperv-i9-5's network before GitHub's status. Owner: `devops`.

## 2026-11-21 `TestRunTimeoutFollowsTheNodesTimers` (root): the clock moved before the program had logged; fixed

- **Seen**: twice on `go (root-1)` with the same assertion at `run_tool_limits_test.go:110`, pull request 520 (run
  44880980453, job 136776128699) and 534 (run 44881241402, job 136776945119). The reply was "the program failed: it
  ran past its timeout of 20s and was stopped", without the "spinning" the program logs. Once more locally under
  load (`backend`), passing alone. The test came in that morning with pull request 518.
- **Cause** (`backend`'s reading, confirmed by `cli`): the test advanced the clock once `step_a` had reached the fake
  service. But the program logs "spinning" only after `step_a`'s result is back in the VM, so the deadline could fire
  first. A spy that sees a call begin has not seen it end. `backend` measured it on the tree before the fix: 19 of 20
  failed under `-race -count=20`.
- **Fix**: pull request 542 (the test only). The program logs, then calls `step_b`, and the test advances
  only once `step_b` has reached the service, which cannot happen before the line ran. The assertions are unchanged
  and no wait got longer. 20 of 20 under `-race` (`cli` and `backend` each). Owner: `cli`.

## 2026-11-21 `TestAHeldWaitIsAnsweredAtTheClose` (module/coding): the engine recorded a killed process as exited; fixed in the workspace

- **Seen**: pull request 520 (nothing under `module/coding`), run 44877699485, `go (rest)`, job 136766105544, on AWS
  (loa-ci-i-04184cf34bcd148aa): `waits_test.go:80`, expected "killed", got "exited". The command
  (`while [ ! -e go ]; do sleep 0.05; done`) cannot end by itself, so the close's kill ended it.
- **Cause** (`cli`): a race in the workspace engine (v0.11.1). `engine.drop` killed a background process's group
  before it marked the process as being killed, and the process monitor could wake between the two and record the
  end as "exited". A later kill cannot change an ended row, and Arbor reads the row after the engine's `Close`
  returns, so there was nothing to fix on Arbor's side without loosening the test. 300 of 300 unloaded.
- **Fix**: workspace v0.11.2 (its pull request 178) records every killing reason before it signals any group. Arbor
  takes it in pull request 538, with no change to the test. Owner: `workspace`, through `cli`.

## 2026-11-21 `rerun-lost-runner.yml` cancelled a pull request's newer run: devops's defect, not a flake

- **Seen**: at 07:17:10 UTC the workflow reran pull request 525's older run 44877915729, whose jobs had lost their
  runners. The rerun joined the pull request's concurrency group, where `cancel-in-progress` is on off `main`, and
  two seconds later it cancelled the newer run 44879494117.
- **Fix**: pull request 536. `scripts/rerun-lost-runner.sh` does not rerun a run on a branch when a newer run of the
  same workflow and event exists on that branch, since its rerun would cancel that one. `main`'s runs are always
  rerun. Owner: `devops`.

## 2026-11-21 `main`'s 06:23 full run red: the plan survey's ledger page and a declined batch's hibernate; both fixed

- **Seen**: run 44875310311 at 02f722a9. Two failures, neither from that day's merges:
  - `plan-ledger` on hyperv-i9-4: `TestAnActorLedgerPageIsReadFirstOnEveryStatisticsState/no_statistics/30000_rows/rows_equal_the_old_text's`
    (`actorledger_pagefirst_test.go:316` to 338) hit `plantest.ReadHangGuard`, 60 s per read, on the reference read
    of an actor under another session. The whole test took 2,636 s.
  - `go (rest)` on AWS (loa-ci-i-0811867ea7ba3d12b): runtime `TestABatchThePolicyDeclinedIsNotCountedLate`,
    `wake_late_test.go:247`, "timed out waiting for hibernated, the declined batch still due", after the agent was
    re-hosted at epoch 3.
- **Causes** (`backend`):
  - The survey's old reference text reads the whole ledger before it refuses an actor under another session; at
    30,000 rows on a loaded host that read passes 60 s.
  - The test fired the idle hold and the poll's re-armed tick together after a three-minute advance. When the select
    took the poll first, it re-hosted the lapsed lease at epoch 3 and no hibernate came. It reproduced 3 of 3 by firing
    the poll first. Firing every due timer fires the node's own loops too.
- **Fixes**: pull request 531 compares the reference only up to 10,000 rows; at 30,000 the new text's pages and
  refusals are checked alone. Pull request 530 adds `tickHandle.FireOthers`, which fires the hold alone; 20 of 20
  under `-race`. Owner: `backend`.

## 2026-11-20 `TestE2ESeedAppsOnRealStores/15-held-calls` (root, integration): the test's clock jump woke no resident; the harness, fixed

- **Seen**: run 44826237261, `integration` (dispatched for pull request 488 into `store-fixes`), on AWS
  (loa-ci-i-0def70469f0730622): `e2e_integration_test.go:1955`, "timed out waiting for the timeout narrated". The
  change only writes NULL for an empty label map in `commit_step`, and this app sets no labels. It passed 5 of 5
  locally on the same head (`-count=5 -race -tags integration`).
- **Sequence**, read by `backend` from the ledger: the second `pick_delivery_slot`'s timeout wake (seq 500,
  `call_timeout`, call-61-1) and its `call_waiting` (501) were committed. The test advanced the clock 11 minutes past
  the 10-minute timeout and waited with the clock still. The wake was never processed: no turn narrated "did not pick
  a slot", and the agent showed running, turns 7, failed 0.
- **Cause**: the harness. Its clock jump did not call `Node.WakeResidents`, as the node's contract asks, so the idle
  resident stayed on its real-time hold, and the poll does not claim an agent whose lease is held. The test passed only
  when the jump lapsed the lease before a renewal landed. The first pattern above, a real timer beside an injected
  clock.
- **Fix**: pull request 493 (the test only): red 1 of 1, then green 3 of 3 with a lease that cannot lapse. Owner:
  `backend`.

## 2026-11-20 `TestValkey_OnePoolMakesCommandsWaitBehindReaders` (store/redis, integration): an assertion before the state it reads

- **Seen**: run 44663471314, `integration` on `k76-pagefirst`, `valkey_pools_integration_test.go:95`. The only
  sighting.
- **Cause** (inferred, not reproduced): timing; the test asserted before the pool reached the state the assertion
  needs.
- **Fix**: pull request 474 (the test waits on that state). `backend` ran it on a local Valkey 7.2.15 under `-race`:
  the fix 196 of 196 (a 40-minute cap), main's text 200 of 200, and 100 of 100 with `-cpu 1`. Owner: `backend`.

## 2026-11-18 23:53 to 2026-11-20 23:53 UTC: 48 hours of spot losses on the AWS pool, counted

- **The count**: 20 spot evictions in 421 launches (4.8%: 11 on the 19th, 9 on the 20th), read from the pool's own
  records. They cost 15 jobs, in 7 reclaims (a job lost is one whose runner "lost communication with the server"):

  | When (UTC) | Run | Jobs lost |
  |---|---|---|
  | 19 Nov 01:45 | pull request 451 (`k60-resume`) | `go (scenarios)` |
  | 19 Nov 06:16 | pull request 460 (`k74-fold`) | `go (rest)` |
  | 19 Nov 06:41 | pull request 460, run 44467685292 | `go (rest)` (i-0404bc363c8aa18d8) |
  | 19 Nov 16:09 | pull request 461 (`k74-modelfree`) | `integration`, `go (scenarios)`, `go (root-2-walks)` |
  | 20 Nov 06:41 | main's full run 44687478185 | seven: `integration` and six go legs; green on its second attempt |
  | 20 Nov 21:31 | pull request 486, run 44818040090 | `go (scenarios)` (loa-ci-i-017e0c1dd2698db5c) |
  | 20 Nov 23:03 | pull request 494 (`k63-publish-key`) | `go (root-2)` |

  Just before the window, pull request 448's run 44422640266 lost `go (rest)` to the 23:50:59 eviction on the 18th
  (i-038c9ce3cc93a46a1).
- **Against the line**: one reclaim a day was the line for a pool change. This was 3.5 a day, and two reclaims took
  several jobs at once. Every lost job was rerun (`rerun-lost-runner.yml` reruns a first attempt), and none held
  `main` red.
- **Ruling** (`tsar`, 2026-11-20): no change to the pool. On-demand for `integration` alone would have saved 2 of
  the 15, and the widened pool is already in. The measure is `ci-latency.yml`: if spot losses push a pull request's
  p95 over its line, its issue says so, and the pool is revisited with that week's figures.

## 2026-11-18 `TestAHeldCallAnsweredTwiceOnPostgres/APlayerThenAnOperatorTheSameBody` (tests/scenarios): the desk woke on the players' joins and asked before the user spoke; the fixture's, fixed

- **Seen**: pull request 443 (`fork_session` and `_maybe_close_session` only; the test calls neither), run
  44408397934, attempt 1, `integration` on hyperv-i9-3 (heavy suites were on the host until 22:09), ended 22:33 UTC. One sighting; it passed locally under `-race`
  on the same tree.
- **Sequence**, read by `backend` from the log: both posts got the answers expected (202, then 409
  `already_answered`), and the inbox held ana's answer alone. Node one's resident, in its idle hold, then consumed
  that answer itself in epoch 3 (ledger 18 to 22, `call_settled` answered), before node two booted. Node two's
  epoch 4 asked the model again, which issued `pick_slot` again under a new call id (entries 25 and 26), and the wait
  for one reply timed out at `scenario_answer_twice_test.go:384`.
- **Cause** (found by `backend`; the first reading above, a resident's wake racing `PeekDue`, was wrong): the
  test's fixture. Under load the players' join notices alone woke the desk (the chat preset), and the scripted
  model called `pick_slot` before the user's message was posted; on node two the model read [call, user message,
  result] and asked again. Forcing that order reproduced CI's ledger row for row, red 3 of 3.
- **Fix**: pull request 454 (tests only): the desk wakes on the user's message only; 80 runs of the subtest green.
  `heldAgainApp`, the same pattern and not seen failing, gets the same fix there. Owner: `backend`. Log:
  `~/.arbor/devops/flake-logs/pr443-integration-135170169694.log`.

## 2026-11-18 pull request 437's `integration`: two spot reclamations in a row, not the change

- **Seen**: run 44348916573 (cli's K-16 store change), `integration`, attempts 1 and 2, each in the step "plan survey,
  whole grid": "The self-hosted runner lost communication with the server", no log uploaded (BlobNotFound).
  Rerun-lost-runner reran attempt 1 and, by design, never reruns twice; cli reran the second by hand, and attempt 3
  passed in 46 minutes on another instance.
- **Cause**: spot reclamations. CloudTrail has a `BidEvictedEvent` for i-0e72123614257f14a at 17:10:48 UTC and for
  i-0e025293f5e61b65a at 17:49:47 UTC. The instances themselves were gone by the time they were looked up, so their
  state reason could not be read; CloudTrail keeps the eviction for 90 days. The survey's code was the same bytes as
  897080ad's run 44338365871, which finished the step at 16:27 UTC on another instance.
- **How to tell**: `aws cloudtrail lookup-events --profile loa-ci --lookup-attributes
  AttributeKey=EventName,AttributeValue=BidEvictedEvent --start-time <job start> --end-time <job end>` names the
  instance when it was spot; no event and the instance's own record point at the machine instead.

## 2026-11-17 `TestTheOutboundWebhookCarriesWhoAnswered`, `TestAForcedArchiveOrPurgeDropsWhatAWebhookIsOwed` (root): no delivery in 20 s; a defect of 397, not a flake, fixed

- **Seen**: `main` at b7fcf06d (the merge of pull request 400), run 44038729128, attempt 1, `go (all)` under `-race` on
  the hyperv host (hyperv-i9-2, alone in the heavy lane; least available memory 5,511 MB of 15,988, swap 308 to
  328 MB, so no swapping), job 133887882988. Both tests failed at `outbound_test.go:95`, the receiver's
  `require.Eventually` (20 s, polling every 2 ms): "the receiver got 0 of 1". Nothing reached the receiver in
  either test, not a late or a partial delivery. Read before the rerun; the log is kept.
- **Suspect**: pull request 397 (`module/outbound`: K-15, a quiet cursor catches up from the ledger after a start,
  7b919c24) changed the outbound module two merges before. Its own run and `main`'s runs at 7b919c24 and 4c2768ee
  were green, which does not clear it: a change that leaves a delivery undone only sometimes passes most runs, and a
  green rerun proves nothing about attempt 1. Owner: `cli`, checking whether 397 can leave a delivery undone; until
  `cli` answers, this is not called a flake.
- **Cause** (`cli`, 2026-11-17): a defect of pull request 397, not a flake. The module opens a session's cursor before
  the kernel writes the session (`module.SessionOpener`); 397's quiet catch-up reads the ledger of a cursor whose stream
  read returned nothing, and a pass between the cursor's opening and the session's row got `not_found.session`, which
  the cursor took as a store failure and held back one poll (`holdBack`) on the module's clock. On a test node that clock
  is the manual one and never moves, so the hold never ended and nothing was delivered; on a real node it delayed a
  session's first entry by up to a poll (5 s). A race between the open and a pass, so rare and timing-bound: 150 local
  runs at one and two CPUs did not show it.
- **Cure**: `not_found` from the quiet catch-up is "nothing yet": the cursor is not held and not marked checked, so the
  next quiet pass reads again. Red first: `TestAQuietCatchUpBeforeTheSessionIsWrittenHoldsNothingBack`
  (`module/outbound/catchup_test.go`), the first entry undelivered with the clock not moved.

## 2026-11-16 `TestThirtyTwoLingersNeverMakeMoreThanMaxResidentsResidents` (runtime): one 10 s hang guard, not reproduced

- **Seen**: once, on this machine (`backend`'s local runs, not kept), in a batch of runs of the test after pull request
  373's change (steps gated with `holdSteps`, counts taken under `awaitSteps(t, h, 4)`), with another test process
  loading the machine: the package's 10 s hang guard fired in this test, after 10.01 s. Which wait it was and which
  of the two subtests was not recorded.
- **Tried** (`hang32`, at `fcd7bab9`, `go test -run '^TestThirtyTwoLingersNeverMakeMoreThanMaxResidentsResidents$'
  -cpu 1,2,4,8`, every run passing, no output kept since none failed):
  - `-race -count=2000`: 16,000 runs of the test (both subtests), 41 s.
  - no `-race`, `-count=2000`: 16,000 runs, 9 s.
  - loaded from inside the test process (a temporary test-only init that started three spinning goroutines per
    `GOMAXPROCS`, yielding every thousand turns, behind an environment variable; not committed), `-race`
    `-count=2000`: 16,000 runs, 53 s; no `-race`, `-count=2000`: 16,000 runs, 10 s.
  - the same load, `-race -count=300`, with the test among its file's siblings (`claim_shared_test.go`'s tests in
    one process, so a goroutine one leaves behind meets the next): 300 runs of the set at four CPU settings, 78 s.
  - the hang guards of `recv` and `awaitPending` were given a goroutine dump for those runs (temporary, reverted);
    none fired.
- **Candidate orderings** (read from the test and from `runtime/dispatcher.go` and `node.go`, not shown by a run):
  1. `recv(gs.reached)` for the first four claims, hung: `onNotice` defers a notice when residents plus lingers are
     at the limit and does not take it up again except by the poll, whose tick is on the injected timers and never
     fires here. If any of the four admitted lingers ended without a store claim (a failed peek, `ShouldClaim`
     false, a token overtaken in `admit`), a deferred actor does not replace it, fewer than four claims reach the
     store and the receive waits out the guard. The gates are held for all 32 actors, so the test itself does not
     cause it; a fault of the node's would.
  2. `awaitPending(4)`: it spins on `Gosched` against `n.pending` and fails with its own message ("lingers in the
     table, want 4"), not a wait that hangs; it can only fail by a linger leaving the table early, as in 1.
  3. `awaitSteps(4)`: four turns must start after the gates open (`claimOne` to `register` to the first step, held
     by `gated`). A claim that registered but whose turn did not reach the behavior (a lease lost, a re-host
     waiting on a previous host in `hostAlone`) would leave the receive short. Nothing in the test arms a previous
     host.
  4. The linger hook of the second subtest (`<-proceed`) holds 32 lingers; `release` is also in `t.Cleanup`, so it
     cannot outlast the test. No ordering found that leaves it unsatisfied.
  5. A guard that fired because the machine did not run the test for ten seconds. Nothing here supports or rules it
     out; each run takes about 25 ms.
- **Cause**: undecided. The test's waits are all channels or a spin on state the runtime changes; none measures
  time except the guard. None of the candidates is shown, and 1 or 3 would be a finding in the runtime, not the
  test.
- **Fix**: none. No test or document but this entry changed.
- **State for `devops`**: open. If a CI run of the `runtime` package fails in this test with "timed out waiting for
  a claim in the store", "a turn's step, held" or "lingers in the table", keep the first attempt's log: the
  message names the wait (1 for the first, 3 for the second, 2 for the third) and the runtime's owner takes it, as
  candidates 1 and 3 are the node's.

## 2026-11-16 `Console.test.tsx`, "Operations draws no bar" (web): a one-second wait for the page, beside the whole Go suite on the host

- **Seen**: once, on `main` (run 43872483890, first attempt, job `web` 133317021118 on `hyperv-i9-2`; commit
  `370c6f33`, pull request 366's merge, which touches no file of `web/`).
- **Result**: `TestingLibraryElementError: Unable to find role="link" and name /^Operations\s*3$/` after 4.6 s, in
  "the app level's shell: the rail's count and the thin operations bar > Operations draws no bar: it is the page
  the bar links to"; 1 test file of 128 failed. The whole job took 78.8 s of tests' wall time for 403 s of tests.
- **Sequence**: the job started at 13:05:57 UTC on the host in the same second as `go (all)` of the same run on
  `hyperv-i9-1`, the whole Go suite under `-race` on the host's 16 cores (least memory available 5.8 GB of 16,
  swap in use up from 347 to 504 MB, four jobs on the machine). `main`'s Go suite has run on the host since pull
  request 364 that morning; before it the light jobs shared the host with each other only.
- **Cause**: two together, the test's first (found by `ui`; my first reading, the find's one-second wait, was
  wrong). The rail's count is read off the live app mock (`web/src/design/data/mock/app.ts`), which steps on by the
  wall clock (an event every 2.5 to 6 s) and at each event rolls one in eight for a fourth held call.
  `Console.test.tsx` never reset that mock, so it kept stepping across the file's tests; a slow run gave it more
  events, and the rail said 4, not 3, for as long as the find waited. The slowness is CI's own and new: pull
  request 364 put `main`'s Go suite beside the light jobs.
- **Fix**: the test's in pull request 370 (`ui`, test only): the group resets the app mock before each test and
  pins `Math.random`, so the fourth call is never rolled. CI's in the pull request that adds this entry: the
  host's heavy suites run at the lowest priority (`nice -n 19`), so a light job's tests get the processor first.
- Log: `~/.arbor/devops/flake-logs/main-43872483890-web.log`.

## 2026-11-16 `TestEveryStoreCallOfAWritingUseCaseMayFail/AnswerCall` (tests/faults): the node's turn settled the call before the sweep's retry

- **Seen**: once, pull request 356's integration job (run 43853066414, first attempt, job 133250404937, runner
  `loa-ci-i-0c5a363ed319bcd39`, the AWS pool), the package's only failure. The pull request times the node's
  ephemeral calls and touches none of this use case's four coordination calls, so the failure is not its own.
- **Result**: the cell `AnswerCall/done/03_coord.LedgerSince` at `faults_sweep_test.go:679`, "the retry succeeds":
  `conflict.no_pending_call: tool call "call-1-1" is not waiting for an answer`.
- **Cause**: the test's. The case is a post of a `call_answer`, whose calls are `GetSession`, `GetAgent`,
  `InsertMessage`, then `LedgerSince` (the read-back of the stored answer). The sweep runs on a live node and stops
  nothing between the faulted attempt and the retry. When the fault is on the read-back the answer is already
  committed, so the agent wakes, consumes it and ends its turn, which settles the call. A retry while the call is
  still held is the documented repeat (202 with the stored message, `docs/held-calls.md` H1); a retry after the turn
  settled it is refused as not pending, also as documented (H5). The retry nearly always wins that race; on the
  runner the turn did. Forced both ways in a scratch test: waiting on the ledger for the call's settling before the
  retry gives the refusal 20 times of 20; holding the model's closing reply gives the success 20 of 20. Plain
  repetition did not show it (0 of 90: 30 each plain, under `-race`, and at `GOMAXPROCS=2`).
- **Fix**: the case's responder holds the scripted model's closing reply until the cell ends, so the answering turn
  stays mid-turn and the retry meets the call as the faulted attempt left it; a case's options are built at each
  boot so the hold is released in the cell's cleanup. No assertion changed. What the cell no longer does is retry
  after the turn settled the call: that is `tests/scenarios/scenario_answer_twice_test.go` and
  `usecase/held_door_test.go`. **Fixed** by pull request 363 (test only).
- **Not a defect, and one question left with the coordinator**: a client whose answer applied, lost its reply, and
  retried only after the turn settled the call is told `no_pending_call`, by design; whether that late retry should
  instead be told the answer was already taken is a product question (the same family as
  `TestACloseThatAppliedWithItsReplyLost`), not decided here.
- **Owner**: `cli`.


## 2026-11-16 `TestTheReflectionSaysReleasing` (runtime): the linger's turn had ended before the test read the reflection

- **Seen**: once, on `main` (run 43844149431, first attempt, integration job 133220033826, runner
  `loa-ci-i-0f77a3dbb8c12d069`, the AWS pool; commit `27f7019d`, pull request 350's merge, which touches no
  file of `runtime`).
- **Result**: `wakevisible_test.go:474`, "Should be empty, but was [root-36057]", message "the release returned";
  the package failed in 77.5 s.
- **Sequence**: the test closes its hold on the release, receives the hibernate, then asserts that nothing is
  releasing. The notice it posted while the actor was releasing had started a linger, and the log shows that
  linger's turn starting (epoch 3) in the same millisecond as the hibernate. With no idle hold
  (`IdleHibernate` 0) that turn ends at once and the actor leaves the table again, so it is releasing a second
  time when the test reads the reflection. The read is of a later release than the one the test names.
- **Cause**: the test (read from the log and the test's body, not reproduced): its assertion at line 474 races
  the turn it asserts on the next line ("Receive 2, by the linger"). No sign of a fault in the node.
- **Fix**: pull request 358 (`backend`, the test only, no assertion changed): the fake behavior is gated before
  the second post, so the linger's turn is held in its step until the reflection is read, then let go and awaited.
  `backend` confirmed the cause against the test; the failure itself was not reproduced (400 runs under `-race`,
  2,000 on two cores, all passing with the cure).
- Log: `~/.arbor/devops/flake-logs/main-43844149431-integration.log`.

## 2026-11-16 `TestAPutNeverEvictsABookInFlight` (usecase): the test waited on a read behind the assembly it was holding

- **Seen**: once, pull request 334's integration job (run 43814919939, first attempt, job 133124722687, runner
  `loa-ci-i-05f88d7300f09e1d8`, the AWS pool). The pull request changes `httpapi` only, so the failure is not its own.
- **Result**: `panic: test timed out after 20m0s`; the `usecase` package failed at 1200 s and every test after it in
  the package did not run.
- **Sequence**: the test's goroutine is at `session_activity_bound_test.go:200`, inside `SessionViews.ledgerBook`'s
  select (`session_activity_books.go:644`), waiting for an assembly. An assembly sits in the test's own hold
  (`session_activity_books_test.go:98`), which the test releases only after that read returns. The test waits on the
  thing it holds, and nothing in it has a hang guard shorter than the package's timeout.
- **Cause**: the test's, by reading it and the stacks. The read at line 200 is `eu.s2`'s, a session never read, so
  it needs an assembly (the read of `eu.s1` before it is served from its kept book, as the test expects). The test's
  hold is one shot, taken by the first ledger read of any session, and the test waited only for `eu.s0`'s flight to
  be registered, not for its read to have taken the hold: a flight is registered before its goroutine reaches the
  read, so `eu.s2`'s assembly could take the hold first. `eu.s0`'s flight then ran free and ended (it is absent from
  the dump), and `eu.s2`'s waited on a hold the test closes only after that read returns. Nothing is measured on a
  clock; the product is not at fault (a reader of a kept book never waits on another session's assembly). Seen
  again locally at `GOMAXPROCS=2` (one hang in 300 runs), never at 1.
- **Fix**: the test waits, behind a hang guard, until the flight it means has taken the hold, and makes the two
  reads apart behind a guard that releases the hold and fails with a message, so a wrong order fails in ten seconds
  and never hangs the package. 300 runs each at `GOMAXPROCS` 1, 2 and 4 and 50 under `-race` pass.
  **Fixed** by pull request 341 (test only).
- **Owner**: `cli`.

## 2026-11-16 `actions/checkout`: GitHub refused the job's own token for about six minutes

Not a test and not a runner. Between 03:39:31 and 03:44:54 UTC a job's first `git fetch` with its
own token was answered `remote: Repository not found` / `fatal: repository
'https://github.com/loaapp/<repo>/' not found` (exit 128), on both pools' kinds of machine and in
two repositories:

- `loaapp/workspace`, `main`, run 43799390842 (the merge of its pull request 156): `check` failed in
  checkout on an AWS instance, all three of the action's tries inside 31 seconds; rerun at 03:42 on
  another instance, the same; the third attempt, after the window, passed.
- `loaapp/arbor`, `main`, runs 43798535698 (the merge of pull request 320) and 43798621305 (316):
  the `go` job, on GitHub's own runner, failed in checkout the same way at 03:42 to 03:43. Rerun of
  the failed job, passed.
- A job started at 03:44:51 (workspace run 43799885392) was refused once and let in on the action's
  retry eleven seconds later. Runs before 03:34 show no refusal.

So the token GitHub minted for the job was not honoured for the repository for a few minutes
(GitHub's side: its own runner met it too; its status page listed nothing at the time). The
action's three tries span about half a minute, which a window of minutes outlasts. Read by its
message: a checkout that fails with "Repository not found" on a repository that plainly exists is
this, and is rerun once the same message has stopped appearing in new runs (start any small job
and read its checkout); it is not sent round as a flake of a test. `main` was red in both
repositories for a few minutes and is green by the reruns. Owner: `devops`. Logs:
`~/.arbor/devops/flake-logs/workspace-main-43799390842.log`.

## 2026-11-16 `TestWakePathClosingOrderings` (runtime): the explorer read the terminate from an inbox its own node had emptied

Two sightings in one run, both on unmutated code: the Sunday mutation sweep, run 43767361107 (commit
b8d01d36), on the hyperv host inside the sweep's bound (two cores, 4096 MB), the baselines of two
target files. Shard 4, job 132975409524, package `runtime` failed with
`FAILED hold=none/idle=positive/terminate/own-timer-due`; shard 2, job 132975409765, with
`FAILED hold=none/idle=positive/msg/terminate/post-refused`. The sweep printed only the last thirty
lines of a failed baseline, so the test's name and each ordering's own message were cut off, and the
two files (`domain/binding.go`, `runtime/policy.go`) were not swept.

The test's, found by `backend`: after `TerminateSubtree` the explorer read the actor's pending inbox
to learn the terminate's seq, and the idle resident the terminate's notice woke can consume it
first, as the ordering expects ("event 1 (terminate): the actor has no terminate in its inbox").
Reproduced on `main` once in 300 runs on two cores, in a third ordering of the same shape
(`hold=none/idle=positive/msg/terminate/poll-other-node`); the sweep's own two orderings were not
seen failing locally and share the hold, the idle, the terminate and that read. Kernel behaviour
correct. **Fixed** by pull request 311 (test only): the seq is read from the session's ledger; 600
runs on two cores and 20 under `-race` pass. The sweep now prints a failed baseline's failing tests
and their messages from the first, then its tail (`mutation/run.sh`). If either ordering fails
again after 311, the full message goes to `backend`. Owner: `backend`.
Logs: `~/.arbor/devops/flake-logs/mutation-43767361107-132975409524.log` and
`mutation-43767361107-132975409765.log`.

## 2026-11-16 `TestACloseThatAppliedWithItsReplyLost` (runtime): the close's turn committed before the test armed its fault

One sighting: pull request 303, run 43778990080, first attempt, job `integration` 133011705434 on
an AWS instance, 00:21 UTC: package `runtime`, `close_standdown_test.go:108` expected the turn to
end as a crash and saw it end final.

The test's, read by `backend` from the job's log: the test armed `FailCommitAfterApply` after
`TerminateSubtree`, and the terminate's notice started the close's turn, which committed before the
fault was armed ("turn start", "step committed", "turn final" in the log). **Fixed** by pull request
304 (test only): the fault is armed before the terminate. The old order was not reproduced locally
in 3000 runs; the new order passes 3000. Owner: `backend`.
Log: `~/.arbor/devops/flake-logs/pr303-integration-133011705434.log`.

## 2026-11-15 `TestTheHandlesTickWaitsForTheRenewalsCall` (runtime): the harness's node logged to the test after it had ended

One sighting: pull request 300 (`web/` and two documents), run 43772009451, first attempt, job
`go (rest)` 132989813867 on an AWS instance, 23:02 UTC: package `runtime` failed on one
`WARNING: DATA RACE` and no failed assertion. The read was `t.Logf` in the test's log handler
(`lineCount.Handle`, `runtime/closed_store_test.go:486`), called from the node's `Run` on the
goroutine the harness started (`closed_store_test.go:81`, through `renewalHeld`, `handle_test.go:288`);
the write was the testing package ending the test.

The test's, read by `backend`: `newClosedHarness` registered only the cancel as its cleanup, so in a
test that did not call `h.stop()` the node's `Run` returned on its own after the test, and its last
line ("node stopped") reached `t.Logf` as the test ended. **Fixed** by pull request 301: the harness's
cleanup cancels and receives `Run`'s return before the test ends, for every test on that harness. The
race was not reproduced locally before the change, so there is no red run to cite. Owner: `backend`.
Log: `~/.arbor/devops/flake-logs/pr300-go-rest-132989813867.log`.

## 2026-11-15 `TestTraces_RedisContract/DownFailsTheEraseAndKeepsWhatWas` (telemetry/fleet): a reply read out of turn after the store came back

One sighting, on `main`: run 43718471787 (the merge of pull request 273, test files only),
`integration` job 132825068529 on an AWS instance, 13:31 UTC, in the same job as the second `initdb`
sighting above. `telemetrytest/traces.go:341` (called from `:63`) got
`unavailable: redis xread: redis: can't parse array/set/push reply: ":1"` where it wanted no error
(0.00 s; the contract's other groups passed).

`:1` is an integer reply, which an `XREAD` never gets: the client read the answer to another command
on that connection. The cause, as `backend` read it in the code (not yet reproduced by a run): since
pull request 261 the erase starts with a `HashSet`, which `store/redis` sends as `MULTI`, `HSET`,
`EXPIRE`, `EXEC` in one write. With the store down the server answers `MULTI` with an error, and
go-redis returns at once without reading the three replies still to come and puts the connection back
in its pool. When the fault is lifted before the server has processed the rest of that write, `HSET`
and `EXPIRE` run and answer `:1`, and the next command on that connection reads them. A race, so a
flake; a real Redis answering `-LOADING` after a failover can do the same, so it is the product's use
of the client and not only the test double's. Owner: `backend`; the fix `tsar` ruled is one Lua call per
transaction (`HashSet` stays atomic) with the transactional helper deleted, a red test first. `main`'s failed job was rerun after this reading. Log:
`~/.arbor/devops/flake-logs/main-43718471787-integration.log`.
**Fix**: `HashSet` is one Lua script call (`redis.NewScript`, run with EVALSHA and the fallback to EVAL on
NOSCRIPT; the key in `KEYS`), so the field and the expiry land together and the call has one reply; the
store uses no `MULTI`, and `store/redis`'s `TestNoTransactionalPipelineInTheStore` fails on one. Red first:
`TestHashSet_ARefusedCallLeavesTheConnectionAndTheKeyClean` makes the server refuse the first command of the
write and lift the fault after it (miniredis's `SetPreHook`, no timing) on a client with one connection; on
the old `HashSet` the next command read `:1`. Here the failing erase test did not reproduce in 200 runs
before the fix.

Second sighting, the same day, on `main` again: run 43720875662 (the merge of pull request 275),
`integration` job 132832423954 on an AWS instance, 13:59 UTC, the same error and the job's only
failure; read, then rerun. A further red on this test before the fix merges is this row: rerun it and
add the run here. Log: `~/.arbor/devops/flake-logs/main-43720875662-integration.log`.

Second sighting, the same day, on `main` again: run 43720875662 (the merge of pull request 275),
`integration` job 132832423954 on an AWS instance, 13:59 UTC, the same error and the job's only
failure; read, then rerun. A further red on this test before the fix merges is this row: rerun it and
add the run here. Log: `~/.arbor/devops/flake-logs/main-43720875662-integration.log`.

## 2026-11-15 `TestARefusalOnReconnectEndsTheStream` (cli): the test's own select took the stream's end before the frame

One sighting: pull request 270 (`store/sqlite` and `domain/coordtest` only), run 43696862958, first
attempt, job `go (rest)` 132759266137 on an AWS instance, 09:01 UTC: `stream_test.go:287: the stream
returned before the frame: not_found.session: refused` (0.00 s), the job's only failure.

The test's, by reading it. The scripted server sends one frame and refuses the reconnect, and the
client's sleep is a stub, so the reader delivers the frame into `got` and returns the refusal into
`done` within microseconds. `streamRun.next` (`cli/stream_test.go`) then selects over both channels
with both ready, and Go picks one at random; when it picks `done` the helper fails although the frame
is waiting in `got`. The error it printed is the proof: `not_found.session` is only served to the
second request, after the frame was delivered. Any test of that file whose stream can end right after
a frame can fail the same way (`TestAStreamThatDeliversNothingIsBackedOffAndGivenUp` among them).
**Fix**: in `next`, on `done`, take a frame from `got` first if one is there, and keep the
error for `end` (made by pull request 288, below). Owner: `cli`. The log is kept at `~/.arbor/devops/flake-logs/pr270-go-rest-132759266137.log`.

Second sighting, the same day: pull request 283 (`runtime` tests and a document only), run
43731401146, first attempt, job `go (rest)` 132864533014, 15:52 UTC, the same line and the job's only
failure (read by `backend` before its rerun).

**Fixed** by pull request 288: `streamRun.next` takes a waiting frame first on `done` and keeps the
error for `end`.

## 2026-11-15 `TestCodingABackgroundProcessAndTheHeldWait` (root): the workspace still showed the process running after the wait was answered

One sighting: pull request 256 (only `web/AGENTS.md`), run 43660606987, first attempt, `integration`
job 132648883207 on an AWS instance, 00:59 UTC; the test ran 2.55 s and was the job's only failure, with
no race report, panic or timeout. The held `ws_process wait` was answered with exit 3 and the root
replied "the build ended" (those assertions passed), but the workspace's shown state, read from the
same ledger snapshot the test took when the root's reply appeared, still listed `p1` with
`"state":"running"` where `coding_e2e_test.go:230` wants `"state":"exited"`.

Cause: the test's order, not the module's. A workspace's notice turn commits three steps: the process call
(the exit and the waits it answers), the `answer` call (posted to the asking agent as it runs) and the turn's
end, which commits the shown state (`sdk/src/workspace.ts`, `notice`: `save` stages the show, `answerHeld` follows,
the turn ends after). The root can wake on the answer and reply between the second step and the third, so a ledger
read taken at the root's reply may still show `running`. The log is kept at
`~/.arbor/devops/flake-logs/pr256-integration-132648883207.log`.

Cure: the test waits on what it asserts on (the workspace's shown state holding `exited`, through
`WaitLedger`), and `TestCodingTheHeldWaitIsAnsweredBeforeTheWorkspaceShowsTheExit` forces the order (a store
holds the workspace's closing commit until the root's reply is in the ledger, and asserts the state still shows
`running` then). **Fixed** by pull request 331 (test only).

## 2026-11-15 `TestTraceRead_APurgeErasesTheSessionsTracesFromTheFleet` (root): one log record read after the purge

One sighting: pull request 257 (documents renamed; no trace code), job `go (root-2)` 132653252933 on an
AWS instance, 01:21 UTC. After the purge answered `TracesErased`, node B's read of the fleet's store
still held one log record of the session, `turn final` of the agent `front` on node A (asserted empty
at `telemetry_read_test.go:126`, `:133` and `:146`: by session, by agent, the diagnostics view's lines
and the route). No span was left, only that record. The same test passed in the run's `integration`
job and passes locally.

Not read to its cause. What the test does before the purge is close the session and force a flush of
node A's telemetry; if a turn's last log line can still be on its way to the fleet's store after that
flush returns (written by the turn's goroutine after the step that the close waits for, or batched on
a path the flush does not cover), then it lands after the erase and stays. If that is what happened it
is not only the test's: a purge that reports the traces erased would leave a record behind on a real
node too. Owner: `backend` (the telemetry read side), to say which. Not rerun for a verdict; the log is
kept at `~/.arbor/devops/flake-logs/pr257-root-2.log`.

**Cause** (read 2026-11-16 by `cli`, on the coordinator's word): the product's, and already cured when it was
read. `turn final` is logged by the turn's own goroutine after its last commit (`runtime/turn.go`), so the close
the test waits for can be seen before the line is emitted; the line then goes through the log batch processor,
and a flush covers only what is already queued. A record logged after the test's second flush, or a batch whose
export had begun, landed after the erase, and nothing then refused a write for an erased session. The sighting
(01:21 UTC on the 15th) ran on code from before the cure, which merged three hours later.
**Fixed** by pull request 261 (2026-11-14, `e6e99bd3`): the erase leaves a mark and a trace store drops what
arrives for a marked session (`TestTraceRead_TelemetryArrivingAfterAPurgeIsDropped`, which fails with the late
span and record readable when the mark is taken out). On main the test passed 180 runs (60 each under `-race`,
without it, and at `GOMAXPROCS=2`); it needs no wait of its own. What the record held: ids and a step number,
no payload. What stands, as the code says: the mark lasts `EraseMarkLife` (about four and a half minutes), so a
node stalled longer than that after an erase could still store one late record (not tested). Owner: `cli`.

## 2026-11-14 `directory/store/postgres` on a fresh instance: `initdb` found before `postgres` was unpacked

One sighting: pull request 249, run 43629577176 (third attempt), `integration` on an AWS instance
(m8g.2xlarge), the first hour after the heavy jobs went back to AWS. The package failed in 0.035 s
without running a test: the embedded Postgres would not start in four attempts, each with
`initdb: error: program "postgres" is needed by initdb but was not found in the same directory`
under `~/.embedded-postgres-go/bin-17.5.0/bin`. Every other package passed. Inferred, not proven: an
AWS instance is new for each job, so the first packages to start each find no unpacked Postgres and
unpack the archive into that one shared directory at the same moment; this package saw `initdb`
there before `postgres` had been written, and its four attempts were over in a few hundredths of a
second, before the other's unpacking finished. The hyperv runners keep the directory and never unpack.
Owner: `devops` for the job (unpack once before `go test` starts, in a step of its own), `backend`
if the helper should wait for a whole directory instead (`store/integtest`). Rerun for the pull
request's sake; the log is kept at `~/.arbor/devops/flake-logs/pr249-integration-aws.log`.

Second sighting, 15 November, on `main`: run 43718471787 (the merge of pull request 273, test files
only), `integration` job 132825068529 on an AWS instance, the same package, the same four refusals in
0.035 s. It made `main` red beside the Redis failure below. The step that unpacks Postgres once is
still owed by `devops`. Log: `~/.arbor/devops/flake-logs/main-43718471787-integration.log`.

Third sighting, 16 November: pull request 311 (test files in `runtime` only), run 43792304998,
`integration` job 133053357384 on an AWS instance, 02:36 UTC, the same package in 0.015 s, the same
four refusals. Read by `backend` before its rerun. **Fixed** in the job: a step before the suite
runs one test of `store/integtest` alone, which starts a server and so unpacks the archive, then
checks that `postgres`, `initdb` and `pg_ctl` are there; the packages that start together after it
find the directory whole. The helper is unchanged: a machine that runs the integration suite with
an empty `~/.embedded-postgres-go` and no such step (a new workflow, a developer's first run) can
still meet it, and `backend` owns that if it is ever seen. Log:
`~/.arbor/devops/flake-logs/pr311-integration-133053357384.log`.

## 2026-11-14 the console's `web` job: vitest's "Timeout calling onTaskUpdate" with every test passing

One sighting: pull request 249 (nothing under `web/`), run 43629577176, job `web` (132565435559) on
hyperv-i9-4 at 19:47 UTC. All 127 files and 1675 tests passed and the job failed on one unhandled
error, `[vitest-worker]: Timeout calling "onTaskUpdate"`: a worker's report to vitest's main process
was not answered in time. The host was carrying the light jobs of five rerun pull requests at once
then (four runners on one machine of 16 cores), and the run's environment time summed to 339 s for
88 s of wall time. No test measured anything; the timeout is vitest's own between its processes.
Owner: `ui`, if it shows again: fewer workers on CI, or vitest's own setting for that timeout, are
the two places to look. Rerun once the run finished, for the pull request's sake, not as a verdict.

Seen again 2026-11-21 on pull requests 514 (run 44877512536, job 136765459725, hyperv-i9-2) and 519
(job 136772051940, hyperv-i9-1), each on a host carrying `main`'s full run. Cause: vitest's default
pool is one worker per core less one, fifteen jsdom workers on a 16-core runner that shares its host
with the Go suite under `-race`. They starved one another: in 514's run `Activity.test.tsx`, about
3 s alone, took 79 s and `Ledger.test.tsx` 71 s, and a worker's `onTaskUpdate` went unanswered past
vitest's fixed 60 s (birpc's default; vitest 3 has no setting for it). Fix (`ui`): `web/vite.config.ts`
runs four workers when `CI` is set; the whole suite takes 27 s that way on the M5.

Two more that day, both on runs that started before the fix merged at 07:48 UTC: pull request 536 (run
44881193887, job 136776725690, hyperv-i9-2, 07:45) and 534 (run 44881241402, job 136776945059, started 07:39).

## 2026-11-14 `TestTheConsoleViewsThroughANode` (root): an `unpriced` warning where none was expected

One sighting: pull request 248 (a change of documents only), run 43629226289, `go (all)` on
hyperv-i9-2: `console_session_test.go:136`, the attention view's items expected empty and one
`unpriced` item held (`scripted-1`, app `inbox`, count 1). The times are the arbortest clock's, which
starts at the wall clock's second (`arbortest.New`), six hours apart by the item's window.

The test's. The scripted model has no price, so its one call counts on `arbor.llm.unpriced`, but the
view reads the metric store, and that is filled only when the node's reflect loop samples, on a real
two second timer (`runtime/reflect.go`; `WithTimers` covers the root's waits, not the runtime's). A
run under two seconds read the view before any sample and passed; this one took 2.55 s and read after
the tick. Forced by sampling before the read (`reflectNow`): the test then fails every time.
**Fix**: the test gives the node a pricer, so no call is unpriced whenever the sample comes, and it
samples before the read so the check no longer depends on the timer. Owner: `cli` (the console's
views). **Fixed** by pull request 333. The log is kept at `~/.arbor/devops/flake-logs/pr248-go-all.log`.

## 2026-11-14 `TestWakePathOrderingsOnPostgres` (runtime): a failed setup that hung in its own cleanup

The nightly of 14 November (run 43585827088) lost `shuffled (integration)` on hyperv-i9-4 after 2h52m:
"test timed out after 2h50m0s", package `runtime`, shuffle seed 1794652513140813895. It was not a slow
run. Eleven subtests of `TestWakePathOrderingsOnPostgres` stuck within about three minutes of the
package's start and sat for 167 minutes, all with one stack: `require.NoError` at
`runtime/wakestores_integration_test.go:425` (`newPGRelay`), then the test's cleanup, `pgxpool`'s `Close`,
puddle's `Close` in `sync.WaitGroup.Wait`. No goroutine of product code was blocked and no data race
was reported.

The setup acquires its eight connections up front into a local slice and releases them after the loop.
When one `Acquire` fails, `require` ends the test with the earlier connections still held, and the
registered `pool.Close` waits for them to come back, which they never do. So the first error became a
hang until the package's timeout, and its text never reached the log. Eleven subtests failing together
so early points at the embedded Postgres refusing connections (its limit, or the host's load under
`-race` at `-count=3`); that is inferred, the log cannot say.

Owner: `backend` (the wake path's tests). The fix is the test's: release what was acquired on the
failing path (a cleanup registered per connection, after `pool.Close`'s, so it runs first), and a
deadline on the setup's context; the error's text then says what Postgres answered. Not rerun. Seen
again the same evening on a pull request (247, run 43627331742, `integration` on hyperv-i9-2, cut at
the 20-minute test timeout). Fixed by `backend` in pull request 252, test code only: the connections
are given back on every path, the setup has a 90-second guard, and at most six relays are open at once
against Postgres's 100 connections. The
job's log is kept at `~/.arbor/devops/flake-logs/nightly-43585827088-shuffled-integration.log`.

## 2026-11-14 `TestWakeResidentsSaysWhy` (runtime): the lost watch's wake is missing from the events

- **Seen**: pull request 199 (`usecase` and documents only), run 43574039170, attempt 1, `go (rest)` under `-race`,
  job 132384321854: `wakevisible_test.go:504`, `require.Len(t, wakes, 3)` has 2. 0.00 s. Read by `cli` and devops
  before the rerun; the log is kept.
- **Sequence**: the test asks for a wake twice, drops the watches, fires the poll tick (a wake for the lost watch),
  then fires the reopen (a wake for the watch back). The events it found: `asked`, count 2, at 12:00:00 on the
  test's clock, and `watch_restored`, count 1, at 12:00:01.5. The `watch_lost` wake of the tick at 12:00:01 is
  absent. The node's log has both watches lost with `retry_in=1s` and restored with `attempts=1 down_for=1s`.
- **Cause**: the test, shown by forcing the order (`backend`, 2026-11-14; the product unchanged): the second of
  the three readings. The test fired the poll tick and then the reopen without waiting between them, so both could
  be ready in the dispatcher's `select` at once, and Go takes one at random. When it takes the reopen first, the
  watch is back and the node wakes its residents for `watch_restored`; the tick, handled after, finds no watch
  down and makes no `watch_lost` wake. That is what the design says (`docs/wake-path.md`, e14 and W13: a wake for
  each tick taken while the watch is down, and one at its return); the residents were woken at the return. Not the
  other two: the poll's timer is armed before the dispatcher starts, and the events' coalescing key includes the
  cause. Holding the dispatcher until both had fired failed 97 of 200 (the coin's other side passes); under load
  alone 1 of 2,100, identical to CI.
- **Fix**: the test waits for the dispatcher to have taken the tick (its next tick armed) before it fires the
  reopen. No other test asserts `watch_lost`; `TestLostWatchAnIdleResidentIsReachedWithinAPollInterval` already
  waits for the tick's effect.

## 2026-11-14 `TestAStoreClosedUnderARunningNodeBeforeTheMargin` (runtime): no renewal was made before the turn ended

- **Seen**: pull request 195 (workflow files only), run 43568036842, attempt 1, `integration` (no `-race`) on an AWS
  runner alone on its machine: `closed_store_test.go:247` from `:209`, `assert.Positive(t, after["RenewLeases"])`,
  "0" is not positive. 0.07 s, so not load. Read, sent to tsar and `backend`, then rerun; the log is kept.
- **Sequence**, from the test's own count: `calls on the closed store over 60 ticks: map[ClaimDue:60 CommitStep:2
  ReleaseLease:1 StreamBacklog:6 Sweep:6]`. Everything else is as the test asserts: sixty polls, the step's commit
  and its crash marker, one release, six sweeps. No `RenewLeases` call was made at all. The step is released after
  15 ticks and the renewal is due at tick 10 (`LeaseTTL/3`), but it re-arms on its own goroutine, as the test's
  comment says; here the fifteen ticks and the turn's end were over before that goroutine ran once, and after the
  turn ended there was no lease left to renew.
- **Cause**: the test, shown by forcing the order (`backend`, 2026-11-14; the product unchanged). The reading above
  is right but for one step: the renewal's goroutine did re-arm in time at tick 10 (the harness has waited for that
  since pull request 43). What came late was the call after the re-arm: the renewal loop arms its next timer before
  it makes its call, so the test's `tick`, which waits for each loop to re-arm, says nothing of the call. With that
  goroutine paused between the two, the test ran ticks 11 to 15 and released the step; the turn's commit and crash
  marker failed, the turn ended, and the late renewal found no resident and called nothing. Holding the goroutine
  there failed 21 of 21 with exactly these counts; load alone never did (0 of 2,100). No lease lapsed under a live
  turn: when the renewal ran nothing was held. The entry of 2026-11-12 below (pull requests 29 and 40) is the same
  failure; pull request 43 cured only the late re-arm.
- **Fix**: the test waits for the renewals of the periods the turn held (the node's `renewed` hook, which fires
  when a renewal tick's call is done) before it releases the step. The `Positive` stays: no other assertion says a
  renewal is attempted against the closed store while the turn holds the lease.
  `TestAStoreClosedUnderARunningNode` cannot fail this way (its resident leaves only by the lapse rule, which runs
  after the call on the same goroutine).

## 2026-11-14 `TestAResumedCutTurnThatCrashesCarriesTheUnparkWithItsMarker` (runtime): the node retried the crash before the test stopped it crashing

- **Seen**: pull request 166 (a change to `web/` only), run 43531201621, attempt 1, `go (rest)` under `-race` on an
  AWS runner (loa-ci-i-01c191cfc7a4f9463, 8 cores; least available memory 10,322 MB of 15,665, no swap, alone on its
  machine): `cut_test.go:128`, expected `turnExit{Final:true, Parked:false, Reason:""}`, got
  `turnExit{Final:false, Parked:false, Reason:"crash"}`. Rerun before it was read; the first attempt's log is kept.
  Twice before, hidden in the nightly's shuffled suites while that workflow reported green over failures: 2026-10-18
  (run 39110152399, integration) and 2026-11-02 (run 41435621855, unit). Not load: 0.01 s, an idle machine.
- **Sequence**, from the test's own log: the cut turn (epoch 2), the resumed turn that crashes as scripted (epoch 3,
  `turn crashed … policy=retry`, the marker consuming the unpark), then a **second** crash (epoch 4, `resume=2`),
  and only then the final turn (epoch 5). The test sets `startFail`, kicks, receives the crash, makes its
  assertions on the marker, and only then clears `startFail` and kicks again. The node does not wait for that
  second kick: a crashed turn under `retry` is due again by itself. When the retry starts before the test has
  cleared `startFail`, it crashes too, and the next thing on `turnEnds` is that second crash where the test expects
  the final turn. The product did what its policy says; no turn ended parked or wrong.
- **Seen again, another shape**: pull request 184 (`usecase` and documents only), run 43561532610, attempt 1,
  `go (rest)`, job 132346121349: `cut_test.go:127`, "timed out waiting for step" (`cli` read it; the log is kept).
  Every line falls within 4 ms: the cut turn, the resumed turn that crashes with its step committed, "agent
  unparked; the turn a stop cut resumes", a second turn that starts and crashes, its step committed; then nothing
  for the full 10 s until the test gives up. So this time the second crash came as above, but no turn started
  after it. Whether the test waited on a step that had already been committed, or the node owed a retry it never
  started, the log does not say; the second would be the product's and not the test's, and it is `backend`'s to
  decide which. Rerun after it was read.
- **Cause**: the test, shown by forcing the order (`backend`, 2026-11-13; both shapes reproduced exactly, the
  product unchanged). The unpark has two claimers: its own work notice and the test's first kick. Usually the kick
  claims the resumed turn (epoch 3). When the notice claims it first, epoch 3 crashes and releases its lease, and the
  kick then finds a running actor with an unfinished turn and no lease, which a poll's claim takes: epoch 4, started
  while the behavior still fails, crashes too. The node did not retry by itself (the reading above is wrong there: in
  this harness the poll is a timer on the injected clock the test never fires, and a crash schedules no retry
  message and no backoff; on a real node the poll, a second apart, resumes it: `docs/wake-path.md`, row T/e10 and
  W15). The two shapes differ only in when the test's second kick lands: after epoch 4 released, it claims epoch 5,
  which ends final, but epoch 4's crash is read first (shape one); while epoch 4 still holds its lease, it claims
  nothing, and nothing polls again (shape two). The actor after the second crash: epoch 4, running, no holder,
  one failed turn, nothing due, its newest step the unfinished crash marker, the unpark consumed by epoch 3's.
  Not reproduced by load alone (0 of about 9,200 runs); that on CI the notice took epoch 3 is inferred, the logs
  not naming the claimer.
- **Fix**: the test drops the unpark's notice (`DropWorkNotices(1)`), so its kick is the only claimer, as
  `commit_refusal_test.go` already does. `TestAStopCutsTheTurnAndTheUnparkResumesIt` has the same two claimers and
  is unharmed: its resumed turn ends final. The explorer has no ordering for an unpark carried across a crash: a
  row in `docs/tasks.md`.

## 2026-11-13 `TestTheSweepersReadSeeksOnlyTheUndeliveredRows` (store/postgres, since 2026-11-14 store/postgres/plans): not a flake, the product's plan differs under autovacuum of `agent`

- **Seen**: CI run 43516399289 (2026-11-13), integration: the kept plan's page step read the outbox by
  `outbox_unpumped_agent_pos_idx` (no statistics) and `outbox_unpumped_idx` (after `ANALYZE`) under a hash join and a
  Sort, where the test asserts `outbox_unpumped_pos_idx`. Passed 20 of 20 locally at the default naptime.
- **Sequence**: autovacuum reached the test's `agent` table during its seed (the test turned it off on the outbox
  alone), so `agent` ended at 6 pages instead of 8, and with its sequential scan that much cheaper the planner kept
  another plan, one that reads and sorts every undelivered row. The test's check of statistics read `outbox_event`
  alone, so it did not see that `agent` and `session` had been analyzed. Shown by a `VACUUM agent` at session 91 of
  the seed, which reproduces CI's plans cost for cost, and by `autovacuum_naptime = 1s`.
- **Cause**: the product's plan depends on the `agent` table's size by about two cost units; on a node the flipped
  plan costs 1.28 to 1.30 s a sweep at 50,000 undelivered rows against 49 to 59 ms (`docs/tasks.md`, the P1 row on the
  sweeper's kept plan and the agent table's size; `docs/read-write.md` §4.6). **Done** (tests only): every plan test
  of `store/postgres` holds autovacuum off on every table from before the first row (`newPlanPool`) and asserts, when
  each plan is made, that autovacuum is off and the statistics are none on any table or the test's own `ANALYZE` on
  every table (`assertPlanSteady`, `store/plantest/planstate.go`). Under `autovacuum_naptime = 1s` the test
  then passed 10 of 10, with no automatic vacuum or analyze of the test's tables. That steadies the test; the
  statement is still open, in the P1 row.

## 2026-11-09 `TestStressConcurrent` (stress (postgres)): a live server's directory removed from outside, cause unknown

- **Seen**: the nightly stress run of 9 November (run 42610896185, job `stress (postgres)`, runner mac-m5-5), seed
  2076600164: `could not create directory "base/53019": No such file or directory` (SQLSTATE 58P01) at a test
  database's create, then `could not open file "global/pg_filenode.map"` at its drop. Found on 13 November.
- **Sequence**: the embedded server was running and its data directory, under the shared system temp
  (`arbor-pg-<digits>`), was gone underneath it. Recorded as a live server's directory removed from outside the
  repository, cause unknown, once in forty nightly runs.
- **Ruled out**: the harness itself (at that commit, e3cb2907, a process removed only its own runtime directory, at
  its stop); the orphan reaper (it did not exist until 2026-11-12); a full disk (the error is ENOENT, not ENOSPC);
  pull request 133's retry (it covers a server that fails to start, not one whose directory goes while it runs).
- **Done**: the runner's own temp. Several runners on one host share one user and one `/tmp`, so whatever cleans one
  of them can reach another's files there; `StartPostgres` now makes the runtime directory under `RUNNER_TEMP` when
  it names a directory, the system temp otherwise (`runtimeRoot`). The reaper removes a stopped orphan's directory
  when it sits directly in the system temp, this process's root, or any runner's `_work/_temp`, so a job on another
  runner still cleans it up, and a directory the runner has already emptied is not a failure. The server's unix socket
  stays at the binaries' default, `/tmp`, so the longer root does not touch its path length. If it recurs under
  `RUNNER_TEMP`, the cause is on the host, not shared temp.
- **Closed 2026-11-16** as mitigated, on the coordinator's word (the runtime directory under the runner's own temp).
  Reopen on a sighting under `RUNNER_TEMP`.

## 2026-11-13 embedded Postgres "could not bind IPv4 address": a port found free, then taken

- **Seen**: pull request 132's integration job (run 43470636803, on an AWS runner), a change to a workflow file
  only: "FAIL github.com/loaapp/arbor/runtime 1.618s" with no test run. The server's log: "could not bind IPv4
  address "127.0.0.1": Address already in use … Is another postmaster already running on port 41749? … pg_ctl:
  could not start server".
- **Sequence**: every package's TestMain starts its own embedded Postgres on a port found by binding `:0` and
  closing it. Many packages start at once; between the answer and the server's bind something else took the port.
- **Cause**: the test tooling (store/integtest), the same pattern as `TestDevWatchProxiesTheConsoleToTheViteServer`
  below: a port found free is free only until it is used. **Fix**: `StartPostgres` tries a start that fails again
  on another port, four times in all, and says each retry; two integration tests hold a port and prove it.
- Also from loaapp/workspace that day, the same family as the lease tests (an act before the effect):
  `TestACommandIsKilledAtTheTimeItWasGiven` (its run 43396928720) fired a kill before the command had printed;
  fixed there by waiting for the line (its pull request 65).

## 2026-11-13 loaapp/workspace `TestAStopAnswersHeldCallsAndEndsTheProcesses`: not a flake, a stop that closed on a spent context

- **Seen**: loaapp/workspace's `main` at 6074e14 (the merge of its pull request 49), run 43377033563, after the
  pull request's own run had passed: "the workspace's processes ended with the daemon: {Running:true Unknown:false
  Reason:}", in 11.36 s.
- **Sequence**: the daemon's stop waited up to ten seconds for calls in flight, then closed the engine with what
  was left of the same context. On that run the wait took its whole bound, so the engine's close began on a
  context already done: it killed the workspace's processes and returned before each was recorded as ended. The
  processes were dead and the state said running.
- **Cause**: the product (the workspace daemon). **Fix**: loaapp/workspace pull request 51: the daemon's close
  takes a bound of its own. `TestACloseWithASpentContextStillRecordsTheProcessesEnded` closes on a cancelled
  context and fails without the fix with that same message.
- **Not explained**: why that one stop's wait for calls took its whole bound, when a held call answers at a stop
  and in every other run did so in a moment. Not reproduced. A stop that uses its whole bound now says so in the
  daemon's log; if this test takes ten seconds again, the run goes to the workspace session.

## 2026-11-12 loaapp/workspace `TestTooManyProcessesAreRefusedWithWhatRuns` (toolset): not a flake, the engine gave two commands one id

- **Seen**: first on the development Mac, one full `go test -race ./...` on the branch that became
  loaapp/workspace's pull request 44: "3 processes are running, not 4", after a 20-second guard; three further runs
  were clean. Then on a runner, on a documents-only branch (loaapp/workspace run 43375065580), with the diagnostics
  added after the first sighting.
- **Sequence**: the test starts four background `sleep 60` commands and four commands that wait on a file, then
  expects the four sleeps still running once the others end. On the runner the diagnostics showed two rows for
  four commands started at once, with nineteen processes on the machine.
- **Cause**: the product (the workspace engine). A process's id was read from the rows there were and then taken
  by making a row, with nothing holding the two together, so two commands started at the same moment were given
  the same id and the second ran with no row of its own. The first guess, the Mac's per-user process limit, was
  wrong: the process count printed at the recurrence ruled it out.
- **Fix**: loaapp/workspace pull request 48: one adoption at a time takes an id, and a row not made is an error.
  A new test, `TestCommandsStartedAtOnceEachGetAProcess`, starts eight commands at once six times over and fails
  every time without the fix; the original test then passed fifteen times over.
- What found it was the test printing what it saw when the count was wrong; "seen once, not reproduced" with
  diagnostics waiting is a better state to leave a test in than a rerun.

## 2026-11-13 `TestATailNeverReadsTheStreamsExpiry` (httpapi): an exact count taken before the effect

- **Seen**: pull request 96, which touches only `web/` (run 43361005591, job 131674244925, go (rest)):
  tail_events_test.go:292, "expected: 3, actual: 2; and each tail's one look of the period", after 0.06 s. The test
  was new that day, with pull request 94.
- **Sequence**: a connected tail looks at its stream at most once every five seconds, before a read. The test moved
  the clock, sent an entry to two tails and, once each had its frame, asserted exactly three StreamInfo calls (the
  open's one and one look per tail). A reader already inside its blocking read when the clock moved makes its look
  only before the read after, so whether the look had been made when the frame arrived depended on where the
  reader's goroutine was. On the runner one tail had not looked.
- **Cause**: the test. **Fix**: pull request 98 (backend): it asserts the bound the code promises (at least the
  open's one, at most one look per tail); the exact parts stay exact (no tail reads the expiry; an open without a
  cursor makes no StreamInfo call, with one exactly one). 300 runs under -race pass, which proves little for a race
  of this kind; the reasoning is the proof.

## 2026-11-13 `TestAWatchThatEndsLeavesThePoll` (runtime): a post in the moment before the store closed the watch

- **Seen**: pull request 85's integration job (run 43349008392, job 131635227251), runtime/store_fault_test.go:409;
  not from that pull request. The node's log is the tell: "store watch lost", then "turn start", with no "watch
  restored" and no poll.
- **Sequence**: the test opens the work watch under a done context, waits for that store call to return, posts, and
  asserts no notice reached the node. The memory store ends such a watch from a goroutine of its own a moment after
  returning the channel, and until then the watcher is registered; the post landed in that moment, its notice was
  buffered and heard before the close, and its linger claimed the actor.
- **Cause**: the test, which took the store call's return for the watch's end. Not reproduced in 6,000 local runs.
  **Fix**: pull request 92 (backend): the test waits for the node to have seen the watch end before it posts.

## 2026-11-09 `TestStressTwoNodes/seed1` (runtime): seen once on a retired runner, not reproduced

- **Seen**: the mutation sweep of 9 November (42599826348, sweep (shard 2), runner mac-m5-4), in the baseline of
  domain/step.go, on unmutated code: stress_test.go:890, "level 2: the nodes did not come to rest; root-733
  (closing, lease "node-a") has 8 due; root-733's turn is unfinished at epoch 7 step 1 (lease "node-a")", after
  0.01 s. Found on 13 November while reading why the sweep had never passed on its schedule.
- **Sequence**: unknown. The same host ran out of disk sixteen minutes later ("no space left on device" in every
  later baseline), and `main` then was before the lapsed-lease rule and the watches' fix (pull requests 59, 73, 75).
- **Cause**: undecided between the two. Not reproduced on `main` of 2026-11-13:
  `ARBOR_STRESS_SEEDS=400 go test -race -count=1 -run 'TestStressTwoNodes$' ./runtime/` passes, seed 1 among them.
  **Fix**: none. If a sweep's baseline fails this way again on a healthy runner, it is real: the seed and the whole
  message go to the runtime's owner.
- No second sighting: the sweep of 2026-11-13 on the hyperv runners (43344988613) ran every baseline, this one
  among them, and all passed.
- **Cause, decided 2026-11-15** (`backend`): the test's driver, not the disk and not the kernel. `e1e34aad`, six
  and a half hours after this run, fixed exactly this message: the driver's `settle` returned before the nodes'
  goroutines had been scheduled, so its quiesce ran its rounds and checked ahead of them ("the end found actors
  closing with due work under node-a's lease"). The run was at `96ddac6`, before that fix; the disk filled sixteen
  minutes later, a separate event. `docs/2026-11-15-report-stress-seeds-and-races.md`.

## 2026-11-13 `TestAMaxRetriesParkKeepsAHeldCallsAnswer` (runtime): the unpark pattern, a third time

- **Seen**: `main`'s run for pull request 82's merge (43342357918, go (rest)): held_park_test.go:104, "timed out
  waiting for the unpark turn". The node's log: turn start, agent parked, step committed, hibernated, then nothing
  for ten seconds.
- **Sequence**: the test, new with pull request 82, posted the unpark on seeing the park's turn end, with the parked
  resident still on its way out; the notice was heard by nobody and under the harness's fake timers no poll came.
- **Cause**: the test's order. Reproduced on the original with `go test -race -cpu 1,2 -count=400`: 6 failures.
  **Fix**: pull request 86: both tests of runtime/held_park_test.go wait for the hibernation before the unpark, as
  budget_test.go does. No assertion changed.
- This is the third test to meet the pattern (see `TestAnOperatorsUnparkTellsTheNode` below).

## 2026-11-13 three runtime lease tests that asserted before the effect (main red at 69cf519a)

- **Seen**: `main`'s run for pull request 75's merge (43334278453), go (rest) and integration, package runtime. It
  was read at first as two changes green alone and red together; it was not, and not the rule 75 changed: three
  tests, each failing only on a loaded runner. **Fix**: pull request 81.
- `TestRenewErrorKeepsTheTurnRunning` (lease_fault_test.go:97): the test moved the clock as soon as its spy saw the
  failed renewal's store call; the renewal's log line comes after the call, and the clock's move fired the call's
  deadline in between, so the failure was logged "renew leases ran past its deadline" and the line the test looks
  for was absent. It now waits for the renewal to have run whole.
- `TestAResidentBetweenTurnsIsGivenUpAtTheMargin/held_by_policy`: read the resident's phase while the post's notice
  could still be on its way, which has a held resident ask again for a moment. The post now raises no notice.
- `TestARehostStillWaitingIsNotRenewed` (expected 3 renewals, got 4; "node did not stop"): did not wait for the
  dispatcher to route a notice; routed late, it started a linger that took the actor back for node a. Found
  independently by an audit that forced the order.
- Also fixed there, by the same audit: `TestRenewalFollowsActivityAndAStalledLeaseExpiresByTTL`.

## 2026-11-12 `TestStallLeaseExpiresAndAnotherNodeReclaims` (runtime): the node's own poll raced the test's claim

- **Seen**: `main`'s run for pull request 71's merge (43324319115, go (rest), attempt 1): watchdog_test.go:226.
- **Sequence**: the test fires every due timer to trip the watchdog, which also fires node a's poll tick; on a
  loaded runner the dispatcher ran that poll after the test had set the clock past the lease, the poll found the
  lease expired and reclaimed the actor for node a, and the test's claim for node b was refused.
- **Cause**: the test: an unsynchronised goroutine against the injected clock, not a wall-clock wait. Confirmed by
  forcing the poll; 6,000 local runs under -race never hit it. **Fix**: pull request 72: node a is stopped before
  the clock moves.

## 2026-11-12 `TestDevWatchProxiesTheConsoleToTheViteServer` (cli): a port found free, then reused

- **Seen**: `main`'s run for pull request 46's merge (43276973711, integration): devconfig_test.go:266, "listen
  127.0.0.1:36709: bind: address already in use".
- **Sequence** (read from the code, not reproduced): the test's helper binds `:0` and closes it, so its port is in
  the kernel's ephemeral range, and the test reuses that number for three separate runs of `dev watch --once`. The
  command closes its listener before it returns. Between two runs a neighbour's `:0` listener was handed the port
  just freed.
- **Cause**: the test's helper. **Fix**: pull request 60: the helper chooses from below the ephemeral range, from a
  base that differs per process.

## 2026-11-12 loaapp/workspace: a test that hung to the package's timeout, and the fault behind it

- **Seen**: loaapp/workspace pull request 4 (a CI-only change), run 43282744844: "panic: test timed out after
  10m0s", `TestASilentCallIsKeptAliveAndThenAnswered`. Its main had passed minutes before.
- **Sequence**: the keep-alive wrapper wrote its comment line on the response before the SDK had read the request's
  body. On HTTP/1 the body is gone once the response has begun, so the SDK's read failed and it answered 400; the
  wrapper had already opened an event stream and drops an answer in another form, so the handler returned with
  nothing sent. The test then sent its second tick to a goroutine that had ended, and blocked. It needs the first
  tick to beat the SDK to the body: a loaded runner gives that, an idle laptop does not.
- **Cause**: the code, found by a flake, and a test with no guard. Reproduced: twelve copies at once, nine hung.
  **Fix**: loaapp/workspace pull request 6: the wrapper reads the body whole before its ticker starts; a new test
  reproduces the fault with no timing; the old test fails in seconds saying what it waited for.

## 2026-11-12 and 13: more that was not a test

- **Spot interruptions**, more of them: pull request 46's integration job (17:57 UTC on the 12th) and pull request
  61's go (root-1) (19:17) among them; seven counted in the runners' first day. Each was rerun.
- **Release red on `main` from 19:21 to 20:27 UTC on the 12th**: a workflow change (pull request 62) ran a local
  action in the release job with no checkout on runs that had nothing to release. Fixed by pull request 67. No
  release was lost.
- **Orphaned embedded Postgres servers** on the development machine: nine from 8 and 9 November were found on the
  12th and stopped by process id. A test that panics before its cleanup leaves one.
- **Mutation, the weekly sweep, failed its three scheduled runs of 26 October, 2 and 9 November**, on the Mac's
  runners, which no longer exist. Closed 2026-11-16, read from what the runs still hold (their logs are gone): three
  runs, three causes, none a mutant's and none a defect of the sweep's own steps.
  - 26 October (40289898655): every shard's `sweep` step passed, and every job failed in its upload: "Artifact
    storage quota has been hit". The organization's artifact storage was full.
  - 2 November (41424584188): shard 2's runner "lost communication with the server" after 73 minutes; the other
    five shards never got a runner and were cancelled by GitHub after a day in the queue.
  - 9 November (42599826348): one host ran all six shards, a baseline failed on unmutated code in shard 2 (the
    `TestStressTwoNodes/seed1` entry above, since decided), and the host then ran out of disk ("no space left on
    device" in every later baseline).
  - Since then: the uploads cannot fail a job (`continue-on-error`), the artifacts live a day or a month and not
    ninety days, the runners are hosts of their own, the sweep of 13 November on them (43344988613) ran every
    baseline green, and the one of 15 November failed on a test's race that its own entry above records.
  - What a next failure already captures, so nothing more is owed: a failed baseline prints its failing tests and
    their messages before its tail (`mutation/run.sh`, pull request 312), and the pool action prints the runner,
    its memory and its swap at the job's start and end. A sweep that fails with neither a test named nor a host
    fault in those lines is new, and goes here with its first attempt's log.

## 2026-11-12 the night's hosts: what failed jobs without a test being wrong

So that nobody chases these as flakes. Times are UTC.

- **The hyperv VM ran out of memory at 01:51, 03:50 and 07:01.** Its memory floated between 4 and 24 GB; the
  hypervisor shrank it to about 2.7 GB when idle and could not grow it fast enough when several jobs started. Each
  kill stopped a whole runner service: `make web` exiting 137 ("The runner has received a shutdown signal"), vitest
  tests timing out at 20 s, runners offline afterwards. Jobs that died on `hyperv-i9-*` near those times were the
  host's: the builds of pull requests 38, 40 and 42, the web job of 39, and the half hour after 01:52 when all four
  runners were offline. Fixed on the host the next day: each runner service restarts itself, a memory floor, a
  larger disk, a guard that trims the Go build cache by disk use.
- **Spot interruptions on the AWS runners**, four that night: a job ends with no log ("BlobNotFound") and "The
  self-hosted runner lost communication with the server". The instance's state reason is
  `Server.SpotInstanceTermination`. Integration on pull request 19 (twice), a go shard on 19, integration on 41.
  Rerun.
- **Jobs that waited an hour or more for an AWS runner, and two that waited five.** The account's first night: 32
  vCPU of spot and 32 on demand. On top of the limit, four defects in how the launcher was set up, each fixed in
  `loaapp/loa-ci`: a job that could not get an instance was not retried; the retry then ran out after thirty
  minutes; the scale-up function timed out between launching an instance and giving it its runner, leaving
  instances that held capacity and served nothing; and a ceiling of ten runners at once, for runs of ten jobs,
  handed two jobs of pull request 34 back to a queue from which they were never taken (08:36 to 13:46, requeued by
  hand).
- **Runs on `main` that are missing.** Before each push to `main` had a run of its own, three merges lost theirs
  (pull requests 13, 10 and 20). Afterwards, between 03:20 and 06:57, the older waiting runs on `main` were
  cancelled by hand and the newest kept, several times, because each stood in front of the pull requests for the
  same few instances; the newest run covers the merges before it. `main` was green at 682eeadd, 0d2aa658 and
  fecc770a, red once at e8753142 (the next entry), green again after.
- **A six-second failed `go` check on a cancelled attempt** is the summarising check reporting that its shards did
  not pass because the run was cancelled. It is not a result.

## 2026-11-12 `TestActivityLifecycleIsToldInWords` (root): the children's closes before the reply

- **Seen**: loaapp/arbor pull request 84, run 43343508690, integration, attempt 1: activity_view_test.go:1452,
  `require.Len(t, closes, 1)`, no activity of front's that read only its children's closes.
- **Sequence**: front spawns r1, r2 and r3 and joins them in one response; the researchers close on their report.
  A researcher's close is a turn of its own, woken by the terminate its report step sends itself, after the
  300 ms debounce of the wake policy (a real timer); front's turn that takes the reports waits the same debounce
  from the first report. On a quiet machine front takes the reports first, replies, and reads the closes after, as
  a bookkeeping activity of their own. On the loaded runner all three researchers had closed before front's turn
  was claimed, so its batch held the three reports and the three closes, told in the activity that replied
  ("Heard r1 closed", …), and there was no activity of closes alone. Reproduced locally on the old test: 1 of 480
  (twelve copies at once, `GOMAXPROCS=1`, under race).
- **Cause**: the test, which asserted one order of two races the node is right to run either way.
- **Fix**: each order has its own test, sharing what holds in both (`lifecycleToldInWords`).
  `TestActivityLifecycleClosesHeardBeforeTheReplyAreToldThere` forces the runner's order: front spawns, then asks
  for its join in a second model call; the researchers' model calls wait until front is inside that call, and the
  call waits until the ledger holds the three closes, so the reports and the closes are all in front's inbox
  before the turn that reads them is claimed. It asserts the closes are told in the activity that replied and that
  no activity of front's begins with a close. `TestActivityLifecycleIsToldInWords` kept the quiet machine's order
  and the `team-closed` fixture, whose shape is that order's, unforced: the close turn makes no model call and is
  claimed after the wake policy's real-timer linger, so no responder sits between a researcher's report and its
  close.
- **Seen again, 2026-11-14, turning `main` red**: run 43571245494, attempt 1, integration, at the merge of pull
  request 195 (workflow files only): activity_view_test.go:1598, the same `require.Len(t, closes, 1)`. The test's
  printout: front's second activity heard the three reports and the three closes at step 16 and then replied; the
  researchers had closed at steps 11, 13 and 15. Twice in two days on the runners, once of them on `main`.
- **Cause, both sightings**: the quiet-order test asserted that order without forcing it; on a loaded runner the
  researchers' closes landed before front's turn was claimed.
- **Fix (2026-11-14, commit 2111744f)**: `TestActivityLifecycleIsToldInWords` now forces its order with a test
  seam, not a product one: its node runs on a decorator of the memory kernel store (`closeHold`, through
  `arbor.WithStores`) that holds each researcher's closing commit (`Out.Status == closed`) until the test, having
  waited for front's reply in the ledger, opens the gate; it then waits for the three closes and for quiet. No
  assertion changed. Red first: with the gate open and front's join held until the closes landed, the test failed
  exactly as on the runner (closes heard at the reply's step, `require.Len(t, closes, 1)` got 0). Green 30 runs
  under race, 30 at `GOMAXPROCS=1`, and 30 at each of `-cpu 1,2,8`. The committed `team-closed` fixture is the
  forced order's shape.

## 2026-11-12 `TestAStoreClosedUnderARunningNode` (runtime): a tick that waited only for the dispatcher

- **Seen**: `main`'s run for pull request 40's merge (43176702494, integration) and pull request 29 (go (rest)):
  closed_store_test.go:214, no lease renewal counted. On 29 the counts over the window were ClaimDue 60,
  CommitStep 2, ReleaseLease 1, StreamBacklog 6, Sweep 6, RenewLeases 0.
- **Sequence**: the test's tick waited only for the dispatcher's poll, so on a loaded runner the renewal's and the
  sweeper's goroutines had not run before the turn ended. Read from the logs, not reproduced locally.
- **Cause**: the test, new with pull request 40. **Fix**: pull request 43: the tick waits until every loop whose
  timer fired has armed its next. No assertion changed.

## 2026-11-12 `TestAnOperatorsUnparkTellsTheNode` (runtime): a notice spent on a resident on its way out

- **Seen**: pull request 31, go on a hyperv runner: a ten-second hang guard.
- **Sequence**: the test inserted an unpark for a parked actor the moment it saw the park's turn end. The resident
  was still registered and held the lease, so the insert's notice went to that resident's wake channel and the
  kick's claim skipped the leased actor; a parked resident's idle hold is zero, so it hibernated at once without
  reading the channel, and the notice went with it. In production the poll claims the message within one interval;
  in the runtime's harness the timers are fake, so nothing did.
- **Cause**: the test's order, new with pull request 31. Reproduced under load on the old test: 6 of 240.
  **Fix**: the test waits for the hibernate before inserting; 240 of 240 after.
- **Behind it, in the backlog**: a notice that reaches a resident on its way to a zero idle hold is dropped and the
  message waits for the next poll tick. Bounded by the poll interval, and by design today.

## 2026-11-12 `TestSessionLogLinesCarryTheTurnsTrace` (root): a turn's lines read before its span

- **Seen**: `main`'s run for pull request 17's merge (43137075323), go on a hyperv runner with a cold cache.
- **Sequence**: the test waited for the reply in the ledger, then read the session's log lines and its `arbor.turn`
  spans. A span reaches the store when it ends, after the step that carried the reply committed; the read fell
  between the two, so a line's trace had no span yet.
- **Cause**: the test. **Fix**: pull request 37: it waits for the spans of the turns its lines name.

## 2026-11-12 pull request 28's integration job: not a flake

- Every app-building test failed with "Cannot find module '…/sdk/node_modules/typescript/bin/tsc'". The tests'
  temporary copy of the SDK linked only `node_modules/.bin`; the runners' pnpm 10 shim finds its target relative to
  where it is invoked, the developer machine's pnpm 12 shim resolves through the link first. The helper now writes
  its own launcher that calls the checkout's real compiler.

## 2026-11-12 `TestScenariosOnSQLite/OutboxRebuild`, `/SeedCoding`: the harness's own reads starved SQLite's lock

- **Seen**: pull request 14 (run 43119495586, scenario_outbox_test.go:122) and pull request 19 (run 43126030373,
  scenario_coding_test.go:330), go under race: a wait on the ledger timed out with a message accepted for an actor
  and no turn taking it.
- **Sequence**: the actor was still inside its turn when the message arrived, so the poll rightly passed it over.
  The turn was slow to return: after its final commit the runtime writes the session's stream backlog one
  transaction an entry (299 in OutboxRebuild), and `arbortest.WaitLedger` was re-reading the whole ledger every
  10 ms, holding SQLite's single lock about four fifths of the time. Each entry queued behind a read. Unloaded the
  write-out took 3 to 19 s; on a loaded runner it passed the wait's 20 s. In SeedCoding the turn that took a held
  call's answer was waiting on the same lock to commit, so the ledger read "accepted, never processed".
- **Cause**: the test harness. No notice was lost and no lease was held; the first reading of it (a lease held
  over a due message, the 30 s lease) was wrong. Found by tsar's investigation, which reproduced both failure
  lines.
- **Fix**: the waits read the ledger whole only when a cheap read of the session (its row, its actors' rows, its
  ledger head) says it moved, and at least every 25th tick for a condition that reads more than the ledger. On
  OutboxRebuild, SQLite, unloaded: the lock held by the harness's reads during the write-out fell from about 2.5 s
  to about 0.2 s, and the write-out from about 3.3 s to about 0.85 s. 156 loaded runs of the one scenario, and 24
  of the whole suite with pauses injected, did not fail before the fix either, so the measurement is the proof,
  not a hunt. A wait that times out now prints the node's events and each actor's lease and pending messages.
- **Left with the runtime's owner**: the write-out runs in the turn's path with a transaction an entry, and on
  SQLite any heavy reader of a ledger (a console) delays a turn's commit the same way.

## 2026-11-12 01:20 to 01:52 UTC: the hyperv host's disk filled, then the host restarted

- **Seen**: jobs on the hyperv runners failing with `ENOSPC: no space left on device`, `database or disk is full`,
  `link: mapping output file failed`, store contract tests and scenario waits failing oddly, on a dozen pull
  requests; then all four runners offline from about 01:52 to 02:30 with 45 jobs queued.
- **Cause**: 117 GB of Go build cache on a 146 GB disk (each runner builds from its own directory, so the cache
  holds every package once a runner, race and not, for every merge commit; Go drops an entry only after five days
  unused). The offline half hour was not a restart for an update, as first written here: the VM ran out of memory (see the next entry up).
- **Not a flake**: a job that failed or died in that window is the host. It was rerun.
- **Fix**: the cache was cleared on the host, which now trims itself by disk use. CI's jobs can run on the Loa CI
  runners on AWS without that host (`scripts/ci-runners.sh`). If a job fails on a cache file that vanished right
  after a clean-up there, the clean-up is the cause: it should trim entries by age, not wipe.
- **Found on the way**: with one concurrency group for `main`, GitHub replaced a waiting run on `main` with the
  next, so three merges had no run. Each push to `main` is now a group of its own.

## 2026-11-11 The responders that read the newest message: an audit

- **Seen**: not on a runner yet. After the entry below, every responder that uses `LastUserText` or
  `CalledSinceUser` in a test whose agent spawns, has peers or sends was read for the same order.
- **Sequence**: in each, the parent made a model call after a spawn with no join in between, and a quick child's
  report could land first. `cfResponder` (commit_failure_test.go): both researchers report before the join, the join
  meets at once, and the next call, seeing the join after the newest user message, answered "(waiting)" and never
  closed them. `withdrawResponder` (withdraw_e2e_test.go, "join reporter"): the report before the join read as a new
  user message, so it spawned again, and a join met before it was made sets no deadline, which
  `TestAMetJoinTakesNoStepAtItsDeadline` asserts. The campaign's table (e2e_integration_test.go, 13-campaign): the
  innkeeper's report read as the newest message held no "innkeeper", so the table narrated and never joined or
  relayed the line. The front in `terminateNode` (tests/scenarios/scenario_terminate_test.go): the scout's report
  sent the front down the other story's branch (a lookup); no assertion there depended on it.
- **Cause**: the tests' responders. The node did nothing wrong in any of them.
- **Fix**: `cfResponder` closes and answers once a join is in the history and a report anywhere in the request;
  `TestCFResponderClosesWhenTheReportsLandBeforeTheJoin` fails on the old one. `withdrawResponder` spawns and joins
  in one response; `TestWithdrawResponderJoinsInTheResponseThatSpawns` fails on the old one. The campaign's table and
  the terminate front read what was asked off the whole request; both are inline closures, so no test pins their
  order.
- **The order `withdrawResponder` no longer drives** is a behaviour of its own: a join made after every child has
  reported answers at once and sets no deadline. The loop's tests pin it without a second actor:
  `TestAJoinWithNothingToWaitForDoesNotEndTheTurn`, `TestAJoinByNameOnAChildThatReportedCountsItReported` and, for
  a join asked with a timeout, `TestAJoinWithNothingToWaitForSetsNoDeadline` (no wake sent, none withdrawn).
- **Finished** (2026-11-16): every use of the helpers that read the newest item or count calls since it (`LastUserText`,
  `CalledSinceUser`, `Last`, `LastOutput`, the e2e file's `callsSinceUser`; `scripted.Offers` reads the offer, not an
  arrival) was read, in 71 test files: 216 lines, about 100 responder functions. The twenty files read first are
  counted among them; the rest had not been read, `a2a_task_test.go`, `connections_n3_e2e_test.go` and
  `tests/scenarios/scenario_console_test.go` included. Each was read with its app and its flow, not by the pattern.
- **Counts**: about 100 responders read; 1 UNSAFE, cured; about 99 SAFE; 0 UNSURE. The SAFE ones are of five kinds:
  one actor with one sender, a turn at a time (each `Say` waits for the reply or for rest before the next), which is
  most of them; calls whose answer comes back as the call's result (a held call, an approval, a client tool, the
  `ws_` tools of a workspace, which never reports); responders that already read the whole request (`scnCalls`,
  `callCount`, a scan for a join or a report: `team` of the e2e file, the lifecycle test's researchers' gates,
  `scenario_join`, `scenario_replay_timers`); an order the test forces (`web_fixtures_test.go` holds the scout's call
  until the table's fifth turn is final; `report_midturn_test.go` holds the lead's second call on a gate); and an
  agent whose children are silent actors, which never message their parent (`toolretry_effects`, `script_tool_sends`,
  `held_handler_effects`). The ranger of the e2e file can take a crash's batch and the park's batch
  in either order and is tolerant by design: the test reads the first diagnosis after the park.
- **Cured**: `typedModel` of `reply_harness_test.go`, the lead's branch. The helper's report is a user message, and
  the children block the loop puts after the window is a system message, so the newest item of the lead's request
  was never the report: the responder read `scripted.Last(req)` for it and spawned a second helper after every
  report, in a turn of its own as well as between its calls (the second spawn made no second child, and the
  assertions, which read the report's text and the hook's state, did not see it). It now reads whether a report is in
  and whether it spawned off the whole request. `TestTypedModelLeadSpawnsOnceWhateverTheNewestItemIs` hands it each
  order and fails on the old responder; `TestALeadSpawnsOnceWhetherTheReportLandsBeforeItsNextCallOrAfter` forces the
  order with a store that holds the lead's spawn step until the helper's report is committed (`reportHold`) and fails
  on the old responder with two spawns in the lead's request, never by chance. Beside it,
  `heldEffectsModel` of `held_handler_effects_test.go` read `scripted.Last` for a result behind the same children
  block and answered "done: " with nothing after it; it reads `LastOutput` now (`TestHeldEffectsModelReadsTheResultBehindTheChildrenBlock`).
  No assertion of either test changed.
- **A helper** for the family: `arbortest.AnyUserTextContains(req, sub)`, any user message of the request holding
  `sub`; five earlier cures wrote that loop inline, and the next responder that needs it should call this.
- **Not this class, noted**: a responder that counts its own calls (`report_midturn_test.go`) decides from how many times it was asked, not from the newest message; it is safe while the
  count is of one actor's calls.
- **Fixed** by pull request 350.

## 2026-11-11 `TestActivityAJoinThatTimedOutNamesTheMissing`: a report landed before the join

- **Seen**: pull request 8 (web and docs only), integration job, root package: `expected "timed_out", actual
  "reported"`.
- **Sequence**: front spawns `quiet` and `loud` in one response. On the loaded runner `loud` ran and reported before
  front's second model call. The test's responder (`teamResponder`) took the report for the newest user message,
  found no "silent" in it and no spawn since it, and answered the other scenario: three researchers and their join,
  which all reported.
- **Cause**: the test's responder, which depended on the order of two concurrent actors. The node did nothing wrong:
  a report may land between two steps of its parent's turn.
- **Fix**: the responder reads what was asked and what was spawned off the whole request.
  `TestTeamResponderJoinsAfterAReportLandsFirst` hands it the runner's order and fails on the old responder every
  time.

## 2026-11-11 `TestConnectionsN3PeopleThroughTheirWorkers`, `TestAScheduleFiresAPostThatOpensASession`: the sweeper after a day's advance

- **Seen**: pull requests 3 and 4, go job, root package: `conflict.session_closing`.
- **Sequence**: the test advances the clock 24 hours, past the 6-hour default lifetime of its roots. The node's
  sweeper runs on a real ten-second timer; when a tick landed between the advance and the next message, every root
  was closing.
- **Cause**: the tests.
- **Fix** (pull request 9, `d8c66a70`): each test gives its app a 30-day lifetime and calls the sweep itself after
  the advance, so every run takes the order that used to fail.

## 2026-11-11 `TestTheReferenceEdgeConforms`: the Uplink reference edge's suite on the runners

- **Seen**: four runs on `main` in an hour, go and integration: subtests timing out at 30 s
  (`GoawayDrainsThenCloses`, `Close1001Handled`, …), then `TwoFleets` alone.
- **Sequence and cause**: the hand-written WebSocket implementation under load; then, with the library in, the
  fleet check failed the reference edge at once on a 4409 that it allowed a remote edge ten times (the close
  handshake is answered before the edge's reader returns, so the fleet is still counted for a moment).
- **Fix**: `d855555d` (the WebSocket is `github.com/coder/websocket`) and `dbfaa9c4` (the fleet check retries a 4409
  until its time ends, against any edge).

## 2026-11 `SeedDebounce` (seed 24): a resident held its lease over a due message

- **Seen**: under `-race`.
- **Sequence**: a resident asked its wake policy, then computed its idle hold from a second reading of the clock. A
  message that came due between the two cut nothing, and the resident held its lease the whole idle window. The
  scenario also waited ten real seconds on its passing path.
- **Cause**: the runtime (the gap) and the harness (a real timer over a duration read off the injected clock).
- **Fix**: `90e20207`: `idleFor` judges a future-dated message against the instant the policy was asked;
  `memory.Clock.OnMove` and `Node.WakeResidents` have every resident ask again when a test moves the clock.

## Not flakes, kept here so nobody chases them

- **Two runs on `main` that read queued and have no jobs** (43097924883, 43095188173, 2026-11-11): stuck on GitHub's
  side. Cancel answers that the run is completed, force-cancel that it was never queued. They hold no runner. Left
  as they are; a delete cannot be undone.
