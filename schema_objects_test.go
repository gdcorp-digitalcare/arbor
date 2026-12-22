package arbor

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/sqlite"
)

// The schema check compares a SQLite file's views and indexes too: both are
// created IF NOT EXISTS, so an older one stays, and SQLite has no migrate to
// replace it. (A missing SQLite index is not a case: the store's own
// CREATE INDEX IF NOT EXISTS makes it at open, before the check.) A difference is conflict.schema_outdated (delete the file).

func TestSchemaCheck_SQLiteViewsAndIndexesAreCompared(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate      func(string) string
		field, code string
	}{
		"a view with an older body": {
			func(s string) string {
				return strings.Replace(s, "CASE WHEN t.pos <= s.fork_end THEN s.fork_ids END AS rekey", "CASE WHEN t.pos < s.fork_end THEN s.fork_ids END AS rekey", 1)
			},
			"view turn_step_read", "body",
		},
		"an index with an older predicate": {
			func(s string) string {
				return strings.Replace(s, "ON message (session_id, processed_pos) WHERE processed_pos > 0;", "ON message (session_id, processed_pos) WHERE processed_pos > 1;", 1)
			},
			"index message_session_pos_idx on message", "type",
		},
		"an index this Arbor does not create": {
			func(s string) string {
				return s + "\nCREATE INDEX IF NOT EXISTS message_older_idx ON message (kind);"
			},
			"index message_older_idx on message", "extra",
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			path := filepath.Join(dir, "arbor.db")
			ddl := sqlite.Schema()
			mutated := tc.mutate(ddl)
			require.NotEqual(t, ddl, mutated, "the DDL moved and the test with it")
			seedSQLite(t, path, mutated)

			_, err := openStores(ctx, sqliteCfg(dir, path), nil)
			de := requireOutdated(t, err, path, tc.field, tc.code)
			assert.Len(t, de.Details, 1)
		})
	}
}
