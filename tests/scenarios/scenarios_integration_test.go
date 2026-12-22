//go:build integration

package scenarios_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
	arborredis "github.com/loaapp/arbor/store/redis"
	"github.com/loaapp/arbor/tools"
	"github.com/loaapp/arbor/usecase"
)

// onPostgres boots on the real stores: Postgres (embedded, a fresh
// database per node), Redis (a miniredis per node) and the in-memory
// artifact store. The catalog, the directory and the modules' stores
// follow the coordination store into the same database (planes.go).
func onPostgres(t *testing.T, opts ...arbortest.Option) *arbortest.Node {
	t.Helper()
	coord := integtest.NewCoordinationStore(t, pgAdminURL)
	eph, _ := integtest.NewEphemeralStore(t, arbortest.Start)
	return arbortest.New(t, append(opts, arbortest.WithStart(arbortest.Start),
		arbortest.WithArborOptions(arbor.WithStores(coord, eph, memory.NewArtifactStore(), nil)))...)
}

func TestScenariosOnPostgres(t *testing.T) { runScenarios(t, onPostgres) }

// Two nodes on one Postgres (§2.3, §5.1): the first publishes the app and
// starts a turn, which crashes with the node (a read-only tool in flight
// when the node stops); the second node, which never built or published
// the app, claims the session's actor, resolves its code by the pinned
// digest from the shared catalog, resumes the turn after the committed
// model response (the tool runs again under the same call id, the model
// is not asked for it again) and answers.
func TestTwoNodesOnPostgresContinueATurn(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	coordFor := func() domain.CoordinationStore {
		c, err := postgres.NewCoordinationStore(context.Background(), pool)
		require.NoError(t, err)
		return c
	}
	_, mr := integtest.NewEphemeralStore(t, arbortest.Start)
	ephFor := func() domain.EphemeralStore {
		rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })
		return arborredis.NewEphemeralStore(rdb, "arbor")
	}
	arts := memory.NewArtifactStore() // one artifact store, as S3 would be

	entered := make(chan struct{}, 1)
	slow := domain.LoopTool{Name: "lookup", Parameters: json.RawMessage(`{"type":"object"}`), Annotations: domain.ToolAnnotations{ReadOnly: true},
		Call: func(ctx context.Context, _ domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-ctx.Done() // the node goes down mid-call
			return nil, ctx.Err()
		}}
	fast := domain.LoopTool{Name: "lookup", Parameters: json.RawMessage(`{"type":"object"}`), Annotations: domain.ToolAnnotations{ReadOnly: true},
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{"found":"the harbour key"}`), nil
		}}
	responder := func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, "lookup") {
			return scripted.Text("found the harbour key")
		}
		return scripted.Calls(scripted.Call{Name: "lookup", Args: map[string]any{}})
	}

	// node one, built by hand so the test can stop it
	ctx1, stop1 := context.WithCancel(context.Background())
	defer stop1()
	clock1 := memory.NewClock(arbortest.Start)
	prov1 := scripted.New(arbortest.ModelAPI, responder)
	reg1 := providers.Default()
	reg1.Register(arbortest.ModelAPI, func(model.Endpoint) (model.Provider, error) { return prov1, nil })
	one, err := arbor.New(ctx1, arbor.Config{SDK: buildtest.SDK(t), Secret: "arbortest-secret", NodeID: "node-one", LeaseTTL: 30 * time.Second, Behavior: "script", Auth: "jwt",
		Model: arbortest.ModelName, ModelAPI: arbortest.ModelAPI, ModelBaseURL: "http://scripted.invalid"},
		arbor.WithStores(coordFor(), ephFor(), arts, nil), arbor.WithClock(clock1), arbor.WithIDs(&prefixedUUIDs{node: 1}),
		arbor.WithRandom(domain.SeededRandom(1)), arbor.WithProviders(reg1), arbor.WithToolSource(tools.Static{slow}))
	require.NoError(t, err)
	done1 := make(chan struct{})
	go func() { defer close(done1); _ = one.Node.Run(ctx1) }()
	<-one.Node.Ready()

	svc := domain.WithIdentity(ctx1, arbortest.Service)
	src, err := usecase.CollectBundleSourcesFS(flakyApp, "")
	require.NoError(t, err)
	built, err := one.Build.Do(svc, usecase.BuildCmd{Entry: src.Entry, Files: src.Files, Publish: true, Dev: true, Label: "latest"})
	require.NoError(t, err)
	require.True(t, built.OK, "%v", built.Diagnostics)
	app := built.Published.App
	require.NoError(t, one.PutSettings(ctx1, domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}}))
	ses, err := one.CreateSession.Do(svc, usecase.CreateSessionCmd{App: app, Root: "front"})
	require.NoError(t, err)
	sid := ses.Session.ID
	c, err := one.Callers.Session(svc, sid)
	require.NoError(t, err)
	root, err := one.Roots.OpenRoot(svc, c, "front", domain.ActionPost)
	require.NoError(t, err)
	front := root.Agent.ID
	_, err = one.PostMessage.Do(svc, c, usecase.PostMessageCmd{AgentID: front, Payload: json.RawMessage(`{"text":"where is the key?"}`)})
	require.NoError(t, err)
	one.Node.Kick()
	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("node one never ran the tool")
	}
	stop1() // node one goes down with the call in flight
	<-done1
	require.Len(t, prov1.Requests(), 1, "node one asked the model once")

	// node two: same database, never saw the app's sources
	two := arbortest.New(t, arbortest.WithStart(arbortest.Start), arbortest.WithResponder(responder),
		arbortest.WithArborOptions(arbor.WithStores(coordFor(), ephFor(), arts, nil), arbor.WithIDs(&prefixedUUIDs{node: 2}),
			arbor.WithToolSource(tools.Static{fast})))
	two.Clock.Advance(31 * time.Second) // past node one's lease, if it kept it
	two.Kick()
	r := two.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	assert.Equal(t, []string{"found the harbour key"}, arbortest.Replies(r, front))
	assert.Len(t, two.Model.Requests(), 1, "node two asked only for the answer: the tool call was committed by node one")
	var resumed bool
	for _, st := range r.Steps {
		if st.AgentID == front && strings.Contains(string(st.Entries), "the harbour key") && strings.Contains(string(st.Entries), "function_call_result") {
			resumed = true
			assert.NotContains(t, string(st.Entries), "outcome unknown", "a read-only call runs again")
		}
	}
	assert.True(t, resumed, "node two ran the tool: %s", arbortest.Dump(r))
	assert.Equal(t, ses.Session.Build, r.Session.Build, "the same pinned build digest")
}

// prefixedUUIDs are UUID-form ids that differ per node, so two nodes on
// one database never mint the same.
type prefixedUUIDs struct {
	mu   sync.Mutex
	node int
	n    uint64
}

func (g *prefixedUUIDs) NewID() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	return fmt.Sprintf("00000000-0000-4000-%04d-%012d", 8000+g.node, g.n)
}
