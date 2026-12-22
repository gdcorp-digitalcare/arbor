package arbor_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"

	arbor "github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	dirmem "github.com/loaapp/arbor/directory/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	arborredis "github.com/loaapp/arbor/store/redis"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// twoNodes boots node A (it runs turns) and node B (a reader: booted, its
// node loop never run) on one coordination store, one catalog and one
// miniredis ephemeral store; B reads traces from traceStore.
func twoNodes(t *testing.T, traceStore string) (*arbortest.Node, *arbor.App) {
	t.Helper()
	return twoNodesWith(t, traceStore, func(*arbor.Config) {})
}

// twoNodesWith is twoNodes with node A's configuration adjusted by withA.
func twoNodesWith(t *testing.T, traceStore string, withA func(*arbor.Config)) (*arbortest.Node, *arbor.App) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	eph := arborredis.NewEphemeralStore(rdb, "arbor")
	coord, arts, cat, dir := memory.NewCoordinationStore(), memory.NewArtifactStore(), catmem.New(), dirmem.New()
	shared := []arbor.Option{arbor.WithStores(coord, eph, arts, nil), arbor.WithCatalog(cat), arbor.WithDirectory(dir)}
	a := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.NodeID = "node-a"; withA(c) }), arbortest.WithArborOptions(shared...),
		arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("the shop opens at nine") }))
	cfg := arbor.Config{Secret: "arbortest-secret", NodeID: "node-b", Behavior: "script", Auth: "jwt", TraceStore: traceStore,
		Model: arbortest.ModelName, ModelAPI: arbortest.ModelAPI, ModelBaseURL: "http://scripted.invalid"}
	b, err := arbor.New(a.Ctx, cfg, append(shared, arbor.WithClock(a.Clock))...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Telemetry.Shutdown(context.Background()) })
	return a, b
}

// A turn node A ran reads from node B: its spans by session and by trace,
// its log lines, and view/diagnostics' turns, all through B's trace read
// on the fleet's store (docs/2026-11-10-design-telemetry-read.md §4).
func TestTraceRead_ATurnAnotherNodeRanReadsFromAnyNode(t *testing.T) {
	a, b := twoNodes(t, "")
	require.NotNil(t, b.Traces)
	app := a.PublishDir("examples/seed/03-labels")
	a.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := a.Identity("cust-1", domain.AudienceCustomer)
	ses := a.OpenAs(cust, app, nil)
	front := a.Say(ses.Session.ID, "front", "when do you open?", cust)
	a.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	require.NoError(t, a.App.Telemetry.ForceFlush(a.Ctx), "node A's batch written")

	spans, err := b.Traces.TraceSpans(a.Ctx, telemetry.TraceQuery{SessionID: ses.Session.ID})
	require.NoError(t, err)
	var turn telemetry.Span
	for _, sp := range spans {
		if sp.Name == "arbor.turn" {
			turn = sp
		}
	}
	require.NotEmpty(t, turn.TraceID, "node B reads node A's turn")
	assert.Equal(t, "node-a", turn.Attr(telemetry.KeyNodeID))

	ctx := domain.WithIdentity(a.Ctx, a.Identity("ops", domain.AudienceEmployee).Identity)
	ctx, caller, err := arbortest.SessionCaller(ctx, b, ses.Session.ID)
	require.NoError(t, err)
	diag, err := b.SessionViews.Diagnostics(ctx, caller, usecase.DiagnosticsQuery{Limit: 1000})
	require.NoError(t, err)
	require.NotEmpty(t, diag.Turns, "view/diagnostics on B lists A's turns")
	assert.Equal(t, "node-a", diag.Turns[0].Node)
	assert.NotEmpty(t, diag.Logs, "and A's log lines")
	tr, err := b.SessionViews.Trace(ctx, caller, turn.TraceID)
	require.NoError(t, err)
	assert.NotEmpty(t, tr.Spans, "and the turn's trace view")
}

// A purge on node A erases the session's spans and records from the
// fleet's store: node B's trace read, its admin traces route (what arbor
// trace reads) and its session logs find nothing of it, by the session,
// its trace or its agent; node A's own memory holds none either.
func TestTraceRead_APurgeErasesTheSessionsTracesFromTheFleet(t *testing.T) {
	a, b := twoNodes(t, "")
	app := a.PublishDir("examples/seed/03-labels")
	a.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := a.Identity("cust-1", domain.AudienceCustomer)
	ses := a.OpenAs(cust, app, nil)
	front := a.Say(ses.Session.ID, "front", "when do you open?", cust)
	a.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	require.NoError(t, a.App.Telemetry.ForceFlush(a.Ctx))
	sid, agent := ses.Session.ID, ses.Roots["front"]
	spans, err := b.Traces.TraceSpans(a.Ctx, telemetry.TraceQuery{SessionID: sid})
	require.NoError(t, err)
	require.NotEmpty(t, spans, "node B reads the turn before the purge")
	turnTrace := spans[0].TraceID

	arbortest.CloseAndWait(t, a, sid, cust)
	require.NoError(t, a.App.Telemetry.ForceFlush(a.Ctx), "the close's spans written before the purge")
	ops := a.Identity("ops", domain.AudienceEmployee)
	res, err := arbortest.PurgeAs(ops.Context(a.Ctx), a.App, sid)
	require.NoError(t, err)
	require.True(t, res.Purged)
	assert.True(t, res.TracesErased, "%s", res.TracesError)

	for _, q := range []telemetry.TraceQuery{{SessionID: sid}, {TraceID: turnTrace}, {AgentID: agent}} {
		spans, err := b.Traces.TraceSpans(a.Ctx, q)
		require.NoError(t, err)
		assert.Empty(t, spans, "node B reads no span of %+v", q)
		logs, err := b.Traces.TraceLogs(a.Ctx, q)
		require.NoError(t, err)
		assert.Empty(t, logs, "nor a record of %+v", q)
		own, err := a.App.Telemetry.Store().TraceSpans(a.Ctx, q)
		require.NoError(t, err)
		assert.Empty(t, own, "node A's own memory holds none of %+v", q)
	}
	lines, err := b.Traces.SessionLogs(a.Ctx, telemetry.SessionLogQuery{SessionID: sid})
	require.NoError(t, err)
	assert.Empty(t, lines, "the diagnostics view's log lines")

	req := httptest.NewRequest(http.MethodGet, "/v1/admin/traces?session_id="+sid, nil)
	req.Header.Set("Authorization", "Bearer "+ops.Token)
	rec := httptest.NewRecorder()
	b.Handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Spans []json.RawMessage `json:"spans"`
		Logs  []json.RawMessage `json:"logs"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Empty(t, body.Spans, "arbor trace session on node B")
	assert.Empty(t, body.Logs)
}

// A turn's last record and its span's end trail the commit a purge saw (and
// a batch waits up to telemetry.TraceExportBatch to be written), so
// telemetry of a purged session arrives after the erase. The erase leaves a
// mark and the stores drop what arrives for a marked session: nothing of
// it reads from node B nor from node A's own memory.
func TestTraceRead_TelemetryArrivingAfterAPurgeIsDropped(t *testing.T) {
	a, b := twoNodes(t, "")
	app := a.PublishDir("examples/seed/03-labels")
	a.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := a.Identity("cust-1", domain.AudienceCustomer)
	ses := a.OpenAs(cust, app, nil)
	front := a.Say(ses.Session.ID, "front", "when do you open?", cust)
	a.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	sid, agent := ses.Session.ID, ses.Roots["front"]
	arbortest.CloseAndWait(t, a, sid, cust)
	require.NoError(t, a.App.Telemetry.ForceFlush(a.Ctx))
	ops := a.Identity("ops", domain.AudienceEmployee)
	res, err := arbortest.PurgeAs(ops.Context(a.Ctx), a.App, sid)
	require.NoError(t, err)
	require.True(t, res.Purged)
	require.True(t, res.TracesErased, "%s", res.TracesError)

	// What the runtime does after a close's commit: a line through the
	// turn's context, then its span's end.
	ctx, span := a.App.Telemetry.Tracer("late").Start(a.Ctx, "arbor.turn", trace.WithAttributes(
		telemetry.KeySessionID.String(sid), telemetry.KeyAgentID.String(agent)))
	traceID := span.SpanContext().TraceID().String()
	a.App.Telemetry.Logger().InfoContext(ctx, "turn final", slog.String(string(telemetry.KeySessionID), sid), slog.String(string(telemetry.KeyAgentID), agent))
	span.End()
	require.NoError(t, a.App.Telemetry.ForceFlush(a.Ctx), "the batch written")

	for _, q := range []telemetry.TraceQuery{{SessionID: sid}, {TraceID: traceID}, {AgentID: agent}} {
		spans, err := b.Traces.TraceSpans(a.Ctx, q)
		require.NoError(t, err)
		assert.Empty(t, spans, "node B reads no late span of %+v", q)
		logs, err := b.Traces.TraceLogs(a.Ctx, q)
		require.NoError(t, err)
		assert.Empty(t, logs, "nor a late record of %+v", q)
		own, err := a.App.Telemetry.Store().TraceSpans(a.Ctx, q)
		require.NoError(t, err)
		assert.Empty(t, own, "node A's own memory holds no late span of %+v", q)
	}
	lines, err := b.Traces.SessionLogs(a.Ctx, telemetry.SessionLogQuery{SessionID: sid})
	require.NoError(t, err)
	assert.Empty(t, lines, "the diagnostics view's log lines")
}

// With --exchanges-otel content a model call's span carries the prompt and
// the reply to the exporter and to the node's own memory; the fleet's
// store keeps the span without them unless the node says
// --trace-store-content.
func TestTraceRead_TheFleetKeepsNoExchangeContentUnlessTold(t *testing.T) {
	for _, keep := range []bool{false, true} {
		a, b := twoNodesWith(t, "", func(c *arbor.Config) { c.ExchangesOTel = "content"; c.TraceStoreContent = keep })
		app := a.PublishDir("examples/seed/03-labels")
		a.PutSettingsFile("examples/seed/03-labels/settings.yaml")
		cust := a.Identity("cust-1", domain.AudienceCustomer)
		ses := a.OpenAs(cust, app, nil)
		front := a.Say(ses.Session.ID, "front", "when do you open?", cust)
		a.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
		require.NoError(t, a.App.Telemetry.ForceFlush(a.Ctx))
		call := func(spans []telemetry.Span) telemetry.Span {
			for _, sp := range spans {
				if sp.Attr(telemetry.KeyGenAIRequestModel) != "" {
					return sp
				}
			}
			t.Fatalf("no model call span among %d", len(spans))
			return telemetry.Span{}
		}
		own, err := a.App.Telemetry.Store().TraceSpans(a.Ctx, telemetry.TraceQuery{SessionID: ses.Session.ID})
		require.NoError(t, err)
		assert.Contains(t, call(own).Attr(telemetry.KeyGenAIInputMessages), "when do you open?", "node A's own memory keeps the content")
		shared, err := b.Traces.TraceSpans(a.Ctx, telemetry.TraceQuery{SessionID: ses.Session.ID})
		require.NoError(t, err)
		sp := call(shared)
		assert.NotEmpty(t, sp.Attr(telemetry.KeyGenAIRequestModel), "the structure is shared")
		if keep {
			assert.Contains(t, sp.Attr(telemetry.KeyGenAIInputMessages), "when do you open?", "--trace-store-content keeps it")
			continue
		}
		for _, k := range telemetry.ContentAttributes() {
			assert.NotContains(t, sp.Attributes, k, "the fleet's store holds no %s", k)
		}
	}
}

// The fleet's trace store keeps what a person reads a trace for: a store call
// under telemetry.LeafCallThreshold that did not fail is left out of it
// (counted on its parent), and --trace-store-detail keeps every one. The
// node's own memory keeps every span either way.
func TestTraceRead_TheFleetDropsFastCallsUnlessDetailIsOn(t *testing.T) {
	isCall := func(sp telemetry.Span) bool {
		return sp.Name == telemetry.SpanEphemeralCall || sp.Name == telemetry.SpanStoreQuery
	}
	for _, detail := range []bool{false, true} {
		a, b := twoNodesWith(t, "", func(c *arbor.Config) { c.TraceStoreDetail = detail })
		app := a.PublishDir("examples/seed/03-labels")
		a.PutSettingsFile("examples/seed/03-labels/settings.yaml")
		cust := a.Identity("cust-1", domain.AudienceCustomer)
		ses := a.OpenAs(cust, app, nil)
		front := a.Say(ses.Session.ID, "front", "when do you open?", cust)
		a.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
		q := telemetry.TraceQuery{SessionID: ses.Session.ID}
		// the node's memory is read before the flush: what it holds then has
		// ended, so the flush writes all of it; a span ending after (the
		// node's background calls) is in neither count's reach
		own, err := a.App.Telemetry.Store().TraceSpans(a.Ctx, q)
		require.NoError(t, err)
		require.NoError(t, a.App.Telemetry.ForceFlush(a.Ctx))
		shared, err := b.Traces.TraceSpans(a.Ctx, q)
		require.NoError(t, err)
		count := func(spans []telemetry.Span) (n int) {
			for _, sp := range spans {
				if isCall(sp) {
					n++
				}
			}
			return n
		}
		require.NotZero(t, count(own), "node A's memory has the turn's store calls")
		if detail {
			ids := map[string]bool{}
			for _, sp := range shared {
				ids[sp.SpanID] = true
			}
			for _, sp := range own {
				if isCall(sp) {
					assert.True(t, ids[sp.SpanID], "--trace-store-detail keeps every call: %s %s", sp.Name, sp.SpanID)
				}
			}
			continue
		}
		for _, sp := range shared {
			if isCall(sp) {
				assert.True(t, sp.Status == "Error" || sp.End.Sub(sp.Start) >= telemetry.LeafCallThreshold, "kept a fast call: %s %v", sp.Name, sp.End.Sub(sp.Start))
			}
		}
		assert.Less(t, count(shared), count(own), "the fast calls are left out of the fleet's store")
	}
}

// A reader on its own memory store sees no turn another node ran: the
// choice the flag makes.
func TestTraceRead_MemoryReadsThisNodeAlone(t *testing.T) {
	a, b := twoNodes(t, arbor.TraceStoreMemory)
	app := a.PublishDir("examples/seed/03-labels")
	a.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := a.Identity("cust-1", domain.AudienceCustomer)
	ses := a.OpenAs(cust, app, nil)
	front := a.Say(ses.Session.ID, "front", "when do you open?", cust)
	a.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	require.NoError(t, a.App.Telemetry.ForceFlush(a.Ctx))
	spans, err := b.Traces.TraceSpans(a.Ctx, telemetry.TraceQuery{SessionID: ses.Session.ID})
	require.NoError(t, err)
	assert.Empty(t, spans)
	own, err := a.App.Traces.TraceSpans(a.Ctx, telemetry.TraceQuery{SessionID: ses.Session.ID})
	require.NoError(t, err)
	assert.NotEmpty(t, own, "node A writes the fleet's store and reads it (its ephemeral store is Redis)")
}

// An unknown trace store refuses the boot.
func TestTraceRead_AnUnknownStoreRefusesTheBoot(t *testing.T) {
	_, err := arbor.New(context.Background(), arbor.Config{InMemory: true, TraceStore: "elastic"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// A sample node A took reads from node B: on Redis the metrics component
// is the fleet's (docs/2026-11-10-design-telemetry-read.md §3).
func TestSeriesRead_ANodesSamplesReadFromAnyNode(t *testing.T) {
	a, b := twoNodes(t, "")
	require.NoError(t, a.App.Telemetry.Instruments().WithNode("node-a").Sample(a.Ctx, a.Clock.Now()))
	res, err := b.ReadMetricSeries.Do(a.Ctx, usecase.MetricSeriesQuery{Name: telemetry.MetricProcessGoroutines, Window: "1m", Step: "1m",
		Dims: map[string]string{string(telemetry.KeyNodeID): "node-a"}})
	require.NoError(t, err)
	require.Len(t, res.Series, 1, "node B reads node A's goroutines")
	require.NotEmpty(t, res.Series[0].Points)
	assert.Positive(t, res.Series[0].Points[len(res.Series[0].Points)-1][1])
	names, err := b.ListMetrics.Do(a.Ctx)
	require.NoError(t, err)
	found := false
	for _, n := range names {
		found = found || n.Name == telemetry.MetricProcessGoroutines
	}
	assert.True(t, found, "and lists it")
}

// views/nodes carries each node's process.series from the metrics
// component, over the window and step the view states.
func TestTheNodesViewCarriesTheProcessSeries(t *testing.T) {
	s := inboxNode(t)
	require.NoError(t, s.n.App.Telemetry.Instruments().WithNode(s.n.App.Cfg.NodeID).Sample(s.n.Ctx, s.n.Clock.Now()))
	s.n.ReflectNow() // the series is read from the samples the pass takes
	code, v := getView(t, s.n, "/v1/admin/views/nodes", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var nodes []usecase.EnvNodesRow
	require.NoError(t, json.Unmarshal(v["nodes"], &nodes))
	require.NotEmpty(t, nodes)
	series := nodes[0].Process.Series
	require.NotNil(t, series)
	assert.Equal(t, int64(3600), series.WindowSeconds)
	assert.Equal(t, int64(60), series.StepSeconds)
	assert.NotEmpty(t, series.Goroutines, "the node's goroutines over the window")
	assert.NotEmpty(t, series.HeapBytes)
}

// On a node trusting an outside issuer (the deployment K-84's filter is
// for), a healthy authenticated read leaves nothing in the fleet's trace
// store, and a 403 to that caller leaves its request's span: the issuer's
// verification is a counter (arbor.auth.verify), not a span, so no child
// keeps a healthy request, and an error envelope's trace id resolves. The
// node's own memory keeps both requests.
func TestTraceRead_AnOutsideCallersHealthyReadLeavesNothingShared(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	eph := arborredis.NewEphemeralStore(rdb, "arbor")
	n, iss, app := outsideNode(t, arbortest.WithArborOptions(arbor.WithStores(memory.NewCoordinationStore(), eph, memory.NewArtifactStore(), nil)))
	require.NotNil(t, n.App.Traces)
	sessions := "/v1/apps/" + app + "/sessions/"

	ada := outsideToken(t, n, iss, adaSub, app, "Ada Lovelace", "customers")
	code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/latest/sessions", ada, map[string]any{})
	require.Less(t, code, 300, string(raw))
	sid := arbortest.JSONMap(t, raw)["session_id"].(string)

	code, raw = arbortest.HTTP(t, n, http.MethodGet, sessions+sid, ada, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	eve := outsideToken(t, n, iss, eveSub, app, "Eve", "customers")
	code, raw = arbortest.HTTP(t, n, http.MethodPost, sessions+sid+"/participants", eve, map[string]any{"role": "agent"})
	require.Equal(t, http.StatusForbidden, code, string(raw))
	require.NoError(t, n.App.Telemetry.ForceFlush(n.Ctx))

	q := telemetry.TraceQuery{SessionID: sid}
	requests := func(spans []telemetry.Span) map[string]int {
		out := map[string]int{}
		for _, sp := range spans {
			if len(sp.Name) > len(telemetry.SpanHTTPPrefix) && sp.Name[:len(telemetry.SpanHTTPPrefix)] == telemetry.SpanHTTPPrefix {
				out[sp.Attr(telemetry.KeyHTTPResponseStatus)]++
			}
		}
		return out
	}
	own, err := n.App.Telemetry.Store().TraceSpans(n.Ctx, q)
	require.NoError(t, err)
	mine := requests(own)
	require.NotZero(t, mine["200"], "the node's memory keeps the healthy read")
	require.NotZero(t, mine["403"], "and the refusal")

	shared, err := n.App.Traces.TraceSpans(n.Ctx, q)
	require.NoError(t, err)
	got := requests(shared)
	assert.Zero(t, got["200"], "a healthy authenticated read leaves nothing in the shared store")
	assert.Equal(t, 1, got["403"], "the 403 to that caller leaves its request")
	for _, sp := range shared {
		if sp.Attr(telemetry.KeyHTTPResponseStatus) == "403" {
			assert.Equal(t, "true", sp.Attr(telemetry.KeyIdentityAuthenticated))
		}
	}
}
