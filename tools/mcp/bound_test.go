package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/connections/fakemcp"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tools/mcp"
)

// A server bound to a connection (docs/2026-11-10-design-connections.md §5): one
// session per (server, holder), the holder's bearer on its transport, the
// listing per holder; a call with no token holds, a wrong principal is
// refused, a refused bearer expires and the call holds again.

// creds is the seam over tokens the fake issued, by holder (kind:key).
type creds struct {
	mu      sync.Mutex
	tokens  map[string]string
	expired []string
	minted  int
}

func (c *creds) Live(_ context.Context, who domain.CallerOfRecord, name string, decl domain.ConnectionDecl) (domain.ConnectionCredential, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	order := who.Holders(decl)
	if len(order) == 0 {
		return domain.ConnectionCredential{}, false, domain.ConnectionPrincipalRefusal(name, who, decl)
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
			return cred, true, nil
		}
	}
	return domain.ConnectionCredential{}, false, nil
}

func (c *creds) For(ctx context.Context, who domain.CallerOfRecord, name string, decl domain.ConnectionDecl) (domain.ConnectionCredential, *domain.ConnectionHold, error) {
	cred, ok, err := c.Live(ctx, who, name, decl)
	if err != nil || ok {
		return cred, nil, err
	}
	c.mu.Lock()
	c.minted++
	c.mu.Unlock()
	first := who.Holders(decl)[0]
	return domain.ConnectionCredential{}, &domain.ConnectionHold{Connection: name, URL: "https://auth.example/authorize?state=S", Holder: first,
		To: domain.CallAddressee{Participant: who.Principal.Participant}}, nil
}

func (c *creds) Expire(_ context.Context, _ domain.CallerOfRecord, cred domain.ConnectionCredential) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expired = append(c.expired, cred.HolderID())
	delete(c.tokens, cred.HolderID())
	return nil
}

func (c *creds) Status(context.Context, domain.CallerOfRecord, string, domain.ConnectionDecl) (domain.ConnectionStatus, error) {
	return domain.ConnectionStatus{}, nil
}

var workDecl = domain.ConnectionDecl{Provider: "fakemcp", As: domain.ConnectionHolders{domain.HolderParticipant, domain.HolderApp}}

// worker is an actor acting for the participant of subject sub.
func worker(id, participant string) domain.Agent {
	return domain.Agent{ID: id, SessionID: "s1", Principal: domain.ParticipantPrincipal(participant)}
}

type boundFixture struct {
	src   *mcp.Source
	fake  *fakemcp.Fake
	creds *creds
	clock *memory.Clock
}

func newBound(t *testing.T, decl domain.ConnectionDecl) *boundFixture {
	t.Helper()
	clock := memory.NewClock(t0)
	fake := fakemcp.New(clock)
	c := &creds{tokens: map[string]string{}}
	subjects := map[string]string{"p1": "okta|alice", "p2": "okta|bob"}
	bind := func(_ context.Context, agent domain.Agent, srv mcp.Server) (mcp.Binding, bool, error) {
		if srv.Connection == "" {
			return mcp.Binding{}, false, nil
		}
		who := domain.CallerOfRecord{App: "support", Session: agent.SessionID, Agent: agent.ID, Principal: agent.Principal.Normal(), Subject: subjects[agent.Principal.Participant]}
		return mcp.Binding{Who: who, Name: srv.Connection, Decl: decl}, true, nil
	}
	src, err := mcp.New([]mcp.Server{{Name: "work", URL: fakemcp.MCPURL, Connection: "work"}},
		mcp.Options{Clock: clock, Client: &http.Client{Transport: fake.Transport()}, Credentials: c, Bind: bind})
	require.NoError(t, err)
	t.Cleanup(func() { _ = src.Close() })
	return &boundFixture{src: src, fake: fake, creds: c, clock: clock}
}

func (f *boundFixture) tool(t *testing.T, agent domain.Agent, name string) domain.LoopTool {
	t.Helper()
	ts, err := f.src.Tools(context.Background(), agent, []string{"work.*"})
	require.NoError(t, err)
	for _, x := range ts {
		if x.Name == name {
			return x
		}
	}
	t.Fatalf("no tool %s in %v", name, ts)
	return domain.LoopTool{}
}

func TestEachHolderHasItsOwnSessionAndSeesItself(t *testing.T) {
	f := newBound(t, workDecl)
	f.creds.tokens["participant:okta|alice"] = f.fake.Issue("alice@work")
	f.creds.tokens["participant:okta|bob"] = f.fake.Issue("bob@work")
	alice, bob := worker("w-a", "p1"), worker("w-b", "p2")
	for _, c := range []struct {
		agent domain.Agent
		want  string
	}{{alice, "alice@work"}, {bob, "bob@work"}, {alice, "alice@work"}} {
		call := domain.NewToolCallRecorder("c-" + c.agent.ID)
		out, err := f.tool(t, c.agent, "work.whoami").Call(context.Background(), call, json.RawMessage(`{}`))
		require.NoError(t, err)
		assert.JSONEq(t, `{"subject":"`+c.want+`"}`, string(out), "each sees their own identity, never the other's")
		require.Len(t, call.Events(), 1)
		assert.Equal(t, "mcp.call", call.Events()[0].Kind)
		ev := string(call.Events()[0].Payload)
		assert.Contains(t, ev, `"holder":"participant"`)
		assert.Contains(t, ev, `"connection":"work"`)
		for _, tok := range f.creds.tokens {
			assert.NotContains(t, ev, tok, "the call's record carries no bearer")
		}
	}
	assert.Equal(t, []string{"work participant:okta|alice", "work participant:okta|bob"}, f.src.Sessions(), "one session per holder")
	for _, r := range f.fake.Requests() {
		assert.Equal(t, http.StatusOK, r.Status, "every request carried its holder's bearer: %+v", r)
	}
}

// as: [participant, app]: a person with no token is served by the app's,
// and the record says so.
func TestTheAppsSessionStandsInVisibly(t *testing.T) {
	f := newBound(t, workDecl)
	f.creds.tokens["app:"] = f.fake.Issue("app@work")
	call := domain.NewToolCallRecorder("c1")
	out, err := f.tool(t, worker("w-a", "p1"), "work.whoami").Call(context.Background(), call, json.RawMessage(`{}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"subject":"app@work"}`, string(out))
	ev := string(call.Events()[0].Payload)
	assert.Contains(t, ev, `"holder":"app"`)
	assert.NotContains(t, ev, "acted_for", "the app's token acted for no one")
}

// A holder with no token: the server's last listing is offered (or one
// connect tool before anyone listed it), and a call holds for the holder.
func TestACallWithNoTokenHolds(t *testing.T) {
	f := newBound(t, domain.ConnectionDecl{Provider: "fakemcp"})
	alice := worker("w-a", "p1")
	connect := f.tool(t, alice, "work.connect")
	assert.Contains(t, connect.Description, "Connect your work account")
	_, err := connect.Call(context.Background(), domain.NewToolCallRecorder("c1"), json.RawMessage(`{}`))
	h, ok := domain.AsHold(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, "work", h.Connection.Connection)
	assert.Equal(t, &domain.CallAddressee{Participant: "p1"}, h.To)
	assert.Empty(t, f.src.Sessions(), "no token, no session")

	// she connects: the call answered runs again and lists her tools
	f.creds.tokens["participant:okta|alice"] = f.fake.Issue("alice@work")
	out, err := connect.Call(context.Background(), domain.NewToolCallRecorder("c1"), json.RawMessage(`{}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"connected":"work","tools":["work.searchJiraIssuesUsingJql","work.whoami"]}`, string(out))

	// bob, with none, is offered the listing alice's session made, and holds
	bob := worker("w-b", "p2")
	_, err = f.tool(t, bob, "work.whoami").Call(context.Background(), domain.NewToolCallRecorder("c2"), json.RawMessage(`{}`))
	_, held := domain.AsHold(err)
	assert.True(t, held, "%v", err)
}

// An actor acting for the app asking for a participant-only connection is
// refused, the reason the model reads.
func TestAnAppActorIsRefused(t *testing.T) {
	f := newBound(t, domain.ConnectionDecl{Provider: "fakemcp"})
	f.creds.tokens["participant:okta|alice"] = f.fake.Issue("alice@work")
	_ = f.tool(t, worker("w-a", "p1"), "work.whoami") // alice's listing, known now
	shared := domain.Agent{ID: "front", SessionID: "s1"}
	_, err := f.tool(t, shared, "work.whoami").Call(context.Background(), domain.NewToolCallRecorder("c3"), json.RawMessage(`{}`))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	assert.Contains(t, err.Error(), "send the work to the participant's actor")
}

// The server refusing the bearer (revoked downstream): the token is
// expired at the seam, the holder's session closed, and the call holds for
// the holder to connect again.
func TestARefusedBearerExpiresAndHolds(t *testing.T) {
	f := newBound(t, domain.ConnectionDecl{Provider: "fakemcp"})
	f.creds.tokens["participant:okta|alice"] = f.fake.Issue("alice@work")
	alice := worker("w-a", "p1")
	whoami := f.tool(t, alice, "work.whoami")
	_, err := whoami.Call(context.Background(), domain.NewToolCallRecorder("c1"), json.RawMessage(`{}`))
	require.NoError(t, err)
	f.fake.Invalidate("alice@work")
	_, err = whoami.Call(context.Background(), domain.NewToolCallRecorder("c2"), json.RawMessage(`{}`))
	_, held := domain.AsHold(err)
	require.True(t, held, "%v", err)
	assert.Equal(t, []string{"participant:okta|alice"}, f.creds.expired)
	assert.Empty(t, f.src.Sessions(), "her session is closed")
}

// A holder's session unused past IdleTTL is closed; the next use opens a
// new one.
func TestAnIdleHoldersSessionCloses(t *testing.T) {
	f := newBound(t, domain.ConnectionDecl{Provider: "fakemcp"})
	f.creds.tokens["participant:okta|alice"] = f.fake.Issue("alice@work")
	alice := worker("w-a", "p1")
	_ = f.tool(t, alice, "work.whoami")
	require.Len(t, f.src.Sessions(), 1)
	f.clock.Advance(11 * time.Minute)
	_, err := f.src.Tools(context.Background(), domain.Agent{ID: "front", SessionID: "s1"}, []string{"work.*"})
	require.NoError(t, err)
	assert.Empty(t, f.src.Sessions())
}

// A server entry naming a connection is checked: a name, and an HTTP url.
func TestABoundServerEntryIsChecked(t *testing.T) {
	assert.Error(t, mcp.Server{Name: "w", URL: fakemcp.MCPURL, Connection: "Not A Name"}.Check())
	err := mcp.Server{Name: "w", Command: []string{"x"}, Connection: "work"}.Check()
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "HTTP transport"), "%v", err)
}
