package arbor_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/connections/fakemcp"
	"github.com/loaapp/arbor/module/connections/fakeprovider"
	"github.com/loaapp/arbor/usecase"
)

// The connections at the egress and the hold, end to end
// (docs/2026-11-10-design-connections.md §9 N3), on the in-memory stores and on
// SQLite: a node whose connections module reaches the in-process fake
// OAuth provider (an oauth2 recipe, fakejira, for arbor:http) and the
// in-process fake MCP server with its authorization server (an mcp recipe,
// fakemcp, discovered and registered on first use), a tools file naming
// the MCP server by its URL only (bound by the recipe), an arbor:http
// downstream that answers whom the bearer belongs to.

const n3App = `import { actor, agent, bundle, isMessage } from '@arbor/sdk';
import { endpoint, isHttpError } from 'arbor:http';

const jira = endpoint('jira');
const either = endpoint('either');

// each participant's own worker, acting for them
const worker = agent('worker', { instructions: 'You are one person worker.' })
  .instance('participant').principal('opener').participants(['user'])
  .tools('work.*')
  .tool({ name: 'jira_me', description: 'Who am I at Jira.', params: { type: 'object' as const },
    handler: async () => { const r = await jira.get('/me'); return { status: r.status, me: r.json ?? null }; } })
  .tool({ name: 'either_me', description: 'Who am I at Jira, or the app.', params: { type: 'object' as const },
    handler: async () => { const r = await either.get('/me'); return { status: r.status, me: r.json ?? null }; } });

// the shared desk, acting for the app
const desk = actor('desk', { state: {} }).participants(['user']).receive(async (ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    const text = String((m.body as { text?: unknown }).text ?? '');
    if (text === 'probe') {
      try {
        await jira.get('/me');
        ctx.emit('reply', { text: 'probe: sent' }, { for: 'everyone' });
      } catch (e) {
        ctx.emit('reply', { text: 'probe: ' + (isHttpError(e) ? e.code + ' ' + e.reason : String(e)) }, { for: 'everyone' });
      }
    } else if (text === 'nightly') {
      ctx.send('worker[p1]', 'user_msg', { text: 'nightly: who am I at work' });
    }
  }
});

export default bundle({ app: 'conn3', roots: [desk, worker],
  session: { roles: { user: { max: 4, principal: true } }, partition: { by: 'tenant', mode: 'one', from: 'identity.partition' }, exposed: [desk, worker] },
  inputs: { tenant: 'string' },
  peers: [{ from: desk, to: worker }],
  uses: { connections: {
    work: { provider: 'fakemcp' },
    jira: { provider: 'fakejira', scopes: ['read:jira-work'] },
    either: { provider: 'fakejira', scopes: ['read:jira-work'], as: ['participant', 'app'] },
  } },
  http: {
    jira: { url: 'https://api.fakejira.invalid', auth: { connection: 'jira' } },
    either: { url: 'https://api.fakejira.invalid', auth: { connection: 'either' } },
  },
  schedules: { nightly: { text: 'nightly', root: desk } },
});
`

const n3ClientSecret = "fake-CLIENT-secret-n3"

// hostMux routes a request to the RoundTripper of its host.
type hostMux map[string]http.RoundTripper

func (m hostMux) RoundTrip(r *http.Request) (*http.Response, error) {
	if rt, ok := m[r.URL.Host]; ok {
		return rt.RoundTrip(r)
	}
	return nil, &url.Error{Op: r.Method, URL: r.URL.String(), Err: io.ErrUnexpectedEOF}
}

// jiraAPI is the downstream an arbor:http endpoint reaches: whom a live
// bearer of the fake provider belongs to, 401 otherwise.
type jiraAPI struct {
	fake *fakeprovider.Provider
	// refuse makes it refuse every bearer, as a downstream that revoked
	// them would
	refuse *atomic.Bool
}

func (j jiraAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !j.fake.Live(tok) || j.refuse.Load() {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"invalid_token"}`)
		return w.Result(), nil
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"subject": j.fake.SubjectOf(tok)})
	return w.Result(), nil
}

type n3E2E struct {
	n    *arbortest.Node
	api  jiraAPI
	fp   *fakeprovider.Provider
	fm   *fakemcp.Fake
	app  string
	sid  string
	ctlr *connE2E // the N2 helpers' route calls and callbacks
}

// n3Responder is the workers' model: a message asks a tool, its result
// is the reply.
func n3Responder(req model.Request) scripted.Reply {
	if !strings.Contains(req.Instructions, "one person worker") {
		return scripted.Text("ok")
	}
	u := scripted.LastUserText(req)
	tool := ""
	switch {
	case strings.Contains(u, "at work") && !scripted.Offers(req, "work.whoami"):
		tool = "work.connect"
	case strings.Contains(u, "at work"):
		tool = "work.whoami"
	case strings.Contains(u, "at jira"):
		tool = "jira_me"
	case strings.Contains(u, "either"):
		tool = "either_me"
	}
	if tool != "" && !scripted.CalledSinceUser(req, tool) {
		return scripted.Calls(scripted.Call{Name: tool, Args: map[string]any{}})
	}
	return scripted.Text("answer: " + scripted.LastOutput(req))
}

func newN3(t *testing.T, stores func(t *testing.T) []arbortest.Option) *n3E2E {
	t.Helper()
	var n *arbortest.Node
	clock := nodeClock{&n}
	fp := fakeprovider.New(clock, "client-n3", n3ClientSecret)
	fm := fakemcp.New(clock)
	tools := filepath.Join(t.TempDir(), "tools.yaml")
	require.NoError(t, os.WriteFile(tools, []byte("mcp:\n  - name: work\n    url: "+fakemcp.MCPURL+"\n"), 0o600))
	api := jiraAPI{fake: fp, refuse: &atomic.Bool{}}
	conns := hostMux{"auth.fake.invalid": fp.Transport(), "auth.mcp.fake.invalid": fm.Transport(), "mcp.fake.invalid": fm.Transport()}
	opts := append(stores(t),
		arbortest.WithResponder(n3Responder),
		arbortest.WithConfig(func(c *arbor.Config) { c.PublicURL, c.Tools = "https://node.example", tools }),
		arbortest.WithArborOptions(arbor.WithConnectionsTransport(conns), arbor.WithMCPTransport(fm.Transport()),
			arbor.WithHTTPTransport(hostMux{"api.fakejira.invalid": api}), arbor.WithHTTPResolver(publicDNS{})))
	n = arbortest.New(t, opts...)
	e := &n3E2E{n: n, api: api, fp: fp, fm: fm}
	_, err := n.App.SecretPlane.Put(n.Ctx, domain.EnvScope(), "fakejira_client", n3ClientSecret, "test")
	require.NoError(t, err)
	require.NoError(t, n.App.Stores.Catalog.PutConnectionRecipe(n.Ctx, fp.Recipe("fakejira", "secret:fakejira_client")))
	require.NoError(t, n.App.Stores.Catalog.PutConnectionRecipe(n.Ctx, fakemcp.Recipe("fakemcp")))
	e.app = n.Publish(fstest.MapFS{"app.ts": {Data: []byte(n3App)}})
	n.PutSettings(domain.AppSettings{App: e.app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
		Schedules: map[string]domain.ScheduleSettings{"nightly": {Spec: "every 24h", Partition: "acme", Overlap: domain.ScheduleOverlapAllow}},
		// The nightly schedule runs into a session that lives past the night:
		// the default lifetime (six hours) would have the node's sweeper close
		// every root once the clock moves a day, which is not what these tests
		// are about.
		AppWideSettings: domain.AppWideSettings{Lifetime: &domain.LifetimeConfig{Max: domain.Duration(30 * 24 * time.Hour)}}})
	e.ctlr = &connE2E{n: n, fake: fp}
	return e
}

// waiting is the call_waiting signals the caller reads on the session's
// outbox, newest last.
func waiting(e *n3E2E, as arbortest.Caller) []map[string]any {
	var out []map[string]any
	for _, x := range e.n.Outbox(e.sid, as) {
		if x.Kind == domain.OutboxCallWaiting {
			var p map[string]any
			_ = json.Unmarshal(x.Payload, &p)
			out = append(out, p)
		}
	}
	return out
}

// replies is the reply texts the caller reads, in order.
func replies(e *n3E2E, as arbortest.Caller) []string {
	var out []string
	for _, x := range e.n.Outbox(e.sid, as) {
		if x.Kind == "reply" {
			var p struct{ Text string }
			_ = json.Unmarshal(x.Payload, &p)
			out = append(out, p.Text)
		}
	}
	return out
}

// lastReply waits for the caller's newest reply to contain want.
func (e *n3E2E) waitReply(t *testing.T, as arbortest.Caller, want string) {
	t.Helper()
	e.n.WaitLedger(e.sid, func(usecase.ReadLedgerResult) bool {
		rs := replies(e, as)
		return len(rs) > 0 && strings.Contains(rs[len(rs)-1], want)
	})
}

// waitHeld waits for a call_waiting the caller reads naming connection.
func (e *n3E2E) waitHeld(t *testing.T, as arbortest.Caller, connection string, n int) map[string]any {
	t.Helper()
	var got map[string]any
	e.n.WaitLedger(e.sid, func(usecase.ReadLedgerResult) bool {
		k := 0
		for _, w := range waiting(e, as) {
			if w["connection"] == connection {
				k++
				got = w
			}
		}
		return k >= n
	})
	return got
}

// events is the ledger's events of kind, their payloads.
func events(r usecase.ReadLedgerResult, kind string) []map[string]any {
	var out []map[string]any
	for _, x := range r.Entries {
		if string(x.Kind) == kind {
			var p map[string]any
			_ = json.Unmarshal(x.Payload, &p)
			p["_agent"] = x.FromAgent
			out = append(out, p)
		}
	}
	return out
}

// assertNoTokens: neither fake's token, code or secret is in anything the
// node recorded or answered.
func (e *n3E2E) assertNoTokens(t *testing.T) {
	t.Helper()
	// the operator's whole ledger: every step, event and outbox entry
	led := arbortest.Dump(e.n.Ledger(e.sid))
	for _, where := range append([]string{led}, e.ctlr.bodies...) {
		for _, marker := range []string{"fake-access", "fake-refresh", "fake-code", "fake-mcp-access", "fake-mcp-refresh", "fake-mcp-code", n3ClientSecret} {
			assert.NotContains(t, where, marker)
		}
	}
}

// Two people in one session, each the principal of their own worker, each
// connecting their own account from the hold's link and each seeing only
// their own identity through the MCP tool; the shared desk refused a
// person's connection; a schedule-woken turn acting for alice through her
// worker; the app's token standing in for a person with none, visibly.
func TestConnectionsN3PeopleThroughTheirWorkers(t *testing.T) {
	for name, stores := range e2eStores {
		t.Run(name, func(t *testing.T) {
			e := newN3(t, stores)
			alice := e.n.IdentityIn("acme", "cust-alice", domain.AudienceCustomer)
			bob := e.n.IdentityIn("acme", "cust-bob", domain.AudienceCustomer)
			e.sid = e.n.OpenAs(alice, e.app, nil).Session.ID
			code, body := e.ctlr.call(t, bob.Token, http.MethodPost, "/v1/apps/"+e.app+"/sessions/"+e.sid+"/participants", map[string]any{"role": "user"})
			require.Equal(t, http.StatusCreated, code, "%v", body)

			// alice asks her worker: nobody has listed the server, so it
			// offers its connect tool, which holds for her
			aliceWorker := e.n.Say(e.sid, "worker", "who am I at work", alice)
			held := e.waitHeld(t, alice, "work", 1)
			assert.Equal(t, map[string]any{"participant": "p1"}, held["to"])
			link, _ := held["url"].(string)
			require.True(t, strings.HasPrefix(link, fakemcp.Issuer+"/authorize?"), "%v", held)
			for _, w := range waiting(e, bob) {
				assert.Nil(t, w["url"], "bob never reads alice's link")
			}
			assert.Len(t, e.fm.Clients(), 1, "the mcp recipe registered on its first authorize")

			// she connects; the callback answers her call, which runs again
			back, err := e.fm.Consent(link, "alice@work")
			require.NoError(t, err)
			resp, text := e.ctlr.callback(t, back)
			require.Equal(t, http.StatusOK, resp.StatusCode, text)
			e.waitReply(t, alice, "alice@work")

			// bob: the server's listing is known now, his call holds for him
			bobWorker := e.n.Say(e.sid, "worker", "who am I at work", bob)
			require.NotEqual(t, aliceWorker, bobWorker)
			bheld := e.waitHeld(t, bob, "work", 1)
			assert.Equal(t, map[string]any{"participant": "p2"}, bheld["to"])
			back, err = e.fm.Consent(bheld["url"].(string), "bob@work")
			require.NoError(t, err)
			resp, text = e.ctlr.callback(t, back)
			require.Equal(t, http.StatusOK, resp.StatusCode, text)
			e.waitReply(t, bob, "bob@work")

			for _, r := range replies(e, alice) {
				assert.NotContains(t, r, "bob@work", "alice never sees bob's identity")
			}
			for _, r := range replies(e, bob) {
				assert.NotContains(t, r, "alice@work", "bob never sees alice's")
			}
			led := e.n.Ledger(e.sid)
			calls := events(led, "mcp.call")
			byAgent := map[string]string{}
			for _, c := range calls {
				if c["tool"] == "whoami" {
					byAgent[c["_agent"].(string)], _ = c["acted_for"].(string)
				}
			}
			assert.Equal(t, map[string]string{aliceWorker: "cust-alice", bobWorker: "cust-bob"}, byAgent, "each call acted for its worker's person")

			// the shared desk acts for the app: a person's connection is refused
			e.n.Say(e.sid, "desk", "probe", alice)
			e.waitReply(t, alice, "probe:")
			rs := replies(e, alice)
			assert.Contains(t, rs[len(rs)-1], "auth.forbidden.connection_principal")
			assert.Contains(t, rs[len(rs)-1], "send the work to the participant's actor")

			// the nightly schedule wakes the desk, which sends alice's worker
			// the work: it acts for her, a day later (her token refreshed)
			sched := e.n.App.Schedules
			sched.Pass(e.n.Ctx)
			e.n.Clock.Advance(24*time.Hour + time.Minute)
			// the node's sweeper runs on a real timer and may tick anywhere
			// past here: sweep now, so a root it would close is closed before
			// anything below relies on it (the lifetime above keeps them open)
			e.n.App.Node.Sweep()
			sched.Pass(e.n.Ctx)
			read, err := e.n.App.ReadSchedules.Do(e.n.Ctx, e.app)
			require.NoError(t, err)
			require.NotNil(t, read.Schedules[0].LastRun)
			require.Equal(t, domain.ScheduleFired, read.Schedules[0].LastRun.Outcome, read.Schedules[0].LastRun.Error)
			assert.Equal(t, e.sid, read.Schedules[0].LastRun.Session, "into the running session")
			e.n.Kick()
			e.n.WaitLedger(e.sid, func(r usecase.ReadLedgerResult) bool {
				k := 0
				for _, c := range events(r, "mcp.call") {
					if c["_agent"] == aliceWorker {
						k++
					}
				}
				return k >= 2
			})
			e.waitReply(t, alice, "alice@work")
			assert.GreaterOrEqual(t, e.fm.Calls("refresh"), 1, "a day later her token was refreshed")

			// as: [participant, app]: the admin authorizes the app's; bob,
			// with none of his own, is served by it, and the record says so
			ops := e.n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminWrite, domain.ScopeAdminRead, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)
			code, a := e.ctlr.call(t, ops.Token, http.MethodPost, "/v1/apps/conn3/connections/either/authorize", map[string]any{"holder": "app"})
			require.Equal(t, http.StatusOK, code, "%v", a)
			back, err = e.fp.Consent(a["url"].(string), "the-app@jira")
			require.NoError(t, err)
			resp, text = e.ctlr.callback(t, back)
			require.Equal(t, http.StatusOK, resp.StatusCode, text)
			e.n.Say(e.sid, "worker", "either", bob)
			e.waitReply(t, bob, "the-app@jira")
			var either map[string]any
			for _, x := range events(e.n.Ledger(e.sid), "http.exchange") {
				if x["endpoint"] == "either" {
					either = x
				}
			}
			require.NotNil(t, either)
			assert.Equal(t, "app", either["holder"])
			assert.Equal(t, "either", either["connection"])
			_, has := either["acted_for"]
			assert.False(t, has, "the app's token acted for no one, though bob's worker acts for him")
			e.assertNoTokens(t)
		})
	}
}

// arbor:http through a connection: the call holds until the person
// connects; the callback resumes it and the token rides as the bearer; a
// 401 from the downstream expires it and the next call holds again.
func TestConnectionsN3AnEndpointHoldsAndA401ExpiresIt(t *testing.T) {
	for name, stores := range e2eStores {
		t.Run(name, func(t *testing.T) {
			e := newN3(t, stores)
			alice := e.n.IdentityIn("acme", "cust-alice", domain.AudienceCustomer)
			e.sid = e.n.OpenAs(alice, e.app, nil).Session.ID
			e.n.Say(e.sid, "worker", "who am I at jira", alice)
			held := e.waitHeld(t, alice, "jira", 1)
			back, err := e.fp.Consent(held["url"].(string), "alice@jira")
			require.NoError(t, err)
			resp, text := e.ctlr.callback(t, back)
			require.Equal(t, http.StatusOK, resp.StatusCode, text)
			e.waitReply(t, alice, "alice@jira")
			x := events(e.n.Ledger(e.sid), "http.exchange")
			require.NotEmpty(t, x)
			assert.Equal(t, "cust-alice", x[len(x)-1]["acted_for"])
			assert.Equal(t, "participant", x[len(x)-1]["holder"])

			// the downstream stops taking her token: a 401, and it is expired
			e.api.refuse.Store(true)
			e.n.Say(e.sid, "worker", "who am I at jira, again", alice)
			e.waitReply(t, alice, `"status":401`)
			code, list := e.ctlr.call(t, alice.Token, http.MethodGet, "/v1/apps/conn3/connections?session="+e.sid, nil)
			require.Equal(t, http.StatusOK, code, "%v", list)
			assert.Equal(t, true, connStatusOf(t, list, "jira")["expired"], "expired by the 401")
			e.n.Say(e.sid, "worker", "who am I at jira, once more", alice)
			e.waitHeld(t, alice, "jira", 2)
			e.assertNoTokens(t)
		})
	}
}

const n3TaskApp = `import { a2a, actor, agent, bundle } from '@arbor/sdk';
const desk = actor('desk', { state: {} }).participants(['user']).receive(() => {});
const task = agent('task', { instructions: 'You are the tenant task.' }).tools('work.*').a2aTask();
const c = a2a({ context: desk, task });
export default bundle({ app: 'conn3task', roots: [...c.roots],
  session: { roles: { user: { max: 2, principal: true } }, partition: { by: 'tenant', from: 'identity.partition' }, exposed: [...c.exposed] },
  inputs: { tenant: 'string' },
  uses: { connections: { team: { provider: 'fakemcp', as: 'partition', role: 'user' } } } });
`

// An A2A task whose MCP call waits on the tenant's connection, which its
// caller (the declared role's member) authorizes: the task reads
// auth-required with the link, the callback answers it, and it works on to
// completion.
func TestConnectionsN3AnA2ATaskIsAuthRequired(t *testing.T) {
	e := newN3(t, e2eStores["memory"])
	e.n.Model.SetResponder(func(req model.Request) scripted.Reply {
		if !strings.Contains(req.Instructions, "tenant task") {
			return scripted.Text("ok")
		}
		switch {
		case scripted.Offers(req, "work.whoami") && !scripted.CalledSinceUser(req, "work.whoami"):
			return scripted.Calls(scripted.Call{Name: "work.whoami", Args: map[string]any{}})
		case scripted.Offers(req, "work.connect") && !scripted.CalledSinceUser(req, "work.connect"):
			return scripted.Calls(scripted.Call{Name: "work.connect", Args: map[string]any{}})
		}
		return scripted.Text("tenant is " + scripted.LastOutput(req))
	})
	app := e.n.Publish(fstest.MapFS{"app.ts": {Data: []byte(n3TaskApp)}})
	e.n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	ana := e.n.IdentityIn("acme", "ana", domain.AudienceCustomer)
	e.sid = e.n.OpenAs(ana, app, nil).Session.ID
	ctx := ana.Context(e.n.Ctx)
	c, err := e.n.App.Callers.Session(ctx, e.sid)
	require.NoError(t, err)
	tgt, err := e.n.App.Roots.OpenInstance(ctx, c, "task", "")
	require.NoError(t, err)
	b, _ := json.Marshal(map[string]any{"text": "Who is the tenant at work?"})
	_, err = e.n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: tgt.Agent.ID, Payload: b})
	require.NoError(t, err)
	e.n.Kick()
	r := e.n.WaitQuiet(e.sid)
	id := tgt.Agent.ID
	task := shownTask(t, r, id)
	require.Equal(t, "auth-required", task["state"], "%v", task)
	call := task["message"].(map[string]any)["call"].(map[string]any)
	assert.Equal(t, "team", call["connection"])
	link := call["url"].(string)
	require.True(t, strings.HasPrefix(link, fakemcp.Issuer+"/authorize?"))

	back, err := e.fm.Consent(link, "acme-team@work")
	require.NoError(t, err)
	resp, text := e.ctlr.callback(t, back)
	require.Equal(t, http.StatusOK, resp.StatusCode, text)
	r = e.n.WaitLedger(e.sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.Quiet(r) && shownTask(t, r, id)["state"] == "completed"
	})
	assert.Equal(t, []string{"submitted", "working", "auth-required", "working", "completed"}, statusesOf(r, id))
	assert.Contains(t, arbortest.Dump(r), "acme-team@work")
}
