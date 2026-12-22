package arbor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/loaapp/arbor/catalog/catalogtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/exchange"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// hookCostAPI and hookCostModel name the scripted provider a hook's
// ctx.llm.text call runs on, under the node's base policy (behavior.go's
// gatewayText).
const (
	hookCostAPI   = "scripted-hook"
	hookCostModel = "chronicler-model"
)

// hookCostManifest is a v2 bundle with one root, "chronicler", whose boot
// hook makes one ctx.llm.text call (no tools, no history: the recap case
// CLAUDE.md names), and whose terminate hook makes a second one. Settings
// carry the budget: the first call's price is also the session's whole
// pool, so it alone crosses into the exhausted mode.
const hookCostManifest = `{
  "app": "hookcost",
  "session": {"exposed": ["chronicler"]},
  "roots": ["chronicler"],
  "agents": {
    "chronicler": {"modules": {}}
  }
}`

// hookCostArtifact is the compiled bundle (hand-written, no SDK build: the
// loader runs the Go host protocol directly, script/vm.go's doc comment and
// script/protocol_test.go's protocolBundle do the same). boot and terminate
// each make one ctx.llm.text call; terminate's is wrapped so a refused call
// (the budget exhausted under an onExhausted: refuse policy) does not fail
// the step, only the host operation, which the host logs on its own
// (script/vm.go's "call" wrapper) so the test can see it without a reply.
const hookCostArtifact = `
var __arbor_app = { default: {
  manifest() { return {}; },
  activate(name, host) {
    const call = async (op, a) => JSON.parse(await host.call(op, JSON.stringify(a)));
    return {
      instructions: '',
      defaults: {},
      hooks: ['boot', 'terminate'],
      async receive(msgs) {
        const kinds = JSON.parse(msgs).map((m) => m.kind);
        if (kinds.includes('terminate')) {
          try { await call('llm.text', { prompt: 'write the final recap' }); } catch (e) { /* the host already logged it */ }
        } else if (kinds.includes('boot')) {
          await call('llm.text', { prompt: 'write a one-line recap' });
        }
        return '{}';
      },
      tools() { return JSON.stringify([]); },
      async callTool() { return JSON.stringify({}); },
    };
  },
}};
`

// fixedPricer prices every call the same, regardless of model or usage: a
// hook's ctx.llm.text call has no provider-returned cost (the scripted
// provider sets none), so the gateway asks its Pricer, same as a loop call.
type fixedPricer struct{ micros int64 }

func (p fixedPricer) Price(context.Context, price.Request) (domain.Cost, error) {
	return domain.Priced(p.micros, "test_pricer", ""), nil
}

// safeBuffer is a concurrency-safe io.Writer: the node's logger writes from
// several goroutines (go test -race runs these tests).
type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// bootHookCostApp boots a node with the scripted provider registered under
// hookCostAPI/hookCostModel, priced at micros per call, publishes
// hookCostManifest with hookCostArtifact, and puts settings with the given
// budget policy. It returns the app, the session, and the root agent id;
// the boot step has not necessarily committed yet (callers wait for that).
func bootHookCostApp(t *testing.T, micros int64, onExhausted string, logs *safeBuffer) (*arbor.App, domain.Session, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	prov := scripted.New(hookCostAPI, func(model.Request) scripted.Reply { return scripted.Text("a brief recap") })
	reg := providers.New()
	reg.Register(hookCostAPI, func(model.Endpoint) (model.Provider, error) { return prov, nil })

	cfg := arbor.Config{
		InMemory: true, Secret: "test-secret", NodeID: "node-hookcost", LeaseTTL: 5 * time.Second,
		Model: hookCostModel, ModelAPI: hookCostAPI, ModelBaseURL: "http://scripted.invalid",
	}
	if logs != nil {
		cfg.LogWriter = logs
	}
	a, err := arbor.BuildWith(ctx, cfg, arbor.Deps{Providers: reg, Pricer: fixedPricer{micros: micros}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Stores.Close(context.Background()) })
	go func() { _ = a.Node.Run(ctx) }()
	<-a.Node.Ready()

	svc := domain.WithIdentity(ctx, domain.ServiceIdentity("ci"))
	m, err := domain.ParseManifest(json.RawMessage(hookCostManifest))
	require.NoError(t, err)
	catalogtest.Publish(t, a.Stores.Catalog, m.App, json.RawMessage(hookCostManifest), []byte(hookCostArtifact))

	_, err = a.PutAppSettings.Do(svc, usecase.PutSettingsOf(catalog.SettingsEnvironment, domain.AppSettings{
		App: "hookcost", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService)}},
		AppWideSettings: domain.AppWideSettings{Budget: &domain.BudgetConfig{SessionMicros: micros, OnExhausted: onExhausted}}}))
	require.NoError(t, err)
	_, err = a.PublishRevision.Do(svc, usecase.PublishRevisionCmd{App: "hookcost"})
	require.NoError(t, err)

	res, err := a.CreateSession.Do(svc, usecase.CreateSessionCmd{App: "hookcost", Root: "chronicler"})
	require.NoError(t, err)
	root, ok := res.Roots["chronicler"]
	require.True(t, ok)
	return a, res.Session, root
}

// A hook's ctx.llm.text call (a one-shot model call outside the loop, e.g. a
// chronicler's recap in its terminate hook) must be accounted exactly like
// the loop's own model calls (model.md §10.5): the step's meter counts it
// as a model call, with its tokens and its micro-dollars on the model
// counters, and the sums reach the agent and the session, which the budget
// mode sees.
func TestHookLLMTextCallIsCostAccounted(t *testing.T) {
	const price = int64(500_000)
	a, session, root := bootHookCostApp(t, price, domain.OnExhaustedFinish, nil)
	ctx := context.Background()

	var ag domain.Agent
	require.Eventually(t, func() bool {
		var err error
		ag, err = a.Stores.Coord.GetAgent(ctx, root)
		return err == nil && ag.TurnCount > 0
	}, 5*time.Second, 20*time.Millisecond, "the boot step never committed")

	assert.Equal(t, price, ag.Meter.Get(domain.CounterCostMicros), "the agent's own spend carries the hook's call")

	ses, err := a.Stores.Coord.GetSession(ctx, session.ID)
	require.NoError(t, err)
	assert.Equal(t, price, ses.Meter.Get(domain.CounterCostMicros), "the session pool carries the hook's call")

	// the step that journaled the call counts it as a model call, on the
	// model counters, not folded into the ext/tool ones
	var counted domain.Meter
	for epoch := ag.Epoch; epoch >= 1; epoch-- {
		steps, err := a.Stores.Coord.LoadSteps(ctx, root, epoch)
		require.NoError(t, err)
		for _, st := range steps {
			counted = counted.Plus(st.Meter)
		}
	}
	assert.EqualValues(t, 1, counted.Get(domain.CounterModelCalls), "one hook call, counted as a model call")
	assert.Equal(t, price, counted.Get(domain.CounterModelMicros), "on the model counters")
	assert.Zero(t, counted.Get(domain.CounterToolMicros), "not as an extension cost")
	assert.Positive(t, counted.Get(domain.CounterTokensIn)+counted.Get(domain.CounterTokensOut), "token usage, like any model call")

	// the budget mode sees it: the call's own price was the whole pool.
	mode := domain.BudgetOf(ses).SessionMode(ses)
	assert.Equal(t, domain.BudgetExhausted, mode, "the hook call's spend exhausted the session's budget")
}

// Once a session is exhausted under an onExhausted: refuse policy, a
// further ctx.llm.text call (e.g. the chronicler's terminate hook, after an
// earlier turn exhausted the budget) must be refused instead of spending:
// the pool is a refuse threshold on the session's cost cap, and a model
// call declares cost_micros (MeterView.Allows, conflict.cap_refused), the
// same admission the loop itself makes before a model call.
func TestHookLLMTextRefusedWhenBudgetExhausted(t *testing.T) {
	const price = int64(500_000)
	logs := &safeBuffer{}
	a, session, root := bootHookCostApp(t, price, domain.OnExhaustedRefuse, logs)
	ctx := context.Background()

	// the boot hook's one call already exhausts the budget.
	require.Eventually(t, func() bool {
		ag, err := a.Stores.Coord.GetAgent(ctx, root)
		return err == nil && ag.TurnCount > 0
	}, 5*time.Second, 20*time.Millisecond, "the boot step never committed")

	svc := domain.WithIdentity(ctx, domain.ServiceIdentity("ci"))
	_, err := arbortest.Call0(svc, a.TerminateSession.Coord, session.ID, a.TerminateSession.Do)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		s, err := a.Stores.Coord.GetSession(ctx, session.ID)
		return err == nil && s.Status == domain.SessionClosed
	}, 5*time.Second, 20*time.Millisecond, "the session never finished closing")

	ses, err := a.Stores.Coord.GetSession(ctx, session.ID)
	require.NoError(t, err)
	assert.Equal(t, price, ses.Meter.Get(domain.CounterCostMicros), "the terminate hook's call was refused, not spent: the pool did not move")

	ag, err := a.Stores.Coord.GetAgent(ctx, root)
	require.NoError(t, err)
	var counted domain.Meter
	for epoch := ag.Epoch; epoch >= 1; epoch-- {
		steps, err := a.Stores.Coord.LoadSteps(ctx, root, epoch)
		require.NoError(t, err)
		for _, st := range steps {
			counted = counted.Plus(st.Meter)
		}
	}
	assert.EqualValues(t, 1, counted.Get(domain.CounterModelCalls), "still just the boot hook's one call: the terminate hook's was refused before it spent")

	assert.Contains(t, logs.String(), domain.CodeCapRefused, "the refusal is on the record")
}

// A hook's ctx.llm.text call records its exchange the way the loop's model
// calls do (docs/model.md §3.2; defect pass D3): an exchange artifact in
// the session (purpose llm_text, what was sent and what came back), named
// by the call's cost record on the step that journaled it, so the
// exchange drawer and a replay see it.
func TestHookLLMTextCallRecordsItsExchange(t *testing.T) {
	a, session, root := bootHookCostApp(t, 1_000, domain.OnExhaustedFinish, nil)
	ctx := context.Background()
	var ag domain.Agent
	require.Eventually(t, func() bool {
		var err error
		ag, err = a.Stores.Coord.GetAgent(ctx, root)
		return err == nil && ag.TurnCount > 0
	}, 5*time.Second, 20*time.Millisecond, "the boot step never committed")

	xs, err := exchange.NewReader(a.Stores.Artifacts).SessionExchanges(ctx, session.ID)
	require.NoError(t, err)
	require.Len(t, xs, 1, "the hook's one call, recorded")
	x := xs[0]
	assert.Equal(t, "llm_text", x.Purpose)
	assert.Equal(t, root, x.AgentID)
	assert.Contains(t, string(x.Request), "write a one-line recap", "what was sent")
	assert.Contains(t, string(x.Response), "a brief recap", "what came back")
	require.NotNil(t, x.Served)
	assert.Equal(t, hookCostModel, x.Served.Model)

	var calls []domain.CostCall
	for epoch := ag.Epoch; epoch >= 1; epoch-- {
		steps, err := a.Stores.Coord.LoadSteps(ctx, root, epoch)
		require.NoError(t, err)
		for _, st := range steps {
			calls = append(calls, domain.CallsOf(st.Entries)...)
		}
	}
	require.Len(t, calls, 1, "the step's cost record of the call")
	assert.Equal(t, domain.CostKindLLM, calls[0].Kind)
	assert.Equal(t, hookCostModel, calls[0].Name)
	assert.Equal(t, x.Ref, calls[0].Exchange, "the cost record names the exchange")
}
