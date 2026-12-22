package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

func step(epoch int64, n int, notes ...Note) TurnStep {
	return TurnStep{Epoch: epoch, Step: n, Notes: notes}
}

func retryWake(attempt int) Message {
	p, _ := json.Marshal(RetryPayload{Kind: WakeRetry, Attempt: attempt})
	return Message{Kind: KindWake, Payload: p}
}

func marked(steps ...StepRef) map[StepRef]bool {
	m := map[StepRef]bool{}
	for _, s := range steps {
		m[s] = true
	}
	return m
}

func TestCrashMarkerOf(t *testing.T) {
	ev := func(typ, recorded string) ActorEntry {
		b, _ := json.Marshal(TurnCrashedPayload{Reason: TurnEndCrash, Recorded: recorded})
		return ActorEntry{Entry: EntryEvent, Type: typ, Epoch: 3, Step: 2, Body: b}
	}
	ref, ok := CrashMarkerOf(ev(LedgerEventTurnCrashed, TurnCrashedMarked))
	assert.True(t, ok)
	assert.Equal(t, StepRef{Epoch: 3, Step: 2}, ref)
	_, ok = CrashMarkerOf(ev(LedgerEventTurnCrashed, "resume"))
	assert.False(t, ok, "the event a resuming turn writes for a silent end is no marker step")
	_, ok = CrashMarkerOf(ev("park", TurnCrashedMarked))
	assert.False(t, ok)
}

func TestStepProgressedByWhatTheStepIs(t *testing.T) {
	assert.True(t, StepProgressed(step(2, 1), nil))
	assert.False(t, StepProgressed(step(2, 1), marked(StepRef{2, 1})), "a crash marker, with no note")
	assert.False(t, StepProgressed(step(2, 1, NoProgressNote("empty_completion")), nil))
}

// The store's FailedTurns counts every claim that found the turn open (one
// per epoch after its first step, whether or not that epoch committed a
// step); each row says what it counts and what FailuresSince reads.
func TestFailuresSinceTheLastProgressingStep(t *testing.T) {
	np := NoProgressNote("empty_completion")
	m := func(e int64, n int) StepRef { return StepRef{e, n} }
	for _, c := range []struct {
		name    string
		resume  []TurnStep
		markers map[StepRef]bool
		failed  int
		want    int
	}{
		{"no steps", nil, nil, 2, 2},
		{"a marker step after a progressing one", []TurnStep{step(2, 1), step(2, 2)}, marked(m(2, 2)), 1, 1},
		{"a 503 that commits no step: two claims, one step, a marker", []TurnStep{step(2, 1), step(2, 2)}, marked(m(2, 2)), 2, 2},
		{"a lease lost with no marker", []TurnStep{step(2, 1), step(2, 2)}, nil, 1, 1},
		{"no progress at all, markers and empty completions", []TurnStep{step(2, 1, np), step(3, 2), step(4, 3, np)}, marked(m(3, 2)), 3, 3},
		{"progress between: a marker, an epoch with no step, a progressing step, a crash", []TurnStep{step(2, 1), step(2, 2), step(4, 3)}, marked(m(2, 2)), 3, 1},
		{"progress between, the crash a marker", []TurnStep{step(2, 1), step(3, 2), step(3, 3)}, marked(m(3, 3)), 2, 1},
		{"no progress between: an empty completion, a no-step crash, a marker", []TurnStep{step(2, 1, np), step(2, 2), step(4, 3, np)}, marked(m(2, 2)), 3, 3},
		{"never below zero", []TurnStep{step(2, 1), step(3, 2), step(4, 3)}, nil, 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, FailuresSince(c.resume, c.markers, c.failed))
		})
	}
}

func TestRetryAttemptSinceTheLastProgressingStep(t *testing.T) {
	np := NoProgressNote("empty_completion")
	assert.Equal(t, 1, RetryAttemptSince(nil, nil, nil))
	assert.Equal(t, 3, RetryAttemptSince(nil, nil, []Message{retryWake(2)}), "a wake in the claimed batch")
	rs := []TurnStep{step(5, 1, RetryNote(2), np), step(5, 2, np), step(6, 3, np)}
	assert.Equal(t, 3, RetryAttemptSince(rs, nil, nil), "a wake consumed by a step that made no progress still counts")
	rs = []TurnStep{step(5, 1, RetryNote(2)), step(5, 2, np), step(6, 3, np)}
	assert.Equal(t, 1, RetryAttemptSince(rs, nil, nil), "a wake consumed by a progressing step is behind the progress")
	rs = []TurnStep{step(5, 1, RetryNote(2)), step(5, 2), step(6, 3, RetryNote(3), np)}
	assert.Equal(t, 4, RetryAttemptSince(rs, nil, nil))
}
