package telemetrytest

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

// RunSessionIndexTrim runs the bound of a shared trace store's session
// index against stores built by f: a session's index keeps maxIndex traces,
// and a trace trimmed off it is deleted with it (a trace belongs to one
// session), so a session holds at most maxIndex trace streams. The oldest
// go; the newest read back whole; a trace indexed again in a later batch
// stays while its newer entry does.
func RunSessionIndexTrim(t *testing.T, f TraceFactory, maxIndex int) {
	t.Helper()
	span := func(trace string) telemetry.Span {
		return telemetry.Span{TraceID: trace, SpanID: "s-" + trace, Name: "arbor.turn", Start: T0(), End: T0(),
			Attributes: attrs(string(telemetry.KeySessionID), "s1")}
	}
	reads := func(ctx context.Context, s TraceStore, trace string) int {
		got, err := s.Reader.TraceSpans(ctx, telemetry.TraceQuery{TraceID: trace})
		require.NoError(t, err)
		return len(got)
	}
	t.Run("TheOldestTracesAreDeletedWithTheirIndexEntry", func(t *testing.T) {
		ctx := context.Background()
		s := f(t)
		const extra = 7
		for i := 0; i < maxIndex+extra; i++ {
			require.NoError(t, s.Writer.WriteSpans(ctx, []telemetry.Span{span(fmt.Sprintf("t%05d", i))}))
		}
		held := 0
		for i := 0; i < maxIndex+extra; i++ {
			n := reads(ctx, s, fmt.Sprintf("t%05d", i))
			if i < extra {
				assert.Zero(t, n, "trace %d left the index and is gone", i)
			} else {
				assert.Equal(t, 1, n, "trace %d is in the index and reads back", i)
			}
			held += n
		}
		assert.Equal(t, maxIndex, held, "a session holds exactly the index's bound of trace streams")
	})
	t.Run("ATraceIndexedAgainStaysWhileItsNewestEntryDoes", func(t *testing.T) {
		ctx := context.Background()
		s := f(t)
		require.NoError(t, s.Writer.WriteSpans(ctx, []telemetry.Span{span("dup")}))
		for i := 0; i < maxIndex-1; i++ {
			require.NoError(t, s.Writer.WriteSpans(ctx, []telemetry.Span{span(fmt.Sprintf("f%05d", i))}))
		}
		// the index is full; "dup" again trims its own first entry
		require.NoError(t, s.Writer.WriteSpans(ctx, []telemetry.Span{{TraceID: "dup", SpanID: "s-dup-2", Name: "arbor.turn", Start: T0(), End: T0(),
			Attributes: attrs(string(telemetry.KeySessionID), "s1")}}))
		assert.Equal(t, 2, reads(ctx, s, "dup"), "its entry was trimmed, its trace is named again and stays")
		require.NoError(t, s.Writer.WriteSpans(ctx, []telemetry.Span{span("last")}))
		assert.Zero(t, reads(ctx, s, "f00000"), "the oldest entry left")
		assert.Equal(t, 2, reads(ctx, s, "dup"))
		assert.Equal(t, 1, reads(ctx, s, "last"))
	})
}
