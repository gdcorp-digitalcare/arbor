package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	catmem "github.com/loaapp/arbor/catalog/store/memory"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// T0 is the fixture epoch; the clock starts here and tests advance it explicitly.
var T0 = time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)

// manifestJSON is a two-root app: "one" is exposed over http, "two" wiretaps
// "one". "helper" is a non-root definition (a subagent template). The creator
// gets the full customer set; employees may read, post, and terminate. Four
// labels are declared, one per validation rule (pattern, enum, boolean,
// integer with a max length); none is required.
const manifestJSON = `{
  "app": "care",
  "audiences": ["anonymous", "customer"],
  "session": {"exposed": ["one"]},
  "roots": ["one", "two"],
  "inputs": {"greeting": {"type": "boolean"}},
  "labels": {
    "correlation_id": {"type": "string", "pattern": "^[a-z0-9-]{1,64}$"},
    "channel": {"type": "string", "enum": ["web", "sms", "voice"]},
    "sale_captured": {"type": "boolean", "mutable": true},
    "attempts": {"type": "integer", "max_length": 3}
  },
  "agents": {
    "one": {
      "instructions": "be helpful",
      "modules": {"http": {"path": "/chat", "audiences": ["anonymous", "customer"]}},
      "initial_state": {"greeted": false}
    },
    "two": {
      "modules": {"wiretap": {"source": "one"}, "lifetime": {"max": "10m"}}
    },
    "helper": {
      "modules": {}
    }
  }
}`

// manifestV2JSON is the same forest as a v2 bundle: no audiences, grants, or
// http module (those are settings), an entry root, one required var read by
// front's instructions, and two inputs.
const manifestV2JSON = `{
  "app": "care",
  "session": {"exposed": ["one"]},
  "roots": ["one", "two"],
  "labels": {
    "correlation_id": {"type": "string", "pattern": "^[a-z0-9-]{1,64}$"},
    "channel": {"type": "string", "enum": ["web", "sms", "voice"]}
  },
  "vars": {
    "FRONT_PROMPT": {"type": "string", "required": true},
    "TONE": {"type": "string", "enum": ["warm", "terse"], "default": "warm"}
  },
  "inputs": {
    "customer_id": {"type": "string", "pattern": "^c-[0-9]+$", "required": true},
    "vip": {"type": "boolean"},
    "attempts": {"type": "integer", "max_length": 3}
  },
  "agents": {
    "one": {
      "instructions": "var:FRONT_PROMPT",
      "modules": {},
      "initial_state": {"greeted": false}
    },
    "two": {
      "modules": {"wiretap": {"source": "one"}, "lifetime": {"max": "10m"}}
    },
    "helper": {
      "modules": {}
    }
  }
}`

// careSettings is a settings record for manifestV2JSON: anonymous and
// customer callers, both vars, and an app-wide lifetime.
func careSettings() domain.AppSettings {
	return domain.AppSettings{
		App:             "care",
		Roles:           map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)}},
		Vars:            map[string]string{"FRONT_PROMPT": "Be brief.", "TONE": "warm"},
		AppWideSettings: domain.AppWideSettings{Lifetime: &domain.LifetimeConfig{Max: domain.Duration(2 * time.Hour)}}}
}

// employeeScopes and serviceScopes are what the default scope table
// (auth.DefaultScopes: employee and service are the operator audiences)
// gives those audiences at the edge; a use case reads operator status from
// them, never from the audience string (model.md §4).
var (
	employeeScopes = []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}
	serviceScopes  = append(append([]string(nil), employeeScopes...), domain.ScopeAdminWrite)
)

var (
	customer = domain.Identity{Subject: "cust-1", Audience: domain.AudienceCustomer}
	stranger = domain.Identity{Subject: "cust-2", Audience: domain.AudienceCustomer}
	employee = domain.Identity{Subject: "emp-1", Audience: domain.AudienceEmployee, Scopes: employeeScopes}
	service  = domain.Identity{Subject: "svc-1", Audience: domain.AudienceService, Scopes: serviceScopes}
)

func as(id domain.Identity) context.Context { return domain.WithIdentity(context.Background(), id) }

// fakeTokens is a domain.TokenIssuer that records what it minted.
type fakeTokens struct{ minted []string }

func (f *fakeTokens) MintSessionToken(_ context.Context, sessionID string) (string, error) {
	f.minted = append(f.minted, sessionID)
	return "tok-" + sessionID, nil
}

// env wires every use case over one in-memory store.
type env struct {
	coord  *memory.CoordinationStore
	cat    *catmem.Store // the catalog, beside the kernel
	clock  *memory.Clock
	ids    *memory.IDGen
	tokens *fakeTokens
	ramp   int
	// careVariant accumulates a trailing byte per publishCareAgain call, so
	// each republish of the care fixture in a test is a genuinely
	// different build (identical content now reuses a version, §12).
	careVariant string

	create      sessionOpener
	post        usecase.PostMessage
	terminate   usecase.TerminateSession
	get         usecase.GetSession
	putSettings usecase.PutAppSettings
	getSettings usecase.GetAppSettings
}

// sessionOpener is the use case CreateSession as these tests open with it.
type sessionOpener struct {
	usecase.CreateSession
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{
		coord:  memory.NewCoordinationStore(),
		cat:    catmem.New(),
		clock:  memory.NewClock(T0),
		ids:    memory.NewIDGen("id"),
		tokens: &fakeTokens{},
	}
	e.create = sessionOpener{CreateSession: usecase.CreateSession{Coord: e.coord, Catalog: e.cat, Clock: e.clock, IDs: e.ids, Tokens: e.tokens, Ramp: func() int { return e.ramp }}}
	e.post = usecase.PostMessage{Coord: e.coord, Clock: e.clock, IDs: e.ids}
	e.terminate = usecase.TerminateSession{Coord: e.coord, Clock: e.clock}
	e.get = usecase.GetSession{Coord: e.coord}
	e.putSettings = usecase.PutAppSettings{Coord: e.cat, Clock: e.clock, Settings: domain.KernelSettings().WithEnvRefs(testEnvRefs(t))}
	e.getSettings = usecase.GetAppSettings{Coord: e.cat}
	return e
}

// publishManifest registers manifest as a new version of its app and points
// latest at it, through the one way a version comes to exist: a Build whose
// (fake) builder produced this manifest from a one-file source.
func (e *env) publishManifest(t *testing.T, manifest string) published {
	t.Helper()
	e.v1SettingsOnce(t, manifest)
	b := usecase.Build{Builder: &fakeBuilder{out: usecase.BuilderOutput{Manifest: json.RawMessage(manifest), Bundle: []byte("bundle-js")}},
		Coord: e.cat, Clock: e.clock, TempDir: t.TempDir()}
	res, err := b.Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "export default 1;"}, Publish: true, Dev: true})
	require.NoError(t, err)
	require.True(t, res.OK, "%v", res.Diagnostics)
	return publishedOf(t, e.cat, res.Published.App, res.Published.Version)
}

// published is a release as a test reads it back: its version and the
// build it tags.
type published struct {
	App       string
	Version   string
	Hash      string
	Manifest  json.RawMessage
	Artifact  []byte
	Source    *catalog.Source
	SourceMap []byte
	CreatedAt time.Time // the release's
}

// publishedOf reads release version of app and its build from the catalog.
func publishedOf(t *testing.T, c catalog.Store, app string, version string) published {
	t.Helper()
	r, err := c.GetRelease(context.Background(), app, version)
	require.NoError(t, err)
	b, err := c.GetBuild(context.Background(), app, r.Digest)
	require.NoError(t, err)
	return published{App: app, Version: r.Version, Hash: b.Digest, Manifest: b.Manifest, Artifact: b.Artifact, Source: b.Source, SourceMap: b.SourceMap, CreatedAt: r.CreatedAt}
}

// revise publishes the release latest runs with the app's current settings
// as a new revision and moves latest to it (model.md §6): a session pins a
// revision's settings, never the live record, so a test that puts settings
// after publishing revises before creating sessions. Nothing to revise
// before the app's first publish (that publish snapshots the settings).
func (e *env) revise(t *testing.T, app string) {
	t.Helper()
	_, err := usecase.PublishRevision{Coord: e.cat, Clock: e.clock}.Do(as(service), usecase.PublishRevisionCmd{App: app})
	if domain.HasCode(err, "not_found.app") {
		return
	}
	require.NoError(t, err)
}

// publishCare registers the fixture manifest as care v1 and points latest at it.
func (e *env) publishCare(t *testing.T) published {
	t.Helper()
	return e.publishManifest(t, manifestJSON)
}

// v1Settings is what a fixture manifest's v1 audiences said, as the role
// map: the catalog no longer reads those fields, and an app without
// settings runs on catalog.DefaultSettings. Who may post where is each
// exposed root's gate (docs/2026-11-06-design-exposure.md D1); a v1 grant has no
// home.
func v1Settings(t *testing.T, manifest string) (domain.AppSettings, bool) {
	t.Helper()
	var m struct {
		App       string            `json:"app"`
		Audiences []domain.Audience `json:"audiences"`
	}
	require.NoError(t, json.Unmarshal([]byte(manifest), &m))
	if len(m.Audiences) == 0 {
		return domain.AppSettings{}, false
	}
	var admits []domain.Admit
	for _, a := range m.Audiences {
		admits = append(admits, domain.AdmitAudience(a))
	}
	return domain.AppSettings{App: m.App, Roles: map[string][]domain.Admit{"user": admits}}, true
}

// v1SettingsOnce puts v1Settings of manifest before its app's first
// publish, when the test put no settings of its own.
func (e *env) v1SettingsOnce(t *testing.T, manifest string) {
	t.Helper()
	s, ok := v1Settings(t, manifest)
	if !ok {
		return
	}
	if _, err := e.cat.GetAppSettings(context.Background(), s.App); err == nil {
		return
	}
	if rels, err := e.cat.ListReleases(context.Background(), s.App); err == nil && len(rels) > 0 {
		return
	}
	_, err := catalog.PutSettingsAs(context.Background(), e.cat, catalog.SettingsEnvironment, s)
	require.NoError(t, err)
}

// publishCareAgain republishes care as a genuinely different build (a
// trailing byte on the manifest changes its hash): identical content now
// reuses the existing version instead of minting a new one (§12), so a
// test after a second, distinct version calls this instead of publishCare.
func (e *env) publishCareAgain(t *testing.T) published {
	t.Helper()
	e.careVariant += "\n"
	return e.publishManifest(t, manifestJSON+e.careVariant)
}

// createCare publishes care and creates a session as id.
func (e *env) createCare(t *testing.T, id domain.Identity) usecase.CreateSessionResult {
	t.Helper()
	e.publishCare(t)
	res, err := e.create.Do(as(id), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"greeting":true}`)})
	require.NoError(t, err)
	return e.everyRoot(t, res)
}

// everyRoot is res with its Roots refilled from the store: every singleton
// root by name, what the open answers an operator. The open answers the
// outside the exposed roots alone (docs/2026-11-06-design-exposure.md D3), and a test
// that reaches an internal root by id wants the store's view.
func (e *env) everyRoot(t *testing.T, res usecase.CreateSessionResult) usecase.CreateSessionResult {
	t.Helper()
	agents, err := e.coord.ListAgents(context.Background(), res.Session.ID)
	require.NoError(t, err)
	roots := map[string]string{}
	for _, a := range agents {
		if a.ParentID == "" && a.InstanceKey == "" {
			roots[a.Template()] = a.ID
		}
	}
	res.Roots = roots
	return res
}

// dueFor returns the messages due for an agent at the clock's now.
func (e *env) dueFor(t *testing.T, agentID string) []domain.Message {
	t.Helper()
	due, err := e.coord.PeekDue(context.Background(), agentID, e.clock.Now())
	require.NoError(t, err)
	return due
}

// bootAgent runs the boot turn so the agent is running.
func (e *env) bootAgent(t *testing.T, agentID string) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, agentID, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: seqs, Status: domain.AgentRunning, Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, agentID, c.Agent.Epoch))
}

// The session use cases take the caller the edge resolves (usecase.Callers);
// these resolve the identity in ctx against session sid, delegated for the
// participant asP names ("" for none; domain.Delegated, what the delegation
// authenticator builds for a service naming the participant's subject), as
// the edge would, then call do.

func call[Q, R any](ctx context.Context, coord any, sid, asP string, do func(context.Context, domain.Caller, Q) (R, error), q Q) (R, error) {
	c, err := sessionCaller(ctx, asStore(coord), sid, asP)
	if err != nil {
		var zero R
		return zero, err
	}
	return do(ctx, c, q)
}

func call0[R any](ctx context.Context, coord any, sid string, do func(context.Context, domain.Caller) (R, error)) (R, error) {
	c, err := usecase.Callers{Coord: asStore(coord)}.Session(ctx, sid)
	if err != nil {
		var zero R
		return zero, err
	}
	return do(ctx, c)
}

func callRoot(ctx context.Context, coord any, sid, asP, name string, do func(context.Context, domain.Caller, string) (usecase.RootTarget, error)) (usecase.RootTarget, error) {
	c, err := sessionCaller(ctx, asStore(coord), sid, asP)
	if err != nil {
		return usecase.RootTarget{}, err
	}
	return do(ctx, c, name)
}

func callOpen(ctx context.Context, coord any, sid, asP, name string, action domain.Action, do func(context.Context, domain.Caller, string, domain.Action) (usecase.RootTarget, error)) (usecase.RootTarget, error) {
	c, err := sessionCaller(ctx, asStore(coord), sid, asP)
	if err != nil {
		return usecase.RootTarget{}, err
	}
	return do(ctx, c, name, action)
}

// sessionCaller is the caller in ctx at session sid, delegated for
// participant asP ("" for none) by the delegation authenticator's rule
// (auth.Delegate: a service may; an operator only on a development node,
// dev; anyone else is forbidden) naming the participant's subject.
func sessionCaller(ctx context.Context, coord domain.CoordinationStore, sid, asP string) (domain.Caller, error) {
	return sessionCallerOn(ctx, coord, sid, asP, false)
}

func sessionCallerOn(ctx context.Context, coord domain.CoordinationStore, sid, asP string, dev bool) (domain.Caller, error) {
	if asP != "" {
		s, err := coord.GetSession(ctx, sid)
		if err != nil {
			return domain.Caller{}, err
		}
		p, ok := domain.FindParticipant(s, asP)
		if !ok || !p.Present() {
			return domain.Caller{}, domain.NotFound("participant", asP)
		}
		person, _, err := auth.Delegate(ctx, domain.IdentityFrom(ctx), p.Subject, auth.Subjects{Sessions: coord}, dev)
		if err != nil {
			return domain.Caller{}, err
		}
		ctx = domain.WithIdentity(ctx, person)
	}
	return usecase.Callers{Coord: coord}.Session(ctx, sid)
}

// holds is id at session s judged on the session's grants alone (its
// scopes dropped, so an operator is judged as the party it is): what the
// session grants it.
func holds(s domain.Session, id domain.Identity) domain.Caller {
	return domain.SessionCaller(domain.Identity{Subject: id.Subject, Audience: id.Audience}, s)
}

// follow is FollowLedger.Do with the identity in ctx resolved against sid.
func follow(ctx context.Context, coord domain.CoordinationStore, f usecase.FollowLedger, sid string, q usecase.ReadLedgerQuery, fn func(usecase.ReadLedgerResult) error) error {
	c, err := usecase.Callers{Coord: coord}.Session(ctx, sid)
	if err != nil {
		return err
	}
	return f.Do(ctx, c, q, fn)
}

// asStore is the store under coord: a test hands these helpers whatever
// store value it has at hand (often a use case's narrowed Coord field),
// and the store underneath is the whole store.
func asStore(coord any) domain.CoordinationStore { return coord.(domain.CoordinationStore) }

// bundle is release version of app over its build, as the tests read a
// published version (not_found.release when there is none).
func (e *env) bundle(ctx context.Context, app string, version string) (published, error) {
	r, err := e.cat.GetRelease(ctx, app, version)
	if err != nil {
		return published{}, err
	}
	b, err := e.cat.GetBuild(ctx, app, r.Digest)
	if err != nil {
		return published{}, err
	}
	return published{App: app, Version: r.Version, Hash: b.Digest, Manifest: b.Manifest, Artifact: b.Artifact, Source: b.Source, SourceMap: b.SourceMap, CreatedAt: r.CreatedAt}, nil
}

// envDoc is the command that writes s as its app's environment document: what
// a test that holds a whole AppSettings means by "the app's settings".
func envDoc(s domain.AppSettings) usecase.PutAppSettingsCmd {
	return usecase.PutSettingsOf(catalog.SettingsEnvironment, s)
}

// operatorOn is the employee resolved against session sid as the edge
// resolves an operator's caller there; for a session that does not exist,
// the employee's own (the edge's App("")).
func operatorOn(t *testing.T, coord domain.Sessions, sid string) domain.Caller {
	t.Helper()
	s, err := coord.GetSession(context.Background(), sid)
	if domain.HasCode(err, "not_found") || sid == "" {
		return domain.AppCaller(employee, "")
	}
	require.NoError(t, err)
	return domain.SessionCaller(employee, s)
}
