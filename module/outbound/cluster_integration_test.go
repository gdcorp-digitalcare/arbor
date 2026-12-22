//go:build integration

package outbound_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/outbound"
	"github.com/loaapp/arbor/store/integtest"
	arborredis "github.com/loaapp/arbor/store/redis"
)

// On a real Valkey cluster, two sessions' streams are in different slots,
// so a blocked read over both is refused (CROSSSLOT): every append to
// either session is delivered by the loop's wait, never by its poll (here
// a timer that never fires).
func TestOnAValkeyClusterEverySessionIsDeliveredWithoutThePoll(t *testing.T) {
	cl := integtest.StartValkeyCluster(t)
	streams := arborredis.NewEphemeralStore(cl.Client(func(o *goredis.ClusterOptions) { o.MaxRetries = -1 }), "ob")
	f := newFixture(t)
	f.m = f.build(t, func(d *outbound.Deps) { d.Streams = streams; d.After = never })
	sessions := []string{"s1", "s2"}
	for _, s := range sessions {
		require.NoError(t, f.m.SessionOpening(context.Background(), module.SessionRef{ID: s, App: "support", Revision: 1},
			decl(t, webhook("https://hooks.example/arbor"))))
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.m.Run(ctx) }()
	defer func() { cancel(); <-done }()

	for i, s := range []string{"s1", "s2", "s2", "s1"} {
		want := f.delivered(s) + 1
		id := domain.StreamEntryID(int64(10 + i))
		_, err := streams.AppendStream(context.Background(), domain.OutboxStreamKey(s, "a-front"), &id,
			domain.StreamFields(domain.StreamEntry{SessionID: s, Stream: "a-front", Pos: int64(10 + i), Kind: "reply", Payload: json.RawMessage(`"hi"`), CreatedAt: t0}),
			domain.AppendOpts{}, time.Time{})
		require.NoError(t, err)
		require.Eventually(t, func() bool { return f.delivered(s) == want }, 20*time.Second, 5*time.Millisecond, "append %d to %s", i, s)
	}
}
