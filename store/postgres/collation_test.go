//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/integtest"
)

// TestEveryIDColumnHasItsKeysCollation reads the catalog of a database the
// kernel's schema (001_schema.sql) was created on and holds every id
// column to its key's collation (integtest.CheckIDCollations): the pairs
// a foreign key makes, derived; the columns of integtest.IDColumns, which
// refer to a key no foreign key names; and any other column named like an
// id, which fails until it has an entry. A column of a collation other
// than its key's can use no index of the one for a join or a comparison
// with the other (docs/read-write.md §4.6). The other schemas are held by
// the root package's TestEveryIDColumnOfEverySchemaHasItsKeysCollation.
func TestEveryIDColumnHasItsKeysCollation(t *testing.T) {
	integtest.CheckIDCollations(t, integtest.NewPool(t, adminURL), integtest.IDColumns(), false)
}

// TestTheColumnsATallyOrdersByCollateByBytes holds the columns the
// session listing's aggregate orders or cuts by (TallySessions' facets:
// the partitions cut at domain.MaxFacetPartitions, the placements) to
// collation "C", so a database whose default sorts otherwise keeps the
// same partitions memory, SQLite and Go keep. Read from the catalog, it
// cannot pass by the test server's locale.
func TestTheColumnsATallyOrdersByCollateByBytes(t *testing.T) {
	pool := integtest.NewPool(t, adminURL)
	for _, col := range []string{"id", "partition", "placement"} {
		var collation string
		require.NoError(t, pool.QueryRow(context.Background(), `
			SELECT coalesce(collation_name, '') FROM information_schema.columns
			 WHERE table_schema = current_schema() AND table_name = 'session' AND column_name = $1`, col).Scan(&collation))
		assert.Equal(t, "C", collation, "session.%s", col)
	}
}
