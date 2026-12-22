# The memory store's surviving mutants, triaged: part C

**Report · stands · written by the owner with Claude sessions.**

This is the fourth and last triage of the 2026-11-13 mutation sweep (the first is
`2026-11-12-report-mutation-triage-runtime.md`, the second `2026-11-15-report-mutation-triage-kernel-a.md`, the
third `2026-11-15-report-mutation-triage-kernel-b.md`). Part C takes the in-memory implementation of the kernel's
store, `store/memory/coordination.go`. Test code and this document only: no product file changed.

The memory store is held by the contract suite, `domain/coordtest`, which holds SQLite and Postgres too. A mutant
of it that survives is therefore, most often, a rule of the abstraction that no contract case asserts, and the
SQL stores are not held to it either; so the cure written here is a contract case first (run on memory, SQLite
and Postgres), a unit test beside the store only for what is the memory store's own (its fault injectors and its
watches). A case that was red on a store is a finding, kept below with the store, what was expected and what was
seen, and its size: it is not committed.

## The sweep

It ran on 2026-11-13. The file's figures, as the sweep's report counts them (the file's mutants are 1,736 in all;
373 of them did not build):

| File | Killed | Timed out | Out of memory | Survived | Not covered | Did not build | Score |
|---|---:|---:|---:|---:|---:|---:|---:|
| `store/memory/coordination.go` | 1021 | 46 | 3 | 251 | 42 | 373 | 81% |

The 293 mutants of the survived and not-covered columns (251 and 42) are what is sorted below; the 46 that timed
out and the 3 that ran out of memory count as caught and are not this report's. The judging command is
`go test -failfast -count=1 ./store/memory/ ./runtime/` (`mutation/targets.tsv`).

## How this was done

The file has changed since 13 November (`store/memory/coordination.go` is 3,302 lines now), so each mutant was
placed by the text of the line it changed, choosing among equal lines the one that keeps the order of the file
(the shift from the sweep's line to today's grows from 0 to 30 down the file). Ten of the mutants only add a
`break` at the head of a loop body (the sweep records them with no removed line); they were placed by the shift of
the next mutant that has a text. Four mutants have no line to be placed on (the line is gone; they are in the
table, with what replaced it). The other 289 were applied, by a script that
replays the sweep's diff at the placed line, to a clean copy of the tree and judged by the file's command with
`-timeout 10m`, one test process at a time (six of them do not compile today: they stop at the build, in 0.3 s at most): 293 mutants in 2,746 s (45 min 46 s; 6.4 to 16.1 s for one that
builds and passes, 9.5 s the median, up to 82.6 s for one that loops). Twelve were killed by a test written since
the sweep (the table names it); 271 survived whole.

The new tests were then shown to kill their mutants: each survivor was applied in the clean copy and the new tests
alone were run (the first to fail is the one named), and at the end the whole replay was run again, with the
judging command and every new test in the tree: 293 mutants in 1,825 s (30 min 25 s; the machine was less
loaded), the same numbers below. Nothing was applied in the worktree (`git status` shows only the new test files
and the documents).

The rule for "equivalent" is the coordinator's: a mutant is equivalent only where the code itself makes the outcome
the same. Where the reason is that something else refuses it or catches it, the row names the test that pins that.
"No caller passes this" is not an argument here: the contract is what any caller may ask. A mutant killed by a
new test is a missing assertion when the sweep called it a survivor and untested when it called it not covered. A
`break` that a mutant puts where Go leaves the `switch` and not the loop is read as what it does.

The classes are those of the first report: equivalent, cosmetic, missing assertion, untested, possible defect.
Where a line has two kinds of outcome it has two rows. The `Line` column is today's line.

## store/memory/coordination.go

### `NewCoordinationStore`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 258 | `const watchBuffer = 256`: `256` → `255`; `256` → `257` (2) | missing assertion | Now killed by `TestAWatchBuffers256NoticesAndNoMore`. |

### `CreateSession`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 282 | `return domain.New(domain.CodeDuplicate, fmt.Sprintf("sessio…`: (the return dropped, execution goes on) (1) | missing assertion | Now killed by `Sessions/CreateRefusesATakenSessionOrActorID`. |
| 293 | `if _, ok := s.agents[a.ID]; ok {`: (a `break` added at the head of the loop) (1) | missing assertion | Now killed by `Sessions/CreateRefusesATakenSessionOrActorID`. |
| 294 | `return domain.New(domain.CodeDuplicate, fmt.Sprintf("agent …`: (the return dropped, execution goes on) (1, not covered) | untested | Now killed by `Sessions/CreateRefusesATakenSessionOrActorID`. |
| 311 | `if other.App == ses.App && other.Partition == ses.Partition…`: `other.App == ses.App` → `true`; `other.Partition == ses.Partition` → `true` (2) | equivalent | `domain.PartitionRefusal` (partition.go:317) drops every session of another app or partition itself, so the store's filter (and the owed row's own app and partition) only narrows what it already skips; `Sessions/PartitionModeOne` pins it (another app, another partition, not refused). |
| 328 | `c.Successor = ""`: (statement dropped) (1) | missing assertion | Now killed by `Sessions/CreateWritesNoSuccessorLink`. |

### `checkBindings`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 376 | `if b.Source.Kind == domain.BindActor \|\| b.Source.Kind == …`: `b.Source.Kind == domain.BindForest` → `false` (1) | missing assertion | Now killed by `Sessions/CreateRefusesAForestSourceNoActorHolds`. |

### `liveRoot`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 397 | `if a.SessionID == sessionID && a.ParentID == "" {`: `a.SessionID == sessionID` → `true`; `a.ParentID == ""` → `true` (2) | missing assertion | Now killed by `Actors/InstancesRefusedUntilARootOfTheSessionLives`. |
| 399 | `if a.Status != domain.AgentClosing && a.Status != domain.Ag…`: `a.Status != domain.AgentClosed` → `true` (1) | missing assertion | Now killed by `Actors/InstancesRefusedUntilARootOfTheSessionLives`. |

### `EnsureRootInstance`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 420 | `return domain.Agent{}, false, err`: (the return dropped, execution goes on) (1, not covered) | untested | Now killed by `TestFailNextRefusesEnsureRootInstanceAndTheNextCallWorks`. |
| 431 | `return domain.Agent{}, false, domain.Conflict(domain.CodeSe…`: (the return dropped, execution goes on) (1) | missing assertion | Now killed by `Sessions/SessionsWithoutRootsCloseAtOnce`. |
| 435 | `if cur.SessionID != a.SessionID \|\| cur.ParentID != "" \|\…`: `cur.SessionID != a.SessionID \|\| cur.P…` → `false`; `cur.SessionID != a.SessionID` → `false` (2) | missing assertion | Now killed by `Actors/InstancesRefusedUntilARootOfTheSessionLives`. |
| 435 | `if cur.SessionID != a.SessionID \|\| cur.ParentID != "" \|\…`: `cur.ParentID != ""` → `false` (1) | missing assertion | Now killed by `Actors/InstancesAreFoundInTheirOwnSessionAmongRoots`. |
| 438 | `if cur.Status != domain.AgentClosed && cur.Status != domain…`: `cur.Status != domain.AgentClosed` → `true` (1) | missing assertion | Now killed by `Actors/InstanceFollowsTheNewestClosedRowOfItsKey`. |
| 441 | `if previous == nil \|\| cur.CreatedAt.After(previous.Create…`: `>` → `>=` (1) | equivalent | `cur` is each row once and ids are unique, so `>=` and `>` of two different ids agree. |
| 441 | `if previous == nil \|\| cur.CreatedAt.After(previous.Create…`: `cur.CreatedAt.After(previous.CreatedAt)` → `false`; `cur.CreatedAt.Equal(previous.CreatedAt)` → `true`; `(cur.CreatedAt.Equal(previous.CreatedAt…` → `false` … (4) | missing assertion | Now killed by `Actors/InstanceFollowsTheNewestClosedRowOfItsKey`. |
| 449 | `return domain.Agent{}, false, domain.New(domain.CodeDuplica…`: (the return dropped, execution goes on) (1, not covered) | untested | Now killed by `Actors/InstanceRefusesATakenActorIDAndAnUnknownBinding`. |
| 453 | `return true`: (the line removed) (1, not covered) | already killed today | Killed today by `Bindings/StreamPrevOfABackloggedRowNamesTheDeliveredRowBeforeIt`, written since the sweep. |
| 456 | `return ok && other.SessionID == a.SessionID`: `ok` → `true`; `other.SessionID == a.SessionID` → `true` (2, not covered) | does not build | The sweep's mutation does not compile today (an assignment that leaves a name unused or a typed zero used as a value). |
| 459 | `return domain.Agent{}, false, err`: (the return dropped, execution goes on) (1, not covered) | untested | Now killed by `Actors/InstanceRefusesATakenActorIDAndAnUnknownBinding`. |
| 463 | `ac.ParentID = ""`: (statement dropped) (1) | missing assertion | Left, a finding (F1): Postgres keeps a parent id the caller passes to `EnsureRootInstance`; memory and SQLite store a root. The contract case that kills it is red on Postgres and is not committed (see Findings). |
| 466 | `ac.CreatedAt = now`: (statement dropped) (1, not covered) | does not build | The sweep's mutation does not compile today (an assignment that leaves a name unused or a typed zero used as a value). |
| 475 | `b.Session = ac.SessionID`: (a `break` added at the head of the loop) (1, not covered) | already killed today | Killed today by `Bindings/StreamPrevOfABackloggedRowNamesTheDeliveredRowBeforeIt`, written since the sweep. |
| 475 | `b.Session = ac.SessionID`: (statement dropped) (1, not covered) | untested | Now killed by `Actors/InstanceIsARootWithItsBindingsInItsSession`. |
| 476 | `s.addBinding(b, "")`: (statement dropped) (1, not covered) | already killed today | Killed today by `Bindings/StreamPrevOfABackloggedRowNamesTheDeliveredRowBeforeIt`, written since the sweep. |
| 484 | `s.deliver(start, "")`: (statement dropped) (1) | missing assertion | Now killed by `Actors/InstanceOpenedIsMatchedByTheSessionsBindings`. |

### `LeaveParticipant`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 534 | `return domain.Participant{}, domain.NotFound("session", ses…`: (the return dropped, execution goes on) (1, not covered) | untested | Now killed by `Sessions/ParticipantsOfNoSessionAreRefused`. |

### `IdentifyParticipant`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 561 | `return domain.Participant{}, domain.NotFound("session", ses…`: (the return dropped, execution goes on) (1, not covered) | untested | Now killed by `Sessions/ParticipantsOfNoSessionAreRefused`. |

### `addBinding`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 593 | `if c.Position == 0 && !c.IsStream() {`: `!c.IsStream()` → `true` (1) | equivalent | `Binding.Validate` (binding.go: "a target is one actor or one stream", pinned by `TestABindingsShapeIsRefusedWhereItIsWrong`) gives a stream binding no target actor, and no actor has an empty id (`Claims/AClaimOfAnEmptyActorIDIsRefusedAsUnknown`), so delivering its history finds no target. |
| 593 | `if c.Position == 0 && !c.IsStream() {`: `c.Position == 0` → `true` (1) | missing assertion | Now killed by `Bindings/ABindingMadeAtAPositionDeliversOnlyWhatFollowsIt`. |
| 594 | `s.deliverTo(0, node, &c)`: `0` → `-1` (1) | equivalent | A position is positive (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so entries after -1 are entries after 0. |
| 594 | `s.deliverTo(0, node, &c)`: `0` → `1` (1) | missing assertion | Now killed by `Bindings/TheFirstRowOfALedgerIsDeliveredAndRead`. |

### `listBindings`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 622 | `sort.Slice(out, func(i, j int) bool { return out[i].ID < ou…`: `<` → `<=` (1) | equivalent | A sort whose less is `<=`: its keys (ids, partitions, positions) are unique map keys or unique ledger positions (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so no two elements compare equal and `<` and `<=` order alike. |

### `entriesAfter`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 632 | `if e.Pos > after {`: `>` → `>=` (1) | missing assertion | Left: an entry at the last position of the previous write is offered again only to a binding whose position lags it (an explicit position behind an entry no write has offered it since, which only an import's archive can make: a commit's own rows precede the binding it adds). Needs an archive whose binding lags its entries. |
| 637 | `if ev.Pos > after {`: `>` → `>=` (1) | missing assertion | Left: an entry at the last position of the previous write is offered again only to a binding whose position lags it (an explicit position behind an entry no write has offered it since, which only an import's archive can make: a commit's own rows precede the binding it adds). Needs an archive whose binding lags its entries. |
| 641 | `sort.Slice(out, func(i, j int) bool { return out[i].Pos < o…`: `<` → `<=` (1) | equivalent | Positions of the outbox rows and events are unique (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so a sort of them by `<=` is the sort by `<`. |

### `rootOf`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 665 | `return r`: (the return dropped, execution goes on) (1) | missing assertion | Now killed by `Bindings/BindingDefinitionWithDescendantsHearsAChild`. |

### `deliverTo`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 678 | `if len(entries) == 0 {`: `0` → `-1` (1) | equivalent | With no entries the loops below run no iteration and wake no one: the early return and a length that is never -1 change nothing. |
| 679 | `return`: (the line removed) (1) | equivalent | With no entries the loops below run no iteration and wake no one: the early return and a length that is never -1 change nothing. |
| 690 | `sort.Slice(binds, func(i, j int) bool { return binds[i].ID …`: `<` → `<=` (1) | equivalent | A sort whose less is `<=`: its keys (ids, partitions, positions) are unique map keys or unique ledger positions (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so no two elements compare equal and `<` and `<=` order alike. |
| 698 | `if b.Session != session \|\| e.Pos <= b.Position {`: `e.Pos <= b.Position` → `false` (1) | missing assertion | Now killed by `Bindings/ABindingMadeAtAPositionDeliversOnlyWhatFollowsIt`. |
| 698 | `if b.Session != session \|\| e.Pos <= b.Position {`: `<=` → `<` (1) | missing assertion | Left: an entry at a binding's own position is offered again only when a binding is made with the position of an entry no write has yet written; positions are the store's to assign, so a case would have to predict a position by the layout of an earlier commit. |
| 702 | `if !ok \|\| target.Status == domain.AgentClosed {`: `!ok` → `false` (1) | equivalent | No binding names an actor the store does not hold (`Bindings/BindingRefusals`, `Actors/InstanceRefusesATakenActorIDAndAnUnknownBinding`: `checkBindings` refuses it), and no outbox row outlives its actor (`removeRows` takes both): the guard and the early return are never taken. |

### `sortedIDs`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 729 | `sort.Strings(out)`: (statement dropped) (1) | cosmetic | The order of the work notices one write raises for several actors it woke; no store promises it (Postgres's NOTIFY is in the procedure's order, `awaitWork` takes any). |

### `streamBindingOf`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 738 | `return nil`: (the line removed) (1, not covered) | equivalent | No binding names an actor the store does not hold (`Bindings/BindingRefusals`, `Actors/InstanceRefusesATakenActorIDAndAnUnknownBinding`: `checkBindings` refuses it), and no outbox row outlives its actor (`removeRows` takes both): the guard and the early return are never taken. |
| 743 | `if !b.IsStream() \|\| b.Session != src.SessionID {`: `b.Session != src.SessionID` → `false` (1) | equivalent | `domain.MatchBinding` (binding.go:253) refuses an entry whose source is of another session than the binding's. |
| 746 | `if _, ok := domain.MatchBinding(*b, entry, src, s.rootOf(sr…`: `b.ID < found.ID` → `false` (1) | already killed today | Killed today by `Bindings/StreamPrevWhereTwoBindingsShareAnActor`, written since the sweep. |
| 746 | `if _, ok := domain.MatchBinding(*b, entry, src, s.rootOf(sr…`: `(found == nil \|\| b.ID < found.ID)` → `true` (1) | already killed today | Killed today by `Bindings/StreamPrevIsTheDefinitionsOnGeneratedSessions`, written since the sweep. |
| 746 | `if _, ok := domain.MatchBinding(*b, entry, src, s.rootOf(sr…`: `<` → `<=` (1) | equivalent | A binding is compared with the best so far, never with itself, and ids are unique, so `<=` and `<` agree. |

### `StreamBacklog`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 789 | `if q.Limit > 0 && len(out) > q.Limit {`: `>` → `>=` (1) | line gone | the check after the loop (`len(out) > q.Limit`) is now a `break` at `len(out) == q.Limit` inside it (line 789) |

### `MarkDelivered`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 811 | `if e.Pos == pos && e.PumpedAt == nil {`: `e.PumpedAt == nil` → `true` (1) | equivalent | `PumpedAt` is read only as set or not (`StreamBacklog`'s delivered filter); a second mark moves its time, which nothing reads. |
| 816 | `if pos > b.Position {`: `>` → `>=` (1) | equivalent | `pos >= b.Position` assigns the same value when equal. |

### `outsideSince`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 853 | `if m.SessionID != sessionID \|\| m.Seq <= afterPos \|\| m.F…`: `m.Via != nil` → `false`; `m.FromAgent != ""` → `false` (2) | missing assertion | Now killed by `Bindings/OutsideReadsKeepTheirBoundaries`. |
| 860 | `if ev.SessionID != sessionID \|\| ev.Pos <= afterPos \|\| e…`: `ev.AgentID != ""` → `false`; `<=` → `<` (2) | missing assertion | Now killed by `Bindings/OutsideReadsKeepTheirBoundaries`. |
| 866 | `sort.Slice(out, func(i, j int) bool { return out[i].Pos < o…`: `<` → `<=` (2) | equivalent | A sort whose less is `<=`: its keys (ids, partitions, positions) are unique map keys or unique ledger positions (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so no two elements compare equal and `<` and `<=` order alike. |
| 867 | `if limit > 0 && len(out) > limit {`: `>` → `>=` (1) | equivalent | `len(out) >= limit` cuts `out[:limit]`, which is `out` when the lengths are equal. |
| 867 | `if limit > 0 && len(out) > limit {`: `0` → `1`; `len(out) > limit` → `true` (2) | missing assertion | Now killed by `Bindings/OutsideReadsKeepTheirBoundaries`. |

### `contains`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 875 | `if x == k {`: (a `break` added at the head of the loop) (1, not covered) | equivalent | `contains` and `containsStr` have no caller (dead code: not covered by any test, and nothing to cover); to be removed in a product change. |
| 876 | `return true`: (the line removed) (1, not covered) | equivalent | `contains` and `containsStr` have no caller (dead code: not covered by any test, and nothing to cover); to be removed in a product change. |

### `containsStr`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 884 | `if x == k {`: (a `break` added at the head of the loop) (1, not covered) | equivalent | `contains` and `containsStr` have no caller (dead code: not covered by any test, and nothing to cover); to be removed in a product change. |
| 885 | `return true`: (the line removed) (1, not covered) | equivalent | `contains` and `containsStr` have no caller (dead code: not covered by any test, and nothing to cover); to be removed in a product change. |

### `FindSessions`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 912 | `if f.App != "" && ses.App != f.App \|\| f.ExternalID != "" …`: `f.ExternalID != ""` → `true` (1) | missing assertion | Now killed by `Sessions/FindSessionsKeepsWhatItIsNotAskedToFilter`. |
| 926 | `break`: `break` → `continue` (1) | equivalent | After a label differs, `match` is false either way; `break` and `continue` leave it so, and the rest of the labels are not read for anything. |
| 937 | `return out[i].ID > out[j].ID`: `>` → `>=` (1) | equivalent | A sort whose less is `<=`: its keys (ids, partitions, positions) are unique map keys or unique ledger positions (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so no two elements compare equal and `<` and `<=` order alike. |
| 943 | `if len(out) > limit {`: `>` → `>=` (1) | equivalent | `len(out) >= limit` cuts `out[:limit]`, which is `out` when the lengths are equal. |

### `ListPartitions`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 971 | `if n := newest[ses.Partition]; ses.ForkedFrom == nil && ses…`: `>` → `>=` (1) | equivalent | `n` is another session than `ses` (a map visited once each), so their ids differ and `>=` is `>`. |
| 971 | `if n := newest[ses.Partition]; ses.ForkedFrom == nil && ses…`: `ses.CreatedAt.Equal(n.CreatedAt) && ses…` → `false`; `ses.ID > n.ID` → `true` (2) | missing assertion | Now killed by `Sessions/ListPartitionsNamesTheNewestRunningSession`. |
| 996 | `sort.Slice(out, func(i, j int) bool { return out[i].Partiti…`: `<` → `<=` (1) | equivalent | A sort whose less is `<=`: its keys (ids, partitions, positions) are unique map keys or unique ledger positions (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so no two elements compare equal and `<` and `<=` order alike. |

### `ForkSession`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1012 | `return domain.Session{}, err`: (the return dropped, execution goes on) (1) | missing assertion | Now killed by `Sessions/ForkAndImportRefuseWhatIsInvalidBeforeLookup`. |
| 1015 | `return domain.Session{}, err`: (the return dropped, execution goes on) (1, not covered) | untested | Now killed by `Sessions/ForkRefusesAnIDPlacedApartFromItsOrigin`. |
| 1038 | `mc.Via = domain.CloneDelivery(m.Via)`: (statement dropped) (1) | equivalent | Two clones stand in series on the way into the store (the gather of the origin's rows or the plan's own copy, then the write), and each mutant removes one: the other still stands. No code writes a stored message's `Via` or `Speaker` in place, so the sharing could not be seen if both went, either. |
| 1039 | `mc.Speaker = domain.CloneSpeaker(m.Speaker)`: (statement dropped) (1) | equivalent | Two clones stand in series on the way into the store (the gather of the origin's rows or the plan's own copy, then the write), and each mutant removes one: the other still stands. No code writes a stored message's `Via` or `Speaker` in place, so the sharing could not be seen if both went, either. |
| 1092 | `if _, ok := s.bindings[b.ID]; ok {`: (a `break` added at the head of the loop) (1) | missing assertion | Now killed by `Sessions/ForkAndImportRefuseATakenBindingID`. |
| 1093 | `return domain.Session{}, domain.New(domain.CodeDuplicate, f…`: (the return dropped, execution goes on) (1, not covered) | untested | Now killed by `Sessions/ForkAndImportRefuseATakenBindingID`. |
| 1107 | `mc.Via = domain.CloneDelivery(m.Via)`: (statement dropped) (1) | equivalent | Two clones stand in series on the way into the store (the gather of the origin's rows or the plan's own copy, then the write), and each mutant removes one: the other still stands. No code writes a stored message's `Via` or `Speaker` in place, so the sharing could not be seen if both went, either. |
| 1108 | `mc.Speaker = domain.CloneSpeaker(m.Speaker)`: (statement dropped) (1) | equivalent | Two clones stand in series on the way into the store (the gather of the origin's rows or the plan's own copy, then the write), and each mutant removes one: the other still stands. No code writes a stored message's `Via` or `Speaker` in place, so the sharing could not be seen if both went, either. |
| 1153 | `if a.Status != domain.AgentClosed {`: (a `break` added at the head of the loop) (1) | missing assertion | Now killed by `Sessions/ForkAndImportWakeTheirOpenActors`. |

### `ImportSession`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1173 | `return domain.Session{}, err`: (the return dropped, execution goes on) (1) | missing assertion | Now killed by `Sessions/ForkAndImportRefuseWhatIsInvalidBeforeLookup`. |
| 1190 | `if _, ok := s.bindings[b.ID]; ok {`: (a `break` added at the head of the loop) (1) | missing assertion | Now killed by `Sessions/ForkAndImportRefuseATakenBindingID`. |
| 1191 | `return domain.Session{}, domain.New(domain.CodeDuplicate, f…`: (the return dropped, execution goes on) (1, not covered) | untested | Now killed by `Sessions/ForkAndImportRefuseATakenBindingID`. |
| 1194 | (statement dropped) (1) | already killed today | Killed today by `TestStressSequential`, written since the sweep. |
| 1205 | `mc.Via = domain.CloneDelivery(m.Via)`: (statement dropped) (1) | equivalent | Two clones stand in series on the way into the store (the gather of the origin's rows or the plan's own copy, then the write), and each mutant removes one: the other still stands. No code writes a stored message's `Via` or `Speaker` in place, so the sharing could not be seen if both went, either. |
| 1206 | `mc.Speaker = domain.CloneSpeaker(m.Speaker)`: (statement dropped) (1) | equivalent | Two clones stand in series on the way into the store (the gather of the origin's rows or the plan's own copy, then the write), and each mutant removes one: the other still stands. No code writes a stored message's `Via` or `Speaker` in place, so the sharing could not be seen if both went, either. |
| 1208 | `s.deliveries[mc.ID] = true`: (statement dropped) (1, not covered) | does not build | The sweep's mutation does not compile today (an assignment that leaves a name unused or a typed zero used as a value). |
| 1240 | `if a.Status != domain.AgentClosed {`: (a `break` added at the head of the loop) (1) | missing assertion | Now killed by `Sessions/ForkAndImportWakeTheirOpenActors`. |

### `AdvanceClock`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1272 | `if m.SessionID != sessionID \|\| m.ProcessedAt != nil \|\| …`: `m.ProcessedAt != nil` → `false` (1) | already killed today | Killed today by `TestStressSequential`, written since the sweep. |
| 1284 | `s.deliver(start, "")`: (statement dropped) (1) | missing assertion | Now killed by `Bindings/AnAdvancedClocksFactReachesTheSessionsBindings`. |

### `listAgents`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1342 | `return out[i].ID < out[j].ID`: `<` → `<=` (1) | equivalent | A sort whose less is `<=`: its keys (ids, partitions, positions) are unique map keys or unique ledger positions (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so no two elements compare equal and `<` and `<=` order alike. |

### `InsertMessage`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1364 | `return 0, err`: `0` → `-1`; `0` → `1` (2) | missing assertion | Now killed by `Actors/RefusedCallsAnswerNothing`. |
| 1373 | `return 0, domain.NotFound("agent", m.ToAgent)`: `0` → `1`; `0` → `-1` (2) | missing assertion | Now killed by `Actors/RefusedCallsAnswerNothing`. |
| 1377 | `for i := len(s.messages) - 1; i >= 0; i-- {`: `>=` → `>`; `0` → `1` (2) | missing assertion | Now killed by `Inbox/InsertIsIdempotentOnTheFirstMessage`. |
| 1378 | `if cur := s.messages[i]; cur.ID == m.ID && cur.SessionID ==…`: `m.ID != ""` → `true` (1) | missing assertion | Left, a finding (F3): two messages with an empty id are two rows on memory (this guard) and one on SQLite and Postgres (idempotent on ""). The contract case that kills it is red on both SQL stores and is not committed (see Findings). |
| 1393 | `if cur.ToAgent == to.ID && cur.ProcessedAt == nil {`: `cur.ToAgent == to.ID` → `true` (1) | missing assertion | Now killed by `Inbox/InboxCapByPath`. |
| 1398 | `return 0, domain.ErrInboxFull(to.ID)`: `0` → `-1`; `0` → `1` (2) | missing assertion | Now killed by `Inbox/InboxCapByPath`. |

### `ClaimAgent`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1428 | `return domain.Claim{}, false, err`: (the return dropped, execution goes on) (1) | missing assertion | Now killed by `TestClaimsHonourFailNextAndFailNextAfterApply`. |
| 1433 | `c, ok = domain.Claim{}, false`: (statement dropped) (1) | missing assertion | Now killed by `TestClaimsHonourFailNextAndFailNextAfterApply`. |

### `ClaimDue`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1455 | `return nil, err`: (the return dropped, execution goes on) (1) | missing assertion | Now killed by `TestClaimsHonourFailNextAndFailNextAfterApply`. |
| 1459 | `if err = s.afterFault("ClaimDue"); err != nil {`: (statement dropped) (1) | missing assertion | Now killed by `TestClaimsHonourFailNextAndFailNextAfterApply`. |
| 1460 | `out = nil`: (statement dropped) (1, not covered) | untested | Now killed by `TestClaimsHonourFailNextAndFailNextAfterApply`. |
| 1473 | `if !a.Claimable() \|\| a.LeaseLive(now) {`: `!a.Claimable()` → `false` (1) | equivalent | `claim` repeats `!a.Claimable()` and answers no claim, which the loop skips and does not count against the limit. |
| 1492 | `break`: `break` → `continue` (1) | equivalent | After the limit is reached `len(out)` does not change, so `continue` meets the same test on every row left. |

### `claim`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1510 | `if a.LeaseHolder != "" && a.LeaseHolder != node {`: `a.LeaseHolder != ""` → `true` (1) | equivalent | With no lease holder `stolenFrom` is that empty holder either way, and the notice is sent only for a non-empty one. |

### `openTurn`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1535 | `for e := a.Epoch; e >= 1; e-- {`: `1` → `0` (1) | missing assertion | Left, and reachable only through the known finding (tasks.md, a step committed at epoch 0 on an actor no node has claimed, accepted by every store): steps of epoch 0 are read only if one was committed, which no claim does. |

### `reversed`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1549 | `if len(st) == 0 {`: `0` → `-1` (1) | equivalent | `reversed`'s result goes through `readSteps`, whose clone (`cloneSteps`) of an empty list is an empty list (not nil) on both paths. |
| 1550 | `return nil`: (the line removed) (1) | equivalent | `reversed`'s result goes through `readSteps`, whose clone (`cloneSteps`) of an empty list is an empty list (not nil) on both paths. |
| 1553 | `for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {`: `<` → `<=` (1) | equivalent | At `i == j` the swap is a row with itself. |

### `RenewLeases`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1572 | `kept = nil`: (statement dropped) (1) | missing assertion | Now killed by `TestRenewLeasesAfterApplyKeepsNothingToTellButRenews`. |
| 1579 | `if !ok \|\| a.LeaseHolder != node \|\| !a.Claimable() {`: `!a.Claimable()` → `false` (1) | missing assertion | Now killed by `Actors/ARenewalOfAClosedActorKeepsNothing`. |

### `ReleaseLease`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1596 | `return err`: (the return dropped, execution goes on) (1) | missing assertion | Now killed by `TestReleaseLeaseHonoursFailNextAndFailNextAfterApply`. |
| 1600 | `err = s.afterFault("ReleaseLease")`: (statement dropped) (1) | missing assertion | Now killed by `TestReleaseLeaseHonoursFailNextAndFailNextAfterApply`. |
| 1605 | `return domain.NotFound("agent", agentID)`: (the return dropped, execution goes on) (1, not covered) | already killed today | Killed today: the stress test's worker panics (`stress.(*world).work`), written since the sweep. |

### `SetCaps`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1642 | `if !ok \|\| a.SessionID != sessionID {`: `!ok` → `false` (1) | missing assertion | Now killed by `Sessions/SetCapsRefusesAnActorOfAnotherSession`. |

### `CommitStep`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1735 | `return err`: (the return dropped, execution goes on) (1, not covered) | equivalent | The second `checkBindings` (line 1749) checks the same spawn bindings again with the subscriptions; the two differ only in which of two simultaneous refusals is named. |
| 1738 | `b.Session = a.SessionID`: (statement dropped) (1) | equivalent | `CheckSubscribe` and `checkBindings` do not read `b.Session`, and `addBinding`'s caller sets it again before the row is stored (line 1984). |
| 1740 | `if x, ok := s.agents[id]; ok && x.SessionID == a.SessionID {`: `x.SessionID == a.SessionID` → `true` (1) | missing assertion | Left: a source of another session reaches the second `checkBindings`, which refuses it as unknown, instead of `CheckSubscribe`, which refuses it as not addressable; the outcome is a refusal either way and only the code differs, and only for a root created holding a foreign address. |
| 1750 | `return err`: (the return dropped, execution goes on) (1, not covered) | untested | Now killed by `Steps/ASubscriptionWhoseIDIsTakenIsRefused`. |
| 1787 | `if ok && !slices.Contains(withdraw, m) {`: `!slices.Contains(withdraw, m)` → `true` (1) | equivalent | A message named twice by the withdraw list is added once or twice; the apply loop skips one already processed (line 1816), so the second is no row. |
| 1805 | `if m := s.messageBySeq(seq); m != nil && m.ToAgent == a.ID …`: `m != nil && m.ToAgent == a.ID` → `true`; `m != nil` → `true`; `m.ToAgent == a.ID` → `true` (3) | equivalent | The check loop above (lines 1764 to 1772) refuses a message that is none, another actor's, consumed or not yet due before any row is written (`Steps/StepConsumesOnlyWhatIsDue`). |
| 1805 | `if m := s.messageBySeq(seq); m != nil && m.ToAgent == a.ID …`: `m.ProcessedAt == nil` → `true` (1) | missing assertion | Now killed by `Steps/ASeqNamedTwiceIsConsumedOnce`. |
| 1817 | `continue // consumed by this same step`: `continue` → `(nothing)`; `continue` → `break` (2, not covered) | untested | Now killed by `Steps/AStepThatConsumesAndWithdrawsOneMessage`. |
| 1824 | `if len(c.Out.State) > 0 {`: `0` → `1` (1) | missing assertion | Now killed by `Steps/AStateOfOneByteAndNoNotes`. |
| 1885 | `if to := s.agents[m.ToAgent]; to != nil && (to.Status == do…`: `to != nil` → `true` (1) | equivalent | `CheckSends` refuses a send to an actor nobody holds before any row is written (`Steps/ASendToNoActorIsRefusedAndTheCommitWithIt`), so `to` is never nil here. |
| 1893 | `continue`: `continue` → `break` (1) | equivalent | The `break` leaves the `switch`, not the loop (Go), and nothing follows the `switch` in the loop body: it is the `continue`. |
| 1903 | `ec.Epoch = s.agents[ec.AgentID].Epoch // a root's stream, a…`: (statement dropped) (1) | missing assertion | Now killed by `Steps/ARangersReplyIsAtTheRootsEpoch`. |
| 1918 | `if x.Spawn != nil \|\| !x.To.IsActor() {`: `x.Spawn != nil` → `false`; `!x.To.IsActor()` → `false` (2) | equivalent | A spawn's grants are on the child already (`child.Granted`), and `Contains` adds none twice; a send to the outside or to no one carries no grant (`CheckSendShape`, `TestARefusedSendSaysWhatIsWrongWithIt`). |
| 1919 | `continue`: (the line removed) (1) | equivalent | A spawn's grants are on the child already (`child.Granted`), and `Contains` adds none twice; a send to the outside or to no one carries no grant (`CheckSendShape`, `TestARefusedSendSaysWhatIsWrongWithIt`). |
| 1922 | `if to != nil && (to.Status == domain.AgentClosed \|\| to.St…`: `to != nil` → `true` (1) | equivalent | `CheckSends` refuses a send to an actor nobody holds before any row is written (`Steps/ASendToNoActorIsRefusedAndTheCommitWithIt`), so `to` is never nil here. |
| 1923 | `continue // not delivered: its grants with it`: `continue` → `break` (1) | missing assertion | Now killed by `Steps/ABouncedSendDoesNotStopTheSendsAfterIt`. |
| 1926 | `if to != nil && !slices.Contains(to.Granted, g) {`: `to != nil` → `true` (1) | equivalent | `CheckSends` refuses a send to an actor nobody holds before any row is written (`Steps/ASendToNoActorIsRefusedAndTheCommitWithIt`), so `to` is never nil here. |
| 1932 | `if to := s.agents[string(x.To)]; x.Spawn == nil && x.To.IsA…`: `to != nil` → `true`; `x.Spawn == nil` → `true`; `x.Spawn == nil && x.To.IsActor()` → `true` … (4) | equivalent | `Terminates` and `IsTerminate` test for a spawn and for an actor address themselves, and `to` is never nil (`Steps/ASendToNoActorIsRefusedAndTheCommitWithIt`). |
| 1934 | `} else if x.IsTerminate(a.ID) && to != nil && to.Status != …`: `to.Status != domain.AgentClosed` → `true` (1) | cosmetic | A work notice for a closed actor that was sent a terminate it may not give; the closed actor is never claimed, so the notice wakes nothing. |
| 1934 | `} else if x.IsTerminate(a.ID) && to != nil && to.Status != …`: `to != nil` → `true` (1) | equivalent | `Terminates` and `IsTerminate` test for a spawn and for an actor address themselves, and `to` is never nil (`Steps/ASendToNoActorIsRefusedAndTheCommitWithIt`). |
| 1942 | `if child := s.agents[string(x.To)]; child != nil && child.S…`: `child.Status == domain.AgentInitializing` → `true` (1) | already killed today | Killed today by `TestStressFixed/seed-2076800113`, written since the sweep. |
| 1942 | `if child := s.agents[string(x.To)]; child != nil && child.S…`: `child != nil` → `true` (1) | equivalent | A child the commit spawned exists (its row is written in the same loop above). |
| 1947 | `if len(c.Out.Labels) > 0 {`: `>` → `>=`; `0` → `-1` (2) | missing assertion | Now killed by `Steps/ACommitWithNoLabelsLeavesTheSessionsLabelsAsTheyAre`. |
| 1966 | `if c.Out.Status != "" && c.Out.Status != a.Status {`: `c.Out.Status != a.Status` → `true` (1) | missing assertion | Now killed by `Steps/AStatusTheActorHasWritesNoTerminate`. |
| 1967 | `if c.Out.Status == domain.AgentClosing && domain.Terminates…`: `c.Out.Status == domain.AgentClosing` → `true` (1) | missing assertion | Now killed by `Steps/ASelfTerminateWithAnotherStatusIsAnOrdinaryMessage`. |

### `addressable`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 1997 | `return nil`: (the line removed) (1) | equivalent | `s.agents[""]` is no actor (`Claims/AClaimOfAnEmptyActorIDIsRefusedAsUnknown`), so the lookup after the removed early return finds no sender and returns nil as well. |

### `transition`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2018 | `s.transitionAt(a, to, now, domain.EndReasonTerminated, 0)`: `0` → `-1` (1) | equivalent | `at` is read only for a root that closes; a negative one and 0 take the same branch. |

### `transitionWithReason`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2022 | `s.transitionAt(a, to, now, reason, 0)`: `0` → `1`; `0` → `-1` (2) | equivalent | `transitionWithReason` is called only to close (`closing`), and `at` is read only when an agent is `closed`. |

### `transitionAt`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2061 | `case at > 0:`: `0` → `1` (1) | missing assertion | Now killed by `Steps/TheFirstRowOfASessionCanBeAClosingStep`. |

### `tellTo`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2082 | `if a, ok := s.agents[ses.EntryAgent]; ok && a.Status.Live()…`: `a.Status.Live()` → `true` (1) | missing assertion | Now killed by `Steps/ATellOfACapToAClosedEntryRootBouncesNothing`. |

### `maybeCloseSession`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2107 | `if a, ok := s.agents[e.AgentID]; ok && a.SessionID == ses.I…`: `e.Kind == domain.KindOutcome` → `true` (1) | missing assertion | Now killed by `Sessions/AReplyThatLooksLikeAnOutcomeOwesNoSuccessor`. |
| 2109 | `s.lastCall++`: (statement dropped) (1) | missing assertion | Now killed by `Sessions/AnAcknowledgedSuccessorLeavesEveryOtherOwedCall`. |
| 2110 | `c.ID = s.lastCall`: (statement dropped) (1) | missing assertion | Now killed by `Sessions/AnAcknowledgedSuccessorLeavesEveryOtherOwedCall`. |
| 2112 | `break`: `break` → `continue` (1) | missing assertion | Now killed by `Sessions/AReplyThatLooksLikeAnOutcomeOwesNoSuccessor`. |

### `continuing`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2124 | `if c.Call == domain.KernelSessionSuccessor && c.App == app …`: `c.App == app` → `true`; `c.Partition == partition` → `true` (2) | equivalent | `domain.PartitionRefusal` (partition.go:317) drops every session of another app or partition itself, so the store's filter (and the owed row's own app and partition) only narrows what it already skips; `Sessions/PartitionModeOne` pins it (another app, another partition, not refused). |
| 2124 | `if c.Call == domain.KernelSessionSuccessor && c.App == app …`: `c.Call == domain.KernelSessionSuccessor` → `true`; `c.Call == domain.KernelSessionSuccessor…` → `true` (2) | missing assertion | Now killed by `Sessions/APartitionIsHeldByASuccessorsOpenAndNotByAModulesCall`. |

### `ackSuccessor`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2134 | `kept := s.owed[:0:0]`: `0` → `1` (1) | equivalent | A slice of capacity 1 that shares the array of the list it filters: an append writes an element the loop has read already, and a list of one more is allocated anew; the result is the same list. |
| 2136 | `if c.Session != sessionID \|\| c.Call != domain.KernelSessi…`: `c.Session != sessionID` → `false`; (a `break` added at the head of the loop); `c.Call != domain.KernelSessionSuccessor` → `false` (3) | missing assertion | Now killed by `Sessions/AnAcknowledgedSuccessorLeavesEveryOtherOwedCall`. |
| 2137 | `kept = append(kept, c)`: (statement dropped) (1, not covered) | untested | Now killed by `Sessions/AnAcknowledgedSuccessorLeavesEveryOtherOwedCall`. |

### `recordOutcome`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2176 | `if a.SessionID == ses.ID && a.ParentID == "" {`: `a.ParentID == ""` → `true`; `a.SessionID == ses.ID` → `true` (2) | missing assertion | Now killed by `Sessions/ACloseWithoutAnEntryRootNamesTheFirstRootAndTheFirstReason`. |
| 2178 | `break`: `break` → `continue` (1) | missing assertion | Now killed by `Sessions/ACloseWithoutAnEntryRootNamesTheFirstRootAndTheFirstReason`. |
| 2183 | `return`: (the line removed) (1, not covered) | untested | Now killed by `Sessions/SessionsWithoutRootsCloseAtOnce`. |
| 2195 | `break`: `break` → `continue` (1) | missing assertion | Now killed by `Sessions/ACloseWithoutAnEntryRootNamesTheFirstRootAndTheFirstReason`. |

### `LoadSteps`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2210 | `return nil, domain.NotFound("agent", agentID)`: (the return dropped, execution goes on) (1) | missing assertion | Now killed by `Actors/RefusedCallsAnswerNothing`. |

### `ActorLedger`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2234 | `return limit <= 0 \|\| len(out) < limit`: `0` → `1` (1) | missing assertion | Now killed by `Ledger/LedgerReadsKeepToTheirLimits`. |
| 2238 | `if from > 0 && from <= int64(len(rows)) {`: `<=` → `<` (1) | equivalent | `from == len(rows)` and `from == 1` take the same row either way. |
| 2245 | `if from < 1 {`: `<` → `<=`; `1` → `2` (2) | equivalent | `from == len(rows)` and `from == 1` take the same row either way. |

### `actorEntry`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2259 | `if (r.Entry == "message" && m.Seq == r.Pos) \|\| (r.Entry !…`: `r.Entry == "message"` → `true`; `r.Entry != "message"` → `true`; `m.ToAgent == r.AgentID` → `true` (3) | equivalent | Ledger positions are unique (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so a message row and a consumption row never share one, and a consumed message always carries its consumption time. |
| 2263 | `if r.Entry != "message" && m.ProcessedAt != nil {`: `m.ProcessedAt != nil` → `true` (1) | equivalent | Ledger positions are unique (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so a message row and a consumption row never share one, and a consumed message always carries its consumption time. |
| 2266 | `break`: `break` → `continue` (1) | equivalent | The row asked for is the only one at its position (a message seq, an outbox or event position, a step number of an epoch), so reading on finds no second. |
| 2274 | `break`: `break` → `continue` (1) | equivalent | The row asked for is the only one at its position (a message seq, an outbox or event position, a step number of an epoch), so reading on finds no second. |
| 2282 | `break`: `break` → `continue` (1) | equivalent | The row asked for is the only one at its position (a message seq, an outbox or event position, a step number of an epoch), so reading on finds no second. |
| 2290 | `break`: `break` → `continue` (1) | equivalent | The row asked for is the only one at its position (a message seq, an outbox or event position, a step number of an epoch), so reading on finds no second. |

### `TerminateSubtree`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2301 | `return 0, err`: `0` → `-1`; `0` → `1` (2) | missing assertion | Now killed by `Actors/RefusedCallsAnswerNothing`. |
| 2307 | `return 0, domain.NotFound("agent", rootID)`: `0` → `1`; `0` → `-1`; (the return dropped, execution goes on) (3, not covered) | untested | Now killed by `Actors/RefusedCallsAnswerNothing`. |

### `TerminateSession`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2329 | `return 0, err`: `0` → `-1`; `0` → `1` (2) | missing assertion | Now killed by `Actors/RefusedCallsAnswerNothing`. |
| 2335 | `return 0, domain.NotFound("session", sessionID)`: `0` → `-1`; `0` → `1` (2) | missing assertion | Now killed by `Actors/RefusedCallsAnswerNothing`. |
| 2347 | `if a.SessionID == sessionID && a.ParentID == "" {`: `a.ParentID == ""` → `true` (1) | missing assertion | Now killed by `Actors/TerminateSessionWalksParentsFirst`. |
| 2351 | `s.maybeCloseSession(sessionID, now)`: (statement dropped) (1) | missing assertion | Now killed by `Sessions/SessionsWithoutRootsCloseAtOnce`. |

### `ArchiveSession`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2396 | `if ses.Archive != nil && ses.Archive.Ref == rec.Ref {`: `ses.Archive != nil` → `true` (1) | equivalent | An archived session always has its archive record (both are written together in `ArchiveSession`). |
| 2414 | `r.Outcome = &o`: (statement dropped) (1) | missing assertion | Now killed by `Sessions/ReadsReturnCopiesNoWriteReachesTheRows`. |

### `removeRows`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2440 | `if m.ProcessedPos > 0 {`: `>` → `>=`; `0` → `-1` (2) | equivalent | A key of 0 in the set of positions deletes nothing (no row has position 0). |
| 2440 | `if m.ProcessedPos > 0 {`: `0` → `1` (1) | equivalent | A consumed message's position is at least 2 (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`). |
| 2449 | `outbox := s.outbox[:0:0]`: `0` → `1` (1) | equivalent | A slice of capacity 1 that shares the array of the list it filters: an append writes an element the loop has read already, and a list of one more is allocated anew; the result is the same list. |
| 2469 | `if len(steps) > 0 && agents[steps[0].AgentID] {`: `>` → `>=`; `0` → `-1`; `len(steps) > 0` → `true` (3) | equivalent | A key of `s.steps` always holds at least one step (it is made by an append), so `steps[0]` is there. |
| 2491 | `delete(refs, "")`: (statement dropped) (1) | equivalent | The empty content is no key of `s.blobs` (`blob` returns nil for it), so deleting it, or running the garbage loop for an empty set, removes nothing. |
| 2492 | `if len(refs) > 0 {`: `>` → `>=`; `0` → `-1` (2) | equivalent | The empty content is no key of `s.blobs` (`blob` returns nil for it), so deleting it, or running the garbage loop for an empty set, removes nothing. |
| 2492 | `if len(refs) > 0 {`: `0` → `1` (1) | missing assertion | Now killed by `TestLedgerBlobs`. |

### `blob`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2512 | `return nil`: (the line removed) (1, not covered) | untested | Left, a finding (F5): an outbox row with no body stores a blob on Postgres and none on memory and SQLite. The contract case that kills it is red on Postgres and is not committed (see Findings). |
| 2515 | `return b`: (the return dropped, execution goes on) (1) | equivalent | A second copy of equal bytes is stored in place of the first: the count of blobs and every read are the same. |

### `KillSubtree`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2557 | `return 0, err`: `0` → `-1`; `0` → `1` (2) | missing assertion | Now killed by `Actors/RefusedCallsAnswerNothing`. |
| 2563 | `return 0, domain.NotFound("agent", rootID)`: `0` → `-1`; (the return dropped, execution goes on); `0` → `1` (3, not covered) | untested | Now killed by `Actors/RefusedCallsAnswerNothing`. |

### `Sweep`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2591 | `continue`: (the line removed) (1) | already killed today | Killed today by `TestStressSequential`, written since the sweep. |
| 2596 | `case a.Idle > 0 && !idleSince(a).Add(a.Idle.D()).After(now):`: `0` → `1` (1) | missing assertion | Left: `Idle` of exactly one nanosecond; Postgres keeps microseconds, so no case can tell it there (memory and SQLite do). |

### `ledgerSince`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2626 | `if m.ProcessedPos > afterPos && m.ProcessedAt != nil {`: `m.ProcessedAt != nil` → `true` (1) | missing assertion | Now killed by `Ledger/LedgerReadsKeepToTheirLimits`. |
| 2657 | `sort.Slice(out, func(i, j int) bool { return out[i].Pos < o…`: `<` → `<=` (1) | equivalent | A sort whose less is `<=`: its keys (ids, partitions, positions) are unique map keys or unique ledger positions (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so no two elements compare equal and `<` and `<=` order alike. |
| 2658 | `if limit > 0 && len(out) > limit {`: `>` → `>=` (1) | equivalent | `len(out) >= limit` cuts `out[:limit]`, which is `out` when the lengths are equal. |
| 2658 | `if limit > 0 && len(out) > limit {`: `0` → `1` (1) | missing assertion | Now killed by `Ledger/LedgerReadsKeepToTheirLimits`. |

### `ledgerEvents`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2696 | `sort.Slice(out, func(i, j int) bool { return out[i].Pos < o…`: `<` → `<=` (1) | equivalent | A sort whose less is `<=`: its keys (ids, partitions, positions) are unique map keys or unique ledger positions (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so no two elements compare equal and `<` and `<=` order alike. |
| 2697 | `if limit > 0 && len(out) > limit {`: `>` → `>=` (1) | equivalent | `len(out) >= limit` cuts `out[:limit]`, which is `out` when the lengths are equal. |
| 2697 | `if limit > 0 && len(out) > limit {`: `0` → `1` (1) | missing assertion | Now killed by `Ledger/LedgerReadsKeepToTheirLimits`. |

### `sessionSteps`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2722 | `return out[i].AgentID < out[j].AgentID`: `<` → `<=` (1) | line gone | the three-key sort of `sessionSteps` is now one on the step's position (line 2722); steps are read by position |
| 2722 | `return out[i].Epoch < out[j].Epoch`: `<` → `<=` (2) | line gone | as the sort above |
| 2723 | `if limit > 0 && len(out) > limit {`: `0` → `1` (1) | already killed today | Killed today by `Ledger/StepsAreReadByPosition`, written since the sweep. |
| 2723 | `if limit > 0 && len(out) > limit {`: `>` → `>=` (1) | equivalent | `len(out) >= limit` cuts `out[:limit]`, which is `out` when the lengths are equal. |
| 2724 | `out = out[:limit]`: (statement dropped) (1, not covered) | already killed today | Killed today by `Ledger/StepsAreReadByPosition`, written since the sweep. |

### `SessionSnapshot`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2740 | `return domain.SessionSnapshot{}, err`: (the return dropped, execution goes on) (1, not covered) | untested | Now killed by `TestSnapshotAndEvictWatchHonourFailNext`. |
| 2751 | `s.betweenSnapshotReads()`: (statement dropped) (1) | missing assertion | Now killed by `TestBetweenSnapshotReadsRunsOncePerSnapshot`. |
| 2760 | `out.Events = s.ledgerEvents(q.SessionID, q.EventKinds, 0, 0)`: `0` → `-1` (2) | equivalent | A position before the first, and a limit of -1, read what 0 reads (a position past none; a limit that is not positive is none). |
| 2760 | `out.Events = s.ledgerEvents(q.SessionID, q.EventKinds, 0, 0)`: `0` → `1` (1) | missing assertion | Now killed by `Bindings/TheFirstRowOfALedgerIsDeliveredAndRead`. |
| 2764 | `if m.SessionID == q.SessionID && m.Kind == domain.KindWake …`: `m.Kind == domain.KindWake` → `true`; `m.SessionID == q.SessionID` → `true`; `m.ProcessedAt == nil` → `true` (3) | missing assertion | Now killed by `Sessions/SnapshotWakesAndOwedCallsAreCopies`. |
| 2766 | `mc.Via = domain.CloneDelivery(m.Via)`: (statement dropped) (1) | missing assertion | Now killed by `Sessions/SnapshotWakesAndOwedCallsAreCopies`. |
| 2767 | `mc.Speaker = domain.CloneSpeaker(m.Speaker)`: (statement dropped) (1) | missing assertion | Now killed by `Sessions/SnapshotWakesAndOwedCallsAreCopies`. |

### `BetweenSnapshotReads`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2789 | `s.betweenSnapshotReads = func() { _ = f() }`: `f()` → `f`; (statement dropped) (2) | missing assertion | Now killed by `TestBetweenSnapshotReadsRunsOncePerSnapshot`. |

### `WatchEvict`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2847 | `return nil, err`: (the return dropped, execution goes on) (1, not covered) | untested | Now killed by `TestSnapshotAndEvictWatchHonourFailNext`. |

### `notifyWork`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2895 | `if s.dropNotices > 0 {`: `>` → `>=`; `0` → `-1` (2) | equivalent | Inside the `dropNotices != 0` test the count is never 0, so `>= 0` and `> -1` are `> 0` (a negative count is the drop-all and stays). |
| 2895 | `if s.dropNotices > 0 {`: `0` → `1` (1) | missing assertion | Now killed by `TestDropWorkNoticesLosesTheNextNAndThenNoMore`. |
| 2896 | `s.dropNotices--`: (statement dropped) (1) | missing assertion | Now killed by `TestDropWorkNoticesLosesTheNextNAndThenNoMore`. |

### `insertMessage`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 2925 | `mc.Via = domain.CloneDelivery(m.Via)`: (statement dropped) (1) | missing assertion | Now killed by `Inbox/InsertAndPeekHandBackCopies`. |
| 2926 | `mc.Speaker = domain.CloneSpeaker(m.Speaker)`: (statement dropped) (1) | missing assertion | Now killed by `Inbox/InsertAndPeekHandBackCopies`. |
| 2928 | `mc.DeliverAt = now`: (statement dropped) (1, not covered) | does not build | The sweep's mutation does not compile today (an assignment that leaves a name unused or a typed zero used as a value). |
| 2931 | `mc.CreatedAt = now`: (statement dropped) (1, not covered) | does not build | The sweep's mutation does not compile today (an assignment that leaves a name unused or a typed zero used as a value). |
| 2933 | `mc.ProcessedAt = nil`: (statement dropped) (1) | missing assertion | Now killed by `Inbox/InsertTakesNoConsumptionFromItsMessage`. |
| 2934 | `mc.ProcessedEpoch = 0`: (statement dropped) (1) | missing assertion | Now killed by `Inbox/InsertTakesNoConsumptionFromItsMessage`. |
| 2935 | `mc.ProcessedPos = 0`: (statement dropped) (1) | missing assertion | Now killed by `Inbox/InsertTakesNoConsumptionFromItsMessage`. |
| 2936 | `mc.Withdrawn = false`: (statement dropped) (1) | missing assertion | Now killed by `Inbox/InsertTakesNoConsumptionFromItsMessage`. |

### `unfinished`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 3011 | `for e := a.Epoch; e >= 1; e-- {`: `1` → `0` (1) | missing assertion | Left, and reachable only through the known finding (tasks.md, a step committed at epoch 0 on an actor no node has claimed, accepted by every store): steps of epoch 0 are read only if one was committed, which no claim does. |

### `due`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 3024 | `mc.Via = domain.CloneDelivery(m.Via)`: (statement dropped) (1) | missing assertion | Now killed by `Inbox/InsertAndPeekHandBackCopies`. |
| 3025 | `mc.Speaker = domain.CloneSpeaker(m.Speaker)`: (statement dropped) (1) | missing assertion | Now killed by `Inbox/InsertAndPeekHandBackCopies`. |

### `subtree`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 3071 | `return di < dj`: `<` → `<=` (1) | equivalent | A sort whose less is `<=`: its keys (ids, partitions, positions) are unique map keys or unique ledger positions (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so no two elements compare equal and `<` and `<=` order alike. |
| 3076 | `return out[i].ID < out[j].ID`: `<` → `<=` (1) | equivalent | A sort whose less is `<=`: its keys (ids, partitions, positions) are unique map keys or unique ledger positions (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so no two elements compare equal and `<` and `<=` order alike. |

### `sortedAgents`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 3090 | `return out[i].ID < out[j].ID`: `<` → `<=` (1) | equivalent | A sort whose less is `<=`: its keys (ids, partitions, positions) are unique map keys or unique ledger positions (`Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`), so no two elements compare equal and `<` and `<=` order alike. |

### `cloneSession`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 3113 | `c.ForkedFrom = &o`: (statement dropped) (1) | missing assertion | Now killed by `Sessions/ReadsReturnCopiesNoWriteReachesTheRows`. |
| 3117 | `c.ClosedAt = &t`: (statement dropped) (1) | missing assertion | Now killed by `Sessions/ReadsReturnCopiesNoWriteReachesTheRows`. |
| 3121 | `c.Archive = &a`: (statement dropped) (1) | missing assertion | Now killed by `Sessions/ReadsReturnCopiesNoWriteReachesTheRows`. |

### `cloneAgent`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 3144 | `if *p != nil {`: (a `break` added at the head of the loop) (1) | missing assertion | Now killed by `Sessions/ReadsReturnCopiesNoWriteReachesTheRows`. |
| 3146 | `*p = &t`: (statement dropped) (1) | missing assertion | Now killed by `Sessions/ReadsReturnCopiesNoWriteReachesTheRows`. |

### `cloneSteps`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 3158 | `out[i].Meter = st.Meter.Clone()`: (statement dropped) (1) | missing assertion | Now killed by `Sessions/ReadsReturnCopiesNoWriteReachesTheRows`. |

### `notesOrNil`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 3167 | `if len(ns) == 0 {`: `0` → `-1` (1) | missing assertion | Now killed by `Steps/AStateOfOneByteAndNoNotes`. |
| 3168 | `return nil`: (the line removed) (1) | missing assertion | Now killed by `Steps/AStateOfOneByteAndNoNotes`. |

### `owe`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 3196 | `if len(calls) == 0 {`: `0` → `-1` (1) | equivalent | A call owed to no module has nothing to append: `oweCalls` of an empty list is the same. |
| 3197 | `return`: (the line removed) (1) | equivalent | A call owed to no module has nothing to append: `oweCalls` of an empty list is the same. |
| 3204 | `if c.Session != ses.ID \|\| c.Call == domain.KernelSessionS…`: `c.Call == domain.KernelSessionSuccessor` → `false` (1) | missing assertion | Now killed by `Sessions/APurgedSessionKeepsTheSuccessorItOwes`. |

### `OwedLifecycleCalls`

| Line | What the mutants do (count) | Class | Now killed by, or why left |
|---|---|---|---|
| 3240 | `break`: `break` → `continue` (1) | equivalent | `continue` meets the same limit test on every row left. |
| 3244 | `c.AttemptedAt = &at`: (statement dropped) (1) | missing assertion | Now killed by `Sessions/SnapshotWakesAndOwedCallsAreCopies`. |
| 3250 | `if len(c.Successor) == 0 {`: `0` → `1`; `0` → `-1` (2) | equivalent | `append(nil, empty...)` is already nil, and a successor's request is a marshalled object, never one byte long. |
| 3254 | `if len(c.Export) == 0 {`: `0` → `-1` (1) | equivalent | `append(nil, empty...)` is already nil, and a successor's request is a marshalled object, never one byte long. |
| 3254 | `if len(c.Export) == 0 {`: `0` → `1` (1) | missing assertion | Now killed by `Sessions/SnapshotWakesAndOwedCallsAreCopies`. |

## Counts per class

| File | Mutants | Missing assertion | Untested | Equivalent | Cosmetic | Already killed today | Does not compile | Line gone | Possible defect |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `store/memory/coordination.go` | 293 | 136 | 25 | 108 | 2 | 12 | 6 | 4 | 0 |

Of the 136 missing assertions and 25 untested (161), 151 are killed by the new tests (seen: each applied, the new
tests alone run, one fails; and again in the whole replay with the judging command) and 10 are left, each
for a reason in the table: five whose contract case is red on a store or whose cure needs more than a test (lines 463, 1378
and 2512, findings F1, F3 and F5 below; lines 1535 and 3011, reachable only through the epoch-0 finding already
in `docs/tasks.md`), and five that no case can tell on the three stores or that only an archive can reach (lines
632, 637 and 698, which need a binding that lags the entries; line 1740, only the code of a refusal; line 2596,
below Postgres's microseconds). The 108 equivalent mutants and the 2 cosmetic ones survived the new tests too;
the reason of each is in the table. The 6 that do not compile are not applied and are not counted among the
untested; the 4 whose line is gone are not either. No mutant reads as a possible defect of the code.

## Tests added

Fifty contract cases in `domain/coordtest`, each run on memory, SQLite and Postgres (all green), in six
files; eight unit tests of the memory store's own surface in `store/memory/injectors_test.go`; two assertions
added to existing cases. The mutants each killed, as seen by the first test to fail in the whole replay:

- `domain/coordtest/creates.go` (Sessions group; 18 mutants): `ForkAndImportRefuseATakenBindingID` (4),
  `CreateRefusesATakenSessionOrActorID` (3), `SessionsWithoutRootsCloseAtOnce` (3),
  `ForkAndImportRefuseWhatIsInvalidBeforeLookup` (2), `ForkAndImportWakeTheirOpenActors` (2), and one each of
  `CreateWritesNoSuccessorLink`, `CreateRefusesAForestSourceNoActorHolds`,
  `ForkRefusesAnIDPlacedApartFromItsOrigin`, `SetCapsRefusesAnActorOfAnotherSession`. `ForkAndImportMoveTheLedgerOn`
  kills the mutant of line 1194 too (the position an import advances the ledger to, seen applied alone); the sweep's stress test
  killed it first, so it is counted among the twelve.
- `domain/coordtest/instancerows.go` (Actors group; 15): `InstancesRefusedUntilARootOfTheSessionLives` (5),
  `InstanceFollowsTheNewestClosedRowOfItsKey` (5), `InstanceRefusesATakenActorIDAndAnUnknownBinding` (2), and one
  each of `InstancesAreFoundInTheirOwnSessionAmongRoots`, `InstanceIsARootWithItsBindingsInItsSession`,
  `InstanceOpenedIsMatchedByTheSessionsBindings`.
- `domain/coordtest/reads.go` (47): `RefusedCallsAnswerNothing` (19: the zero a refused call answers, in
  `InsertMessage`, `TerminateSubtree`, `TerminateSession` and `KillSubtree`), `ReadsReturnCopiesNoWriteReachesTheRows`
  (7), `SnapshotWakesAndOwedCallsAreCopies` (7), `InsertTakesNoConsumptionFromItsMessage` (4),
  `InsertAndPeekHandBackCopies` (4), `ParticipantsOfNoSessionAreRefused` (2), `InsertIsIdempotentOnTheFirstMessage`
  (2), `TerminateSessionWalksParentsFirst` (1), `ARenewalOfAClosedActorKeepsNothing` (1).
- `domain/coordtest/steprules.go` (Steps group; 15): `AStateOfOneByteAndNoNotes` (3),
  `AStepThatConsumesAndWithdrawsOneMessage` (2), `ACommitWithNoLabelsLeavesTheSessionsLabelsAsTheyAre` (2), and one
  each of `ASeqNamedTwiceIsConsumedOnce`, `ABouncedSendDoesNotStopTheSendsAfterIt`, `AStatusTheActorHasWritesNoTerminate`,
  `ASelfTerminateWithAnotherStatusIsAnOrdinaryMessage`, `TheFirstRowOfASessionCanBeAClosingStep`,
  `ATellOfACapToAClosedEntryRootBouncesNothing`, `ARangersReplyIsAtTheRootsEpoch`,
  `ASubscriptionWhoseIDIsTakenIsRefused`. `ASendToNoActorIsRefusedAndTheCommitWithIt` kills nothing first: it pins the
  equivalent mutants that rest on `CheckSends` (lines 1885, 1922, 1926, 1932, 1934).
- `domain/coordtest/bindingrows.go` (Bindings group; 12): `OutsideReadsKeepTheirBoundaries` (6),
  `ABindingMadeAtAPositionDeliversOnlyWhatFollowsIt` (2), `TheFirstRowOfALedgerIsDeliveredAndRead` (2),
  `BindingDefinitionWithDescendantsHearsAChild` (1), `AnAdvancedClocksFactReachesTheSessionsBindings` (1).
- `domain/coordtest/lifecyclerows.go` (Sessions and Ledger groups; 22): `AnAcknowledgedSuccessorLeavesEveryOtherOwedCall`
  (6), `ACloseWithoutAnEntryRootNamesTheFirstRootAndTheFirstReason` (4), `LedgerReadsKeepToTheirLimits` (4),
  `APartitionIsHeldByASuccessorsOpenAndNotByAModulesCall` (2), `AReplyThatLooksLikeAnOutcomeOwesNoSuccessor` (2),
  `ListPartitionsNamesTheNewestRunningSession` (2), and one each of `APurgedSessionKeepsTheSuccessorItOwes` and
  `FindSessionsKeepsWhatItIsNotAskedToFilter`.
- `store/memory/injectors_test.go` (the memory store's own: 18): `TestClaimsHonourFailNextAndFailNextAfterApply` (5),
  `TestBetweenSnapshotReadsRunsOncePerSnapshot` (3), `TestAWatchBuffers256NoticesAndNoMore` (2),
  `TestReleaseLeaseHonoursFailNextAndFailNextAfterApply` (2), `TestSnapshotAndEvictWatchHonourFailNext` (2),
  `TestDropWorkNoticesLosesTheNextNAndThenNoMore` (2), and one each of
  `TestFailNextRefusesEnsureRootInstanceAndTheNextCallWorks` and `TestRenewLeasesAfterApplyKeepsNothingToTellButRenews`.
  They are the surface the runtime's fault tests stand on; no contract case can reach it. The watch's buffer
  (line 258) is asserted as the literal 256: it is the store's own number.

Two existing tests got an assertion each, none removed or loosened: `Inbox/InboxCapByPath` (a refused insert has no
seq, and another actor's inbox takes the message the full one refused; 3 mutants) and `LedgerBlobs` (a session
whose only bytes are its close's outcome takes its one blob with it, in each store's own count; 1 mutant, in a
block at the end of the function, on the fresh store it already ends on). One fixture changed: `ActorsStore`
now holds `domain.Bindings`, which the Actors group's new cases read (the stores handed to it hold all eight).

The numbers are by the first failing test; several tests fail on a mutant that several kill.

## Findings

No mutant reads as a possible defect of the code, and no new test is red on today's code. Five assertions were red
on a store and are not committed (the case is described here; the mutants they kill stay alive and are marked in
the table). Each is S.

- **F1. `EnsureRootInstance` on Postgres stores the parent id the caller passes.** The case: an instance whose
  `Agent.ParentID` is a root's id; expected a root (`ParentID` empty in the answer and on the row, as memory
  clears it, `ac.ParentID = ""`, and SQLite does); seen on Postgres the id the caller gave, in both. An instance is a
  root by definition (`docs/2026-10-04-design-kernel.md`), so the stored row should be one: the Postgres
  procedure should set no parent. Kills the mutant of line 463.
- **F3. A message with an empty id is idempotent on SQLite and Postgres and not on memory.** Two
  `InsertMessage` calls to one actor, each with `ID: ""`: expected (memory) two seqs and two pending messages; seen
  on SQLite and Postgres, the second answers the first's seq and one message is pending. The doc comment says
  "idempotent on the message's id"; no caller sends none. Either memory drops its guard (`m.ID != ""`,
  line 1378) or the SQL stores treat the empty id as none (a partial unique index). Kills the mutant of line 1378.
- **F5. An outbox row committed with no body stores a blob on Postgres.** At the end of `LedgerBlobs`, a step by
  a booted root with one send to the outside of type `empty` and no body: expected the count of blobs
  unchanged (the step's `[]` is the blob there is, as on memory and SQLite, where an empty body names no
  content); seen on Postgres one more. The commit procedure should skip the blob of an empty payload. Kills the
  mutant of line 2512.
- **F2. Memory: a read of an archived session hands back the row's own `Outcome`.** `cloneSession` copies the
  archive record (`a := *s.Archive`) but not the outcome it points to (nor its `Artifacts`), so a reader that
  writes to `GetSession(...).Archive.Outcome` changes the stored row. No mutant corresponds (the line has
  none); found writing `ReadsReturnCopiesNoWriteReachesTheRows`, whose assertion on it was dropped. Seen
  on memory only (SQLite and Postgres decode the row afresh each time). The fix is the copy `ArchiveSession` makes
  at the write, made at the read too.

One more note, not a new finding: the two mutants of lines 1535 and 3011 (`openTurn` and `unfinished`, the loop
down to epoch 0 instead of 1) are the known finding of a step committed at epoch 0 on an actor no node has claimed
(`docs/tasks.md`, "Found by the mutation sweep's triage"): they differ only when such a step was written, so no case is
written for them.

## What was left, and why

- The ten of the table above that are left: F1, F3 and F5 (a case red on a store); the two epoch-0 mutants;
  lines 632 and 637 (an entry at the last position of the previous write is offered again only to a binding whose
  position lags it: after a commit the binding is added past the commit's own rows, and a lagging one can only
  come in an archive that an import takes); line 698 (`e.Pos < b.Position`: an entry at the binding's own
  position, which a case can make only by predicting the position the next commit gives its row); line 1740 (a
  source of another session is refused as unknown instead of as not addressable: a refusal either way, and the
  code differs only for a root created holding a foreign address); line 2596 (an `Idle` of one nanosecond, below
  what Postgres keeps: the case is green on memory and SQLite and red on Postgres, so it is not committed).
- 108 equivalent mutants, each with its reason in the table. The kinds: a sort whose keys are distinct, a check
  that another check repeats (the partition filter, the session test of `MatchBinding`, the second
  `checkBindings`, the check loop of a commit, `CheckSends`, `Terminates`), a copy whose twin stands (the clones of
  a message's delivery and speaker on the way in; a capacity that shares an array), dead code (`contains` and
  `containsStr`, to be removed in a product change), a comparison of values that are equal when the branch is
  taken, and an invariant of the rows (unique positions, a consumption after its message, an empty content that
  is no blob). The invariants about unique positions are pinned by
  `Ledger/LedgerPositionsAreUniqueAndAConsumptionFollowsItsMessage`, green on all three stores.
- Two cosmetic: the order of the work notices of one write (line 729) and a notice to a closed actor (line 1934).
- Six that do not compile today and four whose line is gone: nothing to test.
- Nothing was left for being a wall-clock bound.
- Not done: the Postgres stored procedures are held to these rules by the new contract cases only where the case
  is green there (all but the four above); the memory store's own parts (the injectors) are held by units that no
  other store has.

## Checks

Run in the worktree on the branch `mutation-triage-c`: `go build ./...` (5.2 s, cached), `go vet ./...` (4.3 s)
and `go vet -tags integration ./domain/... ./store/...` clean; `go test -race ./domain/... ./store/memory/...
./store/sqlite/... ./runtime/...` green (`domain` 7.6 s, `domain/coordtest` 1.2 s, `domain/coordtest/stress`
18.0 s, `store/memory` 75.3 s, `store/sqlite` 149.9 s, `runtime` 4.4 s; before the change, at part B's tip,
`domain` 7.4 s and `runtime` 4.3 s, `store/memory` 75.1 s and `store/sqlite` 140.8 s); `go test -tags integration
./store/postgres/` green (141.5 s); `internal/boundaries` under `-race` green (37.5 s); `tests/shipped` green
(2.9 s). Each new contract case, on SQLite under `-race`, takes at most 0.23 s (the longest, `AnAcknowledgedSuccessorLeavesEveryOtherOwedCall`) and on Postgres at most 0.16 s
(6.1 s for the fifty); on memory they are below the clock's resolution.
