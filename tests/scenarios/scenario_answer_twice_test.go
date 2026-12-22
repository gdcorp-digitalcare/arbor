package scenarios_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// A held call answered twice before the agent's next step commits
// (docs/held-calls.md H1). Two answers to one held client call reach the
// door before any turn takes either: node one holds the call and is
// stopped, both answers are posted through its edge (POST
// …/agents/{agent}/calls/{call}) or its post use case while nothing runs,
// and node two, on the same stores, takes what landed. Each case states
// what each poster gets, what the inbox holds, what the calls read lists,
// what the agent sees (its model's next request, which its reply repeats),
// what the ledger holds after, in order, and what an answer gets once the
// step committed.
//
// The contract (docs/model.md §"Held calls", docs/quality-report.md
// CALL-1, CALL-7): the first answer the door takes wins and is the only
// one that lands (its message id is the call's, usecase.CallAnswerID); the
// same poster giving the same answer again (its content as the door
// normalises it, not its bytes) is a repeat, 202 with the stored message;
// any other answer, a different one from anyone or the same one from
// another poster, is refused conflict.no_pending_call with the detail
// already_answered, telling who answered only to a caller who reads the
// ledger.

// answerTwiceApp's desk asks a player for a delivery slot (a client tool
// addressed to the role player, so Ana and Bo may both answer it), then
// says which slot it booked. Only the user's message wakes it (the chat
// preset's timing, with on): the join notices queue and come with it. Under
// the preset a turn on the joins alone could run first, call the tool
// before the user's message was posted, and the model, reading that message
// after its call, would ask again once the call was answered.
const answerTwiceApp = `import { agent, bundle, clientTool, wakePresets } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You book deliveries.' })
  .wake({ ...wakePresets.chat, on: ['user_msg'] })
  .participants(['host', 'player'])
  .tool(clientTool({
    name: 'pick_slot',
    description: 'Ask a player for a delivery slot.',
    params: { type: 'object' },
    to: { role: 'player' },
  }));

export default bundle({
  app: 'answertwice',
  roots: [desk],
  session: { roles: { host: { max: 1, principal: true }, player: { max: 4 } }, exposed: [desk] },
});
`

// answerTwiceModel asks for a slot, then books what the call's result
// says: the reply is the answer the agent saw.
func answerTwiceModel(req model.Request) scripted.Reply {
	if scripted.CalledSinceUser(req, "pick_slot") {
		return scripted.Text("booked " + scripted.LastOutput(req))
	}
	return scripted.Calls(scripted.Call{Name: "pick_slot", Args: map[string]any{}})
}

// answerTwiceIDs are UUID-form ids that differ per node, so two nodes on
// one store never mint the same.
type answerTwiceIDs struct {
	mu   sync.Mutex
	node int
	n    uint64
}

func (g *answerTwiceIDs) NewID() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	return fmt.Sprintf("00000000-0000-4000-%04d-%012d", 7000+g.node, g.n)
}

// sharedStores is the options both nodes of a case boot with: one set of
// stores, so node two takes what node one left.
type sharedStores func(t *testing.T) []arbor.Option

// memoryShared is the in-memory kernel, ephemeral and artifact stores and
// one catalog (the in-memory catalog is per node unless handed in).
func memoryShared(*testing.T) []arbor.Option {
	return []arbor.Option{
		arbor.WithStores(memory.NewCoordinationStore(), memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
		arbor.WithCatalog(catmem.New()),
	}
}

// sqliteShared is one SQLite file (the catalog in it) beside the
// in-memory ephemeral and artifact stores.
func sqliteShared(t *testing.T) []arbor.Option {
	s := arbortest.OpenSQLite(t, "")
	t.Cleanup(func() { _ = s.Close() })
	return []arbor.Option{arbor.WithStores(s, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)}
}

func TestAHeldCallAnsweredTwiceInMemory(t *testing.T) { runAnswerTwice(t, memoryShared) }

func TestAHeldCallAnsweredTwiceOnSQLite(t *testing.T) { runAnswerTwice(t, sqliteShared) }

// twicePost is one answer: who posts it, its result, and how: over the
// route (with an Idempotency-Key header when key is set), or through the
// post use case under a message id the caller names (the route takes
// none).
type twicePost struct {
	who    string // ana, bo (players), ops (an operator)
	slot   string
	result string // the result's JSON as sent, in place of {"slot": slot}
	key    string // the Idempotency-Key header, over the route
	actFor string // through the use case, as the service acting for this player (a delegated identity)
	id     string // a message id, through the use case
}

func (p twicePost) body() string {
	if p.result != "" {
		return `{"result":` + p.result + `}`
	}
	return fmt.Sprintf(`{"result":{"slot":%q}}`, p.slot)
}

func (p twicePost) resultJSON() string {
	if p.result != "" {
		return p.result
	}
	return fmt.Sprintf(`{"slot":%q}`, p.slot)
}

// twiceCase is one case and what the second post gets.
type twiceCase struct {
	name  string
	posts [2]twicePost
	// repeat: the second post is the first's repeat (202, the stored
	// message); otherwise it is refused already_answered
	repeat bool
	// named: the refusal names who answered (the refused caller reads the
	// ledger)
	named bool
	// own: the second poster is the first answer's answerer (its by): it
	// is told it answered already and its first answer stands
	own bool
}

func twiceCases() []twiceCase {
	ana := func(slot string) twicePost { return twicePost{who: "ana", slot: slot} }
	return []twiceCase{
		{name: "TheSameBodyTwice", posts: [2]twicePost{ana("tuesday"), ana("tuesday")}, repeat: true},
		{name: "TheSameAnswerReserialised", posts: [2]twicePost{{who: "ana", result: `{"slot":"tuesday","n":1}`}, {who: "ana", result: ` { "n" : 1.0, "slot":"tuesday" } `}}, repeat: true},
		{name: "TheSameBodyUnderOneIdempotencyKey", posts: [2]twicePost{{who: "ana", slot: "tuesday", key: "k-1"}, {who: "ana", slot: "tuesday", key: "k-1"}}, repeat: true},
		{name: "TheSameBodyUnderOneMessageID", posts: [2]twicePost{{who: "ana", slot: "tuesday", id: "answer-1"}, {who: "ana", slot: "tuesday", id: "answer-1"}}, repeat: true},
		{name: "ADifferentBodyUnderOneMessageID", posts: [2]twicePost{{who: "ana", slot: "tuesday", id: "answer-1"}, {who: "ana", slot: "wednesday", id: "answer-1"}}, own: true},
		{name: "TwoDifferentBodies", posts: [2]twicePost{ana("tuesday"), ana("wednesday")}, own: true},
		{name: "APlayerThenTheServiceActingForHerDifferentBodies", posts: [2]twicePost{ana("tuesday"), {who: "svc", actFor: "ana", slot: "wednesday"}}, own: true},
		{name: "APlayerThenTheServiceActingForHerTheSameBody", posts: [2]twicePost{ana("tuesday"), {who: "svc", actFor: "ana", slot: "tuesday"}}, repeat: true},
		{name: "TheServiceActingForAPlayerThenAnotherPlayer", posts: [2]twicePost{{who: "svc", actFor: "ana", slot: "tuesday"}, {who: "bo", slot: "tuesday"}}},
		{name: "TwoPlayersTheSameBody", posts: [2]twicePost{ana("tuesday"), {who: "bo", slot: "tuesday"}}},
		{name: "TwoPlayersDifferentBodies", posts: [2]twicePost{ana("tuesday"), {who: "bo", slot: "wednesday"}}},
		{name: "APlayerThenAnOperatorDifferentBodies", posts: [2]twicePost{ana("tuesday"), {who: "ops", slot: "wednesday"}}, named: true},
		{name: "APlayerThenAnOperatorTheSameBody", posts: [2]twicePost{ana("tuesday"), {who: "ops", slot: "tuesday"}}, named: true},
		{name: "AnOperatorThenAPlayerDifferentBodies", posts: [2]twicePost{{who: "ops", slot: "wednesday"}, ana("tuesday")}},
	}
}

func runAnswerTwice(t *testing.T, stores sharedStores) {
	for _, tc := range twiceCases() {
		t.Run(tc.name, func(t *testing.T) { answerTwice(t, stores(t), tc) })
	}
	t.Run("ASecondAnswerWhileTheAnsweringTurnRuns", func(t *testing.T) { answerDuringTheTurn(t, stores(t)) })
	t.Run("ACallHeldAgainTakesAFreshAnswer", func(t *testing.T) { answerAHeldAgainCall(t, stores(t)) })
}

// twiceGot is what a poster got: a status, and the body's code, detail
// codes, reason, message id and seq.
type twiceGot struct {
	code      int
	errCode   string
	details   []string
	reason    string
	messageID string
	seq       int64
}

func (g twiceGot) refusedAlreadyAnswered() bool {
	return g.code == http.StatusConflict && g.errCode == domain.CodeNoPendingCall && containsStr(g.details, "already_answered")
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// readGot reads a response body as twiceGot.
func readGot(t *testing.T, code int, body string) twiceGot {
	t.Helper()
	var out struct {
		Code      string `json:"code"`
		Reason    string `json:"reason"`
		MessageID string `json:"message_id"`
		Seq       int64  `json:"seq"`
		Details   []struct {
			Code string `json:"code"`
		} `json:"details"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &out), body)
	g := twiceGot{code: code, errCode: out.Code, reason: out.Reason, messageID: out.MessageID, seq: out.Seq}
	for _, d := range out.Details {
		g.details = append(g.details, d.Code)
	}
	return g
}

// answerTwiceNode boots a node of a case on shared, node n of it, the
// model answering as respond.
func answerTwiceNode(t *testing.T, shared []arbor.Option, n int, respond scripted.Responder, start time.Time) *arbortest.Node {
	return arbortest.New(t, arbortest.WithResponder(respond), arbortest.WithStart(start),
		arbortest.WithConfig(func(c *arbor.Config) {
			c.AudienceScopes = map[domain.Audience][]string{
				"player": {domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite},
			}
		}),
		arbortest.WithArborOptions(append(append([]arbor.Option(nil), shared...), arbor.WithIDs(&answerTwiceIDs{node: n}))...))
}

// answerTwiceSession publishes the app, opens a session Ana and Bo join as
// players, and has Ana ask the desk for a delivery: it answers the
// callers, the session, the desk and the held call's id with the position
// of its call_waiting row.
func answerTwiceSession(t *testing.T, n *arbortest.Node, app string) (map[string]arbortest.Caller, map[string]string, string, string, string, int64) {
	t.Helper()
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"host":   {domain.AdmitAudience(domain.AudienceService)},
		"player": {domain.AdmitAudience("player")},
	}})
	callers := map[string]arbortest.Caller{
		"ana": n.Identity("ana", "player"),
		"bo":  n.Identity("bo", "player"),
		"ops": n.Identity("ops", domain.AudienceEmployee),
		"svc": arbortest.ServiceCaller,
	}
	sid := n.Open(app, nil).Session.ID
	pids := map[string]string{}
	for who, name := range map[string]string{"ana": "Ana", "bo": "Bo"} {
		p, err := arbortest.CallAs(callers[who].Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player", Name: name})
		require.NoError(t, err)
		pids[who] = p.ID
	}
	desk := n.Say(sid, "desk", "deliver my order", callers["ana"])
	held := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, desk, domain.OutboxCallWaiting) && arbortest.Quiet(r)
	})
	var callID string
	var heldPos int64
	for _, e := range held.Entries {
		if e.Entry == "outbox" && e.Kind == domain.OutboxCallWaiting {
			var w struct {
				CallID string `json:"call_id"`
			}
			require.NoError(t, json.Unmarshal(e.Payload, &w))
			callID, heldPos = w.CallID, e.Pos
		}
	}
	require.NotEmpty(t, callID, arbortest.Dump(held))
	return callers, pids, sid, desk, callID, heldPos
}

// answerTwice runs one case on one set of stores.
func answerTwice(t *testing.T, shared []arbor.Option, tc twiceCase) {
	one := answerTwiceNode(t, shared, 1, answerTwiceModel, arbortest.Start)
	app := one.Publish(fstest.MapFS{"app.ts": {Data: []byte(answerTwiceApp)}})
	callers, pids, sid, desk, callID, heldPos := answerTwiceSession(t, one, app)
	srv := one.Server()
	base := "/v1/apps/" + app + "/sessions/" + sid
	answerPath := base + "/agents/" + desk + "/calls/" + callID
	assert.Equal(t, []listed{{callID, usecase.CallWaiting}}, listedCalls(t, srv, base, callers["ana"].Token), "held: the call is listed, waiting")

	// nothing runs from here until node two: node one stops, its stores
	// (and its edge, an httptest server over its handler) left as they are
	one.Stop()

	// The route takes no idempotency key or message id in its body: a
	// field it does not take is refused before anything lands.
	code, body := twiceHTTP(t, srv, http.MethodPost, answerPath, callers["ana"].Token, `{"result":{"slot":"tuesday"},"message_id":"answer-1"}`)
	assert.Equal(t, http.StatusBadRequest, code, body)
	assert.Contains(t, body, "unknown_field", body)

	// the two answers
	var gots [2]twiceGot
	for i, p := range tc.posts {
		c := callers[p.who]
		if p.id != "" || p.actFor != "" {
			payload := fmt.Sprintf(`{"subtype":%q,"call_id":%q,"result":%s}`, domain.ClientEventCallAnswer, callID, p.resultJSON())
			res, err := arbortest.CallAs(c.Context(context.Background()), one.App.PostMessage.Coord, sid, pids[p.actFor], one.App.PostMessage.Do,
				usecase.PostMessageCmd{AgentID: desk, Kind: domain.KindClientEvent, Payload: json.RawMessage(payload), MessageID: p.id})
			if err != nil {
				e := domain.As(err)
				g := twiceGot{code: http.StatusInternalServerError, errCode: e.Code, reason: e.Reason}
				if domain.HasCode(err, "conflict") {
					g.code = http.StatusConflict
				}
				for _, d := range e.Details {
					g.details = append(g.details, d.Code)
				}
				gots[i] = g
				continue
			}
			gots[i] = twiceGot{code: http.StatusAccepted, messageID: res.MessageID, seq: res.Seq}
			continue
		}
		var headers []string
		if p.key != "" {
			headers = []string{"Idempotency-Key", p.key}
		}
		code, body := twiceHTTP(t, srv, http.MethodPost, answerPath, c.Token, p.body(), headers...)
		gots[i] = readGot(t, code, body)
	}
	t.Logf("posters got: first %+v, second %+v", gots[0], gots[1])
	assert.Equal(t, http.StatusAccepted, gots[0].code, "the first answer is taken: %+v", gots[0])
	if tc.repeat {
		assert.Equal(t, http.StatusAccepted, gots[1].code, "a repeat is taken: %+v", gots[1])
		assert.Equal(t, gots[0].messageID, gots[1].messageID, "a repeat answers the stored message")
		assert.Equal(t, gots[0].seq, gots[1].seq, "and its seq")
	} else {
		assert.True(t, gots[1].refusedAlreadyAnswered(), "another answer is refused already_answered: %+v", gots[1])
		first := tc.posts[0].answerer()
		switch {
		case tc.own:
			assert.Contains(t, gots[1].reason, "you already answered", gots[1].reason)
			assert.Contains(t, gots[1].reason, "your first answer stands", gots[1].reason)
			assert.NotContains(t, gots[1].reason, "someone else", gots[1].reason)
			assert.Contains(t, gots[1].details, "your_answer", "the refused poster's own stored message is named")
		case tc.named:
			assert.Contains(t, gots[1].reason, first, "a ledger reader is told who answered")
			assert.NotContains(t, gots[1].reason, "you already answered", gots[1].reason)
		default:
			assert.NotContains(t, gots[1].reason, first, "anyone else is told only that someone else answered")
			assert.Contains(t, gots[1].reason, "someone else", gots[1].reason)
		}
	}
	assert.NotEqual(t, "answer-1", gots[0].messageID, "an answer's id is the call's, whatever id the caller names")

	// between: what the inbox holds, what the calls read lists
	due, err := one.App.Stores.Coord.PeekDue(context.Background(), desk, one.Clock.Now())
	require.NoError(t, err)
	var answers []string
	for _, m := range due {
		if a, ok := domain.IsCallAnswer(m); ok && a.CallID == callID {
			answers = append(answers, answerOfMessage(a))
		}
	}
	t.Logf("the inbox holds: %v", answers)
	first := answerLabel(tc.posts[0])
	assert.Equal(t, []string{first}, answers, "the inbox holds the first answer alone")
	assert.Equal(t, []listed{{callID, usecase.CallAnswered}}, listedCalls(t, srv, base, callers["ana"].Token), "between: the call is listed as answered")
	assert.Equal(t, []listed{{callID, usecase.CallAnswered}}, listedCalls(t, srv, base, callers["bo"].Token), "to the other player too")

	// node two, on the same stores and later (node one's idle lease
	// lapsed), takes the batch
	two := answerTwiceNode(t, shared, 2, answerTwiceModel, one.Clock.Now().Add(time.Minute))
	two.Kick()
	after := two.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return len(arbortest.Replies(r, desk)) == 1 && arbortest.Quiet(r)
	})

	// what the agent saw: one result for the call, the first answer's
	require.Len(t, two.Model.Requests(), 1, "node two asked the model once: %s", arbortest.Dump(after))
	outputs := 0
	for _, it := range two.Model.Requests()[0].Items {
		if it.Kind() == domain.ItemFunctionCallResult && it.CallID == callID {
			outputs++
		}
	}
	assert.Equal(t, 1, outputs, "the model reads one result for the call")
	replies := arbortest.Replies(after, desk)
	require.Len(t, replies, 1)
	var saw map[string]any
	require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(replies[0], "booked ")), &saw), replies[0])
	var want map[string]any
	require.NoError(t, json.Unmarshal([]byte(tc.posts[0].resultJSON()), &want))
	assert.Equal(t, want, saw, "the call resolved with the first answer")

	// what the ledger holds after, in order, from the hold on
	rows := answerRows(after, heldPos)
	t.Logf("the ledger after the hold:\n  %s", strings.Join(rows, "\n  "))
	assert.Equal(t, []string{
		"message:client_event " + first,
		"step processed " + first + " notes [call_answered]",
		"withdrawn:wake", // the call's timeout, taken back with the decision
		"outbox:call_settled by " + tc.posts[0].answerer(),
		"step",       // the turn goes on to the model
		"step final", // the turn's final step, the record cleared from the state
		"outbox:reply",
	}, rows, "the rows from the hold on")

	// after: nothing listed; the first answer repeated is found in the
	// actor's ledger and taken as a repeat (K-63: its seq, no id), another
	// answer is refused as answered
	assert.Empty(t, listedCalls(t, two.Server(), base, callers["ana"].Token), "after: nothing is listed")
	p := tc.posts[0]
	code, body = twiceHTTP(t, two.Server(), http.MethodPost, answerPath, callers[p.answerer()].Token, p.body())
	g := readGot(t, code, body)
	assert.Equal(t, http.StatusAccepted, g.code, body)
	assert.Equal(t, gots[0].seq, g.seq, "the repeat answers the stored message's seq")
	p = ana2("thursday")
	code, body = twiceHTTP(t, two.Server(), http.MethodPost, answerPath, callers[p.answerer()].Token, p.body())
	g = readGot(t, code, body)
	assert.True(t, g.refusedAlreadyAnswered(), "another answer is refused already_answered: %s", body)
}

func ana2(slot string) twicePost { return twicePost{who: "ana", slot: slot} }

// answerDuringTheTurn is the window after the answering turn's decision
// commits and before its final step (docs/held-calls.md H5): the model's
// call is held open; the same poster's same answer is a repeat; any other
// is refused already_answered; the calls read lists the call as answered.
func answerDuringTheTurn(t *testing.T, shared []arbor.Option) {
	entered, release := make(chan struct{}), make(chan struct{})
	var enterOnce, releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) }) // a failed test never leaves the model waiting
	responder := func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, "pick_slot") {
			enterOnce.Do(func() { close(entered) })
			<-release
		}
		return answerTwiceModel(req)
	}
	n := answerTwiceNode(t, shared, 1, responder, arbortest.Start)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(answerTwiceApp)}})
	callers, _, sid, desk, callID, _ := answerTwiceSession(t, n, app)
	ana, bo, ops := callers["ana"], callers["bo"], callers["ops"]
	srv := n.Server()
	base := "/v1/apps/" + app + "/sessions/" + sid
	answerPath := base + "/agents/" + desk + "/calls/" + callID

	code, body := twiceHTTP(t, srv, http.MethodPost, answerPath, ana.Token, `{"result":{"slot":"tuesday"}}`)
	require.Equal(t, http.StatusAccepted, code, body)
	firstGot := readGot(t, code, body)
	select {
	case <-entered: // the decision committed: the model is asked with the result
	case <-time.After(20 * time.Second):
		t.Fatalf("the answering turn never reached the model:\n%s", n.WaitDump(sid))
	}

	// the window: listed as answered to both players
	assert.Equal(t, []listed{{callID, usecase.CallAnswered}}, listedCalls(t, srv, base, ana.Token), "during the answering turn the call is listed as answered")
	assert.Equal(t, []listed{{callID, usecase.CallAnswered}}, listedCalls(t, srv, base, bo.Token), "to the other player too")
	// Ana's repeat is taken: the stored message
	code, body = twiceHTTP(t, srv, http.MethodPost, answerPath, ana.Token, `{"result":{"slot":"tuesday"}}`)
	again := readGot(t, code, body)
	assert.Equal(t, http.StatusAccepted, again.code, body)
	assert.Equal(t, firstGot.messageID, again.messageID, body)
	assert.Equal(t, firstGot.seq, again.seq, body)
	// every other answer is refused already_answered
	for _, other := range []struct {
		who   arbortest.Caller
		body  string
		named bool
	}{{ana, `{"result":{"slot":"wednesday"}}`, false}, {bo, `{"result":{"slot":"wednesday"}}`, false}, {bo, `{"result":{"slot":"tuesday"}}`, false}, {ops, `{"result":{"slot":"tuesday"}}`, true}} {
		code, body := twiceHTTP(t, srv, http.MethodPost, answerPath, other.who.Token, other.body)
		g := readGot(t, code, body)
		assert.True(t, g.refusedAlreadyAnswered(), "%s: %s", other.who.Subject, body)
		switch {
		case other.who.Subject == "ana":
			assert.Contains(t, g.reason, "you already answered", body)
			assert.Contains(t, g.reason, "your first answer stands", body)
			assert.Contains(t, g.details, "your_answer", body)
		case other.named:
			assert.Contains(t, g.reason, "ana", body)
		default:
			assert.Contains(t, g.reason, "someone else", body)
		}
	}

	releaseOnce.Do(func() { close(release) })
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return len(arbortest.Replies(r, desk)) == 1 && arbortest.Quiet(r)
	})
	assert.Equal(t, []string{`booked {"slot":"tuesday"}`}, arbortest.Replies(r, desk))
	assert.Empty(t, listedCalls(t, srv, base, ana.Token), "after the final step nothing is listed")
	// K-63: once the turn settled the call, the answer that decided it is
	// found in the actor's ledger: repeated, it is taken as a repeat; another
	// is refused as answered
	code, body = twiceHTTP(t, srv, http.MethodPost, answerPath, ana.Token, `{"result":{"slot":"tuesday"}}`)
	assert.Equal(t, http.StatusAccepted, code, body)
	code, body = twiceHTTP(t, srv, http.MethodPost, answerPath, ana.Token, `{"result":{"slot":"thursday"}}`)
	assert.True(t, readGot(t, code, body).refusedAlreadyAnswered(), body)
}

// heldAgainApp's desk has a tool that asks for approval, and once approved
// starts long-running work and holds the same call again for it. Only the
// user's message wakes it, as answerTwiceApp's desk: a turn on the join
// notice alone could call the tool before the user's message was posted.
const heldAgainApp = `import { agent, bundle, wakePresets } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You export.' })
  .wake({ ...wakePresets.chat, on: ['user_msg'] })
  .participants(['host', 'player'])
  .tool({
    name: 'export',
    description: 'Exports the order.',
    params: { type: 'object' },
    handler: (args, ctx) => ctx.approved ? ctx.pending({ correlation: 'job-1' }) : ctx.needsApproval('export the order?'),
  });

export default bundle({
  app: 'heldagain',
  roots: [desk],
  session: { roles: { host: { max: 1, principal: true }, player: { max: 4 } }, exposed: [desk] },
});
`

// answerAHeldAgainCall: a call held a second time under the same call id
// (approved, it holds again for its external work) has a fresh hold, so
// its answer has a fresh message id and is taken; the approval's answer
// does not stand in for it.
func answerAHeldAgainCall(t *testing.T, shared []arbor.Option) {
	respond := func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, "export") {
			return scripted.Text("exported " + scripted.LastOutput(req))
		}
		return scripted.Calls(scripted.Call{Name: "export", Args: map[string]any{}})
	}
	n := answerTwiceNode(t, shared, 1, respond, arbortest.Start)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(heldAgainApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"host":   {domain.AdmitAudience(domain.AudienceService)},
		"player": {domain.AdmitAudience("player")},
	}})
	ana, ops := n.Identity("ana", "player"), n.Identity("ops", domain.AudienceEmployee)
	sid := n.Open(app, nil).Session.ID
	_, err := arbortest.CallAs(ana.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player", Name: "Ana"})
	require.NoError(t, err)
	desk := n.Say(sid, "desk", "export my order", ana)
	base := "/v1/apps/" + app + "/sessions/" + sid
	srv := n.Server()

	waitHeld := func(reason domain.HoldReason) domain.HeldCall {
		var hc domain.HeldCall
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
			if !arbortest.Quiet(r) {
				return false
			}
			h, ok := domain.HeldOf(arbortest.AgentOf(t, r, desk).State)
			if !ok || len(h.Calls) != 1 || h.Calls[0].Reason != reason {
				return false
			}
			hc = h.Calls[0]
			return true
		})
		return hc
	}
	approval := waitHeld(domain.HoldApproval)
	code, body := twiceHTTP(t, srv, http.MethodPost, base+"/agents/"+desk+"/calls/"+approval.CallID, ops.Token, `{"approved":true}`)
	require.Equal(t, http.StatusAccepted, code, body)
	first := readGot(t, code, body)

	external := waitHeld(domain.HoldExternal)
	assert.Equal(t, approval.CallID, external.CallID, "the same call is held again")
	assert.NotEqual(t, approval.Wake, external.Wake, "under a hold of its own")
	assert.Equal(t, []listed{{external.CallID, usecase.CallWaiting}}, listedCalls(t, srv, base, ops.Token), "held again: waiting, not answered")
	code, body = twiceHTTP(t, srv, http.MethodPost, base+"/agents/"+desk+"/calls/"+external.CallID, ops.Token, `{"result":{"file":"order.csv"}}`)
	require.Equal(t, http.StatusAccepted, code, body)
	second := readGot(t, code, body)
	assert.NotEqual(t, first.messageID, second.messageID, "a fresh message id for the fresh hold")
	assert.Equal(t, usecase.CallAnswerID(desk, external), second.messageID)
	assert.Equal(t, usecase.CallAnswerID(desk, approval), first.messageID)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return len(arbortest.Replies(r, desk)) == 1 && arbortest.Quiet(r)
	})
	assert.Equal(t, []string{`exported {"file":"order.csv"}`}, arbortest.Replies(r, desk))
}

// answerLabel is how an answer reads in the inbox and the ledger rows.
func answerLabel(p twicePost) string {
	var v any
	_ = json.Unmarshal([]byte(p.resultJSON()), &v)
	raw, _ := json.Marshal(v)
	return string(raw) + " by " + p.answerer()
}

// answerer is who the answer is by: the player a service acts for, else
// the poster.
func (p twicePost) answerer() string {
	if p.actFor != "" {
		return p.actFor
	}
	return p.who
}

// answerOfMessage is answerLabel read off a landed answer.
func answerOfMessage(a domain.CallAnswer) string {
	var v any
	_ = json.Unmarshal(a.Result, &v)
	raw, _ := json.Marshal(v)
	return string(raw) + " by " + a.By
}

// answerRows is the session's rows after pos, one line each: a message
// with its answer, a step with what it consumed and its loop notes, an
// outbox row by kind (a call_settled with who settled it) or an event.
func answerRows(r usecase.ReadLedgerResult, pos int64) []string {
	bySeq := map[int64]string{}
	var out []string
	for _, e := range r.Entries {
		if e.Pos <= pos {
			continue
		}
		switch e.Entry {
		case "message":
			row := "message:" + e.Kind
			if a, ok := domain.IsCallAnswer(domain.Message{Kind: domain.MessageKind(e.Kind), Payload: e.Payload}); ok {
				label := answerOfMessage(a)
				bySeq[e.Seq] = label
				row += " " + label
			}
			out = append(out, row)
		case domain.EntryStep:
			row := "step"
			if e.Step != nil {
				var consumed []string
				for _, seq := range e.Step.Processed {
					if l, ok := bySeq[seq]; ok {
						consumed = append(consumed, l)
					} else {
						consumed = append(consumed, fmt.Sprintf("seq %d", seq))
					}
				}
				if len(consumed) > 0 {
					row += " processed " + strings.Join(consumed, ", ")
				}
				var notes []string
				for _, n := range e.Step.Notes {
					if k, ok := domain.LoopNoteKind(n.Type); ok {
						notes = append(notes, k)
					}
				}
				if len(notes) > 0 {
					row += " notes [" + strings.Join(notes, " ") + "]"
				}
				if e.Step.Final {
					row += " final"
				}
			}
			out = append(out, row)
		case "processed":
			// a step's consumption is read off the step row
		default:
			row := e.Entry + ":" + e.Kind
			if e.Kind == domain.OutboxCallSettled {
				var s struct {
					By string `json:"by"`
				}
				_ = json.Unmarshal(e.Payload, &s)
				row += " by " + s.By
			}
			out = append(out, row)
		}
	}
	return out
}

// listed is one call of the calls read: its id and state.
type listed struct {
	CallID string
	State  string
}

// listedCalls is what GET …/calls lists to token.
func listedCalls(t *testing.T, srv *httptest.Server, base, token string) []listed {
	t.Helper()
	code, body := twiceHTTP(t, srv, http.MethodGet, base+"/calls", token, "")
	require.Equal(t, http.StatusOK, code, body)
	var out struct {
		Calls []struct {
			CallID string `json:"call_id"`
			State  string `json:"state"`
		} `json:"calls"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &out), body)
	ids := []listed{}
	for _, c := range out.Calls {
		ids = append(ids, listed{c.CallID, c.State})
	}
	return ids
}

// twiceHTTP calls srv as token: on a context of its own, since node one's
// ends with its stop and its edge still answers.
func twiceHTTP(t *testing.T, srv *httptest.Server, method, path, token, body string, headers ...string) (int, string) {
	t.Helper()
	var rd io.Reader = http.NoBody
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, srv.URL+path, rd)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(res.Body)
	return res.StatusCode, b.String()
}
