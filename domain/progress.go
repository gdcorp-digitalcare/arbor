package domain

import "encoding/json"

// What a turn's failures are counted against (docs/model.md "Crashes and
// retries"): the turn's progress. A step made progress when it committed
// and it is no crash marker and its notes do not say otherwise (NoteNoProgress:
// an empty completion). The store's FailedTurns is the total of a turn's
// resumed epochs; the park and the retry attempt read the failures since
// the last progressing step, so a turn that keeps moving is not parked by
// the total, and one that moves nowhere is, however its steps are spread
// over its epochs.

// StepRef names a committed step of an actor.
type StepRef struct {
	Epoch int64
	Step  int
}

// CrashMarkerOf says whether e, an entry of an actor's own ledger, is the
// turn_crashed event a marker step carries (TurnCrashedMarked: the ending
// node's record of a crash), and names the step that wrote it. A marker is
// no progress by what it is, whatever notes its step has.
func CrashMarkerOf(e ActorEntry) (StepRef, bool) {
	if e.Entry != EntryEvent || e.Type != LedgerEventTurnCrashed {
		return StepRef{}, false
	}
	var p TurnCrashedPayload
	if json.Unmarshal(e.Body, &p) != nil || p.Recorded != TurnCrashedMarked {
		return StepRef{}, false
	}
	return StepRef{Epoch: e.Epoch, Step: e.Step}, true
}

// StepProgressed says whether s, a step of an open turn, made progress:
// it is no crash marker (markers, the steps of the turn that wrote one:
// CrashMarkerOf) and its notes do not say otherwise (NoteNoProgress).
func StepProgressed(s TurnStep, markers map[StepRef]bool) bool {
	if markers[StepRef{Epoch: s.Epoch, Step: s.Step}] {
		return false
	}
	for _, n := range s.Notes {
		if n.Type == NoteNoProgress {
			return false
		}
	}
	return true
}

// lastProgress is the index in resume of the newest progressing step, -1
// when none.
func lastProgress(resume []TurnStep, markers map[StepRef]bool) int {
	for i := len(resume) - 1; i >= 0; i-- {
		if StepProgressed(resume[i], markers) {
			return i
		}
	}
	return -1
}

// FailuresSince is how many failures the open turn has had since its last
// progressing step. failedTurns, the store's total, counts every claim that
// resumed the turn (one for each epoch after the turn's first step, whether
// or not that epoch committed a step); the claims of the epochs up to the
// progressing step's epoch are behind the progress, so they come off: the
// progressing step's epoch less the epoch of the turn's first step. A crash
// that committed no step is in the total all the same, since the next
// claim resumed the turn. With no progressing step it is failedTurns whole.
func FailuresSince(resume []TurnStep, markers map[StepRef]bool, failedTurns int) int {
	i := lastProgress(resume, markers)
	if i < 0 {
		return failedTurns
	}
	return max(0, failedTurns-int(resume[i].Epoch-resume[0].Epoch))
}

// RetryAttemptSince is the attempt a provider park of the open turn
// stages: one more than the highest retry wake consumed since its last
// progressing step (by a step of resume, which carries NoteRetry, or in the
// claimed batch), or 1 when none.
func RetryAttemptSince(resume []TurnStep, markers map[StepRef]bool, claimed []Message) int {
	n := 0
	for _, m := range claimed {
		if p, ok := IsRetryWake(m); ok && p.Attempt > n {
			n = p.Attempt
		}
	}
	for _, s := range resume[lastProgress(resume, markers)+1:] {
		for _, note := range s.Notes {
			if note.Type != NoteRetry {
				continue
			}
			var p struct {
				Attempt int `json:"attempt"`
			}
			if json.Unmarshal(note.Body, &p) == nil && p.Attempt > n {
				n = p.Attempt
			}
		}
	}
	return n + 1
}
