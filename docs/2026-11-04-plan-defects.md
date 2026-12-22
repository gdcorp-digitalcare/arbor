# The defect pass (2026-11-04)

**Plan · built 2026-11-05 · written by the owner with Claude sessions.**

> A brief. The owner asked for every known defect in `docs/tasks.md` to be closed
> before the next feature (the `run` tool). This page says which rows are defects,
> which are not, what each fix is, and how the work is split. Where it disagrees with
> the code, the code wins; §6 records what was decided while building.

## 1. The rows, against the code

Read on 2026-11-04 at `ce6e923`.

**Kernel.**

- *A turn no posted message woke runs as the creator's seat.* `runtime/turn_identity.go`:
  `turnIdentity` reads a `speaker` from a user message's payload and nothing else; a
  child's report, a timer, a wiretap or a participant fact falls to `creatorIdentity`,
  which on a session opened through a gateway is seat `p1`'s subject, audience and
  scopes. `stampSends` (`runtime/turn.go`) stamps only a forwarded user message.
  `docs/model.md` line 76 already says every message records the principal it came
  from; the code does it for one kind. §3 is the fix.
- *An end misses a root opened after its read.* `script/effects.go` and
  `loop/endsession.go` list the session's rows and hand them to
  `domain.EndSessionTargets`; a root opened between that read and the commit gets no
  terminate.
- *`receiving` is the lease.* `domain.Receiving(a, now)` is `a.LeaseLive(now)`
  (`domain/agentstate.go`), so a resident idling on its lease reads as receiving, on
  the actor read and in the console.
- *`wake.batch` with a count and no window* (`domain/modules.go` `WakeBatch`) holds
  messages that never fill the count.
- *Owed lifecycle calls have no cursor.* `modules.go` `Retry` reads the 256 oldest
  (`lifecycleBatch`); that many failing ones starve the newer.
- *A resident whose reload fails* declines the turn and the message waits out the
  idle hold (`runtime/store_fault_test.go` `TestAResidentWhoseReloadFails`).
- *A fork's binding ids* are random; nothing was checked for a lookup by the
  conventional id. *`localfs` reports a failed write as `internal.*`* where the
  other stores say `unavailable`.
- *Stale:* "bindings match on type only" was closed by `3d3d185` (a session-facts
  binding carries roles, `domain.FactRoleMatches`). The row goes.

**The loop.** The guard rows (a bold-heading prose call, a stray `<tools>` tag, a
printed call over `maxTextTag`, a bare object or YAML), the reply repeated after a held
call resumes, `forkJournal` counting a skipped epoch, `stepStateBase` starting from the
claimed state, heard entries, hooks running on a pass, a hook's `ctx.llm.text` exchange
unrecorded (`script/vm.go` `llm.text` adds the cost and no exchange), and the three note
kinds staged unevenly. Most were seen at the RPG table in early October, on an app no
longer in the tree: each is reproduced first.

**Modules.** A fork is handed its position (`SessionForked(…, at, asOf)`), so "copies
as of the fork call" needs checking against the code before it is believed; the memory
module keeps a note's latest state only, which is the real gap. A memory `PUT` with
`scope: "partition"` lands at `partition/all` undeclared. An owner with no grant
cannot reach a module's routes.

**The edge and the CLI.** The fork route needs `sessions:read_all`
(`httpapi/server.go`) and the advertised capability names another scope; no lint for an
approval's `to: {role}` naming an undeclared role (`script/build/lint.go`); the first
walkthrough's findings (`docs/2026-10-25-report-walkthrough-cli.md` §1); the SDK's raw error for
`agent(name, {instructions: 42})`; a boot with `--settings` minting a revision each
time.

**The console and CI.** `useSessionLive` (`web/src/features/session/`) ends on a
dropped stream and never reconnects; `TestWebFixtures` once drifted by a call id; a
timer outlived `JoinPage.test.tsx`.

## 2. Decisions (owner, 2026-11-04)

- **All of the defects, in one pass**, before the `run` tool.
- **Not fixed, and why.** Withdrawing a timer: the symptom is a wake consumed as a
  no-op, the fix touches three stores and the contract suite. A tool handler's host
  calls replayed on resume: the `run` tool needs the same seam, so it is built once,
  there. Postgres commits serializing on the session row and a `refuse` cap landing
  one call late: measured and accepted costs, moved out of the defect list.
- **Reproduce or close.** A row with no failing test after an honest attempt is
  deleted with its reason, not kept.
- **The console's reconnect is plumbing**: one hook, no layout. The UI overhaul stays
  the owner's.

## 3. The speaker rule

One rule, the kernel's:

1. **A message carries its speaker on a field** (`domain.Message.Speaker`, beside
   `Via`), written by the platform and never by the sender's code: the participant and
   role of who spoke. A post from outside carries the caller's participant.
2. **Every message a turn sends carries the turn's speaker**, whatever its kind: a
   forwarded message, a spawn, a report to a parent, a timer to itself. So a child's
   report carries who woke the child, and the chain holds through any depth.
3. **A turn runs as the speaker of what woke it.** The last user message in the batch
   that names a present participant decides, as today (it is who the agent is
   answering); with none, the last message of any kind that names one. A speaker who
   left, or no speaker at all, falls back.
4. **The fallback is the principal**, as `docs/model.md` §4 says of the principal
   role: a present participant in the principal role, else the session's creator from
   its grants. Never a seat chosen by its id.
5. One stored source: the field. What a behavior reads as a user message's `speaker`
   is derived from it, or the task says in its report why not.

The message row gains the column in every store, the archive format moves, and a
database from before the change is deleted, not migrated.

## 4. Tasks

| Task | Scope | Wave |
|---|---|---|
| D1 | The speaker rule (§3): the field, the stamp on every send, `turnIdentity`, the fallback, the stores, the archive | 1 |
| D2 | Kernel small: the late root on an end, a `receiving` flag, `wake.batch`'s window, the lifecycle cursor, the resident's reload, fork binding ids, `localfs`'s code | 2, after D1 |
| D3 | The loop: reproduce or close every loop row and the guard's shapes; record a hook's `llm.text` exchange; the note kinds | 1 |
| D4 | Modules: a fork as of its position (note history in the memory module), the partition-scope put, the owner with no grant | 1 |
| D5 | The edge and the CLI: the walkthrough's findings, the fork route's scope, the approval role lint, the SDK's error, the revision per boot | 1 |
| D6 | Two CI flakes at their cause; the console's follow reconnects | 1 |

D2 follows D1 because both change the kernel's stores.

**Built 2026-11-04**, each merged on a green gate over the rebased branch: D6
(`d4269c9` to `bd938f6`), D1 (`4f0e5f0` to `2f42608`), D5 (`1389b0c` to `8cd7d50`), D4
(`09e9151` to `f70e01f`), D3 (`a239c2b` to `0bec4b8`), D2 (`155233f` to `c17beac`).
Stored shapes moved (a message's and an outbox row's `speaker`, an actor's
`final_epoch`, an owed call's `attempted_at`, `memory_note_revision`; archive format
10), so a database from before the pass is deleted. The evals app is at 0.2.8.

## 5. Not in this brief

The `run` tool; every feature row; the console beyond the one hook; the cleanup rows
(the manifest's v1 fields, what `domain` holds of others', the tests' move onto
`arbortest`).

## 6. Decisions taken while building (dated)

All dated 2026-11-04, taken by the task named and read by the main session before its
merge.

**D1, the speaker rule** (`4f0e5f0` to `2f42608`).

- *The payload keeps its copy.* The field alone decides identity; a user message's
  payload `speaker` is written by the platform from the same value (a post, and
  `stampSpeaker` on a forwarded message), because deriving it at hand-over reached the
  SDK, `loop/window.go` `speakerOf` and the console. A backlog row holds the move.
- *The outbox row stores the speaker*, since a child's report is an outbox entry the
  spawn binding delivers; no read of the outside exposes it. A fact (a send to no one)
  and the kernel's event rows carry none.
- *The decider.* The last user message naming a speaker or a `posted_by`; if that
  speaker left, the turn falls back and does not look for an earlier one. A turn that
  ran on the fallback has no speaker, and what it sends carries none.
- *Several present principals*: the first in join order. `posted_by` keeps its
  audience from the creator's grants.
- Archive format 9; `message.speaker` and `outbox_event.speaker` in SQLite and
  Postgres.

**D3, the loop** (`a239c2b` to `2642dba`).

- *A pass runs `report` and no hook of a turn* (`beforeTurn`, `turn`, `afterTurn`): the
  SDK asks the host (`loop.passes`, `domain.TurnPasses`) before it runs one.
- *A hook's `ctx.llm.text` is a recorded host call*: an exchange of purpose `llm_text`
  and a cost record, replayed on a resumed turn; inside a tool handler it is an event
  on the call and re-runs with the handler.
- *The stream holds a call-shaped block to 64 KiB* (`maxCallHold`); prose keeps 4 KiB.
- *The guard's limits, written in `docs/model.md`*: a bare object of a tool's
  arguments with no name, reasoning in interim text, a heading over a tool with no
  parameters or no `_`/`.` in its name, a printed call past 64 KiB.
- *Closed unreproduced*: the reply repeated after a held call resumes (the window ends
  on the call and its result on all three paths; the report reads as the model
  repeating itself on the guard's retry).
- *Kept as the rule*: `forkJournal` counting a resumed epoch; a mid-turn checkpoint
  carrying the claimed held record (the defect was the waiting messages read twice
  after a crash in the answering turn, fixed in `answerHeld`); a whisper reaches who
  reaches the root that said it; `model_failure` and `memory_extracted` stay the
  agent host's notes.

**D4, the modules** (`09e9151`, `e637694`, `f70e01f`).

- *The note history is the session's only*: one revision per stored write or delete of
  a session note (`memory_note_revision`), read by the fork alone, trimmed with the
  session's purge. Partition and app notes keep none, since a fork shares them.
- *A delete is not held to the declaration*, so a note an earlier declaration allowed
  can still be removed.
- *The owner rule opens the artifacts routes, writes included*, to a signed-in
  participant granted nothing of the module when a kind declares `owner: true`
  (`module.Route.Admit`, `artifacts.OwnerAdmits`); the operation still shows and lets
  it write only what it owns. The routes stay closed where no kind has owners. The
  brief asked about reads; the task extended it to writes because the write routes
  already took the read action as their check. Flagged to the owner.
- The backlog's "as of the fork call" was already wrong: the fork was handed its
  position. The gap was a note rewritten or deleted after it.

**D5, the edge and the CLI** (`1389b0c` to `8cd7d50`).

- *A trial on an explicit revision, opened by a privileged caller, is not judged by
  the role map* (as a schedule's firing is not). A live session is.
- *`arbor stats`* takes the project's app only for the groupings that need one.
- *`session follow --until reply`* ends at the entry root's first turn to end at or
  after the last post; with a turn already running when the post lands it can end one
  turn early. Refused with `--root`.
- *Closed as stale*: the fork route's scope (corrected in `6751f91`; a test now ties
  the advertised scope to the route table). *Closed as the rule*: outbox positions are
  the store's one sequence, documented where `--after` is.
- The heading match is `textindex`'s, so the artifacts read takes a heading without
  its number too.

**D6, the flakes and the reconnect** (`d4269c9`, `856e5da`, `bd938f6`).

- *The scripted model numbers a call when it is answered*, not when its request
  arrives; the fixture run waits on the scout's request as a fact.
- *The follow retries* a dropped stream, a 5xx, 408 and 429; it ends at `error` on
  `auth.*` and any other 4xx, and at `ended` on a closed or archived session. A first
  read that fails still ends at `error`.
- The tiles' chat follows through `@arbor/client`, which gives up after eight
  attempts: a backlog row.

**D2, the kernel's small rows** (`155233f` to `c17beac`).

- *An end's targets are decided in its commit.* The ending root sends one terminate to
  `@end-session` (`domain.EndSessionSend`) and the store expands it in the commit's
  transaction over the rows it finds (`domain.ExpandEndSession`): no field on the
  step, no store method. The other choice, refusing a new root in an ending session,
  could not catch a root opened before the commit. Left open, a backlog row: a root
  opened after the end commits while the others still close (closing that window by
  moving the session to `closing` would change admission under partition mode `one`).
- *`receiving` is "lease live and epoch above the last final step's"*; the kernel did
  not store the latter, so a final step writes its epoch on the actor row
  (`final_epoch`). A claim the wake policy holds before it runs reads true.
- *A `wake.batch` count without a window is refused at build*
  (`agents.<name>.modules.wake.batch.within`, `required`), and by the SDK's `wake()`.
- *A failed lifecycle call is deferred*: `Sessions.DeferLifecycleCall` (the store's
  42nd method), `attempted_at` on the owed row, the list never-attempted first and then
  oldest attempt first (`domain.OwedOrder`). A later call of one session and module
  can pass an earlier one that keeps failing, as one sweep already allowed.
- *A resident whose reload fails asks again after `PollInterval`*; the test that
  pinned the wait through the idle hold now pins the re-ask.
- *`localfs` I/O failures are `unavailable`*; a sidecar that does not decode and the
  boot's root creation stay `internal`.
- *Closed without a fix*: a fork's binding ids (nothing looks a binding up by the
  conventional id). The two accepted costs are stated in `docs/model.md` §2.4 and §2.7.

**The merge** (main session). The evals app is at 0.2.8 (`0bec4b8`, `c17beac`): D5, D3
and D2 each changed the SDK and each bumped on its own branch, so the merge gave each
its own patch. One gate on the rebased D3
failed `TestStressTwoNodes/seed1` once ("posted message 290 was consumed 0 times")
while another task's tests shared the machine; D3 changes nothing under `runtime/`,
and 255 further runs (main and the branch, alone, under `-race`, and twelve at once)
were clean, as were 480 more on the merged pass, twelve at once. The gate was run again whole and passed. The flake is a backlog row.

**After the pass (2026-11-05).**

- *D7, the stress failure explained* (`0548dad to e9c5859`). No store refused a message inserted
  for an actor already `closed`: it was stored, a closed actor is never claimed, and
  nothing consumed it. The stress driver reads the open actors and then posts, and an
  actor terminated from inside a turn can close between the two; a 3 ms sleep at the
  top of the driver's post made 3 runs in 10 fail with the gate's message, each a post
  to an actor closed at the insert. The edge's post has the same read before its
  insert, so a user's message landing as its actor closed was accepted and never
  consumed. `Inbox.InsertMessage` now refuses it in the insert's own write
  (`conflict.agent_closed`, not retryable, nothing stored) on the memory, SQLite and
  Postgres stores and in the stress model, the contract asserts it
  (`Inbox/InsertForAClosedActor`), and the driver takes the refusal as not posted. With
  the sleep in place 20 runs pass; with the store's check switched off they fail again.
  The driver's failure now prints the message's recipient and kind, the recipient's
  row, what is due for it and its last 40 actions (its log was written and never
  read). `ForkReadsTheCloseAtItsPosition` posted to a killed root as set-up; it asserts
  the refusal and uses a second fact as its late row. Left, backlog rows: a closing
  actor still takes a message and discards it at its close;
  `TestTheScreenIsLinear` bounds wall-clock time and failed once under load.
- *The owner rule opens reads only* (`e09cf37`; the owner's decision: no write without
  a grant). D4 had opened the artifacts write routes to a participant granted nothing
  of the module; they are closed to it again, its own instance included, and it still
  reads what it owns. Ownership by a grant of its own is a backlog row.

