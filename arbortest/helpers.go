package arbortest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/usecase"
)

// The helpers the core's own end-to-end tests share across their packages
// (the root's and tests/...): calling a session use case as the edge
// would, the node over HTTP, reading a ledger, and the fixture apps more
// than one package publishes.

// CallAs resolves the identity in ctx against session sid, delegated for
// the participant asP names ("" for none: the identity in ctx is a
// service's, and it acts for that participant, domain.Delegated), as the
// edge would, then calls do. coord is any value holding the node's whole
// kernel store (often a use case's narrowed Coord field).
func CallAs[Q, R any](ctx context.Context, coord any, sid, asP string, do func(context.Context, domain.Caller, Q) (R, error), q Q) (R, error) {
	ctx, err := delegatedFor(ctx, asStore(coord), sid, asP)
	if err != nil {
		var zero R
		return zero, err
	}
	c, err := usecase.Callers{Coord: asStore(coord)}.Session(ctx, sid)
	if err != nil {
		var zero R
		return zero, err
	}
	return do(ctx, c, q)
}

// Call0 is CallAs for a use case that takes no query and no delegation.
func Call0[R any](ctx context.Context, coord any, sid string, do func(context.Context, domain.Caller) (R, error)) (R, error) {
	c, err := usecase.Callers{Coord: asStore(coord)}.Session(ctx, sid)
	if err != nil {
		var zero R
		return zero, err
	}
	return do(ctx, c)
}

// Holds is id at session s judged on the session's grants alone (its
// scopes dropped): what the session grants it.
func Holds(s domain.Session, id domain.Identity) domain.Caller {
	return domain.SessionCaller(domain.Identity{Subject: id.Subject, Audience: id.Audience}, s)
}

// delegatedFor is ctx with its identity delegated for participant pid of
// session sid (ctx unchanged for ""): what the delegation authenticator
// builds for a service naming the participant's subject.
func delegatedFor(ctx context.Context, coord domain.CoordinationStore, sid, pid string) (context.Context, error) {
	if pid == "" {
		return ctx, nil
	}
	s, err := coord.GetSession(ctx, sid)
	if err != nil {
		return ctx, err
	}
	p, ok := domain.FindParticipant(s, pid)
	if !ok || !p.Present() {
		return ctx, domain.NotFound("participant", pid)
	}
	return domain.WithIdentity(ctx, domain.Delegated(domain.Identity{Subject: p.Subject, Audience: p.Audience}, domain.IdentityFrom(ctx))), nil
}

// asStore is the store under coord: a test hands these helpers whatever
// store value it has at hand, and the store underneath is the whole store.
func asStore(coord any) domain.CoordinationStore { return coord.(domain.CoordinationStore) }

// OpsCaller is the platform's service as the edge resolves it, for a use
// case that takes the caller and is not about who it is.
var OpsCaller = domain.Caller{Identity: Service, Kind: domain.CallerService}

// ServiceCaller is the harness's service identity as a test's caller.
var ServiceCaller = Caller{Identity: Service}

// SessionCaller resolves the identity in ctx (the harness's service when
// it carries none) against session sid, as the edge does; a session that
// does not exist gives the caller's own, as the edge's App("") does.
func SessionCaller(ctx context.Context, a *arbor.App, sid string) (context.Context, domain.Caller, error) {
	if domain.IdentityFrom(ctx).IsAnonymous() {
		ctx = domain.WithIdentity(ctx, Service)
	}
	c, err := usecase.Callers{Coord: a.Stores.Coord}.Session(ctx, sid)
	if domain.HasCode(err, "not_found.session") {
		return ctx, domain.AppCaller(domain.IdentityFrom(ctx), ""), nil
	}
	return ctx, c, err
}

// ArchiveAs archives sid as the caller ctx carries.
func ArchiveAs(ctx context.Context, a *arbor.App, sid string) (usecase.ArchiveSessionResult, error) {
	ctx, c, err := SessionCaller(ctx, a, sid)
	if err != nil {
		return usecase.ArchiveSessionResult{}, err
	}
	return a.ArchiveSession.Do(ctx, c, sid)
}

// PurgeAs purges sid as the caller ctx carries.
func PurgeAs(ctx context.Context, a *arbor.App, sid string) (usecase.PurgeSessionResult, error) {
	ctx, c, err := SessionCaller(ctx, a, sid)
	if err != nil {
		return usecase.PurgeSessionResult{}, err
	}
	return a.PurgeSession.Do(ctx, c, sid)
}

// ArchiveFileAs is sid's archive file to head, as the caller ctx carries.
func ArchiveFileAs(ctx context.Context, a *arbor.App, sid string, head int64) (domain.SessionArchive, []byte, error) {
	ctx, c, err := SessionCaller(ctx, a, sid)
	if err != nil {
		return domain.SessionArchive{}, nil, err
	}
	return a.ArchiveFile.Do(ctx, c, sid, head)
}

// ReadOutboundAs is sid's outbound deliveries, as the caller ctx carries.
func ReadOutboundAs(ctx context.Context, a *arbor.App, sid string) (usecase.ReadOutboundResult, error) {
	ctx, c, err := SessionCaller(ctx, a, sid)
	if err != nil {
		return usecase.ReadOutboundResult{}, err
	}
	return a.ReadOutbound.Do(ctx, c)
}

// UnparkAs unparks an actor of sid as the caller ctx carries.
func UnparkAs(ctx context.Context, a *arbor.App, sid string, cmd usecase.UnparkAgentCmd) (usecase.UnparkAgentResult, error) {
	ctx, c, err := SessionCaller(ctx, a, sid)
	if err != nil {
		return usecase.UnparkAgentResult{}, err
	}
	return a.UnparkAgent.Do(ctx, c, cmd)
}

// SetCapsAs sets an actor's caps in sid as the caller ctx carries.
func SetCapsAs(ctx context.Context, a *arbor.App, sid string, cmd usecase.SetCapsCmd) (usecase.SetCapsResult, error) {
	ctx, c, err := SessionCaller(ctx, a, sid)
	if err != nil {
		return usecase.SetCapsResult{}, err
	}
	return a.SetCaps.Do(ctx, c, cmd)
}

// CloseAndWait terminates sid as as and waits for it to close.
func CloseAndWait(t testing.TB, n *Node, sid string, as Caller) {
	t.Helper()
	if _, err := Call0(as.Context(n.Ctx), n.App.TerminateSession.Coord, sid, n.App.TerminateSession.Do); err != nil {
		t.Fatalf("terminate %s: %v", sid, err)
	}
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return r.Session.Status == domain.SessionClosed })
}

// BootApp builds a node from cfg (no harness around it), closed when the
// test ends. opts are arbor.New's options.
func BootApp(t testing.TB, cfg arbor.Config, opts ...arbor.Option) *arbor.App {
	t.Helper()
	if cfg.SDK == "" {
		cfg.SDK = buildtest.SDK(t) // as New: never the checkout's (CLAUDE.md "Test inputs")
	}
	a, err := arbor.New(context.Background(), cfg, opts...)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	t.Cleanup(func() { _ = a.Stores.Close(context.Background()) })
	return a
}

// AdmitsOf admits each audience.
func AdmitsOf(audiences []domain.Audience) []domain.Admit {
	out := make([]domain.Admit, 0, len(audiences))
	for _, a := range audiences {
		out = append(out, domain.AdmitAudience(a))
	}
	return out
}

// HTTPGet is a GET of path on n as token, its status and body (an SSE
// route's lines up to its end).
func HTTPGet(t testing.TB, n *Node, path, token string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(n.Ctx, http.MethodGet, n.URL()+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := n.Server().Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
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

// Posted is a POST's status and body.
type Posted struct {
	Code int
	Body string
}

// HTTPPost is a POST of the JSON body to path on n as token.
func HTTPPost(t testing.TB, n *Node, path, body, token string) Posted {
	t.Helper()
	req, err := http.NewRequestWithContext(n.Ctx, http.MethodPost, n.URL()+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := n.Server().Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(res.Body)
	return Posted{Code: res.StatusCode, Body: b.String()}
}

// HTTP calls n over HTTP as token ("" for none) with a JSON body (nil for
// none) and headers in pairs; it returns the status and the body.
func HTTP(t testing.TB, n *Node, method, path, token string, body any, headers ...string) (int, []byte) {
	t.Helper()
	var rd io.Reader = http.NoBody
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := n.Server().Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, out
}

// JSONMap decodes raw into a map (the test fails on anything else).
func JSONMap(t testing.TB, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return out
}

// AgentOf is the agent id in the read (the test fails without it).
func AgentOf(t testing.TB, r usecase.ReadLedgerResult, id string) domain.Agent {
	t.Helper()
	for _, a := range r.Agents {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("no agent %s in the read:\n%s", id, Dump(r))
	return domain.Agent{}
}

// HasOutboxKind says whether agent sent an outbox entry of kind.
func HasOutboxKind(r usecase.ReadLedgerResult, agent, kind string) bool {
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.Kind == kind && e.FromAgent == agent {
			return true
		}
	}
	return false
}

// CompareRows is a compare's rows as indented JSON, for a failure message.
func CompareRows(c usecase.CompareResult) string {
	b, _ := json.MarshalIndent(c.Rows, "", " ")
	return strings.TrimSpace(string(b))
}

// LatestOf is the revision app's latest label names.
func LatestOf(t testing.TB, n *Node, app string) int {
	t.Helper()
	l, err := n.App.Stores.Catalog.GetLabel(n.Ctx, app, catalog.LabelLatest)
	if err != nil {
		t.Fatal(err)
	}
	return l.Revision
}

// SuccessorOf waits for the session to close and its successor to open.
func SuccessorOf(t testing.TB, n *Node, sid string) domain.Session {
	t.Helper()
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return r.Session.Status == domain.SessionClosed && r.Session.Successor != ""
	})
	n.WaitAtRest(sid)
	return n.Ledger(r.Session.Successor).Session
}

// WaitRun waits for the quality run id to settle (a hang guard fails it).
func WaitRun(t testing.TB, n *Node, id string) {
	t.Helper()
	select {
	case <-n.App.Quality.Settled(id):
	case <-time.After(20 * time.Second):
		t.Fatalf("run %s did not settle", id)
	}
}

// ReplaysOf is the replays a quality run left, of any status.
func ReplaysOf(t testing.TB, n *Node, run string) []domain.Session {
	t.Helper()
	var out []domain.Session
	for _, st := range []domain.SessionStatus{"", domain.SessionArchived} {
		got, err := n.App.Stores.Coord.FindSessions(n.Ctx, domain.SessionFilter{Kind: domain.SessionKindAny, Status: st, Labels: map[string]string{"quality.run": run}})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, got...)
	}
	return out
}

// CountingApp is the counter module's fixture app (module/moduletest's
// Counter, declared by a bundle): its tool called by a scripted agent,
// its method by a plain actor, its routes granted by role.
const CountingApp = `import { actor, agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'Count when asked.' }).wake('chat').participants(['gm', 'player', 'watcher']);

const tally = actor('tally').wake('chat').receive(async (ctx, batch) => {
  for (const m of batch) {
    if (m.type !== 'user_msg') continue;
    const r = await ctx.use('counter').call('add', { by: 10 });
    ctx.emit('reply', { text: 'tally ' + JSON.stringify(r) });
  }
});

export default bundle({
  app: 'counting',
  roots: [table, tally],
  session: { roles: {
    gm: { max: 1, principal: true, may: ['counter.*'] },
    player: { max: 4, may: ['counter.read'] },
    watcher: { max: 4 },
  }, exposed: [table, tally] },
  uses: { counter: { start: 1 } },
});
`

// PublishCounting publishes CountingApp on n with its roles' settings.
func PublishCounting(t testing.TB, n *Node) string {
	t.Helper()
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(CountingApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}, "player": []domain.Admit{domain.AdmitAudience("player")}, "watcher": []domain.Admit{domain.AdmitAudience("player")}}})
	return app
}

// Counting is a node with the counter module, in development mode or not,
// whose agents call counter_add once per user message.
func Counting(t testing.TB, counter *moduletest.Counter, dev bool) *Node {
	t.Helper()
	return New(t,
		WithConfig(func(c *arbor.Config) { c.Dev = dev }),
		WithArborOptions(arbor.WithModule(counter)),
		WithResponder(func(req model.Request) scripted.Reply {
			if scripted.CalledSinceUser(req, "counter_add") {
				return scripted.Text("counted")
			}
			return scripted.Calls(scripted.Call{Name: "counter_add", Args: map[string]any{"by": 2}})
		}))
}

// KeeperApp keeps notes and artifacts at three reaches: the session, the
// partition (the campaign) and the app.
const KeeperApp = `import { agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'Keep things.' }).wake('chat');

export default bundle({
  app: 'keeper',
  roots: [table],
  session: { partition: 'campaign', exposed: [table] },
  inputs: { campaign: { type: 'string' } },
  uses: {
    memory: { scopes: ['session/all', 'partition/all', 'app/all'] },
    artifacts: { kinds: { scene: {}, lore: { across: 'partition' }, rules: { across: 'app' } } },
  },
});
`

// AnyUserTextContains reports whether any user message of the request
// contains sub. A scripted responder that must know what was asked, or that
// a report arrived, reads it off the whole request with this, never off the
// newest user message (scripted.LastUserText): what another actor sends an
// agent (a child's report, a peer's message, a wake) reaches its model as a
// user message, and may land between two calls of one turn (docs/flakes.md,
// "A scripted model that reads the newest message").
func AnyUserTextContains(req model.Request, sub string) bool {
	for _, it := range req.Items {
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser && strings.Contains(it.Text(), sub) {
			return true
		}
	}
	return false
}

// Start is the end-to-end tests' clock at boot when they boot on a real
// ephemeral store (miniredis follows the clock from there).
var Start = time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)

// WaitLedgerAdvancing is WaitLedger for a test whose actor crashes and is
// retried: a crashed turn's retry waits its backoff (K-40). Between reads it
// moves the injected clock to the actor's not-before, which the store's own
// facts give (domain.OpenTurnNotBefore of its newest step's commit time and
// its failed turns), and no further: never past a pending timer of the
// session (an unprocessed message due later), where it stops for the node to
// take it and then goes on; never when the turn is not open or the
// not-before is not after now. It has WaitLedger's hang guard and failure.
func (n *Node) WaitLedgerAdvancing(sessionID, agent string, pred func(usecase.ReadLedgerResult) bool) usecase.ReadLedgerResult {
	n.T.Helper()
	why := "waiting on the ledger of " + sessionID
	return n.waitFor(sessionID, func(w *ledgerWatch) (usecase.ReadLedgerResult, bool, string, func()) {
		r, fresh := w.read()
		return r, fresh && pred(r), why, func() {
			n.advanceToNotBefore(func() (usecase.ReadLedgerResult, bool) { return w.readFull(), true }, agent)
			n.Kick()
		}
	})
}

// advanceToNotBefore moves the clock to the not-before of agent's open turn
// (or the earliest pending timer of the session, if sooner) when that is
// after now and this node holds no live lease on agent. ledger is read only
// when the clock is to move.
func (n *Node) advanceToNotBefore(ledger func() (usecase.ReadLedgerResult, bool), agent string) {
	a, err := n.App.Stores.Coord.GetAgent(n.Ctx, agent)
	if err != nil || (a.LeaseHolder == n.App.Cfg.NodeID && a.LeaseLive(n.Clock.Now())) {
		// This node's live lease is a turn in flight (a crash releases
		// it; a turn that waits its backoff holds none): its steps set
		// not-befores too, and a jump past the lease's margin lapses it at
		// the next renewal, which no running node's clock can do. Another
		// holder's lease (a node the test stopped) may still be jumped past.
		return
	}
	var newest *domain.TurnStep
	for e := a.Epoch; e >= 1 && newest == nil; e-- {
		st, err := n.App.Stores.Coord.LoadSteps(n.Ctx, agent, e)
		if err != nil {
			return
		}
		if len(st) > 0 {
			newest = &st[len(st)-1]
		}
	}
	if newest == nil || newest.Final {
		return
	}
	to := domain.OpenTurnNotBefore(newest.CommittedAt, a.FailedTurns)
	now := n.Clock.Now()
	if !to.After(now) {
		return
	}
	l, ok := ledger()
	if !ok {
		return
	}
	processed := map[int64]bool{}
	for _, e := range l.Entries {
		if e.Entry == "processed" {
			processed[e.Seq] = true
		}
	}
	for _, e := range l.Entries {
		if e.Entry == "message" && e.DeliverAt != nil && !processed[e.Seq] && e.DeliverAt.After(now) && e.DeliverAt.Before(to) {
			to = *e.DeliverAt
		}
	}
	n.Clock.Advance(to.Sub(now))
}

// WhileAdvancing runs fn while a goroutine, on a ticker as WaitLedger's, moves
// the clock to the not-before of every open turn that waits its backoff in
// any session of the node (K-40), by the same terms as WaitLedgerAdvancing.
// For a test whose fn blocks on a run that crashes and retries (a quality
// run, a CLI call).
func (n *Node) WhileAdvancing(fn func()) {
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			sessions, err := n.App.Stores.Coord.FindSessions(n.Ctx, domain.SessionFilter{Kind: domain.SessionKindAny})
			if err != nil {
				continue
			}
			for _, sess := range sessions {
				agents, err := n.App.Stores.Coord.ListAgents(n.Ctx, sess.ID)
				if err != nil {
					continue
				}
				sid := sess.ID
				for _, a := range agents {
					n.advanceToNotBefore(func() (usecase.ReadLedgerResult, bool) {
						r, err := n.ledgerOf(n.Ctx, sid)
						return r, err == nil
					}, a.ID)
				}
			}
			n.Kick()
		}
	}()
	defer func() {
		close(stop)
		<-done
	}()
	fn()
}

// ConsistencyExceptions is the table of findings a test sweep accepts
// (SweepConsistency): the test's name and the finding's What, joined by "|",
// each with the reason the finding is not a defect. It starts empty and a
// row is added only with its reason: a finding the sweep reports is a
// defect until this table says why it is not.
func ConsistencyExceptions() map[string]string { return map[string]string{} }

// SweepConsistency runs the node's consistency checker to its end over every
// closed and archived session, as the operator's `arbor admin check run`
// does, and fails t on any finding of severity error that
// ConsistencyExceptions does not name. It returns every finding it saw, and
// the sessions it skipped (live ones: close a session first to have it
// checked).
func SweepConsistency(t testing.TB, n *Node) ([]domain.CheckFinding, []domain.CheckSkipped) {
	t.Helper()
	var found []domain.CheckFinding
	var skipped []domain.CheckSkipped
	after := ""
	for i := 0; ; i++ {
		if i > 1000 {
			t.Fatalf("the consistency sweep did not end")
		}
		got, err := n.App.CheckConsistency.Do(n.service(), usecase.CheckCmd{After: after})
		if err != nil {
			t.Fatalf("the consistency sweep: %v", err)
		}
		found, skipped = append(found, got.Findings...), append(skipped, got.Skipped...)
		if got.Next == "" {
			break
		}
		after = got.Next
	}
	exceptions := ConsistencyExceptions()
	for _, f := range found {
		if f.Severity == domain.CheckSeverityError && exceptions[t.Name()+"|"+f.What] == "" {
			t.Errorf("consistency: %s %s of session %s %s: %s", f.Severity, f.What, f.Session, f.Actor, f.Detail)
		}
	}
	return found, skipped
}
