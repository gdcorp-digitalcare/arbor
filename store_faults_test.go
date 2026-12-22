package arbor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// Store failure modes through the real TypeScript host and loop (the
// runtime's own handling is runtime/*_fault_test.go): the ephemeral store
// down mid-session (model.md §8: no deltas, context rebuilt from
// turn_step, commits unaffected; a hook's scratch write fails as an error
// the bundle sees), and the artifact store failing its writes (an
// exchange record is observability and never fails the turn; a large
// tool result that cannot be stored keeps its preview).

// sfApp is the bundle under test: one exposed agent whose beforeTurn
// writes scratch and records in its state what the write said, and a
// tool whose result is larger than the placeholder threshold.
const sfApp = `import { agent, bundle } from '@arbor/sdk';
const front = agent('front', { instructions: 'You are the fault-test assistant.', state: { turns: 0 } })
  .wake('chat')
  .tool({
    name: 'big', description: 'Returns a large document.',
    params: { type: 'object', properties: {} },
    handler: () => 'x'.repeat(6000),
  })
  .hooks({
    beforeTurn: async (ctx) => {
      let scratch = 'ok';
      try { await ctx.scratch.set('seen', 1, { ttl: '1h' }); } catch (e) { scratch = 'failed: ' + String(e); }
      ctx.setState((s) => ({ ...s, turns: ((s['turns'] as number) ?? 0) + 1, scratch }));
    },
  });
export default bundle({ app: 'fault-test', roots: [front], session: { exposed: [front] } });
`

type sfNode struct {
	t     *testing.T
	ctx   context.Context
	app   *arbor.App
	srv   *httptest.Server
	coord *memory.CoordinationStore
	eph   *memory.EphemeralStore
	arts  *memory.ArtifactStore
	model *scripted.Provider

	sessionApp            string // the session's app: its routes sit under it
	session, front, token string
}

// sfBoot boots the node on the in-memory stores and the scripted model,
// publishes sfApp and opens a session.
func sfBoot(t *testing.T) *sfNode {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	n := &sfNode{t: t, ctx: ctx, coord: memory.NewCoordinationStore(), eph: memory.NewEphemeralStore(), arts: memory.NewArtifactStore()}
	clock := memory.NewClock(time.Now().UTC().Truncate(time.Second))
	n.model = scripted.New("chat", sfResponder)
	reg := providers.New()
	reg.Register("chat", func(model.Endpoint) (model.Provider, error) { return n.model, nil })
	sdk := buildtest.SDK(t)
	a, err := arbor.New(ctx, arbor.Config{
		Secret: "sf-secret", NodeID: "node-sf", LeaseTTL: 30 * time.Second, Behavior: "script",
		Model: "scripted-1", ModelAPI: "chat", ModelBaseURL: "http://scripted.invalid", SDK: sdk,
	}, arbor.WithStores(n.coord, n.eph, n.arts, nil), arbor.WithClock(clock), arbor.WithProviders(reg))
	require.NoError(t, err)
	n.app = a
	done := make(chan struct{})
	go func() { defer close(done); _ = a.Node.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case <-a.Node.Ready():
	case <-time.After(30 * time.Second):
		t.Fatal("node not ready")
	}
	n.srv = httptest.NewServer(a.Handler)
	t.Cleanup(n.srv.Close)
	svc, err := a.Issuer.MintUserToken(ctx, "sf-ops", domain.AudienceService, nil, time.Hour)
	require.NoError(t, err)

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(sfApp), 0o644))
	src, err := usecase.CollectBundleSources(dir, "app.ts")
	require.NoError(t, err)
	var built struct {
		OK          bool              `json:"ok"`
		Diagnostics []json.RawMessage `json:"diagnostics"`
	}
	n.must(http.StatusOK, http.MethodPost, "/v1/admin/build", svc,
		map[string]any{"app": "fault-test", "entry": src.Entry, "files": src.Files, "publish": true, "dev": true, "label": "latest"}, &built)
	require.True(t, built.OK, "build: %s", built.Diagnostics)
	n.must(http.StatusOK, http.MethodPut, "/v1/admin/apps/fault-test/settings/environment", svc,
		map[string]any{"name": "fault-test", "role": map[string][]string{"user": {"customer"}}}, nil)
	// sessions run a revision's settings (model.md §6): publishing the same
	// sources again snapshots the settings just put, as `arbor seed` does
	n.must(http.StatusOK, http.MethodPost, "/v1/admin/build", svc,
		map[string]any{"app": "fault-test", "entry": src.Entry, "files": src.Files, "publish": true, "dev": true, "label": "latest"}, &built)

	tok, err := a.Issuer.MintUserToken(ctx, "cust-sf", domain.AudienceCustomer, nil, time.Hour)
	require.NoError(t, err)
	var created struct {
		SessionID string            `json:"session_id"`
		Roots     map[string]string `json:"roots"`
		Token     string            `json:"token"`
	}
	n.must(http.StatusCreated, http.MethodPost, "/v1/apps/"+url.PathEscape("fault-test")+"/ingress/latest/sessions", tok, map[string]any{}, &created)
	if created.Token != "" {
		tok = created.Token
	}
	n.sessionApp = "fault-test"
	n.session, n.front, n.token = created.SessionID, created.Roots["front"], tok
	n.waitFor("the boot turn", func() bool { return n.agent().TurnCount >= 1 })
	return n
}

// sfResponder answers every question with its text, after calling big
// when the question asks for it.
func sfResponder(req model.Request) scripted.Reply {
	q := scripted.LastUserText(req)
	if strings.Contains(q, "big") && !scripted.CalledSinceUser(req, "big") {
		return scripted.Calls(scripted.Call{Name: "big", Args: map[string]any{}})
	}
	return scripted.Text("answer to " + q)
}

func (n *sfNode) must(want int, method, path, token string, body, out any) {
	n.t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(n.t, err)
	req, err := http.NewRequestWithContext(n.ctx, method, n.srv.URL+path, bytes.NewReader(raw))
	require.NoError(n.t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := n.srv.Client().Do(req)
	require.NoError(n.t, err)
	defer res.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(res.Body)
	require.Equal(n.t, want, res.StatusCode, "%s %s: %s", method, path, b.String())
	if out != nil {
		require.NoError(n.t, json.Unmarshal(b.Bytes(), out), b.String())
	}
}

func (n *sfNode) agent() domain.Agent {
	a, err := n.coord.GetAgent(n.ctx, n.front)
	require.NoError(n.t, err)
	return a
}

// say posts a message and waits for the turn it starts to end: the
// agent's turn count moves past where it was.
func (n *sfNode) say(text string) {
	n.t.Helper()
	before := n.agent().TurnCount
	n.must(http.StatusAccepted, http.MethodPost, "/v1/apps/"+n.sessionApp+"/sessions/"+n.session+"/agents/"+n.front+"/messages", n.token,
		map[string]any{"payload": map[string]string{"text": text}}, nil)
	n.waitFor("the turn on "+text, func() bool { a := n.agent(); return a.TurnCount > before && a.LeaseHolder == "node-sf" })
}

func (n *sfNode) waitFor(what string, cond func() bool) {
	n.t.Helper()
	// a poll of the condition, paced by a ticker (as arbortest's
	// WaitLedger): the condition decides, never the time
	deadline := time.Now().Add(20 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !cond() {
		if time.Now().After(deadline) {
			n.t.Fatalf("timed out waiting for %s\n%s", what, n.dump())
		}
		n.app.Node.Kick()
		<-tick.C
	}
}

func (n *sfNode) ledger() []domain.LedgerEntry {
	es, err := n.coord.LedgerSince(n.ctx, n.session, 0, 10000)
	require.NoError(n.t, err)
	return es
}

// replies is the text of every reply outbox row, in order.
func (n *sfNode) replies() []string {
	var out []string
	for _, e := range n.ledger() {
		if e.Entry == "outbox" && e.Kind == "reply" {
			var p struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(e.Payload, &p)
			out = append(out, p.Text)
		}
	}
	return out
}

// crashes counts the turn_crashed events.
func (n *sfNode) crashes() int {
	c := 0
	for _, e := range n.ledger() {
		if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventTurnCrashed {
			c++
		}
	}
	return c
}

func (n *sfNode) state() map[string]any {
	var s map[string]any
	require.NoError(n.t, json.Unmarshal(n.agent().State, &s))
	return s
}

func (n *sfNode) dump() string {
	var b strings.Builder
	for _, e := range n.ledger() {
		b.WriteString(e.Entry + " " + e.Kind + " " + string(e.Payload) + "\n")
	}
	return b.String()
}

// The ephemeral calls a script turn makes fail, each where it is used:
// the hook's scratch write, the context cache read, the delta stream. The
// second turn runs: the scratch write rejects and the bundle sees why (its
// state records it); the cache cannot be read, so the history is rebuilt
// from the committed steps (the model still sees the first question); the
// reply commits; nothing crashed.
func TestEphemeralFaultsTheScriptHostDegrades(t *testing.T) {
	n := sfBoot(t)
	n.say("first question")
	require.Equal(t, "ok", n.state()["scratch"], "scratch works while the store is up")
	cached, ok, err := n.eph.Get(n.ctx, domain.ContextKey(n.session, n.front), time.Now())
	require.NoError(t, err)
	require.True(t, ok && len(cached) > 0, "the first turn cached its context")

	is := func(k domain.Key) func(domain.Key) bool { return func(x domain.Key) bool { return x == k } }
	n.eph.FailWhen("HashSet", is(domain.KVKey(n.session, n.front)), nil)
	n.eph.FailWhen("Get", is(domain.ContextKey(n.session, n.front)), nil)
	for i := 0; i < 8; i++ {
		n.eph.FailWhen("AppendStream", is(domain.DeltaStreamKey(n.session, n.front)), nil)
	}
	asked := len(n.model.Requests())
	n.say("second question")

	assert.Contains(t, n.replies(), "answer to second question", "the reply committed")
	assert.Zero(t, n.crashes(), "no turn crashed:\n%s", n.dump())
	scratch, _ := n.state()["scratch"].(string)
	assert.True(t, strings.HasPrefix(scratch, "failed: "), "the hook saw its scratch write fail: %q", scratch)
	assert.Contains(t, scratch, "unavailable", "with the store's reason")
	reqs := n.model.Requests()[asked:]
	require.NotEmpty(t, reqs)
	var seen strings.Builder
	for _, it := range reqs[0].Items {
		seen.WriteString(it.Text())
		seen.WriteString("\n")
	}
	assert.Contains(t, seen.String(), "first question", "the history was rebuilt from turn_step without the cache")

	n.say("third question")
	assert.Equal(t, "ok", n.state()["scratch"], "scratch works again once the store is back")
}

// The whole ephemeral store is down (model.md §8 "Ephemeral store down":
// no deltas, no live SSE, context rebuilt from turn_step, commits
// unaffected). The turn should complete and its reply commit.
func TestEphemeralDownATurnStillCompletes(t *testing.T) {
	n := sfBoot(t)
	n.say("first question")
	n.eph.Unavailable(true)
	before := n.agent().TurnCount
	n.must(http.StatusAccepted, http.MethodPost, "/v1/apps/"+n.sessionApp+"/sessions/"+n.session+"/agents/"+n.front+"/messages", n.token,
		map[string]any{"payload": map[string]string{"text": "second question"}}, nil)
	n.waitFor("the turn to end, one way or the other", func() bool {
		return n.agent().TurnCount > before || n.crashes() > 0
	})
	assert.Zero(t, n.crashes(), "a turn crashed with the ephemeral store down:\n%s", n.dump())
	assert.Contains(t, n.replies(), "answer to second question", "the reply committed with the store down")
}

// The artifact store fails every write. A turn whose model call is
// recorded as an exchange (an artifact) and whose tool returns more than
// the placeholder threshold (stored as an artifact) still completes: the
// exchange is not recorded, the tool result keeps its preview in the
// journal, the reply commits, nothing crashed.
func TestArtifactWritesFailingTheTurnCompletes(t *testing.T) {
	n := sfBoot(t)
	n.arts.Unavailable(true)
	n.say("please fetch the big document")

	assert.Contains(t, n.replies(), "answer to please fetch the big document")
	assert.Zero(t, n.crashes(), "no turn crashed:\n%s", n.dump())
	n.arts.Unavailable(false)
	list, err := n.arts.List(n.ctx, n.session)
	require.NoError(t, err)
	for _, a := range list {
		assert.NotEqual(t, "text/plain", a.Mime, "no tool result was stored")
	}
	var journal strings.Builder
	for _, e := range n.ledger() {
		if e.Entry == domain.EntryStep && e.Step != nil {
			journal.Write(e.Step.Entries)
		}
	}
	assert.Contains(t, journal.String(), "xxxxxxxx", "the tool result's preview is journaled")
	assert.NotContains(t, journal.String(), strings.Repeat("x", 6000), "not the whole result")
}
