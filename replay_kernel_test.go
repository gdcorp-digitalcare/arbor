package arbor_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog/catalogtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// lookupThenSay is a responder that calls lookup once after each user
// message, then says done, keeping every request it was asked.
type lookupThenSay struct {
	mu    sync.Mutex
	asked []model.Request
}

func (l *lookupThenSay) respond(req model.Request) scripted.Reply {
	l.mu.Lock()
	l.asked = append(l.asked, req)
	l.mu.Unlock()
	if scripted.CalledSinceUser(req, "lookup") {
		return scripted.Text("done")
	}
	return scripted.Calls(scripted.Call{Name: "lookup", Args: map[string]any{}})
}

// of is the requests whose instructions hold marker.
func (l *lookupThenSay) of(marker string) []model.Request {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []model.Request
	for _, r := range l.asked {
		if strings.Contains(r.Instructions, marker) {
			out = append(out, r)
		}
	}
	return out
}

func toolOf(t *testing.T, req model.Request, name string) model.Tool {
	t.Helper()
	for _, tl := range req.Tools {
		if tl.Name == name {
			return tl
		}
	}
	t.Fatalf("no tool %s in the request", name)
	return model.Tool{}
}

// variantsNode is a node off --dev with the variants app published and a
// live session of it that has talked once (lookup called, then done).
func variantsNode(t *testing.T, l *lookupThenSay, opts ...arbortest.Option) (*arbortest.Node, string, string, int64) {
	t.Helper()
	opts = append([]arbortest.Option{arbortest.WithConfig(func(c *arbor.Config) { c.Dev = false }), arbortest.WithResponder(l.respond)}, opts...)
	n := arbortest.New(t, opts...)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(variantsApp)}, "prompts/style.md": {Data: []byte("Be warm.")}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	res, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app})
	require.NoError(t, err)
	sid := res.Session.ID
	front := n.Say(sid, "front", "hi", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	es := n.WaitQuiet(sid).Entries
	return n, app, sid, es[len(es)-1].Pos
}

// A replay's spend and activity count in no stats (model.md §2.12
// "Replays"), end to end on a node: with a live session's stats read, a
// replay opened fresh, run, closed and swept leaves every grouping as it
// was (revision, app and ingress from the store; actor and model from the
// metrics), and the spend record holds nothing of it; the live session,
// closed, is recorded.
func TestAReplayCountsInNoStatsOnANode(t *testing.T) {
	l := &lookupThenSay{}
	n, app, sid, _ := variantsNode(t, l, arbortest.WithArborOptions(arbor.WithPricer(price.Func(func(context.Context, price.Request) (domain.Cost, error) {
		return domain.Priced(700, "stats", ""), nil
	}))))
	svc := arbortest.Caller{Identity: arbortest.Service}
	// this node's metrics, not the fleet's reflections (written on the reflect timer)
	stats := n.App.AppStats
	stats.Fleet = nil
	read := func() map[string]usecase.StatsResult {
		t.Helper()
		require.NoError(t, n.App.Telemetry.Instruments().Sample(n.Ctx, n.Clock.Now()))
		out := map[string]usecase.StatsResult{}
		for _, by := range []string{usecase.StatsByRevision, usecase.StatsByActor, usecase.StatsByModel, "app", usecase.StatsByIngress} {
			got, err := stats.Do(n.Ctx, usecase.StatsQuery{App: app, By: by, Window: "all"})
			require.NoError(t, err, by)
			out[by] = got
		}
		return out
	}
	// A turn is counted (arbor.runtime.turns) when its goroutine returns,
	// after the commit WaitQuiet read: wait until the node has counted every
	// turn the store shows ended, so the reads below see a settled count.
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		ended := 0
		for _, a := range r.Agents {
			ended += a.TurnCount
		}
		series, err := n.App.Telemetry.Metrics(n.Ctx)
		if err != nil {
			return false
		}
		counted := 0.0
		for _, m := range series {
			if m.Name == telemetry.MetricRuntimeTurns && m.Attributes[string(telemetry.KeyBundleApp)] == app {
				counted += m.Value
			}
		}
		return counted >= float64(ended)
	})
	before := read()
	require.Positive(t, before[usecase.StatsByRevision].TotalMicros, "the live session spent")
	require.Positive(t, before[usecase.StatsByActor].TotalMicros)

	res, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Kind: domain.SessionReplay})
	require.NoError(t, err)
	tid := res.Session.ID
	agent := n.Say(tid, "front", "hi", svc)
	n.WaitLedger(tid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, agent)) == 1 })
	replay, err := n.App.Stores.Coord.GetSession(n.Ctx, tid)
	require.NoError(t, err)
	require.Positive(t, replay.Meter.Get(domain.CounterModelMicros), "the replay spent")
	require.Positive(t, replay.Meter.Get(domain.CounterSteps))
	arbortest.CloseAndWait(t, n, tid, svc)
	n.App.Node.Sweep()

	series, err := n.App.Telemetry.Metrics(n.Ctx)
	require.NoError(t, err)
	replays := 0
	for _, m := range series {
		if m.Attributes[string(telemetry.KeySessionKind)] == "replay" && m.Value > 0 {
			replays++
		}
	}
	require.Positive(t, replays, "the replay's series were written, stamped replay")
	after := read()
	for by, want := range before {
		assert.Equal(t, want, after[by], "%s: the replay counts in no stats", by)
	}
	cat, ok := n.App.Stores.Catalog.(catalogtest.Faulty)
	require.True(t, ok, "the memory catalog")
	rows, err := cat.ReadSpend(n.Ctx, app, time.Time{})
	require.NoError(t, err)
	assert.Empty(t, rows, "the replay's spend is never recorded")

	arbortest.CloseAndWait(t, n, sid, svc)
	n.App.Node.Sweep()
	rows, err = cat.ReadSpend(n.Ctx, app, time.Time{})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 1, rows[0].Sessions, "the live session alone")
}

// Every span and log line of a replay's turns carries session.kind=replay
// (model.md §2.12 "Replays", §7): the runtime's turn and step spans, the
// loop's and the model gateway's, whatever stamps the session's id in a
// trace of its turns.
func TestEverySpanAndLogLineOfAReplaysTurnsCarriesTheKind(t *testing.T) {
	l := &lookupThenSay{}
	n, app, _, _ := variantsNode(t, l)
	svc := arbortest.Caller{Identity: arbortest.Service}
	res, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Kind: domain.SessionReplay})
	require.NoError(t, err)
	tid := res.Session.ID
	agent := n.Say(tid, "front", "hi", svc)
	n.WaitLedger(tid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, agent)) == 1 })
	n.WaitQuiet(tid)
	require.NoError(t, n.App.Telemetry.ForceFlush(n.Ctx))

	store := n.App.Telemetry.Store()
	turns := map[string]bool{}
	for _, sp := range store.Spans(telemetry.Query{NamePrefix: "arbor.turn", Facet: telemetry.KeySessionID, Value: tid}) {
		if sp.Name == "arbor.turn" {
			turns[sp.TraceID] = true
		}
	}
	require.NotEmpty(t, turns, "the replay's turns were traced")
	names := map[string]bool{}
	for _, sp := range store.Spans(telemetry.Query{}) {
		if !turns[sp.TraceID] {
			continue
		}
		if sid := sp.Attr(telemetry.KeySessionID); sid != "" && sid != tid {
			continue
		}
		names[sp.Name] = true
		assert.Equal(t, "replay", sp.Attr(telemetry.KeySessionKind), "span %s of a replay's turn", sp.Name)
	}
	assert.True(t, names["arbor.turn.step"], "the step spans were read: %v", names)
	var lines int
	for _, lg := range store.Logs(telemetry.Query{}) {
		if !turns[lg.TraceID] {
			continue
		}
		if sid := lg.Attr(telemetry.KeySessionID); sid != "" && sid != tid {
			continue
		}
		lines++
		assert.Equal(t, "replay", lg.Attr(telemetry.KeySessionKind), "log line %q of a replay's turn", lg.Body)
	}
	assert.Positive(t, lines, "the turns' log lines were read")
}
