//go:build measure

package load_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/usecase"
)

// K-16: the time of view/sessions (usecase.AppViews.Sessions) on an app of
// N = 1,000, 10,000 and 100,000 sessions, on SQLite and on Postgres. The
// source calls only what main has, so it compiles and runs the same against
// main (the view scans at most 1,000 sessions and filters in Go) and
// against the K-16 branches (the view reads the store's filters and its
// tally); the served shapes differ, and the probe records only len(Rows) and
// Total.
//
// The seed is the store's own create call (CreateSession), one session at a
// time, then one set-based UPDATE per app and range for what that call does
// not write (Postgres: the outcome and the archive record; SQLite: the
// archive record), so the rows are the ones a listing reads.
//
//   - The measured app "care" has N sessions, beside "other" of the same N.
//   - Of each app's sessions, 80% are closed (one closed root) or archived
//     (no rows of its own, as an archive leaves them), their outcomes
//     succeeded, failed, cancelled and none by turns; the other 20% are live
//     with three agents each, in four equal kinds: a parked root; an agent
//     holding a call (a projection with held); an agent on a live lease
//     (a turn open); idle.
//   - created_at is spread over 60 days before the injected clock by a hash
//     of the session's number, so any prefix of the seed is uniform over the
//     window. Three revisions, two ingress labels (LabelIngress), a name
//     label per session ("n-000123"), no partition.
//
// Modes (MEASURE_K16_MODES, default fresh,kept):
//
//   - fresh: a database of its own for each N, seeded, ANALYZEd (as an
//     autoanalyze would have), read on a connection opened after that;
//   - kept: one database and one connection (a pool of one, lifetime 24 h),
//     seeded at the first size, ANALYZEd there and nowhere else, read; then
//     grown to each next size on that connection and read again. Autovacuum
//     is off on every table in both.
//
// SQLite has one store file per N. Each read is 3 warm-up calls then 20
// timed (MEASURE_K16_WARMUP, MEASURE_K16_REPS), each timed alone; p50 and
// max are of those. On Postgres, after a read's timed calls, one more call
// runs under auto_explain (ANALYZE, BUFFERS, nested statements) and its
// distinct statements, each with its call count, are logged. It asserts
// nothing about the values.
//
// MEASURE_K16_SIZES picks the sizes (default 1000,10000,100000);
// MEASURE_K16_JSON is the path the results are written to as JSON;
// MEASURE_K16_EXPLAIN=0 leaves the plans out.
//
//	MEASURE_K16_SIZES=1000,10000 MEASURE_K16_JSON=/path/k16-pg.json \
//	  go test -tags 'integration measure' -run '^TestMeasureK16SessionsView$' -count=1 -v -timeout 240m ./tests/load/
//	MEASURE_K16_SIZES=1000,10000 MEASURE_K16_JSON=/path/k16-sqlite.json \
//	  go test -tags 'integration measure' -run '^TestMeasureK16SessionsViewSQLite$' -count=1 -v -timeout 240m ./tests/load/
func TestMeasureK16SessionsView(t *testing.T) {
	sizes := k16Sizes(t)
	modes := strings.Split(envOr("MEASURE_K16_MODES", "fresh,kept"), ",")
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var results []k16Result
	for _, mode := range modes {
		switch strings.TrimSpace(mode) {
		case "fresh":
			for _, n := range sizes {
				t.Run(fmt.Sprintf("fresh/n=%d", n), func(t *testing.T) {
					ctx := context.Background()
					pool := integtest.NewPool(t, url)
					autovacuumOffEverywhere(t, pool)
					seed, err := postgres.NewCoordinationStore(ctx, pool)
					require.NoError(t, err)
					k16SeedBoth(t, seed, k16PGFinish{pool}, 0, n, 4)
					// MEASURE_K16_VACUUM=1: VACUUM ANALYZE, the visibility map set as
					// autovacuum's insert threshold would leave it, so an index-only
					// scan reads no heap; else ANALYZE alone, as the figures before
					analyze := `ANALYZE`
					if os.Getenv("MEASURE_K16_VACUUM") == "1" {
						analyze = `VACUUM ANALYZE`
					}
					_, err = pool.Exec(ctx, analyze)
					require.NoError(t, err)
					h := newHeldStore(t, pool)
					results = append(results, k16Measure(t, h.s, h.explain, "postgres", "fresh", n)...)
				})
			}
		case "kept":
			t.Run("kept", func(t *testing.T) {
				ctx := context.Background()
				pool := integtest.NewPool(t, url)
				autovacuumOffEverywhere(t, pool)
				seed, err := postgres.NewCoordinationStore(ctx, pool)
				require.NoError(t, err)
				done := 0
				var h *heldStore
				for _, n := range sizes {
					k16SeedBoth(t, seed, k16PGFinish{pool}, done, n, 4)
					done = n
					if h == nil {
						_, err = pool.Exec(ctx, `ANALYZE`) // once, at the first size
						require.NoError(t, err)
						h = newHeldStore(t, pool)
						require.NotZero(t, h.pid(t))
					}
					results = append(results, k16Measure(t, h.s, h.explain, "postgres", "kept", n)...)
				}
			})
		default:
			t.Fatalf("no mode %q", mode)
		}
	}
	k16Report(t, results)
}

func TestMeasureK16SessionsViewSQLite(t *testing.T) {
	var results []k16Result
	for _, n := range k16Sizes(t) {
		t.Run(fmt.Sprintf("n=%d", n), func(t *testing.T) {
			s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
			t.Cleanup(func() { _ = s.Close() })
			k16SeedBoth(t, s, k16SQLiteFinish{s.DB()}, 0, n, 1)
			results = append(results, k16Measure(t, s, nil, "sqlite", "file", n)...)
		})
	}
	k16Report(t, results)
}

// k16LivePct is the share of the seeded sessions that are live, in percent
// (MEASURE_K16_LIVE_PCT, default 20; 5 is the other mix the probe is asked
// for), read once by k16Sizes.
var k16LivePct = 20

func k16Sizes(t *testing.T) []int {
	if k16LivePct = measureEnv(t, "MEASURE_K16_LIVE_PCT", 20); k16LivePct < 1 || k16LivePct > 99 {
		t.Fatalf("MEASURE_K16_LIVE_PCT %d: want 1 to 99", k16LivePct)
	}
	sizes := measureInts(t, "MEASURE_K16_SIZES", []int{1000, 10000, 100000})
	sort.Ints(sizes)
	return sizes
}

// ---- the seed ---------------------------------------------------------------

// k16Now is the injected clock's instant; the sessions are spread over the
// 60 days before it.
var k16Now = time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

const k16Window = 60 * 24 * time.Hour

// k16Finish runs the set-based UPDATE for sessions [from, to) of an app
// (their external ids x<i>) that the create call did not write.
type k16Finish interface {
	finish(ctx context.Context, app string, from, to int) error
}

type k16PGFinish struct{ pool *pgxpool.Pool }

type k16SQLiteFinish struct{ db *sql.DB }

func k16SeedBoth(t *testing.T, s domain.CoordinationStore, fin k16Finish, from, to, workers int) {
	t.Helper()
	for _, app := range []struct{ name, prefix string }{{"care", "c"}, {"other", "o"}} {
		k16SeedApp(t, s, fin, app.name, app.prefix, from, to, workers)
	}
}

func k16SeedApp(t *testing.T, s domain.CoordinationStore, fin k16Finish, app, prefix string, from, to, workers int) {
	t.Helper()
	ctx := context.Background()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	next := from
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				i := next
				next++
				failed := first != nil
				mu.Unlock()
				if i >= to || failed {
					return
				}
				ses, roots := k16Session(app, prefix, i)
				if err := s.CreateSession(ctx, ses, roots, nil, nil); err != nil {
					mu.Lock()
					if first == nil {
						first = fmt.Errorf("session %s: %w", ses.ID, err)
					}
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	require.NoError(t, first)
	require.NoError(t, fin.finish(ctx, app, from, to))
}

// k16Session is the i-th session of an app and its roots. The kind of a
// session is i mod 20 (at the default 20% live; MEASURE_K16_LIVE_PCT p other
// than 20 reads i mod 100 instead: below p live, 16-19 by turn, the rest
// ended, 0-15 by turn, so the mixes stay proportional): 0-15 end (4-7 and 12-15 archived; the outcome by i
// mod 4: succeeded, failed, cancelled, none), 16 a parked root, 17 a held
// call, 18 a live lease, 19 idle.
func k16Session(app, prefix string, i int) (domain.Session, []domain.Agent) {
	id := fmt.Sprintf("%s%07d", prefix, i)
	frac := float64(uint32(i)*2654435761) / float64(1<<32)
	created := k16Now.Add(-k16Window).Add(time.Duration(frac * float64(k16Window))).Truncate(time.Second)
	ses := domain.Session{
		ID: id, ExternalID: fmt.Sprintf("x%d", i), Status: domain.SessionRunning, CreatedAt: created,
		Definition: domain.Definition{App: app, Release: "1.0.0", Revision: i%3 + 1, Build: "b1"},
		Labels: map[string]string{
			domain.LabelIngress: []string{"web", "api"}[i%2],
			usecase.LabelName:   fmt.Sprintf("n-%06d", i),
		},
	}
	agent := func(n int, parent string) domain.Agent {
		return domain.Agent{ID: fmt.Sprintf("%s-a%d", id, n), SessionID: id, ParentID: parent, DefinitionURN: "k16:root:1.0.0", Status: domain.AgentRunning,
			State: []byte(`{}`), MaxLifetimeAt: created.Add(30 * 24 * time.Hour), CreatedAt: created}
	}
	kind := i % 20
	if k16LivePct != 20 {
		if m := i % 100; m < k16LivePct {
			kind = 16 + m%4
		} else {
			kind = (m - k16LivePct) % 16
		}
	}
	if kind < 16 {
		closed := created.Add(time.Hour)
		ses.ClosedAt = &closed
		switch i % 4 {
		case 0:
			ses.Outcome = &domain.Outcome{Status: domain.OutcomeSucceeded, EndReason: "resolved"}
		case 1:
			ses.Outcome = &domain.Outcome{Status: domain.OutcomeFailed, EndReason: "crashed"}
		case 2:
			ses.Outcome = &domain.Outcome{Status: domain.OutcomeCancelled, EndReason: "terminated"}
		}
		if (kind/4)%2 == 1 {
			ses.Status = domain.SessionArchived // an archive leaves no rows of its own
			return ses, nil
		}
		ses.Status = domain.SessionClosed
		root := agent(0, "")
		root.Status, root.ClosedAt = domain.AgentClosed, &closed
		ses.EntryAgent = root.ID
		return ses, []domain.Agent{root}
	}
	root, a1, a2 := agent(0, ""), agent(1, ""), agent(2, "")
	a1.ParentID, a2.ParentID = root.ID, root.ID
	ses.EntryAgent = root.ID
	switch kind {
	case 16:
		root.Status = domain.AgentParked
		at := created.Add(time.Minute)
		root.LastTurnAt = &at
	case 17:
		proj, _ := json.Marshal(domain.AgentProjection{Held: []domain.HeldCall{{CallID: "call-" + id, Tool: "approve", Reason: domain.HoldApproval, RequestedAt: created}}})
		a1.Projection = proj
	case 18:
		exp, at := k16Now.Add(time.Hour), k16Now
		a2.LeaseHolder, a2.LeaseExpiresAt, a2.LastTurnAt, a2.Epoch = "k16-node", &exp, &at, 1
	}
	return ses, []domain.Agent{root, a1, a2}
}

// ---- what the create call leaves out ------------------------------------------

// finish (Postgres) writes the outcome, which create_session does not take,
// and the archive record of the archived ones.
func (p k16PGFinish) finish(ctx context.Context, app string, from, to int) error {
	num := `substr(external_id, 2)::int`
	if _, err := p.pool.Exec(ctx, `UPDATE session SET outcome = CASE `+num+` % 4
			WHEN 0 THEN '{"status":"succeeded","end_reason":"resolved"}'::jsonb
			WHEN 1 THEN '{"status":"failed","end_reason":"crashed"}'::jsonb
			WHEN 2 THEN '{"status":"cancelled","end_reason":"terminated"}'::jsonb END
		WHERE app = $1 AND status IN ('closed', 'archived') AND `+num+` >= $2 AND `+num+` < $3`, app, from, to); err != nil {
		return err
	}
	_, err := p.pool.Exec(ctx, `UPDATE session SET archived_at = created_at + interval '1 day',
			archive = jsonb_build_object('ref', 'k16/' || id, 'size', 1024, 'head', 9, 'at', created_at + interval '1 day', 'outcome', outcome)
		WHERE app = $1 AND status = 'archived' AND `+num+` >= $2 AND `+num+` < $3`, app, from, to)
	return err
}

// finish (SQLite) writes the archive record; the create call wrote the
// outcome.
func (s k16SQLiteFinish) finish(ctx context.Context, app string, from, to int) error {
	const day = int64(24 * time.Hour)
	_, err := s.db.ExecContext(ctx, `UPDATE session SET archived_at = created_at + ?1,
			archive = json_object('ref', 'k16/' || id, 'size', 1024, 'head', 9,
				'at', strftime('%Y-%m-%dT%H:%M:%SZ', (created_at + ?1) / 1000000000, 'unixepoch'), 'outcome', json(outcome))
		WHERE app = ?2 AND status = 'archived' AND CAST(substr(external_id, 2) AS INTEGER) >= ?3 AND CAST(substr(external_id, 2) AS INTEGER) < ?4`,
		day, app, from, to)
	return err
}

// ---- the reads ------------------------------------------------------------------

type k16Result struct {
	Store string  `json:"store"`
	Mode  string  `json:"mode"`
	N     int     `json:"n"`
	Read  string  `json:"read"`
	P50ms float64 `json:"p50_ms"`
	Maxms float64 `json:"max_ms"`
	Rows  int     `json:"rows"`
	Total int     `json:"total"`
	Plans string  `json:"plans,omitempty"`
	Calls int     `json:"calls"`
}

type k16Read struct {
	name string
	q    usecase.AppSessionsQuery
}

// k16Measure times the six reads of the view on "care" in the store as it
// is. explain, when not nil, is the held connection's auto_explain.
func k16Measure(t *testing.T, s domain.CoordinationStore, explain func(*testing.T, func()) []string, store, mode string, n int) []k16Result {
	t.Helper()
	ctx := context.Background()
	views := usecase.AppViews{
		Env: usecase.EnvViews{
			Clock: k16Clock{k16Now},
			Apps: func(context.Context) ([]usecase.AppSummary, error) {
				return []usecase.AppSummary{{App: "care", LatestRevision: 3, LatestVersion: "1.0.0"}}, nil
			},
		},
		Coord: s,
	}
	sessions := func(q usecase.AppSessionsQuery) usecase.AppSessionsView {
		v, err := views.Sessions(ctx, "care", q)
		require.NoError(t, err)
		return v
	}
	// page 3: after the last row of page 2, as the pages hand it on
	p1 := sessions(usecase.AppSessionsQuery{Limit: 50})
	require.NotEmpty(t, p1.Rows)
	p2 := sessions(usecase.AppSessionsQuery{Limit: 50, After: p1.Rows[len(p1.Rows)-1].ID})
	after := ""
	if len(p2.Rows) > 0 {
		after = p2.Rows[len(p2.Rows)-1].ID
	}
	reads := []k16Read{
		{"default", usecase.AppSessionsQuery{}},
		{"states=waiting", usecase.AppSessionsQuery{States: []string{"waiting"}}},
		{"outcome=failed", usecase.AppSessionsQuery{Outcome: "failed"}},
		{"text=n-0001", usecase.AppSessionsQuery{Text: "n-0001"}},
		{"page 3", usecase.AppSessionsQuery{Limit: 50, After: after}},
		{"opened within 24h", usecase.AppSessionsQuery{OpenedWithin: 24 * time.Hour}},
	}
	warmup, reps := measureEnv(t, "MEASURE_K16_WARMUP", 3), measureEnv(t, "MEASURE_K16_REPS", 20)
	var out []k16Result
	for _, r := range reads {
		var v usecase.AppSessionsView
		for range warmup {
			v = sessions(r.q)
		}
		ds := make([]time.Duration, 0, reps)
		for range reps {
			began := time.Now()
			v = sessions(r.q)
			ds = append(ds, time.Since(began))
		}
		slices.Sort(ds)
		res := k16Result{Store: store, Mode: mode, N: n, Read: r.name, Rows: len(v.Rows), Total: v.Total, Calls: warmup + reps}
		if len(ds) > 0 {
			res.P50ms = k16ms(ds[len(ds)/2])
			if len(ds)%2 == 0 {
				res.P50ms = (k16ms(ds[len(ds)/2-1]) + k16ms(ds[len(ds)/2])) / 2
			}
			res.Maxms = k16ms(ds[len(ds)-1])
		}
		if explain != nil && envOr("MEASURE_K16_EXPLAIN", "1") != "0" {
			res.Plans = k16Plans(explain(t, func() { sessions(r.q) }))
			t.Logf("MEASURE k16 live=%d%% %s %s n=%d %q plans (distinct statements, one call):\n%s", k16LivePct, store, mode, n, r.name, res.Plans)
		}
		t.Logf("MEASURE k16 live=%d%% %s %s n=%d %-18s p50 %.2f ms max %.2f ms rows %d total %d", k16LivePct, store, mode, n, r.name, res.P50ms, res.Maxms, res.Rows, res.Total)
		out = append(out, res)
	}
	return out
}

func k16ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

type k16Clock struct{ t time.Time }

func (c k16Clock) Now() time.Time { return c.t }

// k16Plans is auto_explain's plans of one call, one per distinct statement
// (its first), each with how many times the call ran it.
func k16Plans(plans []string) string {
	type entry struct {
		plan  string
		count int
	}
	seen := map[string]*entry{}
	var order []string
	for _, p := range plans {
		// a statement by its whole text, before its parameters: two
		// statements that share a first 50 characters (the tally's live and
		// ended passes) are two entries
		key := statementName(p)
		if i := strings.Index(p, "Query Text:"); i >= 0 {
			q := p[i:]
			if j := strings.Index(q, "Query Parameters:"); j >= 0 {
				q = q[:j]
			}
			key = fmt.Sprintf("%s #%x", key, sha256.Sum256([]byte(q)))[:len(key)+8]
		}
		if e, ok := seen[key]; ok {
			e.count++
			continue
		}
		seen[key] = &entry{plan: p, count: 1}
		order = append(order, key)
	}
	var b strings.Builder
	for _, k := range order {
		fmt.Fprintf(&b, "--- %d x %s\n%s\n", seen[k].count, k, seen[k].plan)
	}
	return b.String()
}

// k16Report logs the table and writes MEASURE_K16_JSON.
func k16Report(t *testing.T, rs []k16Result) {
	t.Helper()
	var b strings.Builder
	b.WriteString("| Store | Mode | N | Read | p50 ms | max ms | Rows | Total |\n|---|---|---|---|---|---|---|---|\n")
	for _, r := range rs {
		fmt.Fprintf(&b, "| %s | %s | %d | %s | %.2f | %.2f | %d | %d |\n", r.Store, r.Mode, r.N, r.Read, r.P50ms, r.Maxms, r.Rows, r.Total)
	}
	t.Logf("MEASURE K-16 view/sessions (live share %d%%):\n%s", k16LivePct, b.String())
	if path := os.Getenv("MEASURE_K16_JSON"); path != "" {
		raw, err := json.MarshalIndent(rs, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0o644))
	}
}
