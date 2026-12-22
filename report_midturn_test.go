package arbor_test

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

// A child's report that arrives while its parent's turn runs is drained at
// the next step boundary and merged into the loop's conversation (steer);
// the parent's report hook runs for it all the same: the hook's contract is
// "a child report is in the batch", and a drained report is in the batch.

const midTurnApp = `import { agent, bundle } from '@arbor/sdk';

const helper = agent('helper', { instructions: 'Helper: classify the task.' });
const lead = agent('lead', { instructions: 'Lead: delegate.' }).subagents(helper).tool({
  name: 'note',
  description: 'Notes a thing.',
  params: { type: 'object' },
  handler: () => ({ ok: true }),
}).hooks({
  report: (ctx) => {
    for (const m of ctx.messages) {
      if (m.kind === 'child_report') ctx.setState({ ...ctx.agent.state, got: m.payload.text, reports: Number(ctx.agent.state.reports ?? 0) + 1 });
    }
  },
});

export default bundle({ app: 'midturn', roots: [lead], session: { exposed: [lead] } });
`

const midTurnReport = "a bug: the site is down"

// The lead spawns the helper, then its next model call holds until the test
// has seen the helper's report committed, and asks for a tool: the report is
// due before the lead's turn can end, so the loop drains it at a step
// boundary by construction, never as a turn of its own.
func TestAChildReportMergedMidTurnRunsTheReportHook(t *testing.T) {
	gate := make(chan struct{})
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	var leadCalls atomic.Int32
	respond := func(req model.Request) scripted.Reply {
		switch {
		case strings.HasPrefix(req.Instructions, "Helper:"):
			return scripted.Text(midTurnReport)
		case strings.HasPrefix(req.Instructions, "Lead:"):
			switch leadCalls.Add(1) {
			case 1:
				return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "helper", "task": "classify: the site is down"}})
			case 2:
				select {
				case <-gate:
				case <-stop:
				}
				return scripted.Calls(scripted.Call{Name: "note", Args: map[string]any{}})
			}
			return scripted.Text("noted")
		}
		return scripted.Text("ok")
	}
	n := arbortest.New(t, arbortest.WithResponder(respond))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(midTurnApp)}})
	n.PutSettings(domain.AppSettings{App: app,
		Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
	ses := n.Open(app, nil)
	sid, lead := ses.Session.ID, ses.Roots["lead"]
	n.Say(sid, "lead", "delegate it", arbortest.ServiceCaller)

	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Entry == "outbox" && e.Kind == string(domain.KindChildReport) {
				return true
			}
		}
		return false
	})
	close(gate)
	r := n.WaitQuiet(sid)

	assert.Len(t, requestsOf(n, "Lead:"), 3, "the report was merged into the turn it arrived in, not a turn of its own:\n%s", arbortest.Dump(r))
	s := agentState(t, r, lead)
	assert.Equal(t, midTurnReport, s["got"], "the parent's report hook read the merged report")
	assert.EqualValues(t, 1, s["reports"], "once")
	hooks := 0
	for _, st := range r.Steps {
		if st.AgentID != lead {
			continue
		}
		var es []map[string]any
		if json.Unmarshal(st.Entries, &es) != nil {
			continue
		}
		for _, e := range es {
			if e["role"] == "hook" && e["name"] == "report" {
				hooks++
			}
		}
	}
	assert.Equal(t, 1, hooks, "the hook journaled once")
	sawReport := false
	for _, req := range requestsOf(n, "Lead:") {
		for _, it := range req.Items {
			sawReport = sawReport || strings.Contains(it.Text(), midTurnReport)
		}
	}
	require.True(t, sawReport, "the parent's model reads the report")
}
