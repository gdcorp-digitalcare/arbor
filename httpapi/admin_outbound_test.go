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

type readOutboundFn func(context.Context, string) (usecase.ReadOutboundResult, error)

func (f readOutboundFn) Do(ctx context.Context, c domain.Caller) (usecase.ReadOutboundResult, error) {
	if c.Session == nil {
		return usecase.ReadOutboundResult{}, domain.Internal("no session caller", nil)
	}
	return f(ctx, c.Session.ID)
}

// GET /v1/admin/sessions/{id}/outbound is an operator's read of where a
// session's outbound targets stand; a participant is refused; a node
// without the read answers 503.
func TestReadOutboundRoute(t *testing.T) {
	e := newEnv(t)
	at := time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)
	var asked string
	e.deps.ReadOutbound = readOutboundFn(func(_ context.Context, id string) (usecase.ReadOutboundResult, error) {
		asked = id
		if id != "s1" {
			return usecase.ReadOutboundResult{}, domain.NotFound("session", id)
		}
		return usecase.ReadOutboundResult{Session: id, Ingresses: []usecase.OutboundIngress{{Ingress: "sms", Agent: "front", Actor: "a1",
			Kind: domain.OutboundWebhook, URL: "https://hooks.example/x", Position: 9, Delivered: 3, DeadLetters: 1, Attempts: 2,
			LastError: "outbound: the receiver answered 503", NextAt: &at,
			Failures: []usecase.OutboundFailure{{Pos: 5, At: at, Status: 400, Error: "refused", Dead: true}}}}}, nil
	})
	op := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/outbound", nil, bearer(op))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "s1", asked)
	assert.JSONEq(t, `{"session":"s1","ingresses":[{"ingress":"sms","agent":"front","actor":"a1","kind":"webhook","url":"https://hooks.example/x",
		"position":9,"delivered":3,"dead_letters":1,"attempts":2,"last_error":"outbound: the receiver answered 503",
		"next_at":"2026-10-11T09:00:00Z","closing":false,"done":false,
		"failures":[{"pos":5,"at":"2026-10-11T09:00:00Z","status":400,"error":"refused","dead":true}]}]}`, rec.Body.String())

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/nope/outbound", nil, bearer(op))
	assert.Equal(t, http.StatusNotFound, rec.Code)

	player := e.token(t, "ana", domain.Audience("player"), domain.ScopeSessionsRead)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/outbound", nil, bearer(player))
	assert.Equal(t, http.StatusForbidden, rec.Code)

	e.deps.ReadOutbound = nil
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/outbound", nil, bearer(op))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
