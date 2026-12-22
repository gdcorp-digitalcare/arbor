package arbor_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// waiting is the session's one waiting call, once the desk asked for it.
func (f *runFixture) waiting(t *testing.T) domain.HeldCall {
	t.Helper()
	f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, f.desk, domain.OutboxCallWaiting)
	})
	calls, err := arbortest.Call0(arbortest.ServiceCaller.Context(f.n.Ctx), f.n.App.ListCalls.Coord, f.sid, f.n.App.ListCalls.Do)
	require.NoError(t, err)
	require.Len(t, calls, 1)
	return calls[0].Call
}

// answer posts the answer to a held call.
func (f *runFixture) answer(t *testing.T, payload map[string]any) {
	t.Helper()
	payload["subtype"] = domain.ClientEventCallAnswer
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	_, err = arbortest.CallAs(arbortest.ServiceCaller.Context(f.n.Ctx), f.n.App.PostMessage.Coord, f.sid, "", f.n.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: f.desk, Kind: domain.KindClientEvent, Payload: raw})
	require.NoError(t, err)
}

// Test 4: an inner call that needs approval holds the turn, the call
// waiting being the inner one (its tool, its id); the answer resumes the
// program from the top, the calls it made before hand back their records,
// and it finishes. A client tool's call the same.
func TestRunAHeldInnerCallHoldsTheTurnAndTheAnswerResumesTheProgram(t *testing.T) {
	t.Run("approval", func(t *testing.T) {
		f := newRunFixture(t, runAppOpts{extra: "\n  .tool({ ...step('refund'), needsApproval: true })"})
		f.n.Say(f.sid, "desk", `const a = await tools.step_a({ n: 1 });
const r = await tools.refund({ n: a.n + 1 });
return [a.n, r.n];`, arbortest.ServiceCaller)
		held := f.waiting(t)
		assert.Equal(t, "refund", held.Tool)
		assert.Equal(t, domain.HoldApproval, held.Reason)
		assert.JSONEq(t, `{"n":2}`, string(held.Arguments))
		assert.Equal(t, []string{"/step_a"}, f.paths(), "the held call has not run")

		f.answer(t, map[string]any{"call_id": held.CallID, "approved": true})
		r := f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
		assert.Equal(t, `ran: {"result":[1,2]}`, arbortest.Replies(r, f.desk)[0])
		assert.Equal(t, []string{"/step_a", "/refund"}, f.paths(), "step_a ran once; refund once it was approved")
		assert.Equal(t, held.CallID, f.keys()[1], "the approved call runs under the id it waited under")
	})
	t.Run("client tool", func(t *testing.T) {
		f := newRunFixture(t, runAppOpts{extra: `
  .tool(clientTool({ name: 'pick', description: 'Ask the user for a number.', params: { type: 'object', properties: { n: { type: 'number' } } }, timeout: '10m' }))`})
		f.n.Say(f.sid, "desk", `const a = await tools.step_a({ n: 1 });
const p = await tools.pick({ n: a.n });
const b = await tools.step_b({ n: p.n });
return [a.n, b.n];`, arbortest.ServiceCaller)
		held := f.waiting(t)
		assert.Equal(t, "pick", held.Tool)
		assert.Equal(t, domain.HoldClient, held.Reason)

		f.answer(t, map[string]any{"call_id": held.CallID, "kind": "result", "result": map[string]any{"n": 9}})
		r := f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
		assert.Equal(t, `ran: {"result":[1,9]}`, arbortest.Replies(r, f.desk)[0])
		assert.Equal(t, []string{"/step_a", "/step_b"}, f.paths())
	})
}

// Test 5: a guardrail rule that blocks a tool blocks it as an inner call;
// the program catches the error, with the tool error's code and reason.
func TestRunAGuardrailBlocksAnInnerCallAndTheProgramCatchesIt(t *testing.T) {
	f := newRunFixture(t, runAppOpts{settings: func(s *domain.AppSettings) {
		s.Guardrails = &domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "step_b", Action: domain.GuardBlock, Reason: "b is closed"}}}
	}})
	reply := f.say(t, `const a = await tools.step_a({ n: 1 });
try { await tools.step_b({ n: 2 }); return 'ran b'; } catch (e) { return { a: a.n, code: e.code, reason: e.reason }; }`)
	assert.Equal(t, `ran: {"result":{"a":1,"code":"tool.blocked","reason":"blocked by policy: b is closed"}}`, reply)
	assert.Equal(t, []string{"/step_a"}, f.paths())
}

// Test 6: a fork that answers tools from the record answers a program's
// inner calls from the origin's: the fork's program runs, and the service
// sees nothing new.
func TestRunAForkAnswersInnerCallsFromTheRecord(t *testing.T) {
	f := newRunFixture(t, runAppOpts{})
	assert.Equal(t, `ran: {"result":[1,2,3]}`, f.say(t, threeSteps))
	f.n.WaitAtRest(f.sid)
	require.Len(t, f.paths(), 3)

	ops := arbortest.Caller{Identity: domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee,
		Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}}}
	fork, err := arbortest.CallAs(ops.Context(f.n.Ctx), f.n.App.Stores.Coord, f.sid, "", f.n.App.ForkSession.Do, usecase.ForkSessionCmd{Replay: true,
		Intercepts: []domain.Intercept{{Cutpoint: "model", Mode: domain.InterceptRecorded}}})
	require.NoError(t, err)
	fid := fork.Session.ID
	var last usecase.FeedReplayResult
	for i := 0; i < 10; i++ {
		f.n.WaitAtRest(fid)
		last, err = arbortest.Call0(ops.Context(f.n.Ctx), f.n.App.Stores.Coord, fid, f.n.App.FeedReplay.Do)
		require.NoError(t, err)
		if last.Done {
			break
		}
		f.n.Kick()
	}
	require.True(t, last.Done, "%+v", last)
	r := f.n.WaitAtRest(fid)
	assert.Len(t, f.paths(), 3, "the fork's program was answered from the origin's record: %s", arbortest.Dump(r))
	var answered int
	for _, st := range r.Steps {
		var raws []json.RawMessage
		_ = json.Unmarshal(st.Entries, &raws)
		for _, raw := range raws {
			var e struct {
				Role, Phase string
				Arbor       *domain.ItemMeta
			}
			if json.Unmarshal(raw, &e) == nil && e.Role == "run" && e.Phase == "done" && e.Arbor != nil && e.Arbor.Intercepted == domain.InterceptRecorded {
				answered++
			}
		}
	}
	assert.GreaterOrEqual(t, answered, 3, "the fork's inner calls are marked recorded")
}

// An inner call whose handler holds at run time (ctx.needsApproval) has
// begun before it holds, on a tool whose setting is not replay; the answer
// reruns the program, and the call this turn decided takes its answer, not
// the resume rule's in-flight branch: approved, it runs once and the
// program gets its result; denied, the program gets the denial.
func TestRunAnInnerCallHeldAtRunTimeTakesItsAnswer(t *testing.T) {
	const refund = `
  .tool({ ...step('refund'), handler: async (args, ctx) => {
    if (!ctx.approved) return ctx.needsApproval('refund over $100');
    await svc.post('/refund', { headers: { 'Idempotency-Key': ctx.idempotencyKey ?? 'none' }, json: args });
    return { step: 'refund', n: args.n ?? 0, key: ctx.idempotencyKey };
  } })`
	const program = `const a = await tools.step_a({ n: 1 });
let r;
try { r = await tools.refund({ n: a.n + 1 }); } catch (e) { r = { n: -1, code: e.code }; }
return [a.n, r.n];`
	for _, annot := range []string{"", "annotations: { interrupted: 'ask' },", "annotations: { destructive: true, interrupted: 'park' },"} {
		t.Run("approved "+annot, func(t *testing.T) {
			f := newRunFixture(t, runAppOpts{annotations: annot, extra: refund})
			f.n.Say(f.sid, "desk", program, arbortest.ServiceCaller)
			held := f.waiting(t)
			assert.Equal(t, "refund", held.Tool)
			assert.Equal(t, domain.HoldApproval, held.Reason)
			assert.False(t, held.Interrupted)
			f.answer(t, map[string]any{"call_id": held.CallID, "approved": true})
			r := f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
			assert.Equal(t, `ran: {"result":[1,2]}`, arbortest.Replies(r, f.desk)[0])
			require.Equal(t, []string{"/step_a", "/refund"}, f.paths(), "the approved call ran once")
			assert.Equal(t, held.CallID, f.keys()[1])
			_, entries := f.journal()
			done := doneCalls(entries)
			require.Len(t, done, 2, "%+v", entries)
			assert.Nil(t, done[1].Error, "the approved call's result, not outcome unknown")
		})
		t.Run("denied "+annot, func(t *testing.T) {
			f := newRunFixture(t, runAppOpts{annotations: annot, extra: refund})
			f.n.Say(f.sid, "desk", program, arbortest.ServiceCaller)
			held := f.waiting(t)
			f.answer(t, map[string]any{"call_id": held.CallID, "approved": false, "note": "too large"})
			r := f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
			reply := arbortest.Replies(r, f.desk)[0]
			assert.Equal(t, `ran: {"result":[1,-1]}`, reply)
			assert.Equal(t, []string{"/step_a"}, f.paths(), "a denied call never runs")
			_, entries := f.journal()
			done := doneCalls(entries)
			require.Len(t, done, 2, "%+v", entries)
			require.NotNil(t, done[1].Error)
			assert.NotEqual(t, domain.CodeRunOutcomeUnknown, done[1].Error.Code, "the denial, not outcome unknown")
			assert.Contains(t, strings.ToLower(done[1].Error.Reason), "denied")
		})
	}
	t.Run("pending, answered by a result", func(t *testing.T) {
		f := newRunFixture(t, runAppOpts{extra: `
  .tool({ ...step('refund'), handler: async (args, ctx) => ctx.pending({ correlation: 'job-1', timeout: '10m' }) })`})
		f.n.Say(f.sid, "desk", program, arbortest.ServiceCaller)
		held := f.waiting(t)
		assert.Equal(t, domain.HoldExternal, held.Reason)
		f.answer(t, map[string]any{"call_id": held.CallID, "kind": "result", "result": map[string]any{"step": "refund", "n": 9}})
		r := f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
		assert.Equal(t, `ran: {"result":[1,9]}`, arbortest.Replies(r, f.desk)[0])
		assert.Equal(t, []string{"/step_a"}, f.paths())
	})
}
