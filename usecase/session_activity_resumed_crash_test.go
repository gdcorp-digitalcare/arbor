package usecase

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A turn cut mid-way (its step 1.1 not final) is resumed at the next epoch,
// and the resuming turn's first step, final, carries the crash record of the
// turn it resumes (recorded "resume"), its row after the step's. The record
// belongs before the step (domain.CrashBeforeStep): one activity, the crash
// told in it, never a second activity begun by the crash once the resumed
// step left the actor idle (which reused the first one's id, front-1:1).
func TestAResumedTurnsCrashRecordIsToldInTheActivityItResumes(t *testing.T) {
	s, agents, _ := activityFixture()
	t0 := s.CreatedAt
	ops := activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s), s, agents)
	crashed, _ := json.Marshal(domain.TurnCrashedPayload{Epoch: 1, Step: 1, Reason: domain.TurnEndLeaseLost, Recorded: domain.CrashRecordedResume})
	rows := []domain.LedgerEntry{
		{Pos: 1, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: 1, Payload: json.RawMessage(`{"text":"count"}`), At: t0, ForkPoint: true},
		{Pos: 2, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: 1, Payload: json.RawMessage(`{"text":"count"}`), At: t0},
		{Pos: 3, Entry: domain.EntryStep, FromAgent: "front-1", At: t0, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 1, Processed: []int64{1}}, ForkPoint: true},
		{Pos: 4, Entry: domain.EntryStep, FromAgent: "front-1", At: t0, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 2, Step: 1, Final: true}},
		{Pos: 5, Entry: domain.EntryEvent, Kind: domain.LedgerEventTurnCrashed, FromAgent: "front-1", Epoch: 2, Payload: crashed, At: t0, ForkPoint: true},
	}
	b := ops.assemble(rows, nil)
	var front []Activity
	ids := map[string]int{}
	for _, ab := range b.activities().Each() {
		a := ab.public()
		ids[a.ID]++
		if a.Actor == "front-1" {
			front = append(front, a)
		}
	}
	for id, n := range ids {
		assert.Equal(t, 1, n, "activity id %s is one activity's", id)
	}
	require.Len(t, front, 1, "the resumed turn and its crash record are the one activity: %+v", front)
	crashes := 0
	for _, a := range front[0].Acts {
		if a.Kind == ActCrashed {
			crashes++
			assert.Equal(t, int64(5), a.Pos, "told at its own row")
		}
	}
	assert.Equal(t, 1, crashes, "the crash is told in it, once")
	assert.Equal(t, domain.ActivityID("front-1", 1), front[0].ID)
}
