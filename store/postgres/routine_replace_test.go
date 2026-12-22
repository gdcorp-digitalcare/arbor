//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/integtest"
)

// What the server's CREATE OR REPLACE accepts and refuses, run against the
// embedded server (Postgres 17): the schema check classifies a difference by
// it. A refused one cannot be brought up by `arbor admin migrate`
// (conflict.schema_outdated); an accepted one can
// (conflict.procedures_outdated). If a major version changes a row of this
// table, the classification in schema_check.go changes with it.
func TestCreateOrReplaceAcceptsAndRefusesWhatTheSchemaCheckClassifies(t *testing.T) {
	pool := integtest.NewPool(t, adminURL)
	ctx := context.Background()
	for _, tc := range []struct {
		name          string
		first, second string
		sqlstate      string // "" accepted
	}{
		{"a changed return type", `CREATE FUNCTION probe_a(a int) RETURNS int LANGUAGE sql AS $$ SELECT a $$`,
			`CREATE OR REPLACE FUNCTION probe_a(a int) RETURNS text LANGUAGE sql AS $$ SELECT a::text $$`, "42P13"},
		{"a function made a procedure", `CREATE FUNCTION probe_b(a int) RETURNS int LANGUAGE sql AS $$ SELECT a $$`,
			`CREATE OR REPLACE PROCEDURE probe_b(a int) LANGUAGE sql AS $$ SELECT 1 $$`, "42809"},
		{"a procedure made a function", `CREATE PROCEDURE probe_c(a int) LANGUAGE sql AS $$ SELECT 1 $$`,
			`CREATE OR REPLACE FUNCTION probe_c(a int) RETURNS int LANGUAGE sql AS $$ SELECT a $$`, "42809"},
		{"a renamed input parameter", `CREATE FUNCTION probe_d(a int) RETURNS int LANGUAGE sql AS $$ SELECT a $$`,
			`CREATE OR REPLACE FUNCTION probe_d(b int) RETURNS int LANGUAGE sql AS $$ SELECT b $$`, "42P13"},
		{"a removed default", `CREATE FUNCTION probe_e(a int DEFAULT 1) RETURNS int LANGUAGE sql AS $$ SELECT a $$`,
			`CREATE OR REPLACE FUNCTION probe_e(a int) RETURNS int LANGUAGE sql AS $$ SELECT a $$`, "42P13"},
		{"a changed default's value", `CREATE FUNCTION probe_f(a int DEFAULT 1) RETURNS int LANGUAGE sql AS $$ SELECT a $$`,
			`CREATE OR REPLACE FUNCTION probe_f(a int DEFAULT 2) RETURNS int LANGUAGE sql AS $$ SELECT a $$`, ""},
		{"an added default", `CREATE FUNCTION probe_g(a int) RETURNS int LANGUAGE sql AS $$ SELECT a $$`,
			`CREATE OR REPLACE FUNCTION probe_g(a int DEFAULT 1) RETURNS int LANGUAGE sql AS $$ SELECT a $$`, ""},
		{"a changed body", `CREATE FUNCTION probe_h(a int) RETURNS int LANGUAGE sql AS $$ SELECT a $$`,
			`CREATE OR REPLACE FUNCTION probe_h(a int) RETURNS int LANGUAGE sql AS $$ SELECT a + 0 $$`, ""},
		{"an input parameter made INOUT, the result as it was", `CREATE FUNCTION probe_i(a int) RETURNS int LANGUAGE sql AS $$ SELECT a $$`,
			`CREATE OR REPLACE FUNCTION probe_i(INOUT a int) LANGUAGE sql AS $$ SELECT a $$`, ""},
		{"a procedure's INOUT parameter renamed", `CREATE PROCEDURE probe_j(INOUT a int DEFAULT 1) LANGUAGE plpgsql AS $$ BEGIN END $$`,
			`CREATE OR REPLACE PROCEDURE probe_j(INOUT b int DEFAULT 1) LANGUAGE plpgsql AS $$ BEGIN END $$`, "42P13"},
		{"a view's column renamed", `CREATE VIEW probe_v1 AS SELECT 1 AS a, 2 AS b`,
			`CREATE OR REPLACE VIEW probe_v1 AS SELECT 1 AS x, 2 AS b`, "42P16"},
		{"a view's columns reordered", `CREATE VIEW probe_v2 AS SELECT 1 AS a, 2 AS b`,
			`CREATE OR REPLACE VIEW probe_v2 AS SELECT 2 AS b, 1 AS a`, "42P16"},
		{"a view's column retyped", `CREATE VIEW probe_v3 AS SELECT 1 AS a`,
			`CREATE OR REPLACE VIEW probe_v3 AS SELECT 'x'::text AS a`, "42P16"},
		{"a view's column dropped", `CREATE VIEW probe_v4 AS SELECT 1 AS a, 2 AS b`,
			`CREATE OR REPLACE VIEW probe_v4 AS SELECT 1 AS a`, "42P16"},
		{"a view's column added at the end", `CREATE VIEW probe_v5 AS SELECT 1 AS a`,
			`CREATE OR REPLACE VIEW probe_v5 AS SELECT 1 AS a, 2 AS b`, ""},
		{"a view's body changed", `CREATE VIEW probe_v6 AS SELECT 1 AS a`,
			`CREATE OR REPLACE VIEW probe_v6 AS SELECT 2 AS a`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := pool.Exec(ctx, tc.first)
			require.NoError(t, err)
			_, err = pool.Exec(ctx, tc.second)
			if tc.sqlstate == "" {
				require.NoError(t, err)
				return
			}
			var pe *pgconn.PgError
			require.True(t, errors.As(err, &pe), "got %v", err)
			assert.Equal(t, tc.sqlstate, pe.Code, pe.Message)
		})
	}
}
