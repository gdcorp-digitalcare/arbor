package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

type unparkFn func(context.Context, domain.Caller, usecase.UnparkAgentCmd) (usecase.UnparkAgentResult, error)

func (f unparkFn) Do(ctx context.Context, c domain.Caller, cmd usecase.UnparkAgentCmd) (usecase.UnparkAgentResult, error) {
	return f(ctx, c, cmd)
}

// POST …/agents/{agent}/unpark is an operator's (admin:write): 202 with the
// unpark message left, 409 when the agent is not parked, 403 without the
// scope, 503 on a node that wires no unpark.
func TestUnparkRoute(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/agents/a1/unpark", nil, bearer(tok))
	assert.Equal(t, domain.CodeOf(domain.New("unavailable.unpark", "")), decodeErr(t, rec, http.StatusServiceUnavailable).Code)

	var got usecase.UnparkAgentCmd
	var on string
	e.deps.UnparkAgent = unparkFn(func(_ context.Context, caller domain.Caller, c usecase.UnparkAgentCmd) (usecase.UnparkAgentResult, error) {
		got = c
		if caller.Session != nil {
			on = caller.Session.ID
		}
		if c.AgentID == "running" {
			return usecase.UnparkAgentResult{}, domain.Conflict(usecase.CodeNotParked, "agent is running, not parked")
		}
		return usecase.UnparkAgentResult{MessageID: "m1", Seq: 7}, nil
	})
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/agents/a1/unpark", nil, bearer(tok))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.UnparkAgentCmd{AgentID: "a1"}, got)
	assert.Equal(t, "s1", on, "the caller resolved against the session")
	assert.Equal(t, map[string]any{"message_id": "m1", "seq": float64(7)}, decode(t, rec))

	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/agents/running/unpark", nil, bearer(tok))
	assert.Equal(t, usecase.CodeNotParked, decodeErr(t, rec, http.StatusConflict).Code)

	writer := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite)
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/sessions/s1/agents/a1/unpark", nil, bearer(writer))
	decodeErr(t, rec, http.StatusForbidden)
}
