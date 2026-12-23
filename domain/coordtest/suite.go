// Package coordtest is the contract test suite for the store interfaces:
// the kernel's eight (domain.Sessions, Actors, Participants, Inbox,
// Bindings, Claims, Steps, Ledger). The catalog and the directory have
// their own suites (catalog/catalogtest, directory/directorytest). It is
// split the same way: one Group of scenarios per interface, each run on a
// value of that interface plus what its scenarios set up and observe with
// (groups.go). Run runs them all on a store that implements the eight
// (domain.CoordinationStore). Every
// implementation runs it; a behavioral difference between implementations
// is a bug in the abstraction.
package coordtest

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Factory builds a fresh, empty store for one test.
type Factory func(t *testing.T) domain.CoordinationStore

// T0 is the suite's epoch; tests advance from here explicitly.
func T0() time.Time { return time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC) }

const (
	ttl   = 30 * time.Second
	nodeA = "node-a"
	nodeB = "node-b"
)

// Run executes the whole suite against stores built by f: every
// interface's group, each subtest named <interface>/<scenario>.
func Run(t *testing.T, f Factory) {
	t.Helper()
	RunSkipping(t, f, nil)
}

// RunSkipping is Run but for the scenarios in skip, each by its subtest name
// with the reason the store's tests give for running it in another run (see
// Group.RunSkipping): for a store on which a scenario is too slow to run on
// every push, which runs it in its integration run instead
// (StreamPrevOnSeeds). A store skips what it names, never by what it is.
func RunSkipping(t *testing.T, f Factory, skip map[string]string) {
	t.Helper()
	SessionsGroup().RunSkipping(t, func(t *testing.T) SessionsStore { return f(t) }, skip)
	ActorsGroup().RunSkipping(t, func(t *testing.T) ActorsStore { return f(t) }, skip)
	ParticipantsGroup().RunSkipping(t, func(t *testing.T) ParticipantsStore { return f(t) }, skip)
	InboxGroup().RunSkipping(t, func(t *testing.T) InboxStore { return f(t) }, skip)
	BindingsGroup().RunSkipping(t, func(t *testing.T) BindingsStore { return f(t) }, skip)
	ClaimsGroup().RunSkipping(t, func(t *testing.T) ClaimsStore { return f(t) }, skip)
	StepsGroup().RunSkipping(t, func(t *testing.T) StepsStore { return f(t) }, skip)
	LedgerGroup().RunSkipping(t, func(t *testing.T) LedgerStore { return f(t) }, skip)
}

// SessionsGroup is the Sessions scenarios, the session as a whole: creating,
// finding, partitions, caps, forking, terminating, the outcome at close,
// deleting a closed session, and its clock advanced.
func SessionsGroup() Group[SessionsStore] {
	return Group[SessionsStore]{Interface: "Sessions", Scenarios: merge(map[string]func(*testing.T, SessionsStore){
		"SessionPinsDefinition":                            testSessionPinsDefinition,
		"CreateSession":                                    testCreateSession,
		"FindSessionsByLabelAndStatus":                     testFindSessions,
		"SessionPartitions":                                testSessionPartitions,
		"PartitionModeOne":                                 testPartitionModeOne,
		"PartitionModeOnce":                                testPartitionModeOnce,
		"PartitionModeConcurrentOpens":                     testPartitionModeConcurrentOpens,
		"TerminateSessionClosesSession":                    testTerminateSession,
		"TerminateNeverClosesInItsOwnCall":                 testTerminateLeavesTheCloseToTheActors,
		"OutcomeRecordedAtClose":                           testOutcome,
		"ForkSession":                                      testForkSession,
		"ForkAddsCaps":                                     testForkAddsCaps,
		"ForkMidTurn":                                      testForkMidTurn,
		"ForkMidConversationLeavesPending":                 testForkMidConversationLeavesPending,
		"ForkRekeysAMessageIDThatNamesAnActor":             testForkRekeysAMessageIDThatNamesAnActor,
		"ForkOfAForkRekeysAMessageIDOnce":                  testForkOfAForkRekeysAMessageIDOnce,
		"ForkClosedActorsDrainedInboxStaysDrained":         testForkClosedActorsDrainedInboxStaysDrained,
		"ForkCopiesNothingOfAnActorItDoesNotCopy":          testForkCopiesNothingOfAnActorItDoesNotCopy,
		"ForkMapsBindingCursorsToItsPositions":             testForkMapsBindingCursorsToItsPositions,
		"ForkParkAndUnparkByPosition":                      testForkParkAndUnparkByPosition,
		"ForkCountsTheStepsItCopied":                       testForkCountsTheStepsItCopied,
		"ForkRefusals":                                     testForkRefusals,
		"ForkClosedSession":                                testForkClosedSession,
		"ForkKeepsParked":                                  testForkKeepsParked,
		"ForkKeepsAClosedEntryClosed":                      testForkKeepsAClosedEntryClosed,
		"ForkKeepsAClosedChildClosed":                      testForkKeepsAClosedChildClosed,
		"ForkReadsTheCloseAtItsPosition":                   testForkReadsTheCloseAtItsPosition,
		"ForkInsideASpawningCommit":                        testForkInsideASpawningCommit,
		"TerminateAForkOfClosedActors":                     testTerminateAForkOfClosedActors,
		"ForkIsBornInTheStateItsActorsPutIt":               testForkIsBornInTheStateItsActorsPutIt,
		"ForkOfNoActorRowIsBornRunning":                    testForkOfNoActorRowIsBornRunning,
		"ForkOnlyAtWriteEnds":                              testForkOnlyAtWriteEnds,
		"FindSessionsByParticipant":                        testFindSessionsByParticipant,
		"CapsAreSetAndValidated":                           testSetCaps,
		"DeleteSession":                                    testDeleteSession,
		"DeleteSessionRefusedWhileOpen":                    testDeleteSessionRefusedWhileOpen,
		"DeleteSessionIdempotent":                          testDeleteSessionIdempotent,
		"DeleteSessionCancelled":                           testDeleteSessionCancelled,
		"DeleteSessionForks":                               testDeleteSessionForks,
		"FindSessionsClosedBefore":                         testFindSessionsClosedBefore,
		"FindSessionsPagesByKeyset":                        testFindSessionsPagesByKeyset,
		"ForkOntoADefinition":                              testForkOntoADefinition,
		"ForkOfAForkRekeysOnce":                            testForkOfAForkRekeysOnce,
		"ForkRekeysTheOwedChildrenOfTheActivityNote":       testForkRekeysTheOwedChildrenOfTheActivityNote,
		"ForkRekeysAHeldCallWhoseIdNamesItsActor":          testForkRekeysAHeldCallWhoseIdNamesItsActor,
		"ForkRekeysTheLoopNotesCallIds":                    testForkRekeysTheLoopNotesCallIds,
		"ForkRekeysTheBoundNote":                           testForkRekeysTheBoundNote,
		"EmptyBodyReadsTheSameThroughArchiveForkAndImport": testAnEmptyBodyReadsTheSameThroughArchiveForkAndImport,
		"ForkRekeysTheClosedNote":                          testAForkRekeysTheClosedNote,
		"ImportRekeysTheClosedNote":                        testAnImportRekeysTheClosedNote,
		"ForkOfAReplayForkKeepsTheReplayNotes":             testForkOfAReplayForkKeepsTheReplayNotes,
		"ImportRekeysTheLoopNotesAndTheBoundNote":          testImportRekeysTheLoopNotesAndTheBoundNote,
		"ForkRekeysABoundNoteWhoseBindingIdIsAnAgentsId":   testForkRekeysABoundNoteWhoseBindingIdIsAnAgentsId,
		"ForkRekeysNotesAtTheirEdges":                      testForkRekeysNotesAtTheirEdges,
		"ForkRekeysTheStateNote":                           testForkRekeysTheStateNote,
		"ForkKeepsAStateNoteWithoutAHash":                  testForkKeepsAStateNoteWithoutAHash,
		"ForkOfAForkReadsItsOwnStates":                     testForkOfAForkReadsItsOwnStates,
		"ForkOfAnImportReadsItsOwnStates":                  testForkOfAnImportReadsItsOwnStates,
		"PrefixOfAForksArchiveIsCut":                       testPrefixOfAForksArchiveIsCut,
		"ForkWithOverlappingIDsRekeysAsRekeyIDs":           testForkWithOverlappingIDsRekeysAsRekeyIDs,
	}, archiveScenarios, importScenarios, sessionStepScenarios, lifecycleScenarios, successorScenarios, kindScenarios, speakerSessionScenarios, bounceForkScenarios, forkAtScenarios, bindingCreatedScenarios, placementSessionScenarios, principalScenarios, clockScenarios, erasingScenarios, createScenarios, readRuleSessionScenarios, lifecycleRowScenarios, openTurnPollScenarios, tallyScenarios, importOriginScenarios, importFactsScenarios)}
}

// ActorsGroup is the Actors scenarios, the actors of a session: subtree
// terminate and kill, the sweep, instanced roots, names and status, a
// child's close.
func ActorsGroup() Group[ActorsStore] {
	return Group[ActorsStore]{Interface: "Actors", Scenarios: merge(map[string]func(*testing.T, ActorsStore){
		"TerminateSubtree":                       testTerminateSubtree,
		"TerminateMessageIDIsItsSeq":             testTerminateMessageID,
		"ChildCloseTellsTheParent":               testChildClose,
		"NamesAndTaskStatus":                     testNamesAndTaskStatus,
		"KillSubtree":                            testKillSubtree,
		"SweepTerminatesExpiredLifetime":         testSweep,
		"SweepClosesAnIdleChild":                 testSweepIdleChild,
		"SweepWalksActorsInCreationOrder":        testSweepOrder,
		"SubtreeIsWalkedLevelByLevel":            testSubtreeOrder,
		"InstancesFindOrCreate":                  testInstancesFindOrCreate,
		"AnInstanceIsARootWhateverParentItNames": testAnInstanceIsARootWhateverParentItNames,
		"InstancesClosedNotReused":               testInstancesClosedNotReused,
		"InstancesRefusedWhileEveryRootCloses":   testInstancesRefusedWhileEveryRootCloses,
		"InstancesConcurrentEnsureCreatesOne":    testInstancesConcurrent,
		"InstancesRefusals":                      testInstancesRefusals,
		"CloseTakesAPosition":                    testCloseTakesAPosition,
	}, instanceRowScenarios, readRuleActorScenarios, sweepSplitScenarios)}
}

// ParticipantsGroup is the Participants scenarios, joining, leaving and
// identifying, with their ledger facts.
func ParticipantsGroup() Group[ParticipantsStore] {
	return Group[ParticipantsStore]{Interface: "Participants", Scenarios: merge(map[string]func(*testing.T, ParticipantsStore){
		"ParticipantsJoinAndNeverReuseIDs": testParticipantsJoin,
		"ParticipantsCardinality":          testParticipantsCardinality,
		"ParticipantsPresentSubject":       testParticipantsPresentSubject,
		"ParticipantsIdentify":             testParticipantsIdentify,
		"ParticipantsScopes":               testParticipantsScopes,
		"ParticipantsConcurrentJoinsAtMax": testParticipantsConcurrentJoins,
	})}
}

// InboxGroup is the Inbox scenarios, inserting a message and what is due:
// the inbox bound, a retry wake.
func InboxGroup() Group[InboxStore] {
	return Group[InboxStore]{Interface: "Inbox", Scenarios: merge(map[string]func(*testing.T, InboxStore){
		"InsertMessageAndPeekDue":          testInsertAndPeek,
		"RetryWakeIsAMessage":              testRetryWakeIsAMessage,
		"BoundsAreEnforced":                testBounds,
		"InsertForAClosedActor":            testInsertForAClosedActor,
		"InsertIsIdempotentOnTheMessageID": testInsertIsIdempotentOnTheMessageID,
		"InsertStoresOnceUnderARace":       testInsertStoresOnceUnderARace,
	}, speakerInboxScenarios, inboxCapScenarios, readRuleInboxScenarios, notifyRoundingScenarios, readableAtOnceScenarios, messageByIDScenarios, ifLedgerHeadScenarios)}
}

// BindingsGroup is the Bindings scenarios, what a binding delivers, the
// stream's backlog and delivery mark, and the outbox read (bindings.go,
// outside.go).
func BindingsGroup() Group[BindingsStore] {
	return Group[BindingsStore]{Interface: "Bindings", Scenarios: merge(bindingScenarios, outsideScenarios, speakerBindingScenarios, streamPrevHandScenarios, bindingRowScenarios)}
}

// ClaimsGroup is the Claims scenarios, claiming, renewing and releasing, the
// work and evict notices, and resuming an unfinished turn.
func ClaimsGroup() Group[ClaimsStore] {
	return Group[ClaimsStore]{Interface: "Claims", Scenarios: merge(map[string]func(*testing.T, ClaimsStore){
		"ClaimAgent":                           testClaimAgent,
		"ClaimAgentStealsExpiredLease":         testClaimSteal,
		"ClaimDue":                             testClaimDue,
		"RenewAndReleaseLeases":                testLeases,
		"ALeasesEndIsWholeMicroseconds":        testALeasesEndIsWholeMicroseconds,
		"LostLeaseIsReportedAndFenced":         testLostLease,
		"AppliedButTheReplyLost":               testAppliedButTheReplyLost,
		"ARenewalPastItsDeadline":              testARenewalPastItsDeadline,
		"PollFindsWorkWithoutANotice":          testPollWithoutNotice,
		"ALostWatchClosesAndANewOneHears":      testLostWatch,
		"ASilentWatchIsEndedByThePing":         testSilentWatch,
		"RefusedCheckpointResumesFromLastStep": testRefusedCheckpoint,
		"ResumeAfterCrash":                     testResume,
		"ClaimDueResumesUnfinishedTurns":       testClaimDueUnfinished,
		"ClaimDueOrder":                        testClaimDueOrder,
		"ClaimDueSkipsParkedAgents":            testClaimDueSkipsParked,
		"UnparkClaimsAndResumesAParkedAgent":   testUnparkClaims,
		"FailedTurnsCountResumedClaims":        testFailedTurns,
		"ReceivingIsATurnOpen":                 testReceivingIsATurnOpen,
	}, resumeScenarios, renewOlderScenarios, emptyIDScenarios, workWatchScenarios, epochAfterReleaseScenarios, backoffScenarios, resumeLedgerScenarios)}
}

// StepsGroup is the Steps scenarios, the commit of a step: its fence,
// ordering, transitions, sends, effects, meter and caps, projection, and the
// kernel facts appended outside a step (with step.go, meter.go and
// projection.go).
func StepsGroup() Group[StepsStore] {
	return Group[StepsStore]{Interface: "Steps", Scenarios: merge(map[string]func(*testing.T, StepsStore){
		"CommitStepHappyPath":                   testCommitStep,
		"CommitStepFencesStaleEpoch":            testCommitFence,
		"CommitStepOrdering":                    testCommitOrdering,
		"CancelledContextChangesNothing":        testCancelledContext,
		"CancelledReadsAreRefused":              testCancelledReads,
		"CommitStepTransitions":                 testCommitTransitions,
		"ParkIsAStatus":                         testParkIsAStatus,
		"ATerminateOvertakesAStatus":            testATerminateOvertakesAStatus,
		"ASpawnByAClosingAgentIsBornClosing":    testASpawnByAClosingAgentIsBornClosing,
		"CommitStepEffects":                     testCommitEffects,
		"CommitStepMeterRollsUp":                testCommitCost,
		"PeerMessagingIsGatedAtSpawn":           testPeers,
		"SupervisorReachesTheWholeSession":      testSupervisorReach,
		"ARootEndsItsSession":                   testARootEndsItsSession,
		"SendIDsAreNumberedBeforeTheEndExpands": testSendIDsAreNumberedBeforeTheEndExpands,
		"AnEndReachesARootOpenedAfterItsRead":   testAnEndReachesARootOpenedAfterItsRead,
		"AppendEventsOutsideAStep":              testAppendEvents,
		"InsertForAClosingActor":                testInsertForAClosingActor,
	}, stepScenarios, withdrawScenarios, meterScenarios, projectionScenarios, bounceScenarios, placementStepScenarios, opaqueScenarios, terminateClosingScenarios, ownCloseScenarios, ownCloseBurstScenarios, stepRuleScenarios, epochZeroScenarios, outboxNoBodyScenarios, closedNoteScenarios)}
}

// LedgerGroup is the Ledger scenarios, the session ledger, its event rows,
// the steps since, and an actor's own ledger by its index.
func LedgerGroup() Group[LedgerStore] {
	return Group[LedgerStore]{Interface: "Ledger", Scenarios: merge(map[string]func(*testing.T, LedgerStore){
		"LedgerAndSteps":                       testLedgerSince,
		"LedgerEventsHavePositions":            testLedgerEvents,
		"LedgerEventsOnlyFiltersKindsAndPages": testLedgerEventsOnly,
		"LedgerEventsByKind":                   testLedgerEventsByKind,
		"StateTransitionEventsInOrder":         testStateEvents,
		"ActorLedgerIndexes":                   testActorLedgerIndexes,
		"ActorLedgerFromAndBack":               testActorLedgerFromAndBack,
		"ActorLedgerRefusedAllocateNothing":    testActorLedgerRefusedCommitsAllocateNothing,
		"ActorLedgerConcurrentCommits":         testActorLedgerConcurrentCommits,
		"ActorLedgerFork":                      testActorLedgerFork,
		"ActorLedgerCancelled":                 testActorLedgerCancelled,
	}, snapshotScenarios, limitScenarios, ledgerRowScenarios, stepPositionScenarios, negativeIndexScenarios, ledgerRuleScenarios, ledgerPageScenarios)}
}

// ---- fixtures -------------------------------------------------------------

type forest struct {
	session domain.Session
	one     domain.Agent // exposed root
	two     domain.Agent // non-exposed root
}

// counter numbers the suite's ids; atomic, since the concurrent scenarios
// (two opens racing for a partition) draw ids from several goroutines.
var counter atomic.Int64

// id is a new id of the suite's, placed as app care's sessions are (the
// placement every id the kernel mints for a session carries,
// domain.PlacedID): an actor's or a binding's of a care session as it is,
// of another session's re-placed (inApp, beside, rawID).
func id(prefix string) string {
	return fmt.Sprintf("care.%s-%d", prefix, counter.Add(1))
}

// rawID is an id with no placement: the default placement's.
func rawID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, counter.Add(1))
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

// sid is the id of the suite's session raw in app: placed as the default
// placer places it (domain.PlaceByApp), so the ids the suite writes carry
// a placement, a partition's sessions share one, and its apps spread (a
// store that routes by placement sees them land apart).
func sid(app, raw string) string {
	id, err := domain.PlacedID(domain.PlaceByApp(app, ""), raw)
	if err != nil {
		panic(err)
	}
	return id
}

// beside is the id raw placed with the session sessionID: a fork's
// (domain.PlacedWith), a successor's.
func beside(sessionID, raw string) string {
	id, err := domain.PlacedID(domain.PlacementOf(sessionID), raw)
	if err != nil {
		panic(err)
	}
	return id
}

// The suite's named sessions, app care's unless a scenario re-places one.
var (
	s0ID, s1ID, s2ID, s3ID, s4ID, s5ID, s6ID = sid("care", "s0"), sid("care", "s1"), sid("care", "s2"), sid("care", "s3"), sid("care", "s4"), sid("care", "s5"), sid("care", "s6")
	s1ForkID, s1InsideID, f1ID               = sid("care", "s1-fork"), sid("care", "s1-inside"), sid("care", "f1")
	sReplayID, sBadID, sLiveID, sKtID        = sid("care", "s-replay"), sid("care", "s-bad"), sid("care", "s-live"), sid("care", "s-kt")
	sLifeReplayID, sLifeLiveID               = sid("care", "s-life-replay"), sid("care", "s-life-live")
	plainID, instID, instForkID              = sid("care", "plain"), sid("care", "inst"), sid("care", "inst-fork")
	killedID, idleID                         = sid("care", "killed"), sid("care", "idle")
)

func newForest(sessionID string) forest {
	one := domain.Agent{
		ID: id("one"), SessionID: sessionID, DefinitionURN: "care:one:1",
		Modules: map[string]json.RawMessage{"http": raw(`{"path":"/chat"}`)},
		Status:  domain.AgentInitializing, State: raw(`{}`),
		MaxLifetimeAt: T0().Add(6 * time.Hour), CreatedAt: T0(),
	}
	two := domain.Agent{
		ID: id("two"), SessionID: sessionID, DefinitionURN: "care:two:1",
		Modules: map[string]json.RawMessage{"wiretap": raw(`{"source":"` + one.ID + `"}`)},
		Status:  domain.AgentInitializing, State: raw(`{}`),
		MaxLifetimeAt: T0().Add(6 * time.Hour), CreatedAt: T0(),
	}
	s := domain.Session{
		ID:         sessionID,
		Definition: domain.Definition{App: "care", Release: "1.0.0", Build: "d1", Manifest: raw(`{"app":"care","roots":["one","two"], "session": {"exposed": ["one"]},"agents":{"one":{"modules":{}},"two":{"modules":{}}}}`), Params: raw(`{"greeting":true}`)},
		Status:     domain.SessionRunning,
		Grants: []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust-1"},
			Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: one.ID}},
		Labels:     map[string]string{"correlation_id": "abc"},
		EntryAgent: one.ID,
		CreatedAt:  T0(),
	}
	return replaced(forest{session: s, one: one, two: two})
}

// inApp is f moved to app and placed there, as the default placer places
// an app's session: its id re-minted with the app's placement.
func inApp(f forest, app string) forest {
	id := sid(app, unplaced(f.session.ID))
	f.session.ID, f.session.App = id, app
	return replaced(f)
}

// unplaced is id without its placement.
func unplaced(id string) string {
	if p := domain.PlacementOf(id); p != "" {
		return id[len(p)+1:]
	}
	return id
}

// replaced is f's actors placed with f's session: their ids re-minted
// with its placement, and every reference to them (the entry, the grants,
// the wiretap's source) with them.
func replaced(f forest) forest {
	sesID := f.session.ID
	rename := func(old string) string { return beside(sesID, unplaced(old)) }
	one, two := rename(f.one.ID), rename(f.two.ID)
	ids := map[string]string{f.one.ID: one, f.two.ID: two}
	f.two.Modules = map[string]json.RawMessage{"wiretap": raw(`{"source":"` + one + `"}`)}
	f.one.ID, f.two.ID = one, two
	f.one.SessionID, f.two.SessionID = sesID, sesID
	if n, ok := ids[f.session.EntryAgent]; ok {
		f.session.EntryAgent = n
	}
	grants := make([]domain.Grant, len(f.session.Grants))
	for i, g := range f.session.Grants {
		if n, ok := ids[g.AgentID]; ok {
			g.AgentID = n
		}
		grants[i] = g
	}
	f.session.Grants = grants
	return f
}

func boot(f forest, a domain.Agent) domain.Message {
	return domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: a.ID, Kind: domain.KindBoot,
		Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}
}

func createForest(t *testing.T, s domain.Sessions, sessionID string) forest {
	t.Helper()
	f := newForest(sessionID)
	require.NoError(t, s.CreateSession(context.Background(), f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	return f
}

func spawnChild(t *testing.T, s turner, f forest, parent domain.Agent, now time.Time, binds ...domain.Binding) domain.Agent {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, parent.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	child := domain.Agent{ID: id("child"), SessionID: f.session.ID, ParentID: parent.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: now.Add(time.Hour), CreatedAt: now}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: parent.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: child.ID, FromAgent: parent.ID, Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: now, CreatedAt: now}, binds...)}}}, now))
	require.NoError(t, s.ReleaseLease(ctx, parent.ID, c.Agent.Epoch))
	got, err := s.GetAgent(ctx, child.ID)
	require.NoError(t, err)
	return got
}

func userMsg(f forest, to domain.Agent, text string, at time.Time) domain.Message {
	return domain.Message{ID: id("msg"), SessionID: f.session.ID, ToAgent: to.ID, Kind: domain.KindUserMsg,
		Payload: raw(`{"text":"` + text + `"}`), DeliverAt: at, CreatedAt: at, TraceContext: "00-abc-def-01"}
}

// bootAgent claims and commits the boot turn so the agent is running.
func bootAgent(t *testing.T, s turner, a domain.Agent, now time.Time) domain.Agent {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentRunning, Done: true}}, now))
	require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
	got, err := s.GetAgent(ctx, a.ID)
	require.NoError(t, err)
	return got
}

// claims0 rebuilds a Claim for an agent this node already holds, for tests
// that need the epoch and due batch after a ClaimDue.
func claims0(t *testing.T, s turner, agentID string) domain.Claim {
	t.Helper()
	ctx := context.Background()
	a, err := s.GetAgent(ctx, agentID)
	require.NoError(t, err)
	due, err := s.PeekDue(ctx, agentID, T0().Add(24*time.Hour))
	require.NoError(t, err)
	return domain.Claim{Agent: a, Due: due}
}

func seqs(ms []domain.Message) []int64 {
	out := make([]int64, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Seq)
	}
	return out
}

func watchWork(t *testing.T, s domain.Claims) <-chan domain.WorkNotice {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch, err := s.WatchWork(ctx)
	require.NoError(t, err)
	return ch
}

func watchEvict(t *testing.T, s domain.Claims) <-chan domain.EvictNotice {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch, err := s.WatchEvict(ctx)
	require.NoError(t, err)
	return ch
}

func collect[T any](t *testing.T, ch <-chan T, n int) []T {
	t.Helper()
	var out []T
	for len(out) < n {
		select {
		case v, ok := <-ch:
			require.True(t, ok, "channel closed early")
			out = append(out, v)
		case <-time.After(10 * time.Second):
			require.Failf(t, "timeout", "got %d of %d notices", len(out), n)
		}
	}
	return out
}

// awaitWork collects work notices until each wanted agent has been seen
// (an id listed twice must be seen twice), and returns those notices in
// arrival order. A notice for any other agent is skipped, not counted: a
// store that delivers through a side channel (Postgres LISTEN/NOTIFY) may
// hand an earlier write's notice over after a later commit, so "the next
// notice" is not "the notice this write caused". Fails on a timeout, or if
// the channel closes, with what was still owed.
func awaitWork(t *testing.T, ch <-chan domain.WorkNotice, want ...string) []domain.WorkNotice {
	t.Helper()
	owed := map[string]int{}
	for _, id := range want {
		owed[id]++
	}
	var out []domain.WorkNotice
	timeout := time.After(10 * time.Second)
	for len(owed) > 0 {
		select {
		case n, ok := <-ch:
			require.True(t, ok, "channel closed early; still owed %v", owed)
			if owed[n.AgentID] == 0 {
				continue
			}
			out = append(out, n)
			if owed[n.AgentID]--; owed[n.AgentID] == 0 {
				delete(owed, n.AgentID)
			}
		case <-timeout:
			require.Failf(t, "timeout", "no work notice for %v", owed)
		}
	}
	return out
}

// quieter is what assertQuiet's sentinel needs: a session to create and a
// claim to keep it out of the way.
type quieter interface {
	domain.Sessions
	domain.Claims
}

// assertQuiet says no work notice is pending on ch, with a sentinel rather
// than a pause (a wait that saw nothing for 50ms says nothing on a loaded
// machine): a session of its own is created, whose two boots notify, and
// the next two notices on ch must be those. A notice the test did not
// expect is ahead of them. The sentinel's actors are then claimed for
// good by a node of their own, so no later claim or poll of the test
// meets them.
func assertQuiet(t *testing.T, s quieter, ch <-chan domain.WorkNotice) {
	t.Helper()
	f := createForest(t, s, id("quiet"))
	sentinel := map[string]bool{f.one.ID: true, f.two.ID: true}
	for _, n := range collect(t, ch, 2) {
		if !sentinel[n.AgentID] {
			require.Failf(t, "unexpected notice", "%+v", n)
		}
	}
	for _, a := range []domain.Agent{f.one, f.two} {
		_, ok, err := s.ClaimAgent(context.Background(), a.ID, "quiet-node", 1000*time.Hour, T0())
		require.NoError(t, err)
		require.True(t, ok, "the sentinel is claimed")
	}
}

func agentIDs(ns []domain.WorkNotice) map[string]bool {
	m := map[string]bool{}
	for _, n := range ns {
		m[n.AgentID] = true
	}
	return m
}

// ---- tests ----------------------------------------------------------------

func testCreateSession(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	work := watchWork(t, s)
	f := createForest(t, s, s1ID)

	got, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionRunning, got.Status)
	assert.Equal(t, "care", got.App)
	assert.Equal(t, "1.0.0", got.Release)
	assert.Equal(t, f.session.Grants, got.Grants)
	assert.Equal(t, "abc", got.Labels["correlation_id"])
	assert.JSONEq(t, `{"greeting":true}`, string(got.Params))
	assert.Nil(t, got.ClosedAt)

	agents, err := s.ListAgents(ctx, s1ID)
	require.NoError(t, err)
	require.Len(t, agents, 2)
	for _, a := range agents {
		assert.Equal(t, domain.AgentInitializing, a.Status)
		assert.EqualValues(t, 0, a.Epoch)
		assert.Empty(t, a.LeaseHolder)
		assert.Empty(t, a.ParentID)
	}
	two, err := s.GetAgent(ctx, f.two.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"source":"`+f.one.ID+`"}`, string(two.Modules["wiretap"]))

	notices := collect(t, work, 2)
	assert.Equal(t, map[string]bool{f.one.ID: true, f.two.ID: true}, agentIDs(notices))
	assert.Equal(t, s1ID, notices[0].SessionID)

	due, err := s.PeekDue(ctx, f.one.ID, T0())
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, domain.KindBoot, due[0].Kind)
	assert.NotZero(t, due[0].Seq)

	err = s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, nil, nil)
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate))
	one, err := s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Equal(t, "/"+f.one.ID, one.Path, "roots get a materialized path")

	_, err = s.GetSession(ctx, "nope")
	assert.True(t, domain.HasCode(err, "not_found.session"))
	_, err = s.GetAgent(ctx, "nope")
	assert.True(t, domain.HasCode(err, "not_found.agent"))
}

func testInsertAndPeek(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	work := watchWork(t, s)

	seq1, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	seq2, _, err := s.InsertMessage(ctx, userMsg(f, one, "there", T0()), T0())
	require.NoError(t, err)
	assert.Greater(t, seq2, seq1, "seq is monotonic")

	timer := domain.Message{ID: id("wake"), SessionID: s1ID, ToAgent: one.ID, FromAgent: one.ID, Kind: domain.KindWake,
		Payload: raw(`{"kind":"idle-check"}`), DeliverAt: T0().Add(30 * time.Minute), CreatedAt: T0()}
	seq3, _, err := s.InsertMessage(ctx, timer, T0())
	require.NoError(t, err)

	notices := collect(t, work, 2)
	assert.Equal(t, map[string]bool{one.ID: true}, agentIDs(notices), "two due messages notify; the timer does not")
	assertQuiet(t, s, work)

	due, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Equal(t, []int64{seq1, seq2}, seqs(due), "ordered by seq, timer excluded")
	assert.Equal(t, "00-abc-def-01", due[0].TraceContext)

	due, err = s.PeekDue(ctx, one.ID, T0().Add(30*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, []int64{seq1, seq2, seq3}, seqs(due), "timer is due once now passes deliver_at")

	_, _, err = s.InsertMessage(ctx, userMsg(f, domain.Agent{ID: "ghost"}, "x", T0()), T0())
	assert.True(t, domain.HasCode(err, "not_found.agent"))
}

// testInsertIsIdempotentOnTheMessageID: a message whose id its session
// already holds is not inserted again; the insert answers the stored
// message's seq and notifies nothing, so a post made again under the same id
// (a schedule's firing, docs/2026-10-04-design-resource.md §6) lands once. The same id
// in another session is another message. The insert says which it was: the
// first stores, the repeat does not, the other session's does.
func testInsertIsIdempotentOnTheMessageID(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	g := createForest(t, s, s2ID)
	other := bootAgent(t, s, g.one, T0())
	m := userMsg(f, one, "brief me", T0())
	seq, stored, err := s.InsertMessage(ctx, m, T0())
	require.NoError(t, err)
	assert.True(t, stored, "the first insert stores")
	work := watchWork(t, s)
	again := m
	again.Payload = raw(`{"text":"brief me again"}`)
	seq2, stored, err := s.InsertMessage(ctx, again, T0().Add(time.Minute))
	require.NoError(t, err)
	assert.False(t, stored, "the repeat stores nothing")
	assert.Equal(t, seq, seq2, "the stored message's seq")
	assertQuiet(t, s, work)
	due, err := s.PeekDue(ctx, one.ID, T0().Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, due, 1, "one message")
	assert.JSONEq(t, `{"text":"brief me"}`, string(due[0].Payload), "the first one, unchanged")

	elsewhere := m
	elsewhere.SessionID, elsewhere.ToAgent = s2ID, other.ID
	seq3, stored, err := s.InsertMessage(ctx, elsewhere, T0())
	require.NoError(t, err)
	assert.True(t, stored, "another session's message is stored")
	assert.NotEqual(t, seq, seq3, "another session's message")
}

// testInsertStoresOnceUnderARace: many callers insert one message id at once
// (a client's retry racing a first attempt still in flight). The insert is
// one write's answer, so exactly one of them stored the message and every
// one of them answers its seq. A barrier, closed once every caller is
// ready, starts them together; nothing waits on the clock.
func testInsertStoresOnceUnderARace(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	m := userMsg(f, one, "once", T0())
	const callers = 8
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	seqs := make([]int64, callers)
	stored := make([]bool, callers)
	errs := make([]error, callers)
	ready.Add(callers)
	done.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			seqs[i], stored[i], errs[i] = s.InsertMessage(ctx, m, T0())
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
	won := 0
	for i := range seqs {
		require.NoError(t, errs[i])
		if stored[i] {
			won++
		}
		assert.Equal(t, seqs[0], seqs[i], "every caller answers the one seq")
	}
	assert.Equal(t, 1, won, "exactly one insert stored the message")
	due, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Len(t, due, 1, "one message")
}

// testInsertForAClosedActor: a message for a closed actor is refused in
// the insert's own write (a closed actor is never claimed, so a stored one
// would be accepted and never consumed), and stores nothing: no row and
// no position (so no work notice). A closing actor refuses one too
// (testInsertForAClosingActor).
func testInsertForAClosedActor(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	closeByTerminate(t, s, one, T0().Add(time.Second))
	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	require.Equal(t, domain.AgentClosed, a.Status)
	before, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)

	at := T0().Add(2 * time.Second)
	_, _, err = s.InsertMessage(ctx, userMsg(f, one, "too late", at), at)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeAgentClosed), "%v", err)
	assert.False(t, domain.As(err).Retryable, "a closed actor stays closed")

	after, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, len(before), len(after), "the refused insert took no position")
	due, err := s.PeekDue(ctx, one.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, due, "nothing is due for the closed actor")

	// the other actor of the session still takes a message
	_, _, err = s.InsertMessage(ctx, userMsg(f, f.two, "hello", at), at)
	require.NoError(t, err)
}

func testClaimAgent(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)

	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	assert.EqualValues(t, 1, c.Agent.Epoch)
	assert.Equal(t, nodeA, c.Agent.LeaseHolder)
	require.NotNil(t, c.Agent.LeaseExpiresAt)
	assert.Equal(t, T0().Add(ttl), *c.Agent.LeaseExpiresAt)
	assert.Equal(t, domain.AgentInitializing, c.Agent.Status)
	require.Len(t, c.Due, 1)
	assert.Equal(t, domain.KindBoot, c.Due[0].Kind)
	assert.Empty(t, c.Resume)

	_, ok, err = s.ClaimAgent(ctx, f.one.ID, nodeB, ttl, T0().Add(10*time.Second))
	require.NoError(t, err)
	assert.False(t, ok, "live lease held by another node")

	c2, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0().Add(10*time.Second))
	require.NoError(t, err)
	assert.True(t, ok, "the holder may re-claim (self-steal), bumping the epoch")
	assert.EqualValues(t, 2, c2.Agent.Epoch)

	_, _, err = s.ClaimAgent(ctx, "ghost", nodeA, ttl, T0())
	assert.True(t, domain.HasCode(err, "not_found.agent"))
}

func testClaimSteal(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	evict := watchEvict(t, s)

	_, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)

	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeB, ttl, T0().Add(ttl))
	require.NoError(t, err)
	require.True(t, ok, "lease expired exactly at now is free")
	assert.EqualValues(t, 2, c.Agent.Epoch)
	assert.Equal(t, nodeB, c.Agent.LeaseHolder)

	ev := collect(t, evict, 1)
	assert.Equal(t, domain.EvictNotice{AgentID: f.one.ID, NewEpoch: 2}, ev[0])
}

func testClaimDue(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())

	// one: due message; two: only a future timer.
	_, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("wake"), SessionID: s1ID, ToAgent: two.ID, FromAgent: two.ID,
		Kind: domain.KindWake, Payload: raw(`{}`), DeliverAt: T0().Add(time.Minute), CreatedAt: T0()}, T0())
	require.NoError(t, err)

	claims, err := s.ClaimDue(ctx, nodeA, ttl, 10, T0())
	require.NoError(t, err)
	require.Len(t, claims, 1)
	assert.Equal(t, one.ID, claims[0].Agent.ID)
	assert.EqualValues(t, 2, claims[0].Agent.Epoch)
	require.Len(t, claims[0].Due, 1)

	claims, err = s.ClaimDue(ctx, nodeB, ttl, 10, T0())
	require.NoError(t, err)
	assert.Empty(t, claims, "one is leased, two has nothing due")
	finish := func(c domain.Claim, now time.Time) {
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: c.Agent.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true}}, now))
		require.NoError(t, s.ReleaseLease(ctx, c.Agent.ID, c.Agent.Epoch))
	}
	finish(claims0(t, s, one.ID), T0())

	claims, err = s.ClaimDue(ctx, nodeB, ttl, 10, T0().Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, claims, 1)
	assert.Equal(t, two.ID, claims[0].Agent.ID, "timer fired: two is claimable")
	assert.Equal(t, domain.KindWake, claims[0].Due[0].Kind)
	finish(claims[0], T0().Add(time.Minute))

	// limit is respected
	createForest(t, s, s2ID)
	claims, err = s.ClaimDue(ctx, nodeA, ttl, 1, T0().Add(2*time.Minute))
	require.NoError(t, err)
	require.Len(t, claims, 1, "s2 has two initializing roots with due boots; limit 1")
	assert.Equal(t, s2ID, claims[0].Agent.SessionID)
}

// testUnparkClaims: an unpark message claims a parked agent the way a
// terminate does (tasks 28c), with whatever else is due in the batch; the
// unpark turn's commit moves it back to running and records the unpark,
// after which what is due claims it as usual.
func testUnparkClaims(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	a := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentParked, Done: true, Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: raw(`{"error":"429","reason":"model_unavailable","step":1,"retry_exhausted":true}`)})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))

	_, _, err = s.InsertMessage(ctx, userMsg(f, f.one, "hello again", T0()), T0())
	require.NoError(t, err)
	claims, err := s.ClaimDue(ctx, nodeA, ttl, 10, T0())
	require.NoError(t, err)
	assert.Empty(t, claims, "a user message alone does not claim it")

	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("u"), SessionID: s1ID, ToAgent: a.ID,
		Kind: domain.KindUnpark, Payload: raw(`{"by":"operator"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err)
	claims, err = s.ClaimDue(ctx, nodeA, ttl, 10, T0())
	require.NoError(t, err)
	require.Len(t, claims, 1, "a due unpark claims a parked agent")
	assert.Equal(t, a.ID, claims[0].Agent.ID)
	require.Len(t, claims[0].Due, 2, "with the whole due batch")
	var unpark []int64
	for _, m := range claims[0].Due {
		if m.Kind == domain.KindUnpark {
			unpark = append(unpark, m.Seq)
		}
	}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: claims[0].Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: unpark, Status: domain.AgentRunning, Done: true, Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventUnpark, Payload: raw(`{"by":"operator","reason":"model_unavailable"}`)})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, a.ID, claims[0].Agent.Epoch))
	got, err := s.GetAgent(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, got.Status)
	claims, err = s.ClaimDue(ctx, nodeA, ttl, 10, T0())
	require.NoError(t, err)
	require.Len(t, claims, 1, "running again: the waiting message claims it")
	require.Len(t, claims[0].Due, 1)
	assert.Equal(t, domain.KindUserMsg, claims[0].Due[0].Kind)
}

// A parked agent (status parked, set by the park's final step in the same
// commit as its park event) is not claimable (model.md §7.2): ClaimDue
// passes over it whatever is due, until a terminate is due (or it is
// closing), which claims it to close. Without this the poll would claim and
// hand back a parked agent with a stuck message on every tick, and the
// oldest stuck messages would take the poll's slots ahead of real work.
func testClaimDueSkipsParked(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	parkIt := func(a domain.Agent) {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentParked, Done: true, Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: raw(`{"error":"boom","reason":"crash","step":1}`)})}}}, T0()))
		require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
	}
	parkIt(f.one) // its boot turn parks: initializing -> parked
	bootAgent(t, s, f.two, T0())
	parkIt(f.two) // running -> parked
	for _, a := range []domain.Agent{f.one, f.two} {
		got, err := s.GetAgent(ctx, a.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.AgentParked, got.Status, "the park sets the status")
		assert.JSONEq(t, `{}`, string(got.State), "and nothing in the state")
	}

	_, _, err := s.InsertMessage(ctx, userMsg(f, f.one, "hi", T0()), T0())
	require.NoError(t, err)
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("ev"), SessionID: s1ID, ToAgent: f.two.ID, FromAgent: f.two.ID,
		Kind: domain.KindWake, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err)
	claims, err := s.ClaimDue(ctx, nodeA, ttl, 10, T0())
	require.NoError(t, err)
	assert.Empty(t, claims, "a parked agent is not claimed by what is due to it")

	// two terminates itself (a terminate message, status still parked).
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("t"), SessionID: s1ID, ToAgent: f.two.ID, FromAgent: f.two.ID,
		Kind: domain.KindTerminate, Payload: raw(`{"reason":"resolved"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err)
	claims, err = s.ClaimDue(ctx, nodeA, ttl, 10, T0())
	require.NoError(t, err)
	require.Len(t, claims, 1, "a due terminate claims a parked agent")
	assert.Equal(t, f.two.ID, claims[0].Agent.ID)
	assert.Equal(t, domain.AgentParked, claims[0].Agent.Status, "parked until its close commits")
	// the close turn: parked -> closing -> closed
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.two.ID, Epoch: claims[0].Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosing}}, T0()))
	due, err := s.PeekDue(ctx, f.two.ID, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.two.ID, Epoch: claims[0].Agent.Epoch, Step: 2, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(due), Status: domain.AgentClosed, Done: true}}, T0()))
	got, err := s.GetAgent(ctx, f.two.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, got.Status)

	// one is terminated from outside: closing, with a terminate due.
	n, err := s.TerminateSubtree(ctx, f.one.ID, T0())
	require.NoError(t, err)
	assert.Equal(t, 1, n, "a terminate reaches a parked agent")
	got, err = s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, got.Status)
	claims, err = s.ClaimDue(ctx, nodeB, ttl, 10, T0())
	require.NoError(t, err)
	require.Len(t, claims, 1)
	assert.Equal(t, f.one.ID, claims[0].Agent.ID)
	assert.Len(t, claims[0].Due, 2, "the claim carries the whole due batch: the held message and the terminate")
}

// A terminate overtakes a status a turn that began before it commits: a
// start (a boot turn's initializing -> running) or an unpark (parked ->
// running) landing on an agent a terminate moved to closing meanwhile
// leaves it closing, as a park does (testParkIsAStatus). The commit stands
// with the rest of what it carries, and the terminate is still due: the
// next claim's close turn runs. Before, the start was refused as closing
// -> running, which crashed a child's boot turn a session terminate
// overtook (the resumed turn then ran the close).
func testATerminateOvertakesAStatus(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)

	// a start
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	_, err = s.TerminateSubtree(ctx, f.one.ID, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentRunning, Done: true}}, T0()), "a start the terminate overtook commits")
	got, err := s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, got.Status, "closing absorbs the start")
	due, err := s.PeekDue(ctx, f.one.ID, T0())
	require.NoError(t, err)
	require.Len(t, due, 1, "the terminate is still due")
	assert.Equal(t, domain.KindTerminate, due[0].Kind)
	c, ok, err = s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0().Add(time.Second))
	require.NoError(t, err)
	require.True(t, ok, "the terminate claims it")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, T0().Add(time.Second)))
	got, err = s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, got.Status)

	// an unpark
	two := bootAgent(t, s, f.two, T0())
	c, _, err = s.ClaimAgent(ctx, two.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentParked, Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, two.ID, c.Agent.Epoch))
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("unpark"), SessionID: s1ID, ToAgent: two.ID, Kind: domain.KindUnpark,
		Payload: raw(`{"by":"operator"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err)
	c, ok, err = s.ClaimAgent(ctx, two.ID, nodeA, ttl, T0().Add(time.Second))
	require.NoError(t, err)
	require.True(t, ok)
	_, err = s.TerminateSubtree(ctx, two.ID, T0().Add(time.Second))
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentRunning, Done: true}}, T0().Add(time.Second)), "an unpark the terminate overtook commits")
	got, err = s.GetAgent(ctx, two.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, got.Status, "closing absorbs the unpark")
	due, err = s.PeekDue(ctx, two.ID, T0().Add(time.Second))
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, domain.KindTerminate, due[0].Kind, "the terminate is still due")
}

// A closing agent's spawn is born closing: a turn a terminate overtook may
// still spawn, and the terminate reaches the child too (its boot and its
// own terminate due), so the subtree, and a terminated session, close.
// Before, the child was born initializing under a closing parent and kept
// its session open.
func testASpawnByAClosingAgentIsBornClosing(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	_, err = s.TerminateSession(ctx, s1ID, T0())
	require.NoError(t, err)
	child := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Done: true,
		Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: child.ID, FromAgent: one.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})}}}, T0()))
	got, err := s.GetAgent(ctx, child.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, got.Status, "born closing")
	due, err := s.PeekDue(ctx, child.ID, T0())
	require.NoError(t, err)
	var kinds []domain.MessageKind
	for _, m := range due {
		kinds = append(kinds, m.Kind)
	}
	assert.Equal(t, []domain.MessageKind{domain.KindBoot, domain.KindTerminate}, kinds, "its boot, then its terminate")

	// every actor's close turn closes it, and the session with the last
	for _, a := range []string{child.ID, one.ID, f.two.ID} {
		c, ok, err := s.ClaimAgent(ctx, a, nodeA, ttl, T0().Add(time.Second))
		require.NoError(t, err)
		require.True(t, ok, "%s is claimed to close", a)
		require.Equal(t, domain.AgentClosing, c.Agent.Status)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, T0().Add(time.Second)))
	}
	ses, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, ses.Status)
}

// parked is a status like any other: a commit may leave it only to close
// or to run again (an unpark), the session terminate and the lifetime sweep
// reach it, and a park
// that lands on an agent a terminate already moved to closing leaves it
// closing (the terminate wins: the close turn still runs).
func testParkIsAStatus(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())

	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentParked, Done: true}}, T0()))
	// a parked agent is claimed only to close or to come back: an unpark
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("unpark"), SessionID: s1ID, ToAgent: one.ID, Kind: domain.KindUnpark,
		Payload: raw(`{"by":"operator"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(time.Second))
	require.NoError(t, err)
	require.True(t, ok)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true}}, T0().Add(time.Second))
	assert.True(t, domain.HasCode(err, domain.CodeInvalidTransition), "parked -> closed skips the close turn: %v", err)
	// contract change (tasks 28c): parked -> running is the unpark turn's commit
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentRunning, Done: true}}, T0().Add(time.Second)), "parked -> running: an unpark")
	got, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, got.Status)
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	// and parked again, for the sweep below
	c, _, err = s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(2*time.Second))
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentParked, Done: true}}, T0().Add(2*time.Second)))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	// a park after a terminate: the agent stays closing
	c, _, err = s.ClaimAgent(ctx, two.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	_, err = s.TerminateSubtree(ctx, two.ID, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentParked, Done: true}}, T0()))
	got, err = s.GetAgent(ctx, two.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, got.Status, "closing absorbs a park")
	require.NoError(t, s.ReleaseLease(ctx, two.ID, c.Agent.Epoch))

	// the sweep reaches a parked agent past its lifetime
	res, err := s.Sweep(ctx, T0().Add(7*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 1, res.Terminated, "the parked root is swept (two is already closing)")
	got, err = s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, got.Status)

	// a session terminate reaches a parked root
	g := createForest(t, s, s2ID)
	c, _, err = s.ClaimAgent(ctx, g.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: g.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentParked, Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, g.one.ID, c.Agent.Epoch))
	n, err := s.TerminateSession(ctx, s2ID, T0())
	require.NoError(t, err)
	assert.Equal(t, 2, n, "both roots, the parked one too")
	got, err = s.GetAgent(ctx, g.one.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, got.Status)
}

// A retry is a wake (model.md §7.2 retry_wake): the provider park's final
// step stages a self-addressed, future-dated wake and leaves the batch
// unprocessed; the agent stays running and its state carries nothing. The
// wake is an ordinary message: pending in the inbox until due, claimed with
// the batch once it is.
func testRetryWakeIsAMessage(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	due := T0().Add(time.Minute)
	payload := raw(`{"kind":"retry","attempt":1,"reason":"crash","backoff":"1m0s","error":"503"}`)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.MessageSend(domain.Message{ID: id("retry"), SessionID: s1ID, ToAgent: one.ID, FromAgent: one.ID, Kind: domain.KindWake,
		Payload: payload, DeliverAt: due, CreatedAt: T0()}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: raw(`{"error":"503","reason":"crash","step":1,"retry_attempt":1,"retry_at":"` + due.Format(time.RFC3339) + `"}`)})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	got, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, got.Status, "between attempts, not parked")
	assert.JSONEq(t, `{}`, string(got.State), "nothing in the state")
	now, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Equal(t, []int64{seq}, seqs(now), "the batch is still due; the wake is not")
	inbox, err := s.PeekDue(ctx, one.ID, T0().Add(24*time.Hour))
	require.NoError(t, err)
	pr, ok := domain.PendingRetryOf(inbox)
	require.True(t, ok, "the retry is a pending wake")
	assert.Equal(t, domain.PendingRetry{Attempt: 1, Reason: "crash", Error: "503", DueAt: due}, pr)
	assert.True(t, domain.RetryHolds(inbox, T0()), "and it holds the agent until due")
	assert.False(t, domain.RetryHolds(inbox, due))

	claims, err := s.ClaimDue(ctx, nodeA, ttl, 10, due)
	require.NoError(t, err)
	var mine *domain.Claim
	for i := range claims {
		if claims[i].Agent.ID == one.ID {
			mine = &claims[i]
		}
	}
	require.NotNil(t, mine)
	require.Len(t, mine.Due, 2, "the wake re-delivers the batch")
	_, isRetry := domain.IsRetryWake(mine.Due[1])
	assert.True(t, isRetry)
}

func testLeases(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	cOne, _, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	_, _, err = s.ClaimAgent(ctx, f.two.ID, nodeB, ttl, T0())
	require.NoError(t, err)

	renewed, err := s.RenewLeases(ctx, nodeA, []string{f.one.ID, f.two.ID, "ghost"}, ttl, T0().Add(10*time.Second))
	require.NoError(t, err)
	assert.Equal(t, []string{f.one.ID}, renewed, "only leases this node holds renew; the diff is the zombie list")
	a, err := s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Equal(t, T0().Add(40*time.Second), *a.LeaseExpiresAt)

	renewed, err = s.RenewLeases(ctx, nodeA, []string{f.one.ID}, ttl, T0().Add(2*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, []string{f.one.ID}, renewed, "expired but unstolen lease renews")

	assert.True(t, domain.HasCode(s.ReleaseLease(ctx, f.one.ID, cOne.Agent.Epoch+1), domain.CodeStaleEpoch))
	require.NoError(t, s.ReleaseLease(ctx, f.one.ID, cOne.Agent.Epoch))
	a, err = s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Empty(t, a.LeaseHolder)
	assert.Nil(t, a.LeaseExpiresAt)
	assert.EqualValues(t, 1, a.Epoch, "release does not bump the epoch")

	renewed, err = s.RenewLeases(ctx, nodeA, []string{f.one.ID}, ttl, T0().Add(3*time.Minute))
	require.NoError(t, err)
	assert.Empty(t, renewed, "released lease cannot be renewed")

	// each row is renewed on its own (Postgres commits after every row, so a
	// call that fails after k rows has renewed those k): the ids come back in
	// the order given, an id that is not renewable between two that are does
	// not hold either back, and no id's lease moves for another's
	at := T0().Add(4 * time.Minute)
	_, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	_, ok, err = s.ClaimAgent(ctx, f.two.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	later := at.Add(10 * time.Second)
	renewed, err = s.RenewLeases(ctx, nodeA, []string{f.two.ID, "ghost", f.one.ID}, ttl, later)
	require.NoError(t, err)
	assert.Equal(t, []string{f.two.ID, f.one.ID}, renewed, "in the order given, a row that is not renewable skipped on its own")
	for _, id := range []string{f.one.ID, f.two.ID} {
		a, err = s.GetAgent(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, later.Add(ttl), *a.LeaseExpiresAt, id)
	}
}

func testCommitStep(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	now := T0().Add(time.Minute)
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "find X", now), now)
	require.NoError(t, err)

	work := watchWork(t, s)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []int64{seq}, seqs(c.Due))

	child := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: now.Add(10 * time.Minute), CreatedAt: now}
	childBoot := domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: child.ID, FromAgent: one.ID, Kind: domain.KindBoot,
		Payload: raw(`{"task":"find X"}`), DeliverAt: now, CreatedAt: now}
	wake := domain.Message{ID: id("wake"), SessionID: s1ID, ToAgent: one.ID, FromAgent: one.ID, Kind: domain.KindWake,
		Payload: raw(`{"kind":"join-timeout"}`), DeliverAt: now.Add(2 * time.Minute), CreatedAt: now}
	// step 1: spawn, not final
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[{"role":"assistant","tool_calls":[{"name":"spawn"}]}]`), Consumed: []int64{seq}, State: raw(`{"turns":1}`), Send: []domain.Send{domain.SpawnSend(child, childBoot), domain.MessageSend(wake)}}}, now))

	n := collect(t, work, 1)
	assert.Equal(t, domain.WorkNotice{AgentID: child.ID, SessionID: s1ID, NodeHint: nodeA}, n[0], "spawn notifies with a node hint")
	assertQuiet(t, s, work)

	got, err := s.GetAgent(ctx, child.ID)
	require.NoError(t, err)
	assert.Equal(t, one.ID, got.ParentID)
	assert.Equal(t, "/"+one.ID+"/"+child.ID, got.Path, "children extend the parent's path")
	assert.Equal(t, domain.AgentInitializing, got.Status)
	childDue, err := s.PeekDue(ctx, child.ID, now)
	require.NoError(t, err)
	require.Len(t, childDue, 1)
	assert.JSONEq(t, `{"task":"find X"}`, string(childDue[0].Payload))

	due, err := s.PeekDue(ctx, one.ID, now)
	require.NoError(t, err)
	assert.Empty(t, due, "processed message is gone; wake is not due yet")
	due, err = s.PeekDue(ctx, one.ID, now.Add(2*time.Minute))
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, domain.KindWake, due[0].Kind)

	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"turns":1}`, string(a.State))
	assert.Equal(t, 1, a.TurnCount, "boot counted; this turn not yet final")
	assert.Equal(t, nodeA, a.LeaseHolder, "lease survives a non-final step")

	// step 2: final with outbox; state unchanged
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA, Out: domain.Step{Recorded: raw(`[{"role":"assistant","text":"working on it"}]`), Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(`{"text":"working on it"}`), TraceContext: "00-1-2-01"})}, Done: true}}, now.Add(time.Second)))

	a, err = s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"turns":1}`, string(a.State), "nil state means unchanged")
	assert.Equal(t, 2, a.TurnCount)
	assert.Equal(t, now.Add(time.Second), *a.LastTurnAt)
	assert.Equal(t, nodeA, a.LeaseHolder, "final step does not release the lease; residency is the node's call")

	steps, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, steps, 2)
	assert.Equal(t, []int64{seq}, steps[0].Processed)
	assert.False(t, steps[0].Final)
	assert.True(t, steps[1].Final)
	assert.JSONEq(t, `[{"role":"assistant","text":"working on it"}]`, string(steps[1].Entries))

	ob, err := s.StreamBacklog(ctx, domain.StreamQuery{OlderThan: now.Add(time.Hour)})
	require.NoError(t, err)
	require.Len(t, ob, 1)
	assert.Equal(t, "reply", ob[0].Kind)
	assert.Equal(t, one.ID, ob[0].Stream)
	assert.Equal(t, "00-1-2-01", ob[0].TraceContext)
	assert.Greater(t, ob[0].Pos, seq, "outbox positions come from the same ledger sequence as message seqs")
}

func kinds(ms []domain.Message) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, string(m.Kind))
	}
	return out
}

func testCommitFence(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())

	cA, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	// node A stalls; node B steals after expiry
	cB, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, T0().Add(ttl))
	require.NoError(t, err)
	require.True(t, ok)
	require.Greater(t, cB.Agent.Epoch, cA.Agent.Epoch)

	work := watchWork(t, s)
	zombie := domain.StepCommit{AgentID: one.ID, Epoch: cA.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), State: raw(`{"zombie":true}`), Done: true, Send: []domain.Send{domain.SpawnSend(domain.Agent{ID: id("zchild"), SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:x:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}, domain.Message{ID: id("zboot"), SessionID: s1ID, ToAgent: "zchild", Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}), domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: cA.Agent.Epoch, Kind: "reply", Payload: raw(`{}`)})}}}
	err = s.CommitStep(ctx, zombie, T0().Add(ttl+time.Second))
	assert.True(t, domain.HasCode(err, domain.CodeStaleEpoch), "got %v", err)
	assert.True(t, domain.IsRetryable(err))

	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(a.State), "nothing written")
	agents, err := s.ListAgents(ctx, s1ID)
	require.NoError(t, err)
	assert.Len(t, agents, 2, "no zombie child")
	ob, err := s.StreamBacklog(ctx, domain.StreamQuery{})
	require.NoError(t, err)
	assert.Empty(t, ob, "no zombie outbox")
	assertQuiet(t, s, work)

	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cB.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[]`), State: raw(`{"winner":"b"}`), Done: true}}, T0().Add(ttl+2*time.Second)))
	a, err = s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"winner":"b"}`, string(a.State))
}

// A call made under a context that is already done does nothing and says
// the store was unavailable (retryable), whatever else the call would have
// hit: a cancelled caller learns nothing about fences or rows. The runtime
// relies on this to tell "the store refused" from "we gave up" (the evicted
// and shutdown turns, model.md §8).
func testCancelledContext(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)

	dead, cancel := context.WithCancel(ctx)
	cancel()
	unavailable := func(what string, err error) {
		t.Helper()
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: got %v", what, err)
		assert.True(t, domain.IsRetryable(err), "%s: retryable", what)
	}

	work := watchWork(t, s)
	commit := domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), State: raw(`{"landed":true}`), Consumed: []int64{seq}, Done: true}}
	unavailable("CommitStep", s.CommitStep(dead, commit, T0().Add(time.Second)))
	stale := commit
	stale.Epoch = c.Agent.Epoch - 1
	unavailable("CommitStep at a stale epoch", s.CommitStep(dead, stale, T0().Add(time.Second)))
	_, _, err = s.InsertMessage(dead, userMsg(f, one, "late", T0()), T0())
	unavailable("InsertMessage", err)
	_, _, err = s.ClaimAgent(dead, f.two.ID, nodeB, ttl, T0())
	unavailable("ClaimAgent", err)
	_, err = s.ClaimDue(dead, nodeB, ttl, 10, T0())
	unavailable("ClaimDue", err)
	_, err = s.RenewLeases(dead, nodeA, []string{one.ID}, ttl, T0())
	unavailable("RenewLeases", err)
	unavailable("ReleaseLease", s.ReleaseLease(dead, one.ID, c.Agent.Epoch))
	assertQuiet(t, s, work)

	steps, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	assert.Empty(t, steps, "nothing committed")
	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(a.State), "state untouched")
	assert.Equal(t, nodeA, a.LeaseHolder, "the lease is still held")
	assert.Equal(t, c.Agent.Epoch, a.Epoch)
	due, err := s.PeekDue(ctx, one.ID, T0().Add(time.Second))
	require.NoError(t, err)
	assert.Equal(t, []int64{seq}, seqs(due), "the message is still due; no late one was inserted")
	two, err := s.GetAgent(ctx, f.two.ID)
	require.NoError(t, err)
	assert.Empty(t, two.LeaseHolder, "the cancelled claim took nothing")

	// The same commit under a live context lands.
	require.NoError(t, s.CommitStep(ctx, commit, T0().Add(time.Second)))
	a, err = s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"landed":true}`, string(a.State))
}

func testCommitOrdering(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	e := c.Agent.Epoch

	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: e, Step: 2, Out: domain.Step{Recorded: raw(`[]`)}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeStepOrder), "first step must be 1: %v", err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: e, Step: 1, Out: domain.Step{Recorded: raw(`[]`)}}, T0()))
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: e, Step: 1, Out: domain.Step{Recorded: raw(`[]`)}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeStepOrder), "duplicate step: %v", err)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: e, Step: 3, Out: domain.Step{Recorded: raw(`[]`)}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeStepOrder), "skipped step: %v", err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: e, Step: 2, Out: domain.Step{Recorded: raw(`[]`), Done: true}}, T0()))
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: e, Step: 3, Out: domain.Step{Recorded: raw(`[]`)}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeTurnFinal), "no steps after final: %v", err)
}

func testCommitTransitions(t *testing.T, s StepsStore) {
	ctx := context.Background()
	work := watchWork(t, s)
	f := createForest(t, s, s1ID)
	collect(t, work, 2) // boots

	c, _, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeInvalidTransition), "initializing -> closed: %v", err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentRunning, Done: true}}, T0()))

	// running -> closing by self-terminate: a terminate message appears and notifies
	c, _, err = s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0().Add(time.Second))
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosing, Done: true}}, T0().Add(time.Second)))
	n := awaitWork(t, work, f.one.ID)
	assert.Equal(t, f.one.ID, n[0].AgentID)
	due, err := s.PeekDue(ctx, f.one.ID, T0().Add(time.Second))
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, domain.KindTerminate, due[0].Kind)

	// closing -> initializing is not allowed; closing absorbs a running (a
	// start or an unpark a terminate overtook: testATerminateOvertakesAStatus)
	c, _, err = s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0().Add(2*time.Second))
	require.NoError(t, err)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentInitializing}}, T0().Add(2*time.Second))
	assert.True(t, domain.HasCode(err, domain.CodeInvalidTransition))

	// closing -> closed: lease cleared, remaining inbox processed, closed_at
	// set; a closing actor takes nothing more (testInsertForAClosingActor)
	_, _, err = s.InsertMessage(ctx, userMsg(f, f.one, "too late", T0().Add(2*time.Second)), T0().Add(2*time.Second))
	require.True(t, domain.HasCode(err, domain.CodeAgentClosed), "%v", err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(due), Status: domain.AgentClosed, Done: true}}, T0().Add(3*time.Second)))
	a, err := s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, a.Status)
	assert.Empty(t, a.LeaseHolder)
	assert.Equal(t, T0().Add(3*time.Second), *a.ClosedAt)
	due, err = s.PeekDue(ctx, f.one.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, due, "closing commit marks every remaining inbox message processed")

	_, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.False(t, ok, "closed agents are never claimable")
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: a.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`)}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeAgentClosed))

	sess, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionRunning, sess.Status, "two is still alive")
}

// testInsertForAClosingActor (defect pass P6): a message for a closing actor
// is refused in the insert's own write, as for a closed one, under the same
// code with a detail saying closing (domain.ErrAgentClosing), and stores
// nothing: the close that follows consumes only what it was sent before.
// Read under the session's lock, so a terminate committing beside the
// insert has either landed (refused) or waits behind it (taken and read by
// the closing turn, or bounced at the close).
func testInsertForAClosingActor(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	_, err := s.TerminateSubtree(ctx, one.ID, T0().Add(time.Second))
	require.NoError(t, err)
	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	require.Equal(t, domain.AgentClosing, a.Status)
	before, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)

	at := T0().Add(2 * time.Second)
	_, _, err = s.InsertMessage(ctx, userMsg(f, one, "too late", at), at)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeAgentClosed), "%v", err)
	de := domain.As(err)
	assert.False(t, de.Retryable, "a closing actor only closes")
	require.Len(t, de.Details, 1)
	assert.Equal(t, domain.Detail{Field: "agent", Code: "closing", Message: "the actor is closing: its close takes nothing more", Value: one.ID}, de.Details[0])

	after, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, len(before), len(after), "the refused insert took no position")
	due, err := s.PeekDue(ctx, one.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, due, 1, "only the terminate is due")
	assert.Equal(t, domain.KindTerminate, due[0].Kind)
}

func testResume(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)

	cA, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cA.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[{"step":1}]`), Consumed: []int64{seq}}}, T0()))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cA.Agent.Epoch, Step: 2, Out: domain.Step{Recorded: raw(`[{"step":2}]`)}}, T0()))
	// crash: no final step; lease expires

	cB, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, T0().Add(ttl))
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, cB.Resume, 2, "unfinished previous turn is handed to the new claimant")
	assert.EqualValues(t, cA.Agent.Epoch, cB.Resume[0].Epoch)
	assert.JSONEq(t, `[{"step":2}]`, string(cB.Resume[1].Entries))
	assert.Empty(t, cB.Due, "message consumed by step 1 stays processed")

	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cB.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true}}, T0().Add(ttl)))
	cC, _, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, T0().Add(2*ttl))
	require.NoError(t, err)
	assert.Empty(t, cC.Resume, "a finished turn is not resumed")
}

// A turn that consumed its whole batch and then crashed has nothing due, yet
// it must be re-claimed once its lease expires so the unfinished turn resumes.
func testClaimDueUnfinished(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)

	cA, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cA.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}}}, T0()))
	// crash: no final step

	claims, err := s.ClaimDue(ctx, nodeB, ttl, 10, T0().Add(ttl/2))
	require.NoError(t, err)
	assert.Empty(t, claims, "lease still live: not claimable")

	claims, err = s.ClaimDue(ctx, nodeB, ttl, 10, T0().Add(ttl))
	require.NoError(t, err)
	require.Len(t, claims, 1, "expired lease with an unfinished turn is due work even with an empty inbox")
	assert.Equal(t, one.ID, claims[0].Agent.ID)
	assert.Len(t, claims[0].Resume, 1)
	assert.Empty(t, claims[0].Due)
	_ = two

	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: claims[0].Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true}}, T0().Add(ttl)))
	claims, err = s.ClaimDue(ctx, nodeB, ttl, 10, T0().Add(3*ttl))
	require.NoError(t, err)
	assert.Empty(t, claims, "finished turn with an empty inbox is not due work")
}

// ClaimDue's order (domain.Claims): unfinished turns first, then by the
// oldest due message (its seq), then by id. B's turn is unfinished and has
// a due message newer than A's; C1 and C2 have an unfinished turn and
// nothing due, so only their ids order them. A limit takes the head of
// that order, and what a call returns is in it.
func testClaimDueOrder(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f1 := createForest(t, s, s1ID)
	f2 := createForest(t, s, s2ID)
	a := bootAgent(t, s, f1.one, T0())
	b := bootAgent(t, s, f1.two, T0())
	c1 := bootAgent(t, s, f2.one, T0())
	c2 := bootAgent(t, s, f2.two, T0())
	_, _, err := s.InsertMessage(ctx, userMsg(f1, a, "oldest", T0()), T0())
	require.NoError(t, err)
	_, _, err = s.InsertMessage(ctx, userMsg(f1, b, "newer", T0()), T0())
	require.NoError(t, err)
	// an unfinished turn each (a step, not final, consuming nothing), then
	// the lease lapses
	for _, ag := range []domain.Agent{b, c1, c2} {
		c, ok, err := s.ClaimAgent(ctx, ag.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: ag.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`)}}, T0()))
	}
	unfinished := []string{c1.ID, c2.ID}
	sort.Strings(unfinished)
	ids := func(cs []domain.Claim) []string {
		out := make([]string, 0, len(cs))
		for _, c := range cs {
			out = append(out, c.Agent.ID)
		}
		return out
	}

	claims, err := s.ClaimDue(ctx, nodeB, ttl, 3, T0().Add(ttl))
	require.NoError(t, err)
	assert.Equal(t, append(unfinished, b.ID), ids(claims), "unfinished turns first (by id with nothing due), then by the oldest due message")
	claims, err = s.ClaimDue(ctx, nodeB, ttl, 10, T0().Add(ttl))
	require.NoError(t, err)
	assert.Equal(t, []string{a.ID}, ids(claims), "a finished turn with the oldest message comes after every unfinished one")
}

// The terminate the kernel writes an actor it closes is
// terminate-<actor>-<seq>, the seq its message took, in every store.
func testTerminateMessageID(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	// rows of other sessions first, so a count of messages is not the seq
	f2 := createForest(t, s, s2ID)
	bootAgent(t, s, f2.one, T0())
	_, _, err := s.InsertMessage(ctx, userMsg(f2, f2.one, "elsewhere", T0()), T0())
	require.NoError(t, err)
	_, err = s.TerminateSubtree(ctx, one.ID, T0().Add(time.Minute))
	require.NoError(t, err)
	due, err := s.PeekDue(ctx, one.ID, T0().Add(time.Minute))
	require.NoError(t, err)
	var found bool
	for _, m := range due {
		if m.Kind == domain.KindTerminate {
			assert.Equal(t, fmt.Sprintf("terminate-%s-%d", one.ID, m.Seq), m.ID)
			found = true
		}
	}
	assert.True(t, found, "the terminate is due")
}

func testTerminateSubtree(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	child := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:r:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	grandchild := domain.Agent{ID: id("gc"), SessionID: s1ID, ParentID: child.ID, DefinitionURN: "care:r:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("b"), SessionID: s1ID, ToAgent: child.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})}}}, T0()))
	cc, _, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: cc.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(cc.Due), Status: domain.AgentRunning, Done: true, Send: []domain.Send{domain.SpawnSend(grandchild, domain.Message{ID: id("b"), SessionID: s1ID, ToAgent: grandchild.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})}}}, T0()))

	work := watchWork(t, s)
	n, err := s.TerminateSubtree(ctx, child.ID, T0().Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 2, n, "child and grandchild")
	notices := collect(t, work, 2)
	assert.Equal(t, map[string]bool{child.ID: true, grandchild.ID: true}, agentIDs(notices))

	for _, id := range []string{child.ID, grandchild.ID} {
		a, err := s.GetAgent(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, domain.AgentClosing, a.Status)
		due, err := s.PeekDue(ctx, id, T0().Add(time.Minute))
		require.NoError(t, err)
		require.NotEmpty(t, due)
		assert.Equal(t, domain.KindTerminate, due[len(due)-1].Kind)
	}
	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, a.Status, "parent untouched")

	n, err = s.TerminateSubtree(ctx, child.ID, T0().Add(2*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 0, n, "idempotent: already closing")
	assertQuiet(t, s, work)
}

// A step commits its own subtree terminations and label changes with the
// rest of its effects: all applied, or none.
func testCommitEffects(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	child := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:r:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	grandchild := domain.Agent{ID: id("gc"), SessionID: s1ID, ParentID: child.ID, DefinitionURN: "care:r:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("b"), SessionID: s1ID, ToAgent: child.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})}}}, T0()))
	cc, _, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: cc.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(cc.Due), Status: domain.AgentRunning, Done: true, Send: []domain.Send{domain.SpawnSend(grandchild, domain.Message{ID: id("b"), SessionID: s1ID, ToAgent: grandchild.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	// Another root's subtree is not this agent's to terminate: it holds no
	// such address, so the commit is refused whole, and its label change is
	// not applied either. (A terminate to oneself is an ordinary message:
	// StepTerminateBySend.)
	c, _, err = s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(time.Minute))
	require.NoError(t, err)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.TerminateSend(two.ID)}, Labels: map[string]string{"sale_captured": "true"}}}, T0().Add(time.Minute))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), err.Error())
	ses, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Empty(t, ses.Labels["sale_captured"])
	a, err := s.GetAgent(ctx, two.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, a.Status)

	// The child's subtree is: both close top-down with a terminate each,
	// the labels land on the session, all in the one commit.
	work := watchWork(t, s)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.TerminateSend(child.ID)}, Labels: map[string]string{"sale_captured": "true", "channel": "sms"}}}, T0().Add(time.Minute)))
	notices := collect(t, work, 2)
	assert.Equal(t, map[string]bool{child.ID: true, grandchild.ID: true}, agentIDs(notices))
	for _, id := range []string{child.ID, grandchild.ID} {
		a, err := s.GetAgent(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, domain.AgentClosing, a.Status)
		due, err := s.PeekDue(ctx, id, T0().Add(time.Minute))
		require.NoError(t, err)
		require.NotEmpty(t, due)
		assert.Equal(t, domain.KindTerminate, due[len(due)-1].Kind)
	}
	a, err = s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, a.Status, "the parent goes on")
	ses, err = s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, "true", ses.Labels["sale_captured"])
	assert.Equal(t, "sms", ses.Labels["channel"])
	assert.Equal(t, "abc", ses.Labels["correlation_id"], "other labels are kept")

	// Terminating an already closing subtree is idempotent, and labels
	// overwrite.
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	c, _, err = s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(2*time.Minute))
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.TerminateSend(child.ID)}, Labels: map[string]string{"channel": "voice"}}}, T0().Add(2*time.Minute)))
	assertQuiet(t, s, work)
	ses, err = s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, "voice", ses.Labels["channel"])
	assert.Equal(t, "true", ses.Labels["sale_captured"])
}

// A step's meter is stored on the step row with the kernel's steps
// counter, and summed into the agent's and the session's rows in the same
// commit; the session's sums are the sum over every step of every agent
// (§10.5). What the loop's items record (the digest, the calls) rides on
// the entries, which the kernel stores as given.
func testCommitCost(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	priced := func(micros int64) domain.Cost {
		return domain.Cost{Priced: true, Total: micros, Source: domain.CostFromSheet, SheetVersion: "v1"}
	}
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	first := domain.ModelMeter(domain.Usage{Input: 100, Output: 20}, priced(1500)).
		Plus(domain.ToolMeter(priced(250))).
		Plus(domain.ModelMeter(domain.Usage{Input: 10}, domain.Unpriced()))
	digest := &domain.StepDigest{ContextHash: "abc", ToolsHash: "def", Items: domain.DigestItems{History: 3, Pending: 1, Total: 4}, Chars: 120, Tools: []string{"dns.lookup"}, Candidates: []string{"claude-x", "gpt-y"}, Notes: true, Withheld: 2}
	// the digest and the call's accounting ride on the response's item
	// (domain.DigestOf, domain.CallsOf): the step stores none of its own
	usage, cost := domain.Usage{Input: 100, Output: 20}, priced(1500)
	recorded, err := json.Marshal([]domain.Item{{Type: domain.ItemMessage, Role: domain.RoleAssistant, Arbor: &domain.ItemMeta{Served: &domain.Served{Model: "claude-x"}, Usage: &usage, Cost: &cost, Exchange: "art_exchange1", Digest: digest}}})
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: recorded, Meter: first}}, T0()))
	second := domain.ModelMeter(domain.Usage{Input: 120, Output: 30}, priced(2000))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Out: domain.Step{Recorded: raw(`[]`), Done: true, Meter: second}}, T0()))

	steps, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, steps, 2)
	assert.Equal(t, digest, domain.DigestOf(steps[0].Entries), "the digest round-trips with the step's entries")
	assert.Nil(t, domain.DigestOf(steps[1].Entries))
	calls := domain.CallsOf(steps[0].Entries)
	require.Len(t, calls, 1)
	assert.Equal(t, domain.CostCall{Kind: domain.CostKindLLM, Name: "claude-x", Usage: &usage, Cost: cost, Exchange: "art_exchange1"}, calls[0], "the call round-trips with the entries")
	assert.Equal(t, first.Plus(domain.Meter{domain.CounterSteps: 1}), steps[0].Meter, "the step's counters and the kernel's step")
	assert.EqualValues(t, 1500, steps[0].Meter.Get(domain.CounterModelMicros), "the unpriced call is counted and adds nothing")
	assert.EqualValues(t, 1, steps[0].Meter.Get(domain.CounterUnpricedCalls))
	assert.EqualValues(t, 250, steps[0].Meter.Get(domain.CounterToolMicros))
	assert.EqualValues(t, 2000, steps[1].Meter.Get(domain.CounterModelMicros))

	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 3750, a.Meter.Get(domain.CounterCostMicros), "the agent's own spend")
	assert.EqualValues(t, 3750, domain.Spent(a), "a root's subtree is its own here")

	// another agent spends into the same session; a step without calls adds only its step
	c2, _, err := s.ClaimAgent(ctx, two.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	third := domain.ModelMeter(domain.Usage{Input: 5, Output: 5}, priced(100)).
		Plus(domain.ModelMeter(domain.Usage{Input: 900, Output: 300}, domain.Unpriced())) // a local model nothing prices: adds nothing, counted as unpriced
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c2.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Meter: third}}, T0()))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c2.Agent.Epoch, Step: 2, Out: domain.Step{Recorded: raw(`[]`), Done: true}}, T0()))
	steps, err = s.LoadSteps(ctx, two.ID, c2.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, steps, 2)
	assert.Equal(t, domain.Meter{domain.CounterSteps: 1}, steps[1].Meter, "no calls: only the step")
	b, err := s.GetAgent(ctx, two.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 100, b.Meter.Get(domain.CounterCostMicros))

	ses, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	var sum domain.Meter
	for _, id := range []string{one.ID, two.ID} {
		ag, err := s.GetAgent(ctx, id)
		require.NoError(t, err)
		for epoch := ag.Epoch; epoch >= 1; epoch-- {
			steps, err := s.LoadSteps(ctx, id, epoch)
			require.NoError(t, err)
			for _, st := range steps {
				sum = sum.Plus(st.Meter)
			}
		}
	}
	assert.EqualValues(t, 3850, ses.Meter.Get(domain.CounterCostMicros), "the pool")
	assert.Equal(t, sum, ses.Meter, "the session equals the sum over the steps")
	assert.Equal(t, domain.Spend{LLMMicros: 3600, ToolMicros: 250, Calls: 6, Unpriced: 2}, domain.SpendOf(ses.Meter),
		"an unpriced call is counted apart: 0 spent is not the same as free (tasks 30e)")
}

// FindSessions lists by app, status and labels (every pair must match),
// newest first, bounded.
func testFindSessions(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	mk := func(id string, at time.Time, labels map[string]string, app string) string {
		f := inApp(newForest(id), app)
		f.session.Labels = labels
		f.session.CreatedAt = at
		require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
		return f.session.ID
	}
	mk(s1ID, T0(), map[string]string{"channel": "web", "tenant": "acme"}, "care")
	mk(s2ID, T0().Add(time.Minute), map[string]string{"channel": "sms", "tenant": "acme"}, "care")
	s3 := mk(s3ID, T0().Add(2*time.Minute), map[string]string{"channel": "web"}, "sales")
	_, err := s.TerminateSession(ctx, s2ID, T0().Add(3*time.Minute))
	require.NoError(t, err)

	ids := func(ss []domain.Session) []string {
		out := make([]string, 0, len(ss))
		for _, x := range ss {
			out = append(out, x.ID)
		}
		return out
	}
	all, err := s.FindSessions(ctx, domain.SessionFilter{})
	require.NoError(t, err)
	assert.Equal(t, []string{s3, s2ID, s1ID}, ids(all), "newest first")
	assert.Equal(t, map[string]string{"channel": "web"}, all[0].Labels)

	got, err := s.FindSessions(ctx, domain.SessionFilter{Labels: map[string]string{"channel": "web"}})
	require.NoError(t, err)
	assert.Equal(t, []string{s3, s1ID}, ids(got))
	got, err = s.FindSessions(ctx, domain.SessionFilter{Labels: map[string]string{"channel": "web", "tenant": "acme"}})
	require.NoError(t, err)
	assert.Equal(t, []string{s1ID}, ids(got), "every pair must match")
	got, err = s.FindSessions(ctx, domain.SessionFilter{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, []string{s2ID, s1ID}, ids(got))
	got, err = s.FindSessions(ctx, domain.SessionFilter{App: "care", Status: domain.SessionRunning})
	require.NoError(t, err)
	assert.Equal(t, []string{s1ID}, ids(got), "s2 is closing or closed")
	got, err = s.FindSessions(ctx, domain.SessionFilter{Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, []string{s3, s2ID}, ids(got))
	got, err = s.FindSessions(ctx, domain.SessionFilter{Labels: map[string]string{"channel": "voice"}})
	require.NoError(t, err)
	assert.Empty(t, got)

	// external_id: the caller's key, unique per app (§7.1)
	keyed := newForest(s4ID)
	keyed.session.ExternalID = "ticket-77"
	keyed.session.CreatedAt = T0().Add(3 * time.Minute)
	require.NoError(t, s.CreateSession(ctx, keyed.session, []domain.Agent{keyed.one, keyed.two}, []domain.Message{boot(keyed, keyed.one), boot(keyed, keyed.two)}, nil))
	dup := newForest(s5ID)
	dup.session.ExternalID = "ticket-77"
	err = s.CreateSession(ctx, dup.session, []domain.Agent{dup.one, dup.two}, []domain.Message{boot(dup, dup.one), boot(dup, dup.two)}, nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), err.Error())
	_, err = s.GetSession(ctx, s5ID)
	assert.Error(t, err, "nothing of the duplicate was created")
	other := inApp(newForest(s6ID), "sales")
	other.session.ExternalID = "ticket-77"
	require.NoError(t, s.CreateSession(ctx, other.session, []domain.Agent{other.one, other.two}, []domain.Message{boot(other, other.one), boot(other, other.two)}, nil), "another app may use the same key")
	got, err = s.FindSessions(ctx, domain.SessionFilter{App: "care", ExternalID: "ticket-77"})
	require.NoError(t, err)
	assert.Equal(t, []string{s4ID}, ids(got))
	assert.Equal(t, "ticket-77", got[0].ExternalID)
	ses, err := s.GetSession(ctx, s4ID)
	require.NoError(t, err)
	assert.Equal(t, "ticket-77", ses.ExternalID)
}

func testTerminateSession(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())

	n, err := s.TerminateSession(ctx, s1ID, T0())
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	sess, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosing, sess.Status)

	for i, a := range []domain.Agent{one, two} {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, T0().Add(time.Duration(i+1)*time.Second)))
		sess, err = s.GetSession(ctx, s1ID)
		require.NoError(t, err)
		if i == 0 {
			assert.Equal(t, domain.SessionClosing, sess.Status, "one agent still alive")
		}
	}
	assert.Equal(t, domain.SessionClosed, sess.Status, "session closes with its last agent")
	assert.Equal(t, T0().Add(2*time.Second), *sess.ClosedAt)

	// the close recorded the outcome: the client ended it (§7.5a)
	outcomes := outcomeRows(t, s, s1ID)
	require.Len(t, outcomes, 1)
	assert.Equal(t, one.ID, outcomes[0].FromAgent, "attributed to the entry root")
	assert.JSONEq(t, `{"status":"cancelled","end_reason":"closed_by_client"}`, string(outcomes[0].Payload))

	_, err = s.TerminateSession(ctx, "nope", T0())
	assert.True(t, domain.HasCode(err, "not_found.session"))
}

// A terminate never closes a session that has an actor not yet closed, a
// parked one included (AgentStatus.Live: a park is live, so the terminate
// moves it to closing and its close turn closes it): the session is
// closing when the call returns, and no outcome row is written by the
// call. The outcome is written by the commit that closes the last actor,
// which the node pumps; a row written by a store call outside a commit
// has no pump after it (docs/read-write.md W7), and this case is what
// keeps a terminate from being such a call.
func testTerminateLeavesTheCloseToTheActors(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	for _, a := range []domain.Agent{one, two} {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentParked, Done: true,
			Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: raw(`{"error":"boom","reason":"crash","step":1}`)})}}}, T0()))
		require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
		require.Equal(t, domain.AgentParked, agentRow(t, s, a.ID).Status)
	}

	n, err := s.TerminateSession(ctx, s1ID, T0().Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 2, n, "both parked actors are reached")
	sess, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosing, sess.Status, "every actor parked: closing, never closed in the terminate's own call")
	assert.Nil(t, sess.ClosedAt)
	assert.Empty(t, outcomeRows(t, s, s1ID), "the terminate wrote no outcome row")
	for _, a := range []domain.Agent{one, two} {
		assert.Equal(t, domain.AgentClosing, agentRow(t, s, a.ID).Status)
	}

	// each actor's close turn closes it, and the last one's commit closes
	// the session and writes the outcome
	for _, a := range []domain.Agent{one, two} {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0().Add(2*time.Minute))
		require.NoError(t, err)
		require.True(t, ok, "a terminate is due: the park does not hold it")
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, T0().Add(2*time.Minute)))
	}
	sess, err = s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, sess.Status)
	assert.Len(t, outcomeRows(t, s, s1ID), 1, "the outcome is the closing commit's")
}

// A child's close is a child_event to its parent in the same commit
// (§7.3a); a root's close tells nobody.
func testChildClose(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	child := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:r:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("b"), SessionID: s1ID, ToAgent: child.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	// the child boots, then is told to close, then closes
	cc, _, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: cc.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(cc.Due), Status: domain.AgentRunning, Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, child.ID, cc.Agent.Epoch))
	_, err = s.TerminateSubtree(ctx, child.ID, T0().Add(time.Second))
	require.NoError(t, err)
	before, err := s.PeekDue(ctx, one.ID, T0().Add(time.Second))
	require.NoError(t, err)
	assert.Empty(t, before, "nothing for the parent yet")
	work := watchWork(t, s)
	cc, _, err = s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0().Add(time.Second))
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: cc.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(cc.Due), Status: domain.AgentClosed, Done: true}}, T0().Add(2*time.Second)))

	due, err := s.PeekDue(ctx, one.ID, T0().Add(2*time.Second))
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, domain.KindChildEvent, due[0].Kind)
	assert.Equal(t, child.ID, due[0].FromAgent)
	var ev domain.ChildEvent
	require.NoError(t, json.Unmarshal(due[0].Payload, &ev))
	assert.Equal(t, domain.ChildEventClosed, ev.Event)
	assert.Equal(t, child.ID, ev.Child)
	assert.Equal(t, "care:r:1", ev.Template)
	assert.Equal(t, "closed", ev.Status)
	notices := collect(t, work, 1)
	assert.Equal(t, one.ID, notices[0].AgentID, "the parent is woken")
}

// An agent addresses itself, its parent, its children, and the addresses
// granted to it: a peer group's, which its parent grants at spawn
// (§7.3b); nothing else (docs/2026-10-04-design-kernel.md §4). A client's message is
// judged by grants at the edge, not here.
func testPeers(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	mk := func(id, group string) domain.Send {
		ch := domain.Agent{ID: id, SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:r:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
		sp := domain.SpawnSend(ch, domain.Message{ID: id + "-boot", Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0()})
		if group != "" {
			sp.Grant = []domain.Address{domain.PeersAddress(group)}
		}
		return sp
	}
	sa, sb, sl := mk(id("a"), "research"), mk(id("b"), "research"), mk(id("loner"), "")
	a, b, loner := sa.Spawn.Agent, sb.Spawn.Agent, sl.Spawn.Agent
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{sa, sb, sl}}}, T0()))
	got, err := s.GetAgent(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, []domain.Address{domain.PeersAddress("research")}, got.Granted, "the grant is on the row")
	got, err = s.GetAgent(ctx, loner.ID)
	require.NoError(t, err)
	assert.Empty(t, got.Granted, "nothing granted, nothing held but the structure")

	msg := func(from, to string) domain.Message {
		return domain.Message{ID: id("m"), SessionID: s1ID, ToAgent: to, FromAgent: from, Kind: domain.KindPeerMsg, Payload: raw(`{"text":"hi"}`), DeliverAt: T0(), CreatedAt: T0()}
	}
	_, _, err = s.InsertMessage(ctx, msg(a.ID, b.ID), T0())
	require.NoError(t, err, "peers in one group")
	_, _, err = s.InsertMessage(ctx, msg(a.ID, one.ID), T0())
	require.NoError(t, err, "a child to its parent")
	_, _, err = s.InsertMessage(ctx, msg(one.ID, loner.ID), T0())
	require.NoError(t, err, "a parent to its child")
	_, _, err = s.InsertMessage(ctx, msg(a.ID, loner.ID), T0())
	require.Error(t, err, "a sibling outside the group")
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), err.Error())
	_, _, err = s.InsertMessage(ctx, msg(a.ID, two.ID), T0())
	require.Error(t, err, "another root")
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), err.Error())
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("m"), SessionID: s1ID, ToAgent: loner.ID, Kind: domain.KindUserMsg, Payload: raw(`{"text":"hi"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err, "a client's message is not an agent's")

	// the same rule inside a commit: the whole step is refused
	ca, _, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: ca.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(ca.Due), Status: domain.AgentRunning, Done: true, Send: []domain.Send{domain.MessageSend(msg("", b.ID)), domain.MessageSend(msg("", loner.ID))}}}, T0())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), err.Error())
	steps, err := s.LoadSteps(ctx, a.ID, ca.Agent.Epoch)
	require.NoError(t, err)
	assert.Empty(t, steps, "nothing of the refused commit landed")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: ca.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(ca.Due), Status: domain.AgentRunning, Done: true, Send: []domain.Send{domain.MessageSend(msg("", b.ID))}}}, T0()))
	due, err := s.PeekDue(ctx, b.ID, T0())
	require.NoError(t, err)
	kinds := map[domain.MessageKind]int{}
	for _, m := range due {
		kinds[m.Kind]++
	}
	assert.Equal(t, 2, kinds[domain.KindPeerMsg], "b has a's two peer messages")

	// a sibling spawned later joins the group by its address: both ways
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	c2, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	late := mk(id("late"), "research")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c2.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{late}}}, T0()))
	_, _, err = s.InsertMessage(ctx, msg(a.ID, late.Spawn.Agent.ID), T0())
	require.NoError(t, err, "an earlier member reaches a later one")
	_, _, err = s.InsertMessage(ctx, msg(late.Spawn.Agent.ID, b.ID), T0())
	require.NoError(t, err, "and the other way")

	// a peer group's address is the parent's to found: a child may not
	// grant one it does not hold
	cl, _, err := s.ClaimAgent(ctx, loner.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	grandchild := domain.SpawnSend(domain.Agent{ID: id("gc"), DefinitionURN: "care:r:1", State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()},
		domain.Message{Kind: domain.KindBoot, Payload: raw(`{}`)})
	steal := domain.Send{To: domain.Address(one.ID), Type: string(domain.KindPeerMsg), Body: raw(`{}`), Grant: []domain.Address{domain.PeersAddress("research")}}
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: loner.ID, Epoch: cl.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(cl.Due), Status: domain.AgentRunning, Done: true, Send: []domain.Send{steal}}}, T0())
	require.Error(t, err, "a grant of an address the sender does not hold")
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), err.Error())
	// a parent founds its own children's groups
	grandchild.Grant = []domain.Address{domain.PeersAddress("crew")}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: loner.ID, Epoch: cl.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(cl.Due), Status: domain.AgentRunning, Done: true, Send: []domain.Send{grandchild}}}, T0()))
}

// outcomeRows are the session's outcome events, in ledger order.
func outcomeRows(t *testing.T, s domain.Ledger, sessionID string) []domain.LedgerEntry {
	t.Helper()
	entries, err := s.LedgerSince(context.Background(), sessionID, 0, 1000)
	require.NoError(t, err)
	var out []domain.LedgerEntry
	for _, e := range entries {
		if e.Entry == "outbox" && e.Kind == domain.KindOutcome {
			out = append(out, e)
		}
	}
	return out
}

// requireRowOutcome asserts the session's row keeps the outcome its close
// wrote: equal to what the ledger derivation (domain.OutcomeOf) reads from
// the outcome event, and absent while the session is not closed.
func requireRowOutcome(t *testing.T, s SessionsStore, sessionID string) *domain.Outcome {
	t.Helper()
	ctx := context.Background()
	ses, err := s.GetSession(ctx, sessionID)
	require.NoError(t, err)
	if ses.Status != domain.SessionClosed {
		require.Nil(t, ses.Outcome, "a session not closed has no outcome")
		return nil
	}
	entries, err := s.LedgerSince(ctx, sessionID, 0, 0)
	require.NoError(t, err)
	want, ok := domain.OutcomeOf(entries)
	require.True(t, ok, "the close wrote its outcome event")
	require.NotNil(t, ses.Outcome, "the close keeps its outcome on the row")
	require.Equal(t, want, *ses.Outcome, "the row's outcome is the ledger's")
	listed, err := s.FindSessions(ctx, domain.SessionFilter{App: ses.App, Status: domain.SessionClosed, Limit: 1000})
	require.NoError(t, err)
	for _, l := range listed {
		if l.ID == sessionID {
			require.Equal(t, ses.Outcome, l.Outcome, "a listing carries it too")
		}
	}
	return ses.Outcome
}

// One outcome per session: a hook's outcome stands and the close adds none;
// without one, the entry root's own termination reads as resolved, and a
// kill as crashed.
func testOutcome(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	closeAll := func(f forest, agents ...domain.Agent) {
		for _, a := range agents {
			c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
			require.NoError(t, err)
			require.True(t, ok)
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, T0().Add(time.Second)))
		}
	}

	// staged by a hook in the entry root's final turn
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	assert.Nil(t, requireRowOutcome(t, s, s1ID), "open: no outcome")
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosing, Done: true, Send: []domain.Send{domain.MessageSend(domain.Message{ID: id("t"), SessionID: s1ID, ToAgent: one.ID, FromAgent: one.ID, Kind: domain.KindTerminate, Payload: raw(`{"reason":"resolved"}`), DeliverAt: T0(), CreatedAt: T0()}), domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: domain.KindOutcome, Payload: raw(`{"status":"succeeded","end_reason":"resolved","summary":"renewed the domain"}`)})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	_, err = s.TerminateSubtree(ctx, two.ID, T0())
	require.NoError(t, err)
	closeAll(f, one, two)
	sess, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, sess.Status)
	outcomes := outcomeRows(t, s, s1ID)
	require.Len(t, outcomes, 1, "the hook's outcome stands alone")
	assert.Contains(t, string(outcomes[0].Payload), "renewed the domain")
	hooked := requireRowOutcome(t, s, s1ID)
	assert.Equal(t, &domain.Outcome{Status: domain.OutcomeSucceeded, EndReason: domain.EndReasonResolved, Summary: "renewed the domain"}, hooked, "a hook's outcome, whole")

	// derived: the entry root ended itself
	g := createForest(t, s, s2ID)
	gone := bootAgent(t, s, g.one, T0())
	gtwo := bootAgent(t, s, g.two, T0())
	c, _, err = s.ClaimAgent(ctx, gone.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: gone.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosing, Done: true, Send: []domain.Send{domain.MessageSend(domain.Message{ID: id("t"), SessionID: s2ID, ToAgent: gone.ID, FromAgent: gone.ID, Kind: domain.KindTerminate, Payload: raw(`{"reason":"resolved"}`), DeliverAt: T0(), CreatedAt: T0()})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, gone.ID, c.Agent.Epoch))
	_, err = s.TerminateSubtree(ctx, gtwo.ID, T0())
	require.NoError(t, err)
	closeAll(g, gone, gtwo)
	outcomes = outcomeRows(t, s, s2ID)
	require.Len(t, outcomes, 1)
	assert.Equal(t, gone.ID, outcomes[0].FromAgent)
	assert.JSONEq(t, `{"status":"succeeded","end_reason":"resolved"}`, string(outcomes[0].Payload))
	assert.Equal(t, &domain.Outcome{Status: domain.OutcomeSucceeded, EndReason: domain.EndReasonResolved}, requireRowOutcome(t, s, s2ID), "derived: the entry root ended itself")

	// derived: killed, no final turn
	h := createForest(t, s, s3ID)
	bootAgent(t, s, h.one, T0())
	bootAgent(t, s, h.two, T0())
	for _, root := range []domain.Agent{h.one, h.two} {
		_, err := s.KillSubtree(ctx, root.ID, T0())
		require.NoError(t, err)
	}
	sess, err = s.GetSession(ctx, s3ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, sess.Status)
	outcomes = outcomeRows(t, s, s3ID)
	require.Len(t, outcomes, 1)
	assert.JSONEq(t, `{"status":"failed","end_reason":"crashed"}`, string(outcomes[0].Payload))
	assert.Equal(t, &domain.Outcome{Status: domain.OutcomeFailed, EndReason: domain.EndReasonCrashed}, requireRowOutcome(t, s, s3ID), "derived: killed")

	// derived: the sweeper closed a session that went quiet. That is a
	// close, not a failure.
	q := createForest(t, s, s4ID)
	qone := bootAgent(t, s, q.one, T0())
	qtwo := bootAgent(t, s, q.two, T0())
	swept := T0().Add(6 * time.Hour)
	_, err = s.Sweep(ctx, swept)
	require.NoError(t, err)
	for _, a := range []domain.Agent{qone, qtwo} {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, swept)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, swept.Add(time.Second)))
	}
	sess, err = s.GetSession(ctx, s4ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, sess.Status)
	outcomes = outcomeRows(t, s, s4ID)
	require.Len(t, outcomes, 1)
	assert.JSONEq(t, `{"status":"closed","end_reason":"max_lifetime"}`, string(outcomes[0].Payload))
	assert.Equal(t, &domain.Outcome{Status: domain.OutcomeClosed, EndReason: domain.EndReasonMaxLifetime}, requireRowOutcome(t, s, s4ID), "derived: the sweeper's")
}

func testKillSubtree(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	evict := watchEvict(t, s)

	n, err := s.KillSubtree(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	ev := collect(t, evict, 1)
	assert.Equal(t, one.ID, ev[0].AgentID)
	assert.Greater(t, ev[0].NewEpoch, c.Agent.Epoch)

	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, a.Status)
	assert.Empty(t, a.LeaseHolder)
	assert.Equal(t, T0(), *a.ClosedAt)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`)}}, T0())
	assert.True(t, domain.HasCode(err, "conflict"), "in-flight turn on a killed agent cannot commit")
	due, err := s.PeekDue(ctx, one.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, due)
}

func testSweep(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())

	res, err := s.Sweep(ctx, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 0, res.Terminated)

	res, err = s.Sweep(ctx, T0().Add(6*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 2, res.Terminated, "both roots past max_lifetime_at")
	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, a.Status)

	res, err = s.Sweep(ctx, T0().Add(7*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 0, res.Terminated, "idempotent")
	due, err := s.PeekDue(ctx, one.ID, T0().Add(7*time.Hour))
	require.NoError(t, err)
	require.NotEmpty(t, due)
	assert.JSONEq(t, `{"reason":"max_lifetime"}`, string(due[len(due)-1].Payload), "the terminate says why")

	// lifetime.idle: an agent that has not turned for that long is swept
	// too, counted from its last turn (or its creation), with its own reason.
	g := newForest(s2ID)
	g.one.Idle = domain.Duration(30 * time.Minute)
	g.two.Idle = domain.Duration(30 * time.Minute)
	require.NoError(t, s.CreateSession(ctx, g.session, []domain.Agent{g.one, g.two}, []domain.Message{boot(g, g.one), boot(g, g.two)}, nil))
	turned := bootAgent(t, s, g.one, T0().Add(20*time.Minute)) // one turned at T0()+20m; two never did
	res, err = s.Sweep(ctx, T0().Add(29*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 0, res.Terminated)
	res, err = s.Sweep(ctx, T0().Add(31*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 1, res.Terminated, "two idled since its creation; one turned 11 minutes ago")
	b, err := s.GetAgent(ctx, g.two.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, b.Status)
	due, err = s.PeekDue(ctx, g.two.ID, T0().Add(31*time.Minute))
	require.NoError(t, err)
	assert.JSONEq(t, `{"reason":"idle"}`, string(due[len(due)-1].Payload))
	res, err = s.Sweep(ctx, T0().Add(51*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 1, res.Terminated, "one idled 30 minutes after its turn")
	a, err = s.GetAgent(ctx, turned.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, a.Status)
}

// A child spawned without a declared idle carries domain.DefaultChildIdle
// (domain.ChildLifetime, model.md §7.3a): forgotten by its parent, it is
// swept that long after its last turn, and its close tells the parent.
func testSweepIdleChild(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	child := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0(),
		Idle: domain.ChildLifetime(domain.DefaultLifetime()).Idle}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: child.ID, FromAgent: one.ID, Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: T0(), CreatedAt: T0()})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	bootAgent(t, s, child, T0().Add(time.Minute)) // its one turn: it reported, and nobody closed it

	res, err := s.Sweep(ctx, T0().Add(time.Minute+domain.DefaultChildIdle-time.Second))
	require.NoError(t, err)
	assert.Equal(t, 0, res.Terminated, "not idle long enough yet")
	at := T0().Add(time.Minute + domain.DefaultChildIdle + time.Second)
	res, err = s.Sweep(ctx, at)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Terminated, "the child, idle past its default; the root has no idle")
	got, err := s.GetAgent(ctx, child.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, got.Status)

	// the child takes its terminate and closes; the parent hears of it
	cc, _, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.NotEmpty(t, cc.Due)
	assert.JSONEq(t, `{"reason":"idle"}`, string(cc.Due[len(cc.Due)-1].Payload))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: cc.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(cc.Due), Status: domain.AgentClosed, Done: true}}, at))
	due, err := s.PeekDue(ctx, one.ID, at)
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, domain.KindChildEvent, due[0].Kind)
	var ev domain.ChildEvent
	require.NoError(t, json.Unmarshal(due[0].Payload, &ev))
	assert.Equal(t, domain.ChildEventClosed, ev.Event)
	assert.Equal(t, child.ID, ev.Child)
}

// testSubtreeOrder: a subtree is walked parents before children, level by
// level, oldest first within a level, so a kill (or a terminate) writes its
// rows in the same order in every store (found by the stress test: the
// memory and SQLite stores walked each parent's children in turn,
// Postgres each level).
func testSubtreeOrder(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c1 := spawnChild(t, s, f, one, T0())
	c2 := spawnChild(t, s, f, one, T0().Add(time.Second))
	g2 := spawnChild(t, s, f, c2, T0().Add(2*time.Second)) // c2's child, older than c1's
	g1 := spawnChild(t, s, f, c1, T0().Add(3*time.Second))
	_, err := s.KillSubtree(ctx, one.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	evs, err := s.LedgerEvents(ctx, s1ID, []string{string(domain.KindChildEvent)}, 0, 0)
	require.NoError(t, err)
	var got []string
	for _, e := range evs {
		got = append(got, e.FromAgent)
	}
	assert.Equal(t, []string{c1.ID, c2.ID, g2.ID, g1.ID}, got, "level by level, oldest first")
}

// testSweepOrder: one sweep that finds an actor idle and a younger one past
// its lifetime closes them in the order they were made (oldest first), each
// for its own reason: the order of the rows it writes is every store's
// (found by the stress test: Postgres closed every lifetime first, then the
// idle ones).
func testSweepOrder(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	ses := domain.Session{ID: s1ID, Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: T0()}
	idle := domain.Agent{ID: id("idle"), SessionID: s1ID, DefinitionURN: "care:one:1", Status: domain.AgentInitializing, State: raw(`{}`),
		MaxLifetimeAt: T0().Add(time.Hour), Idle: domain.Duration(time.Minute), CreatedAt: T0()}
	old := domain.Agent{ID: id("old"), SessionID: s1ID, DefinitionURN: "care:two:1", Status: domain.AgentInitializing, State: raw(`{}`),
		MaxLifetimeAt: T0().Add(2 * time.Minute), CreatedAt: T0().Add(time.Second)}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{idle, old}, nil, nil))
	res, err := s.Sweep(ctx, T0().Add(3*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 2, res.Terminated)
	ledger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var got []string
	for _, e := range ledger {
		if e.Kind == string(domain.KindTerminate) {
			got = append(got, e.ToAgent+" "+string(e.Payload))
		}
	}
	require.Len(t, got, 2)
	assert.Equal(t, idle.ID, strings.Fields(got[0])[0], "the older first: %v", got)
	assert.Contains(t, got[0], domain.EndReasonIdle)
	assert.Contains(t, got[1], domain.EndReasonMaxLifetime)
}

// Platform decisions are ledger rows (§2, §10.3): a step's Events land at
// positions in the one session ledger, the store writes a spawn event per
// child on its own, and the read shows them in order with the messages and
// outbox rows around them.
// The bounds (domain/bounds.go) hold in every store: a spawn past
// MaxTreeDepth is refused at the commit, and the client door refuses an
// insert once an agent holds MaxInbox unprocessed messages, retryably.
func testBounds(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	parent := bootAgent(t, s, f.one, T0())
	assert.Equal(t, 1, domain.DepthOf(parent.Path), "a root is depth 1")
	for depth := 2; depth <= domain.MaxTreeDepth; depth++ {
		child := spawnChild(t, s, f, parent, T0())
		assert.Equal(t, depth, domain.DepthOf(child.Path))
		parent = bootAgent(t, s, child, T0())
	}
	// one more would be depth MaxTreeDepth+1
	c, ok, err := s.ClaimAgent(ctx, parent.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	deep := domain.Agent{ID: id("deep"), SessionID: s1ID, ParentID: parent.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: parent.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{domain.SpawnSend(deep, domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: deep.ID, FromAgent: parent.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})}}}, T0())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeTreeDepth), "%v", err)
	assert.False(t, domain.As(err).Retryable)
	_, err = s.GetAgent(ctx, deep.ID)
	assert.True(t, domain.HasCode(err, "not_found"), "nothing of the refused commit landed")
	require.NoError(t, s.ReleaseLease(ctx, parent.ID, c.Agent.Epoch))

	// the inbox: MaxInbox unprocessed messages, then a refusal (the boot
	// message counts too, so two is booted first)
	two := bootAgent(t, s, f.two, T0())
	for i := 0; i < domain.MaxInbox; i++ {
		_, _, err := s.InsertMessage(ctx, userMsg(f, two, "flood", T0()), T0())
		require.NoError(t, err, "message %d", i)
	}
	_, _, err = s.InsertMessage(ctx, userMsg(f, two, "one too many", T0()), T0())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInboxFull), "%v", err)
	assert.True(t, domain.As(err).Retryable, "the inbox drains")
	// processing drains it: the next insert is welcome again
	c, ok, err = s.ClaimAgent(ctx, two.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true}}, T0()))
	_, _, err = s.InsertMessage(ctx, userMsg(f, two, "after the drain", T0()), T0())
	require.NoError(t, err)
}

func testLedgerEvents(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "go", T0().Add(time.Second)), T0().Add(time.Second))
	require.NoError(t, err)
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(2*time.Second))
	require.NoError(t, err)
	child := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:researcher:1", Caps: []domain.Cap{domain.AllowanceCap(700)},
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	spawn := domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: child.ID, FromAgent: one.ID, Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: T0(), CreatedAt: T0()})
	spawn.Grant = []domain.Address{domain.PeersAddress("research")}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}, Done: true, Send: []domain.Send{spawn, domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(`{"text":"spawned"}`)}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventBudgetDenied, Payload: raw(`{"event":"budget.denied","lever":"spawn","mode":"wrap_up"}`)}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailBlock, Payload: raw(`{"event":"guardrail.block","tool":"dns.lookup"}`)})}}}, T0().Add(3*time.Second)))

	all, err := s.LedgerSince(ctx, s1ID, 0, 100)
	require.NoError(t, err)
	var shape []string
	byKind := map[string]domain.LedgerEntry{}
	for _, e := range all {
		shape = append(shape, e.Entry+":"+e.Kind)
		if e.Entry == domain.EntryEvent {
			byKind[e.Kind] = e
		}
	}
	assert.Contains(t, shape, "event:spawn")
	assert.Contains(t, shape, "event:budget_denied")
	assert.Contains(t, shape, "event:guardrail_block")
	for i := 1; i < len(all); i++ {
		assert.Less(t, all[i-1].Pos, all[i].Pos, "ledger is in position order")
	}
	spawned := byKind[domain.LedgerEventSpawn]
	assert.Equal(t, one.ID, spawned.FromAgent, "the spawning agent")
	assert.EqualValues(t, c.Agent.Epoch, spawned.Epoch)
	assert.Equal(t, T0().Add(3*time.Second), spawned.At)
	var sp struct {
		Child      string           `json:"child"`
		Definition string           `json:"definition"`
		Caps       []domain.Cap     `json:"caps"`
		Granted    []domain.Address `json:"granted"`
	}
	require.NoError(t, json.Unmarshal(spawned.Payload, &sp))
	assert.Equal(t, child.ID, sp.Child)
	assert.Equal(t, "care:researcher:1", sp.Definition)
	assert.Equal(t, []domain.Cap{domain.AllowanceCap(700)}, sp.Caps, "the caps it was spawned with")
	assert.Equal(t, []domain.Address{domain.PeersAddress("research")}, sp.Granted, "what the child was granted")
	denied := byKind[domain.LedgerEventBudgetDenied]
	assert.JSONEq(t, `{"event":"budget.denied","lever":"spawn","mode":"wrap_up"}`, string(denied.Payload))
	assert.Equal(t, one.ID, denied.FromAgent)
	assert.Less(t, spawned.Pos, denied.Pos, "the child before the decisions that followed it")
	assert.Less(t, denied.Pos, byKind[domain.LedgerEventGuardrailBlock].Pos, "events keep their order")

	tail, err := s.LedgerSince(ctx, s1ID, denied.Pos, 100)
	require.NoError(t, err)
	require.Len(t, tail, 1, "afterPos is exclusive for events too")
	assert.Equal(t, domain.LedgerEventGuardrailBlock, tail[0].Kind)
}

// LedgerEvents is LedgerSince narrowed to event rows: a kinds filter,
// afterPos paging and a limit, independent of the ledger's other rows
// (docs/tasks.md §2 "Memory reads page the whole session ledger").
func testLedgerEventsOnly(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	createForest(t, s, s2ID) // a second session: events never cross
	require.NoError(t, s.AppendEvents(ctx, s1ID, []domain.LedgerEvent{
		{AgentID: f.one.ID, Kind: domain.LedgerEventToolsChanged, Payload: raw(`{"a":1}`)},
		{Kind: domain.LedgerEventSkillLoaded, Payload: raw(`{"b":2}`)},
		{AgentID: f.one.ID, Kind: domain.LedgerEventToolsChanged, Payload: raw(`{"c":3}`)},
	}, T0().Add(time.Minute)))
	require.NoError(t, s.AppendEvents(ctx, s2ID, []domain.LedgerEvent{
		{Kind: domain.LedgerEventToolsChanged, Payload: raw(`{"other":true}`)},
	}, T0().Add(time.Minute)))

	all, err := s.LedgerEvents(ctx, s1ID, nil, 0, 100)
	require.NoError(t, err)
	require.Len(t, all, 3, "every event of s1, no step/message/outbox rows mixed in")
	for _, e := range all {
		assert.Equal(t, domain.EntryEvent, e.Entry)
	}
	for i := 1; i < len(all); i++ {
		assert.Less(t, all[i-1].Pos, all[i].Pos, "position order")
	}

	writes, err := s.LedgerEvents(ctx, s1ID, []string{domain.LedgerEventToolsChanged}, 0, 100)
	require.NoError(t, err)
	require.Len(t, writes, 2, "kinds filter keeps only tools_changed")
	for _, e := range writes {
		assert.Equal(t, domain.LedgerEventToolsChanged, e.Kind)
	}

	multi, err := s.LedgerEvents(ctx, s1ID, []string{domain.LedgerEventToolsChanged, domain.LedgerEventSkillLoaded}, 0, 100)
	require.NoError(t, err)
	assert.Len(t, multi, 3, "a kinds list ORs its members")

	tail, err := s.LedgerEvents(ctx, s1ID, nil, all[0].Pos, 100)
	require.NoError(t, err)
	require.Len(t, tail, 2, "afterPos is exclusive")
	assert.Equal(t, all[1].Pos, tail[0].Pos)

	lim, err := s.LedgerEvents(ctx, s1ID, nil, 0, 2)
	require.NoError(t, err)
	require.Len(t, lim, 2, "limit bounds the read")
	assert.Equal(t, all[0].Pos, lim[0].Pos)
	assert.Equal(t, all[1].Pos, lim[1].Pos)

	none, err := s.LedgerEvents(ctx, s1ID, []string{"nope.kind"}, 0, 100)
	require.NoError(t, err)
	assert.Empty(t, none, "a kind no event carries")

	other, err := s.LedgerEvents(ctx, "nope", nil, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, other, "unknown session reads as empty")
}

// State transitions (memory, notes, the tool set, an extension's own) are
// ledger events like any other: committed with the step, read back in
// position order with their payloads as given.
func testStateEvents(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(time.Second))
	require.NoError(t, err)
	want := []domain.LedgerEventInput{
		{Kind: domain.LedgerEventToolsChanged, Payload: raw(`{"agent_id":"` + one.ID + `","key":"fact:pet","kind":"fact","text":"a dog named Rex","chars":15,"epoch":2}`)},
		{Kind: domain.LedgerEventSkillUnloaded, Payload: raw(`{"agent_id":"` + one.ID + `","key":"fact:old","reason":"capacity"}`)},
		{Kind: domain.LedgerEventSkillLoaded, Payload: raw(`{"key":"tone","text":"calm","by":"` + one.ID + `"}`)},
		{Kind: domain.LedgerEventMemoryExtracted, Payload: raw(`{"key":"tone","by":"` + one.ID + `"}`)},
		{Kind: domain.LedgerEventToolsChanged, Payload: raw(`{"agent_id":"` + one.ID + `","added":[{"name":"get_time","schema_hash":"ab"}],"removed":[],"hash":"cd"}`)},
		{Kind: "tldr.toolset_loaded", Payload: raw(`{"toolset":"dns"}`)},
	}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Send: domain.EventSends(want), Done: true}}, T0().Add(2*time.Second)))

	all, err := s.LedgerSince(ctx, s1ID, 0, 100)
	require.NoError(t, err)
	var got []domain.LedgerEntry
	for _, e := range all {
		if e.Entry == domain.EntryEvent {
			got = append(got, e)
		}
	}
	require.Len(t, got, len(want))
	for i, e := range got {
		assert.Equal(t, want[i].Kind, e.Kind, "in the order staged")
		assert.JSONEq(t, string(want[i].Payload), string(e.Payload))
		assert.Equal(t, one.ID, e.FromAgent)
		assert.EqualValues(t, c.Agent.Epoch, e.Epoch)
		assert.Equal(t, T0().Add(2*time.Second), e.At)
		if i > 0 {
			assert.Less(t, got[i-1].Pos, e.Pos)
		}
	}
}

// AppendEvents writes events outside a step (an operator's edit), at fresh
// positions after everything committed so far, all or nothing.
func testAppendEvents(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	before, err := s.LedgerSince(ctx, s1ID, 0, 100)
	require.NoError(t, err)
	last := before[len(before)-1].Pos
	require.NoError(t, s.AppendEvents(ctx, s1ID, []domain.LedgerEvent{
		{AgentID: f.one.ID, Kind: domain.LedgerEventToolsChanged, Payload: raw(`{"agent_id":"` + f.one.ID + `","key":"fact:x","kind":"fact","text":"y","chars":1,"epoch":0,"by":"operator:alice"}`)},
		{Kind: domain.LedgerEventSkillLoaded, Payload: raw(`{"key":"tone","text":"calm","by":"operator:alice"}`)},
	}, T0().Add(time.Minute)))
	tail, err := s.LedgerSince(ctx, s1ID, last, 100)
	require.NoError(t, err)
	require.Len(t, tail, 2)
	assert.Equal(t, domain.EntryEvent, tail[0].Entry)
	assert.Equal(t, domain.LedgerEventToolsChanged, tail[0].Kind)
	assert.Equal(t, f.one.ID, tail[0].FromAgent)
	assert.Equal(t, T0().Add(time.Minute), tail[0].At)
	assert.JSONEq(t, `{"agent_id":"`+f.one.ID+`","key":"fact:x","kind":"fact","text":"y","chars":1,"epoch":0,"by":"operator:alice"}`, string(tail[0].Payload))
	assert.Equal(t, domain.LedgerEventSkillLoaded, tail[1].Kind)
	assert.Empty(t, tail[1].FromAgent, "a session-wide event names no agent")
	assert.Less(t, tail[0].Pos, tail[1].Pos)

	err = s.AppendEvents(ctx, "nope", []domain.LedgerEvent{{Kind: domain.LedgerEventSkillUnloaded, Payload: raw(`{}`)}}, T0())
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	other := createForest(t, s, s2ID)
	err = s.AppendEvents(ctx, s1ID, []domain.LedgerEvent{
		{Kind: domain.LedgerEventSkillUnloaded, Payload: raw(`{"key":"tone","by":"operator:alice"}`)},
		{AgentID: other.one.ID, Kind: domain.LedgerEventSkillUnloaded, Payload: raw(`{}`)},
	}, T0())
	assert.True(t, domain.HasCode(err, "not_found.agent"), "an agent of another session: %v", err)
	after, err := s.LedgerSince(ctx, s1ID, tail[1].Pos, 100)
	require.NoError(t, err)
	assert.Empty(t, after, "all or nothing")
}

func testLedgerSince(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0().Add(time.Second)), T0().Add(time.Second))
	require.NoError(t, err)
	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(2*time.Second))
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[{"role":"assistant"}]`), Consumed: []int64{seq}, Done: true, Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(`{"text":"hello"}`), TraceContext: "00-1-2-01"})}}}, T0().Add(3*time.Second)))

	all, err := s.LedgerSince(ctx, s1ID, 0, 100)
	require.NoError(t, err)
	var shape []string
	for _, e := range all {
		shape = append(shape, e.Entry+":"+e.Kind)
	}
	// Each commit's step comes after what it consumed and before what it
	// caused (the order of the agent's own index: received, recorded,
	// sent): one ordered stream, not a step cursor and a row cursor kept
	// separately.
	assert.Equal(t, []string{"message:boot", "message:boot", "processed:boot", "step:", "message:user_msg", "processed:user_msg", "step:", "outbox:reply"},
		shape, "only one root was booted")
	for i := 1; i < len(all); i++ {
		assert.Less(t, all[i-1].Pos, all[i].Pos, "ledger is in position order")
	}
	last := all[len(all)-1]
	assert.Equal(t, one.ID, last.FromAgent)
	assert.JSONEq(t, `{"text":"hello"}`, string(last.Payload))
	assert.Equal(t, "00-1-2-01", last.TraceContext)
	assert.EqualValues(t, c.Agent.Epoch, last.Epoch)
	msg := all[4]
	assert.Equal(t, one.ID, msg.ToAgent)
	assert.Empty(t, msg.FromAgent, "client-originated")
	assert.Equal(t, seq, msg.Seq)
	assert.Equal(t, T0().Add(time.Second), msg.At)

	// The turn's own step: Entry "step", Step the full row at the same
	// position, and it is the one the second commit produced (the turn, not
	// the boot step).
	turnStep := all[6]
	assert.Equal(t, domain.EntryStep, turnStep.Entry)
	assert.Equal(t, one.ID, turnStep.FromAgent)
	require.NotNil(t, turnStep.Step)
	assert.Equal(t, turnStep.Pos, turnStep.Step.Pos)
	assert.EqualValues(t, c.Agent.Epoch, turnStep.Step.Epoch)
	assert.Equal(t, 1, turnStep.Step.Step)
	assert.True(t, turnStep.Step.Final)
	assert.Less(t, all[3].Pos, turnStep.Pos, "the boot step's own row sorts before the turn's")

	tail, err := s.LedgerSince(ctx, s1ID, all[4].Pos, 100)
	require.NoError(t, err)
	assert.Len(t, tail, 3, "afterPos is exclusive: the turn's step, its processed row, and its outbox event")
	lim, err := s.LedgerSince(ctx, s1ID, 0, 2)
	require.NoError(t, err)
	assert.Len(t, lim, 2)
	other, err := s.LedgerSince(ctx, "nope", 0, 10)
	require.NoError(t, err)
	assert.Empty(t, other, "unknown session reads as empty")

	whole, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Steps: true})
	require.NoError(t, err)
	steps := whole.Steps
	require.Len(t, steps, 2, "one boot step and the turn")
	assert.Equal(t, one.ID, steps[1].AgentID)
	assert.EqualValues(t, c.Agent.Epoch, steps[1].Epoch)
	assert.Equal(t, []int64{all[3].Pos, turnStep.Pos}, []int64{steps[0].Pos, steps[1].Pos}, "steps carry the same positions LedgerSince reports")
	assert.True(t, steps[1].Final)
}

// failed_turns counts crashes: a claim that resumes an unfinished turn
// increments it (the lease holder died or gave the turn up), a claim with
// nothing to resume leaves it alone, and a final commit resets it. The
// runtime parks an agent whose count reaches lifetime.maxRetries.
func testFailedTurns(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	assert.Equal(t, 0, one.FailedTurns)

	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	c1, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, 0, c1.Agent.FailedTurns, "nothing to resume: no failure counted")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c1.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}}}, T0()))
	// crash: no final step; lease expires

	c2, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, T0().Add(ttl))
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, c2.Resume, 1)
	assert.Equal(t, 1, c2.Agent.FailedTurns, "resuming an unfinished turn counts one failure")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c2.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`)}}, T0().Add(ttl)))
	// crash again

	claims, err := s.ClaimDue(ctx, nodeA, ttl, 10, T0().Add(2*ttl))
	require.NoError(t, err)
	var c3 domain.Claim
	for _, c := range claims {
		if c.Agent.ID == one.ID {
			c3 = c
		}
	}
	require.NotEmpty(t, c3.Agent.ID, "the unfinished turn is due work")
	assert.Equal(t, 2, c3.Agent.FailedTurns, "ClaimDue counts the same way")
	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, a.FailedTurns, "the count is on the row, not only the claim")

	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c3.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true}}, T0().Add(2*ttl)))
	a, err = s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, 0, a.FailedTurns, "a final commit resets the count")
	assert.Equal(t, 2, a.TurnCount)
}

// Names, summaries and task status (model.md §7.3a): a child's name is
// written with its spawn and read back. Its summary and task status are its
// own state (docs/2026-10-04-design-agent.md 3b), shown through its projection: the
// kernel keeps it opaquely as a spawn or a commit writes it
// (domain.ProjectAgent of the state), a commit without one leaves it, a
// `status` entry is an ordinary send, and a read shows the lifecycle's
// "closed" over the kept status (domain.Shown). Closed children keep
// their names, so a generated name counts them.
func testNamesAndTaskStatus(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	f.one.Name = "front"
	f.one.State = domain.UpdateAgentState(raw(`{}`), func(a *domain.AgentState) { a.Summary = "the front door" })
	f.one.Projection = domain.ProjectAgent(f.one.State)
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	one := bootAgent(t, s, f.one, T0())
	assert.Equal(t, "front", one.Name)
	assert.Equal(t, "the front door", domain.Shown(one).Summary)
	assert.True(t, domain.Shown(one).StatusShown().IsZero())

	c, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	mk := func(name, summary string) domain.Send {
		ch := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:researcher:1", Name: name,
			Status: domain.AgentInitializing, State: domain.UpdateAgentState(raw(`{}`), func(a *domain.AgentState) { a.Summary = summary }),
			MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
		ch.Projection = domain.ProjectAgent(ch.State)
		return domain.SpawnSend(ch, domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: ch.ID, FromAgent: one.ID, Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: T0(), CreatedAt: T0()})
	}
	dns, other := mk("dns-ttl", "Explain TTL for a small shop"), mk("researcher-2", "Find MX records")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{dns, other}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	got, err := s.GetAgent(ctx, dns.Spawn.Agent.ID)
	require.NoError(t, err)
	assert.Equal(t, "dns-ttl", got.Name)
	assert.Equal(t, "Explain TTL for a small shop", domain.Shown(got).Summary)
	assert.True(t, domain.Shown(got).StatusShown().IsZero(), "no status until one is set")

	// the child says what it is doing: its state keeps it, its outbox says it
	at := T0().Add(time.Minute)
	cc, _, err := s.ClaimAgent(ctx, dns.Spawn.Agent.ID, nodeA, ttl, at)
	require.NoError(t, err)
	st := domain.TaskStatus{Text: "reading RFC 2308", At: at, By: domain.TaskStatusByAgent}
	state := domain.UpdateAgentState(cc.Agent.State, func(a *domain.AgentState) { a.Status = &st })
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: dns.Spawn.Agent.ID, Epoch: cc.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(cc.Due), Status: domain.AgentRunning,
		State: state, Projection: domain.ProjectAgent(state), Send: []domain.Send{domain.StatusSend(dns.Spawn.Agent.ID, st)}}}, at))
	got, err = s.GetAgent(ctx, dns.Spawn.Agent.ID)
	require.NoError(t, err)
	assert.Equal(t, "reading RFC 2308", domain.Shown(got).StatusShown().Text)
	assert.True(t, at.Equal(domain.Shown(got).StatusShown().At), "%v", domain.Shown(got).StatusShown().At)
	assert.Equal(t, domain.TaskStatusByAgent, domain.Shown(got).StatusShown().By)
	assert.Equal(t, "Explain TTL for a small shop", domain.Shown(got).Summary, "the summary stays beside it")
	all, err := s.LedgerSince(ctx, s1ID, 0, 1000)
	require.NoError(t, err)
	var statuses []domain.TaskStatusPayload
	for _, e := range all {
		if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventStatus {
			var p domain.TaskStatusPayload
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			statuses = append(statuses, p)
		}
	}
	assert.Equal(t, []domain.TaskStatusPayload{{AgentID: dns.Spawn.Agent.ID, Text: "reading RFC 2308", By: domain.TaskStatusByAgent}}, statuses)

	// a commit without state or projection leaves it
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: dns.Spawn.Agent.ID, Epoch: cc.Agent.Epoch, Step: 2, Out: domain.Step{Recorded: raw(`[]`), Done: true}}, at.Add(time.Second)))
	require.NoError(t, s.ReleaseLease(ctx, dns.Spawn.Agent.ID, cc.Agent.Epoch))
	got, err = s.GetAgent(ctx, dns.Spawn.Agent.ID)
	require.NoError(t, err)
	assert.Equal(t, "reading RFC 2308", domain.Shown(got).StatusShown().Text)

	// closing it: the lifecycle says so, and the name stays
	closeAt := T0().Add(2 * time.Minute)
	_, err = s.KillSubtree(ctx, dns.Spawn.Agent.ID, closeAt)
	require.NoError(t, err)
	got, err = s.GetAgent(ctx, dns.Spawn.Agent.ID)
	require.NoError(t, err)
	require.Equal(t, domain.AgentClosed, got.Status)
	assert.Equal(t, domain.TaskStatusClosed, domain.Shown(got).StatusShown().Text)
	assert.Equal(t, domain.TaskStatusByPlatform, domain.Shown(got).StatusShown().By)
	assert.True(t, closeAt.Equal(domain.Shown(got).StatusShown().At), "%v", domain.Shown(got).StatusShown().At)

	rows, err := s.ListAgents(ctx, s1ID)
	require.NoError(t, err)
	var siblings []domain.Agent
	for _, a := range rows {
		if a.ParentID == one.ID {
			siblings = append(siblings, a)
		}
	}
	require.Len(t, siblings, 2)
	name, err := domain.ChildName(siblings, "researcher", "")
	require.NoError(t, err)
	assert.Equal(t, "researcher-3", name, "the closed child counts, and researcher-2 is taken")
	_, err = domain.ChildName(siblings, "researcher", "dns-ttl")
	assert.True(t, domain.HasCode(err, domain.CodeDuplicateName), "a closed child keeps its name")
}
