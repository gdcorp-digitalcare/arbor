package arbor_test

import (
	"encoding/json"
	"strings"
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
	"github.com/loaapp/arbor/usecase"
)

// The successor and the steps cap end to end (docs/model.md §2.1 "The
// successor", §2.7 "The steps cap"): the root ends its session from the
// SDK naming the next; the node opens it once the session has closed, in
// the same partition, linked both ways; the next post to the partition
// lands in it. At the steps cap the root is told (cap_reached, isStepsCap)
// and ends with a successor of its own accord.
const sagaApp = `import { actor, bundle, isMessage, isStepsCap } from '@arbor/sdk';

const table = actor('table', { endsSession: true }).wake('voice').receive((ctx, batch) => {
  for (const m of batch) {
    if (isStepsCap(m)) {
      ctx.emit('reply', { text: 'told at ' + m.body.spent });
      ctx.endSession({ summary: 'out of steps', successor: { params: { chapter: 'after the cap' } } });
      return;
    }
    if (!isMessage(m, 'user_msg')) continue;
    if (m.body.text === 'next') {
      try {
        ctx.endSession({ summary: 'chapter one', successor: { params: { chapter: 'two' } } });
        ctx.emit('reply', { text: 'onward' });
      } catch (e) {
        ctx.emit('reply', { text: 'refused: ' + String((e as Error).message) });
      }
      return;
    }
    ctx.emit('reply', { text: 'chapter ' + String(ctx.session.inputs.chapter ?? 'one') + ': ' + m.body.text });
  }
});

export default bundle({ app: 'saga', roots: [table], session: { partition: { by: 'campaign', mode: 'one' }, exposed: [table] },
  inputs: { campaign: 'string', chapter: 'string' } });
`

func sagaNode(t *testing.T, steps *domain.StepsConfig) (*arbortest.Node, string, arbortest.Caller) {
	t.Helper()
	return sagaNodeOf(t, sagaApp, steps)
}

func sagaNodeOf(t *testing.T, source string, steps *domain.StepsConfig) (*arbortest.Node, string, arbortest.Caller) {
	t.Helper()
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(source)}})
	aud := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(aud)},
		AppWideSettings: domain.AppWideSettings{Steps: steps}})
	return n, app, n.Identity("ops", domain.AudienceEmployee)
}

func TestARootEndsItsSessionNamingItsSuccessor(t *testing.T) {
	n, app, ops := sagaNode(t, nil)
	first := n.OpenAs(ops, app, map[string]any{"campaign": "acme"}).Session
	n.WaitQuiet(first.ID)
	n.Say(first.ID, "table", "next", ops)

	next := arbortest.SuccessorOf(t, n, first.ID)
	assert.Equal(t, first.ID, next.Predecessor, "linked both ways")
	assert.Equal(t, "acme", next.Partition, "in the same partition")
	assert.Equal(t, domain.PartitionOne, next.PartitionMode)
	assert.Equal(t, first.Revision, next.Revision, "on the revision the routing gives (the latest)")
	var params struct {
		Inputs map[string]string `json:"inputs"`
	}
	require.NoError(t, json.Unmarshal(next.Params, &params))
	assert.Equal(t, map[string]string{"campaign": "acme", "chapter": "two"}, params.Inputs)
	assert.Equal(t, "ops", next.Participants[0].Subject, "opened as the predecessor's creator")

	outcomes := outcomesOf(n.Ledger(first.ID))
	require.Len(t, outcomes, 1)
	var o domain.Outcome
	require.NoError(t, json.Unmarshal(outcomes[0], &o))
	require.NotNil(t, o.Successor, "the outcome names it")

	// the next post to the partition lands in the successor
	ctx := ops.Context(n.Ctx)
	res, err := n.App.PostToPartition.Do(ctx, usecase.PostToPartitionCmd{App: app, Partition: "acme", Root: "table", Payload: json.RawMessage(`{"text": "hello"}`)})
	require.NoError(t, err)
	assert.Equal(t, next.ID, res.Session.ID)
	r := n.WaitLedger(next.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, next.EntryAgent)) > 0 })
	assert.Equal(t, []string{"chapter two: hello"}, arbortest.Replies(r, next.EntryAgent))
}

func TestTheStepsCapTellsTheRootWhichContinuesAsItsSuccessor(t *testing.T) {
	n, app, ops := sagaNode(t, &domain.StepsConfig{Cap: 3})
	first := n.OpenAs(ops, app, map[string]any{"campaign": "acme"}).Session
	n.WaitQuiet(first.ID)
	n.Say(first.ID, "table", "a", ops) // the boot was the first step, this the second
	n.WaitQuiet(first.ID)
	n.Say(first.ID, "table", "b", ops) // the third: the cap
	next := arbortest.SuccessorOf(t, n, first.ID)
	r := n.Ledger(first.ID)
	replies := arbortest.Replies(r, first.EntryAgent)
	require.NotEmpty(t, replies)
	assert.Equal(t, "told at 3", replies[len(replies)-1], "told at the cap, not refused: %v", replies)
	assert.Equal(t, int64(3), domain.StepsOf(r.Session).Cap)
	assert.LessOrEqual(t, r.Session.Meter.Get(domain.CounterSteps), int64(3+domain.MinStepsGrace), "ended within the grace")
	for _, a := range r.Agents {
		assert.Equal(t, domain.AgentClosed, a.Status, "nothing was held")
	}
	assert.Equal(t, first.ID, next.Predecessor)
	assert.Equal(t, domain.StepsConfig{Cap: 3}.Caps(), domain.CapsOf(next.Caps, domain.CapSession), "the successor pins the cap again")
}

// Under once a session is the partition's one ever: naming a successor is
// refused where the root calls (req.invalid.successor, thrown in its
// sandbox), and the session goes on.
func TestAOncePartitionRefusesASuccessor(t *testing.T) {
	n, app, ops := sagaNodeOf(t, strings.Replace(sagaApp, "mode: 'one'", "mode: 'once'", 1), nil)
	first := n.OpenAs(ops, app, map[string]any{"campaign": "order-7"}).Session
	n.WaitQuiet(first.ID)
	root := n.Say(first.ID, "table", "next", ops)
	r := n.WaitLedger(first.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) > 0 })
	replies := arbortest.Replies(r, root)
	require.Len(t, replies, 1)
	assert.Contains(t, replies[0], "refused: ")
	assert.Contains(t, replies[0], domain.CodeInvalidSuccessor)
	r = n.WaitQuiet(first.ID)
	assert.Equal(t, domain.SessionRunning, r.Session.Status, "the session goes on")
	assert.Empty(t, outcomesOf(r))
}

// An agent root's model ends the session with end_session naming a
// successor; the steps cap's notice reaches it in words, never numbers.
const sagaAgentApp = `import { agent, bundle } from '@arbor/sdk';

const narrator = agent('narrator', { instructions: 'Tell the story.', endsSession: true }).wake('voice');

export default bundle({ app: 'tale', roots: [narrator], session: { partition: { by: 'campaign', mode: 'one' }, exposed: [narrator] },
  inputs: { campaign: 'string', chapter: 'string' } });
`

func TestAnAgentRootContinuesAsItsSuccessorWhenToldOfTheStepsCap(t *testing.T) {
	var told atomic.Value // what the model was told, set on the responder's goroutine
	told.Store("")
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }), arbortest.WithResponder(func(req model.Request) scripted.Reply {
		last := scripted.LastUserText(req)
		if strings.Contains(last, "step limit") {
			if scripted.CalledSinceUser(req, "end_session") {
				return scripted.Text("to be continued")
			}
			told.Store(last)
			return scripted.Calls(scripted.Call{Name: "end_session", Args: map[string]any{"summary": "chapter one", "successor": map[string]any{"params": map[string]any{"chapter": "two"}}}})
		}
		return scripted.Text("once upon a time")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(sagaAgentApp)}})
	aud := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(aud)},
		AppWideSettings: domain.AppWideSettings{Steps: &domain.StepsConfig{Cap: 3, Grace: 20}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	first := n.OpenAs(ops, app, map[string]any{"campaign": "acme"}).Session
	n.WaitQuiet(first.ID)
	for i := 0; i < 3; i++ {
		if n.Ledger(first.ID).Session.Status != domain.SessionRunning {
			break
		}
		n.Say(first.ID, "narrator", "go on", ops)
		n.WaitQuiet(first.ID)
	}
	next := arbortest.SuccessorOf(t, n, first.ID)
	assert.Contains(t, told.Load(), "step limit", "the root was told")
	assert.NotContains(t, told.Load(), "3", "in words, never numbers")
	var params struct {
		Inputs map[string]string `json:"inputs"`
	}
	require.NoError(t, json.Unmarshal(next.Params, &params))
	assert.Equal(t, map[string]string{"campaign": "acme", "chapter": "two"}, params.Inputs)
	assert.Equal(t, first.ID, next.Predecessor)
}
