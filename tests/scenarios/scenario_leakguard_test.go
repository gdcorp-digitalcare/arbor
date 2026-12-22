package scenarios_test

import (
	"encoding/json"
	"strings"
	"sync/atomic"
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

// leakApp is a narrator with one tool, roll.
const leakApp = `import { agent, bundle } from '@arbor/sdk';

const narrator = agent('narrator', { instructions: 'You narrate a door and roll for the players.' })
  .wake('chat')
  .tool({
    name: 'roll',
    description: 'Roll dice.',
    params: { type: 'object', properties: { dice: { type: 'string' } }, required: ['dice'] },
    handler: () => ({ total: 9 }),
  });

export default bundle({ app: 'leaky', roots: [narrator], session: { exposed: [narrator] } });
`

// Interim text and the leaked-call guard through a real turn (model.md §6
// "Tool guardrails"; D1): the model's first response writes prose with a
// secret beside its roll; its next prints a call instead of making it; the
// retry asks a question in an ask tag. The outbox carries the interim reply
// without the secret and the final reply with the ask unwrapped; the delta
// stream never carries the secret, the printed call or the tags, and the
// guard's decisions are on the ledger.
func scnLeakGuardThroughATurn(t *testing.T, boot booter) {
	var finals atomic.Int64
	n := boot(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if !scripted.CalledSinceUser(req, "roll") {
			return scripted.Reply{Text: "The door creaks open. <secret>the duke is the cultist</secret>",
				Calls: []scripted.Call{{Name: "roll", Args: map[string]any{"dice": "2d6"}}}}
		}
		if finals.Add(1) == 1 {
			return scripted.Text(`You rolled a 9. <roll>{"dice": "1d6"}</roll>`)
		}
		return scripted.Text("You rolled a 9. <ask>Do you step inside?</ask>")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(leakApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	root := n.Say(sid, "narrator", "I open the door", ops)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 2 })

	// the outbox: the interim reply, then the final one
	var replies []map[string]any
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.Kind == "reply" && e.FromAgent == root {
			var p map[string]any
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			replies = append(replies, p)
		}
	}
	require.Len(t, replies, 2, arbortest.Dump(r))
	assert.Equal(t, map[string]any{"text": "The door creaks open.", "interim": true}, replies[0], "the interim reply, its secret stripped")
	assert.Equal(t, "You rolled a 9. Do you step inside?", replies[1]["text"], "the final reply: the printed call retried, the ask unwrapped")
	assert.Equal(t, 3, len(n.Model.Requests()), "the roll's response, the leaked reply, its one retry")

	// the guard's decisions are on the ledger
	var actions []string
	for _, e := range r.Entries {
		if e.Kind == domain.LedgerEventGuardrailLeakedCall {
			var p domain.GuardrailLeakedCallPayload
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			actions = append(actions, p.Tag+":"+p.Action)
		}
	}
	assert.ElementsMatch(t, []string{"secret:" + domain.LeakedCallStripped, "roll:" + domain.LeakedCallRetried, "ask:" + domain.LeakedCallUnwrapped}, actions)

	// the delta stream: what streamed is what the replies kept
	batches, err := n.App.Stores.Ephemeral.ReadStreams(n.Ctx, []domain.StreamRead{{Key: domain.DeltaStreamKey(sid, root)}}, 1000, false, n.Clock.Now())
	require.NoError(t, err)
	var streamed strings.Builder
	for _, b := range batches {
		for _, e := range b.Entries {
			streamed.WriteString(e.Fields[domain.StreamFieldText])
		}
	}
	text := streamed.String()
	assert.Contains(t, text, "The door creaks open.")
	assert.Contains(t, text, "Do you step inside?")
	for _, leak := range []string{"duke", "<secret", "<roll", "1d6", "<ask", "</ask>"} {
		assert.NotContains(t, text, leak, "the stream never carries %q: %q", leak, text)
	}
}
