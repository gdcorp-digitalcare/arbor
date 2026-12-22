package telemetrytest

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

// RunTraceFilter runs the fleet's write filter (telemetry.TraceFilter, K-84)
// in front of stores built by f. The filter is the one named difference
// between the stores of a node: the node's memory and the OTLP exporter keep
// every span (the unfiltered cases), the fleet's trace store keeps what a
// person reads a trace for (the filtered ones); it is run over both stores
// so that what is kept does not depend on which one is behind it.
func RunTraceFilter(t *testing.T, f TraceFactory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, TraceStore){
		"HTTPSpansAreKeptOnlyForAnErrorToAnAuthenticatedCaller": filterHTTP,
		"AFastHealthyCallIsDroppedAndCountedOnItsParent":        filterLeaves,
		"ASpanWithAKeptChildIsKept":                             filterKeepsParentsOfKept,
		"TheUnfilteredStoreKeepsEverySpan":                      filterNoneKeepsAll,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

func sp(trace, id, parent, name string, dur time.Duration, status string, kv ...string) telemetry.Span {
	t0 := T0()
	a := attrs(append([]string{string(telemetry.KeySessionID), "s1"}, kv...)...)
	return telemetry.Span{TraceID: trace, SpanID: id, ParentID: parent, Name: name, Start: t0, End: t0.Add(dur), Status: status, Attributes: a}
}

func httpSpan(trace string, status int, authed string) telemetry.Span {
	kv := []string{string(telemetry.KeyHTTPResponseStatus), strconv.Itoa(status)}
	if authed != "" {
		kv = append(kv, string(telemetry.KeyIdentityAuthenticated), authed)
	}
	return sp(trace, "h-"+trace, "", "arbor.http.ledger.read", time.Millisecond, "Unset", kv...)
}

func traceIDs(t *testing.T, s TraceStore, trace string) []string {
	t.Helper()
	got, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{TraceID: trace})
	require.NoError(t, err)
	return spanIDs(got)
}

func filterHTTP(t *testing.T, s TraceStore) {
	w := telemetry.NewTraceFilter(s.Writer)
	spans := []telemetry.Span{
		httpSpan("ok", 200, "true"),
		httpSpan("e4", 404, "true"),
		httpSpan("e5", 503, "true"),
		httpSpan("u401", 401, "false"),
		httpSpan("noid", 401, ""),
		httpSpan("u500", 500, "false"),
		httpSpan("n503", 503, ""),
		httpSpan("pub500", 500, "false"),
		httpSpan("u403", 403, "false"),
	}
	require.NoError(t, w.WriteSpans(ctx, spans))
	assert.Empty(t, traceIDs(t, s, "ok"), "a healthy read is dropped")
	assert.Equal(t, []string{"h-e4"}, traceIDs(t, s, "e4"), "a 4xx to an authenticated caller is kept")
	assert.Equal(t, []string{"h-e5"}, traceIDs(t, s, "e5"), "a 5xx to an authenticated caller is kept")
	assert.Empty(t, traceIDs(t, s, "u401"), "a refusal of anonymity is never written")
	assert.Empty(t, traceIDs(t, s, "noid"), "nor one refused before an identity existed")
	assert.Equal(t, []string{"h-u500"}, traceIDs(t, s, "u500"), "a 5xx is the node's own failure, kept whoever asked")
	assert.Equal(t, []string{"h-n503"}, traceIDs(t, s, "n503"), "a 5xx before any identity (the issuer down) is kept")
	assert.Equal(t, []string{"h-pub500"}, traceIDs(t, s, "pub500"), "a 5xx on a public route to no credential is kept")
	assert.Empty(t, traceIDs(t, s, "u403"), "a 4xx to no verified credential is never written")
}

func filterLeaves(t *testing.T, s TraceStore) {
	w := telemetry.NewTraceFilter(s.Writer)
	ms := time.Millisecond
	call, q := telemetry.SpanEphemeralCall, telemetry.SpanStoreQuery
	require.NoError(t, w.WriteSpans(ctx, []telemetry.Span{
		sp("tr", "e1", "step", call, 2*ms, "Unset"),
		sp("tr", "e2", "step", call, 3*ms, "Unset"),
		sp("tr", "eslow", "step", call, telemetry.LeafCallThreshold, "Unset"),
		sp("tr", "eerr", "step", call, ms, "Error"),
		sp("tr", "q1", "step", q, 4*ms, "Unset"),
		sp("tr", "q2", "step", q, 5*ms, "Unset"),
		sp("tr", "qslow", "step", q, 50*ms, "Unset"),
		sp("tr", "step", "turn", "arbor.turn.step", 100*ms, "Unset"),
		sp("tr", "turn", "", "arbor.turn", 120*ms, "Unset"),
	}))
	got, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{TraceID: "tr"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"eslow", "eerr", "qslow", "step", "turn"}, spanIDs(got))
	for _, g := range got {
		if g.SpanID != "step" {
			assert.Empty(t, g.Attr(telemetry.KeyTraceDroppedEphemeralCalls), g.SpanID)
			continue
		}
		assert.Equal(t, "2", g.Attr(telemetry.KeyTraceDroppedEphemeralCalls))
		assert.Equal(t, "5", g.Attr(telemetry.KeyTraceDroppedEphemeralMs))
		assert.Equal(t, "2", g.Attr(telemetry.KeyTraceDroppedStoreQueries))
		assert.Equal(t, "9", g.Attr(telemetry.KeyTraceDroppedStoreMs))
	}
}

func filterKeepsParentsOfKept(t *testing.T, s TraceStore) {
	w := telemetry.NewTraceFilter(s.Writer)
	ms := time.Millisecond
	// a fast call that has a child that was kept (here an errored query), the
	// child in an earlier batch than the call, and a fast one with none; and
	// a request whose slow call was kept
	require.NoError(t, w.WriteSpans(ctx, []telemetry.Span{
		sp("tr", "child", "call", telemetry.SpanStoreQuery, ms, "Error"),
		sp("tr", "slow", "h-tr", telemetry.SpanEphemeralCall, 20*ms, "Unset"),
	}))
	require.NoError(t, w.WriteSpans(ctx, []telemetry.Span{
		sp("tr", "call", "step", telemetry.SpanEphemeralCall, ms, "Unset"),
		sp("tr", "plain", "step", telemetry.SpanEphemeralCall, ms, "Unset"),
		httpSpan("tr", 200, "true"),
	}))
	assert.ElementsMatch(t, []string{"child", "slow", "call", "h-tr"}, traceIDs(t, s, "tr"),
		"a call with a kept child is kept, a healthy request with a kept child too, a plain fast call is not")
}

func filterNoneKeepsAll(t *testing.T, s TraceStore) {
	ms := time.Millisecond
	require.NoError(t, s.Writer.WriteSpans(ctx, []telemetry.Span{
		httpSpan("tr", 200, "true"),
		sp("tr", "e", "step", telemetry.SpanEphemeralCall, ms, "Unset"),
		sp("tr", "q", "step", telemetry.SpanStoreQuery, ms, "Unset"),
	}))
	assert.ElementsMatch(t, []string{"h-tr", "e", "q"}, traceIDs(t, s, "tr"), "the store itself drops nothing; --trace-store-detail is this")
}
