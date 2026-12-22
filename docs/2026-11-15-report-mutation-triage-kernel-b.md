# The kernel's surviving mutants, triaged: part B

**Report · stands · written by the owner with Claude sessions.**

This is the third triage of the 2026-11-13 mutation sweep (the first is
`2026-11-12-report-mutation-triage-runtime.md`, the second `2026-11-15-report-mutation-triage-kernel-a.md`). Part B
takes `domain/fork.go`: the planning of a fork, which the memory and the SQLite store call (Postgres has the same
rule in SQL, `_fork_*`). `store/memory/coordination.go` is the last part. Test code and this document only: no
product file changed.

## The sweep

It ran on 2026-11-13. The file's figures, as the sweep's report counts them:

| File | Killed | Timed out | Out of memory | Survived | Not covered | Did not build | Score |
|---|---:|---:|---:|---:|---:|---:|---:|
| `domain/fork.go` | 185 | 102 | 4 | 120 | 43 | 45 | 71% |

The 163 mutants of the survived and not-covered columns (120 and 43) are what is sorted below. The judging
command is `go test -failfast -count=1 ./domain/ ./store/memory/ ./runtime/` (`mutation/targets.tsv`).

## How this was done

The file has changed since 13 November (the close's outcome, 21482a01): its lines from 958 on moved by one, so
each mutant was placed by the text of the line it changed (every line was found). Each was then applied, by a
script that replays the sweep's diff at the placed line, to a clean copy of the tree and judged by the file's
command with `-timeout 10m`, one test process at a time: 163 mutants in 1,829 s (30.5 minutes; 7.7 s for one that
compiles and passes, up to 210 s for one that loops). Nine do not compile today (the tool joined strings with `-`
or left a name unused; the sweep had them as not covered because it never built them): they are counted with
their line and were not applied. Nine were killed by a test written since, all `TestStressSequential` but one
(`TestWakePathClosingOrderings`). Four mutants only add a `break` at the head of a loop body (lines 46, 629, 1013 and 1029) and were placed by position; two (lines 640 and 1017) replace a block and were applied by hand (the unpark branch emptied, the function literal of `ForestPlaces` emptied).

The new tests were then shown to kill their mutants: each of the 145 that compile and survived the whole suite
was applied in the clean copy and the new tests alone (`./domain/ -run` over their names) were run; the first
test to fail is the one named. Nothing was applied in the worktree (`git status` shows only the new test files
and this document). Where a mutant survived the new tests it is either equivalent, with the reason, or was killed
by an assertion added after the first run (three: lines 740, 802 and 938). A mutant killed by a new test is a
missing assertion when the sweep called it a survivor and untested when it called it not covered.

The rule of part A's fix-up holds here: a mutant is equivalent only when the code itself makes the outcome the
same. Every equivalent row of this file rests on the code, on the language, or on a fact about the rows the file
reads (unique positions, distinct indexes), and the rows that rest on the last name the contract case that pins
it. `PlanFork` is a function of `domain` that the memory and the SQLite store call; the new tests are unit tests
of it, so Postgres, which has the same rule in SQL, is held by the contract fork cases that already existed and not
by these (see what was left).

Where a line has two kinds of outcome it has two rows. The `Line` column is today's line.

### ForkStepCount

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 46 | (a line added: a `break` before `if e.Entry != EntryStep {`) (1) | untested | Now killed by `TestForkStepCountStopsAtTheForksOwnFirstStep`. |
| 47 | `continue` (2) | untested | Now killed by `TestForkStepCountStopsAtTheForksOwnFirstStep`. |
| 49 | `if e.OriginPos == 0 {` (2) | untested | Now killed by `TestForkStepCountStopsAtTheForksOwnFirstStep`. |
| 50 | `return n, true` (1) | untested | Now killed by `TestForkStepCountStopsAtTheForksOwnFirstStep`. |
| 52 | `if e.OriginPos <= at {` (1) | untested | Now killed by `TestForkStepCountStopsAtTheForksOwnFirstStep`. |
| 53 | `n++` (1) | untested | Now killed by `TestForkStepCountStopsAtTheForksOwnFirstStep`. |

### ForkCmd.Validate

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 129 | `details = append(details, FieldDetail("from", "required", "the origin session i...` (1) | untested | Now killed by `TestAForkCommandNamesWhatItIsMissing`. |
| 131 | `if c.At <= 0 {` (2) | missing assertion | Now killed by `TestAForkCommandNamesWhatItIsMissing`. |
| 132 | `details = append(details, FieldDetail("at", "range.min", "a ledger position (> ...` (1) | missing assertion | Now killed by `TestAForkCommandNamesWhatItIsMissing`. |
| 135 | `details = append(details, FieldDetail("new_id", "required", "the fork's session...` (1) | untested | Now killed by `TestAForkCommandNamesWhatItIsMissing`. |
| 138 | `details = append(details, FieldDetail("by", "required", "the forking subject is...` (1) | untested | Now killed by `TestAForkCommandNamesWhatItIsMissing`. |

### NearestForkPoints and IsForkPoint

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 176 | `i := sort.Search(len(ends), func(i int) bool { return ends[i] >= at })` (1) | missing assertion | Now killed by `TestTheNearestWriteEndsOfAPositionThatIsOne`. |
| 181 | `if ends[i] > at {` (1) | missing assertion | Now killed by `TestTheNearestWriteEndsOfAPositionThatIsOne`. |

### ErrForkPosition and ForkPointsOf

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 200 | `if before > 0 {` (1) | missing assertion | Now killed by `TestAForkPositionRefusalNamesOnlyTheSidesThatExist`. |
| 203 | `if after > 0 {` (3) | missing assertion | Now killed by `TestAForkPositionRefusalNamesOnlyTheSidesThatExist`. |
| 217 | `n, perr := strconv.ParseInt(d.Message, 10, 64)` (1) | missing assertion | Now killed by `TestForkPointsAreReadAtTheirFullWidthAndAMalformedOneIsSkipped`. |
| 219 | `continue` (1) | missing assertion | Now killed by `TestForkPointsAreReadAtTheirFullWidthAndAMalformedOneIsSkipped`. |

### ForkGrants

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 241 | `if n, ok := agentIDs[c.AgentID]; ok && c.AgentID != "" {` (1) | missing assertion | Now killed by `TestForkGrantsRekeyOnlyWhatHasAnAgentID`. |

### idChar and RekeyIDs

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 252 | `return b == '-' \|\| b == '_' \|\| (b >= '0' && b <= '9') \|\| (b >= 'a' && b <= 'z')...` (12) | missing assertion | Now killed by `TestARekeyReadsTheCharactersAnIDIsMadeOf`. |
| 263 | `if len(ids) == 0 \|\| s == "" {` (1) | equivalent | Left: A shortcut: with no ids, or an empty string, the loop copies the string unchanged (checked by hand: the result is the input). |
| 263 | `if len(ids) == 0 \|\| s == "" {` (2) | equivalent | Left: As the line above: a shortcut. |
| 264 | `return s` (1) | equivalent | Left: As the line above: a shortcut. |
| 275 | `return len(olds[i]) > len(olds[j])` (1) | missing assertion | Now killed by `TestOfTwoIDsWhereOneEndsAtATokenTheLongerWins`. |
| 275 | `return len(olds[i]) > len(olds[j])` (1) | equivalent | Left: Reached only when the two lengths differ (`!=` guards it). |
| 277 | `return olds[i] < olds[j]` (1) | equivalent | Left: The old ids are the map's keys, distinct, so two never compare equal. |
| 287 | `break` (1) | missing assertion | Now killed by `TestOfTwoIDsWhereOneEndsAtATokenTheLongerWins`. |

### SpawnedChild and ForkCopies

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 316 | `return ""` (1) | equivalent | Left: A payload that fails to unmarshal leaves `Child` empty (`json.Unmarshal` checks the whole document before it sets a field, and the one field is a string), so `return p.Child` answers the same. |
| 329 | `if p, ok := spawns[a.ID]; a.ParentID == "" \|\| (ok && p <= at) {` (1) | missing assertion | Now killed by `TestAForkCopiesTheChildrenSpawnedAtOrBeforeIt`. |

### ComposeForkIDs

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 432 | `if len(prior) == 0 && len(ids) == 0 {` (1) | missing assertion | Now killed by `TestComposedForkIDsOfAnOriginThatCopiedAndAForkThatCopiesNothing`. |
| 435 | `out := make(map[string]string, len(prior)+len(ids))` (1) | equivalent | Left: The map's size hint: a negative hint is treated as zero by the runtime and the map holds the same keys. |

### PlanFork

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 499 | `return ForkPlan{}, err` (1) | untested | Now killed by `TestAForkIsRefusedWhereTheCommandIsInvalidOrNoWriteEnds`. |
| 510 | `if p > 0 && p <= at {` (4) | missing assertion | Now killed by `TestAForkAtTheEndOfTheLastTurnPositionsEveryRowAfterTheForkedEvent`. |
| 546 | `continue` (1) | missing assertion | Now killed by `TestAForkAtTheEndOfTheLastTurnPositionsEveryRowAfterTheForkedEvent`. |
| 549 | `if !ok \|\| n == "" {` (1) | missing assertion | Now killed by `TestAForkWithoutAnIDForWhatItCopiesIsRefusedByName`. |
| 551 | `continue` (1) | missing assertion | Now killed by `TestAForkWithoutAnIDForWhatItCopiesIsRefusedByName`. |
| 556 | `if len(missing) > 0 {` (1) | missing assertion | Now killed by `TestAForkWithoutAnIDForWhatItCopiesIsRefusedByName`. |
| 557 | `return ForkPlan{}, Invalid("an id for every copied agent is required",` (1) | missing assertion | Now killed by `TestAForkWithoutAnIDForWhatItCopiesIsRefusedByName`. |
| 568 | `if b.Made == MadeBySpawn && b.ID == SpawnBindingID(b.Source.Actor) {` (2) | missing assertion | Now killed by `TestAForkWithoutAnIDForWhatItCopiesIsRefusedByName`. |
| 575 | `continue` (1) | missing assertion | Now killed by `TestAForkAtTheEndOfTheLastTurnPositionsEveryRowAfterTheForkedEvent`. |
| 575 | `continue` (1) | missing assertion | Now killed by `TestAForkWithoutAnIDForWhatItCopiesIsRefusedByName`. |
| 613 | `if st.Epoch > x.epoch {` (1) | equivalent | Left: Equal epochs assign the same value. |
| 618 | `x.turns++` (1) | missing assertion | Now killed by `TestAnAgentOfAForkIsTheOriginsAsOfTheForkPoint`. |
| 619 | `if st.Epoch > x.finalEpoch {` (1) | equivalent | Left: Equal epochs assign the same value. |
| 629 | `if m.Seq <= at && m.Kind == KindTerminate {` (1) | missing assertion | Now killed by `TestWhatAForkDoesWithClosedAndClosingActors`. |
| 629 | (a line added: a `break` before `if m.Seq <= at && m.Kind == KindTerminate {`) (1) | already killed | Already killed today by `TestStressSequential` (seen). |
| 630 | `f(m.ToAgent).terminated = true` (1) | already killed | Already killed today by `TestStressSequential` (seen). |
| 634 | `if ev.Pos <= at && ev.AgentID != "" {` (1) | equivalent | Left: An event with no agent id parses as a park, and `f("")` is a throwaway fact nobody reads. |
| 636 | `if x := f(ev.AgentID); ev.Pos > x.parkPos {` (1) | equivalent | Left: Two events of one session never share a position (one sequence allocates them; pinned by `Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`, new), and `parkPos` holds another event's position or 0. |
| 640 | `if x := f(ev.AgentID); ev.Pos > x.parkPos {` (1) | equivalent | Left: As line 636: positions are unique. |
| 640 | `if x := f(ev.AgentID); ev.Pos > x.parkPos {` (1) | untested | Now killed by `TestAnAgentOfAForkIsTheOriginsAsOfTheForkPoint`. |
| 641 | `x.parked, x.parkPos = false, ev.Pos` (1) | untested | Now killed by `TestAnAgentOfAForkIsTheOriginsAsOfTheForkPoint`. |
| 652 | `sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })` (1) | equivalent | Left: Equal slots are the same number: their order cannot be seen. |
| 671 | `break` (1) | missing assertion | Now killed by `TestBindingsAreCopiedWithTheirCursorsMappedToTheForksPositions`. |
| 671 | `break` (1) | equivalent | Left: The slots are sorted ascending, so every slot after the first past the cursor is past it too: `continue` skips the same ones `break` does. |
| 719 | `continue` (1) | missing assertion | Now killed by `TestAForkAtTheEndOfTheLastTurnPositionsEveryRowAfterTheForkedEvent`. |
| 731 | `n.Granted = nil` (1) | missing assertion | Now killed by `TestAnAgentOfAForkIsTheOriginsAsOfTheForkPoint`. |
| 734 | `n.Granted = append(n.Granted, g)` (1) | untested | Now killed by `TestAnAgentOfAForkIsTheOriginsAsOfTheForkPoint`. |
| 740 | `n.Modules = make(map[string]json.RawMessage, len(a.Modules))` (1) | missing assertion | Now killed by `TestAnAgentOfAForkIsTheOriginsAsOfTheForkPoint`. |
| 751 | `n.LeaseHolder, n.LeaseExpiresAt = "", nil` (1) | missing assertion | Now killed by `TestAnAgentOfAForkIsTheOriginsAsOfTheForkPoint`. |
| 752 | `n.TurnCount, n.FailedTurns = x.turns, 0` (3) | missing assertion | Now killed by `TestAnAgentOfAForkIsTheOriginsAsOfTheForkPoint`. |
| 757 | `if copied[d.ID] && (d.ID == a.ID \|\| strings.HasPrefix(d.Path, a.Path+"/")) {` (1) | equivalent | Left: An agent that is not copied has no meter (`x.meter` is added only for copied agents), so adding it changes nothing. |
| 762 | `n.LastTurnAt = &last` (1) | missing assertion | Now killed by `TestAnAgentOfAForkIsTheOriginsAsOfTheForkPoint`. |
| 767 | `closedIDs[a.ID] = true` (1) | missing assertion | Now killed by `TestAClosedActorsDrainedInboxStaysDrained`. |
| 768 | `n.Status = AgentClosed` (1) | equivalent | Left: A row with a close position is closed (`Actors/CloseTakesAPosition`: the write that closes an actor sets both), so the copied status is already `AgentClosed`. |
| 772 | `n.ClosedAt = &t` (1) | missing assertion | Now killed by `TestWhatAForkDoesWithClosedAndClosingActors`. |
| 774 | `case (a.Status == AgentClosing \|\| a.Status == AgentClosed) && x.terminated:` (2) | missing assertion | Now killed by `TestWhatAForkDoesWithClosedAndClosingActors`. |
| 774 | `case (a.Status == AgentClosing \|\| a.Status == AgentClosed) && x.terminated:` (1) | already killed | Already killed today by `TestStressSequential` (seen). |
| 777 | `// parked as of At: a park is a final step that sets the status` (1) | already killed | Already killed today by `TestStressSequential` (seen). |
| 790 | `sort.Slice(msgs, func(i, j int) bool { return msgs[i].Seq < msgs[j].Seq })` (1) | equivalent | Left: As line 817: messages have distinct seqs (positions of one sequence). |
| 792 | `if m.Seq > at \|\| !copied[m.ToAgent] {` (1) | missing assertion | Now killed by `TestARowOfAnActorThatIsNotCopiedIsNotCopied`. |
| 793 | `continue` (1) | missing assertion | Now killed by `TestARowOfAnActorThatIsNotCopiedIsNotCopied`. |
| 802 | `case m.ProcessedAt != nil && m.ProcessedPos > 0 && m.ProcessedPos <= at:` (1) | equivalent | Left: A message is consumed by a row after its own, so a consumed message's position is at least 2 (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`, new): `> 0` and `> 1` say the same. |
| 802 | `case m.ProcessedAt != nil && m.ProcessedPos > 0 && m.ProcessedPos <= at:` (1) | missing assertion | Now killed by `TestAClosedActorsDrainedInboxStaysDrained`. |
| 805 | `case m.ProcessedAt != nil && m.ProcessedPos == 0 && closedIDs[m.ToAgent]:` (2) | missing assertion | Now killed by `TestWhatAForkDoesWithClosedAndClosingActors`. |
| 805 | `case m.ProcessedAt != nil && m.ProcessedPos == 0 && closedIDs[m.ToAgent]:` (1) | already killed | Already killed today by `TestStressSequential` (seen). |
| 805 | `case m.ProcessedAt != nil && m.ProcessedPos == 0 && closedIDs[m.ToAgent]:` (3) | missing assertion | Now killed by `TestAClosedActorsDrainedInboxStaysDrained`. |
| 806 | `t := *m.ProcessedAt // a closed agent's drained inbox` (1) | missing assertion | Now killed by `TestAClosedActorsDrainedInboxStaysDrained`. |
| 807 | `n.ProcessedAt, n.ProcessedPos, n.Withdrawn = &t, 0, false` (1) | missing assertion | Now killed by `TestAClosedActorsDrainedInboxStaysDrained`. |
| 810 | `n.ProcessedAt, n.ProcessedEpoch, n.ProcessedPos, n.Withdrawn = nil, 0, 0, false` (1) | missing assertion | Now killed by `TestAForkInTheMiddleOfAConversationLeavesWhatWasStillToBeConsumed`. |
| 817 | `sort.Slice(steps, func(i, j int) bool { return steps[i].Pos < steps[j].Pos })` (1) | equivalent | Left: Steps of one session have distinct positions (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`). |
| 819 | `if st.Pos > at \|\| !copied[st.AgentID] {` (1) | missing assertion | Now killed by `TestARowOfAnActorThatIsNotCopiedIsNotCopied`. |
| 820 | `continue` (1) | missing assertion | Now killed by `TestARowOfAnActorThatIsNotCopiedIsNotCopied`. |
| 830 | `n.Meter = st.Meter.Clone()` (1) | missing assertion | Now killed by `TestAForkAtTheEndOfTheLastTurnPositionsEveryRowAfterTheForkedEvent`. |
| 836 | `sort.Slice(outbox, func(i, j int) bool { return outbox[i].Pos < outbox[j].Pos })` (1) | equivalent | Left: As line 817: distinct positions. |
| 838 | `if e.Pos > at \|\| !copied[e.AgentID] {` (1) | missing assertion | Now killed by `TestARowOfAnActorThatIsNotCopiedIsNotCopied`. |
| 838 | `if e.Pos > at \|\| !copied[e.AgentID] {` (1) | already killed | Already killed today by `TestStressSequential` (seen). |
| 839 | `continue` (1) | missing assertion | Now killed by `TestARowOfAnActorThatIsNotCopiedIsNotCopied`. |
| 844 | `n.Payload = rekey(e.Payload)` (1) | missing assertion | Now killed by `TestAForkAtTheEndOfTheLastTurnPositionsEveryRowAfterTheForkedEvent`. |
| 854 | `sort.Slice(events, func(i, j int) bool { return events[i].Pos < events[j].Pos })` (1) | equivalent | Left: As line 817: distinct positions. |
| 857 | `continue` (1) | equivalent | Left: The events are sorted by position just above, so every event after the first one past At is past it too: `break` and `continue` leave the same rows. |
| 857 | `continue` (1) | missing assertion | Now killed by `TestAForkAtTheEndOfTheLastTurnPositionsEveryRowAfterTheForkedEvent`. |
| 871 | `return index[i].AgentID < index[j].AgentID` (1) | missing assertion | Now killed by `TestAForkAtTheEndOfTheLastTurnPositionsEveryRowAfterTheForkedEvent`. |
| 871 | `return index[i].AgentID < index[j].AgentID` (1) | equivalent | Left: Reached only when the two agent ids differ (`!=` guards it). |
| 873 | `return index[i].Index < index[j].Index` (1) | equivalent | Left: An agent's actor-index rows have distinct indexes (`Ledger/ActorLedgerIndexes`, gap-free from 1), so two rows of one agent never compare equal. |
| 876 | `if !copied[r.AgentID] \|\| r.Pos > at {` (1) | missing assertion | Now killed by `TestARowOfAnActorThatIsNotCopiedIsNotCopied`. |
| 892 | `sort.Slice(binds, func(i, j int) bool { return binds[i].ID < binds[j].ID })` (1) | already killed | Already killed today by `TestWakePathClosingOrderings` (seen). |
| 896 | `continue` (1) | already killed | Already killed today by `TestStressSequential` (seen). |
| 906 | `n.StartNow = false` (1) | missing assertion | Now killed by `TestBindingsAreCopiedWithTheirCursorsMappedToTheForksPositions`. |
| 919 | `// a binding the fork did not copy: the id stays unique per fork` (2) | missing assertion | Now killed by `TestAForkAtTheEndOfTheLastTurnPositionsEveryRowAfterTheForkedEvent`. |
| 920 | `plan.Messages[i].ID = m.ID + "@" + cmd.NewID` (2) | does not compile | Does not compile today; counted with its line, not applied. |
| 938 | `if ri := ComposeForkIDs(src.Rekey.IDs, ids); len(ri) > 0 {` (1) | missing assertion | Now killed by `TestAForkBeforeAChildWasSpawnedCopiesNothingOfIt`. |
| 938 | `if ri := ComposeForkIDs(src.Rekey.IDs, ids); len(ri) > 0 {` (2) | missing assertion | Now killed by `TestAForkOfNoActorsReadsNothingRekeyed`. |

### forkCaps

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 959 | `if len(added) == 0 {` (1) | equivalent | Left: `CloneCaps(origin)` and `append(CloneCaps(origin), CloneCaps(nil)...)` hold the same caps (nil stays nil, an empty slice stays empty). |
| 960 | `return CloneCaps(origin)` (1) | equivalent | Left: As line 958: the fall-through holds the same caps. |

### copyLabels

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 984 | `return nil` (1) | missing assertion | Now killed by `TestAReplayForkAndAForkOntoADefinitionAndWithCaps`. |

### ForkBindingCopied

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 998 | `return false` (1) | already killed | Already killed today by `TestStressSequential` (seen). |
| 1000 | `if b.Source.Kind == BindActor \|\| b.Source.Kind == BindForest {` (2) | missing assertion | Now killed by `TestWhichBindingsAForkCopies`. |
| 1001 | `return copied[b.Source.Actor]` (1) | missing assertion | Now killed by `TestWhichBindingsAForkCopies`. |

### ForestPlaces

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1013 | `byID[a.ID] = a` (1) | untested | Now killed by `TestAnActorsPlaceIsItsDefinitionNameAndKeyUnderItsParents`. |
| 1013 | (a line added: a `break` before `byID[a.ID] = a`) (1) | untested | Now killed by `TestAnActorsPlaceIsItsDefinitionNameAndKeyUnderItsParents`. |
| 1017 | `place = func(a Agent, depth int) string {` (1) | untested | Now killed by `TestAnActorsPlaceIsItsDefinitionNameAndKeyUnderItsParents`. |
| 1019 | `return p` (1) | equivalent | Left: Left, not determined to be equivalent: the memo returns what a recompute gives except past the 64-parent cap, where an actor first placed deep in a chain keeps its cut place when listed again. Only a forest deeper than 64 shows it (a note below). |
| 1021 | `p := "/" + a.Template() + ":" + a.Name + ":" + a.InstanceKey` (5) | does not compile | Does not compile today; counted with its line, not applied. |
| 1022 | `if parent, ok := byID[a.ParentID]; ok && depth < 64 {` (4) | untested | Now killed by `TestAPlaceClimbsAtMostSixtyFourParents`. |
| 1022 | `if parent, ok := byID[a.ParentID]; ok && depth < 64 {` (1) | does not compile | Does not compile today; counted with its line, not applied. |
| 1023 | `p = place(parent, depth+1) + p` (1) | does not compile | Does not compile today; counted with its line, not applied. |
| 1023 | `p = place(parent, depth+1) + p` (3) | untested | Now killed by `TestAPlaceClimbsAtMostSixtyFourParents`. |
| 1023 | `p = place(parent, depth+1) + p` (1) | untested | Now killed by `TestAnActorsPlaceIsItsDefinitionNameAndKeyUnderItsParents`. |
| 1025 | `out[a.ID] = p` (1) | untested | Now killed by `TestAnActorsPlaceIsItsDefinitionNameAndKeyUnderItsParents`. |
| 1029 | (a line added: a `break` before `place(a, 0)`) (1) | untested | Now killed by `TestAnActorsPlaceIsItsDefinitionNameAndKeyUnderItsParents`. |
| 1029 | `place(a, 0)` (2) | untested | Now killed by `TestAPlaceClimbsAtMostSixtyFourParents`. |
| 1029 | `place(a, 0)` (1) | untested | Now killed by `TestAnActorsPlaceIsItsDefinitionNameAndKeyUnderItsParents`. |

## Counts per class

| File | Mutants | Missing assertion | Untested | Equivalent | Cosmetic | Already killed today | Does not compile | Possible defect |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| `domain/fork.go` | 163 | 86 | 31 | 28 | 0 | 9 | 9 | 0 |

The 9 that do not compile are not applied and are not counted among the untested. Of the 117 missing assertions and
untested, all 117 are killed by the new tests (seen: each applied, the new tests alone run, one fails). The 28
equivalent mutants survived the new tests too; the reason is in the table.

## Tests added

All are test files beside the code (`domain/`), in the style of the tests there (no clock, nothing sleeps, a
fixture with positions in tens so the fork's own cannot be mistaken for them). Mutants killed, as seen with the
new tests alone (the first to fail):

- `domain/fork_edges_test.go` (the helpers of a fork; 58 mutants): `TestARekeyReadsTheCharactersAnIDIsMadeOf`
  (12), `TestAPlaceClimbsAtMostSixtyFourParents` (9), `TestForkStepCountStopsAtTheForksOwnFirstStep` (8),
  `TestAnActorsPlaceIsItsDefinitionNameAndKeyUnderItsParents` (7), `TestAForkCommandNamesWhatItIsMissing` (6),
  `TestAForkPositionRefusalNamesOnlyTheSidesThatExist` (4), `TestWhichBindingsAForkCopies` (3), and
  `TestForkPointsAreReadAtTheirFullWidthAndAMalformedOneIsSkipped`,
  `TestOfTwoIDsWhereOneEndsAtATokenTheLongerWins`, `TestTheNearestWriteEndsOfAPositionThatIsOne` (2 each), and one
  each of `TestForkGrantsRekeyOnlyWhatHasAnAgentID`, `TestAForkCopiesTheChildrenSpawnedAtOrBeforeIt` and
  `TestComposedForkIDsOfAnOriginThatCopiedAndAForkThatCopiesNothing`. Also in the file, passing, and first to fail on no mutant: `TestASpawnedChildIsNamedOnlyByAWellFormedPayload`, `TestAForkBornClosedNeedsAnAgentAndEveryOneClosed`.
- `domain/fork_plan_test.go` (`PlanFork`; 59 mutants): `TestAForkAtTheEndOfTheLastTurnPositionsEveryRowAfterTheForkedEvent`
  (13), `TestAnAgentOfAForkIsTheOriginsAsOfTheForkPoint` (11), `TestARowOfAnActorThatIsNotCopiedIsNotCopied` (7),
  `TestAForkWithoutAnIDForWhatItCopiesIsRefusedByName` (7), `TestAClosedActorsDrainedInboxStaysDrained` (7),
  `TestWhatAForkDoesWithClosedAndClosingActors` (6), `TestBindingsAreCopiedWithTheirCursorsMappedToTheForksPositions`
  (2), `TestAForkOfNoActorsReadsNothingRekeyed` (2), and one each of
  `TestAReplayForkAndAForkOntoADefinitionAndWithCaps`, `TestAForkBeforeAChildWasSpawnedCopiesNothingOfIt`,
  `TestAForkIsRefusedWhereTheCommandIsInvalidOrNoWriteEnds` and
  `TestAForkInTheMiddleOfAConversationLeavesWhatWasStillToBeConsumed`. `TestAParkedActorIsParkedOnlyByAParkWithNoRetryWake`,
  `TestAForkOfAnOriginThatIsItselfAForkComposesTheRekeys` and
  `TestAForkWhoseActorsAreAllClosedIsBornClosedWithTheCopiedOutcome` pass and kill nothing of their own that the
  others do not (a mutant either kills is killed first by one above).

The numbers are by the first failing test; several tests fail on a mutant that several kill.

No existing test was changed, and no assertion was added to one. The contract suite is unchanged by this part
(the cases of the fix-up of part A, in `domain/coordtest/downstream.go`, are listed in that report).

## Findings

No mutant reads as a defect of the code (no possible defect), no new test is red on today's code, and no contract
case of this part was written, so none is red on a store. The one finding of this branch is in part A's report (a
step committed at epoch 0 on an actor no node has claimed is accepted by memory, SQLite and Postgres).

Notes that are not defects:

- `ForestPlaces` (line 1010): the place of an actor deeper than 64 parents depends on the order the agents are
  listed in. The climb is cut at 64, and the memo (`out`) keeps the cut place of an actor first reached deep in a
  chain, so a leaf-first list gives a cut ancestor the cut place and a root-first list the whole one. An origin
  and its fork list their agents in the same order, so this is unreachable below 64 levels and harmless above.
  The memo's `return p` (line 1019) is why its mutant survives.
- `PlanFork` copies an event row of an actor that is not copied, when its position is at or before the fork point
  (line 856 has no check of the agent, unlike the messages, steps, outbox rows and index rows). Such a row cannot
  exist (an actor has no row before its spawn event), and `TestARowOfAnActorThatIsNotCopiedIsNotCopied` pins what
  the code does, with the spawn event of the uncopied child past the fork point.
- `PlanFork` allocates a fork position for every row position it reads at or before the fork point (its slots),
  whether or not the row's actor is copied; the fork's numbering would have a gap for a row of an uncopied actor.
  The same unreachable case.

## What was left, and why

- Twenty-eight equivalent mutants, each with its reason in the table. The groups: a shortcut that copies the
  input unchanged (`RekeyIDs` 4, `forkCaps` 2), a comparison that never sees equal keys because positions,
  indexes, seqs or map keys are distinct, an `!=` guards it, or equal values cannot be told apart (11), a loop whose
  rest is past the cut because the rows are sorted (2), an assignment of equal values (2), the map size hint (1),
  an unmarshal that leaves the field empty (1), a meter that is zero for an uncopied actor (1), `ProcessedPos` at
  least 2 (1), a closed status that the close position already implies (1), an event with no agent id that reads
  nothing (1), and the memo of `ForestPlaces` (1, above). The invariants about distinct positions and a
  consumption after its message are pinned by a contract case this part adds:
  `Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`, green on memory, SQLite and Postgres.
- Nine mutants that do not compile today.
- Postgres's own implementation of the fork rule (`_fork_*`) is held by the contract fork cases of
  `domain/coordtest/fork.go`, and not by the 15 new unit tests of `PlanFork`: the details they pin (which message
  stays pending, a closed actor's drained inbox, a binding cursor, an event of an uncopied actor, the park or the
  unpark read by position) are the Go plan's. Porting the fixture of `fork_plan_test.go` to a contract case that
  builds the origin through the store (size M) would hold Postgres to them.
- Nothing was left for being a wall-clock bound.

## Checks

Run in the worktree on the branch `mutation-triage-b`: `go build ./...` (9.5 s), `go vet ./...` and
`go vet -tags integration ./domain/... ./store/...` clean; `go test -race ./domain/... ./store/memory/...
./store/sqlite/... ./runtime/...` green (`domain` 11.1 s, `domain/coordtest` 1.2 s, `domain/coordtest/stress`
27.1 s, `store/memory` 124.2 s, `store/sqlite` 228.4 s, `runtime` 6.5 s; before the change, at part A's tip,
`domain` 10.8 s and `runtime` 5.8 s); `go test -tags integration ./store/postgres/` green (204.0 s: it runs the
contract cases added by this branch, the fix-up of part A's among them); `internal/boundaries` under `-race`
green (58.9 s); `tests/shipped` green (4.3 s).
