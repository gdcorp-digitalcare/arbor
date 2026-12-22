//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
)

// The store's account of its tables' upkeep (docs/read-write.md §4.6),
// each on a database of its own: the tables with autovacuum disabled by
// storage parameter and those grown past a page and never analyzed, the
// server's settings, a role that cannot resolve the schema, and a call
// that cannot be carried.

func maintenanceStore(t *testing.T, pool *pgxpool.Pool) *postgres.CoordinationStore {
	t.Helper()
	s, err := postgres.NewCoordinationStore(context.Background(), pool)
	require.NoError(t, err)
	return s
}

func readMaintenance(t *testing.T, s *postgres.CoordinationStore) postgres.Maintenance {
	t.Helper()
	m, err := s.Maintenance(context.Background())
	require.NoError(t, err)
	return m
}

// A freshly migrated database has nothing to say: autovacuum on, its
// statistics collected, no table disabled or grown. A table grown past a
// page with autovacuum disabled on it and never analyzed is in both lists
// (and another disabled one, empty, in the first alone, sorted); a table
// of one page is in none; ANALYZE takes the grown one out of the
// never-analyzed list and RESET (autovacuum_enabled) out of the other.
//
// A table's size is read from the disk (pg_relation_size), not from
// pg_class.relpages, which only VACUUM, ANALYZE and CREATE INDEX set: the
// grown table here is never vacuumed, its relpages still 0, and it is in
// the never-analyzed list all the same.
func TestMaintenance_TheSchemasTables(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s := maintenanceStore(t, pool)

	m := readMaintenance(t, s)
	assert.Equal(t, postgres.Maintenance{Autovacuum: true, TrackCounts: true, Schema: "public"}, m, "a fresh database")

	_, err := pool.Exec(ctx, `
		CREATE TABLE maint_grown (id int, pad text) WITH (autovacuum_enabled = off);
		INSERT INTO maint_grown SELECT g, repeat('x', 200) FROM generate_series(1, 2000) g;
		CREATE TABLE maint_also (id int) WITH (autovacuum_enabled = false);
		CREATE TABLE maint_tiny (id int);
		INSERT INTO maint_tiny VALUES (1);`)
	require.NoError(t, err)
	type size struct{ relpages, blocks int64 }
	sizes := map[string]size{}
	rows, err := pool.Query(ctx, `SELECT relname::text, relpages, pg_relation_size(oid) / current_setting('block_size')::int
		FROM pg_class WHERE relname IN ('maint_grown', 'maint_tiny')`)
	require.NoError(t, err)
	for rows.Next() {
		var name string
		var sz size
		require.NoError(t, rows.Scan(&name, &sz.relpages, &sz.blocks))
		sizes[name] = sz
	}
	require.NoError(t, rows.Err())
	require.Equal(t, size{relpages: 0, blocks: sizes["maint_grown"].blocks}, sizes["maint_grown"], "never vacuumed: no relpages")
	require.Greater(t, sizes["maint_grown"].blocks, int64(1), "the grown table is past a block on disk")
	require.Equal(t, int64(1), sizes["maint_tiny"].blocks, "the tiny table is one block")

	m = readMaintenance(t, s)
	assert.Equal(t, []string{"maint_also", "maint_grown"}, m.Disabled, "disabled by storage parameter, sorted")
	assert.Equal(t, []string{"maint_grown"}, m.NeverAnalyzed, "grown past a page and never analyzed; the tiny table is not")
	assert.Empty(t, m.DisabledUnknown)
	assert.Empty(t, m.NeverAnalyzedUnknown)

	_, err = pool.Exec(ctx, `ANALYZE maint_grown`)
	require.NoError(t, err)
	m = readMaintenance(t, s)
	assert.Empty(t, m.NeverAnalyzed, "analyzed")
	assert.Equal(t, []string{"maint_also", "maint_grown"}, m.Disabled)

	_, err = pool.Exec(ctx, `ALTER TABLE maint_grown RESET (autovacuum_enabled)`)
	require.NoError(t, err)
	m = readMaintenance(t, s)
	assert.Equal(t, []string{"maint_also"}, m.Disabled, "reset")
}

// The server's autovacuum is read as on by default, and as off from a
// server reconfigured with it off (ALTER SYSTEM and a reload; the server
// is the package's, so the setting is put back, and read back as on,
// before the test ends). The reload reaches a backend asynchronously, so
// the read is repeated until it shows.
func TestMaintenance_TheServersAutovacuum(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s := maintenanceStore(t, pool)
	require.True(t, readMaintenance(t, s).Autovacuum, "on by default")

	admin, err := pgx.Connect(ctx, adminURL)
	require.NoError(t, err)
	defer admin.Close(ctx)
	set := func(stmt string) {
		_, err := admin.Exec(ctx, stmt)
		require.NoError(t, err, stmt)
		_, err = admin.Exec(ctx, `SELECT pg_reload_conf()`)
		require.NoError(t, err)
	}
	set(`ALTER SYSTEM SET autovacuum = off`)
	restored := false
	defer func() {
		if !restored {
			set(`ALTER SYSTEM RESET autovacuum`)
		}
	}()
	require.Eventually(t, func() bool {
		m := readMaintenance(t, s)
		return !m.Autovacuum && m.AutovacuumUnknown == ""
	}, 20*time.Second, 10*time.Millisecond, "read as off")

	set(`ALTER SYSTEM RESET autovacuum`)
	restored = true
	require.Eventually(t, func() bool { return readMaintenance(t, s).Autovacuum }, 20*time.Second, 10*time.Millisecond, "on again")
}

// A database whose sessions collect no statistics (track_counts off) is
// read as such, and records no analyze, so its never-analyzed list is not
// answered: unknown with the reason, never every table "never analyzed".
func TestMaintenance_NoStatisticsCollected(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	_, err := pool.Exec(ctx, `
		CREATE TABLE maint_grown (id int, pad text) WITH (autovacuum_enabled = off);
		INSERT INTO maint_grown SELECT g, repeat('x', 200) FROM generate_series(1, 2000) g;`)
	require.NoError(t, err)
	var db string
	require.NoError(t, pool.QueryRow(ctx, `SELECT current_database()`).Scan(&db))
	_, err = pool.Exec(ctx, fmt.Sprintf(`ALTER DATABASE %s SET track_counts = off`, pgx.Identifier{db}.Sanitize()))
	require.NoError(t, err)

	off, err := pgxpool.NewWithConfig(ctx, pool.Config().Copy())
	require.NoError(t, err)
	defer off.Close()
	m := readMaintenance(t, maintenanceStore(t, off))
	assert.True(t, m.Autovacuum)
	assert.False(t, m.TrackCounts, "read as off")
	assert.Empty(t, m.TrackCountsUnknown)
	assert.Nil(t, m.NeverAnalyzed, "not answered")
	assert.Contains(t, m.NeverAnalyzedUnknown, "track_counts")
	assert.Equal(t, []string{"maint_grown"}, m.Disabled, "the storage parameters are still read")
}

// A role that owns nothing and holds no right but what PUBLIC has (CONNECT
// on the database, USAGE on public) reads everything the owner reads:
// the settings, every table's storage parameters, pages and analyze times
// (Postgres hides none of pg_stat_user_tables' values by owner; that is
// pg_stat_activity's rule, not the tables'). Without USAGE on the schema
// it resolves none (current_schema() is null): the tables are unknown,
// with the reason, never an empty "nothing disabled"; the settings are
// still read.
func TestMaintenance_ARoleWithNoRights(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	_, err := pool.Exec(ctx, `
		CREATE TABLE maint_grown (id int, pad text) WITH (autovacuum_enabled = off);
		INSERT INTO maint_grown SELECT g, repeat('x', 200) FROM generate_series(1, 2000) g;`)
	require.NoError(t, err)
	owner := readMaintenance(t, maintenanceStore(t, pool))
	require.Equal(t, []string{"maint_grown"}, owner.Disabled)
	require.Equal(t, []string{"maint_grown"}, owner.NeverAnalyzed)

	var db string
	require.NoError(t, pool.QueryRow(ctx, `SELECT current_database()`).Scan(&db))
	role := "nobody_" + db
	_, err = pool.Exec(ctx, fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD 'nobody'`, pgx.Identifier{role}.Sanitize()))
	require.NoError(t, err)
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP ROLE `+pgx.Identifier{role}.Sanitize()); err != nil {
			t.Logf("drop role %s: %v", role, err)
		}
	})
	asNobody := func() *postgres.CoordinationStore {
		cfg := pool.Config().Copy()
		cfg.ConnConfig.User, cfg.ConnConfig.Password = role, "nobody"
		p, err := pgxpool.NewWithConfig(ctx, cfg)
		require.NoError(t, err)
		t.Cleanup(p.Close)
		return maintenanceStore(t, p)
	}
	var super bool
	nobody := asNobody()
	require.NoError(t, pool.QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = $1`, role).Scan(&super))
	require.False(t, super)
	assert.Equal(t, owner, readMaintenance(t, nobody), "PUBLIC's rights read everything the owner reads")

	_, err = pool.Exec(ctx, `REVOKE ALL ON SCHEMA public FROM PUBLIC`)
	require.NoError(t, err)
	m := readMaintenance(t, asNobody())
	assert.True(t, m.Autovacuum)
	assert.Empty(t, m.AutovacuumUnknown, "any role reads the setting")
	assert.True(t, m.TrackCounts)
	assert.Empty(t, m.TrackCountsUnknown)
	assert.Empty(t, m.Schema)
	assert.Nil(t, m.Disabled, "not answered")
	assert.Nil(t, m.NeverAnalyzed, "not answered")
	assert.Contains(t, m.DisabledUnknown, "USAGE")
	assert.Contains(t, m.NeverAnalyzedUnknown, "USAGE")
}

// A call that cannot be carried (its pool closed) is unavailable, as every
// store call's failure is (storeerr).
func TestMaintenance_AClosedPoolIsUnavailable(t *testing.T) {
	pool := newPool(t)
	s := maintenanceStore(t, pool)
	pool.Close()
	_, err := s.Maintenance(context.Background())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err), "%v", err)
}

// The size is read with pg_relation_size, which opens each table under
// ACCESS SHARE: a table a transaction is writing to (ROW EXCLUSIVE, rows
// not committed) is read at once, its uncommitted growth counted, but a
// table another transaction holds under ACCESS EXCLUSIVE (an ALTER TABLE,
// a TRUNCATE) makes the read wait for its lock (pg_stat_activity: wait
// event Lock, relation) until the holder ends. The read's context bounds
// the wait (the root's ten seconds): done while it waits, the read is
// unavailable, and the lock's holder is not disturbed.
func TestMaintenance_TheSizeReadBesideLocks(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	_, err := pool.Exec(ctx, `
		CREATE TABLE maint_grown (id int, pad text) WITH (autovacuum_enabled = off);
		INSERT INTO maint_grown SELECT g, repeat('x', 200) FROM generate_series(1, 2000) g;`)
	require.NoError(t, err)
	s := maintenanceStore(t, pool)

	// a hang guard: a read that waited where it must not would fail here
	// rather than hang the package
	read := func(ctx context.Context) <-chan error {
		done := make(chan error, 1)
		go func() {
			m, err := s.Maintenance(ctx)
			if err == nil && len(m.NeverAnalyzed) != 1 {
				err = fmt.Errorf("never analyzed: %v", m.NeverAnalyzed)
			}
			done <- err
		}()
		return done
	}
	awaitRead := func(done <-chan error) error {
		select {
		case err := <-done:
			return err
		case <-time.After(20 * time.Second):
			t.Fatal("the read did not return")
			return nil
		}
	}

	writer, err := pool.Begin(ctx)
	require.NoError(t, err)
	_, err = writer.Exec(ctx, `INSERT INTO maint_grown SELECT g, 'y' FROM generate_series(1, 5000) g`)
	require.NoError(t, err)
	require.NoError(t, awaitRead(read(ctx)), "read at once beside an open writer")
	require.NoError(t, writer.Rollback(ctx))

	holder, err := pool.Begin(ctx)
	require.NoError(t, err)
	_, err = holder.Exec(ctx, `LOCK TABLE maint_grown IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)
	waiting := func() bool {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND state = 'active' AND wait_event_type = 'Lock' AND wait_event = 'relation'
			  AND query LIKE '%current_setting(''autovacuum''%' AND pid <> pg_backend_pid()`).Scan(&n))
		return n == 1
	}

	bounded, cancel := context.WithCancel(ctx)
	done := read(bounded)
	require.Eventually(t, waiting, 20*time.Second, 5*time.Millisecond, "the read waits for the table's lock")
	cancel()
	err = awaitRead(done)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "a read whose context is done while it waits: %v", err)

	done = read(ctx)
	require.Eventually(t, waiting, 20*time.Second, 5*time.Millisecond, "waits again")
	_, err = holder.Exec(ctx, `SELECT 1`)
	require.NoError(t, err, "the lock's holder is not disturbed")
	require.NoError(t, holder.Rollback(ctx))
	require.NoError(t, awaitRead(done), "read once the lock is released")
}
