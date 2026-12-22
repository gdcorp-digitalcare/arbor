package floors_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/usecase"
)

// The floors for every caller kind (docs/2026-10-04-design-access.md §2 "The route
// table says who may call", "Three floors"): every route of
// httpapi.Routes(), with its own method, called as an operator, a service,
// a participant of each role (the gm, two players, a watcher whose role is
// granted ledger.read), an outsider who never joined and an anonymous
// caller. The status class each gets is derived from the route's declared
// Access (its class, its coarse scope through the node's scope table, its
// actions through the caller resolved against the session, its When
// variant), never hand-listed; and no body a caller who does not read the
// ledger receives carries a step, a recorded entry, an actor's state, the
// definition, spend, or another participant's whisper.
//
// A new route is covered without editing this test: a path parameter the
// matrix does not know fails it.

// floorsMatrixAppTS is floorsAppTS with a third role: the watcher, granted
// ledger.read (the floor is a grant, not a wall), and the memory module, so
// the module routes ask a role's grants (the gm may every memory action,
// a player reads, the watcher may none; note x is declared among all, so
// the gm's write lands).
const floorsMatrixAppTS = `import { actor, agent, bundle, isMessage } from '@arbor/sdk';

const table = agent('table', { instructions: 'definition-marker: you narrate.' })
  .wake('chat')
  .participants(['gm', 'player'])
  .tool({
    name: 'note',
    description: 'Note something behind the screen.',
    params: { type: 'object', properties: { text: { type: 'string' } }, required: ['text'] },
    handler: (args, ctx) => {
      ctx.event('floors.secret', { text: 'none-marker' });
      return { ok: true };
    },
  });

const whisperer = actor('whisperer', {
  async receive(ctx, batch) {
    for (const m of batch) {
      if (!isMessage(m, 'user_msg')) continue;
      ctx.state.secret = 'state-marker';
      await ctx.call('lookup', async () => ({ found: 'recorded-marker' }));
      ctx.emit('reply', { text: 'heard by all' });
      for (const p of ctx.participants) ctx.emit('whisper', { text: 'whisper-for-' + p.id }, { for: p.id });
    }
  },
}).wake('chat').participants(['player']);

export default bundle({
  app: 'floorsmatrix',
  roots: [table, whisperer],
  session: { roles: {
    gm: { max: 1, principal: true, may: ['memory.*'] },
    player: { max: 4, may: ['memory.read'] },
    watcher: { max: 4, may: ['ledger.read'] },
    uploader: { max: 4, may: ['session.upload'] },
  }, exposed: [table, whisperer] },
  uses: { memory: { notes: { x: {} } } },
});
`

// matrixCaller is one kind of caller: who it is as the edge sees it (its
// scopes the node's scope table's, an anonymous caller's the edge's
// anonymous scopes too), its bearer ("" for none) and its role.
type matrixCaller struct {
	name  string
	role  string // the role it joins as; "" for none
	id    domain.Identity
	token string
}

// matrixFixture is the node, the app, and the session the reads run on.
type matrixFixture struct {
	n       *arbortest.Node
	app     string
	sid     string
	agents  []string // table, whisperer
	callers []matrixCaller
	seats   map[string]map[string]string // session -> caller name -> participant id
	roots   map[string][]string          // session -> its root agents (table, whisperer)
	markers map[string]string            // every marker -> what carries it
	scopes  auth.ScopeTable
	// anonymousApp: the app's settings admit the anonymous audience (the
	// other half of "supports anonymous callers", docs/model.md §4).
	anonymousApp bool
}

// matrixLast are the routes the mutating sweep runs last for each caller,
// in this order: each ends the caller's standing in its throwaway session
// (a seat left, the session ended, archived, then purged), so a route after them
// would be judged against a session that is no longer the fixture. The
// order only; their expectation is derived like every other route's.
var matrixLast = []string{"participants.leave", "sessions.terminate", "sessions.operator_terminate", "sessions.archive", "sessions.purge"}

// matrixException is a route whose use case asks a fine question the
// declaration does not carry, beyond the route-mode rule the matrix
// derives (domain.Caller.Reaches): a caller the declaration admits may
// also get one of these statuses from it. A caller the declaration
// refuses is still checked exactly.
type matrixException struct {
	reason string
	also   []int
}

// matrixExceptions are the routes the declaration alone cannot classify,
// by route name, each with its reason. A key naming a route that no longer
// exists fails the test.
var matrixExceptions = map[string]matrixException{
	"session.fork": {"forking is development mode's: on a node not in --dev the use case refuses whoever the edge admits (usecase.ForkSession)",
		[]int{http.StatusForbidden}},
	"dev.tokens.mint": {"a participant's token is development mode's: on a node not in --dev the use case refuses whoever the edge admits (usecase.MintDevToken)",
		[]int{http.StatusForbidden}},
	"sessions.open": {"the app's role map decides at its door (domain.AppSettings.OpenThrough): an anonymous caller is unauthenticated where the app admits no anonymous callers, another audience forbidden",
		[]int{http.StatusUnauthorized, http.StatusForbidden}},
	"sessions.create": {"the explicit open is an operator's or a service's (domain.Caller.Privileged, docs/2026-10-23-design-ingress.md §3.3): anyone else holding sessions:create is forbidden, told the ingress path",
		[]int{http.StatusUnauthorized, http.StatusForbidden}},
	"sessions.find": {"?mine=true is the caller's own sessions: an anonymous caller has none and is unauthenticated (usecase.FindSessions)",
		[]int{http.StatusUnauthorized}},
	"a2a.rpc": {"an a2a ingress refuses an anonymous caller at the door, whatever scope the anonymous audience holds (K-66, httpapi.a2aRPC): auth.unauthenticated",
		[]int{http.StatusUnauthorized}},
	"participants.leave": {"a seat is its holder's to leave, or a session.grant holder's (domain.Seats.Leave); the sweep leaves once, and its second request finds the caller no longer seated",
		[]int{http.StatusForbidden}},
	"participants.identify": {"identifying needs the session token's proof or session.grant (domain.Seats.Identify), and the dummy body carries no proof",
		[]int{http.StatusUnauthorized, http.StatusForbidden}},
}

// matrixKnownBugs are cells that contradict the declaration today, each
// with the bug; the test fails when one stops contradicting it (fixed:
// remove the entry).
var matrixKnownBugs = map[string]string{}

func TestFloorsMatrixInMemory(t *testing.T) {
	runFloorsMatrix(t, arbortest.New(t, floorsMatrixOptions()...), false)
}

// The same matrix on an app whose settings admit the anonymous audience: an
// anonymous caller's refusals there are 403 (the route supports it, a grant
// would change the answer), where the app does not admit it every route
// that names the app or a session is 401.
func TestFloorsMatrixOnAnAppThatAdmitsAnonymousCallers(t *testing.T) {
	runFloorsMatrix(t, arbortest.New(t, floorsMatrixOptions()...), true)
}

func TestFloorsMatrixOnSQLite(t *testing.T) {
	runFloorsMatrix(t, arbortest.New(t, append(floorsMatrixOptions(), arbortest.WithSQLite())...), false)
}

// floorsMatrixOptions is the node every store runs the matrix on: the
// table calls its note tool once with the tool-arg marker, then answers.
func floorsMatrixOptions() []arbortest.Option {
	return []arbortest.Option{
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			if scripted.CalledSinceUser(req, "note") {
				return scripted.Text("the table answers")
			}
			return scripted.Calls(scripted.Call{Name: "note", Args: map[string]any{"text": "tool-arg-marker"}})
		}),
	}
}

// runFloorsMatrix runs the matrix on n.
//
// Ordering: the read sweep (every GET route, every caller, in parallel)
// runs first, on the session the markers were written to; nothing it calls
// changes anything. The mutating sweep (POST, PUT, PATCH, DELETE) runs
// after it, each caller on a throwaway session of its own (opened, its
// seats joined, before the first mutating call, so an app's settings
// changed by one caller's settings.put never change another's session),
// the callers one at a time from the least privileged (refused everything
// that matters) to the operator, and each caller's matrixLast routes after
// its others. App-level writes name nothing the sweep reads afterwards (a
// label of the test's own, a config key, a subject no one holds).
func runFloorsMatrix(t *testing.T, n *arbortest.Node, anonymousApp bool) {
	f := newMatrixFixture(t, n, anonymousApp)
	f.checkLedgerReaderAndOperator(t)
	f.checkUpload(t)

	routes := httpapi.Routes()
	f.checkExceptionsNameRoutes(t, routes)

	var rec matrixRecorder
	t.Run("reads", func(t *testing.T) {
		for _, c := range f.callers {
			c := c
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				for _, rt := range routes {
					if rt.Method != http.MethodGet {
						continue
					}
					f.sweep(t, &rec, rt, c, f.sid)
				}
			})
		}
	})

	// one throwaway session per caller, all opened before any write
	throwaway := map[string]string{}
	for _, c := range f.callers {
		throwaway[c.name] = f.openSeated(t)
	}
	t.Run("writes", func(t *testing.T) {
		writes := matrixWriteOrder(routes)
		for _, c := range matrixPrivilegeOrder(f.callers) {
			for _, rt := range writes {
				f.sweep(t, &rec, rt, c, throwaway[c.name])
			}
		}
	})
	rec.dump(t)
	t.Logf("floors matrix: %d (route, method, caller) cells, %d requests", rec.cellCount(), rec.requests())
	f.checkKnownBugs(t, &rec)
	if anonymousApp {
		f.checkFrozenAdmission(t)
	}
}

func newMatrixFixture(t *testing.T, n *arbortest.Node, anonymousApp bool) *matrixFixture {
	t.Helper()
	scopes, err := auth.NewScopeTable(n.App.Cfg.OperatorAudiences, n.App.Cfg.AudienceScopes)
	require.NoError(t, err)
	f := &matrixFixture{n: n, scopes: scopes, anonymousApp: anonymousApp, seats: map[string]map[string]string{}, roots: map[string][]string{}}
	f.app = n.Publish(fstest.MapFS{"app.ts": {Data: []byte(floorsMatrixAppTS)}})
	admit := []domain.Admit{domain.AdmitAudience("player")}
	audiences := []domain.Audience{"player", domain.AudienceService, domain.AudienceEmployee}
	if anonymousApp {
		audiences = append(audiences, domain.AudienceAnonymous)
	}
	n.PutSettings(domain.AppSettings{App: f.app, Roles: map[string][]domain.Admit{"gm": arbortest.AdmitsOf(audiences), "player": admit, "watcher": admit, "uploader": admit},
		AppWideSettings: domain.AppWideSettings{Budget: &domain.BudgetConfig{SessionMicros: 2_000_000}, Caps: []domain.Cap{{Counter: domain.CounterModelCalls, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 1000, Action: domain.CapNotify}}}}}})

	user := func(name, subject, role string, aud domain.Audience) matrixCaller {
		c := n.Identity(subject, aud)
		return matrixCaller{name: name, role: role, id: c.Identity, token: c.Token}
	}
	anon := domain.Anonymous()
	anon.Scopes = append(httpapi.DefaultAnonymousScopes(), scopes.Scopes(anon)...)
	f.callers = []matrixCaller{
		user("operator", "ops", "", domain.AudienceEmployee),
		user("service", "svc", "", domain.AudienceService),
		user("gm", "gwen", "gm", "player"),
		user("player", "ana", "player", "player"),
		user("player2", "bo", "player", "player"),
		user("watcher", "wes", "watcher", "player"),
		user("uploader", "ulla", "uploader", "player"),
		user("outsider", "cy", "", "player"),
		{name: "anonymous", id: anon},
	}

	f.sid = f.openSeated(t)
	f.agents = []string{
		n.Say(f.sid, "table", "hello table", f.caller("player").asArbortest()),
		n.Say(f.sid, "whisperer", "hello whisperer", f.caller("player").asArbortest()),
	}
	seats := f.seats[f.sid]
	n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool {
		text := arbortest.Dump(r)
		for _, seat := range seats {
			if !strings.Contains(text, "whisper-for-"+seat) {
				return false
			}
		}
		return strings.Contains(text, "the table answers")
	})
	f.markers = map[string]string{}
	for m, what := range floorMarkers {
		f.markers[m] = what
	}
	for name, seat := range seats {
		f.markers["whisper-for-"+seat] = name + "'s whisper"
	}
	return f
}

func (f *matrixFixture) caller(name string) matrixCaller {
	for _, c := range f.callers {
		if c.name == name {
			return c
		}
	}
	panic("no caller " + name)
}

func (c matrixCaller) asArbortest() arbortest.Caller {
	return arbortest.Caller{Identity: c.id, Token: c.token}
}

// openSeated opens a session of the app as the gm (the creator takes the
// principal role), seats every other caller with a role in it, and opens its two roots (as the player,
// who reaches both) without posting.
func (f *matrixFixture) openSeated(t *testing.T) string {
	t.Helper()
	gm := f.caller("gm")
	ses := f.n.OpenAs(gm.asArbortest(), f.app, nil).Session
	sid := ses.ID
	f.seats[sid] = map[string]string{}
	p, ok := domain.PresentParticipant(ses, gm.id.Subject)
	require.True(t, ok, "the creator is seated")
	require.Equal(t, "gm", p.Role, "as the principal role")
	f.seats[sid]["gm"] = p.ID
	for _, c := range f.callers {
		if c.role == "" || c.name == "gm" {
			continue
		}
		seat, err := arbortest.CallAs(c.asArbortest().Context(f.n.Ctx), f.n.App.JoinParticipant.Coord, sid, "", f.n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: c.role})
		require.NoError(t, err, "%s joins as %s", c.name, c.role)
		f.seats[sid][c.name] = seat.ID
	}
	ctx := f.caller("player").asArbortest().Context(f.n.Ctx)
	sc, err := f.n.App.Callers.Session(ctx, sid)
	require.NoError(t, err)
	for _, root := range []string{"table", "whisperer"} {
		rt, err := f.n.App.Roots.OpenRoot(ctx, sc, root, domain.ActionPost)
		require.NoError(t, err)
		f.roots[sid] = append(f.roots[sid], rt.Agent.ID)
	}
	return sid
}

// checkLedgerReaderAndOperator: the markers are in the journal (the test is
// about something), and the watcher's grant opens the ledger to it while it
// stays a participant.
func (f *matrixFixture) checkLedgerReaderAndOperator(t *testing.T) {
	t.Helper()
	path := "/v1/apps/" + f.app + "/sessions/" + f.sid + "/ledger?limit=1000"
	code, body := arbortest.HTTPGet(t, f.n, path, f.caller("operator").token)
	require.Equal(t, http.StatusOK, code, body)
	for m, what := range f.markers {
		if m == "definition-marker" || m == "state-marker" {
			continue // the session row's and the agent row's, not the ledger's
		}
		assert.Contains(t, body, m, "the operator reads %s", what)
	}
	w := f.caller("watcher")
	code, body = arbortest.HTTPGet(t, f.n, path, w.token)
	require.Equal(t, http.StatusOK, code, "a role granted ledger.read reads the ledger: %s", body)
	assert.Contains(t, body, "recorded-marker", "the watcher reads the recorded entry")
	assert.Contains(t, body, "tool-arg-marker", "the watcher reads the step")
	c, err := f.n.App.Callers.Session(w.asArbortest().Context(f.n.Ctx), f.sid)
	require.NoError(t, err)
	assert.Equal(t, domain.CallerParticipant, c.Kind, "the watcher is still a participant")
	// and its outbox carries no one else's whisper: a ledger grant does
	// not widen the outbox's audience
	code, body = arbortest.HTTPGet(t, f.n, "/v1/apps/"+f.app+"/sessions/"+f.sid+"/outbox?limit=1000", w.token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "whisper-for-"+f.seats[f.sid]["watcher"])
	for name, seat := range f.seats[f.sid] {
		if name != "watcher" {
			assert.NotContains(t, body, "whisper-for-"+seat, "the watcher's outbox carries %s's whisper", name)
		}
	}
}

func (f *matrixFixture) checkExceptionsNameRoutes(t *testing.T, routes []httpapi.Route) {
	t.Helper()
	names := map[string]bool{}
	for _, rt := range routes {
		names[rt.Name] = true
	}
	for name := range matrixExceptions {
		assert.True(t, names[name], "matrixExceptions names route %q, which no longer exists", name)
	}
	for key := range matrixKnownBugs {
		name, _, _ := strings.Cut(key, " ")
		assert.True(t, names[name], "matrixKnownBugs names route %q, which no longer exists", name)
	}
}

// ---- the sweep ----------------------------------------------------------------------------------

// matrixRequest is one request of a cell: the path with its query, and the
// body for a mutating method.
type matrixRequest struct {
	path, query string
	body        []byte
}

// requests is every request the matrix makes of rt as c on session sid:
// each path parameter by each of its values, with no query, ?follow=true,
// the route's When query set true, and ?session= (what a module route
// resolves its scope by); a mutating method with the body {} and, when
// the route's When names body fields, each of them true.
func (f *matrixFixture) requests(t *testing.T, rt httpapi.Route, c matrixCaller, sid string) []matrixRequest {
	t.Helper()
	pid := f.seats[sid][c.name]
	if pid == "" {
		pid = f.seats[sid]["gm"] // someone else's seat
	}
	subst := map[string][]string{
		"{id}": {sid}, "{agent}": f.agents, "{name}": {"table", "whisperer"}, "{ref}": {"any"}, "{trace_id}": {"0123"}, "{step}": {"1"},
		"{pid}": {pid}, "{app}": {f.app}, "{module}": {"memory"}, "{rest...}": {"session/notes", "session/notes/x", "notes"},
		"{version}": {"1"}, "{revision}": {"1"}, "{label}": {"matrix"}, "{key}": {"matrix.unknown"}, "{subject}": {"nobody"},
		"{view}": {"x"}, "{call_id}": {"c"}, "{mid}": {"nomessage"}, "{tag}": {"x"}, "{kind}": {"overrides"}, "{ingress}": {"latest"}, "{root}": {"table"},
		"{pkg}": {"@arbor%2Fx"}, "{scope}": {"@arbor"}, "{file}": {"x-1.0.0.tgz"}, // the registry (/npm/)
		"{path...}": {"env/matrix_secret", "app/" + f.app + "/matrix_secret/rotate"}, // the secret plane's records
	}
	if sid != f.sid {
		subst["{agent}"] = f.roots[sid] // the throwaway session's own
	}
	queries := []string{"", "?follow=true", "?session=" + sid}
	if w := rt.Access.When; w != nil && w.Query != "" {
		queries = append(queries, "?"+w.Query+"=true")
	}
	bodies := [][]byte{nil}
	if rt.Method != http.MethodGet {
		queries = []string{"", "?session=" + sid}
		bodies = [][]byte{[]byte(`{}`)}
		if w := rt.Access.When; w != nil {
			for _, field := range w.Body {
				bodies = append(bodies, []byte(`{"`+field+`":true}`))
			}
		}
		if rt.Method == http.MethodDelete {
			bodies = [][]byte{nil}
		}
	}
	var out []matrixRequest
	for _, path := range expand(rt.Pattern, subst) {
		require.NotContains(t, path, "{", "route %s has a path parameter the matrix does not fill", rt.Name)
		for _, q := range queries {
			for _, b := range bodies {
				out = append(out, matrixRequest{path: path, query: q, body: b})
			}
		}
	}
	return out
}

// sweep calls every request of rt as c on sid, and checks each status
// against the expectation derived from rt's declaration and each body
// against the floors.
func (f *matrixFixture) sweep(t *testing.T, rec *matrixRecorder, rt httpapi.Route, c matrixCaller, sid string) {
	t.Helper()
	for _, req := range f.requests(t, rt, c, sid) {
		exp := f.expect(t, rt, req, c, sid)
		var code int
		var body string
		switch {
		case rt.Method == http.MethodGet && c.token != "":
			code, body = readFor(t, f.n, req.path+req.query, c.token)
		case rt.Method == http.MethodGet:
			code, body = matrixRead(t, f.n, req.path+req.query)
		default:
			code, body = matrixDo(t, f.n, rt.Method, req.path+req.query, c.token, req.body)
		}
		ok := exp.holds(code)
		if ex, found := matrixExceptions[rt.Name]; found && !ok && exp.outcome != refused && contains(intsToStrings(ex.also), fmt.Sprint(code)) {
			ok, exp.why = true, exp.why+"; excepted: "+ex.reason
		}
		cell := rt.Name + " " + c.name
		rec.add(matrixResult{route: rt.Name, method: rt.Method, caller: c.name, path: req.path + req.query, body: string(req.body),
			want: exp.String(), why: exp.why, got: code, code: errorCode(body), ok: ok})
		if _, known := matrixKnownBugs[cell]; known {
			continue
		}
		assert.True(t, ok, "%s %s%s as %s (body %s): want %s (%s), got %d: %s",
			rt.Method, req.path, req.query, c.name, req.body, exp, exp.why, code, truncateBody(body))
		if !f.readsLedger(t, c, sid) {
			f.assertFloors(t, rt, req, c, body)
		}
	}
}

// assertFloors: nothing in body that only the journal, or another
// participant, holds.
func (f *matrixFixture) assertFloors(t *testing.T, rt httpapi.Route, req matrixRequest, c matrixCaller, body string) {
	t.Helper()
	own := "whisper-for-" + f.seats[f.sid][c.name]
	for m, what := range f.markers {
		if m == own && f.seats[f.sid][c.name] != "" {
			continue
		}
		assert.NotContains(t, body, m, "%s %s%s returns %s to %s", rt.Method, req.path, req.query, what, c.name)
	}
	for _, sf := range spendFields {
		assert.NotContains(t, body, sf, "%s %s%s returns spend (%s) to %s", rt.Method, req.path, req.query, sf, c.name)
	}
}

// readsLedger is whether c reads the journal of sid: domain.Caller.ReadsLedger.
func (f *matrixFixture) readsLedger(t *testing.T, c matrixCaller, sid string) bool {
	t.Helper()
	sc, err := f.n.App.Callers.Session(domain.WithIdentity(f.n.Ctx, c.id), sid)
	if err != nil {
		return false
	}
	return sc.ReadsLedger()
}

// ---- the expectation ----------------------------------------------------------------------------

type matrixOutcome int

const (
	// admitted: the declaration admits the caller; it is never refused
	// (no 401 or 403), whatever the dummy body earns it.
	admitted matrixOutcome = iota
	// refused: the declaration does not admit the caller; the status is
	// exactly the one the edge refuses with.
	refused
	// unresolved: the request fails before the declaration is asked (a
	// session or module that is not there, a module route with no such
	// path): never a refusal.
	unresolved
	// reachRefused: the edge admits the caller (it may do the action
	// somewhere in the session), but not on the agent the path names, or
	// on the session as a whole when it names none (domain.Caller.Reaches,
	// the route-mode rule the use case asks): never a success, and never
	// unauthenticated (the use case refuses, unless the dummy body is
	// refused first).
	reachRefused
)

type matrixExpect struct {
	outcome matrixOutcome
	status  int // refused: the exact status
	why     string
}

func (e matrixExpect) holds(code int) bool {
	switch e.outcome {
	case refused:
		return code == e.status
	case reachRefused:
		return code >= 400 && code < 500 && code != http.StatusUnauthorized
	default:
		return code != 0 && code != http.StatusUnauthorized && code != http.StatusForbidden
	}
}

func (e matrixExpect) String() string {
	switch e.outcome {
	case refused:
		return fmt.Sprintf("refused %d", e.status)
	case unresolved:
		return "unresolved (not 401/403)"
	case reachRefused:
		return "unreached (4xx, not 401)"
	}
	return "admitted (not 401/403)"
}

// expect derives what the edge must answer c's request of rt from rt's
// declaration alone: the variant the request asks for (When), then the
// coarse scope (the scope table's, with the edge's one widening: admin:write
// holds the admin-domain scopes, sessions:read_all holds sessions:read),
// then the class: operators and anyone pass on the scope; a participant
// route needs one of its actions of the caller resolved against the
// session (domain.Caller.May: a role's or the identity's grants, ledger.read
// among a role's); a module route needs the module route's own action of
// the caller resolved at the scope that route needs, or its module's own
// admission (module.Route.Admits: the artifacts owner rule). The edge refuses with
// 403 (auth.forbidden), with one exception decided by the owner: an
// anonymous caller is 401 (auth.unauthenticated) where the route does not
// support anonymous callers, and 403 where it does and a finer check
// refuses (domain.Identity.Refusal).
func (f *matrixFixture) expect(t *testing.T, rt httpapi.Route, req matrixRequest, c matrixCaller, sid string) matrixExpect {
	t.Helper()
	a := matrixDeclared(rt.Access, req.query, req.body)
	if a.Class == httpapi.Public {
		return matrixExpect{outcome: admitted, why: "public"}
	}
	// The one rule (docs/model.md §4 "Anonymous callers"): an anonymous
	// caller is 401 where the route does not support anonymous callers (the
	// anonymous audience's scopes lack the route's, or the app or session
	// the route names is of an app that does not admit the anonymous
	// audience); a refusal anywhere it is supported, and every refusal of a
	// signed-in caller, is 403.
	if !matrixHoldsScope(c.id, a.Scope) {
		status := http.StatusForbidden
		if c.id.IsAnonymous() {
			status = http.StatusUnauthorized
		}
		return matrixExpect{outcome: refused, status: status, why: "lacks scope " + a.Scope}
	}
	// (a module route is judged once it resolves: a route that is not found
	// or lacks its session is answered before the caller is judged)
	if c.id.IsAnonymous() && a.Class != httpapi.Module && matrixNamesApp(req.path) && !f.anonymousApp {
		return matrixExpect{outcome: refused, status: http.StatusUnauthorized, why: "the app does not admit anonymous callers"}
	}
	ctx := domain.WithIdentity(f.n.Ctx, c.id)
	switch a.Class {
	case httpapi.Operators, httpapi.Anyone:
		return matrixExpect{outcome: admitted, why: string(a.Class) + " holding " + a.Scope}
	case httpapi.Participants:
		id := strings.TrimPrefix(req.path, "/v1/apps/"+f.app+"/sessions/")
		id, _, _ = strings.Cut(id, "/")
		sc, err := f.n.App.Callers.Session(ctx, id)
		if err != nil {
			return matrixExpect{outcome: unresolved, why: err.Error()}
		}
		var may []domain.Action
		for _, act := range a.Actions {
			if sc.May(act) {
				may = append(may, act)
			}
		}
		if len(may) == 0 {
			return matrixExpect{outcome: refused, status: http.StatusForbidden, why: fmt.Sprintf("%s may none of %v", sc.Kind, a.Actions)}
		}
		target := f.target(t, req.path, id)
		for _, act := range may {
			if !matrixSessionAction(act) || sc.Reaches(act, target) {
				return matrixExpect{outcome: admitted, why: "may " + string(act)}
			}
		}
		return matrixExpect{outcome: reachRefused, why: fmt.Sprintf("%s may %v, but not on %s", sc.Kind, may, matrixTargetName(target))}
	case httpapi.Module:
		rest := strings.TrimPrefix(req.path, "/v1/apps/"+f.app+"/m/")
		mod, rest, _ := strings.Cut(rest, "/")
		m, ok := f.n.App.Modules.Get(mod)
		if !ok {
			return matrixExpect{outcome: unresolved, why: "no module " + mod}
		}
		mr, _, ok := module.Match(m, rt.Method, "/"+rest)
		if !ok {
			return matrixExpect{outcome: unresolved, why: "no module route " + rt.Method + " /" + rest}
		}
		needs := mr.Needs
		if needs == "" {
			needs = domain.ModuleNeedsApp
		}
		session := ""
		if strings.HasPrefix(req.query, "?session=") {
			session = strings.TrimPrefix(req.query, "?session=")
		}
		acc, err := f.n.App.Callers.Resolve(ctx, usecase.ModuleRequest{App: f.app, Module: mod, Needs: needs, Session: session})
		if err != nil {
			return matrixExpect{outcome: unresolved, why: err.Error()}
		}
		if c.id.IsAnonymous() && !f.anonymousApp {
			return matrixExpect{outcome: refused, status: http.StatusUnauthorized, why: "the app does not admit anonymous callers"}
		}
		if mr.Admits(module.Request{Scope: acc.Scope, Caller: acc.Caller, Declared: acc.Declared}) {
			return matrixExpect{outcome: admitted, why: "may " + mr.Action + " (or the module admits it)"}
		}
		return matrixExpect{outcome: refused, status: http.StatusForbidden, why: fmt.Sprintf("%s may not %s", acc.Caller.Kind, mr.Action)}
	}
	t.Fatalf("route %s: a class the matrix does not know: %q", rt.Name, a.Class)
	return matrixExpect{}
}

// matrixNamesApp is whether the route's path names an app or a session
// (so the edge resolves the caller against its app).
func matrixNamesApp(path string) bool {
	return strings.Contains(path, "/v1/apps/") || strings.Contains(path, "/v1/admin/sessions/")
}

// target is the agent the path names (by id, or a root by name), or the
// session as a whole (the zero Agent) when it names none.
func (f *matrixFixture) target(t *testing.T, path, sid string) domain.Agent {
	t.Helper()
	parts := strings.Split(strings.TrimPrefix(path, "/v1/apps/"+f.app+"/sessions/"+sid), "/")
	id := ""
	for i := 0; i+1 < len(parts); i++ {
		switch parts[i] {
		case "agents":
			id = parts[i+1]
		case "roots":
			if j := index([]string{"table", "whisperer"}, parts[i+1]); j >= 0 {
				id = f.roots[sid][j]
			}
		}
	}
	if id == "" {
		return domain.Agent{}
	}
	a, err := f.n.App.Stores.Coord.GetAgent(f.n.Ctx, id)
	if err != nil {
		return domain.AgentByID(id)
	}
	return a
}

func matrixTargetName(a domain.Agent) string {
	if a.ID == "" {
		return "the session as a whole"
	}
	return "agent " + a.ID
}

// matrixSessionAction is one of the session's own actions, the ones the
// route-mode rule (Reaches) judges per agent; a module's or the kernel's
// granted ones (ledger.read) are the role's grants alone.
func matrixSessionAction(a domain.Action) bool {
	switch a {
	case domain.ActionRead, domain.ActionPost, domain.ActionTail, domain.ActionTerminate, domain.ActionGrant:
		return true
	}
	return false
}

func intsToStrings(xs []int) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = fmt.Sprint(x)
	}
	return out
}

// matrixDeclared is the declaration that applies to a request (the
// route's, or its When variant's when the request sets the query
// parameter or a body field true).
func matrixDeclared(a httpapi.Access, query string, body []byte) httpapi.Access {
	if a.When == nil {
		return a
	}
	if a.When.Query != "" && strings.Contains(query, a.When.Query+"=true") {
		return a.When.Then
	}
	var fields map[string]json.RawMessage
	if len(a.When.Body) > 0 && json.Unmarshal(body, &fields) == nil {
		for _, f := range a.When.Body {
			if string(fields[f]) == "true" {
				return a.When.Then
			}
		}
	}
	return a
}

// matrixHoldsScope is "the scope, or the scope that holds it": admin:write
// holds every admin-domain scope (identities:write among them), sessions:read_all holds sessions:read
// (CLAUDE.md "Validation & auth", httpapi's one widening).
func matrixHoldsScope(id domain.Identity, scope string) bool {
	if id.HasScope(scope) {
		return true
	}
	switch scope {
	case domain.ScopeAdminRead, domain.ScopeBundlesPublish, domain.ScopeSettingsWrite, domain.ScopeIdentitiesWrite:
		return id.HasScope(domain.ScopeAdminWrite)
	case domain.ScopeSessionsRead:
		return id.HasScope(domain.ScopeSessionsReadAll)
	}
	return false
}

// ---- ordering -----------------------------------------------------------------------------------

// matrixWriteOrder is every mutating route, matrixLast's at the end in
// their order.
func matrixWriteOrder(routes []httpapi.Route) []httpapi.Route {
	var out, last []httpapi.Route
	for _, rt := range routes {
		if rt.Method == http.MethodGet {
			continue
		}
		if contains(matrixLast, rt.Name) {
			last = append(last, rt)
			continue
		}
		out = append(out, rt)
	}
	sort.SliceStable(last, func(i, j int) bool { return index(matrixLast, last[i].Name) < index(matrixLast, last[j].Name) })
	return append(out, last...)
}

// matrixPrivilegeOrder is the callers from the least privileged to the
// most: what a refused caller tries changes nothing, so the callers whose
// writes land run last.
func matrixPrivilegeOrder(callers []matrixCaller) []matrixCaller {
	rank := map[string]int{"anonymous": 0, "outsider": 1, "watcher": 2, "uploader": 2, "player2": 3, "player": 4, "gm": 5, "service": 6, "operator": 7}
	out := append([]matrixCaller(nil), callers...)
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].name] < rank[out[j].name] })
	return out
}

func contains(xs []string, x string) bool { return index(xs, x) >= 0 }

func index(xs []string, x string) int {
	for i, v := range xs {
		if v == x {
			return i
		}
	}
	return -1
}

// ---- the record ---------------------------------------------------------------------------------

type matrixResult struct {
	route, method, caller, path, body string
	want, why                         string
	got                               int
	code                              string
	ok                                bool
}

type matrixRecorder struct {
	rows []matrixResult
}

// matrixRecMu guards every matrixRecorder: the read sweep's callers run in
// parallel.
var matrixRecMu sync.Mutex

func (r *matrixRecorder) add(res matrixResult) {
	matrixRecMu.Lock()
	defer matrixRecMu.Unlock()
	r.rows = append(r.rows, res)
}

func (r *matrixRecorder) requests() int {
	matrixRecMu.Lock()
	defer matrixRecMu.Unlock()
	return len(r.rows)
}

func (r *matrixRecorder) cellCount() int {
	matrixRecMu.Lock()
	defer matrixRecMu.Unlock()
	cells := map[string]bool{}
	for _, row := range r.rows {
		cells[row.method+" "+row.route+" "+row.caller] = true
	}
	return len(cells)
}

// dump writes every row to $ARBOR_FLOORS_MATRIX_DUMP when it is set: the
// whole matrix, for reading after the fact.
func (r *matrixRecorder) dump(t *testing.T) {
	path := os.Getenv("ARBOR_FLOORS_MATRIX_DUMP")
	if path == "" {
		return
	}
	matrixRecMu.Lock()
	defer matrixRecMu.Unlock()
	var b strings.Builder
	for _, row := range r.rows {
		mark := "ok "
		if !row.ok {
			mark = "BAD"
		}
		fmt.Fprintf(&b, "%s %-6s %-22s %-9s %-60s body=%-18s want=%-28s got=%d %-24s why=%s\n",
			mark, row.method, row.route, row.caller, row.path, row.body, row.want, row.got, row.code, row.why)
	}
	require.NoError(t, os.WriteFile(path+"."+strings.ReplaceAll(t.Name(), "/", "_"), []byte(b.String()), 0o644))
}

// checkKnownBugs: every known bug still contradicts the declaration.
func (f *matrixFixture) checkKnownBugs(t *testing.T, r *matrixRecorder) {
	t.Helper()
	matrixRecMu.Lock()
	defer matrixRecMu.Unlock()
	for cell, bug := range matrixKnownBugs {
		still := false
		for _, row := range r.rows {
			if row.route+" "+row.caller == cell && !row.ok {
				still = true
			}
		}
		assert.True(t, still, "known bug %q (%s) no longer reproduces: remove it from matrixKnownBugs", cell, bug)
	}
}

// ---- HTTP -----------------------------------------------------------------------------------------

// matrixRead is readFor with no Authorization header at all: the
// anonymous caller (readFor always sends a bearer).
func matrixRead(t *testing.T, n *arbortest.Node, path string) (int, string) {
	t.Helper()
	// Ten seconds is a hang guard, not a budget: a loaded machine made a
	// capability sheet take longer than the 700 ms this once allowed (CI,
	// 2026-11-09), and a read's status is what the matrix judges.
	ctx, cancel := context.WithTimeout(n.Ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.URL()+path, nil)
	require.NoError(t, err)
	res, err := n.Server().Client().Do(req)
	if err != nil {
		return 0, ""
	}
	defer res.Body.Close()
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		// a stream's body never ends: the status is the answer
		return res.StatusCode, ""
	}
	var b strings.Builder
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		b.WriteString(sc.Text())
		b.WriteByte('\n')
	}
	return res.StatusCode, b.String()
}

// matrixDo calls a mutating route as token ("" for no Authorization
// header) with body.
func matrixDo(t *testing.T, n *arbortest.Node, method, path, token string, body []byte) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(n.Ctx, 10*time.Second)
	defer cancel()
	var rd *strings.Reader
	if body != nil {
		rd = strings.NewReader(string(body))
	} else {
		rd = strings.NewReader("")
	}
	req, err := http.NewRequestWithContext(ctx, method, n.URL()+path, rd)
	require.NoError(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := n.Server().Client().Do(req)
	require.NoError(t, err, "%s %s", method, path)
	defer res.Body.Close()
	var b strings.Builder
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		b.WriteString(sc.Text())
		b.WriteByte('\n')
	}
	return res.StatusCode, b.String()
}

// errorCode is the envelope's code in body, "" for none.
func errorCode(body string) string {
	var env struct {
		Code string `json:"code"`
	}
	if json.Unmarshal([]byte(body), &env) != nil {
		return ""
	}
	return env.Code
}

func truncateBody(s string) string {
	if len(s) > 400 {
		return s[:400] + "…"
	}
	return s
}

// checkUpload: uploading is its own grant (docs/2026-10-04-design-access.md): the
// uploader's role is granted session.upload and uploads; a player, who
// posts, is refused 403 with a reason that names the grant; operators and
// services upload as ever.
func (f *matrixFixture) checkUpload(t *testing.T) {
	t.Helper()
	path := "/v1/apps/" + f.app + "/sessions/" + f.sid + "/artifacts"
	for _, name := range []string{"uploader", "operator", "service"} {
		got := arbortest.HTTPPost(t, f.n, path, `{"a":1}`, f.caller(name).token)
		assert.Equal(t, http.StatusCreated, got.Code, "%s uploads: %s", name, got.Body)
	}
	for _, name := range []string{"player", "gm", "watcher"} {
		got := arbortest.HTTPPost(t, f.n, path, `{"a":1}`, f.caller(name).token)
		assert.Equal(t, http.StatusForbidden, got.Code, "%s was not granted session.upload: %s", name, got.Body)
		assert.Contains(t, got.Body, "session.upload", "the refusal names the missing grant")
	}
}

// checkFrozenAdmission: settings are frozen by app version (docs/model.md
// §4.1). The app publishes settings that no longer admit anonymous callers:
// the session opened while it did still answers its anonymous caller by
// grant (403, never 401), a route that names only the app (opening a
// session) is refused 401, and a session opened afterwards is unsupported
// for them (401). It changes the app's settings, so it runs last.
func (f *matrixFixture) checkFrozenAdmission(t *testing.T) {
	t.Helper()
	svc := arbortest.Caller{Identity: arbortest.Service}.Context(f.n.Ctx)
	settings, err := f.n.App.GetAppSettings.Do(svc, f.app)
	require.NoError(t, err)
	dropped := 0
	for role, admits := range settings.Roles {
		var kept []domain.Admit
		for _, a := range admits {
			if a.Audience == domain.AudienceAnonymous {
				dropped++
				continue
			}
			kept = append(kept, a)
		}
		settings.Roles[role] = kept
	}
	require.Positive(t, dropped, "the fixture's app admitted anonymous callers")
	f.n.PutSettings(settings)

	anon := f.caller("anonymous").id
	anonCtx := domain.WithIdentity(f.n.Ctx, anon)
	before := "/v1/apps/" + f.app + "/sessions/" + f.sid
	code, body := matrixRead(t, f.n, before)
	assert.Equal(t, http.StatusForbidden, code, "the session opened while the app admitted anonymous callers still refuses one by grant: %s", body)
	_, err = f.n.App.CreateSession.Do(anonCtx, usecase.CreateSessionCmd{App: f.app})
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "a new session is refused 401: %v", err)
	after, err := f.n.App.CreateSession.Do(arbortest.Caller{Identity: arbortest.Service}.Context(f.n.Ctx), usecase.CreateSessionCmd{App: f.app})
	require.NoError(t, err)
	code, body = matrixRead(t, f.n, "/v1/apps/"+f.app+"/sessions/"+after.Session.ID)
	assert.Equal(t, http.StatusUnauthorized, code, "a session opened without the admission does not support them: %s", body)
}
