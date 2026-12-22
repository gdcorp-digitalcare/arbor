package scenarios_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// peerInstancesApp is the support-handoff shape (field report 2026-10-28,
// decision 18): one bot, an assistant per participant, and edges both
// ways between the definitions; a desk with no edge. The bot, told by its
// participant, sends to every assistant, to one by key, lists them, or
// tries the desk; each says aloud what it hears that is not a user's
// message, and what a send of its own threw.
const peerInstancesApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const bot = actor('bot').receive(async (ctx, batch) => {
  for (const m of batch) {
    if (isMessage(m, 'user_msg')) {
      const text = m.body.text;
      try {
        if (text === 'all') ctx.send('assistant[*]', 'steer', { hint: 'to all' });
        else if (text.startsWith('one ')) ctx.send('assistant[' + text.slice(4) + ']', 'steer', { hint: 'to ' + text.slice(4) });
        else if (text === 'list') ctx.emit('heard', { type: 'instances', body: await ctx.instances(assistant) });
        else if (text === 'desk') ctx.send('desk', 'steer', { hint: 'no edge' });
        ctx.emit('reply', { text: 'done' });
      } catch (e) {
        ctx.emit('heard', { type: 'refused', body: String(e) });
      }
      continue;
    }
    if (m.type !== 'boot') ctx.emit('heard', { type: m.type, body: { from: m.from, sender: m.sender.principal } });
  }
}).participants(['user']);

const assistant = actor('assistant').receive(async (ctx, batch) => {
  for (const m of batch) {
    if (isMessage(m, 'user_msg')) {
      ctx.send(bot, 'ask', { q: m.body.text });
      ctx.emit('reply', { text: 'asked' });
      continue;
    }
    if (m.type !== 'boot') ctx.emit('heard', { type: m.type, body: { from: m.from, hint: (m.body as { hint?: string }).hint ?? null } });
  }
}).participants(['user']).instance('participant');

const desk = actor('desk').receive(async () => {}).participants(['user']);

export default bundle({
  app: 'handoff',
  roots: [bot, assistant, desk],
  session: { roles: { user: { max: 4, principal: true } }, exposed: [bot, assistant, desk] },
  peers: [{ between: [assistant, bot] }],
});
`

// Peer edges by definition (model.md §2.1 "Peer edges"): each
// participant's assistant instance sends to the one bot by its name, and
// the bot's inbox holds both; the bot sends to assistant[*] and each open
// instance hears it once, to assistant[<key>] and only that instance
// hears it; ctx.instances lists them in creation order; a root no edge
// names is still refused where the bot sent. One of the scenarios
// (scenarios_test.go): in memory, on SQLite and on Postgres (_holds).
func scnPeerInstances(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(peerInstancesApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceService)}}})
	ops, ana := n.Identity("ops", domain.AudienceEmployee), n.Identity("ana", domain.AudienceEmployee)
	opened := n.OpenAs(ops, app, nil)
	sid, bot := opened.Session.ID, opened.Roots["bot"]
	require.NotEmpty(t, bot)
	_, err := arbortest.CallAs(ana.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "user"})
	require.NoError(t, err)

	// each participant's own assistant, made on its first address, steers the bot
	a1 := n.Say(sid, "assistant", "the order is late", ops)
	a2 := n.Say(sid, "assistant", "the customer is upset", ana)
	require.NotEqual(t, a1, a2, "one instance per participant")
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(heardJSON(r, bot, "ask")) == 2 })
	asks := heardJSON(r, bot, "ask")
	assert.ElementsMatch(t, []string{`{"from":"` + a1 + `","sender":"actor"}`, `{"from":"` + a2 + `","sender":"actor"}`}, asks, "%s", arbortest.Dump(r))

	// the bot reaches every instance, one send each
	n.Say(sid, "bot", "all", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return len(heardJSON(r, a1, "steer")) == 1 && len(heardJSON(r, a2, "steer")) == 1
	})
	assert.Equal(t, []string{`{"from":"` + bot + `","hint":"to all"}`}, heardJSON(r, a1, "steer"), "%s", arbortest.Dump(r))
	assert.Equal(t, []string{`{"from":"` + bot + `","hint":"to all"}`}, heardJSON(r, a2, "steer"))

	// and one by its key: p1's, the creator's
	n.Say(sid, "bot", "one p1", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(heardJSON(r, a1, "steer")) == 2 })
	assert.Equal(t, `{"from":"`+bot+`","hint":"to p1"}`, heardJSON(r, a1, "steer")[1], "%s", arbortest.Dump(r))
	n.WaitQuiet(sid)
	assert.Len(t, heardJSON(n.Ledger(sid), a2, "steer"), 1, "only that instance")

	// a key with no open instance: a send never makes one
	n.Say(sid, "bot", "one p9", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(heard(r, bot, "refused")) == 1 })
	assert.Contains(t, heard(r, bot, "refused")[0], domain.CodeNotAddressable, "%s", arbortest.Dump(r))

	// the members, for a behavior that chooses
	n.Say(sid, "bot", "list", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(heard(r, bot, "instances")) == 1 })
	assert.JSONEq(t, `[{"id":"`+a1+`","key":"p1"},{"id":"`+a2+`","key":"p2"}]`, heard(r, bot, "instances")[0], "%s", arbortest.Dump(r))

	// an edge the bundle does not declare
	n.Say(sid, "bot", "desk", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(heard(r, bot, "refused")) == 2 })
	assert.Contains(t, heard(r, bot, "refused")[1], domain.CodeNotAddressable, "%s", arbortest.Dump(r))
}

// heardJSON is heard with each body compacted, so a store that writes
// JSON with spaces (Postgres's jsonb) reads the same.
func heardJSON(r usecase.ReadLedgerResult, from, typ string) []string {
	out := heard(r, from, typ)
	for i, s := range out {
		var b bytes.Buffer
		if json.Compact(&b, []byte(s)) == nil {
			out[i] = b.String()
		}
	}
	return out
}
