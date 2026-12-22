// Package arbortest boots a whole Arbor node inside a Go test: the
// in-memory stores, an injected clock, deterministic ids and randomness,
// the real TypeScript host and loop, and a scripted model (model/scripted)
// as every agent's provider, so a test runs the real engine end to end
// with no network and no spend. It is what the core's own end-to-end tests
// boot:
//
//	n := arbortest.New(t, arbortest.WithResponder(narrator),
//		arbortest.WithArborOptions(arbor.WithToolSource(dice.RollTool{})))
//	app := n.PublishDir("bundles/pbta")
//	n.PutSettingsFile("bundles/pbta/settings.yaml")
//	ana := n.Identity("ana", "player")
//	ses := n.OpenAs(ana, app, map[string]any{"campaign": "The Salt Roads"})
//	n.Say(ses.Session.ID, "table", "I climb the wall", ana)
//	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { ... })
//
// Over HTTP, n.URL() (an httptest server on the node's whole listener) with n.Identity(...).Token as the bearer.
//
// It imports only exported packages, never internal/, and needs no build
// tag: it is a test helper, safe in any _test.go.
package arbortest

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The model every agent runs on: the scripted provider, under an API name
// of its own (model configs are validated against the registry's APIs).
const (
	ModelAPI  = "scripted"
	ModelName = "scripted-1"
)

// Service is the identity the harness acts as when a test names none
// (publishing, settings, Open): a service, so an operator.
var Service = domain.ServiceIdentity("arbortest")

// Option adjusts the node New boots.
type Option func(*options)

type options struct {
	config     []func(*arbor.Config)
	arborOpts  []arbor.Option
	responder  scripted.Responder
	start      time.Time
	seed       uint64
	timeout    time.Duration
	timers     bool
	runtime    bool
	sqlite     bool
	realTick   bool
	realModule bool
	realCoding bool
	realClock  bool // WithRealStoreClock
}

// WithConfig adjusts the node's config (its auth chain, Dev, a tunable):
// it starts as an in-memory node on the scripted model with the script
// engine, auth "jwt".
func WithConfig(f func(*arbor.Config)) Option {
	return func(o *options) { o.config = append(o.config, f) }
}

// WithArborOptions adds arbor.With… options (tool sources, capabilities,
// library entries). The stores, clock, ids, random and providers
// are the harness's; an option replacing one of them wins.
func WithArborOptions(opts ...arbor.Option) Option {
	return func(o *options) { o.arborOpts = append(o.arborOpts, opts...) }
}

// WithResponder is the scripted model's script (nil answers "ok" to
// everything); Node.Model.SetResponder replaces it later.
func WithResponder(r scripted.Responder) Option { return func(o *options) { o.responder = r } }

// WithRealStoreClock has the node compare its clock with the store's own
// (the root's choice, storeClockFor), for a test about skew. By default the
// harness keeps a nil choice nil (a SQLite node compares nothing) and
// replaces any other with a clock that follows the node's injected one
// (followClock), since a test moves its clock and the database's does not:
// read against the wall clock, every lapse would widen to the cap.
func WithRealStoreClock() Option { return func(o *options) { o.realClock = true } }

// WithStart is the clock's first instant (default: the wall time when New
// runs, to the second). The clock moves only when the test advances it.
func WithStart(t time.Time) Option { return func(o *options) { o.start = t } }

// WithSeed seeds the node's randomness (default 1): the same seed, the
// same draws.
func WithSeed(seed uint64) Option { return func(o *options) { o.seed = seed } }

// startGuard bounds the wait for a node's start: a hang guard, never a
// pause (internal/boundaries: tests never sleep).
const startGuard = 20 * time.Second

// WithTimeout bounds every wait (default 20s): a WaitLedger whose
// condition never holds fails the test then, with the ledger.
func WithTimeout(d time.Duration) Option { return func(o *options) { o.timeout = d } }

// WithFakeTimers has the root's own waits (arbor.WithTimers: the fleet
// key's retry, the secret chain's watch) armed on Node.Timers, fake timers
// over the node's clock, which the test fires after advancing the clock.
func WithFakeTimers() Option { return func(o *options) { o.timers = true } }

// WithFakeRuntimeTimers has the node's own loops (arbor.WithRuntimeTimers:
// the claim poll, the lease renewal, the sweeper, the watchdog, a
// resident's linger and hold, the node's timers) armed on
// Node.RuntimeTimers, fake timers over the node's clock, which the test
// fires after advancing the clock: nothing of the node runs on the wall's
// time beside the injected clock (docs/flakes.md, "a real timer beside an
// injected clock"). The reflect loop keeps the harness's own timer
// (ReflectNow). Without it the loops run on real timers, as a served
// node's do, and a test that waits for the poll or the sweeper waits for
// them in real time.
func WithFakeRuntimeTimers() Option { return func(o *options) { o.runtime = true } }

// WithRealReflectTick leaves the node's reflect loop on the runtime's own
// timers, the wall's, as a served node's is: its reflection, tunables read
// and metrics sample come every ReflectInterval of real time. For a test of
// that tick itself; every other test calls Node.ReflectNow. ReflectNow,
// ReflectArms and ReflectWrites fail on such a node.
func WithRealReflectTick() Option { return func(o *options) { o.realTick = true } }

// WithRealCodingTick leaves the coding module's own waits (its watcher, its
// sweep of the hosts, its prune) on the wall's time, as a served node's are.
// Without it they never fire (arbor.WithCodingAfter) and a test that wants a
// pass calls it. For a test whose workspace runs a real process that ends on
// the machine's own time, which only a tick of the wall can notice.
func WithRealCodingTick() Option { return func(o *options) { o.realCoding = true } }

// WithRealModuleTick leaves the schedules, quality, connections and outbound
// modules' own waits on the wall's time, as a served node's are. Without it
// they never fire (arbor.WithModuleAfter) and a test that wants a pass calls
// it (Pass, Kick, Sweep). For a test of the polling itself.
func WithRealModuleTick() Option { return func(o *options) { o.realModule = true } }

// Node is one booted node.
type Node struct {
	T     testing.TB
	Ctx   context.Context // ends when the test does
	App   *arbor.App
	Clock *memory.Clock
	Model *scripted.Provider // every agent's model; its Requests() are what agents asked
	// Timers are the root's own waits under WithFakeTimers (nil without):
	// Await one armed, advance Clock, then Fire.
	Timers *runtime.FakeTimers
	// RuntimeTimers are the node's own loops' under WithFakeRuntimeTimers
	// (nil without): advance Clock, then Fire.
	RuntimeTimers *runtime.FakeTimers
	// callTimers count the arms of a model call's watch (its heartbeat, its
	// deadline) and the gateway's waits on RuntimeTimers (CallTimerArms)
	callTimers *countedTimers

	reflect *reflectTimers // the reflect loop's timer (nil under WithRealReflectTick)

	scopes  auth.ScopeTable
	timeout time.Duration

	srvOnce sync.Once
	srv     *httptest.Server

	stop     func()
	stopOnce sync.Once
}

// New boots a node and runs it until the test ends.
func New(t testing.TB, opts ...Option) *Node {
	t.Helper()
	o := options{seed: 1, timeout: 20 * time.Second}
	for _, opt := range opts {
		opt(&o)
	}
	if o.start.IsZero() {
		o.start = time.Now().UTC().Truncate(time.Second)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	cfg := arbor.Config{
		Secret: "arbortest-secret", NodeID: "node-arbortest", LeaseTTL: 30 * time.Second, Behavior: "script", Auth: "jwt",
		Model: ModelName, ModelAPI: ModelAPI, ModelBaseURL: "http://scripted.invalid",
	}
	for _, f := range o.config {
		f(&cfg)
	}
	if cfg.SDK == "" {
		// the checkout's SDK copied outside the module: a build against the
		// checkout's own (arbor.DefaultSDK, found upward from the working
		// directory) lists sdk/ and the repository root, which made any
		// top-level change re-run every package that boots a node
		// (CLAUDE.md "Test inputs")
		cfg.SDK = buildtest.SDK(t)
	}
	scopes, err := auth.NewScopeTable(cfg.OperatorAudiences, cfg.AudienceScopes)
	if err != nil {
		t.Fatalf("arbortest: %v", err)
	}
	clock := memory.NewClock(o.start)
	prov := scripted.New(ModelAPI, o.responder)
	reg := providers.Default()
	reg.Register(ModelAPI, func(model.Endpoint) (model.Provider, error) { return prov, nil })
	prior := &priorHook{}
	base := []arbor.Option{
		arbor.WithStores(memory.NewCoordinationStore(), memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
		arbor.WithClock(clock),
		arbor.WithIDs(&uuidGen{}),
		arbor.WithPlacer(domain.PlaceByApp),
		arbor.WithRandom(domain.SeededRandom(o.seed)),
		arbor.WithProviders(reg),
		// the books' floor off: this clock is moved by the test, not by
		// work, so an assembly it measures is no measure (a test opts in
		// with WithArborOptions(arbor.WithBookFloor(...)))
		arbor.WithBookFloor(usecase.BookFloor{}),
		// every turn's Activation.Prior beside the store's steps
		// (prior_hook.go)
		arbor.WithPriorCheck(prior.check),
		// no resident leaves the table with its turn running
		arbor.WithUnregisteredInTurn(func(id string) {
			t.Errorf("arbortest: %s was unregistered with its turn still running", id)
		}),
	}
	if o.sqlite {
		base = append(base, sqliteStores(t))
	}
	if !o.realClock {
		base = append(base, arbor.WithStoreClock(func(chosen domain.StoreClock) domain.StoreClock {
			if chosen == nil {
				return nil
			}
			return followClock{clock}
		}))
	}
	var timers *runtime.FakeTimers
	if o.timers {
		timers = runtime.NewFakeTimers(clock)
		base = append(base, arbor.WithTimers(timers))
	}
	var runtimeTimers *runtime.FakeTimers
	var callTimers *countedTimers
	if o.runtime {
		runtimeTimers = runtime.NewFakeTimers(clock)
		callTimers = &countedTimers{inner: runtimeTimers}
		base = append(base, arbor.WithRuntimeTimers(runtimeTimers), arbor.WithCallTimers(callTimers))
	}
	if !o.realModule {
		// the modules' own loops (schedules, quality, connections, outbound) never fire on their own: a test makes the pass it wants
		base = append(base, arbor.WithModuleAfter(func(time.Duration) <-chan time.Time { return nil }))
	}
	if !o.realCoding {
		// the coding module's own passes (its sweep, watcher, prune) never fire on their own: a test that wants one calls it
		base = append(base, arbor.WithCodingAfter(func(time.Duration) <-chan time.Time { return nil }))
	}
	var reflect *reflectTimers
	if !o.realTick {
		reflect = newReflectTimers(clock)
		base = append(base, arbor.WithReflectTimers(reflect))
	}
	a, err := arbor.New(ctx, cfg, append(base, o.arborOpts...)...)
	if err != nil {
		t.Fatalf("arbortest: build the node: %v", err)
	}
	if a.Coding != nil {
		// registered before the node's stop below: cleanups run last first,
		// so the root goes once the node has stopped
		registerRuntimeRoot(t, a.Coding.RuntimeRoot())
	}
	// A resident's idle hold is a real timer over a duration read off this
	// clock: moving the clock has each resident ask its policy again.
	clock.OnMove(a.Node.WakeResidents)
	// the node owns its coding home while it runs, as a served node does
	// (App.Run): let go once it has stopped, so a restart test's next node
	// on the same home starts
	release, err := a.HoldCodingHome(ctx)
	if err != nil {
		t.Fatalf("arbortest: the coding home: %v", err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = a.Node.Run(ctx) }()
	t.Cleanup(func() {
		// every prior a turn was given was its epoch's steps (prior_hook.go)
		prior.require(t)
		cancel()
		<-done
		// every step the node or a fixture wrote carries its activity note,
		// and the note names the walk's activity (activity_hook.go). The node
		// has stopped, so no step lands between the check's reads of the
		// ledger and of the Activity view; the stores are still open.
		if activityCheckRanStopped != nil {
			select {
			case <-done:
				activityCheckRanStopped(true)
			default:
				activityCheckRanStopped(false)
			}
		}
		requireActivityNotes(t, a)
		release()
		if c, ok := a.TokenSource.(interface{ Close() }); ok {
			c.Close() // a token fetch in flight stops
		}
		_ = a.Stores.Close(context.Background())
		_ = a.Telemetry.Shutdown(context.Background())
	})
	select {
	case <-a.Node.Ready():
	case <-time.After(startGuard):
		t.Fatal("arbortest: the node did not start")
	}
	return &Node{T: t, Ctx: ctx, App: a, Clock: clock, Model: prov, Timers: timers, RuntimeTimers: runtimeTimers, callTimers: callTimers, reflect: reflect, scopes: scopes, timeout: o.timeout,
		stop: func() { cancel(); <-done; release() }}
}

// activityCheckRanStopped, when a test sets it, hears at each node's cleanup
// whether the node had stopped when the activity check began. Only
// arbortest's own tests set it.
var activityCheckRanStopped func(stopped bool)

// Stop ends the node now, its stores left open (a restart test's first
// node: another node starts on the same stores). The test's end stops it
// anyway; Stop again does nothing.
func (n *Node) Stop() {
	n.stopOnce.Do(n.stop)
}

// Handler is the node's whole listener: Arbor's /v1/ routes, the console, /healthz
// and the package registry.
func (n *Node) Handler() http.Handler { return n.App.Handler }

// Server is an httptest server on Handler, started on first use and closed
// with the test.
func (n *Node) Server() *httptest.Server {
	n.srvOnce.Do(func() {
		n.srv = httptest.NewServer(n.App.Handler)
		n.T.Cleanup(n.srv.Close)
	})
	return n.srv
}

// URL is Server's base URL.
func (n *Node) URL() string { return n.Server().URL }

// Caller is an identity a test acts as: in process (Context) or over HTTP
// (Token, a bearer the node verifies).
type Caller struct {
	domain.Identity
	Token string
}

// Context is ctx carrying the caller's identity, for calling a use case
// (App.PostMessage, App.ReadLedger, ...) as them.
func (c Caller) Context(ctx context.Context) context.Context {
	return domain.WithIdentity(ctx, c.Identity)
}

// Identity is a caller: subject in audience, with scopes, or with what the
// node's scope table gives the audience when none are named (an operator
// audience holds the operator scopes); Token is a JWT the node accepts.
func (n *Node) Identity(subject string, audience domain.Audience, scopes ...string) Caller {
	n.T.Helper()
	return n.IdentityIn("", subject, audience, scopes...)
}

// IdentityIn is Identity bound to a partition (the partition claim,
// docs/2026-10-04-design-access.md §6): its token carries the claim and its identity
// the partition; "" is Identity.
func (n *Node) IdentityIn(partition, subject string, audience domain.Audience, scopes ...string) Caller {
	n.T.Helper()
	id := domain.Identity{Subject: subject, Audience: audience, Scopes: scopes, Partition: partition}
	if len(scopes) == 0 {
		id.Scopes = n.scopes.Scopes(id)
	}
	var opts []auth.TokenOption
	if partition != "" {
		opts = append(opts, auth.InPartition(partition))
	}
	tok, err := n.App.Issuer.MintUserToken(n.Ctx, subject, audience, scopes, 24*time.Hour, opts...)
	if err != nil {
		n.T.Fatalf("arbortest: mint a token for %s: %v", subject, err)
	}
	return Caller{Identity: id, Token: tok}
}

// Kick wakes the node's claim loop now rather than at its next poll.
func (n *Node) Kick() { n.App.Node.Kick() }

func (n *Node) service() context.Context { return domain.WithIdentity(n.Ctx, Service) }

// PublishDir builds the app directory from its sources and publishes it
// as latest (what --app does at boot); it returns the app's name.
func (n *Node) PublishDir(dir string) string {
	n.T.Helper()
	return n.Publish(os.DirFS(dir))
}

// Publish builds the app in fsys (entry app.ts; a go:embed of a
// bundle, an fstest.MapFS) from its sources and publishes it as latest, with
// the defaults its arbor.yaml carries; it returns the app's name. A build that fails fails the test with its
// diagnostics.
func (n *Node) Publish(fsys fs.FS) string {
	n.T.Helper()
	src, err := usecase.CollectBundleSourcesFS(fsys, "")
	if err != nil {
		n.T.Fatalf("arbortest: read the app: %v", err)
	}
	res, err := n.App.Build.Do(n.service(), usecase.BuildCmd{Entry: src.Entry, Files: src.Files, Publish: true, Label: "latest",
		Dev: usecase.DevUnlessVersioned(src.Files), Defaults: src.Defaults, Scope: src.Scope})
	if err != nil {
		n.T.Fatalf("arbortest: build: %v", err)
	}
	if !res.OK || res.Published == nil {
		var lines []string
		for _, d := range res.Diagnostics {
			lines = append(lines, fmt.Sprintf("%s:%d:%d: %s: %s", d.File, d.Line, d.Col, d.Severity, d.Message))
		}
		n.T.Fatalf("arbortest: the app did not build:\n%s", strings.Join(lines, "\n"))
	}
	return res.Published.App
}

// PutSettings puts an app's settings as its environment document and
// publishes them as a revision of latest (a session runs a revision's settings, model.md §6), as the boot
// path does after --settings.
func (n *Node) PutSettings(s domain.AppSettings) {
	n.T.Helper()
	if err := n.App.PutSettings(n.Ctx, s); err != nil {
		n.T.Fatalf("arbortest: put settings: %v", err)
	}
}

// PutIngress writes one of app's ingresses (docs/2026-10-23-design-ingress.md §3.2)
// the one way an ingress is written: a draft of that one change, over the
// app's live configuration and its newest revision, staged and published
// as the harness's service identity (it mints nothing). A draft the app
// already has, or a publish its checks refuse, fails the test.
func (n *Node) PutIngress(app string, in catalog.Ingress) {
	n.T.Helper()
	ctx := n.service()
	if _, err := n.App.GetDraft.Do(ctx, app); err == nil {
		n.T.Fatalf("arbortest: put ingress %s: %s has a draft pending", in.Name, app)
	}
	live, err := n.App.Stores.Catalog.GetAppSettings(ctx, app)
	if err != nil && !domain.HasCode(err, "not_found") {
		n.T.Fatalf("arbortest: put ingress %s: read the settings: %v", in.Name, err)
	}
	revs, err := n.App.Stores.Catalog.ListRevisions(ctx, app)
	if err != nil || len(revs) == 0 {
		n.T.Fatalf("arbortest: put ingress %s: %s has no revision (%v)", in.Name, app, err)
	}
	in.App = app
	if _, err := n.App.StageDraft.Do(ctx, usecase.StageDraftCmd{App: app, BaseSettings: live.Version, BaseRevision: revs[len(revs)-1].Number,
		Settings: live, Ingresses: map[string]*catalog.Ingress{in.Name: &in}}); err != nil {
		n.T.Fatalf("arbortest: put ingress %s: stage: %v", in.Name, err)
	}
	if _, err := n.App.PublishDraft.Do(ctx, usecase.PublishDraftCmd{App: app, Note: "ingress " + in.Name}); err != nil {
		_, _ = n.App.DiscardDraft.Do(ctx, app)
		n.T.Fatalf("arbortest: put ingress %s: publish: %v", in.Name, err)
	}
}

// PutSettingsFile is PutSettings from a YAML or JSON file.
func (n *Node) PutSettingsFile(path string) {
	n.T.Helper()
	s, err := arbor.ReadSettingsFile(filepath.Clean(path))
	if err != nil {
		n.T.Fatalf("arbortest: read settings: %v", err)
	}
	n.PutSettings(s)
}

// Open creates a session of app as the harness's service identity, with
// inputs as its params (the inputs object a caller posts as "params"; nil
// for none), through the ingress latest, at the first root the session
// declaration exposes. The harness's service identity is Arbor's own
// (domain.ServiceIdentity): it reaches an internal root too.
func (n *Node) Open(app string, inputs map[string]any) usecase.CreateSessionResult {
	n.T.Helper()
	return n.OpenAs(Caller{Identity: Service}, app, inputs)
}

// OpenAs is Open as the caller.
func (n *Node) OpenAs(c Caller, app string, inputs map[string]any) usecase.CreateSessionResult {
	n.T.Helper()
	return n.open(c, usecase.CreateSessionCmd{App: app, Params: n.params(inputs)})
}

// OpenThrough is Open through the ingress ("" is latest) at the root named
// ("" the first exposed), as the caller (docs/2026-10-23-design-ingress.md §3.3).
func (n *Node) OpenThrough(c Caller, app, ingress, root string, inputs map[string]any) usecase.CreateSessionResult {
	n.T.Helper()
	return n.open(c, usecase.CreateSessionCmd{App: app, Ingress: ingress, Root: root, Params: n.params(inputs)})
}

// OpenAt is the explicit open (docs/2026-10-23-design-ingress.md §3.3), as the
// harness's service identity: app's revision, at the root named ("" the
// first exposed), with no ingress.
func (n *Node) OpenAt(app string, revision int, root string, inputs map[string]any) usecase.CreateSessionResult {
	n.T.Helper()
	return n.open(Caller{Identity: Service}, usecase.CreateSessionCmd{App: app, Revision: revision, Root: root, Params: n.params(inputs)})
}

func (n *Node) params(inputs map[string]any) json.RawMessage {
	if len(inputs) == 0 {
		return nil
	}
	params, _ := json.Marshal(inputs)
	return params
}

func (n *Node) open(c Caller, cmd usecase.CreateSessionCmd) usecase.CreateSessionResult {
	n.T.Helper()
	res, err := n.App.CreateSession.Do(c.Context(n.Ctx), cmd)
	if err != nil {
		n.T.Fatalf("arbortest: open a session of %s: %v", cmd.App, err)
	}
	return res
}

// Say posts text as a user message to the root named root, as the caller
// would through POST /v1/apps/{app}/sessions/{id}/roots/{name}/messages (an
// instanced root's row for the caller is opened first), and kicks the node.
// It returns the agent the message reached.
func (n *Node) Say(sessionID, root, text string, as Caller) string {
	n.T.Helper()
	ctx := as.Context(n.Ctx)
	c, err := n.App.Callers.Session(ctx, sessionID)
	if err != nil {
		n.T.Fatalf("arbortest: %s at %s: %v", as.Subject, sessionID, err)
	}
	t, err := n.App.Roots.OpenRoot(ctx, c, root, domain.ActionPost)
	if err != nil {
		n.T.Fatalf("arbortest: %s reaches %s: %v", as.Subject, root, err)
	}
	payload, _ := json.Marshal(map[string]string{"text": text})
	if _, err := n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: t.Agent.ID, Payload: payload}); err != nil {
		n.T.Fatalf("arbortest: %s says to %s: %v", as.Subject, root, err)
	}
	n.Kick()
	return t.Agent.ID
}

// Roots is every singleton root of the session by its definition name,
// read from the store: the operator's view. The open answers the outside
// the exposed roots alone (docs/2026-11-06-design-exposure.md D3), so a test that
// reaches an internal root by id reads it here.
func (n *Node) Roots(sessionID string) map[string]string {
	n.T.Helper()
	agents, err := n.App.Stores.Coord.ListAgents(n.Ctx, sessionID)
	if err != nil {
		n.T.Fatalf("arbortest: list the agents of %s: %v", sessionID, err)
	}
	roots := map[string]string{}
	for _, a := range agents {
		if a.ParentID == "" && a.InstanceKey == "" {
			roots[a.Template()] = a.ID
		}
	}
	return roots
}

// Outbox is the session's whole outbox read as the caller reads it (what a
// participant reads, from the first entry: usecase.ReadOutbox, every page).
func (n *Node) Outbox(sessionID string, as Caller) []domain.OutsideEntry {
	n.T.Helper()
	ctx := as.Context(n.Ctx)
	c, err := n.App.Callers.Session(ctx, sessionID)
	if err != nil {
		n.T.Fatalf("arbortest: %s at %s: %v", as.Subject, sessionID, err)
	}
	var out []domain.OutsideEntry
	q := usecase.ReadOutboxQuery{Limit: usecase.MaxOutboxLimit}
	for {
		res, err := n.App.ReadOutbox.Do(ctx, c, q)
		if err != nil {
			n.T.Fatalf("arbortest: %s reads the outbox of %s: %v", as.Subject, sessionID, err)
		}
		out = append(out, res.Entries...)
		if !res.More {
			return out
		}
		q.After = res.Next
	}
}

// Tail is what the root named root's tail holds now for the caller (GET
// /v1/apps/{app}/sessions/{id}/roots/{name}/events from the start: its
// Gateway's stream as the pump appended it, as usecase.Tail reads it),
// without waiting: the outbox frames only (the live stream is tailed from
// the moment a tail opens, so a read after the fact holds none).
func (n *Node) Tail(sessionID, root string, as Caller) []usecase.TailFrame {
	n.T.Helper()
	ctx := as.Context(n.Ctx)
	c, err := n.App.Callers.Session(ctx, sessionID)
	if err != nil {
		n.T.Fatalf("arbortest: %s at %s: %v", as.Subject, sessionID, err)
	}
	t, err := n.App.Roots.FindRoot(ctx, c, root)
	if err != nil || t.Agent == nil {
		n.T.Fatalf("arbortest: %s finds %s: %v", as.Subject, root, err)
	}
	if err := n.App.Tail.May(c, *t.Agent); err != nil {
		n.T.Fatalf("arbortest: %s tails %s: %v", as.Subject, root, err)
	}
	var out []usecase.TailFrame
	var cur usecase.TailCursor
	for {
		was := cur.Outbox
		frames, err := n.App.Tail.Read(ctx, &c, *t.Agent, &cur, false)
		if err != nil {
			n.T.Fatalf("arbortest: %s tails %s: %v", as.Subject, root, err)
		}
		for _, f := range frames {
			if !f.Live {
				out = append(out, f)
			}
		}
		if cur.Outbox == was {
			return out
		}
	}
}

// Ledger is the session's whole ledger as an operator reads it (every row,
// every step, the agents as they are now).
func (n *Node) Ledger(sessionID string) usecase.ReadLedgerResult {
	n.T.Helper()
	all, err := n.ledgerOf(n.Ctx, sessionID)
	if err != nil {
		n.T.Fatalf("arbortest: %v", err)
	}
	return all
}

// ledgerOf is Ledger on ctx, its failure returned: the dump's read, which
// must not fail the test from a goroutine it may abandon.
func (n *Node) ledgerOf(ctx context.Context, sessionID string) (usecase.ReadLedgerResult, error) {
	var all usecase.ReadLedgerResult
	as := domain.WithIdentity(ctx, Service)
	svc, err := n.App.Callers.Session(as, sessionID)
	if err != nil {
		return all, fmt.Errorf("the service at %s: %w", sessionID, err)
	}
	err = usecase.FollowLedger{Ledger: n.App.ReadLedger}.Do(as, svc, usecase.ReadLedgerQuery{Limit: 1000}, func(r usecase.ReadLedgerResult) error {
		all.Session, all.Agents, all.Stuck = r.Session, r.Agents, r.Stuck
		all.Entries = append(all.Entries, r.Entries...)
		all.Steps = append(all.Steps, r.Steps...)
		all.LastPos, all.Fetched = r.LastPos, len(all.Entries)
		if r.More(usecase.ReadLedgerQuery{Limit: 1000}) {
			return nil
		}
		return usecase.StopFollowing
	})
	if err != nil {
		return all, fmt.Errorf("read the ledger: %w", err)
	}
	return all, nil
}

// WaitLedger rereads the session's ledger (Ledger), kicking the node
// between reads, until pred holds, and returns that read; past the
// timeout it fails the test with the ledger's rows and WaitDump. pred
// always sees the whole ledger, read whole, but a tick reads it whole only
// when a cheap read of the session says it moved (ledgerWatch; at least
// every fullEvery ticks regardless, for a pred that reads more than the
// ledger), so the wait does not hold a one-connection store's lock away
// from the node it waits on.
func (n *Node) WaitLedger(sessionID string, pred func(usecase.ReadLedgerResult) bool) usecase.ReadLedgerResult {
	n.T.Helper()
	why := "waiting on the ledger of " + sessionID
	return n.waitFor(sessionID, func(w *ledgerWatch) (usecase.ReadLedgerResult, bool, string, func()) {
		r, fresh := w.read()
		return r, fresh && pred(r), why, n.Kick
	})
}

// WaitQuiet waits until the session has nothing left to do and returns
// that read: every message addressed to an actor that is not closed has
// been consumed, and every actor's newest step ended its turn (Quiet). It
// is a condition, not a pause: a test that goes on once "nothing moved for
// a while" passes on a fast machine and reorders the ledger on a slow one.
// A wake an actor set for itself (a timer: a join's or a held call's
// timeout) is not counted, due or not: wait on what it causes instead. A
// message its actor's wake policy holds back for good (a batch that never
// fills) keeps a session from being quiet.
func (n *Node) WaitQuiet(sessionID string) usecase.ReadLedgerResult {
	n.T.Helper()
	return n.WaitLedger(sessionID, Quiet)
}

// WaitAtRest waits until the node has nothing of its own left to do for the
// session, so that views of it taken one after the other describe the same
// thing. At rest means: every turn ended (WaitQuiet); every lifecycle call
// owed to a resource module for it made and acknowledged (the node makes
// them right after the commit that closed the session, which a reader of
// the ledger sees first); and every outbox entry bound for a Gateway
// appended to its stream and marked delivered (the pump runs after the
// commit too). Each is a condition read from the store, never a pause; the
// node's sweep is run between reads, as a clock would, so a call or a
// delivery that failed once is made again. A session that is not at rest
// when a test captures one view changes before it captures the next.
func (n *Node) WaitAtRest(sessionID string) usecase.ReadLedgerResult {
	n.T.Helper()
	return n.waitFor(sessionID, func(w *ledgerWatch) (usecase.ReadLedgerResult, bool, string, func()) {
		return n.restOf(sessionID, w)
	})
}

// Quiet reports whether a ledger read shows nothing left to do (WaitQuiet).
func Quiet(r usecase.ReadLedgerResult) bool {
	closed := map[string]bool{}
	for _, a := range r.Agents {
		closed[a.ID] = a.Status == domain.AgentClosed
	}
	consumed := map[int64]bool{}
	for _, e := range r.Entries {
		if e.Entry == "processed" {
			consumed[e.Seq] = true
		}
	}
	for _, e := range r.Entries {
		if e.Entry == "message" && e.Kind != string(domain.KindWake) && e.ToAgent != "" && !closed[e.ToAgent] && !consumed[e.Seq] {
			return false
		}
	}
	type at struct {
		epoch int64
		step  int
	}
	newest, final := map[string]at{}, map[string]bool{}
	for _, st := range r.Steps {
		if n, ok := newest[st.AgentID]; !ok || st.Epoch > n.epoch || (st.Epoch == n.epoch && st.Step > n.step) {
			newest[st.AgentID], final[st.AgentID] = at{st.Epoch, st.Step}, st.Final
		}
	}
	for id, f := range final {
		if !f && !closed[id] {
			return false
		}
	}
	return true
}

// Replies is the text of every reply the agent sent, in order.
func Replies(r usecase.ReadLedgerResult, agentID string) []string {
	var out []string
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.Kind == "reply" && e.FromAgent == agentID {
			var p struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(e.Payload, &p)
			out = append(out, p.Text)
		}
	}
	return out
}

// Dump is the ledger's rows, one per line, for a failure message.
func Dump(r usecase.ReadLedgerResult) string {
	var b strings.Builder
	for _, e := range r.Entries {
		fmt.Fprintf(&b, "%4d %-9s %-22s from=%s to=%s %s\n", e.Pos, e.Entry, e.Kind, e.FromAgent, e.ToAgent, truncate(string(e.Payload), 160))
	}
	return b.String()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// uuidGen is deterministic ids in UUID form: 00000000-0000-4000-8000-000000000001, ...
type uuidGen struct {
	mu sync.Mutex
	n  uint64
}

func (g *uuidGen) NewID() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", g.n)
}
