package arbor_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// Seed 20 (examples/seed/20-relay): the lobby re-emits each message to its
// audience, the coach reads it all and writes a note for the staff, and the
// desk opens and closes a breakout for one customer and one employee. The
// scripted model answers the coach by what it last heard.

type seedRelay struct {
	n                 *arbortest.Node
	sid, lobby, coach string
	desk              string
	ana, bo           arbortest.Caller
	seat              map[string]string
	employee          arbortest.Caller
}

func seedRelayNode(t *testing.T) seedRelay {
	t.Helper()
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		prompt := scripted.LastUserText(req)
		if !strings.HasPrefix(prompt, "You coach") {
			return scripted.Text("Hello, how can I help?")
		}
		// the coach's one call: what was just said decides the line
		_, said, _ := strings.Cut(prompt, "Just said:")
		if strings.Contains(said, "money back") {
			return scripted.Text("NOTE: offer the customer a refund")
		}
		return scripted.Text("The staff are on it.")
	}))
	app := n.PublishDir("examples/seed/20-relay")
	settings, err := arbor.ReadSettingsFile("examples/seed/20-relay/settings.yaml")
	require.NoError(t, err)
	settings.App = app
	// the service that opens the session is an employee there; customers join
	settings.Roles = map[string][]domain.Admit{"customer": arbortest.AdmitsOf([]domain.Audience{domain.AudienceCustomer}),
		"employee": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}
	n.PutSettings(settings)
	ses := n.Open(app, nil)
	s := seedRelay{n: n, sid: ses.Session.ID, lobby: ses.Roots["lobby"], coach: ses.Roots["coach"], desk: ses.Roots["desk"],
		ana: n.Identity("ana", domain.AudienceCustomer), bo: n.Identity("bo", domain.AudienceCustomer), employee: arbortest.ServiceCaller, seat: map[string]string{}}
	for _, c := range []arbortest.Caller{s.ana, s.bo} {
		p, err := arbortest.CallAs(c.Context(n.Ctx), n.App.JoinParticipant.Coord, s.sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "customer", Name: c.Identity.Subject})
		require.NoError(t, err)
		s.seat[c.Identity.Subject] = p.ID
	}
	n.WaitQuiet(s.sid)
	return s
}

func (s seedRelay) post(t *testing.T, agentID string, payload map[string]any, as arbortest.Caller) {
	t.Helper()
	ctx := as.Context(s.n.Ctx)
	c, err := s.n.App.Callers.Session(ctx, s.sid)
	require.NoError(t, err)
	b, _ := json.Marshal(payload)
	_, err = s.n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: agentID, Payload: b})
	require.NoError(t, err)
	s.n.Kick()
}

// readsOf is what the caller reads of an agent's emits on the outbox read, "<kind>:<text>".
func (s seedRelay) readsOf(agentID string, as arbortest.Caller) []string {
	var out []string
	for _, e := range s.n.Outbox(s.sid, as) {
		if e.Entry == domain.OutsideEmitted && e.Agent == agentID {
			var p struct{ Text string }
			_ = json.Unmarshal(e.Payload, &p)
			out = append(out, e.Kind+":"+p.Text)
		}
	}
	return out
}

// A customer's text reaches everyone; the coach hears it, keeps a summary
// and writes a note the staff read and the customers do not; a whisper
// reaches its one reader.
func TestSeedRelayLobby(t *testing.T) {
	s := seedRelayNode(t)
	s.post(t, s.lobby, map[string]any{"kind": "text", "text": "I was charged twice and I want my money back!"}, s.ana)
	r := s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool { return len(emitted(r, s.lobby)) == 2 && arbortest.Quiet(r) })
	assert.Equal(t, []string{"text:I was charged twice and I want my money back!", "note:offer the customer a refund"}, emitted(r, s.lobby))
	assert.Equal(t, "NOTE: offer the customer a refund", agentState(t, r, s.coach)["summary"], "the coach keeps its line in its state")
	// the coach answers its line as its reply: a reader that is no exposed
	// root speaks to no participant (docs/model.md §3.6), so its reply is
	// on its own outbox, the ledger's, and no customer reads it
	assert.Equal(t, []string{"reply:NOTE: offer the customer a refund"}, emitted(r, s.coach), "the coach's reply is its own")
	assert.Empty(t, s.readsOf(s.coach, s.ana), "a customer reads nothing the coach says")
	assert.Empty(t, s.readsOf(s.coach, s.bo), "nor the other")

	assert.Equal(t, []string{"text:I was charged twice and I want my money back!"}, s.readsOf(s.lobby, s.bo), "a customer does not read the staff's note")
	assert.Equal(t, []string{"text:I was charged twice and I want my money back!", "note:offer the customer a refund"}, s.readsOf(s.lobby, s.employee), "the staff read it")

	s.post(t, s.lobby, map[string]any{"kind": "whisper", "text": "we are on it", "to": s.seat["ana"]}, s.employee)
	s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool { return len(emitted(r, s.lobby)) == 3 && arbortest.Quiet(r) })
	assert.Contains(t, s.readsOf(s.lobby, s.ana), "whisper:we are on it")
	assert.NotContains(t, s.readsOf(s.lobby, s.bo), "whisper:we are on it")
}

// The desk opens a breakout for a customer and the employee who asked: an
// exposed child relay that takes its members' messages only, re-emits them
// to its members only (its audience hook answers them as a list), and
// whose summary the desk keeps when the employee closes it.
func TestSeedRelayBreakout(t *testing.T) {
	s := seedRelayNode(t)
	s.post(t, s.desk, map[string]any{"text": "/breakout " + s.seat["ana"]}, s.employee)
	r := s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool { return agentNamed(r, "breakout") != nil && arbortest.Quiet(r) })
	child := agentNamed(r, "breakout")
	require.NotNil(t, child)
	assert.True(t, domain.IsExposed(*child), "a spawned relay is exposed")

	s.post(t, child.ID, map[string]any{"kind": "text", "text": "a word in private"}, s.ana)
	s.post(t, child.ID, map[string]any{"kind": "text", "text": "not a member"}, s.bo)
	s.post(t, child.ID, map[string]any{"kind": "text", "text": "of course"}, s.employee)
	r = s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool {
		return len(emitted(r, child.ID)) == 2 && processedTo(r, child.ID, "of course") && arbortest.Quiet(r)
	})
	assert.Equal(t, []string{"text:a word in private", "text:of course"}, emitted(r, child.ID), "bo is no member: his message is dropped")

	// the breakout is private to its members: each reads the other's words, none its own echo, and
	// bo, who reads the desk, reads none of it
	assert.Equal(t, []string{"text:of course"}, s.readsOf(child.ID, s.ana), "ana reads the employee's words")
	// the employee here is the service that opened the session, which reads every entry: what it
	// shows is each entry's audience, one member each, never the poster
	fors := map[string]domain.EntryFor{}
	for _, e := range s.n.Outbox(s.sid, s.employee) {
		if e.Entry == domain.OutsideEmitted && e.Agent == child.ID {
			var p struct{ Text string }
			_ = json.Unmarshal(e.Payload, &p)
			fors[p.Text] = e.For
		}
	}
	require.Len(t, fors, 2)
	assert.Equal(t, domain.ForParticipant(s.seat["ana"]), fors["of course"], "the employee's words are for ana")
	assert.NotEqual(t, domain.ForParticipant(s.seat["ana"]), fors["a word in private"], "ana's words are not for ana")
	assert.True(t, strings.HasPrefix(string(fors["a word in private"]), string(domain.ForParticipant(""))), "ana's words are for the one other member: %q", fors["a word in private"])
	assert.Empty(t, s.readsOf(child.ID, s.bo), "a stranger reads nothing of the breakout")

	s.post(t, s.desk, map[string]any{"text": "/done"}, s.employee)
	r = s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool {
		v, ok := agentState(t, r, s.desk)["last_breakout"]
		return ok && v != nil && arbortest.Quiet(r)
	})
	got := agentState(t, r, s.desk)["last_breakout"].(map[string]any)
	assert.Equal(t, float64(2), got["messages"])
	assert.Len(t, got["members"], 2)
	assert.Equal(t, domain.AgentClosed, agentNamed(r, "breakout").Status)
}
