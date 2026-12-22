//go:build integration

package arbor

import (
	"context"
	"testing"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ephemeraltest"
	"github.com/loaapp/arbor/store/integtest"
	arborredis "github.com/loaapp/arbor/store/redis"
	"github.com/loaapp/arbor/telemetry"
)

// The same two calls over a real Valkey server on loopback (skipped without
// ARBOR_VALKEY_SERVER), where a call's own time is a round trip: what the
// timing adds against it.
func BenchmarkEphemeralCallValkey(b *testing.B) {
	ctx := context.Background()
	srv := integtest.StartValkey(b)
	rdb := srv.Client()
	b.Cleanup(func() { _ = rdb.Close() })
	tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: "bench", InMemory: true})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = tel.Shutdown(ctx) })
	bare := arborredis.NewEphemeralStore(rdb, "arbor")
	now := ephemeraltest.T0()
	stream, key := domain.OutboxStreamKey("s1", "a1"), domain.KVKey("s1", "a1")
	for name, store := range map[string]domain.EphemeralStore{
		"bare":  bare,
		"timed": newTimedEphemeral(bare, tel.Instruments().WithNode("n1"), nil),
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
