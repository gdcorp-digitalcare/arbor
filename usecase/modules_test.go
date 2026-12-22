package usecase_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Resource modules in the catalog and at the edge (docs/2026-10-04-design-resource.md
// §1, §2), over the memory stores, with a catalog of one module.

// oneModule is a catalog of the module "counter": it accepts null or an
// object, and pins {"start": 0} for null.
type oneModule struct{}

func (oneModule) Accept(uses map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	for name, d := range uses {
		if name != "counter" {
			return nil, domain.Invalid("unknown", domain.FieldDetail("uses."+name, "unknown_module", name))
		}
		if len(d) == 0 || string(d) == "null" {
			d = json.RawMessage(`{"start":0}`)
		}
		out[name] = d
	}
	return out, nil
}

const modulesManifest = `{"app": "tally", "roots": ["table"], "session": {"roles": {"gm": {"max": 1, "principal": true, "may": ["counter.*"]}, "player": {"max": 4, "may": ["counter.read"]}, "watcher": {"max": 4}}, "partition": {"by": "campaign"}, "exposed": ["table"]},
  "inputs": {"campaign": "string"},
  "uses": {"counter": null},
  "agents": {"table": {"participants": ["gm", "player", "watcher"], "modules": {}}}}`

func publishWithModules(t *testing.T, e *env, modules domain.ModuleCatalog, manifest string) error {
	t.Helper()
	b := usecase.Build{Builder: &fakeBuilder{out: usecase.BuilderOutput{Manifest: json.RawMessage(manifest), Bundle: []byte("bundle-js")}},
		Coord: e.cat, Clock: e.clock, TempDir: t.TempDir(), Modules: modules}
	_, err := b.Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "export default 1;"}, Publish: true, Dev: true})
	return err
}

func TestAPublishNeedsTheModulesItDeclares(t *testing.T) {
	e := newEnv(t)
	err := publishWithModules(t, e, nil, modulesManifest)
	require.Error(t, err, "a node with no modules")
	assert.Equal(t, "uses.counter", domain.As(err).Details[0].Field)

	require.NoError(t, publishWithModules(t, e, oneModule{}, modulesManifest))
	_, err = usecase.PublishRevision{Coord: e.cat, Clock: e.clock}.Do(as(service), usecase.PublishRevisionCmd{App: "tally"})
	require.Error(t, err, "a revision is a publish too: refused where the module is missing")
	_, err = usecase.PublishRevision{Coord: e.cat, Clock: e.clock, Modules: oneModule{}}.Do(as(service), usecase.PublishRevisionCmd{App: "tally"})
	require.NoError(t, err)
}

// A session pins what the module accepted and what each role may; the
// edge's access resolves a participant by their standing: in the session, or in
// the partition (the newest session of it where they are present); the
// app scope has operators only.
func TestModuleAccessResolvesTheCallerAndTheScope(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, publishWithModules(t, e, oneModule{}, modulesManifest))
	create := e.create
	create.Modules = oneModule{}
	res, err := create.Do(as(employee), usecase.CreateSessionCmd{App: "tally", Params: json.RawMessage(`{"campaign": "c1"}`)})
	require.NoError(t, err)
	p := domain.ParamsOf(res.Session)
	assert.JSONEq(t, `{"start":0}`, string(p.Uses["counter"]))
	assert.Equal(t, map[string][]string{"gm": {"counter.*"}, "player": {"counter.read"}}, p.May)

	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "tally", Params: json.RawMessage(`{"campaign": "c1"}`)})
	require.Error(t, err, "a node without the module cannot open a session of the app")

	ctx := context.Background()
	ana := domain.Identity{Subject: "ana", Audience: "player", Scopes: []string{domain.ScopeSessionsRead}}
	bo := domain.Identity{Subject: "bo", Audience: "player", Scopes: []string{domain.ScopeSessionsRead}}
	for _, j := range []struct {
		id   domain.Identity
		role string
	}{{ana, "player"}, {bo, "watcher"}} {
		_, err := e.coord.JoinParticipant(ctx, res.Session.ID, domain.Participant{Role: j.role, Subject: j.id.Subject, Audience: j.id.Audience, JoinedAt: e.clock.Now()}, 0)
		require.NoError(t, err)
	}
	access := usecase.Callers{Coord: e.coord, Apps: e.cat, Catalog: oneModule{}}

	got, err := access.Resolve(as(ana), usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsSession, Session: res.Session.ID})
	require.NoError(t, err)
	assert.Equal(t, domain.ModuleScope{App: "tally", Partition: "c1", Session: res.Session.ID}, got.Scope)
	require.NotNil(t, got.Caller.Participant)
	assert.Equal(t, "player", got.Caller.Participant.Role)
	assert.True(t, got.Caller.May("counter.read"))
	assert.False(t, got.Caller.May("counter.write"))

	got, err = access.Resolve(as(ana), usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsPartition, Partition: "c1"})
	require.NoError(t, err, "a standing in the partition")
	assert.Equal(t, "c1", got.Scope.Partition)
	assert.True(t, got.Caller.May("counter.read"))
	assert.JSONEq(t, `{"start":0}`, string(got.Declared))

	got, err = access.Resolve(as(bo), usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsSession, Session: res.Session.ID})
	require.NoError(t, err)
	assert.False(t, got.Caller.May("counter.read"), "a watcher is granted nothing")

	got, err = access.Resolve(as(ana), usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsPartition, Partition: "c2"})
	require.NoError(t, err)
	assert.Nil(t, got.Caller.Participant, "no standing in another partition")
	assert.False(t, got.Caller.May("counter.read"))

	got, err = access.Resolve(as(ana), usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsApp})
	require.NoError(t, err)
	assert.False(t, got.Caller.May("counter.read"), "the app scope has no participants")

	// a route that takes any scope: the session when the request names one,
	// else the partition, else the app
	got, err = access.Resolve(as(ana), usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsAny, Session: res.Session.ID, Partition: "c2"})
	require.NoError(t, err)
	assert.Equal(t, res.Session.ID, got.Scope.Session, "the session wins")
	assert.Equal(t, "c1", got.Scope.Partition, "with its own partition")
	assert.True(t, got.Caller.May("counter.read"))
	got, err = access.Resolve(as(ana), usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsAny, Partition: "c1"})
	require.NoError(t, err)
	assert.Equal(t, domain.ModuleScope{App: "tally", Partition: "c1"}, got.Scope)
	assert.True(t, got.Caller.May("counter.read"), "a standing in the partition")
	got, err = access.Resolve(as(ana), usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsAny})
	require.NoError(t, err)
	assert.Equal(t, domain.ModuleScope{App: "tally"}, got.Scope)
	assert.Nil(t, got.Caller.Participant, "the app")
	got, err = access.Resolve(as(employee), usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsApp})
	require.NoError(t, err)
	assert.True(t, got.Caller.Privileged() && got.Caller.May("counter.write"), "an operator may do every action")
	got, err = access.Resolve(as(service), usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsApp})
	require.NoError(t, err)
	assert.True(t, got.Caller.Privileged() && got.Caller.May("counter.write"), "so may the service audience")

	// a module route's caller delegated for a participant (the delegation
	// authenticator's identity, domain.Delegated) is judged as her, her
	// role's grants and no more: there is no other acting-for rule
	joined, err := e.coord.GetSession(ctx, res.Session.ID)
	require.NoError(t, err)
	ana2, ok := domain.PresentParticipant(joined, "ana")
	require.True(t, ok)
	forAna := domain.WithIdentity(ctx, domain.Delegated(domain.Identity{Subject: ana2.Subject, Audience: ana2.Audience}, service))
	got, err = access.Resolve(forAna, usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsSession, Session: res.Session.ID})
	require.NoError(t, err)
	assert.Equal(t, "ana", got.Caller.Identity.Subject)
	require.NotNil(t, got.Caller.Identity.Actor)
	assert.Equal(t, service.Subject, got.Caller.Identity.Actor.Subject)
	assert.True(t, got.Caller.May("counter.read"))
	assert.False(t, got.Caller.May("counter.write"), "judged as the participant, not as the service")

	_, err = access.Resolve(as(ana), usecase.ModuleRequest{App: "tally", Module: "memory", Needs: domain.ModuleNeedsSession, Session: res.Session.ID})
	assert.True(t, domain.HasCode(err, "not_found.module"), "a module the app does not use: %v", err)
	_, err = access.Resolve(as(ana), usecase.ModuleRequest{App: "other", Module: "counter", Needs: domain.ModuleNeedsSession, Session: res.Session.ID})
	assert.True(t, domain.HasCode(err, "not_found.session"), "a session of another app: %v", err)
	_, err = access.Resolve(as(ana), usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsSession})
	assert.True(t, domain.HasCode(err, "req.invalid"), "no session given: %v", err)
}

// A lifecycle that records what it is told.
type toldLifecycle struct {
	closed   []string
	forked   []string
	imported []string
	deleted  []string
	actors   map[string]string
	// exports is what Export answers; exportErr fails it once
	exports   []domain.ModuleExport
	exportErr error
	exported  []string
}

func (l *toldLifecycle) Closed(_ context.Context, id string) { l.closed = append(l.closed, id) }
func (l *toldLifecycle) Forked(_ context.Context, from, to domain.Session, at int64, actors map[string]string) {
	l.forked = append(l.forked, from.ID+">"+to.ID)
	l.actors = actors
}
func (l *toldLifecycle) Imported(_ context.Context, s domain.Session) {
	l.imported = append(l.imported, s.ID)
}
func (l *toldLifecycle) Deleted(_ context.Context, s domain.Session) {
	l.deleted = append(l.deleted, s.ID)
}
func (l *toldLifecycle) Export(_ context.Context, s domain.Session) ([]domain.ModuleExport, error) {
	if err := l.exportErr; err != nil {
		l.exportErr = nil
		return nil, err
	}
	l.exported = append(l.exported, s.ID)
	return l.exports, nil
}

// Terminating a session tells the lifecycle, which checks whether it
// closed (a fork telling it is the node's e2e, modules_test.go).
func TestTheLifecycleIsTold(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	res := e.createCare(t, customer)
	told := &toldLifecycle{}
	term := usecase.TerminateSession{Coord: e.coord, Clock: e.clock, Lifecycle: told}
	_, err := call0(as(customer), term.Coord, res.Session.ID, term.Do)
	require.NoError(t, err)
	assert.Equal(t, []string{res.Session.ID}, told.closed)
}

// A bundle never declares the outbound module: its target is the
// environment's (an ingress's outbound), whatever the node offers.
func TestABundleNeverDeclaresTheOutboundModule(t *testing.T) {
	e := newEnv(t)
	err := publishWithModules(t, e, anyModule{}, `{"app": "tally", "roots": ["table"], "session": {"exposed": ["table"]}, "uses": {"outbound": {"targets": []}},
  "agents": {"table": {"modules": {}}}}`)
	require.Error(t, err)
	assert.Equal(t, "uses.outbound", domain.As(err).Details[0].Field)
	assert.Equal(t, "environment_only", domain.As(err).Details[0].Code)
}

// anyModule accepts every declaration as given.
type anyModule struct{}

func (anyModule) Accept(uses map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	return uses, nil
}

// The operator scope (domain.ModuleNeedsOperator): a module that is the
// operator's, always on, reached at an app that never declared it (the
// quality module); no declaration, no participant, so only an operator's
// caller holds its actions; an app the node lacks is not found, and a
// caller bound to a partition stands outside the app.
func TestModuleAccessAtTheOperatorScope(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, publishWithModules(t, e, oneModule{}, modulesManifest))
	access := usecase.Callers{Coord: e.coord, Apps: e.cat, Catalog: oneModule{}}
	q := usecase.ModuleRequest{App: "tally", Module: "quality", Needs: domain.ModuleNeedsOperator}

	got, err := access.Resolve(as(employee), q)
	require.NoError(t, err, "the app never declared the module")
	assert.Equal(t, domain.ModuleScope{App: "tally"}, got.Scope)
	assert.Nil(t, got.Declared)
	assert.True(t, got.Caller.Privileged())
	assert.True(t, got.Caller.May("quality.read"))

	ana := domain.Identity{Subject: "ana", Audience: "player", Scopes: []string{domain.ScopeSessionsRead}}
	got, err = access.Resolve(as(ana), q)
	require.NoError(t, err)
	assert.Nil(t, got.Caller.Participant)
	assert.False(t, got.Caller.May("quality.read"), "no participant at the operator scope")

	_, err = access.Resolve(as(employee), usecase.ModuleRequest{App: "ghost", Module: "quality", Needs: domain.ModuleNeedsOperator})
	assert.True(t, domain.HasCode(err, "not_found.app"), "%v", err)
	_, err = access.Resolve(as(bound(employee, "c1")), q)
	forbidden(t, err, "an operator bound to a partition")
}
