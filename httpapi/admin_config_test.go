package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/loaapp/arbor/catalog"
	catmem "github.com/loaapp/arbor/catalog/store/memory"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// wireConfig wires the settings routes over tunables, with one fresh node
// running idle_hibernate 5m.
func wireConfig(e *env, tunables domain.Tunables) {
	nodes := listNodesFn(func(context.Context) ([]usecase.NodeStatus, error) {
		return []usecase.NodeStatus{{NodeReflection: domain.NodeReflection{ID: "node-a", Config: map[string]string{
			domain.TunableIdleHibernate: "5m0s", domain.TunableMaxResidents: "256",
		}}}}, nil
	})
	read := usecase.ReadConfig{Tunables: tunables, Nodes: nodes}
	e.deps.ReadConfig = read
	e.deps.SetConfig = usecase.SetConfig{Tunables: tunables, Clock: e.clock, Read: read}
	e.deps.UnsetConfig = usecase.UnsetConfig{Tunables: tunables, Read: read}
}

// GET /v1/admin/config, PUT and DELETE /v1/admin/config/{key}: the wire
// shapes the operator's settings page reads.
func TestConfigRoutesWireShape(t *testing.T) {
	e := newEnv(t)
	wireConfig(e, catalog.Tunables(catmem.New(), e.clock))
	read := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
	write := e.token(t, "ops@example", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeAdminWrite)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/config", nil, bearer(read))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Writable bool              `json:"writable"`
		Keys     []json.RawMessage `json:"keys"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.True(t, body.Writable)
	require.Len(t, body.Keys, len(domain.TunableKeys().All()))
	assert.JSONEq(t, `{"key": "runtime.idle_hibernate", "type": "duration", "default": "5m0s",
		"description": "`+domain.TunableKeys().All()[0].Description+`", "live": true,
		"value": "", "set": false, "nodes": {"node-a": "5m0s"}, "drift": false}`, string(body.Keys[0]))

	e.clock.Advance(time.Minute)
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/config/runtime.idle_hibernate", map[string]any{"value": "3m"}, bearer(write))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"key": "runtime.idle_hibernate", "type": "duration", "default": "5m0s",
		"description": "`+domain.TunableKeys().All()[0].Description+`", "live": true,
		"value": "3m0s", "set": true, "updated_at": "2026-09-13T12:01:00Z", "by": "ops@example",
		"nodes": {"node-a": "5m0s"}, "drift": true}`, rec.Body.String())

	// An enum row carries its set.
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/config/node.events", map[string]any{"value": "off"}, bearer(write))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var row map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &row))
	assert.Equal(t, []any{"stream", "off"}, row["enum"])
	assert.Equal(t, map[string]any{}, row["nodes"], "a key no node reported has an empty map")

	rec = do(t, e.handler(), http.MethodDelete, "/v1/admin/config/runtime.idle_hibernate", nil, bearer(write))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	row = decode(t, rec)
	assert.Equal(t, false, row["set"])
	assert.Equal(t, "", row["value"])
	assert.NotContains(t, row, "updated_at")
	assert.NotContains(t, row, "by")

	// Validation, unknown keys, scopes.
	env := decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/config/runtime.idle_hibernate", map[string]any{"value": "soon"}, bearer(write)), http.StatusBadRequest)
	assert.Equal(t, domain.CodeInvalidParams, env.Code)
	require.Len(t, env.Details, 1)
	assert.Equal(t, "value", env.Details[0].Field)
	env = decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/config/runtime.idle_hibernate", map[string]any{}, bearer(write)), http.StatusBadRequest)
	assert.Equal(t, "value", env.Details[0].Field)
	env = decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/config/runtime.nope", map[string]any{"value": "1"}, bearer(write)), http.StatusNotFound)
	assert.Equal(t, "not_found.tunable", env.Code)
	decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/config/runtime.idle_hibernate", map[string]any{"value": "3m"}, bearer(read)), http.StatusForbidden)
	decodeErr(t, do(t, e.handler(), http.MethodDelete, "/v1/admin/config/runtime.idle_hibernate", nil, bearer(read)), http.StatusForbidden)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/config", nil), http.StatusUnauthorized)
}

// A static store says so (writable false) and refuses writes with 409
// conflict.read_only.
func TestConfigRoutesOverAStaticStore(t *testing.T) {
	e := newEnv(t)
	wireConfig(e, domain.NewStaticTunables(nil))
	read := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
	write := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeAdminWrite)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/config", nil, bearer(read))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, false, decode(t, rec)["writable"])

	env := decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/config/runtime.idle_hibernate", map[string]any{"value": "3m"}, bearer(write)), http.StatusConflict)
	assert.Equal(t, domain.CodeReadOnly, env.Code)
	assert.False(t, env.Retryable)
	env = decodeErr(t, do(t, e.handler(), http.MethodDelete, "/v1/admin/config/runtime.idle_hibernate", nil, bearer(write)), http.StatusConflict)
	assert.Equal(t, domain.CodeReadOnly, env.Code)
}

// Unwired, the routes answer 503 unavailable.config.
func TestConfigRoutesUnavailableWhenUnwired(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeAdminWrite)
	for _, c := range []struct {
		method string
		body   any
	}{{http.MethodGet, nil}, {http.MethodPut, map[string]any{"value": "1"}}, {http.MethodDelete, nil}} {
		path := "/v1/admin/config"
		if c.method != http.MethodGet {
			path += "/runtime.max_residents"
		}
		env := decodeErr(t, do(t, e.handler(), c.method, path, c.body, bearer(tok)), http.StatusServiceUnavailable)
		assert.Equal(t, "unavailable.config", env.Code)
	}
}
