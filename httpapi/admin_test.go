package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

type listAppsFn func(context.Context) ([]usecase.AppSummary, error)

func (f listAppsFn) Do(ctx context.Context) ([]usecase.AppSummary, error) { return f(ctx) }

type listNodesFn func(context.Context) ([]usecase.NodeStatus, error)

func (f listNodesFn) Do(ctx context.Context) ([]usecase.NodeStatus, error) { return f(ctx) }

// GET /v1/admin/apps renders the registry listing in the operator UI's wire
// shape: snake_case, empty lists rather than nulls, settings_version omitted
// when the app has no settings.
func TestListAppsWireShape(t *testing.T) {
	e := newEnv(t)
	e.deps.ListApps = listAppsFn(func(context.Context) ([]usecase.AppSummary, error) {
		return []usecase.AppSummary{
			{
				App: "care", LatestVersion: "2.0.0", LatestRevision: 5,
				Versions: []usecase.AppVersion{
					{Version: "1.0.0", Hash: "h1", CreatedAt: t0, Labels: []string{"canary"}},
					{Version: "2.0.0", Hash: "h2", CreatedAt: t0.Add(time.Minute), Labels: []string{"latest"}},
				},
				SettingsVersion: 3,
				Roles:           map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)}, "staff": {domain.AdmitAttr("groups", "staff")}},
				Roots:           []string{"one", "two"},
				Agents: []usecase.AppAgent{
					{Name: "helper", Modules: []string{}, Templates: []string{}},
					{Name: "one", Instructions: "var:FRONT_PROMPT", Modules: []string{"subagents"}, Templates: []string{"helper"}},
				},
				Inputs:          map[string]domain.LabelSpec{"customer_id": {Type: "string", Required: true, Pattern: "^c-"}},
				Labels:          map[string]domain.LabelSpec{"channel": {Type: "string", Enum: []string{"web", "sms"}, Mutable: true}},
				Vars:            []string{"FRONT_PROMPT"},
				Exposed:         []domain.ExposedRoot{{Root: "one"}, {Root: "two"}},
				SessionsRunning: 4,
				Modules: []usecase.AppModule{{Name: "counter", Declared: json.RawMessage(`{"start":1}`), Known: true,
					Actions: []domain.ModuleActionInfo{{Name: "counter.read"}}, Views: []domain.ModuleView{{Name: "counts", Kind: "list", Route: "/items"}}}},
			},
			{App: "sales", LatestVersion: "1.0.0", Versions: []usecase.AppVersion{{Version: "1.0.0", Hash: "s1", CreatedAt: t0, Labels: []string{}}},
				Roles: map[string][]domain.Admit{}, Roots: []string{"root"}, Agents: []usecase.AppAgent{}, Inputs: map[string]domain.LabelSpec{},
				Labels: map[string]domain.LabelSpec{}, Vars: []string{}, Exposed: []domain.ExposedRoot{{Root: "root"}}},
		}, nil
	})
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Apps []json.RawMessage `json:"apps"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Apps, 2)
	assert.JSONEq(t, `{
		"app": "care", "latest_version": "2.0.0", "latest_revision": 5,
		"versions": [
			{"version": "1.0.0", "hash": "h1", "created_at": "2026-09-13T12:00:00Z", "labels": ["canary"]},
			{"version": "2.0.0", "hash": "h2", "created_at": "2026-09-13T12:01:00Z", "labels": ["latest"]}
		],
		"settings_version": 3,
		"roles": {"user": ["anonymous", "customer"], "staff": [{"attrs": {"groups": "staff"}}]},
		"roots": ["one", "two"],
		"agents": [
			{"name": "helper", "instructions": "", "modules": [], "templates": []},
			{"name": "one", "instructions": "var:FRONT_PROMPT", "modules": ["subagents"], "templates": ["helper"]}
		],
		"inputs": {"customer_id": {"type": "string", "required": true}},
		"labels": {"channel": {"type": "string", "mutable": true, "enum": ["web", "sms"]}},
		"vars": ["FRONT_PROMPT"],
		"exposed": [{"root": "one"}, {"root": "two"}],
		"sessions_running": 4,
		"modules": [{"name": "counter", "declared": {"start": 1}, "known": true,
			"actions": [{"name": "counter.read"}], "views": [{"name": "counts", "kind": "list", "route": "/items"}]}]
	}`, string(body.Apps[0]))
	assert.JSONEq(t, `{
		"app": "sales", "latest_version": "1.0.0", "latest_revision": 0,
		"versions": [{"version": "1.0.0", "hash": "s1", "created_at": "2026-09-13T12:00:00Z", "labels": []}],
		"roles": {}, "roots": ["root"], "agents": [], "inputs": {}, "labels": {}, "vars": [], "exposed": [{"root": "root"}],
		"sessions_running": 0, "modules": []
	}`, string(body.Apps[1]), "no settings: settings_version is omitted; empty lists are lists")

	// An empty registry is {"apps": []}.
	e.deps.ListApps = listAppsFn(func(context.Context) ([]usecase.AppSummary, error) { return nil, nil })
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"apps": []}`, rec.Body.String())

	// admin:read is required.
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps", nil)
	decodeErr(t, rec, http.StatusUnauthorized)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps", nil, bearer(e.token(t, "cust", domain.AudienceCustomer, domain.ScopeSessionsRead)))
	decodeErr(t, rec, http.StatusForbidden)
}

// GET /v1/admin/nodes renders the fleet in the operator UI's wire shape.
func TestListNodesWireShape(t *testing.T) {
	e := newEnv(t)
	until := t0.Add(3 * time.Minute)
	e.deps.ListNodes = listNodesFn(func(context.Context) ([]usecase.NodeStatus, error) {
		return []usecase.NodeStatus{
			{NodeReflection: domain.NodeReflection{
				ID: "node-a", Seen: t0.Add(10 * time.Second), StartedAt: t0, Hostname: "box-1",
				Version: domain.NodeVersion{Version: "v1", Commit: "abc123", Image: "repo/arbor:v1", Provider: "ecs", Metadata: map[string]string{"task_arn": "arn:t"}},
				Config:  map[string]string{"runtime.idle_hibernate": "5m0s"},
				Residents: []domain.NodeResident{{AgentID: "a1", SessionID: "s1", DefinitionURN: "care:one:2", Epoch: 3, State: domain.ResidentTurn, Phase: domain.ResidentPhaseInTurn},
					{AgentID: "a4", SessionID: "s1", DefinitionURN: "care:one:2", Epoch: 1, State: domain.ResidentIdle, Phase: domain.ResidentPhaseIdleHold, Until: &until}},
				Claims: 2, InFlight: 1, Sessions: 1, Lingering: []string{"a2"}, Releasing: []string{"a3"},
			}, Storage: []usecase.NodeStorage{{Kind: "blobs", Backend: "localfs", Bytes: 2048}, {Kind: "database", Backend: "sqlite", Bytes: 4096}}},
			{NodeReflection: domain.NodeReflection{ID: "node-b", Seen: t0, StartedAt: t0, Version: domain.NodeVersion{Version: "v1"}, Hostname: "box-2", Residents: []domain.NodeResident{}}, Stale: true},
		}, nil
	})
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/nodes", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"nodes": [
		{"id": "node-a", "seen": "2026-09-13T12:00:10Z", "started_at": "2026-09-13T12:00:00Z", "hostname": "box-1",
		 "version": {"version": "v1", "commit": "abc123", "image": "repo/arbor:v1", "provider": "ecs", "metadata": {"task_arn": "arn:t"}},
		 "config": {"runtime.idle_hibernate": "5m0s"},
		 "residents": [{"agent_id": "a1", "session_id": "s1", "definition_urn": "care:one:2", "epoch": 3, "state": "turn", "phase": "in_turn"},
		   {"agent_id": "a4", "session_id": "s1", "definition_urn": "care:one:2", "epoch": 1, "state": "idle", "phase": "idle_hold", "until": "2026-09-13T12:03:00Z"}],
		 "claims": 2, "in_flight": 1, "sessions": 1, "lingering": ["a2"], "releasing": ["a3"], "stale": false,
		 "storage": [{"kind": "blobs", "backend": "localfs", "bytes": 2048}, {"kind": "database", "backend": "sqlite", "bytes": 4096}]},
		{"id": "node-b", "seen": "2026-09-13T12:00:00Z", "started_at": "2026-09-13T12:00:00Z", "version": {"version": "v1"}, "hostname": "box-2",
		 "residents": [], "claims": 0, "in_flight": 0, "sessions": 0, "stale": true, "storage": []}
	]}`, rec.Body.String())

	e.deps.ListNodes = listNodesFn(func(context.Context) ([]usecase.NodeStatus, error) { return nil, nil })
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/nodes", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"nodes": []}`, rec.Body.String())

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/nodes", nil)
	decodeErr(t, rec, http.StatusUnauthorized)
}

// Without the use cases wired the routes answer 503 with an envelope.
func TestAdminListingsUnavailableWhenUnwired(t *testing.T) {
	e := newEnv(t)
	e.deps.ListApps, e.deps.ListNodes = nil, nil
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps", nil, bearer(tok)), http.StatusServiceUnavailable)
	assert.Equal(t, "unavailable.apps", env.Code)
	env = decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/nodes", nil, bearer(tok)), http.StatusServiceUnavailable)
	assert.Equal(t, "unavailable.nodes", env.Code)
}
