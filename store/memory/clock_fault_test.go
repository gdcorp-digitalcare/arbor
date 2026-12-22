package memory

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An advance of a session's clock that the store fails
// (FailNext("AdvanceClock")) moves nothing: no due, no offset, no fact, no
// notice; made again, it lands.
func TestFailNextAdvanceClock(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	s := NewCoordinationStore()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	root := domain.Agent{ID: "s1-root", SessionID: "s1", DefinitionURN: "care:one:1", Status: domain.AgentRunning, MaxLifetimeAt: t0.Add(2 * time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	_, _, err := s.InsertMessage(ctx, domain.Message{ID: "w", SessionID: "s1", ToAgent: root.ID, FromAgent: root.ID, Kind: domain.KindWake,
		Payload: json.RawMessage(`{}`), DeliverAt: t0.Add(time.Hour), CreatedAt: t0}, t0)
	require.NoError(t, err)
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	work, err := s.WatchWork(wctx)
	require.NoError(t, err)

	s.FailNext("AdvanceClock", nil)
	_, err = s.AdvanceClock(ctx, "s1", time.Hour, t0)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	due, err := s.PeekDue(ctx, root.ID, t0)
	require.NoError(t, err)
	assert.Empty(t, due, "the failed call applied nothing")
	got, err := s.GetSession(ctx, "s1")
	require.NoError(t, err)
	assert.Zero(t, got.ClockOffset)
	evs, err := s.LedgerEvents(ctx, "s1", []string{domain.LedgerEventClockAdvanced}, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, evs)
	select {
	case n := <-work:
		t.Fatalf("a failed call raised a notice: %+v", n)
	default:
	}

	adv, err := s.AdvanceClock(ctx, "s1", time.Hour, t0)
	require.NoError(t, err)
	assert.Equal(t, domain.ClockAdvance{Offset: time.Hour, Due: 1}, adv)
	select {
	case n := <-work:
		assert.Equal(t, root.ID, n.AgentID)
	case <-time.After(10 * time.Second):
		t.Fatal("no work notice")
	}
}
