package arbor_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A private breakout (docs/model.md §3.6 "The relay"): an outbox entry has
// one audience, so a spawned relay whose audience hook answers its members
// as a list re-emits each message once per member. Each member reads the
// other's words and never an echo of their own; a participant who reads
// the parent root, and is no member, reads none of it.

const privateRelayApp = `import { agent, bundle, relay, type JsonObject } from '@arbor/sdk';

const breakout = relay('breakout', {
  roles: ['customer', 'employee'],
  messages: { text: {} },
  state: { members: [] as string[], said: 0 },
}).hooks({
  boot: (ctx, input) => { ctx.state.members = ((input as { members?: string[] } | null)?.members ?? []).slice(); },
  admit: (ctx, m) => ('participant' in m.from && ctx.state.members.includes(m.from.participant) ? undefined : false),
  audience: (ctx) => ctx.state.members.map((participant) => ({ participant })),
  onMessage: (ctx) => { ctx.state.said += 1; },
  summary: (ctx) => ({ said: ctx.state.said }),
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
        const [cmd = '', ...members] = m.payload.text.trim().split(/\s+/);
        if (cmd === '/breakout') {
          const child = ctx.spawn('breakout', { members }, { name: 'breakout' });
          ctx.setState({ ...state, breakout: child.id });
          return ctx.answer('opened ' + child.id);
        }
        if (cmd === '/done' && typeof state['breakout'] === 'string') {
          ctx.terminate(state['breakout']);
          return ctx.answer('closing');
        }
      }
      return ctx.answer('');
    },
  });

export default bundle({
  app: 'relay',
  roots: [desk],
  session: { roles: { customer: { max: 2, principal: true }, employee: { max: 3 } }, exposed: [desk] },
});
`

func TestASpawnedRelaysListAudienceIsPrivateToItsMembers(t *testing.T) {
	s := relayNodeOf(t, privateRelayApp)
	opened := s.n.WaitQuiet(s.sid)
	desk := agentNamed(opened, "desk")
	require.NotNil(t, desk)
	ana, sam := s.seat["ana"], s.seat["sam"]

	require.NoError(t, s.post(desk.ID, map[string]any{"text": "/breakout " + ana + " " + sam}, s.sam))
	r := s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool { return agentNamed(r, "breakout") != nil && arbortest.Quiet(r) })
	child := agentNamed(r, "breakout")
	require.NotNil(t, child)

	require.NoError(t, s.post(child.ID, map[string]any{"kind": "text", "text": "in the breakout"}, s.ana))
	s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool {
		return processedTo(r, child.ID, "in the breakout") && arbortest.Quiet(r)
	})
	require.NoError(t, s.post(child.ID, map[string]any{"kind": "text", "text": "me too"}, s.sam))
	r = s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool { return processedTo(r, child.ID, "me too") && arbortest.Quiet(r) })

	// as an operator reads them: one entry per member other than the poster, each for that member
	var entries []string
	for _, e := range s.n.Outbox(s.sid, s.ops) {
		if e.Entry == domain.OutsideEmitted && e.Agent == child.ID {
			var p struct{ Text string }
			_ = json.Unmarshal(e.Payload, &p)
			entries = append(entries, p.Text+" for "+string(e.For))
		}
	}
	assert.Equal(t, []string{"in the breakout for " + string(domain.ForParticipant(sam)), "me too for " + string(domain.ForParticipant(ana))}, entries,
		"a list audience: an entry per member, none for the poster")

	reads := func(as arbortest.Caller) []string {
		var out []string
		for _, e := range s.n.Outbox(s.sid, as) {
			if e.Entry == domain.OutsideEmitted && e.Agent == child.ID {
				var p struct{ Text string }
				_ = json.Unmarshal(e.Payload, &p)
				out = append(out, p.Text)
			}
		}
		return out
	}
	assert.Equal(t, []string{"me too"}, reads(s.ana), "ana reads sam's words, not her own")
	assert.Equal(t, []string{"in the breakout"}, reads(s.sam), "sam reads ana's words, not his own")
	assert.Empty(t, reads(s.bo), "bo reads the desk and is no member: he reads nothing of the breakout")

	require.NoError(t, s.post(desk.ID, map[string]any{"text": "/done"}, s.sam))
	r = s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool {
		_, ok := agentState(t, r, desk.ID)["report"]
		return ok && arbortest.Quiet(r)
	})
	assert.Equal(t, map[string]any{"said": float64(2)}, agentState(t, r, desk.ID)["report"], "the desk still gets the breakout's summary at its close")
	assert.Equal(t, domain.AgentClosed, agentNamed(r, "breakout").Status)
}
