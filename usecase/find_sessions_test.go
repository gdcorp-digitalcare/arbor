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

func TestFindSessionsValidatesTheFilter(t *testing.T) {
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	at := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	require.NoError(t, coord.CreateSession(ctx, domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0", Params: []byte(`{}`)}, Status: domain.SessionRunning, Labels: map[string]string{"channel": "web"}, CreatedAt: at},
		[]domain.Agent{{ID: "a1", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}}, nil, nil))
	uc := usecase.FindSessions{Coord: coord}

	got, err := uc.Do(ctx, domain.SessionFilter{Labels: map[string]string{"channel": "web"}, Status: domain.SessionRunning})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "s1", got[0].ID)

	_, err = uc.Do(ctx, domain.SessionFilter{Status: "paused"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), err.Error())
	_, err = uc.Do(ctx, domain.SessionFilter{Limit: 5000})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), err.Error())
}

// "My sessions": Mine lists only the sessions where the caller is a
// present participant, newest first, within the rest of the filter and its
// limit; one the caller left is no longer theirs; anonymous has no list.
func TestFindSessionsMine(t *testing.T) {
	r := newRPG(t) // customer and stranger joined as players
	other, err := r.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg"})
	require.NoError(t, err)
	joined, err := call(as(customer), r.join.Coord, other.Session.ID, "", r.join.Do, usecase.JoinParticipantCmd{Role: "player"})
	require.NoError(t, err)
	r.clock.Advance(time.Second)
	third, err := r.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg"})
	require.NoError(t, err)

	uc := usecase.FindSessions{Coord: r.coord}
	ids := func(ss []domain.Session) []string {
		out := []string{}
		for _, s := range ss {
			out = append(out, s.ID)
		}
		return out
	}
	mine, err := uc.Find(as(customer), usecase.FindSessionsQuery{SessionFilter: domain.SessionFilter{App: "rpg"}, Mine: true})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{r.sid, other.Session.ID}, ids(mine))
	assert.NotContains(t, ids(mine), third.Session.ID, "a session the caller never joined")

	theirs, err := uc.Find(as(stranger), usecase.FindSessionsQuery{Mine: true})
	require.NoError(t, err)
	assert.Equal(t, []string{r.sid}, ids(theirs))

	one, err := uc.Find(as(customer), usecase.FindSessionsQuery{SessionFilter: domain.SessionFilter{Limit: 1}, Mine: true})
	require.NoError(t, err)
	assert.Len(t, one, 1, "the limit counts the caller's sessions")

	all, err := uc.Do(as(employee), domain.SessionFilter{App: "rpg"})
	require.NoError(t, err)
	assert.Len(t, all, 3, "without Mine: the operator's listing, unchanged")

	leave := usecase.LeaveParticipant{Coord: r.coord, Clock: r.clock, IDs: r.ids}
	_, err = call(as(customer), leave.Coord, other.Session.ID, "", leave.Do, usecase.LeaveParticipantCmd{ParticipantID: joined.ID})
	require.NoError(t, err)
	mine, err = uc.Find(as(customer), usecase.FindSessionsQuery{Mine: true})
	require.NoError(t, err)
	assert.Equal(t, []string{r.sid}, ids(mine), "a session the caller left is no longer theirs")

	_, err = uc.Find(as(domain.Anonymous()), usecase.FindSessionsQuery{Mine: true})
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "%v", err)
	_, err = uc.Find(as(customer), usecase.FindSessionsQuery{SessionFilter: domain.SessionFilter{Status: "nope"}, Mine: true})
	assert.True(t, domain.HasCode(err, "req.invalid"), "the filter is validated either way: %v", err)
}

// ID keeps the one session of that id when the rest of the filter keeps it,
// whatever its status when none is named; an id of no session is an empty
// listing; a bound caller's lookup is its partition's.
func TestFindSessionsByID(t *testing.T) {
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	at := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	for _, s := range []domain.Session{
		{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0", Params: []byte(`{}`)}, Status: domain.SessionClosed, CreatedAt: at},
		{ID: "s2", Definition: domain.Definition{App: "desk", Release: "1.0.0", Params: []byte(`{}`), Partition: "acme"}, Status: domain.SessionRunning, CreatedAt: at},
	} {
		require.NoError(t, coord.CreateSession(ctx, s,
			[]domain.Agent{{ID: s.ID + "-a1", SessionID: s.ID, DefinitionURN: s.App + ":front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}}, nil, nil))
	}
	uc := usecase.FindSessions{Coord: coord}
	got, err := uc.Find(ctx, usecase.FindSessionsQuery{ID: "s1"})
	require.NoError(t, err)
	require.Len(t, got, 1, "a closed session is found by its id")
	assert.Equal(t, "care", got[0].App)

	got, err = uc.Find(ctx, usecase.FindSessionsQuery{ID: "s1", SessionFilter: domain.SessionFilter{App: "desk"}})
	require.NoError(t, err)
	assert.Empty(t, got, "the rest of the filter holds")
	got, err = uc.Find(ctx, usecase.FindSessionsQuery{ID: "nope"})
	require.NoError(t, err)
	assert.Empty(t, got)

	bound := domain.WithIdentity(ctx, domain.Identity{Subject: "op", Audience: domain.AudienceEmployee, Partition: "acme"})
	got, err = uc.Find(bound, usecase.FindSessionsQuery{ID: "s1"})
	require.NoError(t, err)
	assert.Empty(t, got, "outside the claim")
	got, err = uc.Find(bound, usecase.FindSessionsQuery{ID: "s2"})
	require.NoError(t, err)
	assert.Len(t, got, 1)
}
