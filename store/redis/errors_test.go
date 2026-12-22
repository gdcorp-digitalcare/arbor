package redis_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	arborredis "github.com/loaapp/arbor/store/redis"
)

// refusing is a store over a miniredis that answers every command of the
// store (not the client's own handshake) with the error reply text.
func refusing(t *testing.T, text string) *arborredis.EphemeralStore {
	t.Helper()
	mr := miniredis.RunT(t)
	mr.Server().SetPreHook(func(c *server.Peer, cmd string, _ ...string) bool {
		switch cmd {
		case "HELLO", "CLIENT", "AUTH":
			return false
		}
		c.WriteError(text)
		return true
	})
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	return arborredis.NewEphemeralStore(rdb, "arbor")
}

// every call of the store, by name, each returning the error it ended with
func everyCall(s *arborredis.EphemeralStore) map[string]func(ctx context.Context) error {
	t0 := time.Unix(100, 0)
	k := domain.Key{Session: "s1", Name: "x"}
	one := func(_ any, err error) error { return err }
	return map[string]func(context.Context) error{
		"AppendStream (explicit id)": func(ctx context.Context) error {
			return one(s.AppendStream(ctx, k, &domain.StreamID{Major: 1}, map[string]string{"a": "b"}, domain.AppendOpts{TTL: time.Minute}, t0))
		},
		"AppendStream (automatic id)": func(ctx context.Context) error {
			return one(s.AppendStream(ctx, k, nil, map[string]string{"a": "b"}, domain.AppendOpts{}, t0))
		},
		"ReadStreams": func(ctx context.Context) error {
			return one(s.ReadStreams(ctx, []domain.StreamRead{{Key: k}}, 10, false, t0))
		},
		"ReadStreams (tail)": func(ctx context.Context) error {
			return one(s.ReadStreams(ctx, []domain.StreamRead{{Key: k, Tail: true}}, 10, false, t0))
		},
		"ReadStreams (blocking)": func(ctx context.Context) error {
			return one(s.ReadStreams(ctx, []domain.StreamRead{{Key: k}}, 10, true, t0))
		},
		"StreamInfo":   func(ctx context.Context) error { return one(s.StreamInfo(ctx, k, t0)) },
		"StreamExpiry": func(ctx context.Context) error { return one(s.StreamExpiry(ctx, k, t0)) },
		"HashSet":      func(ctx context.Context) error { return s.HashSet(ctx, k, "f", "v", time.Minute, t0) },
		"HashGet":      func(ctx context.Context) error { _, _, err := s.HashGet(ctx, k, "f", t0); return err },
		"HashGetAll":   func(ctx context.Context) error { return one(s.HashGetAll(ctx, k, t0)) },
		"HashDel":      func(ctx context.Context) error { return s.HashDel(ctx, k, "f", t0) },
		"Set":          func(ctx context.Context) error { return s.Set(ctx, k, []byte("v"), time.Minute, t0) },
		"Get":          func(ctx context.Context) error { _, _, err := s.Get(ctx, k, t0); return err },
		"Del":          func(ctx context.Context) error { return s.Del(ctx, k) },
	}
}

// The server's own answers to a call are the store's, not an outage:
// internal.store, not retryable, the reply's word in the details and its text
// under the cause. Nothing that the same call meets again is told to be
// tried again.
func TestAServerRefusalIsNotUnavailable(t *testing.T) {
	for _, text := range []string{
		"CROSSSLOT Keys in request don't hash to the same slot",
		"WRONGTYPE Operation against a key holding the wrong kind of value",
		"NOSCRIPT No matching script. Please use EVAL.",
		"NOPERM User default has no permissions to run the 'get' command",
		"NOAUTH Authentication required.",
		"WRONGPASS invalid username-password pair or user is disabled.",
		"ERR Error running script (call to f_x): @user_script:2: boom",
	} {
		word, _, _ := strings.Cut(text, " ")
		t.Run(word, func(t *testing.T) {
			s := refusing(t, text)
			for name, call := range everyCall(s) {
				err := call(context.Background())
				require.Error(t, err, name)
				de := domain.As(err)
				require.NotNil(t, de, "%s: %v", name, err)
				assert.Equal(t, "internal.store", de.Code, "%s: %v", name, err)
				assert.False(t, domain.IsRetryable(err), "%s: a refusal that will not succeed is never retryable", name)
				assert.False(t, domain.HasCode(err, domain.CodeUnavailable), name)
				require.Len(t, de.Details, 1, name)
				assert.Equal(t, strings.ToLower(word), de.Details[0].Code, name)
				assert.Contains(t, err.Error(), text, "%s: the server's reply stays under the cause", name)
			}
		})
	}
}

// The server saying "not now" is an outage of the moment: unavailable,
// retryable, as a server that is down is.
func TestAServerNotReadyIsUnavailable(t *testing.T) {
	for _, text := range []string{
		"LOADING Redis is loading the dataset in memory",
		"BUSY Redis is busy running a script. You can only call SCRIPT KILL or SHUTDOWN NOSAVE.",
		"CLUSTERDOWN The cluster is down",
		"TRYAGAIN Multiple keys request during rehashing of slot",
		"MASTERDOWN Link with MASTER is down and replica-serve-stale-data is set to 'no'.",
		"NOREPLICAS Not enough good replicas to write.",
		"ERR max number of clients reached",
		// a failover answers READONLY until the client has reconnected, and a
		// server at maxmemory takes the call once its keys have expired: the
		// same node with the same configuration can make the call again
		"READONLY You can't write against a read only replica.",
		"OOM command not allowed when used memory > 'maxmemory'.",
	} {
		word, _, _ := strings.Cut(text, " ")
		t.Run(word, func(t *testing.T) {
			s := refusing(t, text)
			for name, call := range everyCall(s) {
				err := call(context.Background())
				require.Error(t, err, name)
				assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", name, err)
				assert.True(t, domain.IsRetryable(err), name)
				// the reply's word is in the details: an operator tells a full
				// server or a replica from an outage
				de := domain.As(err)
				require.NotEmpty(t, de.Details, name)
				assert.Equal(t, strings.ToLower(word), de.Details[0].Code, name)
			}
		})
	}
}

// A single-node client sent to another node by MOVED or ASK has a cluster
// in front of it that it cannot follow: nothing will change, so it is the
// store's own refusal, not an outage. (A cluster client's MOVED or ASK, with
// redirects off or exhausted, is an outage of the moment: a stale map that
// the client reloads; valkey_errors_integration_test.go.)
func TestARedirectToAClientThatCannotFollowIsARefusal(t *testing.T) {
	for _, text := range []string{"MOVED 3999 127.0.0.1:6381", "ASK 3999 127.0.0.1:6381"} {
		s := refusing(t, text)
		err := s.Set(context.Background(), domain.Key{Session: "s1", Name: "x"}, []byte("v"), 0, time.Time{})
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, "internal.store"), "%s: %v", text, err)
		assert.False(t, domain.IsRetryable(err), text)
	}
}

// A call whose context is done is the caller's leaving: unavailable (the
// call could not be carried), and the context's own error stays under it.
func TestADoneContextIsUnavailable(t *testing.T) {
	s := refusing(t, "WRONGTYPE would be the answer")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, call := range everyCall(s) {
		if name == "ReadStreams" || strings.HasPrefix(name, "ReadStreams (") {
			continue // a read the caller left ends with nothing, as it always did (ReadStreams)
		}
		err := call(ctx)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", name, err)
		assert.True(t, domain.IsRetryable(err), name)
		assert.ErrorIs(t, err, context.Canceled, name)
	}
}
