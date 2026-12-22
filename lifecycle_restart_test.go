package arbor_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module"
	memmod "github.com/loaapp/arbor/module/memory"
	memmem "github.com/loaapp/arbor/module/memory/store/memory"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/usecase"
)

// The lifecycle calls the kernel owes the modules are durable
// (domain.LifecycleCall): a node that stops between the kernel's write and
// the module call does not lose the call. A new node on the same stores
// makes it on its first sweep, from the store's record alone.

// restartApp keeps notes through the memory module.
var restartApp = fstest.MapFS{"app.ts": {Data: []byte(`import { agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'Keep notes.' }).wake('chat');

export default bundle({ app: 'keeper', roots: [table], session: { exposed: [table] }, uses: { memory: {} } });
`)}}

// restartStores is one database a node is started on, again and again:
// open gives a fresh handle to it (the memory profile's is the same store
// every time), with the memory module's store on that handle.
type restartStores struct {
	open func(t *testing.T) (domain.CoordinationStore, memmod.Store)
	opts []arbor.Option // the planes a profile without a database shares
}

func memoryRestartStores() restartStores {
	coord, notes := memory.NewCoordinationStore(), memmem.New()
	return restartStores{open: func(*testing.T) (domain.CoordinationStore, memmod.Store) { return coord, notes },
		opts: []arbor.Option{arbor.WithCatalog(catmem.New())}}
}

func sqliteRestartStores(t *testing.T) restartStores {
	path := filepath.Join(t.TempDir(), "arbor.db")
	return restartStores{open: func(t *testing.T) (domain.CoordinationStore, memmod.Store) {
		s := arbortest.OpenSQLite(t, path)
		notes, err := arbor.MemoryStore(context.Background(), s)
		require.NoError(t, err)
		return s, notes
	}}
}

// failForkOnce is the memory module with its fork failing n times.
type failForkOnce struct {
	*memmod.Module
	mu sync.Mutex
	n  int
}

func (m *failForkOnce) SessionForkedAs(ctx context.Context, from, to module.SessionRef, at int64, asOf time.Time, actors map[string]string) error {
	m.mu.Lock()
	fail := m.n > 0
	m.n--
	m.mu.Unlock()
	if fail {
		return domain.Unavailable("memory: down for the fork", nil)
	}
	return m.Module.SessionForkedAs(ctx, from, to, at, asOf, actors)
}

func (m *failForkOnce) SessionForked(ctx context.Context, from, to module.SessionRef, at int64, asOf time.Time) error {
	return m.SessionForkedAs(ctx, from, to, at, asOf, nil)
}

// firstNode is a node started by hand on st, so the test can stop it: the
// app published, a session open with a session note.
type firstNode struct {
	app   *arbor.App
	coord domain.CoordinationStore
	notes *memmod.Module
	sid   string
	svc   context.Context
	stop  func()
}

func startFirstNode(t *testing.T, st restartStores, mem func(memmod.Store) module.Module) *firstNode {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	coord, store := st.open(t)
	clock := memory.NewClock(arbortest.Start)
	prov := scripted.New(arbortest.ModelAPI, nil)
	reg := providers.Default()
	reg.Register(arbortest.ModelAPI, func(model.Endpoint) (model.Provider, error) { return prov, nil })
	opts := append([]arbor.Option{arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
		arbor.WithClock(clock), arbor.WithIDs(&restartIDs{node: 1}), arbor.WithRandom(domain.SeededRandom(1)), arbor.WithProviders(reg),
		arbor.WithModule(mem(store))}, st.opts...)
	a, err := arbor.New(ctx, arbor.Config{SDK: buildtest.SDK(t), Secret: "arbortest-secret", NodeID: "node-one", LeaseTTL: 30 * time.Second, Behavior: "script", Auth: "jwt", Dev: true,
		Model: arbortest.ModelName, ModelAPI: arbortest.ModelAPI, ModelBaseURL: "http://scripted.invalid"}, opts...)
	require.NoError(t, err)
	done := make(chan struct{})
	go func() { defer close(done); _ = a.Node.Run(ctx) }()
	<-a.Node.Ready()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		<-done
		if _, ok := coord.(*sqlite.Store); ok {
			_ = a.Stores.Close(context.Background())
		}
	}
	t.Cleanup(stop)

	svc := domain.WithIdentity(ctx, arbortest.Service)
	src, err := usecase.CollectBundleSourcesFS(restartApp, "")
	require.NoError(t, err)
	built, err := a.Build.Do(svc, usecase.BuildCmd{Entry: src.Entry, Files: src.Files, Publish: true, Dev: true, Label: "latest"})
	require.NoError(t, err)
	require.True(t, built.OK, "%v", built.Diagnostics)
	app := built.Published.App
	require.NoError(t, a.PutSettings(ctx, domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}}))
	ses, err := a.CreateSession.Do(svc, usecase.CreateSessionCmd{App: app, Root: "table"})
	require.NoError(t, err)
	notes := memmod.New(store, clock)
	_, err = notes.Write(ctx, operatorAt(ses.Session), memmod.Decl{Scopes: []string{"session/all"}}, "n1", memmod.Op{Key: "scene", Text: "the mill at dusk", Scope: "session/all"})
	require.NoError(t, err)
	return &firstNode{app: a, coord: coord, notes: notes, sid: ses.Session.ID, svc: svc, stop: stop}
}

// restartIDs are UUID-form ids that differ per node, so two nodes on one
// database never mint the same.
type restartIDs struct {
	mu   sync.Mutex
	node int
	n    uint64
}

func (g *restartIDs) NewID() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	return fmt.Sprintf("00000000-0000-4000-%04d-%012d", 9000+g.node, g.n)
}

func operatorAt(s domain.Session) memmod.Viewer {
	return memmod.Viewer{App: s.App, Partition: s.Partition, Session: s.ID, Operator: true, By: "operator:ops"}
}

// sessionNotes is the notes of session sid, by key, as the module keeps
// them.
func sessionNotes(t *testing.T, store memmod.Store, app, sid string) []string {
	t.Helper()
	ns, err := memmod.New(store, nil).List(context.Background(), memmod.Viewer{App: app, Session: sid, Operator: true}, memmod.Decl{}, "", "")
	require.NoError(t, err)
	var out []string
	for _, n := range ns {
		if n.Session == sid {
			out = append(out, n.Key)
		}
	}
	return out
}

// closeRoots ends the session with a kill of each root: the kernel's write
// closes it.
func closeRoots(t *testing.T, coord domain.CoordinationStore, sid string) {
	t.Helper()
	ctx := context.Background()
	agents, err := coord.ListAgents(ctx, sid)
	require.NoError(t, err)
	for _, a := range agents {
		if a.ParentID == "" {
			_, err := coord.KillSubtree(ctx, a.ID, arbortest.Start.Add(time.Minute))
			require.NoError(t, err)
		}
	}
	s, err := coord.GetSession(ctx, sid)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, s.Status)
}

// secondNode starts a new node on st's database and returns it with the
// memory module's store it reads.
func secondNode(t *testing.T, st restartStores) (*arbortest.Node, domain.CoordinationStore, memmod.Store) {
	t.Helper()
	coord, store := st.open(t)
	n := arbortest.New(t, arbortest.WithStart(arbortest.Start.Add(time.Hour)),
		arbortest.WithArborOptions(append([]arbor.Option{arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
			arbor.WithIDs(&restartIDs{node: 2}), arbor.WithModule(memmod.New(store, nil))}, st.opts...)...))
	return n, coord, store
}

func owedOf(t *testing.T, s domain.Sessions, sid string) []domain.LifecycleCall {
	t.Helper()
	cs, err := s.OwedLifecycleCalls(context.Background(), sid, 0)
	require.NoError(t, err)
	return cs
}

// The node stops after the kernel purged a session and before the memory
// module heard of it: the purge's call is owed in the store, and a new
// node's first sweep makes it, so the session's notes go.
func runPurgeSurvivesARestart(t *testing.T, st restartStores) {
	one := startFirstNode(t, st, func(s memmod.Store) module.Module { return memmod.New(s, nil) })
	require.Equal(t, []string{"scene"}, sessionNotes(t, one.notes.Store(), "keeper", one.sid))
	closeRoots(t, one.coord, one.sid)
	// the kernel's purge (PurgeSession's step 3), then the node goes down
	// before step 4 tells the modules
	deleted, err := one.coord.DeleteSession(context.Background(), one.sid)
	require.NoError(t, err)
	require.True(t, deleted)
	one.stop()

	two, coord, store := secondNode(t, st)
	owed := owedOf(t, coord, one.sid)
	// Two calls are owed: the memory module's session_deleted (it declared
	// the module) and the one session_purged every SessionPurger is told of,
	// whatever the bundle uses (Module empty).
	require.Len(t, owed, 2, "the purge's calls are owed, though the session is gone")
	calls := map[string]string{}
	for _, c := range owed {
		calls[c.Call] = c.Module
	}
	assert.Equal(t, map[string]string{domain.ModuleSessionDeleted: memmod.Name, domain.ModuleSessionPurged: ""}, calls)
	require.Equal(t, []string{"scene"}, sessionNotes(t, store, "keeper", one.sid), "nobody told the module yet")

	two.App.Node.Sweep()
	assert.Empty(t, sessionNotes(t, store, "keeper", one.sid), "the new node's first sweep made the call")
	assert.Empty(t, owedOf(t, coord, ""), "and both were acknowledged")
}

// A fork whose module call failed (the memory module down) and whose node
// then stopped: the fork's call stays owed, the failure is on the fork's
// ledger, and a new node's first sweep gives the fork its notes.
func runForkSurvivesAFailureAndARestart(t *testing.T, st restartStores) {
	var failing *failForkOnce
	one := startFirstNode(t, st, func(s memmod.Store) module.Module {
		failing = &failForkOnce{Module: memmod.New(s, nil), n: 1}
		return failing
	})
	closeRoots(t, one.coord, one.sid)
	ledger, err := one.coord.LedgerSince(context.Background(), one.sid, 0, 0)
	require.NoError(t, err)
	c, err := usecase.Callers{Coord: one.coord}.Session(one.svc, one.sid)
	require.NoError(t, err)
	fork, err := one.app.ForkSession.Do(one.svc, c, usecase.ForkSessionCmd{At: ledger[len(ledger)-1].Pos})
	require.NoError(t, err, "a module's failure does not fail the fork")
	fid := fork.Session.ID
	assert.Empty(t, sessionNotes(t, one.notes.Store(), "keeper", fid), "the module was down")
	failed, err := one.coord.LedgerEvents(context.Background(), fid, []string{domain.LedgerEventModuleFailed}, 0, 0)
	require.NoError(t, err)
	require.Len(t, failed, 1, "the failure is on the fork's ledger")
	var f domain.ModuleFailure
	require.NoError(t, json.Unmarshal(failed[0].Payload, &f))
	assert.Equal(t, domain.ModuleFailure{Module: memmod.Name, Call: domain.ModuleSessionForked, Error: f.Error, From: one.sid, At: ledger[len(ledger)-1].Pos}, f)
	one.stop()

	two, coord, store := secondNode(t, st)
	require.Len(t, owedOf(t, coord, fid), 1, "the fork's call is still owed")
	two.App.Node.Sweep()
	assert.Equal(t, []string{"scene"}, sessionNotes(t, store, "keeper", fid), "the fork has its notes")
	assert.Equal(t, []string{"scene"}, sessionNotes(t, store, "keeper", one.sid), "and the origin keeps its own")
	assert.Empty(t, owedOf(t, coord, ""))
}

func TestAPurgeSurvivesARestart(t *testing.T) {
	t.Run("memory", func(t *testing.T) { runPurgeSurvivesARestart(t, memoryRestartStores()) })
	t.Run("sqlite", func(t *testing.T) { runPurgeSurvivesARestart(t, sqliteRestartStores(t)) })
}

func TestAForkSurvivesAFailureAndARestart(t *testing.T) {
	t.Run("memory", func(t *testing.T) { runForkSurvivesAFailureAndARestart(t, memoryRestartStores()) })
	t.Run("sqlite", func(t *testing.T) { runForkSurvivesAFailureAndARestart(t, sqliteRestartStores(t)) })
}
