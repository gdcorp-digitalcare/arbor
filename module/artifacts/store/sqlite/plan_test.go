package sqlite_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/artifacts/store/sqlite"
)

// The version a call wrote is read by artifacts_version_call, a partial
// index (the call id not empty), young and grown and after ANALYZE: a statement that
// leaves its condition out plans a seek of the primary key by the instance
// and walks every version it has, which made a write cost more with each
// version an artifact kept.
func TestAVersionByCallIsReadByItsOwnIndex(t *testing.T) {
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	ctx := context.Background()
	id := artifacts.ID{App: "care", Scope: "app", Kind: "note", Name: "n"}
	explain := func() string {
		rows, err := db.Query(`EXPLAIN QUERY PLAN `+sqlite.ByCallQuery, id.App, id.Scope, id.Kind, id.Name, "c7")
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var a, b, c int
			var d string
			require.NoError(t, rows.Scan(&a, &b, &c, &d))
			out = append(out, d)
		}
		return strings.Join(out, "\n")
	}
	check := func(way string) {
		p := explain()
		t.Logf("%s:\n%s", way, p)
		assert.Contains(t, p, "artifacts_version_call", way)
	}
	check("young")
	for i := 0; i < 3000; i++ {
		_, _, err := s.Put(ctx, artifacts.Version{ID: id, CreatedBy: "u", CallID: "c" + string(rune('a'+i%26)) + strings.Repeat("x", i/26)}, nil)
		require.NoError(t, err)
	}
	check("grown")
	_, err = db.Exec(`ANALYZE`)
	require.NoError(t, err)
	check("analyzed")
}
