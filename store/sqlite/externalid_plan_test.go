package sqlite_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/sqlite"
)

// A session's external id is read by session_external_id_idx, a partial
// index of the non-empty ids: CreateSession's check that the id is not taken
// and FindSessions by ExternalID each seek the one entry, young and grown,
// and never walk the app's sessions by another of its indexes, which made an
// open cost more with every session the app kept (seeding 50,000 sessions:
// 39 ms an open at 46,000 against 0.26 ms at the first thousand).
func TestAnExternalIDIsReadByItsOwnIndex(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	page := ""
	for _, st := range sqlite.SessionStatements(domain.SessionFilter{App: "care", ExternalID: "x7", Limit: 50}, domain.TallyQuery{}) {
		if st.Name == "page" {
			page = st.SQL
		}
	}
	require.NotEmpty(t, page, "FindSessions' statement")
	check := func(way string) {
		for _, st := range []struct{ name, sql string }{
			{"CreateSession's external id taken", sqlite.ExternalIDTakenQuery},
			{"FindSessions by ExternalID", page},
		} {
			var args []any
			if st.sql == page {
				for _, a := range sqlite.SessionStatements(domain.SessionFilter{App: "care", ExternalID: "x7", Limit: 50}, domain.TallyQuery{}) {
					if a.Name == "page" {
						args = a.Args
					}
				}
			} else {
				args = []any{"care", "x7"}
			}
			p := strings.Join(plan(t, s, st.sql, args...), "\n")
			t.Logf("%s, %s:\n%s", way, st.name, p)
			assert.Contains(t, p, "session_external_id_idx", "%s, %s", way, st.name)
		}
	}
	check("young")
	_, err = s.DB().Exec(`WITH RECURSIVE g(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM g WHERE i < 4000)
		INSERT INTO session (id, app, status, created_at, external_id) SELECT 'p0.s' || i, CASE WHEN i % 2 = 0 THEN 'care' ELSE 'other' END, 'running', i, 'x' || i FROM g`)
	require.NoError(t, err)
	check("grown")
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)
	check("analyzed")
}
