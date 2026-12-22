package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/catalogtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// wireLabels publishes care twice on the env's catalog (r1 without
// settings, r2 exposing the root front) and wires the label and
// ingress use cases.
func wireLabels(t *testing.T, e *env) {
	t.Helper()
	ctx := context.Background()
	catalogtest.Publish(t, e.cat, "care", json.RawMessage(`{"app":"care","v":1}`), []byte("js"))
	_, err := catalog.PutSettingsAs(ctx, e.cat, catalog.SettingsEnvironment, domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
		UpdatedAt: t0})
	require.NoError(t, err)
	catalogtest.Publish(t, e.cat, "care", json.RawMessage(`{"app":"care","v":2,"roots":["front"],"session": {"exposed": ["front"]},"agents":{"front":{"modules":{}}}}`), []byte("js"))
	e.deps.PutLabel = usecase.PutLabel{Coord: e.cat, Clock: e.clock}
	e.deps.DeleteLabel = usecase.DeleteLabel{Coord: e.cat}
	e.deps.ListLabels = usecase.ListLabels{Coord: e.cat}
	e.deps.ReadIngresses = usecase.ReadIngresses{Coord: e.cat}
}

func TestLabelsOverTheWire(t *testing.T) {
	e := newEnv(t)
	wireLabels(t, e)
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminWrite)
	ro := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
	at := e.clock.Now().UTC().Format(time.RFC3339Nano)

	rec := do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/revisions/1/labels/stable", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"label":"stable","revision":1,"updated_at":"`+at+`","updated_by":"emp"}`, rec.Body.String(), "the mover is named")

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/labels", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var listed struct {
		Labels []map[string]any `json:"labels"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listed))
	require.Len(t, listed.Labels, 2)
	assert.Equal(t, "latest", listed.Labels[0]["label"])
	assert.Equal(t, float64(2), listed.Labels[0]["revision"])
	assert.Equal(t, "stable", listed.Labels[1]["label"])

	for _, c := range []struct {
		method, path, code string
		status             int
	}{
		{http.MethodPut, "/v1/admin/apps/care/revisions/9/labels/stable", "not_found.revision", http.StatusNotFound},
		{http.MethodPut, "/v1/admin/apps/care/revisions/x/labels/stable", domain.CodeInvalidParams, http.StatusBadRequest},
		{http.MethodPut, "/v1/admin/apps/care/revisions/1/labels/Stable", domain.CodeInvalidParams, http.StatusBadRequest},
		{http.MethodDelete, "/v1/admin/apps/care/revisions/2/labels/stable", catalog.CodeLabelMoved, http.StatusConflict},
		{http.MethodDelete, "/v1/admin/apps/care/revisions/2/labels/latest", domain.CodeInvalidParams, http.StatusBadRequest},
		{http.MethodDelete, "/v1/admin/apps/care/revisions/1/labels/beta", "not_found.label", http.StatusNotFound},
	} {
		env := decodeErr(t, do(t, e.handler(), c.method, c.path, nil, bearer(tok)), c.status)
		assert.Equal(t, c.code, env.Code, c.method+" "+c.path)
	}
	decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/revisions/1/labels/stable", nil, bearer(ro)), http.StatusForbidden)

	rec = do(t, e.handler(), http.MethodDelete, "/v1/admin/apps/care/revisions/1/labels/stable", nil, bearer(tok))
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	_, err := e.cat.GetLabel(context.Background(), "care", "stable")
	assert.Equal(t, "not_found.label", domain.CodeOf(err))
}

// An operator reads an app's ingresses over the wire
// (docs/2026-10-23-design-ingress.md §6): the list (latest first), one, and its log,
// each ingress with its effective split per exposed root; a participant may
// not, and there is no route that writes one (the draft does).
func TestIngressOverTheWire(t *testing.T) {
	e := newEnv(t)
	wireLabels(t, e)
	ctx := context.Background()
	prod := catalog.Ingress{App: "care", Name: "prod", Public: true, Note: "the door",
		Target:    catalog.IngressTarget{Kind: catalog.IngressSplit, Split: []catalog.IngressShare{{Revision: 1, Weight: 50}, {Label: "latest", Weight: 50}}},
		UpdatedBy: "op", UpdatedAt: t0}
	require.NoError(t, e.cat.PutIngress(ctx, prod))
	ro := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
	at := t0.UTC().Format(time.RFC3339Nano)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/ingress", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var listed struct {
		App       string           `json:"app"`
		Ingresses []map[string]any `json:"ingresses"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listed))
	require.Len(t, listed.Ingresses, 2)
	assert.Equal(t, "care", listed.App)
	assert.Equal(t, "latest", listed.Ingresses[0]["name"], "latest first")
	assert.Equal(t, map[string]any{"front": []any{map[string]any{"revision": float64(2), "weight": float64(100)}}}, listed.Ingresses[0]["effective"],
		"latest is r2, the one revision exposing front")

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/ingress/prod", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"app":"care","name":"prod","target":{"kind":"split","split":[{"revision":1,"weight":50},{"label":"latest","weight":50}]},
		"kind":"http","public":true,"note":"the door","updated_by":"op","updated_at":"`+at+`",
		"effective":{"front":[{"revision":2,"weight":100}]}}`, rec.Body.String(), "r1 exposes no root front: its share draws nothing at it")

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/ingress/prod/log", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var log struct {
		App   string           `json:"app"`
		Name  string           `json:"name"`
		Moves []map[string]any `json:"moves"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &log))
	assert.Equal(t, "prod", log.Name)
	require.Len(t, log.Moves, 1)
	assert.Nil(t, log.Moves[0]["before"])
	assert.Equal(t, "prod", log.Moves[0]["after"].(map[string]any)["name"])

	for _, path := range []string{"/v1/admin/apps/care/ingress/nope", "/v1/admin/apps/care/ingress/nope/log"} {
		env := decodeErr(t, do(t, e.handler(), http.MethodGet, path, nil, bearer(ro)), http.StatusNotFound)
		assert.Equal(t, "not_found.ingress", env.Code, path)
	}
	user := e.token(t, "u1", domain.AudienceCustomer, domain.ScopeSessionsCreate, domain.ScopeSessionsRead)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/ingress", nil, bearer(user)), http.StatusForbidden)
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		rec := do(t, e.handler(), method, "/v1/admin/apps/care/ingress/prod", `{}`, bearer(ro))
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, "%s: an ingress is written through the draft", method)
	}
}

// A participant opens through the ingress the path names
// (docs/2026-11-06-design-exposure.md §3), at the root the body names (or the first
// exposed); the old path naming a gateway is the API's 404 envelope; a
// body naming the address is req.invalid.params. The explicit open names
// its revision (and its root) in the body and is an operator's or a
// service's: anyone else is auth.forbidden, told the ingress path. No
// request header chooses a revision. A refused private ingress is a 403
// whose detail names the ingress. The answer names the ingress, never a
// gateway.
func TestCreateSessionAddressWire(t *testing.T) {
	e := newEnv(t)
	var got usecase.CreateSessionCmd
	e.deps.CreateSession = createFn(func(_ context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		got = c
		if c.Ingress == "canary" {
			return usecase.CreateSessionResult{}, domain.Forbidden("ingress canary is private").WithDetails(domain.Detail{Field: "ingress", Code: "private", Message: "no", Value: "canary"})
		}
		labels := map[string]string{}
		if c.Ingress != "" {
			labels[domain.LabelIngress] = c.Ingress
		}
		return usecase.CreateSessionResult{Session: domain.Session{ID: "s1", Definition: domain.Definition{App: c.App, Revision: 2}, Labels: labels}}, nil
	})
	user := e.token(t, "u1", domain.AudienceCustomer, domain.ScopeSessionsCreate)
	op := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeSessionsCreate, domain.ScopeSessionsReadAll)

	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/prod/sessions", `{"labels":{"k":"v"},"root":"front"}`, bearer(user), header("X-Arbor-Revision", "r1"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "prod", got.Ingress)
	assert.Equal(t, "front", got.Root)
	assert.Zero(t, got.Revision, "no header chooses a revision")
	var opened map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &opened))
	assert.Equal(t, "prod", opened["ingress"])
	assert.NotContains(t, opened, "gateway")

	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/latest/sessions", `{}`, bearer(user))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "latest", got.Ingress)
	assert.Empty(t, got.Root, "naming no root: the use case takes the first exposed")

	// the gateway's path is gone: no route
	got = usecase.CreateSessionCmd{}
	env404 := decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/latest/gateways/front/sessions", `{}`, bearer(user)), http.StatusNotFound)
	assert.Equal(t, "not_found.route", env404.Code)
	assert.Empty(t, got.App, "no use case is called")

	for _, body := range []string{`{"gateway":"front"}`, `{"ingress":"prod"}`, `{"revision":2}`} {
		env := decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/prod/sessions", body, bearer(user)), http.StatusBadRequest)
		assert.Equal(t, domain.CodeInvalidParams, env.Code, body)
	}

	env := decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/canary/sessions", `{}`, bearer(user)), http.StatusForbidden)
	assert.Equal(t, domain.CodeForbidden, env.Code)
	require.Len(t, env.Details, 1)
	assert.Equal(t, domain.Detail{Field: "ingress", Code: "private", Message: "no", Value: "canary"}, env.Details[0])

	// the explicit open: the use case decides who may and that a revision
	// is named (CreateSessionCmd.Explicit; usecase's
	// TestCreateSession_TheExplicitOpenDecidesWhoAndWhichRevision), never
	// the handler
	got = usecase.CreateSessionCmd{}
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/care/sessions", `{"revision":2,"root":"front"}`, bearer(op))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.True(t, got.Explicit, "the route says it is the explicit open")
	assert.Equal(t, 2, got.Revision)
	assert.Equal(t, "front", got.Root)
	assert.Empty(t, got.Ingress)
	got = usecase.CreateSessionCmd{}
	do(t, e.handler(), http.MethodPost, "/v1/apps/care/sessions", `{"root":"front"}`, bearer(user))
	assert.True(t, got.Explicit, "a caller the use case refuses reaches it: the handler decides nothing")
	assert.Zero(t, got.Revision)
	for body, field := range map[string]string{`{"revision":2,"ingress":"prod"}`: "ingress", `{"revision":0}`: "revision"} {
		env := decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/apps/care/sessions", body, bearer(op)), http.StatusBadRequest)
		assert.Equal(t, domain.CodeInvalidParams, env.Code, body)
		require.NotEmpty(t, env.Details, body)
		assert.Equal(t, field, env.Details[0].Field, body)
	}
}
