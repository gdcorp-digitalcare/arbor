package arbor_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// A tool call's idempotency key (model.md §3.3): the call's id, as the
// model response recorded it. A script tool reads it as
// ctx.idempotencyKey and hands it to the service it changes.
var bookingApp = bookingAppWith("")

// bookingAppWith is the booking app with its tool's annotations (the
// ToolDef's annotations, as written in the source: "" declares none).
func bookingAppWith(annotations string) string {
	return strings.Replace(bookingAppSource, "  params: { type: 'object' },\n", "  params: { type: 'object' },\n"+annotations, 1)
}

const bookingAppSource = `import { agent, bundle } from '@arbor/sdk';
import { endpoint } from 'arbor:http';

const bookings = endpoint('bookings');

const desk = agent('desk', { instructions: 'You book tables.' }).wake('chat').tool({
  name: 'book',
  description: 'Book a table.',
  params: { type: 'object' },
  handler: async (_args, ctx) => {
    await bookings.post('/bookings', { headers: { 'Idempotency-Key': ctx.idempotencyKey ?? 'none' }, json: { table: 4 } });
    return { key: ctx.idempotencyKey };
  },
});

export default bundle({
  app: 'desk',
  roots: [desk],
  session: { exposed: [desk] },
  http: { bookings: { url: 'https://bookings.example/api' } },
});
`

type bookingFixture struct {
	n     *arbortest.Node
	coord *memory.CoordinationStore
	tr    *httpTransport
	app   string
}

// bookingModel books on every user message and then answers with what the
// tool returned.
func bookingModel(req model.Request) scripted.Reply {
	if scripted.CalledSinceUser(req, "book") {
		return scripted.Text("booked: " + scripted.Last(req).OutputText())
	}
	return scripted.Calls(scripted.Call{Name: "book", Args: map[string]any{}})
}

func newBookingFixture(t *testing.T) *bookingFixture {
	t.Helper()
	return newBookingFixtureOf(t, bookingApp)
}

func newBookingFixtureOf(t *testing.T, src string) *bookingFixture {
	t.Helper()
	f := &bookingFixture{coord: memory.NewCoordinationStore(), tr: &httpTransport{}}
	f.n = arbortest.New(t, arbortest.WithResponder(bookingModel), arbortest.WithArborOptions(
		arbor.WithStores(f.coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
		arbor.WithHTTPTransport(f.tr),
		arbor.WithHTTPResolver(publicDNS{}),
	))
	f.app = f.n.Publish(fstest.MapFS{"app.ts": {Data: []byte(src)}})
	f.n.PutSettings(domain.AppSettings{App: f.app,
		Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})},
	})
	return f
}

// keysSent is the Idempotency-Key of every request the service got.
func (f *bookingFixture) keysSent() []string {
	var out []string
	for _, r := range f.tr.requests() {
		out = append(out, r.Header.Get("Idempotency-Key"))
	}
	return out
}

// bookCalls is the call id of every book call the model made, in order.
func (f *bookingFixture) bookCalls() []string {
	seen := map[string]bool{}
	var out []string
	for _, req := range f.n.Model.Requests() {
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCall && it.Name == "book" && !seen[it.CallID] {
				seen[it.CallID] = true
				out = append(out, it.CallID)
			}
		}
	}
	return out
}

// The key is the call's id: the handler reads it, the service gets it, and
// another call (the next message's) carries another.
func TestAScriptToolReadsItsCallsIdempotencyKey(t *testing.T) {
	f := newBookingFixture(t)
	n := f.n
	ses := n.Open(f.app, nil)
	desk := ses.Roots["desk"]
	n.Say(ses.Session.ID, "desk", "a table for two", arbortest.ServiceCaller)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	n.Say(ses.Session.ID, "desk", "and another", arbortest.ServiceCaller)
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 2 })

	calls := f.bookCalls()
	require.Len(t, calls, 2, arbortest.Dump(r))
	assert.NotEqual(t, calls[0], calls[1])
	assert.Equal(t, calls, f.keysSent(), "the service got each call's id as its key")
	replies := arbortest.Replies(r, desk)
	assert.Contains(t, replies[0], `"key":"`+calls[0]+`"`, "the handler returned the key it read")
	assert.Contains(t, replies[1], `"key":"`+calls[1]+`"`)
}

// A crash mid-call: the step that journals the tool's result is lost (the
// node died there), and the next claim resumes the turn under the resume
// rule. This tool declares neither readOnly nor idempotent, so the rule
// does not run it again: the call is journaled "outcome unknown" and the
// service saw one request, with the call's key. Had it run again it would
// have carried the same key: the id is the journaled call's
// (loop.TestAToolCallsIdempotencyKeyHoldsAcrossAResume shows the rerun).
func TestAScriptToolsKeyAcrossACrashMidCall(t *testing.T) {
	f := newBookingFixture(t)
	n := f.n
	ses, desk := f.crashMidCall(t)
	r := n.WaitLedger(ses, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })

	calls := f.bookCalls()
	require.Len(t, calls, 1, arbortest.Dump(r))
	assert.Equal(t, calls, f.keysSent(), "one request, under the call's key")
	assert.True(t, strings.Contains(f.resultOf(calls[0]), "outcome unknown"), "not run again: %s", f.resultOf(calls[0]))
}

// crashMidCall opens a session and has the desk book a table, with the
// step that journals the tool's result lost (the node died there): the
// next claim resumes the turn under the resume rule.
func (f *bookingFixture) crashMidCall(t *testing.T) (session, desk string) {
	t.Helper()
	n := f.n
	ses := n.Open(f.app, nil)
	desk = ses.Roots["desk"]
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(r.Steps) >= 1 })
	failed := false
	f.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		if failed || c.AgentID != desk || !bytes.Contains(c.Out.Recorded, []byte(`function_call_result`)) {
			return false
		}
		failed = true
		return true
	}, errors.New("the node died here"))
	n.Say(ses.Session.ID, "desk", "a table for two", arbortest.ServiceCaller)
	return ses.Session.ID, desk
}

// resultOf is the result the model read for the call.
func (f *bookingFixture) resultOf(callID string) string {
	var result string
	for _, req := range f.n.Model.Requests() {
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCallResult && it.CallID == callID {
				result = it.OutputText()
			}
		}
	}
	return result
}

// A script tool that declares itself idempotent (ToolDef.annotations) is
// run again by the resume rule, as a registry tool is: the service gets the
// call twice, under one key, and the model reads the second run's result.
func TestAnIdempotentScriptToolRunsAgainAcrossACrashMidCall(t *testing.T) {
	f := newBookingFixtureOf(t, bookingAppWith("  annotations: { idempotent: true },\n"))
	ses, desk := f.crashMidCall(t)
	r := f.n.WaitLedger(ses, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })

	calls := f.bookCalls()
	require.Len(t, calls, 1, arbortest.Dump(r))
	assert.Equal(t, []string{calls[0], calls[0]}, f.keysSent(), "run again, under the same key")
	assert.Contains(t, f.resultOf(calls[0]), `"key":"`+calls[0]+`"`, "the rerun's result")
	assert.NotContains(t, f.resultOf(calls[0]), "outcome unknown")
}

// A script tool in flight at the crash whose setting is park parks the
// actor: the resume rule never runs it again, nor guesses its outcome.
func TestAScriptToolThatSaysParkParksAcrossACrashMidCall(t *testing.T) {
	f := newBookingFixtureOf(t, bookingAppWith("  annotations: { destructive: true, interrupted: 'park' },\n"))
	ses, desk := f.crashMidCall(t)
	f.n.WaitLedger(ses, func(r usecase.ReadLedgerResult) bool {
		return arbortest.AgentOf(t, r, desk).Status == domain.AgentParked
	})
	assert.Len(t, f.keysSent(), 1, "never run again")
}

// A destructive script tool with no setting in flight at the crash is not
// run again and does not park: the model reads its outcome as unknown, and
// the turn goes on.
func TestADestructiveScriptToolReadsUnknownAcrossACrashMidCall(t *testing.T) {
	f := newBookingFixtureOf(t, bookingAppWith("  annotations: { destructive: true },\n"))
	ses, desk := f.crashMidCall(t)
	r := f.n.WaitLedger(ses, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	calls := f.bookCalls()
	require.Len(t, calls, 1, arbortest.Dump(r))
	assert.Len(t, f.keysSent(), 1, "never run again")
	assert.Contains(t, f.resultOf(calls[0]), "outcome unknown")
	assert.NotEqual(t, domain.AgentParked, arbortest.AgentOf(t, r, desk).Status)
}

// A script tool whose setting is ask, in flight at the crash, is held as an
// approval to run it again; approved, it runs under the same key.
func TestAScriptToolThatAsksIsHeldAcrossACrashMidCall(t *testing.T) {
	f := newBookingFixtureOf(t, bookingAppWith("  annotations: { interrupted: 'ask' },\n"))
	ses, desk := f.crashMidCall(t)
	f.n.WaitLedger(ses, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, desk, domain.OutboxCallWaiting)
	})
	calls, err := arbortest.Call0(arbortest.ServiceCaller.Context(f.n.Ctx), f.n.App.ListCalls.Coord, ses, f.n.App.ListCalls.Do)
	require.NoError(t, err)
	require.Len(t, calls, 1)
	held := calls[0].Call
	assert.Equal(t, "book", held.Tool)
	assert.Equal(t, domain.HoldApproval, held.Reason)
	assert.True(t, held.Interrupted)
	assert.Equal(t, domain.InterruptedPrompt("book"), held.Prompt)
	assert.Len(t, f.keysSent(), 1, "not run again before the answer")

	raw, _ := json.Marshal(map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": held.CallID, "approved": true})
	_, err = arbortest.CallAs(arbortest.ServiceCaller.Context(f.n.Ctx), f.n.App.PostMessage.Coord, ses, "", f.n.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: desk, Kind: domain.KindClientEvent, Payload: raw})
	require.NoError(t, err)
	f.n.WaitLedger(ses, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	assert.Equal(t, []string{held.CallID, held.CallID}, f.keysSent(), "run again, under the same key")
}

// A fork's run of the same call (the model answered from the origin's
// record, the tool live) is another run: the call carries a key of its
// own, not the origin's, so a service that has seen the origin's key does
// the fork's work instead of answering with the origin's.
func TestAForksRunOfACallCarriesAnotherKey(t *testing.T) {
	f := newBookingFixture(t)
	n := f.n
	ops := arbortest.Caller{Identity: domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee,
		Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}}}
	origin := n.Open(f.app, nil)
	sid := origin.Session.ID
	desk := origin.Roots["desk"]
	n.Say(sid, "desk", "a table for two", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	n.WaitAtRest(sid)
	require.Len(t, f.keysSent(), 1)

	fork, err := arbortest.CallAs(ops.Context(n.Ctx), n.App.Stores.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{Replay: true,
		Intercepts: []domain.Intercept{{Cutpoint: "model", Mode: domain.InterceptRecorded}, {Cutpoint: "tool:book", Mode: domain.InterceptLive}}})
	require.NoError(t, err)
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
	require.True(t, last.Done, "%+v", last)
	n.WaitAtRest(fid)

	keys := f.keysSent()
	require.Len(t, keys, 2, "the fork ran the tool live: %s", arbortest.Dump(n.Ledger(fid)))
	assert.NotEqual(t, keys[0], keys[1], "the fork's run carries a key of its own")
}
