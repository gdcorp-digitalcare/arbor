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

// bounceApp is two actor roots that may address each other. The assistant
// steers the front when a user speaks to it, and says aloud what came back
// undeliverable.
const bounceApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const front = actor('front').receive(async () => {});

const assistant = actor('assistant').receive(async (ctx, batch) => {
  for (const m of batch) {
    if (isMessage(m, 'user_msg')) {
      ctx.send(front, 'steer', { hint: m.body.text });
      ctx.emit('reply', { text: 'steered' });
    }
    if (isMessage(m, 'undeliverable')) {
      ctx.emit('heard', { type: 'undeliverable', body: { from: m.from, sender: m.sender.principal, reason: m.body.reason, to: m.body.to, kind: m.body.kind, payload: m.body.payload } });
    }
  }
});

export default bundle({ app: 'bounce', roots: [front, assistant], session: { exposed: [front, assistant] }, peers: [{ between: [front, assistant] }] });
`

// The bounce (docs/model.md §2.2): the front closes; the assistant's send
// to it is not stored for it, and the assistant's next turn receives the
// undeliverable message, from the front, naming it and carrying the send.
func scnBounce(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(bounceApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	opened := n.OpenAs(ops, app, nil)
	sid := opened.Session.ID
	front, assistant := opened.Roots["front"], opened.Roots["assistant"]
	require.NotEmpty(t, front)
	n.WaitAtRest(sid)

	_, err := n.App.Stores.Coord.KillSubtree(n.Ctx, front, n.Clock.Now())
	require.NoError(t, err)
	n.Say(sid, "assistant", "ask for the order id", ops)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(heard(r, assistant, "undeliverable")) == 1 })
	assert.JSONEq(t, `{"from":"`+front+`","sender":"actor","reason":"closed","to":{"id":"`+front+`","definition":"front"},"kind":"steer","payload":{"hint":"ask for the order id"}}`,
		heard(r, assistant, "undeliverable")[0], "%s", arbortest.Dump(r))
	for _, e := range r.Entries {
		if e.Entry == "message" && e.ToAgent == front {
			assert.NotEqual(t, "steer", e.Kind, "nothing is stored for the closed front")
		}
	}
}

func TestBounceInMemory(t *testing.T) { scnBounce(t, inMemory) }

func TestBounceOnSQLite(t *testing.T) { scnBounce(t, onSQLite) }
