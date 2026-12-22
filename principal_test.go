package arbor_test

import (
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// The default audience of a bound actor through a whole node
// (docs/2026-11-10-design-connections.md §1): a desk that acts for the customer who
// opened the session speaks to her alone, unless it says everyone; a
// staff who joined reads only what is said to everyone.

const boundDeskApp = `import { agent, bundle, relay } from '@arbor/sdk';

const room = relay('room', { roles: ['customer', 'staff'], messages: { text: {} } });

const desk = agent('desk', { instructions: 'You run the desk.' })
  .participants(['customer', 'staff'])
  .principal('opener')
  .subagents(room)
  .hooks({
    beforeTurn: (ctx) => {
      for (const m of ctx.messages) {
        if (m.kind !== 'user_msg') continue;
        if (m.payload.text === '/room') {
          ctx.spawn('room', {}, { name: 'room' });
          return ctx.answer('');
        }
        if (m.payload.text === '/all') {
          ctx.emit('reply', { text: 'to the room' }, { for: 'everyone' });
          return ctx.answer('');
        }
        if (m.payload.text === '/who') return ctx.answer(JSON.stringify(ctx.principal));
      }
      return ctx.answer(ctx.messages.some((m) => m.kind === 'user_msg') ? 'just for you' : '');
    },
  });

export default bundle({
  app: 'bounddesk',
  roots: [desk],
  session: { roles: { customer: { max: 1, principal: true }, staff: { max: 2 } }, exposed: [desk] },
});
`

func TestABoundDeskSpeaksToItsPrincipalUnlessItSaysEveryone(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("ok") }))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(boundDeskApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"customer": {domain.AdmitAudience(domain.AudienceCustomer)},
		"staff":    {domain.AdmitAudience(domain.AudienceEmployee)}}})
	ana := n.Identity("ana", domain.AudienceCustomer)
	sam := n.Identity("sam", domain.AudienceEmployee, domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite)
	opened := n.OpenAs(ana, app, nil)
	sid, desk := opened.Session.ID, opened.Roots["desk"]
	_, err := arbortest.CallAs(sam.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "staff"})
	require.NoError(t, err)
	row := agentNamed(n.WaitQuiet(sid), "desk")
	require.NotNil(t, row)
	assert.Equal(t, domain.ParticipantPrincipal("p1"), row.Principal, "the desk acts for ana, who opened the session")

	post := func(as arbortest.Caller, text string) {
		t.Helper()
		ctx := as.Context(n.Ctx)
		c, err := n.App.Callers.Session(ctx, sid)
		require.NoError(t, err)
		b, _ := json.Marshal(map[string]any{"text": text})
		_, err = n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: desk, Payload: b})
		require.NoError(t, err)
		n.Kick()
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return processedTo(r, desk, text) && arbortest.Quiet(r) })
	}
	replies := func(as arbortest.Caller) []string {
		var out []string
		for _, e := range n.Outbox(sid, as) {
			if e.Entry != domain.OutsideEmitted || e.Agent != desk || e.Kind != "reply" {
				continue
			}
			var p struct{ Text string }
			_ = json.Unmarshal(e.Payload, &p)
			if p.Text != "" {
				out = append(out, p.Text)
			}
		}
		return out
	}

	post(ana, "hello")
	post(sam, "/all")
	post(ana, "/who")
	assert.Equal(t, []string{"just for you", "to the room", `{"kind":"participant","participant":"p1"}`}, replies(ana), "ana reads what is said to her and to the room")
	assert.Equal(t, []string{"to the room"}, replies(sam), "sam reads only what is said to everyone, though he posted it")
}

// A relay's audiences are declared (docs/scripting.md "Principals"): one a
// bound desk spawns inherits the desk's principal, yet its re-emits keep
// their declared audience: a text, everyone's by declaration, reaches every
// participant but its poster, not the principal alone.
func TestARelayABoundActorSpawnsReEmitsToEveryone(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("ok") }))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(boundDeskApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"customer": {domain.AdmitAudience(domain.AudienceCustomer)},
		"staff":    {domain.AdmitAudience(domain.AudienceEmployee)}}})
	ana := n.Identity("ana", domain.AudienceCustomer)
	sam := n.Identity("sam", domain.AudienceEmployee, domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite)
	opened := n.OpenAs(ana, app, nil)
	sid, desk := opened.Session.ID, opened.Roots["desk"]
	_, err := arbortest.CallAs(sam.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "staff"})
	require.NoError(t, err)
	n.WaitQuiet(sid)

	post := func(as arbortest.Caller, to string, payload map[string]any) {
		t.Helper()
		ctx := as.Context(n.Ctx)
		c, err := n.App.Callers.Session(ctx, sid)
		require.NoError(t, err)
		b, _ := json.Marshal(payload)
		_, err = n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: to, Payload: b})
		require.NoError(t, err)
		n.Kick()
	}
	post(ana, desk, map[string]any{"text": "/room"})
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return agentNamed(r, "room") != nil && arbortest.Quiet(r) })
	room := agentNamed(r, "room")
	require.NotNil(t, room)
	assert.Equal(t, domain.ParticipantPrincipal("p1"), room.Principal, "the relay inherits the desk's principal")

	post(ana, room.ID, map[string]any{"kind": "text", "text": "hello room"})
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return processedTo(r, room.ID, "hello room") && arbortest.Quiet(r)
	})
	var heard []string
	for _, e := range n.Outbox(sid, sam) {
		if e.Entry == domain.OutsideEmitted && e.Agent == room.ID {
			var p struct{ Text string }
			_ = json.Unmarshal(e.Payload, &p)
			heard = append(heard, p.Text+" for "+string(e.For))
		}
	}
	assert.Equal(t, []string{"hello room for "}, heard, "sam reads ana's text: everyone's, as the relay declares it")
}
