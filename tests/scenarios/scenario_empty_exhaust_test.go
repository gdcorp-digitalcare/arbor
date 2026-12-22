package scenarios_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// emptyApp is a narrator with one tool, roll.
const emptyApp = `import { agent, bundle } from '@arbor/sdk';

const narrator = agent('narrator', { instructions: 'You narrate.' })
  .wake('chat')
  .tool({
    name: 'roll',
    description: 'Roll dice.',
    params: { type: 'object', properties: { dice: { type: 'string' } }, required: ['dice'] },
    handler: () => ({ total: 9 }),
  });

export default bundle({ app: 'empty', roots: [narrator], session: { exposed: [narrator] } });
`

func emptyNode(t *testing.T, boot booter, respond func(model.Request) scripted.Reply) (*arbortest.Node, string, string, arbortest.Caller) {
	n := boot(t, arbortest.WithResponder(respond))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(emptyApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	root := n.Say(sid, "narrator", "I open the door", ops)
	return n, sid, root, ops
}

// crashesOf are the turn_crashed events of agent, as the ledger holds them.
func crashesOf(t *testing.T, r usecase.ReadLedgerResult, agent string) []domain.TurnCrashedPayload {
	t.Helper()
	var out []domain.TurnCrashedPayload
	for _, e := range r.Entries {
		if e.Kind == domain.LedgerEventTurnCrashed && e.FromAgent == agent {
			var p domain.TurnCrashedPayload
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			out = append(out, p)
		}
	}
	return out
}

// A model that answers empty three times (the loop's bound) and then
// answers: the turn fails unavailable.model_empty instead of completing
// with no reply, the crash is retried at once, and the question is
// answered, once.
func scnEmptyCompletionsFailTheTurnAndItIsRetried(t *testing.T, boot booter) {
	var calls atomic.Int64
	n, sid, root, _ := emptyNode(t, boot, func(model.Request) scripted.Reply {
		if calls.Add(1) <= 3 {
			return scripted.Reply{}
		}
		return scripted.Text("the door is open")
	})
	r := n.WaitLedgerAdvancing(sid, root, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 1 })
	assert.Equal(t, []string{"the door is open"}, arbortest.Replies(r, root), arbortest.Dump(r))
	crashes := crashesOf(t, r, root)
	require.Len(t, crashes, 1, arbortest.Dump(r))
	assert.Contains(t, crashes[0].Error, domain.CodeModelEmpty)
	assert.Equal(t, int64(4), calls.Load(), "three empty completions, then the retried turn's answer")
	assert.Empty(t, r.Parks)
	assert.Equal(t, domain.AgentRunning, arbortest.AgentOf(t, r, root).Status)
}

// A turn whose first model call made a tool call that committed, and whose
// next three calls came back empty, is retried from its last committed
// step: the tool is not called a second time and the model is not asked
// for the call again.
func scnEmptyCompletionsAfterAToolDoNotRunItAgain(t *testing.T, boot booter) {
	var empties atomic.Int64
	n, sid, root, _ := emptyNode(t, boot, func(req model.Request) scripted.Reply {
		if !scripted.CalledSinceUser(req, "roll") {
			return scripted.Reply{Calls: []scripted.Call{{Name: "roll", Args: map[string]any{"dice": "2d6"}}}}
		}
		if empties.Add(1) <= 3 {
			return scripted.Reply{}
		}
		return scripted.Text("you rolled a 9")
	})
	r := n.WaitLedgerAdvancing(sid, root, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 1 })
	assert.Equal(t, []string{"you rolled a 9"}, arbortest.Replies(r, root), arbortest.Dump(r))
	require.Len(t, crashesOf(t, r, root), 1, arbortest.Dump(r))
	assert.Equal(t, int64(1), arbortest.AgentOf(t, r, root).Meter[domain.CounterToolCalls], "the tool ran once")
	asked := 0
	for _, req := range n.Model.Requests() {
		if !scripted.CalledSinceUser(req, "roll") {
			asked++
		}
	}
	assert.Equal(t, 1, asked, "the call to roll was asked of the model once")
	assert.Len(t, n.Model.Requests(), 5, "the roll, three empty completions, the answer")
}

// driveToPark runs the actor's retries on the injected clock, taking each
// retry wake when it is due, until it parks (at most limit wakes): the wakes
// it took and the ledger read at the park. Between wakes the node's own
// crash backoff is advanced as the helper does.
func driveToPark(t *testing.T, n *arbortest.Node, sid, root string, limit int) (int, usecase.ReadLedgerResult) {
	t.Helper()
	var prev domain.PendingRetry
	var r usecase.ReadLedgerResult
	wakes := 0
	for i := 0; i <= limit; i++ {
		r = n.WaitLedgerAdvancing(sid, root, func(r usecase.ReadLedgerResult) bool {
			p, ok := r.Retries[root]
			return (ok && p != prev) || arbortest.AgentOf(t, r, root).Status == domain.AgentParked
		})
		if arbortest.AgentOf(t, r, root).Status == domain.AgentParked {
			return wakes, r
		}
		prev = r.Retries[root]
		n.Clock.Set(prev.DueAt)
		n.Kick()
		wakes++
	}
	t.Fatalf("not parked after %d retry wakes: %s", limit, arbortest.Dump(r))
	return wakes, r
}

// A model that is always empty makes no progress: its failures count
// together however the node's epochs spread them, the retry wakes climb
// (attempt 1 to lifetime.retry_wakes) and the actor parks, final, with the
// last crash's code in its reason.
func scnAnAlwaysEmptyModelParks(t *testing.T, boot booter) {
	n, sid, root, _ := emptyNode(t, boot, func(model.Request) scripted.Reply { return scripted.Reply{} })
	start := n.Clock.Now()
	wakes, r := driveToPark(t, n, sid, root, 8)
	park := r.Parks[root]
	t.Logf("always empty: parked after %d retry wakes, %d model calls, +%s on the injected clock; park %+v", wakes, len(n.Model.Requests()), n.Clock.Now().Sub(start), park)
	assert.True(t, park.RetryExhausted, "%+v", park)
	assert.Equal(t, 5, wakes, "the default lifetime.retry_wakes")
	assert.Equal(t, 3*3*(5+1), len(n.Model.Requests()), "three runs of three calls, for the first try and each of five wakes")
	assert.Contains(t, park.Error, "empty completions")
	assert.Empty(t, arbortest.Replies(r, root))
}

// lengthCut is the soak's response of 2026-11-23: the output limit cut the
// model while it thought, before any text or call.
var lengthCut = scripted.Reply{Thinking: "the refund is over $100, so it needs staff approval", Finish: model.FinishLength}

// A model the output limit cuts three times while it thinks (the loop's
// bound), then answers: the turn fails unavailable.model_empty, naming the
// cut, instead of completing with no reply (before, it completed silently
// and a child sent its parent no report); it is retried and answered once.
func scnLengthCutsFailTheTurnAndItIsRetried(t *testing.T, boot booter) {
	var calls atomic.Int64
	n, sid, root, _ := emptyNode(t, boot, func(model.Request) scripted.Reply {
		if calls.Add(1) <= 3 {
			return lengthCut
		}
		return scripted.Text("the door is open")
	})
	r := n.WaitLedgerAdvancing(sid, root, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 1 })
	assert.Equal(t, []string{"the door is open"}, arbortest.Replies(r, root), arbortest.Dump(r))
	crashes := crashesOf(t, r, root)
	require.Len(t, crashes, 1, arbortest.Dump(r))
	assert.Contains(t, crashes[0].Error, domain.CodeModelEmpty)
	assert.Contains(t, crashes[0].Error, "output limit", "the crash says why, in words Activity shows")
	assert.Equal(t, int64(4), calls.Load(), "three cut completions, then the retried turn's answer")
	assert.Empty(t, r.Parks)
}

// A model the output limit always cuts while it thinks makes no progress,
// as an always-empty one: it is retried through its wakes and parks.
func scnAnAlwaysCutModelParks(t *testing.T, boot booter) {
	n, sid, root, _ := emptyNode(t, boot, func(model.Request) scripted.Reply { return lengthCut })
	wakes, r := driveToPark(t, n, sid, root, 8)
	park := r.Parks[root]
	assert.True(t, park.RetryExhausted, "%+v", park)
	assert.Equal(t, 5, wakes, "the default lifetime.retry_wakes")
	assert.Equal(t, 3*3*(5+1), len(n.Model.Requests()), "three runs of three calls, for the first try and each of five wakes")
	assert.Empty(t, arbortest.Replies(r, root), "never a reply that says nothing")
}

// The control: a model that is always unavailable (a 503 before any step
// commits) parks the same way.
func scnAnAlwaysUnavailableModelParks(t *testing.T, boot booter) {
	n, sid, root, _ := emptyNode(t, boot, func(model.Request) scripted.Reply {
		return scripted.Reply{Err: model.FromStatus(arbortest.ModelAPI, 503, nil, "upstream")}
	})
	start := n.Clock.Now()
	wakes, r := driveToPark(t, n, sid, root, 8)
	park := r.Parks[root]
	t.Logf("always 503: parked after %d retry wakes, %d model calls, +%s on the injected clock; park %+v", wakes, len(n.Model.Requests()), n.Clock.Now().Sub(start), park)
	assert.True(t, park.RetryExhausted, "%+v", park)
	assert.Equal(t, 5, wakes)
}

// toolResults is how many results of a tool call the request holds.
func toolResults(req model.Request) int {
	k := 0
	for _, it := range req.Items {
		if it.Kind() == domain.ItemFunctionCallResult {
			k++
		}
	}
	return k
}

// A turn whose failures are separated by progress is not parked by their
// total: crashes as many as lifetime.max_retries (3) and a silent one, mixed (an empty
// completion run, a 503 that commits no step), each followed by a tool step
// that succeeds, and the turn finishes with its reply.
func scnProgressIsNotParkedByTheTotalOfFailures(t *testing.T, boot booter) {
	var attempts [8]atomic.Int64
	roll := scripted.Reply{Calls: []scripted.Call{{Name: "roll", Args: map[string]any{"dice": "2d6"}}}}
	n, sid, root, _ := emptyNode(t, boot, func(req model.Request) scripted.Reply {
		k := toolResults(req)
		a := attempts[k].Add(1)
		switch {
		case k == 0:
			return roll
		case k == 1 || k == 3: // an empty completion run, then the call
			if a <= 3 {
				return scripted.Reply{}
			}
			return roll
		case k == 2 || k == 4: // a 503 that commits nothing, then the call
			if a <= 3 { // the gateway asks three times before the turn fails
				return scripted.Reply{Err: model.FromStatus(arbortest.ModelAPI, 503, nil, "upstream")}
			}
			if k == 2 {
				return roll
			}
		}
		return scripted.Text("you rolled four times")
	})
	r := n.WaitLedgerAdvancing(sid, root, func(r usecase.ReadLedgerResult) bool {
		return len(arbortest.Replies(r, root)) == 1 || arbortest.AgentOf(t, r, root).Status == domain.AgentParked
	})
	assert.Equal(t, []string{"you rolled four times"}, arbortest.Replies(r, root), arbortest.Dump(r))
	assert.Empty(t, r.Parks)
	// at least four failures, more than lifetime.max_retries (3), each behind
	// a step that progressed: three markers (an empty-completion run, a 503,
	// an empty-completion run) and the last 503's epoch, which ends with its
	// marker or, when its lease lapses first, with none (the resuming turn
	// records lease_lost). The scenario's clock leaps while the gateway
	// retries the 503; a turn waiting on its provider shows no activity, is
	// not renewed, and a lease it loses stays lost (a given-up resident is
	// never renewed again), so the last epoch, and at times a re-claim after
	// it, may end lease_lost: each a failure the rule counts, none separated
	// from the next by progress, and still fewer than max_retries in a row.
	// How many is the runner's timing (release v0.2.3's integration run,
	// 45007816856, wrote four markers; a laptop, three, and at times a fifth
	// failure).
	crashes := crashesOf(t, r, root)
	markers := 0
	for _, c := range crashes {
		if c.Recorded == domain.TurnCrashedMarked {
			markers++
		}
	}
	t.Logf("progress scenario: %d crash events, %d of them markers, %d model calls", len(crashes), markers, len(n.Model.Requests()))
	assert.GreaterOrEqual(t, len(crashes), 4, "more failures than lifetime.max_retries, and no park: %s", arbortest.Dump(r))
	assert.GreaterOrEqual(t, markers, 3, "the first three failures each leave a marker")
}

// Both kinds of failure count together when no step that progressed
// separates them: an empty-completion run, a tool step, then a 503, an empty
// run and a 503 with nothing between them. The first is behind the tool
// step; the three after it are lifetime.max_retries (3) failures since the
// progress, so the actor stages its retry wake on the third (the total, four,
// reached the limit one failure sooner).
func scnFailuresOfBothKindsCountTogether(t *testing.T, boot booter) {
	var first, second atomic.Int64
	roll := scripted.Reply{Calls: []scripted.Call{{Name: "roll", Args: map[string]any{"dice": "2d6"}}}}
	unavailable := scripted.Reply{Err: model.FromStatus(arbortest.ModelAPI, 503, nil, "upstream")}
	n, sid, root, _ := emptyNode(t, boot, func(req model.Request) scripted.Reply {
		if toolResults(req) == 0 {
			if first.Add(1) <= 3 {
				return scripted.Reply{} // an empty-completion crash, before the progress
			}
			return roll
		}
		// since the progress: three unavailable answers (the gateway's three
		// asks, one crash), three empty ones, three unavailable ones
		switch k := second.Add(1); {
		case k <= 3 || k >= 7:
			return unavailable
		default:
			return scripted.Reply{}
		}
	})
	r := n.WaitLedgerAdvancing(sid, root, func(r usecase.ReadLedgerResult) bool {
		_, ok := r.Retries[root]
		return ok
	})
	assert.Equal(t, "max_retries", r.Retries[root].Reason, arbortest.Dump(r))
	assert.Equal(t, 13, len(n.Model.Requests()), "3 empty and the tool call, then three 503, three empty, three 503")
	assert.Equal(t, 4, len(crashesOf(t, r, root)))
}

// A tool that fails on every call, which the model keeps calling with
// different arguments each time, is bounded: the loop's repeated-failure
// guard blocks the tool after three failures (the call is answered without
// running) and what the model does next is bounded by the turn's step budget
// (wake.max_steps, 25): past it the tools are off and the model answers
// (MaxStepsDirective).
func scnAToolThatAlwaysFailsIsBounded(t *testing.T, boot booter) {
	var k atomic.Int64
	n := boot(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		for _, it := range req.Items {
			if strings.Contains(it.Text(), loop.MaxStepsDirective) {
				return scripted.Text("the dice would not roll")
			}
		}
		if true {
			return scripted.Reply{Calls: []scripted.Call{{Name: "roll", Args: map[string]any{"dice": fmt.Sprintf("%dd6", k.Add(1))}}}}
		}
		return scripted.Text("the dice would not roll")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(failingToolApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	root := n.Say(sid, "narrator", "roll", ops)
	r := n.WaitLedgerAdvancing(sid, root, func(r usecase.ReadLedgerResult) bool {
		return len(arbortest.Replies(r, root)) == 1 || arbortest.HasOutboxKind(r, root, "error")
	})
	t.Logf("different arguments: %d model calls; replies %v; error outbox %v", len(n.Model.Requests()), arbortest.Replies(r, root), arbortest.HasOutboxKind(r, root, "error"))
	assert.Equal(t, []string{"the dice would not roll"}, arbortest.Replies(r, root))
	assert.LessOrEqual(t, len(n.Model.Requests()), 26)
	assert.Empty(t, r.Parks)
	assert.Empty(t, crashesOf(t, r, root))
}

// The same call every time (a model stuck on one call that fails) is cut
// sooner, by the cycle guard: it stops the turn, which ends without a reply
// and tells the participants so (an error outbox event, code
// guardrail_cycle), after the repeated-failure guard's block.
func scnAToolThatAlwaysFailsWithTheSameCallIsStopped(t *testing.T, boot booter) {
	n := boot(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		return scripted.Reply{Calls: []scripted.Call{{Name: "roll", Args: map[string]any{"dice": "2d6"}}}}
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(failingToolApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	root := n.Say(sid, "narrator", "roll", ops)
	r := n.WaitLedgerAdvancing(sid, root, func(r usecase.ReadLedgerResult) bool { return arbortest.HasOutboxKind(r, root, "error") })
	t.Logf("same call: %d model calls", len(n.Model.Requests()))
	assert.Empty(t, arbortest.Replies(r, root))
	assert.Empty(t, r.Parks)
	assert.Empty(t, crashesOf(t, r, root))
	assert.LessOrEqual(t, len(n.Model.Requests()), 12)
}

// failingToolApp is a narrator whose one tool throws.
const failingToolApp = `import { agent, bundle } from '@arbor/sdk';

const narrator = agent('narrator', { instructions: 'You narrate.' })
  .wake('chat')
  .tool({
    name: 'roll',
    description: 'Roll dice.',
    params: { type: 'object', properties: { dice: { type: 'string' } }, required: ['dice'] },
    handler: () => { throw new Error('the dice are broken'); },
  });

export default bundle({ app: 'failing', roots: [narrator], session: { exposed: [narrator] } });
`
