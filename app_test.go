package arbor_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// manifest is a v2 bundle: audiences, grants, and exposure are settings.
const manifest = `{
  "app": "care",
  "session": {"exposed": [{"root": "front", "events": {"fallback": true}}]},
  "roots": ["front", "observer"],
  "labels": {"correlation_id": {"type": "string"}},
  "vars": {"FRONT_PROMPT": {"type": "string", "required": true}},
  "agents": {
    "front": {"instructions": "var:FRONT_PROMPT", "modules": {}},
    "observer": {"modules": {"wiretap": {"source": "front", "descendants": true, "outbound": ["reply"], "inbound": ["user_msg"]}}}
  }
}`

// settings is the care app's per-environment layer: anonymous and customer
// callers and the front prompt (the manifest exposes front, its fallback
// notices shown).
var settings = domain.AppSettings{
	App:   "care",
	Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)}},
	Vars:  map[string]string{"FRONT_PROMPT": "You are the front-line care agent. Be brief."},
}

// End to end in --in-memory mode: publish a bundle and its settings, create
// an anonymous session, tail its events, post a message, and see the echo
// reply arrive through the real node, stores, edge, and SSE.
func TestInMemoryEndToEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, err := arbor.Build(ctx, arbor.Config{InMemory: true, Secret: "test-secret", NodeID: "node-test", LeaseTTL: 5 * time.Second, Behavior: "echo",
		Model: "qwen-test", ModelAPI: "responses", ModelBaseURL: "http://localhost:11434/v1", ModelAPIKey: "k-node"})
	require.NoError(t, err)
	go func() { _ = a.Node.Run(ctx) }()
	<-a.Node.Ready()
	srv := httptest.NewServer(a.Handler)
	defer srv.Close()

	// publish as a service
	svcTok, err := a.Issuer.MintUserToken(ctx, "ci", domain.AudienceService, nil, time.Hour)
	require.NoError(t, err)
	seedBundle(t, a, manifest)
	var status int
	var out []byte

	// no settings yet: the app runs on the defaults (employees only), so an
	// anonymous caller is turned away before anything else is looked at
	status, out = do(t, srv, http.MethodPost, openPath(t, a, "care"), "", []byte(`{}`))
	require.Equal(t, http.StatusUnauthorized, status, string(out))

	// settings through the use case, as the node does at boot
	stored, err := a.PutAppSettings.Do(domain.WithIdentity(ctx, domain.ServiceIdentity("ci")), usecase.PutSettingsOf(catalog.SettingsEnvironment, settings))
	require.NoError(t, err)
	revise(t, a, "care")
	require.Equal(t, 1, stored.Version)

	// anonymous session
	status, out = do(t, srv, http.MethodPost, openPath(t, a, "care"), "", []byte(`{"labels":{"correlation_id":"e2e"}}`))
	require.Equal(t, http.StatusCreated, status, string(out))
	var created struct {
		SessionID string            `json:"session_id"`
		Roots     map[string]string `json:"roots"`
		Token     string            `json:"token"`
	}
	require.NoError(t, json.Unmarshal(out, &created))
	require.NotEmpty(t, created.Token, "anonymous creator gets a session token")
	front := created.Roots["front"]
	require.NotEmpty(t, front)
	assert.Equal(t, map[string]string{"front": front}, created.Roots, "the open answers the outside the exposed root alone")
	observer := ""
	{
		agents, err := a.Stores.Coord.ListAgents(ctx, created.SessionID)
		require.NoError(t, err)
		for _, row := range agents {
			if row.Template() == "observer" {
				observer = row.ID
			}
		}
		require.NotEmpty(t, observer, "the internal root exists, read from the store")
	}

	// the open put the http module on front only (the exposed root); the
	// session carries the token's grants and pins the var
	frontRow, err := a.Stores.Coord.GetAgent(ctx, front)
	require.NoError(t, err)
	httpCfg, ok, err := domain.ModuleConfig[domain.HTTPConfig](frontRow.Modules, domain.ModuleHTTP)
	require.NoError(t, err)
	require.True(t, ok, "front is exposed")
	assert.True(t, httpCfg.ExposesFallback(), "the exposed entry's events ride on the http module")
	assert.True(t, httpCfg.ExposesRetract(), "retractions pass by default")
	observerRow, err := a.Stores.Coord.GetAgent(ctx, observer)
	require.NoError(t, err)
	assert.False(t, domain.IsExposed(observerRow))
	ses, err := a.Stores.Coord.GetSession(ctx, created.SessionID)
	require.NoError(t, err)
	holder := domain.Identity{Subject: domain.SessionTokenSubject(created.SessionID), Audience: domain.AudienceAnonymous}
	assert.True(t, arbortest.Holds(ses, holder).Reaches(domain.ActionPost, domain.AgentByID(front)))
	assert.True(t, arbortest.Holds(ses, holder).Reaches(domain.ActionTail, domain.AgentByID(front)))
	assert.True(t, arbortest.Holds(ses, holder).Reaches(domain.ActionRead, domain.AgentByID("")))
	assert.True(t, arbortest.Holds(ses, holder).Reaches(domain.ActionTerminate, domain.AgentByID("")))
	assert.False(t, arbortest.Holds(ses, holder).Reaches(domain.ActionPost, domain.AgentByID(observer)))
	var params domain.SessionParams
	require.NoError(t, json.Unmarshal(ses.Params, &params))
	assert.Equal(t, settings.Vars["FRONT_PROMPT"], params.Vars["FRONT_PROMPT"])
	// The node's model flags are the base layer; with no model in the
	// settings or the bundle, every agent pins exactly that.
	base := domain.ModelConfig{Model: "qwen-test", API: "responses", BaseURL: "http://localhost:11434/v1", APIKey: "k-node"}
	assert.Equal(t, base, params.Models["front"])
	assert.Equal(t, base, params.Models["observer"])
	assert.Equal(t, base, a.CreateSession.BaseModel)

	// tail events with the session token
	events := make(chan string, 32)
	tailCtx, stopTail := context.WithCancel(ctx)
	defer stopTail()
	go tail(t, tailCtx, srv, "care", created.SessionID, front, created.Token, events)

	// boot greeting arrives
	require.Equal(t, "hello from care:front:1.0.0", waitReply(t, events))

	// post a message
	status, out = do(t, srv, http.MethodPost, "/v1/apps/care/sessions/"+created.SessionID+"/agents/"+front+"/messages", created.Token, []byte(`{"payload":{"text":"hi there"}}`))
	require.Equal(t, http.StatusAccepted, status, string(out))
	require.Equal(t, "echo: hi there", waitReply(t, events))

	// the observer wiretaps front: it ran past its boot turn and its binding delivered
	require.Eventually(t, func() bool {
		ag, err := a.Stores.Coord.GetAgent(ctx, observer)
		if err != nil || ag.TurnCount <= 1 {
			return false
		}
		bs, err := a.Stores.Coord.ListBindings(ctx, created.SessionID)
		if err != nil {
			return false
		}
		for _, b := range bs {
			if b.Target.Actor == observer && b.Source.Kind != domain.BindSession && b.Position > 0 {
				return true
			}
		}
		return false
	}, 5*time.Second, 50*time.Millisecond, "observer turns on front's traffic")
	assert.True(t, hasObserverEntry(t, ctx, a, observer), "observer journal has an observer entry")

	// a stranger cannot post
	otherTok, _ := a.Issuer.MintUserToken(ctx, "someone-else", domain.AudienceCustomer, nil, time.Hour)
	status, out = do(t, srv, http.MethodPost, "/v1/apps/care/sessions/"+created.SessionID+"/agents/"+front+"/messages", otherTok, []byte(`{"payload":{"text":"x"}}`))
	require.Equal(t, http.StatusForbidden, status, string(out))
	var envelope struct {
		Code    string `json:"code"`
		TraceID string `json:"trace_id"`
	}
	require.NoError(t, json.Unmarshal(out, &envelope))
	assert.Equal(t, domain.CodeForbidden, envelope.Code)
	assert.NotEmpty(t, envelope.TraceID)

	// traces are queryable by session facet
	status, out = do(t, srv, http.MethodGet, "/v1/admin/traces?session_id="+created.SessionID, svcTok, nil)
	require.Equal(t, http.StatusOK, status, string(out))
	var traces struct {
		Spans []struct {
			Name string `json:"name"`
		} `json:"spans"`
	}
	require.NoError(t, json.Unmarshal(out, &traces))
	var names []string
	for _, s := range traces.Spans {
		names = append(names, s.Name)
	}
	assert.Contains(t, names, "arbor.turn")
	assert.Contains(t, names, "arbor.turn.step")

	// terminate
	status, out = do(t, srv, http.MethodDelete, "/v1/apps/care/sessions/"+created.SessionID, created.Token, nil)
	require.Equal(t, http.StatusAccepted, status, string(out))
	require.Eventually(t, func() bool {
		r, err := arbortest.Call0(domain.WithIdentity(ctx, domain.ServiceIdentity("ci")), a.GetSession.Coord, created.SessionID, a.GetSession.Do)
		if err != nil {
			// service has no read grant on this session; read the store directly
			s, err := a.Stores.Coord.GetSession(ctx, created.SessionID)
			return err == nil && s.Status == domain.SessionClosed
		}
		return r.Session.Status == domain.SessionClosed
	}, 5*time.Second, 50*time.Millisecond, "session closes after the dying breath")

	// The close recorded the session's outcome as a ledger row of the entry
	// root: the client ended it.
	entries, err := a.Stores.Coord.LedgerSince(ctx, created.SessionID, 0, 1000)
	require.NoError(t, err)
	var outcomes []domain.LedgerEntry
	for _, e := range entries {
		if e.Entry == "outbox" && e.Kind == domain.KindOutcome {
			outcomes = append(outcomes, e)
		}
	}
	require.Len(t, outcomes, 1)
	assert.Equal(t, front, outcomes[0].FromAgent)
	assert.JSONEq(t, `{"status":"cancelled","end_reason":"closed_by_client"}`, string(outcomes[0].Payload))
}

// A node header with an empty value (--model-header X=) is never sent: the
// base layer is folded through Merge like every other, so its rule holds.
func TestEmptyNodeModelHeaderIsNeverSent(t *testing.T) {
	a := arbortest.BootApp(t, arbor.Config{InMemory: true, Secret: "test-secret", NodeID: "node-test-empty-header", LeaseTTL: 5 * time.Second, Behavior: "echo",
		Model: "qwen-test", ModelAPI: "responses", ModelBaseURL: "http://localhost:11434/v1",
		ModelHeaders: map[string]string{"X-Empty": "", "X-Kept": "v"},
	})
	assert.Equal(t, map[string]string{"X-Kept": "v"}, a.CreateSession.BaseModel.Headers)
}

// --model-header (Config.ModelHeaders) is the base layer's headers, wired
// into CreateSession.BaseModel the same as --model-base-url and
// --model-api-key: an app with no model block inherits them as given, and
// an app's own settings.model.headers merges over them key by key
// (domain.ModelConfig.Merge), the same as it overrides api_key and
// base_url.
func TestModelHeadersFromNodeFlagsMergeUnderSettingsHeaders(t *testing.T) {
	a := arbortest.BootApp(t, arbor.Config{InMemory: true, Secret: "test-secret", NodeID: "node-test-headers", LeaseTTL: 5 * time.Second, Behavior: "echo",
		Model: "qwen-test", ModelAPI: "responses", ModelBaseURL: "http://localhost:11434/v1",
		ModelHeaders: map[string]string{"cf-aig-gateway-id": "node-gw", "X-Common": "node-val"},
	})
	assert.Equal(t, map[string]string{"cf-aig-gateway-id": "node-gw", "X-Common": "node-val"}, a.CreateSession.BaseModel.Headers)

	seedBundle(t, a, manifest)
	ctx := context.Background()
	svc := domain.WithIdentity(ctx, domain.ServiceIdentity("ci"))
	anon := domain.WithIdentity(ctx, domain.Anonymous())

	// No model block in settings: the app inherits the node's headers as
	// given.
	_, err := a.PutAppSettings.Do(svc, usecase.PutSettingsOf(catalog.SettingsEnvironment, settings))
	require.NoError(t, err)
	revise(t, a, "care")
	res, err := a.CreateSession.Do(anon, usecase.CreateSessionCmd{App: "care", Root: "front"})
	require.NoError(t, err)
	var params domain.SessionParams
	require.NoError(t, json.Unmarshal(res.Session.Params, &params))
	assert.Equal(t, map[string]string{"cf-aig-gateway-id": "node-gw", "X-Common": "node-val"}, params.Models["front"].Headers,
		"no model block: the node's headers as given")

	// The app's own settings.model.headers overrides the node's on a shared
	// key, adds a new one, and leaves the node's other header untouched.
	withHeaders := settings
	withHeaders.Model = &domain.ModelConfig{Headers: map[string]string{"X-Common": "app-val", "X-New": "app-new"}}
	_, err = a.PutAppSettings.Do(svc, usecase.PutSettingsOf(catalog.SettingsEnvironment, withHeaders))
	require.NoError(t, err)
	revise(t, a, "care")
	res2, err := a.CreateSession.Do(anon, usecase.CreateSessionCmd{App: "care", Root: "front"})
	require.NoError(t, err)
	var params2 domain.SessionParams
	require.NoError(t, json.Unmarshal(res2.Session.Params, &params2))
	assert.Equal(t, map[string]string{"cf-aig-gateway-id": "node-gw", "X-Common": "app-val", "X-New": "app-new"}, params2.Models["front"].Headers,
		"the app's header wins on the shared key; the node's other header survives")
}

// hasObserverEntry reports whether any committed step of the agent journaled
// an entry with role "observer".
func hasObserverEntry(t *testing.T, ctx context.Context, a *arbor.App, agentID string) bool {
	t.Helper()
	ag, err := a.Stores.Coord.GetAgent(ctx, agentID)
	require.NoError(t, err)
	for epoch := ag.Epoch; epoch >= 1; epoch-- {
		steps, err := a.Stores.Coord.LoadSteps(ctx, agentID, epoch)
		require.NoError(t, err)
		for _, st := range steps {
			var entries []struct {
				Role string `json:"role"`
			}
			require.NoError(t, json.Unmarshal(st.Entries, &entries))
			for _, e := range entries {
				if e.Role == "observer" {
					return true
				}
			}
		}
	}
	return false
}

// do performs a request and returns the status and the fully read body.
func do(t *testing.T, srv *httptest.Server, method, path, token string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
	require.NoError(t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(res.Body)
	return res.StatusCode, b.Bytes()
}

func tail(t *testing.T, ctx context.Context, srv *httptest.Server, app, session, agent, token string, out chan<- string) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/apps/"+app+"/sessions/"+session+"/agents/"+agent+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := srv.Client().Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	sc := bufio.NewScanner(res.Body)
	event := ""
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: ") && event == "reply":
			var p struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &p)
			out <- p.Text
		}
	}
}

func waitReply(t *testing.T, events <-chan string) string {
	t.Helper()
	select {
	case s := <-events:
		return s
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for reply event")
		return ""
	}
}

// The node writes its event window by default: node_start lands there and
// GET /v1/admin/nodes/{id}/events reads it back. --node-events off writes
// nothing; an unknown mode is a config error.
func TestNodeEventWindowIsWiredByDefault(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := arbor.Config{InMemory: true, Secret: "test-secret", NodeID: "node-ev", LeaseTTL: 5 * time.Second, Behavior: "echo"}
	a, err := arbor.Build(ctx, cfg)
	require.NoError(t, err)
	go func() { _ = a.Node.Run(ctx) }()
	<-a.Node.Ready()

	// A waiting read returns once the first event is written.
	wait, wcancel := context.WithTimeout(ctx, 5*time.Second)
	defer wcancel()
	res, err := a.ReadNodeEvents.Do(wait, usecase.ReadNodeEventsQuery{Node: "node-ev", After: "0-0", Wait: true})
	require.NoError(t, err)
	require.NotEmpty(t, res.Events)
	assert.Equal(t, domain.NodeEventStart, res.Events[0].Kind)

	srv := httptest.NewServer(a.Handler)
	defer srv.Close()
	tok, err := a.Issuer.MintUserToken(ctx, "ops", domain.AudienceService, nil, time.Hour)
	require.NoError(t, err)
	status, out := do(t, srv, http.MethodGet, "/v1/admin/nodes/node-ev/events", tok, nil)
	require.Equal(t, http.StatusOK, status, string(out))
	var body struct {
		Node   string `json:"node"`
		Events []struct {
			Kind string `json:"kind"`
		} `json:"events"`
	}
	require.NoError(t, json.Unmarshal(out, &body))
	assert.Equal(t, "node-ev", body.Node)
	require.NotEmpty(t, body.Events)
	assert.Equal(t, "node_start", body.Events[0].Kind)

	cfg.NodeEvents = "sometimes"
	_, err = arbor.Build(ctx, cfg)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// --model-header may name the calling app ({app}) as the other places
// headers are configured; an unknown placeholder refuses the node's build,
// naming the header.
func TestNodeModelHeadersCheckTheirPlaceholders(t *testing.T) {
	a := arbortest.BootApp(t, arbor.Config{InMemory: true, Secret: "test-secret", NodeID: "node-test-header-app", LeaseTTL: 5 * time.Second, Behavior: "echo",
		Model: "qwen-test", ModelAPI: "responses", ModelBaseURL: "http://localhost:11434/v1",
		ModelHeaders: map[string]string{"x-loa-app": "{app}"},
	})
	assert.Equal(t, map[string]string{"x-loa-app": "{app}"}, a.CreateSession.BaseModel.Headers, "kept as written: substituted per call")
	_, err := arbor.Build(context.Background(), arbor.Config{InMemory: true, Secret: "test-secret", NodeID: "node-test-header-bad", LeaseTTL: 5 * time.Second, Behavior: "echo",
		Model: "qwen-test", ModelAPI: "responses", ModelBaseURL: "http://localhost:11434/v1",
		ModelHeaders: map[string]string{"x-loa-app": "{tenant}"},
	})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Contains(t, err.Error(), "x-loa-app")
}
