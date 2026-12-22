# The P1 pass (2026-11-08)

**Plan · built · written by the owner with Claude sessions.**

The backlog was triaged on 2026-11-08 (`docs/tasks.md`, its header says what P0 to P3 mean)
and its three P0 rows fixed the same day (`docs/history.md`, "The P0 pass"). This is the
P1 program the owner agreed to: first the eight bugs and gaps in built behavior as one
defect pass (§1, Q1 to Q8), then the proof (§2: a review of the whole refactor and a load
test of a node), then the small security and deployment features together (§3). The two
large P1 features, content encryption and the connections module, are deferred by the
owner and keep their backlog rows. Each row names what is known from the code; where the
code and this document disagree, the code wins. §4 is written from the builders' reports.

## 1. The defect pass, Q1 to Q8

Every row: a test that fails first, the fix, the test green, one commit. A row whose
claim turns out false is closed by the test that proves it, and said so in the report.

- **Q1. A held handler's staged sends land.** The SDK's `needsApproval` documentation
  says nothing a handler staged before returning the hold lands. The script host stages
  a handler's sends, spawns, labels and module events on the step's effects
  (`script/effects.go`), and the hold is a call-scoped effect (`script/vm.go`, `callScope`
  "hold"); the P0 pass (`c5c4bdd1`) added per-call undo (`script/attempt.go`,
  `callScope.undo`) for a dropped attempt, and saw that a held handler's effects are not
  undone. Verify end to end with a script tool that calls `ctx.send` then returns a hold:
  the message must not be sent while the call is held. If it is sent, undo the held
  handler's effects as a dropped attempt's are, at the hold (the answer runs the handler
  again, which stages again). If it is not, the test stands as proof and the SDK text
  stays.
- **Q2. A tool loaded beside a `run` call changes the program's table mid-run.** The run
  tool (`loop/program.go`) executes a program over the agent's loaded tools; `tool_load`
  and `skill_load` (`loop/toolset.go`) change what is loaded. A response that calls both
  is not guarded, so the table can change while the program runs, and the order is not
  the ledger's. Decide one rule and enforce it: the loads of a response apply before its
  `run` starts (the recommended rule: the model's intent is to use what it loaded), the
  program sees the table as it stands at its start, and a load inside the same response
  after the run is a no-op with a note the model reads. A test with the scripted model
  issuing both in one response.
- **Q3. Mid-turn folding and a per-model context window.** Folding runs between turns
  (`loop/compact.go`, `loop/strategy.go`: `ContextLimits{Window, Slack, MaxInputTokens}`,
  `overBudget`), and `max_input_tokens` is a setting the operator states; a model config
  carries no window. Within a turn, a long tool-heavy exchange can grow past the model's
  window and the model call fails with no recovery. Add: a `context_window` on the model
  config (`domain.ModelConfig`, the provider catalog's known models filled where known,
  the setting overriding), `MaxInputTokens` defaulting from it when unset; and a fold
  within the turn, before a model call whose estimated input exceeds the budget, over the
  turn's own items so far (the covered items summarized as the between-turns fold does,
  the summary an item of the turn; `docs/model.md` §3.1 says how a fold is recorded).
  Tests: the estimate crossing the budget mid-turn folds and the call proceeds; a config
  window sets the default; the fold is in the ledger as the existing one is.
- **Q4. Replay feeds posts and client events only.** `usecase.FeedReplay`
  (`usecase/replay_session.go`) feeds the origin's next inputs to a fork at rest; a held
  call's answer, a timer's wake and a participant's join are not replayed, so an evals
  replay of a session that used any of them diverges and the judges grade another
  conversation. Replay them in the origin's order: an answer as the answer of the fork's
  corresponding held call (matched by the call's position in the ledger, since ids are
  the fork's own), a join as a join of the same role, a timer by advancing to its due
  (the evals host's clock, `module/evals/host.go`). A replay that cannot match (the fork
  holds no such call) stops with a reason the result records (`Result.Until`,
  `EndReason`), never silently. Tests at the use case and one evals cell over a recorded
  session with a held call.
- **Q5. The Ranger's `ranger.note` fails at run time.** The shipped Ranger
  (`sdk/src/ranger.ts`) writes to the app's memory scope `app/all`, which the bundle
  must declare (`uses.memory.scopes`); nothing checks it at publish, so the tool fails on
  first use. Add the check to the manifest's requirement checks
  (`catalog.RequirementsOf` or the draft checks, whichever reads `uses`): a bundle with
  the Ranger and no `app/all` scope is refused at build with a message naming the
  declaration. Test at the use case.
- **Q6. The outbound target loses entries the stream trimmed.** The module follows a
  root's stream from a cursor (`module/outbound/deliver.go`, `Streams.ReadStreams`),
  never the kernel's store by design (`docs/2026-10-04-design-resource.md` §5); when a slow receiver's
  cursor falls behind the ephemeral stream's retention, the trimmed entries are lost to
  the target and the module does not know. Add the catch-up without breaking the rule:
  the root hands the module a reader of a root's outbox by position (a hook in the
  shape of the schedules' `Poster`: `outbound.Ledger`, over the use case that reads an
  actor's outbox entries after a position), used only when a read says the stream no
  longer holds the cursor's next entry (how the ephemeral store reports a trimmed start:
  `domain.EphemeralStore`'s contract, add the signal if it has none, with the contract
  suite); delivery continues from the ledger until it reaches the stream again. Test with
  the memory stream trimmed under the cursor; the storetest and the module test.
- **Q7. A schedule may fire twice across a node's death.** `module/schedules/fire.go`
  posts through `Poster.Post(s, tick)` and then records the firing; a node that dies
  between the post and the record leaves the lease to the next node, which fires the
  same tick again. Make the post idempotent on the tick: the firing's identity
  (`Firing{App, Name, Tick}`) becomes the post's external id (the kernel's open and post
  already dedupe on one, as the A2A edge uses: `ExternalID`, the message id), so the
  second fire finds the first's session or message and records `fired` with it. Test:
  a fire whose record fails after the post, then the next node's fire, one session and
  one message.
- **Q8. The operator session listing's cursor.** `FindSessions` orders by
  `created_at DESC, id DESC` on both stores (`store/sqlite/coordination.go`,
  `store/postgres/coordination.go`); check its `After` cursor is a keyset on that pair
  and not an offset or a time alone, on both stores and the memory store, so a router
  merging pages (`docs/2026-11-07-design-placement.md` §4) can rely on it. If it is, a contract
  scenario pins it (two sessions created at the same instant paged one at a time); if
  not, make it one.

## 2. The proof

- **R1. A review of the whole refactor.** A cold read by a second model of the kernel's
  eight store interfaces and their three implementations against `docs/core-model.md`
  and `docs/model.md` §2, the catalog and directory planes beside it, the pinned
  definition, deletion (close, archive, purge), the boundaries test and `domain` reduced;
  findings as a report (what the code promises, where a promise is not kept or not
  tested), nothing changed. The owner reads the report and the findings become rows.
- **R2. A load test of a whole node.** Today the only number is the commit procedure's
  ceiling (`TestCommitCeiling`). Measure, on this laptop first: one node end to end over
  SQLite and over Postgres with Redis (sessions opened, posts, turns with the scripted
  model, followers on streams), two nodes on one Postgres, and the latency and throughput
  at each step with the meter's own counters; `cli/soak` is the engine to extend. The
  numbers and the method go in `docs/model.md` §2.4 beside the ceiling, and the site's
  "The ceiling today" says what was measured.
  Done 2026-11-09 (branch `r2`): `arbor soak --load` and `make load` (`tests/load`); the
  numbers and method in `docs/model.md` §2.4 "A whole node under load", every run in
  `docs/load/2026-11-09.md` and `.json`. It found the ceiling is the actor-ledger read
  (`ActorLedger` scans with the database's size on SQLite and Postgres), not the commit.

## 3. The small features

- **F1. CORS on the API**: configurable allowed origins (`--cors-origins`, `ARBOR_CORS_ORIGINS`;
  none by default), preflight answered at the edge, credentials allowed only for a named
  origin, the console's own origin always. **Built 2026-11-09** (`httpapi/cors.go`,
  `docs/model.md` §6 "CORS"): `*` only on a `--dev` node; `dev.cors` in `arbor.yaml`.
- **F2. A warning when `users` runs on the development secret**, at boot and on
  `/healthz`'s operator view; **a scope narrower than `admin:write`** for a service that
  mints invites (`identities:write`), with the route table's declarations. **Built
  2026-11-09** (`domain.MayHandOut`, `usecase/identities.go`; `docs/model.md` §4.1): its
  holder hands out only the scopes it holds; the warning is `dev_secret` on the node's
  reflection and on `/healthz` read with `admin:read`, beside the boot log.
- **F3. The Sobek host's module allow-list**: a positive list of what a module may stage
  (the effect kinds, the state keys, the routes), declared by the module and checked at
  attach and at load, refused with the kind named. **Built 2026-11-09** (`script/allow.go`,
  `sdk/src/modules/allow.ts`; `docs/model.md` §8 "What a module may carry"): the list is
  what a module may carry (its keys, the host names, the hooks, a tool's keys) and the
  effect kinds `ctx` stages, one list in the host and the SDK; a module's own declaration
  of a subset, checked per module, is not built (the ctx a module's hooks get is the
  agent's, so the host cannot tell which module staged an effect). The quality app is
  0.3.3 (the SDK changed).
- **F4. An S3 blob store**: `store/s3` implementing `domain.ArtifactStore` against the
  AWS SDK, the contract suite under `integration` against MinIO started by the test (as
  embedded Postgres is), `--artifacts s3://bucket/prefix`, credentials from the
  environment; the storage gauge reads the bucket's prefix. **Built 2026-11-09**
  (`store/s3`, `storage_metrics.go`; `docs/model.md` §2.11, `docs/2026-10-04-design-archive.md` §2
  "Finding the archive files"): the suite runs against `gofakes3`, an in-process S3
  stand-in (no Docker, as miniredis is Redis's), not MinIO; a run against a real MinIO
  or S3 is the owner's (`AWS_ENDPOINT_URL_S3`, `go test -tags integration ./store/s3/`
  pointed at it is not wired: the suite builds its own client). The gauge lists the
  prefix at most every ten minutes.
- **F5. Erase by partition**: the artifacts module's `DeletePartition` called by a
  use case that erases a partition whole (its sessions purged, their ledgers, artifacts
  and notes gone), an operator route and `arbor admin partition erase`, recorded in the
  journal; refused while a session of the partition runs. **Built 2026-11-09**
  (`usecase.ErasePartition`, `module.PartitionDeleter`, the memory store's
  `DeletePartition` in all three stores with its contract scenario; `docs/model.md` §2.13
  "Erase by partition"): the record is the node's log line `partition erased` (app,
  partition, caller, counts), since the node keeps no operator journal; a session opened
  in the partition during the erase is not erased.

## 4. Decisions and commits

Written by the main session from the builders' reports.

### The review (R1) and its pass (2026-11-08)

The review ran first (one Opus agent and five readers, about 1.1M tokens; the report is
`docs/2026-11-08-report-refactor-review.md`), and its fourteen promise breaks became P0 rows and were fixed
the same day by one Opus agent (about 640k tokens; branch `rp`, one commit per finding, each
with a test that failed first; gate green over the whole integration suite under race, since
stores changed). The decisions, where the fix departed from the row or settled something the
review left open:

- **A refused commit is a crash** (§2.1, `db10cf96`). Every commit failure that is not the
  fence or a lost lease goes through the crash policy: the marker on a detached context under
  `retry`, a park under `park`, so `lifetime.max_retries` bounds it. A refusal the store will
  repeat (a `conflict.*` or `req.invalid*` that is not retryable: the step itself is wrong for
  the store) parks at once, reason `commit_refused`. An internal error (a Postgres deadlock is
  `domain.Internal`, also not retryable) is not "for good": it resumes and redoes the step, as
  the deadlock tests always expected. Left: when the store refuses the marker too, nothing can
  be recorded and the turn re-runs per poll (a P3 row).
- **A waiting re-host is not renewed** (§2.2, `43547885`). The resident registered while the
  previous host's turn has not left the behavior is marked waiting from registration and
  skipped by the renewal; when the wait ends it renews once and gives the actor up if another
  node took it meanwhile; one that gives up keeps its place in the host chain until the stuck
  call returns, so a behavior still never runs twice on a node.
- **The ledger reader's check moved into the use cases, not the route table** (§6.1,
  `be7f7861`): the archive file and compare take the caller and refuse unless it reads the
  ledger (compare judges each side), so an operator needs `admin:read` and
  `sessions:read_all`; the tests that granted both now grant one where they prove the floor.
- **Postgres reads every row for a limit of 0** (§1.1, `55d764a1`): `LIMIT NULL`; the
  snapshot's paging workaround went; the contract suite pins it over 1500 events and 1001
  steps.
- **Admission at an ingress reads the target** (§4.1, `a3bf7108`): `Callers.Ingress`, any
  revision the target yields (a split's members, labels as they resolve now); an ingress the
  app does not have reads as the app does and the use case answers its not found.
- **A purge records the spend first** (§3.1, `54557bbe`): before anything is removed, refusing
  retryably while the record fails; the recorder is idempotent on the session.
- **An evals run resolves each variant's base once** (§4.2, `1b4d0663`): `Run.Bases`, stored
  with the run, pinned by every cell; a fork or import cell of a base naming none keeps the
  origin's revision as before. The console's evals type gained the field (type only).
- **Nothing fallible after the archive commits** (§5.1, `62361da3`): the keys and stray
  archive files go before `ArchiveSession`, so a failure leaves the session closed for the
  next retention pass, rather than a sweep that re-runs a finish step over archived sessions;
  a purge removes an archived session's keys too, naming its actors from the archive file.
- **One send-id rule in domain, not a Postgres change** (§1.2, `2b1ec58b`): the row said
  fix Postgres, which already numbered before the expansion; `ExpandEndSession` now stamps
  each blank actor send with its place as the step wrote it, so memory and SQLite agree with
  Postgres and the id does not depend on how many roots the end reached.
- **A module may hold an archive or a purge off** (§5.3, `ae31301d`): the `SessionDrainer`
  face, asked before either removes anything; the outbound module refuses, retryably,
  `conflict.outbound_undelivered` with a detail per target, while a cursor is not done. No
  force: a target pinned for good keeps its session closed and the sweep logs it every pass
  (a P2 row for the force).
- **A fork reads its origin through its own row** (§5.2, `79918e33`): `ForkedFrom`, which
  only the kernel's fork writes, instead of the origin's live ledger, so an archived origin
  is still read through; a purged origin's blobs are gone and such a ref reads not found,
  which `docs/model.md` now says.
- **Every session use case takes the caller** (§6.2, `8b861c95`): purge, archive, outbound
  read, unpark and caps act on the session the caller was resolved against; `UnparkAgentCmd`
  and `SetCapsCmd` lose their session id.
- **The entrance rules are the caller's** (§6.3, `b9d3a855`): `OpensThrough`,
  `PartyThrough`, `CameThrough` on `domain.Caller`; the explicit open's two rules moved into
  `CreateSession` behind `CreateSessionCmd.Explicit`. The A2A handlers still call the rules
  (one method each); an A2A use case was more than the row needed.
- **Refusals through the caller** (§6.5, `1e20a122`): an anonymous caller is told 401 where
  signing in would change the answer; the four dev-only refusals stay 403, since no identity
  changes them.

### The defect pass, Q1 to Q8 (2026-11-08)

One Opus agent (about 560k tokens; branch `p1`, one commit per row in the order Q1, Q2,
Q5, Q8, Q7, Q6, Q4, Q3; two gates, each over the whole integration suite under race),
reviewed and merged by the main session. Three of the brief's premises were wrong or half
wrong, and one rule could not be built as written.

- **Q1, a held handler's effects are dropped at the hold** (`6bc75ceb`). True: a script
  handler's `ctx.send` and `ctx.spawn` before `needsApproval` landed while the call waited
  and again on the approved run. The script host now undoes the call scope's effects at an
  approval's hold, as the loop drops a held call's own staging. The builder dropped them
  for `ctx.pending` too; the owner asked why a send could not be a committed step, and
  there was no reason: a pending handler never runs again (the completion is the result),
  so its staging commits with the step that records the hold, in the loop and the script
  host alike, and a send that hands the completion token to another actor is how a
  handler delegates (owner, 2026-11-08; the main session's change on the branch).
- **Q2, loads before a run apply first** (`37f313da`). The response's loaders before the
  run call are dispatched first, the rest once they settled; a loader after the run call
  is answered without being applied, its result telling the model to call it again. A new
  before-call stage.
- **Q5, the ranger's scope is checked at build** (`230b5034`). Neither
  `catalog.RequirementsOf` nor the draft checks read `uses`, so the check sits in the build
  use case: the diagnostic `build/ranger-notes` names the agent and the declaration to add.
- **Q8, the listing had no cursor** (`5f4b8fc4`). The claim was false the worse way: the
  listing stopped at its limit and could not be continued. It now pages by a keyset on
  `(created_at, id)` in all three stores and the routed store, with an index; the route
  takes `after` and answers `next`; `arbor session list --after`.
- **Q7, a post is idempotent on its message id** (`5d0ca38f`). The open deduplicated on
  its external id, the post on nothing, so both shapes fired twice. The firing's key
  (`schedule:<name>:<tick>`) is the open's external id and the post's message id, and the
  kernel's `InsertMessage` is idempotent on `(session, message id)` in all three stores
  (the contract change of the pass, with its scenario). Left: under `skip` with a
  partition, a fire made again records `skipped` though its message landed once.
- **Q6, the catch-up from the ledger** (`5823e6b5`). The signal existed
  (`StreamInfo.First`); the module reads it after each read and, when the stream starts
  past the cursor or is gone while the cursor closes, delivers from a root-handed outbox
  reader (`outbound.Ledger`) before following the stream again. The ephemeral contract is
  unchanged. Left: a stream gone while its cursor is not closing waits for the root's next
  entry.
- **Q4, answers and joins replayed, timers waited for** (`e4df6890`). An answer goes to the
  fork's call at the same place among the actor's held calls; a join is replayed in its
  role; a replay that cannot match stops with its reason and an evals cell ends
  `replay: <why>`. Timers could not be advanced as the brief said: no kernel operation
  moves a message's due and the evals host has no clock to move, so the replay waits for
  the fork's own timer in real time, bounded by the cell timeout (a backlog row holds the
  choice: a kernel operation or a trial clock offset). Also found: a case captured from
  `{session, at}` is an imported prefix and replays nothing; only a probe feeds a fork.
- **Q3, a fold within the turn and the model's window** (`b8c21135`). `context_window` on
  the model config and the provider's model record; the token budget defaults to the
  window less `max_tokens`, or 80% of it; a before-model stage folds the history and the
  turn's journal so far before a call past the budget, the summary journaled in the turn,
  and the next turn reads it back. Nothing fills the window automatically: provider
  listings carry model ids only, so the operator states it. `docs/model.md` §3.1's line
  that no `context_compacted` note is staged was stale (the fold stages one) and is fixed.

Also found by CI the same day, outside the review: a join over children that had all
reported already ended the turn without a reply (`2203c0d3`; `docs/history.md`).
