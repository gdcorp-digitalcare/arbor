package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A need that is a held call says whether an answer to it has landed
// (console ask S24): state waiting until one has (pending in the actor's
// inbox before its turn takes it), answered from then until the call leaves
// the actor's state, by the reading the calls listing makes
// (usecase.CallAnswers). The need stays listed while answered, and every
// tally counts it as before. A need that is not a held call has no state.

// needStateWorld is a session of care whose root "one" holds a client call
// c1 and whose root "two" is parked, with every view that lists a need.
type needStateWorld struct {
	e       *env
	sid     string
	one     string
	views   usecase.SessionViews
	env     usecase.EnvViews
	app     usecase.AppViews
	session domain.Session
}

func newNeedStateWorld(t *testing.T, to *domain.CallAddressee) *needStateWorld {
	t.Helper()
	e := newEnv(t)
	created := e.createCare(t, customer)
	w := &needStateWorld{e: e, sid: created.Session.ID, one: created.Roots["one"]}
	e.bootAgent(t, w.one)
	e.holdCallsAsCommitted(t, w.one, domain.HeldCall{CallID: "c1", Tool: "pick_delivery_slot", Reason: domain.HoldClient, To: to, RequestedAt: e.clock.Now()})
	e.bootAgent(t, created.Roots["two"])
	e.commitFinal(t, created.Roots["two"], domain.AgentParked)
	var err error
	w.session, err = e.coord.GetSession(context.Background(), w.sid)
	require.NoError(t, err)
	answers := usecase.CallAnswers{Coord: e.coord, Clock: e.clock}
	w.env = usecase.EnvViews{Answers: answers, Clock: e.clock, Coord: e.coord, Catalog: e.cat,
		Apps: func(context.Context) ([]usecase.AppSummary, error) {
			return []usecase.AppSummary{{App: "care", LatestRevision: 1, LatestVersion: "1.0.0"}}, nil
		},
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) { return nil, nil }}
	w.app = usecase.AppViews{Env: w.env, Coord: e.coord}
	w.views = usecase.SessionViews{Answers: answers, Get: e.get.Do, ReadLedger: usecase.ReadLedger{Coord: e.coord}.Do, Clock: e.clock}
	return w
}

// answer posts the call's answer as an operator; the agent's turn has not
// taken it.
func (w *needStateWorld) answer(t *testing.T) {
	t.Helper()
	_, err := call(as(employee), w.e.post.Coord, w.sid, "", w.e.post.Do, usecase.PostMessageCmd{AgentID: w.one, Kind: domain.KindClientEvent,
		Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"c1","result":{"slot":"mon"}}`)})
	require.NoError(t, err)
}

// consume is the answering turn's final step: it takes the answer and
// commits the state without the call.
func (w *needStateWorld) consume(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := w.e.coord.ClaimAgent(ctx, w.one, "node-a", 30*time.Second, w.e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	state := domain.WithHeld(json.RawMessage(`{}`), nil)
	require.NoError(t, coordtest.CommitStamped(ctx, w.e.coord, c.Due, domain.StepCommit{AgentID: w.one, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: seqs, State: state, Projection: domain.ProjectAgent(state), Done: true}}, w.e.clock.Now()))
	require.NoError(t, w.e.coord.ReleaseLease(ctx, w.one, c.Agent.Epoch))
}

// read is every view's needs, by view, read as caller (the session's) and
// as the context's identity (the lists').
func (w *needStateWorld) read(t *testing.T, ctx context.Context, c domain.Caller) map[string][]usecase.SessionNeed {
	t.Helper()
	out := map[string][]usecase.SessionNeed{}
	flat := func(ns []usecase.SessionNeedIn) []usecase.SessionNeed {
		var r []usecase.SessionNeed
		for _, n := range ns {
			r = append(r, n.SessionNeed)
		}
		return r
	}
	ov, err := w.views.Overview(ctx, c)
	require.NoError(t, err)
	out["session view/overview"] = ov.NeedsMe
	ac, err := w.views.Actor(ctx, c, "one")
	require.NoError(t, err)
	out["session actor view"] = ac.Needs
	rows, err := w.app.Sessions(ctx, "care", usecase.AppSessionsQuery{})
	require.NoError(t, err)
	require.Len(t, rows.Rows, 1)
	out["app view/sessions"] = rows.Rows[0].NeedsMe
	ao, err := w.app.Overview(ctx, "care", usecase.DayQuery{})
	require.NoError(t, err)
	out["app view/overview"] = flat(ao.NeedsMe)
	home, err := w.env.Home(ctx, usecase.DayQuery{})
	require.NoError(t, err)
	out["env views/home"] = flat(home.NeedsMe)
	apps, err := w.env.AppsList(ctx, usecase.EnvAppsQuery{App: "care"})
	require.NoError(t, err)
	out["env views/apps"] = flat(apps.Apps[0].Items.Sessions)
	return out
}

// tallies are the counts every view makes of the needs.
type needTallies struct {
	rowsNeedsMe       int
	homeNeedsMe       int
	homeNeedsMeSess   int
	appsHeld, appsPrk int
	appsSessions      int
	rowNeedsLen       int
}

func (w *needStateWorld) tallies(t *testing.T, ctx context.Context) needTallies {
	t.Helper()
	rows, err := w.app.Sessions(ctx, "care", usecase.AppSessionsQuery{})
	require.NoError(t, err)
	home, err := w.env.Home(ctx, usecase.DayQuery{})
	require.NoError(t, err)
	apps, err := w.env.AppsList(ctx, usecase.EnvAppsQuery{})
	require.NoError(t, err)
	return needTallies{rowsNeedsMe: rows.Counts.NeedsMe, rowNeedsLen: len(rows.Rows[0].NeedsMe), homeNeedsMe: home.Apps[0].NeedsMe, homeNeedsMeSess: home.Apps[0].NeedsMeSessions,
		appsHeld: apps.Apps[0].NeedsMe.Held, appsPrk: apps.Apps[0].NeedsMe.Parked, appsSessions: apps.Apps[0].NeedsMe.Sessions}
}

func stateOf(t *testing.T, view string, ns []usecase.SessionNeed, kind string) string {
	t.Helper()
	for _, n := range ns {
		if n.Kind == kind {
			return n.State
		}
	}
	t.Fatalf("%s lists no %s need: %+v", view, kind, ns)
	return ""
}

func TestNeedState_AHeldCallSaysWaitingThenAnsweredThenIsGone(t *testing.T) {
	w := newNeedStateWorld(t, nil)
	ctx := as(employee)
	caller := domain.SessionCaller(employee, w.session)

	waiting := w.read(t, ctx, caller)
	require.Len(t, waiting, 6)
	for view, ns := range waiting {
		assert.Equal(t, usecase.CallWaiting, stateOf(t, view, ns, "held"), view)
		if view != "session actor view" { // the actor "one" holds the call; "two" is the parked one
			assert.Equal(t, "", stateOf(t, view, ns, "park"), view+": a park is not a held call")
		}
	}
	before := w.tallies(t, ctx)
	require.Equal(t, needTallies{rowsNeedsMe: 1, rowNeedsLen: 2, homeNeedsMe: 2, homeNeedsMeSess: 1, appsHeld: 1, appsPrk: 1, appsSessions: 1}, before)

	// answered, and its turn has not taken it: the need stays, says so
	w.answer(t)
	answered := w.read(t, ctx, caller)
	for view, ns := range answered {
		assert.Equal(t, usecase.CallAnswered, stateOf(t, view, ns, "held"), view)
		if view != "session actor view" {
			assert.Equal(t, "", stateOf(t, view, ns, "park"), view)
		}
	}
	assert.Equal(t, before, w.tallies(t, ctx), "every tally counts an answered call as it did")

	// the state is the calls listing's reading
	list := usecase.ListCalls{Coord: w.e.coord, Clock: w.e.clock}
	got, err := list.Do(ctx, caller)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, got[0].State, stateOf(t, "calls", answered["session view/overview"], "held"))

	// the turn takes the answer: the call is out of the actor's state
	w.consume(t)
	gone := w.read(t, ctx, caller)
	for view, ns := range gone {
		for _, n := range ns {
			assert.NotEqual(t, "held", n.Kind, view)
		}
	}
}

// Who sees a need is unchanged: the views list every need whoever reads
// them, MayAnswer says whether this reader may answer it, and state is the
// same for every reader.
func TestNeedState_AReaderWhoMayNotAnswerStillSeesTheNeedWithItsState(t *testing.T) {
	w := newNeedStateWorld(t, &domain.CallAddressee{Operators: true})
	w.answer(t)
	creator := domain.SessionCaller(customer, w.session)
	ov, err := w.views.Overview(as(customer), creator)
	require.NoError(t, err)
	var held usecase.SessionNeed
	for _, n := range ov.NeedsMe {
		if n.Kind == "held" {
			held = n
		}
	}
	assert.False(t, held.MayAnswer, "an operators' call is not the creator's to answer")
	assert.Equal(t, usecase.CallAnswered, held.State)
	home, err := w.env.Home(as(customer), usecase.DayQuery{})
	require.NoError(t, err)
	require.NotEmpty(t, home.NeedsMe)
	for _, n := range home.NeedsMe {
		if n.Kind == "held" {
			assert.False(t, n.MayAnswer)
			assert.Equal(t, usecase.CallAnswered, n.State)
		}
	}
}

// A node that wires no answers read (the zero CallAnswers) serves no state.
func TestNeedState_WithoutTheReadNoNeedCarriesAState(t *testing.T) {
	w := newNeedStateWorld(t, nil)
	w.views.Answers, w.env.Answers = usecase.CallAnswers{}, usecase.CallAnswers{}
	ov, err := w.views.Overview(as(employee), domain.SessionCaller(employee, w.session))
	require.NoError(t, err)
	for _, n := range ov.NeedsMe {
		assert.Equal(t, "", n.State)
	}
	home, err := w.env.Home(as(employee), usecase.DayQuery{})
	require.NoError(t, err)
	for _, n := range home.NeedsMe {
		assert.Equal(t, "", n.State)
	}
}
