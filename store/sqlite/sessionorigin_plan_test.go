package sqlite_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/sqlite"
)

// The listing an erase makes of the imports of a partition's archives
// (SessionFilter.OriginApp, OriginPartition) seeks the partial index of the
// origin, session_origin_idx, whatever the table holds: no scan of session,
// young or grown, before and after ANALYZE. The statement states the index's
// condition (origin_partition <> ”), which a bound value alone does not prove.
func TestTheListingOfAPartitionsImportsSeeksTheOriginIndex(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	seed := func(n int) {
		_, err := s.DB().Exec(`WITH RECURSIVE g(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM g WHERE i < ?)
			INSERT INTO session (id, app, status, created_at, kind, origin_app, origin_partition)
			SELECT 'p0.s' || i || '-' || ?, 'care', 'closed', i * 60000000000, CASE WHEN i % 5 = 0 THEN 'replay' ELSE 'live' END,
			       CASE WHEN i % 100 = 0 THEN 'care' ELSE '' END, CASE WHEN i % 100 = 0 THEN 'part-' || (i % 7) ELSE '' END FROM g`, n, n)
		require.NoError(t, err)
	}
	check := func(way string) {
		for _, f := range []domain.SessionFilter{
			{OriginApp: "care", OriginPartition: "part-3", Kind: domain.SessionKindAny, Limit: 500, Now: time.Unix(0, 1)},
			{OriginApp: "care", OriginPartition: "part-3", Kind: domain.SessionKindAny, Status: domain.SessionStatusAll, Limit: 500, Now: time.Unix(0, 1),
				After: &domain.SessionCursor{CreatedAt: time.Unix(0, 999*60000000000).UTC(), ID: "p0.s999"}},
		} {
			for _, st := range sqlite.SessionStatements(f, domain.TallyQuery{Counts: true}) {
				if st.Name != "page" && st.Name != "ended" {
					continue
				}
				text := strings.Join(plan(t, s, st.SQL, st.Args...), "\n")
				t.Logf("%s, %s:\n%s", way, st.Name, text)
				assert.Contains(t, text, "SEARCH s USING INDEX session_origin_idx (origin_app=? AND origin_partition=?)", "%s, %s", way, st.Name)
				assert.NotContains(t, text, "SCAN s", "%s, %s: no scan of session", way, st.Name)
			}
		}
	}
	seed(60)
	check("young")
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)
	check("young, analyzed")
	seed(20000)
	check("grown")
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)
	check("grown, analyzed")
}
