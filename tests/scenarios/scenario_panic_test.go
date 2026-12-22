package scenarios_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/tools"
	"github.com/loaapp/arbor/usecase"
)

var flakyApp = fstest.MapFS{"app.ts": {Data: []byte(`import { agent, bundle } from '@arbor/sdk';
const front = agent('front', { instructions: 'Look things up.' }).wake('chat').tools('lookup');
export default bundle({ app: 'flaky', roots: [front], session: { exposed: [front] } });
`)}}

// A behavior that panics once and succeeds on the retry (§2.9, crashes):
// a Go tool panics the first time it runs; the panic is the turn's crash,
// never the node's; the crash policy runs the turn again, which resumes
// after the committed model response (no second model call for it) and
// runs the tool again; the agent answers once, and the node goes on
// serving another session.
func scnPanicOnceThenRetry(t *testing.T, boot booter) {
	var runs atomic.Int32
	// read-only: a resumed turn runs it again under the same id (§3.1
	// "Resume"); a tool with no annotations is journaled "outcome unknown"
	lookup := domain.LoopTool{Name: "lookup", Parameters: json.RawMessage(`{"type":"object"}`), Annotations: domain.ToolAnnotations{ReadOnly: true},
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			if runs.Add(1) == 1 {
				panic("the index is not loaded")
			}
			return json.RawMessage(`{"found":"the harbour key"}`), nil
		}}
	n := boot(t, arbortest.WithArborOptions(arbor.WithToolSource(tools.Static{lookup})),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			if scripted.CalledSinceUser(req, "lookup") {
				return scripted.Text("found the harbour key")
			}
			return scripted.Calls(scripted.Call{Name: "lookup", Args: map[string]any{}})
		}))
	app := n.Publish(flakyApp)
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	front := n.Say(sid, "front", "where is the key?", ops)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })

	assert.Equal(t, []string{"found the harbour key"}, arbortest.Replies(r, front))
	assert.Equal(t, int32(2), runs.Load(), "the tool ran twice: the panic, then the retry: %s", arbortest.Dump(r))
	crashes := 0
	for _, e := range r.Entries {
		if e.Kind == domain.LedgerEventTurnCrashed {
			crashes++
			assert.Contains(t, string(e.Payload), "panicked", "the crash names the panic")
		}
	}
	assert.Equal(t, 1, crashes, arbortest.Dump(r))
	assert.Equal(t, 2, len(n.Model.Requests()), "the committed model response is not asked for again: one call for the tool, one for the answer")
	assert.Empty(t, r.Parks, "a single crash parks nothing")
	assert.Equal(t, domain.AgentRunning, arbortest.AgentOf(t, r, front).Status)

	// the node is fine: another session answers
	other := n.OpenAs(ops, app, nil).Session.ID
	front2 := n.Say(other, "front", "again?", ops)
	r2 := n.WaitLedger(other, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front2)) == 1 })
	require.Equal(t, []string{"found the harbour key"}, arbortest.Replies(r2, front2))
}
