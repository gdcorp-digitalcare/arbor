package scenarios_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// replayV1 is a one-root app that answers whatever it is told.
const replayV1 = `import { agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'Keep things.' }).wake('chat');

export default bundle({ app: 'ledgerkeep', roots: [table], session: { exposed: [table] } });
`

// replayV2 is the same app with its prompt changed at the second turn: a
// hook that asks the second question for one word, nothing else.
const replayV2 = `import { agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'Keep things.' }).wake('chat').hooks({
  beforeTurn: (ctx: any) => {
    for (const m of ctx.messages) {
      if (m.kind === 'user_msg' && m.payload && m.payload.text === 'and the second?') {
        m.payload = { ...m.payload, text: 'and the second? Answer in one word.' };
      }
    }
  },
});

export default bundle({ app: 'ledgerkeep', roots: [table], session: { exposed: [table] } });
`

// The operator's loop (model.md §2.12): a two-turn session on the scripted
// model, then a replay of it, as a replay, onto a revision whose prompt
// changed at the second turn. The first turn is answered from the record at
// zero cost; the second branches at its model request (the items differ),
// replay_branched is recorded and shown, the model answers live from there,
// and the compare names the step. The same replay onto the session's own
// revision replays whole: no branch, no difference.
func scnReplayOntoARevision(t *testing.T, boot booter) {
	n := boot(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		last := ""
		for _, it := range req.Items {
			if it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser {
				last = it.Text()
			}
		}
		return scripted.Text("noted: " + last)
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(replayV1)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	ops := arbortest.Caller{Identity: domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee,
		Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}}}

	origin := n.Open(app, nil)
	sid := origin.Session.ID
	table := origin.Roots["table"]
	n.Say(sid, "table", "the first?", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, table)) == 1 })
	n.Say(sid, "table", "and the second?", svc)
	n.WaitAtRest(sid)
	require.Equal(t, []string{"noted: the first?", "noted: and the second?"}, arbortest.Replies(n.Ledger(sid), table))
	asked := len(n.Model.Requests())

	v1, err := n.App.Stores.Catalog.GetLabel(n.Ctx, app, catalog.LabelLatest)
	require.NoError(t, err)
	n.Publish(fstest.MapFS{"app.ts": {Data: []byte(replayV2)}})
	v2, err := n.App.Stores.Catalog.GetLabel(n.Ctx, app, catalog.LabelLatest)
	require.NoError(t, err)
	require.NotEqual(t, v1.Revision, v2.Revision)

	// replay drives a replay fork: fed the origin's inputs, one at a time
	recorded := []domain.Intercept{{Cutpoint: "model", Mode: "recorded"}}
	replay := func(revision int, rows []domain.Intercept) (string, usecase.FeedReplayResult) {
		t.Helper()
		fork, err := arbortest.CallAs(ops.Context(n.Ctx), n.App.Stores.Coord, sid, "", n.App.ForkSession.Do,
			usecase.ForkSessionCmd{Replay: true, Intercepts: rows, Revision: revision})
		require.NoError(t, err, "a replay replay on a node not in --dev")
		fid := fork.Session.ID
		var last usecase.FeedReplayResult
		for i := 0; i < 10; i++ {
			n.WaitAtRest(fid)
			last, err = arbortest.Call0(ops.Context(n.Ctx), n.App.Stores.Coord, fid, n.App.FeedReplay.Do)
			require.NoError(t, err)
			if last.Done {
				break
			}
			n.Kick()
		}
		require.True(t, last.Done, "the replay fed every input and came to rest: %+v", last)
		return fid, last
	}

	fid, last := replay(v2.Revision, recorded)
	forkTable := ""
	fl := n.Ledger(fid)
	for _, a := range fl.Agents {
		if a.Template() == "table" {
			forkTable = a.ID
		}
	}
	assert.Equal(t, []string{"noted: the first?", "noted: and the second? Answer in one word."}, arbortest.Replies(fl, forkTable),
		"the first answer is the record's, the second the model's, live")
	assert.Equal(t, asked+1, len(n.Model.Requests()), "only the second turn reached the model")

	// the first turn replayed at zero cost; the second branched at its request
	var turns []domain.TurnStep
	for _, st := range fl.Steps {
		for _, c := range domain.CallsOf(st.Entries) {
			if c.Kind == domain.CostKindLLM && st.AgentID == forkTable {
				turns = append(turns, st)
			}
		}
	}
	require.Len(t, turns, 2)
	assert.Zero(t, turns[0].Meter.Get(domain.CounterCostMicros))
	assert.Zero(t, turns[0].Meter.Get(domain.CounterUnpricedCalls), "a replayed call is priced, at zero")
	x, err := arbortest.CallAs(ops.Context(n.Ctx), n.App.Stores.Coord, fid, "", n.App.GetExchange.Do,
		usecase.GetExchangeQuery{Ref: domain.CallsOf(turns[0].Entries)[0].Exchange})
	require.NoError(t, err)
	assert.True(t, x.Replayed, "the fork's exchange says it was replayed")
	assert.NotEmpty(t, x.ReplayOf)

	require.NotNil(t, last.Branch, "the replay branched")
	assert.Equal(t, forkTable, last.Branch.Agent)
	assert.Equal(t, "table", last.Branch.Definition)
	assert.Contains(t, last.Branch.Diff, domain.ReplayPartItems)
	assert.NotEmpty(t, last.Branch.Exchange, "the nearest recorded request")
	assert.False(t, last.Branch.Strict)
	shown := false
	for _, e := range fl.Entries {
		shown = shown || e.Entry == "outbox" && e.Kind == domain.LedgerEventReplayBranched
	}
	assert.True(t, shown, "the outbox shows the branch")
	got, err := arbortest.Call0(ops.Context(n.Ctx), n.App.Stores.Coord, fid, n.App.GetSession.Do)
	require.NoError(t, err)
	mark, _ := domain.ForkOf(got.Session.Params)
	require.NotNil(t, mark.Branch, "params.fork.branch")
	assert.Equal(t, v2.Revision, got.Session.Revision)
	assert.Equal(t, domain.SessionReplay, got.Session.Kind)
	assert.Equal(t, sid, got.Session.ForkedFrom.Session)
	listed, err := n.App.FindSessions.Do(ops.Context(n.Ctx), domain.SessionFilter{App: app})
	require.NoError(t, err)
	for _, s := range listed {
		assert.NotEqual(t, fid, s.ID, "a replay is not in the everyday list")
	}

	cmp, err := n.App.CompareSessions.Do(n.Ctx, arbortest.OpsCaller, usecase.CompareQuery{A: sid, B: fid})
	require.NoError(t, err)
	require.GreaterOrEqual(t, cmp.FirstDifference, 0, "the replay differs: %+v", cmp.Rows)
	first := cmp.Rows[cmp.FirstDifference]
	require.NotNil(t, first.B)
	assert.Equal(t, "table", first.Definition)
	assert.Equal(t, last.Branch.Step, first.B.Step, "compare names the step the branch committed with")
	assert.Equal(t, last.Branch.Epoch, first.B.Epoch)
	assert.Contains(t, first.Differs, usecase.CompareSlotCalls)
	require.NotNil(t, cmp.Branch)
	assert.Equal(t, last.Branch.Pos, cmp.Branch.Pos)
	assert.True(t, cmp.B.Replay)

	// onto the session's own revision: the record holds every request
	again := len(n.Model.Requests())
	whole, last := replay(origin.Session.Revision, recorded)
	assert.Nil(t, last.Branch, "replayed whole")
	assert.Equal(t, again, len(n.Model.Requests()), "no model was asked")
	cmp, err = n.App.CompareSessions.Do(n.Ctx, arbortest.OpsCaller, usecase.CompareQuery{A: sid, B: whole})
	require.NoError(t, err)
	assert.Equal(t, -1, cmp.FirstDifference, "the same steps: %s", arbortest.CompareRows(cmp))
	assert.Nil(t, cmp.Branch)
	assert.Zero(t, cmp.B.Spend.TotalMicros)
	assert.Zero(t, cmp.B.Spend.Unpriced)

	// a revision whose instructions changed differs at every request; a
	// replay that tolerates the instructions through the first turn's end
	// answers that turn from the record and goes live past it
	n.Publish(fstest.MapFS{"app.ts": {Data: []byte(strings.Replace(replayV1, "Keep things.", "Keep things tidy.", 1))}})
	v3, err := n.App.Stores.Catalog.GetLabel(n.Ctx, app, catalog.LabelLatest)
	require.NoError(t, err)
	var through int64
	for _, e := range n.Ledger(sid).Entries {
		if e.Entry == domain.EntryStep && e.Step != nil && e.Step.AgentID == table && len(domain.CallsOf(e.Step.Entries)) > 0 {
			through = e.Pos // the step that journals the first turn's model call
			break
		}
	}
	require.NotZero(t, through, "the first turn's model call")
	before := len(n.Model.Requests())
	_, last = replay(v3.Revision, recorded)
	require.NotNil(t, last.Branch)
	assert.Contains(t, last.Branch.Diff, domain.ReplayPartInstructions)
	assert.Equal(t, before+2, len(n.Model.Requests()), "untolerated: both turns live")
	before = len(n.Model.Requests())
	tolerant, last := replay(v3.Revision, []domain.Intercept{{Cutpoint: "model", Mode: "recorded", Tolerate: []string{"instructions"}, Through: through}})
	require.NotNil(t, last.Branch, "the second turn is past the point: it branches")
	assert.Equal(t, before+1, len(n.Model.Requests()), "the first turn from the record, the second live")
	got, err = arbortest.Call0(ops.Context(n.Ctx), n.App.Stores.Coord, tolerant, n.App.GetSession.Do)
	require.NoError(t, err)
	assert.Equal(t, domain.Intercepts{{Cutpoint: "model", Mode: "recorded", Tolerate: []string{"instructions"}, Through: through}},
		domain.InterceptsOf(got.Session.Params), "params.intercepts records the table")
}
