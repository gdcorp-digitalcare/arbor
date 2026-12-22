package telemetry_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/loaapp/arbor/telemetry"
)

type capture struct {
	mu    sync.Mutex
	spans []telemetry.Span
	logs  int
	erase int
}

func (c *capture) WriteSpans(_ context.Context, s []telemetry.Span) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.spans = append(c.spans, s...)
	return nil
}
func (c *capture) WriteLogs(_ context.Context, l []telemetry.Log) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.logs += len(l)
	return nil
}
func (c *capture) EraseSession(context.Context, string, []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.erase++
	return nil
}
func (c *capture) ids() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, s := range c.spans {
		out = append(out, s.SpanID)
	}
	return out
}

func fspan(id, parent, name string, dur time.Duration, status string, kv ...string) telemetry.Span {
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	a := map[attribute.Key]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		a[attribute.Key(kv[i])] = kv[i+1]
	}
	return telemetry.Span{TraceID: "t", SpanID: id, ParentID: parent, Name: name, Start: t0, End: t0.Add(dur), Status: status, Attributes: a}
}

// The counts and the summed durations of the dropped calls are stamped on the
// parent when it is written, though the parent comes in a later batch than
// its children; the input spans are not changed, and logs and erasures pass.
func TestTraceFilter_TheParentCarriesWhatWasLeftOut(t *testing.T) {
	c := &capture{}
	f := telemetry.NewTraceFilter(c)
	ms := time.Millisecond
	require.NoError(t, f.WriteSpans(context.Background(), []telemetry.Span{
		fspan("e1", "step", telemetry.SpanEphemeralCall, 2*ms, "Unset"),
		fspan("q1", "step", telemetry.SpanStoreQuery, 3*ms, "Unset"),
	}))
	assert.Empty(t, c.ids(), "nothing kept, nothing written")
	step := fspan("step", "", "arbor.turn.step", 50*ms, "Unset")
	require.NoError(t, f.WriteSpans(context.Background(), []telemetry.Span{
		fspan("e2", "step", telemetry.SpanEphemeralCall, 4*ms, "Unset"), step}))
	require.Equal(t, []string{"step"}, c.ids())
	got := c.spans[0]
	assert.Equal(t, "2", got.Attr(telemetry.KeyTraceDroppedEphemeralCalls))
	assert.Equal(t, "6", got.Attr(telemetry.KeyTraceDroppedEphemeralMs))
	assert.Equal(t, "1", got.Attr(telemetry.KeyTraceDroppedStoreQueries))
	assert.Equal(t, "3", got.Attr(telemetry.KeyTraceDroppedStoreMs))
	assert.Empty(t, step.Attr(telemetry.KeyTraceDroppedEphemeralCalls), "the caller's span is not changed")

	// a parent written once is told no more
	require.NoError(t, f.WriteSpans(context.Background(), []telemetry.Span{fspan("step", "", "arbor.turn.step", 50*ms, "Unset")}))
	assert.Empty(t, c.spans[1].Attr(telemetry.KeyTraceDroppedEphemeralCalls))

	require.NoError(t, f.WriteLogs(context.Background(), []telemetry.Log{{}}))
	require.NoError(t, f.EraseSession(context.Background(), "s", nil))
	assert.Equal(t, 1, c.logs)
	assert.Equal(t, 1, c.erase)
}

// A call is dropped under the threshold and kept at it or on an error, and a
// call with a child is kept, in the batch of its child or after it.
func TestTraceFilter_OnlyLeafCallsAreDropped(t *testing.T) {
	c := &capture{}
	f := telemetry.NewTraceFilter(c)
	ms := time.Millisecond
	under := telemetry.LeafCallThreshold - time.Nanosecond
	require.NoError(t, f.WriteSpans(context.Background(), []telemetry.Span{
		fspan("under", "p", telemetry.SpanEphemeralCall, under, "Unset"),
		fspan("at", "p", telemetry.SpanEphemeralCall, telemetry.LeafCallThreshold, "Unset"),
		fspan("err", "p", telemetry.SpanStoreQuery, ms, "Error"),
		// a child of a fast call, in the same batch and in the next
		fspan("kid1", "mother", "arbor.module.call", ms, "Unset"),
		fspan("mother", "p", telemetry.SpanEphemeralCall, ms, "Unset"),
	}))
	require.NoError(t, f.WriteSpans(context.Background(), []telemetry.Span{
		fspan("kid2", "late", "arbor.module.call", ms, "Unset"),
	}))
	require.NoError(t, f.WriteSpans(context.Background(), []telemetry.Span{
		fspan("late", "p", telemetry.SpanStoreQuery, ms, "Unset"),
	}))
	assert.Equal(t, []string{"at", "err", "kid1", "mother", "kid2", "late"}, c.ids())
	assert.Equal(t, 10*ms, telemetry.LeafCallThreshold)
}

// The tallies are bounded: past the cap the oldest parent's is gone, the
// newest is not, and nothing grows without end.
func TestTraceFilter_TheTalliesAreBounded(t *testing.T) {
	c := &capture{}
	f := telemetry.NewTraceFilter(c)
	for i := 0; i < 5000; i++ {
		require.NoError(t, f.WriteSpans(context.Background(), []telemetry.Span{
			fspan(fmt.Sprintf("c%d", i), fmt.Sprintf("p%d", i), telemetry.SpanEphemeralCall, time.Millisecond, "Unset")}))
	}
	require.NoError(t, f.WriteSpans(context.Background(), []telemetry.Span{
		fspan("p0", "", "arbor.turn.step", time.Second, "Unset"),
		fspan("p4999", "", "arbor.turn.step", time.Second, "Unset"),
	}))
	require.Len(t, c.spans, 2)
	assert.Empty(t, c.spans[0].Attr(telemetry.KeyTraceDroppedEphemeralCalls), "the oldest tally was evicted")
	assert.Equal(t, "1", c.spans[1].Attr(telemetry.KeyTraceDroppedEphemeralCalls))
}

// The filter stands only in front of the fleet's writer: the node's
// in-memory store, fed by the SDK beside it, has every span, and the fleet's
// writer gets the kept ones with the parent's counts.
func TestTraceFilter_TheNodesMemoryKeepsEverySpan(t *testing.T) {
	c := &capture{}
	tel := newInMemory(t, telemetry.Config{})
	tel.ExportTraces(telemetry.NewTraceFilter(c), time.Now)
	ctx := context.Background()
	tr := tel.Tracer("t")
	ctx, parent := tr.Start(ctx, "arbor.turn.step")
	_, call := tr.Start(ctx, telemetry.SpanEphemeralCall)
	call.End()
	_, bad := tr.Start(ctx, telemetry.SpanStoreQuery)
	bad.SetStatus(codes.Error, "the statement failed")
	bad.End()
	_, req := tr.Start(context.Background(), "arbor.http.ledger.read")
	req.End()
	parent.End()
	require.NoError(t, tel.ForceFlush(context.Background()))

	assert.Len(t, tel.Store().Spans(telemetry.Query{}), 4, "the node's own memory keeps every span")
	var names []string
	for _, s := range c.spans {
		names = append(names, s.Name)
	}
	assert.ElementsMatch(t, []string{"arbor.turn.step", telemetry.SpanStoreQuery}, names)
	for _, s := range c.spans {
		if s.Name == "arbor.turn.step" {
			assert.Equal(t, "1", s.Attr(telemetry.KeyTraceDroppedEphemeralCalls))
		}
	}
}
