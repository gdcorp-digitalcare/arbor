package arbor_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// toolRecorder speaks enough Chat Completions to answer, and keeps the names
// of the tools each request offered.
type toolRecorder struct {
	mu    sync.Mutex
	names [][]string
}

func (rec *toolRecorder) server(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
			Tools  []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		require.NoError(t, json.Unmarshal(body, &req))
		var names []string
		for _, tl := range req.Tools {
			names = append(names, tl.Function.Name)
		}
		rec.mu.Lock()
		rec.names = append(rec.names, names)
		rec.mu.Unlock()
		usage := map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "r1", "model": req.Model, "usage": usage,
				"choices": []map[string]any{{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "ok"}}}})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk := func(delta map[string]any, fin string, extra map[string]any) {
			choice := map[string]any{"index": 0, "delta": delta}
			if fin != "" {
				choice["finish_reason"] = fin
			}
			ev := map[string]any{"id": "r1", "model": req.Model, "choices": []map[string]any{choice}}
			for k, v := range extra {
				ev[k] = v
			}
			raw, _ := json.Marshal(ev)
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		chunk(map[string]any{"role": "assistant", "content": "ok"}, "", nil)
		chunk(map[string]any{}, "stop", map[string]any{"usage": usage})
		io.WriteString(w, "data: [DONE]\n\n")
	}))
}

func (rec *toolRecorder) first() []string {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.names) == 0 {
		return nil
	}
	return rec.names[0]
}

// offeredTools runs one turn of the care bundle's front agent on a node built
// from cfg and returns the tool names the model was offered.
func offeredTools(t *testing.T, cfg arbor.Config) []string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &toolRecorder{}
	modelSrv := rec.server(t)
	defer modelSrv.Close()
	cfg.InMemory, cfg.Secret, cfg.NodeID, cfg.LeaseTTL = true, "test-secret", "node-test", 5*time.Second
	cfg.Model, cfg.ModelAPI, cfg.ModelBaseURL = "fake-1", "chat", modelSrv.URL
	a, err := arbor.Build(ctx, cfg)
	require.NoError(t, err)
	go func() { _ = a.Node.Run(ctx) }()
	<-a.Node.Ready()
	srv := httptest.NewServer(a.Handler)
	defer srv.Close()

	seedBundle(t, a, manifest)
	var status int
	var out []byte
	_, err = a.PutAppSettings.Do(domain.WithIdentity(ctx, domain.ServiceIdentity("ci")), usecase.PutSettingsOf(catalog.SettingsEnvironment, settings))
	require.NoError(t, err)
	revise(t, a, settings.App)
	status, out = do(t, srv, http.MethodPost, openPath(t, a, "care"), "", []byte(`{}`))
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
	status, out = do(t, srv, http.MethodPost, "/v1/apps/care/sessions/"+created.SessionID+"/agents/"+front+"/messages", created.Token, []byte(`{"payload":{"text":"hi"}}`))
	require.Equal(t, http.StatusAccepted, status, string(out))
	require.Equal(t, "ok", waitReply(t, events))
	return rec.first()
}

// The node's --demo-tools decides whether echo and wait reach a model:
// off, an agent has get_time and not the demo pair; on, it has all three.
func TestDemoToolsAreWiredFromTheNodeConfig(t *testing.T) {
	names := offeredTools(t, arbor.Config{})
	assert.Contains(t, names, "get_time")
	assert.NotContains(t, names, "echo")
	assert.NotContains(t, names, "wait")

	names = offeredTools(t, arbor.Config{DemoTools: true})
	assert.Subset(t, names, []string{"get_time", "echo", "wait"})
}
