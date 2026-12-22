//go:build measure

package load_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// TestMeasurePostgresOutboxIndexUse is which of the outbox's indexes the
// Postgres store's reads use (docs/read-write.md §4.6, the sweeper's
// index, condition 3): every plan the store's statements are run with,
// nested statements of the procedures included, logged by auto_explain
// for every connection of the database (session_preload_libraries) into
// the embedded server's log, on a database seeded with the sweeper's old
// shape (closed sessions, unbound ones, live ones with rows not yet
// delivered) and 120 other sessions whose replies no stream carries; each
// read made eight times, so both the first calls' plans and the plan a
// connection keeps are logged. It prints, for every read, the outbox's
// access paths its plans hold, and counts every index of the outbox by
// name over the whole log.
//
//	go test -tags measure -run '^TestMeasurePostgresOutboxIndexUse$' -count=1 -v -timeout 30m ./tests/load/
func TestMeasurePostgresOutboxIndexUse(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "postgres.log")
	t.Setenv(integtest.PostgresLogEnv, logPath)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	base := integtest.NewPool(t, url)
	var dbname string
	require.NoError(t, base.QueryRow(ctx, `SELECT current_database()`).Scan(&dbname))
	for _, set := range []string{`session_preload_libraries = 'auto_explain'`, `auto_explain.log_min_duration = 0`,
		`auto_explain.log_nested_statements = on`, `auto_explain.log_format = 'text'`} {
		_, err := base.Exec(ctx, `ALTER DATABASE "`+dbname+`" SET `+set)
		require.NoError(t, err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, base.Config().Copy())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)

	db := seedSweepDB(t, s, 9000, "old-unbound")
	coordtest.SeedConversations(t, s, "other", 120, 3)
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	live, closed := fmt.Sprintf("w-s%d", sweepSessions-1), "w-s3"

	// mark marks a read's start in the log, so its plans are found
	mark := func(name string) {
		_, err := pool.Exec(ctx, `SELECT 'READ `+strings.ReplaceAll(name, "'", "")+`|' AS read_marker`)
		require.NoError(t, err)
	}
	reads := []struct {
		name string
		run  func() error
	}{
		{"the pump's read of a session (StreamQuery{Session, Limit: 500})", func() error {
			_, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: live, Limit: 500})
			return err
		}},
		{"the sweeper's read (StreamQuery{OlderThan, Limit: 500})", func() error {
			_, err := s.StreamBacklog(ctx, db.sweepQuery())
			return err
		}},
		{"outbound's Pending and the session's streams (StreamQuery{Session})", func() error {
			_, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: live})
			return err
		}},
		{"a tail's heal (StreamQuery{Session, Stream, After, Delivered, Limit})", func() error {
			_, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: live, Stream: live + "-root", After: 5, Delivered: true, Limit: 100})
			return err
		}},
		{"a wait's probe (StreamQuery{Session, Limit: 1})", func() error {
			_, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: live, Limit: 1})
			return err
		}},
		{"the outbox read (OutsideSince)", func() error {
			_, err := s.OutsideSince(ctx, live, 0, 0)
			return err
		}},
		{"the ledger read (LedgerSince)", func() error {
			_, err := s.LedgerSince(ctx, live, 0, 0)
			return err
		}},
		{"the snapshot (SessionSnapshot)", func() error {
			_, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{live}})
			return err
		}},
		{"the store's sweep (Sweep)", func() error {
			_, err := s.Sweep(ctx, db.now)
			return err
		}},
	}
	for _, r := range reads {
		mark(r.name)
		for range 8 {
			require.NoError(t, r.run(), r.name)
		}
	}
	// the marking of a row delivered, then the archive and the delete of a
	// closed session (the retention's work), once each
	backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: live})
	require.NoError(t, err)
	require.NotEmpty(t, backlog)
	mark("the pump's marking (MarkDelivered)")
	require.NoError(t, s.MarkDelivered(ctx, backlog[0].Binding, backlog[0].Pos, db.now))
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{closed}})
	require.NoError(t, err)
	mark("the archive (ArchiveSession)")
	require.NoError(t, s.ArchiveSession(ctx, closed, domain.SessionArchive{Ref: "art", Size: 1, Head: snap.Head, At: db.now}))
	mark("the delete (DeleteSession)")
	_, err = s.DeleteSession(ctx, closed)
	require.NoError(t, err)
	mark("end")
	pool.Close()
	base.Close()
	stop()

	raw, err := os.ReadFile(logPath)
	require.NoError(t, err)
	logText := string(raw)
	indexRe := regexp.MustCompile(`(?:Index Scan|Index Only Scan|Bitmap Index Scan)(?: Backward)? (?:using|on) (outbox_\w+)|Seq Scan on outbox_event`)
	whole := map[string]int{}
	for _, m := range indexRe.FindAllStringSubmatch(logText, -1) {
		k := m[1]
		if k == "" {
			k = "Seq Scan on outbox_event"
		}
		whole[k]++
	}
	parts := strings.Split(logText, "READ ")
	for _, p := range parts[1:] {
		name := p[:strings.Index(p, "|")]
		if name == "end" {
			continue
		}
		seen := map[string]int{}
		for _, m := range indexRe.FindAllStringSubmatch(p, -1) {
			k := m[1]
			if k == "" {
				k = "Seq Scan on outbox_event"
			}
			seen[k]++
		}
		var ks []string
		for k, n := range seen {
			ks = append(ks, fmt.Sprintf("%s ×%d", k, n))
		}
		sort.Strings(ks)
		t.Logf("MEASURE index use: %s: %s", name, strings.Join(ks, ", "))
	}
	var ks []string
	for k, n := range whole {
		ks = append(ks, fmt.Sprintf("%s ×%d", k, n))
	}
	sort.Strings(ks)
	t.Logf("MEASURE index use over the whole log (the seed included): %s", strings.Join(ks, ", "))
	t.Logf("plans logged: %d; outbox_unpumped_idx named %d times", strings.Count(logText, "Query Text:"), strings.Count(logText, "outbox_unpumped_idx"))
	if i := strings.Index(logText, "outbox_unpumped_idx"); i >= 0 {
		from := strings.LastIndex(logText[:i], "Query Text:")
		t.Logf("the first plan naming outbox_unpumped_idx:\n%s", logText[from:min(len(logText), i+400)])
	}
}
