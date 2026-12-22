# Evals, second design: judgements by predicate

**Design · accepted · written by the owner with Claude sessions.**

**Status: agreed with the owner, 2026-11-08** (drafted and revised three times
that day; the decisions are logged in §8). Supersedes the model of
`docs/2026-10-21-design-eval.md` §4; the kernel's gains in that brief (§5: the forked
session kind, overlays, intercepts, the until, import, the tool handler's hooks)
stand, and the judges, the simulated user, the probe and promote are re-homed,
not rebuilt. Its first wave, the matcher and the grade, is built (§10); the rest
of the realignment follows in waves, and the console's evals pages
(`docs/2026-11-07-design-console-pages.md` §3.7.5) take its nouns.

## 1. What went wrong

The first brief made an eval an **exam**: a set of cases the agent is made to sit
(each case a situation at a step with its own checks), a run the sitting, a trial
one answer, a judge the marker. Built, it does what it says. Two things were wrong
with what it says.

In the world, an eval **grades what happened**. Ours could not: it could only
re-run a situation and grade the re-run. "How did the triage sub-agent do this
week on real sessions?" had no answer, and the console's design kept reaching for
one ("accuracy on the latest sessions") that the model could not give.

And it located every judgement by a **pointer**: a case said *at step 20 of
session 0ee4, these checks*; a run said *this judge*. The author had to know the
step, and had to know that the step was an instance of the thing being tested.
The question was never "at which step"; it was "**when this condition occurs**,
was the outcome good?" A pointer is one place someone once saw the condition. A
predicate is the condition.

Everything below follows from putting the predicate where the pointer was.

## 2. The model in one paragraph

An **eval** is a question you can ask of any ledger: *when this happens, was it
good?* Its **matcher** finds the moments; its **judgements** score each one; its
**grade rule** folds them into one number, a **grade**, so grades add up: a mean
and a count over any window of time, any revision, any arm. A **monitor** asks
evals of live sessions, by policy (which sessions, how many, which evals, and
when). A **probe** is the what-if: at this step, with these changes, what would
have happened? An **experiment** is the probe made formal: a hypothesis that a
**candidate** (a change to the configuration on a base revision) is better *when
this happens*, with the **cases** gathered by that condition as its examples (its
own, each tuning or confirmation), the evals that decide, its **runs** (the cases replayed under
the candidate and the baseline, each **replay** graded by every eval that
matches), and a conclusion: **promote** the candidate, staging its overlay into
the draft so that publishing makes the revision, or abandon it. A **benchmark** is the other owner of cases: a named set run against every new
revision the same way, with no hypothesis, its score tracked over time (a drop is a regression), before the operator points an ingress
at it.

Two axes:

|  | offline (replayed cases) | online (real traffic) |
|---|---|---|
| one | probe | a live session, looked at |
| many, compared | **experiment** (its runs) | the monitors' grades, read per revision |

Evals and monitors are orthogonal to that table: an eval grades a moment wherever
it occurs (a live session, a replay in a run, a probe); a monitor says which live
sessions get graded, and when. Nothing else judges anything. Two revisions behind
one ingress, graded by monitors and read side by side, is a thing the operator
does for their own reasons; Arbor shows the reading and gives it no noun (§9).

## 3. The entities

| Entity | What it is | Owns | Lifetime |
|---|---|---|---|
| **Eval** | a matcher over a ledger (when it applies, and the slice it applies to), the judgements of that slice (checks: deterministic assertions; at most one judge: an agent with a rubric), and the grade rule that folds them into one number | a name, a note (what it tests and why), the matcher, the judgements, the grade rule | the app's; versioned (an edit is a new version; grades record the version) |
| **Grade** | one eval's verdict on one moment of one ledger: the slice (from, to), each judgement's result, the scalar (0..1), any further named measures the judge reported, the cost of judging it, the eval version | nothing; a row | kept; the unit every aggregate sums |
| **Monitor** | a binding of evals to live sessions: a filter (ingress, revision, partition, labels), a sample (a rate, a ceiling per hour), the evals it runs, and a **trigger** saying when a match is graded (on the match; after a delay since it; when the session goes quiet; at close) | the policy | the app's; on or off |
| **Case** | a kept slice: the ledger up to the slice's start as a prefix, the slice itself as the original outcome, the intercepts recorded in it (so the slice's tool calls can be stubbed from the record), and where it came from (the grade that found it, or the probe that kept it) | the prefix (the module's archive file), the record | immutable; deleted explicitly; owned by one experiment or regression; keeping it into another copies the row, the prefix shared by its hash |
| **Benchmark** | the other owner of cases: a named set of them about one thing (a note says what it measures and why), scored once per revision (a run may score several revisions, one row each); its **score** one scalar per revision, the mean of all grades over the run, read against its two **bands** (good ≥, acceptable ≥; defaults 0.85, 0.70), so a drop is a regression and a hard benchmark may sit acceptably in yellow; a case may be kept as a regression check for a fixed bug; a flag to run it on every new revision | the list, the note, the bands | the app's; edited |
| **Candidate** | the change an experiment proposes: an **overlay** of configuration keys on the experiment's base revision; numbered within its experiment (`c1`, `c2`, …) and **immutable**: a tweak is a new candidate, so every run's summary keeps describing what it ran. Never a revision itself: the base is the experiment's, and promote stages the overlay into the draft, whose publish makes rN | the overlay | proposed → run → **dropped** ("that didn't work; tweak and rerun": hidden by default, kept in the run history) or promoted; the experiment concludes when one is promoted or all are dropped |
| **Experiment** | the formal what-if: a question in a sentence; a **base** revision (the configuration as served: the baseline every delta is against) and one or more candidates, each an overlay on that base; the **gather** (an eval's matcher plus bounds: window, revision, ingress, labels, a saved find-matches query, re-run to grow the examples); its cases, each tuning or confirmation; the evals that decide and the **objective** (which evals' means, weights, cost); its runs; the conclusion | the candidates, its cases, the objective, the runs, the conclusion | proposed → testing → concluded (promoted or abandoned); the record kept |
| **Run** | one execution of an owner's cases under **arms**, which are what the owner compares or measures: a probe's one change (and, if asked, the base with no change); an experiment's base and its candidates; a benchmark's revisions, **one by default** (the run a new revision triggers), several when asked (a backfill, a re-measure after an eval's version changed, two release candidates), each arm landing on its own row of the benchmark's history. It decomposes the same way whatever the owner: a run row (owner, arms, policy, status), a replay per case × arm, grades per replay; an arm's result is the aggregate of its replays' grades, so a benchmark's history is keyed by (benchmark, revision) and reads the newest run that scored that revision. A policy (parallel, repeats, keep replays); a summary ranked by the owning experiment's objective; a benchmark's run has no ranking, its arms are measured, not compared; a probe's has no footer | its replays and their grades, the summary | planned → running → done, failed, cancelled |
| **Replay** | one execution of one case under one arm (a revision, or a revision with a candidate's overlay): a session of kind `replay` forked from the case's prefix, the case's intercepts, an until (the slice's extent by default), then graded by every eval whose matcher fires on it | the session (purged after unless kept) | born by a probe or a run |
| **Probe** | the ad hoc what-if: a live session (or a case), a point, a change inline; the owner-less run: one case, one arm (the change), read against the original transcript, with the base as a second arm when asked (to tell the change's effect from replay nondeterminism); graded by every eval that fires; nothing kept unless the author keeps a case or formalises an experiment | its run | the author's; kept until dropped |

What is **not** an entity:

- **A judge.** An agent definition with a rubric, in the app's bundle or shipped by
  Arbor (`arbor-evals`); an eval names one as its judgement. Unchanged.
- **A variant.** Renamed **candidate**: the old word said *one of several*, the
  job is *the change I hope is better*, and the console kept reaching for
  "candidate" on its own. A candidate lives inside an experiment; there is no
  standalone list of them.
- **A trial.** Retired: it meant one execution, and reads as the clinical thing.
  One execution is a **replay**; the session kind is renamed with it (cheap under
  the no-compatibility rule, and the word should be one).
- **A set, a suite.** Neither: a case belongs to one owner, an experiment (its
  examples) or a benchmark (the standing set), and keeping a case into another
  owner **copies** it: the row is small and the prefix, stored by its hash, is
  shared, so there is no unit of reuse to name for two owners. A run belongs to
  an experiment or a benchmark (the first brief let a run belong to no set; now
  a run names its owner or it is a probe).
- **A purpose on a run.** Retired: probe, run, experiment and monitor are
  different things, not one thing with a flag.
- **An online experiment.** Two revisions behind one ingress is not an experiment
  in Arbor: the operator reads the monitors' grades per revision on the ingress's
  page and moves traffic for their own reasons. If it gains a noun later it is a
  *canary* or a *traffic experiment*, and it is theirs (§9).
- **Bench, occurrence.** Earlier drafts' words for the run and the grade; dropped.

### 3.1 How they connect

```
Candidate ── overlay on; promote ───▶ Revision ◀── targets ─── Ingress
    ▲                                       ▲                     │
    │ arms (n;                              │                     │ opens
    │ baseline rN)                          │                     ▼
Experiment ── its cases (1:n) ─────▶ Case   └───── pinned ──── Session ◀── picks ── Monitor
    │ gather: a matcher + bounds      │                           │ graded,            │
    │ concluded: promoted | abandoned │                           │ a slice  runs (m:n)│
    │                                 │ replayed by               │ at a time          ▼
    ├── runs (n) ──▶ Run ─ makes ─▶ Replay ───── graded ─────▶ Grade ◀──── 1:n ───── Eval
    │                                 ▲                        slice · judgements    ▲
    │                                 │                        scalar · measures     │
    │                Probe ─ makes ───┘                        cost · eval version   │
    │                  formalize ▶ an Experiment · keep as Case                      │
    └────────────── decides by (m:n); the objective weighs their means ──────────────┘
```

Three regions. The **top row** is what exists today, catalog and kernel: a
candidate is an overlay on its experiment's base revision and, promoted, its
overlay goes through the draft into a new one; an ingress targets a
revision or a weighted split; a session arrives through an ingress pinned to a
revision. The **right column** is judging: a monitor picks sessions and runs
evals; an eval yields grades. The **left** is the experiment as the hub of the
offline work: it owns its candidates and its cases, which it gathers by a
matcher, it runs them, and it decides by evals it names. A probe sits beside it,
making replays with no container, and *formalize* is its exit. The **grade is the
join**: a replay is graded exactly as a session is, so a run's summary and a
monitor's trend sum the same row. A benchmark (not drawn) is the other owner of
cases, run against a new revision the same way; a case kept into it is a copy.

```mermaid
erDiagram
    EXPERIMENT }o--|| REVISION : "base (the baseline)"
    CANDIDATE }o--|| REVISION : "overlay on (its experiment's base)"
    CANDIDATE |o--o| REVISION : "promoted: its overlay, through the draft, becomes"
    INGRESS ||--|{ REVISION : "targets (one, or a split)"
    SESSION }o--|| REVISION : "pinned to"
    SESSION }o--|| INGRESS : "arrived through"
    EXPERIMENT ||--|{ CANDIDATE : "proposes (the arms beside its base)"
    EXPERIMENT ||--o{ CASE : "owns (its examples; tuning or confirmation)"
    EXPERIMENT }o--o{ EVAL : "decides by; the objective weighs"
    EXPERIMENT }o--|| EVAL : "gathers by the matcher of"
    EXPERIMENT ||--o{ RUN : "runs"
    BENCHMARK ||--o{ CASE : "owns (the standing set; a copy when kept from an experiment)"
    BENCHMARK ||--o{ RUN : "runs, against each new revision"
    RUN ||--o{ REPLAY : "makes"
    REPLAY }o--|| CASE : "of"
    REPLAY }o--|| CANDIDATE : "under"
    PROBE ||--o{ REPLAY : "makes"
    PROBE |o--o| EXPERIMENT : "formalised as"
    PROBE |o--o{ CASE : "kept as"
    MONITOR }o--o{ SESSION : "picks (filter, sample, trigger)"
    MONITOR }o--o{ EVAL : "runs"
    EVAL ||--o{ GRADE : "yields, one per match"
    SESSION ||--o{ GRADE : "graded, a slice at a time"
    REPLAY ||--o{ GRADE : "graded the same way"
    GRADE |o--o{ CASE : "kept as"
```

What is deliberately absent: an edge from case to eval. A case is a fixture; *any*
eval whose matcher fires grades its replay, and an eval that fired on the original
and not under a candidate is itself a result the run's summary counts ("fired on
9 of 12"). And an eval knows nothing of where it runs or who decides by it: its
only edge outward is to its grades.

## 4. The eval, in detail

**The matcher.** A predicate over a ledger, evaluated as the ledger is read, that
yields zero or more **slices**: `(from, to)` positions. It has two parts:

- *when*: the condition. An actor of definition D ran (its turn is the slice); a
  tool T was called (the call and the step that consumed its result); a message of
  kind K arrived at root R (the turn it woke); a cap fired; the session closed
  (the whole ledger is the slice); **a label `k` was set to `v`** (the step that
  set it; or the whole session). Compound with `and`, `or`, `not`. A small, closed
  vocabulary over what the ledger records, not a query language; new conditions
  are added as the ledger gains kinds.
- *scope*: what is graded, and what the judge may read to grade it. The
  **window** is the part being judged: the condition's natural slice by default
  (the turn, the call, the whole session), widened when asked (the subtree's turns
  until the parent's next step; N steps past; to the session's close). The
  **context** is what the judge sees around it: by default **the whole ledger up
  to the window's end**, rendered as a transcript with the window marked as the
  part to judge, narrowable (the last N turns; this actor's turns only) to save
  tokens on long sessions. Checks read the window only. A judge without context
  grades wrong, and a wrong grade costs more than a long prompt, so the default
  is everything before. *Once* limits an eval to its first match in a session,
  when the question is "did this happen well" rather than "how well each time".

**The label is the extensible condition.** The vocabulary can only say what the
kernel saw: an actor ran, a tool was called. What the *app* saw ("this became a
refund dispute", "the customer is angry", "a purchase was made") only its own code
or its own model can decide, and a label is how it says so: a label is committed
by a step (`domain.Step.Labels`, validated against the bundle's label schema), so
"label set" is a position in the ledger like any other condition. When the
vocabulary cannot express the condition, the actor labels it. One pattern follows
and needs no mechanism: an actor may set a label whose only purpose is to ask for
judgement (`review=needed`); that is the app opting in, a pointer by choice.

**How it is evaluated.** Not as SQL. The matcher is a small expression tree over
a closed vocabulary, interpreted in Go over a ledger read as a stream of steps;
the same interpreter serves all three readers: a monitor, fed each step as a
session commits it (so a match is known the moment its slice completes); a
replay, read once at its end; and the search over history. Only the search
touches the database with a query, and only to **prefilter** on what is already
a column: app, revision, ingress, partition, labels, open or closed, a time
window. Every ledger that survives the prefilter is then read and matched in Go.
The vocabulary therefore never has to be expressible in SQL, and adding a
condition is adding a case to the interpreter, not a column. A session already
archived is read from its archive file, which is what bounds the search in time.

The slice's start is also the **fork point** for a replay of a case made from it:
the replay begins just before the condition's turn, so the candidate's change is
exercised where the eval looks.

**The judgements.** Each a function of the window to a verdict or a score:

- *checks*: the canonical assertions over the four slots a step commits (a tool
  called with these arguments, state holds this, the outbox says this, cost under
  this), as in the first brief §7.1, now written against the window, not a case;
- *a judge*: an agent with a rubric, run as its own replay-kind session over the
  context with the window marked (and, when comparing, over two), its answer
  read from its ledger. The answer is **one or more named scores** (`accomplished:
  0.9`, `sentiment: 0.4`): the grade rule names which is the grade; the others are
  **measures**, kept on the grade row, aggregated the same way (a mean and a count
  over time, by revision, by arm), charted beside the grade, never gating. One
  judge call, one grade, any number of readings;
- *the simulated user* stays a replay option (a case whose window includes the
  participant's turns can put an agent in the seat), not a judgement.

An eval has any number of checks and **at most one judge**. Two rubrics are two
evals, or one judge answering with two scores; this keeps the grade rule one
sentence and the cost of an eval legible: checks cost nothing, so **an eval
costs one judge call per match**, and a monitor's spend is matches × sample.
Every grade records what its judge cost, every eval shows what it has spent, and
an eval with no judge is the default to reach for. Where the condition recurs
("when triage runs", five times a session), *once* or a narrower condition is the
author's lever; the monitor's ceiling is the operator's.

**The grade rule.** Every grade is **one scalar in 0..1**: a verdict is 0 or 1, a
judge's score is normalised. The eval's rule folds its judgements into that
number. The default, and the only rule until someone needs another: *checks gate,
the judge scores*: any failed check is 0; otherwise the judge's named grade
score; no judge, 1. Because every grade is one number on one scale, the aggregate
is always the same thing, a **mean and a count**, over whatever grouping the
question needs: eval × revision × window (the matrix cell, the trend line), eval
× arm (a run's summary). A threshold on the mean is where "passing" per revision
comes from.

An eval has a grade rule and **no objective**. The rule says how its own
judgements become one number; an objective says how several evals' means are
weighed against each other and against cost, and that belongs to the experiment,
because "better" depends on what is being compared.

**When a monitor grades.** A session's end is not a moment Arbor can count on:
a support thread idles for days, a relay root never closes. So the eval's matcher
says *where* in the ledger a grade is taken and the monitor's **trigger** says
*when in wall time*, and the trigger is the monitor's, not the eval's: the same
eval can be run by an alerting monitor on the match and by a quality monitor a day
later. The trigger is one of: *on match* (the window is complete; grade it now),
*after* a duration since the match (24h: the window, and whatever the scope adds,
as the ledger stands then), *quiet* for a duration (no step for 2h), *at close*.
A session that closes before a delay elapses is graded at close; nothing waits
on a closed session. Each match has its own clock, so a condition met twice is
graded twice. A scope that reaches "to the session's close" under an earlier
trigger grades the ledger so far and says so on the grade.

**The experiment is a loop.** Propose a candidate, run, read the summary, drop
what did not work, tweak as a new candidate, gather more cases, run again; the
experiment concludes only when a candidate is promoted or the author gives up.
Three things keep the loop honest. Candidates are immutable (above), so the
history reads as a lineage: what was tried, in order, and what each run said. A
run records the version of every eval it was graded by, so two runs measured
with different rulers say so in the summary. And the **holdout** (the
first brief's, kept as the experiment's policy) is the guard against "run until it agrees
with me": a share of the cases is never replayed while iterating and is graded
once, when the author asks for the verdict, so the conclusion reports the
holdout's grades beside the tuning cases', and anything that calls an experiment
*ready* reads the holdout, not the tuning set.

**Why the predicate changes the cases.** A case is a slice an eval *provably*
matched. Gathering is the experiment's job: *this went wrong → a probe shows a
change helps here → formalize → the gather names the condition (an eval's
matcher, bounded) → find the other sessions it matched → keep the ones you want*,
and they are the experiment's cases. Re-run the gather and the list grows. A
case may be matched by several evals and kept by several owners; each keep is
a row of its own over the one prefix. When an experiment concludes, its cases
can be kept into a benchmark:
the examples that proved the change become the tests that protect it.

## 5. The flows, as jobs

| Job | The flow |
|---|---|
| What would happen at step 20 if…? | a probe; keep as case, or formalize |
| I think this change is better when X happens | formalize the probe as an experiment → candidate, gather (the eval's matcher + bounds) → keep matches as its cases → run against the baseline → the summary by its objective → promote or abandon |
| Something went wrong; stop it happening again | write the eval (the condition; what good looks like) → it grades the live sessions through a monitor → when a fix is tried, an experiment gathering by that eval |
| Is the new revision safe to serve? | the benchmarks run against rN (a row each; read against the rows above it) → green, or yellow where yellow is the accepted state → point the ingress at it, or move the label |
| How are real sessions doing, and only where X happened? | a monitor running the evals over live sessions; the eval's mean in time, by revision; its measures beside it |
| Which of the two revisions behind this ingress is doing better? | the monitors' grades grouped by revision on the ingress's page; the operator moves the traffic (not an experiment; §9) |

Every grade in every row is an eval firing on a slice because its matcher
matched. The author never says where.

The benchmark is a run, not a gate on the ingress: there is no shadow traffic to
test against, so the question "is rN safe" is answered offline, against the
benchmarks marked for it, and the operator then changes the ingress or the label
themselves. The console shows the answer beside the revision; it does not block.

## 6. What this asks of the module

- The **matcher**: its vocabulary (including the label condition), *once*, the
  window and the context, and its evaluation over a ledger (live, as a session
  commits, for monitors; over an archive or a kernel read for finding matches and
  for replays). The one new mechanism.
- **Grades** as the unit of result, replacing the result-per-cell; a run's cell is
  the grades of one replay; every aggregate a mean and a count over grades; the
  judge's named scores, one the grade, the rest measures.
- The **grade rule** on the eval; the objective on the experiment.
- **Monitors**, with sampling and ceilings (judges cost money), a place to
  record what they graded, and the trigger: a match under a delayed or quiet
  trigger is a **due grade** in the module's store (session, eval, match, due
  at), fired by a node service under a lease the way the schedules module fires
  a tick, so one node grades it, a restart resumes it, and a session's close
  pulls its due grades forward.
- **Experiments** as the container of the offline work: candidates (the variant,
  renamed; numbered, immutable, droppable), the gather (a saved find-matches
  query, re-run to grow its cases), its cases with their holdout share, the evals it
  decides by and the objective, its runs (each naming the candidates it ran and
  the eval versions it was graded by), the verdict (the holdout graded on
  demand, reported apart from the tuning cases), the conclusion; *promote*
  stages the winning candidate's overlay into the draft as today.
- **Finding matches** as a route of the module (`POST …/evals/{eval}/matches`: the
  prefilter's bounds — window, revision, ingress, labels, open or closed — and a
  limit; paged; each hit a session, a slice and a preview), and **keep** taking
  chosen hits into cases of an experiment or a benchmark. An experiment's gather is this query, saved.
  The CLI and the console assemble the query, read the hits, and keep what they
  choose; neither holds the matcher.
- **Benchmarks** as the standing owner of cases (a case has one owner; keeping
  it into a benchmark copies the row, the prefix shared by its hash; tuning or
  confirmation is the case's own attribute), with a flag that runs the benchmark
  against every new revision; its score per revision (one scalar) and its two
  bands; a view of benchmarks × the last N revisions (score, band, run state) for
  the console's heat map.
- **Runs** always naming their owner (an experiment or a benchmark), ranked by their experiment's objective when they
  have one; the purpose flag gone.
- **Probes** gaining *keep as case* and *formalize* (a new experiment with the
  probe's change as its candidate and the probe's point as its first case).
- **Grades by revision** as a view for the ingress's page: the monitors' grades
  grouped by the session's ingress and revision.
- Retired: checks on a case, the judge on a run, the purpose; the words *trial*
  (the session kind becomes `replay`), *variant*, *set*, *suite*.
- Kept as they are: overlays, intercepts, the until, import, prefixes as archive
  files, judges as agents, the simulated user, repeats and holdout as run policy,
  the tuner's space on the run.

## 7. What this asks of the console

The evals pages keep their layouts and change their nouns: the live matrix is
live revisions × evals, a cell *the mean grade and its count for this eval on this
revision*, from monitors (real sessions); the eval's page leads with its matcher
in plain words and shows its mean over time and over revisions, its measures
beside it, and what it has cost; monitors get a list and a page (the filter, the
sample and the trigger in plain words; what they graded, and what is due);
benchmarks get a list and a page (their cases; the flag; their latest run
per revision), and Revisions a column for their latest answer on each revision.

**Experiments** become a page of the app (the owner's first ask, 2026-11-08): the
list (open and concluded; the question, the candidate, the latest run's verdict
against the baseline), and the experiment's page with its children: the
candidate's diff against its base, the gather and its cases, the evals it decides
by, its runs (the old run's grid), a cell (a replay's grades, two columns: the
original left, the candidate right), the conclusion. *Promote* lives here, on a
concluded experiment. The Variants tab under Revisions goes; the probe's page is
the cell's with *keep as case* and *formalize*. The ingress's page shows, per
target revision, the monitors' mean grades over the sessions that arrived through
it; how to lay that out is the console's question.

## 8. Decisions

The questions this brief was drafted with, and how the owner closed them
(2026-11-08):

1. **The container of the offline work.** First drafted as a *bench* (suite ×
   variants) with *experiment* reserved for the online A/B; then the run of a
   suite. Closed as the **experiment**: the owner's framing from the start ("an
   experiment is a workflow: try these variants against real-world cases that
   match the action, judge them, promote"), which holds the change, the
   condition, the examples, the deciding evals, the runs and the decision in one
   place. The online A/B is not an experiment in Arbor.
2. **Monitors: on close only, or also live?** Neither alone. A session's end
   cannot be relied on, so the monitor owns a **trigger** (§4).
3. **One matcher or several?** One, compounding with `and`, `or`, `not`;
   interpreted in Go, never mapped to SQL; one grade per match; at most one judge;
   *once* and the monitor's ceiling bound the spend.
4. **The judge's view.** The whole ledger before the window by default,
   narrowable; the judge may answer with several named scores, one of them the
   grade, the rest measures.
5. **Finding matches.** A module route; how far back is the query's window; the
   CLI and the console assemble the query, interrogate the hits and keep the ones
   they want. The matcher lives in one place.
6. **The words.** *Variant* → **candidate**; *set* and *suite* → none (a case has one
   owner, an experiment or a **benchmark**, and is copied between them: the
   standing set run against every new revision with its score tracked over time;
   *regression* was considered and kept as the reading, a drop in a benchmark's
   score or a case kept as a regression check; *validation* rejected because in
   ML it names the holdout);
   *trial* → **replay**; *bench* and *occurrence* dropped; *run* kept for one
   execution of an experiment's or a benchmark's cases; *experiment* the formal what-if, offline.
7. **Regression.** A benchmark scoring a new revision, one row of its history, read as a regression when the score drops against the rows above; a run may score several revisions at once (backfill, re-measure, release candidates), and arms are revisions, never candidates (a candidate is promoted first; nothing serves the revision until the ingress is pointed at it). The operator
   changes the ingress or the label themselves; nothing blocks.

## 9. Later

**Traffic behind an ingress.** Two revisions behind one ingress, each graded by
monitors, is already a reading: the grades carry the session's ingress and
revision, so "which target is doing better" is a grouping, shown on the
ingress's page. It is the operator's own exercise, not an experiment in Arbor;
if it ever wants a record of its own (the split written through the draft, the
arms, a conclusion, kept after the split is gone) the word is *canary* or
*traffic experiment*, and it is theirs.

**The tuner.** The owner's end state (2026-11-08): "I want the LLM to
continuously tweak until we reach our quality goal." The experiment is already
the loop (§4); the tuner is an agent in the author's seat: given an experiment
with a **goal** (the objective's mean on the holdout, a threshold), a **space**
(the configuration keys it may vary and their ranges: the first brief's space,
kept on the run) and a **budget** (replays, or money), it proposes a candidate,
runs, reads the summary, drops and proposes again, and stops at the goal or the
budget, leaving the experiment for a human to promote. The first brief's E7 tuner
agent, re-homed; it adds no entity, and every step it takes is visible on the
experiment's page as a candidate and a run like any other.

**Shadows.** Not in this build, recorded because the model admits it without a
new noun and the owner wants it (2026-11-08: "a killer feature… alien tech"). A
**shadow** is an experiment's candidate graded on live inputs while serving
nothing: when a live session reaches a fork point (the experiment's gather picks
it, sampled), the module forks the session's prefix under the candidate exactly
as a replay of a case does, except that the case is being made from the session
as it runs. The candidate produces its next step; the original produces its own;
the evals grade both and the experiment's summary compares them on the traffic of
today. The promotion question ("would the candidate have done better here?") is
answered before it serves a request. Three depths, each a policy of the
experiment:

- *one step*: only the model call runs. The candidate's decision (its text, the
  tool it chose, the arguments) is graded against the original's at the same
  point; no tool executes. Cheap, safe, and most of the value: it is the model's
  judgement that changed, and this measures the change on real inputs. Its
  cadence is the experiment's: at the fork point only, or **in lockstep**, at
  every step of the window: the candidate is asked at each of the original's
  branch points what it would have done from the original's prefix, each answer
  graded, all of them one shadow record for the session, so the reader sees where
  the two agree and where they part. The caveat is the owner's: after the first
  divergence the candidate is being asked about a path it would not have taken,
  so lockstep measures the quality of each local decision, not the outcome the
  candidate would have reached; the record marks the first divergence and reads
  differently after it.
- *the window, from the record*: the candidate runs through the eval's window,
  its tool calls answered from what the original's calls returned (the
  intercepts the case mechanism already records, `docs/2026-10-21-design-eval.md` §5). A
  call the original never made (different arguments, a different tool) has no
  record: the shadow stops there and the grade says how far it got, or it is
  answered by a mock.
- *the window, with mocks*: a tool declares how it answers when shadowed (a fixed
  reply, a function of the arguments, "refuse"), so the candidate can diverge
  from the original and still finish the window without touching the world. This
  is the mechanism the owner named ("mocking with tools"); it is the shipped
  tool's own declaration, not the eval's.

What it needs beyond this brief: the fork at a live step (fork exists; forking
while the original continues is new), the intercept record read while it is
being written, the mock face on a tool, and the sampling so it costs what the
operator says. A shadow's grades are grades; nothing downstream changes.

## 10. Build

**Wave 1, the matcher and the grade (built 2026-11-08, branch `e2a`).** The one new
mechanism of §6 and its unit of result, inside the evals module, beside the run, the
variant, the set, the trial and the probe, which are untouched until the next wave
renames and re-homes them.

- *The matcher*, `module/evals/match` (it imports domain only, like the checks):
  the vocabulary of §4 as a JSON tree (`Parse`, refusals `req.invalid.matcher` with
  a detail per field), `once`, the window (`extend`: `subtree`, `steps` with a count,
  `close`) and the context (`turns`, `actor`). One interpreter with two readers:
  `Stream` (fed an entry at a time; a slice yielded the moment it completes, a
  monitor's reader) and `Match` (the whole ledger), held equal by a property test
  over generated ledgers and matchers. `Transcript` renders a slice's context for a
  judge from the canonical reading compare uses, the window marked.
- *The label condition* needs the ledger to say where a label was set: the runtime
  now keeps the labels a step set as its `arbor.labels` note (`domain.LabelsNote`),
  as it keeps the state's hash.
- *Checks against a window*, `check.WindowSide`: the steps between two positions,
  the window's actor the default subject; a state check of an actor that stepped
  past the window is na. The case-based `SideOf` stays for the run.
- *The eval and the grade* in the module's store (`evals_eval`, `evals_grade`;
  memory, SQLite, Postgres, the contract suite). An eval is versioned; a grade is
  keyed by its eval, version, session and slice, so a regrade replaces it. Every
  aggregate is `evals.Aggregate`: a mean and a count by revision (in windows of time
  when asked) or by arm.
- *Grading a ledger*, `Module.GradeLedger` (and `GradeSession`, which reads the
  session through the host: a live read, or the archive file of an archived one).
  The judge is re-homed: a session of the judge's app fed the context with the
  window marked, its answer named scores; `arbor-evals` ships `grader` for it
  (version 0.2.22). Its first consumer is `POST …/evals/{eval}/grade`.
- *Routes and CLI*: `/v1/apps/{app}/m/evals/evals` (list), `/evals/{eval}` (get,
  put, delete), `/evals/{eval}/grade`, `/evals/{eval}/grades` (paged, with the
  aggregate); `arbor eval put | list | get | rm | grade | grades`.

Where this wave chose and the brief was silent: a `not` is only an `and`'s later
operand; `and` keeps its first operand's slices that a slice of each other operand
overlaps, of the same actor unless either is the whole session's; a call's slice
runs from the step that recorded it to the end of the step that took its result; a
cap's and a label's slice is their step's write; the fork point is the end of the
write before the condition's turn; `once` is the first match in the ledger (by
start); a window's `subtree` of a root reaches the close; a window that reaches past
the end of an open session's read is graded so far, `partial`; the judge's scores are
0 to 1 as answered (anything else is the judge's error, the grade taken with no
value); an eval with a judge naming no agent is the shipped grader's, so an app's own
agent named `grader` is never shadowed; a failed check asks no judge.


**Wave 2, the entities and the loop (built 2026-11-08, branch `e2b`).** The module
renamed **quality** first (`module/quality`, `apps/quality` as `arbor-quality`, the CLI's
`arbor quality`, labels `quality.*`, tables `quality_*`, the quality service identity),
the session kind `trial` renamed `replay` (`--replay` on fork and import), then the
entities of §3 in place of the first design's:

- *Cases* with exactly one owner, an experiment or a benchmark; keeping one into another
  owner copies the row, the prefix shared, its `source` the case (or the probe, or the
  grade); its marks, `holdout` and `regression`, the only fields it changes. A slice of a
  session takes the original's grades of it and, by default, the until of its extent.
- *Benchmarks*: a note, the every-revision flag, the bands, the score per revision.
- *Experiments*: the base, candidates `c1`, … (proposed → run → dropped | promoted,
  restore), the cases, the gather (its last run and a skipped set stored for wave 3), the
  deciding evals and the objective, the holdout policy, the conclusion.
- *Runs* as one row for every owner (`owner: {kind, id}`), a replay per case × arm; eval
  versions pinned at the start; the holdout graded once per candidate; the summary per
  arm (score, per eval mean, count and `unfired`, cost, rank).
- *Probes* as runs their probe owns, graded by every eval that fires, kept as a case or
  formalized as an experiment.
- *Grades* carry their `source`; `GET /grades` aggregates by revision, arm or source.
- *Views* under `view/`, each a composition of the module's queries, read at
  `/v1/admin/apps/{app}/view/quality/…` (`docs/2026-11-08-design-console-views.md` §4.1): the experiments'
  rows, an experiment's summary, its candidates and its cases, the benchmarks' heat map,
  a benchmark's page, a run's grid and one cell, the probes.
- *Retired*: sets, suites (never shipped: the benchmark is the word), variants, a run's
  purpose, a run's rubric and preference judges (the grader stays), a case's checks (an
  eval's now). The routes and the CLI are `docs/model.md` §3.4 "Quality"; the console's
  accounting is `docs/console-handoff.md` (2026-11-08).

Where this wave chose and the brief was silent: a probe's point kept takes the
earliest moment past the point that any eval of the app matches as its slice, graded when
it is kept (the grades' source the probe); a case's default until is its slice's extent in
steps; a candidate's holdout is graded once, by the first holdout run that names it; an
abandon drops every candidate left, and dropping the last never concludes on its own;
paging is the module's, by the item's key; an experiment can be deleted, with its cases
and its runs; an experiment's run needs two arms and a tuning case; a benchmark's case
marked held out is still run (the mark is the console's, the score is every case's); a
heat map cell reads the newest done run that scored its revision, and running while one
is in flight; the view of a candidate's best delta is the experiment view's, the
candidates collection the entities; a probe's base arm is its run's first (its
baseline), so the change's replay is compared with it.


**Wave 3, monitors, finding matches and the live views (built 2026-11-08, branch
`e2c`).** The live half of §6, on the quality module:

- *Monitors*: the entity of §3 (`quality_monitor`): an id, a name, a note, on or off, a
  filter (ingress, revision, partition, labels), a sample (a rate, a ceiling of grades an
  hour), the evals it runs and its trigger (`on_match`, `after`, `quiet`, `at_close`, a
  duration for the two that take one); `PUT/GET/DELETE /monitors/{id}`, `on`, `off`, and
  `arbor quality monitor set | list | get | rm | resume | pause | due | graded`, `set`
  changing the fields its flags give (`--ceiling`, `--sample`, `--trigger`, `--evals`, the filter's).
- *The live reading*: a module no bundle declares can follow live sessions all the same
  (`module.SessionFollower`): told of every session about to be written, the quality
  module pins itself on the ones its monitors that are on admit at the open (revision,
  partition, ingress), so it hears them as a declared module does (`SessionOpening`, the
  owed close and delete, the drain). Its node service reads each followed session's
  ledger from a cursor (`quality_follow`, leased to the node reading it) and feeds each
  monitor's evals' `match.Stream` a row at a time; a completed slice whose labels hold the
  filter's is a match (`quality_match`, one per monitor, eval, session and slice start).
  The sample and the ceiling decide at grading time, after the match; per monitor and hour
  the counters (`quality_counts`) keep what its grades cannot say, matched, clipped,
  sampled out and due, read by the day; what it graded and what that cost are its grades,
  whose `source` is `{kind: monitor, monitor}`. A grade's key holds its source (session,
  version, slice start, `on_demand` | `monitor:<id>` | `run:<id>` | `probe:<id>`): an
  alerting monitor on the match and a quality monitor a day later are two grades of one
  moment, each over the ledger as it stood when it was taken, and an on-demand grade sits
  beside them; a regrade from the same source replaces its own.
- *The trigger and the due grade*: `on_match` is due at once; `after` at the match plus
  the duration, `quiet` at the newest row plus the duration (re-armed on each row),
  `at_close` at the close, each with its reason (`after 24h since the match at …`, `quiet
  since …`, `at close`). The same service leases the due grades whose time has come, one
  node grading each, a restart resuming them; a close pulls every due grade of the session
  forward; an archive or a purge waits until the monitors are done with the session.
  `GET /monitors/{id}/due` and `/graded`.
- *Finding matches*: `POST /evals/{eval}/matches` prefilters the sessions on their columns
  and matches each that survives in Go (live, or its archive file), hits `{session,
  slice, preview}` paged; `POST /experiments/{id}/gather/run` runs the saved gather
  without the hits its cases hold or it skipped, recording its last run; `/gather/skip`
  remembers one; `POST /cases {hit}` keeps one (the slice, its prefix, the tool calls its
  window records as stubs, the source the hit). CLI: `eval matches`, `experiment gather
  run` (the setter is `experiment gather set`), `experiment skip`, `case keep --from
  --slice [--eval] --into`, `case add`.
- *The views* of `docs/2026-11-08-design-console-views.md` §4.1 and §5 not built before: `view/quality` (the
  hub: events, component counts, spend by component with the prior span), `view/evals`
  (evals × live revisions, the revisions active ingresses target, `Host.Live`),
  `view/evals/{eval}`, `view/monitors`, `view/monitors/{id}`, `view/sessions/{id}`,
  `view/ingresses/{name}`; an eval gains its `threshold` (0.7) and `readable_n` (10).

Where this wave chose and the brief was silent: a monitor follows the sessions opened
while it is on (one turned on later does not reach back), and an off monitor records
nothing; the label filter is read as the session goes (the labels at the open, then each
step's `arbor.labels` note), a match counting once they hold; the follow reads the
kernel's ledger by position (the ledger has no ephemeral stream, and the matcher reads
every actor's rows), and a node that lost the matcher's state reads the session again
from its start, a match written once by its key so nothing counts twice; a match's
moment is its slice's last row's time; the sample is a draw from the match's key, so a
match is sampled the same way on any node; the hourly ceiling counts the grades taken in
the clock hour; a due grade that could not be taken is tried again a minute later, five
times, then fails; a due grade of a monitor deleted or turned off is dropped; the
counters are kept by the hour and read by the day, and the ceiling counts the monitor's
matches graded in the clock hour; a slice kept with no eval named
is cut at the write before it; a hit's preview is the texts of its window's messages and
outbox entries, cut at 240 bytes; the hub's events are an eval below its threshold on a
live revision with a readable count, a monitor clipped today, a due grade more than five
minutes late, a monitor off whose evals no monitor that is on runs, an experiment's run
done, holdout done or failed in the window, a benchmark poor on the newest revision, and a
probe that ran a minute or more; the windows are `24h`, `72h`, `7d`, `14d`, `1m` (30
days); the trend buckets by the hour for a day, six hours for three, a day beyond.

