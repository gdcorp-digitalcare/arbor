package arbor_test

import (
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

// A script tool that declares a retry (docs/2026-10-04-design-agent.md "Retry on a
// tool"): its first attempt sends to a peer and spawns a child, then throws
// a retryable ToolError; its second does the same and succeeds. What a
// failed attempt staged is dropped with it, the script host's sends and
// spawns as the loop's own staging, so the step carries the second
// attempt's effects alone: one note, one child.
const retryEffectsApp = `import { actor, agent, bundle, ToolError } from '@arbor/sdk';

const helper = actor('helper', { receive() {} });

const log = actor('log', { state: { notes: 0 } }).receive((ctx, batch) => {
  for (const m of batch) if (m.type === 'note') ctx.state.notes += 1;
});

let tries = 0;

const desk = agent('desk', { instructions: 'You note things.' }).wake('chat').subagents(helper).tool({
  name: 'note',
  description: 'Notes a thing.',
  params: { type: 'object' },
  retry: { attempts: 2, backoff: { initial: '10ms' } },
  handler: (_args, ctx) => {
    tries += 1;
    ctx.send('log', 'note', { attempt: tries });
    ctx.spawn(helper, { attempt: tries });
    if (tries === 1) throw new ToolError('the log is busy', { retryable: true });
    return { attempt: tries };
  },
});

export default bundle({ app: 'retryfx', roots: [desk, log], session: { exposed: [desk] }, peers: [{ from: desk, to: log }] });
`

func TestAFailedAttemptsScriptEffectsAreDropped(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, "note") {
			return scripted.Text("noted: " + scripted.LastOutput(req))
		}
		return scripted.Calls(scripted.Call{Name: "note", Args: map[string]any{}})
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(retryEffectsApp)}})
	n.PutSettings(domain.AppSettings{App: app,
		Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})},
	})
	ses := n.Open(app, nil)
	desk := ses.Roots["desk"]
	n.Say(ses.Session.ID, "desk", "note it", arbortest.ServiceCaller)
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	r = n.WaitQuiet(ses.Session.ID)
	require.Contains(t, arbortest.Replies(r, desk)[0], `"attempt":2`, "the second attempt is the call's: %s", arbortest.Dump(r))

	var notes []string
	for _, e := range r.Entries {
		if e.Entry == "message" && e.FromAgent == desk && e.Kind == "note" {
			notes = append(notes, string(e.Payload))
		}
	}
	assert.Equal(t, []string{`{"attempt":2}`}, notes, "one note, the second attempt's:\n%s", arbortest.Dump(r))
	var children []string
	for _, a := range r.Agents {
		if a.ParentID == desk {
			children = append(children, a.ID)
		}
	}
	assert.Len(t, children, 1, "one child:\n%s", arbortest.Dump(r))
}
