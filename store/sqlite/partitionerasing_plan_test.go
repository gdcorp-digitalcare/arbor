package sqlite_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/sqlite"
)

// CreateSession's read of a partition's erasing mark is a seek of the
// table's primary key, one entry, whatever the table holds and whether or
// not it was analyzed: never a scan of the marks, and never a read of the
// session table (the mark has a table of its own).
func TestThePartitionErasingMarkIsReadByItsKey(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	check := func(way string) {
		p := strings.Join(plan(t, s, sqlite.PartitionErasingQuery, "care", "acme"), "\n")
		t.Logf("%s:\n%s", way, p)
		assert.Contains(t, p, "SEARCH partition_erasing USING PRIMARY KEY (app=? AND partition=?)", way)
		assert.NotContains(t, p, "SCAN", way)
		assert.NotContains(t, p, "session", way)
	}
	check("empty")
	_, err = s.DB().Exec(`WITH RECURSIVE g(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM g WHERE i < 2000)
		INSERT INTO partition_erasing (app, partition, until) SELECT 'app' || (i % 7), 'p' || i, i FROM g`)
	require.NoError(t, err)
	check("grown")
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)
	check("analyzed")
}
