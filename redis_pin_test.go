package arbor

import (
	"runtime/debug"
	"testing"
)

// goRedisPinned is the go-redis version the node's Redis client was proved
// on. The cluster client's guarantee that a write whose reply is lost is not
// sent again rests on where that version reads Cmder.NoRetry
// (osscluster.go, ClusterClient.process: the network-retry branch, after the
// MOVED and ASK handling, and the pipeline paths); a different version may
// read it elsewhere.
const goRedisPinned = "v9.22.0"

// Fails when the go-redis module is not exactly goRedisPinned. Before the pin
// is moved, run by hand, with a Valkey binary:
//
//	ARBOR_VALKEY_SERVER=<path to valkey-server> go test -tags integration -race -run 'TestRedisClient_' .
//
// Step 3 of ST-16 removes this test when those run on every push.
func TestGoRedisIsThePinnedVersion(t *testing.T) {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		t.Fatal("the test binary carries no build information")
	}
	for _, d := range bi.Deps {
		if d.Path == "github.com/redis/go-redis/v9" {
			if d.Version != goRedisPinned {
				t.Fatalf("go-redis is %s, the node's Redis client was proved on %s: the no-retry hook of external.go (openRedisVia) depends on where the client reads NoRetry. Run by hand before moving the pin: ARBOR_VALKEY_SERVER=<valkey-server> go test -tags integration -race -run 'TestRedisClient_' .  (ST-16 step 3 removes this test when those run per push)", d.Version, goRedisPinned)
			}
			return
		}
	}
	t.Fatal("go-redis is not among the test binary's dependencies")
}
