package scenarios_test

import (
	"encoding/json"
	"strings"
	"sync"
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

const joinApp = `import { agent, bundle } from '@arbor/sdk';

const scout = agent('scout', { instructions: 'You scout one road and report.' });
const lead = agent('lead', { instructions: 'You lead the scouts.' })
  .wake('chat')
  .subagents({ template: scout, when: 'one road to scout' });

export default bundle({ app: 'scouts', roots: [lead], session: { exposed: [lead] } });
`

// gate holds each scout's model call until the test opens its road, so
// the reports arrive apart.
type gate struct {
	mu    sync.Mutex
	roads map[string]chan struct{}
	done  chan struct{}
}

func (g *gate) road(name string) chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.roads[name] == nil {
		g.roads[name] = make(chan struct{})
	}
	return g.roads[name]
}

// Three children joined, their reports arriving apart (§3.1 joins): the
// lead spawns three scouts and joins them; each report that arrives before
// the last wakes the lead for a pass that asks the model nothing; when the
// third arrives the lead answers once, with all three reports in its
// window, and closes nothing it was not told to.
func scnJoinThreeChildren(t *testing.T, boot booter) {
	g := &gate{roads: map[string]chan struct{}{}, done: make(chan struct{})}
	names := []string{"north", "east", "west"}
	var (
		callsMu   sync.Mutex
		leadCalls []model.Request
	)
	leadCount := func() int { callsMu.Lock(); defer callsMu.Unlock(); return len(leadCalls) }
	n := boot(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if strings.HasPrefix(req.Instructions, "You scout") {
			task := scripted.LastUserText(req)
			for _, name := range names {
				if strings.Contains(task, name) {
					select {
					case <-g.road(name):
					case <-g.done:
					}
					return scripted.Text("the " + name + " road is clear")
				}
			}
			return scripted.Text("no road")
		}
		callsMu.Lock()
		leadCalls = append(leadCalls, req)
		callsMu.Unlock()
		switch {
		case scnCalls(req, "spawn") == 0:
			var calls []scripted.Call
			for _, name := range names {
				calls = append(calls, scripted.Call{Name: "spawn", Args: map[string]string{"template": "scout", "name": name, "task": "scout the " + name + " road"}})
			}
			return scripted.Calls(calls...)
		case scnCalls(req, "join") == 0:
			return scripted.Calls(scripted.Call{Name: "join", Args: map[string]any{"child_ids": names}})
		}
		return scripted.Text("all three roads reported")
	}))
	t.Cleanup(func() { close(g.done) }) // runs before the node stops
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(joinApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	lead := n.Say(sid, "lead", "scout the three roads", ops)

	reports := func(r usecase.ReadLedgerResult) int {
		c := 0
		for _, e := range r.Entries {
			if e.Entry == "message" && e.Kind == string(domain.KindChildReport) && e.ToAgent == lead {
				c++
			}
		}
		return c
	}
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(childrenOf(r, lead)) == 3 })
	waitLeadIdle := func(want int) usecase.ReadLedgerResult {
		return n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
			if reports(r) != want {
				return false
			}
			for _, e := range r.Entries { // every report consumed
				if e.Entry == "message" && e.Kind == string(domain.KindChildReport) && e.ToAgent == lead && !consumed(r, e.Pos) {
					return false
				}
			}
			return true
		})
	}
	// the lead has joined (its join's result committed) before any road opens
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, st := range r.Steps {
			if st.AgentID != lead {
				continue
			}
			var items []domain.Item
			_ = json.Unmarshal(st.Entries, &items)
			for _, it := range items {
				if it.Kind() == domain.ItemFunctionCallResult && it.Name == "join" {
					return true
				}
			}
		}
		return false
	})
	before := leadCount()
	require.Equal(t, 2, before, "spawn, then join")
	for i, name := range names[:2] {
		close(g.road(name))
		r := waitLeadIdle(i + 1)
		assert.Empty(t, arbortest.Replies(r, lead), "no answer before the third report")
		assert.Equal(t, before, leadCount(), "a report under a join is a pass: no model call (after %s)", name)
	}
	close(g.road(names[2]))
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, lead)) == 1 })
	assert.Equal(t, []string{"all three roads reported"}, arbortest.Replies(r, lead))
	require.Equal(t, before+1, leadCount(), "one model call once the join is whole")
	callsMu.Lock()
	last := leadCalls[before]
	callsMu.Unlock()
	window := ""
	for _, it := range last.Items {
		window += it.Text() + "\n" + it.OutputText() + "\n"
	}
	for _, name := range names {
		assert.Contains(t, window, "the "+name+" road is clear", "the answering window holds every report")
	}
	assert.Equal(t, 3, reports(r))
}

// childrenOf is the ids of parent's children in the read.
func childrenOf(r usecase.ReadLedgerResult, parent string) []string {
	var out []string
	for _, a := range r.Agents {
		if a.ParentID == parent {
			out = append(out, a.ID)
		}
	}
	return out
}

const narrowJoinApp = `import { agent, bundle } from '@arbor/sdk';

const scout = agent('scout', { instructions: 'You scout one road and report.' });
const lead = agent('lead', { instructions: 'You lead the scouts.' })
  .wake({ on: ['user_msg'] })
  .subagents({ template: scout, when: 'one road to scout' });

export default bundle({ app: 'narrow', roots: [lead], session: { exposed: [lead] } });
`

// A joined child's report wakes its parent whatever wake.on says (field
// report 2026-10-28, finding 11): the lead wakes on user_msg only, spawns a
// scout and joins it with a ten-minute timeout; the scout's report wakes the
// lead at once, with the clock never moved, and the lead answers from it.
// Before the fix the report queued until the join's deadline wake.
func scnJoinUnderANarrowWakeOn(t *testing.T, boot booter) {
	n := boot(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if strings.HasPrefix(req.Instructions, "You scout") {
			return scripted.Text("the north road is clear")
		}
		switch {
		case scnCalls(req, "spawn") == 0:
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]string{"template": "scout", "name": "north", "task": "scout the north road"}})
		case scnCalls(req, "join") == 0:
			return scripted.Calls(scripted.Call{Name: "join", Args: map[string]any{"child_ids": []string{"north"}, "timeout_seconds": 600}})
		}
		return scripted.Text("the scout reported")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(narrowJoinApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	lead := n.Say(sid, "lead", "scout the north road", ops)

	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, lead)) == 1 })
	assert.Equal(t, []string{"the scout reported"}, arbortest.Replies(r, lead))
	for _, e := range r.Entries {
		if e.Entry == "message" && e.ToAgent == lead && e.Kind == string(domain.KindWake) {
			assert.False(t, consumed(r, e.Pos), "the join's deadline wake did not have to come due")
		}
	}
}

// consumed says a processed row follows the message at pos.
func consumed(r usecase.ReadLedgerResult, pos int64) bool {
	var msg domain.LedgerEntry
	for _, e := range r.Entries {
		if e.Pos == pos {
			msg = e
		}
	}
	for _, e := range r.Entries {
		if e.Entry == "processed" && e.Pos > pos && e.ToAgent == msg.ToAgent && string(e.Payload) == string(msg.Payload) && e.Kind == msg.Kind {
			return true
		}
	}
	return false
}

// scnCalls is how many calls to tool the request's history holds.
func scnCalls(req model.Request, tool string) int {
	c := 0
	for _, it := range req.Items {
		if it.Kind() == domain.ItemFunctionCall && it.Name == tool {
			c++
		}
	}
	return c
}
