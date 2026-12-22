package arbor_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

// TestLiveExchangesKnobTogglesRecording lives at root, not under loop/: the
// switch it exercises is root's own (behavior.go's switchedSink, wrapping
// Config.Exchanges), not anything loop owns. loop.Engine always hands every
// model call to Config.Exchanges; it is the sink the composition root
// builds that decides, on each call, whether to actually record it.
//
// The fleet's `exchanges` knob (domain.TunableExchanges) is consulted on
// every call through that sink, not cached at boot: turning it off through
// the Tunables store changes what the very next model call records, once
// the node has picked up the fleet value on its next reflect tick, no
// restart required; turning it back on resumes recording the same way.
func TestLiveExchangesKnobTogglesRecording(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	modelSrv := fakeChat(t, &calls)
	defer modelSrv.Close()

	a, err := arbor.Build(ctx, arbor.Config{InMemory: true, Secret: "test-secret", NodeID: "node-knob-test", LeaseTTL: 5 * time.Second,
		Model: "fake-1", ModelAPI: "chat", ModelBaseURL: modelSrv.URL, ModelAPIKey: "k-node"})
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

	status, out = do(t, srv, http.MethodPost, openPath(t, a, "care"), "", []byte(`{"labels":{"correlation_id":"knob"}}`))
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

	// ask posts text as the customer's message and waits for the model's
	// echoing reply (fakeChat answers "model: <text>"), so each turn is
	// identified by its own reply text.
	ask := func(text string) {
		t.Helper()
		status, out := do(t, srv, http.MethodPost, "/v1/apps/care/sessions/"+created.SessionID+"/agents/"+front+"/messages", created.Token,
			[]byte(`{"payload":{"text":"`+text+`"}}`))
		require.Equal(t, http.StatusAccepted, status, string(out))
		require.Equal(t, "model: "+text, waitReply(t, events))
	}

	// exchangeRefFor is the exchange ref the step carrying the model's
	// reply to text recorded on its cost call, "" when the switched sink
	// skipped recording that call.
	exchangeRefFor := func(text string) string {
		t.Helper()
		ag, err := a.Stores.Coord.GetAgent(ctx, front)
		require.NoError(t, err)
		for epoch := ag.Epoch; epoch >= 1; epoch-- {
			steps, err := a.Stores.Coord.LoadSteps(ctx, front, epoch)
			require.NoError(t, err)
			for _, st := range steps {
				var items []domain.Item
				require.NoError(t, json.Unmarshal(st.Entries, &items), string(st.Entries))
				replied := false
				for _, it := range items {
					if it.Role == domain.RoleAssistant && it.Text() == "model: "+text {
						replied = true
					}
				}
				if calls := domain.CallsOf(st.Entries); replied && len(calls) > 0 {
					return calls[0].Exchange
				}
			}
		}
		return ""
	}

	employee := domain.WithIdentity(ctx, domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}})

	ask("hi there")
	assert.NotEmpty(t, exchangeRefFor("hi there"), "exchanges on at boot: the call is recorded")

	_, err = a.SetConfig.Do(employee, domain.TunableExchanges, "off")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return a.Node.Tunable(domain.TunableExchanges) == "off" }, 5*time.Second, 50*time.Millisecond,
		"the node picks up the fleet's off on its next reflect tick")

	ask("quiet now")
	assert.Empty(t, exchangeRefFor("quiet now"), "exchanges off: the next call is not recorded, no restart needed")

	_, err = a.SetConfig.Do(employee, domain.TunableExchanges, "artifacts")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return a.Node.Tunable(domain.TunableExchanges) == "artifacts" }, 5*time.Second, 50*time.Millisecond,
		"flipped back on")

	ask("back on")
	assert.NotEmpty(t, exchangeRefFor("back on"), "exchanges on again: recording resumes")
}
