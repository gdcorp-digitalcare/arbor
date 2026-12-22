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

// A participant's own listing (Mine) reads each session as every other
// session read does (GetSession, the roots, the outbox: domain.ReadFilter):
// no spend, no grants, no params unless the caller reads the session's
// ledger (review of 9703aa0, finding 6: the rows came back whole and only
// the HTTP edge took the spend off). The listing says, per row, whether
// the caller reads its spend, so no consumer judges it again.
func TestFindSessionsMineReadsEachRowAsTheCallerReadsIt(t *testing.T) {
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	at := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	gm := domain.Identity{Subject: "gm-1", Audience: domain.AudienceCustomer}
	ses := domain.Session{ID: "s1",
		Definition: domain.Definition{App: "rpg", Release: "1.0.0", Params: []byte(`{"vars":{"api_key":"sekrit"},"may":{"gm":["ledger.read"]}}`)},
		Status:     domain.SessionRunning, CreatedAt: at,
		Participants: []domain.Participant{
			{ID: "p1", Role: "player", Subject: customer.Subject, Audience: customer.Audience, JoinedAt: at},
			{ID: "p2", Role: "gm", Subject: gm.Subject, Audience: gm.Audience, JoinedAt: at},
		},
		Meter:  domain.Meter{domain.CounterCostMicros: 1234, domain.CounterModelCalls: 7},
		Caps:   []domain.Cap{domain.AllowanceCap(1_000_000)},
		Grants: []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "player"}, Actions: []domain.Action{domain.ActionPost}}},
	}
	require.NoError(t, coord.CreateSession(ctx, ses,
		[]domain.Agent{{ID: "a1", SessionID: "s1", DefinitionURN: "rpg:table:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}}, nil, nil))
	uc := usecase.FindSessions{Coord: coord}

	mine, err := uc.Find(as(customer), usecase.FindSessionsQuery{Mine: true})
	require.NoError(t, err)
	require.Len(t, mine, 1)
	got := mine[0]
	assert.Equal(t, "s1", got.ID)
	assert.Empty(t, got.Meter, "a player reads no spend")
	assert.Empty(t, got.Caps)
	assert.Empty(t, got.Grants, "nor the grants")
	assert.Empty(t, got.Params, "nor the params")

	listed, err := uc.List(as(customer), usecase.FindSessionsQuery{Mine: true})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.False(t, listed[0].Spend, "the listing says the player reads no spend")
	assert.Empty(t, listed[0].Session.Meter)

	// a role granted ledger.read reads the row whole, spend included
	listed, err = uc.List(as(gm), usecase.FindSessionsQuery{Mine: true})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.True(t, listed[0].Spend)
	assert.Equal(t, int64(1234), listed[0].Session.Meter.Get(domain.CounterCostMicros))
	assert.Len(t, listed[0].Session.Caps, 1)
	assert.Empty(t, listed[0].Session.Params, "a listing carries no params")

	// the operators' listing reads spend
	listed, err = uc.List(as(employee), usecase.FindSessionsQuery{})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.True(t, listed[0].Spend)
	assert.Empty(t, listed[0].Session.Params, "a listing carries no params")
	whole, err := uc.Do(as(employee), domain.SessionFilter{})
	require.NoError(t, err)
	assert.Equal(t, ses.Params, whole[0].Params, "the operator's Find reads the row as stored")
}
