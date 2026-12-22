package arbor_test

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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// The relay through a whole node (docs/model.md §3 "The relay"): a root
// relay re-emits each message to the audience it calls for, each
// participant reads what it may, a reader hears everything but its own
// sends, a writer's send lands, the inbox control turns a role away, and a
// relay a parent spawns is exposed, takes posts and reports its summary on
// its close.

const relayApp = `import { agent, bundle, relay, type JsonObject } from '@arbor/sdk';

// The coach reads and writes the lobby: it keeps what it heard in its
// state and, asked for a word, sends a note for the staff. No model call.
const coach = agent('coach', { instructions: 'You coach the staff.' })
  .wake('chat')
  .hooks({
    beforeTurn: (ctx) => {
      const state = ctx.agent.state as JsonObject;
      const heard = [...((state['heard'] as string[] | undefined) ?? [])];
      for (const m of ctx.messages) {
        if (m.kind !== 'wiretap') continue;
        const tap = m.payload as { kind: string; payload: { text?: string } };
        heard.push(tap.kind + ':' + (tap.payload.text ?? ''));
        if (tap.payload.text === 'coach, a word') ctx.send('lobby', 'note', { text: 'the coach suggests patience' });
      }
      ctx.setState({ ...state, heard });
      return ctx.answer('');
    },
  });

const lobby = relay('lobby', {
  roles: ['customer', 'employee'],
  messages: {
    text: {},
    note: { for: { role: 'employee' } },
    whisper: { for: { participant: 'to' } },
    shout: { for: { role: 'employee' } },
  },
  readers: [coach],
  writers: [coach],
  state: { count: 0 },
}).hooks({
  admit: (_ctx, m) => (m.body['text'] === 'drop me' ? false : m.kind === 'aside' ? true : undefined),
  audience: (_ctx, m) => (m.kind === 'shout' ? { role: 'customer' } : undefined),
  present: (_ctx, m) => (String(m.body['text']).includes('secret') ? { ...m, body: { ...m.body, text: '[redacted]' } } : undefined),
  onMessage: (ctx, m) => {
    ctx.state['count'] = (ctx.state['count'] as number) + 1;
    if (m.body['text'] === '/close') ctx.refuse(['customer'], { message: 'The lobby is closed.' });
    if (m.body['text'] === '/open') ctx.accept(['customer']);
  },
});

// A breakout a desk spawns for a customer and an employee, closed on /done.
const breakout = relay('breakout', { roles: ['customer', 'employee'], messages: { text: {} }, state: { said: 0 } }).hooks({
  onMessage: (ctx) => { ctx.state['said'] = (ctx.state['said'] as number) + 1; },
  summary: (ctx) => ({ said: ctx.state['said'] }),
});

const desk = agent('desk', { instructions: 'You run the desk.' })
  .wake('chat')
  .participants(['customer', 'employee'])
  .subagents(breakout)
  .hooks({
    report: (ctx) => {
      for (const m of ctx.messages) {
        if (m.kind === 'child_report') ctx.setState({ ...(ctx.agent.state as JsonObject), report: (m.payload as { value?: never }).value ?? null });
      }
    },
    beforeTurn: (ctx) => {
      const state = ctx.agent.state as JsonObject;
      for (const m of ctx.messages) {
        if (m.kind !== 'user_msg') continue;
        if (m.payload.text === '/breakout') {
          const child = ctx.spawn('breakout', {}, { name: 'breakout' });
          ctx.setState({ ...state, breakout: child.id });
          return ctx.answer('opened ' + child.id);
        }
        if (m.payload.text === '/done' && typeof state['breakout'] === 'string') {
          ctx.terminate(state['breakout']);
          return ctx.answer('closing');
        }
      }
      return ctx.answer('');
    },
  });

export default bundle({
  app: 'relay',
  roots: [lobby, coach, desk],
  session: { roles: { customer: { max: 2, principal: true }, employee: { max: 3 } }, exposed: [lobby, desk] },
});
`

type relaySession struct {
	n                  *arbortest.Node
	app, sid           string
	lobby, coach, desk string
	ops, ana, bo, sam  arbortest.Caller
	seat               map[string]string // subject → participant id
}

// relayNode opens a session of the relay app as an operator (the employee
// p1, a ledger reader), with two customers (ana, bo) and an employee who
// is no operator (sam) joined.
func relayNode(t *testing.T, opts ...arbortest.Option) relaySession {
	return relayNodeOf(t, relayApp, opts...)
}

// relayNodeOf is relayNode over another app of the same roots and roles.
func relayNodeOf(t *testing.T, src string, opts ...arbortest.Option) relaySession {
	t.Helper()
	n := arbortest.New(t, append([]arbortest.Option{arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("ok") })}, opts...)...)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(src)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"customer": {domain.AdmitAudience(domain.AudienceCustomer)},
		"employee": {domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience("staff")}}})
	s := relaySession{n: n, app: app, seat: map[string]string{},
		ops: n.Identity("ops", domain.AudienceEmployee, domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead, domain.ScopeAdminWrite),
		ana: n.Identity("ana", domain.AudienceCustomer), bo: n.Identity("bo", domain.AudienceCustomer), sam: n.Identity("sam", "staff")}
	opened := n.OpenAs(s.ops, app, nil)
	s.sid, s.lobby, s.coach, s.desk = opened.Session.ID, opened.Roots["lobby"], opened.Roots["coach"], opened.Roots["desk"]
	for _, j := range []struct {
		c    arbortest.Caller
		role string
	}{{s.ana, "customer"}, {s.bo, "customer"}, {s.sam, "employee"}} {
		p, err := arbortest.CallAs(j.c.Context(n.Ctx), n.App.JoinParticipant.Coord, s.sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: j.role, Name: j.c.Identity.Subject})
		require.NoError(t, err)
		s.seat[j.c.Identity.Subject] = p.ID
	}
	n.WaitQuiet(s.sid)
	return s
}

// post posts a user message with payload to the agent as the caller.
func (s relaySession) post(agentID string, payload map[string]any, as arbortest.Caller) error {
	ctx := as.Context(s.n.Ctx)
	c, err := s.n.App.Callers.Session(ctx, s.sid)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(payload)
	_, err = s.n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: agentID, Payload: b})
	s.n.Kick()
	return err
}

// say posts one message of a kind to the lobby and waits until the lobby
// has consumed it and the session is quiet.
func (s relaySession) say(t *testing.T, kind, text string, as arbortest.Caller, extra ...string) {
	t.Helper()
	p := map[string]any{"kind": kind, "text": text}
	for i := 0; i+1 < len(extra); i += 2 {
		p[extra[i]] = extra[i+1]
	}
	require.NoError(t, s.post(s.lobby, p, as), "%s says %q", as.Identity.Subject, text)
	s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool { return processedTo(r, s.lobby, text) && arbortest.Quiet(r) })
}

// relayed is what the caller reads of the lobby's re-emissions on the
// outbox read: "<kind>:<text>" each, in order.
func (s relaySession) relayed(as arbortest.Caller) []string {
	var out []string
	for _, e := range s.n.Outbox(s.sid, as) {
		if e.Entry != domain.OutsideEmitted || e.Agent != s.lobby {
			continue
		}
		var p struct{ Text string }
		_ = json.Unmarshal(e.Payload, &p)
		out = append(out, e.Kind+":"+p.Text)
	}
	return out
}

// emitted is the lobby's outbox entries on the ledger, "<kind>:<text>".
func emitted(r usecase.ReadLedgerResult, agentID string) []string {
	var out []string
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.FromAgent == agentID {
			var p struct{ Text string }
			_ = json.Unmarshal(e.Payload, &p)
			out = append(out, e.Kind+":"+p.Text)
		}
	}
	return out
}

// Each kind reaches the audience it declares: a text everyone, a note the
// staff and no customer, a whisper its one target; an undeclared kind and
// one admit drops are re-emitted to nobody, and the ledger holds exactly
// the re-emissions.
func TestARelayReEmitsEachMessageToItsAudience(t *testing.T) {
	s := relayNode(t)
	s.say(t, "text", "hello all", s.ana)
	s.say(t, "note", "vip customer", s.sam)
	s.say(t, "whisper", "psst bo", s.ana, "to", s.seat["bo"])
	s.say(t, "shout", "undeclared? no: shout is declared", s.sam)
	s.say(t, "yell", "undeclared kind", s.ana)
	s.say(t, "text", "drop me", s.ana)

	r := s.n.WaitQuiet(s.sid)
	assert.Equal(t, []string{"text:hello all", "note:vip customer", "whisper:psst bo", "shout:undeclared? no: shout is declared"}, emitted(r, s.lobby),
		"the ledger: one re-emission per admitted message, none for the undeclared kind or the dropped one")

	assert.Equal(t, []string{"text:hello all", "shout:undeclared? no: shout is declared"}, s.relayed(s.ana), "ana reads the text and the shout the audience hook gave the customers, not the note, not bo's whisper")
	assert.Equal(t, []string{"text:hello all", "whisper:psst bo", "shout:undeclared? no: shout is declared"}, s.relayed(s.bo), "bo reads the text, his whisper and the shout")
	assert.Equal(t, []string{"text:hello all", "note:vip customer"}, s.relayed(s.sam), "the employee reads the text and the note; the audience hook sent the shout to the customers instead of its declared employees")

	// every re-emission says who said it and the message it was
	for _, e := range r.Entries {
		if e.Entry != "outbox" || e.FromAgent != s.lobby || e.Kind != "note" {
			continue
		}
		var p struct {
			From       map[string]string `json:"from"`
			MessageID  string            `json:"message_id"`
			MessagePos int64             `json:"message_pos"`
		}
		require.NoError(t, json.Unmarshal(e.Payload, &p))
		assert.Equal(t, map[string]string{"participant": s.seat["sam"], "role": "employee"}, p.From)
		assert.NotEmpty(t, p.MessageID)
		assert.NotZero(t, p.MessagePos)
	}
}

// present changes what is re-emitted; who said it is still carried.
func TestARelaysPresentHookRedactsAndKeepsTheSpeaker(t *testing.T) {
	s := relayNode(t)
	s.say(t, "text", "my secret is 1234", s.ana)
	r := s.n.WaitQuiet(s.sid)
	assert.Equal(t, []string{"text:[redacted]"}, emitted(r, s.lobby))
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.FromAgent == s.lobby {
			var p struct {
				From map[string]string `json:"from"`
			}
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			assert.Equal(t, map[string]string{"participant": s.seat["ana"], "role": "customer"}, p.From)
		}
	}
	assert.NotContains(t, strings.Join(s.relayed(s.bo), " "), "1234")
}

// The reader hears every kind the relay re-emits and never its own send;
// the writer's send lands and reaches the staff (a note).
func TestARelaysReaderHearsAllButItsOwnAndItsWriterLands(t *testing.T) {
	s := relayNode(t)
	s.say(t, "text", "hello all", s.ana)
	s.say(t, "note", "vip customer", s.sam)
	s.say(t, "whisper", "psst bo", s.ana, "to", s.seat["bo"])
	s.say(t, "text", "coach, a word", s.sam)
	r := s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool {
		return strings.Contains(strings.Join(emitted(r, s.lobby), "|"), "the coach suggests patience") && arbortest.Quiet(r)
	})
	r = s.n.WaitQuiet(s.sid)
	assert.Equal(t, []string{"text:hello all", "note:vip customer", "whisper:psst bo", "text:coach, a word", "note:the coach suggests patience"}, emitted(r, s.lobby))

	state := agentState(t, r, s.coach)
	assert.Equal(t, []any{"text:hello all", "note:vip customer", "whisper:psst bo", "text:coach, a word"}, state["heard"],
		"the coach hears every kind, the whisper too (an actor is inside the forest), and never its own note")

	// the coach's note is the coach's, for the staff
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.FromAgent == s.lobby && strings.Contains(string(e.Payload), "patience") {
			var p struct {
				From map[string]string `json:"from"`
			}
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			assert.Equal(t, map[string]string{"actor": s.coach, "definition": "coach"}, p.From)
		}
	}
	assert.Contains(t, s.relayed(s.sam), "note:the coach suggests patience")
	assert.NotContains(t, s.relayed(s.ana), "note:the coach suggests patience")
	assert.Empty(t, emitted(r, s.coach), "the coach says nothing outside: its reply is its own, and it gave none")
}

// onMessage's refuse turns the customer's next post away; accept takes it again.
func TestARelaysOnMessageRefusesACustomer(t *testing.T) {
	s := relayNode(t)
	s.say(t, "text", "/close", s.sam)
	err := s.post(s.lobby, map[string]any{"kind": "text", "text": "let me in"}, s.ana)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInboxRefused), "%v", err)
	assert.Contains(t, domain.As(err).Reason, "The lobby is closed.")
	s.say(t, "text", "/open", s.sam)
	s.say(t, "text", "back in", s.ana)
	assert.Contains(t, s.relayed(s.bo), "text:back in")
}

// A post to a relay is seen by its poster alone (a ledger reader still
// reads every one): the re-emission is how anyone else sees it, so a note
// or a whisper is not undone by the post itself. On the outbox read.
func TestAPostToARelayIsSeenByItsPosterOnTheOutboxRead(t *testing.T) {
	s := relayNode(t)
	s.say(t, "note", "staff only", s.sam)
	s.say(t, "whisper", "for bo", s.sam, "to", s.seat["bo"])
	s.say(t, "text", "said by ana", s.ana)
	s.say(t, "text", "drop me", s.ana)

	posted := func(as arbortest.Caller) []string {
		var out []string
		for _, e := range s.n.Outbox(s.sid, as) {
			if e.Entry == domain.OutsidePosted && e.Agent == s.lobby {
				var p struct{ Text string }
				_ = json.Unmarshal(e.Payload, &p)
				out = append(out, p.Text)
			}
		}
		return out
	}
	assert.Equal(t, []string{"said by ana", "drop me"}, posted(s.ana), "ana reads her own posts, the dropped one too, and nobody else's")
	assert.Empty(t, posted(s.bo), "bo posted nothing: he reads no post, only what the relay re-emits")
	assert.Equal(t, []string{"staff only", "for bo"}, posted(s.sam), "sam reads his own")
	assert.Equal(t, []string{"staff only", "for bo", "said by ana", "drop me"}, posted(s.ops), "a ledger reader reads every post")
	assert.Equal(t, []string{"text:said by ana"}, s.relayed(s.ana), "and ana reads her text's re-emission beside her post")
}

// The same on a follow: a customer following the session never receives
// another participant's note or whisper as a posted frame, and does
// receive their own.
func TestAPostToARelayIsSeenByItsPosterOnAFollow(t *testing.T) {
	s := relayNode(t)
	s.say(t, "note", "staff only", s.sam)
	s.say(t, "whisper", "for bo", s.sam, "to", s.seat["bo"])
	s.say(t, "whisper", "ana to sam", s.ana, "to", s.seat["sam"])
	s.say(t, "text", "the end", s.sam)

	frames := followUntil(t, s.n, s.app, s.sid, s.ana.Token, "the end")
	var posted, relayed []string
	for _, f := range frames {
		var p struct{ Text string }
		_ = json.Unmarshal(f.Payload, &p)
		switch {
		case f.Entry == domain.OutsidePosted:
			posted = append(posted, p.Text)
		case f.Entry == domain.OutsideEmitted && f.Agent == s.lobby:
			relayed = append(relayed, f.Kind+":"+p.Text)
		}
	}
	assert.Equal(t, []string{"ana to sam"}, posted, "ana's follow carries her own post and no one else's")
	assert.Equal(t, []string{"text:the end"}, relayed, "nor the note, nor the whispers to others")
}

// followUntil follows the session's outbox as the token's holder until an
// entry carrying text arrives, and returns every entry frame.
func followUntil(t *testing.T, n *arbortest.Node, app, sid, token, text string) []domain.OutsideEntry {
	t.Helper()
	ctx, cancel := context.WithTimeout(n.Ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.URL()+"/v1/apps/"+app+"/sessions/"+sid+"/outbox?follow=true&limit=64&poll=50ms", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := n.Server().Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)
	var out []domain.OutsideEntry
	event := ""
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: ") && event == "entry":
			var e struct {
				Entry   string          `json:"entry"`
				Agent   string          `json:"agent"`
				Kind    string          `json:"kind"`
				Payload json.RawMessage `json:"payload"`
			}
			require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &e))
			out = append(out, domain.OutsideEntry{Entry: e.Entry, Agent: e.Agent, Kind: e.Kind, Payload: e.Payload})
			if e.Entry == domain.OutsideEmitted && strings.Contains(string(e.Payload), text) {
				return out
			}
		}
	}
	t.Fatalf("the follow ended before %q arrived (%d frames)", text, len(out))
	return nil
}

// A relay a parent spawns is exposed, takes a customer's post, re-emits it
// to the session's participants, and its close reports its summary to the
// parent, which reads it in its report hook.
func TestASpawnedRelayTakesPostsAndReportsItsSummary(t *testing.T) {
	s := relayNode(t)
	require.NoError(t, s.post(s.desk, map[string]any{"text": "/breakout"}, s.sam))
	r := s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool { return agentNamed(r, "breakout") != nil && arbortest.Quiet(r) })
	child := agentNamed(r, "breakout")
	require.NotNil(t, child)
	assert.True(t, domain.IsExposed(*child), "a spawned relay is exposed")
	assert.Equal(t, s.desk, child.ParentID)

	require.NoError(t, s.post(child.ID, map[string]any{"kind": "text", "text": "in the breakout"}, s.ana))
	require.NoError(t, s.post(child.ID, map[string]any{"kind": "text", "text": "me too"}, s.sam))
	r = s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool { return len(emitted(r, child.ID)) == 2 && arbortest.Quiet(r) })
	assert.Equal(t, []string{"text:in the breakout", "text:me too"}, emitted(r, child.ID))
	var bo []string
	for _, e := range s.n.Outbox(s.sid, s.bo) {
		if e.Entry == domain.OutsideEmitted && e.Agent == child.ID {
			bo = append(bo, e.Kind)
		}
	}
	assert.Equal(t, []string{"text", "text"}, bo, "the breakout speaks to the session's participants on the desk's surface")

	require.NoError(t, s.post(s.desk, map[string]any{"text": "/done"}, s.sam))
	r = s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool {
		_, ok := agentState(t, r, s.desk)["report"]
		return ok && arbortest.Quiet(r)
	})
	assert.Equal(t, map[string]any{"said": float64(2)}, agentState(t, r, s.desk)["report"], "the desk's report hook read the breakout's summary")
	assert.Equal(t, domain.AgentClosed, agentNamed(r, "breakout").Status)
	for _, e := range s.n.Outbox(s.sid, s.ana) {
		assert.NotEqual(t, string(domain.KindChildReport), e.Kind, "the report is the parent's, for no participant")
	}
}

// The session read and `arbor session get` say which actors are relays.
func TestSessionGetSaysRelay(t *testing.T) {
	s := relayNode(t)
	code, body := arbortest.HTTPGet(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid, s.ops.Token)
	require.Equal(t, http.StatusOK, code, body)
	var read struct {
		Agents []struct {
			ID    string `json:"id"`
			Relay bool   `json:"relay"`
		} `json:"agents"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &read))
	for _, a := range read.Agents {
		assert.Equal(t, a.ID == s.lobby, a.Relay, "agent %s", a.ID)
	}

	root := cli.NewRoot()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"--server", s.n.URL(), "--token", s.ops.Token, "session", "get", "--session", s.sid})
	require.NoError(t, root.ExecuteContext(s.n.Ctx), out.String())
	assert.Contains(t, out.String(), "relay: lobby ("+s.lobby+"), running")
}

// A fork keeps the relay's state, as it keeps any actor's.
func TestAForkKeepsARelaysState(t *testing.T) {
	s := relayNode(t)
	s.say(t, "text", "one", s.ana)
	s.say(t, "text", "two", s.bo)
	r := s.n.WaitQuiet(s.sid)
	at := r.Entries[len(r.Entries)-1].Pos
	for i := len(r.Entries) - 1; i >= 0; i-- {
		if r.Entries[i].ForkPoint {
			at = r.Entries[i].Pos
			break
		}
	}
	fork, err := arbortest.CallAs(arbortest.Caller{Identity: arbortest.Service}.Context(s.n.Ctx), s.n.App.ForkSession.Coord, s.sid, "", s.n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at, Replay: true})
	require.NoError(t, err)
	forked, err := s.n.App.Stores.Coord.GetAgent(s.n.Ctx, fork.Agents[s.lobby])
	require.NoError(t, err)
	assert.JSONEq(t, `{"count":2}`, string(forked.State))
}

// agentNamed is the session's agent of that name, nil when none.
func agentNamed(r usecase.ReadLedgerResult, name string) *domain.Agent {
	for i := range r.Agents {
		if r.Agents[i].Name == name {
			return &r.Agents[i]
		}
	}
	return nil
}
