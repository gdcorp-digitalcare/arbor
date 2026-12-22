package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// An outside identity's listing is narrowed to the apps its token names
// (the audience claim, docs/2026-11-11-design-identity.md §4.4): its own sessions of
// those apps, newest first across them and within the limit; naming
// another app is the claim's refusal; a lookup by id of another app's
// session finds none. The node's own caller of the same subject lists
// every app's, as before.
func TestFindSessionsMineIsNarrowedToTheTokensApps(t *testing.T) {
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	at := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	const subject = "user:95c9"
	for i, s := range []struct{ id, app string }{{"d1", "demo"}, {"k1", "desk"}, {"o1", "ops"}, {"d2", "demo"}, {"k2", "desk"}} {
		created := at.Add(time.Duration(i) * time.Minute)
		require.NoError(t, coord.CreateSession(ctx, domain.Session{ID: s.id, Definition: domain.Definition{App: s.app, Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: created,
			Participants: []domain.Participant{{ID: "p1", Role: "customer", Subject: subject, Audience: "member", JoinedAt: created}}},
			[]domain.Agent{{ID: s.id + "-a1", SessionID: s.id, DefinitionURN: s.app + ":root:1", Status: domain.AgentRunning, State: []byte(`{}`), CreatedAt: created}}, nil, nil))
	}
	uc := usecase.FindSessions{Coord: coord}
	ids := func(ss []domain.Session) []string {
		out := []string{}
		for _, s := range ss {
			out = append(out, s.ID)
		}
		return out
	}
	outside := func(apps ...string) context.Context {
		return domain.WithIdentity(ctx, domain.Identity{Subject: subject, Audience: "member", Issuer: "https://id.example.test/t/1", Apps: apps,
			Scopes: []string{domain.ScopeSessionsRead}})
	}

	got, err := uc.Find(outside("demo"), usecase.FindSessionsQuery{Mine: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"d2", "d1"}, ids(got), "one app: its sessions only")

	got, err = uc.Find(outside("demo", "desk"), usecase.FindSessionsQuery{Mine: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"k2", "d2", "k1", "d1"}, ids(got), "two apps: both, newest first across them")
	got, err = uc.Find(outside("demo", "desk"), usecase.FindSessionsQuery{SessionFilter: domain.SessionFilter{Limit: 3}, Mine: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"k2", "d2", "k1"}, ids(got), "the limit counts the listing across its apps")
	got, err = uc.Find(outside("demo", "desk"), usecase.FindSessionsQuery{SessionFilter: domain.SessionFilter{Limit: 2, After: &domain.SessionCursor{CreatedAt: at.Add(3 * time.Minute), ID: "d2"}}, Mine: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"k1", "d1"}, ids(got), "a page continues across its apps from the cursor")

	got, err = uc.Find(outside("demo", "desk"), usecase.FindSessionsQuery{SessionFilter: domain.SessionFilter{App: "desk"}, Mine: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"k2", "k1"}, ids(got), "naming one of its apps")

	_, err = uc.Find(outside("demo"), usecase.FindSessionsQuery{SessionFilter: domain.SessionFilter{App: "ops"}, Mine: true})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	assert.Equal(t, domain.CodeAppClaim, domain.As(err).Details[0].Code)

	got, err = uc.Find(outside("demo"), usecase.FindSessionsQuery{Mine: true, ID: "o1"})
	require.NoError(t, err)
	assert.Empty(t, got, "a lookup by id of another app's session finds none")
	got, err = uc.Find(outside("demo"), usecase.FindSessionsQuery{Mine: true, ID: "d1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"d1"}, ids(got))

	// an outside identity naming no app lists nothing
	got, err = uc.Find(outside(), usecase.FindSessionsQuery{Mine: true})
	require.NoError(t, err)
	assert.Empty(t, got, "an outside token for no app stands at none")

	// the node's own caller of the same subject: every app's
	own := domain.WithIdentity(ctx, domain.Identity{Subject: subject, Audience: "member"})
	got, err = uc.Find(own, usecase.FindSessionsQuery{Mine: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"k2", "d2", "o1", "k1", "d1"}, ids(got))
}
