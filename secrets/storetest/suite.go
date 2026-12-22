// Package storetest is the contract suite every secrets.Store passes: Run
// on the in-memory store and on each real one (a behavior difference
// between them is a bug in the abstraction), RunFaults on a store that can
// be made to fail (the in-memory one).
package storetest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
)

// T0 is the suite's clock origin.
func T0() time.Time { return time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC) }

// Faulty is a store whose failures a test provokes.
type Faulty interface {
	secrets.Store
	Unavailable(down bool)
	FailNext(op string, err error)
}

// The operations FailNext names: the Store methods' Go names.
const (
	OpGet         = "Get"
	OpList        = "List"
	OpWrite       = "Write"
	OpDelete      = "Delete"
	OpDeleteUnder = "DeleteUnder"
)

// Run runs every scenario on a fresh store from open.
func Run(t *testing.T, open func(t *testing.T) secrets.Store) {
	for _, sc := range []struct {
		name string
		run  func(t *testing.T, s secrets.Store)
	}{
		{"RoundTrip", roundTrip},
		{"WriteIsCompareAndSet", writeIsCompareAndSet},
		{"ConcurrentCreatesOneWins", concurrentCreatesOneWins},
		{"KindsAreApart", kindsAreApart},
		{"NodeKindIsApart", nodeKindIsApart},
		{"ListByScope", listByScope},
		{"Delete", deleteOne},
		{"DeleteUnder", deleteUnder},
		{"RefusesAMalformedWrite", refusesAMalformedWrite},
		{"DoneContextChangesNothing", doneContextChangesNothing},
		{"Watch", watch},
		{"InstantsReadBackToTheMicrosecond", instantsReadBackToTheMicrosecond},
	} {
		t.Run(sc.name, func(t *testing.T) { sc.run(t, open(t)) })
	}
}

func rec(scope domain.ScopeKey, name string, version int, data string) secrets.Record {
	return secrets.Record{Scope: scope, Kind: secrets.KindSecret, Name: name, Version: version,
		Envelope:  domain.Envelope{KeyID: "k#v1", Version: 1, Data: []byte(data)},
		CreatedAt: T0(), CreatedBy: "admin"}
}

// A record reads back as written, every field, times in UTC; a missing
// one is not_found.secret.
func roundTrip(t *testing.T, s secrets.Store) {
	ctx := context.Background()
	_, err := s.Get(ctx, domain.EnvScope(), secrets.KindSecret, "nope")
	assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound), "%v", err)

	r := rec(domain.AppScope("support"), "jira_token", 1, "sealed-1")
	require.NoError(t, s.Write(ctx, r, 0))
	got, err := s.Get(ctx, r.Scope, secrets.KindSecret, "jira_token")
	require.NoError(t, err)
	assert.Equal(t, r, got)

	local := time.FixedZone("x", 3600)
	next := r
	next.Version = 2
	next.Envelope = domain.Envelope{KeyID: "k#v2", Version: 2, Data: []byte("sealed-2")}
	next.Previous = &secrets.Prior{Envelope: r.Envelope, Version: 1, Until: T0().Add(5 * time.Minute).In(local)}
	next.RotatedAt, next.RotatedBy = T0().Add(time.Minute).In(local), "ops"
	require.NoError(t, s.Write(ctx, next, 1))
	got, err = s.Get(ctx, r.Scope, secrets.KindSecret, "jira_token")
	require.NoError(t, err)
	want := next
	want.Previous = &secrets.Prior{Envelope: r.Envelope, Version: 1, Until: T0().Add(5 * time.Minute)}
	want.RotatedAt = T0().Add(time.Minute)
	assert.Equal(t, want, got, "times come back in UTC")

	// a write that drops the previous value drops it
	third := want
	third.Version, third.Previous = 3, nil
	require.NoError(t, s.Write(ctx, third, 2))
	got, err = s.Get(ctx, r.Scope, secrets.KindSecret, "jira_token")
	require.NoError(t, err)
	assert.Nil(t, got.Previous)
	assert.Equal(t, 3, got.Version)
}

// A write lands only on the version it expects: a create on a record that
// exists, or an update on a version that moved, is CodeVersion and applies
// nothing.
func writeIsCompareAndSet(t *testing.T, s secrets.Store) {
	ctx := context.Background()
	r := rec(domain.EnvScope(), "tok", 1, "a")
	require.NoError(t, s.Write(ctx, r, 0))
	err := s.Write(ctx, rec(domain.EnvScope(), "tok", 1, "b"), 0)
	assert.True(t, domain.HasCode(err, secrets.CodeVersion), "a second create: %v", err)
	err = s.Write(ctx, rec(domain.EnvScope(), "tok", 3, "c"), 2)
	assert.True(t, domain.HasCode(err, secrets.CodeVersion), "an update of a version not stored: %v", err)
	err = s.Write(ctx, rec(domain.EnvScope(), "other", 2, "d"), 1)
	assert.True(t, domain.HasCode(err, secrets.CodeVersion), "an update of a record not there: %v", err)
	got, err := s.Get(ctx, domain.EnvScope(), secrets.KindSecret, "tok")
	require.NoError(t, err)
	assert.Equal(t, []byte("a"), got.Envelope.Data, "nothing refused was applied")
	_, err = s.Get(ctx, domain.EnvScope(), secrets.KindSecret, "other")
	assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound), "%v", err)
}

// Two creates of one record at once: exactly one wins.
func concurrentCreatesOneWins(t *testing.T, s secrets.Store) {
	ctx := context.Background()
	const n = 6
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = s.Write(ctx, secrets.Record{Scope: domain.AppScope("a"), Kind: secrets.KindKey, Name: "v1", Version: 1,
				Envelope: domain.Envelope{KeyID: "env#v1", Version: 1, Data: []byte{byte(i)}}, CreatedAt: T0()}, 0)
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
			continue
		}
		assert.True(t, domain.HasCode(err, secrets.CodeVersion) || domain.HasCode(err, domain.CodeStoreRetry), "a losing create: %v", err)
	}
	assert.Equal(t, 1, won)
}

// A secret and a key of one name at one scope are two records.
func kindsAreApart(t *testing.T, s secrets.Store) {
	ctx := context.Background()
	require.NoError(t, s.Write(ctx, rec(domain.AppScope("a"), "v1", 1, "secret"), 0))
	key := rec(domain.AppScope("a"), "v1", 1, "key")
	key.Kind = secrets.KindKey
	require.NoError(t, s.Write(ctx, key, 0))
	got, err := s.Get(ctx, domain.AppScope("a"), secrets.KindKey, "v1")
	require.NoError(t, err)
	assert.Equal(t, []byte("key"), got.Envelope.Data)
	list, err := s.List(ctx, secrets.Filter{Scope: domain.AppScope("a"), Kind: secrets.KindSecret})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, []byte("secret"), list[0].Envelope.Data)
	ok, err := s.Delete(ctx, domain.AppScope("a"), secrets.KindKey, "v1")
	require.NoError(t, err)
	assert.True(t, ok)
	_, err = s.Get(ctx, domain.AppScope("a"), secrets.KindSecret, "v1")
	require.NoError(t, err, "deleting the key left the secret")
}

// The node's own records are a kind of their own: the same name holds a
// secret and a node record apart, a listing of one kind never shows the
// other, and a delete takes one.
func nodeKindIsApart(t *testing.T, s secrets.Store) {
	ctx := context.Background()
	require.NoError(t, s.Write(ctx, rec(domain.EnvScope(), "fleet-key.a", 1, "secret"), 0))
	node := rec(domain.EnvScope(), "fleet-key.a", 1, "node")
	node.Kind = secrets.KindNode
	require.NoError(t, s.Write(ctx, node, 0))
	got, err := s.Get(ctx, domain.EnvScope(), secrets.KindNode, "fleet-key.a")
	require.NoError(t, err)
	assert.Equal(t, []byte("node"), got.Envelope.Data)
	assert.Equal(t, secrets.KindNode, got.Kind)
	nodes, err := s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Kind: secrets.KindNode})
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	assert.Equal(t, []byte("node"), nodes[0].Envelope.Data)
	plain, err := s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindSecret})
	require.NoError(t, err)
	require.Len(t, plain, 1)
	assert.Equal(t, []byte("secret"), plain[0].Envelope.Data)
	ok, err := s.Delete(ctx, domain.EnvScope(), secrets.KindNode, "fleet-key.a")
	require.NoError(t, err)
	assert.True(t, ok)
	_, err = s.Get(ctx, domain.EnvScope(), secrets.KindSecret, "fleet-key.a")
	require.NoError(t, err, "deleting the node record left the secret")
	// a node record is written at its expected version like any other
	require.NoError(t, s.Write(ctx, node, 0))
	node.Version = 2
	require.NoError(t, s.Write(ctx, node, 1))
	err = s.Write(ctx, node, 1)
	assert.True(t, domain.HasCode(err, secrets.CodeVersion), "%v", err)
}

func names(rs []secrets.Record) []string {
	out := []string{}
	for _, r := range rs {
		out = append(out, string(r.Scope)+"/"+r.Name)
	}
	return out
}

// List is one scope's records, or a scope's and everything below it, by
// scope then name; an app whose name only starts the same is not below.
func listByScope(t *testing.T, s secrets.Store) {
	ctx := context.Background()
	empty, err := s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.NotNil(t, empty)
	assert.Empty(t, empty)
	for _, r := range []secrets.Record{
		rec(domain.EnvScope(), "b", 1, ""), rec(domain.EnvScope(), "a", 1, ""),
		rec(domain.AppScope("sup"), "z", 1, ""), rec(domain.AppScope("support"), "y", 1, ""),
		rec(domain.PartitionScope("support", "acme"), "x", 1, ""), rec(domain.ParticipantScope("support", "u/1"), "w", 1, ""),
		rec(domain.AppScope("support"), "c", 1, ""),
	} {
		require.NoError(t, s.Write(ctx, r, 0))
	}
	key := rec(domain.AppScope("support"), "v1", 1, "")
	key.Kind = secrets.KindKey
	require.NoError(t, s.Write(ctx, key, 0))

	got, err := s.List(ctx, secrets.Filter{Scope: domain.AppScope("support"), Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.Equal(t, []string{"app/support/c", "app/support/y"}, names(got), "the scope alone, secrets only")
	got, err = s.List(ctx, secrets.Filter{Scope: domain.AppScope("support"), Under: true, Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.Equal(t, []string{"app/support/c", "app/support/y", "app/support/participant/u/1/w", "app/support/partition/acme/x"}, names(got))
	got, err = s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.Equal(t, []string{"env/a", "env/b"}, names(got))
	got, err = s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.Len(t, got, 7)
	got, err = s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindKey})
	require.NoError(t, err)
	assert.Equal(t, []string{"app/support/v1"}, names(got))
	got, err = s.List(ctx, secrets.Filter{Scope: domain.PartitionScope("support", "acme"), Under: true, Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.Equal(t, []string{"app/support/partition/acme/x"}, names(got))
}

func deleteOne(t *testing.T, s secrets.Store) {
	ctx := context.Background()
	require.NoError(t, s.Write(ctx, rec(domain.EnvScope(), "a", 1, ""), 0))
	ok, err := s.Delete(ctx, domain.EnvScope(), secrets.KindSecret, "a")
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = s.Delete(ctx, domain.EnvScope(), secrets.KindSecret, "a")
	require.NoError(t, err)
	assert.False(t, ok, "a second delete finds nothing")
	require.NoError(t, s.Write(ctx, rec(domain.EnvScope(), "a", 1, ""), 0), "a deleted record is created again from nothing")
}

// DeleteUnder removes every record at the scope and below it, keys too,
// and nothing outside it.
func deleteUnder(t *testing.T, s secrets.Store) {
	ctx := context.Background()
	for _, r := range []secrets.Record{
		rec(domain.EnvScope(), "e", 1, ""), rec(domain.AppScope("supportive"), "s", 1, ""),
		rec(domain.AppScope("support"), "a", 1, ""), rec(domain.PartitionScope("support", "acme"), "p", 1, ""),
		rec(domain.PartitionScope("support", "other"), "q", 1, ""), rec(domain.ParticipantScope("support", "u"), "u", 1, ""),
	} {
		require.NoError(t, s.Write(ctx, r, 0))
	}
	key := rec(domain.PartitionScope("support", "acme"), "v1", 1, "")
	key.Kind = secrets.KindKey
	require.NoError(t, s.Write(ctx, key, 0))

	n, err := s.DeleteUnder(ctx, domain.PartitionScope("support", "acme"))
	require.NoError(t, err)
	assert.Equal(t, 2, n, "the partition's secret and its key")
	n, err = s.DeleteUnder(ctx, domain.PartitionScope("support", "acme"))
	require.NoError(t, err)
	assert.Equal(t, 0, n)

	n, err = s.DeleteUnder(ctx, domain.AppScope("support"))
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	left, err := s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.Equal(t, []string{"env/e", "app/supportive/s"}, names(left))
}

func refusesAMalformedWrite(t *testing.T, s secrets.Store) {
	ctx := context.Background()
	bad := []secrets.Record{
		rec("app/", "a", 1, ""),
		rec(domain.EnvScope(), "not a name", 1, ""),
		{Scope: domain.EnvScope(), Kind: "other", Name: "a", Version: 1},
		{Scope: domain.EnvScope(), Kind: secrets.KindNode, Name: "not a name", Version: 1},
		rec(domain.EnvScope(), "a", 0, ""),
	}
	for _, r := range bad {
		err := s.Write(ctx, r, 0)
		assert.Truef(t, domain.HasCode(err, domain.CodeInvalidParams), "%+v: %v", r, err)
	}
	left, err := s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.Empty(t, left)
}

// A caller that gave up is told the store is unavailable, and nothing is
// applied.
func doneContextChangesNothing(t *testing.T, s secrets.Store) {
	ctx := context.Background()
	require.NoError(t, s.Write(ctx, rec(domain.EnvScope(), "a", 1, "x"), 0))
	done, cancel := context.WithCancel(ctx)
	cancel()
	unavailable := func(err error) {
		t.Helper()
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	}
	unavailable(s.Write(done, rec(domain.EnvScope(), "b", 1, ""), 0))
	_, err := s.Get(done, domain.EnvScope(), secrets.KindSecret, "a")
	unavailable(err)
	_, err = s.List(done, secrets.Filter{Scope: domain.EnvScope(), Kind: secrets.KindSecret})
	unavailable(err)
	_, err = s.Delete(done, domain.EnvScope(), secrets.KindSecret, "a")
	unavailable(err)
	_, err = s.DeleteUnder(done, domain.EnvScope())
	unavailable(err)
	all, err := s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.Equal(t, []string{"env/a"}, names(all))
}

// A Watcher tells of every write and delete; a store that is not one
// skips this.
func watch(t *testing.T, s secrets.Store) {
	w, ok := s.(secrets.Watcher)
	if !ok {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := w.Watch(ctx)
	require.NoError(t, err)
	next := func() secrets.Change {
		t.Helper()
		select {
		case c := <-ch:
			return c
		case <-time.After(10 * time.Second): // a hang guard
			t.Fatal("no change told")
		}
		return secrets.Change{}
	}
	require.NoError(t, s.Write(ctx, rec(domain.AppScope("a"), "tok", 1, ""), 0))
	assert.Equal(t, secrets.Change{Scope: domain.AppScope("a"), Kind: secrets.KindSecret, Name: "tok"}, next())
	_, err = s.Delete(ctx, domain.AppScope("a"), secrets.KindSecret, "tok")
	require.NoError(t, err)
	assert.Equal(t, secrets.Change{Scope: domain.AppScope("a"), Kind: secrets.KindSecret, Name: "tok"}, next())
	require.NoError(t, s.Write(ctx, rec(domain.PartitionScope("a", "p"), "x", 1, ""), 0))
	assert.Equal(t, "x", next().Name)
	nr := rec(domain.EnvScope(), "fleet-key.k", 1, "")
	nr.Kind = secrets.KindNode
	require.NoError(t, s.Write(ctx, nr, 0))
	assert.Equal(t, secrets.Change{Scope: domain.EnvScope(), Kind: secrets.KindNode, Name: "fleet-key.k"}, next())
	_, err = s.Delete(ctx, domain.EnvScope(), secrets.KindNode, "fleet-key.k")
	require.NoError(t, err)
	assert.Equal(t, secrets.Change{Scope: domain.EnvScope(), Kind: secrets.KindNode, Name: "fleet-key.k"}, next())
	_, err = s.DeleteUnder(ctx, domain.AppScope("a"))
	require.NoError(t, err)
	assert.Equal(t, secrets.Change{Scope: domain.AppScope("a"), Kind: "", Name: ""}, next(), "a delete under a scope is told as the scope")
}

// RunDown runs the scenario of a store that cannot be reached, on every
// store: open gives a fresh store and what takes it down (the memory
// store's Unavailable, a closed database, a closed pool). A store that is
// down answers every call unavailable and retryable, never internal: the
// caller may try again, and the edge answers 503, not 500.
func RunDown(t *testing.T, open func(t *testing.T) (s secrets.Store, down func())) {
	t.Run("DownIsUnavailable", func(t *testing.T) {
		s, down := open(t)
		ctx := context.Background()
		require.NoError(t, s.Write(ctx, rec(domain.EnvScope(), "kept", 1, "x"), 0))
		down()
		unavailable := func(op string, err error) {
			t.Helper()
			assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", op, err)
			assert.True(t, domain.IsRetryable(err), "%s is retryable: %v", op, err)
		}
		_, err := s.Get(ctx, domain.EnvScope(), secrets.KindSecret, "kept")
		unavailable(OpGet, err)
		_, err = s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Kind: secrets.KindSecret})
		unavailable(OpList, err)
		unavailable(OpWrite, s.Write(ctx, rec(domain.EnvScope(), "other", 1, "y"), 0))
		_, err = s.Delete(ctx, domain.EnvScope(), secrets.KindSecret, "kept")
		unavailable(OpDelete, err)
		_, err = s.DeleteUnder(ctx, domain.EnvScope())
		unavailable(OpDeleteUnder, err)
	})
}

// RunProgrammingError runs the scenario of a call that fails for a reason
// that is not the store's availability, on the SQL stores: open gives a
// fresh store and what corrupts every record (a raw statement through the
// test's handle, making a column unreadable as the Go type the store scans
// it into). The store's read fails in its own code, not at the database,
// and that is internal and not retryable: reported as unavailable it would
// be retried forever and read as an outage.
func RunProgrammingError(t *testing.T, open func(t *testing.T) (s secrets.Store, corrupt func(t *testing.T))) {
	t.Run("ScanErrorIsInternal", func(t *testing.T) {
		s, corrupt := open(t)
		ctx := context.Background()
		require.NoError(t, s.Write(ctx, rec(domain.EnvScope(), "bad", 1, "x"), 0))
		corrupt(t)
		internal := func(op string, err error) {
			t.Helper()
			require.Error(t, err, op)
			assert.True(t, domain.HasCode(err, "internal"), "%s: %v", op, err)
			assert.False(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", op, err)
			assert.False(t, domain.IsRetryable(err), "%s: a programming error is never retried: %v", op, err)
		}
		_, err := s.Get(ctx, domain.EnvScope(), secrets.KindSecret, "bad")
		internal(OpGet, err)
		_, err = s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Kind: secrets.KindSecret})
		internal(OpList, err)
		require.NoError(t, s.Write(ctx, rec(domain.EnvScope(), "ok", 1, "y"), 0), "the store is up")
	})
}

// RunFaults runs the failure scenarios on a store that can be made to fail.
func RunFaults(t *testing.T, open func(t *testing.T) Faulty) {
	t.Run("UnavailableThenBack", func(t *testing.T) { unavailableThenBack(t, open(t)) })
	t.Run("FailNextEveryMethod", func(t *testing.T) { failNextEveryMethod(t, open(t)) })
}

func unavailableThenBack(t *testing.T, s Faulty) {
	ctx := context.Background()
	require.NoError(t, s.Write(ctx, rec(domain.EnvScope(), "a", 1, "x"), 0))
	s.Unavailable(true)
	unavailable := func(err error) {
		t.Helper()
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
		assert.True(t, domain.IsRetryable(err))
	}
	_, err := s.Get(ctx, domain.EnvScope(), secrets.KindSecret, "a")
	unavailable(err)
	unavailable(s.Write(ctx, rec(domain.EnvScope(), "b", 1, ""), 0))
	_, err = s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Kind: secrets.KindSecret})
	unavailable(err)
	_, err = s.Delete(ctx, domain.EnvScope(), secrets.KindSecret, "a")
	unavailable(err)
	_, err = s.DeleteUnder(ctx, domain.EnvScope())
	unavailable(err)
	s.Unavailable(false)
	all, err := s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.Equal(t, []string{"env/a"}, names(all), "back up, it has what it had")
}

func failNextEveryMethod(t *testing.T, s Faulty) {
	ctx := context.Background()
	require.NoError(t, s.Write(ctx, rec(domain.EnvScope(), "a", 1, "x"), 0))
	calls := map[string]func() error{
		OpGet: func() error { _, err := s.Get(ctx, domain.EnvScope(), secrets.KindSecret, "a"); return err },
		OpList: func() error {
			_, err := s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Kind: secrets.KindSecret})
			return err
		},
		OpWrite:       func() error { return s.Write(ctx, rec(domain.EnvScope(), "b", 1, ""), 0) },
		OpDelete:      func() error { _, err := s.Delete(ctx, domain.EnvScope(), secrets.KindSecret, "zz"); return err },
		OpDeleteUnder: func() error { _, err := s.DeleteUnder(ctx, domain.AppScope("none")); return err },
	}
	for op, call := range calls {
		s.FailNext(op, nil)
		err := call()
		assert.Truef(t, domain.HasCode(err, domain.CodeUnavailable), "%s fails once: %v", op, err)
		assert.NoErrorf(t, call(), "%s works after", op)
	}
	_, err := s.Get(ctx, domain.EnvScope(), secrets.KindSecret, "b")
	require.NoError(t, err, "the write that failed applied nothing; the next one did")
}

// An instant with a sub-microsecond part is read back to the microsecond,
// the finest time Postgres keeps, by every store (a loss of resolution
// shows as a store that returns the nanoseconds, or a different microsecond
// than the others). The part is below half a microsecond, so cutting and
// rounding agree.
func instantsReadBackToTheMicrosecond(t *testing.T, s secrets.Store) {
	ctx := context.Background()
	fine := T0().Add(1234*time.Microsecond + 400*time.Nanosecond)
	cut := T0().Add(1234 * time.Microsecond)
	r := rec(domain.AppScope("support"), "fine", 1, "sealed")
	r.CreatedAt = fine
	r.RotatedAt = fine.Add(time.Second)
	r.Previous = &secrets.Prior{Envelope: r.Envelope, Version: 1, Until: fine.Add(time.Minute)}
	require.NoError(t, s.Write(ctx, r, 0))
	got, err := s.Get(ctx, r.Scope, secrets.KindSecret, "fine")
	require.NoError(t, err)
	assert.Equal(t, cut, got.CreatedAt, "created_at")
	assert.Equal(t, cut.Add(time.Second), got.RotatedAt, "rotated_at")
	require.NotNil(t, got.Previous)
	assert.Equal(t, cut.Add(time.Minute), got.Previous.Until, "previous.until")
	listed, err := s.List(ctx, secrets.Filter{Scope: r.Scope, Kind: secrets.KindSecret})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, cut, listed[0].CreatedAt, "created_at in a listing")
}
