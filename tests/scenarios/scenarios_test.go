package scenarios_test

import (
	"testing"

	"github.com/loaapp/arbor/arbortest"
)

// The end-to-end scenarios (docs/model.md §7 "Test coverage"): each a
// self-contained story on a real node with the scripted model, run on every
// store the node can boot on. Unit runs cover the in-memory stores and
// SQLite; scenarios_integration_test.go runs the same stories on Postgres
// (embedded) and Redis (miniredis). A story that passes on one store and
// fails on another is a store difference, which the contract suite should
// have caught.

// booter boots a node for a scenario on one store, with the scenario's
// options (its responder, its config).
type booter func(t *testing.T, opts ...arbortest.Option) *arbortest.Node

// scenario is one story.
type scenario struct {
	name string
	run  func(t *testing.T, boot booter)
}

// scenarios are the stories, in the order they run.
func scenarios() []scenario {
	return []scenario{
		{"ParkRetryAndUnpark", scnParkRetryAndUnpark},
		{"ASettingsWriteWithAHostilePatternIsRefused", scnASettingsWriteWithAHostilePatternIsRefused},
		{"EmptyCompletionsFailTheTurnAndItIsRetried", scnEmptyCompletionsFailTheTurnAndItIsRetried},
		{"EmptyCompletionsAfterAToolDoNotRunItAgain", scnEmptyCompletionsAfterAToolDoNotRunItAgain},
		{"LengthCutsFailTheTurnAndItIsRetried", scnLengthCutsFailTheTurnAndItIsRetried},
		{"AnAlwaysEmptyModelParks", scnAnAlwaysEmptyModelParks},
		{"AnAlwaysCutModelParks", scnAnAlwaysCutModelParks},
		{"AnAlwaysUnavailableModelParks", scnAnAlwaysUnavailableModelParks},
		{"ProgressIsNotParkedByTheTotalOfFailures", scnProgressIsNotParkedByTheTotalOfFailures},
		{"FailuresOfBothKindsCountTogether", scnFailuresOfBothKindsCountTogether},
		{"AToolThatAlwaysFailsIsBounded", scnAToolThatAlwaysFailsIsBounded},
		{"AToolThatAlwaysFailsWithTheSameCallIsStopped", scnAToolThatAlwaysFailsWithTheSameCallIsStopped},
		{"Caps", scnCaps},
		{"CapStopCuts", scnCapStopCuts},
		{"CapStopCutsAModelCall", scnCapStopCutsAModelCall},
		{"CapStopHoldsPastADeadLease", scnCapStopHoldsPastADeadLease},
		{"CapsByDefinition", scnCapsByDefinition},
		{"UserMessageReferencesArtifacts", scnUserMessageReferencesArtifacts},
		{"ModelAndCapsByDefinitionReachAChild", scnModelAndCapsByDefinitionReachAChild},
		{"ResumeAcrossTwoCrashes", scnResumeAcrossTwoCrashes},
		{"CrashBackoff", scnCrashBackoff},
		{"Invites", scnInvites},
		{"DelegationByHeader", scnDelegationByHeader},
		{"OutboxRebuild", scnOutboxRebuild},
		{"RetentionSweep", scnRetentionSweep},
		{"ForkWithModules", scnForkWithModules},
		{"ForkCopiesModuleStateAsOfThePosition", scnForkCopiesModuleStateAsOfThePosition},
		{"ForkStartsFromTheActorsStateAtThePoint", scnForkStartsFromTheActorsStateAtThePoint},
		{"AForkOwnsItsStateDocumentsPastItsOriginsPurge", scnAForkOwnsItsStateDocumentsPastItsOriginsPurge},
		{"AnImportedPrefixStartsFromTheActorsStateAtThePoint", scnAnImportedPrefixStartsFromTheActorsStateAtThePoint},
		{"AForkBeforeAnActorsFirstStepStartsFromItsBootState", scnAForkBeforeAnActorsFirstStepStartsFromItsBootState},
		{"AForkOfAnOpenActivityOwesItsOwnChildren", scnAForkOfAnOpenActivityOwesItsOwnChildren},
		{"AnImportOfAnOpenActivityOwesItsOwnChildren", scnAnImportOfAnOpenActivityOwesItsOwnChildren},
		{"ReplayOntoARevision", scnReplayOntoARevision},
		{"ReplayAnHourLongTimer", scnReplayAnHourLongTimer},
		{"ReplayACandidateWithNoTimer", scnReplayACandidateWithNoTimer},
		{"ReplayAnApprovalTimeout", scnReplayAnApprovalTimeout},
		{"ReplayAJoinTimeout", scnReplayAJoinTimeout},
		{"ReplayATimerAtHalfTheDelay", scnReplayATimerAtHalfTheDelay},
		{"ReplayATimerAtDoubleTheDelay", scnReplayATimerAtDoubleTheDelay},
		{"ReplayTwoTimersInOneGap", scnReplayTwoTimersInOneGap},
		{"ReplayFiresTheRealTimerAlone", scnReplayFiresTheRealTimerAlone},
		{"ReplayAClientCallThenAnApproval", scnReplayAClientCallThenAnApproval},
		{"ReplayAnApprovalThenAClientCall", scnReplayAnApprovalThenAClientCall},
		{"ReplayAClientCallAndAnApprovalHeldTogether", scnReplayAClientCallAndAnApprovalHeldTogether},
		{"ReplayThreeHeldCallsOfTwoKinds", scnReplayThreeHeldCallsOfTwoKinds},
		{"ReplayAClientCallLiveThenAnApproval", scnReplayAClientCallLiveThenAnApproval},
		{"ReplayAClientCallTheRecordAnswersThenAnApproval", scnReplayAClientCallTheRecordAnswersThenAnApproval},
		{"ReplayAClientCallTimedOutThenAnApproval", scnReplayAClientCallTimedOutThenAnApproval},
		{"ReplayWorkspaceCallsAndAnApproval", scnReplayWorkspaceCallsAndAnApproval},
		{"PanicOnceThenRetry", scnPanicOnceThenRetry},
		{"JoinThreeChildren", scnJoinThreeChildren},
		{"JoinUnderANarrowWakeOn", scnJoinUnderANarrowWakeOn},
		{"SDKBehaviors", scnSDKBehaviors},
		{"LeakGuardThroughATurn", scnLeakGuardThroughATurn},
		{"TerminateMidTurn", scnTerminateMidTurn},
		{"TerminateMidTurnInAChild", scnTerminateMidTurnInAChild},
		{"TerminateMidTurnInAnActor", scnTerminateMidTurnInAnActor},
		{"IngressTwoRoots", scnIngressTwoRoots},
		{"PartitionAddressJoins", scnPartitionAddressJoins},
		{"PartitionAddressInstances", scnPartitionAddressInstances},
		{"PeerInstances", scnPeerInstances},
		{"OverlayStory", scnOverlayStory},
		{"ConsoleDraftsThroughAnAgent", scnConsoleDraftsThroughAnAgent},
		{"ConsoleStagesAsTheSpeaker", scnConsoleStagesAsTheSpeaker},
		{"ConsoleStagesWithTheSpeakersOwnScopes", scnConsoleStagesWithTheSpeakersOwnScopes},
		{"ConsoleWritesAnApp", scnConsoleWritesAnApp},
		{"SeedCoding", scnSeedCoding},
		{"SeedDebounce", scnSeedDebounce},
	}
}

// runScenarios runs every scenario on the store boot opens.
func runScenarios(t *testing.T, boot booter) {
	for _, s := range scenarios() {
		t.Run(s.name, func(t *testing.T) { s.run(t, boot) })
	}
}

// inMemory boots on the in-memory stores (the harness's own).
func inMemory(t *testing.T, opts ...arbortest.Option) *arbortest.Node {
	t.Helper()
	return arbortest.New(t, opts...)
}

// onSQLite boots on SQLite (a fresh file per node) with the in-memory
// ephemeral and artifact stores: the local profile's kernel
// (arbortest.WithSQLite, which measures the store's queue for the dump).
func onSQLite(t *testing.T, opts ...arbortest.Option) *arbortest.Node {
	t.Helper()
	return arbortest.New(t, append(opts, arbortest.WithSQLite())...)
}

func TestScenariosInMemory(t *testing.T) { runScenarios(t, inMemory) }

func TestScenariosOnSQLite(t *testing.T) { runScenarios(t, onSQLite) }
