# The runtime's surviving mutants, triaged

**Report · stands · written by the owner with Claude sessions.**

A mutation sweep breaks the code in small ways, one at a time (a comparison flipped, a constant
moved by one, a statement removed), and runs the tests against each broken copy. A broken copy
the tests fail on is *killed*; one they all pass on *survived*: either the change cannot alter
anything observable (an *equivalent* mutant), or nothing asserts what it alters. A mutant on a
line no test runs is *not covered*. This document takes the survivors and the uncovered mutants of
two files of the runtime, sorts them, and says what was done with each group.

## The sweep

It ran on 2026-11-13 over ten files of the kernel and the runtime (`domain/` and `runtime/`, and
the memory store). In all: 4,172 mutants; 2,282 killed, 160 timed out and 8 ran out of memory
(both counted as caught); 860 survived; 256 not covered; 606 did not build (not counted); a score
of 74%. Its report, kept with the run and not in the repository, lists every survivor with its
diff and the command that judged it.

A mutant of a `runtime/` file was judged by `go test -failfast -count=1 ./runtime/` alone. Other
suites run the same code (`loop`, the root package's end-to-end tests, `tests/…`), so a mutant
that survived here may be killed there; the runtime package should hold its own behaviour all the
same, and where another suite is known to reach a line the table says so.

| File | Killed | Timed out | Survived | Not covered | Did not build | Score |
|---|---:|---:|---:|---:|---:|---:|
| `runtime/turn.go` | 430 | 2 | 243 | 55 | 90 | 64% |
| `runtime/node.go` | 104 | 1 | 62 | 40 | 14 | 63% |

The sweep ran on `main` as it was before two later changes to `runtime/node.go` (the store-wait
reflection and the backlog read, 2026-11-12). The line numbers below are the file's lines on the
branch this triage was made on: every mutant was placed by the text of the line it changed. Three
mutants of `DefaultConfig`'s last line (`ReflectInterval: 2 * time.Second,`) could not be placed
exactly, since that line now also sets `StoreWait`; they are counted with the `DefaultConfig`
group. `turn.go` had not changed.

## How the groups are classed

Each group is one line or one branch, and is exactly one of:

- **equivalent**: no observable behaviour can change (the reason is given);
- **cosmetic**: a log line, a span attribute or link, a metric, an event's field that no
  behaviour depends on;
- **missing assertion**: a test runs the line and asserts nothing the mutant changes;
- **untested**: no test reaches it, and it is real behaviour;
- **possible defect**: reading the mutant shows the code itself may be wrong.

The groups that matter most were those touching the commit of a step, the epoch fence and the
lease, the retry and park rules, what a step consumes or leaves, the watchdog, shutdown and the
budget. Tests were written for those first; telemetry last, and mostly not at all.

## runtime/turn.go

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 91 | `shutdownCommitTimeout` 5s → 4s or 6s (2) | untested | Left: a bound on a wall-clock `context.WithTimeout`; no test can see it without waiting real time. |
| 119 | after a final turn, keep `r.act` (1) | equivalent | A finished turn's activity is renewable (`renewable`: not in a turn); only an aborted one is not, and a final turn after a watchdog abort is a park, after which the resident hibernates at once. |
| 125 | a resident lost right after a final turn is not unregistered there (2, not covered) | untested | Left: one step later `nextTurn` refuses a lost resident under `claimMu` and the hold's `lostCh` case unregisters it. |
| 141 | `idle <= 0` → `<= 1` or `<= -1` (2) | equivalent | No hold is ever one nanosecond; a zero hold armed as a timer fires at once and hibernates the same way. |
| 181, 194 | `continue` → `break` in the hold's select (2) | equivalent | Both leave the select; the loop's condition (`woke`) ends it either way. |
| 184 | the poll-tick retry not re-armed after a second failed ask (1, not covered) | untested | Left: two store failures in a row while holding. The explorer covers one fault per ordering. Worth a test when the wake path's faults are next extended. |
| 196 | re-arm the retry even when one is pending (1) | untested | Left: pushes a pending retry later by at most one poll interval. |
| 205 | rewake after a declined wake that missed a message (1, not covered) | untested | Left: the window between the policy's read and the hold's cut. |
| 207–208 | the hold's cut of zero, and its hibernation (5, two not covered) | untested | Left: a held resident whose re-ask finds the actor parked; nothing parks an actor between its turns but its own turn. |
| 214 | the hold's length after a pull (1) | cosmetic | The hibernate event's `idle_for`. |
| 218 | `pulled && hooks.idle != nil` → `pulled && true` (1) | equivalent | A test hook's guard: the harness always sets the hook. |
| 232 | release a lost lease on forget (1) | equivalent | The fence refuses the release as stale, or frees a lease that has run out. |
| 267, 313, 318, 325, 337, 358 | log lines (9, some not covered) | cosmetic | |
| 290–291 | `scaledIdle`'s floor (4) | equivalent | Every variant gives a hold of zero or less, which hibernates alike. |
| 333 | a linger cut by shutdown goes on asking (1, not covered) | untested | Left: the next store call refuses the done context. |
| 335 | re-read after a linger of zero or one nanosecond (3) | equivalent | An extra read of the same inbox. |
| 336 | no re-read after a positive linger (1) | untested | Left: the policy would decide on the batch before the linger; the claim takes everything due either way. |
| 362 | a re-claim does not move `proven` (1) | missing assertion | `TestAReClaimProvesTheLeaseFromItsNow`. |
| 529 | `len(declined) == 0` → `== 1` (1) | missing assertion | `TestADeclinedCheckpointsOneNoteRidesWithTheNextCommit`. |
| 529–530 | `== -1`, `return own` removed (2) | equivalent | Appending nothing to `own` is `own`. |
| 546–547, 563 | `appendEntries`, `joinEntries`'s marshal error (4, one not covered) | equivalent | Appending no items is the input; entries that came from a JSON array marshal. |
| 603 | `r.epoch` not updated at a turn's start (1) | cosmetic | Read only for the epoch on lease_lost and evicted events and logs (the release and the eviction compare use the host's own epoch or a newer one). |
| 606, 612 | the resident's phase and `until` at a turn's start and end (2) | cosmetic | The reflection's phase. |
| 621 | a resident lost before its turn starts runs it anyway (1, not covered) | untested | Left: the window between a claim and `runTurn`'s lock; no hook reaches it. The fence still guards the commits. Recorded as the first candidate for a hook in the wake path's explorer. |
| 624, 643, 676 | the turn span's step, the log's role facet, the baggage facets (4) | cosmetic | The root package's end-to-end tests read the baggage facets on spans. |
| 645 | the first `WithFacets` removed (1) | equivalent | Replaced at line 676 before anything reads it. |
| 657 | the turn_final event's step count in base 9 or 11 (2) | cosmetic | Differs only from nine steps on. |
| 664, 695, 700 | log lines (3) | cosmetic | |
| 710 | `Drain` takes messages without mergeMidTurn (1, not covered) | untested | `TestWithoutMidTurnMergeAMessageWaitsForTheNextTurn`. |
| 741 | an unpark on an actor that is not parked runs the unpark turn (1) | untested | `TestAnUnparkToARunningActorIsConsumedAndChangesNothing`. |
| 741 | the other two conditions dropped (2) | equivalent | A parked actor is claimed only for an unpark or a terminate (`domain.ParkHolds`), and a terminate moves it to closing in the same write. |
| 748 | the resumed cut turn's status not set running (1) | equivalent | Read only by the park's closing check; the store leaves a closing actor closing. |
| 790 | the resume and `MaxRetries > 0` guards (5) | equivalent | Without a resume `countsAsFailure` is false; `LifetimeOf` turns 0 into 3. |
| 790 | `MaxRetries > 0` dropped (2) | possible defect | Differs only for a negative `lifetime.maxRetries`: see below. |
| 791, 803 | span status and error (2) | cosmetic | |
| 807, 809, 811, 813 | how a failed Receive ends: a failed checkpoint, a stop, the watchdog, a shutdown (4, not covered) | untested | `TestAReceiveWhoseCheckpointCommitIsRefusedParks`, `TestAReceiveCutByAStopIsNotACrash`, `TestAReceiveTheWatchdogAbortsEndsAsTheWatchdogs`, `TestAShutdownDuringReceiveWritesNothing`. |
| 818 | a stop reached in Receive, Receive returning no error (1) | untested | `TestACheckpointInReceiveThatReachesAStopCutsTheTurnBeforeAnyStep`. |
| 829 | later steps merge without mergeMidTurn (1) | untested | `TestWithoutMidTurnMergeAMessageWaitsForTheNextTurn`. |
| 842–866, 882, 889, 918 | step spans, logs (15) | cosmetic | |
| 925 | a checkpoint is not activity (1) | missing assertion | `TestCheckpointStampsActivity` asserted the absence of a cancel right after a tick, before the watchdog had read it. `TestEachKindOfActivityKeepsATurnsLeaseRenewed` reads the renewal instead. |
| 929–930 | the checkpoint options' OR (2) | equivalent | Every caller passes at most one `CheckpointOpts` (`loop/builder.go`, `script/hostcall.go`, `script/actor.go`). |
| 938 | a projection-only checkpoint declined (1) | untested | `TestAProjectionCheckpointCommitsUnderTheOnEffectPolicy`. |
| 942 | a declined checkpoint after a stop accepted (1) | untested | `TestADeclinedCheckpointAfterAStopIsRefused`. |
| 945 | `t.fatal == nil` dropped (1) | untested | Left: a declined checkpoint after a failed one would ride the crash marker. |
| 945 | `!t.done` dropped (1) | equivalent | Nothing commits after the turn's end. |
| 960, 962 | a checkpoint after a failed one, or after the watchdog's abort, tried (3, not covered) | untested | `TestAFailedCheckpointEndsTheTurnWhenTheBehaviorIgnoresIt`, `TestACheckpointAfterTheWatchdogAbortIsRefused`. |
| 979 | a failed checkpoint not recorded as the turn's failure (1) | untested | `TestAFailedCheckpointEndsTheTurnWhenTheBehaviorIgnoresIt`. |
| 984 | the step number not moved by a checkpoint (1) | untested | `TestACommittedCheckpointMovesTheStepNumber`. |
| 1007, 1012 | the meter view without ancestors (2) | untested | `TestAChildsMeterViewSeesItsParentsAllowance`. |
| 1009–1010 | an ancestor that cannot be read (3, not covered) | cosmetic (2), untested (1) | Left: two log lines; `continue` → `break` drops the farther ancestors too, and the kernel's caps still apply at commit. |
| 1032 | `mergeField` on an empty body (3) | untested | `TestOnlyTheFinalReportCarriesTheExitReason` (the mutants index an empty body). |
| 1032 | a one-byte body, a `null` body (2) | untested | Left: a report body of `1` or `null`. |
| 1033, 1041 | `s[0] != '{'` dropped, marshal error (2) | equivalent | A non-object fails to unmarshal into a map; a map of valid values marshals. |
| 1049 | `errUnregistered` not mapped to lease_lost (1) | equivalent | Never the cause of a live turn: `unregister` runs on the host's goroutine after the turn, or for a re-host that never started one. |
| 1073 | `commitFailed` not returning lease_lost or stale at once (1) | equivalent | The park or marker it goes on to is refused by the same fence and ends the same way. |
| 1079 | a commit failure under onCrash park (1, not covered) | untested | `TestACommitFailureUnderOnCrashParkParks`. |
| 1090, 1092 | `refusedForGood` for a retryable conflict and for req.invalid (2) | untested | `TestARetryableCommitConflictIsRetriedNotParked`, `TestAnInvalidCommitParksAtOnce`. |
| 1105 | a shutdown marker for an epoch that committed nothing (2) | untested | `TestAShutdownDuringTheFirstStepWritesNothing`. |
| 1115, 1121, 1124 | `stopped`'s guards (4) | equivalent | `t.ctx` and `t.root` are never nil; an unknown cause falls to stopLost either way. |
| 1170, 1183 | log lines (4, not covered) | cosmetic | |
| 1182 | `len(merged) > 0` → `> 1` (1) | untested | `TestAMidTurnMessageThePolicyDeclinesIsNotMerged`. |
| 1182 | the other three (3) | equivalent | The policy never claims an empty batch, and an empty merge is empty. |
| 1184 | a declined merge merged (1, not covered) | untested | `TestAMidTurnMessageThePolicyDeclinesIsNotMerged`. |
| 1190–1191 | a retry wake merged mid-turn not counted (3, not covered) | untested | Left: a retry wake that comes due during a turn rather than claiming one. |
| 1203 | `beforeTerminate`: `<=`, the first-terminate guard (2) | equivalent | Seqs are unique and the inbox is in seq order. |
| 1203 | the last terminate taken (1) | untested | Left: two terminates due in one turn. |
| 1225 | the signal channel unbuffered (1) | missing assertion | `TestAListenerSignalsOnlyAMessageThatIsNew` reads the signal after the node settled. |
| 1225–1226 | buffers of two (2) | equivalent | One more pending signal or one more read of the inbox. |
| 1247 | the listener stops, or signals nothing, after a notice that found nothing (2, not covered) | untested | `TestAListenerSignalsOnlyAMessageThatIsNew` (`TestAnInterruptTurnListensAndItsBatchDoesNotSignal` meant this, but its two notices could be read as one). |
| 1249, 1268–1269 | log lines (3) | cosmetic | |
| 1278 | an inbox control signals (1) | missing assertion | `TestAListenerSignalsOnlyAMessageThatIsNew`. |
| 1283 | the empty-news guard (2) | equivalent | The policy never claims an empty batch. |
| 1284 | a declined message signals (1, not covered) | untested | `TestAListenerDoesNotSignalAMessageThePolicyDeclines`. |
| 1294 | the participant-role facet (2) | cosmetic | |
| 1347 | `isReport` true for any send (1) | missing assertion | `TestOnlyTheFinalReportCarriesTheExitReason`. |
| 1349 | its address checks (2) | equivalent | `stampSends` makes the actor's own outside address `ToOutside` first. |
| 1362–1363, 1371 | `stampSends`'s empty case and outside check (3) | equivalent | |
| 1368 | a published fact gets a trace (1) | cosmetic | |
| 1377 | exit_reason on more than the final report (3) | missing assertion | `TestOnlyTheFinalReportCarriesTheExitReason`. |
| 1377 | `a.ParentID != ""` dropped (1) | equivalent | A root has no parent to report to. |
| 1380, 1384 | the speaker on facts, the body's speaker stripped on more sends (5) | missing assertion | Left: low; `speaker_test.go` checks the speaker of messages and reports, not of facts or of outbox bodies that carry a `speaker` key. |
| 1401, 1433, 1435, 1440 | log lines (4) | cosmetic | |
| 1435 | the lease-lost wrap removed (1) | equivalent | The follow-up marker or park is not tried and ends lease_lost. |
| 1407, 1416, 1424 | the state, bound and labels notes on every step, or not on a step with one binding or one label (8) | missing assertion | `TestAStepsNotesSayExactlyWhatItDid` (the old tests read the notes through accessors that make an empty note look absent, and used two bindings and two labels). |
| 1407, 1458 (`> 1`), 1456, 1459, 1462–1463, 1469 | the commit's guards on state and status (10) | equivalent | One-byte states; the inner guards; the store keeps a closing actor closing. |
| 1447, 1453 | the step-time metric, a log (3) | cosmetic | |
| 1458 | the turn's state cleared by a stateless step (2) | missing assertion | `TestAStepsNotesSayExactlyWhatItDid`. |
| 1467 | a commit is not activity (1) | missing assertion | `TestEachKindOfActivityKeepsATurnsLeaseRenewed` (`TestDeltasAndCommitsStampActivity` had the same weakness as line 925's). |
| 1486–1487 | the state hash of an empty state (3) | missing assertion | Left: an actor with no state at all; every app's actor has one. |
| 1511, 1521 | extra state-document puts (3) | missing assertion | Left: a cost (a blob write of a document already kept), not a behaviour. |
| 1516, 1544, 1548, 1566, 1592, 1621 | log lines (7, two not covered) | cosmetic | Line 1544's branch is the first possible defect below. |
| 1539–1540 | `metered`'s early return (3) | equivalent | An extra read: the row is parked at this epoch only when a stop held it (or the behavior's own non-final step set parked, which nothing does). |
| 1547 | the cut on any row of this epoch (1) | missing assertion | `TestAStopCapNotReachedLetsTheTurnRunToItsEnd`. |
| 1547, 1550 | the epoch check, the status kept (2) | equivalent | |
| 1551 | the unlock removed (1) | untested | Left: a deadlock reachable only by a listening turn's notice after a cut. |
| 1575 | a closing commit without sends does not pump (1) | missing assertion | Left: the sweeper re-pumps. |
| 1578 | extra pumps (2) | equivalent | A pump of an empty backlog. |
| 1601 | a forced final step that fails (1, not covered) | untested | Left: exit reason only. |
| 1627 | a retryable invalid reply parks (1) | untested | Left: the loop never produces one. |
| 1629, 1630, 1637, 1644 | the crash policy's exclusions (8) | equivalent | A cause is a model limit or a parked or invalid request, never both; a model limit is a budget or a rate. |
| 1680 | any error with `Retryable()` is a provider failure (1) | untested | `TestAModelErrorThatIsNotRetryableIsNoProviderFailure`. |
| 1692, 1706, 1716–1717, 1729, 1801, 1831–1832, 1846, 1886, 2135, 2154 | defaults, page sizes, guards (20) | equivalent | Values never read; `Back(-1)` is `Back(0)`; a marker's batch of nothing; unreachable marshal errors. |
| 1710, 1747 | the ledger read of how a resumed turn ended fails (3, not covered) | cosmetic (2), untested (1) | Left: counted as a failure, by design. |
| 1713 | the epoch check dropped (1) | untested | Left, medium: a resumed epoch whose last step has the number of an earlier epoch's crash marker would read that marker as its own end, losing its lease_lost record. Needs a three-epoch resume to reach. |
| 1713 | the step check dropped (1) | equivalent | A marker ends its epoch: no earlier step of it is one. |
| 1720 | a resume record read as a marker (1) | untested | Left: low. |
| 1756 | a shutdown, stale or lease_lost marker counted (1, not covered) | untested | `TestAShutdownMarkerIsNotCountedTowardMaxRetries`. |
| 1787 | a refused crash marker ends as a crash (1) | untested | `TestACrashMarkerTheFenceRefusesEndsTheTurnStale`. |
| 1838 | `continue` → `break` (1) | missing assertion | `TestAMaxRetriesParkKeepsOnlyWhatSettlesAHeldCall`. |
| 1838 | `continue` removed (1) | equivalent | A non-held message resolves no call. |
| 1841 | a stale answer kept (1) | missing assertion | `TestAMaxRetriesParkKeepsOnlyWhatSettlesAHeldCall`. |
| 1874, 1968, 1985, 2005, 2014, 2036, 2091, 2145 | log lines (8) | cosmetic | |
| 1883 | budget details on a park (3) | cosmetic (2), missing assertion (1) | Left: `> 1` drops a single detail from the participant's error event. |
| 1906 | child_event crashed at max retries (1) | untested | `TestAChildParkedAtMaxRetriesTellsItsParentItCrashed`. |
| 1908 | child_event stalled (1) | missing assertion | `TestChildExitReasonStalled`, which now asserts the event. |
| 1950 | a park whose commit fails returns parked (1) | untested | `TestAParkWhoseCommitFailsEndsAsACrash`. With the mutant the resident is held as final and the behavior is run again at once. |
| 2002, 2004, 2013, 2103 | the rate park's `rate_wake`, `rate_exhausted`, `retry_attempt`; the turn-duration park's error text (4) | cosmetic | No reader decides by them (`domain.ParkFromEvent` reads `retry_attempt` only beside `retry_at`). |
| 2011 | the rate park's `retry_at` (1) | missing assertion | `TestARateLimitIsAWaitNotAFailure`, which now asserts the park record: without it the record reads parked for good. |
| 2034 | an unpark whose commit fails returns final (1, not covered) | untested | `TestAnUnparkWhoseCommitFailsLeavesTheAgentParked`. |
| 2097 | a watchdog marker that fails (1, not covered) | untested | Left: exit reason only. |
| 2115 | the delta stream's epoch in base 9 or 11 (2) | cosmetic | Differs from epoch 9 on; a reader that drops fragments of another epoch would misread them. Worth pinning with a long-lived actor's test. |
| 2142 | a streamed token is not activity (1) | missing assertion | `TestEachKindOfActivityKeepsATurnsLeaseRenewed`. |
| 2208, 2212 | span links (4, two not covered) | cosmetic | |

## runtime/node.go

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 123–126 | `DefaultConfig`'s values (24, not covered; three not placeable, above) | untested | `TestDefaultConfigIsTheDocumentedDefaults`. The root package builds nodes from it. |
| 349–355 | `New`'s panics on a missing dependency (4, not covered) | untested | `TestANodeRefusesToBuildWithoutItsRequiredDeps`. |
| 367 | no default timer source (1) | untested | Left: the default is real time. |
| 370–399 | `New`'s defaults for a zero field (25) | untested | `TestANodeFillsTheFieldsAConfigLeavesZero`. |
| 370–388 | `<= 0` → `<= 1` (6) | equivalent | No duration is configured as one nanosecond. |
| 401 | the node id not on the logger (1) | cosmetic | |
| 435 | the first renewal at a quarter of the lease, not a third (1) | untested | Left: more frequent, the safe direction; the cadence after it is `leases`'s. |
| 441 | when the reflect loop runs (4) | untested | Left: a node without a fleet, tunables or metrics. |
| 454–455, 460 | log lines, a no-op added (3) | cosmetic (2), equivalent (1) | |
| 523–524 | `Node.wait` (4, not covered) | equivalent | Nothing calls it: dead code, to be removed in a product change. |
| 540, 546 | the linger's boundaries (4) | equivalent | A linger of zero returns before reading the timer. |
| 564 | the wake channel's buffer (1) | equivalent | One more ask that finds nothing. |
| 622 | a re-host that gave up its wait closes `done` at once, or never (2) | untested | `TestAReHostThatGaveUpLeavesTheWaitToTheNextHost`. |
| 626 | the same on shutdown (2, not covered) | untested | Left: the next host is only in the next process. |
| 635 | the renewal's guards (2) | equivalent | The resident is lost and given up right after. |
| 636 | a re-host's renewal does not move `proven` (1) | untested | `TestAReHostsRenewalProvesTheLeaseFromItsNow`. |
| 640, 642 | the phase after the wait (2) | cosmetic | The reflection's phase. |
| 646, 648 | the log, and `lose` (3, not covered) | cosmetic | `lose` there adds only the lease-lost metric; the resident is unregistered next. |
| 649–650 | a re-host refused its renewal stays in the table, or blocks the next host (2, not covered) | untested | `TestAReHostThatFindsTheActorTakenGivesItUp`. |
| 661, 734 | `unregister`'s epoch, `release` before Run (3) | equivalent | The epoch is read only when releasing; `release` runs only under Run. |
| 677 | `cancel(errUnregistered)` removed (1) | equivalent | It cancels only a context already done (line 1049 above). |
| 707, 736–737 | the lease-lost metric, the release's log (4) | cosmetic | |
| 760–764 | the logger's attributes (3) | equivalent (1), cosmetic (2) | `source=runtime` is what the session logs view splits layers by; worth pinning if that view grows a test. |

## Possible defects

These were found by reading the mutants. The triage itself touched tests and documents only; both
were fixed afterwards, each with the tests named below.

**A failed read after a stop's crossing commit lets the turn run past the stop.** After a commit
that may have reached a stop threshold, `metered` (line 1542) reads the actor back to learn whether
the kernel held it. When that read fails, the turn goes on as if it had not, and the store accepts
further commits of the same epoch on a parked actor (the memory store refuses only closed actors
and stale epochs). The sequence, run as a scratch test against the memory store: an actor with a
stop at 100 cost micros; step 1 commits 150 (the kernel parks the actor); the actor read that
follows fails once; step 2 runs and commits another 150 as the turn's final step. The turn ends
final, the actor is parked with 300 spent, and the behavior (in an agent, a model call) ran past
the stop. The stop's promise (docs/model.md §2.7: the crossing commit is the turn's last) rests
on a read that may fail. Either the store could refuse a commit to an actor its own stop holds,
or the runtime could treat a failed read as a cut.

*Fixed* (2026-11-13), both ways. A failed read cuts the turn as the stop would
(`TestAFailedReadAfterACrossingCommitCutsTheTurn`, `runtime/cap_stop_read_test.go`), and every
store refuses a commit on a parked actor whose epoch has already committed a step
(`domain.CheckNotCut`, `conflict.cap_stopped`; the contract scenario
`CapStopRefusesTheCutEpochsNextCommit` on memory, SQLite and Postgres), which the turn ends on as a
cut (`TestTheStoreRefusesACommitAfterTheCutWhenTheTurnMissedIt`). The commit's own answer still
does not carry the crossing: that would change `CommitStep`'s signature on every store.

**A negative `lifetime.maxRetries` means "never park".** Nothing validates the field
(`domain.LifetimeOf` replaces only zero), and `life.MaxRetries > 0` at line 790 makes any
negative value skip the max-retries park, so a turn that crashes every time is retried for ever.
Either the value should be refused where the settings are checked, or the meaning written down.

*Fixed* (2026-11-13): a negative `maxRetries` is refused (`req.invalid.params`, code `range`) in
the bundle's `modules.lifetime` (`domain.ParseManifest`) and in the settings' `app.lifetime` and
`actor.<name>.lifetime` (`TestANegativeMaxRetriesIsRefused`); 0 still takes the default of three
(`TestAZeroMaxRetriesTakesTheDefault`). A negative `retry_wakes` is not the same hole (no wake is
staged and the park is for good) and is accepted as before.

Two notes that are not defects: `Node.wait` has no caller, and `errUnregistered` can never be the
cancel cause of a live turn (it cancels a context already done), so its branches in `exitOf` and
`stopped` are dead. Both are candidates for removal.

## What remains

Of the groups left, the ones worth a test next are, in order: line 621 (a lease lost between the
claim and the turn's start; it needs a hook in the wake path, and belongs with the explorer); line
1713 (a three-epoch resume); line 184 (two store failures in a row while holding); the speaker
stamping on facts and outbox bodies (1380, 1384); and the delta stream's epoch from epoch 9 on
(2115). The rest are logs, spans and metrics, windows nothing reaches, or costs rather than
behaviour.

Two tests the triage found weak were not changed, since they still pass and guard what they
can: `TestCheckpointStampsActivity` and `TestDeltasAndCommitsStampActivity` assert the absence of
a watchdog cancel immediately after firing its timer, before the watchdog goroutine has read it,
so they pass with the activity stamp removed. `TestEachKindOfActivityKeepsATurnsLeaseRenewed`
covers the same three stamps through the renewal, whose hook says when its tick is done.

The other eight files of the sweep (`domain/agentstate.go`, `domain/binding.go`, `domain/fork.go`,
`domain/meter.go`, `domain/step.go`, `runtime/dispatcher.go`, `runtime/policy.go`,
`store/memory/coordination.go`) are not triaged yet.
