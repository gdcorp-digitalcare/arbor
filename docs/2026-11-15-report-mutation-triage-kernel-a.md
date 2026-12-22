# The kernel's surviving mutants, triaged: part A

**Report · stands · written by the owner with Claude sessions.**

This is the second triage of the 2026-11-13 mutation sweep (the first is
`2026-11-12-report-mutation-triage-runtime.md`: `runtime/turn.go` and `runtime/node.go`). Part A takes six
files of the kernel: the dispatcher and the wake policy of the runtime, and the agent state, the meter, the
bindings and the step's helpers of the domain. `domain/fork.go` and `store/memory/coordination.go` are the
later parts. Test code and this document only: no product file changed.

## The sweep

It ran on 2026-11-13 over ten files (4,172 mutants; 860 survived, 256 not covered). The six files of this
part, as the sweep's report counts them:

| File | Killed | Timed out | Out of memory | Survived | Not covered | Did not build | Score |
|---|---:|---:|---:|---:|---:|---:|---:|
| `runtime/dispatcher.go` | 77 | 4 | 1 | 28 | 12 | 4 | 75% |
| `runtime/policy.go` | 52 | 0 | 0 | 20 | 1 | 5 | 72% |
| `domain/agentstate.go` | 77 | 2 | 0 | 25 | 4 | 7 | 76% |
| `domain/meter.go` | 138 | 0 | 0 | 26 | 14 | 17 | 84% |
| `domain/binding.go` | 89 | 3 | 0 | 42 | 13 | 18 | 69% |
| `domain/step.go` | 109 | 0 | 0 | 43 | 32 | 33 | 72% |

The 260 mutants of the survived and not-covered columns (40, 21, 29, 40, 55 and 75) are what is sorted
below. A `domain/` mutant was judged by `go test -failfast -count=1 ./domain/ ./store/memory/ ./runtime/`, a
`runtime/` mutant by `./runtime/` alone (`mutation/targets.tsv`).

## How this was done

The files have changed since 13 November, so each mutant was placed by the text of the line it changed
(every line was found; the lines moved by up to 24). Every one of the 260 was then applied (by a script that replays the sweep's diff at the placed line) to a clean copy of the tree and judged by its file's
command with `-timeout 10m`, to see whether a test written since kills it (8 were: the table names the
test). The new tests were then shown to kill their mutants: each remaining survivor was applied in the
worktree in turn, the new tests alone were run, the failing test was read, and the file was restored
(`git status` clean of product changes afterwards). Four mutants do not compile today (the tool replaced a
statement with a list of blanks that does not type-check); they are counted with their group and were not
applied. The classes are those of the first report: equivalent, cosmetic, missing assertion, untested,
possible defect. A mutant killed by a new test is a missing assertion when the sweep called it a survivor
and untested when it called it not covered.

Where a line has two kinds of outcome it has two rows. The `Line` column is today's line.

## runtime/dispatcher.go

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 32 | `continue` (1) | equivalent | Left: `continue` and `break` both leave the select, and the loop body ends there. |
| 82 | `if residents+len(n.pending) >= n.maxResidents() {` (1) | missing assertion | Now killed by `TestALingeringNoticeHoldsASlotAgainstANewNoticeAndThePoll`. |
| 84 | `n.d.Logger.DebugContext(ctx, "node full; notice deferred to poll", slog.String(s...` (1) | cosmetic | Left: The log line. |
| 104 | `delete(n.pending, w.AgentID)` (1) | missing assertion | Now killed by `TestALingerThatEndsLeavesNothingForALaterNoticeToJoin`. |
| 110 | `log.WarnContext(ctx, "notice for unknown agent", slog.Any("error", err))` (1) | cosmetic | Left: The log line. |
| 110 | `log.WarnContext(ctx, "notice for unknown agent", slog.Any("error", err))` (1) | equivalent | Left (survives `./runtime/` and `./store/memory/` with the new cases, seen): Without the return the zero agent goes on: `peekBatch` hands the policy no batch (its read of `""` is an empty answer or an error, and `peekBatch` returns nil on an error), the policy declines an empty batch, and a claim of the empty id is refused as `not_found.agent` by every store, pinned by the contract case `Claims/AClaimOfAnEmptyActorIDIsRefusedAsUnknown` (memory, SQLite, Postgres: green on all three). Only logs and store calls differ. |
| 115 | `log.WarnContext(ctx, "malformed wake config; using default", slog.Any("error", e...` (1) | cosmetic | Left: The log line. |
| 122 | `log.WarnContext(ctx, "peek batch failed", slog.Any("error", err))` (1) | cosmetic | Left: The log line. |
| 126 | `delay += n.cfg.ClaimDelayBase * time.Duration(residents)` (1) | missing assertion | Now killed by `TestAnUnhintedNoticeLingersLongerByTheLoadOnTheNode`. |
| 129 | `return` (1) | equivalent | Left: A linger cut by shutdown goes on to `claimOne` with a done context; every store call there refuses it as unavailable, on all three stores: `Steps/CancelledReadsAreRefused` (`PeekDue`, `GetAgent`) and `Steps/CancelledContextChangesNothing` (`ClaimAgent`, `ClaimDue`, which also leaves the agent unclaimed). |
| 140 | `full := len(n.residents) >= n.maxResidents()` (1) | missing assertion | Now killed by `TestAClaimAfterALingerIsNotMadeOnceTheNodeIsFull`. |
| 143 | `return` (1) | already killed | Already killed today by `TestACloseThatAppliedWithItsReplyLost` (seen). |
| 148 | `log.WarnContext(ctx, "peek batch failed", slog.Any("error", err))` (1) | cosmetic | Left: The log line. |
| 148 | `log.WarnContext(ctx, "peek batch failed", slog.Any("error", err))` (1) | equivalent | Left: A failed peek goes on with no batch; the policy declines an empty batch. |
| 157 | `log.WarnContext(ctx, "claim failed", slog.Any("error", err))` (1) | cosmetic | Left: The log line. |
| 157 | `log.WarnContext(ctx, "claim failed", slog.Any("error", err))` (1) | equivalent | Left: A failed claim goes on as a claim that was lost (`ok` false) and returns there: a refused `ClaimAgent` returns the zero claim and no win on every store (`Claims/ARefusedClaimHandsNothingBack`, new, green on memory, SQLite and Postgres). |
| 161 | `log.DebugContext(ctx, "claim lost")` (1) | cosmetic | Left: The log line. |
| 161 | `log.DebugContext(ctx, "claim lost")` (1) | already killed | Already killed today by `TestATerminateClosesAParkedChild` (seen). |
| 175 | `limit := n.maxResidents() - len(n.residents) - len(n.pending)` (1) | missing assertion | Now killed by `TestALingeringNoticeHoldsASlotAgainstANewNoticeAndThePoll`. |
| 178 | `n.idleTick(now)` (1) | missing assertion | Now killed by `TestAPollThatCannotClaimIsCountedAsAnIdleTick`. |
| 183 | `n.d.Logger.WarnContext(ctx, "claim due failed", slog.Any("error", err))` (1) | cosmetic | Left: The log line. |
| 183 | `n.d.Logger.WarnContext(ctx, "claim due failed", slog.Any("error", err))` (1) | equivalent | Left: A failed `ClaimDue` returns no claims (a refused one hands none back on every store: `Claims/ARefusedClaimHandsNothingBack`, new), so without the return the empty-claims branch counts the same idle tick and returns. |
| 184 | `n.idleTick(now)` (1) | missing assertion | Now killed by `TestAPollThatCannotClaimIsCountedAsAnIdleTick`. |
| 201 | `due += len(c.Due)` (1) | missing assertion | Now killed by `TestAPollSumsTheMessagesItsClaimsWereHandedAndHostsPastAHeldOne`. |
| 215 | `parked := hold && domain.ParkHolds(c.Agent, c.Due)` (1) | equivalent | Left: `hold` false means the claim is wanted (the policy said so over the same agent and batch, or it resumes a turn), and `ParkHolds` is part of what the policy asks; the store never hands over a parked agent whose unpark or terminate is not due, on all three stores: `Claims/ClaimDueSkipsParkedAgents` (a due message or wake claims nothing, a due terminate does) and `Claims/UnparkClaimsAndResumesAParkedAgent`. |
| 216 | `if hold && !parked {` (1) | missing assertion | Now killed by `TestAClaimForAParkedAgentIsHandedBackAndTheClaimsAfterItAreStillHosted`. |
| 220 | `released++` (1) | untested | Now killed by `TestAClaimForAParkedAgentIsHandedBackAndTheClaimsAfterItAreStillHosted`. |
| 224 | `n.pollEvent(due, len(todo)-held-released, released, held)` (1) | missing assertion | Now killed by `TestAClaimForAParkedAgentIsHandedBackAndTheClaimsAfterItAreStillHosted`. |
| 228 | `// The resident's lease expired and the store handed the agent` (1) | cosmetic | Left: The log line of a re-hosted resident. |
| 236 | `n.d.Logger.WarnContext(ctx, "claimed a parked agent; handing it back",` (1) | cosmetic | Left: The log line of a parked claim handed back. |
| 236 | `n.d.Logger.WarnContext(ctx, "claimed a parked agent; handing it back",` (1) | untested | Now killed by `TestAClaimForAParkedAgentIsHandedBackAndTheClaimsAfterItAreStillHosted`. |
| 238 | `if err := n.d.Coord.ReleaseLease(ctx, c.Agent.ID, c.Agent.Epoch); err != nil && ...` (2) | cosmetic | Left: Whether a stale-epoch refusal of the release is logged. |
| 239 | `n.d.Logger.WarnContext(ctx, "release lease failed", slog.String(string(telemetry...` (1) | cosmetic | Left: The log line. |
| 241 | `continue` (1) | untested | Now killed by `TestAClaimForAParkedAgentIsHandedBackAndTheClaimsAfterItAreStillHosted`. |
| 245 | `continue` (1) | missing assertion | Now killed by `TestAPollSumsTheMessagesItsClaimsWereHandedAndHostsPastAHeldOne`. |
| 261 | `n.d.Logger.WarnContext(ctx, "malformed wake config; using default", slog.String(...` (1) | cosmetic | Left: The log line. |
| 265 | `inbox = nil` (1) | equivalent | Left: `inbox` is already nil when its read failed: a refused `PeekDue` hands no rows back on every store (`Claims/ARefusedClaimHandsNothingBack`, new; the refusal itself `Steps/CancelledReadsAreRefused`). |
| 271 | `n.d.Logger.WarnContext(ctx, "inbox read failed; claiming without the retry check...` (1) | cosmetic | Left: The log line. |
| 271 | `n.d.Logger.WarnContext(ctx, "inbox read failed; claiming without the retry check...` (1) | equivalent | Left: The early return only skips `RetryHolds` over a nil inbox, which is false (the other variant is the log line); the inbox is nil by the row of line 265. |

## runtime/policy.go

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 111 | `if b := cfg.Batch; b != nil && (b.Count > 0 \|\| b.Within > 0) {` (1) | equivalent | Left: `Count > 1` in the guard: a count of one is met by the one message due, whichever way the guard goes. |
| 111 | `if b := cfg.Batch; b != nil && (b.Count > 0 \|\| b.Within > 0) {` (1) | missing assertion | Now killed by `TestABatchOfAnAgeAloneHoldsUntilTheOldestHasWaited`. |
| 111 | `if b := cfg.Batch; b != nil && (b.Count > 0 \|\| b.Within > 0) {` (1) | missing assertion | Now killed by `TestABatchOfOneNanosecondIsAnAgeLikeAnyOther`. |
| 111 | `if b := cfg.Batch; b != nil && (b.Count > 0 \|\| b.Within > 0) {` (5) | missing assertion | Now killed by `TestABatchWithNeitherCountNorAgeHoldsNothing`. |
| 112 | `if b.Count > 0 && len(due) >= b.Count {` (3) | missing assertion | Now killed by `TestABatchOfAnAgeAloneHoldsUntilTheOldestHasWaited`. |
| 112 | `if b.Count > 0 && len(due) >= b.Count {` (1) | missing assertion | Now killed by `TestABatchOfOneMessageClaimsOnTheCountNotTheAge`. |
| 115 | `if b.Within > 0 {` (1) | missing assertion | Now killed by `TestABatchOfOneNanosecondIsAnAgeLikeAnyOther`. |
| 117 | `for _, m := range due[1:] {` (1) | equivalent | Left: `due[0:]` compares the first message with itself. |
| 118 | `(a line added)` (1) | missing assertion | Now killed by `TestABatchAgesFromTheOldestMessageWhateverItsPlaceInTheList`. |
| 119 | `oldest = m.DeliverAt` (1) | untested | One variant does not compile today; counted with its group. |
| 149 | `if cfg.Batch == nil \|\| cfg.Batch.Within <= 0 \|\| len(due) == 0 \|\| !onPasses(cfg, ...` (3) | missing assertion | Now killed by `TestABatchDeadlineHoldsForNothingThereIsNoAgeFor`. |
| 149 | `if cfg.Batch == nil \|\| cfg.Batch.Within <= 0 \|\| len(due) == 0 \|\| !onPasses(cfg, ...` (1) | missing assertion | Now killed by `TestABatchOfOneNanosecondIsAnAgeLikeAnyOther`. |
| 153 | `for _, m := range due[1:] {` (1) | equivalent | Left: `due[0:]` compares the first message with itself. |

## domain/agentstate.go

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 86 | `return s.Phase == "" && s.Summary == "" && s.Status == nil && s.Skills == nil &&...` (1) | missing assertion | Now killed by `TestEveryFieldAloneMakesAnAgentStateNotEmpty`. |
| 87 | `s.Held == nil && s.Join == nil && s.Children == nil && s.Inbox == nil && s.Calls...` (2) | missing assertion | Now killed by `TestEveryFieldAloneMakesAnAgentStateNotEmpty`. |
| 95 | `return AgentState{}` (1) | equivalent | Left: An absent key reads as empty raw bytes, which fail to unmarshal and return the same zero state. |
| 99 | `return AgentState{}` (1) | untested | Now killed by `TestADamagedAgentStateReadsAsNone`. |
| 113 | `return state` (1) | untested | Now killed by `TestAnAgentStateThatCannotBeMarshalledLeavesTheStateAsItWas`. |
| 154 | `if as.Join != nil && len(as.Join.Children) > 0 {` (4) | missing assertion | Now killed by `TestAProjectionCarriesAJoinOnlyWhileItWaitsOnAChild`. |
| 156 | `j.Children = append([]string(nil), j.Children...)` (1) | equivalent | Left: The copy of the join's children is marshalled at once; nothing keeps the slice. |
| 167 | `return json.RawMessage(`{}`)` (1) | equivalent | Left: A projection built from a state just read from valid JSON always marshals. |
| 176 | `if len(raw) == 0 \|\| json.Unmarshal(raw, &p) != nil {` (3) | equivalent | Left: Empty raw bytes fail to unmarshal and return the same zero projection. |
| 177 | `return AgentProjection{}` (1) | missing assertion | Now killed by `TestADamagedProjectionReadsAsNone`. |
| 244 | `if r == nil \|\| epoch <= 1 {` (3) | untested | Now killed by `TestAnActivationAtTheFirstEpochResumesNoTurn` (new file `domain/agentstate_epoch_test.go`; each of the three applied, seen). Reclassed on 2026-11-15 from equivalent: the reason given (a recorded step's epoch is at least 1) is not a refusal any store gives: a contract case that commits a step at epoch 0 on an actor no node has claimed was red on memory, SQLite and Postgres alike (see Findings). |
| 253 | `it := r.Back(ctx, 0)` (1) | equivalent | Left: `Back` of an index of zero or less starts at the head (`LedgerReader`'s contract), pinned on all three stores for 0 by `Ledger/ActorLedgerFromAndBack` and for negative indexes (the mutant's `-1`, `From` too) by `Ledger/ActorLedgerFromAndBackOfANonPositiveIndex` (new, green on memory, SQLite and Postgres). |
| 257 | `return nil, err` (1) | untested | Now killed by `TestAFailedLedgerReadFailsTheResume`. |
| 266 | `if e.Seq != 0 {` (2) | missing assertion | Now killed by `TestAStepReadWithoutItsRowTakesItsSeqsFromTheReceivedEntries`. |
| 279 | `if len(steps) == 0 {` (1) | equivalent | Left: Reversing and filling no steps returns the same nil. |
| 280 | `return nil, nil` (1) | equivalent | Left: Reversing and filling no steps returns the same nil. |
| 283 | `for i, j := 0, len(steps)-1; i < j; i, j = i+1, j-1 {` (1) | equivalent | Left: `i <= j` swaps the middle step with itself. |
| 283 | `for i, j := 0, len(steps)-1; i < j; i, j = i+1, j-1 {` (2) | missing assertion | Now killed by `TestAResumedTurnOfFourStepsIsReadOldestFirst`. |
| 290 | `continue` (1) | missing assertion | Now killed by `TestAStepReadWithoutItsRowTakesItsSeqsFromTheReceivedEntries`. |

## domain/meter.go

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 50 | `if v == 0 {` (1) | missing assertion | Now killed by `TestAMeterSumKeepsNoZeroEntry`. |
| 51 | `continue` (2) | untested | Now killed by `TestAMeterSumKeepsNoZeroEntry`. |
| 137 | `out = append(out, FieldDetail(prefix+".scope", "unknown_value", fmt.Sprintf("unk...` (1) | untested | One variant does not compile today; counted with its group. |
| 137 | `out = append(out, FieldDetail(prefix+".scope", "unknown_value", fmt.Sprintf("unk...` (1) | untested | Now killed by `TestACapOfAnUnknownScopeIsRefusedByName`. |
| 150 | `if c.Scope != CapSession && c.Scope != "" {` (1) | missing assertion | Now killed by `TestATellOnACapWithNoScopeIsRefusedForItsScopeOnly`. |
| 168 | `continue` (2) | untested | Now killed by `TestCapsOfARowAreCheckedByScopeAndEveryCapIsChecked`. |
| 173 | `want = "session"` (1) | missing assertion | Now killed by `TestCapsOfARowAreCheckedByScopeAndEveryCapIsChecked`. |
| 187 | `return nil` (1) | missing assertion | Now killed by `TestCloneCapsOfNilIsNilAndOtherwiseACopy`. |
| 267 | `if json.Unmarshal(raw, &r) != nil \|\| r.Counter == "" {` (1) | missing assertion | Now killed by `TestACapReachedBodyNeedsACounter`. |
| 268 | `return CapReached{}, false` (1) | untested | Now killed by `TestACapReachedBodyNeedsACounter`. |
| 309 | `start := -1` (2) | equivalent | Left: Agent paths all begin with a slash, so the first segment starts after it; a start of 0 or -2 changes nothing for such a path. The stores' paths do: `Sessions/CreateSession` (a root's is `/<id>`), `Steps/CommitStepHappyPath` and `Steps/StepSpawnBySend` (a child's extends its parent's). |
| 312 | `if start >= 0 && i > start {` (2) | equivalent | Left: `start` is -1 or at least 1 (`i+1`), so `> 0` and `>= 1` say the same (the code itself). |
| 312 | `if start >= 0 && i > start {` (2) | missing assertion | Now killed by `TestAPathHasNoEmptySegments`. |
| 365 | `if len(stops) == 0 \|\| (status != AgentRunning && status != AgentInitializing) {` (1) | missing assertion | Now killed by `TestAStopHoldsAnActorStillInitializing`. |
| 398 | `sc[i].Spent = sc[i].Spent.Clone()` (2) | missing assertion | Now killed by `TestAMeterViewIsACopyOfTheRowsItWasMadeFrom`. |
| 399 | `sc[i].Caps = CloneCaps(sc[i].Caps)` (1) | missing assertion | Now killed by `TestAMeterViewIsACopyOfTheRowsItWasMadeFrom`. |
| 407 | `if v == nil \|\| len(m) == 0 {` (2) | equivalent | Left: Adding an empty meter to each scope's sums leaves them as they were. |
| 421 | `return 0` (3) | untested | Now killed by `TestANilMeterViewHasSpentNothing`. |
| 430 | `return 0` (2) | untested | Now killed by `TestANilMeterViewHasSpentNothing`. |
| 473 | `where = fmt.Sprintf("%s's %s", r.Actor, r.Scope)` (1) | missing assertion | Now killed by `TestARefusalNamesTheCapsActorAndScope`. |
| 490 | `continue` (2) | untested | Now killed by `TestHeadroomIsTheTightestRefuseOrStopOfThatCounter`. |
| 494 | `continue` (1) | missing assertion | Now killed by `TestHeadroomIsTheTightestRefuseOrStopOfThatCounter`. |
| 496 | `h := max(t.At-spent, 0)` (2) | missing assertion | Now killed by `TestHeadroomIsTheTightestRefuseOrStopOfThatCounter`. |
| 497 | `if !ok \|\| h < head {` (1) | equivalent | Left: Replacing the head with an equal headroom changes nothing. |
| 497 | `if !ok \|\| h < head {` (1) | missing assertion | Now killed by `TestHeadroomIsTheTightestRefuseOrStopOfThatCounter`. |
| 512 | `if added.Get(c.Counter) == 0 {` (1) | missing assertion | Now killed by `TestMayStopNeedsAStopOnACounterTheCommitAdds`. |
| 513 | `continue` (2) | missing assertion | Now killed by `TestMayStopNeedsAStopOnACounterTheCommitAdds`. |

## domain/binding.go

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 123 | `return Invalid("a binding needs an id")` (1) | untested | Now killed by `TestABindingsShapeIsRefusedWhereItIsWrong`. |
| 125 | `return Invalid(fmt.Sprintf("binding %s: a target is one actor or one stream", b....` (1) | untested | Now killed by `TestABindingsShapeIsRefusedWhereItIsWrong`. |
| 129 | `if b.Source.Actor == "" {` (1) | missing assertion | Now killed by `TestABindingsShapeIsRefusedWhereItIsWrong`. |
| 130 | `return Invalid(fmt.Sprintf("binding %s: a %s source names an actor", b.ID, b.Sou...` (1) | untested | Now killed by `TestABindingsShapeIsRefusedWhereItIsWrong`. |
| 133 | `if b.Source.Definition == "" {` (1) | missing assertion | Now killed by `TestABindingsShapeIsRefusedWhereItIsWrong`. |
| 134 | `return Invalid(fmt.Sprintf("binding %s: a definition source names the definition...` (1) | untested | Now killed by `TestABindingsShapeIsRefusedWhereItIsWrong`. |
| 143 | `if b.Source.Kind == BindActor && b.Target.Actor != "" && b.Source.Actor == b.Tar...` (1) | equivalent | Left: Whenever a binding's source is an actor, the source actor is named (checked above), so equal to the target actor means the target actor is not empty. |
| 143 | `if b.Source.Kind == BindActor && b.Target.Actor != "" && b.Source.Actor == b.Tar...` (1) | missing assertion | Now killed by `TestABindingsShapeIsRefusedWhereItIsWrong`. |
| 144 | `return Invalid(fmt.Sprintf("binding %s: an actor does not bind its own outbox to...` (1) | missing assertion | Now killed by `TestABindingsShapeIsRefusedWhereItIsWrong`. |
| 209 | `return false` (1) | missing assertion | Now killed by `TestATypeRuleMatchesAHeardEntryOnlyByItsMessageKind`. |
| 214 | `return json.Unmarshal(body, &h) == nil && h.Type != "" && slices.Contains(types,...` (1) | missing assertion | Now killed by `TestATypeRuleMatchesAHeardEntryOnlyByItsMessageKind`. |
| 227 | `if json.Unmarshal(body, &p) != nil \|\| p.Role == "" {` (1) | missing assertion | Now killed by `TestAFactMatchesARoleOnlyByItsOwn`. |
| 228 | `return false` (1) | missing assertion | Now killed by `TestAFactMatchesARoleOnlyByItsOwn`. |
| 248 | `return 0, false` (2) | equivalent | Left: The depth of a miss is never read: every caller of `MatchBinding` reads it only when it matched (store/memory, store/sqlite, coordtest). |
| 251 | `return 0, src == nil && FactRoleMatches(b.Source.Roles, e.Body)` (1) | missing assertion | Now killed by `TestWhatASourceMatchesAndAtWhatDepth`. |
| 253 | `if src == nil \|\| src.SessionID != b.Session {` (1) | missing assertion | Now killed by `TestWhatASourceMatchesAndAtWhatDepth`. |
| 254 | `return 0, false` (2) | equivalent | Left: The depth of a miss is never read. |
| 256 | `if b.Target.Actor != "" && src.ID == b.Target.Actor {` (1) | equivalent | Left: The depth of a miss is never read. |
| 257 | `return 0, false` (2) | equivalent | Left: The depth of a miss is never read (and `src.ID` is never the empty id of a stream target). |
| 260 | `if len(segs) == 0 \|\| segs[0] == "" {` (3) | equivalent | Left: `strings.Split` never returns no segment, and a one-segment path names the actor itself. |
| 260 | `if len(segs) == 0 \|\| segs[0] == "" {` (1) | missing assertion | Now killed by `TestWhatASourceMatchesAndAtWhatDepth`. |
| 261 | `segs = []string{src.ID}` (1) | untested | Now killed by `TestWhatASourceMatchesAndAtWhatDepth`. |
| 268 | `return 0, false` (2) | equivalent | Left: The depth of a miss is never read. |
| 272 | `if root == nil \|\| root.ParentID != "" \|\| root.Template() != b.Source.Definition ...` (3) | missing assertion | Now killed by `TestWhatASourceMatchesAndAtWhatDepth`. |
| 273 | `return 0, false` (2) | equivalent | Left: The depth of a miss is never read. |
| 275 | `depth = len(segs) - 1` (2) | missing assertion | Now killed by `TestWhatASourceMatchesAndAtWhatDepth`. |
| 278 | `return 0, false` (2) | equivalent | Left: The depth of a miss is never read. |
| 282 | `return 0, false` (2) | equivalent | Left: The depth of a miss is never read. |
| 282 | `return 0, false` (1) | untested | Now killed by `TestWhatASourceMatchesAndAtWhatDepth`. |
| 285 | `return 0, false` (2) | equivalent | Left: The depth of a miss is never read. |
| 317 | `if len(body) == 0 {` (2) | missing assertion | Now killed by `TestADeliveryOfAnEntryWithNoBodyCarriesNull`. |
| 318 | `body = json.RawMessage(`null`)` (1) | untested | Now killed by `TestADeliveryOfAnEntryWithNoBodyCarriesNull`. |
| 385 | `return err` (1) | untested | Now killed by `TestWhatABehaviorMaySubscribeTo`. |
| 392 | `return nil` (1) | untested | Now killed by `TestWhatABehaviorMaySubscribeTo`. |
| 398 | `return err` (1) | untested | Now killed by `TestWhatABehaviorMaySubscribeTo`. |
| 400 | `if src == nil \|\| !Holds(from, *src) {` (1) | already killed | Already killed today by `TestStressSequential` (seen). |
| 414 | `child.ID, child.SessionID, child.ParentID, child.Granted = string(s.To), from.Se...` (1) | missing assertion | Now killed by `TestASpawnedChildIsTheSpawnersToAddressInTheSameStep`. |
| 470 | `return false` (1) | equivalent | Left: An empty `case` ends the switch, and the code after it ends in `return false` for a fact addressed to no one. |
| 471 | `case f == ForAll \|\| f == ForEveryone \|\| journal:` (1) | missing assertion | Now killed by `TestWhoSeesAnEntryOfWhichAudience`. |
| 544 | `f[StreamFieldFor] = string(e.For)` (1) | untested | Now killed by `TestAStreamEntrysFieldsCarryItsAudienceAndTheTimeItWasWritten`. |
| 547 | `f[StreamFieldAt] = e.CreatedAt.UTC().Format(time.RFC3339Nano)` (1) | missing assertion | Now killed by `TestAStreamEntrysFieldsCarryItsAudienceAndTheTimeItWasWritten`. |

## domain/step.go

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 117 | `continue` (1) | missing assertion | Now killed by `TestAStatesNoteIsReadOnlyFromANoteOfItsType`. |
| 123 | `if json.Unmarshal(n.Body, &b) == nil && b.SHA256 != "" {` (1) | missing assertion | Now killed by `TestAStatesNoteIsReadOnlyFromANoteOfItsType`. |
| 170 | `continue` (1) | missing assertion | Now killed by `TestAStatesNoteIsReadOnlyFromANoteOfItsType`. |
| 201 | `continue` (2) | already killed | Already killed today by `TestAStepsNotesSayExactlyWhatItDid` (seen). |
| 204 | `if json.Unmarshal(n.Body, &labels) == nil && len(labels) > 0 {` (3) | missing assertion | Now killed by `TestTheLabelsANoteRecordsAreTheOnesItsTypeNames`. |
| 204 | `if json.Unmarshal(n.Body, &labels) == nil && len(labels) > 0 {` (1) | already killed | Already killed today by `TestAStepsNotesSayExactlyWhatItDid` (seen). |
| 223 | `return nil` (1) | untested | Now killed by `TestCloningNotes`. |
| 280 | `return def, ok && def != ""` (1) | missing assertion | Now killed by `TestAddressForms`. |
| 299 | `func (a Address) IsActor() bool { return a != "" && !strings.HasPrefix(string(a)...` (1) | missing assertion | Now killed by `TestAddressForms`. |
| 415 | `return s.Type == string(KindTerminate) && s.To.IsActor() && string(s.To) != self...` (2) | missing assertion | Now killed by `TestWhichSendsAreTerminates`. |
| 424 | `return s.IsTerminate(from.ID) && to.ID == string(s.To) && MayTerminate(from, to)` (1) | missing assertion | Now killed by `TestWhichSendsAreTerminates`. |
| 432 | `return false` (1) | untested | Now killed by `TestWhoMayCloseWhom`. |
| 447 | `if s.To == Address(self) && s.Type == string(KindTerminate) && s.Spawn == nil {` (3) | missing assertion | Now killed by `TestWhatTerminatesItselfIsOnlyATerminateToSelf`. |
| 447 | `if s.To == Address(self) && s.Type == string(KindTerminate) && s.Spawn == nil {` (1) | already killed | Already killed today by `TestStressSequential` (seen). |
| 463 | `if len(ms) == 0 {` (2) | untested | Now killed by `TestSendsMadeOfMessagesOutboxRowsFactsAndTerminates`. |
| 464 | `return nil` (1) | untested | Now killed by `TestSendsMadeOfMessagesOutboxRowsFactsAndTerminates`. |
| 468 | `out[i] = MessageSend(m)` (1) | untested | Now killed by `TestSendsMadeOfMessagesOutboxRowsFactsAndTerminates`. |
| 468 | `(a line added)` (1) | already killed | Already killed today by `TestWakePathClosingOrderings` (seen). |
| 479 | `s.Type = string(KindBoot)` (1) | untested | Now killed by `TestASpawnsFirstMessageIsABootUnlessItSaysOtherwise`. |
| 514 | `if len(es) == 0 {` (2) | untested | Now killed by `TestSendsMadeOfMessagesOutboxRowsFactsAndTerminates`. |
| 515 | `return nil` (1) | untested | Now killed by `TestSendsMadeOfMessagesOutboxRowsFactsAndTerminates`. |
| 519 | `out[i] = OutboxSend(e)` (2) | untested | Now killed by `TestSendsMadeOfMessagesOutboxRowsFactsAndTerminates`. |
| 531 | `if len(evs) == 0 {` (2) | missing assertion | Now killed by `TestSendsMadeOfMessagesOutboxRowsFactsAndTerminates`. |
| 532 | `return nil` (1) | untested | Now killed by `TestSendsMadeOfMessagesOutboxRowsFactsAndTerminates`. |
| 549 | `if len(ids) == 0 {` (2) | untested | Now killed by `TestSendsMadeOfMessagesOutboxRowsFactsAndTerminates`. |
| 550 | `return nil` (1) | untested | Now killed by `TestSendsMadeOfMessagesOutboxRowsFactsAndTerminates`. |
| 554 | `out[i] = TerminateSend(id)` (2) | untested | Now killed by `TestSendsMadeOfMessagesOutboxRowsFactsAndTerminates`. |
| 566 | `if s.To.IsActor() && s.Spawn == nil {` (3) | untested | Now killed by `TestTheViewsOverAListOfSends`. |
| 567 | `out = append(out, Message{ID: s.ID, ToAgent: string(s.To), Kind: MessageKind(s.T...` (1) | untested | One variant does not compile today; counted with its group. |
| 589 | `(a line added)` (1) | untested | Now killed by `TestTheViewsOverAListOfSends`. |
| 590 | `out = append(out, OutboxEvent{AgentID: s.To.OutsideActor(""), Kind: s.Type, Payl...` (1) | untested | One variant does not compile today; counted with its group. |
| 612 | `(a line added)` (1) | untested | Now killed by `TestTheViewsOverAListOfSends`. |
| 613 | `out = append(out, string(s.To))` (1) | untested | Now killed by `TestTheViewsOverAListOfSends`. |
| 632 | `return false, nil` (1) | missing assertion | Now killed by `TestAWithdrawalIsRefusedForWhatIsNotTheActorsAndEmptyForWhatIsGone`. |
| 639 | `if len(ids) == 0 {` (1) | missing assertion | Now killed by `TestAWithdrawalNamesEachMessageOnce`. |
| 640 | `return nil` (1) | missing assertion | Now killed by `TestAWithdrawalNamesEachMessageOnce`. |
| 646 | `seen[id] = true` (1) | missing assertion | Now killed by `TestAWithdrawalNamesEachMessageOnce`. |
| 680 | `(a line added)` (1) | missing assertion | Now killed by `TestACommitIsCheckedWholeBeforeAStoreReadsAnything`. |
| 681 | `continue` (1) | missing assertion | Now killed by `TestACommitIsCheckedWholeBeforeAStoreReadsAnything`. |
| 684 | `return err` (1) | missing assertion | Now killed by `TestACommitIsCheckedWholeBeforeAStoreReadsAnything`. |
| 687 | `(a line added)` (1) | missing assertion | Now killed by `TestACommitIsCheckedWholeBeforeAStoreReadsAnything`. |
| 689 | `return err` (1) | untested | Now killed by `TestACommitIsCheckedWholeBeforeAStoreReadsAnything`. |
| 694 | `(a line added)` (1) | missing assertion | Now killed by `TestACommitIsCheckedWholeBeforeAStoreReadsAnything`. |
| 695 | `return err` (1) | untested | Now killed by `TestACommitIsCheckedWholeBeforeAStoreReadsAnything`. |
| 719 | `continue` (1) | equivalent | Left: A spawn's own position is never after the first spawn to the same address, so the check passes it either way. |
| 721 | `if j, ok := later[s.To]; ok && j > i {` (1) | equivalent | Left: A send that is no spawn is never at the spawn's position. |
| 742 | `case s.To == AddressEndSession && (s.Type != string(KindTerminate) \|\| s.Spawn !=...` (4) | missing assertion | Now killed by `TestARefusedSendSaysWhatIsWrongWithIt`. |
| 744 | `case s.To != ToNoOne && !s.To.IsActor() && !s.To.IsOutside() && s.To != AddressS...` (1) | missing assertion | Now killed by `TestARefusedSendSaysWhatIsWrongWithIt`. |
| 746 | `return Invalid(fmt.Sprintf("%s is a definition, not an addressee: send to each o...` (1) | missing assertion | Now killed by `TestARefusedSendSaysWhatIsWrongWithIt`. |
| 749 | `return Invalid(fmt.Sprintf("%q is not an address", s.To))` (1) | missing assertion | Now killed by `TestARefusedSendSaysWhatIsWrongWithIt`. |
| 754 | `case s.Spawn != nil && s.Spawn.Agent.ID != "" && s.Spawn.Agent.ID != string(s.To...` (1) | missing assertion | Now killed by `TestASpawnWhoseRowNamesNoIdIsTheSendsAddressee`. |
| 764 | `return Invalid(fmt.Sprintf("an audience is an outbox entry's; a send to %s has n...` (1) | untested | Now killed by `TestARefusedSendSaysWhatIsWrongWithIt`. |
| 767 | `if _, root := g.RootDefinition(); g == "" \|\| g == ToOutside \|\| g == ToNoOne \|\| g...` (1) | equivalent | Left: `g == ToOutside` is a case of `g.IsOutside()`. |
| 767 | `if _, root := g.RootDefinition(); g == "" \|\| g == ToOutside \|\| g == ToNoOne \|\| g...` (5) | missing assertion | Now killed by `TestAnAddressOneCannotHandOnIsRefusedWhoeverItIs`. |

## Counts per class

| File | Mutants | Missing assertion | Untested | Equivalent | Cosmetic | Already killed today | Possible defect |
|---|---:|---:|---:|---:|---:|---:|---:|
| `runtime/dispatcher.go` | 40 | 11 | 3 | 9 | 15 | 2 | 0 |
| `runtime/policy.go` | 21 | 17 | 1 | 3 | 0 | 0 | 0 |
| `domain/agentstate.go` | 29 | 13 | 6 | 10 | 0 | 0 | 0 |
| `domain/meter.go` | 40 | 19 | 14 | 7 | 0 | 0 | 0 |
| `domain/binding.go` | 55 | 21 | 11 | 22 | 0 | 1 | 0 |
| `domain/step.go` | 75 | 38 | 29 | 3 | 0 | 5 | 0 |
| All six | 260 | 119 | 64 | 54 | 15 | 8 | 0 |

Of the 119 missing assertions and 64 untested (183), 179 are killed by the new tests (seen: each applied,
the new tests alone run, one fails). The four others are the mutants that do not compile today, each in a
group the new tests do kill. Every equivalent and every cosmetic mutant survived the whole suite today as
well; the reason is in the table, and where it rests on something a store does the row names the contract case
that pins it (the fix-up below).

## Tests added

All are test files beside the code, in the style of the tests there (the memory stores, the fake clock,
nothing sleeps). None is a contract case: every rule here is a pure function of `domain` that the stores
call (a step's shape, a binding's match, the meter), so each store is held to it already, and no store
differs. Mutants killed, as seen with the new tests alone (the first to fail):

- `runtime/policy_batch_test.go` (17 mutants of `policy.go`): `TestABatchWithNeitherCountNorAgeHoldsNothing`
  (5), `TestABatchOfAnAgeAloneHoldsUntilTheOldestHasWaited` (4), `TestABatchOfOneNanosecondIsAnAgeLikeAnyOther`
  (3), `TestABatchDeadlineHoldsForNothingThereIsNoAgeFor` (3), `TestABatchOfOneMessageClaimsOnTheCountNotTheAge`
  (1), `TestABatchAgesFromTheOldestMessageWhateverItsPlaceInTheList` (1).
- `runtime/dispatcher_bounds_test.go` (14 of `dispatcher.go`):
  `TestAClaimForAParkedAgentIsHandedBackAndTheClaimsAfterItAreStillHosted` (5),
  `TestALingeringNoticeHoldsASlotAgainstANewNoticeAndThePoll` (2),
  `TestAPollSumsTheMessagesItsClaimsWereHandedAndHostsPastAHeldOne` (2),
  `TestAPollThatCannotClaimIsCountedAsAnIdleTick` (2),
  `TestAClaimAfterALingerIsNotMadeOnceTheNodeIsFull` (1),
  `TestALingerThatEndsLeavesNothingForALaterNoticeToJoin` (1),
  `TestAnUnhintedNoticeLingersLongerByTheLoadOnTheNode` (1).
- `domain/agentstate_edges_test.go` (16 of `agentstate.go`): `TestAProjectionCarriesAJoinOnlyWhileItWaitsOnAChild`
  (4), `TestEveryFieldAloneMakesAnAgentStateNotEmpty` (3),
  `TestAStepReadWithoutItsRowTakesItsSeqsFromTheReceivedEntries` (3), `TestAResumedTurnOfFourStepsIsReadOldestFirst`
  (2), `TestADamagedAgentStateReadsAsNone`, `TestADamagedProjectionReadsAsNone`,
  `TestAFailedLedgerReadFailsTheResume`, `TestAnAgentStateThatCannotBeMarshalledLeavesTheStateAsItWas` (1 each).
- `domain/meter_edges_test.go` (32 of `meter.go`): `TestHeadroomIsTheTightestRefuseOrStopOfThatCounter` (6),
  `TestANilMeterViewHasSpentNothing` (5), `TestAMeterSumKeepsNoZeroEntry` (3),
  `TestAMeterViewIsACopyOfTheRowsItWasMadeFrom` (3), `TestCapsOfARowAreCheckedByScopeAndEveryCapIsChecked` (3),
  `TestMayStopNeedsAStopOnACounterTheCommitAdds` (3), `TestACapReachedBodyNeedsACounter` (2),
  `TestAPathHasNoEmptySegments` (2), and one each of `TestACapOfAnUnknownScopeIsRefusedByName`,
  `TestARefusalNamesTheCapsActorAndScope`, `TestAStopHoldsAnActorStillInitializing`,
  `TestATellOnACapWithNoScopeIsRefusedForItsScopeOnly`, `TestCloneCapsOfNilIsNilAndOtherwiseACopy`.
- `domain/agentstate_epoch_test.go` (3 of `agentstate.go`, added in the fix-up): `TestAnActivationAtTheFirstEpochResumesNoTurn` (3).
- `domain/binding_edges_test.go` (32 of `binding.go`): `TestWhatASourceMatchesAndAtWhatDepth` (10),
  `TestABindingsShapeIsRefusedWhereItIsWrong` (8), `TestADeliveryOfAnEntryWithNoBodyCarriesNull` (3),
  `TestWhatABehaviorMaySubscribeTo` (3), `TestAFactMatchesARoleOnlyByItsOwn` (2),
  `TestAStreamEntrysFieldsCarryItsAudienceAndTheTimeItWasWritten` (2),
  `TestATypeRuleMatchesAHeardEntryOnlyByItsMessageKind` (2),
  `TestASpawnedChildIsTheSpawnersToAddressInTheSameStep` (1), `TestWhoSeesAnEntryOfWhichAudience` (1).
- `domain/step_edges_test.go` (65 of `step.go`): `TestSendsMadeOfMessagesOutboxRowsFactsAndTerminates` (17),
  `TestARefusedSendSaysWhatIsWrongWithIt` (8), `TestACommitIsCheckedWholeBeforeAStoreReadsAnything` (7),
  `TestTheViewsOverAListOfSends` (6), `TestAnAddressOneCannotHandOnIsRefusedWhoeverItIs` (5), and
  `TestAWithdrawalNamesEachMessageOnce`, `TestTheLabelsANoteRecordsAreTheOnesItsTypeNames`,
  `TestWhatTerminatesItselfIsOnlyATerminateToSelf`, `TestWhichSendsAreTerminates`,
  `TestAStatesNoteIsReadOnlyFromANoteOfItsType` (3 each), `TestAddressForms` (2), and one each of
  `TestASpawnWhoseRowNamesNoIdIsTheSendsAddressee`, `TestASpawnsFirstMessageIsABootUnlessItSaysOtherwise`,
  `TestAWithdrawalIsRefusedForWhatIsNotTheActorsAndEmptyForWhatIsGone`, `TestCloningNotes`,
  `TestWhoMayCloseWhom`.

No existing test was changed.

## Findings

No mutant reads as a defect of the code (no possible defect) and no new test of the first pass is red on today's code.
The fix-up of 2026-11-15 (below) found one thing a contract case showed:

- **A step can be committed at epoch 0 on an actor no node has claimed (size S to decide, S to pin).** A case
  `Steps/ACommitAtEpochZeroIsRefused` (create a forest, commit a final step at `Epoch: 0` on a root never claimed;
  expected: refused as `conflict.stale_epoch` or another `conflict`, nothing written; seen: no error, the state
  written) was red on memory, SQLite and Postgres alike, so the stores agree and the case was not committed. The
  epoch fence compares the commit's epoch with the row's, and a never-claimed row is at epoch 0 with no lease. No
  runtime path commits without a claim; whether the store should refuse is the owner's call. It is why the
  mutants of `agentstate.go` line 244 are untested and not equivalent.

Notes that are not defects:

- `splitPath` (`domain/meter.go`) drops the first segment of a path that does not begin with a slash
  (`AncestorIDs` of `a/b/c` is `b`, not `b, a`). Every agent path is built with a leading slash, so the
  mutants of its start value are equivalent; a path without one would read wrongly.
- Tests that already existed kill sweep survivors, by chance and not by design: `TestStressSequential`
  (`binding.go` line 400, `step.go` line 447), `TestWakePathClosingOrderings` (`step.go` line 468),
  `TestAStepsNotesSayExactlyWhatItDid` (`step.go` lines 201, 204), `TestACloseThatAppliedWithItsReplyLost`
  and `TestATerminateClosesAParkedChild` (`dispatcher.go` lines 143, 161).

## Fix-up of 2026-11-15: what rests on a store

A mutant is equivalent only when the code itself makes its outcome the same. Where the reason was that a store
refuses or answers a certain way, the row must name the contract case (`domain/coordtest`, run on memory, SQLite
and Postgres) that pins it. Every equivalent row was read for that. Rows changed: `dispatcher.go` 110 (second
row), 129, 157, 183, 215 and 265 and 271 (second row) name their cases; `agentstate.go` 244 (three mutants,
equivalent to untested) and 253 name the new unit test and the new case; `meter.go` 309 and 312 name the cases that
pin the paths. New contract cases (`domain/coordtest/downstream.go`, all green on memory and SQLite in the unit
run and on Postgres under `-tags integration`): `Claims/AClaimOfAnEmptyActorIDIsRefusedAsUnknown` (an empty actor
id is `not_found.agent` for `GetAgent` and `ClaimAgent`, and a claim of it takes nothing),
`Claims/ARefusedClaimHandsNothingBack` (a claim, `ClaimDue` and `PeekDue` refused under a done context hand back no
win, no claims, no rows) and `Ledger/ActorLedgerFromAndBackOfANonPositiveIndex` (`From` and `Back` of an index of
zero or less, every page size). The mutant of line 110 is not killed by any of them (the contract cases pin the
store's refusal and the policy's empty-batch decline stands in front of it; applied, `./runtime/` and
`./store/memory/` stayed green, seen), so its row stays equivalent, with the case named. No other row rested on a
store.

## What was left, and why

- Fifteen log lines of the dispatcher (cosmetic).
- Fifty-four equivalent mutants, each with its reason in the table. The largest group is the depth that
  `MatchBinding` returns beside `false` (17 mutants of nine returns): every caller reads it only when the
  binding matched. Two rest on a contract and not on a test of their own: a done context is refused by every store
  (`dispatcher.go` line 129), and `Back` of an index of zero or less starts at the head (`agentstate.go` line 253).
- Nothing was left for being a wall-clock bound: the dispatcher's timers are the fake timers'.

One test of the dispatcher, `TestAClaimAfterALingerIsNotMadeOnceTheNodeIsFull`, waits for the end of a
linger by reading the table of lingering notices until it is empty (a loop of `Gosched` under the hang
guard), since the goroutine's end has no hook; it was run thirty times under `-race` with the others.

## Checks

Run in the worktree on the branch `mutation-triage-a`: `go build ./...` (5.7 s), `go vet ./...` and
`go vet -tags integration ./domain/... ./store/...` clean; `go test -race ./domain/... ./store/memory/...
./store/sqlite/... ./runtime/...` green (`domain` 7.4 s, `domain/coordtest` 1.2 s, `domain/coordtest/stress`
18.3 s, `store/memory` 75.5 s, `store/sqlite` 141.0 s, `runtime` 3.8 s; before the change `domain` 7.1 s and
`runtime` 3.5 s); `internal/boundaries` under `-race` green (37.5 s); `tests/shipped` green (2.8 s). The
Postgres suite was not run in the first pass: no contract case was added; the fix-up ran it (see its section).
