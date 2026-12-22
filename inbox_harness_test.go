package arbor_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The inbox control through a whole node (docs/model.md §2.2 "The inbox
// control"): an actor refuses a role's posts while it stays open, by its
// own step (ctx.refuse, ctx.accept) or an operator's write; each change is
// the actor's state, its projection and an `inbox` entry on the ledger.

const inboxApp = `import { actor, agent, bundle, type AnyMessage } from '@arbor/sdk';

const said = (ms: AnyMessage[]): string => {
  for (const m of ms) if (m.kind === 'user_msg') return m.payload.text;
  return '';
};

const desk = agent('desk', { instructions: 'Desk: help.' }).participants(['customer', 'employee']).hooks({
  beforeTurn: (ctx) => {
    switch (said(ctx.messages)) {
      case 'close':
        ctx.refuse(['customer'], { reason: 'resolved', message: 'This conversation is closed.' });
        return ctx.answer('closed');
      case 'close employees':
        ctx.refuse(['employee']);
        return ctx.answer('closed to employees');
      case 'close all, open employees':
        ctx.refuse(undefined, { message: 'Closed.' });
        ctx.accept(['employee']);
        return ctx.answer(JSON.stringify(ctx.agent.inbox));
      case 'peek': {
        const before = ctx.agent.inbox.refuse.length;
        ctx.refuse(['customer']);
        return ctx.answer(JSON.stringify({ before, after: ctx.agent.inbox }));
      }
      case 'reopen':
        ctx.accept();
        return ctx.answer('open');
      case 'note':
        ctx.setState({ noted: true });
        return ctx.answer('noted');
      case 'bad':
        try {
          ctx.refuse(['admin']);
        } catch (e) {
          return ctx.answer('refused: ' + (e as Error).message);
        }
        return ctx.answer('took it');
    }
  },
});

const counter = actor('counter', { state: { n: 0 } }).participants(['customer', 'employee']).receive((ctx, batch) => {
  for (const m of batch) {
    if (m.type !== 'user_msg') continue;
    ctx.state.n += 1;
    const text = (m.body as { text: string }).text;
    if (text === 'close') ctx.refuse(['customer'], { message: 'Closed.' });
    if (text === 'reopen') ctx.accept();
    ctx.emit('reply', { text: JSON.stringify(ctx.actor.inbox) });
  }
  return { n: ctx.state.n };
});

export default bundle({
  app: 'inbox',
  roots: [desk, counter],
  session: { roles: { customer: { max: 1, principal: true }, employee: { max: 3 } }, exposed: [desk, counter] },
});
`

type inboxSession struct {
	n                  *arbortest.Node
	app                string
	sid, desk, counter string
	ops, ana, sam      arbortest.Caller
}

// inboxNode opens a session of the inbox app as an operator (the
// employee p1, never refused: an operator holds no role), with a customer
// (ana) and an employee who is no operator (sam) joined.
func inboxNode(t *testing.T, opts ...arbortest.Option) inboxSession {
	t.Helper()
	n := arbortest.New(t, append([]arbortest.Option{arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("ok") })}, opts...)...)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(inboxApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"customer": {domain.AdmitAudience(domain.AudienceCustomer)},
		"employee": {domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience("staff")}}})
	s := inboxSession{n: n, app: app,
		ops: n.Identity("ops", domain.AudienceEmployee, domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminWrite),
		ana: n.Identity("ana", domain.AudienceCustomer), sam: n.Identity("sam", "staff")}
	opened := n.OpenAs(s.ops, app, nil)
	s.sid, s.desk, s.counter = opened.Session.ID, opened.Roots["desk"], opened.Roots["counter"]
	for _, j := range []struct {
		c    arbortest.Caller
		role string
	}{{s.ana, "customer"}, {s.sam, "employee"}} {
		_, err := arbortest.CallAs(j.c.Context(n.Ctx), n.App.JoinParticipant.Coord, s.sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: j.role, Name: j.c.Identity.Subject})
		require.NoError(t, err)
	}
	n.WaitQuiet(s.sid)
	return s
}

// post posts to the agent as the caller, as the agent route does.
func (s inboxSession) post(agentID string, kind domain.MessageKind, payload string, as arbortest.Caller) error {
	ctx := as.Context(s.n.Ctx)
	c, err := s.n.App.Callers.Session(ctx, s.sid)
	if err != nil {
		return err
	}
	_, err = s.n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: agentID, Kind: kind, Payload: json.RawMessage(payload)})
	s.n.Kick()
	return err
}

func (s inboxSession) say(t *testing.T, agentID, text string, as arbortest.Caller) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"text": text})
	require.NoError(t, s.post(agentID, "", string(b), as), "%s says %q", as.Identity.Subject, text)
	// one turn per message: the hooks read the batch's first
	s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool { return processedTo(r, agentID, text) && arbortest.Quiet(r) })
}

// processedTo says the agent consumed a user message carrying text.
func processedTo(r usecase.ReadLedgerResult, agentID, text string) bool {
	b, _ := json.Marshal(text)
	for _, e := range r.Entries {
		if e.Entry == "processed" && e.Kind == string(domain.KindUserMsg) && e.ToAgent == agentID && strings.Contains(string(e.Payload), `"text":`+string(b)) {
			return true
		}
	}
	return false
}

// inboxEntries is every `inbox` entry the agent emitted, in order.
func inboxEntries(r usecase.ReadLedgerResult, agentID string) []domain.InboxPayload {
	var out []domain.InboxPayload
	for _, e := range r.Entries {
		if e.Kind == domain.LedgerEventInbox && e.FromAgent == agentID && e.Entry != "message" {
			var p domain.InboxPayload
			_ = json.Unmarshal(e.Payload, &p)
			out = append(out, p)
		}
	}
	return out
}

// waitInbox waits until the agent has emitted n inbox entries.
func (s inboxSession) waitInbox(t *testing.T, agentID string, n int) usecase.ReadLedgerResult {
	t.Helper()
	return s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool { return len(inboxEntries(r, agentID)) >= n && arbortest.Quiet(r) })
}

func inboxAgent(t *testing.T, r usecase.ReadLedgerResult, id string) domain.Agent {
	t.Helper()
	for _, a := range r.Agents {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("no agent %s", id)
	return domain.Agent{}
}

// userMessagesFrom counts the user messages the agent received from a
// subject's participant (the ledger's message rows).
func userMessagesTo(r usecase.ReadLedgerResult, agentID, text string) int {
	n := 0
	for _, e := range r.Entries {
		if e.Entry == "message" && e.Kind == string(domain.KindUserMsg) && e.ToAgent == agentID && strings.Contains(string(e.Payload), text) {
			n++
		}
	}
	return n
}

// A refused role's post comes back conflict.inbox_refused with the actor's
// message, and nothing is stored; another role's post lands, and so does
// a client event from the refused role. The control is the actor's state,
// its projection and an `inbox` entry by self; a later turn (the model's)
// and a setState keep it; accept reopens.
func TestTheInboxRefusesARoleWhileTheActorStaysOpen(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "close", s.ops)
	r := s.waitInbox(t, s.desk, 1)
	got := inboxEntries(r, s.desk)
	require.Len(t, got, 1)
	assert.Equal(t, []string{"customer"}, got[0].Refuse)
	assert.Equal(t, "resolved", got[0].Reason)
	assert.Equal(t, "This conversation is closed.", got[0].Message)
	assert.Equal(t, domain.InboxBySelf, got[0].By)
	desk := inboxAgent(t, r, s.desk)
	shown := domain.Shown(desk).Inbox
	require.NotNil(t, shown, "the projection shows it")
	assert.Equal(t, []string{"customer"}, shown.Refuse)
	assert.Equal(t, domain.InboxBySelf, shown.By)
	assert.Equal(t, shown, domain.InboxOf(desk), "the fact is the actor's own state")
	assert.Equal(t, domain.AgentRunning, desk.Status, "the actor stays open")

	err := s.post(s.desk, "", `{"text":"one more thing"}`, s.ana)
	require.Error(t, err)
	assert.Equal(t, domain.CodeInboxRefused, domain.CodeOf(err))
	assert.Equal(t, "This conversation is closed.", domain.As(err).Reason)
	assert.Equal(t, 0, userMessagesTo(s.n.Ledger(s.sid), s.desk, "one more thing"), "nothing is stored")

	require.NoError(t, s.post(s.desk, domain.KindClientEvent, `{"subtype":"x.ping"}`, s.ana), "a client event from the refused role lands")
	s.say(t, s.desk, "the employee writes", s.sam)
	s.say(t, s.desk, "note", s.ops)
	r = s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool {
		return userMessagesTo(r, s.desk, "the employee writes") == 1 && userMessagesTo(r, s.desk, "note") == 1 && arbortest.Quiet(r)
	})
	desk = inboxAgent(t, r, s.desk)
	assert.Equal(t, []string{"customer"}, domain.InboxOf(desk).Refuse, "a model turn and a setState keep the control")
	assert.Equal(t, true, agentState(t, r, s.desk)["noted"])
	assert.Equal(t, []string{"customer"}, domain.Shown(desk).Inbox.Refuse)
	assert.Len(t, inboxEntries(r, s.desk), 1, "no change, no entry")

	s.say(t, s.desk, "reopen", s.sam)
	r = s.waitInbox(t, s.desk, 2)
	got = inboxEntries(r, s.desk)
	assert.Equal(t, []string{}, got[1].Refuse, "reopened: the entry says so")
	assert.Equal(t, domain.InboxBySelf, got[1].By)
	assert.Nil(t, domain.Shown(inboxAgent(t, r, s.desk)).Inbox)
	assert.Nil(t, domain.InboxOf(inboxAgent(t, r, s.desk)))
	s.say(t, s.desk, "back again", s.ana)
}

// refuse twice adds; refuse() without roles refuses every declared role
// and accept(['employee']) then reopens one; the getter reflects a verb
// called earlier in the same step; an undeclared role is refused at the
// verb.
func TestTheInboxVerbsAndTheGetter(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "close", s.ops)
	s.waitInbox(t, s.desk, 1)
	s.say(t, s.desk, "close employees", s.ops)
	r := s.waitInbox(t, s.desk, 2)
	assert.Equal(t, []string{"customer", "employee"}, inboxEntries(r, s.desk)[1].Refuse, "a second refuse adds")
	assert.Equal(t, "This conversation is closed.", inboxEntries(r, s.desk)[1].Message, "the words it was not given stay")
	err := s.post(s.desk, "", `{"text":"hello?"}`, s.sam)
	assert.Equal(t, domain.CodeInboxRefused, domain.CodeOf(err))

	s.say(t, s.desk, "reopen", s.ops)
	s.waitInbox(t, s.desk, 3)
	s.say(t, s.desk, "close all, open employees", s.ops)
	r = s.waitInbox(t, s.desk, 4)
	got := inboxEntries(r, s.desk)
	require.Len(t, got, 4, "one entry for the step: the control as it leaves it")
	assert.Equal(t, []string{"customer"}, got[3].Refuse, "every declared role, then employee reopened")
	assert.Equal(t, "Closed.", got[3].Message)
	var seen domain.InboxState
	replies := arbortest.Replies(r, s.desk)
	require.NoError(t, json.Unmarshal([]byte(replies[len(replies)-1]), &seen))
	assert.Equal(t, []string{"customer"}, seen.Refuse, "the getter reads the step's own change")
	s.say(t, s.desk, "the employee again", s.sam)

	s.say(t, s.desk, "reopen", s.ops)
	s.waitInbox(t, s.desk, 5)
	s.say(t, s.desk, "peek", s.ops)
	r = s.waitInbox(t, s.desk, 6)
	replies = arbortest.Replies(r, s.desk)
	var peek struct {
		Before int               `json:"before"`
		After  domain.InboxState `json:"after"`
	}
	require.NoError(t, json.Unmarshal([]byte(replies[len(replies)-1]), &peek))
	assert.Equal(t, 0, peek.Before, "open: an empty list")
	assert.Equal(t, []string{"customer"}, peek.After.Refuse)
	assert.Equal(t, domain.InboxBySelf, peek.After.By)
	assert.False(t, peek.After.At.IsZero())

	s.say(t, s.desk, "bad", s.ops)
	r = s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool {
		rs := arbortest.Replies(r, s.desk)
		return len(rs) > 0 && strings.HasPrefix(rs[len(rs)-1], "refused: ")
	})
	replies = arbortest.Replies(r, s.desk)
	assert.Contains(t, replies[len(replies)-1], `"admin" is not a role the app declares`)
	assert.Len(t, inboxEntries(r, s.desk), 6, "nothing changed")
}

// A plain actor root refuses as an agent does: its receive calls the
// verbs and reads ctx.actor.inbox; the control is the platform's key of its
// state, never shown to its ctx.state, and kept in the projection beside
// what the actor returns.
func TestAPlainActorRefusesAsAnAgentDoes(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.counter, "close", s.ops)
	r := s.waitInbox(t, s.counter, 1)
	got := inboxEntries(r, s.counter)
	assert.Equal(t, []string{"customer"}, got[0].Refuse)
	assert.Equal(t, domain.InboxBySelf, got[0].By)
	counter := inboxAgent(t, r, s.counter)
	assert.Equal(t, []string{"customer"}, domain.InboxOf(counter).Refuse)
	var projection map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(counter.Projection, &projection))
	assert.JSONEq(t, `1`, string(projection["n"]), "what the actor returned")
	assert.Equal(t, []string{"customer"}, domain.Shown(counter).Inbox.Refuse, "beside the control")
	replies := arbortest.Replies(r, s.counter)
	require.Len(t, replies, 1)
	assert.Contains(t, replies[0], `"refuse":["customer"]`, "the getter reads the step's own change")

	err := s.post(s.counter, "", `{"text":"hi"}`, s.ana)
	assert.Equal(t, domain.CodeInboxRefused, domain.CodeOf(err))
	assert.Equal(t, "Closed.", domain.As(err).Reason)

	s.say(t, s.counter, "count", s.sam)
	r = s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool {
		return len(arbortest.Replies(r, s.counter)) == 2 && arbortest.Quiet(r)
	})
	counter = inboxAgent(t, r, s.counter)
	assert.JSONEq(t, `{"n":2,"arbor":{"inbox":`+string(mustJSON(t, domain.InboxOf(counter)))+`}}`, string(counter.State),
		"its own state and the platform's key, which its receive never saw")
	assert.Equal(t, []string{"customer"}, domain.Shown(counter).Inbox.Refuse, "a new projection keeps the control")

	s.say(t, s.counter, "reopen", s.ops)
	r = s.waitInbox(t, s.counter, 2)
	counter = inboxAgent(t, r, s.counter)
	assert.Nil(t, domain.InboxOf(counter))
	assert.JSONEq(t, `{"n":3}`, string(counter.State))
	assert.JSONEq(t, `{"n":3}`, string(counter.Projection))
	s.say(t, s.counter, "hello again", s.ana)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

// The operator's route sets the whole list through the actor's own step
// (an inbox message the host applies with no model call), by operator; the
// CLI leaf prints what it asked; a parked actor refuses the write.
func TestTheOperatorSetsTheInboxThroughTheActorsStep(t *testing.T) {
	s := inboxNode(t)
	asked, replied := len(s.n.Model.Requests()), len(arbortest.Replies(s.n.Ledger(s.sid), s.desk))
	post := func(path, body, token string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(s.n.Ctx, http.MethodPost, s.n.URL()+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res, err := s.n.Server().Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	path := "/v1/apps/" + s.app + "/sessions/" + s.sid + "/agents/" + s.desk + "/inbox"
	code, body := post(path, `{"refuse":"all","reason":"handed off","message":"A person will write to you."}`, s.ops.Token)
	require.Equal(t, http.StatusAccepted, code, body)
	assert.Contains(t, body, `"refuse":["customer","employee"]`)
	s.n.Kick()
	r := s.waitInbox(t, s.desk, 1)
	got := inboxEntries(r, s.desk)
	assert.Equal(t, domain.InboxPayload{AgentID: s.desk, Refuse: []string{"customer", "employee"}, Reason: "handed off", Message: "A person will write to you.", By: domain.InboxByOperator, At: got[0].At}, got[0])
	assert.Equal(t, domain.InboxByOperator, domain.Shown(inboxAgent(t, r, s.desk)).Inbox.By)
	assert.Equal(t, asked, len(s.n.Model.Requests()), "no model call")
	assert.Len(t, arbortest.Replies(r, s.desk), replied, "the actor's receive did not run")
	err := s.post(s.desk, "", `{"text":"hello?"}`, s.sam)
	assert.Equal(t, domain.CodeInboxRefused, domain.CodeOf(err))

	code, body = post(path, `{"refuse":["admin"]}`, s.ops.Token)
	assert.Equal(t, http.StatusBadRequest, code, body)
	assert.Contains(t, body, `"field":"refuse[0]"`)
	code, _ = post(path, `{"refuse":"all"}`, s.sam.Token)
	assert.Equal(t, http.StatusForbidden, code, "an operator's")

	arborCLI := func(args ...string) (string, error) {
		t.Helper()
		root := cli.NewRoot()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(io.Discard)
		root.SetArgs(append([]string{"--server", s.n.URL(), "--token", s.ops.Token, "admin", "session", "inbox", "--session", s.sid, "--agent", s.desk}, args...))
		err := root.ExecuteContext(s.n.Ctx)
		return out.String(), err
	}
	out, err := arborCLI("--refuse", "customer", "--message", "Closed for now.")
	require.NoError(t, err, out)
	assert.Contains(t, out, "refuses customer")
	assert.Contains(t, out, "Closed for now.")
	s.n.Kick()
	r = s.waitInbox(t, s.desk, 2)
	assert.Equal(t, []string{"customer"}, inboxEntries(r, s.desk)[1].Refuse, "the whole list, replaced")
	assert.Equal(t, "", inboxEntries(r, s.desk)[1].Reason, "and the words with it")
	s.say(t, s.desk, "the employee is back", s.sam)

	out, err = arborCLI("--accept", "--json")
	require.NoError(t, err, out)
	var res usecase.SetInboxResult
	require.NoError(t, json.Unmarshal([]byte(out), &res), out)
	assert.Equal(t, []string{}, res.Inbox.Refuse)
	s.n.Kick()
	r = s.waitInbox(t, s.desk, 3)
	assert.Nil(t, domain.Shown(inboxAgent(t, r, s.desk)).Inbox)
	_, err = arborCLI("--accept", "--refuse", "customer")
	assert.Error(t, err, "--accept or --refuse")

	out, err = cliShow(t, s)
	require.NoError(t, err, out)
	assert.NotContains(t, out, "refuses")
}

func cliShow(t *testing.T, s inboxSession) (string, error) {
	t.Helper()
	root := cli.NewRoot()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"--server", s.n.URL(), "--token", s.ops.Token, "session", "get", "--session", s.sid})
	err := root.ExecuteContext(s.n.Ctx)
	return out.String(), err
}

// `arbor session get` prints each actor's control.
func TestSessionGetPrintsTheInbox(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "close", s.ops)
	s.waitInbox(t, s.desk, 1)
	out, err := cliShow(t, s)
	require.NoError(t, err, out)
	assert.Contains(t, out, "inbox: desk ("+s.desk+") refuses customer, by self: This conversation is closed.")
}

// A resumed turn keeps the fact: the step that set it lost once, the turn
// runs again and the control is committed once.
func TestAResumedTurnKeepsTheInbox(t *testing.T) {
	coord := memory.NewCoordinationStore()
	s := inboxNode(t, arbortest.WithArborOptions(arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
	var fired atomic.Bool
	coord.FailCommitWhen(func(c domain.StepCommit) bool {
		for _, x := range c.Out.Send {
			if c.AgentID == s.desk && x.Type == domain.LedgerEventInbox && !fired.Load() {
				fired.Store(true)
				return true
			}
		}
		return false
	}, errors.New("the node died here"))
	s.say(t, s.desk, "close", s.ops)
	r := s.waitInbox(t, s.desk, 1)
	require.True(t, fired.Load(), "the step that set it was lost once")
	assert.Len(t, inboxEntries(r, s.desk), 1)
	assert.Equal(t, []string{"customer"}, domain.InboxOf(inboxAgent(t, r, s.desk)).Refuse)
	s.say(t, s.desk, "later", s.sam)
	r = s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool {
		return userMessagesTo(r, s.desk, "later") == 1 && arbortest.Quiet(r)
	})
	assert.Equal(t, []string{"customer"}, domain.InboxOf(inboxAgent(t, r, s.desk)).Refuse, "the next turn keeps it")
	err := s.post(s.desk, "", `{"text":"hi"}`, s.ana)
	assert.Equal(t, domain.CodeInboxRefused, domain.CodeOf(err))
}

// A fork keeps it: the forked actor refuses what its origin refused.
func TestAForkKeepsTheInbox(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "close", s.ops)
	s.waitInbox(t, s.desk, 1)
	rest := s.n.WaitAtRest(s.sid)
	at := rest.Entries[len(rest.Entries)-1].Pos
	ops := arbortest.Caller{Identity: domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee,
		Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}}}
	fork, err := arbortest.CallAs(ops.Context(s.n.Ctx), s.n.App.Stores.Coord, s.sid, "", s.n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at, Replay: true})
	require.NoError(t, err, "%+v", domain.As(err))
	forked := fork.Agents[s.desk]
	require.NotEmpty(t, forked)
	r := s.n.WaitAtRest(fork.Session.ID)
	a := inboxAgent(t, r, forked)
	require.NotNil(t, domain.InboxOf(a))
	assert.Equal(t, []string{"customer"}, domain.InboxOf(a).Refuse)
	assert.Equal(t, []string{"customer"}, domain.Shown(a).Inbox.Refuse)
}

// A refused post is counted on the control (docs/2026-11-08-design-console-views.md §5,
// says.refused): the door records each refusal and the actor's next step
// counts it on its own state, the last one's role and time beside the
// count, with no `inbox` entry (the control did not change) and no turn
// of the model; the actor's own words never see it. Accepting everyone
// again ends the control and its tally.
func TestTheInboxCountsWhatItRefused(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "close", s.ops)
	replied := len(arbortest.Replies(s.waitInbox(t, s.desk, 1), s.desk))
	var r usecase.ReadLedgerResult
	for i, text := range []string{"one", "two"} {
		err := s.post(s.desk, "", `{"text":"`+text+`"}`, s.ana)
		require.Equal(t, domain.CodeInboxRefused, domain.CodeOf(err))
		// each counted before the next: a refusal while a record waits
		// records nothing more (usecase's TestPostMessage_RefusedByTheInboxControl)
		r = s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool {
			in := domain.InboxOf(inboxAgent(t, r, s.desk))
			return in != nil && in.Refused != nil && in.Refused.Count == int64(i+1) && arbortest.Quiet(r)
		})
	}
	desk := inboxAgent(t, r, s.desk)
	got := domain.InboxOf(desk).Refused
	assert.Equal(t, "customer", got.Role)
	assert.False(t, got.At.IsZero())
	assert.Equal(t, got, domain.Shown(desk).Inbox.Refused, "the projection shows the tally")
	assert.Equal(t, []string{"customer"}, domain.InboxOf(desk).Refuse, "the control stands as it was")
	assert.Len(t, inboxEntries(r, s.desk), 1, "a count is no change of the control")
	assert.Len(t, arbortest.Replies(r, s.desk), replied, "no turn of the model: no reply since close's")

	s.say(t, s.desk, "reopen", s.ops)
	r = s.waitInbox(t, s.desk, 2)
	assert.Nil(t, domain.InboxOf(inboxAgent(t, r, s.desk)), "accepting everyone ends the control and its tally")
}
