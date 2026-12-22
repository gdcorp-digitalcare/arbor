package arbor_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The model gateway's provider credential resolves through the chain in
// the session's context: the node's base model names secret:model_key, the
// app's own record answers it for the app's session, and a rotation
// reaches the next call (docs/configuration-model.md §7).
func TestAProvidersCredentialResolvesInTheSessionsApp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	inner := fakeChat(t, &calls)
	defer inner.Close()
	var mu sync.Mutex
	var auths []string
	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		r.Header.Set("Authorization", "Bearer k-node") // the fake's own key, once recorded
		inner.Config.Handler.ServeHTTP(w, r)
	}))
	defer modelSrv.Close()

	a, err := arbor.Build(ctx, arbor.Config{InMemory: true, Secret: "test-secret", NodeID: "chain-e2e", LeaseTTL: 5 * time.Second,
		Model: "fake-1", ModelAPI: "chat", ModelBaseURL: modelSrv.URL, ModelAPIKey: "secret:model_key"})
	require.NoError(t, err)
	go func() { _ = a.Node.Run(ctx) }()
	<-a.Node.Ready()
	srv := httptest.NewServer(a.Handler)
	defer srv.Close()
	_, err = a.SecretPlane.Put(ctx, domain.EnvScope(), "model_key", "env-key", "ops")
	require.NoError(t, err)
	_, err = a.SecretPlane.Put(ctx, domain.AppScope("care"), "model_key", "care-key", "ops")
	require.NoError(t, err)

	seedBundle(t, a, manifest)
	_, err = a.PutAppSettings.Do(domain.WithIdentity(ctx, domain.ServiceIdentity("ci")), usecase.PutSettingsOf(catalog.SettingsEnvironment, settings))
	require.NoError(t, err)
	revise(t, a, settings.App)
	status, out := do(t, srv, http.MethodPost, openPath(t, a, "care"), "", []byte(`{}`))
	require.Equal(t, http.StatusCreated, status, string(out))
	var created struct {
		SessionID string            `json:"session_id"`
		Roots     map[string]string `json:"roots"`
		Token     string            `json:"token"`
	}
	require.NoError(t, json.Unmarshal(out, &created))
	front := created.Roots["front"]
	events := make(chan string, 32)
	tailCtx, stopTail := context.WithCancel(ctx)
	defer stopTail()
	go tail(t, tailCtx, srv, "care", created.SessionID, front, created.Token, events)

	say := func(text string) {
		t.Helper()
		status, out := do(t, srv, http.MethodPost, "/v1/apps/care/sessions/"+created.SessionID+"/agents/"+front+"/messages", created.Token, []byte(`{"payload":{"text":"`+text+`"}}`))
		require.Equal(t, http.StatusAccepted, status, string(out))
		require.Equal(t, "model: "+text, waitReply(t, events))
	}
	say("first")
	_, err = a.SecretPlane.Rotate(ctx, domain.AppScope("care"), "model_key", "care-key-2", "ops")
	require.NoError(t, err)
	say("second")

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, auths, 2)
	assert.Equal(t, []string{"Bearer care-key", "Bearer care-key-2"}, auths, "the app's record, then its rotation")
}
