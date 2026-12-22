package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

type httpExchangeFn func(ctx context.Context, sessionID string, q usecase.GetHTTPExchangeQuery) (domain.HTTPExchange, error)

func (f httpExchangeFn) Do(ctx context.Context, c domain.Caller, q usecase.GetHTTPExchangeQuery) (domain.HTTPExchange, error) {
	return f(ctx, c.Scope.Session, q)
}

// GET /v1/apps/{app}/sessions/{id}/http-exchanges/{ref}: one outbound call as made,
// as stored; gated as the model exchange route is.
func TestGetHTTPExchangeAnswersTheRecordAsStored(t *testing.T) {
	e := newEnv(t)
	at := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
	e.deps.GetHTTPExchange = httpExchangeFn(func(_ context.Context, sid string, q usecase.GetHTTPExchangeQuery) (domain.HTTPExchange, error) {
		if q.Ref != "art_1" {
			return domain.HTTPExchange{}, domain.NotFound("artifact", sid+"/"+q.Ref)
		}
		require.Equal(t, "s1", sid)
		return domain.HTTPExchange{V: 1, Ref: "art_1", At: at, SessionID: "s1", AgentID: "a1", DefinitionURN: "care:front:1", Epoch: 3, Step: 2,
			Endpoint: "billing", Key: "GET https://b.example/x b=0", N: 1,
			Request:  domain.HTTPMessage{Method: "GET", URL: "https://b.example/x", Headers: map[string]string{"Authorization": domain.Redacted}},
			Response: &domain.HTTPMessage{Status: 200, ContentType: "application/json", Bytes: 2, Body: "{}"}, LatencyMS: 182}, nil
	})
	tok := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSessionsReadAll)
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/http-exchanges/art_1", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{
	  "v": 1, "ref": "art_1", "at": "2026-10-10T12:00:00Z", "session_id": "s1", "agent_id": "a1", "definition_urn": "care:front:1",
	  "epoch": 3, "step": 2, "endpoint": "billing", "key": "GET https://b.example/x b=0", "n": 1,
	  "request": {"method": "GET", "url": "https://b.example/x", "headers": {"Authorization": "[redacted]"}, "bytes": 0},
	  "response": {"status": 200, "content_type": "application/json", "bytes": 2, "body": "{}"},
	  "latency_ms": 182}`, rec.Body.String())

	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/http-exchanges/art_missing", nil, bearer(tok))
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())

	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/http-exchanges/art_1", nil, bearer(e.token(t, "alice", domain.AudienceEmployee)))
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	e.deps.GetHTTPExchange = nil
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1/http-exchanges/art_1", nil, bearer(tok))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
}
