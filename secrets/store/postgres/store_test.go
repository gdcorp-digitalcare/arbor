//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/secrets/store/postgres"
	"github.com/loaapp/arbor/secrets/storetest"
	"github.com/loaapp/arbor/store/integtest"
)

var adminURL string

func TestMain(m *testing.M) {
	integtest.RunWithPostgres(m, func(url string) { adminURL = url })
}

func newPool(t *testing.T) *pgxpool.Pool { return integtest.NewPool(t, adminURL) }

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) secrets.Store {
		s, err := postgres.New(context.Background(), newPool(t))
		require.NoError(t, err)
		return s
	})
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(t *testing.T) (secrets.Store, func()) {
		pool := newPool(t)
		s, err := postgres.New(context.Background(), pool)
		require.NoError(t, err)
		return s, pool.Close
	})
}

func TestProgrammingError(t *testing.T) {
	storetest.RunProgrammingError(t, func(t *testing.T) (secrets.Store, func(t *testing.T)) {
		pool := newPool(t)
		s, err := postgres.New(context.Background(), pool)
		require.NoError(t, err)
		return s, func(t *testing.T) {
			// infinity is a timestamptz the store's Scan into time.Time refuses
			_, err := pool.Exec(context.Background(), `UPDATE secret_record SET created_at = 'infinity'`)
			require.NoError(t, err)
		}
	})
}

// A backend terminated under the pool (an administrator's shutdown, SQLSTATE
// 57P01) is the server going away: the call could not be carried, so it is
// unavailable and retryable (it was internal before storeerr).
func TestBackendTerminatedIsUnavailable(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	_, err = s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Kind: secrets.KindSecret})
	require.NoError(t, err)
	admin, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	require.NoError(t, err)
	defer admin.Close(ctx)
	_, err = admin.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`)
	require.NoError(t, err)

	_, err = s.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Kind: secrets.KindSecret})
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	assert.True(t, domain.IsRetryable(err), "%v", err)
}

func TestNew_Idempotent(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	require.NoError(t, s.Write(ctx, secrets.Record{Scope: domain.EnvScope(), Kind: secrets.KindSecret, Name: "a", Version: 1,
		Envelope: domain.Envelope{KeyID: "identity", Data: []byte("x")}, CreatedAt: storetest.T0()}, 0))
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = postgres.New(ctx, pool)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err, "migrating an already migrated database, concurrently")
	}
	got, err := s.Get(ctx, domain.EnvScope(), secrets.KindSecret, "a")
	require.NoError(t, err, "and it keeps what is there")
	assert.Equal(t, 1, got.Version)
}

// The row carries its scope's kind, key and app, and the sealed value only.
func TestTheRowCarriesItsScope(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	require.NoError(t, s.Write(ctx, secrets.Record{Scope: domain.PartitionScope("support", "acme"), Kind: secrets.KindSecret, Name: "hook", Version: 1,
		Envelope: domain.Envelope{KeyID: "k", Data: []byte("sealed")}, CreatedAt: storetest.T0()}, 0))
	var app, kind, key string
	require.NoError(t, pool.QueryRow(ctx, `SELECT app, scope_kind, scope_key FROM secret_record`).Scan(&app, &kind, &key))
	assert.Equal(t, []string{"support", "partition", "acme"}, []string{app, kind, key})
}

// K-64: the secret plane's watch pings its own connection; a connection that
// went half-open (behind a proxy gone silent) closes the channel at the
// ping while the context is live, and one that hears survives the pings.

func pingedSecrets(t *testing.T) (*postgres.Store, *integtest.Proxy, *integtest.ManualPing, func(payload string)) {
	t.Helper()
	direct := newPool(t)
	proxy := integtest.NewProxy(t, direct)
	m := integtest.NewManualPing()
	s, err := postgres.New(context.Background(), proxy.Via(t, direct), postgres.WithListenerPing(m.Ping()))
	require.NoError(t, err)
	return s, proxy, m, func(payload string) {
		_, err := direct.Exec(context.Background(), `SELECT pg_notify('arbor_secret', $1)`, payload)
		require.NoError(t, err)
	}
}

func TestAWatchThatHearsSurvivesThePings(t *testing.T) {
	s, _, m, notify := pingedSecrets(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.Watch(ctx)
	require.NoError(t, err)
	for range 4 {
		m.Tick(t)
	}
	notify(`{"scope":"env","kind":"secret","name":"k"}`)
	select {
	case c, ok := <-ch:
		require.True(t, ok, "the watch closed")
		assert.Equal(t, "k", c.Name)
	case <-time.After(30 * time.Second):
		require.FailNow(t, "the watch heard nothing after four pings")
	}
}

func TestASilentWatchIsEndedByThePing(t *testing.T) {
	s, proxy, m, _ := pingedSecrets(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.Watch(ctx)
	require.NoError(t, err)
	proxy.Silence()
	m.Tick(t)
	select {
	case <-proxy.Swallowed():
	case <-time.After(30 * time.Second):
		require.FailNow(t, "the ping never went out")
	}
	m.Late()
	guard := time.After(30 * time.Second)
	for open := true; open; {
		select {
		case _, open = <-ch:
		case <-guard:
			require.FailNow(t, "the silent watch never closed")
		}
	}
	assert.NoError(t, ctx.Err(), "it closed under a live context")
}
