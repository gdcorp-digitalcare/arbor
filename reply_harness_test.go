package arbor_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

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

// A typed final reply through a whole node: the outbox entry, the ledger,
// the hooks around the loop, a child's report, a resumed turn and a fork.

const typedApp = `import { agent, bundle, type AnyMessage } from '@arbor/sdk';

const said = (ms: AnyMessage[]): string => { const m = ms[0]; return m && m.kind === 'user_msg' ? m.payload.text : ''; };

const triage = { type: 'object', properties: { category: { enum: ['billing', 'bug', 'other'] }, urgency: { type: 'integer' } }, required: ['category', 'urgency'] };

const desk = agent('desk', { instructions: 'Desk: triage.' }).reply(triage, { retries: 1 }).hooks({
  beforeTurn: (ctx) => {
    const text = said(ctx.messages);
    if (text === 'answer') return ctx.answer({ category: 'other', urgency: 1 });
    if (text === 'answer in words') return ctx.answer('it is a bug');
  },
  afterTurn: (ctx, result) => {
    const text = said(ctx.messages);
    if (text === 'raise') result.value = { ...result.value, urgency: 3 };
    if (text === 'break') result.value = { ...result.value, category: 'refund' };
  },
});

const strict = agent('strict', { instructions: 'Strict: triage.' }).reply(triage, { retries: 0 });

// the model's place when the reply runs out of retries: a fallback value
const careful = agent('careful', { instructions: 'Careful: triage.' }).reply(triage, { retries: 0 }).hooks({
  onModelFailure: (ctx, failure) => {
    ctx.setState({ ...ctx.agent.state, failed: failure.code });
    return ctx.answer({ category: 'other', urgency: 1 });
  },
});

const helper = agent('helper', { instructions: 'Helper: classify the task.' }).reply(triage);
const lead = agent('lead', { instructions: 'Lead: delegate.' }).subagents(helper).hooks({
  report: (ctx) => {
    for (const m of ctx.messages) {
      if (m.kind === 'child_report') ctx.setState({ ...ctx.agent.state, got: m.payload.value ?? null, text: m.payload.text });
    }
  },
});

export default bundle({ app: 'typed', roots: [desk, strict, careful, lead], session: { exposed: [desk, strict, careful, lead] } });
`

const typedGood = `{"category":"bug","urgency":2}`

func typedModel(req model.Request) scripted.Reply {
	switch {
	case strings.HasPrefix(req.Instructions, "Lead:"):
		// The helper's report is a user message, and the children block
		// after the window a system message: the newest item of the request
		// is neither the call nor the report, and the report may land before
		// the call after the spawn or in a turn of its own. Whether the
		// report is in, and whether it spawned, are read off the whole request.
		if arbortest.AnyUserTextContains(req, "category") {
			return scripted.Text("noted")
		}
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCall && it.Name == "spawn" {
				return scripted.Text("delegated")
			}
		}
		return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "helper", "task": "classify: the site is down"}})
	case strings.HasPrefix(req.Instructions, "Helper:"):
		return scripted.Text(typedGood)
	}
	switch scripted.LastUserText(req) {
	case "bad":
		return scripted.Text(`{"category":"bug"}`)
	case "bad first":
		if noted(req) {
			return scripted.Text(typedGood)
		}
		return scripted.Text(`{"category":"bug"}`)
	}
	return scripted.Text(typedGood)
}

func typedNode(t *testing.T, opts ...arbortest.Option) (*arbortest.Node, string) {
	t.Helper()
	n := arbortest.New(t, append([]arbortest.Option{arbortest.WithResponder(typedModel)}, opts...)...)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(typedApp)}})
	n.PutSettings(domain.AppSettings{App: app,
		Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
	return n, app
}

func requestsOf(n *arbortest.Node, prefix string) []model.Request {
	var out []model.Request
	for _, r := range n.Model.Requests() {
		if strings.HasPrefix(r.Instructions, prefix) {
			out = append(out, r)
		}
	}
	return out
}

func valueOf(t *testing.T, p map[string]json.RawMessage) string {
	t.Helper()
	require.Contains(t, p, "value")
	return string(p["value"])
}

// A reply that passes carries its text and its value; the journal keeps
// what the model wrote.
func TestATypedReplyCarriesTextAndValue(t *testing.T) {
	n, app := typedNode(t)
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.Say(sid, "desk", "the site is down", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(replyPayloads(r, desk)) == 1 })
	p := replyPayloads(r, desk)[0]
	assert.JSONEq(t, typedGood, valueOf(t, p))
	assert.JSONEq(t, typedGood, arbortest.Replies(r, desk)[0])
	reqs := requestsOf(n, "Desk:")
	require.Len(t, reqs, 1)
	assert.Equal(t, model.FormatSchema, reqs[0].Format)
	assert.False(t, reqs[0].Stream, "no delta is asked for, so none is delivered")
}

// retries 0: the first reply that breaks the schema fails the turn, and
// nothing leaves but the platform's error. The agent parks at once
// (invalid_reply): the crash policy does not run the turn again, since the
// loop already spent what the declaration allows.
func TestATypedReplyWithNoRetries(t *testing.T) {
	n, app := typedNode(t)
	ses := n.Open(app, nil)
	sid, strict := ses.Session.ID, ses.Roots["strict"]
	n.Say(sid, "strict", "bad", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(outboxOfKind(r, strict, "error")) == 1 })
	assert.Empty(t, replyPayloads(r, strict))
	failure := string(outboxOfKind(r, strict, "error")[0])
	assert.Contains(t, failure, `"reason":"invalid_reply"`)
	assert.Contains(t, failure, domain.CodeInvalidReply)
	assert.Contains(t, failure, "urgency is required")
	assert.Contains(t, failure, "past its 0 retries", "one model call, and no retry")
	var parked bool
	for _, a := range r.Agents {
		parked = parked || (a.ID == strict && a.Status == domain.AgentParked)
	}
	assert.True(t, parked, "parked at once")
	for _, e := range r.Entries {
		assert.False(t, e.Kind == domain.LedgerEventTurnCrashed && e.FromAgent == strict, "no crash marker: the turn is not retried")
	}
	assert.Len(t, requestsOf(n, "Strict:"), 1, "the model was asked once")
}

// A typed agent's onModelFailure hook hears a reply that ran out of its
// retries and answers in the model's place with a value: the reply leaves
// typed, and the agent does not park.
func TestOnModelFailureAnswersATypedReplyThatRanOut(t *testing.T) {
	n, app := typedNode(t)
	ses := n.Open(app, nil)
	sid, careful := ses.Session.ID, ses.Roots["careful"]
	n.Say(sid, "careful", "bad", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(replyPayloads(r, careful)) == 1 })
	assert.JSONEq(t, `{"category":"other","urgency":1}`, valueOf(t, replyPayloads(r, careful)[0]))
	assert.Equal(t, domain.CodeInvalidReply, agentState(t, r, careful)["failed"], "the hook is told why")
	assert.Empty(t, outboxOfKind(r, careful, "error"))
	assert.Len(t, requestsOf(n, "Careful:"), 1)
	for _, a := range r.Agents {
		assert.False(t, a.ID == careful && a.Status == domain.AgentParked, "answered: not parked")
	}
}

// beforeTurn answers a typed agent with its value; text is refused.
func TestBeforeTurnAnswersATypedAgent(t *testing.T) {
	n, app := typedNode(t)
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.Say(sid, "desk", "answer", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(replyPayloads(r, desk)) == 1 })
	assert.JSONEq(t, `{"category":"other","urgency":1}`, valueOf(t, replyPayloads(r, desk)[0]))
	assert.Empty(t, requestsOf(n, "Desk:"), "answered: no model call")

	n.Say(sid, "desk", "answer in words", arbortest.ServiceCaller)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Kind == domain.LedgerEventTurnCrashed && e.FromAgent == desk && strings.Contains(string(e.Payload), "typed reply") {
				return true
			}
		}
		return false
	})
	assert.Len(t, replyPayloads(r, desk), 1, "the text answer never left")
}

// afterTurn replaces the value and the text follows; a value that breaks
// the schema fails the step at the emit.
func TestAfterTurnReplacesATypedValue(t *testing.T) {
	n, app := typedNode(t)
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.Say(sid, "desk", "raise", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(replyPayloads(r, desk)) == 1 })
	assert.JSONEq(t, `{"category":"bug","urgency":3}`, valueOf(t, replyPayloads(r, desk)[0]))
	assert.JSONEq(t, `{"category":"bug","urgency":3}`, arbortest.Replies(r, desk)[0])

	n.Say(sid, "desk", "break", arbortest.ServiceCaller)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Kind == domain.LedgerEventTurnCrashed && e.FromAgent == desk && strings.Contains(string(e.Payload), "category must be one of") {
				return true
			}
		}
		return false
	})
	assert.Len(t, replyPayloads(r, desk), 1, "the broken value never left")
}

// A typed child's report carries the value beside the text: the parent's
// report hook reads the value, its model the text.
func TestATypedChildsReportCarriesItsValue(t *testing.T) {
	n, app := typedNode(t)
	ses := n.Open(app, nil)
	sid, lead := ses.Session.ID, ses.Roots["lead"]
	n.Say(sid, "lead", "delegate it", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		s := map[string]any{}
		for _, a := range r.Agents {
			if a.ID == lead {
				_ = json.Unmarshal(a.State, &s)
			}
		}
		return s["got"] != nil
	})
	s := agentState(t, r, lead)
	got, _ := json.Marshal(s["got"])
	assert.JSONEq(t, typedGood, string(got), "the parent's report hook read the value")
	assert.JSONEq(t, typedGood, s["text"].(string), "the text is the value's JSON")
	var reports []string
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.Kind == string(domain.KindChildReport) {
			reports = append(reports, string(e.Payload))
		}
	}
	require.NotEmpty(t, reports)
	var body map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(reports[0]), &body))
	assert.JSONEq(t, typedGood, string(body["value"]))
	n.WaitQuiet(sid)
	sawText := false
	for _, req := range requestsOf(n, "Lead:") {
		for _, it := range req.Items {
			sawText = sawText || strings.Contains(it.Text(), `"category":"bug"`)
		}
	}
	assert.True(t, sawText, "the parent's model reads the report's text")
}

// A turn resumed after its reply was journaled (the final step lost) sends
// the value without a model call.
func TestAResumedTypedReplyStillSendsTheValue(t *testing.T) {
	coord := memory.NewCoordinationStore()
	n, app := typedNode(t, arbortest.WithArborOptions(arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.WaitQuiet(sid)
	var fired atomic.Bool
	coord.FailCommitWhen(func(c domain.StepCommit) bool {
		for _, s := range c.Out.Send {
			if c.AgentID == desk && s.Type == "reply" {
				fired.Store(true)
				return true
			}
		}
		return false
	}, errors.New("the node died here"))
	n.Say(sid, "desk", "the site is down", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(replyPayloads(r, desk)) == 1 })
	require.True(t, fired.Load(), "the reply's step was lost once")
	assert.JSONEq(t, typedGood, valueOf(t, replyPayloads(r, desk)[0]))
	assert.Len(t, requestsOf(n, "Desk:"), 1, "the resumed turn re-emits the journaled reply without asking again")
}

// A bad reply then a good one through a node: two calls, one reply, the
// note in the second call's window.
func TestATypedReplyIsAskedAgainThroughANode(t *testing.T) {
	n, app := typedNode(t)
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.Say(sid, "desk", "bad first", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(replyPayloads(r, desk)) == 1 })
	n.WaitQuiet(sid)
	reqs := requestsOf(n, "Desk:")
	require.Len(t, reqs, 2)
	assert.True(t, noted(reqs[1]))
	assert.JSONEq(t, typedGood, valueOf(t, replyPayloads(r, desk)[0]))
	assert.Len(t, replyPayloads(n.Ledger(sid), desk), 1)
}

// A fork of a typed agent's turn, its model answered from the origin's
// record, still produces the value: a recorded response is checked like a
// live one.
func TestAForkOfATypedTurnProducesTheValue(t *testing.T) {
	n, app := typedNode(t)
	ops := arbortest.Caller{Identity: domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee,
		Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}}}
	origin := n.Open(app, nil)
	sid, desk := origin.Session.ID, origin.Roots["desk"]
	n.Say(sid, "desk", "the site is down", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(replyPayloads(r, desk)) == 1 })
	n.WaitAtRest(sid)
	asked := len(n.Model.Requests())

	fork, err := arbortest.CallAs(ops.Context(n.Ctx), n.App.Stores.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{Replay: true,
		Intercepts: []domain.Intercept{{Cutpoint: "model", Mode: domain.InterceptRecorded}}})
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
	r := n.WaitAtRest(fid)
	forked := fork.Agents[desk]
	require.NotEmpty(t, forked)
	got := replyPayloads(r, forked)
	require.Len(t, got, 1, "%s", arbortest.Dump(r))
	assert.JSONEq(t, typedGood, valueOf(t, got[0]))
	assert.Equal(t, asked, len(n.Model.Requests()), "the fork's model was the record")
}

// leadSpawns is how many spawns the lead's newest request holds.
func leadSpawns(n *arbortest.Node) int {
	reqs := requestsOf(n, "Lead:")
	if len(reqs) == 0 {
		return 0
	}
	c := 0
	for _, it := range reqs[len(reqs)-1].Items {
		if it.Kind() == domain.ItemFunctionCall && it.Name == "spawn" {
			c++
		}
	}
	return c
}

// The lead's model spawns the helper once, whichever message is the newest
// when it is asked again: the helper's report is a user message too, and the
// children block that follows the window is a system message, so the newest
// item of a request is neither the call nor the report. It once read the
// newest item for the report and spawned a second helper after every report,
// the one in its own turn included.
func TestTypedModelLeadSpawnsOnceWhateverTheNewestItemIs(t *testing.T) {
	const tail = "Your children:\n- helper-1 · helper — idle, awaiting report"
	spawn := domain.FunctionCall("c1", "spawn", `{"template":"helper","task":"classify"}`)
	spawned := domain.FunctionResult("c1", "spawn", `{"agent_id":"a1"}`)
	report := domain.UserText("[report from a1] " + typedGood)
	ask := func(items ...domain.Item) scripted.Reply {
		return typedModel(model.Request{Instructions: "Lead: delegate.", Items: items})
	}

	r := ask(domain.UserText("delegate it"))
	require.Len(t, r.Calls, 1)
	assert.Equal(t, "spawn", r.Calls[0].Name, "asked to delegate, it spawns")

	r = ask(domain.UserText("delegate it"), spawn, spawned, domain.SystemText(tail))
	assert.Empty(t, r.Calls, "%+v", r)
	assert.Equal(t, "delegated", r.Text, "spawned and nothing back yet")

	r = ask(domain.UserText("delegate it"), spawn, spawned, report, domain.SystemText(tail))
	assert.Empty(t, r.Calls, "the report landed before its next call: it does not spawn again: %+v", r)
	assert.Equal(t, "noted", r.Text)

	r = ask(domain.UserText("delegate it"), spawn, spawned, domain.AssistantText("delegated"), report, domain.SystemText(tail))
	assert.Empty(t, r.Calls, "the report in a turn of its own: it does not spawn again: %+v", r)
	assert.Equal(t, "noted", r.Text)
}

// reportHold is the kernel's store with the lead's spawn step held, after it
// committed, until the helper's report is committed too: the lead's next
// model call is then asked with the report already in its inbox, the order a
// loaded runner produces when the helper is quick.
type reportHold struct {
	domain.CoordinationStore
	lead     atomic.Value // string: the lead's id, set once the session is open
	reported chan struct{}
	once     sync.Once
}

func (s *reportHold) CommitStep(ctx context.Context, cm domain.StepCommit, now time.Time) error {
	if err := s.CoordinationStore.CommitStep(ctx, cm, now); err != nil {
		return err
	}
	lead, _ := s.lead.Load().(string)
	if lead == "" {
		return nil
	}
	for _, snd := range cm.Out.Send {
		switch {
		case cm.AgentID != lead && snd.Type == string(domain.KindChildReport):
			s.once.Do(func() { close(s.reported) })
		case cm.AgentID == lead && snd.Spawn != nil:
			select {
			case <-s.reported:
			case <-time.After(20 * time.Second): // a hang guard
			}
		}
	}
	return nil
}

// The helper's report lands before the lead's model call that follows its
// spawn (forced), or in a turn of its own (not): the lead has spawned once.
func TestALeadSpawnsOnceWhetherTheReportLandsBeforeItsNextCallOrAfter(t *testing.T) {
	for _, forced := range []bool{true, false} {
		name := map[bool]string{true: "report before the next call", false: "report in a turn of its own"}[forced]
		t.Run(name, func(t *testing.T) {
			var hold *reportHold
			var opts []arbortest.Option
			if forced {
				hold = &reportHold{CoordinationStore: memory.NewCoordinationStore(), reported: make(chan struct{})}
				opts = append(opts, arbortest.WithArborOptions(arbor.WithStores(hold, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
			}
			n, app := typedNode(t, opts...)
			ses := n.Open(app, nil)
			sid, lead := ses.Session.ID, ses.Roots["lead"]
			if hold != nil {
				hold.lead.Store(lead)
			}
			n.Say(sid, "lead", "delegate it", arbortest.ServiceCaller)
			r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
				s := map[string]any{}
				for _, a := range r.Agents {
					if a.ID == lead {
						_ = json.Unmarshal(a.State, &s)
					}
				}
				return s["got"] != nil
			})
			r = n.WaitQuiet(sid)
			helpers := 0
			for _, a := range r.Agents {
				if a.ParentID == lead {
					helpers++
				}
			}
			assert.Equal(t, 1, helpers, "one helper:\n%s", arbortest.Dump(r))
			assert.Equal(t, 1, leadSpawns(n), "the lead spawned once:\n%s", arbortest.Dump(r))
			if forced {
				reqs := requestsOf(n, "Lead:")
				require.GreaterOrEqual(t, len(reqs), 2)
				assert.True(t, arbortest.AnyUserTextContains(reqs[1], `"category":"bug"`), "the report was in the request of the call after the spawn")
			}
		})
	}
}
