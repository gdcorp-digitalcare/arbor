package arbor_test

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
)

// model.md §7.2 "The step is the only unit" (decided 2026-10-03), through
// the real host, loop and runtime on the in-memory stores (the seed team
// app, commit_failure_test.go's harness): every commit carries what its step
// caused, and a step whose call ends the turn is the final one.

// commitSpy records every StepCommit the store is asked for (a fault that
// never fires: FailCommitWhen's match sees each commit).
type commitSpy struct {
	mu      sync.Mutex
	commits []domain.StepCommit
}

func spyOn(tm *cfTeam) *commitSpy {
	s := &commitSpy{}
	tm.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		s.mu.Lock()
		s.commits = append(s.commits, c)
		s.mu.Unlock()
		return false
	}, nil)
	return s
}

// answering is the commit of agent id that journals the result of a call
// to tool, or false.
func (s *commitSpy) answering(t *testing.T, id, tool string) (domain.StepCommit, bool) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.commits {
		if c.AgentID != id {
			continue
		}
		var items []domain.Item
		require.NoError(t, json.Unmarshal(c.Out.Recorded, &items), string(c.Out.Recorded))
		for _, it := range items {
			if it.Kind() == domain.ItemFunctionCallResult && it.Name == tool {
				return c, true
			}
		}
	}
	return domain.StepCommit{}, false
}

// The join's step is final: its commit journals the join's result and
// carries the join's record and deadline wake. close does not end the turn
// (the front answers after it): its commit carries the terminates.
func TestStepFinalTheJoinsStepCommitsFinalWithItsRecordAndWake(t *testing.T) {
	tm := cfBootTeam(t)
	gate := make(chan struct{})
	tm.model.SetResponder(cfResponder(gate))
	spy := spyOn(tm)

	tm.say("When was War and Peace published, and who translated the first English Don Quixote?")
	tm.waitFor("the join's commit", func() bool { _, ok := spy.answering(t, tm.front, "join"); return ok })
	c, _ := spy.answering(t, tm.front, "join")
	assert.True(t, c.Out.Done, "the join's step is the turn's final step")
	join, pending := domain.JoinOf(c.Out.State)
	require.True(t, pending, "its state carries the join")
	assert.Len(t, join.Children, 2)
	wakes := 0
	for _, m := range domain.SentMessages(c.Out.Send) {
		if domain.IsJoinTimeout(m) {
			wakes++
		}
	}
	assert.Equal(t, 1, wakes, "its messages carry the join's deadline wake")

	close(gate)
	tm.waitFor("the combined answer and closed children", tm.done)
	cl, ok := spy.answering(t, tm.front, "close")
	require.True(t, ok)
	assert.False(t, cl.Out.Done, "close does not end the turn")
	assert.Len(t, domain.SentTerminates(cl.AgentID, cl.Out.Send), 2, "the children close with the close's result")
}

// The resume rule's reply half: the front's reply is journaled (its model
// response committed) and the final step carrying its row fails. The
// resumed turn re-emits the journaled reply without a model call, in one
// commit, and the reply row lands once.
func TestStepFinalALostReplyStepIsReemittedWithoutAModelCall(t *testing.T) {
	tm := cfBootTeam(t)
	const hello = "Hello, reader: we open at nine."
	tm.model.SetResponder(func(model.Request) scripted.Reply { return scripted.Text(hello) })
	tm.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		for _, e := range domain.SentOutbox(c.Out.Send) {
			if c.AgentID == tm.front && c.Out.Done && e.Kind == "reply" {
				return true
			}
		}
		return false
	},
		domain.Internal("store: deadlock detected (injected)", nil))

	tm.say("When do you open?")
	replies := func() int {
		n := 0
		for _, e := range tm.ledger() {
			if e.Entry == "outbox" && e.Kind == "reply" {
				n++
			}
		}
		return n
	}
	finalEpoch := func() bool {
		a, err := tm.coord.GetAgent(tm.ctx, tm.front)
		require.NoError(t, err)
		st, err := tm.coord.LoadSteps(tm.ctx, tm.front, a.Epoch)
		require.NoError(t, err)
		return len(st) > 0 && st[len(st)-1].Final
	}
	tm.waitFor("the reply and the resumed turn's final step", func() bool { return replies() > 0 && len(tm.crashed(tm.front)) > 0 && finalEpoch() })

	assert.Equal(t, 1, tm.requests(cfFront, ""), "the model answered once; the resumed turn did not ask it again")
	assert.Equal(t, 1, replies(), "the reply row landed once")
	require.Len(t, tm.crashed(tm.front), 1, "the lost turn is on the record")
	a, err := tm.coord.GetAgent(tm.ctx, tm.front)
	require.NoError(t, err)
	resumed, err := tm.coord.LoadSteps(tm.ctx, tm.front, a.Epoch)
	require.NoError(t, err)
	require.Len(t, resumed, 1, "the resumed turn committed exactly one step")
	assert.True(t, resumed[0].Final)
}
