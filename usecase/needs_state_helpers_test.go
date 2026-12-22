package usecase_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// countingStore counts the calls the views make of the kernel's store, by
// method: the methods a view or the calls reading may reach.
type countingStore struct {
	*memory.CoordinationStore
	mu sync.Mutex
	n  map[string]int
}

func (c *countingStore) count(m string) {
	c.mu.Lock()
	c.n[m]++
	c.mu.Unlock()
}

func (c *countingStore) reset() {
	c.mu.Lock()
	c.n = map[string]int{}
	c.mu.Unlock()
}

func (c *countingStore) snapshot() map[string]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]int{}
	for k, v := range c.n {
		out[k] = v
	}
	return out
}

func (c *countingStore) FindSessions(ctx context.Context, f domain.SessionFilter) ([]domain.Session, error) {
	c.count("FindSessions")
	return c.CoordinationStore.FindSessions(ctx, f)
}

func (c *countingStore) SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	c.count("SessionSnapshot")
	return c.CoordinationStore.SessionSnapshot(ctx, q)
}

func (c *countingStore) LedgerSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	c.count("LedgerSince")
	return c.CoordinationStore.LedgerSince(ctx, sessionID, afterPos, limit)
}

func (c *countingStore) GetSession(ctx context.Context, id string) (domain.Session, error) {
	c.count("GetSession")
	return c.CoordinationStore.GetSession(ctx, id)
}

func (c *countingStore) ListAgents(ctx context.Context, sessionID string) ([]domain.Agent, error) {
	c.count("ListAgents")
	return c.CoordinationStore.ListAgents(ctx, sessionID)
}

func (c *countingStore) GetAgent(ctx context.Context, id string) (domain.Agent, error) {
	c.count("GetAgent")
	return c.CoordinationStore.GetAgent(ctx, id)
}

func (c *countingStore) PeekDue(ctx context.Context, agentID string, now time.Time) ([]domain.Message, error) {
	c.count("PeekDue")
	return c.CoordinationStore.PeekDue(ctx, agentID, now)
}

func (c *countingStore) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	c.count("ActorLedger")
	return c.CoordinationStore.ActorLedger(ctx, sessionID, agentID, from, limit, backward)
}

// seedSessions opens n sessions of care; every `every`th has its root
// holding one client call (every 1: all of them). It returns the ids of
// the sessions with a held call.
func seedSessions(t *testing.T, e *env, n, every int) []string {
	t.Helper()
	e.publishCare(t)
	var held []string
	for i := 0; i < n; i++ {
		res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"greeting":true}`)})
		require.NoError(t, err)
		if i%every != 0 {
			continue
		}
		res = e.everyRoot(t, res)
		one := res.Roots["one"]
		e.bootAgent(t, one)
		e.holdCallsAsCommitted(t, one, domain.HeldCall{CallID: "c1", Tool: "pick_delivery_slot", Reason: domain.HoldClient, RequestedAt: e.clock.Now().Add(time.Duration(i) * time.Second)})
		held = append(held, res.Session.ID)
	}
	return held
}
