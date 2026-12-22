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

// A script tool's sends commit with the checkpoint that journals its call,
// as a Go tool's do (model.md §7.2), not with the turn's final step: a long
// turn's early sends do not wait for its end. The model calls note, then
// ask, then answers; the note's message and the child the handler spawned
// are committed by the step that journals note's result.
const toolSendsApp = `import { actor, agent, bundle } from '@arbor/sdk';

const helper = actor('helper', { receive() {} });

const log = actor('log', { state: { notes: 0 } }).receive((ctx, batch) => {
  for (const m of batch) if (m.type === 'note') ctx.state.notes += 1;
});

const desk = agent('desk', { instructions: 'You take notes.' }).wake('chat').subagents(helper).tool({
  name: 'note',
  description: 'Takes a note.',
  params: { type: 'object' },
  handler: (_args, ctx) => {
    ctx.send('log', 'note', { n: 1 });
    ctx.spawn(helper, { n: 1 });
    return { noted: true };
  },
}).tool({
  name: 'ask',
  description: 'Asks.',
  params: { type: 'object' },
  handler: () => ({ asked: true }),
});

export default bundle({ app: 'toolsends', roots: [desk, log], session: { exposed: [desk] }, peers: [{ from: desk, to: log }] });
`

func TestAScriptToolsSendsCommitWithItsCallsCheckpoint(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		switch {
		case !scripted.CalledSinceUser(req, "note"):
			return scripted.Calls(scripted.Call{Name: "note", Args: map[string]any{}})
		case !scripted.CalledSinceUser(req, "ask"):
			return scripted.Calls(scripted.Call{Name: "ask", Args: map[string]any{}})
		}
		return scripted.Text("done")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(toolSendsApp)}})
	n.PutSettings(domain.AppSettings{App: app,
		Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})},
	})
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.Say(sid, "desk", "go", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	r := n.WaitQuiet(sid)

	// the step of desk's that committed a row: the last of its steps
	// before the row
	stepOf := func(pos int64) *domain.TurnStep {
		var at *domain.TurnStep
		for _, e := range r.Entries {
			if e.Entry == domain.EntryStep && e.Step != nil && e.Step.AgentID == desk && e.Pos < pos {
				at = e.Step
			}
		}
		return at
	}
	var note, spawn int64
	for _, e := range r.Entries {
		if e.Entry == "message" && e.FromAgent == desk && e.Kind == "note" {
			note = e.Pos
		}
		if e.Entry == "message" && e.FromAgent == desk && e.Kind == string(domain.KindBoot) {
			spawn = e.Pos
		}
	}
	require.NotZero(t, note, "the note was sent:\n%s", arbortest.Dump(r))
	require.NotZero(t, spawn, "the helper was spawned:\n%s", arbortest.Dump(r))
	for what, pos := range map[string]int64{"the note": note, "the spawn": spawn} {
		st := stepOf(pos)
		require.NotNil(t, st, what)
		assert.False(t, st.Final, "%s commits with note's checkpoint, not the final step:\n%s", what, arbortest.Dump(r))
	}
	notes := 0
	for _, e := range r.Entries {
		if e.Entry == "message" && e.FromAgent == desk && e.Kind == "note" {
			notes++
		}
	}
	assert.Equal(t, 1, notes, "sent once")
}
