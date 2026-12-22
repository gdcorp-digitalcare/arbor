# Evals: the verification pass (2026-10-22)

**Report · stands · written by the owner with Claude sessions.**

> After `docs/2026-10-21-design-eval.md` was built through wave three (K1–K4, S1, E1–E4; main at
> `5896a27`), the owner asked for "really good unit and integ test coverage", starting
> "with assumptions around how things should work and then validate against the real
> code". This is the record. The assumptions were written from the brief and the design
> docs before any test was read, one per line, each something a test can assert; four
> provers (one per area) then found the test that proves each line or wrote one, fixed
> what was small and plainly what the docs say, and reported the rest. A red test was a
> finding, never weakened. Coverage numbers come last, as a check for untested branches.

## The totals

| | count |
|---|---|
| assumptions | 121 (A 14, B 12, C 16, D 17, E 10, F 13, G 10, H 17, I 5, J 7) |
| proven by a test that already existed | 56 |
| proven after a new test was added beside the existing one | 43 |
| proven only by a new test | 14 |
| **fixed**: the new test was red, the code was wrong, the fix is in | **6** |
| **decided**: the test was red against a sentence that read either way; the owner kept the code, the sentence was reworded and a test now says what compare does | **1** (C8, 2026-10-22) |
| **gap**: the docs say the code cannot do it yet | **1** (E10, documented) |
| new tests written | about 75, in Go (unit, coordtest and storetest scenarios, node end to end, integration on Postgres) and vitest |

Every merged tree passed the full gate (lint, unit, web typecheck and vitest, the UI
route test, integration on embedded Postgres and miniredis, build).

## The six bugs the pass found and fixed

1. **A trial's delivery span lacked the kind** (A7, `runtime/pump.go`, `runtime/turn.go`).
   `arbor.kernel.deliver` and its log lines carried no `session.kind`, so a metric built on
   that span would have counted trials. The turn now passes its kind; the sweeper's re-pump,
   outside any turn, passes none.
2. **A mock tool's generated answer ignored the scenario** (B6, `loop/mock.go`). The
   intercept's `generate` path handed the model the case's scenario note; the mock tool's
   path did not, so a mock tool in a trial with `params.scenario` was asked unsteered.
3. **A sent check's audience on an entry no gateway carried** (G4, `domain/canonical_step.go`,
   `module/evals/check`). An outbox entry with no emitted row kept the zero audience, and
   the zero audience means "all", so `to: "all"` passed on a fact published to no one.
   `domain.SentEntry.NoGateway` now marks such an entry and the check gives it no audience.
4. **A broken cell left its trial running** (H7, `module/evals/run.go`). A cell that failed
   after its trial started (a refused given item, a failed wait or terminate) was marked
   failed but its trial was never terminated; the case's purge was then refused
   (`conflict.session_open`, logged only) and the trial lived on, named by its result. The
   cell now terminates its trial before failing, and the case's purge releases a trial
   the way cancel does.
5. **A malformed `arbor eval` flag exited as a failed check** (I4, `cli/eval.go`). A typo in
   `--until`, `--check`, `--intercept`, `--prompt` or `--overlay` exited 1, the same code
   `arbor eval run` uses for a failed check, so CI could not tell a typo from a regression.
   They are `req.invalid` with a field detail now (exit 2).
6. **A probe's fork-incompatible refusal showed as a bare error** (J4,
   `web/src/features/session/fork/forkRequest.ts`). The reading recognised only the
   operator door's `ApiError`; the probe goes through `@arbor/client`, whose failures are
   `ArborError`, so the refusal fell through to the plain error box. Both are read now.

## The one failed assumption, decided

**C8. Compare shows an overlaid prompt as a changed request.** It does not. Compare judges
the four slots a step commits, and the calls slot holds recorded calls, results and
replies (`domain.recordedOf`), never the request's instructions or tools. Two trials of one
build, one with a prompt overlay, compare with no differing row when their behaviour is
the same. `docs/model.md` §2.12 says compare "reads the overlay as a changed prompt or
tool in the slots it judges", which can be read either way. The overlay itself is on the
session view (`params.fork.overlay`), and the prover's new test proves the model's request
carried it. The recommendation: keep compare as it is, since a probe's question is what
the variant *did*, and reword the model.md sentence; if the owner wants the request's
instructions compared, that is a fifth slot or a field on the calls slot, and a change to
`domain.Canonical`. The red test (`TestCompareShowsAnOverlaidPromptAsAChangedRequest`)
is in the kernel prover's report and not in the tree.

**Decided (2026-10-22).** The owner kept compare as it is and had the sentence reworded:
`docs/model.md` §2.12 now says compare never reads the overlay, judges the four slots, and
shows an overlay only through what it changed in a step. The assumption is restated the
way the code holds and proven: `TestCompareJudgesTheSlotsAndNotTheOverlaidRequest`
(`overlay_until_test.go`) forks two trials of one origin at one point, one with a prompt
overlay, feeds each the same line, and shows the compare from that point has no differing
row and no slot line carrying the overlaid text, while the fork's record
(`params.fork.overlay`) and the model's request both carry it.

## Where the code holds differently than the assumption said

These are not bugs; the assumption was imprecise or the docs leave room. Each has a test
now saying what the code does.

- **A2.** Off `--dev`, a fork of a trial that does not ask for a trial is refused
  `auth.forbidden` as a plain fork, although the store would write a trial.
- **B2.** `before` shapes the arguments the handler, a stub and the generator receive; a
  client tool's `before` runs when the client's answer arrives, so the client sees the
  model's arguments (B9, by design).
- **C14.** `until.steps: 0` means "none", as `domain.Until` documents; it is not refused.
  A negative value is.
- **D12.** `recorded` on a `module` or `http` cutpoint is refused `req.invalid.intercepts`
  (the mode enum), not `unavailable.intercept`; only a `kernel:` cutpoint answers
  `unavailable.intercept`. `docs/model.md` agrees with the code.
- **E6.** `unavailable.import_revision` means the node pins no revisions; an import onto a
  revision that does not exist is `not_found.revision`.
- **F4.** A case naming a prefix digest the app lacks is `req.invalid` at field
  `origin.prefix`; `not_found.evals_prefix` is `GET /prefixes/{digest}`'s and the run's
  import's.
- **F9.** The store allows `running → judging`; "judging is unreachable" holds because no
  module code moves a run there (E5 will).
- **I5.** `arbor eval` sits in the Project group of `arbor --help` (it takes `--env` and
  the project's `--app`), not the operator's.

## Findings outside the assumptions (backlog candidates)

Noticed by the provers; none changed that night. All closed later the same day (the section below).

- `httpapi/fork.go` decodes the fork body leniently: an old-style field such as
  `"tools": "stubbed"` is dropped silently instead of refused, against the no-legacy-aliases
  rule.
- The publish warning `modules/unknown-action` tells an author whose role names
  `evals.*` to declare `uses.evals`, which is refused (`script/build/lint_modules.go`).
- No summary is written after a cancel: the progress write needs a running run, and the
  run is failed by then, so cells scored before the cancel never reach the summary.
- `module/evals/types.go` holds the status moves in a package-level map (never written,
  but package state the CLAUDE.md rule is about).
- `tolerate`'s default `through` (the fork position) has no visible effect on a fork at a
  position that is then fed later turns, since turns before the position are copied, not
  re-run; it matters only for a replay from an earlier point with `through` given.
- The console's checks editor accepts a recorded check with both text and arguments; the
  node refuses it ("arguments go with a call").
- `arbor eval probe` takes `close` and `none` as untils beyond its help text; the console's
  probe offers reply, turn, rest and steps; the probe has no `--label` though the route
  takes one; `arbor eval case add` cannot make a fresh-origin case (the API can).
- `arbor eval run` treats any `not_found` on the set lookup as "run the case of that id";
  harmless, since the run's POST then fails with its own error.
- The memory module's import harness check renamed an actor to itself and so could not
  have caught a renaming bug; E5's new test covers the renaming.
- The node's actor and model stats read the fleet's reflections (written on the reflect
  timer); a single-node test must clear `AppStats.Fleet` to read its own metrics.
- `make test` in a fresh worktree needs `pnpm install` first (the client and builder end to
  end tests need `tsc`).
- `docs/2026-10-21-design-eval.md` §9's S1 bullet said `answered: generate`; the mark is
  `intercepted: generate` since K3 (fixed in this commit).
- A pre-existing runtime test is racy under load: `TestASuccessorsHandoverSurvivesACrashAtEachPoint`
  failed once in a full `make test` (never in twenty isolated runs). Its log shows the
  injected commit fault retried in the next epoch and the close committed before the test
  read the status, so "a lost close closes nothing" saw the retry's close. The test, not
  the kernel, needs to hold the retry until it has read. Untouched tonight.

## The backlog closed (2026-10-22, later the same day)

The owner's rule: finish the small things from the current phase before the next, since
they are forgotten otherwise. Every candidate above is closed, each by its own commit,
with the test that was red first; three agents on disjoint files, one gate over the stack.

| finding | closed by |
|---|---|
| the fork body decoded leniently | every route's decoder refuses a field its body lacks (`req.invalid`, a `body` detail `unknown_field` naming it), 25935aa; the one lenient route is named (`PUT /v1/admin/providers/{name}`, a read view put back); the audit of every client body it forced found the console's draft stage sending `app` and the read view's fields, which would have been a 400 on every save: the draft route takes its own wire now, cf0720a |
| `modules/unknown-action` told an author to declare `uses.evals` | the warning says the module is the operator's and the grant does nothing, 9914d98; a test holds the build's list of operator modules to the modules whose routes all need the operator |
| no summary after a cancel | the progress write is allowed on a failed run, so a cell scored as the cancel lands reaches the summary, fb4b2ce |
| package-level `moves` map | a function, 8b51954; a test fails the package on any map or slice variable |
| `tolerate`'s default `through` on a fed fork | one sentence in `docs/model.md` §2.12, 918f262 |
| the checks editor accepted what the node refuses | the editor refuses it first, with the node's own reason, held to `check.Parse` by a Go test over the shared refused rows, 3929453 |
| the probe's untils, `--label`, fresh-origin `case add` | the probe offers six untils in the console, cc64669, and names them in the CLI with `--label`, 9a774e6; `case add --give` makes a fresh case, 8e441e3 |
| `arbor eval run` on any `not_found` | only `not_found.evals_set` means "a case", 2e0263b |
| the memory harness renamed an actor to itself | renamed to a new id, red with the renaming off, 355afcb |
| `AppStats.Fleet` in single-node tests | left as it is: folding a node's live store into the fleet view is a design choice (which node, double counting, which window) and the lag is one reflect interval in production |
| `make test` needs `pnpm install` | a `node_modules` prerequisite rebuilt from the lockfile, 97f346c |
| the racy successor handover test | the test holds the crashed turn's retry until it has read, 2ff2d7f; 16 of 180 before, 0 of 180 after |
| `TestAnEntryNotCursoredIsDeliveredAgainAfterARestart` (found by this pass's gates, twice) | the test stopped the first node before its cursor write had failed, and its injected failure could land on a skip or on the second node; it fails only the delivery's advance and stops after it, 47a15d5; 19 of 120 before, 0 of 120 after |
| the SDK's "flavor" comments | reworded with the drafter at 0.1.5, 1a5fb26 |

## Coverage after the pass (Go, `go test -cover`)

| package | before | after |
|---|---|---|
| domain | 75.4 | 75.4 |
| usecase | 83.4 | 83.7 |
| runtime | 93.7 | 93.6 |
| httpapi | 86.9 | 86.9 |
| archive | 91.4 | 91.4 |
| store/memory | 95.1 | 95.1 |
| store/sqlite | 82.6 | 82.6 |
| store/postgres | 4.2 (integration tag) | 4.2 |
| loop | 90.9 | 90.9 |
| script | 76.6 | 76.6 |
| script/httpmod | 82.5 | 82.5 |
| jsonschema | 92.0 | 92.0 |
| model/chat, responses, anthropic | 90.7, 95.3, 95.1 | same |
| module/evals | 85.0 | 85.9 |
| module/evals/check | 91.7 | 92.1 |
| module/evals/store/memory | 95.9 | 95.9 |
| module/evals/store/sqlite | 83.2 | 83.2 |
| module/evals/store/postgres | 0 (integration tag) | 0 |
| cli | 77.5 | 78.1 |
| root (arbor) | 77.4 | 78.5 |

The numbers barely moved because the agents had written their tests first, as briefed:
the pass added breadth (the Postgres run end to end, the untils' backstop, the recorded
feed, the resume by node id, the harness labels, the console's types against the Go
tags) more than lines. Vitest coverage was not measured (`@vitest/coverage-v8` is not a
dependency; the console's tests went from 855 to 912).

## The assumptions, by area

The provers' tables, as reported. "Proven" cites the test that would go red if the
behaviour broke; "new" names the test written tonight.

### A. Session kind (K1)

| id | assumption | status | test |
|---|---|---|---|
| A1 | a kind is set at creation or fork and never changed | new | coordtest `KindSurvivesTheSessionsLife` |
| A2 | a fork is a trial when asked; a fork of a trial is always a trial | proven + new | coordtest `ForkKind`; usecase `TestForkSession_AForkOfATrialIsATrial` |
| A3 | the open route never sets `kind` from the wire | new | httpapi `TestCreateSessionRouteSetsNoKind` |
| A4 | `GET /v1/sessions?kind=` live by default, trial, any; else `req.invalid` | proven | httpapi `TestFindSessionsAsksForTrials`; coordtest `FindSessionsKind` |
| A5 | store-backed stats never count a trial | proven + new | `TestForkSession_ATrialOutsideDevelopmentMode`; `TestATrialCountsInNoStatsOnANode` |
| A6 | metric-backed stats exclude trials by the facet | proven + new | `TestAppStatsLeaveATrialsMetricsOut`; the node test |
| A7 | every span and log line of a trial's turns carries the kind | **fixed** | runtime `TestTurnTelemetryCarriesTheSessionKind`; `TestEverySpanAndLogLineOfATrialsTurnsCarriesTheKind` |
| A8 | a trial is admitted off `--dev`; a live fork is `--dev` only | proven | `TestForkSession_ATrialOutsideDevelopmentMode`, `TestImportSession_ATrialOfTheArchivedPin` |
| A9 | a partition in `one` or `once` neither refuses nor counts a trial | proven + new | coordtest `TrialIsOutOfThePartitionPool`, `TrialIsOutOfAOncePartition` |
| A10 | outbound opens no cursor for a trial | proven | module/outbound `TestATrialIsNeverPushed` |
| A11 | a closed trial is archived by the next sweep whatever `archive_after` | proven + new | `TestApplyRetention_ArchivesAnEndedTrial`, `…WhateverTheAppKeeps` |
| A12 | the archive header carries the kind; an import takes the command's | proven + new | archive `TestRoundTrip`, `TestHeaderNamesTheDefinition`; coordtest `ImportKindIsTheCommands` |
| A13 | the session view carries `kind`; the old names are gone | proven | grep; `TestTheImportRoute` |
| A14 | the three stores agree | proven | the coordtest scenarios on memory, SQLite, Postgres |

### B. Tools: output, hooks, mocks (S1)

| id | assumption | status | test |
|---|---|---|---|
| B1 | `output` validates every result; a bad live result is `tool.invalid_output` | proven | loop `TestAResultThatBreaksTheOutputSchemaFailsTheCall` and three more |
| B2 | `before` shapes the handler's arguments | proven | `TestBeforeAndAfterRunAroundTheHandler` |
| B3 | `after` shapes what the model reads; the handler's result is kept beside it | proven | same |
| B4 | the hooks run again over an answered result | proven + new | four loop tests; `TestAfterDerivesATrialsStateFromTheStubAsFromTheHandler` |
| B5 | a mock tool is listed and gated by `tools.mock` at the revision check | proven | `TestAMockToolIsRefusedUnlessTheEnvironmentGeneratesIt`; catalog, domain, script tests |
| B6 | a generated mock answer is steered by the scenario | **fixed** | `TestAMockToolsAnswerIsSteeredByTheSessionsScenario` |
| B7 | the generated answer is marked `intercepted: generate` | proven | `TestAMockToolIsAnsweredByTheModelInJSONMode` |
| B8 | `generate` and `fuzz` need an output schema | proven + new | domain `TestCheckIntercepts`, `TestCheckInterceptsNeedsAnOutputAndAParsedCutpoint` |
| B9 | a client tool's `before` runs when the answer arrives | new | `TestAClientToolsBeforeRunsWhenItsAnswerArrives` |
| B10 | JSON mode per API | proven | model/chat, responses, anthropic `TestFormatJSON…` |
| B11 | lint flags a bad output schema | proven | script/build `lint_test.go` |
| B12 | the drafter is 0.1.4 and builds (0.1.5 since the SDK comment fix later the same day) | proven | `scenario_drafter_test.go` |

### C. Overlay and until (K2)

| id | assumption | status | test |
|---|---|---|---|
| C1 | an overlaid prompt is pinned, marked, and sent to the model | proven | `TestATrialRunsItsOverlayAndStopsAtItsUntil`; `TestForkSession_AnOverlayGoesOverThePin` |
| C2 | a tool overlay changes what the model sees; the handler is the build's; no guardrail block | new | `TestTwoTrialsOfOneBuildEachRunTheirOwnToolOverlay` |
| C3 | a model overlay refuses every settings-only field by name | new | `TestForkSession_AModelOverlayRefusesEverySettingsOnlyField` |
| C4 | an undeclared prompt, a platform tool, an unknown agent is `req.invalid.overlay` | proven | `TestForkSession_AnOverlayTheDefinitionDoesNotDeclareIsRefused`; domain test |
| C5 | an empty overlay is a no-op | proven | `TestForkSession_AnOverlayGoesOverThePin`; `TestPinOverlay_PutsTheOverlayOverThePins` |
| C6 | recorded as `params.fork.overlay` / `params.overlay`; the view shows it | proven + new | httpapi `TestSessionViewShowsTheKindTheOverlayAndTheUntil` |
| C7 | a fork onto a revision applies the overlay after the compatibility check | proven | `TestForkSession_AnOverlayOntoARevision` |
| C8 | compare shows an overlaid prompt as a changed request | decided: it does not, by design | `TestCompareJudgesTheSlotsAndNotTheOverlaidRequest`; model.md §2.12 reworded |
| C9 | an overlay on a live fork or open is `--dev` only | proven + new | `TestCreateSession_AnOverlayAndAnUntil`; `TestForkSession_AnOverlayOffDevelopmentModeIsATrials` |
| C10 | the manifest bytes never change; no stale cache across forks | proven + new | `TestForkSession_AnOverlayGoesOverThePin`; the C2 test |
| C11 | `until.steps` is a session cap at the point plus N, in the fork's transaction | proven | coordtest `ForkAddsCaps`; `TestForkSession_AnUntilIsAStopOnSteps` |
| C12 | the actor is parked `cap_reached` with no extra model call | proven | `TestATrialRunsItsOverlayAndStopsAtItsUntil` |
| C13 | the until cap coexists with the app's steps cap | proven | domain `TestUntil_IsAStopWithNoTell` |
| C14 | recorded as `params.fork.until`; `steps <= 0` refused | proven, differs | `TestForkSession_AnUntilIsAStopOnSteps` (0 means none) |
| C15 | the three stores write the caps | proven | coordtest `ForkAddsCaps` |
| C16 | the CLI flags build the documented body | proven + new | cli `TestSessionForkOverlayAndUntil`, `TestSessionForkOverlayFromStdin` |

### D. Intercepts (K3)

| id | assumption | status | test |
|---|---|---|---|
| D1 | `intercepts` on the fork, recorded in params; the old fields gone | proven | usecase `TestForkSessionCopiesUpToThePositionAndWritesTheForkParams`; grep |
| D2 | the cutpoint grammar; else `req.invalid.intercepts` | proven + new | domain `TestParseCutpoint`, `TestCheckInterceptsNeedsAnOutputAndAParsedCutpoint` |
| D3 | defaults: model live, tools recorded; a replay sets the model recorded | proven | loop `TestARecordedAnswerIsTheHandlersResultAndAfterRunsAgain`; cli replay test |
| D4 | recorded answers to the first miss; `strict` ends there | proven | loop/replay_test.go, three tests |
| D5 | `tolerate` lets an overlaid prompt replay through the point | proven + new | `scnReplayOntoARevision`; `TestAReplayOntoAnOverlaidPromptToleratesItThroughThePoint` |
| D6 | `through` bounds the tolerance | proven | `scnReplayOntoARevision` |
| D7 | a stub serves its values in order, the last repeated; none refused | proven | `TestAToolStubServesItsValuesInOrder`; domain row |
| D8 | a fault with `after` and `every` | proven + new | `TestAToolFaultFailsTheCallsItAppliesTo`; `TestAToolFaultWithEveryFailsEveryNthCall` |
| D9 | fuzz is schema-valid, seed-deterministic by definition and call | proven + new | `TestAToolFuzzDrawsFromTheOutputSchemaUnderTheSeed`; `TestAFuzzDrawIsTheSameInAnotherSessionUnderTheSameSeed` |
| D10 | generate uses the model in JSON mode with the scenario | proven | `TestAToolGenerateAsksTheModelWithTheScenario` |
| D11 | the mark, and compare's count of intercepted calls | proven + new | usecase `TestCompareSessions_SaysWhatWasIntercepted`; `TestAnInterceptedModelCallsExchangeIsMarked` |
| D12 | module live, stub, fault; recorded refused; kernel refused | proven, differs | `TestATrialsInterceptsAnswerItsModuleMethodsModelAndTools`; domain rows |
| D13 | `http:<host>` stub and fault | proven | script/httpmod `intercept_test.go` |
| D14 | the unnamed row is every tool's or role's; a named row wins | proven | domain `TestInterceptsFind`; loop `TestTheEveryToolRowLeavesThePlatformsToolsAlone` |
| D15 | a platform tool is refused as a cutpoint | proven | domain row; usecase `TestForkSessionValidates` |
| D16 | the seed drives `Math.random`; the view records it | proven | script `TestASessionsSeedSeedsMathRandom` |
| D17 | the CLI flags build the documented body | proven + new | cli `TestSessionForkFlagsAndOutputOrder`, `TestSessionForkInterceptsDocument` |

### E. Import (K4)

| id | assumption | status | test |
|---|---|---|---|
| E1 | an import creates the session from the file with fresh ids at the head | proven | coordtest `ImportRoundTrip`, `ImportAPrefix`; `TestAnArchiveImportsOnAnotherNodeAsATrial` |
| E2 | the header names the definition; another revision runs the compatibility check | proven | archive `TestHeaderNamesTheDefinition`; `TestImportSession_OntoARevision` |
| E3 | `params.import` records the options; the view says imported | proven + new | `TestImportSession_RecordsTheLabelTheOverlayAndTheUntil` |
| E4 | the imported event first, then one row per archived row | proven | coordtest `checkImportCopy` |
| E5 | modules restore through `SessionImported` | proven + new | moduletest; module/memory `TestAnImportRestoresTheSessionsNotesUnderTheRenamedActors` |
| E6 | the route, `req.invalid.archive`, the revision codes | proven + new, differs | `TestTheImportRoute`; `TestImportSession_OntoARevisionRefusals` |
| E7 | the admin archive route builds any session's file to a head | proven + new | httpapi `TestArchiveRoutes`; `TestArchiveFile_APrefixOfARunningAndAnArchivedSession` |
| E8 | `arbor session archive --at` then `import` runs a trial, on Postgres too | proven + new | cli tests; `TestE2EAPrefixImportsAndRunsAsATrialOnRealStores` (integration) |
| E9 | an imported session has no partition nor participants | new | coordtest `ImportHasNoPartitionNorParticipants` |
| E10 | the known gaps are documented | gap | `docs/model.md` (timer due at once, no artifact content, note versions restart) |

### F. Evals entities, prefixes, store (E1)

| id | assumption | status | test |
|---|---|---|---|
| F1 | always on, never declared; routes need an operator | proven + new | `TestNoBundleDeclaresIt`; `TestModuleAccessAtTheOperatorScope`; `TestVerify_EvalsAreTheOperatorsOnANode` |
| F2 | a case is immutable | proven | `TestTheRoutes`; `TestEvalsEntitiesThroughTheRoutes` |
| F3 | a prefix is captured, shared, and removed with the last case | proven | `TestACaseCapturesItsPrefix`; the scenario test |
| F4 | a case may name a held prefix; an unknown digest is refused | proven, differs + new | `TestACaseIsRefused`; `TestVerify_APrefixIsTheAppsOwn` |
| F5 | a case a set lists cannot be deleted | proven | `TestSets` |
| F6 | a set is replaced whole, ordered, the app's cases only | proven | `TestSets`; storetest `SetReplace`, `SetRoundTrip` |
| F7 | a variant's name is unique; its overlay fails only its cell | proven + new | `TestVariants`; `TestVerify_AnOverlayIsCheckedAtTheCell` |
| F8 | a run copies the set's list; cases and variants the app's; the baseline one of them | proven + new | `TestARunIsPlanned`; `TestVerify_ARunsCasesAndVariantsAreTheApps` |
| F9 | the store enforces the status moves; one of two concurrent starts wins | proven + new | storetest `RunUpdate`, `Concurrent`, `RunMoves` |
| F10 | results upsert by cell and read through the routes | proven + new | storetest; `TestVerify_ResultsThroughTheRoutes` |
| F11 | the three stores agree; memory models faults | proven | storetest on three stores; `TestFaults` |
| F12 | a prefix outlives its origin's purge | new | `TestVerify_APrefixOutlivesItsSession` |
| F13 | evals is advertised | proven | `TestModulesAreAdvertised` |

### G. Checks (E3)

| id | assumption | status | test |
|---|---|---|---|
| G1 | five shapes; else `req.invalid.check` | proven | `TestParseReadsEveryShape`, `TestParseRefusesWithFieldDetails` |
| G2 | consumed | proven | `TestEvaluateJudgesEverySlot` |
| G3 | recorded call (subset args) and text | proven | same; `TestChecksReadARealSession` |
| G4 | sent: kind, audience, text; audience on gateway entries | **fixed** | `TestVerify_AnAudienceIsAGatewayEntrys` |
| G5 | state path on the end state; hash against the baseline, `na` without | proven + new | `TestVerify_AStateHashIsTheBaselineCells` |
| G6 | meter | proven | `TestEvaluateJudgesEverySlot` |
| G7 | scoped by place and past the point; the verdict's step and position | proven | same; `TestChecksReadARealSession` |
| G8 | `not`, `Summarize`, `OK` | proven | `TestVerdictNamesAndSummary` |
| G9 | the same reading on two runs | new | `TestVerify_AChecksReadingIsTheSameOnTwoRuns` |
| G10 | imports only domain | proven | boundaries |

### H. The run, the untils, the probe, the host (E2)

| id | assumption | status | test |
|---|---|---|---|
| H1 | start runs every cell, baseline first, bounded parallelism | proven | `TestARunRunsItsCells`, `TestParallelismIsBounded` |
| H2 | a trial carries the variant, the case's intercepts, seed, scenario and the labels | new | `TestVerify_ATrialCarriesItsCaseAndVariant` |
| H3 | `evals.*` labels on a trial only | proven | usecase `TestATrialCarriesTheHarnessLabels` |
| H4 | each until as the table says; the backstop | proven + new | `TestTheUntils`; `TestVerify_ThePolicysBackstop` |
| H5 | terminate, read, check, compare, excerpt, meter | proven + new | `TestARunEndToEnd`; `TestVerify_AnImportIsFedNothingAForkItsOrigin` |
| H6 | archive once scored, purge once the case is scored unless kept | proven + new | `TestKeepAndDrop`; `TestVerify_ACasesTrialsArePurgedOnceItsCellsAreScored` |
| H7 | a cell that cannot start fails the cell; fail-fast fails the run; a broken cell's trial is let go | proven + new + **fixed** | `TestACellThatCannotStart`; `TestVerify_ABrokenCellsTrialIsLetGo` and two more |
| H8 | the feeds: recorded on a fork, nothing on an import, given in order, simulated refused | proven + new | `TestTheRunRoutes`; `TestVerify_TheFeeds` |
| H9 | the summary as cells come in; `OK()` | proven + new | `TestVerify_TheSummaryIsWrittenAsCellsComeIn` |
| H10 | results written running; resume by node id | proven + new | `TestARunIsResumed`; `TestVerify_AnotherNodesRunIsNotResumed` |
| H11 | cancel and drop | proven | `TestARunIsCancelled`, `TestKeepAndDrop` |
| H12 | two imports compare each from its own point | proven | usecase `TestCompareSessions_EachSideFromItsOwnPoint` |
| H13 | the host acts as the evals service | new | `TestVerify_ARunActsAsTheEvalsService` |
| H14 | the probe and the saved case | proven | `TestTheProbe`; `TestARunEndToEnd` |
| H15 | a trial is no spend; the summary sums the meters | proven + new | `TestVerify_ATrialIsNoSpend` |
| H16 | a run survives on SQLite and Postgres | new | `TestARunOnSQLite`; `TestARunOnPostgres` (integration) |
| H17 | shutdown leaves a run running for resume; no sleeps | proven (fake host) | `TestARunIsResumed` |

### I. CLI `arbor eval` (E2)

| id | assumption | status | test |
|---|---|---|---|
| I1 | `run` follows the run, prints the table, exits 1 on a failed cell or run | proven + new | `TestEvalRun`; `TestEvalRunFailsOnACellThatCouldNotRunAndOnAFailedRun`; `TestArborEvalAgainstANode` |
| I2 | `probe` posts the body, prints verdicts and the reply | proven + new | `TestEvalProbe`; `TestEvalProbeNotInYetAndJSON` |
| I3 | the other commands map to the routes; `--app` defaults to the project's | proven + new | `TestEvalEntities`; `TestEvalRunsByStatus`; `TestEvalAppDefaultsToTheProjects` |
| I4 | refusals surface the envelope and exit by class | **fixed** | `TestEvalRefusalsSurfaceTheEnvelope`; `TestEvalMalformedFlagsAreInvalidRequests` |
| I5 | `eval` is grouped and lists its subcommands | new, differs | `TestEvalIsAProjectCommandListingItsSubcommands` |

### J. Console (E4)

| id | assumption | status | test |
|---|---|---|---|
| J1 | the Evals tab lists runs with actions and polls | proven + new | `EvalsTab.test.tsx` |
| J2 | the run page: header, summary, cells grid, polling | proven + new | `RunPage.test.tsx`; `evals.test.ts` |
| J3 | the cell view, the links, the purged case | proven + new | `RunPage.test.tsx`; `evals.test.ts` `compareLink` |
| J4 | re-run from here posts the probe; 200 inline, 202 links, refusal in place | proven + **fixed** | `ActivityPane.test.tsx`; `ProbeModal.test.tsx` |
| J5 | the checks editor's shapes parse on the Go side | new | `checkShapes.json`; `probeRequest.test.ts`; `TestConsoleChecksEditorShapesParse` |
| J6 | every `/v1` literal is a route; the kit tests; `from_b` | proven | ui tests; `kit.test.ts`; `ComparePage.test.tsx` |
| J7 | the console's types mirror the Go JSON tags | new | `TestConsoleEvalsTypesMirrorTheModule` |
