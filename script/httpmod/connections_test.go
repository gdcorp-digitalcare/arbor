package httpmod_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/httpmod"
)

// An endpoint whose auth names a connection (docs/2026-11-10-design-connections.md
// §5): the seam's token for the calling actor's holder rides as
// Authorization: Bearer; the record says which connection and whom it
// acted for, never the token; a 401 expires it; a holder with none holds
// a tool's call, and fails a receive's.

const connApp = `import { actor, agent, bundle } from '@arbor/sdk';
import { endpoint, isHttpError } from 'arbor:http';

const jira = endpoint('jira');
const either = endpoint('either');

const worker = actor('worker', {
  state: { got: null as unknown, err: null as unknown },
  async receive(ctx, batch) {
    for (const m of batch) {
      if (m.type !== 'user_msg') continue;
      const b = m.body as { do: string };
      try {
        switch (b.do) {
          case 'me': ctx.state.got = await jira.get('/me'); break;
          case 'either': ctx.state.got = await either.get('/me'); break;
          case 'mine': ctx.state.got = await jira.get('/me', { headers: { Authorization: 'Bearer mine' } }); break;
          case 'need': ctx.state.got = await ctx.needConnection('jira'); break;
          case 'status': ctx.state.got = await ctx.connections.status('either'); break;
          // the name is built at run time: a literal one is refused at the publish (connections/undeclared)
          case 'undeclared': ctx.state.got = await ctx.needConnection(['git', 'hub'].join('') as never); break;
        }
      } catch (e) {
        // an HttpError (arbor:http) or a ConnectionError (ctx.needConnection): both carry the code
        const x = e as { code?: string; retryable?: boolean; connection?: string; url?: string };
        ctx.state.err = isHttpError(e) || x.code !== undefined ? { code: x.code ?? null, retryable: x.retryable ?? null, connection: x.connection ?? null, url: x.url ?? null } : { other: String(e) };
      }
    }
  },
});

const desk = agent('desk', { instructions: 'help' })
  .tool({
    name: 'me', description: 'Who am I at Jira.', params: { type: 'object' as const },
    handler: async () => ({ status: (await jira.get('/me')).status }),
  })
  .tool({
    name: 'onboard', description: 'Connect Jira first.', params: { type: 'object' as const },
    handler: async (_args, ctx) => {
      const st = await ctx.needConnection('jira');
      return { connected: st.connected };
    },
  })
  .tool({
    name: 'careful', description: 'Who am I, catching.', params: { type: 'object' as const },
    handler: async () => {
      try { await jira.get('/me'); } catch { return { caught: true }; }
      return { caught: false };
    },
  });

export default bundle({ app: 'net', roots: [worker, desk], session: { exposed: [worker, desk] },
  uses: { connections: { jira: { provider: 'atlassian' }, either: { provider: 'atlassian', as: ['participant', 'app'] } } },
  http: {
    jira: { url: 'https://api.atlassian.example', auth: { connection: 'jira' } },
    either: { url: 'https://api.atlassian.example', auth: { connection: 'either' } },
  } });
`

const aliceToken = "tok-alice-0123456789"
const appToken = "tok-app-0123456789ab"

// fakeCreds is the seam: a token per holder (kind:key), walked in the
// declaration's order; none, a hold for the first holder.
type fakeCreds struct {
	mu      sync.Mutex
	tokens  map[string]string
	asked   []domain.CallerOfRecord
	expired []domain.ConnectionCredential
}

func (c *fakeCreds) For(_ context.Context, who domain.CallerOfRecord, name string, decl domain.ConnectionDecl) (domain.ConnectionCredential, *domain.ConnectionHold, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, who)
	order := who.Holders(decl)
	if len(order) == 0 {
		return domain.ConnectionCredential{}, nil, domain.ConnectionPrincipalRefusal(name, who, decl)
	}
	for _, h := range order {
		key := ""
		if h == domain.HolderParticipant {
			key = who.Subject
		}
		if tok, ok := c.tokens[string(h)+":"+key]; ok {
			cred := domain.ConnectionCredential{Connection: name, Holder: h, Key: key, Access: tok}
			if h == domain.HolderParticipant {
				cred.ActedFor = who.Subject
			}
			return cred, nil, nil
		}
	}
	return domain.ConnectionCredential{}, &domain.ConnectionHold{Connection: name, URL: "https://auth.example/authorize?state=STATE-" + name, Holder: order[0],
		To: domain.CallAddressee{Participant: who.Principal.Participant}}, nil
}

func (c *fakeCreds) Live(ctx context.Context, who domain.CallerOfRecord, name string, decl domain.ConnectionDecl) (domain.ConnectionCredential, bool, error) {
	cred, hold, err := c.For(ctx, who, name, decl)
	return cred, err == nil && hold == nil, err
}

func (c *fakeCreds) Expire(_ context.Context, _ domain.CallerOfRecord, cred domain.ConnectionCredential) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expired = append(c.expired, cred)
	delete(c.tokens, cred.HolderID())
	return nil
}

func (c *fakeCreds) Status(_ context.Context, who domain.CallerOfRecord, name string, decl domain.ConnectionDecl) (domain.ConnectionStatus, error) {
	order := who.Holders(decl)
	if len(order) == 0 {
		return domain.ConnectionStatus{}, domain.ConnectionPrincipalRefusal(name, who, decl)
	}
	return domain.ConnectionStatus{Name: name, Holder: order[0]}, nil
}

type connFixture struct {
	*fixture
	creds *fakeCreds
}

func newConnFixture(t *testing.T, opts func(*script.Options)) *connFixture {
	t.Helper()
	creds := &fakeCreds{tokens: map[string]string{}}
	f := newAppFixture(t, connApp, nil, func(c *httpmod.Config) { c.Credentials = creds }, func(o *script.Options) {
		o.Credentials = creds
		if opts != nil {
			opts(o)
		}
	})
	return &connFixture{fixture: f, creds: creds}
}

// alice is the session with a participant, and the worker acting for her.
func (f *connFixture) alice() (domain.Session, domain.Agent) {
	ses := f.session()
	ses.Participants = []domain.Participant{{ID: "p1", Subject: "okta|alice"}}
	a := domain.Agent{ID: "worker-a", SessionID: "s1", DefinitionURN: "net:worker:1", Status: domain.AgentRunning, Principal: domain.ParticipantPrincipal("p1"),
		Modules: f.app.Manifest.Agents["worker"].Modules, State: json.RawMessage(`{"got":null,"err":null}`), Epoch: 1}
	return ses, a
}

func (f *connFixture) exchange(t *testing.T, got json.RawMessage) (domain.HTTPExchange, string) {
	t.Helper()
	var res struct{ Exchange string }
	require.NoError(t, json.Unmarshal(got, &res))
	_, data, err := f.arts.Get(context.Background(), "s1", res.Exchange)
	require.NoError(t, err)
	var x domain.HTTPExchange
	require.NoError(t, json.Unmarshal(data, &x))
	return x, string(data)
}

func TestAConnectionsTokenRidesAsABearer(t *testing.T) {
	f := newConnFixture(t, nil)
	f.creds.tokens["participant:okta|alice"] = aliceToken
	ses, worker := f.alice()
	tr := f.run(domain.Activation{Session: ses, Agent: worker, Batch: []domain.Message{do(1, "me", nil)}})
	require.NoError(t, tr.err)
	require.Equal(t, 1, f.tr.calls())
	assert.Equal(t, "Bearer "+aliceToken, f.tr.last().Header.Get("Authorization"))
	require.Len(t, f.creds.asked, 1)
	assert.Equal(t, domain.CallerOfRecord{App: "net", Session: "s1", Agent: "worker-a", Principal: domain.ParticipantPrincipal("p1"), Subject: "okta|alice"}, f.creds.asked[0],
		"the caller of record is the actor's row and its session")

	es := entriesOf(t, tr.checkpoints)
	require.Len(t, es, 1)
	assert.JSONEq(t, `"jira"`, string(es[0]["connection"]))
	assert.JSONEq(t, `"participant"`, string(es[0]["holder"]))
	assert.JSONEq(t, `"okta|alice"`, string(es[0]["acted_for"]))
	x, raw := f.exchange(t, stateOf(t, tr.out).Got)
	assert.Equal(t, "jira", x.Connection)
	assert.Equal(t, domain.HolderParticipant, x.Holder)
	assert.Equal(t, "okta|alice", x.ActedFor)
	assert.Equal(t, domain.Redacted, x.Request.Headers["Authorization"])
	all, _ := json.Marshal(tr.checkpoints)
	for _, where := range []string{string(all), string(tr.out.State), raw} {
		assert.NotContains(t, where, aliceToken, "the token is never recorded")
	}
	for _, s := range f.spans.GetSpans() {
		for _, a := range s.Attributes {
			assert.NotContains(t, a.Value.Emit(), aliceToken)
		}
	}
}

// as: [participant, app]: the app's token stands in for a person with
// none, and the record shows it: holder app, acted for no one.
func TestTheAppsTokenStandsInVisibly(t *testing.T) {
	f := newConnFixture(t, nil)
	f.creds.tokens["app:"] = appToken
	ses, worker := f.alice()
	tr := f.run(domain.Activation{Session: ses, Agent: worker, Batch: []domain.Message{do(1, "either", nil)}})
	require.NoError(t, tr.err)
	assert.Equal(t, "Bearer "+appToken, f.tr.last().Header.Get("Authorization"))
	es := entriesOf(t, tr.checkpoints)
	assert.JSONEq(t, `"app"`, string(es[0]["holder"]))
	_, has := es[0]["acted_for"]
	assert.False(t, has, "the app's token acted for no one, though the actor acts for alice")
	x, raw := f.exchange(t, stateOf(t, tr.out).Got)
	assert.Equal(t, domain.HolderApp, x.Holder)
	assert.Equal(t, "", x.ActedFor)
	assert.NotContains(t, raw, appToken)
}

// A 401 from the downstream is an answer (ok false), and the token is
// expired: the next call asks the seam again and holds.
func TestA401ExpiresTheToken(t *testing.T) {
	f := newConnFixture(t, nil)
	f.creds.tokens["participant:okta|alice"] = aliceToken
	f.tr.answer = func(r *http.Request) (*http.Response, error) {
		return respond(r, 401, "application/json", `{"error":"invalid_token"}`), nil
	}
	ses, worker := f.alice()
	tr := f.run(domain.Activation{Session: ses, Agent: worker, Batch: []domain.Message{do(1, "me", nil)}})
	require.NoError(t, tr.err)
	var got struct {
		OK     bool
		Status int
	}
	require.NoError(t, json.Unmarshal(stateOf(t, tr.out).Got, &got))
	assert.Equal(t, 401, got.Status)
	require.Len(t, f.creds.expired, 1)
	assert.Equal(t, "jira", f.creds.expired[0].Connection)
	assert.Equal(t, domain.HolderParticipant, f.creds.expired[0].Holder)

	tr = f.run(domain.Activation{Session: ses, Agent: worker, Batch: []domain.Message{do(2, "me", nil)}})
	require.NoError(t, tr.err)
	s := stateOf(t, tr.out)
	require.NotNil(t, s.Err)
	assert.Equal(t, domain.CodeConnectionNeeded, s.Err.Code)
	assert.Equal(t, 1, f.tr.calls(), "the second call sent nothing")
}

// In a receive, which has no call to hold, a holder with no token fails
// the call: the connection and its authorize URL beside the code, nothing
// sent, nothing recorded.
func TestAReceivesCallWithNoTokenFails(t *testing.T) {
	f := newConnFixture(t, nil)
	ses, worker := f.alice()
	tr := f.run(domain.Activation{Session: ses, Agent: worker, Batch: []domain.Message{do(1, "me", nil)}})
	require.NoError(t, tr.err)
	var st struct {
		Err struct {
			Code, Connection, URL string
			Retryable             bool
		}
	}
	require.NoError(t, json.Unmarshal(tr.out.State, &st))
	assert.Equal(t, domain.CodeConnectionNeeded, st.Err.Code)
	assert.Equal(t, "jira", st.Err.Connection)
	assert.Equal(t, "https://auth.example/authorize?state=STATE-jira", st.Err.URL)
	assert.False(t, st.Err.Retryable)
	assert.Equal(t, 0, f.tr.calls())
	assert.Empty(t, tr.checkpoints)
}

// An actor acting for the app naming a participant's connection is
// refused before anything leaves, the refusal its error.
func TestAnAppActorIsRefusedAPersonsConnection(t *testing.T) {
	f := newConnFixture(t, nil)
	f.creds.tokens["participant:okta|alice"] = aliceToken
	ses, worker := f.alice()
	worker.Principal = domain.AppPrincipal()
	tr := f.run(domain.Activation{Session: ses, Agent: worker, Batch: []domain.Message{do(1, "me", nil)}})
	require.NoError(t, tr.err)
	s := stateOf(t, tr.out)
	require.NotNil(t, s.Err)
	assert.Equal(t, domain.CodeConnectionPrincipal, s.Err.Code)
	assert.Equal(t, 0, f.tr.calls())
}

// A call never sets the header a connection's token rides in.
func TestACallMayNotSetTheConnectionsHeader(t *testing.T) {
	f := newConnFixture(t, nil)
	f.creds.tokens["participant:okta|alice"] = aliceToken
	ses, worker := f.alice()
	tr := f.run(domain.Activation{Session: ses, Agent: worker, Batch: []domain.Message{do(1, "mine", nil)}})
	require.NoError(t, tr.err)
	s := stateOf(t, tr.out)
	require.NotNil(t, s.Err)
	assert.Equal(t, domain.CodeHTTPInvalid, s.Err.Code)
	assert.Empty(t, f.creds.asked, "refused before the seam is asked")
}

// In a tool handler a holder with no token holds the call (a client hold
// addressed to the holder, the connection and its URL its message),
// whether the handler lets the failure through or catches it.
func TestAToolsCallWithNoTokenHoldsTheCall(t *testing.T) {
	for _, tool := range []int{0, 1} {
		loop := &fakeLoop{}
		var result json.RawMessage
		var callErr error
		loop.onRun = func(ctx context.Context, req script.LoopRequest) {
			result, callErr = req.Tools[tool].Call(ctx, domain.NewToolCallRecorder("call-1"), json.RawMessage(`{}`))
		}
		f := newConnFixture(t, func(o *script.Options) { o.Loop = loop })
		ses, _ := f.alice()
		desk := domain.Agent{ID: "desk-a", SessionID: "s1", DefinitionURN: "net:desk:1", Status: domain.AgentRunning, Principal: domain.ParticipantPrincipal("p1"),
			Modules: f.app.Manifest.Agents["desk"].Modules, State: json.RawMessage(`{}`), Epoch: 1}
		tr := f.run(domain.Activation{Session: ses, Agent: desk, Batch: []domain.Message{do(1, "x", nil)}})
		require.NoError(t, tr.err)
		assert.Nil(t, result)
		h, ok := domain.AsHold(callErr)
		require.True(t, ok, "tool %d: %v", tool, callErr)
		assert.Equal(t, domain.HoldClient, h.Reason)
		require.NotNil(t, h.Connection)
		assert.Equal(t, "jira", h.Connection.Connection)
		assert.Equal(t, "https://auth.example/authorize?state=STATE-jira", h.Connection.URL)
		assert.Equal(t, &domain.CallAddressee{Participant: "p1"}, h.To)
		assert.Equal(t, "call-1", f.creds.asked[0].CallID, "the tool call is the hold")
		assert.Equal(t, 0, f.tr.calls())
	}
}

// ctx.needConnection asks ahead of any call: connected, the status; not,
// a tool's call holds (the onboarding) and a receive's rejects with the
// URL. ctx.connections.status reads it. Neither ever carries a token.
func TestNeedConnection(t *testing.T) {
	f := newConnFixture(t, nil)
	ses, worker := f.alice()
	tr := f.run(domain.Activation{Session: ses, Agent: worker, Batch: []domain.Message{do(1, "need", nil)}})
	require.NoError(t, tr.err)
	var st struct {
		Err struct{ Code, Connection, URL string }
	}
	require.NoError(t, json.Unmarshal(tr.out.State, &st))
	assert.Equal(t, domain.CodeConnectionNeeded, st.Err.Code)
	assert.Equal(t, "jira", st.Err.Connection)
	assert.Equal(t, "https://auth.example/authorize?state=STATE-jira", st.Err.URL)
	assert.Equal(t, "", f.creds.asked[0].CallID, "a receive has no call to hold")

	f.creds.tokens["participant:okta|alice"] = aliceToken
	tr = f.run(domain.Activation{Session: ses, Agent: worker, Batch: []domain.Message{do(2, "need", nil)}})
	require.NoError(t, tr.err)
	assert.JSONEq(t, `{"name":"jira","holder":"participant","connected":true}`, string(stateOf(t, tr.out).Got))
	assert.NotContains(t, string(tr.out.State), aliceToken)

	tr = f.run(domain.Activation{Session: ses, Agent: worker, Batch: []domain.Message{do(3, "status", nil)}})
	require.NoError(t, tr.err)
	assert.JSONEq(t, `{"name":"either","holder":"participant","connected":false}`, string(stateOf(t, tr.out).Got))

	tr = f.run(domain.Activation{Session: ses, Agent: worker, Batch: []domain.Message{do(4, "undeclared", nil)}})
	require.NoError(t, tr.err)
	require.NoError(t, json.Unmarshal(tr.out.State, &st))
	assert.Equal(t, "not_found.connection", st.Err.Code)

	shared := worker
	shared.Principal = domain.AppPrincipal()
	tr = f.run(domain.Activation{Session: ses, Agent: shared, Batch: []domain.Message{do(5, "need", nil)}})
	require.NoError(t, tr.err)
	require.NoError(t, json.Unmarshal(tr.out.State, &st))
	assert.Equal(t, domain.CodeConnectionPrincipal, st.Err.Code)
}

func TestNeedConnectionInAToolHoldsTheCall(t *testing.T) {
	loop := &fakeLoop{}
	var result json.RawMessage
	var callErr error
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		for _, tool := range req.Tools {
			if tool.Name == "onboard" {
				result, callErr = tool.Call(ctx, domain.NewToolCallRecorder("call-7"), json.RawMessage(`{}`))
			}
		}
	}
	f := newConnFixture(t, func(o *script.Options) { o.Loop = loop })
	ses, _ := f.alice()
	desk := domain.Agent{ID: "desk-a", SessionID: "s1", DefinitionURN: "net:desk:1", Status: domain.AgentRunning, Principal: domain.ParticipantPrincipal("p1"),
		Modules: f.app.Manifest.Agents["desk"].Modules, State: json.RawMessage(`{}`), Epoch: 1}
	tr := f.run(domain.Activation{Session: ses, Agent: desk, Batch: []domain.Message{do(1, "x", nil)}})
	require.NoError(t, tr.err)
	assert.Nil(t, result)
	h, ok := domain.AsHold(callErr)
	require.True(t, ok, "%v", callErr)
	require.NotNil(t, h.Connection)
	assert.Equal(t, "jira", h.Connection.Connection)
	assert.Equal(t, "call-7", f.creds.asked[0].CallID)

	f.creds.tokens["participant:okta|alice"] = aliceToken
	tr = f.run(domain.Activation{Session: ses, Agent: desk, Batch: []domain.Message{do(2, "x", nil)}})
	require.NoError(t, tr.err)
	require.NoError(t, callErr)
	assert.JSONEq(t, `{"connected":true}`, string(result), "connected: the handler goes on")
}
