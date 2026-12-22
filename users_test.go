package arbor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// lineWriter hands every write to a channel (what Run prints at start).
type lineWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	lines chan string
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	w.lines <- string(p)
	return len(p), nil
}

// runUntilListening runs the node until ctx ends, returning a stop func that
// waits for Run to return.
func runNode(t *testing.T, a *arbor.App) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	return func() {
		cancel()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(20 * time.Second):
			t.Fatal("Run did not return")
		}
	}
}

func call(t *testing.T, method, url, token, body string) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	require.NoError(t, err)
	req.Header.Set("X-Forwarded-For", "10.0.0.9") // not the loopback operator
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

var setupLine = regexp.MustCompile(`^setup: (https?://(?:localhost|127\.0\.0\.1):\d+/ui/join\?code=([A-Za-z0-9_-]{32})) \(one time, expires .+\)\n$`)

// The local profile with users: the first start prints one setup URL; its
// redeem is the first admin (an employee with admin:write) whose token
// works at once, mints invites and shows on /v1/me; a restart over the same
// data dir prints nothing.
func TestBootstrapSetupURLAndTheFirstAdmin(t *testing.T) {
	dir := t.TempDir()
	cfg := arbor.Config{Store: "sqlite", Ephemeral: "memory", DataDir: dir, Listen: "127.0.0.1:0", Auth: "users,local,jwt",
		Secret: "s", NodeID: "n", Behavior: "echo"}
	out := &lineWriter{lines: make(chan string, 8)}
	cfg.SetupOut = out
	a := arbortest.BootApp(t, cfg)
	require.True(t, a.Users)
	stop := runNode(t, a)
	var line string
	select {
	case line = <-out.lines:
	case <-time.After(20 * time.Second):
		t.Fatal("no setup line")
	}
	m := setupLine.FindStringSubmatch(line)
	require.NotNil(t, m, "setup line %q", line)
	code := m[2]

	srv := httptest.NewServer(a.Handler)
	defer srv.Close()
	status, body := call(t, http.MethodPost, srv.URL+"/v1/auth/redeem", "", `{"code":"`+code+`","name":"Owner"}`)
	require.Equal(t, http.StatusOK, status, "%v", body)
	tok := body["token"].(string)
	ident := body["identity"].(map[string]any)
	assert.Equal(t, "employee", ident["audience"])
	assert.Equal(t, map[string]any{"bootstrap": "true", "scopes": "admin:write sessions:read_all"}, ident["attributes"])

	status, me := call(t, http.MethodGet, srv.URL+"/v1/me", tok, "")
	require.Equal(t, http.StatusOK, status, "%v", me)
	assert.Equal(t, ident["subject"], me["subject"])
	assert.Contains(t, me["scopes"], "admin:write")
	assert.Contains(t, me["scopes"], "sessions:create", "the audience's scopes too")
	assert.Equal(t, "Owner", me["identity"].(map[string]any)["name"])

	status, body = call(t, http.MethodPost, srv.URL+"/v1/admin/identities/invites", tok, `{"audience":"customer","name":"Sam"}`)
	require.Equal(t, http.StatusCreated, status, "%v", body)
	assert.True(t, strings.HasPrefix(body["invite"].(map[string]any)["url"].(string), srv.URL+"/ui/join?code="))
	status, body = call(t, http.MethodPost, srv.URL+"/v1/auth/redeem", "", `{"code":"`+code+`"}`)
	assert.Equal(t, http.StatusConflict, status, "one time: %v", body)
	stop() // Run closes the stores

	// a restart over the same data dir: identities exist, nothing printed
	out2 := &lineWriter{lines: make(chan string, 8)}
	cfg.SetupOut = out2
	b := arbortest.BootApp(t, cfg)
	stop = runNode(t, b)
	srv2 := httptest.NewServer(b.Handler)
	defer srv2.Close()
	status, _ = call(t, http.MethodGet, srv2.URL+"/v1/me", tok, "")
	assert.Equal(t, http.StatusOK, status, "the token outlives the restart")

	// arbor admin bootstrap: a new one from the box, whatever the store holds
	url, inv, err := arbor.AdminBootstrap(context.Background(), cfg, "https://box:8443")
	require.NoError(t, err)
	assert.Equal(t, "https://box:8443/ui/join?code="+inv.Code, url)
	assert.Equal(t, 10*time.Minute, inv.ExpiresAt.Sub(inv.CreatedAt))
	inv2, err := b.Stores.Directory.GetIdentity(context.Background(), inv.Subject)
	require.NoError(t, err, "the running node sees the invite the command wrote")
	assert.Equal(t, "true", inv2.Attributes["bootstrap"])
	status, body = call(t, http.MethodPost, srv2.URL+"/v1/auth/redeem", "", `{"code":"`+inv.Code+`","name":"Owner again"}`)
	require.Equal(t, http.StatusOK, status, "%v", body)
	stop()
	assert.Empty(t, out2.buf.String())
}

func TestWithoutUsersThereAreNoIdentities(t *testing.T) {
	out := &lineWriter{lines: make(chan string, 8)}
	a := arbortest.BootApp(t, arbor.Config{InMemory: true, Listen: "127.0.0.1:0", Auth: "jwt", Secret: "s", NodeID: "n", Behavior: "echo", SetupOut: out})
	assert.False(t, a.Users)
	stop := runNode(t, a)
	srv := httptest.NewServer(a.Handler)
	defer srv.Close()
	admin, err := a.Issuer.MintUserToken(context.Background(), "ops", domain.AudienceService, nil, time.Hour)
	require.NoError(t, err)
	status, body := call(t, http.MethodGet, srv.URL+"/v1/admin/identities", admin, "")
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.Equal(t, directory.CodeUsersUnavailable, body["code"])
	status, body = call(t, http.MethodGet, srv.URL+"/v1/capabilities", "", "")
	require.Equal(t, http.StatusOK, status)
	assert.NotContains(t, body["capabilities"], "users")
	stop()
	assert.Empty(t, out.buf.String(), "no users, no setup URL")
}

func TestCapabilitiesFollowTheConfig(t *testing.T) {
	caps := func(a *arbor.App) map[string]any {
		srv := httptest.NewServer(a.Handler)
		defer srv.Close()
		status, body := call(t, http.MethodGet, srv.URL+"/v1/capabilities", "", "")
		require.Equal(t, http.StatusOK, status)
		return body
	}
	body := caps(arbortest.BootApp(t, arbor.Config{InMemory: true, Auth: "local,jwt,users", Secret: "s", NodeID: "n", Behavior: "echo"}))
	got := body["capabilities"].(map[string]any)
	names := make([]string, 0, len(got))
	for k := range got {
		names = append(names, k)
	}
	assert.ElementsMatch(t, []string{"users", "prompts", "metrics", "participants", "exchanges", "seed"}, names, "echo: no supervisor; not --dev: no dev, no fork")
	assert.Equal(t, map[string]any{"scope": "admin:read", "enabled": true}, got["users"])
	assert.Equal(t, map[string]any{"chain": []any{"users", "local", "jwt"}, "tiers": []any{"local", "none"}, "audiences": []any{"customer", "employee", "service"}},
		body["auth"], "users runs first; the default scope table's audiences")

	// the configured operator and mapped audiences are what a form suggests
	rpg := caps(arbortest.BootApp(t, arbor.Config{InMemory: true, Auth: "jwt", Secret: "s", NodeID: "n", Behavior: "echo",
		OperatorAudiences: []domain.Audience{"dm"}, AudienceScopes: map[domain.Audience][]string{"player": {domain.ScopeSessionsRead}}}))
	assert.Equal(t, []any{"customer", "dm", "employee", "player", "service"}, rpg["auth"].(map[string]any)["audiences"])
	_, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Secret: "s", NodeID: "n", Behavior: "echo", OperatorAudiences: []domain.Audience{domain.AudienceAnonymous}})
	assert.True(t, domain.HasCode(err, "req.invalid"), "anonymous is never an operator audience: %v", err)

	a, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Secret: "s", NodeID: "n", Behavior: "echo", Dev: true, Exchanges: "off"},
		arbor.WithCapability(domain.Capability{Name: "care_v1", Scope: domain.ScopeAdminRead}))
	require.NoError(t, err)
	body = caps(a)
	got = body["capabilities"].(map[string]any)
	assert.Contains(t, got, "dev")
	// the node's mode is read where me refuses (the console's ask I2): a
	// token the node no longer takes still reads dev here
	srv := httptest.NewServer(a.Handler)
	defer srv.Close()
	status, stale := call(t, http.MethodGet, srv.URL+"/v1/capabilities", "a-token-of-a-wiped-node", "")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"scope": "sessions:write", "enabled": true}, stale["capabilities"].(map[string]any)["dev"])
	status, refused := call(t, http.MethodGet, srv.URL+"/v1/me", "a-token-of-a-wiped-node", "")
	assert.Equal(t, http.StatusUnauthorized, status, "me refuses the same token: %v", refused)
	assert.Equal(t, map[string]any{"scope": "sessions:read_all", "enabled": true}, got["fork"])
	// the advertised scope is the one the route table declares for the fork
	// and its replay (the defect pass, D5: they once differed)
	for _, r := range httpapi.Routes() {
		if r.Name == "session.fork" || r.Name == "session.replay_next" {
			assert.Equal(t, got["fork"].(map[string]any)["scope"], r.Access.Scope, "route %s", r.Name)
		}
	}
	assert.NotContains(t, got, "exchanges")
	assert.NotContains(t, got, "users")
	assert.Equal(t, map[string]any{"scope": "admin:read", "enabled": true}, got["care_v1"], "an entry WithCapability added")
	assert.Equal(t, map[string]any{"chain": []any{"jwt"}, "tiers": []any{}, "audiences": []any{"customer", "employee", "service"}}, body["auth"])
}

func TestSetupBase(t *testing.T) {
	assert.Equal(t, "http://localhost:8080", arbor.SetupBase("http", "[::]:8080"))
	assert.Equal(t, "http://localhost:8080", arbor.SetupBase("http", "0.0.0.0:8080"))
	assert.Equal(t, "https://127.0.0.1:8443", arbor.SetupBase("https", "127.0.0.1:8443"))
}

func TestAuthChainNamesUsers(t *testing.T) {
	_, err := arbor.Build(context.Background(), arbor.Config{InMemory: true, Auth: "users,carrier-pigeon", Secret: "s", NodeID: "n", Behavior: "echo"})
	require.Error(t, err)
	assert.Contains(t, domain.As(err).Details[0].Message, "users | jwt | local | none")
}
