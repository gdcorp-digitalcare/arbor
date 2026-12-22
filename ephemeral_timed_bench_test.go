package arbor

import (
	"context"
	"testing"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ephemeraltest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
)

// What timing a call costs over the memory store, the cheapest there is: the
// wrapper's two clock reads and one histogram observation against the bare
// call.
func BenchmarkEphemeralCall(b *testing.B) {
	ctx := context.Background()
	tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: "bench", InMemory: true})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = tel.Shutdown(ctx) })
	now := ephemeraltest.T0()
	stream, key := domain.OutboxStreamKey("s1", "a1"), domain.KVKey("s1", "a1")
	for name, store := range map[string]domain.EphemeralStore{
		"bare":  memory.NewEphemeralStore(),
		"timed": newTimedEphemeral(memory.NewEphemeralStore(), tel.Instruments().WithNode("n1"), nil),
	} {
		b.Run("AppendStream/"+name, func(b *testing.B) {
			fields := map[string]string{"k": "v"}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := store.AppendStream(ctx, stream, nil, fields, domain.AppendOpts{MaxLen: 100}, now); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("HashGet/"+name, func(b *testing.B) {
			if err := store.HashSet(ctx, key, "f", "v", 0, now); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, _, err := store.HashGet(ctx, key, "f", now); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
