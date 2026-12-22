package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// ledgerDown is the memory store with its session-ledger read
// (LedgerSince) failing as unavailable while armed: the read the door
// makes to find the answer stored for a held call.
type ledgerDown struct {
	*memory.CoordinationStore
	armed atomic.Bool
}

func (l *ledgerDown) LedgerSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	if l.armed.Load() {
		return nil, domain.Unavailable("store unavailable: LedgerSince (injected)", nil)
	}
	return l.CoordinationStore.LedgerSince(ctx, sessionID, afterPos, limit)
}

// decideConsuming claims agentID and commits the answering turn's first
// step: the due messages consumed, the decision notes, no final step.
func (e *env) decideConsuming(t *testing.T, agentID string, notes ...domain.Note) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, agentID, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: seqs, Notes: notes}}, e.clock.Now()))
}

// A store that cannot be read while the door looks for a held call's
// stored answer is the store's failure, unavailable and retryable, never a
// refusal of the answer: after the decision committed (the stored answer
// read among the messages the deciding step consumed) and at the door's
// read-back after its insert.
func TestPostMessage_TheStoredAnswersReadFailingIsUnavailable(t *testing.T) {
	for _, decided := range []bool{true, false} {
		name := "at the read-back after the insert"
		if decided {
			name = "after the decision committed"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			created := e.createCare(t, customer)
			one := created.Roots["one"]
			e.bootAgent(t, one)
			e.holdCallsAsCommitted(t, one, domain.HeldCall{CallID: "c1", Tool: "pick_delivery_slot", Reason: domain.HoldClient})
			down := &ledgerDown{CoordinationStore: e.coord}
			post := usecase.PostMessage{Coord: down, Clock: e.clock, IDs: e.ids}
			answer := func(slot string) error {
				_, err := call(as(customer), e.coord, created.Session.ID, "", post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent,
					Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"c1","result":{"slot":"` + slot + `"}}`)})
				return err
			}
			require.NoError(t, answer("mon"))
			if decided {
				e.decideConsuming(t, one, decisionNote(domain.LedgerEventCallAnswered, "c1"))
			}
			down.armed.Store(true)
			for _, slot := range []string{"mon", "fri"} {
				err := answer(slot)
				require.Error(t, err)
				assert.True(t, domain.HasCode(err, "unavailable"), "the store's failure, not a refusal: %v", err)
				assert.True(t, domain.IsRetryable(err), "%v", err)
			}
			down.armed.Store(false)
			err := answer("fri")
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, domain.CodeNoPendingCall), "with the store back, the second answer is refused: %v", err)
		})
	}
}
