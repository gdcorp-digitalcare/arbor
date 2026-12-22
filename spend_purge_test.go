package arbor_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/usecase"
)

// A purged session's spend is kept ("that money was real"): the spend
// pages read the same totals before an archive, after it and after the
// purge, by when the money was spent; the record keeps no participant
// and no partition.
func TestTheSpendPagesReadTheSameTotalsBeforeAndAfterAPurge(t *testing.T) {
	n := actorsNode(t, nil, nil, arbortest.WithArborOptions(arbor.WithPricer(price.Func(func(context.Context, price.Request) (domain.Cost, error) {
		return domain.Priced(2500, "test", ""), nil
	}))))
	app := publishActors(t, n)
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	sid, front := ses.Session.ID, ses.Roots["front"]
	n.Say(sid, "front", "recap", cust)
	n.WaitLedger(sid, repliesAre(front, "the party crossed the ice"))
	n.WaitQuiet(sid)

	ctx := arbortest.ServiceCaller.Context(n.Ctx)
	read := func() (usecase.EnvSpend, usecase.AppSpend) {
		t.Helper()
		env, err := n.App.EnvViews.Spend(ctx, usecase.SpendQuery{})
		require.NoError(t, err)
		ap, err := n.App.AppViews.Spend(ctx, app, usecase.AppSpendQuery{Cut: "revision"})
		require.NoError(t, err)
		return env, ap
	}
	env0, app0 := read()
	require.Positive(t, env0.Strip[0].SpentMicros, "the session spent")
	arbortest.CloseAndWait(t, n, sid, arbortest.ServiceCaller)
	_, err := arbortest.ArchiveAs(n.Ctx, n.App, sid)
	require.NoError(t, err)
	env1, app1 := read()
	_, err = arbortest.PurgeAs(n.Ctx, n.App, sid)
	require.NoError(t, err)
	env2, app2 := read()
	for _, e := range []usecase.EnvSpend{env1, env2} {
		assert.Equal(t, env0.Strip, e.Strip)
		assert.Equal(t, env0.Rate, e.Rate)
		assert.Equal(t, env0.Apps, e.Apps)
		assert.Equal(t, env0.Chart.Series, e.Chart.Series)
	}
	for _, a := range []usecase.AppSpend{app1, app2} {
		assert.Equal(t, app0.Strip, a.Strip)
		assert.Equal(t, app0.Split, a.Split)
		assert.Equal(t, app0.Rows, a.Rows, "the revision cut")
	}
	hours, err := n.App.Stores.Catalog.ReadSpendHours(n.Ctx, app, time.Time{})
	require.NoError(t, err)
	require.NotEmpty(t, hours)
	assert.Equal(t, sid, hours[0].Session)
}
