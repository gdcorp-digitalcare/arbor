package arbor_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

// fakeChat speaks enough Chat Completions to answer every request with
// "model: <the last user message>", streamed when asked to.
func fakeChat(t *testing.T, calls *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Model    string `json:"model"`
			Stream   bool   `json:"stream"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &req); err != nil || r.URL.Path != "/chat/completions" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if r.Header.Get("Authorization") != "Bearer k-node" {
			http.Error(w, `{"error":{"message":"no key"}}`, http.StatusUnauthorized)
			return
		}
		last := ""
		for _, m := range req.Messages {
			if m.Role == "user" {
				var s string
				if json.Unmarshal(m.Content, &s) != nil {
					var parts []struct {
						Text string `json:"text"`
					}
					_ = json.Unmarshal(m.Content, &parts)
					for _, p := range parts {
						s += p.Text
					}
				}
				last = s
			}
		}
		text := "model: " + last
		usage := map[string]any{"prompt_tokens": 12, "completion_tokens": 4, "total_tokens": 16}
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "r1", "model": req.Model, "usage": usage,
				"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": text}, "finish_reason": "stop"}}})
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
		chunk(map[string]any{"role": "assistant", "content": ""}, "", nil)
		for _, word := range strings.SplitAfter(text, " ") {
			chunk(map[string]any{"content": word}, "", nil)
		}
		chunk(map[string]any{}, "stop", map[string]any{"usage": usage})
		io.WriteString(w, "data: [DONE]\n\n")
	}))
}

// The default behavior: the script host over the loop engine, through the
// gateway, to a Chat Completions server, for a bundle published from its
// manifest alone.
func TestInMemoryEndToEndThroughTheEngine(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	modelSrv := fakeChat(t, &calls)
	defer modelSrv.Close()

	a, err := arbor.Build(ctx, arbor.Config{InMemory: true, Secret: "test-secret", NodeID: "node-test", LeaseTTL: 5 * time.Second,
		Model: "fake-1", ModelAPI: "chat", ModelBaseURL: modelSrv.URL, ModelAPIKey: "k-node"})
	require.NoError(t, err)
	require.NotNil(t, a.Engine, "the node runs on the gateway and the loop engine")
	go func() { _ = a.Node.Run(ctx) }()
	<-a.Node.Ready()
	srv := httptest.NewServer(a.Handler)
	defer srv.Close()

	svcTok, err := a.Issuer.MintUserToken(ctx, "ci", domain.AudienceService, nil, time.Hour)
	require.NoError(t, err)
	seedBundle(t, a, manifest)
	var status int
	var out []byte
	_, err = a.PutAppSettings.Do(domain.WithIdentity(ctx, domain.ServiceIdentity("ci")), usecase.PutSettingsOf(catalog.SettingsEnvironment, settings))
	require.NoError(t, err)
	revise(t, a, settings.App)

	status, out = do(t, srv, http.MethodPost, openPath(t, a, "care"), "", []byte(`{"labels":{"correlation_id":"engine"}}`))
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

	// A plain bundle has no boot hook: nothing is said until the customer
	// speaks. Then the reply comes from the model, through the engine.
	status, out = do(t, srv, http.MethodPost, "/v1/apps/care/sessions/"+created.SessionID+"/agents/"+front+"/messages", created.Token, []byte(`{"payload":{"text":"hi there"}}`))
	require.Equal(t, http.StatusAccepted, status, string(out))
	require.Equal(t, "model: hi there", waitReply(t, events))
	assert.EqualValues(t, 1, calls.Load(), "one model call: the observer has no instructions and never calls")

	// The journal holds items, and the assistant's carries what served it.
	var served *domain.Served
	var userSeen bool
	ag, err := a.Stores.Coord.GetAgent(ctx, front)
	require.NoError(t, err)
	for epoch := ag.Epoch; epoch >= 1; epoch-- {
		steps, err := a.Stores.Coord.LoadSteps(ctx, front, epoch)
		require.NoError(t, err)
		for _, st := range steps {
			var items []domain.Item
			require.NoError(t, json.Unmarshal(st.Entries, &items), string(st.Entries))
			for _, it := range items {
				switch {
				case it.Role == domain.RoleUser && it.Text() == "hi there":
					userSeen = true
				case it.Role == domain.RoleAssistant && it.Text() == "model: hi there":
					require.NotNil(t, it.Arbor)
					served = it.Arbor.Served
					require.NotNil(t, it.Arbor.Usage)
					assert.EqualValues(t, 12, it.Arbor.Usage.Input)
					assert.EqualValues(t, 4, it.Arbor.Usage.Output)
				}
			}
		}
	}
	assert.True(t, userSeen, "the customer's message is journaled once, as an item")
	// and the step that journaled the call counts it on the meter; the
	// call's record rides on its item (domain.CallsOf)
	var costed int
	var exchangeRef string
	for epoch := ag.Epoch; epoch >= 1; epoch-- {
		steps, err := a.Stores.Coord.LoadSteps(ctx, front, epoch)
		require.NoError(t, err)
		for _, st := range steps {
			if calls := domain.CallsOf(st.Entries); len(calls) > 0 {
				costed++
				require.Len(t, calls, 1)
				assert.Equal(t, "fake-1", calls[0].Name)
				assert.False(t, calls[0].Cost.Priced, "no sheet knows fake-1: recorded, unpriced")
				assert.EqualValues(t, 1, st.Meter.Get(domain.CounterModelCalls))
				assert.EqualValues(t, 1, st.Meter.Get(domain.CounterUnpricedCalls))
				exchangeRef = calls[0].Exchange
			}
		}
	}
	assert.Equal(t, 1, costed, "one model call, one record")
	require.NotNil(t, served, "the reply is journaled once, with the model that served it")
	assert.Equal(t, "fake-1", served.Model)
	assert.Equal(t, "chat", served.Provider)

	// The call's cost record names its exchange: the request as sent and
	// the response as received, the journal: the session's creator is
	// refused it, the service (an operator's read) reads it (model.md §4
	// "What a participant reads").
	require.NotEmpty(t, exchangeRef, "the model call was recorded")
	status, out = do(t, srv, http.MethodGet, "/v1/apps/care/sessions/"+created.SessionID+"/exchanges/"+exchangeRef, created.Token, nil)
	require.Equal(t, http.StatusForbidden, status, string(out))
	status, out = do(t, srv, http.MethodGet, "/v1/apps/care/sessions/"+created.SessionID+"/exchanges/"+exchangeRef, svcTok, nil)
	require.Equal(t, http.StatusOK, status, string(out))
	var x domain.Exchange
	require.NoError(t, json.Unmarshal(out, &x), string(out))
	assert.Equal(t, exchangeRef, x.Ref)
	assert.Equal(t, front, x.AgentID)
	assert.Equal(t, "generate", x.Purpose)
	require.NotNil(t, x.Served)
	assert.Equal(t, "fake-1", x.Served.Model)
	assert.Contains(t, string(x.Request), "hi there")
	assert.Contains(t, string(x.Response), "model: hi there")
	assert.NotContains(t, string(out), "k-node", "credentials never reach the record")

	// A model call is a span with the llm facets, in the session's trace.
	status, out = do(t, srv, http.MethodGet, "/v1/admin/traces?session_id="+created.SessionID, svcTok, nil)
	require.Equal(t, http.StatusOK, status, string(out))
	var traces struct {
		Spans []struct {
			Name       string         `json:"name"`
			Attributes map[string]any `json:"attributes"`
		} `json:"spans"`
	}
	require.NoError(t, json.Unmarshal(out, &traces))
	var llmSpans int
	for _, s := range traces.Spans {
		if s.Name == "arbor.llm.generate" {
			llmSpans++
			assert.Equal(t, "fake-1", s.Attributes["llm.model"])
		}
	}
	assert.Equal(t, 1, llmSpans, "one arbor.llm.generate span")

	status, out = do(t, srv, http.MethodDelete, "/v1/apps/care/sessions/"+created.SessionID, created.Token, nil)
	require.Equal(t, http.StatusAccepted, status, string(out))
	require.Eventually(t, func() bool {
		s, err := a.Stores.Coord.GetSession(ctx, created.SessionID)
		return err == nil && s.Status == domain.SessionClosed
	}, 5*time.Second, 50*time.Millisecond)
}

func TestUnknownExchangesModeIsRejected(t *testing.T) {
	_, err := arbor.Build(context.Background(), arbor.Config{InMemory: true, Secret: "test", Exchanges: "kafka"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), err.Error())
	_, err = arbor.Build(context.Background(), arbor.Config{InMemory: true, Secret: "test", Exchanges: "off"})
	require.NoError(t, err)
}

func TestUnknownBehaviorIsRejected(t *testing.T) {
	_, err := arbor.Build(context.Background(), arbor.Config{InMemory: true, Behavior: "adk"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), err.Error())
}
