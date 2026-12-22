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

// Two listeners of one source with different inbound kinds (docs/model.md
// §7.3, docs/scripting.md the heard rule): the table emits a heard entry
// for each message of either kind it consumes, and each listener's binding
// names its own kinds (domain.HeardType), so the chronicler hears the
// players' messages alone and the scribe the client events alone.
const heardBindingsApp = `import { actor, agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'narrate' }).wake('chat');

const listener = (name: string, kind: string) => actor(name, { state: { heard: [] as string[] } })
  .wiretap(table, { inbound: [kind], outbound: [] })
  .receive((ctx, batch) => {
    for (const m of batch) if (m.type === 'heard') ctx.state.heard.push((m.body as { type: string }).type);
  });

const chronicler = listener('chronicler', 'user_msg');
const scribe = listener('scribe', 'client_event');

export default bundle({ app: 'heardtwo', roots: [table, chronicler, scribe], session: { exposed: [table] } });
`

func TestTwoListenersOfOneSourceEachHearTheirOwnKinds(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("noted") }))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(heardBindingsApp)}})
	n.PutSettings(domain.AppSettings{App: app,
		Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})},
	})
	ses := n.Open(app, nil)
	sid, table := ses.Session.ID, ses.Roots["table"]
	n.Say(sid, "table", "I open the door", arbortest.ServiceCaller)
	_, err := arbortest.CallAs(arbortest.ServiceCaller.Context(n.Ctx), n.App.PostMessage.Coord, sid, "", n.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: table, Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"subtype":"rpg.roll"}`)})
	require.NoError(t, err)

	heardBy := func(r usecase.ReadLedgerResult, root string) []string {
		var st struct {
			Heard []string `json:"heard"`
		}
		_ = json.Unmarshal(arbortest.AgentOf(t, r, ses.Roots[root]).State, &st)
		return st.Heard
	}
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return len(heardBy(r, "chronicler")) > 0 && len(heardBy(r, "scribe")) > 0
	})
	r = n.WaitQuiet(sid)
	assert.Equal(t, []string{"user_msg"}, heardBy(r, "chronicler"), "the players' messages alone:\n%s", arbortest.Dump(r))
	assert.Equal(t, []string{"client_event"}, heardBy(r, "scribe"), "the client events alone:\n%s", arbortest.Dump(r))
}
