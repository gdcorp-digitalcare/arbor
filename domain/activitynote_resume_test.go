package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A resuming turn's first commit carries the crash record of the turn it
// resumes (recorded "resume"); the rule applies it before the step
// (CrashBeforeStep), so a final resumed step ends the one activity, and the
// actor is idle after it.
func TestAResumedTurnsCrashRecordAppliesBeforeItsStep(t *testing.T) {
	var s ActivityState
	s.Step("a", ActivityStep{Epoch: 1, FirstStep: true}) // a turn cut after its first step
	require.Equal(t, 1, s.N)
	require.True(t, s.Open())
	resumed := ActivityEvent{Kind: LedgerEventTurnCrashed, Crash: TurnCrashedPayload{Epoch: 1, Step: 1, Recorded: CrashRecordedResume}}
	require.True(t, CrashBeforeStep(resumed))
	s.Commit("a", ActivityStep{Epoch: 2, FirstStep: true, Final: true}, []ActivityEvent{resumed})
	assert.Equal(t, 1, s.N, "no activity of the crash's own")
	assert.Equal(t, int64(1), s.Epoch)
	assert.False(t, s.Open(), "the resumed turn ended it")
}

// A turn that crashed before its first step, resumed: its crash begins the
// activity at the crashed turn's epoch, and the resuming step is in it.
func TestAResumedCrashBeforeAnyStepBeginsTheActivityAtItsEpoch(t *testing.T) {
	var s ActivityState
	resumed := ActivityEvent{Kind: LedgerEventTurnCrashed, Crash: TurnCrashedPayload{Epoch: 3, Recorded: CrashRecordedResume}}
	s.Commit("a", ActivityStep{Epoch: 4, FirstStep: true, Final: true}, []ActivityEvent{resumed})
	assert.Equal(t, 1, s.N)
	assert.Equal(t, int64(3), s.Epoch, "the crashed turn's")
	assert.False(t, s.Open())
}

// A crash marker the ending node committed (recorded "crash") is its own
// commit's fact, applied after the step as every other published fact.
func TestACrashMarkerAppliesAfterItsStep(t *testing.T) {
	var s ActivityState
	marker := ActivityEvent{Kind: LedgerEventTurnCrashed, Crash: TurnCrashedPayload{Epoch: 1, Recorded: CrashRecordedCrash}}
	assert.False(t, CrashBeforeStep(marker))
	s.Commit("a", ActivityStep{Epoch: 1, FirstStep: true}, []ActivityEvent{marker}) // a marker is no final step
	assert.Equal(t, 1, s.N)
	assert.True(t, s.Open(), "the crash holds it open")
}
