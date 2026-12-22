package arbor_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// An actor or an agent that ends itself (ctx.terminate()) leaves one
// terminate message in its ledger: the one it sent itself (resolved), which
// its final turn consumes, not a second the close adds.
const selfTerminateApp = `import { actor, agent, bundle } from '@arbor/sdk';

const quitter = actor('quitter', { state: {}, endsSession: true }).receive((ctx, batch) => {
  for (const m of batch) if (m.type === 'user_msg') ctx.endSession({ status: 'succeeded' });
});

const leaver = agent('leaver', { instructions: 'leave' }).wake('chat').hooks({
  beforeTurn: (ctx) => { ctx.terminate(); return ctx.answer('bye'); },
});

export default bundle({ app: 'quits', roots: [quitter, leaver], session: { exposed: [quitter, leaver] } });
`

func TestASelfTerminateLeavesOneTerminate(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(selfTerminateApp)}})
	n.PutSettings(domain.AppSettings{App: app,
		Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})},
	})
	for _, root := range []string{"quitter", "leaver"} {
		ses := n.Open(app, nil)
		sid, id := ses.Session.ID, ses.Roots[root]
		n.Say(sid, root, "go", arbortest.ServiceCaller)
		r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
			return arbortest.AgentOf(t, r, id).Status == domain.AgentClosed
		})
		r = n.WaitQuiet(sid)
		var terms []string
		for _, e := range r.Entries {
			if e.Entry == "message" && e.ToAgent == id && e.Kind == string(domain.KindTerminate) {
				terms = append(terms, string(e.Payload))
			}
		}
		assert.Equal(t, []string{`{"reason":"resolved"}`}, terms, "%s: one terminate, its own:\n%s", root, arbortest.Dump(r))
	}
}
