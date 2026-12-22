package integtest

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// IDColumn is a column that holds an id (docs/read-write.md §4.6, "Every id
// column has its key's collation"): Table.Column, and the key it refers to
// as "table.column", or "" when it refers to no column (it is a key
// itself, or its values are keyed by no column: Why says which). A column
// that refers to a key has that key's collation, or no index of the one
// serves a join or a comparison with the other. Exempt, when set, is a
// known difference left to another change: logged, never failed, and a
// failure once the difference is gone (the entry's exemption is then
// stale).
type IDColumn struct {
	Table, Column string
	Key           string
	Why           string
	Exempt        string
}

// idLike is the pattern of a column's name that says it holds an id: an
// id, a key's sha or digest, a placement, a session's, an actor's, an
// app's, a subject's, a participant's, a reference to a stored blob. A
// collatable column of such a name needs a foreign key or an entry in the
// list, so a new one is never left to the database's default by
// oversight.
var idLike = regexp.MustCompile(`^(id|sha|digest|placement|session|agent|actor|app|subject|partition)$|_(id|ref|session|agent|actor|participant|partition|app)$`)

// IDLike says whether a column of this name is held by
// CheckIDCollations' rule for an unlisted id column.
func IDLike(column string) bool { return idLike.MatchString(column) }

type column struct {
	table, name, collation string
	oid                    uint32
}

// CheckIDCollations reads the catalog of the database pool opens (its
// current schema) and fails t:
//
//   - for every column a FOREIGN KEY pairs with a key column, when their
//     collations differ (the pairs derived from pg_constraint);
//   - for every entry of list whose table is in scope, when its column is
//     missing, its key is missing, or the two collations differ (but for
//     an exempt entry, logged, and failed only once it no longer differs);
//   - for every collatable column of a table in scope whose name is IDLike,
//     when it is in no entry of list and in no foreign key, with a message
//     telling the author to add it to the list with its key.
//
// With every false the tables checked are those the database has (a
// store's own schema: an entry of another schema's table, or naming a key
// in one, is the all-schemas test's); with every true the database holds
// every schema, and an entry naming a table or a key it lacks fails.
func CheckIDCollations(t testing.TB, pool *pgxpool.Pool, list []IDColumn, every bool) {
	t.Helper()
	ctx := context.Background()
	cols := map[string]column{}
	tables := map[string]bool{}
	rows, err := pool.Query(ctx, `
		SELECT c.relname, a.attname, a.attcollation::oid::int8, coalesce(co.collname, '')
		  FROM pg_attribute a
		  JOIN pg_class c ON c.oid = a.attrelid
		  LEFT JOIN pg_collation co ON co.oid = a.attcollation
		 WHERE c.relnamespace = current_schema()::regnamespace AND c.relkind = 'r'
		   AND a.attnum > 0 AND NOT a.attisdropped`)
	require.NoError(t, err)
	for rows.Next() {
		var c column
		var oid int64
		require.NoError(t, rows.Scan(&c.table, &c.name, &oid, &c.collation))
		c.oid = uint32(oid)
		cols[c.table+"."+c.name] = c
		tables[c.table] = true
	}
	require.NoError(t, rows.Err())
	require.NotEmpty(t, cols, "the schema's columns")
	inScope := func(table string) bool { return every || tables[table] }

	var dbCollate string
	require.NoError(t, pool.QueryRow(ctx, `SELECT datcollate FROM pg_database WHERE datname = current_database()`).Scan(&dbCollate))
	// what the difference means for ids like the system's: byte order and
	// the default collation's agree, or not, on two ids whose punctuation
	// falls at different places
	var bytesLess, defaultLess bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT ('a-c' COLLATE "C") < 'ab', ('a-c' COLLATE "default") < 'ab'`).Scan(&bytesLess, &defaultLess))
	t.Logf("the database's default collation (\"default\") is the locale %q; 'a-c' < 'ab' by bytes: %v, by the default: %v", dbCollate, bytesLess, defaultLess)

	name := func(c column) string {
		if c.oid == 0 {
			return "none (not collatable)"
		}
		return fmt.Sprintf("%q", c.collation)
	}

	// the foreign keys' pairs, derived
	inFK := map[string]bool{}
	fk, err := pool.Query(ctx, `
		SELECT cl.relname, ca.attname, fl.relname, fa.attname
		  FROM pg_constraint k
		 CROSS JOIN LATERAL unnest(k.conkey, k.confkey) AS u(col, fcol)
		  JOIN pg_class cl ON cl.oid = k.conrelid
		  JOIN pg_attribute ca ON ca.attrelid = k.conrelid AND ca.attnum = u.col
		  JOIN pg_class fl ON fl.oid = k.confrelid
		  JOIN pg_attribute fa ON fa.attrelid = k.confrelid AND fa.attnum = u.fcol
		 WHERE k.contype = 'f' AND k.connamespace = current_schema()::regnamespace
		 ORDER BY 1, 2`)
	require.NoError(t, err)
	type pair struct{ from, to string }
	var pairs []pair
	for fk.Next() {
		var ft, fc, kt, kc string
		require.NoError(t, fk.Scan(&ft, &fc, &kt, &kc))
		pairs = append(pairs, pair{ft + "." + fc, kt + "." + kc})
	}
	require.NoError(t, fk.Err())
	for _, p := range pairs {
		if !inScope(cols[p.from].table) {
			continue
		}
		inFK[p.from] = true
		if f, k := cols[p.from], cols[p.to]; f.oid != k.oid {
			t.Errorf("%s has collation %s but the key its foreign key names, %s, has %s: a column that refers to a key has that key's collation (fold it into the CREATE TABLE)",
				p.from, name(f), p.to, name(k))
		}
	}

	// the hand-written list
	listed := map[string]bool{}
	for _, e := range list {
		at := e.Table + "." + e.Column
		if !inScope(e.Table) {
			continue
		}
		listed[at] = true
		c, ok := cols[at]
		if !ok {
			t.Errorf("the list names %s, which the schema does not have: remove or correct the entry", at)
			continue
		}
		if e.Key == "" {
			if e.Why == "" {
				t.Errorf("the list's entry for %s names no key and says no why", at)
			}
			continue
		}
		k, ok := cols[e.Key]
		if !ok {
			if kt, _, _ := strings.Cut(e.Key, "."); every || tables[kt] {
				t.Errorf("the list's entry for %s names the key %s, which the schema does not have", at, e.Key)
			}
			continue
		}
		switch differs := c.oid != k.oid; {
		case differs && e.Exempt != "":
			t.Logf("exempt: %s has collation %s and its key %s has %s (%s)", at, name(c), e.Key, name(k), e.Exempt)
		case differs:
			t.Errorf("%s has collation %s but the key it refers to, %s, has %s: a column that refers to a key has that key's collation (fold it into the CREATE TABLE)",
				at, name(c), e.Key, name(k))
		case e.Exempt != "":
			t.Errorf("%s is exempt (%s) but now has its key %s's collation, %s: remove the exemption", at, e.Exempt, e.Key, name(k))
		}
	}

	// an id column in no entry and no foreign key
	var unlisted []string
	for at, c := range cols {
		if c.oid == 0 || !inScope(c.table) || !IDLike(c.name) || listed[at] || inFK[at] {
			continue
		}
		unlisted = append(unlisted, at)
	}
	sort.Strings(unlisted)
	for _, at := range unlisted {
		t.Errorf("%s (collation %s) looks like an id (integtest.IDLike) and is in no entry of the id columns' list and in no foreign key: add it to the list with the key it refers to (\"table.column\"), or with Key \"\" and why it refers to none, and give it that key's collation",
			at, name(cols[at]))
	}
}
