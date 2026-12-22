package arbor_test

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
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

const pricedApp = `import { agent, bundle } from '@arbor/sdk';

const front = agent('front', { instructions: 'Answer briefly.' }).wake('chat');

export default bundle({ app: 'priced', roots: [front], session: { exposed: [front] } });
`

// statsRows reads GET /v1/admin/apps/{app}/stats?by=model[&window=w] as
// the operator, through the node's whole handler.
func statsByModel(t *testing.T, n *arbortest.Node, app, query string) map[string]any {
	t.Helper()
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminRead)
	req, err := http.NewRequest(http.MethodGet, n.URL()+"/v1/admin/apps/"+app+"/stats?by=model"+query, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+ops.Token)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)
	var out map[string]any
	require.NoError(t, json.NewDecoder(res.Body).Decode(&out))
	return out
}

// pricedNode is an arbortest node on the stores opts give (memory when
// none), whose scripted model the live price sheet prices.
func pricedNode(t *testing.T, opts ...arbor.Option) *arbortest.Node {
	t.Helper()
	return arbortest.New(t, arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("hello there") }),
		arbortest.WithArborOptions(opts...))
}

// sqliteStores is a SQLite coordination store at path (the catalog beside
// it), with memory ephemeral and artifact stores, as a local node has them.
func sqliteStores(t *testing.T, path string) arbor.Option {
	t.Helper()
	st := arbortest.OpenSQLite(t, path)
	return arbor.WithStores(st, memory.NewEphemeralStore(), memory.NewArtifactStore(), func(context.Context) error { return st.Close() })
}

// pricedExchange puts a live price sheet pricing the scripted model (at
// runtime, after boot), publishes the app, opens a session through latest
// and has one exchange; it answers the app, the session and the
// session meter's model micros.
func pricedExchange(t *testing.T, n *arbortest.Node) (string, string, int64) {
	t.Helper()
	_, err := n.App.PutPriceSheet.Do(n.Ctx, []byte("version: live-1\nmodels:\n  - {match: "+arbortest.ModelName+", per_million: {input: 1000, output: 4000}}\n"))
	require.NoError(t, err)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(pricedApp)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	res, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app})
	require.NoError(t, err)
	sid := res.Session.ID
	front := n.Say(sid, "front", "hi", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	n.WaitQuiet(sid)
	s, err := n.App.Stores.Coord.GetSession(n.Ctx, sid)
	require.NoError(t, err)
	meter := s.Meter.Get(domain.CounterModelMicros)
	require.Positive(t, meter, "the session's meter is priced by the live sheet")
	return app, sid, meter
}

// Field report 2026-10-28, finding 2: arbor stats --by model reported $0
// and sessions.opened 0 while the session's meter was priced. A live price
// sheet put at runtime prices the scripted model; one exchange through the
// model gateway; the model row's spend is the meter's model micros and the
// session counts as opened (the result's sessions: a model row counts no
// sessions of its own), in a window and without one, from this node's
// metric store and from the fleet's reflections, on memory and on SQLite.
func TestStatsByModelMatchTheSessionMeter(t *testing.T) {
	for name, opts := range map[string]func(t *testing.T) []arbor.Option{
		"memory": func(*testing.T) []arbor.Option { return nil },
		"sqlite": func(t *testing.T) []arbor.Option {
			return []arbor.Option{sqliteStores(t, filepath.Join(t.TempDir(), "arbor.db"))}
		},
	} {
		t.Run(name, func(t *testing.T) {
			n := pricedNode(t, opts(t)...)
			app, _, meter := pricedExchange(t, n)

			// the node's own metric store (no fleet), then the fleet's
			// reflections as the reflect tick writes them
			own := n.App.AppStats
			own.Fleet = nil
			require.NoError(t, n.App.Telemetry.Instruments().Sample(n.Ctx, n.Clock.Now()))
			for _, w := range []string{"1h", ""} {
				got, err := own.Do(n.Ctx, usecase.StatsQuery{App: app, By: usecase.StatsByModel, Window: w})
				require.NoError(t, err)
				require.Len(t, got.Rows, 1, "%q: %+v", w, got)
				assert.Equal(t, meter, got.Rows[0].Spend.TotalMicros, "%q: this node's metrics", w)
				assert.Equal(t, 1, got.Sessions, w)
			}

			n.ReflectNow()
			for _, query := range []string{"&window=1h", ""} {
				got := statsByModel(t, n, app, query)
				rows, _ := got["rows"].([]any)
				require.Len(t, rows, 1, "%s: one model: %v", query, got)
				row := rows[0].(map[string]any)
				assert.Equal(t, arbortest.ModelAPI+"/"+arbortest.ModelName, row["key"], query)
				spend := row["spend"].(map[string]any)
				assert.EqualValues(t, meter, spend["total_micros"], "%s: the model row's spend is the meter's", query)
				assert.EqualValues(t, 1, got["sessions"], "%s: the session was opened in the window: %v", query, got)
			}
		})
	}
}

// What the owner's node most likely differed in: a restart. The model rows
// are the node's own metrics since it started (an in-memory store), while
// the session's meter is on the session row, which survives; a node
// started again on the same database reads the session as opened and
// priced, and the model rows empty.
func TestStatsByModelStartOverWithTheNode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	n := pricedNode(t, sqliteStores(t, path))
	app, sid, meter := pricedExchange(t, n)
	n.Stop()
	require.NoError(t, n.App.Stores.Close(context.Background()))

	again := pricedNode(t, sqliteStores(t, path))
	s, err := again.App.Stores.Coord.GetSession(again.Ctx, sid)
	require.NoError(t, err)
	assert.Equal(t, meter, s.Meter.Get(domain.CounterModelMicros), "the meter survives the restart")
	again.ReflectNow()
	got := statsByModel(t, again, app, "&window=1h")
	assert.Empty(t, got["rows"], "the metrics started over with the node: %v", got)
	assert.EqualValues(t, 1, got["sessions"], "the session rows did not")
}
