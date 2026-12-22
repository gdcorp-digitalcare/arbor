//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/artifacts/store/postgres"
)

// seedScopes is a realistic table: in one app, scopes that sort before
// "session:" (agent:, partition:, the app's own) and after it (user:), many
// versions a scope, and an app that has no session scope at all.
func seedScopes(t *testing.T, s *postgres.Store) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	put := func(app, scope string, versions int) {
		for v := 0; v < versions; v++ {
			_, _, err := s.Put(ctx, artifacts.Version{ID: artifacts.ID{App: app, Scope: scope, Kind: "draft", Name: "plan"}, CreatedBy: "u", CreatedAt: at}, nil)
			require.NoError(t, err)
		}
	}
	for i := 0; i < 600; i++ {
		put("rpg", fmt.Sprintf("agent:a%04d", i), 1)
		put("rpg", fmt.Sprintf("partition:p%04d", i), 1)
		put("rpg", fmt.Sprintf("user:u%04d", i), 1)
		put("rpg", fmt.Sprintf("session:s%05d", i), 2)
		put("care", fmt.Sprintf("partition:p%04d", i), 1)
	}
	put("rpg", "app", 1)
	put("zed", "session:z1", 1)
}

// The sweep of the session scopes must be bounded to the session range as an
// index condition, whatever else the app keeps: a plan that scans the
// scopes before and after "session:" and removes them by a filter reads them
// all, unbounded by the budget. The plans are of statements with literals in
// place of the parameters (the plan the planner makes for those values; a
// prepared statement is planned per call until a generic plan costs no more).
func TestTheSessionSweepReadsOnlyTheSessionRange(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	seedScopes(t, s)
	_, err = pool.Exec(ctx, `ANALYZE artifacts_version`)
	require.NoError(t, err)

	explain := func(query string) string {
		rows, err := pool.Query(ctx, `EXPLAIN (ANALYZE, COSTS OFF) `+query)
		require.NoError(t, err)
		defer rows.Close()
		var plan []string
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			plan = append(plan, line)
		}
		return strings.Join(plan, "\n")
	}
	sweep := func(app, scope string) string {
		return strings.NewReplacer("$1", "'"+app+"'", "$2", "'"+scope+"'", "$3", "100").Replace(postgres.SessionScopesAfterQuery)
	}
	// ordered: the index delivers the rows in order. An app with no session
	// scope is estimated at no rows, and a bitmap scan of the same bounded
	// range, with a sort of nothing, is the planner's choice: still the range
	// as an index condition and nothing read to be removed.
	cases := []struct {
		name, query string
		ordered     bool
	}{
		{"app with no session scope", sweep("care", artifacts.SessionScopeFloor), false},
		{"the tail after the last session", sweep("rpg", "session:s00599"), true},
		{"the head of an app", sweep("rpg", artifacts.SessionScopeFloor), true},
		{"an app with one session scope", sweep("zed", artifacts.SessionScopeFloor), true},
	}
	for _, c := range cases {
		p := explain(c.query)
		t.Logf("%s:\n%s", c.name, p)
		assert.Contains(t, p, "'session;'", c.name+": the upper bound is an index condition")
		assert.Contains(t, p, "artifacts_version_scope", c.name)
		assert.NotContains(t, p, "Rows Removed by Filter", c.name+": no entry is read to be thrown away")
		assert.NotContains(t, p, "Seq Scan", c.name)
		if c.ordered {
			assert.Contains(t, p, "Index Only Scan", c.name)
			assert.NotContains(t, p, "Sort Key", c.name+": the index orders it")
		}
	}

	// the app after another, and one session's tree: by an index, never a scan
	next := explain(strings.Replace(postgres.NextAppQuery, "$1", "'care'", 1))
	t.Logf("next app:\n%s", next)
	assert.Contains(t, next, "Index Only Scan", "next app")
	assert.NotContains(t, next, "Seq Scan", "next app")
	tree := explain(strings.NewReplacer("$1", "'rpg'", "$2", "'session:s00005'", "$3", "'session:s00005/%'").Replace(postgres.SessionRowsQuery))
	t.Logf("tree:\n%s", tree)
	assert.Contains(t, tree, "Index", "tree")
	assert.NotContains(t, tree, "Seq Scan", "tree")
}
