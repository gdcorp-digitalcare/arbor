package sqlite_test

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/sqlite"
)

// farClock reads a far-off instant and jumps an hour on every reading: a
// clock no caller's now could be mistaken for.
type farClock struct {
	mu    sync.Mutex
	now   time.Time
	reads int
}

func (c *farClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	c.now = c.now.Add(time.Hour)
	return c.now
}

// storyRead runs one representative story on s with every now given by
// the caller (a session and its actor created, a message inserted, a claim,
// a commit, a renewal, a lease released) and reads everything back: the
// session, its actors, the whole snapshot, the ledger, the steps.
func storyRead(t *testing.T, s *sqlite.Store) string {
	t.Helper()
	ctx := context.Background()
	seedSession(t, s)
	at := at0.Add(time.Minute)
	_, _, err := s.InsertMessage(ctx, domain.Message{ID: "m1", SessionID: "s1", ToAgent: "a1", Kind: domain.KindUserMsg, Payload: []byte(`{"text":"hi"}`), DeliverAt: at, CreatedAt: at}, at)
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, "a1", "n1", time.Minute, at.Add(time.Second))
	require.NoError(t, err)
	require.True(t, ok)
	consumed := make([]int64, 0, len(c.Due))
	for _, m := range c.Due {
		consumed = append(consumed, m.Seq)
	}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{
		Recorded: []byte(`[{"type":"message","role":"assistant","content":"hello"}]`), Consumed: consumed, Status: domain.AgentRunning,
		Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: "a1", Epoch: c.Agent.Epoch, Kind: "reply", Payload: []byte(`{"text":"hello"}`)})},
	}}, at.Add(2*time.Second)))
	_, err = s.RenewLeases(ctx, "n1", []string{"a1"}, time.Minute, at.Add(3*time.Second))
	require.NoError(t, err)
	require.NoError(t, s.ReleaseLease(ctx, "a1", c.Agent.Epoch))

	ses, err := s.GetSession(ctx, "s1")
	require.NoError(t, err)
	agents, err := s.ListAgents(ctx, "s1")
	require.NoError(t, err)
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{"s1"}, Ledger: true, Steps: true, Outside: true, Bindings: true, Wakes: true})
	require.NoError(t, err)
	ledger, err := s.LedgerSince(ctx, "s1", 0, 0)
	require.NoError(t, err)
	steps, err := s.LoadSteps(ctx, "a1", c.Agent.Epoch)
	require.NoError(t, err)
	raw, err := json.Marshal(map[string]any{"session": ses, "agents": agents, "snapshot": snap, "ledger": ledger, "steps": steps})
	require.NoError(t, err)
	return string(raw)
}

// The store's clock measures its calls and nothing else: a store whose
// clock reads 2099 and jumps on every reading answers the same story with
// the same bytes as a store with no clock, every time in them the caller's;
// and the clock was read (the measurements ran).
func TestTheStoresClockReachesNoRowAndNoAnswer(t *testing.T) {
	far := &farClock{now: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)}
	timed, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"), sqlite.WithClock(far), sqlite.WithLongWait(time.Nanosecond))
	require.NoError(t, err)
	t.Cleanup(func() { _ = timed.Close() })
	bare, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = bare.Close() })

	got, want := storyRead(t, timed), storyRead(t, bare)
	assert.JSONEq(t, want, got, "the clock changed nothing the store wrote or answered")
	assert.NotContains(t, got, "2099", "no reading of the store's clock in a row or an answer")
	assert.NotContains(t, got, "2100")
	assert.Contains(t, got, at0.Add(time.Minute+2*time.Second).Format(time.RFC3339Nano), "the commit's now is the caller's")
	far.mu.Lock()
	reads := far.reads
	far.mu.Unlock()
	assert.Positive(t, reads, "the store measured its calls by the clock")
}

// Structurally: the store's clock (options.clock, calls.clock) is set at
// open and read in contention.go alone.
func TestTheStoresClockIsReadOnlyByItsMeasurements(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	var uses []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "contention.go" {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		ast.Inspect(file, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "clock" {
				uses = append(uses, fset.Position(sel.Pos()).String())
			}
			return true
		})
	}
	require.Len(t, uses, 2, "only open's assignment (s.calls.clock = o.clock) outside contention.go: %v", uses)
	for _, u := range uses {
		assert.True(t, strings.HasPrefix(u, "sqlite.go:"), u)
	}
}
