package arbor_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	arbor "github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// ephemeralCalls reads the observations the node's calls to its ephemeral
// store have made so far, by operation, off its metric points as the last
// sample left them (a duration's value is the wall's: only counts are read).
func ephemeralCalls(app *arbor.App) map[string]uint64 {
	out := map[string]uint64{}
	for _, s := range app.Telemetry.MetricStore().Series(telemetry.MetricEphemeralCallTime, time.Time{}) {
		if len(s.Points) == 0 {
			continue
		}
		out[s.Attributes[string(telemetry.KeyEphemeralOp)]] = uint64(s.Points[len(s.Points)-1].Value)
	}
	return out
}

// A turn's calls to the ephemeral store are timed, by operation, and the
// metrics read serves the series like any other; the fleet's trace store
// makes its writes through the timed store.
func TestEphemeralCallsAreTimedOnANodesTurns(t *testing.T) {
	a, b := twoNodes(t, "") // node A's ephemeral store is on Redis: the fleet's trace store and series
	app := a.PublishDir("examples/seed/03-labels")
	a.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := a.Identity("cust-1", domain.AudienceCustomer)
	ses := a.OpenAs(cust, app, nil)
	front := a.Say(ses.Session.ID, "front", "when do you open?", cust)
	a.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	a.WaitQuiet(ses.Session.ID)
	require.NoError(t, a.App.Telemetry.ForceFlush(a.Ctx), "node A's trace batch written through the timed store")
	a.ReflectNow()

	spans, err := b.Traces.TraceSpans(a.Ctx, telemetry.TraceQuery{SessionID: ses.Session.ID})
	require.NoError(t, err)
	require.NotEmpty(t, spans)

	calls := ephemeralCalls(a.App)
	assert.Positive(t, calls["append_stream"], "%v", calls)
	assert.GreaterOrEqual(t, calls["append_stream"], uint64(len(spans)), "every span the fleet's trace store wrote was an append the timed store counted: %v", calls)
	known := map[string]bool{}
	for _, op := range telemetry.EphemeralOps() {
		known[op] = true
	}
	for op := range calls {
		assert.True(t, known[op], "%q is one of the eleven", op)
	}

	// the metrics read serves the series, by its operation, node A's snapshot
	// read from node B: a histogram's window is the growth between two samples,
	// and the series keeps one snapshot a resolution (a minute)
	a.Clock.Advance(2 * time.Minute)
	a.ReflectNow()
	res, err := b.ReadMetricSeries.Do(a.Ctx, usecase.MetricSeriesQuery{Name: telemetry.MetricEphemeralCallTime, Window: "5m", Step: "1m",
		Dims: map[string]string{string(telemetry.KeyEphemeralOp): "append_stream", string(telemetry.KeyNodeID): "node-a"}})
	require.NoError(t, err)
	require.Len(t, res.Series, 1)
	assert.NotEmpty(t, res.Series[0].Points)
	names, err := b.ListMetrics.Do(a.Ctx)
	require.NoError(t, err)
	found := false
	for _, n := range names {
		found = found || n.Name == telemetry.MetricEphemeralCallTime
	}
	assert.True(t, found, "and lists it")
}

// On a --dev node the order is chaos(timed(store)): an injected fault on an
// ephemeral call is not a store call and records nothing; a call that
// reaches the store records one.
func TestEphemeralTimingIsInsideTheChaosDecorator(t *testing.T) {
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }))
	require.NotNil(t, n.App.Chaos)
	ctx, now := n.Ctx, n.Clock.Now()
	armed, free := domain.KVKey("armed", "a1"), domain.KVKey("free", "a1")
	n.App.Chaos.Arm("armed", domain.Intercepts{{Cutpoint: "kernel:ephemeral", Mode: "fault"}})

	n.ReflectNow()
	before := ephemeralCalls(n.App)["set"]
	err := n.App.Stores.Ephemeral.Set(ctx, armed, []byte("x"), 0, now)
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "the armed session's call faults: %v", err)
	n.ReflectNow()
	assert.Equal(t, before, ephemeralCalls(n.App)["set"], "an injected fault is not timed as a store call")

	require.NoError(t, n.App.Stores.Ephemeral.Set(ctx, free, []byte("x"), 0, now))
	n.ReflectNow()
	assert.Equal(t, before+1, ephemeralCalls(n.App)["set"], "a call that reaches the store records one")
}

// The timing is on the node and not on what the root keeps as opened: the
// pools' counts and the probe's backend name read the concrete store (the
// existing tests of both, redis_pool_metrics_test.go and the store probe's,
// run unchanged), and a node told not to time records none.
func TestEphemeralTimingCanBeLeftOut(t *testing.T) {
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithUntimedEphemeral()))
	require.NoError(t, n.App.Stores.Ephemeral.Set(n.Ctx, domain.KVKey("s", "a"), []byte("x"), 0, n.Clock.Now()))
	n.ReflectNow()
	assert.Empty(t, ephemeralCalls(n.App))
}

// BenchmarkTurnEphemeralTiming is what the timing costs a scripted turn on a
// whole node (memory stores): a turn's say and reply, with the node's
// ephemeral calls timed and with them left untimed (the test-only
// switch; a real node always times).
func BenchmarkTurnEphemeralTiming(b *testing.B) {
	for _, mode := range []string{"untimed", "timed"} {
		b.Run(mode, func(b *testing.B) {
			var opts []arbortest.Option
			if mode == "untimed" {
				opts = append(opts, arbortest.WithArborOptions(arbor.WithUntimedEphemeral()))
			}
			opts = append(opts, arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("the shop opens at nine") }))
			n := arbortest.New(b, opts...)
			app := n.PublishDir("examples/seed/03-labels")
			n.PutSettingsFile("examples/seed/03-labels/settings.yaml")
			cust := n.Identity("cust-1", domain.AudienceCustomer)
			ses := n.OpenAs(cust, app, nil)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				front := n.Say(ses.Session.ID, "front", "when do you open?", cust)
				want := i + 1
				n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) >= want })
			}
		})
	}
}

// A fault armed on the store as opened is felt by the node through the
// wrapper, and is recorded as exactly one observation under that operation.
func TestAFaultOnTheOpenedStoreIsFeltAndRecordedOnce(t *testing.T) {
	n := arbortest.New(t)
	opened, ok := n.App.Opened.Ephemeral.(*memory.EphemeralStore)
	require.True(t, ok)
	n.ReflectNow()
	before := ephemeralCalls(n.App)["set"]
	opened.FailNext("Set", nil)
	err := n.App.Stores.Ephemeral.Set(n.Ctx, domain.KVKey("s", "a"), []byte("x"), 0, n.Clock.Now())
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "the caller sees the failure: %v", err)
	n.ReflectNow()
	assert.Equal(t, before+1, ephemeralCalls(n.App)["set"], "one observation under set")
}

// The outbound module's reads of the root's stream are calls of the node to
// its ephemeral store like any other: a delivery's non-blocking read and its
// stream info are in the series (counts and operations only).
func TestAnOutboundDeliverysReadsAreTimed(t *testing.T) {
	recv := newReceiver(t)
	n := arbortest.New(t, arbortest.WithConfig(allowLoopback))
	sid := publishOutbound(t, n, recv.srv.URL+"/hook")
	n.Say(sid, "front", "hi", arbortest.Caller{Identity: arbortest.Service})
	recv.wait(t, 1)
	n.ReflectNow()
	calls := ephemeralCalls(n.App)
	assert.Positive(t, calls["read_streams"], "the module's non-blocking read: %v", calls)
	assert.Positive(t, calls["stream_info"], "the module's stream info: %v", calls)
}
