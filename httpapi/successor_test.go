package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The successor and the steps cap on the wire (docs/model.md §2.1 "The
// successor", §2.7 "The steps cap"): an open takes steps {cap, grace}; a
// session read carries successor and predecessor, and to a ledger reader
// the steps cap beside the meter.
func TestSessionReadCarriesItsSuccessorAndItsStepsCap(t *testing.T) {
	e := newEnv(t)
	var got usecase.CreateSessionCmd
	e.deps.CreateSession = createFn(func(_ context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		got = c
		return usecase.CreateSessionResult{Session: domain.Session{ID: "s1", Definition: domain.Definition{App: c.App, Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0},
			Roots: map[string]string{"root": "a1"}}, nil
	})
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{"steps":{"cap":200,"grace":15}}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, domain.StepsConfig{Cap: 200, Grace: 15}, got.Steps)

	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: domain.Session{
			ID: "s2", Definition: domain.Definition{App: "demo", Release: "1.0.0", Partition: "acme", PartitionMode: domain.PartitionOne},
			Status: domain.SessionClosed, CreatedAt: t0, Successor: "s3", Predecessor: "s1",
			Meter: domain.Meter{domain.CounterSteps: 207}, Caps: domain.StepsConfig{Cap: 200, Grace: 15}.Caps(),
			Grants: []domain.Grant{grant("alice", domain.ActionRead)},
		}}, nil
	})
	tok := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead)
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s2", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Session map[string]json.RawMessage `json:"session"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.JSONEq(t, `"s3"`, string(body.Session["successor"]), "continues as")
	assert.JSONEq(t, `"s1"`, string(body.Session["predecessor"]), "continued from")
	assert.NotContains(t, body.Session, "steps", "the cap is spend: a ledger reader's")

	tok = e.token(t, "ops", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSessionsReadAll)
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s2", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.JSONEq(t, `{"cap":200,"grace":15}`, string(body.Session["steps"]))
	assert.JSONEq(t, `{"steps":207}`, string(body.Session["meter"]))
}

// A refusal naming the partition held for a successor maps to 409 and is
// retryable on the wire.
func TestPartitionContinuingIsAConflict(t *testing.T) {
	e := newEnv(t)
	e.deps.PostToPartition = postPartitionFn(func(context.Context, usecase.PostToPartitionCmd) (usecase.PostToPartitionResult, error) {
		return usecase.PostToPartitionResult{}, domain.PartitionContinuing("care", "acme", "s1")
	})
	tok := e.token(t, "pat", "customer", domain.ScopeSessionsCreate)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/latest/partitions/acme/roots/desk/messages", map[string]any{"payload": map[string]any{"text": "hi"}}, bearer(tok))
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	var env struct {
		Code      string          `json:"code"`
		Retryable bool            `json:"retryable"`
		Details   []domain.Detail `json:"details"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	assert.Equal(t, domain.CodePartitionContinuing, env.Code)
	assert.True(t, env.Retryable)
	require.Len(t, env.Details, 1)
	assert.Equal(t, "s1", env.Details[0].Value)

	// the answer of a post that reached a successor names what it continues
	e.deps.PostToPartition = postPartitionFn(func(context.Context, usecase.PostToPartitionCmd) (usecase.PostToPartitionResult, error) {
		s := domain.Session{ID: "s2", EntryAgent: "a2", Predecessor: "s1", Status: domain.SessionRunning,
			Definition: domain.Definition{App: "care", Release: "1.0.0", Partition: "acme", PartitionMode: domain.PartitionOne}}
		return usecase.PostToPartitionResult{Session: s, AgentID: "a2", Posted: usecase.PostMessageResult{MessageID: "m1", Seq: 3}}, nil
	})
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/latest/partitions/acme/roots/desk/messages", map[string]any{"payload": map[string]any{"text": "hi"}}, bearer(tok))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	var answer map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
	assert.Equal(t, "s2", answer["session_id"])
	assert.Equal(t, "s1", answer["predecessor"])
}
