package scenarios_test

import (
	"context"
	"strconv"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/usecase"
)

const statsApp = `import { agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'Answer briefly.' }).wake('chat');

export default bundle({ app: 'shop', roots: [table], session: { exposed: [table] } });
`

// The stats end to end (docs/2026-10-05-design-rollout.md §6): an app published twice
// (two revisions) with sessions through two ingresses, some running, some
// closed, one archived, one archived and then purged. Per revision and per
// ingress the rows count the sessions, sum the spend from the meters of
// the live sessions and from the spend record of the ended ones (the purged
// session still counts, no session counts twice, and a sweep changes
// nothing), and carry the turns and steps the metrics saw under the same
// revision and ingress facets. There are no stats by gateway.
func TestStatsByRevisionAndIngress(t *testing.T) {
	const callMicros = 1000
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithPricer(price.Func(func(context.Context, price.Request) (domain.Cost, error) {
		return domain.Priced(callMicros, "stats", ""), nil
	}))))
	// two ingresses following latest; a session opened through one is
	// stamped with its name (arbor.ingress)
	n.PutSettings(domain.AppSettings{App: "shop", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}})
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(statsApp)}})
	require.Equal(t, "shop", app)
	for _, name := range []string{"web", "mobile"} {
		n.PutIngress(app, catalog.Ingress{Name: name, Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest}})
	}
	ops := n.Identity("ops", domain.AudienceEmployee)
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}

	open := func(ingress string) string {
		t.Helper()
		res, err := n.App.CreateSession.Do(ops.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Ingress: ingress})
		require.NoError(t, err)
		sid := res.Session.ID
		agent := n.Say(sid, "table", "hello", ops)
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, agent)) > 0 })
		return sid
	}
	// r1: the first publish; r2: the same code with settings put
	s1, s2 := open("web"), open("mobile")
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	s3, s4, s5 := open("web"), open("web"), open("mobile")

	revisionOf := func(sid string) int {
		s, err := n.App.Stores.Coord.GetSession(n.Ctx, sid)
		require.NoError(t, err)
		return s.Revision
	}
	r1, r2 := revisionOf(s1), revisionOf(s3)
	require.NotEqual(t, r1, r2, "two revisions")
	require.Equal(t, r1, revisionOf(s2))
	require.Equal(t, r2, revisionOf(s4))
	require.Equal(t, r2, revisionOf(s5))

	spent := map[string]int64{}
	for _, sid := range []string{s1, s2, s3, s4, s5} {
		s, err := n.App.Stores.Coord.GetSession(n.Ctx, sid)
		require.NoError(t, err)
		spent[sid] = s.Meter.Get(domain.CounterModelMicros)
		require.Positive(t, spent[sid], "every session made a priced model call")
	}

	for _, sid := range []string{s1, s2, s3, s4} {
		arbortest.CloseAndWait(t, n, sid, ops)
	}
	_, err := arbortest.ArchiveAs(n.Ctx, n.App, s2)
	require.NoError(t, err)
	_, err = arbortest.ArchiveAs(n.Ctx, n.App, s3)
	require.NoError(t, err)
	res, err := arbortest.PurgeAs(n.Ctx, n.App, s3)
	require.NoError(t, err)
	require.True(t, res.Purged)
	_, err = n.App.Stores.Coord.GetSession(n.Ctx, s3)
	require.True(t, domain.HasCode(err, "not_found.session"), "s3 is purged: %v", err)

	require.NoError(t, n.App.Telemetry.Instruments().Sample(n.Ctx, n.Clock.Now()))
	read := func(by string) map[string]usecase.StatsRow {
		t.Helper()
		got, err := n.App.AppStats.Do(n.Ctx, usecase.StatsQuery{App: app, By: by, Window: "all"})
		require.NoError(t, err)
		out := map[string]usecase.StatsRow{}
		for _, r := range got.Rows {
			out[r.Key] = r
		}
		return out
	}
	check := func() {
		t.Helper()
		byRev := read("revision")
		require.Len(t, byRev, 2)
		a, b := byRev["r"+itoa(r1)], byRev["r"+itoa(r2)]
		assert.Equal(t, usecase.StatsSessions{Opened: 2, Running: 0, Closed: 2, Archived: 1}, a.Sessions, "r1: s1 closed, s2 archived")
		assert.Equal(t, usecase.StatsSessions{Opened: 3, Running: 1, Closed: 2, Archived: 0}, b.Sessions, "r2: s3 purged, s4 closed, s5 running")
		assert.Equal(t, usecase.StatsSpend{ModelMicros: spent[s1] + spent[s2], TotalMicros: spent[s1] + spent[s2], PerSessionMicros: (spent[s1] + spent[s2]) / 2}, a.Spend)
		all := spent[s3] + spent[s4] + spent[s5]
		assert.Equal(t, usecase.StatsSpend{ModelMicros: all, TotalMicros: all, PerSessionMicros: all / 3}, b.Spend, "the purged session still counts, once")
		assert.Positive(t, a.Turns)
		assert.Positive(t, b.Turns)
		assert.Positive(t, a.Steps)
		assert.Zero(t, a.Errors.Crashes+b.Errors.Crashes)

		_, err := n.App.AppStats.Do(n.Ctx, usecase.StatsQuery{App: app, By: "gateway", Window: "all"})
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "no stats by gateway: %v", err)
		byIn := read(usecase.StatsByIngress)
		require.Len(t, byIn, 2)
		web, mobile := byIn["web"], byIn["mobile"]
		assert.Equal(t, usecase.StatsSessions{Opened: 3, Running: 0, Closed: 3, Archived: 0}, web.Sessions)
		assert.Equal(t, usecase.StatsSessions{Opened: 2, Running: 1, Closed: 1, Archived: 1}, mobile.Sessions)
		assert.Equal(t, spent[s1]+spent[s3]+spent[s4], web.Spend.TotalMicros)
		assert.Equal(t, spent[s2]+spent[s5], mobile.Spend.TotalMicros)
		assert.Equal(t, a.Turns+b.Turns, web.Turns+mobile.Turns, "the turns are the same by revision and by ingress")
		assert.Equal(t, a.Steps+b.Steps, web.Steps+mobile.Steps)

		byApp, err := n.App.AppStats.Do(n.Ctx, usecase.StatsQuery{By: "app", Window: "24h"})
		require.NoError(t, err)
		require.Len(t, byApp.Rows, 1)
		assert.Equal(t, "shop", byApp.Rows[0].Key)
		assert.Equal(t, a.Spend.TotalMicros+b.Spend.TotalMicros, byApp.Rows[0].Spend.TotalMicros, "the rollup by app is the revisions' sum")
		assert.Equal(t, usecase.StatsSessions{Opened: 5, Running: 1, Closed: 4, Archived: 1}, byApp.Rows[0].Sessions)
	}
	check()
	n.App.Node.Sweep()
	check() // a sweep records nothing twice
}

func itoa(n int) string { return strconv.Itoa(n) }
