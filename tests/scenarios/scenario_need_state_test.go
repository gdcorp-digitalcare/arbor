package scenarios_test

import (
	"context"
	"encoding/json"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A need that is a held call says whether it is answered (console ask S24)
// on every store: the desk holds a client call, the views list it waiting;
// an operator answers it while nothing runs (node one stopped), and the
// views still list it, now answered, the tallies unchanged; node two takes
// the answer and the need is gone.

func TestAHeldNeedSaysAnsweredInMemory(t *testing.T) { runNeedState(t, memoryShared) }

func TestAHeldNeedSaysAnsweredOnSQLite(t *testing.T) { runNeedState(t, sqliteShared) }

func runNeedState(t *testing.T, stores sharedStores) {
	shared := stores(t)
	one := answerTwiceNode(t, shared, 1, answerTwiceModel, arbortest.Start)
	app := one.Publish(fstest.MapFS{"app.ts": {Data: []byte(answerTwiceApp)}})
	callers, _, sid, desk, callID, _ := answerTwiceSession(t, one, app)
	ops := callers["ops"]

	// every view that lists a need, as the operator: the need's state
	views := func(n *arbortest.Node) map[string]string {
		t.Helper()
		ctx := ops.Context(context.Background())
		s, err := n.App.Stores.Coord.GetSession(ctx, sid)
		require.NoError(t, err)
		out := map[string]string{}
		held := func(view string, ns []usecase.SessionNeed) {
			for _, x := range ns {
				if x.Kind == "held" && x.CallID == callID {
					out[view] = x.State
					return
				}
			}
			out[view] = "(not listed)"
		}
		flat := func(ns []usecase.SessionNeedIn) []usecase.SessionNeed {
			var r []usecase.SessionNeed
			for _, x := range ns {
				r = append(r, x.SessionNeed)
			}
			return r
		}
		c := domain.SessionCaller(domain.IdentityFrom(ctx), s)
		ov, err := n.App.SessionViews.Overview(ctx, c)
		require.NoError(t, err)
		held("session view/overview", ov.NeedsMe)
		ac, err := n.App.SessionViews.Actor(ctx, c, desk)
		require.NoError(t, err)
		held("session actor view", ac.Needs)
		rows, err := n.App.AppViews.Sessions(ctx, app, usecase.AppSessionsQuery{})
		require.NoError(t, err)
		for _, r := range rows.Rows {
			if r.ID == sid {
				held("app view/sessions", r.NeedsMe)
			}
		}
		ao, err := n.App.AppViews.Overview(ctx, app, usecase.DayQuery{})
		require.NoError(t, err)
		held("app view/overview", flat(ao.NeedsMe))
		home, err := n.App.EnvViews.Home(ctx, usecase.DayQuery{})
		require.NoError(t, err)
		held("env views/home", flat(home.NeedsMe))
		list, err := n.App.EnvViews.AppsList(ctx, usecase.EnvAppsQuery{App: app})
		require.NoError(t, err)
		require.Len(t, list.Apps, 1)
		held("env views/apps", flat(list.Apps[0].Items.Sessions))
		return out
	}
	tally := func(n *arbortest.Node) (int, int) {
		ctx := ops.Context(context.Background())
		rows, err := n.App.AppViews.Sessions(ctx, app, usecase.AppSessionsQuery{})
		require.NoError(t, err)
		home, err := n.App.EnvViews.Home(ctx, usecase.DayQuery{})
		require.NoError(t, err)
		require.Len(t, home.Apps, 1)
		return rows.Counts.NeedsMe, home.Apps[0].NeedsMe
	}
	all := func(state string) map[string]string {
		return map[string]string{"session view/overview": state, "session actor view": state, "app view/sessions": state,
			"app view/overview": state, "env views/home": state, "env views/apps": state}
	}
	assert.Equal(t, all(usecase.CallWaiting), views(one), "held, no answer: waiting")
	sessions, items := tally(one)
	require.Equal(t, 1, sessions)

	one.Stop() // nothing runs from here until node two
	payload, err := json.Marshal(map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": callID, "result": map[string]string{"slot": "tuesday"}})
	require.NoError(t, err)
	_, err = arbortest.CallAs(ops.Context(context.Background()), one.App.PostMessage.Coord, sid, "", one.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: desk, Kind: domain.KindClientEvent, Payload: payload})
	require.NoError(t, err)
	assert.Equal(t, all(usecase.CallAnswered), views(one), "answered, not yet taken: the need stays, answered")
	s2, i2 := tally(one)
	assert.Equal(t, sessions, s2, "the tallies count an answered call as before")
	assert.Equal(t, items, i2)

	two := answerTwiceNode(t, shared, 2, answerTwiceModel, one.Clock.Now().Add(time.Minute))
	two.Kick()
	two.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return len(arbortest.Replies(r, desk)) == 1 && arbortest.Quiet(r)
	})
	assert.Equal(t, all("(not listed)"), views(two), "taken: the need is gone")
}
