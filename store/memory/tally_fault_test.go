package memory

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A tally the store fails (FailNext("TallySessions")) counts nothing and is
// unavailable and retryable; made again, it lands. A store that is down and
// a caller that gave up refuse it as every read.
func TestFailNextTallySessions(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	s := NewCoordinationStore()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	root := domain.Agent{ID: "s1-root", SessionID: "s1", DefinitionURN: "care:one:1", Status: domain.AgentRunning, MaxLifetimeAt: t0.Add(2 * time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	f, q := domain.SessionFilter{App: "care", Now: t0}, domain.TallyQuery{Counts: true}

	s.FailNext("TallySessions", nil)
	_, err := s.TallySessions(ctx, f, q)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	got, err := s.TallySessions(ctx, f, q)
	require.NoError(t, err)
	assert.Equal(t, 1, got.Total, "made again, it lands")

	dead, cancel := context.WithCancel(ctx)
	cancel()
	_, err = s.TallySessions(dead, f, q)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	s.Unavailable(true)
	_, err = s.TallySessions(ctx, f, q)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
}
