//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// A migrate that meets a routine it cannot replace (the same name and
// arguments under another return type, 42P13, or another kind, 42809) is
// conflict.schema_outdated naming the database, never the server's raw error.
func TestMigrateFS_ARoutineItCannotReplaceIsSchemaOutdated(t *testing.T) {
	pool := integtest.NewPool(t, adminURL)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `CREATE FUNCTION probe_routine(p int) RETURNS int LANGUAGE sql AS $$ SELECT p $$;
		CREATE PROCEDURE probe_proc(p int) LANGUAGE sql AS $$ SELECT 1 $$`)
	require.NoError(t, err)
	for name, sql := range map[string]string{
		"return type": `CREATE OR REPLACE FUNCTION probe_routine(p int) RETURNS text LANGUAGE sql AS $$ SELECT p::text $$;`,
		"kind":        `CREATE OR REPLACE FUNCTION probe_proc(p int) RETURNS int LANGUAGE sql AS $$ SELECT p $$;`,
	} {
		t.Run(name, func(t *testing.T) {
			err := postgres.MigrateFS(ctx, pool, fstest.MapFS{"900_probe.sql": {Data: []byte(sql)}})
			de := domain.As(err)
			require.NotNil(t, de, "got %v", err)
			assert.Equal(t, domain.CodeSchemaOutdated, de.Code)
			assert.Contains(t, de.Reason, pool.Config().ConnConfig.Database)
			assert.NotEmpty(t, de.Details)
		})
	}
}
