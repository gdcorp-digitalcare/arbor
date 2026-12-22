# The session's activity

**Design · built 2026-11-11 · written by the owner with Claude sessions.**

Draft, 2026-11-10; built 2026-11-11 (AV, §8 "Built"). The owner named it the same day: the page is
**Activity**, its unit an **activity**; it was drafted as "the story", and the printouts and their
folder keep that name. The owner's brief: the ledger is two things. It is the
mechanism the kernel and the modules keep durable state with, and it is the best tool a person
has for understanding what happened in an agentic run, at depth. The console's Ledger page
serves the first and fails the second: a real session reads as a column of turns that
"started with the session" and are "done", with internal message names where the meaning
should be.

This document proposes a second reading of the same ledger, for people, served by the node,
and shows it on five real sessions before anything is built. The printouts are in
`docs/activity/`; each was produced from the node's raw ledger read by a throwaway script
(`docs/activity/activity.py`), the slow way, so the shape could be judged first.

## 1. Two views, one ledger

| | Activity | The raw ledger |
|---|---|---|
| For | a person asking "what happened, and why" | the kernel, a module's author, a person checking the story against the record |
| Unit | the task, then the turn, then the act | the ledger row, in commit order |
| Order | by what caused what | by position |
| Inference | none left to the reader or the console: the node says what each thing was | none: it is the record |

Both are true at once and neither replaces the other. A task in the story links to its rows in
the raw ledger, and a row links back to the act that tells it.

The raw ledger interleaves. Each actor commits its own steps; the session's ledger is all of
them in commit order. So one actor's turn can write position 135, another actor writes 136,
and the first writes 137 in the same turn. A turn that holds a call ends there and a new
turn takes the answer much later, with other actors' turns between. This is why the story
cannot be the raw ledger with nicer words: its units are not contiguous in the record.

## 2. The units

**Session.** Who is in it (the people, the actors and how they are related), and its tasks.

**Activity.** What a person means by "it handled my message": an actor's busy period. It
begins when an idle actor is woken and ends when the actor is idle again, with no call, child or
join outstanding. Its cause is the batch that woke it (an actor takes its due messages
together, so the cause is a list: two messages from a person, or a message and a schedule's
tick). It continues through the turns woken by answers to the actor's own calls and by its
children's reports. Its own timers do not hold it open (2026-11-11, AF): an actor that re-arms a
timer would otherwise be one activity for ever. A held call's timeout and a join's deadline never
mattered on their own, since the call or the join holds the activity open; any other timer, delivered
to the idle actor, begins a new activity whose cause is the timer and which follows the activity and
the step that set it. A message that arrives while the actor is busy joins
the activity in progress and is told as something it heard along the way, which is what the
actor does with it: it handles it in the same context. The fixer's first activity below is 48
steps in 23 turns over twelve minutes; a person reads it as one thing, and it is.

An activity and a turn are the same thing for an actor whose tools all run inside its turn:
one request, one turn. They part as soon as an actor waits on something. A turn is the
kernel's unit, one activation; a call another actor serves ends the turn, and the answer
starts another. The activity is those turns stitched back into the one thing that was asked.
The printouts say "task" where this says activity.

**Turn.** The kernel's unit: one activation of an actor, an epoch. The story keeps it as a
fact on each act (which turn, which step) and does not make the reader assemble it.

**Act.** One thing an actor did, in a fixed vocabulary, with who and what in short:

| Act | Told as | From |
|---|---|---|
| `heard` | who said what to it (the batch that began the activity, or a message that arrived during it) | the consumed messages |
| `said` | what the model wrote before it acted | the model's text on a step that also calls a tool |
| `called` | a tool it ran itself: name, arguments in short, the result in short, how long | the call and its result, paired by the node |
| `asked` | a call another actor served (a workspace, a peer): whom, what, the answer in short, how long | the held call, its staged send, the answer |
| `asked_person` | a call a person had to approve or answer: the prompt, who answered, how long it waited | the approval or client hold |
| `started` | a child it spawned: its name, template and task | the spawn |
| `waited` | a join: on whom, and how it ended (all reported, or it gave up after its timeout, naming who had not) | the join and its wake |
| `sent` | a message to another actor or a person that is not a reply: to whom, its type, its text in short | the send |
| `replied` | its answer to whoever asked | the final reply |
| `noted` | the actor's own summary of a step (`ctx.summary`), for actors with no model | the `arbor.summary` note |
| `remembered`, `bound`, `changed` | what it wrote beside messages: a memory note's key, a binding, its state | the notes written at the commit |
| `crashed` | a turn that failed: the reason, which attempt, whether it will retry | the `turn_crashed` row |
| `judged` | an eval's grade of this task or turn | the quality module's grade, attached to what it judged |

A call that another actor serves is one act on the asker, not a second activity. `repo ▸ shell
go test ./... → exit 1 · 9.8s` is one line with three lines of output under it; the workspace's
own steps (it consumed a message, ran a recorded call, answered) are the detail behind that
line, there to open, never a row of their own in the story. This is the single largest gain
in the printouts: a coding session drops from 314 rows to about forty lines.

## 3. What the node serves

One read, `GET /v1/apps/{app}/sessions/{id}/view/activity`, paged by activity:

```
{as_of, head, labels,
 people:  [{id, name?, role, audience}],
 actors:  [{id, name, kind: agent|actor|workspace|relay, parent?, description?}],
 activities: [{id, actor, n,                  // the actor's n-th activity
            causes:  [{kind: person|actor|schedule|start, from?, type?, preview?}],   // the batch that woke it
            started_at, ended_at?, turns, steps, cost_micros,
            outcome: replied|waiting|waiting_on_person|failed|parked|running|done,
            acts:    [Act],                   // in the order they happened
            quiet?:  {state_only, settled}}],  // what happened and told nothing, counted
 next?: {before_activity}}

Act: {kind, at, turn: {epoch, step}, session_step,
      text?,                                  // said, replied, noted: at most 300 characters
      tool?, args_preview?, result_preview?, error?, duration_ms?,   // called, asked
      to?, from?, type?, preview?,            // heard, sent, asked
      output?: [line],                        // asked of a workspace: its output's first lines
      waited_ms?, answered_by?,               // asked_person
      children?, ended?: reported|timed_out, missing?: [name],       // waited
      detail?: {from_step, to_step}}          // the rows behind it, in the raw ledger
```

Everything in it is derived from what a step already records; nothing is a new stored fact.
K1 (merged the same day) already serves most of the parts on `view/ledger`: the previews, a
call's results on the row that recorded them, what woke a turn, who served a hold, a step's
summary. The activity view is those parts assembled by the node into activities and acts, with the
pairing done once on the server (a call with its result, a hold with its answer, a join with
its end) and not re-inferred by every reader.

The same read backs a terminal rendering, `arbor session activity <id>`, so a coding agent
working on an app can read what its session did in forty lines.

**Message types.** A send is told with its type as the author wrote it (`sent handoff to
triage`). The framework's own types get built-in words (`child_report` is "reported back",
`boot` is "started by"). An app's types are shown as written; a label per type is left out
until a printout shows the need.

## 4. Five real sessions

In `docs/activity/`, each a session on the owner's play node on 2026-11-10:

| File | What it is |
|---|---|
| `fixer.txt` | the coding agent fixing a failing test: a workspace, search, edits, three test runs under the sandbox, a commit, a push held for a person and approved, then a background server |
| `extender.txt` | a second coding agent using the patch tool, tripping over a failing test it did not cause and fixing it |
| `qwen.txt` | the same task on the node's default model: it works, then the model returns nothing five times and the task fails |
| `team.txt` | a front agent starting three researchers in parallel and combining their reports |
| `held.txt` | a refund over the limit: one call held for an operator's approval for three and a half minutes |

## 5. What the printouts found

Reading the five as stories turned up four defects that the raw ledger and the console had
both been hiding. That is the argument for the view.

1. **A join on children named by name never completes.** In `team.txt` all three
   researchers reported within seven seconds, and the front agent then waited the full two
   minutes for its join to time out, which told it "not every child has reported". The model
   passed the children's names to `join`; the reports arrive by id. Every multi-question
   request to that app takes two minutes longer than it should. *Fixed* (D8, 4b4d6bd0): the
   join ran beside the spawns that named the children, so it kept the names; a response's
   send, join and close now run after its spawns, a join resolves each child to its id once
   (an unknown one is its error) and reads back the names the model wrote.
2. **An agent that waits on a workspace it started waits two minutes for nothing.** A
   workspace never reports (`fixer.txt`, `extender.txt`). *Fixed* (D8, 70c13be3): a definition
   says whether its instances report (`domain.AgentDef.Reports`; the workspace does not, a relay
   does at its close); a join on a workspace answers at once ("repo is a workspace: it does
   not report; use its tools") and a mixed join waits only on the children that report.
3. **A workspace closing wakes its agent into a second, unasked reply.** Fifteen and
   twenty-two minutes after each coding task ended, the workspace's `child_event` woke the
   agent, which called the model and told the person again that it had finished. It cost a
   model call each time. *Fixed* (D8, 0430c9b2): it was the idle close's `closed` event; the
   events of a child that owes no report pass, journaled for the agent's next real turn, with
   no model call.
4. **A call's timeout still fires after the call was answered.** Every answered `ws_` call
   left a timer that woke the agent ten minutes later into an empty step: fifteen of them on
   one task. Nothing runs, but each takes a claim and a commit. A join's deadline wake after
   the join was met, and an approval's after it was answered, are the same. *Fixed* (WD,
   2026-11-10; the owner chose the kernel operation over the four options D8 listed): a step
   withdraws its own pending messages as the fifth thing it commits (`Step.Withdraw`), and
   the loop withdraws a call's timeout with the step that takes its answer, an approval's
   with its answer, a join's deadline when the join is met or moved. No such step is taken.

## 6. Decided (owner, 2026-11-10)

- **The names.** The page is Activity and its unit an activity ("activation" and "wake" were
  the other candidates, after the wake policy). Task, run, trace and timeline were each taken.
- **A child's work, inline or its own activity.** An actor with no model that only serves calls
  (a workspace) is told inline, as one act on the asker: anything more would be noise. Anything
  else (a researcher, a peer agent) is its own activity, under the act that started it.
- **The console's pages.** Three: Chat (which exists), Activity (this), Ledger (the raw record).
  How they are divided and linked is the console session's.

Settled with the console session the same day:

- **A final reply is carried whole.** It is what the person received, and cutting it sends an
  operator to Chat to check it. `replied` carries `text` in full (past 64 KiB it is cut and
  `text_cut: true` says so); `said` and every preview stay short.
- **A judgement is an act** (`judged`) on the activity it judged, or on the session's last
  activity for a session-wide eval, with the eval, its version, the score, its threshold and
  whether it passed. The console's rows between turns go.
- **A ledger row links to its act.** `view/ledger` rows (and the step read's `row`) carry
  `activity: {id, key}`: the activity that holds the step and the `key` of the act that tells
  it (the act's key on `view/activity`, stable as the ledger grows; S23, 2026-11-14), so the Ledger page links to Activity without loading it. A row of a served call names
  the asker's activity and the `asked` act it is folded under. The activity's id is stable:
  the actor and the epoch of its first turn.

## 7. What the console's own version needed (the console session, 2026-11-10)

The console had built this account on its side, as rules that guess intent from the rows
(`web/src/design/pages/session/LedgerStory.ts` on its branch), and agreed it belongs on the
node, which knows the intent. It asked that the served view keep six things its version needed.
Each is taken, and three change the shape of §3:

| The console needed | In the view |
|---|---|
| Turns as a unit: who, the turn's number, what woke it, the outcome, totals for steps, duration and cost | An activity carries its `turns: [{epoch, woke, outcome, steps, first_step, last_step, started_at, ended_at?, cost_micros}]`, and every act names its turn. The page may draw by activity (the default) or open one into its turns; nothing is lost between the two. |
| A lead sentence and secondary clauses per entry, each with the steps it covers, so every line links to the literal ledger | An act is a sentence the node wrote: `lead` and `rest`, each a clause `{act, parts}` in the console's own `Part` runs (`text`, `actor`, `tool`, `quote`, `code`), and `steps: {from, to}` in session steps. The words are written once, in Go, and the terminal rendering prints the same parts plainly, so the page and the CLI never disagree. The typed fields of §3 stay beside the parts for a reader that wants the values. |
| A served call as one entry: the request, who handled it, in how many steps, and the result | The `asked` act: `served: {actor, steps, from_step, to_step, failed?}` beside its request and result previews. Open it for the server's own acts. |
| Runs of turns that changed nothing collapsed to a count | `quiet: [{kind: state_only|settled, count, steps: {from, to}}]` (a stale timer no longer exists: a step withdraws the wakes it no longer wants, `Step.Withdraw`) on the activity, and `mechanical: true` on an act that is bookkeeping, so "show mechanics" is a filter and never a second read. |
| A flag for "this needs a person" and for a failure, with the reason | On the activity and on the act that holds it: `needs?: {kind: approval|answer|connection, call_id, prompt?, to?: {role?, participant?}, since}` and `failure?: {code, reason, retrying?, attempt?}`. |
| A reference to the request and response on any entry that made a model or tool call | `refs?: {exchange?, http?: [ref], call_id?}`: the model exchange's ref (`GET …/exchanges/{ref}`), an HTTP exchange's, the call's id for the step read. |

The console's vocabulary and this draft's are one list said twice; where they differ the
console's verbs win, since its pages are already drawn to them: Read (heard), Asked the model
(said), Ran (called), Waiting on and Got (asked), Sent, Started, Replied, Updated its state,
Remembered, Bound, Failed, Parked, Refused at the door.

One difference stays. The console's unit was the turn, drawn in commit order with a turn that
another actor interrupted split into "turn 3, continued" blocks. The activity is the larger
unit, and inside it the acts are in the order they happened to that actor, with a served
call's steps folded under the act that asked. Commit order across actors is the raw ledger's
to show.

## 8. Built (2026-11-11, AV)

`GET /v1/apps/{app}/sessions/{id}/view/activity[?before_activity=&limit=&actor=]` (and the forward read
`?after=<pos>[&count=true]`, S17 and S19) (`view.session.activity`, a
ledger reader's as `view/ledger` is), assembled in `usecase/session_activity.go` from the rows
`view/ledger` serves (`ledgerRows`: the same previews, redaction and read filter), the sentences in
`usecase/session_activity_words.go`; `view/ledger`'s rows and the step read's row carry
`activity: {id, key}`; `arbor session activity` prints it (`cli/session_activity.go`). The shape as
served is in `docs/2026-11-08-design-console-views.md` "Session Activity". The sessions it was built against are the
root package's `activity_view_test.go`, each holding the property that every step is told by exactly
one act or one quiet run; their bodies are the CLI's goldens (`cli/testdata/activity/`).

**What differs from the draft, and why.**

- **An act's `steps` is a list of runs**, `[{from, to}]`, not one `{from, to}`. A held call's
  request and its answer are one act, and a message heard while it was held (or a report read while
  a join waited) is another act between them: one span would tell the middle step twice. Each run is
  consecutive in the session's steps (V11, 2026-11-11): as built first a run was consecutive in its
  actor's own steps, so an asked act of fixer read `5–12` with the workspace's steps between; a run
  now names every session step from its first to its last, all its actor's, and a served call's
  steps are only in `served`.
- **Every act names the steps that recorded it** (V2, 2026-11-11). As built first each step was
  told by exactly one act, so `steps` was `[]` on a `said` act whose step a call claimed, on the
  second and third `started` of one model response, on `waited` and on `noted`. Now an act's
  `steps` hold every step that recorded something of it (its call, its result, its answer, its end:
  a join also the step its last report landed in), and a step shared by several acts is in each;
  a crashed act names its marker step, a parked act its park's step, an inline child's turn of its
  own its served steps. The property is: every step is named by at least one act or quiet run, an
  act's `steps` are never empty (a `judged` act, which tells no step, aside), and the act that owns
  a step's link is the one `activity.key` names on the ledger row (the first that claimed it).
- **One step, one owner.** A step that does several things is owned by the first act that claims it
  (a call's result claims the step that recorded it, an answer the step that took it); its lesser
  facts (a send beside a call, a timer it set, a withdrawal, a memory note, a binding, a status, its
  close) are that act's rest clauses, the bookkeeping ones `mechanical`. A turn that tells nothing is
  a quiet run; a step with nothing of its own inside a turn that tells something is its neighbour
  act's.
- **A clause is the console's**: `{act, verb, parts, tone?, mechanical?}`, parts `{k, v, id?}`
  (`id` an actor part's actor). The verb is the console's word; the act's typed fields stay beside.
- **More act kinds than §2's list**, each a thing the rows hold: `parked`, `refused` (a guardrail's
  or the budget's block), `bounced` (an undeliverable, on the sender), `withdrawn` (a step told by
  a withdrawal alone), `closed`. A call held for a person is one act (V15, 2026-11-11): an
  approval is the call's own act, `asked_person` with `type: approval`, waiting, then answered and
  run with its result; as built first the approval was an act of its own before a `called` act that
  read "Running" while the call was held. A client tool's call is itself `asked_person`. A need
  always says why and who (V18): the app's reason, else the node's words for the declared hold
  (`prompt_by`), and the addressee the hold recorded, `{anyone: true}` where it recorded none.
- **Causes have six kinds**: `person`, `actor`, `schedule`, `service` (a post from outside by no
  participant), `start` (a root's boot), `timer` (its own). A heard act that is a cause says so
  (`cause: true`). A `schedule` cause names its schedule (`schedule: <name>`, 2026-11-11, AF): as
  built first the rows did not hold it (a tick is known by its poster, the app's own identity
  every schedule shares, and the firing's id, which names the schedule, is the message's id, on no
  ledger row). The smallest honest place was a ledger event of its own, `schedule_fired {schedule,
  tick, seq}`, that the firing appends outside any step after its post (`usecase.FireSchedule`,
  `Steps.AppendEvents`, which the kernel already had): the posted payload is the app's own shape
  and what the actor's code reads, the speaker is the participant every schedule shares and its
  role a real role, and a message has no labels. Nothing changed on `domain.Step` or the store.
- **An activity stays open while a turn has crashed and not yet committed a step after**, and
  while it is parked; an unpark continues it. As built first it also stayed open while the actor's
  own timers were pending, so an actor that keeps a recurring timer was one long activity; the
  owner took that out (2026-11-11, AF, §2): a timer of its own delivered to the idle actor begins an
  activity with the cause `timer` and `follows: {activity, step}`, the activity holding the session
  step that sent it (the timer's message row names its sender's step, `consumed[].from_step`). The
  act whose step set a timer names when it is due (`timers: [at]`, and the clause "Set a timer for
  15:04:05"). The debounce seed (`examples/seed/24-debounce`) reads as three activities that each
  read a message and set a fresh wake, then a fourth that the last wake began and that replies; its
  ticker as one activity a tick, each following the last. An actor closed with timers pending still
  says so on its last activity.
- **An act sits in the activity it happened in** (V5, 2026-11-11). An inline actor's turn of its
  own (a workspace's close on its idle limit) is an act of its parent's ("Saw repo: “closed the
  workspace”"): in the parent's activity in progress, else in the parent's next activity, which
  mostly is the one that reads what that turn sent it; a parent that never wakes again gets an
  activity of bookkeeping holding them, with the id its next turn's would have. As built first it
  was put at the end of the parent's last activity, however long that had been over, with an empty
  verb. No act has an empty verb (the property test asserts it beside "every step told once").
- **Inline is decided by the definition** (`!domain.AgentDef.Reports()`). An inline actor's turn
  that serves no call and is no spawn's first (its close, a process watcher's notice) is a `noted`
  act on its parent's activity, mechanical unless it wrote a summary. `served` folds only inline
  actors' turns; a hold an actor of its own activities serves names it in `to` (none exists today:
  only the workspace is an actor's correlation).
- **A crash names what the turn held** (2026-11-11, AF). A turn that crashes before its first step
  consumed nothing, so an activity that never recovered had no cause. The runtime's `turn_crashed`
  marker (`runtime/turn.go`, `marker`: the crash under retry, the watchdog's end, a shutdown)
  records the batch the turn was claimed with, `batch: [seq]` (at most
  `domain.TurnCrashedBatchMax`, 8) and `batch_more`. Seqs, not message ids: a message's id is on no
  ledger row, and its seq is the position of its message row, which every reader keys by. The
  record a resuming turn writes for an end nobody wrote (`recorded: resume`) carries none: that turn
  never saw the ended one's batch. The assembly reads the causes from those message rows under the
  same read filter and redaction as any cause, when the activity has none yet; the crashed act
  carries them too (`batch`, `batch_more`, "Was handling a message from a user: “hello”"), and the
  retry that consumes the batch adds no second cause. The archive format is unchanged: it carries a
  row's payload as the bytes it was, and its version names the rows' fields, not an event's payload.
- **The framework's lifecycle is told in words** (2026-11-11, AF; §3 "Message types"), never as
  its JSON, with typed fields beside: a child's `child_event` by its event (`event`,
  `spent_micros`: "Heard repo closed", "Heard r1 closed, having spent $0.0002", "parked: …",
  "crashed with no retries left", "stalled and was stopped", "reached its step limit"), and the
  child's own side ("Told front it closed"); a stop with its reason (`end_reason`: "Was asked to
  stop: the session was closed", "Closed itself: its work was done", "by front" when an actor sent
  it); the session's outcome at a root's close (`outcome: {status, end_reason, summary?}`: "Ended
  `cancelled`: the session was closed"); a parent's checkup ("Looked in on r1") and a retry wake
  ("Woke to retry its turn"). A cause of these kinds says them in words too. A stop posted in an
  actor's name from outside (no step of its own sent it: a session's close) is a `service` cause,
  not its own timer; a stop an actor sends itself (its work done, a close on its report) keeps its
  activity open until the close, so the close is part of the activity that decided it. An app's own
  types stay as written.
- **A stop says who asked and why** (V8): beside `end_reason`, a stop the node's sweeper made
  carries `limit`, the limit it reached as a person reads it: "Was stopped: idle for `15m00s`",
  "Was stopped: it reached its lifetime of `24h00m`"; a stop an actor sent says "by front".
- **An activity that is only bookkeeping says so**: `mechanical: true` when every act in it is
  mechanical or the framework's lifecycle with nothing else in its step (a start with the session
  and nothing else, a stop and its close, an activity that only read children's closes). A start
  that then sends, spawns or replies is not, nor is a close that left timers pending. The CLI hides
  such activities unless `--mechanics` and says at the end how many it hid; the route serves them
  all, and every step is still told once.
- **`turns[]` holds the epochs with a committed step.** A turn that crashed before its first step
  is a `crashed` act whose `turn` is the crash's epoch. A crashed turn records an empty step before
  its `turn_crashed` row; that step is a quiet turn of the activity.
- **A reply is a reply** (2026-11-11, AF). An activity that replied and is open only on someone
  else's work, a child that still owes it a report or a call another actor serves, reads `replied`
  with `expecting: [{actor, name}]` (the CLI's "still expecting quiet"); it has no `ended_at` while
  it is open. `waiting` is for an activity that has not replied. What does not yield to a reply: a
  person's hold (an approval, a client tool, an outside call no actor serves) stays
  `waiting_on_person`, since a person has to act; a crash not yet retried, a park and a turn not
  ended are the actor's own work unfinished and keep `waiting`, `parked` or `running`.
- **A model call is an act every time** (V1, 2026-11-11), kind `said`, verb "Asked the model":
  `model`, `provider`, `tokens_in` (the cached among them, `tokens_cached`), `tokens_out`,
  `cost_micros`, `duration_ms`, `text?` (a preview) and `calls: [tool]` (what it chose), with
  `refs.exchange`; read off the response's first item (`ItemMeta.Served`, `Usage`, `Cost`). One
  that only chose tools reads "Asked the model → called ws_read, ws_list"; one with text "Asked the
  model → “Let me run it.”, then called ws_shell". The calls, spawns and the reply that follow from
  it stay acts of their own, so a final reply is the model call's act and the `replied` act.
  `duration_ms` is the time from the turn's step before to the step that recorded the response
  (absent on a turn's first step, whose start no row holds; the exchange's own latency is a blob
  read per call). Every act carries its own `cost_micros` (a model call's, a tool result's; what
  else its step cost, an extension's report, on the act that owns the step), so an activity's
  cost is the sum of its acts' (the property test asserts it).
- **People and actors are parts** (V3, V4): a person in a sentence is a part of kind `person`
  (their name, else "a <role>", the participant's id beside), and `people[]` carries `subject` and
  `name` where one is known (the participant's, as `view/overview`'s participants have it); the
  children in a `waited` act's lead are `actor` parts (a name the model wrote resolved to the
  actor's id; one no actor has stays text).
- **A workspace opened reads as opened** (V6): the coding module's open fact on the workspace's
  outbox (`coding.open`, `usecase.WorkspaceOpenFact`) gives the started act `workspace: {repo,
  branch, base?, head?}` and the lead "Opened the workspace repo on `app` at `arbor/…/repo`"; the
  spawn's `task` is the repository's alias for a workspace and is no longer told as a task.
- **A framework tool is told by what it did, at every depth** (V7): `set_status` ("Set its status
  “…”", mechanical, as an actor's own status clause is), `remember` ("Remembered `key`"), `recall`
  ("Recalled `key`", ": not found" when it found nothing), `forget`, `send` ("Sent a message to
  r1"), `close` ("Closed r1"), `end_session`; the tool's JSON result is a mechanical "Was told"
  clause, and the step's own clause for the same thing (the status, the memory note, the send) is
  not written again. `spawn` and `join` are their own acts (`started`, `waited`). Any other tool,
  an app's or a module's (`ws_*`, `artifact_*`, `http`), is told as a call with its result.
- **The activity's totals** (V9): `tokens_in`, `tokens_out`, `model_calls`, `tool_calls` (its acts'
  calls by id), `duration_ms` once it ended. The CLI's header line prints them.
  A turn's `started_at` (and so its activity's, for the turn that begins it) is when its work began,
  not its first step's commit: a step commits after its model call returns, and no row holds the
  call's own time, so it is the due time of the messages that woke it, no earlier than the actor's
  previous commit and no later than this one; `duration_ms` is the end less that start.
- **`replied` is a final reply** (`reply` not interim) or a child's report (its `to` the parent);
  an interim reply is `said`. `said`'s text is a preview (`PreviewMax`, 160), not §3's 300.
- **A duration** is the loop's recorded `duration_ms` when it has one, else the time between the
  step that made the call and the one that recorded its result; `waited_ms` the time between the
  hold and its decision, both read off the rows' times.
- **`judged`** (V16, V14, 2026-11-11) is put on the activity holding the last step of its window's
  actor in the window (its slice's first actor; for a grade of the whole session, any actor's), its
  `steps` the window's steps of that actor, its `turn` that step's, its `at` when the grade was
  made; `window: {actor, turns, from_step, to_step, whole?}` and the lead say what it judged ("over
  its first turn (step 1)"), and `grade: {id, source, from_pos, to_pos, at}` names the grade by the
  quality module's key. As built first it went on the activity that began at or before the window's
  end, at that activity's end, with no step and turn 0. On the play node's `seed-held-calls` the
  eval's matcher, `{"when":{"actor_ran":{"definition":"front"}},"once":true}`, fires on front's
  first turn, its boot (`actor_ran` matches every turn of the definition,
  `module/quality/match/stream.go` and `whole.go`, whatever woke it): the act was in the right
  activity, and what was wrong was its missing steps, turn and words. A turn that handled a
  person's message is the vocabulary's `message_arrived {kind: user_msg, root}` (a root's only);
  whether `actor_ran` should skip a boot turn is the owner's to decide. A judgement is not
  bookkeeping.
- **Copies are told in words** (V17): an agent's heard entry, its own outbox entry delivered to a
  listener and a relay's re-emission are `copy: {kind, type, from, from_kind}`, "Copied a message
  from a user to watcher", and a copy read is bookkeeping.
- **Quiet runs carry their words** (V12, `lead`), and the view counts its activities (V13,
  `total: {activities, mechanical}`, from the kept assembly).
- **Every framework message kind has words** (2026-11-11): an operator's inbox control ("An
  operator set front to refuse customers: “…”"), the door's refusal record, any wake of the
  framework's; `heardKinds` classifies each kind domain declares, and a test fails on one without.
- **A refusal at the door is a ledger event** (2026-11-11): the edge refuses the post
  (`usecase.PostMessage`), and its only row was the refusal's record (`inbox_refused`), at most one
  pending per actor and naming no one. The door appends `refused_at_door {participant, role,
  reason, message, at}` per refusal through `Steps.AppendEvents`, outside any step, never the
  refused text; the view tells it as a `refused` act on the actor's activity in progress or the
  next, whose step counts it. Nothing changed on `domain.Step` or the kernel's store.
- **The final reply is told once** (2026-11-11): a model call whose text is the reply reads "Asked
  the model → replied", the `replied` act carrying the text.
- **`?actor=`** was added (the CLI's `--actor`), so a page of one actor's activities pages by them.
- **The ledger rows' speaker.** A consumed message's row carries no speaker on the node's stores,
  so a row's `consumed[].speaker` is its message row's (the fix landed with this wave).

**What the rows do not hold, so the view does not say.**

- **What an app's own message type means.** A send is told with its type as written; the
  framework's types have words of their own (boot, child_report, child_event, terminate, unpark, a
  participant's joining). A label per app type is left out (§3: until a printout shows the need).

**Left out, and why.** A follow (`?follow=true` streaming activities): nothing asked for it. A
needs kind `connection` is served from the held call (`HeldCall.Connection`) but no fixture
exercises the connections module's hold. The whole ledger is read per request (the page, the
links and the turns need every row from the start); a long session's read is as long as its
ledger. Since 2026-11-11 (AF) the assembly is kept once per session and ledger head
(`usecase.ActivityBooks`, built in the root, 256 MB of books a node by an estimate since 2026-11-14, the least recently read going first; `docs/2026-11-13-design-activity-assembler.md` §8, decision 8):
`view/ledger`, the step read and `view/activity` (without grades) read only the rows past the kept
head and assemble again only when the head grew or what the assembly reads beside the rows moved
(the actors' status, epochs, held calls and whether a turn is receiving, the participants, the
parks and retries); a closed session is assembled once. A purge forgets its session
(`PurgeSession.Forget`), and an entry is keyed by the session's creation too. The better answer,
the loop stamping a step with its activity at the write, is not built.

