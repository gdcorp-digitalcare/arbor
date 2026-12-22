package postgres

import (
	"context"
	"fmt"
	"regexp"
	"sort"

	"github.com/loaapp/arbor/domain"
)

var routineDef = regexp.MustCompile(`(?m)^CREATE OR REPLACE (FUNCTION|PROCEDURE) (\w+)\(`)

// routineKey is a routine's name and its kind ('f' function, 'p' procedure,
// as pg_proc.prokind has it).
type routineKey struct{ name, kind string }

// ExpectedRoutines counts, by name and kind, the routines 002_procs.sql
// defines: an overloaded name counts each of its definitions.
func ExpectedRoutines() map[string]map[string]int {
	b, err := sqlFiles.ReadFile("sql/002_procs.sql")
	if err != nil {
		panic(err) // embed layout is fixed at build time
	}
	out := map[string]map[string]int{}
	for _, m := range routineDef.FindAllStringSubmatch(string(b), -1) {
		kind := "f"
		if m[1] == "PROCEDURE" {
			kind = "p"
		}
		if out[m[2]] == nil {
			out[m[2]] = map[string]int{}
		}
		out[m[2]][kind]++
	}
	return out
}

// RoutineDiffs compares the routines of the live schema with the ones this
// binary's 002_procs.sql defines, by name, kind and how many of each, and
// names every difference (conflict.schema_outdated's details, for the schema
// check). Procedures are applied by CREATE OR REPLACE at every open, which
// replaces the routine of the same name and parameters and leaves any other
// beside it: a routine an older Arbor made under a signature this one has
// changed (renew_leases, a function, now a procedure with another parameter
// list) stays, and a call that names it with the old arguments would reach
// it. Reading pg_proc once; nothing is run.
//
// A routine this binary defines that the database lacks is not a schema
// difference: `arbor admin migrate` creates it. It is returned apart
// (missing, details of code body), a routine beside the ones this binary
// creates is extra (nothing removes it: the database is deleted).
func (s *CoordinationStore) RoutineDiffs(ctx context.Context) (extra, missing []domain.Detail, err error) {
	want := ExpectedRoutines()
	names := make([]string, 0, len(want))
	for n := range want {
		names = append(names, n)
	}
	rows, err := s.pool.Query(ctx, `SELECT p.proname, p.prokind::text, count(*) FROM pg_proc p
		 WHERE p.pronamespace = (SELECT oid FROM pg_namespace WHERE nspname = current_schema()) AND p.proname = ANY ($1) GROUP BY 1, 2`, names)
	if err != nil {
		return nil, nil, mapErr(ctx, err)
	}
	defer rows.Close()
	have := map[routineKey]int{}
	for rows.Next() {
		var k routineKey
		var n int
		if err := rows.Scan(&k.name, &k.kind, &n); err != nil {
			return nil, nil, mapErr(ctx, err)
		}
		have[k] = n
	}
	if err := rows.Err(); err != nil {
		return nil, nil, mapErr(ctx, err)
	}
	kinds := map[string]string{"f": "function", "p": "procedure"}
	sort.Strings(names)
	for _, name := range names {
		for _, kind := range []string{"f", "p"} {
			w, h := want[name][kind], have[routineKey{name, kind}]
			switch {
			case h > w:
				extra = append(extra, domain.SchemaDiff("routine "+name, "extra",
					fmt.Sprintf("%d %s(s) of this name are not ones this Arbor creates (it creates %d): drop it, or delete the database", h-w, kinds[kind], w)))
			case h < w:
				missing = append(missing, domain.ProcedureDiff("routine "+name, fmt.Sprintf("%d %s(s) of this name are missing", w-h, kinds[kind])))
			}
		}
	}
	return extra, missing, nil
}
