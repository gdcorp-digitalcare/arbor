package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

func TestGetExchangeReadsTheRecordUnderTheReadGrant(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	coord, arts := memory.NewCoordinationStore(), memory.NewArtifactStore()
	ses := domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "care", Release: "1.0.0", Params: []byte(`{}`)},
		Status:     domain.SessionRunning,
		CreatedAt:  at,
		Grants:     []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "alice"}, Actions: []domain.Action{domain.ActionRead}}},
	}
	root := domain.Agent{ID: "root", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	require.NoError(t, coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	stored := domain.Exchange{V: 1, At: at, SessionID: "s1", AgentID: "root", Purpose: "generate", Request: json.RawMessage(`{"instructions":"x","items":[]}`)}
	raw, err := json.Marshal(stored)
	require.NoError(t, err)
	art, err := arts.Put(ctx, "s1", domain.ExchangeMIME, raw, "arbor.llm", at)
	require.NoError(t, err)
	other, err := arts.Put(ctx, "s1", "image/png", []byte("png"), "client", at)
	require.NoError(t, err)

	uc := usecase.GetExchange{Artifacts: arts}
	// An exchange is the journal (model.md §4 "What a participant reads"):
	// alice holds the session's read grant and is still refused; an
	// operator (sessions:read_all) reads it.
	_, err = call(domain.WithIdentity(ctx, domain.Identity{Subject: "alice", Audience: domain.AudienceCustomer}), coord, "s1", "", uc.Do, usecase.GetExchangeQuery{Ref: art.Ref})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a reader who is no operator: %v", err)
	alice := as(employee)

	x, err := call(alice, coord, "s1", "", uc.Do, usecase.GetExchangeQuery{Ref: art.Ref})
	require.NoError(t, err)
	assert.Equal(t, art.Ref, x.Ref, "the record answers with its ref")
	assert.Equal(t, "generate", x.Purpose)
	assert.JSONEq(t, string(stored.Request), string(x.Request))

	_, err = call(domain.WithIdentity(ctx, domain.Identity{Subject: "bob", Audience: domain.AudienceCustomer}), coord, "s1", "", uc.Do, usecase.GetExchangeQuery{Ref: art.Ref})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)

	_, err = call(alice, coord, "s1", "", uc.Do, usecase.GetExchangeQuery{Ref: "art_missing"})
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)

	_, err = call(alice, coord, "s1", "", uc.Do, usecase.GetExchangeQuery{Ref: other.Ref})
	assert.True(t, domain.HasCode(err, "not_found.exchange"), "an image is not an exchange: %v", err)

	_, err = call(alice, coord, "nope", "", uc.Do, usecase.GetExchangeQuery{Ref: art.Ref})
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)

	_, err = call(alice, coord, "s1", "", uc.Do, usecase.GetExchangeQuery{})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// Route modes (model.md §4): an exchange belongs to the agent that made
// the call; a participant reads none (it is the journal), and an operator
// reads any instance's.
func TestGetExchangeHidesAnotherInstancesExchange(t *testing.T) {
	r := newRPG(t)
	theirs := r.open(t, stranger, "whisper").Agent
	arts := memory.NewArtifactStore()
	ctx := context.Background()
	at := r.clock.Now()
	stored := domain.Exchange{V: 1, At: at, SessionID: r.sid, AgentID: theirs.ID, Purpose: "generate", Request: json.RawMessage(`{"instructions":"x","items":[]}`)}
	raw, err := json.Marshal(stored)
	require.NoError(t, err)
	art, err := arts.Put(ctx, r.sid, domain.ExchangeMIME, raw, "arbor.llm", at)
	require.NoError(t, err)

	uc := usecase.GetExchange{Artifacts: arts}

	_, err = call(as(customer), r.coord, r.sid, "", uc.Do, usecase.GetExchangeQuery{Ref: art.Ref})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "another player's exchange: %v", err)

	_, err = call(as(stranger), r.coord, r.sid, "", uc.Do, usecase.GetExchangeQuery{Ref: art.Ref})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "nor its own instance's: an exchange is the journal (model.md §4 \"What a participant reads\"): %v", err)

	x, err := call(as(employee), r.coord, r.sid, "", uc.Do, usecase.GetExchangeQuery{Ref: art.Ref})
	require.NoError(t, err, "an operator (sessions:read_all) reads any instance's exchange")
	assert.Equal(t, theirs.ID, x.AgentID)
}
