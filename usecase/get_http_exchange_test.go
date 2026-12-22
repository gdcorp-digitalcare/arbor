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

// An outbound HTTP call as made (domain.HTTPExchange, arbor:http) is the
// journal, as a model exchange is: a ledger reader's, never a
// participant's; a ref that names another kind of artifact is no HTTP
// exchange.
func TestGetHTTPExchangeReadsTheRecordUnderTheLedgerGrant(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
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
	stored := domain.HTTPExchange{V: 1, At: at, SessionID: "s1", AgentID: "root", Endpoint: "billing", N: 1,
		Request:  domain.HTTPMessage{Method: "GET", URL: "https://billing.example/api/invoices/42"},
		Response: &domain.HTTPMessage{Status: 200, ContentType: "application/json", Bytes: 9, Body: `{"id":42}`}, LatencyMS: 182}
	raw, err := json.Marshal(stored)
	require.NoError(t, err)
	art, err := arts.Put(ctx, "s1", domain.HTTPExchangeMIME, raw, "arbor:http", at)
	require.NoError(t, err)
	model, err := arts.Put(ctx, "s1", domain.ExchangeMIME, []byte(`{"v":1}`), "arbor.llm", at)
	require.NoError(t, err)

	uc := usecase.GetHTTPExchange{Artifacts: arts}
	_, err = call(domain.WithIdentity(ctx, domain.Identity{Subject: "alice", Audience: domain.AudienceCustomer}), coord, "s1", "", uc.Do, usecase.GetHTTPExchangeQuery{Ref: art.Ref})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a reader without ledger.read: %v", err)

	x, err := call(as(employee), coord, "s1", "", uc.Do, usecase.GetHTTPExchangeQuery{Ref: art.Ref})
	require.NoError(t, err)
	assert.Equal(t, art.Ref, x.Ref)
	assert.Equal(t, "billing", x.Endpoint)
	assert.Equal(t, 200, x.Response.Status)
	assert.Equal(t, int64(182), x.LatencyMS)

	_, err = call(as(employee), coord, "s1", "", uc.Do, usecase.GetHTTPExchangeQuery{Ref: model.Ref})
	assert.True(t, domain.HasCode(err, "not_found.http_exchange"), "a model exchange is not an HTTP one: %v", err)
	_, err = call(as(employee), coord, "s1", "", uc.Do, usecase.GetHTTPExchangeQuery{Ref: "art_missing"})
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)
	_, err = call(as(employee), coord, "s1", "", uc.Do, usecase.GetHTTPExchangeQuery{})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}
