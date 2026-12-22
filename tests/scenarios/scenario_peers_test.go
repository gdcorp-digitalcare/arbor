package scenarios_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// peersApp is two actor roots and one edge: the assistant may send to the
// front, the front may not send back. Each says aloud what it hears that is
// not a user's message, and what a send of its own threw.
const peersApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const front = actor('front').receive(async (ctx, batch) => {
  for (const m of batch) {
    if (isMessage(m, 'user_msg')) {
      try {
        ctx.send(assistant, 'ask', { q: m.body.text });
        ctx.emit('reply', { text: 'asked' });
      } catch (e) {
        ctx.emit('heard', { type: 'refused', body: String(e) });
      }
      continue;
    }
    if (m.type !== 'boot') ctx.emit('heard', { type: m.type, body: { from: m.from, sender: m.sender.principal, hint: (m.body as { hint?: string }).hint ?? null } });
  }
});

const assistant = actor('assistant').receive(async (ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    ctx.send(front, 'steer', { hint: m.body.text });
    ctx.send('front', 'steer', { hint: 'by name too' });
    ctx.emit('reply', { text: 'steered' });
  }
});

export default bundle({ app: 'peers', roots: [front, assistant], session: { exposed: [front, assistant] }, peers: [{ from: assistant, to: front }] });
`

// Peer edges (model.md §2.1): the assistant's ctx.send(front, ...) (the
// definition, or its name) lands in the front's inbox and wakes it; the
// front hears a message from the assistant's row. The front's send back,
// with no edge that way, throws conflict.not_addressable where it sent.
func scnPeerRoots(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(peersApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	opened := n.OpenAs(ops, app, nil)
	sid := opened.Session.ID
	front, assistant := opened.Roots["front"], opened.Roots["assistant"]
	require.NotEmpty(t, front)
	require.NotEmpty(t, assistant)

	n.Say(sid, "assistant", "ask for the order id", ops)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(heard(r, front, "steer")) == 2 })
	steers := heard(r, front, "steer")
	assert.JSONEq(t, `{"from":"`+assistant+`","sender":"actor","hint":"ask for the order id"}`, steers[0], "%s", arbortest.Dump(r))
	assert.JSONEq(t, `{"from":"`+assistant+`","sender":"actor","hint":"by name too"}`, steers[1])

	n.Say(sid, "front", "anything?", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(heard(r, front, "refused")) == 1 })
	assert.Contains(t, heard(r, front, "refused")[0], domain.CodeNotAddressable, "%s", arbortest.Dump(r))
	assert.Empty(t, arbortest.Replies(r, front), "the send threw before the reply")
}

func TestPeerRootsInMemory(t *testing.T) { scnPeerRoots(t, inMemory) }

func TestPeerRootsOnSQLite(t *testing.T) { scnPeerRoots(t, onSQLite) }
